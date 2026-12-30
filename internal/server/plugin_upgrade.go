package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const officialPluginPrefix = "https://github.com/skyelan1999/aide/tree/main/plugins/"

var officialPluginIDs = strings.Fields("archive-tools browser-control comm-serial comm-ssh comm-tcp comm-udp current-time lunar-calendar markdown-history office plugin-authoring sqlite terminal")

func pluginUpdateSource(p PluginManifest) string {
	if p.UpdateURL != "" && p.UpdateURL != officialPluginPrefix+p.ID {
		return p.UpdateURL
	}
	for _, id := range officialPluginIDs {
		if id == p.ID {
			return marketUpdatePrefix + id
		}
	}
	return ""
}
func (a *App) pluginPackageDigestLocked(id string) string {
	for _, p := range a.pluginRegistry.Plugins {
		if p.ID == id {
			return p.archiveDigest()
		}
	}
	return ""
}
func pluginPublicIP(ip net.IP) bool {
	if ip == nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
		return false
	}
	if v := ip.To4(); v != nil {
		return v[0] != 0 && !(v[0] == 100 && v[1] >= 64 && v[1] <= 127) && !(v[0] == 198 && (v[1] == 18 || v[1] == 19)) && !(v[0] == 192 && v[1] == 0 && v[2] <= 2) && !(v[0] == 198 && v[1] == 51 && v[2] == 100) && !(v[0] == 203 && v[1] == 0 && v[2] == 113)
	}
	return !(ip[0] == 0x20 && ip[1] == 0x01 && ip[2] == 0x0d && ip[3] == 0xb8)
}

// Local TUN proxies commonly resolve GitHub to RFC2544 Fake-IP addresses.
// Permit that range only for fixed official distribution hosts; TLS still checks
// the original hostname. Literal benchmark/private URLs remain forbidden.
func pluginResolvedIPAllowed(host string, ip net.IP) bool {
	if pluginPublicIP(ip) {
		return true
	}
	v := ip.To4()
	if v == nil || v[0] != 198 || (v[1] != 18 && v[1] != 19) {
		return false
	}
	switch strings.ToLower(host) {
	case "gitee.com", "raw.giteeusercontent.com", "atomgit.com", "api.atomgit.com", "api.github.com", "github.com", "raw.githubusercontent.com", "objects.githubusercontent.com", "release-assets.githubusercontent.com", "codeload.github.com":
		return true
	}
	return false
}
func pluginUpdateURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 2048 || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("升级地址必须是不含登录凭据的 HTTPS 地址")
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && !pluginPublicIP(ip) {
		return nil, errors.New("升级地址不能指向本机或私有网络")
	}
	return u, nil
}
func newPluginUpdateClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, errors.New("升级服务器地址解析失败")
		}
		if len(ips) == 0 {
			return nil, errors.New("升级服务器无可用地址")
		}
		for _, ip := range ips {
			if !pluginResolvedIPAllowed(host, ip.IP) {
				return nil, errors.New("升级服务器不能指向本机或私有网络")
			}
		}
		var last error
		for _, ip := range ips {
			var conn net.Conn
			conn, last = (&net.Dialer{Timeout: 15 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			if last == nil {
				return conn, nil
			}
		}
		return nil, last
	}
	return &http.Client{Transport: transport, Timeout: 45 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("升级下载重定向次数过多")
		}
		_, err := pluginUpdateURL(req.URL.String())
		return err
	}}
}

type pluginFetchHTTPStatus int

func (e pluginFetchHTTPStatus) Error() string { return fmt.Sprintf("插件下载返回 HTTP %d", e) }

func pluginFetch(ctx context.Context, client *http.Client, raw string, limit int64) ([]byte, error) {
	if _, err := pluginUpdateURL(raw); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "aide-plugin-upgrade")
	req.Header.Set("Accept", "application/vnd.github+json, application/zip, application/octet-stream")
	var resp *http.Response
	if officialMarketRequest(req.URL) {
		resp, err = downloadWithIdleTimeout(client, req, sourceIdleTimeout)
	} else {
		resp, err = client.Do(req)
	}
	if err != nil {
		return nil, errors.New("插件下载失败，请检查网络和升级地址")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, pluginFetchHTTPStatus(resp.StatusCode)
	}
	if resp.ContentLength > limit {
		return nil, errors.New("插件下载超过大小限制")
	}
	var body io.Reader = resp.Body
	if expected, ok := ctx.Value(pluginDownloadProgressKey{}).(int64); ok {
		total := resp.ContentLength
		if total <= 0 {
			total = expected
		}
		reportPluginProgress(ctx, "downloading", 0, total)
		body = &pluginProgressReader{Reader: resp.Body, ctx: ctx, total: total, last: time.Now()}
	}
	rawBytes, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil {
		return nil, errors.New("插件下载中断")
	}
	if int64(len(rawBytes)) > limit {
		return nil, errors.New("插件下载超过大小限制")
	}
	return rawBytes, nil
}

