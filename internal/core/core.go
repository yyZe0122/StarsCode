// Package core hosts turns and their committed views over local IPC.
package core

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/agent"
	"github.com/yyZe0122/starscode/v2/internal/agentprofile"
	"github.com/yyZe0122/starscode/v2/internal/diagnostics"
	"github.com/yyZe0122/starscode/v2/internal/driver"
	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/localipc/endpoint"
	"github.com/yyZe0122/starscode/v2/internal/platform/proctree"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
	"github.com/yyZe0122/starscode/v2/internal/workflow"
)

const (
	idleTimeout     = 60 * time.Second
	closeGrace      = 3 * time.Second
	coreLockTimeout = 10 * time.Second
)

const errClosing = localipc.CommandError("core_closing")

// Core owns one IPC generation. The caller closes it on process shutdown.
type Core struct {
	endpoint          endpoint.Endpoint
	listener          net.Listener
	pairedDesktop     func(net.Conn) bool
	configDir         string
	ephemeral         bool
	memorySessions    *agent.MemorySessions
	frozenProfiles    *agentprofile.FrozenStore
	workflowSnapshots *workflow.FrozenStore
	media             mediaStore
	instance          string
	server            *localipc.Server
	log               treeLog
	ownedDB           *session.SQLiteStore
	unlockDB          func() error
	diag              *diagnostics.Log
	hashProvider      func(string) diagnostics.ProviderID
	factory           engineFactory
	drivers           driverRegistry
	history           v2DriverRules
	idleFor           time.Duration
	life              context.Context
	cancel            context.CancelFunc
	cutoff            *shutdownCutoff
	bindInteractions  func(*scheduledCall, *driver.TurnOptions)
	codexPolicy       func(context.Context) error
	anonymousHTTP     http.RoundTripper

	mu             sync.Mutex
	closing        bool
	deadline       time.Time
	active         int
	maintenance    int
	idle           *time.Timer
	idleEpoch      uint64
	conns          map[net.Conn]struct{}
	rootAdmissions map[string]int // pending turn admission by root worktree ID, -1 during removal
	workspaces     []*workspace
	trees          map[string]*turnTree
	treeCache      *idleTreeCache
	workers        sync.WaitGroup
	done           chan struct{}
	closeErr       error
	shutdownErr    error
	inspections    []*inspection
	cliPreview     *cliUpdatePlan
	installing     string
	turns          map[*turn]struct{}
	ready          []slotGrant
	slots          int
	slotLimit      int

	configMu           sync.Mutex
	officialModels     map[string]*officialModelReport
	inspectionRevision string
	quotaGeneration    uint64
	quotas             map[string]quotaEntry
	quotaQueries       map[string]context.CancelFunc
	snapshot           *providerconfig.Snapshot
	inUse              map[*providerconfig.Snapshot]snapshotUse
	savedCreds         providerconfig.SavedCredentials
	configKey          [32]byte
	runtimeRevision    string

	worktreeTests worktreeTestHooks
}

// shutdownCutoff keeps terminal writes independent of run cancellation and
// exposes the same shutdown deadline to writes already in progress.
type shutdownCutoff struct {
	core *Core
	done chan struct{}
}

func (ctx *shutdownCutoff) Deadline() (time.Time, bool) {
	ctx.core.mu.Lock()
	defer ctx.core.mu.Unlock()
	return ctx.core.deadline, ctx.core.closing
}

func (ctx *shutdownCutoff) Done() <-chan struct{} { return ctx.done }
func (ctx *shutdownCutoff) Value(any) any         { return nil }

