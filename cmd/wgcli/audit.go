package main

import (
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

// writeAudit appends one JSON line describing a transferred file to the audit
// log, if -audit-log is set. A failure is reported but doesn't fail the
// already-completed transfer. For a download, remote is the server path and
// local the saved file; for an upload they are the stored name and the local
// source.
func (g *globalFlags) writeAudit(direction string, r fileResult, s xferSettings) {
	if g.auditLog == "" {
		return
	}
	remote, local := r.Path, r.Out
	if direction == "upload" {
		remote, local = r.Name, r.Path
	}
	line, err := json.Marshal(auditEntry{
		Time: time.Now().Format(time.RFC3339), Direction: direction, URL: g.url,
		Remote: remote, Local: local, Bytes: r.Bytes, SHA256: r.SHA256, Verified: r.Verified,
		Transform: s.Transform, Backend: s.Backend, ParamCrypt: s.ParamCrypt,
		ChunkSize: s.ChunkSize, FrameSize: s.FrameSize,
	})
	if err == nil {
		err = g.local.appendLine(g.auditLog, append(line, '\n'))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "wgcli: audit log write failed: %v\n", err)
	}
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
