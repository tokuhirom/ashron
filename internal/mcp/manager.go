// Package mcp connects to Model Context Protocol servers and offers their tools
// to the model as if they were built in.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
)

const defaultStartupTimeout = 30 * time.Second

// States of a server.
const (
	StateConnecting = "connecting"
	StateConnected  = "connected"
	StateFailed     = "failed"
	StateNeedsLogin = "needs login"
)

// Status describes one configured server.
type Status struct {
	Name  string
	State string // one of the State constants
	Error string // may also be set for a connected server
	Tools []string
}

// Manager keeps one connection per configured server.
type Manager struct {
	servers []*server

	// ready is closed when the first connection attempt of every server ended.
	ready chan struct{}
}

type server struct {
	name   string
	cfg    config.MCPServerConfig
	client *sdk.Client
	auth   *authorizer // nil if the server does not use OAuth

	// connectMu serializes connection attempts.
	connectMu sync.Mutex

	mu      sync.Mutex
	session *sdk.ClientSession
	err     error
	catalog catalog
	closed  bool
}

// catalog is the tool list of one server.
type catalog struct {
	defs   []api.Tool
	remote map[string]string // exposed name -> name on the server
}

// NewManager creates a manager and starts connecting in the background. Call
// Close to stop the servers.
func NewManager(servers map[string]config.MCPServerConfig, version string) *Manager {
	m := &Manager{ready: make(chan struct{})}
	for name, cfg := range servers {
		m.servers = append(m.servers, &server{
			name:   name,
			cfg:    cfg,
			client: sdk.NewClient(&sdk.Implementation{Name: "ashron", Version: version}, nil),
			auth:   newAuthorizer(name, cfg),
		})
	}
	sort.Slice(m.servers, func(i, j int) bool { return m.servers[i].name < m.servers[j].name })

	go func() {
		defer close(m.ready)
		m.connectAll()
	}()
	return m
}

func (m *Manager) connectAll() {
	var wg sync.WaitGroup
	for _, s := range m.servers {
		wg.Go(func() {
			if _, err := s.connect(context.Background()); err != nil {
				slog.Warn("Failed to connect to MCP server", slog.String("server", s.name), slog.Any("error", err))
			}
		})
	}
	wg.Wait()
}

// Reconnect retries every server that is not connected.
func (m *Manager) Reconnect() {
	<-m.ready
	m.connectAll()
}

// Close disconnects from all servers and stops their processes.
func (m *Manager) Close() {
	var wg sync.WaitGroup
	for _, s := range m.servers {
		wg.Go(s.close)
	}
	wg.Wait()
}

// Tools returns the tools of all connected servers, in a stable order. It waits
// for the initial connection attempts, which are bounded by startup_timeout.
func (m *Manager) Tools(ctx context.Context) []api.Tool {
	select {
	case <-m.ready:
	case <-ctx.Done():
		return nil
	}
	var defs []api.Tool
	for _, s := range m.servers {
		s.mu.Lock()
		defs = append(defs, s.catalog.defs...)
		s.mu.Unlock()
	}
	return defs
}

// Has reports whether name is a tool of one of the servers.
func (m *Manager) Has(name string) bool {
	s, _ := m.lookup(name)
	return s != nil
}

func (m *Manager) lookup(name string) (*server, string) {
	for _, s := range m.servers {
		s.mu.Lock()
		remote, ok := s.catalog.remote[name]
		s.mu.Unlock()
		if ok {
			return s, remote
		}
	}
	return nil, ""
}

// Status returns the state of every configured server.
func (m *Manager) Status() []Status {
	out := make([]Status, 0, len(m.servers))
	for _, s := range m.servers {
		s.mu.Lock()
		st := Status{Name: s.name, State: StateConnecting}
		loginErr := s.auth.loginError()
		switch {
		case s.session != nil:
			st.State = StateConnected
			for _, d := range s.catalog.defs {
				st.Tools = append(st.Tools, d.Function.Name)
			}
			if loginErr != nil {
				st.Error = loginErr.Error()
			}
		case s.err != nil && loginErr != nil:
			st.State, st.Error = StateNeedsLogin, loginErr.Error()
		case s.err != nil:
			st.State, st.Error = StateFailed, s.err.Error()
		}
		s.mu.Unlock()
		out = append(out, st)
	}
	return out
}

