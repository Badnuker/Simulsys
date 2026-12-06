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

    $HookContent = @'
#!/bin/sh
set -e

echo "[pre-commit] Running go vet, archguard, and buf lint..."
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
'@

    $Utf8NoBom = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllText($HookPath, ($HookContent -replace "`r`n", "`n"), $Utf8NoBom)
    Write-Host "Installed pre-commit hook at $HookPath"
} finally {
    Pop-Location
}
