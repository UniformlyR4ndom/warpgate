package main

import (
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

type deleteRequest struct {
	Path string `json:"path"`
}

// handleUlDelete removes one file or empty directory below the upload root.
// It is registered only for the upload root, so the download root stays
// immutable unless the two are the same directory.
func (s *Server) handleUlDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req deleteRequest
	if _, err := s.decodeParams(r.Body, &req); err != nil {
		s.writeParamError(w, err)
		return
	}

	rel, err := rootRelPath(req.Path)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if rel == "." {
		http.Error(w, "path must name a file or directory below the upload root", http.StatusBadRequest)
		return
	}
	if s.cfg.UlFlat && strings.Contains(rel, string(filepath.Separator)) {
		http.Error(w, "subdirectories are disabled (-ul-flat)", http.StatusBadRequest)
		return
	}
	if s.reachesUlTmp(s.ulRoot, rel) {
		http.Error(w, errUlTmpPath, http.StatusForbidden)
		return
	}

	switch err = s.ulRoot.Remove(rel); {
	case err == nil:
		log.Printf("deleted %q", filepath.Join(s.absUlRoot, rel))
		w.WriteHeader(http.StatusNoContent)
	case os.IsNotExist(err):
		http.Error(w, "not found", http.StatusNotFound)
	case isPathEscape(err):
		http.Error(w, errSymlinkEscape, http.StatusForbidden)
	case errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.EEXIST):
		http.Error(w, "directory not empty", http.StatusConflict)
	default:
		log.Printf("delete %q: %v", rel, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}
