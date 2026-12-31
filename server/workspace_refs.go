package server

import (
	"context"
	"encoding/json"
	"log"
	"path/filepath"
	"strconv"
	"strings"

	pgdb "github.com/LCUstiEcho/suncrow/db"
)

const (
	wsRefTask        = "task"
	wsRefTaskMain    = "task_main"
	wsRefTaskIntent  = "task_intent"
	wsRefTaskUploads = "task_uploads"
)

type wsRef struct {
	Kind     string `json:"kind"`
	ID       string `json:"id,omitempty"`
	Title    string `json:"title,omitempty"`
	State    string `json:"state,omitempty"`
	Location string `json:"location,omitempty"` // local | remote
}

type wsContext struct {
	Task *wsRef `json:"task,omitempty"`
	Run  *wsRef `json:"run,omitempty"`
}

// applyTaskWorkspaceLocations marks task DTOs whose TaskFS lives on a remote
// execution worker. A missing answer leaves the field unset: the workspace page
// performs its own server-side location check before showing files.
func (s *Server) applyTaskWorkspaceLocations(ctx context.Context, dtos []TaskDTO) {
	if len(dtos) == 0 || s == nil || s.m == nil || s.m.PG() == nil {
		return
	}
	ids := make([]int64, 0, len(dtos))
	for _, dto := range dtos {
		if id, err := strconv.ParseInt(dto.ID, 10, 64); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	remote, err := s.m.PG().TaskExecution().RemoteTaskIDs(ctx, ids)
	if err != nil {
		log.Printf("[tasks] workspace location lookup failed: %v", err)
		return
	}
	for i := range dtos {
		id, err := strconv.ParseInt(dtos[i].ID, 10, 64)
		if err != nil {
			continue
		}
		if remote[id] {
			dtos[i].WorkspaceLocation = "remote"
		} else {
			dtos[i].WorkspaceLocation = "local"
		}
	}
}

// wsAnnotateListing adds display-only task and intent metadata to one
// workspace listing. The filesystem, returned paths and permission checks are
// unchanged; callers must already have passed the workspace read gate.
func (s *Server) wsAnnotateListing(ctx context.Context, rel string, entries []wsEntry) *wsContext {
	if s == nil || s.m == nil {
		return nil
	}
	parts := wsRelParts(rel)
	if len(parts) == 0 || parts[0] != "tasks" {
		return nil
	}

	if len(parts) == 1 {
		ids := make([]int64, 0, len(entries))
		for i := range entries {
			if !entries[i].Dir {
				continue
			}
			if id, ok := wsNumericDirID(entries[i].Name); ok {
				ids = append(ids, id)
			}
		}
		remote := s.wsRemoteTaskIDs(ctx, ids)
		for i := range entries {
			if !entries[i].Dir {
				continue
			}
			id, ok := wsNumericDirID(entries[i].Name)
			if !ok {
				continue
			}
			t := s.m.ResolveTask(strconv.FormatInt(id, 10))
			if t != nil {
				entries[i].Ref = s.wsTaskRef(t, id, remote)
			}
		}
		return nil
	}

	taskID, ok := wsNumericDirID(parts[1])
	if !ok {
		return nil
	}
	t := s.m.ResolveTask(strconv.FormatInt(taskID, 10))
	if t == nil {
		return nil
	}
	remote := s.wsRemoteTaskIDs(ctx, []int64{taskID})
	out := &wsContext{Task: s.wsTaskRef(t, taskID, remote)}

	if len(parts) == 2 {
		s.wsAnnotateTaskEntries(t, entries)
		return out
	}

	if run := s.wsRunRef(t, parts[2]); run != nil {
		out.Run = run
	}
	return out
}

func (s *Server) wsAnnotateTaskEntries(t *Task, entries []wsEntry) {
	intentIDs := make([]int64, 0)
	for i := range entries {
		if !entries[i].Dir {
			continue
		}
		switch entries[i].Name {
		case "main":
			entries[i].Ref = &wsRef{Kind: wsRefTaskMain}
		case "uploads":
			entries[i].Ref = &wsRef{Kind: wsRefTaskUploads}
		default:
			if id, ok := wsIntentDirID(entries[i].Name); ok {
				intentIDs = append(intentIDs, id)
			}
		}
	}
	refs := s.wsIntentRefs(t, intentIDs)
	for i := range entries {
		if entries[i].Ref != nil {
			continue
		}
		if id, ok := wsIntentDirID(entries[i].Name); ok {
			if ref := refs[id]; ref != nil {
				entries[i].Ref = ref
			} else {
				entries[i].Ref = &wsRef{Kind: wsRefTaskIntent, ID: strconv.FormatInt(id, 10)}
			}
		}
	}
}

func (s *Server) wsRunRef(t *Task, name string) *wsRef {
	switch name {
	case "main":
		return &wsRef{Kind: wsRefTaskMain}
	case "uploads":
		return &wsRef{Kind: wsRefTaskUploads}
	}
	id, ok := wsIntentDirID(name)
	if !ok {
		return nil
	}
	if ref := s.wsIntentRefs(t, []int64{id})[id]; ref != nil {
		return ref
	}
	return &wsRef{Kind: wsRefTaskIntent, ID: strconv.FormatInt(id, 10)}
}

func (s *Server) wsIntentRefs(t *Task, ids []int64) map[int64]*wsRef {
	out := make(map[int64]*wsRef)
	if t == nil || t.Store == nil || len(ids) == 0 {
		return out
	}
	nodes, err := t.Store.NodesByIDs(ids)
	if err != nil {
		log.Printf("[workspace] intent metadata lookup failed for task %s: %v", t.ID, err)
		return out
	}
	for _, node := range nodes {
		if node == nil || node.Kind != pgdb.KindIntent {
			continue
		}
		out[node.ID] = &wsRef{
			Kind:  wsRefTaskIntent,
			ID:    strconv.FormatInt(node.ID, 10),
			Title: wsIntentTitle(node.Payload),
			State: node.State,
		}
	}
	return out
}

func (s *Server) wsTaskRef(t *Task, id int64, remote map[int64]bool) *wsRef {
	ref := &wsRef{
		Kind:  wsRefTask,
		ID:    strconv.FormatInt(id, 10),
		Title: wsTaskTitle(t),
		State: s.wsTaskState(t),
	}
	if remote != nil {
		if remote[id] {
			ref.Location = "remote"
		} else {
			ref.Location = "local"
		}
	}
	return ref
}

func (s *Server) wsTaskState(t *Task) string {
	if s.engine != nil {
		return s.resolvedTaskStatus(t)
	}
	if state := t.lifecycleSnapshot().Status; state != "" {
		return state
	}
	return "created"
}

func (s *Server) wsRemoteTaskIDs(ctx context.Context, ids []int64) map[int64]bool {
	if len(ids) == 0 || s == nil || s.m == nil || s.m.PG() == nil {
		return nil
	}
	remote, err := s.m.PG().TaskExecution().RemoteTaskIDs(ctx, ids)
	if err != nil {
		log.Printf("[workspace] task location lookup failed: %v", err)
		return nil
	}
	return remote
}

// wsTaskIDFromRel extracts the task ID from a "tasks/<id>[/...]" workspace path.
func wsTaskIDFromRel(rel string) (int64, bool) {
	parts := wsRelParts(rel)
	if len(parts) < 2 || parts[0] != "tasks" {
		return 0, false
	}
	return wsNumericDirID(parts[1])
}

// wsRemoteTaskBlocked reports whether rel addresses a task whose working files
// live on a remote execution worker. Lookup failures fail open: the local
// listing is then still gated by the normal path checks.
func (s *Server) wsRemoteTaskBlocked(ctx context.Context, rel string) bool {
	taskID, ok := wsTaskIDFromRel(rel)
	if !ok {
		return false
	}
	return s.wsRemoteTaskIDs(ctx, []int64{taskID})[taskID]
}

func wsTaskTitle(t *Task) string {
	if t == nil {
		return ""
	}
	if name := strings.TrimSpace(t.Name); name != "" {
		return name
	}
	if description := firstLine(t.Description, 120); description != "" {
		return description
	}
	return firstLine(t.Goal, 120)
}

func wsIntentTitle(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var payload struct {
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal(raw, &payload); err == nil {
		return firstLine(payload.Summary, 120)
	}
	return firstLine(string(raw), 120)
}

func wsRelParts(rel string) []string {
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	if clean == "" || clean == "." {
		return nil
	}
	return strings.Split(clean, "/")
}

func wsNumericDirID(name string) (int64, bool) {
	id, err := strconv.ParseInt(name, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != name {
		return 0, false
	}
	return id, true
}

func wsIntentDirID(name string) (int64, bool) {
	if len(name) < 2 || name[0] != 'i' {
		return 0, false
	}
	id, err := strconv.ParseInt(name[1:], 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != name[1:] {
		return 0, false
	}
	return id, true
}
