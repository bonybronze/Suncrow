package db

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestProxyCoverageBatchesCompaniesAndPreservesOverreach(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx := context.Background()

	type fixture struct {
		companyID int64
		runnerID  string
		nodeName  string
		scope     string
	}
	var fixtures []fixture
	for index, cidr := range []string{"10.80.0.0/16", "10.81.0.0/16"} {
		name := fmt.Sprintf("Coverage Batch %d %d", index, time.Now().UnixNano())
		companyID, _, err := d.Companies().UpsertCompany(name, "")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = d.Exec(`DELETE FROM runners WHERE company_id=$1`, companyID)
			_, _ = d.Exec(`DELETE FROM company_authorizations WHERE company_id=$1`, companyID)
			_, _ = d.Exec(`DELETE FROM companies WHERE id=$1`, companyID)
		})
		if _, err := d.Exec(`
INSERT INTO company_authorizations
    (company_id, authorized_by, authorization_ref, starts_at, ends_at)
VALUES ($1, 'test', $2, now() - interval '1 hour', now() + interval '1 hour')`,
			companyID, fmt.Sprintf("coverage-%d-%d", index, time.Now().UnixNano())); err != nil {
			t.Fatal(err)
		}
		added, _, invalid, validationErrors := d.Companies().AddScopeInputs(
			companyID,
			[]ScopeInput{{Kind: "cidr", Value: cidr}},
			"coverage test",
			true,
		)
		if added != 1 || invalid != 0 || len(validationErrors) != 0 {
			t.Fatalf("AddScopeInputs = added %d invalid %d errors %v", added, invalid, validationErrors)
		}
		runnerID := uuid.NewString()
		nodeName := fmt.Sprintf("coverage-node-%d", index)
		if _, err := d.Exec(`
INSERT INTO runners(id, name, company_id, status, desired_state, execution_mode, capabilities, capacity)
VALUES ($1, $2, $3, 'online', 'active', 'tunnel', '["proxy"]'::jsonb, 4)`,
			runnerID, nodeName, companyID); err != nil {
			t.Fatal(err)
		}
		reachable := "10.80.1.0/24"
		if index == 1 {
			reachable = "10.81.1.0/24"
		}
		if _, err := d.Exec(`
INSERT INTO runner_reachability(runner_id, kind, value, cidr, source, port, last_verified_at)
VALUES ($1, 'cidr', $2::text, $2::cidr, 'probe', 0, now())`, runnerID, reachable); err != nil {
			t.Fatal(err)
		}
		if index == 0 {
			if _, err := d.Exec(`
INSERT INTO runner_reachability(runner_id, kind, value, cidr, source, port, last_verified_at)
VALUES ($1, 'cidr', '198.51.100.0/24', '198.51.100.0/24', 'reported', 0, now())`, runnerID); err != nil {
				t.Fatal(err)
			}
		}
		fixtures = append(fixtures, fixture{companyID: companyID, runnerID: runnerID, nodeName: nodeName, scope: cidr})
	}

	coverage, err := d.ProxyNodes().Coverage(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range fixtures {
		var covered, overreach bool
		for _, item := range coverage.Items {
			if item.CompanyID != want.companyID {
				continue
			}
			if item.Scope == want.scope && item.Status == "covered" &&
				len(item.NodeIDs) == 1 && item.NodeIDs[0] == want.runnerID &&
				len(item.Nodes) == 1 && item.Nodes[0] == want.nodeName {
				covered = true
			}
			if want.companyID == fixtures[0].companyID && item.Scope == "198.51.100.0/24" &&
				item.Status == "overreach" && !item.Authorized {
				overreach = true
			}
		}
		if !covered {
			t.Fatalf("covered item missing for company %d: %+v", want.companyID, coverage.Items)
		}
		if want.companyID == fixtures[0].companyID && !overreach {
			t.Fatalf("overreach item missing: %+v", coverage.Items)
		}
	}

	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d.ProxyNodes().Coverage(canceled, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled coverage error = %v, want context.Canceled", err)
	}
}

func TestProxyCoverageUsesLatestDomainProbe(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx := context.Background()

	name := fmt.Sprintf("Coverage Latest %d", time.Now().UnixNano())
	companyID, _, err := d.Companies().UpsertCompany(name, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM runners WHERE company_id=$1`, companyID)
		_, _ = d.Exec(`DELETE FROM company_authorizations WHERE company_id=$1`, companyID)
		_, _ = d.Exec(`DELETE FROM companies WHERE id=$1`, companyID)
	})
	if _, err := d.Exec(`
INSERT INTO company_authorizations
    (company_id, authorized_by, authorization_ref, starts_at, ends_at)
VALUES ($1, 'test', $2, now() - interval '1 hour', now() + interval '1 hour')`,
		companyID, fmt.Sprintf("coverage-latest-%d", time.Now().UnixNano())); err != nil {
		t.Fatal(err)
	}
	added, _, invalid, validationErrors := d.Companies().AddScopeInputs(
		companyID,
		[]ScopeInput{{Kind: "domain", Value: "example.test"}},
		"coverage test",
		true,
	)
	if added != 1 || invalid != 0 || len(validationErrors) != 0 {
		t.Fatalf("AddScopeInputs = added %d invalid %d errors %v", added, invalid, validationErrors)
	}
	runnerID := uuid.NewString()
	if _, err := d.Exec(`
INSERT INTO runners(id, name, company_id, status, desired_state, execution_mode, capabilities, capacity)
VALUES ($1, $2, $3, 'online', 'active', 'tunnel', '["proxy"]'::jsonb, 4)`,
		runnerID, fmt.Sprintf("coverage-latest-node-%d", time.Now().UnixNano()), companyID); err != nil {
		t.Fatal(err)
	}
	older := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Microsecond)
	newer := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	for _, probe := range []struct {
		port     int
		verified time.Time
	}{
		{port: 443, verified: older},
		{port: 8443, verified: newer},
	} {
		if _, err := d.Exec(`
INSERT INTO runner_reachability(runner_id, kind, value, source, port, last_verified_at)
VALUES ($1, 'domain', 'app.example.test', 'probe', $2, $3)`,
			runnerID, probe.port, probe.verified); err != nil {
			t.Fatal(err)
		}
	}

	coverage, err := d.ProxyNodes().Coverage(ctx, companyID)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range coverage.Items {
		if item.Scope != "example.test" || item.Status != "covered" {
			continue
		}
		if item.ProbePort == nil || *item.ProbePort != 8443 {
			t.Fatalf("latest probe port = %v, want 8443", item.ProbePort)
		}
		if item.LastVerifiedAt == nil || !item.LastVerifiedAt.Equal(newer) {
			t.Fatalf("last verified = %v, want %v", item.LastVerifiedAt, newer)
		}
		return
	}
	t.Fatalf("covered domain item missing: %+v", coverage.Items)
}
