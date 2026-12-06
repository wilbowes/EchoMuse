#!/usr/bin/env node
// Drives headless Chromium through the shot list and writes the PNGs.
//
// Run by capture.py inside the digest-pinned Playwright image (the one CI's
// dashboard-console-errors job uses), on the host network so it reaches the
// controller and the fake Echo bridge on 127.0.0.1. It boots nothing: the
// controller, the demo fleet and the fake Echo are capture.py's. It is given
// one JSON file (argv[2]) holding the shots for ONE phase, already normalised
// by capture.py, and how to reach everything.
//
// A shot that cannot be reached, or a callout whose target is not on the page
// (or is on it more than once), fails the run with the shot id and the target.
// That is what keeps the screenshots from rotting: a renamed button breaks the
// docs build rather than leaving an arrow pointing at nothing.

import { chromium } from 'playwright';
import fs from 'node:fs';
import path from 'node:path';

const cfg = JSON.parse(fs.readFileSync(process.argv[2], 'utf8'));
const HERE = cfg.screensDir || path.dirname(new URL(import.meta.url).pathname);
const failures = [];
const written = [];

const browser = await chromium.launch();
console.log(`chromium ${browser.version()}`);

const ctx = await browser.newContext({
  viewport: cfg.defaults.viewport,
  deviceScaleFactor: cfg.scale,
  colorScheme: cfg.theme,
  reducedMotion: 'reduce',
  acceptDownloads: true,
});

// As uat/console_check.mjs: the dashboard animates unconditionally, and a
// control caught mid-fade is a screenshot nobody can reproduce. The caret
// blinks, so it goes too.
await ctx.addInitScript(() => {
  addEventListener('DOMContentLoaded', () => {
    const s = document.createElement('style');
    s.textContent = '*,*::before,*::after{transition:none!important;animation:none!important;caret-color:transparent!important}';
    document.head.appendChild(s);
  });
});
const HA = cfg.host === 'home-assistant';
await ctx.addInitScript(([theme, token, via]) => {
  localStorage.setItem('em-theme', theme);
  if (token) {
    localStorage.setItem('em_token', token);
    localStorage.setItem('em_role', 'admin');
    localStorage.setItem('em_auth_via', via);
  } else {
    localStorage.removeItem('em_token');
  }
}, [cfg.theme, cfg.signedIn ? cfg.token : null, HA ? 'ingress' : 'password']);

// ── Home Assistant, as far as the page can tell ─────────────────────────────
//
// The guide's reader opens the dashboard from Home Assistant's sidebar: the
// page lives under https://<HA>/api/hassio_ingress/<session>/ and the
// controller, told so by Supervisor's X-Ingress-Path header, puts that path
// in <base href>. Here every request to that origin is answered by the
// controller on 127.0.0.1 with the same header, and the events WebSocket is
// piped through. What is NOT reproduced is Supervisor's authentication: the
// session is the admin's password session, under the 'ingress' label the
// landing page gives an HA sign-in. No request leaves this machine.
const HA_HOST = 'homeassistant.local';
const entryFor = shot => !HA ? `${cfg.base}/`
  : `${shot.insecure ? `http://${HA_HOST}:8123` : `https://${HA_HOST}`}${cfg.ingressPath}/`;
const toController = url => cfg.base + (url.pathname.slice(cfg.ingressPath.length) || '/') + url.search;

