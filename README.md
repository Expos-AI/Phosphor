<p align="center">
  <img src="docs/media/banner.jpg" alt="Phosphor: your cooler screen, zero bloat. Thermalright, NZXT and Corsair.">
</p>

<p align="center">
  <a href="https://github.com/Expos-AI/phosphor/releases/latest"><img src="https://img.shields.io/github/v/release/Expos-AI/phosphor?include_prereleases&label=download&style=for-the-badge&color=ff7a00" alt="Download"></a>
  <img src="https://img.shields.io/badge/works%20with-Thermalright%20%C2%B7%20NZXT%20%C2%B7%20Corsair-39ff9c?style=for-the-badge" alt="Works with Thermalright, NZXT and Corsair">
  <img src="https://img.shields.io/badge/license-MIT-ff2a6d?style=for-the-badge" alt="MIT license">
</p>

**Phosphor runs the screen on your AIO cooler without the brand's own app.** Thermalright, NZXT Kraken or Corsair iCUE LCD: one small, free program shows your temps with themes that actually look good, and then gets out of your way.

- **Light, no BS.** One 11 MB .exe. Phosphor itself uses around 25–40 MB of RAM; Task Manager also counts the sensor helper (a separate PowerShell process) and, while it's open, the window. No installer, no account, no telemetry, no ads, no updater running in the background. It sits in the tray and only goes online when you ask it to: the one-time sensor download, and the weather if you turn it on.
- **Three big brands, one app.** Thermalright (all five of its screen types), NZXT Kraken (Z53/Z63/Z73, 2023, Elite, 2024) and Corsair iCUE LCD. Pick your cooler the first time you open it.
- **Fits your screen.** Square, round or a long bar: every theme adapts, so nothing gets cut off by a round Kraken or stretched across a Trofeo Vision.
- **Never stuck on the logo.** If your Thermalright screen drops back to the logo, Phosphor repairs the connection itself. No more Device Manager. [How it works](#the-thermalright-stuck-screen-fix)
- **Sleeps when your PC does.** The cooler screen goes black when your monitors turn off or the PC sleeps (Modern Standby too) and comes straight back when you wake it.
- **Looks incredible.** 25 themes, from neon and animated to clean desk displays with a calendar and the weather. Smooth gauges, glitch transitions and a drag-and-drop theme editor.

<sub>Not affiliated with Thermalright, NZXT or Corsair. Beta: tested on my own Thermalright FW360 Ultra; the other coolers follow protocols documented by other open-source projects and are untested so far. [Tell me how yours goes](../../issues/new?template=device_report.yml).</sub>

<p align="center">
  <img src="docs/media/showreel.gif" width="320" alt="Phosphor's themes on a 480x480 cooler screen">
  <br><sub>Real output at 480x480. <a href="docs/media/showreel.mp4">Watch as video</a></sub>
</p>

<img src="docs/media/shapes.jpg" alt="Themes on round NZXT and Corsair screens and on long Thermalright bar screens">

## The Thermalright stuck-screen fix

<img src="docs/media/fix.jpg" alt="Before: Device Manager, uninstall, rescan, restart TRCC, every time. With Phosphor: it resets, reconnects, restarts or reinstalls the USB device on its own and the screen comes back.">

Thermalright screens fall back to the logo 2 to 3 seconds after they stop getting frames, and TRCC often can't get them back. Phosphor keeps feeding the screen, watches every frame, and works its way up the list above until it's back. Each step is logged on the Activity page, so you can see exactly what happened.

It's careful about it, too. Repairs are spaced out and capped so a struggling controller doesn't get hammered. If TRCC, SignalRGB or another program is holding the screen, Phosphor waits for it instead of "repairing" a device that isn't broken. If the screen drops off USB by itself, Phosphor waits for it to come back. And it hears about USB devices arriving, so after a replug or a wake the screen is back in a second or two.

## Why I made this

My FW360 Ultra screen kept dropping back to the logo and TRCC would lose it, sometimes for days. I got sick of the Device Manager routine, so I wrote an app that does it for me and doesn't fall over. Then I made it look good, and then I made it work with NZXT and Corsair too, because plenty of people don't want CAM or iCUE running just for a screen.

## Themes, sensors and the editor

**Themes that actually look good.** 25 built in: a reactor core that pulses red when the CPU runs hot, a warp starfield that speeds up with GPU load, Matrix-style digital rain that speeds up with CPU load, plus Cyber Red, RGB Spectrum (to match your fans) and Vaporwave sets.

<img src="docs/media/showcase.png" alt="Reactor Core, Hyperdrive and digital rain themes">

<img src="docs/media/themes.png" alt="Cyber Red, Spectrum and Vaporwave themes">

<img src="docs/media/daily.jpg" alt="Daily themes: clock, weather, calendar and temps, on square and wide screens">

Smooth gauges, warning values that pulse, glitch/fade/slide/wipe transitions, a boot animation, a theme carousel, night dimming, and a Vivid setting that makes the panel look brighter.

**Every reading cooler screens show.** CPU temp, usage, clock and power. GPU temp, hotspot, usage, clocks, VRAM, power and fan. RAM, disk temps and activity, network up/down, CPU fan, AIO pump, case fans, motherboard and coolant temps. One click sets up the sensors. NVIDIA GPU readings work straight away, even before that.

**More than temps.** The Daily themes turn the screen into a desk display: time, date, a month or week calendar and the current weather next to your CPU and GPU temps. The calendar works offline; the weather is optional (Settings > Weather, from Open-Meteo, no account needed).

**Make your own.** A drag-and-drop editor with a live preview: gauges, graphs, clocks, calendars, weather, text, images, GIF or video backgrounds (drop in a video, pick the part you want and frame it for your screen), even a mirrored piece of your desktop. 8 fonts included, or use any you have installed. Share themes as .zip files.

<img src="docs/media/app-editor.png" alt="Theme editor">

## Install (about 2 minutes)

1. Close TRCC (or NZXT CAM / iCUE) and turn off its startup entry. Only one program can talk to the screen.
2. Grab `Phosphor-windows-x64.zip` from [Releases](https://github.com/Expos-AI/phosphor/releases/latest) and unzip it.
3. Run `Phosphor.exe`. It needs admin to repair the USB device and read CPU temps (same as TRCC). It isn't code signed, so SmartScreen will probably complain: More info > Run anyway. Releases are built by GitHub Actions from this repo, with SHA-256 checksums and a signed build provenance you can check with `gh attestation verify Phosphor-windows-x64.zip --repo Expos-AI/Phosphor`.
4. Click **Set up automatically** in the yellow banner. That downloads LibreHardwareMonitor from NuGet and the PawnIO driver from GitHub. This is the only time the app goes online.
5. Turn on Settings > Start with Windows. It starts Phosphor with admin rights at sign-in, without a UAC prompt every time. The task runs a copy of the exe kept in `%ProgramData%\Phosphor\bin`, a folder only administrators can write, so nothing can swap the exe that starts with admin rights. The copy is refreshed whenever you run a different `Phosphor.exe` yourself, and removed when you turn the setting off.

Closing the window leaves it in the tray. Use Exit in the tray menu to quit.

Updating: close Phosphor and run the new exe. Settings and themes carry over (from FrostPanel, the old name, too).

<img src="docs/media/app-display.png" alt="Display page">

## Supported coolers

| Brand | Screens | USB IDs | Status |
|---|---|---|---|
| Thermalright | Frozen Warframe 360 Ultra ARGB | 87AD:70DB | tested |
| Thermalright | GrandVision 360, Mjolnir Vision 360, Wonder Vision Pro 360, Frozen Warframe Pro, other bulk USB panels | 87AD:70DB | should work |
| Thermalright | Trofeo Vision, Assassin Spirit 120 Vision, AS120/BA120 Vision, Frozen Warframe / SE / Pro (HID versions), Elite Vision, LC5 | 0416:5302 | untested |
| Thermalright | TARAN ARMS, Elite Vision 360 | 0418:5303, 0418:5304, 0416:5406 | untested |
| Thermalright | Trofeo Vision 9.16 | 0416:5408 | tested |
| Thermalright | Trofeo Vision 9.16 (LY1) | 0416:5409 | untested |
| Thermalright | Frozen Horizon Pro, Frozen Magic Pro, Frozen Vision V2, Core Vision, Elite Vision, AK120/AX120/PA120 Digital, Wonder Vision, Frozen Warframe / 360 / SE (drive versions) | 87CD:70DB, 0402:3922 | untested |
| NZXT | Kraken Z53, Z63, Z73 | 1E71:3008 | untested |
| NZXT | Kraken 2023, Kraken Elite 2023 | 1E71:300E, 1E71:300C | untested |
| NZXT | Kraken Plus 2024, Kraken Elite RGB 2024 | 1E71:3014, 1E71:3012 | untested |
| Corsair | iCUE H100i/H150i/H170i Elite LCD (and LCD upgrade kit), iCUE LINK LCD (Titan), XC7 RGB Elite LCD | 1B1C:0C39, 0C33, 0C4E, 0C42 | untested |
| MacroSilicon (Myth.Cool) | Valkyrie 320×240 and other MS9132 screens set up by Myth.Cool | 345F:9132 | tested, [second instance](#more-than-one-screen) |

"Untested" means the driver follows the protocol other projects documented but nobody has run Phosphor on that cooler yet. If you have one, [let me know how it goes](../../issues/new?template=device_report.yml), even if it just works.

To find your USB ID: Device Manager > find the screen (USBDISPLAY for most Thermalright, or under Human Interface Devices / Disk drives) > Properties > Details > Hardware Ids.

Notes:
- Close the brand's own app first (TRCC, NZXT CAM or iCUE). Phosphor closes TRCC for you (Settings > Reliability) and warns you about the others.
- RGB suites like SignalRGB and OpenRGB can grab a cooler screen too. If yours won't connect, exclude the cooler in that program or close it; the Diagnostics tab tells you if one is running.
- Thermalright HID screens work with the normal Windows driver. If you swapped it to WinUSB with Zadig for another tool, that works too.
- The automatic USB repair (restarting/reinstalling the device) only runs on Thermalright screens. Other brands just reconnect.
- Lian Li, ASUS, MSI, DeepCool and other brands aren't supported yet because their protocols haven't been documented anywhere I could find.
- MacroSilicon MS9132 screens (Myth.Cool's Valkyrie) use the libusb-win32 driver that Myth.Cool installs, so install Myth.Cool once and then close it. The same chip ships in plain USB-to-HDMI adapters, so Phosphor only drives it in an instance started for it (below).

### More than one screen

One Phosphor window drives all your screens. When a second supported screen is plugged in, the sidebar shows **+ Add** for it under **Screens**; click it and the screen starts streaming. Click a screen in that list to switch what the window shows: the preview, themes, theme editor, Display options and Settings are per screen, so each one has its own theme, orientation and brightness. The **×** next to an extra screen stops driving it (its themes and settings are kept, so it can be added back).

- Sensors, the tray icon and Start with Windows are shared. Pause and Reconnect in the tray menu apply to every screen.
- An extra screen keeps its settings and themes in `%APPDATA%\Phosphor-VVVV-PPPP` (for example `Phosphor-345F-9132`).
- MS9132 screens are never taken automatically, because the same chip is in plain USB-to-HDMI adapters; they only run once you add them.
- Two screens with the same USB ID aren't supported yet.

Earlier builds needed a second Phosphor per extra screen, started with `-device VID:PID`. A screen set up that way is picked up by the main window the first time it starts, with its themes and settings, and its separate Start with Windows entry is removed. `-device` still works if you prefer a separate instance; while one runs, the main window waits for it to exit before driving that screen.

## Troubleshooting

Phosphor is built for these: *Thermalright LCD stuck on logo*, *TRCC not detecting the device*, *USBDISPLAY keeps disconnecting*, *Device Manager error on USBDISPLAY after a cold boot*, *cooler screen frozen after sleep*.

- **Start with the Diagnostics tab.** It checks for the usual causes in one place: TRCC/CAM/iCUE or RGB software holding the screen, the screen dropping off USB, slow or failing frame writes, USB selective suspend, missing admin rights, the PawnIO driver, and an old WinRing0 driver installed by some other program.
- The Display page shows what state it's in (looking for panel, connecting, streaming, recovering), the last error and how many times it recovered.
- **Unknown USB Device (Port Reset Failed) / Code 43**: the screen's controller is locked up and no software can fix that. Shut down, flip the PSU off for 30 seconds, boot back up. If it keeps happening, reseat the cooler's USB 2.0 header cable or try another header.
- **Screen keeps dropping out:** try a rear motherboard USB 2.0 header instead of a hub or front-panel splitter, and turn off USB selective suspend in your power plan (Diagnostics shows whether it's on).
- **Screen goes black when the monitors turn off:** that's on purpose. Turn it off under Settings > Reliability if you want the theme to keep running.
- **CPU temperature missing:** run with admin rights (Start with Windows does this) and click Set up automatically. GPU readings on NVIDIA work without either.
- Image upside down or sideways: change Orientation on the Display page.
- Opening an issue: click **Export report** on the Diagnostics tab (or **Copy log for support** on the Activity log tab) and attach or paste it. Both remove your Windows user name. **Report my cooler** in the app opens a pre-filled issue.

## Privacy

No telemetry. Nothing goes online except the sensor download when you click it (nuget.org and github.com only) and, only if you turn it on, the weather: every 15 minutes Phosphor asks Open-Meteo (open-meteo.com) for the weather at the city you typed. No account, no key, nothing else is sent. Report my cooler just opens a GitHub page in your browser. The Diagnostics tab and its export only read things on your PC. The UI runs on 127.0.0.1 with a random token. Settings and themes are in `%APPDATA%\Phosphor`. What Phosphor runs or loads with admin rights (the sensor library, the Start with Windows copy) is in `%ProgramData%\Phosphor`, which only administrators can open. Phosphor reads and writes your settings, themes and logs with your own rights, not its admin rights, so a program can't use that folder to get at the rest of the PC.

Phosphor doesn't install any drivers itself. The screen uses Windows' built-in WinUSB or HID drivers. Sensors come from LibreHardwareMonitor, which uses the PawnIO driver (it has its own installer you click through; Phosphor only runs it if its digital signature checks out). Phosphor won't load a LibreHardwareMonitor older than 0.9.5, because those use the old WinRing0 driver with a known security hole. Theme files you import are size-checked and sanitized before anything is unpacked. The full security and reliability review is in [docs/AUDIT.md](docs/AUDIT.md).

## Building

Go, no cgo, dependencies vendored.

```sh
# Windows exe (cross-compiles from anywhere)
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -mod=vendor -trimpath -ldflags "-s -w -H windowsgui" -o Phosphor.exe ./cmd/phosphor

# dev mode on Linux/macOS with a fake panel and sensors, UI at http://127.0.0.1:8790
go run -mod=vendor ./cmd/phosphor

# headless soak: memory, GC and CPU every 10 s against the fake panel
go run -mod=vendor ./cmd/phosphor -soak 10m -theme "Dual Rings"

go test -mod=vendor ./...

# fuzz a parser of outside input (others: FuzzThemeZip, FuzzConfig, FuzzPackage, FuzzLHMRows)
go test -mod=vendor ./internal/render -run XXX -fuzz FuzzThemeRender -fuzztime 1m
```

Every push and pull request runs the tests on Linux (with the race detector) and on Windows as administrator, where the code that drops admin rights is exercised.

Before a release, the hardware checks in [docs/TESTING.md](docs/TESTING.md) (sleep/wake, Modern Standby, USB replug, RGB software conflicts, 24-hour soak) are run on a real cooler.

Layout: `internal/panel` USB protocol and reconnect logic, `internal/render` renderer and themes, `internal/sensors` sensor readers, `internal/lhmget` NuGet downloader, `internal/app` app core and web UI, `internal/secdir` the admin-only `%ProgramData%\Phosphor` folder and clean environment for elevated children, `internal/lowpriv` running things with the user's rights instead of admin, `internal/aura` ASUS Aura lighting, `internal/logx` logs and crash capture, `cmd/phosphor` tray, window and Windows stuff.

## Credits

- Protocols learned from other open-source projects (no code copied):
  - Thermalright: [thermalright-trcc-linux](https://github.com/Lexonight1/thermalright-trcc-linux) by Lexonight1
  - NZXT Kraken: [liquidctl](https://github.com/liquidctl/liquidctl) and [AIOLCDUnchained](https://github.com/brokenmass/AIOLCDUnchained)
  - Corsair: [HydroScreen](https://github.com/UDPSendToFailed/HydroScreen)
  - Q565 image format: [seritools/q565](https://github.com/seritools/q565)
- [LibreHardwareMonitor](https://github.com/LibreHardwareMonitor/LibreHardwareMonitor) (MPL-2.0) for sensors, downloaded at runtime, with the [PawnIO](https://github.com/namazso/PawnIO.Setup) driver. NVIDIA readings use NVML from your graphics driver.
- Fonts: Orbitron, Rajdhani, Share Tech Mono, Audiowide, Monoton, VT323 (OFL), Go fonts (BSD).
- golang.org/x/image, x/sys, x/text (BSD), go-webview2 and go-winloader (MIT).

## License

[MIT](LICENSE). See [THIRD-PARTY-NOTICES.txt](THIRD-PARTY-NOTICES.txt).
