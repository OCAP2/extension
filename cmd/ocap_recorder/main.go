package main

/*
#include <stdlib.h>
#include <stdio.h>
#include <string.h>
*/
import "C" // This is required to import the C code

import (
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OCAP2/extension/v5/internal/api"
	"github.com/OCAP2/extension/v5/internal/cache"
	"github.com/OCAP2/extension/v5/internal/config"
	"github.com/OCAP2/extension/v5/internal/dispatcher"
	"github.com/OCAP2/extension/v5/internal/logging"
	intOtel "github.com/OCAP2/extension/v5/internal/otel"
	"github.com/OCAP2/extension/v5/internal/parser"
	"github.com/OCAP2/extension/v5/internal/storage"
	"github.com/OCAP2/extension/v5/internal/util"
	"github.com/OCAP2/extension/v5/internal/worker"
	"github.com/OCAP2/extension/v5/pkg/a3interface"

	"github.com/spf13/viper"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	"go.uber.org/automaxprocs/maxprocs"
)

// module defs - can be set at build time via ldflags
var (
	BuildVersion string = "dev"
	BuildCommit  string = "unknown"
	BuildDate    string = "unknown"

	Addon         string = "ocap"
	ExtensionName string = "ocap_recorder"
)

// main is required for buildmode=c-shared. The DLL is driven entirely by
// RVExtension* exports in pkg/a3interface; this entrypoint is never invoked.
func main() {}

// file paths
var (
	// ArmaDir is the path to the Arma 3 root directory. This is checked in init().
	ArmaDir string

	// AddonFolder is the path to the addon folder. It's coded here to be @ocap, but if the module path is located and isn't the A3 root, we'll use that instead. This allows someone to load the addon from elsewhere on their PC, or use a custom folder name. This is checked in init().
	AddonFolder string

	// ModulePath is the absolute path to this library file.
	ModulePath string

	// ModuleFolder is the parent folder of ModulePath
	ModuleFolder string

	InitLogFilePath string
	InitLogFile     *os.File
	OcapLogFilePath string
	OcapLogFile     *os.File
)

// global variables
var (
	// SlogManager handles all slog-based logging
	SlogManager *logging.SlogManager

	// Logger is the slog logger (convenience reference)
	Logger *slog.Logger

	// OTelProvider handles OpenTelemetry
	OTelProvider *intOtel.Provider

	// EntityCache is a map of all entities in the current mission, used to find associated entities by ocapID for entity state processing
	EntityCache *cache.EntityCache = cache.NewEntityCache()

	// MarkerCache maps marker names to their database IDs for the current mission
	MarkerCache *cache.MarkerCache = cache.NewMarkerCache()

	SessionStartTime time.Time = time.Now()

	addonVersion string = "unknown"

	// storageReady is closed when storage (DB or memory) is initialized and ready
	storageReady     = make(chan struct{})
	storageReadyOnce = &sync.Once{}
	// missionLoadedAt is when the last :STORAGE:INIT:, sent on every
	// mission load, was dispatched. Compared with Before, which uses the
	// monotonic clock, so a wall clock stepping back does not matter.
	missionLoadedAt atomic.Pointer[time.Time]

	// Services
	parserService   parser.Service
	workerManager   *worker.Manager
	eventDispatcher *dispatcher.Dispatcher

	// Storage backend (optional)
	storageBackend storage.Backend

	// API client for OCAP web frontend
	apiClient         *api.Client
	apiClientMu       sync.RWMutex
	apiClientInitDone = make(chan struct{})
)

// init is run automatically when the module is loaded
func init() {
	initializeRecorder(recorderStartupDependencies{
		getArmaDir:    a3interface.GetArmaDir,
		getModulePath: a3interface.GetModulePath,
		loadConfig:    loadConfig,
		setMaxProcs:   maxprocs.Set,
	})
	go func() {
		defer close(apiClientInitDone)
		initAPIClient()
	}()
}

