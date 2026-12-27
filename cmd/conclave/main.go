package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/texhik/conclave/internal/app"
	"github.com/texhik/conclave/internal/board"
	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/gitx"
	"github.com/texhik/conclave/internal/harness"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/tracker"
	"github.com/texhik/conclave/internal/tui"
	"github.com/texhik/conclave/internal/usage"
	"github.com/texhik/conclave/internal/web"
)

var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "conclave:", err)
		os.Exit(1)
	}
}

func run() error {
	cwd, _ := os.Getwd()
	if len(os.Args) == 1 {
		return runTUI(cwd, "")
	}
	cmd := os.Args[1]
	args := os.Args[2:]
	switch cmd {
	case "version", "--version", "-v":
		fmt.Println("conclave", version)
		return nil
	case "help", "--help", "-h":
		fmt.Print(help)
		return nil
	case "config":
		return configCmd(cwd, args)
	case "models":
		return modelsCmd(cwd, args)
	case "login":
		return loginCmd(args)
	case "logout":
		return logoutCmd(args)
	case "run":
		return runHeadless(cwd, args)
	case "sessions":
		return sessionsCmd()
	case "board":
		return boardCmd(cwd, args)
	case "metrics":
		return metricsCmd(cwd, args)
	case "backup":
		return backupCmd(cwd, args)
	case "cleanup":
		return cleanupCmd(cwd, args)
	case "bench":
		return benchCmd(cwd, args)
	case "serve":
		return serveCmd(args)
	case "tui":
		return runTUI(cwd, firstProfile(args))
	default:
		// Allow `conclave "prompt"` as a shortcut to headless run.
		if !strings.HasPrefix(cmd, "-") {
			return runHeadless(cwd, os.Args[1:])
		}
		return fmt.Errorf("unknown command %q\n\n%s", cmd, help)
	}
}

func runTUI(cwd, profile string) error {
	a, err := app.New(context.Background(), cwd, profile)
	if err != nil {
		return err
	}
	defer a.Close()
	p := tea.NewProgram(tui.New(a), tea.WithAltScreen())
	_, err = p.Run()
	return err
}

func configCmd(cwd string, args []string) error {
	sub := "show"
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "init":
		path, err := config.Seed(cwd)
		if err != nil {
			return err
		}
		fmt.Println("created", path)
		fmt.Println("set OPENROUTER_API_KEY for free OpenRouter models (local Ollama is always available), then run `conclave`")
		return nil
	case "path":
		fmt.Println(config.ProjectPath(cwd))
		return nil
	case "validate", "show":
		cfg, err := config.Load(cwd)
		if err != nil {
			return err
		}
		fmt.Println("config:", cfg.Path)
		fmt.Println("profile:", cfg.DefaultProfile)
		fmt.Println("providers:", len(cfg.Providers))
		for name, p := range cfg.Providers {
			fmt.Printf("  %s: %s (%d models, parallel %d)\n", name, p.BaseURL, len(p.Models), p.MaxParallel)
		}
		for name, p := range cfg.Profiles {
			fmt.Printf("profile %s: agent=%s workers=%d\n", name, p.Agent.Model, len(p.Workers))
		}
		return nil
	default:
		return fmt.Errorf("usage: conclave config [init|validate|show|path]")
	}
}

func modelsCmd(cwd string, args []string) error {
	cfg, err := config.Load(cwd)
	if err != nil {
		return err
	}
	for pname, p := range cfg.Providers {
		for mname, m := range p.Models {
			fmt.Printf("%-10s %-40s ctx=%-8d out=%-6d\n", pname, mname, m.Context, m.MaxOutput)
		}
	}
	return nil
}

func loginCmd(args []string) error {
	provider := "openai"
	if len(args) > 0 {
		provider = strings.ToLower(strings.TrimSpace(args[0]))
	}
	if provider != "openai" && provider != "chatgpt" {
		return fmt.Errorf("usage: conclave login [openai]")
	}
	login, err := llm.BeginChatGPTLogin()
	if err != nil {
		return err
	}
	fmt.Println("Open this URL to sign in with ChatGPT:")
	fmt.Println(login.AuthURL)
	if err := llm.OpenBrowser(login.AuthURL); err != nil {
		fmt.Fprintln(os.Stderr, "could not open the browser automatically:", err)
	}
	fmt.Println("Waiting for browser sign-in...")
	creds, err := login.Wait(context.Background())
	if err != nil {
		return err
	}
	label := creds.Email
	if label == "" {
		label = creds.Subject
	}
	fmt.Printf("Signed in with ChatGPT as %s\n", label)
	return nil
}

