package db

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func priorityHistoryTestAsset(t *testing.T, d *DB, marker string) int64 {
	t.Helper()
	var assetID int64
	if err := d.QueryRow(`INSERT INTO assets(type,domain,root_domain) VALUES('subdomain',$1,$1) RETURNING id`,
		marker+".example.test").Scan(&assetID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM assets WHERE id=$1`, assetID) })
	return assetID
}

func TestUpsertAssetEntryScoreIgnoresFreshnessAgeDrift(t *testing.T) {
	d := priorityTestDB(t)
	store := d.Assets()
	marker := fmt.Sprintf("priority-history-drift-%d", time.Now().UnixNano())
	assetID := priorityHistoryTestAsset(t, d, marker)

	now := time.Now().UTC()
	confidence := 59.0
	completeness := 45.0
	upsert := func(ageHours, scoreValue float64) int64 {
		t.Helper()
		scoreID, err := store.UpsertAssetEntryScore(AssetEntryScoreInput{
			AssetID: assetID, EntryKind: "asset", EntryKey: "self",
			PriorityScore: &scoreValue, PriorityBand: "normal", Confidence: &confidence,
			ProfileCompleteness: &completeness, ProfileStatus: "incomplete", ScoreStatus: "current",
			Components: map[string]any{
				"confidence": map[string]any{
					"value": confidence,
					"factors": map[string]any{
						"freshness": map[string]any{"rating": 5, "weight": 20, "age_hours": ageHours},
					},
				},
			},
			Reasons:     []map[string]any{{"selection_reason": "history drift test"}},
			MissingData: []string{}, ModelVersion: "test-priority",
			ProfileModelVersion: "test-profile", EvidenceUpdatedAt: &now,
			TriggerReason: "test_recompute",
		})
		if err != nil {
			t.Fatal(err)
		}
		return scoreID
	}
	historyCount := func(scoreID int64) int {
		t.Helper()
		var got int
		if err := d.QueryRow(`SELECT count(*) FROM asset_entry_score_history WHERE score_id=$1`, scoreID).Scan(&got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	scoreID := upsert(1.0, 42)
	if got := historyCount(scoreID); got != 1 {
		t.Fatalf("initial history rows = %d, want 1", got)
	}
	// Freshness age_hours advances with the wall clock on every recompute and
	// must not count as a business change.
	upsert(1.6, 42)
	upsert(2.4, 42)
	if got := historyCount(scoreID); got != 1 {
		t.Fatalf("history rows after age-only drift = %d, want 1", got)
	}
	// A genuine score change still appends a snapshot.
	upsert(2.4, 55)
	if got := historyCount(scoreID); got != 2 {
		t.Fatalf("history rows after score change = %d, want 2", got)
	}
}

func TestPruneAssetEntryScoreHistoryKeepsNewestPerScore(t *testing.T) {
	d := priorityTestDB(t)
	store := d.Assets()
	marker := fmt.Sprintf("priority-history-prune-%d", time.Now().UnixNano())
	assetID := priorityHistoryTestAsset(t, d, marker)

	now := time.Now().UTC()
	confidence := 59.0
	completeness := 45.0
	upsert := func(scoreValue float64) int64 {
		t.Helper()
		scoreID, err := store.UpsertAssetEntryScore(AssetEntryScoreInput{
			AssetID: assetID, EntryKind: "asset", EntryKey: "self",
			PriorityScore: &scoreValue, PriorityBand: "normal", Confidence: &confidence,
			ProfileCompleteness: &completeness, ProfileStatus: "incomplete", ScoreStatus: "current",
			Components:  map[string]any{"weakness": map[string]any{"rating": 3}},
			Reasons:     []map[string]any{{"selection_reason": "history prune test"}},
			MissingData: []string{}, ModelVersion: "test-priority",
			ProfileModelVersion: "test-profile", EvidenceUpdatedAt: &now,
			TriggerReason: "test_recompute",
		})
		if err != nil {
			t.Fatal(err)
		}
		return scoreID
	}
	scoreID := upsert(40)
	for value := 41.0; value <= 46; value++ {
		upsert(value)
	}
	var before int
	if err := d.QueryRow(`SELECT count(*) FROM asset_entry_score_history WHERE score_id=$1`, scoreID).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if before != 7 {
		t.Fatalf("history rows before prune = %d, want 7", before)
	}
	if _, err := store.PruneAssetEntryScoreHistory(context.Background(), 3, 2); err != nil {
		t.Fatal(err)
	}
	var after int
	if err := d.QueryRow(`SELECT count(*) FROM asset_entry_score_history WHERE score_id=$1`, scoreID).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if after != 3 {
		t.Fatalf("history rows after prune = %d, want 3", after)
	}
	var minKept int64
	if err := d.QueryRow(`SELECT min(history_id) FROM asset_entry_score_history WHERE score_id=$1`, scoreID).Scan(&minKept); err != nil {
		t.Fatal(err)
	}
	if minKept <= 0 {
		t.Fatalf("no history rows kept for score %d", scoreID)
	}
	var staleKept int
	if err := d.QueryRow(`SELECT count(*) FROM asset_entry_score_history WHERE score_id=$1 AND history_id < $2`, scoreID, minKept).Scan(&staleKept); err != nil {
		t.Fatal(err)
	}
	if staleKept != 0 {
		t.Fatalf("prune kept %d rows older than the newest window", staleKept)
	}
	stats, err := store.AssetEntryScoreHistoryStats(context.Background(), 3)
	if err != nil {
		t.Fatal(err)
	}
	if stats.MaxPerScore > 3 || stats.ScoresOverLimit != 0 || stats.Total < int64(after) {
		t.Fatalf("history stats after prune = %+v, want max <= 3 and no oversized score", stats)
	}
	// Snapshots stay immutable in place.
	if _, err := d.Exec(`UPDATE asset_entry_score_history SET trigger_reason='rewritten' WHERE history_id=$1`, minKept); err == nil {
		t.Fatalf("UPDATE on score history unexpectedly succeeded")
	}
}
