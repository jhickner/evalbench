package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strings"
)

type VariantReport struct {
	Name       string             `json:"name"`
	Label      string             `json:"label"`
	Provider   string             `json:"provider"`
	Model      string             `json:"model"`
	System     string             `json:"system"`
	Context    string             `json:"context"`
	MCP        []string           `json:"mcp"`
	Done       int                `json:"done"`
	Total      int                `json:"total"`
	Pass       int                `json:"pass"`
	Errors     int                `json:"errors"`
	InPerCase  int64              `json:"in_per_case"`
	OutPerCase int64              `json:"out_per_case"`
	P50MS      int64              `json:"p50_ms"`
	Turns      float64            `json:"turns"`
	CostUSD    float64            `json:"cost_usd"`
	Priced     bool               `json:"priced"`
	Fails      map[string]int     `json:"fails"`
	Score      float64            `json:"score"`   // mean case score
	Metrics    map[string]float64 `json:"metrics"` // mean score per named metric
	MetricN    map[string]int     `json:"metric_n"`
	ToolCalls  float64            `json:"tool_calls"`
	Stale      int                `json:"stale"` // results whose grades predate the current graders and need an LLM judge to regrade
	Changed    int                `json:"changed"`
	Mixed      int                `json:"mixed"`
	RanHashes  []string           `json:"ran_hashes,omitempty"`
	Hash       string             `json:"hash"`
	AgentStat
	Outcomes
}

type Flip struct {
	Test        string `json:"test"`
	ID          string `json:"id"`
	Description string `json:"description"`
	Fixed       bool   `json:"fixed"`
	From        string `json:"from"`
	To          string `json:"to"`
	FromErrored int    `json:"from_errored_left_out,omitempty"`
	ToErrored   int    `json:"to_errored_left_out,omitempty"`
}

type Compare struct {
	From         string `json:"from"`
	To           string `json:"to"`
	Fixed        int    `json:"fixed"`
	Regressed    int    `json:"regressed"`
	Unchanged    int    `json:"unchanged"`
	Errored      int    `json:"errored"`
	FromErrored  int    `json:"from_errored_left_out"`
	ToErrored    int    `json:"to_errored_left_out"`
	Flips        []Flip `json:"flips"`
	ErroredCases []Flip `json:"errored_cases"`
}

type caseTally struct{ ok, pass, errored int }

func (t caseTally) status() string {
	switch {
	case t.ok == 0:
		return "error"
	case t.pass*2 > t.ok:
		return "pass"
	}
	return "fail"
}

type Report struct {
	Name     string          `json:"name"`
	Label    string          `json:"label,omitempty"`
	Runs     []int64         `json:"runs,omitempty"`
	Tests    []string        `json:"tests"`
	Tags     []string        `json:"tags"` // every case tag in the experiment, for run filters
	Repeats  int             `json:"repeats"`
	K        int             `json:"k"`
	Variants []VariantReport `json:"variants"`
	Compares []Compare       `json:"compares"`
}

