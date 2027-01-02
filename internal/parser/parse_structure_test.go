package parser

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/OCAP2/extension/v5/pkg/core"
)

func TestParseStructureCreate(t *testing.T) {
	p := NewParser(nil)

	evt, err := p.ParseStructureCreate([]string{
		"1",
		"42",
		`"Land_Cargo_HQ_V1_F"`,
		`"\A3/Structures_F/Mil/Cargo/Cargo_HQ_V1_F.p3d"`,
		`"[7685.256,18112.441,15.204]"`,
		`"[0.707106,0.707106,0]"`,
		`"[0,0,1]"`,
		"1.25",
		`"[-6.2,-5.1,-0.5]"`,
		`"[6.2,5.1,7.8]"`,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if evt.Time.IsZero() {
		t.Fatal("expected non-zero event timestamp")
	}
	if evt.CaptureFrame != core.Frame(1) {
		t.Fatalf("expected frame 1, got %d", evt.CaptureFrame)
	}
	if evt.Name != "missionStructure" {
		t.Fatalf("expected name missionStructure, got %q", evt.Name)
	}

	var got missionStructurePayload
	if err := json.Unmarshal([]byte(evt.Message), &got); err != nil {
		t.Fatalf("invalid json payload: %v", err)
	}
	if got.ID != 42 || got.Class != "Land_Cargo_HQ_V1_F" {
		t.Fatalf("unexpected id/class: %+v", got)
	}
	if got.Model != "a3/structures_f/mil/cargo/cargo_hq_v1_f.p3d" {
		t.Fatalf("model not normalized: %q", got.Model)
	}
	if got.Scale != 1.25 {
		t.Fatalf("expected scale 1.25, got %v", got.Scale)
	}
	if got.BBoxMin == nil || got.BBoxMax == nil || got.BBoxMax[2] != 7.8 {
		t.Fatalf("unexpected bbox: min=%v max=%v", got.BBoxMin, got.BBoxMax)
	}
}

func TestParseStructureCreateDefaultsAndFallbacks(t *testing.T) {
	p := NewParser(nil)

	// Frame < 1 clamps to 1; zero-length dir/up fall back to [0,1,0]/[0,0,1];
	// scale ~1.0 or out of bounds is omitted; invalid bbox is ignored.
	evt, err := p.ParseStructureCreate([]string{
		"0",
		"7",
		`"Land_Bunker_F"`,
		`""`,
		`"[10,20,30]"`,
		`"[0,0,0]"`,
		`"[0,0,0]"`,
		"1.0001",
		`"bad"`,
		`"[1,2,3]"`,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if evt.Time.IsZero() {
		t.Fatal("expected non-zero timestamp")
	}
	if evt.CaptureFrame != core.Frame(1) {
		t.Fatalf("expected clamped frame 1, got %d", evt.CaptureFrame)
	}
	var got missionStructurePayload
	if err := json.Unmarshal([]byte(evt.Message), &got); err != nil {
		t.Fatalf("invalid json payload: %v", err)
	}
	if got.Dir != [3]float64{0, 1, 0} || got.Up != [3]float64{0, 0, 1} {
		t.Fatalf("expected fallback dir/up, got dir=%v up=%v", got.Dir, got.Up)
	}
	if got.Scale != 0 {
		t.Fatalf("expected scale near 1.0 to be omitted, got %v", got.Scale)
	}
	if got.BBoxMin != nil || got.BBoxMax != nil {
		t.Fatalf("expected invalid bbox to be omitted, got min=%v max=%v", got.BBoxMin, got.BBoxMax)
	}

	// Out-of-range scale (too small / too large) falls back to 1.0 (omitted).
	for _, s := range []string{"0.01", "99.0", "NaN", "notanumber"} {
		e2, err := p.ParseStructureCreate([]string{
			"5", "8", `"Land_Wall_F"`, `""`, `"[1,2,3]"`, `"[1,0,0]"`, `"[0,0,1]"`, s,
		})
		if err != nil {
			t.Fatalf("unexpected error for scale %q: %v", s, err)
		}
		var g2 missionStructurePayload
		if err := json.Unmarshal([]byte(e2.Message), &g2); err != nil {
			t.Fatalf("invalid json payload: %v", err)
		}
		if g2.Scale != 0 {
			t.Fatalf("expected omitted scale for %q, got %v", s, g2.Scale)
		}
	}

	// roundTo non-finite guard
	if roundTo(math.NaN(), 2) != 0 || roundTo(math.Inf(1), 2) != 0 {
		t.Fatal("expected roundTo to return 0 for non-finite inputs")
	}
}

func TestParseStructureCreateSuperSimpleObject(t *testing.T) {
	p := NewParser(nil)

	// Super-simple objects created from raw P3D paths have empty typeOf/className
	// and may include repeated path separators.
	evt, err := p.ParseStructureCreate([]string{
		"1",
		"99",
		`""`,
		`"\\A3\\Structures_F//Walls//HBarrier_Big_F.p3d"`,
		`"100.25,200.75,15.50"`,
		`"0,1,0"`,
		`"0,0,1"`,
		"1.000",
		`"-3,-1,0"`,
		`"3,1,2"`,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var got missionStructurePayload
	if err := json.Unmarshal([]byte(evt.Message), &got); err != nil {
		t.Fatalf("invalid json payload: %v", err)
	}
	if got.ID != 99 || got.Class != "" {
		t.Fatalf("unexpected id/class: %+v", got)
	}
	if got.Model != "a3/structures_f/walls/hbarrier_big_f.p3d" {
		t.Fatalf("expected collapsed lowercase p3d path, got %q", got.Model)
	}
	if got.BBoxMin == nil || got.BBoxMax == nil {
		t.Fatalf("expected bbox to be preserved")
	}
}

func TestParseStructureCreateErrors(t *testing.T) {
	p := NewParser(nil)

	cases := []struct {
		name string
		args []string
	}{
		{"short args", []string{"1", "2", "Land_Test"}},
		{"invalid frame", []string{"abc", "1", "Land_Test", "", "1,2,3", "0,1,0", "0,0,1"}},
		{"nan frame", []string{"NaN", "1", "Land_Test", "", "1,2,3", "0,1,0", "0,0,1"}},
		{"inf frame", []string{"+Inf", "1", "Land_Test", "", "1,2,3", "0,1,0", "0,0,1"}},
		{"invalid id", []string{"1", "abc", "Land_Test", "", "1,2,3", "0,1,0", "0,0,1"}},
		{"missing class and model", []string{"1", "2", "", "", "1,2,3", "0,1,0", "0,0,1"}},
		{"invalid pos", []string{"1", "2", "Land_Test", "", "bad", "0,1,0", "0,0,1"}},
		{"non-finite pos", []string{"1", "2", "Land_Test", "", "NaN,2,3", "0,1,0", "0,0,1"}},
		{"invalid dir", []string{"1", "2", "Land_Test", "", "1,2,3", "bad", "0,0,1"}},
		{"invalid up", []string{"1", "2", "Land_Test", "", "1,2,3", "0,1,0", "bad"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := p.ParseStructureCreate(tc.args); err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestParseStructureDelete(t *testing.T) {
	p := NewParser(nil)

	// Explicit "destroyed" reason
	evt, err := p.ParseStructureDelete([]string{"6247", "42", `"destroyed"`})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if evt.Time.IsZero() {
		t.Fatal("expected non-zero event timestamp")
	}
	if evt.CaptureFrame != core.Frame(6247) || evt.Name != "missionStructureRemoved" {
		t.Fatalf("unexpected event metadata: %+v", evt)
	}
	var got missionStructureRemovedPayload
	if err := json.Unmarshal([]byte(evt.Message), &got); err != nil {
		t.Fatalf("invalid json payload: %v", err)
	}
	if got.ID != 42 || got.Reason != "destroyed" {
		t.Fatalf("unexpected delete payload: %+v", got)
	}

	// Default reason (2 args), empty reason, explicit "deleted", and frame < 1 clamping
	for _, args := range [][]string{
		{"0", "9"},
		{"10", "9", `""`},
		{"10", "9", `"deleted"`},
		{"10", "9", `"unknown"`},
	} {
		e, err := p.ParseStructureDelete(args)
		if err != nil {
			t.Fatalf("unexpected error for %v: %v", args, err)
		}
		if e.Time.IsZero() {
			t.Fatal("expected non-zero timestamp")
		}
		if args[0] == "0" && e.CaptureFrame != core.Frame(1) {
			t.Fatalf("expected frame 1 clamp, got %d", e.CaptureFrame)
		}
		var payload missionStructureRemovedPayload
		if err := json.Unmarshal([]byte(e.Message), &payload); err != nil {
			t.Fatalf("invalid json: %v", err)
		}
		if payload.Reason != "deleted" {
			t.Fatalf("expected deleted reason for %v, got %q", args, payload.Reason)
		}
	}

	// Error cases
	for _, args := range [][]string{
		{"1"},
		{"bad", "1"},
		{"NaN", "1"},
		{"+Inf", "1"},
		{"1", "bad"},
	} {
		if _, err := p.ParseStructureDelete(args); err == nil {
			t.Fatalf("expected error for %v", args)
		}
	}
}
