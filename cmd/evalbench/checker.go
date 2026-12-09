package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type taskEnv struct {
	jobDir   string
	workdir  string
	starter  []FileEntry
	work     []FileEntry
	passEnv  []string
	limits   Limits
	captured []FileEntry
}

var varName = regexp.MustCompile(`[^A-Z0-9_]+`)

func runChecker(ctx context.Context, a Assert, env *gradeEnv, g *Grade) error {
	if env.Offline {
		return errDeferred
	}
	t := env.Task
	if t == nil {
		return gradeErrorf("checker asserts need a test with a workdir block")
	}
	dir := filepath.Join(t.jobDir, "check")
	if a.In == "workdir" {
		if t.workdir == "" {
			return gradeErrorf("checker with in: workdir cannot regrade a stored result")
		}
		dir = t.workdir
	} else if err := buildCheckDir(dir, t.starter, t.work, a.Hidden, env.Dir); err != nil {
		return gradeErrorf("check dir: %v", err)
	}
	home := filepath.Join(t.jobDir, "check-home")
	os.RemoveAll(home)
	if err := os.MkdirAll(filepath.Join(home, "tmp"), 0o755); err != nil {
		return gradeErrorf("check dir: %v", err)
	}
	spec := ""
	if a.Value != nil {
		spec = fmt.Sprint(a.Value)
	}
	args, err := scriptArgs(env.Dir, spec)
	if err != nil {
		return gradeErrorf("%v", err)
	}
	if len(env.PassEnv) == 0 {
		env.PassEnv = t.passEnv
	}
	stdout, stderr, code, err := runGrader(ctx, args, dir, graderEnv(env, home, map[string]string{"EVALBENCH_CHECK_DIR": dir}), graderInput(env), a.Timeout)
	maxFile := int64(t.limits.FileKB) << 10
	for name, b := range map[string][]byte{"grader.stdout": stdout, "grader.stderr": stderr} {
		if len(b) > 0 {
			t.captured = append(t.captured, newEntry(name, []byte(tailText(b, int(maxFile))), 0o644, "added"))
		}
	}
	var ge gradeError
	if errors.As(err, &ge) || ctx.Err() != nil {
		return cmp.Or(ctx.Err(), err)
	}
	t.captured = append(t.captured, captureGlobs(dir, a.Capture, maxFile)...)
	if a.Format == "exit" {
		g.Detail = tailText(append(stdout, stderr...), 2048)
		switch code {
		case 0:
			g.Pass, g.Score = true, 1
		case 1:
			g.Pass, g.Score = false, 0
		default:
			return gradeErrorf("grader output: exit %d: %s", code, trunc(strings.TrimSpace(g.Detail), 500))
		}
		return nil
	}
	if err != nil {
		return gradeErrorf("grader output: %s exited %d: %s", args[0], code, trunc(strings.TrimSpace(string(stderr)), 500))
	}
	return applyGraderReply(g, stdout)
}

func mergeCaptured(fs []FileEntry) []FileEntry {
	byPath := map[string]FileEntry{}
	var order []string
	for _, f := range fs {
		if _, ok := byPath[f.Path]; !ok {
			order = append(order, f.Path)
		}
		byPath[f.Path] = f
	}
	out := make([]FileEntry, 0, len(order))
	for _, p := range order {
		out = append(out, byPath[p])
	}
	return out
}
