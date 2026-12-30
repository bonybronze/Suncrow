package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

type FindingCaseSuggestion struct {
	ID                int64           `json:"id"`
	Action            string          `json:"action"`
	FindingID         int64           `json:"finding_id"`
	OtherFindingIDs   []int64         `json:"other_finding_ids"`
	TargetCaseID      *int64          `json:"target_case_id,omitempty"`
	ProposedGroupKind string          `json:"proposed_group_kind,omitempty"`
	ProposedSeverity  string          `json:"proposed_severity,omitempty"`
	RelationKind      string          `json:"relation_kind"`
	Confidence        float64         `json:"confidence"`
	Rationale         string          `json:"rationale"`
	Chain             json.RawMessage `json:"chain,omitempty"`
	Source            string          `json:"source"`
	Model             string          `json:"model,omitempty"`
	PromptVersion     string          `json:"prompt_version,omitempty"`
	InputDigest       string          `json:"input_digest,omitempty"`
	State             string          `json:"state"`
	DecidedBy         string          `json:"decided_by,omitempty"`
	DecidedAt         *time.Time      `json:"decided_at,omitempty"`
	DecisionReason    string          `json:"decision_reason,omitempty"`
	ResultCaseID      *int64          `json:"result_case_id,omitempty"`
	CreatedAt         time.Time       `json:"created_at"`
}

