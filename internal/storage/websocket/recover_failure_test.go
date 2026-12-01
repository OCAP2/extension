package websocket

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	ws "github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OCAP2/extension/v5/pkg/core"
	"github.com/OCAP2/extension/v5/pkg/streaming"
)

var errSyntheticMarshal = errors.New("synthetic marshal failure")

// failMarshal makes jsonMarshal fail for the values fail selects.
func failMarshal(t *testing.T, fail func(v any) bool) {
	t.Helper()
	old := jsonMarshal
	jsonMarshal = func(v any) ([]byte, error) {
		if fail(v) {
			return nil, errSyntheticMarshal
		}
		return old(v)
	}
	t.Cleanup(func() { jsonMarshal = old })
}

func isType[T any](v any) bool {
	_, ok := v.(T)
	return ok
}

// recoveryBackend returns a backend that recovers missions from url. It is
// not initialized: tests call recoverMission themselves.
func recoveryBackend(t *testing.T, url string) *Backend {
	t.Helper()
	b := New(Config{URL: url, SaveTimeout: 5 * time.Second, ResendBytesPerSec: -1})
	t.Cleanup(func() { _ = b.Close() })
	return b
}

// leftSpool writes the spool a crashed producer leaves: a start_mission and
// n soldier states, numbered from 1. With discarded, a discard_mission ends
// it.
func leftSpool(t *testing.T, producerID string, n int, discarded bool) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "m-left")
	if discarded {
		writeDiscardedSpool(t, dir, "m-left", producerID, n)
	} else {
		writeTestSpool(t, dir, "m-left", producerID, n)
	}
	return dir
}

// resumeOK is a discard-capable server's answer when it holds envelopes up
// to seq.
func resumeOK(seq uint64) *streaming.AckMessage {
	return &streaming.AckMessage{Type: streaming.ServerResumeOK, Seq: seq, ProtocolVersion: streaming.ProtocolVersionDiscard}
}

func TestRecoverMissionUnreadableSpool(t *testing.T) {
	b := recoveryBackend(t, closedURL(t))

	t.Run("listing", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "m-left")
		require.NoError(t, os.WriteFile(file, nil, 0o644))
		err := b.recoverMission(file, nil)
		require.Error(t, err)
		assert.NotErrorIs(t, err, errSpoolDiscarded, "kept for the next pass")
	})

	t.Run("start", func(t *testing.T) {
		dir := leftSpool(t, "p-old", 1, false)
		listSpoolAs(t, dir, segmentFiles(t, 0)) // its first segment is gone
		require.ErrorContains(t, b.recoverMission(dir, nil), "read start: ")
	})

	t.Run("server unreachable", func(t *testing.T) {
		require.ErrorContains(t, b.recoverMission(leftSpool(t, "p-old", 1, false), nil), "websocket dial failed")
	})

	t.Run("end", func(t *testing.T) {
		b := recoveryBackend(t, scriptServer(t, readUntilClosed))
		dir := leftSpool(t, "p-old", 1, false)
		listSpoolAs(t, dir, segmentFiles(t, 1, 2)) // its last segment is gone
		require.ErrorContains(t, b.recoverMission(dir, nil), "read end: ")
	})
}

func TestRecoverMissionConnectionFailures(t *testing.T) {
	writes := func(n int32) func(*faultConn) { return func(fc *faultConn) { fc.writesAllowed = n } }
	for _, tc := range []struct {
		name      string
		discarded bool                  // the spool ends with discard_mission
		reply     *streaming.AckMessage // the answer to resume; nil never answers
		configure func(*faultConn)
		marshal   func(any) bool // envelopes that fail to encode
		want      error
	}{
		{name: "resume envelope", marshal: isType[streaming.ResumePayload], want: errSyntheticMarshal},
		{name: "read deadline", configure: func(fc *faultConn) { fc.failReadDeadline = true }, want: errSynthetic},
		{name: "resume", configure: writes(0), want: errSyntheticWrite},
		{
			name: "discard finished before", discarded: true,
			reply: &streaming.AckMessage{Type: streaming.ServerResumeCompleted, ProtocolVersion: streaming.ProtocolVersionDiscard},
			want:  errDiscardFinished,
		},
		{name: "discard envelope", discarded: true, reply: resumeOK(3), marshal: isType[streaming.DiscardMissionPayload], want: errSyntheticMarshal},
		{name: "discard", discarded: true, reply: resumeOK(3), configure: writes(1), want: errSyntheticWrite},
		{
			name: "recovered start", reply: &streaming.AckMessage{Type: streaming.ServerResumeUnknown},
			marshal: isType[map[string]json.RawMessage], want: errSyntheticMarshal,
		},
		{name: "end envelope", reply: resumeOK(3), marshal: isType[streaming.EndMissionPayload], want: errSyntheticMarshal},
		{name: "end", reply: resumeOK(3), configure: writes(1), want: errSyntheticWrite},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Records 1-3: start_mission, states, and with discarded the discard.
			n := 2
			if tc.discarded {
				n = 1
			}
			dir := leftSpool(t, "p-old", n, tc.discarded)
			url := scriptServer(t, func(c *ws.Conn) {
				if tc.reply == nil || answer(c, *tc.reply) {
					readUntilClosed(c)
				}
			})
			if tc.configure != nil {
				useDialer(t, faultDialer(tc.configure))
			}
			if tc.marshal != nil {
				failMarshal(t, tc.marshal)
			}
			b := recoveryBackend(t, url)
			require.ErrorIs(t, b.recoverMission(dir, nil), tc.want)
		})
	}
}

