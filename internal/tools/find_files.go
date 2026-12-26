package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
)

const (
	maxFindResults    = 200
	defaultGrepLimit  = 100
	maxGrepLineLength = 300
	maxGrepFileSize   = 5 << 20
)

type FindFilesArgs struct {
	Pattern string `json:"pattern"`
	Path    string `json:"path"`
}

// FindFiles lists files whose path matches a glob pattern.
func FindFiles(ctx context.Context, _ *config.ToolsConfig, toolCallID string, argsJSON string) api.ToolResult {
	var args FindFilesArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return errorResult(toolCallID, fmt.Errorf("invalid arguments: %w", err))
	}
	if args.Pattern == "" {
		return errorResult(toolCallID, errors.New("pattern is required"))
	}
	match, err := compileGlob(args.Pattern)
	if err != nil {
		return errorResult(toolCallID, err)
	}
	root := searchRoot(args.Path)
	files, err := listFiles(ctx, root)
	if err != nil {
		return errorResult(toolCallID, err)
	}

	var found []string
	for _, f := range files {
		if match(f) {
			found = append(found, filepath.Join(root, f))
		}
	}
	if len(found) == 0 {
		return api.ToolResult{ToolCallID: toolCallID, Output: "No files matched."}
	}
	total := len(found)
	out := strings.Join(found[:min(total, maxFindResults)], "\n")
	if total > maxFindResults {
		out += fmt.Sprintf("\n[showing %d of %d files; use a narrower pattern or path]", maxFindResults, total)
	}
	return api.ToolResult{ToolCallID: toolCallID, Output: out}
}

type GrepFilesArgs struct {
	Pattern    string `json:"pattern"`
	Path       string `json:"path"`
	Glob       string `json:"glob"`
	IgnoreCase bool   `json:"ignore_case"`
	Context    int    `json:"context"`
	Limit      int    `json:"limit"`
}

// GrepFiles searches file contents with a regular expression.
func GrepFiles(ctx context.Context, _ *config.ToolsConfig, toolCallID string, argsJSON string) api.ToolResult {
	var args GrepFilesArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return errorResult(toolCallID, fmt.Errorf("invalid arguments: %w", err))
	}
	if args.Pattern == "" {
		return errorResult(toolCallID, errors.New("pattern is required"))
	}
	expr := args.Pattern
	if args.IgnoreCase {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return errorResult(toolCallID, fmt.Errorf("invalid regular expression (RE2 syntax): %w", err))
	}
	match := func(string) bool { return true }
	if args.Glob != "" {
		if match, err = compileGlob(args.Glob); err != nil {
			return errorResult(toolCallID, err)
		}
	}
	limit := args.Limit
	if limit <= 0 {
		limit = defaultGrepLimit
	}
	contextLines := min(max(args.Context, 0), 10)

	root := searchRoot(args.Path)
	var paths []string
	if st, err := os.Stat(root); err != nil {
		return errorResult(toolCallID, err)
	} else if !st.IsDir() {
		paths = []string{root}
	} else {
		files, err := listFiles(ctx, root)
		if err != nil {
			return errorResult(toolCallID, err)
		}
		for _, f := range files {
			// Links are skipped: they could lead out of the searched directory.
			p := filepath.Join(root, f)
			if st, err := os.Lstat(p); match(f) && err == nil && st.Mode().IsRegular() {
				paths = append(paths, p)
			}
		}
	}

	var out strings.Builder
	matches := 0
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return errorResult(toolCallID, err)
		}
		matches += grepFile(&out, p, re, contextLines, limit-matches)
		if matches >= limit {
			fmt.Fprintf(&out, "[stopped after %d matches; narrow the search or raise limit]\n", matches)
			break
		}
	}
	if matches == 0 {
		return api.ToolResult{ToolCallID: toolCallID, Output: "No matches found."}
	}
	return api.ToolResult{ToolCallID: toolCallID, Output: strings.TrimRight(out.String(), "\n")}
}

// grepFile appends matching lines as "path:line:text" (context lines use "-")
// and returns the number of matches. Binary and very large files are skipped.
func grepFile(out *strings.Builder, path string, re *regexp.Regexp, contextLines, limit int) int {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxGrepFileSize {
		return 0
	}
	data, err := os.ReadFile(path)
	if err != nil || isBinary(data) {
		return 0
	}

	lines := splitLines(string(data))
	matches, printed := 0, -1 // printed is the last line index already written
	for i, line := range lines {
		if !re.MatchString(line) {
			continue
		}
		from, to := max(i-contextLines, printed+1), min(i+contextLines, len(lines)-1)
		if contextLines > 0 && printed >= 0 && from > printed+1 {
			out.WriteString("--\n")
		}
		for j := from; j <= to; j++ {
			sep := "-"
			if re.MatchString(lines[j]) {
				sep = ":"
			}
			fmt.Fprintf(out, "%s%s%d%s%s\n", path, sep, j+1, sep, clipLine(lines[j], maxGrepLineLength))
		}
		printed = max(printed, to)
		matches++
		if matches >= limit {
			break
		}
	}
	return matches
}

