# Nodus HTTP API and WebSocket

**English** · [Русский](api-v1.md)

[Home](../README.md) · [Server setup](self-hosting.md) · [Route definitions](../internal/httpapi/routes.go)

The browser and server share an origin. Routes below are relative to `/api/v1`. JSON fields use camelCase. Start with a local [sample cluster](../README.md#try-it-without-a-cluster) to test integrations without real credentials.

## Session and import

1. Request `GET /session`. Keep the returned `csrfToken` in memory and let the browser store the HttpOnly `nodus_session` cookie. The cookie identifies a browser session. It does not authenticate a user.
2. Send the cookie and `X-CSRF-Token` on POST, PUT and DELETE requests. Use an allowed Host and Origin. Never forward cookies or CSRF tokens to a cluster.
3. POST a kubeconfig to `/imports/upload` as raw `application/yaml` up to 2 MiB. Alternatively, list `GET /mounts` and POST `{"mountId":"..."}` to `/imports/mount`.
4. Inspect the preview's contexts, API endpoints, TLS and authentication settings. Commit a supported context with `POST /imports/:id/commit`, using the temporary import ID. Use the resulting cluster ID for resource requests.

Deleting a connection with `DELETE /clusters/:id` removes local connection data and stops its streams. It does not delete the Kubernetes cluster.

## Read resources

| Request | Result |
|---|---|
| `GET /health` | Server health |
| `GET /capabilities` | Available server features |
| `GET /clusters` | Saved connection summaries |
| `GET /clusters/:id/resources/pods?namespace=apps` | Page of Pods in `apps` |
| `GET /clusters/:id/resources/pods/apps/:name/yaml` | YAML for one Pod |
| `GET /clusters/:id/health-summary` | Health findings and source availability |
| `GET /clusters/:id/helm?namespace=apps` | Helm releases |
| `GET /clusters/:id/helm/apps/:name` | Revision history |
| `GET /clusters/:id/gitops?namespace=apps` | Controller status and per-kind availability |

Follow the opaque `continue` token until it is empty. Keep the scope unchanged and retain the list's `resourceVersion` for watches. For namespaced lists, omitting the namespace or using `*` requests all namespaces. Use a specific namespace for a single namespaced object and `_cluster` for a cluster-scoped object.

An empty list and a denied request have different meanings. On HTTP 403, inspect `error.source` when present. It distinguishes Kubernetes permissions from session and Nodus restrictions. Do not retry a write with an unknown outcome before checking the current state.

## Watch a list

Connect to `/api/v1/ws` with the session cookie and an allowed Origin. Use one socket per browser tab. Replace the sample cluster ID and resource version with values from the list request.

```json
{
  "type": "subscribe",
  "subscriptionId": "s1",
  "generation": 1,
  "topic": "resources",
  "clusterId": "cluster-id",
  "resource": "pods",
  "namespace": "apps",
  "resourceVersion": "list-resource-version"
}
```

Ignore events from earlier generations when switching scopes. Send `{"type":"unsubscribe","subscriptionId":"s1"}` when leaving the list. On reconnect or `resync-required`, fetch a fresh list and subscribe again. A `log-gap` indicates missing log lines.

See the [web guide](web-features.md) for action flags and the [detailed protocol reference in Russian](api-v1.md) for message formats, limits and resource-specific rules.
