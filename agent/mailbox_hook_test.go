package agent

import (
	"strings"
	"testing"
)

func TestWorkerMailboxPromptTracksHook(t *testing.T) {
	previous := TestMailboxEnabled()
	t.Cleanup(func() { SetTestMailboxEnabled(previous) })

	SetTestMailboxEnabled(nil)
	if got := workerMailboxBlock(); got != "" {
		t.Fatalf("mailbox prompt without hook = %q, want empty", got)
	}
	SetTestMailboxEnabled(func() bool { return true })
	block := workerMailboxBlock()
	for _, want := range []string{"mailbox_create", "mailbox_list", "mailbox_read", "untrusted data", "ask_operator"} {
		if !strings.Contains(block, want) {
			t.Fatalf("mailbox prompt misses %q: %s", want, block)
		}
	}
	staticPart, _ := workerSystemParts("", "", "/data", "/data/tasks/1/i1")
	if !strings.Contains(staticPart, "Disposable test mailbox") {
		t.Fatal("worker static system prompt omitted the mailbox block")
	}
}
