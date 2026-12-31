package enrich

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/LCUstiEcho/suncrow/db"
)

func versionEvidenceMap(evidence []db.AssetVersionEvidence) map[string][]string {
	out := map[string][]string{}
	for _, item := range evidence {
		out[item.ProductKey] = append(out[item.ProductKey], item.Version)
	}
	for key := range out {
		sort.Strings(out[key])
	}
	return out
}

func TestExtractWebVersionEvidenceStrictSignals(t *testing.T) {
	headers := http.Header{}
	headers.Set("Server", "nginx/1.24.0 (Ubuntu)")
	headers.Set("X-Powered-By", "PHP/8.2.12")
	headers.Set("X-Metabase-Version", "v0.50.5")
	body := []byte(`<!doctype html>
<html><head>
<meta name="generator" content="WordPress 6.4.3">
<script src="/wp-content/themes/site/js/jquery-3.7.1.min.js"></script>
<script src="/wp-includes/js/dist/vendor/react@18.2.0.js"></script>
<link href="/wp-includes/css/dist/block-library/style.min.css?ver=6.4.3" rel="stylesheet">
</head><body>WordPress</body></html>`)

	got := map[string][]string{}
	for key, versions := range versionEvidenceMap(extractWebVersionEvidence(headers, body)) {
		got[key] = versions
	}
	want := map[string][]string{
		"nginx":     {"1.24.0"},
		"php":       {"8.2.12"},
		"metabase":  {"0.50.5"},
		"wordpress": {"6.4.3"},
		"jquery":    {"3.7.1"},
		"react":     {"18.2.0"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("version evidence = %v, want %v", got, want)
	}
}

func TestExtractWebVersionEvidenceDoesNotGuess(t *testing.T) {
	headers := http.Header{}
	headers.Set("Server", "envoy")
	headers.Set("X-Powered-By", "Express")
	body := []byte(`<html><head>
<meta name="generator" content="Craft CMS">
<script src="/assets/jquery-ui-1.13.2.min.js"></script>
<script src="/assets/app.js?build=2024.12.1"></script>
<p>Version 9.9.9 appears only in article text.</p>
</head></html>`)
	if got := extractWebVersionEvidence(headers, body); len(got) != 0 {
		t.Fatalf("ambiguous text produced version evidence: %+v", got)
	}
}

func TestExtractWebVersionEvidenceKeepsConflictingVersions(t *testing.T) {
	headers := http.Header{}
	headers.Set("X-Powered-By", "PHP/8.1.2")
	body := []byte(`<html><head><meta name="generator" content="WordPress 6.4.3"></head></html>`)
	versions := versionEvidenceMap(extractWebVersionEvidence(headers, body))
	if !strings.Contains(fmt.Sprint(versions["wordpress"]), "6.4.3") ||
		!strings.Contains(fmt.Sprint(versions["php"]), "8.1.2") {
		t.Fatalf("unexpected evidence: %v", versions)
	}

	headers.Set("X-PHP-Version", "8.2.12")
	versions = versionEvidenceMap(extractWebVersionEvidence(headers, body))
	if fmt.Sprint(versions["php"]) != "[8.1.2 8.2.12]" {
		t.Fatalf("conflicting PHP versions = %v", versions["php"])
	}
}
