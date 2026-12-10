package searchrank

import (
	"strings"
	"testing"
)

func TestTokenizeSplitsLatinAndHan(t *testing.T) {
	tokens := Tokenize("Hello, 世界 world 的 test")
	got := map[string]bool{}
	for _, token := range tokens {
		got[token] = true
	}
	for _, want := range []string{"hello", "world", "test", "世", "界", "世界"} {
		if !got[want] {
			t.Fatalf("missing token %q in %v", want, tokens)
		}
	}
	if got["的"] {
		t.Fatalf("stopword leaked into tokens: %v", tokens)
	}
	if got["a"] || got["is"] {
		t.Fatalf("short english stopword leaked: %v", tokens)
	}
}

func TestRankOrdersBySimilarityAndKeepsReportShape(t *testing.T) {
	docs := []Doc{
		{Path: "a.md", Start: 1, End: 2, Text: "workspace recovery restores checkpoints", TF: map[string]float64{"workspace": 1, "recovery": 1, "restores": 1, "checkpoints": 1}},
		{Path: "b.md", Start: 3, End: 4, Text: "approval policy controls authentication", TF: map[string]float64{"approval": 1, "policy": 1, "controls": 1, "authentication": 1}},
	}
	out := Rank("workspace recovery", "", "", docs)
	if !strings.Contains(out, "1. 文件:a.md (行1-2)") {
		t.Fatalf("best match not ranked first: %q", out)
	}
	if strings.Contains(out, "b.md") {
		t.Fatalf("zero-score document should not be reported: %q", out)
	}
	if !strings.Contains(out, "（本地 TF-IDF 语义搜索，非向量 embedding）") {
		t.Fatalf("report footer missing: %q", out)
	}
}

func TestRankEmptyAndUnmatchedMessages(t *testing.T) {
	if out := Rank("anything", "", "", nil); !strings.Contains(out, "工作区中未扫描到可索引的文本片段") {
		t.Fatalf("empty corpus message changed: %q", out)
	}
	if out := Rank("anything", "src-1", "资料库", nil); !strings.Contains(out, "引用源 资料库中未扫描到") {
		t.Fatalf("source empty message changed: %q", out)
	}
	docs := []Doc{{Path: "a.md", Start: 1, End: 1, Text: "alpha", TF: map[string]float64{"alpha": 1}}}
	if out := Rank("zzz", "", "", docs); !strings.Contains(out, "没有找到与查询词匹配的文本片段") {
		t.Fatalf("no-match message changed: %q", out)
	}
	if out := Rank("的", "", "", docs); !strings.Contains(out, "查询未提取到有效词元") {
		t.Fatalf("empty-token message changed: %q", out)
	}
}

func TestRankMatchesChineseSubstringViaBigrams(t *testing.T) {
	text := "审批策略需要复核"
	tf := map[string]float64{}
	for _, token := range Tokenize(text) {
		tf[token]++
	}
	docs := []Doc{{Path: "policy.md", Start: 1, End: 1, Text: text, TF: tf}}
	out := Rank("审批", "", "", docs)
	if !strings.Contains(out, "policy.md") {
		t.Fatalf("chinese substring query should hit via bigrams: %q", out)
	}
}
