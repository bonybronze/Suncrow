package enrich

import (
	"html"
	"net/http"
	"regexp"
	"strings"

	"github.com/LCUstiEcho/suncrow/db"
)

const strictWebVersionPattern = `\d+(?:\.\d+){1,3}(?:[._-]?(?:alpha|beta|rc|pre|preview|dev|snapshot|p|b)\d*)?`

var (
	strictWebVersionRE = regexp.MustCompile(`^` + strictWebVersionPattern + `$`)
	metaTagRE          = regexp.MustCompile(`(?is)<meta\b[^>]*>`)
	assetTagRE         = regexp.MustCompile(`(?is)<(?:script|link)\b[^>]*>`)
	htmlAttrRE         = regexp.MustCompile(`(?is)([a-z0-9:_-]+)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s>]+))`)

	serverProductPatterns = []struct {
		key, name string
		re        *regexp.Regexp
	}{
		{"nginx", "nginx", regexp.MustCompile(`(?i)\bnginx/(` + strictWebVersionPattern + `)`)},
		{"apache-http-server", "Apache HTTP Server", regexp.MustCompile(`(?i)\bapache/(` + strictWebVersionPattern + `)`)},
		{"envoy", "Envoy", regexp.MustCompile(`(?i)\benvoy/(` + strictWebVersionPattern + `)`)},
		{"apache-apisix", "Apache APISIX", regexp.MustCompile(`(?i)\bapisix/(` + strictWebVersionPattern + `)`)},
		{"caddy", "Caddy", regexp.MustCompile(`(?i)\bcaddy/v?(` + strictWebVersionPattern + `)`)},
		{"openresty", "OpenResty", regexp.MustCompile(`(?i)\bopenresty/(` + strictWebVersionPattern + `)`)},
		{"microsoft-iis", "Microsoft IIS", regexp.MustCompile(`(?i)\bmicrosoft-iis/(` + strictWebVersionPattern + `)`)},
		{"jetty", "Jetty", regexp.MustCompile(`(?i)\bjetty\(?v?(` + strictWebVersionPattern + `)`)},
		{"gunicorn", "Gunicorn", regexp.MustCompile(`(?i)\bgunicorn/(` + strictWebVersionPattern + `)`)},
		{"werkzeug", "Werkzeug", regexp.MustCompile(`(?i)\bwerkzeug/(` + strictWebVersionPattern + `)`)},
	}

	poweredByPatterns = []struct {
		key, name string
		re        *regexp.Regexp
	}{
		{"php", "PHP", regexp.MustCompile(`(?i)\bphp/(` + strictWebVersionPattern + `)`)},
		{"node-js", "Node.js", regexp.MustCompile(`(?i)\bnode(?:\.js)?/(` + strictWebVersionPattern + `)`)},
		{"ruby", "Ruby", regexp.MustCompile(`(?i)\bruby/(` + strictWebVersionPattern + `)`)},
	}

	generatorPatterns = []struct {
		key, name string
		re        *regexp.Regexp
	}{
		{"wordpress", "WordPress", regexp.MustCompile(`(?i)^wordpress(?:\s+(?:version\s+)?v?(` + strictWebVersionPattern + `))?$`)},
		{"drupal", "Drupal", regexp.MustCompile(`(?i)^drupal(?:\s+v?(` + strictWebVersionPattern + `))?$`)},
		{"joomla", "Joomla!", regexp.MustCompile(`(?i)^joomla!?(?:\s+v?(` + strictWebVersionPattern + `))?$`)},
		{"ghost", "Ghost", regexp.MustCompile(`(?i)^ghost(?:\s+v?(` + strictWebVersionPattern + `))?$`)},
		{"craft-cms", "Craft CMS", regexp.MustCompile(`(?i)^craft cms(?:\s+v?(` + strictWebVersionPattern + `))?$`)},
		{"statamic", "Statamic", regexp.MustCompile(`(?i)^statamic(?:\s+v?(` + strictWebVersionPattern + `))?$`)},
		{"typo3", "TYPO3 CMS", regexp.MustCompile(`(?i)^typo3 cms(?:\s+v?(` + strictWebVersionPattern + `))?$`)},
		{"hugo", "Hugo", regexp.MustCompile(`(?i)^hugo(?:\s+v?(` + strictWebVersionPattern + `))?$`)},
		{"jekyll", "Jekyll", regexp.MustCompile(`(?i)^jekyll(?:\s+v?(` + strictWebVersionPattern + `))?$`)},
	}

	jqueryFilePatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(?:^|[/@._-])jquery[-@./]v?(` + strictWebVersionPattern + `)(?:[/._-]|$)`),
		regexp.MustCompile(`(?i)/jquery/jquery(?:\.min)?\.js\?(?:[^#]*&)?ver=(` + strictWebVersionPattern + `)`),
	}
	reactFilePatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(?:^|[/@._-])react(?:-dom)?@(` + strictWebVersionPattern + `)(?:[/._-]|$)`),
	}
	bootstrapFilePattern = regexp.MustCompile(`(?i)(?:^|[/@._-])bootstrap@(` + strictWebVersionPattern + `)(?:[/._-]|$)`)
	wpIncludesVersionRE  = regexp.MustCompile(`(?i)/wp-includes/[^"'\s>]*[?&]ver=(` + strictWebVersionPattern + `)(?:[&#]|$)`)
)

func extractWebVersionEvidence(headers http.Header, body []byte) []db.AssetVersionEvidence {
	out := make([]db.AssetVersionEvidence, 0, 8)
	seen := map[string]bool{}
	add := func(key, name, version, sourceKind, sourceValue string) {
		key = strings.ToLower(strings.TrimSpace(key))
		name = strings.TrimSpace(name)
		version = normalizeWebVersion(version)
		if key == "" || name == "" || version == "" {
			return
		}
		dedupe := key + "\x00" + version
		if seen[dedupe] || len(out) >= 24 {
			return
		}
		seen[dedupe] = true
		out = append(out, db.AssetVersionEvidence{
			ProductKey: key, ProductName: name, Version: version,
			SourceKind: sourceKind, SourceValue: boundedWebEvidence(sourceValue),
		})
	}

	for _, value := range headers.Values("Server") {
		matchServerProducts(value, add)
	}
	for _, value := range headers.Values("X-Powered-By") {
		matchHeaderPatterns(value, poweredByPatterns, "http_header_x_powered_by", add)
	}
	for _, value := range headers.Values("X-Generator") {
		matchGenerator(value, "http_header_x_generator", add)
	}
	for _, header := range []struct {
		name, key, product string
	}{
		{"X-AspNet-Version", "aspnet", "ASP.NET"},
		{"X-AspNetMvc-Version", "aspnet-mvc", "ASP.NET MVC"},
		{"X-Metabase-Version", "metabase", "Metabase"},
		{"X-Nginx-Version", "nginx", "nginx"},
		{"X-PHP-Version", "php", "PHP"},
	} {
		for _, value := range headers.Values(header.name) {
			if version := normalizeWebVersion(value); version != "" {
				add(header.key, header.product, version,
					"http_header_"+strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(header.name, "X-"), "-", "_")),
					header.name+": "+value)
			}
		}
	}

	for _, rawTag := range metaTagRE.FindAll(body, 64) {
		attrs := htmlAttributes(string(rawTag))
		name := strings.ToLower(strings.TrimSpace(attrs["name"]))
		content := strings.TrimSpace(attrs["content"])
		switch name {
		case "generator":
			matchGenerator(content, "html_meta_generator", add)
		case "metabase-version":
			add("metabase", "Metabase", content, "html_meta_metabase_version", content)
		}
	}

	for _, rawTag := range assetTagRE.FindAll(body, 128) {
		attrs := htmlAttributes(string(rawTag))
		value := strings.TrimSpace(attrs["src"])
		if value == "" {
			value = strings.TrimSpace(attrs["href"])
		}
		value = html.UnescapeString(value)
		if value == "" {
			continue
		}
		if match := firstCapture(jqueryFilePatterns, value); match != "" {
			add("jquery", "jQuery", match, "html_script_asset", value)
		}
		if match := firstCapture(reactFilePatterns, value); match != "" {
			add("react", "React", match, "html_script_asset", value)
		}
		if match := firstSubmatch(bootstrapFilePattern, value); match != "" {
			add("bootstrap", "Bootstrap", match, "html_script_asset", value)
		}
		if strings.Contains(strings.ToLower(value), "/wp-includes/") {
			if match := firstSubmatch(wpIncludesVersionRE, value); match != "" {
				add("wordpress", "WordPress", match, "html_wp_includes_asset", value)
			}
		}
	}
	return out
}

