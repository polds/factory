-- Per-factory definition source and the applied tree any replica serves.
-- The source row is written once, when the factory is created. A later
-- apply that names a different source is rejected. Pollers read this row.
-- They do not read the process environment.
-- files_json is the complete tree. A partial tree is never written.

CREATE TABLE IF NOT EXISTS factory_definition_sources (
    factory_id text PRIMARY KEY REFERENCES factories (id) ON DELETE CASCADE,
    kind text NOT NULL,
    git_url text NOT NULL DEFAULT '',
    git_ref text NOT NULL DEFAULT '',
    git_subdir text NOT NULL DEFAULT '',
    production_ref text NOT NULL DEFAULT '',
    CONSTRAINT factory_definition_sources_kind_check
    CHECK (kind IN ('git', 'api', 'path'))
);

ALTER TABLE definitions
ADD COLUMN IF NOT EXISTS generation bigint NOT NULL DEFAULT 0;

ALTER TABLE definitions
ADD COLUMN IF NOT EXISTS digest text NOT NULL DEFAULT '';

ALTER TABLE definitions
ADD COLUMN IF NOT EXISTS files_json jsonb NOT NULL DEFAULT '[]'::jsonb;
