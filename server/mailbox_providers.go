package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	stdmail "net/mail"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-message/charset"
	gomail "github.com/emersion/go-message/mail"

	"github.com/LCUstiEcho/suncrow/db"
)

// mailboxHTTPClient is shared by every public-provider HTTP call. Package
// variables (not consts) so tests can point providers at an httptest server.
var (
	mailboxHTTPClient = &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	dropmailBaseURL     = "https://dropmail.me"
	guerrillaBaseURL    = "https://api.guerrillamail.com/ajax.php"
	maildropGraphQLURL  = "https://api.maildrop.cc/graphql"
	maildropAddressTail = "@maildrop.cc"
)

const (
	mailboxMaxHTTPBody = 4 << 20
	mailboxFetchUIDCap = 50
)

// mailboxSummary is the header-only view returned by mailbox_list.
type mailboxSummary struct {
	ID         string `json:"message_id"`
	From       string `json:"from"`
	Subject    string `json:"subject"`
	ReceivedAt string `json:"received_at,omitempty"`
	Size       int64  `json:"size,omitempty"`
}

// mailboxMessage is the decoded content of one email. Text/HTML are raw decoded
// text; the tool layer sanitizes and paginates them before returning.
type mailboxMessage struct {
	From        string
	Subject     string
	ReceivedAt  string
	Text        string
	HTML        string
	Attachments []string
}

// testMailboxProvider is one disposable-mailbox backend.
type testMailboxProvider interface {
	Name() string
	// Create allocates a new address and returns the opaque state needed to
	// poll it again (sealed before it reaches the database).
	Create(ctx context.Context, cfg testMailboxConfig, taskID int64) (address, state string, expiresAt *time.Time, err error)
	// List returns header summaries and the provider's latest expiry (if any).
	List(ctx context.Context, cfg testMailboxConfig, box *db.TestMailbox) ([]mailboxSummary, *time.Time, error)
	// Read returns one decoded message of the mailbox.
	Read(ctx context.Context, cfg testMailboxConfig, box *db.TestMailbox, messageID string) (*mailboxMessage, error)
}

func testMailboxProviderByName(name string) (testMailboxProvider, bool) {
	switch name {
	case mailboxProviderIMAP:
		return imapMailboxProvider{}, true
	case mailboxProviderDropmail:
		return dropmailMailboxProvider{}, true
	case mailboxProviderGuerrilla:
		return guerrillaMailboxProvider{}, true
	case mailboxProviderMaildrop:
		return maildropMailboxProvider{}, true
	}
	return nil, false
}

func randomMailboxToken(n int) (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyz234567"
	raw := make([]byte, n)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	out := make([]byte, n)
	for i, b := range raw {
		out[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(out), nil
}

// mailboxHTTPDo performs one provider HTTP request with a bounded response body.
func mailboxHTTPDo(ctx context.Context, method, target string, headers map[string]string, body []byte) ([]byte, int, error) {
	var rdr io.Reader
	if body != nil {
		rdr = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rdr)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Suncrow-test-mailbox/1.0")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := mailboxHTTPClient.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, mailboxMaxHTTPBody))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	return b, resp.StatusCode, nil
}

// mailboxGraphQL posts one GraphQL operation and returns the `data` object.
func mailboxGraphQL(ctx context.Context, endpoint string, headers map[string]string, query string, vars map[string]any, out any) error {
	request := map[string]any{"query": query}
	if vars != nil {
		request["variables"] = vars
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return err
	}
	body, status, err := mailboxHTTPDo(ctx, http.MethodPost, endpoint, headers, payload)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("provider returned HTTP %d", status)
	}
	var env struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return fmt.Errorf("decode provider response: %w", err)
	}
	if len(env.Errors) > 0 && strings.TrimSpace(env.Errors[0].Message) != "" {
		return errors.New(env.Errors[0].Message)
	}
	if out != nil && len(env.Data) > 0 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("decode provider data: %w", err)
		}
	}
	return nil
}

// ---------------------------------------------------------------- IMAP ----

type imapMailboxProvider struct{}

func (imapMailboxProvider) Name() string { return mailboxProviderIMAP }

