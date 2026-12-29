package db

// 交付门禁的数据查询（工程审查批次五 C1，内部版 v0.12.81 取长）。
//
// 「交付门禁」是确定性 checklist，不调模型：
//   report_produced     活跃 finding 的详细报告非空
//   evidence_frozen     证据冻结清单存在且与当前证据一致（server 侧算 sha256）
//   independent_review  内部版有独立复核链路；公开版降级为恒过（无复核能力）
//   attack_chain        活跃 finding 节点在探索图有入边（攻击链可回溯）
//   evidence_traceable  证据非空且可追溯（有流量绑定或已冻结哈希）

// DeliveryFinding 是交付门禁用的活跃 finding 快照（排除 duplicate/false_positive/
// ignored/risk_accepted；与报告导出口径一致）。
type DeliveryFinding struct {
	ID       int64
	Name     string
	Severity string
	Status   string
	Evidence string
	Report   string
	NodeID   *int64
}

// TaskDeliveryFindings 返回任务下活跃 finding。
func (d *DB) TaskDeliveryFindings(taskID int64) ([]DeliveryFinding, error) {
	rows, err := d.Query(`
SELECT id, name, severity, status, evidence, report, node_id
FROM findings
WHERE task_id=$1 AND status NOT IN ('duplicate','false_positive','ignored','risk_accepted')
ORDER BY id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeliveryFinding
	for rows.Next() {
		var f DeliveryFinding
		if err := rows.Scan(&f.ID, &f.Name, &f.Severity, &f.Status, &f.Evidence, &f.Report, &f.NodeID); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// FindingTrafficBindingCounts 返回每个 finding 的流量快照绑定数。
func (d *DB) FindingTrafficBindingCounts(ids []int64) (map[int64]int, error) {
	out := map[int64]int{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := d.Query(`SELECT finding_id, count(*) FROM finding_traffic_bindings WHERE finding_id = ANY($1) GROUP BY finding_id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// FindingsWithIncomingEdge 返回 node 集合中在探索图有入边（被别的节点指向）的集合。
func (d *DB) FindingsWithIncomingEdge(nodeIDs []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(nodeIDs) == 0 {
		return out, nil
	}
	rows, err := d.Query(`SELECT DISTINCT dst_id FROM exploration_edges WHERE dst_id = ANY($1)`, nodeIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}
