---
title: "Allow explicit exact-origin Chromium mapping in container recipes"
date: 2026-12-03
status: accepted
implementation: in-progress
summary: "Allow an opt-in Chromium recipe that derives one browser mapping from the current container's declared Engine mapping while retaining canonical TLS."
tags: [gateway, https, trust, containers, browsers, networking]
supersedes: []
superseded_by: []
related: [/docs/adr/20261014T215536946Z-extend-managed-https-to-explicit-container-consumers.md, /docs/adr/20261016T201500000Z-support-explicit-linux-managed-https-reachability.md, /docs/adr/20261202T222354279Z-manage-explicit-linux-browser-nss-trust-with-foreground-receipts.md]
tracking: ["https://github.com/octacian/backlot/issues/112"]
implemented_by: ["https://github.com/octacian/backlot/pull/190"]
---

# Allow explicit exact-origin Chromium mapping in container recipes

## Context and Problem Statement

Issue #112 reports that container Chromium needs browser-local trust and an
explicit resolver mapping beyond the existing public-root mount and Engine
host-gateway declaration. Real CLI/daemon/Caddy/container Chromium proof now establishes trusted canonical
navigation and page-origin requests, trust rejection and loopback-only refusal. Ordinary OS lookup cannot establish browser
reachability. The existing managed container contract excludes numeric copying
and DNS substitution; host/browser ordinary-DNS evidence must remain distinct.

## Considered Options

- Keep the current boundary and run Chromium natively: smallest immediate path,
  but leaves container adopters maintaining their own bootstrap.
- Use an operator-owned real suffix with compatible DNS/listeners and external
  TLS: avoids special localhost behavior but adds DNS/certificate operations and
  changes managed-origin policy. It remains a credible existing deployment path.
- Permit a narrowly explicit Chromium recipe for the existing managed origin:
  reuses container declarations and avoids daemon networking changes.
- Host networking: weakens isolation and leaves the existing owned bridge
  contract, so it is disproportionate to this recipe.
- General browser adapters or daemon resolver/address propagation: larger shared
  contracts and lifecycle costs than the reported consumer requires.

## Decision Outcome

Accept the explicit recipe following independent architectural review, owner
acceptance and real CLI/provider/browser proof. Initially bound the recipe to Linux amd64 local rootful Engine
IPv4 bridges and native managed Caddy with operator-selected reachable HTTPS
binding; administration remains loopback.

The adopter explicitly selects one canonical HTTPS origin, its read-only public
root file and browser mapping. At every fresh container/browser launch, derive
only that origin hostname's IPv4 destination from the current container's exact
Engine-generated hosts entry. Reject absent or ambiguous entries rather than
falling back to container loopback or guessing daemon addresses. Recreate the
container and browser after network changes; never persist a numeric mapping.
A fresh browser process limits resolver cache lifetime to that launch.

The rule applies only to the selected hostname and HTTPS port, with no wildcard
or unrelated-host remapping. Retain the URL, HTTP Host, TLS SNI, certificate
hostname and date verification. Chromium's process-level resolver rule is not an
origin authorization boundary: application navigation and redirects still need
normal application policy. Do not advertise it as ordinary DNS compatibility.

Create a disposable browser HOME, NSS database and profile; import only the
explicit public root using stock NSS tooling. Mount no keys or private CA
directories. Keep Node and other native-client trust independently explicit.
Use ordinary Playwright close and best-effort removal of only recipe-created
state, followed by existing container teardown. Promise no crash supervisor or
recovery service. No host/global trust, DNS or network mutation is added.

### Consequences

The maintained surface is an adopter recipe/bootstrap rather than a new daemon
API, schema, persistent receipt, migration or background worker. Only invoking
containers create browser state; unused installations do nothing. Existing
container recreation owns mapping refresh. Optional application dependencies are
Playwright/Chromium and NSS certutil, explicitly provisioned by adopters.

Record tested versions and topology. Pin the evidence fixture for reproducibility;
do not enforce exact browser versions or require upgrade approvals in product
behavior. Versions describe evidence rather than upgrade permissions.
The recipe is an explicit exception to the existing no-copy/no-substitution
support language only; other container and native contracts stay
under their existing decisions.
