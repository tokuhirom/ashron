package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/oauth2"
)

// credentials are the result of a login: the tokens, and what is needed to
// refresh them.
type credentials struct {
	Server       string           `json:"server"`
	URL          string           `json:"url"`
	ClientID     string           `json:"client_id"`
	ClientSecret string           `json:"client_secret,omitempty"`
	TokenURL     string           `json:"token_url"`
	AuthStyle    oauth2.AuthStyle `json:"auth_style"`
	Scopes       []string         `json:"scopes,omitempty"`
	Token        *oauth2.Token    `json:"token"`
}

// refresh gets a new token from the authorization server.
func (c *credentials) refresh(ctx context.Context) (*oauth2.Token, error) {
	cfg := oauth2.Config{
		ClientID:     c.ClientID,
		ClientSecret: c.ClientSecret,
		Endpoint:     oauth2.Endpoint{TokenURL: c.TokenURL, AuthStyle: c.AuthStyle},
	}
	// Without an access token, the source always refreshes.
	return cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: c.Token.RefreshToken}).Token()
}

// credentialFile stores the credentials of one server. It is shared by all
// running instances of ashron.
type credentialFile string

// newCredentialFile returns the file of a server. The name covers the URL, so
// that tokens never go to another server that is configured under the same name.
func newCredentialFile(server, url string) credentialFile {
	sum := sha256.Sum256([]byte(server + "\x00" + url))
	return credentialFile(filepath.Join(dataHome(), "ashron", "mcp-auth", hex.EncodeToString(sum[:16])+".json"))
}

func dataHome() string {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.Getenv("HOME")
	}
	return filepath.Join(home, ".local", "share")
}

// load returns nil if there are no credentials.
func (f credentialFile) load() (*credentials, error) {
	data, err := os.ReadFile(string(f))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read MCP credentials: %w", err)
	}
	var c credentials
	if err := json.Unmarshal(data, &c); err != nil || c.Token == nil {
		return nil, nil // damaged; a new login replaces the file
	}
	return &c, nil
}

func (f credentialFile) save(c *credentials) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(string(f)), 0o700); err != nil {
		return fmt.Errorf("save MCP credentials: %w", err)
	}
	// CreateTemp makes files that only the user can read.
	tmp, err := os.CreateTemp(filepath.Dir(string(f)), "tmp-*")
	if err != nil {
		return fmt.Errorf("save MCP credentials: %w", err)
	}
	_, err = tmp.Write(data)
	err = errors.Join(err, tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), string(f))
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("save MCP credentials: %w", err)
	}
	return nil
}

func (f credentialFile) remove() error {
	if err := os.Remove(string(f)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("remove MCP credentials: %w", err)
	}
	return nil
}

// staleLock must be longer than anything done under the lock can take.
const staleLock = 2 * refreshTimeout

// lock keeps other instances from changing the credentials. Many servers
// accept a refresh token only once, so two instances must not both use it.
func (f credentialFile) lock(ctx context.Context) (unlock func(), err error) {
	path := string(f) + ".lock"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("lock MCP credentials: %w", err)
	}
	for {
		l, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_ = l.Close()
			return func() { _ = os.Remove(path) }, nil
		}
		// Windows reports a file that is being removed as a permission error.
		if !errors.Is(err, fs.ErrExist) && !errors.Is(err, fs.ErrPermission) {
			return nil, fmt.Errorf("lock MCP credentials: %w", err)
		}
		if info, err := os.Stat(path); err == nil && time.Since(info.ModTime()) > staleLock {
			_ = os.Remove(path) // left behind by a crash
			continue
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("lock MCP credentials: %w", ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}
