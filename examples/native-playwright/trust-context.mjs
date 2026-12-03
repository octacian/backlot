// Optional Linux application fixture: owns only its temporary browser trust state.
import { X509Certificate } from 'node:crypto';
import { execFile as execFileCallback } from 'node:child_process';
import { promisify } from 'node:util';
import { mkdtemp, mkdir, writeFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join, isAbsolute } from 'node:path';
import { chromium, firefox } from 'playwright';

const execFile = promisify(execFileCallback);

// Validate transferred public PEM independently of native managed provenance.
// The expected DER SHA-256 must come from the caller's independently chosen pin.
export function validatePublicCA({ certificatePEM, expectedFingerprint }) {
  if (!/^[a-f0-9]{64}$/.test(expectedFingerprint ?? '') ||
      typeof certificatePEM !== 'string' ||
      !/^\s*-----BEGIN CERTIFICATE-----\s+[A-Za-z0-9+/=\s]+-----END CERTIFICATE-----\s*$/.test(certificatePEM)) {
    throw new Error('expected one public CA PEM and an independent lowercase SHA-256 pin');
  }
  const cert = new X509Certificate(certificatePEM);
  const encoded = certificatePEM.replace(/-----BEGIN CERTIFICATE-----|-----END CERTIFICATE-----|\s/g, '');
  if (!Buffer.from(encoded, 'base64').equals(cert.raw)) throw new Error('unexpected data in public CA');
  const fingerprint = cert.fingerprint256.replaceAll(':', '').toLowerCase();
  if (!cert.ca || !cert.checkIssued(cert) || !cert.verify(cert.publicKey) || fingerprint !== expectedFingerprint) {
    throw new Error('public CA does not match the selected self-signed CA pin');
  }
  return Object.freeze({ certificatePEM: cert.toString(), fingerprint });
}

// Read only the CLI's live public snapshot; never dereference daemon source paths.
export async function readBacklotPublicCA({ backlot = 'backlot', stateDir, expectedFingerprint }) {
  if (!isAbsolute(stateDir)) throw new Error('stateDir must be absolute');
  const { stdout } = await execFile(backlot, ['gateway', 'trust', 'status', '--state-dir', stateDir, '--json'],
    { timeout: 30_000, maxBuffer: 1024 * 1024 });
  const result = JSON.parse(stdout);
  const ca = result.ca;
  if (result.error || result.api_version !== 'v1' || result.action !== 'status' ||
      result.outcome !== 'observed' || ca?.api_version !== 'v1' ||
      ca.provenance !== 'validated-managed-ca-pin' || ca.state_directory !== stateDir ||
      ca.certificate_path !== join(stateDir, 'gateway/data/pki/authorities/local/root.crt')) {
    throw new Error('invalid live Backlot public CA snapshot');
  }
  const publicCA = validatePublicCA({ certificatePEM: ca.certificate_pem, expectedFingerprint });
  if (ca.fingerprint !== publicCA.fingerprint) throw new Error('snapshot fingerprint mismatch');
  return publicCA;
}

// Run ordinary application automation with fresh Linux NSS/profile state.
// null publicCA permits negative controls with an empty store. No supplied path
// is adopted or removed. Normal runner cancellation must allow this finalizer.
export async function withTrustContext({ engine, publicCA, certutil = 'certutil' }, callback) {
  if (process.platform !== 'linux') throw new Error('per-run NSS trust requires Linux');
  const browserType = engine === 'chromium' ? chromium : engine === 'firefox' ? firefox : null;
  if (!browserType) throw new Error('engine must be chromium or firefox');
  const selected = publicCA == null ? null : validatePublicCA({
    certificatePEM: publicCA.certificatePEM, expectedFingerprint: publicCA.fingerprint,
  });
  // Resolve under the application environment before redirecting browser HOME.
  const executablePath = browserType.executablePath();
  const root = await mkdtemp(join(tmpdir(), 'backlot-playwright-'));
  let context;
  let value;
  const failures = [];
  try {
    const home = join(root, 'home');
    const profile = join(root, 'profile');
    const env = { ...process.env, HOME: home, XDG_CONFIG_HOME: join(home, '.config'),
      XDG_DATA_HOME: join(home, '.local/share'), XDG_CACHE_HOME: join(home, '.cache'),
      XDG_RUNTIME_DIR: join(root, 'runtime') };
    delete env.SSL_CERT_FILE;
    delete env.SSL_CERT_DIR;
    delete env.PLAYWRIGHT_FIREFOX_POLICIES_JSON;
    const store = engine === 'chromium' ? join(env.XDG_DATA_HOME, 'pki/nssdb') : profile;
    for (const path of [home, profile, store, env.XDG_CONFIG_HOME, env.XDG_CACHE_HOME, env.XDG_RUNTIME_DIR]) {
      await mkdir(path, { recursive: true, mode: 0o700 });
    }
    await execFile(certutil, ['-N', '--empty-password', '-d', `sql:${store}`], { env });
    if (selected) {
      const pem = join(root, 'root.pem');
      await writeFile(pem, selected.certificatePEM, { mode: 0o600 });
      await execFile(certutil, ['-A', '-d', `sql:${store}`, '-n', 'Backlot per-run root', '-t', 'C,,', '-i', pem], { env });
    }
    context = await browserType.launchPersistentContext(profile, {
      executablePath, env,
      ...(engine === 'firefox' ? { firefoxUserPrefs: { 'security.enterprise_roots.enabled': false } } : {}),
    });
    value = await callback(context);
  } catch (error) {
    failures.push(error);
  } finally {
    if (context) {
      try { await context.close(); } catch (error) { failures.push(error); }
    }
    try { await rm(root, { recursive: true, force: true }); }
    catch (cause) { failures.push(new Error(`cannot clean owned browser state at ${root}`, { cause })); }
  }
  if (failures.length === 1) throw failures[0];
  if (failures.length) throw new AggregateError(failures, 'browser operation and teardown failed', { cause: failures[0] });
  return value;
}
