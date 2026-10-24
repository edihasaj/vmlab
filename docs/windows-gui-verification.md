---
summary: Windows GUI DPI and interactive-task regression verification.
read_when:
  - Changing Windows GUI input, screenshots, or interactive task execution.
---

# Windows GUI verification, 24 October 2026

The Windows 11 ARM64 QA VM on MacBook Server runs build 26200.8973 with
200% scaling. The installed VMLab 0.4.0 screenshot path returned a cropped
image. The corrected SSH screenshot path captured the complete 2776 by 1632
desktop, matching the native Parallels capture.

The candidate was exercised through `win-server-ssh` in the existing unlocked
Firefox 157.0.1 session. A coordinate click from the full screenshot opened the
dedicated Scriptix caption fixture. A second click opened Find and Replace,
and `gui --kind type --text Scriptix` entered the query and displayed its match.
This verifies actual screenshot, click and text input; it does not establish
the caption editor's separate save/reopen or laptop viewport acceptance checks.

Automated validation passed `go test -race ./...`, `go vet ./...`, `go build
./...` and formatting/diff checks. Regression tests cover DPI initialization
before screenshot measurement and input, the rejected-awareness fallback,
overlapping Parallels calls with distinct files/tasks, and cleanup after a
scheduler launch failure. Independent review also executed the DPI prelude in
PowerShell using native API stubs for success, NULL return and API exception.

Known limits remain visible: UI Automation `click-text` can block inside a
browser provider, so coordinate input is the verified browser route. Native
Parallels `prlctl exec` intermittently returned `PrlJob_GetResult: Invalid
argument` during staging on this host. The SSH GUI route succeeded; this
change does not claim to repair the Parallels SDK error.
