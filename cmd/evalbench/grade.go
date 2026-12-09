package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

type Grade struct {
	Type   string  `json:"type"`
	Path   string  `json:"path,omitempty"`
	Metric string  `json:"metric,omitempty"`
	Pass   bool    `json:"pass"`
	Score  float64 `json:"score"`
	Weight float64 `json:"weight"`
	Detail string  `json:"detail,omitempty"`

	Checks  []CheckResult      `json:"checks,omitempty"`
	Labels  []string           `json:"labels,omitempty"`
	Metrics map[string]float64 `json:"metrics,omitempty"`
}

type CheckResult struct {
	Name   string   `json:"name"`
	Pass   bool     `json:"pass"`
	Detail string   `json:"detail,omitempty"`
	Score  *float64 `json:"score,omitempty"`
	Weight *float64 `json:"weight,omitempty"`
}

type gradeError struct{ msg string }

func (e gradeError) Error() string { return e.msg }

func gradeErrorf(format string, args ...any) error { return gradeError{fmt.Sprintf(format, args...)} }

type Verdict struct {
	Pass   bool     `json:"pass"`
	Score  *float64 `json:"score,omitempty"`
	Detail string   `json:"detail"`
}

// Judge grades llm-rubric and context-* asserts.
type Judge func(ctx context.Context, rubric, output string) (Verdict, error)

// Embedder returns one vector per text, for the similar grader.
type Embedder func(ctx context.Context, texts []string) ([][]float64, error)

// Cache returns the stored verdict for key, or computes and stores it; offline caches return errDeferred on a miss.
type Cache func(key string, f func() (Verdict, error)) (Verdict, error)

// errDeferred: offline grading (reports) skips graders that need a model, a script or live tools.
var errDeferred = errors.New("needs a model, script or live tools to regrade")

// gradeEnv is what graders see about one job.
type gradeEnv struct {
	Output  string
	Calls   []ToolCall
	Vars    map[string]string
	CaseID  string
	Dir     string // suite dir for file:// refs and script graders
	Latency int64
	Cost    float64
	Schemas map[string]map[string]any // tool input schemas by exposed name
	Judge   Judge
	Cache   Cache
	Embed   Embedder
	Offline bool
	Test    string
	Task    *taskEnv
	Usage   Usage
	Status  string
	PassEnv []string
}

// gradeAll grades every assert. A case passes when every weighted grade passes, or, with a threshold,
// when the weighted mean score reaches it. errDeferred propagates so callers can keep older grades.
func gradeAll(ctx context.Context, as []Assert, threshold *float64, env *gradeEnv) ([]Grade, bool, float64, error) {
	grades := []Grade{}
	pass, sum, wsum := true, 0.0, 0.0
	for _, a := range as {
		setGrading(ctx, a.Type)
		g, err := grade(ctx, a, env)
		if err == nil {
			err = ctx.Err()
		}
		if err != nil {
			return nil, false, 0, err
		}
		grades = append(grades, g)
		if g.Weight > 0 {
			pass = pass && g.Pass
			sum += g.Score * g.Weight
			wsum += g.Weight
		}
	}
	score := 1.0
	if wsum > 0 {
		score = sum / wsum
	}
	if threshold != nil {
		pass = score >= *threshold
	}
	return grades, pass, score, nil
}

func grade(ctx context.Context, a Assert, env *gradeEnv) (Grade, error) {
	g := Grade{Type: a.Type, Path: a.Path, Metric: a.Metric, Weight: 1}
	if a.Weight != nil {
		g.Weight = *a.Weight
	}
	var err error
	switch a.Type {
	case "checker":
		err = runChecker(ctx, a, env, &g)
	case "script", "webhook":
		err = scriptGrade(ctx, a, env, &g)
	default:
		g.Score, g.Pass, g.Detail, err = check(ctx, a, env)
	}
	var ge gradeError
	if errors.Is(err, errDeferred) || errors.As(err, &ge) {
		return g, err
	}
	if err != nil {
		g.Score, g.Pass, g.Detail = 0, false, err.Error()
	}
	if a.Threshold != nil {
		g.Pass = g.Score >= *a.Threshold
	}
	return g, nil
}

func bin(ok bool, detail string) (float64, bool, string, error) {
	if ok {
		return 1, true, "", nil
	}
	return 0, false, detail, nil
}

