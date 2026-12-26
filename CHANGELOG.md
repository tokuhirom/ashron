# Changelog

## [v2026.1226.2](https://github.com/tokuhirom/ashron/compare/v2026.1226.1...v2026.1226.2) - 2026-12-26

- サブディレクトリの AGENTS.md を、そこのファイルを触るときに読む by @tokuhirom in https://github.com/tokuhirom/ashron/pull/203
- fix: リンクされたskillを読み、無視したskillの理由を/skillsに出す by @tokuhirom in https://github.com/tokuhirom/ashron/pull/202

## [v2026.1226.1](https://github.com/tokuhirom/ashron/compare/v2026.1226.0...v2026.1226.1) - 2026-12-26

- fix: keep following the output when the viewport shrinks by @tokuhirom in https://github.com/tokuhirom/ashron/pull/200

## [v2026.1226.0](https://github.com/tokuhirom/ashron/compare/v2026.1225.0...v2026.1226.0) - 2026-12-26

- feat: add undo, images, web search and other features known from opencode by @tokuhirom in https://github.com/tokuhirom/ashron/pull/193
- feat: log in to remote MCP servers with OAuth by @tokuhirom in https://github.com/tokuhirom/ashron/pull/195
- feat: 並列スレッドに作業を振るオーケストレータを追加 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/196
- docs: ドキュメントを現在の機能に合わせて更新し、Ctrl+Lで画面を消すように修正 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/197
- feat: Docker Sandboxes内でashronを動かせるようにする by @tokuhirom in https://github.com/tokuhirom/ashron/pull/198

## [v2026.1225.0](https://github.com/tokuhirom/ashron/compare/v2026.309.2...v2026.1225.0) - 2026-12-25

- fix(deps): update module charm.land/bubbletea/v2 to v2.0.9 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/184
- chore(deps): update dependency golangci-lint to v2.13.2 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/166
- chore(deps): update dependency lefthook to v2.1.12 - autoclosed by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/167
- feat: エージェントの中核を作り直し、MCPと非対話モードを追加 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/189
- ci: tagprをGitHub AppなしのGITHUB_TOKENで動かす by @tokuhirom in https://github.com/tokuhirom/ashron/pull/191
- feat: サブエージェントとツールを強化し、依存関係を更新 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/190
- chore(deps): update actions/setup-go action to v7 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/188
- ci: GitHub ActionsをコミットSHAでpin by @tokuhirom in https://github.com/tokuhirom/ashron/pull/192

## [v2026.309.2](https://github.com/tokuhirom/ashron/compare/v2026.309.1...v2026.309.2) - 2026-03-09
- fix: show directory path in list_directory tool summary by @tokuhirom in https://github.com/tokuhirom/ashron/pull/158
- docs: note to update toolCallSummaryLines when adding new tools by @tokuhirom in https://github.com/tokuhirom/ashron/pull/161
- fix: show tool-specific details in all tool call summaries by @tokuhirom in https://github.com/tokuhirom/ashron/pull/160
- docs: update TODO.md to reflect current implementation status by @tokuhirom in https://github.com/tokuhirom/ashron/pull/162

## [v2026.309.2](https://github.com/tokuhirom/ashron/compare/v2026.309.1...v2026.309.2) - 2026-03-09
- fix: show directory path in list_directory tool summary by @tokuhirom in https://github.com/tokuhirom/ashron/pull/158
- docs: note to update toolCallSummaryLines when adding new tools by @tokuhirom in https://github.com/tokuhirom/ashron/pull/161
- fix: show tool-specific details in all tool call summaries by @tokuhirom in https://github.com/tokuhirom/ashron/pull/160

## [v2026.309.0](https://github.com/tokuhirom/ashron/compare/v2026.308.0...v2026.309.0) - 2026-03-09
- feat: add sampling parameters for OpenAI-compatible APIs by @tokuhirom in https://github.com/tokuhirom/ashron/pull/149
- docs: add sampling parameters example to README by @tokuhirom in https://github.com/tokuhirom/ashron/pull/151
- feat: add response_format, seed, parallel_tool_calls, reasoning_effort params by @tokuhirom in https://github.com/tokuhirom/ashron/pull/152
- feat: improve UX for Ollama and other local providers by @tokuhirom in https://github.com/tokuhirom/ashron/pull/153
- test: add integration tests for subagent tool functions by @tokuhirom in https://github.com/tokuhirom/ashron/pull/154

