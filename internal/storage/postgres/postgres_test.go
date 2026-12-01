package postgres

import (
	"database/sql"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OCAP2/extension/v5/internal/cache"
	"github.com/OCAP2/extension/v5/internal/config"
	"github.com/OCAP2/extension/v5/internal/logging"
	"github.com/OCAP2/extension/v5/internal/model"
	"github.com/OCAP2/extension/v5/internal/queue"
	"github.com/OCAP2/extension/v5/internal/storage"
	"github.com/OCAP2/extension/v5/pkg/core"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/callbacks"
)

// newTestBackend creates a Backend with no DB (queue-only mode for unit testing).
func newTestBackend() *Backend {
	return New(Dependencies{
		DB:          nil,
		EntityCache: cache.NewEntityCache(),
		MarkerCache: cache.NewMarkerCache(),
		LogManager:  logging.NewSlogManager(),
	})
}

// Compile-time interface check
var _ storage.Backend = (*Backend)(nil)

func TestNew(t *testing.T) {
	b := newTestBackend()
	require.NotNil(t, b)
}

func TestInitClose(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{
		SkipDefaultTransaction: true,
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	b := New(Dependencies{
		DB:          db,
		EntityCache: cache.NewEntityCache(),
		MarkerCache: cache.NewMarkerCache(),
		LogManager:  logging.NewSlogManager(),
	})

	err = b.Init()
	require.NoError(t, err)
	require.NotNil(t, b.queues)
	require.NotNil(t, b.stopChan)

	err = b.Close()
	require.NoError(t, err)
}

func TestInitConnectFailure(t *testing.T) {
	original := connectPostgres
	connectPostgres = func(config.PostgresConfig) (*gorm.DB, error) { return nil, errors.New("synthetic connect failure") }
	t.Cleanup(func() { connectPostgres = original })
	backend := New(Dependencies{EntityCache: cache.NewEntityCache(), MarkerCache: cache.NewMarkerCache(), LogManager: logging.NewSlogManager()})
	require.ErrorContains(t, backend.Init(), "failed to connect to postgres")
}

func TestConnectSyntheticSQLConnections(t *testing.T) {
	original := openPostgresGORM
	t.Cleanup(func() { openPostgresGORM = original })

	t.Run("open failure", func(t *testing.T) {
		openPostgresGORM = func(gorm.Dialector, *gorm.Config) (*gorm.DB, error) {
			return nil, errors.New("synthetic open failure")
		}
		_, err := Connect(config.PostgresConfig{})
		require.ErrorContains(t, err, "synthetic open failure")
	})
	t.Run("sql handle failure", func(t *testing.T) {
		originalHandle := gormDBHandle
		gormDBHandle = func(*gorm.DB) (*sql.DB, error) { return nil, errors.New("synthetic sql handle failure") }
		t.Cleanup(func() { gormDBHandle = originalHandle })
		openPostgresGORM = func(gorm.Dialector, *gorm.Config) (*gorm.DB, error) {
			return &gorm.DB{}, nil
		}
		_, err := Connect(config.PostgresConfig{})
		require.ErrorContains(t, err, "failed to access sql interface")
	})

	t.Run("ping failure", func(t *testing.T) {
		openPostgresGORM = func(gorm.Dialector, *gorm.Config) (*gorm.DB, error) {
			db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{})
			if err != nil {
				return nil, err
			}
			sqlDB, err := db.DB()
			if err != nil {
				return nil, err
			}
			require.NoError(t, sqlDB.Close())
			return db, nil
		}
		_, err := Connect(config.PostgresConfig{})
		require.ErrorContains(t, err, "failed to validate connection")
	})

	t.Run("valid connection", func(t *testing.T) {
		var db *gorm.DB
		openPostgresGORM = func(gorm.Dialector, *gorm.Config) (*gorm.DB, error) {
			var err error
			db, err = gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{})
			return db, err
		}
		got, err := Connect(config.PostgresConfig{})
		require.NoError(t, err)
		require.Same(t, db, got)
		sqlDB, err := got.DB()
		require.NoError(t, err)
		require.Equal(t, 10, sqlDB.Stats().MaxOpenConnections)
		require.NoError(t, sqlDB.Close())
	})
}

