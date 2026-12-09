package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"evalbench/internal/sqlitemcp"
	"evalbench/spec"
)

const usage = `usage:
  evalbench run [flags] experiment.yaml            run (resumes; cached results are skipped)
      -db f.db  results database       -ref BRANCH -commit SHA  recorded on the run (default from git)
      -baseline RUN  compare with this run (default: pinned run, else latest full run on main; both on the same models)
      -n N  first N cases per test     -sample N  N random cases per test   -tag a,b  cases with any tag
      -v A,B  only these variants      -cases test/id,...  only these cases
      -failures  rerun failed/errored  -fresh  rerun everything            -out f.json|f.xml|f.md  results (JUnit for .xml, PR summary for .md; repeatable)
      -retry RUN  rerun RUN's errored reps (API errors, timeouts, crashes) into RUN itself; -v and -cases narrow it
      -j N  at most N jobs at once
      -label NAME  batch name recorded on the run   -repeats N  override the experiment's repeats   -k N  k for pass@k and pass^k
      -model ID  run every variant on this model (also for regrade, report, show, files)
  evalbench regrade [-n N] [-v A,B] experiment.yaml regrade stored outputs with the current graders; no model calls
      -run RUN  regrade RUN's stored results by arm name into a new run with RUN's label; -cases regrades only those cases
                and copies the rest unchanged
  evalbench report [-n N] [-v A,B] [-k N] [-label NAME] [-run ID [-baseline RUN] [-out F]] [-json] experiment.yaml
                                                   summary, pass@k, pass^k + flipped cases vs first variant; -run summarizes one stored run,
                                                   with case changes vs its baseline run; flips and case changes leave out errored reps
  evalbench show experiment.yaml VARIANT CASE_ID   output, tool calls, grades for one case
  evalbench files [-rep N] [-diff] experiment.yaml VARIANT CASE_ID [PATH]
                                                   stored artifacts of a task test result; PATH prints one file, -diff against the starter
  evalbench concurrency [-model ID] experiment.yaml [N]
                                                   show the live run's busy/limit per model, or set the limit to N for that run only (-model: one model)
  evalbench gc experiment.yaml                     delete stored file contents no result refers to
  evalbench recount experiment.yaml                recount stored tool and MCP calls from agent traces
  evalbench recost experiment.yaml                 reprice results the agent reported no cost for (timeouts, kills) from their
                                                   traces at cache-aware rates
  evalbench refcheck [-cases test/id,...] experiment.yaml|test.yaml|SUITE_DIR
                                                   grade each case's workdir.reference with the test's checker, script and
                                                   webhook asserts, no model calls; stores the results; exit 1 if one fails
  evalbench gen test.yaml -- COMMAND...           merge JSONL cases printed by COMMAND (run in the test's folder) into the test
  evalbench serve [-addr :7740] WORKSPACE          web UI; projects are WORKSPACE/<id>/evalbench.yaml
  evalbench stub fixture.yaml                      stub MCP server over stdio
  evalbench sqlite data.db                         read-only SQL query MCP server over stdio
  evalbench mcp-tap -log F.jsonl [-stderr F] -- COMMAND...
                                                   stdio MCP passthrough that logs every JSON-RPC line
  evalbench help grader                            the grader contract: what graders get and must print`

type outFiles []string

func (o *outFiles) String() string     { return strings.Join(*o, ",") }
func (o *outFiles) Set(v string) error { *o = append(*o, v); return nil }

