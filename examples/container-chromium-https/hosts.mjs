import { isIPv4 } from 'node:net';

// Select only the explicit Engine entry; never guess or fall back to DNS.
export function engineAddress(hosts, hostname) {
  const entries = hosts.split('\n')
    .map(line => line.split('#')[0].trim().split(/\s+/))
    .filter(fields => fields.slice(1).includes(hostname));
  if (entries.length !== 1 || !isIPv4(entries[0][0]) ||
      entries[0][0].startsWith('127.') || entries[0][0] === '0.0.0.0') {
    throw new Error('expected one exact Engine IPv4 hosts entry');
  }
  return entries[0][0];
}
