-- ScanNodeWorkloads (db/scan_nodes.go) runs on every scan-nodes poll and
-- filters active work items by lease_node_id. Existing partial indexes cover
-- claim ordering and lease expiry, not the per-node lookup, so the query fell
-- back to scanning the whole (append-only) scan_work_items table.
CREATE INDEX IF NOT EXISTS idx_scan_work_active_node
    ON scan_work_items (lease_node_id)
    WHERE state IN ('leased', 'running');
