# Native Playwright over loopback HTTP

This adopter recipe uses a native Node server and native Playwright 1.64.1
Chromium. Backlot gives each invocation a dynamic loopback port, forwards the
terminal argument vector, empties the opted-in `reports/` directory under its
output lock before any component starts, and retains it before stopping the scene.
No gateway, certificate, container or browser shard matrix is needed.

From the repository root, build Backlot with `make build`. Install application
dependencies separately, before starting a daemon that will run this project:

```sh
cd examples/native-playwright
npm ci --ignore-scripts --no-audit --no-fund
export PLAYWRIGHT_BROWSERS_PATH="$PWD/.browsers"
export PLAYWRIGHT_SKIP_BROWSER_GC=1
npx --no-install playwright install chromium
```

Linux machines also need Playwright's documented browser OS prerequisites.
The example pins Node 26.8.1. Backlot does not install application dependencies.
If using `PLAYWRIGHT_BROWSERS_PATH`, set it before launching the fixture daemon.

Choose a new private absolute directory for `STATE`, outside the checkout, and
an existing private absolute directory for `EVIDENCE`. Use the built binary's
absolute path as `BACKLOT`:

```sh
"$BACKLOT" daemon start --state-dir "$STATE" --json
"$BACKLOT" run browser --project "$PWD" --state-dir "$STATE" --json -- --grep 'counter interaction'
```

The command after `--` goes straight to Playwright, which owns selection and
workers. The retained `reports/invocation.json` records its argument vector and
resolved URL. There is no intervening npm/shell/test-runner wrapper. Replace
`app.mjs` and the test with your application while preserving the explicit port
mapping, readiness dependency and output group.

Save the returned instance ID as `ID`. Assertion failure preserves the original
terminal exit separately from infrastructure, collection and cleanup errors.
Interrupting the live `backlot run` cancels its disposable execution. The pinned
runner can retain partial traces without final Playwright HTML/JSON or screenshots;
see the [observed cancellation limitation](../../docs/evidence.md#native-runner-cancellation).

After the execution settles, export to a new destination before removing private
fixture state:

```sh
"$BACKLOT" export "$ID" --output "$EVIDENCE/$ID" --wait=45s --state-dir "$STATE" --json
"$BACKLOT" destroy --state-dir "$STATE" --json "$ID"
"$BACKLOT" daemon stop --state-dir "$STATE" --json
```

Inspect every command's result. A cleanup error requires retry/diagnosis with the
same state; retain uncertain state. The exported `index.html`, logs, Playwright
HTML/JSON, screenshots and traces, when produced, can outlive the daemon. Strict export rejects
known collection gaps rather than inventing reports. Keep the bundle together;
open traces with the matching installed Playwright viewer.

This directory is the application template. Repository lifecycle, signal and
evidence-format verification belongs outside it; the existing managed HTTPS
example remains [separate](../ci-scenes/README.md).

## Optional Linux HTTPS trust context

For a host Linux browser accessing a managed Backlot origin, copy
[trust-context.mjs](trust-context.mjs) into your application alongside its normal
Playwright dependency. Install stock NSS `certutil` and Playwright's browser OS
prerequisites separately. This helper does not install dependencies or host trust.

Select the expected root DER SHA-256 fingerprint independently (for example,
from your operator's already verified gateway setup), then use the live CLI public
snapshot. You do not need to find daemon files:

```js
import { readBacklotPublicCA, withTrustContext } from './trust-context.mjs';

const publicCA = await readBacklotPublicCA({
  backlot: '/absolute/path/to/backlot',
  stateDir: '/absolute/private/state',
  expectedFingerprint: selectedFingerprint,
});
await withTrustContext({ engine: 'firefox', publicCA }, async context => {
  const page = await context.newPage();
  await page.goto(canonicalBacklotOrigin);
  // Save wanted screenshots, traces and other diagnostics before returning.
});
```

`engine` is `chromium` or `firefox`. The callback receives a fresh persistent
`BrowserContext`; persistent describes the Playwright API, not profile reuse.
The helper resolves the application's normal browser executable before supplying
a private launch HOME and XDG directories. Each call seeds only its own NSS store
with server-only `C,,` trust, disables Firefox enterprise-root inheritance, and
preserves normal hostname, date and chain checks. It never changes `process.env`.
The CA grant can trust any leaf signed by that root; it does not restrict origins.
Do not set `ignoreHTTPSErrors` or use browser TLS bypass flags.

The caller owns test-runner cancellation. Let normal shutdown run the finalizer:
it awaits `context.close()` and attempts removal of only this invocation's private
temporary tree, including on setup failure or browser crash. Application errors
retain their identity; combined teardown failures are an `AggregateError` with the
original failure first and as `cause`. Removal errors identify the owned location.
Forced Node/OS termination can prevent finalizers and leave processes or temporary
files, just as for ordinary Playwright jobs. There is no crash recovery protocol
or guarantee that interrupted downloads or traces are flushed.

For a remote browser host, transfer only the public PEM through your chosen
channel and validate it there with a separately selected pin:

```js
import { validatePublicCA, withTrustContext } from './trust-context.mjs';
const publicCA = validatePublicCA({ certificatePEM, expectedFingerprint });
await withTrustContext({ engine: 'chromium', publicCA }, automation);
```

A PEM bundle does not authenticate its own provenance. Do not copy private CA
keys, daemon capabilities or private state to the browser host. The receiving
helper does not dereference source-host paths. Canonical DNS resolution, listener
exposure and reachability are separate caller responsibilities. macOS, WebKit and
container Chromium are outside this recipe.

Runtime evidence uses Ubuntu 26.04 amd64, Playwright 1.64.1, bundled Chromium 156.0.8078.4 and
Firefox 157.0, with `browserType.executablePath()` and headless persistent contexts.
These describe tested versions rather than an allowlist or upgrade permission
requirement. The regression runs in the existing native recipe CI job with real
CLI, daemon, Caddy and browsers; see [testing](../../docs/testing.md#linux-playwright-browser-trust).
