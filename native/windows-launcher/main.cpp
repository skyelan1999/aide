// Native Windows lifecycle entry. No shell, PowerShell, or host Python runtime.
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <winsock2.h>
#include <windows.h>
#include <shellapi.h>
#include <shobjidl.h>
#include <shlobj.h>
#include <knownfolders.h>
#include <sddl.h>
#include <aclapi.h>
#include <bcrypt.h>
#include <ws2tcpip.h>
#include <filesystem>
#include <fstream>
#include <sstream>
#include <iostream>
#include <vector>
#include <map>
#include <regex>
#include <algorithm>
#include <chrono>
#include <ctime>
#include <thread>
#include <atomic>
#include <memory>
#include <stdexcept>
#include "third_party/json.hpp"
#include "embedded.hpp"
#include "archive.hpp"
#include "image.hpp"
#include "source_inputs.hpp"
#include "installation.hpp"
#include "host_state.hpp"
#include "release_sources.hpp"
using json=nlohmann::json;
namespace fs=std::filesystem;
using Args=std::vector<std::wstring>;
constexpr int kLanBridgeProtocolVersion=AIDE_LAN_BRIDGE_PROTOCOL_VERSION;
constexpr int kLanRemoteAccessProtocolVersion=AIDE_LAN_REMOTE_ACCESS_PROTOCOL_VERSION;
struct Handle {
 HANDLE h=INVALID_HANDLE_VALUE;
 Handle()=default; explicit Handle(HANDLE v):h(v){}
 ~Handle(){if(h && h!=INVALID_HANDLE_VALUE)CloseHandle(h);}
 Handle(const Handle&)=delete; Handle& operator=(const Handle&)=delete;
 bool valid()const{return h && h!=INVALID_HANDLE_VALUE;}
};
Handle desktopOwnership;
std::wstring wide(const std::string& s){
 if(s.empty())return {};
 int n=MultiByteToWideChar(CP_UTF8,MB_ERR_INVALID_CHARS,s.data(),int(s.size()),nullptr,0);
 if(!n)throw std::runtime_error("Invalid UTF-8 path or argument");
 std::wstring r(n,0);MultiByteToWideChar(CP_UTF8,MB_ERR_INVALID_CHARS,s.data(),int(s.size()),r.data(),n);return r;
}
std::string utf8(const std::wstring& s){
 if(s.empty())return {};
 int n=WideCharToMultiByte(CP_UTF8,WC_ERR_INVALID_CHARS,s.data(),int(s.size()),nullptr,0,nullptr,nullptr);
 if(!n)throw std::runtime_error("Invalid Unicode path");
 std::string r(n,0);WideCharToMultiByte(CP_UTF8,WC_ERR_INVALID_CHARS,s.data(),int(s.size()),r.data(),n,nullptr,nullptr);return r;
}
std::string trim(std::string s){auto b=s.find_first_not_of(" \r\n\t");return b==s.npos?"":s.substr(b,s.find_last_not_of(" \r\n\t")-b+1);}
json parseJson(const std::string& text){try{return json::parse(text);}catch(const json::exception&){throw std::runtime_error("Invalid JSON metadata; contents omitted to protect private configuration");}}
std::wstring env(const wchar_t* key){DWORD n=GetEnvironmentVariableW(key,nullptr,0);if(!n)return {};std::wstring v(n,0);GetEnvironmentVariableW(key,v.data(),n);v.resize(n-1);return v;}
void setenvw(const wchar_t* k,const std::wstring& v){if(!SetEnvironmentVariableW(k,v.c_str()))throw std::runtime_error("Cannot set launcher process environment");}
#include "build_proxy_windows.hpp"
#include "build_sources.hpp"
std::string read(const fs::path& p,size_t max=32*1024*1024){
 // Readers allow atomic rename of live status/journal files. CRT ifstream
 // sharing semantics can otherwise make a concurrent status read kill a writer.
 Handle file(CreateFileW(p.c_str(),GENERIC_READ,FILE_SHARE_READ|FILE_SHARE_WRITE|FILE_SHARE_DELETE,nullptr,OPEN_EXISTING,FILE_ATTRIBUTE_NORMAL,nullptr));if(!file.valid())throw std::runtime_error("Cannot read required launcher file");
 std::string s;char buffer[65536];while(true){DWORD n=0;if(!ReadFile(file.h,buffer,sizeof(buffer),&n,nullptr))throw std::runtime_error("Cannot read launcher metadata");if(!n)break;if(size_t(n)>max-s.size())throw std::runtime_error("Launcher metadata exceeds size limit");s.append(buffer,n);}
 if(s.compare(0,3,"\xef\xbb\xbf")==0)s.erase(0,3);return s;
}
void realPath(const fs::path& p){DWORD a=GetFileAttributesW(p.c_str());if(a!=INVALID_FILE_ATTRIBUTES && (a&FILE_ATTRIBUTE_REPARSE_POINT))throw std::runtime_error("Persistent launcher paths cannot be links or junctions");}
std::runtime_error winFailure(const char* message,DWORD error){return std::runtime_error(std::string(message)+" (Windows error "+std::to_string(error)+")");}
void moveState(const fs::path& from,const fs::path& to,DWORD flags,const char* message){
 auto until=GetTickCount64()+2000;unsigned delay=20;
 while(true){realPath(from);realPath(to);if(MoveFileExW(from.c_str(),to.c_str(),flags))return;DWORD error=GetLastError();
  if((error!=ERROR_SHARING_VIOLATION&&error!=ERROR_LOCK_VIOLATION&&error!=ERROR_ACCESS_DENIED&&error!=ERROR_USER_MAPPED_FILE))throw winFailure(message,error);
  auto now=GetTickCount64();if(now>=until)throw winFailure(message,error);
  Sleep(DWORD(std::min<ULONGLONG>(delay,until-now)));delay=std::min(200u,delay*2);
 }
}
void write(const fs::path& p,const std::string& s,bool replace=true){
 static std::atomic<unsigned> serial{0};realPath(p);fs::create_directories(p.parent_path());auto t=p;t+=L".native-"+std::to_wstring(GetCurrentProcessId())+L"-"+std::to_wstring(GetTickCount64())+L"-"+std::to_wstring(++serial);realPath(t);
 struct Cleanup{fs::path p;~Cleanup(){std::error_code error;fs::remove(p,error);}}cleanup{t};
 {Handle file(CreateFileW(t.c_str(),GENERIC_WRITE,0,nullptr,CREATE_NEW,FILE_ATTRIBUTE_NORMAL,nullptr));if(!file.valid())throw winFailure("Cannot create atomic launcher state",GetLastError());for(size_t offset=0;offset<s.size();){DWORD written=0,n=DWORD(std::min<size_t>(65536,s.size()-offset));if(!WriteFile(file.h,s.data()+offset,n,&written,nullptr))throw winFailure("Cannot save launcher state",GetLastError());if(written!=n)throw winFailure("Incomplete launcher state write",ERROR_WRITE_FAULT);offset+=n;}if(!FlushFileBuffers(file.h))throw winFailure("Cannot flush launcher state before commit",GetLastError());}
 moveState(t,p,(replace?MOVEFILE_REPLACE_EXISTING:0)|MOVEFILE_WRITE_THROUGH,"Cannot commit launcher state");
}

