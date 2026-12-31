-- Per-task test mailboxes allocated by the mailbox_* host tools. One row per
-- mailbox: the provider that issued it, its address, and the provider session
-- state (sealed by colTestMailboxState) needed to poll it again. Rows expire
-- and are pruned lazily by the mailbox tools.
CREATE TABLE IF NOT EXISTS test_mailboxes (
    id BIGSERIAL PRIMARY KEY,
    task_id BIGINT NOT NULL,
    provider TEXT NOT NULL,
    address TEXT NOT NULL,
    state TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_test_mailboxes_task ON test_mailboxes(task_id);
CREATE INDEX IF NOT EXISTS idx_test_mailboxes_expires ON test_mailboxes(expires_at) WHERE expires_at IS NOT NULL;
