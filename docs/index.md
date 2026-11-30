# YAHBA

YAHBA (Yet Another HTTP Benchmark Application) is a Go-based HTTP load-testing
tool. It supports configurable request rates and concurrency, YAML test
definitions, distributed execution, and a Kubernetes operator.

## Capabilities

- Run finite HTTP tests with configurable method, headers, body, timeout,
  workers, and request rate.
- Define multiple requests and dependencies in a YAML test file.
- Run tests across coordinator-managed agents.
- Submit namespaced `YahbaRun` custom resources to the Kubernetes operator and
  inspect their status summary.

## Get started

Install the latest published CLI:

```bash
go install github.com/rnemeth90/yahba@latest
```

Run a small test against a service you own or are authorized to test:

```bash
yahba run --url=http://localhost:8080 --requests=20 --rps=2
```

See [Usage](usage.md) for test definitions, output formats, and additional
options. See [Kubernetes operator](operator.md) for cluster deployment.

## Project links

- [Source repository](https://github.com/rnemeth90/yahba)
- [Command reference and project README](https://github.com/rnemeth90/yahba/blob/main/README.md)
- [MIT license](https://github.com/rnemeth90/yahba/blob/main/LICENSE)
