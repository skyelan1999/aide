#include "license_runtime_state.hpp"
#include <cassert>

int main(){
 using namespace aide_license;
 const std::string current(64,'a'),old(64,'b');
 assert(classifyRuntime(current,current,0)==RuntimeState::Current);
 assert(classifyRuntime(current,old,1)==RuntimeState::Retirable);
 assert(classifyRuntime(current,old,0)==RuntimeState::Legacy);
 assert(classifyRuntime(current,"",1)==RuntimeState::Legacy);
 assert(classifyRuntime(current,std::string(64,'z'),1)==RuntimeState::Legacy);
 assert(classifyRuntime("","",1)==RuntimeState::Legacy);
}
