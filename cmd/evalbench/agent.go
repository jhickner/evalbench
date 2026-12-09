package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

var claudeTools = []string{"Read", "Edit", "Write", "Glob", "Grep", "Bash"}

var claudeFlags = []string{"-p", "--bare", "--output-format", "stream-json", "--verbose", "--permission-mode", "dontAsk",
	"--no-session-persistence", "--tools", strings.Join(claudeTools, ",")}

var clientFlags = []string{"-p", "--ephemeral", "--bare", "--output-format", "stream-json", "--verbose"}

func claudeBin() string { return cmp.Or(os.Getenv("CLAUDE_BIN"), "claude") }

func clientBin() string { return cmp.Or(os.Getenv("CLIENT_BIN"), "client") }

func binVersion(bin func() string) func() string {
	return sync.OnceValue(func() string {
		b, err := command(bin(), "--version").Output()
		if err != nil {
			return ""
		}
		return strings.TrimSpace(string(b))
	})
}

var claudeVersion, clientVersion = binVersion(claudeBin), binVersion(clientBin)

func agentFlags(agent string) []string {
	if agent == "client" {
		return clientFlags
	}
	return claudeFlags
}

type agentRun struct {
	agent               string
	work, logd, errPath string
	env                 []string
	system, prompt      string
	servers             []string
	mcpConfig           string
	maxTurns, timeout   int
	maxCost             float64
	deny, bash          []string
	restricted          bool
	effort              string
}

type ccUsage struct {
	InputTokens         int64 `json:"input_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_input_tokens"`
	CacheReadTokens     int64 `json:"cache_read_input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
}

func (u ccUsage) in() int64 { return u.InputTokens + u.CacheCreationTokens + u.CacheReadTokens }

func (u ccUsage) usd(r [4]float64) float64 {
	return (float64(u.InputTokens)*r[0] + float64(u.CacheCreationTokens)*r[1] + float64(u.CacheReadTokens)*r[2] + float64(u.OutputTokens)*r[3]) / 1e6
}

type ccHead struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
}

type ccInit struct {
	Tools      []string        `json:"tools"`
	MCPServers json.RawMessage `json:"mcp_servers"`
}

var refusalRe = regexp.MustCompile(`(?i)declined to respond|stop_reason"?:? *"?refusal|unable to respond to this request`)

var apiErrRe = regexp.MustCompile(`(?i)^(api error\b|http \d{3}\b|invalid api key|credit balance is too low|.*\b(rate.?limit|usage limits?|overloaded)\b)`)

type ccAssistant struct {
	Error   string `json:"error"`
	Message struct {
		ID      string   `json:"id"`
		Usage   *ccUsage `json:"usage"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
			Name string `json:"name"`
		} `json:"content"`
	} `json:"message"`
}

type ccResult struct {
	Result   string   `json:"result"`
	IsError  bool     `json:"is_error"`
	NumTurns int      `json:"num_turns"`
	Cost     *float64 `json:"total_cost_usd"`
	Usage    *ccUsage `json:"usage"`
}

type ccState struct {
	ctx       context.Context
	cancel    context.CancelFunc
	maxTurns  int
	order     []string
	usage     map[string]ccUsage
	final     string
	results   int
	resTurns  int
	resUsage  []ccUsage
	cost      *float64
	rates     [4]float64
	subtype   string
	isError   bool
	turnLimit bool
	tools     []string
	servers   json.RawMessage
	failed    []string
	apiErr    string
	toolUses  int
	mcpUses   int
	buf       []byte
	f         *os.File
}

func (s *ccState) Write(p []byte) (int, error) {
	s.f.Write(p)
	s.buf = append(s.buf, p...)
	for {
		i := bytes.IndexByte(s.buf, '\n')
		if i < 0 {
			break
		}
		s.line(s.buf[:i])
		s.buf = s.buf[i+1:]
	}
	return len(p), nil
}

func (s *ccState) turns() int { return max(len(s.order), s.resTurns) }

func (s *ccState) tokens() (in, out int64) {
	if len(s.resUsage) > 0 {
		for _, u := range s.resUsage {
			in, out = in+u.in(), out+u.OutputTokens
		}
		return in, out
	}
	for _, u := range s.usage {
		in, out = in+u.in(), out+u.OutputTokens
	}
	return in, out
}

func (s *ccState) usd() float64 {
	us := s.resUsage
	if len(us) == 0 {
		for _, u := range s.usage {
			us = append(us, u)
		}
	}
	var c float64
	for _, u := range us {
		c += u.usd(s.rates)
	}
	return c
}