func (imapMailboxProvider) Create(_ context.Context, cfg testMailboxConfig, taskID int64) (string, string, *time.Time, error) {
	domain := strings.ToLower(strings.TrimSpace(cfg.IMAP.Domain))
	if domain == "" {
		return "", "", nil, errors.New("imap: test domain is not configured")
	}
	tok, err := randomMailboxToken(6)
	if err != nil {
		return "", "", nil, err
	}
	return fmt.Sprintf("t%d-%s@%s", taskID, tok, domain), "", nil, nil
}

func normalizeMailboxIMAPTLS(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "tls", "ssl":
		return "tls"
	case "starttls":
		return "starttls"
	case "none", "plain":
		return "none"
	}
	return "tls"
}

func imapDial(c testMailboxIMAPConfig) (*imapclient.Client, error) {
	addr := net.JoinHostPort(strings.TrimSpace(c.Host), strconv.Itoa(c.Port))
	opts := &imapclient.Options{
		Dialer:      &net.Dialer{Timeout: 10 * time.Second},
		TLSConfig:   &tls.Config{ServerName: strings.TrimSpace(c.Host), MinVersion: tls.VersionTLS12},
		WordDecoder: &mime.WordDecoder{CharsetReader: charset.Reader},
	}
	switch normalizeMailboxIMAPTLS(c.TLS) {
	case "tls":
		return imapclient.DialTLS(addr, opts)
	case "starttls":
		return imapclient.DialStartTLS(addr, opts)
	default:
		return imapclient.DialInsecure(addr, opts)
	}
}

// withIMAPClient dials, logs in, selects the configured folder and runs fn.
func withIMAPClient(ctx context.Context, cfg testMailboxConfig, fn func(c *imapclient.Client, sel *imap.SelectData) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c, err := imapDial(cfg.IMAP)
	if err != nil {
		return fmt.Errorf("imap dial: %w", err)
	}
	defer c.Close()
	stopCancel := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stopCancel()
	if err := c.Login(strings.TrimSpace(cfg.IMAP.Username), cfg.IMAP.Password).Wait(); err != nil {
		return fmt.Errorf("imap login: %w", err)
	}
	defer func() {
		if ctx.Err() == nil {
			_ = c.Logout().Wait()
		}
	}()
	folder := strings.TrimSpace(cfg.IMAP.Folder)
	if folder == "" {
		folder = "INBOX"
	}
	sel, err := c.Select(folder, nil).Wait()
	if err != nil {
		return fmt.Errorf("imap select: %w", err)
	}
	return fn(c, sel)
}

// imapSearchUIDs unions the UIDs whose envelope recipient headers mention
// address. SEARCH HEADER only does substring matching on one field, so the
// envelope-added headers (Delivered-To / X-Original-To) and the visible ones
// (To / Cc) are searched separately.
func imapSearchUIDs(ctx context.Context, c *imapclient.Client, address string) ([]imap.UID, error) {
	since := time.Now().Add(-48 * time.Hour)
	seen := map[imap.UID]bool{}
	var out []imap.UID
	var firstErr error
	anyOK := false
	for _, key := range []string{"Delivered-To", "X-Original-To", "To", "Cc"} {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		criteria := &imap.SearchCriteria{
			Since:  since,
			Header: []imap.SearchCriteriaHeaderField{{Key: key, Value: address}},
		}
		data, err := c.UIDSearch(criteria, nil).Wait()
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		anyOK = true
		for _, uid := range data.AllUIDs() {
			if !seen[uid] {
				seen[uid] = true
				out = append(out, uid)
			}
		}
	}
	if !anyOK && firstErr != nil {
		return nil, firstErr
	}
	return out, nil
}

func imapAddressString(addrs []imap.Address) string {
	parts := make([]string, 0, len(addrs))
	for _, a := range addrs {
		raw := a.Addr()
		if raw == "" {
			continue
		}
		if strings.TrimSpace(a.Name) != "" {
			parts = append(parts, fmt.Sprintf("%s <%s>", a.Name, raw))
		} else {
			parts = append(parts, raw)
		}
	}
	return strings.Join(parts, ", ")
}

