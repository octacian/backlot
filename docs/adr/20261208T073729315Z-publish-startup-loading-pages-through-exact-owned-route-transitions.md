---
title: "Publish startup loading pages through exact owned route transitions"
date: 2026-12-08
status: accepted
implementation: implemented
summary: "Serve a static startup response through Caddy and replace it at listener readiness using the existing publication journal and exact-effect ownership."
tags: [gateway, lifecycle, recovery, privacy, compatibility]
supersedes: []
superseded_by: []
related: [/docs/adr/20261028T234801079Z-retain-bounded-attempt-history-and-erase-it-on-successful-destroy.md, /docs/adr/20261022T201438827Z-retain-cumulative-daemon-state-migrations-from-version-9.md]
tracking: [https://github.com/octacian/backlot/issues/197]
implemented_by: [https://github.com/octacian/backlot/pull/218]
---

# Publish startup loading pages through exact owned route transitions

## Context and Problem Statement

Opening a published URL during startup currently precedes route registration.
The user needs visible waiting, automatic navigation to the application and a
ready message before that navigation. Existing publication waits for all routed
service listener probes; aggregate HTTPS readiness follows publication. Earlier
feedback must not satisfy either readiness gate or expose private daemon state.

## Considered Options

- Retain late publication and manual refresh: no new lifecycle work, but leaves
  the requested startup experience unresolved.
- Publish proxies early with an error page: avoids a separate loading effect,
  but exposes services before the existing listener gate and couples startup
  presentation to transport failures and port reallocation.
- Publish a static loading effect, then replace it at the existing gate: chosen;
  needs durable transition authority but preserves application startup ordering.
  Removing and then publishing would reuse single-effect operations, but creates
  an uncovered interval and can strand the browser between effects.

## Decision Outcome

After accepting a published start, install a static loading effect before lengthy
resource/component startup. Once all routed services pass listener readiness,
atomically replace it with normal proxy routes. Keep aggregate verified HTTPS
readiness and origin-dependent job ordering unchanged. Coverage begins only after
the loading publication succeeds; DNS, TLS and unavailable gateways remain outside
the page's reach. This is startup presentation, not a general outage fallback.

Only GET requests explicitly accepting HTML receive the loading document. Other
requests receive non-HTML 503 responses. Loading responses are non-cacheable,
distinctly marked and never satisfy aggregate readiness. The document observes its
original same-origin URL with bounded requests. A readable normal-publication
marker or an opaque redirect causes a ready message to paint before native
navigation to the original full URL. Manual redirect observation hides headers
even for same-origin redirects; this handoff is not ownership or aggregate
readiness proof. Application responses then pass through unchanged, including
errors and redirects. Missing publication markers on readable responses or
repeated transport failure end automatic observation with generic unavailable
feedback, without diagnosing a lifecycle outcome or starting work.
Expose no logs, private values or administrative capabilities.

Extend the existing private Gateway intent, not a second journal. Before replacing
an effect, durably retain both exact authorized route variants under the same
instance/attempt and route ownership. Use scoped ETag-conditional mutation; after
acknowledgement retain the live effect. A lost reply or crash permits inspection
and cleanup of either recorded variant, never adoption of a changed or moved
route. Recovery cleans up rather than resuming startup. Terminal cleanup removes
loading effects even when failed disposable workloads are kept; existing live
kept-route behavior remains unchanged. Uncertain cleanup retains authority and
reports failure.

The current single Route value cannot represent both possible effects across an
unacknowledged replacement. Older runtime readers ignore unknown intent fields
and can discard them on rewrite. Fence those writers through the existing
cumulative state-version mechanism before recording transition authority. Preserve
legacy intents as single effects; the forward step validates predecessor state
without inventing authority or rewriting resource data. No separate migration
engine or downgrade support is introduced.

### Consequences

Existing daemon execution, cleanup and recovery owners gain one publication
transition and its failure cases. Stock Caddy serves embedded assets; there is no
new public daemon endpoint, dependency, server, retention worker or manifest option.
Polling belongs to the browser document and ends on navigation or unavailability.
Scenes without publication incur no loading effects or polling, although upgraded
daemon storage has the new version fence. A page already open cannot distinguish
terminal cleanup from connectivity loss; detailed diagnosis stays on private
administration. Real Caddy and browser evidence is still required to establish
the transition and visible pre-navigation feedback; this proposal claims neither.
