package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

type RefCheck struct {
	Test    string      `json:"test"`
	CaseID  string      `json:"case_id"`
	Hash    string      `json:"hash"`
	At      string      `json:"at"`
	Pass    bool        `json:"pass"`
	Error   string      `json:"error,omitempty"`
	Grades  []Grade     `json:"grades"`
	Skipped []string    `json:"skipped,omitempty"`
	Files   []FileEntry `json:"files"`
	CheckMS int64       `json:"check_ms"`
}

type RefStatus struct {
	Test   string    `json:"test"`
	CaseID string    `json:"case_id"`
	Files  []string  `json:"files"`
	Hash   string    `json:"hash"`
	Check  *RefCheck `json:"check"`
	Stale  bool      `json:"stale,omitempty"`
	Error  string    `json:"error,omitempty"`
}

type refFile struct {
	Path   string
	Abs    string
	Render bool
}

func refGraded(t string) bool {
	return t == "checker" || t == "script" || t == "webhook"
}

func suiteTests(sd string) []string {
	var out []string
	files, _ := filepath.Glob(filepath.Join(sd, "*.yaml"))
	for _, f := range files {
		slug := strings.TrimSuffix(filepath.Base(f), ".yaml")
		if slug == "suite" {
			continue
		}
		var probe map[string]any
		if loadYAML(f, &probe) != nil {
			continue
		}
		if _, ok := probe["cases"]; ok {
			out = append(out, slug)
		}
	}
	return out
}

func suiteScope(sd string, tests []string) (*Experiment, error) {
	p, err := findProject(sd)
	if err != nil {
		return nil, err
	}
	if tests == nil {
		tests = suiteTests(sd)
	}
	e := &Experiment{Name: filepath.Base(sd), Tests: tests, suiteDir: sd, project: p, DB: p.dbPath(), Key: filepath.Base(sd)}
	if _, err := os.Stat(filepath.Join(sd, "suite.yaml")); err == nil {
		e.suite = &SuiteDef{}
		if err := loadYAML(filepath.Join(sd, "suite.yaml"), e.suite); err != nil {
			return nil, err
		}
		e.Judge = e.suite.Judge
	}
	if e.Judge == "" {
		e.Judge = p.Defaults.Judge
	}
	return e, nil
}

func refScope(arg string) (*Experiment, error) {
	abs, err := filepath.Abs(arg)
	if err != nil {
		return nil, err
	}
	if info, err := os.Stat(abs); err != nil {
		return nil, err
	} else if info.IsDir() {
		return suiteScope(abs, nil)
	}
	var probe map[string]any
	if err := loadYAML(abs, &probe); err != nil {
		return nil, err
	}
	sd := suiteDirOf(abs)
	if _, ok := probe["cases"]; ok {
		return suiteScope(sd, []string{strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))})
	}
	e, err := loadExperiment(abs)
	if err != nil {
		return nil, err
	}
	return suiteScope(sd, e.Tests)
}