func main() {
	if err := mainErr(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func mainErr(args []string) error {
	if len(args) > 0 && args[0] == "mcp-tap" {
		return runTap(args[1:])
	}
	if len(args) == 2 && args[0] == "help" && args[1] == "grader" {
		fmt.Print(spec.GraderDoc)
		return nil
	}
	if len(args) < 2 {
		return fmt.Errorf("%s", usage)
	}
	cmd := args[0]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	limit := fs.Int("n", 0, "only the first N cases per test")
	only := fs.String("v", "", "comma-separated variant names")
	sample := fs.Int("sample", 0, "N random cases per test")
	tags := fs.String("tag", "", "comma-separated tags; cases with any of them")
	cases := fs.String("cases", "", "comma-separated test/id cases")
	failures := fs.Bool("failures", false, "rerun only jobs whose latest result failed or errored")
	fresh := fs.Bool("fresh", false, "rerun jobs that already have results")
	retry := fs.Int64("retry", 0, "rerun this run's errored reps into the run itself")
	var outs outFiles
	fs.Var(&outs, "out", "write results to .json, .xml (JUnit) or .md (summary); repeatable")
	baseline := fs.Int64("baseline", 0, "run to compare with; default the pinned run, else the latest full run on main")
	addr := fs.String("addr", "localhost:7740", "serve address")
	db := fs.String("db", "", "results database; default the project's db setting, else <project>/evalbench.db")
	ref := fs.String("ref", "", "branch to record on the run; default from git")
	commit := fs.String("commit", "", "commit to record on the run; default from git")
	label := fs.String("label", "", "batch name recorded on the run; report: only results from runs with this label")
	k := fs.Int("k", 0, "k for pass@k and pass^k; default the experiment's k, else its repeats")
	repeats := fs.Int("repeats", 0, "override the experiment's repeats")
	jobs := fs.Int("j", 0, "run, regrade: at most N jobs at once")
	asJSON := fs.Bool("json", false, "report: print JSON")
	model := fs.String("model", "", "run every variant on this model")
	runID := fs.Int64("run", 0, "report: summarize this stored run; regrade: regrade this stored run's results")
	rep := fs.Int("rep", 0, "files: repeat index")
	diff := fs.Bool("diff", false, "files: unified diff against the starter")
	fs.Parse(args[1:])
	rest := fs.Args()
	if len(rest) < 1 {
		return fmt.Errorf("%s", usage)
	}
	switch cmd {
	case "stub":
		return runStub(rest[0])
	case "sqlite":
		return sqlitemcp.Run(rest[0])
	case "serve":
		return serve(rest[0], *addr)
	case "refcheck":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		var only []string
		if *cases != "" {
			only = strings.Split(*cases, ",")
		}
		return refcheck(ctx, rest[0], only)
	case "gen":
		command := rest[1:]
		if len(command) > 0 && command[0] == "--" {
			command = command[1:]
		}
		return gen(rest[0], command)
	}
	e, err := loadExperiment(rest[0])
	if err != nil {
		return err
	}
	if *db != "" {
		e.DB = *db
	}
	e.Model = *model
	if *repeats > 0 {
		e.Repeats = *repeats
	}
	if *k > 0 {
		e.K = *k
	}
	opts := RunOpts{Limit: *limit, Sample: *sample, Failures: *failures, Fresh: *fresh, Ref: *ref, Commit: *commit, Live: newLive(), Label: *label, Retry: *retry, Jobs: *jobs}
	if *only != "" {
		opts.Variants = strings.Split(*only, ",")
	}
	if *tags != "" {
		opts.Tags = strings.Split(*tags, ",")
	}
	if *cases != "" {
		opts.Cases = strings.Split(*cases, ",")
	}
	for _, o := range outs {
		if !slices.Contains([]string{".json", ".xml", ".md"}, filepath.Ext(o)) {
			return fmt.Errorf("-out %s: use a .json, .xml or .md file", o)
		}
	}
	switch cmd {
	case "run", "regrade":
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		opts.Regrade = cmd == "regrade"
		if opts.Regrade {
			opts.From = *runID
		}
		if opts.Retry > 0 {
			if err := e.retryTarget(opts); err != nil {
				return err
			}
		}
		if !opts.Regrade {
			if err := e.preflight(ctx, opts.Variants); err != nil {
				return err
			}
		}
		if err := run(ctx, e, opts); err != nil {
			return err
		}
		_, c, err := runCheck(e, opts.Live.RunID, *baseline)
		if err != nil {
			return err
		}
		for _, o := range outs {
			if err := writeResults(o, c); err != nil {
				return err
			}
		}
		printCheck(c)
		return nil
	case "report":
		if *runID > 0 {
			return printRunReport(e, *runID, *asJSON, *baseline, outs)
		}
		return printReport(e, opts, *asJSON)
	case "show":
		if len(rest) < 3 {
			return fmt.Errorf("%s", usage)
		}
		return show(e, rest[1], "", rest[2])
	case "files":
		if len(rest) < 3 {
			return fmt.Errorf("%s", usage)
		}
		path := ""
		if len(rest) > 3 {
			path = rest[3]
		}
		return files(e, rest[1], rest[2], *rep, path, *diff)
	case "concurrency":
		return concurrency(e, *model, rest[1:])
	case "gc":
		st, err := openStore(e.DB)
		if err != nil {
			return err
		}
		defer st.db.Close()
		n, err := st.GC()
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "%s: %d unreferenced blobs deleted\n", e.DB, n)
		return nil
	case "recount":
		st, err := openStore(e.DB)
		if err != nil {
			return err
		}
		defer st.db.Close()
		n, err := st.Recount()
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "%s: tool and MCP call counts updated from traces for %d results\n", e.DB, n)
		return nil
	case "recost":
		st, err := openStore(e.DB)
		if err != nil {
			return err
		}
		defer st.db.Close()
		ch, err := st.Recost(func(id string) ([4]float64, bool) {
			if m := e.project.find(id); m != nil {
				return m.rates(), true
			}
			return [4]float64{}, false
		})
		var was, now float64
		for _, c := range ch {
			was, now = was+c.Old, now+c.New
			fmt.Printf("run %d  %s  %s  rep %d  $%.2f -> $%.2f\n", c.RunID, c.Arm, c.CaseID, c.Rep, c.Old, c.New)
		}
		fmt.Fprintf(os.Stderr, "%s: %d results repriced, $%.2f -> $%.2f\n", e.DB, len(ch), was, now)
		return err
	}
	return fmt.Errorf("%s", usage)
}

// gen runs a case generator and merges its JSONL output into a test file; existing ids are replaced.
func gen(path string, argv []string) error {
	if len(argv) == 0 {
		return fmt.Errorf("%s", usage)
	}
	var td TestDef
	if err := loadYAML(path, &td); err != nil {
		return err
	}
	cmd := command(argv...)
	cmd.Dir = filepath.Dir(path)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("%s: %w", argv[0], err)
	}
	cases, err := parseCases("jsonl", string(out), strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	if err != nil {
		return err
	}
	added, replaced := importCases(&td, cases)
	if err := saveYAML(path, &td); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "%s: %d added, %d replaced\n", path, added, replaced)
	return nil
}
