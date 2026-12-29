package db

import "testing"

// TestExcludedFindingNodeIDs（工程审查 P1-1 回归钉）：报告预览按导出口径剔除
// duplicate/false_positive/ignored/risk_accepted 时依赖本函数拿 node_id 集合。
func TestExcludedFindingNodeIDs(t *testing.T) {
	dsn := testDSN(t)
	d, err := Open(dsn)
	if err != nil {
		t.Skipf("postgres unavailable: %v", err)
	}
	defer d.Close()

	task, err := d.CreateTask("excluded-node-ids", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })

	es := d.Exploration(task.ExplorationID)
	node, err := es.AddNode("finding", map[string]any{"summary": "excl fixture"}, 0, "confirmed", "tester", nil)
	if err != nil {
		t.Fatal(err)
	}
	fid, err := d.AddFinding(task.ID, node, "web", "排除集合样例", "high", "s", "e", "tester", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.SetFindingStatus(fid, FindingDuplicate); err != nil {
		t.Fatal(err)
	}

	excluded, err := d.ExcludedFindingNodeIDs(task.ID, []string{FindingDuplicate})
	if err != nil {
		t.Fatal(err)
	}
	if !excluded[node] {
		t.Fatalf("duplicate 记录的 node %d 应出现在排除集合", node)
	}
	// 空任务/不存在的任务：空集合不报错。
	empty, err := d.ExcludedFindingNodeIDs(task.ID+999999, []string{FindingDuplicate})
	if err != nil || len(empty) != 0 {
		t.Fatalf("不存在的任务应返回空集合: %v %v", empty, err)
	}
}
