$ErrorActionPreference = "Stop"
$RepoRoot = Resolve-Path (Join-Path $PSScriptRoot "..")
Push-Location $RepoRoot

try {
    $HooksDir = (git rev-parse --git-path hooks).Trim()
    if ($LASTEXITCODE -ne 0 -or -not $HooksDir) {
        Write-Error "Unable to resolve git hooks directory."
        exit 1
    }
    if (-not [System.IO.Path]::IsPathRooted($HooksDir)) {
        $HooksDir = Join-Path $RepoRoot $HooksDir
    }
    if (-not (Test-Path $HooksDir)) {
        New-Item -ItemType Directory -Path $HooksDir -Force | Out-Null
    }
    $HookPath = Join-Path $HooksDir "pre-commit"
    $MessagePath = Join-Path $HooksDir "commit-msg"
    $MessageHook = @'
#!/bin/sh
set -eu
# Linked worktrees share hooks, including checkouts predating the policy.
if [ -f scripts/check-commit-message.mjs ]; then
  if git rev-parse -q --verify MERGE_HEAD >/dev/null && grep -q '^Merge ' "$1"; then
    exit 0
  fi
  exec node scripts/check-commit-message.mjs --file "$1"
fi
'@
    $MessageHook = ($MessageHook -replace "`r`n", "`n") + "`n"
    if ((Test-Path -LiteralPath $MessagePath) -and
        [System.IO.File]::ReadAllText($MessagePath) -cne $MessageHook) {
        throw "Existing commit-msg hook differs. Reconcile it manually before installing."
    }

    $HookContent = @'
#!/bin/sh
set -e

echo "[pre-commit] Running gofmt, go vet, archguard, and buf lint..."
staged_go=$(git diff --cached --name-only --diff-filter=ACM -- '*.go' ':!gen/' 2>/dev/null || true)
if [ -n "$staged_go" ]; then
  unformatted=$(gofmt -l $staged_go)
  if [ -n "$unformatted" ]; then
    echo "[pre-commit] Unformatted Go files (run gofmt -w):"
    echo "$unformatted"
    exit 1
  fi
fi
go vet ./...
go test -count=1 ./internal/archguard
if command -v buf >/dev/null 2>&1; then
  buf lint
fi

staged_py=$(git diff --cached --name-only -- sdk/python/ plugins/python_reference/ testdata/sdk_conformance/ 2>/dev/null || true)
if [ -n "$staged_py" ]; then
  py_bin=""
  for cand in "sdk/python/.venv/Scripts/python.exe" "sdk/python/.venv/bin/python"; do
    if [ -x "$cand" ] || [ -f "$cand" ]; then
      py_bin="$cand"
      break
    fi
  done
  if [ -z "$py_bin" ]; then
    common_dir=$(git rev-parse --git-common-dir 2>/dev/null || true)
    if [ -n "$common_dir" ]; then
      common_root=$(dirname "$common_dir")
      for cand in "$common_root/sdk/python/.venv/Scripts/python.exe" "$common_root/sdk/python/.venv/bin/python"; do
        if [ -x "$cand" ] || [ -f "$cand" ]; then
          py_bin="$cand"
          break
        fi
      done
    fi
  fi
  if [ -n "$py_bin" ]; then
    echo "[pre-commit] Running pytest sdk/python/tests..."
    PYTHONPATH="sdk/python/src${PYTHONPATH:+:$PYTHONPATH}" "$py_bin" -m pytest -q sdk/python/tests
  fi
fi

staged_web=$(git diff --cached --name-only -- web/ package.json pnpm-workspace.yaml 2>/dev/null || true)
if [ -n "$staged_web" ] && command -v pnpm >/dev/null 2>&1 && [ -d "node_modules" ]; then
  echo "[pre-commit] Running web unused-file check, typecheck, and unit tests..."
  pnpm run lint:unused
  pnpm -r typecheck
  pnpm -r test
fi
'@

    $Utf8NoBom = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllText($HookPath, ($HookContent -replace "`r`n", "`n"), $Utf8NoBom)
    [System.IO.File]::WriteAllText($MessagePath, $MessageHook, $Utf8NoBom)
    if ($env:OS -ne "Windows_NT") {
        chmod +x $HookPath $MessagePath
        if ($LASTEXITCODE -ne 0) { throw "Cannot make Git hooks executable." }
    }
    if ($env:OS -eq "Windows_NT") {
        git config core.longpaths true 2>$null
    }
    Write-Host "Installed pre-commit and commit-msg in $HooksDir"
} finally {
    Pop-Location
}
