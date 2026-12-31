package server

import (
	"strings"
	"testing"

	"github.com/LCUstiEcho/suncrow/db"
)

func TestRiskTechnologyTagParsing(t *testing.T) {
	cases := []struct {
		raw     string
		ok      bool
		version string
	}{
		{"Discourse:2027.1.0", true, "2027.1.0"},
		{"Ghost:6.84", true, "6.84"},
		{"MkDocs:1.6.1", true, "1.6.1"},
		{"Craft CMS", true, ""},
		{"jQuery", true, ""},
		{"Marketo:165", false, ""},
		{"Bootstrap:<hash>", false, ""},
		{"Facebook Pixel:2.9.444/2.9.445", false, ""},
		{"profile-fill 2026-12-22 (intent #20613): web_server=none disclosed", false, ""},
		{"NO forced TLS on :80 - 303 redirect to plaintext http://example.com", false, ""},
		{"WorkOS via cname.workos-dns.com", false, ""},
		{"awselb/2.0 :80 301->https", false, ""},
		{":80 301->https", false, ""},
	}
	for _, tc := range cases {
		name, version, ok := riskParseTechnologyTag(tc.raw)
		if ok != tc.ok {
			t.Errorf("riskParseTechnologyTag(%q) ok=%v want %v (name=%q version=%q)", tc.raw, ok, tc.ok, name, version)
			continue
		}
		if ok && version != tc.version {
			t.Errorf("riskParseTechnologyTag(%q) version=%q want %q", tc.raw, version, tc.version)
		}
	}
}

func TestRiskIntelComponentsClassifyEvidence(t *testing.T) {
	asset := db.RiskIntelAsset{
		ID: 1, RefID: 11,
		CPEs:    []string{"cpe:2.3:a:acme:widget:2.4.5:*:*:*:*:*:*:*"},
		Tech:    []string{"Craft CMS", "jQuery:1.12.4", "profile-fill narrative", "Marketo:165"},
		AppName: "", WebServer: "nginx/1.18.0",
	}
	comps := riskIntelComponents(asset)
	byKey := map[string]riskIntelComponent{}
	for _, comp := range comps {
		byKey[comp.ProductKey] = comp
	}
	widget, ok := byKey["widget"]
	if !ok || widget.VersionState != riskVersionKnown || len(widget.Versions) != 1 || widget.Versions[0] != "2.4.5" ||
		widget.EvidenceKind != riskEvidenceStructured || widget.EvidenceField != "service_cpe" {
		t.Fatalf("structured widget = %#v", widget)
	}
	craft, ok := byKey["craft-cms"]
	if !ok || craft.VersionState != riskVersionUnknown || craft.EvidenceKind != riskEvidenceTechTag {
		t.Fatalf("craft cms = %#v", craft)
	}
	jquery, ok := byKey["jquery"]
	if !ok || jquery.VersionState != riskVersionKnown || jquery.Versions[0] != "1.12.4" {
		t.Fatalf("jquery = %#v", jquery)
	}
	nginx, ok := byKey["nginx"]
	if !ok || nginx.VersionState != riskVersionKnown || nginx.Versions[0] != "1.18.0" || nginx.EvidenceKind != riskEvidenceBanner {
		t.Fatalf("nginx = %#v", nginx)
	}
	for _, key := range []string{"marketo", "profile-fill-narrative", "bootstrap-hash"} {
		if _, exists := byKey[key]; exists {
			t.Fatalf("noise tag produced component %q: %#v", key, byKey)
		}
	}
}

func TestRiskIntelComponentsConflictAndStructuredPrecedence(t *testing.T) {
	conflict := riskIntelComponents(db.RiskIntelAsset{
		ID: 1, RefID: 11, Tech: []string{"jQuery:1.12.4", "jQuery:1.11.3"},
	})
	if len(conflict) != 1 || conflict[0].VersionState != riskVersionConflict || len(conflict[0].Versions) != 2 {
		t.Fatalf("conflict components = %#v", conflict)
	}
	preferred := riskIntelComponents(db.RiskIntelAsset{
		ID: 1, RefID: 11,
		CPEs: []string{"cpe:2.3:a:jquery:jquery:1.12.4:*:*:*:*:*:*:*"},
		Tech: []string{"jquery:1.11.3"},
	})
	if len(preferred) != 1 || preferred[0].VersionState != riskVersionKnown || preferred[0].Versions[0] != "1.12.4" {
		t.Fatalf("structured evidence must win: %#v", preferred)
	}
}

