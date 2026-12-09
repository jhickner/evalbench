package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"evalbench/web"
)

type server struct {
	root string
	mu   sync.Mutex // serializes writes to workspace files
	mux  *http.ServeMux
}

var errNotFound = errors.New("not found")

func writeJSON(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, errNotFound) || errors.Is(err, fs.ErrNotExist) {
			code = http.StatusNotFound
		}
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	if v == nil {
		v = map[string]bool{"ok": true}
	}
	json.NewEncoder(w).Encode(v)
}

func decode(r *http.Request, v any) error {
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<20)).Decode(v); err != nil {
		return fmt.Errorf("bad request body: %w", err)
	}
	return nil
}

func (s *server) pdir(r *http.Request) (string, error) { return projectDir(s.root, r.PathValue("p")) }

func (s *server) sdir(r *http.Request) (string, error) {
	pd, err := s.pdir(r)
	if err != nil {
		return "", err
	}
	sd, err := suitePath(pd, r.PathValue("s"))
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(sd, "suite.yaml")); err != nil {
		return "", fmt.Errorf("suite %q: %w", r.PathValue("s"), errNotFound)
	}
	return sd, nil
}

func (s *server) expPath(r *http.Request) (string, error) {
	sd, err := s.sdir(r)
	if err != nil {
		return "", err
	}
	if err := checkSlug(r.PathValue("e")); err != nil {
		return "", err
	}
	return filepath.Join(sd, "experiments", r.PathValue("e")+".yaml"), nil
}

func (s *server) loadExp(r *http.Request) (*Experiment, error) {
	path, err := s.expPath(r)
	if err != nil {
		return nil, err
	}
	return loadExperiment(path)
}

func (s *server) idle(e *Experiment) error {
	st, err := openStore(e.DB)
	if err != nil {
		return err
	}
	defer st.db.Close()
	id, _, err := st.liveRun(e.Key)
	if err == nil && id != 0 {
		err = fmt.Errorf("stop run #%d before deleting", id)
	}
	return err
}

