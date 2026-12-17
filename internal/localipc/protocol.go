package localipc

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"slices"
	"sync"
	"time"
)

const (
	ProtocolMajor       = 1
	ProtocolMinor       = 7
	TurnSelection       = "turn_selection"
	TurnEffort          = "turn_effort"
	TurnRules           = "turn_rules"
	TurnDeadline        = "turn_deadline"
	HumanInteractions   = "human_interactions"
	LatestRoot          = "latest_root"
	RootView            = "root_view"
	ListRoots           = "list_roots"
	RootHistory         = "root_history"
	ModelFallbackNotice = "model_fallback_notice"
	frameTimeout        = 5 * time.Second
	maxControlReplies   = 32
	maxHandoffPreviews  = 2
)

var errSlowClient = errors.New("localipc: connection send queue is full")

type Hello struct {
	Major        uint32   `json:"major"`
	Minor        uint32   `json:"minor"`
	Capabilities []string `json:"capabilities"`
}

type HelloAck struct {
	Major        uint32   `json:"major"`
	Minor        uint32   `json:"minor"`
	Capabilities []string `json:"capabilities"`
	InstanceID   string   `json:"instance_id"`
}

func (h HelloAck) supportsTurnSelection() bool {
	return h.Minor >= 1 && slices.Contains(h.Capabilities, TurnSelection)
}

func (h HelloAck) SupportsMediaOutput() bool {
	return h.Minor >= 7 && slices.Contains(h.Capabilities, MediaOutput)
}

func (h HelloAck) supportsTurnRules() bool {
	return h.Minor >= 2 && slices.Contains(h.Capabilities, TurnRules)
}

func (h HelloAck) supportsTurnDeadline() bool {
	return h.Minor >= 3 && slices.Contains(h.Capabilities, TurnDeadline)
}

func (h HelloAck) supportsHumanInteractions() bool {
	return h.Minor >= 4 && slices.Contains(h.Capabilities, HumanInteractions)
}

func (h HelloAck) supportsTurnHandoff() bool {
	return h.Minor >= 5 && slices.Contains(h.Capabilities, TurnHandoff)
}

func (h HelloAck) supportsLatestRoot() bool {
	return h.Minor >= 6 && slices.Contains(h.Capabilities, LatestRoot)
}

func (h HelloAck) supportsRootView() bool {
	return h.Minor >= 7 && slices.Contains(h.Capabilities, RootView)
}

func (h HelloAck) supportsListRoots() bool {
	return h.Minor >= 7 && slices.Contains(h.Capabilities, ListRoots)
}

func (h HelloAck) supportsRootHistory() bool {
	return h.Minor >= 7 && slices.Contains(h.Capabilities, RootHistory)
}

func (h HelloAck) supportsTaskHistory() bool {
	return h.Minor >= 7 && slices.Contains(h.Capabilities, TaskHistory)
}

func (h HelloAck) SupportsModelFallbackNotice() bool {
	return h.Minor >= 7 && slices.Contains(h.Capabilities, ModelFallbackNotice)
}

func (Hello) frameKind() string    { return "hello" }
func (HelloAck) frameKind() string { return "hello_ack" }

func decodeHello(o object) (Frame, error) {
	var h Hello
	if err := o.decode(map[string]any{
		"major": &h.Major, "minor": &h.Minor, "capabilities": &h.Capabilities,
	}, nil); err != nil {
		return nil, err
	}
	if err := normalizeWireCapabilities(h.Capabilities); err != nil {
		return nil, err
	}
	return h, nil
}

func decodeHelloAck(o object) (Frame, error) {
	var h HelloAck
	if err := o.decode(map[string]any{
		"major": &h.Major, "minor": &h.Minor, "capabilities": &h.Capabilities, "instance_id": &h.InstanceID,
	}, nil); err != nil {
		return nil, err
	}
	if err := checkInstanceID(h.InstanceID); err != nil {
		return nil, err
	}
	if err := normalizeWireCapabilities(h.Capabilities); err != nil {
		return nil, err
	}
	return h, nil
}

func validateCapabilities(names []string) error {
	for _, name := range names {
		if len(name) > 64 || !tokenPattern.MatchString(name) {
			return errors.New("localipc: invalid capability")
		}
	}
	return nil
}

func sortedCapabilities(names []string) []string {
	list := append([]string{}, names...)
	slices.Sort(list)
	return slices.Compact(list)
}

func normalizeWireCapabilities(names []string) error {
	if err := validateCapabilities(names); err != nil {
		return err
	}
	slices.Sort(names)
	for i := 1; i < len(names); i++ {
		if names[i-1] == names[i] {
			return errors.New("localipc: duplicate capability")
		}
	}
	return nil
}

func checkInstanceID(id string) error {
	if !hexIDPattern.MatchString(id) {
		return errors.New("localipc: invalid instance_id")
	}
	return nil
}

func intersectCapabilities(sorted, offered []string) []string {
	offers := make(map[string]struct{}, len(offered))
	for _, name := range offered {
		offers[name] = struct{}{}
	}
	common := []string{}
	for _, name := range sorted {
		if _, ok := offers[name]; ok {
			common = append(common, name)
		}
	}
	return common
}

// Server owns one Core instance's write receipts and committed tree views.
// Serve can be called concurrently with other connections, Seed and Publish.
type Server struct {
	instanceID   string
	capabilities []string
	host         Host
	rules        turnRulesHost
	interactions interactionHost
	handoffs     handoffHost
	latestRoot   latestRootHost
	rootView     rootViewHost
	listRoots    listRootsHost
	rootHistory  rootHistoryHost
	taskHistory  taskHistoryHost
	index        workspaceIndexHost
	catalog      configCatalogHost
	manage       configManageHost
	probe        providerProbeHost
	discover     providerModelsDiscoverHost
	preset       presetModelsDiscoverHost
	refresh      modelMetadataRefreshHost
	checkCLI     officialCLICheckHost
	cliManage    officialManagementHost
	checkSetup   officialSetupCheckHost
	cliModels    officialModelsDiscoverHost
	acpInspector acpInspectHost
	logs         logsHost
	now          func() time.Time

	writeMu sync.Mutex
	writes  map[string]*receipt
	trees   sync.Map // tree ID -> *tree
}

