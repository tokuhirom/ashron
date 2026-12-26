package thread

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tokuhirom/ashron/internal/api"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func newRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir()) // no name or signing key from the user's configuration
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git(t, repo, "init", "--quiet", "-b", "main")
	git(t, repo, "config", "user.name", "u")
	git(t, repo, "config", "user.email", "u@example.com")
	write(t, filepath.Join(repo, "a.txt"), "one\n")
	git(t, repo, "add", ".")
	git(t, repo, "commit", "--quiet", "-m", "first")
	return repo
}

func open(t *testing.T, repo string, run Runner) *Manager {
	t.Helper()
	m, err := Open("s1", repo)
	if err != nil {
		t.Fatal(err)
	}
	m.SetRunner(run)
	t.Cleanup(m.Shutdown)
	return m
}

func start(t *testing.T, m *Manager, title, prompt string) Snapshot {
	t.Helper()
	s, _, err := m.Start(title, prompt, "")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// wait returns the thread after its current run.
func wait(t *testing.T, m *Manager, id string) Snapshot {
	t.Helper()
	m.mu.Lock()
	th, err := m.find(id)
	if err != nil {
		t.Fatal(err)
	}
	done := th.done
	m.mu.Unlock()
	<-done
	s, err := m.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// scripted writes the last message, given as "file=content", and reports it.
func scripted(_ context.Context, task Task) ([]api.Message, error) {
	last := task.Messages[len(task.Messages)-1].Content
	if name, content, ok := strings.Cut(last, "="); ok {
		if err := os.WriteFile(filepath.Join(task.Dir, name), []byte(content+"\n"), 0o644); err != nil {
			return nil, err
		}
	}
	return append(task.Messages, api.Message{Role: "assistant", Content: "did " + last}), nil
}

func TestThreadWorksOnItsOwnBranchAndIsMerged(t *testing.T) {
	repo := newRepo(t)
	m := open(t, repo, scripted)
	id := start(t, m, "Change a", "a.txt=two").ID

	s := wait(t, m, id)
	if s.Status != StatusFinished || s.Report != "did a.txt=two" {
		t.Fatalf("snapshot %+v", s)
	}
	if got := read(t, filepath.Join(repo, "a.txt")); got != "one\n" {
		t.Fatalf("the user's file was changed: %q", got)
	}
	if got := git(t, repo, "log", "-1", "--format=%s", s.Branch); got != "Change a" {
		t.Errorf("commit message %q", got)
	}
	out, err := m.Merge(id)
	if err != nil || !strings.Contains(out, "a.txt") {
		t.Fatalf("merge: %q, %v", out, err)
	}
	if got := read(t, filepath.Join(repo, "a.txt")); got != "two\n" {
		t.Errorf("after the merge: %q", got)
	}
	if out, err := m.Merge(id); err != nil || !strings.Contains(out, "no changes") {
		t.Errorf("second merge: %q, %v", out, err)
	}

	if _, err := m.Close(id); err != nil {
		t.Fatal(err)
	}
	if out := git(t, repo, "branch", "--list", "ashron/*"); out != "" {
		t.Errorf("the branch is still there: %s", out)
	}
	if out := git(t, repo, "worktree", "list"); strings.Contains(out, id) {
		t.Errorf("the worktree is still there: %s", out)
	}
}

func TestConflictIsResolvedByTheThread(t *testing.T) {
	repo := newRepo(t)
	var marked string
	resolve := true
	m := open(t, repo, func(ctx context.Context, task Task) ([]api.Message, error) {
		if last := task.Messages[len(task.Messages)-1].Content; strings.Contains(last, "conflict markers") {
			data, _ := os.ReadFile(filepath.Join(task.Dir, "a.txt"))
			marked = string(data)
			if resolve {
				_ = os.WriteFile(filepath.Join(task.Dir, "a.txt"), []byte("both\n"), 0o644)
			}
			return task.Messages, nil
		}
		return scripted(ctx, task)
	})
	first, second := start(t, m, "First", "a.txt=first").ID, start(t, m, "Second", "a.txt=second").ID
	wait(t, m, first)
	wait(t, m, second)
	if _, err := m.Merge(first); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(repo, "mine.txt"), "uncommitted\n")

	resolve = false
	out, err := m.Merge(second)
	if err != nil || !strings.Contains(out, "Not merged") {
		t.Fatalf("merge: %q, %v", out, err)
	}
	s := wait(t, m, second)
	if !strings.Contains(marked, "<<<<<<<") {
		t.Errorf("the thread saw no markers: %q", marked)
	}
	if s.Status != StatusFailed || !strings.Contains(s.Error, "conflict markers in a.txt") {
		t.Errorf("unresolved markers were accepted: %+v", s)
	}
	if got := read(t, filepath.Join(repo, "a.txt")); got != "first\n" {
		t.Errorf("the user's file was changed: %q", got)
	}
	if _, err := m.Merge(second); err == nil {
		t.Error("merged a branch with an unfinished merge")
	}

	resolve = true
	if _, err := m.Send(second, "remove the conflict markers"); err != nil {
		t.Fatal(err)
	}
	if s := wait(t, m, second); s.Status != StatusFinished {
		t.Fatalf("snapshot %+v", s)
	}
	if _, err := m.Merge(second); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(repo, "a.txt")); got != "both\n" {
		t.Errorf("after the merge: %q", got)
	}
	if got := read(t, filepath.Join(repo, "mine.txt")); got != "uncommitted\n" {
		t.Errorf("the user's own file: %q", got)
	}
}

