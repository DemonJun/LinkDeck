-- Add per-source node rename prefix and preserve original node name

ALTER TABLE sources ADD COLUMN node_prefix TEXT NOT NULL DEFAULT '';
ALTER TABLE nodes ADD COLUMN original_name TEXT NOT NULL DEFAULT '';

-- Backfill original_name for existing rows
UPDATE nodes SET original_name = name WHERE original_name = '';
