// Test-only fixtures: production host and packaged Terminal UI, synthetic
// daemon replies and RFB frames. This does not exercise SSH or a Linux backend.
package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

func registerTerminalFixture(mux *http.ServeMux, stockHost, terminalZip, base string) {
	host, err := os.ReadFile(stockHost)
	if err != nil {
		panic(err)
	}
	packed, err := os.ReadFile(terminalZip)
	if err != nil {
		panic(err)
	}
	if fmt.Sprintf("%x", sha256.Sum256(packed)) != "5cc214d274d7ccbdc97129bd0b5526fcf8e8ad33bf09c121e8ab0f9dc2ac4ccc" {
		panic("unexpected Terminal package hash")
	}
	archive, err := zip.OpenReader(terminalZip)
	if err != nil {
		panic(err)
	}
	defer archive.Close()
	pages := map[string][]byte{}
	for _, member := range archive.File {
		if member.Name != "workbench.html" && member.Name != "viewer.html" {
			continue
		}
		file, err := member.Open()
		if err != nil {
			panic(err)
		}
		data, err := io.ReadAll(io.LimitReader(file, 4<<20))
		_ = file.Close()
		if err != nil || len(data) == 4<<20 {
			panic("invalid Terminal page")
		}
		pages[member.Name] = data
	}
	if len(pages) != 2 {
		panic("missing Terminal pages")
	}
	serve := func(w http.ResponseWriter, mime string, data []byte) {
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(data)
	}
	mux.HandleFunc("/fixture-terminal-host.js", func(w http.ResponseWriter, r *http.Request) {
		serve(w, "text/javascript; charset=utf-8", host)
	})
	mux.HandleFunc("/fixture-terminal-test.js", func(w http.ResponseWriter, r *http.Request) {
		serve(w, "text/javascript; charset=utf-8", []byte(terminalTestPage))
	})
	observedWorkbench := append(pages["workbench.html"], terminalObserve...)
	mux.HandleFunc("/plugin-workbench/"+strings.Repeat("b", 64), func(w http.ResponseWriter, r *http.Request) {
		// Observations only: report button position and screenshot-independent split
		// evidence across the real allow-scripts (opaque-origin) iframe boundary.
		serve(w, "text/html; charset=utf-8", observedWorkbench)
	})
	detach := "/plugin-viewer/" + strings.Repeat("d", 64)
	split := "/plugin-viewer/" + strings.Repeat("c", 64)
	mux.HandleFunc(detach+"/window", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline' blob:; style-src 'unsafe-inline'; img-src data: blob:; worker-src blob:; connect-src wss://"+r.Host+detach+"/websockify; frame-ancestors 'none'; object-src 'none'; form-action 'none'; base-uri 'none'; sandbox allow-scripts")
		serve(w, "text/html; charset=utf-8", pages["viewer.html"])
	})
	for _, route := range []string{split, detach} {
		mux.HandleFunc(route+"/websockify", func(w http.ResponseWriter, r *http.Request) {
			up := websocket.Upgrader{Subprotocols: []string{"binary"}, CheckOrigin: func(r *http.Request) bool {
				v := r.Header.Get("Origin")
				return v == "null" || v == "https://"+r.Host
			}}
			c, err := up.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer c.Close()
			_ = c.SetReadDeadline(time.Now().Add(45 * time.Second))
			const width, height = 128, 96
			send := func(data []byte) bool { return c.WriteMessage(websocket.BinaryMessage, data) == nil }
			init := make([]byte, 24+len("Terminal #1044 fixture"))
			binary.BigEndian.PutUint16(init, width)
			binary.BigEndian.PutUint16(init[2:], height)
			copy(init[4:], []byte{32, 24, 0, 1, 0, 255, 0, 255, 0, 255, 0, 8, 16, 0, 0, 0})
			binary.BigEndian.PutUint32(init[20:], uint32(len(init)-24))
			copy(init[24:], "Terminal #1044 fixture")
			frame := make([]byte, 16+width*height*4)
			binary.BigEndian.PutUint16(frame[2:], 1)
			binary.BigEndian.PutUint16(frame[8:], width)
			binary.BigEndian.PutUint16(frame[10:], height)
			for i := 16; i < len(frame); i += 4 {
				copy(frame[i:i+4], []byte{180, 95, 35, 0})
			}
			if !send([]byte("RFB 003.008\n")) {
				return
			}
			steps := [][]byte{{1, 1}, {0, 0, 0, 0}, init}
			for _, response := range steps {
				if _, _, err = c.ReadMessage(); err != nil || !send(response) {
					return
				}
			}
			painted := false
			for {
				_, data, err := c.ReadMessage()
				if err != nil {
					return
				}
				// Wait until noVNC asks for pixels after setting its pixel format.
				if !painted && len(data) > 0 && data[0] == 3 {
					if !send(frame) {
						return
					}
					painted = true
					if route == detach {
						_ = os.WriteFile(filepath.Join(base, "terminal-rfb-sent"), []byte("ok"), 0600)
					}
				}
			}
		})
	}
}

