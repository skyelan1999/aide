package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

func partsFixture(t *testing.T) (*App, marketSnapshot, []byte) {
	t.Helper()
	a, s, _ := marketFixture(t, "2.0.0")
	p := &s.Catalog.Plugins[0]
	padding := make([]byte, marketPartBytes)
	rand.Read(padding)
	data := upgradePackage(t, p.ID, "module.exports={apply(){}};", map[string]string{"assets/test.bin": string(padding)})
	if len(data) <= marketPartBytes || len(data) > 2*marketPartBytes {
		t.Fatal(len(data))
	}
	p.Bytes, p.SHA256 = int64(len(data)), archiveHash(data)
	cacheMarket(t, a, s)
	return a, s, data
}

func TestMarketPartsResumeAcrossMirrors(t *testing.T) {
	_, s, _ := marketFixture(t, "2.0.0")
	p := s.Catalog.Plugins[0]
	data := bytes.Repeat([]byte("x"), 2*marketPartBytes+17)
	p.Bytes, p.SHA256 = int64(len(data)), archiveHash(data)
	base := "parts/" + p.SHA256 + "/"
	first, middle, last := data[:marketPartBytes], data[marketPartBytes:2*marketPartBytes], data[2*marketPartBytes:]
	manifest := testMarketJSON(t, map[string]any{"schemaVersion": 1, "partBytes": marketPartBytes, "bytes": p.Bytes, "sha256": p.SHA256,
		"parts": []string{archiveHash(first), archiveHash(middle), archiveHash(last)}})
	var calls []string
	client := &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		u := r.URL.String()
		calls = append(calls, u)
		switch u {
		case marketFileURL(atomGitMarket.raw, s.Revision, base+"manifest.json"):
			return upgradeResponse(manifest), nil
		case marketFileURL(atomGitMarket.raw, s.Revision, base+"0000.part"):
			return upgradeResponse(first), nil
		case marketFileURL(atomGitMarket.raw, s.Revision, base+"0001.part"):
			return marketResponseStatus(429), nil
		case marketFileURL(giteeMarket.raw, s.Revision, base+"0001.part"):
			return upgradeResponse(middle), nil
		case marketFileURL(giteeMarket.raw, s.Revision, base+"0002.part"):
			return upgradeResponse(last), nil
		default:
			t.Fatalf("unnecessary or unpinned request %s", u)
			return nil, nil
		}
	})}
	got, err := atomGitMarket.fetchParts(t.Context(), client, s.Revision, p, giteeMarket)
	if err != nil || !bytes.Equal(got, data) || len(calls) != 5 {
		t.Fatalf("cross-mirror recovery: calls=%v err=%v", calls, err)
	}
}

