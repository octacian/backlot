---
title: "Release attached attempt ownership explicitly before detaching"
date: 2026-12-08
status: accepted
implementation: implemented
summary: "Default interactive scene starts to attempt-bound ownership and explicitly release that ownership before leaving runtime running."
tags: [cli, lifecycle, attachment, api]
supersedes: []
superseded_by: []
related: [/docs/adr/20261022T194804759Z-bind-attached-persistent-execution-to-one-daemon-owned-attempt.md, /docs/adr/20261028T234801291Z-ensure-persistent-start-accepts-one-eligible-current-attempt.md, /docs/adr/20261202T013316012Z-separate-command-interruption-from-observation-and-shutdown-commitment.md, /docs/adr/20261027T183153280Z-use-framework-parsing-and-preserve-truthful-cli-results.md]
tracking: [https://github.com/octacian/backlot/issues/199]
implemented_by: [https://github.com/octacian/backlot/pull/226]
---

# Release attached attempt ownership explicitly before detaching

## Context and Problem Statement

Developers repeatedly need attached scene starts but must currently request them
explicitly. They also need to leave a ready scene running without stopping it.
Simply exiting an attached client is insufficient: its attempt-bound lease
expires and requests cleanup. Detachment must distinguish intentional release
from client loss without granting authority over another caller's attempt.

## Considered Options

- Keep explicit attachment and add release alone: smaller, but leaves the
  repeatedly missed attachment flag in the reported daily interaction.
- Change every start/run default: familiar, but changes machine invocations and
  mixes persistent ownership with disposable execution.
- Default only interactive named starts and release their ownership explicitly:
  chosen; reuse existing attempt authority and expiry coordination.
- Persist reconnectable attachment sessions: adds recovery and retention duties
  without a requirement to reconnect or adopt existing runtime.

## Decision Outcome

Human interactive `scene start` owns a newly accepted persistent attempt by
default. Interactive means terminal stdin and output, a capable terminal rather
than `TERM=dumb`, and no JSON mode. Machine and redirected invocations retain
ordinary-start defaults. `--detached` / `-d` explicitly selects ordinary start;
existing `--attached` remains available, including its JSON/pipe behavior.
Other commands and API start defaults retain their existing behavior.

An attached start still refuses another caller's attempt. It neither adopts
existing runtime nor silently falls back to an observing join. Once its accepted
attempt is ready, lowercase `d` requests detach without Enter. Interactive
attached output pins that action and Ctrl+C cleanup in the status bar described
by [the related issue](https://github.com/octacian/backlot/issues/200).
Noninteractive attachment consumes no keystrokes or terminal control sequences.

Add an explicit local API release operation authenticated by the existing private
instance/attempt/daemon-generation capability. Serialize release with instance
mutation, expiry and initiating lifecycle-control cancellation under the existing
lifecycle lock, rechecking live ownership and readiness before committing.
Release atomically retires both attachment authority and the initiating command's
lifecycle cancellation authority without stopping runtime or changing its
execution result. Cancellation winning first rejects release; release winning
first makes subsequent initiating-command cancellation too late while its control
remains available; ordinary control expiry is unchanged. Explicit operator stop
retains its authority. An expiry worker selected before release
must recheck and leave a released attempt running. Delayed renew/cancel cannot
revive released authority or affect a replacement. Expiry or operator cleanup
that wins first cannot be converted into successful detach.

Only an acknowledged release permits the CLI to report detachment and stop
renewing as a successful action. A missing or invalid acknowledgement leaves
release unknown and returns nonzero, with the known identity available for
inspection or explicit operator cleanup. Never substitute an unfenced stop or
automatically retry unknown mutations. Output failure after confirmed release
cannot trigger attached cleanup. Client loss, EOF and broken output do not mean
intentional release; existing cleanup/expiry semantics continue to apply where
attachment remains active.

Ctrl+C and SIGTERM retain exact-attempt cancellation and safe cleanup settlement;
the second Ctrl+C remains an observer escape. Keyboard handling must preserve
that signal path and restore terminal state on exit. Preserve existing original
outcomes, failure exits, data retention, disclosure and ownership constraints.
This is an additive extension to the carried-forward attachment guarantees in
the related decisions, not a replacement of their start eligibility or recovery
policies.

### Consequences

Release adds one transient API transition and a writer to existing in-memory
attachment and lifecycle-control state under existing locks. Reuse the current
expiry owner and terminal dependencies; introduce no durable attachment state,
migration, worker, reconnect service or new dependency. Recovery still interrupts runtime rather
than resuming detached execution after daemon failure. When unused, only the
existing lease machinery remains active.

Interactive defaults make ownership refusal more visible when runtime already
exists; callers can choose ordinary detached start or passive observation.
Explicit attachment in JSON remains typed NDJSON; ordinary machine framing is
unchanged. A lost release reply can leave runtime either running detached or
subject to lease cleanup. This bounded uncertainty is preferable to adding a
durable receipt/reconnection subsystem for a local developer action.
