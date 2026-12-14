// Real CLI/gateway/browser regression; every fixture path belongs to this run.
import { pathToFileURL } from 'node:url';
import assert from 'node:assert/strict';
import { execFile as execFileCallback } from 'node:child_process';
import { promisify } from 'node:util';
import { mkdtemp, readFile, writeFile, readdir, rm } from 'node:fs/promises';
import { join } from 'node:path';
import { tmpdir } from 'node:os';
import { createServer } from 'node:https';
import { once } from 'node:events';
const execFile = promisify(execFileCallback);
const { readBacklotPublicCA, validatePublicCA, withTrustContext } = await import(pathToFileURL(process.env.TRUST_HELPER));
const selection = { backlot: process.env.BACKLOT, stateDir: process.env.BACKLOT_STATE, expectedFingerprint: process.env.EXPECTED_PIN };
const publicCA = await readBacklotPublicCA(selection);
await assert.rejects(readBacklotPublicCA({ ...selection, expectedFingerprint: '0'.repeat(64) }), /pin/);
assert.throws(() => validatePublicCA({ certificatePEM: publicCA.certificatePEM.repeat(2), expectedFingerprint: publicCA.fingerprint }));
assert.throws(() => validatePublicCA({ certificatePEM: 'private or malformed', expectedFingerprint: publicCA.fingerprint }));
const fixtures = await mkdtemp(join(tmpdir(), 'tls-fixtures-'));
const openssl = (...args) => execFile('openssl', args, { cwd: fixtures });
const owned = async () => (await readdir(tmpdir())).filter(name => name.startsWith('backlot-playwright-'));
try {
  await openssl('req', '-x509', '-newkey', 'ec', '-pkeyopt', 'ec_paramgen_curve:P-256', '-nodes', '-keyout', 'ca.key', '-out', 'ca.pem', '-days', '1', '-subj', '/CN=Unrelated test CA', '-addext', 'basicConstraints=critical,CA:TRUE');
  const pem = await readFile(join(fixtures, 'ca.pem'), 'utf8');
  const { X509Certificate } = await import('node:crypto');
  const wrongCA = validatePublicCA({ certificatePEM: pem, expectedFingerprint: new X509Certificate(pem).fingerprint256.replaceAll(':', '').toLowerCase() });
  // A known root with independently invalid leaves proves normal TLS checks.
  await openssl('req', '-new', '-newkey', 'ec', '-pkeyopt', 'ec_paramgen_curve:P-256', '-nodes', '-keyout', 'leaf.key', '-out', 'leaf.csr', '-subj', '/CN=wrong.invalid');
  await writeFile(join(fixtures, 'index'), '');
  await writeFile(join(fixtures, 'serial'), '03\n');
  await writeFile(join(fixtures, 'ca.conf'), `[ca]
 default_ca=fixture
[fixture]
 database=index
 serial=serial
 new_certs_dir=.
 certificate=ca.pem
 private_key=ca.key
 default_md=sha256
 policy=names
[names]
 commonName=supplied
`);
  const servers = [];
  const sockets = new Set();
  try {
    const invalidOrigins = [];
    for (const [name, san, days, error] of [
      ['hostname', 'DNS:wrong.invalid', '1', /ERR_CERT_COMMON_NAME_INVALID|SSL_ERROR_BAD_CERT_DOMAIN/],
      ['expired', 'IP:127.0.0.1', '-1', /ERR_CERT_DATE_INVALID|SEC_ERROR_EXPIRED_CERTIFICATE/],
    ]) {
      await writeFile(join(fixtures, 'extensions'), `subjectAltName=${san}\nbasicConstraints=CA:FALSE\nextendedKeyUsage=serverAuth\n`);
      if (name === 'expired') {
        await openssl('ca', '-batch', '-config', 'ca.conf', '-in', 'leaf.csr', '-startdate', '200101000000Z', '-enddate', '210101000000Z', '-extfile', 'extensions', '-notext', '-out', `${name}.pem`);
      } else {
        await openssl('x509', '-req', '-in', 'leaf.csr', '-CA', 'ca.pem', '-CAkey', 'ca.key', '-set_serial', '2', '-days', days, '-extfile', 'extensions', '-out', `${name}.pem`);
      }
      const server = createServer({ key: await readFile(join(fixtures, 'leaf.key')), cert: await readFile(join(fixtures, `${name}.pem`)) }, (_, res) => res.end('ok'));
      server.on('connection', socket => { sockets.add(socket); socket.once('close', () => sockets.delete(socket)); });
      servers.push(server);
      server.listen(0, '127.0.0.1');
      await once(server, 'listening');
      invalidOrigins.push({ origin: `https://127.0.0.1:${server.address().port}`, error });
    }
    for (const engine of ['chromium', 'firefox']) {
      const visit = async (context, rejection) => {
        const page = await context.newPage();
        if (rejection) await assert.rejects(page.goto(process.env.BROWSER_ORIGIN), /ERR_CERT_AUTHORITY_INVALID|SEC_ERROR_UNKNOWN_ISSUER/);
        else {
          await page.goto(process.env.BROWSER_ORIGIN);
          assert.equal(await page.textContent('body'), 'ok');
        }
      };
      const ambient = { ...process.env };
      // Both invocations overlap. An empty peer cannot borrow the selected root.
      let release;
      const held = new Promise(resolve => { release = resolve; });
      let ready;
      const entered = new Promise(resolve => { ready = resolve; });
      const trusted = withTrustContext({ engine, publicCA }, async context => {
        await visit(context, false);
        ready();
        await held;
        await visit(context, false);
      });
      // Propagate a launch failure instead of leaving the peer waiting forever.
      trusted.catch(ready);
      try {
        await entered;
        assert.equal((await owned()).length, 1);
        await withTrustContext({ engine, publicCA: null }, async context => {
          assert.equal((await owned()).length, 2);
          await visit(context, true);
        });
        assert.equal((await owned()).length, 1);
      } finally { release(); await trusted; }
      assert.deepEqual([...new Set([...Object.keys(process.env), ...Object.keys(ambient)])].filter(key => process.env[key] !== ambient[key]), []);
      await withTrustContext({ engine, publicCA: wrongCA }, context => visit(context, true));
      await withTrustContext({ engine, publicCA: wrongCA }, async context => {
        const page = await context.newPage();
        for (const { origin, error } of invalidOrigins) await assert.rejects(page.goto(origin), error);
      });
      const original = new Error('original application failure');
      await assert.rejects(withTrustContext({ engine, publicCA }, () => { throw original; }), error => error === original);
      await assert.rejects(withTrustContext({ engine, publicCA, certutil: join(fixtures, 'absent-certutil') }, () => assert.fail('setup failure invoked callback')), /ENOENT/);
      await assert.rejects(withTrustContext({ engine, publicCA }, async context => {
        const closed = once(context.browser(), 'disconnected', { signal: AbortSignal.timeout(15_000) });
        const page = await context.newPage();
        if (engine === 'chromium') {
          const session = await context.newCDPSession(page);
          void session.send('Browser.crash').catch(() => {});
        } else {
          await page.goto('about:crashparent', { timeout: 10_000 }).catch(() => {});
        }
        await closed;
        throw original;
      }), error => error === original);
      const closeError = new Error('close failure');
      await assert.rejects(withTrustContext({ engine, publicCA }, async context => {
        const close = context.close.bind(context);
        context.close = async () => { await close(); throw closeError; };
        throw original;
      }), error => error instanceof AggregateError && error.cause === original && error.errors[1] === closeError);
      assert.deepEqual(await owned(), []);
      console.log(`${engine}: canonical trust, missing/wrong roots, hostname/date, concurrent independence, setup/application cleanup verified`);
    }
  } finally { for (const socket of sockets) socket.destroy(); await Promise.all(servers.map(server => new Promise((resolve, reject) => server.close(error => error ? reject(error) : resolve())))); }
} finally { await rm(fixtures, { recursive: true, force: true }); }
