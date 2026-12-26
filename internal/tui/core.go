package tui

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"github.com/yyZe0122/starscode/v2/internal/coreclient"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
)

// CoreTarget opens a blank draft by default, the most recent root with
// Continue, a specific tree with TreeID, or a fixed turn with TreeID and RunID.
type CoreTarget struct {
	TreeID, RunID string
	Continue      bool
}

// CoreConfig supplies an already negotiated IPC client and a canonical workspace.
// For a persistent Core, pass the same dial-only Redial to coreclient.Open and
// here. The former recovers write receipts, the latter resumes subscriptions.
type CoreConfig struct {
	Client       *coreclient.Client
	Workspace    string
	ConfigDir    string // optional, used for local model and slash candidates
	Persistent   bool
	FirstSetup   bool // offer a connection when starting without a configuration
	Target       CoreTarget
	Redial       coreclient.Redial
	InitialModel string      // empty leaves the model unset
	InitialRole  string      // exact name for the initial draft
	InitialMode  driver.Mode // empty leaves the mode unset
	Input        io.Reader
	Output       io.Writer
}

// CoreExit contains the full active turn identity in the final persistent view,
// when known. Both fields are empty when there is no such turn.
type CoreExit struct {
	TreeID, RunID string
}

// RunCore owns the client until the alternate screen is restored. The caller
// owns any ephemeral Core and can use CoreExit to print attach and cancel commands.
func RunCore(ctx context.Context, cfg CoreConfig) (CoreExit, error) {
	hangup, stop := notifyCoreHangup()
	defer stop()
	// The caller's context handles interrupts and termination signals.
	return runCore(ctx, cfg, hangup, tea.WithoutSignalHandler())
}

var coreID = regexp.MustCompile(`^[0-9a-f]{32}$`)

func runCore(ctx context.Context, cfg CoreConfig, hangup <-chan struct{}, options ...tea.ProgramOption) (CoreExit, error) {
	if cfg.Client == nil {
		return CoreExit{}, errors.New("tui: a negotiated Core client is required")
	}
	if !filepath.IsAbs(cfg.Workspace) || cfg.Target.RunID != "" && cfg.Target.TreeID == "" ||
		cfg.Target.Continue && cfg.Target.TreeID != "" || cfg.Target.TreeID != "" && !coreID.MatchString(cfg.Target.TreeID) {
		_ = cfg.Client.Close()
		return CoreExit{}, errors.New("tui: an absolute workspace and a valid Core target are required")
	}
	ack := cfg.Client.Negotiated()
	if !ack.Supports(localipc.GroupCore) {
		_ = cfg.Client.Close()
		return CoreExit{}, localipc.Error{Code: "unsupported_command", Detail: "Core TUI requires IPC 2.0 with core"}
	}
	m := newCoreModel(ctx, cfg)
	m.configureTerminal()
	programOptions := []tea.ProgramOption{tea.WithContext(ctx), tea.WithOutput(cfg.Output)}
	if cfg.Input != nil {
		programOptions = append(programOptions, tea.WithInput(cfg.Input))
	}
	p := tea.NewProgram(m, append(programOptions, options...)...)
	if hangup != nil {
		go func() {
			select {
			case <-hangup:
				p.Quit()
			case <-m.ctx.Done():
			}
		}()
	}
	_, err := p.Run()
	if closeErr := m.close(); err == nil {
		err = closeErr
	}
	return m.exitResult(), err
}

type corePhase uint8

const (
	coreReady corePhase = iota
	coreOpening
	coreCheckingReceipt
	coreRebuilding
	coreReconnecting
	coreBlocked
)

type coreRunView struct {
	gen uint64
	localipc.RunParams
}

// The latest run and effective binding can advance independently of a pinned view.
type coreRootBinding struct {
	runID                    string
	selection, handoffTarget localipc.HandoffSelection
	handoffState             string
	confirmation             string
	compacted                bool
	running                  bool
}

