package tools

import (
	"context"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
)

// ToolInfo represents the structure of a tool's metadata
type ToolInfo struct {
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Parameters  api.FunctionParameters `json:"parameters"`
	callback    func(toolsConfig *config.ToolsConfig, toolCallID string, args string) api.ToolResult
	// ctxCallback is used instead of callback by tools that can take long and
	// therefore stop when the user cancels.
	ctxCallback func(ctx context.Context, toolsConfig *config.ToolsConfig, toolCallID string, args string) api.ToolResult
}

// GetAllTools contains the metadata for all available tools
func GetAllTools() []ToolInfo {
	return append([]ToolInfo{
		{
			Name:        "get_tool_result",
			Description: "Retrieve the full output of a previous tool call by its ID. Tool results from earlier turns are stored by ID to save tokens; use this when you need the complete content.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"id": {
						Type:        "string",
						Description: "The tool call ID whose result to retrieve",
					},
				},
				Required: []string{"id"},
			},
			callback: nil, // handled directly in Executor.Execute
		},
		{
			Name:        "read_file",
			Description: "Read a text file, or look at an image (PNG, JPEG, GIF, WebP). Every line is prefixed with its line number and a tab, which are not part of the file. Returns up to 2000 lines; use offset and limit for the rest of a large file.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"path": {
						Type:        "string",
						Description: "The file path to read",
					},
					"offset": {
						Type:        "integer",
						Description: "First line to read, 1-based (default: 1)",
					},
					"limit": {
						Type:        "integer",
						Description: "Maximum number of lines to read (default: 2000)",
					},
				},
				Required: []string{"path"},
			},
			callback: ReadFile,
		},
		{
			Name:        "read_skill",
			Description: "Read the full SKILL.md content for an installed skill by name",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"name": {
						Type:        "string",
						Description: "Skill name from discovered skills list",
					},
				},
				Required: []string{"name"},
			},
			callback: ReadSkill,
		},
		{
			Name:        "write_file",
			Description: "Create a file, or completely replace an existing one. To change part of an existing file use search_and_replace instead.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"path": {
						Type:        "string",
						Description: "The file path to write",
					},
					"content": {
						Type:        "string",
						Description: "The content to write",
					},
				},
				Required: []string{"path", "content"},
			},
			callback: WriteFile,
		},
		{
			Name:        "search_and_replace",
			Description: "Edit a file by replacing an exact piece of text. The search text must match the file exactly, including indentation, and must be unique in the file unless replace_all is set. Read the file first. Preferred way to edit existing files.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"path": {
						Type:        "string",
						Description: "The file path to edit",
					},
					"search": {
						Type:        "string",
						Description: "The exact text to replace, without line number prefixes",
					},
					"replace": {
						Type:        "string",
						Description: "The replacement text",
					},
					"replace_all": {
						Type:        "boolean",
						Description: "Replace every occurrence instead of requiring a unique match (default: false)",
					},
				},
				Required: []string{"path", "search", "replace"},
			},
			callback: SearchAndReplace,
		},
		{
			Name:        "multi_edit",
			Description: "Make several replacements in one file at once. Each edit follows the rules of search_and_replace and sees the result of the edits before it. If one fails, none is applied. Use this instead of repeated search_and_replace calls on the same file.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"path": {Type: "string", Description: "The file path to edit"},
					"edits": {
						Type:        "array",
						Description: "The replacements, in order",
						Items: &api.FunctionProperty{
							Type: "object",
							Properties: map[string]api.FunctionProperty{
								"search":      {Type: "string", Description: "The exact text to replace, without line number prefixes"},
								"replace":     {Type: "string", Description: "The replacement text"},
								"replace_all": {Type: "boolean", Description: "Replace every occurrence instead of requiring a unique match (default: false)"},
							},
							Required: []string{"search", "replace"},
						},
					},
				},
				Required: []string{"path", "edits"},
			},
			callback: MultiEdit,
		},
		{
			Name:        "replace_range",
			Description: "Replace a 1-based inclusive line range in a file. Line numbers shift after every edit, so read the file again before the next replace_range.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"path": {
						Type:        "string",
						Description: "The file path to edit",
					},
					"start_line": {
						Type:        "integer",
						Description: "Start line number (1-based, inclusive)",
					},
					"end_line": {
						Type:        "integer",
						Description: "End line number (1-based, inclusive)",
					},
					"content": {
						Type:        "string",
						Description: "Replacement content for that line range",
					},
				},
				Required: []string{"path", "start_line", "end_line", "content"},
			},
			callback: ReplaceRange,
		},
		{
			Name:        "execute_command",
			Description: "Run a shell command with sh -c and return its combined output and exit status. Each call is a new shell: the directory and variables do not carry over. The command has no terminal and no input, so use non-interactive flags. Start servers, watchers and other commands that do not end by themselves with background set.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"command": {
						Type:        "string",
						Description: "The command to execute",
					},
					"working_dir": {
						Type:        "string",
						Description: "Working directory for the command (optional)",
					},
					"sandbox_mode": {
						Type:        "string",
						Description: "'auto' (default) or 'off'. 'off' runs without the sandbox and always asks the user; use it only when the sandbox is what makes a necessary command fail",
					},
					"timeout_seconds": {
						Type:        "integer",
						Description: "Stop the command after this many seconds (default and maximum: the configured command_timeout)",
					},
					"background": {
						Type:        "boolean",
						Description: "Return at once and leave the command running. Read its output with command_output and end it with stop_command (default: false)",
					},
				},
				Required: []string{"command"},
			},
			ctxCallback: ExecuteCommand,
		},
		{
			Name:        "command_output",
			Description: "Return what a background command has printed since the last call, and whether it is still running. Without an id, list the background commands.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"id":           {Type: "string", Description: "ID of the background command, e.g. bg-1"},
					"wait_seconds": {Type: "integer", Description: "Wait up to this many seconds for new output (default: 0, maximum: 60)"},
				},
				Required: []string{},
			},
			ctxCallback: CommandOutput,
		},
		{
			Name:        "stop_command",
			Description: "Stop a background command and everything it started. Stop the ones you no longer need before you finish.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"id": {Type: "string", Description: "ID of the background command, e.g. bg-1"},
				},
				Required: []string{"id"},
			},
			callback: StopCommand,
		},
		{
			Name:        "update_todos",
			Description: "Keep the todo list of the current task, which the user sees. Use it for work with three or more steps: send the whole list when you start, and again whenever a step is started or completed. Keep exactly one step in_progress.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"todos": {
						Type:        "array",
						Description: "The complete list, replacing the previous one",
						Items: &api.FunctionProperty{
							Type: "object",
							Properties: map[string]api.FunctionProperty{
								"content": {Type: "string", Description: "The step, in a few words"},
								"status":  {Type: "string", Enum: []string{"pending", "in_progress", "completed"}},
							},
							Required: []string{"content", "status"},
						},
					},
				},
				Required: []string{"todos"},
			},
			callback: UpdateTodos,
		},
		{
			Name:        "find_files",
			Description: "Find files by glob pattern, e.g. '**/*_test.go', 'src/**/*.{ts,tsx}' or 'Makefile'. A pattern without a slash matches file names in any directory. Files ignored by git are skipped.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"pattern": {
						Type:        "string",
						Description: "Glob pattern, matched against the path relative to the searched directory",
					},
					"path": {
						Type:        "string",
						Description: "Directory to search (default: current directory)",
					},
				},
				Required: []string{"pattern"},
			},
			ctxCallback: FindFiles,
		},
		{
			Name:        "grep_files",
			Description: "Search file contents with a regular expression (RE2 syntax). Returns path:line:text. Files ignored by git are skipped. Prefer this over running grep.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"pattern": {
						Type:        "string",
						Description: "Regular expression, matched line by line",
					},
					"path": {
						Type:        "string",
						Description: "File or directory to search (default: current directory)",
					},
					"glob": {
						Type:        "string",
						Description: "Only search files matching this glob, e.g. '*.go'",
					},
					"ignore_case": {
						Type:        "boolean",
						Description: "Case-insensitive search (default: false)",
					},
					"context": {
						Type:        "integer",
						Description: "Lines of context around each match, 0-10 (default: 0)",
					},
					"limit": {
						Type:        "integer",
						Description: "Maximum number of matches (default: 100)",
					},
				},
				Required: []string{"pattern"},
			},
			ctxCallback: GrepFiles,
		},
		{
			Name:        "list_directory",
			Description: "List files in a directory",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"path": {
						Type:        "string",
						Description: "The directory path to list",
					},
				},
				Required: []string{"path"},
			},
			callback: ListDirectory,
		},
		{
			Name:        "spawn_subagent",
			Description: "Start a subagent that works in the background with its own context window. The agent parameter selects what kind; the system prompt lists them. It knows nothing about this conversation, so the prompt must contain everything it needs. Use subagents for broad research whose details you do not need, and for independent pieces of work that can run in parallel, but never let two of them change the same files. Collect the outcome with wait_subagent.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"prompt": {
						Type:        "string",
						Description: "The complete task, including paths, constraints and what to report",
					},
					"agent": {
						Type:        "string",
						Description: "Kind of subagent, e.g. explore (default, read-only) or worker (can edit files)",
					},
				},
				Required: []string{"prompt"},
			},
			callback: SpawnSubagent,
		},
		{
			Name:        "send_subagent_input",
			Description: "Send additional input to an existing subagent",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"id": {
						Type:        "string",
						Description: "Subagent ID",
					},
					"input": {
						Type:        "string",
						Description: "Input text to send",
					},
				},
				Required: []string{"id", "input"},
			},
			callback: SendSubagentInput,
		},
		{
			Name:        "wait_subagent",
			Description: "Wait until all given subagents have finished, and return the status and final report of each",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"ids": {
						Type:        "array",
						Description: "Subagent IDs",
						Items:       &api.FunctionProperty{Type: "string"},
					},
					"timeout_seconds": {
						Type:        "integer",
						Description: "How many seconds to wait (default: 600)",
					},
				},
				Required: []string{"ids"},
			},
			ctxCallback: WaitSubagent,
		},
		{
			Name:        "list_subagents",
			Description: "List currently known subagents and their status",
			Parameters: api.FunctionParameters{
				Type:       "object",
				Properties: map[string]api.FunctionProperty{},
				Required:   []string{},
			},
			callback: ListSubagents,
		},
		{
			Name:        "get_subagent_log",
			Description: "Get the current (possibly partial) output log of a subagent. Works while the subagent is still running.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"id": {
						Type:        "string",
						Description: "Subagent ID",
					},
				},
				Required: []string{"id"},
			},
			callback: GetSubagentLogTool,
		},
		{
			Name:        "close_subagent",
			Description: "Close a subagent and release its resources",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"id": {
						Type:        "string",
						Description: "Subagent ID",
					},
				},
				Required: []string{"id"},
			},
			callback: CloseSubagent,
		},
		{
			Name:        "fetch_url",
			Description: "Fetch the content of a URL. HTML pages are automatically converted to plain text.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"url": {
						Type:        "string",
						Description: "The URL to fetch",
					},
					"raw": {
						Type:        "boolean",
						Description: "Return raw content without stripping HTML tags (default: false)",
					},
					"timeout_seconds": {
						Type:        "integer",
						Description: "Request timeout in seconds (default: 30)",
					},
				},
				Required: []string{"url"},
			},
			ctxCallback: FetchURL,
		},
		{
			Name:        "web_search",
			Description: "Search the web and return titles, URLs and excerpts. Use it for information that is recent or that the project does not contain, then read promising pages with fetch_url.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"query": {Type: "string", Description: "What to search for"},
				},
				Required: []string{"query"},
			},
			ctxCallback: WebSearch,
		},
		{
			Name:        AskUserTool,
			Description: "Ask the user a question and wait for the answer. Use it only when the answer changes what you do and you cannot find it out yourself. Do not use it to ask for permission. The user can always answer in their own words.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"question": {Type: "string", Description: "One specific question"},
					"options": {
						Type:        "array",
						Description: "Up to 9 short answers to choose from, the recommended one first (optional)",
						Items:       &api.FunctionProperty{Type: "string"},
					},
				},
				Required: []string{"question"},
			},
			callback: nil, // answered by the front end
		},
		{
			Name:        "memory_write",
			Description: "Save or update persistent memory that survives across sessions. Use scope=\"global\" for notes that apply to all projects, or scope=\"project\" (default) for notes specific to the current project. The content completely replaces the existing memory for that scope.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"content": {
						Type:        "string",
						Description: "Markdown content to store. Completely replaces the current memory for the scope.",
					},
					"scope": {
						Type:        "string",
						Description: "\"global\" (all projects) or \"project\" (this project only, default)",
					},
				},
				Required: []string{"content"},
			},
			callback: MemoryWrite,
		},
		{
			Name:        "memory_list",
			Description: "Show the current contents of both global and project memory files, along with their file paths.",
			Parameters: api.FunctionParameters{
				Type:       "object",
				Properties: map[string]api.FunctionProperty{},
				Required:   []string{},
			},
			callback: MemoryList,
		},
		{
			Name:        "scratchpad_write",
			Description: "Write a note to the session scratchpad. Scratchpad entries survive context compaction but are discarded when the session ends. Use this to track progress, decisions, file changes, and other notes during long tasks.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"key": {
						Type:        "string",
						Description: "A short label for this note (e.g. \"progress\", \"decisions\", \"changed_files\")",
					},
					"content": {
						Type:        "string",
						Description: "The note content (markdown). Replaces any existing content for this key.",
					},
				},
				Required: []string{"key", "content"},
			},
			callback: ScratchpadWrite,
		},
		{
			Name:        "scratchpad_read",
			Description: "Read scratchpad entries. If key is omitted, returns all entries. Use this to recall progress notes after context compaction.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"key": {
						Type:        "string",
						Description: "Key to read (optional — omit to list all entries)",
					},
				},
				Required: []string{},
			},
			callback: ScratchpadRead,
		},
		{
			Name:        "get_diagnostics",
			Description: "Get language server diagnostics (errors, warnings) for a source file. Requires the appropriate language server to be installed (gopls for Go, pyright for Python, typescript-language-server for TS/JS, rust-analyzer for Rust, clangd for C/C++).",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"path": {
						Type:        "string",
						Description: "Path to the source file to check",
					},
				},
				Required: []string{"path"},
			},
			callback: GetDiagnostics,
		},
	}, threadToolInfos()...)
}

func GetBuiltinTools() []api.Tool {
	srcTools := GetAllTools()
	tools := make([]api.Tool, 0, len(srcTools))
	for _, t := range srcTools {
		tools = append(tools, api.Tool{
			Type: "function",
			Function: api.FunctionDef{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  t.Parameters,
			},
		})
	}
	return tools
}
