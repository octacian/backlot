---
title: "Retain unacknowledged Docker container create obligations"
date: 2026-12-01
status: accepted
implementation: implemented
summary: "Preserve uncertain container create obligations until an authenticated effect or explicit externally fenced settlement resolves them."
tags:
  - containers
  - recovery
  - cleanup
supersedes: []
superseded_by: []
related: ["/docs/adr/20261022T201438827Z-retain-cumulative-daemon-state-migrations-from-version-9.md"]
tracking: ["https://github.com/octacian/backlot/issues/162", "https://github.com/octacian/backlot/issues/171"]
implemented_by: ["/internal/daemon/container_create.go", "/internal/daemon/resources.go"]
---

# Retain unacknowledged Docker container create obligations

## Context and Problem Statement

A Docker create can return a transport error while the Engine continues creating
the container. Looking up its name can return NotFound before the effect becomes
visible. Both ordinary teardown and daemon recovery currently treat that response
as final absence, losing the cleanup obligation and sometimes blocking storage
release on an orphaned consumer.

The Engine create API returns a container ID on success, but supplies no durable
request handle for joining an interrupted create. A client deadline, repeated
inspection, or successful list is not a barrier against a later effect. Joining
an uncancelled request improves live observation but cannot settle a lost reply
or a Backlot crash. The minimum safety guarantee is to keep the original owner
capability and its resource fences until uncertainty is resolved.

## Considered Options

- Preserve unknown outcomes and recover a matching effect on a later explicit
  cleanup; provide separately authorized settlement after external quiescence.
- Poll for a bounded interval and declare absence: improves common timing but
  still drops effects that complete after the interval.
- Keep the original request alive and join it: adds a background owner and
  shutdown obligation without solving transport loss or process interruption.
- Retry create, or create a same-name sentinel: introduces more uncertain
  mutations. Removing a sentinel can reopen the name to an older request; it
  supplies no final settlement proof.
- Preserve every unknown outcome indefinitely with no settlement path: safe for
  data but makes true no-effect failures permanently block cleanup.

## Decision Outcome

Preserve unacknowledged instance-container create obligations on NotFound in ordinary
cleanup and crash recovery. A later observed container is adopted only after its
original capability label is verified; persist its immutable Engine ID before
removal. An acknowledged ID retains the existing independently verified absence
rule. Never delete a foreign name collision or retry the original create.

Distinguish a create that was definitely not submitted or definitively rejected
from an unknown outcome. Persist submission intent before the request; the crash
gap between that commit and the request remains unknown. Historical missing-ID
entries also remain unknown; do not manufacture completion evidence for them.

True unknown outcomes that never produce a container may be settled only by
exact-ID `destroy --acknowledge-unknown-container-creates INSTANCE_ID`. The
operator asserts that processing of the original Engine requests has been
externally quiesced and that any original request cannot create a later effect.
The option must describe survivor/data-loss risk when that assertion is false;
Backlot does not independently verify quiescence or restart Docker. Waiting,
repeated inspection and restarting only Backlot do not meet this precondition.

Route the acknowledgement through the existing targeted destroy locks and joins.
Before settling, inspect each unresolved name again: a matching effect must be
capability-authenticated, pinned and removed normally; a foreign effect or provider
inspection failure still blocks. Only NotFound after the explicit acknowledgement
can retire an unknown missing-ID obligation. Record operator acknowledgement
separately from observed exact-ID absence before releasing its resource fences;
keep that distinction on partial cleanup and retries. Never invent an Engine ID
or observation to represent authorization. Successful destroy erases the private
record under its existing erasure contract.

Carry this authority in a typed `DestroyRequest` field; reject it with a named
scene target. Do not expose it on stop, scene operations or batch cleanup, or
implicitly grant it through existing `--force`. The documented force contracts
remain native-survivor acknowledgement and shared-resource label waiver.

This decision covers only instance execution containers in the resource-generation
journal. Shared-service server creation and shared force cleanup are a separate
producer/journal and remain outside this change; their corresponding uncertain
create defect must be tracked separately. Acknowledging an instance create never
authorizes abandoning a shared-server create.

### Consequences

Delayed containers remain recoverable across cancellation and Backlot restart,
and unknown creates block storage/network release instead of becoming untracked.
Bounded cleanup may report unresolved work until the effect becomes observable.
The explicit acknowledgement supplies a bounded no-effect recovery path without
pretending the Engine proved request completion.

A new persisted outcome needs backward-reader protection under the cumulative
state migration policy. Merely adding an optional field would let an older
binary erase the obligation again. Settlement also needs explicit operator
authority and diagnostics, with no implicit Engine restart, broad prune or
foreign-container deletion. The state semantic version fences older readers even where existing fields
suffice: rollback to code that treats a missing name as settled is unsafe. Capture
a genuine closed predecessor fixture before changing its producer.

## More Information

[Docker create API](https://docs.docker.com/reference/api/engine/version/v1.53/#tag/Container/operation/ContainerCreate),
[ownership and recovery](/docs/containers.md#ownership-and-recovery),
[state compatibility decision](/docs/adr/20261022T201438827Z-retain-cumulative-daemon-state-migrations-from-version-9.md).