func TestSetupDBFailureBranches(t *testing.T) {
	db := newTestDB(t)
	backend := New(Dependencies{DB: db, EntityCache: cache.NewEntityCache(), MarkerCache: cache.NewMarkerCache(), LogManager: logging.NewSlogManager()})

	t.Run("group info insert", func(t *testing.T) {
		original := groupInfoInserter
		groupInfoInserter = func(*gorm.DB, *model.OcapInfo) error { return errors.New("synthetic info failure") }
		t.Cleanup(func() { groupInfoInserter = original })
		require.NoError(t, db.Migrator().DropTable(&model.OcapInfo{}))
		require.ErrorContains(t, backend.setupDB(), "failed to create ocap_info entry")
	})

	t.Run("PostGIS error", func(t *testing.T) {
		originalName := databaseName
		databaseName = func(*gorm.DB) string { return "postgres" }
		t.Cleanup(func() { databaseName = originalName })
		require.ErrorContains(t, backend.setupDB(), "failed to create PostGIS Extension")
	})
	t.Run("PostGIS success", func(t *testing.T) {
		originalName := databaseName
		databaseName = func(*gorm.DB) string { return "postgres" }
		t.Cleanup(func() { databaseName = originalName })
		raw := db.Callback().Raw()
		executed := false
		require.NoError(t, raw.Replace("gorm:raw", func(tx *gorm.DB) {
			if tx.Statement.SQL.String() == "CREATE Extension IF NOT EXISTS postgis;" {
				executed = true
				return
			}
			callbacks.RawExec(tx)
		}))
		t.Cleanup(func() { require.NoError(t, raw.Replace("gorm:raw", callbacks.RawExec)) })
		require.NoError(t, backend.setupDB())
		require.True(t, executed)
	})

	t.Run("schema migration error", func(t *testing.T) {
		original := schemaMigrator
		schemaMigrator = func(*gorm.DB) error { return errors.New("synthetic migration failure") }
		t.Cleanup(func() { schemaMigrator = original })
		require.ErrorContains(t, backend.setupDB(), "failed to migrate schema")
	})
}

func TestInitSetupFailure(t *testing.T) {
	db := newTestDB(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	backend := New(Dependencies{DB: db, EntityCache: cache.NewEntityCache(), MarkerCache: cache.NewMarkerCache(), LogManager: logging.NewSlogManager()})
	require.ErrorContains(t, backend.Init(), "failed to setup DB")
}

func TestInitWithSyntheticConnection(t *testing.T) {
	original := connectPostgres
	connectPostgres = func(config.PostgresConfig) (*gorm.DB, error) {
		return gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{SkipDefaultTransaction: true})
	}
	t.Cleanup(func() { connectPostgres = original })
	backend := New(Dependencies{EntityCache: cache.NewEntityCache(), MarkerCache: cache.NewMarkerCache(), LogManager: logging.NewSlogManager()})
	require.NoError(t, backend.Init())
	require.True(t, backend.dbReady)
	require.NoError(t, backend.Close())
}

func TestSetupDBAutoMigrateFailure(t *testing.T) {
	db := newTestDB(t)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	backend := New(Dependencies{DB: db, EntityCache: cache.NewEntityCache(), MarkerCache: cache.NewMarkerCache(), LogManager: logging.NewSlogManager()})
	require.ErrorContains(t, backend.setupDB(), "failed to auto-migrate OcapInfo")
}

func TestAddSoldier_QueuesToInternalQueue(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	soldier := &core.Soldier{
		ID:       42,
		UnitName: "Test Soldier",
		Side:     "WEST",
	}

	err := b.AddSoldier(soldier)
	require.NoError(t, err)
	assert.Equal(t, 1, b.queues.Soldiers.Len())
}

func TestAddVehicle_QueuesToInternalQueue(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	vehicle := &core.Vehicle{
		ID:          10,
		OcapType:    "car",
		DisplayName: "Hunter",
	}

	err := b.AddVehicle(vehicle)
	require.NoError(t, err)
	assert.Equal(t, 1, b.queues.Vehicles.Len())
}

