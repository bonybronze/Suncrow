package db

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/LCUstiEcho/suncrow/scan"
)

func seedCandidateResolutionJob(t *testing.T, d *DB, taskID int64, label string) (jobID, runID int64) {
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
VALUES($1,$2,'nuclei','resolution','succeeded') RETURNING id`, jobID, stepID).Scan(&workID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`INSERT INTO scan_runs(work_item_id,engine) VALUES($1,'nuclei') RETURNING id`, workID).Scan(&runID); err != nil {
		t.Fatal(err)
	}
	return jobID, runID
}

func seedResolutionCandidate(t *testing.T, d *DB, jobID, runID int64, label, assetKey, state string, duplicateOf *int64) int64 {
	t.Helper()
	dedup := fmt.Sprintf("%s-%d", label, time.Now().UnixNano())
	var id int64
	if err := d.QueryRow(`
INSERT INTO scan_candidates(job_id,run_id,engine,severity,title,asset_key,category,state,data,fingerprint,dedup_key,template_id,duplicate_of)
VALUES($1,$2,'nuclei','high',$3,$4,'vulnerability',$5,'{}'::jsonb,$6,$6,'CVE-resolution',$7)
RETURNING id`, jobID, runID, label, assetKey, state, dedup, duplicateOf).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func seedResolutionFinding(t *testing.T, d *DB, taskID int64, name string) int64 {
	t.Helper()
	var id int64
	if err := d.QueryRow(`INSERT INTO findings(task_id,vulnclass,name,severity,status)
VALUES($1,'test',$2,'high','confirmed') RETURNING id`, taskID, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestResolveScanCandidateUpdatesState(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = d.Close() })
	store := d.Scans()

	task, err := d.CreateTask("candidate resolution task", "verify candidates", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	other, err := d.CreateTask("candidate resolution other", "private", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM scan_jobs WHERE task_id=$1`, task.ID)
		_, _ = d.Exec(`DELETE FROM findings WHERE task_id=$1`, task.ID)
		_ = d.DeleteTask(task.ID)
	})
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM scan_jobs WHERE task_id=$1`, other.ID)
		_, _ = d.Exec(`DELETE FROM findings WHERE task_id=$1`, other.ID)
		_ = d.DeleteTask(other.ID)
	})

	jobID, runID := seedCandidateResolutionJob(t, d, task.ID, "resolution")
	confirmedID := seedResolutionCandidate(t, d, jobID, runID, "confirmed-candidate", "resolved-target.test", scan.CandidateStateNew, nil)
	rejectedID := seedResolutionCandidate(t, d, jobID, runID, "rejected-candidate", "resolved-target.test", scan.CandidateStateNew, nil)
	duplicateID := seedResolutionCandidate(t, d, jobID, runID, "duplicate-candidate", "resolved-target.test", scan.CandidateStateNew, &confirmedID)
	foreignJob, foreignRun := seedCandidateResolutionJob(t, d, other.ID, "resolution-foreign")
	foreignID := seedResolutionCandidate(t, d, foreignJob, foreignRun, "foreign-candidate", "resolved-target.test", scan.CandidateStateNew, nil)
	findingID := seedResolutionFinding(t, d, task.ID, "resolution finding")
	foreignFindingID := seedResolutionFinding(t, d, other.ID, "foreign resolution finding")

	ctx := context.Background()
	stateOf := func(id int64) (string, *int64) {
		t.Helper()
		var state string
		var fid *int64
		if err := d.QueryRow(`SELECT state, finding_id FROM scan_candidates WHERE id=$1`, id).Scan(&state, &fid); err != nil {
			t.Fatal(err)
		}
		return state, fid
	}

	// confirmed requires a finding id.
	if _, err := store.ResolveScanCandidate(ctx, task.ID, confirmedID, scan.CandidateStateConfirmed, nil); err == nil {
		t.Fatal("confirmed without finding_id was accepted")
	}
	if _, err := store.ResolveScanCandidate(ctx, task.ID, confirmedID, scan.CandidateStateConfirmed, &foreignFindingID); !errors.Is(err, ErrScanCandidateFindingTask) {
		t.Fatalf("cross-task finding error = %v", err)
	}
	if state, fid := stateOf(confirmedID); state != scan.CandidateStateNew || fid != nil {
		t.Fatalf("failed confirmation mutated candidate: state=%q finding=%v", state, fid)
	}

	resolved, err := store.ResolveScanCandidate(ctx, task.ID, confirmedID, scan.CandidateStateConfirmed, &findingID)
	if err != nil {
		t.Fatalf("confirm candidate: %v", err)
	}
	if !resolved.Changed || resolved.State != scan.CandidateStateConfirmed || resolved.JobID != jobID ||
		resolved.FindingID == nil || *resolved.FindingID != findingID {
		t.Fatalf("resolve result = %+v", resolved)
	}
	if state, fid := stateOf(confirmedID); state != scan.CandidateStateConfirmed || fid == nil || *fid != findingID {
		t.Fatalf("confirmed row: state=%q finding=%v", state, fid)
	}
	again, err := store.ResolveScanCandidate(ctx, task.ID, confirmedID, scan.CandidateStateConfirmed, &findingID)
	if err != nil || again.Changed || again.State != scan.CandidateStateConfirmed {
		t.Fatalf("idempotent confirm: result=%+v err=%v", again, err)
	}
	if _, err := store.ResolveScanCandidate(ctx, task.ID, confirmedID, scan.CandidateStateRejected, nil); !errors.Is(err, ErrScanCandidateConflict) {
		t.Fatalf("confirmed -> rejected error = %v", err)
	}
	otherFinding := seedResolutionFinding(t, d, task.ID, "resolution finding 2")
	if _, err := store.ResolveScanCandidate(ctx, task.ID, confirmedID, scan.CandidateStateConfirmed, &otherFinding); !errors.Is(err, ErrScanCandidateConflict) {
		t.Fatalf("confirmed with another finding error = %v", err)
	}

	if _, err := store.ResolveScanCandidate(ctx, task.ID, rejectedID, scan.CandidateStateRejected, &findingID); err == nil {
		t.Fatal("rejected with finding_id was accepted")
	}
	rejected, err := store.ResolveScanCandidate(ctx, task.ID, rejectedID, scan.CandidateStateRejected, nil)
	if err != nil || !rejected.Changed || rejected.State != scan.CandidateStateRejected || rejected.FindingID != nil {
		t.Fatalf("reject result=%+v err=%v", rejected, err)
	}
	if state, fid := stateOf(rejectedID); state != scan.CandidateStateRejected || fid != nil {
		t.Fatalf("rejected row: state=%q finding=%v", state, fid)
	}
	rejectAgain, err := store.ResolveScanCandidate(ctx, task.ID, rejectedID, scan.CandidateStateRejected, nil)
	if err != nil || rejectAgain.Changed {
		t.Fatalf("idempotent reject: result=%+v err=%v", rejectAgain, err)
	}
	if _, err := store.ResolveScanCandidate(ctx, task.ID, rejectedID, scan.CandidateStateConfirmed, &findingID); !errors.Is(err, ErrScanCandidateConflict) {
		t.Fatalf("rejected -> confirmed error = %v", err)
	}

	if _, err := store.ResolveScanCandidate(ctx, task.ID, duplicateID, scan.CandidateStateRejected, nil); !errors.Is(err, ErrScanCandidateDuplicate) {
		t.Fatalf("duplicate resolution error = %v", err)
	}
	if _, err := store.ResolveScanCandidate(ctx, task.ID, foreignID, scan.CandidateStateRejected, nil); !errors.Is(err, ErrScanCandidateNotFound) {
		t.Fatalf("cross-task candidate error = %v", err)
	}
	if _, err := store.ResolveScanCandidate(ctx, task.ID, 9_000_000_000, scan.CandidateStateRejected, nil); !errors.Is(err, ErrScanCandidateNotFound) {
		t.Fatalf("missing candidate error = %v", err)
	}
	if _, err := store.ResolveScanCandidate(ctx, task.ID, rejectedID, "maybe", nil); err == nil || !strings.Contains(err.Error(), "outcome") {
		t.Fatalf("invalid outcome error = %v", err)
	}
	if _, err := store.ResolveScanCandidate(ctx, 0, rejectedID, scan.CandidateStateRejected, nil); !errors.Is(err, ErrScanCandidateNotFound) {
		t.Fatalf("missing task error = %v", err)
	}
	if state, _ := stateOf(duplicateID); state != scan.CandidateStateNew {
		t.Fatalf("duplicate candidate state changed: %q", state)
	}
	if state, _ := stateOf(foreignID); state != scan.CandidateStateNew {
		t.Fatalf("foreign candidate state changed: %q", state)
	}
}

func TestResolveScanCandidateUpdatesPriorityEvidence(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = d.Close() })
	store := d.Scans()
	assets := d.Assets()

	task, err := d.CreateTask("candidate priority task", "verify candidates", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM scan_jobs WHERE task_id=$1`, task.ID)
		_, _ = d.Exec(`DELETE FROM findings WHERE task_id=$1`, task.ID)
		_ = d.DeleteTask(task.ID)
	})

	host := fmt.Sprintf("resolution-%d.test", time.Now().UnixNano())
	var assetID int64
	if err := d.QueryRow(`INSERT INTO assets(type,domain,root_domain) VALUES('subdomain',$1,$1) RETURNING id`, host).Scan(&assetID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM asset_score_recompute_queue WHERE asset_id=$1`, assetID)
		_, _ = d.Exec(`DELETE FROM asset_refs WHERE plane='external' AND local_id=$1`, assetID)
		_, _ = d.Exec(`DELETE FROM assets WHERE id=$1`, assetID)
	})
	jobID, runID := seedCandidateResolutionJob(t, d, task.ID, "resolution-priority")
	confirmedID := seedResolutionCandidate(t, d, jobID, runID, "priority-confirmed", host, scan.CandidateStateNew, nil)
	rejectedID := seedResolutionCandidate(t, d, jobID, runID, "priority-rejected", host, scan.CandidateStateNew, nil)
	findingID := seedResolutionFinding(t, d, task.ID, "priority resolution finding")

	before, err := assets.AssetPriorityScanCandidates([]int64{assetID})
	if err != nil {
		t.Fatal(err)
	}
	if len(before) != 2 {
		t.Fatalf("priority scan candidates before resolution = %+v", before)
	}
	if _, err := d.Exec(`DELETE FROM asset_score_recompute_queue WHERE asset_id=$1`, assetID); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if _, err := store.ResolveScanCandidate(ctx, task.ID, rejectedID, scan.CandidateStateRejected, nil); err != nil {
		t.Fatal(err)
	}
	afterReject, err := assets.AssetPriorityScanCandidates([]int64{assetID})
	if err != nil {
		t.Fatal(err)
	}
	if len(afterReject) != 1 || afterReject[0].CandidateID != confirmedID {
		t.Fatalf("rejected candidate still in priority evidence: %+v", afterReject)
	}
	var queuedReasons string
	if err := d.QueryRow(`SELECT array_to_json(reasons)::text FROM asset_score_recompute_queue WHERE asset_id=$1`, assetID).Scan(&queuedReasons); err != nil {
		t.Fatalf("reject did not queue priority recompute: %v", err)
	}
	if !strings.Contains(queuedReasons, "scan_candidate") {
		t.Fatalf("queue reasons = %q", queuedReasons)
	}

	if _, err := store.ResolveScanCandidate(ctx, task.ID, confirmedID, scan.CandidateStateConfirmed, &findingID); err != nil {
		t.Fatal(err)
	}
	afterConfirm, err := assets.AssetPriorityScanCandidates([]int64{assetID})
	if err != nil {
		t.Fatal(err)
	}
	if len(afterConfirm) != 1 || afterConfirm[0].CandidateID != confirmedID || afterConfirm[0].State != scan.CandidateStateConfirmed {
		t.Fatalf("confirmed candidate evidence = %+v", afterConfirm)
	}
}
