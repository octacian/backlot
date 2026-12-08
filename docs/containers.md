# Containers and retained private state

Backlot runs generic containers through the official Docker Go client alongside
native commands, with private volumes, directories, secrets and networks,
fresh-only initialization, retained restart, reset and destroy. Metadata `prepare`
still validates and records a snapshot without contacting Docker or allocating
provider resources. HTTPS publication follows the [gateway guide](https.md).

The opt-in [container Chromium recipe](../examples/container-chromium-https/README.md)
uses explicit browser-local exact-host-and-port mapping from the current Engine
hosts entry and private NSS trust. This bounded exception preserves canonical TLS;
it is separate from ordinary-DNS container and host/browser evidence.

## Run the MariaDB fixture

Use a local Docker engine and existing Docker tooling to pull or build images.
Backlot never builds images or pulls them implicitly. A native each-start build job
may invoke the project's declared Docker/build tool before a dependent container.
Provider absence affects selected Docker work, while metadata and native-only
startup do not contact Docker. If an engine is configured, private-directory
cleanup retains that endpoint and verifies its consumers even for native-only
scenes. An unavailable configured engine blocks destructive directory cleanup.

```sh
make build
docker pull mariadb:11.4
docker pull alpine:3.21
# Copy examples/private-state/machine.example.yaml outside the checkout and set
# its endpoint to your local engine's unix socket; Docker contexts can show it:
docker context inspect --format '{{.Endpoints.docker.Host}}'
bin/backlot daemon start --state-dir /absolute/private/backlot --json
bin/backlot run dev --project examples/private-state --config /absolute/machine.yaml \
  --state-dir /absolute/private/backlot --json
bin/backlot stop --state-dir /absolute/private/backlot --json INSTANCE_ID
bin/backlot restart INSTANCE_ID --state-dir /absolute/private/backlot --json
bin/backlot reset INSTANCE_ID --state-dir /absolute/private/backlot --json
bin/backlot destroy --state-dir /absolute/private/backlot --json INSTANCE_ID
bin/backlot logs --state-dir /absolute/private/backlot --json INSTANCE_ID
```

