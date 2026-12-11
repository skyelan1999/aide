package workspacefs

import (
	"errors"
	"path/filepath"
	"testing"
)

func TestCleanRel(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want error
	}{
		{"empty", "", ErrRelativePathRequired},
		{"backslash", `docs\a.md`, ErrRelativePathRequired},
		{"absolute", "/etc/passwd", ErrRelativePathRequired},
		{"dotdot_leading", "../secret", ErrPathUnreachable},
		{"dotdot_nested", "a/../../b", ErrPathUnreachable},
		{"git", ".git/config", ErrPathUnreachable},
		{"data", ".data/x", ErrPathUnreachable},
		{"aide-data", ".aide-data/x", ErrPathUnreachable},
		{"env", ".env", ErrPathUnreachable},
		{"docker-images", "docker-images/rootfs.tar", ErrPathUnreachable},
		{"plain", "docs/design.md", nil},
		{"dot_prefixed_name_is_allowed", "a/..foo", nil},
		{"single_dot_component", "./a.md", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CleanRel(tc.in)
			if tc.want == nil {
				if err != nil {
					t.Fatalf("CleanRel(%q) = %v, want nil", tc.in, err)
				}
				return
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("CleanRel(%q) = %v, want %v", tc.in, err, tc.want)
			}
		})
	}
}

func TestJoinWithin(t *testing.T) {
	base := filepath.Join(string(filepath.Separator), "srv", "workspace")
	cases := []struct {
		name   string
		p      string
		wantOK bool
		want   string
	}{
		{"root_itself", "/workspace", true, base},
		{"nested", "/workspace/docs/a.md", true, filepath.Join(base, "docs", "a.md")},
		{"trailing_slash_prefix_typo", "/workspaceXYZ", false, ""},
		{"escape", "/workspace/../etc/passwd", false, ""},
		{"relative", "docs/a.md", false, ""},
		{"prefix_only_similar", "/work", false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := JoinWithin(base, "/workspace", tc.p)
			if ok != tc.wantOK {
				t.Fatalf("JoinWithin(%q) ok = %v, want %v (got %q)", tc.p, ok, tc.wantOK, got)
			}
			if ok && got != tc.want {
				t.Fatalf("JoinWithin(%q) = %q, want %q", tc.p, got, tc.want)
			}
		})
	}
}

func TestJoinWithinContextRoot(t *testing.T) {
	base := filepath.Join(string(filepath.Separator), "srv", "context")
	if got, ok := JoinWithin(base, "/context", "/context/a/b.md"); !ok || got != filepath.Join(base, "a", "b.md") {
		t.Fatalf("JoinWithin(context) = %q,%v", got, ok)
	}
}
