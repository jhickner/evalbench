package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	killGrace   = 10 * time.Second
	logBudget   = 8 << 20
	traceBudget = 32 << 20
	checkLimit  = 300
)

type FileEntry struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256,omitempty"`
	Mode   uint32 `json:"mode,omitempty"`
	Binary bool   `json:"binary,omitempty"`
	Link   string `json:"link,omitempty"`
	data   []byte
}

type Attachment struct {
	Kind  string      `json:"kind"`
	Files []FileEntry `json:"files"`
}

func (e FileEntry) hasData() bool {
	return e.SHA256 != "" && slices.Contains([]string{"starter", "added", "modified", "unchanged", "log", "truncated"}, e.Status)
}

func absPath(dir, p string) string {
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(dir, p)
}

func shaHex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func isBinary(b []byte) bool {
	return bytes.IndexByte(b[:min(len(b), 8000)], 0) >= 0 || !utf8.Valid(b)
}

func newEntry(rel string, b []byte, mode fs.FileMode, status string) FileEntry {
	return FileEntry{Path: rel, Status: status, Size: int64(len(b)), SHA256: shaHex(b), Mode: uint32(mode.Perm()), Binary: isBinary(b), data: b}
}

func treeHash(p string) string {
	var parts []any
	err := filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		b, err := os.ReadFile(q)
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(p, q)
		parts = append(parts, []any{filepath.ToSlash(rel), shaHex(b), info.Mode().Perm()&0o111 != 0})
		return nil
	})
	if err != nil {
		return "missing:" + filepath.Base(p)
	}
	return hashJSON(parts)
}

func usedVars(p string, vars map[string]string) map[string]string {
	out := map[string]string{}
	filepath.WalkDir(p, func(q string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(q)
		if err != nil {
			return err
		}
		for _, m := range varRe.FindAllStringSubmatch(string(b), -1) {
			if v, ok := vars[m[1]]; ok {
				out[m[1]] = v
			}
		}
		return nil
	})
	return out
}

func mergeWorkdir(t, c *Workdir) *Workdir {
	if t == nil && c == nil {
		return nil
	}
	var w Workdir
	if t != nil {
		w = *t
	}
	if c != nil {
		w.Starter = append(slices.Clone(w.Starter), c.Starter...)
		if c.Setup != nil {
			w.Setup = c.Setup
		}
		w.Reference = append(slices.Clone(w.Reference), c.Reference...)
		if c.Artifacts != nil {
			w.Artifacts = c.Artifacts
		}
		if c.Ignore != nil {
			w.Ignore = c.Ignore
		}
		if c.Limits != nil {
			w.Limits = c.Limits
		}
	}
	return &w
}

func resolveWork(suiteDir string, w *Workdir, vars map[string]string) (*RWork, string, error) {
	rw := &RWork{Limits: Limits{FileKB: 1024, TotalMB: 20, Files: 2000}}
	if l := w.Limits; l != nil {
		if l.FileKB > 0 {
			rw.Limits.FileKB = l.FileKB
		}
		if l.TotalMB > 0 {
			rw.Limits.TotalMB = l.TotalMB
		}
		if l.Files > 0 {
			rw.Limits.Files = l.Files
		}
	}
	files := func(in []FileMap) ([]FileMap, []any, error) {
		var out []FileMap
		var hs []any
		for _, f := range in {
			from, to := render(f.From, vars), render(f.To, vars)
			if from == "" {
				return nil, nil, fmt.Errorf("file entry needs from")
			}
			if to == "" {
				to = filepath.Base(from)
			}
			if !filepath.IsLocal(to) {
				return nil, nil, fmt.Errorf("%s: to must be a relative path inside the workdir", to)
			}
			abs := absPath(suiteDir, from)
			out = append(out, FileMap{From: abs, To: filepath.ToSlash(filepath.Clean(to)), Render: f.Render})
			h := []any{from, to, f.Render, treeHash(abs)}
			if f.Render {
				h = append(h, usedVars(abs, vars))
			}
			hs = append(hs, h)
		}
		return out, hs, nil
	}
	var err error
	var sh []any
	if rw.Starter, sh, err = files(w.Starter); err != nil {
		return nil, "", err
	}
	if rw.Reference, _, err = files(w.Reference); err != nil {
		return nil, "", err
	}
	var setup []any
	if s := w.Setup; s != nil {
		run := render(s.Run, vars)
		args, err := scriptArgs(suiteDir, run)
		if err != nil {
			return nil, "", fmt.Errorf("setup: %w", err)
		}
		rw.Setup = &RSetup{Args: args, Timeout: s.Timeout}
		if rw.Setup.Timeout <= 0 {
			rw.Setup.Timeout = checkLimit
		}
		setup = []any{run, fileHashes(suiteDir, args)}
		for _, in := range s.Inputs {
			in = render(in, vars)
			setup = append(setup, in, treeHash(absPath(suiteDir, in)))
		}
	}
	for _, a := range w.Artifacts {
		rw.Artifacts = append(rw.Artifacts, render(a, vars))
	}
	for _, a := range w.Ignore {
		rw.Ignore = append(rw.Ignore, render(a, vars))
	}
	parts := []any{sh, rw.Artifacts, rw.Ignore, rw.Limits}
	if setup != nil {
		parts = append(parts, setup)
	}
	return rw, hashJSON(parts), nil
}

