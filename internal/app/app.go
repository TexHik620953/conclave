package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/texhik/conclave/internal/agent"
	"github.com/texhik/conclave/internal/board"
	"github.com/texhik/conclave/internal/conclave"
	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/event"
	"github.com/texhik/conclave/internal/jobs"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/mcp"
	"github.com/texhik/conclave/internal/prompt"
	"github.com/texhik/conclave/internal/questions"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/tools"
	"github.com/texhik/conclave/internal/tracker"
	"github.com/texhik/conclave/internal/usage"
)

type App struct {
	mu              sync.Mutex
	cfg             *config.Config
	profile         config.Profile
	profileName     string
	profileOverride string
	store           *store.Store
	bus             *event.Bus
	session         *domain.Session
	previous        map[domain.Mode]*domain.Session
	cwd             string
	clients         map[string]llm.Client
	clientMu        sync.Mutex
	busy            bool
	concl           *conclave.Service
	conclKey        string
	mcpMgr          *mcp.Manager
	jobMgr          *jobs.Manager
	track           *tracker.Service
	usage           *usage.Service
	questions       *questions.Service
	queue           *board.Runner
}

type SessionInfo struct {
	HasChat   bool        `json:"has_chat"`
	HasTeam   bool        `json:"has_team"`
	ID        string      `json:"id"`
	Title     string      `json:"title"`
	Mode      domain.Mode `json:"mode"`
	Model     string      `json:"model"`
	UpdatedAt time.Time   `json:"updated_at"`
	Active    bool        `json:"active"`
}

type State struct {
	Session      *domain.Session `json:"session"`
	Cwd          string          `json:"cwd"`
	ProfileName  string          `json:"profile_name"`
	ContextLimit int             `json:"context_limit"`
	Model        llm.Model       `json:"model"`
	Busy         bool            `json:"busy"`
}

func New(ctx context.Context, cwd, profileName string) (*App, error) {
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return nil, err
	}
	cfg, err := config.Load(abs)
	if err != nil {
		return nil, err
	}
	profileOverride := strings.TrimSpace(profileName)
	if profileName == "" {
		profileName = cfg.WorkspaceProfile
	}
	if profileName == "" {
		profileName = cfg.DefaultProfile
	}
	profile, err := cfg.Profile(profileName)
	if err != nil && profileOverride == "" && cfg.WorkspaceProfile != "" {
		profileName = cfg.DefaultProfile
		profile, err = cfg.Profile(profileName)
	}
	if err != nil {
		return nil, err
	}
	if profile.Agent.Model == "" {
		return nil, fmt.Errorf("profile %q has no agent.model", profileName)
	}
	if err := os.MkdirAll(filepath.Join(abs, ".conclave"), 0o755); err != nil {
		return nil, err
	}
	st, err := store.Open(filepath.Join(abs, ".conclave", "conclave.db"))
	if err != nil {
		return nil, err
	}
	tr, err := tracker.New(st.DB(), abs)
	if err != nil {
		st.Close()
		return nil, err
	}
	usg, err := usage.New(st.DB())
	if err != nil {
		st.Close()
		return nil, err
	}
	bus := event.New()
	tr.SetBus(bus)
	qsvc, err := questions.New(st.DB(), tr, bus)
	if err != nil {
		st.Close()
		return nil, err
	}
	// No agent is waiting for an in-chat question after a restart.
	_ = qsvc.CleanupPendingInteractive(ctx)
	a := &App{
		cfg: cfg, profile: profile, profileName: profileName, profileOverride: profileOverride, store: st, bus: bus,
		cwd: abs, clients: map[string]llm.Client{},
		mcpMgr:    mcp.Connect(ctx, cfg.MCP),
		jobMgr:    jobs.New(bus, ""),
		track:     tr,
		usage:     usg,
		questions: qsvc,
	}
	if n, err := st.ImportLegacy(ctx, abs); err == nil && n > 0 {
		bus.Publish(domain.Event{Time: time.Now(), Type: "session.imported", Text: fmt.Sprintf("imported %d legacy session(s)", n)})
	}
	sess, err := st.LatestSession(ctx, abs)
	if err != nil {
		st.Close()
		return nil, err
	}
	a.queue = board.New(board.Deps{Config: cfg, Profile: profile, Tracker: tr, Bus: bus, Cwd: abs, Client: a.clientUnlocked, Usage: usg, Questions: qsvc})
	if sess == nil {
		sess = &domain.Session{
			ID: domain.NewID("ses"), Title: "New session", Cwd: abs,
			Mode: domain.ModeBuild, Model: profile.Agent.Model, Effort: profile.Agent.Effort,
			CreatedAt: time.Now(), UpdatedAt: time.Now(),
		}
	}
	if sess.Mode == domain.ModePlan {
		sess.Mode = domain.ModeBuild
		sess.PlanOnly = true
	}
	if sess.Model == "" {
		sess.Model = profile.Agent.Model
	}
	if sess.Effort == "" {
		sess.Effort = profile.Agent.Effort
	}
	a.session = sess
	if _, _, err := a.clientUnlocked(sess.Model); err != nil {
		sess.Model = profile.Agent.Model
		if _, _, err := a.clientUnlocked(sess.Model); err != nil {
			st.Close()
			return nil, err
		}
	}
	repairSession(sess)
	// The team service loads its initial transcript from storage. Save repaired
	// messages before creating it, while leaving empty startup drafts unsaved.
	if err := a.persist(ctx); err != nil {
		st.Close()
		return nil, err
	}
	a.ensureConclave()
	_ = tr.RefreshAllDependencyBlockers(context.Background())
	recovered, _ := tr.RecoverInterrupted(ctx, "server restarted while the task was running")
	if recovered > 0 {
		bus.Publish(domain.Event{Time: time.Now(), Type: "board.changed", Text: fmt.Sprintf("recovered %d interrupted task(s)", recovered)})
	}
	if recovered > 0 || tr.QueueRunning(ctx) {
		_ = a.queue.Start(context.Background())
	}
	return a, nil
}

