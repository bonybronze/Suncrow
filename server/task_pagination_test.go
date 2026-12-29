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

func TestTaskListPaginationAndSummary(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()
	created := make([]*Task, 0, 3)
	for i := range 3 {
		task, err := m.CreateTask("pagination task "+strconv.Itoa(i), "goal", nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		created = append(created, task)
	}
	t.Cleanup(func() {
		for _, task := range created {
			id, _ := strconv.ParseInt(task.ID, 10, 64)
			_, _ = m.pg.DeleteTaskCascade(id, false, true)
		}
	})

	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	defer stopTestServer(t, s, cancel)
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	page := get("/api/tasks?page=1&limit=2")
	items, _ := page["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("page items=%d want 2", len(items))
	}
	if total, _ := page["total"].(float64); total < 3 {
		t.Fatalf("page total=%v want >=3", page["total"])
	}
	if _, ok := page["tasks"]; ok {
		t.Fatalf("paged response must not include full tasks list")
	}

	legacy := get("/api/tasks")
	if _, ok := legacy["tasks"].([]any); !ok {
		t.Fatalf("legacy response must keep {tasks,active}: %v", legacy)
	}
	if _, ok := legacy["items"]; ok {
		t.Fatalf("legacy response must not switch shape")
	}

	summary := get("/api/tasks/summary")
	if total, _ := summary["total"].(float64); total < 3 {
		t.Fatalf("summary total=%v want >=3", summary["total"])
	}
	if _, ok := summary["by_status"].(map[string]any); !ok {
		t.Fatalf("summary by_status missing: %v", summary)
	}
	recent, _ := summary["recent"].([]any)
	if len(recent) == 0 || len(recent) > 5 {
		t.Fatalf("summary recent len=%d want 1..5", len(recent))
	}
}
