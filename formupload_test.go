package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/UniformlyR4ndom/warpgate/internal/formfields"
)

// formFieldUpload builds a form-field-mode upload body: the m metadata field
// and the data split across f1..fN value fields (no file part, no filenames).
func formFieldUpload(t *testing.T, transformName, filename string, content []byte, fieldLen int, continuationKey string, done bool) (io.Reader, string) {
	t.Helper()
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)

	dir, name := path.Split(filename)
	spec, err := json.Marshal(struct {
		Transform       string `json:"transform"`
		Dir             string `json:"dir,omitempty"`
		Filename        string `json:"filename"`
		ContinuationKey string `json:"continuation-key,omitempty"`
		Done            bool   `json:"ul-done"`
	}{Transform: transformName, Dir: dir, Filename: name, ContinuationKey: continuationKey, Done: done})
	if err != nil {
		t.Fatalf("marshaling spec: %v", err)
	}
	if err := w.WriteField(formfields.MetaField, string(spec)); err != nil {
		t.Fatalf("writing m field: %v", err)
	}

	s := base64.RawURLEncoding.EncodeToString(content)
	field := 1
	for i := 0; i < len(s); i += fieldLen {
		end := min(i+fieldLen, len(s))
		if err := w.WriteField(formfields.FieldPrefix+strconv.Itoa(field), s[i:end]); err != nil {
			t.Fatalf("writing data field: %v", err)
		}
		field++
	}
	if field == 1 {
		if err := w.WriteField("f1", ""); err != nil {
			t.Fatalf("writing empty data field: %v", err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("closing multipart writer: %v", err)
	}
	return &buf, w.FormDataContentType()
}

func postFormUpload(t *testing.T, url, transformName, filename string, content []byte, fieldLen int, continuationKey string, done bool) (*http.Response, uploadResponse) {
	t.Helper()
	body, contentType := formFieldUpload(t, transformName, filename, content, fieldLen, continuationKey, done)
	resp, err := http.Post(url+"/api/files/upload", contentType, body)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	var got uploadResponse
	if resp.StatusCode < 300 {
		if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
			t.Fatalf("decoding response: %v", err)
		}
	} else {
		_, _ = io.Copy(io.Discard, resp.Body)
	}
	return resp, got
}

func TestFormUploadOneShot(t *testing.T) {
	ulRoot := t.TempDir()
	ts := newSimTestServer(t, Config{Root: t.TempDir(), UlRoot: ulRoot, NoAuth: true})

	content := bytes.Repeat([]byte("form-field payload "), 500)
	resp, got := postFormUpload(t, ts.URL, "id", "form.bin", content, 100, "", true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if got.SHA256 != sha256Hex(content) {
		t.Fatalf("sha256 = %q, want %q", got.SHA256, sha256Hex(content))
	}
	gotContent, err := os.ReadFile(filepath.Join(ulRoot, "form.bin"))
	if err != nil {
		t.Fatalf("reading uploaded file: %v", err)
	}
	if !bytes.Equal(gotContent, content) {
		t.Fatalf("content mismatch")
	}
}

func TestFormUploadChunkedWithTransform(t *testing.T) {
	ulRoot := t.TempDir()
	ts := newSimTestServer(t, Config{Root: t.TempDir(), UlRoot: ulRoot, NoAuth: true})

	chunks := [][]byte{
		bytes.Repeat([]byte("alpha"), 100),
		bytes.Repeat([]byte("beta"), 100),
		bytes.Repeat([]byte("gamma"), 50),
	}
	var want []byte
	for _, c := range chunks {
		want = append(want, c...)
	}

	key := ""
	for i, c := range chunks {
		done := i == len(chunks)-1
		resp, got := postFormUpload(t, ts.URL, "id", "chunked.bin", c, 101, key, done)
		wantStatus := http.StatusOK
		if i == 0 {
			wantStatus = http.StatusCreated
		}
		if resp.StatusCode != wantStatus {
			t.Fatalf("chunk %d: status %d", i, resp.StatusCode)
		}
		if done {
			if got.SHA256 != sha256Hex(want) {
				t.Fatalf("final sha256 = %q, want %q", got.SHA256, sha256Hex(want))
			}
		} else if got.ContinuationKey == "" {
			t.Fatalf("chunk %d: expected continuation-key", i)
		}
		key = got.ContinuationKey
	}

	gotContent, err := os.ReadFile(filepath.Join(ulRoot, "chunked.bin"))
	if err != nil {
		t.Fatalf("reading uploaded file: %v", err)
	}
	if !bytes.Equal(gotContent, want) {
		t.Fatalf("content mismatch")
	}
}

func TestFormUploadEmptyFile(t *testing.T) {
	ulRoot := t.TempDir()
	ts := newSimTestServer(t, Config{Root: t.TempDir(), UlRoot: ulRoot, NoAuth: true})

	resp, got := postFormUpload(t, ts.URL, "id", "empty.bin", nil, 100, "", true)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if got.SHA256 != sha256Hex(nil) {
		t.Fatalf("sha256 = %q, want %q", got.SHA256, sha256Hex(nil))
	}
	fi, err := os.Stat(filepath.Join(ulRoot, "empty.bin"))
	if err != nil || fi.Size() != 0 {
		t.Fatalf("empty file not published: %v, size %d", err, fi.Size())
	}
}

func TestFormUploadBadFields(t *testing.T) {
	ulRoot := t.TempDir()
	ts := newSimTestServer(t, Config{Root: t.TempDir(), UlRoot: ulRoot, NoAuth: true})

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	spec, _ := json.Marshal(map[string]any{"transform": "id", "filename": "x.bin", "ul-done": true})
	_ = w.WriteField(formfields.MetaField, string(spec))
	_ = w.WriteField("f1", "QQ")
	_ = w.WriteField("f3", "QQ") // gap: no f2
	_ = w.Close()
	resp, err := http.Post(ts.URL+"/api/files/upload", w.FormDataContentType(), &buf)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", resp.StatusCode)
	}
}
