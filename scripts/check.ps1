param(
    [switch]$Fast,
    [switch]$Short,
    [switch]$ProtoCheck,
    [switch]$StrictPython,
    [switch]$StrictWeb,
    [int]$GoParallelism = 0
)

$ErrorActionPreference = "Stop"
if ($PSBoundParameters.ContainsKey("GoParallelism") -and $GoParallelism -lt 1) {
    [Console]::Error.WriteLine("-GoParallelism must be a positive integer.")
    exit 1
}
$RepoRoot = Resolve-Path (Join-Path $PSScriptRoot "..")
Push-Location $RepoRoot

function Resolve-SimulsysPython {
    param([string]$Root)

    $sdkSrc = Join-Path $Root "sdk\python\src"
    $candidates = New-Object System.Collections.Generic.List[string]
    if ($env:SIMULSYS_PYTHON_BIN) {
        $candidates.Add($env:SIMULSYS_PYTHON_BIN)
    }
    $venvWin = Join-Path $Root "sdk\python\.venv\Scripts\python.exe"
    $venvUnix = Join-Path $Root "sdk\python\.venv\bin\python"
    if (Test-Path $venvWin) { $candidates.Add($venvWin) }
    if (Test-Path $venvUnix) { $candidates.Add($venvUnix) }
    $prevGitEAP = $ErrorActionPreference
    try {
        $ErrorActionPreference = "Continue"
        $commonDir = (git -c safe.directory=* rev-parse --git-common-dir 2>$null)
        if ($LASTEXITCODE -eq 0 -and $commonDir) {
            $commonDirStr = ($commonDir | Select-Object -First 1).Trim()
            if (-not [System.IO.Path]::IsPathRooted($commonDirStr)) {
                $commonDirStr = Join-Path $Root $commonDirStr
            }
            $commonRoot = Split-Path -Parent (Resolve-Path $commonDirStr -ErrorAction SilentlyContinue)
            if ($commonRoot -and ($commonRoot -ne [string]$Root)) {
                $commonWin = Join-Path $commonRoot "sdk\python\.venv\Scripts\python.exe"
                $commonUnix = Join-Path $commonRoot "sdk\python\.venv\bin\python"
                if (Test-Path $commonWin) { $candidates.Add($commonWin) }
                if (Test-Path $commonUnix) { $candidates.Add($commonUnix) }
            }
        }
    } catch {
        # Best-effort git worktree common-dir fallback.
    } finally {
        $ErrorActionPreference = $prevGitEAP
    }
    foreach ($cmdName in @("python3", "python")) {
        $found = Get-Command $cmdName -ErrorAction SilentlyContinue
        if ($found -and $found.Source) {
            $candidates.Add($found.Source)
        }
    }

    $probe = "import sys, grpc, grpc_health.v1.health, google.protobuf, pytest; " +
             "from simulsys.v1 import problem_plugin_pb2_grpc, host_service_pb2_grpc; " +
             "import simulsys_sdk; assert sys.version_info >= (3, 10)"

    $prevPyPath = $env:PYTHONPATH
    try {
        if ($prevPyPath) {
            $env:PYTHONPATH = "$sdkSrc$([IO.Path]::PathSeparator)$prevPyPath"
        } else {
            $env:PYTHONPATH = $sdkSrc
        }

        $seen = @{}
        foreach ($cand in $candidates) {
            if (-not $cand -or $seen.ContainsKey($cand)) { continue }
            $seen[$cand] = $true
            if (-not (Test-Path $cand)) { continue }
            $prevEAP = $ErrorActionPreference
            try {
                $ErrorActionPreference = "Continue"
                $global:LASTEXITCODE = 0
                & $cand -c $probe 2>&1 | Out-Null
                if ($LASTEXITCODE -eq 0) {
                    return $cand
                }
            } catch {
                # Ignore Windows Store App Execution Aliases or broken interpreter probes and keep searching.
            } finally {
                $ErrorActionPreference = $prevEAP
            }
        }
    } finally {
        $env:PYTHONPATH = $prevPyPath
    }
    return $null
}

