# Phosphor hardening audit

A file-by-file pass over the repository looking for bugs, races, leaks and Windows edge cases, and what was done about each one. Severity is about impact on a user: **High** can crash Phosphor, lose the screen or open a security hole; **Medium** causes visible misbehaviour in a common situation; **Low** is an edge case or hygiene.

Nothing here adds a dependency. Phosphor is still one Go binary with no cgo; the only third-party code is `golang.org/x/{sys,image}` and the WebView2 wrapper it already used.

How the numbers were measured is at the end. Anything that needs real Windows hardware to confirm is marked **needs hardware** and has a step in [TESTING.md](TESTING.md).

## Summary

| Area | High | Medium | Low | Fixed |
|---|---|---|---|---|
| Sensors (`internal/sensors`) | 2 | 2 | 2 | 5 of 6 |
| USB link and power (`internal/panel`, `cmd/phosphor`) | 2 | 4 | 3 | 9 of 9 |
| Frame pipeline (`internal/render`, `internal/app`) | 2 | 6 | 3 | 10 of 11, 1 made optional |
| Security, packaging, hygiene | 3 | 3 | 3 | 9 of 9, plus 2 checked and already right |
| Diagnostics | | | | new tab + export |

## 1. Sensors

**What was already right.** Phosphor has never shipped or loaded WinRing0 itself. CPU/GPU/disk/network load come from Windows performance counters (PDH, no driver, no admin). Temperatures come from LibreHardwareMonitorLib running in a separate PowerShell process, so a crash or hang in that library can't take Phosphor down. The one-click setup installs the current LibreHardwareMonitorLib from NuGet and the PawnIO driver from its GitHub release.

| # | Sev | File | Finding | Status |
|---|---|---|---|---|
| S1 | High | `sensors/lhm_windows.go` `FindLHM` | Copies of LibreHardwareMonitorLib in Program Files or LOCALAPPDATA were preferred over Phosphor's own copy, and the version was never checked. A user with an old LibreHardwareMonitor install (before 0.9.5) would have Phosphor load it, and that version installs the **WinRing0** driver (CVE-2020-14979, any local user can read/write physical memory and MSRs). | **Fixed.** Search order is now: the Settings path, Phosphor's own setup folder, next to the exe, then other installs. Every candidate's file version is read (`GetFileVersionInfo`) and anything older than 0.9.5 is skipped with a clear status message. The sidecar script also refuses an assembly older than 0.9.5 (exit code 7) as a second gate. |
| S2 | High | `sensors/sensors.go` `Hub.tick` | No panic recovery around provider polls. A bug in any provider (built-in counters, LHM JSON mapping) would panic the hub goroutine and kill the whole process, and the cooler screen with it. | **Fixed.** Each `Poll` runs under `recover`; the provider's status becomes `error: ...`, the stack is logged once, other providers keep working. Test: `TestHubSurvivesProviderPanic`. |
| S3 | Medium | `sensors/lhm_windows.go` `runOnce` | Shutdown order: the deferred `stdin.Close(); cmd.Wait()` ran *before* the context was cancelled. If PowerShell was stuck inside a hardware call (the "sidecar stopped answering" path), `Wait` blocked forever, the supervisor never restarted the sidecar, and sensors stayed dead until Phosphor was restarted. | **Fixed.** Close stdin, wait up to 3 s for a clean exit, then kill. |
| S4 | Low | same | The stdout scanner goroutine could block forever on its channel send after `runOnce` returned: one leaked goroutine per sidecar restart. | **Fixed.** The send selects on the context. |
| S5 | Medium | same, sidecar script | LHM's "controllers" group opens NZXT Kraken and Corsair devices over HID. With an NZXT or Corsair screen, LHM and Phosphor were both talking to the same device. | **Fixed.** The group is turned off (`FP_LHM_CONTROLLERS=0`) when the picked brand or the connected screen is NZXT or Corsair. |
| S6 | Low | `sensors/builtin_windows.go` | Network throughput sums every adapter, so a Hyper-V or VPN virtual adapter bridged onto the physical one can double-count. | **Not changed.** Cosmetic; filtering adapters by name is fragile across languages. Documented. |
| — | Feature | `sensors/nvml_windows.go` (new) | GPU readings needed LHM (admin + driver). | **Added** an NVML provider: `nvml.dll` from the NVIDIA driver, loaded by absolute path, no admin, no kernel driver. Temperature, load, clocks, power, fan, VRAM. LHM overrides it when running. **AMD:** ADLX is a C++ interface SDK that can't be called from Go without cgo, so AMD GPU temperatures still come from LHM. Said plainly rather than faked. |

