# Contributing

PRs and issues welcome.

- If you have a cooler with a screen, open a Device report issue even if everything works. I only have the one cooler to test on.
- For bugs, attach the report from Diagnostics > Export report (it removes your Windows user name), or `%APPDATA%\Phosphor\logs\phosphor.log`.
- Before a PR, make sure `go test -mod=vendor ./...` passes and `GOOS=windows go vet -mod=vendor ./...` is clean. `go run -mod=vendor ./cmd/phosphor` on Linux/macOS runs it with a fake panel and sensors, so you don't need the hardware for UI or theme work.
- Keep the frame loop allocation-free: `TestSteadyStateAllocations` fails if a built-in theme allocates more than 128 KB per frame. Scratch images inside the renderer come from the frame arena (`r.ar`), not `image.NewRGBA`. `go run -mod=vendor ./cmd/phosphor -soak 10m` prints memory, GC and CPU if you want to check a change.
- Anything touching the USB link, power handling or the render loop should also pass `go test -race -mod=vendor ./internal/panel ./internal/app`.
- Built-in themes are in `internal/render/presets*.go`. Stick to the bundled fonts.
- Screen drivers live in `internal/panel`: `thermalright.go` and `vendors.go` (NZXT, Corsair), with the USB IDs in the catalog in `driver.go`. Adding a brand means a new `Driver` plus catalog entries; `drivers_test.go` shows how to test one without hardware.
- If you add protocol stuff, say where you got it from, and don't copy code from projects with incompatible licenses.
- Theme files come from anyone, so anything that reads them has to stay bounded (see the limits in `render/theme.go`, `render/media.go` and the import code in `app/server.go`).
- [docs/AUDIT.md](docs/AUDIT.md) explains why things are the way they are; [docs/TESTING.md](docs/TESTING.md) is the hardware checklist run before releases.
