package db

import (
	"context"
	"errors"
	"testing"
)

func TestScanScheduleListsHonorCanceledContext(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		SkipPGUnavailable(t, err)
	}
	t.Cleanup(func() { _ = d.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	store := d.Scans()
	if _, err := store.ListScanSchedulesCtx(ctx, 0, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("scan schedules error = %v, want context.Canceled", err)
	}
	if _, err := store.ListScanMaintenanceSchedulesCtx(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("maintenance schedules error = %v, want context.Canceled", err)
	}
}
