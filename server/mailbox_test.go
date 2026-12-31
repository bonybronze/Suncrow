package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/LCUstiEcho/suncrow/db"
)

type fakeTestMailboxProvider struct {
	name   string
	create func(context.Context, testMailboxConfig, int64) (string, string, *time.Time, error)
	list   func(context.Context, testMailboxConfig, *db.TestMailbox) ([]mailboxSummary, *time.Time, error)
	read   func(context.Context, testMailboxConfig, *db.TestMailbox, string) (*mailboxMessage, error)
}

func (f fakeTestMailboxProvider) Name() string { return f.name }

func (f fakeTestMailboxProvider) Create(ctx context.Context, cfg testMailboxConfig, taskID int64) (string, string, *time.Time, error) {
	if f.create == nil {
		return "", "", nil, errors.New("create not configured")
	}
	return f.create(ctx, cfg, taskID)
}

func (f fakeTestMailboxProvider) List(ctx context.Context, cfg testMailboxConfig, box *db.TestMailbox) ([]mailboxSummary, *time.Time, error) {
	if f.list == nil {
		return nil, nil, errors.New("list not configured")
	}
	return f.list(ctx, cfg, box)
}

func (f fakeTestMailboxProvider) Read(ctx context.Context, cfg testMailboxConfig, box *db.TestMailbox, messageID string) (*mailboxMessage, error) {
	if f.read == nil {
		return nil, errors.New("read not configured")
	}
	return f.read(ctx, cfg, box, messageID)
}

func restoreMailboxTestSetting(t *testing.T, pg *db.DB, key string) {
	t.Helper()
	prev, ok, err := pg.GetSetting(key)
	if err != nil {
		t.Fatalf("read setting %s: %v", key, err)
	}
	t.Cleanup(func() {
		if ok {
			_ = pg.SetSetting(key, prev)
			return
		}
		_, _ = pg.Exec(`DELETE FROM settings WHERE key=$1`, key)
	})
}

func clearMailboxTestSettings(t *testing.T, pg *db.DB) {
	t.Helper()
	for _, key := range testMailboxSettingKeys() {
		restoreMailboxTestSetting(t, pg, key)
		if _, err := pg.Exec(`DELETE FROM settings WHERE key=$1`, key); err != nil {
			t.Fatalf("clear setting %s: %v", key, err)
		}
	}
}