type coreModel struct {
	ctx    context.Context
	stop   context.CancelFunc
	cfg    CoreConfig
	client *coreclient.Client
	work   *coreWork
	resume *coreWork
	stream *coreStream
	phase  corePhase

	initialModelError string

	coreSessionDrafts
	otherDrafts  map[string]coreSessionDrafts
	directory    *sessionDirectory
	sessionBook  sessionBook
	agentControl coreAgentControl
	chatMedia    coreChatMedia
	review       *coreReview
	terminal     coreTerminal
	palette      corePalette
	preferences  corePreferences

	gen          uint64
	target       CoreTarget
	root         localipc.RootViewSnapshot
	binding      coreRootBinding
	draftKey     string
	confirm      coreRunView
	cancelSent   bool
	partial      bool
	truncated    bool
	notice       string
	panel        string
	panelMode    corePanelMode
	sessions     *coreSessionPicker
	modelPicker  *coreModelPicker
	models       coreModelState
	connect      coreConnectState
	starProfiles coreStarProfiles
	stars        coreStars
	continuity   map[coreModelRow]*localipc.HandoffContinuity
	slash        coreSlashState
	slashReads   sync.RWMutex
	handoff      *coreHandoffPanel
	handoffInfo  *coreHandoffInfo
	importInfo   *coreHandoffInfo
	rewind       *coreRewindPanel
	shared       *coreSharedPanel
	attempt      *coreSharedAttempt
	tasks        coreTaskTree
	treeSync     coreTreeSync
	output       coreOutput

	history          coreHistory
	historyRequestID uint64
	historyCapable   bool
	turnsCapable     bool
	paintStats       corePaintStats

	handoffOutcomes map[localipc.RunParams]coreHandoffOutcome
	pendingHandoffs map[string]*coreSharedAttempt

	interactions   coreInteractionQueue
	questionGroups map[coreQuestionGroupKey]*coreQuestionGroup

	input         textarea.Model
	viewport      coreViewport
	motion        coreMotion
	usage         coreUsage
	width, height int
}

func newCoreModel(ctx context.Context, cfg CoreConfig) *coreModel {
	ctx, stop := context.WithCancel(ctx)
	input := textarea.New()
	input.Prompt = "❯ "
	styles := input.Styles()
	styles.Focused.Prompt = accent.Bold(true)
	styles.Focused.Placeholder = muted
	input.SetStyles(styles)
	input.Placeholder = "输入消息"
	input.ShowLineNumbers = false
	input.CharLimit = 0
	input.SetWidth(80)
	input.SetHeight(3)
	input.SetVirtualCursor(false)
	input.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("shift+enter", "ctrl+j"))
	input.Focus()
	return &coreModel{
		ctx: ctx, stop: stop, cfg: cfg, client: cfg.Client,
		historyCapable:    slices.Contains(cfg.Client.Negotiated().Capabilities, localipc.GroupCore),
		turnsCapable:      cfg.Client.Negotiated().Supports(localipc.GroupCore),
		handoffOutcomes:   make(map[localipc.RunParams]coreHandoffOutcome),
		pendingHandoffs:   make(map[string]*coreSharedAttempt),
		questionGroups:    make(map[coreQuestionGroupKey]*coreQuestionGroup),
		coreSessionDrafts: newSessionDrafts(), otherDrafts: make(map[string]coreSessionDrafts),
		input: input, width: 80, height: 24,
	}
}

func (m *coreModel) Init() tea.Cmd {
	m.loadPreferences()
	next := m.enterView(m.cfg.Target)
	if role := m.cfg.InitialRole; role != "" {
		m.saveSelection(m.draftKey, coreTurnSelection{role: &role})
		m.refresh(false)
	}
	if mode := m.cfg.InitialMode; mode != "" {
		m.stageMode(mode)
	}
	if ref := m.cfg.InitialModel; ref != "" {
		notice, err := m.stageModelFromConfig(ref, "")
		if err != nil {
			m.initialModelError = err.Error()
		}
		m.selectionNotice(notice)
	}
	if m.cfg.Persistent && m.cfg.FirstSetup {
		next = tea.Batch(next, m.openConnect("", false))
	}
	return tea.Batch(next, m.syncDrafts(), m.scheduleMotion(), m.prefillModelDefault())
}

func (m *coreModel) close() error {
	m.closePalette()
	m.stopCatalog()
	m.stopSessionDirectory()
	// Closing a nonexistent panel would invalidate the composer's in-flight
	// receipt before finishWork can restore a definitively rejected draft.
	if m.agentControlActive() {
		m.closeAgentControl()
	}
	m.closeChatMedia()
	m.closeReview()
	m.closeTerminal()
	m.closeStarProfiles()
	m.closeStars()
	m.closeConnect()
	m.stop()
	c := m.client
	err := c.Close()
	// Bubble Tea can exit before dispatching a completed command. Join the
	// worker and settle its receipt without starting more work.
	if w := m.work; w != nil {
		<-w.done
		m.finishWork(w)
		if m.client != c {
			if closeErr := m.client.Close(); err == nil {
				err = closeErr
			}
		}
	}
	// Local reads can outlive Bubble Tea. Wait before the host restores logging.
	m.slashReads.Lock()
	m.slashReads.Unlock()
	if prefErr := m.closePreferences(); prefErr != nil {
		return errors.Join(err, prefErr)
	}
	return err
}

