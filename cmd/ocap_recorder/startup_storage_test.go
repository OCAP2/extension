package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OCAP2/extension/v5/internal/config"
	"github.com/OCAP2/extension/v5/internal/dispatcher"
	"github.com/OCAP2/extension/v5/internal/logging"
	intOtel "github.com/OCAP2/extension/v5/internal/otel"
	"github.com/OCAP2/extension/v5/internal/parser"
	"github.com/OCAP2/extension/v5/internal/storage"
	"github.com/OCAP2/extension/v5/pkg/a3interface"
	"github.com/OCAP2/extension/v5/pkg/core"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/automaxprocs/maxprocs"
)

func TestMain(m *testing.M) {
	// Package init starts API discovery in the background. Wait for that
	// one-time startup operation before tests replace shared globals.
	<-apiClientInitDone
	os.Exit(m.Run())
}

func configureStartupTest(t *testing.T) {
	t.Helper()
	oldLogger, oldManager := Logger, SlogManager
	oldParser, oldBackend, oldAPI := parserService, storageBackend, apiClient
	oldWorker, oldDispatcher := workerManager, eventDispatcher
	oldTag := viper.Get("defaultTag")
	Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	SlogManager = logging.NewSlogManager()
	SlogManager.Setup(io.Discard, "ERROR", nil)
	Logger = SlogManager.Logger()
	parserService = parser.NewParser(Logger)
	storageBackend, apiClient, workerManager, eventDispatcher = nil, nil, nil, nil
	viper.Set("defaultTag", "test-default")
	a3interface.SetCallbackSinkForTest(func(string, string, ...string) {})
	t.Cleanup(func() {
		a3interface.SetCallbackSinkForTest(nil)
		Logger, SlogManager = oldLogger, oldManager
		parserService, storageBackend, apiClient = oldParser, oldBackend, oldAPI
		workerManager, eventDispatcher = oldWorker, oldDispatcher
		if oldTag == nil {
			viper.Set("defaultTag", nil)
		} else {
			viper.Set("defaultTag", oldTag)
		}
	})
}

func setConfigValues(t *testing.T, values map[string]any) {
	t.Helper()
	old := make(map[string]any, len(values))
	for key, value := range values {
		old[key] = viper.Get(key)
		viper.Set(key, value)
	}
	t.Cleanup(func() {
		for key, value := range old {
			viper.Set(key, value)
		}
	})
}

func TestInitExtensionReportsReadyAndVersion(t *testing.T) {
	configureStartupTest(t)
	oldVersion := BuildVersion
	BuildVersion = "test-build"
	t.Cleanup(func() { BuildVersion = oldVersion })

	var mu sync.Mutex
	var functions []string
	a3interface.SetCallbackSinkForTest(func(_, function string, _ ...string) {
		mu.Lock()
		defer mu.Unlock()
		functions = append(functions, function)
	})
	initExtension()

	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, []string{":SYS:READY:", ":SYS:VERSION:"}, functions)

	t.Run("callback unavailable is reported safely", func(t *testing.T) {
		a3interface.SetCallbackSinkForTest(nil)
		initExtension()
	})
}

func TestSetupA3InterfaceReturnsDispatcherCreationFailure(t *testing.T) {
	configureStartupTest(t)
	want := errors.New("synthetic dispatcher creation failure")
	oldFactory := createEarlyDispatcherFn
	createEarlyDispatcherFn = func(dispatcher.Logger) (*dispatcher.Dispatcher, error) {
		return nil, want
	}
	t.Cleanup(func() { createEarlyDispatcherFn = oldFactory })

	err := setupA3Interface()
	require.ErrorIs(t, err, want)
	assert.Contains(t, err.Error(), "failed to create early dispatcher")
}

func TestMainIsCSharedNoop(t *testing.T) { main() }

