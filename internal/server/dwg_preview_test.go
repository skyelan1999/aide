package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

const dwgTestDXF = "0\nSECTION\n2\nENTITIES\n0\nLINE\n8\n0\n10\n0\n20\n0\n11\n10\n21\n20\n0\nENDSEC\n0\nEOF\n"

func dwgTestInput() []byte { return append([]byte("AC1015"), make([]byte, 100)...) }
func dwgFakeConverter(t *testing.T, body string) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "dwg2dxf")
	if err := os.WriteFile(p, []byte("#!/usr/bin/python3\nimport sys, pathlib, time, os\nout=pathlib.Path(sys.argv[sys.argv.index('-o')+1])\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AIDE_DWG_CONVERTER", p)
}
func dwgWrite(t *testing.T, a *App, name string, data []byte) {
	t.Helper()
	if err := a.workspace.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func assertDarwinPreviewUnavailable(t *testing.T, response *httptest.ResponseRecorder) {
	t.Helper()
	if response.Code != 503 || !strings.Contains(response.Body.String(), "标准 Aide Docker 后端") ||
		response.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(response.Code, response.Body.String())
	}
}

func TestDWGPreviewDarwinDoesNotStartUnboundedConverters(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("standalone macOS fallback")
	}
	a := testApp(t)
	dir := t.TempDir()
	marker := filepath.Join(dir, "started")
	for _, name := range []string{"python3", "dwg2dxf", "pdftoppm", "pdffonts"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nprintf started > "+fmtPythonString(marker)+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("AIDE_DWG_CONVERTER", filepath.Join(dir, "dwg2dxf"))
	dwgWrite(t, a, "drawing.dwg", dwgTestInput())
	dwgWrite(t, a, "page.pdf", []byte("%PDF-1.4\noriginal"))
	for _, url := range []string{
		"/api/file/dwg-preview?path=drawing.dwg",
		"/api/file/dwg-preview?path=drawing.dwg&format=svg",
		"/api/file/pdf-preview?path=page.pdf&page=1&size=1024",
		"/api/file/pdf-preview?path=page.pdf&format=fonts",
	} {
		assertDarwinPreviewUnavailable(t, request(a, "GET", url, nil))
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("native fallback ran a converter or bootstrap: %v", err)
	}
}

func TestDWGPreviewLinuxAddressSpaceRemainsBounded(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux converter address-space limit")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 required for converter")
	}
	probe := "import resource\nassert resource.getrlimit(resource.RLIMIT_AS) == (512 << 20, 512 << 20)\ntry:\n bytearray(512 << 20)\nexcept MemoryError:\n pass\nelse:\n raise RuntimeError('address space limit was not enforced')"
	out, err := exec.Command(python, "-c", dwgLimitBootstrap, fmt.Sprint(dwgOutputLimit), python, "-c", probe).CombinedOutput()
	if err != nil {
		t.Fatalf("resource bootstrap test: %v, %s", err, out)
	}
}

func TestDWGPreviewReadonlyAndLimits(t *testing.T) {
	a := testApp(t)
	dwgFakeConverter(t, "out.write_text("+fmtPythonString(dwgTestDXF)+")\n")
	dwgWrite(t, a, "drawing.dwg", dwgTestInput())
	w := request(a, "GET", "/api/file/dwg-preview?path=drawing.dwg", nil)
	if runtime.GOOS == "darwin" {
		assertDarwinPreviewUnavailable(t, w)
	} else if w.Code != 200 || w.Body.String() != dwgTestDXF || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(w.Code, w.Body.String())
	}
	b, _ := a.workspace.ReadFile("drawing.dwg")
	if !bytes.Equal(b, dwgTestInput()) {
		t.Fatal("preview changed original")
	}
	for _, p := range []string{"../drawing.dwg", "drawing.dxf", "/drawing.dwg"} {
		if w := request(a, "GET", "/api/file/dwg-preview?path="+p, nil); w.Code != 400 {
			t.Fatal(p, w.Code)
		}
	}
	dwgWrite(t, a, "broken.dwg", []byte("not a drawing"))
	if w := request(a, "GET", "/api/file/dwg-preview?path=broken.dwg", nil); w.Code != 422 {
		t.Fatal(w.Code)
	}
	f, err := a.workspace.OpenFile("large.dwg", os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	f.Truncate(dwgInputLimit + 1)
	f.Close()
	if w := request(a, "GET", "/api/file/dwg-preview?path=large.dwg", nil); w.Code != 413 {
		t.Fatal(w.Code)
	}
}