func (a *App) Close() error {
	if a.mcpMgr != nil {
		a.mcpMgr.Close()
	}
	if a.jobMgr != nil {
		a.jobMgr.Close()
	}
	if a.bus != nil {
		a.bus.Close()
	}
	if a.store != nil {
		return a.store.Close()
	}
	return nil
}

func (a *App) Bus() *event.Bus               { return a.bus }
func (a *App) Cwd() string                   { return a.cwd }
func (a *App) Tracker() *tracker.Service     { return a.track }
func (a *App) Usage() *usage.Service         { return a.usage }
func (a *App) Questions() *questions.Service { return a.questions }

func (a *App) ProfileConfig() config.Profile {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.profile
}
func (a *App) ProfileName() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.profileName
}

func (a *App) ProfileNames() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, 0, len(a.cfg.Profiles))
	for name := range a.cfg.Profiles {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// SetProfile switches the active profile for this workspace and persists it in
// .conclave/config.yaml. It is rejected while any agent or queue is active.
func (a *App) SetProfile(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("profile name is required")
	}
	a.mu.Lock()
	if a.busy || (a.concl != nil && a.concl.Busy()) || (a.queue != nil && a.queue.Running()) {
		a.mu.Unlock()
		return fmt.Errorf("cannot switch profile while an agent, Conclave run or queue is active")
	}
	cfg := a.cfg
	a.mu.Unlock()
	if _, err := cfg.Profile(name); err != nil {
		return err
	}
	if err := config.SetWorkspaceProfile(a.cwd, name); err != nil {
		return err
	}
	a.mu.Lock()
	previousOverride := a.profileOverride
	a.profileOverride = name
	a.mu.Unlock()
	err := a.reloadConfig()
	a.mu.Lock()
	a.profileOverride = previousOverride
	if err == nil {
		// Profile switching is an explicit model-routing change: reset the
		// Build session model/effort to the selected profile defaults.
		a.session.Model = a.profile.Agent.Model
		a.session.Effort = a.profile.Agent.Effort
	}
	a.mu.Unlock()
	if err != nil {
		return err
	}
	return a.persist(context.Background())
}

func (a *App) BoardRuns(ctx context.Context) ([]store.RunSummary, error) {
	return a.store.BoardRuns(ctx)
}

func (a *App) Sessions(ctx context.Context) ([]SessionInfo, error) {
	list, err := a.store.ListSessions(ctx, 100)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	active := ""
	if a.session != nil {
		active = a.session.ID
	}
	a.mu.Unlock()
	out := make([]SessionInfo, 0, len(list))
	for _, s := range list {
		out = append(out, SessionInfo{ID: s.ID, Title: s.Title, Mode: s.Mode, Model: s.Model, UpdatedAt: s.UpdatedAt, Active: s.ID == active, HasChat: s.HasChat, HasTeam: s.HasTeam})
	}
	return out, nil
}

func (a *App) ActiveSessionID() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.session == nil {
		return ""
	}
	return a.session.ID
}

func (a *App) OpenSession(ctx context.Context, id string) error {
	if id == "" {
		return fmt.Errorf("session id is required")
	}
	return a.OpenConversation(ctx, id, "", false)
}

// OpenConversation selects a conversation without converting its stored mode.
// An empty ID resumes the last conversation of that type, including a draft.
func (a *App) OpenConversation(ctx context.Context, id string, mode domain.Mode, fresh bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.openConversationLocked(ctx, id, mode, fresh)
}

func (a *App) NewTeamDraft(ctx context.Context, source string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if source == "" || source != a.session.ID || a.session.Mode != domain.ModeBuild || len(a.session.Messages) == 0 {
		return fmt.Errorf("reopen the source chat before sending to Team")
	}
	if err := a.openConversationLocked(ctx, "", domain.ModeConclave, true); err != nil {
		return err
	}
	a.session.SourceSessionID = source
	return nil
}

