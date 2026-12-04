-- 0003_blobs_and_gc.sql
-- Content-addressed BlobStore metadata, synchronous reference ledger, CAS Dataset Manifests,
-- and two-phase deleting Mark-and-Sweep GC indexes (ADR-0006, ADR-0009).

CREATE TABLE blob_objects (
    sha256          TEXT PRIMARY KEY CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    size_bytes      BIGINT NOT NULL CHECK (size_bytes >= 0),
    media_type      TEXT NOT NULL DEFAULT 'application/octet-stream',
    storage_backend TEXT NOT NULL DEFAULT 'localfs',
    status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'deleting')),
    created_at      TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_blob_objects_status_created ON blob_objects (status, created_at);

CREATE TABLE blob_references (
    id          UUID PRIMARY KEY,
    blob_sha256 TEXT NOT NULL CHECK (blob_sha256 ~ '^[0-9a-f]{64}$'),
    owner_type  TEXT NOT NULL CHECK (owner_type IN (
        'dataset_manifest',
        'draft_dataset',
        'submission_attachment',
        'intermediate_artifact',
        'report_attachment',
        'report_overflow',
        'diagnostic_overflow'
    )),
    owner_id    TEXT NOT NULL,
    visibility  TEXT NOT NULL DEFAULT 'hidden' CHECK (visibility IN ('public', 'hidden', 'after_close')),
    expires_at  TIMESTAMPTZ,
    pruned_at   TIMESTAMPTZ,
    created_at  TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_blob_references_blob_sha256 ON blob_references (blob_sha256);
CREATE INDEX idx_blob_references_expiring ON blob_references (expires_at) WHERE expires_at IS NOT NULL AND pruned_at IS NULL;
CREATE INDEX idx_blob_references_owner ON blob_references (owner_type, owner_id);

CREATE TABLE dataset_manifests (
    dataset_digest       TEXT PRIMARY KEY CHECK (dataset_digest ~ '^[0-9a-f]{64}$'),
    manifest_blob_sha256 TEXT NOT NULL CHECK (manifest_blob_sha256 ~ '^[0-9a-f]{64}$'),
    manifest_json        JSONB NOT NULL,
    file_count           INT NOT NULL CHECK (file_count >= 0 AND file_count <= 5000),
    total_bytes          BIGINT NOT NULL CHECK (total_bytes >= 0 AND total_bytes <= 2147483648),
    created_at           TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_dataset_manifests_manifest_blob ON dataset_manifests (manifest_blob_sha256);
