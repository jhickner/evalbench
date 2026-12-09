package main

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"
)

type SrcEntry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Binary bool   `json:"binary,omitempty"`
}

type SrcView struct {
	Path      string     `json:"path"`
	Dir       bool       `json:"dir,omitempty"`
	Missing   bool       `json:"missing,omitempty"`
	Size      int64      `json:"size"`
	Binary    bool       `json:"binary,omitempty"`
	Lines     int        `json:"lines,omitempty"`
	SHA256    string     `json:"sha256,omitempty"`
	Text      *string    `json:"text,omitempty"`
	Truncated bool       `json:"truncated,omitempty"`
	Hex       string     `json:"hex,omitempty"`
	Type      string     `json:"type,omitempty"`
	Files     []SrcEntry `json:"files,omitempty"`
}

func readHead(p string, n int64) ([]byte, int64, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	b, err := io.ReadAll(io.LimitReader(f, n))
	return b, info.Size(), err
}

func lineCount(b []byte) int {
	n := bytes.Count(b, []byte("\n"))
	if len(b) > 0 && b[len(b)-1] != '\n' {
		n++
	}
	return n
}

func srcStat(abs, rel string) SrcView {
	v := SrcView{Path: rel}
	info, err := os.Stat(abs)
	if err != nil {
		v.Missing = true
		return v
	}
	if info.IsDir() {
		v.Dir = true
		filepath.WalkDir(abs, func(q string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !d.Type().IsRegular() {
				return nil
			}
			b, size, err := readHead(q, 8000)
			if err != nil {
				return nil
			}
			r, _ := filepath.Rel(abs, q)
			if size > int64(len(b)) {
				b = b[:max(0, len(b)-3)]
			}
			v.Files = append(v.Files, SrcEntry{Path: filepath.ToSlash(r), Size: size, Binary: isBinary(b)})
			v.Size += size
			return nil
		})
		slices.SortFunc(v.Files, func(a, b SrcEntry) int { return strings.Compare(a.Path, b.Path) })
		return v
	}
	b, size, err := readHead(abs, 8<<20)
	if err != nil {
		v.Missing = true
		return v
	}
	v.Size = size
	v.Binary = isBinary(b)
	if !v.Binary {
		v.Lines = lineCount(b)
	}
	return v
}

func srcFile(abs, rel string, all bool) (*SrcView, error) {
	v := srcStat(abs, rel)
	if v.Missing || v.Dir {
		return &v, nil
	}
	b, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	v.SHA256 = shaHex(b)
	if v.Binary {
		v.Hex, v.Type = xxd(b[:min(len(b), 128)]), binaryType(b)
		return &v, nil
	}
	v.Lines = lineCount(b)
	if !all && len(b) > viewCap {
		b, v.Truncated = b[:viewCap], true
		for i := 0; i < 3 && !utf8.Valid(b); i++ {
			b = b[:len(b)-1]
		}
	}
	t := string(b)
	v.Text = &t
	return &v, nil
}

func srcRoutes(s *server, get func(string, func(*http.Request) (any, error))) {
	resolve := func(r *http.Request, rel string) (string, error) {
		sd, err := s.sdir(r)
		if err != nil {
			return "", err
		}
		if rel == "" {
			return "", fmt.Errorf("path is required")
		}
		return absPath(sd, rel), nil
	}
	get("/api/p/{p}/suites/{s}/src/stat", func(r *http.Request) (any, error) {
		out := []SrcView{}
		for _, rel := range r.URL.Query()["path"] {
			abs, err := resolve(r, rel)
			if err != nil {
				return nil, err
			}
			out = append(out, srcStat(abs, rel))
		}
		return out, nil
	})
	get("/api/p/{p}/suites/{s}/src/file", func(r *http.Request) (any, error) {
		rel := r.URL.Query().Get("path")
		abs, err := resolve(r, rel)
		if err != nil {
			return nil, err
		}
		return srcFile(abs, rel, r.URL.Query().Get("all") != "")
	})
	s.mux.HandleFunc("GET /api/p/{p}/suites/{s}/src/raw", func(w http.ResponseWriter, r *http.Request) {
		rel := r.URL.Query().Get("path")
		abs, err := resolve(r, rel)
		var b []byte
		if err == nil {
			b, err = os.ReadFile(abs)
		}
		if err != nil {
			writeJSON(w, nil, fmt.Errorf("%s: %w", rel, errNotFound))
			return
		}
		if isBinary(b) || r.URL.Query().Get("download") != "" {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(abs)))
		} else {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		}
		w.Write(b)
	})
}
