package mcp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"

	"github.com/tokuhirom/ashron/internal/config"
)

// oauthServer is an MCP server with its own authorization server. Refresh
// tokens work once.
type oauthServer struct {
	*httptest.Server

	mu            sync.Mutex
	noRegister    bool
	needScope     string // scope that tool calls need
	registrations int
	refreshes     int
	secrets       map[string]string // client -> secret
	codes         map[string]url.Values
	access        map[string]string // valid access tokens -> scope
	refresh       map[string]string // valid refresh tokens -> scope
}

func newOAuthServer(t *testing.T) *oauthServer {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	s := &oauthServer{secrets: map[string]string{}, codes: map[string]url.Values{}, access: map[string]string{}, refresh: map[string]string{}}
	mcpHandler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return testServer() }, nil)
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		scope, ok := s.access[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		need := s.needScope
		s.mu.Unlock()
		if !ok {
			w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+s.URL+`/prm", scope="read"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), `"tools/call"`) && need != "" && !slices.Contains(strings.Fields(scope), need) {
			w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", resource_metadata="`+s.URL+`/prm", scope="`+need+`"`)
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		mcpHandler.ServeHTTP(w, r)
	})
	mux.HandleFunc("/prm", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"resource": s.URL + "/mcp", "authorization_servers": []string{s.URL}})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) {
		meta := map[string]any{
			"issuer": s.URL, "authorization_endpoint": s.URL + "/authorize", "token_endpoint": s.URL + "/token",
			"response_types_supported": []string{"code"}, "code_challenge_methods_supported": []string{"S256"},
			"scopes_supported": []string{"read", "write", "offline_access"},
		}
		if !s.noRegister {
			meta["registration_endpoint"] = s.URL + "/register"
		}
		writeJSON(w, 200, meta)
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		var meta map[string]any
		_ = json.NewDecoder(r.Body).Decode(&meta)
		id := rand.Text()
		s.mu.Lock()
		s.registrations++
		s.secrets[id] = ""
		s.mu.Unlock()
		meta["client_id"] = id
		writeJSON(w, 201, meta)
	})
	mux.HandleFunc("/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.secrets[q.Get("client_id")]; !ok || q.Get("resource") != s.URL+"/mcp" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		code := rand.Text()
		s.codes[code] = q
		http.Redirect(w, r, q.Get("redirect_uri")+"?"+url.Values{"code": {code}, "state": {q.Get("state")}, "iss": {s.URL}}.Encode(), http.StatusFound)
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		_ = r.ParseForm()
		id, secret, ok := r.BasicAuth()
		if !ok {
			id, secret = r.Form.Get("client_id"), r.Form.Get("client_secret")
		}
		if want, ok := s.secrets[id]; !ok || want != secret {
			writeJSON(w, 401, map[string]any{"error": "invalid_client"})
			return
		}
		var scope string
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			q, ok := s.codes[r.Form.Get("code")]
			sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			if !ok || q.Get("code_challenge") != base64.RawURLEncoding.EncodeToString(sum[:]) || q.Get("redirect_uri") != r.Form.Get("redirect_uri") {
				writeJSON(w, 400, map[string]any{"error": "invalid_grant"})
				return
			}
			delete(s.codes, r.Form.Get("code"))
			scope = q.Get("scope")
		case "refresh_token":
			if scope, ok = s.refresh[r.Form.Get("refresh_token")]; !ok {
				writeJSON(w, 400, map[string]any{"error": "invalid_grant"})
				return
			}
			delete(s.refresh, r.Form.Get("refresh_token"))
			s.refreshes++
		}
		access, refresh := rand.Text(), rand.Text()
		s.access[access], s.refresh[refresh] = scope, scope
		writeJSON(w, 200, map[string]any{"access_token": access, "refresh_token": refresh, "token_type": "Bearer", "expires_in": 3600})
	})
	s.Server = httptest.NewServer(mux)
	t.Cleanup(s.Close)
	return s
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *oauthServer) config() config.MCPServerConfig {
	return config.MCPServerConfig{URL: s.URL + "/mcp", StartupTimeout: 10 * time.Second, CallTimeout: 10 * time.Second}
}

// revoke makes the access tokens invalid, and the refresh tokens if asked to.
func (s *oauthServer) revoke(refresh bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.access)
	if refresh {
		clear(s.refresh)
	}
}