func (a *App) openConversationLocked(ctx context.Context, id string, mode domain.Mode, fresh bool) error {
	if mode == "" && id == "" {
		mode = a.session.Mode
	}
	if mode != "" && mode != domain.ModeBuild && mode != domain.ModeConclave {
		return fmt.Errorf("unknown conversation type %q", mode)
	}
	if !fresh && (id == "" || id == a.session.ID) && (mode == "" || mode == a.session.Mode) {
		return nil
	}
	if a.busy || (a.concl != nil && a.concl.Busy()) {
		return fmt.Errorf("wait for the agent to finish or pause the team run before switching conversations")
	}
	if a.previous == nil {
		a.previous = make(map[domain.Mode]*domain.Session)
	}
	var sess *domain.Session
	if !fresh {
		for typ, prev := range a.previous {
			if (id == "" && typ == mode) || (id != "" && prev.ID == id && (mode == "" || mode == typ)) {
				id = prev.ID
				if len(prev.Messages)+len(prev.ConclaveMessages) == 0 {
					sess = prev
				}
				break
			}
		}
		if id == "" {
			var err error
			id, err = a.store.LatestConversationID(ctx, a.cwd, mode)
			if err != nil {
				return err
			}
		}
	}
	if sess == nil && id != "" {
		var err error
		sess, err = a.store.LoadSession(ctx, id)
		if err != nil {
			return err
		}
	}
	if sess == nil {
		settings := a.session
		if mode != settings.Mode {
			settings = a.previous[mode]
		}
		sess = a.draftSession(settings)
		sess.Mode = mode
	}
	if sess.Mode == domain.ModePlan {
		sess.Mode = domain.ModeBuild
		sess.PlanOnly = true
	}
	before := len(sess.Messages) + len(sess.ConclaveMessages)
	repairSession(sess)
	changed := len(sess.Messages)+len(sess.ConclaveMessages) != before
	if _, err := a.cfg.ResolveModel(sess.Model); err != nil {
		sess.Model = a.profile.Agent.Model
		changed = true
	}
	if changed && before > 0 {
		if err := a.store.SaveSession(ctx, sess); err != nil {
			return err
		}
	}
	// Legacy sessions can contain both transcripts. A stale URL must never
	// convert a single-transcript session or mutate an unrelated conversation.
	if mode != "" && mode != sess.Mode {
		if (mode == domain.ModeBuild && len(sess.Messages) == 0) || (mode == domain.ModeConclave && len(sess.ConclaveMessages) == 0) {
			return fmt.Errorf("conversation not found in this section")
		}
		sess.Mode = mode
	}
	a.previous[a.session.Mode] = a.session
	delete(a.previous, sess.Mode)
	a.session = sess
	a.conclKey = ""
	a.ensureConclave()
	return nil
}

func (a *App) RenameSession(ctx context.Context, id, title string) error {
	title = strings.TrimSpace(title)
	if title == "" {
		return fmt.Errorf("session title is required")
	}
	if len(title) > 120 {
		title = title[:120]
	}
	a.mu.Lock()
	if a.busy || (a.concl != nil && a.concl.Busy()) {
		a.mu.Unlock()
		return fmt.Errorf("cannot rename a session while an agent or Conclave run is active")
	}
	if a.session != nil && a.session.ID == id {
		a.session.Title = title
		defer a.mu.Unlock()
		// A draft is not written to the store until it has messages.
		return a.persist(ctx)
	}
	a.mu.Unlock()
	sess, err := a.store.LoadSession(ctx, id)
	if err != nil {
		return err
	}
	sess.Title = title
	return a.store.SaveSession(ctx, sess)
}

func (a *App) DeleteSession(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return fmt.Errorf("session id is required")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy || (a.concl != nil && a.concl.Busy()) {
		return fmt.Errorf("cannot delete a session while an agent or Conclave run is active")
	}
	wasActive := a.session != nil && a.session.ID == id
	previous := a.session
	if err := a.store.DeleteSession(ctx, id); err != nil {
		return err
	}
	for mode, prev := range a.previous {
		if prev.ID == id {
			delete(a.previous, mode)
		}
	}
	if !wasActive {
		return nil
	}
	a.session = a.draftSession(previous)
	a.conclKey = ""
	a.ensureConclave()
	// The replacement session is a draft; keep it out of history until it has messages.
	return a.persist(ctx)
}

func repairMessages(msgs []domain.Message) []domain.Message {
	existing := map[string]bool{}
	for _, m := range msgs {
		if m.Role == domain.RoleTool && m.ToolCallID != "" {
			existing[m.ToolCallID] = true
		}
	}
	var missing []domain.Message
	for _, m := range msgs {
		if m.Role != domain.RoleAssistant {
			continue
		}
		for _, tc := range m.ToolCalls {
			if tc.ID != "" && !existing[tc.ID] {
				existing[tc.ID] = true
				missing = append(missing, domain.Message{
					ID: domain.NewID("tool"), Role: domain.RoleTool, ToolCallID: tc.ID, Name: tc.Name,
					Content:   "ERROR: tool execution was interrupted by a server restart. Continue from here; retry the tool if needed.",
					CreatedAt: time.Now(),
				})
			}
		}
	}
	return append(msgs, missing...)
}

func repairSession(sess *domain.Session) {
	if sess == nil {
		return
	}
	sess.Messages = repairMessages(sess.Messages)
	sess.ConclaveMessages = repairMessages(sess.ConclaveMessages)
}

