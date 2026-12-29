package parser

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/OCAP2/extension/v5/internal/util"
	"github.com/OCAP2/extension/v5/pkg/core"
)

type laserStatePayload struct {
	ID        uint32     `json:"id"`
	EmitterID *int       `json:"emitterId,omitempty"`
	Side      string     `json:"side,omitempty"`
	Code      int        `json:"code,omitempty"`
	Src       [3]float64 `json:"src"`
	Tgt       [3]float64 `json:"tgt"`
}

type laserOffPayload struct {
	ID uint32 `json:"id"`
}

func normalizeLaserSide(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "WEST", "BLUFOR":
		return "WEST"
	case "EAST", "OPFOR":
		return "EAST"
	case "GUER", "INDEPENDENT", "IND":
		return "GUER"
	case "CIV", "CIVILIAN":
		return "CIV"
	default:
		return ""
	}
}

// ParseLaserState parses an active laser designator sample into an additive
// "laserState" GeneralEvent.
//
// Args:
//   [0] captureFrameNo
//   [1] laserId
//   [2] emitterId (OCAP entity ID, or -1 if unknown)
//   [3] side ("WEST", "EAST", "GUER", "CIV", or "UNKNOWN")
//   [4] laserCode (ACE3 laser code e.g. 1111, or 0 for vanilla)
//   [5] sourcePosASL "sx,sy,sz"
//   [6] targetPosASL "tx,ty,tz"
func (p *Parser) ParseLaserState(args []string) (core.GeneralEvent, error) {
	var result core.GeneralEvent
	if len(args) < 7 {
		return result, fmt.Errorf("insufficient laser state fields: got %d, need at least 7", len(args))
	}

	cleaned := make([]string, len(args))
	for i, v := range args {
		cleaned[i] = util.FixEscapeQuotes(util.TrimQuotes(v))
	}

	frameFloat, err := strconv.ParseFloat(cleaned[0], 64)
	if err != nil || math.IsNaN(frameFloat) || math.IsInf(frameFloat, 0) {
		return result, fmt.Errorf("error parsing laser frame: %q", cleaned[0])
	}
	if frameFloat < 1 {
		frameFloat = 1
	}

	laserID, err := parseUintFromFloat(cleaned[1])
	if err != nil {
		return result, fmt.Errorf("error parsing laser id: %w", err)
	}

	var emitterIDPtr *int
	if rawEmitter := strings.TrimSpace(cleaned[2]); rawEmitter != "" {
		ef, parseErr := strconv.ParseFloat(rawEmitter, 64)
		if parseErr != nil || math.IsNaN(ef) || math.IsInf(ef, 0) {
			return result, fmt.Errorf("error parsing laser emitter id: %q", cleaned[2])
		}
		if ef >= 0 {
			eid := int(math.Round(ef))
			emitterIDPtr = &eid
		}
	}

	side := normalizeLaserSide(cleaned[3])

	code := 0
	if rawCode := strings.TrimSpace(cleaned[4]); rawCode != "" {
		cf, parseErr := strconv.ParseFloat(rawCode, 64)
		if parseErr != nil || math.IsNaN(cf) || math.IsInf(cf, 0) || cf < 0 {
			return result, fmt.Errorf("error parsing laser code: %q", cleaned[4])
		}
		code = int(math.Round(cf))
	}

	src, err := parseVec3String(cleaned[5])
	if err != nil {
		return result, fmt.Errorf("error parsing laser source pos: %w", err)
	}
	tgt, err := parseVec3String(cleaned[6])
	if err != nil {
		return result, fmt.Errorf("error parsing laser target pos: %w", err)
	}

	payload := laserStatePayload{
		ID:        uint32(laserID),
		EmitterID: emitterIDPtr,
		Side:      side,
		Code:      code,
		Src:       [3]float64{roundTo(src[0], 2), roundTo(src[1], 2), roundTo(src[2], 2)},
		Tgt:       [3]float64{roundTo(tgt[0], 2), roundTo(tgt[1], 2), roundTo(tgt[2], 2)},
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return result, fmt.Errorf("marshal laser state payload: %w", err)
	}

	result.Time = time.Now()
	result.CaptureFrame = core.Frame(frameFloat)
	result.Name = "laserState"
	result.Message = string(raw)
	return result, nil
}

// ParseLaserDelete parses deactivation of a tracked laser designator.
// Args: [frame, laserId]
func (p *Parser) ParseLaserDelete(args []string) (core.GeneralEvent, error) {
	var result core.GeneralEvent
	if len(args) < 2 {
		return result, fmt.Errorf("insufficient laser delete fields: got %d, need at least 2", len(args))
	}

	cleaned := make([]string, len(args))
	for i, v := range args {
		cleaned[i] = util.FixEscapeQuotes(util.TrimQuotes(v))
	}

	frameFloat, err := strconv.ParseFloat(cleaned[0], 64)
	if err != nil || math.IsNaN(frameFloat) || math.IsInf(frameFloat, 0) {
		return result, fmt.Errorf("error parsing laser delete frame: %q", cleaned[0])
	}
	if frameFloat < 1 {
		frameFloat = 1
	}

	laserID, err := parseUintFromFloat(cleaned[1])
	if err != nil {
		return result, fmt.Errorf("error parsing laser delete id: %w", err)
	}

	raw, err := json.Marshal(laserOffPayload{
		ID: uint32(laserID),
	})
	if err != nil {
		return result, fmt.Errorf("marshal laser delete payload: %w", err)
	}

	result.Time = time.Now()
	result.CaptureFrame = core.Frame(frameFloat)
	result.Name = "laserOff"
	result.Message = string(raw)
	return result, nil
}
