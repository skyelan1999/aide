package server

import (
	"context"
	"net/url"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Attribution is a hint, not authority to write. Keep a bounded in-process
// receipt for successful publications. No project contents or account names.
type workbenchWriteTarget struct {
	workspace    uint64
	source, path string
}

type workbenchWriteReceipt struct {
	target          workbenchWriteTarget
	version, digest string
}

type workbenchWrites struct {
	applying workbenchWriteTarget // protected by App.mu, approvals serialized by filesMu
	recent   [64]workbenchWriteReceipt
	cursor   int
}

func isProjectPath(name string) bool { return strings.EqualFold(path.Ext(name), ".pp") }

func (a *App) noteFileWrite(target workbenchWriteTarget, version, digest string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w := &a.workbenchWrites
	w.recent[w.cursor] = workbenchWriteReceipt{target, version, digest}
	w.cursor = (w.cursor + 1) % len(w.recent)
}

func remoteWriteTarget(c *pp365Client) workbenchWriteTarget {
	// Multiple grants on this host can refer to the same document.
	return workbenchWriteTarget{source: c.origin, path: c.doc}
}

func (a *App) noteRemoteWrite(c *pp365Client, rev string) {
	a.noteFileWrite(remoteWriteTarget(c), rev, "")
}

func (a *App) publishedHere(target workbenchWriteTarget, version string) (string, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	w := &a.workbenchWrites
	for i := 1; i <= len(w.recent); i++ {
		r := w.recent[(w.cursor+len(w.recent)-i)%len(w.recent)]
		if r.target == target && r.version == version {
			return r.digest, true
		}
	}
	return "", false
}

// files.select/revision never binds a document, reads its body, or alters
// the caller's save base. The caller rechecks the bridge and scope after I/O.
func (a *App) workbenchFileRevision(ctx context.Context, s pluginDocumentSelection, src Source, known string) (map[string]any, error) {
	a.mu.Lock()
	target := workbenchWriteTarget{a.wsRevision, s.Source, s.Path}
	applying := a.workbenchWrites.applying == target
	a.mu.Unlock()
	if applying {
		return map[string]any{"writing": true, "origin": "aide"}, nil
	}
	if src.Type != "pp365" {
		info, err := a.localFileInfo(ctx, s)
		if err != nil {
			return nil, err
		}
		info["origin"] = "file"
		if digest, ok := a.publishedHere(target, info["revision"].(string)); ok {
			info["origin"] = "aide"
			info["sameContent"] = digest != "" && digest == known
		}
		return info, nil
	}
	c, token, err := a.pp365Source(ctx, src, s.Path, false)
	if err != nil {
		return nil, err
	}
	rev, res, err := c.headRevision(ctx, token)
	if err != nil {
		return nil, err
	}
	version := c.binding + "." + rev
	info := map[string]any{"revision": version, "size": res.ContentLength, "origin": "remote"}
	if _, ok := a.publishedHere(remoteWriteTarget(c), rev); ok {
		info["origin"] = "aide"
	} else if known != "" && known != version {
		if account := workbenchAccountName(res.Header.Get("X-PP365-Updated-By")); account != "" {
			info["account"] = account
		}
	}
	if parent := res.Header.Get("X-PP365-Parent"); pp365ID.MatchString(parent) && known != "" && known != version {
		info["multiple"] = known != c.binding+"."+parent
	}
	return info, nil
}

func workbenchAccountName(encoded string) string {
	if len(encoded) > 3*254 {
		return ""
	}
	name, err := url.PathUnescape(encoded)
	if err != nil || len(name) > 254 || !utf8.ValidString(name) || strings.IndexFunc(name, func(r rune) bool {
		return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == 0x2028 || r == 0x2029
	}) >= 0 {
		return ""
	}
	return strings.TrimSpace(name)
}
