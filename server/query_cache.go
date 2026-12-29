package server

import (
	"context"
	"fmt"
	"net/url"
	"time"
)

type queryCacheEntry struct {
	expires time.Time
	value   any
}

// cachedJSONRead is kept in a small, explicit wrapper so cache keys always
// contain the global data version and the caller's permission subject.
func (s *Server) cachedJSONRead(
	ctx context.Context,
	principal *Principal,
	namespace string,
	query url.Values,
	ttl time.Duration,
	load func(context.Context) (any, error),
) (any, error) {
	identity := "anonymous"
	if principal != nil && principal.User != nil {
		identity = fmt.Sprintf("%d:%s", principal.User.ID, principal.User.Role)
	}
	var version int64
	if s.m != nil && s.m.pg != nil {
		value, err := s.m.pg.CurrentDataVersion(ctx)
		if err != nil {
			return load(ctx)
		}
		version = value
	}
	key := fmt.Sprintf("%s|v%d|%s|%s", namespace, version, identity, query.Encode())
	now := time.Now()
	s.readCacheMu.Lock()
	if entry, ok := s.readCache[key]; ok && entry.expires.After(now) {
		s.readCacheMu.Unlock()
		return entry.value, nil
	}
	if len(s.readCache) > 1024 {
		for itemKey, entry := range s.readCache {
			if !entry.expires.After(now) {
				delete(s.readCache, itemKey)
			}
		}
		// Caller-controlled query strings (for example the asset type facet)
		// can mint unbounded keys inside one TTL window; reset instead of
		// growing without limit. Dropping warm entries is only a perf cost.
		if len(s.readCache) > 1024 {
			s.readCache = make(map[string]queryCacheEntry)
		}
	}
	s.readCacheMu.Unlock()
	// Collapse concurrent misses for the same key into one loader run. The
	// shared load is detached from the first caller's cancellation (bounded by
	// a short timeout) so a dropped tab does not fail every other waiter.
	flight := s.readCacheFlight.DoChan(key, func() (any, error) {
		s.readCacheMu.Lock()
		if entry, ok := s.readCache[key]; ok && entry.expires.After(time.Now()) {
			s.readCacheMu.Unlock()
			return entry.value, nil
		}
		s.readCacheMu.Unlock()
		flightCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		value, err := load(flightCtx)
		if err != nil {
			return nil, err
		}
		s.readCacheMu.Lock()
		if s.readCache == nil {
			s.readCache = map[string]queryCacheEntry{}
		}
		s.readCache[key] = queryCacheEntry{expires: time.Now().Add(ttl), value: value}
		s.readCacheMu.Unlock()
		return value, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-flight:
		if result.Err != nil {
			return nil, result.Err
		}
		return result.Val, nil
	}
}