type recorderStartupDependencies struct {
	getArmaDir    func() (string, error)
	getModulePath func() string
	loadConfig    func() error
	setMaxProcs   func(...maxprocs.Option) (func(), error)
}

func initializeRecorder(deps recorderStartupDependencies) {
	var err error

	ArmaDir, err = deps.getArmaDir()
	if err != nil {
		panic(err)
	}

	ModulePath = deps.getModulePath()
	ModuleFolder = filepath.Dir(ModulePath)

	// if the module dir is not the a3 root, we want to assume the addon folder has been renamed and adjust it accordingly
	AddonFolder = filepath.Dir(ModulePath)

	if AddonFolder == ArmaDir {
		AddonFolder = filepath.Join(ArmaDir, "@"+Addon)
	}

	// check if parent folder exists
	// if it doesn't, create it
	if _, err := os.Stat(AddonFolder); os.IsNotExist(err) {
		if err := os.Mkdir(AddonFolder, 0755); err != nil {
			fmt.Fprintf(os.Stderr, "Failed to create addon folder: %v\n", err)
		}
	}

	InitLogFilePath = filepath.Join(AddonFolder, "init.log")

	InitLogFile, err = os.Create(InitLogFilePath)
	if err != nil {
		// Log to stderr since logging isn't set up yet
		fmt.Fprintf(os.Stderr, "Failed to create init log file: %v\n", err)
	}

	// Initialize slog manager with initial config
	SlogManager = logging.NewSlogManager()
	SlogManager.Setup(InitLogFile, viper.GetString("logLevel"), nil)
	Logger = SlogManager.Logger()

	// load config
	err = deps.loadConfig()
	if err != nil {
		Logger.Warn("Failed to load config, using defaults!", "error", err)
	} else {
		Logger.Info("Loaded config")
	}

	// resolve path set in config
	// create logs dir if it doesn't exist
	if _, err := os.Stat(viper.GetString("logsDir")); os.IsNotExist(err) {
		if err := os.Mkdir(viper.GetString("logsDir"), 0755); err != nil {
			Logger.Warn("Failed to create logs directory", "error", err)
		}
	}

	OcapLogFilePath = logging.LogFilePath(viper.GetString("logsDir"), ExtensionName, SessionStartTime)

	// check if OcapLogFilePath exists
	// if it does, move it to OcapLogFilePath.old
	// if it doesn't, create it
	if _, err := os.Stat(OcapLogFilePath); err == nil {
		if err := os.Rename(OcapLogFilePath, OcapLogFilePath+".old"); err != nil {
			Logger.Warn("Failed to rotate old log file", "error", err)
		}
	}

	OcapLogFile, err = os.OpenFile(OcapLogFilePath, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0666)
	if err != nil {
		Logger.Error("Failed to create/open log file!", "error", err, "path", OcapLogFilePath)
	}

	Logger.Info("Begin logging in logs directory", "path", OcapLogFilePath)

	// Initialize OTel provider if enabled (after log file is created)
	otelCfg := config.GetOTelConfig()
	if otelCfg.Enabled {
		var otelLogWriter io.Writer
		if OcapLogFile != nil {
			otelLogWriter = OcapLogFile
		}
		OTelProvider, err = intOtel.New(intOtel.Config{
			Enabled:      otelCfg.Enabled,
			ServiceName:  otelCfg.ServiceName,
			BatchTimeout: otelCfg.BatchTimeout,
			LogWriter:    otelLogWriter,    // Write OTel logs to file when available
			Endpoint:     otelCfg.Endpoint, // Optional OTLP endpoint
			Insecure:     otelCfg.Insecure,
		})
		if err != nil {
			Logger.Error("Failed to initialize OTel provider", "error", err)
		} else {
			if otelCfg.Endpoint != "" {
				Logger.Info("OTel provider initialized", "file", OcapLogFilePath, "endpoint", otelCfg.Endpoint)
			} else {
				Logger.Info("OTel provider initialized", "file", OcapLogFilePath)
			}
		}
	}

	// Re-setup logging with file output and optional OTel
	var otelLogProvider *sdklog.LoggerProvider
	if OTelProvider != nil {
		otelLogProvider = OTelProvider.LoggerProvider()
	}
	SlogManager.Setup(OcapLogFile, viper.GetString("logLevel"), otelLogProvider)
	Logger = SlogManager.Logger()
	Logger.Info("Logging to file", "path", OcapLogFilePath)

	// set up a3interfaces
	Logger.Info("Setting up a3interface...")
	err = setupA3Interface()
	if err != nil {
		Logger.Error("Failed to set up a3interfaces!", "error", err)
		panic(err)
	} else {
		Logger.Info("Set up a3interfaces")
	}

	// Respect cgroup CPU quotas so GOMAXPROCS matches the container's
	// actual CPU allowance instead of the host's total core count.
	// Falls back to runtime.NumCPU() when there is no cgroup quota
	// (bare-metal, macOS, Windows).
	undo, err := deps.setMaxProcs(maxprocs.Logger(func(format string, args ...any) {
		Logger.Info(fmt.Sprintf("automaxprocs: "+format, args...))
	}))
	if err != nil {
		Logger.Warn("automaxprocs failed, falling back to default GOMAXPROCS", "error", err)
	}
	_ = undo // ArmA unloads the DLL at process exit; restoring GOMAXPROCS is not needed.

	// On hosts with plenty of CPUs available to Go (bare-metal or a generous
	// container), reserve 2 cores for the ArmA main thread and the host OS so
	// a CPU-heavy burst in the extension (e.g. mission save) cannot starve the
	// game. On constrained environments (containers with a small CPU quota),
	// trust whatever automaxprocs gave us and don't subtract — halving the
	// allowance on a 2-core container would make the save unusably slow.
	const hostCoreReserve = 2
	const minCoresBeforeReserve = hostCoreReserve + 3 // only subtract when >= 5 cores
	if current := runtime.GOMAXPROCS(0); current >= minCoresBeforeReserve {
		adjusted := current - hostCoreReserve
		runtime.GOMAXPROCS(adjusted)
		Logger.Info("reserved CPU cores for host",
			"gomaxprocs", adjusted,
			"reserved", hostCoreReserve,
			"previous", current,
		)
	}

	Logger.Debug("Final GOMAXPROCS", "gomaxprocs", runtime.GOMAXPROCS(0), "numCPUs", runtime.NumCPU())

	// Initialize parser (no DB dependency)
	parserService = parser.NewParser(Logger)
}

