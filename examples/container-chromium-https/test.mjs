import assert from 'node:assert/strict';
import { openBrowser } from './browser.mjs';
const browser = await openBrowser({
  origin: process.env.APP_ORIGIN,
  publicRoot: process.env.ORIGIN_CA_CERT,
  mapping: 'engine-hosts',
});
try {
  const page = await browser.context.newPage();
  await page.goto(process.env.APP_ORIGIN);
  assert.equal(await page.locator('body').innerText(), 'container Chromium');
  assert.deepEqual(await page.evaluate(async () => ({
    origin: location.origin, value: await (await fetch('/value')).text(),
  })), { origin: process.env.APP_ORIGIN, value: 'canonical request' });
  console.log('container Chromium canonical TLS and page-origin request verified');
} finally {
  await browser.close();
}