## [v2026.308.0](https://github.com/tokuhirom/ashron/compare/v2026.306.13...v2026.308.0) - 2026-03-08
- docs: add context engineering research report by @tokuhirom in https://github.com/tokuhirom/ashron/pull/139
- feat: staged context compaction and observation masking by @tokuhirom in https://github.com/tokuhirom/ashron/pull/141
- feat: improve context usage visibility in status bar by @tokuhirom in https://github.com/tokuhirom/ashron/pull/142
- feat: session-scoped scratchpad for compaction-resilient notes by @tokuhirom in https://github.com/tokuhirom/ashron/pull/143
- feat: add integration tests using local Ollama LLM by @tokuhirom in https://github.com/tokuhirom/ashron/pull/144
- chore(deps): update dependency golangci-lint to v2.11.2 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/145
- feat: always show provider/model and session token totals in footer by @tokuhirom in https://github.com/tokuhirom/ashron/pull/146
- fix: add mutex to protect scratchpad global variable from race conditions by @tokuhirom in https://github.com/tokuhirom/ashron/pull/147

## [v2026.308.0](https://github.com/tokuhirom/ashron/compare/v2026.306.13...v2026.308.0) - 2026-03-08
- docs: add context engineering research report by @tokuhirom in https://github.com/tokuhirom/ashron/pull/139
- feat: staged context compaction and observation masking by @tokuhirom in https://github.com/tokuhirom/ashron/pull/141
- feat: improve context usage visibility in status bar by @tokuhirom in https://github.com/tokuhirom/ashron/pull/142
- feat: session-scoped scratchpad for compaction-resilient notes by @tokuhirom in https://github.com/tokuhirom/ashron/pull/143
- feat: add integration tests using local Ollama LLM by @tokuhirom in https://github.com/tokuhirom/ashron/pull/144
- chore(deps): update dependency golangci-lint to v2.11.2 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/145
- feat: always show provider/model and session token totals in footer by @tokuhirom in https://github.com/tokuhirom/ashron/pull/146
- fix: add mutex to protect scratchpad global variable from race conditions by @tokuhirom in https://github.com/tokuhirom/ashron/pull/147

## [v2026.306.13](https://github.com/tokuhirom/ashron/compare/v2026.306.12...v2026.306.13) - 2026-03-06
- feat: stub old tool results in API requests, add get_tool_result tool by @tokuhirom in https://github.com/tokuhirom/ashron/pull/138

## [v2026.306.12](https://github.com/tokuhirom/ashron/compare/v2026.306.11...v2026.306.12) - 2026-03-06
- feat: reduce token usage for tool-enabled requests by @tokuhirom in https://github.com/tokuhirom/ashron/pull/132
- chore(deps): update dependency golangci-lint to v2.11.1 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/134
- feat: show interactive model picker when /model is entered without args by @tokuhirom in https://github.com/tokuhirom/ashron/pull/135

## [v2026.306.11](https://github.com/tokuhirom/ashron/compare/v2026.306.10...v2026.306.11) - 2026-03-06
- fix: allow Shift+Tab mode toggle during AI processing by @tokuhirom in https://github.com/tokuhirom/ashron/pull/129

## [v2026.306.10](https://github.com/tokuhirom/ashron/compare/v2026.306.9...v2026.306.10) - 2026-03-06
- Remove unused git_grep and git_ls_files tools by @tokuhirom in https://github.com/tokuhirom/ashron/pull/126
- feat: show streaming token count and fixed-width elapsed time in footer by @tokuhirom in https://github.com/tokuhirom/ashron/pull/128
- Replace apply_patch with search_and_replace/replace_range tools by @tokuhirom in https://github.com/tokuhirom/ashron/pull/130