func TestAddMarker_NoDB_NoError(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	marker := &core.Marker{
		MarkerName: "TestMarker",
		MarkerType: "mil_dot",
	}

	id, err := b.AddMarker(marker)
	require.NoError(t, err)
	assert.Equal(t, uint(0), id, "no DB → ID should be 0")
}

func TestRecordSoldierState_QueuesToInternalQueue(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	state := &core.SoldierState{
		SoldierID:    42,
		CaptureFrame: 100,
		Position:     core.Position3D{X: 100, Y: 200, Z: 10},
	}

	err := b.RecordSoldierState(state)
	require.NoError(t, err)
	assert.Equal(t, 1, b.queues.SoldierStates.Len())
}

func TestRecordVehicleState_QueuesToInternalQueue(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	state := &core.VehicleState{
		VehicleID:    10,
		CaptureFrame: 50,
	}

	err := b.RecordVehicleState(state)
	require.NoError(t, err)
	assert.Equal(t, 1, b.queues.VehicleStates.Len())
}

func TestRecordMarkerState_QueuesToInternalQueue(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	state := &core.MarkerState{
		MarkerID:     5,
		CaptureFrame: 100,
	}

	err := b.RecordMarkerState(state)
	require.NoError(t, err)
	assert.Equal(t, 1, b.queues.MarkerStates.Len())
}

func TestRecordProjectileEvent_QueuesToInternalQueue(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	event := &core.ProjectileEvent{
		FirerObjectID: 1,
		CaptureFrame:  620,
		Trajectory: []core.TrajectoryPoint{
			{Position: core.Position3D{X: 100, Y: 200, Z: 10}, FrameNum: 620},
			{Position: core.Position3D{X: 110, Y: 210, Z: 11}, FrameNum: 621},
		},
	}

	err := b.RecordProjectileEvent(event)
	require.NoError(t, err)
	assert.Equal(t, 1, b.queues.ProjectileEvents.Len())
}

func TestRecordGeneralEvent_QueuesToInternalQueue(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	event := &core.GeneralEvent{
		Name:    "connected",
		Message: "Player1",
	}

	err := b.RecordGeneralEvent(event)
	require.NoError(t, err)
	assert.Equal(t, 1, b.queues.GeneralEvents.Len())
}

func TestRecordSectorEvent_QueuesToGeneralEvents(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	event := &core.SectorEvent{
		CaptureFrame: 100,
		Name:         "captured",
		ObjectType:   "sector",
		UnitName:     "Sector Alpha",
		Side:         "WEST",
		PosX:         100.5,
		PosY:         200.3,
	}

	err := b.RecordSectorEvent(event)
	require.NoError(t, err)
	assert.Equal(t, 1, b.queues.GeneralEvents.Len())
}

func TestRecordEndMissionEvent_QueuesToGeneralEvents(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	event := &core.EndMissionEvent{
		CaptureFrame: 500,
		Side:         "WEST",
		Message:      "BLUFOR wins",
	}

	err := b.RecordEndMissionEvent(event)
	require.NoError(t, err)
	assert.Equal(t, 1, b.queues.GeneralEvents.Len())
}

func TestRecordKillEvent_QueuesToInternalQueue(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	victimID := uint(5)
	event := &core.KillEvent{
		CaptureFrame:    100,
		VictimSoldierID: &victimID,
	}

	err := b.RecordKillEvent(event)
	require.NoError(t, err)
	assert.Equal(t, 1, b.queues.KillEvents.Len())
}

func TestRecordChatEvent_QueuesToInternalQueue(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	event := &core.ChatEvent{
		Channel: "Global",
		Message: "Hello",
	}

	err := b.RecordChatEvent(event)
	require.NoError(t, err)
	assert.Equal(t, 1, b.queues.ChatEvents.Len())
}