func TestCreateTestMailboxFallsBackAndCoolsFailedProvider(t *testing.T) {
	pg := openToolsPG(t)
	clearMailboxTestSettings(t, pg)
	if err := pg.SetSetting(settingTestMailboxProviders, `["dropmail","guerrilla","maildrop"]`); err != nil {
		t.Fatal(err)
	}
	const taskID int64 = 990001
	cleanup := func() {
		_, _ = pg.Exec(`DELETE FROM test_mailboxes WHERE task_id=$1`, taskID)
	}
	cleanup()
	t.Cleanup(cleanup)

	s := &Server{m: &Manager{pg: pg}}
	var dropmailCalls, guerrillaCalls, maildropCalls int
	s.mailbox.providers = map[string]testMailboxProvider{
		mailboxProviderDropmail: fakeTestMailboxProvider{
			name: mailboxProviderDropmail,
			create: func(context.Context, testMailboxConfig, int64) (string, string, *time.Time, error) {
				dropmailCalls++
				return "", "", nil, errors.New("token endpoint unavailable")
			},
		},
		mailboxProviderGuerrilla: fakeTestMailboxProvider{
			name: mailboxProviderGuerrilla,
			create: func(context.Context, testMailboxConfig, int64) (string, string, *time.Time, error) {
				guerrillaCalls++
				expires := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
				return "fallback@guerrilla.test", `{"sid_token":"test-sid"}`, &expires, nil
			},
		},
		mailboxProviderMaildrop: fakeTestMailboxProvider{
			name: mailboxProviderMaildrop,
			create: func(context.Context, testMailboxConfig, int64) (string, string, *time.Time, error) {
				maildropCalls++
				return "last@maildrop.test", "", nil, nil
			},
		},
	}

	first, err := s.createTestMailbox(context.Background(), taskID, "signup alice")
	if err != nil {
		t.Fatalf("first create: %v", err)
	}
	if first.Provider != mailboxProviderGuerrilla || first.Address != "fallback@guerrilla.test" {
		t.Fatalf("fallback result = %+v", first)
	}
	if dropmailCalls != 1 || guerrillaCalls != 1 || maildropCalls != 0 {
		t.Fatalf("calls after fallback: dropmail=%d guerrilla=%d maildrop=%d", dropmailCalls, guerrillaCalls, maildropCalls)
	}
	boxID, _ := parseMailboxIDString(first.MailboxID)
	box, err := pg.GetTestMailbox(context.Background(), boxID)
	if err != nil || box == nil {
		t.Fatalf("read stored mailbox: box=%v err=%v", box, err)
	}
	if box.TaskID != taskID || box.Provider != mailboxProviderGuerrilla || box.State != `{"sid_token":"test-sid"}` {
		t.Fatalf("stored mailbox = %+v", box)
	}

	second, err := s.createTestMailbox(context.Background(), taskID, "signup bob")
	if err != nil {
		t.Fatalf("second create: %v", err)
	}
	if second.Provider != mailboxProviderGuerrilla || dropmailCalls != 1 || guerrillaCalls != 2 || maildropCalls != 0 {
		t.Fatalf("cooled provider was retried before healthy provider: calls dropmail=%d guerrilla=%d maildrop=%d", dropmailCalls, guerrillaCalls, maildropCalls)
	}
}

func parseMailboxIDString(raw string) (int64, error) {
	var id int64
	_, err := fmt.Sscan(raw, &id)
	return id, err
}

func TestMailboxProviderCooldownMovesFailureToTail(t *testing.T) {
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	rt := mailboxRuntime{
		now:      func() time.Time { return now },
		failures: map[string]time.Time{mailboxProviderDropmail: now},
	}
	names := []string{mailboxProviderIMAP, mailboxProviderDropmail, mailboxProviderGuerrilla, mailboxProviderMaildrop}
	got := rt.ordered(names)
	want := []string{mailboxProviderIMAP, mailboxProviderGuerrilla, mailboxProviderMaildrop, mailboxProviderDropmail}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ordered during cooldown = %v, want %v", got, want)
	}
	now = now.Add(mailboxProviderCooldown)
	got = rt.ordered(names)
	if strings.Join(got, ",") != strings.Join(names, ",") {
		t.Fatalf("ordered after cooldown = %v, want %v", got, names)
	}
}

func TestMailboxOwnershipAndExpiryAreCheckedBeforeProvider(t *testing.T) {
	pg := openToolsPG(t)
	clearMailboxTestSettings(t, pg)
	if err := pg.SetSetting(settingTestMailboxProviders, `["maildrop"]`); err != nil {
		t.Fatal(err)
	}
	const taskID int64 = 990002
	cleanup := func() {
		_, _ = pg.Exec(`DELETE FROM test_mailboxes WHERE task_id=$1`, taskID)
	}
	cleanup()
	t.Cleanup(cleanup)

	future := time.Now().Add(time.Hour)
	box, err := pg.CreateTestMailbox(context.Background(), taskID, mailboxProviderMaildrop, "sabc@maildrop.cc", "", &future)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{m: &Manager{pg: pg}}
	listCalls := 0
	s.mailbox.providers = map[string]testMailboxProvider{
		mailboxProviderMaildrop: fakeTestMailboxProvider{
			name: mailboxProviderMaildrop,
			list: func(context.Context, testMailboxConfig, *db.TestMailbox) ([]mailboxSummary, *time.Time, error) {
				listCalls++
				return []mailboxSummary{}, nil, nil
			},
		},
	}
	if _, err := s.listTestMailbox(context.Background(), taskID+1, box.ID, 0, "", "", 10); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("cross-task list error = %v, want not found", err)
	}
	if listCalls != 0 {
		t.Fatalf("provider called %d time(s) for another task's mailbox", listCalls)
	}

	past := time.Now().Add(-time.Minute)
	expired, err := pg.CreateTestMailbox(context.Background(), taskID, mailboxProviderMaildrop, "sexpired@maildrop.cc", "", &past)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.listTestMailbox(context.Background(), taskID, expired.ID, 0, "", "", 10); err == nil || !strings.Contains(err.Error(), "expired") {
		t.Fatalf("expired list error = %v, want expired", err)
	}
	if listCalls != 0 {
		t.Fatalf("provider called %d time(s) for an expired mailbox", listCalls)
	}
	if _, err := s.listTestMailbox(context.Background(), taskID, box.ID, 0, "", "", 10); err != nil {
		t.Fatalf("owner list: %v", err)
	}
	if listCalls != 1 {
		t.Fatalf("provider calls = %d, want 1", listCalls)
	}
}

