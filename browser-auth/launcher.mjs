import { chromium } from 'playwright-core';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
import path from 'node:path';
import process from 'node:process';
import { resolveGoBinary, spawnGoWithTicket } from './go-runner.mjs';

const projectRoot = path.resolve(process.cwd(), '..');
const envText = readFileSync(path.join(projectRoot, 'config', '.env'), 'utf8');
for (const line of envText.split(/\r?\n/)) {
  const match = line.match(/^([A-Za-z_][A-Za-z0-9_]*)=(.*)$/);
  if (!match || process.env[match[1]]) continue;
  let value = match[2].trim();
  if ((value.startsWith('"') && value.endsWith('"')) || (value.startsWith("'") && value.endsWith("'"))) {
    value = value.slice(1, -1);
  }
  process.env[match[1]] = value;
}

const email = process.env.XTB_EMAIL;
const password = process.env.XTB_PASSWORD;
const accountNumber = process.env.XTB_ACCOUNT_NUMBER;

if (!email || !email.includes('@') || !password || !/^\d+$/.test(accountNumber || '')) {
  console.error('FAILED: explicit XTB_EMAIL, XTB_PASSWORD, and numeric XTB_ACCOUNT_NUMBER are required');
  process.exit(1);
}

const fingerprint = createHash('sha256')
  .update('xStation5/2.94.1 (Linux x86_64)')
  .digest('hex')
  .toUpperCase();

// Validate Go BEFORE the browser login: the browser consumes a one-time XTB ticket, so a missing
// or broken Go must fail here — never after we have already spent that ticket.
let goBinary;
try {
  goBinary = resolveGoBinary();
} catch (error) {
  console.error(`FAILED: ${error instanceof Error ? error.message : String(error)}`);
  process.exit(1);
}

const browser = await chromium.launch({
  headless: true,
  args: ['--disable-blink-features=AutomationControlled'],
});

