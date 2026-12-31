package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/LCUstiEcho/suncrow/scan"
)

var (
	// ErrScanCandidateNotFound intentionally covers both an absent candidate and
	// one owned by another task.
	ErrScanCandidateNotFound    = errors.New("scan candidate not found for this task")
	ErrScanCandidateDuplicate   = errors.New("scan candidate is a duplicate; resolve its canonical candidate instead")
	ErrScanCandidateConflict    = errors.New("scan candidate already has a conflicting terminal state")
	ErrScanCandidateFindingTask = errors.New("finding does not belong to this task")
)

// ScanCandidateResolution is the persisted outcome of resolve_scan_candidate.
type ScanCandidateResolution struct {
	CandidateID int64
	JobID       int64
	State       string
	FindingID   *int64
	Changed     bool
}

// ResolveScanCandidate moves an unverified candidate to a terminal state.
// Duplicate rows are never resolved here: the caller must use the canonical row.
// Repeating the same terminal outcome is idempotent; a conflicting terminal
// outcome is refused. The existing UPDATE trigger queues priority recomputation.
func (s *ScanStore) ResolveScanCandidate(
	ctx context.Context,
	taskID, candidateID int64,
	outcome string,
	findingID *int64,
) (*ScanCandidateResolution, error) {
	if s == nil || s.db == nil || taskID <= 0 || candidateID <= 0 {
		return nil, ErrScanCandidateNotFound
	}
	switch outcome {
	case scan.CandidateStateConfirmed:
		if findingID == nil || *findingID <= 0 {
			return nil, errors.New("finding_id is required when outcome is confirmed")
		}
	case scan.CandidateStateRejected:
		if findingID != nil {
			return nil, errors.New("finding_id must be omitted when outcome is rejected")
		}
	default:
		return nil, fmt.Errorf("outcome must be %q or %q", scan.CandidateStateConfirmed, scan.CandidateStateRejected)
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck

	var (
		jobID      int64
		state      string
		currentFID sql.NullInt64
		duplicate  sql.NullInt64
		jobTaskID  sql.NullInt64
	)
	err = tx.QueryRowContext(ctx, `
SELECT c.job_id, c.state, c.finding_id, c.duplicate_of, j.task_id
FROM scan_candidates c
JOIN scan_jobs j ON j.id=c.job_id
WHERE c.id=$1
FOR UPDATE OF c`, candidateID).Scan(&jobID, &state, &currentFID, &duplicate, &jobTaskID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrScanCandidateNotFound
	}
	if err != nil {
		return nil, err
	}
	if !jobTaskID.Valid || jobTaskID.Int64 != taskID {
		return nil, ErrScanCandidateNotFound
	}
	if duplicate.Valid {
		return nil, ErrScanCandidateDuplicate
	}

	current := ScanCandidateResolution{
		CandidateID: candidateID,
		JobID:       jobID,
		State:       state,
		FindingID:   nullInt64Ptr(currentFID),
	}
	if state == scan.CandidateStateConfirmed || state == scan.CandidateStateRejected {
		if state != outcome {
			return nil, fmt.Errorf("%w: current state is %q", ErrScanCandidateConflict, state)
		}
		if outcome == scan.CandidateStateConfirmed {
			if current.FindingID == nil || *current.FindingID != *findingID {
				existing := any("none")
				if current.FindingID != nil {
					existing = *current.FindingID
				}
				return nil, fmt.Errorf("%w: candidate is already confirmed with finding %v", ErrScanCandidateConflict, existing)
			}
		}
		return &current, nil
	}
	switch state {
	case scan.CandidateStateNew, scan.CandidateStateTriaged, scan.CandidateStateVerifying:
	default:
		return nil, fmt.Errorf("%w: unsupported current state %q", ErrScanCandidateConflict, state)
	}

	if outcome == scan.CandidateStateConfirmed {
		var findingTask sql.NullInt64
		err = tx.QueryRowContext(ctx, `SELECT task_id FROM findings WHERE id=$1 FOR KEY SHARE`, *findingID).Scan(&findingTask)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && (!findingTask.Valid || findingTask.Int64 != taskID)) {
			return nil, ErrScanCandidateFindingTask
		}
		if err != nil {
			return nil, err
		}
	}

	var storedFinding any
	if outcome == scan.CandidateStateConfirmed {
		storedFinding = *findingID
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE scan_candidates
SET state=$2, finding_id=$3, updated_at=now()
WHERE id=$1`, candidateID, outcome, storedFinding); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	result := current
	result.State = outcome
	result.Changed = true
	if outcome == scan.CandidateStateConfirmed {
		fid := *findingID
		result.FindingID = &fid
	} else {
		result.FindingID = nil
	}
	return &result, nil
}
