package db

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// TestMailbox is one disposable mailbox allocated for a task by the mailbox_*
// host tools (table test_mailboxes). Provider state is sealed at rest and is
// only ever handed back to the provider implementation.
type TestMailbox struct {
	ID        int64
	TaskID    int64
	Provider  string
	Address   string
	State     string
	CreatedAt time.Time
	ExpiresAt *time.Time
}

// CreateTestMailbox inserts one mailbox row, sealing the provider session state.
func (d *DB) CreateTestMailbox(ctx context.Context, taskID int64, provider, address, state string, expiresAt *time.Time) (*TestMailbox, error) {
	sealed, err := sealSecret(colTestMailboxState, state)
	if err != nil {
		return nil, err
	}
	var exp any
	if expiresAt != nil {
		exp = *expiresAt
	}
	out := &TestMailbox{TaskID: taskID, Provider: provider, Address: address, State: state, ExpiresAt: expiresAt}
	if err := d.QueryRowContext(ctx,
		`INSERT INTO test_mailboxes(task_id,provider,address,state,expires_at) VALUES ($1,$2,$3,$4,$5) RETURNING id, created_at`,
		taskID, provider, address, sealed, exp).Scan(&out.ID, &out.CreatedAt); err != nil {
		return nil, err
	}
	return out, nil
}

// GetTestMailbox returns the mailbox row, or (nil, nil) when it does not exist.
func (d *DB) GetTestMailbox(ctx context.Context, id int64) (*TestMailbox, error) {
	var (
		out    TestMailbox
		sealed string
		exp    sql.NullTime
	)
	err := d.QueryRowContext(ctx,
		`SELECT id, task_id, provider, address, state, created_at, expires_at FROM test_mailboxes WHERE id=$1`, id).
		Scan(&out.ID, &out.TaskID, &out.Provider, &out.Address, &sealed, &out.CreatedAt, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if out.State, err = openSecret(colTestMailboxState, sealed); err != nil {
		return nil, err
	}
	if exp.Valid {
		t := exp.Time
		out.ExpiresAt = &t
	}
	return &out, nil
}

// TouchTestMailboxExpiry extends (or shortens) a mailbox's recorded expiry, e.g.
// after DropMail bumps its session deadline on access.
func (d *DB) TouchTestMailboxExpiry(ctx context.Context, id int64, expiresAt time.Time) error {
	_, err := d.ExecContext(ctx, `UPDATE test_mailboxes SET expires_at=$2 WHERE id=$1`, id, expiresAt)
	return err
}

// DeleteExpiredTestMailboxes prunes rows whose recorded expiry has passed.
func (d *DB) DeleteExpiredTestMailboxes(ctx context.Context, now time.Time) (int64, error) {
	res, err := d.ExecContext(ctx, `DELETE FROM test_mailboxes WHERE expires_at IS NOT NULL AND expires_at < $1`, now)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