// imapHeaderMatchesAddress verifies the exact recipient after the broader
// SEARCH HEADER query. IMAP SEARCH does substring matching, so it cannot be
// used by itself as a task-isolation boundary.
func imapHeaderMatchesAddress(raw []byte, address string) bool {
	address = strings.ToLower(strings.TrimSpace(address))
	if address == "" || len(raw) == 0 {
		return false
	}
	if !bytes.Contains(raw, []byte("\r\n\r\n")) && !bytes.Contains(raw, []byte("\n\n")) {
		raw = append(append([]byte(nil), raw...), '\r', '\n')
	}
	msg, err := stdmail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return false
	}
	for _, key := range []string{"Delivered-To", "X-Original-To", "To", "Cc"} {
		for _, value := range msg.Header[key] {
			addrs, err := stdmail.ParseAddressList(value)
			if err != nil {
				continue
			}
			for _, parsed := range addrs {
				if strings.EqualFold(strings.TrimSpace(parsed.Address), address) {
					return true
				}
			}
		}
	}
	return false
}

// imapAddressAllowed enforces the task namespace: only an address the server
// generated for this task's own domain (t<taskID>-<6>@<domain>) is readable.
func imapAddressAllowed(address string, taskID int64, domain string) bool {
	domain = strings.ToLower(strings.TrimSpace(domain))
	if domain == "" || !strings.HasSuffix(address, "@"+domain) {
		return false
	}
	local := strings.TrimSuffix(address, "@"+domain)
	prefix := fmt.Sprintf("t%d-", taskID)
	if !strings.HasPrefix(local, prefix) {
		return false
	}
	tail := strings.TrimPrefix(local, prefix)
	if len(tail) != 6 {
		return false
	}
	for _, r := range tail {
		if !(r >= 'a' && r <= 'z') && !(r >= '2' && r <= '7') {
			return false
		}
	}
	return true
}

func (p imapMailboxProvider) List(ctx context.Context, cfg testMailboxConfig, box *db.TestMailbox) ([]mailboxSummary, *time.Time, error) {
	if !imapAddressAllowed(box.Address, box.TaskID, cfg.IMAP.Domain) {
		return nil, nil, errors.New("imap: mailbox address is outside this task's test domain namespace")
	}
	var out []mailboxSummary
	err := withIMAPClient(ctx, cfg, func(c *imapclient.Client, sel *imap.SelectData) error {
		uids, err := imapSearchUIDs(ctx, c, box.Address)
		if err != nil || len(uids) == 0 {
			return err
		}
		sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
		if len(uids) > mailboxFetchUIDCap {
			uids = uids[len(uids)-mailboxFetchUIDCap:]
		}
		headerSection := &imap.FetchItemBodySection{
			Specifier:    imap.PartSpecifierHeader,
			HeaderFields: []string{"Delivered-To", "X-Original-To", "To", "Cc"},
			Peek:         true,
		}
		opts := &imap.FetchOptions{
			UID:         true,
			Envelope:    true,
			RFC822Size:  true,
			BodySection: []*imap.FetchItemBodySection{headerSection},
		}
		bufs, err := c.Fetch(imap.UIDSetNum(uids...), opts).Collect()
		if err != nil {
			return err
		}
		for _, b := range bufs {
			if !imapHeaderMatchesAddress(b.FindBodySection(headerSection), box.Address) {
				continue
			}
			s := mailboxSummary{ID: fmt.Sprintf("%d:%d", sel.UIDValidity, uint32(b.UID)), Size: b.RFC822Size}
			if b.Envelope != nil {
				s.From = imapAddressString(b.Envelope.From)
				s.Subject = b.Envelope.Subject
				if !b.Envelope.Date.IsZero() {
					s.ReceivedAt = b.Envelope.Date.UTC().Format(time.RFC3339)
				}
			}
			out = append(out, s)
		}
		sort.SliceStable(out, func(i, j int) bool { return out[i].ReceivedAt > out[j].ReceivedAt })
		return nil
	})
	return out, nil, err
}

