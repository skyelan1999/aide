#pragma once
#include <dwmapi.h>
#include <cmath>
namespace aide_desktop {
struct Chrome {
 COLORREF background=RGB(32,35,40),surface=RGB(36,40,46),selected=RGB(52,66,82),text=RGB(224,228,235),muted=RGB(164,173,185),line=RGB(55,60,68);
 HFONT font=nullptr,brandFont=nullptr;bool dark=true,highContrast=false,sizing=false;UINT dpi=96;int hovered=-1,hoveredClose=-1,closePressed=-1;HWND hoveredButton=nullptr;UINT appliedDpi=0;int lastWidth=-1,lastCount=-1,lastSelected=-2;
 Chrome(){setDpi(96);}
 ~Chrome(){if(font)DeleteObject(font);if(brandFont)DeleteObject(brandFont);}
 int px(int dip)const{return MulDiv(dip,int(dpi),96);}
 int height()const{return px(36);}
 int brandWidth(int width)const{return width>=px(480)?px(69):px(38);}
 void setDpi(UINT value){dpi=value>=72&&value<=768?value:96;auto next=CreateFontW(-MulDiv(9,int(dpi),72),0,0,0,FW_NORMAL,FALSE,FALSE,FALSE,DEFAULT_CHARSET,OUT_DEFAULT_PRECIS,CLIP_DEFAULT_PRECIS,DEFAULT_QUALITY,DEFAULT_PITCH,L"Segoe UI");if(next){auto previous=font;font=next;if(previous)DeleteObject(previous);}auto badge=CreateFontW(-MulDiv(9,int(dpi),72),0,0,0,FW_SEMIBOLD,FALSE,FALSE,FALSE,DEFAULT_CHARSET,OUT_DEFAULT_PRECIS,CLIP_DEFAULT_PRECIS,DEFAULT_QUALITY,DEFAULT_PITCH,L"Segoe UI");if(badge){if(brandFont)DeleteObject(brandFont);brandFont=badge;}}
 static COLORREF color(const std::string& value){if(!std::regex_match(value,std::regex("#[0-9a-fA-F]{6}")))throw std::runtime_error("Invalid native appearance color");auto n=std::stoul(value.substr(1),nullptr,16);return RGB((n>>16)&255,(n>>8)&255,n&255);}
 static double luminance(COLORREF value){auto channel=[](int v){double s=v/255.0;return s<=.04045?s/12.92:std::pow((s+.055)/1.055,2.4);};return .2126*channel(GetRValue(value))+.7152*channel(GetGValue(value))+.0722*channel(GetBValue(value));}
 static double contrast(COLORREF a,COLORREF b){auto x=luminance(a),y=luminance(b);return (std::max(x,y)+.05)/(std::min(x,y)+.05);}
 static COLORREF readable(COLORREF ink,COLORREF bg,double ratio=4.5){if(contrast(ink,bg)>=ratio)return ink;return contrast(RGB(255,255,255),bg)>contrast(RGB(0,0,0),bg)?RGB(255,255,255):RGB(0,0,0);}
 COLORREF rail()const{return highContrast?GetSysColor(COLOR_WINDOW):background;}
 static COLORREF blend(COLORREF base,COLORREF ink,int opacity){
  auto tint=[opacity](int a,int b){return (a*(100-opacity)+b*opacity+50)/100;};
  return RGB(tint(GetRValue(base),GetRValue(ink)),tint(GetGValue(base),GetGValue(ink)),tint(GetBValue(base),GetBValue(ink)));
 }
 COLORREF foreground()const{return highContrast?GetSysColor(COLOR_WINDOWTEXT):text;}
 COLORREF separator()const{return highContrast?foreground():blend(rail(),line,55);}
 COLORREF controlFill(COLORREF base,bool pressed)const{
  return highContrast?GetSysColor(COLOR_HIGHLIGHT):blend(base,foreground(),pressed?19:10);
 }
 COLORREF controlInk(COLORREF base,bool emphasized)const{
  if(highContrast)return GetSysColor(emphasized?COLOR_HIGHLIGHTTEXT:COLOR_WINDOWTEXT);
  return readable(emphasized?foreground():muted,base,3.0);
 }
 bool selectedMarker(int count)const{return count>1;}
 bool closeVisible(HWND tabs,int index)const{
  return index>=0&&(highContrast||hovered==index||(GetFocus()==tabs&&TabCtrl_GetCurFocus(tabs)==index));
 }
 void apply(HWND window,HWND tabs,const json& data){
  if(!data.is_object()||data.size()!=7||!data.at("dark").is_boolean())throw std::runtime_error("Invalid native appearance");
  auto bg=color(data.at("background").get<std::string>()),s=color(data.at("surface").get<std::string>()),sel=color(data.at("selected").get<std::string>()),fg=color(data.at("text").get<std::string>()),m=color(data.at("muted").get<std::string>()),l=color(data.at("line").get<std::string>());
  background=bg;surface=s;selected=sel;text=fg;muted=m;line=l;dark=data.at("dark").get<bool>();applyFrame(window);RedrawWindow(window,nullptr,nullptr,RDW_INVALIDATE|RDW_ERASE|RDW_FRAME|RDW_UPDATENOW|RDW_ALLCHILDREN);
 }
 // Let Windows retain its actual caption and resize frame, including Snap Layouts,
 // system-menu semantics and caption buttons. Unsupported DWM colors are optional.
 void applyFrame(HWND window){
  HIGHCONTRASTW hc{sizeof(hc)};
  highContrast=SystemParametersInfoW(SPI_GETHIGHCONTRAST,sizeof(hc),&hc,0)&&bool(hc.dwFlags&HCF_HIGHCONTRASTON);
  BOOL dim=dark&&!highContrast;
  DwmSetWindowAttribute(window,20,&dim,sizeof(dim));
  // DWMWA_CAPTION_COLOR and DWMWA_TEXT_COLOR (Windows 11), expressed as ABI
  // values so the vendored/older Windows headers can still build the launcher.
  constexpr DWORD captionColor=35,textColor=36;
  COLORREF caption=highContrast?0xffffffffu:background;
  COLORREF ink=highContrast?0xffffffffu:readable(text,background);
  DwmSetWindowAttribute(window,captionColor,&caption,sizeof(caption));
  DwmSetWindowAttribute(window,textColor,&ink,sizeof(ink));
 }
 void header(HDC dc,RECT bounds,HICON icon){
  const int width=int(bounds.right), left=brandWidth(width);
  if(icon)DrawIconEx(dc,px(11),(height()-px(16))/2,icon,px(16),px(16),0,nullptr,DI_NORMAL);
  if(left>=px(69)){
   RECT word{px(32),0,left-px(6),height()-px(1)};
   auto old=SelectObject(dc,brandFont?brandFont:font);
   SetBkMode(dc,TRANSPARENT);SetTextColor(dc,readable(foreground(),rail()));
   DrawTextW(dc,L"Aide",-1,&word,DT_SINGLELINE|DT_VCENTER|DT_NOPREFIX);
   SelectObject(dc,old);
  }
  railEdge(dc,bounds);
 }
 void railEdge(HDC dc,const RECT& bounds)const{
  fill(dc,RECT{bounds.left,bounds.bottom-1,bounds.right,bounds.bottom},separator());
 }
 RECT closeBounds(const RECT& tab)const{
  return RECT{tab.right-px(25),tab.top+px(3),tab.right-px(3),tab.bottom-px(3)};
 }
 void glyph(HDC dc,RECT box,COLORREF color,bool plus=false){
  auto pen=CreatePen(PS_SOLID,std::max(1,px(1)),color);
  auto old=SelectObject(dc,pen);int x=(box.left+box.right)/2,y=(box.top+box.bottom)/2,d=px(4);
  if(plus){MoveToEx(dc,x-d,y,nullptr);LineTo(dc,x+d+1,y);MoveToEx(dc,x,y-d,nullptr);LineTo(dc,x,y+d+1);}
  else{MoveToEx(dc,x-d,y-d,nullptr);LineTo(dc,x+d+1,y+d+1);MoveToEx(dc,x+d,y-d,nullptr);LineTo(dc,x-d-1,y+d+1);}
  SelectObject(dc,old);DeleteObject(pen);
 }
 static void fill(HDC dc,const RECT& r,COLORREF color){auto brush=CreateSolidBrush(color);FillRect(dc,&r,brush);DeleteObject(brush);}
 void rounded(HDC dc,RECT r,COLORREF color){auto brush=CreateSolidBrush(color);auto pen=CreatePen(PS_SOLID,1,color);auto oldBrush=SelectObject(dc,brush),oldPen=SelectObject(dc,pen);RoundRect(dc,r.left,r.top,r.right,r.bottom,px(6),px(6));SelectObject(dc,oldBrush);SelectObject(dc,oldPen);DeleteObject(brush);DeleteObject(pen);}
 void label(HDC dc,RECT r,const wchar_t* title,COLORREF color,UINT format,bool emphasis=false){auto previous=SelectObject(dc,emphasis&&brandFont?brandFont:font);SetBkMode(dc,TRANSPARENT);SetTextColor(dc,color);DrawTextW(dc,title,-1,&r,format|DT_SINGLELINE|DT_VCENTER|DT_END_ELLIPSIS|DT_NOPREFIX);SelectObject(dc,previous);}
 void button(const DRAWITEMSTRUCT& item){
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
  if(message==WM_MOUSEMOVE){if(self->hoveredButton!=hwnd){self->hoveredButton=hwnd;InvalidateRect(hwnd,nullptr,FALSE);TRACKMOUSEEVENT track{sizeof(track),TME_LEAVE,hwnd,0};TrackMouseEvent(&track);}}else if(message==WM_MOUSELEAVE){self->hoveredButton=nullptr;InvalidateRect(hwnd,nullptr,FALSE);}return DefSubclassProc(hwnd,message,w,l);
 }
 static LRESULT CALLBACK scrollerProcedure(HWND hwnd,UINT message,WPARAM w,LPARAM l,UINT_PTR,DWORD_PTR pointer){auto self=reinterpret_cast<Chrome*>(pointer);if(message==WM_ERASEBKGND)return TRUE;if(message==WM_PAINT){PAINTSTRUCT paint{};HDC dc=BeginPaint(hwnd,&paint);RECT r{};GetClientRect(hwnd,&r);fill(dc,r,self->rail());auto pen=CreatePen(PS_SOLID,std::max(1,self->px(1)),readable(self->foreground(),self->rail()));auto old=SelectObject(dc,pen);int mid=(r.top+r.bottom)/2,d=self->px(3);for(int direction:{-1,1}){int x=(direction<0?r.right/4:3*r.right/4);MoveToEx(dc,x-direction*d,mid-d,nullptr);LineTo(dc,x,mid);LineTo(dc,x-direction*d,mid+d);}SelectObject(dc,old);DeleteObject(pen);EndPaint(hwnd,&paint);return 0;}return DefSubclassProc(hwnd,message,w,l);}
 static HWND scroller(HWND tabs){for(auto child=GetWindow(tabs,GW_CHILD);child;child=GetWindow(child,GW_HWNDNEXT)){wchar_t name[64]{};GetClassNameW(child,name,64);if(IsWindowVisible(child)&&!_wcsicmp(name,UPDOWN_CLASSW))return child;}return nullptr;}
 static BOOL CALLBACK styleScroller(HWND hwnd,LPARAM pointer){wchar_t name[64]{};GetClassNameW(hwnd,name,64);if(!_wcsicmp(name,UPDOWN_CLASSW))SetWindowSubclass(hwnd,scrollerProcedure,2,DWORD_PTR(pointer));return TRUE;}
 static int tabAt(HWND hwnd,POINT point){
  TCHITTESTINFO hit{};hit.pt=point;
  if(int index=TabCtrl_HitTest(hwnd,&hit);index>=0)return index;
  // Owner-painted controls may extend beyond the native text/image hit box.
  RECT bounds{};GetClientRect(hwnd,&bounds);
  if(!PtInRect(&bounds,point))return -1;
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
    RECT tab=hit;tab.top=self->px(2);tab.bottom=bounds.bottom-self->px(2);InflateRect(&tab,-self->px(2),0);
    RECT visible{};if(!IntersectRect(&visible,&tab,&bounds))continue;
    const bool active=i==TabCtrl_GetCurSel(hwnd),focus=GetFocus()==hwnd&&i==TabCtrl_GetCurFocus(hwnd);
    const bool hcSelected=active&&count>1&&self->highContrast;
    const auto bg=hcSelected?GetSysColor(COLOR_HIGHLIGHT):self->rail();
    if(hcSelected)self->rounded(dc,tab,bg);
    auto ink=hcSelected?GetSysColor(COLOR_HIGHLIGHTTEXT):readable(active||self->highContrast?self->foreground():self->muted,bg);
    if(active&&self->selectedMarker(count)&&!self->highContrast){
     int mid=(tab.left+tab.right)/2;
     auto mark=readable(blend(self->rail(),self->foreground(),55),self->rail(),3.0);
     fill(dc,RECT{mid-self->px(10),tab.bottom-self->px(4),mid+self->px(10),tab.bottom-self->px(2)},mark);
    }
    auto close=self->closeBounds(hit);
    if(self->closeVisible(hwnd,i)){
     bool onClose=i==self->hoveredClose,pressed=onClose&&i==self->closePressed;
     auto closeBg=onClose?self->controlFill(bg,pressed):bg;
     if(onClose)self->rounded(dc,close,closeBg);
     auto glyphInk=hcSelected&&!onClose?ink:self->controlInk(closeBg,onClose);
     self->glyph(dc,close,glyphInk);
    }
    wchar_t title[256]{};TCITEMW item{};item.mask=TCIF_TEXT;item.pszText=title;item.cchTextMax=256;
    TabCtrl_GetItem(hwnd,i,&item);
    // Reserve equal left/right space for the hidden close button without moving the title.
    int side=self->px(count==1?10:29);
    RECT label{tab.left+side,tab.top,close.left-self->px(count==1?5:6),tab.bottom-(count>1?self->px(3):0)};
    self->label(dc,label,title,ink,count==1?DT_LEFT:DT_CENTER,active);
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
