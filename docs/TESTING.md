# Phosphor v1.0 verification matrix

What to run on real hardware before calling a build 1.0. Each test says how to trigger it, what the log (Activity log tab, or `%APPDATA%\Phosphor\logs\phosphor.log`) and the Diagnostics tab should show, and what counts as a pass.

The automated tests (`go test ./...`) cover the link watchdog, frame hand-off, theme import and the renderer's allocations against a simulated screen. Everything below needs Windows and a cooler, because it exercises Windows power, USB and session events that the simulator can't produce.

**Before you start:** turn on Settings > Detailed logging, open the Diagnostics tab once, and click **Export report** to keep a baseline.

## 1. Sleep and wake (S3)

| | |
|---|---|
| **Do** | Start > Power > Sleep. Wait 30 s. Wake the PC. Repeat 5 times. |
| **Expect** | Within about 1 s of choosing Sleep, the cooler screen goes black before the PC sleeps. Log: `system is going to sleep; blanking the screen`. After waking: `system resumed from sleep; reconnecting the panel`, then **one** `panel: connected ...` within about 5 s, and the theme is back. |
| **Pass** | 5 of 5 wakes come back by themselves, with no `reinstalling device` or `restarting device node` lines and no Repair click. Diagnostics "USB drop-outs" may count one per wake on boards that cut USB power in sleep; that is fine. |

## 2. Modern Standby (S0 low power idle)

Only on PCs where `powercfg /a` lists "Standby (S0 Low Power Idle)".