## [v2026.306.9](https://github.com/tokuhirom/ashron/compare/v2026.306.8...v2026.306.9) - 2026-03-06
- fix: use actual API token count for auto-compact progress display by @tokuhirom in https://github.com/tokuhirom/ashron/pull/121
- feat: replace rule-based compaction with LLM summarization by @tokuhirom in https://github.com/tokuhirom/ashron/pull/123
- Gate file tools to workspace with session-scoped external grants by @tokuhirom in https://github.com/tokuhirom/ashron/pull/124
- feat: include sandbox environment description in system prompt by @tokuhirom in https://github.com/tokuhirom/ashron/pull/125

## [v2026.306.8](https://github.com/tokuhirom/ashron/compare/v2026.306.7...v2026.306.8) - 2026-03-06
- feat: show live command output in footer during execute_command by @tokuhirom in https://github.com/tokuhirom/ashron/pull/118
- feat: add accept-edits collaboration mode (Shift+Tab cycle) by @tokuhirom in https://github.com/tokuhirom/ashron/pull/120

## [v2026.306.7](https://github.com/tokuhirom/ashron/compare/v2026.306.6...v2026.306.7) - 2026-03-06
- feat: add shell command output to conversation history by @tokuhirom in https://github.com/tokuhirom/ashron/pull/114
- feat: show auto-compact progress in footer by @tokuhirom in https://github.com/tokuhirom/ashron/pull/116
- fix: show tool arguments and error reason on tool execution failure by @tokuhirom in https://github.com/tokuhirom/ashron/pull/117

## [v2026.306.6](https://github.com/tokuhirom/ashron/compare/v2026.306.5...v2026.306.6) - 2026-03-06
- Add MCP client integration via mcp_call tool by @tokuhirom in https://github.com/tokuhirom/ashron/pull/110
- Add debug auto-log path via CLI flag and config by @tokuhirom in https://github.com/tokuhirom/ashron/pull/112
- fix: keep spinner animated during AI response streaming by @tokuhirom in https://github.com/tokuhirom/ashron/pull/113

## [v2026.306.5](https://github.com/tokuhirom/ashron/compare/v2026.306.4...v2026.306.5) - 2026-03-06
- Harden apply_patch matching and diagnostics by @tokuhirom in https://github.com/tokuhirom/ashron/pull/108

## [v2026.306.4](https://github.com/tokuhirom/ashron/compare/v2026.306.3...v2026.306.4) - 2026-03-06
- feat: add ACP (Agent Client Protocol) server mode by @tokuhirom in https://github.com/tokuhirom/ashron/pull/104
- feat: add get_diagnostics tool via Language Server Protocol by @tokuhirom in https://github.com/tokuhirom/ashron/pull/106
- feat: add persistent memory across sessions by @tokuhirom in https://github.com/tokuhirom/ashron/pull/107

## [v2026.306.3](https://github.com/tokuhirom/ashron/compare/v2026.306.2...v2026.306.3) - 2026-03-06
- fix: avoid glamour OSC 11 terminal query leaking into bubbletea input by @tokuhirom in https://github.com/tokuhirom/ashron/pull/102

## [v2026.306.1](https://github.com/tokuhirom/ashron/compare/v2026.306.0...v2026.306.1) - 2026-03-06
- fix: replace textarea with approval prompt when waiting for tool approval by @tokuhirom in https://github.com/tokuhirom/ashron/pull/94
- feat: show colored diff by default for apply_patch approval by @tokuhirom in https://github.com/tokuhirom/ashron/pull/96
- feat: show full command/content in approval panel by default by @tokuhirom in https://github.com/tokuhirom/ashron/pull/98
- fix: show actual command in execute_command tool summary by @tokuhirom in https://github.com/tokuhirom/ashron/pull/97

## [v2026.306.0](https://github.com/tokuhirom/ashron/compare/v2026.305.3...v2026.306.0) - 2026-03-06
- feat: apply_patch相当の安全編集ツールを追加 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/86
- feat(tui): add @ file path completion in input by @tokuhirom in https://github.com/tokuhirom/ashron/pull/88
- feat: render markdown in assistant responses by @tokuhirom in https://github.com/tokuhirom/ashron/pull/90
- Rename context to default_context and support model context overrides by @tokuhirom in https://github.com/tokuhirom/ashron/pull/91
- chore(deps): update dependency go to v1.26.1 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/89
- fix: start new session by default instead of showing session picker by @tokuhirom in https://github.com/tokuhirom/ashron/pull/92
- fix: make @ path completion case-insensitive by @tokuhirom in https://github.com/tokuhirom/ashron/pull/93

