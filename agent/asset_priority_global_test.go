package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/LCUstiEcho/suncrow/db"
)

func TestRecomputeGlobalAssetPrioritiesIsTaskIndependent(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	marker := fmt.Sprintf("global-priority-%d", time.Now().UnixNano())

	var companyID int64
	if err := d.QueryRow(`INSERT INTO companies(name,nkey) VALUES($1,$1) RETURNING id`, marker).Scan(&companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM companies WHERE id=$1`, companyID) })

	var assetID int64
	domain := marker + ".example.test"
	if err := d.QueryRow(`INSERT INTO assets(type,domain,root_domain,company_id) VALUES('subdomain',$1,$1,$2) RETURNING id`,
		domain, companyID).Scan(&assetID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM assets WHERE id=$1`, assetID) })

	result, err := RecomputeGlobalAssetPriorities(context.Background(), d.Assets(), &companyID, false)
	if err != nil {
		t.Fatal(err)
	}
	if result.AssetCount != 1 || result.EntryCount < 1 {
		t.Fatalf("refresh result=%+v, want one asset and at least one entry", result)
	}

	entries, total, err := d.Assets().ListGlobalAssetPriorityExplanations(&companyID, false, 50, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total < 1 || len(entries) < 1 {
		t.Fatalf("persisted global entries total=%d len=%d, want at least one", total, len(entries))
	}
	var stored *json.RawMessage
	for i := range entries {
		if entries[i].AssetID == assetID {
			stored = &entries[i].Reasons
			break
		}
	}
	if stored == nil {
		t.Fatalf("refreshed score for asset %d was not persisted", assetID)
	}
	var reasons []map[string]any
	if err := json.Unmarshal(*stored, &reasons); err != nil {
		t.Fatal(err)
	}
	if len(reasons) == 0 {
		t.Fatal("global score has no selection reason")
	}
	if _, ok := reasons[0]["recommended_actions"]; ok {
		t.Fatalf("task-specific recommended_actions leaked into global score: %s", string(*stored))
	}

	single, err := RecomputeGlobalAssetPriorityByID(context.Background(), d.Assets(), assetID)
	if err != nil {
		t.Fatal(err)
	}
	if single.AssetCount != 1 || single.EntryCount < 1 {
		t.Fatalf("single-asset refresh result=%+v, want one asset and at least one entry", single)
	}
	if _, err := RecomputeGlobalAssetPriorityByID(context.Background(), d.Assets(), 999999999999); !errors.Is(err, ErrAssetPriorityNotFound) {
		t.Fatalf("missing asset error=%v, want ErrAssetPriorityNotFound", err)
	}
}

func TestPriorityCandidatesBlockInjectsStoredSnapshotsAndMarksBlockedActions(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	marker := fmt.Sprintf("planner-priority-%d", time.Now().UnixNano())
	var companyID int64
	if err := d.QueryRow(`INSERT INTO companies(name,nkey) VALUES($1,$1) RETURNING id`, marker).Scan(&companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM companies WHERE id=$1`, companyID) })
	assetIDs := make([]int64, 0, priorityMinimumScopeTargets)
	for i := 0; i < priorityMinimumScopeTargets; i++ {
		domain := marker + ".example.test"
		if i > 0 {
			domain = fmt.Sprintf("%s-%d.example.test", marker, i)
		}
		var assetID int64
		if err := d.QueryRow(`INSERT INTO assets(type,domain,root_domain,company_id) VALUES('subdomain',$1,$1,$2) RETURNING id`,
			domain, companyID).Scan(&assetID); err != nil {
			t.Fatal(err)
		}
		assetIDs = append(assetIDs, assetID)
	}
	assetID := assetIDs[0]
	t.Cleanup(func() {
		for _, id := range assetIDs {
			_, _ = d.Exec(`DELETE FROM assets WHERE id=$1`, id)
		}
	})
	if _, err := RecomputeGlobalAssetPriorities(context.Background(), d.Assets(), &companyID, false); err != nil {
		t.Fatal(err)
	}
	task, err := d.CreateTask("planner priority block", "probe approved asset", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM tasks WHERE id=$1`, task.ID)
		_, _ = d.Exec(`DELETE FROM explorations WHERE id=$1`, task.ExplorationID)
	})
	if _, err := d.Exec(`INSERT INTO task_scope(task_id,kind,company_id,source,approved_by_operator,approved_by,approved_at)
VALUES($1,'company',$2,'manual',true,'tester',now())`, task.ID, companyID); err != nil {
		t.Fatal(err)
	}
	ts := &ToolSet{as: d.Assets(), taskID: task.ID}
	block := ts.priorityCandidatesBlock(context.Background(), 5)
	if block == "" || !strings.Contains(block, marker+".example.test") || !strings.Contains(block, "basis=inspection_only") {
		t.Fatalf("planner priority block missing stored candidate:\n%s", block)
	}
	if _, err := d.Assets().RecordAssetEntryAction(db.AssetEntryActionInput{
		AssetID: assetID, ActionType: "review_profile_gaps", Result: "blocked",
		ExecutedAt: func() *time.Time { now := time.Now().UTC(); return &now }(),
		ErrorText:  "policy denied",
	}); err != nil {
		t.Fatal(err)
	}
	block = ts.priorityCandidatesBlock(context.Background(), 5)
	if !strings.Contains(block, "BLOCKED ") || !strings.Contains(block, "policy denied") {
		t.Fatalf("planner priority block did not explain blocked candidate:\n%s", block)
	}
}

