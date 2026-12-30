package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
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
		return a.marketTree.blob(ctx, client, source, revision, p)
	}
	return data, err
}

// Pin every request to the selected main commit. Manifest data never
// supplies a host, path, revision, or a replacement for the catalog digest.
func (m marketMirror) fetchParts(ctx context.Context, client *http.Client, rev string, p marketPlugin) ([]byte, error) {
	if !marketRevision.MatchString(rev) || !marketSHA.MatchString(p.SHA256) || p.Bytes <= marketPartBytes || p.Bytes > maxBundledPlugin {
		return nil, errors.New("官方分片包信息无效")
	}
	base := "parts/" + p.SHA256 + "/"
	raw, err := pluginFetch(ctx, client, marketFileURL(m.raw, rev, base+"manifest.json"), 4096)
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
	reportPluginProgress(ctx, "downloading", 0, p.Bytes)
	// Keep one request in flight to avoid exhausting anonymous API quotas.
	for i, want := range manifest.Parts {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		size := min(int64(marketPartBytes), p.Bytes-int64(len(zip)))
		name := fmt.Sprintf("%s%04d.part", base, i)
		part, err := pluginFetch(ctx, client, marketFileURL(m.raw, rev, name), size)
		if err != nil {
			return nil, fmt.Errorf("下载插件分片 %d/%d 失败：%w", i+1, len(manifest.Parts), err)
		}
		if int64(len(part)) != size || archiveHash(part) != want {
			return nil, fmt.Errorf("插件分片 %d/%d 大小或摘要不符", i+1, len(manifest.Parts))
		}
		zip = append(zip, part...)
		reportPluginProgress(ctx, "downloading", int64(len(zip)), p.Bytes)
	}
	// marketPackage checks the assembled ZIP against the original catalog and
	// validates its contents before any cache write, install or HTTP response.
	return zip, nil
}
