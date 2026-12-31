-- Retention pruning needs DELETE on asset_entry_score_history. Keep the
-- append-only guarantee for UPDATE so an existing snapshot can never be
-- rewritten in place; deletes are only issued by the batched retention job in
-- db/asset_priority_history.go.
DROP TRIGGER IF EXISTS asset_entry_score_history_append_only ON asset_entry_score_history;
CREATE TRIGGER asset_entry_score_history_append_only
BEFORE UPDATE ON asset_entry_score_history
FOR EACH ROW EXECUTE FUNCTION prevent_asset_priority_history_mutation();
