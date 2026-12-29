// MCP 连接失败的短期熔断。
//
// wireAgentAugment 在每个 agent run 都会把「enabled 且对该 agent 可见」的 MCP
// 连一遍。一个连不上的 MCP（比如 browser 用 `npx @playwright/mcp` 启动，而宿主
// 上没装 Node）就会在**每个 worker 启动时**刷一条错误——几十轮下来日志几乎
// 全是它，真正的问题被淹掉，而且每次都要 fork 一次进程去等它失败。
//
// 这里按 MCP 名字记住「最近失败时间」，失败后一段时间内直接跳过。成功一次
// 就清掉，下一轮照常重连（所以装好 npx 之后无需重启服务，最多等一个窗口）。
// v0.12.78 取长（工程审查批次一 A4）：固定 10 分钟改为**连续失败指数退避**
// （10min→20→40→80，封顶 1h）。资源紧张的实例里 browser/fofa 每 10 分钟 fork 一次
// `pojun mcp-runner` 链，EAGAIN 与进程数压力反复出现；连续失败说明问题不会在
// 10 分钟内自愈，指数拉长间隔既省 fork 也让日志更稀。
package server

import (
	"sync"
	"time"
)

const (
	defaultMCPFailureCooldown = 10 * time.Minute
	maxMCPFailureCooldown     = time.Hour
)

var (
	mcpFailMu    sync.Mutex
	mcpFailures  = map[string]time.Time{}
	mcpFailCount = map[string]int{}
)

// markMCPFailed records a connection failure; the MCP is skipped until the
// cooldown expires. Consecutive failures back off exponentially: the given
// cooldown is the floor, each additional consecutive failure doubles it up to
// maxMCPFailureCooldown. clearMCPFailure resets the streak.
func markMCPFailed(name string, cooldown time.Duration) {
	if name == "" {
		return
	}
	if cooldown <= 0 {
		cooldown = defaultMCPFailureCooldown
	}
	mcpFailMu.Lock()
	defer mcpFailMu.Unlock()
	d := cooldown
	for i := 0; i < mcpFailCount[name]; i++ {
		d *= 2
		if d >= maxMCPFailureCooldown {
			d = maxMCPFailureCooldown
			break
		}
	}
	if d < cooldown {
		d = cooldown
	}
	mcpFailCount[name]++
	mcpFailures[name] = time.Now().Add(d)
}

// mcpFailedUntil reports the cooldown deadline for a previously failed MCP.
// The second return is false when there is no recorded failure (or it expired).
func mcpFailedUntil(name string) (time.Time, bool) {
	mcpFailMu.Lock()
	defer mcpFailMu.Unlock()
	until, ok := mcpFailures[name]
	if !ok || time.Now().After(until) {
		if ok {
			// 冷却结束但尚未成功重连：保留失败计数，重连再败时继续按更长间隔退避。
			delete(mcpFailures, name)
		}
		return time.Time{}, false
	}
	return until, true
}

// clearMCPFailure forgets a recorded failure so the next run reconnects at once.
func clearMCPFailure(name string) {
	mcpFailMu.Lock()
	delete(mcpFailures, name)
	delete(mcpFailCount, name)
	mcpFailMu.Unlock()
}

// mcpFailureStreak 报告当前连续失败次数（测试与诊断用）。
func mcpFailureStreak(name string) int {
	mcpFailMu.Lock()
	defer mcpFailMu.Unlock()
	return mcpFailCount[name]
}
