---
title: "Check releases explicitly and upgrade through verified foreground maintenance"
date: 2026-12-08
status: accepted
implementation: in-progress
summary: "Refresh advisory release observations in explicit diagnostics and stage consented script or Go upgrades through the existing ownership-held replacement helper."
tags: [release, installer, cli, compatibility, security]
supersedes: [/docs/adr/20261028T235219299Z-install-verified-releases-with-bounded-daemon-maintenance.md]
superseded_by: []
related:
  - /docs/adr/20261028T235219299Z-install-verified-releases-with-bounded-daemon-maintenance.md
  - /docs/adr/20261028T062335915Z-ship-self-contained-setup-and-daily-backlot-skills.md
  - /docs/adr/20261026T020229927Z-reuse-exact-main-ci-and-prepare-verified-release-drafts.md
tracking: [https://github.com/octacian/backlot/issues/202]
implemented_by: [https://github.com/octacian/backlot/pull/219]
---

# Check releases explicitly and upgrade through verified foreground maintenance

## Context and Problem Statement

[Issue #202](https://github.com/octacian/backlot/issues/202) requests available-release
reporting, consented self-upgrade and optional matching skills. The current
[installer decision](/docs/adr/20261028T235219299Z-install-verified-releases-with-bounded-daemon-maintenance.md)
already supplies verified archives, old-CLI shutdown and selected-state ownership
through atomic replacement. Executable metadata identifies Backlot but cannot
distinguish a script installation from a copied archive. Normal operations must
remain independent of release-service availability.

This decision replaces that installer decision, preserving its maintenance
and trust guarantees while adding installation receipts and staged Go upgrades.

## Considered Options

- **Explicit diagnostics without a cache:** least persistence, but cannot surface
  updates during ordinary commands or remember a notice across invocations.
- **Refresh on every command or run an updater:** fresher observations, but adds
  network latency or worker cancellation/lifetime obligations to unrelated work.
- **Recognize only build identity and the default path:** avoids a receipt, but
  silently adopts manually copied releases. Refusing every archive installation
  avoids adoption but removes script self-upgrade.
- **Advisory diagnostic cache and installer receipts:** retain bounded observations
  and conservative provenance without a service or automatic mutation. Choose this
  option; missing information is an acceptable reason for manual installation.

## Decision Outcome

Only explicit `version` and `doctor` refresh missing/stale public release
observations, with a two-second total budget. Successful observations are fresh
for 24 hours; failures retain stale data and defer another diagnostic attempt
for one hour. Ordinary human commands may show a cached newer-release notice
once per observed version, without network requests or workers. Cache loss or
write failure may repeat a notice; observing every published release is not
guaranteed. `BACKLOT_NO_UPDATE_CHECK=1` and CI suppress automatic diagnostic
refresh and notices. Machine/protocol invocations emit no incidental notice;
explicit diagnostic JSON may contain structured caller observations. Availability
and cache failures never change ordinary command outcomes or doctor health.

`upgrade` resolves a fresh published stable target independently of the advisory
cache. Recognize canonical stable `vX.Y.Z` identifiers, without prerelease/build
suffixes or leading zeros; this does not change release publication policy.
Disclose the commands and selected state before effects and require upgrade
confirmation, or explicit `--yes`. JSON execution requires `--yes` and a typed
plan before execution; child text cannot enter its structured stream.

Permit script self-upgrade only at the standard user installation path with a
safe installer receipt matching the executable path, version and digest. An
official installer rerun with a receipt-capable verified helper can establish a
missing receipt only after verifying the installed bytes against its verified
selected release. Older supporting helpers retain verified installation and
maintenance without minting provenance; later upgrades use the official installer.
Permit Go self-upgrade
only for an unreplaced, stable module installation at the active Go bin path.
Refuse ambiguous, custom, package-managed, pseudo-version and development builds
with manual instructions. Receipts record local installation provenance, not
publisher authentication, and never relax executable ownership checks.

Script upgrades use the canonical repository installer with an exact-target
precondition that rejects a changed latest release. Go upgrades install the exact
module tag into a private destination-local stage, then use the same replacement
helper. Preserve archive/checksum/identity verification, safe paths, monotonic
updates and a revalidated atomic rename under selected-state ownership. Only the
compatible old CLI requests shutdown; it retains workload/data/CA ownership.
Running-daemon shutdown still requires its separate terminal consent, counts and
listing, even with `--yes`. Failed or uncertain cleanup, cancellation and
pre-replacement failure preserve the old executable. Join children before
temporary cleanup; never open/migrate the database or force/retry/restart the
daemon. Other state roots remain the operator's responsibility. Leave the
selected daemon stopped for explicit startup.

Skills remain opt-in after successful binary installation. When `npx` is present,
invoke the reviewed pinned skills installer against the installed release tag,
selecting `backlot-setup` and `backlot`. Use project scope and upstream interaction
for agent/destination selection; document global installation separately. Missing
`npx` supplies manual instructions. Reject interactive skills in JSON mode before
effects. Skill failure reports the successful binary installation separately;
skipping skills never changes binary installation. Do not inspect or maintain
agent lock files or automatically refresh installed skills.

### Consequences

The foreground CLI owns a permissioned per-user advisory cache; the installer
helper owns a small versioned receipt beside the standard executable. Safe atomic
writes and bounded/nonblocking coordination keep unrelated commands independent.
Binary replacement and receipt writing are not one transaction: a receipt failure
after rename reports the installed binary truthfully and requires a verified
installer rerun before another self-upgrade. Stale receipts never authorize it.
Disabled checks leave existing files inert; there is no polling, worker, daemon
API, database migration or new mandatory runtime dependency. Only explicit skill
installation invokes Node tooling. Named CLI observation/results belong in
`api/v1`; the caller must not claim its identity describes the daemon.

Maintainers own release-response validation, cache/receipt safety, install
detection, both staged upgrade paths and supported-platform regression evidence.
Checksums still detect corruption rather than authenticate publishers. Historical
script installs need a verified installer rerun; conservative refusals and stale
offline observations are deliberate limits, not reasons to add automatic adoption
or recovery machinery.
