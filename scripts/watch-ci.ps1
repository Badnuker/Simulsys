#Requires -Version 7.3
<#
.SYNOPSIS
Watch a GitHub Actions run or gate a pushed Simulsys branch tip. Requires gh and Node.js.
.DESCRIPTION
Commit defaults to HEAD and Branch to the checked-out branch. To distinguish
repeated pushes of the same SHA, capture Since in UTC immediately before push.
The registration window stays open even if the required push run is green.
Main requires the Main workflow; candidates require CI. Every matching run must succeed.
.PARAMETER RunId
Watch just this run, including a manual dispatch. This is not a branch push gate.
.PARAMETER Progress
Report job changes, active and failed steps, and elapsed seconds. Compare a running
matrix step with successful siblings in this attempt. Summarize failed jobs immediately.
.PARAMETER StallSeconds
Report a still-running step once at this age (default 300 seconds). Does not cancel it.
.PARAMETER Json
Write one JSON object per event (run, job, step, stall, failure, complete or error).
For each runId use the last attempt and status. Only exit code 0 signifies success.
.EXAMPLE
pwsh -File scripts/watch-ci.ps1 -Commit $sha -Branch main -Since $beforePush -Progress
.EXAMPLE
pwsh -File scripts/watch-ci.ps1 -RunId 52909992194 -Progress -Json
#>
[CmdletBinding(DefaultParameterSetName = 'Push')]
param(
    [Parameter(ParameterSetName = 'Run', Mandatory)]
    [ValidatePattern('\A[1-9][0-9]{0,15}\z')][string]$RunId,
    [Parameter(ParameterSetName = 'Push')]
    [ValidatePattern('\A[0-9A-Fa-f]{40}\z')][string]$Commit,
    [Parameter(ParameterSetName = 'Push')][ValidateNotNullOrEmpty()][string]$Branch,
    [Parameter(ParameterSetName = 'Push')][Nullable[DateTimeOffset]]$Since,
    [Parameter(ParameterSetName = 'Push')][ValidateRange(0, 3600)][int]$RegistrationSeconds = 60,
    [switch]$Progress,
    [switch]$Json,
    [ValidateRange(1, 86400)][int]$StallSeconds = 300,
    [ValidateRange(0.01, 300)][double]$PollSeconds = 10,
    [ValidateRange(1, 86400)][int]$TimeoutSeconds = 3600
)

$ErrorActionPreference = 'Stop'
$startedAt = [DateTimeOffset]::UtcNow
$clock = [Diagnostics.Stopwatch]::StartNew()
. (Join-Path $PSScriptRoot 'watch-ci-core.ps1')
try {
    if (!$RunId) {
        if (!$Commit) { $Commit = git -C $PSScriptRoot rev-parse --verify 'HEAD^{commit}' 2>$null }
        if ($Commit -notmatch '\A[0-9a-f]{40}\z') { throw 'Cannot resolve HEAD to a full commit SHA.' }
        $Commit = $Commit.ToLowerInvariant()
        if (!$Branch) { $Branch = git -C $PSScriptRoot symbolic-ref --quiet --short HEAD 2>$null }
        if (!$Branch) { throw 'Specify -Branch for a detached HEAD.' }
    }
    $gh = (Get-Command gh -CommandType Application -ErrorAction Stop | Select-Object -First 1).Source
    Invoke-CIWatch -RunId $RunId -Commit $Commit -Branch $Branch -Since $Since -RegistrationSeconds $RegistrationSeconds `
        -Progress:$Progress -Json:$Json -StallSeconds $StallSeconds -StartedAt $startedAt `
        -PollSeconds $PollSeconds -TimeoutSeconds $TimeoutSeconds -Clock $clock `
        -Sleep { param($Milliseconds) Start-Sleep -Milliseconds $Milliseconds } `
        -Request { param($Arguments, $Limit) Invoke-GitHubProcess $gh $Arguments $Limit }
    exit 0
} catch {
    # Conversion and parsing errors can include untrusted response text.
    $message = if ($_.Exception.GetType() -eq [Management.Automation.RuntimeException]) {
        $_.Exception.Message
    } elseif ($_.Exception -is [Management.Automation.CommandNotFoundException]) {
        'Install Git and GitHub CLI (gh) to watch CI.'
    } else { 'Cannot watch CI. Check the GitHub response and local tools.' }
    if ($Json) { Write-CIEvent error -Status error -Message $message }
    else { [Console]::Error.WriteLine($message) }
    exit 1
}
