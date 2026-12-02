---
title: "Route project MCP tools through checkout-bound sessions"
date: 2026-12-02
status: accepted
implementation: in-progress
summary: "Bind a stdio MCP session to one checkout, discover project tools on demand, and route calls to reusable local HTTP or stdio components."
tags: [mcp, api, lifecycle, privacy]
supersedes: []
superseded_by: []
related: ["/docs/adr/20261007T052013961Z-use-go-with-a-shared-typed-local-api-and-urfave-cli.md"]
tracking: ["https://github.com/octacian/backlot/issues/170"]
implemented_by: ["https://github.com/octacian/backlot/pull/178"]
---

# Route project MCP tools through checkout-bound sessions

## Context and Problem Statement

[Issue #170](https://github.com/octacian/backlot/issues/170) needs agents in five
worktrees to use each worktree's project MCP servers through one reusable agent
configuration. This is a concrete consumer for routing project tools, rather
than exposing Backlot lifecycle commands as MCP tools. Existing scenes already
own service processes, ports, readiness, isolation and cleanup.

A shared HTTP endpoint does not identify the caller's checkout. MCP filesystem
roots describe client context; they are not authorization to switch checkouts.
The proposed initial client contract therefore requires an agent host that
launches stdio servers in the active project directory. The motivating
`corestack/design` workbench registers Storybook's MCP addon and declares a
loopback `/mcp` URL on its allocated Storybook port. Its documentation identifies
Streamable HTTP and describes T3 Code, Codex, Claude Code and Cursor setup. This
is source evidence, not a router interoperability test or confirmation of host
launch-directory behavior. The owner requests both stdio and local HTTP backends. Existing checkout-scoped
discovery supplies the binding; hosts must launch the router in the active
worktree. Confirm that launch behavior during integration rather than introducing
another context mechanism in anticipation of a host that needs one.

## Considered Options

- Configure each worktree's backend URL directly: little Backlot work, but repeats
  configuration and does not meet the shared-configuration requirement.
- Use a shared HTTP router with an explicit worktree selector: supports remote
  hosts, but needs client-specific context or credentials and introduces a new
  network-facing authorization boundary.
- Bind a stdio bridge at launch and use the existing local daemon as router:
  reuses local identity and lifecycle ownership, at the cost of requiring a
  suitable launch directory and maintaining an MCP adapter.
- Infer the checkout from roots or accept it in each tool call: convenient, but
  allows ambiguous sessions and accidental cross-worktree calls.

## Decision Outcome

Propose a `backlot mcp` stdio entry point configured once in the agent host.
Resolve its launch directory through ordinary project discovery and bind the
session to the daemon's canonical project and checkout identity. Reject missing
or ambiguous discovery; never choose the first running worktree. The binding is
immutable for that connection. Changing directories or roots requires a new
connection. All routing uses the existing permissioned Unix-socket daemon API;
no public MCP listener or Caddy route is added.

Define MCP backends centrally through reusable components, selected explicitly
by persistent scenes like other work. HTTP services carry optional MCP endpoint
metadata naming one of their allocated ports and a literal MCP path. Scenes
select those services rather than repeating endpoint definitions. Resolve local Streamable HTTP
destinations only from recorded, owned running instances, never arbitrary
caller URLs; refuse redirects outside that destination. Reuse normal
native/container services and readiness for HTTP servers.

Stdio MCP components declare a native tool command, working directory and explicit
private-input/environment selection using existing manifest resolution rules.
Their connection-scoped execution is distinguished from ordinary scene services: every caller gets separate stdin/stdout pipes
and a separate backend process, launched lazily on first connection. Listing
configured servers does not launch commands; loading a stdio tool catalog requires
connecting and therefore may execute its declared command. That execution must
be explicit in the feature's client documentation and trust model.

Stdio children need an explicit owner, private protocol pipes, bounded shutdown
and cleanup on caller disconnect or scene stop. Failed cleanup follows existing
ownership and recovery rules. The implementation should reuse native supervision
where practical; this decision does not mandate a guardian extension, a new
persistent child registry or a particular pipe transport. Establish the smallest
mechanism that preserves existing guarantees before committing to that machinery.
Container stdio execution is deferred.

Discovery identifies each selected backend by scene and reusable component
identity, with explicit endpoint names where a service exposes more than one. Multiple endpoints and both transports can coexist in one checkout.
Remote servers, legacy SSE, resources, prompts, sampling and elicitation are
outside this proposal.

Expose checkout-scoped discovery and invocation through a small, fixed MCP tool
surface: discover servers/tools, describe a selected tool, and call it. Discovery
returns bounded, filterable summaries with continuation rather than every backend
schema. Description returns the selected tool's schema and relevant instructions
on demand; calls use its stable server/tool identity and arguments. The router
validates its own request envelope and bound server/tool selector, then forwards
the original JSON arguments without catalog preflight or duplicate schema
validation. The backend owns tool availability, argument semantics and schema
validation, including any schema references. Return backend results and errors
through the SDK. Avoid repeated catalogs, schemas and routing metadata in call
responses. Backend payloads may
still be large; do not silently truncate or change their meaning to save tokens.

Prefer this progressive interface to eagerly exposing every backend tool through
`tools/list`: a large worktree catalog would otherwise burden hosts that place
all schemas in model context. The tradeoff is an extra discovery/description
round trip and less host-native visibility of backend schemas and annotations.
The generic call tool cannot truthfully advertise all backend calls as read-only;
host approvals may apply to the router rather than individual backend tools.
This is ordinary MCP tool invocation through router tools, not transparent
re-export of each backend tool. Validate usability and context cost with the
actual host; no fixed token budget or host caching behavior is promised.

Use stable names with explicit collision handling, leaving encoding details to
implementation. Preserve backend annotations as untrusted metadata. Advertise
only supported protocol capabilities and reject unsupported backend features
explicitly. Use a maintained Go MCP SDK after checking compatibility rather than
building another JSON-RPC implementation. SDK decoding can round numeric values
in displayed schemas and metadata; do not claim exact numeric fidelity for those
representations. Original invocation arguments are forwarded as raw JSON, without
numeric conversion by the router. This accepted limitation avoids an SDK fork or
another protocol parser merely to duplicate backend validation. The supported
protocol revision remains a consumer compatibility choice.

Routing must stay within the bound checkout and use an owned backend. A stale
connection must not reach an unrelated or unowned destination. Choose identity
checks and invalidation at the appropriate lifecycle boundaries; this decision
does not require a fresh filesystem check for every call or reconnection after
every restart. Backend session state must remain isolated between callers.
Interrupted or lost replies are unknown outcomes and never automatically retried.
Router disconnection releases its sessions and stdio children without stopping
shared scenes. Explicit scene commands retain lifecycle ownership. Discovery can
start only the declared stdio child within an already-running scene, never a scene.

This provides routing isolation against mistakes within the existing local-user
trust boundary. A process running as the same OS user can select another launch
directory; this is not a security sandbox against that process. Tool invocation
is authorized access to the selected project's tools, not to lifecycle or secret
retrieval APIs. Backend credentials follow existing private-input rules; catalogs,
arguments and results are not copied into ordinary daemon snapshots or logs.

### Consequences

The same agent configuration can serve multiple worktrees when the host supplies
the right launch directory. Hosts that launch from a global fixed directory need
a separately agreed context mechanism; this design cannot infer it safely.
Projects start persistent scenes explicitly. HTTP MCP services live with those
scenes; stdio backends live with caller connections within those scenes. Tool discovery and invalidation remain protocol compatibility duties,
including clients that cache discovery results.

The router adds MCP adaptation, caller sessions and private credential access.
Stdio adds process and pipe ownership plus cleanup; it is additional lifecycle
work, not merely a transport switch. HTTP and stdio are independently deliverable,
so supporting both does not require coupling their implementation. Reuse existing
state/recovery rules wherever retained records are actually needed; no separate
durable router registry or background provisioning worker is required. When
unused there are no upstream sessions or stdio children; HTTP scene services keep
their existing lifetimes. End-to-end compatibility and a representative agent
workflow are still needed before claiming configure-once routing or token savings.
