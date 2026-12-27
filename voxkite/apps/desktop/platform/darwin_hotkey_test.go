//go:build darwin && cgo

package platform

import (
	"testing"
)

const (
	hotkeyTestKeyDown      = 1
	hotkeyTestKeyUp        = 2
	hotkeyTestFlagsChanged = 3

	hotkeyTestMaskShift   uint64 = 0x00020000
	hotkeyTestMaskControl uint64 = 0x00040000
	hotkeyTestMaskOption  uint64 = 0x00080000
	hotkeyTestMaskCommand uint64 = 0x00100000
	hotkeyTestMaskFn      uint64 = 0x00800000

	hotkeyTestKeyRightOption  = 61
	hotkeyTestKeyRightCommand = 54
	hotkeyTestKeySpace        = 49
	hotkeyTestKeyReturn       = 36
)

func newSimulatedHotkeyProvider(t *testing.T, cfg HotkeyConfig) *darwinHotkeyProvider {
	t.Helper()
	p := newDarwinHotkeyProvider()
	var pttSpec, toggleSpec HotkeySpec
	var err error
	if cfg.PTTEnabled {
		pttSpec, err = ParseHotkeySpec(cfg.PTTHotkey)
		if err != nil {
			t.Fatalf("parse PTT: %v", err)
		}
	}
	if cfg.ToggleEnabled {
		toggleSpec, err = ParseHotkeySpec(cfg.ToggleHotkey)
		if err != nil {
			t.Fatalf("parse Toggle: %v", err)
		}
	}
	p.mu.Lock()
	p.cfg = cfg
	p.hasConfig = true
	p.pttSpec = pttSpec
	p.toggleSpec = toggleSpec
	p.registered = true
	p.mu.Unlock()
	t.Cleanup(func() {
		p.mu.Lock()
		p.registered = false
		p.closed = true
		p.mu.Unlock()
	})
	return p
}

func drainSimulatedHotkeyEvents(p *darwinHotkeyProvider) []HotkeyEvent {
	var out []HotkeyEvent
	for {
		select {
		case ev := <-p.events:
			out = append(out, ev)
		default:
			return out
		}
	}
}

func defaultSharedHotkeyConfig() HotkeyConfig {
	return HotkeyConfig{
		PTTHotkey:     "RightOption",
		ToggleHotkey:  "Option+Space",
		PTTEnabled:    true,
		ToggleEnabled: true,
	}
}

func TestHotkeyRightOptionPTTAndOptionSpaceToggleSequence(t *testing.T) {
	p := newSimulatedHotkeyProvider(t, defaultSharedHotkeyConfig())
	p.handleCGEvent(hotkeyTestFlagsChanged, hotkeyTestKeyRightOption, hotkeyTestMaskOption)
	p.handleCGEvent(hotkeyTestKeyDown, hotkeyTestKeySpace, hotkeyTestMaskOption)
	p.handleCGEvent(hotkeyTestKeyUp, hotkeyTestKeySpace, hotkeyTestMaskOption)
	p.handleCGEvent(hotkeyTestFlagsChanged, hotkeyTestKeyRightOption, 0)

	got := drainSimulatedHotkeyEvents(p)
	want := []struct {
		kind    HotkeyEventKind
		binding string
	}{
		{HotkeyEventPTTDown, "RightOption"},
		{HotkeyEventToggle, "Option+Space"},
		{HotkeyEventPTTUp, "RightOption"},
	}
	if len(got) != len(want) {
		t.Fatalf("events=%+v, want %d events", got, len(want))
	}
	for i, w := range want {
		if got[i].Kind != w.kind || got[i].Binding != w.binding {
			t.Fatalf("event[%d]=%+v, want kind=%s binding=%s", i, got[i], w.kind, w.binding)
		}
	}
}

func TestHotkeyComboRejectsExtraModifiers(t *testing.T) {
	p := newSimulatedHotkeyProvider(t, defaultSharedHotkeyConfig())
	for _, extra := range []uint64{
		hotkeyTestMaskShift,
		hotkeyTestMaskControl,
		hotkeyTestMaskCommand,
		hotkeyTestMaskFn,
	} {
		p.handleCGEvent(hotkeyTestKeyDown, hotkeyTestKeySpace, hotkeyTestMaskOption|extra)
		if evs := drainSimulatedHotkeyEvents(p); len(evs) != 0 {
			t.Fatalf("Option+Space matched with extra modifier flags %#x: %+v", extra, evs)
		}
	}
	p.handleCGEvent(hotkeyTestKeyDown, hotkeyTestKeySpace, hotkeyTestMaskOption)
	if evs := drainSimulatedHotkeyEvents(p); len(evs) != 1 || evs[0].Kind != HotkeyEventToggle {
		t.Fatalf("exact Option+Space should emit one toggle, got %+v", evs)
	}

	comboCfg := HotkeyConfig{
		PTTHotkey:     "Option+Space",
		ToggleHotkey:  "Cmd+Return",
		PTTEnabled:    true,
		ToggleEnabled: true,
	}
	p2 := newSimulatedHotkeyProvider(t, comboCfg)
	p2.handleCGEvent(hotkeyTestKeyDown, hotkeyTestKeySpace, hotkeyTestMaskOption|hotkeyTestMaskCommand)
	if evs := drainSimulatedHotkeyEvents(p2); len(evs) != 0 {
		t.Fatalf("PTT combo matched with extra Cmd: %+v", evs)
	}
	p2.handleCGEvent(hotkeyTestKeyDown, hotkeyTestKeySpace, hotkeyTestMaskOption)
	if evs := drainSimulatedHotkeyEvents(p2); len(evs) != 1 || evs[0].Kind != HotkeyEventPTTDown {
		t.Fatalf("exact PTT combo should emit key down, got %+v", evs)
	}
	p2.handleCGEvent(hotkeyTestKeyUp, hotkeyTestKeySpace, hotkeyTestMaskOption)
	if evs := drainSimulatedHotkeyEvents(p2); len(evs) != 1 || evs[0].Kind != HotkeyEventPTTUp {
		t.Fatalf("PTT combo release should emit key up, got %+v", evs)
	}
	p2.handleCGEvent(hotkeyTestKeyDown, hotkeyTestKeyReturn, hotkeyTestMaskCommand|hotkeyTestMaskOption)
	if evs := drainSimulatedHotkeyEvents(p2); len(evs) != 0 {
		t.Fatalf("Toggle combo matched with extra Option: %+v", evs)
	}
	p2.handleCGEvent(hotkeyTestKeyDown, hotkeyTestKeyReturn, hotkeyTestMaskCommand)
	if evs := drainSimulatedHotkeyEvents(p2); len(evs) != 1 || evs[0].Kind != HotkeyEventToggle {
		t.Fatalf("exact Toggle combo should emit toggle, got %+v", evs)
	}
}

