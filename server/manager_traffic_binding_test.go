package server

import (
	"testing"

	"github.com/LCUstiEcho/suncrow/agent"
	"github.com/LCUstiEcho/suncrow/db"
)

func TestAgentTrafficBindingSettingMirrorsInMemory(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		db.SkipPGUnavailable(t, err)
	}
	defer m.Close()
	orig := m.AgentTrafficBindingEnabled()
	t.Cleanup(func() { _ = m.SetAgentTrafficBindingEnabled(orig) })

	if err := m.SetAgentTrafficBindingEnabled(true); err != nil {
		t.Fatal(err)
	}
	if !m.AgentTrafficBindingEnabled() {
		t.Fatal("in-memory mirror not updated")
	}
	if !m.pg.GetBool(settingAgentTrafficBinding, false) {
		t.Fatal("setting not persisted")
	}
	if err := m.SetAgentTrafficBindingEnabled(false); err != nil {
		t.Fatal(err)
	}
	if m.AgentTrafficBindingEnabled() {
		t.Fatal("in-memory mirror not cleared")
	}
	if m.pg.GetBool(settingAgentTrafficBinding, false) {
		t.Fatal("cleared setting not persisted")
	}

	oldBinding := agent.FindingTrafficBindingEnabled()
	oldCapture := agent.TrafficCaptureEnabled()
	t.Cleanup(func() {
		agent.SetFindingTrafficBindingEnabled(oldBinding)
		agent.SetTrafficCaptureEnabled(oldCapture)
	})
	wireToolsWithSettings(m.pg, nil, func() bool { return true }, func() bool { return true })
	if f := agent.FindingTrafficBindingEnabled(); f == nil || !f() {
		t.Fatal("traffic binding hook did not use the supplied predicate")
	}
	if f := agent.TrafficCaptureEnabled(); f == nil || !f() {
		t.Fatal("traffic capture hook did not use the supplied predicate")
	}
}
