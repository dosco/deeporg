// Run from TestPermissionDisclosureBrowser on a synthetic installation.
import { pathToFileURL } from "node:url";
import assert from "node:assert/strict";
const url = new URL(process.argv[2]);
assert.equal(url.hostname, "127.0.0.1");
const { chromium } = await import(process.env.PLAYWRIGHT_MODULE
  ? pathToFileURL(process.env.PLAYWRIGHT_MODULE) : "playwright");
const browser = await chromium.launch({channel: "chrome", headless: true});
try {
  const page = await browser.newPage({ viewport: {width: 320, height: 720}, hasTouch: true });
  page.setDefaultTimeout(5000);
  const errors = [];
  const packets = [];
  page.on("pageerror", error => errors.push(error.message));
  page.on("response", response => {
    if (response.url().includes("/access/grants")) packets.push(response);
  });
  await page.route("**/*", route => new URL(route.request().url()).origin === url.origin ? route.continue() : route.abort());
  const summary = page.getByText("Delegated tasks and temporary access");
  const button = name => page.getByRole("button",{name,exact:true});
  const privateText = "Repair instructions appear here.";
  const forbidden = /CONTRACT_MARKER|Hidden title|Support report/;
  async function verify(visible) {
    const [dom, tree, stored] = await Promise.all([
      page.content(), page.locator("body").ariaSnapshot(),
      page.evaluate(() => JSON.stringify([sessionStorage,localStorage,history.state])),
    ]);
    assert.doesNotMatch(stored, forbidden);
    assert(!stored.includes(privateText));
    for (const body of [dom,tree]) {
      assert.doesNotMatch(body, forbidden);
      assert.equal(body.includes(privateText), visible);
    }
    assert(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth));
  }
  await page.goto(url.href);
  await summary.focus();
  await page.keyboard.press("Enter");
  await button("Open preview").click().catch(async error => {
    console.error(await page.locator("body").ariaSnapshot(), errors, packets.map(r=>[r.status(),r.url()]));
    throw error;
  });
  await page.getByText("A report section is available to request.").waitFor();
  await verify(false);
  await button("Close result").click();
  await button("Open section").click();
  await page.getByText(privateText).waitFor();
  for (const width of [320,390,768,1024,1280]) {
    await page.setViewportSize({width,height:720});
    for (const colorScheme of ["dark","light"]) {
      await page.emulateMedia({colorScheme});
      await verify(true);
    }
  }
  await button("Open section").waitFor({state:"hidden"});
  for (const response of packets) {
    assert.match(response.headers()["cache-control"], /no-store/);
    const text = await response.text();
    assert.doesNotMatch(text, forbidden);
    if (!response.url().endsWith("/use")) assert(!text.includes(privateText));
  }
  assert.equal(packets.filter(r => r.url().endsWith("/use")).length, 2);
  await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent("pagehide",{persisted:true})));
  await page.getByText(privateText).waitFor({state:"detached"});
  await page.evaluate(() => window.dispatchEvent(new PageTransitionEvent("pageshow",{persisted:true})));
  await verify(false);
  await page.reload();
  if (!(await page.locator("details").first().evaluate(el => el.open))) await summary.click();
  await page.getByText("Report section",{exact:true}).waitFor();
  await verify(false);
  assert.equal(await button("Open section").count(),0);
  assert.deepEqual(errors, []);
} finally { await browser.close(); }
