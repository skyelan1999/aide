# First-source-build recovery before a native host exists. The bootstrap already
# uses Windows PowerShell; the installed native host does not call this script.
param([switch]$RecycleBootstrapCache)
$ErrorActionPreference = 'Continue'
if ($RecycleBootstrapCache) {
    # Same process and receipt as the completed bootstrap. Never touch a
    # default/shared builder or wake a previously stopped builder just to GC.
    $stage = 'ownership receipt'
    try {
        $name = $env:AIDE_BOOT_BUILDER
        if ($env:DOCKER_HOST -or $name -cnotmatch '^aide-bootstrap-[a-f0-9]{12}$') { exit 0 }
        $receipt = @([IO.File]::ReadAllLines($env:AIDE_BOOT_RECEIPT))
        if ($receipt.Count -ne 1 -or $receipt[0] -cne $name) { exit 0 }
        $context = (& docker.exe context show 2>$null | Out-String).Trim()
        if ($LASTEXITCODE -ne 0 -or $context -cnotmatch '^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,100}$') { exit 0 }
        $endpoint = (& docker.exe context inspect $context --format '{{.Endpoints.docker.Host}}' 2>$null | Out-String).Trim()
        if ($LASTEXITCODE -ne 0 -or $endpoint -cnotmatch '^npipe:////\./pipe/') { exit 0 }
        $stage = 'builder inventory'
        # Literal json emits one record per builder; a Go template can also render its nodes.
        $inventory = @(& docker.exe buildx ls --format json 2>$null)
        if ($LASTEXITCODE -ne 0 -or ($inventory -join "`n").Length -gt 1048576) {
            Write-Host '[Aide] Bootstrap cache cleanup skipped: builder inventory unavailable.'
            exit 0
        }
        $entries = @($inventory | Where-Object { $_ } | ForEach-Object { ConvertFrom-Json -InputObject $_ -ErrorAction Stop } | Where-Object { $_.Name -ceq $name })
        if ($entries.Count -ne 1) {
            Write-Host '[Aide] Bootstrap cache cleanup skipped: could not identify one owned builder.'
            exit 0
        }
        $builder = $entries[0]
        $nodes = @($builder.Nodes)
        if ($builder.Driver -cne 'docker-container' -or $builder.Dynamic -isnot [bool] -or $builder.Dynamic -or $nodes.Count -ne 1 -or
            $nodes[0].Endpoint -cne $context -or $nodes[0].Name -cne ($name + '0') -or $nodes[0].Status -cne 'running') {
            Write-Host '[Aide] Bootstrap cache cleanup skipped: the owned builder node was not verified.'
            exit 0
        }
        $stage = 'prune invocation'
        $cli = Get-Command docker.exe -CommandType Application -ErrorAction Stop | Select-Object -First 1
        $pruneArguments = @('buildx', 'prune', '--builder', $name, '--force', '--filter', 'type=regular',
            '--filter', 'until=24h', '--max-used-space', '5GB')
        # Keep the Process returned by CreateProcess rather than Start-Process's
        # reopened process wrapper, which can lose a fast child's exit status.
        # All arguments are fixed literals or the validated builder name above.
        $start = New-Object System.Diagnostics.ProcessStartInfo
        $start.FileName = $cli.Path
        $start.Arguments = $pruneArguments -join ' '
        $start.UseShellExecute = $false
        $proc = [System.Diagnostics.Process]::Start($start)
        $stage = 'prune wait'
        try {
            if (-not $proc.WaitForExit(45000)) {
                try { $proc.Kill() } catch [InvalidOperationException] { }
                Write-Host '[Aide] Bootstrap cache cleanup timed out; the compiled launcher is retained.'
            } elseif ($proc.ExitCode -ne 0) {
                Write-Host '[Aide] Bootstrap cache cleanup did not finish; the compiled launcher is retained.'
            }
        } finally { $proc.Dispose() }
    } catch {
        $cause = $_.Exception.GetBaseException()
        $detail = $cause.GetType().Name
        if ($cause -is [ComponentModel.Win32Exception]) { $detail += ' ' + $cause.NativeErrorCode }
        Write-Host "[Aide] Could not verify automatic bootstrap cache cleanup ($stage; $detail)."
    }
    exit 0
}
function Start-AideMirrorBuilder {
    # Never update the default builder, a remote builder or an existing custom node.
    $name = $env:AIDE_BOOT_BUILDER
    if ($env:DOCKER_HOST -or $name -cnotmatch '^aide-bootstrap-[a-f0-9]{12}$') { return $false }
    $receipt = @([IO.File]::ReadAllLines($env:AIDE_BOOT_RECEIPT))
    if ($receipt.Count -ne 1 -or $receipt[0] -cne $name) { return $false }
    $context = (& docker.exe context show 2>$null | Out-String).Trim()
    if ($LASTEXITCODE -ne 0 -or $context -cnotmatch '^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,100}$') { return $false }
    $endpoint = (& docker.exe context inspect $context --format '{{.Endpoints.docker.Host}}' 2>$null | Out-String).Trim()
    if ($LASTEXITCODE -ne 0 -or $endpoint -cnotmatch '^npipe:////\./pipe/') { return $false }
    $inventory = @(& docker.exe buildx ls --format json 2>$null)
    if ($LASTEXITCODE -ne 0 -or ($inventory -join "`n").Length -gt 1048576) { return $false }
    $entries = @($inventory | Where-Object { $_ } | ForEach-Object { ConvertFrom-Json -InputObject $_ -ErrorAction Stop } | Where-Object { $_.Name -ceq $name })
    if ($entries.Count -ne 1) { return $false }
    $builder = $entries[0]
    $nodes = @($builder.Nodes)
    if ($builder.Driver -cne 'docker-container' -or $builder.Dynamic -isnot [bool] -or $builder.Dynamic -or $nodes.Count -ne 1 -or
        $nodes[0].Endpoint -cne $context -or $nodes[0].Name -cne ($name + '0') -or $nodes[0].Status -cnotin @('inactive','stopped')) { return $false }
    # Buildx replaces driver options, so do not change a customized profile.
    $expected = @{'memory'='4g';'memory-swap'='4g';'cpu-period'='100000';'cpu-quota'='200000';'restart-policy'='no'}
    $options = $nodes[0].DriverOpts
    if (-not $options) { return $false }
    if ($options.image) { $expected['image'] = 'moby/buildkit:buildx-stable-1' }
    if (@($options.PSObject.Properties).Count -ne $expected.Count) { return $false }
    foreach ($key in $expected.Keys) { if ($options.$key -cne $expected[$key]) { return $false } }
    if ($nodes[0].Flags -and ($nodes[0].Flags -join ' ') -cne '--allow-insecure-entitlement=network.host') { return $false }
    $configure = @('buildx','create','--name',$name,'--node',($name + '0'),'--driver','docker-container',
        '--driver-opt','memory=4g,memory-swap=4g,cpu-period=100000,cpu-quota=200000,restart-policy=no','--driver-opt')
    $kit = 'docker.m.daocloud.io/moby/buildkit:buildx-stable-1@sha256:806a47f64ca083ba5729962932a9a5221cce2caf09948e20e671161835091f0c'
    Write-Host '[Aide] Retrying BuildKit with a digest-pinned mirror on the inactive checkout builder.'
    & docker.exe @configure ('image=' + $kit) $context | Out-Host
    if ($LASTEXITCODE -ne 0) { return $false }
    try {
        & docker.exe buildx inspect --bootstrap $name | Out-Null
        $ready = $LASTEXITCODE -eq 0
    } finally {
        & docker.exe @configure 'image=moby/buildkit:buildx-stable-1' $context | Out-Host
        if ($LASTEXITCODE -ne 0) { throw 'Cannot restore the owned builder default' }
    }
    return $ready
}

