package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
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
	a.queue = board.New(board.Deps{Config: cfg, Profile: profile, ProfileName: profileName, Tracker: tr, Bus: bus, Cwd: abs, Client: a.clientUnlocked, Usage: usg, Questions: qsvc, DisableContextBudget: !profile.Runtime.ContextBudgetEnabled()})
	if sess == nil {
		sess = &domain.Session{
			ID: domain.NewID("ses"), Title: "New session", Cwd: abs,
			Mode: domain.ModeBuild, Model: profile.Agent.Model, Effort: profile.Agent.Effort,
			CreatedAt: time.Now(), UpdatedAt: time.Now(),
		}
	}
	original := *sess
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
	if original.Mode != sess.Mode || original.Model != sess.Model || original.Effort != sess.Effort ||
		len(original.Messages) != len(sess.Messages) || len(original.ConclaveMessages) != len(sess.ConclaveMessages) {
		if err := a.persist(ctx); err != nil {
			st.Close()
			return nil, err
		}
	}
	a.ensureConclave()
	linked := tr.Binding().Status == tracker.BindingLinked
	if linked {
		_ = tr.RefreshAllDependencyBlockers(context.Background())
		recovered, err := tr.RecoverInterrupted(ctx, "server restarted while the task was running")
		if err != nil {
			st.Close()
			return nil, fmt.Errorf("recover interrupted tasks: %w", err)
		}
		if recovered > 0 {
			bus.Publish(domain.Event{Time: time.Now(), Type: "board.changed", Text: fmt.Sprintf("recovered %d interrupted task(s)", recovered)})
		}
		if recovered > 0 || tr.QueueRunning(ctx) {
			_ = a.StartQueue(context.Background())
		}
	} else {
		// A moved/copied workspace must not resume old queues or runs until the
		// user explicitly confirms which local project belongs here.
		tr.SetQueueRunning(ctx, false)
	}
	if a.concl != nil {
		state := a.concl.Reconcile(ctx)
		if state.Code == "restart" && linked {
			if err := a.concl.Resume(ctx); err != nil && !errors.Is(err, domain.ErrAlreadyRunning) {
				bus.Publish(domain.Event{Time: time.Now(), Type: "run.error", Text: "cannot resume after restart: " + err.Error()})
			}
		}
	}
	questionsCh, unsubQuestions := bus.Subscribe()
	go func() {
		defer unsubQuestions()
		for ev := range questionsCh {
			if ev.Type != "question.answered" && ev.Type != "question.deleted" {
				continue
			}
			if a.Tracker().Binding().Status != tracker.BindingLinked {
				continue
			}
			if svc := a.Conclave(); svc != nil {
				_ = svc.Wake(context.Background())
			}
		}
	}()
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

// Run returns a saved Team run regardless of the currently active conversation.
func (a *App) Run(ctx context.Context, id string) (*domain.Run, error) {
	return a.store.LoadRun(ctx, id)
}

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

