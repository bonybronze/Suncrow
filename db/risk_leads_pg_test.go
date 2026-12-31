package db

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestRiskIntelLeadLifecycleAndExposureAge(t *testing.T) {
	d, err := Open(scratchDSN(t, "risk_leads"))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	defer d.Close()
	ctx := context.Background()
	store := d.RiskCalendar()
	suffix := time.Now().UnixNano()
	companyID, _, err := d.Companies().UpsertCompany(fmt.Sprintf("risk-leads-%d", suffix), "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Companies().DeleteCompany(companyID) //nolint:errcheck
	assetID := seedTreeAsset(t, d, "service", map[string]any{
		"company_id": companyID, "domain": "risk-leads.example",
		"root_domain": "risk-leads.example", "service_type": "http",
		"url": "https://risk-leads.example", "port": 443,
	})
	defer d.Exec(`DELETE FROM assets WHERE id = $1`, assetID) //nolint:errcheck
	var refID int64
	if err := d.QueryRowContext(ctx, `
SELECT id FROM asset_refs WHERE plane = 'external' AND local_id = $1`, assetID).Scan(&refID); err != nil {
		t.Fatal(err)
	}
	cveID := fmt.Sprintf("CVE-LEAD-%d", suffix)
	if err := store.UpsertRiskCVE(ctx, RiskCVEWrite{
		CVEID: cveID, Title: "Lead lifecycle", Severity: "high", CVSS: 8.0,
		DisclosedAt: "2016-02-16", Source: "test",
	}); err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM risk_intel_cves WHERE cve_id = $1`, cveID) //nolint:errcheck

	lead := RiskIntelLead{
		AssetRefID: refID, AssetID: assetID, CompanyID: companyID,
		ProductKey: "widget", Vendor: "acme", ProductName: "Acme Widget",
		Reason: "version_missing", VersionState: "unknown",
		Evidence: `{"components":[{"product":"Acme Widget","version_state":"unknown"}]}`,
	}
	if err := store.ReplaceRiskCVELeads(ctx, cveID, "risk-matcher-v5", []RiskIntelLead{lead}); err != nil {
		t.Fatal(err)
	}
	// Leads must never leak into confirmed matches or the legacy arrays.
	var matchCount, arrayCount int
	if err := d.QueryRowContext(ctx, `
SELECT (SELECT count(*) FROM risk_intel_matches WHERE cve_id = $1),
       COALESCE((SELECT cardinality(matched_assets) FROM risk_intel_cves WHERE cve_id = $1), 0)`, cveID).
		Scan(&matchCount, &arrayCount); err != nil {
		t.Fatal(err)
	}
	if matchCount != 0 || arrayCount != 0 {
		t.Fatalf("lead leaked into confirmed results: matches=%d matched_assets=%d", matchCount, arrayCount)
	}
	oldFirstSeen := time.Now().UTC().Truncate(time.Microsecond).AddDate(0, 0, -10)
	if _, err := d.ExecContext(ctx, `UPDATE risk_intel_leads SET first_seen = $1 WHERE cve_id = $2`, oldFirstSeen, cveID); err != nil {
		t.Fatal(err)
	}
	// Recompute with the same fact preserves first_seen.
	if err := store.ReplaceRiskCVELeads(ctx, cveID, "risk-matcher-v5", []RiskIntelLead{lead}); err != nil {
		t.Fatal(err)
	}
	var firstSeen time.Time
	var active bool
	var presence string
	if err := d.QueryRowContext(ctx, `
SELECT first_seen, active, presence_state FROM risk_intel_leads
WHERE cve_id = $1 AND asset_ref_id = $2 AND product_key = 'widget'`, cveID, refID).
		Scan(&firstSeen, &active, &presence); err != nil {
		t.Fatal(err)
	}
	if !active || presence != "unverified" || firstSeen.Sub(oldFirstSeen).Abs() > time.Microsecond {
		t.Fatalf("recompute changed lead: active=%v presence=%s first_seen=%v want %v", active, presence, firstSeen, oldFirstSeen)
	}
	// Clearing marks it inactive; reappearing is a new exposure window.
	if err := store.ReplaceRiskCVELeads(ctx, cveID, "risk-matcher-v5", nil); err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceRiskCVELeads(ctx, cveID, "risk-matcher-v5", []RiskIntelLead{lead}); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRowContext(ctx, `
SELECT first_seen, active FROM risk_intel_leads
WHERE cve_id = $1 AND asset_ref_id = $2 AND product_key = 'widget'`, cveID, refID).
		Scan(&firstSeen, &active); err != nil {
		t.Fatal(err)
	}
	if !active || !firstSeen.After(oldFirstSeen) {
		t.Fatalf("reappeared lead kept old exposure window: first_seen=%v old=%v", firstSeen, oldFirstSeen)
	}

	// Historical confirmed_present evidence migrates: presence stays confirmed
	// and first_seen inherits the original match's first_matched_at.
	match := RiskIntelMatch{AssetRefID: refID, AssetID: assetID, CompanyID: companyID,
		Reasons: []string{"product_name_fingerprint"}}
	if err := store.ReplaceRiskCVEMatches(ctx, cveID, "risk-matcher-v3", []RiskIntelMatch{match}); err != nil {
		t.Fatal(err)
	}
	legacyMatchedAt := time.Now().UTC().Truncate(time.Microsecond).AddDate(0, -6, 0)
	if _, err := d.ExecContext(ctx, `
UPDATE risk_intel_matches SET active = FALSE, cleared_at = now(), evidence_level = 'confirmed_present',
       first_matched_at = $3
WHERE cve_id = $1 AND asset_ref_id = $2`, cveID, refID, legacyMatchedAt); err != nil {
		t.Fatal(err)
	}
	// The migration path inserts leads into an empty table; simulate that by
	// removing the lead created by the earlier lifecycle steps.
	if _, err := d.ExecContext(ctx, `DELETE FROM risk_intel_leads WHERE cve_id = $1`, cveID); err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceRiskCVELeads(ctx, cveID, "risk-matcher-v5", []RiskIntelLead{lead}); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRowContext(ctx, `
SELECT first_seen, presence_state FROM risk_intel_leads
WHERE cve_id = $1 AND asset_ref_id = $2 AND product_key = 'widget'`, cveID, refID).
		Scan(&firstSeen, &presence); err != nil {
		t.Fatal(err)
	}
	if presence != "confirmed" || firstSeen.Sub(legacyMatchedAt).Abs() > time.Microsecond {
		t.Fatalf("historical confirmed_present not migrated: presence=%s first_seen=%v want %v", presence, firstSeen, legacyMatchedAt)
	}

	// cleared -> active confirmation is a new exposure window for matches too.
	if err := store.ReplaceRiskCVEMatches(ctx, cveID, "risk-matcher-v5", []RiskIntelMatch{match}); err != nil {
		t.Fatal(err)
	}
	var firstMatched time.Time
	if err := d.QueryRowContext(ctx, `
SELECT first_matched_at FROM risk_intel_matches WHERE cve_id = $1 AND asset_ref_id = $2`, cveID, refID).
		Scan(&firstMatched); err != nil {
		t.Fatal(err)
	}
	if !firstMatched.After(legacyMatchedAt) {
		t.Fatalf("reactivated match kept stale first_matched_at=%v", firstMatched)
	}
}