func buildReport(e *Experiment, opts RunOpts) (*Report, error) {
	vs, err := e.variants()
	if err != nil {
		return nil, err
	}
	if len(opts.Variants) > 0 {
		vs = slices.DeleteFunc(vs, func(v RVariant) bool { return !slices.Contains(opts.Variants, v.Name) })
	}
	cs, err := e.cases()
	if err != nil {
		return nil, err
	}
	tags := []string{}
	for _, c := range cs {
		for _, t := range c.Tags {
			if !slices.Contains(tags, t) {
				tags = append(tags, t)
			}
		}
	}
	slices.Sort(tags)
	cs = selectCases(cs, opts, e.Key)
	st, err := openStore(e.DB)
	if err != nil {
		return nil, err
	}
	defer st.db.Close()
	g := &graders{judge: e.judge(st, true), cache: e.cache(st, true), embed: e.embedder(), offline: true}

	rep := &Report{Name: e.Name, Label: opts.Label, Tests: e.Tests, Tags: tags, Repeats: e.Repeats, K: e.k()}
	var byLabel map[labelKey]Result
	var labelArm map[string]string
	if opts.Label != "" {
		if byLabel, rep.Runs, labelArm, err = st.LabelResults(e.Key, opts.Label); err != nil {
			return nil, err
		}
		if len(rep.Runs) == 0 {
			return nil, fmt.Errorf("no runs of %s labeled %q", e.Key, opts.Label)
		}
	}
	// majority-of-repeats pass per case, per variant
	tallies := map[string]map[int]caseTally{}
	for _, v := range vs {
		var provider string
		m := e.project.find(v.V.Model)
		if m != nil {
			provider = m.Provider
		}
		vr := VariantReport{Name: v.Name, Label: v.V.Label, Provider: provider, Model: v.V.Model, System: strings.TrimPrefix(v.V.System, "file://"),
			Context: strings.TrimPrefix(v.V.Context, "file://"), MCP: v.V.MCP, Total: len(cs) * e.Repeats, Fails: map[string]int{}, Metrics: map[string]float64{}, Hash: v.Hash}
		var in, out int64
		var turns int
		var lat []int64
		var score float64
		var calls int
		var rss []float64
		var rts []string
		metricN := map[string]int{}
		acc := newOutcomeAcc()
		tallies[v.Name] = map[int]caseTally{}
		for i, c := range cs {
			k, err := c.job(&v)
			if err != nil {
				return nil, err
			}
			var t caseTally
			for r := 0; r < e.Repeats; r++ {
				var res Result
				var ok bool
				if byLabel != nil {
					res, ok = byLabel[labelKey{v.Name, c.Test, c.ID, r}]
					if ok && res.VariantHash != labelArm[v.Name] {
						vr.Mixed++
					}
					if ok && (res.VariantHash != v.Hash || res.CaseHash != k.Hash) {
						vr.Changed++
						if !slices.Contains(vr.RanHashes, res.VariantHash) && res.VariantHash != v.Hash {
							vr.RanHashes = append(vr.RanHashes, res.VariantHash)
						}
					}
				} else {
					res, ok = st.GetLabel("", v.Hash, k.Hash, r)
				}
				if !ok {
					continue
				}
				if res.Error != "" {
					vr.Errors++
					t.errored++
					acc.add(c.Test+"/"+c.ID, false, true, res.TimedOut, res.LatencyMS, res.CostUSD, res.Labels)
					continue
				}
				if res.GraderHash != c.GraderHash {
					var calls []ToolCall
					json.Unmarshal([]byte(res.Calls), &calls)
					rg := res
					if gradeInto(context.Background(), &rg, &v, &c, calls, g, nil); rg.Error == "" {
						res = rg
					} else {
						vr.Stale++
					}
				}
				vr.Done++
				score += res.Score
				calls += res.ToolCallCount
				if res.PeakRSSMB > 0 {
					rss = append(rss, res.PeakRSSMB)
				}
				if res.Runtime != "" {
					rts = append(rts, res.Runtime)
				}
				vr.Concurrency = max(vr.Concurrency, res.Concurrency)
				t.ok++
				in += res.InTok
				out += res.OutTok
				turns += res.Turns
				lat = append(lat, res.LatencyMS)
				if res.Pass {
					vr.Pass++
					t.pass++
				}
				acc.add(c.Test+"/"+c.ID, res.Pass, false, res.TimedOut, res.LatencyMS, res.CostUSD, res.Labels)
				var gs []Grade
				json.Unmarshal([]byte(res.Grades), &gs)
				for _, g := range gs {
					if !g.Pass {
						vr.Fails[strings.TrimSpace(g.Type+" "+g.Path)]++
					}
				}
				addMetrics(vr.Metrics, metricN, res.Metrics, gs)
			}
			if t.ok+t.errored > 0 {
				tallies[v.Name][i] = t
			}
		}
		vr.Priced, vr.CostUSD = acc.cost > 0 || (m != nil && m.Price != [2]float64{}), acc.cost
		if vr.Done > 0 {
			vr.InPerCase, vr.OutPerCase = in/int64(vr.Done), out/int64(vr.Done)
			vr.Turns = float64(turns) / float64(vr.Done)
			vr.ToolCalls = float64(calls) / float64(vr.Done)
			vr.Score = score / float64(vr.Done)
			slices.Sort(lat)
			vr.P50MS = lat[len(lat)/2]
		}
		for k, n := range metricN {
			vr.Metrics[k] /= float64(n)
		}
		vr.MetricN = metricN
		vr.Runtime = runtimes(strings.Join(rts, ","))
		for _, x := range rss {
			vr.PeakRSSMB += x / float64(len(rss))
			vr.PeakRSSMax = max(vr.PeakRSSMax, x)
		}
		vr.Outcomes = acc.done(e.k())
		rep.Variants = append(rep.Variants, vr)
	}

	for _, v := range vs[min(1, len(vs)):] {
		c := Compare{From: vs[0].Name, To: v.Name, Flips: []Flip{}, ErroredCases: []Flip{}}
		for i, ft := range tallies[c.From] {
			tt, ok := tallies[c.To][i]
			if !ok {
				continue
			}
			c.FromErrored += ft.errored
			c.ToErrored += tt.errored
			f := Flip{Test: cs[i].Test, ID: cs[i].ID, Description: cs[i].Description, From: ft.status(), To: tt.status(), FromErrored: ft.errored, ToErrored: tt.errored}
			switch {
			case f.From == "error" && f.To == "error":
			case f.From == "error" || f.To == "error":
				c.Errored++
				c.ErroredCases = append(c.ErroredCases, f)
			case f.From == f.To:
				c.Unchanged++
			case f.To == "pass":
				f.Fixed = true
				c.Fixed++
				c.Flips = append(c.Flips, f)
			default:
				c.Regressed++
				c.Flips = append(c.Flips, f)
			}
		}
		sort.Slice(c.Flips, func(a, b int) bool {
			if c.Flips[a].Fixed != c.Flips[b].Fixed {
				return !c.Flips[a].Fixed
			}
			return c.Flips[a].ID < c.Flips[b].ID
		})
		sort.Slice(c.ErroredCases, func(a, b int) bool { return c.ErroredCases[a].ID < c.ErroredCases[b].ID })
		rep.Compares = append(rep.Compares, c)
	}
	return rep, nil
}