func TestTestMailboxToolsAreHiddenUntilUsableProviderIsConfigured(t *testing.T) {
	pg := openToolsPG(t)
	clearMailboxTestSettings(t, pg)
	s := &Server{m: &Manager{pg: pg}}
	if got := s.mailboxTools(); len(got) != 0 {
		t.Fatalf("unconfigured mailbox tools = %d, want 0", len(got))
	}
	if err := pg.SetSetting(settingTestMailboxProviders, `["imap"]`); err != nil {
		t.Fatal(err)
	}
	if got := s.mailboxTools(); len(got) != 0 {
		t.Fatalf("incomplete IMAP tools = %d, want 0", len(got))
	}
	if err := pg.SetSetting(settingTestMailboxProviders, `["dropmail"]`); err != nil {
		t.Fatal(err)
	}
	got := s.mailboxTools()
	if len(got) != 3 {
		t.Fatalf("enabled mailbox tools = %d, want 3", len(got))
	}
}

func TestTestMailboxSettingsKeepPasswordWriteOnly(t *testing.T) {
	pg := openToolsPG(t)
	clearMailboxTestSettings(t, pg)
	for key, value := range map[string]string{
		settingTestMailboxProviders:  `["imap","dropmail"]`,
		settingTestMailboxIMAPDomain: "t.example.test",
		settingTestMailboxIMAPHost:   "imap.example.test",
		settingTestMailboxIMAPPort:   "993",
		settingTestMailboxIMAPTLS:    "tls",
		settingTestMailboxIMAPUser:   "catchall@example.test",
		settingTestMailboxIMAPPass:   "mailbox-secret-password",
		settingTestMailboxIMAPFolder: "INBOX",
	} {
		if err := pg.SetSetting(key, value); err != nil {
			t.Fatalf("set %s: %v", key, err)
		}
	}
	cfg, err := (&Server{m: &Manager{pg: pg}}).loadTestMailboxConfig(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.IMAP.Password != "mailbox-secret-password" {
		t.Fatalf("loaded password = %q", cfg.IMAP.Password)
	}
	payload := testMailboxSettingsPayload(cfg)
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "mailbox-secret-password") {
		t.Fatalf("settings payload leaked the password: %s", raw)
	}
	if !payload.IMAP.PasswordSet || strings.Join(payload.Available, ",") != "imap,dropmail" {
		t.Fatalf("settings payload = %+v", payload)
	}
}

