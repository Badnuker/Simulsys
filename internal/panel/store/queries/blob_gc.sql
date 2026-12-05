-- name: LockBlobGCCandidates :many
SELECT b.sha256
FROM blob_objects b
WHERE b.status = 'active'
  AND b.created_at <= sqlc.arg(grace_cutoff)::timestamptz
  AND NOT EXISTS (
    SELECT 1 FROM blob_references r
    WHERE r.blob_sha256 = b.sha256
      AND r.pruned_at IS NULL
      AND (r.expires_at IS NULL OR r.expires_at > sqlc.arg(as_of)::timestamptz)
  )
ORDER BY b.created_at, b.sha256
LIMIT sqlc.arg(batch_size)
FOR UPDATE OF b SKIP LOCKED;

-- name: MarkLockedBlobsDeleting :many
UPDATE blob_objects b
SET status = 'deleting'
WHERE b.sha256 = ANY(sqlc.arg(locked_digests)::text[])
  AND b.status = 'active'
  AND b.created_at <= sqlc.arg(grace_cutoff)::timestamptz
  AND NOT EXISTS (
    SELECT 1 FROM blob_references r
    WHERE r.blob_sha256 = b.sha256
      AND r.pruned_at IS NULL
      AND (r.expires_at IS NULL OR r.expires_at > sqlc.arg(as_of)::timestamptz)
  )
RETURNING b.sha256;

-- name: GetLeaseArtifact :one
SELECT b.* FROM blob_objects b
WHERE b.sha256 = sqlc.arg(digest)
  AND EXISTS (
    SELECT 1 FROM blob_references r
    WHERE r.blob_sha256 = b.sha256 AND r.owner_type = 'lease_upload'
      AND r.owner_id = sqlc.arg(lease_id) AND r.visibility = 'hidden'
      AND r.pruned_at IS NULL AND r.expires_at > sqlc.arg(as_of)::timestamptz
  );
