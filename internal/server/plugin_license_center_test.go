package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestPluginLicenseBridgeLocalOnly(t *testing.T) {
	config := func(endpoint string) []byte {
		raw, _ := json.Marshal(localLicenseBridge{Schema: 1, Protocol: 1, Managed: 1, Version: "fixture", Endpoint: endpoint, Token: strings.Repeat("s", 64)})
		return raw
	}
	const endpoint = "http://127.0.0.1:49223"
	for _, bad := range []string{"https://127.0.0.1:1234", "http://example.org:9999", "http://host.docker.internal:1", "http://user@127.0.0.1:1", endpoint + "/paths", endpoint + "?arg=1", endpoint + "#part", "http://127.0.0.1:0"} {
		if _, e := parseLicenseBridge(config(bad), true); e == nil {
			t.Fatal("nonlocal descriptor accepted")
		}
	}
	local, e := parseLicenseBridge(config(endpoint), false)
	if e != nil || local.Endpoint != endpoint {
		t.Fatal("local endpoint rejected")
	}
	container, e := parseLicenseBridge(config(endpoint), true)
	if e != nil || container.Endpoint != "http://host.docker.internal:49223" {
		t.Fatal("container mapping")
	}
	if local.post(context.Background(), "call", nil, nil) == nil {
		t.Fatal("arbitrary service call allowed")
	}
}
func TestPluginLicenseScope(t *testing.T) {
	for _, id := range []string{"other", "professional-project", "compare", "pp-leadership", "pp-customer"} {
		candidate := PluginManifest{ID: id, Version: "test", ManagedLicenseCore: true}
		files := map[string][]byte{"manifest.json": []byte(`{"managedLicenseCore":true}`)}
		if e := preparePluginLicense(context.Background(), &candidate, files, nil, false); e != nil || candidate.ManagedLicenseCore {
			t.Fatal("source plugin linked to commercial runtime")
		}
	}
}
func TestPluginLicensePreflight(t *testing.T) {
	const product = "professional-project"
	digest := strings.Repeat("b", 64)
	token := strings.Repeat("t", 64)
	calls := 0
	// Scripted transport peer only. No Aide instance, OS credentials or
	// customer permits are used.
	rpc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("missing auth")
		}
		calls++
		switch r.URL.Path {
		case "/v1/license/prepare":
			if r.URL.Query().Get("sha256") != digest || r.URL.Query().Get("product") != product {
				t.Error("unbound artifact")
			}
			switch r.URL.Query().Get("version") {
			case "missing":
				w.WriteHeader(404)
				w.Write([]byte(`{"error":"UPDATE_MISSING"}`))
			case "wrong":
				w.Write([]byte(`{"ok":true,"result":{"product":"compare","prepared":true,"version":"wrong"}}`))
			default:
				w.Write([]byte(`{"ok":true,"result":{"product":"professional-project","prepared":true,"version":"1.2.0"}}`))
			}
		case "/v1/license/status":
			w.Write([]byte(`{"ok":true,"result":{"product":"professional-project","state":"ACTIVE","licenseId":"private","deviceName":"private","binding":"private","validity":{"kind":"fixed","expiresAt":123}}}`))
		default:
			t.Error("unexpected path")
		}
	}))
	defer rpc.Close()
	b := localLicenseBridge{Endpoint: rpc.URL, Managed: 1, Token: token}
	ctx := context.Background()
	if e := b.prepare(ctx, product, "missing", digest, false); !errors.Is(e, errDeliveryMissing) {
		t.Fatal("missing delivery not blocked")
	}
	if e := b.prepare(ctx, product, "wrong", digest, false); e == nil {
		t.Fatal("wrong product")
	}
	if e := b.prepare(ctx, product, "1.2.0", digest, false); e != nil {
		t.Fatal(e)
	}
	var row licenseRow
	if e := b.post(ctx, "status", map[string]string{"product": product}, &row); e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(row)
	if strings.Contains(string(raw), "private") || row.State != "ACTIVE" || row.Validity.ExpiresAt != 123 || calls != 4 {
		t.Fatal("unexpected license projection")
	}
}

type licenseDeliveryTransport func(*http.Request) (*http.Response, error)

func (f licenseDeliveryTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestPluginLicenseDownloadBeforePrepare(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	t.Setenv("TMP", dir)
	t.Setenv("TEMP", dir)
	rejected := errors.New("verifier rejected delivery")
	for _, tc := range []struct {
		name   string
		status int
		body   string
		length int64
		verify bool
		want   error
	}{
		{"complete", 200, "signed", 6, true, nil},
		{"chunked", 200, "signed", -1, true, nil},
		{"rejected", 200, "signed", 6, true, rejected},
		{"empty", 200, "", -1, false, errDeliveryMissing},
		{"too large", 200, "signed", maxLicenseDelivery + 1, false, errDeliveryMissing},
		{"truncated", 200, "signed", 7, false, errDeliveryMissing},
		{"partial response", 206, "signed", 6, false, errDeliveryMissing},
		{"missing", 404, "error", 5, false, errDeliveryMissing},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := strings.NewReader(tc.body)
			client := &http.Client{Transport: licenseDeliveryTransport(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(src), ContentLength: tc.length}, nil
			})}
			called := false
			err := fetchLicenseDelivery(context.Background(), client, strings.Repeat("a", 64), func(body io.Reader) error {
				called = true
				if src.Len() != 0 {
					t.Fatal("local verifier started before remote body was complete")
				}
				data, err := io.ReadAll(body)
				if err != nil || string(data) != tc.body {
					t.Fatal("changed verifier input")
				}
				if tc.want == rejected {
					return rejected
				}
				return nil
			})
			if called != tc.verify || !errors.Is(err, tc.want) {
				t.Fatalf("verify=%t err=%v", called, err)
			}
			if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
				t.Fatal("delivery temporary file left behind")
			}
		})
	}
}

func TestPluginLicenseDownloadBudget(t *testing.T) {
	for _, base := range []time.Duration{2 * time.Minute, 5 * time.Minute} {
		if pluginInstallTimeout("professional-project", base) < base+licenseDownloadTimeout+licenseLocalClient.Timeout {
			t.Fatal("network and local verification share a deadline")
		}
		if pluginInstallTimeout("other", base) != base {
			t.Fatal("ordinary plugin budget changed")
		}
	}
}

func TestLicensePrepareReportsSafeFailureReason(t *testing.T) {
	for _, tc := range []struct{ code, text string }{
		{"DEVICE_STATE_INVALID", "本机授权设备状态校验失败"},
		{"DEVICE_STORE_UNAVAILABLE", "无法访问本机授权存储"},
		{"LICENSE_INVALID", "本机授权文件校验失败"},
		{"INVALID_UPDATE", "发行包签名或加密核心校验失败"},
		{"UPDATE_STORAGE", "无法读取或保存授权更新包"},
		{"unknown-private-detail", "加密核心或授权校验失败"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			rpc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusForbidden)
				json.NewEncoder(w).Encode(map[string]string{"error": tc.code})
			}))
			defer rpc.Close()
			b := localLicenseBridge{Endpoint: rpc.URL, Managed: 1, Token: strings.Repeat("t", 64)}
			err := b.prepare(context.Background(), "professional-project", "1.2.0", strings.Repeat("b", 64), false)
			if err == nil || !strings.Contains(err.Error(), tc.text) || strings.Contains(err.Error(), "private-detail") {
				t.Fatal("unexpected public error", err)
			}
		})
	}
}
