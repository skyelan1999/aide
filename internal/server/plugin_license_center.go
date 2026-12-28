package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

// The native service owns device credentials and permits. This host only
// manages signed dependencies and exposes a small, redacted UI projection.
var licensedProducts = [...]string{"professional-project", "pp-leadership", "pp-customer", "compare"}

func licensedProduct(id string) bool {
	for _, p := range licensedProducts {
		if p == id {
			return true
		}
	}
	return false
}

type localLicenseBridge struct {
	Endpoint string `json:"endpoint"`
	Token    string `json:"token"`
	Schema   int    `json:"schemaVersion"`
	Protocol int    `json:"protocol"`
	Managed  int    `json:"managedProtocol"`
	Version  string `json:"runtimeVersion"`
}

var licenseToken = regexp.MustCompile("^[A-Za-z0-9_-]{64,128}$")
var errLicenseOffline = errors.New("本机授权服务未连接。请重新打开 Aide 以修复授权组件。")
var errDeliveryMissing = errors.New("暂时无法获取匹配的加密核心，已保留原版本。请检查网络或使用发行方提供的离线更新包。")

const (
	licenseDownloadTimeout = 15 * time.Minute
	maxLicenseDelivery     = 200 << 20 // Match the native service's delivery limit.
)

// A licensed installation can fetch a second, much larger, signed artifact.
// Keep ordinary plugins and the client ZIP download on their original budgets.
func pluginInstallTimeout(id string, normal time.Duration) time.Duration {
	if licensedProduct(id) {
		return normal + licenseDownloadTimeout + licenseLocalClient.Timeout
	}
	return normal
}

func parseLicenseBridge(raw []byte, container bool) (localLicenseBridge, error) {
	var b localLicenseBridge
	if json.Unmarshal(raw, &b) != nil || b.Schema != 1 || b.Protocol != 1 || !licenseToken.MatchString(b.Token) {
		return localLicenseBridge{}, errLicenseOffline
	}
	u, e := url.Parse(b.Endpoint)
	if e != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Path != "" || u.Fragment != "" || u.Hostname() != "127.0.0.1" && u.Hostname() != "::1" {
		return localLicenseBridge{}, errLicenseOffline
	}
	port, e := strconv.Atoi(u.Port())
	if e != nil || port < 1 || port > 65535 {
		return localLicenseBridge{}, errLicenseOffline
	}
	if container {
		u.Host = net.JoinHostPort("host.docker.internal", u.Port())
	}
	b.Endpoint = u.String()
	return b, nil
}
func licenseBridge() (localLicenseBridge, error) {
	path := "/run/pp-license/connection.json"
	_, docker := os.Stat("/.dockerenv")
	_, podman := os.Stat("/run/.containerenv")
	container := docker == nil || podman == nil
	if !container {
		dir, e := os.UserConfigDir()
		if e != nil {
			return localLicenseBridge{}, errLicenseOffline
		}
		path = filepath.Join(dir, "aide", "pp-offline-license", "bridge", "connection.json")
	}
	fi, e := os.Lstat(path)
	if e != nil || !fi.Mode().IsRegular() || fi.Size() > 16384 {
		return localLicenseBridge{}, errLicenseOffline
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		return localLicenseBridge{}, errLicenseOffline
	}
	return parseLicenseBridge(raw, container)
}

