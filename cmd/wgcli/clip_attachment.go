package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/UniformlyR4ndom/warpgate/internal/bytesize"
	"github.com/UniformlyR4ndom/warpgate/internal/transform"
)

// clipAttachmentMaxBytes mirrors the server's per-image limit, for the
// warning only; the server enforces it.
const clipAttachmentMaxBytes = 20 << 20

// mimeForExt is a tiny image-extension → MIME map; wgcli's attachment command
// is a test tool, so it covers the common cases rather than sniffing content.
func mimeForExt(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".bmp":
		return "image/bmp"
	default:
		return "application/octet-stream"
	}
}

// warnAttachmentSize notes, on stderr, that an image is sent as a single
// request (unlike chunked file uploads): when it is over the server's limit,
// or over a configured WGCLI_CHUNK_SIZE that wouldn't apply here.
func warnAttachmentSize(path string, size int) {
	if size > clipAttachmentMaxBytes {
		fmt.Fprintf(os.Stderr, "wgcli: %s (%d bytes) exceeds the %d-byte server limit for image attachments\n", path, size, clipAttachmentMaxBytes)
		return
	}
	v, ok := os.LookupEnv(transferEnv["chunk-size"])
	if !ok {
		return
	}
	if chunk, err := bytesize.Parse(v); err == nil && chunk > 0 && int64(size) > chunk {
		fmt.Fprintf(os.Stderr, "wgcli: %s (%d bytes) is sent in one request; image attachments aren't chunked (server limit %d MiB)\n", path, size, clipAttachmentMaxBytes>>20)
	}
}

func postClipAttachment(g *globalFlags, noteID int64, localPath, caption, transformName string, args json.RawMessage, t transform.Transformer) (clipAttachmentMeta, bool, error) {
	raw, err := g.local.ReadFile(localPath)
	if err != nil {
		return clipAttachmentMeta{}, false, err
	}
	localSum := sha256.Sum256(raw)
	localHex := hex.EncodeToString(localSum[:])
	warnAttachmentSize(localPath, len(raw))
	encoded, err := t.Transform(bytes.NewReader(raw))
	if err != nil {
		return clipAttachmentMeta{}, false, fmt.Errorf("encoding attachment: %w", err)
	}

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	specPart, err := mw.CreateFormFile("transform", "transform.json")
	if err != nil {
		return clipAttachmentMeta{}, false, err
	}
	spec, err := g.encodeBody(struct {
		Transform string          `json:"transform"`
		Args      json.RawMessage `json:"args"`
		NoteID    int64           `json:"note_id"`
		Mime      string          `json:"mime"`
		Caption   string          `json:"caption,omitempty"`
	}{transformName, args, noteID, mimeForExt(localPath), caption})
	if err != nil {
		return clipAttachmentMeta{}, false, err
	}
	if _, err := specPart.Write(spec); err != nil {
		return clipAttachmentMeta{}, false, err
	}
	filePart, err := mw.CreateFormFile("file", filepath.Base(localPath))
	if err != nil {
		return clipAttachmentMeta{}, false, err
	}
	if _, err := io.Copy(filePart, encoded); err != nil {
		return clipAttachmentMeta{}, false, err
	}
	mw.Close()

	req, err := g.newRequest(http.MethodPost, "/api/clip/attachment", &body)
	if err != nil {
		return clipAttachmentMeta{}, false, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := g.httpClient().Do(req)
	if err != nil {
		return clipAttachmentMeta{}, false, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return clipAttachmentMeta{}, false, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(respBody)))
	}
	var meta clipAttachmentMeta
	if err := g.decodeJSON(respBody, &meta); err != nil {
		return clipAttachmentMeta{}, false, err
	}
	if meta.SHA256 != "" && meta.SHA256 != localHex {
		return meta, false, fmt.Errorf("verification failed: the server stored a different image (sent %s, server has %s)", localHex, meta.SHA256)
	}
	return meta, meta.SHA256 == localHex, nil
}

// fetchAttachmentInfo looks up an attachment's metadata (incl. its sha256),
// so a download can be verified without the hash crossing the wire.
func fetchAttachmentInfo(g *globalFlags, id int64) (clipAttachmentMeta, error) {
	reqBody, err := g.encodeBody(struct {
		ID int64 `json:"id"`
	}{id})
	if err != nil {
		return clipAttachmentMeta{}, err
	}
	req, err := g.newRequest(http.MethodPost, "/api/clip/attachment/info", bytes.NewReader(reqBody))
	if err != nil {
		return clipAttachmentMeta{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := g.httpClient().Do(req)
	if err != nil {
		return clipAttachmentMeta{}, err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return clipAttachmentMeta{}, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(respBody)))
	}
	var meta clipAttachmentMeta
	if err := g.decodeJSON(respBody, &meta); err != nil {
		return clipAttachmentMeta{}, err
	}
	return meta, nil
}

func getClipAttachment(g *globalFlags, id int64, out, transformName string, args json.RawMessage, t transform.Transformer) (bool, error) {
	info, err := fetchAttachmentInfo(g, id)
	if err != nil {
		return false, err
	}
	body, err := g.encodeBody(struct {
		ID        int64           `json:"id"`
		Transform string          `json:"transform"`
		Args      json.RawMessage `json:"args"`
	}{id, transformName, args})
	if err != nil {
		return false, err
	}
	req, err := g.newRequest(http.MethodPost, "/api/clip/attachment/download", bytes.NewReader(body))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := g.httpClient().Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp.Body)
		return false, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(errBody)))
	}
	encoded, err := io.ReadAll(resp.Body)
	if err != nil {
		return false, err
	}
	reader, err := t.Untransform(bytes.NewReader(encoded))
	if err != nil {
		return false, fmt.Errorf("decoding attachment: %w", err)
	}
	f, err := g.local.CreateOutput(out)
	if err != nil {
		return false, err
	}
	defer f.Discard()
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(f, h), reader); err != nil {
		return false, err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if info.SHA256 != "" && got != info.SHA256 {
		return false, fmt.Errorf("verification failed: attachment %d was altered in transit (got %s, server has %s)", id, got, info.SHA256)
	}
	return info.SHA256 == got, f.Commit()
}

