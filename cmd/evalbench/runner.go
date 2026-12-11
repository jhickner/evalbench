package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
)

type RunOpts struct {
	Limit    int      // first N cases per test (smoke test)
	Sample   int      // N random cases per test, seeded per experiment
	Tags     []string // only cases with any of these tags
	Failures bool     // rerun only jobs whose latest result failed or errored
	Variants []string // subset of variant names
	Fresh    bool     // rerun jobs that already have results
	Regrade  bool     // only regrade stored outputs; never call the subject model
	Ref      string   // branch; detected from git when empty
	Commit   string   // commit; detected from git when empty
	Live     *Live    // receives live progress; optional
	Label    string
	Cases    []string
	Retry    int64
	Jobs     int
	From     int64
}

// gitInfo reports the branch and commit of dir; empty when unknown or on a detached HEAD.
func gitInfo(dir string) (ref, commit string) {
	out := func(args ...string) string {
		b, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	}
	if ref = out("rev-parse", "--abbrev-ref", "HEAD"); ref == "HEAD" {
		ref = ""
	}
	return ref, out("rev-parse", "HEAD")
}

type job struct {
	v    *RVariant
	c    *RCase
	k    Job
	rep  int
	prev *Result // stored output to regrade instead of calling the model
}

// selectCases applies the tag filter, then a seeded per-test sample, then the first-N limit.
func selectCases(cs []RCase, opts RunOpts, seed string) []RCase {
	if len(opts.Cases) > 0 {
		cs = slices.DeleteFunc(slices.Clone(cs), func(c RCase) bool { return !slices.Contains(opts.Cases, c.Test+"/"+c.ID) })
	}
	if len(opts.Tags) > 0 {
		cs = slices.DeleteFunc(slices.Clone(cs), func(c RCase) bool { return !hasAny(c.Tags, opts.Tags) })
	}
	if opts.Sample > 0 {
		h := sha256.Sum256([]byte(seed))
		rng := rand.New(rand.NewPCG(binary.LittleEndian.Uint64(h[:8]), binary.LittleEndian.Uint64(h[8:16])))
		keep := map[*RCase]bool{}
		byTest := map[string][]*RCase{}
		for i := range cs {
			byTest[cs[i].Test] = append(byTest[cs[i].Test], &cs[i])
		}
		for _, t := range slices.Sorted(maps.Keys(byTest)) {
			ps := byTest[t]
			rng.Shuffle(len(ps), func(i, j int) { ps[i], ps[j] = ps[j], ps[i] })
			for _, p := range ps[:min(opts.Sample, len(ps))] {
				keep[p] = true
			}
		}
		var out []RCase
		for i := range cs {
			if keep[&cs[i]] {
				out = append(out, cs[i])
			}
		}
		cs = out
	}
	if opts.Limit <= 0 {
		return cs
	}
	var out []RCase
	seen := map[string]int{}
	for _, c := range cs {
		if seen[c.Test] < opts.Limit {
			seen[c.Test]++
			out = append(out, c)
		}
	}
	return out
}

// preflight fails when an arm's model is missing its API key or can't take the arm's effort setting.
func (e *Experiment) preflight(ctx context.Context, only []string) error {
	vs, err := e.variants()
	if err != nil {
		return err
	}
	for _, v := range vs {
		if len(only) > 0 && !slices.Contains(only, v.Name) {
			continue
		}
		m, err := e.project.model(v.V.Model)
		if err != nil {
			return err
		}
		if m.KeyMissing() {
			return fmt.Errorf("variant %s: model %s needs %s, which is not set in the server's environment", v.Name, m.ID, m.keyEnv())
		}
		if v.V.Agent != "" && m.Provider != "exec" {
			bin := claudeBin()
			if v.V.Agent == "client" {
				bin = clientBin()
			}
			if _, err := exec.LookPath(bin); err != nil {
				return fmt.Errorf("variant %s: agent %s needs %s on PATH: %w", v.Name, v.V.Agent, bin, err)
			}
		}
		if strings.HasPrefix(m.Provider, "openai") && m.BaseURL != "" {
			if err := reachable(ctx, m.BaseURL); err != nil {
				return fmt.Errorf("variant %s: model %s: %w", v.Name, m.ID, err)
			}
		}
		if v.V.Effort != "" && m.Provider == "anthropic" {
			p, err := newProvider(m)
			if err != nil {
				return err
			}
			if err := p.(*anthropicProvider).checkEffort(ctx, v.V.Effort); err != nil {
				return fmt.Errorf("variant %s: %w", v.Name, err)
			}
		}
	}
	return nil
}

