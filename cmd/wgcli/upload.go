package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/UniformlyR4ndom/warpgate/internal/formfields"
	"github.com/UniformlyR4ndom/warpgate/internal/rawupload"
	"github.com/UniformlyR4ndom/warpgate/internal/transform"
)

// postUploadChunk sends one request to /api/files/upload — either a whole
// one-shot upload (continuationKey "" and done true) or one chunk of a
// chunked upload — and returns the server's response fields. name is resent
// on every chunk of a chunked upload: the server keys its session store by
// the filename on every request, not just the first, so an inconsistent name
// would land a continuation chunk in the wrong (or a brand-new) session
// instead of continuing the real one. dir ("" = upload root) is resent for
// the same reason. In raw mode the spec goes in a header and the body is the
// encoded bytes alone; otherwise it is a multipart "transform" + "file" pair.
func postUploadChunk(g *globalFlags, chunkData io.Reader, dir, name, transformName string, transformArgs json.RawMessage, continuationKey string, done, raw bool) (uploadResult, error) {
	spec := struct {
		Transform       string          `json:"transform"`
		Args            json.RawMessage `json:"args,omitempty"`
		Dir             string          `json:"dir,omitempty"`
		Filename        string          `json:"filename,omitempty"`
		ContinuationKey string          `json:"continuation-key,omitempty"`
		// Done must stay a plain (non-omitempty) bool: omitting it on a
		// false value would make the server default ul-done to true,
		// prematurely finishing every non-final chunk.
		Done bool `json:"ul-done"`
	}{transformName, transformArgs, dir, "", continuationKey, done}
	if raw {
		spec.Filename = name
	}
	specBody, err := g.encodeBody(spec)
	if err != nil {
		return uploadResult{}, err
	}

	var body bytes.Buffer
	contentType := "application/octet-stream"
	if raw {
		// Buffering the chunk gives http.NewRequest a GetBody, so an
		// IP-firewall refusal can be retried after registration.
		if _, err := io.Copy(&body, chunkData); err != nil {
			return uploadResult{}, fmt.Errorf("writing encoded upload body: %w", err)
		}
	} else {
		mw := multipart.NewWriter(&body)
		specPart, err := mw.CreateFormFile("transform", "transform.json")
		if err != nil {
			return uploadResult{}, err
		}
		if _, err := specPart.Write(specBody); err != nil {
			return uploadResult{}, err
		}
		filePart, err := mw.CreateFormFile("file", name)
		if err != nil {
			return uploadResult{}, err
		}
		if _, err := io.Copy(filePart, chunkData); err != nil {
			return uploadResult{}, fmt.Errorf("writing encoded upload body: %w", err)
		}
		if err := mw.Close(); err != nil {
			return uploadResult{}, err
		}
		contentType = mw.FormDataContentType()
	}

	req, err := g.newRequest(http.MethodPost, "/api/files/upload", &body)
	if err != nil {
		return uploadResult{}, err
	}
	req.Header.Set("Content-Type", contentType)
	if raw {
		req.Header.Set(rawupload.MetaHeader, base64.RawURLEncoding.EncodeToString(specBody))
	}

	resp, err := g.httpClient().Do(req)
	if err != nil {
		return uploadResult{}, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return uploadResult{}, err
	}

	// The server answers a first-chunk request (whether or not it's also
	// the final one) with 201, and every continuation-key request
	// (final or not) with 200.
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return uploadResult{}, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(respBody)))
	}

	var result uploadResult
	if err := g.decodeJSON(respBody, &result); err != nil {
		return uploadResult{}, err
	}
	return result, nil
}

type uploadResult struct {
	Name            string `json:"name"`
	ContinuationKey string `json:"continuation-key"`
	SHA256          string `json:"sha256"`
}

// checkUpload compares the local file's hash with the one the server
// computed over what it stored.
func checkUpload(local, remote string) (verified bool, err error) {
	if remote == "" {
		fmt.Fprintln(os.Stderr, "wgcli: not verified: the server sent no SHA-256 (older warpgate?)")
		return false, nil
	}
	if local != remote {
		return false, fmt.Errorf("verification failed: the server stored data with SHA-256 %s, the local file has %s (altered in transit); upload again", remote, local)
	}
	return true, nil
}

