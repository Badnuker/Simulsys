-- 0014_plugin_assets.sql
-- Slice 4 Ticket 03: Immutable frontend static assets for Plugin Packages stored in BlobStore
-- and referenced synchronously via blob_references(owner_type = 'plugin_asset').

CREATE TABLE plugin_assets (
    plugin_id    TEXT NOT NULL,
    version      TEXT NOT NULL,
    asset_path   TEXT NOT NULL,
    blob_sha256  TEXT NOT NULL CHECK (blob_sha256 ~ '^[0-9a-f]{64}$'),
    content_type TEXT NOT NULL,
    size_bytes   BIGINT NOT NULL CHECK (size_bytes >= 0),
    created_at   TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (plugin_id, version, asset_path),
    FOREIGN KEY (plugin_id, version) REFERENCES plugins(plugin_id, version) ON DELETE CASCADE
);

CREATE INDEX idx_plugin_assets_blob ON plugin_assets (blob_sha256);

ALTER TABLE blob_references DROP CONSTRAINT blob_references_owner_type_check;
ALTER TABLE blob_references ADD CONSTRAINT blob_references_owner_type_check CHECK (owner_type IN (
    'dataset_manifest', 'draft_dataset', 'submission_attachment', 'intermediate_artifact',
    'report_attachment', 'report_overflow', 'diagnostic_overflow', 'lease_upload',
    'plugin_asset'
));
