package server

// AIMD 自适应并发（工程审查批次四 B1，内部版 v0.12.80/92/93 终态取长；资源保护层）。
//
// 公开版适配（与内部版的差异）：内部版作用于跨任务 running 意图槽位；公开版没有
// 意图槽位机制，作用面改为**任务准入并发**——EffectiveConcurrencyLimit 把
// task_concurrency_limit 乘以 aimd 系数（下限 1），已运行任务不受影响，只有新
// 准入被压。压力来源：LLM 上游故障（NotifyPressure 接线）+ 内存水位（巡检）。
//
//   系数 ∈ [0.1, 1.0]
//   压力信号 → 乘性降档 ×0.5（15 秒冷却合并同一波压力风暴，v0.12.92）
//   稳定期每 2 分钟加性恢复 +0.1，直至 1.0（恢复原上限）
//
// 借用 Netflix concurrency-limits 的 AIMD 思路（减快加慢）。系数 1.0 时行为与
// 无 AIMD 完全相同——纯压力响应层，默认开启。

import (
	"context"
	"fmt"
	"log"
	"math"
	"runtime"
	"runtime/debug"
	"sync"
	"time"
)

const (
	aimdMinFactor       = 0.1
	aimdRecoverStep     = 0.1
	aimdRecoverInterval = 2 * time.Minute
	aimdMemoryRatio     = 0.9 // Sys >= 内存限额的 90% 视为压力
	aimdTickInterval    = 30 * time.Second
	// aimdReduceCooldown 抑制同一波故障的并发压力风暴：一次临时性上游故障可能
	// 同时触发几十个 goroutine 的 NotifyPressure，旧实现每次 ×0.5，瞬间从 1.0
	// 打到 0.1 反而制造新的饥饿。15 秒内的重复压力只计数不再连降。
	aimdReduceCooldown = 15 * time.Second
)

type aimdState struct {
	mu         sync.Mutex
	enabled    bool
	factor     float64
	lastReduce time.Time
	lastStepAt time.Time
	reason     string
	suppressed uint64
}

func (a *aimdState) ensureInit() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.factor <= 0 {
		a.factor = 1.0
	}
}

// SetAIMDEnabled 开关（默认开）。关闭时系数恒 1.0（行为与无 AIMD 相同）。
func (e *Engine) SetAIMDEnabled(on bool) {
	if e == nil {
		return
	}
	e.aimd.ensureInit()
	e.aimd.mu.Lock()
	e.aimd.enabled = on
	if !on {
		e.aimd.factor = 1.0
		e.aimd.reason = ""
		e.aimd.lastReduce = time.Time{}
		e.aimd.suppressed = 0
	} else if e.aimd.factor <= 0 {
		e.aimd.factor = 1.0
	}
	e.aimd.mu.Unlock()
}

// NotifyPressure 记录一次资源压力信号：乘性降档 ×0.5（下限 aimdMinFactor）。
func (e *Engine) NotifyPressure(reason string) {
	e.notifyPressureAt(reason, time.Now())
}

func (e *Engine) notifyPressureAt(reason string, now time.Time) {
	if e == nil {
		return
	}
	e.aimd.ensureInit()
	e.aimd.mu.Lock()
	defer e.aimd.mu.Unlock()
	if !e.aimd.enabled {
		return
	}
	if !e.aimd.lastReduce.IsZero() && now.Sub(e.aimd.lastReduce) < aimdReduceCooldown {
		e.aimd.suppressed++
		return
	}
	nf := e.aimd.factor * 0.5
	if nf < aimdMinFactor {
		nf = aimdMinFactor
	}
	changed := nf < e.aimd.factor
	if changed {
		e.aimd.factor = nf
		e.aimd.reason = reason
		log.Printf("[aimd] 并发降档 → %.2f（%s）", nf, reason)
	}
	// 即使已到地板也刷新降档/恢复计时：持续压力期间不应被当成稳定期回升。
	e.aimd.lastReduce = now
	e.aimd.lastStepAt = now
}

// notifyAIMDPressure 是包级压力汇入点（llmpool 等无 Server 接收者的路径用）；
// Server.New 把它接到当前 Engine.NotifyPressure。
var aimdPressureNotify func(string)

func notifyAIMDPressure(reason string) {
	if f := aimdPressureNotify; f != nil {
		f(reason)
	}
}

// aimdFactor 返回当前系数（1=正常）。
func (e *Engine) aimdFactor() float64 {
	if e == nil {
		return 1
	}
	e.aimd.mu.Lock()
	defer e.aimd.mu.Unlock()
	if !e.aimd.enabled || e.aimd.factor <= 0 {
		return 1
	}
	return e.aimd.factor
}

