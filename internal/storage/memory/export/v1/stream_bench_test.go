package v1

import (
	"io"
	"testing"

	"github.com/OCAP2/extension/v5/pkg/core"
)

func BenchmarkStream(b *testing.B) {
	const entityCount, frameCount = 40, 1000
	data := &MissionData{
		Mission:  &core.Mission{MissionName: "Synthetic mission", CaptureDelay: 0.1},
		World:    &core.World{WorldName: "Altis"},
		Soldiers: make(map[uint16]*SoldierRecord, entityCount),
	}
	for id := uint16(1); id <= entityCount; id++ {
		states := make([]core.SoldierState, frameCount)
		for i := range states {
			states[i] = core.SoldierState{
				SoldierID: id, CaptureFrame: core.Frame(i + 1),
				Position: core.Position3D{X: float64(i), Y: float64(id), Z: 5},
				UnitName: "Synthetic player", Side: "WEST", GroupID: "Alpha",
			}
		}
		data.Soldiers[id] = &SoldierRecord{
			Soldier: core.Soldier{ID: id, UnitName: "Synthetic player", Side: "WEST", JoinFrame: 1},
			States:  states,
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		if err := Stream(io.Discard, data); err != nil {
			b.Fatal(err)
		}
	}
}
