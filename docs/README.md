# Developer documentation

These guides are shared by human contributors and coding agents. Keep each rule
in one authoritative guide and link to it from indexes and entry points.

## Required reading

Before planning or editing, read:

- [Contribution workflow](contributing.md).
- [Go practices](go-practices.md).
- Testing and tooling: [Setup](testing.md#setup), [Commands](testing.md#commands),
  [Writing tests](testing.md#writing-tests)
  and [CI and platform evidence](testing.md#ci-and-platform-evidence), including
  uncached runtime tests and crash-fixture ownership/cleanup safety.
- [Architecture decisions](adr/README.md), then relevant records.

## By task

| Task | Read |
| --- | --- |
| Product or runtime implementation | Relevant current guides and [architecture](architecture.md), applicable [ADRs](adr/README.md), and relevant integration sections in [Testing and tooling](testing.md) |
| CLI or API contracts | [Architecture: shared API](architecture.md#shared-api), [Go practices](go-practices.md) |
| Commits and pull requests | [Git workflow](git-workflow.md) |
| Delivery scope or status | Relevant issues/epics for scope and status; PRs for execution evidence |
| ADR creation or changes | [ADR guide](adr/README.md) |

## Guides

| Topic | Guide |
| --- | --- |
| User entry points | [README quickstart](../README.md), [project adoption](adoption.md), [daily loop](operations.md#daily-loop) |
| Agent skill installation | [Setup and daily-use skills](agent-skills.md) |
| Current CLI contract | [CLI reference](cli.md), [identity and lifecycle](daemon.md#identity-and-lifecycle), [machine-result interpretation](cli.md#interpreting-machine-results) |
| Installation and HTTPS | [Installation and operations](operations.md), [runnable macOS HTTPS example](../examples/macos-quickstart/README.md) |
| Agent MCP connections and project tools | [MCP setup and routing](mcp.md) |
| Manifest and offline planning | [Manifest](manifest.md) |
| Daemon, native execution and scene targeting | [Local daemon](daemon.md) |
| Containers and private state | [Containers](containers.md) |
| Gateway setup, publication and application trust | [HTTPS](https.md) |
| Exits, logs, artifacts, fixtures and retention | [Results and evidence](evidence.md) |
| macOS/Linux targets and WSL configuration | [Platforms](platforms.md) |
| GitHub Actions and Chromium scenes | [CI quickstart](ci.md), [Ubuntu example](../examples/ci-scenes/README.md) |
| Package-local native dev/build/test | [Working-directory example](../examples/native-working-directory/README.md) |
| Small native test recipes | [Playwright over loopback HTTP](../examples/native-playwright/README.md), [Go tests with MariaDB](../examples/native-go-mariadb/README.md), [container Chromium HTTPS](../examples/container-chromium-https/README.md) |
| Preparing a release | [Release procedure](preparing-a-release.md) |
| Targeted runtime diagnostics | [Diagnostics and evidence](release-acceptance/README.md), [four-workflow fixture](../examples/release-acceptance/README.md) |

[Testing and tooling](testing.md#commands) is the contributor build/test command
reference; user commands belong in the [CLI reference](cli.md).