func fmtPythonString(s string) string {
	return "\"" + strings.ReplaceAll(strings.ReplaceAll(s, "\\", "\\\\"), "\n", "\\n") + "\""
}

func TestDWGPreviewRejectsSpecialAndStaleSources(t *testing.T) {
	a := testApp(t)
	dwgFakeConverter(t, "time.sleep(0.2)\nout.write_text("+fmtPythonString(dwgTestDXF)+")\n")
	dwgWrite(t, a, "drawing.dwg", dwgTestInput())
	if err := os.Symlink("drawing.dwg", filepath.Join(a.workPath, "link.dwg")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(a.workPath, "fifo.dwg"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"link.dwg", "fifo.dwg"} {
		if w := request(a, "GET", "/api/file/dwg-preview?path="+p, nil); w.Code != 400 {
			t.Fatal(p, w.Code)
		}
	}
	if runtime.GOOS == "darwin" {
		return // Native admission was checked above; converter races run on Linux.
	}
	// Change identity while the subprocess is running, then reject its result.
	marker := filepath.Join(t.TempDir(), "started")
	dwgFakeConverter(t, "pathlib.Path("+fmtPythonString(marker)+").write_text('started')\ntime.sleep(0.2)\nout.write_text("+fmtPythonString(dwgTestDXF)+")\n")
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- request(a, "GET", "/api/file/dwg-preview?path=drawing.dwg", nil) }()
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("converter did not start")
		}
		time.Sleep(time.Millisecond)
	}
	a.mu.Lock()
	a.wsRevision++
	a.mu.Unlock()
	if w := <-result; w.Code != 409 {
		t.Fatal("stale preview accepted", w.Code, w.Body.String())
	}

}

func TestDWGPreviewConverterFailureCancelAndOutputBounds(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("bounded converter execution requires the Linux Aide backend")
	}
	for _, tc := range []struct{ name, body string }{
		{"failed", "sys.exit(1)\n"},
		{"incomplete", "out.write_text('0\\nSECTION\\n')\n"},
		{"oversized", "out.write_bytes(b'x'*(16*1024*1024+1))\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dwgFakeConverter(t, tc.body)
			if _, err := convertDWG(context.Background(), dwgTestInput()); err == nil {
				t.Fatal("invalid result accepted")
			}
		})
	}
	t.Setenv("AIDE_DWG_CONVERTER", filepath.Join(t.TempDir(), "absent"))
	if _, err := convertDWG(context.Background(), dwgTestInput()); err == nil {
		t.Fatal("missing component accepted")
	}
	dwgFakeConverter(t, "time.sleep(30)\n")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := convertDWG(ctx, dwgTestInput()); err == nil || time.Since(start) > 3*time.Second {
		t.Fatal("cancel did not stop converter", err)
	}
}

