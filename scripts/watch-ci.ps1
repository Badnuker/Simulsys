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
$repo = 'repos/{owner}/{repo}'
$clock = [Diagnostics.Stopwatch]::StartNew()

function Get-RemainingMilliseconds {
    $left = 1000 * $TimeoutSeconds - $clock.ElapsedMilliseconds
    if ($left -le 0) { throw 'CI watch timed out.' }
    return $left
}

function Wait-Poll {
    Start-Sleep -Milliseconds ([Math]::Min([long]($PollSeconds * 1000), (Get-RemainingMilliseconds)))
}

# Poll short GETs rather than starting a long, sequential `gh run watch` per
# workflow. A broken connection never loses the other runs or resets the clock.
function Invoke-GitHub([string[]]$Arguments) {
    for ($attempt = 1; $attempt -le 3; $attempt++) {
        $process = [Diagnostics.Process]::new()
        try {
            $info = $process.StartInfo
            $info.FileName = $gh
            $info.WorkingDirectory = $PSScriptRoot
            $info.UseShellExecute = $false
            $info.Environment['GH_PROMPT_DISABLED'] = '1'
            $info.RedirectStandardOutput = $true
            $info.RedirectStandardError = $true
            $info.StandardOutputEncoding = [Text.Encoding]::UTF8
            $info.ArgumentList.Add('api')
            foreach ($argument in $Arguments) { $info.ArgumentList.Add($argument) }
            $limit = [Math]::Min(30000L, (Get-RemainingMilliseconds))
            [void]$process.Start()
            $stdout = $process.StandardOutput.ReadToEndAsync()
            $stderr = $process.StandardError.ReadToEndAsync()
            if (-not $process.WaitForExit($limit)) {
                $process.Kill($true)
            } elseif ($process.ExitCode -eq 0) {
                return $stdout.GetAwaiter().GetResult()
            } elseif ($process.ExitCode -ne 130 -and $stderr.Result -notmatch 'EOF|timeout|timed out|connection (reset|refused|closed)|interrupted|temporary failure|HTTP (408|429|5\d\d)') {
                # Never echo gh diagnostics: they may contain signed URLs or credentials.
                throw "GitHub API request failed (gh exit $($process.ExitCode)); check repository, ref and gh auth."
            }
        } finally {
            $process.Dispose()
        }
        if ($attempt -eq 3) { throw 'GitHub transport error after three attempts.' }
        Write-Host 'GitHub transport interrupted; retrying.'
        Wait-Poll
    }
}

function Read-Response([string[]]$Arguments) {
    $json = Invoke-GitHub $Arguments
    try { ConvertFrom-Json -InputObject $json -Depth 100 }
    catch { throw 'Invalid JSON from GitHub.' }
}

function Get-Collection([string]$Field, [string[]]$Arguments) {
    $pages = @(Read-Response ($Arguments + @('-X', 'GET', '-f', 'per_page=100', '--paginate', '--slurp')))
    $items = @(foreach ($page in $pages) { $page.$Field })
    # Filtered Actions queries may be capped even when pagination is enabled.
    if (!$pages.Count -or $null -eq $pages[0].total_count -or $items.Count -ne $pages[0].total_count) {
        throw "Incomplete GitHub $Field listing."
    }
    return $items
}

function Assert-BranchTip {
    $ref = Read-Response @("$repo/git/ref/heads/$branchPath")
    if ($ref.ref -cne "refs/heads/$Branch" -or $ref.object.type -ne 'commit' -or $ref.object.sha -ne $Commit) {
        throw "Remote branch does not point to $Commit."
    }
}

# Keep raw job logs off disk and out of the console. Remove the timestamps
# added by Actions before passing the test runner's lines to the shared parser.
$summary = @'
import { readFileSync } from 'node:fs';
import { pathToFileURL } from 'node:url';
const { redactText, summarizeLog } = await import(pathToFileURL(process.argv[1]));
const log = redactText(readFileSync(0, 'utf8')).replace(/^\uFEFF?\d{4}-\d\d-\d\dT[\d:.]+Z /gm, '');
console.log(summarizeLog(log, { exitCode: 1, logPath: process.argv[2] }));
'@

