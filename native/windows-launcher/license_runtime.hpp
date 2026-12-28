#pragma once
#include "license_runtime_state.hpp"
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

inline json connection(const fs::path& descriptor){
 if(!fs::is_regular_file(descriptor))return nullptr;
 realPath(descriptor);
 auto meta=parseJson(read(descriptor,16384));
 auto url=meta.value("endpoint",""),token=meta.value("token","");
 std::smatch match;
 if(meta.value("schemaVersion",0)!=1||meta.value("protocol",0)!=1||meta.value("managedProtocol",0)!=1||
    !std::regex_match(url,match,std::regex(R"(http://127\.0\.0\.1:([1-9][0-9]{0,4}))"))||
    !std::regex_match(token,std::regex("[A-Za-z0-9_-]{64,128}"))||std::stoi(match[1].str())>65535)return nullptr;
 return meta;
}

// Requests are limited to the authenticated loopback service in the descriptor.
inline json request(const json& meta,const wchar_t* path){
 auto url=meta.value("endpoint",""),token=meta.value("token","");
 std::smatch match;
 if(!std::regex_match(url,match,std::regex(R"(http://127\.0\.0\.1:([1-9][0-9]{0,4}))")))return nullptr;
 using aide_http::Internet;
 Internet session(WinHttpOpen(L"Aide license/1",WINHTTP_ACCESS_TYPE_NO_PROXY,nullptr,nullptr,0));
 if(!WinHttpSetTimeouts(session.value,1000,1000,1000,3000))return nullptr;
 Internet server(WinHttpConnect(session.value,L"127.0.0.1",INTERNET_PORT(std::stoi(match[1].str())),0));
 Internet req(WinHttpOpenRequest(server.value,L"POST",path,nullptr,WINHTTP_NO_REFERER,WINHTTP_DEFAULT_ACCEPT_TYPES,0));
 DWORD disable=WINHTTP_DISABLE_REDIRECTS|WINHTTP_DISABLE_COOKIES;
 auto headers=wide("Content-Type: application/json\r\nAuthorization: Bearer "+token+"\r\n");
 char body[]="{}";
 if(!WinHttpSetOption(req.value,WINHTTP_OPTION_DISABLE_FEATURE,&disable,sizeof(disable))||
    !WinHttpSendRequest(req.value,headers.c_str(),DWORD(headers.size()),body,2,2,0)||
    !WinHttpReceiveResponse(req.value,nullptr))return nullptr;
 DWORD status=0,length=sizeof(status);
 if(!WinHttpQueryHeaders(req.value,WINHTTP_QUERY_STATUS_CODE|WINHTTP_QUERY_FLAG_NUMBER,
                         nullptr,&status,&length,nullptr)||status!=200)return nullptr;
 std::string raw;
 char buffer[1024];
 for(;;){
  DWORD count=0;
  if(!WinHttpReadData(req.value,buffer,sizeof(buffer),&count)||raw.size()+count>8192)return nullptr;
  if(!count)break;
  raw.append(buffer,count);
 }
 return parseJson(raw);
}

inline RuntimeState inspect(const fs::path& descriptor,const std::string& expected){
 try{
  auto meta=connection(descriptor);
  if(meta.is_null())return RuntimeState::Unavailable;
  auto reply=request(meta,L"/v1/license/health");
  if(reply.is_null()||!reply.value("ok",false)||reply.at("result").value("managedProtocol",0)!=1)return RuntimeState::Unavailable;
  return classifyRuntime(expected,meta.value("runtimeSHA256",""),meta.value("retireProtocol",0));
 }catch(const std::exception&){return RuntimeState::Unavailable;}
}

inline bool retire(const fs::path& descriptor,const std::string& expected){
 try{
  auto meta=connection(descriptor);
  if(meta.is_null()||meta.value("retireProtocol",0)!=1||meta.value("runtimeSHA256","")==expected)return false;
  auto reply=request(meta,L"/v1/license/retire");
  return !reply.is_null()&&reply.value("ok",false);
 }catch(const std::exception&){return false;}
}
}
