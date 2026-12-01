# Contributing

Thanks for helping! A few notes:

- **Device reports are gold.** If you own a Thermalright cooler with an LCD, open a *Device report* issue, even if it just works.
- **Bugs:** attach `%APPDATA%\Phosphor\logs\phosphor.log`. Nearly every problem can be diagnosed from it.
- **Code:** `go test -mod=vendor ./...` must pass, and `GOOS=windows go vet -mod=vendor ./...` must be clean.
  On Linux/macOS, `go run -mod=vendor ./cmd/phosphor` starts a harness with a simulated panel and sensors,
  so you can work on the UI, renderer and themes without the hardware.
- **Themes:** built-in themes live in `internal/render/presets*.go`. Please use bundled fonts so they look the same everywhere.
- **Protocol:** please cite where knowledge comes from (e.g. thermalright-trcc-linux issues) and never copy code from projects with incompatible licences.
