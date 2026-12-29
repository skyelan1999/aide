#pragma once
#include <dwmapi.h>
#include <cmath>
namespace aide_desktop {
struct Chrome {
 COLORREF background=RGB(32,35,40),surface=RGB(36,40,46),selected=RGB(52,66,82),text=RGB(224,228,235),muted=RGB(164,173,185),line=RGB(55,60,68);
 HFONT font=nullptr;bool dark=true,highContrast=false,sizing=false;UINT dpi=96;int hovered=-1,hoveredClose=-1,closePressed=-1;HWND hoveredButton=nullptr;UINT appliedDpi=0;int lastWidth=-1,lastCount=-1,lastSelected=-2;
 // Use native BUTTON children so window actions retain accessible names,
 // keyboard focus and standard press/capture/cancel behaviour.
 enum : UINT { closeID=110, minimizeID, fullscreenID, exitFullscreenID };
 bool captionReady=false,fullscreen=false,active=false;
 HFONT captionFont=nullptr;
 int captionHeight()const{return captionReady&&!highContrast&&!fullscreen?px(32):0;}
 COLORREF captionBackground()const{return active?(dark?RGB(41,41,43):RGB(239,239,240)):(dark?RGB(30,30,30):RGB(255,255,255));}
 COLORREF captionText()const{
  if(!active)return dark?RGB(73,73,75):RGB(189,189,191);
  return dark?RGB(230,230,235):RGB(55,55,59);
 }
 Chrome(){setDpi(96);}
 ~Chrome(){if(captionFont)DeleteObject(captionFont);if(font)DeleteObject(font);}
 int px(int dip)const{return MulDiv(dip,int(dpi),96);}
 int height()const{return px(36);}
 void setDpi(UINT value){dpi=value>=72&&value<=768?value:96;auto title=CreateFontW(-px(14),0,0,0,FW_SEMIBOLD,FALSE,FALSE,FALSE,DEFAULT_CHARSET,OUT_DEFAULT_PRECIS,CLIP_DEFAULT_PRECIS,DEFAULT_QUALITY,DEFAULT_PITCH,L"Segoe UI");
  if(title){if(captionFont)DeleteObject(captionFont);captionFont=title;}
  auto next=CreateFontW(-px(12),0,0,0,FW_NORMAL,FALSE,FALSE,FALSE,DEFAULT_CHARSET,OUT_DEFAULT_PRECIS,CLIP_DEFAULT_PRECIS,DEFAULT_QUALITY,DEFAULT_PITCH,L"Segoe UI");if(next){auto previous=font;font=next;if(previous)DeleteObject(previous);}
 }
 static COLORREF color(const std::string& value){if(!std::regex_match(value,std::regex("#[0-9a-fA-F]{6}")))throw std::runtime_error("Invalid native appearance color");auto n=std::stoul(value.substr(1),nullptr,16);return RGB((n>>16)&255,(n>>8)&255,n&255);}
 static double luminance(COLORREF value){auto channel=[](int v){double s=v/255.0;return s<=.04045?s/12.92:std::pow((s+.055)/1.055,2.4);};return .2126*channel(GetRValue(value))+.7152*channel(GetGValue(value))+.0722*channel(GetBValue(value));}
 static double contrast(COLORREF a,COLORREF b){auto x=luminance(a),y=luminance(b);return (std::max(x,y)+.05)/(std::min(x,y)+.05);}
 static COLORREF readable(COLORREF ink,COLORREF bg,double ratio=4.5){if(contrast(ink,bg)>=ratio)return ink;return contrast(RGB(255,255,255),bg)>contrast(RGB(0,0,0),bg)?RGB(255,255,255):RGB(0,0,0);}
 // Native tabs follow the window appearance, independently of page selection
 // colors. Keep the same light/dark contrast and geometry as the GTK header.
 COLORREF rail()const{return highContrast?GetSysColor(COLOR_WINDOW):dark?RGB(37,37,40):RGB(233,233,235);}
 COLORREF tabFace(bool current)const{
  if(!current)return rail();
  return highContrast?GetSysColor(COLOR_HIGHLIGHT):dark?RGB(72,72,76):RGB(250,250,250);
 }
 COLORREF tabInk(bool current)const{
  if(highContrast)return GetSysColor(current?COLOR_HIGHLIGHTTEXT:COLOR_WINDOWTEXT);
  if(current)return dark?RGB(255,255,255):RGB(29,29,31);
  return dark?RGB(183,183,190):RGB(92,92,98);
 }
 static COLORREF blend(COLORREF base,COLORREF ink,int opacity){
  auto tint=[opacity](int a,int b){return (a*(100-opacity)+b*opacity+50)/100;};
  return RGB(tint(GetRValue(base),GetRValue(ink)),tint(GetGValue(base),GetGValue(ink)),tint(GetBValue(base),GetBValue(ink)));
 }
 COLORREF foreground()const{return highContrast?GetSysColor(COLOR_WINDOWTEXT):tabInk(true);}
 COLORREF separator()const{return highContrast?foreground():dark?RGB(66,66,69):RGB(216,216,220);}
 COLORREF controlFill(COLORREF base,bool pressed)const{
  return highContrast?GetSysColor(COLOR_HIGHLIGHT):blend(base,foreground(),pressed?19:12);
 }
 COLORREF controlInk(COLORREF base,bool emphasized)const{
  if(highContrast)return GetSysColor(emphasized?COLOR_HIGHLIGHTTEXT:COLOR_WINDOWTEXT);
  return readable(emphasized?foreground():tabInk(false),base,3.0);
 }
 bool closeVisible(HWND tabs,int index)const{
  return index>=0&&(highContrast||hovered==index||(GetFocus()==tabs&&TabCtrl_GetCurFocus(tabs)==index));
 }
 void apply(HWND window,HWND tabs,const json& data){
  if(!data.is_object()||data.size()!=7||!data.at("dark").is_boolean())throw std::runtime_error("Invalid native appearance");
  auto bg=color(data.at("background").get<std::string>()),s=color(data.at("surface").get<std::string>()),sel=color(data.at("selected").get<std::string>()),fg=color(data.at("text").get<std::string>()),m=color(data.at("muted").get<std::string>()),l=color(data.at("line").get<std::string>());
  background=bg;surface=s;selected=sel;text=fg;muted=m;line=l;dark=data.at("dark").get<bool>();applyFrame(window);RedrawWindow(window,nullptr,nullptr,RDW_INVALIDATE|RDW_ERASE|RDW_FRAME|RDW_UPDATENOW|RDW_ALLCHILDREN);
 }
 // Keep WS_CAPTION, WS_THICKFRAME and the native side/bottom insets for
 // resizing, DWM shadows, the system menu and drag-to-snap. Replace only
 // the top caption. A maximized HWND overhangs its monitor on all edges.
 static void clientArea(HWND window,WPARAM w,LPARAM l){
  auto rect=w?&reinterpret_cast<NCCALCSIZE_PARAMS*>(l)->rgrc[0]:reinterpret_cast<RECT*>(l);
  const RECT outer=*rect;
  DefWindowProcW(window,WM_NCCALCSIZE,w,l);
  const LONG inset=IsZoomed(window)?std::max(0L,outer.bottom-rect->bottom):0;
  rect->top=std::min(rect->bottom,outer.top+inset);
 }
 void applyFrame(HWND window){
  const int before=captionHeight();
  HIGHCONTRASTW hc{sizeof(hc)};
  highContrast=SystemParametersInfoW(SPI_GETHIGHCONTRAST,sizeof(hc),&hc,0)&&bool(hc.dwFlags&HCF_HIGHCONTRASTON);
  BOOL dim=dark&&!highContrast;
  DwmSetWindowAttribute(window,20,&dim,sizeof(dim));
  // DWMWA_WINDOW_CORNER_PREFERENCE / BORDER_COLOR on Windows 11.
  // Older builds keep their native frame shape and shadow.
  DWORD corner=highContrast?0:fullscreen?1:2;
  COLORREF border=highContrast?0xffffffffu:dark?RGB(71,71,75):RGB(211,211,215);
  DwmSetWindowAttribute(window,33,&corner,sizeof(corner));
  DwmSetWindowAttribute(window,34,&border,sizeof(border));
  if(before!=captionHeight())refreshFrame(window);
 }
 void refreshFrame(HWND window){
  MARGINS margins{0,0,captionHeight()?1:0,0};
  DwmExtendFrameIntoClientArea(window,&margins);
  SetWindowPos(window,nullptr,0,0,0,0,SWP_FRAMECHANGED|SWP_NOMOVE|SWP_NOSIZE|SWP_NOACTIVATE|SWP_NOZORDER);
 }
 void installCaption(HWND window){
  const wchar_t* names[]={L"关闭窗口 / Close",L"最小化 / Minimize",L"全屏 / Full screen (F11)"};
  for(UINT i=0;i<3;i++){
   HWND btn=CreateWindowExW(0,L"BUTTON",names[i],WS_CHILD|WS_TABSTOP|BS_OWNERDRAW,
                           0,0,0,0,window,reinterpret_cast<HMENU>(UINT_PTR(closeID+i)),GetModuleHandleW(nullptr),nullptr);
   if(!btn||!SetWindowSubclass(btn,buttonProcedure,1,reinterpret_cast<DWORD_PTR>(this)))return;
  }
  captionReady=true;
  refreshFrame(window);
 }
 void layoutCaption(HWND window)const{
  if(!captionReady)return;
  const int radius=px(10);
  for(int i=0;i<3;i++){
   HWND button=GetDlgItem(window,closeID+i);
   if(captionHeight())MoveWindow(button,px(16+23*i)-radius,px(16)-radius,2*radius,2*radius,TRUE);
   ShowWindow(button,captionHeight()?SW_SHOWNA:SW_HIDE);
  }
 }
 void invalidateCaption(HWND window)const{
  RECT r{};GetClientRect(window,&r);r.bottom=captionHeight();
  RedrawWindow(window,&r,nullptr,RDW_INVALIDATE|RDW_ALLCHILDREN);
 }
 void drawCaption(HWND window,HDC dc,RECT r)const{
  if(!captionHeight())return;
  r.bottom=captionHeight();
  auto base=captionBackground();
  fill(dc,r,base);
  fill(dc,RECT{0,r.bottom-1,r.right,r.bottom},dark?RGB(64,64,68):RGB(216,216,220));
  wchar_t title[512]{};GetWindowTextW(window,title,512);
  r.left=px(84);r.right-=px(12);
  if(r.right<=r.left)return;
  auto previous=SelectObject(dc,captionFont?captionFont:font);
  SetBkMode(dc,TRANSPARENT);SetTextColor(dc,captionText());
  DrawTextW(dc,title,-1,&r,DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS|DT_NOPREFIX);
  SelectObject(dc,previous);
 }
 void trafficLight(const DRAWITEMSTRUCT& item)const{
  const COLORREF colors[]={RGB(255,95,87),RGB(254,188,46),RGB(40,200,64)};
  const bool pressed=item.itemState&ODS_SELECTED;
  const bool hot=pressed||(active&&(item.itemState&ODS_FOCUS))||(hoveredButton&&GetDlgCtrlID(hoveredButton)>=closeID);
  const bool enabled=!(item.itemState&ODS_DISABLED)&&IsWindowEnabled(GetParent(item.hwndItem));
  auto base=captionBackground();
  auto flat=dark?RGB(67,67,69):RGB(239,239,241);
  auto color=enabled&&(active||hot)?colors[item.CtlID-closeID]:flat;
  if(pressed)color=blend(color,RGB(0,0,0),20);
  fill(item.hDC,item.rcItem,base);
  const int cx=item.rcItem.right/2,cy=item.rcItem.bottom/2,r=px(7);
  // Subpixel coverage keeps the little disks smooth at fractional DPI.
  const COLORREF edge=blend(color,RGB(0,0,0),14);
  for(int y=-r;y<r;y++)for(int x=-r;x<r;x++){
   double depth=r+.5-std::hypot(x+.5,y+.5);
   if(depth<=0)continue;
   auto ink=depth>=2?color:depth>=1?blend(edge,color,int(100*(depth-1))):blend(base,edge,int(100*depth));
   SetPixelV(item.hDC,cx+x,cy+y,ink);
  }
  if(hot&&enabled){
   const int d=px(3);
   auto pen=CreatePen(PS_SOLID,std::max(1,px(1)),blend(color,RGB(0,0,0),70));
   auto old=SelectObject(item.hDC,pen);
   auto stroke=[&](int x1,int y1,int x2,int y2){MoveToEx(item.hDC,cx+x1,cy+y1,nullptr);LineTo(item.hDC,cx+x2,cy+y2);};
   if(item.CtlID==closeID){stroke(-d,-d,d,d);stroke(-d,d-1,d,-d-1);}
   else if(item.CtlID==minimizeID)stroke(-d,0,d,0);
   else if(GetKeyState(VK_MENU)&0x8000){stroke(-d,0,d+1,0);stroke(0,-d,0,d+1);}
   else{
    // Two opposing filled triangles, with a clear diagonal between them.
    const int side=px(5),outer=px(4);
    const auto ink=RGB(12,93,32);
    for(int y=0;y<side;y++)for(int x=0;x<side-y;x++){
     SetPixelV(item.hDC,cx-outer+x,cy-outer+y,ink);
     SetPixelV(item.hDC,cx+outer-x-1,cy+outer-y-1,ink);
    }
   }
   SelectObject(item.hDC,old);DeleteObject(pen);
  }
  if(item.itemState&ODS_FOCUS)DrawFocusRect(item.hDC,&item.rcItem);
 }
 void railEdge(HDC dc,const RECT& bounds)const{
  fill(dc,RECT{bounds.left,bounds.bottom-1,bounds.right,bounds.bottom},separator());
 }
 RECT closeBounds(const RECT& tab)const{
  // Use the painted rail center. ComCtl32 may inset or expand the native
  // selection rectangle vertically, especially at fractional DPI.
  const int center=height()/2,half=px(10);
  const LONG left=tab.left+px(16)-half;
  return RECT{left,center-half,left+2*half,center+half};
 }
 void glyph(HDC dc,RECT box,COLORREF color,bool plus=false){
  auto pen=CreatePen(PS_SOLID,std::max(1,px(1)),color);
  auto old=SelectObject(dc,pen);int x=(box.left+box.right)/2,y=(box.top+box.bottom)/2,d=px(4);
  if(plus){MoveToEx(dc,x-d,y,nullptr);LineTo(dc,x+d+1,y);MoveToEx(dc,x,y-d,nullptr);LineTo(dc,x,y+d+1);}
  else{MoveToEx(dc,x-d,y-d,nullptr);LineTo(dc,x+d+1,y+d+1);MoveToEx(dc,x+d,y-d,nullptr);LineTo(dc,x-d-1,y+d+1);}
  SelectObject(dc,old);DeleteObject(pen);
 }
 static void fill(HDC dc,const RECT& r,COLORREF color){auto brush=CreateSolidBrush(color);FillRect(dc,&r,brush);DeleteObject(brush);}
 void rounded(HDC dc,RECT r,COLORREF color){auto brush=CreateSolidBrush(color);auto pen=CreatePen(PS_SOLID,1,color);auto oldBrush=SelectObject(dc,brush),oldPen=SelectObject(dc,pen);RoundRect(dc,r.left,r.top,r.right,r.bottom,px(16),px(16));SelectObject(dc,oldBrush);SelectObject(dc,oldPen);DeleteObject(brush);DeleteObject(pen);}
 void selectedTab(HDC dc,const RECT& tab,COLORREF color)const{
  // GDI RoundRect has jagged corners at 100% scale. Blend only the two
  // boundary pixels in each scan line of the four 12 DIP arcs.
  const int radius=std::min(px(12),int(std::min(tab.right-tab.left,tab.bottom-tab.top))/2);
  if(radius<=0)return;
  auto brush=CreateSolidBrush(color);
  RECT middle{tab.left,tab.top+radius,tab.right,tab.bottom-radius};
  FillRect(dc,&middle,brush);
  const auto base=rail();
  for(int y=0;y<radius;y++){
   const double dy=radius-y-.5,inset=radius-std::sqrt(radius*radius-dy*dy);
   const int skip=int(inset);
   const auto edge=blend(color,base,int((inset-skip)*100+.5));
   for(LONG row:{tab.top+y,tab.bottom-y-1}){
    RECT stripe{tab.left+skip,row,tab.right-skip,row+1};
    FillRect(dc,&stripe,brush);
    SetPixelV(dc,stripe.left,row,edge);SetPixelV(dc,stripe.right-1,row,edge);
   }
  }
  DeleteObject(brush);
 }
 void label(HDC dc,RECT r,const wchar_t* title,COLORREF color,UINT format){auto previous=SelectObject(dc,font);SetBkMode(dc,TRANSPARENT);SetTextColor(dc,color);DrawTextW(dc,title,-1,&r,format|DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS|DT_NOPREFIX);SelectObject(dc,previous);}
 void button(const DRAWITEMSTRUCT& item){
  if(item.CtlID>=closeID&&item.CtlID<=fullscreenID){trafficLight(item);return;}
  auto base=rail();fill(item.hDC,item.rcItem,base);
  RECT r=item.rcItem;InflateRect(&r,-px(2),-px(2));
  const bool pressed=(item.itemState&ODS_SELECTED)!=0,hot=pressed||hoveredButton==item.hwndItem;
  if(hot){base=controlFill(base,pressed);rounded(item.hDC,r,base);}
  glyph(item.hDC,r,controlInk(base,hot),item.CtlID==101);
  if(item.itemState&ODS_FOCUS)DrawFocusRect(item.hDC,&r);
 }
 static LRESULT CALLBACK buttonProcedure(HWND hwnd,UINT message,WPARAM w,LPARAM l,UINT_PTR,DWORD_PTR pointer){auto self=reinterpret_cast<Chrome*>(pointer);
  if(message==WM_ERASEBKGND)return TRUE;
  if(message==WM_PAINT){PAINTSTRUCT paint{};DRAWITEMSTRUCT item{};item.hDC=BeginPaint(hwnd,&paint);item.hwndItem=hwnd;item.CtlType=ODT_BUTTON;item.CtlID=GetDlgCtrlID(hwnd);GetClientRect(hwnd,&item.rcItem);if(GetFocus()==hwnd)item.itemState|=ODS_FOCUS;if(SendMessageW(hwnd,BM_GETSTATE,0,0)&BST_PUSHED)item.itemState|=ODS_SELECTED;self->button(item);EndPaint(hwnd,&paint);return 0;}
  if(message==WM_MOUSEMOVE){if(self->hoveredButton!=hwnd){self->hoveredButton=hwnd;InvalidateRect(hwnd,nullptr,FALSE);self->invalidateCaption(GetParent(hwnd));TRACKMOUSEEVENT track{sizeof(track),TME_LEAVE,hwnd,0};TrackMouseEvent(&track);}}else if(message==WM_MOUSELEAVE&&self->hoveredButton==hwnd){self->hoveredButton=nullptr;InvalidateRect(hwnd,nullptr,FALSE);self->invalidateCaption(GetParent(hwnd));}return DefSubclassProc(hwnd,message,w,l);
 }
 static LRESULT CALLBACK scrollerProcedure(HWND hwnd,UINT message,WPARAM w,LPARAM l,UINT_PTR,DWORD_PTR pointer){auto self=reinterpret_cast<Chrome*>(pointer);if(message==WM_ERASEBKGND)return TRUE;if(message==WM_PAINT){PAINTSTRUCT paint{};HDC dc=BeginPaint(hwnd,&paint);RECT r{};GetClientRect(hwnd,&r);fill(dc,r,self->rail());auto pen=CreatePen(PS_SOLID,std::max(1,self->px(1)),readable(self->foreground(),self->rail()));auto old=SelectObject(dc,pen);int mid=(r.top+r.bottom)/2,d=self->px(3);for(int direction:{-1,1}){int x=(direction<0?r.right/4:3*r.right/4);MoveToEx(dc,x-direction*d,mid-d,nullptr);LineTo(dc,x,mid);LineTo(dc,x-direction*d,mid+d);}SelectObject(dc,old);DeleteObject(pen);EndPaint(hwnd,&paint);return 0;}return DefSubclassProc(hwnd,message,w,l);}
 static HWND scroller(HWND tabs){for(auto child=GetWindow(tabs,GW_CHILD);child;child=GetWindow(child,GW_HWNDNEXT)){wchar_t name[64]{};GetClassNameW(child,name,64);if(IsWindowVisible(child)&&!_wcsicmp(name,UPDOWN_CLASSW))return child;}return nullptr;}
 static BOOL CALLBACK styleScroller(HWND hwnd,LPARAM pointer){wchar_t name[64]{};GetClassNameW(hwnd,name,64);if(!_wcsicmp(name,UPDOWN_CLASSW))SetWindowSubclass(hwnd,scrollerProcedure,2,DWORD_PTR(pointer));return TRUE;}
 static int tabAt(HWND hwnd,POINT point){
  RECT bounds{};GetClientRect(hwnd,&bounds);
  if(!PtInRect(&bounds,point))return -1;
  TCHITTESTINFO hit{};hit.pt=point;
  if(int index=TabCtrl_HitTest(hwnd,&hit);index>=0)return index;
  // Owner-painted controls may extend beyond the native text/image hit box.
  for(int i=0;i<TabCtrl_GetItemCount(hwnd);++i){
   RECT tab{};
   if(TabCtrl_GetItemRect(hwnd,i,&tab)&&PtInRect(&tab,point))return i;
  }
  return -1;
 }
 bool closeHit(HWND hwnd,int index,POINT point)const{RECT r{};if(index<0||!TabCtrl_GetItemRect(hwnd,index,&r))return false;auto hit=closeBounds(r);return PtInRect(&hit,point);}
 static LRESULT CALLBACK tabsProcedure(HWND hwnd,UINT message,WPARAM w,LPARAM l,UINT_PTR,DWORD_PTR pointer){
  auto self=reinterpret_cast<Chrome*>(pointer);
  if(message==WM_ERASEBKGND)return TRUE;
  POINT point{short(LOWORD(l)),short(HIWORD(l))};
  if(message==WM_NCHITTEST){
   ScreenToClient(hwnd,&point);
   // Native tabs/overflow keep input. Blank strip falls through to the frame.
   if(tabAt(hwnd,point)<0)return HTTRANSPARENT;
   return HTCLIENT;
  }
  if(message==WM_MOUSEMOVE){
   int index=tabAt(hwnd,point),close=self->closeHit(hwnd,index,point)?index:-1;
   if(index!=self->hovered||close!=self->hoveredClose){self->hovered=index;self->hoveredClose=close;InvalidateRect(hwnd,nullptr,FALSE);}
   TRACKMOUSEEVENT track{sizeof(track),TME_LEAVE,hwnd,0};TrackMouseEvent(&track);
  }
  if(message==WM_LBUTTONDOWN){
   int index=tabAt(hwnd,point);
   if(self->closeVisible(hwnd,index)&&self->closeHit(hwnd,index,point)){self->closePressed=index;SetCapture(hwnd);InvalidateRect(hwnd,nullptr,FALSE);return 0;}
  }
  if(message==WM_LBUTTONUP&&self->closePressed>=0){
   int pressed=self->closePressed;self->closePressed=-1;
   if(GetCapture()==hwnd)ReleaseCapture();
   int index=tabAt(hwnd,point);
   if(index==pressed&&self->closeHit(hwnd,index,point))SendMessageW(GetParent(hwnd),WM_APP+3,WPARAM(index),0);
   InvalidateRect(hwnd,nullptr,FALSE);return 0;
  }
  if(message==WM_MBUTTONUP){
   int index=tabAt(hwnd,point);
   if(index>=0)SendMessageW(GetParent(hwnd),WM_APP+3,WPARAM(index),0);
   return 0;
  }
  if(message==WM_CAPTURECHANGED){self->closePressed=-1;InvalidateRect(hwnd,nullptr,FALSE);}
  if(message==WM_MOUSELEAVE){self->hovered=self->hoveredClose=-1;InvalidateRect(hwnd,nullptr,FALSE);}
  if(message==WM_SETFOCUS||message==WM_KILLFOCUS)InvalidateRect(hwnd,nullptr,FALSE);
  if(message==WM_PAINT){PAINTSTRUCT paint{};HDC target=BeginPaint(hwnd,&paint);RECT bounds{};GetClientRect(hwnd,&bounds);HDC dc=CreateCompatibleDC(target);auto bitmap=CreateCompatibleBitmap(target,std::max(1L,bounds.right),std::max(1L,bounds.bottom));auto oldBitmap=SelectObject(dc,bitmap);fill(dc,bounds,self->rail());
   self->railEdge(dc,bounds);
   const int count=TabCtrl_GetItemCount(hwnd);
   for(int i=0;i<count;i++){
    RECT hit{};if(!TabCtrl_GetItemRect(hwnd,i,&hit))continue;
    RECT tab=hit;tab.top=self->px(4);tab.bottom=bounds.bottom-self->px(4);InflateRect(&tab,-self->px(2),0);
    RECT visible{};if(!IntersectRect(&visible,&tab,&bounds))continue;
    const bool active=i==TabCtrl_GetCurSel(hwnd),focus=GetFocus()==hwnd&&i==TabCtrl_GetCurFocus(hwnd);
    const auto bg=self->tabFace(active),ink=self->tabInk(active);
    if(active)self->selectedTab(dc,tab,bg);
    auto close=self->closeBounds(hit);
    if(self->closeVisible(hwnd,i)){
     bool onClose=i==self->hoveredClose,pressed=onClose&&i==self->closePressed;
     auto closeBg=onClose?self->controlFill(bg,pressed):bg;
     if(onClose)self->rounded(dc,close,closeBg);
     auto glyphInk=onClose?self->controlInk(closeBg,true):ink;
     self->glyph(dc,close,glyphInk);
    }
    wchar_t title[256]{};TCITEMW item{};item.mask=TCIF_TEXT;item.pszText=title;item.cchTextMax=256;
    TabCtrl_GetItem(hwnd,i,&item);
    // Reserve equal left/right space for the hidden close button without moving the title.
    int side=self->px(29);
    RECT label{tab.left+side,tab.top,tab.right-side,tab.bottom};
    self->label(dc,label,title,ink,DT_CENTER);
    if(focus){InflateRect(&tab,-self->px(3),-self->px(3));DrawFocusRect(dc,&tab);}
   }
   BitBlt(target,0,0,bounds.right,bounds.bottom,dc,0,0,SRCCOPY);SelectObject(dc,oldBitmap);DeleteObject(bitmap);DeleteDC(dc);EndPaint(hwnd,&paint);return 0;}
  return DefSubclassProc(hwnd,message,w,l);
 }
 void layout(HWND tabs,int width){
  if(!tabs||sizing)return;
  const int count=TabCtrl_GetItemCount(tabs),sel=TabCtrl_GetCurSel(tabs);
  const bool fontChanged=appliedDpi!=dpi;
  const bool geometryChanged=fontChanged||lastWidth!=width||lastCount!=count;
  const bool selectionChanged=lastSelected!=sel;
  // Native selection notifications can synchronously reenter Desktop::resize.
  sizing=true;
  appliedDpi=dpi;lastWidth=width;lastCount=count;lastSelected=sel;
  if(fontChanged)SendMessageW(tabs,WM_SETFONT,reinterpret_cast<WPARAM>(font),FALSE);
  if(geometryChanged){
   const int minimum=px(104),itemHeight=height()-px(6);
   int item=minimum,lo=minimum,hi=width/std::max(1,count);
   // ComCtl32 adds theme/DPI-dependent item spacing and edge padding. Fit
   // against actual native rectangles, not guessed decoration dimensions.
   while(count>0&&lo<=hi){
    const int probe=lo+(hi-lo)/2;
    TabCtrl_SetItemSize(tabs,probe,itemHeight);
    TabCtrl_SetCurFocus(tabs,-1);
    TabCtrl_SetCurFocus(tabs,0);
    RECT last{};
    if(!scroller(tabs)&&TabCtrl_GetItemRect(tabs,count-1,&last)&&last.right<=width){
     item=probe;lo=probe+1;
    }else hi=probe-1;
   }
   TabCtrl_SetItemSize(tabs,item,itemHeight);
  }
  // Below the minimum width, keep native overflow and reveal the selected tab.
  if((geometryChanged||selectionChanged)&&sel>=0){TabCtrl_SetCurFocus(tabs,sel?0:-1);TabCtrl_SetCurFocus(tabs,sel);}
  EnumChildWindows(tabs,styleScroller,reinterpret_cast<LPARAM>(this));InvalidateRect(tabs,nullptr,FALSE);
  sizing=false;
 }

 void install(HWND tabs){TabCtrl_SetPadding(tabs,0,0);SetWindowSubclass(tabs,tabsProcedure,1,reinterpret_cast<DWORD_PTR>(this));SetWindowSubclass(GetDlgItem(GetParent(tabs),101),buttonProcedure,1,reinterpret_cast<DWORD_PTR>(this));layout(tabs,1200);}
};
}