func globMatch(pattern, name string) bool {
	return matchSegs(strings.Split(pattern, "/"), strings.Split(name, "/"))
}

func matchSegs(p, n []string) bool {
	for len(p) > 0 {
		if p[0] == "**" {
			for i := 0; i <= len(n); i++ {
				if matchSegs(p[1:], n[i:]) {
					return true
				}
			}
			return false
		}
		if len(n) == 0 {
			return false
		}
		if ok, _ := path.Match(p[0], n[0]); !ok {
			return false
		}
		p, n = p[1:], n[1:]
	}
	return len(n) == 0
}

func anyGlob(patterns []string, name string) bool {
	return slices.ContainsFunc(patterns, func(p string) bool { return globMatch(p, name) })
}

func writeFile(p string, b []byte, mode fs.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	os.Remove(p)
	return os.WriteFile(p, b, mode)
}

func materialize(dst string, files []FileMap, vars map[string]string) ([]FileEntry, error) {
	byPath := map[string]FileEntry{}
	one := func(src, rel string, rend bool) error {
		info, err := os.Lstat(src)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		b, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		if rend {
			b = []byte(render(string(b), vars))
		}
		mode := info.Mode().Perm() | 0o200
		if err := writeFile(filepath.Join(dst, filepath.FromSlash(rel)), b, mode); err != nil {
			return err
		}
		byPath[rel] = newEntry(rel, b, mode, "starter")
		return nil
	}
	for _, f := range files {
		info, err := os.Stat(f.From)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			if err := one(f.From, f.To, f.Render); err != nil {
				return nil, err
			}
			continue
		}
		err = filepath.WalkDir(f.From, func(q string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(f.From, q)
			return one(q, path.Join(f.To, filepath.ToSlash(rel)), f.Render)
		})
		if err != nil {
			return nil, err
		}
	}
	return slices.SortedFunc(maps.Values(byPath), func(a, b FileEntry) int { return strings.Compare(a.Path, b.Path) }), nil
}

