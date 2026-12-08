---
title: "Separate bounded recovery diagnosis from reassociation authority"
date: 2026-12-07
status: accepted
implementation: implemented
summary: "Offer project-scoped, paged recovery advice without truncating the complete reassociation preview or granting mutation authority."
tags: [recovery, identity, diagnostics, api, privacy]
supersedes: []
superseded_by: []
related: [/docs/adr/20261106T230242771Z-recover-device-only-bindings-after-verified-consumer-settlement.md, /docs/adr/20261103T174043965Z-reassociate-retained-projects-through-explicit-current-bindings.md, /docs/adr/20261113T011910349Z-confirm-recorded-checkout-cleanup-before-streaming-destruction.md]
tracking: [https://github.com/octacian/backlot/issues/126]
implemented_by: [https://github.com/octacian/backlot/pull/206]
---

# Separate bounded recovery diagnosis from reassociation authority

## Context and Problem Statement

Issue #126 reports manual recovery that required guessing checkout IDs and reading
private state, exposing another project's credentials. The incident is not
independently reproduced, but current diagnosis still requests an exact retained
checkout without listing candidates and includes unrelated retained history when
no IDs are selected. Protected compatibility failures omit the affected instance
and evidence-preserving next steps.

Durable markers now recognize ordinary same-path device changes. Missing, legacy,
moved or conflicting registrations still need explicit recovery. The current
reassociation response is also the acknowledgement input and supplies affected
consumers for apply locking; truncating it would change a safety contract.

## Considered Options

- Add advice and shorten only terminal rendering: small, but leaves agents with
  unbounded JSON and no focused retrieval contract.
- Paginate the existing reassociation response: combines discovery and consent,
  risking incomplete affected sets and changed acknowledgement semantics.
- Separate bounded diagnosis from complete reassociation preview: adds a read-only
  contract while preserving the existing mutation boundary; chosen.
- Persist diagnostic snapshots or new recovery indexes: improves repeated large
  queries, but adds writers, retention and invalidation without demonstrated need.

## Decision Outcome

Optimize recovery for developers completing their work, not merely understanding
a refusal. Existing contracts are means to that outcome, not ends in themselves;
evaluate unnecessary restrictions when they obstruct a safe recovery path.
Destructive actions require explicit confirmation. This diagnostic query supplies
advice; changes to repair eligibility remain separate, concrete decisions rather
than implicit effects of diagnosis.

Give `project diagnose` a separate typed read-only daemon query. Preserve the
existing reassociation preview/apply wire contract and its complete safety
validation. Diagnosis supplies exact commands to obtain a fresh preview; its
pages and suggestions are never apply acknowledgements or ownership proof.
Unsupported diagnosis fails explicitly rather than falling back to private files
or applying an inferred selection.

Scope discovery to retained relationships evidenced by registrations, canonical
current/origin locations and recorded project associations, or explicit retained
owner selectors. A project name alone does not establish association. Explain
candidate matches and conflicts using safe facts, distinguishing immutable
checkout ownership, current bindings and historical launch locations. Never
silently choose between ambiguous owners. If available evidence cannot establish
a candidate, say so and request an explicit retained selector rather than exposing
unrelated registrations. Explain logical recognition separately from physical
observations; unknown historical device/inode facts remain unknown.

Bound returned candidate, blocker and consumer detail in both JSON and terminal
output, with deterministic ordering, totals and explicit continuation. Put repair
blockers and affected consumers ahead of settled history, which is summarized
unless requested. Every omitted detail remains retrievable through bounded
queries. Continuation is scoped to selectors and observed state; changed state
requires restarting the query rather than claiming a stable historical snapshot.
Bounded output does not promise bounded total state-scanning work. Reuse existing
store relationships without persistent snapshots or indexes.

Produce structured blocker reasons and safe actions from the same eligibility
and compatibility checks used by repair, without parsing presentation strings.
Each reason identifies its instance, scene and checkout when applicable, or its
project/registration scope otherwise. Advice uses exact safe IDs and preserves
caller daemon/config/registry selection. It reveals neither private input values,
credentials, capabilities nor raw secret-bearing errors. Reuse safe public facts,
not serialized private records; filtering after disclosure is insufficient.

Prefer resolving conflicts or restoring compatible sources. Where destruction is
an operator option, describe permanent loss and evidence preservation first:
stop/join producers, export the exact retained attempt, explain incomplete evidence
and partial export when necessary, then require the existing explicit destructive
consent. A destination that only the caller can choose remains visibly caller
supplied. Diagnosis never executes remedies, changes markers, imports private
inputs or weakens protected checks. A partial export is not a data backup or proof
that destruction is safe.

### Consequences

Clients gain actionable recovery without reading daemon or registry storage. The
new query and shared reason producers require contract and privacy coverage, but
add no persistence, migration, background work, provider effects or dependencies.
Existing full previews may remain large; bounded diagnosis is the discovery path,
not a replacement for complete repair consent. Advice can become stale and must
be revalidated by the existing commands. This decision supplements registration
and cleanup decisions without changing their authority or lifecycle guarantees.
