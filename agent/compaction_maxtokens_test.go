package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Autumn-27/norma/llm"
)

// The compaction summary's output cap follows a larger profile cap, so thinking
// that counts against max_tokens leaves room for the summary itself.
func TestCompactorCompressMaxTokensFollowsLargerProfileCap(t *testing.T) {
	cases := []struct {
		name     string
		profile  func() int
		wantCaps float64
	}{
		{"no resolver", nil, 8192},
		{"profile sets no cap", func() int { return 0 }, 8192},
		{"smaller profile cap", func() int { return 1000 }, 8192},
		{"larger profile cap", func() int { return 12000 }, 12000},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var (
				mu  sync.Mutex
				got any
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				var m map[string]any
				_ = json.Unmarshal(raw, &m)
				mu.Lock()
				got = m["max_tokens"]
				mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"msg_1","type":"message","role":"assistant","content":[{"type":"text","text":"Consolidated summary (#10,#11)."}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":6}}`))
			}))
			defer srv.Close()

			prov, err := llm.NewProvider(llm.Config{
				Format:  llm.FormatAnthropic,
				BaseURL: srv.URL,
				APIKey:  "test-key",
				Model:   "claude-sonnet-5-5",
			})
			if err != nil {
				t.Fatal(err)
			}

			c := NewCompactor(prov, "claude-sonnet-5-5")
			if tc.profile != nil {
				c.SetMaxTokens(tc.profile)
			}
			g, b, nodes := sampleCompactionInputs()
			if _, err := c.compress(context.Background(), g, b, nodes); err != nil {
				t.Fatal(err)
			}
			mu.Lock()
			defer mu.Unlock()
			if got != tc.wantCaps {
				t.Fatalf("max_tokens = %v, want %v", got, tc.wantCaps)
			}
		})
	}
}

type compactionStopProvider struct {
	llm.Provider
	stop string
}

func (p compactionStopProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	msg := llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("Partial summary")}}
	return msg, p.stop, llm.Usage{}, nil
}

func TestCompactorRejectsTruncatedSummary(t *testing.T) {
	for _, stop := range []string{"max_tokens", "length"} {
		t.Run(stop, func(t *testing.T) {
			c := NewCompactor(compactionStopProvider{stop: stop}, "test-model")
			g, b, nodes := sampleCompactionInputs()
			_, err := c.compress(context.Background(), g, b, nodes)
			if err == nil || !strings.Contains(err.Error(), "truncated") {
				t.Fatalf("compress error = %v, want truncation error", err)
			}
		})
	}
}

// scriptedCompactionProvider records every request's output cap and delegates
// the reply to handler, so tests can drive truncation and rejection sequences.
type scriptedCompactionProvider struct {
	llm.Provider
	mu      sync.Mutex
	caps    []int
	calls   int
	handler func(call int, req llm.CompletionRequest) (llm.Message, string, error)
}

func (p *scriptedCompactionProvider) Complete(_ context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.mu.Lock()
	call := p.calls
	p.calls++
	p.caps = append(p.caps, req.MaxTokens)
	p.mu.Unlock()
	msg, stop, err := p.handler(call, req)
	return msg, stop, llm.Usage{}, err
}

func (p *scriptedCompactionProvider) recordedCaps() []int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]int(nil), p.caps...)
}

func compactionSummaryMessage(text string) llm.Message {
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock(text)}}
}

