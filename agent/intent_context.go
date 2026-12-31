package agent

import (
	"context"
	"encoding/json"
	"fmt"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/LCUstiEcho/suncrow/db"
	"github.com/LCUstiEcho/suncrow/scan"
	"strings"
	"time"
	"unicode/utf8"
)

func (t *ToolSet) intentContext(ctx context.Context, id, before int64, limit int) (map[string]any, error) {
	if id <= 0 {
		id = t.ownerNode
	}
	intent, err := t.ts.GetNodeContext(ctx, id)
	if err != nil || intent == nil || intent.Kind != db.KindIntent {
		return nil, fmt.Errorf("intent_id must refer to an intent in this task")
	}
	ids, total, more, err := t.ts.IntentReferenceIDs(ctx, id, before, limit)
	if err != nil {
		return nil, err
	}
	refs := make([]map[string]any, 0, len(ids))
	for _, ref := range ids {
		// This resolver enforces the same direct-source read boundary as node_detail.
		n, err := t.ts.GetNodeWithSourcesContext(ctx, ref)
		if err != nil || n == nil {
			refs = append(refs, map[string]any{"id": ref, "unavailable": true})
			continue
		}
		refs = append(refs, compactPlanningContinuation(n))
	}
	out := map[string]any{"intent_id": id, "references": refs, "total": total, "has_more": more, "instruction": "These are the existing evidence/checkpoint nodes explicitly referenced by your assigned intent, fetched independently of the global graph window. Read their complete node_detail before relying on summaries. If a file Read is truncated, that is not proof the source is absent: use the referenced full graph evidence or an available authorized paginated reader. Do not guess alternate filenames, repeat the same truncated read, invent missing input, or broaden scope. Superseded/dismissed evidence needs current validation."}
	if more && len(ids) > 0 {
		out["next_before"] = ids[len(ids)-1]
	}
	if err := t.appendIntentScanCandidates(ctx, intent.Payload, out); err != nil {
		return nil, err
	}
	t.appendIntentTrafficSignals(intent.Payload, out)
	t.appendStagedIntentArtifacts(id, out)
	return out, nil
}

// SetStagedIntentArtifacts records the scan screenshots staged for the
// assigned intent so get_intent_context and the startup reference block can
// report them without touching the filesystem again.
func (t *ToolSet) SetStagedIntentArtifacts(intentID int64, items []StagedIntentArtifact) {
	t.stagedArtifacts = items
	t.stagedArtifactsIntent = intentID
}

func (t *ToolSet) appendStagedIntentArtifacts(id int64, out map[string]any) {
	if id <= 0 || id != t.stagedArtifactsIntent || len(t.stagedArtifacts) == 0 {
		return
	}
	out["staged_artifacts"] = t.stagedArtifacts
	instruction, _ := out["instruction"].(string)
	out["instruction"] = instruction + " staged_artifacts lists scan screenshots copied read-only into this run directory: inspect copied entries with inspect_image(image_path=<path>, purpose=security_clues). Entries with an error were not copied; continue without them."
}

const (
	intentScanCandidateFieldBytes = 1024
	intentScanCandidateBytes      = 2048
	intentScanCandidatesBytes     = 8192
)

func (t *ToolSet) appendIntentScanCandidates(ctx context.Context, payload json.RawMessage, out map[string]any) error {
	var refs struct {
		ScanCandidateIDs []int64 `json:"scan_candidate_ids"`
	}
	if len(payload) == 0 || json.Unmarshal(payload, &refs) != nil || len(refs.ScanCandidateIDs) == 0 {
		return nil
	}
	store, err := t.scanStore()
	if err != nil {
		return err
	}
	rows, err := store.ScanCandidatesForTaskIntentCtx(ctx, t.taskID, refs.ScanCandidateIDs)
	if err != nil {
		return fmt.Errorf("load intent scan candidates: %w", err)
	}
	items, truncated := buildIntentScanCandidates(refs.ScanCandidateIDs, rows)
	out["scan_candidates"] = items
	if truncated {
		out["scan_candidates_truncated"] = true
	}
	out["instruction"] = out["instruction"].(string) + " scan_candidates entries are unverified scanner hints, not findings; reproduce the behavior with live evidence before report_finding."
	return nil
}

func buildIntentScanCandidates(ids []int64, rows map[int64]scan.Candidate) ([]map[string]any, bool) {
	items := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		candidate, ok := rows[id]
		var item map[string]any
		if ok {
			item = compactScanCandidate(candidate)
		} else {
			item = map[string]any{"id": id, "unavailable": true}
		}
		items = append(items, item)
		raw, _ := json.Marshal(items)
		if len(raw) > intentScanCandidatesBytes {
			return items[:len(items)-1], true
		}
	}
	return items, false
}

