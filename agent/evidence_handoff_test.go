package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/LCUstiEcho/suncrow/scan"
)

func TestCompactScanCandidateEnforcesPerItemAndTotalBounds(t *testing.T) {
	rows := make(map[int64]scan.Candidate)
	ids := make([]int64, 0, 8)
	for i := int64(1); i <= 8; i++ {
		ids = append(ids, i)
		rows[i] = scan.Candidate{
			ID: i, JobID: 10 + i, Engine: "nuclei", TemplateID: strings.Repeat("t", 2048),
			Severity: "high", Title: strings.Repeat("标题", 800), AssetKey: "https://example.test/" + strings.Repeat("a", 2048),
			Category: "vulnerability", State: "new",
			Data: json.RawMessage(`{"matched_at":"` + strings.Repeat("m", 3000) + `","extracted_results":["` + strings.Repeat("e", 3000) + `"]}`),
		}
		item := compactScanCandidate(rows[i])
		raw, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		if len(raw) > intentScanCandidateBytes || item["truncated"] != true {
			t.Fatalf("candidate %d JSON bytes=%d truncated=%v", i, len(raw), item["truncated"])
		}
		for _, field := range []string{"engine", "template_id", "severity", "title", "asset_key", "matched_at"} {
			if value, ok := item[field].(string); ok && len(value) > intentScanCandidateFieldBytes {
				t.Fatalf("candidate %d field %s bytes=%d", i, field, len(value))
			}
		}
	}
	items, truncated := buildIntentScanCandidates(ids, rows)
	raw, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > intentScanCandidatesBytes || !truncated || len(items) == len(ids) {
		t.Fatalf("items=%d totalJSON=%d truncated=%v", len(items), len(raw), truncated)
	}
}

func TestIntentTrafficSignalReferencesRequireCurrentResolverSet(t *testing.T) {
	lead := PassiveSignalSummary{
		Key: "cors|api.example.test|GET|/api/profile||reflected", Host: "api.example.test",
		Severity: "medium", Kind: "cors_misconfig", Method: "GET", Template: "/api/profile",
		Context: "reflected", Detail: "Origin reflected", Count: 2, SampleID: "1700000000-0001",
		Limitations: "symptom only",
	}
	tools := NewToolSet(nil, "planner")
	tools.SetTaskID(7)
	tools.SetPassiveSignals(func(taskID int64) []PassiveSignalSummary {
		if taskID == 7 {
			return []PassiveSignalSummary{lead}
		}
		return nil
	})

	clean, err := tools.validateTrafficSignalKeys([]string{lead.Key, lead.Key})
	if err != nil || len(clean) != 1 || clean[0] != lead.Key {
		t.Fatalf("valid key: clean=%v err=%v", clean, err)
	}
	if _, err := tools.validateTrafficSignalKeys([]string{"forged|key"}); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("forged key was accepted: %v", err)
	}
	tools.SetPassiveSignals(func(int64) []PassiveSignalSummary { return nil })
	if _, err := tools.validateTrafficSignalKeys([]string{lead.Key}); err == nil {
		t.Fatal("capture-gated signal was accepted while resolver returned no signals")
	}

	tools.SetPassiveSignals(func(int64) []PassiveSignalSummary { return []PassiveSignalSummary{lead} })
	payload, _ := json.Marshal(map[string]any{"traffic_signal_keys": []string{lead.Key, "stale"}})
	out := map[string]any{"instruction": "base"}
	tools.appendIntentTrafficSignals(payload, out)
	items, ok := out["traffic_signals"].([]map[string]any)
	if !ok || len(items) != 1 || items[0]["sample_id"] != lead.SampleID {
		t.Fatalf("traffic_signals = %#v", out["traffic_signals"])
	}
	if !strings.Contains(out["instruction"].(string), "traffic_get(sample_id)") {
		t.Fatalf("instruction missing traffic_get guidance: %q", out["instruction"])
	}

	tools.SetPassiveSignals(nil)
	off := map[string]any{"instruction": "base"}
	tools.appendIntentTrafficSignals(payload, off)
	if _, exists := off["traffic_signals"]; exists {
		t.Fatalf("capture-off context exposed traffic signals: %#v", off)
	}
}