func prepareWork(ctx context.Context, work, home, logPath string, c *RCase, passEnv []string) ([]FileEntry, error) {
	starter, err := materialize(work, c.Work.Starter, c.Vars)
	if err != nil || c.Work.Setup == nil {
		return starter, err
	}
	s := c.Work.Setup
	for _, d := range []string{work, filepath.Join(home, "tmp"), filepath.Dir(logPath)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	vars := map[string]string{"HOME": home, "TMPDIR": filepath.Join(home, "tmp"), "EVALBENCH_WORKDIR": work, "EVALBENCH_SUITE_DIR": c.Dir,
		"EVALBENCH_TEST": c.Test, "EVALBENCH_CASE_ID": c.ID}
	for k, v := range c.Vars {
		vars["EVALBENCH_VAR_"+varName.ReplaceAllString(strings.ToUpper(k), "_")] = v
	}
	log, err := os.Create(logPath)
	if err != nil {
		return nil, err
	}
	cmd := command(s.Args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = work, cleanEnv(passEnv, vars), log, log
	timedOut, werr := runGroup(ctx, cmd, time.Duration(s.Timeout)*time.Second)
	log.Close()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if timedOut || werr != nil {
		why := fmt.Sprintf("timed out after %ds", s.Timeout)
		if !timedOut {
			why = werr.Error()
		}
		return nil, fmt.Errorf("%s: %s: %s", strings.Join(s.Args, " "), why, trunc(strings.TrimSpace(tailText(readTail(logPath, 4096), 800)), 800))
	}
	byPath := map[string]FileEntry{}
	for _, e := range starter {
		byPath[e.Path] = e
	}
	err = filepath.WalkDir(work, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == work {
			return err
		}
		rel, _ := filepath.Rel(work, p)
		rel = filepath.ToSlash(rel)
		if anyGlob(c.Work.Ignore, rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		b, err := readNoFollow(p, 1<<30)
		if err != nil {
			return err
		}
		byPath[rel] = newEntry(rel, b, info.Mode().Perm(), "starter")
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("setup: reading the workdir: %w", err)
	}
	return slices.SortedFunc(maps.Values(byPath), func(a, b FileEntry) int { return strings.Compare(a.Path, b.Path) }), nil
}

func capture(dir string, starter []FileEntry, w *RWork) ([]FileEntry, bool) {
	base := map[string]FileEntry{}
	for _, s := range starter {
		base[s.Path] = s
	}
	selected := func(rel, status string) bool {
		if anyGlob(w.Ignore, rel) {
			return false
		}
		if len(w.Artifacts) > 0 {
			return anyGlob(w.Artifacts, rel)
		}
		return status != "unchanged"
	}
	maxFile, maxTotal := int64(w.Limits.FileKB)<<10, int64(w.Limits.TotalMB)<<20
	var out []FileEntry
	var total int64
	count, limited := 0, false
	seen := map[string]bool{}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || p == dir || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		seen[rel] = true
		switch t := d.Type(); {
		case t&fs.ModeSymlink != 0:
			if !selected(rel, "symlink") {
				return nil
			}
			link, _ := os.Readlink(p)
			out = append(out, FileEntry{Path: rel, Status: "symlink", Link: link})
		case t.IsRegular():
			info, err := d.Info()
			if err != nil {
				return nil
			}
			prev, had := base[rel]
			status := "added"
			if had {
				status = "modified"
			}
			if info.Size() > maxFile {
				if selected(rel, status) {
					out = append(out, FileEntry{Path: rel, Status: "too_large", Size: info.Size(), Mode: uint32(info.Mode().Perm())})
					limited = true
				}
				return nil
			}
			b, err := readNoFollow(p, maxFile)
			if err != nil {
				return nil
			}
			e := newEntry(rel, b, info.Mode(), status)
			if had && prev.SHA256 == e.SHA256 {
				e.Status = "unchanged"
			}
			if !selected(rel, e.Status) {
				return nil
			}
			count++
			if count > w.Limits.Files || total+e.Size > maxTotal {
				out = append(out, FileEntry{Path: rel, Status: "skipped", Size: e.Size, Mode: e.Mode})
				limited = true
				return nil
			}
			total += e.Size
			out = append(out, e)
		}
		return nil
	})
	for _, s := range starter {
		if !seen[s.Path] && !anyGlob(w.Ignore, s.Path) && (len(w.Artifacts) == 0 || anyGlob(w.Artifacts, s.Path)) {
			out = append(out, FileEntry{Path: s.Path, Status: "deleted"})
		}
	}
	slices.SortFunc(out, func(a, b FileEntry) int { return strings.Compare(a.Path, b.Path) })
	return out, limited
}

func captureGlobs(dir string, patterns []string, maxFile int64) []FileEntry {
	var out []FileEntry
	if len(patterns) == 0 {
		return nil
	}
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if !anyGlob(patterns, rel) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if info.Size() > maxFile {
			out = append(out, FileEntry{Path: rel, Status: "too_large", Size: info.Size()})
			return nil
		}
		if b, err := readNoFollow(p, maxFile); err == nil {
			out = append(out, newEntry(rel, b, info.Mode(), "added"))
		}
		return nil
	})
	return out
}

func captureLogs(dir string, budget int64, skip string) []FileEntry {
	var out []FileEntry
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		if rel == skip {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if budget <= 0 {
			out = append(out, FileEntry{Path: rel, Status: "skipped", Size: info.Size()})
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		status := "log"
		if int64(len(b)) > budget {
			b, status = b[int64(len(b))-budget:], "truncated"
		}
		budget -= int64(len(b))
		e := newEntry(rel, b, info.Mode(), status)
		e.Size = info.Size()
		out = append(out, e)
		return nil
	})
	return out
}

func traceName(dir, name string) string {
	if name == "" || filepath.IsAbs(name) {
		return ""
	}
	rel := filepath.Clean(filepath.FromSlash(name))
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	if info, err := os.Lstat(filepath.Join(dir, rel)); err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return filepath.ToSlash(rel)
}

