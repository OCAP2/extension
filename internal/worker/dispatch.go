package worker

import (
	"fmt"

	"github.com/OCAP2/extension/v5/internal/dispatcher"
	"github.com/OCAP2/extension/v5/internal/parser"
	"github.com/OCAP2/extension/v5/pkg/core"
)

// RegisterHandlers registers all event handlers with the dispatcher.
func (m *Manager) RegisterHandlers(d *dispatcher.Dispatcher) {
	// Entity creation - sync (need to cache before states arrive)
	d.Register(":SOLDIER:CREATE:", m.handleNewSoldier, dispatcher.Logged())
	d.Register(":VEHICLE:CREATE:", m.handleNewVehicle, dispatcher.Logged())

	// High-volume state updates - buffered
	d.Register(":SOLDIER:STATE:", m.handleSoldierState, dispatcher.Buffered(10000), dispatcher.Logged())
	d.Register(":VEHICLE:STATE:", m.handleVehicleState, dispatcher.Buffered(10000), dispatcher.Logged())

	// Time state tracking - buffered
	d.Register(":TIME:STATE:", m.handleTimeState, dispatcher.Buffered(100), dispatcher.Logged())

	// Combat events - buffered
	d.Register(":EVENT:PROJECTILE:", m.handleProjectileEvent, dispatcher.Buffered(5000), dispatcher.Logged())
	d.Register(":EVENT:KILL:", m.handleKillEvent, dispatcher.Buffered(2000), dispatcher.Logged())

	// General events - buffered
	d.Register(":EVENT:GENERAL:", m.handleGeneralEvent, dispatcher.Buffered(1000), dispatcher.Logged())
	d.Register(":EVENT:SECTOR:", m.handleSectorEvent, dispatcher.Buffered(1000), dispatcher.Logged())
	d.Register(":EVENT:ENDMISSION:", m.handleEndMissionEvent, dispatcher.Buffered(100), dispatcher.Logged())
	d.Register(":EVENT:CHAT:", m.handleChatEvent, dispatcher.Buffered(1000), dispatcher.Logged())
	d.Register(":EVENT:RADIO:", m.handleRadioEvent, dispatcher.Buffered(1000), dispatcher.Logged())
	d.Register(":PLAYER:INVENTORY:", m.handleGeneralEvent, dispatcher.Buffered(1000), dispatcher.Logged())
	d.Register(":PLAYER:MEDICAL:", m.handleGeneralEvent, dispatcher.Buffered(2000), dispatcher.Logged())
	d.Register(":PLAYER:STAMINA:", m.handleGeneralEvent, dispatcher.Buffered(2000), dispatcher.Logged())
	d.Register(":PLAYER:RADIO:", m.handleGeneralEvent, dispatcher.Buffered(2000), dispatcher.Logged())
	d.Register(":TELEMETRY:FRAME:", m.handleTelemetryEvent, dispatcher.Buffered(100), dispatcher.Logged())

	// ACE3 events - buffered
	d.Register(":ACE3:DEATH:", m.handleAce3DeathEvent, dispatcher.Buffered(1000), dispatcher.Logged())
	d.Register(":ACE3:UNCONSCIOUS:", m.handleAce3UnconsciousEvent, dispatcher.Buffered(1000), dispatcher.Logged())

	// Placed objects - sync creation (need to cache), buffered events
	d.Register(":PLACED:CREATE:", m.handleNewPlaced, dispatcher.Logged())
	d.Register(":PLACED:EVENT:", m.handlePlacedEvent, dispatcher.Buffered(1000), dispatcher.Logged())

	// Mission/Zeus-placed static structures - buffered general events.
	// Size generously so large editor-built compounds (including simple objects)
	// scanned on frame 1 are less likely to overflow the queue.
	d.Register(":STRUCTURE:CREATE:", m.handleStructureCreate, dispatcher.Buffered(20000), dispatcher.Logged())
	d.Register(":STRUCTURE:DELETE:", m.handleStructureDelete, dispatcher.Buffered(2000), dispatcher.Logged())

	// Laser designators (ACE3 / vanilla) - buffered general events
	d.Register(":LASER:STATE:", m.handleLaserState, dispatcher.Buffered(2000), dispatcher.Logged())
	d.Register(":LASER:DELETE:", m.handleLaserDelete, dispatcher.Buffered(1000), dispatcher.Logged())

	// Entity removal - buffered
	d.Register(":SOLDIER:DELETE:", m.handleSoldierDelete, dispatcher.Buffered(500), dispatcher.Logged())
	d.Register(":VEHICLE:DELETE:", m.handleVehicleDelete, dispatcher.Buffered(500), dispatcher.Logged())

	// Marker creation - sync (need to cache before states arrive)
	d.Register(":MARKER:CREATE:", m.handleMarkerCreate, dispatcher.Logged())
	// Marker updates - buffered
	d.Register(":MARKER:STATE:", m.handleMarkerMove, dispatcher.Buffered(1000), dispatcher.Logged())
	d.Register(":MARKER:DELETE:", m.handleMarkerDelete, dispatcher.Buffered(500), dispatcher.Logged())

	// Mission focus - sync (low volume, metadata)
	d.Register(":MISSION:FOCUS_START:", m.handleFocusStart, dispatcher.Logged())
	d.Register(":MISSION:FOCUS_END:", m.handleFocusEnd, dispatcher.Logged())
}

