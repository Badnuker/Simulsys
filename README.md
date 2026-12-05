# Simulsys

A self-hosted universal assessment platform decoupling the control plane (`Panel`) from distributed execution (`Judge Node`) over structured gRPC Protobuf contracts and extensible `Problem Plugin` interfaces.

## Architecture & Current Scope (Slice 1 + Slice 2)

Simulsys ships two Go binaries backed by a single **PostgreSQL 16+** database (zero Redis) and a pluggable `BlobStore` (`LocalFS`):

- **`simulsys-panel` (`Panel`)**:
  - Single-active PostgreSQL session-level Advisory Lock (fails closed on lock loss), embedded forward-only SQL migrations (`UUIDv7` primary keys), and physical three-port separation (`:2077` business/data plane, `:2078` node control plane gRPC, `127.0.0.1:2079` ops `/healthz` & `/readyz`).
  - Three-principal isolation (`HumanSession` Cookie + CSRF + 15m sliding debounce, scoped `PersonalAPIToken`, and hash-only `Node Credential`), two-tier RBAC (`Admin` / `Instructor` / `Student` + `Problem Maintainer` / `Assessment Manager` / `Assessment Grader`), and fail-closed append-only `Audit Log`.
  - File-level CAS `Dataset Manifest`, single-node zero-copy hardlink dataset assembly (`storage/datasets/<digest>/`) and atomic staging commit (`storage/staging/<node_id>/`), authenticated `/data/v1/` gateway, and two-phase `deleting` Mark-and-Sweep GC.
  - Fair 4-tier priority scheduler with per-user round-robin, write-ahead Fencing leases, 5s in-memory heartbeats, 30s restart reconciliation window, Credit-free `CancelWorkUnit`, independent `ValidateProblem` (FP-1), immutable `Grade Report` + `Review Record` overlay (FP-3), `Assessment` policies & gradebook projections, and single/batch `Rejudge` with reviewed-submission protection.
- **`simulsys-node` (`Judge Node`)**:
  - Non-privileged execution binary (`127.0.0.1:2080` `/healthz` & `/readyz`, graceful `SIGTERM` drain with `Credit=0`).
  - Connects via `NodeControlService` (`Enroll` + `Connect`), manages 3 `Execution Class` capacity pools (`lightweight`, `isolated_single`, `heavy_parallel`), and runs explicitly enabled static builtin plugins behind the standard `ProblemPluginService` contract:
    - `builtin.objective` (single-choice, multi-choice, fill-in-the-blank)
    - `builtin.short_answer` (preflight + `AwaitingReview` + Rubric manual review / override)

## Prerequisites

- **Go** (`go.mod` specifies `go 1.27.3`)
- **PostgreSQL 16+** (test role requires `CREATEDB` for isolated per-test databases)
- **Buf** (`buf` on `PATH` for `buf lint`; add `protoc-gen-go` and `protoc-gen-go-grpc` on `PATH` for `buf generate`)

## Quick Start

### Build binaries
```powershell
go build ./cmd/simulsys-panel
go build ./cmd/simulsys-node
```

### Run Panel (single-node local example)
```powershell
# Optional: run migrations explicitly (Panel also runs them automatically unless --skip-auto-migrate is set)
.\simulsys-panel.exe migrate --database-url "postgres://simulsys:simulsys@127.0.0.1:55432/simulsys_test?sslmode=disable"

# Start Panel (loopback plaintext gRPC requires explicit --local-insecure-transport; cross-host requires TLS)
# Bootstrap Enrollment Token must start with sim_enroll_ and is only seeded on first start when no bootstrap token or Judge Node exists yet.
.\simulsys-panel.exe `
  --database-url "postgres://simulsys:simulsys@127.0.0.1:55432/simulsys_test?sslmode=disable" `
  --http-addr "127.0.0.1:2077" `
  --control-addr "127.0.0.1:2078" `
  --ops-addr "127.0.0.1:2079" `
  --storage-dir ".\storage" `
  --local-insecure-transport `
  --bootstrap-enrollment-token "sim_enroll_local_bootstrap_example"
```

Other Panel subcommands: `migrate`, `bootstrap-admin`, `rebuild-datasets`.

### Run Judge Node (single-node local example)
```powershell
# --data-dir and --staging-dir are checked by /readyz; Panel exposes atomic staging commit over /data/v1/.
.\simulsys-node.exe `
  --panel-addr "127.0.0.1:2078" `
  --ops-addr "127.0.0.1:2080" `
  --work-dir ".\node-work" `
  --data-dir ".\storage\datasets" `
  --staging-dir ".\storage\staging" `
  --node-name "local-node-1" `
  --enrollment-token "sim_enroll_local_bootstrap_example" `
  --enabled-plugins "builtin.objective,builtin.short_answer" `
  --local-insecure-transport
```

## Verification & Checks

```powershell
# Fast checks (go vet, architecture guardrails, and buf lint when buf is on PATH)
.\scripts\check.ps1 -Fast

# Full verification (fast checks + build + full -race PostgreSQL 16+ integration suite)
.\scripts\check.ps1

# Install local git pre-commit hook
.\scripts\install-hooks.ps1
```

See [docs/agents/dev-env.md](docs/agents/dev-env.md) for PostgreSQL Docker setup, `TEST_DATABASE_URL`, and Protobuf codegen details.

## Key Documentation

- [GLOSSARY.md](GLOSSARY.md) — Canonical domain vocabulary
- [docs/adr/](docs/adr/) — Architecture Decision Records (`ADR-0001` through `ADR-0010`)
- [CODING_STANDARDS.md](CODING_STANDARDS.md) — Code review standards and accepted Slice 1–2 exceptions
- [docs/agents/dev-env.md](docs/agents/dev-env.md) — Local test environment and verification commands
- [proto/simulsys/v1/](proto/simulsys/v1/) — Frozen `v1` Protobuf contracts (`NodeControlService`, `ProblemPluginService`, `HostService`)
