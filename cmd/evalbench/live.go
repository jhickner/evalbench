package main

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxEvents = 200
	liveBeat  = time.Second
	liveStale = 15 * time.Second
)

var errStopped = errors.New("run stopped from the web UI")

type Live struct {
	mu           sync.Mutex
	RunID        int64           `json:"run_id"`
	Started      time.Time       `json:"started"`
	Completed    int             `json:"completed"` // jobs finished in this run, excluding cached
	RunnerLimit  int             `json:"runner_limit"`
	Idle         int             `json:"idle"`
	WaitingTotal int             `json:"waiting_total"`
	Arms         []*LiveArm      `json:"arms"`
	Models       []*LiveModel    `json:"models"`
	Runners      map[int]*Runner `json:"runners"`
	Waiting      []*Runner       `json:"waiting"`
	Events       []Event         `json:"events"`
	Cases        []string        `json:"cases"`
	Redo         []RepRef        `json:"redo,omitempty"`
	seq          int
	arm          map[string]*LiveArm
	model        map[string]*LiveModel
	limiter      map[string]*limiter
	queue        map[string]*liveQueue
	queues       []*liveQueue
	poke         chan struct{}
}

type liveQueue struct {
	key  string
	jobs []job
	head int
	at   time.Time
}

const listWaiting = 10

type RepRef struct {
	Arm  string `json:"arm"`
	Test string `json:"test"`
	Case string `json:"case"`
	Rep  int    `json:"rep"`
}

type LiveArm struct {
	Name    string  `json:"name"`
	Label   string  `json:"label"`
	Model   string  `json:"model"`
	Context string  `json:"context"`
	Total   int     `json:"total"`
	Cached  int     `json:"cached"`
	Pass    int     `json:"pass"`
	Fail    int     `json:"fail"`
	Err     int     `json:"err"`
	Running int     `json:"running"`
	Retries int     `json:"retries,omitempty"`
	Tokens  int64   `json:"tokens"`
	Cost    float64 `json:"cost"`
	Priced  bool    `json:"priced"`
}

type LiveModel struct {
	ID      string `json:"id"`
	Busy    int    `json:"busy"`
	Limit   int    `json:"limit"`
	Waiting int    `json:"waiting"`
	Idle    int    `json:"idle"`
}

type Runner struct {
	Seq      int       `json:"seq,omitzero"`
	Place    int       `json:"place,omitzero"`
	State    string    `json:"state"`
	Model    string    `json:"model"`
	Arm      string    `json:"arm"`
	Test     string    `json:"test"`
	Case     string    `json:"case"`
	Rep      int       `json:"rep"`
	Step     string    `json:"step"`
	Tool     string    `json:"tool,omitempty"`
	Check    string    `json:"check,omitempty"`
	Turn     int       `json:"turn"`
	MaxTurns int       `json:"max_turns"`
	Timeout  int       `json:"timeout"`
	Tokens   int64     `json:"tokens"`
	Cost     float64   `json:"cost,omitempty"`
	QueuedAt time.Time `json:"queued_at"`
	SlotAt   time.Time `json:"slot_at,omitzero"`
	slot     string
}

func (r *Runner) doing(step, tool string) {
	r.State, r.Step, r.Tool, r.Check = "working", step, tool, ""
}

type Event struct {
	At     time.Time `json:"at"`
	Arm    string    `json:"arm"`
	Test   string    `json:"test"`
	Case   string    `json:"case"`
	Rep    int       `json:"rep"`
	Kind   string    `json:"kind"` // pass | fail | error
	Detail string    `json:"detail"`
}

func newLive() *Live {
	return &Live{Started: time.Now(), Runners: map[int]*Runner{}, arm: map[string]*LiveArm{}, model: map[string]*LiveModel{}, limiter: map[string]*limiter{}, queue: map[string]*liveQueue{}, poke: make(chan struct{}, 1)}
}

func (l *Live) changed() {
	select {
	case l.poke <- struct{}{}:
	default:
	}
}

func (l *Live) MarshalJSON() ([]byte, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.occupancy()
	type plain Live
	return json.Marshal((*plain)(l))
}

