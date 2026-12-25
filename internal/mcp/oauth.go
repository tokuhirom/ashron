package mcp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"

	"github.com/tokuhirom/ashron/internal/config"
)

const (
	loginTimeout   = 5 * time.Minute
	refreshTimeout = 30 * time.Second
	callbackPath   = "/callback"
)

// authorizer adds the stored token to the requests to one server and refreshes
// it. It never starts a login by itself, because it runs in the background and
// in places without a user: it only remembers that one is needed.
type authorizer struct {
	name string
	cfg  config.MCPServerConfig
	file credentialFile

	refreshMu sync.Mutex

	loginMu sync.Mutex // held during a login

	mu     sync.Mutex
	needed *challenge         // set while a login is needed
	cancel context.CancelFunc // cancels the login in progress
}

var _ auth.OAuthHandler = (*authorizer)(nil)

// challenge is the answer with which the server asked for a login.
type challenge struct {
	header http.Header
	// scope says that the token is fine, but does not allow enough.
	scope bool
	token string // the rejected access token
}

// newAuthorizer returns nil for servers that do not use OAuth.
func newAuthorizer(name string, cfg config.MCPServerConfig) *authorizer {
	if cfg.URL == "" || cfg.OAuth.Disabled {
		return nil
	}
	for k := range cfg.Headers {
		if strings.EqualFold(k, "Authorization") {
			return nil
		}
	}
	return &authorizer{name: name, cfg: cfg, file: newCredentialFile(name, cfg.URL)}
}

// handler avoids an interface that holds a nil pointer.
func (a *authorizer) handler() auth.OAuthHandler {
	if a == nil {
		return nil
	}
	return a
}

// loginError describes the login that is needed, if any.
func (a *authorizer) loginError() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.needed == nil {
		return nil
	}
	reason := "login required"
	if a.needed.scope {
		reason = "the server asks for more permissions, log in again"
	}
	return fmt.Errorf("%s: /mcp login %s, or ashron --mcp-login %s", reason, a.name, a.name)
}

func (a *authorizer) setNeeded(c *challenge) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.needed = c
}

func (a *authorizer) cancelLogin() {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		a.cancel()
	}
}

// TokenSource implements auth.OAuthHandler.
func (a *authorizer) TokenSource(context.Context) (oauth2.TokenSource, error) {
	return a, nil
}

// Token implements oauth2.TokenSource. It returns nil without credentials; the
// server then answers with 401, unless it does not need any.
func (a *authorizer) Token() (*oauth2.Token, error) {
	c, err := a.file.load()
	if err != nil || c == nil {
		return nil, err
	}
	a.mu.Lock()
	if a.needed != nil && a.needed.token != c.Token.AccessToken {
		a.needed = nil // the user logged in with another instance
	}
	a.mu.Unlock()
	if c.Token.Valid() || c.Token.RefreshToken == "" {
		return c.Token, nil
	}
	return a.refresh(c.Token.AccessToken)
}

// refresh replaces the given access token. It returns nil if that takes a login.
func (a *authorizer) refresh(old string) (*oauth2.Token, error) {
	a.refreshMu.Lock()
	defer a.refreshMu.Unlock()

	client, err := httpClient(a.cfg)
	if err != nil {
		return nil, err
	}
	// The result must be saved even if the request that needs it is cancelled,
	// because the old refresh token may no longer work.
	ctx, cancel := context.WithTimeout(context.WithValue(context.Background(), oauth2.HTTPClient, client), refreshTimeout)
	defer cancel()
	unlock, err := a.file.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()

	c, err := a.file.load()
	if err != nil || c == nil {
		return nil, err
	}
	if c.Token.AccessToken != old && c.Token.Valid() {
		return c.Token, nil // refreshed by someone else in the meantime
	}
	if c.Token.RefreshToken == "" {
		return nil, nil
	}
	token, err := c.refresh(ctx)
	if err != nil {
		var retrieveErr *oauth2.RetrieveError
		if errors.As(err, &retrieveErr) && slices.Contains([]string{"invalid_grant", "invalid_client", "unauthorized_client"}, retrieveErr.ErrorCode) {
			slog.Info("MCP login has expired", slog.String("server", a.name), slog.String("error", retrieveErr.ErrorCode))
			return nil, nil
		}
		return nil, fmt.Errorf("refresh the login: %w", err)
	}
	c.Token = token
	if err := a.file.save(c); err != nil {
		slog.Error("Failed to save the refreshed MCP login", slog.String("server", a.name), slog.Any("error", err))
	}
	return token, nil
}

