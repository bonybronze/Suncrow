package sandbox

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// defaultExecCacheTTL keeps a completed exec result long enough to cover a
	// worker link reconnect and the panel's retry of the same tool call.
	defaultExecCacheTTL = 15 * time.Minute
	// defaultExecCacheMaxEntries bounds the number of remembered calls per
	// runner process.
	defaultExecCacheMaxEntries = 1024
	// defaultExecCacheMaxBytes bounds output retained by the cache. A single
	// exec can produce ~2 MiB of stdout+stderr, so this is the real guard
	// against unbounded memory growth.
	defaultExecCacheMaxBytes = 32 << 20
)

// execCacheEntry is one in-flight or completed exec. done is closed exactly
// once; waiters block on it and then read resp/err, which are written before
// the close (the close/receive pair publishes them).
type execCacheEntry struct {
	key         string
	requestHash string
	done        chan struct{}
	resp        ExecResponse
	err         error
	completed   bool
	completedAt time.Time
	bytes       int64
}

// canonicalExecRequest is the subset of ExecRequest that decides what the
// runner executes. Lists are sorted so scope/deny order cannot change identity,
// and ExecID (the identity) and droppedScope (log-only) are excluded.
type canonicalExecRequest struct {
	Argv              []string          `json:"argv"`
	Workdir           string            `json:"workdir"`
	TimeoutMS         int               `json:"timeout_ms"`
	Env               map[string]string `json:"env,omitempty"`
	ScopeDomains      []string          `json:"scope_domains,omitempty"`
	ScopeCIDRs        []string          `json:"scope_cidrs,omitempty"`
	DenyDomains       []string          `json:"deny_domains,omitempty"`
	DenyCIDRs         []string          `json:"deny_cidrs,omitempty"`
	EgressProxyURL    string            `json:"egress_proxy_url,omitempty"`
	EgressSocks5URL   string            `json:"egress_socks5_url,omitempty"`
	EgressUpstreamNet string            `json:"egress_upstream_net,omitempty"`
	EgressBridgeAuth  bool              `json:"egress_bridge_auth,omitempty"`
}

func sortedCopy(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

// ExecRequestHash returns a stable digest of the fields that make an exec
// request distinct. The runner stores it with every deduplicated result and
// compares it on replay so a reused ExecID cannot return another command's
// output.
func ExecRequestHash(req ExecRequest) string {
	workdir := strings.TrimSpace(req.Workdir)
	if workdir == "" {
		workdir = "/workspace"
	} else {
		workdir = path.Clean(workdir)
	}
	timeout := req.TimeoutMS
	if timeout == 0 {
		timeout = DefaultTimeoutMS
	}
	c := canonicalExecRequest{
		Argv:              append([]string(nil), req.Argv...),
		Workdir:           workdir,
		TimeoutMS:         timeout,
		Env:               req.Env,
		ScopeDomains:      sortedCopy(req.ScopeDomains),
		ScopeCIDRs:        sortedCopy(req.ScopeCIDRs),
		DenyDomains:       sortedCopy(req.DenyDomains),
		DenyCIDRs:         sortedCopy(req.DenyCIDRs),
		EgressProxyURL:    req.EgressProxyURL,
		EgressSocks5URL:   req.EgressSocks5URL,
		EgressUpstreamNet: req.EgressUpstreamNet,
		EgressBridgeAuth:  req.EgressBridgeAuth,
	}
	raw, _ := json.Marshal(c)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// DeriveExecID binds a caller-supplied idempotency key to the request content:
// the same tool-use id with the same command yields the same runner key (a
// retry replays), while a provider that reuses tool-use ids for different
// commands yields distinct keys instead of colliding on one dedup entry.
func DeriveExecID(base string, req ExecRequest) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return ""
	}
	var prefix strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
			prefix.WriteRune(r)
		default:
			prefix.WriteByte('_')
		}
		if prefix.Len() >= 40 {
			break
		}
	}
	p := prefix.String()
	if p == "" || !(p[0] >= 'a' && p[0] <= 'z' || p[0] >= 'A' && p[0] <= 'Z' || p[0] >= '0' && p[0] <= '9') {
		p = "x" + p
	}
	sum := sha256.Sum256([]byte(base + "\x00" + ExecRequestHash(req)))
	return p + "-" + hex.EncodeToString(sum[:16])
}

// execResultCache deduplicates execs by task id and caller-supplied exec id,
// and remembers successful results for a bounded time. Failed execs are never
// cached: a runner failure means the command's completion is unknown, and the
// operator must be able to retry it.
type execResultCache struct {
	mu         sync.Mutex
	entries    map[string]*list.Element
	lru        *list.List
	ttl        time.Duration
	maxEntries int
	maxBytes   int64
	bytes      int64
}

