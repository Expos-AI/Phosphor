## Phosphor 1.3.1 (beta)

The first public release under the name **Phosphor** (it was called FrostPanel during development).
**Coming from FrostPanel?** Just run Phosphor.exe: it closes the old app and carries over your settings, themes, sensor setup and Start-with-Windows task automatically.

 **Tested on the Frozen Warframe 360 Ultra ARGB** (USB `87AD:70DB`).
Other `87AD:70DB` panels should work; please [report your model](https://github.com/Expos-AI/phosphor/issues/new?template=device_report.yml).

### Install
1. Quit TRCC and turn off its autostart.
2. Download **Phosphor-windows-x64.zip** below, unzip it and run `Phosphor.exe`. If SmartScreen warns you, click *More info → Run anyway*, because the exe isn't code-signed yet.
3. Click **Set up automatically** in the yellow banner to enable temperature, clock and fan sensors.
4. Turn on **Settings → Start with Windows**.

### What's inside
- **A self-healing USB connection.** It retries, resets the pipe, restarts the device, and as a last resort does the uninstall-and-rescan for you. It also repairs driver errors after a cold boot, runs a health check every 5 minutes, and reconnects after sleep.
- **18 themes**, including Reactor Core, Hyperdrive, Matrix and Cyber Red rain, plus the Cyber Red, Spectrum and Vaporwave families.
- **Vivid boost**, a boot animation, glitch/fade/slide/wipe transitions, smoothly gliding gauges and pulsing alerts.
- **A full theme editor** with gradients, neon glow, glitch text, segmented gauges, a synthwave sun, a neon grid floor, digital rain, a warp starfield and spinning rings.
- **CPU, GPU, RAM, disk, network, fan, AIO pump and motherboard readings** via LibreHardwareMonitor, set up with one click.

The exe and zip are built by GitHub Actions from this tag. Checksums are in `SHA256SUMS.txt`.