// Authorize implements auth.OAuthHandler. It is called when the server rejects
// a request, and returns nil if the request should be tried once more.
func (a *authorizer) Authorize(_ context.Context, req *http.Request, resp *http.Response) error {
	drain(resp)
	used, hasToken := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
	c := &challenge{header: resp.Header, scope: isInsufficientScope(resp), token: used}
	if resp.StatusCode == http.StatusForbidden && !c.scope {
		return nil // not about the login; the second answer is reported
	}
	if hasToken && !c.scope {
		token, err := a.refresh(used)
		if err != nil {
			return err
		}
		if token != nil {
			return nil
		}
	}
	a.setNeeded(c)
	return a.loginError()
}

func isInsufficientScope(resp *http.Response) bool {
	if resp.StatusCode != http.StatusForbidden {
		return false
	}
	challenges, err := oauthex.ParseWWWAuthenticate(resp.Header.Values("WWW-Authenticate"))
	return err == nil && slices.ContainsFunc(challenges, func(c oauthex.Challenge) bool {
		return c.Scheme == "bearer" && c.Params["error"] == "insufficient_scope"
	})
}

func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
}

// probe finds out how the server asks for a login.
type probe struct{ challenge *challenge }

func (p *probe) TokenSource(context.Context) (oauth2.TokenSource, error) { return nil, nil }

func (p *probe) Authorize(_ context.Context, _ *http.Request, resp *http.Response) error {
	drain(resp)
	p.challenge = &challenge{header: resp.Header}
	return errors.New("login required")
}

func (m *Manager) oauthServer(name string) (*server, error) {
	for _, s := range m.servers {
		if s.name != name {
			continue
		}
		if s.auth == nil {
			return nil, fmt.Errorf("MCP server %s does not use OAuth", name)
		}
		return s, nil
	}
	return nil, fmt.Errorf("no MCP server named %q is configured", name)
}

// Login lets the user log in to a server and connects to it. It calls showURL
// with the page to open in the browser, and waits until the browser returns. A
// login to the same server that is still in progress is cancelled.
func (m *Manager) Login(ctx context.Context, name string, showURL func(string)) error {
	s, err := m.oauthServer(name)
	if err != nil {
		return err
	}
	a := s.auth
	a.cancelLogin()
	a.loginMu.Lock()
	defer a.loginMu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	a.mu.Lock()
	a.cancel = cancel
	needed := a.needed
	a.mu.Unlock()

	if needed == nil {
		p := &probe{}
		session, _, err := s.dial(ctx, p)
		if err == nil {
			_ = session.Close()
		}
		if needed = p.challenge; needed == nil {
			if err != nil {
				return err
			}
			// Some servers only want a login for certain tools.
			needed = &challenge{}
		}
	}

	c, err := a.authorize(ctx, needed, showURL)
	if err != nil {
		switch {
		case errors.Is(ctx.Err(), context.DeadlineExceeded):
			return fmt.Errorf("no login within %v", loginTimeout)
		case ctx.Err() != nil:
			return errors.New("login cancelled")
		}
		return fmt.Errorf("login failed: %w", err)
	}
	if err := a.store(ctx, c); err != nil {
		return err
	}

	s.disconnect()
	if _, err := s.connect(ctx); err != nil {
		return fmt.Errorf("logged in, but failed to connect: %w", err)
	}
	return nil
}

// Logout forgets the credentials of a server.
func (m *Manager) Logout(ctx context.Context, name string) error {
	s, err := m.oauthServer(name)
	if err != nil {
		return err
	}
	s.auth.cancelLogin()
	if err := s.auth.store(ctx, nil); err != nil {
		return err
	}
	s.disconnect()
	s.mu.Lock()
	s.catalog = catalog{}
	s.mu.Unlock()
	// Some servers can be used without a login. The status tells if not.
	_, _ = s.connect(ctx)
	return nil
}

// store saves the credentials, or removes them if c is nil.
func (a *authorizer) store(ctx context.Context, c *credentials) error {
	unlock, err := a.file.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	a.setNeeded(nil)
	if c == nil {
		return a.file.remove()
	}
	return a.file.save(c)
}

