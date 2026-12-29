package db

import (
	"context"
	"errors"
	"testing"
)

func TestHotReadQueriesHonorCanceledContext(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	checks := []struct {
		name string
		call func() error
	}{
		{"llm profiles", func() error { _, err := d.ListProfilesCtx(ctx); return err }},
		{"task budget", func() error { _, err := d.TaskBudgetConfigForCtx(ctx, 1); return err }},
		{"task llm spend", func() error { _, _, err := d.TaskLLMSpendCtx(ctx, "canceled"); return err }},
		{"usage by profile", func() error { _, err := d.UsageByProfileDaysCtx(ctx, 30); return err }},
		{"usage by model", func() error { _, err := d.UsageByModelCtx(ctx, 30); return err }},
		{"usage by task", func() error { _, err := d.UsageByTaskCtx(ctx, 30, 20); return err }},
		{"usage daily", func() error { _, err := d.UsageDailyCtx(ctx, 30); return err }},
		{"task list metrics all", func() error { _, err := d.TaskListMetricsAllCtx(ctx); return err }},
		{"task archive blockers", func() error { _, err := d.TaskArchiveBlockersCtx(ctx); return err }},
	}
	for _, check := range checks {
		t.Run(check.name, func(t *testing.T) {
			if err := check.call(); !errors.Is(err, context.Canceled) {
				t.Fatalf("error = %v, want context.Canceled", err)
			}
		})
	}
}
