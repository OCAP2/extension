package websocket

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubMkdirTemp replaces the creation of new spool directories.
func stubMkdirTemp(t *testing.T, mkdirTemp func(dir, pattern string) (string, error)) {
	t.Helper()
	old := spoolMkdirTemp
	spoolMkdirTemp = mkdirTemp
	t.Cleanup(func() { spoolMkdirTemp = old })
}

// stubReadDir replaces spool directory listings.
func stubReadDir(t *testing.T, readDir func(string) ([]os.DirEntry, error)) {
	t.Helper()
	old := spoolReadDir
	spoolReadDir = readDir
	t.Cleanup(func() { spoolReadDir = old })
}

// listSpoolAs makes listings of dir show the entries of other instead, so the
// spool names segment files that dir does not hold.
func listSpoolAs(t *testing.T, dir, other string) {
	t.Helper()
	stubReadDir(t, func(path string) ([]os.DirEntry, error) {
		if path == dir {
			return os.ReadDir(other)
		}
		return os.ReadDir(path)
	})
}

// segmentFiles creates empty segments with the given first sequence numbers
// in a new directory and returns it.
func segmentFiles(t *testing.T, firstSeqs ...uint64) string {
	t.Helper()
	dir := t.TempDir()
	for _, seq := range firstSeqs {
		require.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("%020d.seg", seq)), nil, 0o644))
	}
	return dir
}

// recordHeader is the spool header of a record numbered seq of n bytes.
func recordHeader(seq uint64, n uint32) []byte {
	var header [spoolHeaderBytes]byte
	binary.BigEndian.PutUint64(header[:8], seq)
	binary.BigEndian.PutUint32(header[8:], n)
	return header[:]
}

// failedWriter returns a buffered writer whose disk write already failed.
func failedWriter() *bufio.Writer {
	w := bufio.NewWriterSize(failingWriter{}, 16)
	_, _ = w.Write(make([]byte, 32)) // larger than the buffer: written through, and fails
	return w
}

func TestOpenSpoolCreationFailures(t *testing.T) {
	// mkdirTempWith creates the temporary directory holding a directory
	// named name, so creating that file fails.
	mkdirTempWith := func(name string) func(string, string) (string, error) {
		return func(dir, pattern string) (string, error) {
			tmp, err := os.MkdirTemp(dir, pattern)
			if err == nil {
				err = os.Mkdir(filepath.Join(tmp, name), 0o755)
			}
			return tmp, err
		}
	}
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, dir string)
		want  string
		left  []string // what the parent directory holds afterwards
	}{
		{
			name: "directory",
			setup: func(t *testing.T, _ string) {
				stubMkdirTemp(t, func(string, string) (string, error) { return "", errSynthetic })
			},
			want: "create spool dir",
		},
		{name: "live file", setup: func(t *testing.T, _ string) { stubMkdirTemp(t, mkdirTempWith(spoolLiveFile)) }, want: "create spool dir"},
		{
			name:  "name taken",
			setup: func(t *testing.T, dir string) { require.NoError(t, os.MkdirAll(filepath.Join(dir, "other"), 0o755)) },
			want:  "create spool dir",
			left:  []string{"mission"},
		},
		{name: "lock", setup: func(t *testing.T, _ string) { stubMkdirTemp(t, mkdirTempWith(spoolLockFile)) }, want: "lock spool dir"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			dir := filepath.Join(parent, "mission")
			tc.setup(t, dir)

			_, err := openSpool(dir, 0, slog.Default())
			require.ErrorContains(t, err, tc.want)
			entries, err := os.ReadDir(parent)
			require.NoError(t, err)
			var left []string
			for _, e := range entries {
				left = append(left, e.Name())
			}
			assert.Equal(t, tc.left, left, "nothing half-created is left behind")
		})
	}
}

func TestTryLockSpoolReportsLockFailure(t *testing.T) {
	old := lockFileFn
	lockFileFn = func(*os.File) error { return errSynthetic }
	t.Cleanup(func() { lockFileFn = old })

	_, err := tryLockSpool(t.TempDir())
	require.ErrorIs(t, err, errSynthetic)
}

func TestSpoolAppendWriteFailures(t *testing.T) {
	rotateEveryRecord := func(t *testing.T) {
		old := spoolSegmentBytes
		spoolSegmentBytes = 1
		t.Cleanup(func() { spoolSegmentBytes = old })
	}
	for _, tc := range []struct {
		name string
		fail func(t *testing.T, sp *spool)
	}{
		{name: "flush before rotation", fail: func(t *testing.T, sp *spool) {
			rotateEveryRecord(t)
			sp.w = failedWriter()
		}},
		{name: "close before rotation", fail: func(t *testing.T, sp *spool) {
			rotateEveryRecord(t)
			require.NoError(t, sp.w.Flush())
			require.NoError(t, sp.file.Close())
		}},
		{name: "new segment", fail: func(t *testing.T, sp *spool) {
			rotateEveryRecord(t)
			require.NoError(t, os.Mkdir(filepath.Join(sp.dir, fmt.Sprintf("%020d.seg", 2)), 0o755))
		}},
		{name: "record header", fail: func(_ *testing.T, sp *spool) { sp.w = failedWriter() }},
		{name: "record body", fail: func(_ *testing.T, sp *spool) { sp.w = bufio.NewWriterSize(failingWriter{}, 16) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sp := newTestSpool(t, 0)
			spoolN(t, sp, 1, 1)
			sp.mu.Lock()
			tc.fail(t, sp)
			sp.mu.Unlock()

			require.Error(t, sp.append(2, make([]byte, 64)))
			assert.False(t, sp.healthy(), "nothing more is spooled")
		})
	}
}

