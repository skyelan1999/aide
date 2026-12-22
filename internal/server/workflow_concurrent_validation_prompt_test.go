package server

import (
	"strings"
	"testing"
)

func TestWorkPersonaGuidesControlledConcurrencyValidation(t *testing.T) {
	app := &App{settings: Settings{ActivePersona: personaAide}}
	prompt := app.baseSystemPrompt()
	for _, guidance := range []string{
		"observable invariants",
		"force a risky interleaving",
		"random stress or sleeps alone",
		"Run the test against the applied changes",
	} {
		if !strings.Contains(prompt, guidance) {
			t.Errorf("work persona prompt missing %q", guidance)
		}
	}
	app.settings.ActivePersona = personaXiaomi
	if strings.Contains(app.baseSystemPrompt(), "force a risky interleaving") {
		t.Error("life persona unexpectedly contains coding guidance")
	}
}
