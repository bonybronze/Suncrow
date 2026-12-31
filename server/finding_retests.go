package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	actool "github.com/Autumn-27/norma/tool"
	"github.com/LCUstiEcho/suncrow/agent"
	"github.com/LCUstiEcho/suncrow/db"
	"github.com/LCUstiEcho/suncrow/intercept"
)

func (s *Server) listActiveFindingRetests(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	items, err := pg.ListActiveFindingRetests(r.Context())
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"retests": items})
}

func (s *Server) listFindingRetests(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok || id <= 0 {
		writeErr(w, 400, "bad finding id")
		return
	}
	f, err := pg.GetFinding(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if f == nil {
		writeErr(w, 404, "finding not found")
		return
	}
	items, err := pg.ListFindingRetests(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"retests": items})
}

func (s *Server) startFindingRetest(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	id, ok := pathInt(r, "id")
	if !ok || id <= 0 {
		writeErr(w, 400, "bad finding id")
		return
	}
	var req struct {
		Notes string `json:"notes"`
	}
	if !decodeConversationRequest(w, r, &req) {
		return
	}
	req.Notes = strings.TrimSpace(req.Notes)
	if utf8.RuneCountInString(req.Notes) > 4000 {
		writeErr(w, 400, "retest notes are limited to 4000 characters")
		return
	}
	f, err := pg.GetFinding(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if f == nil {
		writeErr(w, 404, "finding not found")
		return
	}
	a, err := pg.GetAgentByKey(db.FindingRetestAgentKey)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if a == nil || !a.Enabled {
		writeErr(w, 409, "the vulnerability retest agent does not exist or is not enabled; configure retester under Agent management")
		return
	}
	for _, key := range []string{"get_finding_retest_context", "record_finding_retest_result"} {
		t, err := pg.GetTool(key)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if t == nil || !t.Enabled || !slices.Contains(t.Agents, a.Key) {
			writeErr(w, 409, "enable and bind the tool for the retest agent: "+key)
			return
		}
	}
	if s.resolveChatAgent(&db.Conversation{AgentKey: a.Key}) == nil {
		writeErr(w, 503, s.chatUnavailableReason())
		return
	}
	if s.ctx.Err() != nil {
		writeErr(w, 503, "server is shutting down")
		return
	}
	retest, conv, created, err := pg.CreateFindingRetest(r.Context(), id, req.Notes)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, 404, "finding not found")
		return
	}
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if created {
		busyKey := s.convBusyKey(conv.ID)
		s.chatMu.Lock()
		s.chatBusy[busyKey] = true
		s.chatMu.Unlock()
		s.runConversation(conv, retest.InitialMessage(), busyKey, nil)
	}
	code := http.StatusOK
	if created {
		code = http.StatusAccepted
	}
	writeJSON(w, code, map[string]any{"retest": retest, "created": created})
}

// Both tools derive the finding from server-owned conversation context. Tool
// arguments cannot redirect a result into a different finding or conversation.
const findingRetestContextToolOldDescription = "Read the vulnerability evidence snapshot, retest status, supplementary notes, and current task constraints associated with the current retest session. No parameters; only the current session can be read."

const findingRetestContextToolDescription = "Read the vulnerability evidence snapshot, retest status, supplementary notes, and current task constraints associated with the current retest session. With no parameters, also returns a traffic-binding summary and evidence_changed. Pass binding_id to read that binding's decrypted request/response headers; add side=request|response to page through its body (offset/length, max 8192 bytes per call). The session-bound finding is always derived server-side."