function Show-FailedJobs($Run) {
    $path = "$repo/actions/runs/$($Run.id)/attempts/$($Run.run_attempt)/jobs"
    try { $jobs = Get-Collection 'jobs' @($path) }
    catch { Write-Host 'Job listing unavailable; see the run link.'; return }
    foreach ($job in $jobs) {
        if ($job.conclusion -in @('success', 'skipped', 'cancelled')) { continue }
        $url = "$($Run.html_url)/job/$([long]$job.id)"
        Write-Host "Failed job: $url"
        try {
            $log = Invoke-GitHub @("$repo/actions/jobs/$([long]$job.id)/logs", '--allow-escape-sequences')
            if (!$log) { throw 'Empty job log.' }
            $log | & node --input-type=module --eval $summary (Join-Path $PSScriptRoot 'summarize-test-logs.mjs') $url 2>$null
            if ($LASTEXITCODE -ne 0) { throw 'Summary failed.' }
        } catch { Write-Host 'Log summary unavailable; see the job link.' }
    }
}

try {
    if (!$Commit) { $Commit = git -C $PSScriptRoot rev-parse --verify 'HEAD^{commit}' 2>$null }
    if ($Commit -notmatch '^[0-9a-f]{40}$') { throw 'Cannot resolve HEAD to a full commit SHA.' }
    $Commit = $Commit.ToLowerInvariant()
    if (!$Branch) { $Branch = git -C $PSScriptRoot symbolic-ref --quiet --short HEAD 2>$null }
    if (!$Branch) { throw 'Specify -Branch for a detached HEAD.' }
    $branchPath = ($Branch.Split('/') | ForEach-Object { [Uri]::EscapeDataString($_) }) -join '/'
    $gh = (Get-Command gh -CommandType Application -ErrorAction Stop | Select-Object -First 1).Source
    Assert-BranchTip
    $gate = if ($Branch -ceq 'main') { 'Main' } else { 'CI' }
    $gatePath = if ($Branch -ceq 'main') { '.github/workflows/main.yml' } else { '.github/workflows/ci.yml' }
    Write-Host "Watching $Commit for all Actions workflows (required: $gate push)."
    $query = @("$repo/actions/runs", '-f', "head_sha=$Commit", '-f', "branch=$Branch")
    $observed = @{}
    while ($true) {
        $failed = $false
        $runs = Get-Collection 'workflow_runs' $query
        $seen = @{}
        $required = $false
        $pending = $false
        foreach ($run in $runs) {
            if ($run.head_sha -ne $Commit -or $run.head_branch -cne $Branch) { continue }
            if (!$run.repository.id -or $run.head_repository.id -ne $run.repository.id) { continue }
            if ($Since -and ([DateTimeOffset]$run.created_at).ToUnixTimeSeconds() -lt $Since.ToUnixTimeSeconds()) { continue }
            $id = [long]$run.id
            if (!$id -or $seen[$id] -or $run.html_url -notmatch "^https://[\w.-]+/[\w.-]+/[\w.-]+/actions/runs/$id$") {
                throw 'Invalid or duplicate Actions run.'
            }
            $seen[$id] = $true
            $label = "Workflow $([long]$run.workflow_id)"
            if ($run.path -ceq $gatePath -and $run.event -ceq 'push') {
                $required = $true
                $label = $gate
            }
            $done = $run.status -ceq 'completed'
            if (!$done) { $pending = $true }
            $state = if ($done) { $run.conclusion } else { $run.status }
            if ($state -notmatch '^[a-z_]+$') { throw 'Invalid Actions status.' }
            if ($done -and $state -cne 'success') { $failed = $true }
            $version = "$([int]$run.run_attempt):$state"
            if ($observed[$id] -eq $version) { continue }
            $observed[$id] = $version
            Write-Host "${label}: $state $($run.html_url)"
            if ($done -and $state -cne 'success') {
                Show-FailedJobs $run
            }
        }
        if ($observed.Count -ne $seen.Count) { throw 'A previously observed run disappeared.' }
        if ($clock.Elapsed.TotalSeconds -ge $RegistrationSeconds) {
            if (!$required) { throw "Required $gate push run missing after registration window." }
            if (!$pending) { break }
        }
        Wait-Poll
    }
    if ($failed) { throw 'One or more Actions workflows did not succeed.' }
    Assert-BranchTip
    [void](Get-RemainingMilliseconds)
    Write-Host "All $($observed.Count) Actions runs succeeded for $Commit."
    exit 0
} catch {
    [Console]::Error.WriteLine($_.Exception.Message)
    exit 1
}