func NewServer(instanceID string, capabilities []string, host Host) (*Server, error) {
	if err := checkInstanceID(instanceID); err != nil {
		return nil, err
	}
	if host == nil {
		return nil, errors.New("localipc: a command host is required")
	}
	if err := validateCapabilities(capabilities); err != nil {
		return nil, err
	}
	capabilities = sortedCapabilities(capabilities)
	rules, hasRules := host.(turnRulesHost)
	if slices.Contains(capabilities, TurnRules) && !hasRules {
		return nil, errors.New("localipc: turn_rules requires a rules query host")
	}
	interactions, hasInteractions := host.(interactionHost)
	if slices.Contains(capabilities, HumanInteractions) && !hasInteractions {
		return nil, errors.New("localipc: human_interactions requires an interaction query host")
	}
	handoffs, hasHandoffs := host.(handoffHost)
	if slices.Contains(capabilities, TurnHandoff) && !hasHandoffs {
		return nil, errors.New("localipc: turn_handoff requires a handoff query host")
	}
	latestRoot, hasLatestRoot := host.(latestRootHost)
	if slices.Contains(capabilities, LatestRoot) && !hasLatestRoot {
		return nil, errors.New("localipc: latest_root requires a root query host")
	}
	rootView, hasRootView := host.(rootViewHost)
	if slices.Contains(capabilities, RootView) && !hasRootView {
		return nil, errors.New("localipc: root_view requires a root view query host")
	}
	listRoots, hasListRoots := host.(listRootsHost)
	if slices.Contains(capabilities, ListRoots) && !hasListRoots {
		return nil, errors.New("localipc: list_roots requires a root list query host")
	}
	if _, ok := host.(sharedContextHost); slices.Contains(capabilities, SharedContext) && (!ok || !allowsSharedContext(capabilities)) {
		return nil, errors.New("localipc: shared_context requires shared context, selection, handoff and history")
	}
	if _, ok := host.(steeringHost); slices.Contains(capabilities, TurnSteering) && (!ok || !allowsSteering(capabilities)) {
		return nil, errors.New("localipc: turn_steering requires steering and history hosts")
	}
	rootHistory, hasRootHistory := host.(rootHistoryHost)
	if slices.Contains(capabilities, RootHistory) && !hasRootHistory {
		return nil, errors.New("localipc: root_history requires a root history query host")
	}
	taskHistory, hasTaskHistory := host.(taskHistoryHost)
	if slices.Contains(capabilities, TaskHistory) && !hasTaskHistory {
		return nil, errors.New("localipc: task_history requires task history and input queries")
	}
	index, hasIndex := host.(workspaceIndexHost)
	if slices.Contains(capabilities, WorkspaceIndex) && !hasIndex {
		return nil, errors.New("localipc: workspace_index requires workspace and session queries")
	}
	if slices.Contains(capabilities, SessionAgentStatus) && !allowsSessionAgentStatus(capabilities) {
		return nil, errors.New("localipc: session_agent_status requires workspace_index and root_view")
	}
	if _, ok := host.(officialQuotaHost); slices.Contains(capabilities, OfficialQuotaRead) && !ok {
		return nil, errors.New("localipc: official_quota_read requires a quota host")
	}
	if _, ok := host.(modelUsageHost); slices.Contains(capabilities, ModelUsage) && !ok {
		return nil, errors.New("localipc: model_usage requires a model usage host")
	}
	if _, ok := host.(profileUsageHost); slices.Contains(capabilities, ProfileUsage) && !ok {
		return nil, errors.New("localipc: profile_usage requires a profile usage query host")
	}
	if _, ok := host.(workflowRunsHost); slices.Contains(capabilities, ListWorkflowRuns) && !ok {
		return nil, errors.New("localipc: list_workflow_runs requires a workflow run query host")
	}
	if _, ok := host.(workspaceDiffHost); slices.Contains(capabilities, WorkspaceDiff) && !ok {
		return nil, errors.New("localipc: workspace_diff requires a workspace diff query host")
	}
	if _, ok := host.(workspaceGitSummaryHost); slices.Contains(capabilities, WorkspaceGitSummary) && !ok {
		return nil, errors.New("localipc: workspace_git_summary requires a Git summary host")
	}
	if _, ok := host.(taskCancelHost); slices.Contains(capabilities, TaskCancel) && !ok {
		return nil, errors.New("localipc: task_cancel requires a cancellation host")
	}
	if _, ok := host.(sessionManageHost); slices.Contains(capabilities, SessionManage) && !ok {
		return nil, errors.New("localipc: session_manage requires rename and delete commands")
	}
	if _, ok := host.(profilesReadHost); slices.Contains(capabilities, AgentProfilesRead) && !ok {
		return nil, errors.New("localipc: agent_profiles_read requires profile queries")
	}
	if _, ok := host.(profilesManageHost); slices.Contains(capabilities, AgentProfilesManage) && !ok {
		return nil, errors.New("localipc: agent_profiles_manage requires profile writes")
	}
	if _, ok := host.(profileUseHost); slices.Contains(capabilities, AgentProfilesUse) && !ok {
		return nil, errors.New("localipc: agent_profiles_use requires profile preflight")
	}
	if _, ok := host.(workflowsReadHost); slices.Contains(capabilities, WorkflowsRead) && !ok {
		return nil, errors.New("localipc: workflows_read requires workflow queries")
	}
	if _, ok := host.(workflowsManageHost); slices.Contains(capabilities, WorkflowsManage) && !ok {
		return nil, errors.New("localipc: workflows_manage requires workflow writes")
	}
	if _, ok := host.(workflowsUseHost); slices.Contains(capabilities, WorkflowsUse) && !ok {
		return nil, errors.New("localipc: workflows_use requires workflow preflight")
	}
	if _, ok := host.(workflowsRunHost); slices.Contains(capabilities, WorkflowsRun) && !ok {
		return nil, errors.New("localipc: workflows_run requires workflow start")
	}
	if _, ok := host.(mediaHost); slices.Contains(capabilities, MediaAttachments) && !ok {
		return nil, errors.New("localipc: media_attachments requires upload and stat")
	}
	if _, ok := host.(mediaVideoHost); (slices.Contains(capabilities, MediaVideoInput) || slices.Contains(capabilities, MediaImageChunked)) && !ok {
		return nil, errors.New("localipc: missing chunked media upload host")
	}
	if _, ok := host.(mediaReadHost); slices.Contains(capabilities, MediaRead) && !ok {
		return nil, errors.New("localipc: media_read requires a media reader")
	}
	if _, ok := host.(mediaExportHost); slices.Contains(capabilities, MediaExport) && !ok {
		return nil, errors.New("localipc: media_export requires a media exporter")
	}
	if _, ok := host.(workflowsViewHost); slices.Contains(capabilities, WorkflowsView) && !ok {
		return nil, errors.New("localipc: workflows_view requires workflow views and subscriptions")
	}
	if _, ok := host.(workflowsControlHost); slices.Contains(capabilities, WorkflowsControl) && !ok {
		return nil, errors.New("localipc: workflows_control requires workflow decisions and run resolution")
	}
	catalog, hasCatalog := host.(configCatalogHost)
	if _, ok := host.(modelRulesHost); slices.Contains(capabilities, ModelRules) && !ok {
		return nil, errors.New("localipc: model_rules requires a model rule host")
	}
	manage, hasManage := host.(configManageHost)
	if slices.Contains(capabilities, ConfigCatalog) && !hasCatalog || slices.Contains(capabilities, ConfigManage) && !hasManage {
		return nil, errors.New("localipc: missing host for configuration capability")
	}
	probe, _ := host.(providerProbeHost)
	discover, _ := host.(providerModelsDiscoverHost)
	preset, _ := host.(presetModelsDiscoverHost)
	refresh, _ := host.(modelMetadataRefreshHost)
	checkCLI, _ := host.(officialCLICheckHost)
	cliManage, _ := host.(officialManagementHost)
	checkSetup, _ := host.(officialSetupCheckHost)
	officialModels, _ := host.(officialModelsDiscoverHost)
	acpInspector, _ := host.(acpInspectHost)
	if slices.Contains(capabilities, ProviderProbe) && probe == nil ||
		slices.Contains(capabilities, ProviderModelsDiscover) && discover == nil ||
		slices.Contains(capabilities, PresetModelsDiscover) && preset == nil ||
		slices.Contains(capabilities, ModelMetadataRefresh) && refresh == nil ||
		slices.Contains(capabilities, OfficialCLICheck) && checkCLI == nil ||
		slices.ContainsFunc(capabilities, func(m string) bool { return m != OfficialQuotaRead && managementInspection(m) }) && cliManage == nil ||
		slices.Contains(capabilities, OfficialSetupCheck) && checkSetup == nil ||
		slices.Contains(capabilities, OfficialModelsDiscover) && officialModels == nil ||
		slices.Contains(capabilities, ACPInspect) && acpInspector == nil {
		return nil, errors.New("localipc: missing host for inspection capability")
	}
	logs, _ := host.(logsHost)
	if slices.Contains(capabilities, DiagnosticsLogs) && logs == nil {
		return nil, errors.New("localipc: diagnostics_logs requires a logs host")
	}
	// The host's advertised set must fit even when the peer offers all of it.
	if _, err := EncodeFrame(HelloAck{
		Major: ProtocolMajor, Minor: ProtocolMinor, Capabilities: capabilities, InstanceID: instanceID,
	}); err != nil {
		return nil, err
	}
	return &Server{
		instanceID: instanceID, capabilities: capabilities, host: host, rules: rules, interactions: interactions,
		handoffs: handoffs, latestRoot: latestRoot, rootView: rootView, listRoots: listRoots, rootHistory: rootHistory, now: time.Now,
		catalog: catalog, manage: manage, probe: probe, discover: discover, preset: preset, refresh: refresh, checkCLI: checkCLI,
		cliManage: cliManage, checkSetup: checkSetup, cliModels: officialModels, acpInspector: acpInspector, logs: logs, index: index, taskHistory: taskHistory, writes: make(map[string]*receipt),
	}, nil
}

type frameConn struct {
	net.Conn
	now                       func() time.Time
	logs                      logsMode
	readPayload, writePayload int
}

func (c frameConn) readHandshake(deadline time.Time) (Frame, error) {
	if err := c.SetReadDeadline(deadline); err != nil {
		return nil, err
	}
	var header [frameHeaderSize]byte
	if _, err := io.ReadFull(c.Conn, header[:]); err != nil {
		return nil, err
	}
	return readBodyLimit(c.Conn, header, MaxPayloadBytes, decodeFrame)
}

func (c frameConn) readReady(decode func([]byte) (Frame, error)) (Frame, error) {
	if err := c.SetReadDeadline(time.Time{}); err != nil {
		return nil, err
	}
	var header [frameHeaderSize]byte
	if _, err := io.ReadFull(c.Conn, header[:1]); err != nil {
		return nil, err
	}
	if err := c.SetReadDeadline(c.now().Add(frameTimeout)); err != nil {
		return nil, partialFrameError(err)
	}
	if _, err := io.ReadFull(c.Conn, header[1:]); err != nil {
		return nil, partialFrameError(err)
	}
	return readBodyLimit(c.Conn, header, max(c.readPayload, MaxPayloadBytes), func(body []byte) (Frame, error) {
		if c.logs == logsDedicated && len(body)+frameHeaderSize > LogsFrameBytes {
			return nil, ErrFrameSize
		}
		return decode(body)
	})
}

func (c frameConn) write(raw []byte, handshakeDeadline time.Time) error {
	if err := c.prepareWrite(raw, handshakeDeadline); err != nil {
		return err
	}
	return writeBytes(c.Conn, raw)
}

func (c frameConn) prepareWrite(raw []byte, handshakeDeadline time.Time) error {
	if len(raw) > c.frameLimit(c.writePayload) {
		return ErrFrameSize
	}
	deadline := c.now().Add(frameTimeout)
	if !handshakeDeadline.IsZero() && handshakeDeadline.Before(deadline) {
		deadline = handshakeDeadline
	}
	return c.SetWriteDeadline(deadline)
}

// Serve takes ownership of conn. The first frame must be hello. Ready begins
// after the complete hello_ack has been written and ends when conn is closed.
func (s *Server) Serve(conn net.Conn) error {
	return s.serve(conn, false)
}

// ServeLogs takes ownership of conn and accepts only a dedicated logs handshake.
func (s *Server) ServeLogs(conn net.Conn) error {
	return s.serve(conn, true)
}

func (s *Server) serve(conn net.Conn, logsOnly bool) error {
	wire := frameConn{Conn: conn, now: s.now}
	ack, err := s.handshake(wire, logsOnly)
	if err != nil {
		_ = conn.Close()
		return err
	}
	wire.logs = ack.logsMode()
	if ack.supportsTurnHandoff() && ack.supportsTurnSelection() {
		wire.readPayload, wire.writePayload = MaxHandoffStartPayloadBytes, MaxHandoffPreviewPayloadBytes
	}
	c := &serverConn{
		server: s, wire: wire, capabilities: ack.Capabilities, selection: ack.supportsTurnSelection(), rules: ack.supportsTurnRules(),
		deadline: ack.supportsTurnDeadline(), interactions: ack.supportsHumanInteractions(), handoff: ack.supportsTurnHandoff(),
		latestRoot: ack.supportsLatestRoot(), rootView: ack.supportsRootView(), listRoots: ack.supportsListRoots(),
		rootHistory: ack.supportsRootHistory(), catalog: ack.supportsConfig(ConfigCatalog), manage: ack.supportsConfig(ConfigManage),
		profileCandidates: ack.SupportsProfileModelCandidates(),
		videoInput:        ack.SupportsVideoInput(),
		imageChunked:      ack.SupportsImageChunked(),
		mediaOutput:       ack.SupportsMediaOutput(),
		allowRecall:       ack.SupportsSharedContext(),
		previewBusy:       make(chan struct{}, maxControlReplies),
		subscriptions:     make(map[string]*tree), requests: make(map[string]localReceipt),
		wake: make(chan struct{}, 1), done: make(chan struct{}),
	}
	return c.serveReady()
}

