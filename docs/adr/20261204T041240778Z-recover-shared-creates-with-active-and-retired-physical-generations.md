---
title: "Recover shared creates with active and retired physical generations"
date: 2026-12-04
status: accepted
implementation: implemented
summary: "Recover shared startup through same-name reconciliation while retiring physical generations independently of logical service reuse."
tags: [shared-services, recovery, cleanup, state, compatibility]
supersedes: []
superseded_by: []
related:
  - /docs/adr/20261201T093314092Z-retain-unacknowledged-docker-container-create-obligations.md
  - /docs/adr/20261019T050443877Z-add-project-scoped-shared-service-allocations.md
  - /docs/adr/20261106T230242771Z-recover-device-only-bindings-after-verified-consumer-settlement.md
  - /docs/adr/20261022T201438827Z-retain-cumulative-daemon-state-migrations-from-version-9.md
tracking: [https://github.com/octacian/backlot/issues/171]
implemented_by: [https://github.com/octacian/backlot/pull/192]
---

# Recover shared creates with active and retired physical generations

## Context and Problem Statement

A lost shared-server create reply leaves no durable Docker request handle. Name
absence does not exclude a late container. Requiring external quiescence traps
no-effect startup failures; retaining the logical service behind unfinished
destruction also prevents independent reuse. Owners require automatic recovery
and cleanup without risking retained databases or forgetting late effects.

The [instance-create decision](/docs/adr/20261201T093314092Z-retain-unacknowledged-docker-container-create-obligations.md)
explicitly excludes the shared journal. This decision makes a scoped departure for
that separate producer: same-name startup retries and persistent retired cleanup
replace an external-quiescence acknowledgement. Instance containers retain their
existing no-retry, resource-fence and explicit acknowledgement workflow.

## Considered Options

- Retain the current refusal and add shared acknowledgement: smaller, but makes
  ordinary no-effect recovery depend on an operator assertion the owner excludes.
- Keep a stopped sentinel or wait for absence: neither proves old requests ended;
  removing the name permits a later effect again.
- Keep one service record until every request is settled: preserves authority but
  permanently couples normal reuse to potentially unknowable completion.
- Separate active selection from retired physical generations: adds persistence
  and a daemon cleanup owner, but permits reuse without forgetting obligations.

## Decision Outcome

Use one active physical generation per logical project/service and independently
retained retired generations. Keep the existing logical selection key; assign each
new generation a distinct durable identity and unique container, volume and network
names/capabilities. Exact service operation IDs select a generation, including after
retirement; allocation parents never silently select a replacement. Preserve legacy
IDs and physical handles when migrating, rather than rekeying retained resources.

### Active recovery

Persist intent before every submission. On lost replies, automatically inspect the
saved deterministic generation name, authenticate the original capability and
configuration, and durably pin the immutable Engine ID before start, stop or removal.
If absent, bounded same-name retries may reconcile the same active generation with
the same pinned image, storage and configuration. Name conflict triggers inspection,
never adoption or proof of completion. Foreign collisions and inspection failures
remain visible blockers. Exhausting a call budget reports retryable uncertainty,
not permanent rejection or completed cleanup; recovery alone never starts workloads.

Same-name uniqueness plus serialized generation lifecycle effects must prevent two
Backlot-started database processes sharing one volume. Never change names to escape
an ambiguous active create, nor replace missing retained storage automatically.
A successful retry or observed ID does not settle earlier ambiguous submissions:
retain a sticky generation-level obligation covering all such submissions, including
the pre-request crash gap. After removing one ID, continue name reconciliation for
later authenticated IDs; an acknowledged later request cannot clear earlier doubt.

### Retirement and cleanup

After the existing retained-allocation, pending-peer and consumer fences pass,
destroy atomically marks the selected generation retired and detaches active
selection before permitting a new generation. Retired generations never start or
receive allocations. Fresh use has independent physical resources and empty SQL
state; neither recency nor replacement authorizes deleting retained data. No SQL
migration or automatic reassociation to the replacement is introduced.

Automatically retry retired cleanup on startup and while the daemon runs. Recover,
authenticate and pin each late container before stopping/removing it by immutable
ID. Retired deletion authority is the original resource capability, authenticated
immutable identity where available, and applicable ownership and consumer fences;
it does not require SQL credentials, launch configuration or intact topology used
to verify active database reuse. Cleanup must work after earlier resources
disappeared, without the original network or an operational SQL server. Remove
unneeded owned networks promptly once consumers are independently settled;
create uncertainty alone must not reserve an empty network. Remove owned storage
only under existing allocation, consumer and ownership proofs. Do not disconnect foreign consumers or
recreate topology to clean a late container. Recheck residual topology effects;
a resource recreated without authentication remains blocked, never name-adopted.

Retain only the private authority needed for unresolved cleanup: generation/owner,
provider, names, capabilities, pinned identities and remaining fences. Discard
unneeded SQL credentials and launch material when their duties end. Keep ambiguous
submission obligations after observed effects are removed, with continued checks;
NotFound, elapsed time and name conflicts cannot prove finite completion. Records
with no remaining uncertainty or resources can be erased. Surface retirement with
pending cleanup separately from fully verified cleanup through typed shared
list/inspect/destroy results, without exposing capabilities. Pending retirement
must not be reported as fully destroyed merely because current inspections are empty.

### Ownership and compatibility

The daemon remains the sole state writer. Active selection, retirement, allocation
admission and cleanup share ordered logical/generation locks and transactional
publication; provider calls remain outside transactions. Foreground mutations and
background cleanup must reload authority under those locks. Reassociation includes
retired owners/fences without reviving them or changing original resource parents.

Use one daemon-owned cancellable cleanup loop with bounded provider attempts and
retry delay, joined before state closure. It remains active whenever obligations
exist, including with no active shared services. Shutdown leaves unfinished work
durable; unavailable Docker cannot stall all startup or unrelated reuse. Background
work never inherits or persists invocation-only force authorization. Existing force
limits and foreign-ownership fences remain; any waived proof needed again requires
another explicit invocation.

Apply the cumulative state migration policy with a semantic reader fence, genuine
closed predecessor fixtures and atomic forward migration. Preserve historical
uncertainty conservatively; never infer that earlier requests completed. Extend
state validation and all shared writers/readers together, including allocation,
control, recovery/shutdown and reassociation. Do not add another store or dependency.

### Consequences

This trades indefinite retention of small unresolved records and recurring provider
checks for automatic recovery and independent service reuse. It adds generation
selection, migration, typed cleanup visibility and a joined daemon worker, rather
than merely another create-outcome field. It does not promise eventual cleanup
while Docker is unavailable or ownership/consumer proof fails, or finite proof
that an ambiguous request can never produce another effect.

Ordinary orphan and checkout cleanup continue preserving project-scoped shared
servers. Final forgetting of ambiguous obligations and discovery/purging of unknown
inventory belong to [issue 196](https://github.com/octacian/backlot/issues/196), not
an implicit expiry, broad prune or new shared acknowledgement flag.
