package db

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func seedTaskScanArtifact(t *testing.T, d *DB, taskID int64, label, kind, contentType, storagePath string, size int64) int64 {
	t.Helper()
	var jobID, runID int64
	if err := d.QueryRow(`INSERT INTO scan_jobs(name,task_id,status) VALUES($1,$2,'queued') RETURNING id`,
		fmt.Sprintf("%s-%d", label, time.Now().UnixNano()), taskID).Scan(&jobID); err != nil {
		t.Fatal(err)
	}
	var stepID, workID int64
	if err := d.QueryRow(`INSERT INTO scan_steps(job_id,stage,ordinal) VALUES($1,'vulnerability',1) RETURNING id`, jobID).Scan(&stepID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`INSERT INTO scan_work_items(job_id,step_id,engine,input_key,state)
VALUES($1,$2,'nuclei','artifact-owner','succeeded') RETURNING id`, jobID, stepID).Scan(&workID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`INSERT INTO scan_runs(work_item_id,engine) VALUES($1,'nuclei') RETURNING id`, workID).Scan(&runID); err != nil {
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

func TestScanArtifactsForTaskIntentCtxScopesToTask(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = d.Close() })
	store := d.Scans()

	task, err := d.CreateTask("artifact scope task", "verify artifacts", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	other, err := d.CreateTask("artifact scope other", "private", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM scan_jobs WHERE task_id=$1`, task.ID)
		_, _ = d.Exec(`DELETE FROM scan_jobs WHERE task_id=$1`, other.ID)
		_ = d.DeleteTask(task.ID)
		_ = d.DeleteTask(other.ID)
	})

	ownID := seedTaskScanArtifact(t, d, task.ID, "own-shot", "screenshot", "image/png", "scan/own.png", 12)
	foreignID := seedTaskScanArtifact(t, d, other.ID, "foreign-shot", "screenshot", "image/png", "scan/foreign.png", 12)

	rows, err := store.ScanArtifactsForTaskIntentCtx(context.Background(), task.ID, []int64{ownID, foreignID, ownID + 1000000})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %+v, want only the task-owned artifact", rows)
	}
	got, ok := rows[ownID]
	if !ok || got.ID != ownID || got.Kind != "screenshot" || got.ContentType != "image/png" ||
		got.StoragePath != "scan/own.png" || got.SizeBytes != 12 {
		t.Fatalf("own artifact = %+v", got)
	}

	empty, err := store.ScanArtifactsForTaskIntentCtx(context.Background(), 0, []int64{ownID})
	if err != nil || len(empty) != 0 {
		t.Fatalf("task 0 lookup = %+v err=%v", empty, err)
	}
}
