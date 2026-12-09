package main

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

type junitSuite struct {
	Name     string      `xml:"name,attr"`
	Tests    int         `xml:"tests,attr"`
	Failures int         `xml:"failures,attr"`
	Errors   int         `xml:"errors,attr"`
	Cases    []junitCase `xml:"testcase"`
}

type junitCase struct {
	Name      string    `xml:"name,attr"`
	Classname string    `xml:"classname,attr"`
	Time      float64   `xml:"time,attr"`
	Failure   *junitMsg `xml:"failure,omitempty"`
	Error     *junitMsg `xml:"error,omitempty"`
}

type junitMsg struct {
	Message string `xml:"message,attr"`
	Text    string `xml:",chardata"`
}

// writeResults writes a checked run as JSON, JUnit XML or a markdown summary, chosen by the file extension.
func writeResults(path string, c Check) error {
	d := c.Run
	var b []byte
	switch filepath.Ext(path) {
	case ".md":
		b = []byte(markdown(c))
	case ".json":
		b, _ = json.MarshalIndent(struct {
			*RunDetail
			Compare *BaselineResult `json:"compare"`
		}{d, baselineResult(c)}, "", "  ")
	case ".xml":
		var suites []junitSuite
		idx := map[string]int{}
		for _, a := range d.Run.Arms {
			idx[a.Name] = len(suites)
			suites = append(suites, junitSuite{Name: a.Name})
		}
		for _, r := range d.Results {
			s := &suites[idx[r.Arm]]
			c := junitCase{Name: fmt.Sprintf("%s #%d", r.CaseID, r.Rep), Classname: r.Test, Time: float64(r.LatencyMS) / 1000}
			s.Tests++
			switch {
			case r.Error != "":
				s.Errors++
				c.Error = &junitMsg{Message: trunc(r.Error, 500), Text: r.Error}
			case !r.Pass:
				s.Failures++
				var gs []Grade
				json.Unmarshal([]byte(r.Grades), &gs)
				var msg []string
				for _, g := range gs {
					if !g.Pass {
						msg = append(msg, strings.TrimSpace(g.Type+" "+g.Path)+": "+g.Detail)
					}
				}
				c.Failure = &junitMsg{Message: strings.Join(msg, "; "), Text: r.Output}
			}
			s.Cases = append(s.Cases, c)
		}
		b, _ = xml.MarshalIndent(struct {
			XMLName xml.Name     `xml:"testsuites"`
			Suites  []junitSuite `xml:"testsuite"`
		}{Suites: suites}, "", "  ")
		b = append([]byte(xml.Header), b...)
	default:
		return fmt.Errorf("-out %s: use a .json, .xml or .md file", path)
	}
	return os.WriteFile(path, b, 0o644)
}

const mdRows = 25

// markdown renders a checked run for a pull request comment or CI job summary.
func markdown(c Check) string {
	d := c.Run
	var b strings.Builder
	cell := func(s string) string { return strings.NewReplacer("|", `\|`, "\n", " ", "\r", "").Replace(s) }
	fmt.Fprintf(&b, "### evalbench · %s\n\n", d.Run.Experiment)
	if c.Baseline != nil {
		fmt.Fprintf(&b, "Compared with run #%d%s. Case changes leave out errored reps.\n\n", c.Baseline.Run.ID, refText(c.Baseline.Run.Run))
	} else {
		b.WriteString("No baseline run.\n\n")
	}

	b.WriteString("| Variant | Error rate | vs baseline | Regressed | Fixed | Cost | Tokens/case | p50 |\n|---|--:|--:|--:|--:|--:|--:|--:|\n")
	for _, ac := range c.Arms {
		a := d.Run.Arms[slices.IndexFunc(d.Run.Arms, func(x RunArmSummary) bool { return x.Name == ac.Name })]
		delta := "—"
		if ac.BaseRate != nil {
			delta = fmt.Sprintf("%+.1f pts", 100*(ac.Rate-*ac.BaseRate))
		}
		cost := "—"
		if a.Priced {
			cost = fmt.Sprintf("$%.2f", a.CostAll)
		}
		tok := "—"
		if ok := a.Jobs - a.Errors; ok > 0 {
			tok = fmt.Sprintf("%d", (a.AllInTok+a.AllOutTok)/int64(ok))
		}
		fmt.Fprintf(&b, "| %s | %.1f%% | %s | %d | %d | %s | %s | %.1fs |\n", cell(a.Name+" "+a.Label), 100*ac.Rate, delta,
			countKind(ac.Changes, "regression"), countKind(ac.Changes, "fixed"), cost, tok, float64(a.P50MS)/1000)
	}

	type row struct {
		arm string
		ch  CaseChange
	}
	var bad, rest []row
	for _, ac := range c.Arms {
		for _, ch := range ac.Changes {
			if ch.Kind == "regression" {
				bad = append(bad, row{ac.Name, ch})
			} else {
				rest = append(rest, row{ac.Name, ch})
			}
		}
	}
	table := func(rows []row) {
		b.WriteString("| Variant | Case | Question | Change | Errored reps left out | Detail |\n|---|---|---|---|--:|---|\n")
		for i, r := range rows {
			if i == mdRows {
				fmt.Fprintf(&b, "\nand %d more.\n", len(rows)-mdRows)
				break
			}
			_, id, _ := strings.Cut(r.ch.Key, "/")
			left := "—"
			if r.ch.FromErrored+r.ch.ToErrored > 0 {
				left = fmt.Sprintf("%d → %d", r.ch.FromErrored, r.ch.ToErrored)
			}
			fmt.Fprintf(&b, "| %s | `%s` | %s | %s → %s | %s | %s |\n", r.arm, id, cell(trunc(d.Descriptions[r.ch.Key], 100)),
				r.ch.From, r.ch.To, left, cell(trunc(caseDetail(d.Results, r.arm, r.ch.Key, r.ch.To == "error"), 160)))
		}
	}
	if len(bad) > 0 {
		fmt.Fprintf(&b, "\n#### Regressions (%d)\n\n", len(bad))
		table(bad)
	}
	if len(rest) > 0 {
		fmt.Fprintf(&b, "\n<details><summary>Other changes (%d)</summary>\n\n", len(rest))
		table(rest)
		b.WriteString("\n</details>\n")
	}

	jobs, cached, cost := 0, 0, 0.0
	for _, a := range d.Run.Arms {
		jobs, cached, cost = jobs+a.Jobs, cached+a.Cached, cost+a.CostUSD
	}
	fmt.Fprintf(&b, "\nRun #%d%s · %d ran, %d reused · $%.2f spent\n", d.Run.ID, refText(d.Run.Run), jobs-cached, cached, cost)
	return b.String()
}

func refText(r Run) string {
	var parts []string
	if r.Ref != "" {
		parts = append(parts, r.Ref)
	}
	if len(r.Commit) >= 7 {
		parts = append(parts, r.Commit[:7])
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, " @ ") + ")"
}

// caseDetail explains why a case's first unsuccessful repeat failed: its error when every repeat errored, else its failed grades.
func caseDetail(rs []RunResult, arm, key string, errored bool) string {
	for _, r := range rs {
		if r.Arm != arm || r.Test+"/"+r.CaseID != key {
			continue
		}
		if errored && r.Error != "" {
			return r.Error
		}
		if !errored && r.Error == "" && !r.Pass {
			return failDetail(r.Grades)
		}
	}
	return ""
}