func TestMailboxContentViewStripsActiveHTMLAndExtractsData(t *testing.T) {
	msg := &mailboxMessage{
		Text: "",
		HTML: `<html><head><title>hidden</title><style>.x{background:url(http://tracker.invalid/x)}</style></head>
<body><script>alert("do not run")</script><p>Your code is <b>123456</b>.</p>
<a href="https://target.example.test/reset?token=abc&amp;step=2">Reset</a>
<a href="/relative/path">relative</a><img src="http://tracker.invalid/pixel"></body></html>`,
	}
	view := mailboxBuildContentView(msg)
	for _, blocked := range []string{"do not run", "background:url", "hidden"} {
		if strings.Contains(view.text, blocked) {
			t.Fatalf("sanitized text contains %q: %q", blocked, view.text)
		}
	}
	if !strings.Contains(view.text, "123456") || !strings.Contains(view.text, "Reset") {
		t.Fatalf("sanitized text lost visible content: %q", view.text)
	}
	wantLink := "https://target.example.test/reset?token=abc&step=2"
	if len(view.links) != 1 || view.links[0] != wantLink {
		t.Fatalf("links = %v, want [%s]", view.links, wantLink)
	}
	hints := mailboxExtractCodeHints(view.text)
	if len(hints) == 0 || hints[0] != "123456" {
		t.Fatalf("code hints = %v, want 123456", hints)
	}
}

