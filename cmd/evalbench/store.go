package main

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Result struct {
	RunID       int64   `json:"run_id"`
	VariantHash string  `json:"variant_hash"`
	CaseHash    string  `json:"case_hash"`
	Rep         int     `json:"rep"`
	Cached      bool    `json:"cached"` // copied from an earlier run rather than computed in this one
	Test        string  `json:"test"`
	CaseID      string  `json:"case_id"`
	Output      string  `json:"output"`
	Transcript  string  `json:"transcript,omitempty"`
	Calls       string  `json:"calls"`
	Grades      string  `json:"grades"`
	GraderHash  string  `json:"grader_hash"`
	Pass        bool    `json:"pass"`
	Score       float64 `json:"score"`
	Error       string  `json:"error"`
	InTok       int64   `json:"in_tok"`
	OutTok      int64   `json:"out_tok"`
	Turns       int     `json:"turns"`
	LatencyMS   int64   `json:"latency_ms"`
	CostUSD     float64 `json:"cost_usd"`
	At          string  `json:"at"`

	SetupMS       int64              `json:"setup_ms,omitempty"`
	SubjectMS     int64              `json:"subject_ms,omitempty"`
	CaptureMS     int64              `json:"capture_ms,omitempty"`
	CheckMS       int64              `json:"check_ms,omitempty"`
	ExitCode      int                `json:"exit_code,omitempty"`
	TimedOut      bool               `json:"timed_out,omitempty"`
	Status        string             `json:"status,omitempty"`
	Labels        []string           `json:"labels,omitempty"`
	Metrics       map[string]float64 `json:"metrics,omitempty"`
	ToolCallCount int                `json:"tool_call_count,omitempty"`
	MCPCallCount  int                `json:"mcp_call_count,omitempty"`
	JobDir        string             `json:"job_dir,omitempty"`
	Tries         int                `json:"tries,omitempty"`
	Retries       []Try              `json:"retries,omitempty"`
	Runtime       string             `json:"runtime,omitempty"`
	PeakRSSMB     float64            `json:"peak_rss_mb,omitempty"`
	Concurrency   int                `json:"concurrency,omitempty"`

	atts []Attachment
}

// Try is an errored attempt that was retried.
type Try struct {
	Error     string  `json:"error"`
	Status    string  `json:"status,omitempty"`
	Turns     int     `json:"turns"`
	LatencyMS int64   `json:"latency_ms"`
	CostUSD   float64 `json:"cost_usd"`
	At        string  `json:"at"`
}

// RunArm snapshots an arm's setup at run time, so a run stays readable after the experiment is edited.
type RunArm struct {
	Name    string            `json:"name"`
	Label   string            `json:"label"`
	Model   string            `json:"model"`
	Context string            `json:"context"`
	System  string            `json:"system"`
	Hash    string            `json:"hash"`
	Parts   map[string]string `json:"parts,omitempty"`
}

type Run struct {
	ID         int64    `json:"id"`
	Experiment string   `json:"experiment"`
	Started    string   `json:"started"`
	Finished   string   `json:"finished"`
	Status     string   `json:"status"` // running | done | stopped
	Arms       []RunArm `json:"arms"`
	Limit      int      `json:"limit"`
	Fresh      bool     `json:"fresh"`
	RunFlags
}

// RunFlags are stored as JSON in runs.opts.
type RunFlags struct {
	Regrade  bool     `json:"regrade,omitempty"`  // no model calls; regraded stored outputs only
	Tags     []string `json:"tags,omitempty"`     // case tag filter
	Sample   int      `json:"sample,omitempty"`   // random N cases per test
	Failures bool     `json:"failures,omitempty"` // only jobs whose latest result failed
	Ref      string   `json:"ref,omitempty"`      // branch the run came from
	Commit   string   `json:"commit,omitempty"`
	Label    string   `json:"label,omitempty"`
	Cases    []string `json:"cases,omitempty"`
}

type Store struct {
	db  *sql.DB
	ver int
}

const (
	oldCols    = `variant_hash, case_hash, rep, cached, test, case_id, output, transcript, calls, grades, grader_hash, pass, score, error, in_tok, out_tok, turns, latency_ms, cost_usd`
	newCols    = `setup_ms, subject_ms, capture_ms, check_ms, exit_code, timed_out, status, labels, metrics, tool_call_count, job_dir, mcp_call_count, tries, retries, runtime, peak_rss_mb, concurrency`
	resultCols = oldCols + `, ` + newCols
)