func (m *coreModel) exitResult() CoreExit {
	if runID := m.activeRun(); m.cfg.Persistent && coreID.MatchString(m.root.TreeID) && coreID.MatchString(runID) {
		return CoreExit{TreeID: m.root.TreeID, RunID: runID}
	}
	return CoreExit{}
}

func (m *coreModel) enterView(target CoreTarget) tea.Cmd {
	m.resetView(target)
	if target.Continue || target.TreeID != "" {
		m.phase = coreOpening
	}
	m.refresh(true)
	return m.advance()
}

func (m *coreModel) resetView(target CoreTarget) {
	m.closeAgentControl()
	hadHandoff := m.handoff != nil
	m.attempt = nil
	m.gen++
	// A lookup can finish mid-paste. Invalidate the old editor
	// with its generation, but keep capturing input until the user leaves.
	if m.palette.panel != nil {
		m.syncPalette()
	} else if m.chatMedia.panel != nil {
		m.syncChatMedia()
	} else if m.terminalActive() {
		m.syncTerminal()
	} else if m.connectActive() {
		m.connect.panel.note = m.ui().text("会话已切换，连接输入已清除。按 Esc 返回", "Session changed. Connection input cleared. Esc to return.")
	} else if m.modelPicker != nil && m.modelPicker.options != nil {
		m.expireModelOptions()
	} else {
		m.setPanel(coreNoPanel)
	}
	m.slash = coreSlashState{}
	if target.TreeID == "" && !target.Continue {
		m.blankGen = m.gen
	}
	m.detach()
	m.viewport.offset = 0
	m.setHistoryHead(0)
	if m.work != nil && m.work.stop != nil {
		m.work.stop()
	}
	m.stopResume()
	m.target = target
	m.interactions = coreInteractionQueue{}
	m.binding = coreRootBinding{}
	m.replaceRoot(localipc.RootViewSnapshot{})
	m.cancelSent = false
	m.initialModelError = ""
	m.notice, m.partial, m.truncated = "", false, false
	if hadHandoff {
		m.notice = m.ui().handoffStale()
	}
	m.switchDraft(target.TreeID)
	if notice := m.unresolved[m.draftKey]; notice != "" {
		m.notice = notice
		delete(m.unresolved, m.draftKey)
	}
	m.phase = coreReady
}

func (m *coreModel) switchDraft(treeID string) {
	if m.draftKey != treeID {
		if draft := m.input.Value(); draft != "" {
			m.drafts[m.draftKey] = draft
		}
		m.draftKey = treeID
		m.input.Reset()
	}
	if draft := m.drafts[treeID]; draft != "" {
		if m.input.Value() == "" {
			m.input.SetValue(draft)
			m.input.CursorEnd()
		}
		delete(m.drafts, treeID)
	}
}

func (m *coreModel) moveBlankDraft(treeID string) {
	if draft := m.drafts[""]; draft != "" && m.drafts[treeID] == "" {
		m.drafts[treeID] = draft
	}
	delete(m.drafts, "")
	m.moveBlankSelection(treeID)
	if m.draftKey == treeID {
		m.switchDraft(treeID)
		m.refresh(false)
	}
}

func (m *coreModel) turnView() coreRunView {
	return coreRunView{m.gen, localipc.RunParams{TreeID: m.root.TreeID, RunID: m.root.RunID}}
}

func (m *coreModel) busy() bool {
	return m.root.State == "running" || m.binding.running || m.work != nil && m.work.gen == m.gen && m.work.kind == coreStart
}