// reachable fails when nothing answers at base; any HTTP response counts as up.
func reachable(ctx context.Context, base string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(base, "/")+"/models", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("%s is not reachable: %w", base, err)
	}
	resp.Body.Close()
	return nil
}

func run(ctx context.Context, e *Experiment, opts RunOpts) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	vs, err := e.variants()
	if err != nil {
		return err
	}
	if len(opts.Variants) > 0 {
		vs = slices.DeleteFunc(vs, func(v RVariant) bool { return !slices.Contains(opts.Variants, v.Name) })
	}
	cs, err := e.cases()
	if err != nil {
		return err
	}
	if err := checkPicks(vs, cs, opts); err != nil {
		return err
	}
	cs = selectCases(cs, opts, e.Key)
	repeats := e.Repeats
	type repKey struct {
		vh, ch string
		rep    int
	}
	var have map[repKey]Result
	if opts.Retry > 0 {
		st, err := openStore(e.DB)
		if err != nil {
			return err
		}
		rs, err := st.RunResults(opts.Retry)
		st.db.Close()
		if err != nil {
			return err
		}
		have = map[repKey]Result{}
		inRun := map[string]bool{}
		for _, r := range rs {
			have[repKey{r.VariantHash, r.CaseHash, r.Rep}] = r
			inRun[r.Test+"/"+r.CaseID] = true
			repeats = max(repeats, r.Rep+1)
		}
		cs = slices.DeleteFunc(cs, func(c RCase) bool { return !inRun[c.Test+"/"+c.ID] })
		errored, matched := 0, 0
		for _, r := range rs {
			if r.Error != "" {
				errored++
			}
		}
		for i := range vs {
			for j := range cs {
				k, err := cs[j].job(&vs[i])
				if err != nil {
					return err
				}
				for rep := range repeats {
					if r, ok := have[repKey{vs[i].Hash, k.Hash, rep}]; ok && r.Error != "" {
						matched++
					}
				}
			}
		}
		if errored == 0 {
			return fmt.Errorf("run #%d has no errored reps", opts.Retry)
		}
		if matched == 0 {
			return fmt.Errorf("none of run #%d's %d errored reps match the experiment's current variants and cases", opts.Retry, errored)
		}
		if matched < errored {
			fmt.Fprintf(os.Stderr, "run #%d: retrying %d of %d errored reps; the rest are filtered out or no longer match the experiment\n", opts.Retry, matched, errored)
		}
	}
	var tr *taskRun
	for _, c := range cs {
		if c.Work == nil {
			continue
		}
		for _, f := range c.Work.Starter {
			if _, err := os.Stat(f.From); err != nil {
				return fmt.Errorf("%s/%s starter: %w", c.Test, c.ID, err)
			}
		}
		for _, v := range vs {
			m, err := e.project.model(v.V.Model)
			if err != nil || m.Provider == "exec" {
				continue
			}
			if v.V.Agent == "" {
				return fmt.Errorf("variant %s: %s/%s has a workdir, which needs an exec subject or agent: claude-code or client; %s is %s", v.Name, c.Test, c.ID, m.ID, m.Provider)
			}
			if m.Provider != "anthropic" {
				return fmt.Errorf("variant %s: agent %s runs anthropic models; %s is %s", v.Name, v.V.Agent, m.ID, m.Provider)
			}
		}
		if tr == nil {
			root, err := e.project.workRoot()
			if err != nil {
				return err
			}
			tr = &taskRun{project: e.project, root: root, passEnv: e.project.passEnv()}
		}
	}

	lv := opts.Live
	if lv == nil {
		lv = newLive()
	}
	provs := map[string]Provider{}
	models := map[string]*ModelConfig{}
	paces := map[string]*pacer{}
	var servers []string
	for _, v := range vs {
		if _, ok := provs[v.V.Model]; ok {
			continue
		}
		m, err := e.project.model(v.V.Model)
		if err != nil {
			return err
		}
		if provs[v.V.Model], err = newProvider(m); err != nil {
			return err
		}
		models[v.V.Model] = m
		paces[v.V.Model] = &pacer{gap: time.Duration(m.DelayMS) * time.Millisecond}
	}
	for _, c := range cs {
		if c.Work == nil {
			for _, v := range vs {
				if v.V.Agent != "" {
					return fmt.Errorf("variant %s: agent %s needs a test with a workdir; %s/%s has none", v.Name, v.V.Agent, c.Test, c.ID)
				}
				servers = append(servers, v.V.MCP...)
			}
			break
		}
	}
	st, err := openStore(e.DB)
	if err != nil {
		return err
	}
	defer st.db.Close()
	if err := st.migrate(); err != nil {
		return err
	}
	if id, _, err := st.liveRun(e.Key); err != nil || id != 0 {
		return cmp.Or(err, fmt.Errorf("%s is already running as run #%d", e.Name, id))
	}
	if err := st.reapStale(e.Key); err != nil {
		return err
	}
	var src *Run
	if opts.From > 0 {
		if src, err = st.Run(opts.From); err != nil {
			return err
		}
		hash := map[string]string{}
		for _, a := range src.Arms {
			hash[a.Name] = a.Hash
		}
		vs = slices.DeleteFunc(vs, func(v RVariant) bool { return hash[v.Name] == "" })
		if len(vs) == 0 {
			return fmt.Errorf("none of run #%d's arms are variants of %s", opts.From, e.Name)
		}
		for i := range vs {
			vs[i].Hash = hash[vs[i].Name]
		}
		if opts.Label == "" {
			opts.Label = src.Label
		}
	}
	needTools := !opts.Regrade || slices.ContainsFunc(cs, func(c RCase) bool {
		return slices.ContainsFunc(c.Assert, func(a Assert) bool { return a.Type == "tool_args_valid" })
	})
	hub := &Hub{}
	if needTools {
		if hub, err = connectHub(ctx, e.project.dir(), e.project.MCP, servers); err != nil {
			return err
		}
	}
	defer hub.Close()
	g := &graders{judge: e.judge(st, false), cache: e.cache(st, false), embed: e.embedder(), hub: hub, passEnv: e.project.passEnv()}
	var arms []RunArm
	for _, v := range vs {
		arms = append(arms, RunArm{Name: v.Name, Label: v.V.Label, Model: v.V.Model, Context: strings.TrimPrefix(v.V.Context, "file://"),
			System: strings.TrimPrefix(v.V.System, "file://"), Hash: v.Hash, Parts: v.Parts})
	}
	ref, commit := gitInfo(e.project.dir())
	if opts.Ref != "" {
		ref = opts.Ref
	}
	if opts.Commit != "" {
		commit = opts.Commit
	}
	runID := opts.Retry
	if runID > 0 {
		err = st.ReopenRun(runID)
	} else {
		runID, err = st.NewRun(Run{Experiment: e.Key, Arms: arms, Limit: opts.Limit, Fresh: opts.Fresh,
			RunFlags: RunFlags{Regrade: opts.Regrade, Tags: opts.Tags, Sample: opts.Sample, Failures: opts.Failures, Cases: opts.Cases, Ref: ref, Commit: commit, Label: opts.Label}})
	}
	if err != nil {
		return err
	}
	if src != nil {
		if err := st.CopyResults(src.ID, runID); err != nil {
			return err
		}
	}
	lv.setRun(runID, cs)
	unpublish := func() {}
	defer func() {
		status := "done"
		if ctx.Err() != nil {
			status = "stopped"
		}
		st.FinishRun(runID, status)
		unpublish()
	}()
	if tr != nil {
		tr.runID, tr.st = runID, st
	}

	var jobs []job
	for i := range vs {
		v := &vs[i]
		a := &LiveArm{Name: v.Name, Label: v.V.Label, Model: v.V.Model, Context: v.V.Context, Priced: models[v.V.Model].Price != [2]float64{} || models[v.V.Model].targetHash() != ""}
		for j := range cs {
			c := &cs[j]
			k, err := c.job(v)
			if err != nil {
				return err
			}
			for rep := range repeats {
				if src != nil {
					if prev, ok := st.RunResult(src.ID, v.Hash, c.Test, c.ID, rep); ok {
						a.Total++
						jobs = append(jobs, job{v, c, k, rep, &prev})
					}
					continue
				}
				if have != nil {
					prev, ok := have[repKey{v.Hash, k.Hash, rep}]
					if !ok {
						continue
					}
					a.Total++
					if prev.Error == "" {
						a.Cached++
						if prev.Pass {
							a.Pass++
						} else {
							a.Fail++
						}
						continue
					}
					jobs = append(jobs, job{v, c, k, rep, nil})
					lv.Redo = append(lv.Redo, RepRef{Arm: v.Name, Test: c.Test, Case: c.ID, Rep: rep})
					continue
				}
				fresh := opts.Fresh
				if opts.Failures {
					last, ok := st.GetLabel(opts.Label, v.Hash, k.Hash, rep)
					if !ok {
						continue
					}
					fresh = last.Error != "" || (!last.Pass && last.GraderHash == c.GraderHash)
				}
				if !fresh {
					if pass, ok := st.Reuse(runID, opts.Label, v.Hash, k.Hash, c.GraderHash, rep); ok {
						a.Total++
						a.Cached++
						if pass {
							a.Pass++
						} else {
							a.Fail++
						}
						continue
					}
					if prev, ok := st.Latest(opts.Label, v.Hash, k.Hash, rep); ok {
						a.Total++
						jobs = append(jobs, job{v, c, k, rep, &prev})
						continue
					}
				}
				if !opts.Regrade {
					a.Total++
					jobs = append(jobs, job{v, c, k, rep, nil})
				}
			}
		}
		lv.with(func() { lv.addArm(a) })
	}
	var keys []string
	queues := map[string][]job{}
	for _, j := range interleave(jobs) {
		k := j.v.V.Model
		if j.prev != nil {
			k = ""
		}
		if _, ok := queues[k]; !ok {
			keys = append(keys, k)
		}
		queues[k] = append(queues[k], j)
	}
	limiters := map[string]*limiter{}
	for _, k := range keys {
		n := 0
		for _, v := range vs {
			if k == "" || v.V.Model == k {
				n += e.Concurrency
			}
		}
		if k != "" {
			n = min(n, models[k].Concurrency)
		}
		if opts.Jobs > 0 {
			n = min(n, opts.Jobs)
		}
		limiters[k] = lv.addLimiter(k, n)
		lv.addQueue(k, queues[k])
	}
	lv.with(func() {
		lv.seq = 0
		for _, a := range lv.Arms {
			lv.seq += a.Cached
		}
	})
	unpublish = lv.publish(st, cancel)
	if opts.Retry > 0 {
		fmt.Fprintf(os.Stderr, "%s: retrying %d errored reps into run #%d\n", e.Name, len(jobs), runID)
	} else {
		fmt.Fprintf(os.Stderr, "%s: %d variants x %d cases x %d repeats, %d jobs to run\n", e.Name, len(vs), len(cs), e.Repeats, len(jobs))
	}

	printProgress := func() {
		var parts []string
		lv.with(func() {
			for _, a := range lv.Arms {
				parts = append(parts, fmt.Sprintf("%s %d/%d done, %d pass, %d fail, %d err", a.Name, a.Pass+a.Fail+a.Err, a.Total, a.Pass, a.Fail, a.Err))
			}
			lv.occupancy()
			parts = append(parts, fmt.Sprintf("runners %d working, %d waiting, %d idle", len(lv.Runners), lv.WaitingTotal, lv.Idle))
		})
		fmt.Fprintln(os.Stderr, strings.Join(parts, " · "))
	}
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	go func() {
		for range tick.C {
			printProgress()
		}
	}()

	fl := &flight{peaks: map[*int]struct{}{}}
	exec := func(j job, id int) {
		var r Result
		if j.prev != nil {
			r = regradeJob(withProgress(ctx, lv, id), j, g, tr)
		} else {
			peak := fl.enter()
			pctx := withProgress(ctx, lv, id)
			var tries []Try
			if old, ok := have[repKey{j.v.Hash, j.k.Hash, j.rep}]; ok && opts.Retry > 0 && old.Error != "" {
				tries = append(old.Retries, tryOf(old))
			}
			for n := 1; ; n++ {
				jctx, cancel := context.WithCancel(pctx)
				if t := j.v.V.Timeout; t > 0 && j.c.Work == nil {
					jctx, cancel = context.WithTimeout(jctx, time.Duration(t)*time.Second)
				}
				if j.c.Work != nil {
					r = runTask(jctx, j, models[j.v.V.Model], paces[j.v.V.Model], tr, g)
				} else {
					r = runJob(jctx, j, provs[j.v.V.Model], models[j.v.V.Model], paces[j.v.V.Model], hub, g)
				}
				if errors.Is(jctx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
					r.Error, r.Pass = fmt.Sprintf("timeout after %ds", j.v.V.Timeout), false
				}
				cancel()
				if ctx.Err() != nil || !retryable(r) || n >= maxTries {
					break
				}
				r.At = now()
				tries = append(tries, tryOf(r))
				if r.JobDir != "" && tr != nil && strings.HasPrefix(r.JobDir, tr.root+string(os.PathSeparator)) {
					os.RemoveAll(r.JobDir)
				}
				fmt.Fprintf(os.Stderr, "%s %s #%d: try %d of %d errored, retrying: %s\n", j.v.Name, j.c.ID, j.rep, n, maxTries, trunc(r.Error, 200))
				progress(pctx, func(x *Runner) { x.doing(fmt.Sprintf("Retrying, try %d of %d", n+1, maxTries), trunc(r.Error, 80)) })
				lv.retried(j.v.Name, r.CostUSD)
			}
			r.Tries, r.Retries = len(tries)+1, tries
			r.Concurrency = cmp.Or(r.Concurrency, fl.leave(peak))
		}
		r.RunID = runID
		if ctx.Err() != nil {
			if r.Status == "stopped" {
				if err := st.Put(r); err != nil {
					fmt.Fprintln(os.Stderr, "store:", err)
				}
			}
			lv.dropRunner(id)
			return
		}
		if err := st.Put(r); err != nil {
			fmt.Fprintln(os.Stderr, "store:", err)
		} else if old := have[repKey{r.VariantHash, r.CaseHash, r.Rep}].JobDir; old != "" && old != r.JobDir && tr != nil && strings.HasPrefix(old, tr.root+string(os.PathSeparator)) {
			os.RemoveAll(old)
		}
		detail := fmt.Sprintf("%d turns · %.1fs", r.Turns, float64(r.LatencyMS)/1000)
		if r.Error != "" {
			detail = trunc(r.Error, 200)
			fmt.Fprintf(os.Stderr, "%s %s #%d: %s\n", j.v.Name, j.c.ID, j.rep, detail)
		} else if !r.Pass {
			detail = failDetail(r.Grades)
		}
		cost := 0.0
		if !r.Cached {
			cost = r.CostUSD
		}
		lv.finishRunner(id, r, cost, detail)
	}
	var wg sync.WaitGroup
	for k, q := range queues {
		g := limiters[k]
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, j := range q {
				if !g.acquire(ctx) {
					return
				}
				id := lv.take(k, j)
				wg.Add(1)
				go func() {
					defer wg.Done()
					defer g.release()
					exec(j, id)
				}()
			}
		}()
	}
	wg.Wait()
	printProgress()
	return context.Cause(ctx)
}

