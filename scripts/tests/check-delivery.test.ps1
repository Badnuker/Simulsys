$ErrorActionPreference = "Stop"

$repoRoot = Split-Path -Parent (Split-Path -Parent $PSScriptRoot)
$checkScript = Join-Path $repoRoot "scripts\check.ps1"
$deliveryScript = Join-Path $repoRoot "scripts\check-delivery.ps1"
$summarizer = Join-Path $repoRoot "scripts\summarize-test-logs.mjs"
$pwshPath = (Get-Process -Id $PID).Path

$tempRoot = Join-Path ([IO.Path]::GetTempPath()) ("simulsys-gates-" + [Guid]::NewGuid().ToString("N"))
$fakeBin = Join-Path $tempRoot "bin"
$fakeGoCache = Join-Path $tempRoot "gocache"
New-Item -ItemType Directory -Path $fakeBin, $fakeGoCache -Force | Out-Null

$originalPath = $env:PATH
$hadGoFlags = Test-Path Env:GOFLAGS
$originalGoFlags = $env:GOFLAGS
$hadGoCache = Test-Path Env:GOCACHE
$originalGoCache = $env:GOCACHE
$hadFailGo = Test-Path Env:SIMULSYS_TEST_FAIL_GO
$originalFailGo = $env:SIMULSYS_TEST_FAIL_GO
$hadTrace = Test-Path Env:SIMULSYS_TEST_TRACE
$originalTrace = $env:SIMULSYS_TEST_TRACE

$script:failures = New-Object System.Collections.Generic.List[string]
$script:assertions = 0

function Assert-True {
    param([bool]$Condition, [string]$Message)
    $script:assertions++
    if (-not $Condition) {
        $script:failures.Add($Message)
        Write-Host "FAIL: $Message"
    }
}

function Assert-Equal {
    param($Actual, $Expected, [string]$Message)
    Assert-True ($Actual -eq $Expected) "$Message (expected: $Expected; actual: $Actual)"
}

function Write-Utf8NoBom {
    param([string]$Path, [string]$Content)
    [IO.File]::WriteAllText($Path, $Content, (New-Object System.Text.UTF8Encoding($false)))
}

