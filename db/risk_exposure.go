package db

import (
	"context"
)

// RiskAssetCoverageCounts are inventory facts about external asset evidence.
// They describe what the matcher can see, not how many risks exist.
type RiskAssetCoverageCounts struct {
	External         int `json:"external_assets"`
	WithTechnologies int `json:"with_technologies"`
	WithStructured   int `json:"with_structured"`
}

// RiskAssetCoverageCounts counts external assets with the same filters the
// matcher uses (quality = ok, external asset_ref).
func (s *RiskCalendarStore) RiskAssetCoverageCounts(ctx context.Context) (RiskAssetCoverageCounts, error) {
	var out RiskAssetCoverageCounts
	err := s.db.QueryRowContext(ctx, `
SELECT count(*),
       count(*) FILTER (WHERE COALESCE(array_length(a.technologies, 1), 0) > 0),
       count(*) FILTER (WHERE COALESCE(a.service_product, '') <> ''
                          OR COALESCE(array_length(a.service_cpe, 1), 0) > 0)
FROM assets a
JOIN asset_refs r ON r.plane = 'external' AND r.local_id = a.id
WHERE a.quality = 'ok'`).Scan(&out.External, &out.WithTechnologies, &out.WithStructured)
	return out, err
}

type RiskExposureCounts struct {
	CVEs   int `json:"cves"`
	Assets int `json:"assets"`
	Rows   int `json:"rows"`
}

type RiskLeadGroup struct {
	ProductKey              string  `json:"product_key"`
	ProductName             string  `json:"product_name"`
	Assets                  int     `json:"assets"`
	CVEs                    int     `json:"cves"`
	Leads                   int     `json:"leads"`
	ConfirmedPresenceAssets int     `json:"confirmed_presence_assets"`
	OldestFirstSeen         string  `json:"oldest_first_seen"`
	KEVCVEs                 int     `json:"kev_cves"`
	MaxCVSS                 float64 `json:"max_cvss"`
	OverdueKEVCVEs          int     `json:"overdue_kev_cves"`
	NextKEVDueAt            string  `json:"next_kev_due_at"`
}

type RiskOverdueKEV struct {
	ConfirmedCVEs int `json:"confirmed_cves"`
	LeadCVEs      int `json:"lead_cves"`
}

// RiskExposureSummary is the first-screen result set: confirmed affected,
// version-to-verify leads, overdue KEV inside our scope, and processed work.
// Confirmed matches and leads are counted separately and never summed.
type RiskExposureSummary struct {
	Confirmed            RiskExposureCounts         `json:"confirmed"`
	Leads                RiskExposureCounts         `json:"leads"`
	LeadGroups           []RiskLeadGroup            `json:"lead_groups"`
	LeadGroupTotal       int                        `json:"lead_group_total"`
	LeadGroupOffset      int                        `json:"lead_group_offset"`
	LeadGroupLimit       int                        `json:"lead_group_limit"`
	LeadGroupHasMore     bool                       `json:"lead_group_has_more"`
	OverdueKEV           RiskOverdueKEV             `json:"overdue_kev"`
	ProcessedMatches     int                        `json:"processed_matches"`
	LinkedFindingMatches int                        `json:"linked_finding_matches"`
	VersionEvidence      RiskVersionEvidenceSummary `json:"version_evidence"`
}

