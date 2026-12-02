package server

import (
	"archive/zip"
	"encoding/xml"
	"io"
	"io/fs"
	"strings"
)

// Read members directly from the archive. Never extract paths from the manifest.
func validCompressedMusicXML(input io.ReaderAt, size int64, remaining *int64) bool {
	if size <= 0 || size > *remaining {
		return false
	}
	*remaining -= size
	z, err := zip.NewReader(input, size)
	if err != nil || len(z.File) > deliveryBaselineEntries {
		return false
	}
	readMember := func(name string, limit int64) ([]byte, bool) {
		limit = min(limit, *remaining)
		var found *zip.File
		for _, f := range z.File {
			if f.Name == name {
				if found != nil || !f.Mode().IsRegular() || f.UncompressedSize64 > uint64(limit) {
					return nil, false
				}
				found = f
			}
		}
		if found == nil {
			return nil, false
		}
		r, err := found.Open()
		if err != nil {
			return nil, false
		}
		defer r.Close()
		b, err := io.ReadAll(io.LimitReader(r, limit+1))
		*remaining -= min(int64(len(b)), limit)
		return b, err == nil && int64(len(b)) <= limit && uint64(len(b)) == found.UncompressedSize64
	}
	manifest, ok := readMember("META-INF/container.xml", 1<<20)
	var container struct {
		XMLName xml.Name `xml:"container"`
		Roots   []struct {
			Path string `xml:"full-path,attr"`
		} `xml:"rootfiles>rootfile"`
	}
	if !ok || xml.Unmarshal(manifest, &container) != nil || len(container.Roots) == 0 {
		return false
	}
	root := container.Roots[0].Path
	if !fs.ValidPath(root) || root == "." || strings.Contains(root, "\\") {
		return false
	}
	content, ok := readMember(root, *remaining)
	var doc struct{ XMLName xml.Name }
	if !ok || xml.Unmarshal(content, &doc) != nil {
		return false
	}
	switch doc.XMLName.Local {
	case "score-partwise", "score-timewise", "opus":
		return true
	}
	return false
}
