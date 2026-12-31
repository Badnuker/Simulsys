#Requires -Version 7.3

# Return no response when the process used up its request budget. Keep transport
# failures distinct from a successful request with an empty body.
function Invoke-GitHubProcess([string]$Executable, [string[]]$Arguments, [int]$Limit) {
    $process = [Diagnostics.Process]::new()
    try {
        $info = $process.StartInfo
        $info.FileName = $Executable
        $info.WorkingDirectory = $PSScriptRoot
        $info.UseShellExecute = $false
        $info.Environment['GH_PROMPT_DISABLED'] = '1'
        $info.RedirectStandardOutput = $true
        $info.RedirectStandardError = $true
        $info.StandardOutputEncoding = [Text.Encoding]::UTF8
        $info.ArgumentList.Add('api')
        foreach ($argument in $Arguments) { $info.ArgumentList.Add($argument) }
        $info.ArgumentList.Add('--hostname')
        $info.ArgumentList.Add('github.com')
        [void]$process.Start()
        $stdout = $process.StandardOutput.ReadToEndAsync()
        $stderr = $process.StandardError.ReadToEndAsync()
        if (-not $process.WaitForExit($Limit)) {
            $process.Kill($true)
            return
        }
        return @{
            ExitCode = $process.ExitCode
            StdOut = $stdout.GetAwaiter().GetResult()
            StdErr = $stderr.GetAwaiter().GetResult()
        }
    } finally {
        $process.Dispose()
    }
}

function Get-RemainingMilliseconds {
    $left = 1000 * $TimeoutSeconds - $Clock.ElapsedMilliseconds
    if ($left -le 0) { throw 'CI watch timed out.' }
    return $left
}

function Wait-Poll {
    & $Sleep ([Math]::Min([long]($PollSeconds * 1000), (Get-RemainingMilliseconds)))
}

# Poll short GETs rather than starting a long, sequential `gh run watch` per
# workflow. A broken connection never loses the other runs or resets the clock.
function Invoke-GitHub([string[]]$Arguments) {
    for ($attempt = 1; $attempt -le 3; $attempt++) {
        $limit = [Math]::Min(30000L, (Get-RemainingMilliseconds))
        $response = & $Request $Arguments $limit
        if ($null -ne $response) {
            if ($response.ExitCode -eq 0) { return $response.StdOut }
            if ($response.ExitCode -ne 130 -and $response.StdErr -notmatch 'EOF|timeout|timed out|connection (reset|refused|closed)|interrupted|temporary failure|HTTP (408|429|5\d\d)') {
                # Never echo gh diagnostics: they may contain signed URLs or credentials.
                throw "GitHub API request failed (gh exit $($response.ExitCode)); check repository, ref and gh auth."
            }
        }
        if ($attempt -eq 3) { throw 'GitHub transport error after three attempts.' }
        if (!$Json -and $attempt -eq 1) { Write-Host 'GitHub transport interrupted; retrying.' }
        Wait-Poll
    }
}

function Read-Response([string[]]$Arguments) {
    $body = Invoke-GitHub $Arguments
    try { ConvertFrom-Json -InputObject $body -Depth 100 -NoEnumerate }
    catch { throw 'Invalid JSON from GitHub.' }
}

function Test-ActionId($Value) {
    return ($Value -is [long] -or $Value -is [int]) -and $Value -gt 0 -and $Value -le 9007199254740991L
}

function Get-Collection([string]$Field, [string[]]$Arguments) {
    $pages = Read-Response ($Arguments + @('-X', 'GET', '-f', 'per_page=100', '--paginate', '--slurp'))
    $items = [Collections.Generic.Dictionary[long,object]]::new()
    $incomplete = "Incomplete GitHub $Field listing."
    if ($pages -isnot [array] -or !$pages.Count) { throw $incomplete }
    $total = $pages[0].total_count
    foreach ($page in $pages) {
        if ($page.total_count -isnot [long] -or $page.total_count -ne $total -or $page.$Field -isnot [array]) {
            throw $incomplete
        }
        foreach ($item in $page.$Field) {
            if (!(Test-ActionId $item.id)) { throw "Invalid GitHub $Field identifier." }
            if (!$items.TryAdd($item.id, $item)) {
                # Overlapping pages cannot hide a missing or conflicting entry.
                if ((ConvertTo-Json $items[$item.id] -Compress -Depth 100) -cne (ConvertTo-Json $item -Compress -Depth 100)) {
                    throw "Conflicting GitHub $Field entries."
                }
            }
        }
    }
    if ($items.Count -ne $total) { throw $incomplete }
    return $items.Values
}