func (ctx *shutdownCutoff) Err() error {
	select {
	case <-ctx.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

type startOptions struct {
	listen        func(context.Context, endpoint.Endpoint) (net.Listener, error)
	log           treeLog
	factory       engineFactory
	drivers       []driverAdapter
	history       v2DriverRules
	idleFor       time.Duration
	worktreeTests worktreeTestHooks
	codexPolicy   func(context.Context) error
	anonymousHTTP http.RoundTripper
}

// Start takes ownership of the endpoint. ctx applies only to startup.
func Start(ctx context.Context, configDir string) (*Core, error) {
	return start(ctx, configDir, startOptions{})
}

func start(ctx context.Context, configDir string, options startOptions) (*Core, error) {
	drivers, err := newDriverRegistry(append(builtinDriverAdapters(), options.drivers...)...)
	if err != nil {
		return nil, err
	}
	ep, err := endpoint.Resolve(configDir)
	if err != nil {
		return nil, err
	}
	if options.listen == nil {
		options.listen = endpoint.Listen
	}
	if options.idleFor == 0 {
		options.idleFor = idleTimeout
	}
	listener, err := options.listen(ctx, ep)
	if err != nil {
		return nil, err
	}
	c, err := assembleCore(ctx, ep.ConfigDir(), drivers, options, false)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	c.endpoint, c.listener = ep, listener
	c.pairedDesktop = func(conn net.Conn) bool { return verifyDesktopPeer(ep, conn) }
	c.workers.Add(1)
	cleanup := !c.ephemeral && c.log.Persistent()
	if cleanup {
		c.workers.Add(1)
	}
	c.mu.Lock()
	c.armIdleLocked()
	c.mu.Unlock()
	go c.accept()
	if cleanup {
		go c.cleanArchivedSessions()
	}
	return c, nil
}

func assembleCore(ctx context.Context, configDir string, drivers driverRegistry, options startOptions, ephemeral bool) (*Core, error) {
	if options.factory == nil {
		options.factory = openNative
	}
	instance := session.NewID()
	var owned *session.SQLiteStore
	var unlock func() error
	if options.log == nil {
		// Only the owner of the database may recover commands. Injected
		// journals are caller-owned and may be shared by several views.
		defer func() {
			if owned != nil {
				_ = owned.Close()
			}
			if unlock != nil {
				_ = unlock()
			}
		}()
		var err error
		if !ephemeral {
			// The previous listener can be gone while writes still settle.
			wait, cancel := context.WithTimeout(ctx, coreLockTimeout)
			unlock, err = session.LockCore(wait, configDir)
			cancel()
			if err != nil {
				return nil, err
			}
		}
		owned, err = session.OpenSQLite(ctx, configDir, ephemeral)
		if err != nil {
			return nil, err
		}
		if _, err := owned.RecoverCommands(ctx, instance); err != nil {
			return nil, err
		}
		options.log = owned
	}
	c := &Core{
		ownedDB: owned, unlockDB: unlock,
		configDir: configDir, ephemeral: ephemeral, instance: instance, log: options.log,
		factory: options.factory, drivers: drivers, idleFor: options.idleFor, done: make(chan struct{}),
		conns: make(map[net.Conn]struct{}), trees: make(map[string]*turnTree),
		turns:         make(map[*turn]struct{}),
		worktreeTests: options.worktreeTests, codexPolicy: options.codexPolicy,
		anonymousHTTP: options.anonymousHTTP,
		hashProvider:  diagnostics.NewProviderHasher(),
	}
	c.history = maps.Clone(publishedV2DriverRules)
	maps.Copy(c.history, options.history)
	if ephemeral {
		c.memorySessions = agent.NewMemorySessions()
		c.media = session.NewMemoryMediaStore()
	} else {
		store, err := session.OpenMediaStore(configDir)
		if err != nil {
			return nil, err
		}
		c.media = store
		c.bindInteractions = c.interactionOptions
	}
	rand.Read(c.configKey[:])
	c.inUse = make(map[*providerconfig.Snapshot]snapshotUse)
	mode := localipc.ModePersistent
	if ephemeral {
		mode = localipc.ModeEphemeral
	}
	server, err := localipc.NewServer(c.instance, mode, localipc.Groups(), c, c.log.Database())
	if err != nil {
		return nil, err
	}
	c.server = server
	if !ephemeral && c.log.Persistent() && c.log.Database().Persistent() {
		c.treeCache = &idleTreeCache{}
		server.SetTreePin(c.pinSubscription)
	}
	c.cutoff = &shutdownCutoff{core: c, done: make(chan struct{})}
	life := proctree.WithTeardownContextSource(context.Background(), func() context.Context { return c.cutoff })
	c.life, c.cancel = context.WithCancel(life)
	if ephemeral {
		c.frozenProfiles = agentprofile.NewMemoryFrozenStore()
		c.workflowSnapshots = workflow.NewMemoryFrozenStore()
		c.diag = diagnostics.NewMemoryLog()
	} else {
		c.frozenProfiles = agentprofile.NewPersistentFrozenStore(c.configDir)
		c.workflowSnapshots = workflow.NewPersistentFrozenStore(c.configDir)
		// Storage failure disables diagnostics for this generation only.
		c.diag, _ = diagnostics.OpenLog(c.configDir)
	}
	c.recordDiagnostic(diagnostics.Info, diagnostics.CoreStart, diagnostics.OK, diagnostics.Fields{})
	owned, unlock = nil, nil
	return c, nil
}

func (c *Core) InstanceID() string          { return c.instance }
func (c *Core) Endpoint() endpoint.Endpoint { return c.endpoint }

// Wait returns the result of the single shutdown.
func (c *Core) Wait() error {
	<-c.done
	return c.closeErr
}

// Close begins shutdown if necessary, then waits for its shared result.
func (c *Core) Close() error {
	c.mu.Lock()
	c.closeLocked(nil)
	c.mu.Unlock()
	return c.Wait()
}

func (c *Core) accept() {
	defer c.workers.Done()
	for {
		conn, err := c.listener.Accept()
		if err != nil {
			if errors.Is(err, endpoint.ErrIdentityMismatch) {
				continue
			}
			c.mu.Lock()
			c.closeLocked(err)
			c.mu.Unlock()
			return
		}
		c.mu.Lock()
		if c.closing {
			c.mu.Unlock()
			_ = conn.Close()
			return
		}
		c.conns[conn] = struct{}{}
		c.beginLocked()
		c.mu.Unlock()
		go c.serve(conn)
	}
}

func (c *Core) serve(conn net.Conn) {
	defer c.endActivity()
	reason := c.server.Serve(conn)
	c.mu.Lock()
	quick := reason == localipc.ErrDesktopUpdateExitIfIdle && c.updateIdleLocked(conn)
	if quick {
		// Retain the connection's activity while checking the process and
		// files. Even a short-lived admission invalidates this one chance.
		epoch := c.idleEpoch
		c.mu.Unlock()
		paired := c.pairedDesktop(conn)
		c.mu.Lock()
		quick = paired && epoch == c.idleEpoch && c.updateIdleLocked(conn)
	}
	delete(c.conns, conn)
	last := len(c.conns) == 0
	if c.ephemeral || quick {
		c.closeLocked(nil)
	}
	c.mu.Unlock()
	if last && !c.ephemeral && !quick {
		// Keep this activity registered across the gap between receipt
		// registration and the start of the write's host goroutine.
		_ = c.server.WaitWrites(context.Background())
	}
}

func (c *Core) updateIdleLocked(conn net.Conn) bool {
	_, registered := c.conns[conn]
	return !c.closing && !c.ephemeral && registered && len(c.conns) == 1 &&
		c.active == 1 && len(c.turns) == 0 && c.maintenance == 0 && c.server.WritesIdle()
}

func (c *Core) beginActivity() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing {
		return false
	}
	c.beginLocked()
	return true
}

func (c *Core) beginLocked() {
	c.workers.Add(1)
	c.active++
	c.idleEpoch++
	c.disarmIdleLocked()
}

func (c *Core) endActivity() {
	c.mu.Lock()
	c.active--
	idle := c.active == 0 && !c.closing && !c.ephemeral
	if idle {
		c.maintenance++
	}
	c.armIdleLocked()
	c.mu.Unlock()
	if idle {
		if err := c.log.Database().CheckpointTruncate(c.life); err != nil {
			c.cleanupWarning("")
		}
		c.endMaintenance()
	}
	c.workers.Done()
}

func (c *Core) endMaintenance() {
	c.mu.Lock()
	c.maintenance--
	c.mu.Unlock()
}

func (c *Core) armIdleLocked() {
	if c.closing || c.active != 0 {
		return
	}
	c.idleEpoch++
	epoch := c.idleEpoch
	c.idle = time.AfterFunc(c.idleFor, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if !c.closing && c.active == 0 && c.idleEpoch == epoch {
			c.closeLocked(nil)
		}
	})
}

