package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	viewCap    = 1 << 20
	diffCap    = 2 << 20
	toolResCap = 16 << 10
)

type ResultView struct {
	Result      Result                 `json:"result"`
	Arm         string                 `json:"arm"`
	Description string                 `json:"description"`
	Attachments map[string][]FileEntry `json:"attachments"`
	Stored      bool                   `json:"stored"`
}

type FileView struct {
	Kind      string `json:"kind"`
	Path      string `json:"path"`
	Status    string `json:"status"`
	Size      int64  `json:"size"`
	Binary    bool   `json:"binary"`
	Truncated bool   `json:"truncated"`
	Link      string `json:"link,omitempty"`
	Text      string `json:"text"`
	Lines     int    `json:"lines,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
	Hex       string `json:"hex,omitempty"`
	Type      string `json:"type,omitempty"`
}

type FileDiff struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Binary bool   `json:"binary"`
	Note   string `json:"note,omitempty"`
	Diff   string `json:"diff"`
	Lines  int    `json:"lines,omitempty"`
}

type DiffView struct {
	Files []FileDiff `json:"files"`
	Text  string     `json:"text"`
}

type TraceTool struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Input      json.RawMessage `json:"input"`
	Result     string          `json:"result"`
	ResultSize int             `json:"result_size"`
	Truncated  bool            `json:"truncated,omitempty"`
	IsError    bool            `json:"is_error,omitempty"`
	Denied     bool            `json:"denied,omitempty"`
	ElapsedMS  int64           `json:"elapsed_ms,omitempty"`
	Done       bool            `json:"done"`
	Bridge     bool            `json:"bridge,omitempty"`
}

type TraceEvent struct {
	Kind string     `json:"kind"`
	Turn int        `json:"turn"`
	Text string     `json:"text,omitempty"`
	Tool *TraceTool `json:"tool,omitempty"`
}

type Transcript struct {
	Source     string       `json:"source"`
	File       string       `json:"file,omitempty"`
	Truncated  bool         `json:"truncated,omitempty"`
	Model      string       `json:"model,omitempty"`
	Turns      int          `json:"turns"`
	InTok      int64        `json:"in_tok"`
	OutTok     int64        `json:"out_tok"`
	CostUSD    float64      `json:"cost_usd"`
	DurationMS int64        `json:"duration_ms"`
	Subtype    string       `json:"subtype,omitempty"`
	IsError    bool         `json:"is_error,omitempty"`
	Final      string       `json:"final,omitempty"`
	Bridge     int          `json:"bridge"`
	Events     []TraceEvent `json:"events"`
}

func (s *Store) Result(run int64, vh, ch string, rep int) (Result, bool) {
	r, err := scanResult(s.db.QueryRow(s.selectResult()+`, transcript FROM run_results
		WHERE run_id=? AND variant_hash=? AND case_hash=? AND rep=?`, run, vh, ch, rep), true)
	return r, err == nil
}

func (s *server) runResult(r *http.Request) (*Experiment, *Store, Result, map[string][]FileEntry, error) {
	e, err := s.loadExp(r)
	if err != nil {
		return nil, nil, Result{}, nil, err
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		return nil, nil, Result{}, nil, fmt.Errorf("run id: %w", errNotFound)
	}
	rep, err := strconv.Atoi(r.PathValue("rep"))
	if err != nil {
		return nil, nil, Result{}, nil, fmt.Errorf("rep: %w", errNotFound)
	}
	st, err := openStore(e.DB)
	if err != nil {
		return nil, nil, Result{}, nil, err
	}
	res, ok := st.Result(id, r.PathValue("vh"), r.PathValue("ch"), rep)
	if !ok {
		st.db.Close()
		return nil, nil, Result{}, nil, fmt.Errorf("run %d result: %w", id, errNotFound)
	}
	atts, err := st.Attachments(res.RunID, res.VariantHash, res.CaseHash, res.Rep)
	if err != nil {
		st.db.Close()
		return nil, nil, Result{}, nil, err
	}
	return e, st, res, atts, nil
}

func resultView(e *Experiment, st *Store, res Result, atts map[string][]FileEntry) (*ResultView, error) {
	v := &ResultView{Result: res, Attachments: atts, Stored: len(atts) > 0}
	runs, err := st.Runs(e.Key)
	if err != nil {
		return nil, err
	}
	if i := slices.IndexFunc(runs, func(r Run) bool { return r.ID == res.RunID }); i >= 0 {
		for _, a := range runs[i].Arms {
			if a.Hash == res.VariantHash {
				v.Arm = a.Name
			}
		}
	}
	if cs, err := e.cases(); err == nil {
		for _, c := range cs {
			if c.Test == res.Test && c.ID == res.CaseID {
				v.Description = c.Description
			}
		}
	}
	return v, nil
}

func fileView(st *Store, atts map[string][]FileEntry, kind, path string) (*FileView, error) {
	if !slices.Contains(attachmentKinds, kind) {
		return nil, fmt.Errorf("kind %q: %w", kind, errNotFound)
	}
	b, f, err := fileContent(st, atts[kind], path)
	if err != nil {
		return nil, err
	}
	if f == nil {
		return nil, fmt.Errorf("%s/%s: %w", kind, path, errNotFound)
	}
	v := &FileView{Kind: kind, Path: f.Path, Status: f.Status, Size: f.Size, Binary: f.Binary, Link: f.Link, Truncated: f.Status == "truncated"}
	v.SHA256 = f.SHA256
	if b == nil {
		return v, nil
	}
	if f.Binary || isBinary(b) {
		v.Binary, v.Hex, v.Type = true, xxd(b[:min(len(b), 128)]), binaryType(b)
		return v, nil
	}
	v.Lines = bytes.Count(b, []byte("\n"))
	if len(b) > 0 && b[len(b)-1] != '\n' {
		v.Lines++
	}
	if len(b) > viewCap {
		b, v.Truncated = b[:viewCap], true
		for i := 0; i < 3 && !utf8.Valid(b); i++ {
			b = b[:len(b)-1]
		}
	}
	if f.Binary || isBinary(b) {
		v.Binary = true
		return v, nil
	}
	v.Text = string(b)
	return v, nil
}

func diffView(st *Store, atts map[string][]FileEntry) (*DiffView, error) {
	base := map[string]FileEntry{}
	for _, f := range atts["starter"] {
		base[f.Path] = f
	}
	out := &DiffView{Files: []FileDiff{}}
	var text strings.Builder
	for _, f := range atts["work"] {
		if f.Status == "unchanged" {
			continue
		}
		d := FileDiff{Path: f.Path, Status: f.Status, Binary: f.Binary}
		prev, had := base[f.Path]
		d.Binary = d.Binary || (had && prev.Binary)
		switch {
		case f.Status == "symlink":
			d.Note = "symlink to " + f.Link
		case f.Status == "too_large" || f.Status == "skipped":
			d.Note = fmt.Sprintf("%s, %d bytes, content not stored", strings.ReplaceAll(f.Status, "_", " "), f.Size)
		case d.Binary:
			d.Note = "binary file"
		case f.Size > diffCap || (had && prev.Size > diffCap):
			d.Note = "too large to diff"
		default:
			var old, cur []byte
			var err error
			if had && prev.hasData() {
				if old, err = st.Blob(prev.SHA256); err != nil {
					return nil, err
				}
			}
			if f.hasData() {
				if cur, err = st.Blob(f.SHA256); err != nil {
					return nil, err
				}
			}
			if d.Diff, err = unifiedDiff(f.Path, old, cur); err != nil {
				return nil, err
			}
			if d.Lines = bytes.Count(cur, []byte{'\n'}); len(cur) > 0 && cur[len(cur)-1] != '\n' {
				d.Lines++
			}
			if !had {
				d.Diff = strings.Replace(d.Diff, "--- starter/"+f.Path, "--- /dev/null", 1)
			}
			if f.Status == "deleted" {
				d.Diff = strings.Replace(d.Diff, "+++ work/"+f.Path, "+++ /dev/null", 1)
			}
			text.WriteString(d.Diff)
		}
		out.Files = append(out.Files, d)
	}
	out.Text = text.String()
	return out, nil
}

func traceSource(res Result, atts map[string][]FileEntry) (string, []FileEntry) {
	if fs := atts["trace"]; len(fs) > 0 {
		return "trace", fs
	}
	var t struct {
		Trace string `json:"trace"`
	}
	json.Unmarshal([]byte(res.Transcript), &t)
	name := t.Trace
	if name == "" {
		name = "claude.jsonl"
	}
	if i := slices.IndexFunc(atts["log"], func(f FileEntry) bool { return f.Path == name }); i >= 0 {
		return "log", atts["log"][i : i+1]
	}
	return "", nil
}

func transcriptView(st *Store, res Result, atts map[string][]FileEntry) (*Transcript, error) {
	var calls []ToolCall
	json.Unmarshal([]byte(res.Calls), &calls)
	t := &Transcript{Events: []TraceEvent{}}
	if kind, fs := traceSource(res, atts); kind != "" {
		f := fs[0]
		t.File, t.Truncated = kind+"/"+f.Path, f.Status == "truncated"
		if f.hasData() {
			b, err := st.Blob(f.SHA256)
			if err != nil {
				return nil, err
			}
			parseClaudeTrace(t, b)
			t.Source = "trace"
		}
	}
	if t.Source == "trace" {
		mergeBridge(t, calls)
	} else if len(calls) > 0 {
		t.Source = "calls"
		for _, c := range calls {
			tool := &TraceTool{ID: c.ID, Name: c.Name, Input: c.Args, IsError: c.Error, ElapsedMS: c.ElapsedMS, Done: c.Result != "", Bridge: true}
			setResult(tool, c.Result, c.Truncated)
			t.Events = append(t.Events, TraceEvent{Kind: "tool", Tool: tool})
			t.Bridge++
		}
	}
	if t.Turns == 0 {
		t.Turns = res.Turns
	}
	if t.InTok == 0 && t.OutTok == 0 {
		t.InTok, t.OutTok = res.InTok, res.OutTok
	}
	if t.CostUSD == 0 {
		t.CostUSD = res.CostUSD
	}
	if t.DurationMS == 0 {
		t.DurationMS = res.SubjectMS
		if t.DurationMS == 0 {
			t.DurationMS = res.LatencyMS
		}
	}
	if t.Final == "" {
		t.Final = res.Output
	}
	return t, nil
}

func setResult(tool *TraceTool, s string, truncated bool) {
	tool.ResultSize = len(s)
	tool.Truncated = truncated
	if len(s) > toolResCap {
		s, tool.Truncated = strings.ToValidUTF8(s[:toolResCap], ""), true
	}
	tool.Result = s
}

type claudeUsage struct {
	Input       int64 `json:"input_tokens"`
	CacheCreate int64 `json:"cache_creation_input_tokens"`
	CacheRead   int64 `json:"cache_read_input_tokens"`
	Output      int64 `json:"output_tokens"`
}

func (u claudeUsage) in() int64 { return u.Input + u.CacheCreate + u.CacheRead }

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	Thinking  string          `json:"thinking"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type claudeEvent struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	ToolUseID string `json:"tool_use_id"`
	Model     string `json:"model"`
	Message   struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   *claudeUsage    `json:"usage"`
	} `json:"message"`
	NumTurns   int          `json:"num_turns"`
	Cost       float64      `json:"total_cost_usd"`
	DurationMS int64        `json:"duration_ms"`
	IsError    bool         `json:"is_error"`
	Result     string       `json:"result"`
	Usage      *claudeUsage `json:"usage"`
}

