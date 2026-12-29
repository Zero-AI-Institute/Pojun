package agent

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 全局信号量：并发 acquire 不超过容量；release 后可复用。
func TestCompactionGuardSemaphoreCapsConcurrency(t *testing.T) {
	g := newCompactionGuard(3)
	ctx := context.Background()
	var cur, peak int32
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := g.acquire(ctx); err != nil {
				t.Error(err)
				return
			}
			defer g.release()
			n := atomic.AddInt32(&cur, 1)
			mu.Lock()
			if n > peak {
				peak = n
			}
			mu.Unlock()
			time.Sleep(5 * time.Millisecond)
			atomic.AddInt32(&cur, -1)
		}()
	}
	wg.Wait()
	if peak > 3 {
		t.Fatalf("peak concurrency=%d, want <=3", peak)
	}
	if peak < 2 {
		t.Fatalf("peak=%d, 并发根本没发生（信号量或统计有 bug）", peak)
	}
}

// ctx 取消时 acquire 返回错误（调用方按整块失败处理）。
func TestCompactionGuardAcquireCanceled(t *testing.T) {
	g := newCompactionGuard(1)
	ctx, cancel := context.WithCancel(context.Background())
	if err := g.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	defer g.release()
	go func() { time.Sleep(10 * time.Millisecond); cancel() }()
	if err := g.acquire(ctx); err == nil {
		t.Fatal("canceled acquire should error")
		g.release()
	}
}

// 块级失败预算：连续失败 3 次进入跳过期；成功清零；过期后恢复。
func TestCompactionGuardBlockFailBudget(t *testing.T) {
	g := newCompactionGuard(2)
	sig := "test-block-sig-1"
	for i := 1; i <= 2; i++ {
		if ok, _ := g.blockAllowed(sig); !ok {
			t.Fatalf("第 %d 次失败前不应跳过", i)
		}
		g.noteBlockResult(sig, false)
	}
	if ok, _ := g.blockAllowed(sig); !ok {
		t.Fatal("2 次失败仍在预算内")
	}
	g.noteBlockResult(sig, false) // 第 3 次 → 跳过
	if ok, rem := g.blockAllowed(sig); ok || rem <= 0 {
		t.Fatalf("3 连败后应跳过: ok=%v rem=%v", ok, rem)
	}
	// 跳过期后恢复（直接把 skipUntil 拨过去，不起真实定时）。
	g.mu.Lock()
	g.blockSkipUntil[sig] = time.Now().Add(-time.Second)
	g.mu.Unlock()
	if ok, _ := g.blockAllowed(sig); !ok {
		t.Fatal("跳过期过后应恢复")
	}
	// 成功清零计数。
	g.noteBlockResult(sig, false)
	g.noteBlockResult(sig, false)
	g.noteBlockResult(sig, true)
	if ok, _ := g.blockAllowed(sig); !ok {
		t.Fatal("成功后应清零失败计数")
	}
}

// 健康降级：≥10 样本且失败率 ≥60% → 全局暂停；暂停期间 attemptAllowed=false。
func TestCompactionGuardHealthPause(t *testing.T) {
	g := newCompactionGuard(2)
	if ok, _, _ := g.attemptAllowed(); !ok {
		t.Fatal("初始应允许")
	}
	// 7 败 3 成 = 70% 失败率，10 样本 → 触发。
	for i := 0; i < 7; i++ {
		g.noteAttempt(false)
	}
	for i := 0; i < 3; i++ {
		g.noteAttempt(true)
	}
	ok, wait, reason := g.attemptAllowed()
	if ok {
		t.Fatal("高失败率后应暂停")
	}
	if wait <= 0 || wait > compactionHealthPause || reason == "" {
		t.Fatalf("wait=%v reason=%q", wait, reason)
	}
	// 暂停结束后恢复。
	g.mu.Lock()
	g.pauseUntil = time.Now().Add(-time.Second)
	g.mu.Unlock()
	if ok, _, _ := g.attemptAllowed(); !ok {
		t.Fatal("暂停结束后应恢复")
	}
	// 恢复后样本被清：几条成功不应再次触发暂停。
	for i := 0; i < 5; i++ {
		g.noteAttempt(true)
	}
	g.noteAttempt(false)
	if ok, _, _ := g.attemptAllowed(); !ok {
		t.Fatal("恢复期少量失败不应再次触发暂停（样本已清）")
	}
}

// 低失败率（<60%）不触发暂停。
func TestCompactionGuardHealthNoPauseBelowThreshold(t *testing.T) {
	g := newCompactionGuard(2)
	for i := 0; i < 5; i++ {
		g.noteAttempt(false)
	}
	for i := 0; i < 6; i++ {
		g.noteAttempt(true)
	}
	if ok, _, _ := g.attemptAllowed(); !ok {
		t.Fatal("45% 失败率不应触发暂停")
	}
}

// 并发调整：扩容立即生效；缩容不阻塞在跑调用，等待者不会被旧 channel 遗弃。
func TestCompactionGuardResizeConcurrency(t *testing.T) {
	g := newCompactionGuard(2)
	ctx := context.Background()
	if err := g.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	g.resize(1)
	// 缩容到 1：已有 1 个在跑，新的 acquire 应等待而不是死锁。
	waitCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- g.acquire(waitCtx) }()
	select {
	case err := <-done:
		t.Fatalf("缩容后在跑调用未释放就获得槽位: %v", err)
	case <-time.After(80 * time.Millisecond):
	}
	g.release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("释放后等待者获取失败: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("释放后等待者未被唤醒")
	}
	g.resize(4)
	// 扩容后最多允许 4 路并发。
	for i := 0; i < 3; i++ {
		if err := g.acquire(ctx); err != nil {
			t.Fatal(err)
		}
	}
	extraCtx, extraCancel := context.WithCancel(ctx)
	defer extraCancel()
	go func() {
		time.Sleep(80 * time.Millisecond)
		extraCancel()
	}()
	if err := g.acquire(extraCtx); err == nil {
		t.Fatal("超过新容量的 acquire 应等待直到 ctx 取消")
	}
	g.release()
	g.release()
	g.release()
	g.release()
}