func preserveRecorderStartupState(t *testing.T) {
	t.Helper()
	configKeys := []string{"logsDir", "logLevel", "otel", "otel.enabled", "otel.endpoint", "otel.serviceName", "otel.insecure"}
	oldConfig := make(map[string]any, len(configKeys))
	for _, key := range configKeys {
		oldConfig[key] = viper.Get(key)
	}
	old := struct {
		armaDir, addonFolder, modulePath, moduleFolder string
		initLogPath, ocapLogPath                       string
		initLog, ocapLog                               *os.File
		logger                                         *slog.Logger
		manager                                        *logging.SlogManager
		provider                                       *intOtel.Provider
		parser                                         parser.Service
		dispatcher                                     *dispatcher.Dispatcher
		procs                                          int
	}{ArmaDir, AddonFolder, ModulePath, ModuleFolder, InitLogFilePath, OcapLogFilePath, InitLogFile, OcapLogFile, Logger, SlogManager, OTelProvider, parserService, eventDispatcher, runtime.GOMAXPROCS(0)}
	InitLogFile, OcapLogFile, OTelProvider = nil, nil, nil
	t.Cleanup(func() {
		if InitLogFile != nil && InitLogFile != old.initLog {
			_ = InitLogFile.Close()
		}
		if OcapLogFile != nil && OcapLogFile != old.ocapLog {
			_ = OcapLogFile.Close()
		}
		if OTelProvider != nil && OTelProvider != old.provider {
			_ = OTelProvider.Shutdown(context.Background())
		}
		ArmaDir, AddonFolder, ModulePath, ModuleFolder = old.armaDir, old.addonFolder, old.modulePath, old.moduleFolder
		InitLogFilePath, OcapLogFilePath = old.initLogPath, old.ocapLogPath
		InitLogFile, OcapLogFile = old.initLog, old.ocapLog
		Logger, SlogManager, OTelProvider = old.logger, old.manager, old.provider
		parserService, eventDispatcher = old.parser, old.dispatcher
		runtime.GOMAXPROCS(old.procs)
		for key, value := range oldConfig {
			if value == nil {
				viper.Set(key, nil)
			} else {
				viper.Set(key, value)
			}
		}
	})
}

func startupDeps(armaDir, modulePath string, loadConfigFn func() error, maxprocsFn func(...maxprocs.Option) (func(), error)) recorderStartupDependencies {
	return recorderStartupDependencies{
		getArmaDir:    func() (string, error) { return armaDir, nil },
		getModulePath: func() string { return modulePath },
		loadConfig:    loadConfigFn,
		setMaxProcs:   maxprocsFn,
	}
}

