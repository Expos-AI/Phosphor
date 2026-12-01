<p align="center"><img src="build/icon.png" width="96" alt=""></p>

# Phosphor

Open-source software for AIO cooler screens. Started as a replacement for Thermalright's TRCC (which kept leaving my screen stuck on the logo) and now also drives NZXT Kraken and Corsair LCD screens.

<img src="docs/media/showreel.gif" width="360" alt="Phosphor running on a 480x480 cooler screen">

[Download](https://github.com/Expos-AI/phosphor/releases/latest) · [Showreel (mp4)](docs/media/showreel.mp4)

Not affiliated with Thermalright, NZXT or Corsair. Still beta. I've only tested it on my own cooler (Frozen Warframe 360 Ultra ARGB); everything else is built from protocols other open-source projects worked out, so reports from owners help a lot.

## Why I made this

My FW360 Ultra screen kept dropping back to the logo and TRCC would lose it, sometimes for days. The only fix was going into Device Manager, uninstalling USBDISPLAY and scanning for hardware changes. Every time. So I wrote my own app that does that for you and doesn't fall over.

## What it does

**Keeps the screen connected.** The panel goes back to the logo 2-3 seconds after it stops getting frames, so Phosphor keeps feeding it and watches for problems:

- panel not there yet: checks every 2s and connects when it shows up
- frame fails: resets the USB pipe and retries
- keeps failing: reopens the device
- controller stuck: restarts the USB device, and if Windows won't, uninstalls it and rescans (the Device Manager fix, automatically)
- driver error after a cold boot: finds it and repairs it
- panel stops responding: caught by a health check every 5 min
- PC wakes from sleep: reconnects
- TRCC still open: offers to close it

Everything gets logged on the Activity log page.

**Sensors.** CPU temp/usage/clock/power, GPU temp/hotspot/usage/clocks/VRAM/power/fan, RAM usage and speed, disk temps and activity, network up/down, CPU fan, AIO pump, case fans, motherboard and coolant temps. Uses LibreHardwareMonitor, which the app downloads for you with one click.

**Themes.** 18 built in:

- Reactor Core and Hyperdrive (the starfield speeds up with GPU load)
- Matrix and Cyber Red digital rain (speeds up with CPU load)
- Cyber Red, Spectrum (RGB gradients to match your fans) and Vaporwave sets
- 5 plain ones

<img src="docs/media/showcase.png" alt="Reactor Core, Hyperdrive and digital rain themes">

<img src="docs/media/themes.png" alt="Cyber Red, Spectrum and Vaporwave themes">

Also: a Vivid setting that makes the panel look brighter, a boot animation, transitions between themes (glitch, fade, slide, wipe), gauges that slide instead of jumping, warning values that pulse, a theme carousel and night dimming.

**Theme editor.** Drag stuff around on a live preview. Sensor readouts, ring and bar gauges, graphs, clocks, text, images, digital rain, starfield, synthwave sun, grid floor, and so on. Backgrounds can be a color, gradient, image, GIF, video or a piece of your desktop. Comes with 8 fonts and can use any font you have installed. Themes export/import as .zip.

<img src="docs/media/app-editor.png" alt="Theme editor">

## Install

1. Close TRCC and turn off its startup entry. Only one program can talk to the panel.
2. Grab `Phosphor-windows-x64.zip` from [Releases](https://github.com/Expos-AI/phosphor/releases/latest) and unzip it.
3. Run `Phosphor.exe`. It needs admin to repair the USB device and read CPU temps (same as TRCC). It isn't code signed, so SmartScreen will probably complain: More info > Run anyway. Releases are built by GitHub Actions from this repo and have SHA-256 checksums.
4. Click **Set up automatically** in the yellow banner. That downloads LibreHardwareMonitor from NuGet and the PawnIO driver from GitHub. This is the only time the app goes online.
5. Turn on Settings > Start with Windows.

Closing the window leaves it in the tray. Use Exit in the tray menu to quit.

Coming from FrostPanel (the old name)? Just run Phosphor.exe and your settings come over.

<img src="docs/media/app-display.png" alt="Display page">

## Supported coolers

| Brand | Screens | USB IDs | Status |
|---|---|---|---|
| Thermalright | Frozen Warframe 360 Ultra ARGB | 87AD:70DB | tested |
| Thermalright | GrandVision 360, Mjolnir Vision 360, Wonder Vision Pro 360, Frozen Warframe Pro, other bulk USB panels | 87AD:70DB | should work |
| Thermalright | Trofeo Vision, Assassin Spirit 120 Vision, AS120/BA120 Vision, Frozen Warframe / SE / Pro (HID versions), Elite Vision, LC5 | 0416:5302 | untested |
| Thermalright | TARAN ARMS, Elite Vision 360 | 0418:5303, 0418:5304, 0416:5406 | untested |
| Thermalright | Trofeo Vision 9.16 | 0416:5408, 0416:5409 | untested |
| Thermalright | Frozen Horizon Pro, Frozen Magic Pro, Frozen Vision V2, Core Vision, Elite Vision, AK120/AX120/PA120 Digital, Wonder Vision, Frozen Warframe / 360 / SE (drive versions) | 87CD:70DB, 0402:3922 | untested |
| NZXT | Kraken Z53, Z63, Z73 | 1E71:3008 | untested |
| NZXT | Kraken 2023, Kraken Elite 2023 | 1E71:300E, 1E71:300C | untested |
| NZXT | Kraken Plus 2024, Kraken Elite RGB 2024 | 1E71:3014, 1E71:3012 | untested |
| Corsair | iCUE H100i/H150i/H170i Elite LCD (and LCD upgrade kit), iCUE LINK LCD (Titan), XC7 RGB Elite LCD | 1B1C:0C39, 0C33, 0C4E, 0C42 | untested |

"Untested" means the driver follows the protocol other projects documented but nobody has run Phosphor on that cooler yet. If you have one, [let me know how it goes](../../issues/new?template=device_report.yml), even if it just works.

To find your USB ID: Device Manager > find the screen (USBDISPLAY for most Thermalright, or under Human Interface Devices / Disk drives) > Properties > Details > Hardware Ids.

Notes:
- Close the brand's own app first (TRCC, NZXT CAM or iCUE). Phosphor offers to close it if it sees it running.
- Thermalright HID screens work with the normal Windows driver. If you swapped it to WinUSB with Zadig for another tool, that works too.
- The automatic USB repair (restarting/reinstalling the device) only runs on Thermalright screens. Other brands just reconnect.
- Lian Li, ASUS, MSI, DeepCool and other brands aren't supported yet because their protocols haven't been documented anywhere I could find.

## Troubleshooting

- The Display page shows what state it's in (looking for panel, connecting, streaming, recovering), the last error and how many times it recovered.
- **Unknown USB Device (Port Reset Failed) / Code 43**: the screen's controller is locked up and no software can fix that. Shut down, flip the PSU off for 30 seconds, boot back up. If it keeps happening, reseat the cooler's USB 2.0 header cable.
- Image upside down or sideways: change Orientation on the Display page.
- Opening an issue: attach `%APPDATA%\Phosphor\logs\phosphor.log`. It has your Windows username in some paths, so edit that out if you care.

## Privacy

No telemetry. Nothing goes online except the sensor download when you click it (nuget.org and github.com only). The UI runs on 127.0.0.1 with a random token. Phosphor doesn't install any drivers itself; the panel uses Windows' built-in WinUSB driver, and PawnIO has its own installer you click through. Settings and themes are in `%APPDATA%\Phosphor`.

## Building

Go, no cgo, dependencies vendored.

```sh
# Windows exe (cross-compiles from anywhere)
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -mod=vendor -trimpath -ldflags "-s -w -H windowsgui" -o Phosphor.exe ./cmd/phosphor

# dev mode on Linux/macOS with a fake panel and sensors, UI at http://127.0.0.1:8790
go run -mod=vendor ./cmd/phosphor

go test -mod=vendor ./...
```

Layout: `internal/panel` USB protocol and reconnect logic, `internal/render` renderer and themes, `internal/sensors` sensor readers, `internal/lhmget` NuGet downloader, `internal/app` app core and web UI, `cmd/phosphor` tray, window and Windows stuff.

## Credits

- Protocols learned from other open-source projects (no code copied):
  - Thermalright: [thermalright-trcc-linux](https://github.com/Lexonight1/thermalright-trcc-linux) by Lexonight1
  - NZXT Kraken: [liquidctl](https://github.com/liquidctl/liquidctl) and [AIOLCDUnchained](https://github.com/brokenmass/AIOLCDUnchained)
  - Corsair: [HydroScreen](https://github.com/UDPSendToFailed/HydroScreen)
  - Q565 image format: [seritools/q565](https://github.com/seritools/q565)
- [LibreHardwareMonitor](https://github.com/LibreHardwareMonitor/LibreHardwareMonitor) (MPL-2.0) for sensors, downloaded at runtime.
- Fonts: Orbitron, Rajdhani, Share Tech Mono, Audiowide, Monoton, VT323 (OFL), Go fonts (BSD).
- golang.org/x/image, x/sys, x/text (BSD), go-webview2 and go-winloader (MIT).

## License

[MIT](LICENSE). See [THIRD-PARTY-NOTICES.txt](THIRD-PARTY-NOTICES.txt).
