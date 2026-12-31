package agent

import (
	"encoding/json"
	"fmt"
	"strings"
)

func (t *ToolSet) appendIntentTrafficSignals(payload json.RawMessage, out map[string]any) {
	var refs struct {
		TrafficSignalKeys []string `json:"traffic_signal_keys"`
	}
	if len(payload) == 0 || json.Unmarshal(payload, &refs) != nil || len(refs.TrafficSignalKeys) == 0 {
		return
	}
	if t.passiveSignalResolver == nil || t.taskID <= 0 {
		return
	}
	available := t.passiveSignalResolver(t.taskID)
	byKey := make(map[string]PassiveSignalSummary, len(available))
	for _, signal := range available {
		byKey[passiveSignalKey(signal)] = signal
	}
	items := make([]map[string]any, 0, len(refs.TrafficSignalKeys))
	for _, key := range refs.TrafficSignalKeys {
		signal, ok := byKey[strings.TrimSpace(key)]
		if !ok {
			continue
		}
		items = append(items, map[string]any{
			"key":         clipIntentCandidateText(passiveSignalKey(signal), intentScanCandidateFieldBytes),
			"host":        cleanPassiveLine(signal.Host, 256),
			"severity":    cleanPassiveLine(strings.ToLower(signal.Severity), 32),
			"kind":        cleanPassiveLine(signal.Kind, 128),
			"method":      cleanPassiveLine(strings.ToUpper(signal.Method), 32),
			"template":    cleanPassiveLine(signal.Template, 256),
			"param":       cleanPassiveLine(signal.Param, 128),
			"context":     cleanPassiveLine(signal.Context, 128),
			"detail":      redactPassiveText(cleanPassiveLine(signal.Detail, 512)),
			"count":       signal.Count,
			"sample_id":   cleanPassiveLine(signal.SampleID, 160),
			"limitations": cleanPassiveLine(signal.Limitations, 512),
		})
	}
	if len(items) == 0 {
		return
	}
	out["traffic_signals"] = items
	out["instruction"] = fmt.Sprint(out["instruction"]) + " traffic_signals entries are capture-gated symptom leads, not findings; inspect traffic_get(sample_id) for the original exchange, then reproduce the minimum request with live evidence before report_finding."
}
