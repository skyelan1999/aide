package server

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func testDeliveryZip(t *testing.T, parts ...[]byte) []byte {
	t.Helper()
	var raw bytes.Buffer
	z := zip.NewWriter(&raw)
	for i := 0; i < len(parts); i += 2 {
		data := parts[i+1]
		h := &zip.FileHeader{Name: string(parts[i]), Method: zip.Store, CompressedSize64: uint64(len(data)), UncompressedSize64: uint64(len(data)), CRC32: crc32.ChecksumIEEE(data)}
		w, err := z.CreateRaw(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return raw.Bytes()
}
func TestMarketCoreBundle(t *testing.T) {
	for _, id := range []string{"professional-project", "pp-customer", "pp-leadership"} {
		client := testDeliveryZip(t, []byte("manifest.json"), []byte(fmt.Sprintf(`{"id":%q,"name":"Client","main":"index.js","version":"1.0.2","commercial":{"offlineLicense":true,"coreRequired":true},"bundleSHA256":"spoof","packageSHA256":"spoof","managedLicenseCore":true}`, id)), []byte("index.js"), []byte("module.exports={}"))
		raw := testDeliveryZip(t, []byte("client.zip"), client, []byte("core.ppupdate"), []byte("fixture"))
		digest := archiveHash(raw)
		entry := marketPlugin{ID: id, Version: "1.0.2", Distribution: "public", Features: []string{bundledCoreFeature}, SHA256: archiveHash(client), Bytes: int64(len(client)), BundledPackage: &marketBundle{Package: "packages/" + id + "/1.0.2-" + digest[:12] + ".zip", SHA256: digest, Bytes: int64(len(raw))}}
		if err := entry.validateBundle(); err != nil {
			t.Fatal(err)
		}
		p := (marketCatalog{Plugins: []marketPlugin{entry}}).entries()[0]
		if p.SHA256 != digest || entry.SHA256 != archiveHash(client) || p.Bytes != int64(len(raw)) {
			t.Fatal("catalog identities mixed")
		}
		if err := validateMarketPackage(raw, p); err != nil {
			t.Fatal(err)
		}
		a, err := parseInstallArchive(raw)
		if err != nil || a.manifest.ManagedLicenseCore || a.manifest.archiveDigest() != "" || len(a.files) != 2 || string(a.core) != "fixture" {
			t.Fatal("unverified metadata or core leaked", err)
		}
		if validateMarketPackage(client, p) == nil {
			t.Fatal("missing delivery accepted")
		}
		p.clientSHA256 = strings.Repeat("0", 64)
		if validateMarketPackage(raw, p) == nil {
			t.Fatal("wrong client accepted")
		}
		entry.Features = nil
		if entry.validateBundle() == nil {
			t.Fatal("compatibility marker missing")
		}
		raw[bytes.Index(raw, []byte("fixture"))] ^= 1
		if _, err = parseInstallArchive(raw); err == nil {
			t.Fatal("corrupt member accepted")
		}
	}
}
func TestMarketCoreBundleInvalid(t *testing.T) {
	for _, id := range []string{"other", "pp-customer"} {
		c := testDeliveryZip(t, []byte("manifest.json"), []byte(fmt.Sprintf(`{"id":%q,"name":"Client","main":"index.js","version":"1.0.2"}`, id)), []byte("index.js"), []byte("module.exports={}"))
		for _, extra := range [][][]byte{nil, {[]byte("extra"), []byte("extra")}, {[]byte("core.ppupdate"), []byte("duplicate")}} {
			args := [][]byte{[]byte("client.zip"), c, []byte("core.ppupdate"), []byte("fixture")}
			if _, e := parseInstallArchive(testDeliveryZip(t, append(args, extra...)...)); e == nil {
				t.Fatal("invalid delivery accepted")
			}
		}
	}
}
func TestPluginLicenseEmbeddedNoFallback(t *testing.T) {
	// Protocol test only. No native credentials or Aide instance.
	calls := 0
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		b, _ := io.ReadAll(r.Body)
		if string(b) != "embedded" || r.URL.Path != "/v1/license/prepare" {
			t.Error("did not verify supplied delivery")
		}
		fmt.Fprint(w, `{"ok":false,"error":"INVALID_UPDATE"}`)
	}))
	defer peer.Close()
	b := localLicenseBridge{Endpoint: peer.URL, Managed: 1}
	if b.prepareDelivery(context.Background(), "pp-customer", "1.2.0", strings.Repeat("b", 64), true, strings.NewReader("embedded")) == nil || calls != 1 {
		t.Fatal("invalid delivery must fail without fallback")
	}
}

func TestPluginLicenseBundleRepair(t *testing.T) {
	a := testApp(t)
	client := testDeliveryZip(t, []byte("manifest.json"), []byte(`{"id":"pp-customer","name":"Client","main":"index.js","version":"1.0.2","commercial":{"offlineLicense":true,"coreRequired":true}}`), []byte("index.js"), []byte("module.exports={}"))
	raw := testDeliveryZip(t, []byte("client.zip"), client, []byte("core.ppupdate"), []byte("fixture"))
	p := PluginManifest{ID: "pp-customer", Version: "1.0.2", ManagedLicenseCore: true, PackageSHA256: archiveHash(client), BundleSHA256: archiveHash(raw)}
	root, err := a.marketRoot()
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err = skillCacheWrite(root, p.BundleSHA256+".zip", raw); err != nil {
		t.Fatal(err)
	}
	sent := 0
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		if len(data) == 0 {
			fmt.Fprint(w, `{"ok":false,"error":"UPDATE_MISSING"}`)
			return
		}
		sent++
		if string(data) != "fixture" || r.URL.Query().Get("sha256") != archiveHash(client) {
			t.Error("unexpected repair payload")
		}
		fmt.Fprint(w, `{"ok":true,"result":{"prepared":true,"product":"pp-customer","version":"1.0.2"}}`)
	}))
	defer peer.Close()
	b := localLicenseBridge{Endpoint: peer.URL, Managed: 1}
	if err = a.repairPluginCore(context.Background(), b, p); err != nil || sent != 1 {
		t.Fatal("failed to repair exact cached package", err)
	}
	p.PackageSHA256 = strings.Repeat("b", 64)
	if err = a.repairPluginCore(context.Background(), b, p); err != errCoreBundle || sent != 1 {
		t.Fatal("repaired with wrong client", err)
	}
	if pluginDownloadLimit("other") != maxPluginBundle || pluginDownloadLimit(p.ID) != maxBundledPlugin {
		t.Fatal("download limits changed")
	}
}
