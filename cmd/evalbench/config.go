package main

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"mime"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Layout:
//   <project>/evalbench.yaml                    models, defaults, MCP servers
//   <project>/evalbench.db                      results cache
//   <project>/suites/<suite>/suite.yaml         suite defaults
//   <project>/suites/<suite>/<test>.yaml        test: prompt template, graders, cases
//   <project>/suites/<suite>/experiments/<exp>.yaml
// file:// references inside a suite resolve relative to the suite directory.

type Variant struct {
	Label       string            `yaml:"label,omitempty" json:"label,omitempty"`
	Description string            `yaml:"description,omitempty" json:"description,omitempty"`
	Model       string            `yaml:"model" json:"model"`
	Temperature *float64          `yaml:"temperature" json:"temperature,omitempty"`
	Effort      string            `yaml:"effort" json:"effort,omitempty"`
	MaxTokens   int               `yaml:"max_tokens" json:"max_tokens"`
	MaxTurns    int               `yaml:"max_turns" json:"max_turns"`
	Prompt      any               `yaml:"prompt,omitempty" json:"prompt,omitempty"` // overrides the test's user prompt
	System      string            `yaml:"system" json:"system"`
	Context     string            `yaml:"context" json:"context"`
	MCP         []string          `yaml:"mcp" json:"mcp"`
	Timeout     int               `yaml:"timeout,omitempty" json:"timeout,omitempty"`                 // seconds per case; exceeding it is an error
	Format      string            `yaml:"response_format,omitempty" json:"response_format,omitempty"` // JSON Schema, inline or file://, for structured output
	Args        []string          `yaml:"args,omitempty,flow" json:"args,omitempty"`
	Env         map[string]string `yaml:"env,omitempty" json:"env,omitempty"`
	MaxCost     float64           `yaml:"max_cost,omitempty" json:"max_cost,omitempty"`
	OnTimeout   string            `yaml:"on_timeout,omitempty" json:"on_timeout,omitempty"`
	Agent       string            `yaml:"agent,omitempty" json:"agent,omitempty"`
	DenyPaths   []string          `yaml:"deny_paths,omitempty" json:"deny_paths,omitempty"`
	BashAllow   []string          `yaml:"bash_allow,omitempty" json:"bash_allow,omitempty"`
	Restricted  bool              `yaml:"restricted,omitempty" json:"restricted,omitempty"`

	schema   map[string]any // loaded Format
	mcpNames map[string]string
}

type MCPServer struct {
	Command []string `yaml:"command,omitempty,flow" json:"command,omitempty"`
	URL     string   `yaml:"url,omitempty" json:"url,omitempty"`
}

type SuiteDef struct {
	Name     string         `yaml:"name" json:"name"`
	Purpose  string         `yaml:"purpose,omitempty" json:"purpose"`
	Judge    string         `yaml:"judge,omitempty" json:"judge"`
	Repeats  int            `yaml:"repeats,omitempty" json:"repeats"`
	Defaults map[string]any `yaml:"defaults,omitempty" json:"defaults"` // Variant fields
}

