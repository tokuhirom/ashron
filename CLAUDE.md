# CLAUDE.md

## Project Overview

ashron is a TUI-based AI coding assistant built in Go with Bubble Tea. It uses OpenAI-compatible APIs.

## Build & Test

```bash
# Build
go build -o ashron ./cmd/ashron

# Run all unit tests (fast, no external deps)
go test ./... -short

# Run integration tests (requires local Ollama)
go test ./internal/api/ -run TestIntegration -v -timeout 10m

# Lint
golangci-lint run
```

## Integration Test Setup (Local LLM)

Integration tests use Ollama with a small model for CPU-only inference.

```bash
# Install & start Ollama (managed via mise)
mise install
mise exec -- ollama serve &
mise exec -- ollama pull qwen3:1.7b

# Run integration tests
go test ./internal/api/ -run TestIntegration -v -timeout 10m
```

- Default URL: `http://localhost:11434/v1`
- Default model: `qwen3:1.7b` (fast enough for CPU, ~20-80s per test)
- Override with env vars: `ASHRON_TEST_LLM_URL`, `ASHRON_TEST_LLM_MODEL`
- Tests skip automatically with `-short` or when Ollama is not reachable
- No NVIDIA GPU on this machine; Ollama runs on CPU only

## Code Conventions

- Use bubbletea for TUI; never use `fmt.Printf`/`Println`/`log.Print` directly
- Use `slog` for structured logging
- OpenAI-compatible API via `internal/api` package
- Tools defined in `internal/tools/tool_info.go`
- Tools that edit files must be listed in `fileEditTools` in `internal/tools/executor.go`, in `Policy.ExternalAccess` and in `PreviewEdit`
- When adding a new tool, also add its TUI summary in `toolCallSummaryLines()` in `internal/tui/stream_simple.go`
- Approval rules (including which tools are harmless or edit files) in `internal/agent/policy.go`
- Config in YAML: `~/.config/ashron/ashron.yaml`

## Key Architecture

- `internal/agent/` — Agent loop, approval policy, system prompt. Shared by the TUI, `-p`, ACP and subagents; put agent behaviour here, not in a front end
- `internal/agentsmd/` — Reads AGENTS.md files. `internal/agent/instructions.go` puts them into the conversation; a new tool that works on a file must be added to `touchedDir` there
- `internal/api/` — API client (chat completions and Responses API), history normalization, streaming
- `internal/tui/` — Bubble Tea TUI (simple_app.go, stream_simple.go). Only `Update` may touch the model; commands work on copies and report back with a message carrying the `run` they belong to
- `internal/acp/` — ACP server
- `internal/tools/` — Tool definitions and execution
- `internal/context/` — Context management with staged compaction
- `internal/config/` — YAML config loading
- `internal/subagent/` — Subagent definitions (`.ashron/agents/*.md`) and lifecycle; how they run is in `internal/agent/subagent.go`
- `internal/thread/` — Threads of the orchestrator: storage, Git worktrees, merging. How they run is in `internal/agent/thread.go`; their tools get absolute paths from `tools.ResolvePaths`, so a new tool with a path or a working directory must be added there
- `internal/snapshot/` — File snapshots for `/undo`. `Agent.RunTool` records every tool that `mayChangeFiles`; a new kind of tool that changes files must be added there
- `internal/mcp/` — MCP client (official Go SDK); its tools are named `mcp__<server>__<tool>`
- `kits/ashron/` — Kit for Docker Sandboxes (spec v3). Check a change with `docker buildx build -f kits/ashron/ashron.yaml kits/ashron`; it installs a released Ashron, not the working tree. `release.yml` publishes it as `ghcr.io/tokuhirom/ashron-kit`