## [v2026.305.3](https://github.com/tokuhirom/ashron/compare/v2026.305.2...v2026.305.3) - 2026-03-05
- fix: send content:null for assistant tool-call messages (GLM/OpenAI compat) by @tokuhirom in https://github.com/tokuhirom/ashron/pull/61
- feat: highlight PLAN mode label in gold by @tokuhirom in https://github.com/tokuhirom/ashron/pull/63
- feat: change textarea prompt and border color in shell (!) mode by @tokuhirom in https://github.com/tokuhirom/ashron/pull/64
- feat: 起動時セッション選択UIを追加 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/65
- feat: write_fileを差分サマリ付き安全書き込みに改善 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/66
- feat: ツール承認UXを改善（危険操作警告・詳細トグル） by @tokuhirom in https://github.com/tokuhirom/ashron/pull/67
- feat: 長時間処理の可視化と中断制御を改善 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/68
- feat: /status /sessions /tools コマンドを追加 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/69
- chore(deps): update actions/setup-go action to v6 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/9
- feat: カスタムスラッシュコマンドを追加 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/70
- feat: スラッシュコマンドのクォート引数対応 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/71
- feat: 長文ペーストをTUI上で省略表示 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/72
- test: ダミーAIサーバーでE2Eテストを追加 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/73
- test: subagent managerの挙動テストを追加 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/74
- fix: Ctrl+C/キャンセル時のセッション保存漏れを修正 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/75
- feat: /new コマンドを追加 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/76
- fix: block textarea input while waiting for tool approval by @tokuhirom in https://github.com/tokuhirom/ashron/pull/78
- feat: 起動時ヘッダーにバージョン情報を表示 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/77
- fix: remove double border from textarea input by @tokuhirom in https://github.com/tokuhirom/ashron/pull/79
- fix: correct parallel tool call index tracking in streaming by @tokuhirom in https://github.com/tokuhirom/ashron/pull/80
- feat: strip <think> blocks from message history by @tokuhirom in https://github.com/tokuhirom/ashron/pull/81
- fix: don't write start-delta args into toolCallArgs accumulator by @tokuhirom in https://github.com/tokuhirom/ashron/pull/82
- fix: correct local-prefixes in .golangci.yml by @tokuhirom in https://github.com/tokuhirom/ashron/pull/84
- feat: show executing tool name in status bar by @tokuhirom in https://github.com/tokuhirom/ashron/pull/85

## [v2026.305.2](https://github.com/tokuhirom/ashron/compare/v2026.305.1...v2026.305.2) - 2026-03-05
- feat: session persistence and resume by @tokuhirom in https://github.com/tokuhirom/ashron/pull/45
- fix: set goreleaser main to cmd/ashron by @tokuhirom in https://github.com/tokuhirom/ashron/pull/47
- feat: add fetch_url tool by @tokuhirom in https://github.com/tokuhirom/ashron/pull/49
- feat: parse SKILL frontmatter and inject skill metadata by @tokuhirom in https://github.com/tokuhirom/ashron/pull/50
- tui: compact tool execution display by @tokuhirom in https://github.com/tokuhirom/ashron/pull/51
- feat: cancel in-flight API request on Escape key by @tokuhirom in https://github.com/tokuhirom/ashron/pull/52
- tools: add read_skill for SKILL.md content by @tokuhirom in https://github.com/tokuhirom/ashron/pull/53
- feat: show subagent progress in TUI and add get_subagent_log tool by @tokuhirom in https://github.com/tokuhirom/ashron/pull/54
- tui: fix last assistant lines not visible when viewport is full by @tokuhirom in https://github.com/tokuhirom/ashron/pull/55
- feat: run shell commands directly with ! prefix by @tokuhirom in https://github.com/tokuhirom/ashron/pull/57
- tui: add Plan mode toggle via Shift+Tab by @tokuhirom in https://github.com/tokuhirom/ashron/pull/56
- tui: show pending tool details near approval prompt by @tokuhirom in https://github.com/tokuhirom/ashron/pull/58
- fix: restore mouse scroll and fix resume scroll-to-bottom by @tokuhirom in https://github.com/tokuhirom/ashron/pull/59
- fix: allow typing in textarea while AI is processing by @tokuhirom in https://github.com/tokuhirom/ashron/pull/60

