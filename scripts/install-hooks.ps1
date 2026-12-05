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
'@

    $Utf8NoBom = New-Object System.Text.UTF8Encoding($false)
    [System.IO.File]::WriteAllText($HookPath, ($HookContent -replace "`r`n", "`n"), $Utf8NoBom)
    Write-Host "Installed pre-commit hook at $HookPath"
} finally {
    Pop-Location
}
