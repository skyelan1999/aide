package approvaltier

import "testing"

func TestDiagnosticPatternIsLiteralWithPathGlob(t *testing.T) {
	command := "if grep -nE '(eval|exec)\\(' /workspace/*.py; then echo matches; else echo clean; fi; stat -c '%n' /workspace/input.py"
	if tier, reason := (Policy{}).Classify(command); tier == Protected {
		t.Fatalf("literal diagnostic pattern classified as protected: %s", reason)
	}
}

func TestDiagnosticGlobKeepsDynamicCommandsProtected(t *testing.T) {
	for _, command := range []string{
		"if grep -nE '(eval|exec)' /workspace/*.py; then eval 'echo unsafe'; fi",
		"if grep -nE '(eval|exec)' /workspace/*.py; then e'val' 'echo unsafe'; fi",
		"if grep -nE '(eval|exec)' /workspace/*.py; then command -- exec /bin/sh; fi",
		"grep 'eval' /workspace/*.py; sh -c 'eval unsafe'",
		"grep 'eval' /workspace/*.py; echo \"$(eval unsafe)\"",
		"grep 'eval' /workspace/*.py; echo unsafe > /tmp/output",
		"grep 'eval' /workspace/*.py; python3 -c 'eval(1)'",
		"grep 'eval' *.py",
	} {
		if tier, _ := (Policy{}).Classify(command); tier != Protected {
			t.Errorf("dynamic or unknown command %q classified as %v", command, tier)
		}
	}
}

func TestDiagnosticGlobDoesNotProveReadOnly(t *testing.T) {
	command := "if grep -nE '(eval|exec)' /workspace/*.py; then echo matches; else echo clean; fi"
	if tier, reason := (Policy{}).Classify(command); tier != Review {
		t.Fatalf("got %v (%s), want review for unknown shell syntax", tier, reason)
	}
	if (Policy{}).ProvenReadOnly(command) {
		t.Fatal("path glob diagnostic must not bypass the literal read-only proof")
	}
}

func TestConditionalShellBuiltinIsProtected(t *testing.T) {
	for _, command := range []string{
		"if eval 'echo unsafe'; then echo yes; fi",
		"if true; then e'val' 'echo unsafe'; fi",
		"while true; do exec /bin/sh; done",
	} {
		if tier, _ := (Policy{}).Classify(command); tier != Protected {
			t.Errorf("conditional builtin %q classified as %v", command, tier)
		}
	}
}