func (a *App) State() State {
	a.mu.Lock()
	sess := cloneSession(a.session)
	cfg := a.cfg
	cwd := a.cwd
	busy := a.busy
	concl := a.concl
	profileName := a.profileName
	a.mu.Unlock()

	// Never call into Conclave while holding App.mu: Conclave callbacks can
	// acquire App.mu (for example Pause -> PauseQueue -> App.Queue).
	if concl != nil && concl.Busy() {
		busy = true
	}
	if concl != nil && sess.Mode == domain.ModeConclave {
		sess.ConclaveMessages = concl.Messages()
	}
	model, err := cfg.ResolveModel(sess.Model)
	info := llm.Model{}
	limit := 0
	if err == nil {
		info = llm.ModelFromRef(sess.Model, model)
		limit = info.Context
	}
	return State{Session: sess, Cwd: cwd, ProfileName: profileName, ContextLimit: limit, Model: info, Busy: busy}
}

func (a *App) Conclave() *conclave.Service {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ensureConclave()
	return a.concl
}

func (a *App) ensureConclave() {
	key := a.session.ID + "|" + a.cwd
	if a.concl != nil && a.conclKey == key {
		return
	}
	a.conclKey = key
	a.concl = conclave.New(conclave.Deps{
		Config: a.cfg, Profile: a.profile, Store: a.store, Bus: a.bus,
		SessionID: a.session.ID, Cwd: a.cwd, Client: a.clientUnlocked, MCP: a.mcpMgr, Jobs: a.jobMgr, Tasks: a.track, Usage: a.usage, Questions: a.questions, StartQueue: func(ctx context.Context) error { return a.Queue().Start(ctx) }, PauseQueue: func() { a.PauseQueue() },
	})
}

func (a *App) clientUnlocked(ref string) (llm.Client, llm.Model, error) {
	a.mu.Lock()
	cfg := a.cfg
	profile := a.profile
	a.mu.Unlock()
	a.clientMu.Lock()
	defer a.clientMu.Unlock()
	m, err := cfg.ResolveModel(ref)
	if err != nil {
		return nil, llm.Model{}, err
	}
	info := llm.ModelFromRef(ref, m)
	if c, ok := a.clients[m.Provider]; ok {
		return c, info, nil
	}
	firstToken, idle := profile.Timeouts.Resolve()
	c := llm.NewOpenAIWithTimeouts(m.ProviderConfig, firstToken, idle)
	a.clients[m.Provider] = c
	return c, info, nil
}

func (a *App) Send(ctx context.Context, text string) error {
	return a.SendTo(ctx, text, "", "")
}

func (a *App) SendTo(ctx context.Context, text, id string, mode domain.Mode) error {
	return a.send(ctx, text, true, id, mode)
}