// Call runs a tool, reconnecting first if the server went away in the meantime.
func (m *Manager) Call(ctx context.Context, name string, args json.RawMessage) (string, []api.Image, error) {
	s, remote := m.lookup(name)
	if s == nil {
		return "", nil, fmt.Errorf("unknown MCP tool %q", name)
	}
	session, err := s.connect(ctx)
	if err != nil {
		return "", nil, fmt.Errorf("MCP server %s: %w", s.name, err)
	}

	if s.cfg.CallTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.cfg.CallTimeout)
		defer cancel()
	}
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	res, err := session.CallTool(ctx, &sdk.CallToolParams{Name: remote, Arguments: args})
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("no answer within %v", s.cfg.CallTimeout)
		}
		return "", nil, fmt.Errorf("MCP server %s: %w", s.name, err)
	}
	out, images := renderResult(res)
	if res.IsError {
		if out == "" {
			out = "the tool reported an error without details"
		}
		return "", nil, errors.New(out)
	}
	return out, images, nil
}

// connect returns the live session, establishing one if necessary.
func (s *server) connect(ctx context.Context) (*sdk.ClientSession, error) {
	s.connectMu.Lock()
	defer s.connectMu.Unlock()

	s.mu.Lock()
	session, closed := s.session, s.closed
	s.mu.Unlock()
	if closed {
		return nil, errors.New("closed")
	}
	if session != nil {
		return session, nil
	}

	s.auth.setNeeded(nil)
	session, cat, err := s.dial(ctx, s.auth.handler())

	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
	if err != nil {
		return nil, err
	}
	if s.closed { // closed while dialing
		go func() { _ = session.Close() }()
		return nil, errors.New("closed")
	}
	s.session, s.catalog = session, cat

	go func() {
		err := session.Wait()
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.session == session {
			// Keep the catalog: the next call reconnects.
			s.session = nil
			s.err = errors.New("connection closed")
			if err != nil {
				s.err = fmt.Errorf("connection closed: %w", err)
			}
		}
	}()
	return session, nil
}

func (s *server) dial(ctx context.Context, oauth auth.OAuthHandler) (*sdk.ClientSession, catalog, error) {
	timeout := s.cfg.StartupTimeout
	if timeout <= 0 {
		timeout = defaultStartupTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	stderr := &tailBuffer{limit: 2000}
	fail := func(err error) (*sdk.ClientSession, catalog, error) {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			err = fmt.Errorf("not ready within %v (startup_timeout)", timeout)
		} else if loginErr := s.auth.loginError(); loginErr != nil {
			err = loginErr
		}
		if tail := strings.TrimSpace(stderr.String()); tail != "" {
			err = fmt.Errorf("%w\n%s", err, tail)
		}
		return nil, catalog{}, err
	}

	transport, err := s.transport(stderr, oauth)
	if err != nil {
		return fail(err)
	}
	session, err := s.client.Connect(ctx, transport, nil)
	if err != nil {
		return fail(err)
	}
	cat := catalog{remote: map[string]string{}}
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			_ = session.Close()
			return fail(fmt.Errorf("list tools: %w", err))
		}
		cat.add(s.name, tool)
	}
	return session, cat, nil
}

func (s *server) transport(stderr *tailBuffer, oauth auth.OAuthHandler) (sdk.Transport, error) {
	if s.cfg.URL != "" {
		client, err := httpClient(s.cfg)
		if err != nil {
			return nil, err
		}
		return &sdk.StreamableClientTransport{
			Endpoint:             s.cfg.URL,
			HTTPClient:           client,
			OAuthHandler:         oauth,
			DisableStandaloneSSE: true, // only requests and responses are used
		}, nil
	}

	cmd := exec.Command(s.cfg.Command, s.cfg.Args...)
	cmd.Dir = s.cfg.WorkingDir
	cmd.Env = os.Environ()
	for k, v := range s.cfg.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.Stderr = stderr
	return &sdk.CommandTransport{Command: cmd, TerminateDuration: time.Second}, nil
}

func (s *server) close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.auth.cancelLogin()
	s.disconnect()
}

func (s *server) disconnect() {
	s.mu.Lock()
	session := s.session
	s.session = nil
	s.mu.Unlock()
	if session != nil {
		_ = session.Close()
	}
}

func httpClient(cfg config.MCPServerConfig) (*http.Client, error) {
	endpoint, err := url.Parse(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("invalid url: %w", err)
	}
	return &http.Client{Transport: &headerTransport{headers: cfg.Headers, host: endpoint.Host}}, nil
}

// headerTransport adds the configured headers, but only for the configured
// host, so that credentials do not follow redirects elsewhere.
type headerTransport struct {
	headers map[string]string
	host    string
}

func (t *headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == t.host && len(t.headers) > 0 {
		req = req.Clone(req.Context())
		for k, v := range t.headers {
			req.Header.Set(k, v)
		}
	}
	return http.DefaultTransport.RoundTrip(req)
}

// tailBuffer keeps the last bytes written to it.
type tailBuffer struct {
	mu    sync.Mutex
	limit int
	buf   []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if over := len(b.buf) - b.limit; over > 0 {
		b.buf = append([]byte(nil), b.buf[over:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.ToValidUTF8(string(b.buf), "")
}
