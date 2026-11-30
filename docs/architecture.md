# Architecture

YAHBA is a Go application with a command-line entry point in `main.go` and
commands in `cmd/`. The `run` command validates configuration, schedules work
to workers, and aggregates the resulting report.

## Execution modes

### Single process

The CLI validates a test configuration and dispatches HTTP requests to a worker
pool. Configuration and test-file parsing live under `internal/config/` and
`internal/tui/`; request execution is in `internal/worker/`, and output
formatting is in `internal/report/`.

### Distributed

In distributed mode, a coordinator accepts test submissions and coordinates
agents. The shared request and status types are in `internal/api/`; the
coordinator, agent, and HTTP client implementations are in
`internal/coordinator/`, `internal/agent/`, and `internal/client/`.

### Kubernetes operator

The operator watches `YahbaRun` resources, creates per-run Kubernetes
workloads, monitors execution, and records a bounded result summary in
resource status. API types are under `api/v1alpha1/`, reconciliation is under
`internal/operator/`, and installable manifests are under `deploy/`.

## Repository map

| Path | Responsibility |
| --- | --- |
| `cmd/` | CLI commands and flags |
| `internal/config/` | Runtime configuration and validation |
| `internal/worker/` | HTTP request workers |
| `internal/coordinator/`, `internal/agent/`, `internal/client/` | Distributed execution |
| `internal/report/` | Result aggregation and output |
| `api/v1alpha1/`, `internal/operator/` | Kubernetes API and reconciliation |
| `deploy/` | CRD, RBAC, operator deployment, and examples |
| `examples/` | Sample test definitions |
