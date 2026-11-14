package main

import (
	"encoding/json"
	"os"
	"path/filepath"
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
