#pragma once
#include <map>
namespace aide_desktop {
// A separate HWND with only the exact, ticketed viewer page. It has no
// desktop auth/automation injection, opener, tab bar, or arbitrary navigation.
class DesktopViewers {
 struct Viewer {
  HWND window=nullptr;
  std::wstring url;
  Ptr<ICoreWebView2Controller> controller;
  Ptr<ICoreWebView2> web;
 };
 std::map<unsigned,std::shared_ptr<Viewer>> views;
 unsigned nextId=0;
 static void resize(Viewer& view) {
  RECT bounds{};if(view.window&&view.controller&&GetClientRect(view.window,&bounds))view.controller->put_Bounds(bounds);
 }
 static LRESULT CALLBACK procedure(HWND hwnd,UINT message,WPARAM w,LPARAM l){
  if(message==WM_NCCREATE){
   auto view=static_cast<Viewer*>(reinterpret_cast<CREATESTRUCTW*>(l)->lpCreateParams);
   SetWindowLongPtrW(hwnd,GWLP_USERDATA,reinterpret_cast<LONG_PTR>(view));view->window=hwnd;
  }
  auto view=reinterpret_cast<Viewer*>(GetWindowLongPtrW(hwnd,GWLP_USERDATA));
  if(view&&message==WM_SIZE){resize(*view);return 0;}
  if(view&&message==WM_DPICHANGED){
   auto bounds=reinterpret_cast<RECT*>(l);SetWindowPos(hwnd,nullptr,bounds->left,bounds->top,bounds->right-bounds->left,bounds->bottom-bounds->top,SWP_NOZORDER|SWP_NOACTIVATE);return 0;
  }
  if(view&&message==WM_DESTROY){
   view->window=nullptr;
   if(view->controller)view->controller->Close();
   view->web={};view->controller={};
  }
  if(message==WM_NCDESTROY)SetWindowLongPtrW(hwnd,GWLP_USERDATA,0);
  return DefWindowProcW(hwnd,message,w,l);
 }
 static void configure(const std::shared_ptr<Viewer>& view,const std::vector<BYTE>& pin){
  Ptr<ICoreWebView2Settings> settings;
  checked(view->web->get_Settings(settings.put()),"Viewer settings unavailable");
  settings->put_AreDevToolsEnabled(FALSE);settings->put_AreHostObjectsAllowed(FALSE);
  settings->put_IsStatusBarEnabled(FALSE);settings->put_AreDefaultScriptDialogsEnabled(FALSE);
  settings->put_AreDefaultContextMenusEnabled(FALSE);
  EventRegistrationToken token{};
  const auto url=view->url;
  const std::weak_ptr<Viewer> weak=view;
  auto nav=callback<ICoreWebView2NavigationStartingEventHandler,ICoreWebView2*,ICoreWebView2NavigationStartingEventArgs*>([url](ICoreWebView2*,auto* args){
   LPWSTR raw=nullptr;args->get_Uri(&raw);if(takeString(raw)!=url)args->put_Cancel(TRUE);return S_OK;});
  checked(view->web->add_NavigationStarting(nav.get(),&token),"Viewer navigation guard unavailable");
  auto popup=callback<ICoreWebView2NewWindowRequestedEventHandler,ICoreWebView2*,ICoreWebView2NewWindowRequestedEventArgs*>([](ICoreWebView2*,auto* args){args->put_Handled(TRUE);return S_OK;});
  checked(view->web->add_NewWindowRequested(popup.get(),&token),"Viewer popup guard unavailable");
  auto permissions=callback<ICoreWebView2PermissionRequestedEventHandler,ICoreWebView2*,ICoreWebView2PermissionRequestedEventArgs*>([](ICoreWebView2*,auto* args){args->put_State(COREWEBVIEW2_PERMISSION_STATE_DENY);return S_OK;});
  checked(view->web->add_PermissionRequested(permissions.get(),&token),"Viewer permission guard unavailable");
  auto downloads=view->web.as<ICoreWebView2_4>();if(!downloads)throw std::runtime_error("Viewer download guard unavailable");
  auto download=callback<ICoreWebView2DownloadStartingEventHandler,ICoreWebView2*,ICoreWebView2DownloadStartingEventArgs*>([](ICoreWebView2*,auto* args){args->put_Cancel(TRUE);return S_OK;});
  checked(downloads->add_DownloadStarting(download.get(),&token),"Viewer download guard unavailable");
  const auto origin=url.substr(0,url.find(L"/plugin-viewer/"));
  auto security=view->web.as<ICoreWebView2_14>();if(!security)throw std::runtime_error("Viewer TLS pinning unavailable");
  auto cert=callback<ICoreWebView2ServerCertificateErrorDetectedEventHandler,ICoreWebView2*,ICoreWebView2ServerCertificateErrorDetectedEventArgs*>([origin,pin](ICoreWebView2*,auto* args){
   args->put_Action(COREWEBVIEW2_SERVER_CERTIFICATE_ERROR_ACTION_CANCEL);LPWSTR raw=nullptr;args->get_RequestUri(&raw);
   if(!local(takeString(raw),origin))return S_OK;
   Ptr<ICoreWebView2Certificate> leaf;if(FAILED(args->get_ServerCertificate(leaf.put()))||!leaf)return S_OK;
   LPWSTR pem=nullptr;if(FAILED(leaf->ToPemEncoding(&pem)))return S_OK;
   try{if(certificate(utf8(takeString(pem)))==pin)args->put_Action(COREWEBVIEW2_SERVER_CERTIFICATE_ERROR_ACTION_ALWAYS_ALLOW);}catch(...){}return S_OK;});
  checked(security->add_ServerCertificateErrorDetected(cert.get(),&token),"Viewer TLS pin event unavailable");
  auto close=callback<ICoreWebView2WebMessageReceivedEventHandler,ICoreWebView2*,ICoreWebView2WebMessageReceivedEventArgs*>([weak,url](ICoreWebView2*,auto* args){
   LPWSTR raw=nullptr;args->get_Source(&raw);if(takeString(raw)!=url)return S_OK;
   if(FAILED(args->TryGetWebMessageAsString(&raw))||takeString(raw)!=L"aide-viewer-close")return S_OK;
   if(auto current=weak.lock();current&&current->window)PostMessageW(current->window,WM_CLOSE,0,0);return S_OK;});
  checked(view->web->add_WebMessageReceived(close.get(),&token),"Viewer close unavailable");
 }
public:
 bool alive(unsigned id)const{auto i=views.find(id);return i!=views.end()&&i->second->window;}
 void close(unsigned id){auto i=views.find(id);if(i==views.end())return;auto view=i->second;if(view->window)DestroyWindow(view->window);views.erase(i);}
 void clear(){while(!views.empty())close(views.begin()->first);}
 void open(ICoreWebView2Environment* environment,HWND owner,const std::wstring& className,const std::wstring& origin,
           const std::wstring& path,const std::vector<BYTE>& pin,std::function<void(unsigned)> done){
  for(auto i=views.begin();i!=views.end();)if(!i->second->window)i=views.erase(i);else ++i;
  if(!environment||!terminalViewerPath(path)||views.size()>=16){done(0);return;}
  const auto viewerClass=className+L"_Graphics";
  const auto instance=GetModuleHandleW(nullptr);
  WNDCLASSW cls{};cls.lpfnWndProc=procedure;cls.hInstance=instance;cls.lpszClassName=viewerClass.c_str();
  cls.hCursor=LoadCursorW(nullptr,IDC_ARROW);cls.hIcon=LoadIconW(instance,MAKEINTRESOURCEW(201));
  if(!RegisterClassW(&cls)&&GetLastError()!=ERROR_CLASS_ALREADY_EXISTS){done(0);return;}
  auto view=std::make_shared<Viewer>();view->url=origin+path;
  RECT bounds{0,0,1280,800};MONITORINFO monitor{};monitor.cbSize=sizeof(monitor);
  if(GetMonitorInfoW(MonitorFromWindow(owner,MONITOR_DEFAULTTONEAREST),&monitor))bounds=monitor.rcWork;
  const auto width=std::min(1200,int(bounds.right-bounds.left)),height=std::min(850,int(bounds.bottom-bounds.top));
  auto hwnd=CreateWindowExW(WS_EX_APPWINDOW,viewerClass.c_str(),L"Aide · Terminal Graphics",WS_OVERLAPPEDWINDOW|WS_CLIPCHILDREN,
   bounds.left+(bounds.right-bounds.left-width)/2,bounds.top+(bounds.bottom-bounds.top-height)/2,width,height,nullptr,nullptr,instance,view.get());
  if(!hwnd){done(0);return;}
  const auto id=++nextId;views.emplace(id,view);
  auto ready=callback<ICoreWebView2CreateCoreWebView2ControllerCompletedHandler,HRESULT,ICoreWebView2Controller*>([this,view,id,pin,done](HRESULT result,auto* controller){
   if(!view->window||FAILED(result)||!controller){if(controller)controller->Close();close(id);done(0);return S_OK;}
   try{
    view->controller=Ptr<ICoreWebView2Controller>(controller);
    checked(controller->get_CoreWebView2(view->web.put()),"Viewer unavailable");configure(view,pin);
    auto installed=callback<ICoreWebView2AddScriptToExecuteOnDocumentCreatedCompletedHandler,HRESULT,LPCWSTR>([this,view,id,done](HRESULT added,LPCWSTR){
     if(!view->window||FAILED(added)||FAILED(view->web->Navigate(view->url.c_str()))){close(id);done(0);return S_OK;}
     resize(*view);view->controller->put_IsVisible(TRUE);ShowWindow(view->window,SW_SHOW);view->controller->MoveFocus(COREWEBVIEW2_MOVE_FOCUS_REASON_PROGRAMMATIC);done(id);return S_OK;});
    checked(view->web->AddScriptToExecuteOnDocumentCreated(LR"JS(if(window===top)addEventListener('click',e=>{if(e.isTrusted&&e.target instanceof Element&&e.target.closest('#viewer-close')){e.stopImmediatePropagation();chrome.webview.postMessage('aide-viewer-close');}},true);)JS",installed.get()),"Viewer close handler unavailable");
   }catch(...){close(id);done(0);}return S_OK;});
  if(FAILED(environment->CreateCoreWebView2Controller(hwnd,ready.get()))){close(id);done(0);}
 }
};
}
