-- Collapse pending finding-case suggestions that share an input digest, then
-- enforce at most one pending row per digest. Proposal digests are stable
-- semantic identities (finding set + source/kind/severity + target case), so
-- repeated scans can never pile up identical pending merge suggestions.
WITH ranked AS (
    SELECT id,
           first_value(id) OVER (PARTITION BY input_digest ORDER BY id DESC) AS keep_id,
           row_number() OVER (PARTITION BY input_digest ORDER BY id DESC) AS rn
    FROM finding_case_suggestions
    WHERE state = 'pending' AND input_digest <> ''
)
UPDATE finding_case_suggestions s
SET state = 'expired',
    decided_by = 'system',
    decided_at = now(),
    decision_reason = 'superseded by suggestion #' || r.keep_id::text
FROM ranked r
WHERE s.id = r.id AND r.rn > 1;

CREATE UNIQUE INDEX IF NOT EXISTS idx_finding_case_suggestions_pending_digest
    ON finding_case_suggestions(input_digest)
    WHERE state = 'pending' AND input_digest <> '';
