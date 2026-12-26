package server

import (
	"context"
	"strings"
	"sync"
)

// Stage receipts bind proposals to bytes actually read by the host for this
// plugin invocation. A plugin cannot create a receipt by supplying a hash.
type pluginStageReceiptKey struct{}
type pluginStageReceipts struct {
	mu       sync.Mutex
	versions map[string]Change
	projects map[string]projectReadReceipt
}

func (r *pluginStageReceipts) remember(source, p string, b []byte) {
	if validateTextContent(b) != nil {
		return
	}
	key := p
	if source != "" {
		key = sourceVersionKey(source, p)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.versions == nil {
		r.versions = map[string]Change{}
	}
	r.versions[key] = Change{Path: p, BaseHash: hash(b), Before: workspaceReadPreview(b, int64(len(b)))}
}

func (r *pluginStageReceipts) withVersions(old map[string]Change) map[string]Change {
	r.mu.Lock()
	defer r.mu.Unlock()
	versions := make(map[string]Change, len(old)+len(r.versions))
	for k, v := range old {
		versions[k] = v
	}
	for k, v := range r.versions {
		versions[k] = v
	}
	return versions
}

func pluginProposalSource(p map[string]any) {
	if source, ok := p["source"].(string); ok {
		source = strings.TrimPrefix(source, "source:")
		if source == "workspace" || source == "" {
			delete(p, "source")
		} else {
			p["source"] = source
		}
	}
}

func stagedPluginSource(ctx context.Context, ar knowledgeArea, p string, b []byte) {
	receipts, _ := ctx.Value(pluginStageReceiptKey{}).(*pluginStageReceipts)
	if receipts == nil {
		return
	}
	if ar.source != "" {
		receipts.remember(ar.source, p, b)
	} else if ar.root == "workspace" {
		receipts.remember("", p, b)
	}
}
