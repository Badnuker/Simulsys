[CmdletBinding()]
param(
    [int]$GoParallelism = 0
)

$ErrorActionPreference = "Stop"
if ($PSBoundParameters.ContainsKey("GoParallelism") -and $GoParallelism -lt 1) {
    [Console]::Error.WriteLine("-GoParallelism must be a positive integer.")
    exit 1
}

$RepoRoot = (Resolve-Path (Join-Path $PSScriptRoot "..")).Path
$LogDir = Join-Path $RepoRoot "dist\check-delivery"
$Summarizer = Join-Path $PSScriptRoot "summarize-test-logs.mjs"
$CheckScript = Join-Path $PSScriptRoot "check.ps1"
$script:GoParallelismRequested = $PSBoundParameters.ContainsKey("GoParallelism")

function Resolve-PwshPath {
    $process = Get-Process -Id $PID -ErrorAction SilentlyContinue
    if ($process -and $process.Path) {
        $leaf = Split-Path -Leaf $process.Path
        if ($leaf -match '^pwsh(\.exe)?$') { return $process.Path }
    }
    $command = Get-Command pwsh -ErrorAction SilentlyContinue | Select-Object -First 1
    if ($command -and $command.Source) { return $command.Source }
    return $null
}

function Show-StepSummary {
    param(
        [string]$LogPath,
        [int]$ExitCode
    )

    $node = Get-Command node -ErrorAction SilentlyContinue | Select-Object -First 1
    if (-not $node -or -not (Test-Path -LiteralPath $Summarizer)) {
        Write-Host "Full log: $LogPath"
        return
    }

    $prevEAP = $ErrorActionPreference
    try {
        $ErrorActionPreference = "Continue"
        & node $Summarizer --exit-code $ExitCode --max-failures 15 --sanitize-log $LogPath
        if ($LASTEXITCODE -ne 0) {
            Write-Host "Full log: $LogPath"
        }
    } finally {
        $ErrorActionPreference = $prevEAP
    }
}

function Invoke-DeliveryStep {
    param(
        [string]$Name,
        [string]$LogPath,
        [scriptblock]$Command
    )

    Write-Host "==> $Name"
    if (Test-Path -LiteralPath $LogPath) {
        Remove-Item -LiteralPath $LogPath -Force
    }

    $prevEAP = $ErrorActionPreference
    $hadNativePreference = Test-Path Variable:PSNativeCommandUseErrorActionPreference
    $prevNativePreference = $null
    if ($hadNativePreference) {
        $prevNativePreference = $PSNativeCommandUseErrorActionPreference
        $PSNativeCommandUseErrorActionPreference = $false
    }

    $exitCode = 1
    try {
        $ErrorActionPreference = "Continue"
        $global:LASTEXITCODE = 0
        & $Command *> $LogPath
        $exitCode = if ($null -eq $LASTEXITCODE) { 0 } else { [int]$LASTEXITCODE }
    } finally {
        $ErrorActionPreference = $prevEAP
        if ($hadNativePreference) {
            $PSNativeCommandUseErrorActionPreference = $prevNativePreference
        }
    }

    Show-StepSummary -LogPath $LogPath -ExitCode $exitCode
    if ($exitCode -ne 0) {
        Write-Host "==> FAILED: $Name (exit code $exitCode)"
        exit $exitCode
    }
}

if (-not (Get-Command pnpm -ErrorAction SilentlyContinue)) {
    [Console]::Error.WriteLine("pnpm was not found on PATH.")
    exit 1
}
$pwshPath = Resolve-PwshPath
if (-not $pwshPath) {
    [Console]::Error.WriteLine("pwsh was not found.")
    exit 1
}
if (-not (Test-Path -LiteralPath $CheckScript)) {
    [Console]::Error.WriteLine("Missing scripts/check.ps1.")
    exit 1
}

Set-Location -LiteralPath $RepoRoot
New-Item -ItemType Directory -Path $LogDir -Force | Out-Null
$buildLog = Join-Path $LogDir "pnpm-build.log"
$checkLog = Join-Path $LogDir "check.log"
$dockerLog = Join-Path $LogDir "distribution-docker.log"
$e2eLog = Join-Path $LogDir "e2e.log"
foreach ($oldLog in @($buildLog, $checkLog, $dockerLog, $e2eLog)) {
    if (Test-Path -LiteralPath $oldLog) {
        Remove-Item -LiteralPath $oldLog -Force -ErrorAction SilentlyContinue
    }
}

Write-Host "==> Delivery logs: $LogDir"

$checkArguments = @("-NoLogo", "-NoProfile", "-File", $CheckScript)
if ($script:GoParallelismRequested) {
    $checkArguments += @("-GoParallelism", [string]$GoParallelism)
}

Invoke-DeliveryStep -Name "pnpm -r build" -LogPath $buildLog -Command {
    & pnpm -r build
}

Invoke-DeliveryStep -Name "scripts/check.ps1 (full)" -LogPath $checkLog -Command {
    & $pwshPath @checkArguments
}

Invoke-DeliveryStep -Name "pnpm run test:distribution:docker" -LogPath $dockerLog -Command {
    & pnpm run test:distribution:docker
}

Invoke-DeliveryStep -Name "pnpm --filter @simulsys/e2e test:e2e" -LogPath $e2eLog -Command {
    $previousDelivery = $env:SIMULSYS_DELIVERY
    try {
        $env:SIMULSYS_DELIVERY = '1'
        & pnpm --filter "@simulsys/e2e" test:e2e
    } finally {
        $env:SIMULSYS_DELIVERY = $previousDelivery
    }
}

Write-Host "==> Delivery checks passed."
exit 0