func (m *coreModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.syncModelOptions()
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case coreMotionTick:
		return m, m.stepMotion(msg)
	case tea.WindowSizeMsg:
		m.motion.reset()
		anchor, follow := m.outputAnchor(), m.atOutputBottom()
		width := m.width
		m.width, m.height = max(4, msg.Width), max(1, msg.Height)
		m.input.SetWidth(m.width)
		m.input.SetHeight(min(3, max(1, m.height-4)))
		if m.width != width {
			m.reflowOutput()
		}
		m.refreshOutputFrame()
		m.restoreOutputAnchor(anchor, follow)
	case *coreWork:
		switch msg {
		case m.work:
			cmd = m.finishWork(msg)
		case m.resume:
			m.finishConcurrentResume(msg)
		default:
			return m, m.checkInteraction()
		}
		cmd = tea.Batch(cmd, m.retryResume(), m.retrySessions(), m.advance())
	case coreStreamMsg:
		m.observeSessionChange(msg)
		cmd = m.applyStream(msg)
	case coreHistoryReply:
		m.applyHistory(msg)
		if m.history.pendingHead != 0 {
			cmd = m.requestInitialHistory()
		}
	case coreProcessReply:
		m.applyProcess(msg)
	case corePaintTick:
		if m.applyPaint(msg) {
			cmd = m.nextStream()
		}
	case coreSessionsMsg:
		m.applySessions(msg)
		cmd = m.retrySessions()
	case sessionReadMsg:
		cmd = m.receiveSessionRead(msg)
	case sessionWriteMsg:
		cmd = m.receiveSessionWrite(msg)
	case agentControlMsg:
		cmd = m.receiveAgentControl(msg)
	case chatMediaMsg:
		cmd = m.receiveChatMedia(msg)
	case terminalMsg:
		cmd = m.receiveTerminal(msg)
	case terminalWriteMsg:
		cmd = m.receiveTerminalWrite(msg)
	case terminalLogMsg:
		cmd = m.receiveTerminalLog(msg)
	case draftSaveMsg:
		m.receiveDraftSave(msg)
	case paletteCopyMsg:
		m.receivePaletteCopy(msg)
	case coreReviewMsg:
		cmd = m.receiveReview(msg)
	case coreModelReadMsg:
		cmd = m.receiveModelRead(msg)
	case coreModelRuleMsg:
		m.receiveModelRuleSave(msg)
	case coreCatalogReply:
		if msg.picker != nil && msg.picker == m.modelPicker && msg.client == m.client && msg.picker.stop != nil {
			m.continuity = msg.items
			m.modelPicker.stop = nil
			m.refresh(false)
		}
	case coreConnectMsg:
		cmd = m.receiveConnect(msg)
	case starProfileMsg:
		cmd = m.receiveStarProfile(msg)
	case chainMsg:
		cmd = m.receiveChain(msg)
	case starGraphMsg:
		cmd = m.receiveChainGraph(msg)
	case starsListMsg:
		cmd = m.receiveStarsList(msg)
	case starsWatchMsg:
		cmd = m.receiveStarsWatch(msg)
	case starInspectMsg:
		m.receiveStarInspect(msg)
	case starsWriteMsg:
		cmd = m.receiveStarsWrite(msg)
	case starControlReadMsg:
		cmd = m.receiveStarControlRead(msg)
	case starMediaClosed:
		// Losing the dedicated connection invalidates a visible preview.
	case starControlWriteMsg:
		cmd = m.receiveStarControlWrite(msg)
	case coreTreeReply:
		cmd = m.applyTreeReply(msg)
	case coreInteractionReply:
		m.applyInteractionReply(msg)
	case coreHandoffPrepared:
		m.applyHandoffPrepared(msg)
	case coreHandoffInfoReply:
		m.applyHandoffInfo(msg)
	case coreRewindReply:
		m.receiveRewind(msg)
	case coreSharedReply:
		m.applyShared(msg)
	case coreSlashReply:
		m.applySlashCatalog(msg)
	case tea.PasteMsg:
		m.cancelModelPrefill()
		if m.palette.panel != nil {
			m.palettePaste(msg.Content)
		} else if m.starProfiles.panel != nil {
			m.starProfilePaste(msg.Content)
		} else if m.stars.open {
			m.starsPaste(msg.Content)
		} else if m.directory != nil {
			m.directory.paste(msg.Content)
		} else if m.chatMedia.panel != nil {
			m.chatMediaPaste(msg.Content)
		} else if m.terminalActive() {
			m.terminalPaste(msg.Content)
		} else if m.agentControlActive() {
			m.agentControlPaste(msg.Content)
		} else if m.review != nil {
			break
		} else if m.connectActive() {
			m.connectPaste(msg.Content)
		} else if p := m.shared; p != nil {
			if p.editor != nil {
				p.editor.insert(msg.Content)
				p.notice = ""
				m.refresh(false)
			}
		} else if card := m.currentInteraction(); card != nil {
			if m.canEditInteraction(card) && card.manuallyFocused() {
				card.editor.insert(msg.Content)
				card.notice = ""
				m.refresh(false)
			}
		} else if p := m.modelPicker; p != nil {
			if p.options != nil {
				m.modelOptionPaste(msg.Content)
				break
			} else if p.editor != nil {
				p.editor.insert(msg.Content)
			} else {
				p.search.insert(msg.Content)
				p.filter()
			}
			p.notice = ""
			m.refresh(false)
		} else if p := m.handoff; p != nil {
			if p.editor != nil && p.stop == nil {
				p.editor.insert(msg.Content)
				p.notice = ""
				m.refresh(false)
			}
		} else if !m.hasPanel() {
			cmd = m.updateChatInput(msg)
		}
	case tea.KeyPressMsg:
		m.cancelModelPrefill()
		cmd = m.coreKey(msg)
	default:
		if !m.stars.open && !m.hasPanel() {
			cmd = m.updateChatInput(msg)
		}
	}
	if w := m.stars.watch; w != nil && w.inspect != nil && !m.starsGraphCurrent() {
		w.clearInspect(m.ui().text("执行图已失效，请重新读取", "Execution graph expired. Reload it to continue."))
	}
	if p := m.stars.controls.panel; p != nil && (p.media != nil || p.agentTurn.TreeID != "") && !p.current(m) {
		p.show("expired")
	}
	m.syncSessionDirectory()
	m.syncReview()
	m.syncChatMedia()
	m.syncTerminal()
	m.syncModelOptions()
	m.syncPalette()
	return m, tea.Batch(cmd, m.syncDrafts(), m.syncStarsClient(), m.checkInteraction(), m.checkImport(), m.updateSlash(), m.scheduleMotion(), m.prefillModelDefault())
}

