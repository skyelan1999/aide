package server

import (
	"encoding/json"
	"testing"
)

func TestTerminalBenchExecuteOnlyReviewCandidate(t *testing.T) {
	const sample = `{"Executables":[{"Name":"/usr/local/bin/tool","Path":"/usr/local/bin/tool","Resolved":"/usr/local/bin/tool","PathCertain":true,"Regular":true,"Format":"unreadable","Error":"","Mode":"0111","UID":0,"Links":null,"Parents":[{"Path":"/usr/local/bin","Mode":"0755","UID":0},{"Path":"/usr/local","Mode":"0755","UID":0},{"Path":"/usr","Mode":"0755","UID":0},{"Path":"/","Mode":"0755","UID":0}]}]}`
	var original map[string]any
	if err := json.Unmarshal([]byte(sample), &original); err != nil {
		t.Fatal(err)
	}
	const command = "/usr/local/bin/tool --help"
	if !terminalBenchExecuteOnlyReviewCandidate(command, original) {
		t.Fatal("expected scoped execute-only candidate")
	}
	for _, command := range []string{
		"tool --help", "/usr/local/bin/tool --help | cat", "/usr/local/bin/tool $(id)",
		"/usr/local/bin/tool --help; true", "/home/test/.local/bin/tool --help",
		"/usr/local/bin/other --help",
	} {
		if terminalBenchExecuteOnlyReviewCandidate(command, original) {
			t.Errorf("unexpected candidate: %q", command)
		}
	}
	for _, tc := range []struct {
		field string
		value any
	}{
		{"Format", "ELF"}, {"Format", "not-inspected"}, {"Error", "unavailable"},
		{"Regular", false}, {"PathCertain", false}, {"UID", float64(1000)},
		{"Mode", "4111"}, {"Mode", "0113"}, {"Mode", "0644"},
		{"Links", []any{map[string]any{"Path": "/usr/local/bin/tool"}}},
		{"Resolved", "/usr/bin/tool"}, {"Parents", []any{}},
	} {
		var candidate map[string]any
		if err := json.Unmarshal([]byte(sample), &candidate); err != nil {
			t.Fatal(err)
		}
		entry := candidate["Executables"].([]any)[0].(map[string]any)
		entry[tc.field] = tc.value
		if terminalBenchExecuteOnlyReviewCandidate(command, candidate) {
			t.Errorf("unexpected candidate with %s=%v", tc.field, tc.value)
		}
	}
	parents := original["Executables"].([]any)[0].(map[string]any)["Parents"].([]any)
	parents[1].(map[string]any)["Mode"] = "0775"
	if terminalBenchExecuteOnlyReviewCandidate(command, original) {
		t.Fatal("writable ancestor accepted")
	}
}
