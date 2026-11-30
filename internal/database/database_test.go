package database

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestGetSqliteDBStandaloneInMemory(t *testing.T) {
	db, err := GetSqliteDBStandalone("")
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })

	var userVersion int
	require.NoError(t, db.Raw("PRAGMA user_version").Scan(&userVersion).Error)
	require.Equal(t, 1, userVersion)

	require.NoError(t, db.Exec("CREATE TABLE fixture (id INTEGER PRIMARY KEY, name TEXT NOT NULL)").Error)
	require.NoError(t, db.Exec("INSERT INTO fixture (id, name) VALUES (1, 'mission')").Error)
	var name string
	require.NoError(t, db.Raw("SELECT name FROM fixture WHERE id = 1").Scan(&name).Error)
	require.Equal(t, "mission", name)
}

func TestGetSqliteDBStandaloneOnDisk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recordings.sqlite")
	db, err := GetSqliteDBStandalone(path)
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })

	var journalMode string
	require.NoError(t, db.Raw("PRAGMA journal_mode").Scan(&journalMode).Error)
	require.Equal(t, "memory", journalMode)
}

func TestGetSqliteDBStandaloneOpenErrors(t *testing.T) {
	original := openSqliteDB
	defer func() { openSqliteDB = original }()
	openSqliteDB = func(gorm.Dialector, ...gorm.Option) (*gorm.DB, error) {
		return nil, errors.New("synthetic open failure")
	}

	_, err := GetSqliteDBStandalone(filepath.Join(t.TempDir(), "failed.sqlite"))
	require.ErrorContains(t, err, "synthetic open failure")
	_, err = GetSqliteDBStandalone("")
	require.ErrorContains(t, err, "synthetic open failure")
}

func TestGetSqliteDBStandalonePragmaError(t *testing.T) {
	original := openSqliteDB
	defer func() { openSqliteDB = original }()
	openSqliteDB = func(dialector gorm.Dialector, opts ...gorm.Option) (*gorm.DB, error) {
		db, err := gorm.Open(dialector, opts...)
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
	_, err := GetSqliteDBStandalone("")
	require.ErrorContains(t, err, "error setting PRAGMA")
}

func TestDumpMemoryDBToDisk(t *testing.T) {
	db, err := GetSqliteDBStandalone("")
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })

	require.NoError(t, db.Exec("CREATE TABLE fixture (id INTEGER PRIMARY KEY, name TEXT NOT NULL)").Error)
	require.NoError(t, db.Exec("INSERT INTO fixture (id, name) VALUES (7, 'Altis')").Error)

	path := filepath.Join(t.TempDir(), "mission.sqlite")
	require.NoError(t, DumpMemoryDBToDisk(db, path))
	fileDB, err := GetSqliteDBStandalone(path)
	require.NoError(t, err)
	fileSQLDB, err := fileDB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, fileSQLDB.Close()) })

	var name string
	require.NoError(t, fileDB.Raw("SELECT name FROM fixture WHERE id = 7").Scan(&name).Error)
	require.Equal(t, "Altis", name)
	require.NoError(t, fileSQLDB.Close())

	require.NoError(t, db.Exec("UPDATE fixture SET name = 'Stratis' WHERE id = 7").Error)
	require.NoError(t, DumpMemoryDBToDisk(db, path))
	fileDB, err = GetSqliteDBStandalone(path)
	require.NoError(t, err)
	fileSQLDB, err = fileDB.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, fileSQLDB.Close()) })
	require.NoError(t, fileDB.Raw("SELECT name FROM fixture WHERE id = 7").Scan(&name).Error)
	require.Equal(t, "Stratis", name)
}

func TestDumpMemoryDBToDiskErrors(t *testing.T) {
	db, err := GetSqliteDBStandalone("")
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })

	require.ErrorContains(t, DumpMemoryDBToDisk(db, ""), "path not set")
	require.ErrorContains(t, DumpMemoryDBToDisk(db, filepath.Join(t.TempDir(), "missing", "dump.sqlite")), "error dumping")
	require.NoError(t, db.Exec("CREATE TABLE fixture (id INTEGER PRIMARY KEY)").Error)
	directory := t.TempDir()
	original := removeSqliteDump
	removeSqliteDump = func(string) error { return errors.New("synthetic remove failure") }
	defer func() { removeSqliteDump = original }()
	path := filepath.Join(directory, "existing.sqlite")
	require.NoError(t, os.WriteFile(path, []byte("old"), 0o600))
	require.ErrorContains(t, DumpMemoryDBToDisk(db, path), "synthetic remove failure")
}