func (m *coreModel) coreKey(msg tea.KeyPressMsg) tea.Cmd {
	if cmd, handled := m.paletteKey(msg); handled {
		return cmd
	}
	pressed := msg.String()
	if msg.IsRepeat {
		switch pressed {
		case "enter", "esc", "ctrl+l", "ctrl+s", "ctrl+o", "f2", "f4", "f5", "f6", "f7", "f8", "f9":
			return nil
		}
	}
	if m.starProfiles.panel != nil && pressed != "ctrl+c" {
		return m.modelProfileKey(msg)
	}
	if m.stars.open && pressed != "ctrl+c" {
		return m.starsKey(msg)
	}
	if m.rewind != nil && pressed != "ctrl+c" {
		return m.rewindKey(pressed)
	}
	m.motion.key(pressed)
	if m.directory != nil && pressed != "ctrl+c" {
		return m.sessionDirectoryKey(msg)
	}
	if m.chatMedia.panel != nil && pressed != "ctrl+c" {
		return m.chatMediaKey(msg)
	}
	if m.terminalActive() && pressed != "ctrl+c" {
		return m.terminalKey(msg)
	}
	if m.agentControlActive() && pressed != "ctrl+c" {
		return m.agentControlKey(msg)
	}
	if m.review != nil && pressed != "ctrl+c" {
		return m.reviewKey(msg)
	}
	if p := m.modelPicker; p != nil && p.options != nil && pressed != "ctrl+c" {
		return m.modelOptionKey(msg)
	}
	if pressed != "ctrl+c" && m.connectActive() {
		// Keep edits and confirmations modal, including a revoked editor
		// that is still consuming the tail of a paste until Esc.
		p := m.connect.panel
		if p.edit != "" || p.client == nil || p.page == "review" || p.page == "query" || p.page == "unlock" {
			return m.connectKey(msg)
		}
	}
	switch pressed {
	case "ctrl+c":
		return tea.Quit
	case "f4":
		return m.openStars()
	case "ctrl+l":
		if m.modelPicker != nil {
			m.closePanel()
			return nil
		}
		return m.openModelPicker()
	case "ctrl+s":
		if m.sessions != nil {
			m.closePanel()
			return nil
		}
		return m.openSessions()
	case "f5":
		m.togglePanel(coreTasksPanel)
		return nil
	case "f6":
		return m.toggleInteractions()
	case "f7":
		if m.root.TreeKind == localipc.TreeKindWorkflow {
			m.selectionNotice(m.ui().starsReadOnly())
			return nil
		}
		return m.openHandoffInfo()
	case "f8":
		return m.openShared()
	case "f9":
		if !m.hasPanel() && (m.root.TreeKind != localipc.TreeKindWorkflow || m.agentSessionLocked(m.cfg.Workspace, m.root.TreeID)) {
			return m.openAgentControl()
		}
		return nil
	case "ctrl+o":
		m.togglePanel(coreOutputPanel)
		return nil
	}
	if m.connectActive() {
		return m.connectKey(msg)
	}
	if m.modelPicker != nil {
		return m.modelPickerKey(msg)
	}
	if pressed == "esc" {
		if p := m.shared; p != nil {
			if p.edit != "" {
				p.editor, p.edit, p.notice = nil, "", ""
			} else {
				m.stopShared()
			}
			m.refresh(false)
			return nil
		}
		if m.closePanel() || m.dismissSlash() {
			return nil
		}
		if m.canCancel() {
			if m.agentStarControls() || m.confirm == m.turnView() {
				return m.cancelRun()
			}
			m.confirm = m.turnView()
			m.refresh(false)
		}
		return nil
	}
	if m.sessions != nil {
		return m.sessionsKey(pressed)
	}
	if p := m.shared; p != nil {
		return m.sharedKey(p, msg)
	}
	if p := m.handoff; p != nil {
		return m.handoffKey(p, msg)
	}
	if p := m.handoffInfo; p != nil {
		if pressed == "n" {
			return m.retryHandoff(p)
		}
		m.scrollPanel(&p.scroll, pressed, m.handoffInfoRows(p), nil)
		return nil
	}
	switch m.panelMode {
	case coreInteractionPanel:
		return m.interactionKey(msg)
	case coreTasksPanel:
		if !msg.IsRepeat && m.root.TreeKind != localipc.TreeKindWorkflow {
			switch key := strings.ToLower(pressed); key {
			case "c":
				return m.openAgentCancel()
			case "h", "b", "d", "r":
				return m.openReview(key)
			}
		}
		m.tasksKey(pressed)
		return nil
	case coreSkillsPanel:
		m.scrollPanel(&m.slash.scroll, pressed, m.skillsRows(), nil)
		return nil
	case coreOutputPanel:
		if pressed == "pgup" || pressed == "pgdown" {
			return m.pageOutput(pressed == "pgup")
		}
		if (pressed == "enter" || pressed == "up" || pressed == "down") && m.outputKey(pressed) {
			m.refresh(false)
			if pressed == "enter" {
				return m.requestProcess()
			}
		}
		return nil
	}
	if m.panel != "" {
		return nil
	}
	switch pressed {
	case "tab":
		m.toggleMode()
		return nil
	case "up", "down":
		if m.moveSlash(pressed) {
			return nil
		}
	case "enter":
		if fields := strings.Fields(m.input.Value()); len(fields) > 0 && strings.EqualFold(fields[0], "/rewind") {
			if m.sessionReadOnly() {
				m.selectionNotice(m.sessionReadOnlyReason())
				return nil
			}
			m.input.Reset()
			return m.openRewind()
		}
		if m.acceptSlash() {
			return nil
		}
		input := m.input.Value()
		command := strings.TrimSpace(input)
		switch coreBuiltinSlashName(command) {
		case "/quit":
			m.hideSlash()
			return tea.Quit
		case "/new":
			m.input.Reset()
			delete(m.models.blanks, m.cfg.Workspace)
			return m.enterView(CoreTarget{})
		case "/compact":
			m.input.Reset()
			m.selectionNotice(m.ui().text("仅使用自动压缩", "Only automatic compaction is available."))
			return nil
		case "/skills":
			m.openSkills()
			return nil
		case "/stars":
			if command != "/stars" {
				m.selectionNotice(m.ui().text("用法 /stars", "Usage /stars"))
				return nil
			}
			m.input.Reset()
			m.hideSlash()
			return m.openStars()
		case "/sessions", "/resume":
			return m.resumeCommand(strings.Fields(command))
		case "/model":
			return m.modelCommand(strings.TrimLeftFunc(input, unicode.IsSpace)[len("/model"):])
		case "/mode":
			m.modeCommand(strings.Fields(command)[1:])
			return nil
		}
		if m.canCancel() && m.confirm == m.turnView() {
			return m.cancelRun()
		}
		if (command != "" || m.hasChatAttachments()) && m.readyToWrite() {
			return m.startTurn(input)
		}
		return nil
	case "pgup", "pgdown":
		return m.pageOutput(pressed == "pgup")
	}
	return m.updateChatInput(msg)
}