func parseIMAPMailboxMessageID(s string) (uidValidity uint32, uid uint32, err error) {
	left, right, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok {
		return 0, 0, errors.New("imap: message_id must be <uidvalidity>:<uid> (from mailbox_list)")
	}
	vv, err1 := strconv.ParseUint(left, 10, 32)
	uu, err2 := strconv.ParseUint(right, 10, 32)
	if err1 != nil || err2 != nil || uu == 0 {
		return 0, 0, errors.New("imap: message_id must be <uidvalidity>:<uid> (from mailbox_list)")
	}
	return uint32(vv), uint32(uu), nil
}

func (p imapMailboxProvider) Read(ctx context.Context, cfg testMailboxConfig, box *db.TestMailbox, messageID string) (*mailboxMessage, error) {
	if !imapAddressAllowed(box.Address, box.TaskID, cfg.IMAP.Domain) {
		return nil, errors.New("imap: mailbox address is outside this task's test domain namespace")
	}
	uidValidity, uid, err := parseIMAPMailboxMessageID(messageID)
	if err != nil {
		return nil, err
	}
	var raw []byte
	err = withIMAPClient(ctx, cfg, func(c *imapclient.Client, sel *imap.SelectData) error {
		if sel.UIDValidity != uidValidity {
			return errors.New("message ids are stale (the mailbox changed); call mailbox_list again")
		}
		uids, err := imapSearchUIDs(ctx, c, box.Address)
		if err != nil {
			return err
		}
		found := false
		for _, u := range uids {
			if uint32(u) == uid {
				found = true
				break
			}
		}
		if !found {
			return errors.New("message not found in this mailbox")
		}
		sec := &imap.FetchItemBodySection{Peek: true}
		bufs, err := c.Fetch(imap.UIDSetNum(imap.UID(uid)), &imap.FetchOptions{
			UID:         true,
			BodySection: []*imap.FetchItemBodySection{sec},
		}).Collect()
		if err != nil {
			return err
		}
		for _, b := range bufs {
			if body := b.FindBodySection(sec); len(body) > 0 {
				raw = body
				break
			}
		}
		if len(raw) == 0 {
			return errors.New("message body is empty")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !imapHeaderMatchesAddress(raw, box.Address) {
		return nil, errors.New("message not found in this mailbox")
	}
	return parseMailboxRawMessage(raw), nil
}

// parseMailboxRawMessage decodes a raw RFC 5322 message into text/HTML parts.
// It never fails hard: an unparseable message comes back as raw text so the
// agent still sees something (sanitized by the tool layer).
func parseMailboxRawMessage(raw []byte) *mailboxMessage {
	if len(raw) > mailboxMaxMessageBytes {
		raw = raw[:mailboxMaxMessageBytes]
	}
	out := &mailboxMessage{}
	mr, err := gomail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		out.Text = string(raw)
		return out
	}
	defer mr.Close()
	if subj, err := mr.Header.Subject(); err == nil {
		out.Subject = subj
	}
	if from, err := mr.Header.AddressList("From"); err == nil && len(from) > 0 {
		out.From = from[0].String()
	}
	if d, err := mr.Header.Date(); err == nil && !d.IsZero() {
		out.ReceivedAt = d.UTC().Format(time.RFC3339)
	}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		switch h := part.Header.(type) {
		case *gomail.InlineHeader:
			ct, _, _ := h.ContentType()
			ct = strings.ToLower(ct)
			data, _ := io.ReadAll(io.LimitReader(part.Body, mailboxMaxMessageBytes))
			switch {
			case strings.HasPrefix(ct, "text/html"):
				if out.HTML == "" {
					out.HTML = string(data)
				}
			case strings.HasPrefix(ct, "text/"):
				if out.Text == "" {
					out.Text = string(data)
				}
			}
		case *gomail.AttachmentHeader:
			name, _ := h.Filename()
			ct, _, _ := h.ContentType()
			name = strings.TrimSpace(name)
			if name == "" {
				name = "(unnamed)"
			}
			out.Attachments = append(out.Attachments, fmt.Sprintf("%s (%s)", name, ct))
		}
	}
	return out
}

// ------------------------------------------------------------ DropMail ----

type dropmailMailboxProvider struct{}

type dropmailState struct {
	Token     string `json:"token"`
	SessionID string `json:"session_id"`
}

func (dropmailMailboxProvider) Name() string { return mailboxProviderDropmail }

func dropmailGraphQLEndpoint(token string) string {
	return dropmailBaseURL + "/api/graphql/" + url.PathEscape(strings.TrimSpace(token))
}

func (dropmailMailboxProvider) Create(ctx context.Context, _ testMailboxConfig, _ int64) (string, string, *time.Time, error) {
	tokenBody, err := json.Marshal(map[string]any{"type": "af", "lifetime": "1d"})
	if err != nil {
		return "", "", nil, err
	}
	raw, status, err := mailboxHTTPDo(ctx, http.MethodPost, dropmailBaseURL+"/api/token/generate", nil, tokenBody)
	if err != nil {
		return "", "", nil, err
	}
	if status < 200 || status >= 300 {
		return "", "", nil, fmt.Errorf("dropmail: token endpoint returned HTTP %d (captcha or rate limit)", status)
	}
	var tok struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &tok); err != nil || strings.TrimSpace(tok.Token) == "" {
		return "", "", nil, errors.New("dropmail: no API token returned")
	}
	const query = `mutation { introduceSession { id expiresAt addresses { address } } }`
	var data struct {
		IntroduceSession struct {
			ID        string `json:"id"`
			ExpiresAt string `json:"expiresAt"`
			Addresses []struct {
				Address string `json:"address"`
			} `json:"addresses"`
		} `json:"introduceSession"`
	}
	if err := mailboxGraphQL(ctx, dropmailGraphQLEndpoint(tok.Token), nil, query, nil, &data); err != nil {
		return "", "", nil, err
	}
	s := data.IntroduceSession
	if s.ID == "" || len(s.Addresses) == 0 || strings.TrimSpace(s.Addresses[0].Address) == "" {
		return "", "", nil, errors.New("dropmail: session was created without an address")
	}
	state, _ := json.Marshal(dropmailState{Token: tok.Token, SessionID: s.ID})
	var exp *time.Time
	if t, err := time.Parse(time.RFC3339, s.ExpiresAt); err == nil {
		exp = &t
	}
	return s.Addresses[0].Address, string(state), exp, nil
}