func compactScanCandidate(c scan.Candidate) map[string]any {
	data := map[string]any{}
	if len(c.Data) > 0 {
		_ = json.Unmarshal(c.Data, &data)
	}
	item := map[string]any{
		"id":          c.ID,
		"job_id":      c.JobID,
		"engine":      clipIntentCandidateText(c.Engine, intentScanCandidateFieldBytes),
		"template_id": clipIntentCandidateText(c.TemplateID, intentScanCandidateFieldBytes),
		"severity":    clipIntentCandidateText(c.Severity, intentScanCandidateFieldBytes),
		"title":       clipIntentCandidateText(c.Title, intentScanCandidateFieldBytes),
		"category":    clipIntentCandidateText(c.Category, intentScanCandidateFieldBytes),
		"state":       clipIntentCandidateText(c.State, intentScanCandidateFieldBytes),
		"asset_key":   clipIntentCandidateText(c.AssetKey, intentScanCandidateFieldBytes),
	}
	if matched := firstCandidateDataString(data, "matched_at", "matched-at"); matched != "" {
		item["matched_at"] = clipIntentCandidateText(matched, intentScanCandidateFieldBytes)
	}
	if extracted, ok := firstCandidateData(data, "extracted_results", "extracted-results"); ok {
		item["extracted_results"] = clipIntentCandidateValue(extracted, intentScanCandidateFieldBytes)
	}
	return fitIntentScanCandidate(item)
}

func firstCandidateData(data map[string]any, keys ...string) (any, bool) {
	for _, key := range keys {
		if value, ok := data[key]; ok && value != nil {
			return value, true
		}
	}
	return nil, false
}

func firstCandidateDataString(data map[string]any, keys ...string) string {
	value, ok := firstCandidateData(data, keys...)
	if !ok {
		return ""
	}
	text, _ := value.(string)
	return strings.TrimSpace(text)
}

func clipIntentCandidateValue(value any, limit int) any {
	if text, ok := value.(string); ok {
		return clipIntentCandidateText(text, limit)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	if len(raw) <= limit {
		return json.RawMessage(raw)
	}
	return clipIntentCandidateText(string(raw), limit)
}

func fitIntentScanCandidate(item map[string]any) map[string]any {
	raw, _ := json.Marshal(item)
	if len(raw) <= intentScanCandidateBytes {
		return item
	}
	item["truncated"] = true
	fields := []string{"extracted_results", "matched_at", "title", "asset_key", "template_id", "engine", "severity", "category", "state"}
	for _, limit := range []int{512, 256, 128, 64, 32, 16} {
		for _, field := range fields {
			if value, ok := item[field]; ok {
				item[field] = clipIntentCandidateValue(value, limit)
			}
		}
		raw, _ = json.Marshal(item)
		if len(raw) <= intentScanCandidateBytes {
			return item
		}
	}
	return item
}

func clipIntentCandidateText(value string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(value) <= limit {
		return value
	}
	const suffix = "..."
	cut := limit - len(suffix)
	if cut < 0 {
		cut = limit
	}
	for cut > 0 && !utf8.ValidString(value[:cut]) {
		cut--
	}
	if cut == 0 {
		return strings.Repeat(".", min(limit, len(suffix)))
	}
	return value[:cut] + suffix[:min(len(suffix), limit-cut)]
}

func (t *ToolSet) renderIntentReferences(ctx context.Context, id int64) string {
	if t.ts == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := t.intentContext(ctx, id, 0, 16)
	if err != nil {
		return "\n\n[Referenced intent evidence unavailable: " + err.Error() + ". Do not infer that the input is missing; retry get_intent_context before making that claim.]"
	}
	raw, _ := json.Marshal(out)
	return "\n\n[Evidence explicitly handed to this intent; read without broadening your assigned work]:\n" + string(raw)
}
func (t *ToolSet) getIntentContext() actool.CoreTool {
	return t.readExpTool("get_intent_context", "Read the same-task intent's explicitly linked source facts/checkpoints, independently of the large global graph window. Defaults to your assigned intent; use before/limit to page. Full evidence is available through node_detail.", obj(map[string]any{"intent_id": idp("optional intent ID, defaults to your assigned intent"), "before": idp("older reference ID cursor"), "limit": intp("default 16, maximum 50")}), func(ctx context.Context, raw json.RawMessage) (actool.Result, error) {
		var a struct {
			ID     int64 `json:"intent_id"`
			Before int64
			Limit  int
		}
		if err := json.Unmarshal(raw, &a); err != nil {
			return actool.Errorf("invalid intent context query"), nil
		}
		out, err := t.intentContext(ctx, a.ID, a.Before, a.Limit)
		if err != nil {
			return actool.Errorf(err.Error()), nil
		}
		return jsonResult(out)
	})
}
