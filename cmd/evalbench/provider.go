package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/bedrock"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/anthropics/anthropic-sdk-go/vertex"
	"github.com/aws/aws-sdk-go-v2/config"
	"golang.org/x/oauth2/google"
)

type ToolDef struct {
	Name        string
	Description string
	Schema      map[string]any
}

type ToolCall struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Args  json.RawMessage `json:"args"`
	Error bool            `json:"error,omitempty"`

	Result    string `json:"result,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	ElapsedMS int64  `json:"elapsed_ms,omitempty"`
}

type ToolResult struct {
	ID      string
	Text    string
	IsError bool
}

type Turn struct {
	Text   string
	Calls  []ToolCall
	InTok  int64
	OutTok int64
	Cost   *float64 // reported by the target; otherwise derived from the model price
	Turns  int
	reply  *targetReply
}

// Conv holds provider-native history so replayed turns (thinking blocks etc.) stay byte-identical.
// Send takes either a user message or tool results.
type Conv interface {
	Send(ctx context.Context, user []Part, results []ToolResult) (Turn, error)
	History() any
}

// Provider starts a conversation; prior is earlier transcript turns (user and assistant only).
type Provider interface {
	Start(v Variant, system string, tools []ToolDef, prior []Message) Conv
}

// thinkRe matches reasoning that local models inline at the start of the answer instead of in a reasoning field.
var thinkRe = regexp.MustCompile(`(?s)^\s*<think>.*?</think>\s*`)

func textParts(s string) []Part { return []Part{{Type: "text", Text: s}} }

func newProvider(m *ModelConfig) (Provider, error) {
	if m.KeyMissing() {
		return nil, fmt.Errorf("model %s: %s is not set in the server's environment", m.ID, m.keyEnv())
	}
	key := ""
	if env := m.keyEnv(); env != "" {
		key = os.Getenv(env)
	}
	api := m.APIModel
	if api == "" {
		api = m.ID
	}
	switch m.Provider {
	case "anthropic", "bedrock", "vertex":
		opts := []option.RequestOption{option.WithMaxRetries(8)}
		switch m.Provider {
		case "bedrock":
			var lo []func(*config.LoadOptions) error
			if m.Region != "" {
				lo = append(lo, config.WithRegion(m.Region))
			}
			cfg, err := config.LoadDefaultConfig(context.Background(), lo...)
			if err != nil {
				return nil, fmt.Errorf("bedrock: %w", err)
			}
			opts = append(opts, bedrock.WithConfig(cfg))
		case "vertex":
			creds, err := google.FindDefaultCredentials(context.Background(), "https://www.googleapis.com/auth/cloud-platform")
			if err != nil {
				return nil, fmt.Errorf("vertex: %w", err)
			}
			opts = append(opts, vertex.WithCredentials(context.Background(), m.Region, m.Project, creds))
		default:
			if key != "" {
				opts = append(opts, option.WithoutEnvironmentDefaults(), option.WithAPIKey(key))
			}
			if m.BaseURL != "" {
				opts = append(opts, option.WithBaseURL(m.BaseURL))
			}
		}
		return &anthropicProvider{c: anthropic.NewClient(opts...), model: api}, nil
	case "openai", "openai-compatible":
		base := m.BaseURL
		if base == "" {
			base = "https://api.openai.com/v1"
		}
		return &openaiProvider{base: strings.TrimRight(base, "/"), key: key, model: api}, nil
	case "exec":
		return &execTarget{m: m}, nil
	case "http":
		return &httpTarget{m: m}, nil
	}
	return nil, fmt.Errorf("unknown provider %q", m.Provider)
}

// anthropic

type anthropicProvider struct {
	c     anthropic.Client
	model string
}

type anthropicConv struct {
	c *anthropic.Client
	p anthropic.MessageNewParams
}

func anthropicBlocks(ps []Part) []anthropic.ContentBlockParamUnion {
	var out []anthropic.ContentBlockParamUnion
	for _, p := range ps {
		if p.Type == "image" {
			out = append(out, anthropic.NewImageBlockBase64(p.Mime, base64.StdEncoding.EncodeToString(p.Data)))
		} else {
			out = append(out, anthropic.NewTextBlock(p.Text))
		}
	}
	return out
}

// checkEffort asks the Models API whether the model supports the effort level.
func (a *anthropicProvider) checkEffort(ctx context.Context, effort string) error {
	info, err := a.c.Models.Get(ctx, a.model, anthropic.ModelGetParams{})
	if err != nil {
		return fmt.Errorf("model %s: checking effort support: %w", a.model, err)
	}
	ec := info.Capabilities.Effort
	if !ec.Supported {
		return fmt.Errorf("model %s doesn't support the effort setting; set effort to model default", a.model)
	}
	levels := map[string]bool{"low": ec.Low.Supported, "medium": ec.Medium.Supported, "high": ec.High.Supported, "xhigh": ec.Xhigh.Supported, "max": ec.Max.Supported}
	if !levels[effort] {
		return fmt.Errorf("model %s doesn't support effort %q", a.model, effort)
	}
	return nil
}

func (a *anthropicProvider) Start(v Variant, system string, tools []ToolDef, prior []Message) Conv {
	p := anthropic.MessageNewParams{Model: anthropic.Model(a.model), MaxTokens: int64(v.MaxTokens)}
	if system != "" {
		p.System = []anthropic.TextBlockParam{{Text: system, CacheControl: anthropic.NewCacheControlEphemeralParam()}}
	}
	if v.Temperature != nil {
		p.Temperature = anthropic.Float(*v.Temperature)
	}
	if v.Effort != "" {
		p.OutputConfig.Effort = anthropic.OutputConfigEffort(v.Effort)
	}
	if v.schema != nil {
		p.OutputConfig.Format = anthropic.JSONOutputFormatParam{Schema: v.schema}
	}
	for _, t := range tools {
		tp := anthropic.ToolParam{
			Name:        t.Name,
			Description: anthropic.String(t.Description),
			InputSchema: anthropic.ToolInputSchemaParam{Properties: t.Schema["properties"], Required: toStrings(t.Schema["required"])},
		}
		p.Tools = append(p.Tools, anthropic.ToolUnionParam{OfTool: &tp})
	}
	for _, m := range prior {
		if m.Role == "assistant" {
			p.Messages = append(p.Messages, anthropic.NewAssistantMessage(anthropicBlocks(m.Parts)...))
		} else {
			p.Messages = append(p.Messages, anthropic.NewUserMessage(anthropicBlocks(m.Parts)...))
		}
	}
	return &anthropicConv{c: &a.c, p: p}
}

func (c *anthropicConv) Send(ctx context.Context, user []Part, results []ToolResult) (Turn, error) {
	if len(user) > 0 {
		c.p.Messages = append(c.p.Messages, anthropic.NewUserMessage(anthropicBlocks(user)...))
	} else {
		var blocks []anthropic.ContentBlockParamUnion
		for _, r := range results {
			blocks = append(blocks, anthropic.NewToolResultBlock(r.ID, r.Text, r.IsError))
		}
		c.p.Messages = append(c.p.Messages, anthropic.NewUserMessage(blocks...))
	}
	resp, err := c.c.Messages.New(ctx, c.p)
	if err != nil {
		return Turn{}, err
	}
	c.p.Messages = append(c.p.Messages, resp.ToParam())
	t := Turn{InTok: resp.Usage.InputTokens + resp.Usage.CacheReadInputTokens + resp.Usage.CacheCreationInputTokens, OutTok: resp.Usage.OutputTokens}
	for _, b := range resp.Content {
		switch v := b.AsAny().(type) {
		case anthropic.TextBlock:
			t.Text += v.Text
		case anthropic.ToolUseBlock:
			t.Calls = append(t.Calls, ToolCall{ID: v.ID, Name: v.Name, Args: json.RawMessage(v.JSON.Input.Raw())})
		}
	}
	if resp.StopReason == anthropic.StopReasonRefusal {
		return t, fmt.Errorf("refusal: %s", resp.StopDetails.Category)
	}
	if resp.StopReason == anthropic.StopReasonMaxTokens {
		return t, fmt.Errorf("hit max_tokens")
	}
	return t, nil
}

func (c *anthropicConv) History() any { return c.p.Messages }

func toStrings(v any) []string {
	var out []string
	if xs, ok := v.([]any); ok {
		for _, x := range xs {
			out = append(out, fmt.Sprint(x))
		}
	}
	return out
}

// OpenAI-compatible chat completions (OpenAI, vLLM, llama.cpp, etc.)

type openaiProvider struct{ base, key, model string }

type openaiConv struct {
	p    *openaiProvider
	body map[string]any
	msgs []map[string]any
}

// openaiContent is a plain string for text-only messages, else a list of text and image_url parts.
func openaiContent(ps []Part) any {
	if !slices.ContainsFunc(ps, func(p Part) bool { return p.Type == "image" }) {
		return textOf(ps)
	}
	var out []map[string]any
	for _, p := range ps {
		if p.Type == "image" {
			out = append(out, map[string]any{"type": "image_url", "image_url": map[string]string{"url": "data:" + p.Mime + ";base64," + base64.StdEncoding.EncodeToString(p.Data)}})
		} else {
			out = append(out, map[string]any{"type": "text", "text": p.Text})
		}
	}
	return out
}

func (o *openaiProvider) Start(v Variant, system string, tools []ToolDef, prior []Message) Conv {
	// ponytail: sends max_tokens; OpenAI reasoning models want max_completion_tokens, add a provider option if needed
	body := map[string]any{"model": o.model, "max_tokens": v.MaxTokens}
	if v.Temperature != nil {
		body["temperature"] = *v.Temperature
	}
	if v.Effort != "" {
		body["reasoning_effort"] = v.Effort
	}
	if v.schema != nil {
		body["response_format"] = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "output", "schema": v.schema}}
	}
	var ts []map[string]any
	for _, t := range tools {
		ts = append(ts, map[string]any{"type": "function", "function": map[string]any{
			"name": t.Name, "description": t.Description, "parameters": t.Schema,
		}})
	}
	if len(ts) > 0 {
		body["tools"] = ts
	}
	c := &openaiConv{p: o, body: body}
	if system != "" {
		c.msgs = append(c.msgs, map[string]any{"role": "system", "content": system})
	}
	for _, m := range prior {
		c.msgs = append(c.msgs, map[string]any{"role": m.Role, "content": openaiContent(m.Parts)})
	}
	return c
}

func (c *openaiConv) Send(ctx context.Context, user []Part, results []ToolResult) (Turn, error) {
	if len(user) > 0 {
		c.msgs = append(c.msgs, map[string]any{"role": "user", "content": openaiContent(user)})
	}
	for _, r := range results {
		c.msgs = append(c.msgs, map[string]any{"role": "tool", "tool_call_id": r.ID, "content": r.Text})
	}
	c.body["messages"] = c.msgs
	var resp struct {
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int64 `json:"prompt_tokens"`
			CompletionTokens int64 `json:"completion_tokens"`
		} `json:"usage"`
	}
	if err := c.p.post(ctx, "/chat/completions", c.body, &resp); err != nil {
		return Turn{}, err
	}
	if len(resp.Choices) == 0 {
		return Turn{}, fmt.Errorf("no choices in response")
	}
	m := resp.Choices[0].Message
	t := Turn{Text: thinkRe.ReplaceAllString(m.Content, ""), InTok: resp.Usage.PromptTokens, OutTok: resp.Usage.CompletionTokens}
	asst := map[string]any{"role": "assistant", "content": m.Content}
	if len(m.ToolCalls) > 0 {
		var tcs []map[string]any
		for _, tc := range m.ToolCalls {
			args := tc.Function.Arguments
			if args == "" {
				args = "{}"
			}
			t.Calls = append(t.Calls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Args: json.RawMessage(args)})
			tcs = append(tcs, map[string]any{"id": tc.ID, "type": "function", "function": map[string]any{"name": tc.Function.Name, "arguments": args}})
		}
		asst["tool_calls"] = tcs
	}
	c.msgs = append(c.msgs, asst)
	if resp.Choices[0].FinishReason == "length" {
		return t, fmt.Errorf("hit max_tokens")
	}
	return t, nil
}

func (c *openaiConv) History() any { return c.msgs }

func (o *openaiProvider) post(ctx context.Context, path string, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	h := map[string]string{}
	if o.key != "" {
		h["Authorization"] = "Bearer " + o.key
	}
	data, err := request(ctx, "POST", o.base+path, h, b)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

// request sends a JSON request, retrying network errors, 429 and 5xx with backoff.
func request(ctx context.Context, method, url string, headers map[string]string, b []byte) ([]byte, error) {
	var last error
	for attempt := 0; attempt < 8; attempt++ {
		if attempt > 0 {
			wait := time.Duration(1<<min(attempt, 6))*time.Second/2 + time.Duration(rand.IntN(1000))*time.Millisecond
			if ra, ok := last.(retryAfter); ok && ra.d > 0 {
				wait = ra.d
			}
			setStep(ctx, fmt.Sprintf("Retry %d in %s · %s", attempt, wait.Round(time.Second), trunc(last.Error(), 60)))
			select {
			case <-time.After(wait):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			setStep(ctx, fmt.Sprintf("Model call (retry %d)", attempt))
		}
		req, err := http.NewRequestWithContext(ctx, method, url, bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			last = err
			continue
		}
		data, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode == 429 || resp.StatusCode >= 500 {
			secs, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
			last = retryAfter{d: time.Duration(secs) * time.Second, msg: fmt.Sprintf("%d: %s", resp.StatusCode, trunc(string(data), 300))}
			continue
		}
		if resp.StatusCode/100 != 2 {
			return nil, fmt.Errorf("%s %d: %s", url, resp.StatusCode, trunc(string(data), 500))
		}
		return data, nil
	}
	return nil, fmt.Errorf("giving up after retries: %v", last)
}

type retryAfter struct {
	d   time.Duration
	msg string
}

func (r retryAfter) Error() string { return r.msg }

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// Targets are single-turn: one call per case, no tool loop. They may report tool calls and usage.

type TargetInput struct {
	Prompt   string            `json:"prompt"` // text of the last user message
	System   string            `json:"system"`
	Context  string            `json:"context"`
	Vars     map[string]string `json:"vars"`
	CaseID   string            `json:"case_id"`
	Messages []Message         `json:"messages,omitempty"` // the full transcript, when the prompt is one
	Workdir  string            `json:"workdir,omitempty"`
	Logdir   string            `json:"logdir,omitempty"`
	Limits   *TargetLimits     `json:"limits,omitempty"`

	args []string
	env  map[string]string
}

type TargetLimits struct {
	MaxTurns   int     `json:"max_turns"`
	TimeoutS   int     `json:"timeout_s"`
	MaxCostUSD float64 `json:"max_cost_usd"`
}

type Usage struct {
	InTok         int64    `json:"in_tok"`
	OutTok        int64    `json:"out_tok"`
	CacheReadTok  int64    `json:"cache_read_tok,omitempty"`
	CacheWriteTok int64    `json:"cache_write_tok,omitempty"`
	CostUSD       *float64 `json:"cost_usd,omitempty"`
	Turns         *int     `json:"turns,omitempty"`
	ToolCalls     int      `json:"tool_calls,omitempty"`
	MCPCalls      int      `json:"mcp_calls,omitempty"`
}

type target interface {
	Call(ctx context.Context, in TargetInput) (Turn, any, error) // turn, transcript
}

// targetReply is the JSON a target may return; ToolCalls args may be any JSON.
type targetReply struct {
	Output    *string            `json:"output"`
	ToolCalls []map[string]any   `json:"tool_calls"`
	InTok     int64              `json:"in_tok"`
	OutTok    int64              `json:"out_tok"`
	CostUSD   *float64           `json:"cost_usd"`
	Turns     *int               `json:"turns"`
	Usage     *Usage             `json:"usage"`
	Status    string             `json:"status"`
	Metrics   map[string]float64 `json:"metrics"`
	Trace     string             `json:"trace"`
	Error     string             `json:"error"`
	Agent     map[string]any     `json:"agent,omitempty"`
	Runtime   string             `json:"agent_runtime,omitempty"`
	PeakRSSMB float64            `json:"peak_rss_mb,omitempty"`
	Running   int                `json:"concurrency,omitempty"`
}

func (r *targetReply) fill(res *Result) {
	res.Runtime, res.PeakRSSMB = strings.ToLower(strings.TrimSpace(r.Runtime)), r.PeakRSSMB
	if r.Running > 0 {
		res.Concurrency = r.Running
	}
}

func (r *targetReply) usage() Usage {
	u := Usage{InTok: r.InTok, OutTok: r.OutTok, CostUSD: r.CostUSD, Turns: r.Turns}
	if r.Usage != nil {
		u = *r.Usage
		if u.CostUSD == nil {
			u.CostUSD = r.CostUSD
		}
		if u.Turns == nil {
			u.Turns = r.Turns
		}
	}
	return u
}

func (r *targetReply) turn() Turn {
	u := r.usage()
	t := Turn{Calls: toolCalls(r.ToolCalls), InTok: u.InTok, OutTok: u.OutTok, Cost: u.CostUSD}
	if r.Output != nil {
		t.Text = *r.Output
	}
	if u.Turns != nil {
		t.Turns = *u.Turns
	}
	t.reply = r
	return t
}

func toolCalls(raw []map[string]any) []ToolCall {
	var out []ToolCall
	for i, c := range raw {
		args := c["args"]
		if args == nil {
			args = c["arguments"]
		}
		if s, ok := args.(string); ok {
			args = json.RawMessage(s)
		}
		b, _ := json.Marshal(args)
		tc := ToolCall{ID: fmt.Sprint(i), Name: fmt.Sprint(c["name"]), Args: b}
		switch e := c["error"].(type) {
		case bool:
			tc.Error = e
		case string:
			tc.Error = e != ""
		}
		switch v := c["result"].(type) {
		case nil:
		case string:
			tc.Result = v
		default:
			rb, _ := json.Marshal(v)
			tc.Result = string(rb)
		}
		tc.Truncated, _ = c["truncated"].(bool)
		if ms, ok := c["elapsed_ms"].(float64); ok {
			tc.ElapsedMS = int64(ms)
		}
		out = append(out, tc)
	}
	return out
}

// targetConv is a one-shot Conv over a target, for prompt-only callers such as the judge.
// The runner calls Call directly so the target gets case vars and its tool calls are not executed.
type targetConv struct {
	t      target
	system string
	hist   any
}

func (c *targetConv) Send(ctx context.Context, user []Part, _ []ToolResult) (Turn, error) {
	t, tr, err := c.t.Call(ctx, TargetInput{Prompt: textOf(user), System: c.system})
	c.hist = tr
	return t, err
}

func (c *targetConv) History() any { return c.hist }

func (t *execTarget) Start(_ Variant, system string, _ []ToolDef, _ []Message) Conv {
	return &targetConv{t: t, system: system}
}
func (t *httpTarget) Start(_ Variant, system string, _ []ToolDef, _ []Message) Conv {
	return &targetConv{t: t, system: system}
}

type execTarget struct{ m *ModelConfig }

func (t *execTarget) Call(ctx context.Context, in TargetInput) (Turn, any, error) {
	b, _ := json.Marshal(in)
	args := append(slices.Clone(t.m.Command), in.args...)
	cmd := command(args...)
	cmd.Dir = t.m.dir
	cmd.Stdin = bytes.NewReader(b)
	if len(in.env) > 0 {
		cmd.Env = cleanEnv(nil, envMap(os.Environ()), in.env)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	_, err := runGroup(ctx, cmd, 0)
	out := stdout.Bytes()
	tr := map[string]any{"input": in, "stdout": string(out), "stderr": stderr.String()}
	if err == nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		return Turn{}, tr, fmt.Errorf("%s: %v: %s", t.m.Command[0], err, trunc(strings.TrimSpace(stderr.String()), 500))
	}
	var r targetReply
	if json.Unmarshal(out, &r) != nil || r.Output == nil {
		return Turn{Text: strings.TrimSpace(string(out))}, tr, nil
	}
	return r.turn(), tr, nil
}

func envMap(kv []string) map[string]string {
	m := map[string]string{}
	for _, e := range kv {
		if k, v, ok := strings.Cut(e, "="); ok {
			m[k] = v
		}
	}
	return m
}

type httpTarget struct{ m *ModelConfig }

// renderBody fills {{var}} in a body template. A JSON template is rendered per string value so inserted text stays escaped.
func renderBody(tmpl string, vars map[string]string) []byte {
	var v any
	if json.Unmarshal([]byte(tmpl), &v) != nil {
		return []byte(render(tmpl, vars))
	}
	var walk func(any) any
	walk = func(x any) any {
		switch x := x.(type) {
		case string:
			return render(x, vars)
		case map[string]any:
			for k, e := range x {
				x[k] = walk(e)
			}
		case []any:
			for i, e := range x {
				x[i] = walk(e)
			}
		}
		return x
	}
	b, _ := json.Marshal(walk(v))
	return b
}

func (t *httpTarget) Call(ctx context.Context, in TargetInput) (Turn, any, error) {
	vars := map[string]string{"prompt": in.Prompt, "system": in.System, "context": in.Context, "case_id": in.CaseID}
	for k, v := range in.Vars {
		if _, ok := vars[k]; !ok {
			vars[k] = v
		}
	}
	tmpl := t.m.Body
	if tmpl == "" {
		tmpl = `{"prompt": "{{prompt}}"}`
	}
	body := renderBody(tmpl, vars)
	headers := map[string]string{}
	for k, v := range t.m.Headers {
		headers[k] = os.ExpandEnv(v)
	}
	method := t.m.Method
	if method == "" {
		method = "POST"
	}
	data, err := request(ctx, method, t.m.URL, headers, body)
	tr := map[string]any{"request": json.RawMessage(body), "response": string(data)}
	if err != nil {
		return Turn{}, tr, err
	}
	if t.m.Output == "" && t.m.ToolCalls == "" && t.m.Usage == "" {
		return Turn{Text: string(data)}, tr, nil
	}
	var resp any
	if err := json.Unmarshal(data, &resp); err != nil {
		return Turn{}, tr, fmt.Errorf("response is not JSON: %w", err)
	}
	var turn Turn
	o, err := jsonPath(resp, t.m.Output)
	if err != nil {
		return Turn{}, tr, err
	}
	turn.Text = jsonText(o)
	if t.m.ToolCalls != "" {
		if tc, err := jsonPath(resp, t.m.ToolCalls); err == nil {
			var raw []map[string]any
			b, _ := json.Marshal(tc)
			json.Unmarshal(b, &raw)
			turn.Calls = toolCalls(raw)
		}
	}
	if t.m.Usage != "" {
		if u, err := jsonPath(resp, t.m.Usage); err == nil {
			um, _ := u.(map[string]any)
			num := func(keys ...string) int64 {
				for _, k := range keys {
					if f, ok := um[k].(float64); ok {
						return int64(f)
					}
				}
				return 0
			}
			turn.InTok, turn.OutTok = num("input_tokens", "prompt_tokens", "in_tok"), num("output_tokens", "completion_tokens", "out_tok")
			if f, ok := um["cost_usd"].(float64); ok {
				turn.Cost = &f
			}
		}
	}
	return turn, tr, nil
}

// targetHash covers what defines a target's behaviour, for the arm hash. A deployed http service can
// change without it changing; rerun with fresh after deploying.
func (m *ModelConfig) targetHash() string {
	if m.Provider != "exec" && m.Provider != "http" {
		return ""
	}
	parts := []any{m.Command, fileHashes(m.dir, m.Command), m.URL, m.Method, m.Body, m.Output, m.ToolCalls, m.Usage}
	if len(m.HashEnv) > 0 {
		env := map[string]string{}
		for _, k := range m.HashEnv {
			env[k] = os.Getenv(k)
		}
		parts = append(parts, env)
	}
	return hashJSON(parts)
}
