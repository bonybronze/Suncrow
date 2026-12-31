package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/LCUstiEcho/suncrow/db"
	"github.com/LCUstiEcho/suncrow/intercept"
)

func retestContextTool(t *testing.T, s *Server) actool.CoreTool {
	t.Helper()
	for _, tool := range s.findingRetestTools() {
		if tool.Name() == "get_finding_retest_context" {
			return tool
		}
	}
	t.Fatal("get_finding_retest_context tool not found")
	return nil
}

func parseRetestEvidenceBinding(t *testing.T, raw []byte) int64 {
	t.Helper()
	var out db.FindingTraffic
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Bindings) != 1 {
		t.Fatalf("bindings = %+v", out.Bindings)
	}
	if out.Bindings[0].Snapshot.ReqHead != "" || out.Bindings[0].Snapshot.RespHead != "" {
		t.Fatal("traffic summary leaked decrypted heads")
	}
	return out.Bindings[0].ID
}

func TestRetestContextReadsCurrentBoundEvidenceBySession(t *testing.T) {
	s, finding, req := trafficEvidenceServer(t)
	if err := s.seedFindingRetester(); err != nil {
		t.Fatal(err)
	}
	body := append(bytes.Repeat([]byte("a"), 8191), []byte("中")...)
	body = append(body, bytes.Repeat([]byte("z"), 100)...)
	seedServerEvidenceFlow(t, s, "retest-evidence", body)
	base := fmt.Sprintf("/api/exploration/findings/%d/traffic", finding.FindingID)
	w := req("POST", base, `{"traffic_refs":[{"traffic_id":"retest-evidence","role":"proof","note":"original PoC"}]}`)
	if w.Code != 200 {
		t.Fatalf("bind evidence: %d %s", w.Code, w.Body)
	}
	bindingID := parseRetestEvidenceBinding(t, w.Body.Bytes())
	current, err := s.m.pg.GetFindingTraffic(context.Background(), finding.FindingID)
	if err != nil {
		t.Fatal(err)
	}

	retest, conv, created, err := s.m.pg.CreateFindingRetest(context.Background(), finding.FindingID, "compare the original request")
	if err != nil || !created || conv == nil {
		t.Fatalf("create retest: created=%v conv=%v err=%v", created, conv, err)
	}
	var snapshotText string
	if err := s.m.pg.QueryRow(`SELECT snapshot::text FROM finding_retests WHERE id=$1`, retest.ID).Scan(&snapshotText); err != nil {
		t.Fatal(err)
	}
	var snapshot struct {
		EvidenceVersion *int64 `json:"evidence_version"`
	}
	if err := json.Unmarshal([]byte(snapshotText), &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.EvidenceVersion == nil || *snapshot.EvidenceVersion != current.Version {
		t.Fatalf("snapshot evidence_version = %v, want %d", snapshot.EvidenceVersion, current.Version)
	}
	for _, forbidden := range []string{"req_head", "resp_head", "req_body", "resp_body"} {
		if strings.Contains(snapshotText, `"`+forbidden+`"`) {
			t.Fatalf("retest snapshot copied traffic field %q: %s", forbidden, snapshotText)
		}
	}

	tool := retestContextTool(t, s)
	ctx := intercept.WithConvID(context.Background(), conv.ID)
	call := func(input string) actool.Result {
		t.Helper()
		res, err := tool.Call(ctx, json.RawMessage(input), nil)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := call(`{}`)
	if res.IsError {
		t.Fatalf("context summary: %s", res.Flatten())
	}
	var summary struct {
		Traffic         db.FindingTraffic `json:"traffic"`
		EvidenceChanged bool              `json:"evidence_changed"`
	}
	if err := json.Unmarshal([]byte(res.Flatten()), &summary); err != nil {
		t.Fatal(err)
	}
	if summary.EvidenceChanged || len(summary.Traffic.Bindings) != 1 || summary.Traffic.Bindings[0].ID != bindingID {
		t.Fatalf("summary = %+v", summary)
	}
	if strings.Contains(res.Flatten(), `"req_head"`) || strings.Contains(res.Flatten(), `"resp_head"`) {
		t.Fatalf("no-argument context leaked headers: %s", res.Flatten())
	}

	res = call(fmt.Sprintf(`{"binding_id":"%d"}`, bindingID))
	if res.IsError {
		t.Fatalf("binding headers: %s", res.Flatten())
	}
	var headers struct {
		Binding db.FindingTrafficBinding `json:"binding"`
	}
	if err := json.Unmarshal([]byte(res.Flatten()), &headers); err != nil {
		t.Fatal(err)
	}
	if headers.Binding.Snapshot.ReqHead == "" || headers.Binding.Snapshot.RespHead == "" {
		t.Fatalf("decrypted headers missing: %+v", headers.Binding.Snapshot)
	}

	res = call(fmt.Sprintf(`{"binding_id":"%d","side":"response","offset":0,"length":8192}`, bindingID))
	if res.IsError {
		t.Fatalf("body page: %s", res.Flatten())
	}
	var page struct {
		Head string          `json:"head"`
		Body evidencePreview `json:"body"`
	}
	if err := json.Unmarshal([]byte(res.Flatten()), &page); err != nil {
		t.Fatal(err)
	}
	if page.Head == "" || !page.Body.Truncated || page.Body.NextOffset != 8191 || strings.ContainsRune(page.Body.Content, '\uFFFD') {
		t.Fatalf("UTF-8 page boundary = %+v", page.Body)
	}
	res = call(fmt.Sprintf(`{"binding_id":"%d","side":"response","offset":%d,"length":32}`, bindingID, page.Body.NextOffset))
	if res.IsError {
		t.Fatalf("second body page: %s", res.Flatten())
	}
	if err := json.Unmarshal([]byte(res.Flatten()), &page); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(page.Body.Content, "中") {
		t.Fatalf("second page did not preserve the multibyte rune: %q", page.Body.Content)
	}

	f, err := s.m.pg.GetFinding(finding.FindingID)
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.m.pg.GetTask(*f.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.evidenceStore().Record(context.Background(), db.RecordFindingInput{
		TaskID: task.ID, ExplorationID: task.ExplorationID, Worker: "test", VulnClass: "OTHER", Summary: "other finding", Severity: "low",
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	seedServerEvidenceFlow(t, s, "other-evidence", []byte("belongs to the other finding"))
	w = req("POST", fmt.Sprintf("/api/exploration/findings/%d/traffic", other.FindingID),
		`{"traffic_refs":[{"traffic_id":"other-evidence","role":"proof"}]}`)
	if w.Code != 200 {
		t.Fatalf("bind other evidence: %d %s", w.Code, w.Body)
	}
	otherBindingID := parseRetestEvidenceBinding(t, w.Body.Bytes())
	res = call(fmt.Sprintf(`{"binding_id":"%d","side":"request"}`, otherBindingID))
	if !res.IsError {
		t.Fatal("retest context accepted a binding owned by another finding")
	}

	seedServerEvidenceFlow(t, s, "retest-evidence-2", []byte("new evidence after retest creation"))
	w = req("POST", base, `{"traffic_refs":[{"traffic_id":"retest-evidence-2","role":"supporting"}]}`)
	if w.Code != 200 {
		t.Fatalf("bind changed evidence: %d %s", w.Code, w.Body)
	}
	res = call(`{}`)
	if res.IsError {
		t.Fatalf("changed evidence summary: %s", res.Flatten())
	}
	if err := json.Unmarshal([]byte(res.Flatten()), &summary); err != nil {
		t.Fatal(err)
	}
	if !summary.EvidenceChanged || len(summary.Traffic.Bindings) != 2 {
		t.Fatalf("evidence change not reported: %+v", summary)
	}
}

func TestFindingRetestContextToolUpgradePreservesCustomization(t *testing.T) {
	s, _ := newRetestServer(t)
	pg := s.m.pg
	old, err := pg.GetTool("get_finding_retest_context")
	if err != nil || old == nil {
		t.Fatal("missing retest context tool", err)
	}
	bindings, _ := json.Marshal([]string{db.FindingRetestAgentKey})
	t.Cleanup(func() {
		_ = pg.UpdateTool(old.Key, old.Description, old.Schema, bindings, old.Enabled)
		_ = pg.SetSetting("finding_retest_context_evidence_v1", "true")
	})
	customSchema := json.RawMessage(`{"type":"object","properties":{"comment":{"type":"string","description":"operator note"}},"required":["comment"]}`)
	if err := pg.UpdateTool(old.Key, "operator-customized description", customSchema, bindings, false); err != nil {
		t.Fatal(err)
	}
	if err := pg.SetSetting("finding_retest_context_evidence_v1", "false"); err != nil {
		t.Fatal(err)
	}
	if err := s.upgradeFindingRetestContextTool(); err != nil {
		t.Fatal(err)
	}
	got, err := pg.GetTool(old.Key)
	if err != nil {
		t.Fatal(err)
	}
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(got.Schema, &schema); err != nil {
		t.Fatal(err)
	}
	if got.Enabled || got.Description != "operator-customized description" ||
		len(schema.Required) != 1 || schema.Required[0] != "comment" ||
		len(schema.Properties["comment"]) == 0 || len(schema.Properties["binding_id"]) == 0 ||
		len(schema.Properties["side"]) == 0 || len(schema.Properties["offset"]) == 0 || len(schema.Properties["length"]) == 0 {
		t.Fatalf("upgrade lost customization or missed properties: %+v", got)
	}
}
