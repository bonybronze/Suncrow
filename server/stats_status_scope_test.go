package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestStatsStatusScopeSkipsActiveTask(t *testing.T) {
	m := &Manager{
		tasks:  map[string]*Task{"1": {ID: "1"}},
		active: "1",
	}
	s := &Server{m: m, engine: &Engine{}}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/stats?scope=status", nil)
	s.stats(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if _, ok := out["active_task"]; ok {
		t.Fatalf("scope=status must not resolve the active task: %v", out)
	}
	if _, ok := out["exploration"]; ok {
		t.Fatalf("scope=status must not query task statistics: %v", out)
	}
	if out["engine_mode"] != "idle" {
		t.Fatalf("engine_mode = %v, want idle", out["engine_mode"])
	}
	if out["llm_configured"] != false {
		t.Fatalf("llm_configured = %v, want false", out["llm_configured"])
	}
}
