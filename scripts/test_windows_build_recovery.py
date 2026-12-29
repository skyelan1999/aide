"""Run the Windows PowerShell bootstrap with a simulated engine and no network."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

SCRIPT = Path(__file__).with_name('windows-build-source.ps1').resolve()
BUILDER = 'aide-bootstrap-123456abcdef'
KIT = 'moby/buildkit:buildx-stable-1'
DIGEST = 'sha256:806a47f64ca083ba5729962932a9a5221cce2caf09948e20e671161835091f0c'

ENGINE = r'''#!/usr/bin/env python3
import json, os, sys
from pathlib import Path
args = sys.argv[1:]
name = os.environ['AIDE_BOOT_BUILDER']
mode = os.environ['MODE']
with open('calls','a') as f:
    f.write(json.dumps(args)+'\n')
if args[:2] == ['buildx','build']:
    attempt = len([c for c in Path('calls').read_text().splitlines() if json.loads(c)[1]=='build'])
    if mode in ['boot','remote','custom','broken','running','limits'] and attempt == 1:
        print('#1 pulling image moby/buildkit:buildx-stable-1',file=sys.stderr)
        print('#1 ERROR: failed to do request: TLS handshake timeout',file=sys.stderr)
        sys.exit(43)
    if mode == 'boot' and attempt == 2 or mode in ['pull','disabled','checksum','limit','compile','headers','private'] and attempt == 1:
        host = 'private.example' if mode == 'private' else 'docker.io'
        print('#3 [internal] load metadata for '+host+'/library/golang:1.26-bookworm',file=sys.stderr)
        print('#4 [internal] load metadata for docker.io/library/node:24-bookworm-slim',file=sys.stderr)
        print('#4 CANCELED',file=sys.stderr)
        print('#3 ERROR: '+{'limit':'429 Too Many Requests','checksum':'checksum mismatch',
               'headers':'Client.Timeout exceeded while awaiting headers','compile':'go build: undefined variable'}.get(mode,'unexpected EOF'),file=sys.stderr)
        sys.exit(44)
    if mode=='china' and attempt==1:
        print('ERROR: docker.m.daocloud.io/library/golang:1.26-bookworm: i/o timeout',file=sys.stderr)
        sys.exit(45)
elif args[:2]==['context','show']:
    print('desktop-linux')
elif args[:2]==['context','inspect']:
    print('tcp://foreign' if mode=='remote' else 'npipe:////./pipe/docker_engine')
elif args[:2]==['buildx','ls']:
    options = {'cpu-period':'100000','cpu-quota':'200000','restart-policy':'no','memory':'4g','memory-swap':'4g'}
    if mode=='custom': options['image']='custom/image'
    if mode=='limits': options['memory']='6g'
    print(json.dumps(dict(Name=name,Driver='docker-container', Dynamic=False,
        Nodes=[dict(Name=name+'0',Endpoint='desktop-linux',Status='running' if mode=='running' else 'inactive',
                    DriverOpts=options)])))
elif args[:2]==['buildx','inspect']:
    sys.exit(32 if mode=='broken' else 0)
elif args[:2]!=['buildx','create']:
    sys.exit(87)
'''

@unittest.skipUnless(os.name == 'posix' and shutil.which('pwsh'), 'Requires pwsh and a POSIX fixture executable')
class BootstrapRecoveryTests(unittest.TestCase):
    def exercise(self, mode, code):
        with tempfile.TemporaryDirectory() as name:
            root = Path(name)
            engine = root / 'docker.exe'
            engine.write_text(ENGINE)
            engine.chmod(0o700)
            (root/'receipt').write_text(BUILDER+'\n')
            (root/'Dockerfile').write_text('ARG GO_BASE=golang:1.26-bookworm\nARG NODE_BASE=node:24-bookworm-slim\n')
            if mode == 'disabled':
                (root/'.env').write_text('AIDE_CN_SOURCE_FALLBACK=0\n')
            env = dict(os.environ, MODE=mode, AIDE_BOOT_BUILDER=BUILDER, AIDE_BOOT_ARCH='amd64',
                       AIDE_BOOT_IMAGE='aide:test', AIDE_BOOT_RECEIPT=str(root/'receipt'),
                       AIDE_BUILD_SOURCE='china' if mode=='china' else 'auto',
                       PATH=name+os.pathsep+os.environ['PATH'], POWERSHELL_TELEMETRY_OPTOUT='1')
            env.pop('AIDE_CN_SOURCE_FALLBACK',None)
            env.pop('DOCKER_HOST',None)
            run = subprocess.run(['pwsh','-NoProfile','-File',str(SCRIPT)],cwd=root,env=env,
                                 text=True,capture_output=True,timeout=25)
            self.assertEqual(run.returncode,code,run.stderr+run.stdout)
            calls = [json.loads(line) for line in (root/'calls').read_text().splitlines()]
            self.assertFalse(any('rm' in args or 'prune' in args or 'tag' in args for args in calls))
            return [c for c in calls if c[1]=='build'],[c for c in calls if c[1]=='create']

    def test_verified_bootstrap_and_recovery(self):
        builds, changes = self.exercise('boot',0)
        self.assertEqual(len(builds),3)
        self.assertEqual(len(changes),2)
        self.assertIn('image=docker.m.daocloud.io/'+KIT+'@'+DIGEST,changes[0])
        self.assertIn('image='+KIT,changes[1])
        self.assertIn('GO_BASE=docker.m.daocloud.io/library/golang:1.26-bookworm',builds[-1])
        self.assertNotIn('NODE_BASE=',' '.join(builds[-1]))
        _, changes = self.exercise('broken',43)
        self.assertIn('image='+KIT,changes[-1])

    def test_unowned_or_custom_and_running_not_changed(self):
        for case in ('remote','custom','running','limits'):
            with self.subTest(case=case):
                builds, changes = self.exercise(case,43)
                self.assertEqual((len(builds),changes),(1,[]))

    def test_transport_only(self):
        for case in ('disabled','checksum','compile','pull','limit','china','headers','private'):
            with self.subTest(case=case):
                retry = case in ('pull','limit','china','headers')
                builds, changes = self.exercise(case,0 if retry else 44)
                self.assertEqual((len(builds),changes),(2 if retry else 1,[]))
                if case=='china':
                    self.assertIn('AIDE_APT_SOURCE=china',builds[0])
                    self.assertIn('GO_BASE=golang:1.26-bookworm',builds[1])

if __name__ == '__main__':
    unittest.main()