function Assert-BranchTip {
    $ref = Read-Response @("$repo/git/ref/heads/$branchPath")
    if ($ref.ref -isnot [string] -or $ref.ref -cne "refs/heads/$Branch" -or
        $ref.object.type -isnot [string] -or $ref.object.type -cne 'commit' -or
        $ref.object.sha -isnot [string] -or $ref.object.sha -cne $Commit) {
        throw "Remote branch does not point to $Commit."
    }
}

# Names may contain interpolated workflow inputs. Only display short labels,
# never commands, credentials, terminal escapes or links from the response.
function Get-ActionLabel($Name) {
    if ($Name -is [string]) { $Name = $Name -replace '@[0-9a-f]{40}\z', '' }
    if ($Name -isnot [string] -or $Name -cnotmatch '\A[\p{L}\p{N} _.,()@/+\-]{1,120}\z' -or
        $Name -match '//|www\.|token|password|passwd|secret|cookie|authorization|bearer|api[_-]?key|private[_-]?key|gh[pousr]_|github_pat_|sim_(node|enroll|pat|session|csrf)_|[\w-]{32}') {
        return '[redacted]'
    }
    return $Name
}

function Get-ActionState($Item) {
    if ($Item.status -isnot [string]) { throw 'Invalid Actions status.' }
    if ($Item.status -ceq 'completed') {
        if ($Item.conclusion -isnot [string] -or $Item.conclusion -cnotin @('success', 'failure', 'cancelled', 'skipped', 'neutral', 'timed_out', 'action_required', 'stale', 'startup_failure')) {
            throw 'Invalid Actions conclusion.'
        }
        return $Item.conclusion
    }
    if ($Item.status -cnotin @('queued', 'in_progress', 'requested', 'waiting', 'pending')) { throw 'Invalid Actions status.' }
    return $Item.status
}

function Get-ElapsedSeconds($Item) {
    if (!$Item.started_at) { return }
    $end = if ($Item.completed_at) { [DateTimeOffset]$Item.completed_at }
           elseif ($Item.status -ceq 'in_progress') { $StartedAt.AddMilliseconds($Clock.ElapsedMilliseconds) }
           else { return }
    return [Math]::Max(0.0, [Math]::Floor(($end - [DateTimeOffset]$Item.started_at).TotalSeconds))
}

# The API exposes matrix labels, not a matrix ID. Match the entire reusable
# workflow path before the final (axis, ...) and the exact same step.
function Get-SiblingMedian($Jobs, $Job, $Step) {
    if ($Job.name -cnotmatch '\A(.+) \([^()]+\)\z') { return }
    $family = $Matches[1]
    $times = [Collections.Generic.List[double]]::new()
    foreach ($other in $Jobs) {
        if ($other.id -eq $Job.id -or $other.name -cnotmatch '\A(.+) \([^()]+\)\z' -or $Matches[1] -cne $family) { continue }
        foreach ($peer in $other.steps) {
            if ($peer.number -eq $Step.number -and $peer.name -ceq $Step.name -and $peer.conclusion -ceq 'success' -and
                $peer.status -ceq 'completed' -and $peer.started_at -and $peer.completed_at) {
                $times.Add((Get-ElapsedSeconds $peer))
            }
        }
    }
    if (!$times.Count) { return }
    $times.Sort()
    $middle = $times.Count -shr 1
    if ($times.Count % 2) { return $times[$middle] }
    return ($times[$middle - 1] + $times[$middle]) / 2
}

