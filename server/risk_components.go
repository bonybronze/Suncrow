package server

import (
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/LCUstiEcho/suncrow/db"
)

// Evidence kinds describe where a component observation came from. They are
// provenance labels, not statistical confidence.
const (
	riskEvidenceStructured = "structured"
	riskEvidenceTechTag    = "technology_tag"
	riskEvidenceBanner     = "banner"

	riskVersionKnown    = "known"
	riskVersionUnknown  = "unknown"
	riskVersionConflict = "conflict"
)

// riskIntelComponent is one product observation on an asset. A host can carry
// several components, each with its own version evidence. ProductKey is the
// normalized phrase used to align with NVD CPE product/alias phrases.
type riskIntelComponent struct {
	ProductKey    string   `json:"product_key"`
	DisplayName   string   `json:"product,omitempty"`
	Vendor        string   `json:"vendor,omitempty"`
	CPEProduct    string   `json:"cpe_product,omitempty"`
	Versions      []string `json:"versions,omitempty"`
	VersionState  string   `json:"version_state"`
	EvidenceKind  string   `json:"evidence_kind"`
	EvidenceField string   `json:"evidence_field,omitempty"`
}

// riskStrictVersionRE accepts only dotted numeric versions with an optional
// explicit release suffix. It deliberately rejects bare integers such as
// "Marketo:165", hashes, slash-separated pairs and free text, so a scanner tag
// cannot turn into fake version evidence.
var riskStrictVersionRE = regexp.MustCompile(`^\d+(?:\.\d+){1,3}(?:[._-]?(?:alpha|beta|rc|pre|preview|dev|snapshot|p|b)\d*)?$`)

var riskDomainLikeRE = regexp.MustCompile(`[a-z0-9-]+\.[a-z0-9-]+\.[a-z]{2,}`)

func riskStrictVersion(raw string) (string, bool) {
	value := strings.ToLower(strings.TrimSpace(raw))
	if strings.HasPrefix(value, "v") && len(value) > 1 && value[1] >= '0' && value[1] <= '9' {
		value = value[1:]
	}
	if value == "" || len(value) > 32 {
		return "", false
	}
	if !riskStrictVersionRE.MatchString(value) {
		return "", false
	}
	return value, true
}

