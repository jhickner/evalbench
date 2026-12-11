package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type taskRun struct {
	project *Project
	root    string
	passEnv []string
	runID   int64
	st      *Store
}

func (tr *taskRun) jobDir(j job, prefix string) (string, error) {
	dir := filepath.Join(tr.root, strconv.FormatInt(tr.runID, 10))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	return os.MkdirTemp(dir, fmt.Sprintf("%s%s-%s-r%d-", prefix, safeName(j.v.Name), safeName(j.c.ID), j.rep))
}

func (tr *taskRun) finish(r *Result, dir string) {
	keep := tr.project.keep()
	if keep == "always" || r.Status == "stopped" || (keep == "failed" && (!r.Pass || r.Error != "")) {
		r.JobDir = dir
		return
	}
	os.RemoveAll(dir)
	r.JobDir = ""
}

func stopMessage(ctx context.Context) string {
	return "stopped: " + context.Cause(ctx).Error()
}

func readReply(resultFile string, stdout []byte) (targetReply, bool) {
	var r targetReply
	if b, err := os.ReadFile(resultFile); err == nil && json.Unmarshal(b, &r) == nil {
		return r, true
	}
	r = targetReply{}
	if json.Unmarshal(stdout, &r) == nil && r.Output != nil {
		return r, true
	}
	text := strings.TrimSpace(string(stdout))
	return targetReply{Output: &text}, false
}

func resultUsage(r *Result) Usage {
	cost, turns := r.CostUSD, r.Turns
	return Usage{InTok: r.InTok, OutTok: r.OutTok, CostUSD: &cost, Turns: &turns, ToolCalls: r.ToolCallCount, MCPCalls: r.MCPCallCount}
}

