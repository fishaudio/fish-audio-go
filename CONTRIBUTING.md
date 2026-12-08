# Contributing

Run `go test -race ./...` and `golangci-lint run` before opening a pull request; CI runs both.

`integration_test.go` calls the real API. With `FISH_API_KEY` set, run it with `go test -count=1 -tags=integration -run '^TestIntegration' .`; without a key its tests are skipped.

How the Python, TypeScript and Go SDKs behave the same is in [`docs/dev/`](docs/dev/README.md). Before you change requests, errors, realtime streams, public names, tests, README examples or releases, read the pages of that area.
