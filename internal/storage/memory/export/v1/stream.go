package v1

import (
	"bufio"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"
	"io"
	"math"
	"sort"
	"strings"

	"github.com/OCAP2/extension/v5/internal/util"
	"github.com/OCAP2/extension/v5/pkg/core"
)

const streamBufferSize = 64 * 1024

// Stream writes the v1 export JSON directly to w without holding the
// full Export struct in memory. Peak additional memory is bounded by
// the largest single entity's gap-filled positions plus the aggregate
// events/markers slices, which are typically orders of magnitude
// smaller than the sum of all entity positions.
//
// Output is JSON-equivalent to json.NewEncoder(w).Encode(Build(data)).
// The entities array is indexed by ID so map iteration order does not
// affect final output.
func Stream(w io.Writer, data *MissionData) error {
	bw := bufio.NewWriterSize(w, streamBufferSize)

	maxFrame, maxEntityID, hasEntities := computeMetadata(data)
	times := buildTimes(data)
	events, markers, firelines := buildAggregates(data)

	// Sort events by frame so consumers can rely on chronological order.
	sort.SliceStable(events, func(i, j int) bool {
		return events[i][0].(int) < events[j][0].(int)
	})

	if err := bw.WriteByte('{'); err != nil {
		return err
	}

	// Match the Export struct's field order.
	fields := [...]struct {
		key   string
		value any
	}{
		{"addonVersion", data.Mission.AddonVersion},
		{"extensionVersion", data.Mission.ExtensionVersion},
		{"extensionBuild", data.Mission.ExtensionBuild},
		{"missionName", data.Mission.MissionName},
		{"missionAuthor", data.Mission.Author},
		{"worldName", data.World.WorldName},
		{"endFrame", frameToV1(maxFrame)},
		{"captureDelay", data.Mission.CaptureDelay},
		{"tags", data.Mission.Tag},
		{"times", times},
	}
	for i, field := range fields {
		if err := writeField(bw, i > 0, field.key, field.value); err != nil {
			return err
		}
	}

	// entities array, streamed one entry at a time. Each entity's
	// gap-filled positions slice becomes eligible for GC after its
	// iteration completes.
	if _, err := bw.WriteString(`,"entities":[`); err != nil {
		return err
	}
	if hasEntities {
		for id := uint16(0); ; id++ {
			if id > 0 {
				if err := bw.WriteByte(','); err != nil {
					return err
				}
			}
			if err := writeEntityForID(bw, id, data, maxFrame, firelines[id]); err != nil {
				return err
			}
			if id == maxEntityID {
				break
			}
		}
	}
	if err := bw.WriteByte(']'); err != nil {
		return err
	}

	if err := writeField(bw, true, "events", events); err != nil {
		return err
	}
	if err := writeField(bw, true, "Markers", markers); err != nil {
		return err
	}

	if err := bw.WriteByte('}'); err != nil {
		return err
	}
	return bw.Flush()
}

// writeField marshals a single JSON field into the writer. When
// leading is true, a comma is emitted before the field.
func writeField(bw *bufio.Writer, leading bool, key string, value any) error {
	if leading {
		if err := bw.WriteByte(','); err != nil {
			return err
		}
	}
	// Keys here are the fixed ASCII names in the v1 export.
	if _, err := bw.WriteString(`"` + key + `":`); err != nil {
		return err
	}
	return writeJSON(bw, value)
}

// writeEntityForID writes the JSON for the entity at the given ID. If
// no soldier or vehicle owns that ID, a zero-valued Entity is written
// to preserve index=ID parity with Build(), which uses make([]Entity, ...)
// and leaves unfilled slots as the zero value.
//
// The entity struct is scoped to this call so its gap-filled Positions
// slice becomes eligible for GC as soon as this function returns.
func writeEntityForID(bw *bufio.Writer, id uint16, data *MissionData, maxFrame core.Frame, extraFirelines [][]any) error {
	if soldier, ok := data.Soldiers[id]; ok {
		ent := buildSoldierEntity(soldier, maxFrame, extraFirelines)
		return writeJSON(bw, ent)
	}
	if vehicle, ok := data.Vehicles[id]; ok {
		ent := buildVehicleEntity(vehicle, maxFrame)
		return writeJSON(bw, ent)
	}
	return writeJSON(bw, Entity{})
}

