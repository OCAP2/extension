---
name: ocap-recorder-contract-review
description: Review compatibility boundaries for OCAP Recorder native arguments, mission storage, JSON export, and WebSocket delivery.
---

Read [Maintainer context](../../../docs/maintainer-context.md). Check native exports, argument order, callback shape, and exact command names against existing callers. For recording changes, follow field presence, frame numbering, and event representation through the writer and player. For streaming changes, verify old peer behavior, retries, and durable acknowledgement. Report the input, writer, consumer, outcome, and test.
