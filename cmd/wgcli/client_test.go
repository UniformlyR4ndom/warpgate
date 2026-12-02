package main

import (
	"crypto/tls"
	"flag"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func newTestFlagSet() (*flag.FlagSet, *globalFlags, *string) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	out := fs.String("o", "", "")
	return fs, g, out
}

func TestParseFlagsInterspersed(t *testing.T) {
	fs, g, out := newTestFlagSet()
	if err := parseFlags(fs, g, []string{"remote/file", "-o", "x.bin", "-insecure", "-url=http://h:1", "--", "-dash"}); err != nil {
		t.Fatal(err)
	}
	if *out != "x.bin" || !g.insecure || g.url != "http://h:1" {
		t.Errorf("flags: o=%q insecure=%v url=%q", *out, g.insecure, g.url)
	}
	if got := fs.Args(); !slices.Equal(got, []string{"remote/file", "-dash"}) {
		t.Errorf("positional args = %q", got)
	}
}

func TestParseFlagsEnvFallback(t *testing.T) {
	t.Setenv("WGCLI_URL", "http://env:2")
	t.Setenv("WGCLI_AUTH_KEY", "envkey")
	t.Setenv("WGCLI_PARAM_CRYPT", "true")

	fs, g, _ := newTestFlagSet()
	if err := parseFlags(fs, g, []string{"-url", "http://flag:3"}); err != nil {
		t.Fatal(err)
	}
	if g.url != "http://flag:3" || g.authKey != "envkey" || !g.paramCrypt {
		t.Errorf("got url=%q authKey=%q paramCrypt=%v", g.url, g.authKey, g.paramCrypt)
	}

	t.Setenv("WGCLI_INSECURE", "maybe")
	fs, g, _ = newTestFlagSet()
	if err := parseFlags(fs, g, nil); err == nil {
		t.Error("invalid WGCLI_INSECURE: expected error")
	}
}

func TestParseFlagsCertNeedsKey(t *testing.T) {
	fs, g, _ := newTestFlagSet()
	if err := parseFlags(fs, g, []string{"-cert", "c.pem"}); err == nil {
		t.Error("-cert without -cert-key: expected error")
	}
}

func TestBuildTransformArgsRandomKeys(t *testing.T) {
	a, err := buildTransformArgs("aes-ctr", "", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := buildTransformArgs("aes-ctr", "", "", "", "")
	if string(a) == string(b) {
		t.Errorf("random keys repeat: %s", a)
	}
	fixed, _ := buildTransformArgs("xor", "00ff", "", "", "")
	if string(fixed) != `{"key":"00ff"}` {
		t.Errorf("explicit key: %s", fixed)
	}
}

func TestClipMatches(t *testing.T) {
	n := clipNoteMeta{Title: "Login Findings", Attachments: []clipAttachmentMeta{{Caption: "Reset Page"}}}
	cases := []struct {
		q, scope string
		want     bool
	}{
		{"login", "all", true},
		{"login", "content", false},
		{"reset page", "content", true},
		{"reset page", "title", false},
		{"TOKEN", "all", true},
		{"missing", "all", false},
	}
	for _, c := range cases {
		if got := clipMatches(n, "session token here", c.q, c.scope); got != c.want {
			t.Errorf("clipMatches(%q, %s) = %v, want %v", c.q, c.scope, got, c.want)
		}
	}
}

func TestAttachCaptionFlags(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	var images []clipImage
	fs.Var(attachFlag{&images}, "attach", "")
	fs.Var(captionFlag{&images}, "caption", "")
	err := parseFlags(fs, g, []string{"-attach", "a.png", "text", "-caption", "first", "-attach", "b.png", "-attach", "c.png", "-caption", "third"})
	if err != nil {
		t.Fatal(err)
	}
	want := []clipImage{{"a.png", "first"}, {"b.png", ""}, {"c.png", "third"}}
	if !slices.Equal(images, want) || !slices.Equal(fs.Args(), []string{"text"}) {
		t.Errorf("images = %+v, args = %q", images, fs.Args())
	}
}

func TestHTTPClientRefusesRedirect(t *testing.T) {
	var leaked atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked.Store(true)
	}))
	defer other.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/capture", http.StatusTemporaryRedirect)
	}))
	defer origin.Close()

	g := &globalFlags{url: origin.URL, authK: strings.Repeat("ab", 32)}
	req, err := g.newRequest(http.MethodPost, "/api/files/list", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := g.httpClient().Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("redirect followed, want error")
	}
	if leaked.Load() {
		t.Error("request reached the redirect target")
	}
}