func riskTestRangeRules(cpe string, vulnerable bool, startIncl, endExcl string) db.RiskMatchRuleSet {
	return db.RiskMatchRuleSet{
		SchemaVersion: riskMatchRulesSchemaVersion,
		Configurations: []db.RiskMatchConfiguration{{
			Operator: "OR",
			Nodes: []db.RiskMatchNode{{
				Operator: "OR",
				Criteria: []db.RiskMatchCriterion{{
					Vulnerable: vulnerable, CPE: cpe,
					VersionStartIncl: startIncl, VersionEndExcl: endExcl,
				}},
			}},
		}},
	}
}

func TestRiskMatchRulesSplitConfirmedAndLeads(t *testing.T) {
	const widgetCPE = "cpe:2.3:a:acme:widget:*:*:*:*:*:*:*:*"
	bounded := riskTestRangeRules(widgetCPE, true, "1.0", "2.0")

	unknown := newRiskMatchIndex([]db.RiskIntelAsset{{ID: 1, RefID: 11, Product: "Acme Widget"}})
	matches, leads := unknown.matchIntel("", "", nil, bounded)
	if len(matches) != 0 {
		t.Fatalf("version-unknown asset must not be a confirmed match: %#v", matches)
	}
	if len(leads) != 1 || leads[0].ProductKey != "widget" || leads[0].Reason != riskUnknownVersionMissing ||
		leads[0].VersionState != riskVersionUnknown {
		t.Fatalf("version-unknown leads = %#v", leads)
	}
	if !strings.Contains(leads[0].Evidence, `"version_state":"unknown"`) || !strings.Contains(leads[0].Evidence, widgetCPE) {
		t.Fatalf("lead evidence = %s", leads[0].Evidence)
	}

	inRange := newRiskMatchIndex([]db.RiskIntelAsset{{ID: 2, RefID: 12, CPEs: []string{"cpe:2.3:a:acme:widget:1.5.0:*:*:*:*:*:*:*"}}})
	matches, leads = inRange.matchIntel("", "", nil, bounded)
	if len(matches) != 1 || len(leads) != 0 {
		t.Fatalf("in-range asset matches=%#v leads=%#v", matches, leads)
	}
	if !strings.Contains(matches[0].Evidence, `"version":"1.5.0"`) || !strings.Contains(matches[0].Evidence, `"rule_reason":"cpe_version_range"`) {
		t.Fatalf("match evidence = %s", matches[0].Evidence)
	}

	outOfRange := newRiskMatchIndex([]db.RiskIntelAsset{{ID: 3, RefID: 13, CPEs: []string{"cpe:2.3:a:acme:widget:2.0.0:*:*:*:*:*:*:*"}}})
	matches, leads = outOfRange.matchIntel("", "", nil, bounded)
	if len(matches) != 0 || len(leads) != 0 {
		t.Fatalf("out-of-range asset matches=%#v leads=%#v", matches, leads)
	}

	conflict := newRiskMatchIndex([]db.RiskIntelAsset{{ID: 4, RefID: 14, Tech: []string{"Acme Widget:1.5.0", "Acme Widget:2.1.0"}}})
	matches, leads = conflict.matchIntel("", "", nil, bounded)
	if len(matches) != 0 || len(leads) != 1 || leads[0].Reason != riskUnknownVersionConflict || leads[0].VersionState != riskVersionConflict {
		t.Fatalf("conflicting versions must become a conflict lead: matches=%#v leads=%#v", matches, leads)
	}
}

