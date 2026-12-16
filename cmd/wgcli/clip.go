package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/UniformlyR4ndom/warpgate/internal/transform"
)

// clipSourceCLI marks notes created by wgcli.
const clipSourceCLI = "cli"

// clipAttachmentMeta mirrors the server's AttachmentMeta (db.go).
type clipAttachmentMeta struct {
	ID      int64  `json:"id"`
	Mime    string `json:"mime"`
	Size    int64  `json:"size"`
	Caption string `json:"caption,omitempty"`
	SHA256  string `json:"sha256,omitempty"`
}

// clipNoteMeta mirrors the server's NoteMeta (db.go).
type clipNoteMeta struct {
	ID          int64                `json:"id"`
	TS          int64                `json:"ts"`
	Title       string               `json:"title"`
	Source      string               `json:"source,omitempty"`
	Data        string               `json:"data"`
	Attachments []clipAttachmentMeta `json:"attachments"`
}

type clipStateResponse struct {
	Rev     int64          `json:"rev"`
	Changed []clipNoteMeta `json:"changed"`
	Ids     []int64        `json:"ids"`
	Reset   bool           `json:"reset"`
}

// clipStateError carries the HTTP status of a non-200 clip/state response, so
// the long-poll loop can tell a proxy cutting a held request from a real error.
type clipStateError struct {
	code   int
	status string
	body   string
}

func (e *clipStateError) Error() string { return fmt.Sprintf("%s: %s", e.status, e.body) }

// fetchClipState pulls the notes changed after revision since (0: all); with
// wait the server holds the request until a change, bounded by ctx.
func fetchClipState(ctx context.Context, g *globalFlags, since int64, wait bool) (*clipStateResponse, error) {
	path := "/api/clip/state?since=" + strconv.FormatInt(since, 10)
	if _, enabled := g.paramKeys(); enabled {
		path += "&e=1"
	}
	if wait {
		path += "&wait"
	}
	req, err := g.newRequest(http.MethodGet, path, nil)
	if err != nil {
		return nil, err
	}
	req = req.WithContext(ctx)
	resp, err := g.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &clipStateError{resp.StatusCode, resp.Status, strings.TrimSpace(string(body))}
	}
	var state clipStateResponse
	if err := g.decodeJSON(body, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

func postClipNew(g *globalFlags, title string, data []byte) (id, ts int64, err error) {
	body, err := g.encodeBody(struct {
		Title  string `json:"title,omitempty"`
		Data   string `json:"data"`
		Source string `json:"source"`
	}{title, base64.StdEncoding.EncodeToString(data), clipSourceCLI})
	if err != nil {
		return 0, 0, err
	}

	req, err := g.newRequest(http.MethodPost, "/api/clip/new", bytes.NewReader(body))
	if err != nil {
		return 0, 0, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := g.httpClient().Do(req)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()

	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		return 0, 0, fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(respBody)))
	}
	var result struct {
		ID int64 `json:"id"`
		TS int64 `json:"ts"`
	}
	if err := g.decodeJSON(respBody, &result); err != nil {
		return 0, 0, err
	}
	return result.ID, result.TS, nil
}

// postClipEdit leaves the note's title unchanged when title is nil.
func postClipEdit(g *globalFlags, id int64, title *string, data []byte) error {
	return sendClipJSON(g, http.MethodPost, "/api/clip/edit", struct {
		ID    int64   `json:"id"`
		Title *string `json:"title,omitempty"`
		Data  string  `json:"data"`
	}{id, title, base64.StdEncoding.EncodeToString(data)})
}

func deleteClip(g *globalFlags, id int64) error {
	return sendClipJSON(g, http.MethodDelete, "/api/clip/delete", struct {
		ID int64 `json:"id"`
	}{id})
}

// sendClipJSON sends v as the JSON body of a clipboard request answered with
// 204 No Content.
func sendClipJSON(g *globalFlags, method, path string, v any) error {
	body, err := g.encodeBody(v)
	if err != nil {
		return err
	}
	req, err := g.newRequest(method, path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := g.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent {
		errBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(errBody)))
	}
	return nil
}

