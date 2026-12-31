package db

import (
	"context"
	"encoding/json"
	"fmt"
)

// AssetEntryScoreHistoryRetentionPerScore caps how many snapshots are kept for
// one score. The history API reads the newest records first (default limit 20).
const AssetEntryScoreHistoryRetentionPerScore = 20

// priorityComponentsForComparison strips values that drift with the wall clock
// on every recompute. Freshness age_hours is derived from now() minus the
// observation time, so keeping it in the change comparison makes an unchanged
// score look different on every pass and appends a history row each time. The
// stored snapshot still keeps the full component payload.
func priorityComponentsForComparison(raw []byte) []byte {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return raw
	}
	confidence, ok := doc["confidence"].(map[string]any)
	if !ok {
		return raw
	}
	factors, ok := confidence["factors"].(map[string]any)
	if !ok {
		return raw
	}
	freshness, ok := factors["freshness"].(map[string]any)
	if !ok {
		return raw
	}
	if _, ok := freshness["age_hours"]; !ok {
		return raw
	}
	delete(freshness, "age_hours")
	normalized, err := json.Marshal(doc)
	if err != nil {
		return raw
	}
	return normalized
}

// PruneAssetEntryScoreHistory deletes snapshots beyond keepPerScore newest
// rows for each score. Deletion runs in batches so the retention pass never
// holds a long transaction. Rows stay append-only for UPDATE; only the
// retention job deletes old snapshots.
func (s *AssetStore) PruneAssetEntryScoreHistory(ctx context.Context, keepPerScore, batchSize int) (int64, error) {
	if s == nil || s.db == nil {
		return 0, fmt.Errorf("asset score store is unavailable")
	}
	if keepPerScore < 1 {
		keepPerScore = AssetEntryScoreHistoryRetentionPerScore
	}
	if batchSize <= 0 || batchSize > 20000 {
		batchSize = 5000
	}
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		result, err := s.db.ExecContext(ctx, `
WITH ranked AS (
    SELECT history_id,
           row_number() OVER (PARTITION BY score_id ORDER BY history_id DESC) AS rn
    FROM asset_entry_score_history
)
DELETE FROM asset_entry_score_history
WHERE history_id IN (
    SELECT history_id FROM ranked WHERE rn > $1 LIMIT $2
)`, keepPerScore, batchSize)
		if err != nil {
			return total, err
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return total, err
		}
		total += affected
		if affected < int64(batchSize) {
			return total, nil
		}
	}
}

// AssetEntryScoreHistoryStats summarizes the retention state of the score
// history table so the worker can log it for monitoring.
type AssetEntryScoreHistoryStats struct {
	Total           int64
	MaxPerScore     int64
	ScoresOverLimit int64
}

// AssetEntryScoreHistoryStats reports how many snapshots the history table
// holds and whether any score still exceeds the retention limit.
func (s *AssetStore) AssetEntryScoreHistoryStats(ctx context.Context, retentionLimit int) (*AssetEntryScoreHistoryStats, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("asset score store is unavailable")
	}
	if retentionLimit < 1 {
		retentionLimit = AssetEntryScoreHistoryRetentionPerScore
	}
	out := &AssetEntryScoreHistoryStats{}
	err := s.db.QueryRowContext(ctx, `
SELECT COALESCE(sum(c), 0), COALESCE(max(c), 0),
       COALESCE(count(*) FILTER (WHERE c > $1), 0)
FROM (SELECT score_id, count(*) AS c FROM asset_entry_score_history GROUP BY score_id) ranked`, retentionLimit).
		Scan(&out.Total, &out.MaxPerScore, &out.ScoresOverLimit)
	if err != nil {
		return nil, err
	}
	return out, nil
}
