package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type auditEntry struct {
	Time       string `json:"time"`
	Direction  string `json:"direction"` // "download" or "upload"
	URL        string `json:"url"`
	Remote     string `json:"remote"`
	Local      string `json:"local"`
	Bytes      int64  `json:"bytes"`
	SHA256     string `json:"sha256"`
	Verified   bool   `json:"verified"`
	Transform  string `json:"transform"`
	Backend    string `json:"backend"`
	ParamCrypt bool   `json:"paramCrypt"`
	ChunkSize  int64  `json:"chunkSize"`
	FrameSize  int64  `json:"frameSize,omitempty"`
}

// appendAudit stamps an entry with the time and server URL and appends it to
// the audit log, if -audit-log is set. A failure is reported but doesn't fail
// the already-completed transfer.
func (g *globalFlags) appendAudit(e auditEntry) {
	if g.auditLog == "" {
		return
	}
	e.Time = time.Now().Format(time.RFC3339)
	e.URL = g.url
	line, err := json.Marshal(e)
	if err == nil {
		err = g.local.appendLine(g.auditLog, append(line, '\n'))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "wgcli: audit log write failed: %v\n", err)
	}
}

// writeAudit logs a transferred file. For a download, remote is the server
// path and local the saved file; for an upload they are the stored name and
// the local source.
func (g *globalFlags) writeAudit(direction string, r fileResult, s xferSettings) {
	if g.auditLog == "" {
		return
	}
	remote, local := r.Path, r.Out
	if direction == "upload" {
		remote, local = r.Name, r.Path
	}
	g.appendAudit(auditEntry{
		Direction: direction, Remote: remote, Local: local, Bytes: r.Bytes, SHA256: r.SHA256,
		Verified: r.Verified, Transform: s.Transform, Backend: s.Backend, ParamCrypt: s.ParamCrypt,
		ChunkSize: s.ChunkSize, FrameSize: s.FrameSize,
	})
}

// writeAttachmentAudit logs a clipboard image transfer. The attachment API
// carries no server hash, so the entry records the local content hash and
// leaves verified false. Backend is always http; attachments aren't chunked.
func (g *globalFlags) writeAttachmentAudit(direction, remote, localPath, transformName string, verified bool) {
	if g.auditLog == "" {
		return
	}
	_, paramCrypt := g.paramKeys()
	e := auditEntry{Direction: direction, Remote: remote, Local: localPath, Verified: verified,
		Transform: transformName, Backend: "http", ParamCrypt: paramCrypt}
	if data, err := g.local.ReadFile(localPath); err == nil {
		sum := sha256.Sum256(data)
		e.Bytes, e.SHA256 = int64(len(data)), hex.EncodeToString(sum[:])
	}
	g.appendAudit(e)
}

// appendLine appends data to name (creating it and any parent directories),
// checking the write. The path is confined to the working directory.
func (l *localFS) appendLine(name string, data []byte) error {
	if d := filepath.Dir(name); d != "." && d != "" {
		if err := l.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	f, err := l.openFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