func (c *Core) disarmIdleLocked() {
	if c.idle != nil {
		c.idle.Stop()
		c.idle = nil
	}
}

func (c *Core) closeLocked(cause error) {
	if c.closing {
		return
	}
	c.closing = true
	trigger := time.Now()
	defaultDeadline := trigger.Add(closeGrace)
	c.deadline = defaultDeadline
	c.disarmIdleLocked()
	conns := make([]net.Conn, 0, len(c.conns))
	for conn := range c.conns {
		conns = append(conns, conn)
	}
	for run := range c.turns {
		c.expireCallLocked(run.root, trigger)
		c.cancelCallLocked(run.root, cancelClosing, driver.Cancellation{At: trigger, Cause: context.Canceled})
		for _, call := range run.calls {
			if prior := call.cleanup.deadline; !call.retired && !prior.IsZero() && prior.Before(c.deadline) {
				c.deadline = prior
			}
		}
	}
	for run := range c.turns {
		for _, call := range run.calls {
			if !call.retired {
				call.cleanup.tightenLocked(c.deadline)
			}
		}
	}
	engines := make([]engineShutdown, 0, len(c.workspaces))
	for _, w := range c.workspaces {
		if w.engine != nil {
			engines = append(engines, engineShutdown{w.engine, c.deadline})
		}
	}
	c.ready = nil
	c.cancel()
	timer := time.AfterFunc(time.Until(c.deadline), func() { close(c.cutoff.done) })
	go c.shutdown(cause, c.deadline, timer, conns, engines)
}

