package server

import (
	"errors"
	"io"
	"os"
	"slices"
	"unicode/utf8"
)

// Installed plugins may opt into independent, atomic groups. Metadata can
// select schemas already on the plugin's surface, never authorize new tools.
type pluginToolRouting struct {
	pluginRouteMetadata
	FileFocus *pluginFileFocus  `json:"fileFocus,omitempty"`
	Skill     bool              `json:"skill,omitempty"`
	Groups    []pluginToolGroup `json:"groups,omitempty"`
}
type pluginToolGroup struct {
	Tools    []string `json:"tools"`
	Keywords []string `json:"keywords,omitempty"`
}

const maxPluginSkill = 16 << 10

func validateToolRouting(r *pluginToolRouting) error {
	if r == nil {
		return nil
	}
	if err := validatePluginRouting(&r.pluginRouteMetadata); err != nil {
		return err
	}
	if len(r.Groups) > 16 {
		return errors.New("插件工具分组过多")
	}
	seen := map[string]bool{}
	for i, g := range r.Groups {
		if len(g.Tools) == 0 || len(g.Tools) > 32 || (i == 0 && len(g.Keywords) != 0) {
			return errors.New("首组为基础工具，每组需声明 1 至 32 个工具")
		}
		if len(g.Keywords) > 0 {
			if err := validatePluginRouting(&pluginRouteMetadata{Keywords: g.Keywords}); err != nil {
				return err
			}
		}
		for _, n := range g.Tools {
			if !workbenchNamePattern.MatchString(n) || seen[n] {
				return errors.New("无效或重复的插件分组工具")
			}
			seen[n] = true
		}
	}
	if f := r.FileFocus; f != nil {
		if len(f.ReadTools) == 0 || len(r.Extensions) == 0 || len(f.ReadTools) > len(seen) || len(f.Keywords) > len(r.Keywords) {
			return errors.New("文件聚焦需要扩展名和已分组的读取工具")
		}
		for _, name := range f.ReadTools {
			if !seen[name] {
				return errors.New("无效或重复的文件读取工具")
			}
			delete(seen, name)
		}
		for _, keyword := range f.Keywords {
			if !slices.Contains(r.Keywords, keyword) {
				return errors.New("文件聚焦关键词未声明")
			}
		}
	}
	return nil
}

func (p PluginManifest) discovery() *pluginRouteMetadata {
	if p.ToolRouting != nil && validateToolRouting(p.ToolRouting) == nil {
		return &p.ToolRouting.pluginRouteMetadata
	}
	return nil
}

func (p PluginManifest) capabilityPacks(schemas []any, query string, task *Task) [][]any {
	if p.discovery() == nil || len(p.ToolRouting.Groups) == 0 {
		return [][]any{schemas}
	}
	byName := make(map[string]any, len(schemas))
	for _, s := range schemas {
		byName[pluginSchemaName(s)] = s
	}
	packs := [][]any{}
	for i, g := range p.ToolRouting.Groups {
		matched := i == 0
		for _, keyword := range g.Keywords {
			if routeContains(query, keyword) {
				matched = true
				break
			}
		}
		var pack []any
		for _, name := range g.Tools {
			if s, ok := byName[name]; ok {
				pack = append(pack, s)
				if !matched && routeContains(query, name) {
					matched = true
				}
				if task.AgentToolsSet {
					for _, allowed := range task.AgentTools {
						if allowed == name {
							matched = true
						}
					}
				}
			}
		}
		if matched {
			packs = append(packs, pack)
		}
	}
	return packs
}

func (p PluginManifest) appendRoutedPacks(task *Task, out, schemas []any, query string, seen map[string]bool, used *int, allow func(string) bool) []any {
	for _, pack := range p.capabilityPacks(schemas, query, task) {
		before := len(out)
		out = appendPluginSchemaPack(out, pack, seen, used, allow)
		if len(out) == before {
			for _, s := range pack {
				name := pluginSchemaName(s)
				if name != "" && !seen[name] && (allow == nil || allow(name)) {
					task.pluginRouteSkipped = append(task.pluginRouteSkipped, p.ID)
					return out
				}
			}
		}
	}
	return out
}

// Do not expose third-party documents through the unlocked system catalog,
// or insert their contents into a privileged instruction. A plugin serves
// its own guide through its ordinary permission-checked tool.
func pluginSkillInfo(dir string, p PluginManifest) map[string]any {
	if !p.Enabled || p.discovery() == nil || !p.ToolRouting.Skill || !pluginIDPattern.MatchString(p.ID) {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer root.Close()
	st, err := root.Lstat(p.ID)
	if err != nil || !st.IsDir() {
		return nil
	}
	sub, err := root.OpenRoot(p.ID)
	if err != nil {
		return nil
	}
	defer sub.Close()
	st, err = sub.Lstat("SKILL.md")
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > maxPluginSkill {
		return nil
	}
	f, err := sub.Open("SKILL.md")
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxPluginSkill+1))
	if err != nil || len(data) == 0 || len(data) > maxPluginSkill || !utf8.Valid(data) {
		return nil
	}
	return map[string]any{"id": "plugin:" + p.ID, "plugin": p.ID, "name": p.Name, "version": p.Version, "description": p.ToolRouting.Summary, "content": string(data), "enabled": true, "path": "SKILL.md"}
}