func dropmailStateOf(box *db.TestMailbox) (dropmailState, error) {
	var st dropmailState
	if err := json.Unmarshal([]byte(box.State), &st); err != nil || st.Token == "" || st.SessionID == "" {
		return dropmailState{}, errors.New("dropmail: mailbox session state is missing")
	}
	return st, nil
}

func (dropmailMailboxProvider) List(ctx context.Context, _ testMailboxConfig, box *db.TestMailbox) ([]mailboxSummary, *time.Time, error) {
	st, err := dropmailStateOf(box)
	if err != nil {
		return nil, nil, err
	}
	const query = `query($id: ID!) { session(id: $id) { id expiresAt mails { id receivedAt fromAddr toAddr toAddrOrig headerFrom headerSubject rawSize } } }`
	var data struct {
		Session *struct {
			ID        string `json:"id"`
			ExpiresAt string `json:"expiresAt"`
			Mails     []struct {
				ID            string `json:"id"`
				ReceivedAt    string `json:"receivedAt"`
				FromAddr      string `json:"fromAddr"`
				ToAddr        string `json:"toAddr"`
				ToAddrOrig    string `json:"toAddrOrig"`
				HeaderFrom    string `json:"headerFrom"`
				HeaderSubject string `json:"headerSubject"`
				RawSize       int64  `json:"rawSize"`
			} `json:"mails"`
		} `json:"session"`
	}
	if err := mailboxGraphQL(ctx, dropmailGraphQLEndpoint(st.Token), nil, query, map[string]any{"id": st.SessionID}, &data); err != nil {
		return nil, nil, err
	}
	if data.Session == nil {
		return nil, nil, errors.New("dropmail: session expired (create a new mailbox)")
	}
	var out []mailboxSummary
	for _, m := range data.Session.Mails {
		if !dropmailMailAllowed(m.ToAddr, m.ToAddrOrig, box.Address) {
			continue
		}
		from := m.HeaderFrom
		if strings.TrimSpace(from) == "" {
			from = m.FromAddr
		}
		out = append(out, mailboxSummary{ID: m.ID, From: from, Subject: m.HeaderSubject, ReceivedAt: m.ReceivedAt, Size: m.RawSize})
	}
	var exp *time.Time
	if t, err := time.Parse(time.RFC3339, data.Session.ExpiresAt); err == nil {
		exp = &t
	}
	return out, exp, nil
}

