#pragma once
#include <commctrl.h>
#include <wincrypt.h>
#include <functional>
#include "WebView2.h"
#include "desktop_policy.hpp"
#include "desktop_com.hpp"
#include "desktop_hello.hpp"
#include "desktop_speech.hpp"
#include "desktop_chrome.hpp"
#include "desktop_capture.hpp"
namespace aide_desktop {
inline void checked(HRESULT result,const char* message){if(FAILED(result))throw std::runtime_error(message);}
inline std::vector<BYTE> certificate(const std::string& pem) {
 DWORD count=0;if(pem.size()>65536||!CryptStringToBinaryA(pem.c_str(),DWORD(pem.size()),CRYPT_STRING_BASE64HEADER,nullptr,&count,nullptr,nullptr))throw std::runtime_error("Local certificate unavailable");
 std::vector<BYTE> bytes(count);if(!CryptStringToBinaryA(pem.c_str(),DWORD(pem.size()),CRYPT_STRING_BASE64HEADER,bytes.data(),&count,nullptr,nullptr))throw std::runtime_error("Invalid local certificate");
 auto cert=CertCreateCertificateContext(X509_ASN_ENCODING,bytes.data(),count);if(!cert)throw std::runtime_error("Invalid local certificate");
 wchar_t name[512]{};auto size=CertGetNameStringW(cert,CERT_NAME_DNS_TYPE,0,nullptr,name,512);bool valid=CertVerifyTimeValidity(nullptr,cert->pCertInfo)==0&&size>1&&_wcsicmp(name,L"localhost")==0;CertFreeCertificateContext(cert);
 if(!valid)throw std::runtime_error("Local certificate host or validity mismatch");return bytes;
}
}
#include "desktop_viewer.hpp"
namespace aide_desktop {
struct Desktop {
 struct Tab {Ptr<ICoreWebView2Controller> controller;Ptr<ICoreWebView2> web;bool closed=false,closing=false;unsigned generation=0;std::vector<unsigned> viewerIds;std::wstring title=L"Aide";};
 struct CaptureResult {std::string error;json payload;std::atomic<bool> done{false};};
 struct CaptureWork {
  std::shared_ptr<Tab> tab;unsigned generation=0,configuration=0,selection=0;HWND target=nullptr;DWORD pid=0;
  ULONGLONG deadline=0;std::string ticket;std::shared_ptr<CaptureResult> result;
  bool expired=false,delivered=false; // Only touched by the UI thread.
 };
 static constexpr UINT_PTR captureTimer=1;
 struct Reply {std::shared_ptr<Tab> tab;unsigned generation;std::string id;json value;std::shared_ptr<Hello::Operation> operation;};
 HWND window=nullptr,bar=nullptr;std::wstring origin,entry,className;fs::path profile,statusFile;std::vector<BYTE> pin;
 Ptr<ICoreWebView2Environment> environment;std::vector<std::shared_ptr<Tab>> tabs;
 Chrome chrome;Hello hello;std::shared_ptr<Hello::Operation> ceremony;size_t selected=0;bool closingAll=false;DWORD closeStarted=0;
 ComputerBridge computer;LocalSpeech speech;bool speechConsent=false;unsigned long long speechEpoch=0;std::string pendingSpeechSession;DesktopViewers viewers;DesktopCapture appCapture;
 std::shared_ptr<CaptureWork> captureWork;unsigned captureSelection=0;
 HMODULE loader=nullptr;HICON smallIcon=nullptr,bigIcon=nullptr;
 ~Desktop(){if(smallIcon)DestroyIcon(smallIcon);if(bigIcon)DestroyIcon(bigIcon);}
 void icons(){auto instance=GetModuleHandleW(nullptr);auto iconSmall=static_cast<HICON>(LoadImageW(instance,MAKEINTRESOURCEW(201),IMAGE_ICON,chrome.px(16),chrome.px(16),0)),iconBig=static_cast<HICON>(LoadImageW(instance,MAKEINTRESOURCEW(201),IMAGE_ICON,chrome.px(32),chrome.px(32),0));if(iconSmall){SendMessageW(window,WM_SETICON,ICON_SMALL,reinterpret_cast<LPARAM>(iconSmall));if(smallIcon)DestroyIcon(smallIcon);smallIcon=iconSmall;}if(iconBig){SendMessageW(window,WM_SETICON,ICON_BIG,reinterpret_cast<LPARAM>(iconBig));if(bigIcon)DestroyIcon(bigIcon);bigIcon=iconBig;}}
 Desktop(std::wstring address,std::wstring initial,fs::path directory,std::wstring identity,std::string pem,std::string computerToken,fs::path status={}):origin(std::move(address)),entry(std::move(initial)),className(L"AideDesktop_"+identity),profile(std::move(directory)),statusFile(std::move(status)),pin(certificate(pem)),computer(std::move(computerToken)){}
 void post(std::function<void()> fn){auto task=new std::function<void()>(std::move(fn));if(!PostMessageW(window,WM_APP+2,0,reinterpret_cast<LPARAM>(task)))delete task;}
 void fail(const wchar_t* text){std::wstring message=text;post([this,message]{MessageBoxW(window,message.c_str(),L"Aide",MB_OK|MB_ICONERROR);if(tabs.empty())DestroyWindow(window);});}
 std::shared_ptr<Tab> active(){return selected<tabs.size()?tabs[selected]:nullptr;}
 void revokeSpeech(){++speechEpoch;speech.stop();}
 void pause(const std::shared_ptr<Tab>& tab){if(tab&&tab==active())revokeSpeech();if(tab&&tab->web)tab->web->ExecuteScript(L"window.aideAssistantCall?.end?.();window.aideAssistantLive?.stop?.();if(typeof voiceClose==='function')voiceClose();if(typeof ttsCancel==='function')ttsCancel();document.querySelectorAll('audio,video').forEach(x=>x.pause());window.speechSynthesis?.cancel();",nullptr);}
 bool showTabs()const{return bar&&TabCtrl_GetItemCount(bar)>1;}
 void zoom(int step){
  auto tab=active();double current=1;
  if(tab&&tab->controller&&SUCCEEDED(tab->controller->get_ZoomFactor(&current)))
   tab->controller->put_ZoomFactor(pageZoom(current,step));
 }
 WINDOWPLACEMENT restored{sizeof(WINDOWPLACEMENT)};
 LONG_PTR restoredStyle=0;
 void fillMonitor(HMONITOR monitor){
  MONITORINFO info{sizeof(info)};
  if(!GetMonitorInfoW(monitor,&info))return;
  const auto& r=info.rcMonitor;
  SetWindowPos(window,nullptr,r.left,r.top,r.right-r.left,r.bottom-r.top,SWP_NOZORDER|SWP_NOACTIVATE|SWP_FRAMECHANGED);
 }
 void toggleFullscreen(){
  if(!chrome.fullscreen){
   if(!GetWindowPlacement(window,&restored))return;
   auto monitor=MonitorFromWindow(window,MONITOR_DEFAULTTONEAREST);
   if(IsZoomed(window))ShowWindow(window,SW_RESTORE);
   restoredStyle=GetWindowLongPtrW(window,GWL_STYLE);
   chrome.fullscreen=true;
   SetWindowLongPtrW(window,GWL_STYLE,(restoredStyle&~WS_OVERLAPPEDWINDOW)|WS_POPUP);
   fillMonitor(monitor);
  }else{
   chrome.fullscreen=false;
   SetWindowLongPtrW(window,GWL_STYLE,restoredStyle);
   SetWindowPlacement(window,&restored);
  }
  chrome.refreshFrame(window);
  chrome.applyFrame(window);
  resize();
  if(auto page=active();page&&page->controller)page->controller->MoveFocus(COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC);
 }
 void resize(){
  if(!window)return;
  RECT bounds{};GetClientRect(window,&bounds);
  const bool visible=showTabs();
  const int h=chrome.height(),button=chrome.px(28),gap=chrome.px(4);
  const int top=chrome.captionHeight();
  chrome.layoutCaption(window);
  bounds.top=std::min<LONG>(top+(visible?h:0),bounds.bottom);
  for(auto& t:tabs)if(t->controller)t->controller->put_Bounds(bounds);
  if(bar){
   auto plus=GetDlgItem(window,101);
   if(visible){
    // The native overflow arrows can only be measured on a visible rail.
    ShowWindow(bar,SW_SHOWNA);
    const int width=std::max(0,int(bounds.right)-button-3*gap);
    MoveWindow(bar,gap,top,width,h,TRUE);chrome.layout(bar,width);
    MoveWindow(plus,width+2*gap,top+(h-button)/2,button,button,TRUE);
   }else{
    ShowWindow(bar,SW_HIDE);
    chrome.lastCount=chrome.hovered=chrome.hoveredClose=chrome.closePressed=-1;
   }
   ShowWindow(plus,visible?SW_SHOWNA:SW_HIDE);
  }
  InvalidateRect(window,nullptr,FALSE);
 }

