## Phosphor 1.6.3 (beta)

- **Video backgrounds, the easy way** (by [@Yazan26](https://github.com/Yazan26), thank you!). Click **🎬 Video background** in the editor, or drop a video anywhere on the window. Pick the part you want on a timeline, frame it in a preview shaped like your screen (fill, whole video or stretch, drag to reposition, scroll to zoom), and press **Put it on my screen**. Phosphor cuts just that part at your screen's size and frame rate, so the screen plays a small file instead of decoding a full 1080p video on every loop. Needs ffmpeg (set it in Settings; TRCC's copy works).
- A start time past the end of a video now gives a clear message instead of an empty background.

## Phosphor 1.6.2 (beta)

- **The Phosphor logo is back in the tray and the window.** Since 1.5.2 the tray, the window's title bar and the taskbar showed Windows' generic program icon instead of Phosphor's (the icon was stored under a name the app didn't look for). The build now checks for it, so it can't go missing again.
- **A sharper icon at small sizes.** The tray, title bar and Explorer's list views get versions drawn for 16 to 48 pixels, at your display's scale, instead of the big artwork shrunk into a blur.

## Phosphor 1.6.1 (beta)

A security release. Nothing to do after updating.

- **Your settings folder can't be used against Phosphor.** Phosphor runs as administrator (the sensors need it), but it now reads and writes your settings, themes and logs with your own rights. Before, a program running with ordinary rights could plant a link in `%APPDATA%\Phosphor` and get Phosphor to write, delete or read files anywhere on the PC.
- **The PawnIO installer is checked before it runs.** Sensor setup now runs the downloaded installer only if Windows trusts its digital signature and it was signed by PawnIO's author.
- **Programs Phosphor starts as administrator** (the sensor helper, Task Scheduler, the USB repair, the PawnIO installer) no longer take their search path or temp folder from your user environment, which any program can edit.
- **Libraries are only loaded from folders closed to ordinary programs**, checked each time instead of assumed for everything under Program Files.
- **Theme zips can't name Windows devices** (like `NUL` or `COM1`), and theme names can't either.
- **The browser fallback no longer puts the window's key in your browser history.**
- Smaller fixes: download size limits and stricter redirects in sensor setup, "Close conflicting apps" only touches your own session, long weather place names no longer cut a letter in half.
- **Tested on Windows on every change now**, with the release published by a separate step that can't run build code. Details in [docs/AUDIT.md](docs/AUDIT.md) section 7.

## Phosphor 1.6.0 (beta)

More than temps, more screens, and a cleaner look.

**After updating: click "Download & set up sensors" in Settings once.** The sensor library now lives in a folder only administrators can change (see Security below), so the old copy isn't used any more.

- **Daily themes.** Three new themes that turn the cooler screen into a desk display: **Glass** (big clock, weather, temp chips), **Calendar** (a full month view) and **Aurora** (a neon ring with time, weather and temps). Plus **Wide - Daily** for long bar screens. They fit square, round and wide screens.
- **Calendar widget.** A month grid or a one-week strip, drawn by Phosphor, no account or internet needed. Weeks start on Sunday with a 12-hour clock and on Monday otherwise.
- **Weather widget.** Current temperature, conditions, today's high and low, with drawn icons for sun, moon, clouds, rain, snow, fog and storms. Turn it on under Settings > Weather and type your city. It comes from Open-Meteo (free, no account, no key), once every 15 minutes. It's off by default, and when it's off nothing is sent.
- **Both are in the theme editor** (Add > Calendar / Weather), so you can put them on any theme.
- **Polish everywhere.** The app window got a refresh: the screen preview now glows with the colours on your screen, a tidier screen card with plain-English model info, a smarter theme gallery, smoother controls and a cleaner settings page. History graphs show a guide grid and the live value straight away instead of an empty box.
- **More than one screen.** One window can now drive several screens: Settings and themes are per screen, sensors are shared. A screen is added from the sidebar when it's plugged in.
- **New screens.** MacroSilicon MS9132 panels (Myth.Cool Valkyrie 320×240) can be added as an extra screen. The Trofeo Vision 9.16 (0416:5408) now gets past the handshake, by using the USB endpoints the screen really has.
- **Motherboard lights follow the screen (ASUS Aura).** A new per-screen setting takes the main colour of what the screen shows and puts it on an ASUS Aura motherboard's LEDs and RGB headers, without Armoury Crate. Nothing is saved to the board, so its own lighting is back after a power cycle.
- **Security.** Everything Phosphor runs or loads with admin rights (the sensor library and script, the Start with Windows copy, the window's address) now lives in `%ProgramData%\Phosphor`, which only administrators can change; ffmpeg, the browser and Explorer run without admin rights; DLLs load only from System32; the page escapes everything a theme file can set, with a strict content policy. Corrupt settings files are kept instead of overwritten, and theme saves are atomic. Release downloads come with a signed build provenance (`gh attestation verify`).
- **RAM, explained.** Task Manager groups Phosphor's sensor helper (a separate PowerShell process) and the window with it, so the total there is higher than Phosphor itself (around 25 to 40 MB).

## Phosphor 1.5.2 (beta)

Fewer false alarms from Windows Defender.

- **The sensor helper no longer looks like malware to Defender.** Phosphor reads temperatures through a small PowerShell script. It used to pass that script as an encoded, hidden command line, which is also a favourite trick of real malware, so Defender's behaviour monitoring could flag or stop Phosphor. The script is now a normal, readable file (`%APPDATA%\Phosphor\lhm\phosphor-sensors.ps1`) run with `-File`. On PCs where a work policy blocks script files, Phosphor falls back to the old way automatically.
- **Phosphor.exe now has proper file details** (name, publisher, version and description under Properties > Details). Programs without them look more suspicious to antivirus scanners.

If Defender still flags it: Windows Security > Protection history shows the detection name. Please send it in a bug report; you can also restore and allow Phosphor from there.

## Phosphor 1.5.1 (beta)

A fix release for 1.5.0.

- **No more random crash while the screen is updating.** The panel, the editor preview and the theme gallery could draw text at the same moment and trip over each other, which closed Phosphor with "slice bounds out of range". Each one now draws with its own fonts.
- **Repair USB device does something when the screen has dropped off.** If Windows lists the screen as an "Unknown USB Device" (Port Reset Failed), the button now reinstalls it on the screen's own USB port. It also tells you what it did. If Windows can't see the screen at all, it says so instead of showing "Repairing…": that needs the PSU switched off for 30 seconds.
- Clearer USB repair messages in the log. Errors that only meant the screen had dropped off are no longer labelled "needs administrator".

## Phosphor 1.5.0 (beta)

A reliability and efficiency release: no new themes, a lot less going on under the hood. The full list, file by file, is in [docs/AUDIT.md](https://github.com/Expos-AI/phosphor/blob/main/docs/AUDIT.md).

- **The screen goes black when your monitors turn off**, and before the PC sleeps, then comes back on wake. This also covers Modern Standby laptops and PCs, which never tell apps they're going to sleep. You can turn it off under Settings > Reliability.
- **Much lighter.** Drawing a frame used to throw away 0.3 to 3.4 MB of memory every time, which kept the garbage collector busy. Frames are now drawn into reused buffers, a theme that isn't changing isn't redrawn at all, and the boot animation no longer leaves ~37 MB behind.
- **Faster reconnects.** Phosphor now hears about USB devices arriving and leaving, so after a replug or a wake the screen is back in a second or two instead of at the next check.
- **Plays nicer with RGB software.** If SignalRGB, OpenRGB or another suite has the screen open, Phosphor names it and backs off (up to 30 s between tries) instead of retrying every 3 seconds. It still never repairs a device another program holds.
- **New Diagnostics tab** with an Export button: other programs that can hold the screen, USB drop-outs, frame write times, USB selective suspend, admin rights, the PawnIO and WinRing0 drivers, and Phosphor's own memory, handles and garbage collection. Nothing is sent anywhere.
- **NVIDIA GPU readings without admin rights**, straight from the NVIDIA driver, even before LibreHardwareMonitor is set up.
- **Safer sensors.** Phosphor will no longer load a LibreHardwareMonitor older than 0.9.5 (those use the WinRing0 driver, which has a known security hole), prefers the copy its own setup installed, and a crash inside one sensor source no longer closes the app.
- **Safer themes.** Theme zips and images are checked before they're unpacked or decoded (sizes, file names, image dimensions), so a broken or malicious theme can't fill your memory or write odd files.
- No ghost tray icon after signing out.

## Phosphor 1.4.4 (beta)

- **Fewer drop-outs right after startup.** Some screens briefly drop off USB on their own in the first seconds after a cold boot. Phosphor used to answer that by reinstalling the device, which added another disconnect. Now it recognises a screen that dropped off by itself and just waits a few seconds for it to come back. Repairs only kick in if it keeps happening.
- **12-hour clock.** New Clock setting on the Display page: 12-hour, 12-hour + AM/PM, or 24-hour. It applies to every theme.

## Phosphor 1.4.3 (beta)

Makes problems much easier to report.

- **Crashes are captured.** If Phosphor ever crashes, the details are saved to `crash.log`, and the next time you open it you get a "closed unexpectedly" banner with a Send report button.
- **Report my cooler includes the log.** The pre-filled GitHub report now carries your recent warnings and any crash details automatically, with your Windows user name removed.
- **Copy log for support** on the Activity log tab copies a cleaned-up log (no user name) to paste into Reddit, Discord or an issue.

Includes everything from 1.4.2: Phosphor closes TRCC automatically and limits how often it restarts or reinstalls the USB device.

## Phosphor 1.4.2 (beta)

A reliability fix for Thermalright screens. Recommended for everyone.

- **Phosphor no longer fights TRCC.** If TRCC is running (for example from its startup entry), both apps write to the screen and it starts rejecting commands. Phosphor used to treat that as a broken screen and keep reinstalling the USB device. Now it closes TRCC automatically (you can turn that off in Settings > Reliability) and never restarts or reinstalls a device another app is holding.
- **Gentler repairs.** Device restarts are at least 30 seconds apart, and reinstalls at least 90 seconds apart with at most 3 in 20 minutes. Hammering a struggling controller with repairs can push it into the hardware lockup Windows shows as "Port Reset Failed". If repairs hit the limit, Phosphor pauses them and tells you to power-cycle.
- The theme list scrolls under the screen preview, so the preview stays in view.

If Device Manager already shows "Unknown USB Device (Port Reset Failed)": shut down, switch the PSU off for 30 seconds, and boot. Also turn off TRCC's startup entry (Task Manager > Startup apps) or uninstall TRCC.

## Phosphor 1.4.1 (beta)

**Pick your cooler.** The first time you open Phosphor it asks for your brand (Thermalright, NZXT or Corsair) and your screen. You can change it any time under Settings > Your cooler. When a screen is plugged in, Phosphor still uses the size it reports.

**Themes fit every screen now**
- Round screens (NZXT Kraken, Corsair LCD): layouts shrink just enough to stay inside the circle, and the preview and theme gallery show them round
- Wide and bar screens (Trofeo Vision and other long Thermalright panels): themes keep their proportions instead of stretching, and three new layouts are made for them: Wide - Dashboard, Wide - Cyber Bar and Wide - Outrun. Picking a bar screen switches to Wide - Dashboard
- 4:3 screens (320x240 etc.): no more stretching

**Other changes**
- New "Report my cooler" button: opens a pre-filled GitHub report with your screen's USB id, size and Phosphor version (no serial numbers)
- Help text matches your brand, and the "Repair USB device" button only shows for Thermalright screens
- The theme editor shows a circle guide on round screens and keeps wide themes in proportion

## Phosphor 1.4.0 (beta)

Phosphor now drives screens from more than one brand.

**New screens** (all untested so far, please [report how yours does](https://github.com/Expos-AI/phosphor/issues/new?template=device_report.yml)):
- Thermalright HID panels (0416:5302): Trofeo Vision, AS120/BA120 Vision, Assassin Spirit 120 Vision, HID versions of the Frozen Warframe, Elite Vision, LC5
- Thermalright F5 panels: TARAN ARMS (0418:5303/5304), Elite Vision 360 (0416:5406)
- Thermalright LY panels: Trofeo Vision 9.16 (0416:5408/5409)
- Thermalright drive-type panels (87CD:70DB, 0402:3922): Frozen Horizon Pro, Frozen Magic Pro, Frozen Vision V2, Core Vision, AK120/AX120/PA120 Digital and more
- NZXT Kraken Z53/Z63/Z73, Kraken 2023 and Elite 2023, Kraken Plus 2024 and Elite RGB 2024
- Corsair iCUE Elite LCD and LCD upgrade kit, iCUE LINK LCD, XC7 RGB Elite LCD

**Other changes**
- Phosphor picks the right driver automatically from the USB ID
- The "close the other app" banner now knows about NZXT CAM and iCUE, depending on which screen is plugged in
- Automatic USB repair stays Thermalright-only; other brands just reconnect

**Install:** close your cooler's own app (TRCC, NZXT CAM or iCUE), unzip `Phosphor-windows-x64.zip`, run `Phosphor.exe` (SmartScreen: More info > Run anyway, it's not signed). Click Set up automatically for sensors, then turn on Start with Windows in Settings. Updating: just run the new exe, settings carry over.

### Features
- Auto-repairing USB connection: retries, pipe reset, device restart, and the uninstall/rescan fix as a last resort. Fixes driver errors after cold boot, health check every 5 min, reconnects after sleep.
- 18 themes (Reactor Core, Hyperdrive, Matrix, Cyber Red, Spectrum, Vaporwave and more)
- Theme editor
- CPU, GPU, RAM, disk, network, fan, pump and motherboard sensors through LibreHardwareMonitor
- Vivid mode, boot animation, theme transitions, night dimming, carousel

Built by GitHub Actions. Checksums in `SHA256SUMS.txt`.
