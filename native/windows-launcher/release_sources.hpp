#pragma once
#include "third_party/json.hpp"
#include <array>
#include <regex>
#include <vector>
#include <string>
#include <stdexcept>

namespace aide_releases {
inline const std::string github = "https://github.com/skyelan1999/aide/releases/download/";
inline const std::string atomgit = "https://atomgit.com/skyelan/aide/releases/download/";
inline const std::string gitee = "https://gitee.com/skyelan/aide/releases/download/";
struct Package {
 std::string tag, url, hash;
};

// Use versions, not mirror publication timestamps. Never combine platforms or tags.
inline const std::string githubApi = "https://api.github.com/repos/skyelan1999/aide/releases?per_page=100";
inline const std::string atomgitApi = "https://api.atomgit.com/api/v5/repos/skyelan/aide/releases?per_page=100";
inline const std::string giteeApi = "https://gitee.com/api/v5/repos/skyelan/aide/releases?per_page=100";
struct Source {std::string api, download;};
inline const std::array<Source,3> sources{{{githubApi,github},{atomgitApi,atomgit},{giteeApi,gitee}}};

// Keep the selected tag, architecture, filename and checksum on every retry.
inline std::vector<std::string> downloadURLs(const std::string& url){
 std::vector<std::string> result{url};
 for(size_t i=0;i<sources.size();++i){
  const auto& root=sources[i].download;
  if(url.rfind(root,0)!=0)continue;
  for(size_t j=i+1;j<sources.size();++j)result.push_back(sources[j].download+url.substr(root.size()));
  break;
 }
 return result;
}

template<class Reader>
inline Package latest(Reader read,const std::string& arch){
 const std::regex version(R"(^v([0-9]{1,8})\.([0-9]{1,8})\.([0-9]{1,8})\.([0-9]{1,8})(?:-RC([0-9]{1,8}))?$)");
 const std::regex sha("^sha256:[a-f0-9]{64}$");
 std::array<int,5> best{};
 Package selected;
 for(const auto& source:sources){
  const bool domestic=source.api!=githubApi;
  const nlohmann::json items=read(source.api);
  if(!items.is_array())continue;
  for(const auto& release:items){
   if(!release.is_object() || (release.contains("draft") && release["draft"]!=false) ||
      !release.contains("tag_name") || !release["tag_name"].is_string() ||
      !release.contains("assets") || !release["assets"].is_array())continue;
   auto published=[&](const char* key){return release.contains(key)&&release[key].is_string()&&!release[key].get_ref<const std::string&>().empty();};
   if(!published("published_at")&&!(domestic&&published("created_at")))continue;
   std::string tag=release["tag_name"].get<std::string>();
   std::smatch m;
   if(!std::regex_match(tag,m,version))continue;
   std::array<int,5> score{};
   for(int i=0;i<5;i++)score[i]=m[i+1].matched?std::stoi(m[i+1].str()):100000000;
   if(!selected.tag.empty() && score<=best)continue;
   auto name="aide-"+tag+"-full-linux-"+arch+".zip";
   auto url=source.download+tag+"/"+name;
   for(const auto& asset:release["assets"]){
    if(!asset.is_object() || !asset.contains("name") || asset["name"]!=name ||
       !asset.contains("browser_download_url") || asset["browser_download_url"]!=url ||
       !asset.contains("digest") || !asset["digest"].is_string())continue;
    auto hash=asset["digest"].get<std::string>();
    if(!std::regex_match(hash,sha))continue;
    selected={tag,url,hash};best=score;
   }
  }
  if(!selected.tag.empty())return selected;
 }
 throw std::runtime_error("No verified official full Release package");
}
}
