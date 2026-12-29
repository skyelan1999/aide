#pragma once
// Pure planning shared with POSIX fixtures: never execute output or change tags.
#include <map>
#include <regex>
#include <sstream>
#include <string>
namespace aide_build_sources {
using Values=std::map<std::string,std::string>;
inline bool uncredentialedPipIndex(const std::string& index){
 // The public builder arg must not carry userinfo, queries or fragments.
 if(index.find_first_of("?#\\")!=index.npos)return false;
 for(unsigned char c:index)if(c<=32||c==127)return false;
 return std::regex_match(index,std::regex("https?://[^/@]+(/.*)?"));
}
// Digest of the multi-architecture index, verified against Docker Hub.
// Only the fallback bootstrap image is pinned here. Do not create engine tags.
inline const std::string kitMirror="docker.m.daocloud.io/moby/buildkit:buildx-stable-1@sha256:806a47f64ca083ba5729962932a9a5221cce2caf09948e20e671161835091f0c";
inline const std::string kitDefault="moby/buildkit:buildx-stable-1";
inline const std::string mirror="docker.m.daocloud.io/library/";

inline bool pullFailure(const std::string& message){
 static const std::regex network(R"(failed to (resolve source metadata|authorize|fetch (anonymous |oauth )?token|do request)|pull access denied|unexpected status from (HEAD|GET)|429 Too Many Requests|toomanyrequests|TLS handshake timeout|timeout (exceeded )?(while )?awaiting (response )?headers|request canceled while waiting for connection|i/o timeout|context deadline exceeded|connection (timed out|refused|reset)|no such host|temporary failure in name resolution|network is unreachable|unexpected EOF|: EOF|50[0234] (bad gateway|gateway timeout|service unavailable|internal server error))",std::regex::icase);
 static const std::regex denied("no space left|checksum mismatch|digest mismatch|certificate signed by unknown|x509:|failed to verify|out of memory",std::regex::icase);
 return !std::regex_search(message,denied)&&std::regex_search(message,network);
}
// Bind each error to its own BuildKit vertex. A cancelled parallel stage
// or a RUN step mentioning another image must not select a registry.
inline std::string failedPulls(const std::string& output){
 std::map<std::string,std::string> vertices;
 static const std::regex step(R"(^#([0-9]+) )");
 static const std::regex hint(R"((load metadata for | FROM |pulling image |resolve (docker\.io|docker\.m\.daocloud\.io)/))",std::regex::icase);
 static const std::regex error(R"((ERROR|error:|failed to solve:|failed to build:|Error response from daemon))");
 std::istringstream lines(output);
 std::string line,errors;
 while(std::getline(lines,line)){
  std::smatch match;
  bool numbered=std::regex_search(line,match,step);
  if(numbered&&std::regex_search(line,hint))vertices[match[1]]=line;
  if(!std::regex_search(line,error)||!pullFailure(line))continue;
  if(numbered)errors+=vertices[match[1]]+"\n";
  errors+=line+"\n";
 }
 return errors;
}

// A private registry may use exactly the same names and tags.
inline bool mentionsImage(const std::string& errors,const std::string& image,bool library){
 auto qualified=library?"(docker[.]io/|library/|docker[.]io/library/|docker[.]m[.]daocloud[.]io/library/)?":"(docker[.]io/)?";
 auto ref=image;
 for(size_t i=0;(i=ref.find('.',i))!=ref.npos;i+=3)ref.replace(i,1,"[.]");
 return std::regex_search(errors,std::regex(std::string(R"((^|[\s"'=]))")+qualified+ref+R"(($|[\s,:@"']|[.]{3}))"));
}
inline bool kitFailure(const std::string& output){
 auto errors=failedPulls(output);
 return mentionsImage(errors,kitDefault,false)||errors.find("https://registry-1.docker.io/v2/moby/buildkit/manifests/buildx-stable-1")!=errors.npos;
}

inline Values bases(const std::string& dockerfile,const Values& arguments,const std::string& errors,bool preferChina){
 Values result;
 for(auto key:{"PYTHON_BASE","NODE_BASE","GO_BASE"}){
  std::string ref;auto supplied=arguments.find(key);
  if(supplied!=arguments.end())ref=supplied->second;
  else {std::smatch match;if(std::regex_search(dockerfile,match,std::regex(std::string("(^|\\n)ARG ")+key+"=([^\\r\\n ]+)")))ref=match[2];}
  if(ref.empty())continue;
  const bool domestic=ref.rfind(mirror,0)==0;
  std::string canonical=domestic?ref.substr(mirror.size()):ref;
  for(auto prefix:{"docker.io/library/","docker.io/","library/"})if(canonical.rfind(prefix,0)==0){canonical=canonical.substr(std::string(prefix).size());break;}
  if(!std::regex_match(canonical,std::regex("(python|node|golang)(:[A-Za-z0-9_.-]+)?(@sha256:[a-f0-9]{64})?")))continue;
  if(preferChina){
   if(!domestic&&supplied==arguments.end())result[key]=mirror+canonical;
   continue;
  }
  if(!mentionsImage(errors,canonical,true))continue;
  result[key]=domestic?canonical:mirror+canonical;
 }
 return result;
}
inline Values fallback(const std::string& output,const std::string& dockerfile,const Values& arguments){
 auto disabled=arguments.find("AIDE_CN_SOURCE_FALLBACK");if(disabled!=arguments.end()&&disabled->second=="0")return {};
 auto errors=failedPulls(output);
 return errors.empty()?Values{}:bases(dockerfile,arguments,errors,false);
}
}
