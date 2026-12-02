---
title: "Separate command interruption from observation and shutdown commitment"
date: 2026-12-02
status: accepted
implementation: implemented
summary: "Cancel initiated command work at safe checkpoints, keep passive readers observational, and make shutdown commitment explicit without breaking installer handoff."
tags: [cli, api, lifecycle, compatibility]
supersedes: [/docs/adr/20261112T235351793Z-compose-infrastructure-controls-with-verified-shutdown-completion.md]
superseded_by: []
related: [/docs/adr/20261112T235351793Z-compose-infrastructure-controls-with-verified-shutdown-completion.md, /docs/adr/20261028T235219299Z-install-verified-releases-with-bounded-daemon-maintenance.md, /docs/adr/20261113T011910349Z-confirm-recorded-checkout-cleanup-before-streaming-destruction.md, /docs/adr/20261202T013315504Z-cancel-workload-wide-stop-through-explicit-operation-control.md]
tracking: [https://github.com/octacian/backlot/issues/149]
implemented_by: [https://github.com/octacian/backlot/pull/177]
---

# Separate command interruption from observation and shutdown commitment

## Context and Problem Statement

Long-running commands currently mix signal-driven cancellation, observation-only
interruption and default process termination. Infrastructure shutdown immediately
commits the server loop to teardown, so reopening an admission flag cannot restore
administration. Operators need coherent intentional cancellation without weakening
cleanup ownership or the installer's matching-old-CLI replacement contract.

## Considered Options

- Document current differences: avoids changes but leaves explicit interruption
  silently continuing initiated work across several command families.
- Cancel every HTTP request: small transport change, but disconnect is not user
  intent and protected cleanup can continue after the request ends.
- Use scoped explicit control for initiated work, with operation-specific safe
  checkpoints and a shutdown commitment boundary: chosen; reuse existing owners
  and journals rather than imposing identical lifetimes on different commands.
- Create a durable universal operation service: adds persistence and recovery duties
  without a demonstrated need for automatic replay or resumable observations.

## Decision Outcome

Replace the related infrastructure-controls decision,
preserving its start/status scope, retained state, streaming, ownership proof and
absence of an aggregate shutdown deadline. This decision also defines the shared
interruption rule; it does not supersede unrelated ownership decisions.

Explicit SIGINT/SIGTERM requests cancellation of work initiated by the command.
Use the related bulk-stop decision's transient pre-effect control principle where
existing exact attempt or attachment authority cannot cover acceptance races.
Do not introduce a parallel resource manager. Distinguish acknowledged cancellation,
too-late completion/commitment, rejection and unknown delivery. Repeated interrupts
must not repeat mutations or become force-kill requests. A second Ctrl-C exits
observation promptly, without waiting for cancellation acknowledgement, output or
safe settlement. Warn that cleanup may continue; distinguish acknowledged intent
from unknown delivery, and emit the same typed final observation when possible.
Keep daemon owners and fences intact. Preserve known failures; otherwise use exit
130 for this explicit observer escape. Passive followers exit on the first signal. Separate signal intent
from disconnect, output failure and timeouts; retain existing attachment and
client-lease behavior on client loss.

For initiation and multi-step lifecycle work, stop scheduling new actions after
cancellation acceptance and check before subsequent safe steps, including restart
startup after stopping. This covers infrastructure, gateway/shared-service lifecycle,
scene/run/task initiation and cleanup batches. Exact-ID stop, destroy and reset
retain necessary protected cleanup steps; interruption may wait for them, but must
prevent later independent actions such as replacement startup. Existing ownership,
dependent ordering, data retention and irreversible effects remain authoritative.
A joined persistent start gains no cancellation authority over a pre-existing
attempt. Application signal selection and report finalization remain issue #84.

Passive status/log followers stop observing and never stop the observed work.
Export interruption stops its own waiting/publication, never the source execution;
publication may already have committed and a missing reply cannot prove absence.
Diagnostics cancel their own probes while joining owned cleanup. Foreground host
trust and installer operations keep their existing OS authorization, receipt and
child-join boundaries; no new trust action or rollback is implied. Foreground
`daemon serve` termination and server faults require safe committed shutdown rather
than restoring service in a process being terminated.

### Shutdown commitment

Interactive `infra stop` and `daemon stop` use cancellable coordination before
commitment. Fence admission and invalidate preceding tickets, while keeping the
administrative listener, database and state ownership available. Cooperatively stop
and join current workload/diagnostic owners and perform recoverable workload
cleanup, with checkpoints between targets. Only the initiating handle controls
cancellation; callers joining existing coordination observe it without acquiring
cancellation authority. Cancellation stops further scheduling and waits for current
safe settlement; it cannot retract issued cancellations.

Commit atomically against cancellation immediately before administrative teardown,
including shutting down the gateway/shared servers and ending the serving loop.
Do not disable required ongoing administration or expiry management irreversibly
before commitment. After commitment cancellation is too late: finish required
cleanup and retain process/storage ownership until owners join. Before commitment,
a cancelled coordinator returns a terminal result and restores admission only once
safe, retaining individual unfinished-owner fences and revoked old tickets. It
leaves administration available; it does not restart workloads or undo stops.

A legacy `/v1/stop` request remains a committed shutdown with its existing response
shape and successful-cleanup meaning. Legacy stop, foreground termination and
server faults serialize commitment against cancellation: commitment winning first
makes cancellation too late. Cancellation winning first preserves that operation's
cancelled result; later required shutdown starts with a fresh identity after
necessary settlement, without relabeling or resuming cancelled coordination.
Keep one cleanup owner outside the set it joins, avoid duplicate teardown, and keep
`daemon stop --json` compatible with existing installer decoding. The installer
continues invoking its matching old CLI, requiring successful cleanup and holding
the existing state lock through executable replacement. New cancellation contracts
must not be required of historical binaries or silently retried through legacy
shutdown. Infrastructure success still requires cleanup plus verified ownership
release; precommit cancellation reports retained administration, not shutdown success.

### Consequences

Retain live human/typed progress where present, completed effects, independent
failures, unresolved in-flight work and cancellation-unattempted work. Incomplete
selection and lost acknowledgements remain explicit. Use 130/143 for clean
SIGINT/SIGTERM interruption, including passive follows; failures or unknown outcomes
return 1. Too-late cancellation preserves the original terminal outcome and reports
why interruption cannot stop it. Never turn cleanup failure into a clean signal exit.

This adds typed cancellation/control boundaries, transient lifecycle owners and
checkpoints at existing writers. Shutdown gains a reversible coordination state and
an irreversible commit transition; resetting `closing` alone is insufficient.
Keep resource writes in current journals, with no new durable operation format,
migration, dependency, replay service or background worker. Reuse existing expiry
handling for unused control handles. No aggregate timer limits coordination;
individual provider, lock and join safety budgets remain. Cancellation may wait
for safe settlement; crash recovery remains inspection and explicit retry through
existing retained journals.
