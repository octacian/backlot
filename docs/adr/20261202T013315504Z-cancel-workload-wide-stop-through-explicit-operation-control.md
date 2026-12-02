---
title: "Cancel workload-wide stop through explicit operation control"
date: 2026-12-02
status: accepted
implementation: implemented
summary: "Give explicit interruption operation-scoped cancellation authority while retaining truthful bulk outcomes and existing cleanup ownership."
tags: [lifecycle, admission, api, cli]
supersedes: [/docs/adr/20261111T214921188Z-stream-workload-wide-stop-outcomes-without-a-fixed-scope-ceiling.md]
superseded_by: []
related: [/docs/adr/20261111T214921188Z-stream-workload-wide-stop-outcomes-without-a-fixed-scope-ceiling.md, /docs/adr/20261113T011910349Z-confirm-recorded-checkout-cleanup-before-streaming-destruction.md]
tracking: [https://github.com/octacian/backlot/issues/145]
implemented_by: [https://github.com/octacian/backlot/pull/176]
---

# Cancel workload-wide stop through explicit operation control

## Context and Problem Statement

An interrupted `stop --all` currently loses observation while the daemon continues
stopping workloads. Operators need to request cancellation of that coordination,
without undoing completed stops or abandoning cleanup. The existing cleanup-batch
cancellation endpoint supplies useful checkpoints but requires observing acceptance
first; an interrupt can arrive before that authority reaches the client.

## Considered Options

- Keep observation-only interruption: preserves safety but defeats explicit user intent.
- Cancel on HTTP disconnect: cannot distinguish intentional interruption from a lost
  connection or broken output and couples mutation lifetime to observation.
- Wait for acceptance before cancelling: reuses current batch cleanup, but an
  unavailable acceptance response can indefinitely prevent intentional cancellation.
- Establish transient control before effects: adds one bounded setup exchange and
  daemon-owned handle lifecycle, while addressing the acceptance race without a
  durable operation journal; chosen.
- Persist replayable operations: adds recovery, migration and retention obligations
  beyond explicit inspection and retry.

## Decision Outcome

Replace the related streaming bulk-stop decision.
Retain its selection, admission revocation, ordering, ownership, retained data,
streaming and individual safety limits, including no aggregate deadline or scope
ceiling. Change explicit user interruption to cooperative cancellation.

Establish a daemon-generation-bound, single-use operation control handle before
submitting work with effects. Cancellation and execution acceptance serialize on
that handle: cancellation before execution prevents acceptance; cancellation after
acceptance addresses exactly that operation. A lost setup reply cannot hide accepted
work because setup itself authorizes no workload effects. Repeated cancellation
is idempotent while the handle is retained and never resolves to a newer operation
or replacement daemon. Unknown or retired handles cannot acknowledge cancellation.
Reject unsupported contracts before effects, without fallback or mutation retry.

Retain unstarted handles for a bounded lifetime and retire them through the existing
daemon expiry loop; expiry prevents late execution, never implicitly cancels accepted
work. Retain an accepted handle through coordination and its current observer, then
retire it. This is transient control, not resumable results or durable replay.
Accidental disconnect, output failure and client timeout remain observation failures;
they do not imply acknowledged cancellation. Once a signal arrives, the CLI uses
an independent cancellation exchange and keeps observing safe settlement when
possible. Report acknowledged intent, too-late completion, rejection or unknown
delivery separately from original target outcomes. Acknowledgement is not settlement.

Serialize cancellation acceptance with permission to begin each further target or
cleanup step. After acceptance, begin no new target action; current indivisible or
already-started effects may finish. Preserve execution owners, dependency fences,
collection and resource journals through completion or inspectable recovery state.
Do not retract issued workload cancellations, restart stopped work or roll back
effects. Release only the temporary bulk admission fence when coordination safely
settles; old admission tickets remain revoked and unfinished owners retain their
individual fences.

Report stopped, failed, unresolved in-flight and cancellation-unattempted selected
targets separately. Cancellation during selection leaves selection incomplete;
unseen work has no invented target count. Preserve previously observed effects and
independent failures even when cancellation wins later. Missing final observation
leaves completion unknown. Inspect activity and retained instance journals and
explicitly retry residual work after interruption or daemon loss.

For this command, use exit 130 for clean SIGINT cancellation and 143 for clean
SIGTERM cancellation. Failures or unknown acknowledgement/completion return 1.
A too-late cancellation reports the completed operation's original outcome.
A second Ctrl-C ends observation promptly without another mutation or waiting for
settlement. Warn that cleanup may continue, preserving acknowledged cancellation
or explicitly reporting unknown acknowledgement. Emit a typed final observation
record when output remains writable, without letting blocked output delay escape.
Leaving observation does not release daemon cleanup ownership; completion remains
unknown unless already observed. Preserve known failures; otherwise exit 130 for
this explicit observer escape.

### Consequences

The daemon adds transient handle registration and retirement, typed control
contracts and cancellation checkpoints. Existing workload/resource journals remain
the only durable authority; add no persisted format, migration, dependency or worker
service. Idle use creates no handles; abandoned unstarted handles consume bounded
lifetime memory until expiry. Active compact bookkeeping still grows with scope.
The CLI may wait for a necessary safe step or owner settlement after the first interrupt; the second Ctrl-C permits immediate observer escape. No shutdown or unrelated command semantics change under this decision;
the broader consistency choice remains separately reviewable in issue #149.