## 2. USB link and power lifecycle

**What was already right.** All USB I/O already runs on one dedicated goroutine (the link), separate from rendering; the render loop's `Submit` never blocks on USB. Every transfer has a timeout: WinUSB `PIPE_TRANSFER_TIMEOUT` (2 s), HID overlapped I/O with `WaitForSingleObject` + `CancelIoEx`, SCSI pass-through `TimeOutValue`. The 1.4.2–1.4.4 watchdog already rate-limits device restarts and reinstalls, waits instead of repairing when another program holds the device, and waits for a screen that dropped off USB by itself.

| # | Sev | File | Finding | Status |
|---|---|---|---|---|
| U1 | High | `cmd/phosphor/tray_windows.go` | No display-state handling. With the monitors off, Phosphor kept drawing and streaming at full rate. On **Modern Standby** PCs Windows sends no sleep message at all, only "display off", so the screen kept showing a frozen or live theme through standby. | **Fixed.** `RegisterPowerSettingNotification(GUID_CONSOLE_DISPLAY_STATE)`: display off → one black frame, rendering stops, video decoding stops; display on → normal. The black frame is repeated by the link's keepalive because Thermalright controllers fall back to their own logo without frames. Setting: "Turn the cooler screen black while the monitors are off" (default on). **Needs hardware** (TESTING #2, #3). |
| U2 | High | same | `PBT_APMSUSPEND` ignored: the screen sat on its last frame during S3 sleep. | **Fixed.** The handler blanks the screen synchronously (waits up to 1.2 s for the black frame to be written; Windows allows about 2 s) before returning. **Needs hardware** (TESTING #1). |
| U3 | Medium | same | Windows sends both `PBT_APMRESUMEAUTOMATIC` and `PBT_APMRESUMESUSPEND` after a user wake; each triggered a reconnect 2 s later, so every wake did two reconnects. | **Fixed.** Debounced to one per 10 s. |
| U4 | Medium | `panel/link.go`, `tray_windows.go` | No `WM_DEVICECHANGE` handling. After a replug, Phosphor found the screen only on its next 2–4 s poll; a removal was noticed only when the next write failed. | **Fixed.** `RegisterDeviceNotification(GUID_DEVINTERFACE_USB_DEVICE)` plus `DBT_DEVNODES_CHANGED`. Arrival → `Link.Nudge()` cuts the current wait short (it never ends a healthy session). Removal of the device being streamed → reconnect now. Tests: `TestNudgeEndsSearchWaitEarly`, `TestDeviceRemovedEndsMatchingSession`. |
| U5 | Medium | `panel/link.go` | When another program held the device (Windows "access denied"), Phosphor retried every 3 s forever. | **Fixed.** Exponential backoff 3 → 6 → 12 → 24 → 30 s, reset after a healthy session or a device event. Running RGB suites (SignalRGB, OpenRGB, iCUE, NZXT CAM, FanControl, ASUS LightingService) are named in the log and in Diagnostics. Still never restarts or reinstalls a device someone else holds. Test: `TestBusyBacksOffExponentially`. |
| U6 | Medium | `panel/hid_windows.go` | The `OVERLAPPED` passed to asynchronous `WriteFile`/`ReadFile` was a local variable. The kernel writes to it after the call returns, and Go may move a goroutine's stack in between, so a completion could land in stale memory (rare, silent corruption). | **Fixed.** One heap-allocated `OVERLAPPED` per direction per transport. Also: `CreateEvent` failures were ignored (now an error), and HID errors meaning "device gone" weren't tagged as such (now `ErrGone`, so the watchdog waits instead of escalating). |
| U7 | Low | `panel/winusb_windows.go` | WinUSB selective suspend was left to the driver's INF. | **Fixed.** `WinUsb_SetPowerPolicy(AUTO_SUSPEND, 0)` on open. Diagnostics also reports the power plan's USB selective suspend setting. |
| U8 | Low | `panel/hid_windows.go` | A new output-report buffer per HID write (thousands per frame on Corsair/NZXT). | **Fixed.** Reused per transport. |
| U9 | Low | `internal/app/app.go` | Locked session kept the full frame rate. | **Fixed.** 1 frame per second while locked (`WTSRegisterSessionNotification`); the theme stays visible. |

## 3. Frame pipeline

| # | Sev | File | Finding | Status |
|---|---|---|---|---|
| F1 | High | `app/app.go` `Run`, `render/*` | Every frame allocated a fresh canvas (0.9 MB at 480×480), a clone for rotation (0.9 MB), a rotation buffer (0.9 MB), a Vivid clone (0.9 MB), the encoded payload, and inside the renderer one path rasterizer per widget (each with a w×h coverage buffer), glow layers, blur buffers, gradient images and masks. Measured **0.3–3.4 MB of garbage per frame** depending on the theme; at 20–24 fps that is up to ~80 MB/s for the GC to clean, which is what makes memory saw-tooth and CPU spike. | **Fixed.** The render loop owns its canvas, rotation, Vivid, payload and JPEG buffers. The renderer has a per-frame arena (`render/arena.go`) that hands out scratch images, masks, blur buffers and rasterizers and takes them back at the start of the next frame; a theme asks for the same layers in the same order every frame, so after the first frame almost nothing is allocated. Measured **1–80 KB per frame** for every built-in theme (`TestSteadyStateAllocations` fails above 128 KB). This is the Go equivalent of the ArrayPool approach. |
| F2 | Medium | `render/media.go` | The ffmpeg reader allocated a new frame for every decoded video frame. | **Fixed.** Two buffers swapped under a lock; the renderer copies the latest into its own buffer. |
| F3 | Medium | `render/screen_windows.go` | Screen mirroring allocated a full desktop bitmap every frame (33 MB at 4K) and scaled it with Catmull-Rom. GDI objects were released correctly (checked). | **Fixed.** The capture buffer is reused, the scale uses bilinear, the capture size is bounded. |
| F4 | Medium | `panel/link.go` `Submit` | The link kept the caller's payload slice, so the render loop couldn't reuse its buffer. Identical frames (a static theme) were pushed to USB at the full refresh rate. | **Fixed.** `Submit` copies into link-owned buffers (the I/O goroutine copies again before writing, so neither side ever reads a buffer being written). A frame identical to the previous one isn't pushed early; the keepalive still repeats it at the driver's rate. Superseded and duplicate frames are counted for Diagnostics. Test: `TestSubmitCopiesAndSkipsDuplicates`. |
| F5 | Medium | `app/app.go` | A static theme was redrawn at the refresh rate (10 fps by default) although its content changes about once a second. | **Fixed.** A frame is skipped entirely when nothing can have changed: same theme, no new sensor snapshot, same second, no settings or theme change, nothing animating. A static theme now costs about one draw per second regardless of the refresh-rate setting. |
| F6 | Low | `app/app.go` | With no screen connected and the window closed, the loop still drew at full rate for nobody. | **Fixed.** 1 fps idle. The preview is only copied while the window is looking at it. |
| F7 | Low | `render/media.go` | Animated GIFs kept up to 600 frames at screen size (about 550 MB at 480×480). | **Fixed.** 192 MB budget: long GIFs keep every n-th frame (same speed, a bit choppier) instead of using unbounded memory. |
| F8 | Low | `panel/link.go` | The FPS window slices were re-sliced and re-grown, allocating periodically. | **Fixed.** Fixed-size ring. |
| F9 | High | `render/effects.go` `conicGrad` | The angle-table cache for ring gradients was keyed by the start angle. Anything that rotates (the boot animation, rings with `rotate`) built a new atan2 table every frame and cached it, up to 64 tables. After one boot animation about **37 MB** stayed resident (most of the app's live heap), and rotating rings paid the atan2 cost every frame. | **Fixed.** Tables are keyed by geometry only; the start angle is applied per frame with plain arithmetic. Live heap after the boot animation: 43 MB → 8 MB. |
| F10 | Medium | `render/fonts.go` | To list font names, every file in `C:\Windows\Fonts` was read completely into memory at start (often hundreds of MB passing through the heap, and a slow start). | **Fixed.** Only each font's name table is read. |
| F11 | Medium | `render/motion.go`, `app/app.go` | Sensor values glide to each new reading, and while they glide the loop runs at up to 24 fps. Readings change every second and a glide takes about a second to settle, so a sensor theme effectively always ran at 20–24 fps and the "Refresh rate (sensor themes)" setting (default 10) had little effect. | **Made optional, look unchanged by default.** New setting "Glide smoothly between sensor readings" (on by default). Off, values update once a second and an unchanging frame is skipped (F5), so a sensor theme costs about one draw per second. Changing the glide itself would change how every theme feels, so it is left to the user. |

Transitions (0.75 s on a theme change) and the boot animation still allocate while they play; that is deliberate, since they are short and rare.

## 4. Security, packaging and hygiene

| # | Sev | File | Finding | Status |
|---|---|---|---|---|
| X1 | High | `app/server.go` `importTheme` | Theme zip bomb: each entry was read up to 512 MB into RAM with no total cap, and the whole upload (up to 256 MB) was held in memory twice. A shared theme could exhaust memory. | **Fixed.** Limits: zip 256 MB, unpacked total 512 MB, one file 256 MB, `theme.json` 4 MB, 64 files. The upload spills to a temp file instead of RAM. Tests: `TestReadThemeZipLimits`. |
| X2 | High | `render/media.go` | Images were decoded without checking their declared size. A 100-byte PNG can declare 20000×20000 pixels and make the decoder allocate 1.6 GB. | **Fixed.** `image.DecodeConfig` first: at most 8192 px per side and 40 megapixels; GIF files at most 64 MB. Test: `TestOversizedImageRejected`. |
| X3 | High | `render/theme.go` | `theme.json` values were unbounded. The editor renders at the theme's own size, so `"width": 100000` would allocate 40 GB; 100,000 widgets would stall rendering. | **Fixed.** `theme.json` at most 4 MB; size at most 2048×2048; at most 256 widgets; sizes, glow, thickness, positions and counts clamped (NaN too). Test: `TestNormalizeClampsHostileThemes`. |
| X4 | Medium | `app/server.go` | Zip entries named after Windows devices (`CON.png`, `NUL.mp4`, `COM1.gif`) or ending in a dot or space were written as files. Path traversal was already blocked (only the base name was used). | **Fixed.** `safeZipName` drops device names, trailing dots/spaces, drive letters, NULs and reserved characters; traversal is still flattened. Test: `TestSafeZipName`, `TestReadThemeZip`. |
| X5 | Medium | `cmd/phosphor/tray_windows.go` | Ghost tray icons: the icon was deleted only when the window got `WM_CLOSE`. At sign-out (`WM_ENDSESSION`) the process can be killed before a posted message is handled, and a panic left the icon behind. | **Fixed.** The icon is deleted synchronously at session end, after the message loop exits, and by the long-lived goroutines before they crash. A process killed from Task Manager can't clean up (Windows limitation). |
| X6 | Medium | `app/server.go` | The local UI server checked the token (constant-time) and `Origin`, but not `Host`. | **Fixed.** Requests whose `Host` isn't `127.0.0.1:<port>`/`localhost:<port>` are refused (blocks DNS-rebinding against the static files), uploads are wrapped in `MaxBytesReader`, idle connections time out. |
| X7 | Low | `render/screen_windows.go` | Screen-capture rectangle from `theme.json` was unbounded. | **Fixed.** Bounded to 8192×8192. |
| X8 | Low | `cmd/phosphor/main_windows.go` | A second launch called the first instance's `/api/show` with no timeout and could hang forever if the first instance was wedged. | **Fixed.** 3 s timeout. |
| X9 | Low | `app/server.go` `upload` | A failed media upload left a partial file. | **Fixed.** Removed on error. |
| X10 | Info | `cmd/phosphor/platform_windows.go` | Start with Windows. | **Already right.** A Task Scheduler logon task with `RunLevel=HighestAvailable` and `InteractiveToken`: starts elevated at sign-in without a UAC prompt, no service, no registry Run key; removed cleanly by unticking the setting. Unchanged. |
| X11 | Info | whole repo | Telemetry. | **None.** (Since 1.6.0 there is also an optional weather feature, off by default: when the user turns it on, Phosphor sends the city name once and then coordinates every 15 minutes to Open-Meteo. Nothing else.) Phosphor makes network requests only when the user clicks "Download & set up sensors" (NuGet and the PawnIO GitHub release) or "Report my cooler" (opens a pre-filled GitHub page in the browser). No analytics, no update pings. The UI server listens on 127.0.0.1 only. `nvml.dll` is loaded by absolute path (no DLL search-order hijacking). |

## 5. Diagnostics (new)

A **Diagnostics** tab, refreshed every 3 s, with an **Export report** button that saves a text file (checks, numbers and the last 200 log lines, Windows user name removed). It reads local state only. Checks:

- Screen state and the last error
- Cooler software or RGB suites running that could hold the screen (TRCC, NZXT CAM, iCUE, SignalRGB, OpenRGB, FanControl, ASUS LightingService)
- USB drop-outs since start, frame write time (average, 95th percentile, worst over the last 256), failed writes, frames replaced before sending, identical frames skipped, access-denied waits
- USB selective suspend in the active power plan (AC and battery)
- Administrator rights, PawnIO driver installed, a WinRing0 driver installed by another program, LibreHardwareMonitor version and path
- Each sensor provider's status
- Render loop mode and target rate, draw+encode time, frame size; working set, Go heap, GC count and longest pause, open handles, goroutines

## 6. How it was measured, and what wasn't

- **Unit and integration tests** (`go test ./...`): link watchdog against a simulated screen (connect, keepalive, recovery, rate limits, busy backoff, nudge, removal, payload copy and de-duplication), theme import limits and names, renderer allocations per built-in theme, encoder buffer reuse, image size limits, theme clamping, hub panic recovery, and the real render loop blanking on "monitors off" (black JPEG, drawing stopped, keepalive still running) and resuming. The link, app and sensor packages pass under the race detector, including the render loop with the UI calls running against it.
- **Soak on the development harness** (`cmd/phosphor`, non-Windows build: the full app against the simulated screen and simulated sensors, `-soak` flag). Same machine, same 120 s, before (v1.4.4) and after this change:

| Run (120 s each) | Peak RSS | Peak Go heap | Allocated | GCs per minute | Longest GC pause | CPU (share of one core) |
|---|---|---|---|---|---|---|
| Dual Rings, v1.4.4 | 99.4 MB | 75.1 MB | 91.7 MB/s | 141 | 1.46 ms | 24.3% |
| Dual Rings, this branch | **25.3 MB** | **9.7 MB** | **0.5 MB/s** | **6.5** | 1.75 ms | **10.2%** |
| Dual Rings, this branch, gliding off | 25.2 MB | 11.2 MB | 0.4 MB/s | 5.0 | 0.36 ms | **2.4%** |
| Dual Rings, this branch, monitor off/on every 20 s | 27.1 MB | 13.0 MB | 0.3 MB/s | 2.5 | 0.37 ms | 3.5% |
| Reactor Core (animated, glow-heavy), v1.4.4 | 70.3 MB | 54.8 MB | 199.8 MB/s | 467 | 3.99 ms | 81.4% |
| Reactor Core, this branch | **42.9 MB** | **28.6 MB** | **2.6 MB/s** | **11** | **0.28 ms** | 78.4% |

Machine: 2 vCPU Intel Xeon at 2.1 GHz, Linux. "Share of one core" is how Linux counts; Task Manager divides by the number of logical CPUs, so on an 8-thread desktop divide by 8 (and a desktop core is faster than this one). RSS here is the Phosphor process only, like Phosphor.exe in Task Manager.

What the numbers say: garbage per second is down 98–99% and collections 20–40×, so memory is flat instead of saw-toothing, and the process sits around 25 MB on a sensor theme. CPU on Dual Rings fell by more than half (mostly F9: rotating rings no longer rebuild their angle tables). Reactor Core's CPU barely moved, because its cost is the drawing itself (several blurred glow layers per frame at 20 fps), not memory.

- **Not measurable here:** anything that needs Windows and a cooler (power events, Modern Standby, device notifications, HID on real devices, the 24-hour run, Task Manager CPU on a desktop CPU). Those are in [TESTING.md](TESTING.md). The code paths compile and pass `go vet` for Windows; they have not run on hardware yet.
- **About the targets in the brief (under 35 MB, under 1% CPU):** Memory: the Phosphor process measured 25 MB on a sensor theme and 43 MB on the heaviest animated theme. Two things can't be counted inside that budget: the LibreHardwareMonitor sidecar is a separate `powershell.exe` hosting .NET, roughly 60–100 MB on its own (that's what keeps a crash in the sensor library out of Phosphor), and the WebView2 window processes exist only while the window is open. CPU: a sensor theme with gliding off measured 2.4% of one slow core, which is well under 1% of a desktop CPU in Task Manager terms; with gliding on (the default look) it is about 10% of that core. Animated glow themes are real drawing work (Reactor Core: about 35 ms per frame on this core, ~78% of it at 20 fps) and won't be under 1%; the refresh-rate settings are the lever there. **Needs hardware** to confirm in Task Manager (TESTING #12).
- **C#-specific asks** in the brief (ArrayPool, GDI/Direct2D/SkiaSharp) don't apply literally: Phosphor is Go with a pure-Go renderer. The arena and reused buffers are the equivalent of pooling; GDI is used only for screen capture, and every GDI object is released per call.

## 7. Second audit (1.6.1): administrator rights and input from outside

A second full pass, aimed at the place a program that runs elevated is most exposed: everything it touches that a program *without* elevation can influence. Phosphor runs as administrator (it needs that for the sensors and for USB repair), so any program the user runs, with ordinary rights, can try to steer it through the files, folders, environment, network answers and devices it reads. Every file in the repository was read; parsers of outside input were fuzzed (below).

| ID | Sev | Where | Finding | Fix |
|---|---|---|---|---|
| S1 | High | `internal/app`, `internal/logx`, `cmd/phosphor` | Settings, themes, logs, the crash log, uploads, imports, theme copies, deletes and renames, the FrostPanel migration and the theme export were all done with administrator rights in `%APPDATA%\Phosphor` and `%TEMP%`, folders any program the user runs can change. Such a program can swap a folder for a junction or a file for a link, and Phosphor would then write, append to, empty, rename, delete or read a file of its choosing anywhere on the PC (a classic local privilege escalation). | All of that now runs through `lowpriv.AsUser`, which does the file work on a thread wearing the user's own token (the same restricted, medium-integrity token ffmpeg and the browser already run with). A link then gets nothing the planting program couldn't do itself. Phosphor's own files (`%ProgramData%\Phosphor`) are still handled with admin rights. If the token can't be built, the file work isn't done rather than done elevated. Tested on Windows in CI: inside `AsUser` an administrators-only folder is closed, new files belong to the user, nested calls keep the token, and rights come back afterwards, after a panic too. |
| S2 | High | `cmd/phosphor/sensorsetup_windows.go` | The PawnIO installer downloaded from GitHub was run as administrator on the strength of HTTPS and the host allow-list alone. | It now runs only if Windows trusts its Authenticode signature and the certificate that made the signature (the one the signature names, not any certificate carried in the file) is namazso's. Otherwise setup stops and says to install PawnIO from pawnio.eu. |
| S3 | Medium | `internal/secdir` | Programs Phosphor starts elevated (PowerShell, schtasks, pnputil, the PawnIO installer) inherited `PATH`, `windir`, `SystemRoot`, `ComSpec` and `TEMP` from `HKCU\Environment`, which any program can edit: a DLL looked up along `PATH`, or one an installer unpacks to `%TEMP%`, could be swapped in and run as administrator. pnputil got the whole environment unfiltered. | `CleanEnv` sets `PATH` to the Windows folders only, points `windir`, `SystemRoot` and `ComSpec` at Windows itself and `TEMP`/`TMP` at the protected folder, and pnputil gets it too. |
| S4 | Medium | `internal/secdir.Trusted` | Anything under Program Files counted as safe to load elevated (the sensor library, `pwsh.exe`, `nvml.dll`), but some programs open their own folder in Program Files to every user. | A file there must also be closed to the user: the file, the DLLs next to it, its folder, and every folder on the way to it are checked by asking, with the user's token, for each right that would let them change it. |
| S5 | Medium | `internal/app/server.go` | A theme zip could carry a file named like a device (`NUL .mp4`, `COM¹.png`): the zip filter missed what the renderer's own name check catches, and the import would write to the device. Theme names had no device check at all (`CON`, `COM1`). Found by fuzzing. | Zip names go through the renderer's check too; theme names can't be device names. |
| S6 | Low | `cmd/phosphor`, `internal/app` | When the window can't open, the browser fallback opened an address with the token in it, so the browser's history kept it for any program to read. | The browser gets a one-time code (valid for a minute, spent on first use, only from the page's own origin), which the page trades for the token. |
| S7 | Low | `cmd/phosphor/sensorsetup_windows.go`, `internal/lhmget` | Redirects were checked only after being followed; the installer download had no size limit; a package's DLLs had a per-file limit but none in total. | Redirects off the allow-list are refused before they are followed; the installer is capped at 64 MB, a package at 128 MB and its unpacked DLLs at 512 MB. |
| S8 | Low | `cmd/phosphor` | "Close conflicting apps" and the FrostPanel migration closed matching programs in every logon session, including another signed-in user's. | Only programs in Phosphor's own session are closed. |
| S9 | Low | `internal/render/fonts.go` | Fonts were read whole, with admin rights, from the user's own fonts folder. | Read with the user's rights and capped at 128 MB. |
| S10 | Low | `internal/app/config.go` | A long weather place could be cut in the middle of a letter, leaving invalid text in the settings. Found by fuzzing. | Cut at a character boundary. |
| S11 | Medium | `.github/workflows/build.yml` | The Windows-only code (the protected folder, dropping rights, the USB transports) was never tested: CI ran on Linux only. The single job that built and tested also held write access to publish releases. | A Windows job runs the whole test suite on an elevated runner. Build and test run read-only; publishing is a separate job that runs no build code, needs the Windows tests to pass, and checks the files against their checksums first. Checkouts no longer keep the token. The link, app and sensor packages run under the race detector in CI (the renderer passes it too, but takes 8 minutes there, so it is run by hand). |

### Fuzzing

New fuzz targets, each run for minutes here and kept as regression tests (their seeds run with every `go test`):

| Target | Input | Result |
|---|---|---|
| `panel.FuzzHandshake` | made-up replies to every driver's handshake (bulk, HID, feature reports, SCSI) | 350,000+ runs, no panic, no absurd screen size |
| `render.FuzzThemeRender` | any `theme.json`, drawn at random sizes | 280,000+ runs, no panic |
| `app.FuzzThemeZip`, `app.FuzzSafeZipName` | theme zips and the names in them | found S5 |
| `app.FuzzConfig` | any `config.json` | found S10 |
| `lhmget.FuzzPackage`, `lhmget.FuzzVersion` | NuGet packages and version ranges | no panic; nothing written outside the target folder |
| `sensors.FuzzLHMRows` | anything the sensor helper prints | no panic |

### Checked and fine

The local UI server (loopback only, Host check, per-run token compared in constant time, Origin check on changes, POST-only actions, strict content policy, every value the page shows from a theme or the server escaped); the protected folder's permissions check; DLL loading only from System32; ffmpeg, Explorer and the browser started with the user's token; the NuGet unpacker (flat names only, no drive or stream names, link checks before the swap); the sensor script written to the protected folder; image, GIF and theme size limits; the USB repair touching only the screen's own device; the Aura controller's packet sizes; logs on one line each.

### What is left

- **Packages aren't pinned.** The sensor library (LibreHardwareMonitorLib and its dependencies) comes from NuGet over HTTPS from an allow-listed host and lands in the protected folder, but its hashes aren't pinned, so a compromised NuGet package would be trusted. Pinning means a Phosphor release for every library update; it is the next step if that trade is wanted.
- **The window's own browser profile** (WebView2) lives in `%APPDATA%\Phosphor\webview`, a folder the user can change. Phosphor never puts the token in an address there, and the token gives no administrator abilities on its own after this audit, but the profile is outside Phosphor's control.
- **Needs Windows to confirm beyond CI:** the `AsUser` paths against a real install (settings, themes, import/export, logs, migration from FrostPanel) and the PawnIO signature check against the real installer. Steps are in [TESTING.md](TESTING.md) (#14).