// browse does what the browser of a user would who agrees to everything.
func browse(t *testing.T) func(string) {
	return func(u string) {
		go func() {
			resp, err := http.Get(u)
			if err != nil {
				t.Errorf("browser: %v", err)
				return
			}
			defer func() { _ = resp.Body.Close() }()
			if body, _ := io.ReadAll(resp.Body); resp.StatusCode != 200 {
				t.Errorf("browser: %s %s", resp.Status, body)
			}
		}()
	}
}

func checkEcho(t *testing.T, m *Manager) {
	t.Helper()
	if out, _, err := m.Call(t.Context(), "mcp__remote__echo", json.RawMessage(`{"message":"hi"}`)); err != nil || out != "echo: hi" {
		t.Fatalf("out %q, err %v", out, err)
	}
}

func login(t *testing.T, m *Manager) {
	t.Helper()
	if err := m.Login(t.Context(), "remote", browse(t)); err != nil {
		t.Fatal(err)
	}
}

func TestOAuthLogin(t *testing.T) {
	srv := newOAuthServer(t)
	servers := map[string]config.MCPServerConfig{"remote": srv.config()}
	m := newTestManager(t, servers)
	m.Tools(t.Context())
	if st := m.Status()[0]; st.State != StateNeedsLogin || !strings.Contains(st.Error, "/mcp login remote") {
		t.Fatalf("status = %+v", st)
	}

	login(t, m)
	if st := m.Status()[0]; st.State != StateConnected || len(st.Tools) != 1 || st.Error != "" {
		t.Fatalf("status = %+v", st)
	}
	checkEcho(t, m)

	files, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_DATA_HOME"), "ashron", "mcp-auth", "*"))
	if len(files) != 1 {
		t.Fatalf("files = %v", files)
	}
	if info, err := os.Stat(files[0]); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, err %v", info.Mode(), err)
	}

	// Another instance uses the same login.
	other := newTestManager(t, servers)
	other.Tools(t.Context())
	checkEcho(t, other)

	if err := m.Logout(t.Context(), "remote"); err != nil {
		t.Fatal(err)
	}
	if st := m.Status()[0]; st.State != StateNeedsLogin || len(m.Tools(t.Context())) != 0 {
		t.Fatalf("status = %+v", st)
	}
}

func TestOAuthTokensStayWithTheirServer(t *testing.T) {
	a, b := newCredentialFile("s", "https://a.example/mcp"), newCredentialFile("s", "https://b.example/mcp")
	if a == b {
		t.Fatal("another URL must not get the stored token")
	}
}

func TestOAuthRefresh(t *testing.T) {
	srv := newOAuthServer(t)
	servers := map[string]config.MCPServerConfig{"remote": srv.config()}
	m := newTestManager(t, servers)
	login(t, m)
	other := newTestManager(t, servers)
	other.Tools(t.Context())

	// The server rejects the token although it has not expired. Both instances
	// notice at once, but the refresh token works only once.
	srv.revoke(false)
	var wg sync.WaitGroup
	for _, m := range []*Manager{m, other, m, other} {
		wg.Go(func() {
			if out, _, err := m.Call(t.Context(), "mcp__remote__echo", json.RawMessage(`{"message":"hi"}`)); err != nil || out != "echo: hi" {
				t.Errorf("out %q, err %v", out, err)
			}
		})
	}
	wg.Wait()
	if srv.refreshes != 1 {
		t.Errorf("refreshes = %d", srv.refreshes)
	}

	// The token expires.
	file := m.servers[0].auth.file
	c, err := file.load()
	if err != nil {
		t.Fatal(err)
	}
	c.Token.Expiry = time.Now().Add(-time.Minute)
	if err := file.save(c); err != nil {
		t.Fatal(err)
	}
	checkEcho(t, m)
	if srv.refreshes != 2 {
		t.Errorf("refreshes = %d", srv.refreshes)
	}

	// The whole login ends.
	srv.revoke(true)
	if _, _, err := m.Call(t.Context(), "mcp__remote__echo", nil); err == nil || !strings.Contains(err.Error(), "/mcp login remote") {
		t.Fatalf("err = %v", err)
	}
	if st := m.Status()[0]; !strings.Contains(st.Error, "login required") {
		t.Fatalf("status = %+v", st)
	}
	login(t, other)
	checkEcho(t, m) // uses the login of the other instance
	if st := m.Status()[0]; st.State != StateConnected || st.Error != "" {
		t.Fatalf("status = %+v", st)
	}
}

