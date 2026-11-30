//go:build ocap_abi_test

package a3interface

/*
#include <stdio.h>
#include <string.h>

typedef int (*extensionCallback)(char const *name, char const *function, char const *data);

static char callbackName[256];
static char callbackFunction[256];
static char callbackData[1024];
static int callbackCount;

static int testExtensionCallback(char const *name, char const *function, char const *data) {
	snprintf(callbackName, sizeof(callbackName), "%s", name ? name : "");
	snprintf(callbackFunction, sizeof(callbackFunction), "%s", function ? function : "");
	snprintf(callbackData, sizeof(callbackData), "%s", data ? data : "");
	callbackCount++;
	return 17;
}

static extensionCallback testExtensionCallbackPointer(void) {
	return testExtensionCallback;
}

static int testExtensionCallbackCount(void) { return callbackCount; }
static char const *testExtensionCallbackName(void) { return callbackName; }
static char const *testExtensionCallbackFunction(void) { return callbackFunction; }
static char const *testExtensionCallbackData(void) { return callbackData; }
static void resetTestExtensionCallback(void) {
	callbackCount = 0;
	callbackName[0] = callbackFunction[0] = callbackData[0] = '\0';
}
*/
import "C"

func registerNativeCallbackForTest() {
	C.resetTestExtensionCallback()
	RVExtensionRegisterCallback(C.testExtensionCallbackPointer())
}

func nativeCallbackForTest() (count int, name, function, data string) {
	return int(C.testExtensionCallbackCount()),
		C.GoString(C.testExtensionCallbackName()),
		C.GoString(C.testExtensionCallbackFunction()),
		C.GoString(C.testExtensionCallbackData())
}
