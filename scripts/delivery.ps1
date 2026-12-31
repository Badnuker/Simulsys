#Requires -Version 7.3
<#
.SYNOPSIS
Inspect local delivery state, push a candidate, or separately fast-forward main.
.DESCRIPTION
Status reads local refs and the last delivery receipt only. It does not contact
GitHub. Candidate and merge each require authorization to push, a clean checkout
of the same integration/** branch, GitHub CLI access and the full delivery gate.
-Branch and -Commit pin the current branch and full HEAD; neither selects a ref.

Leave main unchecked out in every worktree for merge. The integration checkout
stays in place. Repeat the interrupted command to recheck the remote tips and
watch the original push. Do not remove the local Git delivery receipt. A changed
candidate or main base needs fresh candidate validation. No command publishes.
.EXAMPLE
pwsh -File scripts/delivery.ps1 status
.EXAMPLE
pwsh -File scripts/delivery.ps1 candidate -Branch integration/example -Commit (git rev-parse HEAD)
.EXAMPLE
pwsh -File scripts/delivery.ps1 merge -Branch integration/example -Commit (git rev-parse HEAD)
#>
[CmdletBinding(PositionalBinding = $false)]
param(
    [Parameter(Mandatory, Position = 0)][ValidateSet('status', 'candidate', 'merge')][string]$Action,
    [ValidatePattern('^[0-9a-fA-F]{40}\z')][string]$Commit,
    [ValidateNotNullOrEmpty()][string]$Branch
)

$ErrorActionPreference = 'Stop'
$shaPattern = '^[0-9a-f]{40}\z'
$mainRef = 'refs/heads/main'

function Invoke-Git {
    $output = git --no-optional-locks --no-replace-objects @args 2>$null
    if ($LASTEXITCODE -ne 0) { throw "Git $($args[0]) failed. Check the local refs and origin access." }
    return $output
}

function Get-Checkout {
    $ref = git symbolic-ref --quiet HEAD 2>$null
    if ($LASTEXITCODE -eq 1) { return '(detached)' }
    if ($LASTEXITCODE -ne 0 -or $ref -cnotmatch '^refs/heads/(.+)$') { throw 'Cannot identify current branch.' }
    return $Matches[1]
}

function Test-Dirty {
    return [bool](Invoke-Git status --porcelain --untracked-files=all --ignore-submodules=none)
}

function Assert-Checkout([string]$ExpectedMain) {
    if ((Get-Checkout) -cne $Branch -or (Invoke-Git rev-parse --verify HEAD) -cne $Commit) {
        throw 'Expected the exact checked-out integration branch and HEAD.'
    }
    if (Test-Dirty) { throw 'Delivery requires a clean checkout, including untracked files.' }
    if ((Invoke-Git rev-parse --verify $mainRef) -cne $ExpectedMain) { throw 'Local main changed.' }
}

function Get-RemoteTips {
    # Check effective URLs after insteadOf/pushInsteadOf rewrites, including
    # every push destination. Never print potentially credential-bearing URLs.
    $trusted = '^(?:https://github\.com/|git@github\.com:|ssh://git@github\.com/)Badnuker/Simulsys(?:\.git)?/?\z'
    $fetch = @(Invoke-Git remote get-url --all origin)
    $push = @(Invoke-Git remote get-url --push --all origin)
    if ($fetch.Count -ne 1 -or $push.Count -ne 1 -or $fetch[0] -notmatch $trusted -or $push[0] -notmatch $trusted) {
        throw 'Require a single trusted Badnuker/Simulsys origin for fetch and push.'
    }
    $tips = @{ Main = ''; Candidate = '' }
    foreach ($line in (Invoke-Git ls-remote --heads origin $mainRef $candidateRef)) {
        $sha, $ref = $line -split "`t", 2
        if ($sha -cnotmatch $shaPattern) { throw 'Invalid remote SHA.' }
        if ($ref -ceq $mainRef -and !$tips.Main) { $tips.Main = $sha }
        elseif ($ref -ceq $candidateRef -and !$tips.Candidate) { $tips.Candidate = $sha }
        else { throw 'Unexpected or duplicate remote ref.' }
    }
    if (!$tips.Main) { throw 'Missing origin main.' }
    return $tips
}

function Assert-Tips([string]$LocalMain, [string]$RemoteMain, [string]$Candidate, [switch]$AllowCleanup) {
    Assert-Checkout $LocalMain
    $tips = Get-RemoteTips
    if ($tips.Main -cne $RemoteMain) { throw 'Remote main changed.' }
    # The Main workflow deletes its verified candidate after promotion.
    if ($tips.Candidate -cne $Candidate -and !($AllowCleanup -and !$tips.Candidate)) {
        throw 'Remote candidate changed.'
    }
}

function Assert-FastForward([string]$Base) {
    git --no-replace-objects merge-base --is-ancestor $Base $Commit 2>$null
    if ($LASTEXITCODE -ne 0 -or $Base -ceq $Commit) { throw 'Require a strict fast-forward to the candidate.' }
}

function Read-Receipt {
    if (![IO.File]::Exists($receiptPath)) { return }
    try {
        $record = ConvertFrom-Json -AsHashtable -InputObject ([IO.File]::ReadAllText($receiptPath))
        if ($record -isnot [Collections.IDictionary] -or $record.Count -ne 9 -or
            $record.branch -isnot [string] -or $record.branch -cnotmatch '^integration/[^\s\p{C}]+\z' -or
            $record.commit -isnot [string] -or $record.commit -cnotmatch $shaPattern -or
            $record.base -isnot [string] -or $record.base -cnotmatch $shaPattern -or
            $record.previous -isnot [string] -or ($record.previous -and $record.previous -cnotmatch $shaPattern) -or
            $record.merging -isnot [bool]) { throw 'Identity' }
        foreach ($phase in 'candidate', 'main') {
            $since = $record["${phase}Since"]
            $ids = $record["${phase}Runs"]
            if ($since -isnot [long] -or $since -lt 0 -or $since -gt [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds() -or
                $ids -isnot [array]) { throw 'Watch' }
            foreach ($id in $ids) { if ($id -isnot [long] -or $id -le 0) { throw 'Run' } }
        }
        if (!$record.candidateSince -or ($record.merging -and !$record.candidateRuns.Count) -or
            ($record.mainSince -and (!$record.merging -or $record.mainSince -lt $record.candidateSince)) -or
            ($record.mainRuns.Count -and !$record.mainSince)) { throw 'Phase' }
        return $record
    } catch { throw 'Invalid local delivery receipt. Restore its original push inputs before continuing.' }
}

function Save-Receipt {
    $temp = "$receiptPath.$([Guid]::NewGuid().ToString('N'))"
    try {
        [IO.File]::WriteAllText($temp, (ConvertTo-Json -InputObject $receipt))
        [IO.File]::Move($temp, $receiptPath, $true)
    } finally { [IO.File]::Delete($temp) }
}

function Invoke-Gate {
    & (Join-Path $PSScriptRoot 'check-delivery.ps1') -GoParallelism 2
    if ($LASTEXITCODE -ne 0) { throw 'Full delivery gate failed.' }
}

function Wait-Receipt([string]$Phase) {
    $name = if ($Phase -eq 'main') { 'main' } else { $Branch }
    $since = [DateTimeOffset]::FromUnixTimeMilliseconds($receipt["${Phase}Since"])
    $runs = @{}
    $required = $false
    $complete = $false
    & (Join-Path $PSScriptRoot 'watch-ci.ps1') -Branch $name -Commit $Commit -Since $since -Progress -Json |
        ForEach-Object {
            $event = ConvertFrom-Json -InputObject $_
            if ($event.event -ceq 'run') {
                if ($event.commit -cne $Commit -or $event.runId -isnot [long] -or $event.runId -le 0) {
                    throw 'Invalid workflow identity.'
                }
                if ($event.required -is [bool] -and $event.required) { $required = $true }
                $runs[$event.runId] = $event.status -ceq 'success'
            } elseif ($event.event -ceq 'complete') {
                $complete = $event.status -ceq 'success'
            }
            Write-Host $_
        }
    if ($LASTEXITCODE -ne 0 -or !$complete -or !$required -or $runs.ContainsValue($false)) {
        throw "$Phase CI did not succeed."
    }
    foreach ($id in $receipt["${Phase}Runs"]) {
        if (!$runs.ContainsKey($id)) { throw "A previous $Phase workflow disappeared." }
    }
    $receipt["${Phase}Runs"] = @($runs.Keys | Sort-Object)
}

# Git checks that the advertised old SHA still holds when it updates the ref.
# A normal fast-forward alone would accept an intervening ancestor *before*
# advertisement. Check the exact advertisement without authorizing force, then
# delegate to the installed hook with Git's original arguments and input.
$pushGuard = @'
#!/bin/sh
set -eu
dir=${0%/*}
cat >"$dir/updates"
cmp -s "$dir/expected" "$dir/updates" || exit 1
IFS= read -r installed <"$dir/installed"
if test -e "$installed" || test -L "$installed"; then
    "$installed" "$@" <"$dir/updates"
fi
{
    IFS= read -r candidate
    IFS= read -r head
    IFS= read -r main
    IFS= read -r other
    IFS= read -r expected
} <"$dir/snapshot"
test "$(git symbolic-ref HEAD)" = "$candidate"
test "$(git rev-parse --verify HEAD)" = "$head"
test "$(git rev-parse --verify refs/heads/main)" = "$main"
dirty=$(git status --porcelain --untracked-files=all --ignore-submodules=none)
test -z "$dirty"
tip=$(git ls-remote --heads origin "$other")
test "$tip" = "$(printf '%s\t%s' "$expected" "$other")"
'@

function Push-Exact([string]$Phase) {
    if ($Phase -eq 'main') {
        $target, $old, $localMain, $other, $otherSha = $mainRef, $receipt.base, $Commit, $candidateRef, $Commit
    } else {
        $target, $old, $localMain, $other, $otherSha = $candidateRef, $receipt.previous, $receipt.base, $mainRef, $receipt.base
        if (!$old) { $old = '0' * 40 }
    }
    $installed = Invoke-Git rev-parse --path-format=absolute --git-path hooks/pre-push
    $dir = Join-Path $stateDir ([Guid]::NewGuid().ToString('N'))
    [void][IO.Directory]::CreateDirectory($dir)
    try {
        $hook = Join-Path $dir 'pre-push'
        [IO.File]::WriteAllText($hook, $pushGuard.Replace("`r`n", "`n") + "`n")
        if (!$IsWindows) { [IO.File]::SetUnixFileMode($hook, 'UserRead,UserWrite,UserExecute') }
        [IO.File]::WriteAllText((Join-Path $dir 'installed'), "$installed`n")
        [IO.File]::WriteAllText((Join-Path $dir 'expected'), "$Commit $Commit $target $old`n")
        [IO.File]::WriteAllText((Join-Path $dir 'snapshot'), "$candidateRef`n$Commit`n$localMain`n$other`n$otherSha`n")
        $receipt["${Phase}Since"] = [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds()
        Save-Receipt
        git -c "core.hooksPath=$dir" push --no-follow-tags --recurse-submodules=no origin "${Commit}:$target" 2>$null
        if ($LASTEXITCODE -ne 0) { throw "$Phase push failed. Check branch tips, pre-push hook and origin access." }
    } finally { [IO.Directory]::Delete($dir, $true) }
}

function Submit-Candidate {
    $tips = Get-RemoteTips
    if ($tips.Main -cne $localMain) { throw 'Local and remote main must match.' }
    Assert-FastForward $localMain
    if ($receipt.merging -and !$receipt.mainRuns.Count) { throw 'Finish the interrupted merge first.' }
    if ($sameCandidate -and $receipt.base -cne $localMain) { throw 'Candidate main base changed.' }
    if ($tips.Candidate -ceq $Commit) {
        if (!$sameCandidate) { throw 'Missing original candidate push receipt. Use a fresh candidate.' }
    } else {
        if ($sameCandidate -and ($receipt.candidateRuns.Count -or $tips.Candidate -cne $receipt.previous)) {
            throw 'Remote candidate changed.'
        }
        if ($tips.Candidate) { Assert-FastForward $tips.Candidate }
        Invoke-Gate
        Assert-Tips $localMain $localMain $tips.Candidate
        $script:receipt = [ordered]@{
            branch = $Branch; commit = $Commit; base = $localMain; previous = $tips.Candidate
            candidateSince = 0; candidateRuns = @(); merging = $false; mainSince = 0; mainRuns = @()
        }
        Push-Exact candidate
    }
    Wait-Receipt candidate
    Assert-Tips $localMain $localMain $Commit
    Save-Receipt
    Write-Host "Candidate verified: $Commit. Merge requires separate authorization."
}

function Merge-Candidate {
    if (!$sameCandidate -or !$receipt.candidateRuns.Count) { throw 'Require a successful candidate receipt for this checkout.' }
    Assert-FastForward $receipt.base
    $tips = Get-RemoteTips
    if ($tips.Main -ceq $Commit) {
        if (!$receipt.mainSince -or $localMain -cne $Commit) { throw 'No matching main push to resume.' }
    } else {
        if ($receipt.mainRuns.Count -or $tips.Main -cne $receipt.base -or $tips.Candidate -cne $Commit -or
            ($localMain -cne $receipt.base -and !($receipt.merging -and $localMain -ceq $Commit))) {
            throw 'Candidate or main moved since validation.'
        }
        Invoke-Gate
        Assert-Tips $localMain $receipt.base $Commit
        Wait-Receipt candidate
        Assert-Tips $localMain $receipt.base $Commit
        if ($localMain -ceq $receipt.base) {
            if ((Invoke-Git worktree list --porcelain) -ccontains "branch $mainRef") { throw 'Main is checked out in another worktree.' }
            $receipt.merging = $true
            Save-Receipt
            # Keep the tested checkout intact. Ancestry was proven above and
            # update-ref compares the exact old local SHA under the ref lock.
            Invoke-Git update-ref --no-deref -m 'delivery: fast-forward main' $mainRef $Commit $receipt.base
        }
        Assert-Tips $Commit $receipt.base $Commit
        Push-Exact main
    }
    Wait-Receipt main
    Assert-Tips $Commit $Commit $Commit -AllowCleanup
    Save-Receipt
    Write-Host "Main verified: $Commit. No release requested."
}

$lock = $null
Push-Location -LiteralPath (Join-Path $PSScriptRoot '..')
try {
    $stateDir = Join-Path (Invoke-Git rev-parse --path-format=absolute --git-common-dir) 'simulsys'
    $receiptPath = Join-Path $stateDir 'delivery.json'
    if ($Action -ne 'status') {
        [void][IO.Directory]::CreateDirectory($stateDir)
        $lock = [IO.File]::Open((Join-Path $stateDir 'delivery.lock'), 'OpenOrCreate', 'ReadWrite', 'None')
    }
    $receipt = Read-Receipt
    $checkout = Get-Checkout
    $head = Invoke-Git rev-parse --verify 'HEAD^{commit}'
    $localMain = git rev-parse --verify --quiet $mainRef 2>$null
    if ($LASTEXITCODE -ne 0 -and !($Action -eq 'status' -and $LASTEXITCODE -eq 1)) { throw 'Cannot resolve local main.' }
    if ($Action -eq 'status') {
        [ordered]@{ branch = $checkout; head = $head; main = $localMain; dirty = Test-Dirty; receipt = $receipt } |
            ConvertTo-Json -Depth 5
        exit 0
    }
    if (!$Branch) { $Branch = $checkout }
    if (!$Commit) { $Commit = $head }
    $Commit = $Commit.ToLowerInvariant()
    if ($Branch -cnotmatch '^integration/[^\s\p{C}]+\z' -or $Commit -cnotmatch $shaPattern) {
        throw 'Use a checked-out integration/** branch and full commit SHA.'
    }
    $candidateRef = "refs/heads/$Branch"
    Assert-Checkout $localMain
    $sameCandidate = $receipt.branch -ceq $Branch -and $receipt.commit -ceq $Commit
    if ($Action -eq 'candidate') { Submit-Candidate } else { Merge-Candidate }
    exit 0
} catch {
    [Console]::Error.WriteLine($_.Exception.Message)
    exit 1
} finally {
    if ($lock) { $lock.Dispose() }
    Pop-Location
}