func TestRecordRadioEvent_QueuesToInternalQueue(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	event := &core.RadioEvent{
		Radio:     "AN/PRC-152",
		RadioType: "SW",
	}

	err := b.RecordRadioEvent(event)
	require.NoError(t, err)
	assert.Equal(t, 1, b.queues.RadioEvents.Len())
}

func TestRecordAce3DeathEvent_QueuesToInternalQueue(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	event := &core.Ace3DeathEvent{
		SoldierID: 5,
		Reason:    "BLOODLOSS",
	}

	err := b.RecordAce3DeathEvent(event)
	require.NoError(t, err)
	assert.Equal(t, 1, b.queues.Ace3DeathEvents.Len())
}

func TestRecordAce3UnconsciousEvent_QueuesToInternalQueue(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	event := &core.Ace3UnconsciousEvent{
		SoldierID:     5,
		IsUnconscious: true,
	}

	err := b.RecordAce3UnconsciousEvent(event)
	require.NoError(t, err)
	assert.Equal(t, 1, b.queues.Ace3UnconsciousEvents.Len())
}

func TestAddPlacedObject_QueuesToInternalQueue(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	obj := &core.PlacedObject{
		ID:          50,
		DisplayName: "APERS Mine",
		ClassName:   "APERSMine_Range_Mag",
		Side:        "WEST",
	}

	err := b.AddPlacedObject(obj)
	require.NoError(t, err)
	assert.Equal(t, 1, b.queues.PlacedObjects.Len())
}

func TestRecordPlacedObjectEvent_QueuesToInternalQueue(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	event := &core.PlacedObjectEvent{
		CaptureFrame: 500,
		PlacedID:     50,
		EventType:    "detonated",
	}

	err := b.RecordPlacedObjectEvent(event)
	require.NoError(t, err)
	assert.Equal(t, 1, b.queues.PlacedObjectEvents.Len())
}

func TestRecordTimeState_IsNoOp(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	ts := &core.TimeState{
		CaptureFrame: 100,
	}

	err := b.RecordTimeState(ts)
	require.NoError(t, err)
	// No queue for TimeState — it's a no-op
}

func TestRecordFiredEvent_IsNoOp(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	err := b.RecordFiredEvent(&core.FiredEvent{})
	require.NoError(t, err)
}

func TestRecordHitEvent_IsNoOp(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	err := b.RecordHitEvent(&core.HitEvent{})
	require.NoError(t, err)
}

func TestStartMission_NoDB_NoOp(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	err := b.StartMission(&core.Mission{}, &core.World{})
	require.NoError(t, err)
}

func TestStartMission_WithDB(t *testing.T) {
	db := newTestDB(t)

	b := New(Dependencies{
		DB:          db,
		EntityCache: cache.NewEntityCache(),
		MarkerCache: cache.NewMarkerCache(),
		LogManager:  logging.NewSlogManager(),
	})
	require.NoError(t, b.Init())
	defer func() { require.NoError(t, b.Close()) }()

	mission := &core.Mission{
		MissionName: "Test Mission",
		Author:      "Test Author",
		StartTime:   time.Now(),
		Addons: []core.Addon{
			{Name: "CBA_A3", WorkshopID: "450814997"},
			{Name: "ACE3", WorkshopID: "463939057"},
		},
	}
	world := &core.World{
		WorldName:   "altis",
		DisplayName: "Altis",
		WorldSize:   30720,
	}

	err := b.StartMission(mission, world)
	require.NoError(t, err)

	assert.NotZero(t, mission.ID, "mission should get DB-assigned ID")
	assert.NotZero(t, world.ID, "world should get DB-assigned ID")
	assert.Equal(t, uint64(mission.ID), b.missionID.Load(), "backend missionID should be set")

	// Verify DB state
	var missionCount, worldCount, addonCount int64
	db.Model(&model.Mission{}).Count(&missionCount)
	db.Model(&model.World{}).Count(&worldCount)
	db.Model(&model.Addon{}).Count(&addonCount)

	assert.Equal(t, int64(1), missionCount)
	assert.Equal(t, int64(1), worldCount)
	assert.Equal(t, int64(2), addonCount)

	// Second call with same addons should reuse them (get-or-create)
	mission2 := &core.Mission{
		MissionName: "Test Mission 2",
		StartTime:   time.Now(),
		Addons: []core.Addon{
			{Name: "CBA_A3", WorkshopID: "450814997"},
		},
	}
	err = b.StartMission(mission2, world)
	require.NoError(t, err)

	db.Model(&model.Addon{}).Count(&addonCount)
	assert.Equal(t, int64(2), addonCount, "addons should be reused, not duplicated")
	assert.Equal(t, uint64(mission2.ID), b.missionID.Load(), "missionID should update to latest")
}