func logoutCmd(args []string) error {
	provider := "openai"
	if len(args) > 0 {
		provider = strings.ToLower(strings.TrimSpace(args[0]))
	}
	if provider != "openai" && provider != "chatgpt" {
		return fmt.Errorf("usage: conclave logout [openai]")
	}
	if err := llm.LogoutChatGPT(context.Background()); err != nil {
		return err
	}
	fmt.Println("Signed out of ChatGPT.")
	return nil
}

func serveCmd(args []string) error {
	addr := "127.0.0.1:8787"
	if cfg, err := config.LoadGlobalOnly(); err == nil && cfg.Server.Address != "" {
		addr = cfg.Server.Address
	}
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--addr", "-a":
			if i+1 >= len(args) {
				return fmt.Errorf("--addr needs a value")
			}
			i++
			addr = args[i]
		case "--help", "-h":
			fmt.Println("usage: conclave serve [--addr 127.0.0.1:8787]")
			return nil
		}
	}
	server := web.NewServer()
	server.EnableServerLogs()
	srv := &http.Server{Addr: addr, Handler: server.Handler(), ReadHeaderTimeout: 10 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutdownCtx)
	}()
	fmt.Printf("conclave web UI: http://%s\n", addr)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func boardCmd(cwd string, args []string) error {
	repair := false
	adoptRun := ""
	for i, arg := range args {
		switch arg {
		case "audit":
		case "--repair":
			repair = true
		case "adopt":
			if i+1 >= len(args) {
				return fmt.Errorf("usage: conclave board adopt <run_id>")
			}
			adoptRun = args[i+1]
		default:
			if adoptRun == "" {
				return fmt.Errorf("usage: conclave board audit [--repair] | adopt <run_id>")
			}
		}
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return err
	}
	path := filepath.Join(abs, ".conclave", "conclave.db")
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("no board database at %s", path)
	}
	st, err := store.Open(path)
	if err != nil {
		return err
	}
	defer st.Close()
	ctx := context.Background()
	if adoptRun != "" {
		tr, err := tracker.New(st.DB(), abs)
		if err != nil {
			return err
		}
		review, err := tr.List(ctx, tracker.Filter{Status: []tracker.TaskStatus{tracker.StatusReview}, Limit: 1000})
		if err != nil {
			return err
		}
		adopted := 0
		for _, task := range review {
			if task.RunID != "" || task.BatchID != "" {
				continue
			}
			if err := tr.AdoptRunMembership(ctx, task.ID, adoptRun); err != nil {
				return err
			}
			fmt.Printf("adopted %s -> %s\n", task.ID, adoptRun)
			adopted++
		}
		if adopted == 0 {
			fmt.Println("No unowned Review tasks to adopt.")
		}
		return nil
	}
	var issues []tracker.Issue
	if repair {
		tr, err := tracker.New(st.DB(), abs)
		if err != nil {
			return err
		}
		if _, err := tr.RecoverInterrupted(ctx, "board audit --repair"); err != nil {
			return err
		}
		issues, err = tr.Audit(ctx)
		if err != nil {
			return err
		}
	} else {
		issues, err = tracker.AuditDB(ctx, st.DB(), "")
		if err != nil {
			return err
		}
	}
	for _, issue := range issues {
		fmt.Printf("%s: %s\n", issue.TaskID, issue.Detail)
	}
	if len(issues) > 0 {
		if repair {
			return fmt.Errorf("%d board discrepancies remain", len(issues))
		}
		return fmt.Errorf("%d board discrepancies; run `conclave board audit --repair`", len(issues))
	}
	fmt.Println("No board discrepancies.")
	return nil
}

