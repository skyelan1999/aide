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
$command = @('buildx', 'build', '--builder', $env:AIDE_BOOT_BUILDER, '--load', '--pull=false',
    '--target', 'native-launcher', '--file', 'Dockerfile', '--build-arg',
    ('AIDE_LAUNCHER_ARCH=' + $env:AIDE_BOOT_ARCH), '--tag', $env:AIDE_BOOT_IMAGE)
$enabled = $env:AIDE_CN_SOURCE_FALLBACK -ne '0'
if (-not $enabled) { $command += @('--build-arg', 'AIDE_CN_SOURCE_FALLBACK=0') }
$defaults = [IO.File]::ReadAllText((Join-Path (Get-Location) 'Dockerfile'))
$mapped = @{}
for ($attempt = 0; $attempt -le 3; $attempt++) {
    $tail = New-Object Text.StringBuilder
    & docker.exe @command '.' 2>&1 | ForEach-Object {
        $text = $_.ToString()
        Write-Host $text
        [void]$tail.AppendLine($text)
        if ($tail.Length -gt 262144) { [void]$tail.Remove(0, $tail.Length - 262144) }
    }
    $code = $LASTEXITCODE
    if ($code -eq 0) { exit 0 }
    if (-not $enabled -or $attempt -eq 3) { exit $code }
    $errors = (($tail.ToString() -split "`n") | Where-Object { $_ -cmatch 'ERROR|error:' }) -join "`n"
    if ($errors -cnotmatch 'failed to (resolve source metadata|authorize|fetch (anonymous |oauth )?token|do request)|pull access denied|unexpected status from (HEAD|GET)') { exit $code }
    $changed = $false
    foreach ($key in @('PYTHON_BASE', 'NODE_BASE', 'GO_BASE')) {
        if ($mapped.ContainsKey($key)) { continue }
        $match = [regex]::Match($defaults, '(?m)^ARG ' + $key + '=([^\r\n ]+)')
        if (-not $match.Success) { continue }
        $ref = $match.Groups[1].Value
        $canonical = $ref -creplace '^(docker\.io/library/|docker\.io/|library/)', ''
        if ($canonical -cnotmatch '^(python|node|golang)(:[A-Za-z0-9_.-]+)?(@sha256:[a-f0-9]{64})?$') { continue }
        if (-not $errors.Contains($ref) -and -not $errors.Contains($canonical)) { continue }
        $command += @('--build-arg', ($key + '=docker.m.daocloud.io/library/' + $canonical))
        $mapped[$key] = $true
        $changed = $true
    }
    if (-not $changed) { exit $code }
    Write-Host '[Aide] Base image pull failed; matching the same tag/digest in the mainland DaoCloud mirror (once per base)...'
}
exit 1
