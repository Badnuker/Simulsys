#requires -Version 5.1
[CmdletBinding(PositionalBinding=$false)]
param(
    [Alias('-role')][ValidateSet('standalone','panel','node')][string] $Role = 'standalone',
    [Alias('-action')][ValidateSet('init','remote','renew','check','export','token','mtls')][string] $Action = 'init',
    [Alias('-config-dir','config-dir')][ValidateNotNullOrEmpty()][string] $ConfigDir,
    [Alias('-config-only','config-only')][switch] $ConfigOnly,
    [Alias('-tls')][switch] $Tls,
    [Alias('-bind')][string] $Bind,
    [Alias('-host','Host')][string] $ServerName,
    [Alias('-control-port','control-port')][string] $ControlPort = '2078',
    [Alias('-data-port','data-port')][string] $DataPort = '2081',
    [Alias('-import-dir','import-dir')][string] $ImportDir,
    [Alias('-mtls-dir','mtls-dir')][string] $MtlsDir,
    [Alias('-profile','Profile')][string] $NodeProfile,
    [Alias('-ask-password','ask-password')][switch] $AskPassword,
    [Alias('-password-stdin','password-stdin')][switch] $PasswordStdin,
    [Alias('-token-stdin','token-stdin')][switch] $TokenStdin
)
$ErrorActionPreference = 'Stop'
function Stop-Install([string] $Message) {
    [Console]::Error.WriteLine("Simulsys: $Message")
    exit 1
}

# Compose prioritizes the ambient environment over the generated env file.
foreach ($key in [Environment]::GetEnvironmentVariables().Keys) {
    if ($key -match '^(COMPOSE_(PROJECT_NAME|FILE|ENV_FILES|PROFILES)|DOCKER_DEFAULT_PLATFORM|POSTGRES_\w*|INTERNAL_DATA_BASE_URL|SIMULSYS_(CONFIG_DIR|ROLE|VERSION|BOOTSTRAP_\w*|ENROLLMENT_TOKEN|DATA_TOKEN_SECRET|PANEL_ADDR|REMOTE\w*|TLS_DIR|MTLS_DIR|TLS_SERVER_NAME|CONTROL_PORT|DATA_PORT|CA_\w*))$') {
        Stop-Install "Unset conflicting environment variable $key and rerun."
    }
}

