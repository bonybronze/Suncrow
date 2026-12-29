package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/LCUstiEcho/suncrow/db"
)

func TestFindingCompactViewContract(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()
	task, err := m.CreateTask("compact task description", "compact goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := strconv.ParseInt(task.ID, 10, 64)
	t.Cleanup(func() {
		_, _ = m.pg.DeleteFindingsByTask(tid)
		_ = m.pg.DeleteTask(tid)
	})
	if _, err := m.pg.AddFinding(tid, 0, "sqli", "Compact finding name", "high",
		"compact summary", "heavy evidence that compact view must not carry", "worker", nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	defer stopTestServer(t, s, cancel)
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/exploration/findings?view=compact&limit=1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("compact findings status=%d body=%s", rec.Code, rec.Body.String())
	}
	var items []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("compact items=%d want 1", len(items))
	}
	item := items[0]
	if item["name"] != "Compact finding name" || item["summary"] != "compact summary" ||
		item["task_description"] != "compact task description" {
		t.Fatalf("compact item=%v", item)
	}
	for _, heavy := range []string{"evidence", "report", "case_ids", "asset_refs", "traffic"} {
		if _, ok := item[heavy]; ok {
			t.Fatalf("compact item must omit %q: %v", heavy, item)
		}
	}
}

func TestInterceptPendingCountOnlyContract(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()
	task, err := m.CreateTask("pending count task", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := strconv.ParseInt(task.ID, 10, 64)
	var ids []int64
	t.Cleanup(func() {
		for _, id := range ids {
			_, _ = m.pg.Exec(`DELETE FROM intercept_pending WHERE id=$1`, id)
		}
		_ = m.pg.DeleteTask(tid)
	})
	for i := 0; i < 2; i++ {
		id, err := m.pg.CreateInterceptPending(0, 0, task.ID, "worker", "bash",
			[]byte(`{"command":"echo count"}`), "count contract",
			&db.InterceptAudit{InitialAction: "ask", ExecutionStatus: "not_started", Correlation: "exact"})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	defer stopTestServer(t, s, cancel)
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/intercept/pending?count_only=1", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("pending count status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if _, list := out["pending"]; list {
		t.Fatalf("count_only must not return the pending list: %v", out)
	}
	var want int
	if err := m.pg.QueryRow(`SELECT count(*) FROM intercept_pending WHERE status='pending'`).Scan(&want); err != nil {
		t.Fatal(err)
	}
	if got, _ := out["count"].(float64); int(got) != want || want < 2 {
		t.Fatalf("count_only count=%v want %d", out["count"], want)
	}
}

func TestInterceptPendingTaskLimitContract(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()
	task, err := m.CreateTask("pending limit task", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	tid, _ := strconv.ParseInt(task.ID, 10, 64)
	t.Cleanup(func() {
		_, _ = m.pg.Exec(`DELETE FROM intercept_pending WHERE task_id=$1`, task.ID)
		_ = m.pg.DeleteTask(tid)
	})
	for i := 0; i < 2; i++ {
		if _, err := m.pg.CreateInterceptPending(0, 0, task.ID, "worker", "bash",
			[]byte(`{"command":"echo limited"}`), "limit contract",
			&db.InterceptAudit{InitialAction: "ask", ExecutionStatus: "not_started", Correlation: "exact"}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	defer stopTestServer(t, s, cancel)
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	request := func(query string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/intercept/pending?"+query, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec
	}
	rec := request("task_id=" + task.ID + "&limit=1")
	if rec.Code != http.StatusOK {
		t.Fatalf("pending limit status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Pending []map[string]any `json:"pending"`
		Total   int              `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Pending) != 1 || out.Total != 2 {
		t.Fatalf("pending=%d total=%d, want 1 and 2", len(out.Pending), out.Total)
	}
	if got, _ := out.Pending[0]["task_id"].(string); got != task.ID {
		t.Fatalf("pending task_id=%q want %q", got, task.ID)
	}
	if invalid := request("limit=201"); invalid.Code != http.StatusBadRequest {
		t.Fatalf("invalid limit status=%d body=%s, want 400", invalid.Code, invalid.Body.String())
	}
	countFiltered := request("count_only=1&task_id=" + task.ID)
	if countFiltered.Code != http.StatusOK {
		t.Fatalf("filtered count status=%d body=%s", countFiltered.Code, countFiltered.Body.String())
	}
	var filteredOut struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(countFiltered.Body.Bytes(), &filteredOut); err != nil {
		t.Fatal(err)
	}
	if filteredOut.Count != 2 {
		t.Fatalf("filtered count=%d, want 2", filteredOut.Count)
	}
	countEmpty := request("count_only=1&task_id=missing-task")
	if countEmpty.Code != http.StatusOK {
		t.Fatalf("empty filtered count status=%d body=%s", countEmpty.Code, countEmpty.Body.String())
	}
	var emptyOut struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal(countEmpty.Body.Bytes(), &emptyOut); err != nil {
		t.Fatal(err)
	}
	if emptyOut.Count != 0 {
		t.Fatalf("missing-task count=%d, want 0", emptyOut.Count)
	}
}