func metricsCmd(cwd string, args []string) error {
	action := "export"
	dbPath := ""
	outPath := ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "export":
			action = "export"
		case "--db":
			if i+1 >= len(args) {
				return fmt.Errorf("--db needs a path")
			}
			i++
			dbPath = args[i]
		case "--out":
			if i+1 >= len(args) {
				return fmt.Errorf("--out needs a path")
			}
			i++
			outPath = args[i]
		case "-h", "--help":
			fmt.Println("usage: conclave metrics export [--db path] [--out file]")
			return nil
		default:
			return fmt.Errorf("usage: conclave metrics export [--db path] [--out file]")
		}
	}
	if action != "export" {
		return fmt.Errorf("usage: conclave metrics export [--db path] [--out file]")
	}
	if dbPath == "" {
		abs, err := filepath.Abs(cwd)
		if err != nil {
			return err
		}
		dbPath = filepath.Join(abs, ".conclave", "conclave.db")
	}
	if _, err := os.Stat(dbPath); err != nil {
		return fmt.Errorf("no workspace database at %s", dbPath)
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	u, err := usage.New(st.DB())
	if err != nil {
		return err
	}
	data, err := u.ExportJSON(context.Background())
	if err != nil {
		return err
	}
	if outPath != "" {
		if err := os.WriteFile(outPath, append(data, '\n'), 0o600); err != nil {
			return err
		}
		fmt.Println("wrote", outPath)
		return nil
	}
	fmt.Println(string(data))
	return nil
}

func backupCmd(cwd string, args []string) error {
	dbPath, outPath := "", ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--db":
			if i+1 >= len(args) {
				return fmt.Errorf("--db needs a path")
			}
			i++
			dbPath = args[i]
		case "--out", "-o":
			if i+1 >= len(args) {
				return fmt.Errorf("--out needs a path")
			}
			i++
			outPath = args[i]
		case "-h", "--help":
			fmt.Println("usage: conclave backup [--db path] --out backup.db")
			return nil
		default:
			return fmt.Errorf("usage: conclave backup [--db path] --out backup.db")
		}
	}
	if outPath == "" {
		return fmt.Errorf("usage: conclave backup [--db path] --out backup.db")
	}
	if dbPath == "" {
		abs, err := filepath.Abs(cwd)
		if err != nil {
			return err
		}
		dbPath = filepath.Join(abs, ".conclave", "conclave.db")
	}
	summary, err := store.BackupDatabase(context.Background(), dbPath, outPath)
	if err != nil {
		return err
	}
	raw, _ := json.MarshalIndent(summary, "", "  ")
	fmt.Println(string(raw))
	return nil
}

func cleanupCmd(cwd string, args []string) error {
	apply, asJSON := false, false
	for _, arg := range args {
		switch arg {
		case "--apply", "--confirm":
			apply = true
		case "--json":
			asJSON = true
		case "-h", "--help":
			fmt.Println("usage: conclave cleanup [--apply] [--json]")
			return nil
		default:
			return fmt.Errorf("usage: conclave cleanup [--apply] [--json]")
		}
	}
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return err
	}
	ctx := context.Background()
	protected := activeTeamRuns(ctx, abs)
	var all []board.CleanupCandidate
	for _, repoDir := range gitx.DiscoverRepos(ctx, abs) {
		candidates, err := board.PlanWorktreeCleanup(ctx, repoDir, abs, protected...)
		if err != nil {
			return err
		}
		all = append(all, candidates...)
	}
	if asJSON {
		raw, _ := json.MarshalIndent(all, "", "  ")
		fmt.Println(string(raw))
	} else {
		for _, candidate := range all {
			state := "SKIP"
			if candidate.Safe {
				state = "SAFE"
			}
			fmt.Printf("%s %s [%s]: %s\n", state, candidate.Path, candidate.Branch, candidate.Reason)
		}
		if len(all) == 0 {
			fmt.Println("No Conclave Board worktrees to clean.")
		}
	}
	if !apply {
		return nil
	}
	removed, err := board.ApplyWorktreeCleanup(ctx, abs, all, protected...)
	for _, path := range removed {
		fmt.Println("removed", path)
	}
	return err
}

// activeTeamRuns returns short run directory names whose runs must not be
// cleaned: only completed/cancelled runs are safe to remove worktrees from.
func activeTeamRuns(ctx context.Context, workspaceRoot string) []string {
	dbPath := filepath.Join(workspaceRoot, ".conclave", "conclave.db")
	if _, err := os.Stat(dbPath); err != nil {
		return nil
	}
	st, err := store.Open(dbPath)
	if err != nil {
		return nil
	}
	defer st.Close()
	rows, err := st.DB().QueryContext(ctx, `SELECT id FROM runs WHERE phase NOT IN (?,?)`, string(domain.RunCompleted), string(domain.RunCancelled))
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) != nil {
			continue
		}
		short := strings.TrimPrefix(id, "run_")
		if len(short) > 12 {
			short = short[:12]
		}
		out = append(out, short)
	}
	return out
}

