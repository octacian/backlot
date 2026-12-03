---
title: "Use owned per-run Linux Playwright trust contexts"
date: 2026-12-03
status: accepted
implementation: in-progress
summary: "Prepare disposable Linux browser trust through a small application fixture, normal Playwright closure and best-effort cleanup of invocation-owned state."
tags: [gateway, https, trust, browsers, ownership]
supersedes: []
superseded_by: []
related: [/docs/adr/20261202T222354279Z-manage-explicit-linux-browser-nss-trust-with-foreground-receipts.md]
tracking: ["https://github.com/octacian/backlot/issues/184"]
implemented_by: []
---

# Use owned per-run Linux Playwright trust contexts

## Context and Problem Statement

[Issue #184](https://github.com/octacian/backlot/issues/184) needs ephemeral,
parallel browser jobs to trust a selected Backlot public CA without installing
system trust or changing personal profiles. Chromium uses account-local NSS
state on Linux; Firefox uses profile-local state. Persistent enrollment solves a
different problem.

The issue originally requested retention of uncertain effects and browser
settlement before deletion. The owner has explicitly loosened that lifecycle
contract for ordinary trusted browser automation: normal Playwright shutdown and
best-effort temporary-directory cleanup suffice. Full descendant attestation and
crash recovery are not requirements of this proposal.

## Considered Options

- Reuse persistent browser enrollment: shares state and introduces unnecessary
  receipt and retirement duties for disposable runs.
- Use a Firefox launch-scoped certificate policy: supports fresh profiles without
  changing the shared installation, but certificate import grants broader NSS
  trust than the server-only import selected here.
- Document a small application helper or worker fixture using fresh NSS state and
  Playwright launch options: keeps existing application closures and test runner
  structure, with no browser broker or dedicated entry-module protocol.
- Launch a dedicated Node owner before Playwright loads: can isolate framework
  environment caches, but imposes another process and entry point. No demonstrated
  requirement justifies it for browser trust alone.

## Decision Outcome

Use a documented application-owned helper or Playwright Test fixture for host
Linux Chromium and Firefox. It supplies one `BrowserContext` backed by a fresh
profile; `launchPersistentContext` describes the Playwright API, not profile reuse.
macOS, WebKit and container networking remain separate work. No automatic
installation of browsers, NSS tools or host trust is added.

### Public root selection

Hide daemon details behind a small helper that invokes
`backlot gateway trust status --state-dir SELECTED_STATE --json` without
`--fingerprint`. The existing status-with-fingerprint form reads retained receipts
rather than selecting the live daemon root. Check command success and structured
errors, validate the v1 public CA snapshot, and compare its certificate DER SHA-256
to the caller's independently selected expected fingerprint before importing.
The JSON already supplies `ca.certificate_pem`, `ca.fingerprint` and validated
managed provenance; host/effective trust observations do not prove browser trust
and need not be `trusted`.

Keep the expected fingerprint as the simplest explicit authorization input. A pin
copied automatically from the same untrusted bundle does not independently select
a root. Making it optional would require an explicit caller authorization to trust
the selected source under the existing trusted-local-operator boundary; this
proposal does not invent that authorization or add a second mode.

For native use, the helper consumes the validated public snapshot from the CLI;
callers need not locate files or understand private daemon capabilities. For a
remote browser host, transfer only public PEM and the independently selected
fingerprint through the caller's chosen transfer channel, then validate certificate
structure and identity there. A public PEM transfer is not a native managed
snapshot and does not authenticate its own provenance. Do not transfer private
state paths, signing keys or daemon capabilities, or dereference source-host paths
on the receiving host. DNS and listener reachability of the canonical origin
remain caller responsibilities, separate from certificate trust.

### Small fixture lifecycle

The helper creates a unique private temporary directory per invocation, containing
its own HOME, NSS database and fresh profile. Seed only that invocation's store
with stock NSS certutil and server-only `C,,` trust. Chromium receives an explicit
browser launch environment selecting the new HOME and its corresponding NSS
location; Firefox receives its freshly seeded profile. Disable Firefox
enterprise-root inheritance so ambient host trust cannot mask missing-root tests.
Preserve built-in public roots and normal hostname, date and chain verification;
never use TLS bypass. The added root is a CA trust grant, not a hostname restriction.

Use Playwright's per-launch `env` with a copied environment and private HOME/XDG
paths, not mutations of process-wide `process.env`. Each concurrent fixture owns
separate directories. Resolve browser executables using the application's normal
Playwright installation before redirecting the browser environment, so changing
HOME does not accidentally change browser-cache discovery. The
[launcher](https://github.com/microsoft/playwright/blob/v1.64.1/packages/playwright-core/src/server/browserType.ts)
passes this environment to the browser process; no fresh Node entry before
Playwright import is presently justified. Framework-owned temporary files can
follow normal Playwright behavior; enclosing every framework artifact in the run
directory is not a requirement.

A proposed local helper interface, not an existing export:

```js
const publicCA = await readBacklotPublicCA({ stateDir, expectedFingerprint });
await withTrustContext({ engine: 'chromium', publicCA }, async context => {
  const page = await context.newPage();
  await page.goto(origin);
});
```

The helper handles validation and setup; application automation remains an ordinary
in-process callback. A Playwright Test fixture can yield the same context and own
teardown. This does not promise a replacement for every built-in fixture or a
`Browser` object interchangeable with ordinary `launch()`.

In `finally`, await normal context closure (which closes its browser), then attempt
removal of only the directory created by this invocation. Apply the same cleanup
to setup failures and browser crashes; a crash alone does not retain the tree.
Cancellation follows the application's ordinary test-runner and Playwright
shutdown paths. Report launch, automation, close and removal errors without hiding
the original failure. There is no custom supervisor, descendant enumeration,
settlement attestation, receipt registry, scavenger or recovery protocol. Never
adopt or remove a supplied existing profile, host store or peer directory.

Normal closure is the browser-process lifecycle boundary, not proof that every
possible descendant has settled. Force termination of Node, the OS or the machine
can prevent finalizers and leave temporary state or browser processes, as with
ordinary Playwright jobs. Cleanup errors identify the invocation's temporary
location; this is a usual temporary-directory limitation, not a requirement to
retain all state or recover manually through a new protocol. Save wanted
diagnostics through ordinary Playwright APIs before teardown; interrupted
downloads and unflushed traces have no retention guarantee.

### Consequences

Record tested Playwright/browser versions, executable choice and Linux platforms
in the delivered recipe. The current persistent-store baseline is Playwright
1.64.1 with bundled Chromium 156.0.8078.4 and Firefox 157.0; it is not evidence that
this proposed fresh-profile fixture works. Delivery still requires real canonical
HTTPS success for both engines and rejection of missing/wrong roots and normal
hostname/date errors, without ambient trust masking negative controls. Confirm
concurrent fixtures remain independent and teardown touches only owned state.

Versions describe evidence, not a runtime allowlist. Do not gate on an exact
Playwright version or executable, or require renewed manual evidence as permission
to upgrade. Use normal Playwright compatibility and error reporting; an upgrade
that actually breaks launch or trust fails normally. Initial runtime evidence
establishes delivery, not a recurring approval bureaucracy.

This adds a small optional recipe/fixture and stock-tool prerequisites, with no
daemon writer, API/schema change, persistent enrollment or work while unused.
Browser launch and fresh Firefox NSS-profile feasibility still need runtime
proof; source inspection establishes a plausible smaller interface, not shipped
support. If a concrete browser dependency requires environment setup before
Playwright loads, investigate that narrow constraint rather than defaulting to a
general process framework. Architectural acceptance does not establish runtime
support; implementation and the initial browser evidence remain outstanding.
