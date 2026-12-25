# RBAC Subject Explorer

## Overview

The RBAC subject explorer adds an independent, read-only subject projection to the `/c/:id/access` view and exposes it over:

```
GET /api/v1/clusters/:id/rbac-explorer?namespace=<target>&kind=<User|Group|ServiceAccount>&name=<exact>[&subjectNamespace=<ns>]
```

It does not depend on listing Pods in the target namespace and remains usable when a namespace has no Pods or when `pods` `list` returns `403`.

## Request Parameters & Validation

- `namespace` (required, single value): target DNS-1123 label. Used for `RoleBinding` lookup and scope labeling.
- `kind` (required, single value): exact `User`, `Group`, or `ServiceAccount`.
- `name` (required, single value): exact subject identity. No leading/trailing whitespace, control characters, or wildcard expansion.
  - `ServiceAccount`: valid DNS-1123 subdomain (max 253 bytes).
  - `User` / `Group`: non-empty exact string (max 512 bytes).
- `subjectNamespace` (optional, single non-empty value):
  - Only allowed when `kind=ServiceAccount`; rejected with `400 INVALID_REQUEST` for `User` or `Group`.
  - Defaults to `namespace` when omitted.
  - May differ from `namespace` to inspect a cross-namespace ServiceAccount's bindings in the target namespace and cluster-wide.
- Duplicate query parameters for any field are rejected with `400 INVALID_REQUEST` before contacting Kubernetes.
- Responses always set `Cache-Control: no-store`.

## Matching Semantics

- **Exact `ServiceAccount` `(subjectNamespace, name)`**:
  - Explicit `ServiceAccount` subjects (in a `RoleBinding`, an empty subject namespace defaults to the target `namespace`, not `subjectNamespace`; in a `ClusterRoleBinding`, an empty subject namespace never matches).
  - Canonical `User` alias `system:serviceaccount:<subjectNamespace>:<name>`.
  - Built-in Kubernetes ServiceAccount groups: `system:authenticated`, `system:serviceaccounts`, and `system:serviceaccounts:<subjectNamespace>`.
- **Exact `User` `name`**:
  - Explicit `User` subjects matching `name`.
  - If `name` matches `system:serviceaccount:<saNS>:<saName>`, also resolves matching `ServiceAccount` subjects and that ServiceAccount's built-in groups.
  - Arbitrary/external group memberships (OIDC, X.509 `O=`, webhook authenticators) are **not** inferred.
- **Exact `Group` `name`**:
  - Explicit `Group` subjects matching `name`. No transitive expansion is inferred.
- **Scope & `nonResourceURLs`**:
  - `RoleBinding` entries are always projected as `scope: "namespace"` even when referencing a `ClusterRole`.
  - `nonResourceURLs` on a `ClusterRole` bound via a `RoleBinding` are **not** projected as granted rules; `ignoredNonResourceRules` records the count.
  - `ClusterRoleBinding` entries are projected as `scope: "cluster"` with `nonResourceURLs` preserved.
- **Privacy & Leakage Prevention**:
  - Only `matchedVia` entries representing the queried identity (or its exact SA/User alias / built-in SA group) are returned. Unrelated subjects on the same binding are never exposed.
  - Raw Kubernetes objects, UIDs, labels, annotations, and unrelated bindings/roles are omitted.

## Uncertainty, Truncation & Disclaimers

- `sources` reports per-resource read status: `ok`, `forbidden` (HTTP 403), `unavailable`, `limit` (truncated), or `skipped` (not fetched because no matching binding referenced that kind).
- A `403` on one RBAC source returns `200 OK` with explicit source status and `partial-sources` disclaimer rather than falsely claiming no bindings or denied access.
- Bindings whose referenced `Role` or `ClusterRole` cannot be found carry `resolved: false` and `resolutionStatus: "missing"` (or `forbidden`/`unavailable`/`limit` when the role source itself failed).
- Responses are bounded by the shared access caps (`accessMaxRoleBindings`, `accessMaxClusterBind`, `accessMaxOutputBindings`, `accessMaxRoles`, `accessMaxClusterRoles`, `accessMaxRulesPerRole`, `accessMaxTotalResolvedGrants`, `accessMaxOutputBytes`). Any hit sets `truncated: true` and includes the `truncated` disclaimer.
- Malformed or unsupported `roleRef` entries are skipped and counted in `skippedRoleRefs`.
- Disclaimers (stable codes localized in EN/RU in the UI):
  - `local-projection`: declared rules projection only, not an API server allow/deny decision.
  - `no-access-review`: no `SubjectAccessReview` or `SelfSubjectAccessReview` requests are made.
  - `no-impersonation`: no impersonation headers are sent.
  - `no-arbitrary-groups`: only explicit subjects, SA↔User aliases, and built-in SA groups are matched.
  - `api-server-aggregation`: aggregated `ClusterRole` entries reflect rules currently materialized by the API server.
  - Conditional codes: `cross-namespace-subject`, `user-sa-alias`, `partial-sources`, `truncated`, `missing-role`, `skipped-role-refs`.

## UI

In `/c/:id/access`, use the **RBAC explorer** mode toggle in the page header to open the independent subject explorer, or click **Open in RBAC explorer** on a Pod's RBAC tab to prefill that Pod's ServiceAccount. Both EN and RU copy are supported along with light/dark theme tokens, keyboard navigation, and client-side filters (text, scope, wildcard, subresources, unresolved).
