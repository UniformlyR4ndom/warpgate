package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/UniformlyR4ndom/warpgate/internal/transform"
)

func fetchDownloadChunkHTTP(g *globalFlags, prefix, remotePath string, start, size int64, transformName string, transformArgs json.RawMessage) ([]byte, error) {
	reqBody, err := g.encodeBody(struct {
		Path      string          `json:"path"`
		Start     int64           `json:"start"`
		Size      int64           `json:"size"`
		Transform string          `json:"transform"`
		Args      json.RawMessage `json:"args,omitempty"`
	}{remotePath, start, size, transformName, transformArgs})
	if err != nil {
		return nil, err
	}

	req, err := g.newRequest(http.MethodPost, prefix+"download", bytes.NewReader(reqBody))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := g.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(errBody)))
	}
	return io.ReadAll(resp.Body)
}

// fetchFileEntry looks up the file remotePath, with its SHA-256 if hash.
func fetchFileEntry(g *globalFlags, prefix, remotePath string, hash bool) (listEntry, error) {
	entries, err := fetchListing(g, prefix, remotePath, hash)
	if err != nil {
		return listEntry{}, fmt.Errorf("looking up %q: %w", remotePath, err)
	}
	if len(entries) != 1 || entries[0].Type != "f" || entries[0].Size == nil {
		return listEntry{}, fmt.Errorf("%q is not a file", remotePath)
	}
	return entries[0], nil
}

// checkDownload compares the written data's hash with the server's. With
// recheck, it asks the server again to tell a file changed meanwhile from
// data altered in transit.
func checkDownload(g *globalFlags, prefix, remotePath, want, got string, recheck bool) (verified bool, err error) {
	if want == "" {
		fmt.Fprintln(os.Stderr, "wgcli: not verified: the server sent no SHA-256 (older warpgate?)")
		return false, nil
	}
	if got == want {
		return true, nil
	}
	if recheck {
		if e, err := fetchFileEntry(g, prefix, remotePath, true); err == nil && e.SHA256 != want {
			return false, fmt.Errorf("verification failed: %q changed on the server during the download; download again", remotePath)
		}
	}
	return false, fmt.Errorf("verification failed: data altered in transit (SHA-256 %s, server has %s)", got, want)
}

// buildXferOpts resolves the transform and bundles the per-file download
// settings, rejecting a chunk size a buffering transform can't handle.
func buildXferOpts(prefix, transformName, key, iv, password string, chunkSize, frameSize int64, ws, verify bool) (xferOpts, error) {
	transformArgs, err := buildTransformArgs(transformName, key, iv, password, "")
	if err != nil {
		return xferOpts{}, err
	}
	transformer, err := transform.New(transformName, transformArgs)
	if err != nil {
		return xferOpts{}, fmt.Errorf("constructing transform: %w", err)
	}
	if transform.Buffers(transformer) && chunkSize > transform.MaxBufferedPlain {
		return xferOpts{}, fmt.Errorf("--chunk-size: transform %q handles at most %d bytes per request", transformName, transform.MaxBufferedPlain)
	}
	return xferOpts{
		prefix: prefix, transformName: transformName, transformArgs: transformArgs, transformer: transformer,
		chunkSize: chunkSize, frameSize: frameSize, ws: ws, verify: verify,
	}, nil
}

// downloadFile downloads remotePath to out, which appears only complete and
// verified. entry, if known, saves a lookup.
func downloadFile(g *globalFlags, o xferOpts, remotePath, out string, entry *listEntry) (fileResult, error) {
	f, err := g.local.CreateOutput(out)
	if err != nil {
		return fileResult{}, err
	}
	defer f.Discard()
	var size int64
	var sum string
	var verified bool
	if o.ws {
		size, sum, verified, err = downloadWS(g, o, remotePath, f)
	} else {
		size, sum, verified, err = downloadHTTP(g, o, remotePath, f, entry)
	}
	if err == nil {
		err = f.Commit()
	}
	if err != nil {
		return fileResult{}, err
	}
	return fileResult{Path: remotePath, Out: out, Bytes: size, SHA256: sum, Verified: verified}, nil
}