if (HA) {
  await ctx.route(u => u.hostname === HA_HOST, route => answer(route).catch(e => {
    // A request still in flight when its shot's page closes (the Updates
    // tab's asset check, which waits on the Echo's shell) fails here. Said,
    // not thrown: thrown, it ends the whole run.
    console.log(`  note: ${route.request().method()} ${new URL(route.request().url()).pathname}: ${String(e.message || e).split('\n')[0]}`);
    return route.abort().catch(() => {});
  }));
  async function answer(route) {
    const req = route.request();
    const url = new URL(req.url());
    if (url.pathname.startsWith('/__fake_echo/')) {
      const r = await fetch(cfg.bridge + url.pathname.slice('/__fake_echo'.length),
        { method: 'POST', body: req.postDataBuffer(), headers: { 'Content-Type': 'application/json' } });
      return route.fulfill({ status: r.status, body: Buffer.from(await r.arrayBuffer()),
                             contentType: 'application/json' });
    }
    if (!url.pathname.startsWith(cfg.ingressPath)) return route.fulfill({ status: 404, body: 'not the add-on' });
    const resp = await route.fetch({ url: toController(url),
      headers: { ...req.headers(), 'x-ingress-path': cfg.ingressPath } });
    // The controller's own address, as an add-on on a LAN host would report
    // it, rather than the loopback this run binds to.
    // and on the ports the add-on publishes (8767 plain, 8770 TLS).
    if (/\/api\/system\/status$/.test(url.pathname)) {
      const j = JSON.parse((await resp.text()).replaceAll('127.0.0.1', cfg.controllerIp));
      if (j.link) Object.assign(j.link, { port: 8767, tls_port: j.link.tls_port ? 8770 : 0 });
      if (cfg.updateChecksOn) j.update_checks_enabled = true;
      return route.fulfill({ response: resp, body: JSON.stringify(j) });
    }
    // The Echo firmware release the controller would offer (the Latest
    // Release tile and the Updates tab). The controller asks GitHub, whose
    // newest GA today is older than the firmware main pairs with; the page is
    // told the paired one, so header, tile and Echo agree.
    if (/\/api\/releases\/(latest|check)$/.test(url.pathname) && resp.ok()) {
      const j = JSON.parse(await resp.text());
      if (j && typeof j === 'object' && 'version' in j) {
        Object.assign(j, { version: cfg.firmwareVersion, notes: 'Demo release notes.',
          release_url: `https://github.com/wilbowes/EchoMuse/releases/tag/${cfg.firmwareVersion}` });
      }
      return route.fulfill({ response: resp, body: JSON.stringify(j) });
    }
    return route.fulfill({ response: resp });
  }
  await ctx.routeWebSocket(u => u.hostname === HA_HOST, ws => {
    const url = new URL(ws.url());
    const sock = new WebSocket(toController(url).replace(/^http/, 'ws'));
    sock.binaryType = 'arraybuffer';
    const early = [];
    sock.onopen = () => early.splice(0).forEach(m => sock.send(m));
    sock.onmessage = e => ws.send(typeof e.data === 'string' ? e.data : Buffer.from(e.data));
    sock.onclose = () => ws.close();
    sock.onerror = () => ws.close();
    ws.onMessage(m => sock.readyState === 1 ? sock.send(m) : early.push(m));
    ws.onClose(() => sock.close());
  });
}

// ── The fake Echo (fake_echo/) ───────────────────────────────────────────────
// The page reaches the fake Echo's bridge on its own origin under HA (routed
// above), or directly on 127.0.0.1 standalone.
await ctx.addInitScript(c => { window.__EM_FAKE_ECHO_CFG = c; },
  { bridge: HA ? '/__fake_echo' : cfg.bridge, serial: cfg.wizardSerial });
await ctx.addInitScript({ path: path.join(HERE, 'fake_echo/page_fake.js') });
const ADB_MODULE = fs.readFileSync(path.join(HERE, 'fake_echo/adb_module.mjs'), 'utf8');
// Exactly the three modules the wizard loads, at exactly the version it pins.
// Anything else from esm.sh is refused and fails the run: a new import or a
// version bump in dashboard.jsx has to be looked at here, not guessed.
const ESM_OK = [
  /^https:\/\/esm\.sh\/@yume-chan\/adb-daemon-webusb@2\.1\.0\?/,
  /^https:\/\/esm\.sh\/@yume-chan\/adb@2\.1\.0\?/,
  /^https:\/\/esm\.sh\/@yume-chan\/adb-credential-web@2\.1\.0\?/,
];
await ctx.route('https://esm.sh/**', route => {
  const url = route.request().url();
  if (ESM_OK.some(r => r.test(url))) {
    return route.fulfill({ body: ADB_MODULE, contentType: 'application/javascript',
                           headers: { 'Access-Control-Allow-Origin': '*' } });
  }
  failures.push(`the wizard loaded ${url}, which the fake ADB library does not stand in for`);
  return route.abort();
});
// The two wizard requests that would go to GitHub through the controller:
// the latest server binary, and the emOS build (which fetches the init).
// Both are answered with fake_echo/device.py's files.
await ctx.route('**/api/provision/latest_binary', route => route.fulfill({
  body: fs.readFileSync(cfg.assets.server), contentType: 'application/octet-stream',
  headers: { 'X-Release-Version': cfg.assets.serverVersion },
}));
// Held for a few seconds, as a real build takes a while: the step runs by
// itself, and a shot of it running needs it to be running.
await ctx.route('**/api/provision/emos_image', async route => (await new Promise(r => setTimeout(r, 5000)), route).fulfill({
  body: fs.readFileSync(cfg.assets.emos), contentType: 'application/octet-stream',
  headers: { 'X-Image-MD5': cfg.assets.emosMd5, 'X-Build-Info': JSON.stringify(cfg.assets.emosInfo) },
}));

// ── Finding things ───────────────────────────────────────────────────────────

const describe = t => Object.entries(t).filter(([k]) => !['label', 'box', 'n'].includes(k))
  .map(([k, v]) => `${k} ${JSON.stringify(v)}`).join(', ');