func benchCmd(cwd string, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: conclave bench report --input observations.json [--out report.md] | collect ...")
	}
	if args[0] == "collect" {
		return benchCollectCmd(cwd, args[1:])
	}
	if args[0] != "report" {
		return fmt.Errorf("usage: conclave bench report --input observations.json [--out report.md] | collect ...")
	}
	input, output := "", ""
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--input", "-i":
			if i+1 >= len(args) {
				return fmt.Errorf("%s needs a path", args[i])
			}
			i++
			input = args[i]
		case "--out", "-o":
			if i+1 >= len(args) {
				return fmt.Errorf("%s needs a path", args[i])
			}
			i++
			output = args[i]
		case "-h", "--help":
			fmt.Println("usage: conclave bench report --input observations.json [--out report.md]")
			return nil
		default:
			return fmt.Errorf("unknown bench option %q", args[i])
		}
	}
	if input == "" {
		return fmt.Errorf("usage: conclave bench report --input observations.json [--out report.md]")
	}
	data, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	observations, err := harness.LoadObservations(data)
	if err != nil {
		return err
	}
	markdown := harness.Markdown(harness.Analyze(observations))
	if output != "" {
		if err := os.WriteFile(output, []byte(markdown), 0o600); err != nil {
			return err
		}
		fmt.Println("wrote", output)
		return nil
	}
	fmt.Print(markdown)
	return nil
}

func benchCollectCmd(cwd string, args []string) error {
	dbPath, variant, scenario, output := "", "", "live", ""
	appendMode := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--db":
			if i+1 >= len(args) {
				return fmt.Errorf("--db needs a path")
			}
			i++
			dbPath = args[i]
		case "--variant":
			if i+1 >= len(args) {
				return fmt.Errorf("--variant needs A or B")
			}
			i++
			variant = strings.ToUpper(strings.TrimSpace(args[i]))
		case "--scenario":
			if i+1 >= len(args) {
				return fmt.Errorf("--scenario needs a name")
			}
			i++
			scenario = args[i]
		case "--out", "-o":
			if i+1 >= len(args) {
				return fmt.Errorf("--out needs a path")
			}
			i++
			output = args[i]
		case "--append":
			appendMode = true
		case "-h", "--help":
			fmt.Println("usage: conclave bench collect --db path --variant A|B [--scenario name] [--out file] [--append]")
			return nil
		default:
			return fmt.Errorf("unknown collect option %q", args[i])
		}
	}
	if variant != "A" && variant != "B" {
		return fmt.Errorf("--variant must be A or B")
	}
	if dbPath == "" {
		dbPath = filepath.Join(cwd, ".conclave", "conclave.db")
	}
	if _, err := os.Stat(dbPath); err != nil {
		return fmt.Errorf("no workspace database at %s", dbPath)
	}
	ctx := context.Background()
	st, err := store.Open(dbPath)
	if err != nil {
		return err
	}
	defer st.Close()
	rows, err := st.DB().QueryContext(ctx, "SELECT data FROM runs ORDER BY created_at, rowid")
	if err != nil {
		return err
	}
	var runs []*domain.Run
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			rows.Close()
			return err
		}
		var run domain.Run
		if err := json.Unmarshal(data, &run); err != nil {
			continue
		}
		runs = append(runs, &run)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	active := map[string]int64{}
	requests := map[string]int{}
	if u, err := usage.New(st.DB()); err == nil {
		if aggs, err := u.ByRun(ctx); err == nil {
			for _, agg := range aggs {
				active[agg.RunID] = agg.UnionActiveMS
				requests[agg.RunID] = agg.Requests
			}
		}
	}
	observations := harness.CollectObservations(runs, harness.CollectOptions{
		Variant: variant, Scenario: scenario, ActiveMS: active, Requests: requests,
	})
	if appendMode && output != "" {
		if data, err := os.ReadFile(output); err == nil {
			previous, err := harness.LoadObservations(data)
			if err != nil {
				return err
			}
			nextRun := 1
			for _, o := range previous {
				if o.Scenario == scenario && o.Variant == variant && o.Run >= nextRun {
					nextRun = o.Run + 1
				}
			}
			for i := range observations {
				observations[i].Run = nextRun + i
			}
			observations = append(previous, observations...)
		}
	}
	raw, err := json.MarshalIndent(observations, "", "  ")
	if err != nil {
		return err
	}
	if output != "" {
		if err := os.WriteFile(output, append(raw, '\n'), 0o600); err != nil {
			return err
		}
		fmt.Printf("wrote %s (%d observations)\n", output, len(observations))
		return nil
	}
	fmt.Println(string(raw))
	return nil
}

