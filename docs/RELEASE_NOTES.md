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
