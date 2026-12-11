package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

const maxWorkbenchHTML = 2 << 20
const workbenchCSP = "default-src 'none'; script-src 'unsafe-inline' blob:; style-src 'unsafe-inline'; img-src data: blob:; media-src blob:; connect-src 'none'; worker-src blob:; frame-src 'none'; object-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'; sandbox allow-scripts allow-downloads"

type pluginWorkbenchTicket struct {
	ID, Base string
	Bridge   string
	Digest   [32]byte
	Gen      int64
	Expires  time.Time
}

var workbenchExtensionPattern = regexp.MustCompile(`^\.[a-z][a-z0-9]{0,11}$`)

var workbenchNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,63}$`)

func validatePluginWorkbench(w *PluginWorkbench) error {
	if w == nil || w.Protocol != 1 || len([]rune(w.Title)) < 1 || len([]rune(w.Title)) > 64 || !validWorkbenchHTMLPath(w.Entry) {
		return errors.New("插件工作台声明无效")
	}
	if err := validatePluginWorkbenchWindows(w.Windows); err != nil {
		return err
	}
	if w.OnDeviceSpeech && !w.Microphone {
		return errors.New("on-device speech requires the explicit microphone capability")
	}
	if w.HostComponent != "" && w.HostComponent != "codex-bridge" {
		return errors.New("unknown host component")
	}
	if w.Viewer != nil && w.Viewer.Protocol != 1 {
		return errors.New("unsupported workbench viewer protocol")
	}
	if w.TerminalOutput != 0 && w.TerminalOutput != 1 {
		return errors.New("unsupported Terminal output protocol")
	}
	if err := validateWorkbenchFileAccess(w.FileAccess); err != nil {
		return err
	}
	if err := validatePluginFileHandler(w.FileHandler); err != nil {
		return err
	}
	if w.CloseBehavior != "" && w.CloseBehavior != "detach" {
		return errors.New("invalid workbench close behavior")
	}
	if len(w.Tools) > 16 {
		return errors.New("too many workbench tools")
	}
	if len(w.FileExtensions) > 8 {
		return errors.New("too many workbench file extensions")
	}
	extensions := map[string]bool{}
	for _, extension := range w.FileExtensions {
		if !workbenchExtensionPattern.MatchString(extension) || extensions[extension] {
			return errors.New("invalid or duplicate workbench file extension")
		}
		extensions[extension] = true
	}
	seen := map[string]bool{}
	for _, tool := range w.Tools {
		if !workbenchNamePattern.MatchString(tool) || seen[tool] {
			return errors.New("invalid or duplicate workbench tool")
		}
		seen[tool] = true
	}
	return nil
}

func validWorkbenchHTMLPath(entry string) bool {
	if len(entry) > 160 || path.Clean(entry) != entry || !strings.HasSuffix(entry, ".html") || strings.ContainsAny(entry, "\\:\x00") {
		return false
	}
	for _, part := range strings.Split(entry, "/") {
		if part == "" || strings.HasPrefix(part, ".") {
			return false
		}
	}
	return true
}

// Caller holds a.mu. The plugin must remain registered and enabled. No arbitrary asset routes.
func (a *App) workbenchEntryLocked(id string) (dir string, entry string, err error) {
	if !pluginIDPattern.MatchString(id) {
		return "", "", errors.New("插件标识无效")
	}
	var spec *PluginWorkbench
	for _, p := range a.pluginRegistry.Plugins {
		if p.ID == id && p.Enabled {
			spec = p.Workbench
			break
		}
	}
	if validatePluginWorkbench(spec) != nil {
		return "", "", errors.New("插件未启用或未声明工作台")
	}
	return filepath.Join(a.pluginsPath, id), spec.Entry, nil
}

func (a *App) workbenchPageLocked(id string) ([]byte, error) {
	dir, entry, err := a.workbenchEntryLocked(id)
	if err != nil {
		return nil, err
	}
	b, e := retryWorkbenchPageRead(func() ([]byte, error) {
		return readPluginWorkbenchPage(dir, entry)
	})
	if e != nil {
		return nil, e
	}
	if id == "professional-workflow" {
		if !a.pwEnabledLocked() {
			return nil, errors.New("PW signed manifest identity invalid")
		}
		if err := verifyPWWorkbenchPage(dir, b); err != nil {
			return nil, err
		}
	}
	return b, nil
}

func (a *App) workbenchDigestLocked(id string) ([sha256.Size]byte, error) {
	if id != "terminal" {
		page, err := a.workbenchPageLocked(id)
		if err != nil {
			return [sha256.Size]byte{}, err
		}
		return sha256.Sum256(page), nil
	}
	dir, entry, err := a.workbenchEntryLocked(id)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	// Keep checking the current bytes on each call without materializing the HTML.
	return retryWorkbenchPageRead(func() ([sha256.Size]byte, error) {
		file, err := openPluginWorkbenchPage(dir, entry)
		if err != nil {
			return [sha256.Size]byte{}, err
		}
		defer file.Close()
		hash := sha256.New()
		var buffer [32 << 10]byte
		n, err := io.CopyBuffer(hash, io.LimitReader(file, maxWorkbenchHTML+1), buffer[:])
		if err != nil {
			return [sha256.Size]byte{}, err
		}
		if n == 0 || n > maxWorkbenchHTML {
			return [sha256.Size]byte{}, errors.New("工作台 HTML 无效或过大")
		}
		var digest [sha256.Size]byte
		hash.Sum(digest[:0])
		return digest, nil
	})
}

func retryWorkbenchPageRead[T any](read func() (T, error)) (T, error) {
	var zero T
	for attempt := 0; attempt < 3; attempt++ {
		page, err := read()
		if err == nil {
			return page, nil
		}
		if !errors.Is(err, syscall.EIO) {
			return zero, err
		}
		if attempt == 2 {
			return zero, fmt.Errorf("工作台文件读取发生 I/O 错误，请稍后重试: %w", err)
		}
		time.Sleep(25 * time.Millisecond)
	}
	panic("unreachable")
}

func openPluginWorkbenchPage(dir, entry string) (*os.File, error) {
	info, e := os.Lstat(dir)
	if e != nil {
		return nil, e
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("插件目录无效")
	}
	current := dir
	for _, part := range strings.Split(entry, "/") {
		current = filepath.Join(current, part)
		i, e := os.Lstat(current)
		if e != nil {
			return nil, e
		}
		if i.Mode()&os.ModeSymlink != 0 {
			return nil, errors.New("工作台不允许符号链接")
		}
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return nil, e
	}
	defer root.Close()
	f, e := root.Open(entry)
	if e != nil {
		return nil, e
	}
	st, e := f.Stat()
	if e != nil {
		f.Close()
		return nil, e
	}
	if !st.Mode().IsRegular() || st.Size() > maxWorkbenchHTML {
		f.Close()
		return nil, errors.New("工作台 HTML 无效或过大")
	}
	return f, nil
}

func readPluginWorkbenchPage(dir, entry string) ([]byte, error) {
	f, e := openPluginWorkbenchPage(dir, entry)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, maxWorkbenchHTML+1))
	if e != nil {
		return nil, e
	}
	if len(b) == 0 || len(b) > maxWorkbenchHTML {
		return nil, errors.New("工作台 HTML 无效或过大")
	}
	return b, nil
}
func (a *App) openPluginWorkbench(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Document *pluginDocumentSelection `json:"document,omitempty"`
	}
	if r.ContentLength != 0 {
		if err := decode(w, r, &in); err != nil {
			return
		}
	}
	var document *pluginDocumentBinding
	if in.Document != nil {
		var e error
		document, e = a.bindPluginDocument(r.Context(), r.PathValue("id"), *in.Document)
		if e != nil {
			fail(w, 403, e)
			return
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	lock := a.loadLockStateLocked()
	if lock.Locked {
		fail(w, 403, errors.New("请先解锁工作台"))
		return
	}
	id := r.PathValue("id")
	page, e := a.workbenchPageLocked(id)
	if e != nil {
		fail(w, 400, e)
		return
	}
	if a.pluginWorkbenchTickets == nil {
		a.pluginWorkbenchTickets = map[string]pluginWorkbenchTicket{}
	}
	now := time.Now()
	for key, t := range a.pluginWorkbenchTickets {
		if now.After(t.Expires) {
			delete(a.pluginWorkbenchTickets, key)
		}
	}
	if len(a.pluginWorkbenchTickets) >= 8 {
		fail(w, 429, errors.New("打开请求过多，请稍后重试"))
		return
	}
	secret := make([]byte, 32)
	if _, e = rand.Read(secret); e != nil {
		fail(w, 500, e)
		return
	}
	ticket := hex.EncodeToString(secret)
	a.pluginWorkbenchTickets[ticket] = pluginWorkbenchTicket{ID: id, Base: a.managementBaseLocked("plugins", id), Digest: sha256.Sum256(page), Gen: lock.Gen, Expires: now.Add(time.Minute)}
	response := map[string]any{"url": "/plugin-workbench/" + ticket, "protocol": 1}
	for _, p := range a.pluginRegistry.Plugins {
		if p.ID == id && p.Workbench != nil && ((p.ID == "codex-bridge" && p.Workbench.HostComponent == "codex-bridge") || len(p.Workbench.Tools) > 0 || p.Workbench.FileAccess != nil || document != nil || p.Workbench.ProjectMessages || p.Workbench.MobileCapture || p.Workbench.Viewer != nil || p.Workbench.Geolocation || len(p.Workbench.Windows) > 0 || (p.Workbench.Microphone && p.Workbench.OnDeviceSpeech) || (p.ID == "professional-workflow" && p.Workbench.ProfessionalWorkflow)) {
			if a.pluginWorkbenchBridges == nil {
				a.pluginWorkbenchBridges = map[string]*pluginWorkbenchBridge{}
			}
			for key, b := range a.pluginWorkbenchBridges {
				if now.After(b.Expires) {
					if b.Cancel != nil {
						b.Cancel()
					}
					disposePluginDocument(b.Document)
					delete(a.pluginWorkbenchBridges, key)
				}
			}
			if len(a.pluginWorkbenchBridges) >= 8 {
				delete(a.pluginWorkbenchTickets, ticket)
				fail(w, 429, errors.New("too many workbench instances"))
				return
			}
			bridge := &pluginWorkbenchBridge{Document: document, Ticket: a.pluginWorkbenchTickets[ticket], Revision: a.wsRevision, Package: a.pluginPackageDigestLocked(id), Expires: now.Add(30 * time.Minute), Seen: map[string]bool{}, Proposals: map[string]string{}}
			bridge.TerminalOutput = id == "terminal" && a.terminalOutputEnabledLocked(bridge.Package)
			if id == "terminal" && p.Workbench.Viewer != nil {
				if page, err := a.readTerminalViewerWindow(); err == nil {
					bridge.ViewerWindow = sha256.Sum256(page)
				}
			}
			windows := a.workbenchWindowGrantsLocked(p, bridge)
			a.pluginWorkbenchBridges[ticket] = bridge
			t := a.pluginWorkbenchTickets[ticket]
			t.Bridge = ticket
			a.pluginWorkbenchTickets[ticket] = t
			tools := append([]string{}, p.Workbench.Tools...)
			bridgeResponse := map[string]any{"protocol": 1, "instanceId": ticket, "tools": tools, "document": document != nil, "fileAccess": p.Workbench.FileAccess != nil, "professionalWorkflow": p.Workbench.ProfessionalWorkflow && p.ID == "professional-workflow", "hostComponent": p.Workbench.HostComponent == "codex-bridge" && p.ID == "codex-bridge", "projectMessages": p.Workbench.ProjectMessages, "viewer": p.Workbench.Viewer != nil, "viewerWindow": bridge.ViewerWindow != [32]byte{}, "terminalOutput": bridge.TerminalOutput, "mobileCaptureVersion": 3, "mobileCapture": p.Workbench.MobileCapture && optionalFeatureEnabled("mobile-capture")}
			if len(windows) != 0 {
				bridgeResponse["windows"] = windows
			}
			response["bridge"] = bridgeResponse
			break
		}
	}
	jsonOut(w, 200, response)
}
func (a *App) servePluginWorkbench(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	defer a.mu.Unlock()
	key := r.PathValue("ticket")
	ticket, ok := a.pluginWorkbenchTickets[key]
	delete(a.pluginWorkbenchTickets, key)
	lock := a.loadLockStateLocked()
	if !ok || time.Now().After(ticket.Expires) || lock.Locked || lock.Gen != ticket.Gen || a.managementBaseLocked("plugins", ticket.ID) != ticket.Base {
		http.Error(w, "Workbench request expired or revoked", 403)
		return
	}
	page, e := a.workbenchPageLocked(ticket.ID)
	if e != nil || sha256.Sum256(page) != ticket.Digest {
		http.Error(w, "Workbench changed; reopen it", 409)
		return
	}
	csp := workbenchCSP
	if a.workbenchViewerLocked(ticket.ID) {
		// sandboxed workbench documents have an opaque origin, so 'self' cannot
		// match the host. Pin the exact origin instead of opening the policy.
		scheme := "https"
		if r.TLS == nil {
			scheme = "http"
		}
		if forwarded := strings.ToLower(strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])); forwarded == "https" || forwarded == "http" {
			scheme = forwarded
		}
		origin := scheme + "://" + r.Host
		csp = strings.Replace(csp, "connect-src 'none'", "connect-src "+origin+" ws://"+r.Host+" wss://"+r.Host, 1)
	}
	if b := a.pluginWorkbenchBridges[ticket.Bridge]; b != nil {
		b.Ready = true
		if b.Document != nil {
			csp = strings.Replace(csp, "script-src 'unsafe-inline'", "script-src 'unsafe-inline' 'wasm-unsafe-eval'", 1)
		}
	}
	w.Header().Set("Content-Security-Policy", csp)
	w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), usb=(), serial=(), clipboard-read=(), clipboard-write=()")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Write(page)
}
