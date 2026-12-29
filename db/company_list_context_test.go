package db

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestListCompaniesBatchesScopesAndAutoLogos(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = d.Close() })
	cs := d.Companies()

	withDomain := fmt.Sprintf("Batch Scope %d", time.Now().UnixNano())
	id, _, err := cs.UpsertCompany(withDomain, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupCompany(d, id) })
	added, _, invalid, validationErrors := cs.AddScopeInputs(
		id,
		[]ScopeInput{{Kind: "domain", Value: "batch-scope.example"}},
		"test",
		true,
	)
	if added != 1 || invalid != 0 || len(validationErrors) != 0 {
		t.Fatalf("AddScopeInputs = added %d invalid %d errors %v", added, invalid, validationErrors)
	}

	plainName := fmt.Sprintf("Batch Plain %d", time.Now().UnixNano())
	plainID, _, err := cs.UpsertCompany(plainName, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupCompany(d, plainID) })

	companies, err := cs.ListCompaniesCtx(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byID := make(map[int64]*CompanyWithScope, len(companies))
	for _, company := range companies {
		byID[company.ID] = company
	}
	scoped := byID[id]
	if scoped == nil || len(scoped.Scope) != 1 || scoped.Scope[0].Domain != "batch-scope.example" {
		t.Fatalf("scoped company = %+v", scoped)
	}
	if scoped.LogoSource != "auto" || scoped.AutoLogoURL != "https://batch-scope.example/favicon.ico" {
		t.Fatalf("auto logo = source %q url %q", scoped.LogoSource, scoped.AutoLogoURL)
	}
	plain := byID[plainID]
	if plain == nil || len(plain.Scope) != 0 || plain.LogoSource != "default" {
		t.Fatalf("plain company = %+v", plain)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := cs.ListCompaniesCtx(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled list error = %v, want context.Canceled", err)
	}
}

func TestListPageMonitorsHonorsCanceledContext(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := d.ListPageMonitorsCtx(ctx, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled list error = %v, want context.Canceled", err)
	}
}
