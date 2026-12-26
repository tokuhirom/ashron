package acp

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tokuhirom/ashron/internal/agent"
	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
	"github.com/tokuhirom/ashron/internal/mcp"
	"github.com/tokuhirom/ashron/internal/media"
	"github.com/tokuhirom/ashron/internal/skills"
	"github.com/tokuhirom/ashron/internal/tools"
)

const protocolVersion = 1

type session struct {
	id       string
	cwd      string
	agent    *agent.Agent
	mcp      *mcp.Manager
	messages []api.Message

	// cancel stops the prompt in progress; guarded by Server.mu.
	cancel context.CancelFunc
}

type pendingCall struct {
	resultCh chan json.RawMessage
	errCh    chan *RPCError
}

// Server implements the ACP (Agent Client Protocol) over stdin/stdout JSON-RPC 2.0.
type Server struct {
	cfg       *config.Config
	apiClient *api.Client
	ctxCfg    *config.ContextConfig
	version   string

	// promptMu runs one prompt at a time, because tools use the working
	// directory of the process.
	promptMu sync.Mutex

	mu       sync.Mutex
	sessions map[string]*session

	writerMu sync.Mutex
	encoder  *json.Encoder

	pendingMu sync.Mutex
	pending   map[int64]*pendingCall

	nextSessionID atomic.Int64
	nextReqID     atomic.Int64
}

// NewServer creates a new ACP server.
func NewServer(cfg *config.Config, apiClient *api.Client, ctxCfg *config.ContextConfig, version string) *Server {
	return &Server{
		cfg:       cfg,
		apiClient: apiClient,
		ctxCfg:    ctxCfg,
		version:   version,
		sessions:  make(map[string]*session),
		encoder:   json.NewEncoder(os.Stdout),
		pending:   make(map[int64]*pendingCall),
	}
}

// Run reads newline-delimited JSON-RPC messages from stdin until EOF.
func (s *Server) Run() error {
	defer s.close()
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 64*1024*1024)

	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		s.handleLine(line)
	}
	return scanner.Err()
}

// close stops everything that was started for the sessions.
func (s *Server) close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sess := range s.sessions {
		if sess.cancel != nil {
			sess.cancel()
		}
		sess.agent.Subagents.CancelRunning()
		sess.mcp.Close()
	}
	tools.StopBackgroundCommands()
}

func (s *Server) handleLine(line string) {
	// Peek at the raw JSON to decide if it is a request, notification, or response.
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(line), &raw); err != nil {
		slog.Error("ACP: failed to parse JSON", "error", err)
		return
	}

	_, hasMethod := raw["method"]
	_, hasID := raw["id"]

	if !hasMethod && hasID {
		// Response to one of our outgoing requests.
		s.handleClientResponse(raw)
		return
	}

	var req Request
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		slog.Error("ACP: failed to unmarshal request", "error", err)
		return
	}

	if req.ID == nil {
		// Notification – no response expected.
		s.handleNotification(req)
		return
	}

	// Dispatch requests. session/prompt runs in its own goroutine so that the
	// main scanner loop stays unblocked for cancel notifications.
	switch req.Method {
	case "initialize":
		s.handleInitialize(req)
	case "session/new":
		s.handleSessionNew(req)
	case "session/prompt":
		go s.handleSessionPrompt(req)
	default:
		s.sendError(req.ID, -32601, "method not found: "+req.Method)
	}
}

func (s *Server) handleClientResponse(raw map[string]json.RawMessage) {
	var id int64
	if err := json.Unmarshal(raw["id"], &id); err != nil {
		slog.Error("ACP: failed to parse client response id", "error", err)
		return
	}

	s.pendingMu.Lock()
	call, ok := s.pending[id]
	delete(s.pending, id)
	s.pendingMu.Unlock()

	if !ok {
		slog.Warn("ACP: received response for unknown id", "id", id)
		return
	}

	if errJSON, hasErr := raw["error"]; hasErr {
		var rpcErr RPCError
		_ = json.Unmarshal(errJSON, &rpcErr)
		call.errCh <- &rpcErr
		return
	}

	result := raw["result"]
	call.resultCh <- result
}

func (s *Server) handleNotification(req Request) {
	switch req.Method {
	case "session/cancel":
		var params SessionCancelParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if sess, ok := s.sessions[params.SessionID]; ok && sess.cancel != nil {
			sess.cancel()
		}
	}
}

