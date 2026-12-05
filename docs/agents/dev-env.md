# Local Dev Environment & Checks

## Canonical Verification Commands
- **Fast checks** (`go vet`, `internal/archguard`, and `buf lint` when `buf` is on `PATH`):
  ```powershell
  .\scripts\check.ps1 -Fast
  ```
- **Full verification** (fast checks + build + full `-race` PostgreSQL 16+ integration suite):
  ```powershell
  .\scripts\check.ps1
  ```
- **Protobuf drift check** (requires `buf`, regenerates `gen/`, and fails if `git status --porcelain -- gen/` reports changes):
  ```powershell
  .\scripts\check.ps1 -Fast -ProtoCheck
  ```
- **Install local pre-commit hook** (writes/overwrites `pre-commit` in `git rev-parse --git-path hooks`, running `go vet`, `internal/archguard`, and `buf lint` when `buf` is on `PATH`):
  ```powershell
  .\scripts\install-hooks.ps1
  ```

## PostgreSQL 16+ Test Database
Integration tests run against a real PostgreSQL 16+ instance; `internal/testkit/pg.go` creates isolated per-test databases, so the configured role must have `CREATEDB` permission.
- Default DSN (override via `TEST_DATABASE_URL`): `postgres://simulsys:simulsys@127.0.0.1:55432/simulsys_test?sslmode=disable`
- Local Docker container (`simulsys-pg16`, `postgres:16-alpine`):
  - Start existing container: `docker start simulsys-pg16`
  - Create if absent: `docker run -d --name simulsys-pg16 -e POSTGRES_USER=simulsys -e POSTGRES_PASSWORD=simulsys -e POSTGRES_DB=simulsys_test -p 127.0.0.1:55432:5432 postgres:16-alpine`
  - Readiness check: `docker exec simulsys-pg16 pg_isready -U simulsys -d simulsys_test`

## Toolchain Notes
- **Protobuf**: Generate Go stubs with `buf generate`; `buf`, `protoc-gen-go`, and `protoc-gen-go-grpc` must be available on `PATH` (standalone `protoc` is not required by `buf.gen.yaml`).
- **Persistence**: Uniform hand-written typed `pgx/v5` repositories (`sqlc` is optional per `ADR-0009`).
- **Windows PowerShell 5.1**: Chain commands with `;` and check `$LASTEXITCODE` instead of `&&`/`||`.
- **Cross-harness handoffs**: When switching between harnesses (e.g., Antigravity <-> `omp`), use the `/handoff` skill to capture the pinned SHA, completed tickets, and active exceptions before switching.
