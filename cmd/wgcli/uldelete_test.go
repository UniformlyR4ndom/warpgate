package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestUlDeleteCommand(t *testing.T) {
	var gotPath string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/ul/delete" {
			http.Error(w, "unexpected path", http.StatusNotFound)
			return
		}
		var body struct {
			Path string `json:"path"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		gotPath = body.Path
		if body.Path == "full" {
			http.Error(w, "directory not empty", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	if err := runUlDelete([]string{"-url", ts.URL, "reports/old.bin"}); err != nil {
		t.Fatalf("ul-delete: %v", err)
	}
	if gotPath != "reports/old.bin" {
		t.Errorf("server saw path %q, want reports/old.bin", gotPath)
	}

	err := runUlDelete([]string{"-url", ts.URL, "full"})
	if err == nil || !strings.Contains(err.Error(), "directory not empty") {
		t.Fatalf("expected a 409 error, got %v", err)
	}
}

func TestUlDeleteUsage(t *testing.T) {
	if err := runUlDelete([]string{"-url", "http://127.0.0.1:1"}); err == nil ||
		!strings.Contains(err.Error(), "usage") {
		t.Fatalf("expected a usage error with no path, got %v", err)
	}
}

func TestUlDeleteJSON(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer ts.Close()

	r, wpipe, _ := os.Pipe()
	old := os.Stdout
	os.Stdout = wpipe
	err := runUlDelete([]string{"-url", ts.URL, "-json", "f.bin"})
	wpipe.Close()
	os.Stdout = old
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(r)
	if !strings.Contains(string(out), `"path":"f.bin"`) {
		t.Fatalf("JSON output wrong: %s", out)
	}
}