func runTask(ctx context.Context, j job, m *ModelConfig, pace *pacer, tr *taskRun, g *graders) Result {
	r := Result{VariantHash: j.v.Hash, CaseHash: j.k.Hash, Rep: j.rep, Test: j.c.Test, CaseID: j.c.ID}
	t0 := time.Now()
	setStep(ctx, "Setting up workdir")
	dir, err := tr.jobDir(j, "")
	if err != nil {
		r.Error = "setup: " + err.Error()
		return r
	}
	work, logd, home := filepath.Join(dir, "work"), filepath.Join(dir, "log"), filepath.Join(dir, "home")
	for _, d := range []string{work, logd, filepath.Join(home, "tmp")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			r.Error = "setup: " + err.Error()
			tr.finish(&r, dir)
			return r
		}
	}
	starter, err := prepareWork(ctx, work, filepath.Join(dir, "setup-home"), filepath.Join(logd, "setup.log"), j.c, tr.passEnv)
	if err != nil {
		r.Error = "setup: " + err.Error()
		tr.finish(&r, dir)
		return r
	}
	r.SetupMS = time.Since(t0).Milliseconds()

	v := j.v.V
	in := j.targetInput()
	in.Workdir, in.Logdir = work, logd
	in.Limits = &TargetLimits{MaxTurns: v.MaxTurns, TimeoutS: v.Timeout, MaxCostUSD: v.MaxCost}
	resultFile := filepath.Join(logd, "result.json")
	mcpConfig, tapLogs, err := writeMCPConfig(logd, j)
	if err != nil {
		r.Error = "setup: " + err.Error()
		tr.finish(&r, dir)
		return r
	}
	env := cleanEnv(tr.passEnv, v.Env, map[string]string{
		"HOME": home, "TMPDIR": filepath.Join(home, "tmp"), "EVALBENCH_WORKDIR": work, "EVALBENCH_LOGDIR": logd, "EVALBENCH_HOME": home,
		"EVALBENCH_JOB_DIR": dir, "EVALBENCH_RESULT": resultFile, "EVALBENCH_CASE_ID": j.c.ID, "EVALBENCH_RUN_ID": strconv.FormatInt(tr.runID, 10),
		"EVALBENCH_MAX_TURNS": strconv.Itoa(v.MaxTurns), "EVALBENCH_TIMEOUT": strconv.Itoa(v.Timeout),
		"EVALBENCH_MAX_COST": strconv.FormatFloat(v.MaxCost, 'f', -1, 64), "EVALBENCH_MCP_CONFIG": mcpConfig,
	})
	outPath, errPath := filepath.Join(dir, "stdout"), filepath.Join(dir, "stderr")
	if err := pace.wait(ctx); err != nil {
		r.Error = err.Error()
		tr.finish(&r, dir)
		return r
	}
	var reply targetReply
	var replied, timedOut, killed bool
	var werr error
	var out []byte
	s0 := time.Now()
	if v.Agent != "" && m.Provider != "exec" {
		var aerr error
		reply, timedOut, r.ExitCode, aerr = runAgent(ctx, m, agentRun{agent: v.Agent, work: work, logd: logd, errPath: errPath, env: env, system: in.System,
			prompt: in.Prompt, servers: serverNames(j.v.MCP), mcpConfig: mcpConfig, maxTurns: v.MaxTurns, timeout: v.Timeout, maxCost: v.MaxCost,
			deny: v.DenyPaths, bash: v.BashAllow, restricted: v.Restricted, effort: v.Effort})
		replied = aerr == nil
		if aerr != nil && ctx.Err() == nil {
			r.Error = "setup: " + aerr.Error()
			tr.finish(&r, dir)
			return r
		}
	} else {
		args := resolveArgs(tr.project.dir(), append(append([]string{}, m.Command...), v.Args...))
		stdin, _ := json.Marshal(in)
		stdout, err := os.Create(outPath)
		if err != nil {
			r.Error = "setup: " + err.Error()
			tr.finish(&r, dir)
			return r
		}
		stderr, err := os.Create(errPath)
		if err != nil {
			stdout.Close()
			r.Error = "setup: " + err.Error()
			tr.finish(&r, dir)
			return r
		}
		cmd := command(args...)
		cmd.Dir, cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = work, env, bytes.NewReader(stdin), stdout, stderr
		progress(ctx, func(x *Runner) { x.doing("Running subject", ""); x.Turn = 1 })
		timedOut, werr = runGroup(ctx, cmd, time.Duration(v.Timeout)*time.Second)
		stdout.Close()
		stderr.Close()
		r.ExitCode = -1
		if cmd.ProcessState != nil {
			r.ExitCode = cmd.ProcessState.ExitCode()
			killed = r.ExitCode < 0 && !timedOut
		}
	}
	r.SubjectMS = time.Since(s0).Milliseconds()
	r.LatencyMS, r.TimedOut = r.SubjectMS, timedOut
	errOut := readTail(errPath, 64<<10)
	if !replied {
		out = readTail(outPath, 1<<20)
		reply, replied = readReply(resultFile, out)
	}
	tapCalls, mcpTools := readTapLogs(tapLogs)
	turn := reply.turn()
	if len(turn.Calls) == 0 {
		turn.Calls = tapCalls
	}
	u := reply.usage()
	r.Output, r.InTok, r.OutTok, r.Status, r.Metrics = turn.Text, turn.InTok, turn.OutTok, reply.Status, reply.Metrics
	reply.fill(&r)
	r.Turns = 1
	if u.Turns != nil {
		r.Turns = *u.Turns
	}
	r.CostUSD = m.cost(turn.InTok, turn.OutTok)
	if turn.Cost != nil {
		r.CostUSD = *turn.Cost
	}
	r.ToolCallCount = len(turn.Calls)
	if u.ToolCalls > 0 {
		r.ToolCallCount = u.ToolCalls
	}
	r.MCPCallCount = len(tapCalls)
	if u.MCPCalls > 0 {
		r.MCPCallCount = u.MCPCalls
	}
	tmeta := map[string]any{"input": in, "stdout": tailText(out, 64<<10), "stderr": tailText(errOut, 64<<10), "trace": reply.Trace}
	if len(mcpTools) > 0 {
		tmeta["mcp_tools"] = mcpTools
	}
	if reply.Agent != nil {
		tmeta["agent"] = reply.Agent
	}
	trb, _ := json.Marshal(tmeta)
	cl, _ := json.Marshal(turn.Calls)
	r.Transcript, r.Calls = string(trb), string(cl)
	switch {
	case ctx.Err() != nil:
		r.Error, r.Status = stopMessage(ctx), "stopped"
	case reply.Error != "":
		r.Error = reply.Error
	case timedOut && v.OnTimeout == "error":
		r.Error = fmt.Sprintf("timeout after %ds", v.Timeout)
	case killed:
		r.Error, r.Status = fmt.Sprintf("agent killed (exit %d)", r.ExitCode), "killed"
	case werr != nil && !timedOut && !replied:
		r.Error = fmt.Sprintf("%s: %v: %s", cmp.Or(strings.Join(m.Command, " "), m.ID), werr, trunc(strings.TrimSpace(tailText(errOut, 2000)), 500))
	}

	setStep(ctx, "Capturing artifacts")
	c0 := time.Now()
	files, _ := capture(work, starter, j.c.Work)
	trace := traceName(logd, reply.Trace)
	logs := captureLogs(logd, logBudget, trace)
	r.atts = []Attachment{{Kind: "starter", Files: starter}, {Kind: "work", Files: files}, {Kind: "log", Files: logs}}
	if e, ok := captureTrace(logd, trace, traceBudget); ok {
		r.atts = append(r.atts, Attachment{Kind: "trace", Files: []FileEntry{e}})
	}
	r.CaptureMS = time.Since(c0).Milliseconds()
	if r.Error == "" {
		te := &taskEnv{jobDir: dir, workdir: work, starter: starter, work: files, passEnv: tr.passEnv, limits: j.c.Work.Limits}
		k0 := time.Now()
		gradeInto(ctx, &r, j.v, j.c, turn.Calls, g, te)
		r.CheckMS = time.Since(k0).Milliseconds()
		if len(te.captured) > 0 {
			r.atts = append(r.atts, Attachment{Kind: "check", Files: mergeCaptured(te.captured)})
		}
	} else {
		r.Labels = workLabels(&r, files)
	}
	tr.finish(&r, dir)
	return r
}

