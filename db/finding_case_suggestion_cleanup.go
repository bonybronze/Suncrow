package db

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
)

func loadPendingFindingCaseSuggestionsTx(tx *sql.Tx) ([]*FindingCaseSuggestion, error) {
	rows, err := tx.Query(`SELECT ` + findingCaseSuggestionCols + ` FROM finding_case_suggestions
WHERE state='pending' ORDER BY id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*FindingCaseSuggestion
	for rows.Next() {
		s, err := scanFindingCaseSuggestion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func findCandidateSuggestionsTx(tx *sql.Tx, action, source string, targetCaseID int64, ids []int64) ([]*FindingCaseSuggestion, error) {
	var target any
	if targetCaseID > 0 {
		target = targetCaseID
	}
	rows, err := tx.Query(`SELECT `+findingCaseSuggestionCols+` FROM finding_case_suggestions
WHERE action=$1 AND source=$2
  AND target_case_id IS NOT DISTINCT FROM $3::bigint
  AND (finding_id = ANY($4::bigint[]) OR other_finding_ids && $4::bigint[])
ORDER BY id DESC`, action, source, target, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*FindingCaseSuggestion
	for rows.Next() {
		s, err := scanFindingCaseSuggestion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func findPendingRuleBaseSuggestionsTx(tx *sql.Tx, targetCaseID int64, ids []int64) ([]*FindingCaseSuggestion, error) {
	var target any
	if targetCaseID > 0 {
		target = targetCaseID
	}
	rows, err := tx.Query(`SELECT `+findingCaseSuggestionCols+` FROM finding_case_suggestions
WHERE state='pending' AND action='merge' AND source='rule'
  AND relation_kind=$1 AND proposed_severity=''
  AND target_case_id IS NOT DISTINCT FROM $2::bigint
  AND (proposed_group_kind='' OR proposed_group_kind=$3)
  AND ($2::bigint IS NOT NULL OR finding_id = ANY($4::bigint[]) OR other_finding_ids && $4::bigint[])
ORDER BY id DESC`, CaseRelationSameRootCause, target, CaseGroupSameRootCause, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*FindingCaseSuggestion
	for rows.Next() {
		s, err := scanFindingCaseSuggestion(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func expireSuggestionTx(tx *sql.Tx, id int64, actor, reason string) error {
	_, err := tx.Exec(`UPDATE finding_case_suggestions SET state='expired', decided_by=$2, decided_at=now(),
decision_reason=$3 WHERE id=$1 AND state='pending'`, id, actor, normalizeCaseText(reason, findingCaseMaxNote))
	return err
}

// suggestionSatisfiedTx reports whether the proposal has already been carried
// out: every merge finding sits in the same active case, or a detach target is
// no longer a member of the case.
func suggestionSatisfiedTx(tx *sql.Tx, s *FindingCaseSuggestion) (bool, int64, error) {
	if s.Action == SuggestionActionDetach {
		if s.TargetCaseID == nil || *s.TargetCaseID <= 0 {
			return false, 0, nil
		}
		var member bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM finding_case_members WHERE case_id=$1 AND finding_id=$2)`,
			*s.TargetCaseID, s.FindingID).Scan(&member); err != nil {
			return false, 0, err
		}
		return !member, *s.TargetCaseID, nil
	}
	if s.Action != SuggestionActionMerge {
		return false, 0, nil
	}
	ids := suggestionAllIDs(s.FindingID, s.OtherFindingIDs)
	if len(ids) < 2 {
		return false, 0, nil
	}
	memberCases, err := memberCaseIDsTx(tx, ids)
	if err != nil {
		return false, 0, err
	}
	if len(memberCases) != len(ids) {
		return false, 0, nil
	}
	target := int64(0)
	if s.TargetCaseID != nil {
		target = *s.TargetCaseID
	}
	var caseID int64
	for _, id := range ids {
		cid := memberCases[id]
		if target > 0 && cid != target {
			return false, 0, nil
		}
		if caseID == 0 {
			caseID = cid
		} else if cid != caseID {
			return false, 0, nil
		}
	}
	var state string
	if err := tx.QueryRow(`SELECT state FROM finding_cases WHERE id=$1`, caseID).Scan(&state); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, caseID, nil
		}
		return false, 0, err
	}
	return state == FindingCaseActive, caseID, nil
}

