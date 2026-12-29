package db

import (
	"context"
	"errors"
	"testing"
)

func TestInterceptListQueriesHonorCanceledContext(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = d.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	filter := InterceptApprovalFilter{}

	checks := []struct {
		name string
		call func() error
	}{
		{"rules", func() error { _, err := d.ListInterceptRulesCtx(ctx); return err }},
		{"pending", func() error { _, err := d.ListPendingInterceptsCtx(ctx); return err }},
		{"all", func() error { _, err := d.ListAllInterceptsCtx(ctx, 10); return err }},
		{"all page", func() error { _, _, err := d.ListAllInterceptsPageCtx(ctx, 1, 10, filter); return err }},
		{"task", func() error { _, err := d.ListTaskInterceptsCtx(ctx, "canceled"); return err }},
		{"task page", func() error { _, _, err := d.ListTaskInterceptsPageCtx(ctx, "canceled", 1, 10, filter); return err }},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			if err := check.call(); !errors.Is(err, context.Canceled) {
				t.Fatalf("error = %v, want context.Canceled", err)
			}
		})
	}
}

func TestPendingInterceptsFilterByTaskAndLimit(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = d.Close() })
	taskID := "pending-filter-" + t.Name()
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM intercept_pending WHERE task_id=$1`, taskID) })
	for index := range 3 {
		if _, err := d.CreateInterceptPending(
			0,
			0,
			taskID,
			"test",
			"Bash",
			[]byte(`{"command":"fixture"}`),
			"fixture",
			nil,
		); err != nil {
			t.Fatalf("create pending %d: %v", index, err)
		}
	}
	rows, err := d.ListPendingInterceptsFilteredCtx(context.Background(), taskID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("limited pending rows = %d, want 2", len(rows))
	}
	for _, row := range rows {
		if row.TaskID == nil || *row.TaskID != taskID {
			t.Fatalf("row leaked outside task filter: %+v", row)
		}
	}
	total, err := d.CountPendingInterceptsFilteredCtx(context.Background(), taskID)
	if err != nil || total != 3 {
		t.Fatalf("task pending count = %d, err = %v, want 3", total, err)
	}
}
