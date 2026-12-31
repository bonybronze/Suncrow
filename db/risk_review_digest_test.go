package db

import "testing"

func TestRiskReviewDigestIgnoresVerificationObservations(t *testing.T) {
	base := RiskReviewFacts{
		MatchID: 7, CVEID: "CVE-2026-0001", AssetRefID: 11, Active: true,
		MatchReasons: []string{"cpe_version_range"}, MatcherVersion: "risk-matcher-v5",
		Technologies: []string{"Craft CMS"},
		RecentEvidence: []RiskReviewEvidenceFact{
			{Kind: "observation", SourceKind: "http_probe", ID: 100, Conclusion: "TLS ok"},
		},
	}
	before := base.Digest()
	if before == "" {
		t.Fatal("digest must not be empty")
	}

	withVerification := base
	withVerification.RecentEvidence = []RiskReviewEvidenceFact{
		{Kind: "observation", SourceKind: "http_probe", ID: 100, Conclusion: "TLS ok"},
		{Kind: "observation", SourceKind: RiskVerificationSourceKind, ID: 101, Conclusion: "http_fingerprint=matched_present"},
		{Kind: "observation", SourceKind: RiskVerificationSourceKind, ID: 202, Conclusion: "version_probe=no_match"},
	}
	if got := withVerification.Digest(); got != before {
		t.Fatalf("verification observations changed digest: %s != %s", got, before)
	}

	reidentified := base
	reidentified.RecentEvidence = []RiskReviewEvidenceFact{
		{Kind: "observation", SourceKind: "http_probe", ID: 999, Conclusion: "TLS ok"},
		{Kind: "observation", SourceKind: "http_probe", ID: 1000, Conclusion: "  TLS ok  "},
	}
	if got := reidentified.Digest(); got != before {
		t.Fatal("observation ids and duplicate conclusions must not change the digest")
	}

	changedComponent := base
	changedComponent.Technologies = []string{"Craft CMS:4.4.0"}
	if changedComponent.Digest() == before {
		t.Fatal("changed component facts must change the digest")
	}

	changedEvidence := base
	changedEvidence.RecentEvidence = []RiskReviewEvidenceFact{
		{Kind: "observation", SourceKind: "http_probe", ID: 100, Conclusion: "TLS failed"},
	}
	if changedEvidence.Digest() == before {
		t.Fatal("new non-verification evidence must change the digest")
	}
}