func regradeTask(ctx context.Context, j job, r Result, calls []ToolCall, g *graders, tr *taskRun) Result {
	if strings.HasPrefix(r.Error, "grading: ") {
		r.Error = ""
	}
	atts, err := tr.st.Attachments(j.prev.RunID, j.prev.VariantHash, j.prev.CaseHash, j.prev.Rep)
	if err == nil {
		err = tr.st.loadData(atts["starter"])
	}
	if err == nil {
		err = tr.st.loadData(atts["work"])
	}
	if err != nil {
		r.Error = "grading: stored artifacts: " + err.Error()
		return r
	}
	dir, err := tr.jobDir(j, "regrade-")
	if err != nil {
		r.Error = "grading: " + err.Error()
		return r
	}
	te := &taskEnv{jobDir: dir, starter: atts["starter"], work: atts["work"], passEnv: tr.passEnv, limits: j.c.Work.Limits}
	k0 := time.Now()
	gradeInto(ctx, &r, j.v, j.c, calls, g, te)
	r.CheckMS = time.Since(k0).Milliseconds()
	r.atts = nil
	for _, kind := range []string{"starter", "work", "log", "trace"} {
		if fs, ok := atts[kind]; ok {
			r.atts = append(r.atts, Attachment{Kind: kind, Files: fs})
		}
	}
	if len(te.captured) > 0 {
		r.atts = append(r.atts, Attachment{Kind: "check", Files: mergeCaptured(te.captured)})
	}
	os.RemoveAll(dir)
	r.JobDir = ""
	return r
}

func serverNames(ss []JobServer) []string {
	var out []string
	for _, s := range ss {
		out = append(out, s.Name)
	}
	return out
}

func writeMCPConfig(logd string, j job) (string, []string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	servers := map[string]any{}
	var logs []string
	for _, s := range j.v.MCP {
		if s.URL != "" {
			servers[s.Name] = map[string]any{"type": "http", "url": s.URL}
			continue
		}
		base := filepath.Join(logd, "mcp-"+safeName(s.Name))
		args := append([]string{"mcp-tap", "-log", base + ".jsonl", "-stderr", base + ".stderr", "--"}, s.render(j.c.Vars)...)
		servers[s.Name] = map[string]any{"type": "stdio", "command": exe, "args": args}
		logs = append(logs, base+".jsonl")
	}
	b, _ := json.MarshalIndent(map[string]any{"mcpServers": servers}, "", "  ")
	p := filepath.Join(logd, "mcp.json")
	return p, logs, os.WriteFile(p, b, 0o644)
}
