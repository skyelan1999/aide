package server

import (
	"strings"
	"testing"
)

func TestContainsFoldMatchesToLowerSemantics(t *testing.T) {
	cases := []struct {
		haystack string
		needle   string
		want     bool
	}{
		{"ApprovalPolicy", "approvalpolicy", true},
		{"approvalpolicy", "approvalpolicy", true},
		{"const Approval = 1", "approval", true},
		{"const approval = 1", "approval", true},
		{"审批策略", "审批", true},
		{"ÄPFEL und Öl", "äpfel", true},
		{"prefix Ä suffix", "suffix", true},
		{"no match here", "needle", false},
		{"", "needle", false},
		{"anything", "", true},
		{"tail MATCH", "match", true},
		{"MATCH at head", "match", true},
	}
	for _, tc := range cases {
		if got := containsFold(tc.haystack, strings.ToLower(tc.needle)); got != tc.want {
			t.Fatalf("containsFold(%q, %q)=%v, want %v", tc.haystack, tc.needle, got, tc.want)
		}
	}
}

func TestContainsFoldAgreesWithToLowerOnSamples(t *testing.T) {
	needles := []string{"approval", "策略", "äpfel", "x", ""}
	haystacks := []string{
		"",
		"plain ascii line without the word",
		"Approval Policy 策略",
		"ÄPFEL",
		"mixed Äpfel and Approval",
		"tail approval",
		strings.Repeat("a", 64) + "Approval",
	}
	for _, haystack := range haystacks {
		for _, needle := range needles {
			want := strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
			if got := containsFold(haystack, strings.ToLower(needle)); got != want {
				t.Fatalf("containsFold(%q, %q)=%v, want %v", haystack, needle, got, want)
			}
		}
	}
}

var benchmarkFoldLine = `	if approvalPolicySnapshot == nil || !approvalPolicySnapshot.Allows(ctx, kind, payload) { return errors.New("approval policy rejected the request") }`

func BenchmarkSearchLineMatchFold(b *testing.B) {
	needle := "definitely-not-present"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if containsFold(benchmarkFoldLine, needle) {
			b.Fatal("unexpected match")
		}
	}
}

func BenchmarkSearchLineMatchToLower(b *testing.B) {
	needle := "definitely-not-present"
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if strings.Contains(strings.ToLower(benchmarkFoldLine), needle) {
			b.Fatal("unexpected match")
		}
	}
}