function Write-CIEvent {
    param(
        [string]$Event, [string]$Status, [string]$Message, $Run, [bool]$Required,
        $Job, $Step, $Elapsed, $Median, $Completed, $Total
    )
    $url = $workflow = $jobName = $stepName = $null
    if ($Run) {
        $url = "https://github.com/Badnuker/Simulsys/actions/runs/$($Run.id)"
        $workflow = if ($Run.name) { Get-ActionLabel $Run.name } else { "Workflow $($Run.workflow_id)" }
    }
    if ($Job) {
        $url += "/job/$($Job.id)"
        $jobName = Get-ActionLabel $Job.name
    }
    if ($Step) { $stepName = Get-ActionLabel $Step.name }
    if ($Json) {
        [ordered]@{
            event = $Event; runId = if ($Run) { $Run.id } elseif ($RunId) { [long]$RunId }
            attempt = $Run.run_attempt; commit = if ($Run) { $Run.head_sha } else { $Commit }
            workflow = $workflow; required = $Required; status = $Status; url = $url
            jobId = $Job.id; job = $jobName; stepNumber = $Step.number; step = $stepName
            elapsedSeconds = $Elapsed; siblingMedianSeconds = $Median
            completedJobs = $Completed; totalJobs = $Total; message = $Message
        } | ConvertTo-Json -Compress
        return
    }
    if ($Message -and (!$Job -or $Progress)) { Write-Host $Message; return }
    if (!$Job) {
        $name = if ($Required) { $gate } else { $workflow }
        Write-Host "${name}: $Status $url (attempt $($Run.run_attempt))"
        return
    }
    $text = "[$($Run.id)/$($Run.run_attempt) $Completed/$Total completed] $jobName"
    if ($Step) { $text += " / $stepName" }
    $text += ": $Status"
    if ($null -ne $Elapsed) { $text += " (elapsed: ${Elapsed}s)" }
    if ($null -ne $Median) { $text += " (sibling median: ${Median}s)" }
    if ($Event -in 'job', 'failure', 'stall') { $text += " $url" }
    Write-Host $text
    if ($Message) { Write-Host $Message }
}

# Keep raw logs off disk and out of both output streams. Strip Actions
# timestamps, untrusted links and terminal controls before summarization.
$summary = @'
import { readFileSync } from 'node:fs';
import { pathToFileURL } from 'node:url';
// argv[1] must not be the parser's path: that would also run its CLI.
const [, jobUrl, parser] = process.argv;
const { redactText, summarizeLog } = await import(pathToFileURL(parser));
const log = redactText(readFileSync(0, 'utf8'))
  .replace(/^\uFEFF?\d{4}-\d\d-\d\dT[\d:.]+Z /gm, '')
  .replace(/(?!\n)[\p{Cf}\p{Cc}]/gu, ' ')
  .replace(/\b(?:[a-z][\w+.-]*:\/\/|www\.)\S+/gi, '[link]');
console.log(summarizeLog(log, { exitCode: 1, logPath: jobUrl, maxFailures: 3, maxBytes: 2048, allowLogTail: false }));
'@

function Get-FailureSummary($Run, $Job) {
    $url = "https://github.com/Badnuker/Simulsys/actions/runs/$($Run.id)/job/$($Job.id)"
    try {
        $log = Invoke-GitHub @("$repo/actions/jobs/$($Job.id)/logs", '--allow-escape-sequences')
        if (!$log) { throw 'Empty job log.' }
        $lines = $log | & node --input-type=module --eval $summary $url (Join-Path $PSScriptRoot 'summarize-test-logs.mjs') 2>$null
        if ($LASTEXITCODE -ne 0) { throw 'Summary failed.' }
        return $lines -join "`n"
    } catch { return 'Log summary unavailable; see the job link.' }
}