func (s *Server) handshake(wire frameConn, logsOnly bool) (HelloAck, error) {
	deadline := wire.now().Add(frameTimeout)
	frame, err := wire.readHandshake(deadline)
	if err != nil {
		return HelloAck{}, err
	}
	hello, ok := frame.(Hello)
	switch {
	case !ok:
		return HelloAck{}, failHandshake(wire, deadline, Error{Code: "protocol_error"})
	case hello.Major != ProtocolMajor:
		major := uint32(ProtocolMajor)
		return HelloAck{}, failHandshake(wire, deadline, Error{Code: "version_mismatch", SupportedMajor: &major})
	default:
		ack := HelloAck{
			Major: ProtocolMajor, Minor: min(hello.Minor, ProtocolMinor),
			Capabilities: intersectCapabilities(s.capabilities, hello.Capabilities),
			InstanceID:   s.instanceID,
		}
		ack.Capabilities = slices.DeleteFunc(ack.Capabilities, func(name string) bool {
			return name == TurnSelection && ack.Minor < 1 || name == TurnRules && ack.Minor < 2 ||
				name == TurnDeadline && ack.Minor < 3 || name == HumanInteractions && ack.Minor < 4 ||
				name == TurnHandoff && ack.Minor < 5 || name == LatestRoot && ack.Minor < 6 ||
				(name == TurnSteering || name == TurnEffort || name == RootView || name == ListRoots || name == RootHistory || name == ConfigCatalog || name == ConfigManage || name == ModelRules ||
					inspectionMethod(name) || executionIndexMethod(name) || name == DiagnosticsLogs || name == TaskCancel || name == WorkspaceIndex || name == SessionAgentStatus || workspaceGitMethod(name) || name == ModelFallbackNotice ||
					name == TaskHistory || name == SessionManage || name == AgentProfilesRead || name == AgentProfilesManage ||
					name == AgentProfilesUse || name == ProfileModelCandidates || name == WorkflowsRead || name == WorkflowsManage || name == WorkflowsUse ||
					name == WorkflowsRun || name == WorkflowsControl || name == WorkflowsView || name == WorkflowModelSelection || name == OfficialLocalAuth || name == ACPLocalCommand || mediaCapabilityName(name)) && ack.Minor < 7
		})
		if !ack.SupportsSharedContext() {
			ack.Capabilities = slices.DeleteFunc(ack.Capabilities, func(name string) bool { return name == SharedContext })
		}
		if !allowsSteering(ack.Capabilities) {
			ack.Capabilities = slices.DeleteFunc(ack.Capabilities, func(name string) bool { return name == TurnSteering })
		}
		if !allowsSessionAgentStatus(ack.Capabilities) {
			ack.Capabilities = slices.DeleteFunc(ack.Capabilities, func(name string) bool { return name == SessionAgentStatus })
		}
		if logsOnly && ack.logsMode() != logsDedicated {
			return HelloAck{}, failHandshake(wire, deadline, Error{Code: "protocol_error"})
		}
		return ack, wire.write(fixedFrame(ack), deadline)
	}
}

func failHandshake(wire frameConn, deadline time.Time, problem Error) error {
	if err := wire.write(fixedFrame(problem), deadline); err != nil {
		return err
	}
	return problem
}

type localReceipt struct {
	signature requestSignature
	reply     []byte
	tree      *tree // original successful subscribe, including after unsubscribe
	workflow  *receipt
	cancel    context.CancelFunc
}

type outbound struct {
	reply       []byte
	preview     bool
	previewBusy bool
	logControl  *Request
	tree        *tree
	id          string
	prefix      []routedFrame
	live        routedFrame
	sent        chan struct{} // A workflow reader waits for its previous frame.
	removedCode string
	head        int64
	terminal    bool
}

type serverConn struct {
	server            *Server
	wire              frameConn
	capabilities      []string
	selection         bool
	rules             bool
	deadline          bool
	interactions      bool
	handoff           bool
	latestRoot        bool
	rootView          bool
	listRoots         bool
	rootHistory       bool
	catalog           bool
	manage            bool
	videoInput        bool
	imageChunked      bool
	mediaOutput       bool
	allowRecall       bool
	profileCandidates bool

	// Tree subscriptions belong to the reader. On a dedicated logs connection
	// the writer owns both the stream and the local subscription receipts.
	subscriptions map[string]*tree
	requests      map[string]localReceipt
	logStream     *logsStream

	// The outbox lock never covers a socket operation. Closing done lets the
	// transport closer interrupt a blocked writer or reader independently.
	mu              sync.Mutex
	queue           []outbound
	controls        int
	previews        int
	previewBusy     chan struct{}
	liveFrames      int
	liveBytes       int
	workflowReaders int
	wake            chan struct{}
	done            chan struct{}
	rejecting       bool
	endErr          error // set before done closes
}

func (c *serverConn) serveReady() error {
	ctx, cancel := context.WithCancel(context.Background())
	transportClosed := make(chan struct{})
	go func() {
		<-c.done
		cancel()
		_ = c.wire.Close()
		close(transportClosed)
	}()
	writerDone := make(chan struct{})
	go func() {
		defer close(writerDone)
		c.writeLoop()
	}()
	decode := decodeServerFrame
	if c.wire.logs == logsDedicated {
		decode = decodeLogsServerFrame
	}
	for {
		frame, err := c.wire.readReady(decode)
		if err != nil {
			c.stop(err)
			break
		}
		req, ok := frame.(Request)
		if !ok {
			c.reject()
			break
		}
		select {
		case <-c.done:
		default:
			if err := c.dispatch(ctx, req); err == nil {
				continue
			}
			c.reject()
		}
		break
	}
	<-transportClosed
	for id := range c.subscriptions {
		c.unsubscribe(id)
	}
	<-writerDone
	return c.endErr
}