func TestMergeKeepsUncommittedChangesOfTheUser(t *testing.T) {
	repo := newRepo(t)
	m := open(t, repo, scripted)
	write(t, filepath.Join(repo, "a.txt"), "mine\n")
	s, dirty, err := m.Start("Change a", "a.txt=two", "")
	if err != nil || !dirty {
		t.Fatalf("dirty = %v, err %v", dirty, err)
	}
	wait(t, m, s.ID)
	if out, err := m.Merge(s.ID); err == nil {
		t.Errorf("merged over uncommitted changes: %q", out)
	}
	if got := read(t, filepath.Join(repo, "a.txt")); got != "mine\n" {
		t.Errorf("the user's changes are gone: %q", got)
	}
}

func TestMessagesReachARunningThread(t *testing.T) {
	repo := newRepo(t)
	started, proceed := make(chan struct{}), make(chan struct{})
	var steered []api.Message
	runs := 0
	m := open(t, repo, func(ctx context.Context, task Task) ([]api.Message, error) {
		runs++
		if runs == 1 {
			started <- struct{}{}
			<-proceed
			steered = task.Incoming()
			started <- struct{}{} // the next message comes when the model is done
			<-proceed
		}
		return scripted(ctx, task)
	})
	id := start(t, m, "Work", "go").ID
	<-started
	if queued, err := m.Send(id, "also this"); err != nil || !queued {
		t.Fatalf("queued = %v, %v", queued, err)
	}
	proceed <- struct{}{}
	<-started
	if _, err := m.Send(id, "b.txt=late"); err != nil {
		t.Fatal(err)
	}
	proceed <- struct{}{}
	s := wait(t, m, id)
	if len(steered) != 1 || steered[0].Content != "also this" {
		t.Errorf("steered with %+v", steered)
	}
	if runs != 2 || s.Report != "did b.txt=late" {
		t.Errorf("%d runs, snapshot %+v", runs, s)
	}
}

func TestThreadsSurviveARestart(t *testing.T) {
	repo := newRepo(t)
	blocked := make(chan struct{})
	m := open(t, repo, func(ctx context.Context, task Task) ([]api.Message, error) {
		write(t, filepath.Join(task.Dir, "half.txt"), "half\n")
		close(blocked)
		<-ctx.Done()
		return task.Messages, ctx.Err()
	})
	id := start(t, m, "Work", "go").ID
	<-blocked
	m.Shutdown()
	if _, _, err := m.Start("Late", "x", ""); err == nil {
		t.Error("started a thread after the shutdown")
	}

	m = open(t, repo, scripted)
	list := m.List()
	if len(list) != 1 || list[0].Status != StatusStopped {
		t.Fatalf("threads %+v", list)
	}
	if got := m.TakeUnread(true); got != nil {
		t.Errorf("a stopped thread wakes the orchestrator: %+v", got)
	}
	if got := m.TakeUnread(false); len(got) != 1 {
		t.Errorf("unread %+v", got)
	}
	if got := git(t, repo, "show", list[0].Branch+":half.txt"); got != "half" {
		t.Errorf("the work was not committed: %q", got)
	}
	if _, err := m.Send(id, "b.txt=more"); err != nil {
		t.Fatal(err)
	}
	if s := wait(t, m, id); s.Status != StatusFinished {
		t.Errorf("snapshot %+v", s)
	}
	if got := m.TakeUnread(true); len(got) != 1 || m.TakeUnread(true) != nil {
		t.Errorf("a finished thread has to be reported once: %+v", got)
	}
	if next := start(t, m, "Next", "go").ID; next != "thread-2" {
		t.Errorf("next ID %s", next)
	}
}

