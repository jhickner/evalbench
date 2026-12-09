package main

import (
	"fmt"
	"slices"
	"strings"
)

// caseStatus classifies each case of one arm across its repeats: pass when every non-error
// repeat passed, fail when none did, flaky when some did, error when every repeat errored.
func caseStatus(rs []RunResult, arm string) map[string]caseState {
	type tally struct{ ok, pass, errored int }
	n := map[string]*tally{}
	for _, r := range rs {
		if r.Arm != arm {
			continue
		}
		k := r.Test + "/" + r.CaseID
		t := n[k]
		if t == nil {
			t = &tally{}
			n[k] = t
		}
		if r.Error != "" {
			t.errored++
			continue
		}
		t.ok++
		if r.Pass {
			t.pass++
		}
	}
	out := map[string]caseState{}
	for k, t := range n {
		s := caseState{errored: t.errored}
		switch {
		case t.ok == 0:
			s.status = "error"
		case t.pass == t.ok:
			s.status = "pass"
		case t.pass == 0:
			s.status = "fail"
		default:
			s.status = "flaky"
		}
		out[k] = s
	}
	return out
}

type caseState struct {
	status  string
	errored int
}

type CaseChange struct {
	Key         string `json:"key"` // test/case_id
	From        string `json:"from"`
	To          string `json:"to"`
	Kind        string `json:"kind"` // regression | degraded | fixed | improved | errored
	FromErrored int    `json:"from_errored_left_out,omitempty"`
	ToErrored   int    `json:"to_errored_left_out,omitempty"`
}

var changeKinds = map[[2]string]string{
	{"pass", "fail"}:  "regression",
	{"pass", "flaky"}: "degraded",
	{"flaky", "fail"}: "degraded",
	{"fail", "pass"}:  "fixed",
	{"flaky", "pass"}: "fixed",
	{"fail", "flaky"}: "improved",
}

var kindOrder = []string{"regression", "degraded", "errored", "improved", "fixed"}

// compareCases lists cases whose status changed between two arms, and as errored every case
// whose reps all errored on exactly one side. Cases missing from either side aren't comparable and are left out.
func compareCases(from []RunResult, fromArm string, to []RunResult, toArm string) []CaseChange {
	a, b := caseStatus(from, fromArm), caseStatus(to, toArm)
	out := []CaseChange{}
	for k, sb := range b {
		sa, ok := a[k]
		if !ok {
			continue
		}
		if sa.status == "error" && sb.status == "error" {
			continue
		}
		kind := changeKinds[[2]string{sa.status, sb.status}]
		if sa.status == "error" || sb.status == "error" {
			kind = "errored"
		}
		if kind == "" {
			continue
		}
		out = append(out, CaseChange{Key: k, From: sa.status, To: sb.status, Kind: kind, FromErrored: sa.errored, ToErrored: sb.errored})
	}
	slices.SortFunc(out, func(x, y CaseChange) int {
		if d := slices.Index(kindOrder, x.Kind) - slices.Index(kindOrder, y.Kind); d != 0 {
			return d
		}
		return strings.Compare(x.Key, y.Key)
	})
	return out
}

func countKind(cs []CaseChange, kind string) int {
	n := 0
	for _, c := range cs {
		if c.Kind == kind {
			n++
		}
	}
	return n
}

type RunCompare struct {
	ID      string       `json:"id"`
	Label   string       `json:"label"`
	From    string       `json:"from"`
	To      string       `json:"to"`
	FromRun int64        `json:"from_run"`
	FromArm string       `json:"from_arm"`
	ToArm   string       `json:"to_arm"`
	Changed bool         `json:"changed"` // the arm's configuration differs between the two runs
	Changes []CaseChange `json:"changes"`
}

// isFull reports a run that covers every case; smoke tests, samples, filtered and in-progress runs don't.
func isFull(r Run) bool {
	return r.Limit == 0 && r.Sample == 0 && len(r.Tags) == 0 && !r.Failures && r.Status != "running"
}

func runCompares(d, base *RunDetail) []RunCompare {
	out := []RunCompare{}
	if base != nil {
		out = append(out, armCompares(base, d)...)
	}
	arms := d.Run.Arms
	for _, a := range arms[min(1, len(arms)):] {
		out = append(out, RunCompare{ID: "arm:" + a.Name, Label: arms[0].Name + " → " + a.Name, From: arms[0].Name, To: a.Name,
			FromRun: d.Run.ID, FromArm: arms[0].Name, ToArm: a.Name, Changes: compareCases(d.Results, arms[0].Name, d.Results, a.Name)})
	}
	return out
}