func (c *serverConn) dispatch(ctx context.Context, req Request) error {
	if req.Method == TurnRules && c.rules {
		params, err := decodeTurnRulesParams(req.Params.(object))
		if err != nil {
			return err
		}
		req.Params = params
	}
	if req.InstanceID != c.server.instanceID {
		c.reply(errorReply(req.RequestID, "instance_changed"))
		return nil
	}
	profiles := profileCapability(req.Method)
	workflows := workflowCapability(req.Method)
	media := mediaCapability(req.Method)
	turn, gatedStart := req.Params.(gatedTurnFields)
	if !allowsSharedContext(c.capabilities) && (sharedContextMethod(req.Method) || hasSharedHandoffFields(turn.fields["handoff"])) ||
		steeringMethod(req.Method) && !allowsSteering(c.capabilities) || !executionIndexAllowed(req.Method, c.capabilities) ||
		profiles != "" && !slices.Contains(c.capabilities, profiles) ||
		workflows != "" && !slices.Contains(c.capabilities, workflows) ||
		media != "" && !slices.Contains(c.capabilities, media) ||
		chunkedUpload(req.Method) && !c.videoInput && !c.imageChunked ||
		hasAttachments(turn.fields) && !slices.Contains(c.capabilities, MediaAttachments) ||
		req.Method == WorkflowStart && !slices.Contains(c.capabilities, WorkflowsRun) ||
		workflowViewMethod(req.Method) && !slices.Contains(c.capabilities, WorkflowsView) ||
		workflowControlMethod(req.Method) && !slices.Contains(c.capabilities, WorkflowsControl) ||
		(req.Method == ProfilePreflight || turn.fields["profile_ref"] != nil) && !slices.Contains(c.capabilities, AgentProfilesUse) ||
		turn.fields["effort"] != nil && !slices.Contains(c.capabilities, TurnEffort) ||
		gatedStart && (!c.selection && turn.hasSelection() || turn.fields["handoff"] != nil && (!c.handoff || !c.selection) || turn.fields["timeout_ms"] != nil && !c.deadline) ||
		req.Method == CancelTask && !slices.Contains(c.capabilities, TaskCancel) ||
		sessionManageMethod(req.Method) && !slices.Contains(c.capabilities, SessionManage) ||
		taskHistoryMethod(req.Method) && !slices.Contains(c.capabilities, TaskHistory) ||
		workspaceGitMethod(req.Method) && !slices.Contains(c.capabilities, req.Method) ||
		workspaceIndexMethod(req.Method) && !slices.Contains(c.capabilities, WorkspaceIndex) {
		c.reply(errorReply(req.RequestID, "unsupported_command"))
		return nil
	}
	if code := c.wire.logs.gate(req.Method); code != "" {
		c.reply(errorReply(req.RequestID, code))
		return nil
	}
	if logsMethod(req.Method) {
		return c.dispatchLogs(ctx, req)
	}
	if workflowViewMethod(req.Method) {
		return c.dispatchWorkflowView(ctx, req)
	}
	if req.Method == ProfilePreflight {
		p, err := decodeProfilePreflightParams(req.Params.(json.RawMessage))
		if err != nil {
			return err
		}
		p.NoProfileCandidates = !c.profileCandidates
		p.NoAntigravity = !slices.Contains(c.capabilities, OfficialLocalAuth)
		c.readCommand(req.RequestID, func() (any, error) {
			v, err := c.server.host.(profileUseHost).ProfilePreflight(ctx, p)
			if err == nil && v.Ref != p.Ref {
				return nil, CommandError("invalid_result")
			}
			return v, profileUseError(err)
		})
		return nil
	}
	if gatedStart {
		if turn.err != nil {
			return turn.err
		}
		params, err := decodeStartTurn(turn.fields, turn.payloadBytes)
		if err != nil {
			return err
		}
		req.Params = params
	}
	if media != "" {
		if req.Params == ErrFrameSize {
			return ErrFrameSize
		}
		params, err := decodeMediaParams(req.Method, req.Params.(json.RawMessage))
		if err != nil {
			return err
		}
		if chunkedUpload(req.Method) && !params.(interface{ mediaReply() mediaReply }).mediaReply().uploadAllowed(c.imageChunked, c.videoInput) {
			c.reply(errorReply(req.RequestID, "unsupported_command"))
			return nil
		}
		switch p := params.(type) {
		case MediaReadParams:
			p.VideoInput = c.videoInput
			c.readTreeReply(ctx, req.RequestID, p.TreeID, "media_not_found", func(ctx context.Context) (any, error) {
				v, err := c.server.host.(mediaReadHost).MediaRead(ctx, p)
				if err == nil && !p.VideoInput && videoMIME(v.MIME) {
					return nil, CommandError("unsupported_command")
				}
				return p.mediaReply().checked(v, err)
			})
			return nil
		case MediaStatParams:
			p.VideoInput = c.videoInput
			c.readCommand(req.RequestID, func() (any, error) {
				v, err := c.server.host.(mediaHost).MediaStat(ctx, p)
				if err == nil && !p.VideoInput && videoMIME(v.MIME) {
					return nil, CommandError("unsupported_command")
				}
				return p.mediaReply().checked(v, err)
			})
			return nil
		}
		req.Params = params
	}
	if profiles != "" {
		if req.Method == ProfileSave && !c.profileCandidates && hasProfileCandidateField(req.Params.(json.RawMessage)) {
			c.reply(errorReply(req.RequestID, "unsupported_command"))
			return nil
		}
		params, err := decodeProfileParams(req.Method, req.Params.(json.RawMessage))
		if err != nil {
			return err
		}
		if profiles == AgentProfilesRead {
			c.readCommand(req.RequestID, func() (any, error) {
				return readProfile(ctx, c.server.host.(profilesReadHost), req.RequestID, params, c.profileCandidates, slices.Contains(c.capabilities, ProfileUsage))
			})
			return nil
		}
		if p, ok := params.(ProfileSaveParams); ok {
			p.NoProfileCandidates = !c.profileCandidates
			params = p
		}
		req.Params = params
	}
	if workflows != "" {
		if (req.Method == WorkflowPreflight || req.Method == WorkflowSave) && !slices.Contains(c.capabilities, WorkflowModelSelection) &&
			hasWorkflowModelField(req.Method, req.Params.(json.RawMessage)) {
			c.reply(errorReply(req.RequestID, "unsupported_command"))
			return nil
		}
		params, err := decodeWorkflowParams(req.Method, req.Params.(json.RawMessage))
		if err != nil {
			return err
		}
		if p, ok := params.(WorkflowPreflightParams); ok {
			p.NoProfileCandidates = !c.profileCandidates
			params = p
		}
		if workflows != WorkflowsManage {
			c.readCommand(req.RequestID, func() (any, error) {
				return readWorkflow(ctx, c.server.host, req.RequestID, params)
			})
			return nil
		}
		req.Params = params
	}
	if workspaceIndexMethod(req.Method) {
		return c.dispatchWorkspaceIndex(ctx, req)
	}
	if executionIndexMethod(req.Method) {
		return c.dispatchExecutionIndex(ctx, req)
	}
	if workspaceGitMethod(req.Method) {
		return c.dispatchWorkspaceGit(ctx, req)
	}
	if steeringMethod(req.Method) {
		return c.dispatchSteering(ctx, req)
	}
	if taskHistoryMethod(req.Method) {
		return c.dispatchTaskHistory(ctx, req)
	}
	if inspectionMethod(req.Method) {
		return c.dispatchInspection(ctx, req)
	}
	if capability := configCapability(req.Method); capability != "" {
		return c.dispatchConfig(req, capability)
	}
	if interactionMethod(req.Method) && !c.interactions {
		c.reply(errorReply(req.RequestID, "unsupported_command"))
		return nil
	}
	if sharedContextMethod(req.Method) {
		o, err := parseObject(req.Params.(json.RawMessage))
		if err != nil {
			return errSharedContext
		}
		req.Params, err = decodeParams(req.Method, o, nil)
		if err != nil {
			return err
		}
	}
	if handoffQuery(req.Method) {
		raw := req.Params.(object)
		if !c.handoff || req.Method == PrepareHandoff && (!c.selection || raw["effort"] != nil && !slices.Contains(c.capabilities, TurnEffort) ||
			raw["context"] != nil && !allowsSharedContext(c.capabilities)) {
			c.reply(errorReply(req.RequestID, "unsupported_command"))
			return nil
		}
		params, err := decodeParams(req.Method, raw, nil)
		if err != nil {
			return err
		}
		req.Params = params
	}
	if lacksOfficialAuth(c.capabilities, req.Params) || lacksTurnEffort(c.capabilities, req.Params) {
		c.reply(errorReply(req.RequestID, "unsupported_command"))
		return nil
	}
	switch req.Method {
	case methodPing:
		if c.wire.logs == logsDedicated {
			params, err := parseObject(req.Params.(json.RawMessage))
			if err != nil {
				return err
			}
			if _, err := decodeParams(req.Method, params, nil); err != nil {
				return err
			}
		}
		c.reply(fixedFrame(Result{RequestID: req.RequestID, Value: Empty{}}))
	case methodStatus:
		c.readCommand(req.RequestID, func() (any, error) { return c.server.host.Status(req.Params.(RunParams)) })
	case LatestRoot:
		if !c.latestRoot {
			c.reply(errorReply(req.RequestID, "unsupported_command"))
			return nil
		}
		o, err := parseObject(req.Params.(json.RawMessage))
		if err != nil {
			return err
		}
		params, err := decodeLatestRootParams(o)
		if err == errInvalidWorkspace {
			c.reply(errorReply(req.RequestID, string(errInvalidWorkspace)))
			return nil
		}
		if err != nil {
			return err
		}
		c.readCommand(req.RequestID, func() (any, error) {
			return c.server.latestRoot.LatestRootID(context.Background(), params)
		})
	case RootView:
		if !c.rootView {
			c.reply(errorReply(req.RequestID, "unsupported_command"))
			return nil
		}
		o, err := parseObject(req.Params.(json.RawMessage))
		if err != nil {
			return err
		}
		params, err := decodeRootViewParams(o)
		if err != nil {
			return err
		}
		c.readCommand(req.RequestID, func() (any, error) {
			result, err := c.server.rootView.RootView(params)
			if !slices.Contains(c.capabilities, TurnEffort) {
				result.RootView.Effort, result.RootView.EffortLocked = "", nil
			}
			if err == nil && result.RootView.TreeID != params.TreeID {
				return nil, CommandError("invalid_result")
			}
			return result, err
		})
	case ListRoots:
		if !c.listRoots {
			c.reply(errorReply(req.RequestID, "unsupported_command"))
			return nil
		}
		o, err := parseObject(req.Params.(json.RawMessage))
		if err != nil {
			return err
		}
		params, err := decodeListRootsParams(o)
		if err != nil {
			return err
		}
		c.readCommand(req.RequestID, func() (any, error) {
			return c.server.listRoots.ListRoots(context.Background(), params)
		})
	case RootHistory:
		raw := req.Params.(json.RawMessage)
		if !c.rootHistory || missingHistoryCapability(raw, slices.Contains(c.capabilities, TaskHistory), slices.Contains(c.capabilities, MediaRead)) {
			c.reply(errorReply(req.RequestID, "unsupported_command"))
			return nil
		}
		o, err := parseObject(raw)
		if err != nil {
			return err
		}
		params, err := decodeRootHistoryParams(o)
		if err != nil {
			return err
		}
		params.ModelFallbackNotice = slices.Contains(c.capabilities, ModelFallbackNotice)
		params.ProfileModelCandidates = c.profileCandidates
		params.Steering = allowsSteering(c.capabilities)
		c.readHistory(ctx, req.RequestID, params.TreeID, func(ctx context.Context) (any, error) {
			result, err := c.server.rootHistory.RootHistory(ctx, params)
			if err == nil && !result.Matches(params) {
				return nil, CommandError("invalid_result")
			}
			if params.IncludeInput || params.IncludeMedia || params.ProfileModelCandidates || params.Steering {
				return result, historyError(err)
			}
			return result, err
		})
	case TurnRules:
		if !c.rules {
			c.reply(errorReply(req.RequestID, "unsupported_command"))
			return nil
		}
		c.readCommand(req.RequestID, func() (any, error) { return c.server.rules.TurnRules(req.Params.(TurnRulesParams)) })
	case GetInteraction:
		params, err := decodeInteractionParams(req.Params.(object))
		if err != nil {
			return err
		}
		c.readCommand(req.RequestID, func() (any, error) {
			v, err := c.server.interactions.GetInteraction(params)
			if !slices.Contains(c.capabilities, MediaRead) {
				v.Interaction.Media = nil
				return v, err
			}
			if !c.videoInput && containsVideo(v) {
				v.Interaction.Media = withoutVideos(v.Interaction.Media)
			}
			if err == nil && v.Interaction.InteractionParams != params {
				return nil, CommandError("invalid_result")
			}
			return v, profileUseError(err)
		})
	case ReadSharedContext:
		c.readSharedContext(ctx, req.RequestID, req.Params.(ReadSharedContextParams))
	case PrepareHandoff:
		p := req.Params.(PrepareHandoffParams)
		if p.Body != nil && !validHandoffBody(*p.Body) {
			c.reply(errorReply(req.RequestID, "invalid_handoff"))
			return nil
		}
		p.NoProfileCandidates = !c.profileCandidates
		p.NoAntigravity = !slices.Contains(c.capabilities, OfficialLocalAuth)
		p.NoInputHistory = !c.rootHistory || !slices.Contains(c.capabilities, TaskHistory)
		p.AllowRecall = c.allowRecall
		p.MediaOutput = c.mediaOutput
		p.VideoInput = c.videoInput
		c.readHandoffPreview(req.RequestID, p)
	case GetTurnHandoff:
		c.readCommand(req.RequestID, func() (any, error) {
			v, err := c.server.handoffs.GetTurnHandoff(req.Params.(RunParams))
			if allowsSharedContext(c.capabilities) {
				return v, sharedContextError(err)
			}
			if v.Handoff != nil {
				record := *v.Handoff
				record.Reason, record.Import = "", nil
				v.Handoff = &record
			}
			return v, err
		})
	case methodStartTurn, UpdateSharedContext, methodCancelRun, CancelTask, RenameRoot, DeleteRoot, methodApproval, methodQuestion,
		ProfileSave, ProfileArchive, ProfileDelete, WorkflowSave, WorkflowArchive, WorkflowDelete, WorkflowStart,
		WorkflowDecide, WorkflowResolveRun, MediaUpload, MediaUploadBegin, MediaUploadChunk, MediaUploadCommit, MediaExport:
		if p, ok := req.Params.(StartTurnParams); ok {
			if p.hasSelection() && !c.selection || p.TimeoutMS != nil && !c.deadline {
				c.reply(errorReply(req.RequestID, "unsupported_command"))
				return nil
			}
			p.VideoInput = c.videoInput
			p.MediaOutput = c.mediaOutput
			p.AllowRecall = c.allowRecall
			p.NoProfileCandidates = !c.profileCandidates
			// A candidate list can name another driver even on a turn that
			// explicitly selects one, or in a later child admission.
			p.NoAntigravity = (p.MayUseAntigravity() || c.profileCandidates) && (!c.selection || !slices.Contains(c.capabilities, OfficialLocalAuth))
			req.Params = p
		}
		if req.Method == WorkflowStart {
			fields, err := parseTurnFields(req.Params.(json.RawMessage))
			if hasAttachments(fields) && !slices.Contains(c.capabilities, MediaAttachments) ||
				fields["main_model"] != nil && !slices.Contains(c.capabilities, WorkflowModelSelection) {
				c.reply(errorReply(req.RequestID, "unsupported_command"))
				return nil
			}
			if err != nil {
				return errWorkflowParams
			}
			params, err := decodeWorkflowStartParams(fields)
			if err != nil {
				return err
			}
			params.MediaOutput = c.mediaOutput
			params.VideoInput = c.videoInput
			params.NoProfileCandidates = !c.profileCandidates
			req.Params = params
		}
		if workflowControlMethod(req.Method) {
			params, err := decodeWorkflowControlParams(req.Method, req.Params.(json.RawMessage))
			if err != nil {
				return err
			}
			if p, ok := params.(WorkflowDecideParams); ok && p.Action != "terminate" {
				p.NoProfileCandidates = !c.profileCandidates
				params = p
			}
			req.Params = params
		}
		if req.Method == CancelTask {
			params, err := decodeCancelTaskParams(req.Params.(json.RawMessage))
			if err != nil {
				return err
			}
			req.Params = params
		}
		if sessionManageMethod(req.Method) {
			params, err := decodeSessionManageParams(req.Method, req.Params.(json.RawMessage))
			if err != nil {
				return err
			}
			req.Params = params
		}
		if interactionMethod(req.Method) {
			params, err := decodeParams(req.Method, req.Params.(object), nil)
			if err != nil {
				return err
			}
			req.Params = params
		}
		r, code := c.server.registerWrite(req)
		if code != "" {
			c.reply(errorReply(req.RequestID, code))
			return nil
		}
		c.waitReply(r)
	case methodSubscribe, methodUnsubscribe:
		c.dispatchSubscription(ctx, req)
	default:
		c.reply(errorReply(req.RequestID, "unsupported_command"))
	}
	return nil
}

