# Contributing

PRs and issues welcome.

- If you have a Thermalright cooler with a screen, open a Device report issue even if everything works. I only have the one cooler to test on.
- For bugs, attach `%APPDATA%\Phosphor\logs\phosphor.log`.
- Before a PR, make sure `go test -mod=vendor ./...` passes and `GOOS=windows go vet -mod=vendor ./...` is clean. `go run -mod=vendor ./cmd/phosphor` on Linux/macOS runs it with a fake panel and sensors, so you don't need the hardware for UI or theme work.
- Built-in themes are in `internal/render/presets*.go`. Stick to the bundled fonts.
- If you add protocol stuff, say where you got it from, and don't copy code from projects with incompatible licenses.
