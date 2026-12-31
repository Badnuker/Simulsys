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
$logRequests = [Collections.Generic.List[string]]::new()
$repo = 'repos/Badnuker/Simulsys'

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
    if (!$options.RunId -and $endpoint -eq "$repo/git/ref/heads/$($options.Branch)") {
        return @{ ExitCode = 0; StdOut = $scenario.ref }
    }
    if ($endpoint -match "^$repo/actions/runs/(\d+)/attempts/(\d+)/jobs$") {
        $key = "$($pollTimes.Count)/$($Matches[1])/$($Matches[2])"
        $body = $scenario.jobs[$key] ?? '[{"total_count":0,"jobs":[]}]'
        return @{ ExitCode = 0; StdOut = $body }
    }
    if ($endpoint -match "^$repo/actions/jobs/(\d+)/logs$") {
        $logRequests.Add("$($pollTimes.Count)/$($Matches[1])")
        return @{ ExitCode = 0; StdOut = $scenario.logs[$Matches[1]] }
    }
    $expected = "$repo/actions/runs"
    if ($options.RunId) { $expected += "/$($options.RunId)" }
    if ($endpoint -ne $expected -or $pollTimes.Count -ge $scenario.polls.Count) {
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
@{ code = $code; output = $messages -join "`n"; delays = $delays; pollTimes = $pollTimes; limits = $limits; logRequests = $logRequests } |
    ConvertTo-Json -Compress
