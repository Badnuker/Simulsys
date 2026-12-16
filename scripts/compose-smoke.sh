#!/usr/bin/env bash
# Black-box Docker Compose smoke test for Simulsys one-click bundle.
# Builds panel, judge-node, and go-judge images, boots the stack, verifies health/metrics/SPA,
# bootstrap admin/plugins/node, and end-to-end Objective + real go-judge C++ & Python 3 submissions.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT_DIR"

export COMPOSE_PROJECT_NAME="${COMPOSE_PROJECT_NAME:-simulsys-smoke}"
export SIMULSYS_HTTP_PORT="${SIMULSYS_HTTP_PORT:-22077}"
export SIMULSYS_PANEL_OPS_PORT="${SIMULSYS_PANEL_OPS_PORT:-22079}"
export SIMULSYS_NODE_OPS_PORT="${SIMULSYS_NODE_OPS_PORT:-22080}"
export SIMULSYS_SUBNET="${SIMULSYS_SUBNET:-172.31.40.0/24}"
export SIMULSYS_PANEL_PRIVATE_IP="${SIMULSYS_PANEL_PRIVATE_IP:-172.31.40.10}"
export SIMULSYS_BOOTSTRAP_ADMIN_USERNAME="${SIMULSYS_BOOTSTRAP_ADMIN_USERNAME:-admin}"
export SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD="${SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD:-SmokeAdminPass123!}"
export SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN="${SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN:-sim_enroll_smoke_bootstrap_token_0001}"

PANEL_URL="http://127.0.0.1:${SIMULSYS_HTTP_PORT}"
PANEL_OPS_URL="http://127.0.0.1:${SIMULSYS_PANEL_OPS_PORT}"
NODE_OPS_URL="http://127.0.0.1:${SIMULSYS_NODE_OPS_PORT}"

TMP_DIR="$(mktemp -d)"
COOKIE_JAR="${TMP_DIR}/cookies.txt"

cleanup() {
  local exit_code=$?
  if [ "$exit_code" -ne 0 ]; then
    echo "::error::Compose smoke test failed (exit=${exit_code}); dumping service status and logs:"
    docker compose ps -a || true
    docker compose logs --no-color --tail=120 || true
  fi
  echo "==> Cleaning up Compose stack and volumes (${COMPOSE_PROJECT_NAME})"
  docker compose down -v --remove-orphans || true
  rm -rf "$TMP_DIR"
  exit "$exit_code"
}
trap cleanup EXIT

require_cmd() {
  if ! command -v "$1" >/dev/null 2>&1; then
    echo "Missing required command: $1" >&2
    exit 1
  fi
}

require_cmd docker
require_cmd curl
require_cmd jq
require_cmd tar

echo "==> Validating docker-compose.yml (default + tls profile)"
docker compose config --quiet
docker compose --profile tls config --quiet

echo "==> Building and starting Simulsys Compose stack"
docker compose up -d --build

wait_http_200() {
  local name="$1"
  local url="$2"
  local max_tries="${3:-90}"
  for _ in $(seq 1 "$max_tries"); do
    if [ "$(curl -sS -o /dev/null -w '%{http_code}' "$url" || true)" = "200" ]; then
      echo "    OK: ${name} (${url})"
      return 0
    fi
    sleep 1
  done
  echo "Timed out waiting for ${name} at ${url}" >&2
  return 1
}

echo "==> [1/5] Checking /healthz and /readyz on Panel and Judge Node"
wait_http_200 "panel /healthz" "${PANEL_OPS_URL}/healthz" 90
wait_http_200 "panel /readyz" "${PANEL_OPS_URL}/readyz" 90
wait_http_200 "judge-node /healthz" "${NODE_OPS_URL}/healthz" 90
wait_http_200 "judge-node /readyz" "${NODE_OPS_URL}/readyz" 90

echo "==> Checking container security invariants (no host :2078, private cgroupns, no docker.sock)"
PANEL_CID="$(docker compose ps -q panel)"
PANEL_2078_BINDING="$(docker inspect -f '{{with index .HostConfig.PortBindings "2078/tcp"}}{{len .}}{{else}}0{{end}}' "$PANEL_CID")"
if [ "$PANEL_2078_BINDING" != "0" ]; then
  echo "SECURITY VIOLATION: panel control port 2078 must not be published to host (bindings=${PANEL_2078_BINDING})" >&2
  exit 1
fi
GO_JUDGE_CID="$(docker compose ps -q go-judge)"
CGROUPNS_MODE="$(docker inspect -f '{{.HostConfig.CgroupnsMode}}' "$GO_JUDGE_CID")"
if [ "$CGROUPNS_MODE" != "private" ]; then
  echo "SECURITY VIOLATION: go-judge CgroupnsMode=${CGROUPNS_MODE}, expected private" >&2
  exit 1
fi
if docker inspect -f '{{json .Mounts}}' "$GO_JUDGE_CID" | grep -q 'docker.sock'; then
  echo "SECURITY VIOLATION: go-judge mounts docker.sock" >&2
  exit 1
fi

