package server

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"time"
)

type localMCPPreferences struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"`
}

type localMCPAuditEvent struct {
	At        time.Time `json:"at"`
	Action    string    `json:"action"`
	Tool      string    `json:"tool,omitempty"`
	Operation string    `json:"operation,omitempty"`
	Path      string    `json:"path,omitempty"`
	Outcome   string    `json:"outcome"`
}

const localMCPAuditLimit = 200

func (a *App) localMCPSettingsPath() string {
	return filepath.Join(ConfigDir(a.dataPath), "local-mcp.json")
}

func (a *App) localMCPAuditPath() string {
	return filepath.Join(AuditDir(a.dataPath), "local-mcp-access.json")
}

func (a *App) loadLocalMCPState() {
	if data, err := os.ReadFile(a.localMCPSettingsPath()); err == nil {
		var p localMCPPreferences
		if json.Unmarshal(data, &p) == nil && p.Enabled && (p.Mode == localMCPReadOnly || p.Mode == localMCPReadWrite) {
			a.localMCP.enabled, a.localMCP.mode = p.Enabled, p.Mode
		}
	}
	if data, err := os.ReadFile(a.localMCPAuditPath()); err == nil && len(data) <= 2<<20 {
		var rows []localMCPAuditEvent
		if json.Unmarshal(data, &rows) == nil {
			a.localMCP.audit = rows[max(0, len(rows)-localMCPAuditLimit):]
		} else {
			a.localMCP.auditSaveFailed = true
		}
	} else if !os.IsNotExist(err) {
		a.localMCP.auditSaveFailed = true
	}
}

// Caller holds localMCP.mu. Persist consent only, never grants or their inputs.
func (a *App) saveLocalMCPSettings(enabled bool, mode string) error {
	return atomicJSON(a.localMCPSettingsPath(), localMCPPreferences{Enabled: enabled, Mode: mode})
}

// Caller holds localMCP.mu. Only bounded structured metadata, never raw requests or responses.
func (a *App) addLocalMCPAudit(row localMCPAuditEvent) {
	row.At = time.Now().UTC()
	a.localMCP.audit = append(a.localMCP.audit, row)
	if len(a.localMCP.audit) > localMCPAuditLimit {
		copy(a.localMCP.audit, a.localMCP.audit[1:])
		a.localMCP.audit = a.localMCP.audit[:localMCPAuditLimit]
	}
	if err := atomicJSON(a.localMCPAuditPath(), a.localMCP.audit); err != nil {
		if !a.localMCP.auditSaveFailed {
			log.Print("could not save local MCP audit log")
		}
		a.localMCP.auditSaveFailed = true
	} else {
		a.localMCP.auditSaveFailed = false
	}
}