// BindProject explicitly links a moved workspace to an existing local tracker
// project (or creates a new local project when create is true). Existing IDs
// and task ownership are kept unchanged, and no queue is started implicitly.
func (a *App) BindProject(ctx context.Context, projectID string, create bool) error {
	a.mu.Lock()
	if a.busy || (a.concl != nil && a.concl.Busy()) || (a.queue != nil && a.queue.Running()) {
		a.mu.Unlock()
		return fmt.Errorf("cannot change project binding while an agent, Conclave run or queue is active")
	}
	tr := a.track
	a.mu.Unlock()
	if tr == nil {
		return fmt.Errorf("task tracker unavailable")
	}
	var err error
	if create {
		_, err = tr.CreateProject(ctx)
	} else {
		_, err = tr.BindProject(ctx, projectID)
	}
	if err != nil {
		return err
	}
	_ = tr.RefreshAllDependencyBlockers(ctx)
	recovered, err := tr.RecoverInterrupted(ctx, "project linked after workspace move")
	if err != nil {
		return fmt.Errorf("recover interrupted tasks: %w", err)
	}
	if recovered > 0 {
		a.bus.Publish(domain.Event{Time: time.Now(), Type: "board.changed", Text: fmt.Sprintf("recovered %d interrupted task(s)", recovered)})
	}
	a.bus.Publish(domain.Event{Time: time.Now(), Type: "board.changed", Text: "project data linked; review the board before starting work"})
	return nil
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

func (a *App) SessionTitles(ctx context.Context) (map[string]string, error) {
	return a.store.SessionTitles(ctx)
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
	if chars := []rune(title); len(chars) > 120 {
		title = string(chars[:120])
	}
	a.mu.Lock()
	if a.busy || (a.concl != nil && a.concl.Busy()) {
		a.mu.Unlock()
		return fmt.Errorf("cannot rename a session while an agent or Conclave run is active")
	}
	defer a.mu.Unlock()
	if a.session != nil && a.session.ID == id {
		previous := a.session.Title
		a.session.Title = title
		// A draft is not written to the store until it has messages.
		if err := a.persist(ctx); err != nil {
			a.session.Title = previous
			return err
		}
		return nil
	}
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
		Config: a.cfg, Profile: a.profile, ProfileName: a.profileName, Store: a.store, Bus: a.bus,
		SessionID: a.session.ID, Cwd: a.cwd, Client: a.clientUnlocked, MCP: a.mcpMgr, Jobs: a.jobMgr, Tasks: a.track, Usage: a.usage, Questions: a.questions, StartQueue: func(ctx context.Context) error { return a.Queue().Start(ctx) }, PauseQueue: func() { a.PauseQueue() }, QueueStatus: a.queueState, HoldDispatch: func() func() { return a.Queue().HoldDispatch() },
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
	var c llm.Client
	if strings.EqualFold(strings.TrimSpace(m.ProviderConfig.Auth), "chatgpt") {
		c = llm.NewChatGPT(m.ProviderConfig.BaseURL, firstToken, idle)
	} else {
		c = llm.NewOpenAIWithTimeouts(m.ProviderConfig, firstToken, idle)
	}
	a.clients[m.Provider] = c
	return c, info, nil
}

func (a *App) Send(ctx context.Context, text string) error {
	return a.SendTo(ctx, text, "", "")
}

func (a *App) SendTo(ctx context.Context, text, id string, mode domain.Mode) error {
	return a.send(ctx, text, ConversationRef{ID: id, Mode: mode}, nil)
}

// ConversationRef guards actions issued from a tab that may no longer own
// the active conversation. An empty reference targets the current one.
type ConversationRef struct {
	ID             string
	Mode           domain.Mode
	PlanOnly       *bool
	LastMessage    *string
	SessionVersion string
}

func (ref ConversationRef) Check(s *domain.Session) error {
	if (ref.ID != "" && s.ID != ref.ID) || (ref.Mode != "" && s.Mode != ref.Mode) {
		return fmt.Errorf("active conversation changed; reopen your conversation before continuing")
	}
	if ref.SessionVersion != "" {
		current := s.UpdatedAt.UTC().Format(time.RFC3339Nano)
		if current != ref.SessionVersion {
			return fmt.Errorf("conversation was updated elsewhere; refresh before continuing")
		}
	}
	if ref.PlanOnly != nil && s.PlanOnly != *ref.PlanOnly {
		return fmt.Errorf("Plan/Act setting changed; check the current mode before continuing")
	}
	if ref.LastMessage != nil && s.Mode == domain.ModeBuild {
		last := ""
		if n := len(s.Messages); n != 0 {
			last = s.Messages[n-1].ID
		}
		if last != *ref.LastMessage {
			return fmt.Errorf("conversation was updated elsewhere; reload before continuing")
		}
	}
	return nil
}

func (a *App) CheckConversation(ref ConversationRef) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return ref.Check(a.session)
}

func (a *App) SendFor(ctx context.Context, text string, ref ConversationRef) error {
	return a.send(ctx, text, ref, nil)
}

