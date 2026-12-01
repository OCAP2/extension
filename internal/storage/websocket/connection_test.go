package websocket

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	ws "github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/OCAP2/extension/v5/pkg/streaming"
)

var (
	errSyntheticWrite = errors.New("synthetic write failure")
	errSynthetic      = errors.New("synthetic failure")
)

// faultConn is a network connection that fails its read deadline, its writes
// after the WebSocket upgrade, or its close, as a test chooses.
type faultConn struct {
	net.Conn
	failReadDeadline bool
	writesAllowed    int32 // frames written after the upgrade before writes fail; < 0 never fails
	closeErr         error
	upgraded         atomic.Bool
	frames           atomic.Int32
}

func (c *faultConn) Read(p []byte) (int, error) {
	c.upgraded.Store(true) // the client reads only after sending the upgrade request
	return c.Conn.Read(p)
}

func (c *faultConn) Write(p []byte) (int, error) {
	if c.upgraded.Load() && c.writesAllowed >= 0 && c.frames.Add(1) > c.writesAllowed {
		return 0, errSyntheticWrite
	}
	return c.Conn.Write(p)
}

func (c *faultConn) SetReadDeadline(t time.Time) error {
	if c.failReadDeadline {
		return errSynthetic
	}
	return c.Conn.SetReadDeadline(t)
}

func (c *faultConn) Close() error {
	err := c.Conn.Close()
	if c.closeErr != nil {
		return c.closeErr
	}
	return err
}

// faultDialer dials connections that configure sets up to fail.
func faultDialer(configure func(*faultConn)) *ws.Dialer {
	return &ws.Dialer{NetDialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		fc := &faultConn{Conn: conn, writesAllowed: -1}
		configure(fc)
		return fc, nil
	}}
}

// useDialer makes every connection the package opens use d.
func useDialer(t *testing.T, d *ws.Dialer) {
	t.Helper()
	old := wsDialer
	wsDialer = d
	t.Cleanup(func() { wsDialer = old })
}

// dialFault opens a connection to url that configure sets up to fail.
func dialFault(t *testing.T, url string, configure func(*faultConn)) *ws.Conn {
	t.Helper()
	conn, _, err := faultDialer(configure).Dial(url, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// scriptServer serves every WebSocket connection with script.
func scriptServer(t *testing.T, script func(c *ws.Conn)) string {
	t.Helper()
	upgrader := ws.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		script(c)
	}))
	t.Cleanup(srv.Close)
	return wsURL(srv)
}

// readUntilClosed reads a connection until the client goes away.
func readUntilClosed(c *ws.Conn) {
	for {
		if _, _, err := c.ReadMessage(); err != nil {
			return
		}
	}
}

// answer reads one envelope and answers it with reply. It reports whether
// both succeeded.
func answer(c *ws.Conn, reply streaming.AckMessage) bool {
	if _, _, err := c.ReadMessage(); err != nil {
		return false
	}
	data, _ := json.Marshal(reply)
	return c.WriteMessage(ws.TextMessage, data) == nil
}

// closedURL returns the address of a server that is no longer listening.
func closedURL(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.NotFoundHandler())
	url := wsURL(srv)
	srv.Close()
	return url
}

// missionConnection returns a connection with a mission logged, as a
// replacement socket finds it. resumable is whether start_mission was
// acknowledged with resume support.
func missionConnection(t *testing.T, opts connOptions, resumable bool) *connection {
	t.Helper()
	c := newConnection(slog.Default(), opts)
	start, err := marshalEnvelope(streaming.TypeStartMission, streaming.StartMissionPayload{MissionID: "m-1", ProducerID: "p-1"}, 1)
	require.NoError(t, err)
	resume, err := marshalEnvelope(streaming.TypeResume, streaming.ResumePayload{MissionID: "m-1", ProducerID: "p-1"}, 0)
	require.NoError(t, err)
	require.NoError(t, c.beginMission(func(uint64) ([]byte, error) { return start, nil }, resume, nil))
	c.setResumable(resumable)
	t.Cleanup(func() { _ = c.close() })
	return c
}

func TestHandshakeFailures(t *testing.T) {
	for _, tc := range []struct {
		name      string
		resumable bool
		configure func(*faultConn)
		script    func(*ws.Conn)
		want      error
		wantText  string
	}{
		{name: "read deadline", configure: func(fc *faultConn) { fc.failReadDeadline = true }, want: errSynthetic},
		{name: "legacy start replay", configure: func(fc *faultConn) { fc.writesAllowed = 0 }, want: errSyntheticWrite},
		{name: "resume", resumable: true, configure: func(fc *faultConn) { fc.writesAllowed = 0 }, want: errSyntheticWrite},
		{name: "resume reply lost", resumable: true, script: func(c *ws.Conn) { _, _, _ = c.ReadMessage() }, wantText: "resume: "},
		{
			name: "restart", resumable: true, configure: func(fc *faultConn) { fc.writesAllowed = 1 },
			script: func(c *ws.Conn) {
				if answer(c, streaming.AckMessage{Type: streaming.ServerResumeUnknown}) {
					readUntilClosed(c)
				}
			},
			want: errSyntheticWrite,
		},
		{
			name: "restart acknowledgement lost", resumable: true,
			script: func(c *ws.Conn) {
				if answer(c, streaming.AckMessage{Type: streaming.ServerResumeUnknown}) {
					_, _, _ = c.ReadMessage() // the start, never acknowledged
				}
			},
			wantText: "restart mission: ",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script, configure := tc.script, tc.configure
			if script == nil {
				script = readUntilClosed
			}
			if configure == nil {
				configure = func(*faultConn) {}
			}
			conn := dialFault(t, scriptServer(t, script), configure)
			c := missionConnection(t, connOptions{}, tc.resumable)

			_, _, err := c.handshake(conn)
			if tc.want != nil {
				require.ErrorIs(t, err, tc.want)
			} else {
				require.ErrorContains(t, err, tc.wantText)
			}
		})
	}
}

