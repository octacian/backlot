# Install and operate Backlot

For macOS/Linux targets, prerequisites and WSL guidance,
see [platforms](platforms.md). Git is needed for worktrees and `lsof`
for runtime diagnostics (included with macOS). Go/source installations need Go
1.27.3 or a compatible newer patch; Make is needed only for source builds. Native commands must stay in their supervised process group.

Install Docker only for container scenes. Published scenes require
[managed local HTTPS or external Caddy](https.md). Trust, external DNS/public
certificates, toolchains and system services remain explicit operator setup;
The daemon never installs trust. Explicit foreground `gateway trust` commands
manage exact host effects through stock OS authorization; browser trust stays
separate. See [host trust](https.md#explicit-host-trust-and-retirement).

## Release installer and updates

[install.sh](https://github.com/octacian/backlot/blob/main/install.sh) installs macOS
ARM64/Linux amd64 releases using stock `sh`, `curl`, `tar` and SHA-256 tools; Go is
not required. The target release must contain `backlot install-replace`. A running
daemon also requires an old CLI/daemon supporting `activity`;
unsupported or incompatible peers fail before replacement. Use
[Go installation](#go-installation) or [manual archives](#release-archive-installation)
for older helperless releases or peers without these contracts.

Download the script from a reviewed repository/ref, inspect it, then run:

```sh
curl --fail --location --proto '=https' --tlsv1.2 \
  https://raw.githubusercontent.com/octacian/backlot/main/install.sh -o install.sh
sh install.sh
```

The default is latest stable at `~/.local/bin/backlot`. Set an absolute
`--destination /path/backlot` whose parent is canonical, user-owned and not writable
by others; symlinks and unrecognized executables are refused. Check the printed
PATH selection for shadowing and adjust PATH yourself; profiles are never edited.

Fresh destinations accept `--version vX.Y.Z` for an exact supporting tag. Existing
installs accept only latest-stable updates: explicit versions and downgrades are
refused; a verified same-version rerun is a no-op. Other installations and project
pins are unchanged.

With a receipt-capable release helper, successful script installation records `.backlot-receipt.json` beside the binary,
with its destination, version and SHA-256 digest. A same-version rerun establishes
a missing receipt only when the installed bytes match the verified archive.
A receipt-write failure after replacement reports that the binary was installed;
rerun the verified installer to restore provenance. Do not manufacture receipts.
Older supporting helpers still install verified releases but cannot record provenance;
the installer reports this limitation. Use the official installer for later maintenance
until a receipt-capable release has been installed; unsupported helpers cannot bootstrap
authorization for `backlot upgrade`.
`--expected-version TAG` requires the resolved latest release to equal a previously
reviewed target; a changed latest release fails before replacement.

Opt in to matching project skills with `sh install.sh --skills`. With `npx`
available this invokes `skills@1.7.4` from the exact installed release tag and lets
its installer review supported agents/destinations in the current project. Missing
`npx` prints manual instructions. Skipping skills has no binary effect; a skill
failure leaves the successful binary installation intact. See
[skill installation](agent-skills.md#installation-and-updates) for prerequisites
and a separate global installation command.

Only the default state root or explicit `--state-dir /absolute/private/state` is
checked. With a running daemon, the installer reports observed running/kept and
unsettled/unknown workload counts and preparing admissions from bounded `activity`
pages, then asks `y`/`n`/`l`: `y` authorizes shutdown,
`n` cancels, and `l` displays the recorded activity pages before asking `y`/`n`
again. Settled workloads retaining allocations and shared server intent can also
appear. Consent
uses the controlling terminal even with `curl ... | sh -s -- ...`; no terminal
means cancellation when consent is required. Counts are changing observations, including overlapping categories.

The old compatible CLI performs `daemon stop` before lock-held atomic
replacement. Daemon shutdown fences new admissions, joins owned workloads and
stops administrative services while retaining application data. No preparatory
bulk stop, per-target stop loop or automatic retry is added.
Failed/uncertain cleanup, validation or replacement errors preserve the old binary.
Interruption cancels replacement, though accepted shutdown may finish. Owned
temporary files are cleaned after children settle; SIGKILL/power loss may leave
them for inspection. After replacement, explicitly start the installed binary
in the same state root; the daemon remains stopped. State, data, evidence and CA
identity are preserved.
See the [helper contract](cli.md) for deadlines and completion limits.

Checksums detect corruption, **not publisher authentication**. The shared
[archive trust and security policy](#release-archive-installation) also applies to
the installer.

## Go installation

```sh
go install github.com/octacian/backlot/cmd/backlot@latest
backlot version --json
```

The executable package is `cmd/backlot`; the module root is not an executable.
Go installs into `GOBIN` when set, otherwise into `bin` under the first `GOPATH`
directory (default `$HOME/go/bin`). Put that directory on PATH if it is not already
there. This path downloads and builds the command without a repository checkout,
Make or a separate `go mod download` step. It does not install the example files;
the [macOS quickstart](../examples/macos-quickstart/README.md#prepare-once) explains
how to obtain those.

`@latest` follows Go's version selection: before a release exists it resolves to
a pseudo-version, and after stable tags exist it normally selects the highest
release. It is convenient but not a reproducible pin; `@main` also moves. Once
`v0.1.0` is published, pin an installation or CI job with:

```sh
go install github.com/octacian/backlot/cmd/backlot@v0.1.0
backlot version --json
```

Version JSON reports linked release identity or Go's resolved module version,
including pseudo-versions. A full commit is reported when available; tagged Go
module installations may carry only their exact module version. `go version -m
"$(command -v backlot)"` additionally shows build settings. Local checkout builds
report `dev`/`dev-dirty`, and unpublished archives use `dev-REVISION`; these are
not official releases.

## Release observations and self-upgrade

`backlot version` and `backlot doctor` report the caller's installed version,
latest known stable release and conservative installation method. When enabled,
these explicit diagnostics refresh missing/stale observations with a two-second
release-request budget. Successful information is cached for 24 hours; failure
retains stale information and backs off for one hour. Unknown/stale information
does not fail the command or change doctor health. Caller identity never identifies
the running daemon's build.

Ordinary human commands only read this cache and may show a notice once per newly
observed newer release. They perform no release request or background work. A
user who runs no diagnostics may therefore receive no notice; deleted/unwritable
caches can cause notices to repeat. Machine/protocol output never gets incidental
notices. Explicit diagnostic JSON includes structured release/install observations.
Set `BACKLOT_NO_UPDATE_CHECK=1` to disable diagnostic refresh and notices; a nonempty
`CI` does so by default. Existing cache files remain inert while disabled.

For a recognized stable installation:

```sh
backlot upgrade --state-dir /absolute/private/state
backlot upgrade --yes --state-dir /absolute/private/state --json
backlot upgrade --skills
```

Upgrade always resolves a fresh published target; the advisory cache never
authorizes replacement. It displays commands and the selected state root before
asking `y/n`; EOF cancels. `--yes`/`-y` approves this upgrade prompt only.
The separate terminal consent to stop a running selected daemon still applies,
including counts and `l` listing; without a controlling terminal it refuses.
Success leaves the daemon stopped for explicit startup. Other state roots require
operator coordination as described below.

Script self-upgrade requires the standard `~/.local/bin/backlot` path and a matching
installer receipt. Historical script installs should rerun the official installer
to verify and record provenance. Go self-upgrade requires a stable, unreplaced
module installation at the active `GOBIN` or first `GOPATH/bin`; it installs the
exact tag into a private stage before the same ownership-held replacement.
Custom, symlinked, copied, package-managed, pseudo-version and development builds
receive manual instructions. The installer still supports explicit custom
destinations; their maintenance remains an explicit installer operation.

JSON upgrade requires `--yes` and excludes interactive `--skills`; its typed
NDJSON plan precedes execution and its result distinguishes installed binary,
receipt and skills outcomes. Child tool output is captured. Human `--skills` uses
the same optional matching-tag procedure as the shell installer. Receipt/skill
failure after installation never rolls back or conceals the installed binary.

## Release archive installation

After publication, select an exact release from
[GitHub Releases](https://github.com/octacian/backlot/releases). Download
`backlot_v0.1.0_darwin_arm64.tar.gz` for macOS ARM64, or
`backlot_v0.1.0_linux_amd64.tar.gz` for Ubuntu 24.04/Debian 13.4 amd64, together
with `backlot_v0.1.0_checksums.txt`. Other targets are not supplied. In an empty
directory containing those downloads, verify the selected archive's line before
extraction (the manifest also lists the other target):

```sh
checksum=$(grep '  backlot_v0.1.0_darwin_arm64.tar.gz$' backlot_v0.1.0_checksums.txt) &&
printf '%s\n' "$checksum" | shasum -a 256 -c - &&
tar -xzf backlot_v0.1.0_darwin_arm64.tar.gz &&
./backlot version --json &&
mkdir -p "$HOME/.local/bin" &&
install -m 0755 backlot "$HOME/.local/bin/backlot"
```

On Linux substitute the Linux archive name and use `sha256sum -c -` for the
checksum command. Require an `OK` result and matching `v0.1.0` identity; missing
or mismatched checksum entries are failures. Put `$HOME/.local/bin` on PATH and
use `command -v backlot` to check which installation wins. Archives contain just
the executable, LICENSE and notices.

For both release-installation paths, checksums detect corruption, not publisher
authentication. Archives are unsigned/unnotarized; macOS security policy remains
an operator decision. Neither method installs Caddy, Docker, dependencies or trust.
The installer uses no sudo or background updater and never edits shell profiles.

## Upgrade, removal and compatibility

Prefer CLI and daemon from the same release. The [release installer](#release-installer-and-updates)
performs bounded selected-state maintenance and leaves the daemon stopped. For
manual/Go replacement, use
the old matching binary to stop the daemon in each selected state directory:
`/path/to/old/backlot daemon stop --state-dir /absolute/private/state --json`.
Wait for exit/lock release, install the verified new binary, then explicitly run
`backlot infra start --state-dir /absolute/private/state --json` to restore the
daemon and selected managed gateway. This also retries eligible pending scene-route
cleanup; inspect remaining blockers as described in
[managed recovery](https.md#managed-gateway-recovery). Binary upgrade preserves
private state and CA identity; do not delete them to bypass a version
error. Existing API/state checks reject incompatible pairings. See
[state compatibility](containers.md#state-compatibility) for retained forward
upgrades from v9 and matching-binary recovery; pinning an older executable does
not make newer state readable. Downgrades/reversible migrations are not promised.

`v0.1.x` patches preserve documented CLI invocation/exit behavior, JSON/local API,
manifest/machine configuration and retained-state upgrade handling. Breaking
changes require a new `0.x` minor and migration notes. The executable release,
wire/schema namespace and persisted-state format are independent versions;
`1.0.0` is reserved for a deliberately stable public API. Use the exact tag's
[documentation](https://github.com/octacian/backlot/tree/v0.1.0/docs) and
[schemas](https://github.com/octacian/backlot/tree/v0.1.0/schemas) after publication,
and read its release/upgrade notes. Published tags and assets never move or get
replaced; corrections get a new patch version.

To remove, first stop the daemon with its matching binary, then delete only the
installed executable at the path you selected (for example
`rm "$HOME/.local/bin/backlot"`).
For Go installs use the actual `GOBIN`/`GOPATH/bin` path. State, logs, artifacts,
databases and CA identity remain for explicit lifecycle/retention handling; removal
does not revoke system/browser trust or clean provider resources implicitly.

## Reproducible source build and dependency notices

For a reviewed checkout and reproducible local build, install Make, then:

```sh
git clone https://github.com/octacian/backlot.git
cd backlot
```

Review/select the source revision before building:

```sh
go mod download
make release-build
bin/backlot-darwin-arm64 version --json
shasum -a 256 bin/backlot-darwin-arm64
install -m 0755 bin/backlot-darwin-arm64 /your/user/bin/backlot
```

For Linux amd64, use `make release-build RELEASE_GOOS=linux RELEASE_GOARCH=amd64`
and install `bin/backlot-linux-amd64` instead. Run `sha256sum` on Linux.

`release-build` defaults to `GOOS=darwin`, `GOARCH=arm64`, supports explicit
`RELEASE_GOOS`/`RELEASE_GOARCH`, fixes `CGO_ENABLED=0`, trims build
paths and excludes automatic VCS stamping, wall-clock time and Go build IDs. It
links the source commit/time while retaining a `dev` version. Rebuild twice with
the same Go toolchain/modules/flags and source identity, compare with
`cmp`, and record SHA-256 and `go version -m`. Cross-builds do not prove runtime
support. No release distribution, signing, notarization or installer is promised
by this plain binary command. `make release-snapshot` installs pinned GoReleaser
OSS locally and prepares both unpublished archives/checksums under ignored
`dist/`; `make release-package` requires a clean tagged checkout and produces the
real-tag form without publishing. Their declarative configuration is
[.goreleaser.yaml](../.goreleaser.yaml). See [packaging checks](testing.md#release-packaging-and-publication) and the
[release procedure](preparing-a-release.md).

Every binary, including ordinary source builds and `go install`, embeds the full
[LICENSE](../LICENSE) and generated [THIRD_PARTY_NOTICES.md](../THIRD_PARTY_NOTICES.md).
Run `backlot licenses` to print both; copying the executable alone preserves
attribution without adjacent files or a share directory. Archives also retain
readable copies. Notices include linked CLI/optional acceptance application
modules and the Go standard library. `make notices` regenerates from downloaded
pinned source; `make notices-check` rejects drift. Inventories label macOS ARM64
and Linux amd64 CLI dependencies separately from the optional macOS/container application. Reviewed
source-embedded notices live in `cmd/notices/supplements.json`, bound to exact
module versions and source SHA-256; dependency/source changes require attribution
review before regeneration. The current linked-source audit includes the wsutil
UTF-8 decoder notice, fiat-crypto scalar notice, and ported YAML source notices.
The inventory keeps fixture-only dependencies distinct from CLI dependencies.
The acceptance application uses
MPL-2.0 MySQL driver source unmodified, obtainable at its recorded module version
with `go mod download -json github.com/go-sql-driver/mysql@v1.9.3`. Its license
notice identifies covered source obligations; the fixture driver is not linked
into `backlot`. Docker/Chromium distributions carry their own license notices;
their images are operator-built setup dependencies, not bundled binary contents.

<a id="explicit-setup-and-daily-use"></a>

## Daily loop

From an unfamiliar checkout, discover declarations before installing application
tools, entering credentials or starting providers:

```sh
backlot scene list --json
backlot scene describe test --json
backlot config show --json
```

List/describe validate declarations without machine/private configuration, seeds,
tools, providers or a daemon. `config show` composes validated local sources and
shows input presence and safe settings; it does not resolve executables or prove
provider availability. Install the application's dependencies separately. If
inputs or local tool overrides are needed, use `backlot project setup` once;
repeat it to inspect, or use `--edit` to change the private registration.
See [configuration layers](manifest.md#registered-private-project-configuration).

Start infrastructure explicitly from the intended tool/environment context.
`infra start` composes the daemon and selected managed gateway after [HTTPS setup](https.md);
without managed configuration it starts administration alone.
Use the same `--state-dir` throughout if overriding the default:

```sh
backlot infra start --json
backlot plan test --json -- APPLICATION_TEST_ARGS
backlot doctor --scene test --json
backlot run test --json -- APPLICATION_TEST_ARGS
```

Plan is an offline operational check of selected tools, inputs and seeds in the
**caller** context. Doctor checks selected providers and tool lookup in the
**daemon** context; `healthy` means no observed failure, even when some checks are
`deferred` or `unsupported`. Compare requested scope with completed checks.
Neither command proves a test ran. A long-lived daemon retains its startup PATH
and inherited environment; changing your shell does not update it. See
[tool selection](daemon.md#scoped-provider-diagnostics).

For a persistent scene use `scene start dev --detached` instead of the disposable run above.
It returns at readiness and leaves accepted startup/runtime daemon-owned. After
repairing a failed scene, start again for one new attempt; starting or ready work
stays running. See [configuration and overlapping starts](cli.md#commands-and-defaults).
Human interactive `scene start dev` owns one new attempt by default; `--attached`
selects this explicitly for JSON/pipes. It refuses existing runtime rather than
adopting it. After readiness, `d` releases ownership and leaves runtime running;
Ctrl+C stops it. See [attachment controls](cli.md#commands-and-defaults). Status/follow/logs and
export only observe: disconnecting them does not stop work or renew its lease.

Record the returned instance ID and original CLI exit. Named startup nests the
instance under `result`; ordinary `run` uses `instance`. To investigate:

```sh
backlot checkout list --limit 10 --json
backlot status INSTANCE_ID --json
backlot doctor --instance INSTANCE_ID --json
backlot logs INSTANCE_ID --page --limit 100 --json
backlot fixtures INSTANCE_ID --json
backlot export INSTANCE_ID --output ./saved-run --wait=45s --json
```

Use the returned list/log continuation with unchanged filters; pages are live
reads, not a consistent snapshot. Status can succeed while reporting failed
execution. Check original test exit, orchestration, collection and cleanup
independently; see [machine-result examples](cli.md#interpreting-machine-results).
Export needs settled producers and a new destination beneath a private caller-owned
parent outside daemon state. A kept failure must be stopped first. Captured logs
and application artifacts can contain secrets: review evidence before sharing.

End only your selected work:

```sh
backlot scene stop dev --json
backlot destroy INSTANCE_ID --json
```

Stop preserves persistent data; destroy removes that instance's owned data and
erases attempt results/logs/artifacts. Export needed diagnostics before destroy;
caller-owned bundles survive. Use destroy only when the data
is no longer needed. Named stop still works with a broken/deleted manifest;
recorded IDs are the fallback when checkout identity is unavailable. Never prune
by resource name, hostname or observed PID. Preserve state on uncertain cleanup
and retry through the same daemon scope. See the
[lifecycle decision table](daemon.md#identity-and-lifecycle).
Use `infra stop` for deliberate scope-wide infrastructure cleanup with verified
ownership release. `daemon stop` shares the cancellable precommit boundary while
retaining its compatible stopping result. Neither is
routine scene cleanup; both reach peer projects/worktrees in the selected scope.

For activity across projects/worktrees in the selected daemon, run
`backlot activity --json`. Use `stop --all` only when the entire selected scope
is authorized; it can stop peers belonging to other projects. It retains data
and administrative services. Read [the scope, bounds and partial-result contract](cli.md#scope-wide-activity-and-workload-stop)
before bulk cleanup; a lost reply never authorizes an automatic retry.

Before retiring a checkout, run `backlot checkout destroy` to review its permanent
data/evidence loss, export needed diagnostics and confirm cleanup. For a checkout
already removed, preview `backlot orphan cleanup` in the same state root. See
[cleanup consent and recovery](cli.md#checkout-and-orphan-cleanup) for automation,
missing-volume caveats and explicit retry.

## Diagnosis and recovery

| Symptom | Diagnosis and next action |
| --- | --- |
| Cannot contact daemon | Use the same `--state-dir`; run `daemon status`/`doctor`, inspect the private startup log, then explicitly start. Never delete a live or uncertain socket/lock. |
| Missing/conflicting project identity | Use `project diagnose --project PATH --config MACHINE --section candidates` for exact retained IDs and read-only preview commands, or `--section blockers` for remedies. A new project without retained candidates needs normal setup/start. Recover using public list/inspect/diagnose responses; never read private state/registry files for IDs or values. See [recovery diagnosis](cli.md#reassociate-retained-project-data). |
| Missing tool/input/seed | Compare offline `plan` paths with `doctor --project PATH --scene NAME` in the daemon context; errors show the attempted tool and declaration source. For a local tool override use `project setup --edit`; configure required inputs/seeds explicitly. |
| Image unavailable | Explicitly pull/build the declared image with Docker tooling, then start the failed persistent scene again. For a pinned build image, restore it or follow its restart guidance. Backlot never pulls implicitly. |
| Database TCP ready but application unavailable | Use application preparation or a command probe that verifies credentials/schema; do not equate an open port with application readiness. |
| Probe or preparation failed | Inspect component logs and failure detail; correct the application, then start the persistent scene again once cleanup finishes. Failed fresh-only initialization is not recorded as successful. |
| Scene failed after readiness | Read the required-service exit/supervision diagnostic and historical logs. No automatic retry; fix the cause before another explicit persistent start. |
| Need machine/project/public CA paths | Use scoped doctor; distinguish effective scene inputs, recorded launch files and current file drift. `public_ca_certificate` locates the actual public root; `gateway trust status` distinguishes host and retained daemon-effective trust. Explicit foreground installation requires the displayed fingerprint and normal OS authorization; doctor never installs trust. |
| Container origin fails while host succeeds | Use explicit `--instance ID --container-probe-image ALREADY_PRESENT_IMAGE`; compare default image trust against optional `--probe-public-ca`, DNS, TCP and normally verified TLS. Follow the documented image contract; no implicit pull/workload/resolver override occurs. |
| Public origin unavailable | Verify selected gateway status, normal DNS and TLS trust, and exact owned scope first. Check host and container consumers separately. Keep unrelated routes intact; never reload a stale bootstrap. |
| Manifest drift | Start reports unapplied changes for running work. New attempts use compatible current configuration and startup-details selections; restart applies changes to running work. Retained storage/initialization/sensitive contract changes require explicit reset/destroy. |
| Kept disposable failure | Inspect results/logs/fixtures; stop runtime and export needed diagnostics before destroy by ID. Successful runs still clean up. |
| Cleanup uncertain or foreign consumer present | Preserve journal/resources; restore provider access or remove only your verified consumer, then retry stop/destroy. After native force-stop, deliberate data recovery can use [native survivor acknowledgement](cli.md#native-survivor-data-recovery), accepting surviving-writer data risk. Never prune by name, PID or hostname. |
| Daemon crash | Start the same binary/state directory; recovery stops verifiably owned survivors and marks interrupted, retains data/managed CA and reports evidence gaps. Inspect, explicitly start the managed gateway, then start scenes again after diagnosis and cleanup. Unavailable gateway retains exact route cleanup uncertainty for retry. |
| Managed gateway uncertain after temporary control loss | Retry `gateway stop` in the same state directory. If still fenced, choose restored authority, controlled reboot or explicit survivor-risk acknowledgement with force; follow [managed recovery](https.md#managed-gateway-recovery). Retain configuration and CA. |
| State upgrade or unsupported version | Follow [state compatibility](containers.md#state-compatibility): stop the old daemon with its matching binary before upgrading, wait for exit/lock release, then explicitly start the newest binary in the same directory. Version 9 is the minimum supported baseline; retained steps from v9 support skipped releases without reset. Pre-v9 and other unsupported formats are rejected unchanged; preserve them for matching-binary diagnosis and lifecycle. |
| Evidence expired | Status retains `evidence_expired`; expired logs/artifacts cannot be recovered from deleted containers. Configure daemon age/size/count retention before runs; see [history and pruning](evidence.md#retained-attempt-history). |

To refresh the daemon's startup PATH after changing shell/tool setup, stop it
normally, wait for exit/lock release, then explicitly start it from the intended
context with the same `--state-dir`. Keep the state directory and retained data.
Recheck scoped doctor; apply changed selection to a scene only through its existing
explicit start/restart lifecycle. See [daemon commands](daemon.md#commands).

Never remove retained data while a consumer may still run. A cleanup failure is a
failure, with remaining handles preserved for recovery. Private state and captured
application logs may contain secrets; publish only reviewed sanitized evidence.

## Command and machine-output reference

See the [CLI reference](cli.md) for current commands, defaults, framing, errors,
exit status, cancellation and installed contract/schema discovery.

<a id="cli-invocation-and-results"></a>
<a id="installed-read-contracts-and-schemas"></a>

The former invocation/result and installed-schema sections now live in that
reference; these anchors remain for existing links.
