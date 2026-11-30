# Usage

## CLI

Build and run from the repository root:

```bash
go build -o yahba .
./yahba run --url=http://localhost:8080 --requests=100 --rps=10
```

Common options include `--method`, `--headers`, `--body`, `--timeout`,
`--workers`, `--keep-alive`, `--http2`, `--compression`, `--format`, and
`--out`. Use `yahba run --help` for the complete flag list and defaults.

When using `--insecure`, TLS certificate verification is disabled. Use it only
when that tradeoff is intentional.

## Test definition files

Use `--file-name` to run a YAML file containing one or more request entries:

```bash
yahba run --file-name=examples/requests.yaml
```

An entry can define its URL, HTTP method, headers, body, request rate, request
count, and an optional `depends_on` relationship. Entries run in dependency
order; cycles are invalid. See
[`examples/requests.yaml`](../examples/requests.yaml) for the repository's sample.

## Output

Choose `raw`, `json`, or `yaml` with `--format`. Results are written to stdout
by default; use `--out=file --filename=results.json` to save a report.

## Responsible testing

Only direct load tests at systems you own or have explicit permission to test.
Start with a low request count and rate, monitor the target, and increase load
gradually. Distributed execution and the operator can generate substantial
traffic.