func (c *serverConn) readCommand(id string, run func() (any, error)) {
	c.readReply(id, nil, false, run)
}

func (c *serverConn) readReply(id string, history *historyReply, preview bool, run func() (any, error)) {
	r := &receipt{done: make(chan struct{}), preview: preview}
	if c.waitReply(r) {
		go func() {
			value, err := run()
			if err == nil {
				r.history = history
			}
			limit := MaxPayloadBytes
			if preview && err == nil {
				limit = MaxHandoffPreviewPayloadBytes
			}
			r.bytes, r.detailedBytes = encodeReply(id, value, err, c.wire.frameLimit(limit))
			close(r.done)
		}()
	} else if preview {
		// Bound the small busy replies separately. Backpressure the reader
		// on a flood without consuming a control slot or starting more work.
		select {
		case c.previewBusy <- struct{}{}:
			c.mu.Lock()
			if c.endErr == nil && !c.rejecting {
				c.pushLocked(outbound{reply: errorReply(id, "run_busy"), previewBusy: true})
			}
			c.mu.Unlock()
		case <-c.done:
		}
	}
}

func (c *serverConn) dispatchSubscription(ctx context.Context, req Request) {
	key := signature(req)
	if r, ok := c.requests[req.RequestID]; ok {
		if r.signature != key {
			c.reply(errorReply(req.RequestID, "request_id_conflict"))
		} else if r.workflow != nil {
			c.waitReply(r.workflow)
		} else {
			c.enqueueControl(outbound{reply: r.reply, tree: r.tree, id: req.RequestID})
		}
		return
	}

	var reply []byte
	switch params := req.Params.(type) {
	case SubscribeParams:
		reply = c.subscribe(req.RequestID, params)
	case WorkflowSubscribeParams:
		c.subscribeWorkflow(ctx, req.RequestID, key, params)
		return
	case UnsubscribeParams:
		if cancel := c.requests[params.SubscriptionID].cancel; cancel != nil {
			cancel()
		}
		c.unsubscribe(params.SubscriptionID)
		reply = c.reply(fixedFrame(Result{RequestID: req.RequestID, Value: Empty{}}))
	}
	c.requests[req.RequestID] = localReceipt{signature: key, reply: reply, tree: c.subscriptions[req.RequestID]}
}

func (c *serverConn) reply(raw []byte) []byte {
	c.enqueueControl(outbound{reply: raw})
	return raw
}

func (c *serverConn) enqueueControl(job outbound) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.reserveControlLocked(false) {
		return false
	}
	c.pushLocked(job)
	return true
}

func (c *serverConn) reserveControlLocked(preview bool) bool {
	if c.endErr != nil || c.rejecting {
		return false
	}
	if preview {
		if c.previews == maxHandoffPreviews {
			return false
		}
		c.previews++
		return true
	}
	if c.controls == maxControlReplies {
		c.stopLocked(errSlowClient)
		return false
	}
	c.controls++
	return true
}

// Wait in a connection-scoped slot so the socket reader can detect a lost
// peer, even if the host is still executing the shared command.
func (c *serverConn) waitReply(r *receipt) bool {
	c.mu.Lock()
	reserved := c.reserveControlLocked(r.preview)
	c.mu.Unlock()
	if !reserved {
		return false
	}
	select {
	case <-r.done:
		c.enqueueReserved(r)
	default:
		go func() {
			select {
			case <-r.done:
				c.enqueueReserved(r)
			case <-c.done:
			}
		}()
	}
	return true
}

func (c *serverConn) enqueueReserved(r *receipt) {
	job := outbound{reply: r.bytes, preview: r.preview}
	if c.rules && len(r.detailedBytes) != 0 {
		job.reply = r.detailedBytes
	}
	if h := r.history; h != nil {
		job.tree, job.id, job.removedCode = h.tree, h.id, h.removedCode
		job.head = h.head
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.endErr == nil && !c.rejecting {
		c.pushLocked(job)
	}
}

func (c *serverConn) enqueueLive(t *tree, id string, frame routedFrame) bool {
	return c.enqueueStream(context.Background(), outbound{tree: t, id: id, live: frame})
}

func (job outbound) liveSize() int {
	if job.sent != nil {
		return len(job.reply)
	}
	return job.live.size(job.id)
}

func (c *serverConn) enqueueStream(ctx context.Context, job outbound) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.endErr != nil || c.rejecting || ctx.Err() != nil {
		return false
	}
	size := job.liveSize()
	full := func() bool { return c.liveFrames == maxLiveFrames || c.liveBytes+size > maxLiveBytes }
	if full() {
		// An unsubscribe can detach a connection before invalidation finds
		// it. Reclaim its unsent frames before charging another tree.
		c.discardRemovedLocked()
		if full() {
			c.stopLocked(errSlowClient)
			return false
		}
	}
	c.liveFrames++
	c.liveBytes += size
	c.pushLocked(job)
	return true
}

func (c *serverConn) discardRemovedLocked() {
	kept := c.queue[:0]
	for _, job := range c.queue {
		if job.tree != nil && job.tree.removed.Load() {
			if job.live.tail != nil {
				c.releaseLiveLocked(job)
				continue
			}
			// The writer still owes a control reply for this request.
			job.prefix = nil
		}
		kept = append(kept, job)
	}
	clear(c.queue[len(kept):])
	c.queue = kept
}

func (c *serverConn) releaseLiveLocked(job outbound) {
	c.liveFrames--
	c.liveBytes -= job.liveSize()
}

func (c *serverConn) pushLocked(job outbound) {
	c.queue = append(c.queue, job)
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *serverConn) stop(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopLocked(err)
}

func (c *serverConn) stopLocked(err error) {
	if c.endErr == nil {
		c.endErr = err
		c.queue = nil
		close(c.done)
	}
}

func (c *serverConn) reject() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.endErr == nil {
		c.rejecting = true
		c.queue = nil
		c.pushLocked(outbound{reply: errorReply("", "protocol_error"), terminal: true})
	}
}

func (c *serverConn) next() (outbound, bool) {
	for {
		c.mu.Lock()
		if c.endErr != nil {
			c.mu.Unlock()
			return outbound{}, false
		}
		if len(c.queue) != 0 {
			job := c.queue[0]
			c.queue[0] = outbound{}
			c.queue = c.queue[1:]
			if job.live.tail != nil || job.sent != nil {
				c.releaseLiveLocked(job)
			} else if !job.terminal && !job.preview && !job.previewBusy {
				c.controls--
			}
			c.mu.Unlock()
			return job, true
		}
		c.mu.Unlock()

		// Check controls before every physical record, including filtered ones.
		var changed <-chan struct{}
		if s := c.logStream; s != nil {
			changed = s.changed
			if changed == nil {
				if raw := c.nextLog(); raw != nil {
					return outbound{reply: raw}, true
				}
				continue
			}
		}
		select {
		case <-c.done:
			return outbound{}, false
		case <-c.wake:
		case <-changed:
			c.logStream.changed = nil
		}
	}
}

