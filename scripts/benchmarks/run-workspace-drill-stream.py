#!/usr/bin/env python3
"""Run a workbench browser against a disposable Aide and loopback-only mock."""
import argparse
import base64, hashlib, http.client, importlib.util, json, os, pathlib, socket, ssl, subprocess, tempfile, threading, time
from http.server import ThreadingHTTPServer
repo=pathlib.Path(__file__).resolve().parents[2]
parser=argparse.ArgumentParser(description=__doc__)
parser.add_argument('aide_binary',type=pathlib.Path,help='trusted candidate binary')
binary=parser.parse_args().aide_binary.resolve(strict=True)
def module(name, file):
    spec=importlib.util.spec_from_file_location(name,repo/file);obj=importlib.util.module_from_spec(spec);spec.loader.exec_module(obj);return obj
with tempfile.TemporaryDirectory(prefix='aide-workspace-sse-') as tmp:
    root=pathlib.Path(tmp).resolve()/'fixture'
    module('prepare','scripts/benchmarks/prepare-workspace-drill.py').prepare(root,24,64,16384)
    (root/'home').mkdir()
    os.environ['QA_DELAY']='0.3'
    os.environ['QA_START_DELAY']='0.3'
    provider=ThreadingHTTPServer(('127.0.0.1',0),module('mock_provider','scripts/fixtures/mocks/mock_provider.py').Handler)
    threading.Thread(target=provider.serve_forever,daemon=True).start()
    with socket.socket() as s: s.bind(('127.0.0.1',0)); port=s.getsockname()[1]
    env={k:os.environ[k] for k in ('PATH','TMPDIR','LANG') if k in os.environ}
    env.update(HOME=str(root/'home'),AIDE_ADDR=f'127.0.0.1:{port}',AIDE_LAZY_SESSIONS='1',AIDE_WORKSPACE=str(root/'workspace'),AIDE_CONTEXT=str(root/'reference'),AIDE_DATA=str(root/'data'),AIDE_HOST_LOCAL=str(root))
    log=root/'startup.log'
    with log.open('wb') as out:
        proc=subprocess.Popen([str(binary)],cwd=root,env=env,stdout=out,stderr=out)
        cert=root/'data/certs/cert.pem';auth=root/'data/auth/access-token'; sslctx=ssl._create_unverified_context()
        def fetch(path,token=None,body=None):
            h=http.client.HTTPSConnection('127.0.0.1',port,context=sslctx,timeout=8)
            try:
                h.connect()
                if h.sock.getpeercert(binary_form=True)!=ssl.PEM_cert_to_DER_cert(cert.read_text()):raise RuntimeError('wrong isolated cert')
                h.request('GET' if body is None else 'PUT',path,body=None if body is None else json.dumps(body),headers={'Authorization':'Bearer '+(token or ''),'Content-Type':'application/json'})
                r=h.getresponse()
                data=r.read()
                if r.status!=200:raise RuntimeError(f'{path}: {r.status} {data[:160]!r}')
            finally:h.close()
        try:
            deadline=time.monotonic()+22
            while time.monotonic()<deadline:
                if proc.poll() is not None:raise RuntimeError('candidate did not start: '+log.read_text()[-1000:])
                if cert.is_file() and auth.is_file():
                    try:fetch('/healthz');break
                    except OSError:pass
                time.sleep(.025)
            else: raise RuntimeError('candidate not healthy')
            token=auth.read_text().strip()
            fetch('/api/settings',token,{'baseURL':f'http://127.0.0.1:{provider.server_port}/v1','apiKey':'fixture-only','model':'qa-fixture'})
            pem=subprocess.check_output(['openssl','x509','-in',str(cert),'-pubkey','-noout'])
            der=subprocess.check_output(['openssl','pkey','-pubin','-outform','DER'],input=pem)
            e=dict(os.environ,AIDE_TEST_URL=f'https://127.0.0.1:{port}',AIDE_TEST_TOKEN=token,AIDE_TEST_SPKI=base64.b64encode(hashlib.sha256(der).digest()).decode())
            subprocess.run(['node',str(repo/'scripts/benchmarks/workspace-drill-stream.cjs')],env=e,check=True,timeout=70)
        finally:
            if proc.poll() is None:proc.terminate()
            try:proc.wait(timeout=12)
            except subprocess.TimeoutExpired:proc.kill();proc.wait()
            provider.shutdown();provider.server_close()