// One element, visible, or a clear error. `nth` picks among several matches;
// without it, several is an error, because an arrow at the wrong one of two
// identical buttons is worse than no arrow.
async function locate(page, t) {
  let loc;
  if (t.selector) loc = page.locator(t.selector);
  else if (t.button) loc = page.getByRole('button', { name: t.button, exact: t.exact ?? false });
  else if (t.field) loc = page.getByLabel(t.field, { exact: t.exact ?? false })
    .or(page.getByPlaceholder(t.field, { exact: t.exact ?? false }));
  else if (t.tab) loc = page.locator('.em-tabs button', { hasText: new RegExp(`^${esc(t.tab)}$`, 'i') });
  else if (t.text) loc = page.getByText(t.text, { exact: t.exact ?? false });
  else throw new Error(`a target needs one of text, button, field, tab or selector (got ${describe(t)})`);
  loc = loc.filter({ visible: true });
  const n = await loc.count();
  if (n === 0) throw new Error(`${describe(t)}: not on the page`);
  if (t.nth != null) {
    if (t.nth >= n) throw new Error(`${describe(t)}: only ${n} match(es)`);
    return loc.nth(t.nth);
  }
  if (n > 1) throw new Error(`${describe(t)}: ${n} matches — make it more specific, or add nth: 0..${n - 1}`);
  return loc;
}

const esc = s => s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');

async function waitLocate(page, t, ms = 15_000) {
  const end = Date.now() + ms;
  for (;;) {
    try { return await locate(page, t); } catch (e) {
      if (Date.now() > end) throw e;
      await page.waitForTimeout(250);
    }
  }
}

// ── Getting to a state ───────────────────────────────────────────────────────

async function openDashboard(page, shot) {
  await page.goto(entryFor(shot), { waitUntil: 'domcontentloaded' });
  if (!cfg.signedIn) {
    await page.waitForLoadState('networkidle');
    return;
  }
  await page.locator('[aria-label="Add device"]').waitFor({ timeout: 20_000 });
  await page.waitForLoadState('networkidle').catch(() => {});
}

async function closeModal(page) {
  const btn = page.locator('button[title="Close"]').filter({ visible: true }).last();
  if (await btn.count()) await btn.click();
  await page.waitForTimeout(300);
}

const STEPS = {
  async device(page, label) {
    await (await waitLocate(page, { text: label, exact: true })).click();
    await page.waitForSelector('.em-tabs', { timeout: 20_000 });
  },
  async settings(page, tab) {
    await page.getByRole('button', { name: 'Settings', exact: true }).click();
    await page.waitForSelector('.em-tabs', { timeout: 20_000 });
    if (typeof tab === 'string') await STEPS.tab(page, tab);
  },
  async tab(page, label) {
    await (await waitLocate(page, { tab: label })).click();
    await page.waitForTimeout(600);
  },
  async click(page, what) {
    const t = typeof what === 'string' ? { text: what } : what;
    let loc;
    try { loc = await waitLocate(page, typeof what === 'string' ? { button: what, exact: true } : t, 1500); }
    catch { loc = await waitLocate(page, t); }
    await loc.click();
    await page.waitForTimeout(400);
  },
  async fill(page, { field, value, exact, nth }) {
    await (await waitLocate(page, { field, exact, nth })).fill(String(value));
  },
  // `scroll_to: <text>` centres it; `scroll_to: {text: …, gap: 24}` puts it
  // `gap` px below the top of its scrolling panel (under a tab bar, say).
  async scroll_to(page, what) {
    const t = typeof what === 'string' ? { text: what } : what;
    const loc = await waitLocate(page, t);
    await loc.evaluate((el, gap) => {
      if (gap == null) { el.scrollIntoView({ block: 'center' }); return; }
      el.scrollIntoView({ block: 'start' });
      let p = el.parentElement;
      while (p && !(p.scrollHeight > p.clientHeight && /(auto|scroll)/.test(getComputedStyle(p).overflowY))) p = p.parentElement;
      if (p) p.scrollTop -= gap;
    }, t.gap ?? null);
    await page.waitForTimeout(200);
  },
  async scroll_top(page, what) {
    const loc = await waitLocate(page, typeof what === 'string' ? { text: what } : what);
    await loc.evaluate(el => el.scrollIntoView({ block: 'start' }));
    await page.waitForTimeout(200);
  },
  async wait_for(page, what) {
    await waitLocate(page, typeof what === 'string' ? { text: what } : what, 30_000);
  },
  // Leaves the pointer there, so hover-only detail is in the shot.
  async hover(page, what) {
    await (await waitLocate(page, typeof what === 'string' ? { text: what } : what)).hover();
    await page.waitForTimeout(300);
  },
  async pause(page, ms) { await page.waitForTimeout(ms); },
  async close(page) { await closeModal(page); },
  async wizard(page, want) { await driveWizard(page, want); },
};