// copyChunks downloads [0, size) in chunks of at most chunkSize, decodes each
// with t and writes it to w. A chunk decoding to another length than requested
// fails the download even without verification: the file changed on the server.
func copyChunks(w io.Writer, size, chunkSize int64, t transform.Transformer, fetch func(start, n int64) ([]byte, error)) error {
	for start := int64(0); start < size; {
		n := min(chunkSize, size-start)
		chunk, err := fetch(start, n)
		if err != nil {
			return err
		}
		reader, err := t.Untransform(bytes.NewReader(chunk))
		if err != nil {
			return fmt.Errorf("decoding chunk at offset %d: %w", start, err)
		}
		written, err := io.Copy(w, reader)
		if err != nil {
			return fmt.Errorf("writing chunk at offset %d: %w", start, err)
		}
		if written != n {
			return fmt.Errorf("chunk at offset %d decoded to %d bytes instead of %d: the file changed on the server; download again", start, written, n)
		}
		start += n
	}
	return nil
}

func downloadHTTP(g *globalFlags, o xferOpts, remotePath string, f io.Writer, entry *listEntry) (size int64, sum string, verified bool, err error) {
	if entry == nil || (o.verify && entry.SHA256 == "") {
		e, err := fetchFileEntry(g, o.prefix, remotePath, o.verify)
		if err != nil {
			return 0, "", false, err
		}
		entry = &e
	}
	size = *entry.Size

	h := sha256.New()
	w := io.MultiWriter(f, h)

	err = copyChunks(w, size, o.chunkSize, o.transformer, func(start, n int64) ([]byte, error) {
		chunk, err := fetchDownloadChunkHTTP(g, o.prefix, remotePath, start, n, o.transformName, o.transformArgs)
		if err != nil {
			return nil, fmt.Errorf("downloading chunk at offset %d: %w", start, err)
		}
		return chunk, nil
	})
	if err != nil {
		return 0, "", false, err
	}

	sum = hex.EncodeToString(h.Sum(nil))
	if o.verify {
		if verified, err = checkDownload(g, o.prefix, remotePath, entry.SHA256, sum, true); err != nil {
			return 0, "", false, err
		}
	}
	return size, sum, verified, nil
}

func downloadWS(g *globalFlags, o xferOpts, remotePath string, f io.Writer) (size int64, sum string, verified bool, err error) {
	conn, err := g.dialWS(o.prefix + "ws/download")
	if err != nil {
		return 0, "", false, err
	}
	defer conn.Close()

	if err := writeWSJSON(conn, g, struct {
		Auth      string          `json:"auth,omitempty"`
		Path      string          `json:"path"`
		Transform string          `json:"transform"`
		Args      json.RawMessage `json:"args,omitempty"`
		FrameSize int64           `json:"frameSize,omitempty"`
		Hash      bool            `json:"hash,omitempty"`
	}{g.authToken(), remotePath, o.transformName, o.transformArgs, o.frameSize, o.verify}); err != nil {
		return 0, "", false, fmt.Errorf("sending initial request: %w", err)
	}

	ack, err := readWSAck(conn, g)
	if err != nil {
		return 0, "", false, err
	}
	size = ack.Size

	h := sha256.New()
	w := io.MultiWriter(f, h)

	err = copyChunks(w, size, o.chunkSize, o.transformer, func(start, n int64) ([]byte, error) {
		if err := writeWSJSON(conn, g, wsChunkRequest{Start: start, Size: n}); err != nil {
			return nil, fmt.Errorf("requesting chunk at offset %d: %w", start, err)
		}

		// The transformed chunk isn't always n bytes long (pdf/html-b64 both
		// expand it), so the server announces the actual byte count before
		// sending any frames.
		chunkAck, err := readWSAck(conn, g)
		if err != nil {
			return nil, fmt.Errorf("reading chunk ack at offset %d: %w", start, err)
		}

		chunk := make([]byte, 0, chunkAck.ChunkSize)
		for int64(len(chunk)) < chunkAck.ChunkSize {
			mt, p, err := conn.ReadMessage()
			if err != nil {
				return nil, fmt.Errorf("reading frame at offset %d: %w", start, err)
			}
			if mt != websocket.BinaryMessage {
				var errAck wsAck
				if jsonErr := g.decodeJSON(p, &errAck); jsonErr == nil && errAck.Error != "" {
					return nil, fmt.Errorf("server error: %s", errAck.Error)
				}
				return nil, fmt.Errorf("expected binary frame at offset %d, got message type %d", start, mt)
			}
			chunk = append(chunk, p...)
		}
		return chunk, nil
	})
	if err != nil {
		return 0, "", false, err
	}

	_ = writeWSJSON(conn, g, wsChunkRequest{Done: true})
	sum = hex.EncodeToString(h.Sum(nil))
	if o.verify {
		// The server hashed the file it served from, so a mismatch can only
		// come from the transfer.
		if verified, err = checkDownload(g, o.prefix, remotePath, ack.SHA256, sum, false); err != nil {
			return 0, "", false, err
		}
	}
	return size, sum, verified, nil
}