type LabelReport struct {
	Label  string  `json:"label"`
	Report *Report `json:"report"`
}

func labelReports(e *Experiment) ([]LabelReport, error) {
	st, err := openStore(e.DB)
	if err != nil {
		return nil, err
	}
	labels, err := st.Labels(e.Key)
	st.db.Close()
	if err != nil {
		return nil, err
	}
	out := []LabelReport{}
	for _, l := range labels {
		r, err := buildReport(e, RunOpts{Label: l})
		if err != nil {
			return nil, err
		}
		out = append(out, LabelReport{l, r})
	}
	return out, nil
}

func (e *Experiment) k() int {
	if e.K > 0 {
		return e.K
	}
	return max(e.Repeats, 1)
}

func fmtRate(p *float64) string {
	if p == nil {
		return "-"
	}
	return fmt.Sprintf("%.3f", *p)
}

func secs(ms int64) string {
	return fmt.Sprintf("%.1fs", float64(ms)/1000)
}

func outcomeCols(o Outcomes, priced bool) []any {
	rate, ci, tpr, tpp, cpr, cpp := "-", "-", "-", "-", "-", "-"
	if o.PassRate != nil {
		rate, ci, tpr = fmt.Sprintf("%.1f%%", 100**o.PassRate), fmt.Sprintf("%.1f-%.1f%%", 100*o.CI[0], 100*o.CI[1]), secs(o.MeanMS)
		if priced {
			cpr = fmt.Sprintf("$%.3f", o.CostPerRep)
		}
	}
	if o.TimePerPassMS > 0 {
		tpp = secs(o.TimePerPassMS)
	}
	if priced && o.CostPerPass > 0 {
		cpp = fmt.Sprintf("$%.3f", o.CostPerPass)
	}
	return []any{rate, ci, fmtRate(o.PassAtK), fmtRate(o.PassHatK), tpr, tpp, cpr, cpp, o.Timeouts}
}

