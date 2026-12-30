package server

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode"
)

// One local account per Aide data directory. Its display name can change.
// The opaque project identity is independent of messaging, licensing, source
// credentials and the location of the workspace. No network access is needed.
func (a *App) projectActor() (map[string]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.vault == nil || !a.vault.Unlocked() {
		return nil, errors.New("请先解锁 Aide 账号")
	}
	file := filepath.Join(a.dataPath, "auth", "project-actor.json")
	data, err := os.ReadFile(file)
	var id string
	if os.IsNotExist(err) {
		id = newID()
		err = atomicJSON(file, id)
	} else if err == nil {
		err = json.Unmarshal(data, &id)
	}
	if err != nil || !pp365ID.MatchString(id) {
		return nil, errors.New("无法读取本机 Aide 项目身份，请检查账号数据")
	}
	name := projectDisplayName(a.settings.UserName)
	if name == "" {
		name = "本机 Aide · " + id[:6]
	}
	return map[string]string{"name": name, "id": "aide-" + id}, nil
}

func projectDisplayName(name string) string {
	name = strings.TrimSpace(name)
	if len(name) > 160 || strings.IndexFunc(name, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == 0x2028 || r == 0x2029
	}) >= 0 {
		return ""
	}
	return name
}