func TestStartMissionFailures(t *testing.T) {
	t.Run("addon lookup", func(t *testing.T) {
		db := newTestDB(t)
		require.NoError(t, db.Migrator().DropTable(&model.Addon{}))
		backend := New(Dependencies{DB: db, EntityCache: cache.NewEntityCache(), MarkerCache: cache.NewMarkerCache(), LogManager: logging.NewSlogManager()})
		mission := &core.Mission{Addons: []core.Addon{{Name: "missing table"}}}
		err := backend.StartMission(mission, &core.World{WorldName: "Altis"})
		require.ErrorContains(t, err, "failed to find addon")
	})

	t.Run("addon create", func(t *testing.T) {
		db := newTestDB(t)
		require.NoError(t, db.Exec(`CREATE TRIGGER reject_addon BEFORE INSERT ON addons BEGIN SELECT RAISE(FAIL, 'addon rejected'); END`).Error)
		backend := New(Dependencies{DB: db, EntityCache: cache.NewEntityCache(), MarkerCache: cache.NewMarkerCache(), LogManager: logging.NewSlogManager()})
		err := backend.StartMission(&core.Mission{Addons: []core.Addon{{Name: "blocked"}}}, &core.World{WorldName: "Altis"})
		require.ErrorContains(t, err, "failed to create addon")
	})

	t.Run("world insert", func(t *testing.T) {
		db := newTestDB(t)
		require.NoError(t, db.Exec(`CREATE TRIGGER reject_world BEFORE INSERT ON worlds BEGIN SELECT RAISE(FAIL, 'world rejected'); END`).Error)
		backend := New(Dependencies{DB: db, EntityCache: cache.NewEntityCache(), MarkerCache: cache.NewMarkerCache(), LogManager: logging.NewSlogManager()})
		err := backend.StartMission(&core.Mission{}, &core.World{WorldName: "Altis"})
		require.ErrorContains(t, err, "failed to get or insert world")
	})

	t.Run("mission insert", func(t *testing.T) {
		db := newTestDB(t)
		require.NoError(t, db.Exec(`CREATE TRIGGER reject_mission BEFORE INSERT ON missions BEGIN SELECT RAISE(FAIL, 'mission rejected'); END`).Error)
		backend := New(Dependencies{DB: db, EntityCache: cache.NewEntityCache(), MarkerCache: cache.NewMarkerCache(), LogManager: logging.NewSlogManager()})
		err := backend.StartMission(&core.Mission{}, &core.World{WorldName: "Altis"})
		require.ErrorContains(t, err, "failed to insert new mission")
	})
}

func TestSetMissionID(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	assert.Equal(t, uint64(0), b.missionID.Load())
	b.SetMissionID(42)
	assert.Equal(t, uint64(42), b.missionID.Load())
}

func TestSetupDB_CreatesOcapInfo(t *testing.T) {
	// Use a raw DB without prior AutoMigrate so setupDB creates the OcapInfo table and seed row
	rawDB, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{
		SkipDefaultTransaction: true,
	})
	require.NoError(t, err)
	sqlDB, err := rawDB.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)

	b := New(Dependencies{
		DB:          rawDB,
		EntityCache: cache.NewEntityCache(),
		MarkerCache: cache.NewMarkerCache(),
		LogManager:  logging.NewSlogManager(),
	})

	// Init calls setupDB
	err = b.Init()
	require.NoError(t, err)
	defer func() { require.NoError(t, b.Close()) }()

	var info model.OcapInfo
	require.NoError(t, rawDB.First(&info).Error)
	assert.Equal(t, "OCAP", info.GroupName)

	// Verify full schema was migrated
	assert.True(t, rawDB.Migrator().HasTable(&model.Mission{}))
}

