# YAHBA Kubernetes Operator Plan

## Goal

Run YAHBA's existing distributed load tests through a Kubernetes API. A user
creates a `YahbaRun`; the operator provisions and observes the coordinator and
agents, then reports the run outcome.

The implementation branch is `feat/kubernetes-operator`, based on
`origin/wip/distributed-load-testing`.

## V1 scope

- One `YahbaRun` represents one finite test run.
- Each run owns one coordinator and a fixed number of agent pods.
- The operator submits the test once, observes progress, records the outcome,
  and removes the run's workloads after completion or failure.
- Start with the test options supported by the existing distributed API.
- No scheduled runs, shared agent pools, autoscaling, or automatic replay of a
  run in V1.
- Keep credentials in Kubernetes Secrets, not in the custom resource or logs.
- Keep only a bounded summary in resource status; full per-request reports can
  be large and should not be stored in an etcd-backed custom resource.

## Work items

### 1. Make the distributed runtime operator-ready

- [ ] Let the coordinator listen on a configurable address reachable through a
  Kubernetes Service; do not bind only to `127.0.0.1`.
- [ ] Add health/readiness endpoints and graceful HTTP server shutdown.
- [ ] Make test submission idempotent using a caller-provided run key (the
  `YahbaRun` UID). Repeated submissions with the same key must return the same
  test rather than schedule duplicate traffic.
- [ ] Define and implement agent/coordinator failure behavior. For V1, prefer
  marking a run failed after coordinator state is lost rather than silently
  replaying it.
- [ ] Add focused tests for network binding, health, shutdown, idempotency, and
  agent registration/completion.

### 2. Define the Kubernetes API

- [ ] Use Kubebuilder/controller-runtime to scaffold one `YahbaRun` API and
  controller; defer OLM packaging and admission webhooks.
- [ ] Define `spec` for the supported test configuration and fixed agent count.
- [ ] Reference Secrets for sensitive headers or other credentials.
- [ ] Define `status` phases and conditions (for example Pending, Starting,
  Running, Succeeded, Failed), observed agent count, timestamps, failure
  details, and a bounded report summary.
- [ ] Decide what happens on deletion and coordinator/agent pod restarts.
- [ ] Generate and check in CRD, RBAC, and deployment manifests.

### 3. Reconcile one run end to end

- [ ] Create one coordinator workload and a per-run Service.
- [ ] Create the requested agent workload, configured to connect to that
  Service.
- [ ] Wait until the coordinator and expected agents are ready before
  submitting the test.
- [ ] Submit using the idempotency key, poll status, and update the
  `YahbaRun` status without blocking a reconcile loop.
- [ ] Handle cancellation/deletion, timeouts, partial failures, and cleanup;
  use owner references and a finalizer where cleanup requires coordination.
- [ ] Store only summary results in status. Decide on an artifact destination
  for full reports before promising full-report retention.

### 4. Package and document

- [ ] Build and publish a multi-architecture operator image.
- [ ] Provide installable manifests and an example `YahbaRun`.
- [ ] Document required permissions, resource sizing, supported test options,
  limits, and report behavior.

### 5. Verify the user workflow

- [ ] Unit-test validation and coordinator idempotency.
- [ ] Test reconciliation with controller-runtime's envtest.
- [ ] Add a Kind integration test: install the operator, create a `YahbaRun`
  against an in-cluster test target, verify terminal status/report, and verify
  owned workloads are cleaned up.
- [ ] Validate configurable limits on agent count and total request rate, and
  document that runs must target systems the user is authorized to test.

## Suggested first slice

Complete item 1 before scaffolding the controller. It fixes the current
localhost-only coordinator binding and makes run submission safe when the
controller retries reconciliation. Then implement the smallest `YahbaRun`
spec/status and reconcile a single run to completion.