// A reasoning model that exhausts the default cap while thinking must not fail
// the block: the compactor retries with a doubled output cap and succeeds.
func TestCompactorEscalatesOutputCapOnTruncatedSummary(t *testing.T) {
	for _, stop := range []string{"max_tokens", "length", "max_output_tokens"} {
		t.Run(stop, func(t *testing.T) {
			provider := &scriptedCompactionProvider{handler: func(call int, _ llm.CompletionRequest) (llm.Message, string, error) {
				if call == 0 {
					return compactionSummaryMessage(""), stop, nil
				}
				return compactionSummaryMessage("Consolidated summary (#10,#11)."), "end_turn", nil
			}}
			c := NewCompactor(provider, "test-model")
			g, b, nodes := sampleCompactionInputs()
			body, err := c.compress(context.Background(), g, b, nodes)
			if err != nil {
				t.Fatalf("compress error = %v, want nil after escalation", err)
			}
			if body != "Consolidated summary (#10,#11)." {
				t.Fatalf("body = %q", body)
			}
			caps := provider.recordedCaps()
			if len(caps) != 2 || caps[0] != 8192 || caps[1] != 16384 {
				t.Fatalf("output caps = %v, want [8192 16384]", caps)
			}
		})
	}
}

// The escalation ladder is bounded: a model that keeps truncating at the
// ceiling fails the block with an actionable error instead of looping.
func TestCompactorTruncationEscalationIsBounded(t *testing.T) {
	provider := &scriptedCompactionProvider{handler: func(_ int, _ llm.CompletionRequest) (llm.Message, string, error) {
		return compactionSummaryMessage("Partial"), "max_tokens", nil
	}}
	c := NewCompactor(provider, "test-model")
	g, b, nodes := sampleCompactionInputs()
	_, err := c.compress(context.Background(), g, b, nodes)
	if err == nil || !strings.Contains(err.Error(), "truncated") || !strings.Contains(err.Error(), "max_tokens=32768") {
		t.Fatalf("compress error = %v, want bounded truncation error mentioning max_tokens=32768", err)
	}
	caps := provider.recordedCaps()
	if len(caps) != 3 || caps[0] != 8192 || caps[1] != 16384 || caps[2] != 32768 {
		t.Fatalf("output caps = %v, want [8192 16384 32768]", caps)
	}
}

// A provider whose model cannot emit that many tokens rejects the explicit cap
// with a 400. The compactor retries once without a cap (server default), so the
// raised default does not regress profiles with a smaller output limit.
func TestCompactorFallsBackWhenProviderRejectsOutputCap(t *testing.T) {
	provider := &scriptedCompactionProvider{handler: func(_ int, req llm.CompletionRequest) (llm.Message, string, error) {
		if req.MaxTokens > 0 {
			return llm.Message{}, "", errors.New("openai: status 400: max_tokens is too large: 8192. This model supports at most 4096 completion tokens")
		}
		return compactionSummaryMessage("Consolidated summary (#10,#11)."), "end_turn", nil
	}}
	c := NewCompactor(provider, "test-model")
	g, b, nodes := sampleCompactionInputs()
	body, err := c.compress(context.Background(), g, b, nodes)
	if err != nil {
		t.Fatalf("compress error = %v, want nil after uncapped fallback", err)
	}
	if body != "Consolidated summary (#10,#11)." {
		t.Fatalf("body = %q", body)
	}
	caps := provider.recordedCaps()
	if len(caps) != 2 || caps[0] != 8192 || caps[1] != 0 {
		t.Fatalf("output caps = %v, want [8192 0]", caps)
	}
}

// Unrelated provider errors are not retried as cap rejections.
func TestCompactorDoesNotFallbackOnUnrelatedError(t *testing.T) {
	provider := &scriptedCompactionProvider{handler: func(_ int, _ llm.CompletionRequest) (llm.Message, string, error) {
		return llm.Message{}, "", errors.New("openai: status 429: rate limited")
	}}
	c := NewCompactor(provider, "test-model")
	g, b, nodes := sampleCompactionInputs()
	_, err := c.compress(context.Background(), g, b, nodes)
	if err == nil || !strings.Contains(err.Error(), "rate limited") {
		t.Fatalf("compress error = %v, want the provider error", err)
	}
	if caps := provider.recordedCaps(); len(caps) != 1 || caps[0] != 8192 {
		t.Fatalf("output caps = %v, want a single [8192] attempt", caps)
	}
}
