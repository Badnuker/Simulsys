#requires -Version 7.0
<#
.SYNOPSIS
Summarize Panel HTTP timings from Compose or JSON lines and optional browser samples.
.EXAMPLE
./scripts/diagnose-latency.ps1 -Since 10m -BrowserFile latency.json
#>
[CmdletBinding()]
param(
    [ValidatePattern('^[1-9][0-9]*[smh]$')][string]$Since = '10m',
    [ValidateRange(0, 86400000)][int]$MinMs = 250,
    [ValidateRange(1, 500)][int]$Top = 15,
    [string]$LogFile,
    [string]$BrowserFile,
    [switch]$BrowserOnly,
    [switch]$Json
)
$ErrorActionPreference = 'Stop'
if ($BrowserOnly -and (!$BrowserFile -or $LogFile)) { throw '-BrowserOnly requires -BrowserFile and excludes -LogFile.' }

# Only display route templates present in the local checkout. Never echo an unknown
# path, query string, raw log, arbitrary error text or malformed browser record.
$routes = [Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
$routes.UnionWith([string[]]@('unmatched','fallback'))
$api = Join-Path $PSScriptRoot '../internal/panel'
Get-ChildItem $api -Recurse -File -Filter '*.go' -Exclude '*_test.go' | Select-String -Pattern '"(?:GET|HEAD|PUT|POST|PATCH|DELETE|OPTIONS) (/[^" ]+)"' -AllMatches | ForEach-Object {
    foreach ($match in $_.Matches) {
        $path = $match.Groups[1].Value
        [void]$routes.Add($path)
        [void]$routes.Add(($path -replace '\{[^}]+\}', ':id'))
    }
}
function NumberOrNull($Value) {
    if ($Value -is [ValueType] -and $Value -isnot [bool] -and $Value -ge 0 -and [double]::IsFinite($Value)) {
        return [math]::Round([double]$Value, 3)
    }
}
function RequestKey($Value) {
    if ($Value -is [string] -and $Value -cmatch '^[a-fA-F0-9]{8}-(?:[a-fA-F0-9]{4}-){3}[a-fA-F0-9]{12}$') { return $Value }
}
$requests = [Collections.Generic.List[object]]::new()
$navs = [Collections.Generic.List[object]]::new()
$byId = @{}
if ($BrowserFile) {
    try { $entries = Get-Content -Raw -LiteralPath $BrowserFile | ConvertFrom-Json -AsHashtable -Depth 8 }
    catch { throw 'Expected a JSON export from window.simulsysLatency().' }
    foreach ($row in $entries) {
        if ($row.kind -eq 'navigation' -and $row.page -cin 'list','practice','assessment','other' -and $row.status -cin 'pending','ready','failed','abandoned') {
            $navs.Add([pscustomobject]@{
                Nav = NumberOrNull $row.nav_seq; Page = $row.page; State = $row.status; InteractiveMs = NumberOrNull $row.interactive_ms
                Cached = if ($row.paper_cached -is [bool]) { $row.paper_cached }; Requests = NumberOrNull $row.request_count
                Errors = NumberOrNull $row.failed_request_count; Canceled = NumberOrNull $row.canceled_request_count
            })
        } elseif ($row.kind -eq 'api') {
            $id = RequestKey $row.request_id
            $item = [pscustomobject]@{
                RequestId = $id; Nav = NumberOrNull $row.nav_seq
                Route = if ($row.route -is [string] -and $routes.Contains($row.route)) { $row.route } else { 'other' }
                Method = if ($row.method -cin 'GET','HEAD','POST','PUT','PATCH','DELETE','OPTIONS') { $row.method } else { 'OTHER' }
                Status = NumberOrNull $row.status; Canceled = $row.canceled -eq $true
                ClientMs = NumberOrNull $row.duration_ms; QueueMs = NumberOrNull $row.queue_ms
                TtfbMs = NumberOrNull $row.ttfb_ms; ResponseMs = NumberOrNull $row.response_ms
                ServerMs = NumberOrNull $row.server_app_ms; DbMs = NumberOrNull $row.server_db_ms
                PoolMs = NumberOrNull $row.server_pool_ms; Queries = $null; Source = 'browser'
            }
            $requests.Add($item)
            if ($id) { $byId[$id] = $item }
        }
    }
}
function Read-PanelRequests {
    if ($LogFile) { Get-Content -LiteralPath $LogFile; return }
    if ($BrowserOnly) { return }
    docker compose --project-directory (Split-Path $PSScriptRoot) logs --no-color --no-log-prefix --since $Since panel 2>&1
    if ($LASTEXITCODE -ne 0) { throw 'Could not read Compose Panel logs. Supply -LogFile or -BrowserOnly.' }
}
$matched = 0
Read-PanelRequests | ForEach-Object {
    if ($_ -isnot [string] -or !$_.Contains('http_request')) { return }
    try { $row = $_ | ConvertFrom-Json -AsHashtable -Depth 8 -ErrorAction Stop } catch { return }
    if ($row.msg -cne 'http_request') { return }
    $id = RequestKey $row.request_id
    $ms = NumberOrNull $row.duration_ms
    if (!$id -or $null -eq $ms) { return }
    $matched++
    $item = $byId[$id]
    if (!$item) {
        if ($ms -lt $MinMs -and $row.status -lt 400 -and !$row.canceled) { return }
        $item = [pscustomobject]@{
            RequestId = $id; Nav = $null; Route = $null; Method = $null; Status = $null; Canceled = $false
            ClientMs = $null; QueueMs = $null; TtfbMs = $null; ResponseMs = $null
            ServerMs = $null; DbMs = $null; PoolMs = $null; Queries = $null; Source = 'panel'
        }
        $requests.Add($item)
    } else { $item.Source = 'both' }
    $item.Method = if ($row.method -cin 'GET','HEAD','POST','PUT','PATCH','DELETE','OPTIONS','CONNECT','TRACE') { $row.method } else { 'OTHER' }
    $item.Route = if ($row.route -is [string] -and $routes.Contains($row.route)) { $row.route } else { 'other' }
    $item.Status = NumberOrNull $row.status
    $item.Canceled = $item.Canceled -or $row.canceled -eq $true
    $item.ServerMs = $ms
    $item.DbMs = NumberOrNull $row.db_ms
    $item.Queries = NumberOrNull $row.db_queries
    $item.PoolMs = NumberOrNull $row.pool_wait_ms
}
$slow = @($requests | Where-Object {
    $_.ServerMs -ge $MinMs -or $_.ClientMs -ge $MinMs -or $_.Canceled -or $_.Status -ge 400 -or $null -eq $_.Status
} | Sort-Object { [math]::Max([double]$_.ServerMs, [double]$_.ClientMs) } -Descending -Top $Top)
$navigation = @($navs | Sort-Object Nav -Descending -Top $Top)
if ($Json) {
    [pscustomobject]@{ PanelSamples = $matched; Navigation = $navigation; Requests = $slow } | ConvertTo-Json -Depth 5
} else {
    if ($navigation.Count) { $navigation | Format-Table | Out-String -Width 200 }
    if ($slow.Count) { $slow | Format-Table -AutoSize | Out-String -Width 300 }
    else { Write-Host "No matching slow requests, errors or cancellations ($matched Panel samples)." }
}