// Copy existing local data and dependencies without following external links.
func copyPluginForUpgrade(source, dest string) error {
	var count int
	var size int64
	var buffer [32 << 10]byte
	rooted, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer rooted.Close()
	return filepath.WalkDir(source, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		count++
		if count > 50000 {
			return errors.New("插件本地文件过多，未执行替换")
		}
		rel, err := filepath.Rel(source, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		if info.Mode()&os.ModeSymlink != 0 {
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(path), link))
			if filepath.IsAbs(link) || !pluginResourceContains(source, resolved) {
				return errors.New("插件含指向外部的链接，未执行替换")
			}
			return os.Symlink(link, target)
		}
		if !info.Mode().IsRegular() {
			return errors.New("插件含特殊文件，未执行替换")
		}
		size += info.Size()
		if size > 1<<30 {
			return errors.New("插件本地数据超过 1 GiB，未执行替换")
		}
		input, err := rooted.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		current, err := input.Stat()
		if err != nil || !current.Mode().IsRegular() {
			input.Close()
			return errors.New("插件文件在复制时已变化")
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			input.Close()
			return err
		}
		err = copyPluginUpgradeFile(out, input, info.Size(), buffer[:])
		_ = input.Close()
		closeErr := out.Close()
		if err != nil {
			return err
		}
		return closeErr
	})
}

func copyPluginUpgradeFile(dst io.Writer, src io.Reader, size int64, buffer []byte) error {
	// File.ReadFrom can use copy_file_range, which can fail on shared mounts
	// even when ordinary reads and writes work. Keep the copy length bounded.
	written, err := io.CopyBuffer(struct{ io.Writer }{dst}, io.LimitReader(src, size), buffer)
	if err == nil && written != size {
		return io.EOF
	}
	return err
}

func writePluginCandidate(root string, files map[string][]byte) error {
	for rel, contents := range files {
		if rel == "manifest.json" {
			continue
		}
		target := filepath.Join(root, filepath.FromSlash(rel))
		parent := filepath.Dir(target)
		for p := parent; p != root; p = filepath.Dir(p) {
			if info, err := os.Lstat(p); err == nil && (!info.IsDir() || info.Mode()&os.ModeSymlink != 0) {
				return errors.New("新版文件与本地链接或文件冲突")
			}
		}
		if err := os.MkdirAll(parent, 0755); err != nil {
			return err
		}
		temp, err := os.CreateTemp(parent, ".upgrade-file-")
		if err != nil {
			return err
		}
		name := temp.Name()
		_, err = temp.Write(contents)
		if err == nil {
			err = temp.Sync()
		}
		ce := temp.Close()
		if err == nil {
			err = ce
		}
		if err == nil {
			err = os.Chmod(name, 0644)
		}
		if err == nil {
			err = os.Rename(name, target)
		}
		_ = os.Remove(name)
		if err != nil {
			return err
		}
	}
	return nil
}

type pluginUpgradeJournal struct {
	ID     string         `json:"id"`
	Backup string         `json:"backup"`
	Stage  string         `json:"stage"`
	Digest string         `json:"digest"`
	Old    PluginManifest `json:"old"`
}

func (a *App) recoverPluginUpgrades() error {
	names, err := filepath.Glob(filepath.Join(a.pluginsPath, ".upgrade-journal-*.json"))
	if err != nil {
		return err
	}
	for _, name := range names {
		info, err := os.Lstat(name)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() > 128<<10 {
			return errors.New("插件升级恢复记录类型或大小无效")
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		var journal pluginUpgradeJournal
		if json.Unmarshal(raw, &journal) != nil || !pluginIDPattern.MatchString(journal.ID) || journal.Old.ID != journal.ID || filepath.Base(journal.Backup) != journal.Backup || !strings.HasPrefix(journal.Backup, ".upgrade-backup-") || filepath.Base(journal.Stage) != journal.Stage || !strings.HasPrefix(journal.Stage, ".upgrade-stage-") {
			return errors.New("插件升级恢复记录无效")
		}
		committed := false
		index := -1
		for i, p := range a.pluginRegistry.Plugins {
			if p.ID == journal.ID {
				index = i
				committed = p.archiveDigest() == journal.Digest && journal.Digest != ""
				break
			}
		}
		destination := filepath.Join(a.pluginsPath, journal.ID)
		backup := filepath.Join(a.pluginsPath, journal.Backup)
		if committed {
			if info, e := os.Lstat(destination); e != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return errors.New("已提交插件升级目录缺失，需要恢复备份")
			}
		} else if info, e := os.Lstat(backup); e == nil {
			if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return errors.New("插件升级备份目录无效")
			}
			failed := filepath.Join(a.pluginsPath, ".upgrade-failed-"+journal.ID+"-"+newID()[:8])
			if _, e := os.Lstat(destination); e == nil {
				if e = os.Rename(destination, failed); e != nil {
					return e
				}
			} else if !errors.Is(e, os.ErrNotExist) {
				return e
			}
			if err = os.Rename(backup, destination); err != nil {
				return err
			}
			if index >= 0 {
				a.pluginRegistry.Plugins[index] = journal.Old
			} else {
				a.pluginRegistry.Plugins = append(a.pluginRegistry.Plugins, journal.Old)
			}
			if err = a.savePluginRegistry(); err != nil {
				return err
			}
		} else if !errors.Is(e, os.ErrNotExist) {
			return e
		}
		if err = os.RemoveAll(filepath.Join(a.pluginsPath, journal.Stage)); err != nil {
			return err
		}
		if err = os.Remove(name); err != nil {
			return err
		}
	}
	return nil
}
