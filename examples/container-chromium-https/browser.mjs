// Browser-local trust and mapping for an explicitly selected managed origin.
import { mkdtemp, mkdir, readFile, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { isIPv4 } from 'node:net';
import { execFileSync } from 'node:child_process';
import { chromium } from 'playwright';

export async function openBrowser({ origin, publicRoot, mapping }) {
  const url = new URL(origin);
  if (url.protocol !== 'https:' || url.username || url.password ||
      !/^bl-[a-f0-9]{40}\.backlot\.localhost$/.test(url.hostname) ||
      url.pathname !== '/' || url.search || url.hash || !publicRoot ||
      mapping !== 'engine-hosts') {
    throw new Error('select an HTTPS origin, publicRoot and engine-hosts mapping');
  }
  // Read the Engine file directly: generic lookup may synthesize localhost.
  // Ambiguous declarations fail rather than selecting a guessed destination.
  const entries = (await readFile('/etc/hosts', 'utf8')).split('\n')
    .map(line => line.split('#')[0].trim().split(/\s+/))
    .filter(fields => fields.slice(1).includes(url.hostname));
  if (entries.length !== 1 || !isIPv4(entries[0][0]) ||
      entries[0][0].startsWith('127.') || entries[0][0] === '0.0.0.0') {
    throw new Error('expected one exact Engine IPv4 hosts entry');
  }
  const home = await mkdtemp(join(tmpdir(), 'backlot-chromium-'));
  let context;
  const remove = () => rm(home, { recursive: true, force: true });
  try {
    const nss = join(home, '.pki', 'nssdb');
    await mkdir(nss, { recursive: true });
    execFileSync('certutil', ['-N', '--empty-password', '-d', `sql:${nss}`]);
    execFileSync('certutil', ['-A', '-d', `sql:${nss}`, '-n', 'backlot-origin',
      '-t', 'C,,,', '-i', publicRoot]);
    // A fresh process bounds resolver cache lifetime to this invocation.
    context = await chromium.launchPersistentContext(join(home, 'profile'), {
      headless: true,
      env: { ...process.env, HOME: home, XDG_CONFIG_HOME: join(home, 'config'),
        XDG_CACHE_HOME: join(home, 'cache'), XDG_DATA_HOME: join(home, 'data') },
      args: [`--host-resolver-rules=MAP ${url.hostname}:${url.port || '443'} ${entries[0][0]}`],
    });
    return {
      context,
      async close() {
        try { await context.close(); } finally { await remove(); }
      },
    };
  } catch (error) {
    try { await context?.close(); } finally { await remove(); }
    throw error;
  }
}
