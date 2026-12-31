#Requires -Version 7.3
<#
.SYNOPSIS
Watch all GitHub Actions runs for a pushed branch tip. Requires gh and Node.js.
.DESCRIPTION
Commit defaults to HEAD and Branch to the checked-out branch. To distinguish
repeated pushes of the same SHA, capture Since in UTC immediately before push.
The registration window stays open even if the required push run is green.
Main requires the Main workflow; candidates require CI. Every matching run must succeed.
.EXAMPLE
pwsh -File scripts/watch-ci.ps1 -Commit $sha -Branch main -Since $beforePush
#>
[CmdletBinding()]
param(
    [ValidatePattern('^[0-9A-Fa-f]{40}$')][string]$Commit,
    [ValidateNotNullOrEmpty()][string]$Branch,
    [DateTimeOffset]$Since,
    [ValidateRange(0, 3600)][int]$RegistrationSeconds = 60,
    [ValidateRange(0.01, 300)][double]$PollSeconds = 10,
    [ValidateRange(1, 86400)][int]$TimeoutSeconds = 3600
)

$ErrorActionPreference = 'Stop'
$clock = [Diagnostics.Stopwatch]::StartNew()
try {
    . (Join-Path $PSScriptRoot 'watch-ci-core.ps1')
    if (!$Commit) { $Commit = git -C $PSScriptRoot rev-parse --verify 'HEAD^{commit}' 2>$null }
    if ($Commit -notmatch '^[0-9a-f]{40}$') { throw 'Cannot resolve HEAD to a full commit SHA.' }
    $Commit = $Commit.ToLowerInvariant()
    if (!$Branch) { $Branch = git -C $PSScriptRoot symbolic-ref --quiet --short HEAD 2>$null }
    if (!$Branch) { throw 'Specify -Branch for a detached HEAD.' }
    $gh = (Get-Command gh -CommandType Application -ErrorAction Stop | Select-Object -First 1).Source
    Invoke-CIWatch -Commit $Commit -Branch $Branch -Since $Since -RegistrationSeconds $RegistrationSeconds `
        -PollSeconds $PollSeconds -TimeoutSeconds $TimeoutSeconds -Clock $clock `
        -Sleep { param($Milliseconds) Start-Sleep -Milliseconds $Milliseconds } `
        -Request { param($Arguments, $Limit) Invoke-GitHubProcess $gh $Arguments $Limit }
    exit 0
} catch {
    [Console]::Error.WriteLine($_.Exception.Message)
    exit 1
}
