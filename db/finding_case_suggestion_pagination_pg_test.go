package db

import (
	"fmt"
	"slices"
	"testing"
)

func TestFindingCaseSuggestionPagination(t *testing.T) {
	d, err := Open(scratchDSN(t, "finding_case_suggestion_pagination"))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	defer d.Close()

	task, err := d.CreateTaskWithOptions("suggestion pagination", "page pending suggestions", TaskCreateOptions{
		TaskMode: TaskModeGoal,
	})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, 0, 12)
	for i := 0; i < 12; i++ {
		id, err := d.AddFinding(task.ID, 0, fmt.Sprintf("suggestion-page-%d", i),
			fmt.Sprintf("Suggestion page finding %d", i), SeverityHigh,
			fmt.Sprintf("summary %d", i), fmt.Sprintf("evidence %d", i), "worker", nil)
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	created := make([]int64, 0, 6)
	for i := 0; i < 6; i++ {
		sg, err := d.CreateFindingCaseSuggestion("ai", SuggestionActionMerge, ids[i*2], []int64{ids[i*2+1]},
			0, CaseRelationSameRootCause, fmt.Sprintf("pair %d", i), 0.8, nil, "", "", CaseGroupSameRootCause, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		created = append(created, sg.ID)
	}
	if _, err := d.DecideFindingCaseSuggestion(created[0], false, "tester", "already reviewed"); err != nil {
		t.Fatal(err)
	}
	wantPending := []int64{created[5], created[4], created[3], created[2], created[1]}

	page1, total, err := d.ListFindingCaseSuggestionsPage(SuggestionStatePending, 2, 0)
	if err != nil {
		t.Fatal(err)
	}
	if total != len(wantPending) {
		t.Fatalf("pending total=%d, want %d", total, len(wantPending))
	}
	assertSuggestionIDs(t, page1, wantPending[:2])

	page2, total, err := d.ListFindingCaseSuggestionsPage(SuggestionStatePending, 2, 2)
	if err != nil {
		t.Fatal(err)
	}
	if total != len(wantPending) {
		t.Fatalf("page 2 total=%d, want %d", total, len(wantPending))
	}
	assertSuggestionIDs(t, page2, wantPending[2:4])

	page3, _, err := d.ListFindingCaseSuggestionsPage(SuggestionStatePending, 2, 4)
	if err != nil {
		t.Fatal(err)
	}
	assertSuggestionIDs(t, page3, wantPending[4:])

	empty, total, err := d.ListFindingCaseSuggestionsPage(SuggestionStatePending, 2, 6)
	if err != nil {
		t.Fatal(err)
	}
	if len(empty) != 0 || total != len(wantPending) {
		t.Fatalf("empty page len=%d total=%d, want len=0 total=%d", len(empty), total, len(wantPending))
	}

	// A negative offset is treated as the first page.
	clamped, _, err := d.ListFindingCaseSuggestionsPage(SuggestionStatePending, 2, -10)
	if err != nil {
		t.Fatal(err)
	}
	assertSuggestionIDs(t, clamped, wantPending[:2])

	rejected, total, err := d.ListFindingCaseSuggestionsPage(SuggestionStateRejected, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	assertSuggestionIDs(t, rejected, []int64{created[0]})
	if total != 1 {
		t.Fatalf("rejected total=%d, want 1", total)
	}
}

func assertSuggestionIDs(t *testing.T, items []*FindingCaseSuggestion, want []int64) {
	t.Helper()
	got := make([]int64, 0, len(items))
	for _, item := range items {
		got = append(got, item.ID)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("suggestion ids=%v, want %v", got, want)
	}
}