func TestEndMission_IsNoOp(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	err := b.EndMission("")
	require.NoError(t, err)
}

func TestDeleteSoldier_IsNoOp(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	err := b.DeleteSoldier(42, 500)
	require.NoError(t, err)
}

func TestDeleteVehicle_IsNoOp(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	err := b.DeleteVehicle(10, 750)
	require.NoError(t, err)
}

func TestSetFocusStart_IsNoOp(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	err := b.SetFocusStart(100)
	require.NoError(t, err)
}

func TestSetFocusEnd_IsNoOp(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	err := b.SetFocusEnd(500)
	require.NoError(t, err)
}

func TestDeleteMarker_PushesAlphaZeroState(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	// Pre-populate marker cache
	b.deps.MarkerCache.Set("TestMarker", 42)

	require.NoError(t, b.DeleteMarker(&core.DeleteMarker{Name: "TestMarker", EndFrame: 500}))

	assert.Equal(t, 1, b.queues.MarkerStates.Len())
	items := b.queues.MarkerStates.GetAndEmpty()
	require.Len(t, items, 1)
	assert.Equal(t, uint(42), items[0].MarkerID)
	assert.Equal(t, float32(0), items[0].Alpha)
	assert.Equal(t, uint(500), items[0].CaptureFrame)
}

func TestDeleteMarker_UnknownMarker_NoOp(t *testing.T) {
	b := newTestBackend()
	b.Init() //nolint:errcheck // Init fails (no postgres) but queues are created for testing
	defer func() { require.NoError(t, b.Close()) }()

	require.NoError(t, b.DeleteMarker(&core.DeleteMarker{Name: "NonExistent", EndFrame: 500}))

	assert.Equal(t, 0, b.queues.MarkerStates.Len())
}

// newTestDB creates an in-memory SQLite DB with auto-migrated tables.
// MaxOpenConns=1 ensures all operations use the same connection (in-memory
// SQLite databases are per-connection, so multiple connections would each
// see an empty database).
func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{
		SkipDefaultTransaction: true,
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(model.DatabaseModels...))
	return db
}

func noopLog(_, _, _ string) {}

func TestWriteQueue_Success(t *testing.T) {
	db := newTestDB(t)
	q := queue.New[model.Soldier]()

	now := time.Now()
	q.Push(model.Soldier{ObjectID: 1, MissionID: 1, UnitName: "Alpha", JoinTime: now})
	q.Push(model.Soldier{ObjectID: 2, MissionID: 1, UnitName: "Bravo", JoinTime: now})

	writeQueue(db, q, "soldiers", noopLog, nil, nil)

	assert.True(t, q.Empty(), "queue should be drained after successful write")

	var count int64
	db.Model(&model.Soldier{}).Count(&count)
	assert.Equal(t, int64(2), count)
}

func TestWriteQueue_EmptyQueue(t *testing.T) {
	db := newTestDB(t)
	q := queue.New[model.Soldier]()

	// Should be a no-op
	writeQueue(db, q, "soldiers", noopLog, nil, nil)

	var count int64
	db.Model(&model.Soldier{}).Count(&count)
	assert.Equal(t, int64(0), count)
}

func TestWriteQueue_PrepareCallback(t *testing.T) {
	db := newTestDB(t)
	q := queue.New[model.Soldier]()

	q.Push(model.Soldier{ObjectID: 1, UnitName: "Alpha", JoinTime: time.Now()})

	prepareCalled := false
	writeQueue(db, q, "soldiers", noopLog, func(items []model.Soldier) {
		prepareCalled = true
		for i := range items {
			items[i].MissionID = 99
		}
	}, nil)

	assert.True(t, prepareCalled)

	var soldier model.Soldier
	db.First(&soldier)
	assert.Equal(t, uint(99), soldier.MissionID)
}

