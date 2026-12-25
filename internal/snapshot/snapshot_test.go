package snapshot

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func newRepo(t *testing.T) string {
	t.Helper()
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	dir := t.TempDir()
	if out, err := exec.Command("git", "-C", dir, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	return dir
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if os.IsNotExist(err) {
		return "<missing>"
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func expect(t *testing.T, dir string, want map[string]string) {
	t.Helper()
	for name, content := range want {
		if got := read(t, dir, name); got != content {
			t.Errorf("%s = %q, want %q", name, got, content)
		}
	}
}

func TestRevertAndUnrevert(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "edited.txt", "crlf\r\n")
	write(t, dir, "日本 語.txt", "deleted later")
	write(t, dir, "mine.txt", "mine")
	write(t, dir, ".gitignore", "ignored.txt\n")
	write(t, dir, ".gitattributes", "* text=auto eol=lf\n*.txt filter=broken\n")
	r := New(dir)
	defer r.Close()

	r.Track(func() {
		write(t, dir, "edited.txt", "first")
		write(t, dir, "new/deep/file.txt", "new")
		write(t, dir, "ignored.txt", "ignored")
	})
	write(t, dir, "mine.txt", "edited by the user between the steps")
	r.Track(func() {
		write(t, dir, "edited.txt", "second")
		if err := os.Remove(filepath.Join(dir, "日本 語.txt")); err != nil {
			t.Fatal(err)
		}
	})
	r.Track(func() {})

	steps := r.Take()
	if len(steps) != 2 || len(r.Take()) != 0 {
		t.Fatalf("steps = %+v", steps)
	}
	if !slices.Equal(steps[0].Paths, []string{"edited.txt", "new/deep/file.txt"}) {
		t.Errorf("paths = %q", steps[0].Paths)
	}

	done, err := r.Revert(steps)
	if err != nil {
		t.Fatal(err)
	}
	if len(done.Paths) != 3 || len(done.Skipped) != 0 {
		t.Errorf("restored = %+v", done)
	}
	expect(t, dir, map[string]string{
		"edited.txt": "crlf\r\n", "日本 語.txt": "deleted later", "new/deep/file.txt": "<missing>",
		"mine.txt": "edited by the user between the steps", "ignored.txt": "ignored",
	})
	if _, err := os.Stat(filepath.Join(dir, "new")); err == nil {
		t.Error("the new directory is still there")
	}

	if _, err := r.Unrevert(done); err != nil {
		t.Fatal(err)
	}
	expect(t, dir, map[string]string{"edited.txt": "second", "日本 語.txt": "<missing>", "new/deep/file.txt": "new"})

	out, err := exec.Command("git", "-C", dir, "status", "--porcelain").Output()
	if err != nil || strings.Contains(string(out), "A ") {
		t.Errorf("the user's index changed: %v %s", err, out)
	}
}

func TestModesAndLinks(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "run.sh", "#!/bin/sh\n")
	script, link := filepath.Join(dir, "run.sh"), filepath.Join(dir, "link")
	if err := errors.Join(os.Chmod(script, 0o755), os.Symlink("run.sh", link)); err != nil {
		t.Fatal(err)
	}
	r := New(dir)
	defer r.Close()
	r.Track(func() {
		if err := errors.Join(os.Remove(script), os.Remove(link)); err != nil {
			t.Fatal(err)
		}
		write(t, dir, "link/inside.txt", "a directory now")
	})
	if _, err := r.Revert(r.Take()); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(script); err != nil || st.Mode().Perm() != 0o755 {
		t.Errorf("run.sh: %v %v", st, err)
	}
	if target, err := os.Readlink(link); err != nil || target != "run.sh" {
		t.Errorf("link = %q, %v", target, err)
	}
}

// Content that is not captured could not be brought back by Unrevert.
func TestUncapturedContentIsNotOverwritten(t *testing.T) {
	dir := newRepo(t)
	write(t, dir, "data", "small")
	r := New(dir)
	defer r.Close()
	big := strings.Repeat("x", maxFileSize+1)
	r.Track(func() { write(t, dir, "data", big) })
	done, err := r.Revert(r.Take())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(done.Skipped, []string{"data"}) || read(t, dir, "data") != big {
		t.Errorf("restored = %+v", done)
	}
}

func TestSubdirectoryAndRestart(t *testing.T) {
	root := newRepo(t)
	write(t, root, "app/a.txt", "old")
	write(t, root, "other/b.txt", "old")
	r := New(filepath.Join(root, "app"))
	r.Track(func() {
		write(t, root, "app/a.txt", "new")
		write(t, root, "other/b.txt", "new")
	})
	steps := r.Take()
	r.Close()

	r = New(filepath.Join(root, "app"))
	defer r.Close()
	if _, err := r.Revert(steps); err != nil {
		t.Fatal(err)
	}
	expect(t, root, map[string]string{"app/a.txt": "old", "other/b.txt": "new"})
}

func TestWithoutGit(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	r := New(t.TempDir())
	ran := false
	r.Track(func() { ran = true })
	if !ran || len(r.Take()) != 0 {
		t.Error("the tool must run and nothing be recorded")
	}
	var none *Recorder
	none.Track(func() {})
	none.Close()
}
