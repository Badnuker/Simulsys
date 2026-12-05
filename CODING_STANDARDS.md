# Coding Standards (Review Guide)

This document captures **judgement calls** enforced during `/code-review`. Mechanical rules live in `internal/archguard/guard_test.go`, `scripts/check.ps1`, and `.github/workflows/ci.yml`.

## 1. Review-Fix Discipline
- **Fix the root invariant, preserve default spec behavior**: Resolve security or concurrency findings without disabling spec-mandated defaults (such as single-node zero-copy staging rename) or deleting regression assertions.
- **Pin post-fix re-reviews to the fix range**: When re-reviewing fixes from a previous review, set the fixed point to the pre-fix commit (`<pre-fix>..HEAD`) so reviews verify the fix and catch new regressions instead of re-auditing the entire history.

## 2. Slice Scope Discipline
- **Keep future slices at the contract layer**: Honor each spec's `Out of Scope` boundary. Preserve frozen wire formats, tables, and interfaces for later slices (Slice 3–5), and activate runtime execution only for capabilities in the active slice.

## 3. Control-Plane Security Boundaries
- **Fail-closed mandatory auditing**: High-risk control-plane mutations and raw dataset exports must require a non-nil `AuditService` and abort/rollback if audit insertion fails.
- **Server-derived ownership and visibility**: Data-plane uploads, staging commits, and completion artifacts derive ownership and visibility from the live authenticated lease or evaluation context, never from caller-supplied owner fields.
- **Typed domain constants**: Use typed role and audit action constants (`store.AssessmentRole*`, `service.SubmissionAccessRole`, `auth.AuditAction*`) when branching on permissions or emitting audit records.

## 4. Accepted Exceptions & Deferrals
- **Persistence (`ADR-0009`)**: Slice 1–2 uses uniform hand-written SQL-first typed `pgx/v5` repositories across `internal/panel/store/`; `sqlc` codegen is optional rather than mandatory.
- **Prometheus `/metrics` (`ADR-0010`)**: Intentionally deferred to Slice 4 per `.scratch/slice-1-2-core-loop/spec.md`; `/healthz` and `/readyz` are active on `:2079` (Panel) and `:2080` (Judge Node).
- **Manual GC trigger endpoint**: `POST /api/v1/admin/blobs/gc` is intentionally retained for admin operations and deterministic GC verification.
- **`internal/node/runner` package name**: Kept as-is in Slice 1–2 to avoid cross-package import churn; new node subcomponents should follow `GLOSSARY.md` terms.