func searchRoot(path string) string {
	if strings.TrimSpace(path) == "" {
		return "."
	}
	return filepath.Clean(path)
}

// skippedDirs are the well-known dependency and VCS directories.
var skippedDirs = map[string]bool{".git": true, ".hg": true, ".svn": true, "node_modules": true, ".venv": true, "__pycache__": true}

// IsIgnored reports whether a directory below root does not belong to the
// project itself: Git ignores it, or it is a well-known dependency or VCS
// directory.
func IsIgnored(ctx context.Context, root, dir string) bool {
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return false
	}
	for _, name := range strings.Split(rel, string(filepath.Separator)) {
		if skippedDirs[name] {
			return true
		}
	}
	// It fails if nothing is ignored, and outside a repository.
	return exec.CommandContext(ctx, "git", "-c", "core.fsmonitor=false", "-C", root,
		"check-ignore", "-q", "--", rel).Run() == nil
}

// listFiles returns the files below root, relative to it and sorted. Inside a
// git repository .gitignore is respected; elsewhere well-known dependency and
// VCS directories are skipped.
func listFiles(ctx context.Context, root string) ([]string, error) {
	if st, err := os.Stat(root); err != nil {
		return nil, err
	} else if !st.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", root)
	}

	// The fsmonitor hook is disabled because repository config must not be able
	// to run programs from a read-only, auto-approved tool.
	cmd := exec.CommandContext(ctx, "git", "-c", "core.fsmonitor=false", "-C", root,
		"ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if out, err := cmd.Output(); err == nil && len(out) > 0 {
		files := strings.Split(strings.TrimRight(string(out), "\x00"), "\x00")
		sort.Strings(files)
		return files, nil
	}

	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return nil // unreadable entries are not worth failing the search
		}
		if d.IsDir() {
			if p != root && skippedDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if rel, err := filepath.Rel(root, p); err == nil {
			files = append(files, rel)
		}
		return nil
	})
	return files, err
}

// compileGlob supports *, ?, [...], {a,b} and ** (any number of directories). A
// pattern without a slash matches the file name in any directory.
func compileGlob(pattern string) (func(path string) bool, error) {
	pattern = strings.TrimPrefix(filepath.ToSlash(pattern), "./")
	var re strings.Builder
	re.WriteString("^")
	if !strings.Contains(pattern, "/") {
		re.WriteString("(?:.*/)?")
	}
	depth := 0
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch {
		case strings.HasPrefix(pattern[i:], "**/"):
			re.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(pattern[i:], "**"):
			re.WriteString(".*")
			i++
		case c == '*':
			re.WriteString("[^/]*")
		case c == '?':
			re.WriteString("[^/]")
		case c == '[':
			end := strings.IndexByte(pattern[i+1:], ']')
			if end < 0 {
				return nil, fmt.Errorf("invalid glob %q: missing ]", pattern)
			}
			class := pattern[i+1 : i+1+end]
			if strings.HasPrefix(class, "!") {
				class = "^" + class[1:]
			}
			re.WriteString("[" + strings.ReplaceAll(class, `\`, `\\`) + "]")
			i += end + 1
		case c == '{':
			depth++
			re.WriteString("(?:")
		case c == '}' && depth > 0:
			depth--
			re.WriteString(")")
		case c == ',' && depth > 0:
			re.WriteString("|")
		default:
			// Copy whole runes so that non-ASCII names survive quoting.
			_, size := utf8.DecodeRuneInString(pattern[i:])
			re.WriteString(regexp.QuoteMeta(pattern[i : i+size]))
			i += size - 1
		}
	}
	re.WriteString("$")
	compiled, err := regexp.Compile(re.String())
	if err != nil {
		return nil, fmt.Errorf("invalid glob %q: %w", pattern, err)
	}
	return func(p string) bool { return compiled.MatchString(filepath.ToSlash(p)) }, nil
}

func isBinary(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0
}

// clipLine shortens a line to at most limit bytes without splitting a rune.
func clipLine(line string, limit int) string {
	if len(line) <= limit {
		return line
	}
	return strings.ToValidUTF8(line[:limit], "") + "… [line truncated]"
}

func errorResult(toolCallID string, err error) api.ToolResult {
	return api.ToolResult{ToolCallID: toolCallID, Output: "Error: " + err.Error(), Error: err}
}