 void select(size_t index){if(index>=tabs.size())return;if(active()!=tabs[index]){++captureSelection;pause(active());hello.cancel(ceremony);}selected=index;TabCtrl_SetCurSel(bar,int(index));for(size_t i=0;i<tabs.size();i++)if(tabs[i]->controller)tabs[i]->controller->put_IsVisible(i==index);if(active()->controller)active()->controller->MoveFocus(COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC);SetWindowTextW(window,active()->title.c_str());resize();}
 void closeViewers(const std::shared_ptr<Tab>& tab){for(auto id:tab->viewerIds)viewers.close(id);tab->viewerIds.clear();}
 void erase(const std::shared_ptr<Tab>& tab){if(tab->closed)return;tab->closed=true;closeViewers(tab);pause(tab);hello.cancel(ceremony);if(tab->controller)tab->controller->Close();tab->web=Ptr<ICoreWebView2>();tab->controller=Ptr<ICoreWebView2Controller>();auto i=std::find(tabs.begin(),tabs.end(),tab);if(i==tabs.end())return;size_t index=size_t(i-tabs.begin());bool wasSelected=index==selected;TabCtrl_DeleteItem(bar,int(index));tabs.erase(i);if(tabs.empty()){DestroyWindow(window);return;}if(index<selected)--selected;if(wasSelected)selected=std::min(index,tabs.size()-1);select(selected);}
 void close(const std::shared_ptr<Tab>& tab){if(!tab||tab->closed||tab->closing)return;tab->closing=true;
  if(!tab->web){erase(tab);return;}
  auto done=callback<ICoreWebView2ExecuteScriptCompletedHandler,HRESULT,LPCWSTR>([this,tab](HRESULT result,LPCWSTR value){tab->closing=false;if(tab->closed)return S_OK;
   bool uncertain=FAILED(result)||!value||std::wstring(value)==L"null";bool dirty=value&&std::wstring(value)==L"true";
   post([this,tab,uncertain,dirty]{if(tab->closed)return;
   if((uncertain||dirty)&&MessageBoxW(window,L"This page may contain unsaved edits. Close it?",L"Aide",MB_YESNO|MB_ICONWARNING|MB_DEFBUTTON2)!=IDYES){closingAll=false;return;}
   erase(tab);if(closingAll&&!tabs.empty())close(tabs.back());});return S_OK;});
  if(FAILED(tab->web->ExecuteScript(L"window.AidePluginWorkbench?.isDirty?.()===true || Boolean(document.querySelector('#prompt')?.value?.trim()) || !window.dispatchEvent(new Event('aide:before-close',{cancelable:true}))",done.get()))){tab->closing=false;closingAll=false;MessageBoxW(window,L"The page did not confirm its state. Please retry closing.",L"Aide",MB_OK|MB_ICONWARNING);}
 }
 void send(const std::shared_ptr<Tab>& tab,const std::string& id,const json& value){if(!tab->closed&&tab->web){auto reply=json{{"aideBiometrics",true},{"id",id},{"result",value}}.dump();tab->web->PostWebMessageAsJson(wide(reply).c_str());}}
 bool captureTabReady(const std::shared_ptr<CaptureWork>& job){
  if(!appCapture.isEnabled()||appCapture.configurationRevision()!=job->configuration||job->selection!=captureSelection||
     job->tab!=active()||job->tab->closed||job->tab->closing||closingAll||!job->tab->web||job->tab->generation!=job->generation)return false;
  LPWSTR source=nullptr;auto result=job->tab->web->get_Source(&source);auto url=takeString(source);
  return SUCCEEDED(result)&&authRoot(url,origin);
 }
 void finishCapture(const std::string& result){
  KillTimer(window,captureTimer);captureWork.reset();appCapture.lastResult=result;
 }
 void captureError(const std::shared_ptr<CaptureWork>& job,const std::string& message){
  if(captureTabReady(job)){
   auto info=json{{"aideAppCaptureError",message}}.dump();
   job->tab->web->PostWebMessageAsJson(wide(info).c_str());
  }
  finishCapture(message);
 }
 void beginCapture(HWND target,DWORD pid){
  if(captureWork||!appCapture.isEnabled()||!DesktopCapture::sameForeground(target,pid))return;
  auto tab=active();if(!tab)return;
  auto job=std::make_shared<CaptureWork>();job->tab=tab;job->generation=tab->generation;
  job->configuration=appCapture.configurationRevision();job->selection=captureSelection;job->target=target;job->pid=pid;
  if(!captureTabReady(job)){appCapture.lastResult="Open the Aide workbench tab before capturing.";return;}
  job->deadline=GetTickCount64()+10000;
  if(!SetTimer(window,captureTimer,100,nullptr)){appCapture.lastResult="Windows could not schedule the screenshot.";return;}
  captureWork=job;appCapture.lastResult="Capturing";
  auto prepared=callback<ICoreWebView2ExecuteScriptCompletedHandler,HRESULT,LPCWSTR>([this,job](HRESULT result,LPCWSTR value){
   if(captureWork!=job)return S_OK;
   if(job->expired||!captureTabReady(job)){finishCapture("Screenshot cancelled because the Aide destination changed.");return S_OK;}
   auto ticket=SUCCEEDED(result)&&value?json::parse(utf8(value),nullptr,false):json();
   if(!ticket.is_string()||!std::regex_match(ticket.get<std::string>(),std::regex("[a-f0-9-]{36}"))){
    captureError(job,"Unlock Aide and close open dialogs before capturing.");return S_OK;
   }
   if(!DesktopCapture::sameForeground(job->target,job->pid)){captureError(job,"Foreground window changed; screenshot cancelled.");return S_OK;}
   job->ticket=ticket.get<std::string>();
   try{
    auto result=std::make_shared<CaptureResult>();
    std::thread worker([result,target=job->target,pid=job->pid]{
     const auto apartment=CoInitializeEx(nullptr,COINIT_MULTITHREADED);
     try{
      if(FAILED(apartment))throw std::runtime_error("Windows screenshot worker could not initialize.");
      result->payload=DesktopCapture::capture(target,pid);
     }catch(const std::exception& error){result->error=error.what();}
     catch(...){result->error="Windows could not capture this window."; }
     if(SUCCEEDED(apartment))CoUninitialize();
     result->done.store(true,std::memory_order_release);
    });
    worker.detach();job->result=std::move(result);
   }catch(...){captureError(job,"Windows could not start the screenshot worker.");}
   return S_OK;
  });
  if(FAILED(tab->web->ExecuteScript(L"window.AideDesktopCapture?.prepare()",prepared.get())))
   captureError(job,"Could not prepare an Aide screenshot attachment.");
 }
 void capturePulse(){
  auto job=captureWork;if(!job){KillTimer(window,captureTimer);return;}
  const auto timedOut=GetTickCount64()>job->deadline;
  if(job->delivered){if(timedOut||!captureTabReady(job))finishCapture("Screenshot draft confirmation expired.");return;}
  if(!job->result){if(timedOut||!captureTabReady(job))finishCapture("Screenshot cancelled before capture.");return;}
  // PrintWindow can block on the source app. Keep the UI and hooks responsive,
  // and keep only one worker alive even when its result timed out.
  if(!job->result->done.load(std::memory_order_acquire)){
   if(timedOut||!captureTabReady(job)){
    job->expired=true;appCapture.lastResult="Screenshot cancelled; an unfinished Windows capture is being discarded.";
   }
   return;
  }
  if(job->expired||timedOut||!captureTabReady(job)){finishCapture("Screenshot cancelled before attachment.");return;}
  if(!job->result->error.empty()){captureError(job,job->result->error);return;}
  if(!DesktopCapture::sameForeground(job->target,job->pid)){captureError(job,"Foreground window changed; screenshot cancelled.");return;}
  try{
   job->result->payload["ticket"]=job->ticket;
   auto message=wide(json{{"aideAppCapture",std::move(job->result->payload)}}.dump());
   // Check after serialization as well, before we intentionally activate Aide.
   if(!DesktopCapture::sameForeground(job->target,job->pid)){captureError(job,"Foreground window changed; screenshot cancelled.");return;}
   if(IsIconic(window))ShowWindow(window,SW_RESTORE);else if(!IsWindowVisible(window))ShowWindow(window,SW_SHOW);
   if(!SetForegroundWindow(window)){FLASHWINFO flash{sizeof(flash),window,FLASHW_TRAY,2,0};FlashWindowEx(&flash);}
   if(!captureTabReady(job)||FAILED(job->tab->web->PostWebMessageAsJson(message.c_str()))){
    finishCapture("The Aide workbench could not receive the screenshot.");return;
   }
   job->delivered=true;job->deadline=GetTickCount64()+30000;
  }catch(...){finishCapture("Windows could not deliver the screenshot.");}
 }
 void message(const std::shared_ptr<Tab>& tab,ICoreWebView2WebMessageReceivedEventArgs* args){
  LPWSTR sourceRaw=nullptr,bodyRaw=nullptr;checked(args->get_Source(&sourceRaw),"Message source unavailable");auto source=takeString(sourceRaw);
  const bool root=workbenchRoot(source,origin);
  if(tab->closed||(!root&&!appearancePage(source,origin)))return;
  if(FAILED(args->get_WebMessageAsJson(&bodyRaw)))return;auto text=utf8(takeString(bodyRaw));if(text.size()>65536)return;auto body=json::parse(text,nullptr,false);
  if(!body.is_object()||body.size()!=3||!body.contains("id")||!body["id"].is_string()||!body.contains("operation")||!body["operation"].is_string()||!body.contains("options")||!body["options"].is_object())return;
  auto id=body["id"].get<std::string>(),operation=body["operation"].get<std::string>();if(!std::regex_match(id,std::regex("[0-9]{1,9}")))return;
  // Every top-level local workbench can own the visible frame. The
  // appearance-only message never installs or unlocks any privileged bridge.
  if(operation=="appearance"){
   if(tab==active()&&id=="0"){
    try{chrome.apply(window,bar,body["options"]);}catch(...){}
   }
   return;
  }
  if(!root)return;
  if(operation=="viewer.close"){
   const auto& args=body["options"];if(args.size()!=1||!args.contains("viewer")||!args["viewer"].is_string())return;
   auto viewer=args["viewer"].get<std::string>();
   auto it=std::find_if(tab->viewerIds.begin(),tab->viewerIds.end(),[&](unsigned v){return viewer==std::to_string(v);});
   if(it!=tab->viewerIds.end()){viewers.close(*it);tab->viewerIds.erase(it);}
   send(tab,id,json::object());return;
  }
  if(operation=="viewer.open"){
   if(tab!=active()||!IsWindowVisible(window)||IsIconic(window))return;
   const auto& args=body["options"];if(args.size()!=1||!args.contains("path")||!args["path"].is_string())return;
   const auto text=args["path"].get<std::string>();if(text.size()>100){send(tab,id,json::object());return;}
   auto path=wide(text);auto generation=tab->generation;
   auto& ids=tab->viewerIds;ids.erase(std::remove_if(ids.begin(),ids.end(),[this](unsigned v){return !viewers.alive(v);}),ids.end());
   viewers.open(environment.get(),window,className,origin,path,pin,[this,tab,id,generation](unsigned viewer){
    if(tab->closed||tab->generation!=generation){if(viewer)viewers.close(viewer);return;}
    if(viewer){tab->viewerIds.push_back(viewer);send(tab,id,{{"id",std::to_string(viewer)}});}
    else send(tab,id,json::object());
   });return;
  }
  if(operation=="capture.request"||operation=="capture.result"){
   if(!authRoot(source,origin)||tab!=active())return;
   const auto& options=body["options"];
   if(operation=="capture.result"){
    auto job=captureWork;
    if(job&&job->delivered&&captureTabReady(job)&&options.size()==2&&options.contains("ticket")&&
       options["ticket"].is_string()&&options["ticket"].get<std::string>()==job->ticket&&
       options.contains("accepted")&&options["accepted"].is_boolean())
     finishCapture(options["accepted"].get<bool>()?"Attached":"Capture draft was not accepted");
    return;
   }
   const bool status=options.size()==1&&options.contains("action")&&options["action"]=="status";
   if(!status&&(!IsWindowVisible(window)||IsIconic(window)||GetForegroundWindow()!=window)){
    send(tab,id,{{"error","Capture settings window is inactive"}});return;
   }
   send(tab,id,appCapture.request(options));return;
  }
  if((!authRoot(source,origin)&&!(operation=="speech"&&speechWorkbenchRoot(source,origin)))||
     tab!=active()||!IsWindowVisible(window)||IsIconic(window))return;
  auto reject=[&](const char* name,const char* message){send(tab,id,{{"error",{{"name",name},{"message",message}}}});};
  if(operation=="speech"){
   const auto& options=body["options"];
   if(options.size()!=2||!options.contains("action")||!options["action"].is_string()||
      !options.contains("session")||!options["session"].is_string()){
    send(tab,id,{{"error","Invalid local speech request"}});return;
   }
   const auto action=options["action"].get<std::string>(),session=options["session"].get<std::string>();
   if(!LocalSpeech::validSession(session)){send(tab,id,{{"error","Invalid local speech session"}});return;}
   if(action=="start"){
    if(speechConsent){send(tab,id,{{"error","Speech consent already pending"}});return;}
    const auto generation=tab->generation;const auto epoch=speechEpoch;
    const auto started=std::chrono::steady_clock::now();
    speechConsent=true;pendingSpeechSession=session;
    const auto choice=MessageBoxW(window,L"Aide 将使用 Windows 本机中文语音识别。音频由本机语音引擎处理，Aide 不上传音频。是否开始？",L"Aide 本机语音",MB_YESNO|MB_ICONQUESTION|MB_DEFBUTTON2);
    speechConsent=false;pendingSpeechSession.clear();
    if(choice!=IDYES||tab->closed||tab!=active()||tab->generation!=generation||speechEpoch!=epoch||
       std::chrono::steady_clock::now()-started>=std::chrono::seconds(18)||!IsWindowVisible(window)||IsIconic(window)){
     send(tab,id,{{"error","本机语音授权已取消。"}});return;
    }
    send(tab,id,speech.start(session));return;
   }
   if(action=="status"){send(tab,id,speech.status(session));return;}
   if(action=="stop"){if(speechConsent&&session==pendingSpeechSession){++speechEpoch;send(tab,id,{{"state","stopped"}});}else send(tab,id,speech.stop(session));return;}
   send(tab,id,{{"error","Unsupported local speech operation"}});return;
  }
  if(operation=="status"){send(tab,id,hello.status(profile/L"hello-credentials.json"));return;}
  if(operation!="create"&&operation!="get"){reject("SecurityError","Unsupported native operation");return;}
  if(ceremony){reject("OperationError","Windows Hello is busy");return;}
  try{ceremony=hello.begin();}catch(...){reject("NotSupportedError","Windows Hello is unavailable; use the account password");return;}
  auto op=ceremony;auto options=body["options"];auto address=utf8(origin);auto file=profile/L"hello-credentials.json";auto owner=window;auto generation=tab->generation;auto api=hello;
  std::thread([api,op]{for(int i=0;i<1250&&!op->done;i++){if(op->cancelled)api.cancel(op);Sleep(100);}if(!op->done)api.cancel(op);}).detach();
  std::thread([api,op,options,operation,address,file,owner,tab,generation,id]()mutable{
   json result;try{result=api.perform(owner,operation,options,address,file,op);}catch(...){result={{"error",{{"name",(op->cancelled||op->userCancelled)?"NotAllowedError":"OperationError"},{"message","Windows Hello cancelled or failed; use the account password or bind it in Settings > Account"}}}};}
   op->done=true;auto reply=new Reply{tab,generation,id,std::move(result),op};if(!PostMessageW(owner,WM_APP+1,0,reinterpret_cast<LPARAM>(reply)))delete reply;
  }).detach();
 }
 void configure(const std::shared_ptr<Tab>& tab,std::function<void(bool)> ready){
  EventRegistrationToken acceleratorToken{};
  auto accelerator=callback<ICoreWebView2AcceleratorKeyPressedEventHandler,ICoreWebView2Controller*,ICoreWebView2AcceleratorKeyPressedEventArgs*>([this](ICoreWebView2Controller*,auto* args){
   COREWEBVIEW2_KEY_EVENT_KIND kind;UINT key=0;args->get_KeyEventKind(&kind);args->get_VirtualKey(&key);
   if(kind!=COREWEBVIEW2_KEY_EVENT_KIND_KEY_DOWN)return S_OK;bool ctrl=(GetKeyState(VK_CONTROL)&0x8000)!=0;UINT command=0;
   if(key==VK_ESCAPE&&chrome.fullscreen)command=Chrome::exitFullscreenID;
   else if(key==VK_F11&&!ctrl){
    COREWEBVIEW2_PHYSICAL_KEY_STATUS status{};
    if(SUCCEEDED(args->get_PhysicalKeyStatus(&status))&&status.WasKeyDown){args->put_Handled(TRUE);return S_OK;}
    command=Chrome::fullscreenID;
   }
   else if(ctrl&&key=='T')command=101;else if(ctrl&&key=='W')command=102;else if(key==VK_F5||(ctrl&&key=='R'))command=103;else if(ctrl&&key==VK_TAB)command=(GetKeyState(VK_SHIFT)&0x8000)?105:104;else if(ctrl&&key==VK_OEM_COMMA)command=106;
   else if(ctrl&&!(GetKeyState(VK_MENU)&0x8000)){
    if(key==VK_OEM_PLUS||key==VK_ADD)command=107;
    else if(key==VK_OEM_MINUS||key==VK_SUBTRACT)command=108;
    else if(key=='0'||key==VK_NUMPAD0)command=109;
   }
   if(command){args->put_Handled(TRUE);PostMessageW(window,WM_COMMAND,command,0);}return S_OK;});
  checked(tab->controller->add_AcceleratorKeyPressed(accelerator.get(),&acceleratorToken),"Desktop shortcuts unavailable");
  Ptr<ICoreWebView2Settings> settings;checked(tab->web->get_Settings(settings.put()),"WebView settings unavailable");settings->put_AreDefaultScriptDialogsEnabled(TRUE);settings->put_IsStatusBarEnabled(FALSE);settings->put_AreHostObjectsAllowed(FALSE);settings->put_AreDevToolsEnabled(FALSE);
  EventRegistrationToken token{};
  auto navigation=callback<ICoreWebView2NavigationStartingEventHandler,ICoreWebView2*,ICoreWebView2NavigationStartingEventArgs*>([this,tab](ICoreWebView2*,auto* args){
   LPWSTR raw=nullptr;args->get_Uri(&raw);auto uri=takeString(raw);BOOL user=FALSE;args->get_IsUserInitiated(&user);
   ++tab->generation;closeViewers(tab);if(tab==active()){hello.cancel(ceremony);revokeSpeech();}
   if(!local(uri,origin)){args->put_Cancel(TRUE);if(user&&external(uri))ShellExecuteW(window,L"open",uri.c_str(),nullptr,nullptr,SW_SHOWNORMAL);}return S_OK;});
  checked(tab->web->add_NavigationStarting(navigation.get(),&token),"Navigation guard unavailable");
  auto title=callback<ICoreWebView2DocumentTitleChangedEventHandler,ICoreWebView2*,IUnknown*>([this,tab](ICoreWebView2* web,IUnknown*){
   if(tab->closed)return S_OK;LPWSTR raw=nullptr;web->get_DocumentTitle(&raw);tab->title=takeString(raw).substr(0,160);auto i=std::find(tabs.begin(),tabs.end(),tab);if(i!=tabs.end()){TCITEMW item{};item.mask=TCIF_TEXT;item.pszText=tab->title.data();TabCtrl_SetItem(bar,int(i-tabs.begin()),&item);}if(tab==active())SetWindowTextW(window,tab->title.c_str());return S_OK;});
  tab->web->add_DocumentTitleChanged(title.get(),&token);
  auto popup=callback<ICoreWebView2NewWindowRequestedEventHandler,ICoreWebView2*,ICoreWebView2NewWindowRequestedEventArgs*>([this,tab](ICoreWebView2*,auto* args){
   LPWSTR raw=nullptr;args->get_Uri(&raw);auto uri=takeString(raw);args->put_Handled(TRUE);BOOL user=FALSE;args->get_IsUserInitiated(&user);
   if(tab->closed||!local(uri,origin)){if(user&&external(uri))ShellExecuteW(window,L"open",uri.c_str(),nullptr,nullptr,SW_SHOWNORMAL);return S_OK;}
   Ptr<ICoreWebView2Deferral> deferral;checked(args->GetDeferral(deferral.put()),"Popup deferral unavailable");Ptr<ICoreWebView2NewWindowRequestedEventArgs> pending(args);
   add(L"",[pending,deferral](const std::shared_ptr<Tab>& created){if(created&&created->web)pending->put_NewWindow(created->web.get());deferral->Complete();});return S_OK;});
  checked(tab->web->add_NewWindowRequested(popup.get(),&token),"App tabs unavailable");
  auto closeEvent=callback<ICoreWebView2WindowCloseRequestedEventHandler,ICoreWebView2*,IUnknown*>([this,tab](ICoreWebView2*,IUnknown*){close(tab);return S_OK;});tab->web->add_WindowCloseRequested(closeEvent.get(),&token);
  auto permissions=callback<ICoreWebView2PermissionRequestedEventHandler,ICoreWebView2*,ICoreWebView2PermissionRequestedEventArgs*>([this,tab](ICoreWebView2*,auto* args){
   LPWSTR raw=nullptr;args->get_Uri(&raw);auto uri=takeString(raw);COREWEBVIEW2_PERMISSION_KIND kind;args->get_PermissionKind(&kind);
   if(!authRoot(uri,origin)||tab!=active()){args->put_State(COREWEBVIEW2_PERMISSION_STATE_DENY);return S_OK;}
   if(kind==COREWEBVIEW2_PERMISSION_KIND_MICROPHONE||kind==COREWEBVIEW2_PERMISSION_KIND_CAMERA){Ptr<ICoreWebView2Deferral> defer;if(FAILED(args->GetDeferral(defer.put()))){args->put_State(COREWEBVIEW2_PERMISSION_STATE_DENY);return S_OK;}Ptr<ICoreWebView2PermissionRequestedEventArgs> pending(args);post([this,tab,kind,pending,defer]{bool allow=!tab->closed&&tab==active()&&MessageBoxW(window,kind==COREWEBVIEW2_PERMISSION_KIND_MICROPHONE?L"Allow this Aide page to use the microphone?":L"Allow this Aide page to use the camera?",L"Aide",MB_YESNO|MB_ICONQUESTION|MB_DEFBUTTON2)==IDYES;pending->put_State(allow?COREWEBVIEW2_PERMISSION_STATE_ALLOW:COREWEBVIEW2_PERMISSION_STATE_DENY);defer->Complete();});}return S_OK;});
  tab->web->add_PermissionRequested(permissions.get(),&token);
  auto messages=callback<ICoreWebView2WebMessageReceivedEventHandler,ICoreWebView2*,ICoreWebView2WebMessageReceivedEventArgs*>([this,tab](ICoreWebView2*,auto* args){message(tab,args);return S_OK;});tab->web->add_WebMessageReceived(messages.get(),&token);
  const wchar_t* script=LR"JS((()=>{if(window!==window.top)return;
  const root=location.pathname==='/'&&!location.search;
  if(!root&&!['/starmap.html','/workbench-markdown/'].includes(location.pathname))return;
  const appearance=()=>{if(document.hidden||(!root&&!document.documentElement.dataset.theme))return;const s=getComputedStyle(document.documentElement),hex=(key,fallback)=>{const v=s.getPropertyValue(key).trim();return /^#[0-9a-f]{6}$/i.test(v)?v:fallback;};chrome.webview.postMessage({id:'0',operation:'appearance',options:{dark:document.documentElement.dataset.theme!=='light',background:hex('--bg','#202328'),surface:hex('--panel','#24282e'),selected:hex('--selected','#344252'),text:hex('--text','#e0e4eb'),muted:hex('--muted','#a4adb9'),line:hex('--line','#373c44')}});};addEventListener('DOMContentLoaded',()=>{appearance();new MutationObserver(appearance).observe(document.documentElement,{attributes:true,attributeFilter:['data-theme','data-palette']});document.addEventListener('visibilitychange',appearance);},{once:true});
  if(!root)return;
  const fragment=new URLSearchParams(location.hash.slice(1));
  if(fragment.has('pluginWorkbench')||fragment.has('file'))return;
  let sequence=0;const pending=new Map();chrome.webview.addEventListener('message',async event=>{const m=event.data;if(m?.aideAppCapture){const payload=m.aideAppCapture;let accepted=false;try{accepted=await window.AideDesktopCapture?.receive(payload)===true;}catch{}chrome.webview.postMessage({id:'0',operation:'capture.result',options:{ticket:payload.ticket,accepted}});return;}if(m?.aideAppCaptureError){window.AideDesktopCapture?.error(m.aideAppCaptureError);return;}if(!m?.aideBiometrics)return;const p=pending.get(m.id);if(!p)return;pending.delete(m.id);clearTimeout(p.timer);if(m.result?.error&&p.operation!=='capture.request')p.reject(new DOMException(typeof m.result.error==='string'?m.result.error:(m.result.error.message||'Native request failed'),m.result.error.name||'NotAllowedError'));else p.resolve(m.result);});const request=(operation,options={})=>new Promise((resolve,reject)=>{const id=String(++sequence),timer=setTimeout(()=>{pending.delete(id);reject(new DOMException('Windows Hello request expired','NotAllowedError'));},125000);pending.set(id,{resolve,reject,timer,operation});chrome.webview.postMessage({id,operation,options});});Object.defineProperty(window,'AideNativeSpeech',{value:args=>request('speech',args),writable:false,configurable:false});Object.defineProperty(window,'AideNativeCapture',{value:Object.freeze(Object.assign(options=>request('capture.request',options),{platform:'windows'})),writable:false,configurable:false});Object.defineProperty(window,'AideNativeBiometrics',{value:Object.freeze({platform:'windows',status:()=>request('status'),create:o=>request('create',o),get:o=>request('get',o)}),writable:false,configurable:false});})();)JS";

