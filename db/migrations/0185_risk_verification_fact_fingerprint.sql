-- Automatic risk verification used to be deduplicated only against the
-- suggestion that requested it. The review-facts digest included observation
-- ids written by the verification itself, so every run superseded the
-- suggestion, recreated it, and queued another run. Requests now carry the
-- stable fact baseline they were created for, and automatic requests are
-- unique per (match, fact baseline, mode). Manual retries keep requested_by
-- and are never constrained by this index.

ALTER TABLE risk_verification_requests
    ADD COLUMN IF NOT EXISTS fact_fingerprint TEXT NOT NULL DEFAULT '';

CREATE UNIQUE INDEX IF NOT EXISTS uq_risk_verification_fact_auto
    ON risk_verification_requests (match_id, fact_fingerprint, mode)
    WHERE requested_by IS NULL AND fact_fingerprint <> '';