func TestSpoolFlushFailureStopsSpooling(t *testing.T) {
	sp := newTestSpool(t, 0)
	spoolN(t, sp, 1, 1)
	sp.mu.Lock()
	sp.w = failedWriter()
	sp.flushLocked()
	sp.mu.Unlock()
	assert.False(t, sp.healthy())
}

func TestSpoolReadEdges(t *testing.T) {
	t.Run("unreadable segment", func(t *testing.T) {
		var out []logEntry
		var n int
		_, err := readSegment(t.TempDir(), 1, 1, 1<<20, &out, &n) // a directory reads as an error
		require.Error(t, err)
	})

	t.Run("numbering gap", func(t *testing.T) {
		sp := newTestSpool(t, 0)
		require.NoError(t, sp.append(1, []byte("one")))
		require.NoError(t, sp.append(3, []byte("three")))
		got, err := sp.read(1, 2, 1<<20)
		require.NoError(t, err)
		assert.Equal(t, []uint64{1}, seqs(got))
	})

	t.Run("record cut short", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "cut.seg")
		require.NoError(t, os.WriteFile(path, append(recordHeader(1, 100), "only ten b"...), 0o644))
		for _, from := range []uint64{1, 2} { // read, or skipped as before the range
			var out []logEntry
			var n int
			done, err := readSegment(path, from, 5, 1<<20, &out, &n)
			require.NoError(t, err)
			assert.False(t, done)
			assert.Empty(t, out)
		}
	})
}

func TestSpoolKeptWhenLiveFileCannotBeRemoved(t *testing.T) {
	sp := newTestSpool(t, 0)
	spoolN(t, sp, 1, 2)
	live := filepath.Join(sp.dir, spoolLiveFile)
	require.NoError(t, os.Remove(live))
	require.NoError(t, os.MkdirAll(filepath.Join(live, "busy"), 0o755))

	assert.True(t, sp.keepIntact(), "every record reached the disk")
	paths, _, err := spoolSegments(sp.dir)
	require.NoError(t, err)
	assert.Len(t, paths, 1)
}

func TestSpoolRemovalFailures(t *testing.T) {
	// vanishedSpool returns a spool whose directory is gone and whose listing
	// fails, so it cannot be removed and no dropped marker is left.
	vanishedSpool := func(t *testing.T) *spool {
		sp := newTestSpool(t, 0)
		sp.lock.release() // Windows deletes no open file
		require.NoError(t, os.RemoveAll(sp.dir))
		stubReadDir(t, func(string) ([]os.DirEntry, error) { return nil, errSynthetic })
		return sp
	}

	t.Run("remove", func(t *testing.T) {
		require.ErrorIs(t, vanishedSpool(t).remove(), errSynthetic)
	})

	t.Run("remove logged", func(t *testing.T) {
		logs := captureLogs(t)
		removeSpool(vanishedSpool(t))
		assert.Contains(t, logs.String(), "WebSocket spool not removed")
	})

	t.Run("incomplete spool", func(t *testing.T) {
		sp := vanishedSpool(t)
		sp.mu.Lock()
		sp.failed = errSpoolFull
		sp.mu.Unlock()
		assert.False(t, sp.keepIntact())
	})

	t.Run("left for recovery", func(t *testing.T) {
		sp := newTestSpool(t, 0)
		spoolN(t, sp, 1, 1)
		old := spoolRemoveAll
		spoolRemoveAll = func(string) error { return errSynthetic }
		t.Cleanup(func() { spoolRemoveAll = old })

		require.NoError(t, sp.remove(), "recovery deletes a dropped spool")
		assert.FileExists(t, filepath.Join(sp.dir, spoolDroppedFile))
	})

	t.Run("segment", func(t *testing.T) {
		sp := newTestSpool(t, 0)
		spoolN(t, sp, 1, 1)
		busy := filepath.Join(t.TempDir(), "busy.seg")
		require.NoError(t, os.MkdirAll(filepath.Join(busy, "x"), 0o755))
		sp.mu.Lock()
		sp.segments = append(sp.segments, spoolSegment{firstSeq: 2, path: busy})
		sp.mu.Unlock()

		dropped, err := sp.shut(true, false)
		require.Error(t, err)
		assert.True(t, dropped)
	})
}

func TestRemoveSpoolDirEdges(t *testing.T) {
	require.NoError(t, removeSpoolDir(filepath.Join(t.TempDir(), "gone")))

	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, spoolDroppedFile, "busy"), 0o755))
	require.Error(t, removeSpoolDir(dir), "the dropped marker stays until it is removed")
}

func TestDropSpoolSegmentsFailures(t *testing.T) {
	t.Run("marker", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.Mkdir(filepath.Join(dir, spoolDroppedFile), 0o755))
		require.Error(t, dropSpoolSegments(dir))
	})

	t.Run("listing", func(t *testing.T) {
		dir := t.TempDir()
		stubReadDir(t, func(string) ([]os.DirEntry, error) { return nil, errSynthetic })
		require.ErrorIs(t, dropSpoolSegments(dir), errSynthetic)
		assert.FileExists(t, filepath.Join(dir, spoolDroppedFile), "marked before its segments go")
	})

	t.Run("segment", func(t *testing.T) {
		dir := t.TempDir()
		listSpoolAs(t, dir, segmentFiles(t, 1)) // a segment that is already gone
		require.ErrorIs(t, dropSpoolSegments(dir), os.ErrNotExist)
	})
}
