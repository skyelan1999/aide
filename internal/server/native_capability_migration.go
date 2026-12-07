package server

import (
	"errors"
	"fmt"
	"log"
)

var retiredNativeCapabilityPluginIDs = map[string]bool{
	"goal": true, "todo": true, "plan": true, "feedback": true,
	"subagent": true, "workflow": true, "environment-guide": true, "skill": true,
}

func retiredNativeCapabilityPlugin(id string) bool {
	return retiredNativeCapabilityPluginIDs[id]
}

func retiredNativeCapabilityPluginError(id string) error {
	if retiredNativeCapabilityPlugin(id) {
		return fmt.Errorf("%s 已迁移为 Aide 原生能力，不再作为插件安装或管理", id)
	}
	return nil
}

// migrateNativeCapabilityPlugins copies the old Skill configuration once, then
// removes only the eight retired registry entries. Their local files, sessions,
// references, cached Skill blobs and pending receipts are left recoverable.
func (a *App) migrateNativeCapabilityPlugins() error {
	settingsChanged := false
	if !a.settings.SkillLibraryMigrated {
		a.settings.SkillLibraryMigrated = true
		settingsChanged = true
		for _, manifest := range a.pluginRegistry.Plugins {
			if manifest.ID != "skill" {
				continue
			}
			if raw, ok := manifest.Settings["repositories"].([]any); ok && len(raw) <= 4 {
				repositories := make([]string, 0, len(raw))
				valid := true
				for _, value := range raw {
					repository, ok := value.(string)
					if !ok || !skillRepoPattern.MatchString(repository) {
						valid = false
						break
					}
					repositories = append(repositories, repository)
				}
				if valid {
					a.settings.SkillLibrary.Repositories = repositories
				} else {
					log.Printf("旧技能仓库设置无效，原生技能库使用默认仓库；旧插件文件保留供恢复")
				}
			}
			if raw, ok := manifest.Settings["catalogTTLMinutes"].(float64); ok && raw >= 5 && raw <= 1440 && raw == float64(int(raw)) {
				a.settings.SkillLibrary.CatalogTTLMinutes = int(raw)
			}
			break
		}
		if len(a.settings.SkillLibrary.Repositories) == 0 {
			a.settings.SkillLibrary.Repositories = []string{"openai/skills", "anthropics/skills"}
		}
		if a.settings.SkillLibrary.CatalogTTLMinutes == 0 {
			a.settings.SkillLibrary.CatalogTTLMinutes = 60
		}
	}
	if settingsChanged {
		if err := atomicJSON(SettingsPath(a.dataPath), a.settings); err != nil {
			return fmt.Errorf("保存原生技能库设置失败：%w", err)
		}
	}
	kept := a.pluginRegistry.Plugins[:0]
	removed := map[string]bool{}
	for _, manifest := range a.pluginRegistry.Plugins {
		if retiredNativeCapabilityPlugin(manifest.ID) {
			removed[manifest.ID] = true
			continue
		}
		kept = append(kept, manifest)
	}
	if len(removed) == 0 {
		return nil
	}
	for _, existing := range a.pluginRegistry.RemovedBuiltins {
		delete(removed, existing)
	}
	for id := range removed {
		a.pluginRegistry.RemovedBuiltins = append(a.pluginRegistry.RemovedBuiltins, id)
	}
	a.pluginRegistry.Plugins = kept
	if err := a.savePluginRegistry(); err != nil {
		return fmt.Errorf("移除已迁移插件注册失败：%w", err)
	}
	return nil
}

var errNativeCapabilityPluginRetired = errors.New("该能力已内置到 Aide，不再通过插件调用")