func TestTransferEnvDefaults(t *testing.T) {
	t.Setenv("WGCLI_BACKEND", "ws")
	t.Setenv("WGCLI_CHUNK_SIZE", "65536")
	newFS := func() (*flag.FlagSet, *globalFlags, *string, *int64) {
		fs := flag.NewFlagSet("test", flag.ContinueOnError)
		g := addGlobalFlags(fs)
		return fs, g, fs.String("backend", "http", ""), fs.Int64("chunk-size", 0, "")
	}

	fs, g, backend, chunk := newFS()
	if err := parseFlags(fs, g, nil); err != nil {
		t.Fatal(err)
	}
	if *backend != "ws" || *chunk != 65536 || !g.fromEnv["chunk-size"] {
		t.Errorf("from env: backend %q, chunk %d, fromEnv %v", *backend, *chunk, g.fromEnv)
	}

	fs, g, backend, _ = newFS()
	if err := parseFlags(fs, g, []string{"-backend", "http"}); err != nil {
		t.Fatal(err)
	}
	if *backend != "http" || g.fromEnv["backend"] {
		t.Errorf("explicit flag: backend %q, fromEnv %v", *backend, g.fromEnv)
	}

	t.Setenv("WGCLI_CHUNK_SIZE", "lots")
	fs, g, _, _ = newFS()
	if err := parseFlags(fs, g, nil); err == nil || !strings.Contains(err.Error(), "WGCLI_CHUNK_SIZE") {
		t.Errorf("invalid value: err = %v", err)
	}

	fs = flag.NewFlagSet("test", flag.ContinueOnError)
	g = addGlobalFlags(fs)
	if err := parseFlags(fs, g, nil); err != nil {
		t.Errorf("command without the flags: %v", err)
	}
}

func TestHTTPClientReusesConnections(t *testing.T) {
	var conns atomic.Int32
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	ts.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	ts.Start()
	defer ts.Close()

	g := &globalFlags{url: ts.URL}
	for i := 0; i < 5; i++ {
		resp, err := g.httpClient().Get(ts.URL)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		resp, err = g.client(false).Get(ts.URL)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	if n := conns.Load(); n != 1 {
		t.Errorf("10 sequential requests opened %d connections, want 1", n)
	}
}

func TestHTTP2Flag(t *testing.T) {
	ts := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	ts.EnableHTTP2 = true
	ts.StartTLS()
	defer ts.Close()

	for _, h2 := range []bool{false, true} {
		g := &globalFlags{url: ts.URL, http2: h2, tlsConfig: &tls.Config{InsecureSkipVerify: true}}
		resp, err := g.httpClient().Get(ts.URL)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if want := map[bool]int{false: 1, true: 2}[h2]; resp.ProtoMajor != want {
			t.Errorf("-http2=%v: got HTTP/%d, want HTTP/%d", h2, resp.ProtoMajor, want)
		}
		if len(g.tlsConfig.NextProtos) != 0 {
			t.Errorf("-http2=%v: shared TLS config got NextProtos %v, would break the WS dialer", h2, g.tlsConfig.NextProtos)
		}
	}

	h1 := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer h1.Close()
	g := &globalFlags{url: h1.URL, http2: true, tlsConfig: &tls.Config{InsecureSkipVerify: true}}
	if resp, err := g.httpClient().Get(h1.URL); err == nil {
		resp.Body.Close()
		t.Errorf("-http2 against an HTTP/1.1-only server succeeded with HTTP/%d", resp.ProtoMajor)
	}

	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	g = addGlobalFlags(fs)
	t.Setenv("WGCLI_NO_ROOT", "1")
	if err := parseFlags(fs, g, []string{"-http2", "-url", "http://localhost:8080"}); err == nil {
		t.Error("-http2 with an http URL was accepted")
	}
}

func TestDialWSReportsHandshakeStatus(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "denied by policy", http.StatusForbidden)
	}))
	defer ts.Close()

	g := &globalFlags{url: ts.URL, authK: strings.Repeat("ab", 32)}
	_, err := g.dialWS("/api/files/ws/download")
	if err == nil || !strings.Contains(err.Error(), "HTTP 403 Forbidden") {
		t.Fatalf("got %v, want the handshake's HTTP status", err)
	}
}