func TestInitializeRecorderStartupPaths(t *testing.T) {
	t.Run("Arma directory lookup panics", func(t *testing.T) {
		preserveRecorderStartupState(t)
		deps := startupDeps("", "", nil, nil)
		deps.getArmaDir = func() (string, error) { return "", errors.New("synthetic path failure") }
		assert.Panics(t, func() { initializeRecorder(deps) })
	})

	t.Run("module in Arma root selects addon folder", func(t *testing.T) {
		root := t.TempDir()
		preserveRecorderStartupState(t)
		viper.Set("logsDir", filepath.Join(root, "logs"))
		initializeRecorder(startupDeps(root, filepath.Join(root, "module.dll"), func() error { return nil }, func(...maxprocs.Option) (func(), error) { return nil, nil }))
		assert.Equal(t, filepath.Join(root, "@"+Addon), AddonFolder)
	})

	t.Run("addon directory creation failure", func(t *testing.T) {
		root := t.TempDir()
		preserveRecorderStartupState(t)
		viper.Set("logsDir", filepath.Join(root, "logs"))
		deps := startupDeps(root, filepath.Join(root, "missing", "nested", "module.dll"), func() error { return errors.New("synthetic config failure") }, func(...maxprocs.Option) (func(), error) { return nil, nil })
		initializeRecorder(deps)
		_, err := os.Stat(filepath.Join(root, "missing", "nested"))
		assert.ErrorIs(t, err, os.ErrNotExist)
	})

	t.Run("init log creation failure", func(t *testing.T) {
		root := t.TempDir()
		preserveRecorderStartupState(t)
		addon := filepath.Join(root, "addon")
		require.NoError(t, os.Mkdir(addon, 0o755))
		require.NoError(t, os.Mkdir(filepath.Join(addon, "init.log"), 0o755))
		viper.Set("logsDir", filepath.Join(root, "logs"))
		initializeRecorder(startupDeps(root, filepath.Join(addon, "module.dll"), func() error { return errors.New("synthetic config failure") }, func(...maxprocs.Option) (func(), error) { return nil, nil }))
		assert.Nil(t, InitLogFile)
	})

	t.Run("logs directory creation and log file open failures", func(t *testing.T) {
		root := t.TempDir()
		preserveRecorderStartupState(t)
		addon := filepath.Join(root, "addon")
		require.NoError(t, os.Mkdir(addon, 0o755))
		viper.Set("logsDir", filepath.Join(root, "missing", "logs")) // its parent does not exist
		initializeRecorder(startupDeps(root, filepath.Join(addon, "module.dll"), func() error { return nil }, func(...maxprocs.Option) (func(), error) { return nil, nil }))
		assert.Nil(t, OcapLogFile)
	})

	t.Run("existing log rotates and maxprocs error falls back", func(t *testing.T) {
		root := t.TempDir()
		preserveRecorderStartupState(t)
		addon := filepath.Join(root, "addon")
		logs := filepath.Join(root, "logs")
		require.NoError(t, os.Mkdir(addon, 0o755))
		require.NoError(t, os.Mkdir(logs, 0o755))
		oldStart := SessionStartTime
		SessionStartTime = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
		t.Cleanup(func() { SessionStartTime = oldStart })
		logPath := logging.LogFilePath(logs, ExtensionName, SessionStartTime)
		require.NoError(t, os.WriteFile(logPath, []byte("old"), 0o600))
		viper.Set("logsDir", logs)
		fakeErr := errors.New("synthetic maxprocs failure")
		initializeRecorder(startupDeps(root, filepath.Join(addon, "module.dll"), func() error { return nil }, func(...maxprocs.Option) (func(), error) { return nil, fakeErr }))
		rotated, err := os.ReadFile(logPath + ".old")
		require.NoError(t, err)
		assert.Equal(t, "old", string(rotated))
		assert.NotNil(t, OcapLogFile)
	})

	t.Run("rotation failure remains nonfatal", func(t *testing.T) {
		root := t.TempDir()
		preserveRecorderStartupState(t)
		addon := filepath.Join(root, "addon")
		logs := filepath.Join(root, "logs")
		require.NoError(t, os.Mkdir(addon, 0o755))
		require.NoError(t, os.Mkdir(logs, 0o755))
		oldStart := SessionStartTime
		SessionStartTime = time.Date(2026, 11, 30, 12, 1, 0, 0, time.UTC)
		t.Cleanup(func() { SessionStartTime = oldStart })
		logPath := logging.LogFilePath(logs, ExtensionName, SessionStartTime)
		require.NoError(t, os.WriteFile(logPath, []byte("old"), 0o600))
		require.NoError(t, os.Mkdir(logPath+".old", 0o755))
		viper.Set("logsDir", logs)
		initializeRecorder(startupDeps(root, filepath.Join(addon, "module.dll"), func() error { return nil }, func(...maxprocs.Option) (func(), error) { return nil, nil }))
		assert.NotNil(t, OcapLogFile)
	})

	t.Run("interface setup failure panics", func(t *testing.T) {
		root := t.TempDir()
		preserveRecorderStartupState(t)
		viper.Set("logsDir", filepath.Join(root, "logs"))
		oldFactory := createEarlyDispatcherFn
		createEarlyDispatcherFn = func(dispatcher.Logger) (*dispatcher.Dispatcher, error) {
			return nil, errors.New("synthetic dispatcher setup failure")
		}
		t.Cleanup(func() { createEarlyDispatcherFn = oldFactory })
		assert.Panics(t, func() {
			initializeRecorder(startupDeps(root, filepath.Join(root, "addon", "module.dll"), func() error { return nil }, func(...maxprocs.Option) (func(), error) { return nil, nil }))
		})
	})
}

func TestInitializeRecorderOTelConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name     string
		enabled  bool
		endpoint string
	}{{name: "disabled"}, {name: "enabled_local_file", enabled: true}, {name: "enabled_local_otlp", enabled: true, endpoint: "127.0.0.1:4318"}} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			preserveRecorderStartupState(t)
			addon, logs := filepath.Join(root, "addon"), filepath.Join(root, "logs")
			require.NoError(t, os.Mkdir(addon, 0o755))
			load := func() error {
				viper.Set("logsDir", logs)
				viper.Set("logLevel", "ERROR")
				viper.Set("otel.enabled", tc.enabled)
				viper.Set("otel.serviceName", "synthetic-recorder")
				viper.Set("otel.endpoint", tc.endpoint)
				viper.Set("otel.insecure", true)
				return nil
			}
			initializeRecorder(startupDeps(root, filepath.Join(addon, "module.dll"), load, func(...maxprocs.Option) (func(), error) { return nil, nil }))
			if tc.enabled {
				assert.NotNil(t, OTelProvider)
			} else {
				assert.Nil(t, OTelProvider)
			}
		})
	}

	t.Run("enabled but unavailable exporter is logged", func(t *testing.T) {
		root := t.TempDir()
		preserveRecorderStartupState(t)
		addon := filepath.Join(root, "addon")
		require.NoError(t, os.Mkdir(addon, 0o755))
		blocker := filepath.Join(root, "file")
		require.NoError(t, os.WriteFile(blocker, []byte("x"), 0o600))
		viper.Set("logsDir", filepath.Join(blocker, "logs"))
		viper.Set("otel", map[string]any{"enabled": true, "endpoint": "", "serviceName": "synthetic-recorder"})
		initializeRecorder(startupDeps(root, filepath.Join(addon, "module.dll"), func() error { return nil }, func(...maxprocs.Option) (func(), error) { return nil, nil }))
		assert.Nil(t, OTelProvider)
	})
}

