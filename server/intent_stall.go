package server

// 意图停滞看门狗（工程审查批次三 B2，内部版 v0.12.80 取长）。
//
// 「空转」的根因之一：running 意图在 LLM 悬挂/反复重试时没有任何【时间维】回收
// 机制——公开版的 idle_stop 只看「连续零写回」（模型一轮轮跑但什么都不写时不算
// idle），max_turns 是总量边界。看门狗补上时间维度：每 5 分钟扫一遍 running 意图，
// 用现有账本推导最近进展（见 db.StalledRunningIntents，零新记账），停滞超阈值
// （设置 intent_stall_minutes，默认 120，0=关）→
//   ① 写一条可见告警活动（kind=stall_watchdog，is_error）
//   ② SteerWork 提醒该意图「先写回或结束」
// 同意图每小时最多提醒一次。
//
// 与内部版的差异：内部版在 intent_lease_enabled（意图租约）开启时跳过本看门狗；
// 公开版没有租约机制，本看门狗是唯一的时间维兜底，不存在跳过分支。

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"sync"
	"time"

	"github.com/chu0119/pojun/db"
)

const (
	defaultIntentStallMinutes = 120
	intentStallTickInterval   = 5 * time.Minute
	intentStallWarnEvery      = time.Hour

	settingIntentStallMinutes = "intent_stall_minutes"
)

var (
	stallWarnMu sync.Mutex
	stallWarned = map[int64]time.Time{}
)

// intentStallMinutes 读设置（0=关，上限 1440）。
func (e *Engine) intentStallMinutes() int {
	if e == nil || e.m == nil || e.m.pg == nil {
		return 0
	}
	if v, ok, err := e.m.pg.GetSetting(settingIntentStallMinutes); err == nil && ok {
		if n, err := strconv.Atoi(v); err == nil {
			if n < 0 {
				return 0
			}
			if n > 1440 {
				return 1440
			}
			return n
		}
	}
	return defaultIntentStallMinutes
}

// startIntentStallLoop 后台巡检（由 Server.New 启动）。
func (e *Engine) startIntentStallLoop(ctx context.Context) {
	if e == nil {
		return
	}
	t := time.NewTicker(intentStallTickInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			e.intentStallTick(now)
		}
	}
}

// intentStallTick 一次巡检。返回本轮新告警的意图数（测试用）。
func (e *Engine) intentStallTick(now time.Time) int {
	if e == nil || e.m == nil || e.m.pg == nil {
		return 0
	}
	mins := e.intentStallMinutes()
	if mins <= 0 {
		return 0
	}
	cutoff := now.Add(-time.Duration(mins) * time.Minute)
	stalled, err := e.m.pg.StalledRunningIntents(cutoff)
	if err != nil {
		log.Printf("[stall-watchdog] 查询失败: %v", err)
		return 0
	}
	warnedNow := 0
	for _, s := range stalled {
		stallWarnMu.Lock()
		last, seen := stallWarned[s.IntentID]
		if seen && now.Sub(last) < intentStallWarnEvery {
			stallWarnMu.Unlock()
			continue
		}
		stallWarned[s.IntentID] = now
		stallWarnMu.Unlock()

		since := now.Sub(s.LastProgress)
		summary := fmt.Sprintf("意图 #%d 已 %s 无进展（最近进展 %s，阈值 %d 分钟）—— 平台停滞看门狗",
			s.IntentID, since.Truncate(time.Minute), s.LastProgress.Format("01-02 15:04"), mins)
		log.Printf("[stall-watchdog] %s", summary)
		// ① 可见告警活动
		if s.ExplorationID > 0 {
			es := e.m.pg.Exploration(s.ExplorationID)
			id := s.IntentID
			if _, err := es.AppendActivity(db.Activity{
				NodeID:  &id,
				Worker:  "system",
				Kind:    "stall_watchdog",
				IsError: true,
				Summary: summary,
				Detail:  "看门狗只提醒不强制结束；可 kill_work 或等它自行写回。",
			}); err != nil {
				log.Printf("[stall-watchdog] 写告警活动失败 intent=%d: %v", s.IntentID, err)
			}
		}
		// ② steer 提醒（work 不在跑时忽略——那种 running 是书签残留，启动清扫会处理）
		if err := e.SteerWork(s.IntentID, "【平台停滞提醒】本意图已较长时间没有任何模型/工具进展。请立即把已确认的结论写回（record_fact/report_finding），或者结束本意图；不要继续空转重试同一个失败方向。"); err != nil {
			_ = err // work 不在运行中：不打断
		}
		warnedNow++
	}
	// 清理已结束意图的提醒记录（防止 map 无限增长）。
	stallWarnMu.Lock()
	if len(stallWarned) > 512 {
		for id, at := range stallWarned {
			if now.Sub(at) > 2*intentStallWarnEvery {
				delete(stallWarned, id)
			}
		}
	}
	stallWarnMu.Unlock()
	return warnedNow
}

// resetStallWarned 测试辅助：清空去重表。
func resetStallWarned() {
	stallWarnMu.Lock()
	stallWarned = map[int64]time.Time{}
	stallWarnMu.Unlock()
}