func (s *Server) handleInitialize(req Request) {
	result := InitializeResult{
		ProtocolVersion: protocolVersion,
		AgentInfo: AgentInfo{
			Name:    "ashron",
			Title:   "Ashron",
			Version: s.version,
		},
		AgentCapabilities: AgentCapabilities{PromptCapabilities: PromptCapabilities{Image: true, EmbeddedContext: true}},
		AuthMethods:       []string{},
	}
	s.sendResult(req.ID, result)
}

func (s *Server) handleSessionNew(req Request) {
	var params SessionNewParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		s.sendError(req.ID, -32602, "invalid params: "+err.Error())
		return
	}

	cwd := params.CWD
	if cwd == "" {
		cwd, _ = os.Getwd()
	}

	id := fmt.Sprintf("sess_%d", s.nextSessionID.Add(1))

	s.mu.Lock()
	s.sessions[id] = s.newSession(id, cwd, params.MCPServers)
	s.mu.Unlock()

	s.sendResult(req.ID, SessionNewResult{SessionID: id})
}

func (s *Server) handleSessionPrompt(req Request) {
	var params SessionPromptParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		s.sendError(req.ID, -32602, "invalid params: "+err.Error())
		return
	}

	s.mu.Lock()
	sess, ok := s.sessions[params.SessionID]
	s.mu.Unlock()
	if !ok {
		s.sendError(req.ID, -32602, "session not found: "+params.SessionID)
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.mu.Lock()
	if sess.cancel != nil {
		s.mu.Unlock()
		s.sendError(req.ID, -32600, "a prompt is already running in this session")
		return
	}
	sess.cancel = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		sess.cancel = nil
		s.mu.Unlock()
	}()

	s.promptMu.Lock()
	defer s.promptMu.Unlock()

	if err := os.Chdir(sess.cwd); err != nil {
		s.sendError(req.ID, -32602, "cannot use the session directory: "+err.Error())
		return
	}
	tools.ConfigureScratchpad(sess.agent.Scratchpad)
	tools.ConfigureSubagents(sess.agent.Subagents)
	// The next prompt may be for a session in another directory, and nobody
	// answers permission requests between prompts.
	defer sess.agent.Subagents.CancelRunning()
	if len(sess.messages) == 0 {
		sess.messages = []api.Message{api.NewSystemMessage(agent.SystemPrompt(&s.cfg.Tools, skills.Discover()))}
	}

	prompt := api.NewUserMessage(promptText(params.Prompt))
	images, err := promptImages(params.Prompt)
	if err != nil {
		s.sendError(req.ID, -32602, err.Error())
		return
	}
	prompt.Images = images

	truncated := false
	announced := map[string]bool{}
	messages, err := sess.agent.Run(ctx, append(sess.messages, prompt), agent.Events{
		Text: func(text string) { s.sendText(sess.id, text) },
		// Text that was already sent cannot be taken back.
		TextReset:  func() { s.sendText(sess.id, "\n\n") },
		Notice:     func(text string) { s.sendText(sess.id, "\n> "+text+"\n\n") },
		Completion: func(c *api.Completion) { truncated = c.Truncated() },
		ToolStart: func(tc api.ToolCall) {
			announced[tc.ID] = true
			s.sendUpdate(sess.id, describeToolCall(tc, "tool_call", "in_progress"))
		},
		ToolEnd: func(tc api.ToolCall, res api.ToolResult) {
			update := describeToolCall(tc, "tool_call_update", "completed")
			if res.Error != nil {
				update.Status = "failed"
			}
			if !announced[tc.ID] { // rejected calls never started
				update.SessionUpdate = "tool_call"
			}
			update.Content = []ToolCallContent{{Type: "content", Content: ContentBlock{
				Type: "text", Text: tools.FitToolResult(tc.Function.Name, res.Output, 4000),
			}}}
			s.sendUpdate(sess.id, update)
			if tc.Function.Name == "update_todos" && res.Error == nil {
				s.sendPlan(sess.id, tc)
			}
		},
		Approve: func(ctx context.Context, tc api.ToolCall) (bool, error) {
			return s.requestPermission(ctx, sess, tc)
		},
	})
	sess.messages = messages

	switch {
	case ctx.Err() != nil:
		s.sendResult(req.ID, SessionPromptResult{StopReason: "cancelled"})
	case errors.Is(err, agent.ErrMaxTurns):
		s.sendResult(req.ID, SessionPromptResult{StopReason: "max_turn_requests"})
	case err != nil:
		s.sendError(req.ID, -32000, err.Error())
	case truncated:
		s.sendResult(req.ID, SessionPromptResult{StopReason: "max_tokens"})
	default:
		s.sendResult(req.ID, SessionPromptResult{StopReason: "end_turn"})
	}
}

