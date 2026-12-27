# Development

How to build Entitybase from source, run its checks, and find your way in the repository.

## Tools

The versions are pinned in [`.tool-versions`](../.tool-versions). With [mise](https://mise.jdx.dev), install them all from the repository root:

```bash
mise install
```

The integration tests and the [Compose environment](../deploy/compose/README.md) also need Docker.

## Build

```bash
task build
```

This compiles the admin console with [Bun](https://bun.com/) and includes it in `bin/entitybase`. `go build` and `go install` alone produce a server without the console. To build the container image `entitybase:dev`:

```bash
task docker:build
```

## Run

`task run` starts the server from source with the settings in your environment. For a local server without authentication, see [Getting started](getting-started.md#try-it-in-five-minutes).

To work on the console with live reload, first start a server that includes it, as in [Add the admin console](getting-started.md#add-the-admin-console). Then, in another terminal:

```bash
task ui:dev
```

Open `http://localhost:5173/ui/`. The page forwards its requests to the admin listener on port 8081.

## Check

```bash
task check
```

This runs lint, tests, and the vulnerability scans of the server and the console. To run one part alone:

| Command | What it checks |
|---|---|
| `task test` | Go tests, including the bundled [examples](../examples/README.md) |
| `task lint` | `go vet` and `golangci-lint` |
| `task vuln` | Known vulnerabilities in the Go dependencies |
| `task ui:check` | Types, formatting, and lint of the console |
| `task ui:test` | Console tests |
| `task ui:vuln` | Known vulnerabilities in the console dependencies |
| `task test:integration` | Container image, sign-in with Authelia, and telemetry; needs Docker |

`task check` includes all of them except the integration tests.

## Repository

| Path | Content |
|---|---|
| `cmd/entitybase` | Command line |
| `internal` | Server packages |
| `ui` | Admin console |
| `docs`, `examples` | User documentation and definitions to try |
| `deploy/compose` | Local environment with an Identity Provider |
| `test/integration` | Tests that need Docker |

The definitions in `examples`, in `deploy/compose`, and the complete ones in the README and in the main guides are published by the Go tests: a change that breaks one of them fails `task test`.