func initExtension() {
	// send ready callback to Arma
	if err := a3interface.WriteArmaCallback(ExtensionName, ":SYS:READY:"); err != nil {
		Logger.Warn("Failed to send SYS:READY callback", "error", err)
	}
	// send extension version
	if err := a3interface.WriteArmaCallback(ExtensionName, ":SYS:VERSION:", BuildVersion); err != nil {
		Logger.Warn("Failed to send SYS:VERSION callback", "error", err)
	}
}

// createEarlyDispatcherFn keeps the startup failure path independently
// verifiable; the production implementation remains dispatcher.New.
var createEarlyDispatcherFn = dispatcher.New

func setupA3Interface() (err error) {
	a3interface.SetVersion(BuildVersion)

	// Create early dispatcher for commands that don't need DB/workers
	// This ensures :SYS:VERSION:, :SYS:INIT:, etc. work immediately when the DLL loads
	dispatcherLogger := logging.NewDispatcherLogger(Logger)
	earlyDispatcher, err := createEarlyDispatcherFn(dispatcherLogger)
	if err != nil {
		return fmt.Errorf("failed to create early dispatcher: %w", err)
	}

	// Register early handlers
	registerLifecycleHandlers(earlyDispatcher)
	a3interface.SetDispatcher(earlyDispatcher)
	eventDispatcher = earlyDispatcher

	Logger.Info("Early dispatcher initialized with lifecycle handlers")
	return nil
}

