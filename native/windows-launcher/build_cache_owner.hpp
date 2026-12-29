#pragma once
#include <string>
#include <vector>
#include "third_party/json.hpp"

namespace aide_build_cache {
using nlohmann::json;
// Older Buildx versions may omit the JSON shape or repeat a name across
// contexts. In either case skip cleanup rather than guessing which node owns it.
inline bool ownedBuilder(const std::vector<json>& builders,const std::string& name,const std::string& context,bool running){
 const json* match=nullptr;
 for(const auto& item:builders){
  if(!item.is_object()||item.value("Name","")!=name)continue;
  if(match)return false;
  match=&item;
 }
 if(!match||match->value("Driver","")!="docker-container"||match->value("Dynamic",true)||
    !match->contains("Nodes")||!(*match)["Nodes"].is_array()||(*match)["Nodes"].size()!=1)return false;
 const auto& node=(*match)["Nodes"][0];
 if(!node.is_object()||node.value("Name","")!=name+"0"||node.value("Endpoint","")!=context)return false;
 auto status=node.value("Status","");
 if(running)return status=="running";
 auto image=node.value("DriverOpts",json::object()).value("image","");
 return (status=="inactive"||status=="stopped")&&(image.empty()||image=="moby/buildkit:buildx-stable-1");
}
inline bool runningBuilder(const std::vector<json>& builders,const std::string& name,const std::string& context){
 return ownedBuilder(builders,name,context,true);
}
}