// ── The provisioning wizard ──────────────────────────────────────────────────
//
// Driven step by step, as a person would: the shot names a step (by its id in
// _EMOS_STEPS or its label) and `when` — `ready` (the step is current and
// waiting for its button) or `done` (it has run). Shots in one run share one
// wizard and one fake Echo, so wizard shots must come in step order.
//
// How each step is moved on when a later one is wanted. Steps that run
// themselves (escrow, build, Connect to TWRP when already in TWRP) need
// nothing. A step with no entry here stops the run: a step added to the
// wizard needs a line here, and a decision about what a person would click.
const WIZARD_DRIVERS = {
  connect_android: p => STEPS.click(p, 'Connect Device'),
  connect_twrp:    p => STEPS.click(p, 'Connect to TWRP'),
  escrow_boot:     null,
  install_em:      p => STEPS.click(p, 'Install latest from GitHub'),
  build_emos:      p => STEPS.click(p, 'Build with the latest emOS release'),
  flash_emos:      p => STEPS.click(p, 'Flash emOS'),
  reboot_watch:    p => STEPS.click(p, { button: /Connect Console/ }),
  wifi_register:   async p => {
    if (!await p.getByText('HomeNet', { exact: true }).count()) {
      await STEPS.click(p, 'Scan for networks');
      await waitLocate(p, { text: 'HomeNet', exact: true }, 30_000);
    }
    await STEPS.click(p, { text: 'HomeNet', exact: true });
    await STEPS.fill(p, { field: 'Password', value: 'correct horse battery' });
    await STEPS.click(p, 'Connect');
  },
};

let wizardSteps = null;     // [[id, label], ...] read from the page
let hold = null;            // the CDP session holding a step at its finish

// ── Holding a step at its finish ─────────────────────────────────────────────
//
// A step that runs by itself (Escrow Boot Image) prints its last line and
// moves the wizard on in the same task, so no frame ever shows that line under
// its own step's heading. `when: finishing` stops it there: a conditional
// breakpoint (Chrome DevTools Protocol) on runStep's "step done" line, whose
// condition never pauses. For the named step it leaves a function that does
// what the next three lines would have (mark done, move on, stop running) and
// bumps the step epoch, so runStep takes its own "abandoned" exit instead.
// The page then shows the step as it is at that instant: still running, with
// its whole transcript. The next wizard step calls the function and carries
// on. Nothing in dashboard.jsx changes; if the line it looks for does, this
// fails naming it.
const HOLD_POINT = /if \(abandoned\(\)\)\s*return;\s*markStep\(stepIdx, "done"\);/;

async function holdAtFinish(page, stepId) {
  const cdp = await page.context().newCDPSession(page);
  const scripts = [];
  cdp.on('Debugger.scriptParsed', e => { if (/\/dashboard\.js(\?|$)/.test(e.url)) scripts.push(e.scriptId); });
  await cdp.send('Debugger.enable');
  for (const scriptId of scripts) {
    const { scriptSource } = await cdp.send('Debugger.getScriptSource', { scriptId });
    const m = HOLD_POINT.exec(scriptSource);
    if (!m) continue;
    const before = scriptSource.slice(0, m.index).split('\n');
    const condition = `(STEPS[stepIdx] && STEPS[stepIdx].id === ${JSON.stringify(stepId)} && !window.__emHeld)`
      + ` ? (window.__emHeld = { advance: () => { markStep(stepIdx, 'done');`
      + ` if (stepIdx < STEPS.length - 1) setStep(stepIdx + 1); setRunning(false); } },`
      + ` stepEpoch.current++, false) : false`;
    await cdp.send('Debugger.setBreakpoint', {
      location: { scriptId, lineNumber: before.length - 1, columnNumber: before[before.length - 1].length },
      condition });
    hold = cdp;
    return;
  }
  await cdp.detach();
  throw new Error('cannot hold a step at its finish: runStep\'s `if (abandoned()) return; markStep(stepIdx, "done");` '
    + 'is not in dashboard.js any more — update HOLD_POINT in shoot.mjs');
}

async function releaseHold(page) {
  if (!hold) return;
  await page.evaluate(() => { if (window.__emHeld && window.__emHeld.advance) window.__emHeld.advance(); delete window.__emHeld; });
  await hold.detach().catch(() => {});
  hold = null;
}
const driven = new Set();

async function wizardState(page) {
  return page.evaluate(() => {
    const rows = [...document.querySelectorAll('.em-wizard-step')];
    return {
      states: rows.map(r => ['done', 'error', 'pending'].find(s => r.classList.contains(`em-wizard-step--${s}`)) || 'running'),
      current: rows.findIndex(r => r.classList.contains('em-wizard-step--active')),
      running: !!document.querySelector('.em-wizard-status'),
    };
  });
}

