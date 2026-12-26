package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/alecthomas/kong"

	"github.com/tokuhirom/ashron/internal/acp"
	"github.com/tokuhirom/ashron/internal/agent"
	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
	"github.com/tokuhirom/ashron/internal/logger"
	"github.com/tokuhirom/ashron/internal/mcp"
	"github.com/tokuhirom/ashron/internal/media"
	"github.com/tokuhirom/ashron/internal/session"
	"github.com/tokuhirom/ashron/internal/skills"
	"github.com/tokuhirom/ashron/internal/tools"
	"github.com/tokuhirom/ashron/internal/tui"
)

var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

var cli struct {
	APIKey      string `help:"API key for the active provider (overrides config)" name:"api-key"`
	Model       string `help:"Model to use (overrides config)"`
	BaseURL     string `help:"API base URL (overrides config)" name:"base-url"`
	Log         string `help:"Path to log file for debugging"`
	Debug       bool   `help:"Enable debug logging to $XDG_DATA_HOME/ashron/logs"`
	Yolo        bool   `help:"Disable sandbox and require no tool approvals (dangerous)" env:"ASHRON_YOLO" negatable:""`
	SandboxMode string `help:"How to isolate commands: auto, off, or external if Ashron itself runs in a sandbox (overrides config)" name:"sandbox-mode" env:"ASHRON_SANDBOX_MODE" enum:"auto,off,external," default:""`
	Resume      string `help:"Resume a previous session by ID" name:"resume"`
	Continue    bool   `help:"Continue the last session of the current directory" name:"continue" short:"c"`
	Pick        bool   `help:"Show interactive session picker to resume a previous session" name:"pick"`

	Print    string   `help:"Run one prompt without the TUI and print the answer. Use - to read the prompt from stdin" short:"p" placeholder:"PROMPT"`
	File     []string `help:"With --print: attach an image or a text file. Can be repeated" short:"f" name:"file" type:"existingfile" sep:"none"`
	JSON     bool     `help:"With --print: write one JSON object per line for every message, tool call and the result" name:"json"`
	AutoEdit bool     `help:"With --print: allow file edits inside the working directory" name:"auto-edit"`
	MaxTurns int      `help:"With --print: maximum number of model requests" name:"max-turns" default:"100"`

	MCPLogin  string `help:"Log in to a remote MCP server of the config file with the browser, and exit" name:"mcp-login" placeholder:"SERVER"`
	MCPLogout string `help:"Forget the login to an MCP server, and exit" name:"mcp-logout" placeholder:"SERVER"`

	Orchestrate bool `help:"Start as an orchestrator that delegates work to parallel threads, each on its own Git branch" name:"orchestrate"`

	Acp bool `help:"Run as an ACP (Agent Client Protocol) server over stdin/stdout" name:"acp"`

	Version kong.VersionFlag `help:"Show version and exit"`
}

