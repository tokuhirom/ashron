// Package snapshot records which files the agent changed, so that they can be
// restored. File contents are kept in a Git object database of its own in the
// data directory. The user's repository, including its index, is never touched.
package snapshot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	// maxFileSize is the size up to which files are captured.
	maxFileSize = 10 << 20

	// keepObjects is how long snapshots can be restored.
	keepObjects = 14 * 24 * time.Hour

	captureTimeout = time.Minute
)

// ErrUnavailable is returned where files cannot be captured.
var ErrUnavailable = errors.New("file snapshots need a Git working tree and the git command")

// Step is a tool call that changed files.
type Step struct {
	// Before and After are the Git trees around the call.
	Before string `json:"before"`
	After  string `json:"after"`
	// Paths are the changed files, relative to the root of the working tree.
	Paths []string `json:"paths"`
}

// Restored describes what Revert or Unrevert did to the files.
type Restored struct {
	// Paths were changed. Skipped were left alone, because their current content
	// is not captured and would have been lost.
	Paths   []string
	Skipped []string
	// Undo is the tree that Unrevert restores the paths from.
	Undo string
}

// Recorder captures the files below one directory. It is safe for concurrent
// use, and a nil Recorder records nothing.
type Recorder struct {
	dir     string // the directory to capture
	dataDir string // of all snapshot stores

	// running is held for reading while a tool may be changing files.
	running sync.RWMutex

	mu     sync.Mutex // guards the fields below and the index
	opened bool
	err    error  // why files cannot be captured
	root   string // of the working tree
	scope  string // dir relative to root
	store  string // the Git directory of the snapshots
	index  string // the index file of this process

	// stepsMu is separate, so that Take does not wait for Git.
	stepsMu sync.Mutex
	steps   []Step
}