func TestRiskMatchRulesLeadEligibility(t *testing.T) {
	const widgetCPE = "cpe:2.3:a:acme:widget:*:*:*:*:*:*:*:*"
	const osCPE = "cpe:2.3:o:acme:os:*:*:*:*:*:*:*:*"
	andConfig := func(criteria ...db.RiskMatchCriterion) db.RiskMatchRuleSet {
		return db.RiskMatchRuleSet{SchemaVersion: 1, Configurations: []db.RiskMatchConfiguration{{
			Operator: "AND",
			Nodes:    []db.RiskMatchNode{{Operator: "AND", Criteria: criteria}},
		}}}
	}
	// Environment satisfied (OS present, no version bound), vulnerable product
	// present with unknown version -> lead.
	envOK := andConfig(
		db.RiskMatchCriterion{Vulnerable: true, CPE: widgetCPE, VersionEndExcl: "2.0"},
		db.RiskMatchCriterion{Vulnerable: false, CPE: osCPE},
	)
	idx := newRiskMatchIndex([]db.RiskIntelAsset{{ID: 1, RefID: 11, CPEs: []string{"cpe:2.3:o:acme:os:*:*:*:*:*:*:*:*"}, Tech: []string{"Acme Widget"}}})
	matches, leads := idx.matchIntel("", "", nil, envOK)
	if len(matches) != 0 || len(leads) != 1 || leads[0].ProductKey != "widget" {
		t.Fatalf("env-ok lead: matches=%#v leads=%#v", matches, leads)
	}

	// Environment version is unknown: cannot claim the version is pending, so
	// no lead may be produced even though the vulnerable product is present.
	envUnknown := andConfig(
		db.RiskMatchCriterion{Vulnerable: true, CPE: widgetCPE, VersionEndExcl: "2.0"},
		db.RiskMatchCriterion{Vulnerable: false, CPE: osCPE, VersionEndExcl: "10.0"},
	)
	matches, leads = idx.matchIntel("", "", nil, envUnknown)
	if len(matches) != 0 || len(leads) != 0 {
		t.Fatalf("unknown environment must not become a lead: matches=%#v leads=%#v", matches, leads)
	}

	// Negated unknown is not lead-eligible either.
	negated := db.RiskMatchRuleSet{SchemaVersion: 1, Configurations: []db.RiskMatchConfiguration{{
		Operator: "AND",
		Nodes: []db.RiskMatchNode{
			{Operator: "OR", Negate: true, Criteria: []db.RiskMatchCriterion{{Vulnerable: false, CPE: osCPE, VersionEndExcl: "10.0"}}},
			{Operator: "OR", Criteria: []db.RiskMatchCriterion{{Vulnerable: true, CPE: widgetCPE, VersionEndExcl: "2.0"}}},
		},
	}}}
	matches, leads = idx.matchIntel("", "", nil, negated)
	if len(matches) != 0 || len(leads) != 0 {
		t.Fatalf("negated unknown must not become a lead: matches=%#v leads=%#v", matches, leads)
	}

	// One configuration definitively false (known version outside range) and
	// another for a different product only blocked by unknown version -> lead
	// from the second product only.
	mixed := db.RiskMatchRuleSet{SchemaVersion: 1, Configurations: []db.RiskMatchConfiguration{
		{Operator: "OR", Nodes: []db.RiskMatchNode{{Operator: "OR", Criteria: []db.RiskMatchCriterion{
			{Vulnerable: true, CPE: widgetCPE, VersionStartIncl: "4.0", VersionEndExcl: "5.0"},
		}}}},
		{Operator: "OR", Nodes: []db.RiskMatchNode{{Operator: "OR", Criteria: []db.RiskMatchCriterion{
			{Vulnerable: true, CPE: "cpe:2.3:a:acme:gadget:*:*:*:*:*:*:*:*", VersionEndExcl: "2.0"},
		}}}},
	}}
	idxMixed := newRiskMatchIndex([]db.RiskIntelAsset{{ID: 2, RefID: 22,
		CPEs: []string{"cpe:2.3:a:acme:widget:2.5.0:*:*:*:*:*:*:*"}, Tech: []string{"Acme Gadget"}}})
	matches, leads = idxMixed.matchIntel("", "", nil, mixed)
	if len(matches) != 0 || len(leads) != 1 || leads[0].ProductKey != "gadget" || leads[0].Reason != riskUnknownVersionMissing {
		t.Fatalf("mixed configs: matches=%#v leads=%#v", matches, leads)
	}
}