func TestMarketDownloadDoesNotBlockCatalog(t *testing.T) {
	a, s, data := marketFixture(t, "2.0.0")
	started, release := make(chan struct{}), make(chan struct{})
	a.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
		close(started)
		select {
		case <-release:
			return upgradeResponse(data), nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := a.marketPackage(ctx, s, s.Catalog.Plugins[0]); done <- err }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	listed := make(chan error, 1)
	go func() { _, _, err := a.loadMarket(ctx, false); listed <- err }()
	select {
	case err := <-listed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("download blocked catalog access")
	}
	wait, stop := context.WithCancel(ctx)
	stop()
	if _, err := a.lockMarketDownload(wait, s.Catalog.Plugins[0].SHA256); err != context.Canceled {
		t.Fatalf("duplicate download ignored cancellation: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestMarketPartsZIPAndInstall(t *testing.T) {
	for _, mode := range []string{"github", "atomgit", "429", "damaged", "missing", "wrong-total", "wrong-manifest", "late-manifest", "unpublished", "both-bad"} {
		t.Run(mode, func(t *testing.T) {
			a, s, data := partsFixture(t)
			p := s.Catalog.Plugins[0]
			root := "parts/" + p.SHA256 + "/"
			var calls []string
			a.pluginUpdateClient = &http.Client{Transport: pluginUpgradeTransport(func(r *http.Request) (*http.Response, error) {
				u := r.URL.String()
				if !officialMarketRequest(r.URL) || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
					t.Fatalf("invalid request %v", u)
				}
				calls = append(calls, r.URL.Host)
				if u == marketFileURL(marketRaw, s.Revision, p.Package) {
					if mode == "github" {
						return upgradeResponse(data), nil
					}
					return nil, errors.New("GitHub offline")
				}
				for i, m := range marketSources[1:] {
					if u == marketFileURL(m.raw, s.Revision, p.Package) {
						if mode == "unpublished" {
							return upgradeResponse(data), nil
						}
						return marketResponseStatus(404), nil
					}
					mirror := mode
					if i > 0 && mode != "both-bad" {
						mirror = "good"
					}
					file := func(path string) string { return marketFileURL(m.raw, s.Revision, root+path) }
					first, last := data[:marketPartBytes], data[marketPartBytes:]
					if mirror == "wrong-total" {
						last = make([]byte, len(last))
					}
					switch u {
					case file("manifest.json"):
						if mirror == "late-manifest" || mode == "unpublished" {
							return marketResponseStatus(404), nil
						}
						hashes := []string{archiveHash(first), archiveHash(last)}
						if mirror == "wrong-manifest" {
							hashes = append(hashes, hashes[0])
						}
						raw, _ := json.Marshal(map[string]any{"schemaVersion": 1, "partBytes": marketPartBytes, "bytes": p.Bytes, "sha256": p.SHA256, "parts": hashes})
						return upgradeResponse(raw), nil
					case file("0000.part"):
						if mirror == "429" {
							return marketResponseStatus(429), nil
						}
						return upgradeResponse(first), nil
					case file("0001.part"):
						if mirror == "missing" {
							return marketResponseStatus(404), nil
						}
						if mirror == "damaged" || mirror == "both-bad" {
							return upgradeResponse(make([]byte, len(last))), nil
						}
						return upgradeResponse(last), nil
					}
				}
				t.Fatal("unexpected request or changed commit", u)
				return nil, nil
			})}
			path := "/api/plugin-market/" + p.ID + "/download?revision=" + s.Revision + "&version=" + p.Version + "&sha256=" + p.SHA256
			result := request(a, "GET", path, nil)
			if mode == "both-bad" {
				requireStatus(t, result, 502)
				if result.Header().Get("Content-Disposition") != "" {
					t.Fatal("served unverified bytes")
				}
				return
			}
			requireStatus(t, result, 200)
			if !bytes.Equal(result.Body.Bytes(), data) || result.Header().Get("X-Content-SHA256") != p.SHA256 || result.Header().Get("Content-Type") != "application/zip" {
				t.Fatal("wrong ZIP")
			}
			if mode == "github" && len(calls) != 1 {
				t.Fatal(calls)
			}
			wantGitee := mode != "github" && mode != "atomgit"
			if slices.Contains(calls, "gitee.com") != wantGitee {
				t.Fatal(calls)
			}
			n := len(calls)
			if mode == "atomgit" {
				requireStatus(t, request(a, "POST", "/api/plugin-market/"+p.ID+"/install", marketInput(a, s)), 201)
				if len(calls) != n {
					t.Fatal("did not reuse verified ZIP")
				}
			}
		})
	}
}

func TestMarketPartsURLScope(t *testing.T) {
	base := "parts/" + strings.Repeat("f", 64) + "/"
	for _, source := range marketSources {
		for _, file := range []string{"manifest.json", "0001.part", "1.part", "../0001.part", "0001.zip", "0001.part?url=x", "0001.part/other", "0001.part%2Fother"} {
			u, err := url.Parse(marketFileURL(source.raw, strings.Repeat("c", 40), base+file))
			if err != nil || officialMarketRequest(u) != (source.gitAPI != "" && (file == "manifest.json" || file == "0001.part")) {
				t.Errorf("unexpected scope %s", file)
			}
		}
	}
}
