# Ashron - AI Coding Assistant

[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)

Ashron is a TUI-based AI coding assistant for developers. It provides an interactive terminal interface for AI-assisted programming with OpenAI and any OpenAI-compatible API.

## Features

- **Beautiful TUI Interface** - Built with Bubble Tea framework for a smooth terminal experience
- **Startup Build Info** - Shows version/commit/build date in the startup header
- **Streaming Chat** - Real-time streaming responses for natural conversation flow
- **Coding Agent** - Searches, reads and edits files and runs commands until the task is done; every edit is shown as a diff
- **Undo and Redo** - `/undo` takes back the last prompt together with the file changes that followed it
- **Images** - Attach screenshots with `@shot.png`; the model can also look at image files itself
- **Web Search** - With Exa, Tavily, Brave or your own SearXNG
- **Headless Mode** - `ashron -p "..."` runs one prompt without the TUI, for scripts and CI, optionally with JSON output
- **Custom Slash Commands** - Add your own `/name` commands from local markdown templates
- **Long Paste Compaction** - Large pasted user input is automatically compacted in TUI display with omission markers
- **Context Management** - Smart context compaction with `/compact` command
- **Flexible Configuration** - YAML-based configuration with environment variable support
- **Session Management** - Continue the last session, pick one from a list, or manage them in the app
- **Memory** - The model can keep notes for later sessions, per project or for all of them
- **Safety First** - Tool approval system with danger hints and detail toggle
- **Docker Sandboxes** - Run all of Ashron in a microVM with a ready-made [kit](#docker-sandboxes)
- **AGENTS.md** - [AGENTS.md](https://agents.md) supported.
- **ACP Support** - Run as an [Agent Client Protocol](https://agentclientprotocol.com/) server for JetBrains IDE and Zed integration
- **Subagents** - Research and self-contained changes run in parallel, each with its own context window; define your own kinds of agents
- **Orchestrator** - `/orchestrate` turns Ashron into a coordinator that splits your request into threads, which work in parallel on their own Git branches
- **MCP Client Support** - The model can use the tools of external [Model Context Protocol](https://modelcontextprotocol.io/) servers (stdio and HTTP, with OAuth login)

## Installation

### Pre-built Binaries

Download the archive for Linux, macOS or Windows from [Releases](https://github.com/tokuhirom/ashron/releases/latest), unpack it and put `ashron` into your `PATH`.

### Using Go

Go 1.26 or higher is required.

```bash
go install github.com/tokuhirom/ashron/cmd/ashron@latest
```

### From Source

```bash
git clone https://github.com/tokuhirom/ashron.git
cd ashron
go build -o ashron ./cmd/ashron
```

## Quick Start

1. Set your OpenAI API key:
```bash
export OPENAI_API_KEY=your_api_key_here
```

2. Run Ashron:
```bash
ashron
```

3. Start chatting! Try:
```
> Help me write a function to calculate fibonacci numbers
> The tests in internal/foo fail. Find out why and fix it
```

## Configuration

Ashron loads its configuration from `$XDG_CONFIG_HOME/ashron/ashron.yaml` (defaults to `~/.config/ashron/ashron.yaml`).

If no config file is found, a default one is created automatically.

### Example Configuration

```yaml
# Active provider and model
default:
  provider: openai
  model: gpt-6.2-sol

# Provider definitions
providers:
  openai:
    type: openai-responses   # OpenAI itself (/v1/responses)
    base_url: https://api.openai.com/v1
    # api_key: ${MY_OPENAI_KEY}  (or use the OPENAI_API_KEY env var)
    timeout: 5m               # longest silence before a request is given up
    models:
      gpt-6.2-sol:
        model: gpt-6.2-sol
        # reasoning_effort: high
        # max_output_tokens: 32000
        # images: false       # for models that do not accept images
        # response_format, seed and parallel_tool_calls are passed on as well
        context:
          max_tokens: 200000  # context window to use
  # Example: local llama.cpp / vLLM server with sampling parameters
  local:
    type: openai-compat      # any server with an OpenAI-compatible /chat/completions
    base_url: http://localhost:8080/v1
    api_key: dummy
    models:
      llama:
        model: llama-3
        temperature: 0.8
        top_p: 0.9              # nucleus sampling
        min_p: 0.05             # minimum probability sampling
        top_k: 40               # top-k sampling
        frequency_penalty: 0.5  # penalize frequent tokens
        presence_penalty: 0.2   # penalize already-used tokens
        stop:                   # stop sequences
          - "<|end|>"

# Tools Configuration
tools:
  auto_approve_tools:
    - read_file
    - read_skill
    - list_directory
    - get_diagnostics
    - mcp__github__get_*      # MCP tools; * matches anything
  auto_approve_commands:
    - /^git (status|diff|log|show)( .*)?$/
  # Never run these, not even with --yolo
  # deny_tools: [fetch_url, "mcp__github__delete_*"]
  # deny_commands: [git push, "/^rm .*-rf/"]
  max_output_size: 50000
  command_timeout: 10m
  sandbox_mode: auto # auto|off|external, see "Sandboxing"
  # snapshots: false  # don't record file changes for /undo
  # formatters: true  # see "Formatters"
  # web_search:       # see "Web Search"
  #   provider: exa

# Default Context Management
default_context:
  max_messages: 500
  max_tokens: 65535       # match this to your model
  compaction_ratio: 0.8   # compact when this much of max_tokens is used
  auto_compact: true

# Enable debug logs to $XDG_DATA_HOME/ashron/logs/
debug: false
```

`${NAME}` in `api_key` and in the `env`, `headers` and `url` of MCP servers is replaced with that environment variable.

Each part of a command such as `git add . && make` has to match `auto_approve_commands` on its own. Commands with substitutions (`$(...)`) or redirections always ask.

`deny_commands` takes the beginning of a command (`git push` also covers `git push origin main`) or a `/regular expression/`, and is checked against each part of a compound command. It keeps the model from doing something by mistake. It is no security boundary, because a shell command can be written in many ways.

> **Upgrading:** config files created by older versions contain `max_messages: 50`, `compaction_ratio: 0.5` and the retired model `gpt-4-turbo-preview`. Ashron does not change your file, so please update these values by hand.

## Commands

### In-App Commands

- `/help` - Show available commands
- `/clear` - Clear screen
- `/new` - Start a new chat session
- `/undo`, `/redo` - Take back the last prompt and the file changes that followed it, or bring them back
- `/editor` - Write the message in `$VISUAL` or `$EDITOR`
- `/compact` - Manually compact conversation context
- `/config` - Display current configuration
- `/status` - Show runtime status (model, approvals, sandbox, cwd, loaded `AGENTS.md` files)
- `/sessions [list|resume <id>|delete <id>]` - Manage persisted sessions
- `/tools` - Show tools and approval policy
- `/mcp [reconnect|login <server>|logout <server>]` - Show the MCP servers and their tools, connect to them again, or [log in](#mcp-login)
- `/agents` - List the kinds of subagents and those of this session
- `/orchestrate [on|off]` - Delegate work to parallel threads (see [Orchestrator](#orchestrator))
- `/threads [show <id>|diff <id>|send <id> <message>|stop <id>|close <id>]` - Show the threads, talk to one directly, stop or remove it. Also works while Ashron is busy
- `/skills` - List locally available skills, and the ignored ones with the reason (see [Skills](#skills))
- `/commands` - List discovered custom slash commands
- `/model [name]` - Show available models or switch to a different model
- `/commit` - Generate and commit a git commit message
- `/init` - Let the model study the project and write AGENTS.md
- `/quit`, `/exit` - Exit application

### Keyboard Shortcuts

- `Enter` - Send message. While Ashron is working, the message is delivered with the next step
- `Ctrl+G` - Edit the message in `$VISUAL` or `$EDITOR`
- `Shift+Tab` - Toggle collaboration mode (`Default` / `Accept edits` / `Plan`)
- `Ctrl+J` - Insert new line in input
- `Esc` - Stop the current request or command / reject pending tool calls / close command completion
- `Ctrl+C` - Cancel all running operations (API, subagents and threads) or exit
- `Ctrl+P` / `Ctrl+N`, `PgUp` / `PgDn` - Scroll
- `Ctrl+L` - Clear the screen. The conversation is kept, scroll up to read it
- `y` / `s` / `n` / `d` - Approve once / approve and remember for this session / reject / toggle details for pending tool calls
- `Ctrl+Y` / `Ctrl+S` / `Ctrl+R` - Approve once / allow for this session / reject a tool call of a subagent or thread
- `Tab` / `Up` / `Down` - Navigate the completion of commands, models and `@` paths

In `Plan` mode, assistant responses are automatically saved under `~/.local/share/ashron/plans/` (or `$XDG_DATA_HOME/ashron/plans`).

### Shell Commands

Start the input with `!` to run a shell command yourself, e.g. `!git status`. It runs at once, without sandbox or approval. The model sees the command and its output with your next message.

### Undo and Redo

`/undo` removes your last prompt and everything after it from the conversation, restores the files that the agent changed, and puts the prompt back into the input field. Repeat it to go back further. `/redo` works until you send the next prompt.

- Files can only be restored in a Git repository. Ashron keeps their contents in a separate object database in `$XDG_DATA_HOME/ashron/snapshots` for 14 days, and never touches your index, branches or commits.
- Covered are the files below the working directory that the edit tools, commands and MCP tools changed. Not covered are files ignored by Git, files over 10 MiB, changes by background commands, and anything else a command did, such as a commit or a request to a server.
- Files that the agent did not change are left alone. Your own later edits to a file that it did change are undone as well, and `/redo` brings them back.

### Images

Mention an image as `@path/to/shot.png` (PNG, JPEG, GIF or WebP) to attach it. The model can look at images in the project with `read_file`, and it sees images that MCP tools return. Large images are scaled down to 2000 pixels. Set `images: false` for a model that only reads text.

### Project Instructions

Ashron reads `AGENTS.md` from the root of the repository down to the working directory, and your own `$XDG_CONFIG_HOME/ashron/AGENTS.md` for all projects. In a directory without `AGENTS.md`, it uses `CLAUDE.md`.

Files further down, such as `frontend/AGENTS.md`, are read once the model reads or edits a file in that directory or below it, or runs a command with it as the working directory. The model gets them with its next request, so they come after the first file operation there. A path inside a shell command, such as `cat frontend/app.ts`, does not count, and neither do searches. Directories that Git ignores are left out, so instructions in dependencies have no effect.

`/status` lists the files that the model has in the current conversation.

### Sessions

Every conversation is saved in `$XDG_DATA_HOME/ashron/sessions`. `ashron` starts a new one. To go on with an earlier one:

- `ashron --continue` - the last session of the current directory
- `ashron --pick` - choose from a list
- `ashron --resume <id>` - a certain session; its ID is shown when you exit
- `/sessions` - list, resume or delete sessions in the app

### Memory

The model can save notes with `memory_write`, which asks for your approval. Ask for it with e.g. "remember that the tests need Docker". The notes are added to the system prompt of later sessions. They are Markdown files in `$XDG_DATA_HOME/ashron/memory`, `MEMORY.md` for all projects and one file for each working directory, which you can edit or delete.

## Available Tools

### File Operations
- **find_files** - Find files by glob, respecting `.gitignore`
- **grep_files** - Search file contents by regular expression, respecting `.gitignore`
- **read_file** - Read a file, or a range of lines of a long one
- **read_skill** - Read full `SKILL.md` content for an installed skill by name
- **write_file** - Write content with change summary (`lines old->new, +/ -`), atomic apply, and overwrite backup
- **search_and_replace** - Replace a unique piece of text (or all matches with `replace_all`) with backup
- **multi_edit** - Make several replacements in one file, all or none
- **replace_range** - Replace a specific 1-based line range in a file with backup
- **list_directory** - List files in a directory
- **get_diagnostics** - Get the errors and warnings of a language server for a file. The server has to be installed: gopls, pyright or pylsp, typescript-language-server, rust-analyzer, clangd or solargraph

### Command Execution
- **execute_command** - Execute shell commands with timeout, cancellation and OS sandboxing (`sandbox-exec` on macOS, `bwrap` on Linux)
- **command_output**, **stop_command** - Read and stop commands that `execute_command` started in the background, such as a development server

### Web
- **fetch_url** - Fetch a page as text
- **web_search** - Search the web (see [Web Search](#web-search))

### Planning
- **ask_user** - Ask you a question, with answers to choose from (TUI only)
- **update_todos** - Keep a todo list of the task, shown in the TUI and as the plan in ACP editors

### Notes and Results
- **memory_write**, **memory_list** - Save and show notes for later sessions (see [Memory](#memory))
- **scratchpad_write**, **scratchpad_read** - Notes of this session that survive context compaction
- **get_tool_result** - Get the full output of an earlier tool call that was shortened to save space

### Subagent

See [Subagents](#subagents).

- **spawn_subagent** - Start a background subagent of a given kind
- **send_subagent_input** - Send additional input to an existing subagent
- **wait_subagent** - Wait for one or more subagents and get their reports
- **list_subagents** - List subagents and their status
- **get_subagent_log** - Read the output of a subagent, also while it is running
- **close_subagent** - Close a subagent and release resources

### Orchestrator

Only available after `/orchestrate`, see [Orchestrator](#orchestrator).

- **start_thread**, **message_thread** - Start a thread, or send it another message
- **read_thread**, **list_threads** - Read the report and the changes of a thread, or list all of them
- **merge_thread** - Merge the changes of a thread into your current branch, after your approval
- **stop_thread**, **close_thread** - Stop a thread, or remove it with its worktree

## Orchestrator

With `/orchestrate`, or when started with `ashron --orchestrate`, Ashron does not change files itself. It splits your request into threads, reads their reports, asks them for corrections and merges the results. You keep talking to the orchestrator while up to six threads work in parallel. It goes on by itself when a thread has finished.

- Every thread has its own conversation, Git worktree and branch (`ashron/<session>/thread-1`), so threads neither disturb each other nor touch your files. The worktrees are in `$XDG_DATA_HOME/ashron/worktrees`.
- Threads start from the last commit. They don't see your uncommitted changes, or ignored files such as `node_modules`.
- Edits inside its worktree need no approval, except in plan mode. For commands the usual rules apply: the request appears above the input, and you answer with `Ctrl+Y`, `Ctrl+S` or `Ctrl+R`. "Allow for this session" covers all threads.
- When a thread ends a run, Ashron commits its changes on its branch. Nothing gets into your branch before you approve `merge_thread`, which makes a merge commit. If there are conflicts, your files stay as they are and the thread resolves them on its own branch. These commits are not signed and run no Git hooks.
- `/undo` restores the files that a merge has changed, but does not remove the merge commit.
- Threads only work while the TUI is open. They stop when you exit and come back with `--resume` or `--continue`; tell the orchestrator to let them go on.
- A closed thread's branch is deleted only if it is merged into your current branch.
- The orchestrator can choose an [agent](#subagents) for a thread, for example one with a smaller model. The orchestrator itself needs a capable model.
- MCP servers run outside of the worktrees. One that edits files changes your working directory.

A Git repository with at least one commit and Git 2.38 or later are required.

## Subagents

The model starts subagents for work that would fill up its own context or can run in parallel. Up to six run at the same time. You can also ask for them, e.g. "let two subagents look into the API and the UI".

| Agent | Can edit files | Purpose |
| --- | --- | --- |
| `explore` (default) | No | Investigate and report |
| `worker` | Yes | Carry out a self-contained change and verify it |

Subagents are bound by the same approval rules as the main agent. When one needs approval, the TUI shows its request above the input, and you answer with `Ctrl+Y`, `Ctrl+S` or `Ctrl+R`. In headless mode such calls are rejected.

Define your own agents, or replace the built-in ones, in `.ashron/agents/<name>.md` (project) or `$XDG_CONFIG_HOME/ashron/agents/<name>.md` (user):

```md
---
description: Reviews a change for bugs. Tell it which files or commits to look at.
model: small            # optional: a model name from ashron.yaml
edit: false             # optional: allow the file editing tools
tools: [read_file, grep_files, find_files, execute_command, "mcp__github__get_*"]  # optional
---
You are a strict reviewer. Report only real bugs, with path:line.
```

## Skills

Ashron can discover local skills from:

- `.ashron/skills`, `.agents/skills` and `.claude/skills` in the project
- `$XDG_CONFIG_HOME/ashron/skills` (default: `~/.config/ashron/skills`)
- `~/.agents/skills` and `~/.claude/skills`

If several define the same name, the first one is used. A skill can also be a symbolic link to a directory elsewhere.

Each skill must be placed in its own directory and include `SKILL.md` with YAML frontmatter:

```md
---
name: my-skill
description: Short plain-text description of when this skill should be used.
---
```

`name` must be lowercase kebab-case (`[a-z0-9-]`, max 64 chars) and must not contain `claude` or `anthropic`. `description` is required, has at most 1024 characters and must not contain both `<` and `>`. Invalid skills are ignored; `/skills` shows why.

At startup, discovered skill `name`/`description` metadata is injected into the system prompt.

## Custom Slash Commands

Ashron discovers custom slash commands from:

- `.ashron/commands` in the project
- `$XDG_CONFIG_HOME/ashron/commands` (default: `~/.config/ashron/commands`)

Each `*.md` file becomes a slash command using the filename:

- `~/.config/ashron/commands/review.md` -> `/review`

The file content is used as a prompt template, with optional YAML frontmatter:

```md
---
description: Review staged changes with focus on risks
---
Please review the following context: $ARGUMENTS
```

Template variables:

- `$ARGUMENTS` - all arguments joined by spaces
- `$1` ... `$9` - positional arguments
- `` !`command` `` - output of a shell command, e.g. `` !`git diff --staged` ``. It runs in the sandbox, without asking

Without any of the argument variables, the arguments are added at the end.

Arguments support shell-like quoting in slash commands, e.g.:

- `/review "src/foo bar.go" security`

## Web Search

The `web_search` tool is available when a search service is configured:

```yaml
tools:
  web_search:
    provider: exa            # exa, tavily, brave, searxng or off
    api_key: ${EXA_API_KEY}  # default: EXA_API_KEY, TAVILY_API_KEY or BRAVE_API_KEY
    # base_url: http://localhost:8888  # required for searxng, which needs the json format enabled
```

Without this section, the first of those environment variables that is set selects the provider. Searches ask for approval, unless `auto_approve_tools` lists `web_search`.

## Formatters

`formatters: true` formats every file after the agent has edited it, with the first of these that is installed and fits: gofmt, biome, prettier, ruff, rustfmt, clang-format, shfmt, terraform, zig, dart. biome, ruff, clang-format and shfmt also need their configuration file (for shfmt `.editorconfig`) in the working directory.

```yaml
tools:
  formatters:               # a map also enables the built-in ones
    prettier: {disabled: true}
    markdown:
      command: [deno, fmt, $FILE]
      extensions: [.md]
```

Formatters run in the sandbox and only on files below the working directory.

## Sandboxing

`execute_command` uses an OS-specific sandbox in `tools.sandbox_mode: auto`.

### Quick Mode Guide

| Mode | Sandbox | Tool approval | Intended use |
| --- | --- | --- | --- |
| Default (`sandbox_mode: auto`) | ON | Required (or auto-approve rules only) | Safe day-to-day use |
| Global Off (`sandbox_mode: off`) | OFF | Required | Debugging sandbox-related failures |
| Per-command Off (`execute_command.sandbox_mode: off`) | OFF (that command only) | Always required | One-shot unsandboxed command |
| External (`sandbox_mode: external`) | Provided by you, around all of Ashron | Required (or auto-approve rules only) | Ashron itself runs in a VM or container, such as a [Docker Sandbox](#docker-sandboxes) |
| YOLO (`--yolo`) | OFF | Not required | Fully trusted local use only |

### Priority Rules

1. `--yolo` has highest priority:
   - the sandbox of the OS is always disabled
   - all tools are auto-approved
2. `external` comes next. A command cannot change it.
3. Otherwise, command-level `execute_command.sandbox_mode` is used when provided.
4. If command-level mode is omitted, global `tools.sandbox_mode` is used.

- `macOS`:
  - Backend: `sandbox-exec`
  - Network: shared with host (network access is allowed)
  - Filesystem:
    - Read: allowed
    - Write: limited to `working_dir`, `/tmp`, `/private/tmp`, `/var/tmp`
- `Linux`:
  - Backend: `bwrap` (bubblewrap)
  - Network: shared with host (no network namespace isolation)
  - Filesystem:
    - `/` is mounted read-only inside sandbox
    - `working_dir` is bind-mounted writable
    - `/tmp` and `/var/tmp` are isolated tmpfs
    - Go, npm, pip and other caches are redirected to `~/.cache/ashron/sandbox`, which is writable

Behavior and configuration:

- `tools.sandbox_mode: auto` (default): use OS sandbox (`sandbox-exec` on macOS, `bwrap` on Linux)
- `tools.sandbox_mode: off`: run commands without sandbox
- `tools.sandbox_mode: external`: run commands directly, because Ashron as a whole is already isolated. Unlike with `off`, `auto_approve_commands` still applies. Ashron cannot check that there really is a sandbox, so do not use this on your normal system.
- `--sandbox-mode <mode>` or the environment variable `ASHRON_SANDBOX_MODE` overrides the config file.
- `ASHRON_YOLO=true` does the same as `--yolo`, and `--no-yolo` overrides it.
- Per-command override: `execute_command` accepts `sandbox_mode` (`auto` or `off`)
- If required backend command is missing in `auto` mode, command execution fails with an explicit error.
- Commands with `sandbox_mode: off` are never auto-approved and always require explicit approval.
- `--yolo`: disables sandbox and auto-approves all tools for that run (dangerous)

### Docker Sandboxes

The sandbox of the OS only covers commands. [Docker Sandboxes](https://docs.docker.com/ai/sandboxes/) isolate all of Ashron, including its file tools and local MCP servers, in a microVM with its own filesystem and a network allowlist. Every release after 2026.1225.0 publishes a kit for them. You only need `sbx` 0.45 or later ([installation](https://docs.docker.com/sandboxes-cli/install/)), not a copy of this repository.

Once per machine:

```bash
# sbx only allows kits from Docker Hub by default. This replaces the whole list,
# so add the other sources that you use.
sbx settings set kit.allowedSources '["docker.io/","ghcr.io/tokuhirom/"]'

# The key stays on the host, the sandbox only sees a placeholder.
sbx secret set openai
```

Then, for each project:

```bash
sbx run --name myproject ghcr.io/tokuhirom/ashron-kit:latest ~/src/myproject

# Arguments for Ashron go after --
sbx run --name myproject-ask ghcr.io/tokuhirom/ashron-kit:latest ~/src/myproject -- --no-yolo
```

- The project directory is shared with the host, so changes to it are real, also those to `.git/hooks`. With `sbx run --clone`, Ashron works on its own clone instead.
- Tools run without approval, as with `--yolo`, because the microVM is the limit. `deny_tools` and `deny_commands` still apply. `--no-yolo` brings the approvals back.
- Sessions, memory and installed software live in the sandbox and are gone after `sbx rm`.
- A sandbox keeps the version of Ashron that it was created with. Use the tag of a release, such as `ashron-kit:<version>`, instead of `latest` to choose one.
- To change the kit itself, edit [`kits/ashron`](kits/ashron) in a clone of this repository and pass that directory instead of the image.

The sandbox does not see your `ashron.yaml`. To use it, mount its directory. Everything in there becomes readable in the sandbox, so refer to keys as `${NAME}` instead of writing them into the file:

```bash
sbx run --name myproject ghcr.io/tokuhirom/ashron-kit:latest ~/src/myproject ~/.config/ashron:/home/agent/.config/ashron:ro
```

Only `api.openai.com` is allowed by the kit. Allow the hosts of other providers yourself:

```bash
# A hosted provider, with api_key: ${OPENROUTER_API_KEY} in ashron.yaml
sbx policy allow network openrouter.ai
sbx secret set-custom --host openrouter.ai --env OPENROUTER_API_KEY

# Ollama on the host, with base_url: http://host.docker.internal:11434/v1
sbx policy allow network localhost:11434
```

### Workspace Filesystem Boundary

File tools (`read_file`, `list_directory`, `find_files`, `grep_files`, `write_file`, `search_and_replace`, `multi_edit`, `replace_range`, `get_diagnostics`) are allowed by default only under the current workspace directory.

- Access outside workspace, also through a symbolic link, requires explicit approval.
- Edits below `.git` always require approval.
- In the approval prompt:
  - `y`: approve once
  - `s`: approve and remember the path scope for the current session

Examples:

```yaml
# Recommended default
tools:
  sandbox_mode: auto
```

```yaml
# Disable sandbox globally, but still keep manual approval
tools:
  sandbox_mode: off
```

```bash
# YOLO for this run only
ashron --yolo
```

Prerequisites:

- macOS: `sandbox-exec` available in `PATH`
- Linux: `bwrap` available in `PATH`

## ACP (Agent Client Protocol) Integration

Ashron can run as an [ACP](https://agentclientprotocol.com/) server, enabling integration with JetBrains IDE (2025.3+) and Zed without registering in the public registry.

### Local Setup for JetBrains IDE

Add to `~/.jetbrains/acp.json`:

```json
{
  "agent_servers": [
    {
      "command": "/path/to/ashron",
      "args": ["--acp"]
    }
  ]
}
```

Then restart your JetBrains IDE. Ashron will appear in the AI Chat agent list.

### How It Works

- Communicates via JSON-RPC 2.0 over stdin/stdout
- Connects to the MCP servers from the editor as well as those in `ashron.yaml`
- Accepts images in prompts
- Supports `initialize`, `session/new`, `session/prompt`, `session/cancel`
- Streams responses via `session/update` notifications
- Uses the same agent and approval rules as the TUI (auto-approves safe tools, asks client permission for dangerous ones via `session/request_permission`)

## MCP (Model Context Protocol) Integration

The tools of the configured MCP servers are offered to the model next to the built-in ones, under the name `mcp__<server>__<tool>`. Just ask for what you need.

```yaml
mcp_servers:
  # Local server, started by Ashron and spoken to over stdio
  filesystem:
    command: npx
    args: ["-y", "@modelcontextprotocol/server-filesystem", "."]
    # env: {API_TOKEN: "${MY_TOKEN}"}
    # working_dir: /path
    startup_timeout: 30s
    call_timeout: 2m
  # Remote server (streamable HTTP)
  remote:
    url: https://example.com/mcp
    headers:
      Authorization: Bearer ${EXAMPLE_TOKEN}
```

- `/mcp` shows the state, errors and tools of each server. `/mcp reconnect` starts them again.
- MCP tools ask for approval, unless `auto_approve_tools` lists them (`mcp__filesystem__read_*`) or you allow one for the session.
- MCP servers run outside the sandbox with your permissions, so only configure servers you trust.
- The old HTTP+SSE transport is not supported.

### MCP Login

Remote servers that need a login (OAuth) only take their `url`. `/mcp` shows them as `needs login`. Log in with `/mcp login <server>`, or with `ashron --mcp-login <server>` before using `-p` or ACP. Ashron opens your browser, and refreshes the login by itself afterwards. `/mcp logout <server>` or `--mcp-logout` deletes it.

```yaml
mcp_servers:
  remote:
    url: https://mcp.example.com/mcp
    # oauth:                  # only if the server needs it
    #   client_id: abc        # for servers where clients cannot register themselves
    #   client_secret: ${EXAMPLE_CLIENT_SECRET}
    #   scopes: [read, write] # instead of those that the server asks for
    #   callback_port: 8765   # default: any free port
```

- An app that you register yourself needs the redirect URL `http://127.0.0.1:<callback_port>/callback`.
- The browser has to reach Ashron on `127.0.0.1`. If Ashron runs on another machine, set `callback_port` and forward it (`ssh -L 8765:127.0.0.1:8765 host`), or pass the address on which the browser fails to `curl` on that machine.
- Tokens are stored unencrypted in `$XDG_DATA_HOME/ashron/mcp-auth`, readable only by you.
- Servers with an `Authorization` header or `oauth: false` don't use OAuth.

## Headless Mode

```bash
ashron -p "Explain what this repository does"
ashron -p "Fix the failing test" --auto-edit
git diff | ashron -p -
ashron -p "What is wrong with this layout?" --file shot.png
ashron -c -p "Now do the same for the tests"
ashron -p "List the TODO comments" --json
```

The answer goes to stdout and the progress to stderr. Nobody can approve anything in this mode, so only these run: what the config approves automatically and, with `--auto-edit`, edits inside the working directory. The session can be continued with `--resume <id>`, in the TUI or with another `-p`.

`--json` writes one JSON object per line to stdout. Their `type` is `message`, `tool_start`, `tool_end` or `notice`, and the last one is `result` or `error`, with the `session` ID and the token `usage`.

## Command Line Options

```bash
ashron [options]

Options:
  --api-key string   API key for the active provider (overrides config)
  --model string     Model to use (overrides config)
  --base-url string  API base URL (overrides config)
  --log string       Path to log file for debugging
  --debug            Enable debug logging to $XDG_DATA_HOME/ashron/logs
  --yolo             Disable sandbox and require no tool approvals (dangerous)
  --resume string    Resume a previous session by ID
  -c, --continue     Continue the last session of the current directory
  --pick             Show interactive session picker to resume a previous session
  -p, --print PROMPT Run one prompt without the TUI (- reads it from stdin)
  -f, --file FILE    With --print: attach an image or a text file (repeatable)
  --json             With --print: write one JSON object per line
  --auto-edit        With --print: allow file edits inside the working directory
  --max-turns int    With --print: maximum number of model requests (default 100)
  --mcp-login NAME   Log in to a remote MCP server with the browser, and exit
  --mcp-logout NAME  Forget the login to an MCP server, and exit
  --orchestrate      Start as an orchestrator (see "Orchestrator")
  --acp              Run as an ACP server over stdin/stdout (for IDE integration)
  --version          Show version information
  --help             Show help message
```

## Environment Variables

- `OPENAI_API_KEY` - Used for the provider named `openai` and for `https://api.openai.com/`, never for other providers
- `EXA_API_KEY`, `TAVILY_API_KEY`, `BRAVE_API_KEY` - Enable [Web Search](#web-search)
- `XDG_CONFIG_HOME` - Base directory of the configuration (default: `~/.config`)
- `XDG_DATA_HOME` - Base directory of sessions, memory, plans, logs, snapshots, worktrees and MCP logins (default: `~/.local/share`)
- `VISUAL`, `EDITOR` - Editor for `/editor` and `Ctrl+G`
- `GLAMOUR_STYLE` - Markdown theme of the TUI (default: `dark`, set `light` for light terminals)

When debug logging is enabled (`--debug` or `debug: true`), Ashron writes both execution logs and API communication logs (request/response metadata and streaming lines) to `$XDG_DATA_HOME/ashron/logs/` (or `~/.local/share/ashron/logs/`).

## Development

### Prerequisites

- Go 1.26 or higher
- [mise](https://mise.jdx.dev/) (recommended, for pinned tool versions)
- lefthook (for git hooks)

### Setup

```bash
# Clone the repository
git clone https://github.com/tokuhirom/ashron.git
cd ashron

# Install pinned tool versions (Go, golangci-lint)
mise install

# Install dependencies
go mod download

# Setup git hooks
lefthook install

# Run tests
go test -v ./...

# Run linter
mise exec -- golangci-lint run

# Build
go build -o ashron ./cmd/ashron
```

### Project Structure

```
ashron/
├── cmd/ashron/          # Application entry point
├── internal/
│   ├── agent/          # The agent loop, approval policy and system prompt, shared by all front ends
│   ├── acp/            # ACP server (Agent Client Protocol, JSON-RPC 2.0 over stdio)
│   ├── agentsmd/       # Reading AGENTS.md
│   ├── mcp/            # MCP client
│   ├── api/            # OpenAI API client
│   ├── config/         # Configuration management
│   ├── context/        # Context management & compaction
│   ├── customcmd/      # Custom slash command discovery and template expansion
│   ├── logger/         # Debug logs
│   ├── media/          # Images for the model
│   ├── memory/         # Notes for later sessions
│   ├── plan/           # Saved plans of plan mode
│   ├── project/        # Finding the directories of a project
│   ├── session/        # Saved sessions
│   ├── skills/         # Skill discovery
│   ├── snapshot/       # File snapshots for /undo
│   ├── subagent/       # Subagent definitions and lifecycle
│   ├── thread/         # Threads of the orchestrator and their worktrees
│   ├── tools/          # Tool execution system
│   └── tui/            # Terminal UI components
└── .github/workflows/  # CI/CD configuration
```

## Contributing

Contributions are welcome! Please feel free to submit a Pull Request.

1. Fork the repository
2. Create your feature branch (`git checkout -b feature/amazing-feature`)
3. Commit your changes (`git commit -m 'feat: add amazing feature'`)
4. Push to the branch (`git push origin feature/amazing-feature`)
5. Open a Pull Request

## License

This project is licensed under the MIT License - see the [LICENSE](LICENSE) file for details.

## Acknowledgments

- [Bubble Tea](https://github.com/charmbracelet/bubbletea) - The amazing TUI framework
- [Claude Code](https://claude.ai/code) - Inspiration for the interface and workflow
- [OpenAI](https://openai.com) - For the powerful API

## Roadmap

- [x] Multiple conversation sessions
- [x] Conversation history persistence
- [x] ACP (Agent Client Protocol) support for JetBrains/Zed
- [x] MCP support, with OAuth login
- [x] Orchestrator with parallel threads
- [ ] Theme customization
- [x] Image/file upload support

## Support

- Issues: [GitHub Issues](https://github.com/tokuhirom/ashron/issues)
- Discussions: [GitHub Discussions](https://github.com/tokuhirom/ashron/discussions)

## See also

- [600行から始める自作Coding Agent](https://zenn.dev/reiwatravel/articles/f4223888af33be)