func blocks(raw json.RawMessage) []claudeBlock {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return []claudeBlock{{Type: "text", Text: s}}
	}
	var bs []claudeBlock
	json.Unmarshal(raw, &bs)
	return bs
}

func resultText(raw json.RawMessage) string {
	var parts []string
	for _, b := range blocks(raw) {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "":
		default:
			parts = append(parts, "["+b.Type+"]")
		}
	}
	return strings.Join(parts, "\n")
}

func parseClaudeTrace(t *Transcript, b []byte) {
	tools := map[string]*TraceTool{}
	usage := map[string]claudeUsage{}
	var order []string
	var finals []claudeEvent
	turn, last := 0, ""
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var ev claudeEvent
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "system":
			if ev.Subtype == "init" && ev.Model != "" {
				t.Model = ev.Model
			}
			if tool := tools[ev.ToolUseID]; ev.Subtype == "permission_denied" && tool != nil {
				tool.Denied = true
			}
		case "assistant":
			m := ev.Message
			if m.ID != last || m.ID == "" {
				turn++
				last = m.ID
			}
			if t.Model == "" {
				t.Model = m.Model
			}
			if m.Usage != nil {
				key := m.ID
				if key == "" {
					key = fmt.Sprintf("#%d", turn)
				}
				if _, ok := usage[key]; !ok {
					order = append(order, key)
				}
				usage[key] = *m.Usage
			}
			for _, bl := range blocks(m.Content) {
				switch bl.Type {
				case "text":
					if strings.TrimSpace(bl.Text) != "" {
						t.Events = append(t.Events, TraceEvent{Kind: "text", Turn: turn, Text: bl.Text})
					}
				case "thinking":
					if strings.TrimSpace(bl.Thinking) != "" {
						t.Events = append(t.Events, TraceEvent{Kind: "thinking", Turn: turn, Text: bl.Thinking})
					}
				case "tool_use":
					tool := &TraceTool{ID: bl.ID, Name: bl.Name, Input: bl.Input}
					tools[bl.ID] = tool
					t.Events = append(t.Events, TraceEvent{Kind: "tool", Turn: turn, Tool: tool})
				}
			}
		case "user":
			for _, bl := range blocks(ev.Message.Content) {
				switch bl.Type {
				case "tool_result":
					if tool := tools[bl.ToolUseID]; tool != nil {
						txt := resultText(bl.Content)
						setResult(tool, txt, false)
						tool.IsError, tool.Done = bl.IsError, true
						if bl.IsError && strings.Contains(txt, "denied by policy") {
							tool.Denied = true
						}
					}
				case "text":
					if strings.TrimSpace(bl.Text) != "" {
						t.Events = append(t.Events, TraceEvent{Kind: "user", Turn: turn, Text: bl.Text})
					}
				}
			}
		case "result":
			finals = append(finals, ev)
		}
	}
	t.Turns = turn
	for _, id := range order {
		t.InTok += usage[id].in()
		t.OutTok += usage[id].Output
	}
	if len(finals) == 0 {
		return
	}
	var turns int
	var in, out int64
	used := false
	for _, f := range finals {
		turns += f.NumTurns
		t.CostUSD += f.Cost
		t.DurationMS += f.DurationMS
		if f.IsError && !t.IsError {
			t.IsError, t.Subtype = true, f.Subtype
		}
		if f.Usage != nil {
			in, out, used = in+f.Usage.in(), out+f.Usage.Output, true
		}
	}
	end := finals[len(finals)-1]
	t.Turns, t.Final = max(t.Turns, turns), end.Result
	if !t.IsError {
		t.Subtype = end.Subtype
	}
	if used {
		t.InTok, t.OutTok = in, out
	}
}