func verdict(v Verdict, err error) (float64, bool, string, error) {
	if err != nil {
		return 0, false, "", err
	}
	if v.Score != nil {
		return *v.Score, v.Pass, v.Detail, nil
	}
	s, p, _, _ := bin(v.Pass, "")
	return s, p, v.Detail, nil
}

func toolIs(called, want string) bool {
	return called == want || strings.HasSuffix(called, toolSep+want)
}

// check returns a 0-1 score, pass and an explanation. A returned error fails the grade, except errDeferred.
func check(ctx context.Context, a Assert, env *gradeEnv) (float64, bool, string, error) {
	out := env.Output
	want := ""
	if a.Value != nil {
		want = fmt.Sprint(a.Value)
	}
	switch a.Type {
	case "equals":
		got, err := extract(out, a.Path)
		if err != nil {
			return 0, false, "", err
		}
		return bin(strings.TrimSpace(got) == strings.TrimSpace(want), fmt.Sprintf("got %q want %q", got, want))
	case "contains":
		got, err := extract(out, a.Path)
		if err != nil {
			return 0, false, "", err
		}
		return bin(strings.Contains(strings.ToLower(got), strings.ToLower(want)), "")
	case "regex":
		re, err := regexp.Compile(want)
		if err != nil {
			return 0, false, "", err
		}
		got, err := extract(out, a.Path)
		if err != nil {
			return 0, false, "", err
		}
		return bin(re.MatchString(got), "")
	case "tool_called", "tool_not_called":
		n := 0
		for _, c := range env.Calls {
			var args map[string]any
			json.Unmarshal(c.Args, &args)
			if toolIs(c.Name, want) && stubMatch(a.Args, args) {
				n++
			}
		}
		if a.Type == "tool_called" {
			return bin(n > 0, fmt.Sprintf("no call to %s matching %v", want, a.Args))
		}
		return bin(n == 0, fmt.Sprintf("%d calls to %s", n, want))
	case "tool_sequence":
		names := toStrings(a.Value)
		if s, ok := a.Value.(string); ok {
			names = strings.Split(s, ",")
		}
		i := 0
		for _, c := range env.Calls {
			if i < len(names) && toolIs(c.Name, strings.TrimSpace(names[i])) {
				i++
			}
		}
		if len(names) == 0 {
			return 0, false, "", fmt.Errorf("value must list tool names")
		}
		if i == len(names) {
			return 1, true, "", nil
		}
		return float64(i) / float64(len(names)), false, fmt.Sprintf("matched %d of %d, missing %s", i, len(names), names[i]), nil
	case "tool_args_valid":
		if env.Schemas == nil {
			return 0, false, "", errDeferred
		}
		for _, c := range env.Calls {
			if want != "" && !toolIs(c.Name, want) {
				continue
			}
			schema, ok := env.Schemas[c.Name]
			if !ok {
				return 0, false, "", fmt.Errorf("no schema for tool %s", c.Name)
			}
			if err := validate(env.Dir, schema, c.Args); err != nil {
				return 0, false, "", fmt.Errorf("%s: %w", c.Name, err)
			}
		}
		return 1, true, "", nil
	case "latency":
		return bin(float64(env.Latency) <= toFloat(a.Value), fmt.Sprintf("%dms > %sms", env.Latency, want))
	case "cost":
		return bin(env.Cost <= toFloat(a.Value), fmt.Sprintf("$%.4f > $%s", env.Cost, want))
	case "is-json":
		text := strings.TrimSpace(out)
		if a.Path != "" {
			got, err := extract(out, a.Path)
			if err != nil {
				return 0, false, "", err
			}
			text = got
		}
		if !json.Valid([]byte(text)) {
			return 0, false, "", fmt.Errorf("not valid JSON")
		}
		if a.Value == nil || want == "" {
			return 1, true, "", nil
		}
		if err := validate(env.Dir, a.Value, json.RawMessage(text)); err != nil {
			return 0, false, "", err
		}
		return 1, true, "", nil
	case "contains-json":
		var last error = fmt.Errorf("no JSON in output")
		for _, raw := range jsonValues(out) {
			if a.Value == nil || want == "" {
				return 1, true, "", nil
			}
			if last = validate(env.Dir, a.Value, raw); last == nil {
				return 1, true, "", nil
			}
		}
		return 0, false, "", last
	case "llm-rubric":
		return verdict(env.Judge(ctx, want, out))
	case "jev":
		got, err := extract(out, a.Path)
		if err != nil {
			return 0, false, "", err
		}
		return verdict(env.Cache(hashJSON([]any{"jev", want, a.Options, a.Levels, a.Expect, got}), func() (Verdict, error) {
			return askJev(ctx, a, want, got)
		}))
	case "context-faithfulness", "context-recall", "context-relevance":
		cx := env.Vars["context"]
		if a.Path != "" {
			got, err := extract(out, a.Path)
			if err != nil {
				return 0, false, "", err
			}
			cx = got
		}
		if strings.TrimSpace(cx) == "" {
			return 0, false, "", fmt.Errorf("no context: set a context var, or a path to the retrieved passages in the output")
		}
		switch a.Type {
		case "context-faithfulness":
			return verdict(env.Judge(ctx, "Every factual claim in the output is supported by this context:\n<context>\n"+cx+"\n</context>\nGive a SCORE for the fraction of claims that are supported.", out))
		case "context-recall":
			if want == "" {
				want = env.Vars["expected"]
			}
			return verdict(env.Judge(ctx, "The output contains the information needed to state the following:\n"+want+"\nGive a SCORE for the fraction of it that is covered.", cx))
		default:
			if want == "" {
				want = cmp.Or(env.Vars["question"], env.Vars["query"])
			}
			return verdict(env.Judge(ctx, "The output is relevant to answering this question:\n"+want+"\nGive a SCORE for the fraction of the output that is relevant.", cx))
		}
	case "similar":
		if env.Embed == nil {
			return 0, false, "", fmt.Errorf("no embedding model: set defaults.embedding in project settings")
		}
		if env.Offline {
			return 0, false, "", errDeferred
		}
		got, err := extract(out, a.Path)
		if err != nil {
			return 0, false, "", err
		}
		vs, err := env.Embed(ctx, []string{got, want})
		if err != nil {
			return 0, false, "", err
		}
		sim := cosine(vs[0], vs[1])
		thr := 0.8
		if a.Threshold != nil {
			thr = *a.Threshold
		}
		return max(sim, 0), sim >= thr, fmt.Sprintf("similarity %.3f", sim), nil
	}
	return 0, false, "", fmt.Errorf("unknown assert type %q", a.Type)
}