function Show-Jobs($Run, $History) {
    $path = "$repo/actions/runs/$($Run.id)/attempts/$($Run.run_attempt)/jobs"
    try { $jobs = @(Get-Collection jobs @($path)) }
    catch {
        if ($Progress) { throw }
        Write-CIEvent failure -Run $Run -Status unavailable -Message 'Job listing unavailable; see the run link.'
        return
    }
    $completed = 0
    foreach ($job in $jobs) {
        if (!(Test-ActionId $job.run_id) -or $job.run_id -ne $Run.id -or
            !(Test-ActionId $job.run_attempt) -or $job.run_attempt -ne $Run.run_attempt -or
            $job.head_sha -isnot [string] -or $job.head_sha -cne $Run.head_sha) {
            throw 'Invalid job for Actions run attempt.'
        }
        if ($job.status -ceq 'completed') { $completed++ }
    }
    foreach ($job in $jobs) {
        $state = Get-ActionState $job
        $failed = $job.status -ceq 'completed' -and $state -cnotin 'success', 'skipped', 'cancelled', 'neutral'
        if (!$Progress -and !$failed) { continue }
        $prior = $History.jobs[$job.id]
        if (!$prior) {
            $prior = @{ steps = @{}; stalled = @{} }
            $History.jobs[$job.id] = $prior
        }
        $changed = $prior.status -cne $state
        if (!$changed -and $job.status -ceq 'completed') { continue }
        $context = @{ Run = $Run; Job = $job; Completed = $completed; Total = $jobs.Count }
        if ($changed -and $Progress) {
            Write-CIEvent job @context -Status $state -Elapsed (Get-ElapsedSeconds $job)
        }
        $prior.status = $state
        $failedStep = $null
        foreach ($step in $job.steps) {
            if (!(Test-ActionId $step.number)) { throw 'Invalid Actions step number.' }
            $stepState = Get-ActionState $step
            if ($stepState -in 'failure', 'timed_out') { $failedStep = $step }
            # Don't replay the entire history of a run joined late.
            if (!$Progress -or (!$prior.steps[$step.number] -and $stepState -notin 'in_progress', 'failure', 'timed_out')) { continue }
            $elapsed = Get-ElapsedSeconds $step
            if ($prior.steps[$step.number] -cne $stepState) {
                $prior.steps[$step.number] = $stepState
                Write-CIEvent step @context -Status $stepState -Step $step -Elapsed $elapsed -Median (Get-SiblingMedian $jobs $job $step)
            }
            if ($stepState -ceq 'in_progress' -and $elapsed -ge $StallSeconds -and !$prior.stalled[$step.number]) {
                $prior.stalled[$step.number] = $true
                Write-CIEvent stall @context -Status stalled -Step $step -Elapsed $elapsed -Median (Get-SiblingMedian $jobs $job $step)
            }
        }
        if ($failed) {
            Write-CIEvent failure @context -Status $state -Step $failedStep -Message (Get-FailureSummary $Run $job)
        }
    }
}

function Assert-RunIdentity($Run) {
    if (!(Test-ActionId $Run.id) -or ($RunId -and $RunId -cne [string]$Run.id) -or
        !(Test-ActionId $Run.run_attempt) -or !(Test-ActionId $Run.workflow_id) -or
        !(Test-ActionId $Run.repository.id) -or !(Test-ActionId $Run.head_repository.id) -or
        $Run.head_repository.id -ne $Run.repository.id -or
        $Run.repository.full_name -isnot [string] -or $Run.repository.full_name -cne $ownerRepo -or
        $Run.head_repository.full_name -isnot [string] -or $Run.head_repository.full_name -cne $ownerRepo -or
        $Run.head_sha -isnot [string] -or $Run.head_sha -cnotmatch '\A[0-9a-f]{40}\z' -or
        $Run.html_url -isnot [string] -or $Run.html_url -cne "https://github.com/$ownerRepo/actions/runs/$($Run.id)" -or
        $Run.head_branch -isnot [string] -or $Run.path -isnot [string] -or $Run.event -isnot [string]) {
        throw 'Invalid Actions run identity.'
    }
}