// clipTextArg resolves a note's content either from -f <file> or from the
// positional argument at argIndex.
func clipTextArg(g *globalFlags, fs *flag.FlagSet, file string, argIndex int) ([]byte, error) {
	if file != "" {
		return g.local.ReadFile(file)
	}
	if fs.NArg() <= argIndex {
		return nil, fmt.Errorf("provide note text as an argument or use -f <file>")
	}
	return []byte(fs.Arg(argIndex)), nil
}

// clipNoteOut is a note as printed by clip list/get: text decoded, newest
// first.
type clipNoteOut struct {
	ID          int64                `json:"id"`
	TS          int64                `json:"ts"`
	Title       string               `json:"title"`
	Source      string               `json:"source,omitempty"`
	Text        *string              `json:"text,omitempty"`
	Chars       *int                 `json:"chars,omitempty"`
	Attachments []clipAttachmentMeta `json:"attachments"`
}

type clipListOut struct {
	Rev   int64         `json:"rev"`
	Reset bool          `json:"reset,omitempty"`
	IDs   *[]int64      `json:"ids,omitempty"`
	Notes []clipNoteOut `json:"notes"`
}

// clipMatches reports whether q occurs case-insensitively in the note's
// title (scope all/title) or text and image captions (scope all/content).
func clipMatches(n clipNoteMeta, text, q, scope string) bool {
	q = strings.ToLower(q)
	has := func(s string) bool { return strings.Contains(strings.ToLower(s), q) }
	if scope != "content" && has(n.Title) {
		return true
	}
	if scope == "title" {
		return false
	}
	if has(text) {
		return true
	}
	for _, a := range n.Attachments {
		if has(a.Caption) {
			return true
		}
	}
	return false
}

func printClipNotes(g *globalFlags, state *clipStateResponse, notes []clipNoteMeta, brief bool) error {
	out := clipListOut{Rev: state.Rev, Reset: state.Reset, Notes: []clipNoteOut{}}
	if state.Ids != nil {
		out.IDs = &state.Ids
	}
	for _, n := range notes {
		data, err := base64.StdEncoding.DecodeString(n.Data)
		if err != nil {
			return fmt.Errorf("decoding note %d: %w", n.ID, err)
		}
		text := string(data)
		o := clipNoteOut{ID: n.ID, TS: n.TS, Title: n.Title, Source: n.Source, Attachments: n.Attachments}
		if brief {
			chars := utf8.RuneCountInString(text)
			o.Chars = &chars
		} else {
			o.Text = &text
		}
		out.Notes = append(out.Notes, o)
	}
	if g.json {
		printJSON(out)
		return nil
	}
	for _, n := range out.Notes {
		head := fmt.Sprintf("[%d] %s", n.ID, time.Unix(n.TS, 0).Format(time.RFC3339))
		if n.Source != "" {
			head += " [" + n.Source + "]"
		}
		if n.Title != "" {
			head += " " + n.Title
		}
		if brief {
			fmt.Printf("%s (%d chars, %d image(s))\n", head, *n.Chars, len(n.Attachments))
			continue
		}
		if len(n.Attachments) > 0 {
			head += fmt.Sprintf(" (%d image(s): ", len(n.Attachments))
			for i, a := range n.Attachments {
				if i > 0 {
					head += ", "
				}
				head += fmt.Sprintf("#%d %s %dB", a.ID, a.Mime, a.Size)
				if a.Caption != "" {
					head += fmt.Sprintf(" %q", a.Caption)
				}
			}
			head += ")"
		}
		fmt.Printf("%s\n%s\n\n", head, *n.Text)
	}
	if state.Reset {
		fmt.Fprintln(os.Stderr, "reset: -since was ahead of the server (new database?); showing all notes")
	}
	fmt.Fprintf(os.Stderr, "rev %d\n", state.Rev)
	return nil
}

