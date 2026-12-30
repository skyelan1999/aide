package server

import (
	"aide/internal/messaging"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// PP365 references are a single file, never a remote directory. Only the
// credential-free URL and file metadata may be returned to a browser/plugin.
type pp365Grant struct {
	URL, Token, Pin, Device string
	CanWrite                bool
	RequireProof            bool
}

type pp365Session struct {
	Token      string `json:"accessToken"`
	Document   string `json:"documentId"`
	Permission string `json:"permission"`
	Name       string `json:"name"`
	Expires    int64  `json:"expiresAt"`
}

type pp365Client struct {
	presenceSupported    atomic.Bool
	presenceNames        atomic.Bool
	stageLegacy          atomic.Bool
	fetch                chan struct{} // one active transfer per grant
	stopWarm             context.CancelFunc
	mu                   sync.Mutex
	cacheMu              sync.Mutex
	cacheRevision        string
	cacheData            []byte
	deltaSupported       bool
	http                 *http.Client
	origin, doc, binding string
	session              pp365Session
	signer               func([]byte) ([]byte, []byte, error)
}

func pp365Disconnected(err error) bool {
	// Winsock uses WSAECONNABORTED and WSAECONNRESET, distinct from the
	// POSIX-compatible errno values provided by Go on Windows.
	return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.EPIPE) || (runtime.GOOS == "windows" &&
		(errors.Is(err, syscall.Errno(10053)) || errors.Is(err, syscall.Errno(10054))))
}

// A pinned endpoint may be behind a network that resets or drops the
// first TLS handshake. Both attempts must verify the same pinned certificate,
// hostname and validity. Never retry a certificate error or cancellation.
func dialPP365PinnedTLS(ctx context.Context, network, address string, dial func(context.Context, string, string) (net.Conn, error), config *tls.Config) (net.Conn, error) {
	handshakeTimeout := false
	handshake := func(cfg *tls.Config) (net.Conn, error) {
		conn, err := dial(ctx, network, address)
		if err != nil {
			return nil, err
		}
		secured := tls.Client(conn, cfg)
		handshakeCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		err = secured.HandshakeContext(handshakeCtx)
		cancel()
		if err != nil {
			handshakeTimeout = errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded)
			conn.Close()
			return nil, err
		}
		return secured, nil
	}
	conn, err := handshake(config)
	if err == nil || ctx.Err() != nil || (!handshakeTimeout && !pp365Disconnected(err)) {
		return conn, err
	}
	withoutSNI := config.Clone()
	withoutSNI.ServerName = ""
	return handshake(withoutSNI)
}

var (
	pp365ID                 = regexp.MustCompile(`^[0-9a-f]{32}$`)
	pp365Token              = regexp.MustCompile(`^(v1\.[a-zA-Z0-9_-]{124}|[0-9a-f]{64})$`)
	errPP365Link            = errors.New("请粘贴完整的 pp365 HTTPS 访问链接，包含 #access 加密凭据")
	errPP365Device          = errors.New("设备校验未通过，请在 pp365 设备页核对指纹，确认后重试")
	errPP365Auth            = errors.New("pp365 访问已失效，请检查链接有效期、授权和设备状态")
	errPP365HeadUnsupported = errors.New("pp365 服务不支持版本查询")
	errPP365Conflict        = errors.New("pp365 文件已有更新，请保留草稿，重新打开核对后再保存")
	errPP365Representation  = errors.New("pp365 无法重建原始压缩格式")
)

func parsePP365Link(raw string) (pp365Grant, error) {
	var g pp365Grant
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || len(raw) > 2048 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.ForceQuery || u.RawQuery != "" || u.RawPath != "" || !strings.HasPrefix(u.Path, "/share/") ||
		!pp365ID.MatchString(strings.TrimPrefix(u.Path, "/share/")) {
		return g, errPP365Link
	}
	parts, err := url.ParseQuery(u.Fragment)
	if err != nil || len(parts["access"]) != 1 || len(parts["cert"]) > 1 ||
		!pp365Token.MatchString(parts.Get("access")) {
		return g, errPP365Link
	}
	if v, ok := parts["aide"]; ok && (len(v) != 1 || v[0] != "1") {
		return g, errPP365Link
	}
	for k := range parts {
		if k != "access" && k != "cert" && k != "aide" {
			return g, errPP365Link
		}
	}
	if pin, ok := parts["cert"]; ok {
		if _, err := hex.DecodeString(pin[0]); err != nil || len(pin[0]) != 64 {
			return g, errPP365Link
		}
	}
	u.Fragment, u.RawFragment = "", ""
	return pp365Grant{URL: u.String(), Token: parts.Get("access"), Pin: parts.Get("cert"), Device: newID(), RequireProof: parts.Get("aide") == "1"}, nil
}

