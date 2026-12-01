## Phosphor 1.3.3 (beta)

Tested on the Frozen Warframe 360 Ultra ARGB (`87AD:70DB`). Other 87AD:70DB coolers should work, [let me know](https://github.com/Expos-AI/phosphor/issues/new?template=device_report.yml) if yours does.

**Install:** close TRCC and turn off its autostart, unzip `Phosphor-windows-x64.zip`, run `Phosphor.exe` (SmartScreen: More info > Run anyway, it's not signed). Click Set up automatically for sensors, then turn on Start with Windows in Settings.

Updating from an older version or FrostPanel: just run the new exe, settings carry over.

### Changes
- Updated golang.org/x/image to v0.48.0 (fixes CVE-2026-46599 and a TIFF out-of-memory bug; Phosphor doesn't read TIFFs but no point shipping it)
- Cleaned up wording in the app
- Builds with Go 1.26

### Features
- Auto-repairing USB connection: retries, pipe reset, device restart, and the uninstall/rescan fix as a last resort. Fixes driver errors after cold boot, health check every 5 min, reconnects after sleep.
- 18 themes (Reactor Core, Hyperdrive, Matrix, Cyber Red, Spectrum, Vaporwave and more)
- Theme editor
- CPU, GPU, RAM, disk, network, fan, pump and motherboard sensors through LibreHardwareMonitor
- Vivid mode, boot animation, theme transitions, night dimming, carousel

Built by GitHub Actions. Checksums in `SHA256SUMS.txt`.