type versionEvidenceAdder func(key, name, version, sourceKind, sourceValue string)

func matchServerProducts(value string, add versionEvidenceAdder) {
	for _, rule := range serverProductPatterns {
		if match := firstSubmatch(rule.re, value); match != "" {
			add(rule.key, rule.name, match, "http_header_server", "Server: "+value)
		}
	}
}

func matchHeaderPatterns(value string, rules []struct {
	key, name string
	re        *regexp.Regexp
}, sourceKind string, add versionEvidenceAdder) {
	for _, rule := range rules {
		if match := firstSubmatch(rule.re, value); match != "" {
			add(rule.key, rule.name, match, sourceKind, value)
		}
	}
}

func matchGenerator(value, sourceKind string, add versionEvidenceAdder) {
	value = strings.TrimSpace(html.UnescapeString(value))
	for _, rule := range generatorPatterns {
		match := rule.re.FindStringSubmatch(value)
		if len(match) == 0 {
			continue
		}
		if len(match) > 1 && strings.TrimSpace(match[1]) != "" {
			add(rule.key, rule.name, match[1], sourceKind, value)
		}
		return
	}
}

func htmlAttributes(tag string) map[string]string {
	out := map[string]string{}
	for _, match := range htmlAttrRE.FindAllStringSubmatch(tag, 16) {
		if len(match) < 5 {
			continue
		}
		value := match[2]
		if value == "" {
			value = match[3]
		}
		if value == "" {
			value = match[4]
		}
		out[strings.ToLower(match[1])] = html.UnescapeString(value)
	}
	return out
}

func firstCapture(patterns []*regexp.Regexp, value string) string {
	for _, pattern := range patterns {
		if match := firstSubmatch(pattern, value); match != "" {
			return match
		}
	}
	return ""
}

func firstSubmatch(pattern *regexp.Regexp, value string) string {
	match := pattern.FindStringSubmatch(value)
	if len(match) > 1 {
		return match[1]
	}
	return ""
}

func normalizeWebVersion(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	value = strings.TrimPrefix(value, "v")
	if value == "" || len(value) > 32 || !strictWebVersionRE.MatchString(value) {
		return ""
	}
	return value
}

func boundedWebEvidence(value string) string {
	value = strings.Join(strings.Fields(value), " ")
	runes := []rune(value)
	if len(runes) > 256 {
		return string(runes[:256])
	}
	return value
}
