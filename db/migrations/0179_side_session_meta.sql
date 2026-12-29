-- Lightweight session metadata so the side-question history poll never detoasts
-- the full snapshot JSONB just to report captured_at/model.
ALTER TABLE side_question_sessions ADD COLUMN IF NOT EXISTS snapshot_at TIMESTAMPTZ;
ALTER TABLE side_question_sessions ADD COLUMN IF NOT EXISTS model JSONB NOT NULL DEFAULT '{}';

UPDATE side_question_sessions
SET snapshot_at = (snapshot->>'captured_at')::timestamptz
WHERE snapshot_at IS NULL AND NULLIF(snapshot->>'captured_at', '') IS NOT NULL;

UPDATE side_question_sessions
SET model = snapshot->'model'
WHERE model = '{}'::jsonb AND snapshot ? 'model';
