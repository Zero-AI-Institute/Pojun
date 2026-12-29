package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// testToolsetForRetire 建一个 planner 视角的 ToolSet（独立探索图，测完清理）。
func testToolsetForRetire(t *testing.T) *ToolSet {
	t.Helper()
	d := testDB(t)
	expID, err := d.CreateExploration("retire terminal", "retire terminal")
	if err != nil {
		t.Fatalf("CreateExploration: %v", err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
		d.Close()
	})
	return NewToolSet(d.Exploration(expID), "planner")
}

// v0.12.76 取长（工程审查批次二）：exhausted/blocked 终态也允许退役（用户反馈
// 「空转意图删不掉一直挂着」）——它们不会再被 worker 领取，退役=软删把噪音从
// 视图清掉。done 仍拒（走 superseded_by 语义）。
func TestRetireIntentAllowsTerminalStates(t *testing.T) {
	ts := testToolsetForRetire(t)
	fact, err := ts.ts.AddNode("fact", map[string]any{"summary": "前提失效（测试）"}, 0, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	exID, err := ts.ts.AddIntent(map[string]any{"summary": "预算耗尽的空转方向"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	blkID, err := ts.ts.AddIntent(map[string]any{"summary": "执行出错的挂起方向"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	doneID, err := ts.ts.AddIntent(map[string]any{"summary": "已完成的方向"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range []struct {
		id    int64
		state string
	}{
		{exID, "exhausted"}, {blkID, "blocked"}, {doneID, "done"},
	} {
		if err := ts.ts.SetIntentState(pair.id, pair.state); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(map[string]any{
		"ids":    []int64{exID, blkID, doneID},
		"reason": fmt.Sprintf("fact#%d 前提失效，清理空转意图", fact),
	})
	res, err := ts.retireIntent().Call(context.Background(), raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Retired []int64           `json:"retired"`
		Errors  map[string]string `json:"errors"`
	}
	if err := json.Unmarshal([]byte(res.Flatten()), &out); err != nil {
		t.Fatalf("解析：%v\n%s", err, res.Flatten())
	}
	if len(out.Retired) != 2 || out.Retired[0] != exID || out.Retired[1] != blkID {
		t.Fatalf("exhausted/blocked 应可退役，done 应拒绝：%+v", out)
	}
	if !strings.Contains(out.Errors[fmt.Sprint(doneID)], "已是终态") {
		t.Fatalf("done 退役应被拒（走 superseded_by 语义）：%+v", out.Errors)
	}
}
