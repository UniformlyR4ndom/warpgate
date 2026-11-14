package main

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func postDelete(t *testing.T, url, path string) int {
	t.Helper()
	res, err := http.Post(url+"/api/ul/delete", "application/json", strings.NewReader(`{"path":"`+path+`"}`))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	res.Body.Close()
	return res.StatusCode
}

func TestUlDelete(t *testing.T) {
	_, ulRoot, secret, symlinks := ulTreeFixture(t)
	write := func(name, data string) {
		if err := os.WriteFile(filepath.Join(ulRoot, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("file.txt", "x")
	if err := os.Mkdir(filepath.Join(ulRoot, "emptydir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ulRoot, "full"), 0o755); err != nil {
		t.Fatal(err)
	}
	write("full/f", "y")
	ts := newSimTestServer(t, Config{Root: t.TempDir(), UlRoot: ulRoot, NoAuth: true})

	type delCase struct {
		path string
		want int
	}
	cases := []delCase{
		{"file.txt", http.StatusNoContent},
		{"emptydir", http.StatusNoContent},
		{"full", http.StatusConflict}, // non-empty directory
		{"missing", http.StatusNotFound},
		{"", http.StatusBadRequest},
		{"/", http.StatusBadRequest},
		{"../escape", http.StatusBadRequest},
		{ulTmpDirName, http.StatusBadRequest},
		{ulTmpDirName + "/x", http.StatusBadRequest},
	}
	if symlinks {
		cases = append(cases,
			delCase{"out/x", http.StatusForbidden},     // through an escaping dir symlink
			delCase{"victim.txt", http.StatusNoContent}, // removes the symlink, not its target
		)
	}
	for _, c := range cases {
		if got := postDelete(t, ts.URL, c.path); got != c.want {
			t.Errorf("delete %q: status %d, want %d", c.path, got, c.want)
		}
	}

	if _, err := os.Stat(filepath.Join(ulRoot, "file.txt")); !os.IsNotExist(err) {
		t.Errorf("file.txt still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ulRoot, "emptydir")); !os.IsNotExist(err) {
		t.Errorf("emptydir still present: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ulRoot, "full", "f")); err != nil {
		t.Errorf("non-empty dir was damaged: %v", err)
	}
	if symlinks {
		if _, err := os.Lstat(filepath.Join(ulRoot, "victim.txt")); !os.IsNotExist(err) {
			t.Errorf("victim symlink not removed: %v", err)
		}
		if _, err := os.Stat(secret); err != nil {
			t.Errorf("deleting a symlink removed its target: %v", err)
		}
	}

	// The download root has no delete route, even sharing the server.
	res, err := http.Post(ts.URL+"/api/files/delete", "application/json", strings.NewReader(`{"path":"a.txt"}`))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Errorf("/api/files/delete: status %d, want 404 (no such route)", res.StatusCode)
	}
}

func TestUlDeleteFlat(t *testing.T) {
	ulRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(ulRoot, "f.bin"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(ulRoot, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ulRoot, "sub", "g.bin"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	ts := newSimTestServer(t, Config{Root: t.TempDir(), UlRoot: ulRoot, UlFlat: true, NoAuth: true})

	if got := postDelete(t, ts.URL, "f.bin"); got != http.StatusNoContent {
		t.Errorf("flat delete of a top-level file: status %d, want 204", got)
	}
	if got := postDelete(t, ts.URL, "sub/g.bin"); got != http.StatusBadRequest {
		t.Errorf("flat delete of a subdirectory path: status %d, want 400", got)
	}
}