func newPP365Client(g pp365Grant) (*pp365Client, error) {
	u, err := url.Parse(g.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" ||
		!strings.HasPrefix(u.Path, "/share/") || !pp365ID.MatchString(strings.TrimPrefix(u.Path, "/share/")) {
		return nil, errPP365Link
	}
	host := u.Hostname()
	local := host == "localhost" || host == "127.0.0.1" || host == "::1"
	cfg := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	if pin := g.Pin; pin != "" {
		// Self-signed deployments: only the exact linked certificate is a
		// trust anchor. Verify the hostname, validity and server usage too.
		cfg.InsecureSkipVerify = true
		cfg.VerifyConnection = func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errPP365Link
			}
			leaf := cs.PeerCertificates[0]
			fingerprint := sha256.Sum256(leaf.Raw)
			if hex.EncodeToString(fingerprint[:]) != pin {
				return errors.New("pp365 certificate mismatch")
			}
			pool := x509.NewCertPool()
			pool.AddCert(leaf)
			_, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Roots: pool})
			return err
		}
	} else if local {
		return nil, errors.New("本机 pp365 需要使用带证书指纹的新访问链接")
	}
	transport := &http.Transport{TLSClientConfig: cfg, MaxConnsPerHost: 2, MaxIdleConnsPerHost: 1,
		IdleConnTimeout: 30 * time.Second, TLSHandshakeTimeout: 6 * time.Second, ResponseHeaderTimeout: 15 * time.Second,
		MaxResponseHeaderBytes: 16384, DisableCompression: true}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		h, port, err := net.SplitHostPort(address)
		if err != nil || h != host {
			return nil, errPP365Link
		}
		d := net.Dialer{Timeout: 6 * time.Second}
		if local {
			dest := "127.0.0.1"
			if _, err := os.Stat("/.dockerenv"); err == nil {
				dest = "host.docker.internal"
			}
			if override := os.Getenv("AIDE_PP365_LOCAL_HOST"); override != "" {
				dest = override
			}
			return d.DialContext(ctx, network, net.JoinHostPort(dest, port))
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, h)
		if err != nil {
			return nil, err
		}
		for _, addr := range ips {
			if !pluginPublicIP(addr.IP) {
				continue
			}
			c, e := d.DialContext(ctx, network, net.JoinHostPort(addr.IP.String(), port))
			if e == nil {
				return c, nil
			}
		}
		return nil, errors.New("pp365 host unavailable")
	}
	if g.Pin != "" && !local && net.ParseIP(host) == nil {
		transport.DialTLSContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			return dialPP365PinnedTLS(ctx, network, address, transport.DialContext, cfg)
		}
	}
	client := &http.Client{Transport: transport, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &pp365Client{fetch: make(chan struct{}, 1), http: client, origin: "https://" + u.Host, doc: strings.TrimPrefix(u.Path, "/share/"), binding: g.Device}, nil
}

