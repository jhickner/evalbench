package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

const projectFile = "evalbench.yaml"

type ModelConfig struct {
	ID          string      `yaml:"id" json:"id"`
	Provider    string      `yaml:"provider" json:"provider"` // anthropic | bedrock | vertex | openai | openai-compatible | exec | http
	APIModel    string      `yaml:"api_model,omitempty" json:"api_model"`
	BaseURL     string      `yaml:"base_url,omitempty" json:"base_url"`
	APIKeyEnv   string      `yaml:"api_key_env,omitempty" json:"api_key_env"`
	Note        string      `yaml:"note,omitempty" json:"note"`
	Use         []string    `yaml:"use" json:"use"`          // subject, judge
	Price       [2]float64  `yaml:"price,flow" json:"price"` // USD per 1M input, output tokens
	CachePrice  *[2]float64 `yaml:"cache_price,flow,omitempty" json:"cache_price,omitempty"`
	Concurrency int         `yaml:"concurrency" json:"concurrency"`
	DelayMS     int         `yaml:"delay_ms,omitempty" json:"delay_ms,omitempty"` // minimum gap between calls
	Enabled     bool        `yaml:"enabled" json:"enabled"`
	Region      string      `yaml:"region,omitempty" json:"region,omitempty"`   // bedrock (else AWS config), vertex
	Project     string      `yaml:"project,omitempty" json:"project,omitempty"` // vertex: Google Cloud project id

	// exec: command run per case, relative to the project dir. JSON in on stdin, JSON or text out.
	Command []string `yaml:"command,omitempty,flow" json:"command,omitempty"`
	// http: request per case. Header values expand $ENV vars; body is a template with {{prompt}}, {{system}} and case vars.
	URL     string            `yaml:"url,omitempty" json:"url,omitempty"`
	Method  string            `yaml:"method,omitempty" json:"method,omitempty"`
	Headers map[string]string `yaml:"headers,omitempty" json:"headers,omitempty"`
	Body    string            `yaml:"body,omitempty" json:"body,omitempty"`
	// http: dotted paths into the response JSON; empty output means the whole body.
	Output    string   `yaml:"output,omitempty" json:"output,omitempty"`
	ToolCalls string   `yaml:"tool_calls,omitempty" json:"tool_calls,omitempty"`
	Usage     string   `yaml:"usage,omitempty" json:"usage,omitempty"`
	HashEnv   []string `yaml:"hash_env,omitempty,flow" json:"hash_env,omitempty"`

	dir string // project dir, for exec commands
}

type Work struct {
	Root    string   `yaml:"root,omitempty" json:"root,omitempty"`
	Keep    string   `yaml:"keep,omitempty" json:"keep,omitempty"`
	PassEnv []string `yaml:"pass_env,omitempty,flow" json:"pass_env,omitempty"`
}

type Defaults struct {
	Subject     string   `yaml:"subject" json:"subject"`
	Judge       string   `yaml:"judge" json:"judge"`
	Embedding   string   `yaml:"embedding,omitempty" json:"embedding"` // OpenAI-compatible model for the similar grader
	Repeats     int      `yaml:"repeats" json:"repeats"`
	Temperature *float64 `yaml:"temperature,omitempty" json:"temperature"`
}

type Project struct {
	Name     string               `yaml:"name,omitempty" json:"name"`
	Code     string               `yaml:"code,omitempty" json:"code"`
	Defaults Defaults             `yaml:"defaults" json:"defaults"`
	Models   []ModelConfig        `yaml:"models" json:"models"`
	MCP      map[string]MCPServer `yaml:"mcp,omitempty" json:"mcp"`
	Work     *Work                `yaml:"work,omitempty" json:"work,omitempty"`
	DB       string               `yaml:"db,omitempty" json:"db,omitempty"`

	path string
}

func (p *Project) dir() string { return filepath.Dir(p.path) }

func (p *Project) dbPath() string {
	if p.DB == "" {
		return filepath.Join(p.dir(), "evalbench.db")
	}
	return absPath(p.dir(), p.DB)
}

func defaultProject() *Project {
	both := []string{"subject", "judge"}
	return &Project{
		Defaults: Defaults{Subject: "claude-sonnet-5-5", Judge: "claude-haiku-4-5", Repeats: 3},
		Models: []ModelConfig{
			{ID: "claude-opus-5-5", Provider: "anthropic", Note: "Anthropic API · 1M context", Use: []string{"subject"}, Price: [2]float64{4, 20}, Concurrency: 8, Enabled: true},
			{ID: "claude-sonnet-5-5", Provider: "anthropic", Note: "Anthropic API · 1M context", Use: both, Price: [2]float64{2, 10}, Concurrency: 16, Enabled: true},
			{ID: "claude-haiku-4-5", Provider: "anthropic", Note: "Anthropic API · 200K context", Use: both, Price: [2]float64{1, 5}, Concurrency: 32, Enabled: true},
		},
	}
}

