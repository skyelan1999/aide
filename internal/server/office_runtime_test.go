package server

import (
	"os/exec"
	"strings"
	"testing"
)

// requireOfficeRuntime keeps office integration tests honest on minimal test
// images: when python3 or the document modules are absent the test reports
// "not exercised" instead of a misleading failure. The release/dev images
// install the pinned versions, so these tests do run there.
func requireOfficeRuntime(t *testing.T) {
	t.Helper()
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available for office scripts")
	}
	if _, err := officeScriptPath("office_artifact.py"); err != nil {
		t.Skipf("office scripts not available: %v", err)
	}
	if out, err := exec.Command(py, "-c", "import docx, openpyxl, lxml, pptx").CombinedOutput(); err != nil {
		t.Skipf("office python modules missing: %v %s", err, strings.TrimSpace(string(out)))
	}
}
