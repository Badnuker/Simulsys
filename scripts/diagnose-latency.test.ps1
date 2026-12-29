#requires -Version 7.0
$ErrorActionPreference = 'Stop'
$dir = New-TemporaryFile
$browser = New-TemporaryFile
$script = Join-Path $PSScriptRoot 'diagnose-latency.ps1'
try {
    $id = '019c9a74-0000-7000-a000-000000000001'
    $record = @{msg='http_request'; request_id=$id; method='GET'; status=200; route='/api/v1/problems/{problem_id}'; duration_ms=272; db_queries=5; db_ms=105.75; pool_wait_ms=23; body='hidden-sentinel'}
    @(
        'not JSON hidden-sentinel'
        ($record | ConvertTo-Json -Compress)
        ($record + @{note='ignored'} | ForEach-Object { $_.request_id = [guid]::NewGuid().ToString(); $_.duration_ms=1; $_.status=503; $_.route='/users/hidden-sentinel?credential=hidden-sentinel'; $_.method='hidden-sentinel'; $_ } | ConvertTo-Json -Compress)
    ) | Set-Content -LiteralPath $dir
    @(
        @{kind='navigation'; nav_seq=7; page='practice'; status='ready'; interactive_ms=300; paper_cached=$false; extra='hidden-sentinel'}
        @{kind='api'; nav_seq=7; status=200; request_id=$id; duration_ms=291; ttfb_ms=276; queue_ms=5; response_ms=10; server_app_ms=270; url='hidden-sentinel'}
        @{kind='api'; nav_seq=7; status=200; duration_ms=8; canceled=$true; request_id='hidden-sentinel'; route='hidden-sentinel'}
        @{kind='api'; nav_seq=7; status=200; duration_ms=1; route='other'}
    ) | ConvertTo-Json | Set-Content -LiteralPath $browser
    $json = & $script -LogFile $dir -BrowserFile $browser -Json
    if ($json -match 'hidden-sentinel') { throw 'Sensitive data escaped the output allowlist.' }
    $report = $json | ConvertFrom-Json
    $merged = $report.Requests[0]
    if ($report.PanelSamples -ne 2 -or $report.Requests.Count -ne 3 -or $report.Navigation[0].InteractiveMs -ne 300 -or
        $merged.Route -ne $record.route -or $merged.Source -ne 'both' -or $merged.DbMs -ne 105.75 -or
        $merged.Queries -ne 5 -or $merged.PoolMs -ne 23 -or $merged.ClientMs -ne 291 -or $merged.ServerMs -ne 272 -or $merged.TtfbMs -ne 276) {
        throw 'Missing or misattributed API and navigation durations.'
    }
    $only = & $script -BrowserFile $browser -BrowserOnly -Json -Top 1 | ConvertFrom-Json
    if ($only.Requests.Count -ne 1 -or $only.Requests[0].ServerMs -ne 270) { throw 'Missing browser-only timing.' }
    $only = & $script -LogFile $dir -Json -MinMs 500 | ConvertFrom-Json
    if ($only.Requests.Count -ne 1 -or $only.Requests[0].Status -ne 503) { throw 'Error must survive the slow request filter.' }
    Write-Output 'Latency CLI: correlation, filters, cancellation, redaction and offline inputs passed.'
} finally {
    Remove-Item -LiteralPath $dir,$browser
}