// findProject walks up from dir to the nearest evalbench.yaml; without one, built-in defaults are used
// and saving creates the file in dir.
func findProject(dir string) (*Project, error) {
	abs, _ := filepath.Abs(dir)
	for d := abs; ; d = filepath.Dir(d) {
		p := filepath.Join(d, projectFile)
		if _, err := os.Stat(p); err == nil {
			pr := &Project{}
			if err := loadYAML(p, pr); err != nil {
				return nil, err
			}
			pr.path = p
			return pr, pr.validate()
		}
		if filepath.Dir(d) == d {
			break
		}
	}
	pr := defaultProject()
	pr.path = filepath.Join(abs, projectFile)
	return pr, nil
}

func (p *Project) validate() error {
	seen := map[string]bool{}
	for i := range p.Models {
		m := &p.Models[i]
		if m.ID == "" {
			return fmt.Errorf("model %d: id is required", i+1)
		}
		if seen[m.ID] {
			return fmt.Errorf("duplicate model id %q", m.ID)
		}
		seen[m.ID] = true
		switch m.Provider {
		case "anthropic", "openai", "bedrock":
		case "vertex":
			if m.Region == "" || m.Project == "" {
				return fmt.Errorf("model %s: region and project are required for vertex", m.ID)
			}
		case "openai-compatible":
			if m.BaseURL == "" {
				return fmt.Errorf("model %s: base_url is required for openai-compatible", m.ID)
			}
		case "exec":
			if len(m.Command) == 0 {
				return fmt.Errorf("model %s: command is required for exec", m.ID)
			}
		case "http":
			if m.URL == "" {
				return fmt.Errorf("model %s: url is required for http", m.ID)
			}
		default:
			return fmt.Errorf("model %s: unknown provider %q", m.ID, m.Provider)
		}
		if m.Concurrency <= 0 {
			m.Concurrency = 8
		}
	}
	if p.Defaults.Repeats <= 0 {
		p.Defaults.Repeats = 1
	}
	if p.Work != nil && !slices.Contains([]string{"", "never", "failed", "always"}, p.Work.Keep) {
		return fmt.Errorf("work.keep: %q is not never, failed or always", p.Work.Keep)
	}
	for name, m := range p.MCP {
		if err := checkSlug(name); err != nil {
			return fmt.Errorf("MCP server: %w", err)
		}
		if (len(m.Command) == 0) == (m.URL == "") {
			return fmt.Errorf("MCP server %s: set exactly one of command or url", name)
		}
	}
	return nil
}

func (p *Project) save() error {
	if err := p.validate(); err != nil {
		return err
	}
	return saveYAML(p.path, p)
}

func (p *Project) find(id string) *ModelConfig {
	if i := slices.IndexFunc(p.Models, func(m ModelConfig) bool { return m.ID == id }); i >= 0 {
		p.Models[i].dir = p.dir()
		return &p.Models[i]
	}
	return nil
}

// model returns an enabled model by id.
func (p *Project) model(id string) (*ModelConfig, error) {
	m := p.find(id)
	if m == nil {
		return nil, fmt.Errorf("model %q is not in project settings (%s)", id, p.path)
	}
	if !m.Enabled {
		return nil, fmt.Errorf("model %q is disabled in project settings", id)
	}
	return m, nil
}

func (m *ModelConfig) keyEnv() string {
	if m.APIKeyEnv != "" {
		return m.APIKeyEnv
	}
	switch m.Provider {
	case "anthropic":
		return "ANTHROPIC_API_KEY"
	case "openai":
		return "OPENAI_API_KEY"
	}
	return ""
}

// KeyMissing reports a model that needs an API key env var that is unset.
func (m *ModelConfig) KeyMissing() bool {
	env := m.keyEnv()
	return env != "" && os.Getenv(env) == ""
}

func (m *ModelConfig) rates() [4]float64 {
	w, r := 1.25*m.Price[0], 0.1*m.Price[0]
	if m.CachePrice != nil {
		w, r = m.CachePrice[0], m.CachePrice[1]
	}
	return [4]float64{m.Price[0], w, r, m.Price[1]}
}

func (m *ModelConfig) cost(in, out int64) float64 {
	// ponytail: cache reads are billed at full input price, so cost is an upper bound when caching hits
	return (float64(in)*m.Price[0] + float64(out)*m.Price[1]) / 1e6
}
