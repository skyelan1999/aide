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
	const maxDocs = 1500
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
	// 本地工作区按文件 mtime+大小增量复用已解析段落；引用源保持只读直读。
	cacheKey := a.wsID() + "\x00" + sourceID
	cached := sourceID == ""
	seen := make(map[string]struct{}, maxFiles)
	// 每次调用按需扫描工作区或单个启用的文件型引用源，不持久化副本。
	var walkDir func(dir string)
	walkDir = func(dir string) {
		if fileCount >= maxFiles || len(docs) >= maxDocs {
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
			if fileCount >= maxFiles || len(docs) >= maxDocs {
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
			if cached {
				if info, statErr := wsRoot.Stat(p); statErr == nil {
					seen[p] = struct{}{}
					if fileDocs, ok := a.semanticCorpus.lookup(cacheKey, p, info.Size(), info.ModTime()); ok {
						docs = appendSemanticDocs(docs, fileDocs, maxDocs)
						continue
					}
					fileDocs := semanticDocsFromText(p, readSemanticFile(wsRoot, p, ext))
					a.semanticCorpus.store(cacheKey, p, info.Size(), info.ModTime(), fileDocs)
					docs = appendSemanticDocs(docs, fileDocs, maxDocs)
					continue
				}
				docs = appendSemanticDocs(docs, semanticDocsFromText(p, readSemanticFile(wsRoot, p, ext)), maxDocs)
				continue
			}
			docs = appendSemanticDocs(docs, semanticDocsFromText(p, a.readSemanticSourceFile(source, p, ext)), maxDocs)
		}
	}
	walkDir(".")
	if cached {
		a.semanticCorpus.retain(cacheKey, seen)
	}
	return docs, source.Name, ""
}

// appendSemanticDocs appends parsed paragraphs while keeping the corpus bound
// identical to the previous per-flush limit.
func appendSemanticDocs(docs, add []tfidfDoc, limit int) []tfidfDoc {
	if len(docs) >= limit {
		return docs
	}
	if room := limit - len(docs); len(add) > room {
		add = add[:room]
	}
	return append(docs, add...)
}

// readSemanticSourceFile returns the text of one file in a reference source;
// unreadable or oversized files yield nil.
func (a *App) readSemanticSourceFile(source Source, p, ext string) []byte {
	var b []byte
	var err error
	if ext == ".pdf" {
		var raw []byte
		raw, err = a.readSourceRaw(source, p)
		if err == nil {
			var extracted string
			extracted, err = officeExtractText(raw, ext)
			b = []byte(extracted)
		}
	} else {
		b, err = a.readSourceText(source, p)
	}
	if err != nil || len(b) > 200*1024 {
		return nil
	}
	return b
}

// readSemanticFile returns the text used for indexing; unreadable or oversized
// files yield nil and keep their place in the walk.
func readSemanticFile(wsRoot *os.Root, p, ext string) []byte {
	var b []byte
	var err error
	if ext == ".pdf" {
		var raw []byte
		raw, err = readRawBytes(wsRoot, p)
		if err == nil {
			var extracted string
			extracted, err = officeExtractText(raw, ext)
			b = []byte(extracted)
		}
	} else {
		b, err = readText(wsRoot, p)
	}
	if err != nil || len(b) > 200*1024 {
		return nil
	}
	return b
}

// semanticDocsFromText splits one file into paragraph documents. Paragraphs
// shorter than 10 runes and paragraphs without tokens are skipped.
func semanticDocsFromText(p string, b []byte) []tfidfDoc {
	if len(b) == 0 {
		return nil
	}
	content := string(b)
	lines := strings.Split(content, "\n")
	var docs []tfidfDoc
	var buf []string
	startLine := 1
	flush := func(endLine int) {
		if len(buf) == 0 {
			return
		}
		para := strings.TrimSpace(strings.Join(buf, "\n"))
		if len([]rune(para)) < 10 {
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
	return docs
}

// tfidfDoc aliases the extracted ranking type so corpus construction and
// tests keep their local vocabulary while the scoring rules live in
// internal/searchrank.
type tfidfDoc = searchrank.Doc

func tokenizeTFIDF(s string) []string { return searchrank.Tokenize(s) }

func rankSemanticSearch(query, sourceID, sourceName string, docs []tfidfDoc) string {
	return searchrank.Rank(query, sourceID, sourceName, docs)
}
