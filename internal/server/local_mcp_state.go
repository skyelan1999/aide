package server

import (
	"bufio"
	"encoding/json"
	"fmt"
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
	Lifetime         string    `json:"lifetime,omitempty"`
	GrantedTools     []string  `json:"grantedTools,omitempty"`
	At               time.Time `json:"at"`
	Action           string    `json:"action"`
	Tool             string    `json:"tool,omitempty"`
	Operation        string    `json:"operation,omitempty"`
	Path             string    `json:"path,omitempty"`
	Outcome          string    `json:"outcome"`
	ConnectionID     string    `json:"connectionId,omitempty"`
	Name             string    `json:"name,omitempty"`
	Software         string    `json:"software,omitempty"`
	Tags             []string  `json:"tags,omitempty"`
	Mode             string    `json:"mode,omitempty"`
	Peer             string    `json:"peer,omitempty"`
	SessionID        string    `json:"sessionId,omitempty"`
	RequestID        string    `json:"requestId,omitempty"`
	ClientName       string    `json:"clientName,omitempty"`
	ClientVersion    string    `json:"clientVersion,omitempty"`
	DurationMS       int64     `json:"durationMs,omitempty"`
	ReferenceID      string    `json:"referenceId,omitempty"`
	Version          string    `json:"version,omitempty"`
	RequestBytes     int       `json:"requestBytes,omitempty"`
	ResultBytes      int       `json:"resultBytes,omitempty"`
	PreviousName     string    `json:"previousName,omitempty"`
	PreviousSoftware string    `json:"previousSoftware,omitempty"`
	PreviousTags     []string  `json:"previousTags,omitempty"`
}

const localMCPAuditLimit = 2000
const localMCPAuditBytes = 8 << 20
const localMCPAuditArchives = 3

func (a *App) localMCPSettingsPath() string {
	return filepath.Join(ConfigDir(a.dataPath), "local-mcp.json")
}
func (a *App) localMCPAuditPath() string {
	return filepath.Join(AuditDir(a.dataPath), "local-mcp-access.jsonl")
}
func (a *App) loadLocalMCPState() {
	if data, err := os.ReadFile(a.localMCPSettingsPath()); err == nil {
		var p localMCPPreferences
		if json.Unmarshal(data, &p) == nil && p.Enabled && (p.Mode == localMCPReadOnly || p.Mode == localMCPReadWrite) {
			a.localMCP.enabled, a.localMCP.mode = p.Enabled, p.Mode
		}
	}
	a.localMCP.permanent = map[string]localMCPPersistent{}
	a.localMCP.connections = map[string]*localMCPGrant{}
	if data, err := os.ReadFile(a.localMCPConnectionsPath()); err == nil {
		var rows []localMCPPersistent
		if len(data) > 1<<20 || json.Unmarshal(data, &rows) != nil || len(rows) > 64 {
			a.localMCP.connectionsLoadFailed = true
		} else {
			for _, row := range rows {
				if row.ID != "" {
					a.localMCP.permanent[row.ID] = row
				}
			}
		}
	} else if !os.IsNotExist(err) {
		a.localMCP.connectionsLoadFailed = true
	}
	path := a.localMCPAuditPath()
	for i := localMCPAuditArchives; i >= 0; i-- {
		p := path
		if i > 0 {
			p = fmt.Sprintf("%s.%d", path, i)
		}
		f, err := os.Open(p)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			a.localMCP.auditSaveFailed = true
			continue
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 4096), 64<<10)
		for scanner.Scan() {
			var row localMCPAuditEvent
			if json.Unmarshal(scanner.Bytes(), &row) != nil {
				a.localMCP.auditSaveFailed = true
				continue
			}
			a.appendLocalMCPAuditMemory(row)
		}
		if scanner.Err() != nil {
			a.localMCP.auditSaveFailed = true
		}
		f.Close()
	}
	// Import the previous bounded JSON log once, keeping the original intact.
	if _, err := os.Stat(path); os.IsNotExist(err) && len(a.localMCP.audit) == 0 {
		legacy := filepath.Join(AuditDir(a.dataPath), "local-mcp-access.json")
		if data, err := os.ReadFile(legacy); err == nil && len(data) <= 2<<20 {
			var rows []localMCPAuditEvent
			if json.Unmarshal(data, &rows) == nil {
				for _, row := range rows {
					a.appendLocalMCPAuditMemory(row)
				}
				var lines []byte
				for _, row := range a.localMCP.audit {
					b, err := json.Marshal(row)
					if err == nil {
						lines = append(append(lines, b...), '\n')
					}
				}
				if len(lines) > 0 && atomicJSONBytes(path, lines) != nil {
					a.localMCP.auditSaveFailed = true
				}
			} else {
				a.localMCP.auditSaveFailed = true
			}
		}
	}
}

// Caller holds localMCP.mu.
func (a *App) saveLocalMCPSettings(enabled bool, mode string) error {
	return atomicJSON(a.localMCPSettingsPath(), localMCPPreferences{Enabled: enabled, Mode: mode})
}
func (a *App) appendLocalMCPAuditMemory(row localMCPAuditEvent) {
	a.localMCP.audit = append(a.localMCP.audit, row)
	if len(a.localMCP.audit) > localMCPAuditLimit {
		a.localMCP.audit = a.localMCP.audit[len(a.localMCP.audit)-localMCPAuditLimit:]
	}
}
func rotateLocalMCPAudit(path string) error {
	if err := os.Remove(fmt.Sprintf("%s.%d", path, localMCPAuditArchives)); err != nil && !os.IsNotExist(err) {
		return err
	}
	for i := localMCPAuditArchives - 1; i >= 0; i-- {
		src := path
		if i > 0 {
			src = fmt.Sprintf("%s.%d", path, i)
		}
		if err := os.Rename(src, fmt.Sprintf("%s.%d", path, i+1)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}
func (a *App) persistLocalMCPAudit(row localMCPAuditEvent) error {
	path := a.localMCPAuditPath()
	if st, err := os.Stat(path); err == nil && st.Size() >= localMCPAuditBytes {
		if err := rotateLocalMCPAudit(path); err != nil {
			return err
		}
	}
	b, err := json.Marshal(row)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// Caller holds localMCP.mu. Log metadata only, never bearer tokens or payloads.
func (a *App) addLocalMCPAudit(row localMCPAuditEvent) {
	row.At = time.Now().UTC()
	a.appendLocalMCPAuditMemory(row)
	if err := a.persistLocalMCPAudit(row); err != nil {
		if !a.localMCP.auditSaveFailed {
			log.Print("could not save local MCP audit log")
		}
		a.localMCP.auditSaveFailed = true
	} else {
		a.localMCP.auditSaveFailed = false
	}
}
