package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"evalbench/spec"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

type graderReply struct {
	Pass    bool               `json:"pass"`
	Score   *float64           `json:"score"`
	Detail  string             `json:"detail"`
	Checks  []CheckResult      `json:"checks"`
	Labels  []string           `json:"labels"`
	Metrics map[string]float64 `json:"metrics"`
}

var schemaPrefix = regexp.MustCompile(`^jsonschema validation failed with '[^']*'\s*-\s*`)

var graderSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(spec.GraderSchema))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("grader-output.schema.json", doc); err != nil {
		return nil, err
	}
	return c.Compile("grader-output.schema.json")
})

func parseGraderReply(out []byte) (graderReply, error) {
	var r graderReply
	text := bytes.TrimSpace(out)
	if len(text) == 0 {
		return r, errors.New("nothing on stdout")
	}
	dec := json.NewDecoder(bytes.NewReader(text))
	var first json.RawMessage
	if err := dec.Decode(&first); err != nil {
		return r, fmt.Errorf("stdout is not JSON: %v", err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return r, errors.New("more than one JSON value on stdout")
	}
	sch, err := graderSchema()
	if err != nil {
		return r, fmt.Errorf("schema: %w", err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(first))
	if err != nil {
		return r, err
	}
	if err := sch.Validate(inst); err != nil {
		msg := schemaPrefix.ReplaceAllString(strings.Join(strings.Fields(err.Error()), " "), "")
		return r, fmt.Errorf("schema: %s", trunc(msg, 300))
	}
	if err := json.Unmarshal(first, &r); err != nil {
		return r, err
	}
	seen := map[string]bool{}
	for _, c := range r.Checks {
		if seen[c.Name] {
			return r, fmt.Errorf("check name %q repeated", c.Name)
		}
		seen[c.Name] = true
	}
	return r, nil
}

func applyGraderReply(g *Grade, out []byte) error {
	r, err := parseGraderReply(out)
	if err != nil {
		return gradeErrorf("grader output: %v; stdout: %s", err, trunc(strings.TrimSpace(string(out)), 300))
	}
	g.Pass, g.Detail, g.Checks, g.Labels, g.Metrics = r.Pass, r.Detail, r.Checks, r.Labels, r.Metrics
	g.Score = 0
	if r.Score != nil {
		g.Score = *r.Score
	} else if r.Pass {
		g.Score = 1
	}
	if r.Labels == nil {
		for _, c := range r.Checks {
			if !c.Pass {
				g.Labels = append(g.Labels, c.Name)
			}
		}
	}
	return nil
}

func graderInput(env *gradeEnv) []byte {
	calls := env.Calls
	if calls == nil {
		calls = []ToolCall{}
	}
	in := map[string]any{"test": env.Test, "case_id": env.CaseID, "vars": env.Vars, "output": env.Output, "tool_calls": calls,
		"usage": env.Usage, "latency_ms": env.Latency, "status": env.Status, "suite_dir": env.Dir}
	if t := env.Task; t != nil {
		arts := []map[string]any{}
		for _, f := range t.work {
			arts = append(arts, map[string]any{"path": f.Path, "status": f.Status, "size": f.Size, "sha256": f.SHA256})
		}
		in["artifacts"] = arts
	}
	b, _ := json.Marshal(in)
	return b
}

func graderEnv(env *gradeEnv, home string, extra map[string]string) []string {
	vars := map[string]string{"HOME": home, "TMPDIR": filepath.Join(home, "tmp"), "EVALBENCH_SUITE_DIR": env.Dir,
		"EVALBENCH_TEST": env.Test, "EVALBENCH_CASE_ID": env.CaseID}
	for k, v := range env.Vars {
		vars["EVALBENCH_VAR_"+varName.ReplaceAllString(strings.ToUpper(k), "_")] = v
	}
	maps.Copy(vars, extra)
	return cleanEnv(env.PassEnv, vars)
}

func runGrader(ctx context.Context, args []string, dir string, envv []string, in []byte, limit int) (stdout, stderr []byte, code int, err error) {
	if limit <= 0 {
		limit = checkLimit
	}
	cmd := command(args...)
	cmd.Dir, cmd.Env, cmd.Stdin = dir, envv, bytes.NewReader(in)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	timedOut, err := runGroup(ctx, cmd, time.Duration(limit)*time.Second)
	if ctx.Err() != nil {
		return nil, nil, -1, ctx.Err()
	}
	if timedOut {
		return out.Bytes(), errb.Bytes(), -1, gradeErrorf("grader output: timed out after %ds", limit)
	}
	code = -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	return out.Bytes(), errb.Bytes(), code, err
}

func privateHome() (string, error) {
	home, err := os.MkdirTemp("", "evalbench-grade-")
	if err != nil {
		return "", err
	}
	return home, os.Mkdir(filepath.Join(home, "tmp"), 0o755)
}