func newExecResultCache(ttl time.Duration, maxEntries int, maxBytes int64) *execResultCache {
	if ttl <= 0 {
		ttl = defaultExecCacheTTL
	}
	if maxEntries <= 0 {
		maxEntries = defaultExecCacheMaxEntries
	}
	if maxBytes <= 0 {
		maxBytes = defaultExecCacheMaxBytes
	}
	return &execResultCache{
		entries:    make(map[string]*list.Element),
		lru:        list.New(),
		ttl:        ttl,
		maxEntries: maxEntries,
		maxBytes:   maxBytes,
	}
}

func execCacheKey(taskID, execID string) string {
	if execID == "" {
		return ""
	}
	return taskID + "\x00" + execID
}

// begin returns the entry for key. When leader is false the caller must not
// execute the command; it should return entry.resp, or err if non-nil. An
// existing entry whose requestHash differs returns ErrExecConflict instead of
// waiting for or replaying another command's result.
func (c *execResultCache) begin(ctx context.Context, key, requestHash string) (entry *execCacheEntry, leader bool, err error) {
	if c == nil || key == "" {
		return nil, true, nil
	}
	c.mu.Lock()
	c.evictLocked(time.Now())
	if el, ok := c.entries[key]; ok {
		e := el.Value.(*execCacheEntry)
		if e.requestHash != requestHash {
			c.mu.Unlock()
			return nil, false, fmt.Errorf("%w: exec_id already used for a different request", ErrExecConflict)
		}
		if e.completed {
			resp := e.resp
			resp.Cached = true
			c.lru.MoveToFront(el)
			c.mu.Unlock()
			return &execCacheEntry{key: key, requestHash: requestHash, resp: resp, completed: true}, false, nil
		}
		done := e.done
		c.mu.Unlock()
		select {
		case <-done:
			if e.err != nil {
				return nil, false, e.err
			}
			resp := e.resp
			resp.Cached = true
			return &execCacheEntry{key: key, requestHash: requestHash, resp: resp, completed: true}, false, nil
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	e := &execCacheEntry{key: key, requestHash: requestHash, done: make(chan struct{})}
	c.entries[key] = c.lru.PushFront(e)
	c.mu.Unlock()
	return e, true, nil
}

// complete publishes the result. err != nil removes the entry so later calls
// execute again instead of replaying an unknown outcome.
func (c *execResultCache) complete(e *execCacheEntry, resp ExecResponse, err error) {
	if c == nil || e == nil {
		return
	}
	c.mu.Lock()
	e.err = err
	if err == nil {
		e.resp = resp
		e.completed = true
		e.completedAt = time.Now()
		e.bytes = int64(len(resp.Stdout)+len(resp.Stderr)) + 256
		c.bytes += e.bytes
	} else if el, ok := c.entries[e.key]; ok && el.Value == e {
		c.removeLocked(el)
	}
	c.evictLocked(time.Now())
	close(e.done)
	c.mu.Unlock()
}

func (c *execResultCache) removeLocked(el *list.Element) {
	e := el.Value.(*execCacheEntry)
	if c.entries[e.key] == el {
		delete(c.entries, e.key)
	}
	c.bytes -= e.bytes
	if c.bytes < 0 {
		c.bytes = 0
	}
	c.lru.Remove(el)
}

func (c *execResultCache) dropTask(taskID string) {
	if c == nil {
		return
	}
	prefix := taskID + "\x00"
	c.mu.Lock()
	defer c.mu.Unlock()
	for el := c.lru.Back(); el != nil; {
		prev := el.Prev()
		if strings.HasPrefix(el.Value.(*execCacheEntry).key, prefix) {
			c.removeLocked(el)
		}
		el = prev
	}
}

// evictLocked drops expired completed entries, then evicts least-recently-used
// completed entries until both limits hold. In-flight entries are never
// evicted.
func (c *execResultCache) evictLocked(now time.Time) {
	for el := c.lru.Back(); el != nil; {
		prev := el.Prev()
		e := el.Value.(*execCacheEntry)
		if e.completed && now.Sub(e.completedAt) >= c.ttl {
			c.removeLocked(el)
		}
		el = prev
	}
	for c.lru.Len() > c.maxEntries || c.bytes > c.maxBytes {
		var victim *list.Element
		for el := c.lru.Back(); el != nil; el = el.Prev() {
			if el.Value.(*execCacheEntry).completed {
				victim = el
				break
			}
		}
		if victim == nil {
			return
		}
		c.removeLocked(victim)
	}
}