func mcpShort(name string) string {
	if !strings.HasPrefix(name, "mcp__") {
		return ""
	}
	rest := strings.TrimPrefix(name, "mcp__")
	if i := strings.Index(rest, "__"); i >= 0 {
		return rest[i+2:]
	}
	return rest
}

func mergeBridge(t *Transcript, calls []ToolCall) {
	queue := map[string][]int{}
	for i, c := range calls {
		queue[c.Name] = append(queue[c.Name], i)
	}
	for _, ev := range t.Events {
		if ev.Tool == nil {
			continue
		}
		short := mcpShort(ev.Tool.Name)
		if short == "" {
			continue
		}
		key := short
		if len(queue[key]) == 0 {
			key = ev.Tool.Name
		}
		q := queue[key]
		if len(q) == 0 {
			continue
		}
		c := calls[q[0]]
		queue[key] = q[1:]
		tool := ev.Tool
		tool.Bridge, tool.ElapsedMS = true, c.ElapsedMS
		tool.IsError = tool.IsError || c.Error
		if !tool.Done && c.Result != "" {
			setResult(tool, c.Result, c.Truncated)
			tool.Done = true
		}
		t.Bridge++
	}
	var rest []int
	for _, q := range queue {
		rest = append(rest, q...)
	}
	sort.Ints(rest)
	for _, i := range rest {
		c := calls[i]
		tool := &TraceTool{ID: c.ID, Name: c.Name, Input: c.Args, IsError: c.Error, ElapsedMS: c.ElapsedMS, Done: c.Result != "", Bridge: true}
		setResult(tool, c.Result, c.Truncated)
		t.Events = append(t.Events, TraceEvent{Kind: "bridge", Turn: t.Turns, Tool: tool})
		t.Bridge++
	}
}