var migrations = []string{`
	ALTER TABLE run_results ADD COLUMN setup_ms INTEGER DEFAULT 0;
	ALTER TABLE run_results ADD COLUMN subject_ms INTEGER DEFAULT 0;
	ALTER TABLE run_results ADD COLUMN capture_ms INTEGER DEFAULT 0;
	ALTER TABLE run_results ADD COLUMN check_ms INTEGER DEFAULT 0;
	ALTER TABLE run_results ADD COLUMN exit_code INTEGER DEFAULT 0;
	ALTER TABLE run_results ADD COLUMN timed_out INTEGER DEFAULT 0;
	ALTER TABLE run_results ADD COLUMN status TEXT DEFAULT '';
	ALTER TABLE run_results ADD COLUMN labels TEXT DEFAULT '';
	ALTER TABLE run_results ADD COLUMN metrics TEXT DEFAULT '';
	ALTER TABLE run_results ADD COLUMN tool_call_count INTEGER DEFAULT 0;
	ALTER TABLE run_results ADD COLUMN job_dir TEXT DEFAULT '';
	CREATE TABLE IF NOT EXISTS blobs (sha256 TEXT PRIMARY KEY, size INTEGER, gz BLOB);
	CREATE TABLE IF NOT EXISTS attachments (run_id INTEGER, variant_hash TEXT, case_hash TEXT, rep INTEGER, kind TEXT, manifest TEXT,
		PRIMARY KEY (run_id, variant_hash, case_hash, rep, kind));`, `
	CREATE TABLE IF NOT EXISTS live (run_id INTEGER PRIMARY KEY, beat INTEGER, snap TEXT, stop INTEGER DEFAULT 0);`, `
	ALTER TABLE live ADD COLUMN lims TEXT DEFAULT '';`, `
	ALTER TABLE run_results ADD COLUMN mcp_call_count INTEGER DEFAULT 0;`, `
	ALTER TABLE run_results ADD COLUMN tries INTEGER DEFAULT 1;
	ALTER TABLE run_results ADD COLUMN retries TEXT DEFAULT '';`, `
	ALTER TABLE run_results ADD COLUMN runtime TEXT DEFAULT '';
	ALTER TABLE run_results ADD COLUMN peak_rss_mb REAL DEFAULT 0;
	ALTER TABLE run_results ADD COLUMN concurrency INTEGER DEFAULT 0;`}

