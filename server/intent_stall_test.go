package server

import (
	"testing"
	"time"
)

// 工程审查批次三 B2（内部版 v0.12.80 取长）：停滞看门狗——running 意图超阈值
// 无进展 → 写告警活动 + 去重；阈值 0=关闭。公开版无意图租约，看门狗是唯一
// 时间维兜底，无租约跳过分支。
func TestIntentStallTickWarnsAndDedups(t *testing.T) {
	s, _, _ := trafficEvidenceServer(t)
	pg := s.m.pg
	if pg == nil {
		t.Skip("no pg")
	}
	resetStallWarned()
	prevMins, hadMins, _ := pg.GetSetting("intent_stall_minutes")
	t.Cleanup(func() {
		if hadMins {
			_ = pg.SetSetting("intent_stall_minutes", prevMins)
		} else {
			_, _ = pg.Exec(`DELETE FROM settings WHERE key='intent_stall_minutes'`)
		}
		resetStallWarned()
	})
	_ = pg.SetSetting("intent_stall_minutes", "60")

	var expID int64
	if err := pg.QueryRow(`INSERT INTO explorations(goal) VALUES ('stall-watchdog-test') RETURNING id`).Scan(&expID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pg.Exec(`DELETE FROM explorations WHERE id=$1`, expID) })
	var nID int64
	old := time.Now().Add(-3 * time.Hour)
	if err := pg.QueryRow(`INSERT INTO exploration_nodes(exploration_id, kind, state, updated_at) VALUES ($1,'intent','running',$2) RETURNING id`, expID, old).Scan(&nID); err != nil {
		t.Fatal(err)
	}

	if n := s.engine.intentStallTick(time.Now()); n < 1 {
		t.Fatalf("停滞意图应告警（至少本用例的 1 条），got %d", n)
	}
	var cnt int
	if err := pg.QueryRow(`SELECT count(*) FROM activity WHERE node_id=$1 AND kind='stall_watchdog'`, nID).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 1 {
		t.Fatalf("告警活动条数=%d, want 1", cnt)
	}
	// 去重：同一意图 1 小时内不重复告警（共享库可能有别的遗留意图，按本用例节点计数）。
	s.engine.intentStallTick(time.Now())
	if err := pg.QueryRow(`SELECT count(*) FROM activity WHERE node_id=$1 AND kind='stall_watchdog'`, nID).Scan(&cnt); err != nil {
		t.Fatal(err)
	}
	if cnt != 1 {
		t.Fatalf("去重失败：本用例 node 告警活动=%d, want 1", cnt)
	}
	// 阈值 0 = 关闭。
	_ = pg.SetSetting("intent_stall_minutes", "0")
	resetStallWarned()
	if n := s.engine.intentStallTick(time.Now()); n != 0 {
		t.Fatalf("阈值 0 应关闭，warned=%d", n)
	}
}