func (a *App) send(ctx context.Context, text string, appendUser bool, id string, mode domain.Mode) error {
	text = strings.TrimSpace(text)
	if appendUser && text == "" {
		return nil
	}
	a.mu.Lock()
	if (id != "" && a.session.ID != id) || (mode != "" && a.session.Mode != mode) {
		a.mu.Unlock()
		return fmt.Errorf("active conversation changed; reopen your conversation before sending")
	}
	if a.busy {
		a.mu.Unlock()
		return fmt.Errorf("agent is busy")
	}
	if a.session.Mode == domain.ModeConclave {
		if !appendUser {
			a.mu.Unlock()
			return fmt.Errorf("team history regeneration requires an index")
		}
		a.ensureConclave()
		svc := a.concl
		if svc.Busy() {
			a.mu.Unlock()
			return fmt.Errorf("team is busy")
		}
		if a.session.Title == "" || a.session.Title == "New session" {
			a.session.Title = shortTitle(text)
		}
		a.busy = true
		var draft *domain.Session
		if len(a.session.ConclaveMessages) == 0 {
			draft = cloneSession(a.session)
		}
		a.mu.Unlock()
		err := svc.SendWithDraft(ctx, text, draft)
		msgs := svc.Messages()
		a.mu.Lock()
		a.session.ConclaveMessages = msgs
		a.session.UpdatedAt = time.Now()
		a.busy = false
		a.mu.Unlock()
		return err
	}
	a.busy = true
	sess := a.session
	sess.Cancelled = false
	sess.Truncated = false
	if appendUser {
		sess.Messages = append(sess.Messages, domain.Message{
			ID: domain.NewID("msg"), Role: domain.RoleUser, Content: text, CreatedAt: time.Now(),
		})
		if sess.Title == "" || sess.Title == "New session" {
			sess.Title = shortTitle(text)
		}
	}
	history := append([]domain.Message(nil), sess.Messages...)
	mode = sess.Mode
	planOnly := sess.PlanOnly
	modelRef := sess.Model
	effort := sess.Effort
	a.mu.Unlock()
	if appendUser {
		_ = a.store.SaveSession(context.Background(), sess)
	}
	defer func() {
		a.mu.Lock()
		a.busy = false
		a.mu.Unlock()
	}()

	client, model, err := a.clientUnlocked(modelRef)
	if err != nil {
		return err
	}
	var reg *tools.Registry
	agentMode := mode
	extraPrompt := ""
	if planOnly {
		agentMode = domain.ModePlan
		reg = tools.ReadOnly()
		extraPrompt = "Plan-only mode is enabled. Do not modify files or run mutating commands. Produce a concrete plan and create board tasks for follow-up work if useful."
	} else if mode == domain.ModePlan {
		agentMode = domain.ModePlan
		reg = tools.ReadOnly()
	} else {
		reg = tools.Builtins()
		if a.mcpMgr != nil {
			a.mcpMgr.AddTo(reg)
		}
		if a.jobMgr != nil {
			a.jobMgr.AddTo(reg)
		}
	}
	tools.AddWebSearch(reg, a.cfg.Search)
	if a.questions != nil {
		reg.Add(questions.AskTool{Svc: a.questions})
	}
	system := prompt.Build(a.cfg, a.profile, agentMode, a.cwd, extraPrompt)
	rt := agent.New(agent.Config{
		AgentID: "main", SessionID: sess.ID, Model: model, Client: client,
		System: system, Effort: effort, Cwd: a.cwd, Mode: mode, Tools: reg,
		Events:      a.bus,
		Permissions: tools.Env{Cwd: a.cwd, Mode: mode, Permissions: a.cfg.Permissions},
	})
	res, err := rt.Run(ctx, history)
	a.mu.Lock()
	sess.Messages = append(sess.Messages, res.Messages...)
	sess.Usage.Add(res.Usage)
	for _, rec := range res.Records {
		sess.Ledger.Add(rec)
		if a.usage != nil {
			_ = a.usage.Add(context.Background(), usage.Record{
				SessionID: sess.ID, AgentID: rec.AgentID, Provider: rec.Provider, Model: rec.Model,
				Source: "chat", InputTokens: rec.InputTokens, OutputTokens: rec.OutputTokens,
				CachedTokens: rec.CachedTokens, ReasoningTokens: rec.ReasoningTokens,
				Requests: rec.Requests, LastContext: rec.LastContext, ContextWindow: rec.ContextWindow,
			})
		}
	}
	if res.LastPromptTokens > 0 {
		sess.ContextTokens = res.LastPromptTokens
	}
	sess.UpdatedAt = time.Now()
	a.mu.Unlock()
	if errors.Is(err, context.Canceled) {
		sess.Cancelled = true
		if a.questions != nil {
			// Interactive question sets belong to this turn; a cancelled turn leaves nobody to answer them.
			if sets, listErr := a.questions.List(context.Background(), ""); listErr == nil {
				for _, set := range sets {
					if set.SessionID == sess.ID && set.TaskID == "" && set.Status == "pending_answer" {
						_ = a.questions.Delete(context.Background(), set.ID)
					}
				}
			}
		}
	}
	if saveErr := a.store.SaveSession(context.Background(), sess); saveErr != nil && err == nil {
		err = fmt.Errorf("save response: %w", saveErr)
	}
	if err != nil {
		a.bus.Publish(domain.Event{SessionID: sess.ID, Type: "session.error", Text: err.Error(), Time: time.Now()})
		return err
	}
	return nil
}