func scriptGrade(ctx context.Context, a Assert, env *gradeEnv, g *Grade) error {
	if env.Offline {
		return errDeferred
	}
	want := ""
	if a.Value != nil {
		want = fmt.Sprint(a.Value)
	}
	in := graderInput(env)
	if a.Type == "webhook" {
		reply, err := request(ctx, "POST", want, nil, in)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return gradeErrorf("grader output: webhook: %v", err)
		}
		return applyGraderReply(g, reply)
	}
	args, err := scriptArgs(env.Dir, want)
	if err != nil {
		return gradeErrorf("%v", err)
	}
	home, err := privateHome()
	if err != nil {
		return gradeErrorf("grader home: %v", err)
	}
	defer os.RemoveAll(home)
	stdout, stderr, code, err := runGrader(ctx, args, env.Dir, graderEnv(env, home, nil), in, a.Timeout)
	var ge gradeError
	if errors.As(err, &ge) || ctx.Err() != nil {
		return cmp.Or(ctx.Err(), err)
	}
	if err != nil {
		return gradeErrorf("grader output: %s exited %d: %s", args[0], code, trunc(strings.TrimSpace(string(stderr)), 500))
	}
	return applyGraderReply(g, stdout)
}

func scriptArgs(dir, spec string) ([]string, error) {
	args := strings.Fields(strings.TrimPrefix(spec, "file://"))
	if len(args) == 0 {
		return nil, fmt.Errorf("script grader needs a value such as file://graders/check.py")
	}
	if strings.HasPrefix(spec, "file://") {
		args[0] = absPath(dir, args[0])
		switch filepath.Ext(args[0]) {
		case ".py":
			args = append([]string{"python3"}, args...)
		case ".js", ".mjs":
			args = append([]string{"node"}, args...)
		case ".sh":
			args = append([]string{"sh"}, args...)
		}
	}
	return args, nil
}

// validate checks a JSON instance against a schema given inline (YAML/JSON object or JSON text) or as file://.
func validate(dir string, schema any, instance json.RawMessage) error {
	var doc any
	var err error
	if s, ok := schema.(string); ok {
		if s, err = loadRef(dir, s); err != nil {
			return err
		}
		doc, err = jsonschema.UnmarshalJSON(strings.NewReader(s))
	} else {
		b, _ := json.Marshal(schema)
		doc, err = jsonschema.UnmarshalJSON(bytes.NewReader(b))
	}
	if err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	c := jsonschema.NewCompiler()
	if err := c.AddResource("schema.json", doc); err != nil {
		return err
	}
	sch, err := c.Compile("schema.json")
	if err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(instance))
	if err != nil {
		return err
	}
	if err := sch.Validate(inst); err != nil {
		return fmt.Errorf("%s", trunc(strings.ReplaceAll(err.Error(), "\n", " "), 300))
	}
	return nil
}

