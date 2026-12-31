package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type presenceHint struct {
	View    string `json:"view"`
	Group   string `json:"group,omitempty"`
	Item    string `json:"item,omitempty"`
	Field   string `json:"field,omitempty"`
	Label   string `json:"label"`
	Typing  bool   `json:"typing,omitempty"`
	Preview string `json:"preview,omitempty"`
	Start   int    `json:"start,omitempty"`
	End     int    `json:"end,omitempty"`
}

func (h presenceHint) valid() bool {
	if h.View == "" || h.Label == "" || len(h.View) > 64 || len(h.Group) > 256 || len(h.Item) > 256 || len(h.Field) > 128 || len(h.Label) > 512 || len(h.Preview) > 512 || h.Start < 0 || h.End < h.Start || h.End > 1<<30 || (!h.Typing && h.Preview != "") {
		return false
	}
	for _, v := range []string{h.View, h.Group, h.Item, h.Field, h.Label, h.Preview} {
		if !utf8.ValidString(v) || strings.IndexFunc(v, func(r rune) bool {
			return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == 0x2028 || r == 0x2029
		}) >= 0 {
			return false
		}
	}
	return true
}

type presencePeer struct {
	Account     string       `json:"account"`
	DisplayName string       `json:"displayName,omitempty"`
	PeerID      string       `json:"peerId,omitempty"`
	Hint        presenceHint `json:"hint"`
}

// A transient lane independent of the serialized document/save bridge. Owned
// by the live window, including across renewal. Guarded by App.mu.
type workbenchPresence struct {
	client string
	seq    uint64
	busy   bool
	local  *localPresence
}

type localPresence struct {
	target workbenchWriteTarget
	hint   presenceHint
	until  time.Time
}

func (a *App) callWorkbenchPresence(w http.ResponseWriter, r *http.Request, req workbenchBridgeRequest, b *pluginWorkbenchBridge) {
	id, key := r.PathValue("id"), r.PathValue("instance")
	var in struct {
		Seq    uint64        `json:"seq"`
		Path   string        `json:"path"`
		Source string        `json:"source"`
		Hint   *presenceHint `json:"hint"`
	}
	raw, _ := json.Marshal(req.Arguments)
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) > 12288 || dec.Decode(&in) != nil || in.Seq == 0 || in.Hint != nil && !in.Hint.valid() ||
		len(in.Path) > 2048 || in.Path == "." || validTransferPath(in.Path) != nil || path.Clean(in.Path) != in.Path || !a.workbenchFileSourceCurrent(in.Source) {
		fail(w, 400, errors.New("invalid file presence"))
		return
	}
	s, err := workbenchFileSelection(in.Source, in.Path)
	if err != nil {
		fail(w, 400, err)
		return
	}
	a.mu.Lock()
	var allowed bool
	for _, p := range a.pluginRegistry.Plugins {
		if p.ID == id && p.Workbench != nil {
			allowed = workbenchFileAccessMatches(p.Workbench.FileAccess, s.Path)
			break
		}
	}
	src, _ := a.findSource(s.Source)
	name := projectDisplayName(a.settings.UserName)
	slot := &b.presence
	if !allowed || a.pluginWorkbenchBridges[key] != b || (s.Source != "" && src.Type != "pp365") || slot.busy || in.Seq <= slot.seq {
		a.mu.Unlock()
		fail(w, 403, errors.New("presence scope or sequence invalid"))
		return
	}
	if slot.client == "" {
		slot.client = newID()
	}
	slot.seq, slot.busy = in.Seq, true
	slot.local = nil
	a.mu.Unlock()
	defer func() { a.mu.Lock(); slot.busy = false; a.mu.Unlock() }()
	writing := in.Hint != nil && in.Hint.Typing
	identity, err := a.pluginDocumentIdentity(s, writing)
	if err != nil {
		fail(w, 403, errors.New("file access denied"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	target := workbenchWriteTarget{b.Revision, s.Source, s.Path}
	scope := "local"
	peers := []presencePeer{}
	if src.Type == "pp365" {
		var c *pp365Client
		var token string
		c, token, err = a.pp365Source(ctx, src, s.Path, writing)
		if err == nil && !c.presenceSupported.Load() {
			// Never send draft text to older deployments. A fresh authorized HEAD
			// still lets two local windows collaborate on the same reference.
			_, _, err = c.headRevision(ctx, token)
		}
		if err == nil {
			if c.presenceSupported.Load() {
				scope = "remote"
				peers, err = c.exchangePresence(ctx, token, slot.client, in.Seq, in.Hint, name)
			} else {
				target = remoteWriteTarget(c)
			}
		}
	} else {
		_, err = a.localFileInfo(ctx, s)
	}
	current, e := a.pluginDocumentIdentity(s, writing)
	if err != nil || e != nil || identity != current || !a.workbenchFileSourceCurrent(in.Source) || ctx.Err() != nil {
		fail(w, 409, errors.New("file presence unavailable"))
		return
	}
	a.mu.Lock()
	live, e := a.workbenchBridgeLocked(id, key, false)
	if e != nil || live != b {
		a.mu.Unlock()
		fail(w, 403, errors.New("workbench scope changed"))
		return
	}
	if scope == "local" {
		now := time.Now()
		if in.Hint != nil {
			row := &localPresence{target, *in.Hint, now.Add(8 * time.Second)}
			slot.local = row
			time.AfterFunc(8*time.Second, func() {
				a.mu.Lock()
				defer a.mu.Unlock()
				if slot.local == row {
					slot.local = nil
				}
			})
		}
		for _, other := range a.pluginWorkbenchBridges {
			row := other.presence.local
			if other != b && other.Ticket.ID == id && other.Revision == b.Revision && other.Ticket.Gen == b.Ticket.Gen && row != nil && row.target == target && now.Before(row.until) && now.Before(other.Expires) {
				peers = append(peers, presencePeer{Account: "本机 Aide", DisplayName: name, Hint: row.hint, PeerID: hash([]byte(other.presence.client))[:16]})
			}
		}
	}
	a.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	jsonOut(w, 200, map[string]any{"requestId": req.RequestID, "status": "result", "result": map[string]any{"scope": scope, "peers": peers}})
}

func (c *pp365Client) exchangePresence(ctx context.Context, token, client string, seq uint64, hint *presenceHint, name string) ([]presencePeer, error) {
	input := map[string]any{"client": client, "seq": seq, "hint": hint}
	if hint != nil && c.presenceNames.Load() && name != "" {
		input["displayName"] = name
	}
	body, _ := json.Marshal(input)
	res, err := c.do(ctx, http.MethodPost, "/v1/documents/"+c.doc+"/presence", token, body, "")
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var result struct {
		Peers []presencePeer `json:"peers"`
	}
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 384<<10)).Decode(&result) != nil || len(result.Peers) > 64 {
		return nil, errPP365Auth
	}
	for i, p := range result.Peers {
		result.Peers[i].DisplayName = projectDisplayName(p.DisplayName)
		if len(p.PeerID) > 32 {
			result.Peers[i].PeerID = ""
		}
		if !p.Hint.valid() || p.Account == "" || len(p.Account) > 254 || strings.IndexFunc(p.Account, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
			return nil, errPP365Auth
		}
	}
	return result.Peers, nil
}