# The monotonic clock, poll delay and bounded request belong to one watch. All
# retries, registration checks and the final ref check share its deadline.
function Invoke-CIWatch {
    param(
        [string]$RunId, [string]$Commit, [string]$Branch, [Nullable[DateTimeOffset]]$Since,
        [switch]$Progress, [switch]$Json, [int]$StallSeconds = 300,
        [int]$RegistrationSeconds, [double]$PollSeconds, [int]$TimeoutSeconds,
        [DateTimeOffset]$StartedAt = [DateTimeOffset]::UtcNow,
        $Clock, [scriptblock]$Sleep, [scriptblock]$Request
    )
    $ownerRepo = 'Badnuker/Simulsys'
    $repo = "repos/$ownerRepo"
    if (!$RunId) {
        $branchPath = ($Branch.Split('/') | ForEach-Object { [Uri]::EscapeDataString($_) }) -join '/'
        Assert-BranchTip
        $gate = if ($Branch -ceq 'main') { 'Main' } else { 'CI' }
        $gatePath = if ($Branch -ceq 'main') { '.github/workflows/main.yml' } else { '.github/workflows/ci.yml' }
        if (!$Json) { Write-Host "Watching $Commit for all Actions workflows (required: $gate push)." }
        $query = @("$repo/actions/runs", '-f', "head_sha=$Commit", '-f', "branch=$Branch")
    }
    $observed = @{}
    while ($true) {
        $runs = if ($RunId) { Read-Response @("$repo/actions/runs/$RunId") } else { Get-Collection workflow_runs $query }
        $seen = 0
        $required = $false
        $pending = $failed = $false
        foreach ($run in $runs) {
            if (!$RunId) {
                if ($run.head_sha -ne $Commit -or $run.head_branch -cne $Branch) { continue }
                if ($run.head_repository.id -ne $run.repository.id) { continue }
                if ($Since -and ([DateTimeOffset]$run.created_at).ToUnixTimeSeconds() -lt $Since.ToUnixTimeSeconds()) { continue }
            }
            Assert-RunIdentity $run
            $id = $run.id
            $seen++
            $isGate = !$RunId -and $run.path -ceq $gatePath -and $run.event -ceq 'push'
            if ($isGate) { $required = $true }
            $done = $run.status -ceq 'completed'
            $state = Get-ActionState $run
            if (!$done) { $pending = $true }
            elseif ($state -cne 'success') { $failed = $true }
            $history = $observed[$id]
            if ($history -and ($history.attempt -gt $run.run_attempt -or $history.sha -cne $run.head_sha -or $history.workflow -ne $run.workflow_id)) {
                throw 'Actions run identity or attempt changed unexpectedly.'
            }
            if (!$history -or $history.attempt -ne $run.run_attempt) {
                $history = @{ attempt = $run.run_attempt; sha = $run.head_sha; workflow = $run.workflow_id; jobs = @{} }
                $observed[$id] = $history
            }
            if ($history.status -cne $state) {
                $history.status = $state
                Write-CIEvent run -Status $state -Run $run -Required $isGate
            } elseif ($done) { continue }
            if ($Progress -or ($done -and $state -cne 'success')) { Show-Jobs $run $history }
        }
        if ($RunId -and $seen -ne 1) { throw 'Expected a single Actions run.' }
        if ($observed.Count -ne $seen) { throw 'A previously observed run disappeared.' }
        if ($RunId -or $Clock.ElapsedMilliseconds -ge 1000 * $RegistrationSeconds) {
            if (!$RunId -and !$required) { throw "Required $gate push run missing after registration window." }
            if (!$pending) { break }
        }
        Wait-Poll
    }
    if ($failed) { throw 'One or more Actions workflows did not succeed.' }
    if (!$RunId) { Assert-BranchTip }
    [void](Get-RemainingMilliseconds)
    $text = if ($RunId) { "Actions run $RunId succeeded." } else { "All $($observed.Count) Actions runs succeeded for $Commit." }
    if (!$RunId) { $run = $null }
    Write-CIEvent complete -Status success -Message $text -Run $run
}
