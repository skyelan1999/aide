// Native chrome screenshot fixture. Compile once against each exact header.
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>
#include <commctrl.h>
#include <algorithm>
#include <filesystem>
#include <fstream>
#include <iostream>
#include <regex>
#include <string>
#include "../native/windows-launcher/third_party/json.hpp"
using json=nlohmann::json;
#include "desktop_chrome.hpp"
namespace fs=std::filesystem;
using aide_desktop::Chrome;
static Chrome chrome;
static HWND window=nullptr,bar=nullptr,plus=nullptr;
static HICON icon=nullptr;

static void layout(){
 if(!window||!bar||!plus)return;
 RECT r{};GetClientRect(window,&r);int button=chrome.px(28),gap=chrome.px(4),h=chrome.height();
#ifdef AIDE_VISUAL_BEFORE
 int available=std::max(0,int(r.right)-button-gap);
 MoveWindow(bar,0,0,available,h,TRUE);chrome.layout(bar,available);
 RECT last{};int x=available+gap;
 if(!Chrome::scroller(bar)&&TabCtrl_GetItemRect(bar,TabCtrl_GetItemCount(bar)-1,&last)&&last.right+gap+button<r.right)x=std::max(gap,int(last.right)+gap);
 MoveWindow(plus,x,chrome.px(2),button,button,TRUE);
#else
 const int title=chrome.captionHeight();
 chrome.layoutCaption(window);
 bool visible=TabCtrl_GetItemCount(bar)>1;
 ShowWindow(bar,visible?SW_SHOWNA:SW_HIDE);ShowWindow(plus,visible?SW_SHOWNA:SW_HIDE);
 int left=gap,available=std::max(0,int(r.right)-left-button-2*gap);
 MoveWindow(bar,left,title,available,h,TRUE);chrome.layout(bar,available);
 MoveWindow(plus,left+available+gap,title+(h-button)/2,button,button,TRUE);
#endif
 InvalidateRect(window,nullptr,FALSE);
}
static LRESULT CALLBACK procedure(HWND hwnd,UINT message,WPARAM w,LPARAM l){
#ifndef AIDE_VISUAL_BEFORE
 if(message==WM_NCCALCSIZE&&chrome.captionHeight()){Chrome::clientArea(hwnd,w,l);return 0;}
 if(message==WM_ACTIVATE){chrome.active=LOWORD(w)!=WA_INACTIVE;chrome.invalidateCaption(hwnd);}
#endif
 if(message==WM_SIZE){layout();return 0;}
 if(message==WM_DPICHANGED){chrome.setDpi(HIWORD(w));auto r=reinterpret_cast<RECT*>(l);SetWindowPos(hwnd,nullptr,r->left,r->top,r->right-r->left,r->bottom-r->top,SWP_NOZORDER|SWP_NOACTIVATE);layout();return 0;}
 if(message==WM_ERASEBKGND){RECT r{};GetClientRect(hwnd,&r);
#ifdef AIDE_VISUAL_BEFORE
  Chrome::fill(reinterpret_cast<HDC>(w),r,chrome.background);
#else
  Chrome::fill(reinterpret_cast<HDC>(w),r,chrome.rail());
#endif
  return 1;}
 if(message==WM_PAINT){PAINTSTRUCT p{};HDC dc=BeginPaint(hwnd,&p);
#ifdef AIDE_VISUAL_BEFORE
  Chrome::fill(dc,p.rcPaint,chrome.background);
#else
  Chrome::fill(dc,p.rcPaint,chrome.rail());RECT r{};GetClientRect(hwnd,&r);chrome.drawCaption(hwnd,dc,r);r.bottom=chrome.captionHeight()+chrome.height();if(TabCtrl_GetItemCount(bar)>1)chrome.railEdge(dc,r);
#endif
  EndPaint(hwnd,&p);return 0;}
 if(message==WM_DRAWITEM){auto item=reinterpret_cast<DRAWITEMSTRUCT*>(l);if(item->CtlType==ODT_BUTTON){chrome.button(*item);return TRUE;}}
 return DefWindowProcW(hwnd,message,w,l);
}
static void pump(){
 const auto until=GetTickCount64()+250;MSG msg{};
 while(GetTickCount64()<until){while(PeekMessageW(&msg,nullptr,0,0,PM_REMOVE)){TranslateMessage(&msg);DispatchMessageW(&msg);}Sleep(10);}
 DwmFlush();
}
static void capture(const fs::path& file){
 RECT r{};POINT client{};GetWindowRect(window,&r);ClientToScreen(window,&client);
 const int width=r.right-r.left;
 int height=client.y+chrome.height()+2-r.top;
#ifndef AIDE_VISUAL_BEFORE
 height+=chrome.captionHeight();
#endif
 if(width<=0||height<=0)throw std::runtime_error("Invalid capture bounds");
 HDC screen=GetDC(nullptr),dc=CreateCompatibleDC(screen);BITMAPINFO info{};
 info.bmiHeader.biSize=sizeof(BITMAPINFOHEADER);info.bmiHeader.biWidth=width;info.bmiHeader.biHeight=-height;
 info.bmiHeader.biPlanes=1;info.bmiHeader.biBitCount=32;info.bmiHeader.biCompression=BI_RGB;void* pixels=nullptr;
 HBITMAP bitmap=CreateDIBSection(screen,&info,DIB_RGB_COLORS,&pixels,nullptr,0);if(!screen||!dc||!bitmap||!pixels)throw std::runtime_error("Cannot allocate capture");
 auto old=SelectObject(dc,bitmap);BOOL ok=BitBlt(dc,0,0,width,height,screen,r.left,r.top,SRCCOPY|CAPTUREBLT);
 BITMAPFILEHEADER header{};header.bfType=0x4d42;header.bfOffBits=sizeof(header)+sizeof(BITMAPINFOHEADER);header.bfSize=header.bfOffBits+width*height*4;
 std::ofstream out(file,std::ios::binary);if(ok){out.write(reinterpret_cast<char*>(&header),sizeof(header));out.write(reinterpret_cast<char*>(&info.bmiHeader),sizeof(info.bmiHeader));out.write(static_cast<char*>(pixels),width*height*4);}out.close();
 SelectObject(dc,old);DeleteObject(bitmap);DeleteDC(dc);ReleaseDC(nullptr,screen);
 if(!ok||!out)throw std::runtime_error("Cannot write native screenshot");
}
int wmain(int argc,wchar_t** argv){
 try{
  if(argc!=3)return 2;
  SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2);
  INITCOMMONCONTROLSEX controls{sizeof(controls),ICC_TAB_CLASSES};InitCommonControlsEx(&controls);
  icon=static_cast<HICON>(LoadImageW(nullptr,argv[2],IMAGE_ICON,16,16,LR_LOADFROMFILE));
  if(!icon)throw std::runtime_error("Aide icon unavailable");
  WNDCLASSW cls{};cls.lpfnWndProc=procedure;cls.hInstance=GetModuleHandleW(nullptr);cls.lpszClassName=L"AideChromeVisualFixture";cls.hIcon=icon;RegisterClassW(&cls);
  window=CreateWindowExW(0,cls.lpszClassName,L"Aide · AI 开发工作台",WS_OVERLAPPEDWINDOW|WS_CLIPCHILDREN,0,0,700,300,nullptr,nullptr,cls.hInstance,nullptr);
  if(!window)throw std::runtime_error("Cannot create native fixture");
  bar=CreateWindowExW(0,WC_TABCONTROLW,L"",WS_CHILD|WS_VISIBLE|WS_CLIPSIBLINGS|WS_CLIPCHILDREN|TCS_FIXEDWIDTH|TCS_BUTTONS|TCS_FLATBUTTONS,0,0,600,32,window,nullptr,cls.hInstance,nullptr);
  plus=CreateWindowExW(0,L"BUTTON",L"New tab",WS_CHILD|WS_VISIBLE|BS_OWNERDRAW,0,0,28,28,window,reinterpret_cast<HMENU>(101),cls.hInstance,nullptr);
  if(!bar||!plus)throw std::runtime_error("Cannot create native controls");
#ifndef AIDE_VISUAL_BEFORE
  chrome.applyFrame(window);chrome.installCaption(window);
#endif
  chrome.install(bar);ShowWindow(window,SW_SHOW);SetForegroundWindow(window);
  RECT work{};SystemParametersInfoW(SPI_GETWORKAREA,0,&work,0);
  for(int dpi:{96,144,192})for(bool dark:{false,true})for(bool narrow:{false,true})for(int count:{1,4}){
   RECT pos{};int available=int(work.right-work.left)-32;
   int wide=std::min(MulDiv(900,dpi,96),available),width=narrow?std::min(MulDiv(400,dpi,96),wide*2/3):wide;
   int height=std::min(MulDiv(260,dpi,96),int(work.bottom-work.top)-32);
   pos.left=work.left+(work.right-work.left-width)/2;pos.top=work.top+(work.bottom-work.top-height)/2;pos.right=pos.left+width;pos.bottom=pos.top+height;
   SendMessageW(window,WM_DPICHANGED,MAKEWPARAM(dpi,dpi),reinterpret_cast<LPARAM>(&pos));
   json palette=dark?json{{"dark",true},{"background","#202328"},{"surface","#24282e"},{"selected","#344252"},{"text","#e0e4eb"},{"muted","#a4adb9"},{"line","#373c44"}}:
    json{{"dark",false},{"background","#f2f3f5"},{"surface","#f8f9fa"},{"selected","#e2e8f0"},{"text","#262a32"},{"muted","#626c7b"},{"line","#d8dee7"}};
   chrome.apply(window,bar,palette);TabCtrl_DeleteAllItems(bar);
   for(int i=0;i<count;i++){TCITEMW item{};item.mask=TCIF_TEXT;item.pszText=const_cast<wchar_t*>(i?L"项目终端 · Device Terminal":L"Aide · AI 开发工作台");TabCtrl_InsertItem(bar,i,&item);}
   TabCtrl_SetCurSel(bar,count>1?1:0);layout();RedrawWindow(window,nullptr,nullptr,RDW_INVALIDATE|RDW_ERASE|RDW_FRAME|RDW_ALLCHILDREN|RDW_UPDATENOW);pump();
#ifndef AIDE_VISUAL_BEFORE
   // Record left-side hover in wide views and idle overflow in narrow ones.
   // Do not move the runner's physical pointer or depend on its position.
   SendMessageW(bar,WM_MOUSELEAVE,0,0);
   if(count>1&&!narrow&&!Chrome::scroller(bar)){
    RECT selected{};TabCtrl_GetItemRect(bar,1,&selected);
    SendMessageW(bar,WM_MOUSEMOVE,0,MAKELPARAM(selected.left+chrome.px(16),chrome.height()/2));
    if(chrome.hoveredClose!=1)throw std::runtime_error("Selected tab did not target left close");
   }
   RedrawWindow(bar,nullptr,nullptr,RDW_INVALIDATE|RDW_UPDATENOW);DwmFlush();
#endif
   auto name=std::to_wstring(dpi)+L"-"+(dark?L"dark":L"light")+L"-"+(narrow?L"narrow":L"wide")+L"-"+std::to_wstring(count)+L".bmp";
   capture(fs::path(argv[1])/name);
  }
  DestroyWindow(window);DestroyIcon(icon);return 0;
 }catch(const std::exception& e){std::cerr<<e.what()<<'\n';return 1;}
}
