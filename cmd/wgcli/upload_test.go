package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"warpgate/internal/rawupload"
)

func TestExactReader(t *testing.T) {
	src := strings.NewReader("abcdef")
	got, err := io.ReadAll(&exactReader{r: src, want: 4})
	if err != nil || string(got) != "abcd" {
		t.Fatalf("first chunk = %q, %v", got, err)
	}
	got, err = io.ReadAll(&exactReader{r: src, want: 4})
	if !errors.Is(err, io.ErrUnexpectedEOF) || string(got) != "ef" {
		t.Fatalf("short chunk = %q, %v; want ErrUnexpectedEOF", got, err)
	}
	if got, err = io.ReadAll(&exactReader{r: src, want: 0}); err != nil || len(got) != 0 {
		t.Fatalf("empty chunk = %q, %v", got, err)
	}
}

func TestUploadRawBody(t *testing.T) {
	content := []byte("raw body upload")
	sum := sha256.Sum256(content)
	specs := make(chan []byte, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/files/upload" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Content-Type") != "application/octet-stream" {
			t.Errorf("Content-Type = %q", r.Header.Get("Content-Type"))
		}
		meta, err := base64.RawURLEncoding.DecodeString(r.Header.Get(rawupload.MetaHeader))
		if err != nil {
			t.Errorf("metadata header: %v", err)
		}
		specs <- meta
		body, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(body, content) {
			t.Errorf("body = %q, %v; want %q", body, err, content)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = fmt.Fprintf(w, `{"name":"f.bin","sha256":"%x"}`, sum)
	}))
	defer ts.Close()

	local := filepath.Join(t.TempDir(), "f.bin")
	if err := os.WriteFile(local, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runUpload([]string{"-url", ts.URL, "-upload-raw", local}); err != nil {
		t.Fatalf("upload: %v", err)
	}
	var gotSpec []byte
	select {
	case gotSpec = <-specs:
	default:
		t.Fatal("no upload request reached the server")
	}
	var spec struct {
		Transform string `json:"transform"`
		Filename  string `json:"filename"`
		Done      bool   `json:"ul-done"`
	}
	if err := json.Unmarshal(gotSpec, &spec); err != nil {
		t.Fatalf("decoding spec %q: %v", gotSpec, err)
	}
	if spec.Transform != "id" || spec.Filename != "f.bin" || !spec.Done {
		t.Fatalf("spec = %+v", spec)
	}
}

func TestUploadRawFlagValidation(t *testing.T) {
	for _, args := range [][]string{
		{"-upload-raw", "-backend", "ws"},
		{"-upload-raw", "-upload-form"},
	} {
		if err := runUpload(append(args, "f.bin")); err == nil {
			t.Errorf("%v: expected an error", args)
		}
	}
}