func toFloat(v any) float64 {
	f, _ := strconv.ParseFloat(strings.TrimSpace(fmt.Sprint(v)), 64)
	return f
}

func cosine(a, b []float64) float64 {
	var dot, na, nb float64
	for i := range min(len(a), len(b)) {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}

// jsonValues returns every top-level JSON object or array embedded in out, in order.
func jsonValues(out string) []json.RawMessage {
	var vs []json.RawMessage
	for i := 0; i < len(out); i++ {
		if out[i] != '{' && out[i] != '[' {
			continue
		}
		dec := json.NewDecoder(strings.NewReader(out[i:]))
		var raw json.RawMessage
		if dec.Decode(&raw) == nil {
			vs = append(vs, raw)
			i += int(dec.InputOffset()) - 1
		}
	}
	return vs
}

// jsonObject returns the first JSON object embedded in out, compacted.
func jsonObject(out string) (string, error) {
	for _, raw := range jsonValues(out) {
		if raw[0] == '{' {
			var b bytes.Buffer
			json.Compact(&b, raw)
			return b.String(), nil
		}
	}
	return "", fmt.Errorf("no JSON object in output")
}

// extract returns the whole output, or a dotted path into the JSON object embedded in it.
func extract(out, path string) (string, error) {
	if path == "" {
		return out, nil
	}
	obj, err := jsonObject(out)
	if err != nil {
		return "", err
	}
	var v any
	json.Unmarshal([]byte(obj), &v)
	if v, err = jsonPath(v, path); err != nil {
		return "", err
	}
	return jsonText(v), nil
}

// jsonPath walks a dotted path; numeric segments index arrays.
func jsonPath(v any, path string) (any, error) {
	if path == "" {
		return v, nil
	}
	for _, k := range strings.Split(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			var ok bool
			if v, ok = x[k]; !ok {
				return nil, fmt.Errorf("path %s: missing %s", path, k)
			}
		case []any:
			i, err := strconv.Atoi(k)
			if err != nil || i < 0 || i >= len(x) {
				return nil, fmt.Errorf("path %s: bad index %s", path, k)
			}
			v = x[i]
		default:
			return nil, fmt.Errorf("path %s: not an object at %s", path, k)
		}
	}
	return v, nil
}

// jsonText returns strings as-is and anything else as compact JSON.
func jsonText(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, _ := json.Marshal(v)
	return string(b)
}

const judgePrompt = `Grade the output against the rubric.

<rubric>
%s
</rubric>

<output>
%s
</output>

Reply with PASS or FAIL on the first line, then one sentence explaining why.
If the rubric asks for a score, end with a line "SCORE: <number from 0 to 1>".`

var scoreRe = regexp.MustCompile(`(?mi)^\s*SCORE:\s*([0-9]*\.?[0-9]+)`)

// judge builds the llm-rubric grader. Verdicts are cached by (judge model, rubric, output);
// with cacheOnly a miss returns errJudgeMiss instead of calling the model.
func (e *Experiment) judge(st *Store, cacheOnly bool) Judge {
	v := Variant{Model: e.Judge, MaxTokens: 4096, MaxTurns: 1}
	m, err := e.project.model(v.Model)
	var p Provider
	if err == nil {
		p, err = newProvider(m)
	}
	return func(ctx context.Context, rubric, output string) (Verdict, error) {
		key := hashJSON([]any{e.Judge, judgePrompt, rubric, output})
		if vd, ok := st.JudgeGet(key); ok {
			return vd, nil
		}
		if cacheOnly {
			return Verdict{}, errDeferred
		}
		if err != nil {
			return Verdict{}, fmt.Errorf("judge: %w", err)
		}
		t, err := p.Start(v, "", nil, nil).Send(ctx, textParts(fmt.Sprintf(judgePrompt, rubric, output)), nil)
		if err != nil {
			return Verdict{}, err
		}
		first, rest, _ := strings.Cut(strings.TrimSpace(t.Text), "\n")
		vd := Verdict{Pass: strings.Contains(strings.ToUpper(first), "PASS"), Detail: strings.TrimSpace(scoreRe.ReplaceAllString(rest, ""))}
		if m := scoreRe.FindStringSubmatch(t.Text); m != nil {
			if f, err := strconv.ParseFloat(m[1], 64); err == nil {
				f = min(max(f, 0), 1)
				vd.Score = &f
			}
		}
		st.JudgePut(key, vd)
		return vd, nil
	}
}

