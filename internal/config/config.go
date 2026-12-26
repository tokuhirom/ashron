package config

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

const (
	// ProviderTypeOpenAICompat speaks the chat-completions API (the default).
	ProviderTypeOpenAICompat = "openai-compat"
	// ProviderTypeOpenAIResponses speaks the OpenAI Responses API, which recent
	// OpenAI models require for function tools.
	ProviderTypeOpenAIResponses = "openai-responses"
)

type Config struct {
	Default        DefaultConfig
	Providers      map[string]ProviderConfig
	Tools          ToolsConfig
	DefaultContext ContextConfig
	MCPServers     map[string]MCPServerConfig
	Debug          bool
}

type DefaultConfig struct {
	Provider string
	Model    string
}

type ProviderConfig struct {
	Type    string
	BaseURL string
	APIKey  string
	Timeout time.Duration
	Models  map[string]ModelConfig
}

type ModelConfig struct {
	Model             string
	Temperature       float32
	TopP              float32
	MinP              float32
	TopK              int
	FrequencyPenalty  float32
	PresencePenalty   float32
	Stop              []string
	ResponseFormat    string
	Seed              *int
	ParallelToolCalls *bool
	ReasoningEffort   string
	// MaxOutputTokens limits one response. 0 leaves it to the provider.
	MaxOutputTokens int
	// TextOnly is set for models that do not accept images.
	TextOnly bool
	Context  *ContextConfig
}

const (
	// SandboxAuto runs every command in the sandbox of the OS.
	SandboxAuto = "auto"
	// SandboxOff runs commands without a sandbox.
	SandboxOff = "off"
	// SandboxExternal runs commands directly, because Ashron as a whole already
	// runs in a sandbox, such as a Docker Sandbox or another VM.
	SandboxExternal = "external"
)

type ToolsConfig struct {
	AutoApproveTools    []string
	AutoApproveCommands []string
	// DenyTools and DenyCommands are refused, even in YOLO mode.
	DenyTools      []string
	DenyCommands   []string
	MaxOutputSize  int
	CommandTimeout time.Duration
	// NoSnapshots turns off the recording of file changes for /undo.
	NoSnapshots bool
	// Formatters run after a file was edited. The first match is used.
	Formatters []Formatter
	// WebSearch is nil if no search provider is configured.
	WebSearch *WebSearchConfig
	// SandboxMode is SandboxAuto, SandboxOff or SandboxExternal.
	SandboxMode string
	Yolo        bool
	MCPServers  map[string]MCPServerConfig
}

type ContextConfig struct {
	MaxMessages int
	// MaxTokens is the size of the context window to use, in tokens.
	MaxTokens       int
	CompactionRatio float32
	AutoCompact     bool
}

// MCPServerConfig describes one MCP server: either Command (stdio) or URL
// (streamable HTTP) is set.
type MCPServerConfig struct {
	Command        string
	URL            string
	Headers        map[string]string
	Args           []string
	Env            map[string]string
	WorkingDir     string
	StartupTimeout time.Duration
	CallTimeout    time.Duration
	OAuth          MCPOAuthConfig
}

// rawConfig mirrors Config but uses string for Duration fields to support YAML parsing.
type rawConfig struct {
	Default        rawDefaultConfig              `yaml:"default"`
	Providers      map[string]rawProviderConfig  `yaml:"providers"`
	Tools          rawToolsConfig                `yaml:"tools"`
	DefaultContext rawContextConfig              `yaml:"default_context"`
	MCPServers     map[string]rawMCPServerConfig `yaml:"mcp_servers"`
	Debug          bool                          `yaml:"debug"`
}

type rawDefaultConfig struct {
	Provider string `yaml:"provider"`
	Model    string `yaml:"model"`
}

type rawProviderConfig struct {
	Type    string                    `yaml:"type"`
	BaseURL string                    `yaml:"base_url"`
	APIKey  string                    `yaml:"api_key"`
	Timeout string                    `yaml:"timeout"`
	Models  map[string]rawModelConfig `yaml:"models"`
}

