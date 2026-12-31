package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/LCUstiEcho/suncrow/db"
)

// queueRiskRecomputeForAssets runs after read-only HTTP evidence has been
// written. It only rematches CVEs that currently have a lead on one of the
// changed assets; the complete asset index is loaded so other assets' matches
// are never cleared by a partial evaluation.
func (s *Server) queueRiskRecomputeForAssets(assetIDs ...int64) {
	ids := uniqueRiskAssetIDs(assetIDs)
	if len(ids) == 0 {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		if err := s.recomputeRiskIntelForAssets(ctx, ids); err != nil {
			log.Printf("[risk-intel] targeted recompute after version evidence failed: %v", err)
		}
	}()
}

func uniqueRiskAssetIDs(values []int64) []int64 {
	seen := map[int64]bool{}
	out := make([]int64, 0, len(values))
	for _, value := range values {
		if value <= 0 || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (s *Server) handleAssetHTTPCompletion(ctx context.Context, assetID int64, probeErr error) {
	if s == nil || s.m == nil || s.m.PG() == nil {
		return
	}
	if probeErr != nil {
		if err := s.m.PG().CollectionGaps().RecordProductVersionCollectionFailure(
			ctx, assetID, probeErr.Error()); err != nil {
			log.Printf("[risk-intel] record version collection failure: %v", err)
		}
		return
	}
	s.queueRiskRecomputeForAssets(assetID)
}

func (s *Server) recomputeRiskIntelForAssets(ctx context.Context, assetIDs []int64) error {
	if s == nil || s.m == nil || s.m.PG() == nil {
		return nil
	}
	store := s.m.PG().RiskCalendar()
	targets, err := store.RiskLeadTargetsForAssets(ctx, assetIDs)
	if err != nil || len(targets) == 0 {
		return err
	}

	cveSet := map[string]bool{}
	refSet := map[int64]bool{}
	for _, target := range targets {
		cveSet[target.CVEID] = true
		refSet[target.AssetRefID] = true
	}
	cveIDs := make([]string, 0, len(cveSet))
	for cveID := range cveSet {
		cveIDs = append(cveIDs, cveID)
	}
	sort.Strings(cveIDs)
	refIDs := make([]int64, 0, len(refSet))
	for refID := range refSet {
		refIDs = append(refIDs, refID)
	}
	sort.Slice(refIDs, func(i, j int) bool { return refIDs[i] < refIDs[j] })

	rules, err := store.RiskIntelRulesByIDs(ctx, cveIDs)
	if err != nil {
		return err
	}
	ruleByID := make(map[string]db.RiskCVEFingerprint, len(rules))
	for _, rule := range rules {
		ruleByID[rule.CVEID] = rule
	}

	// Serialize with the scheduled sync so a full replay cannot interleave
	// between the candidate evaluation and this targeted replacement.
	riskIntelSyncMu.Lock()
	defer riskIntelSyncMu.Unlock()

	assets, err := store.RiskIntelAssets(ctx)
	if err != nil {
		return err
	}
	idx := newRiskMatchIndex(assets)
	for _, cveID := range cveIDs {
		rule, ok := ruleByID[cveID]
		if !ok || rule.MatchRules.SchemaVersion != riskMatchRulesSchemaVersion {
			continue
		}
		matches, leads := idx.matchIntel(rule.Vendor, rule.Product, rule.CPEs, rule.MatchRules)
		if err := store.ReplaceRiskCVEIntel(ctx, cveID, riskMatcherVersion, matches, leads); err != nil {
			return err
		}
	}

	states, err := store.RiskIntelResolutionStates(ctx, cveIDs, refIDs)
	if err != nil {
		return err
	}
	stateByKey := make(map[string]db.RiskIntelResolutionState, len(states))
	for _, state := range states {
		stateByKey[riskResolutionKey(state.CVEID, state.AssetRefID, state.ProductKey)] = state
	}

	events := make([]db.RiskVersionResolution, 0, len(targets))
	type gapAggregate struct {
		assetRefID int64
		productKey string
		outcomes   map[string]int
	}
	gapAggregates := map[string]*gapAggregate{}
	for _, target := range targets {
		state, ok := stateByKey[riskResolutionKey(target.CVEID, target.AssetRefID, target.ProductKey)]
		outcome := "not_applicable"
		evidence := ""
		if ok {
			switch {
			case state.Conflict:
				outcome = "conflict"
			case state.Lead:
				outcome = "still_unverified"
			case state.Confirmed:
				outcome = "confirmed"
			}
			if strings.TrimSpace(state.Evidence) != "" && json.Valid([]byte(state.Evidence)) {
				evidence = state.Evidence
			}
		}
		detail := map[string]any{
			"before": map[string]string{
				"state": "lead", "reason": target.Reason,
			},
			"after": outcome,
		}
		if evidence != "" {
			detail["evidence"] = json.RawMessage(evidence)
		}
		rawDetail, _ := json.Marshal(detail)
		events = append(events, db.RiskVersionResolution{
			CVEID: target.CVEID, AssetRefID: target.AssetRefID,
			CompanyID: target.CompanyID, ProductKey: target.ProductKey,
			Outcome: outcome, Detail: string(rawDetail),
		})
		key := riskResolutionKey("", target.AssetRefID, target.ProductKey)
		aggregate := gapAggregates[key]
		if aggregate == nil {
			aggregate = &gapAggregate{
				assetRefID: target.AssetRefID, productKey: target.ProductKey,
				outcomes: map[string]int{},
			}
			gapAggregates[key] = aggregate
		}
		aggregate.outcomes[outcome]++
	}

	gaps := make([]db.RiskVersionGapResolution, 0, len(gapAggregates))
	for _, aggregate := range gapAggregates {
		outcome := riskVersionGapOutcome(aggregate.outcomes)
		raw, _ := json.Marshal(map[string]any{
			"outcome": outcome, "cve_results": aggregate.outcomes,
		})
		gaps = append(gaps, db.RiskVersionGapResolution{
			AssetRefID: aggregate.assetRefID, ProductKey: aggregate.productKey,
			Outcome: outcome, Detail: string(raw),
		})
	}
	if err := store.RecordRiskVersionResolutions(ctx, events, gaps); err != nil {
		return err
	}
	// Products may have moved out of an unresolved state; updating this state
	// keeps the regular gap reconciler from trying to count another attempt.
	s.markExternalAssetGapRefresh(ctx, assetIDs)
	return nil
}

func riskResolutionKey(cveID string, assetRefID int64, productKey string) string {
	return strings.TrimSpace(cveID) + "\x00" + strings.TrimSpace(productKey) + "\x00" +
		strings.TrimSpace(formatRiskInt64(assetRefID))
}

func formatRiskInt64(value int64) string {
	if value == 0 {
		return "0"
	}
	var digits [20]byte
	index := len(digits)
	for value > 0 {
		index--
		digits[index] = byte('0' + value%10)
		value /= 10
	}
	return string(digits[index:])
}

func riskVersionGapOutcome(outcomes map[string]int) string {
	switch {
	case outcomes["conflict"] > 0:
		return "conflict"
	case outcomes["still_unverified"] > 0:
		return "still_unverified"
	case outcomes["confirmed"] > 0:
		return "confirmed"
	default:
		return "not_applicable"
	}
}

type riskVersionEvidenceRequest struct {
	AssetRefID int64  `json:"asset_ref_id"`
	ProductKey string `json:"product_key"`
}

// executeRiskVersionEvidence is the workbench's direct "collect version"
// entry. It ensures one exact product gap, checks the same authorization gate
// as the asset gap page, and only increments attempt_count after a real
// read-only HTTP probe has entered the enrichment queue.
func (s *Server) executeRiskVersionEvidence(w http.ResponseWriter, r *http.Request) {
	if s.m == nil || s.m.PG() == nil {
		writeErr(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	var body riskVersionEvidenceRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	gap, err := s.m.PG().CollectionGaps().EnsureProductVersionGap(
		r.Context(), body.AssetRefID, body.ProductKey)
	if err != nil {
		if err == db.ErrAssetGapNotFound {
			writeErr(w, http.StatusConflict, "the product lead is no longer active")
			return
		}
		writeAssetGapError(w, err)
		return
	}
	var companyID int64
	if err := s.m.PG().QueryRowContext(r.Context(), `
SELECT COALESCE(company_id,0) FROM asset_owner_scopes WHERE id=$1`,
		gap.OwnerScopeID).Scan(&companyID); err != nil {
		writeAssetGapError(w, err)
		return
	}
	if companyID <= 0 {
		writeErr(w, http.StatusPreconditionFailed, "assign the asset to a company before running collection")
		return
	}
	authorized, err := s.m.PG().Authorizations().Active(r.Context(), companyID)
	if err != nil {
		writeAssetGapError(w, err)
		return
	}
	if !authorized {
		writeErr(w, http.StatusPreconditionFailed, "a current company authorization window is required before collection")
		return
	}
	started, reason, updated, err := s.startProductVersionCollection(r.Context(), gap)
	if err != nil {
		writeAssetGapError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"started": started, "reason": reason, "gap": updated,
	})
}

func (s *Server) startProductVersionCollection(
	ctx context.Context,
	gap *db.AssetCollectionGap,
) (bool, string, *db.AssetCollectionGap, error) {
	if gap == nil || gap.AssetRefID == nil {
		return false, "", gap, db.ErrAssetGapInvalid
	}
	var localID sql.NullInt64
	if err := s.m.PG().QueryRowContext(ctx, `
SELECT local_id FROM asset_refs
WHERE id=$1 AND plane='external' AND archived_at IS NULL AND merged_into_ref_id IS NULL`,
		*gap.AssetRefID).Scan(&localID); err != nil {
		if errors.Is(err, sql.ErrNoRows) || !localID.Valid {
			return false, "blocked_no_target", gap, nil
		}
		return false, "", gap, err
	}
	assets, err := s.m.Assets().GetByIDs([]int64{localID.Int64})
	if err != nil {
		return false, "", gap, err
	}
	if len(assets) == 0 {
		return false, "blocked_no_target", gap, nil
	}
	asset := assets[0]
	if !isHTTPURL(asset.URL) {
		updated, err := s.m.PG().CollectionGaps().RecordBlockedOutcome(
			ctx, gap.ID, "blocked_no_url", "The asset has no HTTP URL to fingerprint read-only.")
		if err != nil {
			return false, "", gap, err
		}
		return false, "blocked_no_url", updated, nil
	}
	var task *Task
	for _, taskID := range asset.TaskIDs {
		if found, ok := s.m.Task(strconv.FormatInt(taskID, 10)); ok {
			task = found
			break
		}
	}
	if task == nil {
		updated, err := s.m.PG().CollectionGaps().RecordBlockedOutcome(
			ctx, gap.ID, "blocked_no_task", "HTTP collection needs a live task target scope.")
		if err != nil {
			return false, "", gap, err
		}
		return false, "blocked_no_task", updated, nil
	}
	states, err := s.m.PG().Completion().States([]int64{asset.ID})
	if err != nil {
		return false, "", gap, err
	}
	if completionActive(states[asset.ID][db.CompletionKindHTTP]) {
		updated, err := s.m.PG().CollectionGaps().RecordBlockedOutcome(
			ctx, gap.ID, "in_progress", "A read-only HTTP collection is already running for this asset.")
		if err != nil {
			return false, "", gap, err
		}
		return false, "in_progress", updated, nil
	}
	if err := s.m.PG().Completion().Reset(db.CompletionKindHTTP, asset.ID); err != nil {
		return false, "", gap, err
	}
	var attemptStartedAt time.Time
	if err := s.m.PG().QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&attemptStartedAt); err != nil {
		return false, "", gap, err
	}
	if !s.m.Enrich().ProbeSiteForce(s.assetProbeContext(task), asset.ID, asset.URL) {
		_ = s.m.PG().Completion().MarkFailed(db.CompletionKindHTTP, asset.ID, "queue_full")
		updated, recordErr := s.m.PG().CollectionGaps().RecordBlockedOutcome(
			ctx, gap.ID, "queue_full", "The enrichment queue is full; retry after current work drains.")
		if recordErr != nil {
			return false, "", gap, recordErr
		}
		return false, "queue_full", updated, nil
	}
	updated, err := s.m.PG().CollectionGaps().RecordAttemptOutcome(
		ctx, gap.ID, "queued", "Read-only HTTP evidence collection queued.",
		attemptStartedAt)
	if errors.Is(err, db.ErrAssetGapNotFound) {
		// A very fast worker can finish and close the gap between enqueue and
		// this write. That is a successful start, not a failed API request.
		closed, getErr := s.m.PG().CollectionGaps().Get(ctx, gap.ID)
		return true, "", closed, getErr
	}
	if err != nil {
		return false, "", gap, err
	}
	return true, "", updated, nil
}
