# Web console guide

**English** · [Русский](web-features.ru.md)

[Home](../README.md) · [Server setup](self-hosting.md) · [API](api.md) · [RBAC builder](#build-rbac-yaml) · [Helm](#helm) · [GitOps](#gitops)

Use `⌘K` or `Ctrl+K` to jump to a resource, reopen a recent object or find actions for the current Pod. When changing clusters, check the namespace and filters before continuing. Saved list views are local to the browser.

## Investigate a restart

1. Open **Cluster health** and select a namespace. Filter the list of problems and Pod restarts. Refresh to compare two checks. Sources with incomplete results are excluded from the comparison.
2. Open a Pod. Check the container and init container states, exit codes, waiting reasons and last termination. Look for an explicit `OOMKilled` reason before attributing an exit to memory pressure.
3. Compare the Events timeline with the current and previous container logs. A log gap means some lines were missed. The Deployment view can combine logs from up to four Pods.
4. Follow a Deployment to its ReplicaSets and Pods. For traffic issues, trace Ingress → Service → Pods. The incidents view groups related symptoms across workloads and storage.

Enable notifications per connection with the bell in the toolbar. While the tab is visible, the console checks health once a minute. The first successful check establishes a baseline. The browser remembers which connections to watch. Notification history lasts only for the current tab.

## Inspect and compare

- **API catalog** groups discovered resources by API group. Inspect CRD versions and OpenAPI schemas, then open instances. CRD definitions are read-only. Instance changes require resource actions.
- **YAML** compares objects of the same kind within a cluster, except Secrets and generic catalog resources. For supported kinds, save snapshots in the inspector and compare them before reloading the tab. Pod and Secret snapshots are excluded. Other configurations can still contain sensitive data.
- **Secrets** show key names in lists, details and watch events. The server removes values and annotations from these representations. Treat any explicitly revealed data as sensitive.
- **Fleet** compares two Deployments across connections. The overview needs list access to Nodes, Pods, Deployments and Services. Environment mappings store pairs of cluster IDs and namespaces locally. Comparisons exclude Secrets.
- **YAML checks** validate a single document up to 256 KiB against discovered API versions and kinds. Draft checks cover Deployment, StatefulSet, Service and ConfigMap. A check does not apply the draft.

## Build RBAC YAML

Open `/rbac` from Connections or the command palette. The builder runs in the browser without a Kubernetes connection. Export a role, a binding to an existing role, or both.

| Scope | Role | Binding |
|---|---|---|
| One namespace | Role | RoleBinding |
| Reusable role granted in one namespace | ClusterRole | RoleBinding |
| Cluster-wide | ClusterRole | ClusterRoleBinding |

1. Set the scope, name and namespace where applicable. A blank binding name defaults to the role name.
2. Start with a preset for Pod logs, application viewing or scaling. Adjust individual verbs in the permissions table. For a CRD, use the API group without its version and the plural resource name.
3. Add users, groups or ServiceAccounts. Check the ServiceAccount namespace carefully when granting access across namespaces.
4. Review the YAML, copy it or download it. Two documents are separated by `---`. Leaving the page clears the draft. Validate and apply the result yourself.

For example, to let `ops/log-agent` read Pod logs in `apps`, create a Role and RoleBinding in `apps`, pick the Pod logs preset and add ServiceAccount `log-agent` from `ops`. The Role grants `get` and `list` on `pods` and `get` on `pods/log`.

The builder uses explicit permissions without wildcards. It does not look up existing roles, subjects or CRDs. To examine existing bindings, use the RBAC explorer with an exact user, group or ServiceAccount name and a namespace.

## Helm

Nodus reads `helm.sh/release.v1` Secrets labeled `owner=helm`. You need permission to list Secrets in the selected scope. If cluster-wide access is denied, choose one namespace. ConfigMap and SQL storage backends are unsupported.

Release history works without the Helm CLI. Values and manifests require explicit disclosure, a separate read and identity checks. The view clears disclosed content after 30 seconds, on navigation, or when the tab is hidden. You can compare values or manifests across revisions.

Install, upgrade, rollback and uninstall require Helm 4 and both `--enable-resource-actions` and `--helm-binary=/absolute/path/to/helm`. Review the dry run and confirm the exact release name within two minutes. Installation accepts a self-contained local `.tgz` up to 1 MiB and optional values up to 64 KiB. Upgrades reuse existing values. Rollbacks create a new revision and uninstall keeps history.

## GitOps

Inspect Argo CD Applications and Flux Kustomizations, HelmReleases and GitRepositories. Discovery and list permissions determine which resources are visible. Missing controllers, denied requests and unavailable APIs are reported independently.

With `--enable-resource-actions` and Kubernetes get and patch permissions, preview an action and confirm the name within two minutes.

- **Argo CD** supports refresh and a restricted sync for an eligible OutOfSync application with a single non-Helm source, a full commit hash and no stale or active operation. Sync disables pruning and forced hooks. Controller hooks may still run.
- **Flux** supports reconcile and suspend for active resources and resume for suspended resources.

## Capacity, storage and policies

| View | What to check |
|---|---|
| Capacity | Node allocatable resources and effective Pod requests and limits. Requires cluster-wide list access to Nodes and Pods. |
| Storage | Follow PVC → PV → StorageClass and consuming Pods. A verified link requires matching references in both directions. |
| Budget and usage | Inspect ResourceQuotas, LimitRanges and workload references to ConfigMaps, Secrets and PVCs in one namespace. |
| Schedules and HPA | Trace CronJobs to Jobs and inspect autoscaler targets, replicas and conditions. |
| Resilience and maintenance | Check readiness probes, Pod placement, disruption budgets and local volumes before node maintenance. This view does not drain nodes. |
| NetworkPolicy | Inspect declared selectors and trace TCP rules. Unknown results can indicate missing data, host networking or IP blocks. This is a static analysis without a network probe. |

## Optional server flags

Pass these options to `go run ./cmd/nodus` at startup. See [server setup](self-hosting.md) and [fixture scenarios](../CONTRIBUTING.md#test-without-a-cluster).

| Flag | Behavior |
|---|---|
| `--enable-resource-actions` | Enables supported writes, including manual Jobs from CronJobs, Deployment rollback and bulk scale or restart for up to ten Deployments or StatefulSets. |
| `--enable-exec` | Pod shell access on a trusted loopback server. Requires Pod read and exec permissions, WebSocket v5 and a shell in the container. Up to four sessions, 15 minutes each. |
| `--enable-port-forward` | Local TCP forwarding to a Pod or a selected ready Pod behind a Service. Run the server directly outside Docker. A forward survives tab closure for up to an hour. Local connections to the port do not require a web session. |
| `--prometheus-service=namespace/service:port` | CPU and memory history for Pods and Nodes over 1, 6 or 24 hours via the Kubernetes service proxy. Gaps remain visible. |
| `--loki-service=namespace/service:port` | Searches logs in one namespace after checking namespace-wide access to `pods/log`. Search text can appear in proxy logs. |

Both monitoring integrations require `get` on `services/proxy`. Nodus uses fixed Prometheus queries. Loki requires the labels `namespace`, `pod` and `container`. Nodus keeps no local log archive.

Protected connections block new write previews, applies, terminals and port forwards. Bulk operations run sequentially without rolling back earlier successes. If an action reports an unknown outcome, refresh before retrying. The local audit log keeps the last 500 entries per connection and is removed with it.
