package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

var attachmentKinds = []string{"starter", "work", "check", "log", "trace"}

func resultFiles(e *Experiment, variant, id string, rep int) (*Store, Result, map[string][]FileEntry, error) {
	vs, err := e.variants()
	if err != nil {
		return nil, Result{}, nil, err
	}
	cs, err := e.cases()
	if err != nil {
		return nil, Result{}, nil, err
	}
	vi := slices.IndexFunc(vs, func(v RVariant) bool { return v.Name == variant })
	ci := slices.IndexFunc(cs, func(c RCase) bool { return c.ID == id })
	if vi < 0 || ci < 0 {
		return nil, Result{}, nil, fmt.Errorf("no variant %s or case %s", variant, id)
	}
	k, err := cs[ci].job(&vs[vi])
	if err != nil {
		return nil, Result{}, nil, err
	}
	st, err := openStore(e.DB)
	if err != nil {
		return nil, Result{}, nil, err
	}
	r, ok := st.Get(vs[vi].Hash, k.Hash, rep)
	if !ok {
		st.db.Close()
		return nil, Result{}, nil, fmt.Errorf("%s %s #%d: %w", variant, id, rep, errNotFound)
	}
	atts, err := st.Attachments(r.RunID, r.VariantHash, r.CaseHash, r.Rep)
	if err != nil {
		st.db.Close()
		return nil, Result{}, nil, err
	}
	return st, r, atts, nil
}

func fileContent(st *Store, fs []FileEntry, path string) ([]byte, *FileEntry, error) {
	i := slices.IndexFunc(fs, func(f FileEntry) bool { return f.Path == path })
	if i < 0 {
		return nil, nil, nil
	}
	f := fs[i]
	if !f.hasData() {
		return nil, &f, nil
	}
	b, err := st.Blob(f.SHA256)
	return b, &f, err
}

func files(e *Experiment, variant, id string, rep int, path string, diff bool) error {
	st, r, atts, err := resultFiles(e, variant, id, rep)
	if err != nil {
		return err
	}
	defer st.db.Close()
	if path == "" {
		fmt.Printf("== %s %s #%d run %d pass=%v\n", variant, id, rep, r.RunID, r.Pass)
		for _, kind := range attachmentKinds {
			for _, f := range atts[kind] {
				fmt.Printf("%-8s %-10s %8d  %s\n", kind, f.Status, f.Size, f.Path)
			}
		}
		return nil
	}
	if !diff {
		for _, kind := range []string{"work", "check", "log", "trace", "starter"} {
			b, f, err := fileContent(st, atts[kind], path)
			if err != nil {
				return err
			}
			if f == nil {
				continue
			}
			if b == nil && f.Status != "deleted" {
				return fmt.Errorf("%s %s: %s, content not stored", kind, path, f.Status)
			}
			os.Stdout.Write(b)
			return nil
		}
		return fmt.Errorf("%s: %w", path, errNotFound)
	}
	old, sf, err := fileContent(st, atts["starter"], path)
	if err != nil {
		return err
	}
	cur, wf, err := fileContent(st, atts["work"], path)
	if err != nil {
		return err
	}
	if wf == nil {
		if sf == nil {
			return fmt.Errorf("%s: %w", path, errNotFound)
		}
		cur = old
	}
	d, err := unifiedDiff(path, old, cur)
	if err != nil {
		return err
	}
	os.Stdout.WriteString(d)
	return nil
}

func unifiedDiff(path string, old, cur []byte) (string, error) {
	if bytes.Equal(old, cur) {
		return "", nil
	}
	tmp, err := os.MkdirTemp("", "evalbench-diff-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	a, b := filepath.Join(tmp, "a"), filepath.Join(tmp, "b")
	if err := os.WriteFile(a, old, 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(b, cur, 0o644); err != nil {
		return "", err
	}
	head := "--- starter/" + path + "\n+++ work/" + path + "\n"
	cmd := exec.Command("diff", "-u", "--label", "starter/"+path, "--label", "work/"+path, a, b)
	if _, err := exec.LookPath("diff"); err != nil {
		if _, gerr := exec.LookPath("git"); gerr != nil {
			return "", errors.New("diff: needs diff or git on PATH")
		}
		cmd = exec.Command("git", "-c", "core.autocrlf=false", "diff", "--no-index", "--no-color", "--no-ext-diff", "-U3", a, b)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	var ee *exec.ExitError
	if err := cmd.Run(); err != nil && !(errors.As(err, &ee) && ee.ExitCode() == 1) {
		return "", err
	}
	d := out.String()
	if cmd.Args[0] == "git" {
		_, rest, ok := strings.Cut(d, "\n+++ ")
		if !ok {
			return "", nil
		}
		_, hunks, _ := strings.Cut(rest, "\n")
		d = head + hunks
	}
	return d, nil
}
