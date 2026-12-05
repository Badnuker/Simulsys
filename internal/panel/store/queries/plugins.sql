-- name: CreatePlugin :exec
INSERT INTO plugins (id, plugin_id, version, major_version, plugin_api_version,
    execution_mode, manifest_json, enabled, created_by, created_at, updated_at)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11);

-- name: GetPlugin :one
SELECT * FROM plugins WHERE plugin_id = $1 AND version = $2;

-- name: GetPluginForSubmission :one
SELECT * FROM plugins WHERE plugin_id = $1 AND version = $2 FOR SHARE;

-- name: LockDispatchablePlugin :one
SELECT id FROM plugins WHERE plugin_id = $1 AND version = $2 AND enabled AND execution_mode = 'single_shot' FOR SHARE;

-- name: ListPlugins :many
SELECT * FROM plugins
WHERE NOT sqlc.arg(only_enabled)::boolean OR enabled
ORDER BY plugin_id, version;

-- name: SetPluginEnabled :one
UPDATE plugins SET enabled = $3, updated_at = $4
WHERE plugin_id = $1 AND version = $2
RETURNING *;

-- name: IsPluginReferenced :one
SELECT EXISTS (
    SELECT 1 FROM problems p WHERE p.plugin_id = sqlc.arg(plugin_id) AND p.plugin_version = sqlc.arg(version)
    UNION ALL
    SELECT 1 FROM problem_revisions r WHERE r.plugin_id = sqlc.arg(plugin_id) AND r.plugin_version = sqlc.arg(version)
);

-- name: DeletePlugin :one
DELETE FROM plugins WHERE plugin_id = $1 AND version = $2
RETURNING *;