var licenseLocalClient = &http.Client{
	Transport:     &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 2, IdleConnTimeout: 30 * time.Second, MaxResponseHeaderBytes: 16384},
	Timeout:       100 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (b localLicenseBridge) call(ctx context.Context, action string, args url.Values, body io.Reader, out any) error {
	switch action {
	case "health", "status", "import", "request", "deactivate", "prepare":
	default:
		return errors.New("不支持的授权操作")
	}
	endpoint := b.Endpoint + "/v1/license/" + action
	if len(args) > 0 {
		endpoint += "?" + args.Encode()
	}
	req, e := http.NewRequestWithContext(ctx, "POST", endpoint, body)
	if e != nil {
		return errLicenseOffline
	}
	req.Header.Set("Authorization", "Bearer "+b.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, e := licenseLocalClient.Do(req)
	if e != nil {
		return errLicenseOffline
	}
	defer resp.Body.Close()
	var env struct {
		OK     bool            `json:"ok"`
		Error  string          `json:"error"`
		Result json.RawMessage `json:"result"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 128<<10)).Decode(&env) != nil {
		return errLicenseOffline
	}
	if resp.StatusCode != 200 || !env.OK {
		switch env.Error {
		case "UPDATE_MISSING":
			return errDeliveryMissing
		case "UPDATE_NOT_COVERED":
			return errors.New("发行包缺少当前设备的兼容更新凭据，已保留原版本。请联系发行方补齐更新包。")
		case "DEVICE_STATE_INVALID":
			return errors.New("本机授权设备状态校验失败，已保留原版本。请在授权中心重新检测，并保留原设备状态。")
		case "DEVICE_STORE_UNAVAILABLE":
			return errors.New("无法访问本机授权存储，已保留原版本。请检查系统凭据存储及 Aide 的用户权限。")
		case "LICENSE_INVALID":
			return errors.New("本机授权文件校验失败，已保留原版本。请在授权中心检查当前授权。")
		case "INVALID_UPDATE":
			return errors.New("发行包签名或加密核心校验失败，已保留原版本。请重新获取匹配版本的发行包。")
		case "UPDATE_STORAGE", "UPDATE_UNREADABLE":
			return errors.New("无法读取或保存授权更新包，已保留原版本。请检查本机存储权限和磁盘空间。")
		case "LICENSE_DOWNGRADE":
			return errors.New("本机授权版本记录不匹配，已保留原版本。请联系发行方核对授权。")
		case "EXPIRED":
			return errors.New("授权已过期，请导入有效授权文件")
		case "PRODUCT_MISMATCH":
			return errors.New("授权文件未包含所选产品，本机授权未改变")
		case "DEVICE_MISMATCH":
			return errors.New("授权文件不适用于本机")
		case "CLOCK_ROLLBACK":
			return errors.New("请检查系统时间")
		case "RETRY_LATER":
			return errors.New("操作过于频繁，请稍后再试")
		}
		if action == "prepare" {
			return errors.New("加密核心或授权校验失败，未替换插件。请在授权中心检查本机状态。")
		}
		return errors.New("本机授权服务拒绝了请求，请检查授权文件或设备状态")
	}
	if out != nil && json.Unmarshal(env.Result, out) != nil {
		return errLicenseOffline
	}
	return nil
}
func (b localLicenseBridge) post(ctx context.Context, action string, body any, out any) error {
	data, e := json.Marshal(body)
	if e != nil {
		return e
	}
	return b.call(ctx, action, nil, bytes.NewReader(data), out)
}

type licenseBusinessActivity struct {
	Running  int    `json:"running"`
	Waiting  int    `json:"waiting"`
	State    string `json:"state"`
	Finished int64  `json:"finished,omitempty"`
}

type licenseRow struct {
	Business    *licenseBusinessActivity `json:"business,omitempty"`
	Product     string                   `json:"product"`
	State       string                   `json:"state"`
	CoreVersion string                   `json:"coreVersion,omitempty"`
	Managed     bool                     `json:"managed"`
	Installed   string                   `json:"installed,omitempty"`
	Validity    *struct {
		Kind      string `json:"kind"`
		ExpiresAt int64  `json:"expiresAt,omitempty"`
	} `json:"validity,omitempty"`
}

func (a *App) pluginLicenseCenter(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	a.mu.Lock()
	restricted := a.loadLockStateLocked().Locked || r.Method != "GET" && sandboxMode(a.settings.SandboxMode) == "read-only"
	versions := map[string]PluginManifest{}
	for _, p := range a.pluginRegistry.Plugins {
		if licensedProduct(p.ID) {
			versions[p.ID] = p
		}
	}
	a.mu.Unlock()
	if restricted {
		fail(w, 403, errors.New("请解锁工作台并确认本地写入权限"))
		return
	}
	b, e := licenseBridge()
	if r.Method == "GET" {
		rows := make([]licenseRow, 0, len(licensedProducts))
		var health struct {
			ManagedProtocol int                                 `json:"managedProtocol"`
			Business        map[string]*licenseBusinessActivity `json:"business"`
		}
		hctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		connected := e == nil && b.post(hctx, "health", map[string]string{}, &health) == nil && health.ManagedProtocol == 1
		cancel()
		incomplete := false
		// Keep each result independent. One stalled license query cannot exhaust
		// the timeout budget for all subsequent checks.
		for _, id := range licensedProducts {
			row := licenseRow{Product: id, State: "OFFLINE"}
			if e == nil {
				ctx, cancel := context.WithTimeout(r.Context(), 5500*time.Millisecond)
				err := b.post(ctx, "status", map[string]string{"product": id}, &row)
				cancel()
				if err == nil && row.Product == id && row.State != "" {
					connected = true
				} else {
					row = licenseRow{Product: id, State: "OFFLINE"}
					if connected {
						row.State = "CHECK_PENDING"
					}
					incomplete = true
				}
			}
			row.Business = health.Business[id]
			row.Installed = versions[id].Version
			rows = append(rows, row)
		}
		jsonOut(w, 200, map[string]any{"connected": connected, "incomplete": incomplete, "managed": b.Managed == 1, "version": b.Version, "products": rows})
		return
	}
	if e != nil {
		fail(w, 503, e)
		return
	}
	var in struct {
		Action  string `json:"action"`
		Product string `json:"product"`
		Name    string `json:"name"`
		Permit  string `json:"permitText"`
		Confirm bool   `json:"confirm"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(&struct{}{}) != io.EOF || !licensedProduct(in.Product) {
		fail(w, 400, errors.New("授权参数无效"))
		return
	}
	var result struct {
		Request  json.RawMessage `json:"request,omitempty"`
		Products []string        `json:"products,omitempty"`
	}
	switch in.Action {
	case "request":
		if in.Name == "" || len(in.Name) > 200 {
			fail(w, 400, errors.New("请填写设备名称"))
			return
		}
		e = b.post(r.Context(), "request", map[string]any{"name": in.Name, "products": []string{in.Product}}, &result)
	case "deactivate":
		if !in.Confirm {
			fail(w, 400, errors.New("请先确认撤销本机授权"))
			return
		}
		e = b.post(r.Context(), "deactivate", map[string]any{"product": in.Product, "confirm": true}, nil)
	case "import":
		if len(in.Permit) == 0 || len(in.Permit) > 2<<20 {
			fail(w, 400, errors.New("授权文件无效"))
			return
		}
		params := map[string]string{"permitText": in.Permit}
		if b.Managed == 1 {
			params["product"] = in.Product
		}
		e = b.post(r.Context(), "import", params, &result)
	case "repair":
		p := versions[in.Product]
		if !p.ManagedLicenseCore || len(p.PackageSHA256) != 64 {
			fail(w, 409, errors.New("请从插件市场安装或升级到托管版"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), pluginInstallTimeout(p.ID, 0))
		defer cancel()
		e = a.repairPluginCore(ctx, b, p)
	default:
		fail(w, 400, errors.New("不支持的授权操作"))
		return
	}
	if e != nil {
		fail(w, 409, e)
		return
	}
	jsonOut(w, 200, result)
}

// Offline caches are checked first. Only a content-addressed publisher asset
// may be fetched. No device data is sent in the download request.
func (b localLicenseBridge) prepare(ctx context.Context, id, version, digest string, online bool) error {
	return b.prepareDelivery(ctx, id, version, digest, online, nil)
}
func (b localLicenseBridge) prepareDelivery(ctx context.Context, id, version, digest string, online bool, delivery io.Reader) error {
	if b.Managed != 1 {
		return errors.New("请先更新 Aide 的本机授权组件")
	}
	if v, e := hex.DecodeString(digest); e != nil || len(v) != 32 || !licensedProduct(id) {
		return errors.New("授权组件所需的插件标识无效")
	}
	q := url.Values{"product": {id}, "version": {version}, "sha256": {digest}}
	var ready struct {
		Product, Version string
		Prepared         bool
	}
	check := func(body io.Reader) error {
		if e := b.call(ctx, "prepare", q, body, &ready); e != nil {
			return e
		}
		if !ready.Prepared || ready.Product != id || ready.Version != version {
			return errLicenseOffline
		}
		return nil
	}
	err := check(delivery)
	if delivery != nil || !online || !errors.Is(err, errDeliveryMissing) {
		return err
	}
	client := newPluginUpdateClient()
	client.Timeout = licenseDownloadTimeout
	return fetchLicenseDelivery(ctx, client, digest, check)
}

// Finish the network transfer before opening the local prepare request.
// Otherwise a slow CDN consumes the loopback service's read/write deadlines.
func fetchLicenseDelivery(ctx context.Context, client *http.Client, digest string, check func(io.Reader) error) error {
	req, e := http.NewRequestWithContext(ctx, "GET", "https://github.com/skyelan1999/aide-commercial-downloads/releases/download/managed-updates/"+digest+".ppupdate", nil)
	if e != nil {
		return errDeliveryMissing
	}
	resp, e := client.Do(req)
	if e != nil {
		return errDeliveryMissing
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxLicenseDelivery {
		return errDeliveryMissing
	}
	tmp, e := os.CreateTemp("", "aide-license-*.ppupdate")
	if e != nil {
		return errDeliveryMissing
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	n, e := io.Copy(tmp, io.LimitReader(resp.Body, maxLicenseDelivery+1))
	if e != nil || n == 0 || n > maxLicenseDelivery || (resp.ContentLength >= 0 && n != resp.ContentLength) {
		return errDeliveryMissing
	}
	if e := ctx.Err(); e != nil {
		return e
	}
	// Only the native verifier may promote this untrusted file to its cache.
	return check(io.NewSectionReader(tmp, 0, n))
}

func preparePluginLicense(ctx context.Context, m *PluginManifest, files map[string][]byte, raw []byte, online bool) error {
	// Ignore host-only fields supplied by a ZIP. Development plugins never need
	// a commercial runtime, even if they have the same ID.
	m.ManagedLicenseCore = false
	m.BundleSHA256 = ""
	if !licensedProduct(m.ID) {
		return nil
	}
	var flags struct {
		Commercial struct {
			Offline  bool `json:"offlineLicense"`
			Required bool `json:"coreRequired"`
		} `json:"commercial"`
	}
	if json.Unmarshal(files["manifest.json"], &flags) != nil {
		return errors.New("插件授权声明无效")
	}
	if !flags.Commercial.Offline && !flags.Commercial.Required {
		return nil
	}
	b, e := licenseBridge()
	if e != nil {
		return e
	}
	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	if e = b.prepare(ctx, m.ID, m.Version, digest, online); e != nil {
		return e
	}
	m.PackageSHA256 = digest
	m.ManagedLicenseCore = true
	return nil
}