func (s *ccState) line(b []byte) {
	var h ccHead
	if json.Unmarshal(b, &h) != nil {
		return
	}
	switch h.Type {
	case "system":
		var ev ccInit
		if h.Subtype != "init" || json.Unmarshal(b, &ev) != nil {
			return
		}
		s.tools = ev.Tools
		s.servers = ev.MCPServers
		var ms []struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		}
		json.Unmarshal(ev.MCPServers, &ms)
		for _, m := range ms {
			if m.Status == "failed" {
				s.failed = append(s.failed, m.Name)
			}
		}
		if len(s.failed) > 0 {
			s.cancel()
		}
	case "assistant":
		var ev ccAssistant
		if json.Unmarshal(b, &ev) != nil {
			return
		}
		id := ev.Message.ID
		if _, ok := s.usage[id]; !ok {
			s.order = append(s.order, id)
			s.usage[id] = ccUsage{}
		}
		if ev.Message.Usage != nil {
			s.usage[id] = *ev.Message.Usage
		}
		s.apiErr = ev.Error
		var text strings.Builder
		var calls []string
		for _, c := range ev.Message.Content {
			switch c.Type {
			case "text":
				text.WriteString(c.Text)
			case "tool_use":
				calls = append(calls, c.Name)
				s.toolUses++
				if strings.HasPrefix(c.Name, "mcp__") {
					s.mcpUses++
				}
			}
		}
		if text.Len() > 0 && s.results == 0 {
			s.final = text.String()
		}
		in, out := s.tokens()
		turns := len(s.order)
		usd := s.usd()
		progress(s.ctx, func(x *Runner) {
			x.Turn, x.Tokens, x.Cost = turns, in+out, usd
			if len(calls) > 0 {
				x.doing("Tool call", toolLabel(calls))
			} else {
				x.doing("Model call", "")
			}
		})
		if s.maxTurns > 0 && turns >= s.maxTurns && len(calls) > 0 {
			s.turnLimit = true
			s.cancel()
		}
	case "user":
		progress(s.ctx, func(x *Runner) {
			if x.Step == "Tool call" {
				x.doing("Model call", "")
			}
		})
	case "result":
		var ev ccResult
		if json.Unmarshal(b, &ev) != nil {
			return
		}
		s.results++
		s.resTurns += ev.NumTurns
		s.cost = ev.Cost
		if ev.Usage != nil {
			s.resUsage = append(s.resUsage, *ev.Usage)
		}
		if s.results == 1 {
			if ev.Result != "" {
				s.final = ev.Result
			}
			s.subtype, s.isError = h.Subtype, ev.IsError
			if ev.IsError && apiErrRe.MatchString(strings.TrimSpace(ev.Result)) {
				s.apiErr = strings.TrimSpace(ev.Result)
			}
		}
	}
}

func traceCost(b []byte, rates [4]float64) (float64, bool) {
	st := &ccState{ctx: context.Background(), cancel: func() {}, usage: map[string]ccUsage{}, rates: rates}
	for l := range bytes.SplitSeq(b, []byte("\n")) {
		st.line(l)
	}
	if st.cost != nil || len(st.order) == 0 {
		return 0, false
	}
	return st.usd(), true
}