func (c *pp365Client) do(ctx context.Context, method, endpoint, bearer string, body []byte, base string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.origin+endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errPP365Link
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	if method == http.MethodGet || method == http.MethodHead {
		req.Header.Set("Cache-Control", "no-cache")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		if method == http.MethodPatch {
			req.Header.Set("Content-Type", "application/vnd.pp365.delta+json")
		}
	}
	if base != "" {
		req.Header.Set("If-Match", `"`+base+`"`)
		req.Header.Set("Idempotency-Key", "aide-"+hash([]byte(c.binding+base+hash(body))))
		req.Header.Set("X-PP365-Conflict-Policy", "reject")
	}
	// Count acquired connections, including any transparent retry by net/http.
	// Dial failures have their own TLS recovery and must not multiply here.
	readOnly := (method == http.MethodHead || method == http.MethodGet) && body == nil
	var connections atomic.Int32
	if readOnly {
		trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connections.Add(1) }}
		req = req.WithContext(httptrace.WithClientTrace(ctx, trace))
	}
	send := func() (*http.Response, error) {
		if method == http.MethodGet && endpoint == "/v1/documents/"+c.doc+"/download" {
			// Limit idle time, never the total duration of a healthy transfer.
			stream := *c.http
			stream.Timeout = 0
			return downloadWithIdleTimeout(&stream, req, sourceIdleTimeout)
		}
		return c.http.Do(req)
	}
	res, err := send()
	if readOnly && err != nil && res == nil && connections.Load() == 1 && ctx.Err() == nil && pp365Disconnected(err) {
		res, err = send()
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if pp365Disconnected(err) {
			if method == http.MethodPatch {
				return nil, errors.New("pp365 连接中断，保存结果未确认，请先核对远端版本")
			}
			return nil, errors.New("pp365 连接中断，请检查网络后重试")
		}
		return nil, errors.New("无法连接 pp365，请检查地址、端口和证书指纹")
	}
	if res.StatusCode == http.StatusOK {
		return res, nil
	}
	if res.StatusCode == http.StatusUnprocessableEntity && method == http.MethodPatch {
		var problem struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&problem)
		res.Body.Close()
		if problem.Error == "delta_representation_mismatch" {
			return nil, errPP365Representation
		}
		return nil, errors.New("pp365 增量保存失败，请检查文件格式")
	}
	res.Body.Close()
	if method == http.MethodHead && (res.StatusCode == http.StatusMethodNotAllowed || res.StatusCode == http.StatusNotImplemented) {
		return nil, errPP365HeadUnsupported
	}
	switch res.StatusCode {
	case 401, 404:
		return nil, errPP365Auth
	case 403:
		if endpoint == "/v1/shares/exchange" {
			return nil, errPP365Device
		}
		if method == http.MethodGet || method == http.MethodHead {
			return nil, errPP365Auth
		}
		return nil, errors.New("pp365 未授权写入或项目已归档")
	case 409:
		return nil, errPP365Conflict
	case 429, 503:
		return nil, errors.New("pp365 正忙，请稍后再试")
	}
	return nil, errors.New("pp365 请求失败，请检查文件格式和大小")
}

// A short ticket and one pooled connection per active source. No poller,
// plaintext grant cache or background synchronization process.
func (c *pp365Client) ticket(ctx context.Context, g pp365Grant) (pp365Session, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.session.Expires > time.Now().Unix()+15 {
		return c.session, nil
	}
	request := map[string]any{"deviceId": g.Device, "deviceName": "Aide"}
	var identity string
	if g.RequireProof {
		if c.signer == nil {
			return pp365Session{}, errPP365Auth
		}
		nonce := make([]byte, 16)
		if _, err := rand.Read(nonce); err != nil {
			return pp365Session{}, errPP365Auth
		}
		at := time.Now().Unix()
		message := fmt.Sprintf("pp365/aide/v1\n%x\n%s\n%s\n%x\n%d", sha256.Sum256([]byte(g.Token)), c.doc, g.Device, nonce, at)
		pub, sig, err := c.signer([]byte(message))
		if err != nil {
			return pp365Session{}, err
		}
		if device, e := messaging.PublicDevice(pub); e == nil {
			identity = device.Code + " · " + device.Fingerprint
		}
		request["proof"] = map[string]any{"at": at, "nonce": hex.EncodeToString(nonce), "publicKey": pub, "signature": sig}
	}
	body, _ := json.Marshal(request)
	res, err := c.do(ctx, http.MethodPost, "/v1/shares/exchange", g.Token, body, "")
	if errors.Is(err, errPP365Device) && identity != "" {
		return pp365Session{}, fmt.Errorf("%w。当前 Aide %s", errPP365Device, identity)
	}
	if err != nil {
		return pp365Session{}, err
	}
	defer res.Body.Close()
	var s pp365Session
	if json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&s) != nil ||
		s.Document != c.doc || len(s.Token) != 64 || s.Expires <= time.Now().Unix() ||
		(s.Permission != "read" && s.Permission != "write") || !strings.HasSuffix(strings.ToLower(s.Name), ".pp") ||
		strings.ContainsAny(s.Name, "/\\\r\n\x00\t") || len(s.Name) > 255 || safePath(s.Name) != nil {
		return pp365Session{}, errors.New("pp365 返回的文件或授权信息无效")
	}
	c.session = s
	return s, nil
}

