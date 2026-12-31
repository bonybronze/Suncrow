package server

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/LCUstiEcho/suncrow/agent"
	"github.com/LCUstiEcho/suncrow/db"
	"github.com/LCUstiEcho/suncrow/sandbox"
	"github.com/LCUstiEcho/suncrow/vision"
)

func stageTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// seedServerScanArtifact stores a file under <dataDir>/scan and inserts the
// matching scan job/run/artifact rows for taskID. size < 0 uses len(body).
func seedServerScanArtifact(t *testing.T, s *Server, taskID int64, label, kind, contentType string, size int64, storageRel string, body []byte) int64 {
	t.Helper()
	if body != nil {
		dest := filepath.Join(s.dataDir, filepath.FromSlash(storageRel))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dest, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if size < 0 {
		size = int64(len(body))
	}
	var jobID, stepID, workID, runID int64
	if err := s.m.pg.QueryRow(`INSERT INTO scan_jobs(name,task_id,status) VALUES($1,$2,'queued') RETURNING id`,
		fmt.Sprintf("%s-%d", label, time.Now().UnixNano()), taskID).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	if err := s.m.pg.QueryRow(`INSERT INTO scan_steps(job_id,stage,ordinal) VALUES($1,'vulnerability',1) RETURNING id`, jobID).Scan(&stepID); err != nil {
		t.Fatal(err)
	}
	if err := s.m.pg.QueryRow(`INSERT INTO scan_work_items(job_id,step_id,engine,input_key,state)
VALUES($1,$2,'nuclei','stage-screenshot','succeeded') RETURNING id`, jobID, stepID).Scan(&workID); err != nil {
		t.Fatal(err)
	}
	if err := s.m.pg.QueryRow(`INSERT INTO scan_runs(work_item_id,engine) VALUES($1,'nuclei') RETURNING id`, workID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := s.m.pg.QueryRow(`
INSERT INTO scan_artifacts(job_id,run_id,work_item_id,kind,filename,content_type,size_bytes,sha256,storage_path)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`,
		jobID, runID, workID, kind, label+".png", contentType, size,
		fmt.Sprintf("sha-%s-%d", label, time.Now().UnixNano()), storageRel).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func newStageTask(t *testing.T, s *Server) *db.Task {
	t.Helper()
	task, err := s.m.pg.CreateTask("stage scan screenshots", "inspect screenshots", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = s.m.pg.Exec(`DELETE FROM scan_jobs WHERE task_id=$1`, task.ID)
		_ = s.m.pg.DeleteTask(task.ID)
	})
	return task
}

func stageIntentNode(t *testing.T, d *db.DB, task *db.Task, ids []int64) *db.Node {
	t.Helper()
	store := d.Exploration(task.ExplorationID)
	intentID, err := store.AddIntent(map[string]any{"summary": "inspect the scan screenshot", "artifact_ids": ids}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	intent, err := store.GetNode(intentID)
	if err != nil {
		t.Fatal(err)
	}
	return intent
}

func stageRunDir(s *Server, taskID, intentID int64) string {
	return filepath.Join(s.m.dir, "tasks", strconv.FormatInt(taskID, 10), "i"+strconv.FormatInt(intentID, 10))
}

func TestStageIntentScreenshotArtifactsLocal(t *testing.T) {
	if agent.MaxIntentArtifactBytes != vision.MaxInputBytes {
		t.Fatalf("artifact handoff cap %d != inspect_image cap %d", agent.MaxIntentArtifactBytes, vision.MaxInputBytes)
	}
	h := newScanAPIHarness(t)
	s := h.s
	task := newStageTask(t, s)
	body := stageTestPNG(t)
	artifactID := seedServerScanArtifact(t, s, task.ID, "local-shot", "screenshot", "image/png", -1, "scan/local-shot.png", body)
	intent := stageIntentNode(t, s.m.pg, task, []int64{artifactID})

	runDir := stageRunDir(s, task.ID, intent.ID)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := agent.WithRunInfo(context.Background(), agent.RunInfo{TaskID: task.ID, IntentID: intent.ID, AgentKey: "worker"})
	taskIDStr := strconv.FormatInt(task.ID, 10)
	ctx = agent.WithSandboxRunInfo(ctx, agent.SandboxRunInfo{
		TaskID: taskIDStr, TaskDir: filepath.Join(s.dataDir, "tasks", taskIDStr),
	})

	staged := s.stageIntentScanArtifacts(ctx, task.ID, intent)
	if len(staged) != 1 {
		t.Fatalf("staged = %+v", staged)
	}
	wantPath := fmt.Sprintf("evidence/artifact-%d.png", artifactID)
	if staged[0].SourceArtifactID != artifactID || staged[0].Path != wantPath || staged[0].Kind != "screenshot" || staged[0].Error != "" {
		t.Fatalf("staged entry = %+v, want path %q", staged[0], wantPath)
	}
	dest := filepath.Join(runDir, "evidence", fmt.Sprintf("artifact-%d.png", artifactID))
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("staged file = %d bytes err=%v, want %d bytes", len(got), err, len(body))
	}
	if fi, err := os.Stat(dest); err != nil || fi.Mode().Perm()&0o222 != 0 {
		t.Fatalf("staged file should be read-only, mode=%v err=%v", fi.Mode().Perm(), err)
	}
	// inspect_image reads the same run-dir relative path.
	if img, err := s.readRunImageBytes(ctx, task.ID, intent.ID, wantPath); err != nil || !bytes.Equal(img, body) {
		t.Fatalf("inspect_image read = %d bytes err=%v", len(img), err)
	}
	// A retry is idempotent and keeps a single file.
	again := s.stageIntentScanArtifacts(ctx, task.ID, intent)
	if len(again) != 1 || again[0].Error != "" || again[0].Path != wantPath {
		t.Fatalf("retry staged = %+v", again)
	}
	if entries, err := os.ReadDir(filepath.Join(runDir, "evidence")); err != nil || len(entries) != 1 {
		t.Fatalf("evidence entries = %v err=%v", entries, err)
	}
}

func TestStageIntentScreenshotArtifactsRemote(t *testing.T) {
	h := newScanAPIHarness(t)
	s := h.s
	task := newStageTask(t, s)
	body := stageTestPNG(t)
	artifactID := seedServerScanArtifact(t, s, task.ID, "remote-shot", "screenshot", "image/png", -1, "scan/remote-shot.png", body)
	intent := stageIntentNode(t, s.m.pg, task, []int64{artifactID})

	taskIDStr := strconv.FormatInt(task.ID, 10)
	store := sandbox.NewTaskFSStore(t.TempDir())
	files, err := store.Task(taskIDStr, true)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	ctx := agent.WithRunInfo(context.Background(), agent.RunInfo{TaskID: task.ID, IntentID: intent.ID, AgentKey: "worker"})
	ctx = agent.WithSandboxRunInfo(ctx, agent.SandboxRunInfo{TaskID: taskIDStr, Remote: true, Files: files})

	staged := s.stageIntentScanArtifacts(ctx, task.ID, intent)
	if len(staged) != 1 || staged[0].Error != "" {
		t.Fatalf("remote staged = %+v", staged)
	}
	wantRel := "i" + strconv.FormatInt(intent.ID, 10) + "/" + staged[0].Path
	got, err := files.ReadFile(ctx, wantRel)
	if err != nil || !bytes.Equal(got, body) {
		t.Fatalf("remote staged file %s = %d bytes err=%v", wantRel, len(got), err)
	}
	again := s.stageIntentScanArtifacts(ctx, task.ID, intent)
	if len(again) != 1 || again[0].Error != "" || again[0].Path != staged[0].Path {
		t.Fatalf("remote retry staged = %+v", again)
	}
}

func TestStageIntentScreenshotArtifactsFailOpen(t *testing.T) {
	h := newScanAPIHarness(t)
	s := h.s
	task := newStageTask(t, s)
	body := stageTestPNG(t)
	goodID := seedServerScanArtifact(t, s, task.ID, "good-shot", "screenshot", "image/png", -1, "scan/good-shot.png", body)
	missingID := seedServerScanArtifact(t, s, task.ID, "missing-shot", "screenshot", "image/png", 64, "scan/missing-shot.png", nil)
	rawID := seedServerScanArtifact(t, s, task.ID, "raw-file", "raw", "text/plain", -1, "scan/raw-file.txt", []byte("raw"))
	target := filepath.Join(s.dataDir, "scan", "symlink-target.png")
	if err := os.WriteFile(target, body, 0o644); err != nil {
		t.Fatal(err)
	}
	linkRel := "scan/symlink-shot.png"
	if err := os.Symlink(target, filepath.Join(s.dataDir, "scan", "symlink-shot.png")); err != nil {
		t.Fatal(err)
	}
	symlinkID := seedServerScanArtifact(t, s, task.ID, "symlink-shot", "screenshot", "image/png", -1, linkRel, nil)
	intent := stageIntentNode(t, s.m.pg, task, []int64{goodID, missingID, rawID, symlinkID})

	runDir := stageRunDir(s, task.ID, intent.ID)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := agent.WithRunInfo(context.Background(), agent.RunInfo{TaskID: task.ID, IntentID: intent.ID, AgentKey: "worker"})

	staged := s.stageIntentScanArtifacts(ctx, task.ID, intent)
	if len(staged) != 4 {
		t.Fatalf("staged = %+v", staged)
	}
	byID := map[int64]agent.StagedIntentArtifact{}
	for _, item := range staged {
		byID[item.SourceArtifactID] = item
	}
	if good := byID[goodID]; good.Error != "" || good.Path == "" {
		t.Fatalf("valid screenshot should stage despite sibling failures: %+v", good)
	}
	if item := byID[missingID]; !strings.Contains(item.Error, "not found") || item.Path != "" {
		t.Fatalf("missing file entry = %+v", item)
	}
	if item := byID[rawID]; !strings.Contains(item.Error, "not screenshot") || item.Path != "" {
		t.Fatalf("raw kind entry = %+v", item)
	}
	if item := byID[symlinkID]; !strings.Contains(item.Error, "symlink") || item.Path != "" {
		t.Fatalf("symlink entry = %+v", item)
	}
	if _, err := os.Stat(filepath.Join(runDir, "evidence", fmt.Sprintf("artifact-%d.png", symlinkID))); !os.IsNotExist(err) {
		t.Fatalf("symlink artifact was staged: %v", err)
	}
}

func TestStageIntentScreenshotArtifactsRefusesPathEscapeAndEvidenceSymlink(t *testing.T) {
	h := newScanAPIHarness(t)
	s := h.s
	task := newStageTask(t, s)
	body := stageTestPNG(t)
	// A storage path that lexically leaves <dataDir>/scan is refused before any read.
	outside := filepath.Join(s.dataDir, "secret.png")
	if err := os.WriteFile(outside, body, 0o644); err != nil {
		t.Fatal(err)
	}
	escapeID := seedServerScanArtifact(t, s, task.ID, "escape-shot", "screenshot", "image/png", -1, "../secret.png", nil)
	intent := stageIntentNode(t, s.m.pg, task, []int64{escapeID})
	runDir := stageRunDir(s, task.ID, intent.ID)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := agent.WithRunInfo(context.Background(), agent.RunInfo{TaskID: task.ID, IntentID: intent.ID, AgentKey: "worker"})
	staged := s.stageIntentScanArtifacts(ctx, task.ID, intent)
	if len(staged) != 1 || !strings.Contains(staged[0].Error, "outside the scan data directory") {
		t.Fatalf("escape staged = %+v", staged)
	}

	// An evidence directory that is a symlink must not be written through.
	goodID := seedServerScanArtifact(t, s, task.ID, "evidence-link-shot", "screenshot", "image/png", -1, "scan/evidence-link-shot.png", body)
	intent2 := stageIntentNode(t, s.m.pg, task, []int64{goodID})
	runDir2 := stageRunDir(s, task.ID, intent2.ID)
	if err := os.MkdirAll(runDir2, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideDir := filepath.Join(s.m.dir, "outside-evidence")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(runDir2, "evidence")); err != nil {
		t.Fatal(err)
	}
	ctx2 := agent.WithRunInfo(context.Background(), agent.RunInfo{TaskID: task.ID, IntentID: intent2.ID, AgentKey: "worker"})
	staged2 := s.stageIntentScanArtifacts(ctx2, task.ID, intent2)
	if len(staged2) != 1 || !strings.Contains(staged2[0].Error, "not a real directory") {
		t.Fatalf("symlinked evidence staged = %+v", staged2)
	}
	if entries, err := os.ReadDir(outsideDir); err != nil || len(entries) != 0 {
		t.Fatalf("write escaped through evidence symlink: %v err=%v", entries, err)
	}
}