func runAgent(ctx context.Context, m *ModelConfig, a agentRun) (targetReply, bool, int, error) {
	client := a.agent == "client"
	flags := append([]string{}, agentFlags(a.agent)...)
	if a.restricted && !client {
		flags[slices.Index(flags, "--bare")] = "--restricted"
	}
	model := cmp.Or(m.APIModel, m.ID)
	args := append(flags, "--model", model)
	if client {
		args = append(flags[:len(flags):len(flags)], "-m", m.Provider+"/"+model)
	}
	args = append(args, "--strict-mcp-config", "--mcp-config", a.mcpConfig)
	var allowed []string
	for _, t := range claudeTools {
		switch {
		case t == "Bash" && len(a.bash) > 0:
		case client && a.restricted && t != "Bash":
			allowed = append(allowed, t+"(./**)")
		default:
			allowed = append(allowed, t)
		}
	}
	for _, b := range a.bash {
		allowed = append(allowed, "Bash("+b+")")
	}
	for _, s := range a.servers {
		allowed = append(allowed, "mcp__"+s)
	}
	args = append(args, "--allowedTools", strings.Join(allowed, ","))
	if len(a.deny) > 0 {
		var denied []string
		for _, p := range a.deny {
			p = "/" + strings.TrimSuffix(p, "/") + "/**"
			denied = append(denied, "Read("+p+")", "Edit("+p+")")
			if client {
				denied = append(denied, "Write("+p+")")
			}
		}
		args = append(args, "--disallowedTools", strings.Join(denied, ","))
	}
	if client && a.maxTurns > 0 {
		args = append(args, "--max-turns", strconv.Itoa(a.maxTurns))
	}
	if a.effort != "" {
		args = append(args, "--effort", a.effort)
	}
	if a.system != "" {
		args = append(args, "--append-system-prompt", a.system)
	}
	if a.maxCost > 0 {
		args = append(args, "--max-budget-usd", strconv.FormatFloat(a.maxCost, 'f', -1, 64))
	}
	env := append([]string{}, a.env...)
	if k := m.keyEnv(); k != "" {
		env = append(env, "ANTHROPIC_API_KEY="+os.Getenv(k))
	}
	if m.BaseURL != "" {
		env = append(env, "ANTHROPIC_BASE_URL="+m.BaseURL)
	}
	tmp := ""
	for _, kv := range a.env {
		if v, ok := strings.CutPrefix(kv, "TMPDIR="); ok {
			tmp = v
		}
	}
	env = append(env, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1", "DISABLE_AUTOUPDATER=1", "MCP_TIMEOUT=120000", "CLAUDE_CODE_TMPDIR="+tmp, "CLAUDE_TMPDIR="+tmp)
	trace, err := os.Create(filepath.Join(a.logd, "claude.jsonl"))
	if err != nil {
		return targetReply{}, false, -1, err
	}
	defer trace.Close()
	errf, err := os.Create(a.errPath)
	if err != nil {
		return targetReply{}, false, -1, err
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	st := &ccState{ctx: ctx, cancel: cancel, maxTurns: a.maxTurns, usage: map[string]ccUsage{}, f: trace, rates: m.rates()}
	bin, name, version := claudeBin(), "claude-code", claudeVersion
	if client {
		bin, name, version = clientBin(), "client", clientVersion
	}
	cmd := command(append([]string{bin}, args...)...)
	cmd.Dir, cmd.Env, cmd.Stdin, cmd.Stdout, cmd.Stderr = a.work, env, strings.NewReader(a.prompt), st, errf
	progress(ctx, func(x *Runner) { x.doing("Starting "+name, ""); x.Turn = 0 })
	timedOut, werr := runGroup(cctx, cmd, time.Duration(a.timeout)*time.Second)
	errf.Close()
	if len(st.buf) > 0 {
		st.line(st.buf)
	}
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	turns := st.turns()
	in, out := st.tokens()
	status := "ok"
	switch {
	case st.turnLimit || st.subtype == "error_max_turns":
		status = "turn_limit"
	case st.isError && st.subtype != "":
		status = st.subtype
	}
	final := st.final
	if len(final) > 4000 {
		final = final[len(final)-4000:]
	}
	cost := st.cost
	if cost == nil {
		c := st.usd()
		cost = &c
	}
	reply := targetReply{Output: &final, Usage: &Usage{InTok: in, OutTok: out, CostUSD: cost, Turns: &turns, ToolCalls: st.toolUses, MCPCalls: st.mcpUses}, Status: status, Trace: "claude.jsonl",
		Agent: map[string]any{"agent": name, "version": version(), "args": args, "tools": st.tools, "mcp_servers": st.servers, "result": st.subtype}}
	ours := st.turnLimit || st.subtype == "error_max_turns" || timedOut
	switch {
	case ctx.Err() != nil:
		reply.Status, reply.Error = "stopped", stopMessage(ctx)
	case len(st.failed) > 0:
		reply.Error = "MCP server failed to start: " + strings.Join(st.failed, ", ")
	case cmd.ProcessState != nil && code < 0 && !ours:
		reply.Status, reply.Error = "killed", fmt.Sprintf("agent killed (exit %d)", code)
	case st.isError && refusalRe.MatchString(st.final), len(st.order) == 0 && refusalRe.MatchString(tailText(readTail(a.errPath, 4096), 600)):
		reply.Status, reply.Error = "refused", fmt.Sprintf("model refused after %d model turns: %s", len(st.order), trunc(strings.TrimSpace(cmp.Or(st.final, "declined to respond")), 300))
	case st.apiErr != "":
		reply.Status, reply.Error = "api_error", fmt.Sprintf("API error after %d model turns: %s", len(st.order), trunc(st.apiErr, 500))
	case len(st.order) == 0:
		reply.Error = fmt.Sprintf("no model turn (exit %d, %v): %s", code, werr, trunc(strings.TrimSpace(tailText(readTail(a.errPath, 4096), 600)), 600))
	case st.results == 0 && !ours:
		reply.Status, reply.Error = "no_result", fmt.Sprintf("agent exited without a result (exit %d)", code)
	case st.isError && !ours && st.subtype != "error_max_budget_usd":
		reply.Error = fmt.Sprintf("agent ended with %s: %s", cmp.Or(st.subtype, "error"), trunc(strings.TrimSpace(st.final), 500))
	}
	return reply, timedOut, code, nil
}