func (a *App) send(ctx context.Context, text string, ref ConversationRef, retry *int) error {
	text = strings.TrimSpace(text)
	if retry == nil && text == "" {
		return nil
	}
	a.mu.Lock()
	if err := ref.Check(a.session); err != nil {
		a.mu.Unlock()
		return err
	}
	if a.busy {
		a.mu.Unlock()
		return fmt.Errorf("agent is busy")
	}
	if a.session.Mode == domain.ModeConclave {
		a.ensureConclave()
		svc := a.concl
		if svc.Busy() {
			a.mu.Unlock()
			return fmt.Errorf("team is busy")
		}
		if retry == nil && (a.session.Title == "" || a.session.Title == "New session") {
			a.session.Title = shortTitle(text)
		}
		a.busy = true
		var draft *domain.Session
		if len(a.session.ConclaveMessages) == 0 {
			draft = cloneSession(a.session)
		}
		a.mu.Unlock()
		var err error
		if retry != nil {
			err = svc.RegenerateAt(ctx, *retry)
		} else {
			err = svc.SendWithDraft(ctx, text, draft)
		}
		msgs := svc.Messages()
		a.mu.Lock()
		a.session.ConclaveMessages = msgs
		a.session.UpdatedAt = time.Now()
		a.busy = false
		a.mu.Unlock()
		return err
	}
	// Regeneration is speculative. Keep the saved answer until a complete
	// replacement is available, even if the request is cancelled midway.
	sess := cloneSession(a.session)
	replacing := false
	if retry != nil {
		keep, err := retryPrefix(sess.Messages, *retry)
		if err != nil {
			a.mu.Unlock()
			return err
		}
		replacing = keep < len(sess.Messages)
		sess.Messages = sess.Messages[:keep]
	}
	sess.Cancelled = false
	sess.Truncated = false
	if retry == nil {
		sess.Messages = append(sess.Messages, domain.Message{
			ID: domain.NewID("msg"), Role: domain.RoleUser, Content: text, CreatedAt: time.Now(),
		})
		if sess.Title == "" || sess.Title == "New session" {
			sess.Title = shortTitle(text)
		}
	}
	sess.UpdatedAt = time.Now()
	a.busy = true
	if !replacing {
		a.session = cloneSession(sess)
	}
	mode := sess.Mode
	planOnly := sess.PlanOnly
	modelRef := sess.Model
	effort := sess.Effort
	profileName := a.profileName
	profileVersion := config.ProfileVersion(a.profile)
	disableContextBudget := !a.profile.Runtime.ContextBudgetEnabled()
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.busy = false
		a.mu.Unlock()
	}()

	if !replacing {
		if err := a.store.SaveSession(context.Background(), sess); err != nil {
			return fmt.Errorf("prompt not saved; fix storage and retry before leaving this chat: %w", err)
		}
	}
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
	cfg := agent.Config{
		AgentID: "main", SessionID: sess.ID, Pool: "chat", ProfileName: profileName, ProfileVersion: profileVersion,
		Model: model, Client: client,
		System: system, Effort: effort, Cwd: a.cwd, Mode: agentMode, Tools: reg,
		DisableContextBudget: disableContextBudget,
		Events:               a.bus,
		Permissions:          tools.Env{Cwd: a.cwd, Mode: agentMode, Permissions: a.cfg.Permissions},
	}
	if !replacing {
		// Commit complete tool batches, never individual deltas or half a
		// call/result pair. A restart can then resume after completed work.
		cfg.AfterTools = func(added []domain.Message) error {
			checkpoint := *sess
			checkpoint.Messages = append(slices.Clip(sess.Messages), added...)
			checkpoint.UpdatedAt = time.Now()
			if err := a.store.SaveSession(context.Background(), &checkpoint); err != nil {
				return fmt.Errorf("save tool results: %w", err)
			}
			a.mu.Lock()
			a.session = cloneSession(&checkpoint)
			a.mu.Unlock()
			return nil
		}
	}
	rt := agent.New(cfg)
	res, err := rt.Run(ctx, sess.Messages)
	a.recordMetricSpans(res.Spans)
	if err == nil && (len(res.Messages) == 0 || strings.TrimSpace(res.Messages[len(res.Messages)-1].Content) == "") {
		err = fmt.Errorf("model returned an empty answer")
	}
	if replacing && err != nil {
		a.mu.Lock()
		sess = cloneSession(a.session)
		a.mu.Unlock()
	} else {
		sess.Messages = append(sess.Messages, res.Messages...)
		sess.Cancelled = errors.Is(err, context.Canceled)
	}
	sess.Usage.Add(res.Usage)
	if res.LastPromptTokens > 0 {
		sess.ContextTokens = res.LastPromptTokens
	}
	sess.UpdatedAt = time.Now()
	if errors.Is(err, context.Canceled) {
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
	saveErr := a.saveChatResult(sess, "chat", res.Records)
	if saveErr == nil || !replacing {
		a.mu.Lock()
		a.session = sess
		a.mu.Unlock()
	}
	if saveErr != nil {
		err = errors.Join(err, fmt.Errorf("save response: %w", saveErr))
	}
	if err != nil {
		a.bus.Publish(domain.Event{SessionID: sess.ID, Type: "session.error", Text: err.Error(), Time: time.Now()})
		return err
	}
	return nil
}