func (l *Live) occupancy() {
	l.Waiting, l.WaitingTotal, l.Idle = []*Runner{}, 0, 0
	for _, m := range l.Models {
		m.Waiting, m.Idle = 0, 0
	}
	for _, q := range l.queues {
		left := q.jobs[q.head:]
		l.WaitingTotal += len(left)
		if m := l.model[q.key]; m != nil {
			m.Waiting = len(left)
		}
		step := "Waiting for model slot"
		if q.key == "" {
			step = "Waiting for a runner"
		}
		for i, j := range left[:min(len(left), listWaiting)] {
			l.Waiting = append(l.Waiting, &Runner{Place: i + 1, State: "waiting", Model: j.v.V.Model, Arm: j.v.Name, Test: j.c.Test, Case: j.c.ID, Rep: j.rep,
				Step: step, MaxTurns: j.v.V.MaxTurns, Timeout: j.v.V.Timeout, QueuedAt: q.at})
		}
	}
	slices.SortStableFunc(l.Waiting, func(a, b *Runner) int { return a.Place - b.Place })
	for k, g := range l.limiter {
		if m := l.model[k]; m != nil {
			m.Idle = max(0, m.Limit-m.Busy)
			l.Idle += m.Idle
			continue
		}
		g.mu.Lock()
		free := g.n
		g.mu.Unlock()
		for _, r := range l.Runners {
			if r.slot == k {
				free--
			}
		}
		l.Idle += max(0, free)
	}
}

func (l *Live) addArm(a *LiveArm) {
	l.Arms = append(l.Arms, a)
	l.arm[a.Name] = a
}

func (l *Live) addLimiter(id string, n int) *limiter {
	g := newLimiter(n)
	l.with(func() {
		l.limiter[id] = g
		l.RunnerLimit += n
		if id != "" {
			m := &LiveModel{ID: id, Limit: n}
			l.Models = append(l.Models, m)
			l.model[id] = m
		}
	})
	return g
}

func (l *Live) setLimits(lims map[string]int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for id, n := range lims {
		m := l.model[id]
		if m == nil || n < 1 || n == m.Limit {
			continue
		}
		l.limiter[id].setLimit(n)
		l.RunnerLimit += n - m.Limit
		m.Limit = n
		fmt.Fprintf(os.Stderr, "%s: concurrency set to %d\n", id, n)
	}
}

func (l *Live) with(f func()) {
	l.mu.Lock()
	f()
	l.mu.Unlock()
}

func (l *Live) addQueue(key string, jobs []job) {
	l.with(func() {
		q := &liveQueue{key: key, jobs: jobs, at: time.Now()}
		l.queue[key] = q
		l.queues = append(l.queues, q)
	})
}

func (l *Live) take(key string, j job) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	q := l.queue[key]
	q.head++
	l.seq++
	l.Runners[l.seq] = &Runner{Seq: l.seq, State: "working", Model: j.v.V.Model, Arm: j.v.Name, Test: j.c.Test, Case: j.c.ID, Rep: j.rep, Step: "Starting",
		MaxTurns: j.v.V.MaxTurns, Timeout: j.v.V.Timeout, QueuedAt: q.at, SlotAt: time.Now(), slot: key}
	l.arm[j.v.Name].Running++
	if m := l.model[key]; m != nil {
		m.Busy++
	}
	l.changed()
	return l.seq
}

func (l *Live) release(id int) *Runner {
	run := l.Runners[id]
	delete(l.Runners, id)
	l.arm[run.Arm].Running--
	if m := l.model[run.slot]; m != nil {
		m.Busy--
	}
	l.changed()
	return run
}

func (l *Live) retried(arm string, cost float64) {
	l.with(func() {
		if a := l.arm[arm]; a != nil {
			a.Retries++
			a.Cost += cost
		}
	})
}

func (l *Live) finishRunner(id int, r Result, cost float64, detail string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	run := l.release(id)
	a := l.arm[run.Arm]
	a.Tokens += r.InTok + r.OutTok
	a.Cost += cost
	ev := Event{At: time.Now(), Arm: run.Arm, Test: run.Test, Case: run.Case, Rep: run.Rep, Detail: detail}
	switch {
	case r.Error != "":
		a.Err++
		ev.Kind = "error"
	case r.Pass:
		a.Pass++
		ev.Kind = "pass"
	default:
		a.Fail++
		ev.Kind = "fail"
	}
	l.Completed++
	l.Redo = slices.DeleteFunc(l.Redo, func(x RepRef) bool { return x == RepRef{run.Arm, run.Test, run.Case, run.Rep} })
	l.Events = append(l.Events, ev)
	if len(l.Events) > maxEvents {
		l.Events = l.Events[len(l.Events)-maxEvents:]
	}
}

