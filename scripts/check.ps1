param(
    [switch]$Fast,
    [switch]$ProtoCheck
)

$ErrorActionPreference = "Stop"
$RepoRoot = Resolve-Path (Join-Path $PSScriptRoot "..")
Push-Location $RepoRoot

try {
    Write-Host "==> go vet ./..."
    go vet ./...
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    Write-Host "==> go test -count=1 ./internal/archguard"
    go test -count=1 ./internal/archguard
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    if (Get-Command buf -ErrorAction SilentlyContinue) {
        Write-Host "==> buf lint"
        buf lint
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

        if ($ProtoCheck) {
            Write-Host "==> buf generate (drift check)"
            buf generate
            if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
            $protoChanges = git status --porcelain -- gen/
            if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
            if ($protoChanges) {
                Write-Error "Generated protobuf files under gen/ are out of date:`n$protoChanges"
                exit 1
            }
        }
    } elseif ($ProtoCheck) {
        Write-Error "buf is required when -ProtoCheck is set."
        exit 1
    } else {
        Write-Warning "buf not found on PATH; skipping buf lint."
    }

    if ($Fast) {
        Write-Host "==> Fast checks passed."
        exit 0
    }

    if (-not $env:TEST_DATABASE_URL) {
        $env:TEST_DATABASE_URL = "postgres://simulsys:simulsys@127.0.0.1:55432/simulsys_test?sslmode=disable"
    }

    Write-Host "==> go build ./..."
    go build ./...
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    Write-Host "==> go test -race -count=1 -timeout 300s ./..."
    go test -race -count=1 -timeout 300s ./...
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    Write-Host "==> All checks passed."
} finally {
    Pop-Location
}