const outcomeHead = "%7s %12s %7s %7s %9s %10s %7s %7s %4s"
const outcomeRow = "%7s %12s %7s %7s %9s %10s %7s %7s %4d"

func outcomeHeads(k int) []any {
	return []any{"RATE", "95% CI", fmt.Sprintf("PASS@%d", k), fmt.Sprintf("PASS^%d", k), "TIME/REP", "TIME/PASS", "$/REP", "$/PASS", "TMO"}
}

func addMetrics(sum map[string]float64, n map[string]int, metrics map[string]float64, gs []Grade) {
	named := maps.Clone(metrics)
	for _, g := range gs {
		if g.Metric != "" {
			sum[g.Metric] += g.Score
			n[g.Metric]++
		}
		if named == nil {
			named = map[string]float64{}
		}
		maps.Copy(named, g.Metrics)
	}
	for k, x := range named {
		sum[k] += x
		n[k]++
	}
}

func armMetrics(d *RunDetail) {
	idx := map[string]int{}
	for i := range d.Run.Arms {
		a := &d.Run.Arms[i]
		a.Metrics, a.MetricN = map[string]float64{}, map[string]int{}
		idx[a.Name] = i
	}
	for _, r := range d.Results {
		i, ok := idx[r.Arm]
		if !ok || r.Error != "" {
			continue
		}
		var gs []Grade
		json.Unmarshal([]byte(r.Grades), &gs)
		addMetrics(d.Run.Arms[i].Metrics, d.Run.Arms[i].MetricN, r.Metrics, gs)
	}
	for i := range d.Run.Arms {
		a := &d.Run.Arms[i]
		for k, n := range a.MetricN {
			a.Metrics[k] /= float64(n)
		}
	}
}

func metricText(k string, mean float64, n int) string {
	sum := mean * float64(n)
	if math.Abs(sum-math.Round(sum)) < 1e-6 {
		return fmt.Sprintf("%s %.3f (%d/%d)", k, mean, int(math.Round(sum)), n)
	}
	return fmt.Sprintf("%s %.3f (%.2f/%d)", k, mean, sum, n)
}

func agentLine(name string, a AgentStat, calls, turns float64, done bool) {
	if !done {
		return
	}
	parts := []string{fmt.Sprintf("tool calls %.1f/rep", calls), fmt.Sprintf("turns %.1f/rep", turns)}
	if a.Runtime != "" {
		parts = append([]string{"runtime " + a.Runtime}, parts...)
	}
	if a.PeakRSSMB > 0 {
		parts = append(parts, fmt.Sprintf("peak memory %.0f MB/rep (max %.0f MB)", a.PeakRSSMB, a.PeakRSSMax))
	}
	if a.Concurrency > 0 {
		parts = append(parts, fmt.Sprintf("concurrency %d", a.Concurrency))
	}
	fmt.Printf("%-10s %s\n", name, strings.Join(parts, " · "))
}

func labelLine(name string, labels map[string]int) {
	if len(labels) == 0 {
		return
	}
	keys := slices.SortedFunc(maps.Keys(labels), func(a, b string) int {
		if d := labels[b] - labels[a]; d != 0 {
			return d
		}
		return strings.Compare(a, b)
	})
	var parts []string
	for _, l := range keys {
		parts = append(parts, fmt.Sprintf("%s %d", l, labels[l]))
	}
	fmt.Printf("%-10s labels: %s\n", name, strings.Join(parts, ", "))
}

