package server

import (
	"errors"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

var (
	mailboxURLRE  = regexp.MustCompile(`https?://[^\s<>"']+`)
	mailboxCodeRE = regexp.MustCompile(`(?i)\b(?:\d{4,8}|[a-z]{2,6}-\d{2,6})\b`)
)

type mailboxContentView struct {
	text        string
	links       []string
	attachments []string
}

func mailboxBuildContentView(msg *mailboxMessage) mailboxContentView {
	rawText := mailboxLimitUTF8Bytes(msg.Text, mailboxMaxMessageBytes)
	rawHTML := mailboxLimitUTF8Bytes(msg.HTML, mailboxMaxMessageBytes)
	htmlText, htmlLinks := mailboxHTMLToText(rawHTML)
	plain := mailboxNormalizeText(rawText)
	if plain == "" {
		plain = mailboxNormalizeText(htmlText)
	}
	plain = mailboxLimitUTF8Bytes(plain, mailboxMaxMessageBytes)

	links := make([]string, 0, len(htmlLinks))
	for _, link := range htmlLinks {
		links = mailboxAppendLink(links, link)
	}
	for _, source := range []string{rawText, htmlText, plain} {
		for _, link := range mailboxExtractTextLinks(source) {
			links = mailboxAppendLink(links, link)
		}
	}

	attachments := make([]string, 0, min(len(msg.Attachments), mailboxMaxAttachments))
	for _, item := range msg.Attachments {
		if len(attachments) >= mailboxMaxAttachments {
			break
		}
		item = strings.Join(strings.Fields(item), " ")
		if item == "" {
			continue
		}
		attachments = append(attachments, mailboxLimitUTF8Bytes(item, 200))
	}
	return mailboxContentView{text: plain, links: links, attachments: attachments}
}

func mailboxHTMLToText(raw string) (string, []string) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	var text strings.Builder
	var links []string
	skipDepth := 0
	z := html.NewTokenizer(strings.NewReader(raw))
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		switch tt {
		case html.StartTagToken:
			token := z.Token()
			tag := strings.ToLower(token.Data)
			if mailboxHTMLSkipTag(tag) {
				skipDepth++
				continue
			}
			if skipDepth > 0 {
				continue
			}
			if tag == "a" {
				for _, attr := range token.Attr {
					if strings.EqualFold(attr.Key, "href") {
						links = mailboxAppendLink(links, attr.Val)
						break
					}
				}
			}
			switch tag {
			case "br":
				text.WriteByte('\n')
			case "li":
				text.WriteString("\n- ")
			default:
				if mailboxHTMLBlockTag(tag) {
					text.WriteByte('\n')
				}
			}
		case html.EndTagToken:
			token := z.Token()
			tag := strings.ToLower(token.Data)
			if mailboxHTMLSkipTag(tag) {
				if skipDepth > 0 {
					skipDepth--
				}
				continue
			}
			if skipDepth == 0 && mailboxHTMLBlockTag(tag) {
				text.WriteByte('\n')
			}
		case html.TextToken:
			if skipDepth == 0 {
				text.Write(z.Text())
			}
		}
	}
	return text.String(), links
}

func mailboxHTMLSkipTag(tag string) bool {
	switch tag {
	case "script", "style", "head", "title", "noscript", "template", "svg", "iframe", "object":
		return true
	default:
		return false
	}
}

func mailboxHTMLBlockTag(tag string) bool {
	switch tag {
	case "p", "div", "section", "article", "header", "footer", "main", "aside",
		"h1", "h2", "h3", "h4", "h5", "h6", "blockquote", "pre", "table", "tr",
		"ul", "ol", "li", "hr", "form", "fieldset":
		return true
	default:
		return false
	}
}

func mailboxNormalizeText(raw string) string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.ReplaceAll(raw, "\r", "\n")
	raw = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r < 0x20 || r == 0x7f:
			return ' '
		default:
			return r
		}
	}, raw)
	lines := strings.Split(raw, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			if len(out) > 0 && out[len(out)-1] != "" {
				out = append(out, "")
			}
			continue
		}
		out = append(out, line)
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}

func mailboxExtractTextLinks(text string) []string {
	var out []string
	for _, match := range mailboxURLRE.FindAllString(text, -1) {
		match = strings.TrimRight(match, ".,;:!?)]}")
		if validMailboxHTTPURL(match) {
			out = append(out, match)
		}
	}
	return out
}

func validMailboxHTTPURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > mailboxMaxLinkBytes || strings.ContainsAny(raw, "\r\n\x00") {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Scheme, "http") || strings.EqualFold(u.Scheme, "https")
}

func mailboxAppendLink(existing []string, raw string) []string {
	if len(existing) >= mailboxMaxLinks {
		return existing
	}
	raw = strings.TrimSpace(raw)
	raw = strings.TrimRight(raw, ".,;:!?)]}")
	if !validMailboxHTTPURL(raw) {
		return existing
	}
	for _, item := range existing {
		if item == raw {
			return existing
		}
	}
	return append(existing, raw)
}

func mailboxExtractCodeHints(text string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, mailboxMaxCodeHints)
	for _, match := range mailboxCodeRE.FindAllString(text, -1) {
		key := strings.ToLower(match)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, match)
		if len(out) >= mailboxMaxCodeHints {
			break
		}
	}
	return out
}

func mailboxPageText(text string, offset int) (string, int, bool, error) {
	if offset < 0 || offset > len(text) {
		return "", 0, false, errors.New("offset is outside the sanitized message text")
	}
	if offset < len(text) && !utf8.RuneStart(text[offset]) {
		return "", 0, false, errors.New("offset is not on a UTF-8 boundary; use next_offset from the previous call")
	}
	end := offset + mailboxPageBytes
	if end >= len(text) {
		return text[offset:], 0, false, nil
	}
	for end > offset && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[offset:end], end, true, nil
}

func mailboxLimitUTF8Bytes(text string, limit int) string {
	if limit <= 0 || len(text) <= limit {
		return text
	}
	end := limit
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end]
}