func (s *Server) newSession(id, cwd string, servers []MCPServer) *session {
	configs := maps.Clone(s.cfg.MCPServers)
	if configs == nil {
		configs = map[string]config.MCPServerConfig{}
	}
	for _, srv := range servers {
		if srv.Type == "sse" {
			slog.Warn("ACP: ignoring MCP server with unsupported SSE transport", "server", srv.Name)
			continue
		}
		configs[srv.Name] = config.MCPServerConfig{
			Command:     srv.Command,
			Args:        srv.Args,
			Env:         toMap(srv.Env),
			URL:         srv.URL,
			Headers:     toMap(srv.Headers),
			WorkingDir:  cwd,
			CallTimeout: 2 * time.Minute,
		}
	}
	manager := mcp.NewManager(configs, s.version)
	exec := tools.NewExecutor(&s.cfg.Tools, tools.NewResultStore(), manager)
	sess := &session{
		id:    id,
		cwd:   cwd,
		mcp:   manager,
		agent: agent.New(s.apiClient, s.ctxCfg, exec, agent.NewPolicy(&s.cfg.Tools, cwd), tools.NewScratchpad()),
	}
	sess.agent.EnableSubagents(agent.SubagentConfig{
		Config: s.cfg,
		Approve: func(ctx context.Context, _ string, _ *agent.Policy, tc api.ToolCall) (bool, error) {
			return s.requestPermission(ctx, sess, tc)
		},
	})
	return sess
}

func toMap(pairs []NameValue) map[string]string {
	out := make(map[string]string, len(pairs))
	for _, p := range pairs {
		out[p.Name] = p.Value
	}
	return out
}

// promptText flattens the content blocks of a prompt.
func promptText(blocks []ContentBlock) string {
	var parts []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			parts = append(parts, b.Text)
		case "resource_link":
			parts = append(parts, "@"+strings.TrimPrefix(b.URI, "file://"))
		case "resource":
			if b.Resource != nil {
				parts = append(parts, fmt.Sprintf("<file path=%q>\n%s\n</file>", strings.TrimPrefix(b.Resource.URI, "file://"), b.Resource.Text))
			}
		}
	}
	return strings.Join(parts, "\n")
}

// promptImages returns the images of a prompt.
func promptImages(blocks []ContentBlock) ([]api.Image, error) {
	var images []api.Image
	for _, b := range blocks {
		if b.Type != "image" {
			continue
		}
		data, err := base64.StdEncoding.DecodeString(b.Data)
		if err != nil {
			return nil, fmt.Errorf("invalid image: %w", err)
		}
		img, err := media.FromBytes(fmt.Sprintf("%d", len(images)+1), data)
		if err != nil {
			return nil, err
		}
		images = append(images, img)
	}
	return images, nil
}

func (s *Server) sendText(sessionID, text string) {
	s.sendUpdate(sessionID, MessageChunk{SessionUpdate: "agent_message_chunk", Content: ContentBlock{Type: "text", Text: text}})
}

// sendPlan shows the todo list as the plan of the session.
func (s *Server) sendPlan(sessionID string, tc api.ToolCall) {
	todos, err := tools.ParseTodos(tc.Function.Arguments)
	if err != nil {
		return
	}
	entries := make([]PlanEntry, len(todos))
	for i, t := range todos {
		entries[i] = PlanEntry{Content: t.Content, Priority: "medium", Status: t.Status}
	}
	s.sendUpdate(sessionID, PlanUpdate{SessionUpdate: "plan", Entries: entries})
}

func (s *Server) sendUpdate(sessionID string, update any) {
	s.sendNotification("session/update", SessionUpdateParams{SessionID: sessionID, Update: update})
}