func TestHotkeySingleModifierToggleEdgeAndReset(t *testing.T) {
	cfg := HotkeyConfig{
		PTTHotkey:     "RightOption",
		ToggleHotkey:  "RightCommand",
		PTTEnabled:    true,
		ToggleEnabled: true,
	}
	p := newSimulatedHotkeyProvider(t, cfg)

	p.handleCGEvent(hotkeyTestFlagsChanged, hotkeyTestKeyRightCommand, hotkeyTestMaskCommand)
	if evs := drainSimulatedHotkeyEvents(p); len(evs) != 1 || evs[0].Kind != HotkeyEventToggle || evs[0].Binding != "RightCommand" {
		t.Fatalf("single-modifier toggle press should emit once, got %+v", evs)
	}
	p.handleCGEvent(hotkeyTestFlagsChanged, hotkeyTestKeyRightCommand, hotkeyTestMaskCommand)
	if evs := drainSimulatedHotkeyEvents(p); len(evs) != 0 {
		t.Fatalf("held single-modifier toggle must not repeat, got %+v", evs)
	}
	p.handleCGEvent(hotkeyTestFlagsChanged, hotkeyTestKeyRightCommand, 0)
	if evs := drainSimulatedHotkeyEvents(p); len(evs) != 0 {
		t.Fatalf("single-modifier toggle release must not emit, got %+v", evs)
	}
	p.handleCGEvent(hotkeyTestKeyDown, hotkeyTestKeyRightCommand, hotkeyTestMaskCommand)
	if evs := drainSimulatedHotkeyEvents(p); len(evs) != 0 {
		t.Fatalf("key down for modifier-only toggle must not emit, got %+v", evs)
	}
	p.handleCGEvent(hotkeyTestFlagsChanged, hotkeyTestKeyRightCommand, hotkeyTestMaskCommand)
	if evs := drainSimulatedHotkeyEvents(p); len(evs) != 1 || evs[0].Kind != HotkeyEventToggle {
		t.Fatalf("press after release should emit again, got %+v", evs)
	}

	// 重注册/注销必须复位按下沿状态：即使没有收到松开事件，下一次按下仍应触发。
	if err := p.Unregister(); err != nil {
		t.Fatalf("Unregister: %v", err)
	}
	p.mu.Lock()
	p.registered = true
	p.mu.Unlock()
	p.handleCGEvent(hotkeyTestFlagsChanged, hotkeyTestKeyRightCommand, hotkeyTestMaskCommand)
	if evs := drainSimulatedHotkeyEvents(p); len(evs) != 1 || evs[0].Kind != HotkeyEventToggle {
		t.Fatalf("re-register must reset single-modifier toggle edge, got %+v", evs)
	}
	p.handleCGEvent(hotkeyTestKeyUp, hotkeyTestKeyRightCommand, hotkeyTestMaskCommand)
	if evs := drainSimulatedHotkeyEvents(p); len(evs) != 0 {
		t.Fatalf("key up must not emit toggle, got %+v", evs)
	}
}

func TestHotkeySingleModifierPTTReleaseResetsEdge(t *testing.T) {
	p := newSimulatedHotkeyProvider(t, defaultSharedHotkeyConfig())
	p.handleCGEvent(hotkeyTestFlagsChanged, hotkeyTestKeyRightOption, hotkeyTestMaskOption)
	p.handleCGEvent(hotkeyTestFlagsChanged, hotkeyTestKeyRightOption, 0)
	p.handleCGEvent(hotkeyTestFlagsChanged, hotkeyTestKeyRightOption, hotkeyTestMaskOption)
	got := drainSimulatedHotkeyEvents(p)
	wantKinds := []HotkeyEventKind{HotkeyEventPTTDown, HotkeyEventPTTUp, HotkeyEventPTTDown}
	if len(got) != len(wantKinds) {
		t.Fatalf("PTT edge events=%+v, want %v", got, wantKinds)
	}
	for i, kind := range wantKinds {
		if got[i].Kind != kind {
			t.Fatalf("event[%d]=%s, want %s", i, got[i].Kind, kind)
		}
	}
}