func canonicalSuggestionIDs(ids []int64) []int64 {
	seen := make(map[int64]bool, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func suggestionAllIDs(findingID int64, others []int64) []int64 {
	ids := make([]int64, 0, len(others)+1)
	ids = append(ids, findingID)
	ids = append(ids, others...)
	return canonicalSuggestionIDs(ids)
}

func normalizeSuggestionGroupKind(action, relationKind, proposedGroupKind string) string {
	if action == SuggestionActionMerge && strings.TrimSpace(proposedGroupKind) == "" {
		switch relationKind {
		case CaseRelationSameRootCause:
			return CaseGroupSameRootCause
		case CaseRelationComposite:
			return CaseGroupComposite
		}
	}
	return proposedGroupKind
}

// suggestionSemanticDigest is the stable identity of a proposal. It hashes
// only immutable proposal semantics (source, action, relation/group/severity,
// the canonical finding set and the target case). Finding evidence versions
// and the target case's mutable version/member_count change as work
// progresses; including them made every scan re-insert the same pending merge
// suggestion (or an identical follow-up targeting an updated case).
func suggestionSemanticDigest(action, source, relationKind, proposedGroupKind, proposedSeverity string, ids []int64, targetCaseID int64) string {
	h := sha256.New()
	// Dedup identity includes the proposal semantics, not just the finding
	// set: an AI row must never shadow a rule row (or vice versa), and a
	// same-root proposal must not swallow a composite escalation with a
	// different severity. Same source + same complete proposal still dedups.
	fmt.Fprintf(h, "v2|a:%s|s:%s|r:%s|g:%s|p:%s|t:%d|ids:%v\n",
		action, source, relationKind, proposedGroupKind, proposedSeverity, targetCaseID, canonicalSuggestionIDs(ids))
	return hex.EncodeToString(h.Sum(nil))
}

func suggestionIdentityKey(s *FindingCaseSuggestion) string {
	target := int64(0)
	if s.TargetCaseID != nil {
		target = *s.TargetCaseID
	}
	ids := suggestionAllIDs(s.FindingID, s.OtherFindingIDs)
	group := normalizeSuggestionGroupKind(s.Action, s.RelationKind, s.ProposedGroupKind)
	return suggestionSemanticDigest(s.Action, s.Source, s.RelationKind, group, strings.ToLower(strings.TrimSpace(s.ProposedSeverity)), ids, target)
}

func sameSuggestionProposal(row *FindingCaseSuggestion, action, source, relationKind, proposedGroupKind, proposedSeverity string, ids []int64, targetCaseID int64) bool {
	if row.Action != action || row.Source != source || row.RelationKind != relationKind {
		return false
	}
	if normalizeSuggestionGroupKind(row.Action, row.RelationKind, row.ProposedGroupKind) != proposedGroupKind {
		return false
	}
	if strings.ToLower(strings.TrimSpace(row.ProposedSeverity)) != proposedSeverity {
		return false
	}
	rowTarget := int64(0)
	if row.TargetCaseID != nil {
		rowTarget = *row.TargetCaseID
	}
	if rowTarget != targetCaseID {
		return false
	}
	return slices.Equal(suggestionAllIDs(row.FindingID, row.OtherFindingIDs), ids)
}

func isRuleBaseMergeProposal(action, source, relationKind, proposedGroupKind, proposedSeverity string) bool {
	return action == SuggestionActionMerge && source == "rule" &&
		relationKind == CaseRelationSameRootCause &&
		normalizeSuggestionGroupKind(action, relationKind, proposedGroupKind) == CaseGroupSameRootCause &&
		strings.ToLower(strings.TrimSpace(proposedSeverity)) == ""
}

func scanFindingCaseSuggestion(row interface{ Scan(...any) error }) (*FindingCaseSuggestion, error) {
	s := &FindingCaseSuggestion{}
	var target, result sql.NullInt64
	var decidedAt sql.NullTime
	var chainText, othersText string
	err := row.Scan(&s.ID, &s.Action, &s.FindingID, &othersText, &target, &s.ProposedGroupKind, &s.ProposedSeverity,
		&s.RelationKind, &s.Confidence, &s.Rationale, &chainText, &s.Source, &s.Model, &s.PromptVersion,
		&s.InputDigest, &s.State, &s.DecidedBy, &decidedAt, &s.DecisionReason, &result, &s.CreatedAt)
	if err != nil {
		return nil, err
	}
	if othersText != "" && othersText != "null" {
		if err := json.Unmarshal([]byte(othersText), &s.OtherFindingIDs); err != nil {
			return nil, err
		}
	}
	if s.OtherFindingIDs == nil {
		s.OtherFindingIDs = []int64{}
	}
	if chainText != "" {
		s.Chain = json.RawMessage(chainText)
	}
	if target.Valid {
		v := target.Int64
		s.TargetCaseID = &v
	}
	if result.Valid {
		v := result.Int64
		s.ResultCaseID = &v
	}
	if decidedAt.Valid {
		v := decidedAt.Time
		s.DecidedAt = &v
	}
	return s, nil
}

const findingCaseSuggestionCols = `id, action, finding_id, array_to_json(other_finding_ids)::text, target_case_id, proposed_group_kind, proposed_severity,
 relation_kind, confidence, rationale, chain::text, source, model, prompt_version, input_digest, state,
 decided_by, decided_at, decision_reason, result_case_id, created_at`

// CreateFindingCaseSuggestion records a pending suggestion. Agent / triage
// callers can only reach the suggestion table; they never mutate cases.
//
// callerTaskID is server-owned (never a model parameter): when positive, every
// finding id and target_case_id must be visible to that task (the task itself,
// plus direct source tasks for triage tasks); otherwise they are rejected with
// the same not-found errors as ids that do not exist. Zero means an
// unrestricted system/operator caller (rule scans, archive restore, tests).
func (d *DB) CreateFindingCaseSuggestion(source, action string, findingID int64, otherIDs []int64, targetCaseID int64,
	relationKind, rationale string, confidence float64, chain []byte, model, promptVersion, proposedGroupKind, proposedSeverity string, callerTaskID int64) (*FindingCaseSuggestion, error) {
	action = strings.ToLower(strings.TrimSpace(action))
	source = strings.ToLower(strings.TrimSpace(source))
	if action != SuggestionActionMerge && action != SuggestionActionDetach {
		return nil, fmt.Errorf("%w: action must be merge or detach", ErrFindingCaseInvalid)
	}
	if source != "rule" && source != "ai" {
		return nil, fmt.Errorf("%w: unknown suggestion source %q", ErrFindingCaseInvalid, source)
	}
	if findingID <= 0 {
		return nil, fmt.Errorf("%w: finding id is required", ErrFindingCaseInvalid)
	}
	rationale = normalizeCaseText(rationale, findingCaseMaxNote)
	if action == SuggestionActionDetach {
		if rationale == "" {
			return nil, fmt.Errorf("%w: a detach suggestion requires a rationale", ErrFindingCaseInvalid)
		}
		if targetCaseID <= 0 {
			return nil, fmt.Errorf("%w: a detach suggestion requires target_case_id", ErrFindingCaseInvalid)
		}
		otherIDs = nil
		proposedGroupKind = ""
		proposedSeverity = ""
	} else {
		relationKind = strings.ToLower(strings.TrimSpace(relationKind))
		if relationKind == "" {
			relationKind = CaseRelationSameRootCause
		}
		if relationKind == CaseRelationFingerprintDuplicate || relationKind == CaseRelationLegacyManual || !validRelationKind(relationKind) {
			return nil, fmt.Errorf("%w: relation_kind %q cannot be suggested", ErrFindingCaseInvalid, relationKind)
		}
		others, err := distinctPositiveIDs(otherIDs)
		if err != nil {
			return nil, err
		}
		if len(others) == 0 {
			return nil, fmt.Errorf("%w: a merge suggestion needs at least one other finding", ErrFindingCaseInvalid)
		}
		otherIDs = others
		if relationKind == CaseRelationComposite && rationale == "" {
			return nil, fmt.Errorf("%w: a composite escalation suggestion requires a rationale", ErrFindingCaseInvalid)
		}
		proposedGroupKind = strings.ToLower(strings.TrimSpace(proposedGroupKind))
		switch proposedGroupKind {
		case "", CaseGroupSameRootCause, CaseGroupComposite, CaseGroupMixed, CaseGroupDedup:
		default:
			return nil, fmt.Errorf("%w: unknown proposed_group_kind %q", ErrFindingCaseInvalid, proposedGroupKind)
		}
		if proposedGroupKind == "" && relationKind == CaseRelationComposite {
			proposedGroupKind = CaseGroupComposite
		}
		if proposedGroupKind == "" && relationKind == CaseRelationSameRootCause {
			proposedGroupKind = CaseGroupSameRootCause
		}
		proposedSeverity = strings.ToLower(strings.TrimSpace(proposedSeverity))
		if proposedSeverity != "" && !ValidSeverity(proposedSeverity) {
			return nil, fmt.Errorf("%w: proposed_severity must be critical, high, medium or low", ErrFindingCaseInvalid)
		}
	}
	if len(chain) == 0 {
		chain = []byte("[]")
	}
	if !json.Valid(chain) {
		return nil, fmt.Errorf("%w: chain must be valid JSON", ErrFindingCaseInvalid)
	}
	tx, err := d.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	ids := suggestionAllIDs(findingID, otherIDs)
	if callerTaskID > 0 {
		outside, err := findingsOutsideTaskScope(tx, callerTaskID, ids)
		if err != nil {
			return nil, err
		}
		if len(outside) > 0 {
			return nil, findingIDsNotFoundError(outside)
		}
	}
	basics, err := loadCaseFindingBasicsTx(tx, ids)
	if err != nil {
		return nil, err
	}
	if err := checkGlobalCaseBlocksTx(tx, ids); err != nil {
		return nil, err
	}
	if targetCaseID > 0 {
		if callerTaskID > 0 {
			visible, err := findingCaseVisibleToTask(tx, targetCaseID, callerTaskID)
			if err != nil {
				return nil, err
			}
			if !visible {
				return nil, ErrFindingCaseNotFound
			}
		}
		var state string
		err := tx.QueryRow(`SELECT state FROM finding_cases WHERE id=$1`, targetCaseID).Scan(&state)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrFindingCaseNotFound
		}
		if err != nil {
			return nil, err
		}
		if state != FindingCaseActive {
			return nil, fmt.Errorf("%w: case %d is %s", ErrFindingCaseConflict, targetCaseID, state)
		}
		if action == SuggestionActionDetach {
			var member bool
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM finding_case_members WHERE case_id=$1 AND finding_id=$2)`, targetCaseID, findingID).Scan(&member); err != nil {
				return nil, err
			}
			if !member {
				return nil, fmt.Errorf("%w: finding %d is not a member of case %d", ErrFindingCaseConflict, findingID, targetCaseID)
			}
		}
	}
	var mergeMemberCases map[int64]int64
	if action == SuggestionActionMerge {
		mergeMemberCases, err = memberCaseIDsTx(tx, ids)
		if err != nil {
			return nil, err
		}
		for _, id := range ids {
			if cid, exists := mergeMemberCases[id]; exists && cid != targetCaseID {
				return nil, fmt.Errorf("%w: finding %d already belongs to case %d", ErrFindingCaseConflict, id, cid)
			}
		}
	}
	if action == SuggestionActionMerge && proposedSeverity != "" {
		var severities []string
		for _, b := range basics {
			if !dismissesFindingDedup(strings.ToLower(strings.TrimSpace(b.Status))) {
				severities = append(severities, b.Severity)
			}
		}
		if targetCaseID > 0 {
			states, err := loadCaseMemberStatesTx(tx, targetCaseID)
			if err != nil {
				return nil, err
			}
			for _, st := range states {
				if !dismissesFindingDedup(strings.ToLower(strings.TrimSpace(st.Status))) {
					severities = append(severities, st.Severity)
				}
			}
		}
		if derived := maxFindingSeverity(severities); ValidSeverity(derived) && severityRank(proposedSeverity) < severityRank(derived) {
			return nil, fmt.Errorf("%w: proposed_severity %s cannot be lower than the derived maximum %s; propose at least %s or omit proposed_severity",
				ErrFindingCaseInvalid, proposedSeverity, derived, derived)
		}
	}
	var target any
	if targetCaseID > 0 {
		target = targetCaseID
	}
	if otherIDs == nil {
		otherIDs = []int64{}
	}
	digest := suggestionSemanticDigest(action, source, relationKind, proposedGroupKind, proposedSeverity, ids, targetCaseID)

	// Deterministic base-rule proposals for the same cluster (findings that
	// overlap through shared asset references, or standalone findings that all
	// target the same existing case) are consolidated into one pending row so
	// confirming the merge once covers the whole cluster.
	if isRuleBaseMergeProposal(action, source, relationKind, proposedGroupKind, proposedSeverity) {
		consolidated, err := consolidateRuleBaseSuggestionTx(tx, ids, targetCaseID)
		if err != nil {
			return nil, err
		}
		if consolidated != nil {
			if err := tx.Commit(); err != nil {
				return nil, err
			}
			return consolidated, nil
		}
	}

	existingRows, err := findCandidateSuggestionsTx(tx, action, source, targetCaseID, ids)
	if err != nil {
		return nil, err
	}
	var acceptedMatch *FindingCaseSuggestion
	var closedMatch *FindingCaseSuggestion
	var duplicatePending []*FindingCaseSuggestion
	for _, existing := range existingRows {
		if !sameSuggestionProposal(existing, action, source, relationKind, proposedGroupKind, proposedSeverity, ids, targetCaseID) {
			continue
		}
		switch existing.State {
		case SuggestionStateAccepted:
			if acceptedMatch == nil {
				acceptedMatch = existing
			}
		case SuggestionStatePending:
			if closedMatch == nil {
				closedMatch = existing
			}
			duplicatePending = append(duplicatePending, existing)
		case SuggestionStateRejected, SuggestionStateExpired:
			if closedMatch == nil {
				closedMatch = existing
			}
		}
	}
	if acceptedMatch != nil {
		satisfied, _, err := suggestionSatisfiedTx(tx, acceptedMatch)
		if err != nil {
			return nil, err
		}
		if satisfied {
			for _, duplicate := range duplicatePending {
				if err := expireSuggestionTx(tx, duplicate.ID, "system", fmt.Sprintf("superseded by suggestion #%d", acceptedMatch.ID)); err != nil {
					return nil, err
				}
			}
			if err := tx.Commit(); err != nil {
				return nil, err
			}
			return acceptedMatch, nil
		}
	}
	// A pending suggestion is returned as-is, and a previously
	// rejected/expired one for the same proposal is not re-raised.
	if closedMatch != nil {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return closedMatch, nil
	}
	if action == SuggestionActionMerge && targetCaseID > 0 {
		allInTarget := true
		for _, id := range ids {
			if mergeMemberCases[id] != targetCaseID {
				allInTarget = false
				break
			}
		}
		if allInTarget {
			return nil, fmt.Errorf("%w: findings are already members of case %d", ErrFindingCaseConflict, targetCaseID)
		}
	}
	var id int64
	err = tx.QueryRow(`INSERT INTO finding_case_suggestions
(action, finding_id, other_finding_ids, target_case_id, relation_kind, confidence, rationale, chain, source, model, prompt_version, input_digest, proposed_group_kind, proposed_severity)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9,$10,$11,$12,$13,$14) RETURNING id`,
		action, findingID, otherIDs, target, relationKind, confidence, rationale, string(chain), source, model, promptVersion, digest, proposedGroupKind, proposedSeverity).Scan(&id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			_ = tx.Rollback()
			row := d.QueryRow(`SELECT `+findingCaseSuggestionCols+` FROM finding_case_suggestions
WHERE state='pending' AND input_digest=$1 ORDER BY id DESC LIMIT 1`, digest)
			if existing, scanErr := scanFindingCaseSuggestion(row); scanErr == nil {
				return existing, nil
			}
		}
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	row := d.QueryRow(`SELECT `+findingCaseSuggestionCols+` FROM finding_case_suggestions WHERE id=$1`, id)
	return scanFindingCaseSuggestion(row)
}

// ListFindingCaseSuggestions returns suggestions filtered by state ("" = any).
func (d *DB) ListFindingCaseSuggestions(state string, limit int) ([]*FindingCaseSuggestion, error) {
	items, _, err := d.ListFindingCaseSuggestionsPage(state, limit, 0)
	return items, err
}

// ListFindingCaseSuggestionsPage returns one page of suggestions plus the total
// number matching the state filter. The newest suggestions come first.
func (d *DB) ListFindingCaseSuggestionsPage(state string, limit, offset int) ([]*FindingCaseSuggestion, int, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	state = strings.ToLower(strings.TrimSpace(state))
	if state == "" || state == SuggestionStatePending {
		if _, err := d.cleanupFindingCaseSuggestions(); err != nil {
			return nil, 0, err
		}
	}
	where := ""
	args := []any{}
	if state != "" {
		where = ` WHERE state=$1`
		args = append(args, state)
	}
	var total int
	if err := d.QueryRow(`SELECT COUNT(*) FROM finding_case_suggestions`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	listArgs := append(append([]any{}, args...), limit, offset)
	query := fmt.Sprintf(`SELECT %s FROM finding_case_suggestions%s ORDER BY id DESC LIMIT $%d OFFSET $%d`,
		findingCaseSuggestionCols, where, len(args)+1, len(args)+2)
	rows, err := d.Query(query, listArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := make([]*FindingCaseSuggestion, 0, limit)
	for rows.Next() {
		s, err := scanFindingCaseSuggestion(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// DecideFindingCaseSuggestion accepts or rejects a pending suggestion. Accept
// re-validates by running the normal (relation-checked) case operation with the
// confirming human as actor; repeated accepts are idempotent.
func (d *DB) DecideFindingCaseSuggestion(id int64, accept bool, actor, reason string) (*FindingCaseSuggestion, error) {
	if id <= 0 {
		return nil, fmt.Errorf("%w: suggestion id is required", ErrFindingCaseInvalid)
	}
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "operator"
	}
	reason = normalizeCaseText(reason, findingCaseMaxNote)
	row := d.QueryRow(`SELECT `+findingCaseSuggestionCols+` FROM finding_case_suggestions WHERE id=$1`, id)
	s, err := scanFindingCaseSuggestion(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: suggestion %d not found", ErrFindingCaseNotFound, id)
	}
	if err != nil {
		return nil, err
	}
	if s.State != SuggestionStatePending {
		return s, nil
	}
	if !accept {
		_, err := d.Exec(`UPDATE finding_case_suggestions SET state='rejected', decided_by=$2, decided_at=now(), decision_reason=$3
WHERE id=$1 AND state='pending'`, id, actor, reason)
		if err != nil {
			return nil, err
		}
		row = d.QueryRow(`SELECT `+findingCaseSuggestionCols+` FROM finding_case_suggestions WHERE id=$1`, id)
		return scanFindingCaseSuggestion(row)
	}
	var resultCaseID int64
	var opErr error
	var confirmNote string
	switch s.Action {
	case SuggestionActionDetach:
		if s.TargetCaseID == nil {
			opErr = fmt.Errorf("%w: detach suggestion has no target case", ErrFindingCaseInvalid)
			break
		}
		_, opErr = d.DetachFindingFromCaseGlobal(*s.TargetCaseID, s.FindingID, s.Rationale, actor)
		resultCaseID = *s.TargetCaseID
	case SuggestionActionMerge:
		var rels []FindingCaseRelationInput
		for _, other := range s.OtherFindingIDs {
			rels = append(rels, FindingCaseRelationInput{
				FindingA: s.FindingID, FindingB: other, RelationKind: s.RelationKind, Rationale: s.Rationale,
			})
		}
		var c *FindingCase
		if s.TargetCaseID != nil && *s.TargetCaseID > 0 {
			c, opErr = d.MergeIntoGlobalFindingCase(*s.TargetCaseID, append([]int64{s.FindingID}, s.OtherFindingIDs...), rels, actor)
		} else {
			c, opErr = d.CreateGlobalFindingCase(actor, "", "", append([]int64{s.FindingID}, s.OtherFindingIDs...), rels)
		}
		if c != nil {
			resultCaseID = c.ID
		}
		if opErr == nil && c != nil && s.RelationKind == CaseRelationComposite {
			confirmNote = d.confirmCompositeSuggestionSeverity(c, s, actor)
		}
	default:
		opErr = fmt.Errorf("%w: unknown suggestion action %q", ErrFindingCaseInvalid, s.Action)
	}
	if opErr != nil {
		if errors.Is(opErr, ErrFindingCaseConflict) || errors.Is(opErr, ErrFindingCaseInvalid) || errors.Is(opErr, ErrFindingCaseNotFound) {
			_, _ = d.Exec(`UPDATE finding_case_suggestions SET state='expired', decided_by=$2, decided_at=now(), decision_reason=$3
WHERE id=$1 AND state='pending'`, id, actor, normalizeCaseText(opErr.Error(), findingCaseMaxNote))
		}
		return nil, opErr
	}
	decisionReason := normalizeCaseText(strings.TrimSpace(reason+confirmNote), findingCaseMaxNote)
	_, err = d.Exec(`UPDATE finding_case_suggestions SET state='accepted', decided_by=$2, decided_at=now(),
       decision_reason=$3, result_case_id=$4 WHERE id=$1 AND state='pending'`, id, actor, decisionReason, resultCaseID)
	if err != nil {
		return nil, err
	}
	row = d.QueryRow(`SELECT `+findingCaseSuggestionCols+` FROM finding_case_suggestions WHERE id=$1`, id)
	return scanFindingCaseSuggestion(row)
}

// confirmCompositeSuggestionSeverity turns a human-accepted composite
// escalation suggestion with an explicit proposed_severity into a confirmed
// combined severity. An empty proposal leaves the case on derived_max (no
// implicit severity decision). A proposal that is invalid or lower than the
// merged case's derived maximum is not silently replaced: the merge still
// completes, no confirmation is written, and the returned note is appended to
// the suggestion decision reason so the operator can confirm manually.
func (d *DB) confirmCompositeSuggestionSeverity(c *FindingCase, s *FindingCaseSuggestion, actor string) string {
	confirmSev := strings.ToLower(strings.TrimSpace(s.ProposedSeverity))
	if confirmSev == "" {
		return ""
	}
	if !ValidSeverity(confirmSev) {
		return fmt.Sprintf("; severity not confirmed: invalid proposed severity %q", s.ProposedSeverity)
	}
	derived := strings.ToLower(strings.TrimSpace(c.Severity))
	if ValidSeverity(derived) && severityRank(confirmSev) < severityRank(derived) {
		return fmt.Sprintf("; severity not confirmed: proposed %q is lower than derived %q; confirm manually if the higher value is correct", confirmSev, derived)
	}
	rationale := strings.TrimSpace(s.Rationale)
	if rationale == "" {
		rationale = fmt.Sprintf("composite escalation confirmed from suggestion #%d", s.ID)
	}
	if _, err := d.ConfirmFindingCaseSeverity(c.ID, confirmSev, rationale, actor); err != nil {
		return "; severity confirmation skipped: " + err.Error()
	}
	return ""
}
