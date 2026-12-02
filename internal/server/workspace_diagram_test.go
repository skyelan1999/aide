package server

import (
	"bytes"
	"compress/flate"
	"encoding/base64"
	"net/url"
	"strings"
	"testing"
)

func TestNormalizeWorkspaceDiagram(t *testing.T) {
	cell := `<mxCell id="2" parent="1" vertex="1" value="双相机"><mxGeometry x="50" y="60" width="120" height="50" as="geometry"/></mxCell>`
	model := `<mxGraphModel><root><mxCell id="0"/><mxCell id="1" parent="0"/>` + cell + `</root></mxGraphModel>`
	var compressed bytes.Buffer
	zipper, _ := flate.NewWriter(&compressed, flate.DefaultCompression)
	_, _ = zipper.Write([]byte(url.PathEscape(model)))
	if err := zipper.Close(); err != nil {
		t.Fatal(err)
	}
	for name, input := range map[string]string{
		"declared file":     "\ufeff  " + drawioFileStart + model + drawioFileEnd,
		"raw model":         model,
		"declared model":    `<?xml version="1.0"?>` + model,
		"single cell":       cell,
		"cells with layers": `<mxCell id="0"/><mxCell id="1" parent="0"/>` + cell,
		"compressed page":   drawioFileStart + base64.StdEncoding.EncodeToString(compressed.Bytes()) + drawioFileEnd,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := normalizeWorkspaceDiagram(input)
			if err != nil {
				t.Fatal(err)
			}
			doc, err := parseDrawioElement(got)
			if err != nil || doc.XMLName.Local != "mxfile" || len(doc.Children) != 1 {
				t.Fatalf("invalid output: %v %s", err, got)
			}
			m, err := drawioPageModel(doc.Children[0])
			if err != nil || !drawioHasCells(m) {
				t.Fatalf("output cannot be rendered: %v %s", err, got)
			}
			if strings.Count(got, `id="0"`) != 1 && name != "compressed page" {
				t.Fatalf("duplicate or missing layer: %s", got)
			}
		})
	}
	for _, input := range []string{"", "<mxfile/>", "<mxGraphModel><root/></mxGraphModel>",
		"<mxGraphModel><root>" + model + "</root></mxGraphModel>",
		"<mxGraphModel><root></mxGraphModel>",
		drawioFileStart + "not a compressed graph" + drawioFileEnd,
		drawioFileStart + "<not-a-graph/>" + drawioFileEnd,
	} {
		if _, err := normalizeWorkspaceDiagram(input); err == nil {
			t.Errorf("invalid input accepted: %s", input)
		}
	}
}