// stalePendingSuggestionReasonTx returns a reason when a pending rule
// suggestion can no longer be applied (or has already been carried out).
func stalePendingSuggestionReasonTx(tx *sql.Tx, s *FindingCaseSuggestion) (string, bool, error) {
	switch s.Action {
	case SuggestionActionDetach:
		if s.TargetCaseID == nil || *s.TargetCaseID <= 0 {
			return "detach suggestion has no target case", true, nil
		}
		var member bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM finding_case_members WHERE case_id=$1 AND finding_id=$2)`,
			*s.TargetCaseID, s.FindingID).Scan(&member); err != nil {
			return "", false, err
		}
		if !member {
			return fmt.Sprintf("finding #%d is no longer a member of case #%d", s.FindingID, *s.TargetCaseID), true, nil
		}
		return "", false, nil
	case SuggestionActionMerge:
		ids := suggestionAllIDs(s.FindingID, s.OtherFindingIDs)
		if len(ids) < 2 {
			return "merge suggestion has fewer than two findings", true, nil
		}
		memberCases, err := memberCaseIDsTx(tx, ids)
		if err != nil {
			return "", false, err
		}
		target := int64(0)
		if s.TargetCaseID != nil {
			target = *s.TargetCaseID
		}
		if target > 0 {
			var state string
			err := tx.QueryRow(`SELECT state FROM finding_cases WHERE id=$1`, target).Scan(&state)
			if errors.Is(err, sql.ErrNoRows) {
				return fmt.Sprintf("target case #%d no longer exists", target), true, nil
			}
			if err != nil {
				return "", false, err
			}
			if state != FindingCaseActive {
				return fmt.Sprintf("target case #%d is %s", target, state), true, nil
			}
			allInTarget := true
			for _, id := range ids {
				if cid, ok := memberCases[id]; ok {
					if cid != target {
						return fmt.Sprintf("finding #%d already belongs to case #%d", id, cid), true, nil
					}
				} else {
					allInTarget = false
				}
			}
			if allInTarget {
				return fmt.Sprintf("already merged into case #%d", target), true, nil
			}
			return "", false, nil
		}
		for _, id := range ids {
			if cid, ok := memberCases[id]; ok {
				return fmt.Sprintf("finding #%d already belongs to case #%d", id, cid), true, nil
			}
		}
		return "", false, nil
	default:
		return "", false, nil
	}
}

func validateConsolidatableSuggestionTx(tx *sql.Tx, ids []int64, targetCaseID int64) error {
	if err := checkGlobalCaseBlocksTx(tx, ids); err != nil {
		return err
	}
	if err := validateCaseCompanyConsistencyTx(tx, ids); err != nil {
		return err
	}
	memberCases, err := memberCaseIDsTx(tx, ids)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if cid, ok := memberCases[id]; ok {
			if targetCaseID <= 0 || cid != targetCaseID {
				return fmt.Errorf("%w: finding %d already belongs to case %d", ErrFindingCaseConflict, id, cid)
			}
		}
	}
	if targetCaseID > 0 {
		var state string
		err := tx.QueryRow(`SELECT state FROM finding_cases WHERE id=$1`, targetCaseID).Scan(&state)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: case %d not found", ErrFindingCaseConflict, targetCaseID)
		}
		if err != nil {
			return err
		}
		if state != FindingCaseActive {
			return fmt.Errorf("%w: case %d is %s", ErrFindingCaseConflict, targetCaseID, state)
		}
	}
	return nil
}

func layoutSuggestionProposalTx(tx *sql.Tx, ids []int64, targetCaseID int64) (int64, []int64, error) {
	ids = canonicalSuggestionIDs(ids)
	if len(ids) < 2 {
		return 0, nil, fmt.Errorf("%w: a merge suggestion needs at least two findings", ErrFindingCaseInvalid)
	}
	if targetCaseID <= 0 {
		return ids[0], append([]int64{}, ids[1:]...), nil
	}
	members, err := caseMembersTx(tx, targetCaseID)
	if err != nil {
		return 0, nil, err
	}
	memberSet := make(map[int64]bool, len(members))
	for _, id := range members {
		memberSet[id] = true
	}
	var standalone []int64
	for _, id := range ids {
		if !memberSet[id] {
			standalone = append(standalone, id)
		}
	}
	if len(standalone) == 0 {
		return 0, nil, fmt.Errorf("%w: findings are already members of case %d", ErrFindingCaseConflict, targetCaseID)
	}
	primary := standalone[0]
	others := make([]int64, 0, len(ids)-1)
	for _, id := range ids {
		if id != primary {
			others = append(others, id)
		}
	}
	return primary, others, nil
}

// consolidateRuleBaseSuggestionTx merges a new deterministic base-rule
// proposal into existing pending rule proposals for the same target (or any
// overlapping pending cluster when target is empty). Returns nil when there
// is no pending proposal to extend.
func consolidateRuleBaseSuggestionTx(tx *sql.Tx, ids []int64, targetCaseID int64) (*FindingCaseSuggestion, error) {
	pending, err := findPendingRuleBaseSuggestionsTx(tx, targetCaseID, ids)
	if err != nil || len(pending) == 0 {
		return nil, err
	}
	keep := pending[0]
	union := append([]int64{}, ids...)
	for _, p := range pending {
		union = append(union, suggestionAllIDs(p.FindingID, p.OtherFindingIDs)...)
	}
	union = canonicalSuggestionIDs(union)
	if len(union) > FindingCaseMaxMemberBatch {
		return nil, nil
	}
	if err := validateConsolidatableSuggestionTx(tx, union, targetCaseID); err != nil {
		if errors.Is(err, ErrFindingCaseConflict) || errors.Is(err, ErrFindingCaseInvalid) {
			return nil, nil
		}
		return nil, err
	}
	primary, others, err := layoutSuggestionProposalTx(tx, union, targetCaseID)
	if err != nil {
		if errors.Is(err, ErrFindingCaseConflict) || errors.Is(err, ErrFindingCaseInvalid) {
			return nil, nil
		}
		return nil, err
	}
	digest := suggestionSemanticDigest(SuggestionActionMerge, "rule", CaseRelationSameRootCause, CaseGroupSameRootCause, "", union, targetCaseID)
	keepIDs := suggestionAllIDs(keep.FindingID, keep.OtherFindingIDs)
	changed := !slices.Equal(keepIDs, union) ||
		keep.ProposedGroupKind != CaseGroupSameRootCause ||
		keep.InputDigest != digest ||
		keep.FindingID != primary ||
		!slices.Equal(canonicalSuggestionIDs(keep.OtherFindingIDs), canonicalSuggestionIDs(others))
	if changed {
		if _, err := tx.Exec(`UPDATE finding_case_suggestions
SET finding_id=$2, other_finding_ids=$3, proposed_group_kind=$4, input_digest=$5
WHERE id=$1 AND state='pending'`, keep.ID, primary, others, CaseGroupSameRootCause, digest); err != nil {
			return nil, err
		}
	}
	for _, p := range pending[1:] {
		if err := expireSuggestionTx(tx, p.ID, "system", fmt.Sprintf("superseded by suggestion #%d", keep.ID)); err != nil {
			return nil, err
		}
	}
	row := tx.QueryRow(`SELECT `+findingCaseSuggestionCols+` FROM finding_case_suggestions WHERE id=$1`, keep.ID)
	return scanFindingCaseSuggestion(row)
}

func isRuleBasePendingSuggestion(s *FindingCaseSuggestion) bool {
	return isRuleBaseMergeProposal(s.Action, s.Source, s.RelationKind, s.ProposedGroupKind, s.ProposedSeverity)
}

// cleanupFindingCaseSuggestions expires pending suggestions that can no longer
// apply (or are already satisfied), removes semantic duplicates left by older
// digests, and consolidates overlapping deterministic base-rule proposals into
// one pending row per issue cluster. It only mutates source='rule' pending
// rows for expiry/consolidation so pending AI proposals remain untouched until
// a human decides them.
func (d *DB) cleanupFindingCaseSuggestions() (int, error) {
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback() //nolint:errcheck
	pending, err := loadPendingFindingCaseSuggestionsTx(tx)
	if err != nil {
		return 0, err
	}
	if len(pending) == 0 {
		return 0, nil
	}
	expired := 0
	kept := make([]*FindingCaseSuggestion, 0, len(pending))
	for _, s := range pending {
		if s.Source == "rule" {
			reason, stale, err := stalePendingSuggestionReasonTx(tx, s)
			if err != nil {
				return 0, err
			}
			if stale {
				if err := expireSuggestionTx(tx, s.ID, "system", reason); err != nil {
					return 0, err
				}
				expired++
				continue
			}
		}
		kept = append(kept, s)
	}
	// Exact semantic duplicates (for example rows written by an older digest
	// format for the same finding set) collapse to the newest row.
	seen := make(map[string]*FindingCaseSuggestion, len(kept))
	unique := make([]*FindingCaseSuggestion, 0, len(kept))
	for _, s := range kept {
		key := suggestionIdentityKey(s)
		if keep, ok := seen[key]; ok {
			if err := expireSuggestionTx(tx, s.ID, "system", fmt.Sprintf("superseded by suggestion #%d", keep.ID)); err != nil {
				return 0, err
			}
			expired++
			continue
		}
		seen[key] = s
		unique = append(unique, s)
	}
	// Overlapping deterministic base-rule proposals are unioned per target:
	// one click should merge the whole cluster into one case.
	handled := make(map[int64]bool, len(unique))
	for _, seed := range unique {
		if handled[seed.ID] || !isRuleBasePendingSuggestion(seed) {
			continue
		}
		target := int64(0)
		if seed.TargetCaseID != nil {
			target = *seed.TargetCaseID
		}
		comp := []*FindingCaseSuggestion{seed}
		handled[seed.ID] = true
		if target > 0 {
			for _, s := range unique {
				if handled[s.ID] || !isRuleBasePendingSuggestion(s) {
					continue
				}
				st := int64(0)
				if s.TargetCaseID != nil {
					st = *s.TargetCaseID
				}
				if st == target {
					comp = append(comp, s)
					handled[s.ID] = true
				}
			}
		} else {
			for idx := 0; idx < len(comp); idx++ {
				curIDs := suggestionAllIDs(comp[idx].FindingID, comp[idx].OtherFindingIDs)
				for _, s := range unique {
					if handled[s.ID] || !isRuleBasePendingSuggestion(s) {
						continue
					}
					st := int64(0)
					if s.TargetCaseID != nil {
						st = *s.TargetCaseID
					}
					if st != 0 {
						continue
					}
					otherIDs := suggestionAllIDs(s.FindingID, s.OtherFindingIDs)
					if slicesIntersect(curIDs, otherIDs) {
						comp = append(comp, s)
						handled[s.ID] = true
					}
				}
			}
		}
		if len(comp) <= 1 {
			continue
		}
		keep := comp[0]
		union := make([]int64, 0, len(comp)*2)
		for _, s := range comp {
			union = append(union, suggestionAllIDs(s.FindingID, s.OtherFindingIDs)...)
		}
		union = canonicalSuggestionIDs(union)
		if len(union) < 2 || len(union) > FindingCaseMaxMemberBatch {
			continue
		}
		if err := validateConsolidatableSuggestionTx(tx, union, target); err != nil {
			if errors.Is(err, ErrFindingCaseConflict) || errors.Is(err, ErrFindingCaseInvalid) {
				continue
			}
			return 0, err
		}
		primary, others, err := layoutSuggestionProposalTx(tx, union, target)
		if err != nil {
			if errors.Is(err, ErrFindingCaseConflict) || errors.Is(err, ErrFindingCaseInvalid) {
				continue
			}
			return 0, err
		}
		digest := suggestionSemanticDigest(SuggestionActionMerge, "rule", CaseRelationSameRootCause, CaseGroupSameRootCause, "", union, target)
		if _, err := tx.Exec(`UPDATE finding_case_suggestions
SET finding_id=$2, other_finding_ids=$3, proposed_group_kind=$4, input_digest=$5
WHERE id=$1 AND state='pending'`, keep.ID, primary, others, CaseGroupSameRootCause, digest); err != nil {
			return 0, err
		}
		for _, s := range comp[1:] {
			if err := expireSuggestionTx(tx, s.ID, "system", fmt.Sprintf("superseded by suggestion #%d", keep.ID)); err != nil {
				return 0, err
			}
			expired++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return expired, nil
}

func slicesIntersect(a, b []int64) bool {
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] == b[j]:
			return true
		case a[i] < b[j]:
			i++
		default:
			j++
		}
	}
	return false
}
