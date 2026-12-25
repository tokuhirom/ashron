package config

import (
	"testing"

	"go.yaml.in/yaml/v3"
)

func toolsConfig(t *testing.T, text string) (*Config, error) {
	t.Helper()
	for _, env := range []string{"EXA_API_KEY", "BRAVE_API_KEY"} {
		t.Setenv(env, "")
	}
	t.Setenv("TAVILY_API_KEY", "from-env")
	var raw rawConfig
	if err := yaml.Unmarshal([]byte(text), &raw); err != nil {
		t.Fatal(err)
	}
	applyDefaults(&raw)
	return convertConfig(raw)
}

func TestFormatters(t *testing.T) {
	names := func(text string) []string {
		cfg, err := toolsConfig(t, text)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, f := range cfg.Tools.Formatters {
			out = append(out, f.Name)
		}
		return out
	}
	if got := names("tools: {}"); len(got) != 0 {
		t.Errorf("formatters are off by default, got %v", got)
	}
	if got := names("tools: {formatters: true}"); len(got) != len(builtinFormatters) {
		t.Errorf("got %v", got)
	}
	got := names("tools: {formatters: {mine: {command: [x, $FILE], extensions: [.x]}, gofmt: {disabled: true}}}")
	if len(got) != len(builtinFormatters) || got[0] != "mine" || got[1] == "gofmt" {
		t.Errorf("got %v", got)
	}
	if _, err := toolsConfig(t, "tools: {formatters: {mine: {command: [x]}}}"); err == nil {
		t.Error("extensions are required")
	}
}

func TestWebSearchConfig(t *testing.T) {
	cfg, err := toolsConfig(t, "tools: {}")
	if err != nil || cfg.Tools.WebSearch == nil || cfg.Tools.WebSearch.Provider != "tavily" || cfg.Tools.WebSearch.APIKey != "from-env" {
		t.Errorf("from the environment: %+v, %v", cfg.Tools.WebSearch, err)
	}
	if cfg, err := toolsConfig(t, "tools: {web_search: {provider: 'off'}}"); err != nil || cfg.Tools.WebSearch != nil {
		t.Errorf("off: %+v, %v", cfg.Tools.WebSearch, err)
	}
	for _, bad := range []string{"{provider: exa}", "{provider: searxng}", "{provider: other}"} {
		if _, err := toolsConfig(t, "tools: {web_search: "+bad+"}"); err == nil {
			t.Errorf("%s must be refused", bad)
		}
	}
	if _, err := toolsConfig(t, "tools: {deny_commands: ['/(/']}"); err == nil {
		t.Error("a broken deny rule must be reported")
	}
}