// Reproduce expansion beyond the old 4 MiB cap and LibreDWG's zero-exit
// truncation behavior without committing customer drawings.
func TestDWGPreviewExpandedOutputAndFileCap(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("bounded converter execution requires the Linux Aide backend")
	}
	for _, tc := range []struct {
		name               string
		size, exit, status int
	}{
		{"expanded", 6 << 20, 0, 0},
		{"cap-success", dwgOutputLimit, 0, 413},
		{"cap-failed", dwgOutputLimit, 1, 413},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dwgFakeConverter(t, "out.write_bytes(b' '*"+fmt.Sprint(tc.size-len(dwgTestDXF))+"+"+fmtPythonString(dwgTestDXF)+".encode())\nsys.exit("+fmt.Sprint(tc.exit)+")\n")
			result, err := convertDWG(context.Background(), dwgTestInput())
			if tc.status == 0 {
				if err != nil || len(result) != tc.size {
					t.Fatal(len(result), err)
				}
			} else {
				var previewErr *dwgPreviewError
				if !errors.As(err, &previewErr) || previewErr.status != tc.status {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestDWGPreviewBusyAndAuthentication(t *testing.T) {
	a := testApp(t)
	dwgPreviewSlots <- struct{}{}
	dwgPreviewSlots <- struct{}{}
	w := request(a, "GET", "/api/file/dwg-preview?path=drawing.dwg", nil)
	<-dwgPreviewSlots
	<-dwgPreviewSlots
	if w.Code != 429 {
		t.Fatal(w.Code)
	}
	r := httptest.NewRequest("GET", "/api/file/dwg-preview?path=drawing.dwg", nil)
	w = httptest.NewRecorder()
	a.Handler().ServeHTTP(w, r)
	if w.Code != 401 {
		t.Fatal("unauthenticated converter access", w.Code)
	}
}

// Run in the standard image where the real pinned CLI is installed. A fixture
// path is explicit so portable unit tests do not pretend to validate DWG parsing.
func TestDWGPreviewRealConverter(t *testing.T) {
	fixture := os.Getenv("AIDE_DWG_TEST_FILE")
	if fixture == "" {
		t.Skip("set AIDE_DWG_TEST_FILE for real LibreDWG integration")
	}
	b, err := os.ReadFile(fixture)
	if err != nil {
		t.Fatal(err)
	}
	result, err := convertDWG(context.Background(), b)
	if err != nil {
		t.Fatal(err)
	}
	entities := strings.Split(strings.ReplaceAll(string(result), "\r", ""), "\nENTITIES\n")
	if len(entities) != 2 {
		t.Fatal("missing ENTITIES section")
	}
	geometry := strings.Split(entities[1], "ENDSEC")[0]
	if !strings.Contains(geometry, "\nARC\n") && !strings.Contains(geometry, "\nLINE\n") && !strings.Contains(geometry, "\nCIRCLE\n") {
		t.Fatal("real drawing lost geometry")
	}
}

func TestDWGPreviewReadonlyReferenceAndRevocation(t *testing.T) {
	a := testApp(t)
	dwgFakeConverter(t, "out.write_text("+fmtPythonString(dwgTestDXF)+")\n")
	dir := a.reference.Name()
	os.WriteFile(filepath.Join(dir, "reference.dwg"), dwgTestInput(), 0400)
	a.mu.Lock()
	a.sourceRegistry.Sources = append(a.sourceRegistry.Sources, Source{ID: "drawing-ref", Name: "readonly drawing", Type: "local", Enabled: true, Config: SourceConfig{Path: "/context"}})
	a.mu.Unlock()
	w := request(a, "GET", "/api/file/dwg-preview?source=drawing-ref&path=reference.dwg", nil)
	if runtime.GOOS == "darwin" {
		assertDarwinPreviewUnavailable(t, w)
	} else if w.Code != 200 {
		t.Fatal("read-only source not previewable", w.Code, w.Body.String())
	}
	a.mu.Lock()
	for i := range a.sourceRegistry.Sources {
		if a.sourceRegistry.Sources[i].ID == "drawing-ref" {
			a.sourceRegistry.Sources[i].Enabled = false
		}
	}
	a.mu.Unlock()
	if w = request(a, "GET", "/api/file/dwg-preview?source=drawing-ref&path=reference.dwg", nil); w.Code == 200 || w.Code == 503 {
		t.Fatal("disabled reference accepted")
	}
	b, _ := os.ReadFile(filepath.Join(dir, "reference.dwg"))
	if !bytes.Equal(b, dwgTestInput()) {
		t.Fatal("reference modified")
	}
}

func TestDWGPreviewRealSVG(t *testing.T) {
	if os.Getenv("AIDE_DWG_TEST_SVG") != "1" {
		t.Skip("set AIDE_DWG_TEST_SVG=1 in real CAD runtime")
	}
	input, err := os.ReadFile(os.Getenv("AIDE_DWG_TEST_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	dxf, err := convertDWG(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	result, err := renderDWGSVG(context.Background(), dxf)
	if err != nil {
		t.Fatal(err)
	}
	var preview struct {
		SVG               string
		Entities, Skipped int
		Width, Height     float64
	}
	if json.Unmarshal(result, &preview) != nil || preview.Entities <= 0 || !strings.Contains(preview.SVG, "<path") || preview.Width <= 0 || preview.Height <= 0 {
		t.Fatal("missing actual CAD geometry")
	}
	a := testApp(t)
	dwgWrite(t, a, "real.dwg", input)
	w := request(a, "GET", "/api/file/dwg-preview?path=real.dwg&format=svg", nil)
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/json" {
		t.Fatal(w.Code, w.Body.String())
	}
	original, _ := a.workspace.ReadFile("real.dwg")
	if !bytes.Equal(original, input) {
		t.Fatal("original changed")
	}
}

func TestDWGPreviewSVGRejectsInvalidDXF(t *testing.T) {
	if _, err := renderDWGSVG(context.Background(), []byte("invalid DXF")); err == nil {
		t.Fatal("invalid DXF accepted")
	}
}

func TestDWGPreviewSVGCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := renderDWGSVG(ctx, []byte(dwgTestDXF))
	var e *dwgPreviewError
	if !errors.As(err, &e) || e.status != 504 {
		t.Fatal(err)
	}
}