// Write each value directly while preserving v1 rules for escaping and field presence.
func writeJSON(bw *bufio.Writer, v any) error {
	return jsonv2.MarshalWrite(bw, v, json.DefaultOptionsV1())
}

// computeMetadata walks all soldier/vehicle records once to return:
//   - maxFrame:    the maximum capture frame across all entity states
//     (falls back to 0 / FrameForever when none were recorded).
//   - maxEntityID: the largest soldier/vehicle ID, used to size the
//     entities array so array[ID] lookups work.
//   - hasEntities: false when neither map holds any entity.
func computeMetadata(data *MissionData) (maxFrame core.Frame, maxEntityID uint16, hasEntities bool) {
	hasEntities = len(data.Soldiers) > 0 || len(data.Vehicles) > 0
	maxFrame = missionMaxFrame(data)
	for _, record := range data.Soldiers {
		if record.Soldier.ID > maxEntityID {
			maxEntityID = record.Soldier.ID
		}
	}
	for _, record := range data.Vehicles {
		if record.Vehicle.ID > maxEntityID {
			maxEntityID = record.Vehicle.ID
		}
	}
	return maxFrame, maxEntityID, hasEntities
}

// buildTimes converts core TimeStates into v1 Time entries.
func buildTimes(data *MissionData) []Time {
	times := make([]Time, 0, len(data.TimeStates))
	for _, ts := range data.TimeStates {
		times = append(times, Time{
			Date:           ts.MissionDate,
			FrameNum:       frameToV1(ts.CaptureFrame),
			SystemTimeUTC:  ts.SystemTimeUTC,
			Time:           ts.MissionTime,
			TimeMultiplier: ts.TimeMultiplier,
		})
	}
	return times
}

