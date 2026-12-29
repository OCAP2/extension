package parser

import (
	"encoding/json"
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

func TestParseStructureCreateRejectsShortArgs(t *testing.T) {
	p := NewParser(nil)
	if _, err := p.ParseStructureCreate([]string{"1", "2", "Land_Test"}); err == nil {
		t.Fatal("expected error for short args")
	}
}

func TestParseStructureDelete(t *testing.T) {
	p := NewParser(nil)
	evt, err := p.ParseStructureDelete([]string{"6247", "42", `"destroyed"`})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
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
}
