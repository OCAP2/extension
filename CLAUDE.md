# CLAUDE.md

@AGENTS.md

## Project Overview

Go native DLL extension for ArmA 3 that records gameplay/mission replay data to PostgreSQL, SQLite, or in-memory JSON.

## Build Commands

See the [build commands](README.md#building) for Windows and Linux shared libraries.

## Project Structure (Go Standard Layout)

```
/cmd/ocap_recorder/main.go   - Main application entry point
/internal/dispatcher/        - Event routing with async buffering
/internal/parser/            - Command parsing (args → core types)
/internal/worker/            - Handler registration and DB writer loop
/internal/storage/           - Storage backends (memory, postgres, sqlite, websocket)
/internal/model/             - GORM database models + converters
/internal/queue/             - Thread-safe queue implementations
/internal/cache/             - Entity caching layer
/internal/geo/               - Coordinate/geometry utilities
/pkg/a3interface/            - ArmA 3 extension interface (RVExtension exports, module path)
/pkg/core/                   - Core domain types (storage-agnostic)
Dockerfile                   - Builder image for the Windows DLL and Linux .so
go.mod, go.sum               - Go module dependencies
createViews.sql              - PostgreSQL materialized views
ocap_recorder.cfg.json.example - Configuration template
```

## Architecture

### DLL Entry Points (pkg/a3interface/)

CGo exports for ArmA 3 extension interface:
- `RVExtensionVersion()` - Returns version string
- `RVExtension()` - Legacy simple command handler
- `RVExtensionArgs()` - Main command dispatcher with arguments
- `RVExtensionRegisterCallback()` - Callback registration for async responses

### Command Processing (cmd/ocap_recorder/main.go)

- **Async channels:** Each command type has a buffered channel for non-blocking processing
- **Goroutines:** Dedicated goroutines consume from channels and process data
- **Thread-safe queues:** `internal/queue/queue.go` provides mutex-protected queues for DB batching

### Data Models (internal/model/model.go)

GORM models for PostgreSQL/SQLite:
- `Mission`, `World`, `Addon` - Mission metadata
- `Soldier`, `SoldierState` - Unit tracking with positions
- `Vehicle`, `VehicleState` - Vehicle tracking
- `ProjectileEvent`, `ProjectileHitsSoldier`, `ProjectileHitsVehicle` - Combat events
- `Marker`, `MarkerState` - Map marker tracking
- `PlacedObject`, `PlacedObjectEvent` - Placed object (mine/explosive) tracking

### Commands

All commands follow a `:RESOURCE:ACTION:` naming convention. New commands must use this pattern — resource noun first, then verb/qualifier (e.g., `:SOLDIER:CREATE:`, `:EVENT:KILL:`, `:SYS:INIT:`).

| Command | Purpose |
|---------|---------|
| `:SOLDIER:CREATE:`, `:VEHICLE:CREATE:` | Register new units/vehicles |
| `:SOLDIER:STATE:`, `:VEHICLE:STATE:` | Update position/state data |
| `:EVENT:PROJECTILE:`, `:EVENT:KILL:` | Combat events |
| `:EVENT:GENERAL:`, `:EVENT:CHAT:`, `:EVENT:RADIO:`, `:TELEMETRY:FRAME:` | General gameplay events |
| `:MARKER:CREATE:`, `:MARKER:STATE:`, `:MARKER:DELETE:` | Marker operations |
| `:PLACED:CREATE:`, `:PLACED:EVENT:` | Placed object (mine/explosive) lifecycle |
| `:ACE3:DEATH:`, `:ACE3:UNCONSCIOUS:` | ACE3 integration events |
| `:SYS:INIT:`, `:STORAGE:INIT:` | Initialize extension and storage |
| `:MISSION:START:`, `:MISSION:SAVE:`, `:MISSION:DISCARD:` | Begin/end recording, or end it unsaved |
| `:MISSION:KEEP:` | Keep a recording the game moves on from (it met the addon's save limits) |

### Data Flow

1. Game sends commands via `RVExtensionArgs()` → dispatched to appropriate channel
2. Goroutines consume channels → populate thread-safe queues
3. DB writer goroutines batch-insert from queues → PostgreSQL/SQLite
4. On mission end → JSON export compatible with OCAP2 web frontend

## Configuration

File: `ocap_recorder.cfg.json` (placed alongside DLL)

```json
{
  "logLevel": "info",
  "logsDir": "./ocaplogs",
  "defaultTag": "TvT",
  "api": {
    "serverUrl": "http://127.0.0.1:5000",
    "apiKey": "secret"
  },
  "db": {
    "host": "127.0.0.1",
    "port": "5432",
    "username": "postgres",
    "password": "postgres",
    "database": "ocap"
  },
  "storage": {
    "type": "memory",
    "memory": {
      "outputDir": "./recordings",
      "compressOutput": true
    },
    "sqlite": {
      "dumpInterval": "3m"
    }
  }
}
```

Storage types: `"memory"` (JSON export), `"postgres"` (PostgreSQL), `"sqlite"` (in-memory with periodic disk dump), `"websocket"` (real-time streaming to OCAP2 web server).

## Key Dependencies

- **GORM** - ORM for PostgreSQL/SQLite
- **peterstace/simplefeatures** - Geometry/GIS support
- **log/slog** - Structured logging (stdlib)
- **spf13/viper** - Configuration management
- **gorilla/websocket** - WebSocket client for streaming storage backend
