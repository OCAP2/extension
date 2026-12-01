//go:build ocap_abi_test

package a3interface

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWriteArmaCallbackUsesRegisteredNativeFunction(t *testing.T) {
	SetCallbackSinkForTest(nil)
	registerNativeCallbackForTest()
	t.Cleanup(func() { RVExtensionRegisterCallback(nil) })

	require.NoError(t, WriteArmaCallback("ocap_recorder", ":MISSION:SAVED:", `a"b`, "done"))
	count, name, function, data := nativeCallbackForTest()
	require.Equal(t, 1, count)
	require.Equal(t, "ocap_recorder", name)
	require.Equal(t, ":MISSION:SAVED:", function)
	require.Equal(t, `["a""b","done"]`, data)
}