func TestFlushOTelLogsProviderFailure(t *testing.T) {
	configureMissionSaveDiagnostics(t)
	var output safeBuffer
	Logger = slog.New(slog.NewTextHandler(&output, nil))
	provider, err := intOtel.New(intOtel.Config{Enabled: true, LogWriter: io.Discard})
	require.NoError(t, err)
	OTelProvider = provider
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	flushOTelContext(ctx)
	assert.Contains(t, output.String(), "Failed to flush OTel data")
}

type startupBackend struct {
	fakeBackend
	started  chan core.Mission
	startErr error
}

func (b *startupBackend) StartMission(m *core.Mission, _ *core.World) error {
	if b.started != nil {
		b.started <- *m
	}
	return b.startErr
}

func TestHandleNewMissionPaths(t *testing.T) {
	t.Run("parser unavailable", func(t *testing.T) {
		configureStartupTest(t)
		parserService = nil
		got, err := handleNewMission(dispatcher.Event{})
		assert.EqualError(t, err, "extension not initialized")
		assert.Nil(t, got)
	})

	t.Run("parse error", func(t *testing.T) {
		configureStartupTest(t)
		_, err := handleNewMission(dispatcher.Event{Args: []string{"bad", "json"}})
		assert.Error(t, err)
	})

	t.Run("failure callback unavailable", func(t *testing.T) {
		configureStartupTest(t)
		a3interface.SetCallbackSinkForTest(nil)
		_, err := handleNewMission(dispatcher.Event{Args: []string{"bad", "json"}})
		assert.Error(t, err, "the failure is still returned")
	})

	t.Run("storage error", func(t *testing.T) {
		configureStartupTest(t)
		backend := &startupBackend{startErr: errors.New("synthetic storage failure")}
		storageBackend = backend
		_, err := handleNewMission(dispatcher.Event{Args: validMissionArgs()})
		require.EqualError(t, err, "synthetic storage failure")
	})

	t.Run("starts mission and applies defaults", func(t *testing.T) {
		configureStartupTest(t)
		BuildVersion, addonVersion = "build-under-test", "addon-under-test"
		backend := &startupBackend{started: make(chan core.Mission, 1)}
		storageBackend = backend
		_, err := handleNewMission(dispatcher.Event{Args: validMissionArgs()})
		require.NoError(t, err)
		mission := <-backend.started
		assert.Equal(t, "test-default", mission.Tag)
		assert.Equal(t, "addon-under-test", mission.AddonVersion)
		assert.Equal(t, "build-under-test", mission.ExtensionVersion)
	})

	t.Run("callback unavailable does not undo started mission", func(t *testing.T) {
		configureStartupTest(t)
		backend := &startupBackend{started: make(chan core.Mission, 1)}
		storageBackend = backend
		a3interface.SetCallbackSinkForTest(nil)
		_, err := handleNewMission(dispatcher.Event{Args: validMissionArgs()})
		require.NoError(t, err)
		<-backend.started
	})
}

func validMissionArgs() []string {
	return []string{
		`{"worldName":"Altis","displayName":"Altis","worldSize":30720,"latitude":-40,"longitude":30}`,
		`{"missionName":"Synthetic mission","missionNameSource":"file","briefingName":"brief","serverName":"server","serverProfile":"profile","onLoadName":"loading","author":"test","captureDelay":1,"addons":[],"playableSlots":[1,1,1,1,1],"sideFriendly":[false,false,false]}`,
	}
}