// RiskLead is one "product present, version unrecorded" row: an asset that
// carries a product tag matching a CVE rule, but without parseable version
// evidence. It is a question to answer, not a vulnerability conclusion.
type RiskLead struct {
	ID                        int64   `json:"id"`
	CVEID                     string  `json:"cve_id"`
	Title                     string  `json:"title"`
	Severity                  string  `json:"severity"`
	CVSS                      float64 `json:"cvss"`
	KEV                       bool    `json:"kev"`
	KEVDueAt                  string  `json:"kev_due_at"`
	AssetRefID                int64   `json:"asset_ref_id"`
	AssetName                 string  `json:"asset_name"`
	AssetURL                  string  `json:"asset_url"`
	CompanyID                 int64   `json:"company_id"`
	CompanyName               string  `json:"company_name"`
	ProductKey                string  `json:"product_key"`
	ProductName               string  `json:"product_name"`
	Vendor                    string  `json:"vendor"`
	Reason                    string  `json:"reason"`
	VersionState              string  `json:"version_state"`
	PresenceState             string  `json:"presence_state"`
	FirstSeen                 string  `json:"first_seen"`
	LastSeen                  string  `json:"last_seen"`
	DisclosedAt               string  `json:"disclosed_at"`
	VersionGapID              int64   `json:"version_gap_id,omitempty"`
	VersionGapStatus          string  `json:"version_gap_status,omitempty"`
	VersionAttemptCount       int     `json:"version_attempt_count"`
	VersionLastAttemptAt      string  `json:"version_last_attempt_at,omitempty"`
	VersionLastAttemptOutcome string  `json:"version_last_attempt_outcome,omitempty"`
	VersionLastAttemptDetail  string  `json:"version_last_attempt_detail,omitempty"`
	VersionCloseReason        string  `json:"version_close_reason,omitempty"`
}

type RiskLeadFilter struct {
	CompanyID  int64
	ProductKey string
	Status     string
	Limit      int
	Offset     int
}

type RiskLeadPage struct {
	Leads   []RiskLead `json:"leads"`
	Total   int        `json:"total"`
	Limit   int        `json:"limit"`
	Offset  int        `json:"offset"`
	HasMore bool       `json:"has_more"`
}

// ListRiskLeads pages through the active version-to-verify leads. Status
// filters on presence_state ("unverified" or "confirmed"); an empty status
// returns both.
func (s *RiskCalendarStore) ListRiskLeads(ctx context.Context, filter RiskLeadFilter) (*RiskLeadPage, error) {
	if filter.Limit <= 0 {
		filter.Limit = 50
	}
	if filter.Limit > 200 {
		filter.Limit = 200
	}
	if filter.Offset < 0 {
		filter.Offset = 0
	}
	const where = `
WHERE l.active
  AND ($1 = 0 OR l.company_id = $1)
  AND ($2 = '' OR l.product_key = $2)
  AND ($3 = '' OR l.presence_state = $3)`
	out := &RiskLeadPage{Leads: []RiskLead{}, Limit: filter.Limit, Offset: filter.Offset}
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM risk_intel_leads l`+where,
		filter.CompanyID, filter.ProductKey, filter.Status).Scan(&out.Total); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT l.id, l.cve_id, COALESCE(c.title, ''), COALESCE(c.severity, ''), COALESCE(c.cvss, 0),
       c.kev_added_at IS NOT NULL, COALESCE(c.kev_due_at::text, ''),
       l.asset_ref_id,
       COALESCE(NULLIF(r.display_name, ''), NULLIF(a.domain, ''), NULLIF(a.ip, ''),
                NULLIF(a.app_name, ''), NULLIF(a.service_name, ''), r.ref_key),
       COALESCE(a.url, ''),
       l.company_id, COALESCE(comp.name, ''),
       l.product_key, l.product_name, l.vendor, l.reason, l.version_state, l.presence_state,
       COALESCE(to_char(l.first_seen AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
       COALESCE(to_char(l.last_seen AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
       COALESCE(c.disclosed_at::text, ''),
       COALESCE(vg.id,0), COALESCE(vg.status,''), COALESCE(vg.attempt_count,0),
       COALESCE(to_char(vg.last_attempt_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
       COALESCE(vg.last_attempt_outcome,''), COALESCE(vg.last_attempt_detail,''),
       COALESCE(vg.close_reason,'')
FROM risk_intel_leads l
JOIN risk_intel_cves c ON c.cve_id = l.cve_id
JOIN asset_refs r ON r.id = l.asset_ref_id
LEFT JOIN assets a ON a.id = r.local_id
LEFT JOIN companies comp ON comp.id = l.company_id
LEFT JOIN LATERAL (
    SELECT g.id, g.status, g.attempt_count, g.last_attempt_at,
           g.last_attempt_outcome, g.last_attempt_detail, g.close_reason
    FROM asset_collection_gaps g
    WHERE g.plane='external'
      AND g.asset_ref_id=l.asset_ref_id
      AND g.gap_code='product_version_missing'
      AND g.subject_key=l.product_key
    LIMIT 1
) vg ON true`+where+`
ORDER BY l.first_seen ASC, l.id ASC
LIMIT $4 OFFSET $5`, filter.CompanyID, filter.ProductKey, filter.Status, filter.Limit, filter.Offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var lead RiskLead
		if err := rows.Scan(
			&lead.ID, &lead.CVEID, &lead.Title, &lead.Severity, &lead.CVSS,
			&lead.KEV, &lead.KEVDueAt,
			&lead.AssetRefID, &lead.AssetName, &lead.AssetURL,
			&lead.CompanyID, &lead.CompanyName,
			&lead.ProductKey, &lead.ProductName, &lead.Vendor, &lead.Reason,
			&lead.VersionState, &lead.PresenceState, &lead.FirstSeen, &lead.LastSeen,
			&lead.DisclosedAt,
			&lead.VersionGapID, &lead.VersionGapStatus, &lead.VersionAttemptCount,
			&lead.VersionLastAttemptAt, &lead.VersionLastAttemptOutcome,
			&lead.VersionLastAttemptDetail, &lead.VersionCloseReason,
		); err != nil {
			return nil, err
		}
		lead.AssetURL = riskCalendarDisplayURL(lead.AssetURL)
		out.Leads = append(out.Leads, lead)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out.HasMore = filter.Offset+len(out.Leads) < out.Total
	return out, nil
}

