package parser

import (
	"encoding/json"
	"testing"

	"github.com/OCAP2/extension/v5/pkg/core"
)

func TestParseLaserState(t *testing.T) {
	p := NewParser(nil)

	evt, err := p.ParseLaserState([]string{
		"120",
		"3",
		"42",
		`"WEST"`,
		"1688",
		`"1234.567,5678.901,45.234"`,
		`"2100.111,6200.449,12.005"`,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if evt.Time.IsZero() {
		t.Fatal("expected non-zero timestamp")
	}
	if evt.CaptureFrame != core.Frame(120) || evt.Name != "laserState" {
		t.Fatalf("unexpected metadata: %+v", evt)
	}

	var got laserStatePayload
	if err := json.Unmarshal([]byte(evt.Message), &got); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if got.ID != 3 || got.EmitterID == nil || *got.EmitterID != 42 {
		t.Fatalf("unexpected ids: %+v", got)
	}
	if got.Side != "WEST" || got.Code != 1688 {
		t.Fatalf("unexpected side/code: %+v", got)
	}
	if got.Src != [3]float64{1234.57, 5678.9, 45.23} || got.Tgt != [3]float64{2100.11, 6200.45, 12.01} {
		t.Fatalf("unexpected positions: src=%v tgt=%v", got.Src, got.Tgt)
	}
}

func TestParseLaserStateDefaultsAndSideNormalization(t *testing.T) {
	p := NewParser(nil)

	sideCases := []struct {
		in, want string
	}{
		{"EAST", "EAST"},
		{"OPFOR", "EAST"},
		{"GUER", "GUER"},
		{"INDEPENDENT", "GUER"},
		{"CIV", "CIV"},
		{"CIVILIAN", "CIV"},
		{"UNKNOWN", ""},
	}
	for _, sc := range sideCases {
		evt, err := p.ParseLaserState([]string{
			"0",
			"1",
			"-1",
			sc.in,
			"0",
			"10,20,30",
			"40,50,60",
		})
		if err != nil {
			t.Fatalf("side %s unexpected error: %v", sc.in, err)
		}
		if evt.CaptureFrame != core.Frame(1) {
			t.Fatalf("expected frame 1 clamp, got %d", evt.CaptureFrame)
		}
		var got laserStatePayload
		if err := json.Unmarshal([]byte(evt.Message), &got); err != nil {
			t.Fatalf("invalid json: %v", err)
		}
		if got.EmitterID != nil {
			t.Fatalf("expected nil emitterId for -1, got %v", *got.EmitterID)
		}
		if got.Side != sc.want {
			t.Fatalf("side %q: expected %q, got %q", sc.in, sc.want, got.Side)
		}
		if got.Code != 0 {
			t.Fatalf("expected omitted code 0, got %d", got.Code)
		}
		var raw map[string]any
		if err := json.Unmarshal([]byte(evt.Message), &raw); err != nil {
			t.Fatalf("invalid raw json: %v", err)
		}
		if _, ok := raw["emitterId"]; ok {
			t.Fatalf("expected emitterId key to be omitted, got %s", evt.Message)
		}
		if _, ok := raw["code"]; ok {
			t.Fatalf("expected code key to be omitted, got %s", evt.Message)
		}
		if sc.want == "" {
			if _, ok := raw["side"]; ok {
				t.Fatalf("expected side key to be omitted for UNKNOWN, got %s", evt.Message)
			}
		}
	}

	// Empty emitterId and empty code are accepted cleanly and omitted from JSON.
	evt, err := p.ParseLaserState([]string{"5", "2", "", "BLUFOR", "", "1,2,3", "4,5,6"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var got laserStatePayload
	if err := json.Unmarshal([]byte(evt.Message), &got); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if got.Side != "WEST" || got.EmitterID != nil || got.Code != 0 {
		t.Fatalf("unexpected payload: %+v", got)
	}
	var rawEmpty map[string]any
	if err := json.Unmarshal([]byte(evt.Message), &rawEmpty); err != nil {
		t.Fatalf("invalid raw json: %v", err)
	}
	if _, ok := rawEmpty["emitterId"]; ok {
		t.Fatalf("expected emitterId key to be omitted for empty arg, got %s", evt.Message)
	}
	if _, ok := rawEmpty["code"]; ok {
		t.Fatalf("expected code key to be omitted for empty arg, got %s", evt.Message)
	}

	// emitterId = "0" is preserved (non-nil *int zero) rather than omitted.
	evtZero, err := p.ParseLaserState([]string{"7", "4", "0", "WEST", "1688", "1,2,3", "4,5,6"})
	if err != nil {
		t.Fatalf("unexpected error for emitterId=0: %v", err)
	}
	var gotZero laserStatePayload
	if err := json.Unmarshal([]byte(evtZero.Message), &gotZero); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if gotZero.EmitterID == nil || *gotZero.EmitterID != 0 {
		t.Fatalf("expected non-nil emitterId=0, got %+v", gotZero.EmitterID)
	}
	var rawZero map[string]any
	if err := json.Unmarshal([]byte(evtZero.Message), &rawZero); err != nil {
		t.Fatalf("invalid raw json: %v", err)
	}
	if v, ok := rawZero["emitterId"]; !ok || v != float64(0) {
		t.Fatalf("expected raw JSON emitterId=0, got %s", evtZero.Message)
	}
}

func TestParseLaserStateErrors(t *testing.T) {
	p := NewParser(nil)
	cases := []struct {
		name string
		args []string
	}{
		{"short args", []string{"1", "2", "3"}},
		{"bad frame", []string{"abc", "1", "2", "WEST", "1111", "1,2,3", "4,5,6"}},
		{"nan frame", []string{"NaN", "1", "2", "WEST", "1111", "1,2,3", "4,5,6"}},
		{"inf frame", []string{"+Inf", "1", "2", "WEST", "1111", "1,2,3", "4,5,6"}},
		{"bad id", []string{"1", "abc", "2", "WEST", "1111", "1,2,3", "4,5,6"}},
		{"bad emitter", []string{"1", "1", "abc", "WEST", "1111", "1,2,3", "4,5,6"}},
		{"nan emitter", []string{"1", "1", "NaN", "WEST", "1111", "1,2,3", "4,5,6"}},
		{"bad code", []string{"1", "1", "2", "WEST", "abc", "1,2,3", "4,5,6"}},
		{"negative code", []string{"1", "1", "2", "WEST", "-5", "1,2,3", "4,5,6"}},
		{"nan code", []string{"1", "1", "2", "WEST", "NaN", "1,2,3", "4,5,6"}},
		{"bad src", []string{"1", "1", "2", "WEST", "1111", "bad", "4,5,6"}},
		{"bad tgt", []string{"1", "1", "2", "WEST", "1111", "1,2,3", "bad"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := p.ParseLaserState(tc.args); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestParseLaserDelete(t *testing.T) {
	p := NewParser(nil)
	evt, err := p.ParseLaserDelete([]string{"250", "3"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if evt.Time.IsZero() {
		t.Fatal("expected non-zero timestamp")
	}
	if evt.CaptureFrame != core.Frame(250) || evt.Name != "laserOff" {
		t.Fatalf("unexpected metadata: %+v", evt)
	}
	var got laserOffPayload
	if err := json.Unmarshal([]byte(evt.Message), &got); err != nil {
		t.Fatalf("invalid json: %v", err)
	}
	if got.ID != 3 {
		t.Fatalf("expected id 3, got %d", got.ID)
	}

	// Frame < 1 clamps to 1
	clamped, err := p.ParseLaserDelete([]string{"0", "9"})
	if err != nil || clamped.CaptureFrame != core.Frame(1) {
		t.Fatalf("expected clamped frame 1, got frame=%d err=%v", clamped.CaptureFrame, err)
	}

	// Errors
	for _, args := range [][]string{
		{"1"},
		{"abc", "1"},
		{"NaN", "1"},
		{"+Inf", "1"},
		{"1", "abc"},
	} {
		if _, err := p.ParseLaserDelete(args); err == nil {
			t.Fatalf("expected error for %v", args)
		}
	}
}
