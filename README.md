<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/brand/horizontal-white.svg">
    <img alt="Nodus" src="docs/brand/horizontal.svg" width="244" height="64">
  </picture>
</h1>

**English** · [Русский](README.ru.md)

**Nodus** is a local Kubernetes client for macOS and the browser. Inspect a failing Pod, check the events leading up to a restart, and read the previous container logs in one window.

[Download for Mac](https://github.com/maximmalchevsky/nodus/releases/latest) · [Run the web console](#web-console) · [Documentation](#documentation) · [Contribute](CONTRIBUTING.md)

## Choose a client

The table covers the 0.2.1 download. [Building the Mac client from source](docs/macos.md#build-and-test) also gives you [monitoring, CRD browsing and resource topology](docs/macos.md#monitoring-and-discovery).

| | macOS | Web console |
|---|---|---|
| Runtime | Apple Silicon, macOS 14 or later | Local Go server or Docker |
| Resources | 17 built-in kinds, namespace filter, YAML and Events | Also API discovery and custom resources |
| Diagnostics | Container states, restart reasons, current and previous logs | Also multi-Pod logs, metrics, resource relationships and cluster comparisons |
| Helm and GitOps | Release history, Argo CD and Flux | Revision history and diffs, Argo CD and Flux |
| Cluster changes | Read-only | Read-only by default, with opt-in actions |
| Imported kubeconfig | In memory until the window closes or disconnects | On disk in the server data directory, unencrypted |

## macOS

If 0.2.0 closes at launch, or you are upgrading from 0.1.0, quit Nodus and replace the old app with the copy from the disk image. For future updates, use **Nodus → Check for Updates**.

1. Download [Nodus 0.2.1 for Apple Silicon](https://github.com/maximmalchevsky/nodus/releases/download/v0.2.1/Nodus-0.2.1-macos-arm64.dmg) and [SHA256SUMS](https://github.com/maximmalchevsky/nodus/releases/download/v0.2.1/SHA256SUMS) into the same folder.
2. Run `shasum -a 256 -c SHA256SUMS` in that folder. Once the checksum matches, open the disk image and drag Nodus to Applications.
3. Press `⌘O` to choose a kubeconfig. Review the API server address and context. If your account has limited access, select a specific namespace.

The app is ad hoc signed. It has no Developer ID signature or Apple notarization, so macOS may block the first launch. You can also [build from source](docs/macos.md#build-and-test).

Use a kubeconfig up to 2 MiB with an HTTPS endpoint and an inline token or client certificate and key. Nodus verifies the server certificate. External file references and `exec` authentication plugins are unsupported.

## Web console

Install the [Go version specified in go.mod](go.mod). The repository includes the compiled web interface.

```sh
git clone https://github.com/maximmalchevsky/nodus.git
cd nodus
go run ./cmd/nodus
```

Open [127.0.0.1:8080](http://127.0.0.1:8080) to add a connection. You can also open the [RBAC builder](http://127.0.0.1:8080/rbac) without a cluster. Choose permissions and subjects, then download the YAML to review and apply yourself.

### Try it without a cluster

In a second terminal, start the sample Kubernetes API from the `nodus` directory.

```sh
go run ./cmd/nodus-fixture --out-dir=./data/fixture \
  --diagnostic-scenarios --telemetry-scenarios --helm-scenarios --gitops-scenarios
```

Import `data/fixture/fixture-kubeconfig.yaml`, select the `nodus-fixture` context and choose the `apps` namespace. Read the previous logs for container `api` in `Pods → diag-crashloop`, check the revision history of `gateway` in Helm, or find `payments-api` in GitOps. Press `Ctrl+C` in each terminal to stop both processes.

## Access and storage

Nodus uses the Kubernetes permissions of the selected context. The web console listens on `127.0.0.1` by default and is designed for one operator. It has no built-in user login. Restrict access to `data/`, which holds imported credentials. See [server and Docker settings](docs/self-hosting.md).

## Documentation

- [macOS connections, inspector and shortcuts](docs/macos.md)
- [Web console diagnostics, Helm, GitOps, RBAC and feature flags](docs/web-features.md)
- [Self-hosting and storage](docs/self-hosting.md)
- [HTTP API and WebSocket](docs/api.md)
- [Builds, tests and pull requests](CONTRIBUTING.md)

[Report a bug](https://github.com/maximmalchevsky/nodus/issues/new) · [Release history](https://github.com/maximmalchevsky/nodus/releases)
