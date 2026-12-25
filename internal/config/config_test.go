package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func TestActiveContextUsesDefaultWhenModelOverrideMissing(t *testing.T) {
	cfg := &Config{
		Default: DefaultConfig{Provider: "openai", Model: "gpt4"},
		Providers: map[string]ProviderConfig{
			"openai": {
				Models: map[string]ModelConfig{
					"gpt4": {Model: "gpt-4.1", Temperature: 0.7},
				},
			},
		},
		DefaultContext: ContextConfig{
			MaxMessages:     50,
			MaxTokens:       65535,
			CompactionRatio: 0.5,
			AutoCompact:     true,
		},
	}

	ctx, err := cfg.ActiveContext()
	if err != nil {
		t.Fatalf("ActiveContext returned error: %v", err)
	}
	if *ctx != cfg.DefaultContext {
		t.Fatalf("unexpected context: got %+v want %+v", *ctx, cfg.DefaultContext)
	}
}

func TestConvertConfigMergesModelContextOverride(t *testing.T) {
	maxTokens := 32768
	autoCompact := false

	cfg, err := convertConfig(rawConfig{
		Default: rawDefaultConfig{Provider: "openai", Model: "gpt4"},
		Providers: map[string]rawProviderConfig{
			"openai": {
				Type:    "openai-compat",
				BaseURL: "https://api.openai.com/v1",
				Timeout: "5m",
				Models: map[string]rawModelConfig{
					"gpt4": {
						Model:       "gpt-4.1",
						Temperature: 0.7,
						Context: &rawContextOverrideConfig{
							MaxTokens:   &maxTokens,
							AutoCompact: &autoCompact,
						},
					},
				},
			},
		},
		Tools: rawToolsConfig{
			CommandTimeout: "10m",
			SandboxMode:    "auto",
		},
		DefaultContext: rawContextConfig{
			MaxMessages:     50,
			MaxTokens:       65535,
			CompactionRatio: 0.5,
		},
	})
	if err != nil {
		t.Fatalf("convertConfig returned error: %v", err)
	}

	if cfg.DefaultContext.MaxTokens != 65535 {
		t.Fatalf("default context should be unchanged, got %d", cfg.DefaultContext.MaxTokens)
	}
	if cfg.DefaultContext.AutoCompact != true {
		t.Fatalf("default auto_compact should default to true")
	}

	_, model, err := cfg.ActiveModel()
	if err != nil {
		t.Fatalf("ActiveModel returned error: %v", err)
	}
	if model.Context == nil {
		t.Fatalf("expected model context override to be present")
	}
	if model.Context.MaxMessages != 50 {
		t.Fatalf("max_messages should inherit default, got %d", model.Context.MaxMessages)
	}
	if model.Context.MaxTokens != 32768 {
		t.Fatalf("max_tokens override not applied, got %d", model.Context.MaxTokens)
	}
	if model.Context.CompactionRatio != 0.5 {
		t.Fatalf("compaction_ratio should inherit default, got %f", model.Context.CompactionRatio)
	}
	if model.Context.AutoCompact != false {
		t.Fatalf("auto_compact override not applied, got %v", model.Context.AutoCompact)
	}

	activeCtx, err := cfg.ActiveContext()
	if err != nil {
		t.Fatalf("ActiveContext returned error: %v", err)
	}
	if activeCtx.MaxTokens != 32768 {
		t.Fatalf("active context should use model override, got %d", activeCtx.MaxTokens)
	}
}

