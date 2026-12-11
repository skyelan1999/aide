package server

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// 星图资产清单必须与磁盘一致：go:embed 的星图模式按名字列出（不嵌入 .ts 构建输入），
// 新增或改名脚本却忘了同步清单时，页面会在运行期 404。
func TestStarMapAssetListMatchesDisk(t *testing.T) {
	entries, err := os.ReadDir(filepath.Join("web", "starmap"))
	if err != nil {
		t.Fatal(err)
	}
	runtime := []string{}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".ts") || strings.HasSuffix(name, ".map") {
			continue
		}
		runtime = append(runtime, name)
	}
	want := append([]string(nil), starmapAssetFiles...)
	sort.Strings(runtime)
	sort.Strings(want)
	if strings.Join(runtime, ",") != strings.Join(want, ",") {
		t.Fatalf("starmap asset list drift:\n disk: %v\n list: %v", runtime, want)
	}
}

// 星图不得回到核心资产树：core embed 的 web/*.js|css|html|svg 一旦又匹配到它们，
// lean 构建就会把整棵树带进二进制，可选化形同虚设。
func TestStarMapAssetsStayOutOfCoreTree(t *testing.T) {
	matches, err := fs.Glob(assets, "web/starmap/*")
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 0 {
		t.Fatalf("core asset tree must not embed starmap assets, got %v", matches)
	}
	for _, name := range []string{"web/starmap/starmap.js", "web/starmap/starmap.html"} {
		if _, err := fs.Stat(assets, name); err == nil {
			t.Fatalf("core asset tree must not embed %s", name)
		}
	}
}

// 完整构建：星图页与其扁平脚本仍按历史 URL 从可选树提供（含工作台 backdrop）。
func TestStarMapRoutesServeFromOptionalTree(t *testing.T) {
	if leanBuild {
		t.Skip("lean 构建不嵌入星图（见 assets_optional_lean.go）")
	}
	a := testApp(t)
	for _, path := range []string{"/starmap.html", "/starmap.html?backdrop=1", "/starmap.css", "/starmap-topics.js", "/starmap-icon.svg"} {
		rec := httptest.NewRecorder()
		a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status %d, want 200", path, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/starmap.html", nil))
	body := rec.Body.String()
	for _, want := range []string{"/starmap.css", "/starmap-topics.js", "/starmap.js"} {
		if !strings.Contains(body, want) {
			t.Errorf("starmap page missing %q", want)
		}
	}
}
