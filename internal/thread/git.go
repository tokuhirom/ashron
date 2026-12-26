package thread

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const gitTimeout = 5 * time.Minute

// gitDir runs Git on one working tree.
type gitDir struct {
	// root is the top of the working tree.
	root string
	// store is the Git directory. It is always given to Git explicitly for the
	// tree of a thread, because the thread can write to the .git file there, and
	// Git runs programs that a repository's configuration names.
	store string
}

func (g gitDir) run(args ...string) (string, error) {
	base := []string{
		// Nothing here has a terminal, and hooks could be changed by an agent.
		"-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false",
		"-c", "diff.ignoreSubmodules=dirty", "-c", "submodule.recurse=false",
		"-c", "commit.gpgSign=false", "-c", "core.quotePath=false",
	}
	if g.store != "" {
		base = append(base, "--git-dir="+g.store, "--work-tree="+g.root)
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append(base, args...)...)
	cmd.Dir = g.root
	// Variables such as GIT_DIR are set when ashron is started from a hook.
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(kv string) bool {
		return strings.HasPrefix(kv, "GIT_") && !strings.HasPrefix(kv, "GIT_AUTHOR_") && !strings.HasPrefix(kv, "GIT_COMMITTER_")
	}), "GIT_TERMINAL_PROMPT=0", "GIT_EDITOR=true", "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		return stdout.String(), fmt.Errorf("git %s: %w: %s", args[0], err, detail)
	}
	return stdout.String(), nil
}

func (g gitDir) line(args ...string) (string, error) {
	out, err := g.run(args...)
	return strings.TrimSpace(out), err
}

func exitCode(err error) int {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return exit.ExitCode()
	}
	return -1
}

// commit runs git commit, also for users who have not told Git their name.
func (g gitDir) commit(message string) error {
	var identity []string
	if _, err := g.run("var", "GIT_COMMITTER_IDENT"); err != nil {
		identity = []string{"-c", "user.name=ashron", "-c", "user.email=ashron@localhost"}
	}
	_, err := g.run(append(identity, "commit", "--quiet", "--no-verify", "-m", message)...)
	return err
}

// ahead returns how many commits of the branch are missing in HEAD.
func (g gitDir) ahead(branch string) (string, error) {
	return g.line("rev-list", "--count", "HEAD.."+branch)
}

// conflicts returns the files that a merge of the branch into HEAD could not
// merge. It does not touch the working tree.
func (g gitDir) conflicts(branch string) ([]string, error) {
	out, err := g.run("merge-tree", "--write-tree", "--name-only", "--no-messages", "-z", "HEAD", branch)
	if err == nil {
		return nil, nil
	}
	if exitCode(err) != 1 {
		return nil, fmt.Errorf("%w (merging threads needs Git 2.38 or later)", err)
	}
	fields := strings.Split(strings.TrimRight(out, "\x00"), "\x00")
	return fields[1:], nil // the first one is the tree
}

// unresolved returns the files that still contain conflict markers.
func (g gitDir) unresolved() ([]string, error) {
	out, err := g.run("diff", "--name-only", "--diff-filter=U", "-z")
	if err != nil {
		return nil, err
	}
	var files []string
	for f := range strings.SplitSeq(strings.TrimRight(out, "\x00"), "\x00") {
		if f == "" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(g.root, f))
		if err != nil {
			continue // resolved by deleting it
		}
		if bytes.HasPrefix(data, []byte("<<<<<<< ")) || bytes.Contains(data, []byte("\n<<<<<<< ")) {
			files = append(files, f)
		}
	}
	return files, nil
}
