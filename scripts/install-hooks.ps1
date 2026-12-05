$ErrorActionPreference = "Stop"
$RepoRoot = Resolve-Path (Join-Path $PSScriptRoot "..")
$HookPath = Join-Path $RepoRoot ".git\hooks\pre-commit"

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