// interleave orders jobs round-robin across arms, keeping each arm's own order.
func interleave(jobs []job) []job {
	var names []string
	byArm := map[string][]job{}
	for _, j := range jobs {
		if _, ok := byArm[j.v.Name]; !ok {
			names = append(names, j.v.Name)
		}
		byArm[j.v.Name] = append(byArm[j.v.Name], j)
	}
	out := make([]job, 0, len(jobs))
	for i := 0; len(out) < len(jobs); i++ {
		for _, n := range names {
			if i < len(byArm[n]) {
				out = append(out, byArm[n][i])
			}
		}
	}
	return out
}

// maxTries caps how often one rep runs when it keeps ending in an error (refusal, API error, crash).
const maxTries = 3

func retryable(r Result) bool {
	return r.Error != "" && r.Status != "stopped" && !strings.HasPrefix(r.Error, "grading: ")
}

func tryOf(r Result) Try {
	return Try{Error: r.Error, Status: r.Status, Turns: r.Turns, LatencyMS: r.LatencyMS, CostUSD: r.CostUSD, At: cmp.Or(r.At, now())}
}

func failDetail(grades string) string {
	var gs []Grade
	json.Unmarshal([]byte(grades), &gs)
	for _, g := range gs {
		if !g.Pass {
			return trunc(g.Type+": "+g.Detail, 200)
		}
	}
	return "fail"
}