func (s *Server) findingRetestTools() []actool.CoreTool {
	return []actool.CoreTool{
		roTool("get_finding_retest_context", findingRetestContextToolDescription,
			findingRetestContextSchema(), func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
				r, err := s.m.pg.FindingRetestForConversation(ctx, intercept.ConvIDFromContext(ctx))
				if err != nil {
					return actool.Errorf(err.Error()), nil
				}
				if r == nil {
					return actool.Errorf("the current session is not associated with a retest record; start a retest from the finding details"), nil
				}
				var constraints []db.Constraint
				f, err := s.m.pg.GetFinding(r.FindingID)
				if err != nil {
					return actool.Errorf(err.Error()), nil
				}
				if f != nil && f.TaskID != nil {
					if task, ok := s.m.Task(strconv.FormatInt(*f.TaskID, 10)); ok {
						constraints, err = task.Store.ListConstraints()
						if err != nil {
							return actool.Errorf(err.Error()), nil
						}
					}
				}
				var a struct {
					BindingID      json.RawMessage `json:"binding_id"`
					Side           string          `json:"side"`
					Offset, Length int64
				}
				if strings.TrimSpace(string(raw)) != "" {
					if err := json.Unmarshal(raw, &a); err != nil {
						return actool.Errorf(fmt.Sprintf("invalid retest context query: %v", err)), nil
					}
				}
				a.Side = strings.ToLower(strings.TrimSpace(a.Side))
				if a.Side != "" && a.Side != "request" && a.Side != "response" {
					return actool.Errorf("side must be request or response"), nil
				}
				if a.Offset < 0 || a.Length < 0 {
					return actool.Errorf("offset and length must not be negative"), nil
				}
				bindingID := parseProfileID(a.BindingID)
				if len(a.BindingID) > 0 && bindingID <= 0 {
					return actool.Errorf("binding_id must be a positive integer from the traffic-binding summary"), nil
				}
				if bindingID == 0 && (a.Side != "" || a.Offset != 0 || a.Length != 0) {
					return actool.Errorf("side/offset/length require binding_id; call without parameters to list bindings"), nil
				}
				if bindingID > 0 && (a.Offset != 0 || a.Length != 0) && a.Side == "" {
					return actool.Errorf("offset/length require side=request or side=response"), nil
				}
				currentTraffic, err := s.m.pg.GetFindingTraffic(ctx, r.FindingID)
				if err != nil {
					return actool.Errorf(err.Error()), nil
				}
				evidenceChanged := retestEvidenceChanged(r.Snapshot, currentTraffic.Version)
				if bindingID == 0 {
					return jsonResult(map[string]any{
						"retest": r, "current_constraints": constraints,
						"traffic": trafficSummary(currentTraffic), "evidence_changed": evidenceChanged,
					})
				}
				store := s.evidenceStore()
				binding, err := store.Binding(ctx, r.FindingID, bindingID)
				if err != nil {
					return actool.Errorf(err.Error()), nil
				}
				if a.Side == "" {
					return jsonResult(map[string]any{
						"binding": binding, "evidence_changed": evidenceChanged,
					})
				}
				preview, err := readEvidencePreview(store, binding.Snapshot, a.Side, a.Offset, a.Length)
				if err != nil {
					return actool.Errorf(err.Error()), nil
				}
				head := binding.Snapshot.ReqHead
				if a.Side == "response" {
					head = binding.Snapshot.RespHead
				}
				return jsonResult(map[string]any{
					"binding_id": strconv.FormatInt(bindingID, 10), "side": a.Side,
					"head": head, "body": preview, "evidence_changed": evidenceChanged,
				})
			}),
		wrTool("record_finding_retest_result", "Save the single conclusion for the current retest session; the original vulnerability evidence and report stay unchanged. When the session ends successfully with a fixed verdict, the system automatically sets the vulnerability status to Fixed; other verdicts keep the original status. Evidence from this actual check is required; when it cannot be confirmed, state the blocking reason.",
			objSchema(map[string]any{
				"verdict":  map[string]any{"type": "string", "enum": []string{"reproduced", "fixed", "inconclusive"}},
				"summary":  strParam("summary of this retest conclusion"),
				"evidence": strParam("Markdown: actual steps, observations, comparisons, and basis for the conclusion of this run; if unconfirmable, list what was checked and the blocking reason"),
			}, "verdict", "summary", "evidence"), func(ctx context.Context, in json.RawMessage) (actool.Result, error) {
				var a struct {
					Verdict  string `json:"verdict"`
					Summary  string `json:"summary"`
					Evidence string `json:"evidence"`
				}
				if err := json.Unmarshal(in, &a); err != nil {
					return actool.Errorf(err.Error()), nil
				}
				if err := s.m.pg.RecordFindingRetestResult(ctx, intercept.ConvIDFromContext(ctx), a.Verdict, a.Summary, a.Evidence); err != nil {
					return actool.Errorf(err.Error()), nil
				}
				wakeRiskReviewSweep()
				return jsonResult(map[string]any{"saved": true, "verdict": a.Verdict})
			}),
	}
}

func findingRetestContextSchema() map[string]any {
	return objSchema(map[string]any{
		"binding_id": strParam("optional traffic binding ID from the no-argument summary"),
		"side":       map[string]any{"type": "string", "enum": []string{"request", "response"}, "description": "optional body side to read for binding_id"},
		"offset":     map[string]any{"type": "integer", "description": "body byte offset, default 0"},
		"length":     map[string]any{"type": "integer", "description": "body bytes to return, default and maximum 8192"},
	})
}

