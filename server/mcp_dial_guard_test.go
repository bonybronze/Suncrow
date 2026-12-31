package server

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/LCUstiEcho/suncrow/db"
)

func testBrowserMCP() *db.MCPServer {
	args, _ := json.Marshal([]string{"--headless"})
	return &db.MCPServer{Name: "browser", Transport: "stdio", Command: "playwright-mcp", Args: args}
}

func TestResolveMCPDialRequiredSkipsOrdinaryStdio(t *testing.T) {
	m := &db.MCPServer{Name: "local-tool", Transport: "stdio", Command: "local-mcp"}
	called := false
	dial, shared, _, skip := resolveMCPDialTarget(context.Background(), m, false, true, func() (*db.MCPServer, bool, func()) {
		called = true
		return m, false, nil
	})
	if dial != nil || shared || called || !strings.Contains(skip, "panel never runs local agent subprocesses") {
		t.Fatalf("dial=%v shared=%v prepareCalled=%v skip=%q", dial, shared, called, skip)
	}
}

func TestResolveMCPDialRequiredAllowsPreparedSharedBrowser(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:8788")
	m := testBrowserMCP()
	prepared := *m
	prepared.Command = "shared-playwright-mcp"
	revokeCalled := false
	revoke := func() { revokeCalled = true }
	dial, shared, gotRevoke, skip := resolveMCPDialTarget(context.Background(), m, true, true, func() (*db.MCPServer, bool, func()) {
		return &prepared, true, revoke
	})
	if skip != "" || !shared || dial != &prepared || gotRevoke == nil {
		t.Fatalf("dial=%v shared=%v hasRevoke=%v skip=%q", dial, shared, gotRevoke != nil, skip)
	}
	gotRevoke()
	if !revokeCalled {
		t.Fatal("shared browser revoke was not returned")
	}
}

func TestResolveMCPDialRequiredRefusesPrivateBrowserFallback(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:8788")
	m := testBrowserMCP()
	dial, shared, revoke, skip := resolveMCPDialTarget(context.Background(), m, true, true, func() (*db.MCPServer, bool, func()) {
		return m, false, nil
	})
	if dial != nil || shared || revoke != nil || !strings.Contains(skip, "forbids the private stdio fallback") {
		t.Fatalf("dial=%v shared=%v hasRevoke=%v skip=%q", dial, shared, revoke != nil, skip)
	}
}

func TestResolveMCPDialNonRequiredKeepsPrivateFallback(t *testing.T) {
	m := testBrowserMCP()
	dial, shared, revoke, skip := resolveMCPDialTarget(context.Background(), m, true, false, func() (*db.MCPServer, bool, func()) {
		return m, false, nil
	})
	if dial != m || shared || revoke != nil || skip != "" {
		t.Fatalf("dial=%v shared=%v hasRevoke=%v skip=%q", dial, shared, revoke != nil, skip)
	}
}
