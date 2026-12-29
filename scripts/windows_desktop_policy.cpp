#include "../native/windows-launcher/desktop_policy.hpp"
#include "../native/windows-launcher/modifier_gesture.hpp"
#include <cassert>
#include <cstdio>
int main(){using namespace aide_desktop;std::wstring origin=L"https://localhost:9999";
 // AppKit's content rect is independent of monitor scale and window chrome.
 for(int dpi:{96,120,144,192}){
  auto px=[dpi](int value){return (value*dpi+48)/96;};
  // Native side/bottom resize margins plus the custom 32 DIP caption.
  DesktopSize frame{2*px(8),px(8)+px(32)};
  auto wide=initialFrame({px(1920),px(1080)},frame,dpi);
  assert(wide.width-frame.width==px(1440)&&wide.height-frame.height==px(960));
  auto laptop=initialFrame({px(1440),px(900)},frame,dpi);
  assert(laptop.width-frame.width==px(1440)-px(60)&&laptop.height-frame.height==px(900)-px(70));
  auto small=initialFrame({px(640),px(480)},frame,dpi);
  assert(small.width==px(640)&&small.height==px(480));
 }
 assert(pageZoom(1,1)==1.1&&pageZoom(1,-1)==.9&&pageZoom(.5,-1)==.5);
 assert(pageZoom(2,1)==2&&pageZoom(1.9,0)==1);
 for(auto url:{L"https://localhost:9999/",L"https://localhost:9999/#pluginWorkbench=compare&workspace=local%7CC%3A%5Cdata%7C",L"blob:https://localhost:9999/id"})assert(local(url,origin));
 for(auto url:{L"https://localhost:9998/",L"https://localhost:9999.evil/",L"https://localhost.evil:9999/",L"https://user@localhost:9999/",L"http://localhost:9999/",L"file:///C:/secret",L"javascript:alert(1)",L"blob:blob:https://localhost:9999/id",L"https://localhost:9999/\n",L"https://localhost:9999/\\evil"})assert(!local(url,origin));
 assert(authRoot(origin+L"/",origin));for(auto path:{L"/#pluginWorkbench=compare",L"/?external=1",L"/plugin-workbench/owned",L"/#token=fixture",L"/#%70luginWorkbench=compare"})assert(!authRoot(origin+path,origin));
 for(auto path:{L"/starmap.html?channel=tab",L"/workbench-markdown/?id=1#edit"}){
  assert(appearancePage(origin+path,origin));
  assert(!workbenchRoot(origin+path,origin)&&!authRoot(origin+path,origin));
 }
 for(auto path:{L"/starmap.html/other",L"/workbench-markdown/extra",L"/?test=1",L"/starmap.html#x\n"})
  assert(!appearancePage(origin+path,origin));
 assert(!appearancePage(L"https://localhost:9998/starmap.html",origin));
 assert(workbenchRoot(origin+L"/#pluginWorkbench=terminal",origin));
 for(auto path:{L"/?test=1",L"/plugin-workbench/frame",L"/plugin-viewer/frame/window",L"/#x\n"})assert(!workbenchRoot(origin+path,origin));
 for(auto path:{L"/#pluginWorkbench=speech-acceptance&workspace=local%7C%7C",
               L"/#pluginWorkbench=terminal&workspace=local%7CC%3A%5Cdata%7C&selection=%7B%7D"})
  assert(speechWorkbenchRoot(origin+path,origin));
 for(auto path:{L"/",L"/#pluginWorkbench=terminal",L"/#pluginWorkbench=terminal&workspace=",
                L"/#pluginWorkbench=../x&workspace=local",L"/#pluginWorkbench=Terminal&workspace=local",
                L"/#pluginWorkbench=terminal&workspace=local&file=x",
                L"/#pluginWorkbench=terminal&workspace=local&selection=",
                L"/#pluginWorkbench=terminal&workspace=local&selection=x&file=x",
                L"/#pluginWorkbench=terminal&workspace=local#x",L"/?x=1#pluginWorkbench=terminal&workspace=local"})
  assert(!speechWorkbenchRoot(origin+path,origin));
 assert(!speechWorkbenchRoot(L"https://localhost:9998/#pluginWorkbench=terminal&workspace=local",origin));
 const auto viewer=L"/plugin-viewer/"+std::wstring(64,L'a')+L"/window";
 assert(terminalViewerPath(viewer));
 for(auto tail:{L"/",L"?x=1",L"#x",L"\n"})assert(!terminalViewerPath(viewer+tail));
 assert(!terminalViewerPath(origin+viewer));assert(!terminalViewerPath(L"/plugin-viewer/short/window"));
 assert(!terminalViewerPath(L"/plugin-viewer/"+std::wstring(64,L'A')+L"/window"));
 assert(!terminalViewerPath(L"/plugin-viewer/"+std::wstring(64,L'a')+L"/websockify"));
 assert(external(L"https://learn.microsoft.com/"));assert(external(L"mailto:example@example.test"));assert(!external(L"javascript:alert(1)"));assert(!external(L"file:///C:/secret"));assert(!external(L"https://user:secret@example.test/"));
 // The native hook supplies real keys, foreground identity and monotonic time.
 DoubleModifierGesture gesture;
 const auto key=[&](unsigned key,bool down,std::uint64_t time,std::uintptr_t window=1,bool other=false,bool target=true){
  return gesture.key(key,target,down,other,window,time);
 };
 const auto tap=[&](std::uint64_t down,std::uint64_t up,std::uintptr_t window=1,unsigned code=16){
  assert(!key(code,true,down,window));return key(code,false,up,window);
 };
 assert(!tap(100,150));
 assert(tap(200,250,1,17));  // A distinct, clean, second press.
 assert(!tap(300,350));      // A third press does not reuse the second.
 gesture.cancel();
 assert(!tap(100,501));      // Held for >400 ms.
 assert(!tap(520,530));
 gesture.cancel();
 assert(!tap(100,150));
 assert(!tap(930,951));      // The two releases are more than 800 ms apart.
 gesture.cancel();
 assert(!tap(100,150));
 assert(!tap(200,250,2));    // Not across separate foreground windows.
 gesture.cancel();
 assert(!tap(100,150));gesture.cancel(); // Mouse action or injected event.
 assert(!tap(200,250));
 gesture.cancel();
 assert(!tap(100,150));
 assert(!key(65,true,170,1,false,false)); // Typing in between taps.
 assert(!tap(200,250));
 gesture.cancel();
 assert(!tap(100,150));
 assert(!key(16,true,200,1,true)); // Chord already held.
 assert(!key(16,false,250,1,true));
 assert(!tap(300,350));
 gesture.cancel();
 assert(!key(16,true,100));assert(!key(16,true,130)); // Auto-repeat.
 assert(!key(16,false,150));assert(!tap(200,250));
 gesture.cancel();
 assert(!tap(100,150));
 assert(!key(16,true,200,0));assert(!key(16,false,250,0)); // No eligible foreground.
 assert(!tap(300,350));
 std::puts("PASS Windows desktop capture double-modifier gesture guards");
 std::puts("PASS desktop same-origin, native-auth frame URL, external-link guards; no Win32 execution claimed");
}
