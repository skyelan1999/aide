package server

import "aide/internal/approvaltier"

// 命令风险分级已下沉到 internal/approvaltier：分级规则、git 只读硬化、破坏性
// 模式与环境变量外传检测都是纯函数；只有“助手私有区”依赖本包路径常量，通过
// Policy 注入。这里保留服务端沿用的名字与薄封装，审批/沙箱/意图各处调用点不变。

// ApprovalTier 是 api 与回执沿用的类型别名。
type ApprovalTier = approvaltier.Tier

const (
	ApprovalTierReadOnly  = approvaltier.ReadOnly
	ApprovalTierReview    = approvaltier.Review
	ApprovalTierProtected = approvaltier.Protected
)

var shellApprovalPolicy = approvaltier.Policy{AssistantZone: shellTouchesAssistantZone}

func shellApprovalTier(command string) (ApprovalTier, string) {
	return shellApprovalPolicy.Classify(command)
}

func shellIsProvenReadOnly(command string) bool {
	return shellApprovalPolicy.ProvenReadOnly(command)
}

func gitReadOnlyCommand(command string) (string, bool) {
	return approvaltier.GitReadOnlyCommand(command)
}

func shellBlocked(command string) (string, bool) {
	return approvaltier.DestructiveReason(command)
}

func hasShellWord(low, w string) bool {
	return approvaltier.IsShellWord(low, w)
}