func (l *Live) dropRunner(id int) { l.with(func() { l.release(id) }) }

func (l *Live) setRun(id int64, cs []RCase) {
	l.with(func() {
		l.RunID, l.Cases = id, nil
		for _, c := range cs {
			l.Cases = append(l.Cases, c.Test+"/"+c.ID)
		}
	})
}

func (l *Live) publish(st *Store, stop context.CancelCauseFunc) func() {
	beat := func() {
		b, err := json.Marshal(l)
		if err != nil {
			return
		}
		var s int
		var lims string
		err = st.db.QueryRow(`INSERT INTO live (run_id, beat, snap) VALUES (?,?,?)
			ON CONFLICT(run_id) DO UPDATE SET beat=excluded.beat, snap=excluded.snap RETURNING stop, coalesce(lims, '')`, l.RunID, time.Now().UnixMilli(), string(b)).Scan(&s, &lims)
		if err == nil && s != 0 {
			stop(errStopped)
		}
		var m map[string]int
		if err == nil && json.Unmarshal([]byte(lims), &m) == nil {
			l.setLimits(m)
		}
	}
	beat()
	done, quit := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(liveBeat)
		defer t.Stop()
		for {
			select {
			case <-t.C:
			case <-l.poke:
			case <-quit:
				return
			}
			beat()
		}
	}()
	return func() {
		close(quit)
		<-done
		st.db.Exec(`DELETE FROM live WHERE run_id=?`, l.RunID)
	}
}

func beatFresh(ms int64) bool { return time.Since(time.UnixMilli(ms)) < liveStale }

func (s *Store) liveRun(experiment string) (int64, json.RawMessage, error) {
	var id, beat int64
	var snap string
	if s.ver < 2 {
		return 0, nil, nil
	}
	err := s.db.QueryRow(`SELECT l.run_id, l.beat, l.snap FROM live l JOIN runs r ON r.id=l.run_id
		WHERE r.experiment=? AND r.status='running' ORDER BY l.beat DESC LIMIT 1`, experiment).Scan(&id, &beat, &snap)
	if err == sql.ErrNoRows || err == nil && !beatFresh(beat) {
		return 0, nil, nil
	}
	return id, json.RawMessage(snap), err
}

func (s *Store) reapStale(experiment string) error {
	if s.ver < 2 {
		return nil
	}
	cut := time.Now().Add(-liveStale).UnixMilli()
	_, err := s.db.Exec(`UPDATE runs SET status='stopped', finished=strftime('%Y-%m-%dT%H:%M:%SZ', (SELECT beat FROM live WHERE run_id=runs.id)/1000, 'unixepoch')
		WHERE experiment=? AND status='running' AND id IN (SELECT run_id FROM live WHERE beat < ?)`, experiment, cut)
	if err == nil {
		_, err = s.db.Exec(`DELETE FROM live WHERE beat < ? AND run_id NOT IN (SELECT id FROM runs WHERE status='running')`, cut)
	}
	return err
}

func (s *Store) stopRuns(experiment string) error {
	if s.ver < 2 {
		return fmt.Errorf("this run was started by an older evalbench that can't be stopped from here")
	}
	_, err := s.db.Exec(`UPDATE live SET stop=1 WHERE run_id IN (SELECT id FROM runs WHERE experiment=? AND status='running')`, experiment)
	return err
}

