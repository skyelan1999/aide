#!/usr/bin/env python3
"""Codex stdio transport for the exact local Aide Docker container."""
import os
import re
import shutil
import subprocess
import sys

# Args are fixed except the full selected container ID. The grant goes over
# stdin, never into argv, Docker Exec environment, or Codex config files.
RELAY = r"""
'use strict';
const fs=require('node:fs'), https=require('node:https'), readline=require('node:readline');
// Trust only the instance's self-signed leaf; Node still validates hostname, expiry and signature.
const ca=fs.readFileSync('/data/certs/cert.pem');
const lines=readline.createInterface({input:process.stdin,crlfDelay:Infinity,terminal:false});
async function start(){
 const input=lines[Symbol.asyncIterator]();
 const head=await input.next(), token=head.value;
 if(head.done || !/^[0-9a-f]{64}$/.test(token))process.exit(2);
 let version='2025-11-25', session='';
 for await(const line of input){
  if(Buffer.byteLength(line)>262144)process.exit(2);
  let rpc; try{rpc=JSON.parse(line);}catch{process.exit(2);}
  const defined=Object.prototype.hasOwnProperty.call(rpc,'id');
  if(rpc.method==='server/discover' && defined){
   process.stdout.write(JSON.stringify({jsonrpc:'2.0',id:rpc.id,error:{code:-32601,message:'Use MCP initialize'}})+'\n');continue;
  }
  try{
   if(rpc.method==='initialize')session='';
   const body=await new Promise((resolve,reject)=>{
    const req=https.request({hostname:'127.0.0.1',servername:'localhost',port:8080,path:'/mcp',
     method:'POST',ca,allowPartialTrustChain:true,timeout:rpc.method==='tools/call' && rpc.params?.name?.startsWith('pp_') ? 1800000 : 10000,
     headers:{Authorization:'Bearer '+token, 'Content-Type':'application/json',
     'Content-Length':Buffer.byteLength(line),Accept:'application/json, text/event-stream',
      'MCP-Protocol-Version':version,...(session?{'Mcp-Session-Id':session}:{})}},res=>{
      if(rpc.method==='initialize' && typeof res.headers['mcp-session-id']==='string')
       session=res.headers['mcp-session-id'];
      if(res.statusCode===202){res.resume();resolve('');return;}
      if(res.statusCode!==200){res.resume();reject(Error('Aide MCP request rejected'));return;}
      let bytes=0; const parts=[];res.on('data',chunk=>{
       bytes+=chunk.length;
       if(bytes>1048576){res.destroy(Error('Response too large'));return;}
       parts.push(chunk);
      });
      res.on('error',reject);
      res.on('end',()=>resolve(Buffer.concat(parts).toString('utf8')));
     });
    req.on('timeout',()=>req.destroy(Error('Timeout')));req.on('error',reject);req.end(line);
   });
   if(body && defined){
    const answer=JSON.parse(body);
    if(rpc.method==='initialize' && ['2025-11-25','2025-06-18','2025-03-26'].includes(answer.result?.protocolVersion))
     version=answer.result.protocolVersion;
    process.stdout.write(JSON.stringify(answer)+'\n');
   }
  }catch{
   if(defined)process.stdout.write(JSON.stringify({jsonrpc:'2.0',id:rpc.id,
    error:{code:-32000,message:'Local Aide MCP unavailable, expired or rejected; check the selected container and grant.'}})+'\n');
  }
 }
 if(session)await new Promise(resolve=>{
  const req=https.request({hostname:'127.0.0.1',servername:'localhost',port:8080,path:'/mcp',
   method:'DELETE',ca,allowPartialTrustChain:true,timeout:2000,
   headers:{Authorization:'Bearer '+token,'Mcp-Session-Id':session}},res=>{res.resume();res.on('end',resolve);});
  req.on('timeout',()=>req.destroy());req.on('error',resolve);req.end();
 });
}
start().catch(()=>process.exit(2));
"""

def main():
    if len(sys.argv) != 2 or not re.fullmatch(r"[0-9a-f]{64}", sys.argv[1]):
        raise SystemExit("Pass the full 64-character local Aide Docker container ID.")
    token = os.environ.get("AIDE_MCP_TOKEN", "")
    if not re.fullmatch(r"[0-9a-f]{64}", token):
        raise SystemExit("Set AIDE_MCP_TOKEN to an active scoped grant before launching Codex.")
    docker = shutil.which("docker")
    if not docker:
        raise SystemExit("Docker CLI not found.")
    env = os.environ.copy()
    env.pop("AIDE_MCP_TOKEN", None)
    # Bind to the local desktop engine rather than inheriting any remote
    # active context or DOCKER_HOST override. Never use shell or an exec TTY.
    if os.name == "nt":
        docker_host = "npipe:////./pipe/dockerDesktopLinuxEngine"
    elif sys.platform == "darwin":
        docker_host = "unix://" + os.path.join(os.path.expanduser("~"), ".docker", "run", "docker.sock")
    else:
        docker_host = "unix:///var/run/docker.sock"
    for key in ("DOCKER_CONTEXT", "DOCKER_HOST", "DOCKER_TLS", "DOCKER_TLS_VERIFY", "DOCKER_CERT_PATH"):
        env.pop(key, None)
    proc = subprocess.Popen([docker, "--host", docker_host, "exec", "-i", sys.argv[1], "node", "-e", RELAY],
                            stdin=subprocess.PIPE, env=env)
    try:
        assert proc.stdin is not None
        proc.stdin.write((token + "\n").encode("ascii"))
        proc.stdin.flush()
        for line in iter(lambda: sys.stdin.buffer.readline(262146), b""):
            if len(line) > 262145:
                raise SystemExit("MCP message too large.")
            proc.stdin.write(line)
            proc.stdin.flush()
    except BrokenPipeError:
        pass
    finally:
        if proc.stdin is not None:
            try:
                proc.stdin.close()
            except BrokenPipeError:
                pass
        try:
            code = proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.terminate()
            code = proc.wait(timeout=5)
    return code

if __name__ == "__main__":
    sys.exit(main())
