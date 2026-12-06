package pluginhost_test

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/shared/clock"
)

type dummyPlugin struct {
	simulsysv1.UnimplementedProblemPluginServiceServer
	id      string
	version string
	mode    string
	caps    []string
}

func (d *dummyPlugin) PluginID() string          { return d.id }
func (d *dummyPlugin) Version() string           { return d.version }
func (d *dummyPlugin) PluginAPIVersion() string  { return "v1" }
func (d *dummyPlugin) ExecutionMode() string     { return d.mode }
func (d *dummyPlugin) BaseCapabilities() []string { return d.caps }

func TestRegistry_ThreeStateCircuitBreaker_AndSingleProbe(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	var stateChanges atomic.Int32

	reg := pluginhost.NewRegistry([]string{"ext.cb"})
	reg.SetClock(clk)
	reg.SetOnStateChange(func() { stateChanges.Add(1) })
	reg.RegisterAvailable(&dummyPlugin{
		id:      "ext.cb",
		version: "1.0.0",
		mode:    "single_shot",
		caps:    []string{"plugin:ext.cb@^1.0"},
	})

	// Initially closed and advertising capability.
	if st, errs := reg.CircuitStats("ext.cb", "1.0.0"); st != "closed" || errs != 0 {
		t.Fatalf("expected closed/0, got %s/%d", st, errs)
	}
	if !slices.Contains(reg.EnabledCapabilities(), "plugin:ext.cb@^1.0") {
		t.Fatalf("expected capability advertised when closed, got %v", reg.EnabledCapabilities())
	}

	// 2 infra failures stay closed; 3rd opens circuit and removes capability + triggers urgent heartbeat callback.
	reg.RecordInfraFailure("ext.cb", "1.0.0", "TRANSIENT_INFRA_ERROR")
	reg.RecordInfraFailure("ext.cb", "1.0.0", "PLUGIN_TIMEOUT")
	if st, errs := reg.CircuitStats("ext.cb", "1.0.0"); st != "closed" || errs != 2 {
		t.Fatalf("expected closed/2 before threshold, got %s/%d", st, errs)
	}
	beforeChanges := stateChanges.Load()
	reg.RecordInfraFailure("ext.cb", "1.0.0", "PLUGIN_CRASH")

	if st, errs := reg.CircuitStats("ext.cb", "1.0.0"); st != "open" || errs != 3 {
		t.Fatalf("expected open/3 after threshold, got %s/%d", st, errs)
	}
	if stateChanges.Load() <= beforeChanges {
		t.Fatal("expected onStateChange callback on transition to open")
	}
	// Capability MUST be removed while open, while PluginInfo reports circuit_state="open".
	if slices.Contains(reg.EnabledCapabilities(), "plugin:ext.cb@^1.0") {
		t.Fatalf("expected capability removed when open, got %v", reg.EnabledCapabilities())
	}
	infos := reg.EnabledPluginInfos()
	if len(infos) != 1 || infos[0].GetCircuitState() != "open" {
		t.Fatalf("expected PluginInfo with circuit_state=open, got %+v", infos)
	}
	if _, ok := reg.AcquireExecution("ext.cb", "1.0.0"); ok {
		t.Fatal("expected AcquireExecution rejected while circuit is open")
	}

	// Before 30s cooldown: even if health is SERVING, TryEnterHalfOpen keeps it open.
	clk.Advance(29 * time.Second)
	if reg.TryEnterHalfOpen("ext.cb", "1.0.0", true) {
		t.Fatal("expected circuit to remain open before 30s cooldown")
	}

	// At 30s cooldown, if health is NOT serving, MUST remain open!
	clk.Advance(1 * time.Second)
	if reg.TryEnterHalfOpen("ext.cb", "1.0.0", false) {
		t.Fatal("expected circuit to remain open when health probe is not SERVING")
	}

	// At 30s cooldown AND health SERVING -> transitions to half_open and re-advertises capability!
	beforeChanges = stateChanges.Load()
	if !reg.TryEnterHalfOpen("ext.cb", "1.0.0", true) {
		t.Fatal("expected transition to half_open after 30s cooldown + SERVING")
	}
	if st, _ := reg.CircuitStats("ext.cb", "1.0.0"); st != "half_open" {
		t.Fatalf("expected half_open, got %s", st)
	}
	if stateChanges.Load() <= beforeChanges {
		t.Fatal("expected onStateChange callback on transition to half_open")
	}
	if !slices.Contains(reg.EnabledCapabilities(), "plugin:ext.cb@^1.0") {
		t.Fatalf("expected capability re-advertised in half_open, got %v", reg.EnabledCapabilities())
	}

	// Half-open admits ONLY ONE single probe call concurrently!
	h1, ok := reg.AcquireExecution("ext.cb", "1.0.0")
	if !ok {
		t.Fatal("expected first half_open probe call to be admitted")
	}
	if _, ok2 := reg.AcquireExecution("ext.cb", "1.0.0"); ok2 {
		t.Fatal("expected concurrent second call during half_open probe to be rejected")
	}

	// Probe fails -> immediately returns to open and removes capability again!
	h1.RecordInfraFailure("PLUGIN_CRASH")
	h1.Release()
	if st, _ := reg.CircuitStats("ext.cb", "1.0.0"); st != "open" {
		t.Fatalf("expected half_open probe failure to re-open circuit, got %s", st)
	}
	if slices.Contains(reg.EnabledCapabilities(), "plugin:ext.cb@^1.0") {
		t.Fatalf("expected capability removed again on half_open failure, got %v", reg.EnabledCapabilities())
	}

	// Another 30s cooldown + SERVING -> half_open -> probe SUCCEEDS -> closed!
	clk.Advance(30 * time.Second)
	if !reg.TryEnterHalfOpen("ext.cb", "1.0.0", true) {
		t.Fatal("expected second half_open transition")
	}
	h2, ok := reg.AcquireExecution("ext.cb", "1.0.0")
	if !ok {
		t.Fatal("expected second half_open probe admitted")
	}
	h2.RecordSuccess()
	h2.Release()

	if st, errs := reg.CircuitStats("ext.cb", "1.0.0"); st != "closed" || errs != 0 {
		t.Fatalf("expected closed/0 after half_open success, got %s/%d", st, errs)
	}
	if !slices.Contains(reg.EnabledCapabilities(), "plugin:ext.cb@^1.0") {
		t.Fatalf("expected capability advertised after recovery to closed, got %v", reg.EnabledCapabilities())
	}

	// Ensure LookupEnabled uses proper semver comparison (1.10.0 > 1.2.0).
	reg2 := pluginhost.NewRegistry([]string{"ext.ver"})
	reg2.RegisterAvailable(&dummyPlugin{id: "ext.ver", version: "1.2.0", mode: "single_shot"})
	reg2.RegisterAvailable(&dummyPlugin{id: "ext.ver", version: "1.10.0", mode: "single_shot"})
	_, ver, ok := reg2.LookupEnabled("ext.ver", "1.0.0")
	if !ok || ver != "1.10.0" {
		t.Fatalf("expected semver highest 1.10.0, got ok=%v ver=%q", ok, ver)
	}

	_ = context.Background()
}