func TestPriorityQueueSkippedForSmallTaskScope(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	marker := fmt.Sprintf("small-scope-priority-%d", time.Now().UnixNano())
	var companyID int64
	if err := d.QueryRow(`INSERT INTO companies(name,nkey) VALUES($1,$1) RETURNING id`, marker).Scan(&companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM companies WHERE id=$1`, companyID) })
	task, err := d.CreateTask("small scope priority", "inspect the tiny approved scope", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM tasks WHERE id=$1`, task.ID)
		_, _ = d.Exec(`DELETE FROM explorations WHERE id=$1`, task.ExplorationID)
	})
	if _, err := d.Exec(`INSERT INTO task_scope(task_id,kind,company_id,source,approved_by_operator,approved_by,approved_at)
VALUES($1,'company',$2,'manual',true,'tester',now())`, task.ID, companyID); err != nil {
		t.Fatal(err)
	}

	var assetIDs []int64
	addAsset := func(domain string) {
		t.Helper()
		var id int64
		if err := d.QueryRow(`INSERT INTO assets(type,domain,root_domain,company_id) VALUES('subdomain',$1,$1,$2) RETURNING id`,
			domain, companyID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		assetIDs = append(assetIDs, id)
	}
	t.Cleanup(func() {
		for _, id := range assetIDs {
			_, _ = d.Exec(`DELETE FROM assets WHERE id=$1`, id)
		}
	})

	addAsset(marker + ".example.test")
	addAsset(marker + "-2.example.test")

	ts := &ToolSet{as: d.Assets(), taskID: task.ID}
	if ts.taskPriorityEnabled() {
		t.Fatal("priority queue reported enabled for a 2-target task scope")
	}
	if block := ts.priorityCandidatesBlock(context.Background(), 5); block != "" {
		t.Fatalf("small task scope still received priority block:\n%s", block)
	}
	if strings.Contains(plannerSystem("goal", "/data", "/work", ts.taskPriorityEnabled()), "[Code-owned asset-priority decision gate]") {
		t.Fatal("small task scope still received the priority decision gate")
	}
	toolNames := func(priorityEnabled bool) map[string]bool {
		names := map[string]bool{}
		for _, tool := range ts.DropPriorityTools(ts.PlannerTools(), priorityEnabled) {
			names[tool.Name()] = true
		}
		return names
	}
	for _, name := range []string{"list_priority_entries", "get_priority_explanation", "record_priority_decision"} {
		if toolNames(false)[name] {
			t.Fatalf("small task scope still exposes priority tool %s", name)
		}
	}

	queued, err := ts.listPriorityEntries().Call(context.Background(), json.RawMessage(`{"limit":5}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if queued.IsError || len(queued.Content) == 0 {
		t.Fatalf("list_priority_entries returned error: %+v", queued)
	}
	var payload struct {
		Enabled          bool              `json:"enabled"`
		ScopeTargetCount int               `json:"scope_target_count"`
		Candidates       []json.RawMessage `json:"candidates"`
	}
	if err := json.Unmarshal([]byte(queued.Content[0].Text), &payload); err != nil {
		t.Fatalf("decode disabled priority payload: %v\n%s", err, queued.Content[0].Text)
	}
	if payload.Enabled || payload.ScopeTargetCount != 2 || len(payload.Candidates) != 0 {
		t.Fatalf("small scope payload = %+v, want disabled with 2 targets and no candidates", payload)
	}
	for _, id := range assetIDs {
		var scoreCount int
		if err := d.QueryRow(`SELECT count(*) FROM asset_entry_scores es
JOIN asset_refs ar ON ar.id=es.asset_ref_id AND ar.plane='external'
WHERE ar.local_id=$1`, id).Scan(&scoreCount); err != nil {
			t.Fatal(err)
		}
		if scoreCount != 0 {
			t.Fatalf("disabled priority queue still stored %d score rows for asset %d", scoreCount, id)
		}
	}

	// The explicit operator refresh keeps working below the threshold.
	refreshed, err := RecomputePriorityEntries(context.Background(), d.Assets(), task.ID, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(refreshed), `"candidates"`) {
		t.Fatalf("explicit refresh did not evaluate candidates: %s", string(refreshed))
	}

	// Reaching the threshold re-enables the queue, block, gate, and tools.
	addAsset(marker + "-3.example.test")
	addAsset(marker + "-4.example.test")
	addAsset(marker + "-5.example.test")
	if _, err := RecomputeGlobalAssetPriorities(context.Background(), d.Assets(), &companyID, false); err != nil {
		t.Fatal(err)
	}
	if !ts.taskPriorityEnabled() {
		t.Fatalf("priority queue stayed disabled at %d distinct targets", priorityMinimumScopeTargets)
	}
	block := ts.priorityCandidatesBlock(context.Background(), 5)
	if block == "" || !strings.Contains(block, marker+".example.test") {
		t.Fatalf("threshold-sized task scope missing priority block:\n%s", block)
	}
	if !strings.Contains(plannerSystem("goal", "/data", "/work", ts.taskPriorityEnabled()), "[Code-owned asset-priority decision gate]") {
		t.Fatal("threshold-sized task scope missing the priority decision gate")
	}
	for _, name := range []string{"list_priority_entries", "get_priority_explanation", "record_priority_decision"} {
		if !toolNames(true)[name] {
			t.Fatalf("threshold-sized task scope missing priority tool %s", name)
		}
	}
}

func TestRecomputeGlobalAssetPrioritiesByIDsScoresBatch(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	marker := fmt.Sprintf("priority-batch-%d", time.Now().UnixNano())
	var companyID int64
	if err := d.QueryRow(`INSERT INTO companies(name,nkey) VALUES($1,$1) RETURNING id`, marker).Scan(&companyID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM companies WHERE id=$1`, companyID) })

	assetIDs := make([]int64, 0, 2)
	for i := 0; i < 2; i++ {
		var id int64
		domain := fmt.Sprintf("%s-%d.example.test", marker, i)
		if err := d.QueryRow(`INSERT INTO assets(type,domain,root_domain,company_id) VALUES('subdomain',$1,$1,$2) RETURNING id`,
			domain, companyID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		assetIDs = append(assetIDs, id)
	}
	t.Cleanup(func() {
		for _, id := range assetIDs {
			_, _ = d.Exec(`DELETE FROM assets WHERE id=$1`, id)
		}
	})

	processed, err := RecomputeGlobalAssetPrioritiesByIDsWithReason(context.Background(), d.Assets(),
		[]int64{assetIDs[0], assetIDs[1], 999999999999}, "batch_test_reason")
	if err != nil {
		t.Fatal(err)
	}
	if processed != 2 {
		t.Fatalf("processed = %d, want 2 existing assets", processed)
	}
	for _, id := range assetIDs {
		var scoreCount int
		if err := d.QueryRow(`SELECT count(*) FROM asset_entry_scores es
JOIN asset_refs ar ON ar.id=es.asset_ref_id AND ar.plane='external'
WHERE ar.local_id=$1`, id).Scan(&scoreCount); err != nil {
			t.Fatal(err)
		}
		if scoreCount == 0 {
			t.Fatalf("asset %d received no score rows from the batch recompute", id)
		}
	}
	var reason string
	if err := d.QueryRow(`SELECT h.trigger_reason FROM asset_entry_score_history h
JOIN asset_entry_scores es ON es.score_id=h.score_id
JOIN asset_refs ar ON ar.id=es.asset_ref_id
WHERE ar.local_id=$1 ORDER BY h.history_id DESC LIMIT 1`, assetIDs[0]).Scan(&reason); err != nil {
		t.Fatal(err)
	}
	if reason != "batch_test_reason" {
		t.Fatalf("batch history trigger reason = %q, want batch_test_reason", reason)
	}
}
