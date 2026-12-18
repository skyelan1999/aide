// Test-only bridge host. The real applications test runs only on GitHub's
// disposable Windows runners; this executable never starts with a real token.
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <winsock2.h>
#include <windows.h>
#include <propidl.h>
#include <objidl.h>
#include <gdiplus.h>
#include <cstdlib>
#include <memory>
#include <string>
#include <iostream>
#include <stdexcept>
#include "../native/windows-launcher/third_party/json.hpp"
#define AIDE_COMPUTER_BRIDGE_REAL_APPS_TEST
using json=nlohmann::json;
static std::wstring wide(const std::string& value){
 if(value.empty())return {};
 int n=MultiByteToWideChar(CP_UTF8,MB_ERR_INVALID_CHARS,value.data(),int(value.size()),nullptr,0);
 if(!n)throw std::runtime_error("Invalid UTF-8");
 std::wstring out(size_t(n),0);MultiByteToWideChar(CP_UTF8,MB_ERR_INVALID_CHARS,value.data(),int(value.size()),out.data(),n);return out;
}
static std::string utf8(const std::wstring& value){
 if(value.empty())return {};
 int n=WideCharToMultiByte(CP_UTF8,WC_ERR_INVALID_CHARS,value.data(),int(value.size()),nullptr,0,nullptr,nullptr);
 if(!n)throw std::runtime_error("Invalid UTF-16");
 std::string out(size_t(n),0);WideCharToMultiByte(CP_UTF8,WC_ERR_INVALID_CHARS,value.data(),int(value.size()),out.data(),n,nullptr,nullptr);return out;
}
#include "../native/windows-launcher/computer_bridge.hpp"
int main(){
 try{
  const char* hosted=getenv("RUNNER_ENVIRONMENT");
  const char* actions=getenv("GITHUB_ACTIONS");
  if(!hosted||std::string(hosted)!="github-hosted"||!actions||std::string(actions)!="true")return 2;
  const char* token=getenv("AIDE_ACCEPTANCE_BRIDGE_TOKEN");
  if(!token||std::string(token).size()!=64)return 2;
  const wchar_t* profile=_wgetenv(L"AIDE_ACCEPTANCE_CHROME_PROFILE");
  if(!profile||!*profile)return 2;
  aide_desktop::computerBridgeTestChromeProfile=profile;
  aide_desktop::ComputerBridge bridge(token);bridge.start();
  std::cout<<"READY"<<std::endl;
  std::string stop;std::getline(std::cin,stop);bridge.stop();return 0;
 }catch(const std::exception& error){std::cerr<<error.what()<<std::endl;return 1;}
}