func (s *Store) setConcurrency(experiment, model string, n int) ([]LiveModel, error) {
	if n < 1 {
		return nil, fmt.Errorf("concurrency must be at least 1")
	}
	id, snap, err := s.liveRun(experiment)
	if err != nil || id == 0 {
		return nil, cmp.Or(err, fmt.Errorf("%s has no live run", experiment))
	}
	if s.ver < 3 {
		return nil, fmt.Errorf("this run was started by an older evalbench that can't change concurrency")
	}
	var lv struct {
		Models []LiveModel `json:"models"`
	}
	if err := json.Unmarshal(snap, &lv); err != nil {
		return nil, err
	}
	var ms []LiveModel
	for _, m := range lv.Models {
		if model == "" || m.ID == model {
			ms = append(ms, m)
		}
	}
	if len(ms) == 0 {
		var ids []string
		for _, m := range lv.Models {
			ids = append(ids, m.ID)
		}
		return nil, fmt.Errorf("run #%d has no queued jobs on model %q; models: %s", id, model, strings.Join(ids, ", "))
	}
	for i := range ms {
		if _, err := s.db.Exec(`UPDATE live SET lims=json_set(CASE WHEN coalesce(lims, '') = '' THEN '{}' ELSE lims END, ?, ?) WHERE run_id=?`,
			`$."`+ms[i].ID+`"`, n, id); err != nil {
			return nil, err
		}
		ms[i].Limit = n
	}
	return ms, nil
}

func concurrency(e *Experiment, model string, args []string) error {
	st, err := openStore(e.DB)
	if err != nil {
		return err
	}
	defer st.db.Close()
	if len(args) == 0 {
		id, snap, err := st.liveRun(e.Key)
		if err != nil || id == 0 {
			return cmp.Or(err, fmt.Errorf("%s has no live run", e.Key))
		}
		var lv struct {
			Models []LiveModel `json:"models"`
		}
		if err := json.Unmarshal(snap, &lv); err != nil {
			return err
		}
		for _, m := range lv.Models {
			if model == "" || m.ID == model {
				fmt.Printf("run #%d %s: %d busy, limit %d, %d waiting, %d idle\n", id, m.ID, m.Busy, m.Limit, m.Waiting, m.Idle)
			}
		}
		return nil
	}
	n, err := strconv.Atoi(args[0])
	if err != nil {
		return fmt.Errorf("concurrency %q: not a number", args[0])
	}
	ms, err := st.setConcurrency(e.Key, model, n)
	for _, m := range ms {
		fmt.Printf("%s: limit %d requested\n", m.ID, n)
	}
	return err
}

func liveState(e *Experiment) (map[string]any, error) {
	st, err := openStore(e.DB)
	if err != nil {
		return nil, err
	}
	defer st.db.Close()
	id, snap, err := st.liveRun(e.Key)
	if err != nil || id == 0 {
		return map[string]any{"running": false, "live": nil}, err
	}
	return map[string]any{"running": true, "live": snap}, nil
}

func checkPicks(vs []RVariant, cs []RCase, opts RunOpts) error {
	for _, n := range opts.Variants {
		if !slices.ContainsFunc(vs, func(v RVariant) bool { return v.Name == n }) {
			return fmt.Errorf("no variant %s", n)
		}
	}
	for _, k := range opts.Cases {
		if !slices.ContainsFunc(cs, func(c RCase) bool { return c.Test+"/"+c.ID == k }) {
			return fmt.Errorf("no test %s", k)
		}
	}
	return nil
}

// progress lets code deep in a job (provider retries, grading) update its runner row.
type progressKey struct{}

func withProgress(ctx context.Context, l *Live, id int) context.Context {
	return context.WithValue(ctx, progressKey{}, func(f func(*Runner)) {
		l.with(func() {
			if r := l.Runners[id]; r != nil {
				f(r)
			}
		})
	})
}

func progress(ctx context.Context, f func(*Runner)) {
	if p, ok := ctx.Value(progressKey{}).(func(func(*Runner))); ok {
		p(f)
	}
}

func setStep(ctx context.Context, s string) { progress(ctx, func(r *Runner) { r.doing(s, "") }) }

func setTool(ctx context.Context, names []string) {
	progress(ctx, func(r *Runner) { r.doing("Tool call", toolLabel(names)) })
}

func setGrading(ctx context.Context, check string) {
	progress(ctx, func(r *Runner) { r.State, r.Step, r.Tool, r.Check = "grading", "Grading", "", check })
}

func toolLabel(names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = strings.ReplaceAll(strings.TrimPrefix(n, "mcp__"), toolSep, ".")
	}
	return strings.Join(out, ", ")
}