func refFiles(c RCase) ([]refFile, error) {
	var out []refFile
	for _, m := range c.Work.Reference {
		info, err := os.Stat(m.From)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			to := m.To
			if to == "." {
				to = filepath.Base(m.From)
			}
			out = append(out, refFile{to, m.From, m.Render})
			continue
		}
		err = filepath.WalkDir(m.From, func(q string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !d.Type().IsRegular() {
				return err
			}
			rel, _ := filepath.Rel(m.From, q)
			out = append(out, refFile{path.Join(m.To, filepath.ToSlash(rel)), q, m.Render})
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	slices.SortStableFunc(out, func(a, b refFile) int { return strings.Compare(a.Path, b.Path) })
	return slices.CompactFunc(out, func(a, b refFile) bool { return a.Path == b.Path }), nil
}

func (f refFile) read(vars map[string]string) ([]byte, error) {
	b, err := os.ReadFile(f.Abs)
	if err == nil && f.Render {
		b = []byte(render(string(b), vars))
	}
	return b, err
}

func refHash(c RCase) string {
	var trees []string
	for _, m := range c.Work.Reference {
		trees = append(trees, m.To, treeHash(m.From))
	}
	return hashJSON([]any{c.WorkHash, c.GraderHash, trees})
}

func refTable(st *Store) error {
	_, err := st.db.Exec(`CREATE TABLE IF NOT EXISTS ref_checks (suite TEXT, test TEXT, case_id TEXT, hash TEXT, at TEXT, pass INTEGER,
		error TEXT, grades TEXT, skipped TEXT, files TEXT, check_ms INTEGER, PRIMARY KEY (suite, test, case_id))`)
	return err
}

func putRefCheck(st *Store, suite string, rc RefCheck) error {
	if err := refTable(st); err != nil {
		return err
	}
	g, _ := json.Marshal(rc.Grades)
	sk, _ := json.Marshal(rc.Skipped)
	f, _ := json.Marshal(rc.Files)
	_, err := st.db.Exec(`INSERT OR REPLACE INTO ref_checks (suite, test, case_id, hash, at, pass, error, grades, skipped, files, check_ms)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, suite, rc.Test, rc.CaseID, rc.Hash, rc.At, rc.Pass, rc.Error, string(g), string(sk), string(f), rc.CheckMS)
	return err
}

func refChecks(st *Store, suite string) (map[string]RefCheck, error) {
	out := map[string]RefCheck{}
	var n int
	if err := st.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE name='ref_checks'`).Scan(&n); err != nil || n == 0 {
		return out, err
	}
	rows, err := st.db.Query(`SELECT test, case_id, hash, at, pass, error, grades, skipped, files, check_ms FROM ref_checks WHERE suite=?`, suite)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var rc RefCheck
		var g, sk, f string
		if err := rows.Scan(&rc.Test, &rc.CaseID, &rc.Hash, &rc.At, &rc.Pass, &rc.Error, &g, &sk, &f, &rc.CheckMS); err != nil {
			return nil, err
		}
		json.Unmarshal([]byte(g), &rc.Grades)
		json.Unmarshal([]byte(sk), &rc.Skipped)
		json.Unmarshal([]byte(f), &rc.Files)
		out[rc.Test+"/"+rc.CaseID] = rc
	}
	return out, rows.Err()
}

func checkReference(ctx context.Context, e *Experiment, c RCase, root string) (rc RefCheck) {
	rc = RefCheck{Test: c.Test, CaseID: c.ID, Hash: refHash(c), At: now(), Grades: []Grade{}, Files: []FileEntry{}}
	t0 := time.Now()
	defer func() { rc.CheckMS = time.Since(t0).Milliseconds() }()
	dir, err := os.MkdirTemp(root, "ref-"+safeName(c.Test+"-"+c.ID)+"-")
	if err != nil {
		rc.Error = "setup: " + err.Error()
		return rc
	}
	defer os.RemoveAll(dir)
	work := filepath.Join(dir, "work")
	starter, err := prepareWork(ctx, work, filepath.Join(dir, "setup-home"), filepath.Join(dir, "setup.log"), &c, e.project.passEnv())
	if err != nil {
		rc.Error = "setup: " + err.Error()
		return rc
	}
	refs, err := materialize(work, c.Work.Reference, c.Vars)
	if err != nil {
		rc.Error = "reference: " + err.Error()
		return rc
	}
	if len(refs) == 0 {
		rc.Error = "reference: no files"
		return rc
	}
	for _, f := range refs {
		f.Status = "reference"
		rc.Files = append(rc.Files, f)
	}
	files, _ := capture(work, starter, c.Work)
	cc := c
	cc.Assert = nil
	for _, a := range c.Assert {
		if refGraded(a.Type) {
			cc.Assert = append(cc.Assert, a)
		} else {
			rc.Skipped = append(rc.Skipped, a.Type)
		}
	}
	if len(cc.Assert) == 0 {
		rc.Error = "no checker, script or webhook assert grades this test's files"
		return rc
	}
	passEnv := e.project.passEnv()
	te := &taskEnv{jobDir: dir, workdir: work, starter: starter, work: files, passEnv: passEnv, limits: c.Work.Limits}
	r := Result{Test: c.Test, CaseID: c.ID}
	gradeInto(ctx, &r, &RVariant{}, &cc, nil, &graders{passEnv: passEnv}, te)
	rc.Pass, rc.Error = r.Pass && r.Error == "", r.Error
	json.Unmarshal([]byte(r.Grades), &rc.Grades)
	if rc.Grades == nil {
		rc.Grades = []Grade{}
	}
	return rc
}

func refCases(e *Experiment, only []string) ([]RCase, error) {
	cs, err := e.cases()
	if err != nil {
		return nil, err
	}
	var out []RCase
	for _, c := range cs {
		if c.Work == nil || len(c.Work.Reference) == 0 {
			continue
		}
		if len(only) > 0 && !slices.Contains(only, c.Test+"/"+c.ID) && !slices.Contains(only, c.ID) {
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

var refLocks sync.Map

func runRefChecks(ctx context.Context, e *Experiment, only []string, each func(RefCheck)) ([]RefCheck, error) {
	mu, _ := refLocks.LoadOrStore(e.suiteDir, &sync.Mutex{})
	mu.(*sync.Mutex).Lock()
	defer mu.(*sync.Mutex).Unlock()
	cs, err := refCases(e, only)
	if err != nil {
		return nil, err
	}
	if len(cs) == 0 {
		return nil, fmt.Errorf("no cases with workdir.reference in %s", strings.Join(e.Tests, ", "))
	}
	root, err := os.MkdirTemp("", "evalbench-refcheck-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(root)
	out := make([]RefCheck, len(cs))
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	var pmu sync.Mutex
	for i, c := range cs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i] = checkReference(ctx, e, c, root)
			if each != nil {
				pmu.Lock()
				each(out[i])
				pmu.Unlock()
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	st, err := openStore(e.DB)
	if err != nil {
		return nil, err
	}
	defer st.db.Close()
	for _, rc := range out {
		if err := putRefCheck(st, e.Key, rc); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func refStatuses(e *Experiment) ([]RefStatus, error) {
	cs, err := refCases(e, nil)
	if err != nil {
		return nil, err
	}
	st, err := openStore(e.DB)
	if err != nil {
		return nil, err
	}
	defer st.db.Close()
	stored, err := refChecks(st, e.Key)
	if err != nil {
		return nil, err
	}
	out := []RefStatus{}
	for _, c := range cs {
		out = append(out, refStatus(c, stored))
	}
	return out, nil
}

func refStatus(c RCase, stored map[string]RefCheck) RefStatus {
	s := RefStatus{Test: c.Test, CaseID: c.ID, Hash: refHash(c), Files: []string{}}
	fs, err := refFiles(c)
	if err != nil {
		s.Error = err.Error()
	}
	for _, f := range fs {
		s.Files = append(s.Files, f.Path)
	}
	if rc, ok := stored[c.Test+"/"+c.ID]; ok {
		s.Check = &rc
		s.Stale = rc.Hash != s.Hash
	}
	return s
}

func refVerdict(rc RefCheck) string {
	if rc.Pass {
		return "pass"
	}
	var failed []string
	for _, g := range rc.Grades {
		for _, c := range g.Checks {
			if !c.Pass {
				failed = append(failed, c.Name)
			}
		}
	}
	switch {
	case rc.Error != "":
		return "fail: " + trunc(rc.Error, 300)
	case len(failed) > 0:
		return "fail: " + strings.Join(failed, ", ")
	}
	for _, g := range rc.Grades {
		if !g.Pass && g.Detail != "" {
			return "fail: " + trunc(strings.TrimSpace(g.Detail), 300)
		}
	}
	return "fail"
}

func refcheck(ctx context.Context, arg string, only []string) error {
	e, err := refScope(arg)
	if err != nil {
		return err
	}
	bad := 0
	_, err = runRefChecks(ctx, e, only, func(rc RefCheck) {
		if rc.Pass {
			fmt.Printf("PASS  %s/%s\n", rc.Test, rc.CaseID)
			return
		}
		bad++
		fmt.Printf("FAIL  %s/%s  %s\n", rc.Test, rc.CaseID, strings.TrimPrefix(refVerdict(rc), "fail: "))
	})
	if err != nil {
		return err
	}
	if bad > 0 {
		return fmt.Errorf("%d reference%s failed the grader", bad, map[bool]string{true: "", false: "s"}[bad == 1])
	}
	return nil
}

type RefFileView struct {
	Path   string `json:"path"`
	Source string `json:"source"`
	Size   int64  `json:"size"`
	Lines  int    `json:"lines"`
	Binary bool   `json:"binary,omitempty"`
	SHA256 string `json:"sha256"`
	Text   string `json:"text"`
}

type RefDiff struct {
	RefFileView
	Work   string `json:"work"`
	Same   bool   `json:"same"`
	Diff   string `json:"diff"`
	Note   string `json:"note,omitempty"`
	WorkSz int64  `json:"work_size"`
}

func refFileView(sd string, f refFile, vars map[string]string) (RefFileView, []byte, error) {
	b, err := f.read(vars)
	if err != nil {
		return RefFileView{}, nil, err
	}
	src, _ := filepath.Rel(sd, f.Abs)
	v := RefFileView{Path: f.Path, Source: filepath.ToSlash(src), Size: int64(len(b)), SHA256: shaHex(b), Binary: isBinary(b)}
	if !v.Binary {
		v.Lines = lineCount(b)
		v.Text = string(b[:min(len(b), viewCap)])
	}
	return v, b, nil
}

func scopeCase(sd, test, id string) (*Experiment, RCase, error) {
	e, err := suiteScope(sd, []string{test})
	if err != nil {
		return nil, RCase{}, err
	}
	cs, err := e.cases()
	if err != nil {
		return nil, RCase{}, err
	}
	i := slices.IndexFunc(cs, func(c RCase) bool { return c.ID == id })
	if i < 0 {
		return nil, RCase{}, fmt.Errorf("case %s/%s: %w", test, id, errNotFound)
	}
	return e, cs[i], nil
}

func caseRefStatus(e *Experiment, c RCase) (RefStatus, error) {
	st, err := openStore(e.DB)
	if err != nil {
		return RefStatus{}, err
	}
	defer st.db.Close()
	stored, err := refChecks(st, e.Key)
	if err != nil {
		return RefStatus{}, err
	}
	return refStatus(c, stored), nil
}

func refRoutes(s *server, get func(string, func(*http.Request) (any, error))) {
	get("/api/p/{p}/suites/{s}/references", func(r *http.Request) (any, error) {
		sd, err := s.sdir(r)
		if err != nil {
			return nil, err
		}
		e, err := suiteScope(sd, nil)
		if err != nil {
			return nil, err
		}
		return refStatuses(e)
	})
	s.mux.HandleFunc("POST /api/p/{p}/suites/{s}/references/check", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Cases []string `json:"cases"`
		}
		sd, err := s.sdir(r)
		if err == nil {
			err = decode(r, &req)
		}
		var e *Experiment
		if err == nil {
			e, err = suiteScope(sd, nil)
		}
		if err == nil {
			_, err = runRefChecks(r.Context(), e, req.Cases, nil)
		}
		if err != nil {
			writeJSON(w, nil, err)
			return
		}
		v, err := refStatuses(e)
		writeJSON(w, v, err)
	})
	get("/api/p/{p}/suites/{s}/references/{t}/{id}", func(r *http.Request) (any, error) {
		sd, err := s.sdir(r)
		if err != nil {
			return nil, err
		}
		e, c, err := scopeCase(sd, r.PathValue("t"), r.PathValue("id"))
		if err != nil {
			return nil, err
		}
		if c.Work == nil || len(c.Work.Reference) == 0 {
			return nil, fmt.Errorf("%s/%s has no workdir.reference: %w", c.Test, c.ID, errNotFound)
		}
		status, err := caseRefStatus(e, c)
		if err != nil {
			return nil, err
		}
		fs, err := refFiles(c)
		if err != nil {
			return map[string]any{"status": status, "files": []RefFileView{}}, nil
		}
		views := []RefFileView{}
		for _, f := range fs {
			v, _, err := refFileView(sd, f, c.Vars)
			if err != nil {
				return nil, err
			}
			views = append(views, v)
		}
		return map[string]any{"status": status, "files": views}, nil
	})
	get("/api/p/{p}/suites/{s}/experiments/{e}/runs/{id}/results/{vh}/{ch}/{rep}/reference", func(r *http.Request) (any, error) {
		_, st, res, atts, err := s.runResult(r)
		if err != nil {
			return nil, err
		}
		defer st.db.Close()
		sd, err := s.sdir(r)
		if err != nil {
			return nil, err
		}
		e, c, err := scopeCase(sd, res.Test, res.CaseID)
		if err != nil || c.Work == nil || len(c.Work.Reference) == 0 {
			return map[string]any{"status": nil, "files": []RefDiff{}}, nil
		}
		status, err := caseRefStatus(e, c)
		if err != nil {
			return nil, err
		}
		fs, err := refFiles(c)
		if err != nil {
			return map[string]any{"status": status, "files": []RefDiff{}}, nil
		}
		out := []RefDiff{}
		for _, f := range fs {
			v, ref, err := refFileView(sd, f, c.Vars)
			if err != nil {
				return nil, err
			}
			d := RefDiff{RefFileView: v}
			cur, have, err := agentVersion(st, atts, c.Work, f.Path, &d)
			if err != nil {
				return nil, err
			}
			if d.Note == "" && (v.Binary || isBinary(cur)) {
				d.Note = "binary file"
			}
			d.Same = have && bytes.Equal(cur, ref)
			if d.Note == "" && !d.Same {
				if d.Diff, err = unifiedDiff(f.Path, cur, ref); err != nil {
					return nil, err
				}
				old := "work/" + f.Path
				if !have {
					old = "/dev/null"
				}
				d.Diff = strings.Replace(d.Diff, "--- starter/"+f.Path, "--- "+old, 1)
				d.Diff = strings.Replace(d.Diff, "+++ work/"+f.Path, "+++ reference/"+f.Path, 1)
			}
			out = append(out, d)
		}
		return map[string]any{"status": status, "files": out}, nil
	})
}

func agentVersion(st *Store, atts map[string][]FileEntry, w *RWork, p string, d *RefDiff) ([]byte, bool, error) {
	b, fe, err := fileContent(st, atts["work"], p)
	if err != nil {
		return nil, false, err
	}
	if fe != nil {
		d.Work, d.WorkSz = fe.Status, fe.Size
		switch {
		case fe.Status == "deleted":
			return nil, false, nil
		case !fe.hasData() && fe.Size > 0:
			d.Note = "the agent's version was not stored"
			return nil, false, nil
		}
		return b, true, nil
	}
	if len(w.Artifacts) > 0 && !anyGlob(w.Artifacts, p) {
		d.Work, d.Note = "not captured", "not in workdir.artifacts, so the agent's version was not stored"
		return nil, false, nil
	}
	b, fe, err = fileContent(st, atts["starter"], p)
	if err != nil {
		return nil, false, err
	}
	if fe != nil && (fe.hasData() || fe.Size == 0) {
		d.Work, d.WorkSz = "unchanged", fe.Size
		return b, true, nil
	}
	d.Work = "missing"
	return nil, false, nil
}
