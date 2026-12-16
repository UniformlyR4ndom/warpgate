package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"warpgate/internal/paramcrypt"
	"warpgate/internal/rawupload"
	"warpgate/internal/transform"
)

type rawUploadSpec struct {
	Transform       string          `json:"transform,omitempty"`
	Args            json.RawMessage `json:"args,omitempty"`
	Dir             string          `json:"dir,omitempty"`
	Filename        string          `json:"filename"`
	ContinuationKey string          `json:"continuation-key,omitempty"`
	Done            *bool           `json:"ul-done,omitempty"`
}

func rawUploadRequest(t *testing.T, spec rawUploadSpec, content []byte) *http.Request {
	t.Helper()
	meta, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshaling spec: %v", err)
	}
	return rawUploadRequestMeta(t, base64.RawURLEncoding.EncodeToString(meta), content)
}

func rawUploadRequestMeta(t *testing.T, meta string, content []byte) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/files/upload", bytes.NewReader(content))
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(rawupload.MetaHeader, meta)
	return req
}

func doRawUpload(t *testing.T, s *Server, req *http.Request) (*httptest.ResponseRecorder, uploadResponse) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleUpload(rec, req)
	var got uploadResponse
	if rec.Code < 300 {
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decoding response %q: %v", rec.Body.String(), err)
		}
	}
	return rec, got
}

func TestRawUploadOneShot(t *testing.T) {
	ulRoot := t.TempDir()
	s := newParamDecodeTestServer(t, Config{Root: t.TempDir(), UlRoot: ulRoot, NoAuth: true})
	content := bytes.Repeat([]byte("raw upload payload"), 100)

	done := true
	rec, got := doRawUpload(t, s, rawUploadRequest(t, rawUploadSpec{
		Transform: "id", Filename: "raw.bin", Done: &done,
	}, content))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if got.SHA256 != sha256Hex(content) {
		t.Fatalf("sha256 = %q, want %q", got.SHA256, sha256Hex(content))
	}
	stored, err := os.ReadFile(filepath.Join(ulRoot, "raw.bin"))
	if err != nil {
		t.Fatalf("reading upload: %v", err)
	}
	if !bytes.Equal(stored, content) {
		t.Fatal("stored content differs")
	}
}

func TestRawUploadChunkedWithTransform(t *testing.T) {
	ulRoot := t.TempDir()
	s := newParamDecodeTestServer(t, Config{Root: t.TempDir(), UlRoot: ulRoot, NoAuth: true})

	transformer, err := transform.New("xor", json.RawMessage(`{"key":"30313233343536373839616263646566"}`))
	if err != nil {
		t.Fatalf("transform: %v", err)
	}
	chunks := [][]byte{bytes.Repeat([]byte("first"), 100), bytes.Repeat([]byte("second"), 100)}
	var plain []byte
	for _, c := range chunks {
		plain = append(plain, c...)
	}

	continuation := ""
	var got uploadResponse
	for i, chunk := range chunks {
		encoded, err := transformer.Transform(bytes.NewReader(chunk))
		if err != nil {
			t.Fatalf("encoding chunk: %v", err)
		}
		data, err := io.ReadAll(encoded)
		if err != nil {
			t.Fatalf("reading encoded chunk: %v", err)
		}
		done := i == len(chunks)-1
		rec, res := doRawUpload(t, s, rawUploadRequest(t, rawUploadSpec{
			Transform: "xor", Args: json.RawMessage(`{"key":"30313233343536373839616263646566"}`),
			Filename: "chunks.bin", ContinuationKey: continuation, Done: &done,
		}, data))
		wantStatus := http.StatusOK
		if i == 0 {
			wantStatus = http.StatusCreated
		}
		if rec.Code != wantStatus {
			t.Fatalf("chunk %d: status %d, want %d: %s", i, rec.Code, wantStatus, rec.Body.String())
		}
		got = res
		continuation = got.ContinuationKey
	}

	if got.SHA256 != sha256Hex(plain) {
		t.Fatalf("sha256 = %q, want %q", got.SHA256, sha256Hex(plain))
	}
	stored, err := os.ReadFile(filepath.Join(ulRoot, "chunks.bin"))
	if err != nil {
		t.Fatalf("reading upload: %v", err)
	}
	if !bytes.Equal(stored, plain) {
		t.Fatalf("stored content differs: got %d bytes, want %d", len(stored), len(plain))
	}
}

func TestRawUploadEncryptedSpec(t *testing.T) {
	ulRoot := t.TempDir()
	s := newParamDecodeTestServer(t, Config{Root: t.TempDir(), UlRoot: ulRoot, Key: "test-key"})
	content := []byte("encrypted metadata")
	done := true
	meta, err := json.Marshal(rawUploadSpec{Transform: "id", Filename: "secret.bin", Done: &done})
	if err != nil {
		t.Fatalf("marshaling spec: %v", err)
	}
	blob, err := paramcrypt.Encrypt(s.paramKeys.Request, meta)
	if err != nil {
		t.Fatalf("encrypting spec: %v", err)
	}

	rec := httptest.NewRecorder()
	s.handleUpload(rec, rawUploadRequestMeta(t, base64.RawURLEncoding.EncodeToString([]byte(blob)), content))
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var got uploadResponse
	listResponseEncrypted(t, rec, s.paramKeys.Response, &got)
	if got.SHA256 != sha256Hex(content) {
		t.Fatalf("sha256 = %q, want %q", got.SHA256, sha256Hex(content))
	}
	stored, err := os.ReadFile(filepath.Join(ulRoot, "secret.bin"))
	if err != nil {
		t.Fatalf("reading upload: %v", err)
	}
	if !bytes.Equal(stored, content) {
		t.Fatal("stored content differs")
	}
}

func TestRawUploadBadMetadata(t *testing.T) {
	s := newParamDecodeTestServer(t, Config{Root: t.TempDir(), UlRoot: t.TempDir(), NoAuth: true})
	for _, tc := range []struct {
		name, meta string
		status     int
	}{
		{"missing", "", http.StatusBadRequest},
		{"not base64", "!!!", http.StatusBadRequest},
		{"not json", base64.RawURLEncoding.EncodeToString([]byte("nope")), http.StatusBadRequest},
		{"oversize", strings.Repeat("A", maxUploadMetaHeader+1), http.StatusRequestEntityTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			s.handleUpload(rec, rawUploadRequestMeta(t, tc.meta, []byte("x")))
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d: %s", rec.Code, tc.status, rec.Body.String())
			}
		})
	}
}

func TestRawUploadRequiresContentLength(t *testing.T) {
	s := newParamDecodeTestServer(t, Config{Root: t.TempDir(), UlRoot: t.TempDir(), NoAuth: true})
	done := true
	req := rawUploadRequest(t, rawUploadSpec{Transform: "id", Filename: "x.bin", Done: &done}, []byte("x"))
	req.ContentLength = -1
	rec := httptest.NewRecorder()
	s.handleUpload(rec, req)
	if rec.Code != http.StatusLengthRequired {
		t.Fatalf("status = %d, want %d: %s", rec.Code, http.StatusLengthRequired, rec.Body.String())
	}
}