func main() {
	ctx := kong.Parse(&cli,
		kong.Name("ashron"),
		kong.Description("AI Coding Assistant\n\nAn interactive AI-powered coding assistant that helps with software engineering tasks."),
		kong.Vars{"version": fmt.Sprintf("%s (commit: %s, built: %s)", version, commit, date)},
	)
	_ = ctx

	// Load configuration
	cfg, err := loadConfig()
	if err != nil {
		log.Fatalf("Failed to load configuration: %v", err)
	}

	// Override with command-line flags
	provName := cfg.Default.Provider
	if cli.Model != "" {
		foundProv, _, _, err := cfg.FindModel(cli.Model)
		if err != nil {
			log.Fatalf("Model not found: %v", err)
		}
		cfg.Default.Provider = foundProv
		cfg.Default.Model = cli.Model
		provName = foundProv
	}
	if cli.APIKey != "" {
		if prov, ok := cfg.Providers[provName]; ok {
			prov.APIKey = cli.APIKey
			cfg.Providers[provName] = prov
		}
	}
	if cli.BaseURL != "" {
		if prov, ok := cfg.Providers[provName]; ok {
			prov.BaseURL = cli.BaseURL
			cfg.Providers[provName] = prov
		}
	}
	if cli.SandboxMode != "" {
		cfg.Tools.SandboxMode = cli.SandboxMode
	}
	if cli.Yolo {
		cfg.Tools.Yolo = true
		cfg.Tools.SandboxMode = tools.EffectiveSandboxMode(&cfg.Tools, tools.ExecuteCommandArgs{})
	}

	// Validate configuration
	if err := cfg.Validate(); err != nil {
		log.Fatalf("Invalid configuration: %v", err)
	}

	// Setup logging
	logPath := cli.Log
	if logPath == "" && (cli.Debug || cfg.Debug) {
		logPath = logger.DefaultLogFilePath(time.Now())
	}
	if err := logger.Setup(logPath); err != nil {
		log.Fatalf("Failed to setup logging: %v\n", err)
	}
	defer logger.Close()

	slog.Info("Starting Ashron", "version", version, "commit", commit)
	tui.SetBuildInfo(version, commit, date)

	if cli.MCPLogin != "" || cli.MCPLogout != "" {
		if err := runMCPAuth(cfg); err != nil {
			fmt.Fprintf(os.Stderr, "ashron: %v\n", err)
			logger.Close()
			os.Exit(1)
		}
		return
	}

	// ACP server mode: communicate with an editor via JSON-RPC 2.0 over stdin/stdout.
	if cli.Acp {
		_, providerCfg, err := cfg.ActiveProvider()
		if err != nil {
			log.Fatalf("ACP: failed to get provider: %v", err)
		}
		_, modelCfg, err := cfg.ActiveModel()
		if err != nil {
			log.Fatalf("ACP: failed to get model: %v", err)
		}
		activeCtx, err := cfg.ActiveContext()
		if err != nil {
			log.Fatalf("ACP: failed to get context config: %v", err)
		}
		apiClient := api.NewClient(providerCfg, modelCfg, activeCtx)
		acpServer := acp.NewServer(cfg, apiClient, activeCtx, version)
		if err := acpServer.Run(); err != nil {
			log.Fatalf("ACP server error: %v", err)
		}
		return
	}

	// Load session for resume if requested
	var sess *session.Session
	if cli.Resume != "" {
		var loadErr error
		sess, loadErr = session.Load(cli.Resume)
		if loadErr != nil {
			log.Fatalf("Failed to load session: %v", loadErr)
		}
	} else if cli.Continue {
		cwd, err := os.Getwd()
		if err != nil {
			log.Fatalf("Failed to determine the working directory: %v", err)
		}
		if sess, err = session.Latest(cwd); err != nil {
			log.Fatalf("Failed to continue: %v", err)
		}
	} else if cli.Pick {
		summaries, listErr := session.ListSummaries(30)
		if listErr != nil {
			slog.Warn("Failed to list sessions", "error", listErr)
		} else if len(summaries) > 0 {
			pick, pickErr := tui.SelectSessionInteractive(summaries)
			if pickErr != nil {
				slog.Warn("Session picker failed", "error", pickErr)
			} else if pick.Cancelled {
				os.Exit(0)
			} else if pick.SessionID != "" {
				var loadErr error
				sess, loadErr = session.Load(pick.SessionID)
				if loadErr != nil {
					log.Fatalf("Failed to load selected session: %v", loadErr)
				}
			}
		}
	}

	if cli.Print != "" {
		if err := runPrint(cfg, sess); err != nil {
			fmt.Fprintf(os.Stderr, "ashron: %v\n", err)
			logger.Close()
			os.Exit(1)
		}
		return
	}

	// Create the simple TUI model (streaming mode)
	tuiModel, err := tui.NewSimpleModel(cfg, sess)
	if err != nil {
		log.Fatalf("Failed to create application: %v", err)
	}

	if cli.Orchestrate {
		if err := tuiModel.Orchestrate(true); err != nil {
			log.Fatalf("Failed to start the orchestrator: %v", err)
		}
	}

	p := tea.NewProgram(tuiModel)

	// Run the program
	finalModel, err := p.Run()
	tuiModel.Close()
	if err != nil {
		fmt.Printf("Error running application: %v\n", err)
		os.Exit(1)
	}

	// Print resume hint after exit
	if sm, ok := finalModel.(*tui.SimpleModel); ok {
		if id := sm.SessionID(); id != "" {
			fmt.Printf("\nTo resume this session: ashron --resume %s\n", id)
		}
	}
}

func loadConfig() (*config.Config, error) {
	return config.Load()
}