type Assert struct {
	Type      string            `yaml:"type" json:"type"`
	Path      string            `yaml:"path,omitempty" json:"path,omitempty"`
	Value     any               `yaml:"value" json:"value"`
	Args      map[string]string `yaml:"args,omitempty" json:"args,omitempty"`            // tool_called: case-insensitive substring per argument
	Options   []string          `yaml:"options,omitempty,flow" json:"options,omitempty"` // jev: choice question
	Levels    []string          `yaml:"levels,omitempty" json:"levels,omitempty"`        // jev: scale question, lowest first
	Expect    string            `yaml:"expect,omitempty" json:"expect,omitempty"`        // jev choice: the correct option
	Weight    *float64          `yaml:"weight,omitempty" json:"weight,omitempty"`        // default 1; 0 reports without affecting pass
	Metric    string            `yaml:"metric,omitempty" json:"metric,omitempty"`        // named score aggregated per arm
	Threshold *float64          `yaml:"threshold,omitempty" json:"threshold,omitempty"`  // pass mark for scored graders
	Hidden    []FileMap         `yaml:"hidden,omitempty" json:"hidden,omitempty"`
	Timeout   int               `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	Format    string            `yaml:"format,omitempty" json:"format,omitempty"`
	Capture   []string          `yaml:"capture,omitempty,flow" json:"capture,omitempty"`
	In        string            `yaml:"in,omitempty" json:"in,omitempty"`
	Inputs    []string          `yaml:"inputs,omitempty" json:"inputs,omitempty"`
}

type FileMap struct {
	From   string `yaml:"from" json:"from"`
	To     string `yaml:"to,omitempty" json:"to,omitempty"`
	Render bool   `yaml:"render,omitempty" json:"render,omitempty"`
}

func (f *FileMap) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*f = FileMap{From: n.Value}
		return nil
	}
	type plain FileMap
	return n.Decode((*plain)(f))
}

func (f *FileMap) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*f = FileMap{From: s}
		return nil
	}
	type plain FileMap
	return json.Unmarshal(b, (*plain)(f))
}

type Limits struct {
	FileKB  int `yaml:"file_kb,omitempty" json:"file_kb,omitempty"`
	TotalMB int `yaml:"total_mb,omitempty" json:"total_mb,omitempty"`
	Files   int `yaml:"files,omitempty" json:"files,omitempty"`
}

type Setup struct {
	Run     string   `yaml:"run" json:"run"`
	Timeout int      `yaml:"timeout,omitempty" json:"timeout,omitempty"`
	Inputs  []string `yaml:"inputs,omitempty" json:"inputs,omitempty"`
}

type Workdir struct {
	Starter   []FileMap `yaml:"starter,omitempty" json:"starter,omitempty"`
	Setup     *Setup    `yaml:"setup,omitempty" json:"setup,omitempty"`
	Reference []FileMap `yaml:"reference,omitempty" json:"reference,omitempty"`
	Artifacts []string  `yaml:"artifacts,omitempty,flow" json:"artifacts,omitempty"`
	Ignore    []string  `yaml:"ignore,omitempty,flow" json:"ignore,omitempty"`
	Limits    *Limits   `yaml:"limits,omitempty" json:"limits,omitempty"`
}

type Case struct {
	ID          string            `yaml:"id" json:"id"`
	Description string            `yaml:"description,omitempty" json:"description"`
	Summary     string            `yaml:"summary,omitempty" json:"summary,omitempty"`
	Difficulty  string            `yaml:"difficulty,omitempty" json:"difficulty,omitempty"`
	Vars        map[string]string `yaml:"vars,omitempty" json:"vars"`
	Assert      []Assert          `yaml:"assert,omitempty" json:"assert"`
	Tags        []string          `yaml:"tags,omitempty,flow" json:"tags"`
	Workdir     *Workdir          `yaml:"workdir,omitempty" json:"workdir,omitempty"`
}

type TestDef struct {
	Name        string              `yaml:"name" json:"name"`
	Description string              `yaml:"description,omitempty" json:"description"`
	Prompt      any                 `yaml:"prompt" json:"prompt"`                     // text, file://, or a list of {role, content}
	Matrix      map[string][]string `yaml:"matrix,omitempty" json:"matrix,omitempty"` // every case runs once per combination
	Assert      []Assert            `yaml:"assert,omitempty" json:"assert"`
	Threshold   *float64            `yaml:"threshold,omitempty" json:"threshold,omitempty"` // case pass mark on the weighted mean score; unset means every grade must pass
	Workdir     *Workdir            `yaml:"workdir,omitempty" json:"workdir,omitempty"`
	Cases       []Case              `yaml:"cases" json:"cases"`
}

type Experiment struct {
	Name        string                    `yaml:"name" json:"name"`
	Hypothesis  string                    `yaml:"hypothesis,omitempty" json:"hypothesis"`
	Tests       []string                  `yaml:"tests,flow" json:"tests"`
	Repeats     int                       `yaml:"repeats,omitempty" json:"repeats"`
	Concurrency int                       `yaml:"concurrency,omitempty" json:"concurrency"`
	Judge       string                    `yaml:"judge,omitempty" json:"judge"`
	Tags        []string                  `yaml:"tags,omitempty,flow" json:"tags,omitempty"` // only cases with any of these tags
	Baseline    map[string]any            `yaml:"baseline,omitempty" json:"baseline"`
	Variants    map[string]map[string]any `yaml:"variants" json:"variants"`
	K           int                       `yaml:"k,omitempty" json:"k,omitempty"`

	DB       string    `yaml:"-" json:"-"`
	Model    string    `yaml:"-" json:"-"`
	Key      string    `yaml:"-" json:"-"` // suite/experiment slug; identifies its runs in the project DB
	suiteDir string    // base for file:// refs and test files
	suite    *SuiteDef // nil for a bare experiment file outside a suite
	project  *Project
}

// resolved forms used by the runner

type RVariant struct {
	Name   string
	V      Variant
	System string // system prompt with context appended
	Ctx    string
	Hash   string
	Prompt any               // user prompt override; nil uses the test's
	Parts  map[string]string // per-part hashes, to tell which part of an arm changed between runs
	MCP    []JobServer
}

type JobServer struct {
	Name    string
	Command []string
	URL     string
	Dir     string
}

func (s JobServer) render(vars map[string]string) []string {
	out := make([]string, len(s.Command))
	for i, a := range s.Command {
		out[i] = render(a, vars)
	}
	return resolveArgs(s.Dir, out)
}

type RCase struct {
	Test        string
	ID          string
	Description string
	Tags        []string
	Vars        map[string]string
	Prompt      any // the test's prompt template
	Assert      []Assert
	Threshold   *float64
	Dir         string // suite dir
	GraderHash  string
	Work        *RWork
	WorkHash    string
}

type RWork struct {
	Starter   []FileMap
	Setup     *RSetup
	Reference []FileMap
	Artifacts []string
	Ignore    []string
	Limits    Limits
}

type RSetup struct {
	Args    []string
	Timeout int
}

type Part struct {
	Type string `json:"type"` // text | image
	Text string `json:"text,omitempty"`
	Mime string `json:"mime,omitempty"`
	Data []byte `json:"data,omitempty"`
}

type Message struct {
	Role  string `json:"role"` // system | user | assistant
	Parts []Part `json:"parts"`
}

func textOf(ps []Part) string {
	var b strings.Builder
	for _, p := range ps {
		b.WriteString(p.Text)
	}
	return b.String()
}

// Job is one case under one arm: the rendered messages and the cache key over them.
type Job struct {
	Msgs []Message
	Hash string // job inputs only, so grader edits reuse outputs
}

func (c *RCase) job(v *RVariant) (Job, error) {
	p := c.Prompt
	if v.Prompt != nil {
		p = v.Prompt
	}
	msgs, err := buildMessages(c.Dir, p, c.Vars)
	if err != nil {
		return Job{}, fmt.Errorf("%s/%s prompt: %w", c.Test, c.ID, err)
	}
	if c.Work != nil {
		parts := []any{c.ID, msgs, c.WorkHash}
		for _, s := range v.MCP {
			if strings.Contains(strings.Join(s.Command, " "), "{{") {
				parts = append(parts, fileHashes(s.Dir, s.render(c.Vars)))
			}
		}
		return Job{msgs, hashJSON(parts)}, nil
	}
	return Job{msgs, hashJSON([]any{c.ID, msgs})}, nil
}

// buildMessages renders a prompt: text or file:// becomes one user message; a list of {role, content}
// is a transcript whose content is text or a list of {type: text|image, text, file}. The last message must be from the user.
func buildMessages(dir string, p any, vars map[string]string) ([]Message, error) {
	text := func(s string) (Part, error) {
		t, err := loadRef(dir, s)
		return Part{Type: "text", Text: render(t, vars)}, err
	}
	var out []Message
	switch p := p.(type) {
	case string:
		t, err := text(p)
		if err != nil {
			return nil, err
		}
		out = []Message{{Role: "user", Parts: []Part{t}}}
	case []any:
		for i, m := range p {
			mm, _ := m.(map[string]any)
			role, _ := mm["role"].(string)
			if role == "" {
				role = "user"
			}
			if role != "system" && role != "user" && role != "assistant" {
				return nil, fmt.Errorf("message %d: role %q", i+1, role)
			}
			msg := Message{Role: role}
			switch c := mm["content"].(type) {
			case string:
				t, err := text(c)
				if err != nil {
					return nil, err
				}
				msg.Parts = []Part{t}
			case []any:
				for _, x := range c {
					xm, _ := x.(map[string]any)
					if xm["type"] != "image" {
						t, err := text(fmt.Sprint(xm["text"]))
						if err != nil {
							return nil, err
						}
						msg.Parts = append(msg.Parts, t)
						continue
					}
					f := strings.TrimPrefix(render(fmt.Sprint(xm["file"]), vars), "file://")
					if !filepath.IsAbs(f) {
						f = filepath.Join(dir, f)
					}
					b, err := os.ReadFile(f)
					if err != nil {
						return nil, err
					}
					mt := mime.TypeByExtension(filepath.Ext(f))
					if mt == "" {
						mt = "image/png"
					}
					msg.Parts = append(msg.Parts, Part{Type: "image", Mime: mt, Data: b})
				}
			default:
				return nil, fmt.Errorf("message %d: content must be text or a list of parts", i+1)
			}
			out = append(out, msg)
		}
	default:
		return nil, fmt.Errorf("prompt must be text or a list of {role, content}")
	}
	if len(out) == 0 || out[len(out)-1].Role != "user" {
		return nil, fmt.Errorf("the last message must be from the user")
	}
	return out, nil
}

// matrixCombos returns every combination of matrix values, keys in sorted order.
func matrixCombos(m map[string][]string) []map[string]string {
	combos := []map[string]string{{}}
	for _, k := range slices.Sorted(maps.Keys(m)) {
		var next []map[string]string
		for _, c := range combos {
			for _, v := range m[k] {
				n := maps.Clone(c)
				n[k] = v
				next = append(next, n)
			}
		}
		combos = next
	}
	return combos
}

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(s, "-")
	return strings.Trim(s, "-")
}

func checkSlug(s string) error {
	if !slugRe.MatchString(s) {
		return fmt.Errorf("invalid name %q: use lowercase letters, digits, - and _", s)
	}
	return nil
}

func hashJSON(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:8])
}

// loadRef returns inline text, or file contents for "file://path" relative to dir.
func loadRef(dir, s string) (string, error) {
	p, ok := strings.CutPrefix(s, "file://")
	if !ok {
		return s, nil
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(dir, p)
	}
	b, err := os.ReadFile(p)
	return string(b), err
}

func loadYAML(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return strictYAML(path, b, v)
}

func loadYAMLLoose(path string, v any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := yaml.Unmarshal(b, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

func saveYAML(path string, v any) error {
	b, err := yaml.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// suiteDirOf finds the suite directory containing path (the nearest ancestor with suite.yaml).
func suiteDirOf(path string) string {
	abs, _ := filepath.Abs(path)
	for d := filepath.Dir(abs); filepath.Dir(d) != d; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, "suite.yaml")); err == nil {
			return d
		}
		if _, err := os.Stat(filepath.Join(d, projectFile)); err == nil {
			break
		}
	}
	return filepath.Dir(abs)
}

func loadExperiment(path string) (*Experiment, error) {
	var e Experiment
	if err := loadYAML(path, &e); err != nil {
		return nil, err
	}
	if e.Name == "" {
		e.Name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	e.suiteDir = suiteDirOf(path)
	e.Key = filepath.Base(e.suiteDir) + "/" + strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	var err error
	if e.project, err = findProject(e.suiteDir); err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(e.suiteDir, "suite.yaml")); err == nil {
		e.suite = &SuiteDef{}
		if err := loadYAML(filepath.Join(e.suiteDir, "suite.yaml"), e.suite); err != nil {
			return nil, err
		}
	}
	if e.Repeats == 0 && e.suite != nil {
		e.Repeats = e.suite.Repeats
	}
	if e.Repeats == 0 {
		e.Repeats = e.project.Defaults.Repeats
	}
	if e.Judge == "" && e.suite != nil {
		e.Judge = e.suite.Judge
	}
	if e.Judge == "" {
		e.Judge = e.project.Defaults.Judge
	}
	if e.Concurrency == 0 {
		e.Concurrency = 8
	}
	if len(e.Variants) == 0 {
		e.Variants = map[string]map[string]any{"A": {}}
	}
	e.DB = e.project.dbPath()
	return &e, nil
}

// decodeVariant merges project defaults, then layers left to right.
func (e *Experiment) decodeVariant(layers ...map[string]any) (Variant, error) {
	m := map[string]any{}
	if e.suite != nil {
		layers = append([]map[string]any{e.suite.Defaults}, layers...)
	}
	env := map[string]any{}
	for _, l := range layers {
		for k, v := range l {
			if em, ok := v.(map[string]any); ok && k == "env" {
				maps.Copy(env, em)
				v = env
			}
			m[k] = v
		}
	}
	shown := map[string]string{}
	if inline, ok := m["mcp"].(map[string]any); ok {
		var names []string
		for name, def := range inline {
			b, _ := yaml.Marshal(expandEnv(def))
			var srv MCPServer
			if err := strictYAML("mcp "+name, b, &srv); err != nil {
				return Variant{}, fmt.Errorf("mcp %s: %w", name, err)
			}
			key := name
			if cur, ok := e.project.MCP[name]; ok && hashJSON(cur) != hashJSON(srv) {
				key = name + "-" + hashJSON(srv)[:8]
			}
			if e.project.MCP == nil {
				e.project.MCP = map[string]MCPServer{}
			}
			e.project.MCP[key] = srv
			shown[key] = name
			names = append(names, key)
		}
		sort.Strings(names)
		m["mcp"] = names
	}
	b, _ := yaml.Marshal(expandEnv(m))
	var v Variant
	if err := strictYAML("variant", b, &v); err != nil {
		return v, err
	}
	v.mcpNames = shown
	if e.Model != "" {
		v.Model = e.Model
	}
	if v.Model == "" {
		v.Model = e.project.Defaults.Subject
	}
	if v.Temperature == nil {
		v.Temperature = e.project.Defaults.Temperature
	}
	if v.MaxTokens == 0 {
		v.MaxTokens = 16000
	}
	if v.MaxTurns == 0 {
		v.MaxTurns = 10
	}
	return v, nil
}

func (e *Experiment) variants() ([]RVariant, error) {
	names := make([]string, 0, len(e.Variants))
	for n := range e.Variants {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []RVariant
	for _, n := range names {
		v, err := e.decodeVariant(e.Baseline, e.Variants[n])
		if err != nil {
			return nil, fmt.Errorf("variant %s: %w", n, err)
		}
		if v.Effort == "default" {
			v.Effort = "" // overrides an inherited level; the model uses its own default
		}
		m, err := e.project.model(v.Model)
		if err != nil {
			return nil, fmt.Errorf("variant %s: %w", n, err)
		}
		sys, err := loadRef(e.suiteDir, v.System)
		if err != nil {
			return nil, fmt.Errorf("variant %s system prompt: %w", n, err)
		}
		ctx, err := loadRef(e.suiteDir, v.Context)
		if err != nil {
			return nil, fmt.Errorf("variant %s context: %w", n, err)
		}
		prompt := v.Prompt
		if ps, ok := prompt.(string); ok {
			if prompt, err = loadRef(e.suiteDir, ps); err != nil {
				return nil, fmt.Errorf("variant %s prompt: %w", n, err)
			}
		}
		parts := map[string]string{"system": hashJSON(sys), "context": hashJSON(ctx), "prompt": hashJSON(prompt)}
		if ctx != "" {
			sys = strings.TrimSpace(sys + "\n\n" + ctx)
		}
		servers := map[string]any{}
		var jobServers []JobServer
		for _, s := range v.MCP {
			srv, ok := e.project.MCP[s]
			if !ok {
				return nil, fmt.Errorf("variant %s: unknown MCP server %q", n, s)
			}
			servers[s] = []any{srv, fileHashes(e.project.dir(), srv.Command)}
			jobServers = append(jobServers, JobServer{Name: cmp.Or(v.mcpNames[s], s), Command: srv.Command, URL: srv.URL, Dir: e.project.dir()})
		}
		if v.Agent != "" && v.Agent != "claude-code" && v.Agent != "client" {
			return nil, fmt.Errorf("variant %s: agent %q is not claude-code or client", n, v.Agent)
		}
		if v.Format != "" {
			text, err := loadRef(e.suiteDir, v.Format)
			if err == nil {
				err = json.Unmarshal([]byte(text), &v.schema)
			}
			if err != nil {
				return nil, fmt.Errorf("variant %s response_format: %w", n, err)
			}
		}
		model := []any{m.Provider, m.BaseURL, m.APIModel, m.Region, m.Project, v.Model, v.Temperature, v.Effort, v.MaxTokens, v.MaxTurns, m.targetHash(), v.schema}
		if len(v.Args) > 0 || len(v.Env) > 0 || v.MaxCost != 0 || v.OnTimeout != "" {
			model = append(model, v.Args, v.Env, v.MaxCost, v.OnTimeout)
		}
		if v.Agent != "" {
			model = append(model, "agent", v.Agent, agentFlags(v.Agent))
		}
		if len(v.DenyPaths) > 0 || len(v.BashAllow) > 0 || v.Restricted {
			if v.Agent == "" {
				return nil, fmt.Errorf("variant %s: deny_paths, bash_allow and restricted need agent: claude-code or client", n)
			}
			for i, p := range v.DenyPaths {
				v.DenyPaths[i] = absPath(e.project.dir(), p)
			}
			model = append(model, "deny", v.DenyPaths, "bash", v.BashAllow)
			if v.Restricted {
				model = append(model, "restricted")
			}
		}
		if v.OnTimeout != "" && v.OnTimeout != "check" && v.OnTimeout != "error" {
			return nil, fmt.Errorf("variant %s: on_timeout %q is not check or error", n, v.OnTimeout)
		}
		h := hashJSON([]any{model, sys, servers, prompt})
		parts["model"] = hashJSON(model)
		parts["tools"] = hashJSON(servers)
		out = append(out, RVariant{Name: n, V: v, System: sys, Ctx: ctx, Prompt: v.Prompt, Hash: h, Parts: parts, MCP: jobServers})
	}
	return out, nil
}

// fileHashes hashes any command args that are files (e.g. stub fixtures) so fixture edits invalidate results.
func fileHashes(dir string, args []string) []string {
	var hs []string
	for _, a := range args {
		p := a
		if !filepath.IsAbs(p) {
			p = filepath.Join(dir, p)
		}
		if b, err := os.ReadFile(p); err == nil && len(b) < 64<<20 {
			h := sha256.Sum256(b)
			hs = append(hs, hex.EncodeToString(h[:8]))
		}
	}
	return hs
}

var envRe = regexp.MustCompile(`\$\{(\w+)(?::-([^}]*))?\}`)

func expandEnv(v any) any {
	switch x := v.(type) {
	case string:
		if !strings.Contains(x, "${") {
			return x
		}
		out := envRe.ReplaceAllStringFunc(x, func(m string) string {
			g := envRe.FindStringSubmatch(m)
			if val := os.Getenv(g[1]); val != "" {
				return val
			}
			return g[2]
		})
		if envRe.FindString(x) == x {
			var typed any
			if yaml.Unmarshal([]byte(out), &typed) == nil {
				switch typed.(type) {
				case int, float64, bool:
					return typed
				}
			}
		}
		return out
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			out[k] = expandEnv(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = expandEnv(e)
		}
		return out
	}
	return v
}

var varRe = regexp.MustCompile(`\{\{\s*([\w.-]+)\s*\}\}`)

func render(s string, vars map[string]string) string {
	return varRe.ReplaceAllStringFunc(s, func(m string) string {
		k := varRe.FindStringSubmatch(m)[1]
		if v, ok := vars[k]; ok {
			return v
		}
		return m
	})
}

func testPath(suiteDir, test string) string {
	if strings.HasSuffix(test, ".yaml") {
		return filepath.Join(suiteDir, test)
	}
	return filepath.Join(suiteDir, test+".yaml")
}

func (e *Experiment) cases() ([]RCase, error) {
	var out []RCase
	for _, t := range e.Tests {
		var td TestDef
		if err := loadYAML(testPath(e.suiteDir, t), &td); err != nil {
			return nil, err
		}
		test := strings.TrimSuffix(t, ".yaml")
		combos := matrixCombos(td.Matrix)
		for _, c := range td.Cases {
			if len(e.Tags) > 0 && !hasAny(c.Tags, e.Tags) {
				continue
			}
			base := map[string]string{"id": c.ID, "description": c.Description}
			for k, v := range c.Vars {
				val, err := loadRef(e.suiteDir, v)
				if err != nil {
					return nil, fmt.Errorf("%s/%s var %s: %w", test, c.ID, k, err)
				}
				base[k] = val
			}
			for _, combo := range combos {
				id, vars := c.ID, maps.Clone(base)
				if len(combo) > 0 {
					var vals []string
					for _, k := range slices.Sorted(maps.Keys(combo)) {
						vars[k] = combo[k]
						vals = append(vals, combo[k])
					}
					id = fmt.Sprintf("%s[%s]", c.ID, strings.Join(vals, ","))
					vars["id"] = id
				}
				var as []Assert
				var refs []string // grader files (scripts, schemas), so editing them regrades
				for _, a := range append(append([]Assert{}, td.Assert...), c.Assert...) {
					if a.Threshold != nil && slices.Contains([]string{"script", "checker", "webhook"}, a.Type) {
						return nil, fmt.Errorf("%s/%s: threshold on a %s assert: the grader's pass is the verdict", test, c.ID, a.Type)
					}
					if str, ok := a.Value.(string); ok {
						a.Value = render(str, vars)
						if p, ok := strings.CutPrefix(a.Value.(string), "file://"); ok {
							refs = append(refs, fileHashes(e.suiteDir, strings.Fields(p))...)
						}
					}
					if len(a.Inputs) > 0 {
						ins := make([]string, len(a.Inputs))
						for i, in := range a.Inputs {
							ins[i] = render(in, vars)
							refs = append(refs, ins[i], treeHash(absPath(e.suiteDir, ins[i])))
						}
						a.Inputs = ins
					}
					if len(a.Hidden) > 0 {
						hs := make([]FileMap, len(a.Hidden))
						for i, h := range a.Hidden {
							hs[i] = FileMap{From: render(h.From, vars), To: render(h.To, vars)}
							refs = append(refs, treeHash(absPath(e.suiteDir, hs[i].From)))
						}
						a.Hidden = hs
					}
					a.Expect = render(a.Expect, vars)
					if len(a.Args) > 0 {
						args := map[string]string{}
						for k, v := range a.Args {
							args[k] = render(v, vars)
						}
						a.Args = args
					}
					as = append(as, a)
				}
				rc := RCase{Test: test, ID: id, Description: c.Description, Tags: c.Tags, Vars: vars, Prompt: td.Prompt, Assert: as,
					Threshold: td.Threshold, Dir: e.suiteDir, GraderHash: hashJSON([]any{as, td.Threshold, e.Judge, e.project.Defaults.Embedding, refs})}
				if w := mergeWorkdir(td.Workdir, c.Workdir); w != nil {
					var err error
					if rc.Work, rc.WorkHash, err = resolveWork(e.suiteDir, w, vars); err != nil {
						return nil, fmt.Errorf("%s/%s workdir: %w", test, id, err)
					}
				}
				out = append(out, rc)
			}
		}
	}
	return out, nil
}

func hasAny(have, want []string) bool {
	for _, t := range want {
		if slices.Contains(have, t) {
			return true
		}
	}
	return false
}
