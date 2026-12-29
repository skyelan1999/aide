#pragma once
#include <string>

namespace aide_license {
enum class RuntimeState { Unavailable, Current, Retirable, Legacy };

inline bool runtimeDigest(const std::string& value){
 if(value.size()!=64)return false;
 for(char c:value)if(!((c>='0'&&c<='9')||(c>='a'&&c<='f')))return false;
 return true;
}

// Exact payloads bundled with pre-retire Aide. New releases must use the
// authenticated retire protocol, never a generic process-name fallback.
enum class LegacyVersion { Unknown, WithoutCounters, WithCounters };
inline LegacyVersion legacyVersion(const std::string& hash) {
 if(hash=="dabbfb7a07528afe4b03f2a307ab6607c792421903c20f3ca2a883e5edd17e4d"||
    hash=="ddb7cd16b78e81910ccf0045740fd674730c00b237a87179b3d775e4eba6dfe2")return LegacyVersion::WithoutCounters;
 if(hash=="e9600b413ef83d0dd7fd2be63690a43f3079623c4952c84137323e80ef454c35"||
    hash=="747162412d5ef56386ee1c1770fb65e85fe6b2bc642b7d3fb3f1f4d17fd8b524")return LegacyVersion::WithCounters;
 return LegacyVersion::Unknown;
}
inline bool legacyIdle(const std::string& actual,const std::string& claimed,bool backendStopped,
                       bool connectionsIdle,bool hasQueues,bool queuesIdle){
 auto version=legacyVersion(actual);
 if(!backendStopped||!connectionsIdle||version==LegacyVersion::Unknown)return false;
 if(!claimed.empty()&&claimed!=actual)return false;
 return hasQueues?queuesIdle:version==LegacyVersion::WithoutCounters;
}

// Called only after an authenticated health check.
inline RuntimeState classifyRuntime(const std::string& expected,const std::string& running,int retireProtocol){
 if(runtimeDigest(expected)&&running==expected)return RuntimeState::Current;
 if(runtimeDigest(expected)&&runtimeDigest(running)&&retireProtocol==1)return RuntimeState::Retirable;
 return RuntimeState::Legacy;
}
}