// runMCPAuth handles --mcp-login and --mcp-logout.
func runMCPAuth(cfg *config.Config) error {
	name := cmp.Or(cli.MCPLogin, cli.MCPLogout)
	server, ok := cfg.MCPServers[name]
	if !ok {
		return fmt.Errorf("no MCP server named %q is configured", name)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	servers := mcp.NewManager(map[string]config.MCPServerConfig{name: server}, version)
	defer servers.Close()

	if cli.MCPLogin == "" {
		if err := servers.Logout(ctx, name); err != nil {
			return err
		}
		fmt.Printf("Logged out of %s\n", name)
		return nil
	}
	err := servers.Login(ctx, name, func(url string) {
		fmt.Printf("Log in to %s in your browser. If it did not open, go to:\n%s\n", name, url)
		mcp.OpenBrowser(url)
	})
	if err != nil {
		return err
	}
	fmt.Printf("Logged in to %s, %d tools\n", name, len(servers.Status()[0].Tools))
	return nil
}

const maxAttachedText = 200_000 // bytes

// printMessage builds the message for --print and --file.
func printMessage(prompt string, files []string) (api.Message, error) {
	images, err := media.Attachments(prompt)
	if err != nil {
		return api.Message{}, err
	}
	for _, file := range files {
		if !media.IsImageFile(file) {
			text, err := os.ReadFile(file)
			if err != nil {
				return api.Message{}, err
			}
			if len(text) > maxAttachedText || !utf8.Valid(text) {
				return api.Message{}, fmt.Errorf("cannot attach %s: only images and text files up to %d KB are supported", file, maxAttachedText/1000)
			}
			prompt += fmt.Sprintf("\n\n<file path=%q>\n%s\n</file>", file, text)
			continue
		}
		img, err := media.Load(file)
		if err != nil {
			return api.Message{}, err
		}
		images = append(images, img)
	}
	msg := api.NewUserMessage(prompt)
	msg.Images = images
	return msg, nil
}

// runPrint handles --print.
func runPrint(cfg *config.Config, sess *session.Session) error {
	prompt := cli.Print
	if prompt == "-" {
		data, err := io.ReadAll(os.Stdin)
		if err != nil {
			return fmt.Errorf("read prompt: %w", err)
		}
		prompt = string(data)
	}
	if strings.TrimSpace(prompt) == "" {
		return errors.New("the prompt is empty")
	}
	message, err := printMessage(prompt, cli.File)
	if err != nil {
		return err
	}

	provName, provCfg, err := cfg.ActiveProvider()
	if err != nil {
		return err
	}
	modelName, modelCfg, err := cfg.ActiveModel()
	if err != nil {
		return err
	}
	ctxCfg, err := cfg.ActiveContext()
	if err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	servers := mcp.NewManager(cfg.MCPServers, version)
	defer servers.Close()
	defer tools.CancelAllRunningSubagents()
	defer tools.StopBackgroundCommands()

	scratchpad := tools.NewScratchpad()
	policy := agent.NewPolicy(&cfg.Tools, cwd)
	if cli.AutoEdit {
		policy.SetMode(agent.ModeAutoEdit)
	}
	ag := agent.New(api.NewClient(provCfg, modelCfg, ctxCfg), ctxCfg,
		tools.NewExecutor(&cfg.Tools, tools.NewResultStore(), servers), policy, scratchpad)
	ag.MaxTurns = cli.MaxTurns
	tools.ConfigureScratchpad(scratchpad)
	ag.EnableSubagents(agent.SubagentConfig{Config: cfg})
	tools.ConfigureSubagents(ag.Subagents)

	var messages []api.Message
	if sess != nil {
		messages = sess.Messages
		// File changes are not recorded here, so /undo could not take them back.
		sess.Turns = nil
	} else {
		sess = session.New(provName, modelName)
		messages = []api.Message{api.NewSystemMessage(agent.SystemPrompt(&cfg.Tools, skills.Discover()))}
	}
	messages = append(messages, message)
	var runErr error
	if cli.JSON {
		messages, runErr = ag.RunHeadlessJSON(ctx, messages, sess.ID, os.Stdout)
	} else {
		messages, runErr = ag.RunHeadless(ctx, messages, os.Stdout, os.Stderr)
	}

	for _, st := range servers.Status() {
		if st.State == mcp.StateFailed || st.State == mcp.StateNeedsLogin {
			fmt.Fprintf(os.Stderr, "! MCP server %s: %s\n", st.Name, st.Error)
		}
	}
	sess.Messages = messages
	if err := sess.Save(); err != nil {
		slog.Warn("Failed to save session", "error", err)
	} else {
		fmt.Fprintf(os.Stderr, "session: %s\n", sess.ID)
	}
	return runErr
}
