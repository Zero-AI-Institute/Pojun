package server

// 诊断滚动快照 + 异常退出事故归档（工程审查批次三 B3，内部版 v0.12.80 取长）。
//
// 线上事故复盘（内部版 2026-12-24 崩溃循环）的教训：进程被 OOM 硬杀后没有任何
// 现场——server_logs 写在 DB（进程死时最后几秒没落库），journal 需要 root 才看
// 得到。默认开启的本地滚动快照让「下一次事故」有迹可循：
//
//   1. 每分钟往 <dataDir>/diagnostics/rollup/rollup-YYYYMMDD.jsonl 追加一行指标
//      （goroutines、内存、活跃任务数、停滞意图数）。本地环形，保留 48 小时。
//   2. 启动时检查 <dataDir>/diagnostics/run.marker：存在 = 上次没走完正常关闭
//      （崩溃/OOM/被 kill）→ 把 marker 与最后一份 rollup 归档进
//      <dataDir>/diagnostics/incidents/incident-<时间>/（journal 切片需 root，
//      无权限时降级仅本地快照）。
//   3. 正常关闭（Server.Close）删除 marker。
//
// 公开版差异：不含 aimd_factor/effective_cap/intent_slots 字段（AIMD 与跨任务
// 意图槽位未下放）；stalled_intents 依赖批次三 B2 已移植的 StalledRunningIntents。

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

const (
	diagRollupInterval  = time.Minute
	diagRollupKeepHours = 48
	diagMarkerName      = "run.marker"
)

func diagRoot(dataDir string) string      { return filepath.Join(dataDir, "diagnostics") }
func diagRollupDir(dataDir string) string { return filepath.Join(diagRoot(dataDir), "rollup") }
func diagIncidentDir(dataDir string) string {
	return filepath.Join(diagRoot(dataDir), "incidents")
}
func diagMarkerPath(dataDir string) string { return filepath.Join(diagRoot(dataDir), diagMarkerName) }

// startDiagnosticsRollup 由 Server.New 启动（默认开启）。
func (s *Server) startDiagnosticsRollup(ctx context.Context) {
	if s == nil || s.dataDir == "" {
		return
	}
	go func() {
		s.diagRollupBoot()
		t := time.NewTicker(diagRollupInterval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				s.diagRollupTick()
			}
		}
	}()
}

// diagRollupBoot：异常退出检测 + 事故归档 + 写新 marker。
func (s *Server) diagRollupBoot() {
	if err := os.MkdirAll(diagRollupDir(s.dataDir), 0o755); err != nil {
		return
	}
	_ = os.MkdirAll(diagIncidentDir(s.dataDir), 0o755)

	if b, err := os.ReadFile(diagMarkerPath(s.dataDir)); err == nil {
		// 上次没正常关闭 → 归档 incident。
		dir := filepath.Join(diagIncidentDir(s.dataDir), "incident-"+time.Now().Format("20060102-150405"))
		_ = os.MkdirAll(dir, 0o755)
		_ = os.WriteFile(filepath.Join(dir, "reason.txt"),
			[]byte("检测到上次运行未正常关闭（run.marker 仍在）：可能是崩溃/OOM/被强杀。\n"+
				"上一轮启动记录:\n"+string(b)), 0o644)
		// 带上滚动快照（最近一段），跨重启现场。
		if files, _ := filepath.Glob(filepath.Join(diagRollupDir(s.dataDir), "rollup-*.jsonl")); len(files) > 0 {
			// 只拷最后一天的那份（快照本身保留 48h）。
			last := files[len(files)-1]
			if data, err := os.ReadFile(last); err == nil {
				_ = os.WriteFile(filepath.Join(dir, filepath.Base(last)), data, 0o644)
			}
		}
		log.Printf("[diagnostics] 检测到上次异常退出，现场已归档: %s", dir)
	}
	marker := fmt.Sprintf("started_at=%s\npid=%d\n", time.Now().Format(time.RFC3339), os.Getpid())
	_ = os.WriteFile(diagMarkerPath(s.dataDir), []byte(marker), 0o644)
}

// diagRollupTick 追加一行滚动快照并做 48h 清理。
func (s *Server) diagRollupTick() {
	if s == nil || s.dataDir == "" {
		return
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	line := map[string]any{
		"ts":         time.Now().UTC().Format(time.RFC3339),
		"goroutines": runtime.NumGoroutine(),
		"heap_alloc": ms.HeapAlloc,
		"heap_sys":   ms.HeapSys,
		"sys":        ms.Sys,
		"num_gc":     ms.NumGC,
	}
	if s.engine != nil {
		snaps := s.engine.Snapshot()
		line["tasks_active"] = len(snaps)
	}
	if s.m != nil && s.m.pg != nil {
		// 停滞意图数（批次三 B2 已移植的账本推导；2 小时窗口与内部版口径一致）。
		if stalled, err := s.m.pg.StalledRunningIntents(time.Now().Add(-2 * time.Hour)); err == nil {
			line["stalled_intents"] = len(stalled)
		}
	}
	b, err := json.Marshal(line)
	if err != nil {
		return
	}
	dir := diagRollupDir(s.dataDir)
	_ = os.MkdirAll(dir, 0o755)
	f := filepath.Join(dir, "rollup-"+time.Now().Format("20060102")+".jsonl")
	if fh, err := os.OpenFile(f, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
		_, _ = fh.Write(append(b, '\n'))
		_ = fh.Close()
	}
	// 48h 保留：按 mtime 删旧文件。
	if files, err := filepath.Glob(filepath.Join(dir, "rollup-*.jsonl")); err == nil {
		cutoff := time.Now().Add(-diagRollupKeepHours * time.Hour)
		for _, p := range files {
			if fi, err := os.Stat(p); err == nil && fi.ModTime().Before(cutoff) {
				_ = os.Remove(p)
			}
		}
	}
}

// clearDiagnosticsMarker 正常关闭时调用（Server.Close）。标记被删 = 干净退出。
func (s *Server) clearDiagnosticsMarker() {
	if s == nil || s.dataDir == "" {
		return
	}
	_ = os.Remove(diagMarkerPath(s.dataDir))
}
