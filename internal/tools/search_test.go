package tools

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
)

func writeTree(t *testing.T, files map[string]string) {
	t.Helper()
	t.Chdir(t.TempDir())
	for name, content := range files {
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func jsonArgs(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestCompileGlob(t *testing.T) {
	for _, tt := range []struct {
		pattern, path string
		want          bool
	}{
		{"*.go", "a/b/c.go", true},
		{"*.go", "c.gob", false},
		{"**/*_test.go", "x_test.go", true},
		{"src/*.ts", "src/a/b.ts", false},
		{"src/**/*.{ts,tsx}", "src/a/b.tsx", true},
		{"src/**", "src/a/b", true},
		{"日本*.md", "docs/日本語.md", true},
		{"[!a]*.txt", "a.txt", false},
	} {
		match, err := compileGlob(tt.pattern)
		if err != nil {
			t.Fatal(err)
		}
		if got := match(tt.path); got != tt.want {
			t.Errorf("%q on %q: got %v", tt.pattern, tt.path, got)
		}
	}
}

func TestSearchRespectsGitignore(t *testing.T) {
	writeTree(t, map[string]string{
		".gitignore": "ignored/\n", "a.go": "package a\nfunc Foo() {}\n",
		"sub/b.go": "package b\nvar foo = 1\n", "ignored/c.go": "func Foo() {}\n", "bin": "Foo\x00",
	})
	if out, err := exec.Command("git", "init", "-q").CombinedOutput(); err != nil {
		t.Skipf("git: %v %s", err, out)
	}

	if got := FindFiles(context.Background(), nil, "", jsonArgs(FindFilesArgs{Pattern: "*.go"})).Output; got != "a.go\nsub/b.go" {
		t.Errorf("find_files = %q", got)
	}
	if got := GrepFiles(context.Background(), nil, "", jsonArgs(GrepFilesArgs{Pattern: "Foo"})).Output; got != "a.go:2:func Foo() {}" {
		t.Errorf("grep_files = %q", got)
	}
	got := GrepFiles(context.Background(), nil, "", jsonArgs(GrepFilesArgs{Pattern: "foo", IgnoreCase: true, Context: 1, Glob: "sub/*"})).Output
	if got != "sub/b.go-1-package b\nsub/b.go:2:var foo = 1" {
		t.Errorf("grep_files with context = %q", got)
	}
}

func TestReadFilePaging(t *testing.T) {
	writeTree(t, map[string]string{"f": "one\ntwo\nthree\nfour", "bin": "a\x00b", "empty": ""})
	cfg := &config.ToolsConfig{MaxOutputSize: 50000}

	got := ReadFile(cfg, "", jsonArgs(ReadFileArgs{Path: "f", Offset: 2, Limit: 2})).Output
	if got != "     2\ttwo\n     3\tthree\n[more lines follow; continue with offset=4]\n" {
		t.Errorf("got %q", got)
	}
	if res := ReadFile(cfg, "", jsonArgs(ReadFileArgs{Path: "f", Offset: 9})); res.Error == nil {
		t.Error("an offset past the end must fail")
	}
	if res := ReadFile(cfg, "", jsonArgs(ReadFileArgs{Path: "bin"})); res.Error == nil {
		t.Error("binary files must be refused")
	}
	if got := ReadFile(cfg, "", jsonArgs(ReadFileArgs{Path: "empty"})).Output; got != "[empty file]" {
		t.Errorf("got %q", got)
	}
}

func TestSearchAndReplaceSafety(t *testing.T) {
	writeTree(t, map[string]string{"f": "x = 1\ny\nx = 1\n", "crlf": "a\r\nb\r\n", "tabs": "\tfoo()\n"})

	if res := SearchAndReplace(nil, "", jsonArgs(SearchAndReplaceArgs{Path: "f", Search: "x = 1", Replace: "x = 2"})); res.Error == nil || !strings.Contains(res.Output, "2 places") {
		t.Errorf("ambiguous edits must fail: %q", res.Output)
	}
	if res := SearchAndReplace(nil, "", jsonArgs(SearchAndReplaceArgs{Path: "tabs", Search: "    foo()", Replace: "bar()"})); !strings.Contains(res.Output, "whitespace") {
		t.Errorf("expected a whitespace hint: %q", res.Output)
	}
	if res := SearchAndReplace(nil, "", jsonArgs(SearchAndReplaceArgs{Path: "crlf", Search: "a\nb", Replace: "a\nc"})); res.Error != nil {
		t.Errorf("CRLF edit failed: %v", res.Error)
	}
	if got, _ := os.ReadFile("crlf"); string(got) != "a\r\nc\r\n" {
		t.Errorf("line endings changed: %q", got)
	}
}

func TestPreviewEdit(t *testing.T) {
	writeTree(t, map[string]string{"f": "a\nb\nc\n"})
	tc := api.ToolCall{Function: api.FunctionCall{Name: "search_and_replace", Arguments: jsonArgs(SearchAndReplaceArgs{Path: "f", Search: "b", Replace: "B"})}}
	want := "     1  a\n-    2  b\n+    2  B\n     3  c"
	if got := PreviewEdit(tc); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if got, _ := os.ReadFile("f"); string(got) != "a\nb\nc\n" {
		t.Error("the preview changed the file")
	}
}
