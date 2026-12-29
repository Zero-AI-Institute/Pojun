package db

// 账本类三表（llm_usage / activity / tool_usage）的按时间保留（工程审查批次一
// A2，内部版 v0.12.78 取长；v0.12.79 又把删除改成本文件的「主键游标推进」形态）。
//
// 这三张表在长跑实例上无限增长（内部版线上实测：24h 50 万次 LLM 调用即 50 万行
// llm_usage、620 万行 activity、91 万行 tool_usage，DB 膨胀到 22GB 的主因之一）。
// server_logs 与 llm_records 各有自己的保留；这里把三张也纳入统一回收，按
// `storage_ledger_keep_days`（默认 14 天，0=关闭）执行。
//
// activity 同时是「任务会话回放」的产品数据，不能像账本一样按时间一刀切：
//   - usage 行（公开版会话回放不展示，查询都带 kind IN ('usage','result') 过滤，
//     thinking 行公开版当前不写）按短保留回收，它们通常是体积大头；
//   - 其余活动行：只回收「终态且完成早于保留期」的任务（运行中/暂停/近期任务
//     的历史完整保留；transcript 文件不受影响）。
//
// 删除一律按主键 id 游标推进（id 单调递增，整轮只扫一遍表，不依赖时间索引——
// 公开版尚无内部版 v0.12.79 的 perf-index 基建，退化路径正好是安全默认）。

import (
	"context"
	"time"
)

// activityNoiseKinds 是会话回放不展示、可短保留的活动行类型。
const activityNoiseKinds = `('thinking','usage')`

// deleteBatchedBefore 循环按时间删 <before 的行，每批 ≤batch。
// 按主键 id 游标推进：id 单调递增，每批只扫「上一批水位之后」的行，整轮一遍。
func (d *DB) deleteBatchedBefore(ctx context.Context, table, tsCol string, before time.Time, batch int) (int64, error) {
	if batch <= 0 {
		batch = 1000
	}
	var total int64
	var lastID int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		var n, maxID int64
		err := d.QueryRowContext(ctx, `WITH del AS (
	DELETE FROM `+table+`
	WHERE id IN (
		SELECT id FROM `+table+` WHERE id > $1 AND `+tsCol+` < $2 ORDER BY id LIMIT $3
	)
	RETURNING id
)
SELECT count(*), COALESCE(max(id),0) FROM del`, lastID, before, batch).Scan(&n, &maxID)
		if err != nil {
			return total, err
		}
		total += n
		if n < int64(batch) || maxID <= lastID {
			return total, nil
		}
		lastID = maxID
	}
}

// DeleteLLMUsageBefore 回收早于 before 的 token 用量账本行。
func (d *DB) DeleteLLMUsageBefore(ctx context.Context, before time.Time, batch int) (int64, error) {
	return d.deleteBatchedBefore(ctx, "llm_usage", "ts", before, batch)
}

// DeleteToolUsageBefore 回收早于 before 的工具用量计数行。
func (d *DB) DeleteToolUsageBefore(ctx context.Context, before time.Time, batch int) (int64, error) {
	return d.deleteBatchedBefore(ctx, "tool_usage", "ts", before, batch)
}

// DeleteActivityNoiseBefore 回收早于 before 的 thinking/usage 活动行（会话回放不展示）。
func (d *DB) DeleteActivityNoiseBefore(ctx context.Context, before time.Time, batch int) (int64, error) {
	if batch <= 0 {
		batch = 1000
	}
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		var n int64
		err := d.QueryRowContext(ctx, `WITH del AS (
	DELETE FROM activity
	WHERE id IN (
		SELECT id FROM activity
		WHERE created_at < $1 AND kind IN `+activityNoiseKinds+`
		ORDER BY created_at, id LIMIT $2
	)
	RETURNING id
)
SELECT count(*) FROM del`, before, batch).Scan(&n)
		if err != nil {
			return total, err
		}
		total += n
		if n < int64(batch) {
			return total, nil
		}
	}
}

// DeleteTerminalTaskActivityBefore 回收「终态且完成早于 before」的任务的非
// thinking/usage 活动行（任务详情「会话」不再显示这些旧任务的历史；transcript
// 文件不受影响）。运行中/暂停/近期任务的活动行一律保留。
func (d *DB) DeleteTerminalTaskActivityBefore(ctx context.Context, before time.Time, batch int) (int64, error) {
	if batch <= 0 {
		batch = 1000
	}
	rows, err := d.QueryContext(ctx, `SELECT DISTINCT exploration_id FROM tasks
		WHERE deleted_at IS NULL AND completed_at IS NOT NULL AND completed_at < $1
		  AND status IN ('done','failed','timeout')`, before)
	if err != nil {
		return 0, err
	}
	var expIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, err
		}
		expIDs = append(expIDs, id)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()

	var total int64
	for _, expID := range expIDs {
		for {
			if err := ctx.Err(); err != nil {
				return total, err
			}
			var n int64
			err := d.QueryRowContext(ctx, `WITH del AS (
	DELETE FROM activity
	WHERE id IN (
		SELECT id FROM activity
		WHERE exploration_id = $1 AND kind NOT IN `+activityNoiseKinds+`
		ORDER BY created_at DESC LIMIT $2
	)
	RETURNING id
)
SELECT count(*) FROM del`, expID, batch).Scan(&n)
			if err != nil {
				return total, err
			}
			total += n
			if n < int64(batch) {
				break
			}
		}
	}
	return total, nil
}
