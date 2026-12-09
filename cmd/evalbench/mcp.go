package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Tools are exposed to the model as "<server>__<tool>".
const toolSep = "__"

type Hub struct {
	sessions map[string]*mcp.ClientSession
	tools    map[string][]ToolDef
}

func connectHub(ctx context.Context, dir string, servers map[string]MCPServer, need []string) (*Hub, error) {
	h := &Hub{sessions: map[string]*mcp.ClientSession{}, tools: map[string][]ToolDef{}}
	client := mcp.NewClient(&mcp.Implementation{Name: "evalbench", Version: "0.1"}, nil)
	for _, name := range need {
		if _, done := h.sessions[name]; done {
			continue
		}
		srv := servers[name]
		var t mcp.Transport
		switch {
		case len(srv.Command) > 0:
			cmd := command(srv.Command...)
			cmd.Dir = dir
			cmd.Stderr = os.Stderr
			t = &mcp.CommandTransport{Command: cmd}
		case srv.URL != "":
			t = &mcp.StreamableClientTransport{Endpoint: srv.URL}
		default:
			return nil, fmt.Errorf("mcp %s: needs command or url", name)
		}
		s, err := client.Connect(ctx, t, nil)
		if err != nil {
			h.Close()
			return nil, fmt.Errorf("mcp %s: %w", name, err)
		}
		h.sessions[name] = s
		lt, err := s.ListTools(ctx, nil)
		if err != nil {
			h.Close()
			return nil, fmt.Errorf("mcp %s list tools: %w", name, err)
		}
		for _, tool := range lt.Tools {
			schema, _ := tool.InputSchema.(map[string]any)
			h.tools[name] = append(h.tools[name], ToolDef{Name: name + toolSep + tool.Name, Description: tool.Description, Schema: schema})
		}
	}
	return h, nil
}

// resolveCmd maps "evalbench" to this binary so stub servers work without installing.
func resolveCmd(c string) string {
	if c == "evalbench" {
		if exe, err := os.Executable(); err == nil {
			return exe
		}
	}
	return c
}

func (h *Hub) Tools(servers []string) []ToolDef {
	var out []ToolDef
	for _, s := range servers {
		out = append(out, h.tools[s]...)
	}
	return out
}

func (h *Hub) Call(ctx context.Context, c ToolCall) ToolResult {
	server, tool, ok := strings.Cut(c.Name, toolSep)
	s := h.sessions[server]
	if !ok || s == nil {
		return ToolResult{ID: c.ID, Text: "unknown tool " + c.Name, IsError: true}
	}
	var args map[string]any
	if err := json.Unmarshal(c.Args, &args); err != nil {
		return ToolResult{ID: c.ID, Text: "invalid JSON arguments: " + err.Error(), IsError: true}
	}
	res, err := s.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		return ToolResult{ID: c.ID, Text: err.Error(), IsError: true}
	}
	var sb strings.Builder
	for _, ct := range res.Content {
		if tc, ok := ct.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	if sb.Len() == 0 && res.StructuredContent != nil {
		b, _ := json.Marshal(res.StructuredContent)
		sb.Write(b)
	}
	return ToolResult{ID: c.ID, Text: sb.String(), IsError: res.IsError}
}

func (h *Hub) Close() {
	for _, s := range h.sessions {
		s.Close()
	}
}

// Stub MCP server: canned responses from a YAML fixture.

type StubFixture struct {
	Name  string `yaml:"name"`
	Tools []struct {
		Name        string         `yaml:"name"`
		Description string         `yaml:"description"`
		InputSchema map[string]any `yaml:"input_schema"`
		Responses   []struct {
			Match  map[string]string `yaml:"match"`
			Result string            `yaml:"result"`
			Error  bool              `yaml:"error"`
		} `yaml:"responses"`
		Default string `yaml:"default"`
	} `yaml:"tools"`
}

// stubMatch: every match key must be a case-insensitive substring of the stringified argument.
func stubMatch(match map[string]string, args map[string]any) bool {
	for k, want := range match {
		got, ok := args[k]
		if !ok {
			return false
		}
		s, isStr := got.(string)
		if !isStr {
			b, _ := json.Marshal(got)
			s = string(b)
		}
		if !strings.Contains(strings.ToLower(s), strings.ToLower(want)) {
			return false
		}
	}
	return true
}

func runStub(path string) error {
	var f StubFixture
	if err := loadYAML(path, &f); err != nil {
		return err
	}
	if f.Name == "" {
		f.Name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	dir := filepath.Dir(path)
	srv := mcp.NewServer(&mcp.Implementation{Name: f.Name, Version: "stub"}, nil)
	for _, t := range f.Tools {
		schema := t.InputSchema
		if schema == nil {
			schema = map[string]any{"type": "object"}
		}
		srv.AddTool(&mcp.Tool{Name: t.Name, Description: t.Description, InputSchema: schema},
			func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
				var args map[string]any
				json.Unmarshal(req.Params.Arguments, &args)
				text, isErr := t.Default, false
				for _, r := range t.Responses {
					if stubMatch(r.Match, args) {
						text, isErr = r.Result, r.Error
						break
					}
				}
				text, err := loadRef(dir, text)
				if err != nil {
					return nil, err
				}
				return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}, IsError: isErr}, nil
			})
	}
	return srv.Run(context.Background(), &mcp.StdioTransport{})
}