See the [CLI reference](cli.md#cli-invocation-and-results) for flag placement and
terminal argument forwarding. Reset and restart load the recorded project/config
paths by default; explicit `--config` may select a new machine file. Destroy uses
only recorded ownership, so a missing or changed checkout cannot redirect cleanup.

The fixture image owns database initialization through `MARIADB_*` environment
settings. This private-container path remains available alongside the optional
[shared-service manager](#project-scoped-shared-services). Backlot does not
own application migrations or seed logic. Applications own those operations and any application-level readiness
probe. A TCP probe observes connectivity, which may precede application setup;
use a declared native command probe when connectivity is insufficient.
The [native Go/MariaDB recipe](../examples/native-go-mariadb/README.md) supplies a
small application-user query probe with environment-only credentials, alongside
an actual native read/write test. Its runtime and version compatibility checkpoint
is tracked separately from the existing private-state fixture.

## State compatibility

The durable state format is version 19; version 9 is the minimum supported baseline. Pre-v9
formats, including 6 and 8, are rejected unchanged; no migration from those
preproduction formats is provided. From v9 onward, retain every real Go migration
so the newest binary can apply the complete path when users skip releases,
without intermediate binaries or reset. The 9-to-10 step adds four empty shared
project/path/service/allocation buckets without rewriting retained records. The
10-to-11 semantic fence adds optional build-image pins/provenance; historical
generations keep no pins and no invented image identity. The 11-to-12 step seeds
[attempt history](evidence.md#retained-attempt-history) from known current
outcomes only; overwritten earlier attempts cannot be reconstructed. The 12-to-13
step seeds current project and checkout bindings from retained origins, preserving
ownership, credentials and history for later [explicit reassociation](cli.md#reassociate-retained-project-data).
The 14-to-15 step fences logical registration and staged marker repair. Legacy
observations remain unrecorded; migration never publishes markers or infers release. Version 16 fences current consumer-release and shared-transition semantics;
old records gain no proof, observation time or transition history during upgrade.

Source validation, transformations, current authority validation and the final
version fence share one write transaction. Any precommit error, cancellation or
interruption rolls back the complete path. Preserve records and passive metadata
outside each step's explicit transformation; opening state does not touch retained
data, saved gateway configuration or CA identity. Recovery follows a committed
upgrade separately and never restarts workloads automatically.

Stop the old daemon normally before upgrading, wait for its exit and lock release,
then explicitly start the new binary with `daemon start --state-dir PATH` on the
same directory. Client status and shutdown responses require matching API/state
versions; use the matching binary for an incompatible daemon's lifecycle. A stopping
acknowledgment does not prove process exit or lock release. Startup keeps its normal
locking, without automatic retry/start or live process handover. Cleanup and
transport failures remain errors. Supported upgrades require no wipe or fresh directory.

Existing snapshots remain readable for recorded cleanup without becoming a current
input source or acquiring invented provenance. Eligible persistent starts use
current captured configuration after retained-resource/sensitive-value checks;
unsafe drift fails before effects and preserves the old snapshot.

Preserve unsupported state for diagnosis and its matching binary's lifecycle.
A different directory does not clean its resources. Backlot never automatically
deletes incompatible state. See the [migration decision](adr/20261022T201438827Z-retain-cumulative-daemon-state-migrations-from-version-9.md).

## Generations, jobs and drift

Each accepted execution records an attempt. Each retained generation records its
own resource capabilities and generated secrets in the private daemon database.
Containers are recreated on start, with Docker restart policies disabled. Storage,
generated credentials and fresh-only completion records survive persistent
stop/run, restart and daemon shutdown. After verified consumer teardown, Backlot
releases implicit and declared instance networks and recreates them on later
start within the same data generation. Recorded network names, including
`network.name` references retained by initialization jobs, stay stable; Engine IDs
and subnets may change. Shared-service networks remain retained separately.
Credentials stay paired with storage; shutdown retains disposable data too.
Host port values are scoped to an attempt and bound on loopback by default;
explicit machine `docker.publish_address` selects another numeric interface.
Containers use service
references for private DNS names and internal ports. Container-to-native references
require explicit `docker.host_address` and reachable native listener interfaces;
see the [HTTPS/mixed guide](https.md). Managed HTTPS consumers on
macOS ARM64 Docker Desktop and the [bounded rootful Linux topology](platforms.md)
explicitly declare origin `host_mappings` and read-only
`origin_ca_cert` mounts. The explicit `host: host-gateway` Engine token expands
at each container create, without helper images or copied IP addresses.
`ca_cert_path` resolves to the chosen container file target in explicit
application environment assignments; it never exposes the host path or signing
keys. These declarations participate in conservative retained-contract drift
checks. See [container application trust](https.md#public-root-file-mounts-for-containers).


A fresh-only job is skipped only after its successful exit and completion record.
A failed initialization leaves its generation incomplete. An explicit start can
retry the same compatible contract/generation once cleanup finishes; no automatic
retry, repair or initialization rollback occurs. Each-start jobs run at every start.
Image initialization is the image's responsibility and does not create a separate
Backlot job record.

Start leaves an already-running scene unchanged and reports unapplied configuration
changes. If the scene needs a new attempt, start uses the current compatible
configuration. Use restart to apply changes to a running scene.
Before stopping old work, both reject changes to retained resource declarations,
attachments/mounts, storage-consuming container image/argument changes, fresh-only
contracts, Docker endpoint changes (including port-only scenes with an implicit
network), and resolved sensitive/inherited/seed-value changes. Implicit native
launch locations such as PATH/HOME/TMPDIR may change for ordinary work; explicit
pass-throughs, seeds and secret assignments remain protected even for those keys.
Fresh-only contracts protect their resolved launch values too. Mark credentials `secret: true` or use declared secret inputs/resources.
The conservative contract may require reset for changes that an application could
handle; there is no permissive compatibility engine. Stop/run uses current
compatible inputs for a new attempt; it never resets data to force progress.
See [start/concurrency behavior](cli.md#commands-and-defaults).

Reset stops and joins owned consumers, removes the old generation, accepts the new
validated snapshot and initializes/starts a new generation under the same logical
instance ID. Destroy stops work and removes owned data, then erases snapshots, current results,
retained attempts, logs and artifacts, keeping a minimal `destroyed` identity. A later run gets a new
instance ID. Repeated destroy is idempotent. Cleanup failures return nonzero and
retain remaining handles for explicit cleanup retry. Neither reset nor destroy
promises atomic rollback after destructive cleanup has begun.

Checkout output concurrency groups lock the declared checkout/group for the
entire execution, including live services that can write those outputs. Independent
worktrees use different groups. Uncertain owned consumers keep groups blocked.
Changed snapshots cannot rename a group to bypass an active/uncertain consumer
of an overlapping path; stop that consumer first. Container output directories
are created inside the project filesystem boundary and rechecked before mounting.
Backlot cannot infer undeclared writes or side effects delegated to other engines.

## Ownership and recovery

Intent is committed before Docker create and capability labels precede activation.
Actual engine IDs are recorded before exposing readiness. Cleanup verifies each
recorded label/token, including name lookup for an interrupted create intent.
For instance execution containers, NotFound at an unacknowledged create name does
not prove the Engine finished: retain the obligation and resource fences until a
matching effect can be authenticated and its immutable ID recorded before removal.
Typed definitive create rejection permits ordinary absence cleanup; transport
errors, cancellation and legacy missing-ID intents stay unknown. True no-effect
unknown outcomes require the explicitly authorized [exact-ID destroy
acknowledgement](cli.md#unknown-container-create-recovery) after externally quiescing the
original Engine requests. This does not apply to shared-service server journals;
their related recovery defect is tracked in [#171](https://github.com/octacian/backlot/issues/171).
Directory cleanup requires a private directory and its matching ownership marker;
missing markers, replaced/symlinked paths and mismatched Docker labels are preserved
with diagnostics. Native group cleanup must finish before retained data is removed.
Docker consumers of volumes/directories/networks also block resource deletion,
including unrelated consumers; no broad prune or forced volume/network deletion
is used. Image-declared anonymous volumes belong to the owned container and are
removed with it.

Network release uses those same ownership and consumer fences, including stopped
foreign containers, and never disconnects foreign endpoints. Healthy services kept
for investigation retain their networks until explicit stop. Provider failure,
uncertain ownership or unfinished consumer cleanup retains the network and reports
a cleanup failure. Restore access/authority or remove the foreign consumer, then
retry `stop ID` or named `scene stop`; explicit stop also reclaims unused networks
from older already-stopped records. There is no historical sweep or global prune.
A foreign collision at a retained network name fails later startup without adoption
or deletion.

Authenticated directory ownership authorizes cleanup by default even when a
foreign bind source is unresolved, dangling, noncanonical or otherwise uncertain.
Inspection still blocks positively identified same/ancestor/descendant consumers,
including resolved symlink and case aliases, in running and stopped declarations.
Unknown identity is not proof that a bind is unrelated: an unidentifiable foreign
alias may consume the directory and lose its backing data during cleanup. Do not
rely on uncertain foreign binds to retain Backlot-owned data. This intentional
tradeoff is recorded in the [cleanup policy decision](adr/20261019T023642577Z-authorize-owned-directory-cleanup-despite-unknown-foreign-binds.md).

Docker Desktop can report a VM-prefixed source such as `/host_mnt/private/...`.
On native macOS, the adapter verifies the configured local Engine reports Docker
Desktop/Linux before reconciling this exact clean prefix to an existing resolved
host counterpart. Every viable raw and verified translated identity is compared,
so a real host `/host_mnt` path cannot hide a consumed directory and a failed
candidate cannot hide a known overlap through another. Unavailable namespace
verification leaves translation unknown; raw host overlaps still block deletion.
A known consumer produces a preservation diagnostic; remove it before retrying
reset/destroy. Backlot never stops or removes it implicitly. A verifiably unrelated
peer can continue running while another instance resets or destroys.

This policy applies only to inspected foreign metadata. Ordinary project mount
inputs and their private-state fences retain strict host filesystem validation.
Docker list/inspect errors still block cleanup, as do owned-consumer shutdown,
directory ownership/privacy, replaced/symlinked path and volume/network safeguards.

After a daemon crash, verifiably owned surviving containers are stopped, available
logs are retained, and containers and verified-unused instance networks are removed.
Container removal requires an independent absence check of the exact Engine ID;
a successful delete reply alone does not release its obligation. A collection
failure stays visible even when independently authenticated cleanup succeeds.
Data/credentials remain retained. Unfinished executions become interrupted;
completed executions retain their original outcome and completion time while
cleanup observations change. Another start remains explicit. Unknown ownership stays
untouched. An unfinished intent with a verifiably owned effect can be recorded on explicit
start; an authoritatively absent network can be recreated, while missing or
unverifiable retained storage requires reset/destroy rather than silently creating
empty storage. Recovery records a
collection gap, because output/status around the interruption may be incomplete.

Docker log drivers may transform output before returning it; Backlot preserves
the bytes supplied by the engine. Container stdout/stderr is collected outside Docker containers while running and
joined before deletion. Logs remain after ordinary stop and disposable cleanup; successful explicit destroy
erases them. Export before destroy to retain caller-owned diagnostics.
Application output is captured as emitted and can contain application-printed
credentials; ordinary Backlot plans/status never expose private secret values.
See [disposable evidence](evidence.md) for artifacts, keep-on-failure, explicit
secret-access endpoints and age/size retention.

## Shared API

The CLI/client and daemon use the same named Go contracts; see the canonical
[endpoint/type table](daemon.md#local-api-and-doctor), including command-specific destroy
requests and strict API-version/ID rules. Logs retain their typed paged/NDJSON
contracts; capabilities and credentials stay private. [Testing](testing.md)
defines contributor provider checks; a local check is not full platform acceptance.

<a id="project-scoped-shared-services-gate-1"></a>

## Project-scoped shared services

Shared MariaDB and PostgreSQL servers retain independent instance allocations.
[Explicit reassociation](cli.md#reassociate-retained-project-data) preserves retained
ownership and data. Destroying the last service retains its project identity reservation.

Declare `shared_services` and select `kind: allocation` resources per the
[manifest guide](manifest.md#shared-service-declarations); follow the runnable
[MariaDB](../examples/shared-mariadb/README.md) and
[PostgreSQL](../examples/shared-postgresql/README.md) examples for worktrees and lifecycle.
Root credentials stay in private provisioning state and the owned server's Engine
configuration, with no public API reference. Application passwords are sensitive:
inspect through named fixtures and explicit `secret` access, or select persistent
[startup details](daemon.md#declared-startup-details) to authorize their display.
Database/user names have no grant wildcards. Databases start empty; project jobs
own application schema.

The first selected start pins the local image ID and records server/storage intent
before readiness and allocation. Native consumers use 127.0.0.1 and a dynamic
loopback port; containers use the shared network alias and port 3306 (MariaDB) or
5432 (PostgreSQL). Administration stays private. Engine access is trusted.

MariaDB verifies identity and grant enforcement. PostgreSQL verifies identity,
SCRAM authentication and maintenance ACLs. Tested versions are MariaDB 11.4 and
PostgreSQL 17; no hard PostgreSQL major-version gate or automatic upgrade applies.
PostgreSQL requires the image entrypoint and `PGDATA=/var/lib/postgresql/data` on
the retained volume. Disable `PQGO_DEBUG=1` before starting the daemon: selected
PostgreSQL work refuses protocol diagnostics captured at process initialization.

PostgreSQL applications can create objects, named schemas and trusted extensions/
publications inside their allocation, without database ownership, grant option,
role membership or server administration. PUBLIC cannot connect to maintenance or
peer databases. Catalog metadata remains visible; shared SQL provides neither
tenant containment nor resource isolation.

Unexpected configuration, credentials, privileges or maintenance witnesses preserve
state. Restore the original configuration/authority or follow the explicit
retirement procedure below; there is no marker-reset command. Release does not
cascade or terminate SQL sessions. The
[PostgreSQL decision](adr/20261025T202152388Z-add-bundled-postgresql-shared-allocations.md)
defines SQL ownership and recovery. Use a matching binary for retained PostgreSQL
records. PostgreSQL adds no persisted fields or migration; follow the current
[state compatibility policy](#state-compatibility).

List recorded services, then control the recorded service ID through the daemon:

```sh
backlot shared list --state-dir /absolute/private/daemon --json
backlot shared inspect --state-dir /absolute/private/daemon --json SERVICE_ID
backlot shared stop --state-dir /absolute/private/daemon --json SERVICE_ID
backlot shared start --state-dir /absolute/private/daemon --json SERVICE_ID
backlot shared restart --state-dir /absolute/private/daemon --json SERVICE_ID
backlot shared destroy --state-dir /absolute/private/daemon --json SERVICE_ID
```

List/inspect report durable lifecycle state, retained allocation counts and pending
release counts with bounded control-failure diagnostics; they are not SQL health
probes. Optional `last_transition` reports the latest actual status change with
`from`, `to`, `cause` and `at`. Causes distinguish consumer start, allocation release,
explicit shared control, daemon recovery and shutdown. Reads, repeated unchanged
status and resource-only saves preserve that observation. Older records without it
have unknown transition history. Successful destroy erases the retained transition;
its response includes the final destroyed transition. Instance inspect also retains
failed explicit cleanup diagnostics. Start also happens for selected scene dependencies.
Stop/restart refuse active/kept dependents. Destroy refuses every retained allocation;
explicitly destroy those instances first. Scene stop never stops the shared server.
Server declarations/endpoint must match retained configuration exactly; use distinct
names for incompatible servers. No automatic upgrades, relinking or external
adoption occur. Separate daemon state roots do not pool resources.

The [decision](adr/20261019T050443877Z-add-project-scoped-shared-service-allocations.md)
defines durable intent, SQL ownership and recovery. Missing acknowledged allocations
are never silently recreated; interrupted release cannot reopen as provisioning.
For uncertain effects/unavailable SQL, restore access and retry explicit reset/destroy.
Release preserves shared storage; shutdown/recovery joins consumers before servers,
retains data/credentials and requires explicit execution restart. Ordinary cleanup
requires ownership proof; the bounded force exception follows.

### Explicit operator force cleanup

Ownership uncertainty is preserved by default, including automatic disposable
cleanup and daemon recovery. To authorize deletion of the selected recorded shared
target despite uncertain proof, use the existing destroy command with `--force`:

```sh
backlot destroy --force --state-dir /absolute/private/daemon --json INSTANCE_ID
backlot shared destroy --force --state-dir /absolute/private/daemon --json SERVICE_ID
```

The flag is the acknowledgment; no second prompt is required. Instance force may
drop its recorded database and application user despite ownership-witness,
authentication or grant mismatch. PostgreSQL also drops the derived NOLOGIN owner
role; its ownership witnesses are role comments, while MariaDB uses a database
comment. Shared force may remove its recorded server/container, volume and network
despite capability-label mismatch. This can delete an externally replaced object
at a recorded handle; Docker volume identities are names. Neither command accepts
caller-selected SQL names or provider handles.
Container/network effects with no acknowledged immutable ID still require original
capability recovery or manual exact removal, not adoption of a same-name replacement.

Both commands verify actual absence before settling durable cleanup obligations.
Unavailable provider/SQL access, failed deletion or unverified absence returns
failure and retains an inspectable obligation. Partial completion permits another
explicit attempt on the same recorded targets. Force authority is invocation-only:
it is not persisted or reused by recovery after a crash. An older daemon that
rejects the flag is an error, never a reason to retry silently without it.

Consumers must stop/join first. Native guardian and private directory/container
ownership checks remain enforced; force does not authorize PID/name-only signaling
or deletion beneath known consumers. Known overlapping retained SQL allocations
block deletion. Shared destruction still refuses **every retained allocation**,
including stopped instances and pending cleanup; explicitly destroy each instance
first. Force does not remove foreign consumers, force volume/network removal, or
implicitly remove volumes from drifted server mounts. Before SQL access, Backlot
still verifies the exact existing server's image/configuration, storage/network,
administration environment and current loopback binding. It creates no replacements
on this path. Restore original topology/admin access if those checks cannot pass.

A missing acknowledged server is not proof that SQL data is gone: its retained
volume may still hold every allocation. When both the exact recorded server container
and backing volume are authoritatively absent at the recorded provider, instance
force can reconcile that instance's SQL effects as absent without SQL access. Missing
network alone, missing server alone, a live server with missing volume, or provider
contact failure cannot establish this proof. Unselected peer obligations remain.

If missing infrastructure prevents SQL cleanup, either restore original topology
and administration manually, or deliberately retire that server's data. For retirement,
stop/join **all affected consumers** first; with trusted private operator inventory,
use provider tools to delete only that exact server container and backing volume,
and verify both absent. Then force-destroy each affected recorded instance ID
individually, followed by shared-destroy of the service ID to remove its remaining
recorded network and metadata. This is destructive whole-server retirement decided
by the operator, not an implicit instance-cleanup cascade. If consumers cannot be
joined, resolve that first or restore access. Manual deletion of exact SQL
allocation objects can also be reconciled by force while the original server
is usable.

An unreadable, lost or corrupt state DB cannot supply a validated CLI target. Force
does not repair/reconstruct it. Retain a private backup and diagnostic inventory;
stop the daemon/consumers through retained authenticated authorities or their owning
supervisor; identify exact effects from trustworthy operator records, delete only
selected effects through provider/SQL administration and verify absence. If target
inventory is unavailable, investigate manually; do not scan/prune or signal observed
PIDs. A fresh state directory requires explicit accounting for old leftovers and
cannot truthfully mark unknown old obligations released. Never publish credentials,
capabilities, SQL statements or raw private state in recovery reports.

The bundled path validates the provisional private [`backlot.manager/v1` messages](../api/v1/manager.go),
bounded to 64 KiB. The [manager contract](adr/20261019T050443877Z-add-project-scoped-shared-service-allocations.md#decision)
separates ownership/effect from exit status and requires transient release-only
force or explicit unsupported failure. Custom execution remains later work.

Shared-server startup retries a bounded number of times using the saved generation
name, pinned image, storage and configuration. Reconciliation authenticates the
original capability and commits the immutable container ID before lifecycle actions.
Foreign collisions remain blockers; missing retained storage is never recreated.
Earlier ambiguous submissions remain tracked even after a later successful reply.

`backlot shared destroy SERVICE_ID` checks retained allocations and consumers, then
atomically retires that physical generation and detaches the logical service.
Fresh use of the same service gets independent resources and empty SQL state;
existing allocations never move automatically. Retired generations cannot start.
List, inspect and destroy expose `retired` and `cleanup_pending`; an empty provider
inspection alone does not mean cleanup finished.

A joined daemon worker retries retired cleanup on startup and while running,
authenticating and deleting late containers without requiring old SQL credentials
or intact topology. It removes unused owned networks independently of create
uncertainty and removes storage only after ownership and consumer checks. Recreated
unverified resources and foreign consumers remain untouched. SQL launch secrets are
discarded at retirement; minimal unresolved cleanup authority can remain indefinitely.
Background cleanup never inherits an earlier invocation's `--force` authorization.
Instance create acknowledgement remains a separate unchanged workflow.


## Execution-scoped image retention

Explicit [build images](manifest.md#execution-scoped-build-images) retain accepted
local Engine IDs and producer/attempt/tag provenance with the resource generation.
Container creation uses the ID, never a mutable tag. Stop/start runs declared
each-start jobs and validates their fresh tag handoff, but keeps accepted IDs even
if an unused candidate differs. Active repeated starts remain idempotent.
First unpinned use, explicit restart, reset and each disposable run may accept an ID;
same-ID restart is valid. A missing retained image fails with explicit restoration
or restart guidance. Recovery preserves pins and never completes a leftover tag
handoff or restarts work automatically.

Restart preserves pre-stop declaration/argument/initialization, sensitive-value,
provider and ownership fences. Once the producer succeeds, changed produced IDs
for **any mounted consumer**, including skipped fresh-only jobs, are rejected
before acceptance/consumer create unless `restart --allow-image-change` was given.
The default late failure leaves the old execution stopped with data/credentials
and old pins retained. The opt-in accepts the changed ID and records a public
application/data compatibility warning with old/new IDs and affected components;
it does not establish compatibility or authorize any later invocation. Other
fences and literal/input image behavior remain unchanged. Use reset when replacing
data is intended. A later consumer failure retains already accepted provenance
and warnings; this is not atomic rollout or rollback of project side effects.

Build-created images and tags remain project-owned, including abandoned failed
attempts and reset/destroy. Acceptance grants no deletion authority or automatic
image-GC. Operators/projects must retain needed IDs and manage image disk use.