func dropmailMailAllowed(toAddr, toAddrOrig, address string) bool {
	if strings.EqualFold(strings.TrimSpace(toAddr), address) || strings.EqualFold(strings.TrimSpace(toAddrOrig), address) {
		return true
	}
	// Some payloads are empty (e.g. Bcc deliveries); do not hide them when the
	// session only ever had this one address.
	return strings.TrimSpace(toAddr) == "" && strings.TrimSpace(toAddrOrig) == ""
}

func (dropmailMailboxProvider) Read(ctx context.Context, _ testMailboxConfig, box *db.TestMailbox, messageID string) (*mailboxMessage, error) {
	st, err := dropmailStateOf(box)
	if err != nil {
		return nil, err
	}
	const query = `query($id: ID!) { session(id: $id) { id mails { id receivedAt fromAddr toAddr toAddrOrig headerFrom headerSubject rawSize text html attachments { name mime } } } }`
	var data struct {
		Session *struct {
			Mails []struct {
				ID            string  `json:"id"`
				ReceivedAt    string  `json:"receivedAt"`
				FromAddr      string  `json:"fromAddr"`
				ToAddr        string  `json:"toAddr"`
				ToAddrOrig    string  `json:"toAddrOrig"`
				HeaderFrom    string  `json:"headerFrom"`
				HeaderSubject string  `json:"headerSubject"`
				Text          *string `json:"text"`
				HTML          *string `json:"html"`
				Attachments   []struct {
					Name string `json:"name"`
					Mime string `json:"mime"`
				} `json:"attachments"`
			} `json:"mails"`
		} `json:"session"`
	}
	if err := mailboxGraphQL(ctx, dropmailGraphQLEndpoint(st.Token), nil, query, map[string]any{"id": st.SessionID}, &data); err != nil {
		return nil, err
	}
	if data.Session == nil {
		return nil, errors.New("dropmail: session expired (create a new mailbox)")
	}
	for _, m := range data.Session.Mails {
		if m.ID != messageID {
			continue
		}
		if !dropmailMailAllowed(m.ToAddr, m.ToAddrOrig, box.Address) {
			continue
		}
		from := m.HeaderFrom
		if strings.TrimSpace(from) == "" {
			from = m.FromAddr
		}
		msg := &mailboxMessage{From: from, Subject: m.HeaderSubject, ReceivedAt: m.ReceivedAt}
		if m.Text != nil {
			msg.Text = *m.Text
		}
		if m.HTML != nil {
			msg.HTML = *m.HTML
		}
		for _, a := range m.Attachments {
			name := strings.TrimSpace(a.Name)
			if name == "" {
				name = "(unnamed)"
			}
			msg.Attachments = append(msg.Attachments, fmt.Sprintf("%s (%s)", name, a.Mime))
		}
		return msg, nil
	}
	return nil, errors.New("dropmail: message not found in this mailbox")
}

// ----------------------------------------------------------- Guerrilla ----

type guerrillaMailboxProvider struct{}

type guerrillaState struct {
	SIDToken  string `json:"sid_token"`
	Timestamp int64  `json:"email_timestamp,omitempty"`
}

func (guerrillaMailboxProvider) Name() string { return mailboxProviderGuerrilla }

func guerrillaGet(ctx context.Context, params url.Values) ([]byte, error) {
	u := guerrillaBaseURL + "?" + params.Encode()
	body, status, err := mailboxHTTPDo(ctx, http.MethodGet, u, nil, nil)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("guerrilla: HTTP %d", status)
	}
	return body, nil
}

