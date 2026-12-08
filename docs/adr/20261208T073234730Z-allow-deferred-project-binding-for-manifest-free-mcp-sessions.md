---
title: "Allow deferred project binding for manifest-free MCP sessions"
date: 2026-12-08
status: accepted
implementation: implemented
summary: "Admit manifest-free MCP sessions and discover on requests until permanently binding to one project."
tags: [mcp, api, lifecycle, identity]
supersedes: [/docs/adr/20261202T013724177Z-route-project-mcp-tools-through-checkout-bound-sessions.md]
superseded_by: []
related: []
tracking: [https://github.com/octacian/backlot/issues/205]
implemented_by: [https://github.com/octacian/backlot/pull/216]
---

# Allow deferred project binding for manifest-free MCP sessions

## Context and Problem Statement

Globally registered `backlot mcp` fails before initialization when its launch
directory has no Backlot manifest. Issue #205 requires a successful handshake,
empty backend discovery and a way to discover a subsequently created project
without restarting the agent host. The earlier MCP decision explicitly rejects
missing discovery. An accessible daemon remains a prerequisite.

## Considered Options

- Keep rejection: preserves the existing contract but breaks global registration
  in ordinary projects and prevents setup within an existing connection.
- Admit an empty session with an explicit refresh tool: meets the requirement,
  but adds a tool and a separate refresh operation to the existing discovery flow.
- Retry discovery on requests until binding: reuses existing tools and requires
  only transient session state; chosen.
- Watch the filesystem: detects changes without requests, but adds background
  ownership and shutdown work without a requirement for immediate notification.

## Decision Outcome

Allow initialization when ordinary project discovery establishes genuine manifest
absence. Classify that outcome structurally; ambiguity, inaccessible paths and
identity failures remain errors. Keep the existing router tools. While no project
is found, server discovery returns an empty list and valid backend selections
fail through the existing unavailable-selection behavior.

Fix the canonical launch directory at admission. On subsequent tool requests,
retry ordinary discovery from that anchor while unbound, checking that the anchor
still identifies the original directory. The first successful discovery binds
the project and checkout through the existing identity checks. Concurrent requests
must observe one binding; failed discovery leaves the session unbound. Tool
arguments and roots notifications cannot change the anchor or binding.

After binding, retain existing routing behavior without rediscovering the
filesystem. Creating a manifest alone starts nothing; after explicit scene
startup, the next discovery can expose its owned backends. Switching projects
requires a new connection. Discovery never starts scenes or backend commands;
selected stdio connections retain their existing lazy execution semantics.

This replaces the earlier decision's missing-project admission rule. Retain its
other decisions, including permanent checkout isolation, daemon ownership,
caller-scoped backend sessions, bounded joined cleanup, privacy, maintained SDK
use and no automatic retry of calls with unknown outcomes.

### Consequences

An idle unbound session holds only its ordinary protocol connection and transient
anchor; no watcher, timer, new persistence, writer, endpoint or dependency is
introduced. Requests repeat bounded-by-checkout filesystem discovery until
binding, with synchronization around that transition. Non-absence errors are
visible rather than disguised as empty success. Existing daemon availability
and scene lifecycle requirements remain; this does not make registration work
without an accessible daemon. Current setup and failure guidance belongs in the
MCP reference.