$Role = $Role.ToLowerInvariant()
$Action = $Action.ToLowerInvariant()
if ($Action -eq 'mtls' -and !$MtlsDir) { Stop-Install 'Specify --mtls-dir for client authentication.' }
$roleDir = Join-Path $PSScriptRoot $Role
foreach ($dir in $PSScriptRoot, $roleDir) {
    if (Test-Path -LiteralPath (Join-Path $dir '.env')) {
        Stop-Install 'Remove conflicting .env; this bundle uses deployment.env.'
    }
}
$default = Join-Path $PSScriptRoot 'config'
$explicit = $PSBoundParameters.ContainsKey('ConfigDir')
if (!$explicit) { $ConfigDir = $default }
$config = $ExecutionContext.SessionState.Path.GetUnresolvedProviderPathFromPSPath($ConfigDir).TrimEnd('\')
$marker = Join-Path $PSScriptRoot '.simulsys-id'
$idFile = Join-Path $config 'deployment.id'
$envFile = Join-Path $config 'deployment.env'
function Assert-NotLink($Path) {
    if ((Test-Path -LiteralPath $Path) -and ((Get-Item -LiteralPath $Path -Force).Attributes -band [IO.FileAttributes]::ReparsePoint)) {
        Stop-Install 'Use a private directory and regular identity files, not links.'
    }
}
Assert-NotLink $config
Assert-NotLink $marker
$id = $null
$remote = $false
if (Test-Path -LiteralPath $config) {
    if (!(Test-Path -LiteralPath $config -PathType Container)) { Stop-Install 'Expected a dedicated --config-dir.' }
    if (Test-Path -LiteralPath (Join-Path $config '.writer')) {
        Stop-Install 'Check that no writer is running before removing .writer; restore any partial configuration from backup.'
    }

    if (Get-ChildItem -LiteralPath $config -Force | Select-Object -First 1) {
        foreach ($file in $idFile, $envFile) {
            Assert-NotLink $file
            if (!(Test-Path -LiteralPath $file -PathType Leaf)) {
                Stop-Install "Restore the original $([IO.Path]::GetFileName($file)) before starting; do not replace existing volumes."
            }
        }
        $id = [IO.File]::ReadAllText($idFile).TrimEnd("`n")
        $lines = [IO.File]::ReadAllLines($envFile)
        if ($id -cnotmatch '^simulsys-[a-f0-9]{24}$' -or $lines -cnotcontains "COMPOSE_PROJECT_NAME=$id") {
            Stop-Install 'Deployment identity conflict; restore matching deployment.id and deployment.env.'
        }
        if ($lines -cnotcontains "SIMULSYS_ROLE=$Role") { Stop-Install 'Role conflict; use the original --role and --config-dir.' }
        if (!$explicit -and (!(Test-Path -LiteralPath $marker) -or [IO.File]::ReadAllText($marker).TrimEnd("`n") -ne "$id $config")) {
            Stop-Install 'Unbound deployment; pass the original --config-dir explicitly to reuse it.'
        }
        $remote = $lines -ccontains 'SIMULSYS_REMOTE=true'
    }
}
if (!$id -and ($Action -ne 'init' -or ($config -eq $default -and (Test-Path -LiteralPath $marker)))) {
    Stop-Install 'Restore the original deployment.id and deployment.env or pass the original --config-dir.'
}

if ($Role -eq 'node' -and !$id -and !$NodeProfile) { Stop-Install 'A new Judge Node needs a trusted --profile node-profile.json from Panel.' }
if ((($Role -eq 'panel' -and !$id) -or $Action -eq 'remote') -and !$Bind) { Stop-Install 'Specify --bind with the private IP of this Panel host.' }
if ($NodeProfile) {
    if ($Role -ne 'node' -or $Action -ne 'init' -or !(Test-Path -LiteralPath $NodeProfile -PathType Leaf)) {
        Stop-Install 'Use --profile with an existing file and --role node.'
    }
    $NodeProfile = (Get-Item -LiteralPath $NodeProfile).FullName
}
if ($Bind) {
    if ($Role -eq 'node' -or $Action -notin 'init','remote') { Stop-Install 'Use --bind on Panel during init or remote.' }
} elseif ($ServerName -or $ControlPort -ne '2078' -or $DataPort -ne '2081') { Stop-Install 'Remote settings require --bind.' }
if ($ImportDir) {
    if (!$Bind -and $Action -ne 'renew') { Stop-Install 'Use --import-dir with --bind or renew.' }
    $ImportDir = (Get-Item -LiteralPath $ImportDir).FullName
}
if ($MtlsDir) {
    if ($Action -notin 'init','remote','mtls') { Stop-Install 'Use --mtls-dir during init, remote or mtls.' }
    if ($Role -ne 'node' -and !$Bind -and !$remote) { Stop-Install 'mTLS requires remote access.' }
    $MtlsDir = (Get-Item -LiteralPath $MtlsDir).FullName
    $mtlsFiles = @('client-ca.crt')
    if ($Role -ne 'panel') { $mtlsFiles += 'client.crt','client.key' }
    foreach ($name in $mtlsFiles) {
        $path = Join-Path $MtlsDir $name
        Assert-NotLink $path
        if (!(Test-Path -LiteralPath $path -PathType Leaf)) { Stop-Install "Provide a regular $name in --mtls-dir." }
    }
}
if ("$config$ImportDir$MtlsDir$NodeProfile" -match '[,"]') { Stop-Install 'Use paths without commas or double quotes for Docker bind mounts.' }
if ($Role -eq 'node' -and $Tls) { Stop-Install 'Web TLS requires Panel.' }
if ($AskPassword -or $PasswordStdin) {
    if ($Action -ne 'init' -or $id -or $Role -eq 'node') { Stop-Install 'Only set the admin password during the first Panel installation.' }
    if ($AskPassword -and $PasswordStdin) { Stop-Install 'Choose a single secret input option.' }
}
if ($TokenStdin -and $Action -ne 'token' -and ($Role -ne 'node' -or $id)) { Stop-Install 'Use --action token to replace the Enrollment Token.' }

$ports = @{}
function Add-Port([string] $Port, [string] $Fallback) {
    if (!$Port) { $Port = $Fallback }
    if ($Port -notmatch '^[1-9][0-9]{0,4}\z' -or [int]$Port -gt 65535) { Stop-Install 'Use numeric host ports in 1-65535.' }
    if ($ports[$Port]) { Stop-Install "Host port conflict on $Port; choose distinct published ports." }
    $ports[$Port] = $true
}
if ($Role -ne 'node') {
    Add-Port $env:SIMULSYS_HTTP_PORT 2077
    Add-Port $env:SIMULSYS_PANEL_OPS_PORT 2079
    if ($Tls) { Add-Port $env:SIMULSYS_TLS_HTTP_PORT 80; Add-Port $env:SIMULSYS_TLS_HTTPS_PORT 443 }
    if ($Bind) { Add-Port $ControlPort; Add-Port $DataPort }
    elseif ($remote) {
        foreach ($line in $lines) { if ($line -cmatch '^SIMULSYS_(CONTROL|DATA)_PORT=(.*)$') { Add-Port $Matches[2] } }
    }
}
if ($Role -ne 'panel') { Add-Port $env:SIMULSYS_NODE_OPS_PORT 2080 }

$invalid = 'Invalid image inventory; verify the bundle checksum and extract a fresh copy.'
$version = ([IO.File]::ReadAllText((Join-Path $PSScriptRoot 'release.json')) | ConvertFrom-Json).version
if ($version -cnotmatch '^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)-alpha\.(0|[1-9][0-9]*)\z') { Stop-Install $invalid }
$inventory = @{}
$refs = @{}
$digest = 'sha256:[0-9a-f]{64}'
$pattern = "^(linux/(amd64|arm64)) (panel|postgres|judge-node|go-judge|caddy) ([a-z0-9./:@-]+) ($digest) (-|[0-9a-f]{64}) ($digest) ($digest)$"
foreach ($row in [IO.File]::ReadAllLines((Join-Path $PSScriptRoot 'images.txt'))) {
    if ($row -cnotmatch $pattern) { Stop-Install $invalid }
    $target, $arch, $service, $ref, $image, $hash, $child, $index = $Matches[1], $Matches[2], $Matches[3], $Matches[4], $Matches[5], $Matches[6], $Matches[7], $Matches[8]
    if (!$inventory.Count) { $online = $hash -eq '-' }
    if ($online -ne ($hash -eq '-')) { Stop-Install $invalid }
    if (!$online) {
        $expected = "simulsys-offline/${service}:$version-$arch"
    } elseif ($service -in 'postgres','caddy') {
        if ($ref -cnotmatch ':([0-9]+(\.[0-9]+)*-alpine)@') { Stop-Install $invalid }
        $expected = "docker.io/library/${service}:$($Matches[1])@$index"
    } else {
        $expected = "ghcr.io/badnuker/simulsys/${service}:$version@$index"
    }
    if ($ref -cne $expected -or ($refs[$service] -and $refs[$service] -cne $ref)) { Stop-Install $invalid }
    $refs[$service] = $ref
    if (!$inventory.ContainsKey($target)) { $inventory[$target] = [ordered]@{} }
    if ($inventory[$target][$service]) { Stop-Install $invalid }
    $inventory[$target][$service] = @{ Ref=$ref; Hash=$hash; Ids=@($image,$child,$index) }
}
if (!$inventory.Count -or (!$online -and $inventory.Count -ne 1)) { Stop-Install $invalid }
foreach ($group in $inventory.Values) { if ($group.Count -ne 5) { Stop-Install $invalid } }
if ($id -and $lines -cnotcontains "SIMULSYS_VERSION=$version") { Stop-Install 'Version conflict; restore the matching bundle.' }

# Only a fresh deployment cannot own an existing listener.
if (!$id) {
    $network = [Net.NetworkInformation.IPGlobalProperties]::GetIPGlobalProperties()
    foreach ($listener in $network.GetActiveTcpListeners()) {
        if ($ports[[string]$listener.Port]) { Stop-Install "Host port $($listener.Port) is in use; free it or configure another port." }
    }
}

$engine = 'Use a running Linux Docker Engine 26+ with Compose 2.35+ and access to Docker Desktop.'
$info = docker info --format '{{.OSType}}/{{.Architecture}} {{.CgroupVersion}} {{.MemoryLimit}}'
if ($LASTEXITCODE) { Stop-Install $engine }
switch ($info.Split(' ')[0]) {
    { $_ -in 'linux/x86_64','linux/amd64' } { $platform = 'linux/amd64' }
    { $_ -in 'linux/aarch64','linux/arm64' } { $platform = 'linux/arm64' }
    default { Stop-Install "$engine Unsupported architecture." }
}
if (!$inventory.ContainsKey($platform)) { Stop-Install "Wrong architecture; get a bundle supporting $platform." }
if ($Role -ne 'panel' -and $info -notmatch ' 2 true$') {
    Stop-Install 'Judge Node needs cgroup v2 with memory limits enabled; use a supported Linux engine.'
}
$api = docker version --format '{{.Server.APIVersion}}'
if ($LASTEXITCODE -or [version]$api -lt [version]'1.45') { Stop-Install $engine }
$composeVersion = docker compose version --short
if ($LASTEXITCODE -or $composeVersion -notmatch '^v?(\d+\.\d+)' -or [version]$Matches[1] -lt [version]'2.35') { Stop-Install $engine }

# Windows can bypass parent traversal checks. Protect existing children as
# well as inheriting onto newly written files.
if ($IsLinux) {
    $uidNumber = id -u
    $gidNumber = id -g
    if ($uidNumber -notmatch '^\d+$' -or $gidNumber -notmatch '^\d+$') { Stop-Install 'Cannot resolve the invoking user.' }
    $helperUser = "${uidNumber}:$gidNumber"
} else {
    $user = [Security.Principal.WindowsIdentity]::GetCurrent().User
    $system = [Security.Principal.SecurityIdentifier]::new('S-1-5-18')
    $helperUser = '0:0'
}
function Protect-Config([IO.FileSystemInfo] $Item) {
    if ($Item.Attributes -band [IO.FileAttributes]::ReparsePoint) { Stop-Install 'Restore configuration files without links.' }
    if ($IsLinux) {
        if ($Item -is [IO.DirectoryInfo]) {
            chmod 700 -- $Item.FullName
            if ($LASTEXITCODE) { Stop-Install 'Cannot protect configuration directory.' }
            foreach ($child in Get-ChildItem -LiteralPath $Item.FullName -Force) { Protect-Config $child }
        } elseif ($Item.Name -like 'deployment.*' -or $Item.Name -eq 'ca.key') {
            chmod 600 -- $Item.FullName
            if ($LASTEXITCODE) { Stop-Install 'Cannot protect deployment secrets.' }
        }
        return
    }
    if ($Item -is [IO.DirectoryInfo]) {
        $acl = [Security.AccessControl.DirectorySecurity]::new()
        $inherit = 'ContainerInherit,ObjectInherit'
    } else {
        $acl = [Security.AccessControl.FileSecurity]::new()
        $inherit = 'None'
    }
    $acl.SetAccessRuleProtection($true, $false)
    foreach ($sid in $user, $system) {
        $acl.AddAccessRule([Security.AccessControl.FileSystemAccessRule]::new($sid, 'FullControl', $inherit, 'None', 'Allow'))
    }
    if ($PSVersionTable.PSVersion.Major -ge 7) {
        [IO.FileSystemAclExtensions]::SetAccessControl($Item, $acl)
    } else {
        $Item.SetAccessControl($acl)
    }
    if ($Item -is [IO.DirectoryInfo]) {
        foreach ($child in Get-ChildItem -LiteralPath $Item.FullName -Force) { Protect-Config $child }
    }
}
if ($id) { Protect-Config (Get-Item -LiteralPath $config -Force) }

# Never infer an identity from Docker or adopt unrelated volumes.
$started = Join-Path $config 'deployment.started'
if (!$id) {
    if (!$explicit) {
        $others = docker volume ls --filter 'name=^simulsys-[a-f0-9]{24}_' --format '{{.Name}}'
        if ($LASTEXITCODE) { Stop-Install $engine }
        if ($others) { Stop-Install 'Existing deployment volumes found. Pass the original --config-dir to reuse them, or explicitly choose an empty directory for a separate deployment.' }
    }
} else {
    $volumes = @(docker volume ls --filter "name=^${id}_" --format '{{.Name}}')
    if ($LASTEXITCODE) { Stop-Install $engine }
    if (Test-Path -LiteralPath $started) {
        Assert-NotLink $started
        if ([IO.File]::ReadAllText($started).TrimEnd("`n") -cne $id) { Stop-Install 'Deployment identity conflict; restore the matching snapshot.' }
    }
    if ($volumes -or (Test-Path -LiteralPath $started)) {
        $required = @('simulsys_plugins')
        if ($Role -ne 'panel') { $required += 'simulsys_node_work' }
        if ($Role -ne 'node') { $required += 'simulsys_pgdata','simulsys_storage' }
        foreach ($suffix in $required) {
            if ($volumes -cnotcontains "${id}_$suffix") { Stop-Install "Restore the missing volume ${id}_$suffix from the matching snapshot." }
        }
    }
    if ($volumes) {
        $metadata = docker volume inspect @volumes | ConvertFrom-Json
        if ($LASTEXITCODE) { Stop-Install $engine }
        foreach ($volume in $metadata) {
            if ($volume.Labels.'com.docker.compose.project' -cne $id -or $volume.Name -cne "${id}_$($volume.Labels.'com.docker.compose.volume')") {
                Stop-Install "Volume identity conflict: restore the matching volume $($volume.Name)."
            }
        }
    }
}

$selected = @()
$helper = $refs['panel']
if ($Role -ne 'node') { $selected += 'panel','postgres' } else { $helper = $refs['judge-node'] }
if ($Role -ne 'panel') { $selected += 'judge-node','go-judge' }
if ($Role -ne 'node' -and ($Role -eq 'panel' -or $Tls -or $remote -or $Bind)) { $selected += 'caddy' }
$images = $inventory[$platform]
if (!$online) {
    # Check all required archives before loading any of them.
    foreach ($service in $selected) {
        $archive = Join-Path $PSScriptRoot "images/$service.tar"
        Assert-NotLink $archive
        if (!(Test-Path -LiteralPath $archive -PathType Leaf)) { Stop-Install "Missing $service archive; verify the offline ZIP." }
        $stream = [IO.File]::OpenRead($archive)
        $sha = [Security.Cryptography.SHA256]::Create()
        try { $actual = [BitConverter]::ToString($sha.ComputeHash($stream)).Replace('-', '') }
        finally { $stream.Dispose(); $sha.Dispose() }
        if ($actual -ne $images[$service].Hash) {
            Stop-Install "Checksum mismatch for $service; replace the damaged offline ZIP."
        }
    }
}
function Test-Image($Item) {
    $ErrorActionPreference = 'Continue'
    $metadata = docker image inspect --format '{{.Os}}/{{.Architecture}} {{.Id}}' $Item.Ref 2>$null
    if ($LASTEXITCODE) { return $false }
    $os, $actual = $metadata.Split(' ')
    return $os -ceq $platform -and $Item.Ids -ccontains $actual
}
foreach ($service in $selected) {
    $item = $images[$service]
    if (Test-Image $item) { continue }
    if ($online) {
        docker pull --platform $platform $item.Ref
        if ($LASTEXITCODE) { Stop-Install "Cannot pull $service; check registry access or use the offline ZIP." }
    } else {
        docker image load --input (Join-Path $PSScriptRoot "images/$service.tar")
        if ($LASTEXITCODE) { Stop-Install "Cannot import $service; verify the offline ZIP." }
    }
    if (!(Test-Image $item)) { Stop-Install "Wrong image identity or architecture for $service; restore the matching release." }
}

if (!$id) {
    [void][IO.Directory]::CreateDirectory($config)
    if (Get-ChildItem -LiteralPath $config -Force | Select-Object -First 1) { Stop-Install 'Configuration changed during image preparation; rerun with the original --config-dir.' }
    Protect-Config (Get-Item -LiteralPath $config -Force)
}

$run = @('run','--rm','--pull','never','--network','none','--read-only','--cap-drop','ALL','--security-opt','no-new-privileges',
    '--user',$helperUser,'--mount',"type=bind,src=$config,dst=/config",'--entrypoint','/usr/local/bin/simulsys-deploy')
$command = @($helper,$Action,'--dir','/config')
if ($id) { $command += '--id',$id }
if ($Action -in 'init','check') { $command += '--role',$Role,'--version',$version }
if ($Bind) {
    $command += '--bind',$Bind,'--control-port',$ControlPort,'--data-port',$DataPort
    if ($ServerName) { $command += '--host',$ServerName }
}
if ($NodeProfile) {
    $run += '--mount',"type=bind,src=$NodeProfile,dst=/input/node-profile.json,readonly"
    $command += '--profile','/input/node-profile.json'
}
if ($ImportDir) {
    $run += '--mount',"type=bind,src=$ImportDir,dst=/input,readonly"
    $command += '--import-dir','/input'
}
if ($MtlsDir) {
    foreach ($name in $mtlsFiles) {
        $path = Join-Path $MtlsDir $name
        $run += '--mount',"type=bind,src=$path,dst=/mtls/$name,readonly"
    }
    $command += '--mtls-dir','/mtls'
}
if ($PasswordStdin -or $AskPassword) { $command += '--password-stdin' }
$prompt = $null
if ($Action -eq 'token' -or ($Role -eq 'node' -and !$id)) {
    if ($Role -eq 'panel') { Stop-Install 'Panel-only deployments cannot replace a node token.' }
    $prompt = '15-minute Enrollment Token from Panel'
} elseif ($AskPassword) { $prompt = 'Initial admin password' }

$OutputEncoding = [Text.UTF8Encoding]::new($false)
if ($TokenStdin -or $PasswordStdin) {
    if (![Console]::IsInputRedirected) { Stop-Install 'Pipe the secret on stdin, or use the hidden interactive prompt.' }
    $reader = [IO.StreamReader]::new([Console]::OpenStandardInput(), $OutputEncoding)
    try { $reader.ReadLine() | docker @run -i @command } finally { $reader.Dispose() }
} elseif ($prompt) {
    $secure = Read-Host -Prompt $prompt -AsSecureString
    $ptr = [Runtime.InteropServices.Marshal]::SecureStringToBSTR($secure)
    try { [Runtime.InteropServices.Marshal]::PtrToStringBSTR($ptr) | docker @run -i @command }
    finally { [Runtime.InteropServices.Marshal]::ZeroFreeBSTR($ptr); $secure.Dispose() }
} else {
    docker @run @command
}
if ($LASTEXITCODE) { Stop-Install 'Configuration failed; keep existing volumes and restore the matching files if damaged.' }
$id = [IO.File]::ReadAllText($idFile).TrimEnd("`n")
if ($config -eq $default) { [IO.File]::WriteAllText($marker, "$id $config`n", $OutputEncoding) }
Write-Host "Configuration: $config"
if ($Action -eq 'export') { Write-Host "Node Connection Profile: $config\node-profile.json" }
$file = Join-Path $roleDir 'compose.yaml'
$active = [IO.File]::ReadAllLines($envFile)
if ($active -cmatch '^SIMULSYS_MTLS_DIR=') {
    $file = Join-Path $roleDir 'compose.mtls.yaml'
} elseif ($Role -eq 'standalone' -and $active -ccontains 'SIMULSYS_REMOTE=true') {
    $file = Join-Path $roleDir 'compose.remote.yaml'
}
$compose = @('compose','--env-file',$envFile,'--project-name',$id,'-f',$file)
if ($Tls) { $compose += '--profile','tls' }
$env:SIMULSYS_CONFIG_DIR = $config
try {
    $resolved = docker @compose config --images 2>$null
    if ($LASTEXITCODE) { Stop-Install 'Invalid Compose settings. Check ports, binds, subnet and the matching deployment.env.' }
    foreach ($ref in $resolved) {
        if ($refs.Values -cnotcontains $ref) { Stop-Install 'Compose image conflict; extract a matching bundle.' }
    }
    if ($ConfigOnly -or $Action -in 'check','export') { return }
    # Persist the volume reservation before a service can write data.
    if (!(Test-Path -LiteralPath $started)) {
        docker @compose create --no-build --pull never
        if ($LASTEXITCODE) { Stop-Install 'Cannot create deployment; check Compose settings and keep existing volumes.' }
        [IO.File]::WriteAllText($started, "$id`n", $OutputEncoding)
    }
    docker @compose up --detach --no-build --pull never --wait --wait-timeout 180
    if ($LASTEXITCODE) { Stop-Install 'Services not ready. Check port/subnet conflicts, sandbox cgroup permissions and Panel connectivity. For an expired Enrollment Token, issue a new one and rerun with --action token. Keep volumes and configuration.' }
    Write-Host "Deployment $id is ready."
} finally {
    Remove-Item Env:SIMULSYS_CONFIG_DIR
}