// uploadFile uploads localPath as dir/name and verifies the stored hash.
func uploadFile(g *globalFlags, o xferOpts, localPath, dir, name string) (fileResult, error) {
	var res uploadResult
	var sum string
	var err error
	if transform.Buffers(o.transformer) && !o.formMode && (o.ws || o.chunkSize == 0) {
		if fi, statErr := g.local.Stat(localPath); statErr == nil && fi.Size() > transform.MaxBufferedPlain {
			return fileResult{}, fmt.Errorf("%s: transform %q handles at most %d bytes per request; use --chunk-size (http backend)", localPath, o.transformName, transform.MaxBufferedPlain)
		}
	}
	switch {
	case o.ws:
		res, sum, err = uploadWS(g, o, localPath, dir, name)
	case o.formMode:
		res, sum, err = uploadHTTPForm(g, o, localPath, dir, name)
	case o.chunkSize > 0:
		res, sum, err = uploadHTTPChunked(g, o, localPath, dir, name)
	default:
		res, sum, err = uploadHTTP(g, o, localPath, dir, name)
	}
	var verified bool
	if err == nil {
		verified, err = checkUpload(sum, res.SHA256)
	}
	if err != nil {
		return fileResult{}, err
	}
	var size int64
	if fi, err := g.local.Stat(localPath); err == nil {
		size = fi.Size()
	}
	return fileResult{Path: localPath, Name: res.Name, Bytes: size, SHA256: sum, Verified: verified}, nil
}

func uploadHTTP(g *globalFlags, o xferOpts, localPath, dir, name string) (uploadResult, string, error) {
	inFile, err := g.local.Open(localPath)
	if err != nil {
		return uploadResult{}, "", err
	}
	defer inFile.Close()

	h := sha256.New()
	encoded, err := o.transformer.Transform(io.TeeReader(inFile, h))
	if err != nil {
		return uploadResult{}, "", fmt.Errorf("encoding upload: %w", err)
	}
	res, err := postUploadChunk(g, encoded, dir, name, o.transformName, o.transformArgs, "", true, o.rawBody)
	return res, hex.EncodeToString(h.Sum(nil)), err
}

// uploadHTTPChunked splits localPath into chunkSize-byte plaintext pieces,
// each transformed independently (transformer.Transform is stateless per
// call — see CLAUDE.md's "Transform System"), and sends them one at a time
// via the continuation-key protocol described in CLAUDE.md's "Uploads"
// section. HTTP only — there is no WS equivalent of
// chunked upload.
// exactReader reads want bytes from r and fails if r ends sooner, so a source
// file that shrinks mid-upload aborts the request instead of completing short.
type exactReader struct {
	r    io.Reader
	want int64
}

func (e *exactReader) Read(p []byte) (int, error) {
	if e.want <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > e.want {
		p = p[:e.want]
	}
	n, err := e.r.Read(p)
	e.want -= int64(n)
	if err == io.EOF && e.want > 0 {
		return n, fmt.Errorf("local file shrank during upload: %w", io.ErrUnexpectedEOF)
	}
	if err == io.EOF {
		err = nil
	}
	return n, err
}

func uploadHTTPChunked(g *globalFlags, o xferOpts, localPath, dir, name string) (uploadResult, string, error) {
	info, err := g.local.Stat(localPath)
	if err != nil {
		return uploadResult{}, "", err
	}
	size := info.Size()

	f, err := g.local.Open(localPath)
	if err != nil {
		return uploadResult{}, "", err
	}
	defer f.Close()

	h := sha256.New()
	src := io.TeeReader(f, h)
	var transferred int64
	var res uploadResult
	for {
		reqSize := o.chunkSize
		if remaining := size - transferred; reqSize > remaining {
			reqSize = remaining
		}
		done := transferred+reqSize >= size

		chunk := &exactReader{r: src, want: reqSize}
		encoded, err := o.transformer.Transform(chunk)
		if err != nil {
			return uploadResult{}, "", fmt.Errorf("encoding chunk at offset %d: %w", transferred, err)
		}

		res, err = postUploadChunk(g, encoded, dir, name, o.transformName, o.transformArgs, res.ContinuationKey, done, o.rawBody)
		if err != nil {
			return uploadResult{}, "", fmt.Errorf("uploading chunk at offset %d: %w", transferred, err)
		}

		transferred += reqSize
		if done {
			break
		}
	}

	return res, hex.EncodeToString(h.Sum(nil)), nil
}