func captureTrace(dir, rel string, budget int64) (FileEntry, bool) {
	if rel == "" {
		return FileEntry{}, false
	}
	p := filepath.Join(dir, filepath.FromSlash(rel))
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() {
		return FileEntry{}, false
	}
	b, err := readNoFollow(p, budget)
	if err != nil {
		return FileEntry{}, false
	}
	status := "log"
	if int64(len(b)) > budget {
		b, status = b[:budget], "truncated"
	}
	e := newEntry(rel, b, info.Mode(), status)
	e.Size = info.Size()
	return e, true
}

func copyTree(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		b, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return writeFile(dst, b, info.Mode().Perm())
	}
	return filepath.WalkDir(src, func(q string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !d.Type().IsRegular() {
			return err
		}
		rel, _ := filepath.Rel(src, q)
		return copyTree(q, filepath.Join(dst, rel))
	})
}

func buildCheckDir(dir string, starter, work []FileEntry, hidden []FileMap, suiteDir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	put := func(e FileEntry) error {
		if e.data == nil && e.Size > 0 {
			return fmt.Errorf("%s: content not stored", e.Path)
		}
		mode := fs.FileMode(e.Mode)
		if mode == 0 {
			mode = 0o644
		}
		return writeFile(filepath.Join(dir, filepath.FromSlash(e.Path)), e.data, mode|0o200)
	}
	for _, e := range starter {
		if err := put(e); err != nil {
			return err
		}
	}
	for _, e := range work {
		switch e.Status {
		case "added", "modified", "unchanged":
			if err := put(e); err != nil {
				return err
			}
		case "deleted":
			os.Remove(filepath.Join(dir, filepath.FromSlash(e.Path)))
		}
	}
	for _, h := range hidden {
		to := h.To
		if to == "" {
			to = filepath.Base(h.From)
		}
		if !filepath.IsLocal(to) {
			return fmt.Errorf("hidden %s: to must be a relative path", to)
		}
		dst := filepath.Join(dir, to)
		os.RemoveAll(dst)
		if err := copyTree(absPath(suiteDir, h.From), dst); err != nil {
			return fmt.Errorf("hidden %s: %w", h.From, err)
		}
	}
	return nil
}

func (p *Project) passEnv() []string {
	if p.Work != nil && len(p.Work.PassEnv) > 0 {
		return p.Work.PassEnv
	}
	names := []string{"PATH", "LANG"}
	for i := range p.Models {
		if k := p.Models[i].keyEnv(); k != "" && !slices.Contains(names, k) {
			names = append(names, k)
		}
	}
	return names
}

func cleanEnv(names []string, layers ...map[string]string) []string {
	m := map[string]string{}
	for _, n := range names {
		if v, ok := os.LookupEnv(n); ok {
			m[n] = v
		}
	}
	for _, l := range layers {
		maps.Copy(m, l)
	}
	platformEnv(m)
	var out []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		out = append(out, k+"="+m[k])
	}
	return out
}

func (p *Project) workRoot() (string, error) {
	root := filepath.Join(os.TempDir(), "evalbench", filepath.Base(p.dir()))
	if p.Work != nil && p.Work.Root != "" {
		root = absPath(p.dir(), p.Work.Root)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(root)
}

func (p *Project) keep() string {
	if p.Work == nil || p.Work.Keep == "" {
		return "never"
	}
	return p.Work.Keep
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func safeName(s string) string {
	return trunc(unsafeName.ReplaceAllString(s, "_"), 60)
}

func resolveArgs(dir string, args []string) []string {
	out := slices.Clone(args)
	for i, a := range out {
		if a == "" || filepath.IsAbs(a) {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, a)); err == nil {
			out[i] = filepath.Join(dir, a)
		}
	}
	return out
}

func tailText(b []byte, n int) string {
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return strings.ToValidUTF8(string(b), "")
}

func readTail(p string, n int64) []byte {
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	if info, err := f.Stat(); err == nil && info.Size() > n {
		f.Seek(info.Size()-n, io.SeekStart)
	}
	b, _ := io.ReadAll(f)
	return b
}

func workLabels(r *Result, work []FileEntry) []string {
	var out []string
	if r.TimedOut {
		out = append(out, "timeout")
	}
	if r.Status != "" && r.Status != "ok" {
		out = append(out, r.Status)
	}
	if slices.ContainsFunc(work, func(e FileEntry) bool { return e.Status == "too_large" || e.Status == "skipped" }) {
		out = append(out, "artifact_limit")
	}
	return out
}