// embedder returns the similar grader's embedding client, or nil when no embedding model is set.
func (e *Experiment) embedder() Embedder {
	id := e.project.Defaults.Embedding
	if id == "" {
		return nil
	}
	return func(ctx context.Context, texts []string) ([][]float64, error) {
		m, err := e.project.model(id)
		if err != nil {
			return nil, err
		}
		p, err := newProvider(m)
		if err != nil {
			return nil, err
		}
		o, ok := p.(*openaiProvider)
		if !ok {
			return nil, fmt.Errorf("embedding model %s must use an OpenAI-compatible provider", id)
		}
		var resp struct {
			Data []struct {
				Embedding []float64 `json:"embedding"`
			} `json:"data"`
		}
		if err := o.post(ctx, "/embeddings", map[string]any{"model": o.model, "input": texts}, &resp); err != nil {
			return nil, err
		}
		if len(resp.Data) != len(texts) {
			return nil, fmt.Errorf("embeddings: got %d vectors for %d texts", len(resp.Data), len(texts))
		}
		out := make([][]float64, len(texts))
		for i, d := range resp.Data {
			out[i] = d.Embedding
		}
		return out, nil
	}
}

func (e *Experiment) cache(st *Store, offline bool) Cache {
	return func(key string, f func() (Verdict, error)) (Verdict, error) {
		if v, ok := st.JudgeGet(key); ok {
			return v, nil
		}
		if offline {
			return Verdict{}, errDeferred
		}
		v, err := f()
		if err == nil {
			st.JudgePut(key, v)
		}
		return v, err
	}
}

// jevSlots caps concurrent jev calls; jev rate-limits above 8.
var jevSlots = make(chan struct{}, 8)

// askJev asks a yes/no (score = P(yes)), choice (score = P(expect)) or scale (score = level / top level) question
// about state with the jev CLI. Default pass: P(yes) or the scale score is at least 0.5; a choice picks expect.
func askJev(ctx context.Context, a Assert, question, state string) (Verdict, error) {
	args := []string{"noul", question}
	switch {
	case len(a.Options) > 0:
		if a.Expect == "" {
			return Verdict{}, fmt.Errorf("jev choice needs expect")
		}
		args[0] = "choice"
		for _, o := range a.Options {
			args = append(args, "--option", o)
		}
	case len(a.Levels) > 0:
		args[0] = "score"
		for _, l := range a.Levels {
			args = append(args, "--level", l)
		}
	}
	select {
	case jevSlots <- struct{}{}:
	case <-ctx.Done():
		return Verdict{}, ctx.Err()
	}
	defer func() { <-jevSlots }()
	cmd := commandContext(ctx, append([]string{"jev"}, args...)...)
	cmd.Stdin = strings.NewReader(state)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return Verdict{}, fmt.Errorf("jev: %v: %s", err, trunc(strings.TrimSpace(stderr.String()), 300))
	}
	var r struct {
		Noul          float64            `json:"noul"`
		Choice        string             `json:"choice"`
		Score         float64            `json:"score"`
		Probabilities map[string]float64 `json:"probabilities"`
	}
	if err := json.Unmarshal(out, &r); err != nil {
		return Verdict{}, fmt.Errorf("jev reply: %s", trunc(string(out), 200))
	}
	var v Verdict
	switch args[0] {
	case "noul":
		v = Verdict{Pass: r.Noul >= 0.5, Score: &r.Noul, Detail: fmt.Sprintf("P(yes) %.2f", r.Noul)}
	case "choice":
		p := r.Probabilities[a.Expect]
		v = Verdict{Pass: r.Choice == a.Expect, Score: &p, Detail: fmt.Sprintf("chose %s, P(%s) %.2f", r.Choice, a.Expect, p)}
	default:
		s := r.Score / float64(len(a.Levels)-1)
		v = Verdict{Pass: s >= 0.5, Score: &s, Detail: fmt.Sprintf("level %.2f of %d (%s)", r.Score, len(a.Levels)-1, a.Levels[int(math.Round(r.Score))])}
	}
	return v, nil
}
