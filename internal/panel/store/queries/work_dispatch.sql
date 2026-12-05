-- name: LockArtifactUploadLease :one
SELECT id FROM work_units
WHERE id = sqlc.arg(work_unit_id) AND node_id = sqlc.arg(node)::uuid
  AND lease_id = sqlc.arg(lease)::uuid AND status = 'Dispatched'
FOR SHARE;

-- name: ListDispatchCandidates :many
SELECT w.id, w.evaluation_id, w.kind, w.execution_class, w.priority, w.attempt_no,
    w.unit_payload_json, w.unmatchable_since, w.updated_at, s.user_id, s.id AS submission_id, s.problem_revision_id
FROM work_units w
JOIN evaluations e ON e.id = w.evaluation_id
JOIN submissions s ON s.id = e.submission_id
WHERE w.status = 'Queued' AND e.status IN ('Pending', 'Running')
ORDER BY w.updated_at, w.id;

-- name: GetDispatchCandidates :many
SELECT w.id, w.evaluation_id, w.kind, w.execution_class, w.priority, w.attempt_no,
    w.unit_payload_json, w.unmatchable_since, w.updated_at, s.user_id, s.id AS submission_id, s.problem_revision_id
FROM work_units w
JOIN evaluations e ON e.id = w.evaluation_id
JOIN submissions s ON s.id = e.submission_id
WHERE w.id = ANY(sqlc.arg(work_unit_ids)::uuid[]) AND w.status = 'Queued' AND e.status IN ('Pending', 'Running');
