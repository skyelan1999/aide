package workspacefs

import (
	"errors"
	"testing"
)

func TestParseKind(t *testing.T) {
	ok := []struct {
		in   string
		want Kind
	}{
		{"", KindWorkspace},
		{"workspace", KindWorkspace},
		{"context", KindContext},
		{"local", KindLocal},
	}
	for _, tc := range ok {
		got, err := ParseKind(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ParseKind(%q) = %q,%v want %q", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{"mount:/x", "remote", "Workspace"} {
		if _, err := ParseKind(bad); !errors.Is(err, ErrUnknownRoot) {
			t.Fatalf("ParseKind(%q) err = %v, want ErrUnknownRoot", bad, err)
		}
	}
}

func TestIsRemote(t *testing.T) {
	if !IsRemote("ssh") {
		t.Fatal("ssh mode must be remote")
	}
	if IsRemote("local") || IsRemote("") {
		t.Fatal("local/empty mode must not be remote")
	}
}