echo "==> [2/5] Checking embedded SPA at / and low-cardinality /metrics on both ops ports"
SPA_HTML="$(curl -fsS "${PANEL_URL}/")"
if ! printf '%s' "$SPA_HTML" | grep -q 'id="root"'; then
  echo "Expected embedded SPA HTML with id=\"root\" at ${PANEL_URL}/" >&2
  exit 1
fi
if ! printf '%s' "$SPA_HTML" | grep -q '<script'; then
  echo "Expected embedded SPA script bundle tag at ${PANEL_URL}/" >&2
  exit 1
fi

check_metrics() {
  local label="$1"
  local url="$2"
  local body
  body="$(curl -fsS "$url")"
  if ! printf '%s' "$body" | grep -q '^simulsys_'; then
    echo "Expected simulsys_* metrics from ${label} (${url})" >&2
    exit 1
  fi
  if printf '%s' "$body" | grep -Eq '(submission_id|evaluation_id|work_unit_id|user_id|problem_id|assessment_id|lease_id)='; then
    echo "High-cardinality label detected in ${label} metrics!" >&2
    exit 1
  fi
  echo "    OK: ${label} metrics valid and low-cardinality"
}
check_metrics "panel" "${PANEL_OPS_URL}/metrics"
check_metrics "judge-node" "${NODE_OPS_URL}/metrics"

echo "==> [3/5] Logging in as bootstrap Admin and verifying plugins & online Judge Node"
LOGIN_RESP="$(curl -fsS -c "$COOKIE_JAR" -X POST "${PANEL_URL}/api/v1/auth/login" \
  -H "Content-Type: application/json" \
  -d "$(jq -nc --arg u "$SIMULSYS_BOOTSTRAP_ADMIN_USERNAME" --arg p "$SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD" '{username:$u,password:$p}')")"
CSRF_TOKEN="$(awk '$6=="simulsys_csrf"{print $7}' "$COOKIE_JAR" | tail -n1)"
if [ -z "$CSRF_TOKEN" ]; then
  CSRF_TOKEN="$(printf '%s' "$LOGIN_RESP" | jq -r '.csrf_token // empty')"
fi
if [ -z "$CSRF_TOKEN" ]; then
  echo "Failed to extract CSRF token after admin login" >&2
  exit 1
fi

api_get() {
  curl -fsS -b "$COOKIE_JAR" "${PANEL_URL}$1"
}

api_post_json() {
  local path="$1"
  local body="$2"
  curl -fsS -b "$COOKIE_JAR" -X POST "${PANEL_URL}${path}" \
    -H "Content-Type: application/json" \
    -H "X-CSRF-Token: ${CSRF_TOKEN}" \
    -d "$body"
}

PLUGINS_JSON="$(api_get "/api/v1/plugins")"
for pid in builtin.objective builtin.short_answer plugin.oi_coding; do
  if ! printf '%s' "$PLUGINS_JSON" | jq -e --arg id "$pid" '.plugins[] | select(.plugin_id == $id and .enabled == true)' >/dev/null; then
    echo "Expected plugin ${pid} to be registered and enabled; got: ${PLUGINS_JSON}" >&2
    exit 1
  fi
done
echo "    OK: builtin.objective, builtin.short_answer, plugin.oi_coding registered & enabled"

