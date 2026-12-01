package sqlitestorage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/OCAP2/extension/v5/internal/cache"
	"github.com/OCAP2/extension/v5/internal/logging"
	pgstorage "github.com/OCAP2/extension/v5/internal/storage/postgres"
	"github.com/OCAP2/extension/v5/pkg/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newTestBackend(t *testing.T, cfg Config) *Backend {
	t.Helper()
	backend, err := New(cfg, cache.NewEntityCache(), cache.NewMarkerCache(), logging.NewSlogManager())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, backend.Close()) })
	return backend
}

func TestNewAndInit(t *testing.T) {
	backend := newTestBackend(t, Config{})
	require.NotNil(t, backend.Backend)
	require.NoError(t, backend.Init())
	require.NotNil(t, backend.stopChan)

	var tables int
	require.NoError(t, backend.db.Raw("SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'soldiers'").Scan(&tables).Error)
	require.Equal(t, 1, tables)

	projectile := &core.ProjectileEvent{}
	require.NoError(t, backend.RecordProjectileEvent(projectile))
}

func TestNewDatabaseError(t *testing.T) {
	original := newSQLiteDB
	newSQLiteDB = func(string) (*gorm.DB, error) { return nil, errors.New("synthetic database error") }
	t.Cleanup(func() { newSQLiteDB = original })

	_, err := New(Config{}, cache.NewEntityCache(), cache.NewMarkerCache(), logging.NewSlogManager())
	require.ErrorContains(t, err, "synthetic database error")
}

func TestInitSetupError(t *testing.T) {
	backend := newTestBackend(t, Config{})
	original := initPostgresBackend
	initPostgresBackend = func(*pgstorage.Backend) error { return errors.New("synthetic init failure") }
	t.Cleanup(func() { initPostgresBackend = original })
	require.ErrorContains(t, backend.Init(), "synthetic init failure")
}

func TestDumpLoopWritesAndStops(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mission.sqlite")
	backend := newTestBackend(t, Config{DumpInterval: 10 * time.Millisecond, DumpPath: path})
	require.NoError(t, backend.db.Exec("CREATE TABLE fixture (id INTEGER PRIMARY KEY, name TEXT NOT NULL)").Error)
	require.NoError(t, backend.db.Exec("INSERT INTO fixture (id, name) VALUES (1, 'mission')").Error)
	require.NoError(t, backend.Init())

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(path); err == nil {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	_, err := os.Stat(path)
	require.NoError(t, err)
}

func TestDumpLoopLogsFailedDumpAndStops(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var output bytes.Buffer
		log := logging.NewSlogManager()
		log.Setup(&output, "DEBUG", nil)
		b := Backend{cfg: Config{DumpInterval: time.Second}, log: log, stopChan: make(chan struct{})}
		done := make(chan struct{})
		go func() {
			defer close(done)
			b.dumpLoop()
		}()
		synctest.Sleep(time.Second)
		close(b.stopChan)
		<-done
		require.Contains(t, output.String(), "sqlite file path not set")
	})
}
