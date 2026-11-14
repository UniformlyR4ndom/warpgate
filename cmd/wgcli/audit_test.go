package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The test binary runs with WGCLI_NO_ROOT=1 (see TestMain), so these use
// absolute paths rather than -root.

func TestAuditLogDownload(t *testing.T) {
	content := []byte("audit me")
	ts := alteringServer(t, content, false)
	dir := t.TempDir()
	auditPath := filepath.Join(dir, "sub", "audit.jsonl")

	err := runDownload([]string{
		"-url", ts.URL, "-audit-log", auditPath,
		"-o", filepath.Join(dir, "out.bin"), "f.bin",
	})
	if err != nil {
		t.Fatalf("download: %v", err)
	}

	data, err := os.ReadFile(auditPath)
	if err != nil {
		t.Fatalf("reading audit log (parents should be created): %v", err)
	}
	var e auditEntry
	if err := json.Unmarshal(data, &e); err != nil {
		t.Fatalf("audit line is not valid JSON: %q (%v)", data, err)
	}
	if e.Direction != "download" || e.Remote != "f.bin" {
		t.Errorf("wrong paths/direction: %+v", e)
	}
	if e.Transform != "id" || e.Backend != "http" || !e.Verified {
		t.Errorf("wrong settings: %+v", e)
	}
	if e.SHA256 == "" || e.Bytes != int64(len(content)) {
		t.Errorf("wrong hash/size: %+v", e)
	}
	if _, err := time.Parse(time.RFC3339, e.Time); err != nil {
		t.Errorf("time %q is not RFC3339: %v", e.Time, err)
	}
}

func TestAuditLogAppends(t *testing.T) {
	content := []byte("twice")
	ts := alteringServer(t, content, false)
	dir := t.TempDir()
	audit := filepath.Join(dir, "a.jsonl")
	run := func() {
		if err := runDownload([]string{"-url", ts.URL, "-audit-log", audit,
			"-o", filepath.Join(dir, "out.bin"), "f.bin"}); err != nil {
			t.Fatalf("download: %v", err)
		}
	}
	run()
	run()
	data, err := os.ReadFile(audit)
	if err != nil {
		t.Fatal(err)
	}
	lines := 0
	for _, b := range data {
		if b == '\n' {
			lines++
		}
	}
	if lines != 2 {
		t.Fatalf("expected 2 appended lines, got %d: %q", lines, data)
	}
}

func TestAuditLogOffByDefault(t *testing.T) {
	ts := alteringServer(t, []byte("x"), false)
	dir := t.TempDir()
	if err := runDownload([]string{"-url", ts.URL, "-o", filepath.Join(dir, "out.bin"), "f.bin"}); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 { // only out.bin, no audit file
		t.Fatalf("unexpected files with no -audit-log: %v", entries)
	}
}

func readAuditLines(t *testing.T, path string) []auditEntry {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []auditEntry
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var e auditEntry
		if err := json.Unmarshal([]byte(l), &e); err != nil {
			t.Fatalf("bad audit line %q: %v", l, err)
		}
		out = append(out, e)
	}
	return out
}

func TestAuditLogAttachments(t *testing.T) {
	img := []byte("\x89PNG not-really-an-image-but-fine-for-the-client")
	want := sha256.Sum256(img)
	wantHex := hex.EncodeToString(want[:])
	metaJSON := `{"id":7,"mime":"image/png","size":48,"sha256":"` + wantHex + `"}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/clip/attachment/download":
			_, _ = w.Write(img)
		case "/api/clip/attachment/info", "/api/clip/attachment":
			_, _ = w.Write([]byte(metaJSON))
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer ts.Close()
	dir := t.TempDir()
	audit := filepath.Join(dir, "a.jsonl")

	if err := runClipGetAttachment([]string{"-url", ts.URL, "-audit-log", audit,
		"-o", filepath.Join(dir, "got.png"), "7"}); err != nil {
		t.Fatalf("get-attachment: %v", err)
	}
	src := filepath.Join(dir, "pic.png")
	if err := os.WriteFile(src, img, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runClipAttach([]string{"-url", ts.URL, "-audit-log", audit, "3", src}); err != nil {
		t.Fatalf("attach: %v", err)
	}

	lines := readAuditLines(t, audit)
	if len(lines) != 2 {
		t.Fatalf("expected 2 audit lines, got %d", len(lines))
	}
	dl, ul := lines[0], lines[1]
	if dl.Direction != "download" || !dl.Verified || dl.SHA256 != wantHex || dl.Transform != "id" {
		t.Errorf("download entry wrong: %+v", dl)
	}
	if ul.Direction != "upload" || !ul.Verified || ul.SHA256 != wantHex || ul.Bytes != int64(len(img)) {
		t.Errorf("upload entry wrong: %+v", ul)
	}
	if dl.Backend != "http" || ul.Backend != "http" {
		t.Errorf("attachments should log backend http: %+v %+v", dl, ul)
	}
}
