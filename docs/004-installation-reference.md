# Installation reference

The [installation guide](000-getting-started.md) pins the chart and image to a
published release. To render or install from a checkout, use
`./charts/rstream-operator` as the chart argument, omit the OCI `--version`
flag, and set `image.repository` and `image.tag` to the intended image.

## Helm values

| Value | Chart default | Effect |
| --- | --- | --- |
| `image.repository`, `image.tag` | `rstream/rstream-operator`, `latest` | Manager and default agent image. Use the reviewed release tag for a reproducible install. |
| `image.pullPolicy` | `IfNotPresent` | Manager image pull policy. Managed agents use `IfNotPresent`. |
| `agent.image.repository`, `agent.image.tag` | Empty, empty | Set the agent repository to select a separate image. Its tag falls back to the manager tag when omitted. `RstreamTunnel.spec.agent.image` takes precedence for an individual tunnel. |
| `imagePullSecrets` | Empty list | Registry credentials for the manager Pods. Managed agents get their own ServiceAccount in the tunnel namespace. |
| `replicaCount`, `leaderElection.enabled` | `1`, `true` | Manager replicas and lease-based leadership. Keep leader election enabled when running multiple manager replicas. |
| `metrics.bindAddress` | `:8080` | Manager metrics listener. Use `"0"` to disable it. |
| `health.bindAddress` | `:8081` | Manager health and readiness listener. Keep port 8081 with the stock chart probes. |
| `resources` | Requests 50m CPU and 128Mi memory, limit 512Mi memory | Manager Pod resource settings. Set `spec.agent.resources` on each tunnel to change its agent resources. |
| `nodeSelector`, `tolerations`, `affinity` | Empty | Manager scheduling settings. |
| `podAnnotations`, `podLabels` | Empty | Manager Pod metadata. |
| `securityContext`, `containerSecurityContext` | Non-root, RuntimeDefault seccomp, read-only container filesystem, no added privileges | Manager Pod and container security settings. |
| `nameOverride`, `fullnameOverride` | Empty | Overrides used to name and label chart resources. |

The full [values file](../charts/rstream-operator/values.yaml) is packaged with
the chart. Helm installs the CRDs from `crds/`. If CRDs are managed separately,
use Helm's `--skip-crds` on installation. The chart's `installCRDs` value has
no effect.

## Manager and agent options

Helm sets manager flags. Use these options when running a binary directly or
reading the arguments on an installed Pod.

| Process | Option | Binary default |
| --- | --- | --- |
| Manager | `--agent-image` | `RSTREAM_AGENT_IMAGE` when set, otherwise `ghcr.io/rstreamlabs/rstream-operator:latest`. Helm passes the configured agent image explicitly. Use the published Docker Hub image for a standalone release install. |
| Manager | `--leader-elect` | `false`. Helm enables it by default. |
| Manager | `--metrics-bind-address`, `--health-probe-bind-address` | `:8080`, `:8081` |
| Manager | `--zap-devel`, `--zap-encoder`, `--zap-log-level`, `--zap-stacktrace-level`, `--zap-time-encoding` | Production logging uses JSON, info level, error stack traces, and epoch timestamps. |
| Manager, agent | `--kubeconfig` | Empty. Use a kubeconfig when running outside Kubernetes. |
| Agent | `--config`, `--health-bind-address` | `/etc/rstream-agent/config.yaml`, `:8081` |

| Environment variable | Scope |
| --- | --- |
| `KUBECONFIG` | Selects the kubeconfig file for Helm and kubectl. Set it explicitly when using a dedicated local cluster. |
| `RSTREAM_AGENT_IMAGE` | Standalone manager fallback for the default agent image. `--agent-image` takes precedence. |
| `RSTREAM_AUTHENTICATION_TOKEN` | Injected into token-authenticated agent Pods from `spec.tokenSecretRef`. |
| `RSTREAM_PROXY_USERNAME`, `RSTREAM_PROXY_PASSWORD` | Injected into agent Pods when the corresponding proxy Secret references are configured. |
| `RSTREAM_AGENT_POD_NAME`, `RSTREAM_AGENT_POD_NAMESPACE` | Injected from the agent Pod metadata. |

Set credentials through `RstreamConnection` Secret references when using the
Operator. See [Architecture and credentials](002-architecture.md).

## Upgrade or remove the chart

Changing the agent image replaces its Pod using the `Recreate` strategy.
Expect a break in forwarding for each affected tunnel. Before you start,
record the working revision from `helm history rstream-operator -n rstream-system`,
the chart values you need to keep, and a successful request through each
affected route.

### Check the resource definitions

Review the [release notes](https://github.com/rstreamlabs/rstream-operator/releases)
and compare the target CRDs with the installed definitions. Helm leaves
existing CRDs in place. If only descriptions or generator annotations
changed, as between 0.6.2 and 0.6.3, skip the CRD update.

For a required schema change, set `OPERATOR_VERSION` to the target release.
Check compatibility with existing resources and the rollback version.
Validate the change on the cluster before applying it.

```sh
helm show crds oci://ghcr.io/rstreamlabs/rstream-operator --version "$OPERATOR_VERSION" \
  > rstream-operator-crds.yaml
kubectl apply --server-side --dry-run=server -f rstream-operator-crds.yaml
```

Stop on error. For a [field ownership conflict](https://kubernetes.io/docs/reference/using-api/server-side-apply/#conflicts),
agree on the update with the CRD owner. After a successful dry run,
apply the reviewed definitions with `kubectl apply --server-side -f rstream-operator-crds.yaml`.

### Verify the manager and agents

Run the [install command](000-getting-started.md#install-a-stable-release)
with the target chart and image version and your reviewed overrides.
[Verify the manager rollout](000-getting-started.md#verify-the-installation).
Helm can finish while an existing tunnel still runs its previous agent.

For each affected tunnel, wait for the intended image **before** checking
the Deployment rollout. This example uses the [sample tunnel](001-first-tunnel.md)
and the chart's default image repository. Adjust `expected` for an
[agent image override](#helm-values). Stop if any command fails or the
Deployment name is empty.

```sh
expected="rstream/rstream-operator:$OPERATOR_VERSION"
deployment=$(kubectl -n rstream-demo get rstreamtunnel web -o jsonpath='{.status.agentDeployment}')
kubectl -n rstream-demo wait "deployment/$deployment" \
  --for="jsonpath={.spec.template.spec.containers[0].image}=$expected" --timeout=180s
kubectl -n rstream-demo rollout status "deployment/$deployment" --timeout=180s
kubectl -n rstream-demo wait --for=condition=Ready rstreamtunnel/web --timeout=120s
```

Repeat the [request through the tunnel](001-first-tunnel.md#4-verify-http-forwarding).
If a check fails or the response differs, [inspect the tunnel](005-troubleshooting.md)
before continuing.

### Roll back a release

If the target fails and the previous release supports the installed CRDs,
set `revision` to the recorded Helm revision number and run the following
command. The CRDs stay in place.

```sh
helm rollback rstream-operator "$revision" -n rstream-system --wait --timeout 3m
```

Restore `OPERATOR_VERSION` to the previous version and repeat the
[agent and route checks](#verify-the-manager-and-agents) with the previous
image settings.

### Remove the chart

Delete the tunnels while the manager is still running before uninstalling
the release.

```sh
helm uninstall rstream-operator --namespace rstream-system
```

Helm preserves the CRDs and existing custom resources during uninstall. Removing
the CRDs separately deletes their corresponding custom resources across the
cluster.
