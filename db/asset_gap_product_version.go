package db

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// detectProductVersionGaps derives collection work from active risk leads.
// One asset can have several unresolved products, so the product key is the
// gap's subject instead of being folded into one asset-wide row.
func (s *CollectionGapStore) detectProductVersionGaps(
	ctx context.Context,
	companyID, scopeID, assetRefID int64,
	productKey string,
) ([]detectedAssetGap, error) {
	productKey = strings.ToLower(strings.TrimSpace(productKey))
	rows, err := s.db.QueryContext(ctx, `
SELECT s.id, r.id, COALESCE(a.type, ''),
       COALESCE(
         NULLIF(a.domain,''), NULLIF(a.root_domain,''), NULLIF(a.ip,''), NULLIF(a.url,''),
         NULLIF(r.display_name,''), r.ref_key
       ) || ' · ' || COALESCE(MAX(NULLIF(l.product_name,'')), l.product_key),
       l.product_key,
       bool_or(l.reason = 'version_conflict'),
       bool_or(c.kev_due_at IS NOT NULL AND c.kev_due_at < CURRENT_DATE),
       bool_or(c.kev_added_at IS NOT NULL),
       COALESCE(MAX(c.cvss), 0)
FROM risk_intel_leads l
JOIN risk_intel_cves c ON c.cve_id = l.cve_id
JOIN asset_refs r ON r.id = l.asset_ref_id
JOIN asset_owner_scopes s ON s.id = r.owner_scope_id
LEFT JOIN assets a ON a.id = r.local_id
WHERE l.active
  AND r.plane = 'external'
  AND r.archived_at IS NULL
  AND r.merged_into_ref_id IS NULL
  AND ($1::bigint = 0 OR s.company_id = $1::bigint)
  AND ($2::bigint = 0 OR s.id = $2::bigint)
  AND ($3::bigint = 0 OR r.id = $3::bigint)
  AND ($4 = '' OR l.product_key = $4)
GROUP BY s.id, r.id, a.type, a.domain, a.root_domain, a.ip, a.url,
         r.display_name, r.ref_key, l.product_key
ORDER BY l.product_key, r.id`, companyID, scopeID, assetRefID, productKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []detectedAssetGap{}
	for rows.Next() {
		var gap detectedAssetGap
		var conflict, overdueKEV, kev bool
		var cvss float64
		if err := rows.Scan(
			&gap.OwnerScopeID, &gap.AssetRefID, &gap.EntityKind, &gap.EntityName,
			&gap.SubjectKey, &conflict, &overdueKEV, &kev, &cvss,
		); err != nil {
			return nil, err
		}
		gap.Plane = AssetPlaneExternal
		gap.GapCode = AssetGapProductVersionMissing
		gap.TemplateVersion = 2
		gap.MissingFields = []string{"product_version"}
		gap.Reason = "not_collected"
		gap.Action = "complete"
		gap.Priority = riskVersionGapPriority(overdueKEV, kev, cvss)
		if conflict {
			gap.MissingFields = append(gap.MissingFields, "conflicting_versions")
		}
		out = append(out, gap)
	}
	return out, rows.Err()
}

func riskVersionGapPriority(overdueKEV, kev bool, cvss float64) int {
	switch {
	case overdueKEV:
		return 100
	case kev:
		return 92
	case cvss >= 9:
		return 88
	case cvss >= 7:
		return 80
	case cvss >= 4:
		return 72
	default:
		return 65
	}
}

// EnsureProductVersionGap inserts or reopens the exact product gap so the risk
// workbench can start collection without waiting for a background reconcile.
// It only succeeds while the requested lead is active.
func (s *CollectionGapStore) EnsureProductVersionGap(
	ctx context.Context,
	assetRefID int64,
	productKey string,
) (*AssetCollectionGap, error) {
	productKey = strings.ToLower(strings.TrimSpace(productKey))
	if assetRefID <= 0 || productKey == "" {
		return nil, ErrAssetGapInvalid
	}
	found, err := s.detectProductVersionGaps(ctx, 0, 0, assetRefID, productKey)
	if err != nil {
		return nil, err
	}
	if len(found) == 0 {
		return nil, ErrAssetGapNotFound
	}
	gap := found[0]
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := upsertDetectedGap(ctx, tx, gap); err != nil {
		return nil, err
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `
SELECT id
FROM asset_collection_gaps
WHERE plane=$1 AND owner_scope_id=$2
  AND COALESCE(asset_ref_id,0)=$3
  AND gap_code=$4 AND subject_key=$5`,
		AssetPlaneExternal, gap.OwnerScopeID, assetRefID,
		AssetGapProductVersionMissing, productKey).Scan(&id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// RecordAttemptOutcome advances the real collection counter and records the
// immediate job state in one statement. Blocked validation paths use
// RecordBlockedOutcome instead and therefore never inflate attempt_count.
func (s *CollectionGapStore) RecordAttemptOutcome(
	ctx context.Context,
	id int64,
	outcome, detail string,
	attemptStartedAt time.Time,
) (*AssetCollectionGap, error) {
	if id <= 0 || strings.TrimSpace(outcome) == "" || attemptStartedAt.IsZero() {
		return nil, ErrAssetGapInvalid
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE asset_collection_gaps
SET attempt_count=attempt_count+1,
    last_attempt_at=now(),
    last_attempt_outcome=CASE WHEN updated_at <= $4
        THEN $2 ELSE last_attempt_outcome END,
    last_attempt_detail=CASE WHEN updated_at <= $4
        THEN $3 ELSE last_attempt_detail END,
    updated_at=now()
WHERE id=$1 AND status <> 'closed'`,
		id, strings.TrimSpace(outcome), SanitizeAssetText(detail, 1000),
		attemptStartedAt)
	if err != nil {
		return nil, err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return nil, ErrAssetGapNotFound
	}
	return s.Get(ctx, id)
}

// RecordBlockedOutcome explains why no collection was started without
// pretending it was an executed attempt.
func (s *CollectionGapStore) RecordBlockedOutcome(
	ctx context.Context,
	id int64,
	outcome, detail string,
) (*AssetCollectionGap, error) {
	if id <= 0 || strings.TrimSpace(outcome) == "" {
		return nil, ErrAssetGapInvalid
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE asset_collection_gaps
SET last_attempt_outcome=$2,
    last_attempt_detail=$3,
    updated_at=now()
WHERE id=$1 AND status <> 'closed'`,
		id, strings.TrimSpace(outcome), SanitizeAssetText(detail, 1000))
	if err != nil {
		return nil, err
	}
	if affected, _ := result.RowsAffected(); affected == 0 {
		return nil, ErrAssetGapNotFound
	}
	return s.Get(ctx, id)
}

// RecordProductVersionCollectionFailure marks the still-open product gaps for
// one asset after its read-only HTTP collection failed.
func (s *CollectionGapStore) RecordProductVersionCollectionFailure(
	ctx context.Context,
	assetID int64,
	detail string,
) error {
	if assetID <= 0 {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE asset_collection_gaps g
SET last_attempt_outcome='collection_failed',
    last_attempt_detail=$2,
    updated_at=now()
FROM asset_refs r
WHERE r.local_id=$1
  AND r.plane='external'
  AND g.asset_ref_id=r.id
  AND g.gap_code=$3
  AND g.status <> 'closed'`,
		assetID, SanitizeAssetText(detail, 1000), AssetGapProductVersionMissing)
	return err
}

type RiskVersionResolution struct {
	CVEID      string
	AssetRefID int64
	CompanyID  int64
	ProductKey string
	Outcome    string
	Detail     string
}

type RiskVersionGapResolution struct {
	AssetRefID int64
	ProductKey string
	Outcome    string
	Detail     string
}

type RiskVersionEvidenceSummary struct {
	Confirmed       int    `json:"confirmed"`
	NotApplicable   int    `json:"not_applicable"`
	StillUnverified int    `json:"still_unverified"`
	Conflicts       int    `json:"conflicts"`
	GapsClosed      int    `json:"gaps_closed"`
	LastAttemptAt   string `json:"last_attempt_at"`
}

// RecordRiskVersionResolutions stores the immutable CVE-level audit history
// and applies the aggregated product-gap result in one transaction.
func (s *RiskCalendarStore) RecordRiskVersionResolutions(
	ctx context.Context,
	events []RiskVersionResolution,
	gaps []RiskVersionGapResolution,
) error {
	if len(events) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck
	for _, event := range events {
		if err := validRiskVersionOutcome(event.Outcome); err != nil {
			return err
		}
		var detail any
		if strings.TrimSpace(event.Detail) != "" {
			if !json.Valid([]byte(event.Detail)) {
				return fmt.Errorf("invalid risk version resolution detail")
			}
			detail = event.Detail
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO risk_version_resolution_events
    (cve_id, asset_ref_id, company_id, product_key, outcome, detail)
VALUES ($1, $2, $3, $4, $5, $6::jsonb)`,
			strings.TrimSpace(event.CVEID), event.AssetRefID, event.CompanyID,
			strings.ToLower(strings.TrimSpace(event.ProductKey)),
			strings.TrimSpace(event.Outcome), detail); err != nil {
			return err
		}
	}
	for _, gap := range gaps {
		if err := validRiskVersionOutcome(gap.Outcome); err != nil {
			return err
		}
		detail := SanitizeAssetText(gap.Detail, 1000)
		closes := gap.Outcome == "confirmed" || gap.Outcome == "not_applicable"
		reason := ""
		switch gap.Outcome {
		case "confirmed":
			reason = "risk_version_confirmed"
		case "not_applicable":
			reason = "risk_version_not_applicable"
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE asset_collection_gaps
SET last_attempt_outcome=$3,
    last_attempt_detail=$4,
    status=CASE WHEN $5 THEN 'closed' ELSE status END,
    closed_at=CASE WHEN $5 THEN now() ELSE closed_at END,
    close_reason=CASE WHEN $5 THEN $6 ELSE close_reason END,
    snoozed_until=CASE WHEN $5 THEN NULL ELSE snoozed_until END,
    snooze_reason=CASE WHEN $5 THEN '' ELSE snooze_reason END,
    updated_at=now()
WHERE plane='external'
  AND asset_ref_id=$1
  AND gap_code=$2
  AND subject_key=$7
  AND status <> 'closed'`,
			gap.AssetRefID, AssetGapProductVersionMissing, gap.Outcome, detail,
			closes, reason, strings.ToLower(strings.TrimSpace(gap.ProductKey))); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func validRiskVersionOutcome(outcome string) error {
	switch strings.TrimSpace(outcome) {
	case "confirmed", "not_applicable", "still_unverified", "conflict":
		return nil
	default:
		return fmt.Errorf("invalid risk version outcome %q", outcome)
	}
}

func (s *RiskCalendarStore) RiskVersionEvidenceSummary(
	ctx context.Context,
	companyID int64,
) (RiskVersionEvidenceSummary, error) {
	var out RiskVersionEvidenceSummary
	if err := s.db.QueryRowContext(ctx, `
WITH latest AS (
    SELECT DISTINCT ON (cve_id, asset_ref_id, product_key)
           outcome, company_id, observed_at
    FROM risk_version_resolution_events
    WHERE ($1::bigint = 0 OR company_id = $1::bigint)
    ORDER BY cve_id, asset_ref_id, product_key, observed_at DESC, id DESC
)
SELECT count(*) FILTER (WHERE outcome='confirmed'),
       count(*) FILTER (WHERE outcome='not_applicable'),
       count(*) FILTER (WHERE outcome='still_unverified'),
       count(*) FILTER (WHERE outcome='conflict'),
       COALESCE(to_char(max(observed_at) AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '')
FROM latest`, companyID).Scan(
		&out.Confirmed, &out.NotApplicable, &out.StillUnverified,
		&out.Conflicts, &out.LastAttemptAt,
	); err != nil {
		return out, err
	}
	if err := s.db.QueryRowContext(ctx, `
SELECT count(*)
FROM asset_collection_gaps g
JOIN asset_owner_scopes s ON s.id=g.owner_scope_id
WHERE g.gap_code=$1
  AND g.close_reason IN ('risk_version_confirmed','risk_version_not_applicable')
  AND ($2::bigint=0 OR s.company_id=$2::bigint)`,
		AssetGapProductVersionMissing, companyID).Scan(&out.GapsClosed); err != nil {
		return out, err
	}
	return out, nil
}
