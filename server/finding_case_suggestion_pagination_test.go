package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/LCUstiEcho/suncrow/db"
)

func TestFindingCaseSuggestionPaginationAPI(t *testing.T) {
	h := newFindingCaseAPITest(t)
	_, ids := h.createTaskWithFindings("suggestion-page", 12)
	created := make([]int64, 0, 6)
	t.Cleanup(func() {
		for _, id := range created {
			_, _ = h.s.m.pg.Exec(`DELETE FROM finding_case_suggestions WHERE id=$1`, id)
		}
	})
	for i := 0; i < 6; i++ {
		sg, err := h.s.m.pg.CreateFindingCaseSuggestion("ai", db.SuggestionActionMerge, ids[i*2], []int64{ids[i*2+1]},
			0, db.CaseRelationSameRootCause, fmt.Sprintf("pair %d", i), 0.8, nil, "", "", db.CaseGroupSameRootCause, "", 0)
		if err != nil {
			t.Fatal(err)
		}
		created = append(created, sg.ID)
	}

	rec := h.do(h.token, http.MethodPost,
		fmt.Sprintf("/api/exploration/finding-cases/suggestions/%d/reject", created[0]),
		`{"reason":"already reviewed"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("reject suggestion: %d %s", rec.Code, rec.Body.String())
	}

	type suggestionPage struct {
		Items  []db.FindingCaseSuggestion `json:"items"`
		Total  int                        `json:"total"`
		Limit  int                        `json:"limit"`
		Offset int                        `json:"offset"`
	}
	list := func(query string) suggestionPage {
		t.Helper()
		rec := h.do(h.token, http.MethodGet, "/api/exploration/finding-cases/suggestions?"+query, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("list suggestions: %d %s", rec.Code, rec.Body.String())
		}
		var page suggestionPage
		if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
			t.Fatalf("decode suggestions: %v; body=%s", err, rec.Body.String())
		}
		return page
	}
	assertIDs := func(page suggestionPage, want []int64) {
		t.Helper()
		if len(page.Items) != len(want) {
			t.Fatalf("items=%d, want %d", len(page.Items), len(want))
		}
		for i, id := range want {
			if page.Items[i].ID != id {
				t.Fatalf("items[%d].id=%d, want %d", i, page.Items[i].ID, id)
			}
		}
	}

	first := list("state=pending&limit=2&offset=0")
	if first.Total < 5 {
		t.Fatalf("pending total=%d, want at least 5", first.Total)
	}
	if first.Limit != 2 || first.Offset != 0 {
		t.Fatalf("first page limit=%d offset=%d, want 2/0", first.Limit, first.Offset)
	}
	assertIDs(first, []int64{created[5], created[4]})

	second := list("state=pending&limit=2&offset=2")
	if second.Total != first.Total || second.Limit != 2 || second.Offset != 2 {
		t.Fatalf("second page total=%d limit=%d offset=%d, want %d/2/2",
			second.Total, second.Limit, second.Offset, first.Total)
	}
	assertIDs(second, []int64{created[3], created[2]})

	negative := list("state=pending&limit=2&offset=-9")
	if negative.Offset != 0 {
		t.Fatalf("negative offset normalized to %d, want 0", negative.Offset)
	}
	assertIDs(negative, []int64{created[5], created[4]})
}
