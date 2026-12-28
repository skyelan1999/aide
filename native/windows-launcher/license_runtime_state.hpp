#pragma once
#include <string>

namespace aide_license {
enum class RuntimeState { Unavailable, Current, Retirable, Legacy };

inline bool runtimeDigest(const std::string& value){
 if(value.size()!=64)return false;
 for(char c:value)if(!((c>='0'&&c<='9')||(c>='a'&&c<='f')))return false;
 return true;
}

// Called only after an authenticated health check.
inline RuntimeState classifyRuntime(const std::string& expected,const std::string& running,int retireProtocol){
 if(runtimeDigest(expected)&&running==expected)return RuntimeState::Current;
 if(runtimeDigest(expected)&&runtimeDigest(running)&&retireProtocol==1)return RuntimeState::Retirable;
 return RuntimeState::Legacy;
}
}
