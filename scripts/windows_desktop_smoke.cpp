// Separate synthetic Windows UI tester. Never included in aide-launcher.exe.
#define wmain production_launcher_main
#include "../native/windows-launcher/main.cpp"
#undef wmain
namespace aide_desktop {
// MinGW does not specialize __uuidof for this callback in the pinned SDK.
template<> inline const IID& iid<ICoreWebView2CallDevToolsProtocolMethodCompletedHandler>() {
 return IID_ICoreWebView2CallDevToolsProtocolMethodCompletedHandler;
}
}
using aide_desktop::Desktop;
static Desktop* testApp=nullptr;
static fs::path reportPath,viewerReceipt,terminalReceipt;
static DWORD began=0,phaseStarted=0,terminalBegan=0;
static int phase=0;
static bool waiting=false,finished=false,terminalEnabled=false;
static json results=json::object();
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
static void compactChromeChecks(){
 auto& app=*testApp;RECT bar{},viewport{};GetClientRect(app.bar,&bar);app.active()->controller->get_Bounds(&viewport);
 if(bar.bottom!=app.chrome.height()||viewport.top!=bar.bottom||app.chrome.height()!=MulDiv(36,int(app.chrome.dpi),96))throw std::runtime_error("Tab strip is not compact or overlaps web content");
 RECT selected{};TabCtrl_GetItemRect(app.bar,TabCtrl_GetCurSel(app.bar),&selected);RECT visible{};IntersectRect(&visible,&selected,&bar);if(visible.right-visible.left<(selected.right-selected.left)*.9)throw std::runtime_error("Selected tab clipped: dpi="+std::to_string(app.chrome.dpi)+" left="+std::to_string(selected.left)+" right="+std::to_string(selected.right)+" bar="+std::to_string(bar.right));
 int selectedIndex=TabCtrl_GetCurSel(app.bar);POINT closePoint{};RECT selectedClient{};TabCtrl_GetItemRect(app.bar,selectedIndex,&selectedClient);closePoint={selectedClient.right-app.chrome.px(13),(selectedClient.top+selectedClient.bottom)/2};if(!app.chrome.closeHit(app.bar,selectedIndex,closePoint))throw std::runtime_error("Per-tab close hit target missing");
 RECT root{};GetClientRect(app.window,&root);
 RECT tabScreen{};GetWindowRect(app.bar,&tabScreen);
 POINT tabOrigin{tabScreen.left,tabScreen.top};ScreenToClient(app.window,&tabOrigin);
 if(tabOrigin.x!=app.chrome.brandWidth(root.right))throw std::runtime_error("Brand rail or tab offset missing");
 auto hitAt=[](HWND window,POINT screen){return SendMessageW(window,WM_NCHITTEST,0,MAKELPARAM(short(screen.x),short(screen.y)));};
 POINT brand{app.chrome.px(12),app.chrome.px(16)};ClientToScreen(app.window,&brand);
 if(hitAt(app.window,brand)!=HTCAPTION)throw std::runtime_error("Brand rail does not retain native title drag");
 RECT outer{};GetWindowRect(app.window,&outer);
 POINT clientTop{};ClientToScreen(app.window,&clientTop);
 POINT caption{outer.left+(outer.right-outer.left)/2,clientTop.y-app.chrome.px(8)};
 if(caption.y<=outer.top||hitAt(app.window,caption)!=HTCAPTION)throw std::runtime_error("Windows non-client caption drag missing");
 if(auto right=tabScreen.right+app.chrome.px(40);right<outer.right-app.chrome.px(15)){
  POINT blank{right,brand.y};
  if(hitAt(app.window,blank)!=HTCAPTION)throw std::runtime_error("Blank tab-rail gutter unavailable for window drag");
 }
 int formerHover=app.chrome.hovered;
 SendMessageW(app.bar,WM_MOUSEMOVE,0,MAKELPARAM(short(closePoint.x),short(closePoint.y)));
 if(app.chrome.hovered!=selectedIndex||app.chrome.hoveredClose!=selectedIndex)throw std::runtime_error("Selected tab does not respond to hover");
 SendMessageW(app.bar,WM_MOUSELEAVE,0,0);
 if(app.chrome.hovered!=-1||app.chrome.hoveredClose!=-1)throw std::runtime_error("Tab hover is not cleared on mouse leave");
 if(formerHover>=0)InvalidateRect(app.bar,nullptr,FALSE);
 POINT selectedPoint=closePoint;ClientToScreen(app.bar,&selectedPoint);
 if(hitAt(app.bar,selectedPoint)!=HTCLIENT||hitAt(app.window,selectedPoint)!=HTCLIENT)throw std::runtime_error("Tab close was treated as caption drag");
 RECT plus{};GetWindowRect(GetDlgItem(app.window,101),&plus);
 if(hitAt(app.window,{(plus.left+plus.right)/2,(plus.top+plus.bottom)/2})!=HTCLIENT)throw std::runtime_error("New tab button was treated as caption drag");
 if(!(GetWindowLongPtrW(app.window,GWL_STYLE)&WS_CAPTION)||!GetSystemMenu(app.window,FALSE))throw std::runtime_error("System caption or window menu removed");
 results["aideBrandRailAndNativeCaption"]=true;
 results["selectedTabRemainsVisible"]=true;results["perTabHoverCloseControl"]=true;
 if(auto scroll=aide_desktop::Chrome::scroller(app.bar)){RECT arrows{},button{},overlap{};GetWindowRect(scroll,&arrows);GetWindowRect(GetDlgItem(app.window,101),&button);if(IntersectRect(&overlap,&arrows,&button))throw std::runtime_error("New tab button overlaps native overflow arrows");}results["overflowButtonsUnobstructed"]=true;
 if(!SendMessageW(app.window,WM_GETICON,ICON_SMALL,0)||!SendMessageW(app.window,WM_GETICON,ICON_BIG,0))throw std::runtime_error("Window/taskbar icon missing");
 for(auto kind:{ICON_SMALL,ICON_BIG}){auto icon=reinterpret_cast<HICON>(SendMessageW(app.window,WM_GETICON,kind,0));ICONINFO info{};if(!GetIconInfo(icon,&info))throw std::runtime_error("Cannot read window icon bitmap");BITMAP bitmap{};GetObjectW(info.hbmColor,sizeof(bitmap),&bitmap);if(info.hbmColor)DeleteObject(info.hbmColor);if(info.hbmMask)DeleteObject(info.hbmMask);if(bitmap.bmWidth!=app.chrome.px(kind==ICON_SMALL?16:32))throw std::runtime_error("Window icon did not update for DPI");}
 HICON large=nullptr,small=nullptr;auto count=ExtractIconExW(module().c_str(),0,&large,&small,1);if(!count||count==UINT_MAX||!large||!small)throw std::runtime_error("Executable shell icon missing (count "+std::to_string(count)+", Windows error "+std::to_string(GetLastError())+")");results["shellIconExtractionCount"]=count;DestroyIcon(large);DestroyIcon(small);
 if(!AreDpiAwarenessContextsEqual(GetWindowDpiAwarenessContext(app.window),DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2))throw std::runtime_error("Per-monitor-v2 resource manifest missing");
 if(aide_desktop::Chrome::contrast(aide_desktop::Chrome::readable(app.chrome.muted,app.chrome.background),app.chrome.background)<4.5)throw std::runtime_error("Inactive title contrast below 4.5");
 results["compact36DipStrip"]=true;results["windowAndShellIcons"]=true;results["perMonitorV2Manifest"]=true;results["inactiveTitleContrast"]=true;
}
static void quietTabsChecks(){
 auto& app=*testApp;
 auto& chrome=app.chrome;
 const int count=TabCtrl_GetItemCount(app.bar);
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
 if(chrome.selectedMarker(count)!=(count>1))throw std::runtime_error("Single title shows selected marker");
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
  POINT over{first.right-chrome.px(13),(first.top+first.bottom)/2};
  SendMessageW(app.bar,WM_MOUSEMOVE,0,MAKELPARAM(over.x,over.y));
  if(!chrome.closeVisible(app.bar,0))throw std::runtime_error("Hover did not reveal close");
  SendMessageW(app.bar,WM_MOUSELEAVE,0,0);
  SetFocus(app.bar);
  int focused=TabCtrl_GetCurFocus(app.bar);
  if(focused<0||!chrome.closeVisible(app.bar,focused))throw std::runtime_error("Keyboard focus did not reveal close");
  if(chrome.controlFill(chrome.rail(),false)==chrome.controlFill(chrome.rail(),true))
   throw std::runtime_error("Hover and press should differ in normal themes");
 }
 chrome.highContrast=true;
 if(!chrome.closeVisible(app.bar,0)||chrome.controlFill(chrome.rail(),false)!=GetSysColor(COLOR_HIGHLIGHT)||
    chrome.controlInk(GetSysColor(COLOR_HIGHLIGHT),true)!=GetSysColor(COLOR_HIGHLIGHTTEXT))
  throw std::runtime_error("High contrast controls must use system colors");
 chrome.highContrast=hc;
 SetFocus(oldFocus);
 results[count==1?"quietSingleTitleFillsRail":"quietMultipleTabsShareRail"]=true;
 results["quietThemeHoverFocusAndHighContrast"]=true;
}
static void layoutCaptures(bool dark){
 auto& app=*testApp;RECT original{};GetWindowRect(app.window,&original);auto dpi=app.chrome.dpi;
 SetWindowPos(app.window,nullptr,original.left,original.top,640,480,SWP_NOZORDER|SWP_NOACTIVATE);
 int before=TabCtrl_GetItemCount(app.bar);for(int i=before;i<10;i++){TCITEMW item{};item.mask=TCIF_TEXT;item.pszText=const_cast<wchar_t*>(L"项目终端 · Device Terminal");TabCtrl_InsertItem(app.bar,i,&item);}app.resize();TabCtrl_SetCurSel(app.bar,9);app.resize();
 RedrawWindow(app.window,nullptr,nullptr,RDW_INVALIDATE|RDW_UPDATENOW|RDW_ALLCHILDREN);capture(dark?L"compact-dark-narrow.bmp":L"compact-light-narrow.bmp");
 // Synthetic monitor message exercises the same DPI handler on the runner's
 // single display. It does not claim physical multi-monitor hardware coverage.
 RECT narrow{};GetWindowRect(app.window,&narrow);SendMessageW(app.window,WM_DPICHANGED,MAKEWPARAM(144,144),reinterpret_cast<LPARAM>(&narrow));compactChromeChecks();
 RedrawWindow(app.window,nullptr,nullptr,RDW_INVALIDATE|RDW_UPDATENOW|RDW_ALLCHILDREN);capture(dark?L"compact-dark-150.bmp":L"compact-light-150.bmp");
 SendMessageW(app.window,WM_DPICHANGED,MAKEWPARAM(dpi,dpi),reinterpret_cast<LPARAM>(&original));for(int i=9;i>=before;i--)TabCtrl_DeleteItem(app.bar,i);TabCtrl_SetCurSel(app.bar,int(app.selected));app.resize();results["narrowOverflowAndSyntheticDpi"]=true;
}
static void pollScript(const std::wstring& script,std::function<void(const json&)> done){
 if(waiting||!testApp->active()||!testApp->active()->web)return;waiting=true;
 auto callback=aide_desktop::callback<ICoreWebView2ExecuteScriptCompletedHandler,HRESULT,LPCWSTR>([done](HRESULT code,LPCWSTR value){waiting=false;if(finished)return S_OK;try{if(SUCCEEDED(code)&&value){auto v=json::parse(utf8(value),nullptr,false);if(!v.is_discarded())done(v);}}catch(const std::exception& e){finish(false,e.what());}return S_OK;});
 if(FAILED(testApp->active()->web->ExecuteScript(script.c_str(),callback.get()))){waiting=false;finish(false,"Script evaluation failed");}
}
static void clickCloseTab(int index){RECT r{};if(!TabCtrl_GetItemRect(testApp->bar,index,&r))throw std::runtime_error("Cannot locate tab close target");int x=int(r.right)-testApp->chrome.px(13),y=(int(r.top)+int(r.bottom))/2;LPARAM point=MAKELPARAM(short(x),short(y));SendMessageW(testApp->bar,WM_MOUSEMOVE,0,point);SendMessageW(testApp->bar,WM_LBUTTONDOWN,MK_LBUTTON,point);SendMessageW(testApp->bar,WM_LBUTTONUP,0,point);}
static void clickTerminal(const json& view){
 auto tab=testApp->active();
 SetForegroundWindow(testApp->window);
 auto position=json{{"x",view.at("x")},{"y",view.at("y")},{"button","left"},{"clickCount",1}};
 auto pressed=position;pressed["type"]="mousePressed";position["type"]="mouseReleased";
 auto release=aide_desktop::callback<ICoreWebView2CallDevToolsProtocolMethodCompletedHandler,HRESULT,LPCWSTR>(
  [tab,position](HRESULT status,LPCWSTR){
   if(FAILED(status)){finish(false,"CDP Terminal mouse press failed");return S_OK;}
   auto completed=aide_desktop::callback<ICoreWebView2CallDevToolsProtocolMethodCompletedHandler,HRESULT,LPCWSTR>(
    [](HRESULT code,LPCWSTR){if(FAILED(code))finish(false,"CDP Terminal mouse release failed");return S_OK;});
   if(FAILED(tab->web->CallDevToolsProtocolMethod(L"Input.dispatchMouseEvent",wide(position.dump()).c_str(),completed.get())))
    finish(false,"CDP Terminal mouse release unavailable");
   return S_OK;
  });
aide_desktop::checked(tab->web->CallDevToolsProtocolMethod(L"Input.dispatchMouseEvent",wide(pressed.dump()).c_str(),release.get()),"CDP Terminal mouse press unavailable");
}
static bool foregroundPixels(HWND view){
 if(!IsWindowVisible(view)||GetForegroundWindow()!=view)return false;
 RECT r{};GetClientRect(view,&r);POINT origin{};ClientToScreen(view,&origin);
 auto dc=GetDC(nullptr);if(!dc)return false;
 int matches=0;
 for(int x=2;x<=8;++x)for(int y=3;y<=8;++y)
  if(GetPixel(dc,origin.x+r.right*x/10,origin.y+r.bottom*y/10)==RGB(180,95,35))++matches;
 ReleaseDC(nullptr,dc);
 return matches>=3;
}
static void pollTerminalState(std::function<void(const json&)> done){
 if(waiting||!testApp->active()||!testApp->active()->web)return;
 waiting=true;
 auto complete=aide_desktop::callback<ICoreWebView2CallDevToolsProtocolMethodCompletedHandler,HRESULT,LPCWSTR>(
  [done](HRESULT code,LPCWSTR value){
   waiting=false;if(finished)return S_OK;
   try{
    if(FAILED(code)||!value)throw std::runtime_error("Could not observe Terminal fixture state");
    const auto response=json::parse(utf8(value));
    if(response.contains("result")&&response.at("result").contains("value"))
     done(response.at("result").at("value"));
    else results["terminalLastCdpResponse"]=response;
   }catch(const std::exception& e){finish(false,e.what());}
   return S_OK;
  });
 const auto options=LR"({"expression":"window.fixtureTerminal","returnByValue":true,"userGesture":false})";
 if(FAILED(testApp->active()->web->CallDevToolsProtocolMethod(L"Runtime.evaluate",options,complete.get()))){
  waiting=false;finish(false,"Terminal fixture CDP state unavailable");
 }
}
static void terminalPhase(){
 const auto hwnd=FindWindowW((testApp->className+L"_Graphics").c_str(),nullptr);
 if(phase==94&&hwnd){
  if(hwnd==testApp->window||GetWindow(hwnd,GW_OWNER)!=testApp->window||testApp->tabs.size()!=2)
   throw std::runtime_error("Terminal did not detach to its own HWND");
  if(fs::exists(terminalReceipt)&&foregroundPixels(hwnd)){
   results["terminalNativeForegroundPixels"]=true;
   capture(L"terminal-production-workbench-native.bmp",hwnd);
   phase=95;
  }else SetForegroundWindow(hwnd);
 }
 pollTerminalState([](const json& state){
  if(!state.is_object())return;
  results["terminalLastFixtureState"]=state;
  if(state.contains("error"))throw std::runtime_error("Terminal fixture: "+state.at("error").get<std::string>());
  if(!state.contains("view"))return;
  const auto& view=state.at("view");
  const auto label=view.value("label",std::string{}), notice=view.value("notice",std::string{});
  if(!notice.empty())throw std::runtime_error("Terminal workbench notice: "+notice);
  const bool ready=view.value("enabled",false), frame=view.value("painted",false), waitingPoll=state.value("pending",false);
  const int trusted=view.value("trustedClicks",0);
  if(phase==90&&ready){phase=91;clickTerminal(view);}
  else if(phase==91&&ready&&frame&&trusted==1){
   results["terminalProductionWorkbenchSplitPixels"]=true;phase=92;
   testApp->active()->web->ExecuteScript(L"window.fixtureTerminal.arm=true",nullptr);
  }
  else if(phase==92&&waitingPoll&&ready&&frame){phase=93;phaseStarted=GetTickCount();clickTerminal(view);}
  else if(phase==93&&trusted==2&&waitingPoll&&frame&&!ready&&GetTickCount()-phaseStarted>=6000&&!state.value("active",true)){
   results["terminalTrustedClickQueuedUntilActivationExpired"]=true;phase=94;
   testApp->active()->web->ExecuteScript(L"window.fixtureTerminal.releaseWhenInactive=true",nullptr);
  }else if(phase==95&&ready&&label=="切回图形分屏"){
   if(!state.contains("activationAtOpen")||state["activationAtOpen"]!=false)throw std::runtime_error("Delayed viewer still had transient activation");
   phase=96;clickTerminal(view);
  }else if(phase==96&&trusted==3&&ready&&frame&&label=="切到独立窗口"){
   if(FindWindowW((testApp->className+L"_Graphics").c_str(),nullptr)||testApp->tabs.size()!=2)
    throw std::runtime_error("Return to split did not close only the viewer");
   results["terminalProductionWorkbenchRedockedPixels"]=true;phase=2;capture();clickCloseTab(int(testApp->selected));
  }
 });
}
static VOID CALLBACK tick(HWND,UINT,UINT_PTR,DWORD){
 try{
 if(finished||!testApp||!testApp->window)return;
 if(GetTickCount()-began>90000||(phase==90&&GetTickCount()-terminalBegan>15000)){
  if(phase>=90&&testApp->window)capture(L"terminal-workbench-timeout.bmp");
  finish(false,"Timed out in phase "+std::to_string(phase));return;
 }
 if(phase>=90){terminalPhase();return;}
 if(phase==0){pollScript(L"({ready:window.fixtureReady===true,native:window.fixtureNativeReady===true})",[](const json& v){if(!v.is_object()||!v.value("ready",false)||!v.value("native",false))return;RECT work{},bounds{};SystemParametersInfoW(SPI_GETWORKAREA,0,&work,0);GetWindowRect(testApp->window,&bounds);if(bounds.left<work.left||bounds.top<work.top||bounds.right>work.right||bounds.bottom>work.bottom)throw std::runtime_error("Desktop default window exceeds work area");compactChromeChecks();results["windowFitsWorkArea"]=true;results["localTLSPin"]=true;results["nativeHelloProbe"]=true;phase=1;phaseStarted=GetTickCount();testApp->active()->web->ExecuteScript(L"document.getElementById('open').click();",nullptr);});}
 else if(phase==1&&testApp->tabs.size()==2){pollScript(L"({ready:window.fixturePluginReady===true,blocked:window.fixtureNativeBlocked===true,viewer:typeof window.AideNativeWorkbenchWindow?.open==='function'})",[](const json& v){
   if(!v.is_object()||!v.value("ready",false))return;
   if(!v.value("blocked",false))throw std::runtime_error("Plugin page exposed native authentication");
   if(!v.value("viewer",false)){
    if(GetTickCount()-phaseStarted>12000)throw std::runtime_error("Plugin workbench tab did not receive the native viewer bridge");
    return;
   }
   quietTabsChecks();results["appTabs"]=testApp->tabs.size()==2;results["sharedStorageSandboxPort"]=true;results["pluginNativeBridgeBlocked"]=true;phase=22;
   testApp->active()->web->ExecuteScript(L"window.fixturePopupViewer=null;AideNativeWorkbenchWindow.open('/plugin-viewer/'+'a'.repeat(64)+'/window').then(v=>window.fixturePopupViewer=v||{});",nullptr);
 });}
 else if(phase==22){
   pollScript(L"window.fixturePopupViewer",[](const json& v){
    if(v.is_null())return;
    if(!v.is_object()||!v.contains("id"))throw std::runtime_error("Native viewer rejected the scoped route from a workbench tab");
    auto view=FindWindowW((testApp->className+L"_Graphics").c_str(),nullptr);
    if(!view||view==testApp->window||GetWindow(view,GW_OWNER)!=testApp->window||testApp->tabs.size()!=2)throw std::runtime_error("Workbench viewer did not open a separate window");
    results["pluginTabOpenedNativeViewer"]=true;phase=23;
    testApp->active()->web->ExecuteScript(L"AideNativeWorkbenchWindow.close(window.fixturePopupViewer.id)",nullptr);
   });
 }
 else if(phase==23&&!FindWindowW((testApp->className+L"_Graphics").c_str(),nullptr)){if(terminalEnabled){phase=90;terminalBegan=GetTickCount();testApp->active()->web->ExecuteScript(L"openTerminalFixture()",nullptr);}
   else {phase=2;capture();clickCloseTab(int(testApp->selected));}
 }
 else if(phase==2&&testApp->tabs.size()==1){results["closePluginKeepsMain"]=true;results["tabCloseClickWorks"]=true;phase=19;testApp->add(testApp->entry);}
 else if(phase==19&&testApp->tabs.size()==2){pollScript(L"({ready:window.fixtureReady===true})",[](const json& v){if(!v.is_object()||!v.value("ready",false))return;phase=18;clickCloseTab(0);});}
 else if(phase==18&&testApp->tabs.size()==1&&testApp->selected==0){results["closingInactiveTabPreservesActivePage"]=true;phase=20;testApp->active()->web->ExecuteScript(L"document.getElementById('theme').click()",nullptr);}
 else if(phase==20&&!testApp->chrome.dark&&testApp->chrome.selected==RGB(226,232,240)){results["nativeLightPalette"]=true;compactChromeChecks();quietTabsChecks();capture(L"native-light.bmp");layoutCaptures(false);phase=21;testApp->active()->web->ExecuteScript(L"document.getElementById('theme').click()",nullptr);}
 else if(phase==21&&testApp->chrome.dark&&testApp->chrome.selected==RGB(52,66,82)){results["nativeDarkPalette"]=true;compactChromeChecks();quietTabsChecks();capture(L"compact-dark.bmp");layoutCaptures(true);phase=3;phaseStarted=GetTickCount();pollScript(L"window.AidePluginWorkbench={isDirty:()=>true};true",[](const json&){testApp->close(testApp->active());});}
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
   if(!view||view==testApp->window||GetWindow(view,GW_OWNER)!=testApp->window||testApp->tabs.size()!=1)throw std::runtime_error("Viewer is not an independent native window");
   ShowWindow(view,SW_MAXIMIZE);if(!IsZoomed(view))throw std::runtime_error("Viewer is not maximizable");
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
int wmain(int argc,wchar_t** argv){
 try{if(argc!=5)throw std::runtime_error("Expected readiness JSON, private profile, loader DLL, result JSON");
  auto ready=parseJson(read(argv[1],65536));auto origin=wide(ready.at("origin").get<std::string>());terminalEnabled=ready.value("terminal",std::string{})=="true";terminalReceipt=fs::path(argv[1]).parent_path()/L"terminal-rfb-sent";if(!std::regex_match(origin,std::wregex(L"https://localhost:[0-9]{1,5}")))throw std::runtime_error("Fixture origin invalid");
  fs::path profile=argv[2];privateDirectory(profile);reportPath=argv[4];viewerReceipt=fs::path(argv[1]).parent_path()/L"viewer-loaded";Desktop app(origin,origin+L"/",profile,L"fixture_"+wide(sha256(argv[1])),read(wide(ready.at("certificate").get<std::string>()),65536),std::string{});testApp=&app;began=GetTickCount();SetTimer(nullptr,0,200,tick);int code=app.run(argv[3]);if(!finished)finish(false,"Desktop closed before checks completed");std::cout<<results.dump(2)<<'\n';return results.value("ok",false)?code:1;
 }catch(const std::exception& e){std::cerr<<e.what()<<'\n';return 1;}
}