async function driveWizard(page, want) {
  const goal = typeof want === 'string' ? { step: want, when: 'ready' } : { when: 'ready', ...want };
  if (!await page.locator('.em-wizard-step').count()) {
    driven.clear();
    await page.locator('[aria-label="Add device"]').click();
    await page.locator('.em-wizard-step').first().waitFor({ timeout: 10_000 });
    // Top-level const in a classic script: readable from the page, so the
    // shot list can use the ids the wizard's own code uses.
    wizardSteps = await page.evaluate('_EMOS_STEPS.map(s => [s.id, s.label])');
  }
  const idx = wizardSteps.findIndex(([id, label]) => id === goal.step || label === goal.step);
  if (idx < 0) {
    throw new Error(`wizard has no step "${goal.step}" (it has: ${wizardSteps.map(s => s[0]).join(', ')})`);
  }
  await releaseHold(page);
  if (goal.when === 'finishing') await holdAtFinish(page, wizardSteps[idx][0]);
  const deadline = Date.now() + 180_000;
  for (;;) {
    const s = await wizardState(page);
    // `when: error` is the failure panel: the step has failed and its
    // diagnostics have been captured (the download button is up).
    if (goal.when === 'error' && s.current === idx && s.states[idx] === 'error' && !s.running) {
      await page.getByRole('button', { name: 'Download diagnostics' }).waitFor({ timeout: 60_000 });
      return;
    }
    if (s.states[s.current] === 'error' && !s.running) {
      const log = await page.locator('.em-console__line--error').allTextContents();
      throw new Error(`wizard step ${s.current + 1} (${wizardSteps[s.current][0]}) failed: `
        + `${log.slice(-2).join(' | ') || 'no error line'} — see fake-echo.log`);
    }
    if (!s.running) {
      if (goal.when === 'ready' && s.current === idx && s.states[idx] === 'pending') return;
      if (goal.when === 'done' && s.states[idx] === 'done') return;
    }
    if (goal.when === 'finishing' && s.current === idx
        && await page.evaluate(() => typeof window.__emHeld === 'object' && !!window.__emHeld)) {
      await page.waitForTimeout(800);     // the transcript's own scroll-to-end
      return;
    }
    if (goal.when === 'running' && s.current === idx && s.running) {
      await page.waitForTimeout(1500);    // let the transcript catch up
      return;
    }
    if (['ready', 'running', 'finishing'].includes(goal.when) && (s.current > idx || s.states[idx] === 'done')) {
      throw new Error(`wizard is already past step "${goal.step}"; wizard shots must be in step order`);
    }
    if (!s.running) {
      const id = wizardSteps[s.current][0];
      if (s.states[s.current] === 'pending' && !driven.has(id) && s.current < idx + (goal.when === 'ready' ? 0 : 1)) {
        if (!(id in WIZARD_DRIVERS)) throw new Error(`no driver for wizard step "${id}": add one to WIZARD_DRIVERS in shoot.mjs`);
        const drive = WIZARD_DRIVERS[id];
        // A step that runs itself gets a moment to start before it is pushed.
        await page.waitForTimeout(800);
        const again = await wizardState(page);
        if (drive && !again.running && again.current === s.current && again.states[s.current] === 'pending') {
          driven.add(id);
          await drive(page);
        }
      }
    }
    if (Date.now() > deadline) throw new Error(`wizard did not reach "${goal.step}" (${goal.when}) within 180s`);
    await page.waitForTimeout(300);
  }
}

