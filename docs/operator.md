# Kubernetes operator

The operator runs finite distributed tests from namespaced `YahbaRun` custom
resources. It creates a coordinator and a fixed agent pool for each run,
records a bounded summary in `.status.summary`, and cleans up the run's
workloads after completion.

## Build and install

Build the container image and publish it to a registry accessible by the
cluster:

```bash
make docker-build IMAGE=ghcr.io/your-org/yahba:tag
docker push ghcr.io/your-org/yahba:tag
```

Set the operator image in `deploy/manager/deployment.yaml` and update the
example resource's image, then install the CRD, RBAC, and operator:

```bash
kubectl apply -k deploy
```

Apply the sample after updating its target and image:

```bash
kubectl apply -f deploy/examples/yahbarun.yaml
kubectl get yahbaruns
kubectl get yahbarun example-check -o yaml
```

## Inputs and limits

`YahbaRun` configures the target and test parameters. Sensitive request headers
and `POST`/`PUT` bodies are referenced from Kubernetes Secrets in the same
namespace; do not put credentials in the custom resource. The operator
requires permission to read those Secrets.

Current limits cap request rate at 1000 RPS and agent count at 32. Full
per-request reports are not stored in the custom resource.

## Network security

The coordinator/agent control API currently uses in-cluster HTTP without
authentication or TLS. Run it only in a trusted cluster network. Restrict
access to the control-plane service and allow the operator to test only
authorized targets.

For design context and implementation status, see
[`KUBERNETES_OPERATOR_PLAN.md`](../KUBERNETES_OPERATOR_PLAN.md).