| | |
|---|---|
| **Do** | Press the power button (or close the lid) to enter standby. Wait 2 minutes. Wake. |
| **Expect** | Windows sends no sleep message in Modern Standby, only "display off". Log: `display off: blanking the cooler screen`. The screen goes black and stays black (the black frame keeps being re-sent, so Thermalright screens don't fall back to their logo). On wake: `display on: resuming`, theme back within 1 s, usually without a reconnect. |
| **Pass** | Black during standby, theme back on wake, no repairs. |

## 3. Monitors turn off (no sleep)

| | |
|---|---|
| **Do** | Settings > System > Power > "Turn my screen off after" = 1 minute. Leave the PC alone for 2 minutes, then move the mouse. |
| **Expect** | After the monitors go dark the cooler screen goes black; Diagnostics "Render loop" shows `screen off (monitors asleep)` and the draw counters stop rising. Moving the mouse brings the theme back within 1 s. |
| **Pass** | Black while the monitors are off, Phosphor.exe CPU in Task Manager near 0% during that time, theme back immediately. With the Reliability setting "Turn the cooler screen black while the monitors are off" unticked, the theme keeps running instead. |

## 4. Lock screen

| | |
|---|---|
| **Do** | Win+L, wait 1 minute, unlock. |
| **Expect** | The theme stays visible while locked but updates once per second (Diagnostics mode `locked (1 fps)` if you check it right after unlocking, or in the exported log with Detailed logging on: `session locked` / `session unlocked`). |
| **Pass** | No black screen, no reconnect, normal rate after unlocking. |

## 5. USB unplug / replug

The cooler's cable is on an internal header, so simulate the replug from an admin terminal. Find the instance id in Diagnostics or the log (`USB\VID_87AD&PID_70DB\...`).

| | |
|---|---|
| **Do** | `pnputil /restart-device "USB\VID_87AD&PID_70DB\<id>"` (or Device Manager > the screen > Disable, then Enable). Repeat 5 times. |
| **Expect** | Log: `panel: Windows reports the screen was removed`, then `panel: connected ...` within about 2 s of the device coming back (the arrival notification wakes the search instead of waiting for the next poll). |
| **Pass** | 5 of 5 reconnect by themselves within 3 s of re-enable, no reinstall. |

## 6. RGB software holding the screen

| | |
|---|---|
| **Do** | Start SignalRGB (or OpenRGB) with the cooler's device enabled, so it opens it. Then quit it after 2 minutes. |
| **Expect** | If it takes the device exclusively, log: `panel: another program (maybe SignalRgb) is using the screen; waiting instead of repairing the device`. The retry gap grows: 3, 6, 12, 24, 30, 30 s (`Access denied` count in Diagnostics rises slowly, not every 3 s). Diagnostics "Other programs" names it. After quitting it, Phosphor reconnects at the next retry (at most 30 s), or immediately with tray > Reconnect panel. |
| **Pass** | No `restarting device node` or `reinstalling device` while the other program runs; reconnect after it quits. If SignalRGB doesn't open the device exclusively, both run and nothing is logged; that's also a pass. |

## 7. TRCC conflict

| | |
|---|---|
| **Do** | With Settings > Reliability > "Close TRCC automatically" on, start TRCC. Then turn the setting off and start TRCC again. |
| **Expect** | On: `TRCC.exe started; closing it ...` within 3 s and the screen keeps streaming. Off: a banner asks you to close TRCC; Diagnostics "Other programs" is red; no repairs happen while it runs. |
| **Pass** | As described; never a reinstall while TRCC runs. |

## 8. USB selective suspend

| | |
|---|---|
| **Do** | Control Panel > Power Options > Change plan settings > Change advanced power settings > USB settings > USB selective suspend setting = Enabled. Restart Phosphor. Leave it 30 minutes on a theme. |
| **Expect** | Diagnostics "USB selective suspend" is yellow with instructions. The screen keeps streaming (Phosphor turns selective suspend off for its own WinUSB handle). |
| **Pass** | No drop-outs in 30 minutes. |

## 9. Sensors and drivers

| Check | Expect |
|---|---|
| Run Phosphor without admin (not from the logon task) | Diagnostics "Administrator" yellow; GPU temperature still shows on NVIDIA cards (NVML), CPU temperature doesn't. |
| Put an old LibreHardwareMonitor (0.9.4 or earlier) in Settings > LibreHardwareMonitor folder | Sensors status says it is older than 0.9.5 and uses WinRing0, and it is not loaded. Phosphor's own copy (from "Download & set up sensors") is used instead if present. |
| A program that installs WinRing0 is present (an old LibreHardwareMonitor or OpenHardwareMonitor, some fan and RGB tools) | Diagnostics "WinRing0 driver" yellow, naming the service. Phosphor still doesn't load it. |
| PawnIO not installed | Diagnostics "PawnIO driver" yellow; "Download & set up sensors" fixes it. |
| NZXT or Corsair screen connected, LHM running | LHM's controller group is off (log line with Detailed logging; no Kraken/Commander sensors from LHM), so LHM doesn't talk to the screen's HID interface at the same time as Phosphor. |

## 10. Hostile theme files

Import each of these with Theme gallery > Import (sample files can be generated with the snippets in `internal/app/import_test.go` and `internal/render/alloc_test.go`):

| File | Expect |
|---|---|
| Zip with `../../evil.png` and `C:\Windows\evil.png` entries | Unpacked as `evil.png` inside the theme folder only. |
| Zip with `CON.png`, `nul.mp4`, `com1.gif` | Those entries are skipped. |
| Zip whose `theme.json` unpacks to 5 MB, or whose files unpack to more than 512 MB | Rejected with a size message; memory doesn't spike (check Task Manager). |
| PNG that declares 20000x20000 pixels | Background shows the media error "image is 20000x20000; the limit is 8192x8192"; no memory spike. |
| `theme.json` with `"width": 100000` or 10,000 widgets | Loads clamped (2048 px, 256 widgets); the editor opens normally. |

**Pass:** Phosphor never crashes or balloons in memory, and nothing is written outside `%APPDATA%\Phosphor\themes\<theme>`.

## 11. Tray icon and exit

| Do | Expect |
|---|---|
| Tray > Exit | Icon disappears immediately; `exiting` in the log; no Phosphor.exe left in Task Manager after 2 s. |
| Sign out (or restart Windows) with Phosphor running | Next sign-in: exactly one Phosphor icon (from the logon task), no dead one. |
| Restart Explorer (Task Manager > Windows Explorer > Restart) | The icon comes back by itself. |
| Dev build only: `phosphor -crash 10s` (non-Windows harness) or a deliberate panic | `crash.log` written, the "closed unexpectedly" banner on next start. On Windows a crash in the render loop, link or sensors removes the tray icon before exiting. |

A process killed from Task Manager can't clean up its icon (Windows removes it when the mouse passes over it); that's a Windows limitation.

## 12. 24-hour soak

Run twice: once on a static sensor theme (Dual Rings) and once on an animated one (Reactor Core or a video background).

| | |
|---|---|
| **Do** | Start Phosphor, close its window, leave the PC awake (monitors may turn off) for 24 h. Export Diagnostics at 10 minutes, 1 hour and 24 hours. |
| **Watch** | In the exports: Open handles, Memory (working set / Go heap), Garbage collections, Frame writes, USB drop-outs. In Task Manager: Phosphor.exe CPU and memory (the PowerShell sidecar for LHM and the WebView2 processes are separate and not counted). |
| **Pass** | Handles within ±5% between the 1 h and 24 h exports (no handle leak). Go heap under 15 MB and not growing. Phosphor.exe working set under 35 MB and not growing after the first hour. Longest GC pause under 5 ms. Failed writes 0, or each one followed by a recovery in the log. Static theme: Phosphor.exe CPU under 1% (Task Manager, which is a share of all cores). Animated themes cost more; record the number. |

## 13. Weather (1.6+)

| | |
|---|---|
| **Do** | Pick a Daily theme. Settings > Weather: tick it, type your city, Save. Then untick it and Save. |
| **Expect** | Within a few seconds the status says "✓ City, Country". The weather widget shows the right temperature and icon (check against a weather site; °F if that setting is on). Turned off: the widget dims to "Weather is off" and no more requests are made (Resource Monitor > Network shows no Phosphor connections to open-meteo.com). A misspelled city shows "can't find …". |
| **Pass** | Correct weather when on; no network traffic when off. |

## 14. Settings with the user's rights (1.6.1+)

| | |
|---|---|
| **Do** | Update an existing install. Change a setting, save a theme, rename, copy, delete, import and export a theme, upload an image. Open the log folder. Then, in `%APPDATA%\Phosphor\themes`, right-click a theme folder > Properties > Security > Advanced. Finally run "Download & set up sensors" on a PC without PawnIO. |
| **Expect** | Everything works as before. New theme folders are owned by your account, not by Administrators. Sensor setup says in the Activity log "PawnIO installer … is signed by …" and opens the installer. |
| **Pass** | No errors, owner is your account, the installer runs. |

## Recording results

Copy this table into the release notes for the build under test:

| # | Test | Result | Notes |
|---|---|---|---|
| 1 | Sleep/wake ×5 | | |
| 2 | Modern Standby | | |
| 3 | Monitors off | | |
| 4 | Lock screen | | |
| 5 | USB replug ×5 | | |
| 6 | RGB software | | |
| 7 | TRCC | | |
| 8 | Selective suspend | | |
| 9 | Sensors/drivers | | |
| 10 | Hostile themes | | |
| 11 | Tray/exit | | |
| 12 | 24 h soak (static / animated) | | |
| 13 | Weather on/off | | |
