# Windows Native Capture & Input Sidecar (`devcockpit-helper-win`)

This directory will house the Phase 6 Windows native sidecar implementing the exact same socket/named-pipe binary frame protocol as `sidecars/macos-swift`:

- **Capture**: Windows Graphics Capture (`WGC` / `Direct3D11CaptureFramePool`) targeting the IDE `HWND` matched by PID + window title.
- **Encode**: Hardware H.264 via `Media Foundation` (`IMFTransform` NVENC / QuickSync / AMF) outputting Annex-B NAL units (`0x10 VideoNAL`).
- **Input**: `SendInput` mapped to logical window bounds (`GetWindowRect` + `GetDpiForWindow`), gated by `SetControl`. Note that Windows UIPI blocks `SendInput` into elevated (Administrator) windows from a non-elevated process.
- **Indicator & Local Activity**: Persistent top-center overlay window plus low-level `WH_MOUSE_LL` and `WH_KEYBOARD_LL` hooks (via `SetWindowsHookExW`) for local-activity detection (`0x11 LocalActivity`). Do **not** rely on `GetLastInputInfo` alone—the hooks must inspect `MSLLHOOKSTRUCT.flags` / `KBDLLHOOKSTRUCT.flags` and ignore events carrying `LLMHF_INJECTED` or `LLKHF_INJECTED` so sidecar-injected input never pauses itself.