NODES_OK=0
for _ in $(seq 1 30); do
  NODES_JSON="$(api_get "/api/v1/admin/nodes")"
  if printf '%s' "$NODES_JSON" | jq -e '
    .nodes[] | select(
      .online == true and .status == "active"
      and ((.capabilities // []) | index("sandbox:precision_sandbox")) != null
      and ((.capabilities // []) | index("lang:cpp")) != null
      and ((.capabilities // []) | index("lang:python3")) != null
      and ((.plugins // []) | any(.plugin_id == "plugin.oi_coding"))
    )' >/dev/null; then
    NODES_OK=1
    break
  fi
  sleep 1
done
if [ "$NODES_OK" -ne 1 ]; then
  echo "Expected online Judge Node with plugin.oi_coding + precision_sandbox + cpp/python3; got: ${NODES_JSON:-empty}" >&2
  exit 1
fi
echo "    OK: local Judge Node is Online with plugin.oi_coding and Tier 1 sandbox"

wait_eval_accepted() {
  local label="$1"
  local eval_id="$2"
  local detail=""
  for _ in $(seq 1 90); do
    detail="$(api_get "/api/v1/evaluations/${eval_id}")"
    local status verdict
    status="$(printf '%s' "$detail" | jq -r '.evaluation.status // empty')"
    verdict="$(printf '%s' "$detail" | jq -r '.evaluation.verdict // empty')"
    if [ "$status" = "Completed" ] || [ "$status" = "Failed" ] || [ "$status" = "Canceled" ]; then
      if [ "$status" = "Completed" ] && [ "$verdict" = "Accepted" ]; then
        echo "    OK: ${label} -> status=${status}, verdict=${verdict}"
        return 0
      fi
      echo "Expected ${label} Accepted, got status=${status} verdict=${verdict}: ${detail}" >&2
      return 1
    fi
    sleep 1
  done
  echo "Timed out waiting for ${label} evaluation ${eval_id}: ${detail}" >&2
  return 1
}

echo "==> [4/5] Running E2E Objective + real go-judge C++ and Python 3 OI coding submissions"

# 4a. Objective problem
OBJ_PROB_ID="$(api_post_json "/api/v1/problems" '{
  "title": "Compose Smoke Objective",
  "statement_md": "2 + 2 = ?",
  "visibility": "public",
  "plugin_id": "builtin.objective",
  "plugin_version": "1.0.0",
  "draft_config": {
    "kind": "single_choice",
    "points": 10,
    "options": [
      {"option_id": "opt_a", "content_md": "3"},
      {"option_id": "opt_b", "content_md": "4"},
      {"option_id": "opt_c", "content_md": "5"}
    ],
    "answer_key": "opt_b"
  }
}' | jq -r '.problem.id')"
api_post_json "/api/v1/problems/${OBJ_PROB_ID}/publish" '{}' >/dev/null
OBJ_EVAL_ID="$(api_post_json "/api/v1/problems/${OBJ_PROB_ID}/submissions" '{
  "answer_payload": {
    "schema_version": "v1",
    "content": {"selected_option_id": "opt_b"},
    "attachments": []
  }
}' | jq -r '.evaluation.id')"
wait_eval_accepted "Objective quiz" "$OBJ_EVAL_ID"

# 4b. OI Coding A+B problem (C++ and Python 3)
OI_PROB_ID="$(api_post_json "/api/v1/problems" '{
  "title": "Compose Smoke A+B",
  "statement_md": "Read two integers a and b and output a + b.",
  "visibility": "public",
  "plugin_id": "plugin.oi_coding",
  "plugin_version": "1.0.0",
  "draft_config": {
    "judge_mode": "standard",
    "allowed_languages": ["c", "cpp", "python3"],
    "time_limit_ms": 1000,
    "memory_limit_mb": 64,
    "output_limit_kb": 64,
    "io_mode": "stdio",
    "batch_size": 2,
    "checker": {"kind": "token_ignore_ws"},
    "subtasks": [
      {
        "id": "st1",
        "label": "Basic",
        "points": 100,
        "scoring_mode": "min",
        "fail_fast": true,
        "cases": [
          {"id": "1", "input": "cases/1.in", "output": "cases/1.out", "visibility": "public"},
          {"id": "2", "input": "cases/2.in", "output": "cases/2.out", "visibility": "public"}
        ]
      }
    ]
  }
}' | jq -r '.problem.id')"

mkdir -p "${TMP_DIR}/ds/cases"
printf '10 20\n' > "${TMP_DIR}/ds/cases/1.in"
printf '30\n' > "${TMP_DIR}/ds/cases/1.out"
printf -- '-7 15\n' > "${TMP_DIR}/ds/cases/2.in"
printf '8\n' > "${TMP_DIR}/ds/cases/2.out"
printf '%s\n' '{"subtasks":[{"id":"st1","label":"Basic","points":100,"count":2,"fail_fast":true,"visibility":"public"}]}' > "${TMP_DIR}/ds/dataset.json"
tar -cf "${TMP_DIR}/dataset.tar" -C "${TMP_DIR}/ds" dataset.json cases/1.in cases/1.out cases/2.in cases/2.out

OI_VERSION="$(api_get "/api/v1/problems/${OI_PROB_ID}" | jq -er '.problem.draft_version')"
curl -fsS -b "$COOKIE_JAR" -X POST "${PANEL_URL}/api/v1/problems/${OI_PROB_ID}/dataset?expected_draft_version=${OI_VERSION}" \
  -H "Content-Type: application/x-tar" \
  -H "X-CSRF-Token: ${CSRF_TOKEN}" \
  --data-binary "@${TMP_DIR}/dataset.tar" >/dev/null

api_post_json "/api/v1/problems/${OI_PROB_ID}/publish" '{}' >/dev/null

CPP_CODE='#include <iostream>
int main() {
    long long a, b;
    if (std::cin >> a >> b) std::cout << (a + b) << "\n";
    return 0;
}
'
CPP_EVAL_ID="$(api_post_json "/api/v1/problems/${OI_PROB_ID}/submissions" "$(jq -nc --arg code "$CPP_CODE" '{
  answer_payload: {
    schema_version: "v1",
    content: {language: "cpp", source_code: $code},
    attachments: []
  }
}')" | jq -r '.evaluation.id')"
wait_eval_accepted "OI Coding (C++)" "$CPP_EVAL_ID"

PY_CODE='import sys
a, b = map(int, sys.stdin.read().split())
print(a + b)
'
PY_EVAL_ID="$(api_post_json "/api/v1/problems/${OI_PROB_ID}/submissions" "$(jq -nc --arg code "$PY_CODE" '{
  answer_payload: {
    schema_version: "v1",
    content: {language: "python3", source_code: $code},
    attachments: []
  }
}')" | jq -r '.evaluation.id')"
wait_eval_accepted "OI Coding (Python 3)" "$PY_EVAL_ID"

echo "==> [5/5] All Docker Compose black-box smoke assertions passed!"
