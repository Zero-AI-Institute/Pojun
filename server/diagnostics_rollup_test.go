package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// v0.12.80：诊断滚动快照与事故归档——
// boot 写 marker；再次 boot（marker 仍在）归档 incident；正常关闭删 marker；
// tick 追加一行 JSON。
func TestDiagnosticsRollupBootIncidentAndTick(t *testing.T) {
	dir := t.TempDir()
	s := &Server{dataDir: dir}

	s.diagRollupBoot()
	if _, err := os.Stat(diagMarkerPath(dir)); err != nil {
		t.Fatalf("boot 后应有 run.marker: %v", err)
	}

	// 模拟上次异常退出：直接再 boot（marker 还在）。
	s.diagRollupBoot()
	incs, _ := filepath.Glob(filepath.Join(diagIncidentDir(dir), "incident-*"))
	if len(incs) != 1 {
		t.Fatalf("incident 目录数=%d, want 1 (%v)", len(incs), incs)
	}
	reason, err := os.ReadFile(filepath.Join(incs[0], "reason.txt"))
	if err != nil || !strings.Contains(string(reason), "未正常关闭") {
		t.Fatalf("incident reason.txt 异常: %v %q", err, string(reason))
	}

	// tick 写一行 JSON 快照。
	s.diagRollupTick()
	files, _ := filepath.Glob(filepath.Join(diagRollupDir(dir), "rollup-*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("rollup 文件数=%d, want 1", len(files))
	}
	raw, _ := os.ReadFile(files[0])
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 1 {
		t.Fatalf("rollup 行数=%d, want 1", len(lines))
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &m); err != nil {
		t.Fatalf("rollup 行不是合法 JSON: %v", err)
	}
	for _, k := range []string{"ts", "goroutines", "heap_alloc"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("rollup 缺字段 %s: %v", k, m)
		}
	}

	// 正常关闭：marker 被删。
	s.clearDiagnosticsMarker()
	if _, err := os.Stat(diagMarkerPath(dir)); !os.IsNotExist(err) {
		t.Fatal("正常关闭后 marker 应删除")
	}
	// marker 删除后再 boot 不应产生新 incident。
	s.diagRollupBoot()
	incs2, _ := filepath.Glob(filepath.Join(diagIncidentDir(dir), "incident-*"))
	if len(incs2) != 1 {
		t.Fatalf("干净退出后不应新增 incident: %d", len(incs2))
	}
}
