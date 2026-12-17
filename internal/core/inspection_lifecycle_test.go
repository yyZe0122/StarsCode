package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/yyZe0122/starscode/v2/internal/localipc"
	"github.com/yyZe0122/starscode/v2/internal/providerconfig"
	"github.com/yyZe0122/starscode/v2/internal/session"
)

func mustBeginInspection(t *testing.T, c *Core, ctx context.Context, id string, timeoutMS int) *inspection {
	t.Helper()
	i, err := c.beginInspection(ctx, id, timeoutMS)
	if err != nil {
		t.Fatal(err)
	}
	return i
}

func TestInspectionAdmission(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		c := startTestCore(t, dir, newTestListener(), session.NewMemoryTreeLog(), memoryFactory)
		busy := func(id string) {
			t.Helper()
			start := time.Now()
			_, err := c.beginInspection(t.Context(), id, 0)
			requireCode(t, err, "inspection_busy")
			if !time.Now().Equal(start) {
				t.Fatal("inspection waited for a slot")
			}
		}
		// Refresh needs no configuration and cannot collide with a real ID.
		defer mustBeginInspection(t, c, t.Context(), "", 0).end()
		busy("")
		defer mustBeginInspection(t, c, t.Context(), "model_metadata_refresh", 0).end()
		busy("model_metadata_refresh")
		defer mustBeginInspection(t, c, t.Context(), "a", 0).end()
		defer mustBeginInspection(t, c, t.Context(), "b", 0).end()
		busy("c")
		if c.active != 4 || c.idle != nil || c.slots != 0 || c.snapshot != nil {
			t.Fatal("inspection activity changed scheduling or loaded a snapshot")
		}
		other := startTestCore(t, dir, newTestListener(), session.NewMemoryTreeLog(), memoryFactory)
		defer mustBeginInspection(t, other, t.Context(), "a", 0).end()
	})
}