func xxd(b []byte) string {
	var out strings.Builder
	for off := 0; off < len(b); off += 16 {
		row := b[off:min(off+16, len(b))]
		fmt.Fprintf(&out, "%08x: ", off)
		for i := 0; i < 16; i += 2 {
			switch {
			case i+1 < len(row):
				fmt.Fprintf(&out, "%02x%02x ", row[i], row[i+1])
			case i < len(row):
				fmt.Fprintf(&out, "%02x   ", row[i])
			default:
				out.WriteString("     ")
			}
		}
		out.WriteString(" ")
		for _, c := range row {
			if c >= 32 && c < 127 {
				out.WriteByte(c)
			} else {
				out.WriteByte('.')
			}
		}
		out.WriteString("\n")
	}
	return out.String()
}

func binaryType(b []byte) string {
	size := fmt.Sprintf("%s bytes", commas(len(b)))
	switch {
	case bytes.HasPrefix(b, []byte("!<arch>\n")):
		var names []string
		var table string
		for off := 8; off+60 <= len(b); {
			h := b[off : off+60]
			name := strings.TrimRight(string(h[:16]), " ")
			n, _ := strconv.Atoi(strings.TrimSpace(string(h[48:58])))
			body := b[off+60 : min(off+60+n, len(b))]
			if strings.HasPrefix(name, "#1/") {
				k, _ := strconv.Atoi(name[3:])
				name = strings.TrimRight(string(body[:min(k, len(body))]), "\x00")
			}
			switch {
			case name == "/" || name == "//":
				table = "symbol table"
			case strings.HasPrefix(name, "__.SYMDEF"):
				table = name
			default:
				names = append(names, strings.TrimSuffix(name, "/"))
			}
			off += 60 + n + n%2
		}
		all := names
		if table != "" {
			all = append([]string{table}, names...)
		}
		return fmt.Sprintf("ar archive · %d members: %s · %s", len(all), strings.Join(all, ", "), size)
	case bytes.HasPrefix(b, []byte("\x7fELF")):
		bits := "32-bit"
		if len(b) > 4 && b[4] == 2 {
			bits = "64-bit"
		}
		return "ELF " + bits + " · " + size
	case bytes.HasPrefix(b, []byte("\x89PNG")):
		return "PNG image · " + size
	case bytes.HasPrefix(b, []byte("\x1f\x8b")):
		return "gzip data · " + size
	case bytes.HasPrefix(b, []byte("PK\x03\x04")):
		return "zip archive · " + size
	case bytes.HasPrefix(b, []byte{0xcf, 0xfa, 0xed, 0xfe}):
		return "Mach-O 64-bit · " + size
	}
	return "binary data · " + size
}

