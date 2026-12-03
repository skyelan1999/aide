package server

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestCompressedMusicXMLDelivery(t *testing.T) {
	a, task := artifactPrepareFixture(t)
	task.Prompt = "Export score.mxl"
	prepareArtifactPaths(t, a, task, "score.mxl")
	for _, tc := range []struct {
		root, score      string
		duplicate, valid bool
	}{
		{"score.xml", "<score-partwise/>", false, true},
		{"scores/score.xml", "<score-timewise/>", false, true},
		{"opus.xml", "<opus/>", false, true},
		{"missing.xml", "", false, false},
		{"../outside.xml", "<score-partwise/>", false, false},
		{"score.xml", "<score-partwise>", false, false},
		{"score.xml", "<other/>", false, false},
		{"score.xml", "<score-partwise/>", true, false},
	} {
		var b bytes.Buffer
		w := zip.NewWriter(&b)
		add := func(name, body string) {
			f, err := w.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = f.Write([]byte(body)); err != nil {
				t.Fatal(err)
			}
		}
		add("META-INF/container.xml", `<container><rootfiles><rootfile full-path="`+tc.root+`"/></rootfiles></container>`)
		if tc.score != "" {
			add(tc.root, tc.score)
		}
		if tc.duplicate {
			add(tc.root, tc.score)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(a.workPath, "score.mxl"), b.Bytes(), 0644); err != nil {
			t.Fatal(err)
		}
		d := a.deliveryWorkspaceLocked().inspect(task, "[score](score.mxl)")
		if d == nil || (d.State == "delivered") != tc.valid {
			t.Fatalf("root %q score %q duplicate %v: %+v", tc.root, tc.score, tc.duplicate, d)
		}
	}
}