func TestInspectionEphemeral(t *testing.T) {
	c, conn, err := StartEphemeral(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	defer conn.Close()
	for _, id := range []string{"", "work"} {
		_, err := c.beginInspection(t.Context(), id, 0)
		requireCode(t, err, "unsupported_command")
	}
}

func TestInspectionDeadlinesAndShutdown(t *testing.T) {
	dir := t.TempDir()
	synctest.Test(t, func(t *testing.T) {
		c := startTestCore(t, dir, newTestListener(), session.NewMemoryTreeLog(), memoryFactory)
		for _, ms := range []int{-1, 10001} {
			_, err := c.beginInspection(t.Context(), "work", ms)
			requireCode(t, err, "protocol_error")
		}
		for ms, want := range map[int]time.Duration{1: time.Millisecond, 0: 5 * time.Second, 10000: 10 * time.Second} {
			start := time.Now()
			i := mustBeginInspection(t, c, t.Context(), "work", ms)
			<-i.ctx.Done()
			requireCode(t, i.interrupted(), "deadline_exceeded")
			if time.Since(start) != want {
				t.Fatalf("timeout %d expired after %v", ms, time.Since(start))
			}
			i.end()
		}
		// An earlier connection deadline also covers config lookup.
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		early := mustBeginInspection(t, c, ctx, "work", 10000)
		<-ctx.Done()
		synctest.Wait()
		_, _, err := early.target("")
		requireCode(t, err, "deadline_exceeded")
		early.end()
		if c.active != 0 || c.idle == nil {
			t.Fatal("expired inspections retained activity")
		}
		i := mustBeginInspection(t, c, t.Context(), "", 0)
		closed := make(chan error, 1)
		go func() { closed <- c.Close() }()
		<-i.ctx.Done()
		synctest.Wait()
		requireCode(t, i.interrupted(), errClosing)
		_, err = c.beginInspection(t.Context(), "new", 0)
		requireCode(t, err, errClosing)
		if len(closed) != 0 {
			t.Fatal("shutdown returned before the inspection finished cleanup")
		}
		i.end()
		if err := <-closed; err != nil || c.active != 0 || len(c.inspections) != 0 {
			t.Fatalf("inspection shutdown did not drain: %v", err)
		}
	})
}

func TestInspectionIndependentOfTurnAndSave(t *testing.T) {
	dir, native, other := configHome(t), t.TempDir(), t.TempDir()
	writeTaskTreeConfig(t, dir, "https://before.invalid", schedulerChat(1, 3, 16, 32))
	synctest.Test(t, func(t *testing.T) {
		d := &interactionDriver{calls: make(chan interactionInvocation, 1)}
		c := startRegistryCore(t, dir, startOptions{
			log: session.NewMemoryTreeLog(), factory: memoryFactory,
			drivers: []driverAdapter{testAdapter("ledger", d)}, history: interactionHistory,
		})
		first, err := c.StartTurn(localipc.StartTurnParams{Workspace: native, Input: "seed"})
		if err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		requireStatus(t, c, localipc.RunParams(first), completed)
		run, call := openInteractionRoot(t, c, d, localipc.StartTurnParams{Workspace: other})
		before := currentView(t, c).SavedRevision
		snapshot := c.snapshot
		ctx, disconnect := context.WithCancelCause(t.Context())
		i := mustBeginInspection(t, c, ctx, "test", 0)
		target, saved, err := i.target(before)
		if err != nil || saved != before || target.HTTP == nil {
			t.Fatal("inspection could not start alongside a busy turn")
		}
		paths := c.inspectionWorkspaces()
		for _, path := range []string{native, other} {
			real, _, _, err := resolveWorkspace(path)
			if err != nil || !slices.Contains(paths, real) {
				t.Fatal("missing cached or active workspace exclusion")
			}
		}
		if !c.configMu.TryLock() {
			t.Fatal("inspection kept the configuration lock")
		}
		c.configMu.Unlock()
		updated, err := c.ConfigApply(localipc.ConfigApplyParams{ExpectedRevision: before, Ops: []providerconfig.Operation{{
			Op: "put_provider", ProviderID: "test", Fields: providerconfig.Fields{"options": providerconfig.Fields{"baseURL": "https://after.invalid"}},
		}}})
		if err != nil || updated.ConfigWrite.RestartRequired || target.HTTP.BaseURL != "https://before.invalid" {
			t.Fatal("save blocked or changed an inspection in progress")
		}
		disconnect(errors.New("private disconnect cause"))
		<-i.ctx.Done()
		if i.interrupted() != localipc.CommandError("cancelled") {
			t.Fatal("disconnect did not return a fixed cancellation code")
		}
		_, err = c.beginInspection(t.Context(), "test", 0)
		requireCode(t, err, "inspection_busy")
		i.end()
		_, err = c.beginInspection(ctx, "test", 0)
		requireCode(t, err, "cancelled")
		next := mustBeginInspection(t, c, t.Context(), "test", 0)
		defer next.end()
		target, saved, err = next.target("")
		if err != nil || saved != updated.ConfigWrite.SavedRevision || target.HTTP == nil || target.HTTP.BaseURL != "https://after.invalid" {
			t.Fatal("new inspection did not use the saved declaration")
		}
		if c.inUse[snapshot].revision != before || c.runtimeRevision != "" || c.slots != 1 || c.slotLimit != 1 || len(c.ready) != 0 || call.ctx.Err() != nil {
			t.Fatal("inspection changed the running snapshot, execution slot or turn")
		}
		call.finish <- struct{}{}
		synctest.Wait()
		requireStatus(t, c, localipc.RunParams(run), completed)
	})
}

func TestInspectionSavedInputsAndFailures(t *testing.T) {
	dir := configHome(t)
	const key = "STARSCODE_TEST_INSPECTION_KEY"
	t.Setenv(key, "")
	writeSelectionConfig(t, dir, `{"model":"main/m","provider":{
		"main":{"options":{"baseURL":"https://main.invalid","apiKey":"{file:private-path}"}},
		"work":{"options":{"baseURL":"https://work.invalid","apiKey":"{env:STARSCODE_TEST_INSPECTION_KEY}"}},
		"cli":{"driver":"codex","executable":"codex"}
	}}`)
	if err := os.WriteFile(filepath.Join(dir, providerconfig.EnvFilename), []byte(key+"=old"), 0600); err != nil {
		t.Fatal(err)
	}
	c := startTestCore(t, dir, newTestListener(), session.NewMemoryTreeLog(), memoryFactory)
	before := currentView(t, c).SavedRevision
	i := mustBeginInspection(t, c, t.Context(), "work", 0)
	defer i.end()
	written := make(chan localipc.ConfigWriteResult, 1)
	go func() {
		result, err := c.CredentialSet(localipc.CredentialSetParams{ExpectedRevision: before, Key: key, Value: "new",
			Target: providerconfig.CredentialTarget{ProviderID: "work", Field: "apiKey"}})
		if err != nil {
			t.Error(err)
		}
		written <- result
	}()
	target, revision, err := i.target("")
	after := (<-written).ConfigWrite.SavedRevision
	if err != nil || target.HTTP == nil || before == after || after == "" ||
		!(revision == before && target.HTTP.APIKey == "old" || revision == after && target.HTTP.APIKey == "new") {
		t.Fatal("credential and revision came from different reads")
	}
	cli := mustBeginInspection(t, c, t.Context(), "cli", 0)
	defer cli.end()
	target, revision, err = cli.target(after)
	if err != nil || revision != after || target.Official == nil || target.Official.ID() != "cli" {
		t.Fatal("official lookup required the main credential")
	}
	check := func(id, expected, wantRevision string, want error) {
		t.Helper()
		op := mustBeginInspection(t, c, t.Context(), id, 0)
		defer op.end()
		got, rev, err := op.target(expected)
		if got != (providerconfig.InspectionTarget{}) || rev != wantRevision || !errors.Is(err, want) {
			t.Fatalf("expected only the fixed failure %v and its applicable revision", want)
		}
	}
	check("absent", before, "", localipc.CommandError("config_conflict"))
	check("absent", after, "", localipc.CommandError("unknown_provider"))
	check("main", after, after, providerconfig.ErrCredentialUnavailable)
	writeSelectionConfig(t, dir, `{"model":"private-marker"`)
	check("main", after, "", localipc.CommandError("config_conflict"))
	check("main", "", currentView(t, c).SavedRevision, providerconfig.ErrInvalid)
	if err := os.Mkdir(filepath.Join(dir, providerconfig.LocalFilename), 0700); err != nil {
		t.Fatal(err)
	}
	check("main", "", "", localipc.CommandError("config_unsafe"))
	if c.snapshot != nil || c.runtimeRevision != "" {
		t.Fatal("inspection pinned a runtime snapshot")
	}
}
