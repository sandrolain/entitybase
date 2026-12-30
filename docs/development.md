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

This compiles the admin console with [Bun](https://bun.com/) and includes it in `bin/entitybase`. `go build` and `go install` alone produce a server without the console. The guides call the published program `./entitybase`; from the repository root, use `bin/entitybase` in its place. To build the container image `entitybase:dev`:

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

## Benchmarks

The benchmarks of the store and the API are in `./internal/store/sqlite` and `./internal/api`. They create the same records on each run. The default is 10,000 records. To use another number, set `ENTITYBASE_BENCH_RECORDS`:

```bash
ENTITYBASE_BENCH_RECORDS=50000 task bench
```

To run all of them:

```bash
task bench
```

To run only some, set `BENCH` to a regular expression. To change the number of repetitions, set `COUNT`, which is 6 by default:

```bash
task bench BENCH=/publish COUNT=3
```

The API benchmark of a publication also reports `max-read-wait-ms`. It is the longest time that a concurrent read waited during the run. A high value means that readers were blocked by the publication.

To compare two versions, run the same benchmarks on the same machine, once on each commit. Save the output of each run outside the repository, then compare the files with [benchstat](https://pkg.go.dev/golang.org/x/perf/cmd/benchstat). Install it with mise, as listed in [`.tool-versions`](../.tool-versions):

```bash
git switch --detach <old-commit>
task --silent bench > /tmp/old.txt
git switch --detach <new-commit>
task --silent bench > /tmp/new.txt
benchstat /tmp/old.txt /tmp/new.txt
```

Values from different machines cannot be compared.

[CI](../.github/workflows/ci.yml) runs `task bench:smoke` only. It runs each benchmark once with 200 records. It checks that the benchmarks still run, but it does not measure speed.

## Release

A tag starts the [release workflow](../.github/workflows/release.yml), which runs every check, tries the archives and the image on each platform, and publishes them only if all of it works.

1. In [CHANGELOG.md](../CHANGELOG.md), write the section of the version, with the release date in its title: `## 1.2.0 - 2027-01-31`. A test version such as `1.2.0-rc.1` uses the section of `1.2.0`, which may still say `unreleased`.
2. Merge into `main` and wait for its checks.
3. Create the tag on that commit and push it:

   ```bash
   git tag -a v1.2.0 -m "entitybase v1.2.0"
   git push origin v1.2.0
   ```

If a job fails for a temporary reason, run the failed jobs again. Never move the tag of a published version: fix the problem and publish a new one.

To build the archives on your computer, in the ignored directory `dist/`:

```bash
task release:build VERSION=1.2.0
```

`dist/` must be empty. The same commit and tools always give identical files.

## Repository

| Path | Content |
|---|---|
| `cmd/entitybase` | Command line |
| `internal` | Server packages |
| `ui` | Admin console |
| `docs`, `examples` | User documentation and definitions to try |
| `deploy/compose` | Local environment with an Identity Provider |
| `test/integration` | Tests that need Docker |
| `tools` | Release archives and development token |

The definitions in `examples`, in `deploy/compose`, and the complete ones in the README and in the main guides are published by the Go tests: a change that breaks one of them fails `task test`.
