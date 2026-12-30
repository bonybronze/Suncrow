package db

import (
	"fmt"
	"testing"
	"time"
)

func TestClaimMaintenanceCandidatesRespectsCompanyApprovedScope(t *testing.T) {
	d, err := Open(scratchDSN(t, "maintenance_scope"))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = d.Close() })
	store := d.Scans()

	suffix := time.Now().UnixNano()
	domain := fmt.Sprintf("scope-%d.test", suffix)
	outside := fmt.Sprintf("outside-%d.test", suffix)
	unapprovedDomain := fmt.Sprintf("unapproved-%d.test", suffix)

	insertCompany := func(name string) int64 {
		t.Helper()
		var id int64
		if err := d.QueryRow(`INSERT INTO companies(name, nkey) VALUES ($1, $1) RETURNING id`, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	scopedCompany := insertCompany(fmt.Sprintf("scoped-%d", suffix))
	if _, err := d.Exec(`
INSERT INTO company_scope(company_id, kind, domain, raw, approved_by_operator)
VALUES ($1, 'domain', $2, $2, TRUE)`, scopedCompany, domain); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`
INSERT INTO company_scope(company_id, kind, net, raw, approved_by_operator)
VALUES ($1, 'cidr', '198.51.100.0/24', '198.51.100.0/24', TRUE),
       ($1, 'cidr', '2001:db8::/32', '2001:db8::/32', TRUE)`, scopedCompany); err != nil {
		t.Fatal(err)
	}
	unrestrictedCompany := insertCompany(fmt.Sprintf("unrestricted-%d", suffix))
	unapprovedOnlyCompany := insertCompany(fmt.Sprintf("unapproved-only-%d", suffix))
	if _, err := d.Exec(`
INSERT INTO company_scope(company_id, kind, domain, raw, approved_by_operator)
VALUES ($1, 'domain', $2, $2, FALSE)`, unapprovedOnlyCompany, unapprovedDomain); err != nil {
		t.Fatal(err)
	}

	insertAsset := func(companyID int64, rawURL, host, root string) int64 {
		t.Helper()
		var id int64
		if err := d.QueryRow(`
INSERT INTO assets(type, service_type, company_id, url, domain, root_domain, quality, last_seen)
VALUES ('service', 'http', $1, $2, $3, $4, 'ok', now())
RETURNING id`, companyID, rawURL, host, root).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}

	inScope := []int64{
		insertAsset(scopedCompany, "https://app."+domain+"/", "app."+domain, domain),
		insertAsset(scopedCompany, "https://api."+domain+":8443/path?x=1", "api."+domain, domain),
		insertAsset(scopedCompany, "https://198.51.100.7/", "198.51.100.7", ""),
		insertAsset(scopedCompany, "https://[2001:db8::1]:8443/", "2001:db8::1", ""),
		insertAsset(unrestrictedCompany, "https://anything."+outside+"/", "anything."+outside, outside),
		insertAsset(unapprovedOnlyCompany, "https://foo."+unapprovedDomain+"/", "foo."+unapprovedDomain, unapprovedDomain),
	}
	outOfScope := []int64{
		insertAsset(scopedCompany, "https://outside."+outside+"/", "outside."+outside, outside),
		insertAsset(scopedCompany, "https://203.0.113.7/", "203.0.113.7", ""),
		insertAsset(scopedCompany, "https://app."+domain+".evil.test/", "app."+domain+".evil.test", domain+".evil.test"),
	}

	assertClaimed := func(label string, claimedIDs []int64) {
		t.Helper()
		got := map[int64]bool{}
		for _, id := range claimedIDs {
			got[id] = true
		}
		for _, id := range inScope {
			if !got[id] {
				t.Fatalf("%s: approved asset %d was not claimed", label, id)
			}
		}
		for _, id := range outOfScope {
			if got[id] {
				t.Fatalf("%s: out-of-scope asset %d was claimed", label, id)
			}
		}
	}

	shots, err := store.ClaimScreenshotCandidates(1000, 6*time.Hour)
	if err != nil {
		t.Fatalf("claim screenshot candidates: %v", err)
	}
	shotIDs := make([]int64, 0, len(shots))
	for _, item := range shots {
		shotIDs = append(shotIDs, item.AssetID)
	}
	assertClaimed("screenshots", shotIDs)

	probes, err := store.ClaimProbeCandidates(1000, 6*time.Hour)
	if err != nil {
		t.Fatalf("claim probe candidates: %v", err)
	}
	probeIDs := make([]int64, 0, len(probes))
	for _, item := range probes {
		probeIDs = append(probeIDs, item.AssetID)
	}
	assertClaimed("probes", probeIDs)

	for _, id := range outOfScope {
		var screenshotAttempts, probeAttempts int
		if err := d.QueryRow(`SELECT screenshot_attempts, probe_attempts FROM assets WHERE id=$1`, id).
			Scan(&screenshotAttempts, &probeAttempts); err != nil {
			t.Fatal(err)
		}
		if screenshotAttempts != 0 || probeAttempts != 0 {
			t.Fatalf("out-of-scope asset %d attempts = screenshot %d, probe %d", id, screenshotAttempts, probeAttempts)
		}
	}
}
