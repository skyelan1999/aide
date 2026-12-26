package server

import (
	"reflect"
	"strings"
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
		{"/usr/bin/setpriv --reuid=1000 --regid=1000 --clear-groups -- /usr/bin/env -i HOME=/app PATH=/usr/bin:/bin /home/test/.opam/switch/bin/compiler source.v", []string{"/usr/bin/setpriv", "/usr/bin/env", "/home/test/.opam/switch/bin/compiler"}},
		{"/usr/bin/env -i HOME=/app /usr/bin/id", []string{"/usr/bin/env", "/usr/bin/id"}},
		{"/usr/bin/env -S '/usr/bin/id -u'", []string{"/usr/bin/env"}},
		{"/usr/bin/env PATH=/tmp compiler", []string{"/usr/bin/env"}},
		{"/usr/bin/setpriv -- /usr/bin/env -i PATH=/tmp compiler", []string{"/usr/bin/setpriv", "/usr/bin/env"}},
		{"/usr/bin/env -i BAD-KEY=value /usr/bin/id", []string{"/usr/bin/env"}},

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

func TestBenchManagedPythonExecutableReview(t *testing.T) {
	const exe = "/opt/uv/python/cpython-3.12.8-linux-aarch64-gnu/bin/python3.12"
	const script = " -I -S -B /app/check.py"
	for _, candidate := range []string{exe, "/opt/uv/python/cpython-3.12-linux-x86_64-musl/bin/python3.12"} {
		cmd := candidate + script + " --verbose"
		if got := terminalBenchExecutableNames(cmd); !reflect.DeepEqual(got, []string{candidate}) {
			t.Errorf("managed CPython metadata missing: expected the exact interpreter, got %q", got)
		}
		if terminalBenchPythonMetadataRequest(cmd) != nil {
			t.Error("executable metadata must not expand system package inspection")
		}
	}
	for _, cmd := range []string{
		exe + " -c pass", exe + " /app/check.py", exe + script + " && true",
		exe + " -I -S -B /app/../app/x.py", exe + script + " $(pwd)",
		"env " + exe + script, "echo " + exe, "setpriv -- " + exe + script,
		exe + "1" + script, "/app" + exe + script, exe + "/../../other" + script,
	} {
		for _, name := range terminalBenchExecutableNames(cmd) {
			if strings.HasPrefix(name, "/opt/") {
				t.Errorf("unexpected managed metadata for %q", cmd)
			}
		}
	}
}
