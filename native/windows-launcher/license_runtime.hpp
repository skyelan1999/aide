#pragma once
#include "license_runtime_state.hpp"
#include <iphlpapi.h>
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
 DWORD disable=WINHTTP_DISABLE_REDIRECTS|WINHTTP_DISABLE_COOKIES|WINHTTP_DISABLE_KEEP_ALIVE;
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

// Resolve the *server* end of the authenticated loopback connection. Never
// select a process by name, PID file or a PID supplied by the descriptor.
struct Listener { DWORD pid=0; bool idle=true; };
inline Listener listener(const json& meta){
 auto url=meta.at("endpoint").get<std::string>();
 auto port=std::stoi(url.substr(url.rfind(':')+1));
 DWORD size=0;
 auto table=[&](void* dst){return GetExtendedTcpTable(dst,&size,FALSE,AF_INET,TCP_TABLE_OWNER_PID_ALL,0);};
 if(table(nullptr)!=ERROR_INSUFFICIENT_BUFFER||size<sizeof(DWORD)||size>16*1024*1024)return {};
 std::vector<BYTE> buffer(size);
 if(table(buffer.data())!=NO_ERROR)return {};
 auto rows=reinterpret_cast<const MIB_TCPTABLE_OWNER_PID*>(buffer.data());
 Listener found;
 for(DWORD i=0;i<rows->dwNumEntries;i++){
  const auto& row=rows->table[i];
  if(row.dwLocalAddr!=htonl(INADDR_LOOPBACK)||ntohs(u_short(row.dwLocalPort))!=port)continue;
  if(row.dwState==MIB_TCP_STATE_LISTEN){
   if(found.pid||!row.dwOwningPid)return {};
   found.pid=row.dwOwningPid;
  }else if(row.dwState!=MIB_TCP_STATE_TIME_WAIT&&row.dwState!=MIB_TCP_STATE_CLOSED)found.idle=false;
 }
 return found;
}

inline bool sameUser(HANDLE process){
 auto identity=[](HANDLE owner){
  Handle token;
  if(!OpenProcessToken(owner,TOKEN_QUERY,&token.h))throw std::runtime_error("License owner unavailable");
  DWORD n=0;
  GetTokenInformation(token.h,TokenUser,nullptr,0,&n);
  std::vector<BYTE> user(n);
  if(!n||!GetTokenInformation(token.h,TokenUser,user.data(),n,&n))throw std::runtime_error("License identity unavailable");
  return user;
 };
 auto caller=identity(GetCurrentProcess()),server=identity(process);
 return EqualSid(reinterpret_cast<TOKEN_USER*>(caller.data())->User.Sid,reinterpret_cast<TOKEN_USER*>(server.data())->User.Sid);
}

inline std::string ownedImage(const fs::path& root,HANDLE process,DWORD pid){
 DWORD caller=0,session=0,size=32768;
 std::wstring image(size,L'\0');
 if(!ProcessIdToSessionId(GetCurrentProcessId(),&caller)||!ProcessIdToSessionId(pid,&session)||
    caller!=session||!sameUser(process)||!QueryFullProcessImageNameW(process,0,image.data(),&size))return {};
 image.resize(size);
 auto dir=root/L".aide-data/license-runtime";
 realPath(dir);
 fs::path path(image);
 if(!fs::equivalent(path.parent_path(),dir))return {};
 realPath(path);
 std::smatch match;
 auto name=path.filename().u8string();
 if(!std::regex_match(name,match,std::regex("aide-license-runtime-windows-(amd64|arm64)-([0-9a-f]{64})\\.exe")))return {};
 auto actual=sha256(path);
 return actual==match[2].str()?actual:"";
}

inline bool retire(const fs::path& root,const fs::path& descriptor,const json& meta,bool backendStopped){
 auto pid=listener(meta).pid;
 auto protocol=meta.value("retireProtocol",0);
 if(!pid||(protocol!=0&&protocol!=1))return false;
 Handle process(OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION|SYNCHRONIZE|(protocol==0?PROCESS_TERMINATE:0),FALSE,pid));
 if(!process.valid())return false;
 auto actual=ownedImage(root,process.h,pid),claimed=meta.value("runtimeSHA256","");
 if(actual.empty()||connection(descriptor)!=meta||listener(meta).pid!=pid)return false;
 if(protocol==1){
  if(actual!=claimed||!request(meta,L"/v1/license/retire").value("ok",false))return false;
  return WaitForSingleObject(process.h,95000)==WAIT_OBJECT_0;
 }
 // The two pre-retire clients were started without a console and cannot
 // receive Ctrl+Break. Only migrate after stopping the owning backend.
 // Leave runtime.owner, managed marker and descriptor recovery to the client.
 auto lock=descriptor.parent_path().parent_path()/L"runtime.lock";
 realPath(lock);realPath(lock/L"managed");
 if(!backendStopped||legacyVersion(actual)==LegacyVersion::Unknown||!fs::is_directory(lock/L"managed"))return false;
 int consecutive=0;
 for(int i=0;i<24;i++){
  if(nativeInterrupted()||connection(descriptor)!=meta||listener(meta).pid!=pid)return false;
  auto health=request(meta,L"/v1/license/health");
  if(!health.value("ok",false)||health.at("result").value("managedProtocol",0)!=1)return false;
  auto business=health.at("result").value("business",json(nullptr));
  bool idle=business.is_object()&&!business.empty();
  for(const auto& q:business)idle=idle&&q.value("running",-1)==0&&q.value("waiting",-1)==0;
  Sleep(250);
  auto current=listener(meta);
  if(current.pid!=pid||WaitForSingleObject(process.h,0)!=WAIT_TIMEOUT)return false;
  if(!legacyIdle(actual,claimed,backendStopped,current.idle,health.at("result").contains("business"),idle)){
   consecutive=0;continue;
  }
  if(++consecutive==3){
   if(nativeInterrupted()||connection(descriptor)!=meta)return false;
   return TerminateProcess(process.h,0)&&WaitForSingleObject(process.h,10000)==WAIT_OBJECT_0;
  }
 }
 return false;
}
}
