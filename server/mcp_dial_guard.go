package server

import (
	"context"
	"fmt"

	"github.com/LCUstiEcho/suncrow/db"
)

type sharedBrowserDialFunc func() (*db.MCPServer, bool, func())

// resolveMCPDialTarget centralizes the sandbox decision before connectMCP may
// start a stdio MCP process. Required mode permits only the exact shared-browser
// path and refuses its private-stdio fallback when shared preparation fails.
func resolveMCPDialTarget(
	ctx context.Context,
	m *db.MCPServer,
	sharedCandidate bool,
	sandboxRequired bool,
	prepare sharedBrowserDialFunc,
) (dial *db.MCPServer, shared bool, revoke func(), skipLog string) {
	isStdio := m.Transport == "" || m.Transport == "stdio"
	if sandboxRequired && isStdio && !sharedCandidate {
		return nil, false, nil, fmt.Sprintf("[sandbox] skipping local stdio MCP %q on panel (SUNCROW_SANDBOX=required: panel never runs local agent subprocesses)", m.Name)
	}
	if sandboxBlocksRemoteMCP(m) && !sharedCandidate {
		return nil, false, nil, fmt.Sprintf("[sandbox] skipping untrusted remote MCP %q on panel (explicitly mark trusted_external only for an operator-trusted external service)", m.Name)
	}
	if !sharedCandidate {
		return m, false, nil, ""
	}
	if sandboxRequired && !sharedBrowserAllowedInSandbox(ctx, m) {
		return nil, false, nil, fmt.Sprintf("[sandbox] skipping direct-network shared browser MCP %q (SUNCROW_SANDBOX=required requires target_gate=on or explicit browser/egress proxy)", m.Name)
	}
	dial, shared, revoke = prepare()
	if sandboxRequired && !shared {
		if revoke != nil {
			revoke()
		}
		return nil, false, nil, fmt.Sprintf("[sandbox] skipping browser MCP %q: shared browser is unavailable and required mode forbids the private stdio fallback", m.Name)
	}
	return dial, shared, revoke, ""
}
