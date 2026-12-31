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

func seedIntentArtifact(t *testing.T, d *db.DB, jobID int64, label, kind, contentType string, size int64, storagePath string) int64 {
	t.Helper()
	var runID, workID int64
	if err := d.QueryRow(`SELECT id FROM scan_runs WHERE work_item_id IN (SELECT id FROM scan_work_items WHERE job_id=$1) LIMIT 1`, jobID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT work_item_id FROM scan_runs WHERE id=$1`, runID).Scan(&workID); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := d.QueryRow(`
INSERT INTO scan_artifacts(job_id,run_id,work_item_id,kind,filename,content_type,size_bytes,sha256,storage_path)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`,
		jobID, runID, workID, kind, label+".png", contentType, size,
		fmt.Sprintf("sha-%s-%d", label, time.Now().UnixNano()), storagePath).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestAddIntentValidatesArtifactIDsPG(t *testing.T) {
	d := testDB(t)
	t.Cleanup(func() { _ = d.Close() })
	task, err := d.CreateTask("scan artifact handoff task", "inspect screenshots", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM scan_jobs WHERE task_id=$1`, task.ID)
		_ = d.DeleteTask(task.ID)
	})
	other, err := d.CreateTask("scan artifact handoff other", "private", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM scan_jobs WHERE task_id=$1`, other.ID)
		_ = d.DeleteTask(other.ID)
	})

	jobID, _ := seedIntentReferenceJob(t, d, task.ID, "artifact-handoff")
	validID := seedIntentArtifact(t, d, jobID, "login-shot", "screenshot", "image/png", 128, "scan/login.png")
	rawID := seedIntentArtifact(t, d, jobID, "raw-output", "raw", "text/plain", 128, "scan/raw.txt")
	gifID := seedIntentArtifact(t, d, jobID, "gif-shot", "screenshot", "image/gif", 128, "scan/shot.gif")
	bigID := seedIntentArtifact(t, d, jobID, "big-shot", "screenshot", "image/png", MaxIntentArtifactBytes+1, "scan/big.png")
	foreignJob, _ := seedIntentReferenceJob(t, d, other.ID, "artifact-handoff-foreign")
	foreignID := seedIntentArtifact(t, d, foreignJob, "foreign-shot", "screenshot", "image/jpeg", 128, "scan/foreign.jpg")

	tools := NewToolSet(d.Exploration(task.ExplorationID), "planner")
	tools.SetTaskID(task.ID)
	tools.SetAssetStore(d.Assets(), d.Companies())
	rawIDOf := func(id int64) json.RawMessage { return json.RawMessage(fmt.Sprint(id)) }

	intentID, err := tools.addOneIntent(intentItem{
		Summary:     "inspect the login screenshot and reproduce the exposed path",
		ArtifactIDs: []json.RawMessage{rawIDOf(validID), rawIDOf(validID)},
	})
	if err != nil {
		t.Fatal(err)
	}
	node, err := tools.ts.GetNode(intentID)
	if err != nil {
		t.Fatal(err)
	}
	if ids := IntentArtifactIDs(node.Payload); len(ids) != 1 || ids[0] != validID {
		t.Fatalf("stored artifact_ids = %v, want [%d] (duplicates collapsed)", ids, validID)
	}

	invalid := map[string][]json.RawMessage{
		"foreign":     {rawIDOf(foreignID)},
		"raw kind":    {rawIDOf(rawID)},
		"gif mime":    {rawIDOf(gifID)},
		"oversized":   {rawIDOf(bigID)},
		"nonexistent": {rawIDOf(validID + 1000000)},
	}
	for name, ids := range invalid {
		if _, err := tools.validateIntentArtifactIDs(ids); err == nil {
			t.Errorf("%s artifact was accepted", name)
		}
	}
	var tooMany []json.RawMessage
	for i := int64(1); i <= MaxIntentArtifacts+1; i++ {
		tooMany = append(tooMany, rawIDOf(i))
	}
	if _, err := tools.validateIntentArtifactIDs(tooMany); err == nil || !strings.Contains(err.Error(), "at most") {
		t.Fatalf("oversized artifact list error = %v", err)
	}

	readContext := func(id int64) map[string]any {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"intent_id": id})
		res, err := tools.getIntentContext().Call(context.Background(), raw, nil)
		if err != nil || res.IsError {
			t.Fatalf("get_intent_context: %v %s", err, res.Flatten())
		}
		out := map[string]any{}
		if err := json.Unmarshal([]byte(res.Flatten()), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if out := readContext(intentID); out["staged_artifacts"] != nil {
		t.Fatalf("unstaged intent context gained staged_artifacts: %#v", out["staged_artifacts"])
	}

	path := fmt.Sprintf("evidence/artifact-%d.png", validID)
	tools.SetStagedIntentArtifacts(intentID, []StagedIntentArtifact{{
		SourceArtifactID: validID, Path: path, Kind: "screenshot", ContentType: "image/png",
	}})
	out := readContext(intentID)
	items, _ := out["staged_artifacts"].([]any)
	if len(items) != 1 {
		t.Fatalf("staged_artifacts = %#v", out["staged_artifacts"])
	}
	item, _ := items[0].(map[string]any)
	if int64(item["source_artifact_id"].(float64)) != validID || item["path"] != path || item["kind"] != "screenshot" {
		t.Fatalf("staged artifact item = %#v", item)
	}
	instruction, _ := out["instruction"].(string)
	if !strings.Contains(instruction, "inspect_image") {
		t.Fatalf("instruction misses staged artifact guidance: %q", instruction)
	}
	plainID, err := tools.addOneIntent(intentItem{Summary: "unrelated plain intent"})
	if err != nil {
		t.Fatal(err)
	}
	if plain := readContext(plainID); plain["staged_artifacts"] != nil {
		t.Fatalf("staged artifacts leaked into another intent: %#v", plain["staged_artifacts"])
	}
}
