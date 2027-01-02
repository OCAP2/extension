package parser

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/OCAP2/extension/v5/internal/geo"
	"github.com/OCAP2/extension/v5/internal/util"
	"github.com/OCAP2/extension/v5/pkg/core"
)

type missionStructurePayload struct {
	ID      uint32     `json:"id"`
	Class   string     `json:"class"`
	Model   string     `json:"model"`
	Pos     [3]float64 `json:"pos"`
	Dir     [3]float64 `json:"dir"`
	Up      [3]float64 `json:"up"`
	Scale   float64    `json:"scale,omitempty"`
	BBoxMin *[3]float64 `json:"bboxMin,omitempty"`
	BBoxMax *[3]float64 `json:"bboxMax,omitempty"`
}

type missionStructureRemovedPayload struct {
	ID     uint32 `json:"id"`
	Reason string `json:"reason"`
}

func normalizeP3DPath(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, `\`, "/")
	for strings.Contains(s, "//") {
		s = strings.ReplaceAll(s, "//", "/")
	}
	s = strings.TrimLeft(s, "/")
	return strings.ToLower(s)
}

func roundTo(v float64, decimals int) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	pow := math.Pow(10, float64(decimals))
	return math.Round(v*pow) / pow
}

func parseVec3String(raw string) ([3]float64, error) {
	trimmed := strings.TrimSpace(raw)
	trimmed = strings.TrimPrefix(trimmed, "[")
	trimmed = strings.TrimSuffix(trimmed, "]")
	pos, err := geo.Position3DFromString(trimmed)
	if err != nil {
		return [3]float64{}, err
	}
	out := [3]float64{pos.X, pos.Y, pos.Z}
	for _, v := range out {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return [3]float64{}, fmt.Errorf("non-finite vector component in %q", raw)
		}
	}
	return out, nil
}

func normalizeUnitVec3(v [3]float64, fallback [3]float64) [3]float64 {
	n := math.Sqrt(v[0]*v[0] + v[1]*v[1] + v[2]*v[2])
	if !math.IsInf(n, 0) && !math.IsNaN(n) && n > 1e-6 {
		return [3]float64{roundTo(v[0]/n, 4), roundTo(v[1]/n, 4), roundTo(v[2]/n, 4)}
	}
	return fallback
}

// ParseStructureCreate parses a mission-placed or Zeus-placed static structure
// record into an additive "missionStructure" GeneralEvent.
//
// Args:
//   [0] captureFrameNo
//   [1] structureId
//   [2] className
//   [3] modelPath (P3D virtual path from getModelInfo select 1)
//   [4] posASL "x,y,z" (model origin ASL from modelToWorldWorld [0,0,0])
//   [5] vectorDir "dx,dy,dz"
//   [6] vectorUp "ux,uy,uz"
//   [7] scale (optional, default 1.0)
//   [8] bboxMin "minX,minY,minZ" (optional, local model space)
//   [9] bboxMax "maxX,maxY,maxZ" (optional, local model space)
func (p *Parser) ParseStructureCreate(args []string) (core.GeneralEvent, error) {
	var result core.GeneralEvent
	if len(args) < 7 {
		return result, fmt.Errorf("insufficient structure fields: got %d, need at least 7", len(args))
	}

	cleaned := make([]string, len(args))
	for i, v := range args {
		cleaned[i] = util.FixEscapeQuotes(util.TrimQuotes(v))
	}

	frameFloat, err := strconv.ParseFloat(cleaned[0], 64)
	if err != nil || math.IsNaN(frameFloat) || math.IsInf(frameFloat, 0) {
		return result, fmt.Errorf("error parsing structure frame: %q", cleaned[0])
	}
	if frameFloat < 1 {
		frameFloat = 1
	}

	structID, err := parseUintFromFloat(cleaned[1])
	if err != nil {
		return result, fmt.Errorf("error parsing structure id: %w", err)
	}

	className := strings.TrimSpace(cleaned[2])
	modelPath := normalizeP3DPath(cleaned[3])
	if className == "" && modelPath == "" {
		return result, fmt.Errorf("structure %d missing both className and modelPath", structID)
	}

	pos, err := parseVec3String(cleaned[4])
	if err != nil {
		return result, fmt.Errorf("error parsing structure pos: %w", err)
	}
	dirRaw, err := parseVec3String(cleaned[5])
	if err != nil {
		return result, fmt.Errorf("error parsing structure dir: %w", err)
	}
	upRaw, err := parseVec3String(cleaned[6])
	if err != nil {
		return result, fmt.Errorf("error parsing structure up: %w", err)
	}

	scale := 1.0
	if len(cleaned) >= 8 && strings.TrimSpace(cleaned[7]) != "" {
		if s, parseErr := strconv.ParseFloat(strings.TrimSpace(cleaned[7]), 64); parseErr == nil && !math.IsNaN(s) && !math.IsInf(s, 0) {
			if s >= 0.05 && s <= 50.0 {
				scale = roundTo(s, 3)
			}
		}
	}

	payload := missionStructurePayload{
		ID:    uint32(structID),
		Class: className,
		Model: modelPath,
		Pos:   [3]float64{roundTo(pos[0], 2), roundTo(pos[1], 2), roundTo(pos[2], 2)},
		Dir:   normalizeUnitVec3(dirRaw, [3]float64{0, 1, 0}),
		Up:    normalizeUnitVec3(upRaw, [3]float64{0, 0, 1}),
	}
	if math.Abs(scale-1.0) > 1e-3 {
		payload.Scale = scale
	}

	if len(cleaned) >= 10 && strings.TrimSpace(cleaned[8]) != "" && strings.TrimSpace(cleaned[9]) != "" {
		bmin, errMin := parseVec3String(cleaned[8])
		bmax, errMax := parseVec3String(cleaned[9])
		if errMin == nil && errMax == nil {
			rMin := [3]float64{roundTo(bmin[0], 2), roundTo(bmin[1], 2), roundTo(bmin[2], 2)}
			rMax := [3]float64{roundTo(bmax[0], 2), roundTo(bmax[1], 2), roundTo(bmax[2], 2)}
			payload.BBoxMin = &rMin
			payload.BBoxMax = &rMax
		}
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return result, fmt.Errorf("marshal structure payload: %w", err)
	}

	result.Time = time.Now()
	result.CaptureFrame = core.Frame(frameFloat)
	result.Name = "missionStructure"
	result.Message = string(raw)
	return result, nil
}

// ParseStructureDelete parses removal/destruction of a tracked mission structure.
// Args: [frame, id, reason?]
func (p *Parser) ParseStructureDelete(args []string) (core.GeneralEvent, error) {
	var result core.GeneralEvent
	if len(args) < 2 {
		return result, fmt.Errorf("insufficient structure delete fields: got %d, need at least 2", len(args))
	}

	cleaned := make([]string, len(args))
	for i, v := range args {
		cleaned[i] = util.FixEscapeQuotes(util.TrimQuotes(v))
	}

	frameFloat, err := strconv.ParseFloat(cleaned[0], 64)
	if err != nil || math.IsNaN(frameFloat) || math.IsInf(frameFloat, 0) {
		return result, fmt.Errorf("error parsing structure delete frame: %q", cleaned[0])
	}
	if frameFloat < 1 {
		frameFloat = 1
	}

	structID, err := parseUintFromFloat(cleaned[1])
	if err != nil {
		return result, fmt.Errorf("error parsing structure delete id: %w", err)
	}

	reason := "deleted"
	if len(cleaned) >= 3 {
		switch strings.ToLower(strings.TrimSpace(cleaned[2])) {
		case "destroyed":
			reason = "destroyed"
		case "deleted", "":
			reason = "deleted"
		}
	}

	raw, err := json.Marshal(missionStructureRemovedPayload{
		ID:     uint32(structID),
		Reason: reason,
	})
	if err != nil {
		return result, fmt.Errorf("marshal structure delete payload: %w", err)
	}

	result.Time = time.Now()
	result.CaptureFrame = core.Frame(frameFloat)
	result.Name = "missionStructureRemoved"
	result.Message = string(raw)
	return result, nil
}
