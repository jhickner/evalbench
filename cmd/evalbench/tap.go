package main

import (
	"bufio"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const tapMsgCap = 256 << 10

type tapLine struct {
	T   float64         `json:"t"`
	Dir string          `json:"dir"`
	Msg json.RawMessage `json:"msg"`
}

func runTap(args []string) error {
	var logPath, errPath string
	for len(args) > 0 && args[0] != "--" {
		if len(args) < 2 {
			return fmt.Errorf("usage: evalbench mcp-tap -log FILE [-stderr FILE] -- COMMAND...")
		}
		switch args[0] {
		case "-log":
			logPath = args[1]
		case "-stderr":
			errPath = args[1]
		default:
			return fmt.Errorf("mcp-tap: unknown flag %s", args[0])
		}
		args = args[2:]
	}
	if len(args) < 2 || logPath == "" {
		return fmt.Errorf("usage: evalbench mcp-tap -log FILE [-stderr FILE] -- COMMAND...")
	}
	args = args[1:]
	logf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	defer logf.Close()
	cmd := command(args...)
	cmd.Stderr = os.Stderr
	if errPath != "" {
		ef, err := os.OpenFile(errPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return err
		}
		defer ef.Close()
		cmd.Stderr = ef
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var mu sync.Mutex
	record := func(dir string, line []byte) {
		msg := strings.TrimRight(string(line), "\r\n")
		if len(msg) > tapMsgCap {
			msg = msg[:tapMsgCap]
		}
		raw := json.RawMessage(msg)
		if !json.Valid(raw) {
			raw, _ = json.Marshal(msg)
		}
		b, _ := json.Marshal(tapLine{T: float64(time.Now().UnixMicro()) / 1e6, Dir: dir, Msg: raw})
		mu.Lock()
		logf.Write(append(b, '\n'))
		mu.Unlock()
	}
	pump := func(dir string, r io.Reader, w io.Writer, done func()) {
		br := bufio.NewReader(r)
		for {
			line, err := br.ReadBytes('\n')
			if len(line) > 0 {
				record(dir, line)
				if _, werr := w.Write(line); werr != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		done()
	}
	go pump("in", os.Stdin, in, func() { in.Close() })
	outDone := make(chan struct{})
	go pump("out", out, os.Stdout, func() { close(outDone) })
	<-outDone
	return cmd.Wait()
}

type tapCall struct {
	call ToolCall
	t0   float64
}

func tapID(m map[string]json.RawMessage) string {
	return string(m["id"])
}

func readTapLogs(paths []string) (calls []ToolCall, tools map[string][]string) {
	tools = map[string][]string{}
	var all []tapCall
	for _, p := range paths {
		name := strings.TrimSuffix(strings.TrimPrefix(p[strings.LastIndex(p, "/")+1:], "mcp-"), ".jsonl")
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		pending := map[string]int{}
		methods := map[string]string{}
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 1<<20), 4*tapMsgCap)
		for sc.Scan() {
			var l tapLine
			if json.Unmarshal(sc.Bytes(), &l) != nil {
				continue
			}
			var m map[string]json.RawMessage
			if json.Unmarshal(l.Msg, &m) != nil {
				continue
			}
			id := tapID(m)
			var method string
			json.Unmarshal(m["method"], &method)
			if l.Dir == "in" {
				if id == "" || method == "" {
					continue
				}
				methods[id] = method
				if method == "tools/call" {
					var p struct {
						Name      string          `json:"name"`
						Arguments json.RawMessage `json:"arguments"`
					}
					json.Unmarshal(m["params"], &p)
					args := p.Arguments
					if len(args) == 0 {
						args = json.RawMessage("{}")
					}
					pending[id] = len(all)
					all = append(all, tapCall{call: ToolCall{ID: fmt.Sprint(len(all)), Name: p.Name, Args: args}, t0: l.T})
				}
				continue
			}
			if method != "" || id == "" {
				continue
			}
			switch methods[id] {
			case "tools/list":
				var r struct {
					Tools []struct {
						Name string `json:"name"`
					} `json:"tools"`
				}
				json.Unmarshal(m["result"], &r)
				var names []string
				for _, t := range r.Tools {
					names = append(names, t.Name)
				}
				sort.Strings(names)
				tools[name] = names
			case "tools/call":
				i, ok := pending[id]
				if !ok {
					continue
				}
				delete(pending, id)
				c := &all[i].call
				c.ElapsedMS = int64((l.T - all[i].t0) * 1000)
				c.Result, c.Truncated, c.Error = tapResult(m)
			}
			delete(methods, id)
		}
		f.Close()
	}
	slices.SortStableFunc(all, func(a, b tapCall) int {
		switch {
		case a.t0 < b.t0:
			return -1
		case a.t0 > b.t0:
			return 1
		}
		return 0
	})
	for i, c := range all {
		c.call.ID = fmt.Sprint(i)
		calls = append(calls, c.call)
	}
	return calls, tools
}

const tapResultCap = 8192

func tapResult(m map[string]json.RawMessage) (string, bool, bool) {
	var text string
	isErr := false
	if e, ok := m["error"]; ok && string(e) != "null" {
		var er struct {
			Message string `json:"message"`
		}
		json.Unmarshal(e, &er)
		text, isErr = cmp.Or(er.Message, string(e)), true
	} else {
		var r struct {
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
			Structured json.RawMessage `json:"structuredContent"`
			IsError    bool            `json:"isError"`
		}
		json.Unmarshal(m["result"], &r)
		var parts []string
		for _, c := range r.Content {
			if c.Type == "text" {
				parts = append(parts, c.Text)
			} else {
				parts = append(parts, "["+c.Type+"]")
			}
		}
		if len(parts) == 0 && len(r.Structured) > 0 {
			parts = append(parts, string(r.Structured))
		}
		text, isErr = strings.Join(parts, "\n"), r.IsError
	}
	if len(text) > tapResultCap {
		return text[:tapResultCap], true, isErr
	}
	return text, false, isErr
}