// armCompares compares each arm of cur with the same-named arm of base.
func armCompares(base, cur *RunDetail) []RunCompare {
	var out []RunCompare
	for _, a := range cur.Run.Arms {
		i := slices.IndexFunc(base.Run.Arms, func(b RunArmSummary) bool { return b.Name == a.Name })
		if i < 0 {
			continue
		}
		from, to := fmt.Sprintf("#%d", base.Run.ID), fmt.Sprintf("#%d", cur.Run.ID)
		out = append(out, RunCompare{ID: fmt.Sprintf("run%d:%s", base.Run.ID, a.Name), Label: fmt.Sprintf("%s  %s → %s", a.Name, from, to),
			From: from, To: to, FromRun: base.Run.ID, FromArm: a.Name, ToArm: a.Name, Changed: base.Run.Arms[i].Hash != a.Hash,
			Changes: compareCases(base.Results, a.Name, cur.Results, a.Name)})
	}
	return out
}

type ArmCheck struct {
	Name     string       `json:"name"`
	Jobs     int          `json:"jobs"`
	Bad      int          `json:"bad"` // failed or errored jobs
	Rate     float64      `json:"rate"`
	BaseRate *float64     `json:"base_rate,omitempty"`
	Changes  []CaseChange `json:"changes"` // vs the baseline
}

type Check struct {
	Run      *RunDetail `json:"run"`
	Baseline *RunDetail `json:"baseline,omitempty"`
	Arms     []ArmCheck `json:"arms"`
}

func errRate(a RunArmSummary) (bad int, rate float64) {
	bad = a.Jobs - a.Pass
	if a.Jobs > 0 {
		rate = float64(bad) / float64(a.Jobs)
	}
	return bad, rate
}

func checkRun(d, base *RunDetail) Check {
	c := Check{Run: d, Baseline: base, Arms: []ArmCheck{}}
	for _, a := range d.Run.Arms {
		if a.Jobs == 0 {
			continue
		}
		ac := ArmCheck{Name: a.Name, Jobs: a.Jobs, Changes: []CaseChange{}}
		ac.Bad, ac.Rate = errRate(a)
		if base != nil {
			if i := slices.IndexFunc(base.Run.Arms, func(b RunArmSummary) bool { return b.Name == a.Name }); i >= 0 && base.Run.Arms[i].Jobs > 0 {
				_, br := errRate(base.Run.Arms[i])
				ac.BaseRate = &br
				ac.Changes = compareCases(base.Results, a.Name, d.Results, a.Name)
			}
		}
		c.Arms = append(c.Arms, ac)
	}
	return c
}

func sameModels(base []RunArm, cur []RunArmSummary) bool {
	shared := 0
	for _, a := range cur {
		i := slices.IndexFunc(base, func(b RunArm) bool { return b.Name == a.Name })
		if i < 0 {
			continue
		}
		if base[i].Model != a.Model {
			return false
		}
		shared++
	}
	return shared > 0
}

// pickBaseline picks the run to compare against: explicit, else the pinned run, else the latest
// complete full run on main; pinned and main runs must have run on the same models.
func pickBaseline(e *Experiment, runs []Run, pinned int64, cur RunSummary, explicit int64) (*Run, error) {
	find := func(id int64) int { return slices.IndexFunc(runs, func(r Run) bool { return r.ID == id }) }
	if explicit != 0 {
		i := find(explicit)
		if i < 0 {
			return nil, fmt.Errorf("baseline run %d: %w", explicit, errNotFound)
		}
		return &runs[i], nil
	}
	if i := find(pinned); i >= 0 && pinned != cur.ID && sameModels(runs[i].Arms, cur.Arms) {
		return &runs[i], nil
	}
	for i, r := range runs {
		if r.ID < cur.ID && r.Status == "done" && isFull(r) && r.Ref == "main" && sameModels(r.Arms, cur.Arms) {
			return &runs[i], nil
		}
	}
	return nil, nil
}

type BaselineResult struct {
	Baseline *RunSummary `json:"baseline"`
	Arms     []ArmCheck  `json:"arms"`
}

func baselineResult(c Check) *BaselineResult {
	var base *RunSummary
	if c.Baseline != nil {
		base = &c.Baseline.Run
	}
	return &BaselineResult{Baseline: base, Arms: c.Arms}
}

func findBaseline(e *Experiment, d *RunDetail, explicit int64) (*RunDetail, error) {
	st, err := openStore(e.DB)
	if err != nil {
		return nil, err
	}
	defer st.db.Close()
	runs, err := st.Runs(e.Key)
	if err != nil {
		return nil, err
	}
	pinned, err := st.Pinned(e.Key)
	if err != nil {
		return nil, err
	}
	b, err := pickBaseline(e, runs, pinned, d.Run, explicit)
	if err != nil || b == nil {
		return nil, err
	}
	return loadRun(e, st, *b)
}