func TestCreateStorageBackendTypes(t *testing.T) {
	configureStartupTest(t)
	t.Run("memory backend", func(t *testing.T) {
		output := t.TempDir()
		backend, err := createStorageBackend(config.StorageConfig{Type: "memory", Memory: config.MemoryConfig{OutputDir: output}})
		require.NoError(t, err)
		require.NotNil(t, backend)
		require.NoError(t, backend.Init())
		require.NoError(t, backend.Close())
	})
	for _, kind := range []string{"postgres", "sqlite", "websocket", "unknown"} {
		t.Run(kind, func(t *testing.T) {
			backend, err := createStorageBackend(config.StorageConfig{Type: kind})
			assert.Nil(t, backend)
			assert.Error(t, err)
		})
	}
}

func TestInitStorageMemoryAndUnsupportedType(t *testing.T) {
	configureStartupTest(t)
	oldReady, oldReadyOnce := storageReady, storageReadyOnce
	storageReady, storageReadyOnce = make(chan struct{}), &sync.Once{}
	t.Cleanup(func() { storageReady, storageReadyOnce = oldReady, oldReadyOnce })
	d, err := dispatcher.New(logging.NewDispatcherLogger(Logger))
	require.NoError(t, err)
	eventDispatcher = d
	output := t.TempDir()
	setConfigValues(t, map[string]any{"storage.type": "memory", "storage.memory.outputDir": output, "storage.memory.compressOutput": false})
	require.NoError(t, initStorage())
	select {
	case <-storageReady:
	default:
		t.Fatal("storage ready signal was not closed")
	}
	require.NotNil(t, workerManager)
	require.NotNil(t, storageBackend)
	require.True(t, d.HasHandler(":SOLDIER:CREATE:"))

	// The addon sends :STORAGE:INIT: on every mission load: a later one
	// reuses the initialized backend, whatever the configuration says now.
	viper.Set("storage.type", "sqlite")
	previousBackend := storageBackend
	require.NoError(t, initStorage())
	assert.Same(t, previousBackend, storageBackend)

	// Without a backend yet, an unsupported type is reported and none is set.
	storageBackend = nil
	assert.Error(t, initStorage())
	assert.Nil(t, storageBackend)
}

type failingInitBackend struct{ startupBackend }

func (b *failingInitBackend) Init() error { return errors.New("synthetic init failure") }

func TestInitStorageBackendInitializationFailure(t *testing.T) {
	configureStartupTest(t)
	oldFactory := createStorageBackendFn
	createStorageBackendFn = func(config.StorageConfig) (storage.Backend, error) {
		return &failingInitBackend{}, nil
	}
	t.Cleanup(func() { createStorageBackendFn = oldFactory })
	setConfigValues(t, map[string]any{"storage.type": "memory"})
	assert.EqualError(t, initStorage(), "synthetic init failure")
}

func TestInitStorageCallbackFailureIsNonFatal(t *testing.T) {
	configureStartupTest(t)
	oldReady, oldReadyOnce := storageReady, storageReadyOnce
	storageReady, storageReadyOnce = make(chan struct{}), &sync.Once{}
	t.Cleanup(func() { storageReady, storageReadyOnce = oldReady, oldReadyOnce })
	d, err := dispatcher.New(logging.NewDispatcherLogger(Logger))
	require.NoError(t, err)
	eventDispatcher = d
	setConfigValues(t, map[string]any{"storage.type": "memory", "storage.memory.outputDir": t.TempDir(), "storage.memory.compressOutput": false})
	a3interface.SetCallbackSinkForTest(nil)
	require.NoError(t, initStorage())
	select {
	case <-storageReady:
	default:
		t.Fatal("storage callback failure prevented ready signal")
	}
}

func TestHTTPToWS(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"http://localhost:8080/", "ws://localhost:8080"},
		{"https://example.test/api///", "wss://example.test/api"},
		{"ws://already.test/path/", "ws://already.test/path"},
		{"", ""},
	} {
		t.Run(tc.input, func(t *testing.T) { assert.Equal(t, tc.want, httpToWS(tc.input)) })
	}
}

