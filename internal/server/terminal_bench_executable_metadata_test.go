package server

import (
	"reflect"
	"testing"
)

func TestBenchExecutableNamesAreLiteralAndScoped(t *testing.T) {
	for _, tc := range []struct {
		command string
		names   []string
	}{
		{"npm test", []string{"npm"}},
		{"/usr/local/bin/tool --check && python3 task.py", []string{"/usr/local/bin/tool", "python3"}},
		{"type -P python3; pwd", nil},
		{"/tmp/tool --check", nil},
		{"python3 $(touch /app/file)", nil},
		{"../tool --check", nil},
		{"/home/test/.opam/switch/bin/compiler source.v", []string{"/home/test/.opam/switch/bin/compiler"}},
		{"/usr/bin/setpriv --reuid=1000 -- /home/test/.opam/switch/bin/compiler source.v", []string{"/usr/bin/setpriv", "/home/test/.opam/switch/bin/compiler"}},
		{"/usr/sbin/runuser -u test -- /home/test/.cargo/bin/tool", []string{"/usr/sbin/runuser", "/home/test/.cargo/bin/tool"}},
		{"/home/test/.ssh/bin/tool --check", nil},
		{"/home/test/.opam/../.ssh/bin/tool --check", nil},
		{"npm test; npm test", []string{"npm"}},
		{"python3 -c 'print(1)\nprint(2)'", []string{"python3"}},
	} {
		if got := terminalBenchExecutableNames(tc.command); !reflect.DeepEqual(got, tc.names) {
			t.Errorf("%q: got %v want %v", tc.command, got, tc.names)
		}
	}
}