func TestOAuthMorePermissions(t *testing.T) {
	srv := newOAuthServer(t)
	m := newTestManager(t, map[string]config.MCPServerConfig{"remote": srv.config()})
	login(t, m)
	srv.mu.Lock()
	srv.needScope = "write"
	srv.mu.Unlock()
	if _, _, err := m.Call(t.Context(), "mcp__remote__echo", nil); err == nil || !strings.Contains(err.Error(), "more permissions") {
		t.Fatalf("err = %v", err)
	}
	login(t, m)
	checkEcho(t, m)
	c, err := m.servers[0].auth.file.load()
	if err != nil || !slices.Contains(c.Scopes, "read") || !slices.Contains(c.Scopes, "write") {
		t.Fatalf("scopes = %+v, err %v", c, err)
	}
}

func TestOAuthPreregisteredClient(t *testing.T) {
	srv := newOAuthServer(t)
	srv.noRegister = true
	srv.secrets["my-app"] = "s3cret"

	m := newTestManager(t, map[string]config.MCPServerConfig{"remote": srv.config()})
	if err := m.Login(t.Context(), "remote", browse(t)); err == nil || !strings.Contains(err.Error(), "oauth.client_id") {
		t.Fatalf("err = %v", err)
	}

	cfg := srv.config()
	cfg.OAuth = config.MCPOAuthConfig{ClientID: "my-app", ClientSecret: "s3cret", Scopes: []string{"write"}}
	m = newTestManager(t, map[string]config.MCPServerConfig{"remote": cfg})
	login(t, m)
	srv.revoke(false)
	checkEcho(t, m) // the refresh needs the secret, too
	if c, err := m.servers[0].auth.file.load(); err != nil || srv.registrations != 0 || slices.Contains(c.Scopes, "read") {
		t.Fatalf("credentials = %+v, registrations = %d, err %v", c, srv.registrations, err)
	}
}

func TestOAuthLoginFails(t *testing.T) {
	srv := newOAuthServer(t)
	m := newTestManager(t, map[string]config.MCPServerConfig{"remote": srv.config(), "local": stdioConfig()})

	callback := func(u string, change func(url.Values)) (string, url.Values) {
		login, _ := url.Parse(u)
		q := url.Values{"state": {login.Query().Get("state")}}
		change(q)
		return login.Query().Get("redirect_uri") + "?" + q.Encode(), q
	}
	err := m.Login(t.Context(), "remote", func(u string) {
		go func() {
			// A page that does not know the state cannot disturb the login.
			forged, _ := callback(u, func(q url.Values) { q.Set("state", "x"); q.Set("code", "x") })
			if resp, err := http.Get(forged); err != nil || resp.StatusCode != http.StatusBadRequest {
				t.Errorf("forged callback: %v, %v", resp, err)
			}
			denied, _ := callback(u, func(q url.Values) { q.Set("error", "access_denied") })
			_, _ = http.Get(denied)
		}()
	})
	if err == nil || !strings.Contains(err.Error(), "access_denied") {
		t.Fatalf("err = %v", err)
	}

	// A new login replaces one that was abandoned in the browser.
	first := make(chan error, 1)
	shown := make(chan struct{})
	go func() {
		first <- m.Login(context.Background(), "remote", func(string) { close(shown) })
	}()
	<-shown
	login(t, m)
	if err := <-first; err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("err = %v", err)
	}

	for _, name := range []string{"local", "missing"} {
		if err := m.Login(t.Context(), name, browse(t)); err == nil {
			t.Errorf("login to %s must fail", name)
		}
	}
}

func TestOAuthIsOffWithOwnCredentials(t *testing.T) {
	for name, cfg := range map[string]config.MCPServerConfig{
		"header":   {URL: "https://x.example", Headers: map[string]string{"authorization": "Bearer x"}},
		"disabled": {URL: "https://x.example", OAuth: config.MCPOAuthConfig{Disabled: true}},
		"stdio":    {Command: "x"},
	} {
		if newAuthorizer(name, cfg) != nil {
			t.Errorf("%s must not use OAuth", name)
		}
	}
}

func TestCredentialLock(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	f := newCredentialFile("s", "u")
	unlock, err := f.lock(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := f.lock(ctx); err == nil {
		t.Fatal("locked twice")
	}
	old := time.Now().Add(-2 * staleLock)
	if err := os.Chtimes(string(f)+".lock", old, old); err != nil {
		t.Fatal(err)
	}
	if _, err := f.lock(t.Context()); err != nil {
		t.Fatalf("stale lock: %v", err)
	}
	unlock()

	if err := f.save(&credentials{Token: &oauth2.Token{AccessToken: "a"}}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(string(f), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := f.load(); c != nil || err != nil {
		t.Fatalf("damaged file: %+v, %v", c, err)
	}
}
