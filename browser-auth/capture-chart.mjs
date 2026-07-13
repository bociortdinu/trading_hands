// Reverse-engineering helper: capture the xStation5 CoreAPI *chart/candle* command.
//
// Classic xAPI (ws.xtb.com) is discontinued, so candles must come through the same
// CoreAPI trading_hands already speaks. That command is not in our code — this script
// logs into xStation5 (reusing the launcher's CAS flow), lets the in-browser SPA open its
// CoreAPI WebSocket and load a chart, and RECORDS every WS frame so we can read off the
// exact chart request/response shape (the eid or command + payload).
//
//   cd browser-auth && node capture-chart.mjs            # ~40s capture -> chart-frames.jsonl
//   CAPTURE_SECONDS=60 node capture-chart.mjs
//
// Then share chart-frames.jsonl (or just the frames mentioning chart/candle/rate/period).
// Credentials are read the same way launcher.mjs reads them (../config/.env): XTB_EMAIL,
// XTB_PASSWORD, XTB_ACCOUNT_NUMBER. Nothing is logged except frame payloads to the file.

import { chromium } from 'playwright-core';
import { createHash } from 'node:crypto';
import { readFileSync, writeFileSync, appendFileSync } from 'node:fs';
import path from 'node:path';
import process from 'node:process';

const projectRoot = path.resolve(process.cwd(), '..');
const envText = readFileSync(path.join(projectRoot, 'config', '.env'), 'utf8');
for (const line of envText.split(/\r?\n/)) {
  const m = line.match(/^([A-Za-z_][A-Za-z0-9_]*)=(.*)$/);
  if (!m || process.env[m[1]]) continue;
  let v = m[2].trim();
  if ((v.startsWith('"') && v.endsWith('"')) || (v.startsWith("'") && v.endsWith("'"))) v = v.slice(1, -1);
  process.env[m[1]] = v;
}

const email = process.env.XTB_EMAIL;
const password = process.env.XTB_PASSWORD;
const accountNumber = process.env.XTB_ACCOUNT_NUMBER;
const captureSeconds = Number(process.env.CAPTURE_SECONDS || '40');
const OUT = 'chart-frames.jsonl';
const HINTS = /chart|candle|rate|period|ohlc|bar|getChartLast|getChartRange/i;

if (!email || !email.includes('@') || !password || !/^\d+$/.test(accountNumber || '')) {
  console.error('FAILED: set XTB_EMAIL, XTB_PASSWORD, XTB_ACCOUNT_NUMBER (config/.env)');
  process.exit(1);
}

const fingerprint = createHash('sha256').update('xStation5/2.94.1 (Linux x86_64)').digest('hex').toUpperCase();
writeFileSync(OUT, '');
const record = (dir, url, payload) => {
  const line = JSON.stringify({ t: Date.now(), dir, url, payload: String(payload).slice(0, 20000) });
  appendFileSync(OUT, line + '\n');
  if (HINTS.test(String(payload))) console.error(`[${dir}] chart-ish frame (${String(payload).length}b): ${String(payload).slice(0, 240)}`);
};

const browser = await chromium.launch({ headless: true, args: ['--disable-blink-features=AutomationControlled'] });
let context;
try {
  context = await browser.newContext({
    userAgent: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36',
    locale: 'pl-PL', timezoneId: 'Europe/Warsaw',
  });
  await context.addInitScript(({ fingerprint }) => {
    Object.defineProperty(navigator, 'webdriver', { get: () => undefined });
    try { localStorage.setItem('deviceFingerprint', fingerprint); localStorage.setItem('fingerprint', fingerprint); } catch {}
  }, { fingerprint });

  const page = await context.newPage();

  // Capture every WebSocket frame the SPA exchanges (the CoreAPI traffic).
  page.on('websocket', (ws) => {
    console.error('Browser: WS opened ->', ws.url());
    ws.on('framesent', (f) => record('sent', ws.url(), f.payload));
    ws.on('framereceived', (f) => record('recv', ws.url(), f.payload));
  });

  let resolveTgt; const tgtPromise = new Promise((r) => { resolveTgt = r; });
  let sawTickets = false;
  page.on('response', async (response) => {
    try {
      const u = new URL(response.url());
      if (u.hostname !== 'xstation.xtb.com' || !u.pathname.includes('/signon/v2/tickets')) return;
      sawTickets = true;
      const ct = (await response.allHeaders())['content-type'] || '';
      if (!ct.includes('json')) return;
      const body = await response.json();
      const ticket = body.ticket || body.tgt;
      if (body.loginPhase === 'TGT_CREATED' && typeof ticket === 'string') resolveTgt(ticket);
      else if (body.loginPhase === 'TWO_FACTOR_REQUIRED') throw new Error('2FA_REQUIRED');
    } catch {}
  });

  console.error('Browser: opening xStation5 login');
  await page.goto('https://xstation5.xtb.com/', { waitUntil: 'commit', timeout: 30_000 });
  async function submit() {
    const e = page.getByRole('textbox').first();
    await e.waitFor({ state: 'visible', timeout: 30_000 });
    await e.fill(''); await e.pressSequentially(email, { delay: 30 });
    const p = page.getByRole('textbox').nth(1);
    await p.fill(''); await p.pressSequentially(password, { delay: 30 });
    sawTickets = false;
    await p.press('Enter').catch(() => {});
    await page.waitForTimeout(1500);
    if (!sawTickets) {
      const b = page.getByRole('button', { name: 'Login' });
      if (await b.isVisible({ timeout: 2000 }).catch(() => false)) await b.click().catch(() => {});
    }
  }
  let gotTgt = false;
  for (let attempt = 1; attempt <= 5 && !gotTgt; attempt++) {
    console.error(`Browser: submit credentials (attempt ${attempt}/5)`);
    await submit();
    gotTgt = await Promise.race([
      tgtPromise.then(() => true),
      new Promise((r) => setTimeout(() => r(false), 25_000)),
    ]);
    if (!gotTgt && attempt < 5) {
      await page.waitForTimeout(8000 * attempt);
      await page.goto('https://xstation5.xtb.com/', { waitUntil: 'commit', timeout: 30_000 }).catch(() => {});
    }
  }
  if (!gotTgt) throw new Error('login timed out without a ticket');

  // Login done -> the SPA now opens its CoreAPI WS and loads a chart. Let it run so we
  // capture the chart request/response. Try to open a GOLD chart if a search box exists.
  console.error(`Browser: logged in; capturing WS frames for ${captureSeconds}s -> ${OUT}`);
  await page.waitForTimeout(4000);
  try {
    const search = page.getByPlaceholder(/search/i).first();
    if (await search.isVisible({ timeout: 3000 }).catch(() => false)) {
      await search.fill('GOLD'); await page.waitForTimeout(1500);
      await page.keyboard.press('Enter').catch(() => {});
    }
  } catch {}
  await page.waitForTimeout(captureSeconds * 1000);
  console.error(`Browser: capture complete -> ${path.resolve(OUT)}`);
} catch (error) {
  console.error(`FAILED: ${error instanceof Error ? error.message : String(error)}`);
  process.exitCode = 1;
} finally {
  if (context) await context.close().catch(() => {});
  await browser.close().catch(() => {});
}