// ── Callouts ─────────────────────────────────────────────────────────────────
//
// Drawn IN the page, over the element they point at, so they move with the
// layout. Fixed colours, not the dashboard's tokens: a callout is not part of
// the dashboard and must read the same in both themes.
//
// THE RULE: nothing drawn may cover text. Every marker and label is placed in
// the first candidate spot that overlaps no visible text (the topmost text at
// that point, so a dialog's blurred backdrop does not count), no other
// callout, and stays inside the crop.
//   - A label with no clear spot is left off the image (its number stays; the
//     label is still in the .json) and the run says so.
//   - WARNING text is stricter: text coloured --warn or --error, inside an
//     element whose class names a warning or error, or inside a panel with a
//     --warn/--error border (the first-boot "What you do" panel), plus
//     anything a shot lists under `protect:`. A marker that can only be placed
//     over warning text FAILS the shot. On an irreversible step the warning is
//     the part that has to stay readable.
async function drawCallouts(page, shot, bounds) {
  const boxes = [];
  for (const [i, c] of shot.callouts.entries()) {
    let loc;
    try { loc = await waitLocate(page, c.target, 5_000); } catch (e) {
      throw new Error(`callout ${i + 1} ("${c.label}"): ${e.message}`);
    }
    // Never scrolled into view here: scrolling for one callout moves the
    // ones already measured. A target must be on screen after the steps.
    const r = await loc.boundingBox();
    if (!r) throw new Error(`callout ${i + 1} ("${c.label}"): ${describe(c.target)} has no box (hidden?)`);
    const seen = await loc.evaluate(el => {
      const b = el.getBoundingClientRect();
      const hit = document.elementFromPoint(b.left + b.width / 2, b.top + Math.min(b.height / 2, 8));
      return !!hit && (hit === el || el.contains(hit) || hit.contains(el));
    });
    const inB = r.x >= bounds.x - 1 && r.y >= bounds.y - 1 && r.x + r.width <= bounds.r + 1 && r.y + r.height <= bounds.b + 1;
    if (!seen || !inB) {
      throw new Error(`callout ${i + 1} ("${c.label}"): ${describe(c.target)} is not in view `
        + `(scrolled away, cut off by the crop, or behind something) — add or change a scroll_to step`);
    }
    boxes.push({ ...r, n: c.n ?? i + 1, label: c.show_label === false ? '' : c.label,
                 box: c.box !== false, side: c.side || 'left', beside: !!c.beside });
  }
  const protect = [];
  for (const [i, t] of (shot.protect || []).entries()) {
    let loc;
    try { loc = await waitLocate(page, t, 5_000); } catch (e) {
      throw new Error(`protect ${i + 1}: ${e.message}`);
    }
    protect.push(await loc.boundingBox());
  }
  const res = await page.evaluate(({ boxes, protect, bounds }) => {
    document.getElementById('em-callouts')?.remove();
    const root = document.createElement('div');
    root.id = 'em-callouts';
    root.style.cssText = 'position:fixed;inset:0;pointer-events:none;z-index:2147483647;font:600 13px/1 "DM Sans",system-ui,sans-serif';
    // In the document before anything is measured: an element outside it
    // measures 0x0.
    document.body.appendChild(root);
    const ACC = '#e8590c', PAD = 4, R = 13;

    // What a warning looks like on this page, resolved from its tokens.
    const colourOf = c => { const d = document.createElement('div'); d.style.color = c; root.appendChild(d); const v = getComputedStyle(d).color; d.remove(); return v; };
    const unset = colourOf('var(--em-no-such-token)');
    const WARN = new Set(['var(--warn)', 'var(--error)', 'var(--danger)'].map(colourOf).filter(v => v !== unset));
    const warnish = el => {
      for (let e = el, first = true; e && e !== document.body; e = e.parentElement, first = false) {
        const cs = getComputedStyle(e);
        if (first && WARN.has(cs.color)) return true;
        const cls = typeof e.className === 'string' ? e.className : '';
        if (/(^|[\s_-])(warn|warning|error|danger|caution)\b/i.test(cls)) return true;
        if (parseFloat(cs.borderTopWidth) > 0 && WARN.has(cs.borderTopColor)) return true;
      }
      return false;
    };
    const onTop = (el, r) => {
      const hit = document.elementFromPoint((r.left + r.right) / 2, (r.top + r.bottom) / 2);
      return !!hit && (hit === el || el.contains(hit) || hit.contains(el));
    };
    const text = [];
    const tw = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    for (let n; (n = tw.nextNode());) {
      if (!n.nodeValue.trim()) continue;
      const el = n.parentElement;
      if (!el || el.closest('#em-callouts')) continue;
      const range = document.createRange();
      range.selectNodeContents(n);
      let warn = null;
      for (const r of range.getClientRects()) {
        if (!r.width || !r.height || r.bottom < 0 || r.top > innerHeight || r.right < 0 || r.left > innerWidth) continue;
        if (!onTop(el, r)) continue;
        if (warn === null) warn = warnish(el);
        text.push({ x: r.left, y: r.top, r: r.right, b: r.bottom, warn, what: n.nodeValue.trim().slice(0, 60) });
      }
    }
    for (const el of document.querySelectorAll('input, textarea, select')) {
      const r = el.getBoundingClientRect();
      if (r.width && r.height && onTop(el, r)) text.push({ x: r.left, y: r.top, r: r.right, b: r.bottom, warn: warnish(el), what: `<${el.tagName.toLowerCase()}>` });
    }
    for (const p of protect) text.push({ x: p.x, y: p.y, r: p.x + p.width, b: p.y + p.height, warn: true, what: 'a protected element' });

    const taken = [];        // drawn markers and labels
    const extent = [];
    const notes = [];
    const hits = (a, list) => list.filter(t => a.x < t.r && a.r > t.x && a.y < t.b && a.b > t.y);
    const inside = a => a.x >= bounds.x && a.y >= bounds.y && a.r <= bounds.r && a.b <= bounds.b;
    const outline = boxes.map(b => ({ x: b.x - PAD, y: b.y - PAD, r: b.x + b.width + PAD, b: b.y + b.height + PAD }));

    for (const [i, b] of boxes.entries()) {
      const x = b.x - PAD, y = b.y - PAD, w = b.width + 2 * PAD, h = b.height + 2 * PAD;
      if (b.box) {
        const o = document.createElement('div');
        o.style.cssText = `position:absolute;left:${x}px;top:${y}px;width:${w}px;height:${h}px;border:2.5px solid ${ACC};border-radius:8px;box-shadow:0 0 0 2px #fff8`;
        root.appendChild(o);
      }
      extent.push({ x, y, r: x + w, b: y + h });
      // The marker: on the box's edge or just outside it, nearer this target
      // than any other.
      const L = [[x - R - 3, y + h / 2], [x, y], [x, y + h], [x + R, y - R - 3], [x + R, y + h + R + 3],
                 [x - R - 3, y - R - 3], [x - R - 3, y + h + R + 3]];
      const Rt = [[x + w + R + 3, y + h / 2], [x + w, y], [x + w, y + h], [x + w - R, y - R - 3], [x + w - R, y + h + R + 3],
                  [x + w + R + 3, y - R - 3], [x + w + R + 3, y + h + R + 3]];
      const Mid = [[x + w / 2, y - R - 3], [x + w / 2, y + h + R + 3]];
      const gap = (a, t) => Math.hypot(Math.max(0, t.x - a.r, a.x - t.r), Math.max(0, t.y - a.b, a.y - t.b));
      const others = outline.filter((_, j) => j !== i);
      const own = a => others.every(t => gap(a, outline[i]) < gap(a, t));
      const spots = (b.side === 'right' ? [...Rt, ...L, ...Mid] : [...L, ...Rt, ...Mid])
        .map(([cx, cy]) => ({ cx, cy, x: cx - R, y: cy - R, r: cx + R, b: cy + R })).filter(inside);
      const free = a => !hits(a, text).length && !hits(a, taken).length && !hits(a, others).length;
      const clearSpots = spots.filter(m => free(m) && own(m));
      // THE LABEL RULE: a label touches its own number (right, left, then
      // above or below it at three alignments), covers no text and no other
      // callout, and is nearer its own target than any other target, so it
      // cannot be read as naming its neighbour. The marker goes in the first
      // clear spot that leaves such a place for its label; failing that, in
      // the first clear spot, with the label left off.
      let l = null, lw = 0, lh = 0;
      if (b.label) {
        l = document.createElement('div');
        l.textContent = b.label;
        l.style.cssText = `position:absolute;padding:5px 9px;border-radius:11px;background:${ACC};color:#fff;white-space:nowrap;box-shadow:0 1px 4px #0006;font-weight:600`;
        root.appendChild(l);
        ({ width: lw, height: lh } = l.getBoundingClientRect());
      }
      const G = 3;
      const labelFor = ({ cx, cy }) => {
        const mk = { x: cx - R, y: cy - R, r: cx + R, b: cy + R };
        // `beside: true` keeps it level with its number (the same row).
        return [
          [cx + R + G, cy - lh / 2], [cx - R - G - lw, cy - lh / 2],
          ...(b.beside ? [] : [cx - R, cx - lw / 2, cx + R - lw].flatMap(lx => [[lx, cy - R - G - lh], [lx, cy + R + G]])),
        ].map(([lx, ly]) => ({ x: lx, y: ly, r: lx + lw, b: ly + lh }))
         // Its own target, for nearness, includes its number: a label beside
         // its number on its own row is its own even when the row above is
         // closer to it than its box is. `beside` keeps it on that row.
         .find(a => inside(a) && free(a) && !hits(a, [mk]).length
                    && others.every(t => Math.min(gap(a, outline[i]), gap(a, mk)) < gap(a, t)));
      };
      let clear = null, spot = null;
      if (l) for (const m of clearSpots) { if ((spot = labelFor(m))) { clear = m; break; } }
      clear = clear || clearSpots[0]
           || spots.find(m => !hits(m, text).some(t => t.warn) && !hits(m, taken).length);
      if (!clear) {
        if (l) l.remove();
        const t = spots.length ? hits(spots[0], text).find(t => t.warn) : null;
        return { error: `callout ${b.n}: no place for its number that does not cover warning text`
                        + (t ? ` ("${t.what}")` : ' (nowhere inside the crop)') };
      }
      const m = document.createElement('div');
      m.textContent = b.n;
      m.style.cssText = `position:absolute;left:${clear.x}px;top:${clear.y}px;width:${2 * R}px;height:${2 * R}px;border-radius:50%;background:${ACC};color:#fff;display:flex;align-items:center;justify-content:center;border:2px solid #fff;box-shadow:0 1px 4px #0006`;
      root.appendChild(m);
      taken.push(clear); extent.push(clear);
      if (!l) continue;
      if (!spot) {
        l.remove();
        notes.push(`callout ${b.n}: label "${b.label}" left off — no clear space beside its number`);
        continue;
      }
      l.style.left = `${spot.x}px`; l.style.top = `${spot.y}px`;
      taken.push(spot); extent.push(spot);
    }
    return { extent, notes };
  }, { boxes, protect, bounds });
  if (res.error) throw new Error(res.error);
  return res;
}

