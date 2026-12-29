package server

// 交付门禁 checklist + 证据冻结清单（工程审查批次五 C1，内部版 v0.12.81 取长）。
//
// 两个确定性 API（不调模型）：
//   POST /api/tasks/{id}/evidence-freeze  把当前活跃 findings 的 evidence 哈希冻结到
//                                          <data>/tasks/<id>/evidence-freeze.json
//   GET  /api/tasks/{id}/evidence-freeze  读回冻结清单
//   GET  /api/tasks/{id}/delivery-gate    四项门禁：报告已产出 / 证据已冻结 /
//                                          攻击链可回溯 / 证据可追溯
//
// 公开版差异（vs 内部版）：independent_review（独立复核）项降级——公开版没有
// finding_verifications/复核工具链路，该项不在清单里。后续下放复核链路时补回。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/chu0119/pojun/db"
)

const deliveryFreezeFile = "evidence-freeze.json"

type frozenFinding struct {
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	Severity       string `json:"severity"`
	EvidenceSHA256 string `json:"evidence_sha256"`
}

type evidenceFreeze struct {
	FrozenAt string          `json:"frozen_at"`
	Findings []frozenFinding `json:"findings"`
}

type deliveryGateItem struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

type deliveryGate struct {
	TaskID    string             `json:"task_id"`
	Ready     bool               `json:"ready"`
	CheckedAt time.Time          `json:"checked_at"`
	Items     []deliveryGateItem `json:"items"`
}

func evidenceSHA(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func buildEvidenceFreeze(findings []db.DeliveryFinding) *evidenceFreeze {
	fz := &evidenceFreeze{FrozenAt: time.Now().UTC().Format(time.RFC3339)}
	for _, f := range findings {
		fz.Findings = append(fz.Findings, frozenFinding{
			ID: f.ID, Name: f.Name, Severity: f.Severity, EvidenceSHA256: evidenceSHA(f.Evidence),
		})
	}
	return fz
}

func (s *Server) deliveryFreezePath(taskID string) string {
	return filepath.Join(s.m.dir, "tasks", taskID, deliveryFreezeFile)
}

func readEvidenceFreeze(path string) (*evidenceFreeze, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var fz evidenceFreeze
	if err := json.Unmarshal(b, &fz); err != nil {
		return nil, err
	}
	return &fz, nil
}

// taskEvidenceFreeze：GET 读冻结清单；POST 重新生成并写入。
func (s *Server) taskEvidenceFreeze(w http.ResponseWriter, r *http.Request) {
	pg := s.m.pg
	taskIDStr := r.PathValue("id")
	taskNum, err := strconv.ParseInt(taskIDStr, 10, 64)
	if err != nil {
		writeErr(w, 400, "invalid task id")
		return
	}
	path := s.deliveryFreezePath(taskIDStr)
	if r.Method == http.MethodGet {
		fz, err := readEvidenceFreeze(path)
		if err != nil {
			writeJSON(w, 200, map[string]any{"frozen": false})
			return
		}
		writeJSON(w, 200, map[string]any{"frozen": true, "manifest": fz})
		return
	}
	// POST：重新冻结
	findings, err := pg.TaskDeliveryFindings(taskNum)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	fz := buildEvidenceFreeze(findings)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	b, _ := json.MarshalIndent(fz, "", "  ")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"frozen": true, "manifest": fz})
}