func retestEvidenceChanged(snapshot json.RawMessage, currentVersion int64) bool {
	var refs struct {
		EvidenceVersion *int64 `json:"evidence_version"`
		Finding         struct {
			EvidenceVersion *int64 `json:"evidence_version"`
		} `json:"finding"`
	}
	if len(snapshot) == 0 || json.Unmarshal(snapshot, &refs) != nil {
		return false
	}
	recorded := refs.EvidenceVersion
	if recorded == nil {
		recorded = refs.Finding.EvidenceVersion
	}
	return recorded != nil && *recorded != currentVersion
}

func (s *Server) upgradeFindingRetestContextTool() error {
	const flag = "finding_retest_context_evidence_v1"
	if v, _, _ := s.m.pg.GetSetting(flag); v == "true" {
		return nil
	}
	schema := findingRetestContextSchema()
	properties, _ := schema["properties"].(map[string]any)
	for name, property := range properties {
		raw, err := json.Marshal(property)
		if err != nil {
			return err
		}
		if _, err := s.m.pg.Exec(`UPDATE tools SET schema=jsonb_set(schema,ARRAY['properties',$2::text],$3::jsonb,true),updated_at=now()
WHERE key=$1 AND system AND NOT(COALESCE(schema->'properties','{}'::jsonb) ? $2)`, "get_finding_retest_context", name, string(raw)); err != nil {
			return err
		}
	}
	if _, err := s.m.pg.Exec(`UPDATE tools SET description=$2,updated_at=now()
WHERE key=$1 AND system AND description=$3`, "get_finding_retest_context", findingRetestContextToolDescription, findingRetestContextToolOldDescription); err != nil {
		return err
	}
	return s.m.pg.SetSetting(flag, "true")
}

// Seed the editable agent atomically, without an automatic discovery trigger.
// Once seeded, user edits/deletion survive restarts; a pre-existing key is kept.
func (s *Server) seedFindingRetester() error {
	if err := s.upgradeFindingRetestContextTool(); err != nil {
		return err
	}
	for _, t := range s.findingRetestTools() {
		schema, _ := json.Marshal(t.InputSchema())
		bindings, _ := json.Marshal([]string{db.FindingRetestAgentKey})
		if err := s.m.pg.SeedTool(t.Name(), t.Description(), schema, bindings); err != nil {
			return err
		}
	}
	const flag = "finding_retester_seed_v1"
	tx, err := s.m.pg.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Lock this migration, including concurrent server initialization.
	if _, err = tx.Exec(`SELECT pg_advisory_xact_lock(7337741010)`); err != nil {
		return err
	}
	var done string
	err = tx.QueryRow(`SELECT value FROM settings WHERE key=$1`, flag).Scan(&done)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if done == "true" {
		return nil
	}
	var id int64
	err = tx.QueryRow(`INSERT INTO agents(key,name,description,role,builtin,enabled)
	VALUES ($1,'Vulnerability Retest','Started manually from finding details; reads the original evidence and saves an independent retest conclusion.','assistant',false,true)
	ON CONFLICT (key) DO NOTHING RETURNING id`, db.FindingRetestAgentKey).Scan(&id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if id > 0 {
		var pid int64
		if err = tx.QueryRow(`INSERT INTO agent_prompts(agent_id,version,template_text,note,updated_by)
		VALUES ($1,1,$2,'built-in default','system') RETURNING id`, id, agent.RetesterDefaultPrompt).Scan(&pid); err != nil {
			return err
		}
		if _, err = tx.Exec(`UPDATE agents SET current_prompt_id=$1 WHERE id=$2`, pid, id); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`INSERT INTO settings(key,value) VALUES ($1,'true') ON CONFLICT(key) DO UPDATE SET value='true'`, flag); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) finishRetest(id int64, status, reason string) {
	if err := s.m.pg.FinishFindingRetest(id, status, reason); err != nil {
		// Surface failure to the conversation runner rather than inventing a result.
		log.Printf("[retest %d] finish: %v", id, err)
		return
	}
	if status != "completed" {
		return
	}
	findingID, err := s.m.pg.FindingIDForRetest(context.Background(), id)
	if err != nil || findingID <= 0 {
		return
	}
	// A completed "fixed" verdict changes the finding status inside the DB
	// transaction; re-run the shared goal proof gate so met goals keep or lose
	// completion through the same claim-level rules as every other path.
	s.recomputeGoalProofsForFinding(context.Background(), findingID)
}
