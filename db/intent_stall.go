package db

// 意图停滞检测（v0.12.80，意图停滞看门狗的数据层）。
//
// 「空转」的根因之一：running 意图在 LLM 悬挂/反复重试时没有任何回收机制
// （线上实测 33 条 running 停摆，多条 tool_calls=0 挂 3~15h）。看门狗用现有
// 账本推导最近进展（零新记账）：
//   最近进展 = max(llm_usage.ts, tool_usage.ts)（按 intent_id），
//   从未有记录时退回 exploration_nodes.updated_at（领取时刻兜底）。
// 停滞超阈值 → 告警活动 + steer 提醒；与意图租约正交（租约开启时租约优先）。

import (
	"time"
)

// StalledIntent 是一条「running 但长时间无进展」的意图。
type StalledIntent struct {
	IntentID      int64
	ExplorationID int64
	TaskID        int64
	LastProgress  time.Time
}

// StalledRunningIntents 返回 state=running 且最近进展早于 cutoff 的意图。
// 只看大表的小集合（running 意图通常几十条），再按 ANY($1) 聚合取 max ——
// 避免 intent_id 无索引时的全表相关子查询。
func (d *DB) StalledRunningIntents(cutoff time.Time) ([]StalledIntent, error) {
	type row struct {
		id, expID, taskID int64
		updatedAt         time.Time
	}
	rows, err := d.Query(`
SELECT n.id, n.exploration_id, COALESCE(t.id, 0), n.updated_at
FROM exploration_nodes n
LEFT JOIN tasks t ON t.exploration_id = n.exploration_id
WHERE n.kind='intent' AND n.state='running'`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var list []row
	ids := make([]int64, 0, 64)
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.expID, &r.taskID, &r.updatedAt); err != nil {
			return nil, err
		}
		list = append(list, r)
		ids = append(ids, r.id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, nil
	}
	lastLLM := map[int64]time.Time{}
	lastTool := map[int64]time.Time{}
	if r2, err := d.Query(`SELECT intent_id, max(ts) FROM llm_usage WHERE intent_id = ANY($1) GROUP BY intent_id`, ids); err != nil {
		return nil, err
	} else {
		for r2.Next() {
			var id int64
			var ts time.Time
			if err := r2.Scan(&id, &ts); err != nil {
				_ = r2.Close()
				return nil, err
			}
			lastLLM[id] = ts
		}
		_ = r2.Close()
	}
	if r3, err := d.Query(`SELECT intent_id, max(ts) FROM tool_usage WHERE intent_id = ANY($1) GROUP BY intent_id`, ids); err != nil {
		return nil, err
	} else {
		for r3.Next() {
			var id int64
			var ts time.Time
			if err := r3.Scan(&id, &ts); err != nil {
				_ = r3.Close()
				return nil, err
			}
			lastTool[id] = ts
		}
		_ = r3.Close()
	}
	out := make([]StalledIntent, 0, 8)
	for _, r := range list {
		last := r.updatedAt
		if t := lastLLM[r.id]; t.After(last) {
			last = t
		}
		if t := lastTool[r.id]; t.After(last) {
			last = t
		}
		if last.Before(cutoff) {
			out = append(out, StalledIntent{IntentID: r.id, ExplorationID: r.expID, TaskID: r.taskID, LastProgress: last})
		}
	}
	return out, nil
}