// aimdTick 驱动加性恢复：距上次降档/上次爬步都 ≥ 2 分钟才 +0.1。
func (e *Engine) aimdTick(now time.Time) {
	if e == nil {
		return
	}
	e.aimd.mu.Lock()
	defer e.aimd.mu.Unlock()
	if !e.aimd.enabled {
		return
	}
	if e.aimd.factor <= 0 || e.aimd.factor >= 1.0 {
		e.aimd.factor = 1.0
		return
	}
	if now.Sub(e.aimd.lastStepAt) < aimdRecoverInterval || now.Sub(e.aimd.lastReduce) < aimdRecoverInterval {
		return
	}
	nf := e.aimd.factor + aimdRecoverStep
	if nf >= 1.0 {
		nf = 1.0
		e.aimd.reason = ""
	}
	e.aimd.factor = nf
	e.aimd.lastStepAt = now
	if nf >= 1.0 {
		log.Printf("[aimd] 并发恢复完成 → 1.00（回到静态上限）")
	} else {
		log.Printf("[aimd] 并发恢复 → %.2f", nf)
	}
}

// aimdMemoryPressure 检查 Go 内存限额（debug.SetMemoryLimit；未设置时该信号
// 不生效）。
func (e *Engine) aimdMemoryPressure() {
	lim := debug.SetMemoryLimit(-1)
	if lim <= 0 || lim > math.MaxInt64/2 {
		return
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	ratio := float64(ms.Sys) / float64(lim)
	if ratio >= aimdMemoryRatio {
		e.NotifyPressure(fmt.Sprintf("内存水位 %.0f%%（Sys %dMB / 限额 %dMB）",
			ratio*100, ms.Sys>>20, uint64(lim)>>20))
	}
}

// runAimdLoop 后台巡检：恢复计时 + 内存水位。由 Server.New 启动。
func (e *Engine) runAimdLoop(ctx context.Context) {
	if e == nil {
		return
	}
	t := time.NewTicker(aimdTickInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			e.aimdTick(now)
			e.aimdMemoryPressure()
		}
	}
}

// AimdStatus 返回 AIMD 当前状态（诊断包/观测用）。
func (e *Engine) AimdStatus() map[string]any {
	if e == nil {
		return nil
	}
	e.aimd.mu.Lock()
	defer e.aimd.mu.Unlock()
	return map[string]any{
		"enabled":    e.aimd.enabled,
		"factor":     e.aimd.factor,
		"reason":     e.aimd.reason,
		"suppressed": e.aimd.suppressed,
	}
}

// SetBootWarmup 开启冷启动预热（批次四 A7 取长，公开版适配）：启动后前 d 内，
// 任务准入并发从静态上限的 1/4 线性爬升到上限（重启风暴保护）。d<=0 关闭；
// 公开版默认关闭（POJUN_BOOT_WARMUP_SECONDS 装配），避免升级重启后任务排队
// 变慢的体验变化。生产装配（Server.New）启用；单测不调 = 关闭。
func (e *Engine) SetBootWarmup(d time.Duration) {
	if e == nil {
		return
	}
	if d <= 0 {
		e.warmupDur = 0
		return
	}
	e.warmupDur = d
	e.warmupStart = time.Now()
}

// admissionScale 返回当前准入并发缩放系数 = warmup × aimd，夹在 (0,1]。1=满速。
func (e *Engine) admissionScale() float64 {
	if e == nil {
		return 1
	}
	scale := 1.0
	if e.warmupDur > 0 && !e.warmupStart.IsZero() {
		if elapsed := time.Since(e.warmupStart); elapsed < e.warmupDur {
			if elapsed < 0 {
				elapsed = 0
			}
			// 1/4 → 1 线性爬升（内部版同款曲线）。
			scale *= 0.25 + 0.75*(elapsed.Seconds()/e.warmupDur.Seconds())
		}
	}
	scale *= e.aimdFactor()
	if scale > 1 {
		scale = 1
	}
	if scale <= 0 {
		scale = 0.01
	}
	return scale
}

// effectiveConcurrencyLimitFor 把 AIMD 系数与冷启动预热叠乘到任务准入并发上限
// （下限 1）。enabled=false（并发上限功能关闭=不限）时原样透传——不限模式下
// 准入不受 AIMD 影响（内部版对应「不限以基线降档」的公开版简化）。
func (m *Manager) effectiveConcurrencyLimitFor(e *Engine, enabled bool, limit int) (bool, int) {
	if !enabled {
		return false, 0
	}
	scale := e.admissionScale()
	eff := int(float64(limit) * scale)
	if eff < 1 {
		eff = 1
	}
	if eff > limit {
		eff = limit
	}
	return true, eff
}
