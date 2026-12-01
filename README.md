<div align="center">

<img src="build/icon.png" width="96" alt="Phosphor icon">

# Phosphor

**An open-source replacement for Thermalright's TRCC that keeps your cooler's LCD screen working.**

Self-healing USB connection · live hardware sensors · animated themes with neon glow · a drag-and-drop theme editor

<img src="docs/media/showreel.gif" width="360" alt="Phosphor running on a 480×480 cooler screen: boot animation, Reactor Core, Hyperdrive, digital rain, Spectrum and Vaporwave themes with glitch and wipe transitions">

[**⬇ Download the latest release**](https://github.com/Expos-AI/phosphor/releases/latest) · [Watch the showreel (MP4)](docs/media/showreel.mp4)

</div>

> [!NOTE]
> Phosphor is an unofficial community project. It is **not affiliated with or endorsed by Thermalright**.
> It is currently in **beta** and has been tested on one cooler model (see [Supported devices](#supported-devices)).

---

## Why

Thermalright's TRCC has a habit of **losing its connection to the screen and leaving it stuck on the THERMALRIGHT logo**,
sometimes for days. The usual fix is a trip to Device Manager to uninstall the device and scan for hardware changes.
Phosphor was built to handle that automatically, and to be a lot nicer to use while it's at it.

## Highlights

### 🛡️ A connection that repairs itself
The panel goes back to its logo about 2–3 seconds after frames stop arriving. Phosphor keeps sending frames and watches the connection:

| Problem | What Phosphor does |
|---|---|
| Panel not plugged in yet, or still starting up | Checks every 2 seconds and connects as soon as it appears |
| A frame fails to send | Resets the USB pipe and retries |
| Frames keep failing | Reopens the device and starts a new connection |
| The panel's controller is stuck | **Restarts the USB device**, and if Windows refuses, **uninstalls it and scans for hardware changes** |
| Device Manager shows a driver error after a cold boot | Spots it (even though the panel has vanished from the normal device list) and repairs it |
| The panel quietly stops answering | A health check every 5 minutes catches it |
| PC wakes from sleep | Reconnects right away |
| TRCC is still running | Shows a one-click **Close it** button |

Everything is recorded in an in-app activity log, so you can always see what happened and why.

### 🌈 Themes worth looking at

<img src="docs/media/showcase.png" alt="Reactor Core, Hyperdrive, Matrix digital rain and Cyber Red rain themes">

18 built-in themes in six families:
- **Showcase:** *Reactor Core* (rotating shield rings; the core pulses red when the CPU runs hot) and *Hyperdrive* (a warp starfield that speeds up with GPU load).
- **Matrix and Cyber Red Rain:** falling code that speeds up with CPU load.
- **Cyber Red:** segmented heat gauges, HUD corner brackets, red/cyan glitch text and scanlines.
- **Spectrum:** dark, techy RGB gradients that flow around the gauges to match RGB fans.
- **Vaporwave:** a striped synthwave sun, a scrolling neon grid floor and neon-outline clocks.
- **Classic:** five clean everyday layouts.

<img src="docs/media/themes.png" alt="Cyber Red, Spectrum and Vaporwave themes">

### ✨ Effects and polish
- **Vivid boost** brightens mid-tones and enriches colour, so the fixed-brightness panel looks brighter.
- A **boot animation** plays when the panel connects.
- **Theme transitions:** glitch, fade, slide or wipe.
- Gauges and numbers **glide** to new values instead of jumping.
- **Alerts pulse** like a heartbeat when a value crosses its warning level.
- A **theme carousel** and **night-time dimming**.

### 🎨 A real theme editor

<img src="docs/media/app-editor.png" alt="The theme editor">

Drag widgets around a live preview and set every property on the right.

**Widgets:** sensor values, ring/bar gauges, history graphs, clocks, text, images, rectangles, HUD brackets, a synthwave sun, a neon grid floor, scanlines, digital rain, a warp starfield and spinning rings.

**Effects:** flowing gradients, neon glow, glitch-split text and segmented gauges.

**Backgrounds:** a colour, a gradient, an image, an animated GIF, a video, or a mirrored region of your desktop.

**Fonts:** eight display fonts are bundled, and any installed Windows font works too.

Themes export and import as `.zip` files.

### 📊 Every reading cooler screens usually show
- **CPU:** temperature (package and CCDs), usage, clock, power and voltage.
- **GPU:** temperature, hot spot, usage, core and memory clocks, VRAM, power and fan.
- **Memory:** usage, speed and temperature.
- **Storage:** temperature, activity, throughput and space used.
- **Network:** upload and download speeds, plus totals.
- **Fans:** CPU fan, **AIO pump** and case fans.
- **Other:** motherboard and coolant temperatures, plus the time and date.

The friendly keys pick the right sensor for you; for example, `gpu.temp` prefers your graphics card over the CPU's integrated graphics.

<img src="docs/media/app-display.png" alt="The Display page">

## Install

1. **Quit TRCC** from its tray icon and turn off its autostart. Only one program can drive the panel at a time.
2. Download `Phosphor-windows-x64.zip` from [**Releases**](https://github.com/Expos-AI/phosphor/releases/latest) and unzip it anywhere.
3. Run `Phosphor.exe`. It asks for administrator rights, which it needs to repair the USB device and read CPU temperatures (TRCC needs them too).
   - The exe isn't code-signed yet, so Windows SmartScreen may warn you. Click **More info → Run anyway**.
     Every release is built from this repository by GitHub Actions and comes with SHA-256 checksums.
4. Click **Set up automatically** in the yellow banner. This is a one-time download of the open-source
   [LibreHardwareMonitor](https://github.com/LibreHardwareMonitor/LibreHardwareMonitor) library from NuGet and its signed
   [PawnIO](https://github.com/namazso/PawnIO.Setup) driver. It's the only time Phosphor goes online.
5. Turn on **Settings → Start with Windows**. This creates a logon task with no UAC prompt, so Phosphor is running
   (and repairing the panel if needed) before you look at the screen.

**Upgrading from FrostPanel** (the old name)? Just run Phosphor.exe. It closes the old app and brings your settings, themes, sensor setup and autostart across.

Closing the window keeps Phosphor running in the tray. Use the tray icon's **Exit** to quit.

## Supported devices

Phosphor drives the Thermalright **bulk-USB LCD panels**, USB ID **`87AD:70DB`**, which Device Manager shows as **USBDISPLAY**.

| Cooler | Panel | Status |
|---|---|---|
| Frozen Warframe 360 Ultra ARGB | 480×480, PM 6 | ✅ Tested |
| GrandVision 360, Mjolnir Vision 360, Wonder Vision Pro 360, and others on `87AD:70DB` | various | 🟡 Should work, untested ([please report](../../issues/new?template=device_report.yml)) |
| Coolers on `0416:5302` / `0402:3922` / other IDs (HID or SCSI panels) | — | ❌ Not supported yet |

To check yours, open Device Manager, find **USBDISPLAY**, then go to Properties → Details → Hardware Ids.

## Troubleshooting

- **The Display page shows exactly what Phosphor sees:** *Looking for the panel*, *Connecting*, *Streaming* or *Recovering*,
  plus the last error and how many times it auto-recovered.
- **"Unknown USB Device (Port Reset Failed)" / Code 43** means the screen's controller has locked up below where any software can reach.
  Shut down, switch the PSU off for 30 seconds, and boot. If it keeps happening, reseat the cooler's internal USB 2.0 header cable.
- **Upside-down or sideways image:** change **Orientation** on the Display page.
- **Asking for help:** attach `%APPDATA%\Phosphor\logs\phosphor.log` to an [issue](../../issues/new/choose).
  It contains your Windows username in file paths; edit that out if you like.

## Privacy and safety

- **No telemetry, and no network access** except the sensor download, which only happens when you click it
  (HTTPS, nuget.org and github.com only, with the host checked).
- The UI is served on `127.0.0.1` only, behind a random per-run token.
- **No drivers installed by Phosphor.** The panel already uses Microsoft's built-in WinUSB driver.
  (The optional PawnIO driver for CPU temperatures has its own installer, which you approve.)
- It's a single executable. Settings and themes live in `%APPDATA%\Phosphor\`.

## Building from source

Phosphor is written in Go with no C compiler needed. All dependencies are vendored.

```sh
# Windows exe (from any OS)
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -mod=vendor -trimpath -ldflags "-s -w -H windowsgui" -o Phosphor.exe ./cmd/phosphor

# Development harness (Linux/macOS): simulated panel and sensors, UI at http://127.0.0.1:8790
go run -mod=vendor ./cmd/phosphor

# Tests
go test -mod=vendor ./...
```

How the code is organised:
- `internal/panel`: the USB protocol, the WinUSB transport and the self-healing connection.
- `internal/render`: the renderer, effects and themes.
- `internal/sensors`: Windows performance counters and the LibreHardwareMonitor helper process.
- `internal/lhmget`: the NuGet installer.
- `internal/app`: the app core, local HTTP API and web UI.
- `cmd/phosphor`: the tray icon, WebView2 window and Windows integration.

## Credits

- The panel protocol (handshake, frame header, resolution table and the FW360 Ultra's 180° mount) was learned from
  [**thermalright-trcc-linux**](https://github.com/Lexonight1/thermalright-trcc-linux) by Lexonight1. No code was copied from it.
- Sensors: [LibreHardwareMonitor](https://github.com/LibreHardwareMonitor/LibreHardwareMonitor) (MPL-2.0), downloaded at runtime and not bundled.
- Fonts: Orbitron, Rajdhani, Share Tech Mono, Audiowide, Monoton and VT323 (SIL OFL 1.1), plus the Go fonts (BSD).
- Libraries: golang.org/x/image, x/sys and x/text (BSD-3-Clause), and jchv/go-webview2 and go-winloader (MIT).

## License

[MIT](LICENSE). Third-party notices are in [THIRD-PARTY-NOTICES.txt](THIRD-PARTY-NOTICES.txt).
