package server

import (
	"bytes"
	"embed"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const systemSkillsPath = "/aide-system-skills"

// System Skills are product-owned, read-only instructions adapted to Aide's
// tools and permissions. They are embedded in the server and copied into its
// private data directory so the existing bounded reference reader can expose
// them without adding another file-reading path.
//
//go:embed system_skills/*/SKILL.md
var systemSkillsFiles embed.FS

type systemSkillInfo struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Path        string `json:"path"`
	Content     string `json:"content,omitempty"`
}

var systemSkillCatalog = []systemSkillInfo{
	{Slug: "review-agent", Name: "代码审查", Description: "对指定改动做只读、缺陷优先的完整审查。"},
	{Slug: "create-statusline", Name: "状态指标设计", Description: "把任务状态或运行指标设计为 Aide 可用的界面扩展，并保护敏感信息。"},
	{Slug: "match-settings-to-the-task", Name: "任务策略匹配", Description: "根据任务深度、速度和成本目标选择 Aide 策略，并保留用户控制权。"},
	{Slug: "skill-creator", Name: "Skill 创作", Description: "创建结构清晰、可复用且权限边界明确的 Agent Skill。"},
	{Slug: "skill-installer", Name: "Skill 搜索与安装", Description: "通过 Aide 技能库搜索、固定版本并准备只读引用。"},
	{Slug: "aide-docs", Name: "Aide 官方文档", Description: "依据 Aide 项目文档、当前源码和对应版本证据回答 Aide 使用与开发问题。"},
	{Slug: "imagegen", Name: "图像生成", Description: "通过 Aide 原生图像生成能力制作并核对文字生成的图片。"},
}

func systemSkillDocuments() []systemSkillInfo {
	items := make([]systemSkillInfo, 0, len(systemSkillCatalog))
	for _, entry := range systemSkillCatalog {
		entry.Path = entry.Slug + "/SKILL.md"
		items = append(items, entry)
	}
	return items
}

func (a *App) ensureBundledSystemSkills() error {
	data, err := os.OpenRoot(a.dataPath)
	if err != nil {
		return err
	}
	defer data.Close()
	cache, err := ensureSystemSkillDirectory(data, "cache")
	if err != nil {
		return err
	}
	defer cache.Close()
	skills, err := ensureSystemSkillDirectory(cache, "skills")
	if err != nil {
		return err
	}
	defer skills.Close()
	system, err := ensureSystemSkillDirectory(skills, "system")
	if err != nil {
		return err
	}
	defer system.Close()

	for _, entry := range systemSkillCatalog {
		if strings.ContainsAny(entry.Slug, "/\\") || entry.Slug == "." || entry.Slug == ".." {
			return errors.New("bundled Skill identifier is invalid")
		}
		directory, err := ensureSystemSkillDirectory(system, entry.Slug)
		if err != nil {
			return err
		}
		document, err := systemSkillsFiles.ReadFile(filepath.ToSlash(filepath.Join("system_skills", entry.Slug, "SKILL.md")))
		if err != nil {
			directory.Close()
			return err
		}
		if existing, readErr := readSystemSkillFile(directory, "SKILL.md"); readErr == nil && bytes.Equal(existing, document) {
			directory.Close()
			continue
		} else if readErr == nil {
			info, statErr := directory.Lstat("SKILL.md")
			if statErr != nil || !info.Mode().IsRegular() {
				directory.Close()
				return errors.New("bundled Skill target is not a regular file")
			}
		} else if !errors.Is(readErr, os.ErrNotExist) {
			directory.Close()
			return readErr
		}
		temp := ".aide-skill-" + newID()
		file, err := directory.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0400)
		if err == nil {
			_, err = file.Write(document)
			closeErr := file.Close()
			if err == nil {
				err = closeErr
			}
		}
		if err == nil {
			err = directory.Rename(temp, "SKILL.md")
		}
		if err != nil {
			_ = directory.Remove(temp)
			directory.Close()
			return err
		}
		if err = directory.Chmod("SKILL.md", 0400); err != nil {
			directory.Close()
			return err
		}
		directory.Close()
	}
	return nil
}

func readSystemSkillFile(root *os.Root, name string) ([]byte, error) {
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(file)
}

func (a *App) resolveAideSystemSkillsPath(p string) (string, bool, error) {
	if p != systemSkillsPath {
		return "", false, nil
	}
	return filepath.Join(a.dataPath, "cache", "skills", "system"), true, nil
}

func ensureSystemSkillDirectory(parent *os.Root, name string) (*os.Root, error) {
	info, err := parent.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		if err = parent.Mkdir(name, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		info, err = parent.Lstat(name)
	}
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("bundled Skill directory is not a real directory")
	}
	return parent.OpenRoot(name)
}

func (a *App) bundledSystemSkills(withContent bool) []systemSkillInfo {
	items := systemSkillDocuments()
	if !withContent {
		return items
	}
	for i := range items {
		content, err := systemSkillsFiles.ReadFile(filepath.ToSlash(filepath.Join("system_skills", items[i].Slug, "SKILL.md")))
		if err == nil {
			items[i].Content = string(content)
		}
	}
	return items
}
