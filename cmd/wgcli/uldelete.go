package main

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"net/http"
	"strings"
)

func runUlDelete(args []string) error {
	fs := flag.NewFlagSet("ul-delete", flag.ContinueOnError)
	g := addGlobalFlags(fs)
	if err := parseFlags(fs, g, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: wgcli ul-delete [flags] <upload-path>")
	}
	target := fs.Arg(0)

	body, err := g.encodeBody(map[string]string{"path": target})
	if err != nil {
		return err
	}
	req, err := g.newRequest(http.MethodPost, "/api/ul/delete", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := g.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(respBody)))
	}
	g.report(map[string]any{"path": target}, "deleted %s", target)
	return nil
}
