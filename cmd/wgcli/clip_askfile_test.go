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
)

// askFileServer serves the clip/new, ul/list and ul/download calls ask-file
// makes, exposing one uploaded file named report.bin.
func askFileServer(t *testing.T, content []byte, fileMTime int64) *httptest.Server {
	t.Helper()
	sum := sha256.Sum256(content)
	hexSum := hex.EncodeToString(sum[:])
	size := int64(len(content))
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/public/settings":
			writeUploadSettings(w, false)
		case "/api/clip/new":
			_ = json.NewEncoder(w).Encode(map[string]int64{"id": 1, "ts": 1000})
		case "/api/ul/list":
			var body struct {
				Path string `json:"path"`
				Hash bool   `json:"hash"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			e := listEntry{Name: "report.bin", Type: "f", Size: &size, MTime: &fileMTime}
			if body.Hash {
				e.SHA256 = hexSum
			}
			_ = json.NewEncoder(w).Encode([]listEntry{e})
		case "/api/ul/download":
			var body struct {
				Start int64 `json:"start"`
				Size  int64 `json:"size"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			end := body.Start + body.Size
			if end > size {
				end = size
			}
			_, _ = w.Write(content[body.Start:end])
		default:
			http.Error(w, "unexpected "+r.URL.Path, http.StatusNotFound)
		}
	}))
}

func TestClipAskFile(t *testing.T) {
	content := []byte("operator upload contents, verified end to end")
	ts := askFileServer(t, content, 2000)
	defer ts.Close()
	outDir := t.TempDir()

	if err := runClipAskFile([]string{"-url", ts.URL, "-o", outDir, "please upload the report"}); err != nil {
		t.Fatalf("clip ask-file: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(outDir, "report.bin"))
	if err != nil {
		t.Fatalf("reading downloaded file: %v", err)
	}
	if string(got) != string(content) {
		t.Fatalf("downloaded %q; want %q", got, content)
	}
}

func TestClipAskFileResumeSkipsPost(t *testing.T) {
	var posted bool
	content := []byte("resumed download")
	sum := sha256.Sum256(content)
	size := int64(len(content))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/public/settings":
			writeUploadSettings(w, false)
		case "/api/clip/new":
			posted = true
			_ = json.NewEncoder(w).Encode(map[string]int64{"id": 1, "ts": 1000})
		case "/api/ul/list":
			var body struct {
				Hash bool `json:"hash"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			e := listEntry{Name: "report.bin", Type: "f", Size: &size, MTime: ptrInt64(2000)}
			if body.Hash {
				e.SHA256 = hex.EncodeToString(sum[:])
			}
			_ = json.NewEncoder(w).Encode([]listEntry{e})
		case "/api/ul/download":
			var body struct{ Start, Size int64 }
			_ = json.NewDecoder(r.Body).Decode(&body)
			_, _ = w.Write(content[body.Start : body.Start+body.Size])
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer ts.Close()
	outDir := t.TempDir()

	if err := runClipAskFile([]string{"-url", ts.URL, "-o", outDir, "-since", "1500"}); err != nil {
		t.Fatalf("clip ask-file -since: %v", err)
	}
	if posted {
		t.Error("resume mode posted a note")
	}
	if _, err := os.Stat(filepath.Join(outDir, "report.bin")); err != nil {
		t.Fatalf("resume didn't download the file: %v", err)
	}
}

func TestClipAskFileTimeoutResumeHint(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/public/settings":
			writeUploadSettings(w, false)
		case "/api/clip/new":
			_ = json.NewEncoder(w).Encode(map[string]int64{"id": 7, "ts": 1000})
		case "/api/ul/list":
			_ = json.NewEncoder(w).Encode([]listEntry{}) // nothing ever shows up
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer ts.Close()

	err := runClipAskFile([]string{"-url", ts.URL, "-o", t.TempDir(), "-timeout", "1", "please upload"})
	if err == nil {
		t.Fatal("expected a timeout error")
	}
	if !strings.Contains(err.Error(), "clip ask-file -since 1000") {
		t.Fatalf("error lacks the resume hint: %v", err)
	}
}

func ptrInt64(n int64) *int64 { return &n }

func writeUploadSettings(w http.ResponseWriter, flat bool) {
	_ = json.NewEncoder(w).Encode(map[string]bool{"uploads": true, "ulFlat": flat})
}

// A flat upload directory can't be downloaded from, so ask-file refuses
// before posting a note.
func TestClipAskFileRefusesFlatUploads(t *testing.T) {
	var posted bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/public/settings":
			writeUploadSettings(w, true)
		case "/api/clip/new":
			posted = true
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer ts.Close()

	err := runClipAskFile([]string{"-url", ts.URL, "-o", t.TempDir(), "please upload"})
	if err == nil || !strings.Contains(err.Error(), "flat") {
		t.Fatalf("got %v, want a flat-upload-directory error", err)
	}
	if posted {
		t.Error("a note was posted although ask-file can't complete")
	}
}

func TestWaitFileFlatUploads(t *testing.T) {
	size := int64(3)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/public/settings":
			writeUploadSettings(w, true)
		case "/api/files/ul-list":
			_ = json.NewEncoder(w).Encode([]listEntry{{Name: "report.bin", Type: "f", Size: &size, MTime: ptrInt64(2000)}})
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer ts.Close()

	if err := runWaitFile([]string{"-url", ts.URL, "-ul", "-timeout", "1", "report.bin"}); err != nil {
		t.Fatalf("wait-file -ul on a flat upload directory: %v", err)
	}
	err := runWaitFile([]string{"-url", ts.URL, "-ul", "-timeout", "1", "a/report.bin"})
	if err == nil || !strings.Contains(err.Error(), "flat") {
		t.Fatalf("got %v, want a flat-upload-directory error for a path", err)
	}
}

func TestNewXferSettings(t *testing.T) {
	g := &globalFlags{}
	http := newXferSettings(g, xferOpts{transformName: "aes-ctr", chunkSize: 4096})
	if http.Backend != "http" || http.FrameSize != 0 || http.ChunkSize != 4096 || http.Transform != "aes-ctr" || http.ParamCrypt {
		t.Fatalf("http settings wrong: %+v", http)
	}
	ws := newXferSettings(g, xferOpts{transformName: "id", chunkSize: 8192, ws: true, frameSize: 65536})
	if ws.Backend != "ws" || ws.FrameSize != 65536 {
		t.Fatalf("ws settings wrong: %+v", ws)
	}
}
