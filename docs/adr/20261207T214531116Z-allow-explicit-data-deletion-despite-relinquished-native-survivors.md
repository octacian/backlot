---
title: "Allow explicit data deletion despite relinquished native survivors"
date: 2026-12-07
status: accepted
implementation: implemented
summary: "Allow invocation-scoped acknowledgement of abandoned native writers during reset or destroy without claiming process absence."
tags: [native, recovery, ownership]
supersedes: [/docs/adr/20261020T001700474Z-recover-absent-native-sessions-without-cleanup-receipts.md, /docs/adr/20261021T002507834Z-allow-cooperative-native-process-groups-within-an-owned-session.md]
superseded_by: []
related:
  - /docs/adr/20261201T093314092Z-retain-unacknowledged-docker-container-create-obligations.md
tracking: ["https://github.com/octacian/backlot/issues/153"]
implemented_by: ["https://github.com/octacian/backlot/pull/207"]
---

# Allow explicit data deletion despite relinquished native survivors

## Context and Problem Statement

Losing a guardian and its cleanup receipt can leave reset and destroy blocked even
after the operator stops leftover applications by hand. Force-stop relinquishes
native ownership but deliberately does not authorize later deletion of data those
applications might still use. Without authenticated cleanup or a boot change,
Backlot cannot verify that deletion is safe.

Cooperative session cleanup already accepts unseen-descendant risk. Requiring
stronger absence evidence after authority loss obstructs deliberate recovery
without providing containment. The operator needs an explicit way to accept the
remaining data-loss risk, while ordinary operations retain their fences.

## Considered Options

- Keep independent absence proof mandatory: preserves the existing fence but can
  require reboot for a development-data recovery decision.
- Accept empty process-group or session censuses: adds platform observation and
  race-handling obligations without proving all writers absent; the original
  group alone also misses supported child groups.
- Extend existing force or automatically reuse force-stop consent: smallest
  interface, but conflates accepting surviving work with deleting its data and
  silently broadens existing force contracts.
- Require explicit destructive-operation acknowledgement of native-survivor risk.

## Decision Outcome

Allow reset and destroy to accept `--acknowledge-native-survivors` for the selected
recorded instance. The operator accepts that abandoned native processes may still
run or write while Backlot deletes their data. Backlot does not verify that the
operator stopped them. The flag is the acknowledgement; no second prompt is
required. Existing `--force` meanings remain unchanged.

Require prior explicit relinquishment of the affected native work. Bind the typed
request acknowledgement to the selected instance and its observed abandonment
history, and compare that history under the existing mutation lock before any
waived deletion. Reject stale acknowledgement rather than refreshing it or applying
it to replacement work. Preserve existing named-target selection revalidation.
Missing native launch identity does not prevent acknowledgement of an already
recorded abandonment; it never establishes absence.

Authorization lasts only for that explicit reset or destroy invocation. Do not
persist a reusable deletion grant or infer one from force-stop, retries, daemon
recovery or background cleanup. Partial cleanup leaves the original abandonment
history and warnings intact; a later invocation needs fresh acknowledgement.
Successful destroy retains its existing history-erasure contract. Reset may start
replacement work, but does not transfer this deletion authority to that work.

Waive only the abandoned-native-consumer fence. Active runtime owners still need
joining, and independent container, dependency, shared-resource and ownership
checks still apply. Never signal an observed PID, fabricate a cleanup receipt or
rewrite original exits, collection gaps or cleanup observations. Diagnostics must
identify operator-acknowledged risk separately from verified absence.

This replaces only the mandatory independent-proof requirement for explicitly
acknowledged reset/destroy in the related native recovery and session decisions.
Ordinary cleanup, boot proofs, authenticated supervision and other waivers keep
their existing contracts.

### Consequences

Operators can deliberately recover development data without reboot or a new
process census. Incorrect acknowledgement can cause surviving writers to consume
deleted or replacement data; this is accepted operator risk, not successful native
cleanup. Conservative behavior remains the default.

The change adds request-scoped authorization and stale-history validation to
existing lifecycle paths. It needs no process tracker, platform observer, worker,
new dependency or durable authorization lifecycle. With no acknowledgement, no
additional cleanup authority is active.