func (a *App) SetMode(mode domain.Mode) error {
	if mode == domain.ModePlan {
		mode = domain.ModeBuild
	}
	if mode != domain.ModeBuild && mode != domain.ModeConclave {
		return fmt.Errorf("unknown mode %q", mode)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy {
		return fmt.Errorf("cannot switch mode while the agent is running")
	}
	if a.concl != nil && a.concl.Busy() {
		return fmt.Errorf("cannot switch mode while a team run is active")
	}
	a.session.Mode = mode
	if mode == domain.ModeConclave {
		a.ensureConclave()
	}
	return a.persist(context.Background())
}

func (a *App) SetPlanOnly(v bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy {
		return fmt.Errorf("cannot change plan mode while the agent is running")
	}
	if a.session.Mode == domain.ModeConclave {
		return fmt.Errorf("the team coordinator is already read-only")
	}
	a.session.PlanOnly = v
	return a.persist(context.Background())
}

func (a *App) SetModel(ref string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy || (a.concl != nil && a.concl.Busy()) {
		return fmt.Errorf("cannot change model while the agent is running")
	}
	if _, err := a.cfg.ResolveModel(ref); err != nil {
		return err
	}
	a.session.Model = ref
	return a.persist(context.Background())
}

func (a *App) SetEffort(effort string) error {
	switch effort {
	case "low", "medium", "high", "ultra":
	default:
		return fmt.Errorf("effort must be low, medium, high or ultra")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy || (a.concl != nil && a.concl.Busy()) {
		return fmt.Errorf("cannot change effort while the agent is running")
	}
	a.session.Effort = effort
	return a.persist(context.Background())
}

func (a *App) Chdir(path string) error {
	path = expandHome(path)
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("%s is not a directory", abs)
	}
	cfg, err := config.Load(abs)
	if err != nil {
		return err
	}
	profileName := cfg.WorkspaceProfile
	if profileName == "" {
		profileName = cfg.DefaultProfile
	}
	profile, err := cfg.Profile(profileName)
	if err != nil {
		return err
	}
	newMCP := mcp.Connect(context.Background(), cfg.MCP)
	newTracker, err := tracker.New(a.store.DB(), abs)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.mcpMgr != nil {
		a.mcpMgr.Close()
	}
	a.mcpMgr = newMCP
	a.cfg = cfg
	a.profile = profile
	a.profileName = profileName
	a.profileOverride = ""
	a.cwd = abs
	a.previous = nil
	a.track = newTracker
	a.conclKey = ""
	a.session.Cwd = abs
	a.clients = map[string]llm.Client{}
	if _, err := a.cfg.ResolveModel(a.session.Model); err != nil {
		a.session.Model = profile.Agent.Model
	}
	a.ensureConclave()
	return a.persist(context.Background())
}

func (a *App) NewSession() error {
	return a.newSession(false)
}

// NewConversation clears history while retaining the user's model and permissions.
func (a *App) NewConversation() error {
	return a.newSession(true)
}

func (a *App) newSession(keepSettings bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy || (a.concl != nil && a.concl.Busy()) {
		return fmt.Errorf("cannot start a new session while the agent is running")
	}
	// Pressing "New chat" on an unsaved, empty draft keeps that same draft.
	if keepSettings && a.session != nil && len(a.session.Messages) == 0 && len(a.session.ConclaveMessages) == 0 {
		if _, err := a.store.LoadSession(context.Background(), a.session.ID); err != nil {
			return nil
		}
	}
	previous := a.session
	if !keepSettings {
		previous = nil
	}
	a.session = a.draftSession(previous)
	a.conclKey = ""
	a.ensureConclave()
	// A new chat is a draft: it is persisted on the first message, so repeated
	// "New chat" clicks do not create empty rows in the history.
	return nil
}

// draftSession builds an unsaved chat, optionally retaining the user's model,
// effort, mode and plan toggle from the conversation it replaces.
func (a *App) draftSession(previous *domain.Session) *domain.Session {
	sess := &domain.Session{
		ID: domain.NewID("ses"), Title: "New session", Cwd: a.cwd,
		Mode: domain.ModeBuild, Model: a.profile.Agent.Model, Effort: a.profile.Agent.Effort,
		PlanOnly: false, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	if previous != nil {
		sess.Mode = previous.Mode
		sess.PlanOnly = previous.PlanOnly
		if _, err := a.cfg.ResolveModel(previous.Model); err == nil {
			sess.Model = previous.Model
			sess.Effort = previous.Effort
		}
	}
	return sess
}

// persist saves the active session only once it has content.
func (a *App) persist(ctx context.Context) error {
	if a.session == nil {
		return nil
	}
	if a.concl != nil && a.conclKey == a.session.ID+"|"+a.cwd {
		a.session.ConclaveMessages = a.concl.Messages()
	}
	if len(a.session.Messages) == 0 && len(a.session.ConclaveMessages) == 0 {
		return nil
	}
	return a.store.SaveSession(ctx, a.session)
}

func (a *App) Revert(ctx context.Context, keep int) error {
	a.mu.Lock()
	if a.busy {
		a.mu.Unlock()
		return fmt.Errorf("cannot revert while the agent is running")
	}
	if a.session.Mode == domain.ModeConclave {
		concl := a.concl
		a.mu.Unlock()
		if concl == nil || concl.Busy() {
			return fmt.Errorf("cannot revert while Conclave is running")
		}
		return concl.Revert(keep)
	}
	defer a.mu.Unlock()
	if keep < 0 {
		keep = 0
	}
	if keep > len(a.session.Messages) {
		keep = len(a.session.Messages)
	}
	a.session.Messages = append([]domain.Message(nil), a.session.Messages[:keep]...)
	a.conclKey = ""
	a.ensureConclave()
	if len(a.session.Messages) == 0 && len(a.session.ConclaveMessages) == 0 {
		// Reverting the first prompt leaves an unsaved draft again.
		a.session.Title = "New session"
		a.session.Truncated = false
		a.session.Cancelled = false
		a.session.Usage = domain.Usage{}
		a.session.Ledger = domain.UsageLedger{}
		a.session.ContextTokens = 0
		a.session.UpdatedAt = time.Now()
		return a.store.DeleteSession(ctx, a.session.ID)
	}
	a.session.Truncated = true
	a.session.UpdatedAt = time.Now()
	return a.store.SaveSession(ctx, a.session)
}

func (a *App) Fork(ctx context.Context, keep int) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy || (a.concl != nil && a.concl.Busy()) {
		return fmt.Errorf("cannot fork while an agent is running")
	}
	if keep < 0 {
		keep = 0
	}
	now := time.Now()
	fork := &domain.Session{
		ID: domain.NewID("ses"), Title: "Fork · " + a.session.Title, Cwd: a.session.Cwd,
		Mode: a.session.Mode, Model: a.session.Model, Effort: a.session.Effort, PlanOnly: a.session.PlanOnly,
		Truncated: true,
		CreatedAt: now, UpdatedAt: now,
	}
	if a.session.Mode == domain.ModeConclave {
		a.session.ConclaveMessages = a.concl.Messages()
		if keep > len(a.session.ConclaveMessages) {
			keep = len(a.session.ConclaveMessages)
		}
		fork.ConclaveMessages = append([]domain.Message(nil), a.session.ConclaveMessages[:keep]...)
	} else {
		if keep > len(a.session.Messages) {
			keep = len(a.session.Messages)
		}
		fork.Messages = append([]domain.Message(nil), a.session.Messages[:keep]...)
	}
	if err := a.store.SaveSession(ctx, fork); err != nil {
		return err
	}
	a.session = fork
	a.conclKey = ""
	a.ensureConclave()
	return nil
}

func (a *App) Continue(ctx context.Context) error {
	return a.Send(ctx, "Continue from where you left off. Do not restart or repeat completed work. Inspect current progress and proceed with the remaining work.")
}

func (a *App) Regenerate(ctx context.Context) error {
	return a.RegenerateAt(ctx, -1)
}

func (a *App) RegenerateAt(ctx context.Context, index int) error {
	a.mu.Lock()
	if a.busy {
		a.mu.Unlock()
		return fmt.Errorf("agent is busy")
	}
	if a.session.Mode == domain.ModeConclave {
		a.mu.Unlock()
		return a.Conclave().RegenerateAt(ctx, index)
	}
	msgs := a.session.Messages
	if index < 0 {
		// Retry the current turn. If the assistant response was lost in a
		// crash, keep the user message and run the model again from there.
		lastUser := -1
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == domain.RoleUser {
				lastUser = i
				break
			}
		}
		if lastUser >= 0 {
			for i := len(msgs) - 1; i > lastUser; i-- {
				if msgs[i].Role == domain.RoleAssistant {
					index = i
					break
				}
			}
			if index < 0 {
				index = len(msgs)
			}
		} else {
			for i := len(msgs) - 1; i >= 0; i-- {
				if msgs[i].Role == domain.RoleAssistant {
					index = i
					break
				}
			}
		}
	}
	if index < 0 || index > len(msgs) || (index < len(msgs) && msgs[index].Role != domain.RoleAssistant) {
		a.mu.Unlock()
		return fmt.Errorf("no assistant message to regenerate")
	}
	a.session.Messages = append([]domain.Message(nil), msgs[:index]...)
	a.session.UpdatedAt = time.Now()
	_ = a.store.SaveSession(ctx, a.session)
	a.mu.Unlock()
	return a.send(ctx, "", false, "", "")
}