func (c *serverConn) isSending() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.endErr == nil && !c.rejecting
}

func (c *serverConn) writeLoop() {
	for {
		job, ok := c.next()
		if !ok {
			return
		}
		if !job.terminal && !c.isSending() {
			continue
		}
		if err := c.writeOutbound(job); err != nil {
			c.stop(err)
			return
		}
		if job.preview {
			// Even a dequeued preview may still block on a slow peer.
			c.mu.Lock()
			c.previews--
			c.mu.Unlock()
		} else if job.previewBusy {
			<-c.previewBusy
		}
		if job.sent != nil {
			job.sent <- struct{}{}
		}
		if job.terminal {
			c.stop(Error{Code: "protocol_error"})
			return
		}
	}
}

func (c *serverConn) writeOutbound(job outbound) error {
	if job.logControl != nil {
		job.reply = c.logsControl(*job.logControl)
	}
	if job.tree == nil {
		return c.wire.write(job.reply, time.Time{})
	}
	if job.live.tail != nil {
		_, err := c.writeTreeFrame(job.tree, job.live.bytes(job.id), 0)
		return err
	}
	if sent, err := c.writeTreeFrame(job.tree, job.reply, job.head); err != nil {
		return err
	} else if !sent {
		if job.removedCode != "" {
			return c.wire.write(errorReply(job.id, job.removedCode), time.Time{})
		}
		return c.wire.write(errorReply(job.id, "tree_not_found"), time.Time{})
	}
	for _, frame := range job.prefix {
		if !c.isSending() {
			break
		}
		if sent, err := c.writeTreeFrame(job.tree, frame.bytes(job.id), 0); err != nil || !sent {
			return err
		}
	}
	return nil
}

// Check each frame after encoding and deadline setup, including a prefix the
// writer has already dequeued. Admission under the tree lock starts the send.
// Never hold that lock across transport I/O or charge a move to a write timeout.
func (c *serverConn) writeTreeFrame(t *tree, raw []byte, head int64) (bool, error) {
	for !t.removed.Load() {
		if err := c.wire.prepareWrite(raw, time.Time{}); err != nil {
			return false, err
		}
		if t.mu.TryLock() {
			removed := t.removed.Load() || head != 0 && t.head != head
			t.mu.Unlock()
			if removed {
				break
			}
			return true, writeBytes(c.wire.Conn, raw)
		}
		// Wait without spinning, then arm a fresh deadline.
		t.mu.Lock()
		t.mu.Unlock()
	}
	return false, nil
}

// Client owns an already-connected, handshaken stream. Send and Read may run
// at the same time. Use one reader to dispatch subscription frames to Cursor.
type Client struct {
	wire    frameConn
	ack     HelloAck
	writeMu sync.Mutex
	// Never retain prompts, titles or workspace paths while waiting for a reply.
	privateRequests sync.Map // request ID -> method or expected private reply
}

// A protected continuation can only be acknowledged on its original tree.
type turnReply struct {
	treeID       string
	mediaPrivacy bool
}

func NewClient(conn net.Conn, hello Hello) (_ *Client, err error) {
	wire := frameConn{Conn: conn, now: time.Now}
	deadline := wire.now().Add(frameTimeout)
	defer func() {
		if err != nil {
			_ = conn.Close()
		}
	}()
	raw, err := EncodeFrame(hello)
	if err != nil {
		return nil, err
	}
	if err := wire.write(raw, deadline); err != nil {
		return nil, err
	}
	frame, err := wire.readHandshake(deadline)
	if err != nil {
		return nil, err
	}
	switch f := frame.(type) {
	case Error:
		if f.RequestID == "" {
			switch {
			case f.Code == "protocol_error" && f.SupportedMajor == nil:
				return nil, f
			case f.Code == "version_mismatch" && f.SupportedMajor != nil &&
				*f.SupportedMajor > 0 && *f.SupportedMajor != hello.Major:
				return nil, f
			}
		}
	case HelloAck:
		if f.Major != ProtocolMajor || f.Major != hello.Major || f.Minor > min(hello.Minor, ProtocolMinor) ||
			!slices.Equal(f.Capabilities, intersectCapabilities(f.Capabilities, hello.Capabilities)) {
			return nil, Error{Code: "protocol_error"}
		}
		// An older peer may echo the name as an opaque capability.
		if f.Minor < 7 {
			f.Capabilities = slices.DeleteFunc(f.Capabilities, func(name string) bool {
				return name == SharedContext || name == TurnSteering || name == TurnEffort || inspectionMethod(name) || executionIndexMethod(name) || name == ModelRules || name == DiagnosticsLogs || name == TaskCancel || name == WorkspaceIndex || name == SessionAgentStatus || workspaceGitMethod(name) || name == TaskHistory || name == SessionManage ||
					name == AgentProfilesRead || name == AgentProfilesManage || name == AgentProfilesUse || name == ProfileModelCandidates ||
					name == WorkflowsRead || name == WorkflowsManage || name == WorkflowsUse || name == WorkflowsRun || name == WorkflowsControl || name == WorkflowsView ||
					name == WorkflowModelSelection || name == OfficialLocalAuth || name == ACPLocalCommand || name == ModelFallbackNotice || mediaCapabilityName(name)
			})
		}
		if slices.Contains(f.Capabilities, SharedContext) && !f.SupportsSharedContext() ||
			slices.Contains(f.Capabilities, TurnSteering) && !allowsSteering(f.Capabilities) {
			return nil, Error{Code: "protocol_error"}
		}
		if slices.Contains(f.Capabilities, SessionAgentStatus) && !allowsSessionAgentStatus(f.Capabilities) {
			return nil, Error{Code: "protocol_error"}
		}
		wire.logs = f.logsMode()
		if f.supportsTurnHandoff() && f.supportsTurnSelection() {
			wire.readPayload, wire.writePayload = MaxHandoffPreviewPayloadBytes, MaxHandoffStartPayloadBytes
		}
		return &Client{wire: wire, ack: f}, nil
	}
	return nil, Error{Code: "protocol_error"}
}

func (c *Client) Negotiated() HelloAck {
	ack := c.ack
	ack.Capabilities = slices.Clone(ack.Capabilities)
	return ack
}