// riskTagNameLooksLikeNarrative rejects merged scan notes that end up in the
// technologies array: long sentences, profile-fill entries, URLs, domains and
// values with sentence punctuation.
func riskTagNameLooksLikeNarrative(raw string) bool {
	value := strings.TrimSpace(raw)
	if value == "" {
		return true
	}
	lower := strings.ToLower(value)
	if len([]rune(value)) > 60 {
		return true
	}
	if strings.ContainsAny(value, "\r\n<>{}\";") || strings.Contains(lower, "profile-fill") {
		return true
	}
	if strings.Contains(lower, "://") || strings.Contains(lower, "www.") || strings.Contains(lower, " via ") ||
		strings.Contains(lower, "http/") {
		return true
	}
	if riskDomainLikeRE.MatchString(lower) {
		return true
	}
	if strings.HasSuffix(value, ".") || strings.HasSuffix(value, "!") || strings.Contains(value, ". ") {
		return true
	}
	if len(strings.Fields(value)) > 5 {
		return true
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// riskParseTechnologyTag parses one scanner technology entry. It accepts
// "Craft CMS" (product tag, version unknown) and "Discourse:2027.1.0"
// (versioned tag). A colon suffix that is not a strict version invalidates the
// entry instead of silently downgrading it to a product tag.
func riskParseTechnologyTag(raw string) (name, version string, ok bool) {
	value := strings.TrimSpace(raw)
	if riskTagNameLooksLikeNarrative(value) {
		return "", "", false
	}
	if idx := strings.IndexAny(value, ":："); idx >= 0 {
		name = strings.TrimSpace(value[:idx])
		suffix := strings.TrimSpace(value[idx+1:])
		if suffix == "" || strings.ContainsAny(suffix, " \t/,;") {
			return "", "", false
		}
		parsed, valid := riskStrictVersion(suffix)
		if !valid {
			return "", "", false
		}
		version = parsed
	} else {
		name = value
	}
	if riskTagNameLooksLikeNarrative(name) {
		return "", "", false
	}
	if key := normKey(name); key == "" || len([]rune(key)) > 48 {
		return "", "", false
	}
	return name, version, true
}

// riskParseBannerValue parses server / app / service banner values such as
// "nginx", "nginx/1.18.0" or "Apache". Only a strict version token is kept.
func riskParseBannerValue(raw string) (name, version string, ok bool) {
	value := strings.TrimSpace(raw)
	if value == "" || riskTagNameLooksLikeNarrative(value) {
		return "", "", false
	}
	fields := strings.FieldsFunc(value, func(r rune) bool { return r == '/' || unicode.IsSpace(r) })
	if len(fields) == 0 {
		return "", "", false
	}
	name = fields[0]
	if riskTagNameLooksLikeNarrative(name) {
		return "", "", false
	}
	if len(fields) > 1 {
		if parsed, valid := riskStrictVersion(fields[1]); valid {
			version = parsed
		}
	}
	return name, version, true
}

type riskComponentAccum struct {
	structured bool
	display    string
	vendor     string
	cpeProduct string
	versions   map[string]bool
	unknown    bool
	field      string
	kind       string
}

func (a *riskComponentAccum) addVersion(version string) {
	if version == "" {
		a.unknown = true
		return
	}
	if a.versions == nil {
		a.versions = map[string]bool{}
	}
	a.versions[version] = true
}

// riskIntelComponents derives the component list for one asset from
// structured service fields, clean technology tags and banner values. It is a
// pure function so the same rules can be unit tested and reused by coverage
// reporting. The raw technologies array is never rewritten.
func riskIntelComponents(asset db.RiskIntelAsset) []riskIntelComponent {
	structured := map[string]*riskComponentAccum{}
	loose := map[string]*riskComponentAccum{}
	pick := func(acc map[string]*riskComponentAccum, key, display, vendor, cpeProduct, version, kind, field string) {
		if key == "" {
			return
		}
		item := acc[key]
		if item == nil {
			item = &riskComponentAccum{display: display, vendor: vendor, cpeProduct: cpeProduct, kind: kind, field: field}
			acc[key] = item
		}
		if item.display == "" {
			item.display = display
		}
		item.addVersion(version)
	}
	for _, cpe := range asset.CPEs {
		vendor, product := cpeVendorProduct(cpe)
		if product == "" {
			continue
		}
		pick(structured, product, product, vendor, product, cpeVersion(cpe), riskEvidenceStructured, "service_cpe")
	}
	if name := strings.TrimSpace(asset.Product); name != "" {
		version := ""
		if parsed, ok := riskStrictVersion(normVersion(asset.Version)); ok {
			version = parsed
		}
		pick(structured, normKey(name), name, "", "", version, riskEvidenceStructured, "service_product")
	}
	for _, raw := range asset.Tech {
		name, version, ok := riskParseTechnologyTag(raw)
		if !ok {
			continue
		}
		key := normKey(name)
		if !riskPhraseIsStrong(key) {
			// Generic tags (HTTP, Server, Cloud, ...) do not identify a
			// product and must not become component candidates.
			continue
		}
		pick(loose, key, name, "", "", version, riskEvidenceTechTag, "technologies")
	}
	for _, banner := range []struct{ field, value string }{
		{"web_server", asset.WebServer},
		{"app_name", asset.AppName},
		{"service_name", asset.ServiceName},
	} {
		name, version, ok := riskParseBannerValue(banner.value)
		if !ok {
			continue
		}
		key := normKey(name)
		if !riskPhraseIsStrong(key) {
			continue
		}
		pick(loose, key, name, "", "", version, riskEvidenceBanner, banner.field)
	}

	keys := make([]string, 0, len(structured)+len(loose))
	for key := range structured {
		keys = append(keys, key)
	}
	for key := range loose {
		if _, dup := structured[key]; !dup {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	out := make([]riskIntelComponent, 0, len(keys))
	for _, key := range keys {
		// Structured evidence wins for the same product: a service_* field is
		// authoritative over a merged scanner tag.
		item := structured[key]
		if item == nil {
			item = loose[key]
		}
		versions := make([]string, 0, len(item.versions))
		for v := range item.versions {
			versions = append(versions, v)
		}
		sort.Strings(versions)
		state := riskVersionUnknown
		switch {
		case len(versions) > 1:
			state = riskVersionConflict
		case len(versions) == 1:
			state = riskVersionKnown
		}
		out = append(out, riskIntelComponent{
			ProductKey: key, DisplayName: item.display, Vendor: item.vendor, CPEProduct: item.cpeProduct,
			Versions: versions, VersionState: state, EvidenceKind: item.kind, EvidenceField: item.field,
		})
	}
	return out
}

// riskFactsAsset adapts review facts to the matcher's asset shape so the same
// component parser decides whether a match has recorded version evidence.
func riskFactsAsset(f db.RiskReviewFacts) db.RiskIntelAsset {
	return db.RiskIntelAsset{
		Product: f.ServiceProduct, Version: f.ServiceVersion, CPEs: f.ServiceCPE,
		Tech: f.Technologies, AppName: f.AppName, WebServer: f.WebServer, ServiceName: f.ServiceName,
	}
}

// riskComponentHasKnownVersion reports whether an asset has any parseable
// version evidence. When it does not, an automatic version_probe can only
// return "asset has no recorded version to probe" and must not be queued.
func riskComponentHasKnownVersion(asset db.RiskIntelAsset) bool {
	for _, comp := range riskIntelComponents(asset) {
		if comp.VersionState == riskVersionKnown || comp.VersionState == riskVersionConflict {
			return true
		}
	}
	return false
}
