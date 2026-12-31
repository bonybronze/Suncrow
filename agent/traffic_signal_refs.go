package agent

import (
	"fmt"
	"strings"
)

const maxIntentTrafficSignals = 8

func (t *ToolSet) validateTrafficSignalKeys(keys []string, preselected ...[]PassiveSignalSummary) ([]string, error) {
	clean := make([]string, 0, len(keys))
	seen := make(map[string]struct{}, len(keys))
	for _, raw := range keys {
		key := strings.TrimSpace(raw)
		if key == "" {
			return nil, fmt.Errorf("traffic_signal_keys must not contain an empty key")
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		clean = append(clean, key)
	}
	if len(clean) == 0 {
		return nil, nil
	}
	if len(clean) > maxIntentTrafficSignals {
		return nil, fmt.Errorf("traffic_signal_keys contains %d unique keys; at most %d are allowed", len(clean), maxIntentTrafficSignals)
	}
	var available []PassiveSignalSummary
	if len(preselected) > 0 {
		available = preselected[0]
	} else if t.passiveSignalResolver != nil && t.taskID > 0 {
		available = t.passiveSignalResolver(t.taskID)
	}
	allowed := make(map[string]struct{}, len(available))
	for _, signal := range available {
		allowed[passiveSignalKey(signal)] = struct{}{}
	}
	var invalid []string
	for _, key := range clean {
		if _, ok := allowed[key]; !ok {
			invalid = append(invalid, key)
		}
	}
	if len(invalid) > 0 {
		return nil, fmt.Errorf("traffic_signal_keys refused: %s is not in this task's current capture-gated passive signal set; use a key shown in passive_traffic_signals", strings.Join(invalid, ", "))
	}
	return clean, nil
}