func runClipAttach(args []string) error {
	fs := flag.NewFlagSet("clip attach", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	transformName := fs.String("transform", "id", "transform to disguise the image bytes with")
	key := fs.String("key", "", "transform key (hex), where applicable; random if omitted")
	iv := fs.String("iv", "", "transform IV (hex), for aes-ctr; random if omitted")
	caption := fs.String("caption", "", "image caption")
	if err := parseFlags(fs, g, args); err != nil {
		return err
	}

	if fs.NArg() < 2 {
		return fmt.Errorf("usage: wgcli clip attach [flags] <note-id> <image-file>")
	}
	noteID, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil {
		return fmt.Errorf("invalid note id %q: %w", fs.Arg(0), err)
	}
	targs, err := buildTransformArgs(*transformName, *key, *iv, "", "attachment")
	if err != nil {
		return err
	}
	t, err := transform.New(*transformName, targs)
	if err != nil {
		return err
	}
	meta, verified, err := postClipAttachment(g, noteID, fs.Arg(1), *caption, *transformName, targs, t)
	if err != nil {
		return err
	}
	g.writeAttachmentAudit("upload", fmt.Sprintf("attachment %d (note %d)", meta.ID, noteID), fs.Arg(1), *transformName, verified)
	g.report(map[string]any{"id": meta.ID, "mime": meta.Mime, "size": meta.Size, "caption": meta.Caption, "sha256": meta.SHA256, "verified": verified},
		"attached image %d to note %d (%s)", meta.ID, noteID, verifiedNote(verified))
	return nil
}

// verifiedNote describes a transfer's hash check for text output.
func verifiedNote(verified bool) string {
	if verified {
		return "SHA-256 verified"
	}
	return "not verified"
}

func runClipGetAttachment(args []string) error {
	fs := flag.NewFlagSet("clip get-attachment", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	out := fs.String("o", "", "output file (required)")
	transformName := fs.String("transform", "id", "transform the server should disguise the bytes with")
	key := fs.String("key", "", "transform key (hex), where applicable; random if omitted")
	iv := fs.String("iv", "", "transform IV (hex), for aes-ctr; random if omitted")
	if err := parseFlags(fs, g, args); err != nil {
		return err
	}

	if fs.NArg() < 1 || *out == "" {
		return fmt.Errorf("usage: wgcli clip get-attachment [flags] -o <file> <attachment-id>")
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil {
		return fmt.Errorf("invalid attachment id %q: %w", fs.Arg(0), err)
	}
	targs, err := buildTransformArgs(*transformName, *key, *iv, "", "attachment")
	if err != nil {
		return err
	}
	t, err := transform.New(*transformName, targs)
	if err != nil {
		return err
	}
	verified, err := getClipAttachment(g, id, *out, *transformName, targs, t)
	if err != nil {
		return err
	}
	g.writeAttachmentAudit("download", fmt.Sprintf("attachment %d", id), *out, *transformName, verified)
	var size int64
	if fi, err := g.local.Stat(*out); err == nil {
		size = fi.Size()
	}
	g.report(map[string]any{"id": id, "out": *out, "bytes": size, "verified": verified},
		"wrote attachment %d (%d bytes) to %s (%s)", id, size, *out, verifiedNote(verified))
	return nil
}

func runClipDeleteAttachment(args []string) error {
	fs := flag.NewFlagSet("clip delete-attachment", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	if err := parseFlags(fs, g, args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: wgcli clip delete-attachment [flags] <attachment-id> [<attachment-id>...]")
	}
	ids := make([]int64, 0, fs.NArg())
	for _, arg := range fs.Args() {
		id, err := strconv.ParseInt(arg, 10, 64)
		if err != nil {
			return fmt.Errorf("invalid attachment id %q: %w", arg, err)
		}
		ids = append(ids, id)
	}
	for i, id := range ids {
		err := sendClipJSON(g, http.MethodDelete, "/api/clip/attachment/delete", struct {
			ID int64 `json:"id"`
		}{id})
		if err != nil {
			return fmt.Errorf("deleting attachment %d (after deleting %d): %w", id, i, err)
		}
	}
	g.report(map[string]any{"ids": ids}, "deleted %d attachment(s)", len(ids))
	return nil
}

func runClipCaption(args []string) error {
	fs := flag.NewFlagSet("clip caption", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	if err := parseFlags(fs, g, args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return fmt.Errorf("usage: wgcli clip caption [flags] <attachment-id> <caption> (\"\" clears it)")
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil {
		return fmt.Errorf("invalid attachment id %q: %w", fs.Arg(0), err)
	}
	caption := fs.Arg(1)
	err = sendClipJSON(g, http.MethodPost, "/api/clip/attachment/edit", struct {
		ID      int64  `json:"id"`
		Caption string `json:"caption"`
	}{id, caption})
	if err != nil {
		return err
	}
	g.report(map[string]any{"id": id, "caption": caption}, "set caption of attachment %d", id)
	return nil
}