let context;
try {
  context = await browser.newContext({
    userAgent: 'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36',
    locale: 'pl-PL',
    timezoneId: 'Europe/Warsaw',
  });

  await context.addInitScript(({ fingerprint }) => {
    Object.defineProperty(navigator, 'webdriver', { get: () => undefined });
    Object.defineProperty(navigator, 'plugins', { get: () => [1, 2, 3, 4, 5] });
    Object.defineProperty(navigator, 'languages', { get: () => ['pl-PL', 'pl', 'en-US', 'en'] });
    globalThis.chrome = { runtime: {} };
    try {
      localStorage.setItem('deviceFingerprint', fingerprint);
      localStorage.setItem('fingerprint', fingerprint);
    } catch {}
  }, { fingerprint });

  const page = await context.newPage();
  let resolveTgt;
  let resolveTwoFactor;
  const tgtPromise = new Promise((resolve) => { resolveTgt = resolve; });
  const twoFactorPromise = new Promise((resolve) => { resolveTwoFactor = resolve; });

  let sawTicketsRequest = false;
  page.on('response', async (response) => {
    try {
      const responseUrl = new URL(response.url());
      if (responseUrl.hostname !== 'xstation.xtb.com') return;
      if (!responseUrl.pathname.includes('/signon/')) return;

      const contentType = (await response.allHeaders())['content-type'] || '';
      console.error(
        `Browser: signon ${response.request().method()} ${responseUrl.pathname} -> HTTP ${response.status()} (${contentType || 'no-content-type'})`,
      );
      if (!responseUrl.pathname.includes('/signon/v2/tickets')) return;
      sawTicketsRequest = true;
      if (!contentType.includes('json')) return;
      const body = await response.json();
      console.error('Browser: CAS tickets loginPhase =', body.loginPhase);
      const ticket = body.ticket || body.tgt;
      if (body.loginPhase === 'TGT_CREATED' && typeof ticket === 'string' && ticket.startsWith('TGT-')) {
        resolveTgt(ticket);
      } else if (body.loginPhase === 'TWO_FACTOR_REQUIRED') {
        resolveTwoFactor(true);
      }
    } catch {}
  });

  console.log('Browser: opening allowlisted xStation5 login page');
  await page.goto('https://xstation5.xtb.com/', { waitUntil: 'commit', timeout: 30_000 });
  if (new URL(page.url()).hostname !== 'xstation5.xtb.com') {
    throw new Error('unexpected login page hostname');
  }

  // Fill the AngularJS login form and submit. The form is intermittently slow
  // to wire up its click handler, so we prefer pressing Enter (ng-submit) and
  // fall back to clicking the button.
  async function submitCredentials() {
    const emailInput = page.getByRole('textbox').first();
    await emailInput.waitFor({ state: 'visible', timeout: 30_000 });
    await emailInput.fill('');
    await emailInput.pressSequentially(email, { delay: 30 });

    const passwordInput = page.getByRole('textbox').nth(1);
    await passwordInput.fill('');
    await passwordInput.pressSequentially(password, { delay: 30 });

    sawTicketsRequest = false;
    await passwordInput.press('Enter').catch(() => {});
    // If pressing Enter did not kick off the CAS request, click the button.
    await page.waitForTimeout(1_500);
    if (!sawTicketsRequest) {
      const loginButton = page.getByRole('button', { name: 'Login' });
      if (await loginButton.isVisible({ timeout: 2_000 }).catch(() => false)) {
        await loginButton.click().catch(() => {});
      }
    }
  }

  const perAttemptTimeoutMs = 25_000;
  // The first CAS POST from a fresh context is frequently answered with an
  // anti-bot HTML warm-up instead of JSON; a reload + retry usually clears it.
  // Sustained WAF rate-limiting (many logins in a short window) needs a longer
  // human cool-down that retries cannot shortcut.
  const maxAttempts = 5;
  let result = { type: 'timeout' };
  for (let attempt = 1; attempt <= maxAttempts; attempt++) {
    console.log(`Browser: submitting credentials to xStation5 (attempt ${attempt}/${maxAttempts})`);
    await submitCredentials();
    result = await Promise.race([
      tgtPromise.then((tgt) => ({ type: 'tgt', tgt })),
      twoFactorPromise.then(() => ({ type: '2fa' })),
      new Promise((resolve) => setTimeout(() => resolve({ type: 'timeout' }), perAttemptTimeoutMs)),
    ]);
    if (result.type !== 'timeout') break;
    if (attempt < maxAttempts) {
      const backoffMs = 8_000 * attempt;
      console.error(`Browser: no ticket yet (sawTicketsRequest=${sawTicketsRequest}); backing off ${backoffMs}ms then retrying`);
      await page.waitForTimeout(backoffMs);
      await page.goto('https://xstation5.xtb.com/', { waitUntil: 'commit', timeout: 30_000 }).catch(() => {});
    }
  }

  if (result.type === '2fa') {
    throw new Error('2FA_REQUIRED');
  }
  if (result.type !== 'tgt') {
    try {
      const fs = await import('node:fs');
      await page.screenshot({ path: 'diag-login.png', fullPage: true });
      fs.writeFileSync('diag-login.html', await page.content());
      console.error('Browser: URL at timeout =', page.url());
      console.error('Browser: saved diag-login.png and diag-login.html');
    } catch (diagError) {
      console.error('Browser: diagnostics dump failed:', diagError.message);
    }
    throw new Error('browser authentication timed out without a ticket');
  }

  console.log('Browser: ticket captured in memory; handing off to Go probe');
  await context.close();
  context = undefined;
  await browser.close();

  const probeOnly = process.argv.includes('--probe');
  const goArgs = probeOnly ? ['run', './cmd/xtbprobe'] : ['run', '.'];
  const databaseHost = !process.env.PSQL_HOST || process.env.PSQL_HOST === 'db' ? '127.0.0.1' : process.env.PSQL_HOST;
  const databasePort = databaseHost === '127.0.0.1' && process.env.PSQL_PORT === '5432' ? '5433' : (process.env.PSQL_PORT || '5433');
  console.log(probeOnly ? 'Go: starting read-only authentication probe' : 'Go: starting consolidated trading_hands service');
  const exitCode = await spawnGoWithTicket({
    goBinary,
    args: goArgs,
    cwd: projectRoot,
    ticket: result.tgt,
    env: {
      PATH: process.env.PATH || '/usr/local/bin:/usr/bin:/bin',
      HOME: process.env.HOME || '/tmp/trader-test-home',
      GOPATH: process.env.GOPATH || '/tmp/trader-test-gopath',
      GOCACHE: process.env.GOCACHE || '/tmp/trader-test-gocache',
      GOTOOLCHAIN: 'local',
      XTB_TGT_FD: '3',
      XTB_ACCOUNT_NUMBER: accountNumber,
      XSTATION_WEBSOCKET_URL: 'wss://api5demoa.x-station.eu/v1/xstation',
      TRADING_ENABLED: process.env.TRADING_ENABLED || 'false',
      TRADING_VOLUME: process.env.TRADING_VOLUME || process.env.VOLUME_TO_BUY_SELL || '0.01',
      HTTP_ADDRESS: process.env.HTTP_ADDRESS || '127.0.0.1:4000',
      PSQL_HOST: databaseHost,
      PSQL_PORT: databasePort,
      PSQL_USER: process.env.PSQL_USER,
      PSQL_PASSWORD: process.env.PSQL_PASSWORD,
      PSQL_DATABASE: process.env.PSQL_DATABASE,
      PSQL_SSLMODE: process.env.PSQL_SSLMODE || 'disable',
      DB_CONNECTION_MAX_ATTEMPTS: process.env.DB_CONNECTION_MAX_ATTEMPTS || '10',
      DB_CONNECTION_NEXT_TRY_TIME_SEC: process.env.DB_CONNECTION_NEXT_TRY_TIME_SEC || '2',
    },
  });
  process.exitCode = exitCode;
} catch (error) {
  const message = error instanceof Error ? error.message : String(error);
  console.error(`FAILED: ${message}`);
  process.exitCode = 1;
} finally {
  if (context) await context.close().catch(() => {});
  await browser.close().catch(() => {});
}