func TestHandshakeSkipsUnreadableServerMessages(t *testing.T) {
	url := scriptServer(t, func(c *ws.Conn) {
		if _, _, err := c.ReadMessage(); err != nil {
			return
		}
		_ = c.WriteMessage(ws.TextMessage, []byte("not json"))
		data, _ := json.Marshal(streaming.AckMessage{Type: streaming.ServerResumeOK, Seq: 1})
		_ = c.WriteMessage(ws.TextMessage, data)
		readUntilClosed(c)
	})
	conn := dialFault(t, url, func(*faultConn) {})
	c := missionConnection(t, connOptions{}, true)

	cursor, _, err := c.handshake(conn)
	require.NoError(t, err)
	assert.Equal(t, uint64(1), cursor)
}

func TestWriteLoopStopsWhenConnectionCloses(t *testing.T) {
	c := newConnection(slog.Default(), connOptions{})
	s := &socket{dead: make(chan struct{})} // never lost: only the closed connection stops it
	stopped := make(chan struct{})
	go func() {
		c.writeLoop(s, 0, c.log.currentEpoch(), 0)
		close(stopped)
	}()
	require.NoError(t, c.close())
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("an idle writer kept running after the connection closed")
	}
}

func TestWriteLoopWritesNothingAfterConnectionCloses(t *testing.T) {
	c := newConnection(slog.Default(), connOptions{})
	_, err := c.log.append(func(uint64) ([]byte, error) { return []byte("queued"), nil })
	require.NoError(t, err)
	require.NoError(t, c.close())

	c.writeLoop(&socket{dead: make(chan struct{})}, 0, c.log.currentEpoch(), 0)
	assert.Zero(t, c.sent.Load(), "the queued envelope is not written")
}

func TestWriteLoopStopsPacingWhenSocketDies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newConnection(slog.Default(), connOptions{resendRate: 1})
		seq, err := c.log.append(func(uint64) ([]byte, error) { return []byte("backlog"), nil })
		require.NoError(t, err)
		s := &socket{dead: make(chan struct{})}
		stopped := make(chan struct{})
		go func() {
			c.writeLoop(s, 0, c.log.currentEpoch(), seq)
			close(stopped)
		}()
		synctest.Wait() // the writer waits for the backlog's turn
		close(s.dead)
		<-stopped
		assert.Zero(t, c.sent.Load(), "nothing was written")
	})
}

func TestDeliverAckDropsWhenNobodyWaits(t *testing.T) {
	c := newConnection(slog.Default(), connOptions{})
	for range ackChSize + 1 {
		c.deliverAck(streaming.AckMessage{Type: streaming.ServerAck, For: streaming.TypeEndMission})
	}
	assert.Len(t, c.ackCh, ackChSize)
}

func TestReconnectLeavesRunningReconnectAlone(t *testing.T) {
	c := newConnection(slog.Default(), connOptions{})
	c.reconnecting.Store(true)
	c.reconnect()
	assert.True(t, c.reconnecting.Load(), "the reconnect already running still owns the flag")
}

func TestReconnectRetriesFailedRestore(t *testing.T) {
	var dials atomic.Int32
	url := scriptServer(t, func(c *ws.Conn) {
		dials.Add(1)
		_, _, _ = c.ReadMessage() // the resume, never answered
	})
	c := missionConnection(t, connOptions{reconnectMin: time.Millisecond, reconnectMax: 2 * time.Millisecond}, true)
	c.wsURL = url

	stopped := make(chan struct{})
	go func() {
		c.reconnectOnce()
		close(stopped)
	}()
	require.Eventually(t, func() bool { return dials.Load() >= 2 }, 5*time.Second, time.Millisecond, "a failed restore is retried")
	require.NoError(t, c.close())
	<-stopped
	assert.Nil(t, c.sock)
}

func TestReconnectStopsWhenClosedWhileAttaching(t *testing.T) {
	c := newConnection(slog.Default(), connOptions{reconnectMin: time.Millisecond})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = c.close() // the backend closes while the replacement socket is dialed
		conn, err := (&ws.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close()
		readUntilClosed(conn)
	}))
	t.Cleanup(srv.Close)
	c.wsURL = wsURL(srv)

	c.reconnectOnce()
	assert.Nil(t, c.sock, "a closed connection attaches no socket")
}

func TestBeginMissionReportsUnloggedStart(t *testing.T) {
	c := newConnection(slog.Default(), connOptions{})
	err := c.beginMission(func(uint64) ([]byte, error) { return nil, errSynthetic }, nil, nil)
	require.ErrorIs(t, err, errSynthetic)
	assert.Nil(t, c.startData)
}

func TestCloseReportsSocketCloseFailure(t *testing.T) {
	conn := dialFault(t, scriptServer(t, readUntilClosed), func(fc *faultConn) { fc.closeErr = errSynthetic })
	c := newConnection(slog.Default(), connOptions{})
	c.sock = &socket{conn: conn, dead: make(chan struct{})}
	require.ErrorIs(t, c.close(), errSynthetic)
}
