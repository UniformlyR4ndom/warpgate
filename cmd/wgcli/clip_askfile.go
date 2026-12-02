package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"time"
)

func runClipAskFile(args []string) error {
	fs := flag.NewFlagSet("clip ask-file", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	out := fs.String("o", "", "local directory for the downloaded file(s) (required)")
	title := fs.String("title", "", "note title")
	file := fs.String("f", "", "read the note text from this local file instead of the argument")
	dir := fs.String("dir", "", "upload subdirectory to watch (the one you asked the operator to use)")
	since := fs.Int64("since", 0, "resume a timed-out ask-file: skip posting and wait for uploads modified at or after this Unix time")
	timeout := durationFlag(fs, "timeout", 2*time.Minute, "give up waiting after this long, exit status 2 (0 = wait indefinitely)")
	transformName := fs.String("transform", "id", "download transform: id|xor|aes-ctr|pdf|html-b64 (the disguise for pulling the file back)")
	key := fs.String("key", "", "hex key (xor, aes-ctr, html-b64); random if omitted")
	iv := fs.String("iv", "", "hex IV (aes-ctr, 16 bytes); random if omitted")
	password := fs.String("password", "", "PDF password (pdf transform; only if the upload was encrypted)")
	chunkSize := sizeFlag(fs, "chunk-size", defaultDownloadChunkSize, "chunk size in bytes for the download loop")
	backend := fs.String("backend", "http", "transport: http|ws")
	frameSize := sizeFlag(fs, "frame-size", 0, "WS frame size in bytes (ws backend only; 0 = server ceiling)")
	noVerify := fs.Bool("no-verify", false, "skip comparing the result's SHA-256 with the server's")
	if err := parseFlags(fs, g, args); err != nil {
		return err
	}
	if *out == "" {
		return fmt.Errorf("-o is required (the local directory for the downloaded file)")
	}
	if *chunkSize <= 0 {
		return fmt.Errorf("-chunk-size must be positive")
	}
	if *backend != "http" && *backend != "ws" {
		return fmt.Errorf("-backend must be http or ws")
	}

	o, err := buildXferOpts(apiPrefix(true), *transformName, *key, *iv, *password, *chunkSize, *frameSize, *backend == "ws", !*noVerify)
	if err != nil {
		return err
	}

	server, err := g.fetchSettings()
	if err != nil {
		return err
	}
	switch {
	case !server.Uploads:
		return errors.New("the server has uploads disabled")
	case server.UlFlat:
		return errors.New("the server keeps the upload directory flat (-ul-flat), so uploaded files can't be downloaded: " +
			"use clip new and wait-file -ul to see the file arrive")
	}

	var noteID, ts int64
	if *since > 0 {
		ts = *since
		fmt.Fprintf(os.Stderr, "wgcli: waiting for an upload modified since %d (timeout %s)...\n", ts, *timeout)
	} else {
		data, err := clipTextArg(g, fs, *file, 0)
		if err != nil {
			return err
		}
		if noteID, ts, err = postClipNew(g, *title, data); err != nil {
			return err
		}
		where := "the upload directory"
		if *dir != "" {
			where = "upload directory " + *dir
		}
		fmt.Fprintf(os.Stderr, "wgcli: posted note %d; waiting for an upload in %s (timeout %s)...\n", noteID, where, *timeout)
	}

	found, err := waitForFiles(func() ([]listEntry, error) { return fetchList(g, o.prefix, *dir) }, "", false, ts, *timeout)
	if errors.Is(err, errWaitTimeout) {
		if g.json {
			printJSON(askFileOut{ID: noteID, TS: ts, Settings: newXferSettings(g, o), Files: []fileResult{}})
		}
		resume := fmt.Sprintf("clip ask-file -since %d -o %s", ts, *out)
		if *dir != "" {
			resume += " -dir " + *dir
		}
		return fmt.Errorf("%w after %s; resume the wait and download without re-posting with: %s", errWaitTimeout, *timeout, resume)
	}
	if err != nil {
		return err
	}

	if err := g.local.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	settings := newXferSettings(g, o)
	results := make([]fileResult, 0, len(found))
	for _, e := range found {
		remote := path.Join(*dir, e.Name)
		r, err := downloadFile(g, o, remote, filepath.Join(*out, e.Name), &e)
		if err != nil {
			return fmt.Errorf("downloading %s: %w", remote, err)
		}
		g.writeAudit("download", r, settings)
		results = append(results, r)
	}

	if g.json {
		printJSON(askFileOut{ID: noteID, TS: ts, Settings: settings, Files: results})
		return nil
	}
	for _, r := range results {
		fmt.Printf("%s -> %s  %d bytes  %s\n", r.Path, r.Out, r.Bytes, hashNote(r))
	}
	return nil
}

type askFileOut struct {
	ID       int64        `json:"id,omitempty"`
	TS       int64        `json:"ts"`
	Settings xferSettings `json:"settings"`
	Files    []fileResult `json:"files"`
}