type flight struct {
	mu    sync.Mutex
	cur   int
	peaks map[*int]struct{}
}

func (f *flight) enter() *int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cur++
	p := new(int)
	f.peaks[p] = struct{}{}
	for q := range f.peaks {
		*q = max(*q, f.cur)
	}
	return p
}

func (f *flight) leave(p *int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cur--
	delete(f.peaks, p)
	return *p
}

type limiter struct {
	mu      sync.Mutex
	n, busy int
	wake    chan struct{}
}

func newLimiter(n int) *limiter { return &limiter{n: n, wake: make(chan struct{})} }

func (g *limiter) acquire(ctx context.Context) bool {
	for ctx.Err() == nil {
		g.mu.Lock()
		if g.busy < g.n {
			g.busy++
			g.mu.Unlock()
			return true
		}
		w := g.wake
		g.mu.Unlock()
		select {
		case <-w:
		case <-ctx.Done():
		}
	}
	return false
}

func (g *limiter) update(f func()) {
	g.mu.Lock()
	f()
	close(g.wake)
	g.wake = make(chan struct{})
	g.mu.Unlock()
}

func (g *limiter) release() { g.update(func() { g.busy-- }) }

func (g *limiter) setLimit(n int) { g.update(func() { g.n = n }) }

// pacer enforces a minimum gap between calls to one model.
type pacer struct {
	mu   sync.Mutex
	gap  time.Duration
	next time.Time
}

