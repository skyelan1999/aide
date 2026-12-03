#!/usr/bin/env python3
"""Guard the Windows native bootstrap's persistent, checkout-owned BuildKit cache."""
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
bootstrap = (ROOT / 'scripts/windows-bootstrap.bat').read_text(encoding='utf-8')
dockerfile = (ROOT / 'Dockerfile').read_text(encoding='utf-8')

assert 'AIDE_BOOT_SCOPE=%%H' in bootstrap, 'Builder identity must be stable for this checkout'
assert 'AIDE_BOOT_RECEIPT=' in bootstrap and '[IO.File]::ReadAllLines($env:AIDE_BOOT_RECEIPT)' in bootstrap, 'Receipt paths must preserve Unicode'
assert '$v.Count -eq 1' in bootstrap and '$v[0] -ceq $env:AIDE_BOOT_BUILDER' in bootstrap, 'Existing builders require exactly one matching ownership line'
assert 'buildx inspect "%AIDE_BOOT_BUILDER%"' in bootstrap, 'Builder reuse must be checked before build'
assert 'buildx create --name "%AIDE_BOOT_BUILDER%"' in bootstrap, 'A missing owned builder must be initialized'
assert 'buildx rm "%AIDE_BOOT_BUILDER%"' not in bootstrap, 'Bootstrap must preserve builder cache across builds'
assert 'buildx stop "%AIDE_BOOT_BUILDER%"' in bootstrap, 'Idle bootstrap must stop its builder without deleting its cache'
assert '%RANDOM%' not in bootstrap.split('AIDE_BOOT_IMAGE=', 1)[0], 'Builder name must not be randomized per build'
assert 'RUN --mount=type=cache,target=/root/.cache/go-build' in dockerfile and 'go build -mod=vendor' in dockerfile, 'Go cache mount must remain enabled for compilation'
wrapper = (ROOT / 'scripts/windows-build-source.ps1').read_text(encoding='utf-8')
launcher = (ROOT / 'native/windows-launcher/main.cpp').read_text(encoding='utf-8')
lifecycle = (ROOT / 'native/windows-launcher/lifecycle_commands.hpp').read_text(encoding='utf-8')
assert 'call :bootstrap_cleanup recycle' in bootstrap and 'bootstrap_failed\ncall :bootstrap_cleanup\n' in bootstrap
assert "'buildx', 'prune', '--builder', $name, '--force', '--filter', 'type=regular'" in wrapper
assert "'--filter', 'until=24h', '--max-used-space', '5GB'" in wrapper
assert '$start.FileName = $cli.Path' in wrapper and '$start.UseShellExecute = $false' in wrapper
assert '$start.Arguments = $pruneArguments -join' in wrapper and '[System.Diagnostics.Process]::Start($start)' in wrapper
assert '$proc.WaitForExit(45000)' in wrapper and '$proc.ExitCode -ne 0' in wrapper
assert 'Stop-Process -Id $proc.Id' not in wrapper, 'Timeout cleanup must target the original process handle'
assert 'app.start(action==L"start-built");if(action==L"start-built")app.tryRecycleBuildCache();' in launcher
scoped = lifecycle.split(' void tryRecycleBuildCache(){',1)[1].split(' void dockerClean(){',1)[0]
assert 'buildx ls --format json' in wrapper and 'L"buildx",L"ls",L"--format",L"json"' in scoped
assert scoped.index('!healthy()') < scoped.index('L"prune"')
assert 'L"until=24h"' in scoped and 'L"type=regular"' in scoped and 'L"20GB"' in scoped
assert 'L"volume"' not in scoped and 'L"rm"' not in scoped and 'L"stop"' not in scoped
print('PASS Windows bootstrap keeps a stable, receipt-validated BuildKit cache between builds')