// saveExperiment validates by resolving arms and cases before replacing the file.
func saveExperiment(path string, ex *Experiment) error {
	if strings.TrimSpace(ex.Name) == "" {
		return fmt.Errorf("experiment name is required")
	}
	if len(ex.Tests) == 0 {
		return fmt.Errorf("pick at least one test")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := yaml.Marshal(ex)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	e, err := loadExperiment(tmp)
	var vs []RVariant
	var cs []RCase
	if err == nil {
		vs, err = e.variants()
	}
	if err == nil {
		cs, err = e.cases()
	}
	for i := 0; err == nil && i < len(vs)*len(cs); i++ {
		_, err = cs[i%len(cs)].job(&vs[i/len(cs)])
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

func casesWithYAML(td *TestDef) []map[string]any {
	out := []map[string]any{}
	for _, c := range td.Cases {
		b, _ := yaml.Marshal([]Case{c})
		out = append(out, map[string]any{"case": c, "yaml": string(b)})
	}
	return out
}

func serve(root, addr string) error {
	log.Printf("evalbench serving workspace %s on http://%s", root, addr)
	return http.ListenAndServe(addr, newMux(root))
}

func newMux(root string) http.Handler {
	s := &server{root: root}
	mux := http.NewServeMux()
	s.mux = mux
	// read handlers
	get := func(pattern string, f func(r *http.Request) (any, error)) {
		mux.HandleFunc("GET "+pattern, func(w http.ResponseWriter, r *http.Request) {
			v, err := f(r)
			writeJSON(w, v, err)
		})
	}
	// write handlers run under the workspace lock
	write := func(method, pattern string, f func(r *http.Request) (any, error)) {
		mux.HandleFunc(method+" "+pattern, func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			v, err := f(r)
			s.mu.Unlock()
			writeJSON(w, v, err)
		})
	}

	// projects

	get("/api/projects", func(r *http.Request) (any, error) { return listProjects(root), nil })

	write("POST", "/api/projects", func(r *http.Request) (any, error) {
		var req struct {
			Name     string `json:"name"`
			Code     string `json:"code"`
			CopyFrom string `json:"copy_from"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		id, err := createProject(root, strings.TrimSpace(req.Name), strings.TrimSpace(req.Code), req.CopyFrom)
		return map[string]string{"id": id}, err
	})

	get("/api/p/{p}", func(r *http.Request) (any, error) {
		pd, err := s.pdir(r)
		if err != nil {
			return nil, err
		}
		p, err := findProject(pd)
		if err != nil {
			return nil, err
		}
		suites, err := listSuites(pd)
		name := p.Name
		if name == "" {
			name = r.PathValue("p")
		}
		return map[string]any{"id": r.PathValue("p"), "name": name, "code": p.Code, "suites": suites}, err
	})

	get("/api/p/{p}/settings", func(r *http.Request) (any, error) {
		pd, err := s.pdir(r)
		if err != nil {
			return nil, err
		}
		p, err := findProject(pd)
		if err != nil {
			return nil, err
		}
		type modelOut struct {
			ModelConfig
			KeyEnv     string `json:"key_env"`
			KeyMissing bool   `json:"key_missing"`
		}
		models := []modelOut{}
		for _, m := range p.Models {
			models = append(models, modelOut{m, m.keyEnv(), m.KeyMissing()})
		}
		return map[string]any{"name": p.Name, "code": p.Code, "defaults": p.Defaults, "models": models, "mcp": p.MCP}, nil
	})

	write("PUT", "/api/p/{p}/settings", func(r *http.Request) (any, error) {
		pd, err := s.pdir(r)
		if err != nil {
			return nil, err
		}
		cur, err := findProject(pd)
		if err != nil {
			return nil, err
		}
		var p Project
		if err := decode(r, &p); err != nil {
			return nil, err
		}
		if p.Name == "" {
			p.Name = cur.Name
		}
		if p.Work == nil {
			p.Work = cur.Work
		}
		if p.DB == "" {
			p.DB = cur.DB
		}
		p.path = cur.path
		return nil, p.save()
	})

	// suites

	write("POST", "/api/p/{p}/suites", func(r *http.Request) (any, error) {
		pd, err := s.pdir(r)
		if err != nil {
			return nil, err
		}
		var req struct {
			Suite     SuiteDef `json:"suite"`
			FirstTest *struct {
				Name   string `json:"name"`
				Format string `json:"format"`
				Text   string `json:"text"`
			} `json:"first_test"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		if strings.TrimSpace(req.Suite.Name) == "" {
			return nil, fmt.Errorf("suite name is required")
		}
		slug := slugify(req.Suite.Name)
		sd, err := suitePath(pd, slug)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(sd); err == nil {
			return nil, fmt.Errorf("suite %s already exists", slug)
		}
		var first *TestDef
		var firstSlug string
		if ft := req.FirstTest; ft != nil {
			firstSlug = slugify(ft.Name)
			if err := checkSlug(firstSlug); err != nil || firstSlug == "suite" {
				return nil, fmt.Errorf("invalid test name %q", ft.Name)
			}
			cases, err := parseCases(ft.Format, ft.Text, firstSlug)
			if err != nil {
				return nil, err
			}
			first = &TestDef{Name: ft.Name, Prompt: defaultPrompt(cases), Cases: cases}
		}
		if err := saveYAML(filepath.Join(sd, "suite.yaml"), req.Suite); err != nil {
			return nil, err
		}
		if first != nil {
			if err := saveYAML(testPath(sd, firstSlug), first); err != nil {
				return nil, err
			}
		}
		return map[string]string{"slug": slug}, nil
	})

	get("/api/p/{p}/suites/{s}", func(r *http.Request) (any, error) {
		sd, err := s.sdir(r)
		if err != nil {
			return nil, err
		}
		var def SuiteDef
		err = loadYAML(filepath.Join(sd, "suite.yaml"), &def)
		return map[string]any{"slug": r.PathValue("s"), "suite": def, "files": suiteFiles(sd)}, err
	})

	write("PUT", "/api/p/{p}/suites/{s}", func(r *http.Request) (any, error) {
		sd, err := s.sdir(r)
		if err != nil {
			return nil, err
		}
		var def SuiteDef
		if err := decode(r, &def); err != nil {
			return nil, err
		}
		if strings.TrimSpace(def.Name) == "" {
			return nil, fmt.Errorf("suite name is required")
		}
		return nil, saveYAML(filepath.Join(sd, "suite.yaml"), def)
	})

	write("DELETE", "/api/p/{p}/suites/{s}", func(r *http.Request) (any, error) {
		sd, err := s.sdir(r)
		if err != nil {
			return nil, err
		}
		return nil, os.RemoveAll(sd)
	})

	get("/api/p/{p}/suites/{s}/files/{path...}", func(r *http.Request) (any, error) {
		sd, err := s.sdir(r)
		if err != nil {
			return nil, err
		}
		p, err := safeJoin(sd, r.PathValue("path"))
		if err != nil {
			return nil, err
		}
		b, err := os.ReadFile(p)
		if len(b) > 1<<20 {
			b = b[:1<<20]
		}
		return map[string]string{"path": r.PathValue("path"), "text": string(b)}, err
	})

	write("PUT", "/api/p/{p}/suites/{s}/files/{path...}", func(r *http.Request) (any, error) {
		sd, err := s.sdir(r)
		if err != nil {
			return nil, err
		}
		p, err := safeJoin(sd, r.PathValue("path"))
		if err != nil {
			return nil, err
		}
		if strings.HasSuffix(p, ".yaml") {
			return nil, fmt.Errorf("YAML files are managed through the suite, test and experiment editors")
		}
		var req struct{ Text string }
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return nil, err
		}
		return nil, os.WriteFile(p, []byte(req.Text), 0o644)
	})

	// tests

	write("POST", "/api/p/{p}/suites/{s}/tests", func(r *http.Request) (any, error) {
		sd, err := s.sdir(r)
		if err != nil {
			return nil, err
		}
		var req struct {
			Test   TestDef `json:"test"`
			Format string  `json:"format"`
			Text   string  `json:"text"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		slug := slugify(req.Test.Name)
		if err := checkSlug(slug); err != nil || slug == "suite" {
			return nil, fmt.Errorf("invalid test name %q", req.Test.Name)
		}
		path := testPath(sd, slug)
		if _, err := os.Stat(path); err == nil {
			return nil, fmt.Errorf("test %s already exists", slug)
		}
		req.Test.Cases = nil
		if req.Text != "" {
			cases, err := parseCases(req.Format, req.Text, slug)
			if err != nil {
				return nil, err
			}
			req.Test.Cases = cases
		}
		if req.Test.Cases == nil {
			req.Test.Cases = []Case{}
		}
		if p, ok := req.Test.Prompt.(string); req.Test.Prompt == nil || ok && strings.TrimSpace(p) == "" {
			req.Test.Prompt = defaultPrompt(req.Test.Cases)
		}
		return map[string]string{"slug": slug}, saveYAML(path, req.Test)
	})

	get("/api/p/{p}/suites/{s}/tests/{t}", func(r *http.Request) (any, error) {
		sd, err := s.sdir(r)
		if err != nil {
			return nil, err
		}
		td, path, err := loadTest(sd, r.PathValue("t"))
		if err != nil {
			return nil, err
		}
		rel, _ := filepath.Rel(filepath.Dir(filepath.Dir(sd)), path) // relative to the project dir
		rel = filepath.ToSlash(rel)
		meta := *td
		meta.Cases = nil
		return map[string]any{"slug": r.PathValue("t"), "path": rel, "test": meta, "cases": casesWithYAML(td)}, nil
	})

	// mutateTest loads a test, applies f, and saves it.
	mutateTest := func(r *http.Request, f func(td *TestDef) (any, error)) (any, error) {
		sd, err := s.sdir(r)
		if err != nil {
			return nil, err
		}
		td, path, err := loadTest(sd, r.PathValue("t"))
		if err != nil {
			return nil, err
		}
		v, err := f(td)
		if err != nil {
			return nil, err
		}
		return v, saveYAML(path, td)
	}

	write("PUT", "/api/p/{p}/suites/{s}/tests/{t}", func(r *http.Request) (any, error) {
		return mutateTest(r, func(td *TestDef) (any, error) {
			var meta TestDef
			if err := decode(r, &meta); err != nil {
				return nil, err
			}
			if strings.TrimSpace(meta.Name) == "" {
				return nil, fmt.Errorf("test name is required")
			}
			td.Name, td.Description, td.Prompt, td.Matrix, td.Assert, td.Threshold = meta.Name, meta.Description, meta.Prompt, meta.Matrix, meta.Assert, meta.Threshold
			return nil, nil
		})
	})

	write("DELETE", "/api/p/{p}/suites/{s}/tests/{t}", func(r *http.Request) (any, error) {
		sd, err := s.sdir(r)
		if err != nil {
			return nil, err
		}
		_, path, err := loadTest(sd, r.PathValue("t"))
		if err != nil {
			return nil, err
		}
		return nil, os.Remove(path)
	})

	write("POST", "/api/p/{p}/suites/{s}/tests/{t}/cases", func(r *http.Request) (any, error) {
		return mutateTest(r, func(td *TestDef) (any, error) {
			var c Case
			if err := decode(r, &c); err != nil {
				return nil, err
			}
			return map[string]string{"id": c.ID}, upsertCase(td, "", c)
		})
	})

	write("PUT", "/api/p/{p}/suites/{s}/tests/{t}/cases/{id}", func(r *http.Request) (any, error) {
		return mutateTest(r, func(td *TestDef) (any, error) {
			var c Case
			if r.URL.Query().Get("format") == "yaml" {
				b, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
				if err != nil {
					return nil, err
				}
				var cs []Case
				if err := strictYAML("YAML", b, &cs); err != nil {
					return nil, err
				}
				if len(cs) != 1 {
					return nil, fmt.Errorf("YAML must contain exactly one case")
				}
				c = cs[0]
			} else if err := decode(r, &c); err != nil {
				return nil, err
			}
			return map[string]string{"id": c.ID}, upsertCase(td, r.PathValue("id"), c)
		})
	})

	write("DELETE", "/api/p/{p}/suites/{s}/tests/{t}/cases/{id}", func(r *http.Request) (any, error) {
		return mutateTest(r, func(td *TestDef) (any, error) {
			n := len(td.Cases)
			td.Cases = slices.DeleteFunc(td.Cases, func(c Case) bool { return c.ID == r.PathValue("id") })
			if len(td.Cases) == n {
				return nil, fmt.Errorf("case %q: %w", r.PathValue("id"), errNotFound)
			}
			return nil, nil
		})
	})

	write("POST", "/api/p/{p}/suites/{s}/tests/{t}/import", func(r *http.Request) (any, error) {
		return mutateTest(r, func(td *TestDef) (any, error) {
			var req struct{ Format, Text string }
			if err := decode(r, &req); err != nil {
				return nil, err
			}
			cases, err := parseCases(req.Format, req.Text, r.PathValue("t"))
			if err != nil {
				return nil, err
			}
			added, replaced := importCases(td, cases)
			return map[string]int{"added": added, "replaced": replaced}, nil
		})
	})

	// experiments

	write("POST", "/api/p/{p}/suites/{s}/experiments", func(r *http.Request) (any, error) {
		sd, err := s.sdir(r)
		if err != nil {
			return nil, err
		}
		var ex Experiment
		if err := decode(r, &ex); err != nil {
			return nil, err
		}
		slug := slugify(ex.Name)
		if err := checkSlug(slug); err != nil {
			return nil, err
		}
		path := filepath.Join(sd, "experiments", slug+".yaml")
		if _, err := os.Stat(path); err == nil {
			return nil, fmt.Errorf("experiment %s already exists", slug)
		}
		return map[string]string{"slug": slug}, saveExperiment(path, &ex)
	})

	get("/api/p/{p}/suites/{s}/experiments/{e}", func(r *http.Request) (any, error) {
		path, err := s.expPath(r)
		if err != nil {
			return nil, err
		}
		var ex Experiment
		err = loadYAML(path, &ex)
		return map[string]any{"slug": r.PathValue("e"), "experiment": ex}, err
	})

	write("PUT", "/api/p/{p}/suites/{s}/experiments/{e}", func(r *http.Request) (any, error) {
		path, err := s.expPath(r)
		if err != nil {
			return nil, err
		}
		if _, err := os.Stat(path); err != nil {
			return nil, err
		}
		var ex Experiment
		if err := decode(r, &ex); err != nil {
			return nil, err
		}
		return nil, saveExperiment(path, &ex)
	})

	write("DELETE", "/api/p/{p}/suites/{s}/experiments/{e}", func(r *http.Request) (any, error) {
		path, err := s.expPath(r)
		if err != nil {
			return nil, err
		}
		if e, err := loadExperiment(path); err == nil {
			if err := s.idle(e); err != nil {
				return nil, err
			}
		}
		return nil, os.Remove(path)
	})

	get("/api/p/{p}/suites/{s}/experiments/{e}/report", func(r *http.Request) (any, error) {
		path, err := s.expPath(r)
		if err != nil {
			return nil, err
		}
		e, err := loadExperiment(path)
		if err != nil {
			return nil, err
		}
		rep, err := buildReport(e, RunOpts{})
		if err != nil {
			return nil, err
		}
		labels, err := labelReports(e)
		if err != nil {
			return nil, err
		}
		ls, err := liveState(e)
		if err != nil {
			return nil, err
		}
		return map[string]any{"report": rep, "labels": labels, "running": ls["running"], "live": ls["live"], "hypothesis": e.Hypothesis}, nil
	})

	get("/api/p/{p}/suites/{s}/experiments/{e}/live", func(r *http.Request) (any, error) {
		e, err := s.loadExp(r)
		if err != nil {
			return nil, err
		}
		return liveState(e)
	})

	get("/api/p/{p}/suites/{s}/experiments/{e}/runs", func(r *http.Request) (any, error) {
		e, err := s.loadExp(r)
		if err != nil {
			return nil, err
		}
		return listRuns(e)
	})

	get("/api/p/{p}/suites/{s}/experiments/{e}/runs/{id}", func(r *http.Request) (any, error) {
		e, err := s.loadExp(r)
		if err != nil {
			return nil, err
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("run id: %w", errNotFound)
		}
		d, err := runDetail(e, id)
		if err == nil && r.URL.Query().Get("lite") != "" {
			for i := range d.Results {
				d.Results[i].Calls = ""
				d.Results[i].Answer = ""
				if len(d.Results[i].Output) > 200 {
					d.Results[i].Output = d.Results[i].Output[:200]
				}
			}
		}
		return d, err
	})

	write("DELETE", "/api/p/{p}/suites/{s}/experiments/{e}/runs/{id}", func(r *http.Request) (any, error) {
		e, err := s.loadExp(r)
		if err != nil {
			return nil, err
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("run id: %w", errNotFound)
		}
		if err := s.idle(e); err != nil {
			return nil, err
		}
		st, err := openStore(e.DB)
		if err != nil {
			return nil, err
		}
		defer st.db.Close()
		return nil, st.DeleteRun(e.Key, id)
	})

	// pin a run as the experiment's baseline; DELETE unpins
	pin := func(r *http.Request) (any, error) {
		e, err := s.loadExp(r)
		if err != nil {
			return nil, err
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("run id: %w", errNotFound)
		}
		if r.Method == "DELETE" {
			id = 0
		}
		st, err := openStore(e.DB)
		if err != nil {
			return nil, err
		}
		defer st.db.Close()
		return nil, st.Pin(e.Key, id)
	}
	write("POST", "/api/p/{p}/suites/{s}/experiments/{e}/runs/{id}/pin", pin)
	write("DELETE", "/api/p/{p}/suites/{s}/experiments/{e}/runs/{id}/pin", pin)

	mux.HandleFunc("POST /api/p/{p}/suites/{s}/experiments/{e}/run", func(w http.ResponseWriter, r *http.Request) {
		v, err := s.startRun(r)
		writeJSON(w, v, err)
	})

	write("POST", "/api/p/{p}/suites/{s}/experiments/{e}/stop", func(r *http.Request) (any, error) {
		e, err := s.loadExp(r)
		if err != nil {
			return nil, err
		}
		st, err := openStore(e.DB)
		if err != nil {
			return nil, err
		}
		defer st.db.Close()
		return nil, st.stopRuns(e.Key)
	})

	write("POST", "/api/p/{p}/suites/{s}/experiments/{e}/concurrency", func(r *http.Request) (any, error) {
		e, err := s.loadExp(r)
		if err != nil {
			return nil, err
		}
		var req struct {
			Model string `json:"model"`
			Limit int    `json:"limit"`
		}
		if err := decode(r, &req); err != nil {
			return nil, err
		}
		st, err := openStore(e.DB)
		if err != nil {
			return nil, err
		}
		defer st.db.Close()
		ms, err := st.setConcurrency(e.Key, req.Model, req.Limit)
		return map[string]any{"models": ms}, err
	})

	get("/api/p/{p}/suites/{s}/experiments/{e}/cases/{t}/{id}", func(r *http.Request) (any, error) {
		path, err := s.expPath(r)
		if err != nil {
			return nil, err
		}
		e, err := loadExperiment(path)
		if err != nil {
			return nil, err
		}
		return caseRuns(e, r.PathValue("t"), r.PathValue("id"))
	})

	yamlRoutes(s, get, write)
	viewerRoutes(s, get)
	srcRoutes(s, get)
	refRoutes(s, get)

	dist, _ := fs.Sub(web.Dist, "dist")
	mux.Handle("/", http.FileServerFS(dist))

	return mux
}

func (s *server) startRun(r *http.Request) (any, error) {
	path, err := s.expPath(r)
	if err != nil {
		return nil, err
	}
	e, err := loadExperiment(path)
	if err != nil {
		return nil, err
	}
	var opts RunOpts
	if err := decode(r, &struct {
		Limit    *int      `json:"limit"`
		Fresh    *bool     `json:"fresh"`
		Sample   *int      `json:"sample"`
		Tags     *[]string `json:"tags"`
		Failures *bool     `json:"failures"`
		Variants *[]string `json:"variants"`
		Cases    *[]string `json:"cases"`
		Retry    *int64    `json:"retry"`
	}{&opts.Limit, &opts.Fresh, &opts.Sample, &opts.Tags, &opts.Failures, &opts.Variants, &opts.Cases, &opts.Retry}); err != nil {
		return nil, err
	}
	id, err := launchRun(path, e, opts)
	if err != nil {
		return nil, err
	}
	return map[string]any{"started": true, "run_id": id}, nil
}
