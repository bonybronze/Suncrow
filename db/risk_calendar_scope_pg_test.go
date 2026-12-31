package db

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// TestRiskCalendarV1SplitsExposureFromIndustryFeed is the regression guard for
// the P0-C口径 separation: the default calendar only shows CVEs in the current
// scope (confirmed matches and leads), while the global feed is a separate,
// windowed view that never leaks into our counters.
func TestRiskCalendarV1SplitsExposureFromIndustryFeed(t *testing.T) {
	d, err := Open(scratchDSN(t, "risk_calendar_scope"))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	defer d.Close()
	ctx := context.Background()
	store := d.RiskCalendar()
	suffix := time.Now().UnixNano()
	companyID, _, err := d.Companies().UpsertCompany(fmt.Sprintf("risk-scope-%d", suffix), "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Companies().DeleteCompany(companyID) //nolint:errcheck
	assetID := seedTreeAsset(t, d, "service", map[string]any{
		"company_id": companyID, "domain": "risk-scope.example",
		"root_domain": "risk-scope.example", "service_type": "http",
	})
	defer d.Exec(`DELETE FROM assets WHERE id = $1`, assetID) //nolint:errcheck
	var refID int64
	if err := d.QueryRowContext(ctx, `
SELECT id FROM asset_refs WHERE plane = 'external' AND local_id = $1`, assetID).Scan(&refID); err != nil {
		t.Fatal(err)
	}

	today := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	month := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	prefix := fmt.Sprintf("CVE-SCOPE-%d-", suffix)
	defer d.Exec(`DELETE FROM risk_intel_cves WHERE cve_id LIKE $1`, prefix+"%") //nolint:errcheck
	seedCVE := func(label, disclosed, kevAdded, due string) string {
		cveID := prefix + label
		write := RiskCVEWrite{CVEID: cveID, Title: label, Severity: "high", CVSS: 8, Source: "test"}
		write.DisclosedAt = disclosed
		write.KEVAddedAt = kevAdded
		write.KEVDueAt = due
		if err := store.UpsertRiskCVE(ctx, write); err != nil {
			t.Fatal(err)
		}
		return cveID
	}

	matchedID := seedCVE("MATCHED", "2020-01-01", "2020-01-02", today.Format("2006-01-02"))
	leadID := seedCVE("LEAD", "2015-06-01", "2015-06-02", today.AddDate(0, 0, 2).Format("2006-01-02"))
	unrelatedID := seedCVE("GLOBAL", today.Format("2006-01-02"), today.Format("2006-01-02"),
		today.AddDate(0, 0, 5).Format("2006-01-02"))
	seedCVE("OLDER45", today.AddDate(0, 0, -45).Format("2006-01-02"), "", "")

	match := RiskIntelMatch{AssetRefID: refID, AssetID: assetID, CompanyID: companyID,
		Reasons: []string{"cpe_exact_version"}}
	if err := store.ReplaceRiskCVEMatches(ctx, matchedID, "risk-matcher-v5", []RiskIntelMatch{match}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `
UPDATE risk_intel_matches SET first_matched_at = $2 WHERE cve_id = $1`, matchedID, today.Add(12*time.Hour)); err != nil {
		t.Fatal(err)
	}
	lead := RiskIntelLead{AssetRefID: refID, AssetID: assetID, CompanyID: companyID,
		ProductKey: "widget", Vendor: "acme", ProductName: "Acme Widget",
		Reason: "version_missing", VersionState: "unknown"}
	if err := store.ReplaceRiskCVELeads(ctx, leadID, "risk-matcher-v5", []RiskIntelLead{lead}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `
UPDATE risk_intel_leads SET first_seen = $2 WHERE cve_id = $1`, leadID, today.Add(12*time.Hour)); err != nil {
		t.Fatal(err)
	}

	exposureOpts := RiskCalendarOptions{
		Today: today, Loc: time.UTC, Timezone: "UTC",
		DueSoonDays: 7, EventLimit: 40, FindingLimit: 20,
	}
	resp, err := store.CalendarV1(ctx, companyID, month, today, exposureOpts)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Industry || resp.IndustryDays != 0 {
		t.Fatalf("default calendar flagged as industry: %+v", resp)
	}
	if resp.Totals.Intel != 0 || resp.Totals.KEV != 1 ||
		resp.Totals.Confirmed != 1 || resp.Totals.Leads != 1 || resp.Totals.Affected != 1 {
		t.Fatalf("exposure totals = %+v, want intel 0, kev 1, confirmed 1, leads 1, affected 1", resp.Totals)
	}
	row := map[string]RiskCalendarDay{}
	for _, day := range resp.Days {
		row[day.Date] = day
	}
	dayRow := row[today.Format("2006-01-02")]
	if dayRow.Intel != 0 || dayRow.KEV != 1 || dayRow.Confirmed != 1 || dayRow.Leads != 1 {
		t.Fatalf("day row = %+v, global feed leaked into default calendar", dayRow)
	}
	if resp.EventTotal != 2 || len(resp.Events) != 2 {
		t.Fatalf("exposure events total/len = %d/%d: %+v", resp.EventTotal, len(resp.Events), resp.Events)
	}
	byID := map[string]RiskCalendarEvent{}
	for _, event := range resp.Events {
		if event.CVEID == unrelatedID {
			t.Fatalf("unmatched global CVE leaked into exposure events: %+v", event)
		}
		byID[event.CVEID] = event
	}
	confirmedEvent := byID[matchedID]
	if !confirmedEvent.Matched || confirmedEvent.Lead || confirmedEvent.AffectedAssets != 1 {
		t.Fatalf("confirmed event = %+v", confirmedEvent)
	}
	leadEvent := byID[leadID]
	if leadEvent.Matched || !leadEvent.Lead || leadEvent.LeadAssets != 1 || leadEvent.AffectedAssets != 0 {
		t.Fatalf("lead event = %+v", leadEvent)
	}
	if leadEvent.Priority != "lead_kev_due_soon" {
		t.Fatalf("lead priority = %q, want lead_kev_due_soon", leadEvent.Priority)
	}
	if resp.CISADueSoon.Count != 2 || resp.CISADueSoon.ConfirmedCount != 1 ||
		resp.CISADueSoon.LeadCount != 1 || resp.CISADueSoon.AffectedAssets != 2 {
		t.Fatalf("due soon = %+v", resp.CISADueSoon)
	}
	if resp.CISADuePassed.Count != 0 {
		t.Fatalf("due passed = %+v", resp.CISADuePassed)
	}
	if len(resp.Upcoming) != 2 {
		t.Fatalf("upcoming = %+v, want today and today+2", resp.Upcoming)
	}
	if resp.Distribution["high"] != 2 {
		t.Fatalf("exposure distribution = %+v, want high=2 (matched + lead in scope)", resp.Distribution)
	}

	// Industry feed: global, windowed, never our counters.
	industryOpts := exposureOpts
	industryOpts.Industry = true
	industryOpts.IndustryDays = 30
	industry, err := store.CalendarV1(ctx, companyID, month, today, industryOpts)
	if err != nil {
		t.Fatal(err)
	}
	if !industry.Industry || industry.IndustryDays != 30 || industry.IndustrySince == "" {
		t.Fatalf("industry echo = %+v", industry)
	}
	if industry.Totals.Intel != 1 || industry.Totals.KEV != 1 ||
		industry.Totals.Confirmed != 0 || industry.Totals.Leads != 0 || industry.Totals.Affected != 0 {
		t.Fatalf("industry totals = %+v, want only the recent global CVE", industry.Totals)
	}
	if industry.EventTotal != 1 || len(industry.Events) != 1 || industry.Events[0].CVEID != unrelatedID {
		t.Fatalf("industry events = %+v, want only the recent global CVE", industry.Events)
	}
	// Old industry CVEs are outside the 30-day window but still exist for "all history".
	oldMonth := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	allHistory := industryOpts
	allHistory.IndustryDays = 0
	historyResp, err := store.CalendarV1(ctx, companyID, oldMonth, oldMonth, allHistory)
	if err != nil {
		t.Fatal(err)
	}
	if historyResp.IndustrySince != "" {
		t.Fatalf("all-history window should have no lower bound: %+v", historyResp)
	}
	historyDay := map[string]RiskCalendarDay{}
	for _, day := range historyResp.Days {
		historyDay[day.Date] = day
	}
	if got := historyDay["2020-01-01"].Intel; got != 1 {
		t.Fatalf("all-history 2020-01-01 intel = %d, want 1 (old CVE stays searchable)", got)
	}

	// 45-day-old disclosure: hidden at 30 days, visible at 90 and 180.
	olderDate := today.AddDate(0, 0, -45)
	olderMonth := time.Date(olderDate.Year(), olderDate.Month(), 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		days int
		want int
	}{{30, 0}, {90, 1}, {180, 1}} {
		opts := exposureOpts
		opts.Industry = true
		opts.IndustryDays = tc.days
		resp, err := store.CalendarV1(ctx, companyID, olderMonth, olderDate, opts)
		if err != nil {
			t.Fatal(err)
		}
		got := 0
		for _, day := range resp.Days {
			if day.Date == olderDate.Format("2006-01-02") {
				got = day.Intel
			}
		}
		if got != tc.want {
			t.Fatalf("window %d: %s intel = %d, want %d", tc.days, olderDate.Format("2006-01-02"), got, tc.want)
		}
	}
}

func TestListRiskLeadsPagesAndFilters(t *testing.T) {
	d, err := Open(scratchDSN(t, "risk_leads_list"))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	defer d.Close()
	ctx := context.Background()
	store := d.RiskCalendar()
	suffix := time.Now().UnixNano()
	companyID, _, err := d.Companies().UpsertCompany(fmt.Sprintf("risk-leads-list-%d", suffix), "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Companies().DeleteCompany(companyID) //nolint:errcheck
	assetID := seedTreeAsset(t, d, "service", map[string]any{
		"company_id": companyID, "domain": "risk-leads-list.example",
		"root_domain": "risk-leads-list.example", "service_type": "http",
	})
	defer d.Exec(`DELETE FROM assets WHERE id = $1`, assetID) //nolint:errcheck
	var refID int64
	if err := d.QueryRowContext(ctx, `
SELECT id FROM asset_refs WHERE plane = 'external' AND local_id = $1`, assetID).Scan(&refID); err != nil {
		t.Fatal(err)
	}
	cveID := fmt.Sprintf("CVE-LEADLIST-%d", suffix)
	if err := store.UpsertRiskCVE(ctx, RiskCVEWrite{
		CVEID: cveID, Title: "Lead list", Severity: "critical", CVSS: 9.8,
		DisclosedAt: "2024-01-01", KEVAddedAt: "2024-01-05", Source: "test",
	}); err != nil {
		t.Fatal(err)
	}
	defer d.Exec(`DELETE FROM risk_intel_cves WHERE cve_id = $1`, cveID) //nolint:errcheck
	leads := []RiskIntelLead{
		{AssetRefID: refID, AssetID: assetID, CompanyID: companyID,
			ProductKey: "alpha", Vendor: "acme", ProductName: "Acme Alpha",
			Reason: "version_missing", VersionState: "unknown"},
		{AssetRefID: refID, AssetID: assetID, CompanyID: companyID,
			ProductKey: "beta", Vendor: "acme", ProductName: "Acme Beta",
			Reason: "version_conflict", VersionState: "conflict"},
	}
	if err := store.ReplaceRiskCVELeads(ctx, cveID, "risk-matcher-v5", leads); err != nil {
		t.Fatal(err)
	}
	if _, err := d.ExecContext(ctx, `
UPDATE risk_intel_leads SET presence_state = 'confirmed' WHERE cve_id = $1 AND product_key = 'beta'`, cveID); err != nil {
		t.Fatal(err)
	}

	page, err := store.ListRiskLeads(ctx, RiskLeadFilter{CompanyID: companyID, ProductKey: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Leads) != 1 || page.HasMore {
		t.Fatalf("product filter page = %+v", page)
	}
	lead := page.Leads[0]
	if lead.CVEID != cveID || lead.Title != "Lead list" || lead.Severity != "critical" || !lead.KEV ||
		lead.ProductName != "Acme Alpha" || lead.Reason != "version_missing" ||
		lead.AssetRefID != refID || lead.AssetName == "" || lead.FirstSeen == "" ||
		lead.CVSS < 9.79 || lead.CVSS > 9.81 || lead.DisclosedAt != "2024-01-01" {
		t.Fatalf("lead row = %+v", lead)
	}
	page, err = store.ListRiskLeads(ctx, RiskLeadFilter{CompanyID: companyID, Status: "confirmed"})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 1 || len(page.Leads) != 1 || page.Leads[0].ProductKey != "beta" ||
		page.Leads[0].Reason != "version_conflict" || page.Leads[0].VersionState != "conflict" {
		t.Fatalf("status filter page = %+v", page)
	}
	page, err = store.ListRiskLeads(ctx, RiskLeadFilter{CompanyID: companyID, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if page.Total != 2 || len(page.Leads) != 1 || !page.HasMore {
		t.Fatalf("first page = %+v", page)
	}
	next, err := store.ListRiskLeads(ctx, RiskLeadFilter{CompanyID: companyID, Limit: 1, Offset: 1})
	if err != nil {
		t.Fatal(err)
	}
	if next.Total != 2 || len(next.Leads) != 1 || next.HasMore || next.Leads[0].ID == page.Leads[0].ID {
		t.Fatalf("second page = %+v", next)
	}
}
