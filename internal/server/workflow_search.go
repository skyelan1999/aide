package server

import (
	"aide/internal/searchrank"
	"os"
	"path/filepath"
	"strings"
)

// semanticSearch 离线 TF-IDF 余弦相似度（非向量 embedding）。
func (a *App) semanticSearch(query, sourceID string, wsRoot *os.Root) string {
	if strings.TrimSpace(query) == "" {
		return "缺少 query"
	}
	docs, sourceName, errorMessage := a.semanticSearchCorpus(sourceID, wsRoot)
	if errorMessage != "" {
		return errorMessage
	}
	return rankSemanticSearch(query, sourceID, sourceName, docs)
}

func (a *App) semanticSearchCorpus(sourceID string, wsRoot *os.Root) ([]tfidfDoc, string, string) {
	exts := map[string]bool{".go": true, ".js": true, ".md": true, ".txt": true, ".py": true, ".json": true, ".css": true, ".html": true, ".sh": true, ".pdf": true}
	skipDirs := map[string]bool{".git": true, "vendor": true, "node_modules": true, "drawio": true}
	var docs []tfidfDoc
	fileCount := 0
	const maxFiles = 200
	var source Source
	if sourceID != "" {
		a.mu.Lock()
		var ok bool
		source, ok = a.findSource(sourceID)
		allowed := ok && sourceAIVisible(source, a.wsID())
		a.mu.Unlock()
		if !allowed {
			return nil, "", "引用来源不存在或已停用"
		}
		if source.Type == "mcp" {
			return nil, "", "MCP 引用源不提供文件正文，无法进行本地全文检索"
		}
	}
	// 每次调用按需扫描工作区或单个启用的文件型引用源，不持久化副本。
	var walkDir func(dir string)
	walkDir = func(dir string) {
		if fileCount >= maxFiles {
			return
		}
		var items []map[string]any
		var err error
		if sourceID != "" {
			items, err = a.listSourceDir(source, dir)
		} else {
			items, err = a.listLocalDir(wsRoot, dir)
		}
		if err != nil {
			return
		}
		for _, it := range items {
			if fileCount >= maxFiles || len(docs) >= 1500 {
				return
			}
			name, _ := it["name"].(string)
			p, _ := it["path"].(string)
			isDir, _ := it["dir"].(bool)
			if isDir {
				if skipDirs[name] {
					continue
				}
				walkDir(p)
				continue
			}
			ext := strings.ToLower(filepath.Ext(name))
			if !exts[ext] {
				continue
			}
			fileCount++
			var b []byte
			var rerr error
			if sourceID != "" {
				if ext == ".pdf" {
					var raw []byte
					raw, rerr = a.readSourceRaw(source, p)
					if rerr == nil {
						var extracted string
						extracted, rerr = officeExtractText(raw, ext)
						b = []byte(extracted)
					}
				} else {
					b, rerr = a.readSourceText(source, p)
				}
			} else if ext == ".pdf" {
				var raw []byte
				raw, rerr = readRawBytes(wsRoot, p)
				if rerr == nil {
					var extracted string
					extracted, rerr = officeExtractText(raw, ext)
					b = []byte(extracted)
				}
			} else {
				b, rerr = readText(wsRoot, p)
			}
			if rerr != nil || len(b) > 200*1024 {
				continue
			}
			content := string(b)
			lines := strings.Split(content, "\n")
			var buf []string
			startLine := 1
			flush := func(endLine int) {
				if len(buf) == 0 {
					return
				}
				para := strings.TrimSpace(strings.Join(buf, "\n"))
				if len([]rune(para)) < 10 || len(docs) >= 1500 {
					return
				}
				toks := tokenizeTFIDF(para)
				if len(toks) == 0 {
					return
				}
				tf := map[string]float64{}
				for _, tk := range toks {
					tf[tk]++
				}
				docs = append(docs, tfidfDoc{Path: p, Start: startLine, End: endLine, Text: para, TF: tf})
			}
			for i, line := range lines {
				if strings.TrimSpace(line) == "" {
					flush(i) // i 是 0-based；上一个内容行的 1-based 行号 = i
					buf = nil
					startLine = i + 2
				} else {
					buf = append(buf, line)
				}
			}
			flush(len(lines))
		}
	}
	walkDir(".")
	return docs, source.Name, ""
}

// tfidfDoc aliases the extracted ranking type so corpus construction and
// tests keep their local vocabulary while the scoring rules live in
// internal/searchrank.
type tfidfDoc = searchrank.Doc

func tokenizeTFIDF(s string) []string { return searchrank.Tokenize(s) }

func rankSemanticSearch(query, sourceID, sourceName string, docs []tfidfDoc) string {
	return searchrank.Rank(query, sourceID, sourceName, docs)
}
