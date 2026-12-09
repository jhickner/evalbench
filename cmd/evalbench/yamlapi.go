package main

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type yamlFile struct {
	Slug string `json:"slug"`
	Path string `json:"path"`
	Text string `json:"text"`
}

type suiteYAML struct {
	Project     map[string]string `json:"project"`
	Suite       yamlFile          `json:"suite"`
	Name        string            `json:"name"`
	Tests       []yamlFile        `json:"tests"`
	Experiments []yamlFile        `json:"experiments"`
}

func readYAMLFile(pdir, path, slug string) (yamlFile, error) {
	b, err := os.ReadFile(path)
	rel, _ := filepath.Rel(pdir, path)
	return yamlFile{Slug: slug, Path: filepath.ToSlash(rel), Text: string(b)}, err
}

func loadSuiteYAML(pdir, sdir string) (*suiteYAML, error) {
	out := &suiteYAML{Tests: []yamlFile{}, Experiments: []yamlFile{}}
	var err error
	if out.Suite, err = readYAMLFile(pdir, filepath.Join(sdir, "suite.yaml"), filepath.Base(sdir)); err != nil {
		return nil, err
	}
	var def SuiteDef
	yaml.Unmarshal([]byte(out.Suite.Text), &def)
	out.Name = def.Name
	if out.Name == "" {
		out.Name = filepath.Base(sdir)
	}
	entries, _ := os.ReadDir(sdir)
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".yaml") || n == "suite.yaml" {
			continue
		}
		f, err := readYAMLFile(pdir, filepath.Join(sdir, n), strings.TrimSuffix(n, ".yaml"))
		if err != nil {
			return nil, err
		}
		var probe map[string]any
		if yaml.Unmarshal([]byte(f.Text), &probe) != nil {
			continue
		}
		if _, ok := probe["cases"]; !ok {
			continue
		}
		out.Tests = append(out.Tests, f)
	}
	exps, _ := filepath.Glob(filepath.Join(sdir, "experiments", "*.yaml"))
	sort.Strings(exps)
	for _, p := range exps {
		f, err := readYAMLFile(pdir, p, strings.TrimSuffix(filepath.Base(p), ".yaml"))
		if err != nil {
			return nil, err
		}
		out.Experiments = append(out.Experiments, f)
	}
	return out, nil
}

func validateTestText(name, text string) error {
	var td TestDef
	if err := strictYAML(name, []byte(text), &td); err != nil {
		return err
	}
	seen := map[string]bool{}
	for i := range td.Cases {
		if err := validateCase(&td.Cases[i]); err != nil {
			return err
		}
		if seen[td.Cases[i].ID] {
			return fmt.Errorf("duplicate case id %q", td.Cases[i].ID)
		}
		seen[td.Cases[i].ID] = true
	}
	return nil
}

func validateExperimentFile(path string) error {
	e, err := loadExperiment(path)
	if err != nil {
		return err
	}
	vs, err := e.variants()
	if err != nil {
		return err
	}
	cs, err := e.cases()
	if err != nil {
		return err
	}
	for i := 0; i < len(vs)*len(cs); i++ {
		if _, err := cs[i%len(cs)].job(&vs[i/len(cs)]); err != nil {
			return err
		}
	}
	return nil
}

func writeValidated(path, text string, check func(tmp string) error) error {
	tmp := strings.TrimSuffix(path, ".yaml") + ".saving.yaml"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return err
	}
	if err := check(tmp); err != nil {
		os.Remove(tmp)
		return errors.New(strings.ReplaceAll(err.Error(), tmp, filepath.Base(path)))
	}
	return os.Rename(tmp, path)
}

func experimentErrors(sd string) map[string]string {
	out := map[string]string{}
	exps, _ := filepath.Glob(filepath.Join(sd, "experiments", "*.yaml"))
	for _, p := range exps {
		if strings.HasSuffix(p, ".saving.yaml") {
			continue
		}
		if err := validateExperimentFile(p); err != nil {
			out[filepath.Base(p)] = err.Error()
		}
	}
	return out
}

func writeKeepingSuite(sd, path, text string, check func(tmp string) error) error {
	old, readErr := os.ReadFile(path)
	before := experimentErrors(sd)
	if err := writeValidated(path, text, check); err != nil {
		return err
	}
	after := experimentErrors(sd)
	names := make([]string, 0, len(after))
	for n := range after {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if _, was := before[n]; was {
			continue
		}
		if readErr == nil {
			os.WriteFile(path, old, 0o644)
		} else {
			os.Remove(path)
		}
		return fmt.Errorf("experiments/%s: %s", n, after[n])
	}
	return nil
}

func yamlRoutes(s *server, get func(string, func(*http.Request) (any, error)), write func(string, string, func(*http.Request) (any, error))) {
	get("/api/p/{p}/suites/{s}/yaml", func(r *http.Request) (any, error) {
		pd, err := s.pdir(r)
		if err != nil {
			return nil, err
		}
		sd, err := s.sdir(r)
		if err != nil {
			return nil, err
		}
		return loadSuiteYAML(pd, sd)
	})

	write("PUT", "/api/p/{p}/suites/{s}/yaml/{path...}", func(r *http.Request) (any, error) {
		sd, err := s.sdir(r)
		if err != nil {
			return nil, err
		}
		rel := r.PathValue("path")
		path, err := safeJoin(sd, rel)
		if err != nil || !strings.HasSuffix(path, ".yaml") {
			return nil, fmt.Errorf("invalid path %q", rel)
		}
		var req struct{ Text string }
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		switch {
		case rel == "suite.yaml":
			return nil, writeKeepingSuite(sd, path, req.Text, func(string) error {
				var def SuiteDef
				return strictYAML(rel, []byte(req.Text), &def)
			})
		case strings.HasPrefix(rel, "experiments/") && !strings.Contains(strings.TrimPrefix(rel, "experiments/"), "/"):
			return nil, writeValidated(path, req.Text, validateExperimentFile)
		case !strings.Contains(rel, "/"):
			return nil, writeKeepingSuite(sd, path, req.Text, func(string) error { return validateTestText(rel, req.Text) })
		}
		return nil, fmt.Errorf("invalid path %q", rel)
	})

	get("/api/p/{p}/yaml", func(r *http.Request) (any, error) {
		pd, err := s.pdir(r)
		if err != nil {
			return nil, err
		}
		return readYAMLFile(pd, filepath.Join(pd, projectFile), r.PathValue("p"))
	})

	write("PUT", "/api/p/{p}/yaml", func(r *http.Request) (any, error) {
		pd, err := s.pdir(r)
		if err != nil {
			return nil, err
		}
		var req struct{ Text string }
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		return nil, writeValidated(filepath.Join(pd, projectFile), req.Text, func(string) error {
			var p Project
			if err := strictYAML(projectFile, []byte(req.Text), &p); err != nil {
				return err
			}
			return p.validate()
		})
	})
}
