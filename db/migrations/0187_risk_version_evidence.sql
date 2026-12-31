-- Product-version gaps are keyed by product inside one asset. A host can run
-- several exposed products at once, so the previous asset-only gap identity
-- could not represent the risk workbench's per-product questions.
ALTER TABLE asset_collection_gaps
    ADD COLUMN IF NOT EXISTS subject_key TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS last_attempt_outcome TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS last_attempt_detail TEXT NOT NULL DEFAULT '';

DROP INDEX IF EXISTS idx_asset_collection_gaps_identity;
CREATE UNIQUE INDEX IF NOT EXISTS idx_asset_collection_gaps_identity
    ON asset_collection_gaps
       (plane, owner_scope_id, COALESCE(asset_ref_id, 0), gap_code, subject_key);

INSERT INTO asset_gap_templates(plane, version, fields) VALUES
('external', 2, '["identity","technology","product_version","certificate","screenshot","http_details","owner_scope"]'::jsonb)
ON CONFLICT (plane, version) DO NOTHING;

-- Read-only web evidence retained alongside the normalized asset fields. This
-- is an audit trail: matching still consumes the ordinary technologies /
-- service / banner fields, never a parallel version vocabulary.
CREATE TABLE IF NOT EXISTS asset_version_evidence (
    id             BIGSERIAL PRIMARY KEY,
    asset_id       BIGINT NOT NULL REFERENCES assets(id) ON DELETE CASCADE,
    product_key    TEXT NOT NULL,
    product_name   TEXT NOT NULL,
    version        TEXT NOT NULL,
    source_kind    TEXT NOT NULL,
    source_value   TEXT NOT NULL DEFAULT '',
    first_seen_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (asset_id, product_key, version, source_kind)
);

CREATE INDEX IF NOT EXISTS idx_asset_version_evidence_asset
    ON asset_version_evidence (asset_id, last_seen_at DESC);

-- Latest outcome per CVE × asset × product. Rows are append-only so a later
-- attempt cannot rewrite what an earlier collection concluded.
CREATE TABLE IF NOT EXISTS risk_version_resolution_events (
    id            BIGSERIAL PRIMARY KEY,
    cve_id        TEXT NOT NULL REFERENCES risk_intel_cves(cve_id) ON DELETE CASCADE,
    asset_ref_id  BIGINT NOT NULL REFERENCES asset_refs(id) ON DELETE CASCADE,
    company_id    BIGINT NOT NULL DEFAULT 0,
    product_key   TEXT NOT NULL,
    outcome       TEXT NOT NULL CHECK (outcome IN (
        'confirmed', 'not_applicable', 'still_unverified', 'conflict'
    )),
    detail        JSONB,
    observed_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_risk_version_resolution_latest
    ON risk_version_resolution_events
       (cve_id, asset_ref_id, product_key, observed_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_risk_version_resolution_company_time
    ON risk_version_resolution_events (company_id, observed_at DESC);

DROP TRIGGER IF EXISTS trg_suncrow_data_version ON asset_version_evidence;
CREATE TRIGGER trg_suncrow_data_version
    AFTER INSERT OR UPDATE OR DELETE ON asset_version_evidence
    FOR EACH STATEMENT EXECUTE FUNCTION bump_data_version();

DROP TRIGGER IF EXISTS trg_suncrow_data_version ON risk_version_resolution_events;
CREATE TRIGGER trg_suncrow_data_version
    AFTER INSERT OR UPDATE OR DELETE ON risk_version_resolution_events
    FOR EACH STATEMENT EXECUTE FUNCTION bump_data_version();
