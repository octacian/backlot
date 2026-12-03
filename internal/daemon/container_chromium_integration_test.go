//go:build darwin || linux

package daemon

import (
	"context"
	"encoding/json"
	"testing"

	v1 "github.com/octacian/backlot/api/v1"
)

// testContainerChromium extends the existing owned CLI/provider fixture rather
// than provisioning another daemon or maintaining a parallel acceptance harness.
func testContainerChromium(t *testing.T, h *dockerHarness, consumer v1.Component, resources []string, publication *v1.Publication, command func(...string) []byte, image string) {
	t.Helper()
	consumer.Image = ptrValue(fixtureLiteral(image))
	consumer.Environment.Assign = map[string]v1.Value{
		"APP_ORIGIN":     fixtureRef("resource", "origin", "url"),
		"ORIGIN_CA_CERT": fixtureRef("resource", "origin", "ca_cert_path"),
	}
	consumer.Args = v1.StringArguments("node", "--input-type=module", "-e", `
import assert from 'node:assert/strict';
import { openBrowser } from '/recipe/browser.mjs';
import { chromium } from 'playwright';
import { createServer } from 'node:net';
import { mkdtemp, rm, readdir } from 'node:fs/promises';
const origin = process.env.APP_ORIGIN;
const options = {origin, publicRoot:process.env.ORIGIN_CA_CERT, mapping:'engine-hosts'};
const before = (await readdir('/tmp')).filter(x=>x.startsWith('backlot-chromium-'));
await assert.rejects(openBrowser({...options, publicRoot:'/absent.pem'}));
const empty = await mkdtemp('/tmp/untrusted-');
try {
 const host = new URL(origin).hostname;
 const rows=(await (await import('node:fs/promises')).readFile('/etc/hosts','utf8')).split('\n').map(x=>x.trim().split(/\s+/));
 const ip=rows.find(x=>x.slice(1).includes(host))[0];
 const browser = await chromium.launch({env:{...process.env, HOME:empty}, args:[
  '--host-resolver-rules=MAP '+host+':'+new URL(origin).port+' '+ip
 ]});
 try {await assert.rejects((await browser.newPage()).goto(origin),/ERR_CERT_AUTHORITY_INVALID/);}
 finally {await browser.close();}
} finally {await rm(empty,{recursive:true,force:true});}
for (const root of ['/etc/ssl/certs/ISRG_Root_X1.pem',process.env.ORIGIN_CA_CERT]) {
 const browser = await openBrowser({...options, publicRoot:root});
 try {
  const page = await browser.context.newPage();
  if(root !== process.env.ORIGIN_CA_CERT) {
   await assert.rejects(page.goto(origin), /ERR_CERT_AUTHORITY_INVALID/);
  } else {
   await page.goto(origin);
   assert.equal(await page.locator('body').innerText(),'front:/');
   const result=await page.evaluate(async()=>({origin:location.origin,text:await(await fetch('/api/value')).text()}));
   assert.deepEqual(result,{origin,text:'api:/value'});
   // Unmapped localhost hosts and ports must still reach container loopback.
   const url=new URL(origin);
   for(const unrelatedHost of [false,true]) {
    let hit=false;
    const server=createServer(socket=>{hit=true;socket.destroy();});
    await new Promise(resolve=>server.listen(unrelatedHost?Number(url.port):0,'127.0.0.1',resolve));
    try {
     const target=unrelatedHost?'https://other.localhost:'+url.port: 'https://'+url.hostname+':'+server.address().port;
     await assert.rejects(page.goto(target,{timeout:15000}));
     assert.ok(hit,'unselected host/port did not use container loopback');
    } finally {await new Promise(resolve=>server.close(resolve));}
   }
  }
 } finally {await browser.close();}
}
assert.deepEqual((await readdir('/tmp')).filter(x=>x.startsWith('backlot-chromium-')),before);
console.log('container Chromium trust, canonical request and private cleanup verified');
`)
	h.manifest.Components["chromium"] = consumer
	h.manifest.Scenes["chromium"] = v1.Scene{Lifetime: v1.Disposable, Components: []string{"api", "front", "chromium"}, Resources: resources, TerminalJob: "chromium", Publish: publication}
	h.write()
	// Each run creates a fresh Engine mapping and browser; no numeric address is
	// carried from the preceding container invocation.
	for range 2 {
		var result v1.InstanceResponse
		if err := json.Unmarshal(command("run", "chromium", "--project", h.project, "--config", h.config), &result); err != nil {
			t.Fatal(err)
		}
		if result.Instance.Status != v1.Succeeded || result.Instance.Execution.CleanupFailure != "" {
			t.Fatal("container Chromium failed or cleanup incomplete")
		}
		waitComponentLog(t, h.nativeHarness, result.Instance.ID, "chromium", "container Chromium trust, canonical request and private cleanup verified")
		if _, err := h.cli.Destroy(context.Background(), result.Instance.ID); err != nil {
			t.Fatal(err)
		}
	}
}