func (m *coreModel) updateChatInput(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	before := m.input.Value()
	m.input, cmd = m.input.Update(msg)
	if m.confirm.gen != 0 && m.input.Value() != before {
		m.confirm = coreRunView{}
		m.refresh(false)
	}
	return cmd
}

func (m *coreModel) canCancel() bool {
	return m.readyToWrite() && m.root.State == "running" && !m.cancelSent
}

func (m *coreModel) readyToWrite() bool {
	return m.phase == coreReady && m.work == nil && m.resume == nil
}

func (m *coreModel) advance() tea.Cmd {
	// A new view can follow the existing transport while an old write is in flight.
	// Connect or rebuild only after the write has handed back its connection.
	if m.work != nil && !(m.work.allowsResume() && m.work.gen != m.gen && m.phase == coreReady) {
		return nil
	}
	switch m.phase {
	case coreReady:
		if m.stream == nil && m.root.HeadSeq > 0 {
			return m.follow()
		}
		return m.requestInitialHistory()
	case coreBlocked:
	default:
		return m.loadView()
	}
	return nil
}

func (m *coreModel) startTurn(input string) tea.Cmd {
	return m.startSelectedTurn(input, nil)
}

func (m *coreModel) startSelectedTurn(input string, reviewed *coreModelRef) tea.Cmd {
	if m.agentStartBlocked() {
		m.selectionNotice(m.ui().agentVerifyNotice())
		return nil
	}
	if m.sessionReadOnly() {
		m.selectionNotice(m.sessionReadOnlyReason())
		return nil
	}
	if m.draftKey == "" && m.starStartPending() {
		return m.openStarPicker()
	}
	if m.root.TreeKind == localipc.TreeKindWorkflow {
		m.selectionNotice(m.ui().starsReadOnly())
		return nil
	}
	if m.pendingHandoffs[m.draftKey] != nil {
		m.selectionNotice(m.ui().handoffCheckNotice())
		return nil
	}
	if m.initialModelError != "" {
		m.refresh(true)
		return nil
	}
	c := m.client
	selection := m.selections[m.draftKey]
	if problem := m.chatMediaTurnProblem(selection); problem != "" {
		m.selectionNotice(problem)
		return nil
	}
	if selection.role != nil && m.root.TreeID != "" && *selection.role != m.binding.selection.Role {
		m.selectionNotice(m.ui().text("binding_mismatch · 续轮不能更换职责", "binding_mismatch · A continuation must keep the original role."))
		return nil
	}
	if problem := m.modelSelectionProblem(selection); problem != "" {
		m.selectionNotice(problem)
		return nil
	}
	if reviewed == nil && m.chatMediaDraft() == nil && !m.busy() && (selection.checksCatalog() || selection.systemPrompt != nil) {
		return m.reviewModelTurn(input, selection)
	}
	if m.binding.handoffState == localipc.HandoffUnconfirmed && (c.Negotiated().Supports(localipc.GroupCore) || m.attempt != nil) {
		if m.root.RunID != m.binding.runID {
			m.selectionNotice(m.ui().text("最近一轮交接投递未确认，请打开最新轮次后按 F7 核实", "Handoff delivery unconfirmed. Open the latest turn and check with F7."))
			return nil
		}
		outcome := m.handoffOutcomes[m.turnView().RunParams]
		a := m.attempt
		if !c.Negotiated().Supports(localipc.GroupCore) || !unsentHandoff(outcome.reason) ||
			(outcome.reason == importIncomplete || outcome.reason == localipc.HandoffNotSent) && (a == nil || a.turn != m.turnView().RunParams) {
			return m.openHandoffInfo()
		}
		if a != nil && a.turn == m.turnView().RunParams && a.selection == selection {
			if a.instance != c.Negotiated().InstanceID || a.meta.Source.Selection != m.binding.selection ||
				(a.context.Fresh || outcome.reason == "handoff_resume_unverified") && a.input != input {
				return m.openHandoffInfo()
			}
			return m.reprepareHandoff(a, input, outcome.reason)
		}
	}
	if selection.needsHandoff(m.binding.selection) {
		return m.openHandoff(input, selection)
	}
	if m.busy() {
		return nil
	}
	if m.canCheckResume(selection) {
		s := m.binding.selection
		if v := m.continuity[coreModelRow{driverID: s.Driver, ref: s.Model}]; v != nil &&
			v.Resume.State == "blocked" && v.Resume.Reason == localipc.CodeResumeUnavailable &&
			v.TextContext.State != "blocked" && v.DeliveryReceipt.State != "blocked" {
			return m.previewReplacement(input, selection, false)
		}
	}
	if selection != (coreTurnSelection{}) && !slices.Contains(c.Negotiated().Capabilities, localipc.GroupCore) {
		m.selectionNotice(m.ui().unsupported())
		return nil
	}
	params := m.modelTurnParams(input, selection)
	if reviewed != nil && reviewed.Model != "" && params.Model == nil && params.SessionID == nil && selection.profile == nil {
		// Pin the default from the review without creating another draft edit.
		params.Driver, params.Model = new(reviewed.Driver), new(reviewed.Model)
	}
	if selection.profile != nil {
		return m.startStarTurn(params, selection)
	}
	return m.sendTurn(params, selection, nil)
}