func (c *Client) Send(id, method string, params any) error {
	profiles := profileCapability(method)
	workflows := workflowCapability(method)
	media := mediaCapability(method)
	attachments := slices.Contains(c.ack.Capabilities, MediaAttachments)
	readMedia := slices.Contains(c.ack.Capabilities, MediaRead)
	if sharedContextMethod(method) && !c.ack.SupportsSharedContext() ||
		steeringMethod(method) && !c.ack.SupportsTurnSteering() || !executionIndexAllowed(method, c.ack.Capabilities) ||
		profiles != "" && (c.ack.Minor < 7 || !slices.Contains(c.ack.Capabilities, profiles)) ||
		workflows != "" && (c.ack.Minor < 7 || !slices.Contains(c.ack.Capabilities, workflows)) ||
		media != "" && !slices.Contains(c.ack.Capabilities, media) ||
		chunkedUpload(method) && !c.ack.SupportsVideoInput() && !c.ack.SupportsImageChunked() ||
		method == WorkflowStart && (c.ack.Minor < 7 || !slices.Contains(c.ack.Capabilities, WorkflowsRun)) ||
		workflowViewMethod(method) && (c.ack.Minor < 7 || !slices.Contains(c.ack.Capabilities, WorkflowsView)) ||
		workflowControlMethod(method) && (c.ack.Minor < 7 || !slices.Contains(c.ack.Capabilities, WorkflowsControl)) ||
		method == ProfilePreflight && !c.ack.supportsProfileUse() ||
		method == CancelTask && (c.ack.Minor < 7 || !slices.Contains(c.ack.Capabilities, TaskCancel)) ||
		sessionManageMethod(method) && (c.ack.Minor < 7 || !slices.Contains(c.ack.Capabilities, SessionManage)) ||
		taskHistoryMethod(method) && !c.ack.supportsTaskHistory() ||
		workspaceGitMethod(method) && (c.ack.Minor < 7 || !slices.Contains(c.ack.Capabilities, method)) ||
		workspaceIndexMethod(method) && (c.ack.Minor < 7 || !slices.Contains(c.ack.Capabilities, WorkspaceIndex)) {
		return Error{RequestID: id, Code: "unsupported_command"}
	}
	if code := c.wire.logs.gate(method); code != "" {
		return Error{RequestID: id, Code: code}
	}
	if inspectionMethod(method) && (c.ack.Minor < 7 || !allowsInspection(c.ack.Capabilities, method)) {
		return Error{RequestID: id, Code: "unsupported_command"}
	}
	if capability := configCapability(method); capability != "" && !c.ack.supportsConfig(capability) {
		return Error{RequestID: id, Code: "unsupported_command"}
	}
	if method == LatestRoot && !c.ack.supportsLatestRoot() {
		return Error{RequestID: id, Code: "unsupported_command"}
	}
	if method == RootView && !c.ack.supportsRootView() {
		return Error{RequestID: id, Code: "unsupported_command"}
	}
	if method == ListRoots && !c.ack.supportsListRoots() {
		return Error{RequestID: id, Code: "unsupported_command"}
	}
	steering := steeringReply{method: method, id: id}
	if method == SteerTurn {
		if err := checkTypedRequestParams(params, func(p SteerTurnParams) error { steering.after = max(p.StartSeq, p.BindingSeq); return nil }); err != nil {
			return err
		}
	}
	if method == GetTurnSteers {
		if err := checkTypedRequestParams(params, func(p GetTurnSteersParams) error { steering.run, steering.id = p.RunID, p.SteerID; return nil }); err != nil {
			return err
		}
	}
	var taskHistory TaskHistoryParams
	if method == TaskHistory {
		if err := checkTypedRequestParams(params, func(p TaskHistoryParams) error {
			taskHistory = p
			taskHistory.Workspace = ""
			taskHistory.Steering = c.ack.SupportsTurnSteering()
			taskHistory.ModelFallbackNotice = c.ack.SupportsModelFallbackNotice()
			taskHistory.ProfileModelCandidates = c.ack.SupportsProfileModelCandidates()
			if p.AdmissionSeq != nil {
				taskHistory.AdmissionSeq = new(*p.AdmissionSeq)
			}
			if p.BeforeSeq != nil {
				taskHistory.BeforeSeq = new(*p.BeforeSeq)
			}
			if p.AfterSeq != nil {
				taskHistory.AfterSeq = new(*p.AfterSeq)
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var history RootHistoryParams
	if method == RootHistory {
		if !c.ack.supportsRootHistory() {
			return Error{RequestID: id, Code: "unsupported_command"}
		}
		if err := checkTypedRequestParams(params, func(p RootHistoryParams) error {
			if p.IncludeInput && !c.ack.supportsTaskHistory() || p.IncludeMedia && !readMedia {
				return Error{RequestID: id, Code: "unsupported_command"}
			}
			if p.IncludeInput || p.IncludeMedia || c.ack.SupportsProfileModelCandidates() || c.ack.SupportsTurnSteering() {
				history = p
				history.Steering = c.ack.SupportsTurnSteering()
				history.ModelFallbackNotice = c.ack.SupportsModelFallbackNotice()
				history.ProfileModelCandidates = c.ack.SupportsProfileModelCandidates()
				history.Workspace = ""
				if p.BeforeSeq != nil {
					history.BeforeSeq = new(*p.BeforeSeq)
				}
				if p.AfterSeq != nil {
					history.AfterSeq = new(*p.AfterSeq)
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if method == TurnRules && !c.ack.supportsTurnRules() {
		return Error{RequestID: id, Code: "unsupported_command"}
	}
	if interactionMethod(method) && !c.ack.supportsHumanInteractions() {
		return Error{RequestID: id, Code: "unsupported_command"}
	}
	var interaction InteractionParams
	if method == GetInteraction && readMedia {
		if err := checkTypedRequestParams(params, func(p InteractionParams) error {
			interaction = p
			return nil
		}); err != nil {
			return err
		}
	}
	if handoffQuery(method) && (!c.ack.supportsTurnHandoff() || method == PrepareHandoff && !c.ack.supportsTurnSelection()) {
		return Error{RequestID: id, Code: "unsupported_command"}
	}
	var shared sharedContextReply
	if method == UpdateSharedContext || method == GetTurnHandoff && c.ack.SupportsSharedContext() {
		shared.method = method
	}
	if method == ReadSharedContext {
		if err := checkTypedRequestParams(params, func(p ReadSharedContextParams) error {
			shared = p.sharedReply()
			return nil
		}); err != nil {
			return err
		}
	}
	if method == PrepareHandoff {
		if err := checkTypedRequestParams(params, func(p PrepareHandoffParams) error {
			if p.Context != nil {
				if !c.ack.SupportsSharedContext() {
					return Error{RequestID: id, Code: "unsupported_command"}
				}
				shared = p.previewReply()
			}
			return nil
		}); err != nil {
			return err
		}
	}
	if method == ProfileSave && !c.ack.SupportsProfileModelCandidates() {
		if err := checkTypedRequestParams(params, func(p ProfileSaveParams) error {
			if p.Profile.UsesModelCandidates() {
				return Error{RequestID: id, Code: "unsupported_command"}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var use profileUseReply
	if method == ProfilePreflight {
		if err := checkTypedRequestParams(params, func(p ProfilePreflightParams) error {
			use = profileUseReply{method: method, ref: p.Ref}
			return nil
		}); err != nil {
			return err
		}
	}
	if method == WorkflowStart && !attachments {
		if err := checkTypedRequestParams(params, func(p WorkflowStartParams) error {
			if p.SeedAttachment != nil {
				return Error{RequestID: id, Code: "unsupported_command"}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	var turn *turnReply
	if method == methodStartTurn {
		if err := checkTypedRequestParams(params, func(p StartTurnParams) error {
			if h := p.Handoff; h != nil && (h.Context != nil || h.Action != "" || h.ConfirmNew) && !c.ack.SupportsSharedContext() {
				return Error{RequestID: id, Code: "unsupported_command"}
			}
			private := p.NeedsMediaPrivacy(c.ack.SupportsVideoInput(), c.ack.SupportsMediaOutput()) || p.Handoff != nil && p.Handoff.Context != nil
			if private || p.Handoff != nil && p.ProfileRef == nil {
				turn = &turnReply{mediaPrivacy: private}
				if p.SessionID != nil {
					turn.treeID = *p.SessionID
				}
			}
			if p.hasSelection() && !c.ack.supportsTurnSelection() || p.TimeoutMS != nil && !c.ack.supportsTurnDeadline() ||
				p.Handoff != nil && (!c.ack.supportsTurnHandoff() || !c.ack.supportsTurnSelection()) || p.ProfileRef != nil && !c.ack.supportsProfileUse() ||
				p.HasAttachments() && !attachments {
				return Error{RequestID: id, Code: "unsupported_command"}
			}
			if p.ProfileRef != nil {
				use.method = method
			}
			return nil
		}); err != nil {
			return err
		}
	}
	frame, err := encodeFrame(Request{InstanceID: c.ack.InstanceID, RequestID: id, Method: method, Params: params}, sendParams)
	if err != nil {
		return err
	}
	if chunkedUpload(method) && !params.(interface{ mediaReply() mediaReply }).mediaReply().uploadAllowed(c.ack.SupportsImageChunked(), c.ack.SupportsVideoInput()) {
		return Error{RequestID: id, Code: "unsupported_command"}
	}
	if p, ok := params.(interface{ ruleProfile() bool }); ok && p.ruleProfile() && !allowsRuleProfile(c.ack.Capabilities) {
		return Error{RequestID: id, Code: "unsupported_command"}
	}
	if p, ok := params.(interface{ usesWorkflowModel() bool }); ok && p.usesWorkflowModel() &&
		!slices.Contains(c.ack.Capabilities, WorkflowModelSelection) {
		return Error{RequestID: id, Code: "unsupported_command"}
	}
	if lacksOfficialAuth(c.ack.Capabilities, params) || lacksTurnEffort(c.ack.Capabilities, params) {
		return Error{RequestID: id, Code: "unsupported_command"}
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if method == ConfigGet {
		c.privateRequests.Store(id, params.(interface{ configReply() configGetReply }).configReply())
	} else if configCapability(method) == ModelRules {
		c.privateRequests.Store(id, params.(interface{ ruleReply() modelRuleReply }).ruleReply())
	} else if media != "" {
		c.privateRequests.Store(id, params.(interface{ mediaReply() mediaReply }).mediaReply())
	} else if method == WorkspaceDiff {
		c.privateRequests.Store(id, params.(interface{ diffReply() workspaceDiffReply }).diffReply())
	} else if method == WorkspaceGitSummary {
		c.privateRequests.Store(id, workspaceGitSummaryReply{})
	} else if method == OfficialQuotaRead {
		c.privateRequests.Store(id, params)
	} else if executionIndexMethod(method) {
		c.privateRequests.Store(id, params.(interface{ indexReply() executionIndexReply }).indexReply())
	} else if steeringMethod(method) {
		c.privateRequests.Store(id, steering)
	} else if history.IncludeInput || history.IncludeMedia || history.ProfileModelCandidates || history.Steering {
		c.privateRequests.Store(id, history)
	} else if method == TaskHistory {
		c.privateRequests.Store(id, taskHistory)
	} else if shared.method != "" {
		c.privateRequests.Store(id, shared)
	} else if method == GetInteraction && readMedia {
		c.privateRequests.Store(id, interaction)
	} else if turn != nil {
		c.privateRequests.Store(id, *turn)
	} else if method == PrepareHandoff || taskHistoryMethod(method) || sessionManageMethod(method) || method == ListSessions || method == WorkflowStart || workflowControlMethod(method) {
		c.privateRequests.Store(id, method)
	} else if workflowViewMethod(method) {
		c.privateRequests.Store(id, params.(interface{ viewReply() workflowViewReply }).viewReply())
	} else if profiles != "" {
		c.privateRequests.Store(id, params.(profileParams).reply())
	} else if workflows != "" {
		c.privateRequests.Store(id, params.(workflowParams).reply())
	} else if use.method != "" {
		c.privateRequests.Store(id, use)
	}
	if err := c.wire.write(frame, time.Time{}); err != nil {
		c.privateRequests.Delete(id)
		_ = c.Close()
		return err
	}
	return nil
}

// LatestRoot sends a read-only query. Read returns its result or command error.
func (c *Client) LatestRoot(id string, params LatestRootParams) error {
	return c.Send(id, LatestRoot, params)
}

// RootView sends a read-only query. Read returns its result or command error.
func (c *Client) RootView(id string, params RootViewParams) error {
	return c.Send(id, RootView, params)
}

// ListRoots sends a read-only workspace query. Read returns its result or error.
func (c *Client) ListRoots(id string, params ListRootsParams) error {
	return c.Send(id, ListRoots, params)
}

// ListWorkspaces sends a read-only query for one page of workspaces.
func (c *Client) ListWorkspaces(id string, params ListWorkspacesParams) error {
	return c.Send(id, ListWorkspaces, params)
}

// ListSessions sends a read-only query for one page of sessions in a workspace.
func (c *Client) ListSessions(id string, params ListSessionsParams) error {
	return c.Send(id, ListSessions, params)
}

func (c *Client) ModelUsage(id string, params ModelUsageParams) error {
	return c.Send(id, ModelUsage, params)
}
func (c *Client) OfficialQuotaRead(id string, params OfficialQuotaReadParams) error {
	return c.Send(id, OfficialQuotaRead, params)
}

func (c *Client) ProfileUsage(id string, params ProfileUsageParams) error {
	return c.Send(id, ProfileUsage, params)
}

func (c *Client) ListWorkflowRuns(id string, params ListWorkflowRunsParams) error {
	return c.Send(id, ListWorkflowRuns, params)
}

func (c *Client) WorkspaceDiff(id string, params WorkspaceDiffParams) error {
	return c.Send(id, WorkspaceDiff, params)
}

func (c *Client) WorkspaceGitSummary(id string, params WorkspaceGitSummaryParams) error {
	return c.Send(id, WorkspaceGitSummary, params)
}

// RootHistory sends a read-only page query. Read returns its result or error.
func (c *Client) RootHistory(id string, params RootHistoryParams) error {
	return c.Send(id, RootHistory, params)
}

// TaskHistory sends a read-only query for one node at a fixed tree head.
func (c *Client) TaskHistory(id string, params TaskHistoryParams) error {
	return c.Send(id, TaskHistory, params)
}

// HistoryInputRead sends a read-only query for a committed input chunk.
func (c *Client) HistoryInputRead(id string, params HistoryInputReadParams) error {
	return c.Send(id, HistoryInputRead, params)
}

func (c *Client) Subscribe(id, treeID string, afterSeq int64) (*Cursor, error) {
	cursor, err := NewCursor(id, treeID, afterSeq)
	if err != nil {
		return nil, err
	}
	if err := c.Send(id, methodSubscribe, SubscribeParams{TreeID: treeID, AfterSeq: afterSeq}); err != nil {
		return nil, err
	}
	return cursor, nil
}

func (c *Client) Read() (Frame, error) {
	// Turn receipts share a result type. Use the outstanding request to
	// enforce their original frame budget, including the header.
	var frameBytes int
	frame, err := c.wire.readReady(func(body []byte) (Frame, error) {
		frameBytes = len(body) + frameHeaderSize
		return decodeFrame(body)
	})
	if err == nil {
		dedicated := c.wire.logs == logsDedicated
		switch f := frame.(type) {
		case Result:
			method, _ := c.privateRequests.LoadAndDelete(f.RequestID)
			if want, ok := method.(turnReply); ok {
				started, ok := f.Value.(StartTurnResult)
				if !ok || frameBytes > maxReceiptBytes || started.RunID == "" || want.mediaPrivacy && !hexIDPattern.MatchString(started.RunID) ||
					want.treeID != "" && started.TreeID != want.treeID {
					return Error{RequestID: f.RequestID, Code: "run_unresolved"}, nil
				}
				return f, nil
			}
			if want, ok := method.(sharedContextReply); ok {
				if !want.matches(f.Value) || want.method == UpdateSharedContext && frameBytes > maxReceiptBytes {
					if want.method == UpdateSharedContext {
						return Error{RequestID: f.RequestID, Code: "run_unresolved"}, nil
					}
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				return f, nil
			}
			if v, preview := f.Value.(PrepareHandoffResult); preview != (method == PrepareHandoff) || v.Plan != nil {
				return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
			}
			if v, ok := f.Value.(TurnHandoffResult); ok && v.Handoff != nil && (v.Handoff.Reason != "" || v.Handoff.Import != nil) {
				return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
			}
			if page, ok := f.Value.(ListSessionsResult); ok || method == ListSessions {
				if !ok || method != ListSessions || !page.matchesStatus(allowsSessionAgentStatus(c.ack.Capabilities)) {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				return f, nil
			}
			if lacksTurnEffort(c.ack.Capabilities, f.Value) || lacksOfficialAuth(c.ack.Capabilities, f.Value) {
				return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
			}
			if want, ok := method.(interface{ matches(any) bool }); ok {
				if !want.matches(f.Value) || containsVideo(f.Value) && !c.ack.SupportsVideoInput() {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				if v, ok := f.Value.(ProfileGetResult); ok && !c.ack.SupportsProfileModelCandidates() && v.Profile.UsesModelCandidates() {
					return Error{RequestID: f.RequestID, Code: "unsupported_command"}, nil
				}
				return f, nil
			}
			if method == WorkflowStart {
				if _, ok := f.Value.(StartTurnResult); !ok || frameBytes > maxReceiptBytes {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				return f, nil
			}
			if method == WorkflowDecide || method == WorkflowResolveRun {
				if _, ok := f.Value.(Empty); !ok || frameBytes > maxReceiptBytes {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				return f, nil
			}
			if method == RenameRoot || method == DeleteRoot {
				if _, ok := f.Value.(Empty); !ok {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
			}
			switch value := f.Value.(type) {
			case OfficialQuotaReadResult, ConfigGetResult, ModelRuleGetResult, ModelRulePreviewResult, ModelRuleSaveResult,
				ProfileGetResult, ProfilePreflightResult, WorkflowsListResult, WorkflowGetResult, WorkflowWriteResult, WorkflowPreflightResult,
				WorkflowViewResult, WorkflowSubscribeResult, UsagePage, ModelUsagePage, WorkflowRunsPage, MediaUploadResult, MediaUploadBeginResult, MediaUploadChunkResult,
				MediaUploadCommitResult, MediaStatResult, MediaReadResult, MediaExportResult, WorkspaceDiffResult, WorkspaceGitSummaryResult, TaskHistoryResult, ReadSharedContextResult, SteerTurnResult, TurnSteersResult:
				// Private replies belong to their outstanding requests.
				return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
			case HistoryInputReadResult:
				if method == HistoryInputRead {
					return f, nil
				}
			case RootHistoryResult:
				if !dedicated && value.matchesOptions(false, false, c.ack.SupportsModelFallbackNotice(), false, false) {
					return f, nil
				}
			case InteractionResult:
				if !dedicated && len(value.Interaction.Media) == 0 {
					return f, nil
				}
			case Empty:
				return f, nil
			case LogsQueryResult, LogsSubscribeResult:
				if dedicated {
					return f, nil
				}
			default:
				if !dedicated {
					return f, nil
				}
			}
		case Event:
			allowed := c.ack.SupportsProfileModelCandidates() && slices.Contains(c.ack.Capabilities, "tree")
			if !dedicated && (allowed || f.Event.Candidate == nil) &&
				(!allowed || f.Event.Type != CandidateSwitched || f.Event.Candidate != nil) {
				return frame, nil
			}
		case Snapshot:
			if !dedicated {
				return frame, nil
			}
		case WorkflowDeltaFrame:
			if !dedicated && slices.Contains(c.ack.Capabilities, WorkflowsView) {
				return f, nil
			}
		case LogEntry, LogGap:
			if dedicated {
				return frame, nil
			}
		case Error:
			method, _ := c.privateRequests.LoadAndDelete(f.RequestID)
			if want, ok := method.(sharedContextReply); ok {
				if want.method == UpdateSharedContext && frameBytes > maxReceiptBytes {
					return Error{RequestID: f.RequestID, Code: "run_unresolved"}, nil
				}
				f = SafeSharedContextError(f)
			}
			if _, ok := method.(steeringReply); ok {
				f.Detail = ""
			}
			if _, ok := method.(RootHistoryParams); ok {
				method = RootHistory
			}
			if _, ok := method.(TaskHistoryParams); ok {
				method = TaskHistory
			}
			if r, ok := method.(modelRuleReply); ok {
				if r.method == ModelRuleSave && frameBytes > maxReceiptBytes {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				if f.Code == "config_conflict" {
					f = Error{RequestID: f.RequestID, Code: f.Code}
				} else {
					f = SafeProfileUseError(f)
				}
			} else if _, ok := method.(executionIndexReply); ok || method == ListSessions {
				f = SafeIndexError(f)
			} else if _, ok := method.(workspaceDiffReply); ok || method == (workspaceGitSummaryReply{}) {
				if frameBytes+maxRequestID-len(f.RequestID) > MaxPayloadBytes {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				f = SafeWorkspaceDiffError(f)
			} else if want, ok := method.(turnReply); ok {
				if frameBytes > maxReceiptBytes || want.mediaPrivacy && !validStartTurnError(f) || f.Diagnostic != nil {
					return Error{RequestID: f.RequestID, Code: "run_unresolved"}, nil
				}
			} else if want, ok := method.(mediaReply); ok {
				if want.method == MediaRead && frameBytes > MaxPayloadBytes ||
					want.method != MediaRead && want.method != MediaStat && frameBytes > maxReceiptBytes {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				f = SafeProfileUseError(f)
			} else if _, ok := method.(InteractionParams); ok {
				f = SafeProfileUseError(f)
			} else if method == WorkflowStart || method == WorkflowDecide || method == WorkflowResolveRun {
				if frameBytes > maxReceiptBytes {
					return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
				}
				if method == WorkflowStart {
					f = SafeWorkflowStartError(f)
				} else {
					f = SafeWorkflowControlError(f)
				}
			} else if _, ok := method.(workflowReply); ok {
				f = SafeWorkflowError(f)
			} else if _, ok := method.(workflowViewReply); ok {
				f = SafeWorkflowViewError(f)
			} else if f.Diagnostic != nil {
				return Error{RequestID: f.RequestID, Code: "protocol_error"}, nil
			}
			if _, ok := method.(profileReply); ok {
				f = SafeProfileError(f)
			}
			if _, ok := method.(profileUseReply); ok {
				f = SafeProfileUseError(f)
			}
			switch method {
			case RenameRoot, DeleteRoot:
				f = SafeSessionManageError(f)
			case TaskHistory, HistoryInputRead, RootHistory:
				f.Detail = ""
				switch f.Code {
				case "unsupported_command", "instance_changed", "protocol_error", "invalid_result", "receipt_too_large":
				default:
					f.Code = string(historyCode(CommandError(f.Code)))
				}
			}
			if f.RequestID != "" && f.SupportedMajor == nil && f.Code != "version_mismatch" && (!dedicated || f.Detail == "") {
				return f, nil
			}
		}
		err = Error{Code: "protocol_error"}
	}
	_ = c.Close()
	return nil, err
}

func (c *Client) Close() error { return c.wire.Close() }
