-- Upgrade confirmation must come from the replacement process, not from the
-- old container that was still heartbeating while the image was being pulled.
ALTER TABLE scan_node_commands
    ADD COLUMN IF NOT EXISTS claimed_instance_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS claimed_version TEXT NOT NULL DEFAULT '';
