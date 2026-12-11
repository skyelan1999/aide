package workspacefs

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Roots 是路径解析需要的全部根信息，显式传入而不是从宿主对象上读字段：
// 这样规则可以在不构造 App 的情况下被测试，也不会把 a.mu 带进纯计算。
type Roots struct {
	// HostLocal 是宿主机上被授权的可访问根（容器的 /local 对应它）。
	HostLocal string
	// WorkPath 是容器内工作区路径（/workspace 对应它）。
	WorkPath string
	// LocalMount 是本地根在容器内的挂载点，通常是 /local。
	LocalMount string
	// ContextMount 是参考根在容器内的挂载点，通常是 /context。
	ContextMount string
}

// ResolveContainerPath 把用户填写的路径翻译为容器路径，并返回展示路径（用户原样输入）。
//
// 规则（顺序敏感，与既有实现一致）：
//  1. `~/x` 展开为 HostLocal/x；
//  2. 容器虚拟前缀 /workspace、/context、/local 必须整段匹配且不越界；
//  3. Windows 盘符路径（Docker Desktop 传来的 C:\\Users\\…）按 POSIX 词法比较后映射回 LocalMount；
//  4. 其余相对路径相对 WorkPath，且不得越出；
//  5. 其余绝对路径必须落在 HostLocal 内，再映射到 LocalMount。
//
// mount: 前缀与技能缓存目录不属于本函数：它们依赖宿主配置，调用方先处理。
func ResolveContainerPath(roots Roots, p string) (string, string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", "", nil
	}
	if strings.HasPrefix(p, "~/") {
		p = strings.TrimRight(roots.HostLocal, "/") + strings.TrimPrefix(p, "~")
	}
	if strings.HasPrefix(p, "/workspace") {
		if joined, ok := JoinWithin(roots.WorkPath, "/workspace", p); ok {
			return joined, p, nil
		}
		return "", "", fmt.Errorf("路径 %s 越出工作区根", p)
	}
	if strings.HasPrefix(p, "/context") {
		if joined, ok := JoinWithin(roots.ContextMount, "/context", p); ok {
			return joined, p, nil
		}
		return "", "", fmt.Errorf("路径 %s 越出参考根", p)
	}
	if strings.HasPrefix(p, "/local") {
		if joined, ok := JoinWithin(roots.LocalMount, "/local", p); ok {
			return joined, p, nil
		}
		return "", "", fmt.Errorf("路径 %s 越出本地根", p)
	}
	// 容器运行在 Linux，但 Windows Docker Desktop 会把 AIDE_HOST_LOCAL 传成
	// C:\\Users\\name 这类宿主机路径。filepath 在 Linux 下会把它误判为相对路径，
	// 造成工作区落到仓库内的字面量 "C:\\Users…" 目录。这里用 POSIX 词法路径
	// 比较 Windows 盘符路径，再映射回已绑定的本地根。
	if isWindowsAbs(p) {
		base := normalizeWindows(roots.HostLocal)
		candidate := normalizeWindows(p)
		basePrefix := strings.TrimRight(base, "/")
		if strings.EqualFold(candidate, base) || strings.EqualFold(candidate, basePrefix) {
			return roots.LocalMount, p, nil
		}
		if !strings.HasPrefix(strings.ToLower(candidate), strings.ToLower(basePrefix)+"/") {
			return "", "", fmt.Errorf("路径 %s 不在可访问范围内（本机目录根：%s）", p, roots.HostLocal)
		}
		rel := candidate[len(basePrefix)+1:]
		return filepath.Join(roots.LocalMount, filepath.FromSlash(rel)), p, nil
	}
	if !strings.HasPrefix(p, "/") {
		joined := filepath.Join(roots.WorkPath, filepath.FromSlash(p))
		rel, err := filepath.Rel(roots.WorkPath, joined)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", "", fmt.Errorf("相对路径 %s 越出工作区", p)
		}
		return joined, p, nil
	}
	rel, err := filepath.Rel(roots.HostLocal, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("路径 %s 不在可访问范围内（本机目录根：%s）", p, roots.HostLocal)
	}
	return filepath.Join(roots.LocalMount, rel), p, nil
}

func isWindowsAbs(value string) bool {
	return len(value) >= 3 &&
		((value[0] >= 'a' && value[0] <= 'z') || (value[0] >= 'A' && value[0] <= 'Z')) &&
		value[1] == ':' && (value[2] == '\\' || value[2] == '/')
}

func normalizeWindows(value string) string {
	value = strings.ReplaceAll(value, "\\", "/")
	for strings.Contains(value, "//") {
		value = strings.ReplaceAll(value, "//", "/")
	}
	if len(value) == 2 && value[1] == ':' {
		return value + "/"
	}
	return strings.TrimRight(value, "/")
}