func TestWriteQueue_OnSuccessCallback(t *testing.T) {
	db := newTestDB(t)
	q := queue.New[model.Soldier]()

	q.Push(model.Soldier{ObjectID: 1, MissionID: 1, UnitName: "Alpha", JoinTime: time.Now()})

	successCalled := false
	writeQueue(db, q, "soldiers", noopLog, nil, func(items []model.Soldier) {
		successCalled = true
		assert.Len(t, items, 1)
	})

	assert.True(t, successCalled)
}

func TestWriteQueue_FailureRequeues(t *testing.T) {
	db := newTestDB(t)
	// Drop the table so the insert fails
	require.NoError(t, db.Migrator().DropTable(&model.Soldier{}))

	q := queue.New[model.Soldier]()
	q.Push(model.Soldier{ObjectID: 1, MissionID: 1, UnitName: "Alpha", JoinTime: time.Now()})

	var logged atomic.Bool
	logFn := func(_, _, _ string) { logged.Store(true) }

	writeQueue(db, q, "soldiers", logFn, nil, nil)

	assert.True(t, logged.Load(), "error should be logged")
	assert.Equal(t, 1, q.Len(), "failed items should be re-queued")
}

func TestAddMarker_WithDB(t *testing.T) {
	db := newTestDB(t)

	// Create a mission first (foreign key)
	db.Create(&model.Mission{MissionName: "test"})

	b := New(Dependencies{
		DB:          db,
		EntityCache: cache.NewEntityCache(),
		MarkerCache: cache.NewMarkerCache(),
		LogManager:  logging.NewSlogManager(),
	})
	b.missionID.Store(1)
	require.NoError(t, b.Init())
	defer func() { require.NoError(t, b.Close()) }()

	marker := &core.Marker{
		MarkerName: "TestMarker",
		MarkerType: "mil_dot",
		Text:       "HQ",
	}

	id, err := b.AddMarker(marker)
	require.NoError(t, err)
	assert.NotZero(t, id, "returned ID should be assigned by DB")

	var count int64
	db.Model(&model.Marker{}).Count(&count)
	assert.Equal(t, int64(1), count)
}

func TestAddMarker_DBFailure(t *testing.T) {
	db := newTestDB(t)
	require.NoError(t, db.Exec(`CREATE TRIGGER reject_marker BEFORE INSERT ON markers BEGIN SELECT RAISE(FAIL, 'marker rejected'); END`).Error)
	backend := New(Dependencies{DB: db, EntityCache: cache.NewEntityCache(), MarkerCache: cache.NewMarkerCache(), LogManager: logging.NewSlogManager()})
	require.NoError(t, backend.Init())
	t.Cleanup(func() { require.NoError(t, backend.Close()) })
	_, err := backend.AddMarker(&core.Marker{MarkerName: "blocked"})
	require.ErrorContains(t, err, "failed to insert marker")
}

func TestDeleteMarker_WithDB(t *testing.T) {
	db := newTestDB(t)
	require.NoError(t, db.Create(&model.Mission{MissionName: "test"}).Error)
	marker := model.Marker{MissionID: 1, MarkerName: "delete me"}
	require.NoError(t, db.Create(&marker).Error)
	backend := New(Dependencies{DB: db, EntityCache: cache.NewEntityCache(), MarkerCache: cache.NewMarkerCache(), LogManager: logging.NewSlogManager()})
	backend.queues = newQueues()
	backend.deps.MarkerCache.Set(marker.MarkerName, marker.ID)
	require.NoError(t, backend.DeleteMarker(&core.DeleteMarker{Name: marker.MarkerName, EndFrame: 12}))
	require.Equal(t, 1, backend.queues.MarkerStates.Len())
	var deleted bool
	require.NoError(t, db.Model(&model.Marker{}).Where("id = ?", marker.ID).Select("is_deleted").Scan(&deleted).Error)
	require.True(t, deleted)
}

