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

const marketAtomGitGitAPI = marketAtomGitAPI + "git/"

type marketAtomGitTreeEntry struct {
	Path string `json:"path"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
}

// AtomGit paginates recursive trees and omits blob sizes from tree entries.
// Access is serialized by marketMu. Retain pages for the current pinned commit.
type marketAtomGitTreeCache struct {
	revision string
	entries  map[string]marketAtomGitTreeEntry
	nextPage int
}

func (c *marketAtomGitTreeCache) object(ctx context.Context, client *http.Client, revision string, p marketPlugin) (string, error) {
	if !marketRevision.MatchString(revision) || !marketFileAllowed(p.Package) {
		return "", errors.New("国内市场 Git 包路径无效")
	}
	if c.revision != revision || c.entries == nil {
		c.revision, c.entries, c.nextPage = revision, make(map[string]marketAtomGitTreeEntry), 1
	}
	for {
		if entry, ok := c.entries[p.Package]; ok {
			if entry.Type != "blob" || !marketRevision.MatchString(entry.SHA) {
				return "", errors.New("国内市场 Git 包信息与目录不符")
			}
			return entry.SHA, nil
		}
		if c.nextPage < 1 || c.nextPage > 100 {
			return "", errors.New("国内市场 Git 文件目录中没有该包")
		}
		pageURL := fmt.Sprintf("%strees/%s?recursive=1&per_page=100&page=%d", marketAtomGitGitAPI, revision, c.nextPage)
		raw, err := pluginFetch(ctx, client, pageURL, 4<<20)
		if err != nil {
			return "", fmt.Errorf("读取国内市场 Git 文件目录失败：%w", err)
		}
		var tree struct {
			Truncated bool                     `json:"truncated"`
			Tree      []marketAtomGitTreeEntry `json:"tree"`
		}
		if json.Unmarshal(raw, &tree) != nil || tree.Truncated || len(tree.Tree) > 100 {
			return "", errors.New("国内市场 Git 文件目录无效")
		}
		page := make(map[string]marketAtomGitTreeEntry, len(tree.Tree))
		for _, entry := range tree.Tree {
			_, existing := c.entries[entry.Path]
			_, duplicate := page[entry.Path]
			if existing || duplicate || entry.Path == "" {
				return "", errors.New("国内市场 Git 文件目录含重复或空路径")
			}
			page[entry.Path] = entry
		}
		for path, entry := range page {
			c.entries[path] = entry
		}
		if len(tree.Tree) < 100 {
			c.nextPage = 0
		} else {
			c.nextPage++
		}
	}
}

// Resolve the requested path at the pinned commit, then verify the Git blob
// and the catalog's SHA-256 at the installation boundary.
func (c *marketAtomGitTreeCache) blob(ctx context.Context, client *http.Client, revision string, p marketPlugin) ([]byte, error) {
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
	encoded := int64(base64.StdEncoding.EncodedLen(int(p.Bytes)))
	raw, err := pluginFetch(withPluginDownloadProgress(ctx, 0), client, marketAtomGitGitAPI+"blobs/"+object, encoded+encoded/8+65536)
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
