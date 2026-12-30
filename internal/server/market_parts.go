package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"time"
)

const marketPartBytes = 4 << 20

var errMarketPartsMissing = errors.New("此目录提交没有插件分片清单")

var marketPartFile = regexp.MustCompile("^parts/[a-f0-9]{64}/(manifest\\.json|[0-9]{4}\\.part)$")

type marketPartsManifest struct {
	SchemaVersion int
	Bytes         int64
	SHA256        string
	PartBytes     int64
	Parts         []string
}

func (a *App) fetchMarketZIP(ctx context.Context, client *http.Client, source marketMirror, revision string, p marketPlugin, limit int64) ([]byte, error) {
	data, err := pluginFetch(withPluginDownloadProgress(ctx, p.Bytes), client, marketFileURL(source.raw, revision, p.Package), limit)
	var status pluginFetchHTTPStatus
	if source.gitAPI != "" && errors.As(err, &status) && status == http.StatusForbidden {
		a.marketTreeMu.Lock()
		defer a.marketTreeMu.Unlock()
		return a.marketTree.blob(ctx, client, source, revision, p)
	}
	return data, err
}

// Pin every request to the selected main commit. Manifest data never
// supplies a host, path, revision, or a replacement for the catalog digest.
func (m marketMirror) fetchParts(ctx context.Context, client *http.Client, rev string, p marketPlugin, mirrors ...marketMirror) ([]byte, error) {
	if !marketRevision.MatchString(rev) || !marketSHA.MatchString(p.SHA256) || p.Bytes <= marketPartBytes || p.Bytes > maxBundledPlugin {
		return nil, errors.New("官方分片包信息无效")
	}
	base := "parts/" + p.SHA256 + "/"
	manifestCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	raw, err := pluginFetch(manifestCtx, client, marketFileURL(m.raw, rev, base+"manifest.json"), 4096)
	cancel()
	if errors.Is(err, pluginFetchHTTPStatus(http.StatusNotFound)) {
		return nil, errMarketPartsMissing
	}
	if err != nil {
		return nil, fmt.Errorf("读取插件分片清单失败：%w", err)
	}
	var manifest marketPartsManifest
	if json.Unmarshal(raw, &manifest) != nil || manifest.SchemaVersion != 1 || manifest.SHA256 != p.SHA256 ||
		manifest.Bytes != p.Bytes || manifest.PartBytes != marketPartBytes ||
		int64(len(manifest.Parts)) != (p.Bytes+marketPartBytes-1)/marketPartBytes {
		return nil, errors.New("插件分片清单与官方目录不符")
	}
	for _, digest := range manifest.Parts {
		if !marketSHA.MatchString(digest) {
			return nil, errors.New("插件分片摘要无效")
		}
	}
	zip := make([]byte, 0, p.Bytes)
	sources := append([]marketMirror{m}, mirrors...)
	reportPluginProgress(ctx, "downloading", 0, p.Bytes)
	// Keep one request in flight to avoid exhausting anonymous API quotas.
	for i, want := range manifest.Parts {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		size := min(int64(marketPartBytes), p.Bytes-int64(len(zip)))
		name := fmt.Sprintf("%s%04d.part", base, i)
		var part []byte
		var failures error
		for index, source := range sources {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			data, fetchErr := pluginFetch(ctx, client, marketFileURL(source.raw, rev, name), size)
			if fetchErr == nil && (int64(len(data)) != size || archiveHash(data) != want) {
				fetchErr = errors.New("分片大小或摘要不符")
			}
			if fetchErr == nil {
				part = data
				// Keep using the working mirror for subsequent parts.
				sources[0], sources[index] = sources[index], sources[0]
				break
			}
			failures = errors.Join(failures, fmt.Errorf("%s：%w", source.host, fetchErr))
		}
		if part == nil {
			return nil, fmt.Errorf("下载插件分片 %d/%d 失败：%w", i+1, len(manifest.Parts), failures)
		}
		zip = append(zip, part...)
		reportPluginProgress(ctx, "downloading", int64(len(zip)), p.Bytes)
	}
	// marketPackage checks the assembled ZIP against the original catalog and
	// validates its contents before any cache write, install or HTTP response.
	if archiveHash(zip) != p.SHA256 {
		return nil, errors.New("插件分片合并后的摘要与目录不符")
	}
	return zip, nil
}