func TestStartDBWriters_DrainsQueues(t *testing.T) {
	db := newTestDB(t)

	// Create a mission first (foreign key)
	db.Create(&model.Mission{MissionName: "test"})

	b := New(Dependencies{
		DB:          db,
		EntityCache: cache.NewEntityCache(),
		MarkerCache: cache.NewMarkerCache(),
		LogManager:  logging.NewSlogManager(),
	})
	b.missionID.Store(1)
	require.NoError(t, b.Init())
	defer func() { require.NoError(t, b.Close()) }()

	// Push items via the public API (which queues GORM models internally)
	require.NoError(t, b.AddSoldier(&core.Soldier{ID: 1, UnitName: "Alpha", Side: "WEST"}))
	require.NoError(t, b.AddVehicle(&core.Vehicle{ID: 2, ClassName: "Humvee"}))
	require.NoError(t, b.RecordSoldierState(&core.SoldierState{SoldierID: 1}))
	require.NoError(t, b.RecordVehicleState(&core.VehicleState{VehicleID: 2}))
	markerID, err := b.AddMarker(&core.Marker{MarkerName: "area", MarkerType: "ELLIPSE"})
	require.NoError(t, err)
	require.NoError(t, b.RecordMarkerState(&core.MarkerState{MarkerID: markerID, CaptureFrame: 1}))
	b.queues.Markers.Push(model.Marker{MissionID: 1, MarkerName: "queued marker"})
	b.queues.ProjectileEvents.Push(model.ProjectileEvent{
		FirerObjectID: 1, CaptureFrame: 1,
		HitSoldiers: []model.ProjectileHitsSoldier{{SoldierObjectID: 1}},
		HitVehicles: []model.ProjectileHitsVehicle{{VehicleObjectID: 2}},
	})
	require.NoError(t, b.RecordGeneralEvent(&core.GeneralEvent{Name: "connected", Message: "Player1"}))
	require.NoError(t, b.RecordKillEvent(&core.KillEvent{CaptureFrame: 1}))
	require.NoError(t, b.RecordChatEvent(&core.ChatEvent{Message: "hello", CaptureFrame: 1}))
	require.NoError(t, b.RecordRadioEvent(&core.RadioEvent{CaptureFrame: 1}))
	require.NoError(t, b.RecordTelemetryEvent(&core.TelemetryEvent{FpsAverage: 50, FpsMin: 30, CaptureFrame: 1}))
	require.NoError(t, b.RecordAce3DeathEvent(&core.Ace3DeathEvent{SoldierID: 1, CaptureFrame: 1}))
	require.NoError(t, b.RecordAce3UnconsciousEvent(&core.Ace3UnconsciousEvent{SoldierID: 1, CaptureFrame: 1}))
	require.NoError(t, b.AddPlacedObject(&core.PlacedObject{ID: 50, DisplayName: "Mine", JoinFrame: 1}))
	require.NoError(t, b.RecordPlacedObjectEvent(&core.PlacedObjectEvent{PlacedID: 50, EventType: "detonated", CaptureFrame: 100}))

	// Wait for all background writers to drain (they run on a 2s loop, so wait up to 5s)
	require.Eventually(t, func() bool {
		var soldierCount, vehicleCount, generalCount, fpsCount, placedCount, placedEventCount int64
		db.Model(&model.Soldier{}).Count(&soldierCount)
		db.Model(&model.Vehicle{}).Count(&vehicleCount)
		db.Model(&model.GeneralEvent{}).Count(&generalCount)
		db.Model(&model.ServerFpsEvent{}).Count(&fpsCount)
		db.Model(&model.PlacedObject{}).Count(&placedCount)
		db.Model(&model.PlacedObjectEvent{}).Count(&placedEventCount)
		return soldierCount > 0 && vehicleCount > 0 && generalCount > 0 && fpsCount > 0 && placedCount > 0 && placedEventCount > 0
	}, 5*time.Second, 100*time.Millisecond, "all queued records should be written to DB")
}

func TestStartDBWritersWaitsForDBReadyAndStops(t *testing.T) {
	backend := newTestBackend()
	backend.queues = newQueues()
	backend.stopChan = make(chan struct{})
	backend.startDBWriters()
	time.Sleep(1100 * time.Millisecond)
	require.NoError(t, backend.Close())
}
