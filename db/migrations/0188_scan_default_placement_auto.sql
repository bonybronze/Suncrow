-- Scan jobs and schedules now default to 'auto'. auto prefers online remote
-- scan nodes (balanced by available capacity) and only falls back to the local
-- node when no remote can take the engine. Rows already stored with an
-- explicit local_only/local_first/pinned placement keep their choice.
ALTER TABLE scan_jobs ALTER COLUMN node_placement SET DEFAULT 'auto';
ALTER TABLE scan_schedules ALTER COLUMN node_placement SET DEFAULT 'auto';
