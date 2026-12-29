package server

import (
	"testing"
	"time"
)

// AIMD 自适应并发（批次四 B1，公开版作用面=任务准入并发）：压力乘性降档 ×0.5
// （下限 0.1），稳定期每 2 分钟加性恢复 +0.1 至 1.0；EffectiveConcurrencyLimit
// 叠乘系数（下限 1）。15s 冷却合并同一波压力风暴（v0.12.92）。
func TestAIMDPressureHalvesAndRecovers(t *testing.T) {
	e := &Engine{}
	e.aimd.factor = 1.0
	e.aimd.enabled = true

	base := time.Now()
	e.notifyPressureAt("test pressure", base)
	if f := e.aimdFactor(); f != 0.5 {
		t.Fatalf("一次压力后 factor=%v, want 0.5", f)
	}
	// 同一波压力风暴在 15s 冷却内只降一次，避免几十个 429 瞬间打到底。
	e.notifyPressureAt("test pressure 2", base.Add(time.Second))
	e.notifyPressureAt("test pressure 3", base.Add(2*time.Second))
	e.notifyPressureAt("test pressure 4", base.Add(3*time.Second))
	if f := e.aimdFactor(); f != 0.5 {
		t.Fatalf("冷却窗口内的重复压力不应连降 factor=%v, want 0.5", f)
	}
	if e.aimd.suppressed < 3 {
		t.Fatalf("suppressed=%d, want >=3", e.aimd.suppressed)
	}
	// 超过冷却后仍持续的压力继续分步降档，直到地板。
	t0 := base.Add(aimdReduceCooldown + time.Millisecond)
	e.notifyPressureAt("test pressure 5", t0)                         // 0.25
	e.notifyPressureAt("test pressure 6", t0.Add(aimdReduceCooldown)) // 0.125
	e.notifyPressureAt("test pressure 7", t0.Add(2*aimdReduceCooldown))
	if f := e.aimdFactor(); f != aimdMinFactor {
		t.Fatalf("连续压力封底 factor=%v, want %v", f, aimdMinFactor)
	}

	// 准入并发叠乘系数：limit 5 × 0.1 → 下限 1（任务准入永远至少放 1 个）。
	on, limit := (&Manager{}).effectiveConcurrencyLimitFor(e, true, 5)
	if !on || limit != 1 {
		t.Fatalf("effective limit=%d on=%v, want 1/true", limit, on)
	}
	on2, limit2 := (&Manager{}).effectiveConcurrencyLimitFor(e, true, 20)
	if !on2 || limit2 != 2 {
		t.Fatalf("limit 20×0.1 → %d, want 2", limit2)
	}

	// 恢复：到点前不动，到点 +0.1（以最后一次降档/爬步时刻为基准）。
	now := t0.Add(2 * aimdReduceCooldown)
	e.aimdTick(now.Add(time.Minute))
	if f := e.aimdFactor(); f != aimdMinFactor {
		t.Fatalf("未到恢复间隔 factor=%v, want %v", f, aimdMinFactor)
	}
	e.aimdTick(now.Add(2*time.Minute + time.Second))
	if f := e.aimdFactor(); f < 0.19 || f > 0.21 {
		t.Fatalf("2 分钟后 factor=%v, want ~0.2", f)
	}
	for i := 3; i <= 20; i++ {
		e.aimdTick(now.Add(time.Duration(i)*2*time.Minute + time.Duration(i)*time.Second))
	}
	if f := e.aimdFactor(); f != 1.0 {
		t.Fatalf("多次恢复后 factor=%v, want 1.0", f)
	}
	on3, limit3 := (&Manager{}).effectiveConcurrencyLimitFor(e, true, 5)
	if !on3 || limit3 != 5 {
		t.Fatalf("恢复后 limit=%d, want 5", limit3)
	}

	// 关闭 AIMD：系数恒 1.0。
	e.SetAIMDEnabled(false)
	if f := e.aimdFactor(); f != 1.0 {
		t.Fatalf("关闭后 factor=%v, want 1.0", f)
	}
}
