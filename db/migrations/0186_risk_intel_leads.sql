-- Split "confirmed affected" from "product present, version unverified".
-- risk_intel_matches keeps only rule-confirmed matches; the derived,
-- rebuildable risk_intel_leads table holds exposure leads that still need
-- version evidence. Leads are never written into matched_assets.

ALTER TABLE risk_intel_matches
    ADD COLUMN IF NOT EXISTS match_evidence JSONB;

CREATE TABLE IF NOT EXISTS risk_intel_leads (
    id               BIGSERIAL PRIMARY KEY,
    cve_id           TEXT NOT NULL REFERENCES risk_intel_cves(cve_id) ON DELETE CASCADE,
    asset_ref_id     BIGINT NOT NULL REFERENCES asset_refs(id) ON DELETE CASCADE,
    company_id       BIGINT NOT NULL DEFAULT 0,
    product_key      TEXT NOT NULL,
    vendor           TEXT NOT NULL DEFAULT '',
    product_name     TEXT NOT NULL DEFAULT '',
    reason           TEXT NOT NULL DEFAULT 'version_missing'
                     CHECK (reason IN ('version_missing', 'version_conflict')),
    version_state    TEXT NOT NULL DEFAULT 'unknown'
                     CHECK (version_state IN ('unknown', 'conflict')),
    presence_state   TEXT NOT NULL DEFAULT 'unverified'
                     CHECK (presence_state IN ('unverified', 'confirmed')),
    evidence         JSONB,
    matcher_version  TEXT NOT NULL DEFAULT '',
    active           BOOLEAN NOT NULL DEFAULT TRUE,
    first_seen       TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_seen        TIMESTAMPTZ NOT NULL DEFAULT now(),
    cleared_at       TIMESTAMPTZ,
    UNIQUE (cve_id, asset_ref_id, product_key),
    CHECK (NOT active OR cleared_at IS NULL)
);

CREATE INDEX IF NOT EXISTS idx_risk_intel_leads_asset_active
    ON risk_intel_leads (asset_ref_id) WHERE active;
CREATE INDEX IF NOT EXISTS idx_risk_intel_leads_cve_active
    ON risk_intel_leads (cve_id) WHERE active;
CREATE INDEX IF NOT EXISTS idx_risk_intel_leads_product_active
    ON risk_intel_leads (product_key) WHERE active;