func printRunReport(e *Experiment, id int64, asJSON bool, baseline int64, outs []string) error {
	d, c, err := runCheck(e, id, baseline)
	if err != nil {
		return err
	}
	sum := d.Run
	for _, o := range outs {
		if err := writeResults(o, c); err != nil {
			return err
		}
	}
	if asJSON {
		b, _ := json.MarshalIndent(struct {
			RunSummary
			Compare *BaselineResult `json:"compare"`
		}{sum, baselineResult(c)}, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	k := e.k()
	fmt.Printf("run #%d %s %s%s, k=%d, errored reps count as not passed; P50 and TURNS leave them out\n", sum.ID, sum.Experiment, sum.Status, map[bool]string{true: " label " + sum.Label}[sum.Label != ""], k)
	fmt.Printf("%-10s %5s %5s %5s "+outcomeHead+" %7s %6s %9s\n", append(append([]any{"ARM", "REPS", "PASS", "ERR"}, outcomeHeads(k)...), "P50", "TURNS", "COST")...)
	for _, a := range sum.Arms {
		ok := a.Jobs - a.Errors
		turns := 0.0
		if ok > 0 {
			turns = float64(a.Turns) / float64(ok)
		}
		cost := "-"
		if a.Priced {
			cost = fmt.Sprintf("$%.2f", a.CostAll)
		}
		fmt.Printf("%-10s %5d %5d %5d "+outcomeRow+" %7s %6.1f %9s\n", append(append([]any{a.Name, a.Jobs, a.Pass, a.Errors}, outcomeCols(a.Outcomes, a.Priced)...), secs(a.P50MS), turns, cost)...)
	}
	for _, a := range sum.Arms {
		labelLine(a.Name, a.Labels)
	}
	for _, a := range sum.Arms {
		ok := a.Jobs - a.Errors
		agentLine(a.Name, a.AgentStat, float64(a.ToolCalls)/float64(max(ok, 1)), float64(a.Turns)/float64(max(ok, 1)), ok > 0)
		var ms []string
		for _, k := range slices.Sorted(maps.Keys(a.Metrics)) {
			ms = append(ms, metricText(k, a.Metrics[k], a.MetricN[k]))
		}
		if len(ms) > 0 {
			fmt.Printf("%-10s %s\n", a.Name, strings.Join(ms, " · "))
		}
	}
	printCheck(c)
	return nil
}

func printCheck(c Check) {
	if c.Baseline == nil {
		fmt.Printf("\nno baseline run\n")
		return
	}
	fmt.Printf("\nvs #%d%s\n", c.Baseline.Run.ID, refText(c.Baseline.Run.Run))
	errs := func(arms []RunArmSummary, name string) int {
		if i := slices.IndexFunc(arms, func(a RunArmSummary) bool { return a.Name == name }); i >= 0 {
			return arms[i].Errors
		}
		return 0
	}
	base, cur := fmt.Sprintf("#%d", c.Baseline.Run.ID), fmt.Sprintf("#%d", c.Run.Run.ID)
	for _, ac := range c.Arms {
		if ac.BaseRate == nil {
			fmt.Printf("%s: not in %s\n", ac.Name, base)
			continue
		}
		var counts []string
		w := 0
		for _, k := range kindOrder {
			if n := countKind(ac.Changes, k); n > 0 {
				if k == "regression" {
					k = "regressed"
				}
				counts = append(counts, fmt.Sprintf("%d %s", n, k))
			}
		}
		for _, ch := range ac.Changes {
			w = max(w, len(ch.Key))
		}
		if len(counts) == 0 {
			counts = []string{"no changes"}
		}
		fmt.Printf("%s %s -> %s: %s; errored reps left out: %s\n", ac.Name, base, cur, strings.Join(counts, ", "),
			orNone(leftOut(base, errs(c.Baseline.Run.Arms, ac.Name), cur, errs(c.Run.Run.Arms, ac.Name))))
		for _, ch := range ac.Changes {
			line := fmt.Sprintf("  %-10s %-*s  %s -> %s", ch.Kind, w, ch.Key, ch.From, ch.To)
			if lo := leftOut(base, ch.FromErrored, cur, ch.ToErrored); lo != "" {
				line += ", " + lo
			}
			fmt.Println(line)
		}
	}
}

func printReport(e *Experiment, opts RunOpts, asJSON bool) error {
	r, err := buildReport(e, opts)
	if err != nil {
		return err
	}
	if asJSON {
		b, _ := json.MarshalIndent(r, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	if r.Label != "" {
		fmt.Printf("label %s: runs %s\n", r.Label, runRefs(r.Runs))
	}
	fmt.Printf("%-10s %9s %5s %5s "+outcomeHead+" %8s %8s %7s %6s %9s\n", append(append([]any{"VARIANT", "DONE", "PASS", "ERR"}, outcomeHeads(r.K)...), "IN/CASE", "OUT/CASE", "P50", "TURNS", "COST")...)
	for _, v := range r.Variants {
		p50 := "-"
		if v.Done > 0 {
			p50 = secs(v.P50MS)
		}
		cost := "-"
		if v.Priced {
			cost = fmt.Sprintf("$%.2f", v.CostUSD)
		}
		fmt.Printf("%-10s %9s %5d %5d "+outcomeRow+" %8d %8d %7s %6.1f %9s\n", append(append([]any{v.Name, fmt.Sprintf("%d/%d", v.Done+v.Errors, v.Total), v.Pass, v.Errors},
			outcomeCols(v.Outcomes, v.Priced)...), v.InPerCase, v.OutPerCase, p50, v.Turns, cost)...)
	}
	for _, v := range r.Variants {
		labelLine(v.Name, v.Labels)
	}
	for _, v := range r.Variants {
		agentLine(v.Name, v.AgentStat, v.ToolCalls, v.Turns, v.Done > 0)
		var ms []string
		for _, k := range slices.Sorted(maps.Keys(v.Metrics)) {
			ms = append(ms, metricText(k, v.Metrics[k], v.MetricN[k]))
		}
		if len(ms) > 0 {
			fmt.Printf("%-10s score %.3f · %s\n", v.Name, v.Score, strings.Join(ms, " · "))
		}
		if v.Changed > 0 {
			arm := ""
			if len(v.RanHashes) > 0 {
				arm = fmt.Sprintf(" (variant hash then %s, now %s)", strings.Join(v.RanHashes, ", "), v.Hash)
			}
			fmt.Printf("%-10s %d results ran with a different variant or case config than the current experiment%s\n", v.Name, v.Changed, arm)
		}
		if v.Mixed > 0 {
			fmt.Printf("%-10s %d results ran with an earlier config of this variant than the label's latest run\n", v.Name, v.Mixed)
		}
		if v.Stale > 0 {
			fmt.Printf("%-10s %d results need an LLM judge to regrade: evalbench regrade\n", v.Name, v.Stale)
		}
	}
	for _, c := range r.Compares {
		fmt.Printf("\n%s -> %s: %d fixed, %d regressed, %d unchanged, %d errored; errored reps left out: %s\n", c.From, c.To, c.Fixed, c.Regressed, c.Unchanged, c.Errored,
			orNone(leftOut(c.From, c.FromErrored, c.To, c.ToErrored)))
		w := 0
		for _, f := range append(slices.Clone(c.Flips), c.ErroredCases...) {
			w = max(w, len(f.Test)+1+len(f.ID))
		}
		for _, f := range c.Flips {
			sign := "-"
			if f.Fixed {
				sign = "+"
			}
			fmt.Println(strings.TrimRight(fmt.Sprintf("  %s %-*s  %s", sign, w, f.Test+"/"+f.ID, leftOut(c.From, f.FromErrored, c.To, f.ToErrored)), " "))
		}
		for _, f := range c.ErroredCases {
			fmt.Printf("  ? %-*s  %s -> %s, %s\n", w, f.Test+"/"+f.ID, f.From, f.To, leftOut(c.From, f.FromErrored, c.To, f.ToErrored))
		}
	}
	return nil
}

func leftOut(from string, nf int, to string, nt int) string {
	var parts []string
	if nf > 0 {
		parts = append(parts, fmt.Sprintf("%s %d", from, nf))
	}
	if nt > 0 {
		parts = append(parts, fmt.Sprintf("%s %d", to, nt))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, ", ") + " errored"
}

func orNone(s string) string {
	if s == "" {
		return "none"
	}
	return strings.TrimSuffix(s, " errored")
}

type CaseRun struct {
	Variant string `json:"variant"`
	Rep     int    `json:"rep"`
	Ran     bool   `json:"ran"`
	Result
}

func caseRuns(e *Experiment, test, id string) ([]CaseRun, error) {
	vs, err := e.variants()
	if err != nil {
		return nil, err
	}
	cs, err := e.cases()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(cs, func(c RCase) bool { return (test == "" || c.Test == test) && c.ID == id })
	if i < 0 {
		return nil, fmt.Errorf("no case %s/%s", test, id)
	}
	st, err := openStore(e.DB)
	if err != nil {
		return nil, err
	}
	defer st.db.Close()
	var out []CaseRun
	for _, v := range vs {
		k, err := cs[i].job(&v)
		if err != nil {
			return nil, err
		}
		for r := 0; r < e.Repeats; r++ {
			res, ok := st.Get(v.Hash, k.Hash, r)
			out = append(out, CaseRun{Variant: v.Name, Rep: r, Ran: ok, Result: res})
		}
	}
	return out, nil
}

func show(e *Experiment, variant, test, id string) error {
	runs, err := caseRuns(e, test, id)
	if err != nil {
		return err
	}
	for _, r := range runs {
		if r.Variant != variant {
			continue
		}
		if !r.Ran {
			fmt.Printf("== %s %s/%s #%d: not run\n", variant, test, id, r.Rep)
			continue
		}
		fmt.Printf("== %s %s/%s #%d pass=%v turns=%d tokens=%d/%d %dms\n", variant, test, id, r.Rep, r.Pass, r.Turns, r.InTok, r.OutTok, r.LatencyMS)
		if r.Error != "" {
			fmt.Println("error:", r.Error)
		}
		if r.SubjectMS > 0 || r.Status != "" || r.TimedOut {
			fmt.Printf("status=%q timed_out=%v exit=%d setup=%dms subject=%dms capture=%dms check=%dms\n", r.Status, r.TimedOut, r.ExitCode, r.SetupMS, r.SubjectMS, r.CaptureMS, r.CheckMS)
		}
		if len(r.Labels) > 0 {
			fmt.Println("labels:", strings.Join(r.Labels, ", "))
		}
		if r.JobDir != "" {
			fmt.Println("job dir:", r.JobDir)
		}
		fmt.Println("calls:", r.Calls)
		fmt.Println("grades:", r.Grades)
		fmt.Println("output:\n" + r.Output)
	}
	return nil
}

type RunArmSummary struct {
	RunArm
	ArmStat
	Priced      bool               `json:"priced"`
	Description string             `json:"description,omitempty"`
	Metrics     map[string]float64 `json:"metrics,omitempty"`
	MetricN     map[string]int     `json:"metric_n,omitempty"`
}

type RunSummary struct {
	Run
	Arms []RunArmSummary `json:"arms"`
}

func summarizeRun(e *Experiment, st *Store, r Run) (RunSummary, error) {
	stats, err := st.RunStats(r.ID, e.k())
	if err != nil {
		return RunSummary{}, err
	}
	out := RunSummary{Run: r}
	for _, a := range r.Arms {
		s := RunArmSummary{RunArm: a, ArmStat: stats[a.Hash]}
		m := e.project.find(a.Model)
		s.Priced = s.CostAll > 0 || (m != nil && m.Price != [2]float64{})
		s.Description, _ = e.Variants[a.Name]["description"].(string)
		out.Arms = append(out.Arms, s)
	}
	return out, nil
}

func listRuns(e *Experiment) ([]RunSummary, error) {
	st, err := openStore(e.DB)
	if err != nil {
		return nil, err
	}
	defer st.db.Close()
	runs, err := st.Runs(e.Key)
	if err != nil {
		return nil, err
	}
	out := []RunSummary{}
	for _, r := range runs {
		s, err := summarizeRun(e, st, r)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

type RunResult struct {
	Result
	Arm    string `json:"arm"`
	Answer string `json:"answer"` // the JSON object in the output, or the whole output
}

type RunDetail struct {
	Run          RunSummary        `json:"run"`
	Results      []RunResult       `json:"results"`
	Descriptions map[string]string `json:"descriptions"` // "test/id" -> description, from the current test files
	ReusedBy     []int64           `json:"reused_by"`    // later runs that copied results from this one
	Pinned       int64             `json:"pinned"`       // the experiment's pinned baseline run; 0 when none
	Compares     []RunCompare      `json:"compares"`     // case changes vs the baseline run and the first arm
	Graders      map[string]string `json:"graders"`
}

func runDetail(e *Experiment, id int64) (*RunDetail, error) {
	d, _, err := runCheck(e, id, 0)
	return d, err
}

func runCheck(e *Experiment, id, explicit int64) (*RunDetail, Check, error) {
	st, err := openStore(e.DB)
	if err != nil {
		return nil, Check{}, err
	}
	defer st.db.Close()
	runs, err := st.Runs(e.Key)
	if err != nil {
		return nil, Check{}, err
	}
	i := slices.IndexFunc(runs, func(r Run) bool { return r.ID == id })
	if i < 0 {
		return nil, Check{}, fmt.Errorf("run %d of %s: %w", id, e.Key, errNotFound)
	}
	d, err := loadRun(e, st, runs[i])
	if err != nil {
		return nil, Check{}, err
	}
	if d.ReusedBy, err = st.ReusedBy(id); err != nil {
		return nil, Check{}, err
	}
	if d.Pinned, err = st.Pinned(e.Key); err != nil {
		return nil, Check{}, err
	}
	if cs, err := e.cases(); err == nil {
		for _, c := range cs {
			d.Descriptions[c.Test+"/"+c.ID] = c.Description
			d.Graders[c.Test+"/"+c.ID] = c.GraderHash
		}
	}
	b, err := pickBaseline(e, runs, d.Pinned, d.Run, explicit)
	if err != nil {
		return nil, Check{}, err
	}
	var base *RunDetail
	if b != nil {
		if base, err = loadRun(e, st, *b); err != nil {
			return nil, Check{}, err
		}
	}
	d.Compares = runCompares(d, base)
	armMetrics(d)
	return d, checkRun(d, base), nil
}

// loadRun returns a run's summary and results, without comparisons or descriptions.
func loadRun(e *Experiment, st *Store, r Run) (*RunDetail, error) {
	sum, err := summarizeRun(e, st, r)
	if err != nil {
		return nil, err
	}
	rows, err := st.RunResults(r.ID)
	if err != nil {
		return nil, err
	}
	return detailOf(r, sum, rows), nil
}

func detailOf(r Run, sum RunSummary, rows []Result) *RunDetail {
	arm := map[string]RunArm{}
	for _, a := range r.Arms {
		arm[a.Hash] = a
	}
	d := &RunDetail{Run: sum, Results: []RunResult{}, Descriptions: map[string]string{}, Graders: map[string]string{}, ReusedBy: []int64{}, Compares: []RunCompare{}}
	for _, r := range rows {
		rr := RunResult{Result: r, Arm: arm[r.VariantHash].Name, Answer: strings.TrimSpace(r.Output)}
		if obj, err := jsonObject(r.Output); err == nil {
			rr.Answer = obj
		}
		d.Results = append(d.Results, rr)
	}
	return d
}
