// Package searchrank implements the offline lexical ranking used by
// semantic_search. It is pure text processing: no workspace access, no model
// calls, no persistent state. Keeping it outside internal/server lets the
// ranking rules be tested and reused without the server's App graph.
package searchrank

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"unicode"
)

// Doc is one indexable passage: its location, text and term frequencies.
type Doc struct {
	Path  string
	Start int
	End   int
	Text  string
	TF    map[string]float64
}

// stopwords covers common English words and Chinese function characters.
var stopwords = map[string]bool{
	"the": true, "a": true, "an": true, "is": true, "are": true, "was": true, "were": true,
	"的": true, "了": true, "在": true, "是": true, "我": true, "有": true, "和": true,
	"就": true, "不": true, "人": true, "都": true, "一": true, "上": true, "也": true,
	"很": true, "到": true, "说": true, "要": true, "去": true, "你": true, "会": true,
	"着": true, "没有": true, "看": true, "好": true, "自己": true, "这": true,
}

// Tokenize splits English on spaces/punctuation (lowercased) and Chinese into
// single characters plus adjacent bigrams.
func Tokenize(s string) []string {
	var out []string
	var buf []rune
	flushWord := func() {
		if len(buf) == 0 {
			return
		}
		w := strings.ToLower(string(buf))
		if !stopwords[w] && len(w) > 1 {
			out = append(out, w)
		}
		buf = nil
	}
	var hanRun []rune
	flushHan := func() {
		for i, r := range hanRun {
			ch := string(r)
			if !stopwords[ch] {
				out = append(out, ch)
			}
			if i+1 < len(hanRun) {
				bg := string(hanRun[i]) + string(hanRun[i+1])
				out = append(out, bg)
			}
		}
		hanRun = nil
	}
	for _, r := range s {
		switch {
		// Han must be checked before the generic letter branch: Han runes are
		// letters too, and letting them fall into buf would emit one token per
		// whitespace-delimited phrase instead of the documented single
		// characters plus bigrams.
		case unicode.Is(unicode.Han, r):
			flushWord()
			hanRun = append(hanRun, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushHan()
			buf = append(buf, r)
		default:
			flushWord()
			flushHan()
		}
	}
	flushWord()
	flushHan()
	return out
}

// Rank scores docs against query with TF-IDF cosine similarity and renders the
// same bounded top-5 report semantic_search has always returned.
func Rank(query, sourceID, sourceName string, docs []Doc) string {
	if len(docs) == 0 {
		where := "工作区"
		if sourceID != "" {
			where = "引用源 " + sourceName
		}
		return where + "中未扫描到可索引的文本片段。（本地 TF-IDF 检索，非向量 embedding）"
	}
	// document frequency
	df := map[string]int{}
	for _, d := range docs {
		seen := map[string]bool{}
		for tk := range d.TF {
			if !seen[tk] {
				df[tk]++
				seen[tk] = true
			}
		}
	}
	N := float64(len(docs))
	idf := func(tk string) float64 {
		return math.Log(N/float64(1+df[tk])) + 1
	}
	// score each doc against query
	qtoks := Tokenize(query)
	if len(qtoks) == 0 {
		return "查询未提取到有效词元。（本地 TF-IDF 语义搜索，非向量 embedding）"
	}
	qvec := map[string]float64{}
	for _, tk := range qtoks {
		qvec[tk]++
	}
	var qnorm float64
	for tk, f := range qvec {
		qvec[tk] = f * idf(tk)
		qnorm += qvec[tk] * qvec[tk]
	}
	qnorm = math.Sqrt(qnorm)
	type scored struct {
		idx   int
		score float64
	}
	var ranks []scored
	for i, d := range docs {
		var dot, dnorm float64
		for tk, w := range d.TF {
			dw := (1 + math.Log(w)) * idf(tk)
			dnorm += dw * dw
			if qv, ok := qvec[tk]; ok {
				dot += dw * qv
			}
		}
		dnorm = math.Sqrt(dnorm)
		if dnorm == 0 || qnorm == 0 {
			continue
		}
		score := dot / (dnorm * qnorm)
		if score > 0 {
			ranks = append(ranks, scored{idx: i, score: score})
		}
	}
	if len(ranks) == 0 {
		return "没有找到与查询词匹配的文本片段。（本地 TF-IDF 检索，非向量 embedding）"
	}
	sort.Slice(ranks, func(i, j int) bool { return ranks[i].score > ranks[j].score })
	var b strings.Builder
	if sourceID != "" {
		b.WriteString("引用源: " + sourceName + "\n")
	}
	limit := 5
	if len(ranks) < limit {
		limit = len(ranks)
	}
	for i := 0; i < limit; i++ {
		d := docs[ranks[i].idx]
		preview := d.Text
		if len([]rune(preview)) > 200 {
			preview = string([]rune(preview)[:200]) + "…"
		}
		preview = strings.ReplaceAll(preview, "\n", " ")
		b.WriteString(fmt.Sprintf("%d. 文件:%s (行%d-%d)\n   相似度: %.2f\n   内容预览: %s\n\n", i+1, d.Path, d.Start, d.End, ranks[i].score, preview))
	}
	b.WriteString("（本地 TF-IDF 语义搜索，非向量 embedding）")
	return b.String()
}
