package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type progressTestTransport func(*http.Request) (*http.Response, error)

func (f progressTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPluginProgressNegotiationAndFailure(t *testing.T) {
	for _, stream := range []bool{false, true} {
		t.Run(map[bool]string{false: "json", true: "stream"}[stream], func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler := withPluginProgress(func(w http.ResponseWriter, r *http.Request) {
				reportPluginProgress(r.Context(), "checking", 0, 0)
				if stream && !rec.Flushed {
					t.Fatal("progress was not flushed before operation finished")
				}
				fail(w, http.StatusConflict, errors.New("fixture failure"))
			})
			req := httptest.NewRequest("POST", "/api/plugins/example/upgrade", nil)
			if stream {
				req.Header.Set("Accept", "application/x-ndjson")
			}
			handler(rec, req)
			if !stream {
				if rec.Code != 409 || !strings.Contains(rec.Body.String(), "fixture failure") {
					t.Fatalf("legacy response: %d %s", rec.Code, rec.Body.String())
				}
				return
			}
			dec := json.NewDecoder(rec.Body)
			var events []struct {
				Type, Stage string
				Status      int
				Data        map[string]string
			}
			for {
				var event struct {
					Type, Stage string
					Status      int
					Data        map[string]string
				}
				if err := dec.Decode(&event); err == io.EOF {
					break
				} else if err != nil {
					t.Fatal(err)
				}
				events = append(events, event)
			}
			if len(events) != 3 || events[0].Stage != "resolving" || events[1].Stage != "checking" ||
				events[2].Type != "result" || events[2].Status != 409 || events[2].Data["error"] != "fixture failure" {
				t.Fatalf("unexpected events: %+v", events)
			}
		})
	}
}

func TestPluginProgressMultipartFullDuplex(t *testing.T) {
	// A standalone test handler, not an Aide instance. The first progress
	// message must not consume the unread request body on HTTP/1.
	server := httptest.NewServer(withPluginProgress(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != "first-second" {
			fail(w, 400, errors.New("request body lost"))
			return
		}
		jsonOut(w, 201, map[string]string{"id": "fixture"})
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	req, err := http.NewRequestWithContext(ctx, "POST", server.URL, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Accept", "application/x-ndjson")
	go func() { _, _ = writer.Write([]byte("first-")) /* wait for progress before finishing */ }()
	resp, err := server.Client().Do(req)
	if err != nil {
		writer.Close()
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := bufio.NewReader(resp.Body)
	first, err := lines.ReadString('\n')
	if err != nil || !strings.Contains(first, "resolving") {
		writer.Close()
		t.Fatalf("%q %v", first, err)
	}
	if _, err = writer.Write([]byte("second")); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	last, err := io.ReadAll(lines)
	if err != nil || !strings.Contains(string(last), `"status":201`) {
		t.Fatalf("%s %v", last, err)
	}
}

func TestPluginDownloadReportsActualBytes(t *testing.T) {
	rec := httptest.NewRecorder()
	client := &http.Client{Transport: progressTestTransport(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, ContentLength: 6, Body: io.NopCloser(strings.NewReader("abcdef")), Header: make(http.Header)}, nil
	})}
	handler := withPluginProgress(func(w http.ResponseWriter, r *http.Request) {
		raw, err := pluginFetch(withPluginDownloadProgress(r.Context(), 0), client, "https://example.com/plugin.zip", 1024)
		if err != nil || string(raw) != "abcdef" {
			t.Fatalf("download: %q %v", raw, err)
		}
		jsonOut(w, 201, map[string]string{"id": "example"})
	})
	req := httptest.NewRequest("POST", "/api/plugins/bundle", nil)
	req.Header.Set("Accept", "application/x-ndjson")
	handler(rec, req)
	dec := json.NewDecoder(rec.Body)
	var sawStart, sawEnd, sawResult bool
	for {
		var event pluginProgressEvent
		if err := dec.Decode(&event); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if event.Stage == "downloading" && event.Total == 6 {
			if event.Bytes == 0 {
				sawStart = true
			}
			if event.Bytes == 6 {
				sawEnd = true
			}
		}
		if event.Type == "result" && event.Status == 201 {
			sawResult = true
		}
	}
	if !sawStart || !sawEnd || !sawResult {
		t.Fatalf("missing progress: %t %t %t", sawStart, sawEnd, sawResult)
	}
}

func TestPluginProgressRejectsInvalidResult(t *testing.T) {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/", nil).WithContext(context.Background())
	req.Header.Set("Accept", "application/x-ndjson")
	withPluginProgress(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("invalid")) })(rec, req)
	var event pluginProgressEvent
	dec := json.NewDecoder(rec.Body)
	if err := dec.Decode(&event); err != nil {
		t.Fatal(err)
	}
	if err := dec.Decode(&event); err != nil || event.Type != "result" || event.Status != 500 {
		t.Fatalf("%+v %v", event, err)
	}
}
