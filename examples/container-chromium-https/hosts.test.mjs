import assert from 'node:assert/strict';
import { test } from 'node:test';
import { engineAddress } from './hosts.mjs';

const host = 'bl-0123456789012345678901234567890123456789.backlot.localhost';

test('selects the exact declared address, including aliases and comments', () => {
  assert.equal(engineAddress(`127.0.0.1 localhost\n172.18.0.1 alias ${host} # gateway\n`, host), '172.18.0.1');
});

for (const [name, rows] of [
  ['missing', `172.18.0.1 other.${host}\n# 172.18.0.1 ${host}`],
  ['ambiguous', `172.18.0.1 ${host}\n172.19.0.1 ${host}`],
  ['duplicate', `172.18.0.1 ${host}\n172.18.0.1 ${host}`],
  ['invalid IPv4', `172.18.0.999 ${host}`],
  ['IPv6', `::1 ${host}`],
  ['loopback', `127.2.3.4 ${host}`],
  ['unspecified', `0.0.0.0 ${host}`],
]) {
  test(`rejects ${name} mapping`, () => {
    assert.throws(() => engineAddress(rows, host), /expected one exact Engine IPv4 hosts entry/);
  });
}
