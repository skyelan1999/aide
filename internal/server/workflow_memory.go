package server

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
)

// memoryPath 当前工作区的项目记忆文件：<project>/.cache/aide/memory.md。
// 小秘对该文件只读（readAideMemory）；aide 是唯一可写者。
func (a *App) memoryPath() string {
	return filepath.Join(a.projectCacheDir(), "memory.md")
}

func (a *App) projectCacheDir() string {
	if a.workspaceRemoteCachePath() != "" {
		return filepath.Join(a.cacheContainer, "aide")
	}
	if a.wsConfig.Workspace.Mode != "ssh" && a.cacheContainer != "" {
		return filepath.Join(a.cacheContainer, "aide")
	}
	root := a.cacheContainer
	if root == "" {
		root = filepath.Join(a.workPath, ".cache")
	}
	if a.wsConfig.Workspace.Mode == "ssh" {
		sum := sha256.Sum256([]byte(a.wsID()))
		return filepath.Join(root, "projects", hex.EncodeToString(sum[:8]), "aide")
	}
	return filepath.Join(root, "aide")
}

// migrateLegacyAideMemory 将旧 .cache/memory.md 或全局 aide 记忆迁入当前项目 .cache/aide/。
// 全局记忆只迁移一次，避免复制到每个后续项目；旧文件保留，便于回滚。
func (a *App) migrateLegacyAideMemory() {
	dst := a.memoryPath()
	if err := os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return
	}
	marker := filepath.Join(ConfigDir(a.dataPath), "project-memory-migrated")
	if _, err := os.Stat(marker); err == nil {
		return
	}
	if _, err := os.Stat(dst); os.IsNotExist(err) {
		legacyProject := filepath.Join(filepath.Dir(a.projectCacheDir()), "memory.md")
		b, readErr := os.ReadFile(legacyProject)
		if readErr != nil || len(b) == 0 {
			b, readErr = os.ReadFile(filepath.Join(MemoryCoreDir(a.dataPath), "memory.md"))
		}
		if readErr == nil && len(b) > 0 {
			if err := os.WriteFile(dst, b, 0600); err != nil {
				return
			}
		}
	}
	_ = os.MkdirAll(filepath.Dir(marker), 0700)
	_ = os.WriteFile(marker, []byte(a.wsID()+"\n"), 0600)
}

func (a *App) readMemory() string {
	a.filesMu.Lock()
	defer a.filesMu.Unlock()
	if err := a.pullProjectCacheDir("aide"); err != nil {
		return "读取项目缓存失败: " + err.Error()
	}
	return a.readCachedProjectMemory()
}

// Context construction holds the app lock: never perform SSH I/O there.
func (a *App) readCachedProjectMemory() string {
	// 显式权限守卫（纵深防御）：aide 只读写自己的记忆区。
	if ok, reason := canAccessProjectMemory(a.projectCacheDir(), callerAide, a.memoryPath(), opRead); !ok {
		return "(" + reason + ")"
	}
	a.migrateLegacyAideMemory()
	if _, err := os.Stat(filepath.Join(a.projectCacheDir(), memoryTokenFile)); err == nil {
		store, _, err := loadMemoryTokenStore(a.projectCacheDir())
		if err != nil {
			return "(读取 token 记忆失败: " + err.Error() + ")"
		}
		return clip(store.text(), 4000) + projectKnowledgeContext(store, a.wsID())
	}
	b, err := os.ReadFile(a.memoryPath())
	if err != nil {
		return "(记忆文件为空或不存在，使用 write_memory 开始记录)"
	}
	return clip(string(b), 4000)
}
func (a *App) writeMemory(content string) string {
	a.filesMu.Lock()
	defer a.filesMu.Unlock()
	if err := a.pullProjectCacheDir("aide"); err != nil {
		return "读取项目缓存失败: " + err.Error()
	}
	if ok, reason := canAccessProjectMemory(a.projectCacheDir(), callerAide, a.memoryPath(), opWrite); !ok {
		return "(" + reason + ")"
	}
	a.migrateLegacyAideMemory()
	return a.appendTokenMemory(content)
}

// Task memory operations hold a read lock for the entire access so a
// workspace switch cannot redirect an in-flight task's memory read or write.
func (a *App) readTaskMemory(task *Task) string {
	a.workspaceConfigMu.RLock()
	defer a.workspaceConfigMu.RUnlock()
	if !a.taskWorkspaceIsCurrent(task) {
		return "工作区已变化，拒绝读取其他工作区的项目记忆"
	}
	return a.readMemory()
}

func (a *App) writeTaskMemory(task *Task, content string) string {
	a.workspaceConfigMu.RLock()
	defer a.workspaceConfigMu.RUnlock()
	if !a.taskWorkspaceIsCurrent(task) {
		return "工作区已变化，拒绝写入其他工作区的项目记忆"
	}
	return a.writeMemory(content)
}

func (a *App) taskWorkspaceIsCurrent(task *Task) bool {
	if task == nil || task.WorkspaceID == "" {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return task.WorkspaceID == a.wsID() && task.WorkspaceRev == a.wsRevision && task.WorkspaceMode == a.workspaceMode()
}

// requirementPhasePrompt 需求阶段强流程提示（注入 system prompt 末尾）。
const requirementPhasePrompt = `
【需求阶段强流程】你当前处于需求分析阶段。必须严格执行：
1. 分析用户需求，调用 create_requirement 工具创建需求文档（必须调用，不可跳过）
2. 工具会自动分配唯一编号（REQ-xxx）和文件名
3. 创建成功后，回复用户：需求编号、需求名称、文档位置
4. 不要直接回答需求内容而不建档`
