package db

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestRiskExposureSummarySeparatesConfirmedAndLeads(t *testing.T) {
	d, err := Open(scratchDSN(t, "risk_exposure"))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	defer d.Close()
	ctx := context.Background()
	store := d.RiskCalendar()
	suffix := time.Now().UnixNano()
	companyID, _, err := d.Companies().UpsertCompany(fmt.Sprintf("risk-exp-%d", suffix), "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Companies().DeleteCompany(companyID) //nolint:errcheck
	otherID, _, err := d.Companies().UpsertCompany(fmt.Sprintf("risk-exp-other-%d", suffix), "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Companies().DeleteCompany(otherID) //nolint:errcheck

	seed := func(domain string, owner int64) (int64, int64) {
		assetID := seedTreeAsset(t, d, "service", map[string]any{
			"company_id": owner, "domain": domain, "root_domain": domain,
			"service_type": "http", "url": "https://" + domain, "port": 443,
		})
		t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM assets WHERE id = $1`, assetID) })
		var refID int64
		if err := d.QueryRowContext(ctx, `
SELECT id FROM asset_refs WHERE plane = 'external' AND local_id = $1`, assetID).Scan(&refID); err != nil {
			t.Fatal(err)
		}
		return assetID, refID
	}
	assetA, refA := seed("risk-exp-a.example", companyID)
	assetB, refB := seed("risk-exp-b.example", companyID)
	_, refOther := seed("risk-exp-other.example", otherID)

	old := fmt.Sprintf("CVE-EXP-%d", suffix)
	if err := store.UpsertRiskCVE(ctx, RiskCVEWrite{
		CVEID: old, Title: "old kev", Severity: "high", CVSS: 8.0,
		DisclosedAt: "2014-05-07", KEVAddedAt: "2022-04-15", KEVDueAt: "2022-04-15", Source: "test",
	}); err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM risk_intel_cves WHERE cve_id = $1`, old) //nolint:errcheck
	if err := store.ReplaceRiskCVEIntel(ctx, old, "risk-matcher-v5",
		[]RiskIntelMatch{{AssetRefID: refA, AssetID: assetA, CompanyID: companyID, Reasons: []string{"cpe_version_range"}}},
		[]RiskIntelLead{{AssetRefID: refB, AssetID: assetB, CompanyID: companyID, ProductKey: "widget",
			Vendor: "acme", ProductName: "Acme Widget", Reason: "version_missing", VersionState: "unknown"}}); err != nil {
		t.Fatal(err)
	}
	// An unrelated company's lead must never leak into this company's scope.
	if err := store.ReplaceRiskCVELeads(ctx, old, "risk-matcher-v5", nil); err != nil {
		t.Fatal(err)
	}
	if err := store.ReplaceRiskCVELeads(ctx, old, "risk-matcher-v5", []RiskIntelLead{
		{AssetRefID: refB, AssetID: assetB, CompanyID: companyID, ProductKey: "widget", ProductName: "Acme Widget", Reason: "version_missing", VersionState: "unknown"},
		{AssetRefID: refOther, AssetID: 0, CompanyID: otherID, ProductKey: "widget", ProductName: "Acme Widget", Reason: "version_missing", VersionState: "unknown"},
	}); err == nil {
		t.Fatal("lead with missing asset id must be rejected")
	}
	if err := store.ReplaceRiskCVELeads(ctx, old, "risk-matcher-v5", []RiskIntelLead{
		{AssetRefID: refB, AssetID: assetB, CompanyID: companyID, ProductKey: "widget", ProductName: "Acme Widget", Reason: "version_missing", VersionState: "unknown"},
	}); err != nil {
		t.Fatal(err)
	}

	summary, err := store.RiskExposureSummary(ctx, companyID, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Confirmed.CVEs != 1 || summary.Confirmed.Assets != 1 || summary.Confirmed.Rows != 1 {
		t.Fatalf("confirmed = %+v", summary.Confirmed)
	}
	if summary.Leads.CVEs != 1 || summary.Leads.Assets != 1 || summary.Leads.Rows != 1 {
		t.Fatalf("leads = %+v", summary.Leads)
	}
	if len(summary.LeadGroups) != 1 || summary.LeadGroups[0].ProductKey != "widget" ||
		summary.LeadGroups[0].Assets != 1 || summary.LeadGroups[0].CVEs != 1 ||
		summary.LeadGroups[0].ConfirmedPresenceAssets != 0 || summary.LeadGroups[0].OldestFirstSeen == "" ||
		summary.LeadGroups[0].KEVCVEs != 1 || summary.LeadGroups[0].MaxCVSS != 8.0 ||
		summary.LeadGroups[0].OverdueKEVCVEs != 1 || summary.LeadGroups[0].NextKEVDueAt != "" {
		t.Fatalf("lead groups = %+v", summary.LeadGroups)
	}
	if summary.OverdueKEV.ConfirmedCVEs != 1 || summary.OverdueKEV.LeadCVEs != 0 {
		t.Fatalf("overdue kev = %+v", summary.OverdueKEV)
	}

	other, err := store.RiskExposureSummary(ctx, otherID, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if other.Confirmed.Rows != 0 || other.Leads.Rows != 0 || other.OverdueKEV.ConfirmedCVEs != 0 || other.OverdueKEV.LeadCVEs != 0 {
		t.Fatalf("other company scope leaked: %+v", other)
	}

	all, err := store.RiskExposureSummary(ctx, 0, 10, 0)
	if err != nil {
		t.Fatal(err)
	}
	if all.Confirmed.CVEs < 1 || all.Leads.CVEs < 1 {
		t.Fatalf("all-company scope lost rows: %+v", all)
	}

	if err := store.ReplaceRiskCVELeads(ctx, old, "risk-matcher-v5", []RiskIntelLead{
		{AssetRefID: refB, AssetID: assetB, CompanyID: companyID, ProductKey: "widget", ProductName: "Acme Widget", Reason: "version_missing", VersionState: "unknown"},
		{AssetRefID: refB, AssetID: assetB, CompanyID: companyID, ProductKey: "gadget", ProductName: "Acme Gadget", Reason: "version_missing", VersionState: "unknown"},
	}); err != nil {
		t.Fatal(err)
	}
	firstPage, err := store.RiskExposureSummary(ctx, companyID, 1, 0)
	if err != nil {
		t.Fatal(err)
	}
	if firstPage.LeadGroupTotal != 2 || len(firstPage.LeadGroups) != 1 ||
		!firstPage.LeadGroupHasMore || firstPage.LeadGroupLimit != 1 ||
		firstPage.LeadGroupOffset != 0 {
		t.Fatalf("first lead group page = %+v", firstPage)
	}
	secondPage, err := store.RiskExposureSummary(ctx, companyID, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if secondPage.LeadGroupTotal != 2 || len(secondPage.LeadGroups) != 1 ||
		secondPage.LeadGroupHasMore || secondPage.LeadGroupOffset != 1 ||
		secondPage.LeadGroups[0].ProductKey == firstPage.LeadGroups[0].ProductKey {
		t.Fatalf("second lead group page = %+v", secondPage)
	}
	clamped, err := store.RiskExposureSummary(ctx, companyID, 1, 99)
	if err != nil {
		t.Fatal(err)
	}
	if clamped.LeadGroupOffset != 1 || len(clamped.LeadGroups) != 1 || clamped.LeadGroupHasMore {
		t.Fatalf("clamped lead group page = %+v", clamped)
	}
}