type shutdownResult struct {
	err    error
	doneAt time.Time
}

type engineShutdown struct {
	engine   workspaceEngine
	deadline time.Time
}

func (c *Core) shutdown(cause error, deadline time.Time, timer *time.Timer, conns []net.Conn, engines []engineShutdown) {
	jobs := 1 + len(conns) + len(engines)
	results := make(chan shutdownResult, jobs)
	runJob := func(job func() error) {
		err := job()
		results <- shutdownResult{err: err, doneAt: time.Now()}
	}
	storageClosed := make(chan struct{})
	go runJob(func() error {
		defer close(storageClosed)
		var err error
		if c.listener != nil {
			err = c.listener.Close()
		}
		c.workers.Wait()
		// An accepted write may outlive its connection and the caller of
		// Close. Finish storage cleanup even if collectShutdown times out.
		err = errors.Join(err, c.server.WaitWrites(context.Background()))
		if c.ownedDB != nil {
			err = errors.Join(err, c.ownedDB.CheckpointTruncate(context.Background()), c.ownedDB.Close())
		}
		if c.memorySessions != nil {
			err = errors.Join(err, c.memorySessions.Close())
		}
		return err
	})
	for _, conn := range conns {
		go runJob(func() error {
			err := conn.Close()
			if errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		})
	}
	for _, engine := range engines {
		go runJob(func() error { return engine.engine.CloseBy(engine.deadline) })
	}
	closeErr := collectShutdown(deadline, jobs, results, c.cutoff.Done())
	c.mu.Lock()
	c.closeErr = errors.Join(cause, closeErr, c.shutdownErr)
	c.mu.Unlock()
	c.stopDiagnostics(c.closeErr)
	timer.Stop()
	if c.unlockDB != nil {
		select {
		case <-storageClosed:
			c.closeErr = errors.Join(c.closeErr, c.unlockDB())
		default:
			// Timed out. Publish the deadline error now, but keep the lock
			// until the last writer and the database have actually closed.
			close(c.done)
			<-storageClosed
			_ = c.unlockDB()
			return
		}
	}
	close(c.done)
}

func collectShutdown(deadline time.Time, jobs int, results <-chan shutdownResult, cutoff <-chan struct{}) error {
	var closeErr error
	completed := 0
	timedOut := false
	record := func(result shutdownResult) {
		completed++
		closeErr = errors.Join(closeErr, result.err)
		if result.doneAt.After(deadline) {
			timedOut = true
		}
	}
collect:
	for completed < jobs {
		select {
		case result := <-results:
			record(result)
		case <-cutoff:
			for completed < jobs {
				select {
				case result := <-results:
					record(result)
				default:
					timedOut = true
					break collect
				}
			}
		}
	}
	if timedOut && !errors.Is(closeErr, context.DeadlineExceeded) {
		closeErr = errors.Join(closeErr, fmt.Errorf("core shutdown: %w", context.DeadlineExceeded))
	}
	return closeErr
}

func (c *Core) recordShutdownError(err error) bool {
	if err == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.closing {
		return false
	}
	c.shutdownErr = errors.Join(c.shutdownErr, err)
	return true
}

func commandError(code localipc.CommandError, err error) error {
	return fmt.Errorf("%w: %w", code, err)
}