func TestMailboxTextPaginationPreservesUTF8(t *testing.T) {
	text := strings.Repeat("验证码：", 5000)
	first, next, truncated, err := mailboxPageText(text, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !truncated || next <= 0 || len(first) > mailboxPageBytes || !utf8.ValidString(first) {
		t.Fatalf("first page: len=%d next=%d truncated=%v valid=%v", len(first), next, truncated, utf8.ValidString(first))
	}
	var rebuilt strings.Builder
	rebuilt.WriteString(first)
	offset := next
	for {
		page, following, more, err := mailboxPageText(text, offset)
		if err != nil {
			t.Fatal(err)
		}
		rebuilt.WriteString(page)
		if !more {
			break
		}
		if following <= offset {
			t.Fatalf("pagination did not advance: %d -> %d", offset, following)
		}
		offset = following
	}
	if rebuilt.String() != text {
		t.Fatalf("pagination rebuilt %d bytes, want %d", rebuilt.Len(), len(text))
	}
	if _, _, _, err := mailboxPageText(text, 1); err == nil {
		t.Fatal("offset in the middle of a UTF-8 rune was accepted")
	}
}

func TestIMAPAddressIsolationUsesTaskNamespaceAndExactHeaderMatch(t *testing.T) {
	const domain = "t.example.test"
	if !imapAddressAllowed("t42-abc234@t.example.test", 42, domain) {
		t.Fatal("valid task address was rejected")
	}
	for _, address := range []string{
		"t43-abc234@t.example.test",
		"t42-abc234@t.example.test.evil",
		"xt42-abc234@t.example.test",
		"t42-ab@t.example.test",
	} {
		if imapAddressAllowed(address, 42, domain) {
			t.Fatalf("address %q passed task namespace validation", address)
		}
	}
	raw := []byte("Delivered-To: t42-abc234@t.example.test\r\nFrom: sender@example.test\r\n\r\nbody")
	if !imapHeaderMatchesAddress(raw, "t42-abc234@t.example.test") {
		t.Fatal("exact Delivered-To address was not recognized")
	}
	closeMatch := []byte("Delivered-To: xt42-abc234@t.example.test\r\nFrom: sender@example.test\r\n\r\nbody")
	if imapHeaderMatchesAddress(closeMatch, "t42-abc234@t.example.test") {
		t.Fatal("substring recipient was accepted as an exact match")
	}
}

func TestDropmailProviderCreatesSessionWithAFToken(t *testing.T) {
	original := dropmailBaseURL
	t.Cleanup(func() { dropmailBaseURL = original })
	expires := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/token/generate":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode token body: %v", err)
			}
			if body["type"] != "af" || body["lifetime"] != "1d" {
				t.Errorf("token body = %v", body)
			}
			_, _ = w.Write([]byte(`{"token":"af_test"}`))
		case "/api/graphql/af_test":
			var req map[string]json.RawMessage
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode GraphQL request: %v", err)
			}
			var query string
			_ = json.Unmarshal(req["query"], &query)
			if !strings.Contains(query, "introduceSession") {
				t.Errorf("unexpected GraphQL query: %s", query)
			}
			if _, present := req["variables"]; present {
				t.Errorf("DropMail create request must omit variables, got %s", req["variables"])
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"introduceSession": map[string]any{
					"id":        "session-1",
					"expiresAt": expires,
					"addresses": []map[string]string{{"address": "abc@dropmail.test"}},
				},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	dropmailBaseURL = srv.URL

	address, state, gotExpiry, err := (dropmailMailboxProvider{}).Create(context.Background(), testMailboxConfig{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if address != "abc@dropmail.test" || gotExpiry == nil || state == "" {
		t.Fatalf("create = address=%q expiry=%v state=%q", address, gotExpiry, state)
	}
	var decoded dropmailState
	if err := json.Unmarshal([]byte(state), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Token != "af_test" || decoded.SessionID != "session-1" {
		t.Fatalf("provider state = %+v", decoded)
	}
}

func TestGuerrillaProviderFiltersWelcomeMail(t *testing.T) {
	original := guerrillaBaseURL
	t.Cleanup(func() { guerrillaBaseURL = original })
	now := time.Now().Unix()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("f") {
		case "get_email_address":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"email_addr":      "abc@guerrillamailblock.com",
				"email_timestamp": now,
				"sid_token":       "sid-1",
			})
		case "get_email_list":
			if r.URL.Query().Get("sid_token") != "sid-1" {
				t.Errorf("sid_token = %q", r.URL.Query().Get("sid_token"))
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"list": []map[string]any{
				{"mail_id": 1, "mail_from": "no-reply@guerrillamail.com", "mail_subject": "Welcome"},
				{"mail_id": 2, "mail_from": "no-reply@target.test", "mail_subject": "Verify", "mail_timestamp": now},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	guerrillaBaseURL = srv.URL

	provider := guerrillaMailboxProvider{}
	address, state, _, err := provider.Create(context.Background(), testMailboxConfig{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	rows, _, err := provider.List(context.Background(), testMailboxConfig{}, &db.TestMailbox{
		Provider: mailboxProviderGuerrilla,
		Address:  address,
		State:    state,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != "2" || rows[0].Subject != "Verify" {
		t.Fatalf("guerrilla rows = %+v", rows)
	}
}

func TestMaildropProviderListsAndReadsMailbox(t *testing.T) {
	original := maildropGraphQLURL
	t.Cleanup(func() { maildropGraphQLURL = original })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode GraphQL request: %v", err)
			return
		}
		if req.Variables["mailbox"] != "sabc" {
			t.Errorf("mailbox variable = %v", req.Variables["mailbox"])
		}
		if strings.Contains(req.Query, "inbox(") {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"inbox": []map[string]string{{
					"id": "m1", "headerfrom": "sender@target.test", "subject": "Verify", "date": time.Now().UTC().Format(time.RFC3339),
				}},
			}})
			return
		}
		if strings.Contains(req.Query, "message(") {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"message": map[string]string{
					"id": "m1", "headerfrom": "sender@target.test", "subject": "Verify", "data": "Use code 654321",
				},
			}})
			return
		}
		t.Errorf("unexpected GraphQL query: %s", req.Query)
	}))
	defer srv.Close()
	maildropGraphQLURL = srv.URL

	provider := maildropMailboxProvider{}
	box := &db.TestMailbox{Provider: mailboxProviderMaildrop, Address: "sabc@maildrop.cc"}
	rows, _, err := provider.List(context.Background(), testMailboxConfig{}, box)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ID != "m1" || rows[0].Subject != "Verify" {
		t.Fatalf("maildrop rows = %+v", rows)
	}
	msg, err := provider.Read(context.Background(), testMailboxConfig{}, box, "m1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(msg.Text, "654321") {
		t.Fatalf("maildrop message = %+v", msg)
	}
}