func sessionsCmd() error {
	st, err := store.Open("")
	if err != nil {
		return err
	}
	defer st.Close()
	list, err := st.ListSessions(context.Background(), 30)
	if err != nil {
		return err
	}
	for _, s := range list {
		fmt.Printf("%s  %-8s %-28s %s\n", s.ID, s.Mode, truncate(s.Model, 28), s.Title)
	}
	return nil
}

func runHeadless(cwd string, args []string) error {
	profile := ""
	var promptParts []string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-p", "--profile":
			if i+1 >= len(args) {
				return fmt.Errorf("%s needs a value", args[i])
			}
			i++
			profile = args[i]
		case "-h", "--help":
			fmt.Println("usage: conclave run [-p profile] \"prompt\"")
			return nil
		default:
			promptParts = append(promptParts, args[i])
		}
	}
	prompt := strings.TrimSpace(strings.Join(promptParts, " "))
	if prompt == "" {
		return fmt.Errorf("prompt is required: conclave run \"...\"")
	}
	abs, _ := filepath.Abs(cwd)
	a, err := app.New(context.Background(), abs, profile)
	if err != nil {
		return err
	}
	defer a.Close()
	if a.State().Session.Mode == domain.ModeConclave {
		_ = a.SetMode(domain.ModeBuild)
	}
	events, unsub := a.Bus().Subscribe()
	defer unsub()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- a.Send(ctx, prompt) }()
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			switch ev.Type {
			case "assistant.delta":
				fmt.Print(ev.Text)
			case "tool.started":
				if p, ok := ev.Payload.(map[string]any); ok {
					if call, ok := p["call"].(domain.ToolCall); ok {
						fmt.Fprintf(os.Stderr, "\n[tool] %s %s\n", call.Name, truncate(call.Arguments, 160))
					}
				}
			case "tool.failed":
				fmt.Fprintf(os.Stderr, "\n[tool failed] %s\n", ev.Text)
			case "usage.updated":
				if u, ok := ev.Payload.(domain.UsageRecord); ok {
					fmt.Fprintf(os.Stderr, "[usage] %s/%s %d→%d\n", u.Provider, u.Model, u.InputTokens, u.OutputTokens)
				}
			}
		case err := <-done:
			fmt.Println()
			if err != nil {
				return err
			}
			st := a.State()
			fmt.Fprintf(os.Stderr, "[done] context %d/%d\n", st.Session.ContextTokens, st.ContextLimit)
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func firstProfile(args []string) string {
	for i := 0; i < len(args); i++ {
		if (args[i] == "-p" || args[i] == "--profile") && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

const help = `conclave — terminal multi-agent coding assistant

Usage:
  conclave                      start the TUI
  conclave serve [--addr]       start the web UI (uses server.address config)
  conclave run "prompt"         run a single prompt headlessly
  conclave config init          create .conclave/config.yaml
  conclave config validate      validate configuration
  conclave config path          print the project config path
  conclave models               list configured models
  conclave login [openai]       sign in with ChatGPT for OpenAI plan usage
  conclave logout [openai]      sign out of ChatGPT
  conclave sessions             list recent sessions
  conclave board audit [--repair]  report or repair Board state without approving results
  conclave board adopt <run_id> attach only unowned Review tasks to a run explicitly
  conclave metrics export [--db path] [--out file]  export anonymized timing/token metrics
  conclave backup [--db path] --out backup.db       verified consistent SQLite snapshot
  conclave cleanup [--apply]                         list or remove merged clean Board worktrees
  conclave bench report --input file [--out file]   summarize A/B experiment observations
  conclave bench collect --db file --variant A|B [--scenario name] [--out file] [--append]  collect A/B observations from workspace runs
  conclave version

Environment:
  OPENROUTER_API_KEY                     free OpenRouter models key
  CONCLAVE_DB                            override the SQLite database path
  CONCLAVE_LLM_FIRST_TOKEN_TIMEOUT       first-token timeout (default 180s)
  CONCLAVE_LLM_IDLE_TIMEOUT              stream idle timeout (default 180s)
`