func (m *Manager) handleNewSoldier(e dispatcher.Event) (any, error) {
	obj, err := m.deps.ParserService.ParseSoldier(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to log new soldier: %w", err)
	}

	// Always cache for state handler lookups
	m.deps.EntityCache.AddSoldier(obj)

	if err := m.backend.AddSoldier(&obj); err != nil {
		return nil, fmt.Errorf("add soldier: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleNewVehicle(e dispatcher.Event) (any, error) {
	obj, err := m.deps.ParserService.ParseVehicle(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to log new vehicle: %w", err)
	}

	// Always cache for state handler lookups
	m.deps.EntityCache.AddVehicle(obj)

	if err := m.backend.AddVehicle(&obj); err != nil {
		return nil, fmt.Errorf("add vehicle: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleNewPlaced(e dispatcher.Event) (any, error) {
	obj, err := m.deps.ParserService.ParsePlacedObject(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to parse new placed object: %w", err)
	}

	// Cache for event handler lookups
	m.deps.EntityCache.AddPlacedObject(obj)

	if err := m.backend.AddPlacedObject(&obj); err != nil {
		return nil, fmt.Errorf("add placed object: %w", err)
	}
	return nil, nil
}

func (m *Manager) handlePlacedEvent(e dispatcher.Event) (any, error) {
	obj, err := m.deps.ParserService.ParsePlacedObjectEvent(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to parse placed event: %w", err)
	}

	// Validate placed object exists in cache
	if _, ok := m.deps.EntityCache.GetPlacedObject(obj.PlacedID); !ok {
		return nil, fmt.Errorf("placed object %d not found in cache", obj.PlacedID)
	}

	if err := m.backend.RecordPlacedObjectEvent(&obj); err != nil {
		return nil, fmt.Errorf("record placed event: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleStructureCreate(e dispatcher.Event) (any, error) {
	evt, err := m.deps.ParserService.ParseStructureCreate(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to parse mission structure: %w", err)
	}
	if err := m.backend.RecordGeneralEvent(&evt); err != nil {
		return nil, fmt.Errorf("record mission structure: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleStructureDelete(e dispatcher.Event) (any, error) {
	evt, err := m.deps.ParserService.ParseStructureDelete(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to parse mission structure delete: %w", err)
	}
	if err := m.backend.RecordGeneralEvent(&evt); err != nil {
		return nil, fmt.Errorf("record mission structure delete: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleLaserState(e dispatcher.Event) (any, error) {
	evt, err := m.deps.ParserService.ParseLaserState(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to parse laser state: %w", err)
	}
	if err := m.backend.RecordGeneralEvent(&evt); err != nil {
		return nil, fmt.Errorf("record laser state: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleLaserDelete(e dispatcher.Event) (any, error) {
	evt, err := m.deps.ParserService.ParseLaserDelete(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to parse laser delete: %w", err)
	}
	if err := m.backend.RecordGeneralEvent(&evt); err != nil {
		return nil, fmt.Errorf("record laser delete: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleSoldierState(e dispatcher.Event) (any, error) {
	obj, err := m.deps.ParserService.ParseSoldierState(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to log soldier state: %w", err)
	}

	// Validate soldier exists in cache; fill GroupID/Side if empty
	soldier, ok := m.deps.EntityCache.GetSoldier(obj.SoldierID)
	if !ok {
		return nil, ErrTooEarlyForStateAssociation
	}
	if obj.GroupID == "" {
		obj.GroupID = soldier.GroupID
	}
	if obj.Side == "" {
		obj.Side = soldier.Side
	}

	// Player takeover: update cached entity when isPlayer escalates or player name changes and non-empty
	if obj.IsPlayer && (!soldier.IsPlayer || (obj.UnitName != "" && soldier.UnitName != obj.UnitName)) {
		soldier.IsPlayer = true
		if obj.UnitName != "" {
			soldier.UnitName = obj.UnitName
		}
		m.deps.EntityCache.UpdateSoldier(soldier)
	}

	if err := m.backend.RecordSoldierState(&obj); err != nil {
		return nil, fmt.Errorf("record soldier state: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleVehicleState(e dispatcher.Event) (any, error) {
	obj, err := m.deps.ParserService.ParseVehicleState(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to log vehicle state: %w", err)
	}

	// Validate vehicle exists in cache
	if _, ok := m.deps.EntityCache.GetVehicle(obj.VehicleID); !ok {
		return nil, ErrTooEarlyForStateAssociation
	}

	if err := m.backend.RecordVehicleState(&obj); err != nil {
		return nil, fmt.Errorf("record vehicle state: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleTimeState(e dispatcher.Event) (any, error) {
	obj, err := m.deps.ParserService.ParseTimeState(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to log time state: %w", err)
	}

	if err := m.backend.RecordTimeState(&obj); err != nil {
		return nil, fmt.Errorf("record time state: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleProjectileEvent(e dispatcher.Event) (any, error) {
	parsed, err := m.deps.ParserService.ParseProjectileEvent(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to log projectile event: %w", err)
	}

	coreEvent := core.ProjectileEvent{
		CaptureFrame:    parsed.CaptureFrame,
		FirerObjectID:   parsed.FirerObjectID,
		VehicleObjectID: parsed.VehicleObjectID,
		WeaponDisplay:   parsed.WeaponDisplay,
		MagazineDisplay: parsed.MagazineDisplay,
		MuzzleDisplay:   parsed.MuzzleDisplay,
		SimulationType:  parsed.SimulationType,
		MagazineIcon:    parsed.MagazineIcon,
		Trajectory:      parsed.Trajectory,
		Hits:            m.classifyHitParts(parsed.HitParts),
	}

	if err := m.backend.RecordProjectileEvent(&coreEvent); err != nil {
		return nil, fmt.Errorf("record projectile event: %w", err)
	}
	return nil, nil
}

// classifyHitParts classifies each HitPart as soldier or vehicle hit using EntityCache.
func (m *Manager) classifyHitParts(hitParts []parser.HitPart) []core.ProjectileHit {
	var hits []core.ProjectileHit
	for _, hp := range hitParts {
		if _, ok := m.deps.EntityCache.GetSoldier(hp.EntityID); ok {
			soldierID := hp.EntityID
			hits = append(hits, core.ProjectileHit{
				SoldierID:     &soldierID,
				CaptureFrame:  hp.CaptureFrame,
				Position:      hp.Position,
				ComponentsHit: hp.ComponentsHit,
			})
		} else if _, ok := m.deps.EntityCache.GetVehicle(hp.EntityID); ok {
			vehicleID := hp.EntityID
			hits = append(hits, core.ProjectileHit{
				VehicleID:     &vehicleID,
				CaptureFrame:  hp.CaptureFrame,
				Position:      hp.Position,
				ComponentsHit: hp.ComponentsHit,
			})
		} else {
			m.deps.LogManager.Logger().Warn("Hit entity not found in cache", "hitEntityID", hp.EntityID)
		}
	}
	return hits
}

// classifyEntity looks up an entity ID in the cache and returns
// a soldier or vehicle pointer accordingly. Both are nil if not found.
func (m *Manager) classifyEntity(id uint16) (soldierID *uint, vehicleID *uint) {
	if _, ok := m.deps.EntityCache.GetSoldier(id); ok {
		v := uint(id)
		return &v, nil
	}
	if _, ok := m.deps.EntityCache.GetVehicle(id); ok {
		v := uint(id)
		return nil, &v
	}
	return nil, nil
}

func (m *Manager) handleGeneralEvent(e dispatcher.Event) (any, error) {
	obj, err := m.deps.ParserService.ParseGeneralEvent(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to log general event: %w", err)
	}

	if err := m.backend.RecordGeneralEvent(&obj); err != nil {
		return nil, fmt.Errorf("record general event: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleSectorEvent(e dispatcher.Event) (any, error) {
	obj, err := m.deps.ParserService.ParseSectorEvent(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to parse sector event: %w", err)
	}

	if err := m.backend.RecordSectorEvent(&obj); err != nil {
		return nil, fmt.Errorf("record sector event: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleEndMissionEvent(e dispatcher.Event) (any, error) {
	obj, err := m.deps.ParserService.ParseEndMissionEvent(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to parse end mission event: %w", err)
	}

	if err := m.backend.RecordEndMissionEvent(&obj); err != nil {
		return nil, fmt.Errorf("record end mission event: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleKillEvent(e dispatcher.Event) (any, error) {
	parsed, err := m.deps.ParserService.ParseKillEvent(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to log kill event: %w", err)
	}

	coreEvent := core.KillEvent{
		Time:           parsed.Time,
		CaptureFrame:   parsed.CaptureFrame,
		WeaponVehicle:  parsed.WeaponVehicle,
		WeaponName:     parsed.WeaponName,
		WeaponMagazine: parsed.WeaponMagazine,
		EventText:      parsed.EventText,
		Distance:       parsed.Distance,
	}

	coreEvent.VictimSoldierID, coreEvent.VictimVehicleID = m.classifyEntity(parsed.VictimID)
	coreEvent.KillerSoldierID, coreEvent.KillerVehicleID = m.classifyEntity(parsed.KillerID)

	if err := m.backend.RecordKillEvent(&coreEvent); err != nil {
		return nil, fmt.Errorf("record kill event: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleChatEvent(e dispatcher.Event) (any, error) {
	obj, err := m.deps.ParserService.ParseChatEvent(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to log chat event: %w", err)
	}

	// Validate sender exists in cache if set
	if obj.SoldierID != nil {
		if _, ok := m.deps.EntityCache.GetSoldier(uint16(*obj.SoldierID)); !ok {
			return nil, fmt.Errorf("could not find soldier with ocap id %d for chat event", *obj.SoldierID)
		}
	}

	if err := m.backend.RecordChatEvent(&obj); err != nil {
		return nil, fmt.Errorf("record chat event: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleRadioEvent(e dispatcher.Event) (any, error) {
	obj, err := m.deps.ParserService.ParseRadioEvent(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to log radio event: %w", err)
	}

	// Validate sender exists in cache if set
	if obj.SoldierID != nil {
		if _, ok := m.deps.EntityCache.GetSoldier(uint16(*obj.SoldierID)); !ok {
			return nil, fmt.Errorf("could not find soldier with ocap id %d for radio event", *obj.SoldierID)
		}
	}

	if err := m.backend.RecordRadioEvent(&obj); err != nil {
		return nil, fmt.Errorf("record radio event: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleTelemetryEvent(e dispatcher.Event) (any, error) {
	obj, err := m.deps.ParserService.ParseTelemetryEvent(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to parse telemetry event: %w", err)
	}

	if err := m.backend.RecordTelemetryEvent(&obj); err != nil {
		return nil, fmt.Errorf("record telemetry event: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleAce3DeathEvent(e dispatcher.Event) (any, error) {
	obj, err := m.deps.ParserService.ParseAce3DeathEvent(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to log ace3 death event: %w", err)
	}

	// Validate soldier exists in cache
	if _, ok := m.deps.EntityCache.GetSoldier(uint16(obj.SoldierID)); !ok {
		return nil, fmt.Errorf("could not find soldier with ocap id %d for ace3 death event", obj.SoldierID)
	}

	// Validate lastDamageSource exists in cache if set
	if obj.LastDamageSourceID != nil {
		sourceID := uint16(*obj.LastDamageSourceID)
		if _, ok := m.deps.EntityCache.GetSoldier(sourceID); !ok {
			if _, ok := m.deps.EntityCache.GetVehicle(sourceID); !ok {
				return nil, fmt.Errorf("could not find entity with ocap id %d for ace3 death last damage source", sourceID)
			}
		}
	}

	if err := m.backend.RecordAce3DeathEvent(&obj); err != nil {
		return nil, fmt.Errorf("record ace3 death event: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleAce3UnconsciousEvent(e dispatcher.Event) (any, error) {
	obj, err := m.deps.ParserService.ParseAce3UnconsciousEvent(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to log ace3 unconscious event: %w", err)
	}

	// Validate soldier exists in cache
	if _, ok := m.deps.EntityCache.GetSoldier(uint16(obj.SoldierID)); !ok {
		return nil, fmt.Errorf("could not find soldier with ocap id %d for ace3 unconscious event", obj.SoldierID)
	}

	if err := m.backend.RecordAce3UnconsciousEvent(&obj); err != nil {
		return nil, fmt.Errorf("record ace3 unconscious event: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleSoldierDelete(e dispatcher.Event) (any, error) {
	id, frame, err := m.deps.ParserService.ParseSoldierDelete(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to parse soldier delete: %w", err)
	}
	return nil, m.backend.DeleteSoldier(id, frame)
}

func (m *Manager) handleVehicleDelete(e dispatcher.Event) (any, error) {
	id, frame, err := m.deps.ParserService.ParseVehicleDelete(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to parse vehicle delete: %w", err)
	}
	return nil, m.backend.DeleteVehicle(id, frame)
}

func (m *Manager) handleMarkerCreate(e dispatcher.Event) (any, error) {
	marker, err := m.deps.ParserService.ParseMarkerCreate(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to create marker: %w", err)
	}

	id, err := m.backend.AddMarker(&marker)
	if err != nil {
		return nil, fmt.Errorf("add marker: %w", err)
	}
	// Cache the assigned ID so state updates can find this marker
	m.deps.MarkerCache.Set(marker.MarkerName, id)

	return nil, nil
}

func (m *Manager) handleMarkerMove(e dispatcher.Event) (any, error) {
	parsed, err := m.deps.ParserService.ParseMarkerMove(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to log marker move: %w", err)
	}

	// Resolve marker name to ID via cache
	markerID, ok := m.deps.MarkerCache.Get(parsed.MarkerName)
	if !ok {
		return nil, fmt.Errorf("marker %q not found in cache", parsed.MarkerName)
	}

	coreState := core.MarkerState{
		MarkerID:     markerID,
		CaptureFrame: parsed.CaptureFrame,
		Position:     parsed.Position,
		Direction:    parsed.Direction,
		Alpha:        parsed.Alpha,
		Text:         parsed.Text,
		Color:        parsed.Color,
		Size:         parsed.Size,
		MarkerType:   parsed.MarkerType,
		Brush:        parsed.Brush,
		Shape:        parsed.Shape,
		Time:         parsed.Time,
	}

	if err := m.backend.RecordMarkerState(&coreState); err != nil {
		return nil, fmt.Errorf("record marker state: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleMarkerDelete(e dispatcher.Event) (any, error) {
	dm, err := m.deps.ParserService.ParseMarkerDelete(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to delete marker: %w", err)
	}

	if err := m.backend.DeleteMarker(dm); err != nil {
		return nil, fmt.Errorf("delete marker: %w", err)
	}
	return nil, nil
}

func (m *Manager) handleFocusStart(e dispatcher.Event) (any, error) {
	frame, err := m.deps.ParserService.ParseFocusStart(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to parse focus start: %w", err)
	}
	return nil, m.backend.SetFocusStart(frame)
}

func (m *Manager) handleFocusEnd(e dispatcher.Event) (any, error) {
	frame, err := m.deps.ParserService.ParseFocusEnd(e.Args)
	if err != nil {
		return nil, fmt.Errorf("failed to parse focus end: %w", err)
	}
	return nil, m.backend.SetFocusEnd(frame)
}
