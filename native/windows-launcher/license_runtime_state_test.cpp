#include "license_runtime_state.hpp"
#include <cassert>

int main(){
 using namespace aide_license;
 const std::string current(64,'a'),old(64,'b');
 const std::string earliest="dabbfb7a07528afe4b03f2a307ab6607c792421903c20f3ca2a883e5edd17e4d";
 const std::string previous="747162412d5ef56386ee1c1770fb65e85fe6b2bc642b7d3fb3f1f4d17fd8b524";
 assert(legacyIdle(earliest,"",true,true,false,false));
 assert(legacyIdle(previous,previous,true,true,true,true));
 assert(!legacyIdle(current,current,true,true,true,true));
 assert(!legacyIdle(previous,earliest,true,true,true,true));
 assert(!legacyIdle(previous,previous,true,true,true,false));
 assert(!legacyIdle(previous,previous,true,true,false,false));
 assert(!legacyIdle(earliest,"",false,true,false,false));
 assert(!legacyIdle(earliest,"",true,false,false,false));
 assert(!legacyIdle(earliest,"",true,true,true,false));
 assert(classifyRuntime(current,current,0)==RuntimeState::Current);
 assert(classifyRuntime(current,old,1)==RuntimeState::Retirable);
 assert(classifyRuntime(current,old,0)==RuntimeState::Legacy);
 assert(classifyRuntime(current,"",1)==RuntimeState::Legacy);
 assert(classifyRuntime(current,std::string(64,'z'),1)==RuntimeState::Legacy);
 assert(classifyRuntime("","",1)==RuntimeState::Legacy);
}