const terminalObserve = `<script>
let trustedClicks=0;
document.getElementById('graphical').addEventListener('click',e=>{if(e.isTrusted&&navigator.userActivation.isActive)trustedClicks++;});
setInterval(()=>{
 const b=document.getElementById('graphical'), notice=document.getElementById('notice'), r=b.getBoundingClientRect();
 const canvas=document.querySelector('#graphical-pane canvas'); let painted=false;
 if(canvas?.width&&canvas?.height){const q=canvas.getContext('2d').getImageData(1,1,1,1).data;painted=q[0]===180&&q[1]===95&&q[2]===35&&q[3]===255;}
 parent.postMessage({fixtureTerminal:true,x:r.left+r.width/2,y:r.top+r.height/2,
 label:b.textContent,enabled:!b.disabled&&!b.hidden,painted,trustedClicks,notice:notice.hidden?'':notice.innerText}, '*');
},100)
</script>`

const terminalTestPage = `(() => {
 const stock=window.AidePluginWorkbench;
 const state=window.fixtureTerminal={stage:'idle',arm:false,pending:false,active:false,releaseWhenInactive:false,activationAtOpen:null};
 // Mock only the HTTP boundary. Round trips under test use the real opaque
 // iframe, production MessageChannel host, and issued native viewer route.
 const session={id:'1'.repeat(24),name:'Synthetic X11',kind:'ssh',host:'127.0.0.1',port:1022,username:'fixture',cwd:'.',status:'running',x11Enabled:true,x11ViewerPort:5701};
 const tools=['poll','input','resize'].map(s=>'terminal_session_'+s);
 // Passive sampling avoids a script-driving client accidentally synthesizing a gesture.
 setInterval(()=>{
  state.active=navigator.userActivation.isActive;
  if(state.pending&&state.releaseWhenInactive&&!state.active){
   state.releaseWhenInactive=false;
   window.releaseTerminalPoll();
  }
 },50);
 const split='/plugin-viewer/'+'c'.repeat(64), detached='/plugin-viewer/'+'d'.repeat(64);
 addEventListener('message',e=>{
  // The popup already has the earlier native sandbox fixture. Match only
  // the real host-created Terminal workbench, not the first iframe in the page.
  const frame=document.querySelector('.plugin-workbench-page > iframe');
  if(e.source!==frame?.contentWindow||e.data?.fixtureTerminal!==true)return;
  const bounds=frame.getBoundingClientRect();
  state.view={...e.data,x:bounds.x+e.data.x,y:bounds.y+e.data.y};
 });
 window.openTerminalFixture=async()=>{
  state.stage='opening';
  try{
   await stock.open({id:'terminal',enabled:true,daemon:true,workbench:{title:'Device Terminal fixture',tools,closeBehavior:'detach'}},
    {inPage:true,t:String,scope:()=> 'isolated',blocked:()=>false,enabled:()=>true,toast:e=>state.error=String(e),
     api:async (path,options)=>{
      if(path.endsWith('/open'))return {protocol:1,url:'/plugin-workbench/'+'b'.repeat(64),
       bridge:{protocol:1,instanceId:'e'.repeat(64),tools,viewer:true,viewerWindow:true,windows:[{id:'graphics',kind:'viewer'}]}};
      const request=JSON.parse(options.body||'{}'),{requestId,method,tool}=request;
      let result={};
      if(tool===tools[0]){
       if(state.arm){state.arm=false;state.pending=true;await new Promise(resolve=>window.releaseTerminalPoll=resolve);state.pending=false;}
       result={sessions:[session],capabilities:{}};
      }
      if(method==='viewer.open')result={protocol:1,url:split+'/websockify'};
      if(method==='window.open'){
       if(request.arguments?.view!=='graphics'||request.arguments?.viewerPort!==5701)throw Error('Unexpected fixture window target');
       state.activationAtOpen=navigator.userActivation.isActive;
       result={protocol:1,url:detached+'/window',fallbackUrl:detached+'/websockify'};
      }
      return {requestId,status:'result',result};
     }});
   state.stage='opening-completed';
   state.workbenchFrame=!!document.querySelector('.plugin-workbench-page > iframe');
  }catch(e){state.error=String(e);}
 };
})()`