type rawModelConfig struct {
	Model             string                    `yaml:"model"`
	Temperature       float32                   `yaml:"temperature"`
	TopP              float32                   `yaml:"top_p"`
	MinP              float32                   `yaml:"min_p"`
	TopK              int                       `yaml:"top_k"`
	FrequencyPenalty  float32                   `yaml:"frequency_penalty"`
	PresencePenalty   float32                   `yaml:"presence_penalty"`
	Stop              []string                  `yaml:"stop"`
	ResponseFormat    string                    `yaml:"response_format"`
	Seed              *int                      `yaml:"seed"`
	ParallelToolCalls *bool                     `yaml:"parallel_tool_calls"`
	ReasoningEffort   string                    `yaml:"reasoning_effort"`
	MaxOutputTokens   int                       `yaml:"max_output_tokens"`
	Images            *bool                     `yaml:"images"`
	Context           *rawContextOverrideConfig `yaml:"context"`
}

type rawToolsConfig struct {
	AutoApproveTools    []string `yaml:"auto_approve_tools"`
	AutoApproveCommands []string `yaml:"auto_approve_commands"`
	DenyTools           []string `yaml:"deny_tools"`
	DenyCommands        []string `yaml:"deny_commands"`
	MaxOutputSize       int      `yaml:"max_output_size"`
	CommandTimeout      string   `yaml:"command_timeout"`
	SandboxMode         string   `yaml:"sandbox_mode"`

	Snapshots  *bool              `yaml:"snapshots"`
	Formatters rawFormatters      `yaml:"formatters"`
	WebSearch  rawWebSearchConfig `yaml:"web_search"`
}

type rawContextConfig struct {
	MaxMessages     int     `yaml:"max_messages"`
	MaxTokens       int     `yaml:"max_tokens"`
	CompactionRatio float32 `yaml:"compaction_ratio"`
	AutoCompact     *bool   `yaml:"auto_compact"`
}

type rawContextOverrideConfig struct {
	MaxMessages     *int     `yaml:"max_messages"`
	MaxTokens       *int     `yaml:"max_tokens"`
	CompactionRatio *float32 `yaml:"compaction_ratio"`
	AutoCompact     *bool    `yaml:"auto_compact"`
}

type rawMCPServerConfig struct {
	Command        string            `yaml:"command"`
	URL            string            `yaml:"url"`
	Headers        map[string]string `yaml:"headers"`
	Args           []string          `yaml:"args"`
	Env            map[string]string `yaml:"env"`
	WorkingDir     string            `yaml:"working_dir"`
	StartupTimeout string            `yaml:"startup_timeout"`
	CallTimeout    string            `yaml:"call_timeout"`
	OAuth          rawMCPOAuth       `yaml:"oauth"`
}

func Load() (*Config, error) {
	cfgPath := configFilePath()

	data, err := os.ReadFile(cfgPath)
	if err != nil {
		if os.IsNotExist(err) {
			if err := createDefaultConfig(cfgPath); err != nil {
				return nil, fmt.Errorf("failed to create default config: %w", err)
			}
			if os.Getenv("OPENAI_API_KEY") == "" {
				return nil, fmt.Errorf("created a default config at %s. Set OPENAI_API_KEY (or configure another provider there) and run again", cfgPath)
			}
			data, err = os.ReadFile(cfgPath)
		}
		if err != nil {
			return nil, fmt.Errorf("failed to read config file '%s': %w", cfgPath, err)
		}
	}

	var raw rawConfig
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("failed to parse config file '%s': %w", cfgPath, err)
	}

	applyDefaults(&raw)

	// OPENAI_API_KEY only ever goes to OpenAI: sending it to whichever provider
	// happens to be active would leak it to third parties.
	if apiKey := os.Getenv("OPENAI_API_KEY"); apiKey != "" {
		for name, prov := range raw.Providers {
			if prov.APIKey == "" && (name == "openai" || strings.HasPrefix(prov.BaseURL, "https://api.openai.com/")) {
				prov.APIKey = apiKey
				raw.Providers[name] = prov
			}
		}
	}

	return convertConfig(raw)
}

func configFilePath() string {
	return filepath.Join(xdgConfigDir(), "ashron", "ashron.yaml")
}

// xdgConfigDir returns $XDG_CONFIG_HOME if set, else $HOME/.config per XDG spec.
func xdgConfigDir() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.Getenv("HOME")
	}
	return filepath.Join(home, ".config")
}

// envRefPattern matches ${NAME}. A bare $NAME is left alone, because secrets may
// legitimately contain a dollar sign.
var envRefPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// expandEnv replaces ${NAME} references with environment variables, so that
// secrets do not have to be written into the config file.
func expandEnv(s string) string {
	return envRefPattern.ReplaceAllStringFunc(s, func(ref string) string {
		return os.Getenv(ref[2 : len(ref)-1])
	})
}

func expandEnvMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = expandEnv(v)
	}
	return out
}

func applyDefaults(raw *rawConfig) {
	if raw.Default.Provider == "" {
		raw.Default.Provider = "openai"
	}
	if raw.Default.Model == "" {
		raw.Default.Model = "gpt-6.2-sol"
		// Configs written before the default changed may rely on the old name.
		if _, ok := raw.Providers[raw.Default.Provider].Models["gpt4"]; ok {
			raw.Default.Model = "gpt4"
		}
	}
	if len(raw.Tools.AutoApproveTools) == 0 {
		raw.Tools.AutoApproveTools = []string{"read_file", "read_skill", "list_directory", "get_diagnostics"}
	}
	if raw.Tools.MaxOutputSize == 0 {
		raw.Tools.MaxOutputSize = 50000
	}
	if raw.Tools.CommandTimeout == "" {
		raw.Tools.CommandTimeout = "10m"
	}
	if raw.Tools.SandboxMode == "" {
		raw.Tools.SandboxMode = "auto"
	}
	if raw.DefaultContext.MaxMessages == 0 {
		raw.DefaultContext.MaxMessages = 500
	}
	if raw.DefaultContext.MaxTokens == 0 {
		raw.DefaultContext.MaxTokens = 65535
	}
	if raw.DefaultContext.CompactionRatio == 0 {
		raw.DefaultContext.CompactionRatio = 0.8
	}
}

func convertConfig(raw rawConfig) (*Config, error) {
	cmdTimeout, err := parseDuration(raw.Tools.CommandTimeout, 10*time.Minute)
	if err != nil {
		return nil, fmt.Errorf("invalid tools.command_timeout: %w", err)
	}
	mcpServers, err := convertMCPServers(raw.MCPServers)
	if err != nil {
		return nil, err
	}

	formatters, err := raw.Tools.Formatters.convert()
	if err != nil {
		return nil, err
	}
	webSearch, err := raw.Tools.WebSearch.convert()
	if err != nil {
		return nil, err
	}
	for _, rule := range raw.Tools.DenyCommands {
		// Unlike a broken approval rule, a broken deny rule would go unnoticed.
		if len(rule) > 2 && strings.HasPrefix(rule, "/") && strings.HasSuffix(rule, "/") {
			if _, err := regexp.Compile(rule[1 : len(rule)-1]); err != nil {
				return nil, fmt.Errorf("invalid tools.deny_commands: %w", err)
			}
		}
	}

	autoCompact := true
	if raw.DefaultContext.AutoCompact != nil {
		autoCompact = *raw.DefaultContext.AutoCompact
	}
	defaultContext := ContextConfig{
		MaxMessages:     raw.DefaultContext.MaxMessages,
		MaxTokens:       raw.DefaultContext.MaxTokens,
		CompactionRatio: raw.DefaultContext.CompactionRatio,
		AutoCompact:     autoCompact,
	}

	providers := make(map[string]ProviderConfig, len(raw.Providers))
	for name, rp := range raw.Providers {
		timeout, err := parseDuration(rp.Timeout, 5*time.Minute)
		if err != nil {
			return nil, fmt.Errorf("invalid providers.%s.timeout: %w", name, err)
		}
		models := make(map[string]ModelConfig, len(rp.Models))
		for mname, rm := range rp.Models {
			modelCfg := ModelConfig{
				Model:             rm.Model,
				Temperature:       rm.Temperature,
				TopP:              rm.TopP,
				MinP:              rm.MinP,
				TopK:              rm.TopK,
				FrequencyPenalty:  rm.FrequencyPenalty,
				PresencePenalty:   rm.PresencePenalty,
				Stop:              rm.Stop,
				ResponseFormat:    rm.ResponseFormat,
				Seed:              rm.Seed,
				ParallelToolCalls: rm.ParallelToolCalls,
				ReasoningEffort:   rm.ReasoningEffort,
				MaxOutputTokens:   rm.MaxOutputTokens,
				TextOnly:          rm.Images != nil && !*rm.Images,
			}
			if rm.Context != nil {
				ctx := mergeContext(defaultContext, rm.Context)
				modelCfg.Context = &ctx
			}
			models[mname] = modelCfg
		}
		switch rp.Type {
		case "", ProviderTypeOpenAICompat, ProviderTypeOpenAIResponses:
		default:
			return nil, fmt.Errorf("invalid providers.%s.type %q: use %q or %q", name, rp.Type, ProviderTypeOpenAICompat, ProviderTypeOpenAIResponses)
		}
		providers[name] = ProviderConfig{
			Type:    rp.Type,
			BaseURL: rp.BaseURL,
			APIKey:  expandEnv(rp.APIKey),
			Timeout: timeout,
			Models:  models,
		}
	}

	return &Config{
		Default:   DefaultConfig{Provider: raw.Default.Provider, Model: raw.Default.Model},
		Providers: providers,
		Tools: ToolsConfig{
			AutoApproveTools:    raw.Tools.AutoApproveTools,
			AutoApproveCommands: raw.Tools.AutoApproveCommands,
			DenyTools:           raw.Tools.DenyTools,
			DenyCommands:        raw.Tools.DenyCommands,
			NoSnapshots:         raw.Tools.Snapshots != nil && !*raw.Tools.Snapshots,
			Formatters:          formatters,
			WebSearch:           webSearch,
			MaxOutputSize:       raw.Tools.MaxOutputSize,
			CommandTimeout:      cmdTimeout,
			SandboxMode:         raw.Tools.SandboxMode,
			MCPServers:          mcpServers,
		},
		DefaultContext: defaultContext,
		MCPServers:     mcpServers,
		Debug:          raw.Debug,
	}, nil
}

