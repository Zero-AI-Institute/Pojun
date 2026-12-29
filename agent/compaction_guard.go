package agent

// 压缩守卫三件套（v0.12.78，线上 24h 压缩重试风暴的根治）：
//
// 1. 全局并发信号量——之前并发约束是「每探索 4 路子块」，探索数不封顶：
//    23 个任务同时压缩 ≈ 92 路并发打同一个上游网关。全局信号量跨探索共享，
//    容量默认 8，server 装配时可按资源计划调（SetCompactionGlobalConcurrency）。
//
// 2. 块级失败预算——同一块（按 blockSignature）连续失败 3 次后 24h 内跳过。
//    之前只有探索级指数退避（封顶 30 分钟、永不放弃），内容不变的成功块与
//    失败块每次都重新分组重试（线上实测同一批 block 从 17:04 重试到次日
//    16:50，4300+ 条错误）。跳过时写一条可见告警，方便发现上游劣化。
//
// 3. 压缩健康降级——最近 20 次压缩尝试失败率 ≥60% 且样本 ≥10 时，全局暂停
//    压缩 10 分钟（上游过载/劣化时压缩让路 worker；压缩失败本就不阻塞主
//    流程，planner 直接看原始节点）。

import (
	"context"
	"log"
	"runtime"
	"sync"
	"time"
)

const (
	defaultGlobalCompactionConcurrency = 8
	compactionBlockFailBudget          = 3
	compactionBlockSkipDuration        = 24 * time.Hour
	compactionBlockSkipMapCap          = 512
	compactionHealthWindow             = 20
	compactionHealthMinSamples         = 10
	compactionHealthFailRate           = 0.6
	compactionHealthPause              = 10 * time.Minute
)

type compactionGuard struct {
	mu             sync.Mutex
	limit          int
	inUse          int
	wait           chan struct{} // 释放/调容时 close 并换新，唤醒等待者重新检查
	blockFails     map[string]int
	blockSkipUntil map[string]time.Time
	recent         []bool // 环形：最近 N 次尝试的成功/失败
	recentIdx      int
	pauseUntil     time.Time
	pauseReason    string
}

func newCompactionGuard(concurrency int) *compactionGuard {
	if concurrency <= 0 {
		concurrency = defaultGlobalCompactionConcurrency
	}
	return &compactionGuard{
		limit:          concurrency,
		wait:           make(chan struct{}),
		blockFails:     make(map[string]int),
		blockSkipUntil: make(map[string]time.Time),
	}
}

// compGuard 是包级单例：所有 Compactor 实例（每个任务一个）共享同一份
// 全局限流/失败预算。
var compGuard = newCompactionGuard(defaultGlobalCompactionConcurrency)

// SetCompactionGlobalConcurrency 调整全局压缩并发。在跑的 acquire 不受影响，
// 新的 acquire 按新容量排队。n<=0 恢复默认。
func SetCompactionGlobalConcurrency(n int) {
	compGuard.resize(n)
}

func (g *compactionGuard) resize(n int) {
	if n <= 0 {
		n = defaultGlobalCompactionConcurrency
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.limit == n {
		return
	}
	g.limit = n
	// 唤醒所有等待者重新检查：扩容立即生效；缩容时在跑的 acquire 自然结束，
	// 新 acquire 等到 inUse < limit 才放行。旧实现替换 channel 会让等待者永远
	// 阻塞在旧 channel 上，且 len(old) > n 时在锁内发送必然死锁。
	g.wakeLocked()
}

func (g *compactionGuard) wakeLocked() {
	close(g.wait)
	g.wait = make(chan struct{})
}

// RecommendedCompactionConcurrency 按机器推导的全局压缩并发：CPU 数的一半，
// 夹在 [4,16]。
func RecommendedCompactionConcurrency() int {
	n := runtime.NumCPU() / 2
	if n < 4 {
		n = 4
	}
	if n > 16 {
		n = 16
	}
	return n
}

// acquire 等待全局压缩槽位。ctx 取消时立即返回错误（调用方按整块失败处理，
// 重试语义不变）。
func (g *compactionGuard) acquire(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		g.mu.Lock()
		if g.inUse < g.limit {
			g.inUse++
			g.mu.Unlock()
			return nil
		}
		wait := g.wait
		g.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (g *compactionGuard) release() {
	g.mu.Lock()
	if g.inUse > 0 {
		g.inUse--
	}
	g.wakeLocked()
	g.mu.Unlock()
}

// attemptAllowed 报告此刻是否应启动一轮压缩（健康降级检查）。
func (g *compactionGuard) attemptAllowed() (ok bool, wait time.Duration, reason string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if time.Now().After(g.pauseUntil) {
		return true, 0, ""
	}
	return false, time.Until(g.pauseUntil), g.pauseReason
}

// noteAttempt 记一次压缩轮的成功/失败并驱动健康降级。
func (g *compactionGuard) noteAttempt(ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if len(g.recent) < compactionHealthWindow {
		g.recent = append(g.recent, ok)
	} else {
		g.recent[g.recentIdx] = ok
		g.recentIdx = (g.recentIdx + 1) % compactionHealthWindow
	}
	if time.Now().Before(g.pauseUntil) {
		return
	}
	if len(g.recent) < compactionHealthMinSamples {
		return
	}
	fails := 0
	for _, ok := range g.recent {
		if !ok {
			fails++
		}
	}
	if float64(fails)/float64(len(g.recent)) >= compactionHealthFailRate {
		g.pauseUntil = time.Now().Add(compactionHealthPause)
		g.pauseReason = "压缩失败率过高，暂停 10 分钟让路 worker"
		// 暂停后清样本：恢复期重新积累，避免一次暂停结束立即再次触发。
		g.recent = g.recent[:0]
		g.recentIdx = 0
		log.Printf("[compaction] %s（最近窗口失败 %d/%d）", g.pauseReason, fails, compactionHealthWindow)
	}
}

// blockAllowed 报告该签名块是否允许压缩（块级失败预算）。
func (g *compactionGuard) blockAllowed(sig string) (ok bool, skipRemaining time.Duration) {
	if sig == "" {
		return true, 0
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if until, hit := g.blockSkipUntil[sig]; hit {
		if rem := time.Until(until); rem > 0 {
			return false, rem
		}
		delete(g.blockSkipUntil, sig)
		delete(g.blockFails, sig)
	}
	return true, 0
}

// noteBlockResult 记块级结果：成功清零；连续失败到预算则进入跳过期。
func (g *compactionGuard) noteBlockResult(sig string, ok bool) {
	if sig == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if ok {
		delete(g.blockFails, sig)
		delete(g.blockSkipUntil, sig)
		return
	}
	g.blockFails[sig]++
	if g.blockFails[sig] >= compactionBlockFailBudget {
		g.blockSkipUntil[sig] = time.Now().Add(compactionBlockSkipDuration)
		log.Printf("[compaction] 块 %s 连续失败 %d 次，24 小时内跳过（上游对这类输入收不了尾）",
			shortBlockSig(sig), g.blockFails[sig])
		// 保持 map 有界：超限时清掉已过期的跳过项。
		if len(g.blockSkipUntil) > compactionBlockSkipMapCap {
			now := time.Now()
			for k, until := range g.blockSkipUntil {
				if now.After(until) {
					delete(g.blockSkipUntil, k)
					delete(g.blockFails, k)
				}
			}
		}
	}
}

func shortBlockSig(sig string) string {
	if len(sig) > 16 {
		return sig[:16] + "…"
	}
	return sig
}
