-- Optional periodic recheck for the built-in asset-refresh maintenance plan.
-- 0 keeps the previous fill-missing-only behaviour.
ALTER TABLE scan_maintenance_schedules
    ADD COLUMN IF NOT EXISTS recheck_days INTEGER NOT NULL DEFAULT 0;

DO $$
BEGIN
    ALTER TABLE scan_maintenance_schedules
        ADD CONSTRAINT scan_maintenance_recheck_days_check
        CHECK (recheck_days >= 0 AND recheck_days <= 365);
EXCEPTION
    WHEN duplicate_object THEN NULL;
END $$;

-- Built-in asset-refresh probes now also grab TLS metadata so certificate
-- expiry alerts have fresh data. Operator-created custom profiles are left
-- untouched; this only upgrades the seeded built-in definition.
UPDATE scan_profiles
SET definition = jsonb_set(definition, '{stages,0,params,tls}', 'true'::jsonb, true),
    updated_at = now()
WHERE name = 'asset-refresh'
  AND COALESCE(definition->'stages'->0->'params'->>'tls', 'true') = 'false';