fs::path module(){std::wstring s(32768,0);DWORD n=GetModuleFileNameW(nullptr,s.data(),DWORD(s.size()));if(!n||n>=s.size())throw std::runtime_error("Cannot locate launcher executable");s.resize(n);return fs::path(s);}
std::wstring quote(const std::wstring& s){
 std::wstring r=L"\"";size_t slashes=0;
 for(wchar_t c:s){if(c==L'\\'){slashes++;continue;}if(c==L'\"'){r.append(slashes*2+1,L'\\');r+=c;}else{r.append(slashes,L'\\');r+=c;}slashes=0;}
 r.append(slashes*2,L'\\');return r+L'\"';
}
struct Result{DWORD code;std::string out,err;};
struct Startup {
 STARTUPINFOEXW info{};std::vector<BYTE> storage;std::vector<HANDLE> handles;
 Startup(HANDLE input,HANDLE output,HANDLE error){
  info.StartupInfo.cb=sizeof(info);info.StartupInfo.dwFlags=STARTF_USESTDHANDLES;
  info.StartupInfo.hStdInput=input;info.StartupInfo.hStdOutput=output;info.StartupInfo.hStdError=error;
  handles={input,output};if(error!=output)handles.push_back(error);
  SIZE_T size=0;InitializeProcThreadAttributeList(nullptr,1,0,&size);storage.resize(size);info.lpAttributeList=reinterpret_cast<LPPROC_THREAD_ATTRIBUTE_LIST>(storage.data());
  if(!InitializeProcThreadAttributeList(info.lpAttributeList,1,0,&size)||!UpdateProcThreadAttribute(info.lpAttributeList,0,PROC_THREAD_ATTRIBUTE_HANDLE_LIST,handles.data(),handles.size()*sizeof(HANDLE),nullptr,nullptr))throw std::runtime_error("Cannot restrict child process handle inheritance");
 }
 ~Startup(){DeleteProcThreadAttributeList(info.lpAttributeList);}
};
fs::path stateRoot;
fs::path nativeStopPath;
bool observeNativeStop=false;
bool nativeInterrupted(){return observeNativeStop&&!nativeStopPath.empty()&&GetFileAttributesW(nativeStopPath.c_str())!=INVALID_FILE_ATTRIBUTES;}
unsigned sequence=0;
#include "process_exit.hpp"
Result run(const fs::path& exe,const Args& args,DWORD timeout=120000){
 auto stem=L"process-"+std::to_wstring(GetCurrentProcessId())+L"-"+std::to_wstring(GetTickCount64())+L"-"+std::to_wstring(++sequence);
 auto out=stateRoot/(stem+L".out"),err=stateRoot/(stem+L".err");
 struct Cleanup{fs::path a,b;~Cleanup(){std::error_code error;fs::remove(a,error);fs::remove(b,error);}}cleanup{out,err};
 SECURITY_ATTRIBUTES sa{sizeof(sa),nullptr,TRUE};
 Handle o(CreateFileW(out.c_str(),GENERIC_WRITE,FILE_SHARE_READ|FILE_SHARE_WRITE|FILE_SHARE_DELETE,&sa,CREATE_NEW,FILE_ATTRIBUTE_TEMPORARY,nullptr));
 Handle e(CreateFileW(err.c_str(),GENERIC_WRITE,FILE_SHARE_READ|FILE_SHARE_WRITE|FILE_SHARE_DELETE,&sa,CREATE_NEW,FILE_ATTRIBUTE_TEMPORARY,nullptr));
 Handle input(CreateFileW(L"NUL",GENERIC_READ,FILE_SHARE_READ|FILE_SHARE_WRITE,&sa,OPEN_EXISTING,0,nullptr));
 if(!o.valid()||!e.valid()||!input.valid())throw std::runtime_error("Cannot capture native process output");
 std::wstring cmd=quote(exe.wstring());for(auto& a:args)cmd+=L" "+quote(a);
 Startup si(input.h,o.h,e.h);
 Handle job(CreateJobObjectW(nullptr,nullptr));JOBOBJECT_EXTENDED_LIMIT_INFORMATION limits{};limits.BasicLimitInformation.LimitFlags=JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE;
 if(!job.valid()||!SetInformationJobObject(job.h,JobObjectExtendedLimitInformation,&limits,sizeof(limits)))throw std::runtime_error("Cannot bound native process lifetime");
 PROCESS_INFORMATION pi{};
 if(!CreateProcessW(exe.c_str(),cmd.data(),nullptr,nullptr,TRUE,CREATE_SUSPENDED|CREATE_NO_WINDOW|EXTENDED_STARTUPINFO_PRESENT,nullptr,nullptr,&si.info.StartupInfo,&pi))throw std::runtime_error("Cannot execute required native program (Windows error "+std::to_string(GetLastError())+")");
 Handle process(pi.hProcess),thread(pi.hThread);
 if(!AssignProcessToJobObject(job.h,process.h)||ResumeThread(thread.h)==DWORD(-1)){DWORD error=GetLastError();TerminateProcess(process.h,125);if(WaitForSingleObject(process.h,5000)!=WAIT_OBJECT_0)throw aide_host::Unsafe("Unattached native child termination unconfirmed (Windows error "+std::to_string(error)+")");throw winFailure("Cannot supervise native child process",error);}
 DWORD waited=WAIT_TIMEOUT,code=1;auto deadline=GetTickCount64()+timeout;bool cancelled=false;
 while(true){auto now=GetTickCount64();if(now>=deadline)break;waited=WaitForSingleObject(process.h,DWORD(std::min<ULONGLONG>(250,deadline-now)));if(waited!=WAIT_TIMEOUT)break;if(nativeInterrupted()){cancelled=true;break;}}
 if(waited==WAIT_FAILED)throw aide_host::Unsafe("Cannot observe native child exit (Windows error "+std::to_string(GetLastError())+")");
 if(waited!=WAIT_OBJECT_0)code=124;else if(!GetExitCodeProcess(process.h,&code))throw aide_host::Unsafe("Cannot read native child exit (Windows error "+std::to_string(GetLastError())+")");
 terminateAndConfirm(job.h,{process.h},code);

 Result r{code,read(out),read(err)};if(cancelled)throw std::runtime_error("Native operation stopped by operator");return r;
}
DWORD spawn(const fs::path& exe,const Args& args,const fs::path& log){
 SECURITY_ATTRIBUTES sa{sizeof(sa),nullptr,TRUE};
 Handle output(CreateFileW(log.c_str(),FILE_APPEND_DATA,FILE_SHARE_READ|FILE_SHARE_WRITE|FILE_SHARE_DELETE,&sa,OPEN_ALWAYS,FILE_ATTRIBUTE_NORMAL,nullptr));
 Handle input(CreateFileW(L"NUL",GENERIC_READ,FILE_SHARE_READ|FILE_SHARE_WRITE,&sa,OPEN_EXISTING,0,nullptr));
 if(!output.valid()||!input.valid())throw std::runtime_error("Cannot open helper log");
 std::wstring cmd=quote(exe.wstring());for(auto& a:args)cmd+=L" "+quote(a);
 Startup si(input.h,output.h,output.h);
 PROCESS_INFORMATION pi{};if(!CreateProcessW(exe.c_str(),cmd.data(),nullptr,nullptr,TRUE,CREATE_NO_WINDOW|EXTENDED_STARTUPINFO_PRESENT,nullptr,nullptr,&si.info.StartupInfo,&pi))throw std::runtime_error("Cannot launch native background helper");
 CloseHandle(pi.hThread);CloseHandle(pi.hProcess);return pi.dwProcessId;
}
fs::path findExe(const std::wstring& name){std::wstring b(32768,0);DWORD n=SearchPathW(nullptr,name.c_str(),nullptr,DWORD(b.size()),b.data(),nullptr);if(n&&n<b.size()){b.resize(n);return fs::path(b);}return {};}
fs::path installedBrowser(){
 for(auto name:{L"msedge.exe",L"opera.exe",L"chrome.exe",L"firefox.exe"}){
  for(auto hive:{HKEY_CURRENT_USER,HKEY_LOCAL_MACHINE}){
   std::wstring key=L"Software\\Microsoft\\Windows\\CurrentVersion\\App Paths\\"+std::wstring(name);DWORD type=0,size=0;
   if(RegGetValueW(hive,key.c_str(),nullptr,RRF_RT_REG_SZ|RRF_RT_REG_EXPAND_SZ,&type,nullptr,&size)!=ERROR_SUCCESS)continue;
   std::wstring path(size/sizeof(wchar_t),0);if(RegGetValueW(hive,key.c_str(),nullptr,RRF_RT_REG_SZ|RRF_RT_REG_EXPAND_SZ,&type,path.data(),&size)!=ERROR_SUCCESS)continue;
   path.resize(wcslen(path.c_str()));if(path.size()>1&&path.front()==L'"'&&path.back()==L'"')path=path.substr(1,path.size()-2);if(fs::is_regular_file(fs::path(path)))return fs::path(path);
  }
 }
 for(auto path:{fs::path(env(L"LOCALAPPDATA"))/L"Programs/Opera/opera.exe",fs::path(env(L"ProgramFiles"))/L"Opera/opera.exe",fs::path(env(L"ProgramFiles(x86)"))/L"Microsoft/Edge/Application/msedge.exe",fs::path(env(L"ProgramFiles"))/L"Microsoft/Edge/Application/msedge.exe"})if(fs::is_regular_file(path))return path;
 return {};
}
std::string sha256(const fs::path& path){
 BCRYPT_ALG_HANDLE alg=nullptr;BCRYPT_HASH_HANDLE hash=nullptr;
 if(BCryptOpenAlgorithmProvider(&alg,BCRYPT_SHA256_ALGORITHM,nullptr,0)<0)throw std::runtime_error("SHA256 unavailable");
 if(BCryptCreateHash(alg,&hash,nullptr,0,nullptr,0,0)<0){BCryptCloseAlgorithmProvider(alg,0);throw std::runtime_error("SHA256 initialization failed");}
 std::ifstream f(path,std::ios::binary);char buf[65536];bool ok=bool(f);
 while(f.read(buf,sizeof(buf))||f.gcount()){if(BCryptHashData(hash,reinterpret_cast<PUCHAR>(buf),ULONG(f.gcount()),0)<0){ok=false;break;}}
 if(!f.eof())ok=false;unsigned char digest[32];if(BCryptFinishHash(hash,digest,32,0)<0)ok=false;BCryptDestroyHash(hash);BCryptCloseAlgorithmProvider(alg,0);
 if(!ok)throw std::runtime_error("Cannot hash file");const char* hex="0123456789abcdef";std::string result;for(auto c:digest){result+=hex[c>>4];result+=hex[c&15];}return result;
}
bool digest(const std::string& s){return std::regex_match(s,std::regex("[a-f0-9]{64}"));}
bool imageId(const std::string& s){return s.size()==71&&s.substr(0,7)=="sha256:"&&digest(s.substr(7));}
bool desktopTokenValid(const std::string& token){
 // Match the POSIX desktop session contract: never open an unauthenticated
 // workbench when the per-installation token is missing, truncated or malformed.
 return token.size()>=32&&token.size()<=4096&&std::all_of(token.begin(),token.end(),[](unsigned char c){return c>=0x21&&c<=0x7e;});
}
std::string sourceCommitIdentity(std::string commit,bool dirty,const std::string& source){
 // Do not collapse different uncommitted trees onto one build identity.
 if(dirty)commit+="-dirty."+source;
 return commit;
}
std::string loginLink(const std::string& base,const std::string& token){
 if(!desktopTokenValid(token))return base;
 const char* hex="0123456789ABCDEF";std::string encoded;
 for(unsigned char c:token){if((c>='a'&&c<='z')||(c>='A'&&c<='Z')||(c>='0'&&c<='9')||c=='-'||c=='_'||c=='.'||c=='~')encoded+=char(c);else{encoded+='%';encoded+=hex[c>>4];encoded+=hex[c&15];}}
 return base+"#token="+encoded;
}
std::map<std::string,std::string> dotenv(const fs::path& p){
 std::map<std::string,std::string> values;if(!fs::exists(p))return values;
 std::istringstream in(read(p));std::string line;while(std::getline(in,line)){line=trim(line);if(line.rfind("export ",0)==0)line=trim(line.substr(7));auto n=line.find('=');if(n==line.npos||line[0]=='#')continue;
 auto k=trim(line.substr(0,n)),v=trim(line.substr(n+1));if(v.size()>=2&&((v.front()=='"'&&v.back()=='"')||(v.front()=='\''&&v.back()=='\'')))v=v.substr(1,v.size()-2);values[k]=v;}return values;
}
void setting(const fs::path& root,const std::string& name,const std::string& value){
 auto file=root/L".env";std::string text=fs::exists(file)?read(file):"";std::regex re("(^|\\n)[ \\t]*(export[ \\t]+)?"+name+"[ \\t]*=[^\\r\\n]*");
 std::string result;size_t offset=0;bool found=false;for(std::sregex_iterator i(text.begin(),text.end(),re),end;i!=end;++i){auto& match=*i;result.append(text,offset,size_t(match.position())-offset);result+=match[1].str()+name+"="+value;offset=size_t(match.position()+match.length());found=true;}
 if(found){result+=text.substr(offset);text=std::move(result);}else text+=(text.empty()?"":"\r\n")+name+"="+value+"\r\n";write(file,text);
}
void privateDirectory(const fs::path& p){
 realPath(p);fs::create_directories(p);
 HANDLE raw=nullptr;if(!OpenProcessToken(GetCurrentProcess(),TOKEN_QUERY,&raw))throw std::runtime_error("Cannot identify current Windows user");Handle token(raw);
 DWORD n=0;GetTokenInformation(token.h,TokenUser,nullptr,0,&n);std::vector<BYTE> b(n);if(!GetTokenInformation(token.h,TokenUser,b.data(),n,&n))throw std::runtime_error("Cannot read Windows user SID");
 LPWSTR sid=nullptr;if(!ConvertSidToStringSidW(reinterpret_cast<TOKEN_USER*>(b.data())->User.Sid,&sid))throw std::runtime_error("Cannot format Windows user SID");std::wstring sddl=L"D:P(A;OICI;FA;;;"+std::wstring(sid)+L")";LocalFree(sid);
 PSECURITY_DESCRIPTOR sd=nullptr;if(!ConvertStringSecurityDescriptorToSecurityDescriptorW(sddl.c_str(),SDDL_REVISION_1,&sd,nullptr))throw std::runtime_error("Cannot create private data ACL");
 BOOL present=FALSE,def=FALSE;PACL acl=nullptr;GetSecurityDescriptorDacl(sd,&present,&acl,&def);
 DWORD code=SetNamedSecurityInfoW(const_cast<LPWSTR>(p.c_str()),SE_FILE_OBJECT,DACL_SECURITY_INFORMATION|PROTECTED_DACL_SECURITY_INFORMATION,nullptr,nullptr,acl,nullptr);LocalFree(sd);
 if(code!=ERROR_SUCCESS)throw std::runtime_error("Cannot protect launcher data ACL");
}
bool portFree(int port){SOCKET s=socket(AF_INET,SOCK_STREAM,IPPROTO_TCP);if(s==INVALID_SOCKET)return false;BOOL exclusive=TRUE;setsockopt(s,SOL_SOCKET,SO_EXCLUSIVEADDRUSE,reinterpret_cast<char*>(&exclusive),sizeof(exclusive));sockaddr_in a{};a.sin_family=AF_INET;a.sin_addr.s_addr=htonl(INADDR_LOOPBACK);a.sin_port=htons(USHORT(port));bool ok=bind(s,reinterpret_cast<sockaddr*>(&a),sizeof(a))==0;closesocket(s);return ok;}
std::string label(const json& m,const std::string& key){if(!m.contains("Config")||!m["Config"].contains("Labels")||!m["Config"]["Labels"].is_object())return {};return m["Config"]["Labels"].value(key,"");}
bool runtime(const json& m,const std::string& platform,bool allowSource=false){
 if(!m.is_object()||!imageId(m.value("Id",""))||m.value("Os","")+"/"+m.value("Architecture","")!=platform||!digest(label(m,"aide.srcsha")))return false;
 auto profile=label(m,"aide.runtime-profile"),cad=label(m,"aide.cad-runtime");
 if(profile=="source")return allowSource&&cad.empty();
 return cad=="8.0.1.1.0"||(profile=="slim"&&cad.empty());
}
#include "native_http.hpp"
#include "license_runtime.hpp"
#include "desktop.hpp"
class Launcher;
#include "build_cache_owner.hpp"
inline void nativePrepareBuiltActivation(Launcher& app);
class Launcher {
public:
 fs::path root,docker,composeExe;bool noBrowser=false,force=false,offline=false,deferHelpers=false,allowDesktop=true,reusedRunning=false,openExisting=false;std::string platform,image;std::map<std::string,std::string> settings;
 explicit Launcher(fs::path r):root(fs::absolute(r)){}
 void say(const std::string& s){std::cout<<s<<std::endl;std::ofstream f(stateRoot/L"launcher.log",std::ios::app);f<<s<<'\n';}
 Result d(Args a,DWORD timeout=120000){return run(docker,a,timeout);}
 std::string nativeRoot(){auto path=fs::weakly_canonical(root).wstring();if(!path.empty())CharLowerBuffW(path.data(),DWORD(path.size()));return utf8(path);}
 void cleanOwnedContainers(const std::string& operation={}){
  struct CleanupMode{bool previous;CleanupMode():previous(observeNativeStop){observeNativeStop=false;}~CleanupMode(){observeNativeStop=previous;}}cleanupMode;
  auto list=[&]{Args args={L"ps",L"-aq",L"--no-trunc",L"--filter",wide("label=aide.native.root="+nativeRoot())};if(!operation.empty())args.insert(args.end(),{L"--filter",wide("label=aide.native.operation="+operation)});auto result=d(args,15000);if(result.code)throw aide_host::Unsafe("Cannot confirm owned temporary container state");return trim(result.out);};
  std::istringstream ids(list());std::string id;while(ids>>id){if(!digest(id))throw aide_host::Unsafe("Invalid owned temporary container identity");auto response=d({L"inspect",wide(id),L"--format",L"{{json .}}"},15000);if(response.code){if(list().empty())return;throw aide_host::Unsafe("Cannot inspect owned temporary container");}auto value=parseJson(response.out);auto nonce=label(value,"aide.native.operation");if(!std::regex_match(nonce,std::regex("[a-f0-9]{32}"))||label(value,"aide.native.root")!=nativeRoot()||value.value("Name","")!="/aide-native-"+nonce)throw aide_host::Unsafe("Temporary container ownership mismatch; cleanup refused");
   d({L"stop",L"--time",L"5",wide(id)},15000);d({L"rm",L"--force",wide(id)},15000);}
  for(int i=0;i<30;i++){if(list().empty())return;Sleep(100);}throw aide_host::Unsafe("Owned temporary container exit is unconfirmed");
 }
 Result ownedRun(Args arguments,DWORD timeout){
  if(arguments.empty()||arguments[0]!=L"run")throw std::runtime_error("Invalid owned container request");std::array<unsigned char,16> bytes{};if(BCryptGenRandom(nullptr,bytes.data(),ULONG(bytes.size()),BCRYPT_USE_SYSTEM_PREFERRED_RNG)<0)throw std::runtime_error("Cannot identify owned temporary container");std::string nonce;const char* hex="0123456789abcdef";for(auto c:bytes){nonce+=hex[c>>4];nonce+=hex[c&15];}
  arguments.insert(arguments.begin()+1,{L"--name",wide("aide-native-"+nonce),L"--label",wide("aide.native.root="+nativeRoot()),L"--label",wide("aide.native.operation="+nonce)});
  try{auto result=d(arguments,timeout);cleanOwnedContainers(nonce);return result;}catch(const aide_host::Unsafe&){throw;}catch(...){cleanOwnedContainers(nonce);throw;}
 }
 Result compose(Args a,DWORD timeout=120000){if(!composeExe.empty())return run(composeExe,a,timeout);a.insert(a.begin(),L"compose");return d(std::move(a),timeout);}
 void required(const Result& r,const char* message){if(r.code)throw std::runtime_error(std::string(message)+" (exit "+std::to_string(r.code)+")");}
 void requiredBuild(const Result& r,const char* message){
  if(r.code){auto detail=aide_build_proxy::lower(r.out+"\n"+r.err);for(auto marker:{"oauth token","proxy","connectex","timeout","connection refused","network is unreachable","could not resolve","certificate"})if(detail.find(marker)!=detail.npos){say(aide_build_proxy::failureMessage());break;}}
  required(r,message);
 }
 json inspect(const std::string& ref){auto r=d({L"image",L"inspect",wide(ref),L"--format",L"{{json .}}"});return r.code?json():parseJson(r.out);}
 json config(){auto r=compose({L"config",L"--format",L"json"});required(r,"Cannot resolve Compose configuration");return parseJson(r.out);}
 std::string configured(const std::string& key){auto value=utf8(env(wide(key).c_str()));return value.empty()?settings[key]:value;}
 std::string computerBridgeToken(){
  auto value=configured("AIDE_COMPUTER_BRIDGE_TOKEN");if(value.size()<32){std::array<unsigned char,32> bytes{};if(BCryptGenRandom(nullptr,bytes.data(),ULONG(bytes.size()),BCRYPT_USE_SYSTEM_PREFERRED_RNG)<0)throw std::runtime_error("Cannot create computer bridge token");const char* digits="0123456789abcdef";value.clear();for(auto byte:bytes){value+=digits[byte>>4];value+=digits[byte&15];}setting(root,"AIDE_COMPUTER_BRIDGE_TOKEN",value);settings["AIDE_COMPUTER_BRIDGE_TOKEN"]=value;}
  setenvw(L"AIDE_COMPUTER_BRIDGE_TOKEN",wide(value));return value;
 }
 void defaults(const std::string& key,const fs::path& value){if(configured(key).empty()){
  auto literal=utf8(value.wstring());std::string escaped;for(char c:literal){escaped+=c;if(c=='$')escaped+='$';}
  setting(root,key,json(escaped).dump());settings[key]=literal;
 }}
 void restore(bool requireDocker=true){
  setenvw(L"AIDE_WINDOWS_LAUNCHER_MODE",L"native");
  setenvw(L"AIDE_NATIVE_LAUNCHER_EXE",module().wstring());
  privateDirectory(root/L".aide-data");stateRoot=root/L".aide-data"/L"native";privateDirectory(stateRoot);
  for(auto relative:{L".env",L".aide-image",L".aide-data/launcher.env",L".aide-data/image",L".aide-data/compose-project",L".aide-data/storage"})realPath(root/relative);
  if(!fs::exists(root/L".env")&&fs::exists(root/L".aide-data/launcher.env"))write(root/L".env",read(root/L".aide-data/launcher.env"));
  if(!fs::exists(root/L".aide-image")&&fs::exists(root/L".aide-data/image"))write(root/L".aide-image",read(root/L".aide-data/image"));
  settings=dotenv(root/L".env");bool sourceCheckout=sourcePackage();offline=fs::exists(root/L".aide-image")&&!sourceCheckout;setenvw(L"AIDE_INSTALLATION_KIND",sourceCheckout?L"source":L"release");

  if(offline){std::istringstream marker(read(root/L".aide-image"));std::string ref;marker>>ref;if(!ref.empty())setenvw(L"AIDE_IMAGE",wide(ref));}
  else if(configured("AIDE_IMAGE").empty())setenvw(L"AIDE_IMAGE",L"aide:local");
  if(!fs::exists(root/L"compose.yaml"))write(root/L"compose.yaml",embedded_compose);
  if(configured("COMPOSE_PROJECT_NAME").empty()&&fs::exists(root/L".aide-data/compose-project"))setenvw(L"COMPOSE_PROJECT_NAME",wide(trim(read(root/L".aide-data/compose-project"))));
  if(env(L"COMPOSE_FILE").empty())setenvw(L"COMPOSE_FILE",L"compose.yaml");
  if(env(L"HOME").empty())setenvw(L"HOME",env(L"USERPROFILE"));
  bool source=fs::exists(root/L"go.mod");defaults("AIDE_WORKSPACE",source?root:root/L"workspace");defaults("AIDE_CONTEXT",source?root.parent_path()/L"Harness":root/L"context");
  defaults("AIDE_LOCAL_ROOT",fs::path(env(L"USERPROFILE")).root_path());
  fs::current_path(root);
  docker=findExe(L"docker.exe");if(docker.empty())docker=fs::path(env(L"ProgramFiles"))/L"Docker/Docker/resources/bin/docker.exe";
  if(requireDocker&&!fs::exists(docker))throw std::runtime_error("Install Docker Desktop before starting Aide");
  setenvw(L"DOCKER_BUILDKIT",L"1");setenvw(L"BUILDKIT_PROGRESS",L"plain");setenvw(L"COMPOSE_PROGRESS",L"plain");
 }
 void projectIdentity(){
  if(!configured("COMPOSE_PROJECT_NAME").empty())return;
  auto found=d({L"ps",L"-aq",L"--no-trunc",L"--filter",L"label=com.docker.compose.service=aide"});required(found,"Cannot inspect prior installation identity");
  std::istringstream ids(found.out);std::string id,project;int count=0;
  while(ids>>id){if(!digest(id))throw std::runtime_error("Invalid legacy container identity");auto result=d({L"inspect",wide(id),L"--format",L"{{json .Config.Labels}}"});required(result,"Cannot inspect legacy project labels");auto labels=parseJson(result.out);if(aide_image::field(labels,"com.docker.compose.oneoff")=="True"||aide_image::field(labels,"com.docker.compose.oneoff")=="true")continue;
   if(!aide_installation::owns(root,aide_image::field(labels,"com.docker.compose.project.working_dir")))continue;project=aide_image::field(labels,"com.docker.compose.project");count++;}
  if(count>1)throw std::runtime_error("Multiple legacy owners require an explicit Compose project");
  // Orphaned global volumes do not prove that this new root owns them. An
  // explicit --project / COMPOSE_PROJECT_NAME can select an intended migration.
  if(project.empty()){auto identity=fs::weakly_canonical(root).wstring();if(!identity.empty())CharLowerBuffW(identity.data(),DWORD(identity.size()));auto file=stateRoot/L"root-identity";write(file,utf8(identity));project="aide-native-"+sha256(file).substr(0,16);}
  if(!std::regex_match(project,std::regex("[a-z0-9][a-z0-9_-]*")))throw std::runtime_error("Invalid recovered Compose project identity");setenvw(L"COMPOSE_PROJECT_NAME",wide(project));
 }
 void disk(bool building=false){
  uint64_t minimum=uint64_t(building?20:10)*1024*1024*1024;
  for(auto path:{root,fs::path(env(L"SystemRoot")),fs::path(env(L"LOCALAPPDATA"))})if(!path.empty()){
   auto drive=fs::absolute(path).root_path().wstring();if(drive.rfind(L"\\\\",0)==0)throw std::runtime_error("Native disk budget requires a local installation drive");ULARGE_INTEGER available{};
   if(!GetDiskFreeSpaceExW(drive.c_str(),&available,nullptr,nullptr)||available.QuadPart<minimum)throw std::runtime_error(building?"Native source build needs 20 GiB free on installation/system/profile drives":"Native startup needs 10 GiB free on installation/system/profile drives");}
 }
 void engine(bool startDesktop=true){
  auto info=d({L"info",L"--format",L"{{json .}}"},15000);
  if(info.code&&!startDesktop)throw std::runtime_error("Docker engine is unavailable; background worker will retry without opening Desktop");
  if(info.code){auto desktop=fs::path(env(L"ProgramFiles"))/L"Docker/Docker/Docker Desktop.exe";if(fs::exists(desktop)){say("Starting Docker Desktop...");spawn(desktop,{},stateRoot/L"docker-desktop.log");}
   for(int i=0;i<60&&info.code;i++){Sleep(1000);info=d({L"info",L"--format",L"{{json .}}"},5000);}}
  required(info,"Docker engine is not ready");auto data=parseJson(info.out);platform=data.value("OSType","")+"/"+data.value("Architecture","");
  if(platform=="linux/x86_64")platform="linux/amd64";if(platform=="linux/aarch64")platform="linux/arm64";
  if(platform!="linux/amd64"&&platform!="linux/arm64")throw std::runtime_error("Aide requires a Linux Docker engine (amd64/arm64)");
  auto memory=data.value("MemTotal",uint64_t(0)),cpus=data.value("NCPU",uint64_t(0));
  if(memory<uint64_t(4)*1024*1024*1024)throw std::runtime_error("Docker requires at least 4 GiB memory; 6 GiB is recommended with native CAD");
  if(!cpus)throw std::runtime_error("Docker returned an invalid CPU resource report");
  say("Docker budget: "+std::to_string(memory/1048576)+" MiB / "+std::to_string(cpus)+" CPUs; AIDE caps: app 6 GiB + CAD 4 GiB, 2 CPUs each; rotating logs 3 x 10 MiB per service.");
  if(memory>uint64_t(8)*1024*1024*1024||cpus>4)say("AIDE: Docker global allocation is high. On a 16 GiB host use about 6 GiB / 4 CPUs; global settings were not changed.");
  if(compose({L"version"}).code){
   for(auto path:{fs::path(env(L"ProgramFiles"))/L"Docker/cli-plugins/docker-compose.exe",fs::path(env(L"USERPROFILE"))/L".docker/cli-plugins/docker-compose.exe",fs::path(env(L"ProgramData"))/L"Docker/cli-plugins/docker-compose.exe",findExe(L"docker-compose.exe")})if(!path.empty()&&fs::is_regular_file(path)&&!run(path,{L"version"}).code){composeExe=path;break;}
   if(composeExe.empty())throw std::runtime_error("Docker Compose is unavailable; install Docker Desktop with its Compose plugin");
  }
  projectIdentity();
  // An explicit/stored project must still belong to this root. A fresh exe
  // must never stop/adopt another installation that happens to use "aide".
  auto project=config().value("name","");if(!std::regex_match(project,std::regex("[a-z0-9][a-z0-9_-]*")))throw std::runtime_error("Invalid Compose project identity");
  auto owners=d({L"ps",L"-aq",L"--no-trunc",L"--filter",wide("label=com.docker.compose.project="+project)});required(owners,"Cannot inspect Compose project ownership");
  std::istringstream ids(owners.out);std::string id;while(ids>>id){
   if(!digest(id))throw std::runtime_error("Invalid project container identity");
   auto record=d({L"inspect",wide(id),L"--format",L"{{json .Config.Labels}}"});required(record,"Cannot inspect project container owner");
   auto labels=parseJson(record.out);if(!aide_installation::owns(root,aide_image::field(labels,"com.docker.compose.project.working_dir")))throw std::runtime_error("Compose project belongs to another or unknown installation; refusing action");
  }
  auto resolved=config();for(auto& volume:resolved["services"]["aide"]["volumes"]){auto target=volume.value("target","");if(volume.value("type","")=="bind"&&(target=="/workspace"||target=="/context"||target=="/local")){auto source=aide_host::composeLiteral(volume.value("source",""));if(source.empty())throw std::runtime_error("Resolved directory mount is empty");fs::create_directories(fs::u8path(source));}}
 }
 void save(){if(fs::exists(root/L".env"))write(root/L".aide-data/launcher.env",read(root/L".env"));if(fs::exists(root/L".aide-image"))write(root/L".aide-data/image",read(root/L".aide-image"));}
 void rollbackTag(const std::string& target,const std::string& next){auto old=inspect(target);if(!old.is_null()&&old.value("Id","")!=next)required(d({L"image",L"tag",wide(old.value("Id","")),wide("aide:rollback-native-"+std::to_string(GetTickCount64()))}),"Cannot retain rollback image");}
 std::string loadVerified(const fs::path& archive,const std::string& expected,const std::string& osarch){
  auto loaded=d({L"image",L"load",L"-i",archive.wstring()},900000);required(loaded,"Docker image import failed");
  auto m=inspect(expected);if(m.is_null())m=inspect(aide_image::receipt(loaded.out));if(!runtime(m,osarch))throw std::runtime_error("Imported image runtime/platform mismatch; activation refused");return m.value("Id","");
 }
 // Shared native downloader for pinned snapshots and tagged thin packages.
 void downloadFile(const fs::path& destination,const std::string& url,const std::string& expected,uint64_t budget,const std::string& member=""){
  const auto urls=aide_releases::downloadURLs(url);
  for(size_t i=0;i<urls.size();++i){
   try {
    downloadFileOnce(destination,urls[i],expected,budget,member);
    return;
   } catch(const std::exception&) {
    if(nativeInterrupted() || i+1==urls.size())throw;
    say(urls[i+1].rfind(aide_releases::atomgit,0)==0?"Official Release unavailable or unverifiable, trying AtomGit.":"Official Release unavailable or unverifiable, trying Gitee.");
   }
  }
 }
 void downloadFileOnce(const fs::path& destination,const std::string& url,const std::string& expected,uint64_t budget,const std::string& member){
  realPath(destination);fs::create_directories(destination.parent_path());auto part=stateRoot/(L"official-download-"+std::to_wstring(GetCurrentProcessId())+L"-"+std::to_wstring(GetTickCount64()));
  struct Cleanup{fs::path p;~Cleanup(){std::error_code error;fs::remove(p,error);}}cleanup{part};
  {Handle output(CreateFileW(part.c_str(),GENERIC_WRITE,0,nullptr,CREATE_NEW,FILE_ATTRIBUTE_NORMAL,nullptr));if(!output.valid())throw std::runtime_error("Cannot create owned Release download");std::string next=url;bool complete=false;
   for(int redirects=0;redirects<8;redirects++){
    auto response=aide_http::request(next,"GET","","",[&](const char* bytes,size_t count){DWORD written=0;if(!WriteFile(output.h,bytes,DWORD(count),&written,nullptr)||written!=count)throw std::runtime_error("Cannot save native Release download");},budget);
    if(response.status>=300&&response.status<400&&!response.location.empty()){
     next=response.location;
     if(!(url.rfind(aide_releases::github,0)==0 &&
           (next.rfind("https://release-assets.githubusercontent.com/",0)==0 || next.rfind("https://objects.githubusercontent.com/",0)==0)))
      throw std::runtime_error("Release redirect left the official download source");
     continue;
    }if(response.status!=200)throw std::runtime_error("Official Release download was refused");complete=true;break;}
   if(!complete||!FlushFileBuffers(output.h))throw std::runtime_error("Official Release download did not complete");}
  if(!expected.empty()&&sha256(part)!=expected)throw std::runtime_error("Release archive SHA256 mismatch");
  if(!member.empty())aide_host::checksum(read(part,1048576),member);
  fs::rename(part,destination);
 }
 void offlineImage(){
  std::istringstream in(read(root/L".aide-image"));std::string ref,id,osarch,tag;in>>ref>>id>>osarch>>tag;
  if(!imageId(id)||osarch!=platform||!std::regex_match(ref,std::regex("[A-Za-z0-9][A-Za-z0-9._:/-]*")))throw std::runtime_error("Offline image marker identity/platform is invalid");
  auto metadata=inspect(ref);if(metadata.is_null()||metadata.value("Id","")!=id){
   auto byId=inspect(id);if(byId.is_null()){
    auto manifest=root/L"docker-images/manifest.json";std::string name,expected;
    if(fs::exists(manifest)){
     auto m=parseJson(read(manifest));name=m.value("imageArchive","");if(fs::path(name).filename()!=fs::path(name)||m.value("imageId","")!=id||m.value("platform","")!=platform)throw std::runtime_error("Offline archive manifest mismatch");
    }else{
     if(!std::regex_match(tag,std::regex("v[0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9]+-RC[0-9]+")))throw std::runtime_error("Offline image missing; supply the complete matching Release archive and manifest");
     name="aide-"+tag+"-linux-"+platform.substr(6)+"-image.tar.gz";
    }
    auto archive=root/L"docker-images"/wide(name),sums=root/L"docker-images/SHA256SUMS";realPath(archive);realPath(sums);
    if(fs::exists(sums))expected=aide_host::checksum(read(sums,1048576),name);
    else{
     if(tag.empty())throw std::runtime_error("Offline archive SHA256SUMS is missing");
     auto metadata=stateRoot/(L"release-sums-"+std::to_wstring(GetCurrentProcessId())+L"-"+std::to_wstring(GetTickCount64()));struct Cleanup{fs::path p;~Cleanup(){std::error_code error;fs::remove(p,error);}}cleanup{metadata};
     downloadFile(metadata,"https://github.com/skyelan1999/aide/releases/download/"+tag+"/SHA256SUMS","",1048576,name);expected=aide_host::checksum(read(metadata,1048576),name);
    }
    if(!fs::exists(archive)){if(tag.empty())throw std::runtime_error("Matching offline image archive is missing");say("Downloading the tagged Release image with native HTTPS...");downloadFile(archive,"https://github.com/skyelan1999/aide/releases/download/"+tag+"/"+name,expected,uint64_t(64)<<30);}
    if(sha256(archive)!=expected)throw std::runtime_error("Offline image SHA256 mismatch");id=loadVerified(archive,id,platform);
   }
   rollbackTag(ref,id);required(d({L"image",L"tag",wide(id),wide(ref)}),"Cannot activate offline image");
  }
  if(!runtime(inspect(id),platform))throw std::runtime_error("Offline runtime/platform/source labels are invalid");image=id;setenvw(L"AIDE_IMAGE",wide(image));
 }
 void releaseImage(const std::string& seed=""){
  auto extraction=inspect(seed.empty()?image:seed);if(image.rfind("sha256:",0)==0)image="aide:local";
  if(!extraction.is_null()&&runtime(extraction,platform)){
   auto index=[](const std::string& endpoint)->json{
    try{
     auto response=aide_http::request(endpoint,"GET","","",{},8*1024*1024);
     if(response.status==200)return parseJson(response.body);
    }catch(const std::exception&){if(nativeInterrupted())throw;}
    return json::array();
   };
   auto selected=aide_releases::latest(index,platform.substr(6));
   auto tag=selected.tag,url=selected.url,hash=selected.hash;
   auto receipt=stateRoot/L"latest-release.json";if(fs::exists(receipt)){auto saved=parseJson(read(receipt));auto cached=inspect(saved.value("imageId",""));if(saved.value("tag","")==tag&&saved.value("digest","")==hash&&runtime(cached,platform)){image=cached.value("Id","");setenvw(L"AIDE_IMAGE",wide(image));say("Using cached verified latest Release: "+tag);return;}}
   auto stage=stateRoot/(L"latest-release-"+std::to_wstring(GetCurrentProcessId())+L"-"+std::to_wstring(GetTickCount64()));fs::create_directory(stage);struct Cleanup{fs::path p;~Cleanup(){std::error_code e;fs::remove_all(p,e);}}cleanup{stage};
   auto zip=stage/L"package.zip",archive=stage/L"image.tar.gz";say("Downloading latest verified full Release: "+tag);downloadFile(zip,url,hash.substr(7),uint64_t(2)<<30);
   auto extracted=ownedRun({L"run",L"--rm",L"--pull",L"never",L"--network",L"none",L"--user",L"0:0",L"--memory",L"256m",L"--cpus",L"1",L"-v",stage.wstring()+L":/stage",L"--entrypoint",L"python3",wide(extraction.value("Id","")),L"-c",wide(embedded_host_data),L"extract-full",L"/stage/package.zip",L"/stage/image.tar.gz",wide(tag),wide(platform)},1200000);required(extracted,"Full Release package verification failed");
   auto metadata=parseJson(extracted.out);auto canonical=loadVerified(archive,metadata.value("imageId",""),platform);rollbackTag(image,canonical);required(d({L"image",L"tag",wide(canonical),wide(image)}),"Cannot activate latest Release");write(receipt,json{{"tag",tag},{"digest",hash},{"imageId",canonical}}.dump());image=canonical;setenvw(L"AIDE_IMAGE",wide(image));return;
  }
  auto manifest=root/L"docker/prebuilt-images.tsv";
  std::istringstream lines(fs::exists(manifest)?read(manifest):std::string(embedded_prebuilt_manifest));std::string line,id,src,hash,url,kind;int count=0;
  while(std::getline(lines,line)){std::istringstream row(line);std::string p;row>>p;if(p==platform){std::string extra;row>>id>>src>>hash>>url>>kind;if(row>>extra)throw std::runtime_error("Invalid Release manifest");count++;}}
  if(count!=1||!imageId(id)||!digest(src)||!digest(hash)||kind!="bundle"||!std::regex_match(url,std::regex("https://github\\.com/skyelan1999/aide/releases/download/[A-Za-z0-9._-]+/[A-Za-z0-9._-]+\\.tar\\.gz")))throw std::runtime_error("Invalid Release manifest identity or URL");
  auto m=inspect(id);if(m.is_null()){
   auto archive=root/L"docker-images"/wide(url.substr(url.find_last_of('/')+1));fs::create_directories(archive.parent_path());
   if(!fs::exists(archive)){say("Downloading SHA256-pinned official runtime with native HTTPS...");downloadFile(archive,url,hash,uint64_t(64)<<30);}
   if(sha256(archive)!=hash)throw std::runtime_error("Cached Release archive SHA256 mismatch");
   auto dir=stateRoot/(L"release-import-"+std::to_wstring(GetCurrentProcessId())+L"-"+std::to_wstring(GetTickCount64()));if(!fs::create_directory(dir))throw std::runtime_error("Cannot create owned import directory");
   struct Cleanup{fs::path p;~Cleanup(){std::error_code error;fs::remove_all(p,error);}}cleanup{dir};auto inner=dir/L"aide-local.tar";
   {Handle output(CreateFileW(inner.c_str(),GENERIC_WRITE,0,nullptr,CREATE_NEW,FILE_ATTRIBUTE_NORMAL,nullptr));if(!output.valid())throw std::runtime_error("Cannot create image member destination");
    aide_archive::extract(archive,[&](const unsigned char* bytes,size_t count){DWORD written=0;if(!WriteFile(output.h,bytes,DWORD(count),&written,nullptr)||written!=count)throw std::runtime_error("Cannot write extracted image member");});}
   // docker load can retag its embedded repository names before validation.
   rollbackTag(image,id);
   auto loaded=d({L"image",L"load",L"-i",inner.wstring()},900000);required(loaded,"Docker image import failed");m=inspect(id);if(m.is_null())m=inspect(aide_image::receipt(loaded.out));
  }
  auto canonical=aide_image::canonical(m,platform,src);
  // Downgrading a populated modern installation is not an automatic recovery.
  auto configFile=root/L".aide-data/storage/data/config/settings.json";
  if(fs::exists(configFile)){auto s=parseJson(read(configFile));if(s.contains("models")&&s["models"].is_array()&&s["models"].size()>20)throw std::runtime_error("Old Release fallback cannot read this model configuration; restore a compatible newer local image");}
  rollbackTag(image,canonical);required(d({L"image",L"tag",wide(canonical),wide(image)}),"Cannot activate verified Release");image=canonical;setenvw(L"AIDE_IMAGE",wide(image));say("Using verified Release snapshot.");
 }
 void selectImage(){
  if(offline){offlineImage();return;}
  auto c=config();image=c["services"]["aide"].value("image","");if(image.empty())throw std::runtime_error("Compose has no application image");
  auto m=inspect(image);
  if(runtime(m,platform,sourcePackage())){say("Using validated immutable local runtime; source compilation is an explicit build command.");image=m.value("Id","");setenvw(L"AIDE_IMAGE",wide(image));return;}
  if(sourcePackage())throw std::runtime_error("No usable compiled source image. Run build.bat; start never compiles or substitutes a different Release");
  releaseImage(m.is_null()?"":m.value("Id",""));setenvw(L"AIDE_IMAGE",wide(image));
 }
 int mappedPort(){auto r=compose({L"port",L"aide",L"8080"});std::smatch m;auto s=trim(r.out);return !r.code&&std::regex_search(s,m,std::regex(":([0-9]+)$"))?std::stoi(m[1]):0;}
 std::string container(){auto r=compose({L"ps",L"--status",L"running",L"-q",L"aide"});return r.code?"":trim(r.out);}
 void port(){
  auto c=config();std::vector<int> ports;for(auto& p:c["services"]["aide"]["ports"])if(p.value("target",0)==8080){auto published=p["published"];std::string s=published.is_string()?published.get<std::string>():published.dump();if(!std::regex_match(s,std::regex("[0-9]{1,5}")))throw std::runtime_error("Invalid application port");ports.push_back(std::stoi(s));}
  if(ports.size()!=1||ports[0]<1||ports[0]>65535)throw std::runtime_error("Expected one valid published application port");int requested=ports[0];
  if(!container().empty()&&mappedPort()==requested)return;if(portFree(requested))return;
  int selected=0;for(int p=requested+1;p<=std::min(requested+100,65535);p++)if(portFree(p)){selected=p;break;}
  if(!selected)throw std::runtime_error("No free port in the next 100 ports; set AIDE_PORT in .env");
  setenvw(L"AIDE_PORT",std::to_wstring(selected));setting(root,"AIDE_PORT",std::to_string(selected));say("Port "+std::to_string(requested)+" is occupied; this install uses "+std::to_string(selected)+". Existing services are retained.");
 }
 void data(){
  auto storage=root/L".aide-data/storage";if(fs::exists(storage)&&!fs::exists(storage/L"migration.json"))throw std::runtime_error("Existing storage has no migration receipt; refusing to overwrite data");
  auto project=config().value("name","");if(!std::regex_match(project,std::regex("[a-z0-9][a-z0-9_-]*")))throw std::runtime_error("Invalid Compose project identity");
  Args sources;std::string owner;bool stopped=false;
  if(!fs::exists(storage)){
   auto found=d({L"ps",L"-aq",L"--no-trunc",L"--filter",L"label=com.docker.compose.service=aide",L"--filter",wide("label=com.docker.compose.project="+project)});required(found,"Cannot inspect legacy data owners");
   std::istringstream ids(found.out);std::string id;json previous;
   while(ids>>id){if(!digest(id))throw std::runtime_error("Invalid legacy data owner");auto result=d({L"inspect",wide(id),L"--format",L"{{json .}}"});required(result,"Cannot inspect legacy data owner");auto record=parseJson(result.out);auto oneoff=label(record,"com.docker.compose.oneoff");if(oneoff=="True"||oneoff=="true")continue;
    if(!owner.empty()||!aide_installation::owns(root,label(record,"com.docker.compose.project.working_dir")))throw std::runtime_error("Ambiguous or unrelated legacy data owner");owner=id;previous=record;}
   for(auto target:{"data","home"}){
    std::string kind,source,destination=std::string(target)=="data"?"/data":"/home/aide";
    if(!previous.is_null()&&previous.contains("Mounts"))for(auto& mount:previous["Mounts"])if(mount.value("Destination","")==destination){if(!source.empty())throw std::runtime_error("Duplicate legacy data mount");kind=mount.value("Type","");source=kind=="volume"?mount.value("Name",""):mount.value("Source","");if(source.empty())throw std::runtime_error("Legacy mount source is missing");}
    if(source.empty()){auto volume=project+"_aide-"+target;if(!d({L"volume",L"inspect",wide(volume)}).code){kind="volume";source=volume;}}
    if(source.empty()&&std::string(target)=="data"&&fs::exists(root/L".data")){realPath(root/L".data");kind="bind";source=utf8((root/L".data").wstring());}
    if(!source.empty()){
     if((kind!="volume"&&kind!="bind")||source.find_first_of("\r\n")!=source.npos||(source.find(':')!=source.npos&&!std::regex_match(source,std::regex("[A-Za-z]:[\\\\/][^:]*"))))throw std::runtime_error("Invalid legacy source mount");
     {
      auto users=d({L"ps",L"-q",L"--no-trunc",L"--filter",wide("volume="+source)});required(users,"Cannot inspect legacy volume users");std::istringstream active(users.out);std::string user;while(active>>user)if(user!=owner)throw std::runtime_error("Legacy volume is used by a different container; migration refused");}
     sources.insert(sources.end(),{L"-v",wide(source+":/legacy/"+target+":ro")});
    }
   }
   if(!owner.empty()&&previous.contains("State")&&previous["State"].value("Running",false)){
    auto companion=embeddedHelper("local-mounts");stopDirectory(companion);
    required(d({L"exec",wide(owner),L"python3",L"-c",wide(embedded_host_data),L"check-idle",L"/data"},30000),"Active or unreadable work prevents native migration");
    write(root/L".cache/aide-manual-stop","");required(d({L"stop",L"--time",L"30",wide(owner)}),"Cannot stop the verified legacy owner for migration");stopped=true;
   }
  }
  auto helper=stateRoot/L"launcher-data.py";write(helper,embedded_data);
  Args arguments={L"run",L"--rm",L"--pull",L"never",L"--network",L"none",L"--user",L"0:0",L"-v",(root/L".aide-data").wstring()+L":/persist",L"-v",helper.wstring()+L":/tool.py:ro"};arguments.insert(arguments.end(),sources.begin(),sources.end());
  arguments.insert(arguments.end(),{L"--entrypoint",L"python3",wide(image),L"/tool.py",L"--platform",L"windows",L"--seed-home"});
  for(size_t i=0;i<sources.size();i+=2){auto value=utf8(sources[i+1]);if(value.find(":/legacy/data:ro")!=value.npos)arguments.insert(arguments.end(),{L"--data",L"/legacy/data"});if(value.find(":/legacy/home:ro")!=value.npos)arguments.insert(arguments.end(),{L"--home",L"/legacy/home"});}
  try{required(ownedRun(arguments,300000),"Persistent data preparation failed; source data retained");if(!fs::exists(storage/L"migration.json"))throw std::runtime_error("Native data preparation did not commit a migration receipt");}
  catch(const aide_host::Unsafe&){throw;}
  catch(...){if(stopped)required(d({L"start",wide(owner)}),"Data preparation failed and the previous owner could not restart");throw;}
  write(root/L".aide-data/compose-project",project+"\n");save();
 }
 std::string hostArch(){
  return embedded_host_arch;
 }
 fs::path embeddedHelper(const std::string& role){
  const unsigned char *begin, *end;
  std::string expected;
  if(role=="license-runtime"){
   begin=aide_license_runtime_begin;end=aide_license_runtime_end;expected=embedded_license_runtime_sha256;
  }else if(role=="local-mounts"){
   begin=aide_local_mounts_begin;end=aide_local_mounts_end;expected=embedded_local_mounts_sha256;
  }else if(role=="message-lan"){
   begin=aide_message_lan_begin;end=aide_message_lan_end;expected=embedded_message_lan_sha256;
  }else throw std::runtime_error("Unknown embedded helper");
  auto folder=root/L".aide-data"/wide(role);
  privateDirectory(folder);
  // A running broker can still hold the old PE open while Aide is updated.
  auto name="aide-"+role+"-windows-"+hostArch()+(role=="license-runtime"?"-"+expected:"")+".exe";
  auto file=folder/wide(name);realPath(file);
  if(fs::exists(file)&&sha256(file)==expected)return file;
  auto stage=folder/(wide(name)+L".new-"+std::to_wstring(GetCurrentProcessId())+L"-"+std::to_wstring(GetTickCount64()));realPath(stage);
  struct Cleanup{fs::path p;~Cleanup(){std::error_code error;fs::remove(p,error);}}cleanup{stage};
  {Handle output(CreateFileW(stage.c_str(),GENERIC_WRITE,0,nullptr,CREATE_NEW,FILE_ATTRIBUTE_NORMAL,nullptr));if(!output.valid())throw std::runtime_error("Cannot materialize embedded host component");
   size_t size=reinterpret_cast<uintptr_t>(end)-reinterpret_cast<uintptr_t>(begin);for(size_t offset=0;offset<size;){DWORD count=0,n=DWORD(std::min<size_t>(65536,size-offset));if(!WriteFile(output.h,begin+offset,n,&count,nullptr)||count!=n)throw std::runtime_error("Cannot write embedded host component");offset+=n;}if(!FlushFileBuffers(output.h))throw std::runtime_error("Cannot commit embedded host component");}
  if(sha256(stage)!=expected)throw std::runtime_error("Embedded host component SHA256 mismatch");
  if(role=="local-mounts")stopDirectory(stage);else if(role=="message-lan"){auto dir=root/L".aide-data/storage/data/messages/lan-bridge";if(fs::exists(dir))required(run(stage,{L"-stop",L"-dir",dir.wstring()}),"Previous LAN component did not stop");}
  moveState(stage,file,MOVEFILE_REPLACE_EXISTING|MOVEFILE_WRITE_THROUGH,"Cannot install verified embedded host component");return file;
 }
 bool messageLanHelperNeedsRefresh(){auto file=root/L".aide-data/message-lan"/wide("aide-message-lan-windows-"+hostArch()+".exe");realPath(file);return !fs::exists(file)||sha256(file)!=embedded_message_lan_sha256;}
 fs::path directoryHelper;bool directoryAvailable=false;
 void stopDirectory(const fs::path& program){
  auto pidFile=root/L".aide-data/storage/data/local-mounts/serve.pid";DWORD pid=0;
  if(fs::exists(pidFile)){auto value=trim(read(pidFile,128));if(std::regex_match(value,std::regex("[1-9][0-9]{0,9}"))){auto parsed=std::stoull(value);if(parsed<=MAXDWORD)pid=DWORD(parsed);}}
  auto stopped=run(program,{L"-mode",L"stop",L"-root",root.wstring()});if(!stopped.code)return;
  if(pid&&(stopped.err+stopped.out).find("serve.pid")!=std::string::npos&&!fs::exists(pidFile)&&fs::exists(pidFile.parent_path()/L"stop")){
   HANDLE handle=OpenProcess(SYNCHRONIZE|PROCESS_QUERY_LIMITED_INFORMATION,FALSE,pid);bool gone=false;
   if(!handle)gone=GetLastError()==ERROR_INVALID_PARAMETER;else{gone=WaitForSingleObject(handle,0)==WAIT_OBJECT_0;CloseHandle(handle);}
   if(gone){say("Directory helper already exited; recovered legacy PID cleanup race.");return;}
  }
  throw std::runtime_error("Directory helper did not stop; update refused");
 }
 bool stopLicense(bool backendStopped=false){
  try{
   auto base=aide_license::userDirectory();
   auto descriptor=base/L"bridge/connection.json";
   realPath(base);realPath(base/L"bridge");realPath(descriptor);
   if(!fs::exists(descriptor))return true;
   auto meta=aide_license::connection(descriptor);
   if(!meta.is_null()&&aide_license::retire(root,descriptor,meta,backendStopped))return true;
  }catch(const std::exception&){}
  say("License service exit unconfirmed. Check for active requests or another installation. Credentials retained.");
  return false;
 }
 void prepareLicense(bool checkStopped=false){
  try{
   auto base=aide_license::userDirectory();
   auto bridge=base/L"bridge", core=base/L"core", descriptor=bridge/L"connection.json";
   privateDirectory(base);privateDirectory(bridge);privateDirectory(core);
   realPath(descriptor);
   auto runtime=embeddedHelper("license-runtime");
   using aide_license::RuntimeState;
   auto state=aide_license::inspect(descriptor,embedded_license_runtime_sha256);
   if(state==RuntimeState::Legacy||state==RuntimeState::Retirable){
    auto meta=aide_license::connection(descriptor);
    bool stopped=false;
    if(state==RuntimeState::Legacy&&checkStopped){
     auto running=compose({L"ps",L"--status",L"running",L"-q",L"aide"});
     stopped=!running.code&&trim(running.out).empty();
    }
    if(meta.is_null()||meta.value("runtimeSHA256","")==embedded_license_runtime_sha256||
       !aide_license::retire(root,descriptor,meta,stopped)){
     say("Previous license service busy or not owned. Stop the owning Aide installation before retrying.");
     MessageBoxW(nullptr,L"旧授权服务正在使用或无法确认归属。请保存工作并停止原 Aide 服务，再启动新版 Aide。设备授权已保留。",L"Aide 授权服务更新",MB_OK|MB_ICONWARNING);
     return;
    }
    state=aide_license::inspect(descriptor,embedded_license_runtime_sha256);
   }
   if(state!=RuntimeState::Current){
    auto pid=spawn(runtime,{L"--plugins-dir",(root/L"plugins").wstring(),L"--bundle-dir",core.wstring(),
                           L"--connection",descriptor.wstring(),L"--listen",L"127.0.0.1:0"},base/L"service.log");
    Handle child(OpenProcess(SYNCHRONIZE,FALSE,pid));
    auto deadline=GetTickCount64()+60000;
    while(aide_license::inspect(descriptor,embedded_license_runtime_sha256)!=RuntimeState::Current){
     if(nativeInterrupted()||GetTickCount64()>=deadline||(child.valid()&&WaitForSingleObject(child.h,0)==WAIT_OBJECT_0))
      throw std::runtime_error("License runtime not ready");
     Sleep(250);
    }
   }
   auto override=stateRoot/L"pp-license.compose.json";
   json mount={{"type","bind"},{"source",bridge.u8string()},{"target","/run/pp-license"},
               {"read_only",true},{"bind",{{"create_host_path",false}}}};
   json config;
   config["services"]["aide"]["volumes"]=json::array({mount});
   write(override,config.dump());
   auto files=env(L"COMPOSE_FILE");
   if(files.find(override.wstring())==std::wstring::npos)setenvw(L"COMPOSE_FILE",files+L";"+override.wstring());
  }catch(const std::exception&){say("Built-in license service unavailable. Check Credential Manager and the license service log.");}
 }
 void prepareDirectory(){
  computerBridgeToken();
  auto target=root/L".aide-data/local-mounts";directoryHelper=embeddedHelper("local-mounts");stopDirectory(directoryHelper);setenvw(L"AIDE_LOCAL_MOUNTS_COMPOSE",composeExe.empty()?L"docker":composeExe.wstring());
  // The one-shot runner kills descendants. Start the rooted file service in
  // the resident host job and await its exact generation receipt instead.
  auto copied=run(directoryHelper,{L"-mode",L"bridge-copy",L"-root",root.wstring(),L"-docker",docker.wstring()});required(copied,"Directory bridge copy failed");
  auto binary=fs::absolute(fs::u8path(trim(copied.out)));realPath(binary);
  if(binary.parent_path().lexically_normal()!=(target/L"bridge-binaries").lexically_normal()||binary.extension()!=L".exe"||!digest(utf8(binary.stem().wstring()))||sha256(binary)!=utf8(binary.stem().wstring()))throw std::runtime_error("Invalid immutable directory bridge");
  std::array<unsigned char,32> bytes{};if(BCryptGenRandom(nullptr,bytes.data(),ULONG(bytes.size()),BCRYPT_USE_SYSTEM_PREFERRED_RNG)<0)throw std::runtime_error("Cannot identify directory bridge generation");
  std::string ticket;const char* hex="0123456789abcdef";for(auto c:bytes){ticket+=hex[c>>4];ticket+=hex[c&15];}
  auto generation=target/L"bridge-runs"/wide(ticket);privateDirectory(generation);
  auto child=spawn(binary,{L"-mode",L"bridge-prepare",L"-root",root.wstring(),L"-docker",docker.wstring(),L"-bridge-ticket",wide(ticket)},generation/L"bridge.log");
  json receipt;bool ready=false;for(int i=0;i<1200;i++){if(nativeInterrupted()){write(generation/L"stop","stop");throw std::runtime_error("Directory preparation stopped");}if(fs::exists(generation/L"ready.json")){receipt=parseJson(read(generation/L"ready.json",8192));ready=true;break;}Sleep(100);}
  if(!ready||receipt.value("Protocol",0)!=1||receipt.value("PID",DWORD(0))!=child)throw std::runtime_error("Directory bridge readiness is unconfirmed; inspect its log");
  if(!receipt.value("Error","").empty())throw std::runtime_error(receipt.value("Error",""));
  auto override=receipt.value("Override","");if(!override.empty()){auto file=fs::absolute(fs::u8path(override));if(file.lexically_normal()!=(target/L"compose.json").lexically_normal())throw std::runtime_error("Unexpected directory helper Compose path");auto composeFiles=env(L"COMPOSE_FILE");if(composeFiles.find(file.wstring())==std::wstring::npos)setenvw(L"COMPOSE_FILE",composeFiles+L";"+file.wstring());}
  directoryAvailable=true;
 }
 std::string binding(const wchar_t* port){auto r=compose({L"port",L"aide",port});required(r,"Missing helper port mapping");auto value=trim(r.out);if(!std::regex_match(value,std::regex("127\\.0\\.0\\.1:[0-9]{1,5}")))throw std::runtime_error("Helper mapping must be loopback only");return value;}
 int serverRemoteAccessProtocol(){auto result=compose({L"exec",L"-T",L"aide",L"curl",L"-fsSk",L"--connect-timeout",L"2",L"--max-time",L"3",L"https://127.0.0.1:8080/healthz"},6000);if(result.code)return 0;auto health=json::parse(result.out,nullptr,false);if(!health.is_object()||!health.contains("capabilities")||!health["capabilities"].is_object())return 0;auto value=health["capabilities"].value("remoteAccessProtocol",0);return value>0?value:0;}
 void codexHost(){
  auto helper=root/L"scripts/codex-host-control.cjs",node=findExe(L"node.exe");
  if(!fs::exists(helper))return;
  if(node.empty()){say("Codex Bridge requires host Node.js 18+; other Aide features remain available.");return;}
  realPath(helper);
  // Keep the headless manager in the resident host job. run() deliberately
  // kills descendants on completion and must not be used for this bootstrap.
  spawn(node,{helper.wstring(),L"start",L"--root",root.wstring(),L"--image",wide(image),L"--docker",docker.wstring()},stateRoot/L"codex-host.log");
 }
 void stopLanBeforeHostJob(){
  auto file=root/L".aide-data/message-lan"/wide("aide-message-lan-windows-"+hostArch()+".exe");realPath(file);
  if(!fs::exists(file))return;
  if(sha256(file)!=embedded_message_lan_sha256)throw std::runtime_error("Installed LAN helper differs from the controller");
  required(run(file,{L"-stop",L"-dir",(root/L".aide-data/storage/data/messages/lan-bridge").wstring()},7000),"LAN helper did not confirm stop");
 }
 void helpers(){
  if(directoryAvailable)spawn(directoryHelper,{L"-root",root.wstring(),L"-docker",docker.wstring()},stateRoot/L"directory-helper.log");
  try{
   auto cid=container();auto actual=d({L"inspect",wide(cid),L"--format",L"{{.Image}}"});required(actual,"Cannot identify running image");auto selected=inspect(image);if(selected.is_null()||selected.value("Id","")!=trim(actual.out))throw std::runtime_error("Running image changed; refusing helper extraction");
   auto binary=embeddedHelper("message-lan"),dir=root/L".aide-data/storage/data/messages/lan-bridge";privateDirectory(dir);
   std::vector<std::wstring> lanArgs{L"-dir",dir.wstring(),L"-target",wide(binding(L"45840")),L"-capture-target",wide(binding(L"45841"))};
   auto probe=run(binary,{L"-capabilities"},5000);int helperRemoteProtocol=0;bool helperVoip=false;
   if(!probe.code){auto caps=json::parse(probe.out,nullptr,false);if(caps.is_object()&&caps.value("protocol",0)==kLanBridgeProtocolVersion&&caps.contains("capabilities")&&caps["capabilities"].is_object()){helperRemoteProtocol=caps["capabilities"].value("remoteAccess",0);helperVoip=caps["capabilities"].value("voip",0)==1;}}
   else{auto help=run(binary,{L"-h"},5000);if((help.out+help.err).find("-remote-target")!=std::string::npos)helperRemoteProtocol=kLanRemoteAccessProtocolVersion;}
   bool remoteReady=helperRemoteProtocol>0&&helperRemoteProtocol<=serverRemoteAccessProtocol();
   if(remoteReady){try{lanArgs.push_back(L"-remote-target");lanArgs.push_back(wide(binding(L"45842")));}catch(const std::exception&){remoteReady=false;lanArgs.resize(6);}}
   if(!remoteReady)say("LAN remote access unavailable: update and restart Aide; messaging remains available.");
   if(helperVoip){try{auto workbench=wide(binding(L"8080"));lanArgs.push_back(L"-voip-origin");lanArgs.push_back(workbench);}catch(const std::exception&){say("Local SIP handset unavailable: missing loopback workbench port.");}}
   required(run(binary,{L"-stop",L"-dir",dir.wstring()}),"Old LAN helper could not stop");
   spawn(binary,lanArgs,stateRoot/L"lan-helper.log");
   bool ready=false;for(int i=0;i<30;i++){if(!run(binary,{L"-status",L"-dir",dir.wstring()},5000).code){ready=true;break;}Sleep(100);}if(!ready)throw std::runtime_error("LAN helper not ready; check its local log");say("LAN bridge ready.");
   try{codexHost();}catch(const std::exception&){say("Codex host component unavailable; see native/codex-host.log.");}
  }catch(const std::exception&){throw;}
 }
 bool healthy(){auto h=compose({L"exec",L"-T",L"aide",L"curl",L"-fsSk",L"--connect-timeout",L"2",L"--max-time",L"3",L"https://127.0.0.1:8080/healthz"},6000);if(h.code)return false;auto j=json::parse(h.out,nullptr,false);return j.is_object()&&j.value("service","")=="aide"&&j.value("status","")=="ok";}
 void waitHealthy(){for(int i=0;i<60;i++){if(nativeInterrupted())throw std::runtime_error("Health wait stopped by operator");if(healthy())return;Sleep(1000);}throw std::runtime_error("Health check failed; inspect Docker logs for this project");}
 std::string desktopToken(){
  auto token=compose({L"exec",L"-T",L"aide",L"cat",L"/data/auth/access-token"});
  if(token.code)token=compose({L"exec",L"-T",L"aide",L"cat",L"/data/access-token"});
  std::string value=token.code?"":trim(token.out);
  if(value.empty()){auto file=root/L".aide-data/storage/data/auth/access-token";if(fs::exists(file))value=trim(read(file,4096));}
  return value;
 }
 void browser(){int port=mappedPort();if(!port)throw std::runtime_error("Cannot resolve the ready service address");say("Aide ready: https://localhost:"+std::to_string(port)+"/");
  if(noBrowser||env(L"AIDE_OPEN_BROWSER")==L"0")return;
  // Tokens never enter the OS command line. The private desktop child checks
  // this installation and reads its own verified service session through pipes.
  spawn(module(),{L"desktop",L"--root",root.wstring()},stateRoot/L"desktop.log");
 }
 int desktop(){
  if(!healthy())throw std::runtime_error("Local Aide is not healthy; run start.bat");
  int port=mappedPort();if(!port)throw std::runtime_error("Cannot resolve ready desktop port");
  auto cert=compose({L"exec",L"-T",L"aide",L"cat",L"/data/certs/cert.pem"});required(cert,"Cannot read this installation's certificate");
  auto dir=stateRoot/L"desktop";privateDirectory(dir);auto identity=fs::weakly_canonical(root).wstring();CharLowerBuffW(identity.data(),DWORD(identity.size()));write(dir/L"identity",utf8(identity));auto key=sha256(dir/L"identity");
  PWSTR local=nullptr;if(FAILED(SHGetKnownFolderPath(FOLDERID_LocalAppData,KF_FLAG_CREATE,nullptr,&local)))throw std::runtime_error("Local application data unavailable");
  auto base=fs::path(aide_desktop::takeString(local))/L"Aide";privateDirectory(base);privateDirectory(base/L"Desktop");auto profile=base/L"Desktop"/wide(key);privateDirectory(profile);
  auto loader=profile/(L"WebView2Loader-"+wide(embedded_webview_loader_sha256)+L".dll");realPath(loader);
  if(!fs::exists(loader))write(loader,std::string(reinterpret_cast<const char*>(aide_webview_loader_begin),size_t(aide_webview_loader_end-aide_webview_loader_begin)));
  if(sha256(loader)!=embedded_webview_loader_sha256)throw std::runtime_error("Desktop loader checksum mismatch");
  auto origin="https://localhost:"+std::to_string(port);auto token=desktopToken();
  if(!desktopTokenValid(token))throw std::runtime_error("Cannot read a valid access token for this installation; run start.bat after the runtime is healthy");
  aide_desktop::Desktop desktop(wide(origin),wide(loginLink(origin+"/",token)),profile,wide(key),cert.out,computerBridgeToken(),stateRoot/L"desktop-status.json");return desktop.run(loader,desktopOwnership.valid());
 }