type pp365Registration struct {
	client *pp365Client
	grant  pp365Grant
}

// A restricted pp365 reference opts in to proving the existing device key.
// Never create an identity, forward the seed or cache a signing key.
func (a *App) signPP365(msg []byte) ([]byte, []byte, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.vault == nil || !a.vault.Unlocked() {
		return nil, nil, errPP365Auth
	}
	seed, err := a.vault.Get("message:device")
	if err != nil {
		return nil, nil, errors.New("此引用需要已有的 Aide 设备码，请先在消息中查看设备信息")
	}
	defer zeroBytes(seed)
	id, err := messaging.FromSeed(seed)
	if err != nil {
		return nil, nil, errPP365Auth
	}
	return id.Device().PublicKey, id.Sign(msg), nil
}

func (a *App) preparePP365(ctx context.Context, src *Source, link string) (*pp365Registration, error) {
	g, err := parsePP365Link(link)
	if err != nil {
		return nil, err
	}
	c, err := newPP365Client(g)
	if err != nil {
		return nil, err
	}
	c.signer = a.signPP365
	s, err := c.ticket(ctx, g)
	if err != nil {
		c.http.CloseIdleConnections()
		return nil, err
	}
	g.CanWrite = s.Permission == "write"
	src.Config = SourceConfig{URL: g.URL, PPFile: s.Name, PPWrite: g.CanWrite}
	if src.Name == "" {
		src.Name = s.Name
	}
	src.RW = src.RW && g.CanWrite
	return &pp365Registration{client: c, grant: g}, nil
}

func (a *App) storePP365Locked(id string, reg *pp365Registration) error {
	if a.vault == nil || !a.vault.Unlocked() {
		return errors.New("请先解锁 Aide 凭据保险库")
	}
	payload, err := json.Marshal(sourceCredPayload{PP365: &reg.grant})
	if err != nil {
		return err
	}
	defer zeroBytes(payload)
	key := sourceVaultID(id)
	if err = a.vault.Put(key, VaultTypeSourceSecret, "pp365 "+id, payload, ""); err != nil {
		return err
	}
	if err = a.vault.Save(); err != nil {
		a.vault.Delete(key)
		return errors.New("无法加密保存 pp365 凭据")
	}
	delete(a.sourceSecrets.Secrets, id)
	if a.pp365Clients == nil {
		a.pp365Clients = make(map[string]*pp365Client)
	}
	a.pp365Clients[id] = reg.client
	return nil
}

func (a *App) pp365Source(ctx context.Context, src Source, path string, write bool) (*pp365Client, string, error) {
	a.mu.Lock()
	live, ok := a.findSource(src.ID)
	if !ok || !live.Enabled || live.Type != "pp365" || live.Config.PPFile != path ||
		markdownSourceIdentity(live) != markdownSourceIdentity(src) || (write && !live.RW) {
		a.mu.Unlock()
		return nil, "", errors.New("pp365 来源已改变、停用或不允许此操作")
	}
	g := a.sourceCredentialEntryLocked(src.ID).PP365
	if g == nil || g.URL != live.Config.URL || (write && !g.CanWrite) {
		a.mu.Unlock()
		return nil, "", errPP365Auth
	}
	c := a.pp365Clients[src.ID]
	if c == nil || c.binding != g.Device {
		var err error
		c, err = newPP365Client(*g)
		if err != nil {
			a.mu.Unlock()
			return nil, "", err
		}
		c.signer = a.signPP365
		if a.pp365Clients == nil {
			a.pp365Clients = make(map[string]*pp365Client)
		}
		a.pp365Clients[src.ID] = c
	}
	a.mu.Unlock()
	ticket, err := c.ticket(ctx, *g)
	if err != nil {
		return nil, "", err
	}
	if ticket.Name != path || (write && ticket.Permission != "write") {
		return nil, "", errPP365Auth
	}
	return c, ticket.Token, nil
}

func (a *App) readPP365(ctx context.Context, src Source, path string, limit int64) ([]byte, string, error) {
	return a.readPP365Text(ctx, src, path, limit, false)
}

