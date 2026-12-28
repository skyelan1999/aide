#pragma once
// No token in command arguments, proxy requests, logs or the Compose file.
namespace aide_license {
inline fs::path userDirectory(){
 PWSTR path=nullptr;
 if(FAILED(SHGetKnownFolderPath(FOLDERID_RoamingAppData,KF_FLAG_CREATE,nullptr,&path)))
  throw std::runtime_error("Roaming application data unavailable");
 fs::path base(path);
 CoTaskMemFree(path);
 realPath(base/L"aide");
 return base/L"aide"/L"pp-offline-license";
}

inline bool ready(const fs::path& descriptor){
 try{
  if(!fs::is_regular_file(descriptor))return false;
  realPath(descriptor);
  auto meta=parseJson(read(descriptor,16384));
  auto url=meta.value("endpoint",""),token=meta.value("token","");
  std::smatch match;
  if(meta.value("schemaVersion",0)!=1||meta.value("protocol",0)!=1||meta.value("managedProtocol",0)!=1||
     !std::regex_match(url,match,std::regex(R"(http://127\.0\.0\.1:([1-9][0-9]{0,4}))"))||
     !std::regex_match(token,std::regex("[A-Za-z0-9_-]{64,128}")))return false;
  auto port=std::stoi(match[1].str());
  if(port>65535)return false;
  using aide_http::Internet;
  Internet session(WinHttpOpen(L"Aide license/1",WINHTTP_ACCESS_TYPE_NO_PROXY,nullptr,nullptr,0));
  if(!WinHttpSetTimeouts(session.value,1000,1000,1000,3000))return false;
  Internet server(WinHttpConnect(session.value,L"127.0.0.1",INTERNET_PORT(port),0));
  Internet request(WinHttpOpenRequest(server.value,L"POST",L"/v1/license/health",nullptr,nullptr,nullptr,0));
  DWORD disable=WINHTTP_DISABLE_REDIRECTS|WINHTTP_DISABLE_COOKIES;
  auto headers=wide("Content-Type: application/json\r\nAuthorization: Bearer "+token+"\r\n");
  char body[]="{}";
  if(!WinHttpSetOption(request.value,WINHTTP_OPTION_DISABLE_FEATURE,&disable,sizeof(disable))||
     !WinHttpSendRequest(request.value,headers.c_str(),DWORD(headers.size()),body,2,2,0)||
     !WinHttpReceiveResponse(request.value,nullptr))return false;
  DWORD status=0,length=sizeof(status);
  if(!WinHttpQueryHeaders(request.value,WINHTTP_QUERY_STATUS_CODE|WINHTTP_QUERY_FLAG_NUMBER,
                          nullptr,&status,&length,nullptr)||status!=200)return false;
  std::string raw;
  char buffer[1024];
  for(;;){
   DWORD count=0;
   if(!WinHttpReadData(request.value,buffer,sizeof(buffer),&count)||raw.size()+count>8192)return false;
   if(!count)break;
   raw.append(buffer,count);
  }
  auto reply=parseJson(raw);
  return reply.value("ok",false)&&reply.at("result").value("managedProtocol",0)==1;
 }catch(const std::exception&){return false;}
}

inline bool matchesRuntime(const fs::path& descriptor,const std::string& expected){
 try{
  realPath(descriptor);
  auto meta=parseJson(read(descriptor,16384));
  return meta.value("runtimeSHA256",std::string{})==expected;
 }catch(const std::exception&){return false;}
}
}