func printDownloadResult(g *globalFlags, r fileResult, s xferSettings, elapsed time.Duration) {
	g.writeAudit("download", r, s)
	throughput := float64(r.Bytes) / 1e6 / elapsed.Seconds()
	g.report(map[string]any{"path": r.Path, "out": r.Out, "bytes": r.Bytes, "sha256": r.SHA256, "verified": r.Verified, "transform": s.Transform, "settings": s, "seconds": elapsed.Seconds()},
		"downloaded %d bytes to %s in %s (%.2f MB/s), %s", r.Bytes, r.Out, elapsed.Round(time.Millisecond), throughput, hashNote(r))
}

func runDownload(args []string) error {
	fs := flag.NewFlagSet("download", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	out := fs.String("o", "", "local output file (required); for one file, an existing directory or a path ending in / receives it under its remote name; with several paths or -r, the directory receiving them")
	recursive := fs.Bool("r", false, "download directories with their contents")
	parents := fs.Bool("parents", false, "keep each file's remote directory path under -o (a/x to <o>/a/x), instead of placing every file directly in -o")
	force := fs.Bool("force", false, "with several paths or -r: also download files that are unchanged locally")
	transformName := fs.String("transform", "id", "transform: id|xor|aes-ctr|pdf|html-b64")
	key := fs.String("key", "", "hex key (xor, aes-ctr, html-b64); random if omitted")
	iv := fs.String("iv", "", "hex IV (aes-ctr, 16 bytes); random if omitted")
	password := fs.String("password", "", "PDF password (pdf transform; only if the file was encrypted)")
	chunkSize := sizeFlag(fs, "chunk-size", defaultDownloadChunkSize, "chunk size in bytes for the download loop")
	backend := fs.String("backend", "http", "transport: http|ws")
	frameSize := sizeFlag(fs, "frame-size", 0, "WS frame size in bytes (ws backend only; 0 = server ceiling)")
	ul := fs.Bool("ul", false, "download from the upload directory instead of the download root")
	noVerify := fs.Bool("no-verify", false, "skip comparing the result's SHA-256 with the server's")
	if err := parseFlags(fs, g, args); err != nil {
		return err
	}

	if fs.NArg() < 1 {
		return fmt.Errorf("usage: wgcli download [flags] -o <local> <remote-path> [<remote-path> ...]")
	}
	if *out == "" {
		return fmt.Errorf("-o is required")
	}
	if *chunkSize <= 0 {
		return fmt.Errorf("--chunk-size must be positive")
	}
	if *backend != "http" && *backend != "ws" {
		return fmt.Errorf("--backend must be http or ws")
	}

	o, err := buildXferOpts(apiPrefix(*ul), *transformName, *key, *iv, *password, *chunkSize, *frameSize, *backend == "ws", !*noVerify)
	if err != nil {
		return err
	}

	if fs.NArg() > 1 || *recursive || *parents {
		return downloadMany(g, o, fs.Args(), *out, *recursive, *force, *parents)
	}
	dst := *out
	if fi, err := g.local.Stat(dst); (err == nil && fi.IsDir()) || strings.HasSuffix(dst, "/") {
		dst = filepath.Join(dst, path.Base(path.Clean("/"+fs.Arg(0))))
	}
	if d := filepath.Dir(dst); d != "." {
		if err := g.local.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	start := time.Now()
	r, err := downloadFile(g, o, fs.Arg(0), dst, nil)
	if err != nil {
		return err
	}
	printDownloadResult(g, r, newXferSettings(g, o), time.Since(start))
	return nil
}
