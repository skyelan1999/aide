package server

import (
	"compress/flate"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path/filepath"
	"strings"
)

const drawioFileStart = "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<mxfile host=\"app.diagrams.net\"><diagram name=\"Page-1\" id=\"page1\">"
const drawioFileEnd = "</diagram></mxfile>"

type drawioElement struct {
	XMLName  xml.Name
	Attrs    []xml.Attr      `xml:",any,attr"`
	Text     string          `xml:",chardata"`
	Children []drawioElement `xml:",any"`
}

func parseDrawioElement(text string) (drawioElement, error) {
	decoder := xml.NewDecoder(strings.NewReader(text))
	var element drawioElement
	if err := decoder.Decode(&element); err != nil {
		return element, err
	}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return element, nil
		}
		if err != nil {
			return element, err
		}
		switch token := token.(type) {
		case xml.Comment:
		case xml.CharData:
			if strings.TrimSpace(string(token)) == "" {
				continue
			}
			return element, errors.New("unexpected XML after draw.io root")
		default:
			return element, errors.New("unexpected XML after draw.io root")
		}
	}
}

// Only count cells the viewer can find directly under the model's root (also
// allowing draw.io's user-object wrappers). A nested mxGraphModel is not a cell.
func drawioHasCells(model drawioElement) bool {
	if model.XMLName.Local != "mxGraphModel" || len(model.Children) != 1 || model.Children[0].XMLName.Local != "root" {
		return false
	}
	for _, child := range model.Children[0].Children {
		cells := []drawioElement{child}
		if child.XMLName.Local == "object" || child.XMLName.Local == "UserObject" {
			cells = child.Children
		}
		for _, cell := range cells {
			if cell.XMLName.Local != "mxCell" {
				continue
			}
			for _, attr := range cell.Attrs {
				if (attr.Name.Local == "vertex" || attr.Name.Local == "edge") && attr.Value == "1" {
					return true
				}
			}
		}
	}
	return false
}

func drawioPageModel(page drawioElement) (drawioElement, error) {
	if len(page.Children) == 1 && strings.TrimSpace(page.Text) == "" && page.Children[0].XMLName.Local == "mxGraphModel" {
		return page.Children[0], nil
	}
	if len(page.Children) != 0 {
		return drawioElement{}, errors.New("a draw.io page must contain one graph model")
	}
	if strings.TrimSpace(page.Text) == "" {
		return drawioElement{}, nil
	}
	compressed := base64.NewDecoder(base64.StdEncoding, strings.NewReader(strings.TrimSpace(page.Text)))
	reader := flate.NewReader(compressed)
	defer reader.Close()
	// Match the existing 8 MiB per-page expansion budget of the local viewer.
	const previewPageBytes = 8 << 20
	bytes, err := io.ReadAll(io.LimitReader(reader, previewPageBytes+1))
	if err != nil || len(bytes) > previewPageBytes {
		return drawioElement{}, errors.New("invalid or oversized compressed draw.io page")
	}
	decoded, err := url.PathUnescape(string(bytes))
	if err != nil {
		return drawioElement{}, err
	}
	return parseDrawioElement(decoded)
}

func normalizeWorkspaceDiagram(input string) (string, error) {
	text := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(input), "\ufeff"))
	// Strip an optional declaration only for wrapping; keep it on full files.
	body := text
	if strings.HasPrefix(body, "<?xml ") {
		if end := strings.Index(body, "?>"); end >= 0 {
			body = strings.TrimSpace(body[end+2:])
		}
	}
	original, err := parseDrawioElement(text)
	if err == nil {
		switch original.XMLName.Local {
		case "mxfile":
			visible := false
			for _, page := range original.Children {
				if page.XMLName.Local != "diagram" {
					return "", errors.New("unexpected element under mxfile")
				}
				model, err := drawioPageModel(page)
				if err != nil {
					return "", err
				}
				visible = visible || drawioHasCells(model)
			}
			if visible {
				return text, nil
			}
			return "", errors.New("draw.io has no drawable cells")
		case "mxGraphModel":
			if drawioHasCells(original) {
				return drawioFileStart + body + drawioFileEnd, nil
			}
			return "", errors.New("draw.io graph model has no drawable cells")
		}
	}
	// Legacy tool calls may supply a bare list of mxCell elements instead.
	fragment, fragErr := parseDrawioElement("<root>" + body + "</root>")
	if fragErr != nil || strings.TrimSpace(fragment.Text) != "" {
		return "", errors.New("expected mxfile, mxGraphModel, or mxCell XML")
	}
	hasZero, hasOne := false, false
	for _, child := range fragment.Children {
		if child.XMLName.Local != "mxCell" && child.XMLName.Local != "object" && child.XMLName.Local != "UserObject" {
			return "", errors.New("unexpected element in draw.io cell fragment")
		}
		for _, attr := range child.Attrs {
			if attr.Name.Local == "id" && child.XMLName.Local == "mxCell" {
				hasZero = hasZero || attr.Value == "0"
				hasOne = hasOne || attr.Value == "1"
			}
		}
	}
	if !drawioHasCells(drawioElement{XMLName: xml.Name{Local: "mxGraphModel"}, Children: []drawioElement{fragment}}) {
		return "", errors.New("draw.io has no drawable cells")
	}
	layers := ""
	if !hasZero {
		layers += `<mxCell id="0"/>`
	}
	if !hasOne {
		layers += `<mxCell id="1" parent="0"/>`
	}
	return drawioFileStart + "<mxGraphModel><root>" + layers + body + "</root></mxGraphModel>" + drawioFileEnd, nil
}

func (a *App) createDiagram(path, input string) string {
	if err := safePath(path); err != nil {
		return "创建失败: " + err.Error()
	}
	if !strings.EqualFold(filepath.Ext(path), ".drawio") {
		return "创建失败: 文件名必须以 .drawio 结尾"
	}
	diagram, err := normalizeWorkspaceDiagram(input)
	if err != nil {
		return "创建失败: " + err.Error()
	}
	if err := a.writeWorkspaceText(path, []byte(diagram)); err != nil {
		return "创建失败: " + err.Error()
	}
	link := (&url.URL{Path: "/workspace/" + path}).EscapedPath()
	return fmt.Sprintf("图表已创建: %s\n工作区文件链接: [打开画图](<%s>)", path, link)
}
