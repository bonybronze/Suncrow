package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

type AssetVersionEvidence struct {
	ProductKey  string `json:"product_key"`
	ProductName string `json:"product_name"`
	Version     string `json:"version"`
	SourceKind  string `json:"source_kind"`
	SourceValue string `json:"source_value,omitempty"`
}

// SaveRiskVersionEvidence records the raw read-only signal and writes the
// normalized version into the same technologies/banner fields consumed by the
// existing component parser. It does not maintain a second matching model.
func (s *AssetStore) SaveRiskVersionEvidence(
	ctx context.Context,
	assetID int64,
	evidence []AssetVersionEvidence,
) error {
	if assetID <= 0 || len(evidence) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck

	var techJSON string
	var webServer string
	if err := tx.QueryRowContext(ctx, `
SELECT COALESCE(array_to_json(technologies)::text,'[]'), COALESCE(web_server,'')
FROM assets
WHERE id=$1
FOR UPDATE`, assetID).Scan(&techJSON, &webServer); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	var technologies []string
	if err := json.Unmarshal([]byte(techJSON), &technologies); err != nil {
		return fmt.Errorf("decode asset technologies: %w", err)
	}
	seen := make(map[string]bool, len(technologies))
	for _, item := range technologies {
		seen[strings.ToLower(strings.TrimSpace(item))] = true
	}
	serverBanner := ""
	for _, item := range evidence {
		productKey := strings.ToLower(strings.TrimSpace(item.ProductKey))
		productName := SanitizeAssetText(item.ProductName, 60)
		version := SanitizeAssetText(item.Version, 32)
		sourceKind := SanitizeAssetText(item.SourceKind, 64)
		sourceValue := SanitizeAssetText(item.SourceValue, 256)
		if productKey == "" || productName == "" || version == "" || sourceKind == "" {
			continue
		}
		if _, err := tx.ExecContext(ctx, `
INSERT INTO asset_version_evidence
    (asset_id, product_key, product_name, version, source_kind, source_value)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (asset_id, product_key, version, source_kind) DO UPDATE SET
    product_name=EXCLUDED.product_name,
    source_value=EXCLUDED.source_value,
    last_seen_at=now()`,
			assetID, productKey, productName, version, sourceKind, sourceValue); err != nil {
			return err
		}
		tag := productName + ":" + version
		key := strings.ToLower(tag)
		if !seen[key] && len(technologies) < 64 {
			seen[key] = true
			technologies = append(technologies, tag)
		}
		if sourceKind == "http_header_server" && serverBanner == "" {
			serverBanner = productName + "/" + version
		}
	}
	raw, err := json.Marshal(technologies)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE assets
SET technologies=ARRAY(SELECT jsonb_array_elements_text($2::jsonb)),
    web_server=CASE WHEN COALESCE(web_server,'')='' AND $3<>'' THEN $3 ELSE web_server END,
    updated_at=now()
WHERE id=$1`, assetID, string(raw), webServerIfEmpty(webServer, serverBanner)); err != nil {
		return err
	}
	return tx.Commit()
}

func webServerIfEmpty(current, detected string) string {
	if strings.TrimSpace(current) == "" {
		return detected
	}
	return ""
}

type RiskLeadTarget struct {
	AssetID    int64
	AssetRefID int64
	CompanyID  int64
	CVEID      string
	ProductKey string
	Reason     string
}

func (s *RiskCalendarStore) RiskIntelAssetsForAssets(
	ctx context.Context,
	assetIDs []int64,
) ([]RiskIntelAsset, error) {
	if len(assetIDs) == 0 {
		return []RiskIntelAsset{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT a.id, r.id, COALESCE(a.company_id, 0),
       COALESCE(a.service_product, ''), COALESCE(a.service_version, ''),
       COALESCE(array_to_json(a.service_cpe)::text, '[]'),
       COALESCE(array_to_json(a.technologies)::text, '[]'),
       COALESCE(a.app_name, ''), COALESCE(a.web_server, ''), COALESCE(a.service_name, '')
FROM assets a
JOIN asset_refs r ON r.plane='external' AND r.local_id=a.id
WHERE a.quality='ok'
  AND a.id=ANY($1::bigint[])
ORDER BY a.id`, assetIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RiskIntelAsset{}
	for rows.Next() {
		var item RiskIntelAsset
		var cpes, tech string
		if err := rows.Scan(&item.ID, &item.RefID, &item.CompanyID,
			&item.Product, &item.Version, &cpes, &tech,
			&item.AppName, &item.WebServer, &item.ServiceName); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(cpes), &item.CPEs)
		_ = json.Unmarshal([]byte(tech), &item.Tech)
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *RiskCalendarStore) RiskLeadTargetsForAssets(
	ctx context.Context,
	assetIDs []int64,
) ([]RiskLeadTarget, error) {
	if len(assetIDs) == 0 {
		return []RiskLeadTarget{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT r.local_id, l.asset_ref_id, l.company_id, l.cve_id, l.product_key, l.reason
FROM risk_intel_leads l
JOIN asset_refs r ON r.id=l.asset_ref_id
WHERE l.active
  AND r.plane='external'
  AND r.local_id=ANY($1::bigint[])
ORDER BY l.asset_ref_id, l.product_key, l.cve_id`, assetIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RiskLeadTarget{}
	for rows.Next() {
		var item RiskLeadTarget
		if err := rows.Scan(&item.AssetID, &item.AssetRefID, &item.CompanyID,
			&item.CVEID, &item.ProductKey, &item.Reason); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *RiskCalendarStore) RiskIntelRulesByIDs(
	ctx context.Context,
	cveIDs []string,
) ([]RiskCVEFingerprint, error) {
	if len(cveIDs) == 0 {
		return []RiskCVEFingerprint{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT cve_id, COALESCE(vendor,''), COALESCE(product,''),
       COALESCE(array_to_json(cpes)::text,'[]'), match_rules::text,
       match_rules IS NOT NULL, COALESCE(source,'')
FROM risk_intel_cves
WHERE cve_id=ANY($1::text[])
ORDER BY cve_id`, cveIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RiskCVEFingerprint{}
	for rows.Next() {
		var item RiskCVEFingerprint
		var cpes string
		var rules sql.NullString
		if err := rows.Scan(&item.CVEID, &item.Vendor, &item.Product, &cpes,
			&rules, &item.MatchRulesPresent, &item.Source); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(cpes), &item.CPEs)
		if rules.Valid && rules.String != "" {
			_ = json.Unmarshal([]byte(rules.String), &item.MatchRules)
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

type RiskIntelResolutionState struct {
	CVEID      string
	AssetRefID int64
	ProductKey string
	Confirmed  bool
	Lead       bool
	Conflict   bool
	Evidence   string
}

func (s *RiskCalendarStore) RiskIntelResolutionStates(
	ctx context.Context,
	cveIDs []string,
	assetRefIDs []int64,
) ([]RiskIntelResolutionState, error) {
	if len(cveIDs) == 0 || len(assetRefIDs) == 0 {
		return []RiskIntelResolutionState{}, nil
	}
	rows, err := s.db.QueryContext(ctx, `
SELECT m.cve_id,
       m.asset_ref_id,
       component->>'product_key',
       TRUE,
       FALSE,
       FALSE,
       COALESCE(m.match_evidence::text,'{}')
FROM risk_intel_matches m
CROSS JOIN LATERAL jsonb_array_elements(
    COALESCE(m.match_evidence->'components','[]'::jsonb)
) component
WHERE m.active
  AND m.cve_id=ANY($1::text[])
  AND m.asset_ref_id=ANY($2::bigint[])
  AND COALESCE(component->>'product_key','')<>''
UNION ALL
SELECT l.cve_id,
       l.asset_ref_id,
       l.product_key,
       FALSE,
       TRUE,
       l.version_state='conflict',
       COALESCE(l.evidence::text,'{}')
FROM risk_intel_leads l
WHERE l.active
  AND l.cve_id=ANY($1::text[])
  AND l.asset_ref_id=ANY($2::bigint[])`, cveIDs, assetRefIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RiskIntelResolutionState{}
	for rows.Next() {
		var item RiskIntelResolutionState
		if err := rows.Scan(&item.CVEID, &item.AssetRefID, &item.ProductKey,
			&item.Confirmed, &item.Lead, &item.Conflict, &item.Evidence); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CVEID != out[j].CVEID {
			return out[i].CVEID < out[j].CVEID
		}
		if out[i].AssetRefID != out[j].AssetRefID {
			return out[i].AssetRefID < out[j].AssetRefID
		}
		return out[i].ProductKey < out[j].ProductKey
	})
	return out, nil
}