func loadConfig() (err error) {
	return config.Load(AddonFolder)
}

func initAPIClient() {
	apiCfg := config.GetAPIConfig()
	if apiCfg.ServerURL == "" {
		Logger.Info("API server URL not configured, upload disabled")
		return
	}

	client := api.NewWithConfig(apiCfg.ServerURL, apiCfg.APIKey, api.ClientConfig{
		UploadTimeout: apiCfg.UploadTimeout,
	})
	apiClientMu.Lock()
	apiClient = client
	apiClientMu.Unlock()

	if err := client.Healthcheck(); err != nil {
		Logger.Info("OCAP Frontend is offline", "error", err)
	} else {
		Logger.Info("OCAP Frontend is online")
	}
}

// handleNewMission handles the :MISSION:START: command: parses mission data,
// delegates DB persistence to the storage backend, and sets runtime state.
// It answers with a :MISSION:OK: callback, or :MISSION:FAILED: with the error,
// so the addon never waits for a mission that did not start.
//
// An optional third argument is the addon's registration token, echoed in
// both callbacks, so a late answer to an earlier mission's start is not taken
// for this one's. An optional fourth, "discard", drops the recording if the
// game moves on from it before :MISSION:KEEP: (see storage.Abandonable).
func handleNewMission(e dispatcher.Event) (result any, err error) {
	token := ""
	if len(e.Args) > 2 {
		token = util.TrimQuotes(e.Args[2])
	}
	reportFailure := func(msg string) {
		if cbErr := a3interface.WriteArmaCallback(ExtensionName, ":MISSION:FAILED:", msg, token); cbErr != nil {
			Logger.Warn("Failed to send MISSION:FAILED callback", "error", cbErr)
		}
	}
	defer func() {
		if r := recover(); r != nil {
			reportFailure(fmt.Sprintf("panic during mission start: %v", r))
			panic(r) // the dispatcher logs it
		}
	}()
	result, err = startNewMission(e)
	if err != nil {
		reportFailure(err.Error())
		return result, err
	}
	if err := a3interface.WriteArmaCallback(ExtensionName, ":MISSION:OK:", "OK", token); err != nil {
		Logger.Warn("Failed to send MISSION:OK callback", "error", err)
	}
	return result, nil
}

func startNewMission(e dispatcher.Event) (any, error) {
	if parserService == nil {
		return nil, fmt.Errorf("extension not initialized")
	}

	// 1. Parse (returns core types)
	coreMission, coreWorld, err := parserService.ParseMission(e.Args)
	if err != nil {
		return nil, err
	}
	coreMission.AddonVersion = addonVersion
	coreMission.ExtensionVersion = BuildVersion

	// Fall back to configured defaultTag when the addon does not supply one.
	if coreMission.Tag == "" {
		coreMission.Tag = config.GetString("defaultTag")
	}

	// 2. Reset caches
	MarkerCache.Reset()
	EntityCache.Reset()

	// 3. Start backend (handles DB ops for GORM/SQLite backends, stores missionID internally),
	// once the previous mission's save or discard, dispatched before this
	// start, has run.
	saveState.waitIdle()
	// A start that waited behind a save while the game loaded the next
	// mission belongs to the mission that is gone: nothing would record it.
	if loaded := missionLoadedAt.Load(); loaded != nil && !e.Timestamp.IsZero() && e.Timestamp.Before(*loaded) {
		return nil, fmt.Errorf("the mission was unloaded before it started")
	}
	if storageBackend != nil {
		if err := storageBackend.StartMission(&coreMission, &coreWorld); err != nil {
			Logger.Error("Failed to start mission in storage backend", "error", err)
			return nil, err
		}
		// Before :MISSION:OK:, so before the addon records anything.
		if a, ok := storageBackend.(storage.Abandonable); ok && len(e.Args) > 3 && util.TrimQuotes(e.Args[3]) == "discard" {
			a.SetDiscardAbandoned(true)
		}
	}

	Logger.Info("New mission logged", "missionName", coreMission.MissionName)
	return nil, nil
}

