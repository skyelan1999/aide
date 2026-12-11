package workspacefs

import (
	"errors"
	"path/filepath"
	"strings"
)

// 文案与 server 侧原实现逐字一致：这些错误会直接透出到 HTTP 400 与工具结果。
var (
	// ErrRelativePathRequired 空串、反斜杠或绝对路径。
	ErrRelativePathRequired = errors.New("需要工作区内的相对路径")
	// ErrPathUnreachable 含 .. 或落在保留目录内。
	ErrPathUnreachable = errors.New("路径不可访问")
)

// reservedParts 是不允许作为路径分段出现的名字：上跳与助手自有数据目录。
var reservedParts = map[string]struct{}{
	"..":            {},
	".git":          {},
	".data":         {},
	".aide-data":    {},
	".env":          {},
	"docker-images": {},
}

// CleanRel 校验工作区相对路径。它只做词法判断，不接触文件系统：
// 空串、反斜杠、以 / 开头的绝对路径一律拒绝；任何分段命中保留名也拒绝。
// 调用方仍需保证最终打开操作被根句柄（os.Root）限制在根内。
func CleanRel(p string) error {
	if p == "" || strings.Contains(p, `\`) || strings.HasPrefix(p, "/") {
		return ErrRelativePathRequired
	}
	for _, part := range strings.Split(p, "/") {
		if _, bad := reservedParts[part]; bad {
			return ErrPathUnreachable
		}
	}
	return nil
}

// JoinWithin 把容器虚拟路径 p（/workspace、/context、/local 前缀）映射到
// 宿主/容器实际目录 base 下，并复核 Join 结果仍在 base 内。
//
// 两个边界条件都必须成立：
//   - 前缀必须整段匹配：/workspaceXYZ 不算 /workspace；
//   - p == prefix 时映射到 base 本身；
//   - Join 后经 filepath.Rel 复核，不得越出 base（防 .. 与符号化路径）。
//
// 返回 ok=false 表示不匹配或越界，调用方据此给出自己的错误文案
// （“路径 %s 越出工作区根”等），因此本函数不返回 error。
func JoinWithin(base, prefix, p string) (string, bool) {
	if p != prefix && !strings.HasPrefix(p, prefix+"/") {
		return "", false
	}
	joined := filepath.Join(base, filepath.FromSlash(strings.TrimPrefix(p, prefix)))
	rel, err := filepath.Rel(base, joined)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return joined, true
}
