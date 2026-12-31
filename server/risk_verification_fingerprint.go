package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"

	"github.com/LCUstiEcho/suncrow/db"
)

func sortedStringsCopy(values []string) []string {
	out := make([]string, len(values))
	copy(out, values)
	sort.Strings(out)
	return out
}

// riskVerificationFactFingerprint hashes the stable business baseline a
// verification request was created for: CVE, asset component facts, matcher
// version, mode and the checks being run. Verification conclusions and
// observation ids are deliberately excluded, so the request's own output can
// never change the fingerprint and trigger another run. A real component
// change (for example a newly discovered version) produces a new fingerprint
// and allows one fresh automatic verification.
func riskVerificationFactFingerprint(facts db.RiskReviewFacts, mode string, checks []string) string {
	payload := struct {
		Version        string   `json:"v"`
		CVEID          string   `json:"cve_id"`
		AssetRefID     int64    `json:"asset_ref_id"`
		MatchReasons   []string `json:"match_reasons"`
		MatcherVersion string   `json:"matcher_version"`
		EvidenceLevel  string   `json:"evidence_level"`
		CPEs           []string `json:"cpes"`
		ServiceProduct string   `json:"service_product"`
		ServiceVersion string   `json:"service_version"`
		ServiceCPE     []string `json:"service_cpe"`
		Technologies   []string `json:"technologies"`
		WebServer      string   `json:"web_server"`
		AppName        string   `json:"app_name"`
		ServiceName    string   `json:"service_name"`
		Mode           string   `json:"mode"`
		Checks         []string `json:"checks"`
	}{
		Version: "v1", CVEID: facts.CVEID, AssetRefID: facts.AssetRefID,
		MatchReasons:   sortedStringsCopy(facts.MatchReasons),
		MatcherVersion: facts.MatcherVersion, EvidenceLevel: facts.EvidenceLevel,
		CPEs:           sortedStringsCopy(facts.CPEs),
		ServiceProduct: facts.ServiceProduct, ServiceVersion: facts.ServiceVersion,
		ServiceCPE: sortedStringsCopy(facts.ServiceCPE), Technologies: sortedStringsCopy(facts.Technologies),
		WebServer: facts.WebServer, AppName: facts.AppName, ServiceName: facts.ServiceName,
		Mode: strings.TrimSpace(mode), Checks: sortedStringsCopy(checks),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(append([]byte("risk-verify-facts:v1|"), raw...))
	return hex.EncodeToString(sum[:])
}

// riskAutoVerificationChecksForFacts drops checks that cannot produce a new
// result for this asset. version_probe reads the recorded version and returns
// "asset has no recorded version to probe" when there is none, so running it
// automatically on such an asset is pure noise. A nil result means no useful
// automatic check remains.
func riskAutoVerificationChecksForFacts(planRaw string, facts db.RiskReviewFacts) []string {
	checks := riskAutoVerificationChecks(planRaw)
	if riskComponentHasKnownVersion(riskFactsAsset(facts)) {
		return checks
	}
	out := make([]string, 0, len(checks))
	for _, check := range checks {
		if check == riskVerifyCheckVersionProbe {
			continue
		}
		out = append(out, check)
	}
	if len(out) == 0 || (len(out) == 1 && out[0] == riskVerifyCheckTLSCert) {
		return nil
	}
	return out
}
