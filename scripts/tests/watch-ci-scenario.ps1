#Requires -Version 7.3
$ErrorActionPreference = 'Stop'
. (Join-Path $PSScriptRoot '../watch-ci-core.ps1')

$scenario = [Console]::In.ReadToEnd() | ConvertFrom-Json -AsHashtable
$options = $scenario.options
$clock = @{ ElapsedMilliseconds = 0L }
$delays = [Collections.Generic.List[long]]::new()
$pollTimes = [Collections.Generic.List[long]]::new()
$limits = [Collections.Generic.List[long]]::new()
$messages = [Collections.Generic.List[string]]::new()

# Only a requested delay or a stalled request advances virtual time. An extra
# poll is an error, not an invitation to repeat the last response forever.
$delay = {
    param($Milliseconds)
    $delays.Add($Milliseconds)
    $clock.ElapsedMilliseconds += $Milliseconds
}
$request = {
    param($Arguments, $Limit)
    $endpoint = $Arguments[0]
    if ($endpoint -eq "repos/{owner}/{repo}/git/ref/heads/$($options.Branch)") {
        return @{ ExitCode = 0; StdOut = $scenario.ref }
    }
    if ($endpoint -like '*/jobs') {
        return @{ ExitCode = 0; StdOut = '[{"total_count":0,"jobs":[]}]' }
    }
    if ($endpoint -ne 'repos/{owner}/{repo}/actions/runs' -or $pollTimes.Count -ge $scenario.polls.Count) {
        throw "Unexpected request: $endpoint"
    }
    $response = $scenario.polls[$pollTimes.Count]
    $pollTimes.Add($clock.ElapsedMilliseconds)
    $limits.Add($Limit)
    if ($null -eq $response) {
        $clock.ElapsedMilliseconds += $Limit
        return
    }
    return $response
}

$code = 0
try {
    Invoke-CIWatch @options -Clock $clock -Sleep $delay -Request $request 6>&1 |
        ForEach-Object { $messages.Add($_.ToString()) }
} catch {
    $messages.Add($_.Exception.Message)
    $code = 1
}
@{ code = $code; output = $messages -join "`n"; delays = $delays; pollTimes = $pollTimes; limits = $limits } |
    ConvertTo-Json -Compress
