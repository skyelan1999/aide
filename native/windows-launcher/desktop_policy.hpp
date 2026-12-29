#pragma once
#include <string>
#include <algorithm>
#include <cmath>
namespace aide_desktop {
// Like AppKit makeWindow(), size the content in logical points. Only Win32
// receives physical pixels, including the measured non-client frame.
struct DesktopSize { int width,height; };
inline DesktopSize initialFrame(DesktopSize work,DesktopSize frame,int dpi) {
 auto px=[dpi](int points){return (points*dpi+48)/96;};
 auto fit=[&](int available,int trim,int limit,int margin,int minimum){
  return std::min(available,std::max(px(minimum),std::min(px(limit),available-px(margin))+trim));
 };
 return {fit(work.width,frame.width,1440,60,720),fit(work.height,frame.height,960,70,540)};
}
inline double pageZoom(double current,int step){
 return step==0?1.0:std::clamp(std::round(current*10)+step,5.0,20.0)/10;
}
inline bool controls(const std::wstring& u) {
 return std::any_of(u.begin(),u.end(),[](wchar_t c){return c<32||c==127||c==L'\\';});
}
inline bool local(const std::wstring& u,const std::wstring& origin) {
 if(controls(u))return false;
 if(u.rfind(L"blob:",0)==0)return u.rfind(L"blob:blob:",0)!=0&&local(u.substr(5),origin);
 return u.rfind(origin+L"/",0)==0;
}
inline bool authRoot(const std::wstring& u,const std::wstring& origin) {return u==origin+L"/";}
inline bool terminalViewerPath(const std::wstring& path) {
 const std::wstring prefix=L"/plugin-viewer/",suffix=L"/window";
 if(path.size()!=prefix.size()+64+suffix.size()||path.rfind(prefix,0)!=0||path.substr(path.size()-suffix.size())!=suffix)return false;
 return std::all_of(path.begin()+prefix.size(),path.end()-suffix.size(),[](wchar_t c){return (c>=L'0'&&c<=L'9')||(c>=L'a'&&c<=L'f');});
}
inline bool workbenchRoot(const std::wstring& u,const std::wstring& origin) {
 return authRoot(u,origin)||(!controls(u)&&u.rfind(origin+L"/#",0)==0&&u.size()<=8192);
}
// These standalone Aide pages may set frame colours only.
inline bool appearancePage(const std::wstring& u,const std::wstring& origin) {
 if(u.size()>8192||controls(u)||u.rfind(origin+L"/",0)!=0)return false;
 const auto path=u.substr(origin.size(),u.find_first_of(L"?#",origin.size())-origin.size());
 return path==L"/workbench-markdown/"||path==L"/starmap.html";
}
// Plugin workbenches open as top-level popups with a canonical fragment.
// Only this route receives the speech bridge. Other native operations still
// require authRoot, and the speech operation requires explicit consent.
inline bool speechWorkbenchRoot(const std::wstring& u,const std::wstring& origin) {
 const auto prefix=origin+L"/#pluginWorkbench=";
 if(controls(u)||u.size()>8192||u.rfind(prefix,0)!=0||u.find(L'#',prefix.size())!=u.npos)return false;
 const auto end=u.find(L'&',prefix.size());
 if(end==u.npos||end==prefix.size()||end-prefix.size()>64||u.compare(end,11,L"&workspace=")!=0)return false;
 const auto alnum=[](wchar_t c){return (c>=L'a'&&c<=L'z')||(c>=L'0'&&c<=L'9');};
 if(!alnum(u[prefix.size()])||!std::all_of(u.begin()+prefix.size(),u.begin()+end,
    [&](wchar_t c){return alnum(c)||c==L'_'||c==L'-';}))return false;
 const auto workspace=end+11, next=u.find(L'&',workspace);
 if(workspace>=u.size()||next==workspace)return false;
 if(next==u.npos)return true;
 return u.compare(next,11,L"&selection=")==0&&next+11<u.size()&&u.find(L'&',next+1)==u.npos;
}
inline bool external(const std::wstring& u) {
 if(controls(u))return false;
 auto offset=u.rfind(L"https://",0)==0?8:u.rfind(L"http://",0)==0?7:0;
 if(!offset)return u.rfind(L"mailto:",0)==0;
 auto end=u.find_first_of(L"/?#",offset);auto authority=u.substr(offset,end-offset);
 return !authority.empty()&&authority.find(L'@')==authority.npos;
}
}
