package server

import (
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
)

const marketGiteeGitAPI = "https://gitee.com/api/v5/repos/" + marketGiteeRepository + "/git/"

type marketGiteeTreeEntry struct {
	Path string `json:"path"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
	Size int64  `json:"size"`
}

// Access is serialized by marketMu. Retain only the most recent commit's
// tree to avoid repeating the anonymous API request for each large package.
type marketGiteeTreeCache struct {
	revision string
	entries  map[string]marketGiteeTreeEntry
}

func (c *marketGiteeTreeCache) object(ctx context.Context, client *http.Client, revision string, p marketPlugin) (string, error) {
	if c.revision != revision || c.entries == nil {
		raw, err := pluginFetch(ctx, client, marketGiteeGitAPI+"trees/"+revision+"?recursive=1", 4<<20)
		if err != nil {
			return "", fmt.Errorf("读取国内市场 Git 文件目录失败：%w", err)
		}
		var tree struct {
			Truncated bool                   `json:"truncated"`
			Tree      []marketGiteeTreeEntry `json:"tree"`
		}
		if json.Unmarshal(raw, &tree) != nil || tree.Truncated || len(tree.Tree) == 0 {
			return "", errors.New("国内市场 Git 文件目录无效")
		}
		entries := make(map[string]marketGiteeTreeEntry, len(tree.Tree))
		for _, entry := range tree.Tree {
			if _, exists := entries[entry.Path]; exists || entry.Path == "" {
				return "", errors.New("国内市场 Git 文件目录含重复或空路径")
			}
			entries[entry.Path] = entry
		}
		c.revision, c.entries = revision, entries
	}
	entry, ok := c.entries[p.Package]
	if !ok || entry.Type != "blob" || entry.Size != p.Bytes || !marketRevision.MatchString(entry.SHA) {
		return "", errors.New("国内市场 Git 包信息与目录不符")
	}
	return entry.SHA, nil
}

// Gitee's raw endpoint can require a login for large files. Its public Git
// object API can serve the same bytes. Resolve only the requested path in the
// pinned commit and keep the catalog's SHA-256 verification at the call site.
func (c *marketGiteeTreeCache) blob(ctx context.Context, client *http.Client, revision string, p marketPlugin) ([]byte, error) {
	limit := int64(maxPluginBundle)
	if p.BundledPackage != nil {
		limit = maxBundledPlugin
	}
	if !marketRevision.MatchString(revision) || p.Bytes <= 0 || p.Bytes > limit {
		return nil, errors.New("国内市场包信息无效")
	}
	object, err := c.object(ctx, client, revision, p)
	if err != nil {
		return nil, err
	}
	// Allow JSON framing and line breaks while bounding the encoded response.
	encoded := int64(base64.StdEncoding.EncodedLen(int(p.Bytes)))
	raw, err := pluginFetch(withPluginDownloadProgress(ctx, 0), client, marketGiteeGitAPI+"blobs/"+object, encoded+encoded/8+65536)
	if err != nil {
		return nil, fmt.Errorf("读取国内市场 Git 包失败：%w", err)
	}
	var blob struct {
		SHA      string `json:"sha"`
		Size     int64  `json:"size"`
		Encoding string `json:"encoding"`
		Content  []byte `json:"content"`
	}
	if json.Unmarshal(raw, &blob) != nil || blob.SHA != object || blob.Size != p.Bytes ||
		blob.Encoding != "base64" || int64(len(blob.Content)) != p.Bytes {
		return nil, errors.New("国内市场 Git 包内容无效")
	}
	h := sha1.New()
	fmt.Fprintf(h, "blob %d%c", len(blob.Content), 0)
	h.Write(blob.Content)
	if hex.EncodeToString(h.Sum(nil)) != object {
		return nil, errors.New("国内市场 Git 包对象摘要不匹配")
	}
	return blob.Content, nil
}
