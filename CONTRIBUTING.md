# Contributing to Nodus

**English** · [Русский](CONTRIBUTING.ru.md)

[Home](README.md) · [Issues](https://github.com/maximmalchevsky/nodus/issues) · [Pull requests](https://github.com/maximmalchevsky/nodus/pulls)

## Report a problem or propose a change

Include the client, Nodus version, OS or browser version, steps to reproduce, and expected and actual behavior. Use the local sample API where possible. Remove cluster addresses, credentials and sensitive data from logs and screenshots.

In a pull request, explain the problem, what changed and how you tested it. Include a regression test for bug fixes and a screenshot with sample data for visual changes. Update both language versions of affected guides.

## Tools

- [Go 1.26.1](go.mod) for the server, fixture and macOS helper.
- Node.js 22.17 or later for web development.
- Xcode 26 with Swift 6 and the macOS 26 SDK for the native app.
- `sqlc` 1.31 or later to regenerate database code after SQL changes. Generated files live in `internal/storage/`.
- Docker to test the [container build](Dockerfile).

## Build and test

Run `./scripts/build.sh` from the repository root for the full web and Go build. It installs npm dependencies, checks, tests and builds the web client, replaces the embedded assets in `internal/web/assets/`, checks Go formatting and, if installed, sqlc output. It runs Go tests and vet before producing `bin/nodus` and `bin/nodus-fixture`.

For a focused check, run the commands for the component you changed.

```bash
# Go
gofmt -l cmd internal
go vet ./...
go test -race ./...

# Web client
npm --prefix web ci
npm --prefix web run check
npm --prefix web run test:unit
npm --prefix web run build

# Native macOS client
make -C macos run
make -C macos test
```

Rebuild the embedded assets before submitting web changes. The macOS Makefile embeds the Go helper in the app bundle. Running `swift run` alone skips that step.

## Test without a cluster

```sh
go run ./cmd/nodus-fixture --out-dir=./data/fixture
```

This starts a synthetic Kubernetes API at `https://127.0.0.1:8444`. Import `data/fixture/fixture-kubeconfig.yaml` and select the `nodus-fixture` context. Combine [fixture flags](cmd/nodus-fixture/main.go) to exercise specific features.

| Scenario | Flags |
|---|---|
| Owners, containers, failures and metrics | `--acceptance-scenarios`, `--diagnostic-scenarios`, `--telemetry-scenarios` |
| API discovery and CRDs | `--discovery-scenarios` |
| Actions in `apps`, including bulk changes | `--resource-action-scenarios` with `--bulk-workload-scenarios` |
| Capacity and monitoring | `--capacity-scenarios`, `--prometheus-scenarios`, `--loki-scenarios` |
| Access, incidents and storage | `--access-scenarios`, `--incident-scenarios`, `--storage-scenarios` |
| Budgets, schedules and resilience | `--operations-scenarios`, `--reliability-scenarios` |
| Certificates and TCP echo | `--certificate-scenarios`, `--port-forward-scenarios` |
| Helm, Argo CD and Flux | `--helm-scenarios`, `--gitops-scenarios` |
| Different `apps/web-frontend` for fleet comparisons | `--fleet-variant` |

Keep real kubeconfigs, tokens, certificates, `data/` and `mounts/` out of Git. For API changes, update the [API guide](docs/api.md), [detailed contract](docs/api-v1.md) and [web guide](docs/web-features.md) as appropriate.

## Publishing macOS updates

Increase both `CFBundleShortVersionString` and the integer `CFBundleVersion` in [Info.plist](macos/Info.plist). Sparkle compares build numbers. Keep the same public key across releases. From `macos/`, run `make package VERSION=0.2.0 ARCH=arm64` with the current version and `bash scripts/test-update.sh` to test signing with an ephemeral key.

On a matching version tag, the macOS workflow signs the DMG and feed if the repository has a `SPARKLE_PRIVATE_KEY` secret. Without that secret it creates a draft. To finish a draft on the signing Mac, check out the tag, resolve SwiftPM dependencies and download the draft DMG and SHA256SUMS into `macos/dist/`. Verify the checksum against the workflow artifact. From `macos/`, run `bash scripts/sign-update.sh` using the dedicated `dev.nodus.macos.updates` Sparkle key in Keychain. Attach the resulting `dist/appcast.xml` to that draft and publish the DMG, checksums and feed together. Rebuilding the DMG changes the signature. Never commit a private key.
