// Package workspacefs 收纳工作区文件访问中不依赖 App 图的纯规则：
// 相对路径策略、容器根/模式词汇、文本内容策略，以及本地 os.Root 之上的
// 读/stat/列目录原语。
//
// 这里的代码不接触 *server.App、a.mu、a.settings、a.dataPath，因此可以被
// 其它包单独测试与复用。远程（SSH/SFTP）分发、审批与写路径不在本包范围内：
// 那些语义仍留在 server，本包只提供它们需要的那部分判断。
package workspacefs