func openStore(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	var fresh bool
	if err := db.QueryRow(`SELECT count(*) = 0 FROM sqlite_master WHERE name='run_results'`).Scan(&fresh); err != nil {
		db.Close()
		return nil, err
	}
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS runs (
			id INTEGER PRIMARY KEY AUTOINCREMENT, experiment TEXT, started TEXT, finished TEXT DEFAULT '',
			status TEXT, arms TEXT, lim INTEGER, fresh INTEGER, opts TEXT DEFAULT '{}');
		CREATE TABLE IF NOT EXISTS run_results (
			run_id INTEGER, variant_hash TEXT, case_hash TEXT, rep INTEGER, cached INTEGER DEFAULT 0,
			test TEXT, case_id TEXT, output TEXT, transcript TEXT, calls TEXT, grades TEXT, grader_hash TEXT DEFAULT '',
			pass INTEGER, score REAL DEFAULT 0, error TEXT, in_tok INTEGER, out_tok INTEGER, turns INTEGER, latency_ms INTEGER, cost_usd REAL DEFAULT 0,
			at TEXT DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (run_id, variant_hash, case_hash, rep));
		CREATE INDEX IF NOT EXISTS run_results_job ON run_results (variant_hash, case_hash, rep, run_id);
		CREATE INDEX IF NOT EXISTS runs_experiment ON runs (experiment, id);
		CREATE TABLE IF NOT EXISTS judge_cache (key TEXT PRIMARY KEY, verdict TEXT);
		CREATE TABLE IF NOT EXISTS pins (experiment TEXT PRIMARY KEY, run_id INTEGER);`)
	if err != nil {
		db.Close()
		return nil, err
	}
	s := &Store{db: db}
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&s.ver); err != nil {
		db.Close()
		return nil, err
	}
	if fresh {
		if err := s.migrate(); err != nil {
			db.Close()
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) migrate() error {
	if s.ver >= len(migrations) {
		return nil
	}
	if _, err := s.db.Exec(`BEGIN IMMEDIATE`); err != nil {
		return err
	}
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&s.ver); err != nil {
		s.db.Exec(`ROLLBACK`)
		return err
	}
	for ; s.ver < len(migrations); s.ver++ {
		if _, err := s.db.Exec(migrations[s.ver]); err != nil {
			s.db.Exec(`ROLLBACK`)
			return fmt.Errorf("migrating results database to version %d: %w", s.ver+1, err)
		}
		if _, err := s.db.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, s.ver+1)); err != nil {
			s.db.Exec(`ROLLBACK`)
			return err
		}
	}
	_, err := s.db.Exec(`COMMIT`)
	return err
}

func (s *Store) newOr(cols, old string) string {
	if s.ver < 1 {
		return old
	}
	if s.ver < 6 {
		cols = strings.Replace(cols, ", runtime, peak_rss_mb, concurrency", ", '', 0, 0", 1)
	}
	if s.ver < 5 {
		cols = strings.Replace(cols, ", tries, retries", ", 1, ''", 1)
	}
	if s.ver < 4 {
		cols = strings.Replace(cols, ", mcp_call_count", ", 0", 1)
	}
	return cols
}

func (s *Store) JudgeGet(key string) (Verdict, bool) {
	var b string
	if s.db.QueryRow(`SELECT verdict FROM judge_cache WHERE key=?`, key).Scan(&b) != nil {
		return Verdict{}, false
	}
	var v Verdict
	return v, json.Unmarshal([]byte(b), &v) == nil
}

func (s *Store) JudgePut(key string, v Verdict) {
	b, _ := json.Marshal(v)
	s.db.Exec(`INSERT OR REPLACE INTO judge_cache (key, verdict) VALUES (?,?)`, key, string(b))
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func (s *Store) NewRun(r Run) (int64, error) {
	arms, _ := json.Marshal(r.Arms)
	opts, _ := json.Marshal(r.RunFlags)
	res, err := s.db.Exec(`INSERT INTO runs (experiment, started, status, arms, lim, fresh, opts) VALUES (?,?,'running',?,?,?,?)`,
		r.Experiment, now(), string(arms), r.Limit, r.Fresh, string(opts))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

const labelRuns = `(?='' OR run_id IN (SELECT id FROM runs WHERE json_extract(opts, '$.label')=?))`

func runLabelOf(col string) string {
	return `coalesce((SELECT json_extract(opts, '$.label') FROM runs WHERE id=` + col + `), '')`
}

// ReusedBy lists later runs that copied results from run, mirroring how Reuse picks its source.
func (s *Store) ReusedBy(run int64) ([]int64, error) {
	rows, err := s.db.Query(`SELECT DISTINCT l.run_id FROM run_results l
		WHERE l.cached=1 AND l.run_id > ? AND (SELECT max(o.run_id) FROM run_results o
			WHERE o.variant_hash=l.variant_hash AND o.case_hash=l.case_hash AND o.rep=l.rep
			AND o.error='' AND o.grader_hash=l.grader_hash AND o.run_id < l.run_id
			AND (`+runLabelOf("l.run_id")+`='' OR `+runLabelOf("o.run_id")+`=`+runLabelOf("l.run_id")+`)) = ?
		ORDER BY l.run_id`, run, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *Store) DeleteRun(experiment string, id int64) error {
	by, err := s.ReusedBy(id)
	if err != nil {
		return err
	}
	if len(by) > 0 {
		return fmt.Errorf("run %d's results were reused by %s; delete those runs first", id, runRefs(by))
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`DELETE FROM runs WHERE id=? AND experiment=?`, id, experiment)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("run %d: %w", id, errNotFound)
	}
	if _, err := tx.Exec(`DELETE FROM run_results WHERE run_id=?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM pins WHERE run_id=?`, id); err != nil {
		return err
	}
	if s.ver >= 2 {
		if _, err := tx.Exec(`DELETE FROM live WHERE run_id=?`, id); err != nil {
			return err
		}
	}
	if s.ver >= 1 {
		if _, err := tx.Exec(`DELETE FROM attachments WHERE run_id=?`, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Pinned returns the experiment's pinned baseline run, or 0.
func (s *Store) Pinned(experiment string) (int64, error) {
	var id int64
	err := s.db.QueryRow(`SELECT run_id FROM pins WHERE experiment=?`, experiment).Scan(&id)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	return id, err
}

// Pin makes run the experiment's baseline; 0 unpins.
func (s *Store) Pin(experiment string, run int64) error {
	if run == 0 {
		_, err := s.db.Exec(`DELETE FROM pins WHERE experiment=?`, experiment)
		return err
	}
	res, err := s.db.Exec(`INSERT OR REPLACE INTO pins (experiment, run_id) SELECT experiment, id FROM runs WHERE id=? AND experiment=?`, run, experiment)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("run %d: %w", run, errNotFound)
	}
	return nil
}

func runRefs(ids []int64) string {
	refs := make([]string, len(ids))
	for i, id := range ids {
		refs[i] = fmt.Sprintf("#%d", id)
	}
	return strings.Join(refs, ", ")
}

func (s *Store) ReopenRun(id int64) error {
	if s.ver >= 2 {
		if _, err := s.db.Exec(`DELETE FROM live WHERE run_id=?`, id); err != nil {
			return err
		}
	}
	_, err := s.db.Exec(`UPDATE runs SET status='running', finished='' WHERE id=?`, id)
	return err
}

func (s *Store) FinishRun(id int64, status string) error {
	_, err := s.db.Exec(`UPDATE runs SET finished=?, status=? WHERE id=?`, now(), status, id)
	return err
}

// Reuse copies the latest error-free result for a job into run if it was graded with gh, reporting whether one existed.
func (s *Store) Reuse(run int64, label, vh, ch, gh string, rep int) (pass, ok bool) {
	var src int64
	if s.db.QueryRow(`SELECT run_id FROM run_results WHERE variant_hash=? AND case_hash=? AND rep=? AND error='' AND grader_hash=?
		AND run_id != ? AND `+labelRuns+` ORDER BY run_id DESC LIMIT 1`, vh, ch, rep, gh, run, label, label).Scan(&src) != nil {
		return false, false
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, false
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO run_results (run_id, `+resultCols+`)
		SELECT ?, `+strings.Replace(resultCols, "cached", "1", 1)+`
		FROM run_results WHERE run_id=? AND variant_hash=? AND case_hash=? AND rep=?`, run, src, vh, ch, rep); err != nil {
		return false, false
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO attachments (run_id, variant_hash, case_hash, rep, kind, manifest)
		SELECT ?, variant_hash, case_hash, rep, kind, manifest FROM attachments WHERE run_id=? AND variant_hash=? AND case_hash=? AND rep=?`,
		run, src, vh, ch, rep); err != nil {
		return false, false
	}
	if tx.Commit() != nil {
		return false, false
	}
	s.db.QueryRow(`SELECT pass FROM run_results WHERE run_id=? AND variant_hash=? AND case_hash=? AND rep=?`, run, vh, ch, rep).Scan(&pass)
	return pass, true
}

func jsonOrEmpty(v any, empty bool) string {
	if empty {
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func (s *Store) Put(r Result) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`INSERT OR REPLACE INTO run_results (run_id, `+resultCols+`) VALUES (?`+strings.Repeat(",?", 36)+`)`,
		r.RunID, r.VariantHash, r.CaseHash, r.Rep, r.Cached, r.Test, r.CaseID, r.Output, r.Transcript, r.Calls, r.Grades, r.GraderHash, r.Pass, r.Score, r.Error, r.InTok, r.OutTok, r.Turns, r.LatencyMS, r.CostUSD,
		r.SetupMS, r.SubjectMS, r.CaptureMS, r.CheckMS, r.ExitCode, r.TimedOut, r.Status, jsonOrEmpty(r.Labels, len(r.Labels) == 0), jsonOrEmpty(r.Metrics, len(r.Metrics) == 0), r.ToolCallCount, r.JobDir, r.MCPCallCount,
		max(r.Tries, 1), jsonOrEmpty(r.Retries, len(r.Retries) == 0), r.Runtime, r.PeakRSSMB, r.Concurrency)
	if err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM attachments WHERE run_id=? AND variant_hash=? AND case_hash=? AND rep=?`, r.RunID, r.VariantHash, r.CaseHash, r.Rep); err != nil {
		return err
	}
	for _, a := range r.atts {
		for _, f := range a.Files {
			if f.data == nil || !f.hasData() {
				continue
			}
			var gz bytes.Buffer
			w := gzip.NewWriter(&gz)
			w.Write(f.data)
			w.Close()
			if _, err := tx.Exec(`INSERT OR IGNORE INTO blobs (sha256, size, gz) VALUES (?,?,?)`, f.SHA256, len(f.data), gz.Bytes()); err != nil {
				return err
			}
		}
		m, _ := json.Marshal(a.Files)
		if _, err := tx.Exec(`INSERT OR REPLACE INTO attachments (run_id, variant_hash, case_hash, rep, kind, manifest) VALUES (?,?,?,?,?,?)`,
			r.RunID, r.VariantHash, r.CaseHash, r.Rep, a.Kind, string(m)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) Attachments(run int64, vh, ch string, rep int) (map[string][]FileEntry, error) {
	out := map[string][]FileEntry{}
	if s.ver < 1 {
		return out, nil
	}
	rows, err := s.db.Query(`SELECT kind, manifest FROM attachments WHERE run_id=? AND variant_hash=? AND case_hash=? AND rep=?`, run, vh, ch, rep)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, m string
		if err := rows.Scan(&kind, &m); err != nil {
			return nil, err
		}
		var fs []FileEntry
		json.Unmarshal([]byte(m), &fs)
		out[kind] = fs
	}
	return out, rows.Err()
}