func convertMCPServers(raw map[string]rawMCPServerConfig) (map[string]MCPServerConfig, error) {
	out := make(map[string]MCPServerConfig, len(raw))
	for name, cfg := range raw {
		if (strings.TrimSpace(cfg.Command) == "") == (strings.TrimSpace(cfg.URL) == "") {
			return nil, fmt.Errorf("mcp_servers.%s: exactly one of command or url is required", name)
		}
		startupTimeout, err := parseDuration(cfg.StartupTimeout, 30*time.Second)
		if err != nil {
			return nil, fmt.Errorf("invalid mcp_servers.%s.startup_timeout: %w", name, err)
		}
		callTimeout, err := parseDuration(cfg.CallTimeout, 2*time.Minute)
		if err != nil {
			return nil, fmt.Errorf("invalid mcp_servers.%s.call_timeout: %w", name, err)
		}
		oauth, err := cfg.OAuth.convert(cfg)
		if err != nil {
			return nil, fmt.Errorf("invalid mcp_servers.%s.oauth: %w", name, err)
		}
		out[name] = MCPServerConfig{
			Command:        cfg.Command,
			Args:           append([]string(nil), cfg.Args...),
			Env:            expandEnvMap(cfg.Env),
			URL:            expandEnv(cfg.URL),
			Headers:        expandEnvMap(cfg.Headers),
			WorkingDir:     cfg.WorkingDir,
			StartupTimeout: startupTimeout,
			CallTimeout:    callTimeout,
			OAuth:          oauth,
		}
	}
	return out, nil
}

func mergeContext(base ContextConfig, override *rawContextOverrideConfig) ContextConfig {
	cfg := base
	if override.MaxMessages != nil {
		cfg.MaxMessages = *override.MaxMessages
	}
	if override.MaxTokens != nil {
		cfg.MaxTokens = *override.MaxTokens
	}
	if override.CompactionRatio != nil {
		cfg.CompactionRatio = *override.CompactionRatio
	}
	if override.AutoCompact != nil {
		cfg.AutoCompact = *override.AutoCompact
	}
	return cfg
}

func parseDuration(s string, defaultVal time.Duration) (time.Duration, error) {
	if s == "" {
		return defaultVal, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, err
	}
	return d, nil
}

// ActiveProvider returns the name and config of the currently active provider.
func (c *Config) ActiveProvider() (string, *ProviderConfig, error) {
	name := c.Default.Provider
	p, ok := c.Providers[name]
	if !ok {
		return "", nil, fmt.Errorf("provider %q not found in config", name)
	}
	return name, &p, nil
}