  auto security=tab->web.as<ICoreWebView2_14>();if(!security)throw std::runtime_error("Update Microsoft Edge WebView2 Runtime to enable local TLS validation");
  auto cert=callback<ICoreWebView2ServerCertificateErrorDetectedEventHandler,ICoreWebView2*,ICoreWebView2ServerCertificateErrorDetectedEventArgs*>([this](ICoreWebView2*,auto* args){
   args->put_Action(COREWEBVIEW2_SERVER_CERTIFICATE_ERROR_ACTION_CANCEL);LPWSTR raw=nullptr;args->get_RequestUri(&raw);auto uri=takeString(raw);if(!local(uri,origin)||uri.rfind(L"https:",0)!=0)return S_OK;
   Ptr<ICoreWebView2Certificate> leaf;if(FAILED(args->get_ServerCertificate(leaf.put()))||!leaf)return S_OK;LPWSTR pem=nullptr;if(FAILED(leaf->ToPemEncoding(&pem)))return S_OK;
   try{if(certificate(utf8(takeString(pem)))==pin)args->put_Action(COREWEBVIEW2_SERVER_CERTIFICATE_ERROR_ACTION_ALWAYS_ALLOW);}catch(...){}return S_OK;});
  checked(security->add_ServerCertificateErrorDetected(cert.get(),&token),"TLS pin event unavailable");
  auto downloads=tab->web.as<ICoreWebView2_4>();if(!downloads)throw std::runtime_error("WebView2 download support unavailable");
  auto download=callback<ICoreWebView2DownloadStartingEventHandler,ICoreWebView2*,ICoreWebView2DownloadStartingEventArgs*>([this,tab](ICoreWebView2*,auto* args){
   LPWSTR source=nullptr;tab->web->get_Source(&source);if(tab->closed||!local(takeString(source),origin)){args->put_Cancel(TRUE);return S_OK;}
   Ptr<ICoreWebView2Deferral> defer;if(FAILED(args->GetDeferral(defer.put()))){args->put_Cancel(TRUE);return S_OK;}Ptr<ICoreWebView2DownloadStartingEventArgs> pending(args);
   post([this,tab,pending,defer]{
   struct Done{Ptr<ICoreWebView2Deferral> value;~Done(){value->Complete();}} done{defer};
   if(tab->closed){pending->put_Cancel(TRUE);return;}
   LPWSTR current=nullptr;pending->get_ResultFilePath(&current);auto name=fs::path(takeString(current)).filename().wstring();Ptr<IFileSaveDialog> dialog;
   if(FAILED(CoCreateInstance(CLSID_FileSaveDialog,nullptr,CLSCTX_INPROC_SERVER,IID_PPV_ARGS(dialog.put())))){pending->put_Cancel(TRUE);return;}
   DWORD flags=0;dialog->GetOptions(&flags);dialog->SetOptions(flags|FOS_FORCEFILESYSTEM|FOS_OVERWRITEPROMPT);dialog->SetFileName(name.c_str());
   if(FAILED(dialog->Show(window))){pending->put_Cancel(TRUE);return;}Ptr<IShellItem> item;if(FAILED(dialog->GetResult(item.put()))){pending->put_Cancel(TRUE);return;}
   LPWSTR path=nullptr;if(FAILED(item->GetDisplayName(SIGDN_FILESYSPATH,&path))){pending->put_Cancel(TRUE);return;}auto chosen=takeString(path);pending->put_ResultFilePath(chosen.c_str());return; });return S_OK;});
  downloads->add_DownloadStarting(download.get(),&token);
  const wchar_t* viewerScript=LR"JS((()=>{if(window!==top||location.pathname!=='/'||location.search||!window.chrome?.webview||Object.prototype.hasOwnProperty.call(window,'AideNativeWorkbenchWindow'))return;
   let seq=800000000;const pending=new Map();
   chrome.webview.addEventListener('message',event=>{const m=event.data;if(!m?.aideBiometrics)return;const p=pending.get(m.id);if(!p)return;pending.delete(m.id);clearTimeout(p.timer);p.resolve(m.result);});
   const call=(operation,options)=>new Promise(resolve=>{const id=String(++seq);const timer=setTimeout(()=>{pending.delete(id);resolve({});},10000);pending.set(id,{resolve,timer});chrome.webview.postMessage({id,operation,options});});
   Object.defineProperty(window,'AideNativeWorkbenchWindow',{value:Object.freeze({viewerOnly:true,open:path=>call('viewer.open',{path}),close:viewer=>call('viewer.close',{viewer})})});
  })();)JS";
  const wchar_t* workbenchSpeechScript=LR"JS((()=>{
   if(window!==top||location.pathname!=='/'||location.search||!window.chrome?.webview||
      Object.prototype.hasOwnProperty.call(window,'AideNativeSpeech'))return;
   const route=new URLSearchParams(location.hash.slice(1)),plugin=route.get('pluginWorkbench');
   if(!/^[a-z0-9][a-z0-9_-]{0,63}$/.test(plugin||'')||!route.get('workspace')||route.has('file'))return;
   // Keep workbench requests separate from the main page and viewer bridges.
   let sequence=700000000;const pending=new Map();
   chrome.webview.addEventListener('message',event=>{
    const m=event.data;if(!m?.aideBiometrics)return;const p=pending.get(m.id);if(!p)return;
    pending.delete(m.id);clearTimeout(p.timer);
    if(m.result?.error)p.reject(new DOMException(typeof m.result.error==='string'?m.result.error:
      (m.result.error.message||'Native speech request failed'),'NotAllowedError'));
    else p.resolve(m.result);
   });
   const request=options=>new Promise((resolve,reject)=>{
    const id=String(++sequence),timer=setTimeout(()=>{pending.delete(id);reject(new DOMException('Native speech request expired','NotAllowedError'));},125000);
    pending.set(id,{resolve,reject,timer});chrome.webview.postMessage({id,operation:'speech',options});
   });
   Object.defineProperty(window,'AideNativeSpeech',{value:request,writable:false,configurable:false});
  })();)JS";
  // NewWindowRequested transfers the new WebView's contents: all injected
  // scripts must be installed before set_NewWindow. Use one registration and
  // only complete the pending popup from its completion handler.
  // A popup can inherit its first document before the target WebView starts
  // document-created scripts. Reconcile the viewer-only bridge on the
  // committed local workbench route, without injecting the biometric bridge.
  auto viewerNavigation=callback<ICoreWebView2NavigationCompletedEventHandler,ICoreWebView2*,ICoreWebView2NavigationCompletedEventArgs*>([this,tab,viewerScript,workbenchSpeechScript](ICoreWebView2* web,auto* args){
   BOOL success=FALSE;if(tab->closed||FAILED(args->get_IsSuccess(&success))||!success)return S_OK;
   LPWSTR raw=nullptr;if(FAILED(web->get_Source(&raw)))return S_OK;
   const auto uri=takeString(raw);
   if(workbenchRoot(uri,origin)&&uri.rfind(origin+L"/#pluginWorkbench=",0)==0)web->ExecuteScript(viewerScript,nullptr);
   if(speechWorkbenchRoot(uri,origin))web->ExecuteScript(workbenchSpeechScript,nullptr);
   return S_OK;});
  checked(tab->web->add_NavigationCompleted(viewerNavigation.get(),&token),"Native viewer navigation callback unavailable");
  const std::wstring bridges=std::wstring(viewerScript)+workbenchSpeechScript+script;
  auto installed=callback<ICoreWebView2AddScriptToExecuteOnDocumentCreatedCompletedHandler,HRESULT,LPCWSTR>([ready](HRESULT result,LPCWSTR){ready(SUCCEEDED(result));return S_OK;});
  checked(tab->web->AddScriptToExecuteOnDocumentCreated(bridges.c_str(),installed.get()),"Native bridge initialization failed");
 }
 void add(std::wstring uri,std::function<void(const std::shared_ptr<Tab>&)> complete={}){
  if(tabs.size()>=16){if(complete)complete(nullptr);post([this]{MessageBoxW(window,L"Close an unused Aide tab before opening more pages.",L"Aide",MB_OK);});return;}
  auto tab=std::make_shared<Tab>();tabs.push_back(tab);TCITEMW item{};item.mask=TCIF_TEXT;item.pszText=tab->title.data();TabCtrl_InsertItem(bar,int(tabs.size()-1),&item);select(tabs.size()-1);
  auto ready=callback<ICoreWebView2CreateCoreWebView2ControllerCompletedHandler,HRESULT,ICoreWebView2Controller*>([this,tab,uri,complete](HRESULT result,auto* controller){
   if(tab->closed||FAILED(result)||!controller){if(complete)complete(nullptr);if(!tab->closed)erase(tab);return S_OK;}
   try{tab->controller=Ptr<ICoreWebView2Controller>(controller);checked(controller->get_CoreWebView2(tab->web.put()),"WebView unavailable");configure(tab,[this,tab,uri,complete](bool ready){if(tab->closed||!ready){if(complete)complete(nullptr);if(!tab->closed)erase(tab);return;}resize();select(selected);if(complete)complete(tab);else if(!uri.empty()&&FAILED(tab->web->Navigate(uri.c_str())))fail(L"Aide page navigation failed.");});}
   catch(...){if(complete)complete(nullptr);erase(tab);fail(L"Aide could not initialize its desktop page. Check the WebView2 Runtime and retry.");}return S_OK;});
  if(FAILED(environment->CreateCoreWebView2Controller(window,ready.get()))){if(complete)complete(nullptr);erase(tab);fail(L"Cannot create an Aide app page. Check WebView2 Runtime.");}
 }
 static LRESULT CALLBACK procedure(HWND hwnd,UINT message,WPARAM w,LPARAM l){
  auto self=reinterpret_cast<Desktop*>(GetWindowLongPtrW(hwnd,GWLP_USERDATA));if(message==WM_NCCREATE){self=static_cast<Desktop*>(reinterpret_cast<CREATESTRUCTW*>(l)->lpCreateParams);self->window=hwnd;SetWindowLongPtrW(hwnd,GWLP_USERDATA,reinterpret_cast<LONG_PTR>(self));}
  if(!self)return DefWindowProcW(hwnd,message,w,l);
  switch(message){
   case WM_NCCALCSIZE:
    if(self->chrome.captionHeight()){Chrome::clientArea(hwnd,w,l);return 0;}
    break;
   case WM_SETTEXT:{
    const auto result=DefWindowProcW(hwnd,message,w,l);
    self->chrome.invalidateCaption(hwnd);return result;
   }
   case WM_ACTIVATE:
    self->chrome.active=LOWORD(w)!=WA_INACTIVE;
    self->chrome.invalidateCaption(hwnd);break;
   case WM_PAINT:{
    PAINTSTRUCT paint{};auto dc=BeginPaint(hwnd,&paint);
    Chrome::fill(dc,paint.rcPaint,self->chrome.rail());
    RECT client{};GetClientRect(hwnd,&client);
    self->chrome.drawCaption(hwnd,dc,client);
    if(self->showTabs()){
     client.bottom=self->chrome.captionHeight()+self->chrome.height();
     self->chrome.railEdge(dc,client);
    }
    EndPaint(hwnd,&paint);return 0;
   }
   case WM_GETMINMAXINFO:{
    if(self->chrome.fullscreen)break;
    auto info=reinterpret_cast<MINMAXINFO*>(l);
    MONITORINFO monitor{sizeof(monitor)};
    if(GetMonitorInfoW(MonitorFromWindow(hwnd,MONITOR_DEFAULTTONEAREST),&monitor)){
     auto work=monitor.rcWork;
     info->ptMinTrackSize={std::min<LONG>(self->chrome.px(720),work.right-work.left),
                           std::min<LONG>(self->chrome.px(540),work.bottom-work.top)};
     return 0;
    }
    break;
   }
   case WM_SYSCOMMAND:if((w&0xfff0)==0x1000){PostMessageW(hwnd,WM_COMMAND,101,0);return 0;}break;
   case WM_ERASEBKGND:{RECT area{};GetClientRect(hwnd,&area);Chrome::fill(reinterpret_cast<HDC>(w),area,self->chrome.rail());return 1;}
   case WM_NCHITTEST:{
    if(self->chrome.fullscreen)return HTCLIENT;
    POINT point{short(LOWORD(l)),short(HIWORD(l))};RECT button{};
    const int top=self->chrome.captionHeight();
    if(top){
     POINT local=point;ScreenToClient(hwnd,&local);
     RECT client{};GetClientRect(hwnd,&client);
     if(PtInRect(&client,local)&&local.y<top){
      if(!IsZoomed(hwnd)&&local.y<self->chrome.px(5)){
       if(local.x<self->chrome.px(12))return HTTOPLEFT;
       if(local.x>=client.right-self->chrome.px(12))return HTTOPRIGHT;
       return HTTOP;
      }
      for(int id=Chrome::closeID;id<=Chrome::fullscreenID;id++)
       if(GetWindowRect(GetDlgItem(hwnd,id),&button)&&PtInRect(&button,point))return HTCLIENT;
      return HTCAPTION;
     }
    }
    auto hit=DefWindowProcW(hwnd,message,w,l);
    if(hit!=HTCLIENT||!self->showTabs())return hit;
    if(GetWindowRect(GetDlgItem(hwnd,101),&button)&&PtInRect(&button,point))return HTCLIENT;
    if(self->bar){
     RECT bar{},arrows{};
     auto scroll=Chrome::scroller(self->bar);
     if(scroll&&GetWindowRect(scroll,&arrows)&&PtInRect(&arrows,point))return HTCLIENT;
     if(GetWindowRect(self->bar,&bar)&&PtInRect(&bar,point)){
      POINT local=point;ScreenToClient(self->bar,&local);
      if(Chrome::tabAt(self->bar,local)>=0)return HTCLIENT;
     }
    }
    ScreenToClient(hwnd,&point);
    if(point.y>=top&&point.y<top+self->chrome.height())return HTCAPTION;
    return hit;
   }
   case WM_DISPLAYCHANGE:if(self->chrome.fullscreen)self->fillMonitor(MonitorFromWindow(hwnd,MONITOR_DEFAULTTONEAREST));break;
   case WM_SETTINGCHANGE:case WM_THEMECHANGED:case WM_SYSCOLORCHANGE:
    self->chrome.applyFrame(hwnd);self->resize();RedrawWindow(hwnd,nullptr,nullptr,RDW_INVALIDATE|RDW_FRAME|RDW_ALLCHILDREN);break;
   case WM_DRAWITEM:{auto item=reinterpret_cast<DRAWITEMSTRUCT*>(l);if(item->CtlType==ODT_BUTTON){self->chrome.button(*item);return TRUE;}break;}
   case WM_DPICHANGED:{self->chrome.setDpi(HIWORD(w));self->icons();auto bounds=reinterpret_cast<RECT*>(l);if(self->chrome.fullscreen)self->fillMonitor(MonitorFromRect(bounds,MONITOR_DEFAULTTONEAREST));else SetWindowPos(hwnd,nullptr,bounds->left,bounds->top,bounds->right-bounds->left,bounds->bottom-bounds->top,SWP_NOZORDER|SWP_NOACTIVATE);self->resize();return 0;}
   case WM_SIZE:self->resize();if(w==SIZE_MINIMIZED){self->pause(self->active());self->hello.cancel(self->ceremony);}return 0;
   case WM_SHOWWINDOW:if(!w){self->pause(self->active());self->hello.cancel(self->ceremony);}break;
   case WM_NOTIFY:if(reinterpret_cast<NMHDR*>(l)->hwndFrom==self->bar&&reinterpret_cast<NMHDR*>(l)->code==TCN_SELCHANGE)self->select(TabCtrl_GetCurSel(self->bar));return 0;
   case WM_KEYDOWN:
    if(w==VK_ESCAPE&&self->chrome.fullscreen){self->toggleFullscreen();return 0;}
    if(w==VK_F11&&!(GetKeyState(VK_CONTROL)&0x8000)){
     if(!(l&(1L<<30)))self->toggleFullscreen();
     return 0;
    }
    break;
   case WM_COMMAND:if(LOWORD(w)==101&&self->environment)self->add(self->entry);else if(LOWORD(w)==102)self->close(self->active());
    else if(LOWORD(w)==103&&self->active()&&self->active()->web)self->active()->web->Reload();
    else if((LOWORD(w)==104||LOWORD(w)==105)&&!self->tabs.empty())self->select((self->selected+(LOWORD(w)==104?1:self->tabs.size()-1))%self->tabs.size());
    else if(LOWORD(w)==106&&self->active()&&self->active()->web)self->active()->web->ExecuteScript(L"if(document.getElementById('lock-screen')?.hidden&&!document.getElementById('login-dialog')?.open&&window.LockCluster?.effectiveLocked?.()!==true)document.getElementById('brand-mini')?.click();else document.getElementById('lock-password')?.focus();",nullptr);
    else if(LOWORD(w)>=107&&LOWORD(w)<=109)self->zoom(LOWORD(w)==107?1:LOWORD(w)==108?-1:0);
    else if(LOWORD(w)==Chrome::closeID)PostMessageW(hwnd,WM_CLOSE,0,0);
    else if(LOWORD(w)==Chrome::minimizeID)ShowWindow(hwnd,SW_MINIMIZE);
    else if(LOWORD(w)==Chrome::fullscreenID){
     if(!self->chrome.fullscreen&&(GetKeyState(VK_MENU)&0x8000))ShowWindow(hwnd,IsZoomed(hwnd)?SW_RESTORE:SW_MAXIMIZE);
     else self->toggleFullscreen();
    }else if(LOWORD(w)==Chrome::exitFullscreenID&&self->chrome.fullscreen)self->toggleFullscreen();
    return 0;
   case WM_CLOSE:if(l==1){self->hello.cancel(self->ceremony);self->revokeSpeech();DestroyWindow(hwnd);}else if(!self->closingAll){self->closingAll=true;self->hello.cancel(self->ceremony);self->revokeSpeech();if(self->tabs.empty())DestroyWindow(hwnd);else self->close(self->tabs.back());}return 0;
   case WM_APP+2:{std::unique_ptr<std::function<void()>> task(reinterpret_cast<std::function<void()>*>(l));(*task)();return 0;}
   case WM_APP+3:if(size_t(w)<self->tabs.size())self->close(self->tabs[size_t(w)]);return 0;
   case WM_APP+1:{std::unique_ptr<Reply> reply(reinterpret_cast<Reply*>(l));if(self->ceremony==reply->operation)self->ceremony.reset();if(!reply->operation->cancelled&&!reply->tab->closed&&reply->tab==self->active()&&reply->generation==reply->tab->generation&&IsWindowVisible(hwnd)&&!IsIconic(hwnd))self->send(reply->tab,reply->id,reply->value);return 0;}
   case DesktopCapture::triggerMessage:self->beginCapture(reinterpret_cast<HWND>(l),DWORD(w));return 0;
   case WM_TIMER:if(w==captureTimer){self->capturePulse();return 0;}break;
   case WM_DESTROY:self->appCapture.stop();self->captureWork.reset();KillTimer(hwnd,captureTimer);self->viewers.clear();self->hello.cancel(self->ceremony);PostQuitMessage(0);return 0;
  }
  return DefWindowProcW(hwnd,message,w,l);
 }
 int run(const fs::path& dll,bool alreadyRegistered=false){
  Handle mutex;if(!alreadyRegistered&&!desktopOwnership.valid()){auto mutexName=L"Local\\"+className;mutex.h=CreateMutexW(nullptr,FALSE,mutexName.c_str());if(!mutex.h)throw std::runtime_error("Desktop ownership unavailable");
   if(GetLastError()==ERROR_ALREADY_EXISTS){auto existing=FindWindowW(className.c_str(),nullptr);if(existing){ShowWindow(existing,SW_RESTORE);SetForegroundWindow(existing);}return 0;}}
  FILETIME created{},exited{},kernel{},user{};if(!GetProcessTimes(GetCurrentProcess(),&created,&exited,&kernel,&user))throw std::runtime_error("Cannot identify desktop process lifetime");
  auto creation=(uint64_t(created.dwHighDateTime)<<32)|created.dwLowDateTime;
  struct OwnerReceipt{fs::path file;uint64_t created;~OwnerReceipt(){if(file.empty())return;try{auto value=json::parse(read(file,4096),nullptr,false);if(value.is_object()&&value.value("pid",0u)==GetCurrentProcessId()&&value.value("created",uint64_t(0))==created)fs::remove(file);}catch(...){}}} ownerReceipt{statusFile,creation};
  if(!alreadyRegistered&&!statusFile.empty())write(statusFile,json{{"version",1},{"pid",GetCurrentProcessId()},{"created",creation}}.dump());
  checked(CoInitializeEx(nullptr,COINIT_APARTMENTTHREADED),"Desktop COM unavailable");SetCurrentProcessExplicitAppUserModelID(className.c_str());INITCOMMONCONTROLSEX controls{sizeof(controls),ICC_TAB_CLASSES};InitCommonControlsEx(&controls);
  WNDCLASSW cls{};cls.lpfnWndProc=procedure;cls.hInstance=GetModuleHandleW(nullptr);cls.lpszClassName=className.c_str();cls.hCursor=LoadCursorW(nullptr,IDC_ARROW);cls.hbrBackground=nullptr;cls.hIcon=LoadIconW(cls.hInstance,MAKEINTRESOURCEW(201));RegisterClassW(&cls);
  window=CreateWindowExW(0,className.c_str(),L"Aide",WS_OVERLAPPEDWINDOW|WS_CLIPCHILDREN,CW_USEDEFAULT,CW_USEDEFAULT,720,540,nullptr,nullptr,cls.hInstance,this);if(!window)throw std::runtime_error("Desktop window unavailable");
  chrome.setDpi(GetDpiForWindow(window));icons();chrome.applyFrame(window);chrome.installCaption(window);
  MONITORINFO monitor{sizeof(monitor)};RECT outer{},client{};
  if(GetMonitorInfoW(MonitorFromWindow(window,MONITOR_DEFAULTTONEAREST),&monitor)&&GetWindowRect(window,&outer)&&GetClientRect(window,&client)){
   auto area=monitor.rcWork;
   DesktopSize work{int(area.right-area.left),int(area.bottom-area.top)};
   DesktopSize frame{int(outer.right-outer.left-client.right),int(outer.bottom-outer.top-client.bottom)+chrome.captionHeight()};
   auto size=initialFrame(work,frame,chrome.dpi);
   SetWindowPos(window,nullptr,area.left+(work.width-size.width)/2,area.top+(work.height-size.height)/2,
                size.width,size.height,SWP_NOZORDER|SWP_NOACTIVATE);
  }
  if(auto menu=GetSystemMenu(window,FALSE))AppendMenuW(menu,MF_STRING,0x1000,L"New tab\tCtrl+T");
  bar=CreateWindowExW(0,WC_TABCONTROLW,L"",WS_CHILD|WS_VISIBLE|WS_CLIPSIBLINGS|WS_CLIPCHILDREN|TCS_FIXEDWIDTH|TCS_BUTTONS|TCS_FLATBUTTONS,0,0,1200,chrome.height(),window,nullptr,cls.hInstance,nullptr);
  CreateWindowExW(0,L"BUTTON",L"New tab",WS_CHILD|WS_VISIBLE|BS_OWNERDRAW,1205,3,40,42,window,reinterpret_cast<HMENU>(101),cls.hInstance,nullptr);
  chrome.install(bar);resize();
  ShowWindow(window,SW_SHOW);UpdateWindow(window);
  appCapture.open(window,profile);
  try{computer.start();}catch(...){MessageBoxW(window,L"Aide computer control is unavailable. Check whether port 17778 is already in use.",L"Aide",MB_OK|MB_ICONWARNING);}
  loader=LoadLibraryExW(dll.c_str(),nullptr,LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|LOAD_LIBRARY_SEARCH_SYSTEM32);if(!loader)throw std::runtime_error("Verified WebView2 loader unavailable");
  using Create=HRESULT(STDAPICALLTYPE*)(PCWSTR,PCWSTR,ICoreWebView2EnvironmentOptions*,ICoreWebView2CreateCoreWebView2EnvironmentCompletedHandler*);
  auto create=reinterpret_cast<Create>(GetProcAddress(loader,"CreateCoreWebView2EnvironmentWithOptions"));if(!create)throw std::runtime_error("WebView2 loader API unavailable");
  auto ready=callback<ICoreWebView2CreateCoreWebView2EnvironmentCompletedHandler,HRESULT,ICoreWebView2Environment*>([this](HRESULT result,auto* value){if(FAILED(result)||!value){fail(L"Aide requires Microsoft Edge WebView2 Runtime. Install the official Runtime, then start Aide again.");return S_OK;}environment=Ptr<ICoreWebView2Environment>(value);add(entry);return S_OK;});
  checked(create(nullptr,(profile/L"WebView2").c_str(),nullptr,ready.get()),"Install Microsoft Edge WebView2 Runtime, then retry");
  ACCEL keys[]={{FVIRTKEY|FCONTROL,'T',101},{FVIRTKEY|FCONTROL,'W',102}};auto accel=CreateAcceleratorTableW(keys,2);MSG msg{};
  while(GetMessageW(&msg,nullptr,0,0)>0){
   if((msg.message==WM_SYSKEYDOWN||msg.message==WM_SYSKEYUP)&&msg.wParam==VK_MENU&&chrome.hoveredButton)
    chrome.invalidateCaption(window);
   // WebView2 has its own accelerator handler. Forward only native chrome keys.
   if(msg.message==WM_KEYDOWN&&(msg.wParam==VK_F11||(msg.wParam==VK_ESCAPE&&chrome.fullscreen))
      &&msg.hwnd&&GetParent(msg.hwnd)==window){
    const int id=GetDlgCtrlID(msg.hwnd);
    if(msg.hwnd==bar||id==101||(id>=Chrome::closeID&&id<=Chrome::fullscreenID)){
     SendMessageW(window,WM_KEYDOWN,msg.wParam,msg.lParam);
     continue;
    }
   }
   if(!TranslateAcceleratorW(window,accel,&msg)){TranslateMessage(&msg);DispatchMessageW(&msg);}
  }
  DestroyAcceleratorTable(accel);computer.stop();viewers.clear();for(auto& tab:tabs)if(tab->controller)tab->controller->Close();tabs.clear();environment=Ptr<ICoreWebView2Environment>();CoUninitialize();return 0;
 }
};
}