func (a *App) Compact(ctx context.Context) error {
	a.mu.Lock()
	if a.busy || (a.concl != nil && a.concl.Busy()) {
		a.mu.Unlock()
		return fmt.Errorf("cannot compact while the agent or Conclave run is active")
	}
	if a.session.Mode == domain.ModeConclave {
		a.mu.Unlock()
		return fmt.Errorf("Conclave history is managed by the team session")
	}
	if len(a.session.Messages) < 4 {
		a.mu.Unlock()
		return fmt.Errorf("not enough conversation to compact (need at least 4 messages)")
	}
	modelRef := a.session.Model
	history := append([]domain.Message(nil), a.session.Messages...)
	sess := a.session
	a.busy = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.busy = false
		a.mu.Unlock()
	}()
	client, model, err := a.clientUnlocked(modelRef)
	if err != nil {
		return err
	}
	system := "Summarize the conversation for a coding agent. Preserve decisions, file paths, constraints, unfinished work and errors. Be compact but complete."
	msgs := []domain.Message{{Role: domain.RoleSystem, Content: system}, {Role: domain.RoleUser, Content: transcript(history)}}
	res, err := llm.Collect(ctx, client, model, llm.Request{Messages: msgs, Effort: "low"})
	if err != nil {
		return err
	}
	summary := domain.Message{
		ID: domain.NewID("msg"), Role: domain.RoleAssistant, CreatedAt: time.Now(),
		Content: "Conversation summary:\n\n" + res.Content,
	}
	a.mu.Lock()
	sess.Messages = []domain.Message{summary}
	sess.Usage.Add(res.Usage)
	sess.Ledger.Add(domain.UsageRecord{
		Provider: model.Provider, Model: model.ID, AgentID: "compact",
		InputTokens: res.Usage.PromptTokens, OutputTokens: res.Usage.CompletionTokens,
		CachedTokens: res.Usage.CachedTokens, ReasoningTokens: res.Usage.ReasoningTokens,
		Requests: res.Usage.Requests, LastContext: res.Usage.PromptTokens, ContextWindow: model.Context,
	})
	if a.usage != nil {
		_ = a.usage.Add(context.Background(), usage.Record{
			SessionID: sess.ID, AgentID: "compact", Provider: model.Provider, Model: model.ID, Source: "compact",
			InputTokens: res.Usage.PromptTokens, OutputTokens: res.Usage.CompletionTokens,
			CachedTokens: res.Usage.CachedTokens, ReasoningTokens: res.Usage.ReasoningTokens,
			Requests: res.Usage.Requests, LastContext: res.Usage.PromptTokens, ContextWindow: model.Context,
		})
	}
	// The meter reflects the new history size, not the size of the
	// summarisation prompt (or the model's hidden reasoning tokens).
	contextTokens := len([]rune(summary.Content)) / 4
	if contextTokens < 1 {
		contextTokens = 1
	}
	sess.ContextTokens = contextTokens
	a.mu.Unlock()
	return a.store.SaveSession(context.Background(), sess)
}

func (a *App) Queue() *board.Runner {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.queue == nil {
		a.queue = board.New(board.Deps{
			Config: a.cfg, Profile: a.profile, Tracker: a.track, Bus: a.bus,
			Cwd: a.cwd, Client: a.clientUnlocked, Usage: a.usage, Questions: a.questions, MCP: a.mcpMgr,
		})
	}
	return a.queue
}

