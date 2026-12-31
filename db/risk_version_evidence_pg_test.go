package db

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestProductVersionGapsArePerProductAndResolutionClosesThem(t *testing.T) {
	d, err := Open(scratchDSN(t, "risk_version_evidence"))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = d.Close() })

	companyID, scope := mergeTestCompany(t, d, "risk-version-evidence")
	stamp := time.Now().UnixNano()
	var assetID int64
	if err := d.QueryRow(`
INSERT INTO assets(type, domain, url, technologies, company_id, quality)
VALUES ('service', $1, $2, ARRAY['Craft CMS','jQuery']::text[], $3, 'ok')
RETURNING id`,
		fmt.Sprintf("risk-version-%d.test", stamp),
		fmt.Sprintf("https://risk-version-%d.test/", stamp),
		companyID).Scan(&assetID); err != nil {
		t.Fatalf("insert asset: %v", err)
	}
	var refID int64
	if err := d.QueryRow(`
SELECT id FROM asset_refs WHERE plane='external' AND local_id=$1`, assetID).Scan(&refID); err != nil {
		t.Fatalf("load asset ref: %v", err)
	}

	cves := []string{
		fmt.Sprintf("CVE-2099-%06d", stamp%1_000_000),
		fmt.Sprintf("CVE-2098-%06d", stamp%1_000_000+1),
	}
	for _, cveID := range cves {
		if _, err := d.Exec(`
INSERT INTO risk_intel_cves(cve_id, title, severity, cvss, kev_added_at, kev_due_at, source)
VALUES ($1, 'fixture', 'high', 9.8, CURRENT_DATE, CURRENT_DATE - 1, 'fixture')`, cveID); err != nil {
			t.Fatalf("insert cve: %v", err)
		}
	}
	if _, err := d.Exec(`
INSERT INTO risk_intel_leads
    (cve_id, asset_ref_id, company_id, product_key, vendor, product_name,
     reason, version_state, presence_state, matcher_version)
VALUES
    ($1, $3, $4, 'craft-cms', 'craftcms', 'Craft CMS', 'version_missing', 'unknown', 'confirmed', 'fixture'),
    ($2, $3, $4, 'jquery', 'jquery', 'jQuery', 'version_missing', 'unknown', 'unverified', 'fixture')`,
		cves[0], cves[1], refID, companyID); err != nil {
		t.Fatalf("insert leads: %v", err)
	}

	ctx := context.Background()
	if _, err := d.CollectionGaps().Refresh(ctx, companyID, AssetPlaneExternal); err != nil {
		t.Fatalf("refresh gaps: %v", err)
	}
	page, err := d.CollectionGaps().List(ctx, AssetCollectionGapFilter{
		OwnerScopeID: scope.ID, Plane: AssetPlaneExternal,
		GapCode: AssetGapProductVersionMissing, Status: AssetGapStatusOpen, Limit: 20,
	})
	if err != nil {
		t.Fatalf("list product gaps: %v", err)
	}
	if len(page.Items) != 2 {
		t.Fatalf("product gaps = %+v, want two products on one asset", page.Items)
	}
	byProduct := map[string]AssetCollectionGap{}
	for _, item := range page.Items {
		byProduct[item.SubjectKey] = item
		if item.AttemptCount != 0 || item.LastAttemptAt != nil {
			t.Fatalf("refresh inflated attempts: %+v", item)
		}
	}
	craft := byProduct["craft-cms"]
	if craft.Priority != 100 || craft.ReasonCategory != "not_collected" ||
		len(craft.MissingFields) != 1 || craft.MissingFields[0] != "product_version" {
		t.Fatalf("craft gap = %+v", craft)
	}
	ensured, err := d.CollectionGaps().EnsureProductVersionGap(ctx, refID, "craft-cms")
	if err != nil || ensured.ID != craft.ID {
		t.Fatalf("ensure craft gap = %+v / %v, want id %d", ensured, err, craft.ID)
	}
	var attemptCutoff time.Time
	if err := d.QueryRowContext(ctx, `SELECT clock_timestamp()`).Scan(&attemptCutoff); err != nil {
		t.Fatalf("attempt cutoff: %v", err)
	}
	attempted, err := d.CollectionGaps().RecordAttemptOutcome(
		ctx, craft.ID, "queued", "fixture probe", attemptCutoff)
	if err != nil || attempted.AttemptCount != 1 || attempted.LastAttemptOutcome != "queued" {
		t.Fatalf("record attempt = %+v / %v", attempted, err)
	}
	// A worker that finishes very quickly may record a terminal outcome before
	// the request goroutine writes "queued". The late write must keep the
	// newer outcome while still counting the real attempt.
	if err := d.RiskCalendar().RecordRiskVersionResolutions(ctx,
		[]RiskVersionResolution{{
			CVEID: cves[1], AssetRefID: refID, CompanyID: companyID,
			ProductKey: "jquery", Outcome: "still_unverified", Detail: `{}`,
		}},
		[]RiskVersionGapResolution{{
			AssetRefID: refID, ProductKey: "jquery", Outcome: "still_unverified",
			Detail: `{"cve_results":{"still_unverified":1}}`,
		}},
	); err != nil {
		t.Fatalf("record early worker outcome: %v", err)
	}
	late, err := d.CollectionGaps().RecordAttemptOutcome(
		ctx, byProduct["jquery"].ID, "queued", "late queued write", attemptCutoff)
	if err != nil || late.AttemptCount != 1 || late.LastAttemptOutcome != "still_unverified" {
		t.Fatalf("late queued overwrote worker outcome: %+v / %v", late, err)
	}

	if _, err := d.Exec(`
UPDATE risk_intel_leads SET active=FALSE, cleared_at=now()
WHERE cve_id=$1 AND asset_ref_id=$2 AND product_key='craft-cms'`, cves[0], refID); err != nil {
		t.Fatalf("clear confirmed lead: %v", err)
	}
	if err := d.RiskCalendar().RecordRiskVersionResolutions(ctx,
		[]RiskVersionResolution{{
			CVEID: cves[0], AssetRefID: refID, CompanyID: companyID,
			ProductKey: "craft-cms", Outcome: "confirmed", Detail: `{"version":"4.12.3"}`,
		}},
		[]RiskVersionGapResolution{{
			AssetRefID: refID, ProductKey: "craft-cms", Outcome: "confirmed",
			Detail: `{"cve_results":{"confirmed":1}}`,
		}},
	); err != nil {
		t.Fatalf("record resolution: %v", err)
	}
	closed, err := d.CollectionGaps().Get(ctx, craft.ID)
	if err != nil || closed.Status != AssetGapStatusClosed ||
		closed.CloseReason != "risk_version_confirmed" ||
		closed.LastAttemptOutcome != "confirmed" {
		t.Fatalf("closed craft gap = %+v / %v", closed, err)
	}
	if _, err := d.CollectionGaps().Refresh(ctx, companyID, AssetPlaneExternal); err != nil {
		t.Fatalf("refresh after resolution: %v", err)
	}
	closed, err = d.CollectionGaps().Get(ctx, craft.ID)
	if err != nil || closed.Status != AssetGapStatusClosed {
		t.Fatalf("resolved gap reopened after refresh: %+v / %v", closed, err)
	}
	jquery, err := d.CollectionGaps().Get(ctx, byProduct["jquery"].ID)
	if err != nil || jquery.Status != AssetGapStatusOpen {
		t.Fatalf("unrelated product gap changed: %+v / %v", jquery, err)
	}

	summary, err := d.RiskCalendar().RiskVersionEvidenceSummary(ctx, companyID)
	if err != nil {
		t.Fatalf("version evidence summary: %v", err)
	}
	if summary.Confirmed != 1 || summary.GapsClosed != 1 || summary.LastAttemptAt == "" {
		t.Fatalf("version evidence summary = %+v", summary)
	}
}
