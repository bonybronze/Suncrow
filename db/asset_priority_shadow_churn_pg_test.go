package db

import (
	"fmt"
	"testing"
	"time"
)

func TestUpsertAssetEntryShadowScoreSkipsUnchangedRewrites(t *testing.T) {
	d := priorityTestDB(t)
	store := d.Assets()
	marker := fmt.Sprintf("shadow-churn-%d", time.Now().UnixNano())
	assetID := priorityHistoryTestAsset(t, d, marker)

	now := time.Now().UTC()
	confidence := 50.0
	completeness := 40.0
	score := 42.0
	scoreID, err := store.UpsertAssetEntryScore(AssetEntryScoreInput{
		AssetID: assetID, EntryKind: "asset", EntryKey: "self",
		PriorityScore: &score, PriorityBand: "normal", Confidence: &confidence,
		ProfileCompleteness: &completeness, ProfileStatus: "incomplete", ScoreStatus: "current",
		Components: map[string]any{}, Reasons: []map[string]any{}, MissingData: []string{},
		ModelVersion: "test-active", ProfileModelVersion: "test-profile",
		EvidenceUpdatedAt: &now, ScoreBasis: "inspection_only", TriggerReason: "test",
	})
	if err != nil {
		t.Fatal(err)
	}

	shadowScore := 38.0
	input := AssetEntryShadowScoreInput{
		ScoreID: scoreID, AssetID: assetID, EntryKind: "asset", EntryKey: "self",
		ActiveModelVersion: "test-active", ShadowModelVersion: "test-shadow",
		ActiveScore: &score, ActiveBand: "normal", ActiveBasis: "inspection_only",
		ShadowScore: &shadowScore, ShadowBand: "low", ShadowBasis: "inspection_only",
		ShadowComponents: map[string]any{"exposure": 1}, ShadowMissing: []string{},
	}
	if err := store.UpsertAssetEntryShadowScore(input); err != nil {
		t.Fatal(err)
	}
	var first time.Time
	if err := d.QueryRow(`SELECT evaluated_at FROM asset_entry_shadow_scores
WHERE score_id=$1 AND shadow_model_version='test-shadow'`, scoreID).Scan(&first); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	if err := store.UpsertAssetEntryShadowScore(input); err != nil {
		t.Fatal(err)
	}
	var second time.Time
	if err := d.QueryRow(`SELECT evaluated_at FROM asset_entry_shadow_scores
WHERE score_id=$1 AND shadow_model_version='test-shadow'`, scoreID).Scan(&second); err != nil {
		t.Fatal(err)
	}
	if !second.Equal(first) {
		t.Fatalf("unchanged shadow upsert rewrote evaluated_at: %s -> %s", first, second)
	}

	updated := 40.0
	input.ShadowScore = &updated
	if err := store.UpsertAssetEntryShadowScore(input); err != nil {
		t.Fatal(err)
	}
	var third time.Time
	var stored float64
	if err := d.QueryRow(`SELECT evaluated_at, shadow_score FROM asset_entry_shadow_scores
WHERE score_id=$1 AND shadow_model_version='test-shadow'`, scoreID).Scan(&third, &stored); err != nil {
		t.Fatal(err)
	}
	if stored != updated {
		t.Fatalf("shadow score = %v, want %v", stored, updated)
	}
	if !third.After(first) {
		t.Fatalf("changed shadow upsert did not refresh evaluated_at: %s -> %s", first, third)
	}
}
