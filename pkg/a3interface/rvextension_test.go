package a3interface

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"unsafe"

	"github.com/OCAP2/extension/v5/internal/dispatcher"
	"github.com/stretchr/testify/assert"
)

func TestConfigAccessors(t *testing.T) {
	previousVersion := Config.rvExtensionVersion
	previousDispatcher := Config.dispatcher
	t.Cleanup(func() {
		Config.rvExtensionVersion = previousVersion
		Config.dispatcher = previousDispatcher
	})

	SetVersion("test-version")
	assert.Equal(t, "test-version", Config.rvExtensionVersion)

	dispatcher, err := dispatcher.New(nil)
	assert.NoError(t, err)
	SetDispatcher(dispatcher)
	assert.Same(t, dispatcher, GetDispatcher())
}

func TestRVExtensionVersionWritesVersion(t *testing.T) {
	previousVersion := Config.rvExtensionVersion
	t.Cleanup(func() { Config.rvExtensionVersion = previousVersion })
	SetVersion("v-test")

	output := make([]byte, 32)
	invokeExtensionVersion(unsafe.Pointer(&output[0]), uintptr(len(output)))
	assert.Equal(t, "v-test\x00", string(output[:7]))
}

func TestRVExtensionDispatchAndFallback(t *testing.T) {
	previousDispatcher := Config.dispatcher
	t.Cleanup(func() { Config.dispatcher = previousDispatcher })
	d, err := dispatcher.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	d.Register(":TEST:", func(e dispatcher.Event) (any, error) {
		if e.Args[0] != ":TEST:|payload" {
			return nil, fmt.Errorf("legacy argument lost: %q", e.Args[0])
		}
		return "handled", nil
	})
	SetDispatcher(d)

	output := make([]byte, 128)
	input := append([]byte(":TEST:|payload"), 0)
	invokeExtension(unsafe.Pointer(&output[0]), uintptr(len(output)), unsafe.Pointer(&input[0]))
	assert.Equal(t, `["ok", "handled"]`, cBufferString(output))

	output = make([]byte, 128)
	input = append([]byte(":UNKNOWN:"), 0)
	invokeExtension(unsafe.Pointer(&output[0]), uintptr(len(output)), unsafe.Pointer(&input[0]))
	assert.Equal(t, `["error", "no handler registered for :UNKNOWN:"]`, cBufferString(output))
}

func TestRVExtensionArgsDispatchesNativeArguments(t *testing.T) {
	previousDispatcher := Config.dispatcher
	t.Cleanup(func() { Config.dispatcher = previousDispatcher })
	d, err := dispatcher.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	d.Register(":ARGS:", func(e dispatcher.Event) (any, error) {
		return e.Args, nil
	})
	SetDispatcher(d)

	arg1 := append([]byte("first"), 0)
	arg2 := append([]byte("second"), 0)
	argv := []*int8{(*int8)(unsafe.Pointer(&arg1[0])), (*int8)(unsafe.Pointer(&arg2[0]))}
	input := append([]byte(":ARGS:"), 0)
	output := make([]byte, 128)
	invokeExtensionArgs(unsafe.Pointer(&output[0]), uintptr(len(output)), unsafe.Pointer(&input[0]), unsafe.Pointer(&argv[0]), 2)
	assert.Equal(t, `["ok", ["first","second"]]`, cBufferString(output))
}

func TestRVExtensionTimestampAndNoDispatcher(t *testing.T) {
	previousDispatcher := Config.dispatcher
	t.Cleanup(func() { Config.dispatcher = previousDispatcher })
	SetDispatcher(nil)

	output := make([]byte, 128)
	input := append([]byte(":SYS:TIMESTAMP:"), 0)
	invokeExtension(unsafe.Pointer(&output[0]), uintptr(len(output)), unsafe.Pointer(&input[0]))
	assert.Regexp(t, `^\["ok", "[0-9]+"\]$`, cBufferString(output))

	output = make([]byte, 128)
	input = append([]byte(":NO:DISPATCHER:"), 0)
	invokeExtensionArgs(unsafe.Pointer(&output[0]), uintptr(len(output)), unsafe.Pointer(&input[0]), nil, 0)
	assert.Equal(t, `["error", "no handler registered for :NO:DISPATCHER:"]`, cBufferString(output))

	output = make([]byte, 128)
	input = append([]byte(":SYS:TIMESTAMP:"), 0)
	invokeExtensionArgs(unsafe.Pointer(&output[0]), uintptr(len(output)), unsafe.Pointer(&input[0]), nil, 0)
	assert.Regexp(t, `^\["ok", "[0-9]+"\]$`, cBufferString(output))
}

