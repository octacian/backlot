---
title: "Route project MCP tools through checkout-bound sessions"
date: 2026-12-02
status: superseded
implementation: implemented
summary: "Bind a stdio MCP session to one checkout, discover project tools on demand, and route calls to reusable local HTTP or stdio components."
tags: [mcp, api, lifecycle, privacy]
supersedes: []
superseded_by: [/docs/adr/20261208T073234730Z-allow-deferred-project-binding-for-manifest-free-mcp-sessions.md]
related: ["/docs/adr/20261007T052013961Z-use-go-with-a-shared-typed-local-api-and-urfave-cli.md"]
tracking: ["https://github.com/octacian/backlot/issues/170"]
implemented_by: ["https://github.com/octacian/backlot/pull/178", "https://github.com/octacian/backlot/pull/183"]
---

# Route project MCP tools through checkout-bound sessions

## Context and Problem Statement

[Issue #170](https://github.com/octacian/backlot/issues/170) needs agents across
worktrees to reach each checkout's project MCP tools through one shared agent
configuration. Scene services already own processes, ports, readiness and cleanup.
A shared HTTP URL alone cannot identify the calling checkout.

## Considered Options

- Configure backend URLs per worktree: simplest direct connection, but repeats
  agent configuration whenever allocated endpoints or worktrees change.
- A shared HTTP router with caller selectors or credentials: supports remote
  hosts, but adds context propagation and a network authorization boundary.
- A stdio entry point bound at launch: reuses ordinary checkout discovery and the
  private daemon, requiring the host to launch it in the active worktree.
- Infer or change checkout from roots or tool arguments: allows ambiguous sessions
  and accidental cross-worktree calls.

## Decision Outcome

Use `backlot mcp` as the stdio entry point. Resolve its launch directory through
existing project discovery and bind the connection to one canonical checkout.
Reject missing or ambiguous discovery. Switching worktrees requires a new
connection; tool arguments and roots notifications cannot change the binding.
Route through the existing permissioned Unix socket without a public MCP listener.

Define reusable backends centrally in components, selected explicitly by
persistent scenes. HTTP services carry endpoint metadata for their allocated
ports and paths. Native stdio components have connection-scoped execution:
separate processes and private protocol pipes per caller, created lazily within
an already-running scene. Configured-server discovery never starts a scene or
command; connecting to a stdio backend can execute its declared command.

Retain scene ownership and privacy guarantees. Route only to recorded, owned
backends in the bound checkout. Keep caller sessions isolated; close their
sessions and stdio children on disconnect or scene stop without stopping shared
scenes on caller loss. Cleanup is bounded and joined, with uncertainty retained
under existing recovery rules. Reuse native supervision where practical without
mandating a new registry, worker or particular pipe mechanism. Stale sessions
must not reach unrelated destinations; identity checks and reconnection should
use the simplest lifecycle boundaries that preserve that guarantee.

Expose compact discovery, selected-tool description and invocation rather than
eagerly publishing all backend schemas. Validate the router's envelope and
selection, forward raw arguments without catalog preflight, and leave tool
availability and argument validation to the backend. Return results and errors
through the maintained SDK without router truncation. Do not automatically retry
calls with lost or interrupted replies: their outcome is unknown.

Backend instructions and annotations remain untrusted. Generic invocation can
mutate state, so it cannot claim all backend tools are read-only. Credentials
follow existing private-input rules; protocol payloads do not enter ordinary
snapshots or logs. This provides isolation within the existing local-user trust
boundary, not a sandbox against other processes running as that user.

### Consequences

Hosts must launch the router in the active checkout. The progressive tool
interface reduces eager schema exposure at the cost of discovery round trips
and less host-native schema/approval visibility. Backend output can still be
large; no token-saving guarantee or fixed context budget is imposed.

Use a maintained Go MCP SDK rather than another protocol implementation. Its
schema/metadata decoding can round numbers; invocation arguments remain raw JSON.
Accept that display limitation instead of maintaining a fork to duplicate backend
validation. Remote servers and broader MCP proxying are outside this decision.

Stdio adds process/pipe ownership and recovery work beyond HTTP routing. The
transports are independently deliverable. Retained records follow existing state
compatibility rules; no separate durable endpoint registry is required. When
unused, there are no router sessions or stdio children; HTTP services retain their
ordinary scene lifetimes. The [MCP guide](/docs/mcp.md) owns current setup and
protocol contracts, while the issue tracks delivery.