func (m *coreModel) sendTurn(params localipc.StartTurnParams, selection coreTurnSelection, attempt *coreSharedAttempt) tea.Cmd {
	if params.Handoff == nil {
		return m.startAgentTurn(params, selection)
	}
	if m.chatMediaDraft() != nil || params.HasAttachments() || params.SkipHistoryMedia != nil {
		m.selectionNotice(m.ui().mediaTextOnly())
		return nil
	}
	if m.agentStartBlocked() {
		m.selectionNotice(m.ui().agentVerifyNotice())
		return nil
	}
	if m.sessionReadOnly() {
		m.selectionNotice(m.sessionReadOnlyReason())
		return nil
	}
	c := m.client
	m.input.Reset()
	m.notice = ""
	work := &coreWork{
		kind: coreStart, input: params.Input, draftKey: m.draftKey, selection: selection, attempt: attempt,
		prevRun: m.root.RunID, head: m.root.HeadSeq, source: m.binding.selection,
		handoffBase: params.Handoff.BaseSeq, turn: m.turnView(),
	}
	cmd := m.begin(work, func(ctx context.Context) coreWorkResult {
		started, next, check, err := c.StartTurnChecked(ctx, params, attempt.matches)
		if err == nil && (!coreID.MatchString(started.RunID) || params.SessionID != nil && *params.SessionID != started.TreeID) {
			err = localipc.Error{Code: "run_unresolved", Detail: "Core returned an invalid start_turn identity"}
		}
		return coreWorkResult{started: started, client: next, check: check, err: err}
	})
	m.refresh(false)
	return cmd
}