// postUploadFields sends one form-field-mode request: the metadata in field
// m, the chunk's transform output base64url-split across f1..fN of random
// length, no file part. See "Uploads" in CLAUDE.md.
func postUploadFields(g *globalFlags, chunkData io.Reader, dir, name, transformName string, transformArgs json.RawMessage, continuationKey string, done bool) (uploadResult, error) {
	encoded, err := io.ReadAll(chunkData)
	if err != nil {
		return uploadResult{}, fmt.Errorf("reading encoded chunk: %w", err)
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	spec, err := g.encodeBody(struct {
		Transform       string          `json:"transform"`
		Args            json.RawMessage `json:"args,omitempty"`
		Dir             string          `json:"dir,omitempty"`
		Filename        string          `json:"filename"`
		ContinuationKey string          `json:"continuation-key,omitempty"`
		Done            bool            `json:"ul-done"`
	}{transformName, transformArgs, dir, name, continuationKey, done})
	if err != nil {
		return uploadResult{}, err
	}
	if err := mw.WriteField(formfields.MetaField, string(spec)); err != nil {
		return uploadResult{}, err
	}

	b64 := base64.RawURLEncoding.EncodeToString(encoded)
	field, pos := 1, 0
	for pos < len(b64) {
		// lo rises above FieldMin once the chars left would not fit in the
		// remaining field slots at FieldMax each, keeping the count <= MaxFields.
		remaining := len(b64) - pos
		slots := formfields.MaxFields - (field - 1)
		lo := formfields.FieldMin
		if need := remaining - (slots-1)*formfields.FieldMax; need > lo {
			lo = need
		}
		hi := min(formfields.FieldMax, remaining)
		if lo > hi {
			lo = hi
		}
		length := lo + rand.IntN(hi-lo+1)
		if err := mw.WriteField(formfields.FieldPrefix+strconv.Itoa(field), b64[pos:pos+length]); err != nil {
			return uploadResult{}, err
		}
		pos, field = pos+length, field+1
	}
	if field == 1 {
		if err := mw.WriteField(formfields.FieldPrefix+"1", ""); err != nil {
			return uploadResult{}, err
		}
	}
	if err := mw.Close(); err != nil {
		return uploadResult{}, err
	}

	req, err := g.newRequest(http.MethodPost, "/api/files/upload", &body)
	if err != nil {
		return uploadResult{}, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := g.httpClient().Do(req)
	if err != nil {
		return uploadResult{}, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return uploadResult{}, err
	}
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return uploadResult{}, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(respBody)))
	}
	var result uploadResult
	if err := g.decodeJSON(respBody, &result); err != nil {
		return uploadResult{}, err
	}
	return result, nil
}

