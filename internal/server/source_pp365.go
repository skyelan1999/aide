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
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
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
	mu                   sync.Mutex
	http                 *http.Client
	origin, doc, binding string
	session              pp365Session
	signer               func([]byte) ([]byte, []byte, error)
}

var (
	pp365ID          = regexp.MustCompile(`^[0-9a-f]{32}$`)
	pp365Token       = regexp.MustCompile(`^(v1\.[a-zA-Z0-9_-]{124}|[0-9a-f]{64})$`)
	errPP365Link     = errors.New("请粘贴完整的 pp365 HTTPS 访问链接，包含 #access 加密凭据")
	errPP365Device   = errors.New("设备校验未通过，请在 pp365 设备页核对指纹，确认后重试")
	errPP365Auth     = errors.New("pp365 访问已失效，请检查链接有效期、授权和设备状态")
	errPP365Conflict = errors.New("pp365 文件已有更新，请保留草稿，重新打开核对后再保存")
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
	client := &http.Client{Transport: transport, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &pp365Client{http: client, origin: "https://" + u.Host, doc: strings.TrimPrefix(u.Path, "/share/"), binding: g.Device}, nil
}

func (c *pp365Client) do(ctx context.Context, method, endpoint, bearer string, body []byte, base string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.origin+endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, errPP365Link
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if base != "" {
		req.Header.Set("If-Match", `"`+base+`"`)
		req.Header.Set("Idempotency-Key", "aide-"+hash([]byte(c.binding+base+hash(body))))
		req.Header.Set("X-PP365-Conflict-Policy", "reject")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, errors.New("无法连接 pp365，请检查地址、端口和证书指纹")
	}
	if res.StatusCode == http.StatusOK {
		return res, nil
	}
	res.Body.Close()
	switch res.StatusCode {
	case 401, 404:
		return nil, errPP365Auth
	case 403:
		if endpoint == "/v1/shares/exchange" {
			return nil, errPP365Device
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
	c, token, err := a.pp365Source(ctx, src, path, false)
	if err != nil {
		return nil, "", err
	}
	res, err := c.do(ctx, http.MethodGet, "/v1/documents/"+c.doc, token, nil, "")
	if err != nil {
		return nil, "", err
	}
	defer res.Body.Close()
	rev := res.Header.Get("X-PP365-Revision")
	if !pp365ID.MatchString(rev) || res.Header.Get("ETag") != `"`+rev+`"` {
		return nil, "", errors.New("pp365 未提供有效版本")
	}
	if res.ContentLength > limit {
		return nil, "", errors.New("pp365 文件超过当前编辑器的大小限制")
	}
	var data []byte
	if res.ContentLength >= 0 {
		data = make([]byte, res.ContentLength)
		_, err = io.ReadFull(res.Body, data)
	} else {
		data, err = io.ReadAll(io.LimitReader(res.Body, limit+1))
	}
	if err != nil {
		return nil, "", errors.New("pp365 文件读取中断")
	}
	if int64(len(data)) > limit {
		return nil, "", errors.New("pp365 文件超过当前编辑器的大小限制")
	}
	if !json.Valid(data) {
		return nil, "", errors.New("pp365 文件格式无效")
	}
	return data, c.binding + "." + rev, nil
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
	res, err := c.do(ctx, http.MethodPut, "/v1/documents/"+c.doc, token, data, base)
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
	return binding + "." + result.ID, nil
}

func pp365Files(src Source, p string) ([]map[string]any, error) {
	if p != "." || src.Config.PPFile == "" {
		return nil, errors.New("pp365 引用仅包含一个文件")
	}
	name := src.Config.PPFile
	return []map[string]any{{"name": name, "path": name, "dir": false}}, nil
}
