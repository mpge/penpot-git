# Contributing

```bash
gofmt -l .
go vet ./...
go test ./...
```

Tests need Git. CI also runs them with the race detector and builds the Docker image.

## Screenshots

The README's screenshots are the real panel with demo data:

1. Build the binary, then run `.github/screenshots/capture.mjs` as described at the top of that file.
2. Frame the captures with [actuallyreadme](https://github.com/mpge/actuallyreadme) and save them in `.github/screenshots/`.
