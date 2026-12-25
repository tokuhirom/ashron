package config

import (
	"fmt"
	"os"
	"slices"
)

// WebSearchConfig selects the service behind the web_search tool.
type WebSearchConfig struct {
	Provider string // exa, tavily, brave or searxng
	APIKey   string
	BaseURL  string
}

type rawWebSearchConfig struct {
	Provider string `yaml:"provider"`
	APIKey   string `yaml:"api_key"`
	BaseURL  string `yaml:"base_url"`
}

// searchProviders lists the providers that need a key, in order of preference.
var searchProviders = []struct{ name, env, baseURL string }{
	{"exa", "EXA_API_KEY", "https://api.exa.ai"},
	{"tavily", "TAVILY_API_KEY", "https://api.tavily.com"},
	{"brave", "BRAVE_API_KEY", "https://api.search.brave.com"},
}

// convert returns nil if web search is off or no provider can be used. Without
// a configured provider, the first one with an API key in the environment is used.
func (raw rawWebSearchConfig) convert() (*WebSearchConfig, error) {
	switch raw.Provider {
	case "off":
		return nil, nil
	case "searxng":
		if raw.BaseURL == "" {
			return nil, fmt.Errorf("invalid tools.web_search: base_url is required for searxng")
		}
		return &WebSearchConfig{Provider: raw.Provider, APIKey: expandEnv(raw.APIKey), BaseURL: raw.BaseURL}, nil
	case "":
		for _, p := range searchProviders {
			if key := os.Getenv(p.env); key != "" {
				return &WebSearchConfig{Provider: p.name, APIKey: key, BaseURL: p.baseURL}, nil
			}
		}
		return nil, nil
	}

	i := slices.IndexFunc(searchProviders, func(p struct{ name, env, baseURL string }) bool { return p.name == raw.Provider })
	if i < 0 {
		return nil, fmt.Errorf("invalid tools.web_search.provider %q: use exa, tavily, brave, searxng or off", raw.Provider)
	}
	cfg := &WebSearchConfig{Provider: raw.Provider, APIKey: expandEnv(raw.APIKey), BaseURL: raw.BaseURL}
	if cfg.APIKey == "" {
		cfg.APIKey = os.Getenv(searchProviders[i].env)
	}
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("invalid tools.web_search: set api_key or %s", searchProviders[i].env)
	}
	if cfg.BaseURL == "" {
		cfg.BaseURL = searchProviders[i].baseURL
	}
	return cfg, nil
}