func (guerrillaMailboxProvider) Create(ctx context.Context, _ testMailboxConfig, _ int64) (string, string, *time.Time, error) {
	q := url.Values{"f": {"get_email_address"}, "lang": {"en"}, "agent": {"suncrow"}}
	body, err := guerrillaGet(ctx, q)
	if err != nil {
		return "", "", nil, err
	}
	var r struct {
		EmailAddr string `json:"email_addr"`
		Timestamp int64  `json:"email_timestamp"`
		SIDToken  string `json:"sid_token"`
	}
	if err := json.Unmarshal(body, &r); err != nil || r.EmailAddr == "" || r.SIDToken == "" {
		return "", "", nil, errors.New("guerrilla: no address returned")
	}
	state, _ := json.Marshal(guerrillaState{SIDToken: r.SIDToken, Timestamp: r.Timestamp})
	var exp *time.Time
	if r.Timestamp > 0 {
		t := time.Unix(r.Timestamp+3600, 0)
		exp = &t
	}
	return r.EmailAddr, string(state), exp, nil
}

func guerrillaStateOf(box *db.TestMailbox) (guerrillaState, error) {
	var st guerrillaState
	if err := json.Unmarshal([]byte(box.State), &st); err != nil || st.SIDToken == "" {
		return guerrillaState{}, errors.New("guerrilla: mailbox session state is missing")
	}
	return st, nil
}

func (guerrillaMailboxProvider) List(ctx context.Context, _ testMailboxConfig, box *db.TestMailbox) ([]mailboxSummary, *time.Time, error) {
	st, err := guerrillaStateOf(box)
	if err != nil {
		return nil, nil, err
	}
	q := url.Values{"f": {"get_email_list"}, "offset": {"0"}, "sid_token": {st.SIDToken}}
	body, err := guerrillaGet(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	var r struct {
		List []struct {
			MailID        int64  `json:"mail_id"`
			MailFrom      string `json:"mail_from"`
			MailSubject   string `json:"mail_subject"`
			MailTimestamp int64  `json:"mail_timestamp"`
			MailDate      string `json:"mail_date"`
		} `json:"list"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, nil, fmt.Errorf("guerrilla: decode response: %w", err)
	}
	if r.Error != "" {
		return nil, nil, fmt.Errorf("guerrilla: %s", r.Error)
	}
	out := make([]mailboxSummary, 0, len(r.List))
	for _, m := range r.List {
		if strings.EqualFold(strings.TrimSpace(m.MailFrom), "no-reply@guerrillamail.com") {
			continue
		}
		s := mailboxSummary{ID: strconv.FormatInt(m.MailID, 10), From: m.MailFrom, Subject: m.MailSubject, ReceivedAt: m.MailDate}
		if m.MailTimestamp > 0 {
			s.ReceivedAt = time.Unix(m.MailTimestamp, 0).UTC().Format(time.RFC3339)
		}
		out = append(out, s)
	}
	return out, nil, nil
}

func (guerrillaMailboxProvider) Read(ctx context.Context, _ testMailboxConfig, box *db.TestMailbox, messageID string) (*mailboxMessage, error) {
	st, err := guerrillaStateOf(box)
	if err != nil {
		return nil, err
	}
	if _, err := strconv.ParseInt(strings.TrimSpace(messageID), 10, 64); err != nil {
		return nil, errors.New("guerrilla: message_id must be a numeric id from mailbox_list")
	}
	q := url.Values{"f": {"fetch_email"}, "email_id": {strings.TrimSpace(messageID)}, "sid_token": {st.SIDToken}}
	body, err := guerrillaGet(ctx, q)
	if err != nil {
		return nil, err
	}
	var r struct {
		MailID        int64  `json:"mail_id"`
		MailFrom      string `json:"mail_from"`
		MailSubject   string `json:"mail_subject"`
		MailBody      string `json:"mail_body"`
		ContentType   string `json:"content_type"`
		MailTimestamp int64  `json:"mail_timestamp"`
		Error         string `json:"error"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, fmt.Errorf("guerrilla: decode response: %w", err)
	}
	if r.Error != "" {
		return nil, fmt.Errorf("guerrilla: %s", r.Error)
	}
	if r.MailID == 0 && r.MailBody == "" {
		return nil, errors.New("guerrilla: message not found")
	}
	msg := &mailboxMessage{From: r.MailFrom, Subject: r.MailSubject, Text: r.MailBody}
	if r.MailTimestamp > 0 {
		msg.ReceivedAt = time.Unix(r.MailTimestamp, 0).UTC().Format(time.RFC3339)
	}
	if strings.Contains(strings.ToLower(r.ContentType), "html") {
		msg.HTML = r.MailBody
		msg.Text = ""
	}
	return msg, nil
}

// ------------------------------------------------------------ Maildrop ----

type maildropMailboxProvider struct{}

func (maildropMailboxProvider) Name() string { return mailboxProviderMaildrop }

func (maildropMailboxProvider) Create(_ context.Context, _ testMailboxConfig, _ int64) (string, string, *time.Time, error) {
	tok, err := randomMailboxToken(12)
	if err != nil {
		return "", "", nil, err
	}
	exp := time.Now().Add(24 * time.Hour)
	return "s" + tok + maildropAddressTail, "", &exp, nil
}

func maildropLocalPart(address string) (string, bool) {
	if !strings.HasSuffix(strings.ToLower(strings.TrimSpace(address)), maildropAddressTail) {
		return "", false
	}
	local := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(address)), maildropAddressTail)
	if local == "" {
		return "", false
	}
	return local, true
}