async function cropRect(page, crop) {
  let loc;
  if (crop === 'dialog') {
    // The open modal's frame: .em-modal (device, settings) or the wizard,
    // whose frame is the only child of its fixed overlay.
    const h = await page.evaluateHandle(() => document.querySelector('.em-modal')
      || [...document.querySelectorAll('div')].find(d => getComputedStyle(d).position === 'fixed'
           && +getComputedStyle(d).zIndex >= 200 && d.id !== 'em-callouts')?.firstElementChild);
    const el = h.asElement();
    if (!el) throw new Error('crop "dialog": no dialog is open');
    return el.boundingBox();
  }
  loc = await locate(page, typeof crop === 'string' ? { selector: crop } : crop);
  return loc.boundingBox();
}

// ── The run ──────────────────────────────────────────────────────────────────

let page = null;
let inWizard = false;
let wizardBroken = null;
for (const shot of cfg.shots) {
  const t0 = Date.now();
  const wizardShot = shot.steps.some(s => 'wizard' in s);
  // One wizard, one fake Echo: after a wizard shot fails, the later ones
  // cannot be reached, and each would spend its whole timeout finding out.
  if (wizardShot && wizardBroken) {
    failures.push(`${shot.id}: skipped, an earlier wizard shot failed (${wizardBroken})`);
    console.log(`  SKIP ${shot.id}`);
    continue;
  }
  try {
    // Every shot starts from a fresh load, except wizard shots, which carry on
    // the wizard the previous one left open.
    const session = wizardShot ? (shot.insecure ? 'insecure' : 'secure') : false;
    if (!(session && inWizard === session)) {
      if (page) await page.close();
      page = await ctx.newPage();
      hold = null;
      page.on('dialog', d => d.dismiss());
      page.on('pageerror', e => console.log(`  [${shot.id}] page error: ${e.message}`));
      await page.setViewportSize(shot.viewport);
      await openDashboard(page, shot);
    } else {
      await page.setViewportSize(shot.viewport);
    }
    inWizard = session;
    for (const step of shot.steps) {
      const [verb, arg] = Object.entries(step)[0];
      if (!STEPS[verb]) throw new Error(`unknown step "${verb}" (known: ${Object.keys(STEPS).join(', ')})`);
      try { await STEPS[verb](page, arg); } catch (e) {
        throw new Error(`step ${verb}: ${JSON.stringify(arg)}: ${e.message.split('\n')[0]}`);
      }
    }
    await page.evaluate(() => document.fonts.ready);
    await page.waitForTimeout(300);
    // The crop first, so callouts are placed where they will be seen.
    const vp = page.viewportSize();
    let bounds = { x: 0, y: 0, r: vp.width, b: vp.height };
    if (shot.crop) {
      const r = await cropRect(page, shot.crop);
      const P = shot.crop_padding;
      bounds = { x: Math.max(0, r.x - P), y: Math.max(0, r.y - P),
                 r: Math.min(vp.width, r.x + r.width + P), b: Math.min(vp.height, r.y + r.height + P) };
    }
    const { extent, notes } = await drawCallouts(page, shot, bounds);
    for (const n of notes) console.log(`  note ${shot.id}: ${n}`);
    let clip;
    if (shot.crop) {
      let { x, y, r: rr, b: bb } = bounds;
      for (const e of extent) { x = Math.min(x, e.x); y = Math.min(y, e.y); rr = Math.max(rr, e.r); bb = Math.max(bb, e.b); }
      x = Math.max(0, x); y = Math.max(0, y); rr = Math.min(vp.width, rr); bb = Math.min(vp.height, bb);
      clip = { x, y, width: rr - x, height: bb - y };
    }
    const file = path.join(cfg.out, `${shot.id}.png`);
    await page.screenshot({ path: file, clip, animations: 'disabled' });
    await page.evaluate(() => document.getElementById('em-callouts')?.remove());
    fs.writeFileSync(path.join(cfg.out, `${shot.id}.json`), JSON.stringify({
      id: shot.id, title: shot.title, image: `${shot.id}.png`,
      callouts: shot.callouts.map((c, i) => ({ n: c.n ?? i + 1, label: c.label, target: c.target,
        label_drawn: c.show_label !== false && !notes.some(n => n.startsWith(`callout ${c.n ?? i + 1}:`)) })),
    }, null, 2) + '\n');
    written.push(file);
    console.log(`  ok   ${shot.id}  (${((Date.now() - t0) / 1000).toFixed(1)}s)`);
  } catch (e) {
    failures.push(`${shot.id}: ${e.message}`);
    console.log(`  FAIL ${shot.id}: ${e.message}`);
    if (page) await page.screenshot({ path: path.join(cfg.debugDir, `${shot.id}.failed.png`) }).catch(() => {});
    if (wizardShot) wizardBroken = shot.id;
    inWizard = false;
  }
}

if (page) {
  const cmds = await page.evaluate(() => window.__emFakeEcho?.commands || []).catch(() => []);
  if (cmds.length) fs.writeFileSync(path.join(cfg.debugDir, `wizard-commands-${cfg.phase}.txt`), cmds.join('\n\n') + '\n');
}
await browser.close();
fs.writeFileSync(path.join(cfg.debugDir, `result-${cfg.phase}.json`), JSON.stringify({ written, failures }, null, 2));
if (failures.length) {
  console.log(`\n${failures.length} shot problem(s):`);
  for (const f of failures) console.log(`  ${f}`);
  process.exit(1);
}
