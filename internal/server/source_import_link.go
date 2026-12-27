package server

import (
	"context"
	"net"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"unicode"
)

// Stable across registry round-trips, including edits by older clients.
// Manually configured links retain their existing policies.
const browserLinkPrefix = "browser-link-"

func isBrowserLink(src Source) bool {
	return src.Type == "link" && strings.HasPrefix(src.ID, browserLinkPrefix)
}

var browserDNSName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

func publicBrowserLink(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || strings.ContainsAny(raw, "?#\\") ||
		strings.ContainsAny(u.Path, "?#\\") || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 ||
		strings.Contains(strings.ToLower(u.Path), "/share/") || sourceSecretInName.MatchString(u.Path) ||
		strings.HasSuffix(u.Host, ":") || (u.Port() != "" && u.Port() != "443") {
		return nil, errImportSource
	}
	host := strings.ToLower(u.Hostname())
	if ip := net.ParseIP(host); ip != nil {
		if !pluginPublicIP(ip) {
			return nil, errImportSource
		}
		u.Host = ip.String()
		if ip.To4() == nil {
			u.Host = "[" + u.Host + "]"
		}
	} else {
		if len(host) > 253 || !browserDNSName.MatchString(host) ||
			strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".localhost") ||
			strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".lan") {
			return nil, errImportSource
		}
		u.Host = host
	}
	return u, nil
}

// Do not fetch on import. Resolve on every read and pin the checked address for
// this transfer, without curlrc, proxy, redirects, globbing or credentials.
func (a *App) browserLinkCommand(ctx context.Context, src Source, options []string) (*exec.Cmd, error) {
	target, err := publicBrowserLink(src.Config.URL)
	if err != nil {
		return nil, err
	}
	args := []string{"-q", "--globoff", "--noproxy", "*", "--proto", "=https", "--location", "--max-redirs", "0", "--fail", "--silent", "--show-error"}
	args = append(args, options...)
	host := target.Hostname()
	if net.ParseIP(host) == nil {
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil || len(ips) == 0 {
			return nil, errImportSource
		}
		for _, addr := range ips {
			if !pluginPublicIP(addr.IP) {
				return nil, errImportSource
			}
		}
		ip := ips[0].IP
		dest := ip.String()
		if ip.To4() == nil {
			dest = "[" + dest + "]"
		}
		args = append(args, "--resolve", host+":443:"+dest)
	}
	return exec.CommandContext(ctx, a.curlBin, append(args, "--", target.String())...), nil
}
