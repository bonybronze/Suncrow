package db

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func makeDedupeFinding(t *testing.T, d *DB, taskID int64, vuln, tag string, refs ...int64) int64 {
	t.Helper()
	stamp := time.Now().UnixNano()
	id, err := d.AddFinding(taskID, 0, vuln, fmt.Sprintf("dedupe %s %d", tag, stamp), SeverityMedium,
		"summary", "evidence "+tag, "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.DeleteFinding(id) })
	for _, refID := range refs {
		if _, err := d.Exec(`INSERT INTO finding_asset_refs(finding_id, asset_ref_id, source_kind) VALUES ($1,$2,'test')`, id, refID); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func pendingRuleSuggestionsForIDs(t *testing.T, d *DB, ids []int64) []*FindingCaseSuggestion {
	t.Helper()
	rows, err := d.Query(`SELECT `+findingCaseSuggestionCols+` FROM finding_case_suggestions
WHERE state='pending' AND source='rule' AND relation_kind=$1
  AND (finding_id = ANY($2::bigint[]) OR other_finding_ids && $2::bigint[])
ORDER BY id DESC`, CaseRelationSameRootCause, ids)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []*FindingCaseSuggestion
	for rows.Next() {
		s, err := scanFindingCaseSuggestion(rows)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestFindingCaseRuleSuggestionSurvivesFindingEvidenceChanges(t *testing.T) {
	d := newFindingCaseTestDB(t)
	resetFindingCaseRuleScanCursors(t, d)
	setFindingCaseRuleAutoAcceptForTest(t, d, false)
	_, _, task, refID := phase3IssueFixture(t, d, "sugg-stable-evidence")
	vuln := fmt.Sprintf("sugg-stable-evidence-%d", time.Now().UnixNano())
	f1 := makeDedupeFinding(t, d, task.ID, vuln, "f1", refID)
	f2 := makeDedupeFinding(t, d, task.ID, vuln, "f2", refID)
	ids := []int64{f1, f2}

	if _, err := d.RunFindingCaseRuleSuggestions(50); err != nil {
		t.Fatal(err)
	}
	first := pendingRuleSuggestionsForIDs(t, d, ids)
	if len(first) != 1 {
		t.Fatalf("pending rule suggestions = %d, want 1", len(first))
	}
	originalID := first[0].ID

	if _, err := d.Exec(`UPDATE findings SET evidence_version=evidence_version+1, report_evidence_version=report_evidence_version+1 WHERE id=$1`, f1); err != nil {
		t.Fatal(err)
	}
	resetFindingCaseRuleScanCursors(t, d)
	if _, err := d.RunFindingCaseRuleSuggestions(50); err != nil {
		t.Fatal(err)
	}
	second := pendingRuleSuggestionsForIDs(t, d, ids)
	if len(second) != 1 || second[0].ID != originalID {
		t.Fatalf("evidence version change produced duplicate pending suggestions: %+v", second)
	}
}

func TestFindingCaseRuleTargetSuggestionSurvivesCaseVersionChanges(t *testing.T) {
	d := newFindingCaseTestDB(t)
	resetFindingCaseRuleScanCursors(t, d)
	setFindingCaseRuleAutoAcceptForTest(t, d, false)
	_, _, task, refID := phase3IssueFixture(t, d, "sugg-stable-case")
	vuln := fmt.Sprintf("sugg-stable-case-%d", time.Now().UnixNano())
	f1 := makeDedupeFinding(t, d, task.ID, vuln, "f1", refID)
	f2 := makeDedupeFinding(t, d, task.ID, vuln, "f2", refID)
	c, err := d.CreateGlobalFindingCase("tester", "", "", []int64{f1, f2}, []FindingCaseRelationInput{
		{FindingA: f1, FindingB: f2, RelationKind: CaseRelationSameRootCause, Rationale: "seed case"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM finding_cases WHERE id=$1`, c.ID) })
	f3 := makeDedupeFinding(t, d, task.ID, vuln, "f3", refID)
	ids := []int64{f1, f2, f3}

	if _, err := d.RunFindingCaseRuleSuggestions(50); err != nil {
		t.Fatal(err)
	}
	first := pendingRuleSuggestionsForIDs(t, d, []int64{f3})
	if len(first) != 1 || first[0].TargetCaseID == nil || *first[0].TargetCaseID != c.ID {
		t.Fatalf("expected one targeted pending suggestion for case %d, got %+v", c.ID, first)
	}
	originalID := first[0].ID

	if _, err := d.Exec(`UPDATE finding_cases SET version=version+25, member_count=member_count WHERE id=$1`, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE findings SET evidence_version=evidence_version+1 WHERE id=$1`, f3); err != nil {
		t.Fatal(err)
	}
	resetFindingCaseRuleScanCursors(t, d)
	if _, err := d.RunFindingCaseRuleSuggestions(50); err != nil {
		t.Fatal(err)
	}
	second := pendingRuleSuggestionsForIDs(t, d, []int64{f3})
	if len(second) != 1 || second[0].ID != originalID {
		t.Fatalf("case version/member changes produced duplicate pending suggestions: %+v", second)
	}

	// Once accepted, the same proposal must not be raised again even after
	// further finding/case version churn.
	decided, err := d.DecideFindingCaseSuggestion(originalID, true, "tester", "merge tail")
	if err != nil || decided.State != SuggestionStateAccepted {
		t.Fatalf("accept targeted suggestion: %+v err=%v", decided, err)
	}
	if _, err := d.Exec(`UPDATE finding_cases SET version=version+30 WHERE id=$1`, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE findings SET evidence_version=evidence_version+1 WHERE id=$1`, f3); err != nil {
		t.Fatal(err)
	}
	resetFindingCaseRuleScanCursors(t, d)
	if _, err := d.RunFindingCaseRuleSuggestions(50); err != nil {
		t.Fatal(err)
	}
	if pending := pendingRuleSuggestionsForIDs(t, d, ids); len(pending) != 0 {
		t.Fatalf("accepted merge was re-raised: %+v", pending)
	}
	again, err := d.CreateFindingCaseSuggestion("rule", SuggestionActionMerge, f3, []int64{f1}, c.ID,
		CaseRelationSameRootCause, "same proposal again", 0.6, nil, "", "", CaseGroupSameRootCause, "", 0)
	if err != nil {
		t.Fatalf("re-create accepted proposal: %v", err)
	}
	if again.ID != originalID || again.State != SuggestionStateAccepted {
		t.Fatalf("accepted proposal not deduped: got id=%d state=%s", again.ID, again.State)
	}
}

func TestFindingCaseRuleConsolidatesOverlappingAssetRefClusters(t *testing.T) {
	d := newFindingCaseTestDB(t)
	resetFindingCaseRuleScanCursors(t, d)
	setFindingCaseRuleAutoAcceptForTest(t, d, false)
	companyID, scopeID, task, _ := phase3IssueFixture(t, d, "sugg-cluster")
	stamp := time.Now().UnixNano()
	refA := assetPlaneTestRef(t, d, scopeID, "external", "test_ref", fmt.Sprintf("cluster-a-%d", stamp), "Cluster A")
	refB := assetPlaneTestRef(t, d, scopeID, "external", "test_ref", fmt.Sprintf("cluster-b-%d", stamp), "Cluster B")
	refC := assetPlaneTestRef(t, d, scopeID, "external", "test_ref", fmt.Sprintf("cluster-c-%d", stamp), "Cluster C")
	_ = companyID
	vuln := fmt.Sprintf("sugg-cluster-vuln-%d", stamp)
	hub := makeDedupeFinding(t, d, task.ID, vuln, "hub", refA, refB, refC)
	a := makeDedupeFinding(t, d, task.ID, vuln, "a", refA)
	b := makeDedupeFinding(t, d, task.ID, vuln, "b", refB)
	c := makeDedupeFinding(t, d, task.ID, vuln, "c", refC)
	all := canonicalSuggestionIDs([]int64{hub, a, b, c})

	if _, err := d.RunFindingCaseRuleSuggestions(50); err != nil {
		t.Fatal(err)
	}
	pending := pendingRuleSuggestionsForIDs(t, d, all)
	if len(pending) != 1 {
		t.Fatalf("overlapping asset-ref groups produced %d pending suggestions, want 1", len(pending))
	}
	gotIDs := suggestionAllIDs(pending[0].FindingID, pending[0].OtherFindingIDs)
	if !slices.Equal(gotIDs, all) {
		t.Fatalf("consolidated finding set = %v, want %v", gotIDs, all)
	}

	decided, err := d.DecideFindingCaseSuggestion(pending[0].ID, true, "tester", "merge cluster once")
	if err != nil || decided.ResultCaseID == nil {
		t.Fatalf("accept cluster suggestion: %+v err=%v", decided, err)
	}
	caseID := *decided.ResultCaseID
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM finding_cases WHERE id=$1`, caseID) })
	for _, id := range all {
		if got, err := d.FindingCaseIDForFinding(id); err != nil || got != caseID {
			t.Fatalf("finding %d not in case %d: got %d err=%v", id, caseID, got, err)
		}
	}
	if left := pendingRuleSuggestionsForIDs(t, d, all); len(left) != 0 {
		t.Fatalf("cluster acceptance left pending suggestions: %+v", left)
	}
}

func TestFindingCaseRuleConsolidatesTailMembersTargetingSameCase(t *testing.T) {
	d := newFindingCaseTestDB(t)
	resetFindingCaseRuleScanCursors(t, d)
	setFindingCaseRuleAutoAcceptForTest(t, d, false)
	_, scopeID, task, _ := phase3IssueFixture(t, d, "sugg-tail-consolidate")
	stamp := time.Now().UnixNano()
	refHub := assetPlaneTestRef(t, d, scopeID, "external", "test_ref", fmt.Sprintf("tailhub-a-%d", stamp), "Tail Hub")
	refA := assetPlaneTestRef(t, d, scopeID, "external", "test_ref", fmt.Sprintf("tailhub-b-%d", stamp), "Tail A")
	refB := assetPlaneTestRef(t, d, scopeID, "external", "test_ref", fmt.Sprintf("tailhub-c-%d", stamp), "Tail B")
	vuln := fmt.Sprintf("sugg-tail-vuln-%d", stamp)
	f1 := makeDedupeFinding(t, d, task.ID, vuln, "case-1", refHub, refA, refB)
	f2 := makeDedupeFinding(t, d, task.ID, vuln, "case-2", refA)
	f3 := makeDedupeFinding(t, d, task.ID, vuln, "tail-a", refA)
	f4 := makeDedupeFinding(t, d, task.ID, vuln, "tail-b", refB)
	c, err := d.CreateGlobalFindingCase("tester", "", "", []int64{f1, f2}, []FindingCaseRelationInput{
		{FindingA: f1, FindingB: f2, RelationKind: CaseRelationSameRootCause, Rationale: "seed case"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM finding_cases WHERE id=$1`, c.ID) })
	all := canonicalSuggestionIDs([]int64{f1, f2, f3, f4})

	if _, err := d.RunFindingCaseRuleSuggestions(50); err != nil {
		t.Fatal(err)
	}
	pending := pendingRuleSuggestionsForIDs(t, d, all)
	if len(pending) != 1 {
		t.Fatalf("tail members targeting one case produced %d pending suggestions, want 1", len(pending))
	}
	if pending[0].TargetCaseID == nil || *pending[0].TargetCaseID != c.ID {
		t.Fatalf("tail suggestion target = %v, want case %d", pending[0].TargetCaseID, c.ID)
	}
	gotIDs := suggestionAllIDs(pending[0].FindingID, pending[0].OtherFindingIDs)
	wantIDs := canonicalSuggestionIDs([]int64{f1, f3, f4})
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("tail suggestion finding set = %v, want %v", gotIDs, wantIDs)
	}
	decided, err := d.DecideFindingCaseSuggestion(pending[0].ID, true, "tester", "merge all tail members")
	if err != nil {
		t.Fatalf("accept tail suggestion: %v", err)
	}
	if decided.ResultCaseID == nil || *decided.ResultCaseID != c.ID {
		t.Fatalf("tail suggestion result case = %v, want %d", decided.ResultCaseID, c.ID)
	}
	for _, id := range []int64{f3, f4} {
		if got, err := d.FindingCaseIDForFinding(id); err != nil || got != c.ID {
			t.Fatalf("tail finding %d not in case %d: got %d err=%v", id, c.ID, got, err)
		}
	}
	if left := pendingRuleSuggestionsForIDs(t, d, all); len(left) != 0 {
		t.Fatalf("tail acceptance left pending suggestions: %+v", left)
	}
}

func TestFindingCaseSuggestionListCleansLegacyDuplicatesAndStalePending(t *testing.T) {
	d := newFindingCaseTestDB(t)
	_, _, task, refID := phase3IssueFixture(t, d, "sugg-legacy-cleanup")
	stamp := time.Now().UnixNano()
	vuln := fmt.Sprintf("sugg-legacy-cleanup-%d", stamp)
	f1 := makeDedupeFinding(t, d, task.ID, vuln, "case-1", refID)
	f2 := makeDedupeFinding(t, d, task.ID, vuln, "case-2", refID)
	f3 := makeDedupeFinding(t, d, task.ID, vuln, "legacy-3", refID)
	f4 := makeDedupeFinding(t, d, task.ID, vuln, "legacy-4", refID)
	f5 := makeDedupeFinding(t, d, task.ID, vuln, "legacy-5", refID)
	c, err := d.CreateGlobalFindingCase("tester", "", "", []int64{f1, f2}, []FindingCaseRelationInput{
		{FindingA: f1, FindingB: f2, RelationKind: CaseRelationSameRootCause, Rationale: "seed case"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM finding_cases WHERE id=$1`, c.ID) })
	insertLegacy := func(findingID int64, others []int64, digest string) int64 {
		var id int64
		if err := d.QueryRow(`INSERT INTO finding_case_suggestions
(action, finding_id, other_finding_ids, proposed_group_kind, relation_kind, confidence, rationale, chain, source, input_digest)
VALUES ('merge',$1,$2,'','same_root_cause',0.6,'legacy rule row','[]'::jsonb,'rule',$3) RETURNING id`,
			findingID, others, digest).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	staleID := insertLegacy(f2, []int64{f1}, fmt.Sprintf("legacy-stale-%d", stamp))
	edgeA := insertLegacy(f3, []int64{f4}, fmt.Sprintf("legacy-a-%d", stamp))
	edgeB := insertLegacy(f4, []int64{f5}, fmt.Sprintf("legacy-b-%d", stamp))
	edgeBDup := insertLegacy(f5, []int64{f4}, fmt.Sprintf("legacy-b-dup-%d", stamp))

	list, err := d.ListFindingCaseSuggestions("pending", 200)
	if err != nil {
		t.Fatal(err)
	}
	var ours []*FindingCaseSuggestion
	for _, s := range list {
		ids := suggestionAllIDs(s.FindingID, s.OtherFindingIDs)
		for _, id := range ids {
			if id == f1 || id == f2 || id == f3 || id == f4 || id == f5 {
				ours = append(ours, s)
				break
			}
		}
	}
	if len(ours) != 1 {
		t.Fatalf("pending suggestions after cleanup = %d, want 1: %+v", len(ours), ours)
	}
	gotIDs := suggestionAllIDs(ours[0].FindingID, ours[0].OtherFindingIDs)
	wantIDs := canonicalSuggestionIDs([]int64{f3, f4, f5})
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("consolidated legacy set = %v, want %v", gotIDs, wantIDs)
	}
	if ours[0].ID != edgeBDup {
		t.Fatalf("expected newest overlapping row %d to be kept, got %d", edgeBDup, ours[0].ID)
	}
	stateOf := func(id int64) string {
		var st string
		if err := d.QueryRow(`SELECT state FROM finding_case_suggestions WHERE id=$1`, id).Scan(&st); err != nil {
			t.Fatal(err)
		}
		return st
	}
	if got := stateOf(staleID); got != SuggestionStateExpired {
		t.Fatalf("stale satisfied suggestion state = %q, want expired", got)
	}
	if got := stateOf(edgeA); got != SuggestionStateExpired {
		t.Fatalf("consolidated legacy suggestion state = %q, want expired", got)
	}
	if got := stateOf(edgeB); got != SuggestionStateExpired {
		t.Fatalf("superseded duplicate suggestion state = %q, want expired", got)
	}
}