// authorize runs the authorization code flow.
func (a *authorizer) authorize(ctx context.Context, needed *challenge, showURL func(string)) (*credentials, error) {
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(a.cfg.OAuth.CallbackPort)))
	if err != nil {
		return nil, fmt.Errorf("listen for the browser: %w", err)
	}
	defer func() { _ = listener.Close() }()
	redirectURL := "http://" + listener.Addr().String() + callbackPath

	client, err := httpClient(a.cfg)
	if err != nil {
		return nil, err
	}
	client.Timeout = refreshTimeout

	var result *credentials
	cfg := &auth.AuthorizationCodeHandlerConfig{
		RedirectURL:           redirectURL,
		RequestRefreshToken:   true,
		AcceptUnadvertisedIss: true, // it has to match in any case
		Client:                client,
		ScopeFilter:           func(asked []string) []string { return a.scopes(needed, asked) },
		AuthorizationCodeFetcher: func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			return waitForBrowser(ctx, listener, args.URL, showURL)
		},
		NewTokenSource: func(_ context.Context, cfg *oauth2.Config, token *oauth2.Token) (oauth2.TokenSource, error) {
			result = &credentials{
				Server:       a.name,
				URL:          a.cfg.URL,
				ClientID:     cfg.ClientID,
				ClientSecret: cfg.ClientSecret,
				TokenURL:     cfg.Endpoint.TokenURL,
				AuthStyle:    cfg.Endpoint.AuthStyle,
				Scopes:       cfg.Scopes,
				Token:        token,
			}
			return oauth2.StaticTokenSource(token), nil
		},
	}
	if id := a.cfg.OAuth.ClientID; id != "" {
		cfg.PreregisteredClient = &oauthex.ClientCredentials{ClientID: id}
		if secret := a.cfg.OAuth.ClientSecret; secret != "" {
			cfg.PreregisteredClient.ClientSecretAuth = &oauthex.ClientSecretAuth{ClientSecret: secret}
		}
	} else {
		cfg.DynamicClientRegistrationConfig = &auth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{
			ClientName:              "ashron",
			ClientURI:               "https://github.com/tokuhirom/ashron",
			RedirectURIs:            []string{redirectURL},
			GrantTypes:              []string{"authorization_code", "refresh_token"},
			ResponseTypes:           []string{"code"},
			TokenEndpointAuthMethod: "none",
			Scope:                   strings.Join(a.cfg.OAuth.Scopes, " "),
		}}
	}
	handler, err := auth.NewAuthorizationCodeHandler(cfg)
	if err != nil {
		return nil, err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.URL, nil)
	if err != nil {
		return nil, err
	}
	err = handler.Authorize(ctx, req, &http.Response{StatusCode: http.StatusUnauthorized, Header: needed.header, Body: http.NoBody})
	if err != nil {
		if a.cfg.OAuth.ClientID == "" && strings.Contains(err.Error(), "client registration methods") {
			err = errors.New("the server does not let clients register themselves. Register an app there and set oauth.client_id in ashron.yaml")
		}
		return nil, err
	}
	return result, nil
}

// scopes returns the scopes to ask for.
func (a *authorizer) scopes(needed *challenge, asked []string) []string {
	if !needed.scope {
		if len(a.cfg.OAuth.Scopes) > 0 {
			return slices.Clone(a.cfg.OAuth.Scopes)
		}
		return asked
	}
	// The server only names what is missing. Keep what was allowed before.
	out := slices.Clone(a.cfg.OAuth.Scopes)
	if c, err := a.file.load(); err == nil && c != nil {
		out = append(out, c.Scopes...)
	}
	out = append(out, asked...)
	slices.Sort(out)
	return slices.Compact(out)
}

// waitForBrowser shows the login page and waits until the authorization server
// sends the browser back to the listener.
func waitForBrowser(ctx context.Context, listener net.Listener, loginURL string, showURL func(string)) (*auth.AuthorizationResult, error) {
	u, err := url.Parse(loginURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("the server names an invalid login page: %q", loginURL)
	}
	state := u.Query().Get("state")

	type outcome struct {
		result *auth.AuthorizationResult
		err    error
	}
	done := make(chan outcome, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+callbackPath, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		// Any web page can send requests here, but does not know the state.
		if q.Get("state") != state {
			http.Error(w, "This login is not in progress.", http.StatusBadRequest)
			return
		}
		o := outcome{result: &auth.AuthorizationResult{Code: q.Get("code"), State: state, Iss: q.Get("iss")}}
		text := "You can close this window and return to ashron."
		if code := q.Get("error"); code != "" {
			o.err = errors.New(strings.TrimSpace(code + " " + q.Get("error_description")))
			text = "The login failed. Return to ashron for details."
		} else if o.result.Code == "" {
			o.err = errors.New("the server sent no authorization code")
			text = "The login failed. Return to ashron for details."
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, text+"\n")
		select {
		case done <- o:
		default:
		}
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(listener) }()
	defer func() {
		// Let the browser get its answer.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()

	showURL(u.String())
	select {
	case o := <-done:
		return o.result, o.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
