package server

import (
	"context"
	"encoding/json"
	"testing"
)

func TestWSNumericDirID(t *testing.T) {
	cases := []struct {
		name string
		id   int64
		ok   bool
	}{
		{"42", 42, true},
		{"1", 1, true},
		{"0", 0, false},
		{"-3", 0, false},
		{"042", 0, false},
		{"abc", 0, false},
		{"42a", 0, false},
		{"", 0, false},
	}
	for _, tc := range cases {
		id, ok := wsNumericDirID(tc.name)
		if ok != tc.ok || id != tc.id {
			t.Errorf("wsNumericDirID(%q) = (%d, %v), want (%d, %v)", tc.name, id, ok, tc.id, tc.ok)
		}
	}
}

func TestWSIntentDirID(t *testing.T) {
	cases := []struct {
		name string
		id   int64
		ok   bool
	}{
		{"i37", 37, true},
		{"i1", 1, true},
		{"i0", 0, false},
		{"i-1", 0, false},
		{"I1", 0, false},
		{"i1a", 0, false},
		{"i", 0, false},
		{"i037", 0, false},
		{"37", 0, false},
		{"main", 0, false},
	}
	for _, tc := range cases {
		id, ok := wsIntentDirID(tc.name)
		if ok != tc.ok || id != tc.id {
			t.Errorf("wsIntentDirID(%q) = (%d, %v), want (%d, %v)", tc.name, id, ok, tc.id, tc.ok)
		}
	}
}

func TestWSTaskIDFromRel(t *testing.T) {
	cases := []struct {
		rel string
		id  int64
		ok  bool
	}{
		{"tasks/42", 42, true},
		{"tasks/42/main", 42, true},
		{"tasks/42/i37/notes.md", 42, true},
		{"tasks", 0, false},
		{"tasks/abc", 0, false},
		{"workers/42", 0, false},
		{"", 0, false},
	}
	for _, tc := range cases {
		id, ok := wsTaskIDFromRel(tc.rel)
		if ok != tc.ok || id != tc.id {
			t.Errorf("wsTaskIDFromRel(%q) = (%d, %v), want (%d, %v)", tc.rel, id, ok, tc.id, tc.ok)
		}
	}
}

func TestWSIntentTitle(t *testing.T) {
	raw, err := json.Marshal(map[string]any{"summary": "Enumerate the external DNS zone\nsecond line"})
	if err != nil {
		t.Fatal(err)
	}
	if got := wsIntentTitle(raw); got != "Enumerate the external DNS zone" {
		t.Errorf("wsIntentTitle(summary) = %q", got)
	}
	if got := wsIntentTitle(nil); got != "" {
		t.Errorf("wsIntentTitle(nil) = %q, want empty", got)
	}
	if got := wsIntentTitle(json.RawMessage(`not-json`)); got != "not-json" {
		t.Errorf("wsIntentTitle(fallback) = %q, want raw first line", got)
	}
}

func TestWSTaskTitle(t *testing.T) {
	if got := wsTaskTitle(nil); got != "" {
		t.Errorf("wsTaskTitle(nil) = %q, want empty", got)
	}
	named := &Task{Name: "Acme external scan", Description: "desc", Goal: "goal"}
	if got := wsTaskTitle(named); got != "Acme external scan" {
		t.Errorf("wsTaskTitle(name) = %q", got)
	}
	described := &Task{Description: "Discover the public footprint", Goal: "goal"}
	if got := wsTaskTitle(described); got != "Discover the public footprint" {
		t.Errorf("wsTaskTitle(description) = %q", got)
	}
	goalOnly := &Task{Goal: "Map every external asset"}
	if got := wsTaskTitle(goalOnly); got != "Map every external asset" {
		t.Errorf("wsTaskTitle(goal) = %q", got)
	}
}

func TestWSAnnotateListingLabelsTaskTree(t *testing.T) {
	m := &Manager{tasks: map[string]*Task{
		"42": {ID: "42", Name: "Acme external scan", Status: "running"},
		"43": {ID: "43", Description: "Untitled discovery task"},
	}}
	s := &Server{m: m}

	rootEntries := []wsEntry{
		{Name: "42", Dir: true},
		{Name: "43", Dir: true},
		{Name: "docs", Dir: true},
		{Name: "notes.md"},
	}
	if got := s.wsAnnotateListing(context.Background(), "tasks", rootEntries); got != nil {
		t.Fatalf("tasks root context = %+v, want nil", got)
	}
	if ref := rootEntries[0].Ref; ref == nil || ref.Kind != wsRefTask || ref.ID != "42" ||
		ref.Title != "Acme external scan" || ref.State != "running" {
		t.Errorf("task 42 ref = %+v", ref)
	}
	if ref := rootEntries[1].Ref; ref == nil || ref.Title != "Untitled discovery task" || ref.State != "created" {
		t.Errorf("task 43 ref = %+v", ref)
	}
	if rootEntries[2].Ref != nil || rootEntries[3].Ref != nil {
		t.Errorf("non-task entries must stay unlabelled: %+v %+v", rootEntries[2].Ref, rootEntries[3].Ref)
	}

	taskEntries := []wsEntry{
		{Name: "main", Dir: true},
		{Name: "uploads", Dir: true},
		{Name: "i37", Dir: true},
		{Name: "notes.md"},
	}
	ctx := s.wsAnnotateListing(context.Background(), "tasks/42", taskEntries)
	if ctx == nil || ctx.Task == nil || ctx.Task.Title != "Acme external scan" || ctx.Task.ID != "42" {
		t.Fatalf("tasks/42 context = %+v", ctx)
	}
	if ref := taskEntries[0].Ref; ref == nil || ref.Kind != wsRefTaskMain {
		t.Errorf("main ref = %+v", ref)
	}
	if ref := taskEntries[1].Ref; ref == nil || ref.Kind != wsRefTaskUploads {
		t.Errorf("uploads ref = %+v", ref)
	}
	if ref := taskEntries[2].Ref; ref == nil || ref.Kind != wsRefTaskIntent || ref.ID != "37" {
		t.Errorf("i37 ref = %+v", ref)
	}
	if taskEntries[3].Ref != nil {
		t.Errorf("file entry must stay unlabelled: %+v", taskEntries[3].Ref)
	}

	runCtx := s.wsAnnotateListing(context.Background(), "tasks/42/i37", nil)
	if runCtx == nil || runCtx.Run == nil || runCtx.Run.Kind != wsRefTaskIntent || runCtx.Run.ID != "37" {
		t.Errorf("tasks/42/i37 context = %+v", runCtx)
	}
	mainCtx := s.wsAnnotateListing(context.Background(), "tasks/42/main", nil)
	if mainCtx == nil || mainCtx.Run == nil || mainCtx.Run.Kind != wsRefTaskMain {
		t.Errorf("tasks/42/main context = %+v", mainCtx)
	}
	if got := s.wsAnnotateListing(context.Background(), "other/42", taskEntries); got != nil {
		t.Errorf("non-task path context = %+v, want nil", got)
	}
	// An unknown task directory has no metadata; the page falls back to the ID.
	unknown := []wsEntry{{Name: "main", Dir: true}}
	if got := s.wsAnnotateListing(context.Background(), "tasks/999", unknown); got != nil || unknown[0].Ref != nil {
		t.Errorf("unknown task annotation = %+v / %+v, want nil", got, unknown[0].Ref)
	}
}
