package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func site(t *testing.T, limit int64) (*httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"index.html": "<p>page</p>", "app.wasm": "\x00asm", "manifest.webmanifest": "{}"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reports := filepath.Join(t.TempDir(), "reports.jsonl")
	server := httptest.NewServer(handler(dir, reports, limit))
	t.Cleanup(server.Close)
	return server, reports
}

func TestPageFilesAreServedFreshWithTheirTypes(t *testing.T) {
	server, _ := site(t, 1<<20)
	for path, kind := range map[string]string{"/": "text/html", "/app.wasm": "application/wasm", "/manifest.webmanifest": "application/manifest+json"} {
		resp, err := http.Get(server.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), kind) {
			t.Errorf("%s: %d %q", path, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
		// A phone must not keep a stale build between runs.
		if got := resp.Header.Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: Cache-Control %q", path, got)
		}
	}
}

func post(t *testing.T, url, body string) int {
	t.Helper()
	resp, err := http.Post(url+"/report", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestReportsAreAppendedOnePerLine(t *testing.T) {
	server, reports := site(t, 1<<20)
	if got := post(t, server.URL, "{\"lines\": [\"a\",\n \"b\"]}"); got != http.StatusNoContent {
		t.Fatalf("first report: %d", got)
	}
	if got := post(t, server.URL, `{"lines":[]}`); got != http.StatusNoContent {
		t.Fatalf("second report: %d", got)
	}
	saved, err := os.ReadFile(reports)
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\"lines\":[\"a\",\"b\"]}\n{\"lines\":[]}\n"; string(saved) != want {
		t.Fatalf("saved %q, want %q", saved, want)
	}
}

func TestBadReportsAreRefused(t *testing.T) {
	server, reports := site(t, 64)
	if got := post(t, server.URL, "not json"); got != http.StatusBadRequest {
		t.Errorf("invalid JSON: %d", got)
	}
	if got := post(t, server.URL, `{"lines":["`+strings.Repeat("x", 100)+`"]}`); got != http.StatusRequestEntityTooLarge {
		t.Errorf("oversized report: %d", got)
	}
	resp, err := http.Get(server.URL + "/report")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("GET /report: %d", resp.StatusCode)
	}
	if _, err := os.Stat(reports); !os.IsNotExist(err) {
		t.Errorf("refused reports were saved: %v", err)
	}
}

func TestTheReportFileStopsGrowingAtItsLimit(t *testing.T) {
	server, reports := site(t, 20)
	if got := post(t, server.URL, `{"n":1}`); got != http.StatusNoContent {
		t.Fatalf("first report: %d", got)
	}
	if got := post(t, server.URL, `{"n":22222222}`); got != http.StatusInsufficientStorage {
		t.Fatalf("report past the limit: %d", got)
	}
	if saved, _ := os.ReadFile(reports); string(saved) != "{\"n\":1}\n" {
		t.Fatalf("saved %q", saved)
	}
}

func TestReportsAreOffWithoutAFile(t *testing.T) {
	server := httptest.NewServer(handler(t.TempDir(), "", 1<<20))
	defer server.Close()
	if got := post(t, server.URL, `{}`); got != http.StatusNotFound {
		t.Fatalf("report with no file: %d", got)
	}
}