func (s *Store) Blob(sha string) ([]byte, error) {
	var gz []byte
	if err := s.db.QueryRow(`SELECT gz FROM blobs WHERE sha256=?`, sha).Scan(&gz); err != nil {
		return nil, fmt.Errorf("blob %s: %w", sha, err)
	}
	r, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

func (s *Store) loadData(fs []FileEntry) error {
	for i := range fs {
		if !fs[i].hasData() {
			continue
		}
		b, err := s.Blob(fs[i].SHA256)
		if err != nil {
			return err
		}
		fs[i].data = b
	}
	return nil
}

func (s *Store) GC() (int64, error) {
	if s.ver < 1 {
		return 0, nil
	}
	res, err := s.db.Exec(`DELETE FROM blobs WHERE sha256 NOT IN (SELECT json_extract(f.value, '$.sha256') FROM attachments a, json_each(a.manifest) f
		WHERE json_extract(f.value, '$.sha256') IS NOT NULL)`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func scanResult(sc interface{ Scan(...any) error }, withTranscript bool) (Result, error) {
	var r Result
	var labels, metrics, retries string
	dest := []any{&r.RunID, &r.VariantHash, &r.CaseHash, &r.Rep, &r.Cached, &r.Test, &r.CaseID, &r.Output, &r.Calls, &r.Grades, &r.GraderHash, &r.Pass, &r.Score, &r.Error, &r.InTok, &r.OutTok, &r.Turns, &r.LatencyMS, &r.CostUSD, &r.At,
		&r.SetupMS, &r.SubjectMS, &r.CaptureMS, &r.CheckMS, &r.ExitCode, &r.TimedOut, &r.Status, &labels, &metrics, &r.ToolCallCount, &r.JobDir, &r.MCPCallCount, &r.Tries, &retries, &r.Runtime, &r.PeakRSSMB, &r.Concurrency}
	if withTranscript {
		dest = append(dest, &r.Transcript)
	}
	err := sc.Scan(dest...)
	json.Unmarshal([]byte(labels), &r.Labels)
	json.Unmarshal([]byte(metrics), &r.Metrics)
	json.Unmarshal([]byte(retries), &r.Retries)
	return r, err
}

func (s *Store) selectResult() string {
	return `SELECT run_id, variant_hash, case_hash, rep, cached, test, case_id, output, calls, grades, grader_hash, pass, score, error, in_tok, out_tok, turns, latency_ms, cost_usd, at, ` +
		s.newOr(newCols, `0, 0, 0, 0, 0, 0, '', '', '', 0, '', 0, 1, '', '', 0, 0`)
}

func (s *Store) Run(id int64) (*Run, error) {
	var exp string
	if err := s.db.QueryRow(`SELECT experiment FROM runs WHERE id=?`, id).Scan(&exp); err != nil {
		return nil, fmt.Errorf("run #%d: %w", id, err)
	}
	rs, err := s.Runs(exp)
	if err != nil {
		return nil, err
	}
	for _, r := range rs {
		if r.ID == id {
			return &r, nil
		}
	}
	return nil, fmt.Errorf("run #%d not found", id)
}

func (s *Store) RunResult(run int64, vh, test, id string, rep int) (Result, bool) {
	r, err := scanResult(s.db.QueryRow(s.selectResult()+`, transcript FROM run_results
		WHERE run_id=? AND variant_hash=? AND test=? AND case_id=? AND rep=? AND (error='' OR error LIKE 'grading: %')`,
		run, vh, test, id, rep), true)
	return r, err == nil
}

func (s *Store) CopyResults(src, dst int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO run_results (run_id, `+resultCols+`)
		SELECT ?, `+strings.Replace(resultCols, "cached", "1", 1)+` FROM run_results WHERE run_id=?`, dst, src); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO attachments (run_id, variant_hash, case_hash, rep, kind, manifest)
		SELECT ?, variant_hash, case_hash, rep, kind, manifest FROM attachments WHERE run_id=?`, dst, src); err != nil {
		return err
	}
	return tx.Commit()
}

// Get returns the latest result for a job across all runs.
func (s *Store) Get(vh, ch string, rep int) (Result, bool) {
	return s.GetLabel("", vh, ch, rep)
}

func (s *Store) GetLabel(label, vh, ch string, rep int) (Result, bool) {
	r, err := scanResult(s.db.QueryRow(s.selectResult()+`, transcript FROM run_results
		WHERE variant_hash=? AND case_hash=? AND rep=? AND `+labelRuns+`
		ORDER BY run_id DESC LIMIT 1`, vh, ch, rep, label, label), true)
	return r, err == nil
}

// Latest returns the latest error-free result for a job, whatever its grader.
func (s *Store) Latest(label, vh, ch string, rep int) (Result, bool) {
	r, err := scanResult(s.db.QueryRow(s.selectResult()+`, transcript FROM run_results
		WHERE variant_hash=? AND case_hash=? AND rep=? AND (error='' OR error LIKE 'grading: %') AND `+labelRuns+`
		ORDER BY run_id DESC LIMIT 1`, vh, ch, rep, label, label), true)
	return r, err == nil
}

type labelKey struct {
	arm, test, id string
	rep           int
}

func (s *Store) LabelResults(experiment, label string) (map[labelKey]Result, []int64, map[string]string, error) {
	runs, err := s.Runs(experiment)
	if err != nil {
		return nil, nil, nil, err
	}
	out := map[labelKey]Result{}
	latest := map[string]string{}
	var ids []int64
	for _, r := range runs {
		if r.Label != label {
			continue
		}
		ids = append(ids, r.ID)
		arm := map[string]string{}
		for _, a := range r.Arms {
			arm[a.Hash] = a.Name
			if _, ok := latest[a.Name]; !ok {
				latest[a.Name] = a.Hash
			}
		}
		rows, err := s.db.Query(s.selectResult()+`, transcript FROM run_results WHERE run_id=?`, r.ID)
		if err != nil {
			return nil, nil, nil, err
		}
		for rows.Next() {
			res, err := scanResult(rows, true)
			if err != nil {
				rows.Close()
				return nil, nil, nil, err
			}
			name, ok := arm[res.VariantHash]
			if !ok {
				continue
			}
			k := labelKey{name, res.Test, res.CaseID, res.Rep}
			if _, seen := out[k]; !seen {
				out[k] = res
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, nil, err
		}
	}
	slices.Reverse(ids)
	return out, ids, latest, nil
}

func (s *Store) Labels(experiment string) ([]string, error) {
	runs, err := s.Runs(experiment)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, r := range runs {
		if r.Label != "" && !slices.Contains(out, r.Label) {
			out = append(out, r.Label)
		}
	}
	return out, nil
}

func (s *Store) Runs(experiment string) ([]Run, error) {
	beat := "0"
	if s.ver >= 2 {
		beat = "coalesce((SELECT beat FROM live WHERE run_id=runs.id), 0)"
	}
	rows, err := s.db.Query(`SELECT id, experiment, started, finished, status, arms, lim, fresh, opts, `+beat+` FROM runs WHERE experiment=? ORDER BY id DESC`, experiment)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Run
	for rows.Next() {
		var r Run
		var arms, opts string
		var beat int64
		if err := rows.Scan(&r.ID, &r.Experiment, &r.Started, &r.Finished, &r.Status, &arms, &r.Limit, &r.Fresh, &opts, &beat); err != nil {
			return nil, err
		}
		if r.Status == "running" && beat > 0 && !beatFresh(beat) {
			r.Status, r.Finished = "stopped", time.UnixMilli(beat).UTC().Format(time.RFC3339)
		}
		json.Unmarshal([]byte(arms), &r.Arms)
		json.Unmarshal([]byte(opts), &r.RunFlags)
		out = append(out, r)
	}
	return out, rows.Err()
}

type ArmStat struct {
	Jobs       int     `json:"jobs"`
	Cached     int     `json:"cached"`
	Pass       int     `json:"pass"`
	Errors     int     `json:"errors"`
	InTok      int64   `json:"in_tok"`     // excludes cached results
	OutTok     int64   `json:"out_tok"`    // excludes cached results
	LatencyMS  int64   `json:"latency_ms"` // summed over results computed in this run
	LatencyAll int64   `json:"latency_all"`
	CostUSD    float64 `json:"cost_usd"` // spent in this run
	CostAll    float64 `json:"cost_all"` // all results, reused or not
	Outcomes
	// The rest cover every non-error result, reused or not, so runs compare like for like.
	AllInTok  int64 `json:"all_in_tok"`
	AllOutTok int64 `json:"all_out_tok"`
	Turns     int   `json:"turns"`
	P50MS     int64 `json:"p50_ms"`
	ToolCalls int   `json:"tool_calls"`
	AgentStat
}

type AgentStat struct {
	Runtime     string  `json:"runtime,omitempty"`
	PeakRSSMB   float64 `json:"peak_rss_mb,omitempty"`
	PeakRSSMax  float64 `json:"peak_rss_max_mb,omitempty"`
	Concurrency int     `json:"concurrency,omitempty"`
}

func runtimes(s string) string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.TrimSpace(x); x != "" && !slices.Contains(out, x) {
			out = append(out, x)
		}
	}
	slices.Sort(out)
	return strings.Join(out, " + ")
}

func (s *Store) agentStats(run int64, out map[string]ArmStat) error {
	if s.ver < 1 {
		return nil
	}
	cols := `'', 0, 0, 0`
	if s.ver >= 6 {
		cols = `coalesce(group_concat(DISTINCT nullif(runtime, '')), ''), coalesce(avg(nullif(peak_rss_mb, 0)), 0), coalesce(max(peak_rss_mb), 0), coalesce(max(concurrency), 0)`
	}
	rows, err := s.db.Query(`SELECT variant_hash, sum(CASE WHEN error='' THEN tool_call_count ELSE 0 END), `+cols+` FROM run_results WHERE run_id=? GROUP BY variant_hash`, run)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var vh, rt string
		var calls int
		var g AgentStat
		if err := rows.Scan(&vh, &calls, &rt, &g.PeakRSSMB, &g.PeakRSSMax, &g.Concurrency); err != nil {
			return err
		}
		g.Runtime = runtimes(rt)
		a := out[vh]
		a.ToolCalls, a.AgentStat = calls, g
		out[vh] = a
	}
	return rows.Err()
}