// ActiveModel returns the name and config of the currently active model.
func (c *Config) ActiveModel() (string, *ModelConfig, error) {
	_, provider, err := c.ActiveProvider()
	if err != nil {
		return "", nil, err
	}
	name := c.Default.Model
	m, ok := provider.Models[name]
	if !ok {
		return "", nil, fmt.Errorf("model %q not found in provider %q", name, c.Default.Provider)
	}
	return name, &m, nil
}

// ActiveContext returns context settings for the active model.
func (c *Config) ActiveContext() (*ContextConfig, error) {
	_, model, err := c.ActiveModel()
	if err != nil {
		return nil, err
	}
	if model.Context != nil {
		return model.Context, nil
	}
	return &c.DefaultContext, nil
}

// FindModel searches all providers for a model by name.
func (c *Config) FindModel(modelName string) (string, *ProviderConfig, *ModelConfig, error) {
	names := make([]string, 0, len(c.Providers))
	for name := range c.Providers {
		names = append(names, name)
	}
	sort.Strings(names)
	// Prefer the active provider when several define the same model name.
	names = append([]string{c.Default.Provider}, names...)
	for _, provName := range names {
		prov := c.Providers[provName]
		if m, ok := prov.Models[modelName]; ok {
			p := prov
			mc := m
			return provName, &p, &mc, nil
		}
	}
	return "", nil, nil, fmt.Errorf("model %q not found in any provider", modelName)
}

// AllModelNames returns all model names across all providers, with their provider name.
func (c *Config) AllModelNames() []struct{ Provider, Model string } {
	var names []struct{ Provider, Model string }
	for provName, prov := range c.Providers {
		for modelName := range prov.Models {
			names = append(names, struct{ Provider, Model string }{provName, modelName})
		}
	}
	return names
}

func (c *Config) Validate() error {
	if len(c.Providers) == 0 {
		return &ConfigError{"no providers configured"}
	}
	_, _, err := c.ActiveProvider()
	if err != nil {
		return err
	}
	_, _, err = c.ActiveModel()
	return err
}

var ErrMissingAPIKey = &ConfigError{"API key is required"}

type ConfigError struct {
	Message string
}

func (e *ConfigError) Error() string {
	return e.Message
}

func createDefaultConfig(cfgPath string) error {
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0755); err != nil {
		return fmt.Errorf("failed to create config directory: %w", err)
	}

	defaultConfig := `# Ashron Configuration File

# Active provider and model
default:
  provider: openai
  model: gpt-6.2-sol

# Provider definitions
#   type: openai-responses  OpenAI itself (/v1/responses)
#   type: openai-compat     any server with an OpenAI-compatible /chat/completions
providers:
  openai:
    type: openai-responses
    base_url: https://api.openai.com/v1
    # The OPENAI_API_KEY environment variable is used when api_key is not set.
    # api_key: ${MY_OPENAI_KEY}
    timeout: 5m
    models:
      gpt-6.2-sol:
        model: gpt-6.2-sol
        context:
          max_tokens: 200000
  # local:
  #   type: openai-compat
  #   base_url: http://localhost:11434/v1
  #   models:
  #     qwen3:
  #       model: qwen3:1.7b
  #       context:
  #         max_tokens: 32768

# Tools Configuration
tools:
  # Searching (find_files, grep_files) follows read_file.
  auto_approve_tools:
    - read_file
    - read_skill
    - list_directory
    - get_diagnostics
  auto_approve_commands:
    - /^git (status|diff|log|show)( .*)?$/
  max_output_size: 50000
  command_timeout: 10m
  sandbox_mode: auto # auto, off or external (Ashron itself runs in a VM or container)

# Default Context Management
default_context:
  max_messages: 500
  # Context window to use, in tokens. Match this to your model.
  max_tokens: 65535
  compaction_ratio: 0.8
  auto_compact: true

# MCP servers. Their tools are offered to the model as mcp__<server>__<tool>.
# mcp_servers:
#   filesystem:
#     command: npx
#     args: ["-y", "@modelcontextprotocol/server-filesystem", "."]
#   remote:
#     url: https://example.com/mcp
#     headers:
#       Authorization: Bearer ${EXAMPLE_TOKEN}
#   with_login: # log in with: ashron --mcp-login with_login
#     url: https://mcp.example.com/mcp

# Enable debug logging (writes logs under $XDG_DATA_HOME/ashron/logs)
debug: false
`

	if err := os.WriteFile(cfgPath, []byte(defaultConfig), 0600); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}

	return nil
}
