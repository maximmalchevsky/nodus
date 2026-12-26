# Nodus for macOS

**English** · [Русский](macos.ru.md)

[Home](../README.md) · [Web console](web-features.md)

The native SwiftUI and AppKit client runs on macOS 14 or later. A bundled Go helper connects to Kubernetes directly. You can use the app without starting the web console.

## Install 0.2.1

Download `Nodus-0.2.1-macos-arm64.dmg` and `SHA256SUMS` from [the 0.2.1 release](https://github.com/maximmalchevsky/nodus/releases/tag/v0.2.1) on an Apple Silicon Mac. From the download directory, run the following check.

```sh
shasum -a 256 -c SHA256SUMS
```

If the checksum matches, open the disk image and drag Nodus to Applications. This build is ad hoc signed, without a Developer ID signature or Apple notarization. macOS may block the first launch.

## Settings and updates in 0.2.1

If 0.2.0 closes at launch, or you are upgrading from 0.1.0, quit Nodus and replace the old application with the copy from the disk image. Launch Nodus from Applications.

Open **Nodus → Settings** with `⌘,` or the gear on the welcome screen. **General** controls the appearance (system, light or dark) and the resource list opened after connecting. These choices persist across launches.

Use **Nodus → Check for Updates** for a manual check. **Settings → Updates** shows the installed version and lets you opt into daily checks while Nodus is running. You choose when to install an update and restart. Reopen your kubeconfig after restarting.

The updater uses [Sparkle](https://sparkle-project.org/documentation/) to check the latest stable GitHub release. Sparkle verifies the signatures on the update feed and disk image.

## Connect

Press `⌘O` and select a kubeconfig up to 2 MiB. Check the context and API address. Nodus requires HTTPS with server certificate verification and either an inline token or an embedded client certificate and key. File references and `exec` plugins are unsupported.

The window keeps the kubeconfig in memory until you disconnect or close it. It passes the configuration to the bundled helper over standard input for each request. The app does not import it into the web console's storage.

Choose a namespace from the list or enter one manually. If your account cannot list namespaces, the sidebar can suggest names from loaded resources. This fallback list may be incomplete. The selection persists as you switch between resource kinds. Nodes, Namespaces and PersistentVolumes are cluster-wide.

The first list request starts immediately. During the first five seconds, Nodus can retry transient network errors. It stops on TLS, configuration, authentication and permission errors. Switching scope or disconnecting cancels pending requests and retries.

## Inspect resources in 0.2.1

| Group | Resources |
|---|---|
| Workloads | Pods, Deployments, ReplicaSets, StatefulSets, DaemonSets, Jobs, CronJobs |
| Network and configuration | Services, Ingresses, NetworkPolicies, ConfigMaps, Secrets |
| Cluster and storage | Nodes, Namespaces, Events, PersistentVolumeClaims, PersistentVolumes |

Select a row and open the inspector. YAML and related Events load on demand using the object's UID. YAML is limited to 2 MiB. Secret values are redacted. ConfigMap and Secret lists show key names only.

For a restarting Pod, inspect the container and init container states, last termination and conditions. Check for `CrashLoopBackOff` or `OOMKilled`. Select a container in Logs and request the current or previous run. Nodus requests the last 200 lines, capped at 1 MiB for current logs and 512 KiB for previous logs. Previous logs require a prior run.

## Helm and GitOps

- **Helm** shows releases, chart and app versions, status and revision history. Choose a namespace where you can list Secrets. Nodus reads records labeled `owner=helm` and reports skipped records. No Helm installation is required.
- **GitOps** shows Argo CD Applications and Flux Kustomizations, HelmReleases and GitRepositories. Filter by controller and namespace, then inspect an object's status and conditions. If one resource kind is inaccessible, the others remain visible.

The native client keeps release values and manifests hidden. Use the [web console](web-features.md#helm) for revision comparisons and cluster actions.

## Monitoring and discovery

These features are available in the 0.4.0 source build. The 0.2.1 download predates them.

| To investigate | Where to start |
|---|---|
| Repeated restarts | Open **Monitoring → Health** for cluster-wide issues and restart counts. In **Incidents**, select a group to inspect the affected objects, scheduling details and recent events. |
| CPU and memory | Select a Pod or Node and open **Metrics** in the inspector. Each refresh reads a sample from the Kubernetes Metrics API. Missing values appear as a dash. |
| Certificate expiry | Choose a namespace in **Certificates**. The dates come from cert-manager. An Ingress link indicates a shared TLS Secret reference. Nodus does not probe the live site. |
| Custom resources | Search **Cluster → API Catalog** by kind or group. Choose **Browse** to list object metadata. Open the schema tab to see versions and required fields. Listing instances and reading the CRD require separate permissions. |
| Resource relationships | Choose a namespace in **Cluster → Topology**. Select a row and open the inspector with `⌥⌘I`. Follow links between Ingress, Service and Pod or between Deployment, ReplicaSet and Pod. |

Topology uses owner references and Ingress backends. A Service links to a Pod only when an EndpointSlice identifies both. Readiness reflects the endpoint condition. If a source is unavailable, the view can omit links even when traffic is flowing.

## Keyboard shortcuts

| Shortcut | Action |
|---|---|
| `⌘O` | Open a kubeconfig |
| `⌘F` | Search the loaded list |
| `⌘R` | Refresh the current list |
| `⌥⌘I` | Toggle the inspector |

Search only covers loaded objects. Lists indicate truncation. Pod, Deployment, Node and namespace discovery requests are capped at 2,000 items.

## Build and test

Install [Go](../go.mod) and Xcode 26 with Swift 6 and the macOS 26 SDK. From the repository root, run either command.

```sh
make -C macos run
make -C macos test
```

The `run` target builds and opens the locally signed `macos/dist/Nodus.app`. The `test` target verifies the bundle signature and runs Go and Swift tests against a temporary Kubernetes API on loopback. It does not need your kubeconfig.

Open `macos/Package.swift` in Xcode to edit the app. Launch the bundle built by Make because `swift run` alone does not embed `nodus-mac-helper`.