func (a *App) readPP365Text(ctx context.Context, src Source, path string, limit int64, remoteOnly bool) ([]byte, string, error) {
	r, err := a.openPP365(ctx, src, path, pp365ReadOptions{mode: pp365Text, limit: limit, remoteOnly: remoteOnly})
	if err != nil {
		return nil, "", err
	}
	return r.data, r.version, nil
}

// Keep at most one immutable baseline per active source. Large files can be
// reloaded by revision without retaining them in memory.
func (c *pp365Client) rememberRevision(rev string, data []byte, supported bool) {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	c.cacheRevision, c.deltaSupported = rev, supported
	c.cacheData = nil
	if len(data) <= 16<<20 {
		c.cacheData = bytes.Clone(data)
	}
}

func (c *pp365Client) cachedRevision(rev string) ([]byte, bool) {
	c.cacheMu.Lock()
	defer c.cacheMu.Unlock()
	if c.cacheRevision != rev || c.cacheData == nil {
		return nil, false
	}
	return c.cacheData, c.deltaSupported
}

func (a *App) writePP365(ctx context.Context, src Source, path, version string, data []byte) (string, error) {
	binding, base, ok := strings.Cut(version, ".")
	if !ok || !pp365ID.MatchString(base) || !pp365ID.MatchString(binding) {
		return "", errPP365Conflict
	}
	if int64(len(data)) > maxExternalTextFile || !json.Valid(data) {
		return "", errors.New("无效的 PP 文件或文件过大")
	}
	c, token, err := a.pp365Source(ctx, src, path, true)
	if err != nil {
		return "", err
	}
	if c.binding != binding {
		return "", errPP365Conflict
	}
	baseline, supported := c.cachedRevision(base)
	if baseline == nil {
		// Read the immutable base revision, including after a host restart or
		// an uncertain response. This also negotiates delta support.
		res, err := c.do(ctx, http.MethodGet, "/v1/documents/"+c.doc+"?revision="+base, token, nil, "")
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		if res.Header.Get("X-PP365-Revision") != base || res.Header.Get("ETag") != `"`+base+`"` {
			return "", errPP365Conflict
		}
		baseline, err = io.ReadAll(io.LimitReader(res.Body, maxExternalTextFile+1))
		if err != nil || int64(len(baseline)) > maxExternalTextFile || !json.Valid(baseline) {
			return "", errors.New("pp365 基线读取失败")
		}
		supported = res.Header.Get("Accept-Patch") == "application/vnd.pp365.delta+json"
		c.rememberRevision(base, baseline, supported)
	}
	if !supported {
		return "", errors.New("pp365 服务端不支持增量保存，请先升级服务端；未上传文件")
	}
	delta, stored, err := makePPDelta(baseline, data)
	if err != nil {
		return "", err
	}
	if int64(len(stored)) > maxExternalTextFile {
		return "", errors.New("增量保存后的 PP 文件超过大小限制")
	}
	res, err := c.do(ctx, http.MethodPatch, "/v1/documents/"+c.doc, token, delta, base)
	if errors.Is(err, errPP365Representation) {
		// The server rejected this representation before writing anything.
		// Retry with an exact byte delta, never a full-file PUT.
		delta, err = makePPRawDelta(baseline, data)
		if err == nil {
			res, err = c.do(ctx, http.MethodPatch, "/v1/documents/"+c.doc, token, delta, base)
		}
	}
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	var result struct {
		ID string `json:"id"`
	}
	if json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&result) != nil || !pp365ID.MatchString(result.ID) ||
		res.Header.Get("ETag") != `"`+result.ID+`"` {
		return "", errors.New("pp365 保存结果未确认，请重新打开核对版本")
	}
	a.noteRemoteWrite(c, result.ID)
	c.rememberRevision(result.ID, stored, true)
	a.cachePP365Save(ctx, src, c, result.ID, int64(len(stored)), bytes.NewReader(stored), "")
	return binding + "." + result.ID, nil
}

func pp365Files(src Source, p string) ([]map[string]any, error) {
	if p != "." || src.Config.PPFile == "" {
		return nil, errors.New("pp365 引用仅包含一个文件")
	}
	name := src.Config.PPFile
	return []map[string]any{{"name": name, "path": name, "dir": false}}, nil
}