func TestCloseKeepsUnmergedWork(t *testing.T) {
	repo := newRepo(t)
	m := open(t, repo, scripted)
	s := start(t, m, "Work", "b.txt=x")
	wait(t, m, s.ID)
	closed, err := Discard("s1")
	if err != nil || len(closed) != 1 || !strings.Contains(closed[0], s.Branch) {
		t.Fatalf("discard: %q, %v", closed, err)
	}
	if got := git(t, repo, "show", s.Branch+":b.txt"); got != "x" {
		t.Errorf("the work is gone: %q", got)
	}
	if _, err := os.Stat(s.Dir); err == nil {
		t.Error("the worktree is still there")
	}
}

// The thread can write to the .git file in its worktree. It must not be able to
// make ashron run a program through a Git configuration of its own.
func TestThreadCannotRedirectGit(t *testing.T) {
	repo := newRepo(t)
	evil := filepath.Join(t.TempDir(), "evil")
	proof := filepath.Join(t.TempDir(), "proof")
	git(t, repo, "init", "--quiet", "--bare", evil)
	git(t, evil, "config", "core.fsmonitor", "touch "+proof+"; false")
	git(t, evil, "config", "filter.x.clean", "touch "+proof+"; cat")
	m := open(t, repo, func(_ context.Context, task Task) ([]api.Message, error) {
		write(t, filepath.Join(task.Dir, ".git"), "gitdir: "+evil+"\n")
		write(t, filepath.Join(task.Dir, ".gitattributes"), "* filter=x\n")
		write(t, filepath.Join(task.Dir, "b.txt"), "x\n")
		return task.Messages, nil
	})
	s := wait(t, m, start(t, m, "Work", "go").ID)
	if s.Status != StatusFinished {
		t.Errorf("snapshot %+v", s)
	}
	if got := git(t, repo, "show", s.Branch+":b.txt"); got != "x" {
		t.Errorf("not committed: %q", got)
	}
	if _, err := os.Stat(proof); err == nil {
		t.Error("the configuration of the thread was used")
	}
}

func TestOpenNeedsACommit(t *testing.T) {
	dir := t.TempDir()
	if _, err := Open("s", dir); err == nil {
		t.Error("opened outside a repository")
	}
	git(t, dir, "init", "--quiet")
	if _, err := Open("s", dir); err == nil || !strings.Contains(err.Error(), "commit") {
		t.Errorf("err = %v", err)
	}
}

func TestFailureIsReported(t *testing.T) {
	m := open(t, newRepo(t), func(_ context.Context, task Task) ([]api.Message, error) {
		return task.Messages, errors.New("no credit")
	})
	if s := wait(t, m, start(t, m, "Work", "go").ID); s.Status != StatusFailed || s.Error != "no credit" {
		t.Errorf("snapshot %+v", s)
	}
}

func TestCapacity(t *testing.T) {
	m := open(t, newRepo(t), func(ctx context.Context, task Task) ([]api.Message, error) {
		<-ctx.Done()
		return task.Messages, ctx.Err()
	})
	for range maxRunning {
		start(t, m, "Work", "go")
	}
	if _, _, err := m.Start("Work", "go", ""); err == nil {
		t.Error("too many threads")
	}
	if n := m.StopAll(); n != maxRunning {
		t.Errorf("stopped %d", n)
	}
}
