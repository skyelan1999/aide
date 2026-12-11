package workspacefs

import "errors"

// Kind 是容器内虚拟根的词汇。取值与 server 的 root(which) 参数一致，
// 以便调用方把 HTTP 查询参数直接交给 ParseKind，不需要在 server 里再维护一份
// 字符串常量。
type Kind string

const (
	// KindWorkspace 主工作区根（切换工作区时替换）。
	KindWorkspace Kind = "workspace"
	// KindContext /context 常驻参考根（切换工作区时不替换、不关闭）。
	KindContext Kind = "context"
	// KindLocal /local 宿主机目录挂载根。
	KindLocal Kind = "local"
)

// ErrUnknownRoot 与 server 既有文案一致：未知根目录。
var ErrUnknownRoot = errors.New("未知根目录")

// ParseKind 解析 root 参数的取值。空串沿用“默认工作区”的既有语义。
// "mount:" 前缀由调用方先行处理（挂载根需要 App 状态），不进本函数。
func ParseKind(which string) (Kind, error) {
	switch which {
	case "", string(KindWorkspace):
		return KindWorkspace, nil
	case string(KindContext):
		return KindContext, nil
	case string(KindLocal):
		return KindLocal, nil
	}
	return "", ErrUnknownRoot
}

// Mode 是工作区后端模式。取值来自 workspace-config.json 的 workspace.mode，
// 与本包外的字符串比较保持一致。
type Mode string

const (
	ModeLocal Mode = "local"
	ModeSSH   Mode = "ssh"
)

// IsRemote 判断该模式是否走远程（SFTP）后端。
func IsRemote(mode string) bool { return Mode(mode) == ModeSSH }
