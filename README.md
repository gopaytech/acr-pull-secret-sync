# acr-pull-secret-sync

Keeps an image pull secret for an **Alibaba Cloud Container Registry Enterprise Edition (ACR EE)** instance fresh in your Kubernetes namespaces.

ACR EE gives out temporary login passwords through the `GetAuthorizationToken` API. Each password is valid for **1 hour**. This tool calls the API on a timer and writes a `kubernetes.io/dockerconfigjson` secret into every namespace you select, so your pods can pull from ACR on any Kubernetes cluster, not only on ACK.

- A small Go binary on a distroless image. No shell, no `aliyun` CLI, no package install at start.
- Runs as non-root (UID 65532) with a read-only root filesystem and no capabilities, so it passes common admission policies (Pod Security `restricted`, Kyverno, Gatekeeper).
- Fills new namespaces as soon as they appear, not only on the next refresh.
- Never overwrites a secret it did not create, unless you allow it.

## How it works

1. On start, and then every `REFRESH_INTERVAL` (default 30m), it calls `GetAuthorizationToken` for your instance.
2. It builds one `.dockerconfigjson` with the temporary user and password for every registry hostname you list.
3. It lists namespaces, keeps the ones that match `NAMESPACE_INCLUDE` and do not match `NAMESPACE_EXCLUDE`, and creates or updates the secret in each.
4. A namespace watch writes the secret into a new namespace right away.

Secrets it owns carry the label `app.kubernetes.io/managed-by=acr-pull-secret-sync` and the annotation `acr-pull-secret-sync/token-expiry`.

## Install with Helm

```bash
helm repo add acr-pull-secret-sync https://gopaytech.github.io/acr-pull-secret-sync/charts/releases
helm install acr-pull-secret-sync acr-pull-secret-sync/acr-pull-secret-sync \
  --namespace acr-pull-secret-sync --create-namespace \
  --set acr.region=ap-southeast-5 \
  --set acr.instanceId=cri-xxxxxxxx \
  --set 'acr.registries[0]=example-registry.ap-southeast-5.cr.aliyuncs.com' \
  --set credentials.existingSecret=acr-credentials
```

The image is `ghcr.io/gopaytech/acr-pull-secret-sync` (amd64 and arm64).

The credentials Secret holds an AccessKey pair:

```bash
kubectl -n acr-pull-secret-sync create secret generic acr-credentials \
  --from-literal=ALIBABA_CLOUD_ACCESS_KEY_ID=<id> \
  --from-literal=ALIBABA_CLOUD_ACCESS_KEY_SECRET=<secret>
```

Then reference the secret in your pods:

```yaml
spec:
  imagePullSecrets:
    - name: acr-pull-secret
```

See [values.yaml](charts/acr-pull-secret-sync/values.yaml) for every option.

## Credentials

The tool uses the Alibaba Cloud [default credential chain](https://github.com/aliyun/credentials-go), so any of these work:

| Method | How |
|---|---|
| AccessKey pair | `ALIBABA_CLOUD_ACCESS_KEY_ID` and `ALIBABA_CLOUD_ACCESS_KEY_SECRET` (chart: `credentials.existingSecret`) |
| RRSA (ACK) | Annotate the service account and set the RRSA env vars with `extraEnv` |
| ECS RAM role | Nothing to set; the node's instance role is used |

The RAM identity only needs `cr:GetAuthorizationToken`. You can narrow `Resource` to your instance:

```json
{
  "Version": "1",
  "Statement": [
    {
      "Effect": "Allow",
      "Action": "cr:GetAuthorizationToken",
      "Resource": "*"
    }
  ]
}
```

## Configuration

| Variable | Required | Default | Meaning |
|---|---|---|---|
| `ACR_REGION` | yes | | Region of the instance, e.g. `ap-southeast-5` |
| `ACR_INSTANCE_ID` | yes | | Instance ID, `cri-...` |
| `ACR_REGISTRIES` | yes | | Comma-separated registry hostnames to write into the secret. Add the `-vpc` hostname too if nodes pull through it |
| `ACR_ENDPOINT` | no | `cr.<region>.aliyuncs.com` | API endpoint |
| `SECRET_NAME` | no | `acr-pull-secret` | Name of the secret in each namespace |
| `NAMESPACE_INCLUDE` | no | `.*` | Go regex; matching namespaces get the secret |
| `NAMESPACE_EXCLUDE` | no | | Go regex; matching namespaces are skipped |
| `REFRESH_INTERVAL` | no | `30m` | Between `1m` and `59m`, because the token lives 1 hour |
| `ADOPT_EXISTING_SECRETS` | no | `false` | Take over a secret with the same name that this tool did not create |
| `RUN_ONCE` | no | `false` | Sync one time and exit (for a CronJob) |
| `LISTEN_ADDR` | no | `:8080` | Serves `/healthz` and `/readyz` |
| `LOG_LEVEL` | no | `info` | `debug` logs every secret write |

Regex matching is not anchored, the same as `grep -E`. Use `^` and `$` for an exact match.

## Migrating from a script-based CronJob

If an old job already writes a secret with the same name, set `adoptExistingSecrets: true` and `secretName` to that name. The tool takes the secrets over and labels them. Then remove the old job.

## Development

```bash
make test        # go test -race ./...
make build       # bin/acr-pull-secret-sync
make lint-chart  # helm lint
make image       # docker build
```

Run locally against your current kubeconfig:

```bash
ACR_REGION=ap-southeast-5 ACR_INSTANCE_ID=cri-xxxxxxxx \
ACR_REGISTRIES=example-registry.ap-southeast-5.cr.aliyuncs.com \
NAMESPACE_INCLUDE='^my-test$' RUN_ONCE=true \
go run .
```

## Release

1. Bump `version` and `appVersion` in `charts/acr-pull-secret-sync/Chart.yaml` and `image.tag` in `values.yaml` (`0.2.0` / `v0.2.0`).
2. Run `make helm.create.releases`. It adds the new `.tgz` to `charts/releases/` and updates `index.yaml`. Commit both. GitHub Pages serves them from `main`.
3. After the commit is on `main`, push an annotated tag `vX.Y.Z`. The `release` workflow builds and pushes `ghcr.io/gopaytech/acr-pull-secret-sync:vX.Y.Z`.

## License

MIT
