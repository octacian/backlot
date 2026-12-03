---
title: "Manage explicit Linux browser NSS trust with foreground receipts"
date: 2026-12-02
status: accepted
implementation: implemented
summary: "Extend explicit foreground trust commands to selected Linux NSS stores while preserving external effects and stopping retirement on ambiguous store changes."
tags: [gateway, https, trust, browsers, ownership]
supersedes: []
superseded_by: []
related: [/docs/adr/20261113T010112807Z-manage-host-ca-trust-through-explicit-foreground-authorization.md]
tracking: ["https://github.com/octacian/backlot/issues/181"]
implemented_by: ["https://github.com/octacian/backlot/pull/186"]
---

# Manage explicit Linux browser NSS trust with foreground receipts

## Context and Problem Statement

Linux Playwright browsers do not uniformly consume the OS trust managed by the
existing commands. Chromium uses an account NSS database; Firefox uses its selected
profile. Operators need explicit persistent browser trust with the same public-root,
pinning and ownership boundaries as host trust. Per-run browser preparation and
container consumers remain separate work.

## Considered Options

- Document manual imports: little maintained code, but every operator must assemble
  exact targeting, provenance and retirement safeguards.
- Install Firefox policy into its executable or generate launch-time policy:
  supports fresh profiles, but modifies browser installations or requires an
  environment setting, and removing policy does not establish withdrawal from
  profiles into which it previously imported roots.
- Extend foreground commands to explicitly selected NSS stores: reuse stock tools
  and one trust management interface, with explicit Firefox profile selection and
  conservative retirement when exact effect identity cannot be established.

## Decision Outcome

Support explicit Linux Chromium/Firefox NSS store targets in the existing
status/install/retire commands, without automatic browser/profile discovery,
OS-trust installation or elevated execution. The daemon remains a read-only source
of validated managed public CA snapshots; foreground commands alone mutate stores
and write target-specific receipts outside daemon erasure. Legacy OS receipts and
command defaults remain compatible.

Use stock NSS certutil to install the pinned public root for TLS server trust only.
Preserve pre-existing identical roots and settings; refuse conflicting entries
rather than changing external effects. Store observation reports configured NSS
trust independently of actual browser TLS readiness. Require exclusive operator
maintenance with browsers closed; cooperative locks do not exclude external tools.
Journal intent and verify postconditions. Interrupted or ambiguous effects remain
partial and require inspection rather than automatic replay.

NSS certificate bytes, nickname and trust flags do not distinguish an identical
external re-import. Retain exact database file identity, change time and content
with the completed effect and permit automated retirement only while that evidence
still matches. A changed database stops removal, even for an unrelated certificate
edit; fingerprints and impact acknowledgement never adopt external effects.
One atomic target receipt retains all known roots and the database evidence.
Before a Backlot-owned change, verify that evidence and all still-owned entries;
journal intent before the NSS effect. Publish the new database evidence for all
previously proven roots only after verifying that their bytes and trust flags
remain intact. This preserves retirement across verified Backlot installs and
retirements without adopting external drift. Interruption before completed evidence
publication fences the whole target for manual recovery. Database directories and
unrelated certificates are never deleted. Uncertain or incomplete receipts require
manual recovery.

Firefox support requires an explicitly selected persistent profile supplied to
Playwright launchPersistentContext; ordinary launch creates a fresh profile and
does not inherit this installation. Chromium uses the explicitly selected NSS
store for the browser process’s effective launch account. Record supported pinned versions and launch
requirements in the current guides. macOS continues to use existing authorized
OS trust; no browser-specific store management is added there.

### Consequences

There is no new daemon writer, database migration, worker or Go dependency. Stock
NSS tooling becomes an optional prerequisite only for browser-targeted commands.
Receipts add small foreground-only persistence. Store-wide drift fencing can make
retirement manual after ordinary browser maintenance; it preserves the existing
exact-effect ownership guarantee without assuming NSS exposes stable entry
provenance. A future narrower identity mechanism may improve that limitation only
with demonstrated evidence. Per-run isolated stores remain a separate interface.
