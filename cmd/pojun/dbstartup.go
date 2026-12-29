package main

import (
	"errors"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/chu0119/pojun/server"
)

// 启动期数据库等待（issue #97）。
//
// 开机时 PostgreSQL 可能晚于 pojun 就绪（Ubuntu 的 postgresql.service 只是占位
// 单元，真正启动的是 postgresql@16-main.service）。旧逻辑里 pojun 立即退出，
// start.sh 连续 5 次后放弃，systemd 在约 96s 把单元置 failed 且不再自愈。
// 这里在真正打开数据库前把「连接类临时错误」按退避重试（默认 6 分钟），进程
// 存活期间 start.sh/systemd 不会把它当崩溃重启；数据库恢复后直接继续启动。
//
// 认证失败、配置错误等永久性错误立即返回，避免坏配置空等 6 分钟。
const defaultDBStartupWait = 6 * time.Minute

func dbStartupWait() time.Duration {
	raw := strings.TrimSpace(os.Getenv("POJUN_DB_WAIT_SECONDS"))
	if raw == "" {
		return defaultDBStartupWait
	}
	secs, err := strconv.Atoi(raw)
	if err != nil || secs <= 0 {
		return 0
	}
	return time.Duration(secs) * time.Second
}

// isTransientDBStartupError 判断启动期 NewManager 错误是否值得等待重试。
// 只认网络/连接阶段故障（含 PostgreSQL 正在启动、连接池握手 EOF）；SQL 语法、
// 权限、认证、schema 迁移等确定性错误直接失败。
func isTransientDBStartupError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.ETIMEDOUT) || errors.Is(err, syscall.ENETUNREACH) ||
		errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.EPIPE) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	low := strings.ToLower(err.Error())
	for _, permanent := range []string{
		"password authentication failed",
		"role \"",
		"database \"",
		"permission denied",
		"authentication failed",
		"no pg_hba.conf entry",
		"invalid dsn",
		"parse dsn",
	} {
		if strings.Contains(low, permanent) {
			return false
		}
	}
	for _, s := range []string{
		"connection refused",
		"connection reset",
		"broken pipe",
		"i/o timeout",
		"connect:",
		"dial tcp",
		"no such host",
		"server closed the connection",
		"unexpected eof",
		"eof",
		"the database system is starting up",
		"the database system is shutting down",
		"starting up",
		"not yet accepting connections",
		"timeout expired",
		"deadline exceeded",
		"connection timed out",
		"network is unreachable",
		"no route to host",
	} {
		if strings.Contains(low, s) {
			return true
		}
	}
	return false
}

// retryOpenManager 在 timeout 内对临时数据库错误重试打开 Manager。
// open/sleep/now 可注入用于单测；生产传 server.NewManager 与真实时钟。
func retryOpenManager(
	timeout time.Duration,
	open func() (*server.Manager, error),
	sleep func(time.Duration),
	now func() time.Time,
) (*server.Manager, error) {
	if timeout <= 0 {
		return open()
	}
	start := now()
	deadline := start.Add(timeout)
	delay := 2 * time.Second
	attempt := 0
	lastLog := start.Add(-time.Hour)
	for {
		mgr, err := open()
		if err == nil {
			if attempt > 0 {
				log.Printf("[db-startup] PostgreSQL 已恢复，数据库初始化成功（等待 %s，第 %d 次重试）", now().Sub(start).Round(time.Second), attempt)
			}
			return mgr, nil
		}
		if !isTransientDBStartupError(err) {
			return nil, err
		}
		attempt++
		if !now().Before(deadline) {
			return nil, err
		}
		if now().Sub(lastLog) >= 30*time.Second || attempt == 1 {
			log.Printf("[db-startup] PostgreSQL 暂不可用（第 %d 次尝试，仍会等待至多 %s；POJUN_DB_WAIT_SECONDS 可调）: %v", attempt, timeout.Round(time.Second), err)
			lastLog = now()
		}
		remaining := deadline.Sub(now())
		wait := delay
		if wait > remaining {
			wait = remaining
		}
		if wait > 0 {
			sleep(wait)
		}
		if delay < 5*time.Second {
			delay += time.Second
		}
	}
}

func openManagerWithStartupWait(dataDir, proxyAddr string) (*server.Manager, error) {
	timeout := dbStartupWait()
	if timeout <= 0 {
		return server.NewManager(dataDir, proxyAddr)
	}
	return retryOpenManager(timeout,
		func() (*server.Manager, error) { return server.NewManager(dataDir, proxyAddr) },
		time.Sleep, time.Now)
}