// uploadHTTPForm uploads in form-field mode, splitting localPath into chunks
// that each fit one form submission (formfields.PostBytesMax, further limited
// by --chunk-size when smaller) and sending them via the continuation-key
// protocol.
func uploadHTTPForm(g *globalFlags, o xferOpts, localPath, dir, name string) (uploadResult, string, error) {
	info, err := g.local.Stat(localPath)
	if err != nil {
		return uploadResult{}, "", err
	}
	size := info.Size()

	chunkSize := formfields.PostBytesMax()
	if o.chunkSize > 0 && o.chunkSize < chunkSize {
		chunkSize = o.chunkSize
	}

	f, err := g.local.Open(localPath)
	if err != nil {
		return uploadResult{}, "", err
	}
	defer f.Close()

	h := sha256.New()
	src := io.TeeReader(f, h)
	var transferred int64
	var res uploadResult
	for {
		reqSize := chunkSize
		if remaining := size - transferred; reqSize > remaining {
			reqSize = remaining
		}
		done := transferred+reqSize >= size

		chunk := &exactReader{r: src, want: reqSize}
		encoded, err := o.transformer.Transform(chunk)
		if err != nil {
			return uploadResult{}, "", fmt.Errorf("encoding chunk at offset %d: %w", transferred, err)
		}

		res, err = postUploadFields(g, encoded, dir, name, o.transformName, o.transformArgs, res.ContinuationKey, done)
		if err != nil {
			return uploadResult{}, "", fmt.Errorf("uploading chunk at offset %d: %w", transferred, err)
		}

		transferred += reqSize
		if done {
			break
		}
	}
	return res, hex.EncodeToString(h.Sum(nil)), nil
}

func uploadWS(g *globalFlags, o xferOpts, localPath, dir, name string) (uploadResult, string, error) {
	fail := func(err error) (uploadResult, string, error) { return uploadResult{}, "", err }
	inFile, err := g.local.Open(localPath)
	if err != nil {
		return fail(err)
	}
	defer inFile.Close()

	h := sha256.New()
	encoded, err := o.transformer.Transform(io.TeeReader(inFile, h))
	if err != nil {
		return fail(fmt.Errorf("encoding upload: %w", err))
	}

	conn, err := g.dialWS("/api/files/ws/upload")
	if err != nil {
		return fail(err)
	}
	defer conn.Close()

	if err := writeWSJSON(conn, g, struct {
		Auth      string          `json:"auth,omitempty"`
		Filename  string          `json:"filename"`
		Dir       string          `json:"dir,omitempty"`
		Transform string          `json:"transform"`
		Args      json.RawMessage `json:"args,omitempty"`
		FrameSize int64           `json:"frameSize,omitempty"`
	}{g.authToken(), name, dir, o.transformName, o.transformArgs, o.frameSize}); err != nil {
		return fail(fmt.Errorf("sending initial request: %w", err))
	}
	hs, err := readWSAck(conn, g)
	if err != nil {
		return fail(err)
	}
	if err := writeWSBinaryFrames(conn, encoded, wsUploadFrameSize(o.frameSize, hs.FrameSize)); err != nil {
		return fail(err)
	}
	if err := writeWSJSON(conn, g, struct {
		Done bool `json:"done"`
	}{true}); err != nil {
		return fail(fmt.Errorf("sending done message: %w", err))
	}
	ack, err := readWSAck(conn, g)
	if err != nil {
		return fail(err)
	}
	return uploadResult{Name: ack.Name, SHA256: ack.SHA256}, hex.EncodeToString(h.Sum(nil)), nil
}

func printUploadResult(g *globalFlags, r fileResult, s xferSettings, elapsed time.Duration) {
	g.writeAudit("upload", r, s)
	g.report(map[string]any{"path": r.Path, "name": r.Name, "bytes": r.Bytes, "sha256": r.SHA256, "verified": r.Verified, "transform": s.Transform, "settings": s, "seconds": elapsed.Seconds()},
		"uploaded %s as %q (%d bytes) in %s, %s", r.Path, r.Name, r.Bytes, elapsed.Round(time.Millisecond), hashNote(r))
}

