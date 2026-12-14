<!-- Generated from docs/cli.md; run make skills-generate. -->

# CLI reference

This reference describes the current executable. Use `backlot COMMAND --help`
for its complete options. Contributor build/test tooling lives in
[Testing and tooling](https://github.com/octacian/backlot/blob/ab8c1702dc59fb0fb913d32fee7f51b952179766/docs/testing.md#commands).

Manifest argv entries may be scalar strings or [explicit composed values](manifest.md#compose-explicit-values),
with one resolved value per argument. Arguments forwarded after `--` stay literal;
Backlot performs no shell expansion and rejects sensitive manifest argv before effects.

## Commands and defaults

In the tables, `SCENE`, `ID`, `SERVICE_ID`, `NAME` and `PATH` are placeholders.
Options belong to the implementing action; `--json` and `--verbose` (`-v`) are global. Examples place
Backlot options before `--`, which protects forwarded arguments. Commands do
not autostart a missing daemon. Unless stated otherwise, daemon-backed actions
accept `--state-dir PATH` and operate only in that daemon's scope.

| Command | Target, defaults and effects |
| --- | --- |
| `scene list [--project PATH]` | Offline sorted declared scenes; no setup/tool/provider prerequisites |
| `scene describe SCENE [--project PATH]` | Offline graph and named prerequisites, without values or readiness claims |
| `config show [--project PATH] [--config PATH] [--state-dir PATH]` | Validated safe caller layers/candidates and prospective defaults; no executable/provider probes |
| `project setup [--project PATH] [--config PATH]` | First terminal setup enrolls private inputs/tools; existing setup inspects. See edit options below |
| `project diagnose [--project PATH] [--config PATH] [--section SECTION] [--limit N] [--cursor TOKEN]` | Bounded recovery candidates, exact preview commands and safe blocker remedies |
| `project reassociate --project PATH --checkout-id CHECKOUT_ID [--project-id PROJECT_ID] [--config PATH]` | Read-only exact-owner repair preview; explicit `--apply --preview DIGEST` commits daemon associations |
| `plan SCENE [--project PATH] [--config PATH] [-- ARGS...]` | Offline selected input/seed/tool resolution; no daemon/provider effects |
| `prepare SCENE [--project PATH] [--config PATH]` | Daemon records metadata only; returns disposable lease when applicable |
| `run SCENE [--project PATH] [--config PATH] [-- ARGS...]` | Execute; persistent returns at readiness, disposable after collection/cleanup |
| `task run TASK --scene SCENE [--project PATH] [-- ARGS...]` / `task run TASK --instance ID [-- ARGS...]` | Explicit finite native task against an already-ready persistent parent; returns its independent leased execution result |
| `scene start SCENE [--detached/-d] [--project PATH] [--config PATH] [-- ARGS...]` | Human interactive terminals own a new persistent attempt; detached/machine mode ensures readiness in the selected checkout |
| `restart ID [--config PATH] [-- ARGS...]` / `scene restart SCENE [--project PATH] [--config PATH] [-- ARGS...]` | Persistent only; read current recorded project/config sources and apply compatible drift, retaining data |
| `reset ID [--config PATH] [-- ARGS...]` / `scene reset SCENE [--project PATH] [--config PATH] [-- ARGS...]` | Persistent only; stop, remove old owned generation, then start fresh; destructive |
| `stop ID` / `scene stop SCENE [--project PATH]` | Stop selected runtime/routes, release verified-unused instance networks and retain data; named stop uses recorded selection |
| `activity [--limit 100] [--after CURSOR]` | One bounded scope-wide activity page, exact infrastructure blockers and recorded/observed provenance |
| `stop --all` | Fence workload admission and attempt all safely identifiable workloads with live compact outcomes; retain data and infrastructure; no ID or force |
| `destroy ID` / `scene destroy SCENE [--project PATH]` | Remove owned runtime/data, then erase attempt results/logs/artifacts; export first |
| `checkout destroy [--checkout PATH \| --checkout-id ID]` | Preview checkout-wide destruction; confirm interactively or apply an exact reviewed digest |
| `orphan cleanup` | Preview eligible missing-checkout cleanup in the selected state root; explicit confirmation required |
| `history ID [--limit 100] [--after CURSOR]` | Newest-first retained attempt summaries |
| `inspect ID --attempt ATTEMPT` / `inspect ID --last-completed` | Exact retained result/provenance; mutually exclusive selectors |
| `history prune ID [--older-than D] [--keep N] [--dry-run]` | Union selection; requires age and/or count; protects runtime/cleanup obligations |
| `inspect ID` / `status ID` | Current redacted instance; destroyed identities omit execution; no manifest needed |
| `scene status SCENE [--project PATH]` | Recorded persistent selection; successful `not_found` has no result |
| `status ID --follow` / `scene status SCENE --follow` | Sample without owning runtime; `--interval 1s` (100ms–1m), `--duration 30m` (1s–24h) |
| `checkout list [--checkout PATH]` | One checkout, default enclosing Git checkout; same recorded filters/pagination as list, without --project |
| `list` | Daemon-wide by default; one page of recorded history, including destroyed records; `--limit 100` (1–100), `--after NEXT_AFTER_ID` |
| `logs ID [--component NAME] [--follow]` | Retained log chunks; follow observes until runtime settles/interruption |
| `logs ID --page` | Finite page; `--component`, `--attempt`, `--stream stdout\|stderr`, `--after`, `--limit 100` (1–1000) |
| `fixtures ID [--component NAME]` | Discover fixture names with sensitive values redacted |
| `secret ID NAME --component NAME` | Explicitly reveal one sensitive fixture; protect output |
| `export ID --output PATH [--attempt ATTEMPT] [--wait[=SECONDS_OR_DURATION]] [--allow-partial]` | Publish current or exact retained settled attempt to a new caller-owned destination; observer only |
| `doctor` | Daemon access/paths only; selected scopes and opt-in probe described below |
| `renew ID --lease-token TOKEN` | Explicitly renew disposable lease; capability from initial preparation, never inspection |
| `cancel ID` | Cancel preparation/execution using recorded identity; no new work |
| `infra start [--config PATH]` | Start compatible administration, then the selected managed gateway; preserve the daemon on partial failure |
| `infra status` | Compatible API/listener readiness plus one bounded recorded activity page; no startup or recovery |
| `infra stop` | Clean up workloads and owned infrastructure by default, stream progress, then verify held state ownership; retain data/CA/history |
| `daemon start [--startup-timeout 5m]` / `daemon serve` | Background recovery/handshake with a positive wait / foreground service; capture startup environment and policy |
| `daemon status` / `daemon config` | Connectivity/compatibility / active policy; neither reloads configuration |
| `daemon stop` | Cancellable shutdown; preserve the compatible stopping result after cleanup and ownership release |
| `gateway start [--config PATH]` / `gateway restart [--config PATH]` | Managed Caddy only; first selection loads explicit/default file, later omission uses retained settings |
| `gateway status` / `gateway stop` | Observe owned process/listeners / stop without removing CA or retained configuration |
| `shared list` / `shared inspect SERVICE_ID` | Recorded shared server identities, allocations and state |
| `shared start SERVICE_ID` / `shared restart SERVICE_ID` | Start/restart one recorded server retaining data |
| `shared stop SERVICE_ID` / `shared destroy SERVICE_ID` | Stop/retain storage or remove allocation-free server/data; consumer fences still apply |
| `contracts [--daemon]` | Focused installed/daemon read capabilities, not a complete flag catalog; state-dir requires daemon mode |
| `schema manifest\|machine\|private` | Raw installed schema, without runtime effects |
| `install-replace --stage PATH --destination PATH --version TAG [--state-dir PATH]` | Foreground installer helper; terminal consent and lock-held atomic replacement; see below |
| `version` / `licenses` | Caller identity and advisory release/install observations / embedded license and notices; no daemon |
| `upgrade [--yes] [--skills] [--state-dir PATH]` | Fresh stable upgrade for recognized installs; separate daemon-stop consent; see [release observations and self-upgrade](operations.md#release-observations-and-self-upgrade) |

Stop retries network cleanup even for stopped records; named stop may report
`already_stopped` after releasing networks. Consumer, provider or ownership failures
require correction and retry; see [network cleanup](containers.md#ownership-and-recovery).

### Command interruption

SIGINT/SIGTERM requests cooperative cancellation of work initiated by `run`,
scene/task startup, lifecycle mutations, gateway/shared controls, infrastructure
controls and cleanup application. The daemon reserves control before effects, so
an interrupt can address the command even before its acceptance reply arrives.
Use matching binaries; an unsupported reservation fails before submitting work.
Cancellation acknowledgement describes intent, not completed cleanup. Current
owned cleanup settles; later independent actions, including replacement startup,
stop at safe checkpoints. Completed effects are not rolled back or restarted.

Clean confirmed interruption exits 130 for SIGINT or 143 for SIGTERM. Independent
application, collection and cleanup failures retain their outcome; unknown delivery
or completion returns 1. Cancellation after completed work or shutdown commitment
is too late and keeps the original result. No aggregate operation deadline is added.
Individual provider, lock, stop-grace and owner-join limits still apply.

A second Ctrl-C exits observation promptly without waiting for cancellation delivery,
output or settlement. Best-effort human/typed output distinguishes acknowledged
intent from unknown delivery and warns that cleanup may continue. Known failures
remain failures; otherwise this observer escape exits 130. It never force-kills a
workload. Keep the state root and known IDs for inspection and explicit recovery.

A persistent start that joins an existing attempt only observes it: interrupt ends
that observation without stopping the original initiator's attempt. Passive
status/log following also ends observation on the first signal, using 130/143,
without stopping or renewing runtime. Caller timeout, disconnect and broken output
are not explicit cancellation. Existing disposable leases and attached ownership
still govern client loss. Attached starts cannot adopt an existing attempt.

Export cancels only its own wait/publication. An optional diagnostic container
probe cancels and joins its own cleanup, never the diagnosed workload. Finite
metadata/retention writes keep their transaction and unknown-reply semantics;
local setup stops before the next save after interrupted input. Foreground trust
and installer helpers retain their OS authorization, receipt and child-join
boundaries. Signals to foreground `daemon serve` require committed safe shutdown.

### Infrastructure lifecycle

`infra start|status|stop` selects exactly one default or explicit `--state-dir`.
Start reuses retained managed gateway settings when `--config` is omitted; only
an unconfigured scope considers the default machine file. Missing default or
machine configuration without Caddy permits daemon-only use. Invalid/unreadable
configuration fails; explicit settings conflicting with retained managed settings
are rejected. External Caddy stays operator-owned and is not probed or stopped.
Host-only use needs no Docker. A failed gateway start leaves compatible
administration available and returns nonzero with its partial `InfraResponse`.
No rollback or automatic scene startup occurs. Managed start/restart, including
an already-running gateway start, also makes one bounded retry of eligible retained
scene-route cleanup; [managed recovery](https.md#managed-gateway-recovery) defines
selection, cancellation and partial failure. A cleanup failure leaves the gateway
running and returns nonzero; `infra start` reports the running gateway and an
independent error in its partial response.

`infra status` returns `InfraResponse`: selected directory, daemon generation,
compatible API access, managed process/listener readiness, aggregate `ready`,
independent error and inspection guidance. `recorded_activity` is one bounded
recorded page, with its own completeness/cursor and admission fence. Blockers,
ports, origins and shared-server status in that page are not provider probes;
incomplete/changing pages never prove absence. An absent daemon leaves retained
resources and external gateway readiness unknown. Reads do not open the database,
start administration or recover resources. Infrastructure readiness does not
establish DNS, application readiness or certificate trust.

`infra stop` needs no cleanup flag, prompt, force or timeout. It fences admission
and revokes preceding tickets, joins workload/diagnostic owners and performs
recoverable workload cleanup. Before commitment, cancellation stops further
scheduling and leaves administration available after current actions settle;
revoked tickets and individual unfinished-owner fences remain. The listener,
database, state lock and expiry management stay available in this phase. Stopped
workloads are not restarted and issued cancellations cannot be retracted.

Commitment occurs before administrative gateway/shared teardown. After commitment,
cancellation is too late and required shutdown finishes. Only the initiating
command controls cancellation; additional shutdown callers join observation and
their first signal only ends their own observation.
Legacy stop, foreground termination and server faults serialize commitment against
cancellation. Cancellation winning first keeps that operation's cancelled result;
later required shutdown uses a fresh identity after settlement.

Data, credentials, CA identity and history remain. Human output is live; `--json`
emits `InfraStopRecord` NDJSON: `accepted`, `phase` (running/succeeded/failed),
`target` (stopped/failed/unattempted), terminal `cleanup`, and foreground `completion`.
Local `control` and escaped `observation` records distinguish cancellation delivery
from completion. A cancelled cleanup sets `cancelled: true` and foreground
`completion.state=cancelled`, with retained administration rather than shutdown
success. Independent phase/target failures still return nonzero.

Successful `completion.state=complete` requires successful cleanup, acquisition
of the existing state lock, socket removal and stable private path identities;
the foreground holds the lock while emitting completion. A cleanup record or lost
connection alone does not prove ownership release. Missing terminal/completion
records mean unknown; inspect the same scope rather than automatically retrying.
An unjoined owner retains process/storage/lock ownership until it joins.
Already absent administration reports `completion.state=absent` with nonzero
`cleanup_unknown`; it cannot prove retained resource cleanup and performs no
provider cleanup. An observed replacement generation is diagnostic and is never
stopped implicitly.

`daemon stop` uses the same cancellation/commitment boundary and waits for ownership
release, while keeping its successful single `DaemonStatusResponse` with `stopping`
for installer compatibility. The historical `/v1/stop` endpoint remains committed
and its stopping response proves successful cleanup, not final lock release.
The installer still invokes the matching old CLI and holds its own state ownership
through replacement. `gateway stop` remains gateway-only: inspect `activity` or
use explicitly authorized `infra stop` when published workloads block it.

### Installer replacement

`install-replace` is the text-only foreground adapter for the verified
[release installer](operations.md#release-installer-and-updates), not a general
command runner. It requires distinct absolute stage/destination executable paths,
a private stage directory directly beneath the safe destination parent, and a
matching stable release identity. It opens no database. The default or explicit
selected state root may be created with its standard private lock if missing.
It runs only the recognized old executable's compatible `activity` and daemon
status/stop commands, requires tty `y`/`n`/`l` consent for a running daemon, and
holds state ownership through fixed rename. Success leaves the daemon stopped; cancellation, unknown
cleanup or pre-rename failure preserves the old executable. Inspection is bounded
by one minute and 100 activity pages; changing membership never proves absence.
Individual old commands have 45 seconds, and shutdown lock waiting has 30 seconds.
Interrupt cancels subprocesses and joins them. Human consent waits
until answered, EOF or interruption. `--json` is rejected with `invalid_arguments`;
there is no successful JSON result. Shell installation options/policy and
capability requirements are maintained in the installation guide.

`--receipt` is used by the verified shell installer to record script provenance.
A same-version receipt bootstrap requires byte equality with the verified stage;
receipt failure after rename reports successful binary installation separately.
The staged Go upgrade path uses the same maintenance helper without a script
receipt. These paths recognize canonical stable `vX.Y.Z` identifiers; release
publication policy remains separate.

### Release observations and upgrade output

`version` includes `release` (latest known tag, successful observation time, and
`fresh`, `stale`, `unavailable` or `disabled` status) and `installation` (`script`,
`go` or `unknown`, executable path and any refusal reason). CLI doctor adds these
under `executable` with caller identity in every diagnostic scope. They never
identify the daemon's build or change diagnostic health. See
[cache, opt-out and detection](operations.md#release-observations-and-self-upgrade).
Ordinary commands perform no release request; machine/protocol output gets no
incidental notices.

`upgrade --json --yes` emits typed `UpgradeRecord` NDJSON: a `plan` containing the
fresh target, installation, selected state directory and argument vectors, then a
`result` with independent `installed`, `receipt`, `skills` and optional `failure`.
Pre-plan validation errors remain a single typed error. Child output is captured;
interactive `--skills` is rejected before effects. A failure result returns nonzero
without an additional JSON error document. Human mode displays the plan before
terminal `y/n`; `--yes` only approves this prompt. The separate running-daemon
maintenance consent remains mandatory. EOF/interruption cancels before replacement;
accepted shutdown may still finish. Each child runs in a private process group. The CLI retains its unreaped leader
through TERM, a five-second grace, KILL when needed and bounded confirmation of
no live group members before joining it and cleaning stage inputs. This observes
the owned group, not escaped sessions. Unconfirmed settlement reports failure and
retains private upgrade inputs for diagnosis instead of deleting possibly live
inputs. Interactive children receive the caller's foreground terminal temporarily;
restoration is joined on success, cancellation, failed start and output failure.
Each child has a 15-minute execution budget. Cleanup retains a five-second
grace and a separate bounded confirmation budget; terminal restoration is also
bounded independently. Success leaves the daemon
stopped. Receipt or skill failure reports an installed binary truthfully and does
not retry or roll back effects.

### Scope-wide activity and workload stop

Use the same `--state-dir` for every command; omission selects the default daemon.
This scope includes recorded projects and worktrees, not every process or state
root on the computer. Neither command reads current manifests, enrolls markers,
repairs registration nor recomposes retained sources.

```sh
backlot activity --state-dir /private/backlot --json
backlot activity --state-dir /private/backlot --limit 10 --after NEXT_AFTER --json
backlot stop --state-dir /private/backlot --all --json
```

`activity` returns `ActivityResponse`: workload/shared entries, recorded managed
gateway status, current preparing-admission count and admission-closed flag.
Workload summaries include current consumer settlement, kept work, recorded
ports/origin and an owner observation (`running`, `joined`, `absent`) in the
reported daemon generation. A joined finite execution owner can still retain
healthy kept services; `kept` and settlement describe those remaining obligations.
Historical status and current settlement can differ:
`interrupted` does not prevent verified release. Use `inspect ID` for historical
outcome, collection gaps and worst native confidence. Recorded server status,
ports and origins do not establish provider health or live listeners. No provider
probe runs and no private capability, command, hydrated input or credential is
included. Shared entries retain their actual `last_transition`; reads never
refresh it.

Each workload's `blockers` names the exact shared service ID or selected managed
gateway guard. `stop` also means restart is blocked. Shared `destroy` means a
retained allocation must first be explicitly released: an allocation can block
destroy while allowing stop. Parent settlement includes dependent task identities.
These diagnoses use the actual lifecycle predicates, including the exact-attempt
route-only recovery exception. Ordinary output suggests `stop ID`, or explicit
`destroy ID` for an idle retained allocation; destroy removes data and history.
JSON callers can construct those commands from validated recorded IDs. Preserve
this command's state directory when acting on them.

Pages contain at most 100 entries and 512 KiB of encoded entries. Reads charge
skipped records and dependent settlement/release-proof scans against 10,000 scans
and 64 MiB per page. Owner observation also refuses more than 10,000
current lifecycle owners. `next_after` resumes after the last fully evaluated record;
`complete: false` means the observation is incomplete, even with no entries.
An entry that cannot fit or be evaluated within a fresh page fails with
`scope_too_large`; use known recorded IDs for diagnosis. Changing membership and
pagination never prove global absence. A settled workload without a retained
shared allocation is omitted; shared server intent remains visible.

`stop --all` requires explicit all intent, no positional ID, and no `--force`
option (including `--force=false`). It closes admission before selection and
permanently invalidates earlier prepare/run/attached/scene/task/restart/reset
tickets, including requests resolving inputs or waiting for a lifecycle lock.
Reopening cannot revive an old ticket. Already-registered queued execution is
selected too. Reads, renewal, ordinary cleanup and explicit infrastructure
controls remain usable. Preceding admissions have a 20-second join budget;
an unjoined owner remains unresolved and cannot launch through a revoked ticket.

Bulk stop has no fixed target/owner count, aggregate scan/byte ceiling or total
timeout. Compact bookkeeping and total output grow with the selected scope.
Cleanup is serial and uses individual lock waits, configured stop grace and
existing owner/provider deadlines. A busy target gets a bounded wait, then an
unresolved result; independent targets still receive their own stop attempts.
Dependent tasks join before parent resources are released. Unknown ownership is
never a force bypass. Unreadable state makes selection incomplete; safely
identifiable independent targets can still stop, but an unreadable task binding
can prevent proving which parent resources are safe to release.

Human output prints one compact outcome as each target wraps up, then a summary
of stopped, failed, unresolved and cancellation-unattempted counts plus affected IDs for inspection.
Detailed diagnostics remain available through `inspect ID` and `activity` in the
same state directory. `stopped` means successful verified runtime cleanup;
`failed` includes collection failures even when runtime settlement is complete;
`unresolved` means cleanup could not finish or release could not be proved.
`collection_failed` preserves a known collection gap even on a skipped target and
keeps the operation unsuccessful. `unattempted` means cancellation prevented
starting that selected target; it does
not imply the target was stopped. Cancellation during selection leaves selection
incomplete without inventing a count for unseen work.

`--json` emits typed `StopAllRecord` NDJSON: `accepted`, one `target` event per
selected identity, then `summary`. Local `control` events report cancellation
delivery independently of target outcomes; `observation` reports an intentional
second-Ctrl-C escape. Every event carries `api_version`,
`daemon_generation` and a transient `operation_id`. Target events carry the
identity, selected attempt/generation when readable, outcome, short controlled
reason and last observed settlement state; they do not embed detailed blocker lists.
The summary carries counts, failed/unresolved/unattempted ID lists, `cancelled`, `admissions_joined`,
`selection_complete`, optional `selection_failure` and a `partial_failure` error
for independent failures or unresolved work. Clean cancellation can leave
unattempted targets or cancelled selection without a failure. ID lists grow with the operation. Partial failure returns nonzero
without replacing useful target events with an error-only result. Missing the
final summary leaves overall completion unknown; earlier target observations
remain useful. Never automatically retry a lost stream.

Client and daemon require the `stop-all-control/v2` request contract and a
side-effect-free control reservation before execution. The reservation binds one
operation to one daemon generation. Unused reservations expire after one minute;
accepted operations have no aggregate expiry. Older daemons cannot accept the new
control setup; new daemons reject the old execution contract before effects.
Use matching binaries; there is no silent fallback to the former finite result.
The temporary fence reopens when coordination settles unless daemon shutdown has
permanently closed admission. Completion describes this finite selection; it
does not promise that the daemon stays idle afterward.

Bulk cancellation suppresses investigation keep and retains persistent **and
bulk-cancelled disposable** data, allocations, paired credentials, history and
evidence. Only authenticated runtime resources are released after joining their
consumers. Idle retained data, shared servers, gateway and daemon are left alone.
Previously accepted destructive cleanup and application writes cannot be undone.
Ordinary disposable completion/cancellation keeps its existing cleanup policy.

SIGINT/SIGTERM requests cooperative cancellation through the exact pre-effect
control handle, including before observed acceptance. Cancellation acknowledgement
is separate from completion: the CLI reports acknowledged, too-late, rejected or
unknown delivery and continues observing necessary safe settlement. No later
independent target or cleanup action is admitted after acknowledgement. An already
started indivisible effect or execution owner can finish; issued workload
cancellations cannot be retracted. Known collection/cleanup failures remain failures.
Clean confirmed cancellation exits 130 for SIGINT or 143 for SIGTERM. Unknown
acknowledgement/completion and independent failures exit 1. Too-late cancellation
preserves the operation's completed result.

A second Ctrl-C immediately abandons observation, without repeating cancellation
or waiting for cancellation delivery, output or cleanup. Best-effort human/typed
output warns that cleanup may continue and distinguishes acknowledged cancellation
from unknown delivery. Completion stays unknown unless the summary was already
observed. This intentional escape exits 130 unless a known failure requires 1;
it never force-kills workloads or releases daemon ownership.

Caller timeout, slow/broken output and accidental disconnect alone do not request
cancellation. Started kept/recovery cleanup retains its registered shutdown-joined
owner and exact-attempt serialization until it finishes, including after the fence
reopens. There is no durable operation journal, replay or automatic retry. After a
missing reply or daemon loss, inspect activity and known targets in the same scope
and explicitly retry residual work. Handles cannot address a replacement daemon.

### Checkout and orphan cleanup

`checkout destroy` selects all recorded instances owned by the enclosing Git
checkout, or an exact existing `--checkout PATH`. Use `--checkout-id ID` from the
preview to select an immutable recorded checkout even after its directory is gone.
`orphan cleanup` discovers missing-checkout candidates in the selected daemon/state
root. Neither command follows `list` pagination or scans host-wide resources.

Both preview runtime effects and permanent loss of owned data, shared-database
allocations, attempt results, logs and artifacts. Shared servers, caller-owned
exports and unowned external data survive. Export first; active producers must
stop/join before export, and incomplete evidence can require `--allow-partial`.
Blocked targets remain visible with `inspect ID` guidance; aggregate cleanup has no
force override. Destroyed identities with pending authorized evidence erasure are
included for retry.

Human terminal output previews then asks `Apply this cleanup? [y/N]`. Declining,
EOF or interruption before application performs no deletion. JSON and noninteractive
human output only preview. Apply with the returned digest:

```sh
backlot checkout destroy --json
backlot checkout destroy --apply-preview DIGEST --json
backlot checkout destroy --checkout-id CHECKOUT_ID --apply-preview DIGEST
backlot orphan cleanup --state-dir /private/backlot --json
backlot orphan cleanup --state-dir /private/backlot --apply-preview DIGEST --json
```

The digest binds the selected daemon, scope, checkout bindings, target set and
relevant data/evidence facts. State changes invalidate it; time alone does not.
Stale previews fail before destructive effects. During application, checkout-scoped
admission fences prevent new work, and each target's identity/eligibility is checked
again under lifecycle locks. Changed targets remain unresolved; independent targets
can still complete. Other checkouts and state roots are not selected.

An eligible orphan has a valid recorded association, an absent current bound path,
no live preparation/execution/expiry owner and proven settled consumers. Permission
errors, staged identity repair and uncertain runtime/data cleanup block application.
A missing path can represent an unplugged volume: the preview exposes the path and
absence evidence, without claiming that Git intentionally removed it. Review this
before accepting; there is no automatic purge, age threshold or volume-tracking
subsystem. Reappearance before a target's destructive steps leaves it unresolved.

`--json` streams typed `CleanupRecord` NDJSON. Preview emits `preview_target` records
and a final `preview` containing the digest/count. Application emits `accepted`,
`progress`, `resource`, terminal `target` records and a final `summary`. Terminal
outcomes are `done`, `failed`, `unresolved` and cancellation-`unattempted`; the summary
counts every reviewed target. Resource observations distinguish committed removals
from unresolved cleanup. Human output renders the same facts as they arrive.

There is no total operation timeout or fixed target ceiling. SIGINT/SIGTERM requests
explicit operation cancellation: stop scheduling targets and pause at safe cleanup
checkpoints; already-started indivisible effects may finish. The CLI reports whether
cancellation was acknowledged and keeps observing settlement. A slow/disconnected
observer cannot block daemon cleanup. A lost stream or cancellation acknowledgement
leaves completion unknown; inspect known targets in the same state root rather than
automatically retrying. The pre-effect reservation covers cancellation before the
acceptance event, without changing the reviewed preview digest or consent. Partial
or unresolved cleanup returns nonzero; clean signal settlement and observer escape
follow [command interruption](cli.md#command-interruption).

Completed deletions cannot be rolled back. Existing per-instance journals retain
unfinished cleanup through interruption. Explicitly preview/retry residual work;
there is no durable batch replay. Shared directory cleanup preserves its original
ownership marker through content deletion and uses a private terminal-removal
witness for crash-safe empty-root removal. Markerless nonempty replacements remain
untouched and unresolved.

### Named lifecycle mutations

`scene restart`, `scene reset` and `scene destroy` select exactly one recorded
persistent scene in the nearest recorded project, or the exact `--project` location.
Missing, disposable-only and ambiguous selections fail nonzero; candidate ID
samples are bounded, with `list --scene SCENE` guidance for further discovery.
Use recorded IDs when checkout paths are unavailable. Names never select a newest
disposable run or fall back to an outer project.

Restart/reset accept the same config, startup/job timeout and stop-grace options
as their ID counterparts; restart alone accepts `--allow-image-change`. Attached
mode remains unsupported. Destroy accepts the existing `--force`, with unchanged
ownership limits. Export first, using `--allow-partial` when needed. Restart
retains data; reset replaces the owned data generation under the same ID; destroy
erases data and retained evidence. Neither destructive command is a rollback.
The daemon revalidates selection under lifecycle serialization before effects;
selection changes conflict. Results use the same `InstanceResponse`, waiting,
cancellation and success-only startup-details disclosure as ID commands. A missing
mutation reply means unknown completion: inspect before explicit recovery and
never automatically retry by dropping the named selector.

### Recorded list filters

`list` filters intersect: `--project PATH` (exact recorded project directory) or
`--checkout PATH` (verified checkout), plus `--project-id`, `--scene`,
`--lifetime persistent|disposable`, and `--state` (exact instance status).
`checkout list` defaults to the enclosing Git checkout of the canonical working
directory, including subdirectories and linked worktrees. Outside Git, supply
`--checkout PATH` or use recorded IDs. Explicit `--checkout PATH` on either list
command names the exact checkout root, including non-Git roots; it does not search
upward. Missing/replaced locations fail rather than enrolling or repairing them.
Checkout filters intersect the whole checkout, across recorded projects;
`checkout list` has no `--project` replacement. Root `list` stays daemon-wide by
default and retains exact-project filtering.

Location-scoped human lists print `Checkout: PATH`; JSON includes daemon-resolved
`checkout` metadata alongside `instances`, even for empty pages. This scope does
not establish global absence. Old daemons require an upgrade for scoped output;
there is no fallback that drops the scope contract.

These location selectors do not parse current manifest contents; neither pages
nor filters authorize cleanup. See [recorded discovery](daemon.md#bounded-recorded-discovery-and-active-policy).

`project setup` accepts `--from PATH` (`-` for stdin), `--edit`, `--reassociate`,
repeatable `--generate NAME`, `--remove-input NAME`, `--remove-tool NAME`, and
inspection-only `--dangerously-reveal-secrets`. Supplied/generated/removal names
must not conflict; edits preserve unspecified entries and publish only a complete
valid candidate. Values never enter argv. See [private setup](manifest.md#registered-private-project-configuration).

### Reassociate retained project data

```sh
backlot project diagnose --project /destination --config /private/machine.yaml --json
backlot project reassociate --project /destination --project-id PROJECT_ID --checkout-id CHECKOUT_ID --config /private/machine.yaml --json
backlot project reassociate --project /destination --project-id PROJECT_ID --checkout-id CHECKOUT_ID --config /private/machine.yaml --apply --preview DIGEST --json
```

Diagnosis is a separate read-only query (`project-diagnosis/v1`), not repair consent.
It shows related checkout candidates, match/conflict facts, exact read-only preview
commands and blockers identifying the affected instance, scene and checkout. It
offers copied-marker conflicts' exact `--fresh-identity-at` preview choices,
explaining retained ownership and private setup before any explicit apply. It
never reads out private input values or credentials. Use these public commands;
agents should not inspect daemon databases or private registry files to recover.
A new project with no retained candidates needs normal setup/start, not repair.
If recovery evidence is insufficient, restore the original metadata/location or
supply an exact owner ID from an earlier public result. Without prior IDs, use
`list --project ORIGINAL_RECORDED_PATH --limit 20`, then `inspect INSTANCE_ID`
to obtain `association.checkout_parent` for `project diagnose --checkout-id`.
The original path may be missing; names alone do not select retained data.

Default `--section all` puts blockers for the matching or explicitly selected
checkout before candidates and affected consumers. Other candidates' hypothetical
repair blockers and settled history remain in their explicit detail sections.
Blocker totals count all candidate previews; `alternative_blockers` identifies
those omitted from the default view. Each reason identifies both its preview
candidate and the affected consumer checkout. Matching path/marker facts do not
prove repair eligibility. Select `candidates`, `blockers`, `consumers` or
`history` for detail. Pages default to 20 entries, accept `--limit 1` through `100`,
and cap encoded entry detail at 128 KiB. JSON reports section totals, all-category
counts and `next`; human output supplies a continuation command. Continue with
`--cursor TOKEN` and the same selectors, section and limit. A changed observation
or daemon returns `stale_cursor`; restart without the cursor. Pagination limits
returned detail, not total database scanning. Blocked diagnosis succeeds; invalid
queries and failed/stale retrieval return an error. On older daemons, unsupported
diagnosis fails explicitly; it never falls back to reading private state.

Suggested actions preserve the daemon, registry and explicit machine selection.
JSON uses argument vectors and names caller-supplied placeholders; terminal
commands quote each argument. Replace export destinations/private-file placeholders
before running them. Prefer restoring compatible sources/configuration. Where
cleanup is an alternative, stop/join producers and preserve available exact-attempt
evidence first; interrupted/incomplete evidence may require `--allow-partial`.
Expired or absent evidence cannot be recovered this way, and an export is not an
application data backup. Cleanup guidance opens a **checkout-wide** preview that
can include other consumers, never an automatic destroy; review its full loss and
explicit confirmation digest before applying.

Complete reassociation previews remain unpaged and may be large because they bind
repair acknowledgement and affected-consumer locking. Select exact retained IDs
from diagnosis, stop/join
all affected consumers, resolve blockers and acknowledge a fresh preview. The SQL
server may stay live. Apply preserves IDs, data, credentials, allocations and cleanup
authority; it never automatically adopts, merges, renames or cleans up projects.
Relative project location and manifest filename must remain unchanged.

Ordinary enrolled recognition uses the same local marker at the same canonical path;
it needs no stop or repair after a device-number change. Physical source checks still
protect each preparation/launch/task operation. Repair missing/self-pointing Git
`commondir` metadata explicitly. `project diagnose` and typed registration errors
report roles, paths, retained owners, staged publication and the next action.

For a different-path copied marker, choose which exact checkout receives fresh IDs:

```sh
backlot project reassociate --project /copy --fresh-identity-at /copy --json
backlot project reassociate --project /copy --fresh-identity-at /copy --apply --preview DIGEST --json
backlot project reassociate --project /copy --fresh-identity-at /original --checkout-id ORIGINAL_ID --json
```

Without `--json`, an interactive conflict offers the two paths and returns a preview.
Apply still requires its exact digest and `--apply`. Choosing the copy leaves the
original's consumers and private inputs alone. Choosing the original requires its
exact retained checkout ID and stopped/joined affected consumers satisfying the
established cleanup checks; retained owners,
data and credentials stay at the original path. A genuine linked common directory
stays shared; copied common metadata gets a fresh common role. Other projects at a
changed common anchor are included in the affected claims, without recomposing their
scenes. The copy needs explicit new private setup and receives fresh daemon owners.

Marker publication and the selected store are separate stages. A failed/interrupted
stage remains fenced with its exact owner and path; inspect a fresh preview and
explicitly apply, never blindly retry. Private setup is independently staged. After
rotating the original, `project setup --reassociate --project /original` reconciles
its private marker mapping while retaining the same immutable generation. Restore
missing originals or resolve their exact ownership explicitly; no stale claim expires.
Checkout-only projects omit `--project-id`; real retained shared obligations still
require their exact shared owner. No shared owner is fabricated for native/no-SQL work.

For mismatched legacy private setup, run `project setup --reassociate --from FILE` with explicit
values, then repreview; credentials are never imported implicitly. The selected
registry (`BACKLOT_PROJECT_CONFIG_DIR` or user default) must agree with the daemon's.
Align it and restart the daemon if needed; no operation-specific override persists.
Private setup may succeed while daemon repair remains unapplied.

Protected checks remain strict: moving even an unchanged relative fresh-only
initializer such as `./bin/setup` blocks if its resolved executable changes. A
nondefault fresh-only `working_directory` blocks if its effective directory changes;
omission and `.` remain equivalent. Unresolved peers keep their own bindings/launch
facts and cannot start until separately verified; the requesting branch never
substitutes for their scene configuration.

JSON distinguishes recorded/current identity, reports safe blockers and a `preview`
acknowledgement, and confirms apply with `applied`. Inspection separates historical
`checkout`/`plan` from current `association`. Blocked preview is a successful diagnostic;
apply errors `reassociation_blocked`, `stale_preview` and `conflict`, or precommit
cancellation, preserve associations. A lost reply or `reassociation_committed_uncertain`
may mean apply committed: inspect current bindings/accepted acknowledgement, then
repreview; never retry apply automatically. Restart invalidates previews. Recorded-ID
cleanup remains available independently of current sources.

`run`, `restart`, `reset` and `scene start` accept `--startup-timeout 5m`,
`--job-timeout 30m`, `--stop-grace 10s`. Execution budgets accept `0s` for unlimited;
other applicable finite budgets and leases still apply. Stop grace is finite and
nonnegative. `run --keep-on-failure` is disposable only; success still cleans up.
`scene start` defaults to attached when stdin and the actual stdout destination
are terminals, `TERM` is not `dumb`, and JSON is off. `--detached` / `-d` returns
at readiness and leaves runtime running. JSON, pipes and dumb terminals retain
the detached default. `--attached` remains explicit opt-in, including typed
NDJSON with `--json`; it conflicts with `--detached` before effects.
`run` retains its existing detached default and explicit `--attached` option;
restart, reset and task defaults are unchanged.

`--open` requests desktop browser activation once the accepted persistent attempt
is ready, including an already-ready ordinary join. It applies to `scene start`,
`run`, ID/named `restart` and `reset`, including attached starts. Disposable scenes
and scenes without publication are rejected before mutation where known.
Restart/reset preflight follows current declarations. Only the
accepted execution's published origin is used; ports and startup fixtures are not
interpreted as browser URLs. If the accepted result lacks publication after a
source change during startup, activation is skipped with a caller warning.

The default is macOS `open` or Linux `gio open`; Linux requires GIO on `PATH`.
Optional `--browser NAME` requires `--open`: NAME is a macOS application name
(`open -a`) or an absolute existing regular Linux `.desktop` file (`gio launch`).
Linux executable names and desktop-ID lookup are unsupported. Examples:

```sh
backlot scene start dev --open
backlot scene start dev --detached --open --browser "Google Chrome" # macOS
backlot run dev --open --browser /usr/share/applications/firefox.desktop # Linux
```

Activation transfers browser lifetime to the desktop/user, independent of scene
stop or CLI exit. Backlot joins only the activation command, with a five-second
budget including leader-join reserve, and no inherited terminal or pipes.
Attached activation refreshes the exact owner before and after the request, caps
the pause including join reserve to a quarter of the lease, and preserves renewal
margin measured from the pre-renewal request start. Failure, timeout or cancellation can
leave desktop acceptance unknown; no automatic retry occurs and GUI descendants
are not stopped. A successful activation reply does not prove browser startup,
TLS trust or navigation. Activation warnings and their write failures do not
change runtime or cleanup outcomes. Attached warnings use the existing bounded
terminal notice when possible; plain/machine or backpressured destinations defer
them until acknowledged detach or terminal settlement. Unknown attachment state
or observer escape does not force optional warning delivery.

T3 is currently rejected before effects with an actionable `invalid_arguments`
diagnostic. Its provider-independent originating-thread bridge and full
“everywhere” support remain open in [issue #198](https://github.com/octacian/backlot/issues/198).

Attached starts own a new persistent attempt until client cancellation/loss;
no tails or keep-on-failure. They refuse existing runtime instead of adopting it:
use `scene start --detached` to ensure existing work, or status/logs to observe it.
On a usable terminal shared
by stdout and stderr, attached output keeps the full instance ID, public scene
URL when available, all authorized startup details and a controls legend pinned
below scrolling logs. The footer wraps and reflows on resize. If it cannot fit
alongside log output, an explicit terminal-too-small notice precedes complete
plain details; enlarging the terminal restores pinning. Redirected, split,
unknown-size and dumb destinations retain append-only output; JSON/NDJSON is
unchanged. Interactive input preserves Ctrl+C signal handling. Once the exact
attempt is observed ready, lowercase `d` without Enter explicitly releases its
attachment and initiating cancellation authority, then restores the terminal and
prints its ID and scoped stop command. Other keys do not detach; Ctrl+D/input EOF
is client loss, not release. Ctrl+C/SIGTERM still stop and join the owned attempt.
Noninteractive attachment consumes no input.

Only an acknowledged release exits 0 as detached. A missing/unusable reply exits
nonzero with release unknown; runtime may be detached or may still stop on lease
expiry. Inspect the recorded ID before explicit recovery. No automatic retry or
fallback stop follows that unknown release. Output failure after acknowledged
release remains nonzero without cancelling the detached scene.

`restart --allow-image-change` explicitly accepts changed build-image compatibility
risk. See
[lifecycle/drift](daemon.md#identity-and-lifecycle) before restart/reset.

Persistent `run` and detached `scene start` wait for starting work or return an already-ready
scene, reporting unapplied configuration changes. After preparation, stop, failure,
cancellation or interruption, they can start one new attempt once prior work and
cleanup finish. Identity, data and paired credentials survive. New attempts use
current compatible configuration from `--config` or the normal per-user default;
they do not reuse the recorded path. Restart/reset keep their existing path defaults.
Use `restart ID` to apply edits to running work; protected changes require reset/destroy.

Overlapping starts share one attempt while it remains current, even if it finishes
before the response. Replacement returns `startup_conflict` with a nonzero exit:
inspect the returned instance/attempt using `history`, `inspect`,
`logs --page --attempt` or `export --attempt` before deciding to start again.
Polling conflicts retain the last observed snapshot without the replacement's
startup details. A missing mutation reply leaves acceptance unknown; never retry
automatically. Startup cancellation stops only its accepted attempt; ID-only
operator stop remains an override. Uncertain cleanup blocks a new attempt;
collection failure alone does not. See [lifecycle](daemon.md#identity-and-lifecycle).

Daemon startup accepts `--lease-duration 30s` (100ms–24h; zero selects the default),
`--retention-attempts 100` (positive completed count), `--retention-age 168h`,
`--retention-bytes 1073741824` (1 GiB); age/byte retention values
cannot be negative; zero selects the corresponding default. The default state directory is `backlot/daemon` beneath
`os.UserConfigDir()`. Starting against an existing daemon leaves its policy intact.
`--config` selects machine configuration, not daemon state/policy or private inputs;
see [configuration and defaults](manifest.md#machine-schema-and-results).

Doctor accepts either `--scene SCENE [--project PATH] [--config PATH]` or
`--instance ID`. Project/config require scene; instance excludes them. Optional
`--container-probe-image ALREADY_PRESENT_IMAGE` authorizes a bounded owned probe;
`--probe-public-ca` additionally mounts only the managed public root. Ordinary
checks are read-only and never pull, repair, install trust or start the application.
Scene checks explicitly defer retained-consumer settlement, protected compatibility
and reassociation eligibility. `healthy` means no observed diagnostic failure;
it does not establish start or repair readiness. Use `project diagnose`, then
`doctor --instance ID` for recorded cleanup or an exact-owner `project reassociate`
preview for protected compatibility and repair blockers, in the same daemon scope.
See [requested scope and diagnostic limits](daemon.md#scoped-provider-diagnostics)
and the [probe image contract](daemon.md#explicit-owned-container-probe).

<a id="unknown-container-create-recovery"></a>

`destroy --acknowledge-unknown-container-creates ID` resolves an instance's
unknown container-create outcomes only after you have externally quiesced the
original Engine request processing. This is an operator assertion, not a provider
completion observation. If the assertion is wrong, a late container may survive
and consume deleted data. Waiting, repeated inspection or restarting only Backlot
is insufficient. Backlot inspects each pending name again: matching owned effects
are removed normally, while foreign collisions and provider failures still block.
This option applies only to exact-ID destroy, never stop, named scenes or batch
cleanup. Ordinary cleanup retains unresolved obligations for later retry, including
after daemon restart. Existing `--force` does not grant this authority.

<a id="native-survivor-data-recovery"></a>

`reset --acknowledge-native-survivors ID` and
`destroy --acknowledge-native-survivors ID` accept data deletion despite previously
relinquished native writers. Named `scene reset` and `scene destroy` also accept
this flag. First use explicit native force-stop; the deletion flag does not
relinquish active native ownership. **Surviving writers may corrupt deleted or
replacement data.** Backlot does not verify that you stopped them. The flag is the
acknowledgement, with no second prompt.

The CLI captures the selected instance, current attempt and complete abandonment
warning history once. The daemon checks them under the instance mutation lock;
stale consent returns `conflict` without refreshing it. API callers supply the
same snapshot in `acknowledge_native_survivors` on `RunRequest` (reset only) or
`DestroyRequest`. Empty history is `invalid_request`. Consent applies only to
that invocation: partial cleanup or another reset/destroy needs fresh consent.
Reset starts replacement work without carrying deletion authority into it.
Successful responses report `native_survivors_acknowledged: true`, meaning accepted
risk, never verified process absence. Ordinary status does not report a reusable
grant. Native warnings and original cleanup/collection observations remain;
successful destroy still erases history. Independent container, dependency,
shared-resource and ownership checks remain enforced. Unresolved failures return
nonzero and retain remaining resources; cancellation does not undo completed deletion.

`stop --force ID` and `gateway stop --force` can relinquish unresolved native
claims with survivor risk. `destroy --force ID` and `shared destroy --force SERVICE_ID`
waive shared ownership proof only; consumer/native/private-resource fences remain
unless separately authorized by their dedicated acknowledgement.
These are distinct recovery decisions, not general cleanup bypasses. Read
[native recovery](https://github.com/octacian/backlot/blob/ab8c1702dc59fb0fb913d32fee7f51b952179766/docs/daemon.md#native-execution) and [shared force cleanup](containers.md#explicit-operator-force-cleanup)
before use. Normal cleanup always uses authenticated recorded ownership.

`shared destroy SERVICE_ID` retires the selected physical generation after
allocation and consumer fences pass. It detaches the logical service for fresh use;
retired generations cannot start or receive allocations. Results distinguish
`retired` and `cleanup_pending` from verified `destroyed`. The daemon retries
pending cleanup across restart; current absence does not settle earlier unknown
create requests. Background cleanup never inherits `--force` authorization.
See [shared recovery](containers.md#ownership-and-recovery).


## Declared task invocation

```sh
backlot task run maintenance --scene dev --project . --json -- --dry-run
backlot task run maintenance --instance PARENT_ID --state-dir /private/backlot --json
```

Choose exactly one `--scene` or `--instance`. Named targeting uses the existing
recorded checkout/project selection; `--project` applies only to `--scene`.
Arguments after the task name are literal; use `--` for application flags.
The parent must already be ready with a matching accepted capture. Missing capture
or relevant drift returns `restart_required`; explicitly restart the parent to
accept current declarations. There is no `--config`, implicit start/restart,
keep-on-failure or interactive shell mode. Held output groups or overlapping paths
return `output_conflict` immediately.

`--job-timeout` defaults to 30m and `--stop-grace` to 10s; `0s` job timeout is still
subject to the finite client lease. The client waits, renews its task lease and
on SIGINT/SIGTERM cancels/joins only that task. Successful JSON is one
`InstanceResponse`; `instance.task` gives parent instance, attempt, generation and
task name. Its own `instance.id` addresses `inspect`, `status`, `logs`, `history`,
`renew`, `cancel` and `stop`. The task preserves the exact application exit code;
orchestration, collection and cleanup failures remain separate and return nonzero.
Task cleanup cannot be waived with `stop --force`.
A lost mutation reply means unknown acceptance; inspect recorded scope before
explicit recovery and never automatically retry.

## CLI invocation and results

Use `backlot --help` or `backlot COMMAND --help` for targets, flags and defaults.
`--json` and `--verbose` (`-v`) are global; other options belong to their documented action. Unsupported
options and duplicate singleton flags fail. Project setup's `--generate`,
`--remove-input` and `--remove-tool` are repeatable.

`plan`, `run`, `scene start`, `restart` and `reset` forward remaining
positionals after the target, with or without `--`. Use `--` to protect application
flags. The receiver is the disposable scene's `terminal_job` or the persistent
scene's explicit [`args_component`](manifest.md#persistent-scene-arguments).
Arguments append after declared argv. Spaces and empty arguments stay intact;
Backlot performs no shell expansion and rejects NUL:

```sh
backlot --json plan test --project . -- -run TestExample
backlot run test --project . -- -run TestExample
backlot scene start dev --detached --project . -- --mode preview
backlot scene restart dev --project . -- --mode preview
backlot run test focus
```

The last command forwards `focus`. A persistent scene without `args_component`
rejects nonempty tails. Attached persistent starts accept the same tails.
An ordinary `run` or `scene start` with a nonempty tail refuses an already-starting,
ready or intervening accepted attempt with `conflict`, even for identical arguments.
It neither restarts that attempt nor queues arguments. Use explicit restart, or
stop before starting with different arguments. Starts without tails keep existing
join behavior.

Accepted plans record effective argv, which is visible through plan/inspection;
do not put secrets in forwarded arguments. Every new attempt uses only its current
invocation's tail. Later starts, restarts and resets without a tail use manifest
arguments, never a previous tail. Existing retained-data compatibility checks still
apply: changing argv on a container with retained mounts can require reset/destroy,
including when dropping an earlier tail. Reset remains destructive.

`restart` and `reset` take a recorded instance ID and derive its project; their
`scene` variants select a recorded scene by name. Exact-ID commands reject
`--project`. `--allow-image-change` is restart-only. `--keep-on-failure` requires
disposable `run`; `--attached` requires persistent `run` or `scene start` without
`--keep-on-failure`.

Inspection can succeed for a failed execution; doctor returns nonzero for failed
checks while retaining findings. Application exits and collection/cleanup outcomes
remain separate; an absent terminal exit means unknown. Human and JSON output use
the same observed facts. Carry the original `--state-dir` into follow-up commands.
See [results and evidence](evidence.md) for exit and cancellation rules.

| Machine stdout mode | Framing |
| --- | --- |
| Finite operations | One named JSON result, or `ErrorResponse` without a usable result; explicit observer escape may append/replace it with a typed `observation` |
| `logs` without `--page`, including finite reads | `LogRecord` NDJSON; zero records is valid; failure adds one `ErrorResponse` line before or after records |
| `logs --page` | One `LogPageResponse`, including continuation and evidence gaps |
| ID or named status with `--follow` | `SceneFollowRecord` NDJSON |
| Attached starts | `AttachedRecord` NDJSON |
| `install-replace` | Terminal/text only; `--json` rejected with `invalid_arguments`, no successful JSON document |
| `infra start` / `infra status` | `InfraResponse`, including independently available daemon on partial startup |
| `infra stop` | `InfraStopRecord` NDJSON through cleanup and foreground completion; absent/unknown/failed are not successful cleanup |
| `stop --all` | `StopAllRecord` NDJSON: accepted, target outcomes, summary; local cancellation control/observer-escape records |
| `daemon serve` | Foreground service; no successful JSON document; normal error framing on failure |
| `schema` | Raw finite JSON Schema in all modes |
| Explicit help, no-action root/group help, `licenses` | Human text even with `--json`; canonical license bytes |

Usage/semantic failures emit `invalid_arguments` without human help on stdout
when JSON is already recognized. Earlier parser failures may use stderr and a
nonzero exit; moving `--json` after an invalid option does not guarantee JSON.
Diagnostics include safe option names and help guidance, omitting rejected values.

Postacceptance failures can return `InstanceResponse` or `SceneResponse` with an
optional `error` and the last validated snapshot. Consumers must allow that field,
check exit status/error, and treat the snapshot as last observed, not current or
final. Without a usable snapshot, output is `ErrorResponse`. Follow/attached errors
also retain known snapshots/results. Retained failures omit lease/attachment
capabilities and hydrated startup secrets; authorized disclosure is unchanged.
Logs keep their stderr warnings and retention-gap notices.

A missing or invalid mutation reply leaves acceptance/completion uncertain. Inspect
the known ID, scene or service with the same state directory before recovery;
Backlot does not automatically retry. Preflight compatibility refusal instead
requires matching-binary recovery. `daemon stop` acknowledges stopping, not process
exit or lock release. Output-write failures are nonzero; a closed pipe cannot
promise a final document or record.

## Terminal presentation and completion

Human output defaults to actionable summaries. Use inherited `--verbose` (`-v`)
for additional safe detail, including before or after a subcommand. It is a
singleton option, not a repeatable verbosity level. Verbosity changes presentation
only: it adds no reads, probes, secret retrieval or lifecycle effects. JSON/NDJSON
and dedicated raw/protocol output are unchanged.

```sh
backlot scene list --verbose
backlot -v inspect INSTANCE_ID --state-dir /private/backlot
backlot --json --verbose contracts
```

Failures, failed or uncertain components, nonzero exits, unknown terminal exits,
collection/cleanup failures, ownership warnings, blockers and omitted-blocker counts
remain visible by default. So do last-observed qualifications, cancellation,
kept resources, expired/incomplete evidence, drift and recovery guidance. An absent
terminal exit remains unknown; persistent services have no terminal job. Destructive
previews retain their reviewed scope and consent information. Verbose never grants
secret disclosure; successful declared startup details remain visible in both modes.
Recovery commands preserve an explicitly selected state directory.

The following choices cover human command output. Verbose adds the listed detail
to the same observed facts; detailed read views may use indented, safe JSON.

| Commands | Default | Verbose adds |
| --- | --- | --- |
| `scene list` | Scene, lifetime, terminal job | Component count, publication |
| `scene describe` | Scene, component runtime/kind, named prerequisites (not readiness) | Complete safe declaration view, including tasks and graph |
| `plan` | Scene/lifetime, component overview, no-execution statement | Checkout, executable selections and working directories |
| `prepare` | ID/status, metadata-only statement, applicable lease expiry | Operation, project/checkout, recorded executable selections |
| `run`, `task run`, `scene start`, ID/named `restart`, `reset` | ID/status, URL, independent execution outcomes, declared startup details | Operation/attempt, project/checkout, executable selections, successful components and false outcome flags |
| ID/named `status`, `inspect` | ID/status, URL, independent execution outcomes | Operation/attempt, project/checkout, executable selections and successful components |
| Historical `inspect` | Selected historical attempt/provenance and retained execution outcomes; evidence commands pin the returned attempt; historical cleanup does not establish current lifecycle authority | Complete retained attempt/source view |
| ID/named status `--follow` | Same compact observations on existing sampled changes; termination reason | Detailed observed results |
| Attached starts | Lifecycle messages, compact results, URL, declared startup details, application logs | Detailed result snapshots; log content unchanged |
| ID/named `stop`, `destroy`, `cancel`, `renew` | ID/status, effects/outcomes, data-retention distinction, applicable lease expiry | Operation, recorded selection and successful component detail |
| `list`, `checkout list` | Status, project/scene, full ID, URL, continuation | Lifetime, checkout, creation time |
| `history` | Attempt/status, completion, expired-evidence/protection state, continuation | Sequence and provenance from the same history page |
| `history prune` | Dry-run/applied selection, every selected attempt identity, removable/protected counts and protected reasons | Per-attempt selection reasons and sizes |
| `activity` | Admission state, workload/server identities/status, kept state, settlement, blockers/remedies, page completeness | Checkout, owner, recorded ports/origins and transition history |
| `stop --all`, `infra stop` | Existing compact acceptance, phases, target outcomes and truthful completion summary | Same output |
| `checkout destroy`, `orphan cleanup` | Complete destructive review scope, blockers, export/apply commands, preserved resources and confirmation | Same output |
| `project setup` | Registration/change/association, missing inputs and explicitly revealed values | Private path, configured inputs and tool inventory |
| `project diagnose` | Candidate identities/paths, blockers, remedies, exact preview commands and pagination | Supplemental candidate facts |
| `project reassociate` | Existing exact-owner preview/apply scope, blockers and commands | Same output |
| `config show` | Selected sources, input/tool status, safe effective provider/storage settings, prospective daemon directory | Full candidate/default composition |
| `daemon config` | Active directory, lease and retention policy | API/state/generation/socket provenance |
| `contracts` | Source identity, supported reads/modes, schema selectors | Detailed identity fields |
| `fixtures` | Names and ordinary values with sensitive values redacted | Descriptions |
| `secret` | Existing explicitly requested disclosure | Same output |
| `logs`, `logs --page` | Existing log content/context; page gaps, warnings, completeness and continuation | Same output |
| `export` | ID/status, publication, independent failures/exits, destination/open path, completeness | Attempt and successful components; omissions remain in the report |
| `doctor` | Caller version, advisory latest release/install method, observed health, failed/unknown checks, native cleanup context and confidence limits (including `ok` observations), unavailable paths | Caller installation path/observation time, other successful checks and present paths |
| `daemon start/status/stop` | Daemon status; existing shutdown progress and completion | API/state/PID; start retains recovery wait progress |
| `infra start/status` | Scope/readiness, daemon/gateway status, blockers and partial-failure guidance | Detailed gateway/activity observations |
| `gateway start/restart/status/stop` | Existing compact gateway and trust observations, warnings and trust command | Same output |
| `gateway trust status/install/retire` | Exact root/store, host/effective proof limits, effects, receipt, warnings/errors and unresolved retained intents | Completed receipt/source history |
| `shared list/inspect/start/restart/stop/destroy` | Service identity/status, allocation/release counts, retired/cleanup state, failures | Transition history |
| `upgrade` | Reviewed target/path, commands and selected state scope; independent binary, receipt and skills outcomes | Same output |
| `version` | Executable/API version, advisory latest release/status and install method; manual-install reasons remain visible | Build/state identity, installation path and observation time |
| Help, root/group help, completion, `licenses`, `schema`, `mcp`, `daemon serve`, `install-replace` | Existing help, script, raw/protocol, foreground-service or consent contract | Same output |

Human output uses `--color auto|always|never` (default `auto`). Auto color
requires a terminal writer, a non-dumb `TERM`, and no nonempty `NO_COLOR`.
Explicit `always` forces color even for pipes, dumb terminals and nonempty
`NO_COLOR`; `never` disables color. Shared semantic styles distinguish labels,
URLs, recommended commands, identities, informational states and outcomes;
status and failure labels remain readable without it. JSON/NDJSON never receives
human styling or observed-state progress. Progress reports sampled state changes
on stderr without claiming that every transition was observed.

Structured human results use tables for comparable records, ASCII bullet lists
for sets, and indented blocks for configuration, commands and log payloads.
Tables use complete cells and two spaces between columns when they fit the
actual terminal width; narrow, dumb, nonterminal and unknown-width destinations
use plain labelled records. Empty collections are explicit. No IDs, URLs,
commands or failure details are truncated, and no columns are dropped to fit.
The concise/verbose field choices above still apply. Long individual values may
wrap at the terminal edge. Each new table or appended event uses the current
width; append-only output does not repaint earlier output after resizing.

Human text escapes control characters. Human logs repeat
timestamp/instance/attempt/component/stream context for every indented payload
line and show binary chunks as byte counts and base64. Chunk boundaries are not
application line boundaries. Structured log bytes are unchanged. Raw schemas,
license bytes, completion scripts, MCP protocol and the private setup editor
retain their own output contracts; help remains framework-owned.

Generate the built-in completion script with `backlot completion bash` (also
`zsh`, `fish`, `pwsh`); see `backlot completion --help` for installation.
Scene arguments for `plan`, `run` and `scene describe` complete from offline
validated declarations, respecting `--project`. Completion does not resolve tools,
read private inputs, start a daemon or contact providers. Recorded instance IDs
remain explicit; use `backlot list` to discover them.

## Installed read contracts and schemas

```sh
backlot contracts --json
backlot contracts --daemon --state-dir /private/backlot --json
backlot schema manifest > manifest.schema.json
backlot schema machine > machine.schema.json
backlot schema private > private.schema.json
```

Local contracts reports existing executable version identity, matching schema
selectors and focused supported reads/output modes. Daemon contracts reports
API/state/generation and its finite read endpoints (excluding local declarations),
without attributing the caller's
build identity to the daemon. Capabilities do not prove provider readiness.
This inventory is not a command/flag catalog. `version --json` additionally carries the optional caller release/install observations described above.

`schema` emits the exact embedded Draft 2020-12 document in both human and JSON
modes, a finite raw-schema exception to ordinary result envelopes. Runtime strict
validation remains authoritative. See [declaration/configuration discovery](https://github.com/octacian/backlot/blob/ab8c1702dc59fb0fb913d32fee7f51b952179766/docs/manifest.md#discover-declarations-before-setup),
[recorded filters and active policy](daemon.md#bounded-recorded-discovery-and-active-policy)
and [finite log pages](evidence.md#finite-retained-log-pages).

## Interpreting machine results

Capture stdout, stderr and the process exit independently. Parse the command's
named result even on nonzero exit; stdout does not have a universal `result`
envelope. `run`/ID status use `instance`; named start/status use
`result.instance`. Inspecting a failed run can exit zero because inspection
succeeded. Do not treat a zero observer exit as a passing test.

The following are **selected-field illustrations**, not complete wire documents.
IDs are placeholders; omitted unrelated fields are still present in real output.
A successful disposable `run` exits zero with facts like:

```json
{"api_version":"v1","instance":{"id":"ID","status":"succeeded","execution":{"attempt":"ATTEMPT","outcome":"succeeded","terminal_exit_code":0}}}
```

An ordinary test assertion failure can return the original exit (for example 1)
with a usable instance and no transport error:

```json
{"api_version":"v1","instance":{"id":"ID","status":"failed","execution":{"attempt":"ATTEMPT","outcome":"failed","terminal_exit_code":1}}}
```

A later observation failure can instead return nonzero with a **last observed**
snapshot. It neither claims the attempt finished nor authorizes a blind retry:

```json
{"api_version":"v1","error":{"code":"daemon_unavailable","message":"last observed snapshot; inspect the recorded target"},"instance":{"id":"ID","status":"starting","execution":{"attempt":"ATTEMPT"}}}
```

Without a usable snapshot, an error has only `api_version` and `error` (code,
message and optional source/field context). `terminal_exit_code` absent for a disposable terminal job means
**unknown**, never zero; persistent scenes have no terminal job. Optional booleans/failure strings may be omitted when
false/empty; absence of a whole execution or historical provenance is not proof
of completed work. Preserve these independent observations:

| Field | Meaning |
| --- | --- |
| `instance.status` | Current recorded lifecycle; may later become stopped/destroyed |
| `execution.outcome` | Recorded execution outcome preserved across later cleanup |
| `terminal_exit_code`, component `exit_code` | Original observed application exit; absent if unknown |
| `failure`, `failure_detail` | Orchestration/runtime failure and safe detail |
| `collection_failure` | Evidence collection failed, independently of test exit |
| `cleanup_failure`, `native_cleanup` | Current cleanup error and retained native observation confidence |
| `execution.settlement` | Current attempt/generation consumer release, operation cause, observed time and bounded blockers |
| `cancelled` | Cancellation was requested/recorded, independently of original exit |
| Export `published`, `complete`; report `omissions` | Publication and evidence availability, independently of test success |

A settled consumer does not turn an interrupted or failed execution into success.
Stop/status report current release separately from original exits, native confidence
and collection gaps. `settlement.state` is `settled`, `unsettled` or `unknown`;
missing legacy proof remains unknown. Its observation time comes from verification,
never from reading status. An unknown or incomplete stop returns nonzero and
preserves ownership; inspect its blockers before retrying. These diagnostics confer
no cleanup authority on clients. Selected-attempt exports retain the same separation.

These execution fields live under `instance.execution` (or
`result.instance.execution` for named results). A zero test exit with failed
collection or cleanup remains a nonzero run. A failed test can have a complete
successful export. `native_cleanup.confidence: observed_empty` is bounded evidence
that permits release under the documented missed-process risk, not universal
absence; see [native supervision](https://github.com/octacian/backlot/blob/ab8c1702dc59fb0fb913d32fee7f51b952179766/docs/daemon.md#native-execution).

For a finite log page, successful access may still return partial/unknown evidence:

```json
{"api_version":"v1","instance_id":"ID","records":[],"continuation":"CURSOR","more":true,"active":false,"historical_collection":"unknown","gaps":[{"code":"collection_incomplete","detail":"known collection gap"}]}
```

An empty page may advance the cursor because filtering consumes scan budget.
Continue using `continuation` and identical instance/component/attempt/stream
filters; `more` is based on observed source sizes. `historical_collection: unknown`
never becomes complete merely because no records/gaps were found. See
[finite log pages](evidence.md#finite-retained-log-pages) for bounds and source changes.
For instance lists, continue with `--after NEXT_AFTER_ID` and identical filters
until `next_after_id` is absent; additions/changed membership can be missed across
live pages. Neither pagination mode is a snapshot or durable subscription.

NDJSON consumers parse each line independently and discriminate record `type`
where defined (follow/attached/bulk stop). Ordinary logs contain `LogRecord` lines with
instance/component/attempt/time/stream and `message` or base64 `data`; chunks need
not be complete application lines. An error line can follow valid records, and
a closed pipe may prevent a final record. Stderr retains diagnostics, ownership
warnings and ordinary-log retention gaps. Preserve both streams and exit status.

Ctrl-C/SIGTERM during run/start requests bounded cancellation and joins cleanup;
clean cancellation returns 130/143, while infrastructure/collection/cleanup failure
can return generic nonzero instead. Disposable client loss expires its lease;
ordinary persistent client loss leaves accepted work daemon-owned. Attached loss
stops its owned attempt through lease expiry. Status-follow cancellation returns
130/143 and stops only observation; expiry returns zero regardless of runtime
health. Log-follow interruption ends observation without stopping runtime.
Export interruption stops waiting/publication, not execution. See
[results and cancellation](evidence.md) and [attachment](daemon.md#attached-execution).

Protect outputs: ordinary inspection redacts secrets, but explicit `secret`/local
reveal and declared successful persistent `startup_details` can disclose them.
Applications can print secrets into logs/artifacts; no arbitrary content filter
is promised. Share reviewed exports, never raw daemon state or private generations.

## Gateway trust

`gateway trust status [--fingerprint ROOT_SHA256]`,
`gateway trust install --fingerprint ROOT_SHA256 [--new-tracking]` and
`gateway trust retire --fingerprint OLD_ROOT_SHA256 --acknowledge-impact [--replacement]`
take flags only, inherit `--json` and accept `--state-dir`. Status/install use a
validated public snapshot of the selected managed daemon; status with a fingerprint
and standalone retirement use retained public receipts without a live daemon.
`--replacement` selects the new managed root through `--state-dir` and requires
its verified OS trust before old retirement. No arbitrary certificate path/name
can authorize effects. Status does not start providers or acquire mutation locks.

Linux browser trust uses the same commands with paired
`--browser chromium|firefox --store /absolute/NSS-directory`; optional
`--certutil /absolute/tool` overrides the stock NSS tool found on PATH. The default
without these flags remains OS trust. Browser commands run unprivileged, change
only the selected NSS store, and report configured trust in optional `browser`
with context `browser`; `host` and `effective` remain unknown. The target path does
not select the browser's launch environment. Firefox requires
`launchPersistentContext` with that same profile, while Chromium requires its
effective launch account's NSS location. Missing/wrong trust still fails TLS.
Browser replacement checks the same NSS store, rather than OS trust. See
[browser targeting, ownership and recovery](https.md#explicit-linux-browser-trust)
for pinned versions, maintenance requirements and limitations.

Gateway start/restart add `root_fingerprint`, `host_trust` and an exact scoped
`trust_command`; untrusted/unknown host trust remains informational. The daemon
read-only `/v1/gateway/ca` POST accepts the API version and returns validated public
certificate/pin/source provenance and a fresh daemon-effective observation.

Trust JSON is one `GatewayTrustResult` with `action`, public `ca`, `host`,
`effective`, `outcome`, optional `browser`, `receipt`, `entry`, `retained`, `warnings` and
`error`. Host/effective observations give trusted/untrusted/unknown, store,
context, time and proof limits (also printed in human output). Failed observations
stay unknown. OS proof excludes file overrides; effective proof uses the daemon's
retained environment. Retained sources are incomplete historical observations.
See [platform trust proofs](https.md#explicit-host-trust-and-retirement) for macOS
configured trust versus daemon-effective acceptance; neither establishes
application/browser trust or publication readiness.

Argument and pre-selection failures use the usual typed error envelope. Once
foreground processing has a result, partial/unknown effects remain in that result
with an actionable `error` and nonzero exit; stock-tool diagnostics/authorization
use stderr. Status/successful effects exit zero. Interrupted/denied/uncertain
operations never imply permission to retry destructive work. Entry deletion,
trust withdrawal and residual trust are separate outcomes. Normal administrator
authorization can prompt only in the explicit foreground mutation, never at
startup. On macOS, retirement emits a foreground stderr warning: Security may
require interactive administrator authentication even under sudo. Use an
interactive login session; unattended headless retirement is unproven. Interrupted
operations retain receipts; follow [exact-root inspection/recovery](https.md#manual-macos-verification-and-recovery).
Ctrl-C does not prove descendant termination. No implicit elevation occurs.

The [HTTPS guide](https.md#explicit-host-trust-and-retirement) owns target stores,
permissioned receipt placement, ownership limits, distro-hook effects,
replacement/removal impact and damaged/legacy/partial recovery.

## Project MCP routing

`backlot mcp` serves project tools over stdio, bound to its launch checkout through
the private daemon. An accessible daemon is required. Missing manifests allow an
empty session with request-driven discovery until the first permanent project
binding. It accepts `--state-dir`, no positional arguments and no
`--json`. Stdout is MCP protocol; diagnostics go to stderr and failures exit
nonzero. Closing stdin, losing the daemon connection or receiving SIGINT/SIGTERM
releases backend sessions without stopping scenes.

See [MCP setup and tool use](mcp.md) for host configuration, endpoint declarations,
tool contracts and recovery after interrupted calls.