// Persist the transcript, its ledger and the usage report together, even
// when the request context was cancelled after receiving a partial answer.
func (a *App) saveChatResult(sess *domain.Session, source string, records []domain.UsageRecord) error {
	ctx := context.Background()
	for _, rec := range records {
		sess.Ledger.Add(rec)
	}
	if len(records) == 0 || a.usage == nil {
		return a.store.SaveSession(ctx, sess)
	}
	tx, err := a.store.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := a.store.SaveSessionTx(ctx, tx, sess); err != nil {
		return err
	}
	for _, rec := range records {
		if err := a.usage.AddTx(ctx, tx, usage.Record{
			RunID: rec.RunID, Pool: rec.Pool, SessionID: sess.ID, TaskID: rec.TaskID, AttemptID: rec.AttemptID, AgentID: rec.AgentID,
			Provider: rec.Provider, Model: rec.Model, Source: source,
			Step: rec.Step, RequestID: rec.RequestID, Effort: rec.Effort, Profile: rec.Profile, ProfileVersion: rec.ProfileVersion,
			StartedAt: rec.StartedAt, DurationMS: rec.DurationMS, SlotWaitMS: rec.SlotWaitMS, FirstTokenMS: rec.FirstTokenMS,
			Outcome: rec.Outcome, RetryReason: rec.RetryReason, ParentStep: rec.ParentStep, TransportRetries: rec.TransportRetries,
			InputTokens: rec.InputTokens, OutputTokens: rec.OutputTokens,
			CachedTokens: rec.CachedTokens, ReasoningTokens: rec.ReasoningTokens,
			Requests: rec.Requests, LastContext: rec.LastContext, ContextWindow: rec.ContextWindow,
		}); err != nil {
			return fmt.Errorf("save usage: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return nil
}

func (a *App) recordMetricSpans(spans []domain.MetricSpan) {
	if a.usage == nil || len(spans) == 0 {
		return
	}
	ctx := context.Background()
	for _, sp := range spans {
		if sp.Pool == "" {
			sp.Pool = "chat"
		}
		_ = a.usage.AddSpan(ctx, sp)
	}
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
	return a.SetPlanOnlyFor(v, ConversationRef{})
}

func (a *App) SetPlanOnlyFor(v bool, ref ConversationRef) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := ref.Check(a.session); err != nil {
		return err
	}
	if a.busy {
		return fmt.Errorf("cannot change plan mode while the agent is running")
	}
	if a.session.Mode == domain.ModeConclave {
		return fmt.Errorf("the team coordinator is already read-only")
	}
	old := a.session.PlanOnly
	a.session.PlanOnly = v
	if err := a.persist(context.Background()); err != nil {
		a.session.PlanOnly = old
		return err
	}
	return nil
}

func (a *App) SetModel(ref string) error {
	return a.SetModelFor(ref, ConversationRef{})
}

func (a *App) SetModelFor(ref string, target ConversationRef) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := target.Check(a.session); err != nil {
		return err
	}
	if a.busy || (a.concl != nil && a.concl.Busy()) {
		return fmt.Errorf("cannot change model while the agent is running")
	}
	if _, err := a.cfg.ResolveModel(ref); err != nil {
		return err
	}
	old := a.session.Model
	a.session.Model = ref
	if err := a.persist(context.Background()); err != nil {
		a.session.Model = old
		return err
	}
	return nil
}

func (a *App) SetEffort(effort string) error {
	return a.SetEffortFor(effort, ConversationRef{})
}

func (a *App) SetEffortFor(effort string, target ConversationRef) error {
	switch effort {
	case "low", "medium", "high", "ultra":
	default:
		return fmt.Errorf("effort must be low, medium, high or ultra")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := target.Check(a.session); err != nil {
		return err
	}
	if a.busy || (a.concl != nil && a.concl.Busy()) {
		return fmt.Errorf("cannot change effort while the agent is running")
	}
	old := a.session.Effort
	a.session.Effort = effort
	if err := a.persist(context.Background()); err != nil {
		a.session.Effort = old
		return err
	}
	return nil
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
	a.mu.Lock()
	busy := a.busy || (a.concl != nil && a.concl.Busy()) || (a.queue != nil && a.queue.Running())
	a.mu.Unlock()
	if busy {
		return fmt.Errorf("cannot change workspace while an agent, Conclave run or queue is active")
	}
	newMCP := mcp.Connect(context.Background(), cfg.MCP)
	newTracker, err := tracker.New(a.store.DB(), abs)
	if err != nil {
		newMCP.Close()
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.busy || (a.concl != nil && a.concl.Busy()) || (a.queue != nil && a.queue.Running()) {
		newMCP.Close()
		return fmt.Errorf("cannot change workspace while an agent, Conclave run or queue is active")
	}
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
	a.queue = nil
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
	return a.RevertFor(ctx, keep, ConversationRef{})
}

func (a *App) RevertFor(ctx context.Context, keep int, ref ConversationRef) error {
	a.mu.Lock()
	if err := ref.Check(a.session); err != nil {
		a.mu.Unlock()
		return err
	}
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
	if keep < 0 || keep > len(a.session.Messages) {
		return fmt.Errorf("invalid message index")
	}
	next := *a.session
	next.Messages = slices.Clone(next.Messages[:keep])
	next.Cancelled = false
	next.ContextTokens = 0
	next.UpdatedAt = time.Now()
	if len(next.Messages) == 0 && len(next.ConclaveMessages) == 0 {
		// Reverting the first prompt leaves an unsaved draft again.
		next.Title = "New session"
		next.Truncated = false
		next.Usage = domain.Usage{}
		next.Ledger = domain.UsageLedger{}
		if err := a.store.DeleteSession(ctx, next.ID); err != nil {
			return err
		}
	} else {
		next.Truncated = true
		if err := a.store.SaveSession(ctx, &next); err != nil {
			return err
		}
	}
	a.session = &next
	return nil
}

func (a *App) Fork(ctx context.Context, keep int) error {
	return a.ForkFor(ctx, keep, ConversationRef{})
}

func (a *App) ForkFor(ctx context.Context, keep int, ref ConversationRef) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := ref.Check(a.session); err != nil {
		return err
	}
	if a.busy || (a.concl != nil && a.concl.Busy()) {
		return fmt.Errorf("cannot fork while an agent is running")
	}
	if keep <= 0 {
		return fmt.Errorf("select a message to fork")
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
			return fmt.Errorf("invalid message index")
		}
		// If a visible answer also called tools, include their paired results.
		for keep < len(a.session.Messages) && a.session.Messages[keep].Role == domain.RoleTool {
			keep++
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
	return a.ContinueFor(ctx, ConversationRef{})
}

func (a *App) ContinueFor(ctx context.Context, ref ConversationRef) error {
	return a.send(ctx, "Continue from where you left off. Do not restart or repeat completed work. Inspect current progress and proceed with the remaining work.", ref, nil)
}

func (a *App) Regenerate(ctx context.Context) error {
	return a.RegenerateAt(ctx, -1)
}

func (a *App) RegenerateAt(ctx context.Context, index int) error {
	return a.RegenerateFor(ctx, index, ConversationRef{})
}

func (a *App) RegenerateFor(ctx context.Context, index int, ref ConversationRef) error {
	return a.send(ctx, "", ref, &index)
}

func retryPrefix(msgs []domain.Message, index int) (int, error) {
	if index < 0 {
		// A completed tool batch must not be executed again on retry.
		index = len(msgs)
		if index > 0 && msgs[index-1].Role == domain.RoleAssistant {
			index--
		}
	}
	if index <= 0 || index > len(msgs) || (index < len(msgs) && (msgs[index].Role != domain.RoleAssistant || len(msgs[index].ToolCalls) != 0)) {
		return 0, fmt.Errorf("no assistant message to regenerate")
	}
	return index, nil
}

func (a *App) Compact(ctx context.Context) error {
	return a.CompactFor(ctx, ConversationRef{})
}

func (a *App) CompactFor(ctx context.Context, ref ConversationRef) error {
	a.mu.Lock()
	if err := ref.Check(a.session); err != nil {
		a.mu.Unlock()
		return err
	}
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
	sess := cloneSession(a.session)
	history := sess.Messages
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
	if strings.TrimSpace(res.Content) == "" {
		return fmt.Errorf("empty summary; conversation left unchanged")
	}
	summary := domain.Message{
		ID: domain.NewID("msg"), Role: domain.RoleAssistant, CreatedAt: time.Now(),
		Content: "Conversation summary:\n\n" + res.Content,
	}
	sess.Messages = []domain.Message{summary}
	sess.UpdatedAt = time.Now()
	sess.Truncated, sess.Cancelled = false, false
	sess.Usage.Add(res.Usage)
	record := domain.UsageRecord{
		Provider: model.Provider, Model: model.ID, AgentID: "compact",
		InputTokens: res.Usage.PromptTokens, OutputTokens: res.Usage.CompletionTokens,
		CachedTokens: res.Usage.CachedTokens, ReasoningTokens: res.Usage.ReasoningTokens,
		Requests: res.Usage.Requests, LastContext: res.Usage.PromptTokens, ContextWindow: model.Context,
	}
	// The meter reflects the new history size, not the size of the
	// summarisation prompt (or the model's hidden reasoning tokens).
	contextTokens := len([]rune(summary.Content)) / 4
	if contextTokens < 1 {
		contextTokens = 1
	}
	sess.ContextTokens = contextTokens
	if err := a.saveChatResult(sess, "compact", []domain.UsageRecord{record}); err != nil {
		return err
	}
	a.mu.Lock()
	a.session = sess
	a.mu.Unlock()
	return nil
}

func (a *App) Queue() *board.Runner {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.queue == nil {
		a.queue = board.New(board.Deps{
			Config: a.cfg, Profile: a.profile, ProfileName: a.profileName, Tracker: a.track, Bus: a.bus,
			Cwd: a.cwd, Client: a.clientUnlocked, Usage: a.usage, Questions: a.questions, MCP: a.mcpMgr,
			DisableContextBudget: !a.profile.Runtime.ContextBudgetEnabled(),
		})
	}
	return a.queue
}

func (a *App) StartQueue(ctx context.Context) error {
	err := a.Queue().Start(ctx)
	if errors.Is(err, domain.ErrAlreadyRunning) {
		return nil
	}
	return err
}

func (a *App) queueState() conclave.QueueState {
	a.mu.Lock()
	q := a.queue
	a.mu.Unlock()
	if q == nil {
		return conclave.QueueState{}
	}
	st := q.Status()
	return conclave.QueueState{
		Running: st.Running, Active: st.Active,
		Workers: maps.Clone(st.Workers), Providers: maps.Clone(st.Providers),
		Waiting: st.Waiting, LastError: st.LastError, Since: st.Since,
	}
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
	out := *s
	out.Messages = cloneMessages(s.Messages)
	out.ConclaveMessages = cloneMessages(s.ConclaveMessages)
	out.Ledger.ByModel = maps.Clone(s.Ledger.ByModel)
	out.Ledger.ByAgent = maps.Clone(s.Ledger.ByAgent)
	return &out
}

func cloneMessages(messages []domain.Message) []domain.Message {
	out := slices.Clone(messages)
	for i := range out {
		out[i].ToolCalls = slices.Clone(out[i].ToolCalls)
	}
	return out
}