const riskMatchScoped = `EXISTS (
    SELECT 1
    FROM risk_intel_matches m
    JOIN asset_refs r ON r.id = m.asset_ref_id
    JOIN asset_owner_scopes sc ON sc.id = r.owner_scope_id
    WHERE m.cve_id = c.cve_id AND m.active
      AND ($1 = 0 OR (sc.kind = 'company' AND sc.company_id = $1))
)`

const riskLeadScoped = `EXISTS (
    SELECT 1 FROM risk_intel_leads l
    WHERE l.cve_id = c.cve_id AND l.active
      AND ($1 = 0 OR l.company_id = $1)
)`

func (s *RiskCalendarStore) RiskExposureSummary(
	ctx context.Context,
	companyID int64,
	leadGroupLimit, leadGroupOffset int,
) (*RiskExposureSummary, error) {
	if leadGroupLimit <= 0 {
		leadGroupLimit = 10
	}
	if leadGroupLimit > 100 {
		leadGroupLimit = 100
	}
	if leadGroupOffset < 0 {
		leadGroupOffset = 0
	}
	out := &RiskExposureSummary{
		LeadGroups:      []RiskLeadGroup{},
		LeadGroupLimit:  leadGroupLimit,
		LeadGroupOffset: leadGroupOffset,
	}

	if err := s.db.QueryRowContext(ctx, `
SELECT count(DISTINCT m.cve_id), count(DISTINCT m.asset_ref_id), count(*)
FROM risk_intel_matches m
JOIN asset_refs r ON r.id = m.asset_ref_id
JOIN asset_owner_scopes sc ON sc.id = r.owner_scope_id
WHERE m.active AND ($1 = 0 OR (sc.kind = 'company' AND sc.company_id = $1))`, companyID).
		Scan(&out.Confirmed.CVEs, &out.Confirmed.Assets, &out.Confirmed.Rows); err != nil {
		return nil, err
	}

	if err := s.db.QueryRowContext(ctx, `
SELECT count(DISTINCT l.cve_id), count(DISTINCT l.asset_ref_id), count(*)
FROM risk_intel_leads l
WHERE l.active AND ($1 = 0 OR l.company_id = $1)`, companyID).
		Scan(&out.Leads.CVEs, &out.Leads.Assets, &out.Leads.Rows); err != nil {
		return nil, err
	}

	if err := s.db.QueryRowContext(ctx, `
SELECT count(DISTINCT l.product_key)
FROM risk_intel_leads l
WHERE l.active AND ($1 = 0 OR l.company_id = $1)`, companyID).Scan(&out.LeadGroupTotal); err != nil {
		return nil, err
	}
	if out.LeadGroupTotal > 0 && out.LeadGroupOffset >= out.LeadGroupTotal {
		out.LeadGroupOffset = ((out.LeadGroupTotal - 1) / leadGroupLimit) * leadGroupLimit
	}

	groupRows, err := s.db.QueryContext(ctx, `
SELECT l.product_key,
       COALESCE(MAX(NULLIF(l.product_name, '')), l.product_key),
       count(DISTINCT l.asset_ref_id),
       count(DISTINCT l.cve_id),
       count(*),
       count(DISTINCT l.asset_ref_id) FILTER (WHERE l.presence_state = 'confirmed'),
       COALESCE(to_char(min(l.first_seen) AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
       count(DISTINCT l.cve_id) FILTER (WHERE c.kev_added_at IS NOT NULL),
       COALESCE(MAX(c.cvss), 0),
       count(DISTINCT l.cve_id) FILTER (WHERE c.kev_due_at IS NOT NULL AND c.kev_due_at < CURRENT_DATE),
       COALESCE(to_char(min(c.kev_due_at) FILTER (WHERE c.kev_due_at >= CURRENT_DATE), 'YYYY-MM-DD'), '')
FROM risk_intel_leads l
JOIN risk_intel_cves c ON c.cve_id = l.cve_id
WHERE l.active AND ($1 = 0 OR l.company_id = $1)
GROUP BY l.product_key
ORDER BY count(DISTINCT l.asset_ref_id) DESC, count(DISTINCT l.cve_id) DESC, l.product_key
LIMIT $2 OFFSET $3`, companyID, leadGroupLimit, out.LeadGroupOffset)
	if err != nil {
		return nil, err
	}
	for groupRows.Next() {
		var item RiskLeadGroup
		if err := groupRows.Scan(&item.ProductKey, &item.ProductName, &item.Assets, &item.CVEs,
			&item.Leads, &item.ConfirmedPresenceAssets, &item.OldestFirstSeen,
			&item.KEVCVEs, &item.MaxCVSS, &item.OverdueKEVCVEs, &item.NextKEVDueAt); err != nil {
			groupRows.Close()
			return nil, err
		}
		out.LeadGroups = append(out.LeadGroups, item)
	}
	groupRows.Close()
	if err := groupRows.Err(); err != nil {
		return nil, err
	}
	out.LeadGroupHasMore = out.LeadGroupOffset+len(out.LeadGroups) < out.LeadGroupTotal

	// Overdue KEV only counts CVEs that touch our current scope. Old CVEs stay
	// in scope: kev_due_at in the past means overdue, never expired.
	if err := s.db.QueryRowContext(ctx, `
SELECT
  count(DISTINCT c.cve_id) FILTER (WHERE `+riskMatchScoped+`),
  count(DISTINCT c.cve_id) FILTER (WHERE NOT `+riskMatchScoped+` AND `+riskLeadScoped+`)
FROM risk_intel_cves c
WHERE c.kev_due_at IS NOT NULL AND c.kev_due_at < CURRENT_DATE
  AND (`+riskMatchScoped+` OR `+riskLeadScoped+`)`, companyID).
		Scan(&out.OverdueKEV.ConfirmedCVEs, &out.OverdueKEV.LeadCVEs); err != nil {
		return nil, err
	}

	if err := s.db.QueryRowContext(ctx, `
SELECT count(DISTINCT m.id) FILTER (WHERE m.triage_state IN ('closed', 'ignored')),
       count(DISTINCT m.id) FILTER (WHERE EXISTS (
           SELECT 1 FROM risk_intel_finding_links l WHERE l.match_id = m.id))
FROM risk_intel_matches m
JOIN asset_refs r ON r.id = m.asset_ref_id
JOIN asset_owner_scopes sc ON sc.id = r.owner_scope_id
WHERE m.active AND ($1 = 0 OR (sc.kind = 'company' AND sc.company_id = $1))`, companyID).
		Scan(&out.ProcessedMatches, &out.LinkedFindingMatches); err != nil {
		return nil, err
	}
	versionEvidence, err := s.RiskVersionEvidenceSummary(ctx, companyID)
	if err != nil {
		return nil, err
	}
	out.VersionEvidence = versionEvidence
	return out, nil
}
