package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/LCUstiEcho/suncrow/db"
)

func seedIntentReferenceJob(t *testing.T, d *db.DB, taskID int64, label string) (jobID, runID int64) {
	t.Helper()
	if err := d.QueryRow(`INSERT INTO scan_jobs(name,task_id,status) VALUES($1,$2,'queued') RETURNING id`,
		fmt.Sprintf("%s-%d", label, time.Now().UnixNano()), taskID).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	var stepID, workID int64
	if err := d.QueryRow(`INSERT INTO scan_steps(job_id,stage,ordinal) VALUES($1,'vulnerability',1) RETURNING id`, jobID).Scan(&stepID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`INSERT INTO scan_work_items(job_id,step_id,engine,input_key,state)
VALUES($1,$2,'nuclei','intent-reference','succeeded') RETURNING id`, jobID, stepID).Scan(&workID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`INSERT INTO scan_runs(work_item_id,engine) VALUES($1,'nuclei') RETURNING id`, workID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	return jobID, runID
}

func seedIntentCandidate(t *testing.T, d *db.DB, jobID, runID int64, label, state string, duplicateOf *int64) int64 {
	t.Helper()
	dedup := fmt.Sprintf("%s-%d", label, time.Now().UnixNano())
	var id int64
	if err := d.QueryRow(`
INSERT INTO scan_candidates(job_id,run_id,engine,severity,title,asset_key,category,state,data,fingerprint,dedup_key,template_id,duplicate_of)
VALUES($1,$2,'nuclei','high',$3,'https://target.test/api','vulnerability',$4,$5::jsonb,$6,$6,'CVE-test',$7)
RETURNING id`,
		jobID, runID, label, state,
		fmt.Sprintf(`{"matched_at":"https://target.test/api/%s","extracted_results":["token-test"]}`, label),
		dedup, duplicateOf).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestScanCandidateAndTrafficSignalIntentReferencesPG(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTask("evidence reference task", "verify referenced evidence", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM scan_jobs WHERE task_id=$1`, task.ID)
		_ = d.DeleteTask(task.ID)
	})
	other, err := d.CreateTask("other evidence task", "private", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM scan_jobs WHERE task_id=$1`, other.ID)
		_ = d.DeleteTask(other.ID)
	})

	jobID, runID := seedIntentReferenceJob(t, d, task.ID, "intent-reference")
	validID := seedIntentCandidate(t, d, jobID, runID, "valid-candidate", "new", nil)
	duplicateID := seedIntentCandidate(t, d, jobID, runID, "duplicate-candidate", "new", &validID)
	rejectedID := seedIntentCandidate(t, d, jobID, runID, "rejected-candidate", "rejected", nil)
	foreignJob, foreignRun := seedIntentReferenceJob(t, d, other.ID, "foreign-reference")
	foreignID := seedIntentCandidate(t, d, foreignJob, foreignRun, "foreign-candidate", "new", nil)

	tools := NewToolSet(d.Exploration(task.ExplorationID), "planner")
	tools.SetTaskID(task.ID)
	tools.SetAssetStore(d.Assets(), d.Companies())
	lead := PassiveSignalSummary{
		Key: "cors|target.test|GET|/api||reflected", Host: "target.test", Severity: "medium",
		Kind: "cors_misconfig", Method: "GET", Template: "/api", Context: "reflected",
		Detail: "foreign origin reflected", Count: 2, SampleID: "1700000000-0001", Limitations: "symptom only",
	}
	tools.SetPassiveSignals(func(taskID int64) []PassiveSignalSummary {
		if taskID == task.ID {
			return []PassiveSignalSummary{lead}
		}
		return nil
	})

	rawID := func(id int64) json.RawMessage { return json.RawMessage(fmt.Sprint(id)) }
	intentID, err := tools.addOneIntent(intentItem{
		Summary:           "verify scan and traffic references",
		ScanCandidateIDs:  []json.RawMessage{rawID(validID)},
		TrafficSignalKeys: []string{lead.Key},
	})
	if err != nil {
		t.Fatal(err)
	}
	node, err := tools.ts.GetNode(intentID)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		ScanCandidateIDs  []int64  `json:"scan_candidate_ids"`
		TrafficSignalKeys []string `json:"traffic_signal_keys"`
	}
	if err := json.Unmarshal(node.Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.ScanCandidateIDs) != 1 || payload.ScanCandidateIDs[0] != validID ||
		len(payload.TrafficSignalKeys) != 1 || payload.TrafficSignalKeys[0] != lead.Key {
		t.Fatalf("intent payload = %+v", payload)
	}

	raw, _ := json.Marshal(map[string]any{"intent_id": intentID})
	res, err := tools.getIntentContext().Call(context.Background(), raw, nil)
	if err != nil || res.IsError {
		t.Fatalf("get_intent_context: %v %s", err, res.Flatten())
	}
	var contextOut struct {
		ScanCandidates []map[string]any `json:"scan_candidates"`
		TrafficSignals []map[string]any `json:"traffic_signals"`
		Instruction    string           `json:"instruction"`
	}
	if err := json.Unmarshal([]byte(res.Flatten()), &contextOut); err != nil {
		t.Fatal(err)
	}
	if len(contextOut.ScanCandidates) != 1 || contextOut.ScanCandidates[0]["template_id"] != "CVE-test" {
		t.Fatalf("scan_candidates = %#v", contextOut.ScanCandidates)
	}
	if len(contextOut.TrafficSignals) != 1 || contextOut.TrafficSignals[0]["sample_id"] != lead.SampleID {
		t.Fatalf("traffic_signals = %#v", contextOut.TrafficSignals)
	}
	if !strings.Contains(contextOut.Instruction, "not findings") || !strings.Contains(contextOut.Instruction, "traffic_get(sample_id)") {
		t.Fatalf("instruction = %q", contextOut.Instruction)
	}

	invalid := map[string][]json.RawMessage{
		"foreign":   {rawID(foreignID)},
		"duplicate": {rawID(duplicateID)},
		"rejected":  {rawID(rejectedID)},
	}
	for name, ids := range invalid {
		if _, err := tools.validateScanCandidateIDs(ids); err == nil {
			t.Errorf("%s candidate was accepted", name)
		}
	}
	var tooMany []json.RawMessage
	for i := int64(1); i <= maxIntentScanCandidates+1; i++ {
		tooMany = append(tooMany, rawID(i))
	}
	if _, err := tools.validateScanCandidateIDs(tooMany); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("oversized candidate list error = %v", err)
	}
	if _, err := tools.addOneIntent(intentItem{Summary: "forged traffic key", TrafficSignalKeys: []string{"forged|key"}}); err == nil {
		t.Fatal("forged traffic signal key was accepted")
	}
	tools.SetPassiveSignals(func(int64) []PassiveSignalSummary { return nil })
	if _, err := tools.addOneIntent(intentItem{Summary: "capture off traffic key", TrafficSignalKeys: []string{lead.Key}}); err == nil {
		t.Fatal("traffic signal key was accepted after capture signal resolver closed")
	}

	plainID, err := tools.addOneIntent(intentItem{Summary: "plain intent without evidence references"})
	if err != nil {
		t.Fatal(err)
	}
	plainRaw, _ := json.Marshal(map[string]any{"intent_id": plainID})
	plainRes, err := tools.getIntentContext().Call(context.Background(), plainRaw, nil)
	if err != nil || plainRes.IsError {
		t.Fatalf("plain context: %v %s", err, plainRes.Flatten())
	}
	var plain map[string]any
	if err := json.Unmarshal([]byte(plainRes.Flatten()), &plain); err != nil {
		t.Fatal(err)
	}
	if _, exists := plain["scan_candidates"]; exists {
		t.Fatalf("plain intent gained scan_candidates: %#v", plain)
	}
	if _, exists := plain["traffic_signals"]; exists {
		t.Fatalf("plain intent gained traffic_signals: %#v", plain)
	}
}