func runUpload(args []string) error {
	fs := flag.NewFlagSet("upload", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	remoteName := fs.String("remote-name", "", "name to store the file as on the server (one file only; default: the local base name)")
	dir := fs.String("dir", "", "directory below the upload root to upload into (default: the upload root); must exist unless -p is given")
	parents := fs.Bool("p", false, "create -dir (and any missing parents) first, like mkdir -p, instead of failing when it doesn't exist")
	recursive := fs.Bool("r", false, "upload directories with their contents")
	force := fs.Bool("force", false, "with several paths or -r: also upload files that are unchanged on the server")
	transformName := fs.String("transform", "id", "transform: id|xor|aes-ctr|pdf|html-b64")
	key := fs.String("key", "", "hex key (xor, aes-ctr, html-b64); random if omitted")
	iv := fs.String("iv", "", "hex IV (aes-ctr, 16 bytes); random if omitted")
	filename := fs.String("filename", "", "attachment filename embedded in the PDF (pdf transform only)")
	backend := fs.String("backend", "http", "transport: http|ws")
	frameSize := sizeFlag(fs, "frame-size", 0, "WS frame size in bytes (ws backend only; 0 = 1 MiB or the server ceiling if lower)")
	chunkSize := sizeFlag(fs, "chunk-size", 0, "chunk size in bytes for chunked upload via the continuation-key protocol (0 = one-shot; http backend only)")
	uploadForm := fs.Bool("upload-form", false, "disguise the upload as a form submission: many text fields, no file part (http backend only; large files are split across several submissions automatically)")
	uploadRaw := fs.Bool("upload-raw", false, "send the encoded bytes as an application/octet-stream body, with metadata in a header instead of a multipart form (http backend only; env WGCLI_UPLOAD_RAW)")
	if err := parseFlags(fs, g, args); err != nil {
		return err
	}

	if fs.NArg() < 1 {
		return fmt.Errorf("usage: wgcli upload [flags] <local> [<local> ...]")
	}
	many := fs.NArg() > 1 || *recursive
	if many && *remoteName != "" {
		return fmt.Errorf("-remote-name needs exactly one file and no -r")
	}
	if *backend != "http" && *backend != "ws" {
		return fmt.Errorf("--backend must be http or ws")
	}
	if *chunkSize < 0 {
		return fmt.Errorf("--chunk-size must not be negative")
	}
	if *chunkSize > 0 && *backend != "http" && g.fromEnv["chunk-size"] {
		*chunkSize = 0 // WGCLI_CHUNK_SIZE doesn't apply to WS uploads
	}
	if *chunkSize > 0 && *backend != "http" {
		return fmt.Errorf("--chunk-size requires --backend=http (no WS equivalent of chunked upload)")
	}
	if *uploadForm && *backend != "http" {
		return fmt.Errorf("--upload-form requires --backend=http")
	}
	if *uploadRaw && *backend != "http" {
		return fmt.Errorf("--upload-raw requires --backend=http")
	}
	if *uploadRaw && *uploadForm {
		return fmt.Errorf("--upload-raw and --upload-form are mutually exclusive")
	}

	// Uploads are never sent password-protected (matching the frontend's
	// pdf-lib limitation: it can't produce encrypted PDFs either), so no
	// --password flag is offered here.
	transformArgs, err := buildTransformArgs(*transformName, *key, *iv, "", *filename)
	if err != nil {
		return err
	}
	transformer, err := transform.New(*transformName, transformArgs)
	if err != nil {
		return fmt.Errorf("constructing transform: %w", err)
	}
	if transform.Buffers(transformer) && *chunkSize > transform.MaxBufferedPlain {
		return fmt.Errorf("--chunk-size: transform %q handles at most %d bytes per request", *transformName, transform.MaxBufferedPlain)
	}
	o := xferOpts{
		transformName: *transformName, transformArgs: transformArgs, transformer: transformer,
		chunkSize: *chunkSize, frameSize: *frameSize, ws: *backend == "ws", formMode: *uploadForm, rawBody: *uploadRaw,
	}

	if *parents && *dir != "" {
		if _, err := mkdirParents(g, *dir); err != nil {
			return err
		}
	}

	if many {
		return uploadMany(g, o, fs.Args(), *dir, *recursive, *force)
	}
	localPath := fs.Arg(0)
	if fi, err := g.local.Stat(localPath); err == nil && fi.IsDir() {
		return fmt.Errorf("%s is a directory (use -r)", localPath)
	}
	name := *remoteName
	if name == "" {
		name = filepath.Base(localPath)
	}
	start := time.Now()
	r, err := uploadFile(g, o, localPath, *dir, name)
	if err != nil {
		return err
	}
	printUploadResult(g, r, newXferSettings(g, o), time.Since(start))
	return nil
}