function Assert-PostgresAvailable {
    $defaultDsn = "postgres://simulsys:simulsys@127.0.0.1:55432/simulsys_test?sslmode=disable"
    if ([string]::IsNullOrWhiteSpace($env:TEST_DATABASE_URL)) {
        $env:TEST_DATABASE_URL = $defaultDsn
    }
    go run ./internal/testkit/pgready 2>$null
    if ($LASTEXITCODE -eq 0) { return }
    if ($env:TEST_DATABASE_URL -cne $defaultDsn) {
        throw "Cannot connect to PostgreSQL using TEST_DATABASE_URL."
    }
    if (-not (Get-Command docker -ErrorAction SilentlyContinue)) {
        throw "The default PostgreSQL test database is unavailable and Docker was not found."
    }
    docker container inspect simulsys-pg16 *> $null
    if ($LASTEXITCODE -eq 0) {
        docker start simulsys-pg16
    } else {
        docker run -d --name simulsys-pg16 `
            -e POSTGRES_USER=simulsys `
            -e POSTGRES_PASSWORD=simulsys `
            -e POSTGRES_DB=simulsys_test `
            -p 127.0.0.1:55432:5432 `
            postgres:16-alpine
    }
    if ($LASTEXITCODE -ne 0) { throw "Could not start the default PostgreSQL test database." }
    for ($attempt = 0; $attempt -lt 10; $attempt++) {
        go run ./internal/testkit/pgready 2>$null
        if ($LASTEXITCODE -eq 0) { return }
        Start-Sleep -Seconds 1
    }
    throw "The default PostgreSQL container did not become reachable using TEST_DATABASE_URL."
}

function Invoke-PythonSDKTests {
    param(
        [string]$Root,
        [string]$PythonBin
    )

    $sdkSrc = Join-Path $Root "sdk\python\src"
    $testsDir = Join-Path $Root "sdk\python\tests"
    $prevPyPath = $env:PYTHONPATH
    try {
        if ($prevPyPath) {
            $env:PYTHONPATH = "$sdkSrc$([IO.Path]::PathSeparator)$prevPyPath"
        } else {
            $env:PYTHONPATH = $sdkSrc
        }
        Write-Host "==> pytest sdk/python/tests ($PythonBin)"
        & $PythonBin -m pytest $testsDir
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    } finally {
        $env:PYTHONPATH = $prevPyPath
    }
}

$prevStrictPython = $env:SIMULSYS_STRICT_PYTHON
$prevPythonBin = $env:SIMULSYS_PYTHON_BIN
$prevGoCache = $env:GOCACHE
$hadGoFlags = Test-Path Env:GOFLAGS
$prevGoFlags = $env:GOFLAGS

function Ensure-WritableGoCache {
    param([string]$Root)
    if (-not [string]::IsNullOrWhiteSpace($env:GOCACHE)) { return }
    try {
        $defaultCache = (go env GOCACHE 2>$null | Select-Object -First 1)
        if ($defaultCache) {
            $defaultCache = $defaultCache.Trim()
            if (-not (Test-Path $defaultCache)) {
                New-Item -ItemType Directory -Path $defaultCache -Force -ErrorAction Stop | Out-Null
            }
            $probeFile = Join-Path $defaultCache ".simulsys-write-probe-$PID"
            [System.IO.File]::WriteAllText($probeFile, "ok")
            Remove-Item -Path $probeFile -Force -ErrorAction SilentlyContinue
            return
        }
    } catch {
        # Default GOCACHE is inaccessible (e.g., Windows sandbox); fall back to repo-local ignored cache.
    }
    $fallbackCache = Join-Path $Root ".gocache-tmp"
    New-Item -ItemType Directory -Path $fallbackCache -Force | Out-Null
    $env:GOCACHE = $fallbackCache
    Write-Host "==> Using repo-local GOCACHE ($fallbackCache)"
}

try {
    if ($PSBoundParameters.ContainsKey("GoParallelism")) {
        $parallelFlag = "-p=$GoParallelism"
        if ($hadGoFlags -and -not [string]::IsNullOrWhiteSpace($env:GOFLAGS)) {
            $env:GOFLAGS = "$($env:GOFLAGS.Trim()) $parallelFlag"
        } else {
            $env:GOFLAGS = $parallelFlag
        }
        Write-Host "==> Using Go parallelism $GoParallelism (GOFLAGS: $parallelFlag)"
    }

    Ensure-WritableGoCache -Root $RepoRoot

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
            $protoChanges = git -c safe.directory=* status --porcelain -- gen/ sdk/python/src/simulsys/
            if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
            if ($protoChanges) {
                Write-Error "Generated protobuf files under gen/ or sdk/python/src/simulsys/ are out of date:`n$protoChanges"
                exit 1
            }
        }
    } elseif ($ProtoCheck) {
        Write-Error "buf is required when -ProtoCheck is set."
        exit 1
    } else {
        Write-Warning "buf not found on PATH; skipping buf lint."
    }

    if ($Fast -and -not $Short) {
        if ($StrictPython) {
            $pyBin = Resolve-SimulsysPython -Root $RepoRoot
            if (-not $pyBin) {
                Write-Error "Python 3.10+ with grpcio, grpcio-health-checking, protobuf, and pytest is required when -StrictPython is set. Create sdk/python/.venv and run: pip install -e sdk/python[dev]"
                exit 1
            }
            Invoke-PythonSDKTests -Root $RepoRoot -PythonBin $pyBin
        }
        Write-Host "==> Fast checks passed."
        exit 0
    }

    $pyBin = Resolve-SimulsysPython -Root $RepoRoot
    if ($StrictPython) {
        $env:SIMULSYS_STRICT_PYTHON = "1"
        if (-not $pyBin) {
            Write-Error "Python 3.10+ with grpcio, grpcio-health-checking, protobuf, and pytest is required when -StrictPython is set. Create sdk/python/.venv and run: pip install -e sdk/python[dev]"
            exit 1
        }
    }

    if ($pyBin) {
        $env:SIMULSYS_PYTHON_BIN = $pyBin
        Invoke-PythonSDKTests -Root $RepoRoot -PythonBin $pyBin
    } else {
        Write-Warning "Python 3.10+ with grpcio/protobuf/pytest not found; skipping sdk/python pytest and cross-language Python E2E (pass -StrictPython to fail instead of skipping)."
    }

    $pnpmCmd = Get-Command pnpm -ErrorAction SilentlyContinue
    $hasWebDeps = Test-Path (Join-Path $RepoRoot "node_modules")
    if ($pnpmCmd -and $hasWebDeps) {
        Write-Host "==> pnpm run check:workflows"
        pnpm run check:workflows
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

        Write-Host "==> pnpm run test:distribution"
        pnpm run test:distribution
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

        Write-Host "==> pnpm run test:delivery"
        pnpm run test:delivery
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

        Write-Host "==> pnpm run lint:unused"
        pnpm run lint:unused
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

        Write-Host "==> pnpm -r typecheck"
        pnpm -r typecheck
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

        Write-Host "==> pnpm -r test"
        pnpm -r test
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }
    } elseif ($StrictWeb) {
        Write-Error "pnpm and installed node_modules are required when -StrictWeb is set. Run: pnpm install --frozen-lockfile"
        exit 1
    } else {
        Write-Warning "pnpm or node_modules not found; skipping web workspace checks (pass -StrictWeb to fail instead of skipping)."
    }
    if (-not $Short) { Assert-PostgresAvailable }

    Write-Host "==> go build ./..."
    go build ./...
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    if ($Short) {
        Write-Host "==> go test -race -short -count=1 -timeout 120s ./..."
        go test -race -short -count=1 -timeout 120s ./...
        if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

        Write-Host "==> Short checks passed (PostgreSQL integration tests skipped; run .\scripts\check.ps1 before final acceptance)."
        exit 0
    }

    Write-Host "==> go test -race -count=1 ./..."
    go test -race -count=1 ./...
    if ($LASTEXITCODE -ne 0) { exit $LASTEXITCODE }

    Write-Host "==> All checks passed."
} finally {
    $env:SIMULSYS_STRICT_PYTHON = $prevStrictPython
    $env:SIMULSYS_PYTHON_BIN = $prevPythonBin
    $env:GOCACHE = $prevGoCache
    if ($hadGoFlags) {
        $env:GOFLAGS = $prevGoFlags
    } else {
        Remove-Item Env:GOFLAGS -ErrorAction SilentlyContinue
    }
    Pop-Location
}
