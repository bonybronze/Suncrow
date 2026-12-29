package server

import (
	"context"
	"errors"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestCachedJSONReadCoalescesConcurrentMisses(t *testing.T) {
	s := &Server{m: &Manager{}}
	q := url.Values{"type": {"subdomain"}}
	var loads atomic.Int64
	started := make(chan struct{})
	release := make(chan struct{})
	loader := func(context.Context) (any, error) {
		if loads.Add(1) == 1 {
			close(started)
		}
		<-release
		return "value", nil
	}
	const n = 8
	var wg sync.WaitGroup
	results := make([]any, n)
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], errs[i] = s.cachedJSONRead(context.Background(), nil, "test", q, time.Minute, loader)
		}(i)
	}
	<-started
	close(release)
	wg.Wait()
	if got := loads.Load(); got != 1 {
		t.Fatalf("loader ran %d times for one key, want 1", got)
	}
	for i := range results {
		if errs[i] != nil || results[i] != "value" {
			t.Fatalf("caller %d got (%v, %v), want (value, nil)", i, results[i], errs[i])
		}
	}
	got, err := s.cachedJSONRead(context.Background(), nil, "test", q, time.Minute, loader)
	if err != nil || got != "value" || loads.Load() != 1 {
		t.Fatalf("cache hit got (%v, %v), loads=%d", got, err, loads.Load())
	}
}

func TestCachedJSONReadDoesNotCacheErrors(t *testing.T) {
	s := &Server{m: &Manager{}}
	var calls atomic.Int64
	boom := errors.New("boom")
	load := func(context.Context) (any, error) {
		if calls.Add(1) == 1 {
			return nil, boom
		}
		return "ok", nil
	}
	q := url.Values{"a": {"1"}}
	if _, err := s.cachedJSONRead(context.Background(), nil, "err", q, time.Minute, load); !errors.Is(err, boom) {
		t.Fatalf("first call error = %v, want boom", err)
	}
	got, err := s.cachedJSONRead(context.Background(), nil, "err", q, time.Minute, load)
	if err != nil || got != "ok" || calls.Load() != 2 {
		t.Fatalf("retry got (%v, %v), calls=%d", got, err, calls.Load())
	}
}