func runClipList(args []string) error {
	fs := flag.NewFlagSet("clip list", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	since := fs.Int64("since", 0, "only notes created or edited after this revision (as printed by a previous list)")
	limit := fs.Int("limit", 0, "only the newest n notes (0 = all)")
	search := fs.String("search", "", "case-insensitive substring to match")
	scope := fs.String("scope", "all", "where -search looks: all|title|content (content includes image captions)")
	brief := fs.Bool("brief", false, "one line per note, without the text")
	if err := parseFlags(fs, g, args); err != nil {
		return err
	}
	if *scope != "all" && *scope != "title" && *scope != "content" {
		return fmt.Errorf("-scope must be all, title or content")
	}

	state, err := fetchClipState(context.Background(), g, *since, false)
	if err != nil {
		return err
	}
	notes := make([]clipNoteMeta, 0, len(state.Changed))
	for _, n := range state.Changed {
		if *search != "" {
			data, err := base64.StdEncoding.DecodeString(n.Data)
			if err != nil {
				return fmt.Errorf("decoding note %d: %w", n.ID, err)
			}
			if !clipMatches(n, string(data), *search, *scope) {
				continue
			}
		}
		notes = append(notes, n)
	}
	slices.SortFunc(notes, func(a, b clipNoteMeta) int {
		return cmp.Or(cmp.Compare(b.TS, a.TS), cmp.Compare(b.ID, a.ID))
	})
	if *limit > 0 && len(notes) > *limit {
		notes = notes[:*limit]
	}
	return printClipNotes(g, state, notes, *brief)
}

func runClipGet(args []string) error {
	fs := flag.NewFlagSet("clip get", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	brief := fs.Bool("brief", false, "one line per note, without the text")
	raw := fs.Bool("raw", false, "print only the note's text, unchanged (one id; ignores -json)")
	if err := parseFlags(fs, g, args); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: wgcli clip get [flags] <id> [<id>...]")
	}
	if *raw && fs.NArg() != 1 {
		return fmt.Errorf("-raw takes exactly one note id")
	}
	state, err := fetchClipState(context.Background(), g, 0, false)
	if err != nil {
		return err
	}
	byID := map[int64]clipNoteMeta{}
	for _, n := range state.Changed {
		byID[n.ID] = n
	}
	var notes []clipNoteMeta
	for _, arg := range fs.Args() {
		id, err := strconv.ParseInt(arg, 10, 64)
		if err != nil {
			return fmt.Errorf("invalid note id %q: %w", arg, err)
		}
		n, ok := byID[id]
		if !ok {
			return fmt.Errorf("note %d not found", id)
		}
		notes = append(notes, n)
	}
	if *raw {
		data, err := base64.StdEncoding.DecodeString(notes[0].Data)
		if err != nil {
			return fmt.Errorf("decoding note %d: %w", notes[0].ID, err)
		}
		_, err = os.Stdout.Write(data)
		return err
	}
	state.Ids = nil
	return printClipNotes(g, state, notes, *brief)
}

// clipImage is one -attach of clip new, with the -caption that followed it.
type clipImage struct{ path, caption string }

type attachFlag struct{ list *[]clipImage }

func (f attachFlag) String() string { return "" }
func (f attachFlag) Set(v string) error {
	*f.list = append(*f.list, clipImage{path: v})
	return nil
}

type captionFlag struct{ list *[]clipImage }

func (f captionFlag) String() string { return "" }
func (f captionFlag) Set(v string) error {
	if len(*f.list) == 0 {
		return fmt.Errorf("-caption must follow an -attach")
	}
	(*f.list)[len(*f.list)-1].caption = v
	return nil
}

// clipNoteFlags holds the note-content flags shared by "clip new" and
// "clip ask".
type clipNoteFlags struct {
	file          *string
	title         *string
	images        *[]clipImage
	transformName *string
	key, iv       *string
}

func addClipNoteFlags(fs *flag.FlagSet) *clipNoteFlags {
	images := new([]clipImage)
	nf := &clipNoteFlags{
		file:          fs.String("f", "", "read note content from this file instead of the positional argument"),
		title:         fs.String("title", "", "note title (optional)"),
		images:        images,
		transformName: fs.String("transform", "id", "transform to disguise the image bytes with"),
		key:           fs.String("key", "", "transform key (hex), where applicable; random if omitted"),
		iv:            fs.String("iv", "", "transform IV (hex), for aes-ctr; random if omitted"),
	}
	fs.Var(attachFlag{images}, "attach", "image file to attach (repeatable); with at least one, the text is optional")
	fs.Var(captionFlag{images}, "caption", "caption of the preceding -attach")
	return nf
}

// clipNoteResult is what createClipNote produced: the new note's id and
// server time, the revision just before it (so a wait from there can't miss
// a reply), and the attached images.
type clipNoteResult struct {
	id, ts int64
	before int64
	atts   []clipAttachmentMeta
}

// createClipNote validates the note-content flags, posts the note and any
// images, and reports where to wait for a reply.
func createClipNote(g *globalFlags, fs *flag.FlagSet, nf *clipNoteFlags) (clipNoteResult, error) {
	var res clipNoteResult
	images := *nf.images
	var data []byte
	if len(images) == 0 || *nf.file != "" || fs.NArg() > 0 {
		var err error
		if data, err = clipTextArg(g, fs, *nf.file, 0); err != nil {
			return res, err
		}
	}
	for _, img := range images {
		if mimeForExt(img.path) == "application/octet-stream" {
			return res, fmt.Errorf("%s: unsupported image type (png, jpg, gif, webp, bmp)", img.path)
		}
		if _, err := g.local.Stat(img.path); err != nil {
			return res, err
		}
	}
	var t transform.Transformer
	var targs json.RawMessage
	if len(images) > 0 {
		var err error
		if targs, err = buildTransformArgs(*nf.transformName, *nf.key, *nf.iv, "", "attachment"); err != nil {
			return res, err
		}
		if t, err = transform.New(*nf.transformName, targs); err != nil {
			return res, err
		}
	}

	before, err := fetchClipState(context.Background(), g, 0, false)
	if err != nil {
		return res, err
	}
	res.before = before.Rev
	if res.id, res.ts, err = postClipNew(g, *nf.title, data); err != nil {
		return res, err
	}
	res.atts = []clipAttachmentMeta{}
	for _, img := range images {
		meta, verified, err := postClipAttachment(g, res.id, img.path, img.caption, *nf.transformName, targs, t)
		if err != nil {
			return res, fmt.Errorf("note %d created with %d of %d image(s); attaching %s failed: %w", res.id, len(res.atts), len(images), img.path, err)
		}
		g.writeAttachmentAudit("upload", fmt.Sprintf("attachment %d (note %d)", meta.ID, res.id), img.path, *nf.transformName, verified)
		res.atts = append(res.atts, meta)
	}
	return res, nil
}

func runClipNew(args []string) error {
	fs := flag.NewFlagSet("clip new", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	nf := addClipNoteFlags(fs)
	if err := parseFlags(fs, g, args); err != nil {
		return err
	}
	res, err := createClipNote(g, fs, nf)
	if err != nil {
		return err
	}
	msg := fmt.Sprintf("created note %d at %s", res.id, time.Unix(res.ts, 0).Format(time.RFC3339))
	if len(res.atts) > 0 {
		msg += fmt.Sprintf(" with %d image(s)", len(res.atts))
	}
	msg += fmt.Sprintf("; replies: clip wait -since %d, files: wait-file -since %d", res.before, res.ts)
	g.report(map[string]any{"id": res.id, "ts": res.ts, "since": res.before, "attachments": res.atts}, "%s", msg)
	return nil
}

func runClipAsk(args []string) error {
	fs := flag.NewFlagSet("clip ask", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	nf := addClipNoteFlags(fs)
	timeout := durationFlag(fs, "timeout", 2*time.Minute, "give up waiting after this long, exit status 2 (0 = wait indefinitely)")
	search := fs.String("search", "", "treat only notes containing this as the reply (case-insensitive)")
	scope := fs.String("scope", "all", "where -search looks: all|title|content (content includes image captions)")
	anySource := fs.Bool("any-source", false, "also treat wgcli's own notes (source cli) as a reply")
	replyOut := fs.String("reply-out", "", "on a reply, also write its text to this local file (the newest match if several)")
	noLongPoll := addLongPollFlag(fs)
	if err := parseFlags(fs, g, args); err != nil {
		return err
	}
	if *scope != "all" && *scope != "title" && *scope != "content" {
		return fmt.Errorf("-scope must be all, title or content")
	}
	res, err := createClipNote(g, fs, nf)
	if err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "wgcli: posted note %d; waiting for a reply (timeout %s)...\n", res.id, time.Duration(*timeout))
	found, last, rev, err := pollClipReply(g, res.before, time.Duration(*timeout), *search, *scope, *anySource, *noLongPoll)
	if errors.Is(err, errWaitTimeout) {
		if last != nil {
			last.Reset = false
			_ = printClipNotes(g, last, nil, false)
		}
		return fmt.Errorf("%w after %s; note %d is posted — wait for the reply with: clip wait -since %d", errWaitTimeout, time.Duration(*timeout), res.id, rev)
	}
	if err != nil {
		return err
	}
	slices.SortFunc(found, func(a, b clipNoteMeta) int {
		return cmp.Or(cmp.Compare(b.TS, a.TS), cmp.Compare(b.ID, a.ID))
	})
	if *replyOut != "" && len(found) > 0 {
		if err := writeReplyFile(g, *replyOut, found[0]); err != nil {
			return err
		}
	}
	return printClipNotes(g, last, found, false)
}

// writeReplyFile writes a reply note's decoded text to a local file, within
// the working directory.
func writeReplyFile(g *globalFlags, name string, note clipNoteMeta) error {
	data, err := base64.StdEncoding.DecodeString(note.Data)
	if err != nil {
		return fmt.Errorf("decoding note %d: %w", note.ID, err)
	}
	if d := filepath.Dir(name); d != "." {
		if err := g.local.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	f, err := g.local.CreateOutput(name)
	if err != nil {
		return err
	}
	defer f.Discard()
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Commit()
}

func runClipEdit(args []string) error {
	fs := flag.NewFlagSet("clip edit", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	file := fs.String("f", "", "read note content from this file instead of the positional argument")
	titleFlag := fs.String("title", "", "new note title; empty clears it, omitting the flag keeps the current one")
	if err := parseFlags(fs, g, args); err != nil {
		return err
	}

	var title *string
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "title" {
			title = titleFlag
		}
	})

	if fs.NArg() < 1 {
		return fmt.Errorf("usage: wgcli clip edit [flags] <id> [text]")
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil {
		return fmt.Errorf("invalid note id %q: %w", fs.Arg(0), err)
	}
	data, err := clipTextArg(g, fs, *file, 1)
	if err != nil {
		return err
	}

	if err := postClipEdit(g, id, title, data); err != nil {
		return err
	}
	g.report(map[string]any{"id": id}, "updated note %d", id)
	return nil
}

func runClipDelete(args []string) error {
	fs := flag.NewFlagSet("clip delete", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	if err := parseFlags(fs, g, args); err != nil {
		return err
	}

	if fs.NArg() < 1 {
		return fmt.Errorf("usage: wgcli clip delete [flags] <id>")
	}
	id, err := strconv.ParseInt(fs.Arg(0), 10, 64)
	if err != nil {
		return fmt.Errorf("invalid note id %q: %w", fs.Arg(0), err)
	}

	if err := deleteClip(g, id); err != nil {
		return err
	}
	g.report(map[string]any{"id": id}, "deleted note %d", id)
	return nil
}

func runClip(args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: wgcli clip <list|get|new|ask|ask-file|edit|delete|attach|get-attachment|delete-attachment|caption|wait> [flags] [args...]")
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		return runClipList(rest)
	case "get":
		return runClipGet(rest)
	case "new":
		return runClipNew(rest)
	case "ask":
		return runClipAsk(rest)
	case "ask-file":
		return runClipAskFile(rest)
	case "edit":
		return runClipEdit(rest)
	case "delete":
		return runClipDelete(rest)
	case "attach":
		return runClipAttach(rest)
	case "get-attachment":
		return runClipGetAttachment(rest)
	case "delete-attachment":
		return runClipDeleteAttachment(rest)
	case "caption":
		return runClipCaption(rest)
	case "wait":
		return runClipWait(rest)
	default:
		return fmt.Errorf("unknown clip subcommand %q", sub)
	}
}