## [v2026.305.2](https://github.com/tokuhirom/ashron/compare/v2026.305.1...v2026.305.2) - 2026-03-05
- feat: session persistence and resume by @tokuhirom in https://github.com/tokuhirom/ashron/pull/45
- fix: set goreleaser main to cmd/ashron by @tokuhirom in https://github.com/tokuhirom/ashron/pull/47

## [v2026.305.1](https://github.com/tokuhirom/ashron/compare/v2026.305.0...v2026.305.1) - 2026-03-05
- Refactor config: provider/model hierarchy with /model switch command by @tokuhirom in https://github.com/tokuhirom/ashron/pull/27
- Add command completion popup on / input by @tokuhirom in https://github.com/tokuhirom/ashron/pull/31
- Update dependency go to v1.26.0 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/29
- Update actions/checkout action to v6 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/30
- Add argument completion for /model command by @tokuhirom in https://github.com/tokuhirom/ashron/pull/32
- feat: add OS sandboxing controls and yolo mode by @tokuhirom in https://github.com/tokuhirom/ashron/pull/33
- chore(deps): update actions/create-github-app-token action to v2 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/34
- feat: add subagent tools and runtime manager by @tokuhirom in https://github.com/tokuhirom/ashron/pull/35
- Migrate to bubbletea/lipgloss/bubbles v2 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/37
- refactor(config): replace viper with gopkg.in/yaml.v3 by @tokuhirom in https://github.com/tokuhirom/ashron/pull/38
- refactor: replace kingpin with kong for CLI argument parsing by @tokuhirom in https://github.com/tokuhirom/ashron/pull/39
- fix(config): use os.UserConfigDir() for XDG-compliant config path by @tokuhirom in https://github.com/tokuhirom/ashron/pull/40
- feat: add local skills discovery support by @tokuhirom in https://github.com/tokuhirom/ashron/pull/36
- fix: error display truncation and XDG_CONFIG_HOME compliance by @tokuhirom in https://github.com/tokuhirom/ashron/pull/41
- fix: use XDG_CONFIG_HOME or ~/.config on all platforms including macOS by @tokuhirom in https://github.com/tokuhirom/ashron/pull/42
- fix: spinner not animating during loading by @tokuhirom in https://github.com/tokuhirom/ashron/pull/43
- feat: enable mouse scroll for viewport by @tokuhirom in https://github.com/tokuhirom/ashron/pull/44

## [v2026.305.0](https://github.com/tokuhirom/ashron/commits/v2026.305.0) - 2026-03-05
- Configure Renovate by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/1
- Update actions/checkout action to v5 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/2
- Update dependency go to 1.26 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/17
- Update golangci/golangci-lint-action action to v9 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/12
- Update module github.com/charmbracelet/bubbletea to v1.3.10 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/10
- Update module github.com/gen2brain/beeep to v0.11.2 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/14
- Update actions/checkout action to v6 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/13
- Add tagpr for automated release management by @tokuhirom in https://github.com/tokuhirom/ashron/pull/22
- Add mise.toml to pin Go and golangci-lint versions by @tokuhirom in https://github.com/tokuhirom/ashron/pull/23
- Update goreleaser/goreleaser-action action to v7 by @renovate[bot] in https://github.com/tokuhirom/ashron/pull/18
- Fix staticcheck QF1012: replace WriteString(Sprintf) with fmt.Fprintf by @tokuhirom in https://github.com/tokuhirom/ashron/pull/24
- Simplify CI: use single Go 1.26.0 instead of matrix by @tokuhirom in https://github.com/tokuhirom/ashron/pull/26
