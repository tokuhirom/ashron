package config

import (
	"errors"

	"go.yaml.in/yaml/v3"
)

// MCPOAuthConfig describes how to log in to a remote MCP server. The zero value
// is right for servers where clients can register themselves.
type MCPOAuthConfig struct {
	Disabled     bool
	ClientID     string
	ClientSecret string
	// Scopes replace the ones that the server asks for.
	Scopes []string
	// CallbackPort is the local port that the browser returns to, 0 for any.
	CallbackPort int
}

// rawMCPOAuth is either a boolean or a map of settings.
type rawMCPOAuth struct {
	set          bool
	disabled     bool
	ClientID     string   `yaml:"client_id"`
	ClientSecret string   `yaml:"client_secret"`
	Scopes       []string `yaml:"scopes"`
	CallbackPort int      `yaml:"callback_port"`
}

func (o *rawMCPOAuth) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		enabled := true
		if err := node.Decode(&enabled); err != nil {
			return err
		}
		o.set, o.disabled = true, !enabled
		return nil
	}
	type plain rawMCPOAuth
	if err := node.Decode((*plain)(o)); err != nil {
		return err
	}
	o.set = true
	return nil
}

func (o rawMCPOAuth) convert(server rawMCPServerConfig) (MCPOAuthConfig, error) {
	if o.set && !o.disabled && server.URL == "" {
		return MCPOAuthConfig{}, errors.New("only servers with a url can use OAuth")
	}
	if o.ClientSecret != "" && o.ClientID == "" {
		return MCPOAuthConfig{}, errors.New("client_secret needs a client_id")
	}
	if o.CallbackPort < 0 || o.CallbackPort > 65535 {
		return MCPOAuthConfig{}, errors.New("callback_port must be between 1 and 65535")
	}
	return MCPOAuthConfig{
		Disabled:     o.disabled,
		ClientID:     expandEnv(o.ClientID),
		ClientSecret: expandEnv(o.ClientSecret),
		Scopes:       o.Scopes,
		CallbackPort: o.CallbackPort,
	}, nil
}
