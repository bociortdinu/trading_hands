// Reverse-engineering helper for Faza 4: capture the ipax.xtb.com gRPC-Web calls the
// xStation5 web client uses for authoritative CLOSED-trade history (close price / profit /
// close time — which the CoreAPI does not provide). Logs in (reusing the CAS flow), records
// every HTTP request/response to ipax.xtb.com (method, URL/path, key headers, body as base64
// so the gRPC method path + protobuf payloads can be read off), and tries to open the
// account History view to trigger the calls.
//
//   cd browser-auth && node capture-ipax.mjs        # -> ipax-frames.jsonl (mode 0600)
//
// Credentials from ../config/.env (XTB_EMAIL, XTB_PASSWORD, XTB_ACCOUNT_NUMBER). Only ipax
// request/response metadata + bodies are written to the file.
//
// SECURITY: the output is created 0600 (owner-only) and secret HEADER values (authorization,
// cookie, *token*, api-key) are redacted. The protobuf BODIES are kept verbatim (that IS the
// protocol we reverse-engineer) and can still embed an access token (GetClosedPositions field
// 8). Treat ipax-frames.jsonl as a secret: it is gitignored — `shred -u` it after use.

import { chromium } from 'playwright-core';
import { createHash } from 'node:crypto';
import { readFileSync, writeFileSync, appendFileSync, chmodSync } from 'node:fs';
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
const captureSeconds = Number(process.env.CAPTURE_SECONDS || '30');
const OUT = 'ipax-frames.jsonl';

if (!email || !email.includes('@') || !password || !/^\d+$/.test(accountNumber || '')) {
  console.error('FAILED: set XTB_EMAIL, XTB_PASSWORD, XTB_ACCOUNT_NUMBER (config/.env)');
  process.exit(1);
}

const fingerprint = createHash('sha256').update('xStation5/2.94.1 (Linux x86_64)').digest('hex').toUpperCase();
// Owner-only (0600): this file records ipax request/response metadata that can carry bearer
// tokens / cookies. `mode` on writeFileSync only applies when the file is CREATED, so also
// chmod an already-existing (e.g. 0644) file down to 0600 before we write anything to it.
writeFileSync(OUT, '', { mode: 0o600 });
chmodSync(OUT, 0o600);

// Redact secrets from captured headers. We keep header NAMES (the gRPC method + content-types
// are what we need) but replace the VALUES of anything that can authenticate as the user.
const SECRET_HEADER = /^(authorization|cookie|set-cookie|x-.*token.*|.*-auth.*|.*api-?key.*)$/i;
function redactHeaders(headers) {
  const out = {};
  for (const [k, v] of Object.entries(headers || {})) {
    out[k] = SECRET_HEADER.test(k) ? '[REDACTED]' : v;
  }
  return out;
}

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

  // Record ipax.xtb.com HTTP traffic (the gRPC-Web calls).
  const isIpax = (u) => { try { return new URL(u).hostname.endsWith('ipax.xtb.com'); } catch { return false; } };
  page.on('request', (req) => {
    if (!isIpax(req.url())) return;
    let body = '';
    try { const d = req.postDataBuffer(); if (d) body = d.toString('base64'); } catch {}
    appendFileSync(OUT, JSON.stringify({ kind: 'req', method: req.method(), url: req.url(),
      headers: redactHeaders(req.headers()), body }) + '\n');
    console.error(`[ipax req] ${req.method()} ${new URL(req.url()).pathname}`);
  });
  page.on('response', async (resp) => {
    if (!isIpax(resp.url())) return;
    let body = '';
    try { const b = await resp.body(); if (b) body = b.toString('base64'); } catch {}
    appendFileSync(OUT, JSON.stringify({ kind: 'resp', status: resp.status(), url: resp.url(),
      headers: redactHeaders(await resp.allHeaders().catch(() => ({}))), body }) + '\n');
    console.error(`[ipax resp] ${resp.status()} ${new URL(resp.url()).pathname}`);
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

  console.error(`Browser: logged in; capturing ipax traffic for ${captureSeconds}s`);
  await page.waitForTimeout(4000);
  // Try to open an account History / Closed-positions view to trigger ipax history calls.
  for (const label of [/history/i, /closed/i, /transactions/i, /account/i, /reports/i]) {
    try {
      const el = page.getByText(label).first();
      if (await el.isVisible({ timeout: 1500 }).catch(() => false)) { await el.click().catch(() => {}); await page.waitForTimeout(1500); }
    } catch {}
  }
  await page.waitForTimeout(captureSeconds * 1000);
  console.error(`Browser: capture complete -> ${path.resolve(OUT)}`);
} catch (error) {
  console.error(`FAILED: ${error instanceof Error ? error.message : String(error)}`);
  process.exitCode = 1;
} finally {
  if (context) await context.close().catch(() => {});
  await browser.close().catch(() => {});
}
