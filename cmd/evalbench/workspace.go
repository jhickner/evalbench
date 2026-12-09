package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// A workspace is a directory whose subdirectories holding evalbench.yaml are projects.

type ProjectInfo struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Code   string `json:"code"`
	Models int    `json:"models"`
}

type TestSummary struct {
	Slug        string   `json:"slug"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Cases       int      `json:"cases"`
	Graders     []string `json:"graders"`
	Modified    string   `json:"modified"`
}

type ExpSummary struct {
	Slug       string   `json:"slug"`
	Name       string   `json:"name"`
	Hypothesis string   `json:"hypothesis"`
	Arms       int      `json:"arms"`
	Tests      []string `json:"tests"`
	Modified   string   `json:"modified"`
}

type SuiteSummary struct {
	Slug string `json:"slug"`
	SuiteDef
	Tests       []TestSummary `json:"tests"`
	Experiments []ExpSummary  `json:"experiments"`
}

func listProjects(root string) []ProjectInfo {
	var out []ProjectInfo
	ents, _ := os.ReadDir(root)
	for _, e := range ents {
		path := filepath.Join(root, e.Name(), projectFile)
		if st, err := os.Stat(filepath.Join(root, e.Name())); err != nil || !st.IsDir() || checkSlug(e.Name()) != nil {
			continue
		}
		if _, err := os.Stat(path); err != nil {
			continue
		}
		p := &Project{}
		if loadYAMLLoose(path, p) != nil {
			continue
		}
		n := 0
		for _, m := range p.Models {
			if m.Enabled {
				n++
			}
		}
		name := p.Name
		if name == "" {
			name = e.Name()
		}
		out = append(out, ProjectInfo{ID: e.Name(), Name: name, Code: p.Code, Models: n})
	}
	return out
}

func projectDir(root, id string) (string, error) {
	if err := checkSlug(id); err != nil {
		return "", err
	}
	d := filepath.Join(root, id)
	if _, err := os.Stat(filepath.Join(d, projectFile)); err != nil {
		return "", fmt.Errorf("no project %q", id)
	}
	if r, err := filepath.EvalSymlinks(d); err == nil {
		d = r
	}
	return d, nil
}

// createProject copies models, defaults and MCP servers from copyFrom (a project id) or built-in defaults.
func createProject(root, name, code, copyFrom string) (string, error) {
	id := slugify(name)
	if err := checkSlug(id); err != nil {
		return "", err
	}
	dir := filepath.Join(root, id)
	if _, err := os.Stat(dir); err == nil {
		return "", fmt.Errorf("%s already exists", dir)
	}
	p := defaultProject()
	if copyFrom != "" {
		src, err := projectDir(root, copyFrom)
		if err != nil {
			return "", err
		}
		if p, err = findProject(src); err != nil {
			return "", err
		}
	}
	p.Name, p.Code, p.path = name, code, filepath.Join(dir, projectFile)
	if err := os.MkdirAll(filepath.Join(dir, "suites"), 0o755); err != nil {
		return "", err
	}
	return id, p.save()
}

func suitePath(pdir, suite string) (string, error) {
	if err := checkSlug(suite); err != nil {
		return "", err
	}
	return filepath.Join(pdir, "suites", suite), nil
}

func modTime(path string) string {
	if fi, err := os.Stat(path); err == nil {
		return fi.ModTime().Format(time.RFC3339)
	}
	return ""
}

func graderLabels(as []Assert) []string {
	var out []string
	for _, a := range as {
		l := a.Type
		if a.Path != "" {
			l += " " + a.Path
		}
		out = append(out, l)
	}
	return out
}

func listSuites(pdir string) ([]SuiteSummary, error) {
	ents, err := os.ReadDir(filepath.Join(pdir, "suites"))
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	var out []SuiteSummary
	for _, e := range ents {
		sdir := filepath.Join(pdir, "suites", e.Name())
		var def SuiteDef
		if !e.IsDir() || loadYAMLLoose(filepath.Join(sdir, "suite.yaml"), &def) != nil {
			continue
		}
		s := SuiteSummary{Slug: e.Name(), SuiteDef: def}
		files, _ := filepath.Glob(filepath.Join(sdir, "*.yaml"))
		for _, f := range files {
			slug := strings.TrimSuffix(filepath.Base(f), ".yaml")
			if slug == "suite" {
				continue
			}
			var td TestDef
			if loadYAMLLoose(f, &td) != nil {
				continue
			}
			s.Tests = append(s.Tests, TestSummary{slug, td.Name, td.Description, len(td.Cases), graderLabels(td.Assert), modTime(f)})
		}
		exps, _ := filepath.Glob(filepath.Join(sdir, "experiments", "*.yaml"))
		for _, f := range exps {
			var ex Experiment
			if loadYAMLLoose(f, &ex) != nil {
				continue
			}
			s.Experiments = append(s.Experiments, ExpSummary{strings.TrimSuffix(filepath.Base(f), ".yaml"), ex.Name, ex.Hypothesis, max(1, len(ex.Variants)), ex.Tests, modTime(f)})
		}
		out = append(out, s)
	}
	return out, nil
}

// suiteFiles lists non-YAML files in a suite (prompts, context, tickets) for file pickers.
func suiteFiles(sdir string) []string {
	var out []string
	filepath.WalkDir(sdir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == "experiments" || strings.HasPrefix(d.Name(), ".")) && p != sdir {
			return filepath.SkipDir
		}
		if !d.IsDir() && !strings.HasSuffix(p, ".yaml") && !strings.HasSuffix(p, ".tmp") {
			rel, _ := filepath.Rel(sdir, p)
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// safeJoin joins a user-supplied relative path onto dir, rejecting escapes.
func safeJoin(dir, rel string) (string, error) {
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if r, err := filepath.Rel(dir, p); err != nil || r == "." || strings.HasPrefix(r, "..") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("invalid path %q", rel)
	}
	return p, nil
}

func loadTest(sdir, test string) (*TestDef, string, error) {
	if err := checkSlug(test); err != nil {
		return nil, "", err
	}
	path := testPath(sdir, test)
	var td TestDef
	if err := loadYAML(path, &td); err != nil {
		return nil, "", err
	}
	return &td, path, nil
}

func validateCase(c *Case) error {
	c.ID = strings.TrimSpace(c.ID)
	if c.ID == "" {
		return fmt.Errorf("case id is required")
	}
	for _, a := range c.Assert {
		if a.Type == "" {
			return fmt.Errorf("case %s: assertion type is required", c.ID)
		}
	}
	return nil
}

// upsertCase replaces the case with id oldID (or appends when oldID is empty) and enforces unique ids.
func upsertCase(td *TestDef, oldID string, c Case) error {
	if err := validateCase(&c); err != nil {
		return err
	}
	i := slices.IndexFunc(td.Cases, func(x Case) bool { return x.ID == oldID })
	if oldID != "" && i < 0 {
		return fmt.Errorf("no case %q", oldID)
	}
	for j, x := range td.Cases {
		if x.ID == c.ID && j != i {
			return fmt.Errorf("case id %q already exists", c.ID)
		}
	}
	if i < 0 {
		td.Cases = append(td.Cases, c)
	} else {
		td.Cases[i] = c
	}
	return nil
}

// parseCases reads CSV (header row) or JSONL. Columns id, description, difficulty, tags are recognized;
// every other column becomes a var. Rows without an id get one from prefix and row number.
func parseCases(format, text, prefix string) ([]Case, error) {
	var rows []map[string]string
	switch format {
	case "csv":
		recs, err := csv.NewReader(strings.NewReader(text)).ReadAll()
		if err != nil {
			return nil, err
		}
		if len(recs) < 2 {
			return nil, fmt.Errorf("CSV needs a header row and at least one data row")
		}
		for _, r := range recs[1:] {
			row := map[string]string{}
			for i, h := range recs[0] {
				if i < len(r) {
					row[strings.TrimSpace(h)] = r[i]
				}
			}
			rows = append(rows, row)
		}
	case "jsonl":
		for n, line := range bytes.Split([]byte(text), []byte("\n")) {
			if len(bytes.TrimSpace(line)) == 0 {
				continue
			}
			var obj map[string]any
			if err := json.Unmarshal(line, &obj); err != nil {
				return nil, fmt.Errorf("line %d: %w", n+1, err)
			}
			row := map[string]string{}
			for k, v := range obj {
				if s, ok := v.(string); ok {
					row[k] = s
				} else if arr, ok := v.([]any); ok && k == "tags" {
					var ts []string
					for _, t := range arr {
						ts = append(ts, fmt.Sprint(t))
					}
					row[k] = strings.Join(ts, ",")
				} else {
					b, _ := json.Marshal(v)
					row[k] = string(b)
				}
			}
			rows = append(rows, row)
		}
	default:
		return nil, fmt.Errorf("unknown format %q (csv or jsonl)", format)
	}
	var out []Case
	for i, row := range rows {
		c := Case{ID: row["id"], Description: row["description"], Difficulty: row["difficulty"], Vars: map[string]string{}}
		if c.ID == "" {
			c.ID = fmt.Sprintf("%s-%04d", prefix, i+1)
		}
		for _, t := range strings.Split(row["tags"], ",") {
			if t = strings.TrimSpace(t); t != "" {
				c.Tags = append(c.Tags, t)
			}
		}
		if w, ok := row["workdir"]; ok {
			c.Workdir = &Workdir{}
			if err := json.Unmarshal([]byte(w), c.Workdir); err != nil {
				return nil, fmt.Errorf("case %s workdir: %w", c.ID, err)
			}
		}
		for k, v := range row {
			if k != "id" && k != "description" && k != "difficulty" && k != "tags" && k != "workdir" && k != "" {
				c.Vars[k] = v
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// importCases merges cases into td; existing ids are replaced. Returns added and replaced counts.
func importCases(td *TestDef, cases []Case) (added, replaced int) {
	for _, c := range cases {
		if i := slices.IndexFunc(td.Cases, func(x Case) bool { return x.ID == c.ID }); i >= 0 {
			td.Cases[i] = c
			replaced++
		} else {
			td.Cases = append(td.Cases, c)
			added++
		}
	}
	return
}

// defaultPrompt builds a user-message template listing each input var, for imported tests without a prompt.
func defaultPrompt(cases []Case) string {
	if len(cases) == 0 {
		return ""
	}
	var keys []string
	for k := range cases[0].Vars {
		if k != "expected" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%s:\n{{%s}}\n\n", k, k)
	}
	return strings.TrimSpace(b.String())
}