// taskDeliveryGate 计算交付门禁四项。
func (s *Server) taskDeliveryGate(w http.ResponseWriter, r *http.Request) {
	pg := s.m.pg
	taskIDStr := r.PathValue("id")
	taskNum, err := strconv.ParseInt(taskIDStr, 10, 64)
	if err != nil {
		writeErr(w, 400, "invalid task id")
		return
	}
	findings, err := pg.TaskDeliveryFindings(taskNum)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	items := []deliveryGateItem{}
	noFindings := len(findings) == 0
	ids := make([]int64, 0, len(findings))
	for _, f := range findings {
		ids = append(ids, f.ID)
	}

	// 1) 报告已产出：每条活跃 finding 的详细报告非空。
	missingReport := 0
	for _, f := range findings {
		if strings.TrimSpace(f.Report) == "" {
			missingReport++
		}
	}
	items = append(items, deliveryGateItem{
		Key: "report_produced", Label: "报告已产出",
		OK:     !noFindings && missingReport == 0,
		Detail: gateDetail(noFindings, "无活跃漏洞", missingReport, "条活跃漏洞缺详细报告", len(findings), "条活跃漏洞均有详细报告"),
	})

	// 2) 证据已冻结：清单存在且与当前证据哈希一致。
	fz, ferr := readEvidenceFreeze(s.deliveryFreezePath(taskIDStr))
	frozenOK := false
	frozenDetail := "未生成证据冻结清单（POST /api/tasks/{id}/evidence-freeze）"
	if ferr == nil && fz != nil {
		byID := map[int64]string{}
		for _, f := range fz.Findings {
			byID[f.ID] = f.EvidenceSHA256
		}
		mismatch := 0
		for _, f := range findings {
			if byID[f.ID] != evidenceSHA(f.Evidence) {
				mismatch++
			}
		}
		switch {
		case noFindings:
			frozenDetail = "无活跃漏洞可冻结"
		case mismatch > 0:
			frozenDetail = strconv.Itoa(mismatch) + " 条漏洞证据与冻结清单不一致（证据被改动，需重新冻结）"
		default:
			frozenOK = true
			frozenDetail = "已冻结（" + fz.FrozenAt + "，" + strconv.Itoa(len(fz.Findings)) + " 条）"
		}
	}
	items = append(items, deliveryGateItem{Key: "evidence_frozen", Label: "证据已冻结", OK: frozenOK, Detail: frozenDetail})

	// 3) 攻击链已整理：活跃 finding 节点在探索图有入边。
	var nodeIDs []int64
	for _, f := range findings {
		if f.NodeID != nil {
			nodeIDs = append(nodeIDs, *f.NodeID)
		}
	}
	withEdge, _ := pg.FindingsWithIncomingEdge(nodeIDs)
	chainBad := 0
	for _, f := range findings {
		if f.NodeID == nil || !withEdge[*f.NodeID] {
			chainBad++
		}
	}
	chainOK := !noFindings && chainBad == 0
	chainDetail := gateDetail(noFindings, "无活跃漏洞", chainBad, "条活跃漏洞节点在攻击链上无入边/无节点", len(findings), "条活跃漏洞均可溯源到攻击链")
	items = append(items, deliveryGateItem{Key: "attack_chain", Label: "攻击链已整理", OK: chainOK, Detail: chainDetail})

	// 4) 证据可追溯：证据文本非空 + 有流量绑定或冻结哈希匹配。
	binds, _ := pg.FindingTrafficBindingCounts(ids)
	fzHashes := map[int64]string{}
	if fz != nil {
		for _, f := range fz.Findings {
			fzHashes[f.ID] = f.EvidenceSHA256
		}
	}
	traceBad := 0
	for _, f := range findings {
		evOK := strings.TrimSpace(f.Evidence) != ""
		linked := binds[f.ID] > 0 || fzHashes[f.ID] == evidenceSHA(f.Evidence) && evOK
		if !evOK || !linked {
			traceBad++
		}
	}
	traceOK := !noFindings && traceBad == 0
	traceDetail := gateDetail(noFindings, "无活跃漏洞", traceBad, "条活跃漏洞证据不可追溯", len(findings), "条活跃漏洞证据均可追溯")
	items = append(items, deliveryGateItem{Key: "evidence_traceable", Label: "证据可追溯", OK: traceOK, Detail: traceDetail})

	ready := true
	for _, it := range items {
		if !it.OK {
			ready = false
		}
	}
	writeJSON(w, 200, deliveryGate{TaskID: taskIDStr, Ready: ready, CheckedAt: time.Now().UTC(), Items: items})
}

func gateDetail(noFindings bool, noLabel string, bad int, badFmt string, total int, okFmt string) string {
	if noFindings {
		return noLabel
	}
	if bad > 0 {
		return strconv.Itoa(bad) + " " + badFmt
	}
	return strconv.Itoa(total) + " " + okFmt
}