try {
    # Fake Go and buf for check.ps1. Fake Go records GOFLAGS for every invocation.
    Write-Utf8NoBom (Join-Path $fakeBin "go.cmd") @'
@echo off
>>"%SIMULSYS_TEST_TRACE%" echo go %* ^| GOFLAGS=%GOFLAGS%
if /i "%~1"=="%SIMULSYS_TEST_FAIL_GO%" exit /b 7
exit /b 0
'@
    Write-Utf8NoBom (Join-Path $fakeBin "buf.cmd") @'
@echo off
exit /b 0
'@

    $env:PATH = "$fakeBin;$originalPath"
    $env:GOCACHE = $fakeGoCache
    $trace = Join-Path $tempRoot "check-trace.log"
    $env:SIMULSYS_TEST_TRACE = $trace

    # 1. -GoParallelism appends -p=N to existing GOFLAGS and restores env.
    Write-Utf8NoBom $trace ""
    $env:GOFLAGS = "--mod=mod -tags=demo"
    $global:LASTEXITCODE = 0
    & $checkScript -Fast -GoParallelism 3 *> $null
    $code = $LASTEXITCODE
    $lines = @(Get-Content -LiteralPath $trace | Where-Object { $_ -ne "" })
    Assert-Equal $code 0 "check.ps1 -Fast -GoParallelism exits 0"
    Assert-Equal $lines.Count 2 "check.ps1 runs vet and archguard Go operations"
    Assert-True ($lines[0] -match "GOFLAGS=--mod=mod -tags=demo -p=3$") "go vet receives existing GOFLAGS plus -p=3: $($lines[0])"
    Assert-True ($lines[1] -match "GOFLAGS=--mod=mod -tags=demo -p=3$") "go test receives existing GOFLAGS plus -p=3: $($lines[1])"
    Assert-Equal $env:GOFLAGS "--mod=mod -tags=demo" "GOFLAGS restored after success"
    Assert-Equal $env:GOCACHE $fakeGoCache "GOCACHE restored"

    # 2. Default behavior is unchanged when -GoParallelism is omitted.
    Write-Utf8NoBom $trace ""
    $env:GOFLAGS = "--mod=mod"
    $global:LASTEXITCODE = 0
    & $checkScript -Fast *> $null
    $code = $LASTEXITCODE
    $lines = @(Get-Content -LiteralPath $trace | Where-Object { $_ -ne "" })
    Assert-Equal $code 0 "default check.ps1 -Fast exits 0"
    Assert-Equal $lines.Count 2 "default check.ps1 runs Go operations"
    Assert-True (($lines | Where-Object { $_ -notmatch "GOFLAGS=--mod=mod$" }).Count -eq 0) "default GOFLAGS unchanged for all Go operations"
    Assert-Equal $env:GOFLAGS "--mod=mod" "GOFLAGS restored in default mode"

    # 3. Unset GOFLAGS is restored as unset.
    Remove-Item Env:GOFLAGS -ErrorAction SilentlyContinue
    Write-Utf8NoBom $trace ""
    $global:LASTEXITCODE = 0
    & $checkScript -Fast -GoParallelism 2 *> $null
    $code = $LASTEXITCODE
    $lines = @(Get-Content -LiteralPath $trace | Where-Object { $_ -ne "" })
    Assert-Equal $code 0 "check.ps1 with unset GOFLAGS exits 0"
    Assert-True (($lines | Where-Object { $_ -notmatch "GOFLAGS=-p=2$" }).Count -eq 0) "unset GOFLAGS becomes -p=2 for all Go operations"
    Assert-True (-not (Test-Path Env:GOFLAGS)) "GOFLAGS restored as unset"

    # 4. Failure exits with Go's code and still restores GOFLAGS.
    $env:GOFLAGS = "--mod=mod"
    $env:SIMULSYS_TEST_FAIL_GO = "vet"
    Write-Utf8NoBom $trace ""
    $global:LASTEXITCODE = 0
    & $checkScript -Fast -GoParallelism 2 *> $null
    $code = $LASTEXITCODE
    $lines = @(Get-Content -LiteralPath $trace | Where-Object { $_ -ne "" })
    Assert-Equal $code 7 "failed Go operation propagates exit code"
    Assert-Equal $lines.Count 1 "failed Go operation stops check"
    Assert-True ($lines[0] -match "GOFLAGS=--mod=mod -p=2$") "failing Go operation received -p=2"
    Assert-Equal $env:GOFLAGS "--mod=mod" "GOFLAGS restored after failure"
    Remove-Item Env:SIMULSYS_TEST_FAIL_GO -ErrorAction SilentlyContinue

    # 5. Non-positive parallelism is rejected before running Go.
    foreach ($bad in @(0, -1)) {
        Write-Utf8NoBom $trace ""
        $env:GOFLAGS = "--mod=mod"
        $global:LASTEXITCODE = 0
        & $checkScript -Fast -GoParallelism $bad *> $null
        $code = $LASTEXITCODE
        $lines = @(Get-Content -LiteralPath $trace | Where-Object { $_ -ne "" })
        Assert-Equal $code 1 "check.ps1 rejects -GoParallelism $bad"
        Assert-Equal $lines.Count 0 "invalid -GoParallelism $bad does not run Go"
        Assert-Equal $env:GOFLAGS "--mod=mod" "GOFLAGS unchanged after invalid -GoParallelism $bad"
    }

    # Wrapper tests in an isolated fake repo root.
    $wrapperRoot = Join-Path $tempRoot "wrapper-root"
    $wrapperScripts = Join-Path $wrapperRoot "scripts"
    New-Item -ItemType Directory -Path $wrapperScripts -Force | Out-Null
    Copy-Item -LiteralPath $deliveryScript -Destination (Join-Path $wrapperScripts "check-delivery.ps1")
    Copy-Item -LiteralPath $summarizer -Destination (Join-Path $wrapperScripts "summarize-test-logs.mjs")
    Write-Utf8NoBom (Join-Path $wrapperScripts "check.ps1") @'
$joined = $args -join ' '
Add-Content -LiteralPath $env:SIMULSYS_WRAPPER_TRACE -Value ("check " + $joined).TrimEnd()
Write-Output "fake check stdout token=checkSecret"
if ($env:SIMULSYS_TEST_FAIL_STEP -eq "check") {
    [Console]::Error.WriteLine("Error: check failed token=checkSecret")
    exit 12
}
exit 0
'@
    Write-Utf8NoBom (Join-Path $fakeBin "pnpm.cmd") @'
@echo off
>>"%SIMULSYS_WRAPPER_TRACE%" echo pnpm %*
if /i "%SIMULSYS_TEST_FAIL_STEP%"=="build" if "%1"=="-r" goto failbuild
if /i "%SIMULSYS_TEST_FAIL_STEP%"=="docker" if "%2"=="test:distribution:docker" exit /b 14
if /i "%SIMULSYS_TEST_FAIL_STEP%"=="e2e" if "%3"=="test:e2e" goto faile2e
echo fake pnpm success
exit /b 0
:failbuild
echo Error: Authorization: Bearer buildSecret
exit /b 11
:faile2e
echo Error: token=e2eSecret
exit /b 13
'@

    $wrapperTrace = Join-Path $tempRoot "wrapper-trace.log"
    $env:SIMULSYS_WRAPPER_TRACE = $wrapperTrace
    $wrapperScript = Join-Path $wrapperScripts "check-delivery.ps1"
    $logDir = Join-Path $wrapperRoot "dist\check-delivery"

    function Invoke-WrapperCase {
        param(
            [string[]]$Arguments,
            [string]$FailStep = "",
            [int]$ExpectedExit,
            [string]$Label
        )
        Write-Utf8NoBom $wrapperTrace ""
        if ($FailStep) { $env:SIMULSYS_TEST_FAIL_STEP = $FailStep }
        else { Remove-Item Env:SIMULSYS_TEST_FAIL_STEP -ErrorAction SilentlyContinue }
        if (Test-Path -LiteralPath $logDir) {
            Remove-Item -LiteralPath $logDir -Recurse -Force
        }
        $global:LASTEXITCODE = 0
        $output = & $pwshPath -NoLogo -NoProfile -File $wrapperScript @Arguments 2>&1 | Out-String
        $code = $LASTEXITCODE
        $traceLines = @(Get-Content -LiteralPath $wrapperTrace | Where-Object { $_ -ne "" })
        return [pscustomobject]@{
            Output = $output
            Code = $code
            Trace = $traceLines
            ExpectedExit = $ExpectedExit
            Label = $Label
        }
    }

    # 6. Sequential success with -GoParallelism forwarded to check.ps1.
    $result = Invoke-WrapperCase -Arguments @("-GoParallelism", "2") -ExpectedExit 0 -Label "wrapper success"
    Assert-Equal $result.Code 0 "delivery wrapper exits 0 on success"
    Assert-Equal $result.Trace.Count 4 "delivery wrapper runs build, check, Docker tests and e2e"
    Assert-Equal $result.Trace[0] "pnpm -r build" "wrapper build command"
    Assert-Equal $result.Trace[1] "check -GoParallelism 2" "wrapper forwards -GoParallelism to check.ps1"
    Assert-Equal $result.Trace[2] "pnpm run test:distribution:docker" "wrapper distribution command"
    Assert-Equal $result.Trace[3] "pnpm --filter @simulsys/e2e test:e2e" "wrapper e2e command"
    Assert-True ($result.Output -match "Result: PASSED") "wrapper displays compact passing summary"
    Assert-True (Test-Path -LiteralPath (Join-Path $logDir "pnpm-build.log")) "build log stored under ignored dist path"
    Assert-True (Test-Path -LiteralPath (Join-Path $logDir "check.log")) "check log stored under ignored dist path"
    Assert-True (Test-Path -LiteralPath (Join-Path $logDir "e2e.log")) "e2e log stored under ignored dist path"

    # 7. Without -GoParallelism, check.ps1 gets no extra argument.
    $result = Invoke-WrapperCase -Arguments @() -ExpectedExit 0 -Label "wrapper success default"
    Assert-Equal $result.Code 0 "delivery wrapper default exits 0"
    Assert-Equal $result.Trace[1] "check" "wrapper does not pass -GoParallelism by default"

    # 8. Build failure fails fast with original exit code and redacted output/log.
    $result = Invoke-WrapperCase -Arguments @("-GoParallelism", "2") -FailStep "build" -ExpectedExit 11 -Label "wrapper build fail"
    Assert-Equal $result.Code 11 "wrapper propagates build exit code"
    Assert-Equal $result.Trace.Count 1 "build failure stops before check and e2e"
    Assert-True ($result.Output -notmatch "buildSecret") "wrapper summary does not leak build secret"
    Assert-True ($result.Output -match "\[REDACTED\]") "wrapper summary redacts build secret"
    $storedBuildLog = Get-Content -LiteralPath (Join-Path $logDir "pnpm-build.log") -Raw
    Assert-True ($storedBuildLog -notmatch "buildSecret") "stored build log is sanitized"

    # 9. Check failure fails fast with original exit code.
    $result = Invoke-WrapperCase -Arguments @() -FailStep "check" -ExpectedExit 12 -Label "wrapper check fail"
    Assert-Equal $result.Code 12 "wrapper propagates check exit code"
    Assert-Equal $result.Trace.Count 2 "check failure stops before e2e"
    Assert-True ($result.Output -notmatch "checkSecret") "wrapper summary does not leak check secret"
    $storedCheckLog = Get-Content -LiteralPath (Join-Path $logDir "check.log") -Raw
    Assert-True ($storedCheckLog -notmatch "checkSecret") "stored check log is sanitized"

    $result = Invoke-WrapperCase -Arguments @() -FailStep "docker" -ExpectedExit 14 -Label "wrapper Docker fail"
    Assert-Equal $result.Code 14 "wrapper propagates distribution test exit code"
    Assert-True (-not (Test-Path -LiteralPath (Join-Path $logDir "e2e.log"))) "Docker failure prevents e2e"

    # 10. E2E failure fails with original exit code and redacts output.
    $result = Invoke-WrapperCase -Arguments @() -FailStep "e2e" -ExpectedExit 13 -Label "wrapper e2e fail"
    Assert-Equal $result.Code 13 "wrapper propagates e2e exit code"
    Assert-Equal $result.Trace.Count 4 "e2e failure occurs after build, check and Docker tests"
    Assert-True ($result.Output -notmatch "e2eSecret") "wrapper summary does not leak e2e secret"
    Assert-True ($result.Output -match "FAILED: pnpm --filter @simulsys/e2e test:e2e \(exit code 13\)") "wrapper reports failed step"

    # 11. Invalid -GoParallelism rejected before any step.
    $result = Invoke-WrapperCase -Arguments @("-GoParallelism", "0") -ExpectedExit 1 -Label "wrapper invalid"
    Assert-Equal $result.Code 1 "wrapper rejects -GoParallelism 0"
    Assert-Equal $result.Trace.Count 0 "wrapper invalid option runs no steps"
    Assert-True ($result.Output -notmatch "pnpm|check") "wrapper invalid option runs no summary"
}
finally {
    $env:PATH = $originalPath
    if ($hadGoFlags) { $env:GOFLAGS = $originalGoFlags } else { Remove-Item Env:GOFLAGS -ErrorAction SilentlyContinue }
    if ($hadGoCache) { $env:GOCACHE = $originalGoCache } else { Remove-Item Env:GOCACHE -ErrorAction SilentlyContinue }
    if ($hadFailGo) { $env:SIMULSYS_TEST_FAIL_GO = $originalFailGo } else { Remove-Item Env:SIMULSYS_TEST_FAIL_GO -ErrorAction SilentlyContinue }
    if ($hadTrace) { $env:SIMULSYS_TEST_TRACE = $originalTrace } else { Remove-Item Env:SIMULSYS_TEST_TRACE -ErrorAction SilentlyContinue }
    Remove-Item Env:SIMULSYS_WRAPPER_TRACE -ErrorAction SilentlyContinue
    Remove-Item Env:SIMULSYS_TEST_FAIL_STEP -ErrorAction SilentlyContinue
    if (Test-Path -LiteralPath $tempRoot) {
        Remove-Item -LiteralPath $tempRoot -Recurse -Force -ErrorAction SilentlyContinue
    }
}

if ($script:failures.Count -gt 0) {
    Write-Host "FAILED: $($script:failures.Count) of $($script:assertions) assertions failed."
    exit 1
}
Write-Host "Passed: $($script:assertions) assertions."
exit 0
