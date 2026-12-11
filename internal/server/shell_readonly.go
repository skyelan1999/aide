package server

import "aide/internal/shellcmd"

// 字面 shell 分析器已下沉到 internal/shellcmd：解析、逐段只读判定与旧版白名单
// 都是纯函数，不依赖 App 状态。这里只保留服务端沿用的名字与薄封装，避免在
// 审批、执行、审计各处大范围改名。

// ShellCommandAnalysis / ShellCommandSegment 是 API 与审计回执沿用的类型别名。
type ShellCommandAnalysis = shellcmd.Analysis
type ShellCommandSegment = shellcmd.Segment

func analyzeShellCommand(command string) ShellCommandAnalysis {
	return shellcmd.Analyze(command)
}

func readOnlyAllowed(command string) bool {
	return shellcmd.ReadOnlyAllowed(command)
}

func literalShellCommands(command string) ([][]string, []string, bool) {
	return shellcmd.LiteralCommands(command)
}

func legacyReadOnlyAllowed(command string) bool {
	return shellcmd.LegacyReadOnlyAllowed(command)
}