// describeToolCall builds what the editor shows about a tool call.
func describeToolCall(tc api.ToolCall, update, status string) ToolCallUpdate {
	out := ToolCallUpdate{
		SessionUpdate: update,
		ToolCallID:    tc.ID,
		Title:         tc.Function.Name,
		Kind:          "other",
		Status:        status,
	}
	if json.Valid([]byte(tc.Function.Arguments)) {
		out.RawInput = json.RawMessage(tc.Function.Arguments)
	}
	var args struct {
		Path    string `json:"path"`
		Command string `json:"command"`
		Pattern string `json:"pattern"`
		URL     string `json:"url"`
		Query   string `json:"query"`
	}
	_ = json.Unmarshal([]byte(tc.Function.Arguments), &args)
	switch name := tc.Function.Name; name {
	case "read_file", "list_directory", "read_skill", "get_diagnostics":
		out.Kind = "read"
	case "find_files", "grep_files":
		out.Kind = "search"
		out.Title += " " + args.Pattern
	case "execute_command":
		out.Kind = "execute"
		out.Title = args.Command
	case "web_search":
		out.Kind = "search"
		out.Title += " " + args.Query
	case "fetch_url":
		out.Kind = "fetch"
		out.Title += " " + args.URL
	default:
		if agent.IsEditTool(name) {
			out.Kind = "edit"
			if diff := tools.PreviewEdit(tc); diff != "" && status == "pending" {
				out.Content = []ToolCallContent{{Type: "content", Content: ContentBlock{Type: "text", Text: "```diff\n" + diff + "\n```"}}}
			}
		}
	}
	if args.Path != "" {
		out.Title += " " + args.Path
		if abs, err := filepath.Abs(args.Path); err == nil {
			out.Locations = []ToolCallLocation{{Path: abs}}
		}
	}
	return out
}

// requestPermission sends a session/request_permission call to the client and
// waits for the response. Returns (true, nil) if approved.
func (s *Server) requestPermission(ctx context.Context, sess *session, tc api.ToolCall) (bool, error) {
	id := s.nextReqID.Add(1)

	call := &pendingCall{
		resultCh: make(chan json.RawMessage, 1),
		errCh:    make(chan *RPCError, 1),
	}

	s.pendingMu.Lock()
	s.pending[id] = call
	s.pendingMu.Unlock()

	req := OutgoingRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  "session/request_permission",
		Params: RequestPermissionParams{
			SessionID: sess.id,
			ToolCall:  describeToolCall(tc, "", "pending"),
			Options: []PermissionOption{
				{OptionID: "allow", Name: "Allow", Kind: "allow_once"},
				{OptionID: "allow_session", Name: "Allow for this session", Kind: "allow_always"},
				{OptionID: "reject", Name: "Reject", Kind: "reject_once"},
			},
		},
	}

	s.writerMu.Lock()
	err := s.encoder.Encode(req)
	s.writerMu.Unlock()
	if err != nil {
		s.pendingMu.Lock()
		delete(s.pending, id)
		s.pendingMu.Unlock()
		return false, fmt.Errorf("write permission request: %w", err)
	}

	select {
	case <-ctx.Done():
		s.pendingMu.Lock()
		delete(s.pending, id)
		s.pendingMu.Unlock()
		return false, ctx.Err()
	case rpcErr := <-call.errCh:
		return false, fmt.Errorf("permission error %d: %s", rpcErr.Code, rpcErr.Message)
	case result := <-call.resultCh:
		var res RequestPermissionResult
		if err := json.Unmarshal(result, &res); err != nil {
			return false, fmt.Errorf("parse permission response: %w", err)
		}
		if res.Outcome.Outcome != "selected" {
			return false, nil
		}
		switch res.Outcome.OptionID {
		case "allow":
			return true, nil
		case "allow_session":
			if sess.agent.Policy.AllowForSession(tc) == "" && agent.IsEditTool(tc.Function.Name) {
				sess.agent.Policy.SetMode(agent.ModeAutoEdit)
			}
			return true, nil
		}
		return false, nil
	}
}

func (s *Server) sendResult(id json.RawMessage, result interface{}) {
	resp := Response{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	}
	s.writerMu.Lock()
	defer s.writerMu.Unlock()
	if err := s.encoder.Encode(resp); err != nil {
		slog.Error("ACP: failed to write response", "error", err)
	}
}

func (s *Server) sendError(id json.RawMessage, code int, message string) {
	resp := Response{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &RPCError{Code: code, Message: message},
	}
	s.writerMu.Lock()
	defer s.writerMu.Unlock()
	if err := s.encoder.Encode(resp); err != nil {
		slog.Error("ACP: failed to write error response", "error", err)
	}
}

func (s *Server) sendNotification(method string, params interface{}) {
	notif := Notification{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	}
	s.writerMu.Lock()
	defer s.writerMu.Unlock()
	if err := s.encoder.Encode(notif); err != nil {
		slog.Error("ACP: failed to write notification", "error", err)
	}
}