func (s *Store) RunStats(run int64, k int) (map[string]ArmStat, error) {
	rows, err := s.db.Query(`SELECT variant_hash, sum(cached),
		sum(CASE WHEN cached=0 THEN in_tok ELSE 0 END), sum(CASE WHEN cached=0 THEN out_tok ELSE 0 END),
		sum(CASE WHEN cached=0 THEN latency_ms ELSE 0 END),
		sum(CASE WHEN error='' THEN in_tok ELSE 0 END), sum(CASE WHEN error='' THEN out_tok ELSE 0 END),
		sum(CASE WHEN error='' THEN turns ELSE 0 END),
		sum(CASE WHEN cached=0 THEN cost_usd ELSE 0 END)
		FROM run_results WHERE run_id=? GROUP BY variant_hash`, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]ArmStat{}
	for rows.Next() {
		var vh string
		var a ArmStat
		if err := rows.Scan(&vh, &a.Cached, &a.InTok, &a.OutTok, &a.LatencyMS, &a.AllInTok, &a.AllOutTok, &a.Turns, &a.CostUSD); err != nil {
			return nil, err
		}
		out[vh] = a
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	lat, err := s.db.Query(`SELECT variant_hash, latency_ms FROM run_results WHERE run_id=? AND error='' ORDER BY variant_hash, latency_ms`, run)
	if err != nil {
		return nil, err
	}
	defer lat.Close()
	byArm := map[string][]int64{}
	for lat.Next() {
		var vh string
		var ms int64
		if err := lat.Scan(&vh, &ms); err != nil {
			return nil, err
		}
		byArm[vh] = append(byArm[vh], ms)
	}
	for vh, ms := range byArm {
		a := out[vh]
		a.P50MS = ms[len(ms)/2]
		out[vh] = a
	}
	if err := lat.Err(); err != nil {
		return nil, err
	}
	res, err := s.db.Query(`SELECT variant_hash, case_hash, pass, error!='', latency_ms, cost_usd, `+s.newOr(`timed_out, labels`, `0, ''`)+`
		FROM run_results WHERE run_id=?`, run)
	if err != nil {
		return nil, err
	}
	defer res.Close()
	accs := map[string]*outcomeAcc{}
	for res.Next() {
		var vh, ch, labels string
		var pass, errored, timedOut bool
		var ms int64
		var cost float64
		if err := res.Scan(&vh, &ch, &pass, &errored, &ms, &cost, &timedOut, &labels); err != nil {
			return nil, err
		}
		if accs[vh] == nil {
			accs[vh] = newOutcomeAcc()
		}
		var ls []string
		json.Unmarshal([]byte(labels), &ls)
		accs[vh].add(ch, pass, errored, timedOut, ms, cost, ls)
	}
	for vh, acc := range accs {
		a := out[vh]
		a.Outcomes = acc.done(k)
		a.Jobs, a.Pass, a.Errors = acc.reps, acc.passes, acc.errors
		a.LatencyAll, a.CostAll = acc.ms, acc.cost
		out[vh] = a
	}
	if err := res.Err(); err != nil {
		return nil, err
	}
	return out, s.agentStats(run, out)
}

func (s *Store) RunOutcomes(run int64) ([]Result, error) {
	rows, err := s.db.Query(`SELECT variant_hash, test, case_id, rep, pass, error FROM run_results WHERE run_id=? ORDER BY test, case_id, rep`, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Result
	for rows.Next() {
		r := Result{RunID: run}
		if err := rows.Scan(&r.VariantHash, &r.Test, &r.CaseID, &r.Rep, &r.Pass, &r.Error); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) RunResults(run int64) ([]Result, error) {
	rows, err := s.db.Query(s.selectResult()+` FROM run_results WHERE run_id=? ORDER BY test, case_id, rep`, run)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Result
	for rows.Next() {
		r, err := scanResult(rows, false)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

type Recosted struct {
	RunID    int64
	CaseID   string
	Rep      int
	Arm      string
	Old, New float64
}

func (s *Store) Recost(rates func(model string) ([4]float64, bool)) ([]Recosted, error) {
	if err := s.migrate(); err != nil {
		return nil, err
	}
	arms := map[int64]map[string]RunArm{}
	rs, err := s.db.Query(`SELECT id, arms FROM runs`)
	if err != nil {
		return nil, err
	}
	for rs.Next() {
		var id int64
		var js string
		if err := rs.Scan(&id, &js); err != nil {
			rs.Close()
			return nil, err
		}
		var as []RunArm
		json.Unmarshal([]byte(js), &as)
		arms[id] = map[string]RunArm{}
		for _, a := range as {
			arms[id][a.Hash] = a
		}
	}
	rs.Close()
	rows, err := s.db.Query(`SELECT run_id, variant_hash, case_hash, rep, case_id, transcript, cost_usd FROM run_results`)
	if err != nil {
		return nil, err
	}
	type row struct {
		r    Result
		cost float64
	}
	var all []row
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.r.RunID, &x.r.VariantHash, &x.r.CaseHash, &x.r.Rep, &x.r.CaseID, &x.r.Transcript, &x.cost); err != nil {
			rows.Close()
			return nil, err
		}
		all = append(all, x)
	}
	rows.Close()
	var out []Recosted
	for _, x := range all {
		a, ok := arms[x.r.RunID][x.r.VariantHash]
		if !ok {
			continue
		}
		rt, ok := rates(a.Model)
		if !ok {
			continue
		}
		atts, err := s.Attachments(x.r.RunID, x.r.VariantHash, x.r.CaseHash, x.r.Rep)
		if err != nil {
			return out, err
		}
		kind, fs := traceSource(x.r, atts)
		if kind == "" || !fs[0].hasData() {
			continue
		}
		b, err := s.Blob(fs[0].SHA256)
		if err != nil {
			return out, err
		}
		c, ok := traceCost(b, rt)
		if !ok || math.Abs(c-x.cost) < 1e-9 {
			continue
		}
		if _, err := s.db.Exec(`UPDATE run_results SET cost_usd=? WHERE run_id=? AND variant_hash=? AND case_hash=? AND rep=?`,
			c, x.r.RunID, x.r.VariantHash, x.r.CaseHash, x.r.Rep); err != nil {
			return out, err
		}
		out = append(out, Recosted{RunID: x.r.RunID, CaseID: x.r.CaseID, Rep: x.r.Rep, Arm: a.Name, Old: x.cost, New: c})
	}
	return out, nil
}

func (s *Store) Recount() (int, error) {
	if err := s.migrate(); err != nil {
		return 0, err
	}
	rows, err := s.db.Query(`SELECT run_id, variant_hash, case_hash, rep, transcript, tool_call_count, mcp_call_count FROM run_results`)
	if err != nil {
		return 0, err
	}
	type row struct {
		r      Result
		tc, mc int
	}
	var all []row
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.r.RunID, &x.r.VariantHash, &x.r.CaseHash, &x.r.Rep, &x.r.Transcript, &x.tc, &x.mc); err != nil {
			rows.Close()
			return 0, err
		}
		all = append(all, x)
	}
	rows.Close()
	n := 0
	for _, x := range all {
		atts, err := s.Attachments(x.r.RunID, x.r.VariantHash, x.r.CaseHash, x.r.Rep)
		if err != nil {
			return n, err
		}
		kind, fs := traceSource(x.r, atts)
		if kind == "" || !fs[0].hasData() {
			continue
		}
		b, err := s.Blob(fs[0].SHA256)
		if err != nil {
			return n, err
		}
		t := &Transcript{}
		parseClaudeTrace(t, b)
		tc, mc := 0, 0
		for _, ev := range t.Events {
			if ev.Tool == nil {
				continue
			}
			tc++
			if strings.HasPrefix(ev.Tool.Name, "mcp__") {
				mc++
			}
		}
		if tc == x.tc && mc == x.mc {
			continue
		}
		if _, err := s.db.Exec(`UPDATE run_results SET tool_call_count=?, mcp_call_count=? WHERE run_id=? AND variant_hash=? AND case_hash=? AND rep=?`,
			tc, mc, x.r.RunID, x.r.VariantHash, x.r.CaseHash, x.r.Rep); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