func TestReplyToSyncArmaCallTruncatesSafely(t *testing.T) {
	output := make([]byte, 5)
	input := append([]byte(":SHORT:"), 0)
	invokeExtension(unsafe.Pointer(&output[0]), uintptr(len(output)), unsafe.Pointer(&input[0]))
	assert.Equal(t, "[\"err", string(output))

	assert.NotEmpty(t, getTimestamp())
	assert.NotEmpty(t, GetModulePath())
	armaDir, err := GetArmaDir()
	assert.NoError(t, err)
	assert.NotEmpty(t, armaDir)

	output = make([]byte, 128)
	invokePanicRecovery(unsafe.Pointer(&output[0]), uintptr(len(output)))
	assert.Equal(t, `["error", "panic in test: synthetic panic"]`, cBufferString(output))

}

func TestFormatDispatchResponseMarshalFailure(t *testing.T) {
	assert.Equal(t, `["error", "failed to encode: json: unsupported type: chan int"]`, formatDispatchResponse(":TEST:", make(chan int), nil))
}

func TestGetArmaDirReturnsWorkingDirectoryError(t *testing.T) {
	previous := armaGetwd
	armaGetwd = func() (string, error) { return "", errors.New("working directory unavailable") }
	t.Cleanup(func() { armaGetwd = previous })

	dir, err := GetArmaDir()
	assert.Empty(t, dir)
	assert.EqualError(t, err, "error getting executable directory: working directory unavailable")
}

func cBufferString(buffer []byte) string {
	for i, b := range buffer {
		if b == 0 {
			return string(buffer[:i])
		}
	}
	return string(buffer)
}

func TestFormatDispatchResponse(t *testing.T) {
	tests := []struct {
		name     string
		command  string
		result   any
		err      error
		expected string
	}{
		{
			name:     "success with string array (VERSION)",
			command:  ":SYS:VERSION:",
			result:   []string{"0.0.1", "2026-02-01"},
			err:      nil,
			expected: `["ok", ["0.0.1","2026-02-01"]]`,
		},
		{
			name:     "success with simple string",
			command:  ":SYS:INIT:",
			result:   "ok",
			err:      nil,
			expected: `["ok", "ok"]`,
		},
		{
			name:     "success with path string",
			command:  ":SYS:DIR:ARMA:",
			result:   `C:\Program Files\Arma 3`,
			err:      nil,
			expected: `["ok", "C:\Program Files\Arma 3"]`,
		},
		{
			name:     "success with nil result",
			command:  ":SOME:CMD:",
			result:   nil,
			err:      nil,
			expected: `["ok"]`,
		},
		{
			name:     "error response",
			command:  ":SYS:LOG:",
			result:   nil,
			err:      errors.New("no handler registered"),
			expected: `["error", "no handler registered"]`,
		},
		{
			name:     "success with int array",
			command:  ":DATA:",
			result:   []int{1, 2, 3},
			err:      nil,
			expected: `["ok", [1,2,3]]`,
		},
		{
			name:     "success with nested array",
			command:  ":NESTED:",
			result:   [][]string{{"a", "b"}, {"c", "d"}},
			err:      nil,
			expected: `["ok", [["a","b"],["c","d"]]]`,
		},
		{
			name:     "success with map",
			command:  ":MAP:",
			result:   map[string]int{"count": 42},
			err:      nil,
			expected: `["ok", {"count":42}]`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := formatDispatchResponse(tt.command, tt.result, tt.err)
			assert.Equal(t, tt.expected, got)
		})
	}
}

func TestResponseFormatConsistency(t *testing.T) {
	t.Run("success responses start with ok", func(t *testing.T) {
		responses := []struct {
			result any
		}{
			{result: "simple string"},
			{result: []string{"a", "b"}},
			{result: nil},
			{result: 42},
		}

		for _, r := range responses {
			got := formatDispatchResponse(":TEST:", r.result, nil)
			assert.True(t, strings.HasPrefix(got, `["ok"`))
		}
	})

	t.Run("error responses start with error", func(t *testing.T) {
		got := formatDispatchResponse(":TEST:", nil, errors.New("test error"))
		expected := `["error", "test error"]`
		assert.Equal(t, expected, got)
	})
}