// New returns a recorder for the files below dir. Nothing happens before the
// first tool call.
func New(dir string) *Recorder {
	return &Recorder{dir: dir, dataDir: filepath.Join(dataHome(), "ashron", "snapshots")}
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

// Track runs f, which may change files, and records what it changed. Problems
// with the capture never keep f from running.
func (r *Recorder) Track(f func()) {
	if r == nil {
		f()
		return
	}
	r.running.RLock()
	defer r.running.RUnlock()

	before, err := r.capture()
	f()
	if err != nil {
		if !errors.Is(err, ErrUnavailable) {
			slog.Warn("Failed to capture files", slog.Any("error", err))
		}
		return
	}
	after, err := r.capture()
	if err != nil {
		slog.Warn("Failed to capture files", slog.Any("error", err))
		return
	}
	if before == after {
		return
	}
	r.mu.Lock()
	paths, err := r.changed(before, after)
	r.mu.Unlock()
	if err != nil {
		slog.Warn("Failed to compare snapshots", slog.Any("error", err))
		return
	}
	if len(paths) > 0 {
		r.stepsMu.Lock()
		defer r.stepsMu.Unlock()
		r.steps = append(r.steps, Step{Before: before, After: after, Paths: paths})
	}
}

// Take returns the steps recorded since the last call.
func (r *Recorder) Take() []Step {
	if r == nil {
		return nil
	}
	r.stepsMu.Lock()
	defer r.stepsMu.Unlock()
	steps := r.steps
	r.steps = nil
	return steps
}

// Wait blocks until no tracked tool is running.
func (r *Recorder) Wait() {
	if r == nil {
		return
	}
	r.running.Lock()
	defer r.running.Unlock() //nolint:staticcheck // only waits for the readers
}

// Revert returns every file that the steps changed to its state before the
// first step that changed it. Other files are left alone.
func (r *Recorder) Revert(steps []Step) (Restored, error) {
	from := map[string]string{}
	for _, s := range steps {
		for _, p := range s.Paths {
			if _, ok := from[p]; !ok {
				from[p] = s.Before
			}
		}
	}
	return r.restore(from)
}

// Unrevert takes a Revert back.
func (r *Recorder) Unrevert(done Restored) (Restored, error) {
	from := map[string]string{}
	for _, p := range done.Paths {
		from[p] = done.Undo
	}
	return r.restore(from)
}

// restore sets every path to its content in the given tree.
func (r *Recorder) restore(from map[string]string) (Restored, error) {
	if len(from) == 0 {
		return Restored{}, nil
	}
	if r == nil {
		return Restored{}, ErrUnavailable
	}
	r.running.Lock()
	defer r.running.Unlock()

	now, err := r.capture()
	if err != nil {
		return Restored{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	res := Restored{Undo: now}

	paths := make([]string, 0, len(from))
	for p := range from {
		paths = append(paths, p)
	}
	slices.Sort(paths)

	current, err := r.entries(now, paths)
	if err != nil {
		return res, err
	}
	wanted := map[string]map[string]entry{}
	for _, tree := range from {
		if wanted[tree] == nil {
			if wanted[tree], err = r.entries(tree, paths); err != nil {
				return res, err
			}
		}
	}

	// Files are removed first, because a directory may have to take their place.
	var write []string
	for _, p := range paths {
		want, exists := wanted[from[p]][p]
		have, captured := current[p]
		if exists == captured && want == have {
			continue
		}
		if exists {
			write = append(write, p)
			continue
		}
		if !r.insideRoot(p) {
			res.Skipped = append(res.Skipped, p)
			continue
		}
		if err := os.Remove(filepath.Join(r.root, p)); err != nil && !os.IsNotExist(err) {
			return res, err
		}
		r.removeEmptyDirs(filepath.Dir(p))
		res.Paths = append(res.Paths, p)
	}
	for _, p := range write {
		_, captured := current[p]
		if _, err := os.Lstat(filepath.Join(r.root, p)); (err == nil && !captured) || !r.insideRoot(p) {
			res.Skipped = append(res.Skipped, p)
			continue
		}
		if err := r.write(p, wanted[from[p]][p]); err != nil {
			return res, fmt.Errorf("restore %s: %w", p, err)
		}
		res.Paths = append(res.Paths, p)
	}
	slices.Sort(res.Paths)
	return res, nil
}

// insideRoot reports whether the directory of p is really in the working tree,
// and not behind a symbolic link that was put there in the meantime.
func (r *Recorder) insideRoot(p string) bool {
	for dir := filepath.Dir(p); dir != "."; dir = filepath.Dir(dir) {
		if st, err := os.Lstat(filepath.Join(r.root, dir)); err == nil && st.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}

func (r *Recorder) removeEmptyDirs(dir string) {
	for ; dir != "." && dir != r.scope; dir = filepath.Dir(dir) {
		if os.Remove(filepath.Join(r.root, dir)) != nil {
			return // not empty
		}
	}
}

func (r *Recorder) write(p string, e entry) error {
	content, err := r.git(nil, "cat-file", "blob", e.blob)
	if err != nil {
		return err
	}
	target := filepath.Join(r.root, p)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	if e.mode == "120000" {
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return err
		}
		return os.Symlink(string(content), target)
	}

	mode := os.FileMode(0o644)
	if st, err := os.Lstat(target); err == nil && st.Mode().IsRegular() {
		mode = st.Mode().Perm() &^ 0o111
	}
	if e.mode == "100755" {
		mode |= 0o111 & (mode >> 2) // executable for everyone who can read it
	}
	tmp, err := os.CreateTemp(filepath.Dir(target), ".ashron-restore-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(content)
	if err = errors.Join(err, tmp.Chmod(mode), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), target)
}

// Close removes the files that only this process needs.
func (r *Recorder) Close() {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.index != "" {
		// The next process starts from here instead of reading every file again.
		if err := os.Rename(r.index, filepath.Join(r.store, "index")); err != nil {
			_ = os.Remove(r.index)
		}
		r.index = ""
	}
	r.opened, r.err = true, ErrUnavailable
}

// open prepares the store. The caller holds mu.
func (r *Recorder) open() error {
	if r.opened {
		return r.err
	}
	r.opened = true
	r.err = r.prepare()
	return r.err
}

func (r *Recorder) prepare() error {
	out, err := r.run(r.dir, nil, nil, "rev-parse", "--show-toplevel")
	if err != nil {
		return ErrUnavailable
	}
	root, err := filepath.EvalSymlinks(strings.TrimRight(string(out), "\r\n"))
	if err != nil {
		return err
	}
	dir, err := filepath.EvalSymlinks(r.dir)
	if err != nil {
		return err
	}
	scope, err := filepath.Rel(root, dir)
	if err != nil {
		return err
	}
	r.root, r.scope = root, scope

	sum := sha256.Sum256([]byte(root))
	r.store = filepath.Join(r.dataDir, hex.EncodeToString(sum[:8]))
	// The snapshots contain whatever is in the user's files.
	if err := os.MkdirAll(r.store, 0o700); err != nil {
		return err
	}
	if _, err := r.run(r.dir, nil, nil, "init", "--quiet", "--bare", r.store); err != nil {
		return err
	}

	// Contents are stored exactly as they are on disk: no line ending
	// conversion and no filters such as Git LFS.
	info := filepath.Join(r.store, "info")
	if err := os.MkdirAll(info, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(info, "attributes"), []byte("* -text -eol -filter -ident -working-tree-encoding\n"), 0o600); err != nil {
		return err
	}
	var exclude []byte
	if out, err := r.run(r.dir, nil, nil, "rev-parse", "--path-format=absolute", "--git-path", "info/exclude"); err == nil {
		exclude, _ = os.ReadFile(strings.TrimRight(string(out), "\r\n"))
	}
	if err := os.WriteFile(filepath.Join(info, "exclude"), exclude, 0o600); err != nil {
		return err
	}

	// Several processes may work in the same repository, so each has its own index.
	index, err := os.CreateTemp(r.store, "index-*")
	if err != nil {
		return err
	}
	saved, openErr := os.Open(filepath.Join(r.store, "index"))
	if openErr == nil {
		_, err = io.Copy(index, saved)
		_ = saved.Close()
	}
	if err = errors.Join(err, index.Close()); err != nil {
		return err
	}
	if openErr != nil {
		_ = os.Remove(index.Name()) // Git does not accept an empty file
	}
	r.index = index.Name()
	r.collectGarbage()
	return nil
}

// collectGarbage drops old snapshots, at most once a day.
func (r *Recorder) collectGarbage() {
	marker := filepath.Join(r.store, "ashron-gc")
	if st, err := os.Stat(marker); err == nil && time.Since(st.ModTime()) < 24*time.Hour {
		return
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		return
	}
	// Left behind by processes that were killed.
	stale, _ := filepath.Glob(filepath.Join(r.store, "index-*"))
	for _, f := range stale {
		if st, err := os.Stat(f); err == nil && time.Since(st.ModTime()) > keepObjects {
			_ = os.Remove(f)
		}
	}
	if _, err := r.git(nil, "prune", "--expire="+time.Now().Add(-keepObjects).Format(time.RFC3339)); err != nil {
		slog.Warn("Failed to remove old snapshots", slog.Any("error", err))
	}
}

// capture stores the current files and returns the tree.
func (r *Recorder) capture() (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.open(); err != nil {
		return "", err
	}
	pathspec := ":(top,literal)" + filepath.ToSlash(r.scope)
	if r.scope == "." {
		pathspec = ":(top)"
	}
	list := func(args ...string) ([]string, error) {
		out, err := r.git(nil, append(append([]string{"ls-files", "-z"}, args...), "--", pathspec)...)
		return splitNull(out), err
	}
	modified, err := list("--modified")
	if err != nil {
		return "", err
	}
	added, err := list("--others", "--exclude-standard")
	if err != nil {
		return "", err
	}

	var update, forget bytes.Buffer
	for _, p := range append(modified, added...) {
		if strings.HasSuffix(p, "/") { // a repository in the repository
			continue
		}
		abs := filepath.Join(r.root, p)
		if rel, err := filepath.Rel(r.dataDir, abs); err == nil && filepath.IsLocal(rel) {
			continue
		}
		st, err := os.Lstat(abs)
		switch {
		case err == nil && st.Mode().IsRegular() && st.Size() > maxFileSize:
			forget.WriteString(p + "\x00")
		case err == nil && !st.Mode().IsRegular() && st.Mode()&os.ModeSymlink == 0:
			forget.WriteString(p + "\x00")
		case err == nil && st.Mode().IsRegular() && !readable(abs):
			forget.WriteString(p + "\x00")
		default:
			update.WriteString(p + "\x00")
		}
	}
	if forget.Len() > 0 {
		if _, err := r.git(forget.Bytes(), "update-index", "--force-remove", "-z", "--stdin"); err != nil {
			return "", err
		}
	}
	if update.Len() > 0 {
		if _, err := r.git(update.Bytes(), "update-index", "--add", "--remove", "--replace", "-z", "--stdin"); err != nil {
			return "", err
		}
	}
	tree, err := r.git(nil, "write-tree")
	return strings.TrimSpace(string(tree)), err
}

func readable(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	_ = f.Close()
	return true
}

func (r *Recorder) changed(before, after string) ([]string, error) {
	out, err := r.git(nil, "diff-tree", "-r", "-z", "--name-only", "--no-renames", before, after)
	return splitNull(out), err
}

type entry struct{ mode, blob string }

// entries returns those of the paths that exist in the tree.
func (r *Recorder) entries(tree string, paths []string) (map[string]entry, error) {
	out, err := r.git(nil, "ls-tree", "-r", "-z", "--full-tree", tree)
	if err != nil {
		return nil, err
	}
	wanted := make(map[string]bool, len(paths))
	for _, p := range paths {
		wanted[p] = true
	}
	found := map[string]entry{}
	for _, line := range splitNull(out) {
		meta, p, ok := strings.Cut(line, "\t")
		if fields := strings.Fields(meta); ok && wanted[p] && len(fields) == 3 {
			found[p] = entry{mode: fields[0], blob: fields[2]}
		}
	}
	return found, nil
}

func splitNull(out []byte) []string {
	if len(out) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
}

// git runs a command on the store. The caller holds mu.
func (r *Recorder) git(stdin []byte, args ...string) ([]byte, error) {
	args = append([]string{
		"--git-dir=" + r.store, "--work-tree=" + r.root,
		"-c", "core.autocrlf=false", "-c", "core.fsmonitor=false", "-c", "core.safecrlf=false",
		"-c", "core.untrackedCache=false", "-c", "core.splitIndex=false",
	}, args...)
	return r.run(r.root, []string{"GIT_INDEX_FILE=" + r.index}, stdin, args...)
}

func (r *Recorder) run(dir string, env []string, stdin []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), captureTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	// Variables such as GIT_DIR, set when started from a hook, would point Git
	// at the user's repository.
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "GIT_") }), env...)
	cmd.Stdin = bytes.NewReader(stdin)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[len(args)-1], err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}
