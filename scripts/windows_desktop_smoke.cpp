// Separate synthetic Windows UI tester. Never included in aide-launcher.exe.
#define wmain production_launcher_main
#include "../native/windows-launcher/main.cpp"
#undef wmain
using aide_desktop::Desktop;
static Desktop* testApp=nullptr;
static fs::path reportPath,viewerReceipt;
static DWORD began=0,phaseStarted=0;
static int phase=0;
static bool waiting=false,finished=false;
static json results=json::object();
// Optional integration host for a disposable Aide server. The test controller
// places synthetic capture messages in its private directory; the real WebView2
// message handler and Aide draft code receive them.
static Desktop* draftApp=nullptr;
static fs::path draftControl;
static unsigned draftMessage=1;
static VOID CALLBACK draftTick(HWND,UINT,UINT_PTR,DWORD){
 if(!draftApp||!draftApp->window)return;
 try{
  if(fs::exists(draftControl/L"stop")){PostMessageW(draftApp->window,WM_CLOSE,0,1);return;}
  auto tab=draftApp->active();if(draftMessage>3||!tab||!tab->web)return;
  auto n=std::to_wstring(draftMessage);auto file=draftControl/(L"message-"+n+L".json");
  if(!fs::exists(file))return;
  auto message=read(file,24*1024*1024);auto parsed=parseJson(message);
  if(!parsed.is_object()||!parsed.contains("aideAppCapture"))return;
  if(SUCCEEDED(tab->web->PostWebMessageAsJson(wide(message).c_str()))){
   write(draftControl/(L"posted-"+n),"posted");++draftMessage;
  }
 }catch(...){}
}
static int draftHost(int argc,wchar_t** argv){
 wchar_t enabled[8]{};
 if(argc!=7||!GetEnvironmentVariableW(L"AIDE_CAPTURE_DRAFT_TEST",enabled,8)||std::wstring(enabled)!=L"1")return 2;
 std::wstring origin=argv[2];
 if(!std::regex_match(origin,std::wregex(L"https://localhost:[0-9]{1,5}")))return 2;
 fs::path profile=argv[4];privateDirectory(profile);draftControl=argv[6];privateDirectory(draftControl);
 Desktop app(origin,origin+L"/",profile,L"capture_draft_"+std::to_wstring(GetCurrentProcessId()),read(argv[3],65536),{});
 draftApp=&app;SetTimer(nullptr,0,50,draftTick);return app.run(argv[5]);
}
static void finish(bool ok,const std::string& error={}){
 if(finished)return;finished=true;results["ok"]=ok;results["error"]=error;results["hardwareHello"]= "NOT_RUN: availability probe only, no enrollment or signing";write(reportPath,results.dump(2));if(testApp&&testApp->window)PostMessageW(testApp->window,WM_CLOSE,0,1);
}
static void capture(const wchar_t* name=L"native-desktop.bmp",HWND hwnd=nullptr){
 if(!hwnd)hwnd=testApp->window;RedrawWindow(hwnd,nullptr,nullptr,RDW_INVALIDATE|RDW_FRAME|RDW_UPDATENOW|RDW_ALLCHILDREN);RECT bounds{};GetWindowRect(hwnd,&bounds);int width=bounds.right-bounds.left,height=bounds.bottom-bounds.top;
 HDC source=GetDC(nullptr),target=CreateCompatibleDC(source);BITMAPINFO info{};info.bmiHeader.biSize=sizeof(BITMAPINFOHEADER);info.bmiHeader.biWidth=width;info.bmiHeader.biHeight=-height;info.bmiHeader.biPlanes=1;info.bmiHeader.biBitCount=32;info.bmiHeader.biCompression=BI_RGB;void* pixels=nullptr;
 auto bitmap=CreateDIBSection(source,&info,DIB_RGB_COLORS,&pixels,nullptr,0);auto previous=SelectObject(target,bitmap);BitBlt(target,0,0,width,height,source,bounds.left,bounds.top,SRCCOPY|CAPTUREBLT);
 BITMAPFILEHEADER header{};header.bfType=0x4d42;header.bfOffBits=sizeof(header)+sizeof(info.bmiHeader);header.bfSize=header.bfOffBits+width*height*4;
 std::ofstream out(reportPath.parent_path()/name,std::ios::binary);out.write(reinterpret_cast<char*>(&header),sizeof(header));out.write(reinterpret_cast<char*>(&info.bmiHeader),sizeof(info.bmiHeader));out.write(static_cast<char*>(pixels),width*height*4);out.close();SelectObject(target,previous);DeleteObject(bitmap);DeleteDC(target);ReleaseDC(nullptr,source);
}
static void captionChecks(){
 auto& app=*testApp;
 const int height=app.chrome.captionHeight();
 if(app.chrome.highContrast){
  if(height)throw std::runtime_error("High contrast should use the system caption");
  return;
 }
 if(height!=app.chrome.px(32))throw std::runtime_error("Unexpected caption height");
 auto hit=[&](POINT point){
  ClientToScreen(app.window,&point);
  return SendMessageW(app.window,WM_NCHITTEST,0,MAKELPARAM(short(point.x),short(point.y)));
 };
 if(hit({app.chrome.px(100),height/2})!=HTCAPTION)throw std::runtime_error("No draggable title");
 if(!IsZoomed(app.window)&&hit({app.chrome.px(100),1})!=HTTOP)throw std::runtime_error("Top resize unavailable");
 for(int i=0;i<3;i++){
  HWND button=GetDlgItem(app.window,aide_desktop::Chrome::closeID+i);
  if(!button||!IsWindowVisible(button)||!GetWindowTextLengthW(button))throw std::runtime_error("Missing named caption control");
  RECT bounds{};GetWindowRect(button,&bounds);
  POINT center{(bounds.left+bounds.right)/2,(bounds.top+bounds.bottom)/2};
  ScreenToClient(app.window,&center);
  if(center.x!=app.chrome.px(16+i*23)||center.y!=app.chrome.px(16)||hit(center)!=HTCLIENT)
   throw std::runtime_error("Incorrect caption control geometry or drag hit");
 }
 results["captionControlsAndDrag"]=true;
}
static void fullscreenChecks(){
 auto& app=*testApp;
 if(app.chrome.highContrast)return;
 const bool maximized=IsZoomed(app.window);
 HWND green=GetDlgItem(app.window,aide_desktop::Chrome::fullscreenID);
 SendMessageW(green,BM_CLICK,0,0);
 RECT client{},viewport{};
 GetClientRect(app.window,&client);app.active()->controller->get_Bounds(&viewport);
 if(!app.chrome.fullscreen||IsWindowVisible(green)||!EqualRect(&client,&viewport))
  throw std::runtime_error("Full screen did not free the caption area");
 SendMessageW(app.window,WM_KEYDOWN,VK_F11,1L<<30);
 if(!app.chrome.fullscreen)throw std::runtime_error("Repeated F11 exited fullscreen");
 SendMessageW(app.window,WM_KEYDOWN,VK_ESCAPE,0);
 if(app.chrome.fullscreen||!IsWindowVisible(green)||bool(IsZoomed(app.window))!=maximized)
  throw std::runtime_error("Escape did not restore the original frame");
 results["greenFullscreenEscape"]=true;
}
static void compactChromeChecks(){
 auto& app=*testApp;RECT bar{},viewport{};GetClientRect(app.bar,&bar);app.active()->controller->get_Bounds(&viewport);
 captionChecks();
 const auto& chrome=app.chrome;
 LOGFONTW tabFont{};
 if(!GetObjectW(chrome.font,sizeof(tabFont),&tabFont)||tabFont.lfWeight!=FW_NORMAL||tabFont.lfHeight!=-chrome.px(12))
  throw std::runtime_error("Native tab labels must use 12 DIP regular type");
 if(!chrome.highContrast){
  if(chrome.rail()!=(chrome.dark?RGB(37,37,40):RGB(233,233,235))||
     chrome.tabFace(true)!=(chrome.dark?RGB(72,72,76):RGB(250,250,250))||
     chrome.tabFace(false)!=chrome.rail()||chrome.separator()!=(chrome.dark?RGB(66,66,69):RGB(216,216,220)))
   throw std::runtime_error("Tab rail and selection must use the desktop light/dark palette");
  for(bool current:{false,true})if(chrome.contrast(chrome.tabInk(current),chrome.tabFace(current))<4.5)
   throw std::runtime_error("Tab title contrast below 4.5");
 }
 const int title=app.chrome.captionHeight();
 if(TabCtrl_GetItemCount(app.bar)==1){
  RECT client{};GetClientRect(app.window,&client);client.top=title;
  if(!EqualRect(&viewport,&client)||IsWindowVisible(app.bar)||IsWindowVisible(GetDlgItem(app.window,101)))throw std::runtime_error("Single tab lost web content space");
  POINT top{app.chrome.px(12),title+app.chrome.px(16)};ClientToScreen(app.window,&top);
  if(SendMessageW(app.window,WM_NCHITTEST,0,MAKELPARAM(short(top.x),short(top.y)))!=HTCLIENT)throw std::runtime_error("Hidden tabs intercepted web content");
  if(GetMenuState(GetSystemMenu(app.window,FALSE),0x1000,MF_BYCOMMAND)==UINT(-1))throw std::runtime_error("System menu cannot open a new tab");
  double zoom=0;
  for(auto step:{1,-1,0}){
   SendMessageW(app.window,WM_COMMAND,step==1?107:step==-1?108:109,0);
   if(FAILED(app.active()->controller->get_ZoomFactor(&zoom))||std::abs(zoom-(step==1?1.1:1.0))>0.001)throw std::runtime_error("Keyboard page zoom incorrect");
  }
  results["singleTabFullClient"]=true;results["pageZoom"]=true;return;
 }
 if(!IsWindowVisible(app.bar)||!IsWindowVisible(GetDlgItem(app.window,101)))throw std::runtime_error("Multi-tab controls hidden");
 if(bar.bottom!=app.chrome.height()||viewport.top!=title+bar.bottom||app.chrome.height()!=MulDiv(36,int(app.chrome.dpi),96))throw std::runtime_error("Tab strip is not compact or overlaps web content");
 RECT selected{};TabCtrl_GetItemRect(app.bar,TabCtrl_GetCurSel(app.bar),&selected);RECT visible{};IntersectRect(&visible,&selected,&bar);if(visible.right-visible.left<(selected.right-selected.left)*.9)throw std::runtime_error("Selected tab clipped: dpi="+std::to_string(app.chrome.dpi)+" left="+std::to_string(selected.left)+" right="+std::to_string(selected.right)+" bar="+std::to_string(bar.right));
 const int selectedIndex=TabCtrl_GetCurSel(app.bar);
 POINT closePoint{selected.left+chrome.px(16),chrome.height()/2};
 if(!chrome.closeHit(app.bar,selectedIndex,closePoint)||chrome.closeHit(app.bar,selectedIndex,{selected.right-chrome.px(13),closePoint.y}))
  throw std::runtime_error("Close must hit only the left side of the tab");
 RECT tabScreen{};GetWindowRect(app.bar,&tabScreen);
 POINT tabOrigin{tabScreen.left,tabScreen.top};ScreenToClient(app.window,&tabOrigin);
 if(tabOrigin.x!=app.chrome.px(4)||tabOrigin.y!=title)throw std::runtime_error("Tab inset incorrect");
 auto hitAt=[](HWND window,POINT screen){return SendMessageW(window,WM_NCHITTEST,0,MAKELPARAM(short(screen.x),short(screen.y)));};
 POINT brand{app.chrome.px(2),title+app.chrome.px(16)};ClientToScreen(app.window,&brand);
 if(hitAt(app.window,brand)!=HTCAPTION)throw std::runtime_error("Left inset does not retain native title drag");
 RECT outer{};GetWindowRect(app.window,&outer);
 POINT clientTop{};ClientToScreen(app.window,&clientTop);
 POINT caption{outer.left+(outer.right-outer.left)/2,clientTop.y+(title?title/2:-app.chrome.px(8))};
 if(caption.y<=outer.top||hitAt(app.window,caption)!=HTCAPTION)throw std::runtime_error("Caption drag missing");
 RECT plus{};GetWindowRect(GetDlgItem(app.window,101),&plus);
 if(plus.left-tabScreen.right!=chrome.px(4))throw std::runtime_error("Expected a 4 DIP gap between tabs and new tab");
 POINT blank{(tabScreen.right+plus.left)/2,(plus.top+plus.bottom)/2};
 if(hitAt(app.window,blank)!=HTCAPTION)throw std::runtime_error("Blank tab-rail gutter unavailable for window drag");
 int formerHover=app.chrome.hovered;
 SendMessageW(app.bar,WM_MOUSEMOVE,0,MAKELPARAM(short(closePoint.x),short(closePoint.y)));
 if(app.chrome.hovered!=selectedIndex||app.chrome.hoveredClose!=selectedIndex)throw std::runtime_error("Selected tab does not respond to hover");
 SendMessageW(app.bar,WM_MOUSELEAVE,0,0);
 if(app.chrome.hovered!=-1||app.chrome.hoveredClose!=-1)throw std::runtime_error("Tab hover is not cleared on mouse leave");
 if(formerHover>=0)InvalidateRect(app.bar,nullptr,FALSE);
 POINT selectedPoint=closePoint;ClientToScreen(app.bar,&selectedPoint);
 if(hitAt(app.bar,selectedPoint)!=HTCLIENT||hitAt(app.window,selectedPoint)!=HTCLIENT)throw std::runtime_error("Tab close was treated as caption drag");
 if(hitAt(app.window,{(plus.left+plus.right)/2,(plus.top+plus.bottom)/2})!=HTCLIENT)throw std::runtime_error("New tab button was treated as caption drag");
 if(!(GetWindowLongPtrW(app.window,GWL_STYLE)&WS_CAPTION)||!GetSystemMenu(app.window,FALSE))throw std::runtime_error("System caption or window menu removed");
 results["tabInsetAndNativeCaption"]=true;
 results["selectedTabRemainsVisible"]=true;results["perTabHoverCloseControl"]=true;
 if(auto scroll=aide_desktop::Chrome::scroller(app.bar)){RECT arrows{},button{},overlap{};GetWindowRect(scroll,&arrows);GetWindowRect(GetDlgItem(app.window,101),&button);if(IntersectRect(&overlap,&arrows,&button))throw std::runtime_error("New tab button overlaps native overflow arrows");}results["overflowButtonsUnobstructed"]=true;
 if(!SendMessageW(app.window,WM_GETICON,ICON_SMALL,0)||!SendMessageW(app.window,WM_GETICON,ICON_BIG,0))throw std::runtime_error("Window/taskbar icon missing");
 for(auto kind:{ICON_SMALL,ICON_BIG}){auto icon=reinterpret_cast<HICON>(SendMessageW(app.window,WM_GETICON,kind,0));ICONINFO info{};if(!GetIconInfo(icon,&info))throw std::runtime_error("Cannot read window icon bitmap");BITMAP bitmap{};GetObjectW(info.hbmColor,sizeof(bitmap),&bitmap);if(info.hbmColor)DeleteObject(info.hbmColor);if(info.hbmMask)DeleteObject(info.hbmMask);if(bitmap.bmWidth!=app.chrome.px(kind==ICON_SMALL?16:32))throw std::runtime_error("Window icon did not update for DPI");}
 HICON large=nullptr,small=nullptr;auto count=ExtractIconExW(module().c_str(),0,&large,&small,1);if(!count||count==UINT_MAX||!large||!small)throw std::runtime_error("Executable shell icon missing (count "+std::to_string(count)+", Windows error "+std::to_string(GetLastError())+")");results["shellIconExtractionCount"]=count;DestroyIcon(large);DestroyIcon(small);
 if(!AreDpiAwarenessContextsEqual(GetWindowDpiAwarenessContext(app.window),DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2))throw std::runtime_error("Per-monitor-v2 resource manifest missing");
 results["nativeTabPaletteAndRegularType"]=true;results["blankRailDragGutter"]=true;
 results["compact36DipStrip"]=true;results["windowAndShellIcons"]=true;results["perMonitorV2Manifest"]=true;results["inactiveTitleContrast"]=true;
}
static void quietTabsChecks(){
 auto& app=*testApp;
 auto& chrome=app.chrome;
 const int count=TabCtrl_GetItemCount(app.bar);
 if(count==1)return;
 RECT rail{},first{},last{},plus{};
 GetClientRect(app.bar,&rail);
 if(!TabCtrl_GetItemRect(app.bar,0,&first)||!TabCtrl_GetItemRect(app.bar,count-1,&last))throw std::runtime_error("Tab geometry unavailable");
 int width=int(first.right-first.left);
 if(rail.right-last.right>chrome.px(16)||last.right>rail.right+chrome.px(3)||aide_desktop::Chrome::scroller(app.bar))
  throw std::runtime_error("Tabs did not share the available rail: count="+std::to_string(count)+" right="+std::to_string(rail.right)+" last="+std::to_string(last.right)+" scroll="+std::to_string(bool(aide_desktop::Chrome::scroller(app.bar))));
 for(int i=1;i<count;i++){
  RECT r{};TabCtrl_GetItemRect(app.bar,i,&r);
  if(std::abs(int(r.right-r.left)-width)>1)throw std::runtime_error("Native tabs differ in width");
 }
 HWND newTab=GetDlgItem(app.window,101);
 GetWindowRect(newTab,&plus);
 RECT client{};GetClientRect(app.window,&client);
 POINT edge{plus.right,plus.top};ScreenToClient(app.window,&edge);
 if(std::abs(int(client.right-edge.x)-chrome.px(4))>1)throw std::runtime_error("New tab does not stay at right edge");
 bool hc=chrome.highContrast;
 HWND oldFocus=GetFocus();
 SetFocus(newTab);
 SendMessageW(app.bar,WM_MOUSELEAVE,0,0);
 if(!hc){
  if(chrome.closeVisible(app.bar,0))throw std::runtime_error("Close visible on idle normal-theme tab");
  auto right=MAKELPARAM(first.right-chrome.px(13),chrome.height()/2);
  auto left=MAKELPARAM(first.left+chrome.px(16),chrome.height()/2);
  SendMessageW(app.bar,WM_MOUSEMOVE,0,right);
  if(!chrome.closeVisible(app.bar,0)||chrome.hoveredClose!=-1)throw std::runtime_error("Right hover should reveal but not target close");
  SendMessageW(app.bar,WM_MOUSEMOVE,0,left);
  if(chrome.hoveredClose!=0)throw std::runtime_error("Left hover did not target close");
  SendMessageW(app.bar,WM_LBUTTONDOWN,MK_LBUTTON,left);
  if(chrome.closePressed!=0)throw std::runtime_error("Left close did not capture press");
  SendMessageW(app.bar,WM_MOUSEMOVE,MK_LBUTTON,right);
  SendMessageW(app.bar,WM_LBUTTONUP,0,right);
  if(chrome.closePressed!=-1||TabCtrl_GetItemCount(app.bar)!=count)throw std::runtime_error("Dragging off close did not cancel");
  SendMessageW(app.bar,WM_MOUSELEAVE,0,0);
  SetFocus(app.bar);
  int focused=TabCtrl_GetCurFocus(app.bar);
  if(focused<0||!chrome.closeVisible(app.bar,focused))throw std::runtime_error("Keyboard focus did not reveal close");
  if(chrome.controlFill(chrome.rail(),false)==chrome.controlFill(chrome.rail(),true))
   throw std::runtime_error("Hover and press should differ in normal themes");
 }
 chrome.highContrast=true;
 if(chrome.tabFace(true)!=GetSysColor(COLOR_HIGHLIGHT)||chrome.tabInk(true)!=GetSysColor(COLOR_HIGHLIGHTTEXT)||
    chrome.tabFace(false)!=GetSysColor(COLOR_WINDOW)||chrome.tabInk(false)!=GetSysColor(COLOR_WINDOWTEXT)||
    !chrome.closeVisible(app.bar,0)||chrome.controlFill(chrome.rail(),false)!=GetSysColor(COLOR_HIGHLIGHT)||
    chrome.controlInk(GetSysColor(COLOR_HIGHLIGHT),true)!=GetSysColor(COLOR_HIGHLIGHTTEXT))
  throw std::runtime_error("High contrast controls must use system colors");
 chrome.highContrast=hc;
 SetFocus(oldFocus);
 results["quietMultipleTabsShareRail"]=true;
 results["quietThemeHoverFocusAndHighContrast"]=true;
}
static void layoutCaptures(bool dark){
 auto& app=*testApp;RECT original{};GetWindowRect(app.window,&original);auto dpi=app.chrome.dpi;
 SetWindowPos(app.window,nullptr,original.left,original.top,640,480,SWP_NOZORDER|SWP_NOACTIVATE);
 int before=TabCtrl_GetItemCount(app.bar);for(int i=before;i<10;i++){TCITEMW item{};item.mask=TCIF_TEXT;item.pszText=const_cast<wchar_t*>(L"项目终端 · Device Terminal");TabCtrl_InsertItem(app.bar,i,&item);}app.resize();TabCtrl_SetCurSel(app.bar,9);app.resize();
 RedrawWindow(app.window,nullptr,nullptr,RDW_INVALIDATE|RDW_UPDATENOW|RDW_ALLCHILDREN);capture(dark?L"compact-dark-narrow.bmp":L"compact-light-narrow.bmp");
 // Synthetic monitor message exercises the same DPI handler on the runner's
 // single display. It does not claim physical multi-monitor hardware coverage.
 RECT narrow{};GetWindowRect(app.window,&narrow);
 for(int scale:{120,144}){
  SendMessageW(app.window,WM_DPICHANGED,MAKEWPARAM(scale,scale),reinterpret_cast<LPARAM>(&narrow));compactChromeChecks();
 }
 RedrawWindow(app.window,nullptr,nullptr,RDW_INVALIDATE|RDW_UPDATENOW|RDW_ALLCHILDREN);capture(dark?L"compact-dark-150.bmp":L"compact-light-150.bmp");
 RECT scaled=narrow;scaled.right=scaled.left+MulDiv(narrow.right-narrow.left,192,144);scaled.bottom=scaled.top+MulDiv(narrow.bottom-narrow.top,192,144);
 SendMessageW(app.window,WM_DPICHANGED,MAKEWPARAM(192,192),reinterpret_cast<LPARAM>(&scaled));compactChromeChecks();
 RedrawWindow(app.window,nullptr,nullptr,RDW_INVALIDATE|RDW_UPDATENOW|RDW_ALLCHILDREN);capture(dark?L"compact-dark-200.bmp":L"compact-light-200.bmp");results["syntheticDpi200Capture"]=true;
 SendMessageW(app.window,WM_DPICHANGED,MAKEWPARAM(dpi,dpi),reinterpret_cast<LPARAM>(&original));for(int i=9;i>=before;i--)TabCtrl_DeleteItem(app.bar,i);TabCtrl_SetCurSel(app.bar,int(app.selected));app.resize();results["narrowOverflowAndSyntheticDpi"]=true;
}
static void pollScript(const std::wstring& script,std::function<void(const json&)> done){
 if(waiting||!testApp->active()||!testApp->active()->web)return;waiting=true;
 auto callback=aide_desktop::callback<ICoreWebView2ExecuteScriptCompletedHandler,HRESULT,LPCWSTR>([done](HRESULT code,LPCWSTR value){waiting=false;if(finished)return S_OK;try{if(SUCCEEDED(code)&&value){auto v=json::parse(utf8(value),nullptr,false);if(!v.is_discarded())done(v);}}catch(const std::exception& e){finish(false,e.what());}return S_OK;});
 if(FAILED(testApp->active()->web->ExecuteScript(script.c_str(),callback.get()))){waiting=false;finish(false,"Script evaluation failed");}
}
static void clickCloseTab(int index){RECT r{};if(!TabCtrl_GetItemRect(testApp->bar,index,&r))throw std::runtime_error("Cannot locate tab close target");int x=int(r.left)+testApp->chrome.px(16),y=testApp->chrome.height()/2;LPARAM point=MAKELPARAM(short(x),short(y));SendMessageW(testApp->bar,WM_MOUSEMOVE,0,point);SendMessageW(testApp->bar,WM_LBUTTONDOWN,MK_LBUTTON,point);SendMessageW(testApp->bar,WM_LBUTTONUP,0,point);}
static VOID CALLBACK tick(HWND,UINT,UINT_PTR,DWORD){
 try{
 if(finished||!testApp||!testApp->window)return;
 if(GetTickCount()-began>90000){finish(false,"Timed out in phase "+std::to_string(phase));return;}
 if(phase==0){pollScript(L"({ready:window.fixtureReady===true,native:window.fixtureNativeReady===true})",[](const json& v){if(!v.is_object()||!v.value("ready",false)||!v.value("native",false))return;
  MONITORINFO monitor{sizeof(monitor)};
  if(!GetMonitorInfoW(MonitorFromWindow(testApp->window,MONITOR_DEFAULTTONEAREST),&monitor))throw std::runtime_error("Monitor work area unavailable");
  RECT work=monitor.rcWork,bounds{},client{};
  GetWindowRect(testApp->window,&bounds);GetClientRect(testApp->window,&client);
  int width=int(bounds.right-bounds.left),height=int(bounds.bottom-bounds.top);
  auto initial=aide_desktop::initialFrame({int(work.right-work.left),int(work.bottom-work.top)},
       {width-int(client.right),height-int(client.bottom)+testApp->chrome.captionHeight()},testApp->chrome.dpi);
  if(bounds.left<work.left||bounds.top<work.top||bounds.right>work.right||bounds.bottom>work.bottom||
     width!=initial.width||height!=initial.height)throw std::runtime_error("Desktop default size differs from the logical work area policy");
  compactChromeChecks();fullscreenChecks();results["windowFitsWorkArea"]=true;results["localTLSPin"]=true;results["nativeHelloProbe"]=true;phase=1;phaseStarted=GetTickCount();testApp->active()->web->ExecuteScript(L"document.getElementById('open').click();",nullptr);});}
 else if(phase==1&&testApp->tabs.size()==2){pollScript(L"({ready:window.fixturePluginReady===true,blocked:window.fixtureNativeBlocked===true,viewer:typeof window.AideNativeWorkbenchWindow?.open==='function',speech:typeof window.AideNativeSpeech==='function'})",[](const json& v){
   if(!v.is_object()||!v.value("ready",false))return;
   if(!v.value("blocked",false))throw std::runtime_error("Plugin page exposed native authentication");
   if(!v.value("viewer",false)){
    if(GetTickCount()-phaseStarted>12000)throw std::runtime_error("Plugin workbench tab did not receive the native viewer bridge");
    return;
   }
   if(!v.value("speech",false)){
    if(GetTickCount()-phaseStarted>12000)throw std::runtime_error("Plugin workbench tab did not receive the native speech bridge");
    return;
   }
   compactChromeChecks();quietTabsChecks();results["appTabs"]=testApp->tabs.size()==2;results["sharedStorageSandboxPort"]=true;results["pluginNativeBridgeBlocked"]=true;phase=22;
   // A revoked status probe exercises the bridge without opening the microphone.
   testApp->active()->web->ExecuteScript(L"window.fixtureSpeechProbe=null;AideNativeSpeech({action:'status',session:'00000000-0000-0000-0000-000000000000'}).then(()=>window.fixtureSpeechProbe='unexpected',e=>window.fixtureSpeechProbe=e.name==='NotAllowedError'&&e.message==='Speech session revoked'?'revoked':'error');window.fixturePopupViewer=null;AideNativeWorkbenchWindow.open('/plugin-viewer/'+'a'.repeat(64)+'/window').then(v=>window.fixturePopupViewer=v||{});",nullptr);
 });}
 else if(phase==22){
   pollScript(L"({viewer:window.fixturePopupViewer,speech:window.fixtureSpeechProbe})",[](const json& v){
    if(!v.is_object()||!v.contains("viewer")||!v.contains("speech")||v["viewer"].is_null()||v["speech"].is_null())return;
    if(v["speech"]!="revoked")throw std::runtime_error("Native speech did not reject a revoked session");
    if(!v["viewer"].is_object()||!v["viewer"].contains("id"))throw std::runtime_error("Native viewer rejected the scoped route from a workbench tab");
    auto view=FindWindowW((testApp->className+L"_Graphics").c_str(),nullptr);
    if(!view||view==testApp->window||GetWindow(view,GW_OWNER)!=nullptr||(GetWindowLongPtrW(view,GWL_EXSTYLE)&(WS_EX_APPWINDOW|WS_EX_TOOLWINDOW))!=WS_EX_APPWINDOW||testApp->tabs.size()!=2)throw std::runtime_error("Workbench viewer did not open a separate window");
    results["pluginTabOpenedNativeViewer"]=true;results["pluginSpeechRevocation"]=true;phase=23;
    testApp->active()->web->ExecuteScript(L"AideNativeWorkbenchWindow.close(window.fixturePopupViewer.id)",nullptr);
   });
 }
 else if(phase==23&&!FindWindowW((testApp->className+L"_Graphics").c_str(),nullptr)){phase=2;capture();clickCloseTab(int(testApp->selected));}
 else if(phase==2&&testApp->tabs.size()==1){results["closePluginKeepsMain"]=true;results["tabCloseClickWorks"]=true;phase=19;testApp->add(testApp->entry);}
 else if(phase==19&&testApp->tabs.size()==2){pollScript(L"({ready:window.fixtureReady===true})",[](const json& v){if(!v.is_object()||!v.value("ready",false))return;phase=18;clickCloseTab(0);});}
 else if(phase==18&&testApp->tabs.size()==1&&testApp->selected==0){results["closingInactiveTabPreservesActivePage"]=true;phase=20;testApp->active()->web->ExecuteScript(L"document.getElementById('theme').click()",nullptr);}
 else if(phase==20&&!testApp->chrome.dark&&testApp->chrome.selected==RGB(226,232,240)){results["nativeLightPalette"]=true;compactChromeChecks();quietTabsChecks();capture(L"native-light.bmp");layoutCaptures(false);phase=21;testApp->active()->web->ExecuteScript(L"document.getElementById('theme').click()",nullptr);}
 else if(phase==21&&testApp->chrome.dark&&testApp->chrome.selected==RGB(52,66,82)){results["nativeDarkPalette"]=true;compactChromeChecks();quietTabsChecks();capture(L"compact-dark.bmp");layoutCaptures(true);phase=3;phaseStarted=GetTickCount();pollScript(L"window.AidePluginWorkbench={isDirty:()=>true};true",[](const json&){
   if(testApp->chrome.captionHeight())SendMessageW(GetDlgItem(testApp->window,aide_desktop::Chrome::closeID),BM_CLICK,0,0);
   else SendMessageW(testApp->window,WM_CLOSE,0,0);
  });}
 else if(phase==3){HWND dialog=FindWindowW(L"#32770",L"Aide");if(dialog){PostMessageW(dialog,WM_COMMAND,IDNO,0);phase=4;phaseStarted=GetTickCount();}}
 else if(phase==4&&GetTickCount()-phaseStarted>600){if(testApp->tabs.size()!=1||testApp->closingAll)finish(false,"Cancelled dirty close lost main tab");else{results["dirtyCloseCancelPreservesTab"]=true;phase=5;phaseStarted=GetTickCount();pollScript(L"window.AidePluginWorkbench={isDirty:()=>false};const a=document.createElement('a');a.href=URL.createObjectURL(new Blob(['fixture']));a.download='fixture.txt';a.click();true",[](const json&){});}}
 else if(phase==5){HWND dialog=FindWindowW(L"#32770",nullptr);if(dialog){PostMessageW(dialog,WM_COMMAND,IDCANCEL,0);phase=6;phaseStarted=GetTickCount();}}
 else if(phase==6&&GetTickCount()-phaseStarted>800){
   results["downloadDialogCancel"]=true;phase=7;
   testApp->active()->web->ExecuteScript(L"window.viewerState=null;AideNativeWorkbenchWindow.open('/api/config').then(bad=>{window.viewerInvalid=!bad.id;return AideNativeWorkbenchWindow.open('/plugin-viewer/'+'a'.repeat(64)+'/window');}).then(value=>window.viewerState=value);",nullptr);
 }
 else if(phase==7){
   pollScript(L"({state:window.viewerState,invalid:window.viewerInvalid===true})",[](const json& v){
     if(!v.is_object()||!v.contains("state")||v["state"].is_null())return;
     if(!v.value("invalid",false)||!v["state"].contains("id"))throw std::runtime_error("Native viewer accepted invalid route or rejected scoped route");
     phase=8;});
 }
 else if(phase==8&&fs::exists(viewerReceipt)){
   HWND view=FindWindowW((testApp->className+L"_Graphics").c_str(),nullptr);
   if(!view||view==testApp->window||GetWindow(view,GW_OWNER)!=nullptr||(GetWindowLongPtrW(view,GWL_EXSTYLE)&(WS_EX_APPWINDOW|WS_EX_TOOLWINDOW))!=WS_EX_APPWINDOW||testApp->tabs.size()!=1)throw std::runtime_error("Viewer is not an independent native window");
   ShowWindow(view,SW_MAXIMIZE);if(!IsZoomed(view))throw std::runtime_error("Viewer is not maximizable");
   SendMessageW(view,WM_SYSCOMMAND,SC_MINIMIZE,0);if(!IsIconic(view)||IsIconic(testApp->window))throw std::runtime_error("Viewer did not minimize independently");
   SendMessageW(view,WM_SYSCOMMAND,SC_RESTORE,0);if(IsIconic(view)||!IsWindowVisible(view)||!IsZoomed(view))throw std::runtime_error("Viewer did not restore to the prior maximized state");
   results["viewerMinimizeRestorePreservesHost"]=true;
   results["viewerNavigatedScopedTLSRoute"]=true;results["viewerNativeWindowMaximizedWithoutNewTab"]=true;
   capture(L"terminal-viewer-native.bmp",view);phase=9;
   testApp->active()->web->ExecuteScript(L"AideNativeWorkbenchWindow.close(window.viewerState.id)",nullptr);
 }
 else if(phase==9&&!FindWindowW((testApp->className+L"_Graphics").c_str(),nullptr)){
   if(testApp->tabs.size()!=1||!testApp->active()->web)throw std::runtime_error("Closing viewer removed Terminal host");
   results["closeViewerPreservesHostTab"]=true;finish(true);
 }
 }catch(const std::exception& e){capture(L"compact-failure.bmp");finish(false,e.what());}
}
#include "windows_speech_live_test.hpp"
int wmain(int argc,wchar_t** argv){
 if(argc>1&&std::wstring(argv[1])==L"--capture-draft-host"){
  try{return draftHost(argc,argv);}catch(const std::exception& e){std::cerr<<e.what()<<'\n';return 1;}
 }
 try{if(argc!=5)throw std::runtime_error("Expected readiness JSON, private profile, loader DLL, result JSON");
  auto ready=parseJson(read(argv[1],65536));auto origin=wide(ready.at("origin").get<std::string>());if(!std::regex_match(origin,std::wregex(L"https://localhost:[0-9]{1,5}")))throw std::runtime_error("Fixture origin invalid");
  fs::path profile=argv[2];privateDirectory(profile);reportPath=argv[4];viewerReceipt=fs::path(argv[1]).parent_path()/L"viewer-loaded";Desktop app(origin,origin+L"/",profile,L"fixture_"+wide(sha256(argv[1])),read(wide(ready.at("certificate").get<std::string>()),65536),std::string{});testApp=&app;began=GetTickCount();auto liveConfig=env(L"AIDE_WINDOWS_SPEECH_LIVE_CONFIG");if(!liveConfig.empty())speechLiveInit(liveConfig);SetTimer(nullptr,0,200,liveConfig.empty()?tick:speechLiveTick);int code=app.run(argv[3]);if(!finished)finish(false,"Desktop closed before checks completed");std::cout<<results.dump(2)<<'\n';return results.value("ok",false)?code:1;
 }catch(const std::exception& e){std::cerr<<e.what()<<'\n';return 1;}
}