func (maildropMailboxProvider) List(ctx context.Context, _ testMailboxConfig, box *db.TestMailbox) ([]mailboxSummary, *time.Time, error) {
	local, ok := maildropLocalPart(box.Address)
	if !ok {
		return nil, nil, errors.New("maildrop: address is not a maildrop.cc mailbox")
	}
	const query = `query($mailbox: String!) { inbox(mailbox: $mailbox) { id headerfrom subject date mailfrom } }`
	var data struct {
		Inbox []struct {
			ID         string `json:"id"`
			HeaderFrom string `json:"headerfrom"`
			Subject    string `json:"subject"`
			Date       string `json:"date"`
			MailFrom   string `json:"mailfrom"`
		} `json:"inbox"`
	}
	if err := mailboxGraphQL(ctx, maildropGraphQLURL, nil, query, map[string]any{"mailbox": local}, &data); err != nil {
		return nil, nil, err
	}
	out := make([]mailboxSummary, 0, len(data.Inbox))
	for _, m := range data.Inbox {
		from := m.HeaderFrom
		if strings.TrimSpace(from) == "" {
			from = m.MailFrom
		}
		out = append(out, mailboxSummary{ID: m.ID, From: from, Subject: m.Subject, ReceivedAt: m.Date})
	}
	return out, nil, nil
}

func (maildropMailboxProvider) Read(ctx context.Context, _ testMailboxConfig, box *db.TestMailbox, messageID string) (*mailboxMessage, error) {
	local, ok := maildropLocalPart(box.Address)
	if !ok {
		return nil, errors.New("maildrop: address is not a maildrop.cc mailbox")
	}
	const query = `query($mailbox: String!, $id: String!) { message(mailbox: $mailbox, id: $id) { id headerfrom subject date data html } }`
	var data struct {
		Message *struct {
			ID         string `json:"id"`
			HeaderFrom string `json:"headerfrom"`
			Subject    string `json:"subject"`
			Date       string `json:"date"`
			Data       string `json:"data"`
			HTML       string `json:"html"`
		} `json:"message"`
	}
	vars := map[string]any{"mailbox": local, "id": messageID}
	if err := mailboxGraphQL(ctx, maildropGraphQLURL, nil, query, vars, &data); err != nil {
		return nil, err
	}
	if data.Message == nil {
		return nil, errors.New("maildrop: message not found in this mailbox")
	}
	m := data.Message
	return &mailboxMessage{From: m.HeaderFrom, Subject: m.Subject, ReceivedAt: m.Date, Text: m.Data, HTML: m.HTML}, nil
}
