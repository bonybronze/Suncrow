package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestResolveScanCandidateToolRegistration(t *testing.T) {
	ts := NewToolSet(nil, "")
	if !toolNameSet(ts.WorkerTools())["resolve_scan_candidate"] {
		t.Fatal("WorkerTools missing resolve_scan_candidate")
	}
	if !toolNameSet(ts.PlannerTools())["resolve_scan_candidate"] {
		t.Fatal("PlannerTools missing resolve_scan_candidate")
	}
	if toolNameSet(ts.MainAgentTools())["resolve_scan_candidate"] {
		t.Fatal("MainAgentTools must not default-bind resolve_scan_candidate")
	}
	var seedAgents []string
	for _, seed := range BuiltinToolSeeds() {
		if seed.Key == "resolve_scan_candidate" {
			seedAgents = seed.Agents
		}
	}
	if len(seedAgents) != 2 || seedAgents[0] != "planner" || seedAgents[1] != "worker" {
		t.Fatalf("resolve_scan_candidate seed agents = %v, want [planner worker]", seedAgents)
	}
	scope, ok := BuiltinToolScope("resolve_scan_candidate")
	if !ok || scope.Scope != ToolScopeTaskRun {
		t.Fatalf("resolve_scan_candidate scope = %+v ok=%v", scope, ok)
	}
	if !strings.Contains(plannerScanCandidateRule, "resolve_scan_candidate") {
		t.Fatal("planner scan candidate rule misses resolve_scan_candidate")
	}
	guidance := scanCandidateGuidance(ts.WorkerTools())
	if !strings.Contains(guidance, "resolve_scan_candidate") || !strings.Contains(guidance, "outcome=confirmed") || !strings.Contains(guidance, "outcome=rejected") {
		t.Fatalf("scan candidate guidance = %q", guidance)
	}
	if scanCandidateGuidance(ts.MainAgentTools()) != "" {
		t.Fatal("guidance injected without the tool")
	}
}

func TestResolveScanCandidateToolPG(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTask("scan candidate resolution tool task", "verify candidates", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM scan_jobs WHERE task_id=$1`, task.ID)
		_, _ = d.Exec(`DELETE FROM findings WHERE task_id=$1`, task.ID)
		_ = d.DeleteTask(task.ID)
	})
	other, err := d.CreateTask("scan candidate resolution other task", "private", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM scan_jobs WHERE task_id=$1`, other.ID)
		_, _ = d.Exec(`DELETE FROM findings WHERE task_id=$1`, other.ID)
		_ = d.DeleteTask(other.ID)
	})

	jobID, runID := seedIntentReferenceJob(t, d, task.ID, "resolve-tool")
	confirmedID := seedIntentCandidate(t, d, jobID, runID, "tool-confirmed", "new", nil)
	rejectedID := seedIntentCandidate(t, d, jobID, runID, "tool-rejected", "new", nil)
	duplicateID := seedIntentCandidate(t, d, jobID, runID, "tool-duplicate", "new", &confirmedID)
	foreignJob, foreignRun := seedIntentReferenceJob(t, d, other.ID, "resolve-tool-foreign")
	foreignID := seedIntentCandidate(t, d, foreignJob, foreignRun, "tool-foreign", "new", nil)
	var findingID, foreignFindingID int64
	if err := d.QueryRow(`INSERT INTO findings(task_id,vulnclass,name,severity,status) VALUES($1,'test','tool finding','high','confirmed') RETURNING id`, task.ID).Scan(&findingID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`INSERT INTO findings(task_id,vulnclass,name,severity,status) VALUES($1,'test','foreign finding','high','confirmed') RETURNING id`, other.ID).Scan(&foreignFindingID); err != nil {
		t.Fatal(err)
	}

	ts := NewToolSet(d.Exploration(task.ExplorationID), "worker")
	ts.SetTaskID(task.ID)
	ts.SetAssetStore(d.Assets(), d.Companies())
	tool := ts.resolveScanCandidateTool()
	call := func(args map[string]any) (bool, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(args)
		res, err := tool.Call(context.Background(), raw, nil)
		if err != nil {
			t.Fatalf("tool call error: %v", err)
		}
		out := map[string]any{}
		text := res.Flatten()
		if !res.IsError {
			if err := json.Unmarshal([]byte(text), &out); err != nil {
				t.Fatalf("result not JSON: %v %s", err, text)
			}
		}
		return res.IsError, out
	}

	isErr, out := call(map[string]any{"candidate_id": confirmedID, "outcome": "confirmed", "finding_id": findingID, "reason": "reproduced with live payload"})
	if isErr || out["state"] != "confirmed" || out["changed"] != true || int64(out["finding_id"].(float64)) != findingID {
		t.Fatalf("confirmed call: err=%v out=%v", isErr, out)
	}
	var state string
	var storedFID *int64
	if err := d.QueryRow(`SELECT state, finding_id FROM scan_candidates WHERE id=$1`, confirmedID).Scan(&state, &storedFID); err != nil {
		t.Fatal(err)
	}
	if state != "confirmed" || storedFID == nil || *storedFID != findingID {
		t.Fatalf("stored candidate state=%q finding=%v", state, storedFID)
	}
	isErr, out = call(map[string]any{"candidate_id": confirmedID, "outcome": "confirmed", "finding_id": findingID, "reason": "reproduced with live payload"})
	if isErr || out["changed"] != false || out["idempotent"] != true {
		t.Fatalf("idempotent call: err=%v out=%v", isErr, out)
	}
	if isErr, _ := call(map[string]any{"candidate_id": confirmedID, "outcome": "rejected", "reason": "changed my mind"}); !isErr {
		t.Fatal("confirmed -> rejected was accepted")
	}

	isErr, out = call(map[string]any{"candidate_id": rejectedID, "outcome": "rejected", "finding_id": 0, "reason": "endpoint returned 404 after patch"})
	if isErr || out["state"] != "rejected" || out["changed"] != true {
		t.Fatalf("rejected call: err=%v out=%v", isErr, out)
	}
	if _, exists := out["finding_id"]; exists {
		t.Fatalf("rejected result carries finding_id: %v", out)
	}

	errorCases := map[string]map[string]any{
		"duplicate candidate": {"candidate_id": duplicateID, "outcome": "rejected", "reason": "dup"},
		"foreign candidate":   {"candidate_id": foreignID, "outcome": "rejected", "reason": "foreign"},
		"foreign finding":     {"candidate_id": seedIntentCandidate(t, d, jobID, runID, "tool-foreign-finding", "new", nil), "outcome": "confirmed", "finding_id": foreignFindingID, "reason": "wrong task finding"},
		"missing reason":      {"candidate_id": rejectedID, "outcome": "rejected", "reason": "   "},
		"oversized reason":    {"candidate_id": rejectedID, "outcome": "rejected", "reason": strings.Repeat("测", 2001)},
		"missing candidate":   {"outcome": "rejected", "reason": "no id"},
		"invalid outcome":     {"candidate_id": rejectedID, "outcome": "maybe", "reason": "bad outcome"},
		"confirmed no fid":    {"candidate_id": seedIntentCandidate(t, d, jobID, runID, "tool-no-fid", "new", nil), "outcome": "confirmed", "reason": "no finding id"},
	}
	for name, args := range errorCases {
		if isErr, out := call(args); !isErr {
			t.Errorf("%s was accepted: %v", name, out)
		}
	}
	if isErr, _ := call(map[string]any{"candidate_id": rejectedID, "outcome": "rejected", "reason": fmt.Sprintf("reason for %s", "recheck")}); isErr {
		t.Fatal("valid rejected retry after error cases failed")
	}
}