// buildAggregates returns every non-entity value the Export needs:
// events (unsorted — caller sorts), markers (static + placed + projectile
// trajectories), and the per-firer firelines consumed by soldier
// entities via their FramesFired.
func buildAggregates(data *MissionData) (events [][]any, markers [][]any, firelines map[uint16][][]any) {
	events = make([][]any, 0)
	markers = make([][]any, 0)
	firelines = make(map[uint16][][]any)

	// General events, with playerUid appended to connection events when available.
	for _, evt := range data.GeneralEvents {
		events = append(events, buildGeneralEvent(evt))
	}

	// Radio transmissions: [frameNum, "radioTransmission", {...}]
	for _, evt := range data.RadioEvents {
		events = append(events, buildRadioEvent(evt))
	}

	// Sector events: [frameNum, "captured"|"contested", [...]]
	for _, evt := range data.SectorEvents {
		events = append(events, []any{
			frameToV1(evt.CaptureFrame),
			evt.Name,
			[]any{evt.ObjectType, evt.UnitName, evt.Side, []float64{evt.PosX, evt.PosY, evt.PosZ}},
		})
	}

	// End-mission events: [frameNum, "endMission", [side, message]]
	for _, evt := range data.EndMissionEvents {
		events = append(events, []any{
			frameToV1(evt.CaptureFrame),
			"endMission",
			[]any{evt.Side, evt.Message},
		})
	}

	// Hit events: [frameNum, "hit", victimId, [causedById, weapon], distance]
	for _, evt := range data.HitEvents {
		var victimID uint
		if evt.VictimVehicleID != nil {
			victimID = *evt.VictimVehicleID
		} else if evt.VictimSoldierID != nil {
			victimID = *evt.VictimSoldierID
		}
		var sourceID uint
		if evt.ShooterVehicleID != nil {
			sourceID = *evt.ShooterVehicleID
		} else if evt.ShooterSoldierID != nil {
			sourceID = *evt.ShooterSoldierID
		}
		events = append(events, []any{
			frameToV1(evt.CaptureFrame),
			"hit",
			victimID,
			[]any{sourceID, evt.EventText},
			evt.Distance,
		})
	}

	// Kill events: [frameNum, "killed", victimId, [causedById, weapon], distance]
	for _, evt := range data.KillEvents {
		var victimID uint
		if evt.VictimVehicleID != nil {
			victimID = *evt.VictimVehicleID
		} else if evt.VictimSoldierID != nil {
			victimID = *evt.VictimSoldierID
		}
		var killerID uint
		if evt.KillerVehicleID != nil {
			killerID = *evt.KillerVehicleID
		} else if evt.KillerSoldierID != nil {
			killerID = *evt.KillerSoldierID
		}
		events = append(events, []any{
			frameToV1(evt.CaptureFrame),
			"killed",
			victimID,
			[]any{killerID, evt.EventText},
			evt.Distance,
		})
	}

	// Static markers. Iterate in sorted order by MarkerName so output
	// is deterministic regardless of map iteration order.
	for _, record := range sortedMarkers(data.Markers) {
		markerColor := strings.TrimPrefix(record.Marker.Color, "#")
		posArray := make([][]any, 0)

		if record.Marker.Shape == "POLYLINE" {
			coords := make([][]float64, len(record.Marker.Polyline))
			for i, pt := range record.Marker.Polyline {
				coords[i] = []float64{pt.X, pt.Y}
			}
			posArray = append(posArray, []any{
				frameToV1(record.Marker.CaptureFrame),
				coords,
				record.Marker.Direction,
				record.Marker.Alpha,
				record.Marker.Text,
				markerColor,
				parseMarkerSize(record.Marker.Size),
				record.Marker.MarkerType,
				record.Marker.Brush,
				record.Marker.Shape,
			})
		} else {
			posArray = append(posArray, []any{
				frameToV1(record.Marker.CaptureFrame),
				[]float64{record.Marker.Position.X, record.Marker.Position.Y, record.Marker.Position.Z},
				record.Marker.Direction,
				record.Marker.Alpha,
				record.Marker.Text,
				markerColor,
				parseMarkerSize(record.Marker.Size),
				record.Marker.MarkerType,
				record.Marker.Brush,
				record.Marker.Shape,
			})

			for _, state := range record.States {
				posArray = append(posArray, []any{
					frameToV1(state.CaptureFrame),
					[]float64{state.Position.X, state.Position.Y, state.Position.Z},
					state.Direction,
					state.Alpha,
					state.Text,
					strings.TrimPrefix(state.Color, "#"),
					parseMarkerSize(state.Size),
					state.MarkerType,
					state.Brush,
					state.Shape,
				})
			}
		}

		markers = append(markers, []any{
			record.Marker.MarkerType,
			record.Marker.Text,
			frameToV1(record.Marker.CaptureFrame),
			frameToV1(record.Marker.EndFrame),
			record.Marker.OwnerID,
			markerColor,
			sideToIndex(record.Marker.Side),
			posArray,
			parseMarkerSize(record.Marker.Size),
			record.Marker.Shape,
			record.Marker.Brush,
		})
	}

	// Placed objects become markers, and their "hit" events become event rows.
	// Iterate in sorted order by ID so output is deterministic.
	for _, record := range sortedPlacedObjects(data.PlacedObjects) {
		// An explicit MarkerIcon (trenches) wins over the MagazineIcon-derived
		// magIcons path (mines, explosives). Both are absent on older records,
		// which fall through to Minefield exactly as before.
		var markerType string
		iconFilename := extractFilename(record.PlacedObject.MagazineIcon)
		switch {
		case record.PlacedObject.MarkerIcon != "":
			markerType = record.PlacedObject.MarkerIcon
		case iconFilename != "":
			markerType = "magIcons/" + iconFilename
		default:
			markerType = "Minefield"
		}

		placedEndFrame := -1
		for _, evt := range record.Events {
			if evt.EventType == "detonated" || evt.EventType == "deleted" {
				placedEndFrame = frameToV1(evt.CaptureFrame)
				break
			}
		}

		posArray := [][]any{
			{
				frameToV1(record.PlacedObject.JoinFrame),
				[]float64{record.PlacedObject.Position.X, record.PlacedObject.Position.Y, record.PlacedObject.Position.Z},
				record.PlacedObject.Direction,
				1.0,
			},
		}

		markers = append(markers, []any{
			markerType,
			record.PlacedObject.DisplayName,
			frameToV1(record.PlacedObject.JoinFrame),
			placedEndFrame,
			int(record.PlacedObject.OwnerID),
			"D96600",
			-1,
			posArray,
			[]float64{1, 1},
			"ICON",
			"Solid",
		})

		for _, evt := range record.Events {
			if evt.EventType == "hit" && evt.HitEntityID != nil {
				dx := record.PlacedObject.Position.X - evt.Position.X
				dy := record.PlacedObject.Position.Y - evt.Position.Y
				dist := float32(math.Sqrt(dx*dx + dy*dy))
				events = append(events, []any{
					frameToV1(evt.CaptureFrame),
					"hit",
					uint(*evt.HitEntityID),
					[]any{uint(record.PlacedObject.OwnerID), record.PlacedObject.DisplayName},
					dist,
				})
			}
		}
	}

	// Projectile events: bullets become per-firer firelines; non-bullet
	// projectiles become markers; both produce hit events.
	for _, pe := range data.ProjectileEvents {
		if !isProjectileMarker(pe.SimulationType) {
			if len(pe.Trajectory) >= 2 {
				endPt := pe.Trajectory[len(pe.Trajectory)-1]
				ff := []any{
					frameToV1(pe.CaptureFrame),
					[]float64{endPt.Position.X, endPt.Position.Y, endPt.Position.Z},
				}
				firelines[pe.FirerObjectID] = append(firelines[pe.FirerObjectID], ff)
			}
		} else {
			iconFilename := extractFilename(pe.MagazineIcon)
			var markerType, color string
			if iconFilename != "" {
				markerType = "magIcons/" + iconFilename
				color = "ColorWhite"
			} else {
				markerType = "mil_triangle"
				color = "ColorRed"
			}

			var text string
			switch {
			case pe.VehicleObjectID != nil && *pe.VehicleObjectID != pe.FirerObjectID:
				vehicleName := ""
				if vr, ok := data.Vehicles[*pe.VehicleObjectID]; ok {
					vehicleName = vr.Vehicle.DisplayName
				}
				text = fmt.Sprintf("%s %s - %s", vehicleName, pe.MuzzleDisplay, pe.MagazineDisplay)
			case pe.SimulationType == "shotGrenade":
				text = pe.MagazineDisplay
			default:
				text = fmt.Sprintf("%s - %s", pe.MuzzleDisplay, pe.MagazineDisplay)
			}

			posArray := make([][]any, 0, len(pe.Trajectory))
			for _, tp := range pe.Trajectory {
				posArray = append(posArray, []any{
					frameToV1(tp.FrameNum),
					[]float64{tp.Position.X, tp.Position.Y, tp.Position.Z},
					0,
					1.0,
				})
			}

			projEndFrame := -1
			if len(pe.Trajectory) > 0 {
				projEndFrame = frameToV1(pe.Trajectory[len(pe.Trajectory)-1].FrameNum)
			}

			markers = append(markers, []any{
				markerType,
				text,
				frameToV1(pe.CaptureFrame),
				projEndFrame,
				int(pe.FirerObjectID),
				color,
				-1,
				posArray,
				[]float64{1, 1},
				"ICON",
				"Solid",
			})
		}

		if len(pe.Hits) > 0 {
			weaponName := pe.MuzzleDisplay
			if weaponName == "" {
				weaponName = pe.WeaponDisplay
			}
			eventText := util.FormatWeaponText("", weaponName, pe.MagazineDisplay)

			var startPos core.Position3D
			if len(pe.Trajectory) > 0 {
				startPos = pe.Trajectory[0].Position
			}

			for _, hit := range pe.Hits {
				var victimID uint
				if hit.SoldierID != nil {
					victimID = uint(*hit.SoldierID)
				} else if hit.VehicleID != nil {
					victimID = uint(*hit.VehicleID)
				}

				dx := startPos.X - hit.Position.X
				dy := startPos.Y - hit.Position.Y
				dist := float32(math.Sqrt(dx*dx + dy*dy))

				events = append(events, []any{
					frameToV1(hit.CaptureFrame),
					"hit",
					victimID,
					[]any{uint(pe.FirerObjectID), eventText},
					dist,
				})
			}
		}
	}

	return events, markers, firelines
}
