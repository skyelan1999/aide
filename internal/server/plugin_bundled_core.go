package server

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/crc32"
	"slices"
)

// A signed delivery contains its client's digest, so the ZIP containing both
// must have a separate identity. The native verifier always sees the exact
// client bytes. The market and upgrade journal always use the transport hash.
const (
	bundledCoreFeature = "bundled-license-core-v1"
	maxBundledPlugin   = 96 << 20
)

type marketBundle struct {
	Package string `json:"package"`
	SHA256  string `json:"sha256"`
	Bytes   int64  `json:"bytes"`
}

func supportsCoreBundle(id string) bool {
	switch id {
	case "professional-project", "pp-customer", "pp-leadership":
		return true
	}
	return false
}
func (p marketPlugin) validateBundle() error {
	b := p.BundledPackage
	if (b != nil) != slices.Contains(p.Features, bundledCoreFeature) {
		return errors.New("加密核心安装包与所需能力不匹配")
	}
	if b == nil {
		return nil
	}
	if !supportsCoreBundle(p.ID) || p.Distribution != "public" || !marketSHA.MatchString(b.SHA256) || b.SHA256 == p.SHA256 || b.Bytes <= p.Bytes || b.Bytes > maxBundledPlugin || b.Package != "packages/"+p.ID+"/"+p.Version+"-"+b.SHA256[:12]+".zip" {
		return errors.New("加密核心安装包描述无效")
	}
	return nil
}

// Keep the original catalog intact in the cache. Older hosts without the
// required feature reject only these entries, not the entire catalog.
func (p marketPlugin) delivery() marketPlugin {
	if b := p.BundledPackage; b != nil {
		p.clientSHA256 = p.SHA256
		p.clientBytes = p.Bytes
		p.Package, p.SHA256, p.Bytes = b.Package, b.SHA256, b.Bytes
	}
	return p
}
func (p PluginManifest) archiveDigest() string {
	if p.ManagedLicenseCore && p.BundleSHA256 != "" {
		return p.BundleSHA256
	}
	return p.PackageSHA256
}
func archiveHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type pluginArchive struct {
	manifest     PluginManifest
	files        map[string][]byte
	client, core []byte
}

var errCoreBundle = errors.New("商业安装包不完整或已损坏，请重新下载包含加密核心的完整 ZIP")

// Do not expand nested archives or expose core.ppupdate to the plugin. Only
// two stored, regular members are allowed. Validate their bounds and CRCs
// before passing the client to the existing plugin parser.
func parseInstallArchive(raw []byte) (pluginArchive, error) {
	var a pluginArchive
	if len(raw) > maxBundledPlugin {
		return a, errCoreBundle
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(z.File) > maxPluginFiles {
		return a, errors.New("插件 ZIP 包无效")
	}
	embedded := false
	for _, f := range z.File {
		if f.Name == "core.ppupdate" || f.Name == "client.zip" {
			embedded = true
		}
	}
	if !embedded {
		if len(raw) > maxPluginBundle {
			return a, errors.New("普通插件 ZIP 包超过 24 MiB")
		}
		a.client = raw
	} else {
		if len(z.File) != 2 || z.Comment != "" {
			return a, errCoreBundle
		}
		for _, f := range z.File {
			off, e := f.DataOffset()
			if e != nil || off < 0 || off >= int64(len(raw)) || !f.Mode().IsRegular() || f.Method != zip.Store || f.Flags & ^uint16(0x800) != 0 || len(f.Extra) != 0 || f.Comment != "" || f.UncompressedSize64 == 0 || f.UncompressedSize64 != f.CompressedSize64 || f.UncompressedSize64 > uint64(int64(len(raw))-off) {
				return pluginArchive{}, errCoreBundle
			}
			part := raw[off : off+int64(f.UncompressedSize64)]
			if crc32.ChecksumIEEE(part) != f.CRC32 {
				return pluginArchive{}, errCoreBundle
			}
			switch f.Name {
			case "client.zip":
				if len(part) > maxPluginBundle {
					return pluginArchive{}, errCoreBundle
				}
				a.client = part
			case "core.ppupdate":
				a.core = part
			default:
				return pluginArchive{}, errCoreBundle
			}
		}
		if a.client == nil || a.core == nil {
			return pluginArchive{}, errCoreBundle
		}
	}
	a.manifest, a.files, err = parsePluginBundle(a.client)
	if err != nil {
		return pluginArchive{}, err
	}
	a.manifest.BundleSHA256 = ""
	a.manifest.ManagedLicenseCore = false
	a.manifest.PackageSHA256 = ""
	if embedded {
		var flags struct {
			Commercial struct {
				Offline  bool `json:"offlineLicense"`
				Required bool `json:"coreRequired"`
			} `json:"commercial"`
		}
		if !supportsCoreBundle(a.manifest.ID) || json.Unmarshal(a.files["manifest.json"], &flags) != nil || !flags.Commercial.Offline || !flags.Commercial.Required || a.manifest.Version == "" {
			return pluginArchive{}, errCoreBundle
		}
	}
	return a, nil
}

// Always validate the supplied delivery, even if a cached core exists. The
// native runtime verifies the signature and entitlement before atomic storage.
func (a pluginArchive) prepare(ctx context.Context, m *PluginManifest, online bool, outer string) error {
	if a.core == nil {
		return preparePluginLicense(ctx, m, a.files, a.client, online)
	}
	b, err := licenseBridge()
	if err != nil {
		return err
	}
	digest := archiveHash(a.client)
	if err = b.prepareDelivery(ctx, m.ID, m.Version, digest, false, bytes.NewReader(a.core)); err != nil {
		return err
	}
	m.ManagedLicenseCore = true
	m.PackageSHA256 = digest
	m.BundleSHA256 = outer
	return nil
}