func TestRiskMatchRulesExactVersionDoesNotUseStringPrefix(t *testing.T) {
	rules := db.RiskMatchRuleSet{SchemaVersion: 1, Configurations: []db.RiskMatchConfiguration{{
		Operator: "OR",
		Nodes:    []db.RiskMatchNode{{Operator: "OR", Criteria: []db.RiskMatchCriterion{{Vulnerable: true, CPE: "cpe:2.3:a:acme:widget:2.4.5:*:*:*:*:*:*:*"}}}},
	}}}
	idx := newRiskMatchIndex([]db.RiskIntelAsset{{ID: 1, RefID: 11, CPEs: []string{"cpe:2.3:a:acme:widget:2.4.50:*:*:*:*:*:*:*"}}})
	matches, leads := idx.matchIntel("", "", nil, rules)
	if len(matches) != 0 || len(leads) != 0 {
		t.Fatalf("2.4.50 must not match exact 2.4.5: matches=%#v leads=%#v", matches, leads)
	}
}

func TestRiskAutoVerificationChecksDropVersionProbeWithoutVersion(t *testing.T) {
	noVersion := db.RiskReviewFacts{Technologies: []string{"Craft CMS"}}
	checks := riskAutoVerificationChecksForFacts(`{"checks":["http_fingerprint","version_probe"]}`, noVersion)
	if len(checks) != 1 || checks[0] != riskVerifyCheckHTTPFingerprint {
		t.Fatalf("checks without version = %v", checks)
	}
	withVersion := db.RiskReviewFacts{Technologies: []string{"jQuery:1.12.4"}}
	checks = riskAutoVerificationChecksForFacts(`{"checks":["http_fingerprint","version_probe"]}`, withVersion)
	if len(checks) != 2 {
		t.Fatalf("checks with version = %v", checks)
	}
	onlyVersionProbe := riskAutoVerificationChecksForFacts(`{"checks":["version_probe"]}`, noVersion)
	if onlyVersionProbe != nil {
		t.Fatalf("nothing useful left, got %v", onlyVersionProbe)
	}
}

func TestRiskVerificationFingerprintStability(t *testing.T) {
	facts := db.RiskReviewFacts{
		MatchID: 5, CVEID: "CVE-2026-0001", AssetRefID: 9, MatcherVersion: "risk-matcher-v5",
		Technologies: []string{"Craft CMS"},
		RecentEvidence: []db.RiskReviewEvidenceFact{
			{Kind: "observation", SourceKind: "http_probe", ID: 1, Conclusion: "a"},
		},
	}
	checks := []string{riskVerifyCheckHTTPFingerprint, riskVerifyCheckTLSCert}
	base := riskVerificationFactFingerprint(facts, "detect_only", checks)
	if base == "" {
		t.Fatal("fingerprint must not be empty")
	}
	afterVerification := facts
	afterVerification.RecentEvidence = []db.RiskReviewEvidenceFact{
		{Kind: "observation", SourceKind: db.RiskVerificationSourceKind, ID: 77, Conclusion: "http_fingerprint=matched_present"},
	}
	if got := riskVerificationFactFingerprint(afterVerification, "detect_only", checks); got != base {
		t.Fatal("verification conclusions must not change the fingerprint")
	}
	if got := riskVerificationFactFingerprint(facts, "detect_only", []string{riskVerifyCheckTLSCert, riskVerifyCheckHTTPFingerprint}); got != base {
		t.Fatal("check order must not change the fingerprint")
	}
	versionAdded := facts
	versionAdded.Technologies = []string{"Craft CMS:4.4.0"}
	if got := riskVerificationFactFingerprint(versionAdded, "detect_only", checks); got == base {
		t.Fatal("new component facts must change the fingerprint")
	}
	if got := riskVerificationFactFingerprint(facts, "template_scan", checks); got == base {
		t.Fatal("mode must be part of the fingerprint")
	}
}