func (p *pacer) wait(ctx context.Context) error {
	if p == nil || p.gap == 0 {
		return nil
	}
	p.mu.Lock()
	at := p.next
	if now := time.Now(); now.After(at) {
		at = now
	}
	p.next = at.Add(p.gap)
	p.mu.Unlock()
	select {
	case <-time.After(time.Until(at)):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (j job) messages() (system string, prior []Message, user []Part) {
	// system messages in a transcript prompt extend the arm's system prompt
	system = j.v.System
	for _, m := range j.k.Msgs[:len(j.k.Msgs)-1] {
		if m.Role == "system" {
			system = strings.TrimSpace(system + "\n\n" + textOf(m.Parts))
		} else {
			prior = append(prior, m)
		}
	}
	return system, prior, j.k.Msgs[len(j.k.Msgs)-1].Parts
}

func (j job) targetInput() TargetInput {
	system, _, user := j.messages()
	in := TargetInput{Prompt: textOf(user), System: system, Context: j.v.Ctx, Vars: j.c.Vars, CaseID: j.c.ID, args: j.v.V.Args, env: j.v.V.Env}
	if len(j.k.Msgs) > 1 {
		in.Messages = j.k.Msgs
	}
	return in
}

func runJob(ctx context.Context, j job, p Provider, m *ModelConfig, pace *pacer, hub *Hub, g *graders) Result {
	r := Result{VariantHash: j.v.Hash, CaseHash: j.k.Hash, Rep: j.rep, Test: j.c.Test, CaseID: j.c.ID}
	start := time.Now()
	system, prior, user := j.messages()
	if t, ok := p.(target); ok {
		progress(ctx, func(x *Runner) { x.doing("Calling target", ""); x.Turn = 1 })
		in := j.targetInput()
		var turn Turn
		var tr any
		err := pace.wait(ctx)
		if err == nil {
			turn, tr, err = t.Call(ctx, in)
		}
		r.LatencyMS = time.Since(start).Milliseconds()
		r.Turns, r.InTok, r.OutTok, r.Output, r.CostUSD = max(turn.Turns, 1), turn.InTok, turn.OutTok, turn.Text, m.cost(turn.InTok, turn.OutTok)
		if turn.Cost != nil {
			r.CostUSD = *turn.Cost
		}
		r.ToolCallCount = len(turn.Calls)
		if rep := turn.reply; rep != nil {
			u := rep.usage()
			r.Status, r.Metrics = rep.Status, rep.Metrics
			r.ToolCallCount = cmp.Or(u.ToolCalls, r.ToolCallCount)
			r.MCPCallCount = u.MCPCalls
			rep.fill(&r)
		}
		trb, _ := json.Marshal(tr)
		cl, _ := json.Marshal(turn.Calls)
		r.Transcript, r.Calls = string(trb), string(cl)
		if err != nil {
			r.Error = err.Error()
			return r
		}
		gradeInto(ctx, &r, j.v, j.c, turn.Calls, g, nil)
		return r
	}
	conv := p.Start(j.v.V, system, hub.Tools(j.v.V.MCP), prior)
	var calls []ToolCall
	var results []ToolResult
	err := fmt.Errorf("no final answer after %d turns", j.v.V.MaxTurns)
	for r.Turns < j.v.V.MaxTurns {
		progress(ctx, func(x *Runner) { x.doing("Model call", ""); x.Turn = r.Turns + 1 })
		var t Turn
		terr := pace.wait(ctx)
		if terr == nil {
			t, terr = conv.Send(ctx, user, results)
		}
		r.Turns++
		r.InTok += t.InTok
		r.OutTok += t.OutTok
		progress(ctx, func(x *Runner) { x.Tokens, x.Cost = r.InTok+r.OutTok, m.cost(r.InTok, r.OutTok) })
		r.Output = t.Text
		if terr != nil {
			err = terr
			break
		}
		if len(t.Calls) == 0 {
			err = nil
			break
		}
		names := make([]string, len(t.Calls))
		for i, c := range t.Calls {
			names[i] = c.Name
		}
		setTool(ctx, names)
		user, results = nil, make([]ToolResult, len(t.Calls))
		var wg sync.WaitGroup
		for i, c := range t.Calls {
			wg.Add(1)
			go func() { defer wg.Done(); results[i] = hub.Call(ctx, c) }()
		}
		wg.Wait()
		calls = append(calls, t.Calls...)
	}
	r.LatencyMS = time.Since(start).Milliseconds()
	r.CostUSD = m.cost(r.InTok, r.OutTok)
	tr, _ := json.Marshal(conv.History())
	cl, _ := json.Marshal(calls)
	r.Transcript, r.Calls = string(tr), string(cl)
	if err != nil {
		r.Error = err.Error()
		return r
	}
	gradeInto(ctx, &r, j.v, j.c, calls, g, nil)
	return r
}

// regradeJob grades a stored output against the current asserts without calling the subject model.
func regradeJob(ctx context.Context, j job, g *graders, tr *taskRun) Result {
	r := *j.prev
	r.Cached, r.Test, r.CaseID = true, j.c.Test, j.c.ID
	var calls []ToolCall
	json.Unmarshal([]byte(r.Calls), &calls)
	if j.c.Work != nil {
		return regradeTask(ctx, j, r, calls, g, tr)
	}
	gradeInto(ctx, &r, j.v, j.c, calls, g, nil)
	return r
}

// graders holds what grading needs beyond the job; hub is nil when tools are not connected.
type graders struct {
	judge   Judge
	cache   Cache
	embed   Embedder
	hub     *Hub
	offline bool
	passEnv []string
}

func gradeInto(ctx context.Context, r *Result, v *RVariant, c *RCase, calls []ToolCall, g *graders, t *taskEnv) {
	env := &gradeEnv{Output: r.Output, Calls: calls, Vars: c.Vars, CaseID: c.ID, Dir: c.Dir, Latency: r.LatencyMS, Cost: r.CostUSD,
		Judge: g.judge, Cache: g.cache, Embed: g.embed, Offline: g.offline, Test: c.Test, Task: t, Usage: resultUsage(r), Status: r.Status, PassEnv: g.passEnv}
	var labels []string
	if t != nil {
		labels = workLabels(r, t.work)
		r.Labels = labels
	}
	if g.hub != nil {
		env.Schemas = map[string]map[string]any{}
		for _, t := range g.hub.Tools(v.V.MCP) {
			env.Schemas[t.Name] = t.Schema
		}
	}
	grades, pass, score, err := gradeAll(ctx, c.Assert, c.Threshold, env)
	if err != nil {
		r.Error = "grading: " + err.Error()
		return
	}
	for _, gr := range grades {
		for _, l := range gr.Labels {
			if !slices.Contains(labels, l) {
				labels = append(labels, l)
			}
		}
	}
	gb, _ := json.Marshal(grades)
	r.Grades, r.Pass, r.Score, r.GraderHash, r.Labels = string(gb), pass, score, c.GraderHash, labels
}

func (e *Experiment) retryTarget(opts RunOpts) error {
	switch {
	case opts.Regrade:
		return fmt.Errorf("-retry reruns errored reps; regrade has no model calls to retry")
	case opts.Fresh || opts.Failures:
		return fmt.Errorf("-retry reruns only the run's errored reps; drop -fresh and -failures")
	case opts.Label != "":
		return fmt.Errorf("-retry keeps the run's own label; drop -label")
	}
	st, err := openStore(e.DB)
	if err != nil {
		return err
	}
	defer st.db.Close()
	runs, err := st.Runs(e.Key)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(runs, func(r Run) bool { return r.ID == opts.Retry })
	if i < 0 {
		return fmt.Errorf("run #%d: %w in %s", opts.Retry, errNotFound, e.Key)
	}
	r := runs[i]
	if r.Status == "running" {
		return fmt.Errorf("run #%d is still running", r.ID)
	}
	if r.Regrade {
		return fmt.Errorf("run #%d is a regrade; it made no model calls to retry", r.ID)
	}
	models := map[string]bool{}
	for _, a := range r.Arms {
		models[a.Model] = true
	}
	if e.Model == "" && len(models) == 1 {
		vs, err := e.variants()
		if err != nil {
			return err
		}
		if m := r.Arms[0].Model; slices.ContainsFunc(vs, func(v RVariant) bool { return v.V.Model != m }) {
			e.Model = m
		}
	}
	return nil
}