 void stopForBuiltActivation(){
  auto result=compose({L"ps",L"--all",L"--quiet",L"aide"});required(result,"Cannot check the previous Aide runtime");
  auto id=trim(result.out);if(id.empty())return;if(!digest(id))throw std::runtime_error("Cannot uniquely identify the previous Aide runtime");
  auto state=[&](){
   auto info=d({L"inspect",wide(id),L"--format",L"{{json .}}"},5000);required(info,"Cannot inspect the previous Aide runtime");
   auto record=parseJson(info.out);
   if(!aide_installation::owns(root,label(record,"com.docker.compose.project.working_dir"))||label(record,"com.docker.compose.service")!="aide")
    throw std::runtime_error("The previous runtime belongs to another installation; activation refused");
   return record.at("State");
  };
  auto previous=state();auto phase=previous.value("Status","");
  if((phase=="exited"||phase=="created")&&previous.value("Pid",1u)==0)return;
  if(phase!="running")throw std::runtime_error("The previous Aide runtime must be stopped normally before activation");
  say("Waiting for this installation's previous runtime to exit...");
  required(d({L"kill",L"--signal",L"TERM",wide(id)},15000),"Cannot request graceful exit of the previous Aide runtime");
  auto deadline=GetTickCount64()+30000;
  do{
   auto stopped=state();if(stopped.value("Status","")=="exited"&&stopped.value("Pid",1u)==0)return;
   if(stopped.value("Status","")!="running"||nativeInterrupted())break;
   Sleep(1000);
  }while(GetTickCount64()<deadline);
  throw std::runtime_error("The previous Aide runtime did not confirm exit; activation refused");
 }
 void start(bool builtActivation=false){
  if(nativeInterrupted()||fs::exists(stateRoot/L"stop"))throw std::runtime_error("Native startup stopped by operator");disk();engine(allowDesktop);cleanOwnedContainers();
  if(openExisting&&!container().empty()&&healthy()){prepareLicense();reusedRunning=true;say("Aide is already healthy; reopening its existing workbench.");return;}
  write(root/L".cache/aide-manual-stop","");selectImage();data();port();prepareDirectory();
  if(builtActivation)stopForBuiltActivation();
  prepareLicense(true);
  if(nativeInterrupted())throw std::runtime_error("Native startup stopped by operator");
  say("Starting Aide...");
  required(compose({L"up",L"-d",L"--no-build",L"--pull",L"never"},300000),"Compose startup failed");
  if(!deferHelpers)helpers();
  waitHealthy();save();if(!deferHelpers)browser();
 }
 bool stop(){
  write(root/L".cache/aide-manual-stop","");write(stateRoot/L"stop","");bool helpersStopped=true;
  for(auto kind:{"local-mounts","message-lan"})try{auto name=std::string("aide-")+kind+"-windows-"+hostArch()+".exe";auto file=root/L".aide-data"/wide(kind)/wide(name);if(fs::exists(file)){file=embeddedHelper(kind);if(std::string(kind)=="local-mounts")stopDirectory(file);else required(run(file,{L"-stop",L"-dir",(root/L".aide-data/storage/data/messages/lan-bridge").wstring()}),"Host helper did not stop");}}
   catch(const std::exception&){helpersStopped=false;say("An owned host helper did not confirm stop; application stop will still run.");}
  auto component=root/L"scripts/codex-host-control.cjs",connection=root/L".aide-data/storage/data/host-components/codex-bridge.json";realPath(component);realPath(connection);
  if(fs::exists(component)&&fs::exists(connection))try{auto node=findExe(L"node.exe");if(node.empty())throw std::runtime_error("Host Node.js unavailable");required(run(node,{component.wstring(),L"stop",L"--root",root.wstring(),L"--docker",docker.wstring()},15000),"Codex host component did not confirm stop");}catch(const std::exception&){helpersStopped=false;say("Codex host component stop is unconfirmed; application stop will still run.");}
  if(docker.empty()||!fs::exists(docker)||d({L"info"},15000).code){stopLicense();say("Native host tasks stopped; Docker engine/CLI is unavailable, data retained.");return false;}
  engine(false);cleanOwnedContainers();required(compose({L"stop"}),"Cannot stop current Aide project");helpersStopped=stopLicense(true)&&helpersStopped;say("Current Aide project stopped; connected workbenches erase visible content; data retained.");return helpersStopped;
 }
 void cleanCache(bool dryRun){engine(false);if(dryRun){say("Dry run: docker builder prune --all --force (build cache only).");return;}required(d({L"builder",L"prune",L"--all",L"--force"},900000),"Build cache cleanup failed");say("Unused build cache removed; containers, images, volumes and user files retained.");}
#include "lifecycle_commands.hpp"

};
#include "host_windows.hpp"
inline void nativeRecordStopBlocker(const std::string& reason);
#include "host_scheduler.hpp"
#include "stop_recovery.hpp"
struct DesktopRegistration{
 fs::path file;uint64_t created=0;DWORD pid=0;
 ~DesktopRegistration(){if(file.empty())return;try{auto value=parseJson(read(file,4096));if(value.value("pid",0u)==pid&&value.value("created",uint64_t(0))==created)fs::remove(file);}catch(...){}}
};
int selfTest(){
 auto base=std::string("https://localhost:8098/");auto token=std::string(32,'a')+"+/=#";auto link=loginLink(base,token);if(link!=base+"#token="+std::string(32,'a')+"%2B%2F%3D%23"||loginLink(base,"short")!=base)throw std::runtime_error("Automatic sign-in URL encoding failed");
 if(!desktopTokenValid(token)||desktopTokenValid("short")||desktopTokenValid(std::string(32,'a')+'\n')||desktopTokenValid(std::string(4097,'a')))throw std::runtime_error("Desktop access-token validation failed");
 auto revision=std::string(40,'a'),sourceA=std::string(64,'b'),sourceB=std::string(64,'c');
 if(sourceCommitIdentity(revision,false,sourceA)!=revision||sourceCommitIdentity(revision,true,sourceA)!=revision+"-dirty."+sourceA||sourceCommitIdentity(revision,true,sourceA)==sourceCommitIdentity(revision,true,sourceB))throw std::runtime_error("Dirty source identity validation failed");
 bool redacted=false;try{parseJson("{private-configuration-sentinel");}catch(const std::exception& e){redacted=std::string(e.what()).find("sentinel")==std::string::npos;}if(!redacted)throw std::runtime_error("JSON error redaction failed");
 std::vector<std::wstring> values={L"",L"simple",L"中文 路径",L"a\"b",L"C:\\directory with spaces\\",L"x&echo injected",L"$() ; `"};
 for(auto& value:values){auto line=L"test.exe "+quote(value);int count=0;auto parsed=CommandLineToArgvW(line.c_str(),&count);if(!parsed||count!=2||std::wstring(parsed[1])!=value)throw std::runtime_error("Windows argument roundtrip failed");LocalFree(parsed);}
 json image={{"Id","sha256:"+std::string(64,'a')},{"Os","linux"},{"Architecture","amd64"},{"Config",{{"Labels",{{"aide.srcsha",std::string(64,'b')},{"aide.runtime-profile","slim"}}}}}};
 if(!runtime(image,"linux/amd64")||runtime(image,"linux/arm64"))throw std::runtime_error("Native image platform validation failed");
 image["Config"]["Labels"]["aide.runtime-profile"]="source";if(runtime(image,"linux/amd64")||!runtime(image,"linux/amd64",true)||runtime(image,"linux/arm64",true))throw std::runtime_error("Native source profile boundary failed");
 image["Config"]["Labels"]["aide.cad-runtime"]="8.0.1.1.0";if(runtime(image,"linux/amd64")||runtime(image,"linux/amd64",true))throw std::runtime_error("Native source profile accepted mixed CAD identity");
 image["Config"]["Labels"].erase("aide.cad-runtime");image["Config"]["Labels"]["aide.srcsha"]="invalid";if(runtime(image,"linux/amd64",true))throw std::runtime_error("Native source validation failed");
 const std::string builder="aide-abcdef0123456789abcd",endpoint="desktop-linux";
 auto row=json{{"Name",builder},{"Driver","docker-container"},{"Dynamic",false},{"Nodes",json::array({json{{"Name",builder+"0"},{"Endpoint",endpoint},{"Status","running"}}})}};
 if(!aide_build_cache::runningBuilder({row},builder,endpoint)||aide_build_cache::runningBuilder({row,row},builder,endpoint)||
    aide_build_cache::runningBuilder({row},builder,"different-context"))throw std::runtime_error("Build cache ownership gate failed");
 row["Nodes"][0]["Status"]="stopped";
 if(aide_build_cache::runningBuilder({row},builder,endpoint))throw std::runtime_error("Build cache ownership gate woke a stopped builder");
 auto current=fs::current_path();if(!aide_installation::owns(current,utf8(current.wstring()))||aide_installation::owns(current,""))throw std::runtime_error("Installation ownership self-test failed");
 std::cout<<"PASS native Unicode/quote roundtrip and image validation; installation-ownership-v2\n";return 0;
}
int chooseDirectory(){
 HRESULT initialized=CoInitializeEx(nullptr,COINIT_APARTMENTTHREADED|COINIT_DISABLE_OLE1DDE);if(FAILED(initialized))throw std::runtime_error("Cannot initialize native directory picker");
 IFileOpenDialog* dialog=nullptr;HRESULT result=CoCreateInstance(CLSID_FileOpenDialog,nullptr,CLSCTX_INPROC_SERVER,IID_PPV_ARGS(&dialog));
 if(FAILED(result)){CoUninitialize();throw std::runtime_error("Native directory picker unavailable");}
 DWORD options=0;dialog->GetOptions(&options);dialog->SetOptions(options|FOS_PICKFOLDERS|FOS_FORCEFILESYSTEM);dialog->SetTitle(L"Choose a directory for Aide");result=dialog->Show(nullptr);
 std::wstring selected;if(SUCCEEDED(result)){IShellItem* item=nullptr;if(SUCCEEDED(dialog->GetResult(&item))){PWSTR path=nullptr;if(SUCCEEDED(item->GetDisplayName(SIGDN_FILESYSPATH,&path))){selected=path;CoTaskMemFree(path);}item->Release();}}
 dialog->Release();CoUninitialize();if(selected.empty())return 2;std::cout<<utf8(selected);return 0;
}
int delegateNative(const fs::path& executable,const Args& args){
 std::wstring command=quote(executable.wstring());for(const auto& arg:args)command+=L" "+quote(arg);STARTUPINFOW startup{};startup.cb=sizeof(startup);PROCESS_INFORMATION process{};
 if(!CreateProcessW(executable.c_str(),command.data(),nullptr,nullptr,FALSE,0,nullptr,nullptr,&startup,&process))throw std::runtime_error("Cannot start the compiled native host");Handle child(process.hProcess),thread(process.hThread);if(WaitForSingleObject(child.h,INFINITE)!=WAIT_OBJECT_0)throw std::runtime_error("Compiled native host exit is unknown");DWORD code=1;if(!GetExitCodeProcess(child.h,&code))throw std::runtime_error("Cannot read compiled native host result");return int(code);
}
BOOL WINAPI nativeConsoleControl(DWORD event){
 if(event==CTRL_C_EVENT||event==CTRL_BREAK_EVENT||event==CTRL_CLOSE_EVENT){if(!nativeStopPath.empty()){HANDLE file=CreateFileW(nativeStopPath.c_str(),GENERIC_WRITE,FILE_SHARE_READ|FILE_SHARE_WRITE|FILE_SHARE_DELETE,nullptr,OPEN_ALWAYS,FILE_ATTRIBUTE_NORMAL,nullptr);if(file!=INVALID_HANDLE_VALUE)CloseHandle(file);}return TRUE;}return FALSE;
}
bool openOwnedDesktop(const fs::path& root) {
 auto identity=fs::absolute(root)/L".aide-data/native/desktop/identity";
 realPath(root/L".aide-data");realPath(identity);
 if(!fs::is_regular_file(identity))return false;
 auto expected=fs::weakly_canonical(root).wstring();if(!expected.empty())CharLowerBuffW(expected.data(),DWORD(expected.size()));
 if(read(identity,32768)!=utf8(expected))return false;
 auto name=L"AideDesktop_"+wide(sha256(identity));auto window=FindWindowW(name.c_str(),nullptr);
 if(!window)return false;
 if(IsIconic(window))ShowWindow(window,SW_RESTORE);else ShowWindow(window,SW_SHOW);
 SetForegroundWindow(window);return true;
}
void stopOwnedDesktop(const fs::path& root){
 auto base=fs::absolute(root)/L".aide-data/native";auto directory=base/L"desktop";auto identityFile=directory/L"identity";auto ownerFile=base/L"desktop-status.json";realPath(root/L".aide-data");realPath(base);realPath(directory);realPath(identityFile);realPath(ownerFile);
 if(!fs::exists(directory))return;if(!fs::exists(identityFile)){auto identity=fs::weakly_canonical(root).wstring();if(!identity.empty())CharLowerBuffW(identity.data(),DWORD(identity.size()));write(identityFile,utf8(identity));}auto name=L"AideDesktop_"+wide(sha256(identityFile));Handle process;DWORD ownerPid=0;
 if(fs::exists(ownerFile)){
  auto owner=parseJson(read(ownerFile,4096));if(!owner.is_object()||owner.value("version",0)!=1||!owner.contains("pid")||!owner["pid"].is_number_unsigned()||!owner.contains("created")||!owner["created"].is_number_unsigned())throw std::runtime_error("Invalid Aide desktop process receipt; refusing to close an unverified process");
  ownerPid=owner["pid"].get<DWORD>();auto ownerCreated=owner["created"].get<uint64_t>();process.h=OpenProcess(SYNCHRONIZE|PROCESS_QUERY_LIMITED_INFORMATION,FALSE,ownerPid);
  if(process.valid()){if(nativeIdentity(process.h,ownerPid)["created"]!=ownerCreated){CloseHandle(process.h);process.h=INVALID_HANDLE_VALUE;ownerPid=0;fs::remove(ownerFile);}}
  else if(GetLastError()==ERROR_INVALID_PARAMETER){ownerPid=0;fs::remove(ownerFile);}else throw winFailure("Cannot inspect the Aide desktop process",GetLastError());
 }
 auto started=GetTickCount64(),deadline=started+90000;HWND lastWindow=nullptr;
 while(GetTickCount64()<deadline){
  auto window=FindWindowW(name.c_str(),nullptr);if(window){DWORD windowPid=0;GetWindowThreadProcessId(window,&windowPid);if(!ownerPid||windowPid==ownerPid){if(lastWindow!=window){lastWindow=window;if(IsIconic(window))ShowWindow(window,SW_RESTORE);SetForegroundWindow(window);if(!PostMessageW(window,WM_CLOSE,0,0)&&IsWindow(window))throw winFailure("Cannot request Aide desktop close",GetLastError());}}}
  if(process.valid()&&WaitForSingleObject(process.h,100)==WAIT_OBJECT_0){fs::remove(ownerFile);return;}
  if(!process.valid()&&(!lastWindow||!IsWindow(lastWindow))&&GetTickCount64()-started>=2000)return;
  Sleep(100);
 }
 throw std::runtime_error("Aide desktop did not exit within 90 seconds. Resolve any unsaved-edit prompt, then retry.");
}
int wmain(int argc,wchar_t** argv){
 SetConsoleOutputCP(CP_UTF8);WSADATA data{};if(WSAStartup(MAKEWORD(2,2),&data))return 1;
 bool pause=false,desktopAction=false;DWORD ids[2];if(GetConsoleProcessList(ids,2)==1)pause=true;
 try{
  DesktopRegistration desktopRegistration;
  fs::path root=module().parent_path();std::wstring action=L"start";std::string generation,maintenanceAction;bool noBrowser=false,force=false,dryRun=false;
  for(int i=1;i<argc;i++){
   std::wstring a=argv[i];
   if(a==L"--root"&&i+1<argc)root=fs::absolute(argv[++i]);
   else if(a==L"--generation"&&i+1<argc)generation=utf8(argv[++i]);
   else if(a==L"--maintenance-action"&&i+1<argc)maintenanceAction=utf8(argv[++i]);
   else if(a==L"--project"&&i+1<argc){auto value=utf8(argv[++i]);if(!std::regex_match(value,std::regex("[a-z0-9][a-z0-9_-]*")))throw std::runtime_error("Invalid explicit Compose project");setenvw(L"COMPOSE_PROJECT_NAME",wide(value));}
   else if(a==L"--no-browser")noBrowser=true;
   else if(a==L"--force-build")force=true;
   else if(a==L"--dry-run")dryRun=true;
   else if(a==L"--self-test")return selfTest();
   else if(a==L"--licenses"){std::cout<<embedded_json_license<<'\n'<<embedded_miniz_license<<'\n'<<embedded_helper_licenses;return 0;}
   else if(a==L"maintenance-worker"||a==L"desktop"||a==L"desktop-stop"||a==L"start-built"||a==L"build"||a==L"clean"||a==L"docker_clean"||a==L"verify"||a==L"release"||a==L"start"||a==L"stop"||a==L"status"||a==L"host-status"||a==L"host-stop"||a==L"recover-stop"||a==L"supervise"||a==L"worker-port"||a==L"worker-update"||a==L"open"||a==L"refresh-helpers"||a==L"clean-cache"||a==L"choose-directory"||a==L"confirm-directory-restart")action=a;
   else if(a==L"--maintenance-contract"){std::cout<<"aide-maintenance=2\n";return 0;}
   else if(a==L"--source-update-contract"){std::cout<<"aide-source-update=1\n";return 0;}
   else if(a==L"--launcher-contract"){std::cout<<"aide-launcher-contract=2\n";return 0;}
   else if(a==L"--windows-license-lifecycle-contract"){std::cout<<"aide-windows-license-lifecycle=1\n";return 0;}
   else if(a==L"--windows-desktop-stop-contract"){std::cout<<"aide-windows-desktop-stop=1\n";return 0;}
   else if(a==L"--windows-terminal-viewer-contract"){std::cout<<"aide-windows-terminal-viewer=1\n";return 0;}
   else if(a==L"--windows-lan-remote-access-contract"){std::cout<<"aide-windows-lan-remote-access=1\n";return 0;}
   else if(a==L"--help"){std::cout<<"aide-launcher.exe [start|stop|build|clean|docker_clean|verify|release|status|host-status|host-stop|recover-stop|supervise|open|clean-cache] [--root DIR] [--project NAME] [--no-browser] [--force-build] [--dry-run] [--licenses]\n";return 0;}
   else throw std::runtime_error("Unknown launcher argument");
  }
  if(action==L"maintenance-worker"){
   stateRoot=fs::absolute(root)/L".aide-data/native";privateDirectory(stateRoot);
   return nativeMaintenanceWorker(fs::absolute(root),generation,maintenanceAction);
  }

  desktopAction=action==L"desktop";
  if(action==L"desktop-stop"){stopOwnedDesktop(root);return 0;}
  auto compiledRoot=fs::absolute(root)/L".aide-data/native";auto compiledReceipt=compiledRoot/L"compiled-launcher.json";
  realPath(root/L".aide-data");realPath(compiledRoot);realPath(compiledReceipt);
  if(fs::exists(compiledReceipt)&&!dryRun&&action!=L"build"&&action!=L"clean"&&action!=L"host-stop"&&action!=L"recover-stop"){
   auto value=parseJson(read(compiledReceipt,4096));auto hash=value.value("sha256",""),file=value.value("file","");
   if(!digest(hash)||file!="launcher-"+hash+".exe")throw std::runtime_error("Invalid compiled native host receipt");
   auto dir=compiledRoot/L"compiled";realPath(dir);auto target=dir/wide(file);realPath(target);
   if(sha256(target)!=hash)throw std::runtime_error("Compiled native host checksum mismatch");
   if(!fs::equivalent(target,module())){
    stateRoot=compiledRoot;
    auto supports=[&](const wchar_t* flag,const char* expected){auto probe=run(target,{flag},5000);return !probe.code&&trim(probe.out)==expected;};
    bool compatible=supports(L"--launcher-contract","aide-launcher-contract=2");
    if(compatible&&(action==L"stop"||action==L"start"||action==L"start-built"||action==L"open"||action==L"desktop"))
     compatible=supports(L"--windows-license-lifecycle-contract","aide-windows-license-lifecycle=1");
    if(compatible&&action==L"stop")compatible=supports(L"--windows-desktop-stop-contract","aide-windows-desktop-stop=1");
    if(compatible&&(action==L"start"||action==L"start-built"||action==L"refresh-helpers"))
     compatible=supports(L"--windows-lan-remote-access-contract","aide-windows-lan-remote-access=1");
    // Entry points that can create a desktop must not silently select a cached
    // launcher from before the native Terminal graphics window was implemented.
    if(compatible&&(action==L"start"||action==L"start-built"||action==L"open"||action==L"desktop"))
     compatible=supports(L"--windows-terminal-viewer-contract","aide-windows-terminal-viewer=1");
    if(compatible){Args args;for(int i=1;i<argc;i++)args.push_back(argv[i]);args.insert(args.end(),{L"--root",root.wstring()});return delegateNative(target,args);}
   }
  }
  if(action==L"choose-directory")return chooseDirectory();
  if(action==L"confirm-directory-restart")return MessageBoxW(nullptr,L"Apply saved directory permissions and recreate Aide? Save your work first. Running tasks and phone connections will stop.",L"Aide directories",MB_OKCANCEL|MB_ICONWARNING|MB_DEFBUTTON2)==IDOK?0:2;
  if(force&&action!=L"build"&&action!=L"clean")throw std::runtime_error("--force-build is valid only with build or clean; start never compiles");
  if(dryRun&&(action==L"stop"||action==L"recover-stop"||action==L"build"||action==L"clean"||action==L"docker_clean"||action==L"release"||action==L"verify")){
   bool source=fs::exists(root/L".git")||(fs::exists(root/L"go.mod")&&fs::exists(root/L"Dockerfile"));if(!source&&(action==L"build"||action==L"clean"||action==L"release"))throw std::runtime_error("Source-only command is unavailable in a Release package");
   std::cout<<"Dry run: "<<utf8(action)<<"; current-installation resources only; no commands executed.\n";return 0;
  }
  if(dryRun&&action==L"start"){std::cout<<"Dry run: native environment/image validation, data preparation, current-project startup, embedded components and user-session workers; no commands executed.\n";return 0;}
  if(action==L"host-status"){
   stateRoot=fs::absolute(root)/L".aide-data/native";realPath(root/L".aide-data");realPath(stateRoot);
   auto status=fs::exists(stateRoot)?nativeControllerStatus():json{{"running",false}};
   for(auto role:{"port","update"}){auto file=stateRoot/wide(std::string("task-")+role+".json");realPath(file);if(fs::exists(file)){auto task=parseJson(read(file,8192));task["running"]=nativeAlive(task);status["tasks"][role]=task;}}
   status["stopRequired"]=fs::exists(stateRoot/L"host-stop-required");if(status["stopRequired"].get<bool>()){status["stopRequiredReason"]=aide_host::diagnostic(read(stateRoot/L"host-stop-required",8192),{},512);status["recoveryCommand"]="recover-stop";}std::cout<<status.dump(2)<<'\n';return 0;
  }
  Launcher app(root);app.noBrowser=noBrowser;app.force=force;app.openExisting=action==L"start";privateDirectory(app.root/L".aide-data");stateRoot=app.root/L".aide-data/native";privateDirectory(stateRoot);nativeStopPath=stateRoot/L"stop";
  if(action==L"start"&&!noBrowser&&!dryRun&&openOwnedDesktop(root)){
   NativeLock control(stateRoot/L"control.lock");
   if(control.owns()&&!fs::exists(nativeStopPath))app.prepareLicense();
   return 0;
  }
  if(action==L"desktop"){
   auto directory=stateRoot/L"desktop";privateDirectory(directory);auto identity=fs::weakly_canonical(app.root).wstring();if(!identity.empty())CharLowerBuffW(identity.data(),DWORD(identity.size()));auto identityFile=directory/L"identity";write(identityFile,utf8(identity));auto className=L"AideDesktop_"+wide(sha256(identityFile));
   desktopOwnership.h=CreateMutexW(nullptr,TRUE,(L"Local\\"+className).c_str());if(!desktopOwnership.valid())throw winFailure("Desktop ownership unavailable",GetLastError());
   if(GetLastError()==ERROR_ALREADY_EXISTS){CloseHandle(desktopOwnership.h);desktopOwnership.h=INVALID_HANDLE_VALUE;auto existing=FindWindowW(className.c_str(),nullptr);if(existing){ShowWindow(existing,SW_RESTORE);SetForegroundWindow(existing);}return 0;}
   FILETIME created{},exited{},kernel{},user{};if(!GetProcessTimes(GetCurrentProcess(),&created,&exited,&kernel,&user))throw std::runtime_error("Cannot identify desktop process lifetime");auto creation=(uint64_t(created.dwHighDateTime)<<32)|created.dwLowDateTime;auto ownerFile=stateRoot/L"desktop-status.json";write(ownerFile,json{{"version",1},{"pid",GetCurrentProcessId()},{"created",creation}}.dump());desktopRegistration.file=ownerFile;desktopRegistration.created=creation;desktopRegistration.pid=GetCurrentProcessId();
  }
  if(action==L"verify")return app.verify();
  if(action==L"supervise"){pause=false;SetConsoleCtrlHandler(nativeConsoleControl,TRUE);return nativeSupervise(app);}
  if(action==L"worker-port"||action==L"worker-update"){pause=false;if(!std::regex_match(generation,std::regex("[a-f0-9]{32}")))throw std::runtime_error("Missing native worker generation");return nativeWorkerLoop(app,action==L"worker-port"?"port":"update",generation);}
  if(action==L"desktop"){
   app.restore();app.engine(false);
   {
    NativeLock control(stateRoot/L"control.lock");
    if(control.owns()&&!fs::exists(nativeStopPath)&&app.healthy())app.prepareLicense();
   }
   // A full stop already owns control.lock and will retire after Compose.
   // Never block desktop exit waiting for that lock, nor stop on tab close.
   auto retireDesktop=[&](){
    NativeLock control(stateRoot/L"control.lock");
    if(control.owns())app.stopLicense();
   };
   int result;
   try{result=app.desktop();}catch(...){retireDesktop();throw;}
   retireDesktop();return result;
  }
  if(action==L"status"||action==L"open"){NativeLock lifecycle(stateRoot/L"startup.lock");if(!lifecycle.owns())throw std::runtime_error("Lifecycle is busy; use host-status for nonblocking task status");app.restore();app.engine(false);if(!app.healthy())return 1;if(action==L"status")app.noBrowser=true;else app.prepareLicense();app.browser();return 0;}
  std::unique_ptr<NativeLock> control;
  if(action==L"stop"||action==L"recover-stop"||action==L"host-stop"||action==L"clean"||action==L"docker_clean"){
   for(int i=0;i<150;i++){if(action!=L"stop"||i>0)write(nativeStopPath,"");control=std::make_unique<NativeLock>(stateRoot/L"control.lock");if(control->owns())break;control.reset();Sleep(100);}if(!control)throw std::runtime_error("Another explicit host action has not stopped yet");
   // Keep the backend available while the desktop handles its normal
   // unsaved-edit prompts, then proceed only after the owned process exits.
   if(action==L"stop"){stopOwnedDesktop(app.root);write(nativeStopPath,"");}
   nativeStopController();
  }else{control=std::make_unique<NativeLock>(stateRoot/L"control.lock");if(!control->owns())throw std::runtime_error("Another explicit native host action is active");}
  if(action==L"host-stop")return 0;
  fs::path builtHost;
  {
   NativeLock lifecycle(stateRoot/L"startup.lock");if(!lifecycle.owns())throw std::runtime_error("Another lifecycle operation owns this installation");app.restore(action!=L"stop"&&action!=L"recover-stop");
   if(action==L"stop"||action==L"recover-stop"){if(!app.stop())throw std::runtime_error("Some owned components did not confirm stop; data and stop marker retained");nativeRecoverStopBlocker(app,action==L"recover-stop");}
   else if(action==L"clean-cache")app.cleanCache(dryRun);
   else if(action==L"docker_clean")app.dockerClean();
   else if(action==L"release")app.release();
   else if(action==L"build"||action==L"clean"){app.requireSource();if(action==L"clean")app.dockerClean();fs::remove(nativeStopPath);observeNativeStop=true;builtHost=app.buildSource();fs::remove(nativeStopPath);}

   else if(action==L"refresh-helpers"){nativeCheckPreviousAgent(app);observeNativeStop=true;app.engine(false);auto cid=app.container();auto m=app.d({L"inspect",wide(cid),L"--format",L"{{.Image}}"});app.required(m,"Cannot resolve running image");app.image=trim(m.out);setenvw(L"AIDE_IMAGE",wide(app.image));app.helpers();}
   else{nativeCheckPreviousAgent(app);nativeRestoreInterruptedMarker(app);fs::remove(nativeStopPath);observeNativeStop=true;app.deferHelpers=true;app.start(action==L"start-built");if(action==L"start-built")app.tryRecycleBuildCache();if(!app.reusedRunning||app.messageLanHelperNeedsRefresh()||!nativeControllerStatus().value("running",false)){app.say("Refreshing Windows host helpers for the current launcher version.");write(stateRoot/L"helper-refresh",std::to_string(GetCurrentProcessId())+"-"+std::to_string(GetTickCount64()));}}
  }
  if(!builtHost.empty()){control.reset();Args args={L"start-built",L"--root",app.root.wstring()};if(noBrowser)args.push_back(L"--no-browser");return delegateNative(builtHost,args);}
  if(action==L"start"||action==L"start-built"){
   if(nativeStopping())throw std::runtime_error("Native startup stopped by operator");
   try{nativeLaunchController(app);}catch(const aide_host::Unsafe&){throw;}catch(const std::exception& e){app.say(std::string("Background warning: ")+e.what());}
   if(!nativeStopping())app.browser();
  }
  return 0;
 }catch(const std::exception& e){if(dynamic_cast<const aide_host::Unsafe*>(&e)&&!stateRoot.empty())try{nativeRecordStopBlocker(e.what());}catch(...){}auto message="Native host action failed: "+aide_host::diagnostic(e.what(),{},1024);std::cerr<<message<<std::endl;if(desktopAction)MessageBoxW(nullptr,wide(message).c_str(),L"Aide desktop",MB_OK|MB_ICONERROR);if(!stateRoot.empty())try{std::ofstream log(stateRoot/L"launcher.log",std::ios::app);log<<message<<std::endl;}catch(...){}if(pause){std::cerr<<"Press Enter to close...";std::cin.get();}return 1;}
}