func commas(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func viewerRoutes(s *server, get func(string, func(*http.Request) (any, error))) {
	base := "/api/p/{p}/suites/{s}/experiments/{e}/runs/{id}/results/{vh}/{ch}/{rep}"
	s.mux.HandleFunc("GET "+base+"/raw/{kind}/{path...}", func(w http.ResponseWriter, r *http.Request) {
		_, st, _, atts, err := s.runResult(r)
		if err != nil {
			writeJSON(w, nil, err)
			return
		}
		defer st.db.Close()
		b, f, err := fileContent(st, atts[r.PathValue("kind")], r.PathValue("path"))
		if err == nil && (f == nil || (b == nil && f.Size > 0)) {
			err = fmt.Errorf("%s: %w", r.PathValue("path"), errNotFound)
		}
		if err != nil {
			writeJSON(w, nil, err)
			return
		}
		if f.Binary || isBinary(b) || r.URL.Query().Get("download") != "" {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(f.Path)))
		} else {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		}
		w.Write(b)
	})
	get(base, func(r *http.Request) (any, error) {
		e, st, res, atts, err := s.runResult(r)
		if err != nil {
			return nil, err
		}
		defer st.db.Close()
		return resultView(e, st, res, atts)
	})
	get(base+"/files/{kind}/{path...}", func(r *http.Request) (any, error) {
		_, st, _, atts, err := s.runResult(r)
		if err != nil {
			return nil, err
		}
		defer st.db.Close()
		return fileView(st, atts, r.PathValue("kind"), r.PathValue("path"))
	})
	get(base+"/diff", func(r *http.Request) (any, error) {
		_, st, _, atts, err := s.runResult(r)
		if err != nil {
			return nil, err
		}
		defer st.db.Close()
		return diffView(st, atts)
	})
	get(base+"/transcript", func(r *http.Request) (any, error) {
		_, st, res, atts, err := s.runResult(r)
		if err != nil {
			return nil, err
		}
		defer st.db.Close()
		return transcriptView(st, res, atts)
	})
}