func TestRecoverMissionDiscardUnconfirmed(t *testing.T) {
	url := scriptServer(t, func(c *ws.Conn) {
		if answer(c, *resumeOK(3)) {
			_, _, _ = c.ReadMessage() // the discard, never acknowledged
		}
	})
	b := recoveryBackend(t, url)
	err := b.recoverMission(leftSpool(t, "p-old", 1, true), nil)
	require.ErrorContains(t, err, "connection lost before the mission was finished")
}

func TestRecoverMissionDefersOwnMissionWhenServerHoldsNothing(t *testing.T) {
	url := scriptServer(t, func(c *ws.Conn) {
		// A server without discard that resumed the session before any
		// envelope reached it.
		if answer(c, streaming.AckMessage{Type: streaming.ServerResumeOK, ProtocolVersion: streaming.ProtocolVersionResume}) {
			readUntilClosed(c)
		}
	})
	b := recoveryBackend(t, url)
	b.mu.Lock()
	b.active = true // this process records a mission meanwhile
	b.mu.Unlock()

	require.ErrorIs(t, b.recoverMission(leftSpool(t, b.producerID, 1, false), nil), errRecoveryDeferred)
}

func TestRecoverMissionStopsWhilePacing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "m-left")
	sp, err := openSpool(dir, 0, slog.Default())
	require.NoError(t, err)
	start, err := marshalEnvelope(streaming.TypeStartMission, streaming.StartMissionPayload{
		Mission: &core.Mission{MissionName: "Recovered"}, World: &core.World{WorldName: "altis"},
		MissionID: "m-left", ProducerID: "p-old", ProtocolVersion: streaming.ProtocolVersionResume,
	}, 1)
	require.NoError(t, err)
	require.NoError(t, sp.append(1, start))
	big, err := marshalEnvelope(streaming.TypeSoldierState, &core.SoldierState{SoldierID: 1, UnitName: strings.Repeat("x", 64<<10)}, 2)
	require.NoError(t, err)
	require.NoError(t, sp.append(2, big))
	require.NoError(t, sp.close())

	done := make(chan struct{})
	url := scriptServer(t, func(c *ws.Conn) {
		if !answer(c, streaming.AckMessage{Type: streaming.ServerResumeUnknown}) {
			return
		}
		if _, _, err := c.ReadMessage(); err == nil {
			close(done) // the start went out within the burst; the state waits for many seconds
		}
		readUntilClosed(c)
	})
	b := New(Config{URL: url, SaveTimeout: 5 * time.Second, ResendBytesPerSec: 4 * (len(start) + 64)})
	t.Cleanup(func() { _ = b.Close() })

	require.ErrorIs(t, b.recoverMission(dir, done), errConnectionClosed)
}

func TestAwaitRecoveredStops(t *testing.T) {
	b := New(Config{SaveTimeout: 10 * time.Millisecond})
	t.Cleanup(func() { _ = b.Close() })
	require.ErrorContains(t, b.awaitRecovered(make(chan error), nil), "timeout waiting")

	done := make(chan struct{})
	close(done)
	require.ErrorIs(t, b.awaitRecovered(make(chan error), done), errConnectionClosed)
}

func TestMarkRecoveredRejectsMalformedStart(t *testing.T) {
	_, err := markRecovered([]byte("not json"))
	require.Error(t, err)
	_, err = markRecovered([]byte(`{"type":"start_mission","payload":"text"}`))
	require.Error(t, err)

	start, err := marshalEnvelope(streaming.TypeStartMission, streaming.StartMissionPayload{MissionID: "m-left"}, 1)
	require.NoError(t, err)
	failMarshal(t, isType[map[string]json.RawMessage])
	_, err = markRecovered(start)
	require.ErrorIs(t, err, errSyntheticMarshal)
}

func TestSpooledDiscardReadsLastRecord(t *testing.T) {
	_, err := spooledDiscard([]string{filepath.Join(t.TempDir(), "gone.seg")})
	require.Error(t, err)

	dir := leftSpool(t, "p-old", 1, true)
	paths, _, err := spoolSegments(dir)
	require.NoError(t, err)
	empty := filepath.Join(segmentFiles(t, 9), "00000000000000000009.seg") // rotated, nothing written yet
	seq, err := spooledDiscard(append(paths, empty))
	require.NoError(t, err)
	assert.Equal(t, uint64(3), seq)

	seq, err = spooledDiscard([]string{empty})
	require.NoError(t, err)
	assert.Zero(t, seq, "nothing recorded")
}

func TestScanFailures(t *testing.T) {
	keep := func(uint64, []byte) error { return nil }
	require.Error(t, scanSpool([]string{filepath.Join(t.TempDir(), "gone.seg")}, keep))
	require.ErrorIs(t, scanRecords(iotest.ErrReader(errSynthetic), keep), errSynthetic)
	headerOnly := io.MultiReader(bytes.NewReader(recordHeader(1, 10)), iotest.ErrReader(errSynthetic))
	require.ErrorIs(t, scanRecords(headerOnly, keep), errSynthetic)
}

func TestRecoverSpoolsStopsWhenBackendCloses(t *testing.T) {
	spoolDir := t.TempDir()
	writeTestSpool(t, filepath.Join(spoolDir, "m-left"), "m-left", "p-old", 1)
	b := New(Config{URL: closedURL(t), SpoolDir: spoolDir})
	t.Cleanup(func() { _ = b.Close() })
	done := make(chan struct{})
	close(done)

	b.recoverSpools(done)
	assert.DirExists(t, filepath.Join(spoolDir, "m-left"))
	assert.Zero(t, b.recovered.Load())
}
