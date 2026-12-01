---
name: ocap-recorder-local-verification
description: Select and run OCAP Recorder Go, race, coverage, and native build checks with CI and CGO in view.
---

Start with [Contributing](../../../CONTRIBUTING.md), [CI](../../../.github/workflows), and the [local test cases](../../../docs/testkit.md). Run focused normal and failure paths before the shared suite. Check statement coverage and use the race detector when changing queues, workers, timers, or WebSocket ownership. Verify both native targets for build and ABI changes when their toolchains are available.
