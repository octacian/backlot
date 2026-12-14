---
title: "Forward invocation arguments to an explicit persistent scene component"
date: 2026-12-14
status: accepted
implementation: implemented
summary: "Append literal invocation arguments to one declared persistent startup component without implicitly replacing active work or reusing arguments on later attempts."
tags: [cli, manifest, lifecycle, contracts]
supersedes: []
superseded_by: []
related: [/docs/adr/20261027T183153280Z-use-framework-parsing-and-preserve-truthful-cli-results.md, /docs/adr/20261028T234801291Z-ensure-persistent-start-accepts-one-eligible-current-attempt.md]
tracking: [https://github.com/octacian/backlot/issues/237]
implemented_by: [https://github.com/octacian/backlot/pull/238]
---

# Forward invocation arguments to an explicit persistent scene component

## Context and Problem Statement

Developers can vary a disposable terminal job or declared task with literal CLI
arguments, but must edit the manifest to vary a persistent dev or preview scene.
A persistent scene can contain several independent commands, so forwarding needs
an unambiguous destination and must not imply permission to replace healthy work.

## Considered Options

- Declare one receiver on the scene: explicit across reusable components and
  stable when the scene grows; chosen.
- Infer a receiver for single-component scenes: less configuration, but adding a
  second component changes the invocation contract.
- Broadcast to all components or declare several receivers: supports coordinated
  flags, but unrelated services rarely accept the same arguments and the issue
  does not demonstrate a need for fan-out.
- Automatically restart active work or queue arguments for the next start:
  convenient, but adds replacement authority or deferred persistent intent to an
  ordinary start.
- Reuse the last argument tail on later attempts: fewer repeated flags, but makes
  omitted arguments depend on invocation history instead of current inputs.

## Decision Outcome

Allow persistent scenes to name one selected startup service or each-start job
with `args_component`. Native and container receivers use their existing argv
paths. Exclude fresh-only jobs, task-only declarations and MCP stdio components:
these are not guaranteed ordinary startup invocations. Without a declared receiver,
nonempty forwarded arguments remain an error. Disposable scenes continue using
only their terminal job; declared task invocation remains separate.

Accept literal tails through `plan`, `run` (including attached), `scene start`
(attached or detached), and explicit restart/reset by scene name or instance ID.
Append the tail after the receiver's declared arguments, preserving order, spaces,
empty strings and flag-like values without interpolation or shell expansion.
Keep the existing parser grammar and reject NUL before execution. Forwarded values
are ordinary arguments, visible in plans and recorded argv, not secret inputs.

An ordinary persistent start supplying a nonempty tail refuses to join active or
intervening accepted work, even if the arguments happen to match. It neither
replaces work nor saves the tail for later. Perform this check under the existing
mutation/observed-attempt fences, so queued callers cannot claim success for a
successor that did not accept their arguments. Starts without a tail retain their
existing join and new-attempt rules. Explicit restart/reset remains the way to
request replacement.

Record effective argv in the existing accepted attempt plan. New attempts resolve
only arguments supplied by their own invocation; omitting the tail never imports a
previous invocation's tail. Retaining a current attempt's plan, recovering its
recorded outcome and observing it do not constitute a new start or argument reuse.
Keep existing resource and initialization compatibility checks: a changed argv on
a container with retained mounts may require reset/destroy, including when a new
invocation omits an earlier tail. Reset retains its explicit destructive meaning.

### Consequences

The manifest gains one optional declaration, and CLI/planner/daemon adapters share
the existing request argument field and execution argv. Existing snapshots retain
effective arguments for diagnosis and recovery; no separate argument preference,
state migration, writer, queue, worker, timer or dependency is introduced. Unused
scenes keep their current behavior. Callers must repeat transient flags when they
want them on a later attempt; changing retained-data contracts remains subject to
existing safety fences.