func TestConvertConfigParsesMCPServers(t *testing.T) {
	cfg, err := convertConfig(rawConfig{
		Default: rawDefaultConfig{Provider: "openai", Model: "gpt4"},
		Providers: map[string]rawProviderConfig{
			"openai": {
				Type:    "openai-compat",
				BaseURL: "https://api.openai.com/v1",
				Timeout: "5m",
				Models: map[string]rawModelConfig{
					"gpt4": {Model: "gpt-4.1"},
				},
			},
		},
		Tools: rawToolsConfig{CommandTimeout: "10m"},
		DefaultContext: rawContextConfig{
			MaxMessages:     50,
			MaxTokens:       65535,
			CompactionRatio: 0.5,
		},
		MCPServers: map[string]rawMCPServerConfig{
			"filesystem": {
				Command:        "npx",
				Args:           []string{"-y", "@modelcontextprotocol/server-filesystem", "."},
				Env:            map[string]string{"NODE_ENV": "production"},
				WorkingDir:     "/tmp",
				StartupTimeout: "2s",
				CallTimeout:    "7s",
			},
		},
	})
	if err != nil {
		t.Fatalf("convertConfig returned error: %v", err)
	}
	mcp, ok := cfg.MCPServers["filesystem"]
	if !ok {
		t.Fatalf("expected mcp server config to be present")
	}
	if mcp.Command != "npx" || len(mcp.Args) == 0 {
		t.Fatalf("unexpected mcp server command/args: %+v", mcp)
	}
	if mcp.StartupTimeout != 2*time.Second {
		t.Fatalf("unexpected startup timeout: %v", mcp.StartupTimeout)
	}
	if mcp.CallTimeout != 7*time.Second {
		t.Fatalf("unexpected call timeout: %v", mcp.CallTimeout)
	}
	if cfg.Tools.MCPServers["filesystem"].Command != "npx" {
		t.Fatalf("tools config should also include mcp servers")
	}
}

func loadString(t *testing.T, content string) (*Config, error) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.MkdirAll(filepath.Join(dir, "ashron"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ashron", "ashron.yaml"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return Load()
}

func TestOpenAIKeyIsOnlySentToOpenAI(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-env")
	t.Setenv("OTHER_KEY", "other")
	cfg, err := loadString(t, `
default: {provider: third, model: m}
providers:
  openai: {base_url: "https://api.openai.com/v1"}
  work: {base_url: "https://api.openai.com/v1", api_key: explicit}
  third: {base_url: "https://example.com/v1", models: {m: {model: m}}}
  env: {base_url: "https://example.com/v1", api_key: "${OTHER_KEY}"}
  dollar: {base_url: "https://example.com/v1", api_key: "a$b"}
`)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"openai": "sk-env", "work": "explicit", "third": "", "env": "other", "dollar": "a$b"} {
		if got := cfg.Providers[name].APIKey; got != want {
			t.Errorf("%s: key = %q, want %q", name, got, want)
		}
	}
}

func TestLoadRejectsMistakes(t *testing.T) {
	for name, content := range map[string]string{
		"provider type":       "providers: {p: {type: nope}}",
		"MCP without target":  "mcp_servers: {s: {args: [x]}}",
		"MCP with two":        "mcp_servers: {s: {command: x, url: 'http://x'}}",
		"MCP invalid timeout": "mcp_servers: {s: {command: x, call_timeout: soon}}",
		"OAuth for stdio":     "mcp_servers: {s: {command: x, oauth: {client_id: a}}}",
		"OAuth secret only":   "mcp_servers: {s: {url: 'http://x', oauth: {client_secret: a}}}",
		"OAuth invalid port":  "mcp_servers: {s: {url: 'http://x', oauth: {callback_port: 70000}}}",
	} {
		if _, err := loadString(t, content); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestMCPOAuth(t *testing.T) {
	t.Setenv("ASHRON_TEST_SECRET", "s3cret")
	cfg, err := loadString(t, `
mcp_servers:
  plain: {url: "http://x"}
  "off": {url: "http://x", oauth: false}
  app: {url: "http://x", oauth: {client_id: id, client_secret: "${ASHRON_TEST_SECRET}", scopes: [a, b], callback_port: 8765}}
`)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]MCPOAuthConfig{
		"plain": {},
		"off":   {Disabled: true},
		"app":   {ClientID: "id", ClientSecret: "s3cret", Scopes: []string{"a", "b"}, CallbackPort: 8765},
	} {
		if got := cfg.MCPServers[name].OAuth; !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
}

func TestDefaultConfigIsUsable(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("OPENAI_API_KEY", "sk-env")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := cfg.ActiveModel(); err != nil {
		t.Fatal(err)
	}
}