func TestInitAPIClientWithLoopbackHealthcheck(t *testing.T) {
	configureStartupTest(t)
	t.Run("disabled when url missing", func(t *testing.T) {
		apiClient = nil
		setConfigValues(t, map[string]any{"api.serverUrl": ""})
		initAPIClient()
		assert.Nil(t, apiClient)
	})
	t.Run("reachable and unreachable service", func(t *testing.T) {
		for _, status := range []int{http.StatusOK, http.StatusServiceUnavailable} {
			called := false
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				assert.Equal(t, "/api/healthcheck", r.URL.Path)
				w.WriteHeader(status)
			}))
			setConfigValues(t, map[string]any{"api.serverUrl": server.URL, "api.apiKey": "synthetic", "api.uploadTimeout": "2s"})
			apiClient = nil
			initAPIClient()
			assert.True(t, called)
			assert.NotNil(t, apiClient)
			server.Close()
		}
	})
}

func TestRegisterLifecycleHandlers(t *testing.T) {
	configureStartupTest(t)
	oldInitReady, oldInitReadyOnce := storageReady, storageReadyOnce
	storageReady, storageReadyOnce = make(chan struct{}), &sync.Once{}
	close(storageReady)
	t.Cleanup(func() { storageReady, storageReadyOnce = oldInitReady, oldInitReadyOnce })
	d, err := dispatcher.New(logging.NewDispatcherLogger(Logger))
	require.NoError(t, err)
	registerLifecycleHandlers(d)
	rec := &callbackRecorder{}
	a3interface.SetCallbackSinkForTest(rec.sink)

	// The asynchronous storage-init closure must log a controlled setup error.
	logOutput := &safeBuffer{}
	Logger = slog.New(slog.NewTextHandler(logOutput, nil))
	setConfigValues(t, map[string]any{"storage.type": "not-supported"})
	_, err = d.Dispatch(dispatcher.Event{Command: ":STORAGE:INIT:"})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return strings.Contains(logOutput.String(), "Storage initialization failed") }, 2*time.Second, time.Millisecond)
	Logger = SlogManager.Logger()

	version, err := d.Dispatch(dispatcher.Event{Command: ":SYS:VERSION:"})
	require.NoError(t, err)
	assert.Equal(t, []string{BuildVersion, BuildCommit, BuildDate}, version)
	for command, want := range map[string]string{
		":SYS:DIR:ARMA:": ArmaDir, ":SYS:DIR:MODULE:": ModulePath, ":SYS:DIR:LOG:": OcapLogFilePath,
	} {
		got, err := d.Dispatch(dispatcher.Event{Command: command})
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
	for _, tc := range []struct {
		command string
		args    []string
	}{
		{":SYS:ADDON_VERSION:", []string{`"1.2"`}},
		{":SYS:ADDON_VERSION:", nil},
		{":SYS:LOG:", []string{`"hello"`, "tail"}},
		{":SYS:LOG:", nil},
	} {
		_, err := d.Dispatch(dispatcher.Event{Command: tc.command, Args: tc.args})
		assert.NoError(t, err)
	}
	_, err = d.Dispatch(dispatcher.Event{Command: ":SYS:INIT:"})
	require.NoError(t, err)
	rec.wait(t, ":SYS:READY:")

	// Lifecycle registration includes a queued, gated mission-start handler;
	// invoke it with a synthetic mission and wait for the storage backend call.
	backend := &startupBackend{started: make(chan core.Mission, 1)}
	storageBackend, parserService = backend, parser.NewParser(Logger)
	_, err = d.Dispatch(dispatcher.Event{Command: ":MISSION:START:", Args: validMissionArgs()})
	require.NoError(t, err)
	select {
	case <-backend.started:
	case <-time.After(2 * time.Second):
		t.Fatal("gated mission start was not processed")
	}
	// The handler still reads the backend after starting the mission; it is
	// done once it acknowledges the start.
	rec.wait(t, ":MISSION:OK:")

	// Save and discard handlers are registered and return a controlled error
	// without storage.
	storageBackend = nil
	_, err = d.Dispatch(dispatcher.Event{Command: ":MISSION:SAVE:"})
	assert.Error(t, err)
	_, err = d.Dispatch(dispatcher.Event{Command: ":MISSION:SAVE:", Args: []string{`"pvp"`}})
	assert.Error(t, err)
	_, err = d.Dispatch(dispatcher.Event{Command: ":MISSION:DISCARD:"})
	assert.Error(t, err)
	assert.True(t, d.HasHandler(":STORAGE:INIT:"))
}

type safeBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (b *safeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.b = append(b.b, p...)
	return len(p), nil
}

func (b *safeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.b)
}

var _ storage.Backend = (*startupBackend)(nil)