# Only parse literal public switches. Never source .env or forward its secrets.
function Get-AideSwitch($name, $default) {
    $value = [Environment]::GetEnvironmentVariable($name)
    if ($value) { return $value }
    if (Test-Path -LiteralPath '.env' -PathType Leaf) {
        foreach ($line in [IO.File]::ReadAllLines((Join-Path (Get-Location) '.env'))) {
            if ($line -cmatch ('^\s*(?:export\s+)?' + $name + '\s*=\s*["'']?([a-z0-9]+)["'']?\s*(?:#.*)?$')) { $default = $Matches[1] }
        }
    }
    return $default
}

$command = @('buildx', 'build', '--builder', $env:AIDE_BOOT_BUILDER, '--load', '--pull=false', '--progress', 'plain',
    '--target', 'native-launcher', '--file', 'Dockerfile', '--build-arg',
    ('AIDE_LAUNCHER_ARCH=' + $env:AIDE_BOOT_ARCH), '--tag', $env:AIDE_BOOT_IMAGE)
$enabled = (Get-AideSwitch 'AIDE_CN_SOURCE_FALLBACK' '1') -ne '0'
$mode = Get-AideSwitch 'AIDE_BUILD_SOURCE' 'auto'
if ($mode -cnotin @('auto','standard','china')) { Write-Host 'Invalid AIDE_BUILD_SOURCE.'; exit 2 }
if (-not $enabled) { $command += @('--build-arg', 'AIDE_CN_SOURCE_FALLBACK=0') }
$china = $enabled -and $mode -ceq 'china'
if ($china) { $command += @('--build-arg','AIDE_APT_SOURCE=china') }
$defaults = [IO.File]::ReadAllText((Join-Path (Get-Location) 'Dockerfile'))
$mirror = 'docker.m.daocloud.io/library/'
$bases = @{}
$overrides = @{}
foreach ($key in @('PYTHON_BASE', 'NODE_BASE', 'GO_BASE')) {
    $match = [regex]::Match($defaults, '(?m)^ARG ' + $key + '=([^\r\n ]+)')
    if (-not $match.Success) { continue }
    $ref = $match.Groups[1].Value
    $canonical = $ref -creplace '^(docker\.m\.daocloud\.io/library/|docker\.io/library/|docker\.io/|library/)', ''
    if ($canonical -cnotmatch '^(python|node|golang)(:[A-Za-z0-9_.-]+)?(@sha256:[a-f0-9]{64})?$') { continue }
    $bases[$key] = $canonical
    if ($china -or $ref.StartsWith($mirror)) { $overrides[$key] = $mirror + $canonical }
}
$mapped = @{}
$bootRetried = $false
for ($attempt = 0; $attempt -le 4; $attempt++) {
    $argsForBuild = $command
    foreach ($key in $overrides.Keys) { $argsForBuild += @('--build-arg', ($key + '=' + $overrides[$key])) }
    $tail = New-Object Text.StringBuilder
    & docker.exe @argsForBuild '.' 2>&1 | ForEach-Object {
        $text = $_.ToString()
        Write-Host $text
        [void]$tail.AppendLine($text)
        if ($tail.Length -gt 262144) { [void]$tail.Remove(0, $tail.Length - 262144) }
    }
    $code = $LASTEXITCODE
    if ($code -eq 0) { exit 0 }
    if (-not $enabled -or $attempt -eq 4) { exit $code }
    $vertices = @{}
    $errors = ''
    foreach ($line in ($tail.ToString() -split "`n")) {
        $id = ''
        if ($line -match '^#([0-9]+) ') { $id = $Matches[1] }
        if ($id -and $line -match 'load metadata for | FROM |pulling image |resolve (docker\.io|docker\.m\.daocloud\.io)/') { $vertices[$id] = $line }
        if ($line -notmatch 'ERROR|error:|failed to solve:|failed to build:|Error response from daemon' -or
            $line -match 'no space left|checksum mismatch|digest mismatch|certificate signed by unknown|x509:|failed to verify|out of memory') { continue }
        if ($line -match 'failed to (resolve source metadata|authorize|fetch (anonymous |oauth )?token|do request)|pull access denied|unexpected status from (HEAD|GET)|429 Too Many Requests|toomanyrequests|TLS handshake timeout|timeout (exceeded )?(while )?awaiting (response )?headers|request canceled while waiting for connection|i/o timeout|context deadline exceeded|connection (timed out|refused|reset)|no such host|temporary failure in name resolution|network is unreachable|unexpected EOF|: EOF|50[0234] (bad gateway|gateway timeout|service unavailable|internal server error)') {
            $errors += $vertices[$id] + "`n" + $line + "`n"
        }
    }
    if (-not $bootRetried -and $errors -match '(^|[\s"''=])(docker\.io/)?moby/buildkit:buildx-stable-1($|[\s,:@"'']|\.{3})|https://registry-1\.docker\.io/v2/moby/buildkit/manifests/buildx-stable-1') {
        $bootRetried = $true
        try { if (Start-AideMirrorBuilder) { continue } } catch { Write-Host '[Aide] Unable to verify the checkout builder or bootstrap BuildKit.' }
        exit $code
    }
    $changed = $false
    foreach ($key in $bases.Keys) {
        $canonical = $bases[$key]
        $public = '(^|[\s"''=])(docker\.io/|library/|docker\.io/library/|docker\.m\.daocloud\.io/library/)?'
        if ($mapped.ContainsKey($key) -or $errors -cnotmatch ($public + [regex]::Escape($canonical) + '($|[\s,:@"'']|\.{3})')) { continue }
        if ($overrides[$key]) { $overrides[$key] = $canonical } else { $overrides[$key] = $mirror + $canonical }
        $mapped[$key] = $true
        $changed = $true
    }
    if (-not $changed) { exit $code }
    Write-Host '[Aide] Retrying matching public base images with the same tag/digest on the alternate source.'
}
exit 1
