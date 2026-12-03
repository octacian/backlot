# Container Chromium over canonical HTTPS

This opt-in recipe runs a disposable Playwright Chromium job against a native
application through managed Caddy. It preserves the canonical URL, Host, SNI and
normal certificate verification. It supports Linux amd64 local rootful Docker
IPv4 bridges with an explicitly reachable native managed gateway.

The browser explicitly maps exactly the selected canonical hostname and HTTPS
port to its current Engine-generated `/etc/hosts` IPv4 entry. This is browser
configuration, not ordinary DNS evidence. Other hosts and ports retain Chromium
resolution behavior. The rule is not an application navigation authorization
boundary. Recreate the container and browser after Engine networking changes.

## Prepare

Install Node for the native sample application, Docker Engine, Backlot and stock
native Caddy separately. Build the explicit fixture image from the repository:

```sh
docker pull mcr.microsoft.com/playwright:v1.64.1-noble
docker build --pull=false -t backlot-container-chromium-https:local examples/container-chromium-https
```

The Dockerfile pins the image digest and matching Playwright package; `npm ci`
uses the committed lock. Stock `libnss3-tools` supplies certutil. Image provisioning
is an explicit adopter operation; Backlot does not install dependencies.

Use a private machine configuration outside the checkout:

```yaml
version: backlot/v1
docker:
  endpoint: unix:///var/run/docker.sock
caddy:
  mode: managed
  executable: /absolute/path/to/caddy
  endpoint: http://127.0.0.1:2020
  https_port: 8443
  https_bind_address: 172.17.0.1 # Verify your Engine host gateway first.
```

Choose available ports and confirm the reachable address and firewall policy.
Administration remains loopback. See [Linux setup](../../docs/platforms.md) for
host resolver prerequisites and daemon-effective trust. The daemon must trust its
own root for publication probes; this is separate from container browser trust.
For an isolated fixture, start the daemon with an explicit `SSL_CERT_FILE` pointing
to a private public-root copy, start its gateway, then copy that gateway's public
root there. Do not copy private keys or mount private CA directories.

## Run

From this directory, with your already started daemon/gateway:

```sh
backlot plan test --config /absolute/private/machine.yaml --json
backlot run test --state-dir /absolute/private/daemon --config /absolute/private/machine.yaml --json
```

The manifest explicitly supplies `APP_ORIGIN`, a read-only `ORIGIN_CA_CERT` file
and Engine `host-gateway`. The terminal job navigates normally and fetches `/value`
from the page's origin. A successful result includes the verification marker in
browser logs. The disposable scene removes its consumers and routes through
normal lifecycle cleanup; destroy its retained instance when no longer needed.

## Reuse the bootstrap

Copy `browser.mjs` and `hosts.mjs` together with the declared Playwright dependency into your application
image. Call `openBrowser({origin, publicRoot, mapping: 'engine-hosts'})`, use its
Playwright `context`, and always `await browser.close()` in `finally`. It creates
an invocation-owned HOME, NSS database and profile, imports only the selected
public root with stock certutil, and removes its state on normal close or launch
failure. Container teardown remains the crash cleanup boundary; no recovery
supervisor is installed. Missing or ambiguous exact hosts entries fail closed.

Node trust is separate: if a Node client also consumes the origin, explicitly set
`NODE_EXTRA_CA_CERTS` to the mounted public root before starting Node. Browser
trust does not configure Node, host/global stores or another browser invocation.

## Evidence boundary

The initial real CLI proof used source `92a03b7`, Ubuntu 26.04.1 amd64,
Engine 29.10.1, Caddy 2.11.7, Playwright 1.64.1 and Chromium 156.0.8078.80
(`/ms-playwright/chromium-1248/chrome-linux64/chrome`). Image index digest:
`sha256:2f05f8a734509a7b3f26a912639488ee08f58a7b292d14d62271bcff9038768f`.
These are tested versions, not executable version gates. This does not establish
macOS Desktop, WSL, rootless/remote Engine, IPv6 or other-browser compatibility.
The provider regression runs in the existing Ubuntu runtime job; local fixture
results and hosted CI results must be reported separately.