// registerLifecycleHandlers registers system/lifecycle command handlers with the dispatcher
func registerLifecycleHandlers(d *dispatcher.Dispatcher) {
	// Simple commands (RVExtension style - no args)
	d.Register(":SYS:INIT:", func(e dispatcher.Event) (any, error) {
		go initExtension()
		return nil, nil
	})

	d.Register(":STORAGE:INIT:", func(e dispatcher.Event) (any, error) {
		// A mission loaded: a start dispatched before it belongs to the
		// previous one (see startNewMission).
		loaded := e.Timestamp
		missionLoadedAt.Store(&loaded)
		go startStorage()
		return nil, nil
	})

	// Simple queries - sync return is sufficient, no callback needed
	d.Register(":SYS:VERSION:", func(e dispatcher.Event) (any, error) {
		return []string{BuildVersion, BuildCommit, BuildDate}, nil
	})

	d.Register(":SYS:DIR:ARMA:", func(e dispatcher.Event) (any, error) {
		return ArmaDir, nil
	})

	d.Register(":SYS:DIR:MODULE:", func(e dispatcher.Event) (any, error) {
		return ModulePath, nil
	})

	d.Register(":SYS:DIR:LOG:", func(e dispatcher.Event) (any, error) {
		return OcapLogFilePath, nil
	})

	// Commands with args (RVExtensionArgs style)
	d.Register(":SYS:ADDON_VERSION:", func(e dispatcher.Event) (any, error) {
		if len(e.Args) > 0 {
			addonVersion = util.FixEscapeQuotes(util.TrimQuotes(e.Args[0]))
			Logger.Info("Addon version", "version", addonVersion)
		}
		return nil, nil
	})

	// :SYS:LOG: is used by the addon to log messages through the extension
	d.Register(":SYS:LOG:", func(e dispatcher.Event) (any, error) {
		if len(e.Args) > 0 {
			msg := util.FixEscapeQuotes(util.TrimQuotes(e.Args[0]))
			Logger.Info("Addon log", "message", msg, "args", e.Args[1:])
		}
		return nil, nil
	})

	// Not blocking: a start waits for a save or discard still ending the
	// previous mission, and a queue it filled must not hold up the game's
	// thread. A refused start is reported to the addon by callExtension.
	d.Register(":MISSION:START:", handleNewMission, dispatcher.Buffered(1), dispatcher.Gated(storageReady))

	d.Register(":MISSION:SAVE:", func(e dispatcher.Event) (any, error) {
		// Optional save-time tag override (addon exportData _tag). Sent as a
		// single SQF-escaped string arg; empty/absent means keep the
		// mission-start tag.
		tag := ""
		if len(e.Args) > 0 {
			tag = util.FixEscapeQuotes(util.TrimQuotes(e.Args[0]))
		}
		Logger.Info("Received :MISSION:SAVE: command, queuing async save", "tag", tag)
		apiClientMu.RLock()
		client := apiClient
		apiClientMu.RUnlock()
		return triggerMissionSave(saveState, storageBackend, client, tag)
	})

	// The addon ended a recording without saving it, for example one shorter
	// than its minimum mission time.
	d.Register(":MISSION:DISCARD:", func(e dispatcher.Event) (any, error) {
		Logger.Info("Received :MISSION:DISCARD: command, queuing async discard")
		return triggerMissionDiscard(saveState, storageBackend)
	})

	// The recording met the addon's save limits: if the game moves on from
	// it now, it is kept (as partial) instead of dropped. Synchronous, so it
	// is in place before a mission load that follows it.
	d.Register(":MISSION:KEEP:", func(e dispatcher.Event) (any, error) {
		Logger.Info("Received :MISSION:KEEP: command; an abandoned recording is kept")
		if a, ok := storageBackend.(storage.Abandonable); ok {
			a.SetDiscardAbandoned(false)
		}
		return nil, nil
	})
}