func (a *App) StartQueue(ctx context.Context) error {
	return a.Queue().Start(ctx)
}

func (a *App) PauseQueue() {
	a.Queue().Pause()
}

func (a *App) ReloadConfig() error {
	a.mu.Lock()
	busy := a.busy || (a.concl != nil && a.concl.Busy()) || (a.queue != nil && a.queue.Running())
	a.mu.Unlock()
	if busy {
		return fmt.Errorf("cannot reload config while an agent, Conclave run or queue is active")
	}
	return a.reloadConfig()
}

func (a *App) Providers() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, 0, len(a.cfg.Providers))
	for name := range a.cfg.Providers {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func (a *App) ProviderModels(provider string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.cfg.Providers[provider]
	if !ok {
		return nil
	}
	out := make([]string, 0, len(p.Models))
	for id := range p.Models {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (a *App) FetchModels(ctx context.Context, provider string) ([]llm.RemoteModel, error) {
	a.mu.Lock()
	p, ok := a.cfg.Providers[provider]
	if !ok {
		a.mu.Unlock()
		return nil, fmt.Errorf("provider %q not found", provider)
	}
	a.mu.Unlock()
	return llm.ListModels(ctx, p)
}

func (a *App) AddProvider(name, baseURL, apiKey string) error {
	name = strings.TrimSpace(strings.ToLower(name))
	baseURL = strings.TrimSpace(baseURL)
	if name == "" {
		return fmt.Errorf("provider name is required")
	}
	if baseURL == "" {
		return fmt.Errorf("base URL is required")
	}
	a.mu.Lock()
	if a.busy || (a.concl != nil && a.concl.Busy()) || (a.queue != nil && a.queue.Running()) {
		a.mu.Unlock()
		return fmt.Errorf("cannot change providers while an agent or Conclave run is active")
	}
	a.mu.Unlock()
	if err := config.UpsertGlobalProvider(name, config.Provider{
		BaseURL: baseURL, APIKey: strings.TrimSpace(apiKey), MaxParallel: 8,
	}); err != nil {
		return err
	}
	return a.reloadConfig()
}

func (a *App) EnsureModel(provider, id string, contextWindow, maxOutput int) error {
	a.mu.Lock()
	if a.busy || (a.concl != nil && a.concl.Busy()) || (a.queue != nil && a.queue.Running()) {
		a.mu.Unlock()
		return fmt.Errorf("cannot add a model while an agent or Conclave run is active")
	}
	if _, err := a.cfg.ResolveModel(provider + "/" + id); err == nil {
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()
	if contextWindow <= 0 {
		contextWindow = 128000
	}
	if maxOutput <= 0 {
		maxOutput = 8192
	}
	m := config.Model{
		Context: contextWindow, MaxOutput: maxOutput,
		Capabilities: config.Capabilities{Tools: true},
	}
	if err := config.UpsertGlobalModel(provider, id, m); err != nil {
		return err
	}
	return a.reloadConfig()
}

func (a *App) reloadConfig() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	cfg, err := config.Load(a.cwd)
	if err != nil {
		return err
	}
	profileName := a.profileOverride
	if profileName == "" {
		profileName = cfg.WorkspaceProfile
	}
	if profileName == "" {
		profileName = cfg.DefaultProfile
	}
	profile, err := cfg.Profile(profileName)
	if err != nil && a.profileOverride == "" && cfg.WorkspaceProfile != "" {
		profileName = cfg.DefaultProfile
		profile, err = cfg.Profile(profileName)
	}
	if err != nil {
		return err
	}
	if a.mcpMgr != nil {
		a.mcpMgr.Close()
	}
	a.mcpMgr = mcp.Connect(context.Background(), cfg.MCP)
	a.cfg = cfg
	a.profile = profile
	a.profileName = profileName
	a.clients = map[string]llm.Client{}
	a.conclKey = ""
	a.queue = nil
	if _, err := a.cfg.ResolveModel(a.session.Model); err != nil {
		a.session.Model = profile.Agent.Model
	}
	if a.session.Mode == domain.ModeConclave {
		a.ensureConclave()
	}
	return a.persist(context.Background())
}

func (a *App) Models() []string {
	var out []string
	for pname, p := range a.cfg.Providers {
		for m := range p.Models {
			out = append(out, pname+"/"+m)
		}
	}
	return out
}

func (a *App) ModelInfo() llm.Model {
	st := a.State()
	return st.Model
}

func transcript(msgs []domain.Message) string {
	var b strings.Builder
	for _, m := range msgs {
		fmt.Fprintf(&b, "%s: %s\n", m.Role, m.Content)
		for _, tc := range m.ToolCalls {
			fmt.Fprintf(&b, "  tool %s(%s)\n", tc.Name, tc.Arguments)
		}
	}
	return b.String()
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(path[1:], "/"), `\`))
	}
	return path
}

func shortTitle(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return s
}

func cloneSession(s *domain.Session) *domain.Session {
	if s == nil {
		return nil
	}
	b, _ := json.Marshal(s)
	var out domain.Session
	_ = json.Unmarshal(b, &out)
	return &out
}