func (m *coreModel) cancelRun() tea.Cmd {
	if m.root.TreeKind != localipc.TreeKindWorkflow {
		return m.cancelAgentRun()
	}
	if m.agentStarControls() {
		return m.openAgentStarControl(false)
	}
	turn := m.turnView()
	m.confirm, m.cancelSent = coreRunView{}, true
	cmd := m.beginAgentControl(&coreWork{kind: coreCancel, turn: turn}, func(ctx context.Context, c *coreclient.Client) (*coreclient.Client, error) {
		return c.CancelRun(ctx, turn.RunParams)
	})
	m.refresh(false)
	return cmd
}

func (m *coreModel) acceptStart(started localipc.StartTurnResult, prevRun string, replayAfter int64) {
	delete(m.unresolved, m.draftKey)
	delete(m.unresolved, started.TreeID)
	if m.draftKey == "" {
		// The editor already holds anything typed while the new tree was starting.
		delete(m.drafts, "")
		m.moveBlankSelection(started.TreeID)
		m.draftKey = started.TreeID
	}
	sameTree := m.root.TreeID == started.TreeID
	if sameTree && m.root.RunID != "" && m.root.RunID != prevRun {
		// The live subscription already projected started or a newer run on this tree.
		return
	}
	m.target.TreeID = started.TreeID
	if m.target.RunID != "" {
		m.target.RunID = started.RunID
	}
	sameRun := sameTree && m.root.RunID == started.RunID
	if sameRun && (m.phase == coreReady || m.phase == coreReconnecting) {
		// The existing subscription may have already projected this run.
		return
	}
	m.gen++
	m.setHistoryHead(0)
	if m.sessions != nil {
		m.sessions.gen = m.gen
	}
	m.detach()
	if !sameRun {
		// The confirmed base precedes the start even if a pinned view already
		// consumed its events without projecting them.
		m.replaceRoot(localipc.RootViewSnapshot{TreeID: started.TreeID, RunID: started.RunID, HeadSeq: replayAfter, State: "running"})
	}
	if replayAfter > 0 {
		m.setHistoryHead(replayAfter)
		m.phase = coreReady
	} else {
		m.phase = coreCheckingReceipt
	}
}

func (m *coreModel) replaceRoot(root localipc.RootViewSnapshot) {
	m.installRoot(root, false)
}

func (m *coreModel) installRoot(root localipc.RootViewSnapshot, keepOutput bool) {
	sameRun := m.root.TreeID == root.TreeID && m.root.RunID == root.RunID
	if !sameRun || root.State != "running" {
		m.confirm, m.cancelSent = coreRunView{}, false
		m.output.preview = ""
	}
	m.stopTreeQuery()
	m.treeSync = coreTreeSync{treeSeq: root.HeadSeq}
	if !sameRun {
		m.usage = coreUsage{}
		m.stopImport()
		m.attempt = nil
		if w := m.resumeWork(); w != nil && w.turn == m.turnView() && !m.supportsRootHistory() {
			// Leave the current run's blocks with the pending exact lookup.
			w.priorOutput = m.output.blocks
		}
		m.tasks = coreTaskTree{expanded: map[string]bool{root.TreeID: true}}
	}
	if !sameRun || !sameTaskEdges(m.root.TreeState, root.TreeState) {
		m.tasks.reindex(root.TreeState)
	}
	m.tasks.admitted = make(map[int64]string)
	m.tasks.executions = make(map[string]coreTaskExecution)
	m.tasks.candidates, m.tasks.candidateOffset = nil, 0
	m.tasks.waiting = make(map[string]map[int64]struct{})
	m.tasks.cancelled = make(map[string]bool)
	m.root = root
	if p := m.handoffInfo; p != nil && p.turn != m.turnView() {
		m.stopHandoffInfo()
	}
	m.replacePending(root.Pending)
	if !keepOutput {
		m.resetOutput()
	}
}
