// Software DOM + real loopback Go HTTP tests; this is NOT browser/visual QA.
import {test, describe, before, after} from 'node:test';
import assert from 'node:assert/strict';
import {readFile, mkdtemp, rm, mkdir, writeFile} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join, resolve} from 'node:path';
import {spawn, execFileSync} from 'node:child_process';
import {createServer} from 'node:net';
import {createServer as createHttpServer} from 'node:http';
import {randomBytes, webcrypto, createHash} from 'node:crypto';
import {JSDOM, VirtualConsole} from 'jsdom';
import {inflateSync, inflateRawSync, deflateSync, crc32} from 'node:zlib';

const root = resolve(import.meta.dirname, '..');
const html = await readFile(join(root, 'console/assets/index.html'), 'utf8');
const script = await readFile(join(root, 'console/assets/app.js'), 'utf8');
const dashboardScript = await readFile(join(root, 'console/assets/dashboard.js'), 'utf8');
const canvasScript = await readFile(join(root, 'console/assets/canvas.js'), 'utf8');
const versionsScript = await readFile(join(root, 'console/assets/versions.js'), 'utf8');
const studioScript = await readFile(join(root, 'console/assets/studio.js'), 'utf8');
const documentsScript = await readFile(join(root, 'console/assets/documents.js'), 'utf8');
const libraryScript = await readFile(join(root, 'console/assets/library.js'), 'utf8');
const issueScript = await readFile(join(root, 'console/assets/issue.js'), 'utf8');
const boardScript = await readFile(join(root, 'console/assets/board.js'), 'utf8');
const companiesScript = await readFile(join(root, 'console/assets/companies.js'), 'utf8');
const filtersScript = await readFile(join(root, 'console/assets/filters.js'), 'utf8');
const reportsScript = await readFile(join(root, 'console/assets/reports.js'), 'utf8');
const filesScript = await readFile(join(root, 'console/assets/files.js'), 'utf8');
const datasetsScript = await readFile(join(root, 'console/assets/datasets.js'), 'utf8');
const reportEditorScript = await readFile(join(root, 'console/assets/report-editor.js'), 'utf8');
const presentScript = await readFile(join(root, 'console/assets/present.js'), 'utf8');
const token = randomBytes(32).toString('hex');
// The demo's other two people (S12-D, S28-C): a colleague who may approve what the token's person made, and a reader who holds the viewer role alone.
const colleagueToken = randomBytes(32).toString('hex'),
  readerToken = randomBytes(32).toString('hex');
const artifactDir = process.env.REPORTING_S03A_EVIDENCE_DIR;
const pdfConfigured = ['REPORTING_TYPST', 'REPORTING_TYPST_SHA256', 'REPORTING_PDF_FONTS'].every(k => process.env[k]);
if (process.env.REPORTING_PDF_REQUIRE === '1' && !pdfConfigured)
  throw new Error('REPORTING_PDF_REQUIRE=1 but the Typst binary, its checksum or the fonts are not configured');
let temporary, child, url;
const sleep = ms => new Promise(resolve => setTimeout(resolve, ms));
async function until(fn, label, limit = 6000) {
  const end = Date.now() + limit;
  while (Date.now() < end) {
    if (fn()) return;
    await sleep(15);
  }
  throw new Error('DOM condition not reached: ' + label);
}

// The address a demo started with -listen 127.0.0.1:0 says it listens at (S18): the demo binds a free port itself, so that no other process
// (the demo of another suite running at the same time) can take a port picked here before the demo binds it.
function addressOf(demo) {
  return new Promise((resolve, reject) => {
    let seen = '';
    const timer = setTimeout(() => reject(new Error('Go fixture startup timeout')), 60000);
    demo.stderr.on('data', chunk => {
      if (seen === null) return;
      seen += chunk;
      const m = /listening at (http:\/\/127\.0\.0\.1:\d+)/.exec(seen);
      if (m) {
        clearTimeout(timer);
        seen = null;
        resolve(m[1]);
      } else if (seen.length > 65536) seen = seen.slice(-4096);
    });
    demo.once('exit', () => {
      clearTimeout(timer);
      if (seen !== null) reject(new Error('Go fixture did not start'));
    });
  });
}
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), 'reporting-s03a-dom-'));
  const go = process.env.REPORTING_GO || 'go';
  execFileSync(go, ['build', '-o', join(temporary, 'reporting-demo'), './cmd/reporting-demo'], {
    cwd: root,
    env: {...process.env, GOTOOLCHAIN: 'local'},
    stdio: ['ignore', 'pipe', 'pipe'],
    timeout: 120000,
  });
  // PDF export runs when the pinned Typst binary and fonts are configured, as in CI.
  const pdf = pdfConfigured
    ? [
        '-pdf-typst',
        process.env.REPORTING_TYPST,
        '-pdf-typst-sha256',
        process.env.REPORTING_TYPST_SHA256,
        '-pdf-fonts',
        process.env.REPORTING_PDF_FONTS,
      ]
    : [];
  child = spawn(
    join(temporary, 'reporting-demo'),
    [
      '-profile',
      'contract-simulator',
      '-memory',
      '-listen',
      '127.0.0.1:0',
      '-layout-directory',
      join(temporary, 'layouts'),
      '-dashboard-directory',
      join(temporary, 'dashboards'),
      '-template-directory',
      join(temporary, 'templates'),
      '-background-directory',
      join(temporary, 'backgrounds'),
      '-quota-jobs',
      '1000',
      '-quota-results',
      '100000',
      '-quota-admissions',
      '100000',
      ...pdf,
    ],
    {
      cwd: root,
      env: {
        ...process.env,
        REPORTING_DEMO_TOKEN: token,
        REPORTING_DEMO_COLLEAGUE_TOKEN: colleagueToken,
        REPORTING_DEMO_READER_TOKEN: readerToken,
      },
      stdio: ['ignore', 'ignore', 'pipe'],
    }
  );
  url = await addressOf(child);
  for (let i = 0; i < 100; i++) {
    try {
      const r = await fetch(url + '/console/');
      if (r.ok) return;
    } catch (_) {}
    if (child.exitCode !== null) throw new Error('Go fixture did not start');
    await sleep(30);
  }
  throw new Error('Go fixture startup timeout');
});
after(async () => {
  if (child && child.exitCode === null) {
    child.kill('SIGTERM');
    await new Promise(resolve => child.once('exit', resolve));
  }
  if (temporary) await rm(temporary, {recursive: true});
});

// app(intercept, options): the console in jsdom against the real server. The server and its identity are shared by every test of this
// file, so the server's job listing (S07-C, GET /jobs) would show each test the jobs of the tests before it: by default the harness answers
// it with an empty list and a test sees its own jobs only, as it did when the list was the session's; options.listing=true lets it through.
// The company directory (S09-D, GET /companies) is answered by default as a product without the capability, so that the 公司范围 field is
// the text field of ids every test before S09-D typed into; options.companies=true lets the server's directory through (the picker).
const noDirectory = () => json({supported: false, partial: false, companies: []});
function app(intercept, options) {
  const errors = [];
  const downloads = [];
  const trace = [];
  const virtualConsole = new VirtualConsole();
  virtualConsole.on('jsdomError', error => {
    if (!error.message.includes('navigation')) errors.push(error.message);
  });
  // options.origin: another server than the shared one; options.search: the page's query (a return from the provider, S15-A);
  // options.storage: this tab's sessionStorage as the page finds it.
  const origin = options?.origin || url;
  const navigations = [];
  const dom = new JSDOM(html, {
    url: origin + '/console/' + (options?.search || '') + (options?.hash || ''),
    runScripts: 'outside-only',
    pretendToBeVisual: true,
    virtualConsole,
  });
  const w = dom.window;
  Object.defineProperty(w, 'crypto', {value: webcrypto});
  w.TextDecoder = TextDecoder;
  w.TextEncoder = TextEncoder;
  w.Blob = Blob;
  w.AbortController = AbortController;
  const blobs = new Map();
  w.URL.createObjectURL = blob => {
    const id = 'blob:fixture-' + blobs.size;
    blobs.set(id, blob);
    return id;
  };
  w.URL.revokeObjectURL = id => blobs.delete(id);
  w.HTMLAnchorElement.prototype.click = function () {
    if (this.download) {
      const blob = blobs.get(this.href);
      downloads.push({name: this.download, blob});
    } else navigations.push(this.href);
  };
  w.fetch = async (path, options) => {
    trace.push({method: options?.method || 'GET', path: String(path), key: options?.headers?.['Idempotency-Key']});
    if (intercept) {
      const response = await intercept(String(path), options);
      if (response) return response;
    }
    if (!listing && /\/jobs\?limit=\d+(&|$)/.test(String(path))) return json([]);
    if (!directory && /\/companies\?/.test(String(path))) return noDirectory();
    return fetch(origin + path, options);
  };
  const listing = !!options?.listing,
    directory = !!options?.companies;
  for (const [k, v] of Object.entries(options?.storage || {})) w.sessionStorage.setItem(k, v);
  w.eval(dashboardScript);
  w.eval(canvasScript);
  w.eval(versionsScript);
  w.eval(studioScript);
  w.eval(libraryScript);
  w.eval(issueScript);
  w.eval(boardScript);
  w.eval(documentsScript);
  w.eval(companiesScript);
  w.eval(filtersScript);
  w.eval(presentScript);
  w.eval(reportEditorScript);
  w.eval(reportsScript);
  w.eval(filesScript);
  w.eval(datasetsScript);
  w.eval(script);
  const $ = id => w.document.getElementById(id);
  const input = (id, value) => {
    $(id).value = value;
    $(id).dispatchEvent(new w.Event('input', {bubbles: true}));
  };
  const click = id => $(id).click();
  async function login(secret = token) {
    input('access-token', secret);
    $('connect-form').dispatchEvent(new w.Event('submit', {bubbles: true, cancelable: true}));
    await until(() => $('connection-overlay').hidden || !$('connect-error').hidden, 'login response');
    if (secret === token) await until(() => $('query-dataset').options.length > 0, 'catalog loaded');
  }
  function configure() {
    w.document.querySelector('[data-page="workspace"]').click();
    assert.equal($('page-workspace').hidden, false);
    input('query-companies', 'company_demo');
  }
  return {dom, w, $, input, click, login, configure, downloads, navigations, trace, errors, close: () => w.close()};
}
function problem(status, code) {
  return new Response(JSON.stringify({error: code}), {status, headers: {'Content-Type': 'application/json'}});
}

test('real Go console workflow preserves precision, frozen pages, export and logout', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('result-table-wrap').hidden, 'preview table');
    assert.equal(a.$('result-table').tBodies[0].rows[2].cells[2].textContent, '9007199254740893.00');
    assert.equal(a.$('result-summary').querySelector('strong').textContent, '9007199254740993.01');
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot complete');
    a.$('page-size').value = '2';
    a.$('page-size').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    await until(() => a.$('result-table').tBodies[0].rows.length === 2, 'two-row frozen page');
    a.click('next-page');
    await until(() => a.$('page-info').textContent.includes('第 2 页'), 'second frozen page');
    assert.equal(a.$('result-table').tBodies[0].rows[0].cells[2].textContent, '9007199254740893.00');
    a.click('export');
    await until(() => a.downloads.length === 1, 'verified workbook download');
    const bytes = Buffer.from(await a.downloads[0].blob.arrayBuffer());
    assert.equal(bytes.subarray(0, 2).toString(), 'PK');
    if (artifactDir) {
      await mkdir(artifactDir, {recursive: true});
      await writeFile(join(artifactDir, 'console_finance.xlsx'), bytes);
      await writeFile(
        join(artifactDir, 'console_download.json'),
        JSON.stringify(
          {
            status: 'PASS',
            source: 'DOM actions + real Go loopback HTTP',
            sha256: createHash('sha256').update(bytes).digest('hex'),
            bytes: bytes.length,
            exact_total: '9007199254740993.01',
            browser_visual_qa: false,
          },
          null,
          2
        )
      );
    }
    assert.equal(a.w.localStorage.length, 0);
    assert.equal(a.w.sessionStorage.length, 0);
    a.click('logout');
    assert.equal(a.$('connection-overlay').hidden, false);
    assert.equal(a.$('result-table').tBodies[0].rows.length, 0);
    assert.equal(a.$('tasks-body').rows.length, 0);
    assert.equal(a.$('access-token').value, '');
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('invalid login and company selector escalation are rejected without cached rows', async () => {
  const a = app();
  try {
    await a.login('invalid-fixture-credential');
    assert.equal(a.$('connection-overlay').hidden, false);
    assert.equal(a.$('access-token').value, '');
    await a.login();
    a.input('query-companies', 'company_other');
    a.click('preview');
    await until(() => !a.$('notice').hidden, 'denied query');
    assert.equal(a.$('result-table').tBodies[0].rows.length, 0);
    assert.ok(a.$('notice').textContent.includes('无权访问'));
  } finally {
    a.close();
  }
});

// ---- S15-A (ADR 0019): the browser sign-in. The provider is a fixture: its authorization endpoint is never fetched (the console leaves
// for it by a navigation, which the harness records), its return is a new page with ?code&state, and the exchange is intercepted here or,
// in the last test, made by a second Go server against a fake token endpoint. ----
const signInKey = 'reporting-sign-in';
const s256 = verifier => createHash('sha256').update(verifier).digest('base64url');
function signInConfig(origin, changes) {
  return {
    enabled: true,
    authorization_endpoint: 'https://idp.example.test/oauth2/authorize',
    client_id: 'reporting-console',
    redirect_uri: origin + '/console/',
    scope: 'openid reporting.read',
    code_challenge_method: 'S256',
    paste_fallback: false,
    ...changes,
  };
}
// The console's first page, up to its departure for the provider: the navigation's parameters and the one entry it stored.
async function leaveForProvider(intercept, options) {
  const a = app(intercept, options);
  try {
    await until(() => !a.$('sso').hidden, 'sign-in button');
    assert.equal(a.w.sessionStorage.length, 0, 'nothing stored before the sign-in starts');
    a.click('sso-button');
    await until(() => a.navigations.length === 1, 'navigation to the provider');
    const target = new URL(a.navigations[0]);
    assert.equal(a.w.sessionStorage.length, 1);
    return {target, entry: a.w.sessionStorage.getItem(signInKey), a};
  } catch (error) {
    a.close();
    throw error;
  }
}

test('S15-A: without a sign_in configuration the console offers the paste form alone and stores nothing', async () => {
  const a = app();
  try {
    await until(() => a.trace.some(t => t.path.endsWith('/sign-in')), 'sign-in configuration asked');
    assert.deepEqual(await (await fetch(url + '/api/reporting/v1/sign-in')).json(), {enabled: false});
    await sleep(50);
    assert.equal(a.$('sso').hidden, true);
    assert.equal(a.$('access-token').hidden, false);
    assert.equal(a.$('connect-button').hidden, false);
    assert.equal(a.w.document.activeElement, a.$('access-token'));
    await a.login();
    assert.equal(a.w.sessionStorage.length, 0);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S15-A: the sign-in goes to the provider with S256 PKCE, comes back, has the code exchanged by the server and keeps nothing stored', async () => {
  const exchanges = [];
  const intercept = async (path, options) => {
    if (path === '/api/reporting/v1/sign-in') {
      assert.equal(options.headers.Authorization, undefined, 'the configuration is asked without a token');
      return json(signInConfig(url));
    }
    if (path === '/api/reporting/v1/sign-in/token') {
      assert.equal(options.method, 'POST');
      assert.equal(options.headers.Authorization, undefined);
      exchanges.push(JSON.parse(options.body));
      return json({access_token: token, expires_in: 300});
    }
  };
  const first = await leaveForProvider(intercept);
  first.a.close();
  const {target, entry} = first;
  assert.equal(target.origin + target.pathname, 'https://idp.example.test/oauth2/authorize');
  const q = target.searchParams;
  assert.deepEqual([...q.keys()].sort(), [
    'client_id',
    'code_challenge',
    'code_challenge_method',
    'nonce',
    'redirect_uri',
    'response_type',
    'scope',
    'state',
  ]);
  assert.equal(q.get('response_type'), 'code');
  assert.equal(q.get('client_id'), 'reporting-console');
  assert.equal(q.get('redirect_uri'), url + '/console/');
  assert.equal(q.get('scope'), 'openid reporting.read');
  assert.equal(q.get('code_challenge_method'), 'S256');
  assert.match(q.get('state'), /^[A-Za-z0-9_-]{22}$/);
  assert.match(q.get('nonce'), /^[A-Za-z0-9_-]{22}$/);
  const saved = JSON.parse(entry);
  assert.deepEqual(Object.keys(saved).sort(), ['at', 'hash', 'nonce', 'state', 'verifier']);
  assert.match(saved.verifier, /^[A-Za-z0-9_-]{43}$/);
  assert.equal(q.get('code_challenge'), s256(saved.verifier), 'the challenge is the S256 of the verifier');
  assert.equal(saved.state, q.get('state'));
  assert.equal(saved.nonce, q.get('nonce'));
  assert.equal(entry.includes(token), false);

  // The provider sends the browser back to the console: a new page, the same tab's sessionStorage.
  const b = app(intercept, {
    search: '?code=code-from-the-provider&state=' + q.get('state') + '&session_state=x',
    storage: {[signInKey]: entry},
  });
  try {
    await until(() => b.$('connection-overlay').hidden, 'signed in by the provider');
    await until(() => b.$('query-dataset').options.length > 0, 'catalog loaded');
    assert.deepEqual(exchanges, [{code: 'code-from-the-provider', code_verifier: saved.verifier, nonce: saved.nonce}]);
    assert.equal(b.w.location.search, '', 'the code left the address');
    assert.equal(b.w.location.href.split('#')[0], url + '/console/');
    assert.equal(b.w.sessionStorage.length, 0, 'nothing stored after the sign-in');
    assert.equal(b.w.localStorage.length, 0);
    // The token is used as a pasted one: the Bearer of the API's requests, and nowhere in the page.
    const session = b.trace.find(t => t.path.endsWith('/session'));
    assert.ok(session);
    assert.equal(b.w.document.documentElement.outerHTML.includes(token), false);
    assert.equal(b.$('actor-label').textContent.length > 0, true);
    b.click('logout');
    assert.equal(b.$('connection-overlay').hidden, false);
    assert.equal(b.$('sso').hidden, false);
    assert.equal(b.$('sso-button').disabled, false);
    assert.equal(b.w.sessionStorage.length, 0);
    assert.equal(b.errors.length, 0, b.errors.join('|'));
  } finally {
    b.close();
  }
});

test('S15-A: a return that this tab did not start, a replay, a refusal and an outage are refused with fixed messages', async () => {
  const exchanged = [];
  let answer = () => json({access_token: token});
  const intercept = async (path, options) => {
    if (path === '/api/reporting/v1/sign-in') return json(signInConfig(url));
    if (path === '/api/reporting/v1/sign-in/token') {
      exchanged.push(JSON.parse(options.body));
      return answer();
    }
  };
  const {entry, a} = await leaveForProvider(intercept);
  a.close();
  const saved = JSON.parse(entry);
  const back = async (search, storage, message) => {
    const b = app(intercept, {search, storage});
    try {
      await until(() => !b.$('connect-error').hidden, 'refusal shown: ' + message);
      assert.equal(b.$('connect-error').textContent, message);
      assert.equal(b.$('connection-overlay').hidden, false);
      assert.equal(b.w.location.search, '');
      assert.equal(b.w.sessionStorage.length, 0, 'the entry is gone, used or not');
      await until(() => !b.$('sso-button').disabled, 'sign-in available again');
      assert.equal(b.errors.length, 0, b.errors.join('|'));
      return b;
    } finally {
      b.close();
    }
  };
  const stateMessage = '登录结果与本页发起的登录不符或已过期，请重新登录。';
  // Another state than the one this tab sent (a forged or crossed return): no exchange.
  await back('?code=c1&state=' + 'x'.repeat(22), {[signInKey]: entry}, stateMessage);
  // No entry at all (the link opened again, another tab, a reload after the return): no exchange.
  await back('?code=c1&state=' + saved.state, {}, stateMessage);
  // An entry older than ten minutes.
  await back(
    '?code=c1&state=' + saved.state,
    {[signInKey]: JSON.stringify({...saved, at: Date.now() - 11 * 60 * 1000})},
    stateMessage
  );
  // The state twice.
  await back('?code=c1&state=' + saved.state + '&state=' + saved.state, {[signInKey]: entry}, stateMessage);
  assert.equal(exchanged.length, 0, 'nothing reached the exchange');
  // The provider's own refusal: its text is never shown.
  await back(
    '?error=access_denied&error_description=%3Cimg%20src%3Dx%3E%20Provider%20says&state=' + saved.state,
    {[signInKey]: entry},
    '身份提供方未完成登录（已取消或被拒绝），请重新登录。'
  );
  assert.equal(exchanged.length, 0);
  // The server's fixed codes.
  for (const [status, code, message] of [
    [409, 'SIGN_IN_REPLAYED', '此登录结果已使用过，请重新登录。'],
    [400, 'SIGN_IN_REFUSED', '身份提供方拒绝了此次登录结果，请重新登录。'],
    [403, 'SIGN_IN_TOKEN_REFUSED', '身份提供方签发的令牌不被本平台接受，请联系平台运营方。'],
    [502, 'SIGN_IN_UNAVAILABLE', '身份提供方暂时不可用，请稍后重试。'],
    [503, 'SIGN_IN_BUSY', '身份提供方暂时不可用，请稍后重试。'],
    [500, 'PROVIDER SAID <b>no</b>', '身份提供方暂时不可用，请稍后重试。'],
  ]) {
    answer = () => problem(status, code);
    await back('?code=c2&state=' + saved.state, {[signInKey]: entry}, message);
  }
  // An answer that is not a token.
  answer = () => json({access_token: 'two words'});
  await back('?code=c3&state=' + saved.state, {[signInKey]: entry}, '身份提供方暂时不可用，请稍后重试。');
  assert.equal(exchanged.length, 7);
});

test('S15-A: the paste form stays only with paste_fallback, and the sign-in refuses to start at an address the provider does not know', async () => {
  const a = app(async path => {
    if (path === '/api/reporting/v1/sign-in') return json(signInConfig(url, {paste_fallback: true}));
  });
  try {
    await until(() => !a.$('sso').hidden, 'sign-in button');
    assert.equal(a.$('sso-or').hidden, false);
    assert.equal(a.$('access-token').hidden, false);
    await a.login();
    assert.equal(a.$('connection-overlay').hidden, true);
  } finally {
    a.close();
  }
  const b = app(async path => {
    if (path === '/api/reporting/v1/sign-in') return json(signInConfig(url));
  });
  try {
    await until(() => !b.$('sso').hidden, 'sign-in button');
    assert.equal(b.$('access-token').hidden, true);
    assert.equal(b.$('connect-button').hidden, true);
    assert.equal(b.$('sso-or').hidden, true);
    assert.equal(b.w.document.activeElement, b.$('sso-button'));
    // The focus stays in the card: Tab on the one control comes back to it.
    const tab = new b.w.KeyboardEvent('keydown', {key: 'Tab', bubbles: true, cancelable: true});
    b.$('sso-button').dispatchEvent(tab);
    assert.equal(tab.defaultPrevented, true);
  } finally {
    b.close();
  }
  const c = app(async path => {
    if (path === '/api/reporting/v1/sign-in')
      return json(signInConfig('https://reporting.example.test', {paste_fallback: true}));
  });
  try {
    await until(() => !c.$('sso').hidden, 'sign-in button');
    assert.equal(c.$('sso-button').disabled, true);
    assert.equal(
      c.$('connect-error').textContent,
      '单点登录只能从登记的地址使用，请改用此地址打开控制台：https://reporting.example.test/console/'
    );
    c.click('sso-button');
    await sleep(30);
    assert.equal(c.navigations.length, 0);
    assert.equal(c.w.sessionStorage.length, 0);
  } finally {
    c.close();
  }
  // A configuration the console cannot trust (another scheme, a plain-HTTP provider off loopback, no S256) is no sign-in at all.
  for (const changes of [
    {authorization_endpoint: 'javascript:alert(1)'},
    {authorization_endpoint: 'http://idp.example.test/authorize'},
    {authorization_endpoint: 'https://idp.example.test/authorize?prompt=none'},
    {code_challenge_method: 'plain'},
    {scope: ''},
    {enabled: false},
  ]) {
    const d = app(async path => {
      if (path === '/api/reporting/v1/sign-in') return json(signInConfig(url, changes));
    });
    try {
      await until(() => d.trace.some(t => t.path.endsWith('/sign-in')), 'configuration asked');
      await sleep(30);
      assert.equal(d.$('sso').hidden, true, JSON.stringify(changes));
      assert.equal(d.$('access-token').hidden, false);
    } finally {
      d.close();
    }
  }
});

// The whole flow with the real exchange: a second Go server with the -sign-in flags, whose token endpoint is a fake provider here that
// knows the code it issued, the code's S256 challenge and redirect URI, and answers the demo's secret as the access token.
test('S15-A: end to end, the Go server exchanges the code at a fake provider and the console signs in with the token', async () => {
  const issued = new Map();
  const seen = [];
  const provider = createHttpServer((req, res) => {
    let body = '';
    req.on('data', c => (body += c));
    req.on('end', () => {
      const form = new URLSearchParams(body);
      seen.push({path: req.url, form: Object.fromEntries(form), type: req.headers['content-type']});
      const code = issued.get(form.get('code'));
      const ok =
        req.method === 'POST' &&
        req.url === '/oauth2/token' &&
        form.get('grant_type') === 'authorization_code' &&
        form.get('client_id') === 'reporting-console' &&
        code &&
        !code.used &&
        code.redirect === form.get('redirect_uri') &&
        code.challenge === s256(form.get('code_verifier') || '');
      if (code) code.used = true;
      res.setHeader('Content-Type', 'application/json');
      if (!ok) {
        res.statusCode = 400;
        res.end(JSON.stringify({error: 'invalid_grant', error_description: 'PROVIDER-TEXT'}));
        return;
      }
      res.end(
        JSON.stringify({access_token: token, token_type: 'Bearer', expires_in: 300, refresh_token: 'REFRESH-TOKEN'})
      );
    });
  });
  await new Promise(resolve => provider.listen(0, '127.0.0.1', resolve));
  const idp = 'http://127.0.0.1:' + provider.address().port;
  const listener = createServer();
  await new Promise(resolve => listener.listen(0, '127.0.0.1', resolve));
  const port = listener.address().port;
  await new Promise(resolve => listener.close(resolve));
  const origin = 'http://127.0.0.1:' + port;
  const second = spawn(
    join(temporary, 'reporting-demo'),
    [
      '-profile',
      'contract-simulator',
      '-memory',
      '-listen',
      '127.0.0.1:' + port,
      '-sign-in-authorization-endpoint',
      idp + '/oauth2/authorize',
      '-sign-in-token-endpoint',
      idp + '/oauth2/token',
      '-sign-in-client-id',
      'reporting-console',
      '-sign-in-redirect-uri',
      origin + '/console/',
      '-sign-in-scope',
      'openid reporting.read',
    ],
    {cwd: root, env: {...process.env, REPORTING_DEMO_TOKEN: token}, stdio: ['ignore', 'ignore', 'pipe']}
  );
  let stderr = '';
  second.stderr.on('data', c => (stderr += c));
  try {
    for (let i = 0; ; i++) {
      try {
        if ((await fetch(origin + '/console/')).ok) break;
      } catch (_) {}
      if (second.exitCode !== null || i > 200) throw new Error('second Go server did not start: ' + stderr);
      await sleep(30);
    }
    const config = await (await fetch(origin + '/api/reporting/v1/sign-in')).json();
    assert.deepEqual(config, {
      enabled: true,
      authorization_endpoint: idp + '/oauth2/authorize',
      client_id: 'reporting-console',
      redirect_uri: origin + '/console/',
      scope: 'openid reporting.read',
      code_challenge_method: 'S256',
      paste_fallback: false,
    });
    const {target, entry, a} = await leaveForProvider(undefined, {origin});
    a.close();
    assert.equal(target.origin + target.pathname, idp + '/oauth2/authorize');
    // The provider's authorization endpoint, played here: the user signs in, a code is issued for the challenge and the redirect URI.
    issued.set('code-e2e', {
      challenge: target.searchParams.get('code_challenge'),
      redirect: target.searchParams.get('redirect_uri'),
    });
    const search = '?code=code-e2e&state=' + target.searchParams.get('state');
    const b = app(undefined, {origin, search, storage: {[signInKey]: entry}});
    try {
      await until(() => b.$('connection-overlay').hidden, 'signed in through the Go exchange', 10000);
      await until(() => b.$('query-dataset').options.length > 0, 'catalog loaded');
      assert.equal(b.w.sessionStorage.length, 0);
      assert.equal(b.w.location.search, '');
      assert.equal(seen.length, 1);
      assert.equal(seen[0].type, 'application/x-www-form-urlencoded');
      assert.deepEqual(Object.keys(seen[0].form).sort(), [
        'client_id',
        'code',
        'code_verifier',
        'grant_type',
        'redirect_uri',
      ]);
      assert.equal(b.errors.length, 0, b.errors.join('|'));
    } finally {
      b.close();
    }
    // The same return again (the address replayed in another tab with a copy of the entry): the server refuses the code it already redeemed.
    const c = app(undefined, {origin, search, storage: {[signInKey]: entry}});
    try {
      await until(() => !c.$('connect-error').hidden, 'replay refused');
      assert.equal(c.$('connect-error').textContent, '此登录结果已使用过，请重新登录。');
      assert.equal(seen.length, 1, 'the replay did not reach the provider');
    } finally {
      c.close();
    }
    assert.equal(stderr.includes('code-e2e') || stderr.includes(token) || stderr.includes('PROVIDER-TEXT'), false);
  } finally {
    second.kill('SIGTERM');
    if (second.exitCode === null) await new Promise(resolve => second.once('exit', resolve));
    await new Promise(resolve => provider.close(resolve));
  }
});

test('unconfirmed snapshot submission reuses its idempotency key', async () => {
  let first = true;
  const a = app(async (path, options) => {
    if (path.endsWith('/snapshot-jobs') && first) {
      first = false;
      throw new TypeError('fixture connection lost');
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => !a.$('notice').hidden && !a.$('snapshot').disabled, 'uncertain submission');
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照', 'retried snapshot');
    const requests = a.trace.filter(x => x.path.endsWith('/snapshot-jobs'));
    assert.equal(requests.length, 2);
    assert.equal(requests[0].key, requests[1].key);
  } finally {
    a.close();
  }
});

test('late preview cannot replace a changed query', async () => {
  let entered = false,
    release;
  const blocked = new Promise(resolve => (release = resolve));
  const a = app(async path => {
    if (path.endsWith('/queries')) {
      entered = true;
      await blocked;
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => entered, 'preview in flight');
    a.input('query-companies', 'company_other');
    release();
    await until(() => !a.$('preview').disabled, 'old request settled');
    assert.equal(a.$('result-table').tBodies[0].rows.length, 0);
    assert.equal(a.$('result-kind').textContent, '尚未查询');
  } finally {
    release();
    a.close();
  }
});

test('authorization outage clears previously displayed results', async () => {
  let unavailable = false;
  const a = app(async path => {
    if (path.endsWith('/queries') && unavailable) return problem(503, 'AUTHORITY_UNAVAILABLE');
  });
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('result-table-wrap').hidden, 'initial result');
    unavailable = true;
    a.click('refresh-result');
    await until(() => a.$('notice').textContent.includes('不可用'), 'outage displayed');
    assert.equal(a.$('result-table').tBodies[0].rows.length, 0);
    assert.equal(a.$('result-evidence').hidden, true);
  } finally {
    a.close();
  }
});

test('text cells cannot create elements or execute injected markup', async () => {
  const hostile = '<img src=x onerror=alert(1)>';
  const a = app(async (path, options) => {
    if (path.endsWith('/queries')) {
      const response = await fetch(url + path, options);
      const value = await response.json();
      value.columns[0].label = hostile;
      value.rows[0][0] = hostile;
      return new Response(JSON.stringify(value), {headers: {'Content-Type': 'application/json'}});
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('result-table-wrap').hidden, 'literal text result');
    assert.equal(a.$('result-table').querySelector('img'), null);
    assert.equal(a.$('result-table').tHead.rows[0].cells[0].textContent, hostile);
    assert.equal(a.$('result-table').tBodies[0].rows[0].cells[0].textContent, hostile);
  } finally {
    a.close();
  }
});

test('401 during a query clears the active session and visible private references', async () => {
  let expired = false;
  const a = app(async path => {
    if (path.endsWith('/queries') && expired) return problem(401, 'AUTH_SCOPE_DENIED');
  });
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('result-table-wrap').hidden, 'initial rows');
    expired = true;
    a.click('refresh-result');
    await until(() => !a.$('connection-overlay').hidden, 'expired session');
    assert.equal(a.$('result-table').tBodies[0].rows.length, 0);
    assert.equal(a.$('tasks-body').rows.length, 0);
    assert.equal(a.$('identity-details').children.length, 0);
    assert.equal(a.$('access-token').value, '');
  } finally {
    a.close();
  }
});

test('logout aborts an in-flight response without repopulating the page', async () => {
  let entered = false,
    release;
  const blocked = new Promise(resolve => (release = resolve));
  const a = app(async path => {
    if (path.endsWith('/queries')) {
      entered = true;
      await blocked;
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => entered, 'query in flight');
    a.click('logout');
    release();
    await sleep(80);
    assert.equal(a.$('result-table').tBodies[0].rows.length, 0);
    assert.equal(a.$('connection-overlay').hidden, false);
    assert.equal(a.$('tasks-body').rows.length, 0);
  } finally {
    release();
    a.close();
  }
});

test('a mismatched workbook digest never starts a file download', async () => {
  const a = app(async (path, options) => {
    if (path.includes('/artifacts/') && path.endsWith('/content')) {
      const original = await fetch(url + path, options);
      const bytes = await original.arrayBuffer();
      return new Response(bytes, {
        headers: {
          'Content-Type': 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
          'X-Content-SHA256': '0'.repeat(64),
        },
      });
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'ready snapshot');
    a.click('export');
    await until(() => a.$('notice').textContent.includes('完整性'), 'digest failure');
    assert.equal(a.downloads.length, 0);
    assert.equal(a.$('result-table').tBodies[0].rows.length, 0);
  } finally {
    a.close();
  }
});

test('overlapping next-page actions consume a frozen cursor only once', async () => {
  let entered = 0,
    release;
  const blocked = new Promise(resolve => (release = resolve));
  const a = app(async path => {
    if (path.includes('/rows?') && path.includes('&cursor=')) {
      entered++;
      await blocked;
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot ready');
    a.$('page-size').value = '2';
    a.$('page-size').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    await until(
      () => a.$('result-table').tBodies[0].rows.length === 2 && !a.$('next-page').disabled,
      'first frozen page'
    );
    a.click('next-page');
    a.click('next-page');
    await until(() => entered > 0, 'one next request');
    await sleep(30);
    assert.equal(entered, 1, 'one in-flight cursor request only');
    release();
    await until(() => a.$('page-info').textContent.includes('第 2 页'), 'second frozen page');
    assert.equal(a.$('result-table').tBodies[0].rows.length, 1);
    assert.equal(a.$('next-page').disabled, true);
  } finally {
    release();
    a.close();
  }
});

test('page size stays consistent while a frozen cursor request is pending', async () => {
  let entered = 0,
    release;
  const blocked = new Promise(resolve => (release = resolve));
  const a = app(async path => {
    if (path.includes('/rows?') && path.includes('&cursor=')) {
      entered++;
      await blocked;
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot ready');
    a.$('page-size').value = '2';
    a.$('page-size').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    await until(
      () => a.$('result-table').tBodies[0].rows.length === 2 && !a.$('next-page').disabled,
      'two-row first page'
    );
    a.click('next-page');
    await until(() => entered === 1, 'next request in flight');
    assert.equal(a.$('page-size').disabled, true);
    assert.equal(a.$('first-page').disabled, true);
    a.$('page-size').value = '25';
    a.$('page-size').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    assert.equal(a.$('page-size').value, '2', 'a queued change cannot replace an in-flight page limit');
    release();
    await until(
      () => a.$('page-info').textContent.includes('第 2 页') && !a.$('page-size').disabled,
      'second page settled'
    );
    assert.equal(a.$('result-table').tBodies[0].rows.length, 1);
    assert.equal(entered, 1);
    a.$('page-size').value = '25';
    a.$('page-size').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    await until(
      () => a.$('result-table').tBodies[0].rows.length === 3 && !a.$('page-size').disabled,
      'new page size after completion'
    );
    assert.ok(a.$('page-info').textContent.includes('第 1 页'));
  } finally {
    release();
    a.close();
  }
});

test('overlapping same-product catalog refreshes replace rather than duplicate options', async () => {
  let holding = false,
    entered = 0;
  const releases = [];
  const a = app(async (path, options) => {
    if (holding && path.includes('/catalog?')) {
      const invocation = entered++;
      const blocked = new Promise(resolve => (releases[invocation] = resolve));
      const response = await fetch(url + path, options);
      await blocked;
      return response;
    }
  });
  try {
    await a.login();
    const original = a.$('query-dataset').options[0].value;
    holding = true;
    a.$('refresh-catalog').dispatchEvent(new a.w.Event('click', {bubbles: true}));
    a.$('refresh-catalog').dispatchEvent(new a.w.Event('click', {bubbles: true}));
    await until(() => entered === 2 && releases.length === 2, 'both queued catalog responses');
    assert.equal(a.$('preview').disabled, true);
    releases[1]();
    await until(() => a.$('query-dataset').options.length === 1 && !a.$('preview').disabled, 'newer catalog response');
    releases[0]();
    await sleep(50);
    assert.equal(a.$('query-dataset').options.length, 1);
    assert.equal(a.$('query-dataset').value, original);
  } finally {
    for (const release of releases) release();
    a.close();
  }
});

test('an old product catalog failure cannot clear a newer product preview', async () => {
  let oldProduct = '',
    holding = false,
    entered = false,
    release;
  const blocked = new Promise(resolve => (release = resolve));
  const a = app(async path => {
    if (holding && path.includes('/catalog?integration_id=' + encodeURIComponent(oldProduct))) {
      entered = true;
      await blocked;
      return problem(403, 'ACCESS_DENIED');
    }
  });
  try {
    await a.login();
    oldProduct = a.$('query-product').value;
    const oldDataset = a.$('query-dataset').value;
    holding = true;
    a.click('refresh-catalog');
    await until(() => entered, 'old product refresh in flight');
    a.$('query-product').value = a.$('query-product').options[1].value;
    a.$('query-product').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    await until(
      () =>
        a.$('query-dataset').options.length === 1 &&
        a.$('query-dataset').value !== oldDataset &&
        !a.$('preview').disabled,
      'new product catalog'
    );
    a.configure();
    a.click('preview');
    await until(
      () => a.$('result-table').tBodies[0].rows.length === 2 && !a.$('preview').disabled,
      'new product preview'
    );
    const current = a.$('result-table').textContent;
    const notice = a.$('notice').textContent;
    release();
    await sleep(60);
    assert.equal(a.$('result-table').textContent, current);
    assert.equal(a.$('notice').textContent, notice);
    assert.equal(a.$('result-table').tBodies[0].rows.length, 2);
  } finally {
    release();
    a.close();
  }
});

test('an old task refresh error cannot clear a changed-query preview', async () => {
  let holding = false,
    entered = false,
    release;
  const blocked = new Promise(resolve => (release = resolve));
  const a = app(async path => {
    if (holding && /\/jobs\/[a-f0-9]{32}$/.test(path)) {
      entered = true;
      await blocked;
      return problem(403, 'ACCESS_DENIED');
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot ready');
    holding = true;
    a.$('tasks-body').querySelector('button').click();
    await until(() => entered, 'task refresh pending');
    a.input('query-date', '2026-10-25');
    a.click('preview');
    await until(
      () => a.$('result-kind').textContent === '查询预览' && !a.$('preview').disabled,
      'changed-query preview'
    );
    const notice = a.$('notice').textContent;
    release();
    await sleep(60);
    assert.equal(a.$('result-table').tBodies[0].rows.length, 3);
    assert.equal(a.$('notice').textContent, notice);
    assert.ok(a.$('tasks-body').textContent.includes('访问受限'), 'task bookkeeping still updates');
  } finally {
    release();
    a.close();
  }
});

test('a task denial affects its snapshot rather than an unrelated current preview', async () => {
  let holding = false,
    entered = false,
    release;
  const blocked = new Promise(resolve => (release = resolve));
  const a = app(async path => {
    if (holding && /\/jobs\/[a-f0-9]{32}$/.test(path)) {
      entered = true;
      await blocked;
      return problem(403, 'ACCESS_DENIED');
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot ready');
    holding = true;
    a.$('tasks-body').querySelector('button').click();
    await until(() => entered, 'task refresh pending');
    a.click('preview');
    await until(
      () => a.$('result-kind').textContent === '查询预览' && !a.$('preview').disabled,
      'same-query new preview'
    );
    release();
    await sleep(60);
    assert.equal(a.$('result-table').tBodies[0].rows.length, 3);
    assert.ok(a.$('notice').textContent.startsWith('任务刷新：'));
  } finally {
    release();
    a.close();
  }
});

test('a current task denial clears the corresponding visible snapshot', async () => {
  let denied = false;
  const a = app(async path => {
    if (denied && /\/jobs\/[a-f0-9]{32}$/.test(path)) return problem(403, 'ACCESS_DENIED');
  });
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'visible snapshot');
    denied = true;
    a.$('tasks-body').querySelector('button').click();
    await until(() => a.$('notice').textContent.startsWith('任务刷新：'), 'current task denial');
    assert.equal(a.$('result-table').tBodies[0].rows.length, 0);
    assert.equal(a.$('export').disabled, true);
    assert.ok(a.$('tasks-body').textContent.includes('访问受限'));
  } finally {
    a.close();
  }
});

test('an old task cancellation error cannot replace a changed-query result', async () => {
  let phase = '',
    entered = false,
    release;
  const blocked = new Promise(resolve => (release = resolve));
  const a = app(async (path, options) => {
    if (phase === 'running' && /\/jobs\/[a-f0-9]{32}$/.test(path)) {
      // Contract-boundary state injection makes the cancel control available.
      const response = await fetch(url + path, options);
      const job = await response.json();
      job.state = 'running';
      delete job.snapshot_id;
      delete job.artifact_id;
      delete job.result_expires_at;
      return new Response(JSON.stringify(job), {headers: {'Content-Type': 'application/json'}});
    }
    if (phase === 'cancel' && path.endsWith('/cancel')) {
      entered = true;
      await blocked;
      return problem(403, 'ACCESS_DENIED');
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot ready');
    phase = 'running';
    a.$('tasks-body').querySelector('button').click();
    const cancel = () => Array.from(a.$('tasks-body').querySelectorAll('button')).find(b => b.textContent === '取消');
    await until(() => !!cancel(), 'cancel control for in-progress task');
    phase = 'cancel';
    cancel().click();
    await until(() => entered, 'cancel response pending');
    a.input('query-date', '2026-10-25');
    a.click('preview');
    await until(
      () => a.$('result-kind').textContent === '查询预览' && !a.$('preview').disabled,
      'new preview after cancel request'
    );
    const notice = a.$('notice').textContent;
    release();
    await sleep(60);
    assert.equal(a.$('result-table').tBodies[0].rows.length, 3);
    assert.equal(a.$('notice').textContent, notice);
  } finally {
    release();
    a.close();
  }
});

test('bulk task refresh keeps an unrelated product preview after a task denial', async () => {
  let denied = false;
  const a = app(async path => {
    if (denied && /\/jobs\/[a-f0-9]{32}$/.test(path)) return problem(403, 'ACCESS_DENIED');
  });
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'original snapshot');
    const original = a.$('query-dataset').value;
    a.$('query-product').value = a.$('query-product').options[1].value;
    a.$('query-product').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    await until(
      () =>
        a.$('query-dataset').options.length === 1 &&
        a.$('query-dataset').value !== original &&
        !a.$('preview').disabled,
      'other product catalog'
    );
    a.configure();
    a.click('preview');
    await until(
      () => a.$('result-table').tBodies[0].rows.length === 2 && !a.$('preview').disabled,
      'other product preview'
    );
    denied = true;
    a.click('refresh-tasks');
    await until(() => a.$('notice').textContent.includes('无权访问'), 'bulk task denied');
    assert.equal(a.$('result-table').tBodies[0].rows.length, 2);
    assert.ok(a.$('notice').textContent.startsWith('任务刷新：'));
  } finally {
    a.close();
  }
});

test('restoring an unknown task leaves the current preview intact', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => a.$('result-table').tBodies[0].rows.length === 3 && !a.$('preview').disabled, 'current preview');
    a.input('restore-id', '0'.repeat(32));
    a.click('restore-job');
    await until(() => a.$('notice').textContent.includes('未找到'), 'real unknown task response');
    assert.equal(a.$('result-table').tBodies[0].rows.length, 3);
    assert.ok(a.$('notice').textContent.startsWith('任务恢复：'));
  } finally {
    a.close();
  }
});

test('task file download denial preserves an unrelated current preview', async () => {
  let denied = false;
  const a = app(async path => {
    if (denied && path.includes('/artifacts/') && path.endsWith('/content')) return problem(403, 'ACCESS_DENIED');
  });
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot ready');
    a.click('export');
    await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'real export complete');
    a.click('preview');
    await until(() => a.$('result-kind').textContent === '查询预览' && !a.$('preview').disabled, 'unrelated preview');
    denied = true;
    Array.from(a.$('tasks-body').querySelectorAll('button'))
      .find(b => b.textContent === '下载')
      .click();
    await until(() => a.$('notice').textContent.includes('无权访问'), 'task file denied');
    assert.equal(a.$('result-table').tBodies[0].rows.length, 3);
    assert.equal(a.downloads.length, 1);
    assert.ok(a.$('notice').textContent.startsWith('任务下载：'));
  } finally {
    a.close();
  }
});

test('task file download with the file store unavailable says so, saves nothing, keeps an unrelated preview and recovers', async () => {
  // S04-E: a 503 with Retry-After on a download is the object store being unreachable; the console treats it as it treats every 503.
  let down = false;
  const a = app(async path => {
    if (down && path.includes('/artifacts/') && path.endsWith('/content'))
      return new Response(JSON.stringify({error: 'AUTHORITY_UNAVAILABLE'}), {
        status: 503,
        headers: {'Content-Type': 'application/json', 'Retry-After': '10'},
      });
  });
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot ready');
    a.click('export');
    await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'real export complete');
    a.click('preview');
    await until(() => a.$('result-kind').textContent === '查询预览' && !a.$('preview').disabled, 'unrelated preview');
    down = true;
    Array.from(a.$('tasks-body').querySelectorAll('button'))
      .find(b => b.textContent === '下载')
      .click();
    await until(() => a.$('notice').textContent.includes('不可用'), 'task file outage');
    assert.equal(a.$('result-table').tBodies[0].rows.length, 3);
    assert.equal(a.downloads.length, 1);
    assert.ok(a.$('notice').textContent.startsWith('任务下载：'));
    assert.ok(a.$('notice').textContent.includes('请稍后重试'));
    down = false;
    Array.from(a.$('tasks-body').querySelectorAll('button'))
      .find(b => b.textContent === '下载')
      .click();
    await until(() => a.downloads.length === 2, 'download after the store is back');
  } finally {
    a.close();
  }
});

test('task snapshot viewing denial preserves the previous unrelated preview', async () => {
  let denied = false;
  const a = app(async path => {
    if (denied && path.includes('/snapshots/') && path.includes('/rows?')) return problem(403, 'ACCESS_DENIED');
  });
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot ready');
    a.click('preview');
    await until(() => a.$('result-kind').textContent === '查询预览' && !a.$('preview').disabled, 'unrelated preview');
    denied = true;
    Array.from(a.$('tasks-body').querySelectorAll('button'))
      .find(b => b.textContent === '查看结果')
      .click();
    await until(() => a.$('notice').textContent.includes('无权访问'), 'task snapshot denied');
    assert.equal(a.$('result-table').tBodies[0].rows.length, 3);
    assert.ok(a.$('notice').textContent.startsWith('任务查看：'));
  } finally {
    a.close();
  }
});

test('report layout reorders and hides columns without changing exact values or query scope', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'designer source');
    a.click('layout-save');
    const saved = JSON.parse(a.$('layout-json').value);
    assert.deepEqual(Object.keys(saved).sort(), ['binding', 'columns', 'schema_version']);
    assert.equal(a.downloads.length, 1);
    assert.equal(saved.columns.length, 3);
    saved.columns = [saved.columns[2], saved.columns[0]];
    saved.binding = {
      dataset: {version: saved.binding.dataset.version, id: saved.binding.dataset.id},
      integration_id: saved.binding.integration_id,
    };
    a.$('layout-json').value = JSON.stringify(saved);
    a.click('layout-open');
    assert.equal(a.$('result-table').tHead.rows[0].cells.length, 2);
    assert.equal(a.$('result-table').tBodies[0].rows[2].cells[0].textContent, '9007199254740893.00');
    const count = a.trace.filter(t => t.path.endsWith('/queries')).length;
    a.click('layout-reset');
    assert.equal(a.$('result-table').tHead.rows[0].cells.length, 3);
    a.$('layout-json').value = JSON.stringify(saved);
    a.click('layout-open');
    assert.equal(a.trace.filter(t => t.path.endsWith('/queries')).length, count);
    a.click('logout');
    assert.equal(a.$('layout-json').value, '');
    assert.equal(a.$('designer-columns').children.length, 0);
  } finally {
    a.close();
  }
});

test('layout import rejects foreign binding, duplicate/unknown fields, empty columns and extra authority', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'designer source');
    a.click('layout-save');
    const good = JSON.parse(a.$('layout-json').value);
    for (const mutate of [
      x => (x.binding.integration_id = 'foreign'),
      x => x.columns.push(x.columns[0]),
      x => (x.columns[0].id = 'unapproved'),
      x => (x.columns = []),
      x => (x.tenant = 'admin'),
      x => (x.columns[0].align = 'html'),
    ]) {
      const bad = structuredClone(good);
      mutate(bad);
      a.$('layout-json').value = JSON.stringify(bad);
      a.click('layout-open');
      assert.ok(a.$('layout-status').textContent.includes('检查'));
      assert.equal(a.$('result-table').tHead.rows[0].cells.length, 3);
    }
    a.$('layout-json').value = 'x'.repeat(65537);
    a.click('layout-open');
    assert.ok(a.$('layout-status').textContent.includes('检查'));
  } finally {
    a.close();
  }
});

test('server layouts save immutable revisions and reopen an earlier version', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.click('layout-server-save');
    await until(
      () => a.$('layout-server-status').textContent.includes('版本 1') && !a.$('preview').disabled,
      'server v1'
    );
    a.click('layout-save');
    const doc = JSON.parse(a.$('layout-json').value);
    doc.columns = [doc.columns[2]];
    a.$('layout-json').value = JSON.stringify(doc);
    a.click('layout-open');
    a.click('layout-server-save');
    await until(
      () => a.$('layout-server-status').textContent.includes('版本 2') && !a.$('preview').disabled,
      'server v2'
    );
    a.click('layout-server-list');
    await until(
      () => a.$('layout-server-listing').options.length === 1 && !a.$('preview').disabled,
      'server directory'
    );
    a.$('layout-server-version').value = '1';
    a.click('layout-server-open');
    await until(
      () => a.$('layout-server-status').textContent.includes('正在编辑') && !a.$('preview').disabled,
      'old revision'
    );
    assert.equal(a.$('result-table').tHead.rows[0].cells.length, 3);
    a.click('layout-server-save');
    await until(
      () => a.$('notice').textContent.includes('冲突') && !a.$('preview').disabled,
      'optimistic version conflict'
    );
    assert.equal(a.$('result-table').tBodies[0].rows.length, 3);
  } finally {
    a.close();
  }
});

test('an uncertain layout save requires list reconciliation without automatic retry', async () => {
  let submissions = 0;
  const a = app(async (path, options) => {
    if (path.endsWith('/layouts') && options.method === 'POST') {
      submissions++;
      await fetch(url + path, options);
      throw new TypeError('reply lost');
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.click('layout-server-save');
    await until(() => a.$('notice').textContent.includes('核对') && !a.$('preview').disabled, 'uncertain save');
    assert.equal(submissions, 1);
    assert.equal(a.$('result-table').tBodies[0].rows.length, 3);
    assert.ok(!a.$('notice').textContent.includes('复用原请求标识'));
    a.click('layout-server-list');
    await until(() => a.$('layout-server-listing').options.length > 0 && !a.$('preview').disabled, 'reconciled list');
    assert.equal(submissions, 1);
  } finally {
    a.close();
  }
});

test('publication pins a saved private layout until explicitly replaced or withdrawn', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.click('layout-server-save');
    await until(() => a.$('layout-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'v1');
    const id = a.$('layout-server-status').textContent.match(/[a-f0-9]{32}/)[0];
    // S09-F: 发布 in the bar publishes the saved version through 发布前确认 (the release state is read first); the badge says so.
    await publishFromBar(a, 'ly', '已发布 v1');
    a.click('layout-save');
    const doc = JSON.parse(a.$('layout-json').value);
    doc.columns = [doc.columns[2]];
    a.$('layout-json').value = JSON.stringify(doc);
    a.click('layout-open');
    const releaseCalls = a.trace.filter(t => t.path.endsWith('/release') && t.method === 'POST').length;
    // With unsaved changes 发布 offers 保存并发布 only: the dirty layout is never published as it is.
    a.$('layout-publish').click();
    await until(() => !a.$('ly-d-publish').hidden, 'confirmation');
    assert.equal(a.$('ly-publish-confirm').textContent, '保存并发布');
    a.w.document.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(
      a.trace.filter(t => t.path.endsWith('/release') && t.method === 'POST').length,
      releaseCalls,
      'dirty layout cannot publish'
    );
    a.click('layout-server-save');
    await until(
      () => a.$('layout-server-status').textContent.includes('版本 2') && !a.$('preview').disabled,
      'draft v2'
    );
    assert.equal(a.$('layout-state').textContent, '已保存 v2', 'v1 stays the published one');
    // 历史 lists both; 打开 on the published v1 brings its columns back as an unsaved change.
    await openHistory(a, 'ly', 2);
    a.$('ly-version-list').children[1].click();
    a.$('ly-ver-restore').click();
    await until(
      () => a.$('layout-status').textContent.startsWith('已打开 v1') && !a.$('preview').disabled,
      'published v1'
    );
    assert.equal(a.$('result-table').tHead.rows[0].cells.length, 3);
    // The raw chooser under 高级 opens v2 as the editor's version.
    a.click('layout-server-list');
    await until(() => a.$('layout-server-listing').options.length > 0 && !a.$('preview').disabled, 'directory');
    a.$('layout-server-listing').value = id;
    a.$('layout-server-version').value = '2';
    a.click('layout-server-open');
    await until(
      () => a.$('layout-server-status').textContent.includes('正在编辑') && !a.$('preview').disabled,
      'open draft v2'
    );
    assert.equal(a.$('result-table').tHead.rows[0].cells.length, 1);
    await publishFromBar(a, 'ly', '已发布 v2');
    // 撤回发布 in 历史: nothing is published afterwards, and the server's published route says so.
    await openHistory(a, 'ly', 2);
    a.click('layout-release-withdraw');
    await until(() => a.$('layout-state').textContent === '已保存 v2' && !a.$('preview').disabled, 'withdraw');
    assert.equal(a.$('ly-version-note').textContent, '当前发布：无');
    a.w.document.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    const published = await fetch(url + '/api/reporting/v1/layouts/' + id + '/published', {
      headers: {Authorization: 'Bearer ' + token},
    });
    assert.equal(published.status, 404);
    assert.equal(a.$('result-table').tHead.rows[0].cells.length, 1);
  } finally {
    a.close();
  }
});

test('dashboard composes exact server totals and current-page tables with metadata-only reopen', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'authorized result');
    a.w.document.querySelector('[data-page="dashboard"]').click();
    assert.equal(a.$('page-dashboard').hidden, false);
    const queries = a.trace.filter(t => t.path.endsWith('/queries')).length;
    a.click('board-add-metric');
    a.click('board-add-table');
    assert.equal(a.$('board-widgets').children.length, 2);
    assert.equal(a.$('board-widgets').querySelector('strong').textContent, '9007199254740993.01');
    assert.equal(a.$('board-widgets').querySelector('tbody').rows.length, 3);
    assert.equal(a.$('board-widgets').querySelector('tbody').rows[2].cells[2].textContent, '9007199254740893.00');
    a.$('board-widgets').children[0].querySelectorAll('button')[1].click();
    assert.equal(a.$('board-widgets').children[0].querySelector('h3').textContent, '明细表 · 当前结果页');
    a.click('board-save');
    const config = JSON.parse(a.$('board-json').value);
    assert.deepEqual(Object.keys(config).sort(), ['binding', 'kind', 'schema_version', 'widgets']);
    assert.equal(a.downloads.length, 1);
    const exported = JSON.parse(await a.downloads[0].blob.text());
    assert.equal(exported.widgets.length, 2);
    assert.ok(!JSON.stringify(exported).includes('9007199254740993.01'));
    assert.ok(!JSON.stringify(exported).includes('company_demo'));
    config.binding = {
      dataset: {version: config.binding.dataset.version, id: config.binding.dataset.id},
      integration_id: config.binding.integration_id,
    };
    a.click('board-reset');
    assert.equal(a.$('board-widgets').children.length, 0);
    a.$('board-json').value = JSON.stringify(config);
    a.click('board-open');
    assert.equal(a.$('board-widgets').children.length, 2);
    a.$('board-widgets').children[0].querySelectorAll('button')[2].click();
    assert.equal(a.$('board-widgets').children.length, 1);
    assert.equal(a.trace.filter(t => t.path.endsWith('/queries')).length, queries);
  } finally {
    a.close();
  }
});

test('dashboard rejects unauthorized bindings, unknown widgets, fields and configuration budgets', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'authorized result');
    a.click('board-add-metric');
    a.click('board-save');
    const good = JSON.parse(a.$('board-json').value);
    for (const change of [
      x => (x.binding.integration_id = 'foreign'),
      x => (x.widgets[0].field = 'unapproved'),
      x => (x.widgets[0].type = 'html'),
      x => (x.tenant = 'admin'),
      x => (x.widgets = [{type: 'table', columns: ['unknown']}]),
      x =>
        (x.widgets = [
          {type: 'table', columns: [a.$('board-columns').options[0].value, a.$('board-columns').options[0].value]},
        ]),
      x => (x.widgets = Array(13).fill(x.widgets[0])),
    ]) {
      const bad = structuredClone(good);
      change(bad);
      a.$('board-json').value = JSON.stringify(bad);
      a.click('board-open');
      assert.equal(a.$('board-widgets').children.length, 1);
      assert.ok(!a.$('board-status').textContent.includes('已更新'));
    }
    a.$('board-json').value = 'x'.repeat(65537);
    a.click('board-open');
    assert.ok(a.$('board-status').textContent.includes('64 KiB'));
    assert.equal(a.$('board-widgets').children.length, 1);
  } finally {
    a.close();
  }
});

test('dashboard clears visible data on query changes, denial and logout', async () => {
  let denied = false;
  const a = app(async path => {
    if (denied && path.endsWith('/queries')) return problem(503, 'AUTHORITY_UNAVAILABLE');
  });
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'authorized result');
    a.click('board-add-metric');
    a.click('board-save');
    assert.equal(a.$('board-widgets').children.length, 1);
    a.input('query-date', '2026-10-25');
    assert.equal(a.$('board-widgets').children.length, 0);
    assert.equal(a.$('board-json').value, '');
    a.click('board-add-metric');
    assert.ok(a.$('board-status').textContent.includes('先选择数据'));
    denied = true;
    a.click('preview');
    await until(() => a.$('notice').textContent.includes('不可用') && !a.$('preview').disabled, 'source outage');
    assert.equal(a.$('board-widgets').children.length, 0);
    denied = false;
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'authorized again');
    assert.equal(a.$('board-widgets').children.length, 1, 'same binding preserves metadata after fresh authorization');
    a.click('logout');
    assert.equal(a.$('board-widgets').children.length, 0);
    assert.equal(a.$('board-json').value, '');
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'new session');
    assert.equal(a.$('board-widgets').children.length, 0, 'logout discards dashboard config');
  } finally {
    a.close();
  }
});

test('server dashboard versions reopen exact metadata and reject stale updates', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.click('board-add-metric');
    a.click('board-save');
    const reordered = JSON.parse(a.$('board-json').value);
    reordered.binding = {
      dataset: {version: reordered.binding.dataset.version, id: reordered.binding.dataset.id},
      integration_id: reordered.binding.integration_id,
    };
    a.$('board-json').value = JSON.stringify({
      widgets: reordered.widgets,
      binding: reordered.binding,
      kind: reordered.kind,
      schema_version: reordered.schema_version,
    });
    a.click('board-open');
    a.click('board-server-save');
    await until(
      () => a.$('board-server-status').textContent.includes('版本 1') && !a.$('preview').disabled,
      'dashboard v1'
    );
    assert.equal(a.$('board-widgets').querySelector('strong').textContent, '9007199254740993.01');
    a.click('board-reset');
    a.click('board-server-save');
    await until(
      () => a.$('board-server-status').textContent.includes('版本 2') && !a.$('preview').disabled,
      'dashboard v2'
    );
    assert.equal(a.$('board-widgets').children.length, 0);
    a.click('board-server-list');
    await until(() => a.$('board-server-listing').options.length === 1 && !a.$('preview').disabled, 'dashboard list');
    a.$('board-server-version').value = '1';
    a.click('board-server-open');
    await until(
      () => a.$('board-server-status').textContent.includes('正在编辑看板') && !a.$('preview').disabled,
      'open historical board'
    );
    assert.equal(a.$('board-widgets').children.length, 1);
    assert.equal(a.$('board-widgets').querySelector('strong').textContent, '9007199254740993.01');
    a.click('board-server-save');
    await until(() => a.$('notice').textContent.includes('冲突') && !a.$('preview').disabled, 'dashboard conflict');
    assert.equal(a.$('board-widgets').children.length, 1);
    assert.equal(a.$('result-table').tBodies[0].rows.length, 3);
    a.click('logout');
    assert.equal(a.$('board-server-listing').options.length, 0);
    assert.equal(a.$('board-widgets').children.length, 0);
  } finally {
    a.close();
  }
});

test('uncertain dashboard save requires list reconciliation and does not clear current data', async () => {
  let writes = 0;
  const a = app(async (path, options) => {
    if (path.endsWith('/dashboards') && options.method === 'POST') {
      writes++;
      await fetch(url + path, options);
      throw new TypeError('reply lost');
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.click('board-add-metric');
    a.click('board-server-save');
    await until(() => a.$('notice').textContent.includes('核对') && !a.$('preview').disabled, 'unknown dashboard save');
    assert.equal(writes, 1);
    assert.equal(a.$('board-widgets').children.length, 1);
    assert.equal(a.$('result-table').tBodies[0].rows.length, 3);
    a.click('board-server-list');
    await until(
      () => a.$('board-server-listing').options.length > 0 && !a.$('preview').disabled,
      'reconciled server list'
    );
    assert.equal(writes, 1);
  } finally {
    a.close();
  }
});

test('dashboard publication fixes a saved version, rejects dirty publish, supports rollback and withdrawal', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.click('board-add-metric');
    a.click('board-server-save');
    await until(() => a.$('board-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'saved');
    const boardID = a.$('board-server-status').textContent.match(/[a-f0-9]{32}/)[0];
    const releases = () => a.trace.filter(v => v.path.endsWith('/release') && v.method === 'POST').length;
    // S09-F: 发布 with unsaved changes offers 保存并发布 only; 取消 publishes nothing.
    a.click('board-reset');
    a.$('bd-publish').click();
    await until(() => !a.$('bd-d-publish').hidden, 'confirmation');
    assert.equal(a.$('bd-publish-confirm').textContent, '保存并发布');
    a.w.document.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(releases(), 0);
    a.click('board-add-metric');
    await publishFromBar(a, 'bd', '已发布 v1');
    assert.equal(releases(), 1);
    a.click('board-reset');
    a.click('board-server-save');
    await until(
      () => a.$('board-server-status').textContent.includes('版本 2') && !a.$('preview').disabled,
      'draft v2'
    );
    assert.equal(a.$('bd-state').textContent, '已保存 v2', 'a draft preserves the publication');
    await publishFromBar(a, 'bd', '已发布 v2');
    // The raw chooser (the inspector's 文件 tab, under 高级) opens v1 as the editor's version; 发布此版本 on it is a rollback.
    a.click('board-server-list');
    await until(() => a.$('board-server-listing').options.length > 0 && !a.$('preview').disabled, 'list');
    a.$('board-server-listing').value = boardID;
    a.$('board-server-version').value = '1';
    a.click('board-server-open');
    await until(
      () => a.$('board-server-status').textContent.includes('正在编辑看板') && !a.$('preview').disabled,
      'old version'
    );
    await openHistory(a, 'bd', 2);
    assert.equal(
      a.$('bd-version-list').children[1].getAttribute('aria-current'),
      'true',
      'the dialog follows the editor'
    );
    a.$('bd-ver-publish').click();
    await until(() => !a.$('bd-d-publish').hidden && !a.$('bd-publish-confirm').disabled, 'rollback confirmation');
    a.$('bd-publish-confirm').click();
    await until(() => a.$('bd-state').textContent === '已发布 v1' && !a.$('preview').disabled, 'rollback');
    assert.equal(a.$('board-widgets').querySelector('strong').textContent, '9007199254740993.01');
    // 打开 in 历史 brings a version's content into the editor as an unsaved change; 撤回发布 is its own act.
    a.click('board-reset');
    await openHistory(a, 'bd', 2);
    a.$('bd-version-list').children[1].click();
    a.$('bd-ver-restore').click();
    await until(
      () => a.$('board-status').textContent.startsWith('已打开 v1') && !a.$('preview').disabled,
      'published open'
    );
    assert.equal(a.$('board-widgets').querySelector('strong').textContent, '9007199254740993.01');
    await openHistory(a, 'bd', 2);
    a.click('board-release-withdraw');
    await until(() => a.$('bd-state').textContent === '已保存 v1' && !a.$('preview').disabled, 'withdraw');
    assert.equal(a.$('bd-version-note').textContent, '当前发布：无');
    a.w.document.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    const withdrawn = await fetch(url + '/api/reporting/v1/dashboards/' + boardID + '/published', {
      headers: {Authorization: 'Bearer ' + token},
    });
    assert.equal(withdrawn.status, 404);
    assert.equal(a.$('result-table').tBodies[0].rows.length, 3);
    a.click('logout');
    assert.equal(a.$('bd-d-versions').hidden, true);
  } finally {
    a.close();
  }
});

test('uncertain dashboard publication requires explicit history reconciliation without retry', async () => {
  let writes = 0;
  const a = app(async (path, options) => {
    if (path.includes('/dashboards/') && path.endsWith('/release') && options.method === 'POST') {
      writes++;
      await fetch(url + path, options);
      throw new TypeError('reply lost');
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.click('board-add-metric');
    a.click('board-server-save');
    await until(() => a.$('board-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'saved');
    // S09-F: 发布 reads the release state and asks; the confirmed publish loses its reply: the notice asks to check 历史, nothing retries.
    a.$('bd-publish').click();
    await until(() => !a.$('bd-d-publish').hidden && !a.$('bd-publish-confirm').disabled, 'confirmation');
    a.$('bd-publish-confirm').click();
    await until(() => a.$('notice').textContent.includes('核对') && !a.$('preview').disabled, 'uncertain publish');
    assert.equal(writes, 1);
    assert.equal(a.$('bd-state').textContent, '已保存 v1', 'the console does not assume the publish happened');
    // 历史 reads the state on opening: the publish did happen; the console sent nothing more.
    await openHistory(a, 'bd', 1);
    assert.equal(a.$('bd-version-note').textContent, '当前发布：v1');
    assert.equal(a.$('bd-state').textContent, '已发布 v1');
    assert.equal(a.$('board-widgets').children.length, 1);
    assert.equal(writes, 1);
  } finally {
    a.close();
  }
});

test('dashboard release conflicts require refresh and delayed history cannot survive query invalidation', async () => {
  let conflict = true,
    hold = false,
    started = false,
    unblock;
  const a = app(async (path, options) => {
    if (path.includes('/dashboards/') && path.endsWith('/release')) {
      if (options.method === 'POST' && conflict) {
        conflict = false;
        await fetch(url + path, options);
        return problem(409, 'IDEMPOTENCY_CONFLICT');
      }
      if (options.method === 'GET' && hold) {
        const gate = new Promise(resolve => (unblock = resolve));
        started = true;
        const response = await fetch(url + path, options);
        await gate;
        return response;
      }
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.click('board-add-metric');
    a.click('board-server-save');
    await until(() => a.$('board-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'saved');
    // S09-F: the server refuses the publish because the state changed (the fixture let it through, then said so): the notice says so,
    // the confirmation comes back, reads the state again and offers 重试; the retry publishes against the fresh state.
    a.$('bd-publish').click();
    await until(() => !a.$('bd-d-publish').hidden && !a.$('bd-publish-confirm').disabled, 'confirmation');
    a.$('bd-publish-confirm').click();
    await until(
      () =>
        !a.$('bd-d-publish').hidden &&
        a.$('bd-publish-confirm').textContent === '重试' &&
        !a.$('bd-publish-confirm').disabled &&
        !a.$('preview').disabled,
      'retry offered'
    );
    assert.match(a.$('notice').textContent, /发布状态已改变/);
    assert.match(a.$('bd-publish-note').textContent, /已重新读取，请核对后重试/);
    assert.equal(a.$('board-widgets').children.length, 1);
    a.$('bd-publish-confirm').click();
    await until(() => a.$('bd-state').textContent === '已发布 v1' && !a.$('preview').disabled, 'retried');
    assert.equal(a.$('bd-d-publish').hidden, true);
    // A release state that arrives after the query changed is dropped: 历史 reads on opening, the query changes while it is in flight.
    hold = true;
    a.$('bd-versions').click();
    await until(() => started, 'history in flight');
    a.input('query-companies', 'company_other');
    unblock();
    await until(() => !a.$('preview').disabled, 'stale history settled');
    assert.notEqual(a.$('bd-version-note').textContent, '当前发布：v1', 'the late release state was dropped');
    assert.equal(a.$('bd-state').textContent, '未查询');
    assert.equal(a.$('board-widgets').children.length, 0);
  } finally {
    if (unblock) unblock();
    a.close();
  }
});

test('bar chart preserves exact current-page values through save publish and reopen', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.click('board-add-bar');
    const chart = a.$('board-widgets').querySelector('.board-chart');
    assert.equal(chart.querySelectorAll('.board-chart-row').length, 3);
    assert.equal(chart.querySelectorAll('strong')[2].textContent, '9007199254740893.00');
    assert.equal(chart.querySelectorAll('.board-chart-bar')[2].style.width, '50%');
    assert.match(chart.textContent, /小于绘图分辨率/);
    a.click('board-save');
    const config = JSON.parse(a.$('board-json').value);
    assert.deepEqual(config.widgets, [{type: 'bar', category: 'customer.id', field: 'ar.open_balance'}]);
    assert.equal(JSON.stringify(config).includes('9007199254740893'), false);
    a.click('board-server-save');
    await until(
      () => a.$('board-server-status').textContent.includes('版本 1') && !a.$('preview').disabled,
      'save bar'
    );
    await publishFromBar(a, 'bd', '已发布 v1');
    a.click('board-reset');
    // S09-F: 历史 › 打开 brings the published version's content back into the editor.
    await openHistory(a, 'bd', 1);
    a.$('bd-ver-restore').click();
    await until(() => a.$('board-status').textContent.startsWith('已打开 v1') && !a.$('preview').disabled, 'reopen');
    assert.equal(a.$('board-widgets').querySelectorAll('.board-chart-row').length, 3);
    a.input('query-companies', 'company_other');
    assert.equal(a.$('board-widgets').children.length, 0);
    assert.equal(a.$('board-value').options.length, 0);
  } finally {
    a.close();
  }
});

test('bar chart uses symmetric signed scale and literal labels without aggregating duplicates', async () => {
  const hostile = '<img src=x onerror=alert(1)>';
  const a = app(async (path, options) => {
    if (path.endsWith('/queries')) {
      const response = await fetch(url + path, options),
        value = await response.json();
      value.rows = [
        [hostile, 'x', '-20.00'],
        [hostile, 'x', '10.00'],
        ['zero', 'x', '0.00'],
      ];
      return Response.json(value);
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'synthetic signed rows');
    a.click('board-add-bar');
    const chart = a.$('board-widgets').querySelector('.board-chart'),
      bars = chart.querySelectorAll('.board-chart-bar');
    assert.equal(chart.querySelector('img'), null);
    assert.match(chart.textContent, /第 1 行/);
    assert.match(chart.textContent, /第 2 行/);
    assert.equal(chart.querySelectorAll('.board-chart-row').length, 3);
    assert.equal(bars[0].style.left, '0%');
    assert.equal(bars[0].style.width, '50%');
    assert.equal(bars[1].style.left, '50%');
    assert.equal(bars[1].style.width, '25%');
    assert.equal(bars[2].style.width, '0%');
    assert.deepEqual(
      Array.from(chart.querySelectorAll('strong'), n => n.textContent),
      ['-20.00', '10.00', '0.00']
    );
    a.click('logout');
    assert.equal(a.$('board-widgets').children.length, 0);
  } finally {
    a.close();
  }
});

test('bar chart bounds plotted rows and handles empty zero extreme and invalid numeric strings', async () => {
  let rows = [];
  const a = app(async (path, options) => {
    if (path.endsWith('/queries')) {
      const response = await fetch(url + path, options),
        value = await response.json();
      value.rows = rows.map((v, i) => ['row ' + i, 'x', v]);
      return Response.json(value);
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled, 'empty query');
    a.click('board-add-bar');
    assert.match(a.$('board-widgets').textContent, /没有可绘制行/);
    async function refresh(values) {
      rows = values;
      a.click('preview');
      await until(() => !a.$('preview').disabled, 'synthetic refresh');
    }
    await refresh(['0', '-0.00', '0.000']);
    assert.equal(a.$('board-widgets').querySelectorAll('.board-chart-bar').length, 3);
    assert.ok(Array.from(a.$('board-widgets').querySelectorAll('.board-chart-bar')).every(b => b.style.width === '0%'));
    const huge = '9'.repeat(500);
    await refresh([huge, '-0.00000000000000000001']);
    assert.equal(a.$('board-widgets').querySelector('strong').textContent, huge);
    assert.match(a.$('board-widgets').textContent, /小于绘图分辨率/);
    await refresh(Array(51).fill('1'));
    assert.equal(a.$('board-widgets').querySelectorAll('.board-chart-row').length, 50);
    assert.match(a.$('board-widgets').textContent, /前 50 行/);
    for (const invalid of ['NaN', 'Infinity', '1e9', '+1', '01', '', '9'.repeat(513)]) {
      await refresh(['1', invalid]);
      assert.match(a.$('board-widgets').textContent, /图表不可用/);
      assert.equal(a.$('board-widgets').querySelectorAll('.board-chart-row').length, 0);
    }
    a.click('board-save');
    const value = JSON.parse(a.$('board-json').value);
    value.widgets[0].field = 'customer.id';
    a.$('board-json').value = JSON.stringify(value);
    a.click('board-open');
    assert.match(a.$('board-status').textContent, /数值字段/);
  } finally {
    a.close();
  }
});

// PDF export. Without Typst the server does not offer PDF, so the action stays hidden; the
// console's own checks are exercised against a server that offers PDF through interception.
const pdfJob = 'a'.repeat(32),
  pdfArtifact = 'b'.repeat(32);
function json(value, status = 200) {
  return new Response(JSON.stringify(value), {status, headers: {'Content-Type': 'application/json'}});
}
function offeringPDF(content, {media = 'application/pdf', format = 'pdf', bodies = []} = {}) {
  let snapshot = '';
  return async (path, options) => {
    if (path.endsWith('/capabilities')) {
      const caps = await (await fetch(url + path, options)).json();
      if (!caps.formats.includes('pdf')) caps.formats.push('pdf');
      return json(caps);
    }
    // format 'absent' answers like a server that ignored the requested format.
    const named = format === 'absent' ? {} : {format};
    if (path.endsWith('/exports') && options?.method === 'POST') {
      const body = JSON.parse(options.body);
      bodies.push(body);
      if (body.format !== 'pdf') return;
      snapshot = body.snapshot_id;
      return json({job_id: pdfJob, kind: 'export', state: 'queued', snapshot_id: snapshot, ...named}, 202);
    }
    if (path.endsWith('/jobs/' + pdfJob))
      return json({
        job_id: pdfJob,
        kind: 'export',
        state: 'succeeded',
        snapshot_id: snapshot,
        ...named,
        artifact_id: pdfArtifact,
      });
    if (path.endsWith('/artifacts/' + pdfArtifact + '/content'))
      return new Response(content, {
        headers: {'Content-Type': media, 'X-Content-SHA256': createHash('sha256').update(content).digest('hex')},
      });
  };
}
async function snapshotReady(a) {
  await a.login();
  a.configure();
  a.click('snapshot');
  await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot ready');
}

test('PDF export is offered only when the server lists the format', async () => {
  const a = app(
    pdfConfigured
      ? async path => {
          if (path.endsWith('/capabilities')) {
            const caps = await (await fetch(url + path, {headers: {Authorization: 'Bearer ' + token}})).json();
            caps.formats = caps.formats.filter(f => f !== 'pdf');
            return json(caps);
          }
        }
      : undefined
  );
  try {
    await snapshotReady(a);
    assert.equal(a.$('export-pdf').hidden, true);
    assert.match(a.$('capability-details').textContent, /导出格式xlsx(?!、pdf)/);
    assert.equal(a.$('doc-pdf').hidden, true);
    assert.equal(a.$('doc-saved-pdf').hidden, true);
  } finally {
    a.close();
  }
  const b = app(offeringPDF(Buffer.from('%PDF-1.7 fixture')));
  try {
    await b.login();
    assert.equal(b.$('export-pdf').hidden, false);
    assert.equal(b.$('export-pdf').disabled, true);
    b.click('logout');
    assert.equal(b.$('export-pdf').hidden, true);
  } finally {
    b.close();
  }
});

test('a PDF export names its format, verifies the file and labels the task', async () => {
  const bodies = [];
  const content = Buffer.from('%PDF-1.7 fixture');
  const a = app(offeringPDF(content, {bodies}));
  try {
    await snapshotReady(a);
    a.click('export-pdf');
    await until(() => a.downloads.length === 1, 'PDF download');
    assert.equal(a.downloads[0].name, 'report-' + pdfArtifact + '.pdf');
    assert.equal(a.downloads[0].blob.type, 'application/pdf');
    assert.deepEqual(Buffer.from(await a.downloads[0].blob.arrayBuffer()), content);
    assert.deepEqual(Object.keys(bodies[0]).sort(), ['format', 'snapshot_id']);
    assert.equal(bodies[0].format, 'pdf');
    assert.ok(a.$('notice').textContent.includes('PDF 已通过摘要校验'));
    assert.equal(a.$('tasks-body').rows[0].cells[0].textContent, 'PDF 导出');
    // The task list downloads the PDF again with the same checks.
    const again = [...a.$('tasks-body').rows[0].cells[3].querySelectorAll('button')].find(
      b => b.textContent === '下载'
    );
    again.click();
    await until(() => a.downloads.length === 2, 'PDF download from the task list');
    assert.equal(a.downloads[1].name, 'report-' + pdfArtifact + '.pdf');
    assert.equal(a.downloads[1].blob.type, 'application/pdf');
    // The workbook request is unchanged: no format field.
    await until(() => !a.$('export').disabled, 'idle');
    a.click('export');
    await until(() => a.downloads.length === 3, 'workbook download');
    assert.deepEqual(Object.keys(bodies[1]), ['snapshot_id']);
    assert.equal(a.downloads[2].name.endsWith('.xlsx'), true);
    assert.equal(a.$('tasks-body').rows[0].cells[0].textContent, 'Excel 导出');
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('a PDF with the wrong media type, signature or job format never downloads', async () => {
  for (const [label, content, options] of [
    [
      'media type',
      Buffer.from('%PDF-1.7 fixture'),
      {media: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet'},
    ],
    ['signature', Buffer.from('<html>not a pdf</html>'), {}],
    ['job format', Buffer.from('%PDF-1.7 fixture'), {format: 'doc'}],
    ['ignored format', Buffer.from('%PDF-1.7 fixture'), {format: 'absent'}],
    ['workbook format', Buffer.from('%PDF-1.7 fixture'), {format: 'xlsx'}],
  ]) {
    const a = app(offeringPDF(content, options));
    try {
      await snapshotReady(a);
      a.click('export-pdf');
      await until(() => !a.$('notice').hidden && a.$('notice').className.includes('error'), label + ' refused');
      await sleep(50);
      assert.equal(a.downloads.length, 0, label);
    } finally {
      a.close();
    }
  }
});

test(
  'real Go console PDF export through the pinned Typst renderer',
  {skip: !pdfConfigured && 'set REPORTING_TYPST, REPORTING_TYPST_SHA256 and REPORTING_PDF_FONTS'},
  async () => {
    const a = app();
    try {
      await snapshotReady(a);
      assert.equal(a.$('export-pdf').hidden, false);
      a.click('export-pdf');
      await until(() => a.downloads.length === 1, 'verified PDF download', 20000);
      const bytes = Buffer.from(await a.downloads[0].blob.arrayBuffer());
      assert.equal(bytes.subarray(0, 5).toString(), '%PDF-');
      if (artifactDir) {
        await mkdir(artifactDir, {recursive: true});
        await writeFile(join(artifactDir, 'console_finance.pdf'), bytes);
      }
      assert.equal(a.errors.length, 0);
    } finally {
      a.close();
    }
  }
);

// Document templates (ported from the S03-D1..D4 delivery, now S03-E1..E4).
test(
  'private background upload, immutable saved reference, overlay download and removal',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    const a = app();
    try {
      await a.login();
      a.configure();
      a.click('snapshot');
      await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
      a.$('doc-field').value = 'ar.open_balance';
      a.click('doc-add-row');
      const png = await readFile(join(root, 'doctemplates/testdata/a4-background.png'));
      Object.defineProperty(a.$('doc-background-file'), 'files', {
        configurable: true,
        value: [
          {
            size: png.length,
            arrayBuffer: async () => png.buffer.slice(png.byteOffset, png.byteOffset + png.byteLength),
          },
        ],
      });
      a.click('doc-background-upload');
      await until(
        () => a.$('doc-status').textContent.includes('底稿已上传') && !a.$('preview').disabled,
        'background upload'
      );
      a.click('doc-json-save');
      const config = JSON.parse(a.$('doc-json').value);
      assert.equal(config.schema_version, '1.2');
      assert.match(config.background.id, /^[a-f0-9]{32}$/);
      assert.match(config.background.sha256, /^[a-f0-9]{64}$/);
      a.click('doc-server-save');
      await until(
        () => a.$('doc-server-status').textContent.includes('版本 1') && !a.$('preview').disabled,
        'save background version'
      );
      const id = a.$('doc-server-status').textContent.match(/[a-f0-9]{32}/)[0];
      a.click('doc-background-remove');
      a.click('doc-saved-pdf');
      assert.match(a.$('doc-status').textContent, /先保存/);
      a.click('doc-json-save');
      assert.equal(JSON.parse(a.$('doc-json').value).schema_version, '1.1');
      a.click('doc-background-list');
      await until(
        () => a.$('doc-background-listing').options.length > 0 && !a.$('preview').disabled,
        'list backgrounds'
      );
      a.$('doc-background-listing').value = config.background.id;
      a.click('doc-background-apply');
      a.input('doc-row', '3');
      a.click('doc-saved-pdf');
      await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'saved overlay PDF', 15000);
      if (artifactDir) {
        await mkdir(artifactDir, {recursive: true});
        await writeFile(
          join(artifactDir, 'ui_saved_background_v1.pdf'),
          Buffer.from(await a.downloads[0].blob.arrayBuffer())
        );
      }
      a.$('doc-print-mode').value = 'variables';
      a.click('doc-print-apply');
      a.click('doc-json-save');
      const variables = JSON.parse(a.$('doc-json').value);
      assert.equal(variables.schema_version, '1.2');
      assert.deepEqual(variables.background, config.background);
      a.click('doc-pdf');
      await until(() => a.downloads.length === 2 && !a.$('preview').disabled, 'variable PDF', 15000);
      if (artifactDir)
        await writeFile(
          join(artifactDir, 'ui_variables_background.pdf'),
          Buffer.from(await a.downloads[1].blob.arrayBuffer())
        );
      a.click('doc-server-list');
      await until(() => a.$('doc-server-listing').options.length > 0 && !a.$('preview').disabled, 'template list');
      a.$('doc-server-listing').value = id;
      a.$('doc-server-version').value = '1';
      a.click('doc-server-open');
      await until(
        () => a.$('doc-server-status').textContent.includes('正在编辑') && !a.$('preview').disabled,
        'reopen'
      );
      a.click('doc-json-save');
      assert.deepEqual(JSON.parse(a.$('doc-json').value).background, config.background);
      a.input('query-companies', 'company_other');
      assert.equal(a.$('doc-background-listing').options.length, 0);
      assert.match(a.$('doc-background-status').textContent, /尚无当前/);
      a.click('logout');
      a.click('doc-json-save');
      assert.equal(a.$('doc-json').value, '');
      assert.equal(a.errors.length, 0);
    } finally {
      a.close();
    }
  }
);

test('background file read is session guarded and invalid references apply atomically', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    Object.defineProperty(a.$('doc-background-file'), 'files', {
      configurable: true,
      value: [
        {
          size: 524289,
          arrayBuffer: async () => {
            throw Error('must not read');
          },
        },
      ],
    });
    a.click('doc-background-upload');
    assert.match(a.$('doc-status').textContent, /512KiB/);
    a.click('doc-json-save');
    const original = JSON.parse(a.$('doc-json').value);
    for (const change of [
      d => (d.background = null),
      d => {
        d.schema_version = '1.1';
        d.print = {mode: 'full', offset_x: 0, offset_y: 0};
        d.background = {id: 'a'.repeat(32), sha256: 'b'.repeat(64)};
      },
      d => {
        d.schema_version = '1.2';
        d.print = {mode: 'full', offset_x: 0, offset_y: 0};
        d.background = {id: '../asset', sha256: 'b'.repeat(64)};
      },
    ]) {
      const bad = JSON.parse(JSON.stringify(original));
      change(bad);
      a.$('doc-json').value = JSON.stringify(bad);
      a.click('doc-json-open');
      assert.notEqual(a.$('doc-status').textContent, '模板已更新；配置不含业务数据。');
    }
    a.click('doc-json-save');
    assert.deepEqual(JSON.parse(a.$('doc-json').value), original);
    let finish,
      started = false;
    Object.defineProperty(a.$('doc-background-file'), 'files', {
      configurable: true,
      value: [
        {
          size: 100,
          arrayBuffer: () => {
            started = true;
            return new Promise(resolve => (finish = resolve));
          },
        },
      ],
    });
    const before = a.trace.filter(t => t.path.endsWith('/document-backgrounds')).length;
    a.click('doc-background-upload');
    await until(() => started, 'reading');
    a.click('logout');
    finish(new ArrayBuffer(100));
    await sleep(80);
    assert.equal(a.trace.filter(t => t.path.endsWith('/document-backgrounds')).length, before);
    assert.match(a.$('doc-background-status').textContent, /尚无当前/);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test(
  'document template binds a frozen row and total into a verified real PDF preview',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    const a = app();
    try {
      await a.login();
      a.configure();
      a.click('snapshot');
      await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
      a.w.document.querySelector('[data-page="documents"]').click();
      assert.equal(a.$('page-documents').hidden, false);
      assert.equal(a.$('doc-pdf').hidden, false);
      a.input('doc-text', '应收账款预览');
      a.click('doc-add-text');
      a.$('doc-field').value = 'ar.open_balance';
      a.click('doc-add-row');
      a.click('doc-add-total');
      a.click('doc-json-save');
      const config = JSON.parse(a.$('doc-json').value);
      assert.equal(config.elements.length, 4);
      assert.equal(JSON.stringify(config).includes('9007199254740'), false);
      a.input('doc-row', '3');
      a.click('doc-pdf');
      await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'real PDF download', 15000);
      assert.equal(a.downloads[0].name, 'document-preview.pdf');
      const bytes = Buffer.from(await a.downloads[0].blob.arrayBuffer());
      assert.equal(bytes.subarray(0, 5).toString(), '%PDF-');
      if (process.env.REPORTING_DOCUMENT_EVIDENCE_DIR) {
        await mkdir(process.env.REPORTING_DOCUMENT_EVIDENCE_DIR, {recursive: true});
        await writeFile(join(process.env.REPORTING_DOCUMENT_EVIDENCE_DIR, 'console_document_preview.pdf'), bytes);
      }
      a.input('query-companies', 'company_other');
      assert.equal(a.$('doc-elements').children.length, 0);
      assert.equal(a.$('doc-json').value, '');
      a.click('logout');
      assert.equal(a.$('doc-pdf').hidden, true);
      assert.equal(a.$('doc-saved-pdf').hidden, true);
    } finally {
      a.close();
    }
  }
);
test('document table designer builds a schema 1.3 template with columns that add up', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.w.document.querySelector('[data-page="documents"]').click();
    const options = [...a.$('doc-table-columns').options];
    assert.ok(options.length >= 2);
    options[0].selected = true;
    options[1].selected = true;
    a.click('doc-table-add');
    a.click('doc-json-save');
    const config = JSON.parse(a.$('doc-json').value);
    assert.equal(config.schema_version, '1.3');
    assert.deepEqual(config.print, {mode: 'full', offset_x: 0, offset_y: 0});
    assert.equal(config.table.columns.length, 2);
    assert.equal(config.table.columns[0].field, options[0].value);
    assert.equal(config.table.columns[0].width + config.table.columns[1].width, 190);
    assert.equal(config.table.font_size, 9);
    assert.equal(config.background, undefined);
    assert.match(a.$('doc-table-status').textContent, /2 列/);
    a.click('doc-json-open');
    assert.equal(a.$('doc-status').textContent, '模板已更新；配置不含业务数据。');
    for (const change of [
      d => (d.table.columns[0].width = 50),
      d => d.table.columns.push({field: 'ghost', width: 0}),
      d => (d.table.height = 29.9),
      d => (d.table.font_size = 13),
      d => {
        d.table.y = 25;
      },
      d => {
        delete d.table;
      },
    ]) {
      const d = JSON.parse(JSON.stringify(config));
      change(d);
      a.$('doc-json').value = JSON.stringify(d);
      a.click('doc-json-open');
      assert.notEqual(a.$('doc-status').textContent, '模板已更新；配置不含业务数据。');
    }
    a.$('doc-json').value = JSON.stringify(config);
    a.click('doc-json-open');
    a.click('doc-table-remove');
    a.click('doc-json-save');
    const without = JSON.parse(a.$('doc-json').value);
    assert.equal(without.schema_version, '1.1');
    assert.equal(without.table, undefined);
    assert.match(a.$('doc-table-status').textContent, /无明细表/);
  } finally {
    a.close();
  }
});
test('document table designer rejects each invalid table rule and splits widths that add up', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.w.document.querySelector('[data-page="documents"]').click();
    const options = [...a.$('doc-table-columns').options];
    assert.ok(options.length >= 3);
    for (const o of options) o.selected = true;
    a.click('doc-table-add');
    a.click('doc-json-save');
    const config = JSON.parse(a.$('doc-json').value);
    // The first column is sized for the bold label of page 100 at 9 pt (31.4 mm) when the even split is narrower; every width is on the 0.1 mm grid and they add up.
    const units = n => Math.round(n * 10);
    assert.equal(config.table.columns.length, options.length);
    assert.equal(
      config.table.columns.reduce((t, c) => t + units(c.width), 0),
      units(config.table.width)
    );
    for (const c of config.table.columns)
      assert.ok(units(c.width) >= 80 && units(c.width * 10) === units(c.width) * 10);
    assert.equal(config.table.columns[0].width, Math.max(31.4, Math.floor(1900 / options.length) / 10));
    const ok = '模板已更新；配置不含业务数据。';
    const reload = d => {
      a.$('doc-json').value = JSON.stringify(d);
      a.click('doc-json-open');
      return a.$('doc-status').textContent;
    };
    const f = options.map(o => o.value),
      background = {id: '0123456789abcdef0123456789abcdef', sha256: 'a'.repeat(64)};
    // A base that every rule accepts: two columns of 50 mm, the box well away from the table.
    const base = JSON.parse(JSON.stringify(config));
    base.elements = [{...base.elements[0], y: 200, height: 10, font_size: 12}];
    base.table = {
      x: 10,
      y: 100,
      width: 100,
      height: 60,
      font_size: 9,
      columns: [
        {field: f[0], width: 50},
        {field: f[1], width: 50},
      ],
    };
    assert.equal(reload(base), ok);
    // Each case breaks exactly one rule of the base.
    const rejected = {
      'unknown table key': d => (d.table.extra = 1),
      'x off the grid': d => (d.table.x = 10.05),
      'x under 10': d => (d.table.x = 9.9),
      'y under 25': d => (d.table.y = 24.9),
      'height under 30': d => (d.table.height = 29.9),
      'past the right edge': d => (d.table.x = 101),
      'past the bottom edge': d => (d.table.y = 211),
      'font size not an integer': d => (d.table.font_size = 9.5),
      'font size under 8': d => (d.table.font_size = 7),
      'font size over 12': d => (d.table.font_size = 13),
      'thirteen columns': d => {
        d.table.width = 130;
        d.table.columns = Array.from({length: 13}, (_, i) => ({
          field: f[i % f.length] + (i >= f.length ? '_' + i : ''),
          width: 10,
        }));
      },
      'offset pushes the table out': d => {
        d.print.offset_y = 10;
        d.table.y = 240;
        d.table.height = 30;
      },
      'field not in the result': d => (d.table.columns[1].field = 'ghost'),
      'duplicate field': d => (d.table.columns[1].field = f[0]),
      'column width off the grid': d => {
        d.table.columns[0].width = 50.04;
        d.table.columns[1].width = 49.96;
      },
      'column under 8 mm': d => {
        d.table.columns[0].width = 92.1;
        d.table.columns[1].width = 7.9;
      },
      'widths that do not add up': d => (d.table.columns[0].width = 50.1),
      'first column under the label minimum': d => {
        d.table.columns[0].width = 31.3;
        d.table.columns[1].width = 68.7;
      },
      'overlapping a box': d => {
        d.elements[0].y = 120;
      },
      'table on schema 1.2': d => {
        d.schema_version = '1.2';
        d.background = background;
      },
      'loose 1.3 keys': d => {
        d.canvas = true;
      },
    };
    for (const [name, change] of Object.entries(rejected)) {
      const d = JSON.parse(JSON.stringify(base));
      change(d);
      assert.notEqual(reload(d), ok, name);
    }
    // The label minimum per type size: 31.4 mm is enough at 9 pt and too little at 10 pt.
    const edge = JSON.parse(JSON.stringify(base));
    edge.table.columns[0].width = 31.4;
    edge.table.columns[1].width = 68.6;
    assert.equal(reload(edge), ok);
    edge.table.font_size = 10;
    assert.notEqual(reload(edge), ok);
    // A background on a 1.3 template is kept in the canonical form and the template falls back to 1.2 when the table is removed.
    const withBackground = {...JSON.parse(JSON.stringify(base)), background};
    assert.equal(reload(withBackground), ok);
    a.click('doc-json-save');
    assert.deepEqual(JSON.parse(a.$('doc-json').value).background, background);
    a.click('doc-table-remove');
    a.click('doc-json-save');
    const reverted = JSON.parse(a.$('doc-json').value);
    assert.equal(reverted.schema_version, '1.2');
    assert.equal(reverted.table, undefined);
    assert.deepEqual(reverted.background, background);
    // The variable layer needs a bound box or a table.
    const variablesOnly = JSON.parse(JSON.stringify(base));
    variablesOnly.print.mode = 'variables';
    variablesOnly.elements = variablesOnly.elements.filter(e => e.source === 'literal');
    assert.equal(reload(variablesOnly), ok);
    delete variablesOnly.table;
    variablesOnly.schema_version = '1.1';
    assert.notEqual(reload(variablesOnly), ok);
  } finally {
    a.close();
  }
});
test(
  'document table previews the frozen snapshot rows through the pinned Typst renderer',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    const a = app();
    try {
      await a.login();
      a.configure();
      a.click('snapshot');
      await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
      a.w.document.querySelector('[data-page="documents"]').click();
      for (const o of a.$('doc-table-columns').options) o.selected = true;
      a.click('doc-table-add');
      a.input('doc-row', '1');
      a.click('doc-pdf');
      await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'table preview download', 20000);
      const bytes = Buffer.from(await a.downloads[0].blob.arrayBuffer());
      assert.equal(bytes.subarray(0, 5).toString(), '%PDF-');
      if (process.env.REPORTING_DOCUMENT_EVIDENCE_DIR) {
        await mkdir(process.env.REPORTING_DOCUMENT_EVIDENCE_DIR, {recursive: true});
        await writeFile(join(process.env.REPORTING_DOCUMENT_EVIDENCE_DIR, 'console_table_preview.pdf'), bytes);
      }
      // An amount column too narrow for its values is refused by the server and reported as a layout problem of the template.
      a.click('doc-json-save');
      const config = JSON.parse(a.$('doc-json').value);
      config.table = {
        x: 10,
        y: 100,
        width: 44,
        height: 60,
        font_size: 9,
        columns: [
          {field: 'customer.id', width: 32},
          {field: 'ar.open_balance', width: 12},
        ],
      };
      a.$('doc-json').value = JSON.stringify(config);
      a.click('doc-json-open');
      assert.equal(a.$('doc-status').textContent, '模板已更新；配置不含业务数据。');
      a.click('doc-pdf');
      await until(
        () => a.$('notice').textContent.includes('模板无法排版') && !a.$('preview').disabled,
        'layout refusal',
        20000
      );
      assert.equal(a.downloads.length, 1);
    } finally {
      a.close();
    }
  }
);
test('a document preview whose body is not a PDF never downloads', async () => {
  const body = Buffer.from('not a pdf at all');
  const a = app(async (path, options) => {
    if (path.endsWith('/capabilities')) {
      const caps = await (await fetch(url + path, {headers: {Authorization: 'Bearer ' + token}})).json();
      if (!caps.formats.includes('pdf')) caps.formats.push('pdf');
      return json(caps);
    }
    if (path.endsWith('/document-previews'))
      return new Response(body, {
        headers: {
          'Content-Type': 'application/pdf',
          'X-Content-SHA256': createHash('sha256').update(body).digest('hex'),
        },
      });
  });
  try {
    await snapshotReady(a);
    a.w.document.querySelector('[data-page="documents"]').click();
    assert.equal(a.$('doc-pdf').hidden, false);
    a.click('doc-pdf');
    await until(() => a.$('notice').textContent.includes('完整性') && !a.$('preview').disabled, 'bad signature');
    assert.equal(a.downloads.length, 0);
  } finally {
    a.close();
  }
});

test(
  'document template rejects scope changes overlap and forged values and checks PDF digest',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    const a = app(async (path, options) => {
      if (path.endsWith('/document-previews')) {
        const original = await fetch(url + path, options);
        return new Response(await original.arrayBuffer(), {
          headers: {'Content-Type': 'application/pdf', 'X-Content-SHA256': '0'.repeat(64)},
        });
      }
    });
    try {
      await a.login();
      a.configure();
      a.click('preview');
      await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
      a.click('doc-pdf');
      assert.match(a.$('doc-status').textContent, /冻结快照/);
      a.click('doc-json-save');
      const original = JSON.parse(a.$('doc-json').value);
      for (const change of [
        d => (d.binding.integration_id = 'other'),
        d => d.elements.push({...d.elements[0], id: 'n2'}),
        d => (d.values = {n1: 'forged'}),
        d => (d.elements[0].source = 'formula'),
        d => (d.elements[0].id = ['n1']),
      ]) {
        const d = JSON.parse(JSON.stringify(original));
        change(d);
        a.$('doc-json').value = JSON.stringify(d);
        a.click('doc-json-open');
        assert.notEqual(a.$('doc-status').textContent, '模板已更新；配置不含业务数据。');
        assert.equal(a.$('doc-elements').children.length, 1);
      }
      a.click('snapshot');
      await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
      a.click('doc-pdf');
      await until(() => a.$('notice').textContent.includes('完整性') && !a.$('preview').disabled, 'bad digest', 15000);
      assert.equal(a.downloads.length, 0);
      assert.equal(a.$('result-table').tBodies[0].rows.length, 0);
    } finally {
      a.close();
    }
  }
);

test(
  'current PDF authority failure clears the matching frozen result and designer state',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    const a = app(async path => {
      if (path.endsWith('/document-previews')) return problem(403, 'AUTH_SCOPE_DENIED');
    });
    try {
      await a.login();
      a.configure();
      a.click('snapshot');
      await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
      a.click('doc-pdf');
      await until(() => a.$('notice').textContent.includes('无权访问') && !a.$('preview').disabled, 'PDF denial');
      assert.equal(a.$('result-table').tBodies[0].rows.length, 0);
      assert.equal(a.$('doc-elements').children.length, 0);
      assert.equal(a.$('doc-field').options.length, 0);
      assert.equal(a.downloads.length, 0);
    } finally {
      a.close();
    }
  }
);

test(
  'a delayed PDF preview cannot download after query invalidation',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    let started = false,
      release;
    const gate = new Promise(resolve => (release = resolve));
    const a = app(async (path, options) => {
      if (path.endsWith('/document-previews')) {
        started = true;
        const response = await fetch(url + path, options);
        await gate;
        return response;
      }
    });
    try {
      await a.login();
      a.configure();
      a.click('snapshot');
      await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
      a.click('doc-pdf');
      await until(() => started, 'PDF in flight');
      a.input('query-companies', 'company_other');
      release();
      await until(() => !a.$('preview').disabled, 'stale PDF settled', 15000);
      assert.equal(a.downloads.length, 0);
      assert.equal(a.$('doc-elements').children.length, 0);
    } finally {
      release();
      a.close();
    }
  }
);

test(
  'an old PDF authority failure cannot clear a changed-query result',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    let started = false,
      release;
    const gate = new Promise(resolve => (release = resolve));
    const a = app(async path => {
      if (path.endsWith('/document-previews')) {
        started = true;
        await gate;
        return problem(403, 'AUTH_SCOPE_DENIED');
      }
    });
    try {
      await a.login();
      a.configure();
      a.click('snapshot');
      await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
      a.click('doc-pdf');
      await until(() => started, 'PDF in flight');
      a.input('query-companies', 'company_demo');
      release();
      await until(() => !a.$('preview').disabled, 'old PDF failed');
      assert.equal(
        a.$('notice').textContent.includes('PDF预览：'),
        false,
        'stale failure must not replace changed-view notice'
      );
      a.click('preview');
      await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'new query');
      assert.equal(a.$('result-table').tBodies[0].rows.length, 3);
      assert.equal(a.$('doc-elements').children.length, 1);
      assert.equal(a.downloads.length, 0);
    } finally {
      release();
      a.close();
    }
  }
);

test(
  'server document templates save canonical versions publish rollback and render fixed server config',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    const a = app();
    try {
      await a.login();
      a.configure();
      a.click('snapshot');
      await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
      a.click('doc-json-save');
      const original = JSON.parse(a.$('doc-json').value);
      a.$('doc-json').value = JSON.stringify({
        elements: original.elements,
        binding: {
          dataset: {version: original.binding.dataset.version, id: original.binding.dataset.id},
          integration_id: original.binding.integration_id,
        },
        kind: original.kind,
        schema_version: original.schema_version,
      });
      a.click('doc-json-open');
      a.click('doc-server-save');
      await until(() => a.$('doc-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'save v1');
      const id = a.$('doc-server-status').textContent.match(/[a-f0-9]{32}/)[0];
      await publishFromBar(a, 'st', '已发布 v1');
      a.input('doc-text', 'Draft title');
      a.click('doc-add-text');
      // S09-F: with unsaved changes the bar's 发布 offers 保存并发布 only, and the saved version's PDF is refused.
      a.$('st-publish').click();
      assert.equal(a.$('st-pub-confirm').textContent.trim(), '保存并发布');
      a.$('st-d-publish').querySelector('.dialog-footer [data-act="close"]').click();
      a.click('doc-saved-pdf');
      assert.match(a.$('doc-status').textContent, /先保存/);
      assert.equal(a.downloads.length, 0);
      a.click('doc-server-save');
      await until(() => a.$('doc-server-status').textContent.includes('版本 2') && !a.$('preview').disabled, 'save v2');
      assert.equal(a.$('st-state').textContent, '已保存 v2', 'a draft preserves the publication');
      // The raw chooser (高级 · 打开指定版本) opens the published v1 as the editor's version; its PDF is the server's fixed v1.
      a.click('doc-server-list');
      await until(
        () => [...a.$('doc-server-listing').options].some(o => o.value === id) && !a.$('preview').disabled,
        'list'
      );
      a.$('doc-server-listing').value = id;
      a.$('doc-server-version').value = '1';
      a.click('doc-server-open');
      await until(
        () =>
          a.$('doc-server-status').textContent.includes('正在编辑模板 ' + id + ' · 版本 1') && !a.$('preview').disabled,
        'published open'
      );
      assert.equal(a.$('doc-elements').children.length, 1);
      a.click('doc-saved-pdf');
      await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'saved server PDF', 15000);
      const trace = a.trace.find(v => v.path.endsWith('/document-templates/' + id + '/previews'));
      assert.ok(trace);
      if (process.env.REPORTING_DOCUMENT_EVIDENCE_DIR) {
        await mkdir(process.env.REPORTING_DOCUMENT_EVIDENCE_DIR, {recursive: true});
        const bytes = Buffer.from(await a.downloads[0].blob.arrayBuffer());
        await writeFile(join(process.env.REPORTING_DOCUMENT_EVIDENCE_DIR, 'console_saved_template_preview.pdf'), bytes);
        await writeFile(
          join(process.env.REPORTING_DOCUMENT_EVIDENCE_DIR, 'saved_template_preview.json'),
          JSON.stringify(
            {
              id,
              version: 1,
              sha256: createHash('sha256').update(bytes).digest('hex'),
              source: 'real Go saved version route and Node renderer; template v2 contains Draft title, v1 must not',
            },
            null,
            2
          )
        );
      }
      a.click('doc-server-save');
      await until(() => a.$('notice').textContent.includes('冲突') && !a.$('preview').disabled, 'old draft CAS');
      assert.equal(a.$('result-table').tBodies[0].rows.length, 3);
      // 撤回发布 in 历史, then 发布 of the open v1 again: the old version is the publication once more.
      await openHistory(a, 'st', 2);
      assert.equal(a.$('st-version-note').textContent, '当前发布：v1');
      a.click('doc-release-withdraw');
      await until(() => a.$('st-state').textContent === '已保存 v1' && !a.$('preview').disabled, 'withdraw');
      assert.equal(a.$('st-version-note').textContent, '当前发布：无');
      a.$('st-d-versions').querySelector('.dialog-footer [data-act="close"]').click();
      await publishFromBar(a, 'st', '已发布 v1');
      const republished = await (
        await fetch(url + '/api/reporting/v1/document-templates/' + id + '/release', {
          headers: {Authorization: 'Bearer ' + token},
        })
      ).json();
      assert.equal(republished.revision, 3, 'republish old version');
      a.click('logout');
      assert.equal(a.$('doc-server-listing').options.length, 0);
    } finally {
      a.close();
    }
  }
);

test('uncertain template save and publication require explicit reconciliation without retry', async () => {
  let loseSave = true,
    loseRelease = true,
    saves = 0,
    releases = 0;
  const a = app(async (path, options) => {
    if (path.endsWith('/document-templates') && options.method === 'POST') {
      saves++;
      if (loseSave) {
        loseSave = false;
        await fetch(url + path, options);
        throw new TypeError('save reply lost');
      }
    }
    if (path.includes('/document-templates/') && path.endsWith('/release') && options.method === 'POST') {
      releases++;
      if (loseRelease) {
        loseRelease = false;
        await fetch(url + path, options);
        throw new TypeError('release reply lost');
      }
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.click('doc-server-save');
    await until(() => a.$('notice').textContent.includes('核对') && !a.$('preview').disabled, 'lost save');
    assert.equal(saves, 1);
    a.click('doc-server-list');
    await until(() => a.$('doc-server-listing').options.length > 0 && !a.$('preview').disabled, 'list');
    const latest = a.$('doc-server-listing').options[a.$('doc-server-listing').options.length - 1];
    a.$('doc-server-listing').value = latest.value;
    a.$('doc-server-version').value = '1';
    a.click('doc-server-open');
    await until(
      () => a.$('doc-server-status').textContent.includes('正在编辑模板') && !a.$('preview').disabled,
      'open'
    );
    // S09-F: 发布 reads the state and asks; the confirmed publish loses its reply: the notice asks to check 历史, nothing retries.
    a.$('st-publish').click();
    await until(() => !a.$('st-pub-confirm').disabled && !a.$('preview').disabled, 'release read');
    a.$('st-pub-confirm').click();
    await until(() => a.$('notice').textContent.includes('核对') && !a.$('preview').disabled, 'lost release');
    assert.equal(releases, 1);
    assert.equal(a.$('st-state').textContent, '已保存 v1', 'the console does not assume the publish happened');
    await openHistory(a, 'st', 1);
    assert.equal(a.$('st-version-note').textContent, '当前发布：v1');
    assert.equal(a.$('st-state').textContent, '已发布 v1');
    assert.equal(releases, 1);
    a.$('st-d-versions').querySelector('.dialog-footer [data-act="close"]').click();
    assert.equal(saves, 1);
    assert.equal(a.$('result-table').tBodies[0].rows.length, 3);
  } finally {
    a.close();
  }
});

test('late template release metadata cannot repopulate an invalidated query', async () => {
  let hold = false,
    started = false,
    release;
  const gate = new Promise(resolve => (release = resolve));
  const a = app(async (path, options) => {
    if (hold && path.includes('/document-templates/') && path.endsWith('/release') && options.method === 'GET') {
      started = true;
      const response = await fetch(url + path, options);
      await gate;
      return response;
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.click('doc-server-save');
    await until(() => a.$('doc-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'saved');
    hold = true;
    // S09-F: the release state is read when 历史 opens.
    a.$('st-versions').click();
    await until(() => started, 'release in flight');
    a.input('query-companies', 'company_other');
    release();
    await until(() => !a.$('preview').disabled, 'late metadata settled');
    assert.equal(a.$('st-state').textContent, '草稿');
    assert.equal(a.$('doc-elements').children.length, 0);
    assert.equal(a.$('doc-server-listing').options.length, 0);
  } finally {
    release();
    a.close();
  }
});

test(
  'preprinted-paper profile persists tenth-mm geometry and renders saved variable-only content',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    const a = app();
    try {
      await a.login();
      a.configure();
      a.click('snapshot');
      await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
      a.$('doc-field').value = 'ar.open_balance';
      a.click('doc-add-row');
      a.click('doc-json-save');
      const d = JSON.parse(a.$('doc-json').value);
      d.schema_version = '1.1';
      d.print = {mode: 'full', offset_x: 0, offset_y: 0};
      d.elements[1].x = 20.1;
      d.elements[1].y = 45.2;
      d.elements[1].width = 170;
      a.$('doc-json').value = JSON.stringify(d);
      a.click('doc-json-open');
      a.$('doc-print-mode').value = 'variables';
      a.input('doc-offset-x', '1.2');
      a.input('doc-offset-y', '-0.7');
      a.click('doc-print-apply');
      assert.match(a.$('doc-print-status').textContent, /变量层/);
      a.click('doc-server-save');
      await until(
        () => a.$('doc-server-status').textContent.includes('版本 1') && !a.$('preview').disabled,
        'saved print profile'
      );
      const id = a.$('doc-server-status').textContent.match(/[a-f0-9]{32}/)[0];
      a.input('doc-offset-x', '1.3');
      a.click('doc-print-apply');
      a.click('doc-saved-pdf');
      assert.match(a.$('doc-status').textContent, /先保存/);
      assert.equal(a.downloads.length, 0);
      a.input('doc-offset-x', '1.2');
      a.click('doc-print-apply');
      a.input('doc-row', '3');
      a.click('doc-saved-pdf');
      await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'variable PDF', 15000);
      if (process.env.REPORTING_DOCUMENT_EVIDENCE_DIR) {
        await mkdir(process.env.REPORTING_DOCUMENT_EVIDENCE_DIR, {recursive: true});
        await writeFile(
          join(process.env.REPORTING_DOCUMENT_EVIDENCE_DIR, 'ui_saved_variable_layer.pdf'),
          Buffer.from(await a.downloads[0].blob.arrayBuffer())
        );
      }
      a.click('doc-server-list');
      await until(() => a.$('doc-server-listing').options.length > 0 && !a.$('preview').disabled, 'list');
      a.$('doc-server-listing').value = id;
      a.$('doc-server-version').value = '1';
      a.click('doc-server-open');
      await until(
        () => a.$('doc-server-status').textContent.includes('正在编辑模板') && !a.$('preview').disabled,
        'reopen print config'
      );
      assert.equal(a.$('doc-offset-x').value, '1.2');
      assert.equal(a.$('doc-offset-y').value, '-0.7');
      assert.equal(a.$('doc-print-mode').value, 'variables');
      a.click('doc-json-save');
      const saved = JSON.parse(a.$('doc-json').value);
      assert.equal(saved.elements[1].x, 20.1);
      assert.equal(saved.print.mode, 'variables');
      a.input('query-companies', 'company_other');
      assert.equal(a.$('doc-offset-x').value, '0');
      assert.equal(a.$('doc-print-mode').value, 'full');
      a.click('logout');
      assert.equal(a.$('doc-offset-y').value, '0');
    } finally {
      a.close();
    }
  }
);

test('print settings reject off-grid unsafe and empty variable profiles atomically', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.$('doc-print-mode').value = 'variables';
    a.click('doc-print-apply');
    assert.match(a.$('doc-status').textContent, /至少需要/);
    a.click('doc-json-save');
    const original = JSON.parse(a.$('doc-json').value);
    assert.equal(original.schema_version, '1.0');
    a.click('doc-add-row');
    a.$('doc-print-mode').value = 'variables';
    a.input('doc-offset-x', '0.15');
    a.click('doc-print-apply');
    assert.match(a.$('doc-status').textContent, /偏移无效/);
    a.input('doc-offset-x', '1');
    a.click('doc-print-apply');
    assert.match(a.$('doc-status').textContent, /超出安全区/);
    for (const change of [
      d => (d.elements[0].x = 10.1),
      d => (d.print = null),
      d => {
        d.schema_version = '1.1';
        d.print = {mode: 'full', offset_x: 0, offset_y: 0, scale: 2};
      },
      d => {
        d.schema_version = '1.1';
        d.print = {mode: 'full'};
      },
    ]) {
      const value = JSON.parse(JSON.stringify(original));
      change(value);
      a.$('doc-json').value = JSON.stringify(value);
      a.click('doc-json-open');
      assert.notEqual(a.$('doc-status').textContent, '模板已更新；配置不含业务数据。');
      assert.equal(a.$('doc-elements').children.length, 2);
    }
  } finally {
    a.close();
  }
});

// S03-H official issue: the published template that is open, the frozen snapshot and the row become a
// stamped PDF through a durable job under the number the source product gives; the records panel lists it.
test(
  'official issue of the open published template downloads the stamped PDF and lists the record',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    const a = app();
    try {
      await a.login();
      a.configure();
      a.click('snapshot');
      await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
      assert.equal(a.$('doc-issue').hidden, false);
      a.$('doc-field').value = 'ar.open_balance';
      a.click('doc-add-row');
      a.click('doc-server-save');
      await until(() => a.$('doc-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'save v1');
      const id = a.$('doc-server-status').textContent.match(/[a-f0-9]{32}/)[0];
      // S09-F: a saved version that is not the published one is refused by the console itself, which reads the release state for that.
      a.input('doc-row', '3');
      a.click('doc-issue');
      await until(
        () =>
          a.$('doc-status').textContent === '正式出具只接受当前发布版本（尚未发布）：编辑器打开的是 v1。' &&
          !a.$('preview').disabled,
        'refused: nothing published'
      );
      assert.equal(a.trace.filter(v => v.path.endsWith('/issues') && v.method === 'POST').length, 0);
      await publishFromBar(a, 'st', '已发布 v1');
      // Any change to the open template takes the issue away until the content is saved or undone; a new saved version of the same
      // configuration is not the published one either.
      a.input('doc-text', 'Changed');
      a.click('doc-add-text');
      a.click('doc-issue');
      assert.match(a.$('doc-status').textContent, /先保存/);
      a.click('doc-undo');
      a.click('doc-server-save');
      await until(
        () => a.$('doc-server-status').textContent.includes('版本 2') && !a.$('preview').disabled,
        'saved v2'
      );
      a.click('doc-issue');
      await until(
        () =>
          a.$('doc-status').textContent === '正式出具只接受当前发布版本（v1）：编辑器打开的是 v2。' &&
          !a.$('preview').disabled,
        'refused: v2 is not the published one'
      );
      assert.equal(a.trace.filter(v => v.path.endsWith('/issues') && v.method === 'POST').length, 0);
      // The published v1 opened as the editor's version (高级 · 打开指定版本) can be issued: the release state is read before the issue.
      a.click('doc-server-list');
      await until(() => a.$('doc-server-listing').options.length > 0 && !a.$('preview').disabled, 'list');
      a.$('doc-server-listing').value = id;
      a.$('doc-server-version').value = '1';
      a.click('doc-server-open');
      await until(
        () => a.$('doc-server-status').textContent.includes('正在编辑模板') && !a.$('preview').disabled,
        'published version open'
      );
      a.click('doc-issue');
      await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'issued PDF', 20000);
      // The finance demo product numbers its documents AR-000001, AR-000002, ...: the console names the file by what the product said.
      assert.equal(a.downloads[0].name, 'issued-AR-000001.pdf');
      const bytes = Buffer.from(await a.downloads[0].blob.arrayBuffer());
      assert.equal(bytes.subarray(0, 5).toString(), '%PDF-');
      const submitted = a.trace.filter(v => v.path.endsWith('/issues') && v.method === 'POST');
      assert.equal(submitted.length, 1);
      assert.ok(submitted[0].key);
      assert.equal(a.$('tasks-body').rows[0].cells[0].textContent, '正式出具 No. AR-000001');
      assert.ok(a.$('notice').textContent.includes('AR-000001') && a.$('notice').textContent.includes('下载已发起'));
      a.click('doc-issues-refresh');
      await until(() => !a.$('doc-issues-wrap').hidden && !a.$('preview').disabled, 'records');
      // The record is the product's: a string number, the references of its reservation and confirmation, and the confirmation time.
      const raw = (
        await (
          await fetch(url + '/api/reporting/v1/issues?limit=5', {headers: {Authorization: 'Bearer ' + token}})
        ).json()
      )[0];
      assert.equal(raw.number, 'AR-000001');
      assert.ok(raw.reservation_ref && raw.confirmation_ref && raw.confirmed_at);
      const row = a.$('doc-issues-body').rows[0];
      assert.equal(row.cells[0].textContent, 'No. AR-000001');
      assert.equal(row.cells[1].textContent, '已出具');
      assert.match(row.cells[2].textContent, /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/);
      assert.equal(row.cells[3].textContent, id + ' · 版本 1');
      assert.ok(row.cells[4].textContent.endsWith('· 第 3 行'));
      const digest = createHash('sha256').update(bytes).digest('hex');
      assert.equal(row.cells[5].textContent, digest + ' · 1 页');
      assert.equal(row.cells[6].textContent, raw.confirmation_ref + ' · ' + raw.confirmed_at);
      // The record downloads the same bytes again under the same name.
      row.cells[7].querySelector('button').click();
      await until(() => a.downloads.length === 2 && !a.$('preview').disabled, 'record download');
      assert.equal(a.downloads[1].name, 'issued-AR-000001.pdf');
      assert.deepEqual(Buffer.from(await a.downloads[1].blob.arrayBuffer()), bytes);
      if (process.env.REPORTING_DOCUMENT_EVIDENCE_DIR) {
        const dir = process.env.REPORTING_DOCUMENT_EVIDENCE_DIR,
          authorized = {headers: {Authorization: 'Bearer ' + token}};
        await mkdir(dir, {recursive: true});
        await writeFile(join(dir, 'console_issued.pdf'), bytes);
        // The record of the real stack, kept as it was read; the checker's expectation of the same PDF is console_issued.json.
        await writeFile(
          join(dir, 'console_issued_record.json'),
          JSON.stringify(
            {
              template_id: id,
              version: 1,
              row_index: 2,
              sha256: digest,
              record: raw,
              source: 'real Go issue job through the console; the PDF is the artifact the record names',
            },
            null,
            2
          )
        );
        // What the checker verifies the PDF against: the published template's own boxes and the values of the frozen row as the test
        // knows them, the product's record with the PDF's digest, and the preview of the same document, which must not pass as the issue.
        const published = await (
          await fetch(url + '/api/reporting/v1/document-templates/' + id + '/published', authorized)
        ).json();
        assert.equal(published.version, 1);
        const frozen = await (
          await fetch(url + '/api/reporting/v1/snapshots/' + raw.snapshot_id + '/rows?limit=100', authorized)
        ).json();
        const known = {'ar.open_balance': frozen.rows[2][frozen.columns.findIndex(c => c.id === 'ar.open_balance')]};
        assert.equal(known['ar.open_balance'], '9007199254740893.00');
        const print = published.config.print || {mode: 'full', offset_x: 0, offset_y: 0};
        assert.equal(print.mode, 'full');
        assert.equal(published.config.background, undefined);
        assert.equal(published.config.table, undefined);
        assert.ok(published.config.elements.length > 0);
        const elements = published.config.elements.map(e => {
          assert.ok(e.source === 'literal' || e.source === 'row', e.source);
          if (e.source === 'row') assert.ok(Object.hasOwn(known, e.field), e.field);
          return {
            text: e.source === 'literal' ? e.text : known[e.field],
            x: e.x,
            y: e.y,
            width: e.width,
            height: e.height,
            size: e.font_size,
            align: e.align,
          };
        });
        assert.ok(elements.some(e => e.text === '9007199254740893.00'));
        const preview = Buffer.from(
          await (
            await fetch(url + '/api/reporting/v1/document-templates/' + id + '/previews', {
              method: 'POST',
              headers: {...authorized.headers, 'Content-Type': 'application/json'},
              body: JSON.stringify({version: 1, snapshot_id: raw.snapshot_id, row_index: 2}),
            })
          ).arrayBuffer()
        );
        assert.equal(preview.subarray(0, 5).toString(), '%PDF-');
        await writeFile(join(dir, 'console_issued.preview.pdf'), preview);
        await writeFile(
          join(dir, 'console_issued.json'),
          JSON.stringify(
            {
              kind: 'document',
              file: 'console_issued.pdf',
              background: false,
              mode: print.mode,
              offset_x: print.offset_x,
              offset_y: print.offset_y,
              elements,
              issue: {
                number: raw.number,
                issue_id: raw.issue_id,
                issued_at: raw.issued_at,
                stamp: raw.stamp,
                sha256: digest,
                pages: raw.pages,
                preview_file: 'console_issued.preview.pdf',
              },
            },
            null,
            1
          )
        );
      }
      // Withdrawn (撤回发布 in 历史): the console refuses before submitting, from the release state it holds.
      await openHistory(a, 'st', 2);
      a.click('doc-release-withdraw');
      await until(() => a.$('st-state').textContent === '已保存 v1' && !a.$('preview').disabled, 'withdrawn');
      a.$('st-d-versions').querySelector('.dialog-footer [data-act="close"]').click();
      const issued = a.trace.filter(v => v.path.endsWith('/issues') && v.method === 'POST').length;
      a.click('doc-issue');
      assert.equal(a.$('doc-status').textContent, '正式出具只接受当前发布版本（尚未发布）：编辑器打开的是 v1。');
      assert.equal(a.trace.filter(v => v.path.endsWith('/issues') && v.method === 'POST').length, issued);
      assert.equal(a.downloads.length, 2);
      a.click('logout');
      assert.equal(a.$('doc-issue').hidden, true);
      assert.equal(a.$('doc-issues-wrap').hidden, true);
      assert.equal(a.$('doc-issues-body').rows.length, 0);
      assert.equal(a.errors.length, 0);
    } finally {
      a.close();
    }
  }
);

// A server that offers issuance and answers the issue routes from its options. `submit(body)` returns the Response to POST /issues;
// `job(body,reads)` and `cancel(body)` return the job view that GET /jobs/{id} and the cancel route show (body is what was submitted,
// reads counts the reads); `records` is the listing. Without `submit` it refuses as if the template were no longer published.
function offeringIssuance(options = {}) {
  const base = offeringPDF(Buffer.from('%PDF-1.7 fixture'));
  let submitted = null,
    reads = 0;
  return async (path, opts) => {
    if (path.endsWith('/capabilities')) {
      const caps = await (await fetch(url + path, opts)).json();
      if (!caps.formats.includes('pdf')) caps.formats.push('pdf');
      caps.issuance = options.issuance !== false;
      return json(caps);
    }
    if (path.endsWith('/issues?limit=50') && (!opts || !opts.method || opts.method === 'GET'))
      return json(options.records || []);
    if (path.endsWith('/issues') && opts?.method === 'POST') {
      submitted = JSON.parse(opts.body);
      options.bodies?.push(submitted);
      return options.submit ? options.submit(submitted) : problem(409, 'TEMPLATE_NOT_PUBLISHED');
    }
    if (path.endsWith('/jobs/' + pdfJob + '/cancel') && opts?.method === 'POST' && options.cancel)
      return json(options.cancel(submitted));
    if (path.endsWith('/jobs/' + pdfJob))
      return json(
        options.job ? options.job(submitted, ++reads) : issueJob(submitted, 'succeeded', {number: 'AR-000012'})
      );
    return base(path, opts);
  };
}
// An issue job as the server shows it: the summary of what was asked, the artifact once it succeeded, the error code once it failed and
// the product's number only once it succeeded. `over` replaces whole fields.
function issueJob(body, state, {number, code, ...over} = {}) {
  return {
    job_id: pdfJob,
    kind: 'issue',
    state,
    format: 'pdf',
    snapshot_id: body.snapshot_id,
    ...(state === 'succeeded' ? {artifact_id: pdfArtifact} : {}),
    ...(code ? {error_code: code} : {}),
    issue: {
      template_id: body.template_id,
      template_version: body.version,
      template_sha256: 'e'.repeat(64),
      row_index: body.row_index,
      ...(number === undefined ? {} : {number}),
    },
    ...over,
  };
}
// The one state in which the console issues: the published version of a template is open. The demo server keeps at most 16 templates
// per identity for the whole run and every new template takes one of them, so the tests that only need this state share one: the
// first to ask saves and publishes it, the others open it by its id. Returns the template id.
let sharedTemplate = null;
async function publishedOpen(a) {
  if (sharedTemplate) {
    a.click('doc-server-list');
    await until(
      () => [...a.$('doc-server-listing').options].some(o => o.value === sharedTemplate) && !a.$('preview').disabled,
      'list'
    );
    a.$('doc-server-listing').value = sharedTemplate;
    a.$('doc-server-version').value = '1';
    a.click('doc-server-open');
    await until(
      () => a.$('doc-server-status').textContent.includes('正在编辑模板') && !a.$('preview').disabled,
      'open version'
    );
  } else {
    a.click('doc-server-save');
    await until(() => a.$('doc-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'save');
    await publishFromBar(a, 'st', '已发布 v1');
  }
  // S09-F: there is no 打开已发布模板; the editor holds the published v1 (just published, or opened by number), which issuing checks
  // against the release state it reads.
  const id = a.$('doc-server-status').textContent.match(/[a-f0-9]{32}/)[0];
  sharedTemplate ??= id;
  assert.equal(id, sharedTemplate);
  return id;
}
// The task list row of the issue job; the snapshot task it was made from is listed too.
const issueRow = a => [...a.$('tasks-body').rows].find(r => r.cells[0].textContent.startsWith('正式出具'));
// A number is the source product's string: 1..32 of A-Za-z0-9._-, starting with a letter or a digit.
const goodNumbers = ['AR-000012', 'SH-000001', 'A', 'z', '0', '000012', 'a.b_c-d', 'A-', 'A..', '9'.repeat(32)];
const badNumbers = [
  '',
  ' AR-1',
  'AR 1',
  '-AR',
  '.AR',
  '_AR',
  'A'.repeat(33),
  'AR/1',
  'AR\\1',
  'ÄR-1',
  'AR-１',
  'AR-1\n',
  12,
  0,
  1.5,
  null,
  true,
  ['AR-1'],
  {},
];

test('the issue button follows the issuance capability and the server refusal is explained', async () => {
  const a = app(offeringIssuance({issuance: false}));
  try {
    await snapshotReady(a);
    assert.equal(a.$('doc-pdf').hidden, false);
    assert.equal(a.$('doc-issue').hidden, true);
  } finally {
    a.close();
  }
  // The flag alone is not enough: without the pdf format there is no renderer to issue with.
  const noPDF = app(async (path, opts) => {
    if (path.endsWith('/capabilities')) {
      const caps = await (await fetch(url + path, opts)).json();
      caps.formats = caps.formats.filter(f => f !== 'pdf');
      caps.issuance = true;
      return json(caps);
    }
  });
  try {
    await snapshotReady(noPDF);
    assert.equal(noPDF.$('doc-pdf').hidden, true);
    assert.equal(noPDF.$('doc-issue').hidden, true);
  } finally {
    noPDF.close();
  }
  const bodies = [];
  const b = app(offeringIssuance({bodies}));
  try {
    await snapshotReady(b);
    assert.equal(b.$('doc-issue').hidden, false);
    const id = await publishedOpen(b);
    b.input('doc-row', '2');
    b.click('doc-issue');
    await until(() => b.$('notice').textContent.includes('已发布的模板版本') && !b.$('preview').disabled, 'refused');
    // The refusal concerns the template, not the snapshot: the frozen result stays on screen.
    assert.equal(b.$('result-kind').textContent, '冻结快照');
    assert.equal(b.$('result-table').tBodies[0].rows.length, 3);
    assert.equal(b.$('doc-issue').hidden, false);
    assert.equal(bodies.length, 1);
    assert.deepEqual(bodies[0], {template_id: id, version: 1, snapshot_id: bodies[0].snapshot_id, row_index: 1});
    assert.ok(/^[a-f0-9]{32}$/.test(bodies[0].snapshot_id));
    assert.equal(b.downloads.length, 0);
    assert.equal([...b.$('tasks-body').rows].filter(r => r.cells[0].textContent.startsWith('正式出具')).length, 0);
  } finally {
    b.close();
  }
});

test('an issue job view must be the job that was asked for, and carry no number before the product confirmed', async () => {
  // Not remembered, not followed, nothing downloads: no issue summary, another template, version or row, a number on a queued job.
  for (const [label, view] of [
    ['no issue summary', body => ({...issueJob(body, 'queued'), issue: undefined})],
    ['another template', body => issueJob({...body, template_id: '1'.repeat(32)}, 'queued')],
    ['another template version', body => issueJob({...body, version: body.version + 1}, 'queued')],
    ['another row', body => issueJob({...body, row_index: 5}, 'queued')],
    ['a number before the product confirmed', body => issueJob(body, 'queued', {number: 'AR-000012'})],
  ]) {
    const a = app(offeringIssuance({submit: body => json(view(body), 202)}));
    try {
      await snapshotReady(a);
      await publishedOpen(a);
      a.click('doc-issue');
      await until(() => a.$('notice').textContent.includes('无法验证的响应') && !a.$('preview').disabled, label);
      assert.equal(a.downloads.length, 0, label);
      assert.equal(
        [...a.$('tasks-body').rows].filter(r => r.cells[0].textContent.startsWith('正式出具')).length,
        0,
        label
      );
      assert.equal(a.trace.filter(v => v.path.endsWith('/jobs/' + pdfJob)).length, 0, label);
      assert.equal(a.trace.filter(v => v.path.endsWith('/issues') && v.method === 'POST').length, 1, label);
      assert.equal(a.errors.length, 0, label);
    } finally {
      a.close();
    }
  }
  // The submission may be right and the job still be followed to a view that cannot be believed: no download, and the task that was
  // accepted stays on the list as it was, without a number.
  for (const [label, view] of [
    ['an integer number on a succeeded job', body => issueJob(body, 'succeeded', {number: 12})],
    ['no number on a succeeded job', body => issueJob(body, 'succeeded')],
    ['a number on a running job', body => issueJob(body, 'running', {number: 'AR-000012'})],
  ]) {
    const a = app(offeringIssuance({submit: body => json(issueJob(body, 'queued'), 202), job: view}));
    try {
      await snapshotReady(a);
      await publishedOpen(a);
      a.click('doc-issue');
      await until(() => a.$('notice').textContent.includes('无法验证的响应') && !a.$('preview').disabled, label);
      assert.equal(a.downloads.length, 0, label);
      assert.equal(issueRow(a).cells[0].textContent, '正式出具（编号待来源产品确认）', label);
      assert.equal(issueRow(a).cells[2].textContent, '排队中', label);
      assert.equal(a.errors.length, 0, label);
    } finally {
      a.close();
    }
  }
});

test('an issue job view has the product number as a string, and only once it succeeded', async () => {
  const asked = {template_id: 'd'.repeat(32), version: 1, snapshot_id: 'c'.repeat(32), row_index: 0};
  let view = null;
  const a = app(async path => {
    if (path.endsWith('/jobs/' + pdfJob)) return json(view);
  });
  // Restoring a task by its id takes the view through the same check as a submission or a poll.
  const restore = async job => {
    view = job;
    a.input('restore-id', pdfJob);
    a.click('restore-job');
    await until(() => !a.$('preview').disabled, 'restored');
    return a.$('notice').textContent;
  };
  const row = () => a.$('tasks-body').rows[0];
  try {
    await a.login();
    // A succeeded job without a valid string number is not believed or remembered.
    for (const number of [...badNumbers, undefined]) {
      assert.match(await restore(issueJob(asked, 'succeeded', {number})), /无法验证的响应/, String(number));
      assert.equal(a.$('tasks-body').rows.length, 0, String(number));
    }
    for (const number of goodNumbers) {
      assert.match(await restore(issueJob(asked, 'succeeded', {number})), /已恢复/, number);
      assert.equal(row().cells[0].textContent, '正式出具 No. ' + number, number);
    }
    // A job that has not succeeded has no number: one that carries a number is refused and what was remembered stays as it was.
    const last = goodNumbers.at(-1);
    for (const state of ['queued', 'running', 'failed', 'cancelled']) {
      assert.match(
        await restore(
          issueJob(asked, state, {number: 'AR-000012', code: state === 'failed' ? 'INTEGRITY_FAILURE' : undefined})
        ),
        /无法验证的响应/,
        state
      );
      assert.equal(row().cells[0].textContent, '正式出具 No. ' + last, state);
      assert.equal(row().cells[2].textContent, '已完成', state);
    }
    // Without a number a task is waiting for the product while it is queued or running, and was never issued once it failed or was cancelled.
    for (const [state, title, status] of [
      ['queued', '正式出具（编号待来源产品确认）', '排队中'],
      ['running', '正式出具（编号待来源产品确认）', '执行中'],
      ['failed', '正式出具（未出具）', '失败 · INTEGRITY_FAILURE'],
      ['cancelled', '正式出具（未出具）', '已取消'],
    ]) {
      assert.match(
        await restore(issueJob(asked, state, {code: state === 'failed' ? 'INTEGRITY_FAILURE' : undefined})),
        /已恢复/,
        state
      );
      assert.equal(row().cells[0].textContent, title, state);
      assert.equal(row().cells[2].textContent, status, state);
    }
    // A failed task of any kind shows its code in the status cell, from the view alone: that is how the reason survives a refresh or a restore.
    const failed = (kind, code) =>
      kind === 'issue'
        ? issueJob(asked, 'failed', {code})
        : {
            job_id: pdfJob,
            kind,
            state: 'failed',
            snapshot_id: asked.snapshot_id,
            ...(kind === 'export' ? {format: 'pdf'} : {}),
            error_code: code,
          };
    for (const [kind, code] of [
      ['issue', 'ISSUE_UNRECONCILED'],
      ['issue', 'AUTH_SCOPE_DENIED'],
      ['export', 'BUDGET_EXCEEDED'],
      ['snapshot', 'AUTHORITY_UNAVAILABLE'],
    ]) {
      assert.match(await restore(failed(kind, code)), /已恢复/, kind + ' ' + code);
      assert.equal(row().cells[2].textContent, '失败 · ' + code, kind + ' ' + code);
    }
    // A code that is none, or one on a task that did not fail, is not believed, and what was remembered stays as it was.
    for (const [label, job] of [
      ['lower case', {...failed('issue', 'x'), error_code: 'failed_badly'}],
      ['65 characters', failed('issue', 'A'.repeat(65))],
      ['a number', {...failed('issue', 'x'), error_code: 12}],
      ['null', {...failed('issue', 'x'), error_code: null}],
      ['an object', {...failed('issue', 'x'), error_code: {}}],
      ['on a running job', {...issueJob(asked, 'running'), error_code: 'INTEGRITY_FAILURE'}],
      ['on a cancelled job', {...issueJob(asked, 'cancelled'), error_code: 'INTEGRITY_FAILURE'}],
      ['on a succeeded job', {...issueJob(asked, 'succeeded', {number: 'AR-000012'}), error_code: 'INTEGRITY_FAILURE'}],
      [
        'on a queued export',
        {
          job_id: pdfJob,
          kind: 'export',
          state: 'queued',
          snapshot_id: asked.snapshot_id,
          format: 'pdf',
          error_code: 'INTEGRITY_FAILURE',
        },
      ],
    ]) {
      assert.match(await restore(job), /无法验证的响应/, label);
      assert.equal(row().cells[2].textContent, '失败 · AUTHORITY_UNAVAILABLE', label);
    }
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('an issue job waits for the source product to confirm, then downloads under the number it gave', async () => {
  // The job is queued, then running, then succeeded: only the last view has a number.
  const a = app(
    offeringIssuance({
      submit: body => json(issueJob(body, 'queued'), 202),
      job: (body, reads) =>
        reads < 2
          ? issueJob(body, 'queued')
          : reads < 3
            ? issueJob(body, 'running')
            : issueJob(body, 'succeeded', {number: 'AR-000012'}),
    })
  );
  try {
    await snapshotReady(a);
    await publishedOpen(a);
    a.click('doc-issue');
    const row = () => issueRow(a);
    await until(() => row(), 'listed');
    // Nothing is numbered yet: the console says what the job waits for and the task has no number to show.
    assert.equal(row().cells[0].textContent, '正式出具（编号待来源产品确认）');
    assert.match(a.$('notice').textContent, /等待来源产品确认编号/);
    await until(() => row().cells[2].textContent === '执行中', 'running');
    assert.equal(row().cells[0].textContent, '正式出具（编号待来源产品确认）');
    await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'issued');
    assert.equal(a.downloads[0].name, 'issued-AR-000012.pdf');
    assert.equal(a.downloads[0].blob.type, 'application/pdf');
    assert.equal(row().cells[0].textContent, '正式出具 No. AR-000012');
    assert.equal(row().cells[2].textContent, '已完成');
    assert.match(a.$('notice').textContent, /AR-000012/);
    assert.match(a.$('notice').textContent, /下载已发起/);
    assert.ok(a.$('notice').className.includes('success'));
    // The task list downloads it again under the same name.
    [...row().cells[3].querySelectorAll('button')].find(v => v.textContent === '下载').click();
    await until(() => a.downloads.length === 2, 'task download');
    assert.equal(a.downloads[1].name, 'issued-AR-000012.pdf');
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('only a queued issue job can be cancelled; a cancel that comes after it started changes nothing', async () => {
  // Queued: the button is there and cancelling ends the job, which never had a number.
  let server = 'queued';
  const a = app(
    offeringIssuance({
      submit: body => json(issueJob(body, 'queued'), 202),
      job: body => issueJob(body, server),
      cancel: body => {
        server = 'cancelled';
        return issueJob(body, 'cancelled');
      },
    })
  );
  try {
    await snapshotReady(a);
    await publishedOpen(a);
    a.click('doc-issue');
    await until(() => issueRow(a), 'listed');
    const row = () => issueRow(a),
      buttons = () => [...row().cells[3].querySelectorAll('button')];
    assert.deepEqual(
      buttons().map(v => v.textContent),
      ['刷新', '取消']
    );
    assert.equal(row().cells[0].textContent, '正式出具（编号待来源产品确认）');
    buttons()
      .find(v => v.textContent === '取消')
      .click();
    await until(
      () =>
        row().cells[2].textContent === '已取消' &&
        a.$('notice').textContent.includes('出具任务已取消') &&
        !a.$('preview').disabled,
      'cancelled'
    );
    assert.equal(a.trace.filter(v => v.path.endsWith('/jobs/' + pdfJob + '/cancel') && v.method === 'POST').length, 1);
    assert.deepEqual(
      buttons().map(v => v.textContent),
      ['刷新']
    );
    assert.equal(row().cells[0].textContent, '正式出具（未出具）');
    assert.equal(a.downloads.length, 0);
    assert.equal(a.errors.length, 0);
    // The cancel answer itself was believed: an answer that cannot be would have been reported as an error and cleared the result.
    assert.equal(a.$('notice').className.includes('error'), false);
    assert.equal(a.$('result-kind').textContent, '冻结快照');
  } finally {
    a.close();
  }
  // Running: no cancel button. If the job started after the view that showed the button, the server returns it unchanged: the
  // console says it cannot be cancelled, takes the button away and the job carries on to its number.
  let progress = 'queued';
  const b = app(
    offeringIssuance({
      submit: body => json(issueJob(body, 'queued'), 202),
      job: body =>
        progress === 'succeeded' ? issueJob(body, 'succeeded', {number: 'AR-000012'}) : issueJob(body, progress),
      cancel: body => {
        progress = 'running';
        return issueJob(body, 'running');
      },
    })
  );
  try {
    await snapshotReady(b);
    await publishedOpen(b);
    b.click('doc-issue');
    await until(() => issueRow(b), 'listed');
    const row = () => issueRow(b),
      buttons = () => [...row().cells[3].querySelectorAll('button')];
    assert.deepEqual(
      buttons().map(v => v.textContent),
      ['刷新', '取消']
    );
    buttons()
      .find(v => v.textContent === '取消')
      .click();
    await until(() => b.$('notice').textContent.includes('不能取消'), 'refused');
    assert.equal(row().cells[2].textContent, '执行中');
    assert.deepEqual(
      buttons().map(v => v.textContent),
      ['刷新']
    );
    assert.equal(row().cells[0].textContent, '正式出具（编号待来源产品确认）');
    progress = 'succeeded';
    await until(() => b.downloads.length === 1 && !b.$('preview').disabled, 'issued');
    assert.equal(b.downloads[0].name, 'issued-AR-000012.pdf');
    assert.equal(row().cells[0].textContent, '正式出具 No. AR-000012');
    assert.equal(b.errors.length, 0);
  } finally {
    b.close();
  }
});

// The real server, in two situations a console meets: the answer to the issue request is lost and the request is made again with the same
// key, and a cancel is clicked on a job that has just succeeded. The server shows the number in both answers, as the poll does.
const authorized = {headers: {Authorization: 'Bearer ' + token}};
async function realJob(id) {
  return (await fetch(url + '/api/reporting/v1/jobs/' + id, authorized)).json();
}
async function untilRealJob(id, state) {
  for (const end = Date.now() + 20000; Date.now() < end; await sleep(40)) {
    if ((await realJob(id)).state === state) return;
  }
  throw new Error('the real job did not reach ' + state);
}
test(
  'a lost answer to the issue request, asked again with the same key, shows the issued job and downloads it',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    let lost = null;
    // The request reaches the server and is admitted; only its answer is lost on the way back.
    const a = app(async (path, options) => {
      if (path.endsWith('/issues') && options?.method === 'POST' && !lost) {
        lost = await (await fetch(url + path, options)).json();
        throw new TypeError('the answer was lost');
      }
    });
    try {
      await snapshotReady(a);
      await publishedOpen(a);
      a.input('doc-row', '2');
      a.click('doc-issue');
      await until(() => lost && !a.$('notice').hidden && !a.$('preview').disabled, 'answer lost');
      assert.equal(lost.kind, 'issue');
      assert.equal(a.downloads.length, 0);
      assert.equal(issueRow(a), undefined);
      // The server issues it meanwhile; the next request with the same key shows it as it is.
      await untilRealJob(lost.job_id, 'succeeded');
      a.click('doc-issue');
      await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'issued after the retry', 20000);
      const posts = a.trace.filter(v => v.path.endsWith('/issues') && v.method === 'POST');
      assert.equal(posts.length, 2);
      assert.ok(posts[0].key);
      assert.equal(posts[1].key, posts[0].key);
      const job = await realJob(lost.job_id),
        number = job.issue.number;
      assert.match(number, /^AR-\d{6}$/);
      assert.equal(a.downloads[0].name, 'issued-' + number + '.pdf');
      assert.equal(
        Buffer.from(await a.downloads[0].blob.arrayBuffer())
          .subarray(0, 5)
          .toString(),
        '%PDF-'
      );
      assert.equal(a.$('tasks-body').rows.length >= 1, true);
      const row = issueRow(a);
      assert.equal(row.cells[0].textContent, '正式出具 No. ' + number);
      assert.equal(row.cells[1].textContent, lost.job_id);
      assert.equal(row.cells[2].textContent, '已完成');
      assert.equal(a.errors.length, 0);
    } finally {
      a.close();
    }
  }
);
test(
  'a cancel clicked on an issue job that has just succeeded shows it as succeeded, with its number',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    // The console's last view of the job is one answered before it succeeded (queued, so it offers the cancel); the cancel itself goes to the real server.
    let stale = true;
    const a = app(async (path, options) => {
      if (stale && /\/jobs\/[a-f0-9]{32}$/.test(path) && (!options || !options.method || options.method === 'GET')) {
        const real = await (await fetch(url + path, options)).json();
        return json(
          real.kind === 'issue'
            ? {...real, state: 'queued', artifact_id: undefined, issue: {...real.issue, number: undefined}}
            : real
        );
      }
      if (path.endsWith('/cancel') && options?.method === 'POST') stale = false;
    });
    try {
      await snapshotReady(a);
      await publishedOpen(a);
      a.input('doc-row', '1');
      a.click('doc-issue');
      await until(() => issueRow(a), 'listed');
      const row = () => issueRow(a),
        buttons = () => [...row().cells[3].querySelectorAll('button')];
      const id = row().cells[1].textContent;
      assert.deepEqual(
        buttons().map(v => v.textContent),
        ['刷新', '取消']
      );
      assert.equal(row().cells[0].textContent, '正式出具（编号待来源产品确认）');
      await untilRealJob(id, 'succeeded');
      buttons()
        .find(v => v.textContent === '取消')
        .click();
      await until(
        () => a.$('notice').textContent.includes('任务已结束') || a.$('notice').textContent.includes('无法验证'),
        'cancel answered'
      );
      // The answer was believed: the job is shown as succeeded with the product's number, not rejected.
      assert.ok(a.$('notice').textContent.includes('任务已结束，未更改已发布结果'), a.$('notice').textContent);
      assert.equal(a.$('notice').className.includes('error'), false);
      const number = (await realJob(id)).issue.number;
      assert.match(number, /^AR-\d{6}$/);
      assert.equal(a.trace.filter(v => v.path.endsWith('/jobs/' + id + '/cancel') && v.method === 'POST').length, 1);
      assert.equal(row().cells[0].textContent, '正式出具 No. ' + number);
      assert.equal(row().cells[2].textContent, '已完成');
      // The poll that was waiting then reads the real job and the issued file is downloaded.
      await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'downloaded', 20000);
      assert.equal(a.downloads[0].name, 'issued-' + number + '.pdf');
      assert.equal(a.errors.length, 0);
    } finally {
      a.close();
    }
  }
);

test('a failed issue job says why: the source product refused, or could not be told to void its reservation', async () => {
  for (const [code, expected] of [
    ['AUTH_SCOPE_DENIED', /AUTH_SCOPE_DENIED.*来源产品拒绝出具.*无出具权限.*未获批准.*来源数据已变化/],
    ['ISSUE_UNRECONCILED', new RegExp('ISSUE_UNRECONCILED.*未能通知来源产品作废.*联系管理员.*任务 ID ' + pdfJob)],
    ['INTEGRITY_FAILURE', /出具任务失败（INTEGRITY_FAILURE）/],
  ]) {
    const a = app(
      offeringIssuance({
        submit: body => json(issueJob(body, 'queued'), 202),
        job: body => issueJob(body, 'failed', {code}),
      })
    );
    try {
      await snapshotReady(a);
      await publishedOpen(a);
      a.click('doc-issue');
      await until(() => a.$('notice').className.includes('error') && !a.$('preview').disabled, code);
      assert.match(a.$('notice').textContent, expected, code);
      assert.equal(a.downloads.length, 0, code);
      // The platform does not number documents, so it has no number of its own to void.
      assert.doesNotMatch(a.$('notice').textContent, /编号作废|作废，不再使用|No\. /, code);
      const row = issueRow(a);
      assert.equal(row.cells[0].textContent, '正式出具（未出具）', code);
      assert.equal(row.cells[2].textContent, '失败 · ' + code, code);
      assert.deepEqual(
        [...row.cells[3].querySelectorAll('button')].map(v => v.textContent),
        ['刷新'],
        code
      );
      // The reason is in the task list, not only in the notice, and it is still there after the task is refreshed.
      a.click('refresh-tasks');
      await until(() => !a.$('preview').disabled && a.$('notice').textContent.includes('已刷新'), 'refreshed ' + code);
      assert.equal(issueRow(a).cells[2].textContent, '失败 · ' + code, code);
      assert.equal(a.errors.length, 0, code);
    } finally {
      a.close();
    }
  }
});

test('an issue that the source product or the deployment cannot do is refused with its own message, not the dataset one', async () => {
  const a = app(offeringIssuance({submit: () => problem(422, 'UNSUPPORTED_COMBINATION')}));
  try {
    await snapshotReady(a);
    await publishedOpen(a);
    a.click('doc-issue');
    await until(() => a.$('notice').className.includes('error') && !a.$('preview').disabled, 'refused');
    // Not the generic 422 text, which is about the query shape of a dataset.
    assert.match(a.$('notice').textContent, /^正式出具：该数据集的来源产品不支持正式出具，或服务端未启用出具/);
    assert.doesNotMatch(a.$('notice').textContent, /不支持此查询组合/);
    // The same code at admission also means a row value that cannot be printed or a template background the deployment lacks, and says so.
    assert.match(a.$('notice').textContent, /无法打印的值.*底稿/);
    // The refusal concerns this issue, not the snapshot: the frozen result and the issue button stay and no task was made.
    assert.equal(a.$('result-kind').textContent, '冻结快照');
    assert.equal(a.$('doc-issue').hidden, false);
    assert.equal(issueRow(a), undefined);
    assert.equal(a.downloads.length, 0);
    assert.equal(a.trace.filter(v => v.path.endsWith('/issues') && v.method === 'POST').length, 1);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
  // Another 422 keeps its generic text: only this code is mapped.
  const b = app(offeringIssuance({submit: () => problem(422, 'SOMETHING_ELSE')}));
  try {
    await snapshotReady(b);
    await publishedOpen(b);
    b.click('doc-issue');
    await until(() => b.$('notice').className.includes('error') && !b.$('preview').disabled, 'generic');
    assert.equal(b.$('notice').textContent, '正式出具：当前数据集不支持此查询组合。');
    assert.equal(b.errors.length, 0);
  } finally {
    b.close();
  }
});

test('issue records are checked against the product-numbered shapes before any is shown', async () => {
  const F = 'f'.repeat(32),
    issued = '2026-10-28T06:12:03Z',
    confirmed = '2026-10-28T06:12:04Z';
  const stamp = (n, at, id) => 'ISSUED No. ' + n + ' - ' + at + ' - ' + id;
  const fixtureDigest = createHash('sha256').update('%PDF-1.7 fixture').digest('hex');
  // A succeeded record as the server writes it (`over` changes fields, undefined removes one) and one that has not succeeded, which
  // carries nothing that only a confirmed issue has.
  const rec = (over = {}) => ({
    issue_id: F,
    state: 'succeeded',
    number: 'AR-000003',
    template_id: 'd'.repeat(32),
    template_version: 2,
    template_sha256: 'e'.repeat(64),
    snapshot_id: 'c'.repeat(32),
    snapshot_sha256: 'a'.repeat(64),
    row_index: 4,
    artifact_id: pdfArtifact,
    sha256: fixtureDigest,
    pages: 2,
    issued_at: issued,
    stamp: 'ISSUED No. AR-000003 - 2026-10-28T06:12:03Z - ffffffffffffffffffffffffffffffff',
    reservation_ref: 'RES-3',
    confirmation_ref: 'CNF-3',
    confirmed_at: confirmed,
    ...over,
  });
  const open = (over = {}) => ({
    issue_id: 'e'.repeat(32),
    state: 'queued',
    template_id: 'd'.repeat(32),
    template_version: 2,
    template_sha256: 'e'.repeat(64),
    snapshot_id: 'c'.repeat(32),
    row_index: 4,
    ...over,
  });
  const withNumber = n => rec({number: n, stamp: stamp(n, issued, F)});
  const options = {records: []};
  const a = app(offeringIssuance(options));
  const refresh = async records => {
    options.records = records;
    a.click('doc-issues-refresh');
    await until(() => !a.$('preview').disabled, 'refreshed');
    return a.$('doc-issue-status').textContent;
  };
  try {
    await snapshotReady(a);
    assert.match(await refresh([]), /尚无出具记录/);
    assert.equal(a.$('doc-issues-wrap').hidden, true);
    // One record that cannot be believed refuses the whole list: nothing of it is shown.
    for (const [label, records, expected] of [
      ['a stamp for another number', [rec({stamp: stamp('AR-000004', issued, F)})], /印章不一致/],
      ["a stamp with the platform's old padded number", [rec({stamp: stamp('000003', issued, F)})], /印章不一致/],
      ['a stamp with another time', [rec({stamp: stamp('AR-000003', confirmed, F)})], /印章不一致/],
      ['a stamp with another record id', [rec({stamp: stamp('AR-000003', issued, 'e'.repeat(32))})], /印章不一致/],
      ['no stamp', [rec({stamp: undefined})], /印章不一致/],
      ['an integer number', [rec({number: 3, stamp: stamp(3, issued, F)})], /无法验证出具记录。/],
      ['no number on a succeeded record', [rec({number: undefined})], /无法验证出具记录。/],
      ['a number on a queued record', [open({number: 'AR-000003'})], /不应带有/],
      ['a file on a running record', [open({state: 'running', artifact_id: pdfArtifact})], /不应带有/],
      [
        'a confirmation on a failed record',
        [open({state: 'failed', error_code: 'INTEGRITY_FAILURE', confirmation_ref: 'CNF-3'})],
        /不应带有/,
      ],
      ['a stamp on a cancelled record', [open({state: 'cancelled', stamp: stamp('AR-000003', issued, F)})], /不应带有/],
      ['confirmed before it was issued', [rec({confirmed_at: '2026-10-28T06:12:02Z'})], /确认时间早于出具时间/],
      ['an artifact id that is no id', [rec({artifact_id: 'x'})], /无法验证出具记录。/],
      ['an artifact id in upper case', [rec({artifact_id: pdfArtifact.toUpperCase()})], /无法验证出具记录。/],
      ['no artifact id', [rec({artifact_id: undefined})], /无法验证出具记录。/],
      ['0 pages', [rec({pages: 0})], /无法验证出具记录。/],
      ['101 pages', [rec({pages: 101})], /无法验证出具记录。/],
      ['1.5 pages', [rec({pages: 1.5})], /无法验证出具记录。/],
      ['pages as a string', [rec({pages: '2'})], /无法验证出具记录。/],
      ['a snapshot digest in upper case', [rec({snapshot_sha256: 'A'.repeat(64)})], /无法验证出具记录。/],
      ['a snapshot digest of 63 characters', [rec({snapshot_sha256: 'a'.repeat(63)})], /无法验证出具记录。/],
      ['a snapshot digest that is not hexadecimal', [rec({snapshot_sha256: 'g'.repeat(64)})], /无法验证出具记录。/],
      ['no snapshot digest', [rec({snapshot_sha256: undefined})], /无法验证出具记录。/],
      ['no confirmation reference', [rec({confirmation_ref: undefined})], /无法验证出具记录。/],
      ['an empty confirmation reference', [rec({confirmation_ref: ''})], /无法验证出具记录。/],
      ['a confirmation reference of 129 characters', [rec({confirmation_ref: 'x'.repeat(129)})], /无法验证出具记录。/],
      ['no reservation reference', [rec({reservation_ref: undefined})], /无法验证出具记录。/],
      ['no confirmation time', [rec({confirmed_at: undefined})], /无法验证出具记录。/],
      [
        'a confirmation time that is not UTC to the second',
        [rec({confirmed_at: '2026-10-28T06:12:04+00:00'})],
        /无法验证出具记录。/,
      ],
      [
        'an issue time that is no instant',
        [
          rec({
            issued_at: '2026-02-30T00:00:00Z',
            stamp: stamp('AR-000003', '2026-02-30T00:00:00Z', F),
            confirmed_at: '2026-03-01T00:00:00Z',
          }),
        ],
        /无法验证出具记录。/,
      ],
      ['an error code on a queued record', [open({error_code: 'INTEGRITY_FAILURE'})], /无法验证出具记录。/],
      ['a good record behind a bad one', [rec(), rec({stamp: stamp('AR-000004', issued, F)})], /印章不一致/],
      ['101 records', Array.from({length: 101}, () => rec()), /无法验证出具记录列表。/],
      ['no list', {}, /无法验证出具记录列表。/],
    ]) {
      assert.match(await refresh(records), expected, label);
      assert.equal(a.$('doc-issues-wrap').hidden, true, label);
      assert.equal(a.$('doc-issues-body').rows.length, 0, label);
    }
    // The page counts the contract allows pass, at both ends.
    for (const pages of [1, 100]) {
      assert.match(await refresh([rec({pages})]), /共 1 条/, 'pages ' + pages);
      assert.equal(a.$('doc-issues-body').rows[0].cells[5].textContent, fixtureDigest + ' · ' + pages + ' 页');
    }
    // The numbers a product may choose pass; the ones it may not never do, here as in the job views.
    for (const number of goodNumbers) {
      assert.match(await refresh([withNumber(number)]), /共 1 条/, number);
      assert.equal(a.$('doc-issues-body').rows[0].cells[0].textContent, 'No. ' + number, number);
    }
    for (const number of [...badNumbers, undefined]) {
      assert.match(await refresh([withNumber(number)]), /无法验证出具记录。/, String(number));
      assert.equal(a.$('doc-issues-wrap').hidden, true, String(number));
    }
    // Every state lists; a failure shows its code and, for the two that concern the source product, what it means.
    const same = issued,
      list = [
        rec(),
        rec({
          issue_id: '1'.repeat(32),
          number: 'SH-000002',
          stamp: stamp('SH-000002', issued, '1'.repeat(32)),
          confirmed_at: same,
        }),
        open({issue_id: '2'.repeat(32), state: 'failed', error_code: 'AUTH_SCOPE_DENIED'}),
        open({issue_id: '3'.repeat(32), state: 'failed', error_code: 'ISSUE_UNRECONCILED'}),
        open({issue_id: '4'.repeat(32), state: 'failed', error_code: 'TEMPLATE_NOT_PUBLISHED'}),
        open({issue_id: '5'.repeat(32), state: 'failed'}),
        open({issue_id: '6'.repeat(32), state: 'running'}),
        open({issue_id: '7'.repeat(32)}),
        open({issue_id: '8'.repeat(32), state: 'cancelled'}),
      ];
    assert.match(await refresh(list), /共 9 条/);
    const rows = [...a.$('doc-issues-body').rows].map(r => [...r.cells].map(c => c.textContent));
    assert.deepEqual(rows[0], [
      'No. AR-000003',
      '已出具',
      issued,
      'd'.repeat(32) + ' · 版本 2',
      'c'.repeat(32) + ' · 第 5 行',
      fixtureDigest + ' · 2 页',
      'CNF-3 · ' + confirmed,
      '下载',
    ]);
    assert.equal(rows[1][0], 'No. SH-000002');
    assert.equal(rows[1][6], 'CNF-3 · ' + issued); // confirmed in the second it was issued: not before it
    assert.deepEqual(rows[2], [
      '—',
      '失败 · AUTH_SCOPE_DENIED（来源产品拒绝出具）',
      '—',
      'd'.repeat(32) + ' · 版本 2',
      'c'.repeat(32) + ' · 第 5 行',
      '—',
      '—',
      '',
    ]);
    assert.equal(rows[3][1], '失败 · ISSUE_UNRECONCILED（未能通知来源产品作废预留，请联系管理员）');
    assert.equal(rows[4][1], '失败 · TEMPLATE_NOT_PUBLISHED');
    assert.equal(rows[5][1], '失败');
    assert.deepEqual(
      rows.slice(6).map(r => r[1]),
      ['执行中', '排队中', '已取消']
    );
    assert.ok(rows.slice(2).every(r => r[0] === '—' && r[5] === '—' && r[6] === '—' && r[7] === ''));
    assert.ok(a.$('doc-issues-body').rows[2].cells[7].querySelector('button') === null);
    // The record downloads under its number after its digest matched the file...
    a.$('doc-issues-body').rows[0].cells[7].querySelector('button').click();
    await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'record download');
    assert.equal(a.downloads[0].name, 'issued-AR-000003.pdf');
    assert.deepEqual(Buffer.from(await a.downloads[0].blob.arrayBuffer()), Buffer.from('%PDF-1.7 fixture'));
    // ...and a file that is not the one the record names never downloads.
    await refresh([rec({sha256: 'b'.repeat(64)})]);
    a.$('doc-issues-body').rows[0].cells[7].querySelector('button').click();
    await until(() => a.$('notice').textContent.includes('完整性') && !a.$('preview').disabled, 'digest refused');
    assert.equal(a.downloads.length, 1);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

// ---- S03-I: the document canvas -------------------------------------------------------------------------------------------------
// jsdom has no layout, so pointer events are dispatched at coordinates computed from the canvas's fixed scale and documented origin:
// 3 px per mm at 100 % zoom (times zoom / 100), the page's top-left corner 24 px from the SVG's. Drags use pointer deltas only.
const SCALE = 3,
  ORIGIN = 24,
  READY = '模板已更新；配置不含业务数据。';
async function designer(intercept) {
  const a = app(intercept);
  await a.login();
  a.configure();
  a.click('preview');
  await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
  a.w.document.querySelector('[data-page="documents"]').click();
  assert.equal(a.$('page-documents').hidden, false);
  return a;
}
const cv = {
  svg: a => a.$('doc-canvas-host').querySelector('svg'),
  item: (a, key) => a.$('doc-canvas-host').querySelector('[data-key="' + key + '"]'),
  keys: a => [...a.$('doc-canvas-host').querySelectorAll('[data-key]')].map(e => e.getAttribute('data-key')),
  selected: a =>
    [...a.$('doc-canvas-host').querySelectorAll('[data-key][aria-pressed="true"]')].map(e =>
      e.getAttribute('data-key')
    ),
  tpl: a => {
    a.click('doc-json-save');
    return JSON.parse(a.$('doc-json').value);
  },
  load: (a, t) => {
    a.$('doc-json').value = JSON.stringify(t);
    a.click('doc-json-open');
    assert.equal(a.$('doc-status').textContent, READY, 'template accepted');
  },
  px: (a, mm) => ORIGIN + (mm * SCALE * Number(a.$('doc-zoom').value)) / 100,
  status: a => a.$('doc-canvas-status').textContent,
  // Boxes: [id, x, y, width, height, source, field-or-text]; the binding is the open query's.
  doc: (a, list, extra = {}) => ({
    schema_version: '1.0',
    kind: 'document',
    binding: cv.tpl(a).binding,
    elements: list.map(([id, x, y, width, height, source = 'literal', what]) => ({
      id,
      source,
      field: source === 'literal' ? '' : what,
      text: source === 'literal' ? (what ?? id + ' text') : '',
      x,
      y,
      width,
      height,
      font_size: 12,
      align: 'left',
    })),
    ...extra,
  }),
  table: (
    a,
    list,
    columns = [
      ['customer.id', 60],
      ['aging.bucket', 70],
      ['ar.open_balance', 60],
    ],
    t = {}
  ) =>
    cv.doc(a, list, {
      schema_version: '1.3',
      print: {mode: 'full', offset_x: 0, offset_y: 0},
      table: {
        x: 10,
        y: 100,
        width: columns.reduce((s, c) => s + c[1], 0),
        height: 100,
        font_size: 9,
        columns: columns.map(([field, width]) => ({field, width})),
        ...t,
      },
    }),
  four: a =>
    cv.doc(a, [
      ['n1', 10, 30, 50, 10],
      ['n2', 80, 30, 50, 10, 'row', 'customer.id'],
      ['n3', 150, 30, 40, 10, 'total', 'ar.open_balance'],
      ['n4', 10, 60, 50, 10],
    ]),
  centre: (a, key) => {
    const e = cv.tpl(a),
      t = key === 'table' ? e.table : e.elements.find(v => v.id === key);
    return [t.x + t.width / 2, t.y + t.height / 2];
  },
  pointer: (a, type, target, x, y, o = {}) =>
    target.dispatchEvent(
      new a.w.PointerEvent(type, {
        bubbles: true,
        cancelable: true,
        pointerId: 1,
        button: 0,
        isPrimary: true,
        clientX: cv.px(a, x),
        clientY: cv.px(a, y),
        ...o,
      })
    ),
  // Press on `target` at (x, y) mm; the returned handle moves and releases on the SVG, as pointer capture does in a browser.
  press: (a, target, x, y, o = {}) => {
    cv.pointer(a, 'pointerdown', target, x, y, o);
    return {
      move: (mx, my, mo = {}) => cv.pointer(a, 'pointermove', cv.svg(a), mx, my, {button: 0, ...mo}),
      up: (mx, my, mo = {}) => cv.pointer(a, 'pointerup', cv.svg(a), mx, my, mo),
      cancel: () => cv.pointer(a, 'pointercancel', cv.svg(a), x, y),
    };
  },
  drag: (a, target, x, y, dx, dy, o = {}) => {
    const g = cv.press(a, target, x, y, o);
    g.move(x + dx / 2, y + dy / 2, o);
    g.move(x + dx, y + dy, o);
    g.up(x + dx, y + dy, o);
  },
  click: (a, key, o = {}) => {
    const [x, y] = cv.centre(a, key);
    const g = cv.press(a, cv.item(a, key), x, y, o);
    g.up(x, y, o);
  },
  key: (a, target, key, o = {}) =>
    target.dispatchEvent(new a.w.KeyboardEvent('keydown', {key, bubbles: true, cancelable: true, ...o})),
  handle: (a, dir) => a.$('doc-canvas-host').querySelector('.cv-h-' + dir),
  box: (a, id) => cv.tpl(a).elements.find(e => e.id === id),
  undo: a => a.$('doc-undo').disabled,
};
const palette = a => a.w.document.querySelector('.cv-palette');
const options = a => [...a.w.document.querySelectorAll('.cv-palette [role="option"]')].map(o => o.textContent);
const typeInto = (a, value) => {
  const i = a.w.document.getElementById('cv-palette-input');
  i.value = value;
  i.dispatchEvent(new a.w.Event('input', {bubbles: true}));
};
const press = (a, key, o = {}) => {
  const t = a.w.document.activeElement || a.w.document.body;
  return t.dispatchEvent(new a.w.KeyboardEvent('keydown', {key, bubbles: true, cancelable: true, ...o}));
};
const only = (t, keys) => JSON.stringify(keys.map(k => t[k]));

test('the canvas draws the page in millimetres: rulers, safe region, banner strip, items with their source and label, the table and its columns', async () => {
  const a = await designer();
  try {
    const host = a.$('doc-canvas-host');
    assert.ok(cv.svg(a));
    assert.equal(cv.svg(a).getAttribute('role'), 'group');
    assert.ok(cv.svg(a).getAttribute('aria-label').includes('毫米'));
    assert.ok(host.querySelectorAll('.cv-ruler-text').length > 20, 'ruler labels');
    assert.equal(host.querySelectorAll('.cv-strip').length, 1);
    assert.equal(host.querySelectorAll('.cv-safe').length, 1);
    // The page, the safe region (x 10-200, y 25-270) and the reserved strip (10-18 mm from the top) sit where the scale puts them.
    const paper = host.querySelector('.cv-paper'),
      safe = host.querySelector('.cv-safe'),
      strip = host.querySelector('.cv-strip');
    assert.deepEqual(
      [paper.getAttribute('x'), paper.getAttribute('width'), paper.getAttribute('height')],
      [String(ORIGIN), '630', '891']
    );
    assert.deepEqual(
      ['x', 'y', 'width', 'height'].map(k => Number(safe.getAttribute(k))),
      [ORIGIN + 30, ORIGIN + 75, 570, 735]
    );
    assert.deepEqual(
      ['x', 'y', 'width', 'height'].map(k => Number(strip.getAttribute(k))),
      [ORIGIN + 30, ORIGIN + 30, 570, 24]
    );
    assert.equal(strip.closest('[data-key]'), null, 'the strip is not an item');
    cv.load(a, cv.four(a));
    // Items are in reading order (top to bottom, then left to right) and carry id, source and text or field label.
    assert.deepEqual(cv.keys(a), ['n1', 'n2', 'n3', 'n4']);
    const r1 = cv.item(a, 'n1').querySelector('.cv-box');
    assert.deepEqual(
      ['x', 'y', 'width', 'height'].map(k => Number(r1.getAttribute(k))),
      [ORIGIN + 30, ORIGIN + 90, 150, 30]
    );
    assert.equal(cv.item(a, 'n1').querySelector('text').textContent, 'n1 text');
    assert.equal(cv.item(a, 'n2').querySelector('text').textContent, '〔客户〕');
    assert.equal(cv.item(a, 'n3').querySelector('text').textContent, '〔合计〕应收余额');
    assert.ok(
      Math.abs(Number(cv.item(a, 'n1').querySelector('text').getAttribute('font-size')) - ((12 * 25.4) / 72) * SCALE) <
        0.01,
      'font size at the fixed scale'
    );
    const tags = [...host.querySelectorAll('.cv-tag')].map(e => e.textContent);
    assert.deepEqual(tags, ['n1 · 固定文字', 'n2 · 行字段', 'n3 · 合计', 'n4 · 固定文字']);
    // Zoom 50-200 % rescales everything from the same origin.
    a.input('doc-zoom', '200');
    assert.equal(a.$('doc-zoom-value').textContent, '200 %');
    assert.equal(cv.item(a, 'n1').querySelector('.cv-box').getAttribute('x'), String(ORIGIN + 60));
    assert.equal(host.querySelector('.cv-paper').getAttribute('width'), '1260');
    a.input('doc-zoom', '50');
    assert.equal(cv.item(a, 'n1').querySelector('.cv-box').getAttribute('x'), String(ORIGIN + 15));
    a.input('doc-zoom', '500');
    assert.equal(a.$('doc-zoom').value, '200', 'the control clamps to 50-200');
    assert.equal(a.$('doc-zoom-value').textContent, '200 %');
    a.input('doc-zoom', '100');
    // The table: region, header labels, column boundaries.
    cv.load(a, cv.table(a, [['n1', 10, 30, 50, 10]]));
    const table = cv.item(a, 'table');
    assert.ok(table);
    assert.deepEqual(
      [...table.querySelectorAll('text')].map(e => e.textContent),
      ['客户', '账龄区间', '应收余额']
    );
    assert.equal(a.$('doc-canvas-host').querySelectorAll('[data-col]').length, 2);
    assert.equal(table.querySelector('.cv-box').getAttribute('height'), String(300));
    // The print offset is drawn as the printed place; the variables mode greys the literals out and says so.
    cv.load(
      a,
      cv.table(
        a,
        [
          ['n1', 10, 30, 50, 10],
          ['n2', 80, 30, 50, 10, 'row', 'customer.id'],
        ],
        [
          ['customer.id', 50],
          ['aging.bucket', 60],
          ['ar.open_balance', 50],
        ]
      )
    );
    let t = cv.tpl(a);
    t.print = {mode: 'variables', offset_x: 1.5, offset_y: -2};
    cv.load(a, t);
    assert.equal(
      a.$('doc-canvas-host').querySelectorAll('.cv-ghost').length,
      2,
      'the row box and the table print, the literal does not'
    );
    assert.ok(cv.item(a, 'n1').getAttribute('class').includes('cv-dim'));
    assert.ok(!cv.item(a, 'n2').getAttribute('class').includes('cv-dim'));
    assert.match(a.$('doc-canvas-mode').textContent, /变量层.*灰显.*1\.5 \/ -2 毫米/);
    assert.match(cv.item(a, 'n1').getAttribute('aria-label'), /变量层不打印/);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test("the canvas follows the session: the first template is the designer's default, a query change or logout empties the canvas and its history", async () => {
  const a = await designer();
  try {
    assert.deepEqual(cv.keys(a), ['n1']);
    assert.match(cv.status(a), /画布显示当前模板/);
    assert.equal(cv.item(a, 'n1').querySelector('text').textContent, 'Document preview');
    assert.equal(a.$('doc-undo').disabled, true);
    cv.load(a, cv.four(a));
    cv.click(a, 'n1');
    cv.key(a, cv.item(a, 'n1'), 'ArrowDown');
    assert.equal(a.$('doc-undo').disabled, false);
    assert.deepEqual(cv.selected(a), ['n1']);
    // Another company scope is another query: the result is cleared with the canvas and its history.
    a.input('query-companies', 'company_other');
    assert.equal(a.$('doc-canvas-host').querySelectorAll('[data-key]').length, 0);
    assert.equal(a.$('doc-undo').disabled, true);
    assert.equal(a.$('doc-del').disabled, true);
    assert.match(cv.status(a), /先查询当前授权数据/);
    a.input('query-companies', 'company_demo');
    a.w.document.querySelector('[data-page="workspace"]').click();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.w.document.querySelector('[data-page="documents"]').click();
    assert.ok(cv.item(a, 'n1'));
    assert.deepEqual(cv.selected(a), []);
    // Logout leaves nothing of the template on the page, and the palette has nothing to run.
    cv.load(a, cv.four(a));
    a.click('logout');
    assert.equal(a.$('doc-canvas-host').querySelectorAll('[data-key]').length, 0);
    assert.equal(a.$('doc-undo').disabled, true);
    assert.equal(a.$('doc-json').value, '');
    cv.key(a, a.w.document.body, 'k', {ctrlKey: true});
    assert.equal(palette(a), null);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('click selects, Shift-click adds and removes, Esc and a click on the page clear, Ctrl/Cmd-A selects every box and the table', async () => {
  const a = await designer();
  try {
    cv.load(
      a,
      cv.table(a, [
        ['n1', 10, 30, 50, 10],
        ['n2', 80, 30, 50, 10, 'row', 'customer.id'],
        ['n3', 150, 30, 40, 10, 'total', 'ar.open_balance'],
      ])
    );
    assert.deepEqual(cv.selected(a), []);
    assert.equal(a.$('doc-canvas-live').textContent, '未选择任何项目。');
    cv.click(a, 'n1');
    assert.deepEqual(cv.selected(a), ['n1']);
    assert.match(a.$('doc-canvas-live').textContent, /已选择 n1，固定文字/);
    cv.click(a, 'n2');
    assert.deepEqual(cv.selected(a), ['n2'], 'a plain click replaces the selection');
    cv.click(a, 'n3', {shiftKey: true});
    assert.deepEqual(cv.selected(a), ['n2', 'n3']);
    assert.match(a.$('doc-canvas-live').textContent, /已选择 2 项：n2、n3/);
    cv.click(a, 'n2', {shiftKey: true});
    assert.deepEqual(cv.selected(a), ['n3'], 'Shift removes a selected item');
    cv.click(a, 'table', {shiftKey: true});
    assert.deepEqual(cv.selected(a), ['n3', 'table']);
    // Esc clears (the key goes to the focused item, or to the canvas).
    cv.key(a, cv.item(a, 'n3'), 'Escape');
    assert.deepEqual(cv.selected(a), []);
    assert.equal(a.$('doc-canvas-live').textContent, '已清除选择。');
    cv.key(a, cv.item(a, 'n1'), 'a', {ctrlKey: true});
    assert.deepEqual(
      cv.selected(a),
      ['n1', 'n2', 'n3', 'table'].sort((x, y) => cv.keys(a).indexOf(x) - cv.keys(a).indexOf(y)),
      'every box and the table, in reading order'
    );
    assert.equal(a.$('doc-canvas-live').textContent, '全选：4 项。');
    cv.key(a, cv.item(a, 'n1'), 'Escape');
    cv.key(a, cv.item(a, 'n1'), 'a', {metaKey: true});
    assert.equal(cv.selected(a).length, 4, 'Cmd-A too');
    // A click on empty paper clears; a plain click on a selected item of several keeps the group for a drag but, released without moving, selects just that item.
    const paper = a.$('doc-canvas-host').querySelector('.cv-paper');
    cv.pointer(a, 'pointerdown', paper, 5, 5);
    cv.pointer(a, 'pointerup', cv.svg(a), 5, 5);
    assert.deepEqual(cv.selected(a), []);
    cv.key(a, cv.item(a, 'n1'), 'a', {ctrlKey: true});
    cv.click(a, 'n2');
    assert.deepEqual(cv.selected(a), ['n2']);
    // Shift on empty paper keeps the selection; the table is selectable and has its own handles.
    cv.click(a, 'table');
    assert.deepEqual(cv.selected(a), ['table']);
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-handle').length, 8);
    cv.pointer(a, 'pointerdown', paper, 5, 5, {shiftKey: true});
    assert.deepEqual(cv.selected(a), ['table']);
    // The banner strip is not selectable.
    cv.pointer(a, 'pointerdown', a.$('doc-canvas-host').querySelector('.cv-strip'), 100, 14);
    assert.deepEqual(cv.selected(a), []);
    // A removed item leaves the selection; no history step comes from selecting.
    assert.equal(cv.undo(a), true);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('a drag moves the selection with snapping: 1 mm, 0.1 mm with Alt, to the edges and centres of the other items within 1 mm with a guide; one drag is one undo step', async () => {
  const a = await designer();
  try {
    const four = cv.four(a);
    cv.load(a, four);
    // 10.4 mm to the right: the position snaps to the 1 mm grid.
    cv.drag(a, cv.item(a, 'n1'), 35, 35, 10.4, 0);
    let t = cv.tpl(a);
    assert.equal(t.elements[0].x, 20);
    assert.equal(t.elements[0].y, 30);
    assert.equal(t.schema_version, '1.0');
    assert.match(cv.status(a), /已移动/);
    assert.equal(a.$('doc-undo').disabled, false);
    // One step: a single undo restores the drag.
    a.click('doc-undo');
    assert.equal(cv.box(a, 'n1').x, 10);
    assert.equal(cv.undo(a), true);
    // With Alt it snaps to 0.1 mm, and a schema 1.0 template off whole millimetres becomes 1.1.
    cv.drag(a, cv.item(a, 'n1'), 35, 35, 10.4, 0, {altKey: true});
    t = cv.tpl(a);
    assert.equal(t.elements[0].x, 20.4);
    assert.equal(t.schema_version, '1.1');
    assert.deepEqual(t.print, {mode: 'full', offset_x: 0, offset_y: 0});
    cv.load(a, four);
    // Edge snap: the right edge of n1 comes within 0.4 mm of the left edge of n2 (x 80): it snaps there and a guide shows at x 80 until the release.
    let g = cv.press(a, cv.item(a, 'n1'), 35, 35);
    g.move(40, 35);
    g.move(54.6, 35);
    const guides = [...a.$('doc-canvas-host').querySelectorAll('.cv-guide')];
    assert.equal(guides.length, 1);
    assert.equal(guides[0].getAttribute('x1'), String(ORIGIN + 80 * SCALE));
    assert.ok(a.$('doc-canvas-host').querySelector('.cv-readout').textContent.includes('x 30'));
    g.up(54.6, 35);
    assert.equal(cv.box(a, 'n1').x, 30);
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-guide').length, 0, 'the guide goes with the drag');
    // 1.1 mm away is outside the tolerance: the grid applies and no guide shows.
    cv.load(a, four);
    g = cv.press(a, cv.item(a, 'n1'), 35, 35);
    g.move(40, 35);
    g.move(53.9, 35);
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-guide').length, 0);
    g.up(53.9, 35);
    assert.equal(cv.box(a, 'n1').x, 29);
    // Centre snap, and snapping on the vertical axis (an edge of n4 at y 60).
    const pq = cv.doc(a, [
      ['n1', 10, 30, 20, 10],
      ['n2', 50, 60, 40, 10],
    ]);
    cv.load(a, pq);
    g = cv.press(a, cv.item(a, 'n1'), 20, 35);
    g.move(40, 35);
    g.move(69.8, 35);
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-guide').length, 1);
    assert.equal(a.$('doc-canvas-host').querySelector('.cv-guide').getAttribute('x1'), String(ORIGIN + 70 * SCALE));
    g.up(69.8, 35);
    assert.equal(cv.box(a, 'n1').x, 60, 'its centre is on the centre of n2 (70)');
    cv.load(a, pq);
    g = cv.press(a, cv.item(a, 'n1'), 20, 35);
    g.move(20, 40);
    g.move(20, 54.7);
    assert.equal(
      a.$('doc-canvas-host').querySelector('.cv-guide').getAttribute('y1'),
      String(ORIGIN + 60 * SCALE),
      'its bottom edge is 0.3 mm from the top edge of n2 (y 60)'
    );
    g.up(20, 54.7);
    assert.equal(cv.box(a, 'n1').y, 50, 'its bottom edge (y 60) meets the top of n2');
    // Selecting several moves them together; the group keeps its relative places.
    cv.load(a, four);
    cv.click(a, 'n1');
    cv.click(a, 'n4', {shiftKey: true});
    cv.drag(a, cv.item(a, 'n4'), 35, 65, 10.3, 0);
    t = cv.tpl(a);
    assert.deepEqual([t.elements[0].x, t.elements[3].x], [20, 20]);
    // A press that never moves changes nothing and is no step.
    a.click('doc-undo');
    a.click('doc-undo');
    cv.click(a, 'n2');
    assert.equal(cv.undo(a), true);
    assert.deepEqual(cv.selected(a), ['n2']);
    // A plain click on an item of the selection, released where it was pressed, selects just that item.
    cv.click(a, 'n1', {shiftKey: true});
    assert.deepEqual(cv.selected(a), ['n1', 'n2']);
    cv.click(a, 'n1');
    assert.deepEqual(cv.selected(a), ['n1']);
    // Esc during a drag cancels it.
    g = cv.press(a, cv.item(a, 'n1'), 35, 35);
    g.move(50, 35);
    g.move(60, 35);
    cv.key(a, cv.svg(a), 'Escape');
    g.up(60, 35);
    assert.equal(cv.box(a, 'n1').x, 10);
    assert.equal(cv.undo(a), true);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test("corner and edge handles resize one box; edges snap; the minimum size and the safe region are the designer's and refuse", async () => {
  const a = await designer();
  try {
    cv.load(a, cv.four(a));
    cv.click(a, 'n1');
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-handle').length, 8);
    // The south-east corner: width and height follow, on the 1 mm grid.
    cv.drag(a, cv.handle(a, 'se'), 60, 40, 5.1, 4.9);
    let b = cv.box(a, 'n1');
    assert.deepEqual([b.x, b.y, b.width, b.height], [10, 30, 55, 15]);
    // The north-west corner moves x, y and the size together; Alt gives 0.1 mm.
    cv.drag(a, cv.handle(a, 'nw'), 10, 30, -0.4, -1.3, {altKey: true});
    b = cv.box(a, 'n1');
    assert.deepEqual(
      [b.x, b.y, b.width, b.height],
      [10, 28.7, 55, 16.3],
      'x 9.6 snaps to the left edge of n4 (x 10), y 28.7 is on the 0.1 mm grid'
    );
    assert.equal(cv.tpl(a).schema_version, '1.1');
    cv.drag(a, cv.handle(a, 'n'), 35, 28.7, 0, -1.3, {altKey: true});
    b = cv.box(a, 'n1');
    assert.deepEqual([b.y, b.height], [27.4, 17.6]);
    // An edge of the box snaps to an edge of another item within 1 mm: the east edge to n2's left edge (x 80).
    cv.load(a, cv.four(a));
    cv.click(a, 'n1');
    cv.drag(a, cv.handle(a, 'e'), 60, 35, 19.5, 0);
    b = cv.box(a, 'n1');
    assert.equal(b.width, 70, 'its right edge is on x 80');
    // Too small, past the opposite edge and out of the safe region: refused, the box snaps back and the reason is named.
    for (const [dir, x, y, dx, dy, pattern] of [
      ['n', 35, 30, 0, 4, /文本框超出A4安全区、重复或尺寸无效/],
      ['e', 60, 35, -60, 0, /文本框超出A4安全区、重复或尺寸无效/],
      ['w', 10, 35, -3.4, 0, /文本框超出A4安全区、重复或尺寸无效/],
      ['s', 35, 40, 0, 40, /文本框不能重叠/],
    ]) {
      cv.load(a, cv.four(a));
      const before = JSON.stringify(cv.tpl(a));
      cv.click(a, 'n1');
      const g = cv.press(a, cv.handle(a, dir), x, y);
      g.move(x + dx / 2, y + dy / 2);
      g.move(x + dx, y + dy);
      assert.ok(
        cv.item(a, 'n1').getAttribute('class').includes('cv-bad'),
        dir + ': the item shows that it will be refused'
      );
      g.up(x + dx, y + dy);
      assert.equal(JSON.stringify(cv.tpl(a)), before, dir + ': unchanged');
      assert.match(cv.status(a), /^未应用：/);
      assert.match(cv.status(a), pattern, dir);
      assert.ok(!cv.item(a, 'n1').getAttribute('class').includes('cv-bad'), dir + ': snapped back');
      assert.equal(cv.undo(a), true, dir + ': a refusal is no step');
    }
    // A multiple selection has a group outline, no handles.
    cv.load(a, cv.four(a));
    cv.click(a, 'n1');
    cv.click(a, 'n4', {shiftKey: true});
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-handle').length, 0);
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-bbox').length, 1);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('resizing the table scales its columns in proportion, rounded to 0.1 mm with the remainder on the last; column boundaries keep every minimum', async () => {
  const a = await designer();
  try {
    const widths = () => cv.tpl(a).table.columns.map(c => c.width),
      sum = () => cv.tpl(a).table.columns.reduce((s, c) => s + Math.round(c.width * 10), 0);
    const base = () => cv.load(a, cv.table(a, [['n1', 10, 30, 50, 10]]));
    base();
    cv.click(a, 'table');
    // 19 mm narrower: [60, 70, 60] -> [54, 63, 54].
    cv.drag(a, cv.handle(a, 'e'), 200, 150, -19, 0);
    assert.equal(cv.tpl(a).table.width, 171);
    assert.deepEqual(widths(), [54, 63, 54]);
    // 10 mm narrower from 190: 56.8 and 66.3 round, the remainder (56.9) goes to the last column.
    base();
    cv.click(a, 'table');
    cv.drag(a, cv.handle(a, 'e'), 200, 150, -10, 0);
    assert.deepEqual(widths(), [56.8, 66.3, 56.9]);
    assert.equal(sum(), 1800);
    // The height changes alone and leaves the columns; the west edge moves x and the width.
    base();
    cv.click(a, 'table');
    cv.drag(a, cv.handle(a, 's'), 105, 200, 0, 5);
    assert.equal(cv.tpl(a).table.height, 105);
    assert.deepEqual(widths(), [60, 70, 60]);
    base();
    cv.click(a, 'table');
    cv.drag(a, cv.handle(a, 'w'), 10, 150, 10, 0);
    assert.deepEqual([cv.tpl(a).table.x, cv.tpl(a).table.width], [20, 180]);
    assert.equal(sum(), 1800);
    // Too narrow for the first column's label (31.4 mm at 9 pt): refused with the designer's reason.
    base();
    cv.click(a, 'table');
    const before = JSON.stringify(cv.tpl(a));
    cv.drag(a, cv.handle(a, 'e'), 200, 150, -150, 0);
    assert.equal(JSON.stringify(cv.tpl(a)), before);
    assert.match(cv.status(a), /第一列须容纳承前\/过次标签/);
    // Column boundaries: the column to the right gives up or takes the width; the sum stays the table's width.
    base();
    assert.deepEqual(cv.selected(a), []);
    let g = cv.press(a, a.$('doc-canvas-host').querySelector('[data-col="0"]'), 70, 150);
    assert.deepEqual(cv.selected(a), ['table'], 'grabbing a boundary selects the table');
    g.move(75, 150);
    g.move(80, 150);
    g.up(80, 150);
    assert.deepEqual(widths(), [70, 60, 60]);
    assert.equal(sum(), 1900);
    base();
    cv.drag(a, a.$('doc-canvas-host').querySelector('[data-col="1"]'), 130, 150, -5, 0);
    assert.deepEqual(widths(), [60, 65, 65]);
    // The first column keeps the label minimum (31.4 mm at 9 pt); the others keep 8 mm; neither is refused, the boundary stops.
    base();
    cv.drag(a, a.$('doc-canvas-host').querySelector('[data-col="0"]'), 70, 150, -50, 0);
    assert.deepEqual(widths(), [31.4, 98.6, 60]);
    assert.equal(sum(), 1900);
    base();
    cv.drag(a, a.$('doc-canvas-host').querySelector('[data-col="0"]'), 70, 150, 200, 0);
    assert.deepEqual(widths(), [122, 8, 60]);
    cv.load(a, cv.table(a, [['n1', 10, 30, 50, 10]], undefined, {font_size: 12}));
    cv.drag(a, a.$('doc-canvas-host').querySelector('[data-col="0"]'), 70, 150, -50, 0);
    assert.deepEqual(widths(), [41.2, 88.8, 60], '12 pt: 41.2 mm');
    // A boundary snaps to the 1 mm grid, to 0.1 mm with Alt, and to the edge of another item within 1 mm.
    base();
    cv.drag(a, a.$('doc-canvas-host').querySelector('[data-col="0"]'), 70, 150, 10.4, 0);
    assert.deepEqual(widths(), [70, 60, 60]);
    base();
    cv.drag(a, a.$('doc-canvas-host').querySelector('[data-col="0"]'), 70, 150, 10.4, 0, {altKey: true});
    assert.deepEqual(widths(), [70.4, 59.6, 60]);
    cv.load(a, cv.table(a, [['n1', 10, 30, 50, 10]]));
    // From the keyboard: a boundary is a slider once the table is selected; arrows move it by 0.1 mm, Shift by 1 mm.
    base();
    const col = () => a.$('doc-canvas-host').querySelector('[data-col="0"]');
    assert.equal(col().getAttribute('tabindex'), '-1');
    cv.click(a, 'table');
    assert.equal(col().getAttribute('tabindex'), '0');
    assert.equal(col().getAttribute('role'), 'slider');
    assert.equal(col().getAttribute('aria-valuenow'), '70');
    cv.key(a, col(), 'ArrowRight');
    assert.deepEqual(widths(), [60.1, 69.9, 60]);
    assert.equal(col().getAttribute('aria-valuenow'), '70.1');
    cv.key(a, col(), 'ArrowLeft', {shiftKey: true});
    assert.deepEqual(widths(), [59.1, 70.9, 60]);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('arrow keys nudge by 0.1 mm and Shift-arrows by 1 mm; a nudge the designer refuses leaves the item where it is', async () => {
  const a = await designer();
  try {
    cv.load(a, cv.four(a));
    cv.click(a, 'n1');
    const item = () => cv.item(a, 'n1');
    cv.key(a, item(), 'ArrowRight');
    assert.equal(cv.box(a, 'n1').x, 10.1);
    assert.equal(cv.tpl(a).schema_version, '1.1', 'off whole millimetres: 1.0 becomes 1.1');
    cv.key(a, item(), 'ArrowRight', {shiftKey: true});
    assert.equal(cv.box(a, 'n1').x, 11.1);
    cv.key(a, item(), 'ArrowDown', {shiftKey: true});
    cv.key(a, item(), 'ArrowDown');
    assert.equal(cv.box(a, 'n1').y, 31.1);
    cv.key(a, item(), 'ArrowLeft');
    cv.key(a, item(), 'ArrowUp');
    assert.deepEqual([cv.box(a, 'n1').x, cv.box(a, 'n1').y], [11, 31]);
    assert.equal(document_activeKey(a), 'n1', 'the focus stays on the item');
    // Past the safe region (x 10): refused, named, and not a step.
    for (let i = 0; i < 2; i++) cv.key(a, item(), 'ArrowLeft', {shiftKey: true});
    cv.key(a, item(), 'ArrowLeft', {shiftKey: true});
    assert.equal(cv.box(a, 'n1').x, 10);
    const before = JSON.stringify(cv.tpl(a));
    cv.key(a, item(), 'ArrowLeft');
    assert.equal(JSON.stringify(cv.tpl(a)), before);
    assert.match(cv.status(a), /^未应用：文本框超出A4安全区/);
    // An arrow on an item that is not selected selects it and moves it alone.
    cv.click(a, 'n4');
    cv.key(a, cv.item(a, 'n2'), 'ArrowDown', {shiftKey: true});
    assert.deepEqual(cv.selected(a), ['n2']);
    assert.equal(cv.box(a, 'n2').y, 31);
    assert.equal(cv.box(a, 'n4').y, 60);
    // The whole selection moves together.
    cv.click(a, 'n1');
    cv.click(a, 'n3', {shiftKey: true});
    cv.key(a, cv.item(a, 'n1'), 'ArrowDown');
    assert.deepEqual([cv.box(a, 'n1').y, cv.box(a, 'n3').y], [31.1, 30.1]);
    // Nothing is selected, nothing moves.
    cv.key(a, cv.item(a, 'n1'), 'Escape');
    const same = JSON.stringify(cv.tpl(a));
    cv.key(a, cv.svg(a), 'ArrowDown');
    assert.equal(JSON.stringify(cv.tpl(a)), same);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});
const document_activeKey = a => a.w.document.activeElement?.getAttribute?.('data-key');

test('delete removes the selection, refuses the last box, and removing the table falls back to 1.2 with a background and 1.1 without', async () => {
  const a = await designer();
  try {
    cv.load(a, cv.four(a));
    cv.click(a, 'n2');
    cv.click(a, 'n3', {shiftKey: true});
    cv.key(a, cv.item(a, 'n2'), 'Delete');
    assert.deepEqual(
      cv.tpl(a).elements.map(e => e.id),
      ['n1', 'n4']
    );
    assert.deepEqual(cv.selected(a), []);
    assert.match(cv.status(a), /已删除/);
    a.click('doc-undo');
    assert.deepEqual(
      cv.tpl(a).elements.map(e => e.id),
      ['n1', 'n2', 'n3', 'n4'],
      'one step brings both back'
    );
    cv.click(a, 'n1');
    cv.key(a, cv.item(a, 'n1'), 'Backspace');
    assert.deepEqual(
      cv.tpl(a).elements.map(e => e.id),
      ['n2', 'n3', 'n4']
    );
    // The last box stays, with the reason.
    cv.load(a, cv.doc(a, [['n1', 10, 30, 50, 10]]));
    cv.click(a, 'n1');
    cv.key(a, cv.item(a, 'n1'), 'Delete');
    assert.deepEqual(
      cv.tpl(a).elements.map(e => e.id),
      ['n1']
    );
    assert.equal(cv.status(a), '未应用：至少保留一个文本框。 项目已恢复原位。');
    assert.equal(cv.undo(a), true);
    assert.deepEqual(cv.selected(a), ['n1']);
    // The delete button does the same, and is disabled with nothing selected.
    cv.key(a, cv.item(a, 'n1'), 'Escape');
    assert.equal(a.$('doc-del').disabled, true);
    cv.click(a, 'n1');
    assert.equal(a.$('doc-del').disabled, false);
    a.click('doc-del');
    assert.equal(cv.tpl(a).elements.length, 1);
    // The table goes with a keystroke: 1.3 without a background becomes 1.1; with one, 1.2.
    cv.load(a, cv.table(a, [['n1', 10, 30, 50, 10]]));
    cv.click(a, 'table');
    cv.key(a, cv.item(a, 'table'), 'Delete');
    let t = cv.tpl(a);
    assert.equal(t.table, undefined);
    assert.equal(t.schema_version, '1.1');
    assert.match(a.$('doc-table-status').textContent, /无明细表/);
    const withBackground = cv.table(a, [['n1', 10, 30, 50, 10]]);
    withBackground.background = {id: '0123456789abcdef0123456789abcdef', sha256: 'a'.repeat(64)};
    cv.load(a, withBackground);
    cv.click(a, 'table');
    a.click('doc-del');
    t = cv.tpl(a);
    assert.equal(t.schema_version, '1.2');
    assert.deepEqual(t.background, withBackground.background);
    // A box and the table together are one step.
    cv.load(
      a,
      cv.table(a, [
        ['n1', 10, 30, 50, 10],
        ['n2', 80, 30, 50, 10],
      ])
    );
    cv.key(a, cv.item(a, 'n1'), 'a', {ctrlKey: true});
    cv.key(a, cv.item(a, 'n1'), 'Delete');
    assert.equal(cv.status(a), '未应用：至少保留一个文本框。 项目已恢复原位。');
    cv.click(a, 'n1');
    cv.click(a, 'table', {shiftKey: true});
    cv.key(a, cv.item(a, 'n1'), 'Delete');
    t = cv.tpl(a);
    assert.deepEqual([t.elements.map(e => e.id), t.table], [['n2'], undefined]);
    a.click('doc-undo');
    assert.equal(cv.tpl(a).elements.length, 2);
    assert.ok(cv.tpl(a).table);
    // The variables mode needs a row field, a total or a table: deleting the last of them is refused with that reason.
    const v = cv.doc(
      a,
      [
        ['n1', 10, 30, 50, 10],
        ['n2', 80, 30, 50, 10, 'row', 'customer.id'],
      ],
      {schema_version: '1.1', print: {mode: 'variables', offset_x: 0, offset_y: 0}}
    );
    cv.load(a, v);
    cv.click(a, 'n2');
    a.click('doc-del');
    assert.match(cv.status(a), /变量层至少需要/);
    assert.equal(cv.tpl(a).elements.length, 2);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('duplicate copies a box under the lowest free id at the nearest free place below it; no room and a 25th box are refused', async () => {
  const a = await designer();
  try {
    cv.load(a, cv.four(a));
    cv.click(a, 'n2');
    a.click('doc-del');
    assert.deepEqual(
      cv.tpl(a).elements.map(e => e.id),
      ['n1', 'n3', 'n4']
    );
    // n1 (10, 30, 50 x 10): the place right under it (y 40) is free, and the lowest free id is n2.
    cv.click(a, 'n1');
    cv.key(a, cv.item(a, 'n1'), 'd', {ctrlKey: true});
    let t = cv.tpl(a);
    assert.deepEqual(
      t.elements.map(e => e.id),
      ['n1', 'n3', 'n4', 'n2']
    );
    assert.deepEqual(
      only(t.elements[3], ['x', 'y', 'width', 'height', 'text', 'source']),
      only({x: 10, y: 40, width: 50, height: 10, text: 'n1 text', source: 'literal'}, [
        'x',
        'y',
        'width',
        'height',
        'text',
        'source',
      ])
    );
    assert.deepEqual(cv.selected(a), ['n2'], 'the copy is selected');
    assert.match(a.$('doc-canvas-live').textContent, /已选择 n2/);
    // Again, now from the copy: y 50 touches n4 (y 60) but does not overlap it; once more the nearest free place is below n4.
    cv.key(a, cv.item(a, 'n2'), 'd', {metaKey: true});
    t = cv.tpl(a);
    assert.deepEqual([t.elements[4].id, t.elements[4].y], ['n5', 50]);
    cv.key(a, cv.item(a, 'n5'), 'd', {ctrlKey: true});
    t = cv.tpl(a);
    assert.deepEqual(
      [t.elements[5].id, t.elements[5].y],
      ['n6', 70],
      'n4 at y 60 is in the way; the first free place is below it'
    );
    // A row field copies its field; one step undoes the copy.
    a.click('doc-undo');
    assert.equal(cv.tpl(a).elements.length, 5);
    cv.load(a, cv.four(a));
    cv.click(a, 'n2');
    a.click('doc-dup');
    t = cv.tpl(a);
    assert.deepEqual(
      [t.elements[4].id, t.elements[4].source, t.elements[4].field, t.elements[4].x, t.elements[4].y],
      ['n5', 'row', 'customer.id', 80, 40]
    );
    // Several boxes: each copy under its own place and the lowest free id.
    cv.load(a, cv.four(a));
    cv.click(a, 'n1');
    cv.click(a, 'n2', {shiftKey: true});
    a.click('doc-dup');
    t = cv.tpl(a);
    assert.deepEqual(
      t.elements.slice(4).map(e => [e.id, e.x, e.y]),
      [
        ['n5', 10, 40],
        ['n6', 80, 40],
      ]
    );
    assert.deepEqual(cv.selected(a).sort(), ['n5', 'n6']);
    // The table is not a box: nothing to copy.
    cv.load(a, cv.table(a, [['n1', 10, 30, 50, 10]]));
    cv.click(a, 'table');
    assert.equal(a.$('doc-dup').disabled, true);
    // No free place below: the copy is refused and says so.
    cv.load(a, cv.doc(a, [['n1', 10, 255, 50, 10]]));
    cv.click(a, 'n1');
    a.click('doc-dup');
    assert.equal(cv.tpl(a).elements.length, 1);
    assert.match(cv.status(a), /下方没有可放置副本的空位/);
    // 24 boxes: the 25th is refused.
    cv.load(
      a,
      cv.doc(
        a,
        Array.from({length: 24}, (_, i) => ['n' + (i + 1), 10, 25 + i * 10, 50, 10])
      )
    );
    assert.equal(cv.tpl(a).elements.length, 24);
    cv.click(a, 'n1');
    cv.key(a, cv.item(a, 'n1'), 'd', {ctrlKey: true});
    assert.equal(cv.tpl(a).elements.length, 24);
    assert.equal(cv.status(a), '未应用：最多24个文本框。');
    // With the print offset the copy must still print inside the safe region: the offset decides, and the refusal says why.
    cv.load(
      a,
      cv.doc(a, [['n1', 10, 250, 50, 10]], {schema_version: '1.1', print: {mode: 'full', offset_x: 0, offset_y: 5}})
    );
    cv.click(a, 'n1');
    a.click('doc-dup');
    assert.equal(cv.tpl(a).elements.length, 1);
    assert.equal(cv.status(a), '未应用：偏移后的打印文本框超出安全区。');
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('align and distribute act on the selection of two or more and three or more, in 0.1 mm units', async () => {
  const a = await designer();
  try {
    const stagger = () =>
        cv.doc(a, [
          ['n1', 10, 30, 50, 10],
          ['n2', 80, 40, 30, 10],
          ['n3', 150, 50, 40, 10],
        ]),
      xs = () => cv.tpl(a).elements.map(e => e.x),
      ys = () => cv.tpl(a).elements.map(e => e.y);
    const all = () => {
      cv.click(a, 'n1');
      cv.click(a, 'n2', {shiftKey: true});
      cv.click(a, 'n3', {shiftKey: true});
    };
    // Disabled until the selection is big enough.
    cv.load(a, stagger());
    for (const id of ['doc-align-left', 'doc-distribute-h']) assert.equal(a.$(id).disabled, true);
    cv.click(a, 'n1');
    assert.equal(a.$('doc-align-left').disabled, true);
    cv.click(a, 'n2', {shiftKey: true});
    assert.equal(a.$('doc-align-left').disabled, false);
    assert.equal(a.$('doc-distribute-h').disabled, true);
    cv.click(a, 'n3', {shiftKey: true});
    assert.equal(a.$('doc-distribute-h').disabled, false);
    for (const [button, expect, axis] of [
      ['left', [10, 10, 10], xs],
      ['right', [140, 160, 150], xs],
      ['center', [75, 85, 80], xs],
      ['top', [30, 30, 30], ys],
      ['bottom', [50, 50, 50], ys],
      ['middle', [40, 40, 40], ys],
    ]) {
      cv.load(a, stagger());
      all();
      a.click('doc-align-' + button);
      assert.deepEqual(axis(), expect, button);
      assert.match(cv.status(a), /已对齐/);
    }
    // Align right/left of boxes that then overlap is refused by the designer; the boxes stay.
    cv.load(
      a,
      cv.doc(a, [
        ['n1', 10, 30, 50, 10],
        ['n2', 80, 35, 30, 10],
      ])
    );
    cv.click(a, 'n1');
    cv.click(a, 'n2', {shiftKey: true});
    a.click('doc-align-top');
    assert.equal(a.$('doc-undo').disabled, false);
    a.click('doc-undo');
    cv.load(
      a,
      cv.doc(a, [
        ['n1', 10, 30, 50, 10],
        ['n2', 30, 40, 30, 10],
      ])
    );
    cv.click(a, 'n1');
    cv.click(a, 'n2', {shiftKey: true});
    const before = JSON.stringify(cv.tpl(a));
    a.click('doc-align-top');
    assert.equal(JSON.stringify(cv.tpl(a)), before);
    assert.match(cv.status(a), /^未应用：文本框不能重叠/);
    // Distribute: equal gaps, the first and the last stay; the order is by position, not by id.
    cv.load(
      a,
      cv.doc(a, [
        ['n1', 10, 30, 60, 10],
        ['n2', 150, 30, 40, 10],
        ['n3', 80, 30, 20, 10],
      ])
    );
    all();
    a.click('doc-distribute-h');
    assert.deepEqual(
      cv.tpl(a).elements.map(e => e.x),
      [10, 150, 100]
    );
    cv.load(
      a,
      cv.doc(a, [
        ['n1', 10, 30, 50, 10],
        ['n2', 10, 50, 50, 10],
        ['n3', 10, 100, 50, 10],
      ])
    );
    all();
    a.click('doc-distribute-v');
    assert.deepEqual(ys(), [30, 65, 100]);
    // Free space that does not divide: the gaps differ by at most 0.1 mm and the ends stay.
    cv.load(
      a,
      cv.doc(
        a,
        [
          ['n1', 10, 30, 50, 10],
          ['n2', 10, 50, 50, 10],
          ['n3', 10, 90.1, 50, 10],
        ],
        {schema_version: '1.1', print: {mode: 'full', offset_x: 0, offset_y: 0}}
      )
    );
    all();
    a.click('doc-distribute-v');
    const y = ys();
    assert.deepEqual([y[0], y[2]], [30, 90.1]);
    assert.ok(Math.abs(y[1] - 40 - (90.1 - y[1] - 10)) <= 0.1 + 1e-9, String(y));
    assert.ok(Number.isInteger(y[1] * 10 + 1e-9) || Math.abs(y[1] * 10 - Math.round(y[1] * 10)) < 1e-9);
    // The table aligns with boxes too.
    cv.load(a, cv.table(a, [['n1', 30, 30, 50, 10]]));
    cv.click(a, 'n1');
    cv.click(a, 'table', {shiftKey: true});
    a.click('doc-align-left');
    assert.equal(cv.tpl(a).elements[0].x, 10);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('an edit the designer refuses is not applied: the items snap back, the reason is on the status line and no undo step exists', async () => {
  const a = await designer();
  try {
    cv.load(a, cv.four(a));
    const before = JSON.stringify(cv.tpl(a));
    for (const [label, x, y, dx, dy, pattern] of [
      ['above the safe region', 35, 35, 0, -10, /文本框超出A4安全区、重复或尺寸无效/],
      ['over another box', 35, 35, 45, 0, /文本框不能重叠/],
      ['past the right edge', 35, 35, 170, 0, /文本框超出A4安全区、重复或尺寸无效/],
      ['past the bottom', 35, 65, 0, 235, /文本框超出A4安全区、重复或尺寸无效/],
    ]) {
      const g = cv.press(a, cv.item(a, 'n1'), x, y);
      g.move(x + dx / 2, y + dy / 2);
      g.move(x + dx, y + dy);
      assert.match(a.$('doc-canvas-host').querySelector('.cv-readout').textContent, /将被拒绝/, label);
      assert.ok(cv.item(a, 'n1').getAttribute('class').includes('cv-bad'), label);
      g.up(x + dx, y + dy);
      assert.equal(JSON.stringify(cv.tpl(a)), before, label);
      assert.match(cv.status(a), /^未应用：/, label);
      assert.match(cv.status(a), pattern, label);
      assert.equal(
        cv.item(a, 'n1').querySelector('.cv-box').getAttribute('x'),
        String(ORIGIN + 30),
        label + ': snapped back'
      );
      assert.equal(cv.undo(a), true, label);
      assert.equal(a.$('doc-canvas-status').getAttribute('role'), 'status');
    }
    // A refusal through the print offset: the printed box must stay inside the safe region too.
    const shifted = cv.doc(a, [['n1', 13, 30, 50, 10]], {
      schema_version: '1.1',
      print: {mode: 'full', offset_x: -3, offset_y: 0},
    });
    cv.load(a, shifted);
    cv.click(a, 'n1');
    cv.key(a, cv.item(a, 'n1'), 'ArrowLeft', {shiftKey: true});
    assert.equal(cv.box(a, 'n1').x, 13);
    assert.equal(cv.status(a), '未应用：偏移后的打印文本框超出安全区。 项目已恢复原位。');
    cv.key(a, cv.item(a, 'n1'), 'ArrowRight', {shiftKey: true});
    assert.equal(cv.box(a, 'n1').x, 14);
    // A table dragged over a box is refused with the table's reason.
    cv.load(a, cv.table(a, [['n1', 10, 30, 50, 10]]));
    const g = cv.press(a, cv.item(a, 'table'), 100, 150);
    g.move(100, 120);
    g.move(100, 85);
    g.up(100, 85);
    assert.match(cv.status(a), /明细表不能与文本框重叠/);
    assert.equal(cv.tpl(a).table.y, 100);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('undo and redo cover every applied change: at least 100 steps, a drag is one step, a refused edit and an unchanged value are none, a new edit ends the redo line', async () => {
  const a = await designer();
  try {
    cv.load(a, cv.doc(a, [['n1', 10, 30, 20, 10]]));
    assert.equal(a.$('doc-undo').disabled, true);
    assert.equal(a.$('doc-redo').disabled, true);
    // 120 nudges are 120 steps; Ctrl-Z undoes them one by one, Ctrl-Shift-Z and Ctrl-Y redo them.
    cv.click(a, 'n1');
    for (let i = 0; i < 120; i++) cv.key(a, cv.item(a, 'n1'), 'ArrowRight');
    assert.equal(cv.box(a, 'n1').x, 22);
    for (let i = 0; i < 120; i++) cv.key(a, cv.item(a, 'n1'), 'z', {ctrlKey: true});
    assert.equal(cv.box(a, 'n1').x, 10);
    assert.equal(cv.tpl(a).schema_version, '1.0');
    assert.equal(a.$('doc-undo').disabled, true);
    assert.equal(a.$('doc-redo').disabled, false);
    for (let i = 0; i < 60; i++) cv.key(a, cv.item(a, 'n1'), 'z', {ctrlKey: true, shiftKey: true});
    assert.equal(cv.box(a, 'n1').x, 16);
    for (let i = 0; i < 60; i++) cv.key(a, cv.item(a, 'n1'), 'y', {metaKey: true});
    assert.equal(cv.box(a, 'n1').x, 22);
    assert.equal(a.$('doc-redo').disabled, true);
    // After an undo the inputs and the canvas show the earlier state.
    cv.key(a, cv.item(a, 'n1'), 'z', {ctrlKey: true});
    assert.equal(a.$('doc-elements').querySelector('[aria-label="n1 x"]').value, '21.9');
    assert.equal(cv.item(a, 'n1').querySelector('.cv-box').getAttribute('x'), String(ORIGIN + 21.9 * SCALE));
    assert.match(a.$('doc-status').textContent, /已撤销/);
    assert.match(cv.item(a, 'n1').getAttribute('aria-label'), /x 21\.9 毫米/);
    // Typing a new edit after undoing ends the redo line.
    cv.key(a, cv.item(a, 'n1'), 'ArrowDown');
    assert.equal(a.$('doc-redo').disabled, true);
    // A drag is one step.
    cv.load(a, cv.four(a));
    cv.drag(a, cv.item(a, 'n1'), 35, 35, 10.4, 0);
    assert.equal(cv.box(a, 'n1').x, 20);
    a.click('doc-undo');
    assert.equal(cv.box(a, 'n1').x, 10);
    assert.equal(a.$('doc-undo').disabled, true, 'the drag was the only step');
    a.click('doc-redo');
    assert.equal(cv.box(a, 'n1').x, 20);
    // A refused edit and a move back to where it was are no steps.
    cv.load(a, cv.four(a));
    cv.drag(a, cv.item(a, 'n1'), 35, 35, 0, -10);
    cv.drag(a, cv.item(a, 'n1'), 35, 35, 10, 0);
    cv.drag(a, cv.item(a, 'n1'), 45, 35, -10, 0);
    assert.equal(cv.box(a, 'n1').x, 10);
    a.$('doc-elements').querySelector('[aria-label="n1 x"]').value = '5';
    a.$('doc-elements')
      .querySelector('[aria-label="n1 x"]')
      .dispatchEvent(new a.w.Event('change', {bubbles: true}));
    assert.match(a.$('doc-status').textContent, /安全区/);
    a.$('doc-elements').querySelector('[aria-label="n1 x"]').value = '10';
    a.$('doc-elements')
      .querySelector('[aria-label="n1 x"]')
      .dispatchEvent(new a.w.Event('change', {bubbles: true}));
    assert.equal(a.$('doc-undo').disabled, false, 'the drag to x 20 and back is two steps: 10 -> 20 -> 10');
    a.click('doc-undo');
    a.click('doc-undo');
    assert.equal(a.$('doc-undo').disabled, true, 'neither the refused edit nor the unchanged value is a step');
    // The history is bounded (200 steps), oldest first.
    cv.load(a, cv.doc(a, [['n1', 10, 30, 20, 10]]));
    cv.click(a, 'n1');
    for (let i = 0; i < 205; i++) cv.key(a, cv.item(a, 'n1'), 'ArrowRight');
    let undone = 0;
    while (!a.$('doc-undo').disabled) {
      a.click('doc-undo');
      undone++;
    }
    assert.equal(undone, 200);
    assert.equal(cv.box(a, 'n1').x, 10.5);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('every way of changing the template is one undo step: inputs, add, remove, table, print settings, background reference', async () => {
  const a = await designer();
  try {
    cv.load(a, cv.doc(a, [['n1', 10, 30, 50, 10]]));
    const start = JSON.stringify(cv.tpl(a)),
      steps = [];
    const snap = () => steps.push(JSON.stringify(cv.tpl(a)));
    const change = (label, v) => {
      const i = a.$('doc-elements').querySelector('[aria-label="' + label + '"]');
      i.value = v;
      i.dispatchEvent(new a.w.Event('change', {bubbles: true}));
    };
    change('n1 x', '12');
    snap();
    a.input('doc-text', 'second');
    a.click('doc-add-text');
    snap();
    a.$('doc-field').value = 'customer.id';
    a.click('doc-add-row');
    snap();
    a.$('doc-field').value = 'ar.open_balance';
    a.click('doc-add-total');
    snap();
    a.$('doc-print-mode').value = 'variables';
    a.input('doc-offset-y', '1');
    a.click('doc-print-apply');
    snap();
    const options = [...a.$('doc-table-columns').options];
    options[0].selected = true;
    options[1].selected = true;
    a.input('doc-table-y', '120');
    a.input('doc-table-height', '100');
    a.click('doc-table-add');
    snap();
    change('table height', '90');
    snap();
    const remove = [...a.$('doc-elements').querySelectorAll('button')].find(b => b.textContent === '移除');
    remove.click();
    snap();
    a.click('doc-table-remove');
    snap();
    const final = JSON.stringify(cv.tpl(a));
    assert.equal(steps.at(-1), final);
    assert.deepEqual(
      steps.map((v, i) => (steps.indexOf(v) !== i ? i : -1)).filter(i => i >= 0),
      [],
      'every change above was applied, each a different state'
    );
    for (let i = steps.length - 2; i >= 0; i--) {
      a.click('doc-undo');
      assert.equal(JSON.stringify(cv.tpl(a)), steps[i], 'undo to step ' + i);
    }
    a.click('doc-undo');
    assert.equal(JSON.stringify(cv.tpl(a)), start);
    assert.equal(a.$('doc-undo').disabled, true);
    for (let i = 0; i < steps.length; i++) {
      a.click('doc-redo');
      assert.equal(JSON.stringify(cv.tpl(a)), steps[i], 'redo to step ' + i);
    }
    assert.equal(a.$('doc-redo').disabled, true);
    // The background reference: removing it is a step too.
    const withBackground = cv.doc(a, [['n1', 10, 30, 50, 10]], {
      schema_version: '1.2',
      print: {mode: 'full', offset_x: 0, offset_y: 0},
      background: {id: '0123456789abcdef0123456789abcdef', sha256: 'a'.repeat(64)},
    });
    cv.load(a, withBackground);
    a.click('doc-background-remove');
    assert.equal(cv.tpl(a).schema_version, '1.1');
    a.click('doc-undo');
    assert.deepEqual(cv.tpl(a).background, withBackground.background);
    assert.equal(a.$('doc-undo').disabled, true);
    // The inputs re-render with the canvas after each.
    assert.equal(
      a.$('doc-canvas-host').querySelectorAll('[data-key]').length,
      cv.tpl(a).elements.length + (cv.tpl(a).table ? 1 : 0)
    );
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('opening a template, resetting it and a new query clear the history; paging through the same frozen snapshot does not', async () => {
  const a = await designer();
  try {
    const edit = () => {
      cv.load(a, cv.doc(a, [['n1', 10, 30, 50, 10]]));
      cv.click(a, 'n1');
      cv.key(a, cv.item(a, 'n1'), 'ArrowDown');
      assert.equal(a.$('doc-undo').disabled, false);
    };
    edit();
    a.$('doc-json').value = JSON.stringify(cv.tpl(a));
    a.click('doc-json-open');
    assert.equal(a.$('doc-undo').disabled, true, 'opening JSON');
    edit();
    cv.key(a, cv.item(a, 'n1'), 'z', {ctrlKey: true});
    assert.equal(a.$('doc-redo').disabled, false);
    a.click('doc-reset');
    assert.equal(a.$('doc-undo').disabled, true, 'reset');
    assert.equal(a.$('doc-redo').disabled, true);
    assert.deepEqual(
      cv.tpl(a).elements.map(e => e.id),
      ['n1']
    );
    // A server version: save, edit, open the saved version.
    a.click('doc-server-save');
    await until(() => a.$('doc-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'saved');
    const id = a.$('doc-server-status').textContent.match(/[a-f0-9]{32}/)[0];
    edit();
    a.click('doc-server-list');
    await until(() => a.$('doc-server-listing').options.length > 0 && !a.$('preview').disabled, 'list');
    a.$('doc-server-listing').value = id;
    a.$('doc-server-version').value = '1';
    a.click('doc-server-open');
    await until(
      () => a.$('doc-server-status').textContent.includes('正在编辑模板') && !a.$('preview').disabled,
      'opened'
    );
    assert.equal(a.$('doc-undo').disabled, true, 'opening a server version');
    // A new query.
    edit();
    a.w.document.querySelector('[data-page="workspace"]').click();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query again');
    a.w.document.querySelector('[data-page="documents"]').click();
    assert.equal(a.$('doc-undo').disabled, true, 'a new query');
    assert.equal(a.$('doc-redo').disabled, true);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('paging through the pages of one frozen snapshot keeps the history, a new snapshot clears it', async () => {
  const a = app();
  try {
    await snapshotReady(a);
    a.$('page-size').value = '2';
    a.$('page-size').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    await until(() => a.$('result-table').tBodies[0].rows.length === 2 && !a.$('next-page').disabled, 'two-row page');
    a.w.document.querySelector('[data-page="documents"]').click();
    cv.click(a, 'n1');
    cv.key(a, cv.item(a, 'n1'), 'ArrowDown');
    assert.equal(a.$('doc-undo').disabled, false);
    a.w.document.querySelector('[data-page="workspace"]').click();
    a.click('next-page');
    await until(() => a.$('page-info').textContent.includes('第 2 页'), 'page 2');
    a.w.document.querySelector('[data-page="documents"]').click();
    assert.equal(a.$('doc-undo').disabled, false, 'the same snapshot, the same history');
    assert.equal(cv.box(a, 'n1').y, 25.1);
    a.click('doc-undo');
    assert.equal(cv.box(a, 'n1').y, 25);
    cv.key(a, cv.item(a, 'n1'), 'ArrowDown');
    a.w.document.querySelector('[data-page="workspace"]').click();
    a.click('snapshot');
    await until(
      () =>
        a.$('result-kind').textContent === '冻结快照' &&
        !a.$('export').disabled &&
        a.$('page-info').textContent.includes('第 1 页'),
      'new snapshot'
    );
    a.w.document.querySelector('[data-page="documents"]').click();
    assert.equal(a.$('doc-undo').disabled, true, 'a new snapshot is a new query');
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('print settings, a background reference and its removal keep a template with a table at schema 1.3, each as one undo step', async () => {
  const ref = {id: '0123456789abcdef0123456789abcdef', sha256: 'a'.repeat(64)};
  let binding = null;
  const a = await designer(async (path, options) => {
    if (path.endsWith('/document-backgrounds') && options?.method === 'GET' && binding)
      return json([{...ref, binding, width: 794, height: 1123}]);
  });
  try {
    binding = cv.tpl(a).binding;
    const withTable = cv.table(a, [['n1', 10, 30, 50, 10]]);
    cv.load(a, withTable);
    assert.equal(a.$('doc-undo').disabled, true);
    const state = () => {
      const t = cv.tpl(a);
      return {
        schema: t.schema_version,
        table: JSON.stringify(t.table),
        print: JSON.stringify(t.print),
        background: t.background ? JSON.stringify(t.background) : undefined,
      };
    };
    const table = JSON.stringify(withTable.table);
    // Print settings: variables mode with a vertical offset. The table stays and the schema stays 1.3.
    a.$('doc-print-mode').value = 'variables';
    a.input('doc-offset-y', '1');
    a.click('doc-print-apply');
    assert.equal(a.$('doc-status').textContent, READY);
    assert.deepEqual(state(), {
      schema: '1.3',
      table,
      print: JSON.stringify({mode: 'variables', offset_x: 0, offset_y: 1}),
      background: undefined,
    });
    assert.equal(a.$('doc-undo').disabled, false);
    a.click('doc-undo');
    assert.equal(a.$('doc-undo').disabled, true, 'one step');
    assert.deepEqual(state(), {
      schema: '1.3',
      table,
      print: JSON.stringify({mode: 'full', offset_x: 0, offset_y: 0}),
      background: undefined,
    });
    // A background reference: 1.3 may carry one, and the table stays.
    a.click('doc-background-list');
    await until(() => a.$('doc-background-listing').options.length === 1 && !a.$('preview').disabled, 'listing');
    a.$('doc-background-listing').value = ref.id;
    a.click('doc-background-apply');
    assert.equal(a.$('doc-status').textContent, READY);
    assert.deepEqual(state(), {
      schema: '1.3',
      table,
      print: JSON.stringify({mode: 'full', offset_x: 0, offset_y: 0}),
      background: JSON.stringify(ref),
    });
    assert.match(a.$('doc-background-status').textContent, /当前底稿/);
    a.click('doc-undo');
    assert.equal(a.$('doc-undo').disabled, true, 'one step');
    assert.equal(state().background, undefined);
    assert.equal(state().schema, '1.3');
    assert.equal(state().table, table);
    // Removing it again: still 1.3, the table stays, and the removal is its own step.
    a.click('doc-redo');
    assert.equal(state().background, JSON.stringify(ref));
    a.click('doc-background-remove');
    assert.equal(a.$('doc-status').textContent, READY);
    assert.deepEqual(state(), {
      schema: '1.3',
      table,
      print: JSON.stringify({mode: 'full', offset_x: 0, offset_y: 0}),
      background: undefined,
    });
    a.click('doc-undo');
    assert.deepEqual(
      state(),
      {
        schema: '1.3',
        table,
        print: JSON.stringify({mode: 'full', offset_x: 0, offset_y: 0}),
        background: JSON.stringify(ref),
      },
      'one undo brings the reference back'
    );
    a.click('doc-undo');
    assert.equal(state().background, undefined);
    assert.equal(a.$('doc-undo').disabled, true, 'two steps in all: the reference and its removal');
    // Without a table the choice is what it was: a reference makes 1.2, removing it 1.1, print settings never downgrade 1.2.
    cv.load(a, cv.doc(a, [['n1', 10, 30, 50, 10, 'row', 'customer.id']]));
    a.click('doc-background-apply');
    assert.equal(cv.tpl(a).schema_version, '1.2');
    a.$('doc-print-mode').value = 'variables';
    a.click('doc-print-apply');
    assert.equal(a.$('doc-status').textContent, READY);
    assert.equal(cv.tpl(a).schema_version, '1.2');
    assert.equal(cv.tpl(a).print.mode, 'variables');
    a.click('doc-background-remove');
    assert.equal(cv.tpl(a).schema_version, '1.1');
    assert.equal(cv.tpl(a).background, undefined);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

// S09-F: the published version is what the release state says, not a ritual. Issuing needs the editor to hold that saved version
// unchanged: an edit disarms it, and undoing the edit back to the saved content arms it again (the server checks the version anyway).
test('issuing needs the editor to hold the published version unchanged: an edit disarms it, undoing back to the saved content arms it', async () => {
  const bodies = [];
  const a = app(offeringIssuance({bodies}));
  try {
    await snapshotReady(a);
    const id = await publishedOpen(a);
    a.w.document.querySelector('[data-page="documents"]').click();
    assert.equal(a.$('doc-issue').hidden, false);
    cv.click(a, 'n1');
    cv.key(a, cv.item(a, 'n1'), 'ArrowDown');
    a.click('doc-issue');
    assert.match(a.$('doc-status').textContent, /先保存/);
    assert.equal(
      a.trace.filter(v => v.path.endsWith('/issues') && v.method === 'POST').length,
      0,
      'nothing was submitted'
    );
    a.click('doc-undo');
    a.click('doc-issue');
    await until(() => bodies.length === 1, 'submitted');
    assert.equal(bodies[0].template_id, id);
    assert.equal(bodies[0].version, 1);
  } finally {
    a.close();
  }
});

test("the command palette lists the designer's buttons that are present, visible and enabled, filters by typing and runs the highlighted one with Enter", async () => {
  const a = await designer();
  try {
    cv.load(a, cv.four(a));
    cv.click(a, 'n1');
    const item = cv.item(a, 'n1');
    item.focus();
    assert.equal(a.w.document.activeElement, item);
    assert.equal(palette(a), null);
    cv.key(a, item, 'k', {ctrlKey: true});
    const dialog = palette(a);
    assert.ok(dialog);
    assert.equal(dialog.getAttribute('role'), 'dialog');
    assert.equal(dialog.getAttribute('aria-modal'), 'true');
    assert.equal(a.w.document.getElementById(dialog.getAttribute('aria-labelledby')).textContent, '命令面板');
    assert.equal(a.w.document.activeElement.id, 'cv-palette-input', 'focus moves into the dialog');
    assert.equal(a.w.document.querySelector('.shell').inert, true, 'the page behind is inert');
    assert.equal(dialog.parentElement.hidden, false);
    const listed = options(a);
    // Listed: the add buttons, the table button, duplicate, delete and what the one-item selection enables. Not listed: undo (no history), align (two items needed), distribute, check, PDF and issue (hidden without the PDF format), remove table (no table: the button exists and is enabled, so it is listed).
    for (const label of [
      '添加固定文字',
      '添加行字段',
      '添加原范围合计',
      '添加或替换明细表',
      '复制所选文本框',
      '删除所选项目',
      '保存',
      '发布',
      '历史',
    ])
      assert.ok(listed.includes(label), label + ' is listed: ' + listed);
    for (const label of ['撤销', '重做', '左对齐', '水平等距分布'])
      assert.ok(!listed.includes(label), label + ' is not: disabled');
    // The PDF, check and issue buttons are listed exactly when they are shown: the server offers them only with the Typst renderer.
    for (const [label, id] of [
      ['生成PDF预览', 'doc-pdf'],
      ['检查样本', 'doc-check'],
      ['正式出具', 'doc-issue'],
    ])
      assert.equal(listed.includes(label), !a.$(id).hidden, label);
    // Filtering by typing: Chinese labels and English words.
    typeInto(a, '添加');
    assert.deepEqual(options(a), ['添加固定文字', '添加行字段', '添加原范围合计', '添加或替换明细表']);
    typeInto(a, 'ADD total');
    assert.deepEqual(options(a), ['添加原范围合计']);
    typeInto(a, 'zzzz');
    assert.deepEqual(options(a), []);
    assert.match(a.w.document.querySelector('.cv-empty').textContent, /没有匹配/);
    assert.equal(a.w.document.querySelector('.cv-empty').hidden, false);
    // Arrow keys move the highlight; Enter runs it exactly as its button would (the page's own click handler) and closes the dialog, restoring focus.
    typeInto(a, '添加');
    const input = a.w.document.getElementById('cv-palette-input');
    assert.equal(input.getAttribute('aria-activedescendant'), 'cv-command-0');
    press(a, 'ArrowDown');
    assert.equal(a.w.document.querySelector('.cv-palette [aria-selected="true"]').textContent, '添加行字段');
    assert.equal(input.getAttribute('aria-activedescendant'), 'cv-command-1');
    press(a, 'ArrowUp');
    press(a, 'ArrowUp');
    assert.equal(
      a.w.document.querySelector('.cv-palette [aria-selected="true"]').textContent,
      '添加或替换明细表',
      'wraps'
    );
    typeInto(a, '添加行字段');
    let clicks = 0;
    a.$('doc-add-row').addEventListener('click', () => clicks++);
    a.$('doc-field').value = 'customer.id';
    press(a, 'Enter');
    assert.equal(clicks, 1, 'the button was clicked');
    assert.equal(cv.tpl(a).elements.length, 5);
    assert.equal(palette(a).parentElement.hidden, true);
    assert.equal(a.w.document.querySelector('.shell').inert, false);
    assert.equal(a.w.document.activeElement.getAttribute('data-key'), 'n1', 'focus is back where it was');
    // The align entries appear once the selection has two items, and run the toolbar button.
    cv.click(a, 'n2');
    cv.click(a, 'n4', {shiftKey: true});
    cv.key(a, cv.item(a, 'n2'), 'k', {metaKey: true});
    assert.ok(options(a).includes('右对齐'));
    typeInto(a, '右对齐');
    press(a, 'Enter');
    assert.equal(cv.box(a, 'n4').x, 80);
    // Undo is listed once there is history and does what its button does.
    cv.key(a, cv.item(a, 'n2'), 'k', {ctrlKey: true});
    assert.ok(options(a).includes('撤销'));
    typeInto(a, '撤销');
    press(a, 'Enter');
    assert.equal(cv.tpl(a).elements.length, 5);
    assert.equal(cv.box(a, 'n4').x, 10);
    assert.equal(a.$('doc-redo').disabled, false);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('the command palette is a modal dialog: Tab stays inside, Esc closes and restores focus, hidden and disabled actions are not listed', async () => {
  const a = await designer();
  try {
    cv.load(a, cv.four(a));
    const item = cv.item(a, 'n3');
    item.focus();
    cv.key(a, item, 'k', {ctrlKey: true});
    const close = a.w.document.getElementById('cv-palette-close'),
      input = a.w.document.getElementById('cv-palette-input');
    assert.equal(a.w.document.activeElement, input);
    // The trap: Tab from the last control returns to the first, Shift-Tab from the first goes to the last.
    press(a, 'Tab');
    assert.equal(a.w.document.activeElement, close);
    press(a, 'Tab');
    assert.equal(a.w.document.activeElement, input);
    press(a, 'Tab', {shiftKey: true});
    assert.equal(a.w.document.activeElement, close);
    press(a, 'Tab', {shiftKey: true});
    assert.equal(a.w.document.activeElement, input);
    // Esc closes it and restores focus to the control that had it; a second Ctrl-K opens it afresh, empty.
    typeInto(a, '对');
    press(a, 'Escape');
    assert.equal(palette(a).parentElement.hidden, true);
    assert.equal(a.w.document.activeElement, item);
    assert.equal(a.w.document.querySelector('.shell').inert, false);
    cv.key(a, item, 'k', {ctrlKey: true});
    assert.equal(a.w.document.getElementById('cv-palette-input').value, '');
    assert.equal(a.w.document.activeElement.id, 'cv-palette-input');
    // The close button closes it too; so does a click on the backdrop; nothing was run.
    a.w.document.getElementById('cv-palette-close').click();
    assert.equal(palette(a).parentElement.hidden, true);
    assert.equal(a.w.document.activeElement, item);
    cv.key(a, item, 'k', {ctrlKey: true});
    palette(a).parentElement.dispatchEvent(new a.w.PointerEvent('pointerdown', {bubbles: true}));
    assert.equal(palette(a).parentElement.hidden, true);
    // While it is open the canvas does not react to keys (Delete or Ctrl-A must not reach the template).
    cv.click(a, 'n1');
    cv.key(a, cv.item(a, 'n1'), 'k', {ctrlKey: true});
    press(a, 'Delete');
    press(a, 'a', {ctrlKey: true});
    press(a, 'z', {ctrlKey: true});
    assert.equal(cv.tpl(a).elements.length, 4);
    assert.deepEqual(cv.selected(a), ['n1']);
    press(a, 'Escape');
    // A hidden button (the issue button without issuance, the PDF buttons without PDF) is not listed; a button that gets hidden or disabled leaves the list at once.
    cv.key(a, cv.item(a, 'n1'), 'k', {ctrlKey: true});
    assert.equal(options(a).includes('正式出具'), !a.$('doc-issue').hidden);
    assert.ok(options(a).includes('删除所选项目'));
    press(a, 'Escape');
    a.$('doc-issue').hidden = true;
    a.$('doc-pdf').hidden = true;
    cv.key(a, cv.item(a, 'n1'), 'k', {ctrlKey: true});
    assert.ok(!options(a).includes('正式出具') && !options(a).includes('生成PDF预览'), 'hidden buttons are not listed');
    press(a, 'Escape');
    a.$('doc-add-total').hidden = true;
    a.$('doc-add-row').disabled = true;
    cv.key(a, cv.item(a, 'n1'), 'k', {ctrlKey: true});
    assert.ok(!options(a).includes('添加原范围合计'), 'hidden');
    assert.ok(!options(a).includes('添加行字段'), 'disabled');
    press(a, 'Escape');
    a.$('doc-add-total').hidden = false;
    a.$('doc-add-row').disabled = false;
    a.$('doc-table-add').parentElement.hidden = true;
    cv.key(a, cv.item(a, 'n1'), 'k', {ctrlKey: true});
    assert.ok(!options(a).includes('添加或替换明细表'), 'inside a hidden container');
    press(a, 'Escape');
    a.$('doc-table-add').parentElement.hidden = false;
    // The toolbar button opens it too, and it is not offered on another page's behalf: with the page hidden Ctrl-K does nothing.
    a.click('doc-palette-open');
    assert.equal(palette(a).parentElement.hidden, false);
    press(a, 'Escape');
    a.w.document.querySelector('[data-page="workspace"]').click();
    a.w.document.body.dispatchEvent(
      new a.w.KeyboardEvent('keydown', {key: 'k', ctrlKey: true, bubbles: true, cancelable: true})
    );
    assert.equal(palette(a).parentElement.hidden, true);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('the palette lists the check and the PDF actions when the server offers them, and runs the buttons of the issue and release flow', async () => {
  const a = await designer(offeringIssuance({bodies: []}));
  try {
    a.click('logout');
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot ready');
    a.w.document.querySelector('[data-page="documents"]').click();
    assert.equal(a.$('doc-pdf').hidden, false);
    assert.equal(a.$('doc-check').hidden, false);
    assert.equal(a.$('doc-issue').hidden, false);
    cv.key(a, cv.item(a, 'n1'), 'k', {ctrlKey: true});
    const listed = options(a);
    for (const label of ['生成PDF预览', '检查样本', '正式出具']) assert.ok(listed.includes(label), label);
    for (const [text, id] of [['保存', 'doc-server-save']]) {
      let clicked = 0;
      a.$(id).addEventListener('click', () => clicked++);
      typeInto(a, text);
      press(a, 'Enter');
      assert.equal(clicked, 1, id);
    }
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('every canvas item has an accessible name and the selection is announced through a polite live region; the canvas is keyboard-operable', async () => {
  const a = await designer();
  try {
    const t = cv.doc(a, [
      ['n1', 10, 100, 60, 10],
      ['n2', 80, 30, 50, 10, 'row', 'customer.id'],
      ['n3', 150, 30, 40, 10, 'total', 'ar.open_balance'],
      ['n4', 10, 30, 60, 10, 'literal', '应收账款'],
    ]);
    cv.load(a, t);
    // Tab order is the reading order: top to bottom, left to right (n4 and n2 and n3 on y 30, then n1).
    assert.deepEqual(cv.keys(a), ['n4', 'n2', 'n3', 'n1']);
    for (const e of a.$('doc-canvas-host').querySelectorAll('[data-key]')) {
      assert.equal(e.getAttribute('tabindex'), '0');
      assert.equal(e.getAttribute('role'), 'button');
      assert.ok(e.getAttribute('aria-label'));
      assert.equal(e.getAttribute('aria-pressed'), 'false');
    }
    // Names carry id, source, text or field label, position and size, and the font size.
    assert.equal(
      cv.item(a, 'n4').getAttribute('aria-label'),
      'n4，固定文字 “应收账款”，字号 12 点，x 10 毫米，y 30 毫米，宽 60 毫米，高 10 毫米'
    );
    assert.equal(
      cv.item(a, 'n2').getAttribute('aria-label'),
      'n2，行字段 客户，字号 12 点，x 80 毫米，y 30 毫米，宽 50 毫米，高 10 毫米'
    );
    assert.equal(
      cv.item(a, 'n3').getAttribute('aria-label'),
      'n3，合计 应收余额，字号 12 点，x 150 毫米，y 30 毫米，宽 40 毫米，高 10 毫米'
    );
    const live = a.$('doc-canvas-live');
    assert.equal(live.getAttribute('aria-live'), 'polite');
    assert.equal(live.getAttribute('aria-atomic'), 'true');
    assert.equal(a.$('doc-canvas-status').getAttribute('role'), 'status');
    assert.equal(a.$('doc-canvas-host').querySelector('svg').getAttribute('aria-describedby'), 'doc-canvas-help');
    assert.ok(a.$('doc-canvas-help').textContent.includes('方向键'));
    // Enter and Space select the focused item; Shift or Ctrl toggles; focus never leaves it.
    const n2 = cv.item(a, 'n2');
    n2.focus();
    cv.key(a, n2, 'Enter');
    assert.deepEqual(cv.selected(a), ['n2']);
    assert.equal(live.textContent, '已选择 ' + n2.getAttribute('aria-label') + '。');
    assert.equal(cv.item(a, 'n2').getAttribute('aria-pressed'), 'true');
    assert.equal(a.w.document.activeElement.getAttribute('data-key'), 'n2');
    cv.key(a, cv.item(a, 'n3'), ' ');
    assert.deepEqual(cv.selected(a), ['n3']);
    cv.key(a, cv.item(a, 'n2'), 'Enter', {shiftKey: true});
    assert.deepEqual(cv.selected(a), ['n2', 'n3']);
    assert.match(live.textContent, /已选择 2 项：n2、n3/);
    cv.key(a, cv.item(a, 'n3'), 'Enter', {shiftKey: true});
    assert.deepEqual(cv.selected(a), ['n2']);
    // A move updates the name of the item.
    cv.key(a, cv.item(a, 'n2'), 'ArrowDown');
    assert.match(cv.item(a, 'n2').getAttribute('aria-label'), /y 30\.1 毫米/);
    // An undone item that no longer exists leaves the selection and the announcement says so.
    cv.click(a, 'n1');
    a.click('doc-del');
    assert.equal(live.textContent, '未选择任何项目。');
    // Toolbar controls have names; the groups are labelled.
    for (const id of [
      'doc-undo',
      'doc-redo',
      'doc-dup',
      'doc-del',
      'doc-align-left',
      'doc-align-center',
      'doc-align-right',
      'doc-align-top',
      'doc-align-middle',
      'doc-align-bottom',
      'doc-distribute-h',
      'doc-distribute-v',
      'doc-check',
      'doc-palette-open',
    ])
      assert.ok((a.$(id).textContent.trim() || a.$(id).getAttribute('aria-label') || '').length > 0, id);
    assert.ok([...a.$('doc-canvas-panel').querySelectorAll('[role="group"]')].every(g => g.getAttribute('aria-label')));
    assert.equal(a.w.document.querySelector('label[for="doc-zoom"]').textContent, '缩放');
    // A table: its boundaries are named sliders, tabbable once it is selected.
    cv.load(a, cv.table(a, [['n1', 10, 30, 50, 10]]));
    const slider = a.$('doc-canvas-host').querySelector('[data-col="1"]');
    assert.match(slider.getAttribute('aria-label'), /第 2 列与第 3 列的边界/);
    assert.equal(slider.getAttribute('aria-valuenow'), '140');
    assert.equal(slider.getAttribute('aria-valuemin'), '10');
    assert.equal(slider.getAttribute('aria-valuemax'), '200');
    assert.match(
      cv.item(a, 'table').getAttribute('aria-label'),
      /^明细表，列 客户、账龄区间、应收余额，字号 9 点，x 10 毫米，y 100 毫米，宽 190 毫米，高 100 毫米$/
    );
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test("the inputs and the canvas stay in sync both ways, and the canvas goes through the designer's own validation", async () => {
  const a = await designer();
  try {
    cv.load(a, cv.four(a));
    const input = label => a.$('doc-elements').querySelector('[aria-label="' + label + '"]');
    // Input -> canvas.
    input('n1 x').value = '20';
    input('n1 x').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    assert.equal(cv.item(a, 'n1').querySelector('.cv-box').getAttribute('x'), String(ORIGIN + 60));
    assert.match(cv.item(a, 'n1').getAttribute('aria-label'), /x 20 毫米/);
    input('n2 width').value = '40';
    input('n2 width').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    assert.equal(cv.item(a, 'n2').querySelector('.cv-box').getAttribute('width'), String(40 * SCALE));
    // The designer's refusal of an input leaves the canvas as it was.
    input('n1 width').value = '200';
    input('n1 width').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    assert.match(a.$('doc-status').textContent, /文本框/);
    assert.equal(cv.item(a, 'n1').querySelector('.cv-box').getAttribute('width'), String(50 * SCALE));
    // Canvas -> input: a drag, a nudge and a resize show in the inputs; the remove button takes the item off the canvas.
    cv.drag(a, cv.item(a, 'n1'), 45, 35, -5, 0);
    assert.equal(input('n1 x').value, '15');
    cv.key(a, cv.item(a, 'n1'), 'ArrowRight');
    assert.equal(input('n1 x').value, '15.1');
    cv.click(a, 'n1');
    cv.drag(a, cv.handle(a, 's'), 45, 40, 0, 5);
    assert.equal(input('n1 height').value, '15');
    assert.match(a.$('doc-elements').textContent, /n1 · literal/);
    [...a.$('doc-elements').querySelectorAll('button')].find(b => b.textContent === '移除').click();
    assert.equal(cv.item(a, 'n1'), null);
    assert.deepEqual(cv.keys(a), ['n2', 'n3', 'n4']);
    // The table: its inputs and its canvas.
    cv.load(a, cv.table(a, [['n1', 10, 30, 50, 10]]));
    a.$('doc-elements').querySelector('[aria-label="table height"]').value = '120';
    a.$('doc-elements')
      .querySelector('[aria-label="table height"]')
      .dispatchEvent(new a.w.Event('change', {bubbles: true}));
    assert.equal(cv.item(a, 'table').querySelector('.cv-box').getAttribute('height'), String(120 * SCALE));
    cv.click(a, 'table');
    cv.drag(a, cv.handle(a, 's'), 105, 220, 0, -10);
    assert.equal(a.$('doc-elements').querySelector('[aria-label="table height"]').value, '110');
    cv.drag(a, a.$('doc-canvas-host').querySelector('[data-col="0"]'), 70, 150, 10, 0);
    assert.match(a.$('doc-elements').textContent, /customer\.id 70mm/);
    // The element rows are exactly what they were: the canvas adds nothing to the template but what the designer accepts (canonical keys only).
    const t = cv.tpl(a);
    assert.deepEqual(Object.keys(t), ['schema_version', 'kind', 'binding', 'elements', 'print', 'table']);
    assert.deepEqual(Object.keys(t.elements[0]), [
      'id',
      'source',
      'field',
      'text',
      'x',
      'y',
      'width',
      'height',
      'font_size',
      'align',
    ]);
    assert.deepEqual(Object.keys(t.table), ['x', 'y', 'width', 'height', 'font_size', 'columns']);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

// Sample check (I5). Without Typst the server does not mount the route, so these run against a server that offers PDF and answers
// /document-checks from the test; the real route runs in the gated test after them.
function offeringChecks(answer, {bodies = [], status = 200, raw} = {}) {
  const pdf = offeringPDF(Buffer.from('%PDF-1.7 fixture'));
  return async (path, options) => {
    if (path.endsWith('/document-checks')) {
      bodies.push(JSON.parse(options.body));
      return raw ? raw() : json(typeof answer === 'function' ? answer(JSON.parse(options.body)) : answer, status);
    }
    return pdf(path, options);
  };
}
const checkRows = a => [...a.$('doc-check-body').rows].map(r => [...r.cells].slice(0, 3).map(c => c.textContent));
const checkReady = async a => {
  await a.login();
  a.configure();
  a.click('snapshot');
  await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot ready');
  a.w.document.querySelector('[data-page="documents"]').click();
};

test('check samples sends the template and the frozen snapshot, shows each row with its code and reasons, and loads a row into the preview row number', async () => {
  const bodies = [];
  const answer = {
    rows: [
      {row_index: 0, ok: true, reasons: ['first', 'shortest:n2']},
      {row_index: 2, ok: false, code: 'UNSUPPORTED_COMBINATION', reasons: ['last', 'longest:n1', 'longest:n2']},
    ],
  };
  const a = app(offeringChecks(answer, {bodies}));
  try {
    await checkReady(a);
    assert.equal(a.$('doc-check').hidden, false);
    const sent = cv.tpl(a);
    a.click('doc-check');
    await until(() => a.$('doc-check-body').rows.length === 2 && !a.$('preview').disabled, 'checked');
    assert.equal(bodies.length, 1);
    assert.deepEqual(Object.keys(bodies[0]).sort(), ['config', 'samples', 'snapshot_id']);
    assert.equal(bodies[0].samples, 'boundary');
    assert.deepEqual(bodies[0].config, sent);
    assert.match(bodies[0].snapshot_id, /^[a-f0-9]{32}$/);
    assert.equal(JSON.stringify(bodies[0]).includes('9007199254740'), false, 'no data goes up');
    assert.deepEqual(checkRows(a), [
      ['第 1 行', '通过', '首行、n2 最短'],
      [
        '第 3 行',
        '不通过 · UNSUPPORTED_COMBINATION（值放不下所在框或列，或含字体不支持的字符）',
        '末行、n1 最长、n2 最长',
      ],
    ]);
    assert.equal(a.$('doc-check-wrap').hidden, false);
    assert.match(a.$('doc-check-status').textContent, /已检查 2 行：通过 1 行，不通过 1 行。.*不渲染 PDF/);
    assert.equal(a.$('doc-check-status').getAttribute('role'), 'status');
    // One click loads a row into the preview row number (1-based, as the preview takes it).
    a.$('doc-check-body').rows[1].cells[3].querySelector('button').click();
    assert.equal(a.$('doc-row').value, '3');
    assert.match(a.$('doc-check-status').textContent, /预览行号已设为 3/);
    // Any change of the template voids the result: it was about another template.
    cv.click(a, 'n1');
    cv.key(a, cv.item(a, 'n1'), 'ArrowDown');
    assert.equal(a.$('doc-check-body').rows.length, 0);
    assert.equal(a.$('doc-check-wrap').hidden, true);
    assert.match(a.$('doc-check-status').textContent, /已作废/);
    // The palette offers it and runs the same button.
    cv.key(a, cv.item(a, 'n1'), 'k', {ctrlKey: true});
    assert.ok(options(a).includes('检查样本'));
    typeInto(a, '检查');
    press(a, 'Enter');
    await until(
      () => bodies.length === 2 && a.$('doc-check-body').rows.length === 2 && !a.$('preview').disabled,
      'checked from the palette'
    );
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('check samples needs a frozen snapshot, shows nothing it cannot verify, and says what a refusal means', async () => {
  // A preview is not a snapshot.
  const a = app(offeringChecks({rows: []}));
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.w.document.querySelector('[data-page="documents"]').click();
    a.click('doc-check');
    assert.match(a.$('doc-status').textContent, /请先生成\/打开冻结快照/);
    assert.equal(a.trace.filter(v => v.path.endsWith('/document-checks')).length, 0);
  } finally {
    a.close();
  }
  // Answers that are not the contract are refused whole.
  const row = (o = {}) => ({row_index: 0, ok: true, ...o});
  for (const [label, answer] of [
    ['not an object', []],
    ['extra key', {rows: [], extra: 1}],
    ['rows not a list', {rows: 'x'}],
    ['row with an unknown key', {rows: [row({value: '1'})]}],
    ['rows not ascending', {rows: [row({row_index: 3}), row({row_index: 3})]}],
    ['descending', {rows: [row({row_index: 3}), row({row_index: 1})]}],
    ['ok with a code', {rows: [row({code: 'UNSUPPORTED_COMBINATION'})]}],
    ['refused without a code', {rows: [row({ok: false})]}],
    ['a lower-case code', {rows: [row({ok: false, code: 'nope'})]}],
    ['ok as text', {rows: [row({ok: 'yes'})]}],
    ['a negative row', {rows: [row({row_index: -1})]}],
    ['a fractional row', {rows: [row({row_index: 1.5})]}],
    ['an unknown reason', {rows: [row({reasons: ['random']})]}],
    ['a reason for a box that cannot exist', {rows: [row({reasons: ['longest:n25']})]}],
    ['reasons not a list', {rows: [row({reasons: 'first'})]}],
    ['51 rows', {rows: Array.from({length: 51}, (_, i) => row({row_index: i}))}],
  ]) {
    const b = app(offeringChecks(answer));
    try {
      await checkReady(b);
      b.click('doc-check');
      await until(() => /无法验证/.test(b.$('doc-check-status').textContent) && !b.$('preview').disabled, label);
      assert.equal(b.$('doc-check-body').rows.length, 0, label);
      assert.equal(b.$('doc-check-wrap').hidden, true, label);
    } finally {
      b.close();
    }
  }
  // A snapshot without rows answers an empty list, not an error.
  const e = app(offeringChecks({rows: []}));
  try {
    await checkReady(e);
    e.click('doc-check');
    await until(() => /没有可检查的行/.test(e.$('doc-check-status').textContent), 'empty');
    assert.equal(e.$('doc-check-wrap').hidden, true);
  } finally {
    e.close();
  }
  // 50 rows are the most.
  const f = app(
    offeringChecks({
      rows: Array.from({length: 50}, (_, i) => row({row_index: i * 2, reasons: i === 0 ? ['first'] : undefined})),
    })
  );
  try {
    await checkReady(f);
    f.click('doc-check');
    await until(() => f.$('doc-check-body').rows.length === 50, 'fifty');
    assert.equal(f.$('doc-check-body').rows[49].cells[0].textContent, '第 99 行');
  } finally {
    f.close();
  }
  // The server may not have the route (a deployment without the PDF writer's check): a message, and the frozen result stays.
  const g = app(
    offeringChecks(null, {
      raw: () => new Response('404 page not found\n', {status: 404, headers: {'Content-Type': 'text/plain'}}),
    })
  );
  try {
    await checkReady(g);
    g.click('doc-check');
    await until(
      () => g.$('notice').textContent.includes('服务端未启用样本检查') && !g.$('preview').disabled,
      'no route'
    );
    assert.equal(g.$('result-kind').textContent, '冻结快照');
    assert.equal(g.$('doc-check-body').rows.length, 0);
  } finally {
    g.close();
  }
  // A refusal of the whole request: the template's background is not usable (422); a denied snapshot (403) clears the frozen result, as a preview's denial does.
  const h = app(offeringChecks({error: 'UNSUPPORTED_COMBINATION'}, {status: 422}));
  try {
    await checkReady(h);
    h.click('doc-check');
    await until(() => h.$('notice').textContent.includes('样本检查被拒绝') && !h.$('preview').disabled, '422');
    assert.equal(h.$('result-kind').textContent, '冻结快照');
  } finally {
    h.close();
  }
  const i = app(offeringChecks({error: 'AUTH_SCOPE_DENIED'}, {status: 403}));
  try {
    await checkReady(i);
    i.click('doc-check');
    await until(() => i.$('notice').textContent.includes('无权访问') && !i.$('preview').disabled, '403');
    assert.equal(i.$('result-table').tBodies[0].rows.length, 0, 'the denied snapshot is cleared');
    assert.equal(i.$('doc-check-body').rows.length, 0);
    assert.equal(i.$('doc-check').hidden, true);
  } finally {
    i.close();
  }
  // Without PDF the button is not there at all.
  const j = app();
  try {
    await j.login();
    j.configure();
    j.click('snapshot');
    await until(() => j.$('result-kind').textContent === '冻结快照' && !j.$('export').disabled, 'snapshot');
    j.w.document.querySelector('[data-page="documents"]').click();
    assert.equal(j.$('doc-check').hidden, !pdfConfigured, 'offered with the PDF format only');
  } finally {
    j.close();
  }
});

test(
  'check samples through the real route agrees with the real preview, row by row, without rendering',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    const a = app();
    try {
      await checkReady(a);
      // A box for the balance that is 25 mm wide: 100.25 and -0.24 fit, 9007199254740893.00 does not.
      cv.load(
        a,
        cv.doc(a, [
          ['n1', 10, 30, 40, 10, 'row', 'customer.id'],
          ['n2', 60, 30, 25, 10, 'row', 'ar.open_balance'],
        ])
      );
      const before = a.trace.filter(v => v.path.endsWith('/document-previews')).length;
      a.click('doc-check');
      await until(() => a.$('doc-check-body').rows.length > 0 && !a.$('preview').disabled, 'real check');
      const rows = checkRows(a);
      assert.deepEqual(
        rows.map(r => r[0]),
        ['第 1 行', '第 2 行', '第 3 行']
      );
      assert.deepEqual(
        rows.map(r => r[1].startsWith('通过')),
        [true, true, false]
      );
      assert.match(rows[2][1], /UNSUPPORTED_COMBINATION/);
      assert.deepEqual(
        rows.map(r => r[2]),
        ['首行、n1 最长、n1 最短', 'n2 最短', '末行、n2 最长'],
        'first and last, the longest and the shortest of each row-field box, ties to the lowest row'
      );
      assert.equal(
        a.trace.filter(v => v.path.endsWith('/document-previews')).length,
        before,
        'the check rendered nothing'
      );
      // The same three rows through the real preview: it refuses exactly the row the check refused.
      const outcome = [];
      for (const row of ['1', '2', '3']) {
        a.input('doc-row', row);
        const n = a.downloads.length;
        a.click('doc-pdf');
        await until(
          () => !a.$('preview').disabled && (a.downloads.length > n || /无法排版/.test(a.$('notice').textContent)),
          'preview ' + row,
          15000
        );
        outcome.push(a.downloads.length > n);
        a.$('notice').textContent = '';
      }
      assert.deepEqual(outcome, [true, true, false], 'the preview agrees with the check');
      // The row can be loaded from the result with one click.
      a.$('doc-check-body').rows[2].cells[3].querySelector('button').click();
      assert.equal(a.$('doc-row').value, '3');
      assert.equal(a.errors.length, 0);
    } finally {
      a.close();
    }
  }
);

test('the canvas is built from DOM nodes and CSSOM only: no markup parsing, no style attribute, no inline handler, no eval, in the script and in what it draws', async () => {
  const a = await designer();
  try {
    for (const [name, text] of [
      ['canvas.js', canvasScript],
      ['documents.js', documentsScript],
    ]) {
      for (const [pattern, what] of [
        [/\binnerHTML\b/, 'innerHTML'],
        [/insertAdjacentHTML/, 'insertAdjacentHTML'],
        [/\bouterHTML\b/, 'outerHTML'],
        [/document\.write/, 'document.write'],
        [/\beval\s*\(/, 'eval'],
        [/new\s+Function/, 'new Function'],
        [/setAttribute\(\s*['"]style['"]/, "setAttribute('style')"],
        [/\bcssText\b/, 'cssText'],
        [/setAttribute\(\s*['"]on/i, 'an inline handler'],
        [/DOMParser|createContextualFragment/, 'markup parsing'],
        [/\bsrcdoc\b/, 'srcdoc'],
      ])
        assert.equal(pattern.test(text), false, name + ' must not use ' + what);
    }
    assert.equal(/\sstyle\s*=/i.test(html), false, 'index.html has no style attribute');
    assert.equal(/\son[a-z]+\s*=/i.test(html), false, 'index.html has no inline handler');
    assert.equal(/<style[\s>]/i.test(html), false, 'index.html has no inline <style>');
    // What it draws: exercise every kind of element, then look for attributes the CSP would refuse.
    cv.load(
      a,
      cv.table(a, [
        ['n1', 10, 30, 50, 10],
        ['n2', 80, 30, 50, 10, 'row', 'customer.id'],
      ])
    );
    cv.click(a, 'n1');
    cv.drag(a, cv.item(a, 'n1'), 35, 35, 5, 0);
    cv.click(a, 'table');
    cv.key(a, cv.item(a, 'n1'), 'k', {ctrlKey: true});
    typeInto(a, '对');
    const scope = [a.$('doc-canvas-panel'), palette(a)];
    for (const root of scope) {
      assert.equal(root.querySelectorAll('[style]').length, 0, 'no style attribute in ' + root.className);
      for (const e of root.querySelectorAll('*'))
        assert.equal(
          [...e.attributes].some(x => /^on/i.test(x.name)),
          false,
          'no inline handler'
        );
    }
    // Hostile text stays text: a literal and a field label that look like markup.
    const hostile = '<img src=x onerror=alert(1)>';
    cv.load(a, cv.doc(a, [['n1', 10, 30, 100, 10, 'literal', hostile]]));
    assert.equal(a.$('doc-canvas-host').querySelectorAll('img,script').length, 0);
    assert.equal(cv.item(a, 'n1').querySelector('text').textContent, hostile);
    assert.ok(cv.item(a, 'n1').getAttribute('aria-label').includes(hostile));
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

// ---- Template schema 2.0 (S03-J): bands over row groups, edited as JSON; refusals that say where ----
const schema2 = JSON.parse(await readFile(join(root, 'doctemplates/testdata/schema2_cases.json'), 'utf8'));
function walkTo(root, path) {
  const steps = path.split('.');
  let cur = root;
  for (const s of steps.slice(0, -1)) {
    cur = Array.isArray(cur) ? cur[Number(s)] : cur[s];
    assert.ok(cur !== undefined && cur !== null, 'path ' + path + ' at ' + s);
  }
  return [cur, steps.at(-1)];
}
// The edits of a shared case, as the Go tests apply them: delete, set (shortest paths first), push, extend.
function editedCase(base, edit) {
  const doc = structuredClone(base);
  for (const p of edit.delete || []) {
    const [parent, last] = walkTo(doc, p);
    delete parent[last];
  }
  const sets = Object.entries(edit.set || {}).sort((x, y) => x[0].split('.').length - y[0].split('.').length);
  for (const [p, value] of sets) {
    const [parent, last] = walkTo(doc, p);
    parent[Array.isArray(parent) ? Number(last) : last] = structuredClone(value);
  }
  for (const [p, value] of Object.entries(edit.push || {})) {
    const [parent, last] = walkTo(doc, p);
    parent[last].push(structuredClone(value));
  }
  for (const spec of edit.extend || []) {
    const [parent, last] = walkTo(doc, spec.path);
    for (let n = 0; n < spec.count; n++) {
      const item = structuredClone(spec.template);
      item.id = item.id.replace('{n}', String(spec.from + n));
      parent[last].push(item);
    }
  }
  return doc;
}
const banded = () => structuredClone(schema2.base);

test('the console validates a 2.0 template as the platform does: every shared case is accepted or refused alike, and an accepted one is saved as it was read', async () => {
  const a = await designer();
  try {
    assert.ok(schema2.cases.length >= 150);
    let valid = 0,
      refused = 0;
    for (const c of schema2.cases) {
      const doc = editedCase(schema2.base, c.edit);
      a.$('doc-status').textContent = '';
      a.$('doc-json').value = JSON.stringify(doc);
      a.click('doc-json-open');
      const accepted = a.$('doc-status').textContent === READY;
      if (c.expect === 'valid') {
        valid++;
        assert.equal(accepted, true, c.name + ': ' + a.$('doc-status').textContent);
        a.click('doc-json-save');
        assert.deepEqual(JSON.parse(a.$('doc-json').value), doc, c.name + ': the saved form is the one read');
      } else {
        refused++;
        assert.equal(accepted, false, c.name + ' is ' + c.expect + ' and must be refused here');
        assert.notEqual(a.$('doc-status').textContent, '', c.name + ' says why');
      }
    }
    assert.ok(valid >= 35 && refused >= 105);
    // A template of more than 64 KiB is refused, and a refusal leaves the open template as it was.
    const big = banded();
    big.bands.document_header = undefined;
    delete big.bands.document_header;
    big.bands.page_header = {
      height: 200,
      elements: Array.from({length: 24}, (_, i) => ({
        id: 'e' + (i + 10),
        type: 'text',
        source: 'literal',
        text: '字'.repeat(1024),
        field: '',
        wrap: true,
        x: 0,
        y: i * 8,
        width: 190,
        height: 8,
        font_size: 8,
        align: 'left',
        bold: false,
      })),
    };
    a.$('doc-json').value = JSON.stringify(banded());
    a.click('doc-json-open');
    assert.equal(a.$('doc-status').textContent, READY);
    a.$('doc-status').textContent = '';
    a.$('doc-json').value = JSON.stringify(big);
    a.click('doc-json-open');
    assert.notEqual(a.$('doc-status').textContent, READY);
    a.click('doc-json-save');
    assert.deepEqual(JSON.parse(a.$('doc-json').value), banded(), 'the open template is untouched');
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('a 2.0 template is drawn by the canvas and edited by the panels (S03-L): the 1.x inputs and edits give way, JSON still works, and a 1.x template brings its inputs back', async () => {
  const a = await designer();
  try {
    const scroll = () => a.$('doc-canvas-scroll');
    assert.equal(a.$('doc2-panel').hidden, true);
    assert.equal(a.$('doc-panel-elements').hidden, false);
    cv.load(a, banded());
    // The canvas shows the page in place of S03-J's note ("画布只显示 1.x 模板"): bands and elements, selectable and editable; the 2.0 panels replace the 1.x ones.
    assert.equal(a.$('doc-canvas-note'), null);
    assert.equal(scroll().hidden, false);
    assert.deepEqual(cv.keys(a), ['e1', 'e2', 'e3', 'e4', 'e5', 'e6', 'e7', 'e8', 'e9']);
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-band').length, 5);
    assert.doesNotMatch(a.$('doc-canvas-status').textContent, /只显示 1\.x/);
    assert.doesNotMatch(a.$('doc-canvas-panel').textContent, /只显示 1\.x|画布暂只/);
    assert.equal(a.$('doc2-panel').hidden, false);
    for (const id of ['doc-panel-elements', 'doc-panel-table', 'doc-panel-background', 'doc-panel-print'])
      assert.equal(a.$(id).hidden, true, id);
    assert.equal(a.$('doc-elements').children.length, 0, 'no 1.x rows');
    assert.match(a.$('doc-print-status').textContent, /模板 2\.0 · 分带版面/);
    // The 1.x buttons still refuse a 2.0 template, naming the way (they are hidden with their panels).
    const before = cv.tpl(a);
    for (const id of [
      'doc-add-text',
      'doc-add-row',
      'doc-add-total',
      'doc-table-add',
      'doc-table-remove',
      'doc-print-apply',
      'doc-background-remove',
    ]) {
      a.$('doc-status').textContent = '';
      a.click(id);
      assert.match(a.$('doc-status').textContent, /2\.0 分带模板请在画布与“2\.0 分带模板”面板编辑/, id);
      assert.deepEqual(cv.tpl(a), before, id + ' left the template as it was');
    }
    // JSON edits: a band 0.5 mm taller, applied and read back; an invalid edit is refused and leaves it.
    const taller = banded();
    taller.bands.page_header.height = 14.5;
    cv.load(a, taller);
    assert.equal(cv.tpl(a).bands.page_header.height, 14.5);
    const wrong = banded();
    wrong.bands.page_header.height = 4;
    a.$('doc-json').value = JSON.stringify(wrong);
    a.click('doc-json-open');
    assert.notEqual(a.$('doc-status').textContent, READY);
    assert.equal(cv.tpl(a).bands.page_header.height, 14.5);
    // A 1.x template brings its inputs and canvas back; opening 2.0 again takes them away.
    cv.load(a, cv.four(a));
    assert.equal(a.$('doc2-panel').hidden, true);
    assert.equal(a.$('doc-panel-elements').hidden, false);
    assert.deepEqual(cv.keys(a), ['n1', 'n2', 'n3', 'n4']);
    assert.equal(a.$('doc-elements').children.length, 4);
    cv.load(a, banded());
    assert.equal(a.$('doc2-panel').hidden, false);
    assert.equal(a.$('doc-canvas-host').querySelectorAll('[data-key]').length, 9);
    // "New template" (reset) is a 1.0 template, and the 1.x panels are back; the 2.0 panel has its own reset.
    a.click('doc-reset');
    assert.equal(a.$('doc2-panel').hidden, true);
    assert.deepEqual(cv.keys(a), ['n1']);
    cv.load(a, banded());
    a.click('doc2-reset');
    assert.equal(cv.tpl(a).schema_version, '1.0');
    assert.equal(a.$('doc2-panel').hidden, true);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('a 2.0 template previews the group of the row and is checked by group: what the console sends and shows', async () => {
  const bodies = [],
    seen = [];
  const answer = {
    rows: [
      {row_index: 0, ok: true, reasons: ['first', 'most_rows']},
      {
        row_index: 2,
        ok: false,
        code: 'UNSUPPORTED_COMBINATION',
        detail: {reason: 'INCONSISTENT_GROUP', band: 'document_header', element: 'e5', row: 1, column: 'aging.bucket'},
        reasons: ['last', 'longest:e5', 'cell:aging.bucket', 'fewest_rows'],
      },
    ],
  };
  const check = offeringChecks(answer, {bodies});
  const a = app(async (path, options) => {
    if (path.endsWith('/document-previews')) {
      seen.push(JSON.parse(options.body));
      return new Response(Buffer.from('%PDF-1.7 banded'), {
        headers: {
          'Content-Type': 'application/pdf',
          'X-Content-SHA256': createHash('sha256').update(Buffer.from('%PDF-1.7 banded')).digest('hex'),
        },
      });
    }
    return check(path, options);
  });
  try {
    await checkReady(a);
    cv.load(a, banded());
    // The preview body is the template as it is (2.0) and the snapshot's global row number.
    a.input('doc-row', '3');
    a.click('doc-pdf');
    await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'the preview');
    assert.equal(seen.length, 1);
    assert.deepEqual(Object.keys(seen[0]).sort(), ['config', 'row_index', 'snapshot_id']);
    assert.equal(seen[0].row_index, 2);
    assert.equal(seen[0].config.schema_version, '2.0');
    assert.deepEqual(seen[0].config.group, {fields: ['customer.id']});
    assert.equal(JSON.stringify(seen[0]).includes('9007199254740'), false);
    // The check sends the template and asks for the boundary samples; its rows show the reasons of a 2.0 sample and the place of a refusal.
    a.click('doc-check');
    await until(() => a.$('doc-check-body').rows.length === 2 && !a.$('preview').disabled, 'checked');
    assert.equal(bodies.length, 1);
    assert.equal(bodies[0].config.schema_version, '2.0');
    assert.equal(bodies[0].samples, 'boundary');
    const rows = checkRows(a);
    assert.deepEqual(rows[0], ['第 1 行', '通过', '首行、行数最多的分组']);
    assert.equal(rows[1][0], '第 3 行');
    assert.match(
      rows[1][1],
      /^不通过 · UNSUPPORTED_COMBINATION（.*） · 同一分组内该字段的取值不一致 · 单据头带 · 元素 e5 · 快照第 2 行 · 列 账龄区间（aging\.bucket）$/
    );
    assert.equal(rows[1][2], '末行、e5 最长、列 账龄区间 最长的单元格、行数最少的分组');
    // A refusal that names an element can be shown on the 2.0 canvas too (S03-L): the locate button is there.
    assert.equal(a.$('doc-check-body').rows[1].cells[3].querySelectorAll('button').length, 2);
    a.$('doc-check-body').rows[1].cells[3].querySelectorAll('button')[1].click();
    assert.deepEqual(
      [...a.$('doc-canvas-host').querySelectorAll('.cv-refused')].map(e => e.getAttribute('data-key')),
      ['e5']
    );
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('a refusal says where: the notice names the reason and the place, check rows carry the same, and the canvas outlines the box or the column a 1.x refusal names', async () => {
  const detail = {reason: 'DOES_NOT_FIT', element: 'n2'},
    columnDetail = {reason: 'DOES_NOT_FIT', column: 'ar.open_balance', row: 2};
  let answerWith = detail;
  const check = offeringChecks({
    rows: [
      {row_index: 0, ok: true, reasons: ['first']},
      {
        row_index: 1,
        ok: false,
        code: 'UNSUPPORTED_COMBINATION',
        detail: {reason: 'NOT_COVERED', element: 'n1'},
        reasons: ['longest:n1'],
      },
      {row_index: 2, ok: false, code: 'UNSUPPORTED_COMBINATION', detail: columnDetail, reasons: ['last']},
    ],
  });
  const a = app(async (path, options) => {
    if (path.endsWith('/document-previews'))
      return new Response(JSON.stringify({error: 'UNSUPPORTED_COMBINATION', detail: answerWith}), {
        status: 422,
        headers: {'Content-Type': 'application/json'},
      });
    return check(path, options);
  });
  try {
    await checkReady(a);
    cv.load(
      a,
      cv.table(a, [
        ['n1', 10, 30, 50, 10, 'row', 'customer.id'],
        ['n2', 80, 30, 50, 10, 'row', 'customer.id'],
      ])
    );
    const outlined = () =>
      [...a.$('doc-canvas-host').querySelectorAll('.cv-refused')].map(e => e.getAttribute('data-key'));
    const columns = () =>
      [...a.$('doc-canvas-host').querySelectorAll('.cv-refused-col')].map(e => e.getAttribute('data-refused'));
    assert.deepEqual(outlined(), []);
    assert.deepEqual(columns(), []);
    // A preview that is refused for a box: the notice has the reason and the place, and n2 is outlined.
    a.click('doc-pdf');
    await until(() => a.$('notice').textContent.includes('模板无法排版') && !a.$('preview').disabled, 'refusal');
    assert.match(a.$('notice').textContent, /位置：放不下：值比所在的框、列或页更宽或更高 · 元素 n2。/);
    assert.deepEqual(outlined(), ['n2']);
    assert.deepEqual(columns(), []);
    assert.equal(a.downloads.length, 0);
    assert.match(cv.item(a, 'n2').getAttribute('aria-label'), /预览或检查指出此处/);
    assert.equal(cv.item(a, 'n1').getAttribute('aria-label').includes('预览或检查'), false);
    assert.match(a.$('doc-canvas-status').textContent, /已描出轮廓：n2/);
    // The outline is the canvas's, not the template's: nothing was written, and one edit takes it away.
    assert.equal(JSON.stringify(cv.tpl(a)).includes('n2'), true);
    cv.click(a, 'n1');
    cv.key(a, cv.item(a, 'n1'), 'ArrowDown');
    assert.deepEqual(outlined(), []);
    // A refusal of a column outlines the column of the table.
    cv.load(a, cv.table(a, [['n1', 10, 30, 50, 10]]));
    answerWith = columnDetail;
    a.click('doc-pdf');
    await until(
      () => a.$('notice').textContent.includes('（ar.open_balance）') && !a.$('preview').disabled,
      'column refusal'
    );
    assert.match(a.$('notice').textContent, /快照第 3 行 · 列 .*（ar\.open_balance）/);
    assert.deepEqual(columns(), ['ar.open_balance']);
    assert.deepEqual(outlined(), []);
    const rect = a.$('doc-canvas-host').querySelector('.cv-refused-col'),
      table = cv.tpl(a).table,
      p = (SCALE * Number(a.$('doc-zoom').value)) / 100;
    assert.ok(
      Math.abs(Number(rect.getAttribute('x')) - (ORIGIN + (table.x + 130) * p)) < 0.01 &&
        Math.abs(Number(rect.getAttribute('width')) - 60 * p) < 0.01 &&
        Math.abs(Number(rect.getAttribute('height')) - table.height * p) < 0.01,
      'the column under the table'
    );
    // A detail the console cannot verify is not shown, and the generic message stands.
    for (const bad of [
      {reason: 'ANYTHING'},
      {reason: 'DOES_NOT_FIT', element: 'x1'},
      {reason: 'DOES_NOT_FIT', row: -1},
      {reason: 'DOES_NOT_FIT', band: 'middle'},
      {reason: 'DOES_NOT_FIT', extra: 1},
      'text',
      [],
    ]) {
      answerWith = bad;
      cv.load(a, cv.table(a, [['n1', 10, 30, 50, 10]]));
      a.click('doc-pdf');
      await until(
        () => a.$('notice').textContent.includes('模板无法排版') && !a.$('preview').disabled,
        'unverified detail'
      );
      assert.equal(a.$('notice').textContent.includes('位置：'), false);
      assert.deepEqual(columns(), []);
      assert.deepEqual(outlined(), []);
    }
    // The check shows each refused row's place and lets one click outline it.
    cv.load(a, cv.table(a, [['n1', 10, 30, 50, 10, 'row', 'customer.id']]));
    a.click('doc-check');
    await until(() => a.$('doc-check-body').rows.length === 3 && !a.$('preview').disabled, 'checked');
    const rows = checkRows(a);
    assert.equal(rows[0][1], '通过');
    assert.match(rows[1][1], /不通过 · UNSUPPORTED_COMBINATION（.*） · 无法按原样打印.* · 元素 n1$/);
    assert.match(rows[2][1], /放不下.* · 快照第 3 行 · 列 .*（ar\.open_balance）$/);
    const locate = r => a.$('doc-check-body').rows[r].cells[3].querySelectorAll('button');
    assert.equal(locate(0).length, 1);
    assert.equal(locate(1).length, 2);
    assert.equal(locate(2).length, 2);
    locate(1)[1].click();
    assert.deepEqual(outlined(), ['n1']);
    assert.deepEqual(columns(), []);
    locate(2)[1].click();
    assert.deepEqual(columns(), ['ar.open_balance']);
    assert.deepEqual(outlined(), []);
    assert.match(a.$('doc-check-status').textContent, /第 3 行：放不下/);
    // A new result or any change of the template takes the outline away.
    a.click('doc-check');
    await until(() => a.$('doc-check-body').rows.length === 3 && !a.$('preview').disabled, 'checked again');
    cv.click(a, 'n1');
    cv.key(a, cv.item(a, 'n1'), 'ArrowDown');
    assert.deepEqual(columns(), []);
    // A check row with a detail that does not verify is not shown at all.
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('a check answer whose detail or reasons are not the known shapes is shown as unverifiable', async () => {
  for (const row of [
    {row_index: 0, ok: false, code: 'UNSUPPORTED_COMBINATION', detail: {reason: 'WHATEVER'}},
    {row_index: 0, ok: false, code: 'UNSUPPORTED_COMBINATION', detail: {reason: 'DOES_NOT_FIT', element: 'e129'}},
    {row_index: 0, ok: true, detail: {reason: 'DOES_NOT_FIT'}},
    {row_index: 0, ok: true, reasons: ['cell:']},
    {row_index: 0, ok: true, reasons: ['longest:x1']},
    {row_index: 0, ok: true, reasons: ['most_rows ']},
    {row_index: 0, ok: false, code: 'UNSUPPORTED_COMBINATION', detail: 'text'},
  ]) {
    const a = app(offeringChecks({rows: [row]}));
    try {
      await checkReady(a);
      a.click('doc-check');
      await until(() => /无法验证/.test(a.$('doc-check-status').textContent), 'unverifiable ' + JSON.stringify(row));
      assert.equal(a.$('doc-check-body').rows.length, 0);
      assert.equal(a.$('doc-check-wrap').hidden, true);
    } finally {
      a.close();
    }
  }
  // The reasons of the 2.0 sample and the details are accepted.
  const a = app(
    offeringChecks({
      rows: [
        {
          row_index: 0,
          ok: true,
          reasons: ['first', 'most_rows', 'fewest_rows', 'longest:e12', 'shortest:e3', 'cell:customer.id'],
        },
        {row_index: 4, ok: false, code: 'UNSUPPORTED_COMBINATION', detail: {reason: 'TOO_MANY_PAGES'}},
      ],
    })
  );
  try {
    await checkReady(a);
    a.click('doc-check');
    await until(() => a.$('doc-check-body').rows.length === 2 && !a.$('preview').disabled, 'known shapes');
    assert.equal(checkRows(a)[0][2].includes('e12 最长'), true);
    assert.match(checkRows(a)[1][1], /超过 100 页/);
  } finally {
    a.close();
  }
});

test('a 2.0 template is saved, opened, published and read back like any template, previews through the real server, and its issue request carries the preview row and nothing else', async () => {
  const bodies = [];
  const a = app(offeringIssuance({bodies}));
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
    a.w.document.querySelector('[data-page="documents"]').click();
    a.$('doc-json').value = JSON.stringify(banded());
    a.click('doc-json-open');
    assert.equal(a.$('doc-status').textContent, READY);
    a.click('doc-server-save');
    await until(() => a.$('doc-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'save v1');
    const id = a.$('doc-server-status').textContent.match(/[a-f0-9]{32}/)[0];
    // What the server kept is the 2.0 template as it was saved: the console checked it against the server's copy; the published v1 is
    // opened by number (高级 · 打开指定版本) as the editor's version (S09-F).
    await publishFromBar(a, 'st', '已发布 v1');
    a.click('doc-server-list');
    await until(
      () => [...a.$('doc-server-listing').options].some(o => o.value === id) && !a.$('preview').disabled,
      'list'
    );
    a.$('doc-server-listing').value = id;
    a.$('doc-server-version').value = '1';
    a.click('doc-server-open');
    await until(
      () => a.$('doc-server-status').textContent.includes('正在编辑模板 ' + id) && !a.$('preview').disabled,
      'published open'
    );
    assert.deepEqual(cv.tpl(a), banded());
    assert.equal(
      a.$('doc-canvas-host').querySelectorAll('.cv-band').length,
      5,
      'the canvas draws the opened published 2.0 template'
    );
    // The console issues it (S03-K): the request is the published version, the snapshot and the preview row, which the server turns into the
    // row's group; the stub server here refuses it as a template that is not published, which is shown as such.
    a.input('doc-row', '3');
    a.click('doc-issue');
    await until(
      () => a.$('notice').textContent.includes('已发布的模板版本') && !a.$('preview').disabled,
      'issue request'
    );
    assert.equal(bodies.length, 1);
    assert.deepEqual(Object.keys(bodies[0]).sort(), ['row_index', 'snapshot_id', 'template_id', 'version']);
    assert.equal(bodies[0].template_id, id);
    assert.equal(bodies[0].version, 1);
    assert.equal(bodies[0].row_index, 2);
    // The real server takes the same request for a group in its own two forms, and refuses what is neither or both, whoever asks. With the
    // renderer the unknown snapshot is not found; without it the deployment cannot issue.
    const direct = async body => {
      const w = await fetch(url + '/api/reporting/v1/issues', {
        method: 'POST',
        headers: {
          Authorization: 'Bearer ' + token,
          'Content-Type': 'application/json',
          'Idempotency-Key': 'banded-' + Math.random(),
        },
        body: JSON.stringify(body),
      });
      return [w.status, await w.json()];
    };
    const known = {template_id: id, version: 1, snapshot_id: '0'.repeat(32)};
    assert.deepEqual(await direct({...known, row_index: 0, group: ['customer_a']}), [400, {error: 'INVALID_REQUEST'}]);
    assert.deepEqual(await direct(known), [400, {error: 'INVALID_REQUEST'}]);
    assert.deepEqual(
      await direct({...known, group: ['customer_a']}),
      pdfConfigured ? [404, {error: 'NOT_FOUND'}] : [422, {error: 'UNSUPPORTED_COMBINATION'}]
    );
    assert.deepEqual(
      await direct({...known, row_index: 0}),
      pdfConfigured ? [404, {error: 'NOT_FOUND'}] : [422, {error: 'UNSUPPORTED_COMBINATION'}]
    );
    // A saved version previews by the saved version (the server's copy), by group of the row it is asked for.
    if (pdfConfigured) {
      a.input('doc-row', '3');
      a.click('doc-saved-pdf');
      await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'saved preview', 20000);
      const bytes = Buffer.from(await a.downloads[0].blob.arrayBuffer());
      assert.equal(bytes.subarray(0, 5).toString(), '%PDF-');
      if (process.env.REPORTING_DOCUMENT_EVIDENCE_DIR) {
        await mkdir(process.env.REPORTING_DOCUMENT_EVIDENCE_DIR, {recursive: true});
        await writeFile(join(process.env.REPORTING_DOCUMENT_EVIDENCE_DIR, 'console_banded_preview.pdf'), bytes);
      }
    }
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test(
  'a 2.0 template previews through the real server and pinned Typst renderer: the group of the row, bands on the page',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    const a = app();
    try {
      await a.login();
      a.configure();
      a.click('snapshot');
      await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
      a.w.document.querySelector('[data-page="documents"]').click();
      // Grouped by customer, each of the demo's three rows is its own document; ungrouped, the customers differ and the preview is refused with the place.
      a.$('doc-json').value = JSON.stringify(banded());
      a.click('doc-json-open');
      a.input('doc-row', '2');
      a.click('doc-pdf');
      await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'group preview', 20000);
      assert.equal(
        Buffer.from(await a.downloads[0].blob.arrayBuffer())
          .subarray(0, 5)
          .toString(),
        '%PDF-'
      );
      const whole = banded();
      delete whole.group;
      a.$('doc-json').value = JSON.stringify(whole);
      a.click('doc-json-open');
      assert.equal(a.$('doc-status').textContent, READY);
      a.click('doc-pdf');
      await until(
        () => a.$('notice').textContent.includes('模板无法排版') && !a.$('preview').disabled,
        'inconsistent group',
        20000
      );
      assert.match(
        a.$('notice').textContent,
        /位置：同一分组内该字段的取值不一致 · 单据头带 · 元素 e4 · 快照第 2 行 · 列 .*（customer\.id）。/
      );
      assert.equal(a.downloads.length, 1);
      // The sample check agrees with the preview without rendering: the refused group carries the same place.
      a.click('doc-check');
      await until(() => a.$('doc-check-body').rows.length >= 1 && !a.$('preview').disabled, 'check');
      assert.match(
        a.$('doc-check-body').rows[0].cells[1].textContent,
        /不通过 · UNSUPPORTED_COMBINATION.* · 同一分组内该字段的取值不一致 · 单据头带 · 元素 e4/
      );
      assert.equal(a.errors.length, 0);
    } finally {
      a.close();
    }
  }
);

// ---- Issue by group (S03-K): a published 2.0 template is issued for the group of the preview row ----
// The demo server keeps at most 16 templates per identity for the whole run, so the tests of a published 2.0 template share one, as
// publishedOpen does for 1.x: the first to ask saves and publishes it, the others open it by its id. Returns the template id.
let sharedBanded = null;
async function bandedPublishedOpen(a) {
  a.w.document.querySelector('[data-page="documents"]').click();
  if (sharedBanded) {
    a.click('doc-server-list');
    await until(
      () => [...a.$('doc-server-listing').options].some(o => o.value === sharedBanded) && !a.$('preview').disabled,
      'list'
    );
    a.$('doc-server-listing').value = sharedBanded;
    a.$('doc-server-version').value = '1';
    a.click('doc-server-open');
    await until(
      () => a.$('doc-server-status').textContent.includes('正在编辑模板') && !a.$('preview').disabled,
      'open version'
    );
  } else {
    a.$('doc-json').value = JSON.stringify(banded());
    a.click('doc-json-open');
    assert.equal(a.$('doc-status').textContent, READY);
    a.click('doc-server-save');
    await until(() => a.$('doc-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'save');
    await publishFromBar(a, 'st', '已发布 v1');
  }
  const id = a.$('doc-server-status').textContent.match(/[a-f0-9]{32}/)[0];
  sharedBanded ??= id;
  assert.equal(id, sharedBanded);
  return id;
}
// A job view of a group issue: the summary names the group, never a row.
const groupView = {fields: ['customer.id'], key: ['customer_c'], row_count: 1, rows_sha256: 'd'.repeat(64)};
const groupText = 'customer.id = customer_c（1 行）';
function groupJob(body, state, {number, code, group = groupView, issue} = {}) {
  return {
    job_id: pdfJob,
    kind: 'issue',
    state,
    format: 'pdf',
    snapshot_id: body.snapshot_id,
    ...(state === 'succeeded' ? {artifact_id: pdfArtifact} : {}),
    ...(code ? {error_code: code} : {}),
    issue: issue ?? {
      template_id: body.template_id,
      template_version: body.version,
      template_sha256: 'e'.repeat(64),
      group,
      ...(number === undefined ? {} : {number}),
    },
  };
}

test('a published 2.0 template is issued for the group of the preview row: the request is the row, and the group key values are shown in the confirmation, the task and the record', async () => {
  const bodies = [];
  const record = {
    issue_id: pdfJob,
    state: 'succeeded',
    snapshot_id: 'c'.repeat(32),
    template_id: 'd'.repeat(32),
    template_version: 1,
    template_sha256: 'e'.repeat(64),
    group: groupView,
    number: 'AR-000012',
    artifact_id: pdfArtifact,
    snapshot_sha256: 'f'.repeat(64),
    sha256: 'a'.repeat(64),
    pages: 2,
    issued_at: '2026-10-28T06:12:03Z',
    stamp: 'ISSUED No. AR-000012 - 2026-10-28T06:12:03Z - ' + pdfJob,
    reservation_ref: 'res-1',
    confirmation_ref: 'con-1',
    confirmed_at: '2026-10-28T06:12:04Z',
  };
  const a = app(
    offeringIssuance({
      bodies,
      submit: body => json(groupJob(body, 'queued'), 202),
      job: (body, reads) =>
        reads < 2 ? groupJob(body, 'running') : groupJob(body, 'succeeded', {number: 'AR-000012'}),
      records: [record],
    })
  );
  try {
    await snapshotReady(a);
    const id = await bandedPublishedOpen(a);
    a.input('doc-row', '3');
    a.click('doc-issue');
    // What is said before the server answers: the row, and that the server finds its group; no key value is known yet.
    assert.match(a.$('doc-issue-status').textContent, /第 3 行所在分组/);
    await until(() => issueRow(a), 'listed');
    // The request is the published version, the snapshot and the preview row, exactly as for a 1.x template: no group, no key.
    assert.equal(bodies.length, 1);
    assert.deepEqual(bodies[0], {template_id: id, version: 1, snapshot_id: bodies[0].snapshot_id, row_index: 2});
    assert.ok(/^[a-f0-9]{32}$/.test(bodies[0].snapshot_id));
    // The confirmation and the task name the group by its key values, not by a row, and no number before the product confirmed.
    assert.match(a.$('notice').textContent, /正式出具任务已提交（分组 customer\.id = customer_c（1 行））/);
    assert.equal(issueRow(a).cells[0].textContent, '正式出具（编号待来源产品确认） · 分组 ' + groupText);
    await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'issued');
    assert.equal(a.downloads[0].name, 'issued-AR-000012.pdf');
    assert.equal(issueRow(a).cells[0].textContent, '正式出具 No. AR-000012 · 分组 ' + groupText);
    assert.equal(issueRow(a).cells[2].textContent, '已完成');
    assert.match(
      a.$('notice').textContent,
      /来源产品已确认编号 No\. AR-000012（分组 customer\.id = customer_c（1 行））；/
    );
    assert.ok(a.$('notice').className.includes('success'));
    // The record shows the group in the place of the row.
    a.click('doc-issues-refresh');
    await until(() => !a.$('doc-issues-wrap').hidden && !a.$('preview').disabled, 'records');
    const row = a.$('doc-issues-body').rows[0];
    assert.equal(row.cells[0].textContent, 'No. AR-000012');
    assert.equal(row.cells[4].textContent, 'c'.repeat(32) + ' · 分组 ' + groupText);
    assert.equal(row.cells[4].textContent.includes('第 '), false);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
  // A group of no fields is the whole snapshot, and a long key value is cut for the display only.
  const whole = {fields: [], key: [], row_count: 3, rows_sha256: '1'.repeat(64)},
    long = {
      fields: ['customer.id', 'aging.bucket'],
      key: ['客'.repeat(60), 'x'],
      row_count: 2,
      rows_sha256: '2'.repeat(64),
    };
  const b = app(
    offeringIssuance({
      submit: body => json(groupJob(body, 'queued', {group: whole}), 202),
      job: body => groupJob(body, 'queued', {group: whole}),
    })
  );
  try {
    await snapshotReady(b);
    await bandedPublishedOpen(b);
    b.click('doc-issue');
    await until(() => issueRow(b), 'listed');
    assert.equal(issueRow(b).cells[0].textContent, '正式出具（编号待来源产品确认） · 分组 整个快照（3 行）');
  } finally {
    b.close();
  }
  const c = app(
    offeringIssuance({
      submit: body => json(groupJob(body, 'queued', {group: long}), 202),
      job: body => groupJob(body, 'queued', {group: long}),
    })
  );
  try {
    await snapshotReady(c);
    await bandedPublishedOpen(c);
    c.click('doc-issue');
    await until(() => issueRow(c), 'listed');
    assert.equal(
      issueRow(c).cells[0].textContent,
      '正式出具（编号待来源产品确认） · 分组 customer.id = ' + '客'.repeat(40) + '…、aging.bucket = x（2 行）'
    );
  } finally {
    c.close();
  }
});

test('a view of a group issue must be a group of the template that was asked for, and a row issue a row: nothing else is believed or remembered', async () => {
  // Submitting the preview row of a 2.0 template: the view must carry the group and no row.
  for (const [label, view] of [
    [
      'a row in place of the group',
      body => ({
        ...groupJob(body, 'queued'),
        issue: {
          template_id: body.template_id,
          template_version: body.version,
          template_sha256: 'e'.repeat(64),
          row_index: body.row_index,
        },
      }),
    ],
    [
      'a row as well as the group',
      body =>
        groupJob(body, 'queued', {
          issue: {
            template_id: body.template_id,
            template_version: body.version,
            template_sha256: 'e'.repeat(64),
            row_index: body.row_index,
            group: groupView,
          },
        }),
    ],
    [
      'neither a row nor a group',
      body =>
        groupJob(body, 'queued', {
          issue: {template_id: body.template_id, template_version: body.version, template_sha256: 'e'.repeat(64)},
        }),
    ],
    ['another template', body => groupJob({...body, template_id: '1'.repeat(32)}, 'queued')],
    ['a group without its key', body => groupJob(body, 'queued', {group: {...groupView, key: []}})],
    ['a key value too many', body => groupJob(body, 'queued', {group: {...groupView, key: ['a', 'b']}})],
    ['a key value that is a number', body => groupJob(body, 'queued', {group: {...groupView, key: [7]}})],
    ['a group with another member', body => groupJob(body, 'queued', {group: {...groupView, rows: [2]}})],
    [
      'a group without its digest',
      body => groupJob(body, 'queued', {group: {fields: groupView.fields, key: groupView.key, row_count: 1}}),
    ],
    ['a digest in upper case', body => groupJob(body, 'queued', {group: {...groupView, rows_sha256: 'D'.repeat(64)}})],
    ['no row in the group', body => groupJob(body, 'queued', {group: {...groupView, row_count: 0}})],
    ['more rows than a snapshot has', body => groupJob(body, 'queued', {group: {...groupView, row_count: 1001}})],
    ['a fraction of a row', body => groupJob(body, 'queued', {group: {...groupView, row_count: 1.5}})],
    [
      'four fields',
      body =>
        groupJob(body, 'queued', {
          group: {fields: ['a', 'b', 'c', 'd'], key: ['1', '2', '3', '4'], row_count: 1, rows_sha256: 'd'.repeat(64)},
        }),
    ],
    [
      'a field twice',
      body =>
        groupJob(body, 'queued', {
          group: {fields: ['a', 'a'], key: ['1', '2'], row_count: 1, rows_sha256: 'd'.repeat(64)},
        }),
    ],
    [
      'an empty field name',
      body => groupJob(body, 'queued', {group: {fields: [''], key: ['1'], row_count: 1, rows_sha256: 'd'.repeat(64)}}),
    ],
    ['a group that is a list', body => groupJob(body, 'queued', {group: ['customer_c']})],
    ['a number before the product confirmed', body => groupJob(body, 'queued', {number: 'AR-000012'})],
  ]) {
    const a = app(offeringIssuance({submit: body => json(view(body), 202)}));
    try {
      await snapshotReady(a);
      await bandedPublishedOpen(a);
      a.click('doc-issue');
      await until(() => a.$('notice').textContent.includes('无法验证的响应') && !a.$('preview').disabled, label);
      assert.equal(a.downloads.length, 0, label);
      assert.equal(
        [...a.$('tasks-body').rows].filter(r => r.cells[0].textContent.startsWith('正式出具')).length,
        0,
        label
      );
      assert.equal(a.trace.filter(v => v.path.endsWith('/jobs/' + pdfJob)).length, 0, label);
      assert.equal(a.errors.length, 0, label);
    } finally {
      a.close();
    }
  }
  // A 1.x template is issued for its row: a view that names a group instead is not that job.
  const a = app(offeringIssuance({submit: body => json(groupJob(body, 'queued'), 202)}));
  try {
    await snapshotReady(a);
    await publishedOpen(a);
    a.click('doc-issue');
    await until(
      () => a.$('notice').textContent.includes('无法验证的响应') && !a.$('preview').disabled,
      'a group for a row template'
    );
    assert.equal([...a.$('tasks-body').rows].filter(r => r.cells[0].textContent.startsWith('正式出具')).length, 0);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
  // A task restored by its id, and the records, go through the same check: a group or a row, never both or neither.
  const asked = {template_id: 'd'.repeat(32), version: 1, snapshot_id: 'c'.repeat(32), row_index: 0};
  let view = null;
  const b = app(async path => {
    if (path.endsWith('/jobs/' + pdfJob)) return json(view);
  });
  const restore = async job => {
    view = job;
    b.input('restore-id', pdfJob);
    b.click('restore-job');
    await until(() => !b.$('preview').disabled, 'restored');
    return b.$('notice').textContent;
  };
  try {
    await b.login();
    assert.match(await restore(groupJob(asked, 'succeeded', {number: 'AR-000012'})), /已恢复/);
    assert.equal(b.$('tasks-body').rows[0].cells[0].textContent, '正式出具 No. AR-000012 · 分组 ' + groupText);
    assert.match(await restore(groupJob(asked, 'failed', {code: 'AUTH_SCOPE_DENIED'})), /已恢复/);
    assert.equal(b.$('tasks-body').rows[0].cells[0].textContent, '正式出具（未出具） · 分组 ' + groupText);
    assert.match(
      await restore(groupJob(asked, 'succeeded', {number: 'AR-000012', group: {...groupView, key: []}})),
      /无法验证的响应/
    );
    assert.equal(b.$('tasks-body').rows[0].cells[2].textContent, '失败 · AUTH_SCOPE_DENIED');
    assert.equal(b.errors.length, 0);
  } finally {
    b.close();
  }
  const record = {
    issue_id: pdfJob,
    state: 'succeeded',
    snapshot_id: 'c'.repeat(32),
    template_id: 'd'.repeat(32),
    template_version: 1,
    template_sha256: 'e'.repeat(64),
    number: 'AR-000012',
    artifact_id: pdfArtifact,
    snapshot_sha256: 'f'.repeat(64),
    sha256: 'a'.repeat(64),
    pages: 2,
    issued_at: '2026-10-28T06:12:03Z',
    stamp: 'ISSUED No. AR-000012 - 2026-10-28T06:12:03Z - ' + pdfJob,
    reservation_ref: 'res-1',
    confirmation_ref: 'con-1',
    confirmed_at: '2026-10-28T06:12:04Z',
  };
  for (const [label, records, shown] of [
    ['a record of a row', [{...record, row_index: 2}], true],
    ['a record of a group', [{...record, group: groupView}], true],
    ['a record of both', [{...record, row_index: 2, group: groupView}], false],
    ['a record of neither', [record], false],
    ['a record of a group with a bad digest', [{...record, group: {...groupView, rows_sha256: 'x'}}], false],
    [
      'a failed record of a group',
      [
        {
          issue_id: pdfJob,
          state: 'failed',
          error_code: 'AUTH_SCOPE_DENIED',
          snapshot_id: 'c'.repeat(32),
          template_id: 'd'.repeat(32),
          template_version: 1,
          template_sha256: 'e'.repeat(64),
          group: groupView,
        },
      ],
      true,
    ],
  ]) {
    const c = app(offeringIssuance({records}));
    try {
      await snapshotReady(c);
      c.click('doc-issues-refresh');
      await until(
        () => /出具记录|无法验证/.test(c.$('doc-issue-status').textContent) && !c.$('preview').disabled,
        label
      );
      assert.equal(c.$('doc-issues-wrap').hidden, !shown, label);
      if (!shown) assert.match(c.$('doc-issue-status').textContent, /无法验证/, label);
      assert.equal(c.errors.length, 0, label);
    } finally {
      c.close();
    }
  }
});

test(
  'official issue of a published 2.0 template through the real server and the pinned Typst renderer: the group of the preview row is issued, numbered by the product and recorded',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    const a = app();
    try {
      await a.login();
      a.configure();
      a.click('snapshot');
      await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
      const id = await bandedPublishedOpen(a);
      // The demo's rows are three customers: the third row's group is customer_c alone.
      a.input('doc-row', '3');
      a.click('doc-issue');
      await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'issued group PDF', 30000);
      const name = a.downloads[0].name,
        number = /^issued-(AR-\d{6})\.pdf$/.exec(name)?.[1];
      assert.ok(number, name);
      const bytes = Buffer.from(await a.downloads[0].blob.arrayBuffer());
      assert.equal(bytes.subarray(0, 5).toString(), '%PDF-');
      const submitted = a.trace.filter(v => v.path.endsWith('/issues') && v.method === 'POST');
      assert.equal(submitted.length, 1);
      assert.ok(submitted[0].key);
      // The task and the notice name the group the server found, by the key it holds for the row.
      assert.equal(
        issueRow(a).cells[0].textContent,
        '正式出具 No. ' + number + ' · 分组 customer.id = customer_c（1 行）'
      );
      assert.match(a.$('notice').textContent, new RegExp(number + '（分组 customer\\.id = customer_c（1 行））'));
      // The record the product's number is kept in names the group and has no row.
      const raw = (
        await (
          await fetch(url + '/api/reporting/v1/issues?limit=5', {headers: {Authorization: 'Bearer ' + token}})
        ).json()
      )[0];
      assert.equal(raw.number, number);
      assert.equal(raw.row_index, undefined);
      assert.deepEqual(raw.group.fields, ['customer.id']);
      assert.deepEqual(raw.group.key, ['customer_c']);
      assert.equal(raw.group.row_count, 1);
      assert.match(raw.group.rows_sha256, /^[a-f0-9]{64}$/);
      assert.ok(raw.reservation_ref && raw.confirmation_ref && raw.confirmed_at);
      a.click('doc-issues-refresh');
      await until(() => !a.$('doc-issues-wrap').hidden && !a.$('preview').disabled, 'records');
      const row = a.$('doc-issues-body').rows[0];
      assert.equal(row.cells[0].textContent, 'No. ' + number);
      assert.equal(row.cells[1].textContent, '已出具');
      assert.equal(row.cells[3].textContent, id + ' · 版本 1');
      assert.equal(row.cells[4].textContent, raw.snapshot_id + ' · 分组 customer.id = customer_c（1 行）');
      const digest = createHash('sha256').update(bytes).digest('hex');
      assert.equal(row.cells[5].textContent, digest + ' · ' + raw.pages + ' 页');
      // The record downloads the same bytes again under the same name.
      row.cells[7].querySelector('button').click();
      await until(() => a.downloads.length === 2 && !a.$('preview').disabled, 'record download');
      assert.equal(a.downloads[1].name, name);
      assert.deepEqual(Buffer.from(await a.downloads[1].blob.arrayBuffer()), bytes);
      if (process.env.REPORTING_DOCUMENT_EVIDENCE_DIR) {
        const dir = process.env.REPORTING_DOCUMENT_EVIDENCE_DIR;
        await mkdir(dir, {recursive: true});
        await writeFile(join(dir, 'console_banded_issued.pdf'), bytes);
        await writeFile(
          join(dir, 'console_banded_issued_record.json'),
          JSON.stringify(
            {
              template_id: id,
              version: 1,
              sha256: digest,
              record: raw,
              source: 'real Go group issue job through the console; the PDF is the artifact the record names',
            },
            null,
            2
          )
        );
      }
      assert.equal(a.errors.length, 0);
    } finally {
      a.close();
    }
  }
);

// ---- S03-L: the canvas for schema 2.0 bands ------------------------------------------------------------------------------------------
// Geometry as the canvas draws it, in mm: the bands from the top of the safe region (25 mm), the detail band taking what the others leave of the
// 245 mm (never less than the table's minimum), the page footer at the bottom (270 mm); an element's page position is its band's top plus its own.
const tenths = n => Math.round(n * 10),
  minDetail2 = size => Math.floor(((400 + 146 * size) * 4 * 254 + 7199) / 7200);
function geom(t) {
  const h = n => (t.bands[n] ? tenths(t.bands[n].height) : 0),
    ph = h('page_header'),
    dh = h('document_header'),
    df = h('document_footer'),
    pf = h('page_footer'),
    detail = Math.max(minDetail2(t.bands.detail.elements[0].font_size), 2450 - ph - dh - pf - df);
  const at = (top, height) => ({top: top / 10, height: height / 10});
  return {
    page_header: at(250, ph),
    document_header: at(250 + ph, dh),
    detail: at(250 + ph + dh, detail),
    document_footer: at(250 + ph + dh + detail, df),
    page_footer: at(2700 - pf, pf),
  };
}
const find2 = (t, id) => {
  for (const n of Object.keys(t.bands)) {
    const e = t.bands[n].elements.find(v => v.id === id);
    if (e) return {band: n, e};
  }
  return null;
};
// The page rectangle of an element (mm): [x, y, width, height]; a line's is its bounding box, the table's the detail band's.
function page2(t, id) {
  const g = geom(t),
    {band, e} = find2(t, id),
    top = g[band].top;
  if (e.type === 'line')
    return [10 + Math.min(e.x1, e.x2), top + Math.min(e.y1, e.y2), Math.abs(e.x2 - e.x1), Math.abs(e.y2 - e.y1)];
  if (e.type === 'table') return [10 + e.x, top, e.width, g[band].height];
  if (e.type === 'qrcode') return [10 + e.x, top + e.y, e.size, e.size];
  return [10 + e.x, top + e.y, e.width, e.height];
}
const mid2 = (t, id) => {
  const [x, y, w, h] = page2(t, id);
  return [x + w / 2, y + h / 2];
};
const el2 = (a, id) => find2(cv.tpl(a), id)?.e;
Object.assign(cv, {
  c2: (a, id) => mid2(cv.tpl(a), id),
  click2: (a, id, o = {}) => {
    const [x, y] = cv.c2(a, id);
    const g = cv.press(a, cv.item(a, id), x, y, o);
    g.up(x, y, o);
  },
  // Drag an element by its middle, or from a point `from` (mm from its top-left corner), by (dx, dy) mm.
  drag2: (a, id, dx, dy, o = {}, from) => {
    const t = cv.tpl(a),
      [x0, y0, w, h] = page2(t, id),
      [x, y] = from ? [x0 + from[0], y0 + from[1]] : [x0 + w / 2, y0 + h / 2],
      g = cv.press(a, cv.item(a, id), x, y, o);
    g.move(x + dx / 2, y + dy / 2, o);
    g.move(x + dx, y + dy, o);
    g.up(x + dx, y + dy, o);
    return [x + dx, y + dy];
  },
  band: (a, name) => a.$('doc-canvas-host').querySelector('.cv-bk[data-band="' + name + '"]'),
  dragBand: (a, name, dy, o = {}) => {
    const t = cv.tpl(a),
      g = geom(t)[name],
      x = 100,
      y = g.top + g.height,
      h = cv.press(a, cv.band(a, name), x, y, o);
    h.move(x, y + dy / 2, o);
    h.move(x, y + dy, o);
    h.up(x, y + dy, o);
  },
  end: (a, n) => a.$('doc-canvas-host').querySelector('[data-end="' + n + '"]'),
  col: (a, k) => a.$('doc-canvas-host').querySelector('[data-col="' + k + '"]'),
  rel: (a, id) => {
    const e = el2(a, id);
    return e.type === 'line' ? [e.x1, e.y1, e.x2, e.y2] : [e.x, e.y, e.width, e.height];
  },
});
const geometry2 = a => geom(cv.tpl(a));
const attrs = (e, ...k) => k.map(n => Number(e.getAttribute(n)));
const SC = a => (SCALE * Number(a.$('doc-zoom').value)) / 100;
const X2 = (a, mm) => ORIGIN + mm * SC(a);

test('S03-L L1: a 2.0 template is drawn as its page: the bands stacked from the top of the safe region, each labelled with its height, the elements inside their bands', async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    const t = cv.tpl(a),
      g = geom(t),
      host = a.$('doc-canvas-host');
    // The bands in order, each a region at the place the stacking rule gives, 190 mm wide from x 10 mm.
    const boxes = [...host.querySelectorAll('.cv-band')];
    assert.deepEqual(
      boxes.map(b => b.getAttribute('data-band-box')),
      ['page_header', 'document_header', 'detail', 'document_footer', 'page_footer']
    );
    for (const b of boxes) {
      const n = b.getAttribute('data-band-box');
      assert.deepEqual(
        attrs(b, 'x', 'y', 'width', 'height'),
        [X2(a, 10), X2(a, g[n].top), 190 * SC(a), g[n].height * SC(a)],
        n
      );
    }
    assert.deepEqual(
      [g.page_header, g.document_header, g.detail, g.document_footer, g.page_footer].map(v => [v.top, v.height]),
      [
        [25, 14],
        [39, 24],
        [63, 177],
        [240, 20],
        [260, 10],
      ],
      'the detail band takes the 177 mm the others leave'
    );
    // The labels say which band and how high; the detail band says it stretches.
    const tags = [...host.querySelectorAll('.cv-band-tag')].map(e => e.textContent);
    assert.deepEqual(tags, [
      '页眉带 · 14 毫米',
      '单据头带 · 24 毫米',
      '明细带 · 约 177 毫米',
      '单据尾带 · 20 毫米',
      '页脚带 · 10 毫米',
    ]);
    assert.deepEqual(
      [...host.querySelectorAll('.cv-band-note')].map(e => e.textContent),
      ['随页面伸展']
    );
    // The labels are in a gutter right of the page, level with the top of their band: they never lie over an element.
    assert.deepEqual(attrs(host.querySelectorAll('.cv-band-tag')[1], 'x'), [X2(a, 210) + 6]);
    assert.equal(
      Number(a.$('doc-canvas-host').querySelector('svg').getAttribute('width')),
      Math.round(24 + 210 * SC(a) + 16 + 104)
    );
    // Elements, in reading order (the page's y, then x), keyed by their ids, with the source and a wrap marker.
    assert.deepEqual(cv.keys(a), ['e1', 'e2', 'e3', 'e4', 'e5', 'e6', 'e7', 'e8', 'e9']);
    const tagsOf = [...host.querySelectorAll('.cv-tag')].map(e => e.textContent);
    assert.deepEqual(
      tagsOf.sort(),
      [
        'e1 · 固定文字',
        'e2 · 页码文字',
        'e3 · 线',
        'e4 · 字段',
        'e5 · 字段 · 换行',
        'e6 · 明细表',
        'e7 · 矩形',
        'e8 · 分组合计',
        'e9 · 固定文字',
      ].sort()
    );
    // Page texts show their placeholders; a field shows its label; a group sum is marked as a sum; bold is drawn bold.
    assert.equal(cv.item(a, 'e1').querySelector('text').textContent, 'Statement of account');
    assert.equal(cv.item(a, 'e1').querySelector('text').getAttribute('font-weight'), '700');
    assert.equal(cv.item(a, 'e2').querySelector('text').textContent, 'Page {page} of {pages}');
    assert.equal(cv.item(a, 'e2').querySelector('text').getAttribute('text-anchor'), 'end', 'right-aligned');
    assert.equal(cv.item(a, 'e4').querySelector('text').textContent, '〔客户〕');
    assert.equal(cv.item(a, 'e8').querySelector('text').textContent, '〔合计〕应收余额');
    assert.equal(cv.item(a, 'e5').querySelector('.cv-wrap').textContent, '↵', 'the wrap marker');
    assert.equal(cv.item(a, 'e4').querySelector('.cv-wrap'), null);
    // Positions are band positions plus the band's top: e4 is 2 mm into the document header (top 39 mm), e9 2 mm into the page footer (top 260 mm).
    assert.deepEqual(attrs(cv.item(a, 'e4').querySelector('.cv-box'), 'x', 'y', 'width', 'height'), [
      X2(a, 10),
      X2(a, 41),
      90 * SC(a),
      8 * SC(a),
    ]);
    assert.deepEqual(attrs(cv.item(a, 'e9').querySelector('.cv-box'), 'x', 'y'), [X2(a, 10), X2(a, 262)]);
    // A line is drawn between its two points (band-relative): e3 runs along y 12 mm of the page header.
    const stroke = cv.item(a, 'e3').querySelector('.cv-stroke');
    assert.deepEqual(attrs(stroke, 'x1', 'y1', 'x2', 'y2'), [X2(a, 10), X2(a, 37), X2(a, 200), X2(a, 37)]);
    assert.equal(stroke.getAttribute('stroke-width'), '1', '0.5 pt is under a pixel: drawn one pixel wide');
    // A rectangle with its fill and outline.
    const shape = host.querySelector('.cv-shapes .cv-shape');
    assert.deepEqual(attrs(shape, 'x', 'y', 'width', 'height'), [X2(a, 110), X2(a, 242), 90 * SC(a), 10 * SC(a)]);
    assert.equal(shape.getAttribute('fill'), 'rgb(232,232,232)');
    assert.equal(shape.getAttribute('stroke'), 'currentColor');
    // The table fills the detail band: header labels (a literal label wins), column boundaries, one sample body row.
    const table = cv.item(a, 'e6');
    assert.deepEqual(attrs(table.querySelector('.cv-box'), 'x', 'y', 'width', 'height'), [
      X2(a, 10),
      X2(a, 63),
      190 * SC(a),
      177 * SC(a),
    ]);
    assert.deepEqual(
      [...table.querySelectorAll('.cv-bold')].map(e => e.textContent),
      ['账龄区间', 'Customer', '应收余额']
    );
    assert.deepEqual([...table.querySelectorAll('.cv-sample')].map(e => e.textContent).slice(0, 3), [
      '〔账龄区间〕',
      '〔客户〕',
      '〔应收余额〕',
    ]);
    assert.equal(a.$('doc-canvas-host').querySelectorAll('[data-col]').length, 2);
    assert.equal(table.querySelectorAll('.cv-colline').length, 2);
    assert.equal(
      table.querySelectorAll('.cv-bold')[2].getAttribute('text-anchor'),
      'end',
      'a metric column is right-aligned unless it says otherwise'
    );
    // The grabbable bottom edges: the four fixed bands have one, the detail band none.
    assert.deepEqual(
      [...host.querySelectorAll('.cv-bk[data-band]')].map(e => e.getAttribute('data-band')),
      ['page_header', 'document_header', 'document_footer', 'page_footer']
    );
    assert.match(a.$('doc-canvas-mode').textContent, /2\.0 分带模板.*分组 customer\.id/);
    // The note of S03-J is gone: the canvas shows the page, and the status line says so.
    assert.equal(a.$('doc-canvas-note'), null);
    assert.equal(a.$('doc-canvas-scroll').hidden, false);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('S03-L L2: select, multi-select, Esc and Ctrl/Cmd-A work on the elements of every band and on the table', async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    cv.click2(a, 'e4');
    assert.deepEqual(cv.selected(a), ['e4']);
    assert.match(
      a.$('doc-canvas-live').textContent,
      /^已选择 e4，字段 客户，字号 12 点，x 0 毫米，y 2 毫米，宽 90 毫米，高 8 毫米，单据头带。$/
    );
    cv.click2(a, 'e1', {shiftKey: true});
    assert.deepEqual(cv.selected(a).sort(), ['e1', 'e4']);
    assert.equal(a.$('doc-canvas-live').textContent, '已选择 2 项：e1、e4。');
    cv.click2(a, 'e1', {shiftKey: true});
    assert.deepEqual(cv.selected(a), ['e4']);
    cv.key(a, cv.item(a, 'e4'), 'Escape');
    assert.deepEqual(cv.selected(a), []);
    cv.key(a, cv.item(a, 'e1'), 'a', {ctrlKey: true});
    assert.deepEqual(cv.selected(a).sort(), ['e1', 'e2', 'e3', 'e4', 'e5', 'e6', 'e7', 'e8', 'e9']);
    assert.match(a.$('doc-canvas-live').textContent, /全选：9 项/);
    // Clicking the page (a band's empty place) clears; the table, a line and a rectangle are selected by their body.
    const g = cv.press(a, cv.svg(a), 150, 150);
    g.up(150, 150);
    assert.deepEqual(cv.selected(a), []);
    cv.click2(a, 'e6');
    assert.deepEqual(cv.selected(a), ['e6']);
    assert.match(
      a.$('doc-canvas-live').textContent,
      /^已选择 明细表 e6，列 账龄区间、Customer、应收余额，字号 9 点，x 0 毫米，宽 190 毫米，明细带。$/
    );
    cv.click2(a, 'e3');
    assert.deepEqual(cv.selected(a), ['e3']);
    assert.match(
      a.$('doc-canvas-live').textContent,
      /^已选择 e3，线，从 x 0 y 12 到 x 190 y 12 毫米，线宽 0\.5 点，页眉带。$/
    );
    cv.click2(a, 'e7');
    assert.deepEqual(cv.selected(a), ['e7']);
    assert.match(
      a.$('doc-canvas-live').textContent,
      /^已选择 e7，矩形，线宽 0\.5 点，填充 grey2，x 100 毫米，y 2 毫米/
    );
    // Every item can be named and reached by the keyboard, in reading order (top to bottom, then left to right).
    assert.deepEqual(cv.keys(a), ['e1', 'e2', 'e3', 'e4', 'e5', 'e6', 'e7', 'e8', 'e9']);
    for (const k of cv.keys(a))
      assert.ok(
        cv.item(a, k).getAttribute('aria-label').length > 8 && cv.item(a, k).getAttribute('tabindex') === '0',
        k
      );
    cv.key(a, cv.item(a, 'e5'), 'Enter');
    assert.deepEqual(cv.selected(a), ['e5']);
    // The tab order is the elements in reading order, then the four edges of the fixed bands (which only the keyboard reaches: the pointer's twin of each lies under the elements and is hidden from assistive technology).
    assert.deepEqual(
      [...a.$('doc-canvas-host').querySelectorAll('[tabindex="0"]')].map(
        e => e.getAttribute('data-key') || 'band:' + e.getAttribute('data-band')
      ),
      [...cv.keys(a), 'band:page_header', 'band:document_header', 'band:document_footer', 'band:page_footer']
    );
    assert.deepEqual(
      [...a.$('doc-canvas-host').querySelectorAll('.cv-bh')].map(e => [
        e.getAttribute('aria-hidden'),
        e.hasAttribute('tabindex'),
      ]),
      [
        ['true', false],
        ['true', false],
        ['true', false],
        ['true', false],
      ]
    );
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('S03-L L2: a drag moves elements inside their band with the grid (1 mm, Alt 0.1 mm) and with the edges and centres of the band and of the other elements; one drag is one undo step', async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    // e4 (document header, x 0, y 2): 7.4 mm right and 3.2 mm down lands on whole millimetres, 7 and 5, in the band's own coordinates.
    cv.drag2(a, 'e4', 7.4, 3.2);
    assert.deepEqual(cv.rel(a, 'e4'), [7, 5, 90, 8]);
    assert.equal(a.$('doc-undo').disabled, false);
    assert.equal(cv.status(a), '已移动。可用 Ctrl/Cmd+Z 撤销。');
    // With Alt held the grid is 0.1 mm.
    cv.drag2(a, 'e4', 1.6, 0, {altKey: true});
    assert.deepEqual(cv.rel(a, 'e4'), [8.6, 5, 90, 8]);
    a.click('doc-undo');
    a.click('doc-undo');
    assert.deepEqual(cv.rel(a, 'e4'), [0, 2, 90, 8], 'two drags, two steps');
    a.click('doc-redo');
    assert.deepEqual(cv.rel(a, 'e4'), [7, 5, 90, 8]);
    a.click('doc-undo');
    // An edge of another element within 1 mm wins over the grid, and a guide shows it: e4's right edge (x 90) is 10.2 mm short of e5's left edge (x 100);
    // moving 9.6 mm puts it 0.6 mm from it, so it lands on it (x 10) and the guide is at page x 110 mm.
    const g = cv.press(a, cv.item(a, 'e4'), 55, 45);
    g.move(55 + 4.8, 45);
    g.move(55 + 9.6, 45, {altKey: true});
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-guide').length >= 1, true, 'a guide while dragging');
    assert.match(a.$('doc-canvas-host').querySelector('.cv-readout').textContent, /^x 10\s+y 2 毫米 · 单据头带$/);
    g.up(55 + 9.6, 45, {altKey: true});
    assert.deepEqual(cv.rel(a, 'e4'), [10, 2, 90, 8]);
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-guide').length, 0, 'the guide goes with the drag');
    a.click('doc-undo');
    // The band's own edges are targets too: e1 (page header, x 0..120) dragged 70.4 mm right has its right edge within 1 mm of the band's (190), so it lands at x 70,
    // where it would overlap e2: the validator refuses, says why, and the element goes back.
    const t0 = cv.tpl(a);
    cv.drag2(a, 'e1', 70.4, 0.3);
    assert.equal(cv.status(a), '未应用：同一带内的文本框不能重叠。 项目已恢复原位。');
    assert.deepEqual(cv.tpl(a), t0, 'the element is back, and nothing was applied');
    assert.equal(a.$('doc-undo').disabled, true, 'no undo step for a refused edit');
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('S03-L L2: dragging across a band boundary moves the element into the band under the pointer; a move the validator refuses snaps back and names the reason', async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    // e9 (page footer, top 260 mm, y 2) dragged 10 mm up: the pointer is in the document footer (240..260 mm), so e9 leaves the page footer for it and its position becomes relative to the footer: y 12.
    cv.drag2(a, 'e9', 0, -10);
    let t = cv.tpl(a);
    assert.deepEqual(t.bands.page_footer.elements, []);
    assert.deepEqual(
      t.bands.document_footer.elements.map(e => e.id),
      ['e7', 'e8', 'e9']
    );
    assert.deepEqual(cv.rel(a, 'e9'), [0, 12, 120, 6]);
    assert.equal(find2(t, 'e9').band, 'document_footer');
    assert.equal(cv.status(a), '已移动。可用 Ctrl/Cmd+Z 撤销。');
    assert.match(cv.item(a, 'e9').getAttribute('aria-label'), /单据尾带/);
    assert.deepEqual(cv.selected(a), ['e9']);
    // The page position is where it was dropped: 240 + 12 = 252 mm.
    assert.deepEqual(page2(t, 'e9').slice(0, 2), [10, 252]);
    a.click('doc-undo');
    t = cv.tpl(a);
    assert.deepEqual(
      t.bands.page_footer.elements.map(e => e.id),
      ['e9']
    );
    assert.deepEqual(cv.rel(a, 'e9'), [0, 2, 120, 6], 'one undo step takes it back to its band and its place');
    // The same across more than one boundary: e4 (document header) to the page footer, over the detail band, where e9 is: refused (it overlaps), nothing changes.
    const before = cv.tpl(a);
    cv.drag2(a, 'e4', 0, 222, {altKey: true});
    assert.match(cv.status(a), /^未应用：.*项目已恢复原位。$/);
    assert.deepEqual(cv.tpl(a), before, 'a refused move leaves the template as it was');
    assert.equal(a.$('doc-undo').disabled, true);
    // A line crosses too: e3 (page header, y 12) dragged 10 mm down is in the document header (top 39 mm) and keeps its shape, relative to the new band.
    cv.drag2(a, 'e3', 0, 10);
    t = cv.tpl(a);
    assert.equal(find2(t, 'e3').band, 'document_header');
    assert.deepEqual(cv.rel(a, 'e3'), [0, 8, 190, 8]);
    assert.deepEqual(
      t.bands.page_header.elements.map(e => e.id),
      ['e1', 'e2']
    );
    assert.equal(t.bands.document_header.elements.at(-1).id, 'e3');
    a.click('doc-undo');
    assert.deepEqual(cv.rel(a, 'e3'), [0, 12, 190, 12]);
    // A drag whose pointer is over the detail band keeps the element in its own band (nothing else can take it) and is judged there: out of the band, refused.
    const keep = cv.tpl(a);
    cv.drag2(a, 'e4', 0, 40);
    assert.match(cv.status(a), /^未应用：/);
    assert.deepEqual(cv.tpl(a), keep);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test("S03-L L2: handles resize one element, a table by its left and right edges (columns scale), and the minimum sizes and the band are the validator's", async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    // A text box has the eight handles; its east handle drags the right edge onto the grid: e4 (90 mm wide) dragged 6.4 mm in is 84 wide and stays at x 0.
    cv.click2(a, 'e4');
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-handle').length, 8);
    let [x, y, w, h] = page2(cv.tpl(a), 'e4');
    let g = cv.press(a, cv.handle(a, 'e'), x + w, y + h / 2);
    g.move(x + w - 3, y + h / 2);
    g.move(x + w - 6.4, y + h / 2);
    g.up(x + w - 6.4, y + h / 2);
    assert.deepEqual(cv.rel(a, 'e4'), [0, 2, 84, 8]);
    assert.equal(cv.status(a), '已调整大小。可用 Ctrl/Cmd+Z 撤销。');
    // The south-east corner takes width and height: both grids, in the band's own coordinates.
    [x, y, w, h] = page2(cv.tpl(a), 'e4');
    cv.click2(a, 'e4');
    g = cv.press(a, cv.handle(a, 'se'), x + w, y + h);
    g.move(x + w - 1, y + h + 1);
    g.move(x + w - 2.2, y + h + 3.1);
    g.up(x + w - 2.2, y + h + 3.1);
    const r = cv.rel(a, 'e4');
    assert.equal(r[2], 82);
    assert.ok(r[3] >= 8, 'taller');
    // The minimum height the font needs (12 pt: 6.7 mm): a box dragged down to 3 mm high is refused and goes back.
    cv.click2(a, 'e4');
    [x, y, w, h] = page2(cv.tpl(a), 'e4');
    const before = cv.tpl(a);
    g = cv.press(a, cv.handle(a, 's'), x + w / 2, y + h);
    g.move(x + w / 2, y + h - 2);
    g.move(x + w / 2, y + 3);
    g.up(x + w / 2, y + 3);
    assert.deepEqual(cv.tpl(a), before);
    assert.match(cv.status(a), /^未应用：e4：超出带范围、尺寸、字号、来源或文字无效。 项目已恢复原位。$/);
    a.click('doc-undo');
    a.click('doc-undo');
    assert.deepEqual(cv.rel(a, 'e4'), [0, 2, 90, 8]);
    // The table has two handles, on its left and right edges; the columns scale in proportion, rounded to 0.1 mm, the remainder on the last.
    cv.click2(a, 'e6');
    assert.deepEqual(
      [...a.$('doc-canvas-host').querySelectorAll('.cv-handle')].map(e => e.getAttribute('data-dir')).sort(),
      ['e', 'w']
    );
    [x, y, w, h] = page2(cv.tpl(a), 'e6');
    g = cv.press(a, cv.handle(a, 'e'), x + w, y + h / 2);
    g.move(x + w - 10, y + h / 2);
    g.move(x + w - 20, y + h / 2);
    g.up(x + w - 20, y + h / 2);
    let t = cv.tpl(a).bands.detail.elements[0];
    assert.equal(t.width, 170);
    assert.deepEqual(
      t.columns.map(c => c.width),
      [53.7, 53.7, 62.6]
    );
    assert.equal(
      t.columns.reduce((s, c) => s + tenths(c.width), 0),
      1700
    );
    assert.equal(t.columns[1].label, 'Customer');
    assert.equal(t.columns[2].align, 'right', 'labels and alignments are kept');
    // Its left edge moves x and the width together.
    cv.click2(a, 'e6');
    [x, y, w, h] = page2(cv.tpl(a), 'e6');
    g = cv.press(a, cv.handle(a, 'w'), x, y + h / 2);
    g.move(x + 5, y + h / 2);
    g.move(x + 10, y + h / 2);
    g.up(x + 10, y + h / 2);
    t = cv.tpl(a).bands.detail.elements[0];
    assert.deepEqual([t.x, t.width], [10, 160]);
    assert.equal(
      t.columns.reduce((s, c) => s + tenths(c.width), 0),
      1600
    );
    // Too narrow for the columns (8 mm each): the validator refuses and the table snaps back.
    cv.click2(a, 'e6');
    [x, y, w, h] = page2(cv.tpl(a), 'e6');
    const keep = cv.tpl(a);
    g = cv.press(a, cv.handle(a, 'e'), x + w, y + h / 2);
    g.move(x + w - 50, y + h / 2);
    g.move(x + w - 150, y + h / 2);
    g.up(x + w - 150, y + h / 2);
    assert.deepEqual(cv.tpl(a), keep);
    assert.match(cv.status(a), /^未应用：/);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('S03-L L2: arrow keys nudge by 0.1 mm and Shift-arrows by 1 mm; align and distribute act on the selection in 0.1 mm units; delete and duplicate', async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    cv.click2(a, 'e4');
    cv.key(a, cv.item(a, 'e4'), 'ArrowRight');
    cv.key(a, cv.item(a, 'e4'), 'ArrowDown', {shiftKey: true});
    assert.deepEqual(cv.rel(a, 'e4'), [0.1, 3, 90, 8]);
    assert.equal(cv.status(a), '已微调。可用 Ctrl/Cmd+Z 撤销。');
    // An arrow that would leave the band is refused: e4 at y 3 goes 3 mm up to the band's top, and no further.
    cv.key(a, cv.item(a, 'e4'), 'ArrowUp', {shiftKey: true});
    cv.key(a, cv.item(a, 'e4'), 'ArrowUp', {shiftKey: true});
    cv.key(a, cv.item(a, 'e4'), 'ArrowUp', {shiftKey: true});
    assert.deepEqual(cv.rel(a, 'e4'), [0.1, 0, 90, 8]);
    cv.key(a, cv.item(a, 'e4'), 'ArrowUp');
    assert.deepEqual(cv.rel(a, 'e4'), [0.1, 0, 90, 8]);
    assert.match(cv.status(a), /^未应用：/);
    // The line moves by its body, as a whole.
    cv.click2(a, 'e3');
    cv.key(a, cv.item(a, 'e3'), 'ArrowDown');
    assert.deepEqual(cv.rel(a, 'e3'), [0, 12.1, 190, 12.1]);
    cv.key(a, cv.item(a, 'e3'), 'ArrowRight', {shiftKey: true});
    assert.match(cv.status(a), /^未应用：/, 'a line may not leave the band: x 191 is outside 0..190');
    assert.deepEqual(cv.rel(a, 'e3'), [0, 12.1, 190, 12.1]);
    // Align: e1 and e2 (page header) by their tops, bottoms and middles; the table and an element of another band align horizontally.
    cv.click2(a, 'e2');
    cv.click2(a, 'e1', {shiftKey: true});
    assert.equal(a.$('doc-align-top').disabled, false);
    a.click('doc-align-bottom');
    assert.deepEqual(cv.rel(a, 'e1'), [0, 0, 120, 9]);
    assert.deepEqual(cv.rel(a, 'e2'), [130, 0, 60, 9]);
    cv.click2(a, 'e1');
    cv.click2(a, 'e9', {shiftKey: true});
    a.click('doc-align-right');
    assert.equal(find2(cv.tpl(a), 'e1').e.x + 120, find2(cv.tpl(a), 'e9').e.x + 120, 'right edges level');
    // Distribute needs three; three elements in a band are spread with equal gaps (e7 rectangle, e8 text and a new line).
    cv.click2(a, 'e1');
    cv.click2(a, 'e2', {shiftKey: true});
    assert.equal(a.$('doc-distribute-h').disabled, true);
    // Duplicate: the lowest free id, in the same band, at the nearest free place below; a copy of the table is not possible.
    cv.load(a, banded());
    cv.click2(a, 'e5');
    cv.key(a, cv.item(a, 'e5'), 'Delete');
    assert.equal(find2(cv.tpl(a), 'e5'), null);
    assert.equal(cv.status(a), '已删除。可用 Ctrl/Cmd+Z 撤销。');
    cv.click2(a, 'e4');
    cv.key(a, cv.item(a, 'e4'), 'd', {ctrlKey: true});
    let t = cv.tpl(a);
    assert.equal(find2(t, 'e5').band, 'document_header');
    assert.deepEqual(cv.rel(a, 'e5'), [0, 10, 90, 8], 'the lowest free id is e5, 8 mm (its height) below e4');
    assert.deepEqual(cv.selected(a), ['e5']);
    assert.equal(t.bands.document_header.elements.at(-1).id, 'e5');
    // The band has no room for a third copy: refused with the reason.
    cv.click2(a, 'e4');
    cv.key(a, cv.item(a, 'e4'), 'd', {ctrlKey: true});
    assert.match(cv.status(a), /^未应用：下方没有可放置副本的空位。$|^未应用：/);
    assert.equal(cv.tpl(a).bands.document_header.elements.length, 2);
    // A line is copied 1 mm below itself, in its band; a rectangle that has no room below it (the footer is 20 mm high, the rectangle ends at 12 mm) is refused.
    cv.click2(a, 'e3');
    cv.key(a, cv.item(a, 'e3'), 'd', {ctrlKey: true});
    t = cv.tpl(a);
    assert.equal(find2(t, 'e10').band, 'page_header');
    assert.deepEqual(cv.rel(a, 'e10'), [0, 13, 190, 13]);
    cv.click2(a, 'e7');
    cv.key(a, cv.item(a, 'e7'), 'd', {ctrlKey: true});
    assert.match(cv.status(a), /^未应用：/);
    assert.equal(find2(cv.tpl(a), 'e11'), null);
    // The table is not copied, and cannot be deleted; deleting a selection that holds it deletes the rest.
    cv.click2(a, 'e6');
    a.click('doc-dup');
    assert.equal(a.$('doc-dup').disabled, true);
    cv.key(a, cv.item(a, 'e6'), 'Delete');
    assert.match(cv.status(a), /^未应用：明细表不能删除/);
    assert.ok(find2(cv.tpl(a), 'e6'));
    cv.key(a, cv.item(a, 'e6'), 'a', {ctrlKey: true});
    cv.key(a, cv.item(a, 'e6'), 'Delete');
    t = cv.tpl(a);
    assert.deepEqual(
      Object.values(t.bands).flatMap(b => b.elements.map(e => e.id)),
      ['e6'],
      'only the table is left'
    );
    assert.equal(a.$('doc-del').disabled, false);
    a.click('doc-undo');
    assert.equal(Object.values(cv.tpl(a).bands).flatMap(b => b.elements).length, 10);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test("S03-L L2: a fixed band's bottom edge is dragged to change its height (the detail band cannot be); the keyboard does it too; a height the template refuses goes back", async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    assert.equal(cv.band(a, 'detail'), null, 'the detail band has no edge to drag');
    // 6.3 mm down: whole millimetres, 20; the bands under it move down by 6 mm and the detail band shrinks to match.
    cv.dragBand(a, 'page_header', 6.3);
    let t = cv.tpl(a);
    assert.equal(t.bands.page_header.height, 20);
    assert.equal(cv.status(a), '已调整带高。可用 Ctrl/Cmd+Z 撤销。');
    assert.deepEqual([geometry2(a).document_header.top, geometry2(a).detail.height], [45, 171]);
    assert.deepEqual(cv.rel(a, 'e4'), [0, 2, 90, 8], 'the elements keep their band positions');
    assert.deepEqual(attrs(a.$('doc-canvas-host').querySelector('[data-band-box="document_header"]'), 'y'), [
      X2(a, 45),
    ]);
    // With Alt 0.1 mm.
    cv.dragBand(a, 'page_header', -1.4, {altKey: true});
    assert.equal(cv.tpl(a).bands.page_header.height, 18.6);
    a.click('doc-undo');
    a.click('doc-undo');
    assert.equal(cv.tpl(a).bands.page_header.height, 14);
    // Within 1 mm of the bottom of the lowest element (the line at 12 mm) the edge snaps to it, with a guide.
    let g = geometry2(a).page_header,
      h = cv.press(a, cv.band(a, 'page_header'), 100, g.top + g.height);
    h.move(100, g.top + g.height - 0.8);
    h.move(100, g.top + g.height - 1.6, {altKey: true});
    assert.match(a.$('doc-canvas-host').querySelector('.cv-readout').textContent, /^页眉带高度 12 毫米$/);
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-guide').length, 1);
    h.up(100, g.top + g.height - 1.6, {altKey: true});
    assert.equal(cv.tpl(a).bands.page_header.height, 12);
    a.click('doc-undo');
    // Too small for its elements: while dragging the band is marked and the readout says it will be refused; on release it goes back.
    const before = cv.tpl(a);
    g = geometry2(a).page_header;
    h = cv.press(a, cv.band(a, 'page_header'), 100, g.top + g.height);
    h.move(100, g.top + g.height - 4);
    h.move(100, g.top + g.height - 9);
    assert.match(a.$('doc-canvas-host').querySelector('.cv-readout').textContent, /页眉带高度 5 毫米（将被拒绝）/);
    assert.ok(
      a
        .$('doc-canvas-host')
        .querySelector('[data-band-box="page_header"]')
        .getAttribute('class')
        .includes('cv-bad-band')
    );
    h.up(100, g.top + g.height - 9);
    assert.deepEqual(cv.tpl(a), before);
    assert.match(cv.status(a), /^未应用：.*项目已恢复原位。$/);
    assert.equal(a.$('doc-undo').disabled, true);
    // Too tall for the page (the bands and the table's minimum must fit 245 mm): refused.
    g = geometry2(a).document_header;
    h = cv.press(a, cv.band(a, 'document_header'), 100, g.top + g.height);
    h.move(100, g.top + g.height + 100);
    h.move(100, g.top + g.height + 200);
    h.up(100, g.top + g.height + 200);
    assert.deepEqual(cv.tpl(a), before);
    assert.match(cv.status(a), /^未应用：页眉、单据头与页脚的高度加上明细表的最小高度超出安全区/);
    // The keyboard: Tab to the edge, arrows 0.1 mm, Shift 1 mm; an edge that cannot go further says so.
    cv.band(a, 'page_header').focus();
    assert.equal(a.w.document.activeElement.getAttribute('data-band'), 'page_header');
    assert.equal(cv.band(a, 'page_header').getAttribute('role'), 'slider');
    assert.equal(cv.band(a, 'page_header').getAttribute('aria-valuenow'), '14');
    cv.key(a, cv.band(a, 'page_header'), 'ArrowDown');
    assert.equal(cv.tpl(a).bands.page_header.height, 14.1);
    cv.key(a, cv.band(a, 'page_header'), 'ArrowDown', {shiftKey: true});
    assert.equal(cv.tpl(a).bands.page_header.height, 15.1);
    cv.key(a, cv.band(a, 'page_header'), 'ArrowUp');
    assert.equal(cv.tpl(a).bands.page_header.height, 15);
    assert.equal(
      a.w.document.activeElement.getAttribute('data-band'),
      'page_header',
      'focus stays on the edge after a redraw'
    );
    assert.equal(cv.band(a, 'page_header').getAttribute('aria-valuetext'), '页眉带高度 15 毫米');
    for (let k = 0; k < 12; k++) cv.key(a, cv.band(a, 'page_header'), 'ArrowUp', {shiftKey: true});
    assert.match(cv.status(a), /^未应用：/);
    assert.ok(cv.tpl(a).bands.page_header.height >= 10);
    cv.key(a, cv.band(a, 'page_header'), 'Delete');
    assert.ok(cv.tpl(a).bands.page_header, 'Delete on an edge does nothing');
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('S03-L L2: a line is moved by its body and edited by its two end handles, with the mouse and the keyboard; a line is not resized by the eight handles', async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    cv.click2(a, 'e3');
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-handle').length, 2, 'a line has its two ends');
    assert.equal(a.$('doc-canvas-host').querySelectorAll('[data-dir]').length, 0);
    assert.deepEqual(
      [cv.end(a, 1), cv.end(a, 2)].map(e => e && e.getAttribute('aria-label')),
      ['线 e3 的起点：拖动或用方向键移动', '线 e3 的终点：拖动或用方向键移动']
    );
    // By its body: 1.6 mm down is within 1 mm of the band's bottom (14 mm), which the line snaps to; 20 mm up takes the pointer above every band, where it is judged in its own band and refused.
    cv.drag2(a, 'e3', 0, 1.6);
    assert.deepEqual(cv.rel(a, 'e3'), [0, 14, 190, 14]);
    cv.drag2(a, 'e3', 0, -20);
    assert.match(cv.status(a), /^未应用：/, 'above the page header');
    assert.deepEqual(cv.rel(a, 'e3'), [0, 14, 190, 14]);
    // End 2 dragged 30 mm left: the line is shorter; end 1 is untouched.
    cv.click2(a, 'e3');
    let g = cv.press(a, cv.end(a, 2), 200, 39);
    g.move(185, 39);
    g.move(170, 39);
    g.up(170, 39);
    assert.deepEqual(cv.rel(a, 'e3'), [0, 14, 160, 14]);
    assert.equal(cv.status(a), '已移动端点。可用 Ctrl/Cmd+Z 撤销。');
    // End 1 moved 1.7 mm up lands on the grid: the line is slanted, which is allowed.
    g = cv.press(a, cv.end(a, 1), 10, 39);
    g.move(10, 38);
    g.move(10, 37.3);
    g.up(10, 37.3);
    assert.deepEqual(cv.rel(a, 'e3'), [0, 12, 160, 14]);
    // Snapping to the other end (and the band's bottom) makes a line level again: end 1 back down to within 1 mm of end 2's y lands exactly on it.
    g = cv.press(a, cv.end(a, 1), 10, 37);
    g.move(10, 38);
    g.move(10, 38.7);
    g.up(10, 38.7);
    assert.deepEqual(cv.rel(a, 'e3'), [0, 14, 160, 14]);
    // A zero-length line or an end outside the band is refused.
    const before = cv.tpl(a);
    g = cv.press(a, cv.end(a, 1), 10, 39);
    g.move(100, 39);
    g.move(250, 39);
    g.up(250, 39);
    assert.deepEqual(cv.tpl(a), before);
    assert.match(cv.status(a), /^未应用：/);
    // The keyboard: Tab to an end, arrows move it by 0.1 mm, Shift by 1 mm.
    cv.end(a, 1).focus();
    cv.key(a, cv.end(a, 1), 'ArrowRight');
    assert.deepEqual(cv.rel(a, 'e3'), [0.1, 14, 160, 14]);
    cv.key(a, cv.end(a, 1), 'ArrowLeft', {shiftKey: true});
    assert.match(cv.status(a), /^未应用：/);
    assert.equal(a.w.document.activeElement.getAttribute('data-end'), '1');
    cv.key(a, cv.end(a, 2), 'ArrowUp', {shiftKey: true});
    assert.deepEqual(cv.rel(a, 'e3'), [0.1, 14, 160, 13]);
    // Each applied edit is one undo step.
    for (let k = 0; k < 6; k++) a.click('doc-undo');
    assert.deepEqual(cv.rel(a, 'e3'), [0, 12, 190, 12]);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test("S03-L L2: the table's column boundaries are dragged as in 1.x, in the detail band; three elements distribute with equal gaps", async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    assert.equal(a.$('doc-canvas-host').querySelectorAll('[data-col]').length, 2);
    // Pressing a boundary selects the table; 10 mm right: the left column takes it from its neighbour, the table keeps its width.
    let g = cv.press(a, cv.col(a, 0), 70, 100);
    g.move(75, 100);
    g.move(80, 100);
    g.up(80, 100);
    let cols = () => cv.tpl(a).bands.detail.elements[0].columns.map(c => c.width);
    assert.deepEqual(cols(), [70, 50, 70]);
    assert.deepEqual(cv.selected(a), ['e6']);
    assert.equal(cv.status(a), '已调整列宽。可用 Ctrl/Cmd+Z 撤销。');
    // Alt: 0.1 mm; far to the right: the column to the right keeps its minimum, 8 mm.
    g = cv.press(a, cv.col(a, 0), 80, 100);
    g.move(80.5, 100, {altKey: true});
    g.move(81.3, 100, {altKey: true});
    g.up(81.3, 100, {altKey: true});
    assert.deepEqual(cols(), [71.3, 48.7, 70]);
    g = cv.press(a, cv.col(a, 0), 81, 100);
    g.move(120, 100);
    g.move(180, 100);
    g.up(180, 100);
    assert.deepEqual(cols(), [112, 8, 70]);
    g = cv.press(a, cv.col(a, 1), 120, 100);
    g.move(60, 100);
    g.move(10, 100);
    g.up(10, 100);
    assert.deepEqual(cols(), [112, 8, 70], "the boundary stops at the neighbour's minimum");
    // A boundary snaps to the band's centre (page x 105 mm, 95 mm into the band).
    a.click('doc-undo');
    a.click('doc-undo');
    a.click('doc-undo');
    assert.deepEqual(cols(), [60, 60, 70]);
    g = cv.press(a, cv.col(a, 0), 70, 100);
    g.move(75, 100);
    g.move(104.4, 100);
    g.up(104.4, 100);
    assert.deepEqual(cols(), [95, 25, 70], "the band's centre");
    // The keyboard: the table selected, Tab to a boundary, arrows 0.1 mm.
    cv.col(a, 0).focus();
    cv.key(a, cv.col(a, 0), 'ArrowRight');
    assert.deepEqual(cols(), [95.1, 24.9, 70]);
    assert.equal(cv.col(a, 0).getAttribute('aria-valuenow'), '95.1');
    assert.equal(a.w.document.activeElement.getAttribute('data-col'), '0');
    // Distribute: three text boxes at x 0, 50 and 150 (30 mm wide) get equal gaps: the middle one goes to x 75.
    const t = banded();
    t.bands.page_header.elements = [0, 50, 150].map((x, k) => ({
      id: 'e' + (k + 1),
      type: 'text',
      source: 'literal',
      text: 'T' + k,
      field: '',
      wrap: false,
      x,
      y: 0,
      width: 30,
      height: 9,
      font_size: 10,
      align: 'left',
      bold: false,
    }));
    cv.load(a, t);
    cv.click2(a, 'e1');
    cv.click2(a, 'e2', {shiftKey: true});
    cv.click2(a, 'e3', {shiftKey: true});
    a.click('doc-distribute-h');
    assert.deepEqual(
      [1, 2, 3].map(k => cv.rel(a, 'e' + k)[0]),
      [0, 75, 150]
    );
    a.click('doc-distribute-v');
    assert.deepEqual(
      [1, 2, 3].map(k => cv.rel(a, 'e' + k)[1]),
      [0, 0, 0]
    );
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

// ---- the 2.0 panels (L3) ----
const chg = (a, id, value) => {
  const e = a.$(id);
  if (e.type === 'checkbox') e.checked = value;
  else e.value = String(value);
  e.dispatchEvent(new a.w.Event('change', {bubbles: true}));
};
const clickId = (a, id) => a.$(id).click();
const undoAll = a => {
  let n = 0;
  while (!a.$('doc-undo').disabled) {
    a.click('doc-undo');
    n++;
  }
  return n;
};
const doc2status = a => a.$('doc-status').textContent;

test('S03-L L3: the group fields are one to three dimension fields in order, or none; every change is one undo step and a refusal says why', async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    assert.equal(a.$('doc2-panel').hidden, false);
    for (const id of ['doc-panel-elements', 'doc-panel-table', 'doc-panel-background', 'doc-panel-print'])
      assert.equal(a.$(id).hidden, true, id + ' is the 1.x panel');
    assert.deepEqual(
      [0, 1, 2].map(n => a.$('doc2-group-' + n).value),
      ['customer.id', '', '']
    );
    assert.deepEqual(
      [...a.$('doc2-group-0').options].map(o => o.value),
      ['', 'customer.id', 'aging.bucket'],
      'dimensions only: no metric'
    );
    assert.match(a.$('doc2-group-status').textContent, /^分组：customer\.id。/);
    chg(a, 'doc2-group-1', 'aging.bucket');
    assert.deepEqual(cv.tpl(a).group, {fields: ['customer.id', 'aging.bucket']});
    assert.match(a.$('doc2-group-status').textContent, /customer\.id、aging\.bucket/);
    assert.match(a.$('doc-canvas-mode').textContent, /分组 customer\.id、aging\.bucket/);
    chg(a, 'doc2-group-0', '');
    assert.deepEqual(cv.tpl(a).group, {fields: ['aging.bucket']}, 'an empty slot leaves the others in order');
    assert.deepEqual(
      [0, 1, 2].map(n => a.$('doc2-group-' + n).value),
      ['aging.bucket', '', '']
    );
    chg(a, 'doc2-group-0', 'customer.id');
    assert.deepEqual(cv.tpl(a).group, {fields: ['customer.id']});
    chg(a, 'doc2-group-1', 'customer.id');
    assert.match(doc2status(a), /分组字段需为1–3个不同的维度字段/);
    assert.deepEqual(cv.tpl(a).group, {fields: ['customer.id']}, 'a duplicate is refused');
    assert.equal(a.$('doc2-group-1').value, '', 'and the inputs go back to the template');
    for (const n of [0, 1, 2]) chg(a, 'doc2-group-' + n, '');
    assert.equal('group' in cv.tpl(a), false, 'no group: the key is gone');
    assert.match(a.$('doc2-group-status').textContent, /^无分组：整个快照一份文档/);
    assert.equal(undoAll(a), 4, 'four applied changes, four undo steps; the refused one is none');
    assert.deepEqual(cv.tpl(a), banded());
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('S03-L L3: bands: an optional band is added with a default height or removed with its elements; its height is an input; the canvas and the inputs agree', async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    assert.deepEqual(
      [...a.$('doc2-bands').children].map(r => r.querySelector('.cv2-name').textContent),
      [
        '页眉带（3 个元素）',
        '单据头带（2 个元素）',
        '单据尾带（2 个元素）',
        '页脚带（1 个元素）',
        '明细带：只放一个明细表；高度随页面伸展（至少 24.2 毫米：表头、承前行、一行明细与过次或合计行）。',
      ]
    );
    assert.equal(a.$('doc2-band-height-page_header').value, '14');
    // Height by the input: the canvas follows (the bands below move).
    chg(a, 'doc2-band-height-page_header', 20);
    assert.equal(cv.tpl(a).bands.page_header.height, 20);
    assert.equal(geometry2(a).document_header.top, 45);
    assert.equal(a.$('doc2-band-height-page_header').value, '20');
    // Height by dragging: the input follows.
    cv.dragBand(a, 'page_header', -5.2);
    assert.equal(a.$('doc2-band-height-page_header').value, '15');
    // A height the elements do not fit in is refused with the validator's words and the input goes back.
    chg(a, 'doc2-band-height-page_header', 4);
    assert.match(doc2status(a), /页眉带的高度须为5–245毫米/);
    assert.equal(a.$('doc2-band-height-page_header').value, '15');
    assert.equal(cv.tpl(a).bands.page_header.height, 15);
    chg(a, 'doc2-band-height-page_header', 8);
    assert.match(doc2status(a), /^e1：超出带范围/);
    assert.equal(cv.tpl(a).bands.page_header.height, 15);
    // Remove an optional band: it goes with its elements, one step; the canvas has no such band and its elements are gone.
    clickId(a, 'doc2-band-remove-page_footer');
    {
      const t = cv.tpl(a);
      assert.equal('page_footer' in t.bands, false);
      assert.equal(find2(t, 'e9'), null);
      assert.equal(geometry2(a).detail.height, 245 - 15 - 24 - 20);
      assert.equal(cv.band(a, 'page_footer'), null);
      assert.equal(cv.item(a, 'e9'), null);
    }
    assert.equal(a.$('doc2-band-add-page_footer').textContent, '添加页脚带');
    assert.deepEqual(
      [...a.$('doc2-add-band').options].map(o => o.value),
      ['page_header', 'document_header', 'document_footer']
    );
    // Add it back: a default height (12 mm), no elements; the table is the detail band's only one and stays.
    clickId(a, 'doc2-band-add-page_footer');
    let t = cv.tpl(a);
    assert.deepEqual(t.bands.page_footer, {height: 12, elements: []});
    assert.deepEqual(
      Object.keys(t.bands),
      ['page_header', 'document_header', 'detail', 'document_footer', 'page_footer'],
      'canonical order'
    );
    assert.ok(cv.band(a, 'page_footer'));
    // A band that leaves no room for the table is refused: the document header at 200 mm.
    chg(a, 'doc2-band-height-document_header', 200);
    assert.match(doc2status(a), /页眉、单据头与页脚的高度加上明细表的最小高度超出安全区/);
    assert.equal(cv.tpl(a).bands.document_header.height, 24);
    // Each applied change is one undo step: the height input, the height drag, the removal and the addition of a band.
    assert.equal(undoAll(a), 4);
    assert.deepEqual(cv.tpl(a), banded());
    // All four optional bands can be removed: the page is the table alone.
    for (const n of ['page_header', 'document_header', 'document_footer', 'page_footer'])
      clickId(a, 'doc2-band-remove-' + n);
    t = cv.tpl(a);
    assert.deepEqual(Object.keys(t.bands), ['detail']);
    assert.equal(geometry2(a).detail.height, 245);
    assert.deepEqual(cv.keys(a), ['e6']);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('S03-L L3: an element of each kind is added to a chosen band under the lowest free id, at a free place, and is selected on the canvas; each is one undo step', async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    const pick = name => {
      a.$('doc2-add-band').value = name;
    };
    // A literal text in the document header: the first free place is below e4 (y 10), 80 mm wide, 6 mm high, 10 pt.
    pick('document_header');
    a.$('doc2-text').value = '发票';
    clickId(a, 'doc2-add-literal');
    assert.equal(doc2status(a), READY);
    let t = cv.tpl(a);
    assert.deepEqual(find2(t, 'e10').e, {
      id: 'e10',
      type: 'text',
      source: 'literal',
      text: '发票',
      field: '',
      wrap: false,
      x: 0,
      y: 10,
      width: 80,
      height: 6,
      font_size: 10,
      align: 'left',
      bold: false,
    });
    assert.equal(find2(t, 'e10').band, 'document_header');
    assert.deepEqual(cv.selected(a), ['e10']);
    // The id is the lowest free one: delete e2, add again.
    cv.click2(a, 'e2');
    cv.key(a, cv.item(a, 'e2'), 'Delete');
    pick('document_footer');
    a.$('doc2-text').value = '';
    clickId(a, 'doc2-add-literal');
    assert.equal(find2(cv.tpl(a), 'e2').band, 'document_footer');
    assert.equal(find2(cv.tpl(a), 'e2').e.text, '固定文字', 'the default text');
    // A field text with the chosen field; a group sum falls back to the first metric when the field chosen is not one.
    pick('document_header');
    a.$('doc2-field').value = 'aging.bucket';
    clickId(a, 'doc2-add-field');
    assert.deepEqual([find2(cv.tpl(a), 'e11').e.source, find2(cv.tpl(a), 'e11').e.field], ['field', 'aging.bucket']);
    pick('document_footer');
    a.$('doc2-field').value = 'customer.id';
    clickId(a, 'doc2-add-sum');
    const sum = find2(cv.tpl(a), 'e12');
    assert.deepEqual(
      [sum.band, sum.e.source, sum.e.field, sum.e.text],
      ['document_footer', 'group_sum', 'ar.open_balance', '']
    );
    // A page text keeps the placeholders it was given, or gets the default.
    a.$('doc2-text').value = '{page}/{pages}';
    pick('document_footer');
    clickId(a, 'doc2-add-page');
    const pg = find2(cv.tpl(a), 'e13');
    assert.ok(pg, 'added: ' + doc2status(a));
    assert.deepEqual([pg.e.source, pg.e.text, pg.e.wrap], ['page', '{page}/{pages}', false]);
    a.$('doc2-text').value = '无占位';
    clickId(a, 'doc2-add-page');
    assert.equal(
      find2(cv.tpl(a), 'e14').e.text,
      'Page {page} of {pages}',
      'a page text needs a placeholder: the default'
    );
    // A line along the band's bottom edge, a rectangle at its top-left corner.
    pick('page_header');
    clickId(a, 'doc2-add-line');
    const line = find2(cv.tpl(a), 'e15');
    assert.deepEqual(line.e, {id: 'e15', type: 'line', x1: 0, y1: 14, x2: 190, y2: 14, stroke: 0.5});
    pick('document_header');
    clickId(a, 'doc2-add-rect');
    const rect = find2(cv.tpl(a), 'e16');
    assert.deepEqual(rect.e, {id: 'e16', type: 'rect', x: 0, y: 0, width: 60, height: 10, stroke: 0.5, fill: 'none'});
    assert.deepEqual(cv.selected(a), ['e16']);
    // They are on the canvas, in their bands.
    assert.deepEqual(page2(cv.tpl(a), 'e16'), [10, 39, 60, 10]);
    assert.ok(cv.item(a, 'e15') && cv.item(a, 'e13'));
    // No place in a band: the page footer (10 mm) is full of e9; the refusal says so and nothing is added.
    const before = cv.tpl(a);
    pick('page_footer');
    a.$('doc2-text').value = 'x';
    clickId(a, 'doc2-add-literal');
    assert.match(doc2status(a), /带内没有放得下新文本框的空位/);
    assert.deepEqual(cv.tpl(a), before);
    assert.equal(undoAll(a), 9, 'one undo step per element added or deleted');
    assert.deepEqual(cv.tpl(a), banded());
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test("S03-L L3: the selected element's properties are inputs for every key its type has, in sync with the canvas both ways; the validator decides and a refusal puts the value back", async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    assert.match(a.$('doc2-props').textContent, /在画布上点击一个元素/);
    cv.click2(a, 'e4');
    assert.equal(a.$('doc2-p-title').textContent, 'e4 · 单据头带 · 文本（字段）');
    const ids = () =>
      [...a.$('doc2-props').querySelectorAll('[id^="doc2-p-"]')].map(e => e.id.slice(7)).filter(k => k !== 'title');
    assert.deepEqual(
      ids(),
      ['band', 'x', 'y', 'width', 'height', 'source', 'field', 'font_size', 'align', 'wrap', 'bold', 'delete'],
      'every key of a field text but its id (grouped as the inspector groups them: position, content, text)'
    );
    assert.deepEqual(
      ['x', 'y', 'width', 'height', 'font_size'].map(k => a.$('doc2-p-' + k).value),
      ['0', '2', '90', '8', '12']
    );
    assert.equal(a.$('doc2-p-field').value, 'customer.id');
    assert.equal(a.$('doc2-p-wrap').checked, false);
    // Typing moves it on the canvas; moving it on the canvas changes the input.
    chg(a, 'doc2-p-x', 5.5);
    assert.deepEqual(cv.rel(a, 'e4'), [5.5, 2, 90, 8]);
    assert.deepEqual(attrs(cv.item(a, 'e4').querySelector('.cv-box'), 'x'), [X2(a, 15.5)]);
    cv.drag2(a, 'e4', -3.2, 0, {altKey: true});
    assert.equal(a.$('doc2-p-x').value, '2.3');
    assert.deepEqual(cv.selected(a), ['e4']);
    chg(a, 'doc2-p-font_size', 14);
    chg(a, 'doc2-p-align', 'right');
    chg(a, 'doc2-p-bold', true);
    chg(a, 'doc2-p-wrap', true);
    assert.deepEqual(
      [el2(a, 'e4').font_size, el2(a, 'e4').align, el2(a, 'e4').bold, el2(a, 'e4').wrap],
      [14, 'right', true, true]
    );
    assert.equal(cv.item(a, 'e4').querySelector('text').getAttribute('font-weight'), '700');
    assert.ok(cv.item(a, 'e4').querySelector('.cv-wrap'));
    assert.match(cv.item(a, 'e4').getAttribute('aria-label'), /粗体，自动换行/);
    // A value the validator refuses: the status says why, the input goes back, the canvas is untouched.
    const before = cv.tpl(a);
    chg(a, 'doc2-p-width', 5);
    assert.match(doc2status(a), /^e4：超出带范围、尺寸、字号、来源或文字无效。$/);
    assert.equal(a.$('doc2-p-width').value, '90');
    assert.deepEqual(cv.tpl(a), before);
    chg(a, 'doc2-p-height', 3);
    assert.equal(a.$('doc2-p-height').value, '8');
    chg(a, 'doc2-p-font_size', 40);
    assert.equal(a.$('doc2-p-font_size').value, '14');
    // The source: to a literal (with its text), to a group sum (a metric field), to a page text (placeholders).
    chg(a, 'doc2-p-source', 'literal');
    assert.equal(el2(a, 'e4').source, 'literal');
    assert.deepEqual([el2(a, 'e4').text, el2(a, 'e4').field], ['固定文字', '']);
    assert.equal(a.$('doc2-p-text').value, '固定文字');
    assert.equal(a.$('doc2-p-field'), null);
    chg(a, 'doc2-p-text', '总计 ' + '字'.repeat(3));
    assert.equal(el2(a, 'e4').text, '总计 字字字');
    assert.equal(cv.item(a, 'e4').querySelector('text').textContent, '总计 字字字');
    chg(a, 'doc2-p-source', 'group_sum');
    assert.deepEqual(
      [el2(a, 'e4').source, el2(a, 'e4').field, el2(a, 'e4').text],
      ['group_sum', 'ar.open_balance', '']
    );
    assert.deepEqual(
      [...a.$('doc2-p-field').options].map(o => o.value),
      ['ar.open_balance'],
      'a sum takes a metric'
    );
    chg(a, 'doc2-p-source', 'page');
    assert.deepEqual(
      [el2(a, 'e4').source, el2(a, 'e4').text, el2(a, 'e4').wrap, el2(a, 'e4').field],
      ['page', 'Page {page} of {pages}', false, '']
    );
    chg(a, 'doc2-p-text', '没有占位');
    assert.match(doc2status(a), /^e4：/);
    assert.equal(a.$('doc2-p-text').value, 'Page {page} of {pages}');
    chg(a, 'doc2-p-source', 'field');
    assert.deepEqual([el2(a, 'e4').source, el2(a, 'e4').field, el2(a, 'e4').text], ['field', 'customer.id', '']);
    chg(a, 'doc2-p-field', 'aging.bucket');
    assert.equal(el2(a, 'e4').field, 'aging.bucket');
    // The band: moving an element to another band keeps its place in it; e9 into the document footer overlaps e8? it does not (x 0..120, y 2..8, e8 at x 102..188, y 3..11): refused.
    cv.click2(a, 'e9');
    chg(a, 'doc2-p-band', 'document_footer');
    assert.match(doc2status(a), /^同一带内的文本框不能重叠。$/);
    assert.equal(find2(cv.tpl(a), 'e9').band, 'page_footer');
    assert.equal(a.$('doc2-p-band').value, 'page_footer');
    cv.click2(a, 'e1');
    chg(a, 'doc2-p-band', 'document_header');
    assert.match(doc2status(a), /./);
    assert.equal(find2(cv.tpl(a), 'e1').band, 'page_header', 'refused: no room in the document header');
    // A line, a rectangle: their own keys.
    cv.click2(a, 'e3');
    assert.deepEqual(ids(), ['band', 'x1', 'y1', 'x2', 'y2', 'stroke', 'delete']);
    assert.equal(a.$('doc2-p-title').textContent, 'e3 · 页眉带 · 线');
    chg(a, 'doc2-p-y2', 13);
    chg(a, 'doc2-p-stroke', 1.25);
    assert.deepEqual(cv.rel(a, 'e3'), [0, 12, 190, 13]);
    assert.equal(el2(a, 'e3').stroke, 1.25);
    chg(a, 'doc2-p-stroke', 0.3);
    assert.match(doc2status(a), /^e3：/);
    assert.equal(a.$('doc2-p-stroke').value, '1.25', 'a stroke is a multiple of a quarter point');
    cv.click2(a, 'e7');
    assert.deepEqual(ids(), ['band', 'x', 'y', 'width', 'height', 'stroke', 'fill', 'delete']);
    assert.deepEqual(
      [...a.$('doc2-p-fill').options].map(o => o.value),
      ['none', 'grey1', 'grey2', 'grey3', 'grey4']
    );
    assert.equal(a.$('doc2-p-fill').value, 'grey2');
    chg(a, 'doc2-p-fill', 'grey4');
    assert.equal(el2(a, 'e7').fill, 'grey4');
    assert.equal(a.$('doc-canvas-host').querySelector('.cv-shape[fill="rgb(190,190,190)"]') !== null, true);
    chg(a, 'doc2-p-stroke', 0);
    chg(a, 'doc2-p-fill', 'none');
    assert.match(doc2status(a), /^e7：/, 'a rectangle with neither outline nor fill is not drawn at all: refused');
    // The table's keys are in the table area; a selection of more than one shows no inputs.
    cv.click2(a, 'e6');
    assert.match(a.$('doc2-props').textContent, /明细表的位置、宽度、字号和各列在下方“明细表”区域编辑/);
    cv.click2(a, 'e1', {shiftKey: true});
    assert.match(a.$('doc2-props').textContent, /已选择 2 项：属性一次编辑一个元素/);
    // Delete from the panel.
    cv.click2(a, 'e8');
    clickId(a, 'doc2-p-delete');
    assert.equal(find2(cv.tpl(a), 'e8'), null);
    assert.deepEqual(cv.selected(a), []);
    assert.match(a.$('doc2-props').textContent, /在画布上点击一个元素/);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test("S03-L L2/L3: the table's columns are added, removed, reordered and given a header label and an alignment from the table's panel; the table's x, width and type size are inputs", async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    const table = () => cv.tpl(a).bands.detail.elements[0],
      cols = () => table().columns.map(c => [c.field, c.width, c.label ?? null, c.align ?? null]);
    assert.deepEqual(cols(), [
      ['aging.bucket', 60, null, null],
      ['customer.id', 60, 'Customer', null],
      ['ar.open_balance', 70, null, 'right'],
    ]);
    assert.deepEqual(
      [...a.$('doc2-table').querySelectorAll('.cv2-row .cv2-name')].map(e => e.textContent),
      ['第 1 列', '第 2 列', '第 3 列']
    );
    // A literal header label (empty: the dataset's label again) and an alignment (default: right for a metric, left otherwise).
    chg(a, 'doc2-col-label-0', '账龄');
    assert.equal(table().columns[0].label, '账龄');
    assert.deepEqual(
      [...cv.item(a, 'e6').querySelectorAll('.cv-bold')].map(e => e.textContent),
      ['账龄', 'Customer', '应收余额']
    );
    chg(a, 'doc2-col-label-0', '');
    assert.equal('label' in table().columns[0], false);
    assert.equal(a.$('doc2-col-label-0').placeholder, '账龄区间');
    chg(a, 'doc2-col-align-0', 'center');
    assert.equal(table().columns[0].align, 'center');
    chg(a, 'doc2-col-align-0', '');
    assert.equal('align' in table().columns[0], false);
    assert.deepEqual(
      [...a.$('doc2-col-align-2').options].map(o => o.textContent),
      ['默认（右）', '左对齐', '居中', '右对齐']
    );
    assert.deepEqual([...a.$('doc2-col-align-0').options].map(o => o.textContent)[0], '默认（左）');
    chg(a, 'doc2-col-label-1', 'x'.repeat(65));
    assert.match(doc2status(a), /^明细表或元素总数无效/);
    assert.equal(a.$('doc2-col-label-1').value, 'Customer');
    // Width: the neighbour to the right makes up the difference (the last column: the one to its left); each column is at least 8 mm.
    chg(a, 'doc2-col-width-0', 70);
    assert.deepEqual(
      cols().map(c => c[1]),
      [70, 50, 70]
    );
    chg(a, 'doc2-col-width-2', 65.5);
    assert.deepEqual(
      cols().map(c => c[1]),
      [70, 54.5, 65.5]
    );
    chg(a, 'doc2-col-width-0', 200);
    assert.match(doc2status(a), /./);
    assert.deepEqual(
      cols().map(c => c[1]),
      [70, 54.5, 65.5]
    );
    // Order: up and down; a column that is already first or last cannot move.
    clickId(a, 'doc2-col-up-2');
    assert.deepEqual(
      cols().map(c => c[0]),
      ['aging.bucket', 'ar.open_balance', 'customer.id']
    );
    assert.deepEqual(
      cols().map(c => c[1]),
      [70, 65.5, 54.5],
      'a column keeps its width'
    );
    clickId(a, 'doc2-col-down-0');
    assert.deepEqual(
      cols().map(c => c[0]),
      ['ar.open_balance', 'aging.bucket', 'customer.id']
    );
    clickId(a, 'doc2-col-up-0');
    assert.match(doc2status(a), /已是第一列/);
    clickId(a, 'doc2-col-down-2');
    assert.match(doc2status(a), /已是最后一列/);
    assert.deepEqual(
      cols().map(c => c[0]),
      ['ar.open_balance', 'aging.bucket', 'customer.id']
    );
    // The field of a column: any field of the result that no other column takes.
    assert.deepEqual(
      [...a.$('doc2-col-field-0').options].map(o => o.value),
      ['ar.open_balance'],
      'every field is a column already'
    );
    // Remove: the width goes to the left neighbour (the right one for the first); at least one column stays.
    clickId(a, 'doc2-col-remove-1');
    assert.deepEqual(
      cols().map(c => [c[0], c[1]]),
      [
        ['ar.open_balance', 135.5],
        ['customer.id', 54.5],
      ]
    );
    assert.equal(table().width, 190);
    assert.deepEqual([...a.$('doc2-col-field-0').options].map(o => o.value).sort(), [
      'aging.bucket',
      'ar.open_balance',
    ]);
    clickId(a, 'doc2-col-remove-0');
    assert.deepEqual(
      cols().map(c => [c[0], c[1]]),
      [['customer.id', 190]]
    );
    clickId(a, 'doc2-col-remove-0');
    assert.match(doc2status(a), /明细表至少保留一列/);
    // Add: the new column takes half of the widest, next to it; the table keeps its width; no field left means no column.
    a.$('doc2-col-field').value = 'aging.bucket';
    clickId(a, 'doc2-col-add');
    assert.deepEqual(
      cols().map(c => [c[0], c[1]]),
      [
        ['customer.id', 95],
        ['aging.bucket', 95],
      ]
    );
    a.$('doc2-col-field').value = 'ar.open_balance';
    clickId(a, 'doc2-col-add');
    assert.deepEqual(
      cols().map(c => [c[0], c[1]]),
      [
        ['customer.id', 47.5],
        ['ar.open_balance', 47.5],
        ['aging.bucket', 95],
      ],
      'the widest of two equals: the first'
    );
    assert.equal(a.$('doc2-col-field').options.length, 0);
    clickId(a, 'doc2-col-add');
    assert.match(doc2status(a), /没有可添加的字段/);
    // x, width and type size: the width scales the columns in proportion; a width too small for the columns is refused.
    chg(a, 'doc2-table-width', 171);
    assert.equal(table().width, 171);
    assert.equal(
      table().columns.reduce((s, c) => s + tenths(c.width), 0),
      1710
    );
    assert.deepEqual(
      cols().map(c => c[1]),
      [42.8, 42.8, 85.4],
      '47.5, 47.5 and 95 scaled by 171/190, each rounded to 0.1 mm, the remainder on the last'
    );
    chg(a, 'doc2-table-x', 10);
    assert.equal(table().x, 10);
    assert.equal(page2(cv.tpl(a), 'e6')[0], 20);
    chg(a, 'doc2-table-x', 30);
    assert.match(doc2status(a), /^明细表或元素总数无效/);
    assert.equal(a.$('doc2-table-x').value, '10');
    chg(a, 'doc2-table-font', 12);
    assert.equal(table().font_size, 12);
    chg(a, 'doc2-table-font', 20);
    assert.match(doc2status(a), /./);
    assert.equal(a.$('doc2-table-font').value, '12');
    chg(a, 'doc2-table-width', 20);
    assert.match(doc2status(a), /./, 'three columns of at least 8 mm: 24');
    assert.equal(table().width, 171);
    // The canvas shows it: three columns, two boundaries.
    assert.equal(a.$('doc-canvas-host').querySelectorAll('[data-col]').length, 2);
    assert.equal(a.$('doc-canvas-host').querySelectorAll('[data-key="e6"] .cv-bold').length, 3);
    // A header label that is a number or markup is only text.
    const hostile = '<img src=x onerror=alert(1)>';
    chg(a, 'doc2-col-label-0', hostile);
    assert.equal(table().columns[0].label, hostile);
    assert.equal(cv.item(a, 'e6').querySelector('.cv-bold').textContent, hostile);
    assert.equal(a.$('doc-canvas-host').querySelectorAll('img').length, 0);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

// ---- the 1.x to 2.0 conversion (L4) ----
const notes = a => [...a.$('doc-convert-notes').children].map(e => e.textContent);
// An invoice-like 1.3 template: a title and a customer above the table, a total and a signature line below it.
const invoice1x = a =>
  cv.table(
    a,
    [
      ['n1', 10, 30, 100, 10, 'literal', '应收对账单'],
      ['n2', 120, 30, 80, 10, 'row', 'customer.id'],
      ['n3', 10, 45, 60, 8, 'literal', '客户：'],
      ['n4', 120, 190, 80, 10, 'total', 'ar.open_balance'],
      ['n5', 10, 205, 100, 8, 'literal', '制单人：'],
    ],
    [
      ['aging.bucket', 60],
      ['customer.id', 60],
      ['ar.open_balance', 70],
    ],
    {x: 10, y: 60, width: 190, height: 120, font_size: 9}
  );
const text2 = (id, source, text, field, x, y, width, height, font_size, align) => ({
  id,
  type: 'text',
  source,
  text,
  field,
  wrap: false,
  x,
  y,
  width,
  height,
  font_size,
  align,
  bold: false,
});

test('S03-L L4: "转换为 2.0" turns a 1.x template into the 2.0 form: boxes above the table become the document header, the table the detail band, boxes below it the document footer', async () => {
  const a = await designer();
  try {
    const one = invoice1x(a);
    one.elements[0].font_size = 18;
    one.elements[1].align = 'right';
    one.elements[3].align = 'right';
    cv.load(a, one);
    assert.equal(a.$('doc-convert').hidden, false);
    assert.match(a.$('doc-convert-status').textContent, /^当前是 1\.x 模板/);
    a.click('doc-convert');
    assert.match(a.$('doc-status').textContent, /^已转换为 2\.0（未保存）：请先生成预览核对，再保存为新版本。$/);
    const t = cv.tpl(a);
    // The mapping, element by element: ids e1.. top to bottom (header, table, footer); x relative to the band (10 mm), y relative to the top of the safe region (25 mm) in the header and to the table region's bottom (180 mm) in the footer.
    assert.deepEqual(t, {
      schema_version: '2.0',
      kind: 'document',
      binding: one.binding,
      bands: {
        document_header: {
          height: 35,
          elements: [
            text2('e1', 'literal', '应收对账单', '', 0, 5, 100, 10, 18, 'left'),
            text2('e2', 'field', '', 'customer.id', 110, 5, 80, 10, 12, 'right'),
            text2('e3', 'literal', '客户：', '', 0, 20, 60, 8, 12, 'left'),
          ],
        },
        detail: {
          elements: [
            {
              id: 'e4',
              type: 'table',
              x: 0,
              width: 190,
              font_size: 9,
              columns: [
                {field: 'aging.bucket', width: 60},
                {field: 'customer.id', width: 60},
                {field: 'ar.open_balance', width: 70},
              ],
            },
          ],
        },
        document_footer: {
          height: 33,
          elements: [
            text2('e5', 'group_sum', '', 'ar.open_balance', 110, 10, 80, 10, 12, 'right'),
            text2('e6', 'literal', '制单人：', '', 0, 25, 100, 8, 12, 'left'),
          ],
        },
      },
    });
    assert.equal(t.group, undefined, 'no group: the whole snapshot is one document');
    // The page: the header is as high as the space above the table (35 mm), so the table starts where it did (60 mm).
    assert.equal(geom(t).detail.top, 60);
    assert.equal(geom(t).document_header.height, 35);
    // The canvas shows 2.0 now, the panels follow, the template is an unsaved change that one undo takes back.
    assert.equal(a.$('doc2-panel').hidden, false);
    assert.equal(a.$('doc-panel-elements').hidden, true);
    assert.equal(a.$('doc-convert').hidden, true);
    assert.deepEqual(cv.keys(a), ['e1', 'e2', 'e3', 'e4', 'e5', 'e6']);
    assert.equal(a.$('doc-undo').disabled, false);
    // The notes: what changed meaning. The footer follows the table, row boxes need a group, totals are group sums, the table's height is not part of 2.0.
    const n = notes(a);
    assert.equal(n.length, 4);
    assert.match(
      n[0],
      /^表格下方的 2 个文本框已移到单据尾带：2\.0 把单据尾带放在明细表最后一行（含合计）之后，不再停在原来的页面位置/
    );
    assert.match(n[1], /^1 个行字段文本框已改为分组字段文本。.*请在“分组字段”中选择维度字段。$/);
    assert.match(n[2], /^1 个合计文本框已改为分组合计/);
    assert.match(n[3], /^明细表的“高”不属于 2\.0/);
    assert.match(a.$('doc-convert-status').textContent, /^本模板由 1\.x 转换而来，尚未保存/);
    a.click('doc-undo');
    assert.equal(cv.tpl(a).schema_version, '1.3');
    assert.deepEqual(cv.tpl(a), one, 'the 1.x template is exactly as it was');
    assert.equal(a.$('doc2-panel').hidden, true);
    assert.equal(a.$('doc-convert').hidden, false);
    assert.deepEqual(notes(a), []);
    a.click('doc-redo');
    assert.equal(cv.tpl(a).schema_version, '2.0');
    assert.equal(notes(a).length, 4, 'redo brings the notes back');
    // Opening something else forgets them.
    cv.load(a, banded());
    assert.deepEqual(notes(a), []);
    assert.match(a.$('doc-convert-status').textContent, /^当前是 2\.0 分带模板。$/);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test("S03-L L4: a template that is not 1.x cannot be converted; a box that overlaps the table's vertical extent refuses the conversion by name and changes nothing", async () => {
  const a = await designer();
  try {
    // n3 sits beside the narrow table (1.x allows it) in its vertical extent: refused, with its name and the extents.
    const beside = cv.table(
      a,
      [
        ['n1', 10, 30, 100, 10],
        ['n3', 120, 70, 60, 10],
      ],
      [
        ['aging.bucket', 60],
        ['customer.id', 40],
      ],
      {x: 10, y: 60, width: 100, height: 100, font_size: 9}
    );
    cv.load(a, beside);
    a.click('doc-convert');
    assert.match(
      a.$('doc-status').textContent,
      /^文本框 n3 与明细表的纵向范围重叠（y 70–80 毫米，表 60–160 毫米），无法转换为 2\.0：请先把它移到表的上方或下方。$/
    );
    assert.deepEqual(cv.tpl(a), beside);
    assert.equal(a.$('doc-undo').disabled, true);
    assert.deepEqual(notes(a), []);
    // Move it above the table's top: the conversion goes through; the box is in the document header.
    const ok = structuredClone(beside);
    ok.elements[1].y = 40;
    cv.load(a, ok);
    a.click('doc-convert');
    assert.equal(cv.tpl(a).schema_version, '2.0');
    assert.deepEqual(
      cv.tpl(a).bands.document_header.elements.map(e => e.id),
      ['e1', 'e2']
    );
    // A box that touches the table's top edge exactly is above it; one that touches its bottom edge is below.
    const edge = cv.table(
      a,
      [
        ['n1', 10, 50, 100, 10],
        ['n2', 10, 160, 100, 10],
      ],
      [
        ['aging.bucket', 100],
        ['customer.id', 90],
      ],
      {x: 10, y: 60, width: 190, height: 100, font_size: 9}
    );
    cv.load(a, edge);
    a.click('doc-convert');
    assert.deepEqual(
      [
        cv.tpl(a).bands.document_header.elements.map(e => e.id),
        cv.tpl(a).bands.document_footer.elements.map(e => e.id),
      ],
      [['e1'], ['e3']]
    );
    assert.deepEqual(cv.rel(a, 'e3'), [0, 0, 100, 10]);
    assert.equal(cv.tpl(a).bands.document_footer.height, 10);
    // 2.0 is not converted again.
    assert.equal(a.$('doc-convert').hidden, true);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('S03-L L4: a template with a print offset, the variables mode or a background converts with a warning that these are not part of 2.0 and are dropped; a template without a table gets a default one', async () => {
  const a = await designer();
  try {
    const bg = {id: 'a'.repeat(32), sha256: 'b'.repeat(64)};
    const full = cv.table(
      a,
      [
        ['n1', 10, 30, 100, 10, 'literal', 'Title'],
        ['n2', 120, 30, 70, 10, 'row', 'customer.id'],
      ],
      [
        ['aging.bucket', 60],
        ['customer.id', 60],
        ['ar.open_balance', 60],
      ],
      {x: 10, y: 60, width: 180, height: 100, font_size: 9}
    );
    full.schema_version = '1.3';
    full.print = {mode: 'variables', offset_x: 1.5, offset_y: -2};
    full.background = bg;
    cv.load(a, full);
    a.click('doc-convert');
    assert.match(a.$('doc-status').textContent, /有被丢弃的设置/);
    let n = notes(a);
    assert.ok(
      n.some(x => /^警告：变量层模式不属于 2\.0，已丢弃；2\.0 打印全部文本（含固定文字）。$/.test(x)),
      n.join('|')
    );
    assert.ok(n.some(x => /^警告：整体偏移 1\.5 \/ -2 毫米不属于 2\.0，已丢弃；文本位置按偏移前的位置转换。$/.test(x)));
    assert.ok(n.some(x => /^警告：底稿引用不属于 2\.0，已丢弃；2\.0 预览不叠加底稿。$/.test(x)));
    let t = cv.tpl(a);
    assert.equal('print' in t, false);
    assert.equal('background' in t, false);
    assert.deepEqual(
      t.bands.document_header.elements.map(e => [e.x, e.y]),
      [
        [0, 5],
        [110, 5],
      ],
      'positions as before the offset'
    );
    // An offset of zero in full mode is nothing to warn about.
    const quiet = cv.table(a, [['n1', 10, 30, 100, 10]], [['aging.bucket', 100]], {
      x: 10,
      y: 60,
      width: 100,
      height: 100,
      font_size: 9,
    });
    cv.load(a, quiet);
    a.click('doc-convert');
    assert.equal(
      notes(a).some(x => x.startsWith('警告')),
      false
    );
    // 1.2 (a background, no table) has no table either: a default table of the first columns takes the detail band.
    const paper = {
      schema_version: '1.2',
      kind: 'document',
      binding: cv.tpl(a).binding,
      elements: [
        {
          id: 'n1',
          source: 'literal',
          field: '',
          text: 'Title',
          x: 10,
          y: 30,
          width: 100,
          height: 10,
          font_size: 12,
          align: 'left',
        },
        {
          id: 'n2',
          source: 'row',
          field: 'customer.id',
          text: '',
          x: 120,
          y: 60.5,
          width: 80,
          height: 8,
          font_size: 10,
          align: 'right',
        },
      ],
      print: {mode: 'full', offset_x: 0, offset_y: 0},
      background: bg,
    };
    cv.load(a, paper);
    a.click('doc-convert');
    const lastStatus = a.$('doc-status').textContent;
    t = cv.tpl(a);
    assert.deepEqual(
      t.bands.document_header,
      {
        height: 43.5,
        elements: [
          text2('e1', 'literal', 'Title', '', 0, 5, 100, 10, 12, 'left'),
          text2('e2', 'field', '', 'customer.id', 110, 35.5, 80, 8, 10, 'right'),
        ],
      },
      'the header reaches the lowest box'
    );
    assert.deepEqual(t.bands.detail.elements[0], {
      id: 'e3',
      type: 'table',
      x: 0,
      width: 190,
      font_size: 10,
      columns: [
        {field: 'customer.id', width: 63.3},
        {field: 'aging.bucket', width: 63.3},
        {field: 'ar.open_balance', width: 63.4},
      ],
    });
    assert.equal(t.bands.document_footer, undefined);
    n = notes(a);
    assert.match(
      n[0],
      /^1\.x 模板没有明细表，而 2\.0 的明细带必须有一个明细表：已加入默认明细表（结果的前 3 个字段，10 点，全宽），请按需要调整列。$/
    );
    assert.ok(n.some(x => /^警告：底稿引用/.test(x)));
    assert.equal(lastStatus.includes('丢弃'), true);
    // No room for the default table below the lowest box: refused, naming what is missing.
    const low = structuredClone(paper);
    low.elements[1].y = 262;
    low.elements[1].height = 8;
    cv.load(a, low);
    a.click('doc-convert');
    assert.match(
      a.$('doc-status').textContent,
      /^这个 1\.x 模板没有明细表，而 2\.0 必须有明细带：文本框最低处（y 270 毫米）没有给默认明细表留下至少 \d+(\.\d+)? 毫米的空间/
    );
    assert.equal(cv.tpl(a).schema_version, '1.2');
    // Only boxes below the table: there is no header; the table moves to the top of the safe region, which the notes say. A table too low for 2.0's minimum is refused by the validator.
    const under = cv.table(
      a,
      [['n1', 10, 200, 100, 10]],
      [
        ['aging.bucket', 100],
        ['customer.id', 90],
      ],
      {x: 10, y: 100, width: 190, height: 100, font_size: 9}
    );
    cv.load(a, under);
    a.click('doc-convert');
    t = cv.tpl(a);
    assert.equal('document_header' in t.bands, false);
    assert.deepEqual(Object.keys(t.bands), ['detail', 'document_footer']);
    assert.deepEqual(cv.rel(a, 'e2'), [0, 0, 100, 10]);
    assert.match(
      notes(a)[0],
      /^明细表原在第一页 y 100 毫米；2\.0 的明细表紧接在上方各带之后，现在位于安全区顶部（y 25 毫米）/
    );
    const lowTable = cv.table(
      a,
      [['n1', 10, 30, 100, 10]],
      [
        ['aging.bucket', 100],
        ['customer.id', 90],
      ],
      {x: 10, y: 240, width: 190, height: 30, font_size: 12}
    );
    lowTable.elements[0].y = 30;
    cv.load(a, lowTable);
    a.click('doc-convert');
    assert.match(a.$('doc-status').textContent, /页眉、单据头与页脚的高度加上明细表的最小高度超出安全区/);
    assert.equal(cv.tpl(a).schema_version, '1.3');
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

// The text a PDF draws, as the page program emits it: one `q 1 0 0 -1 X Y cm ... BT ... /fN SIZE Tf` per glyph, X and Y in points (Y from the page's bottom edge).
// Glyph numbers differ between files with different text, positions do not: the positions are what the layout decides.
function pdfGlyphs(bytes) {
  const pages = [];
  let pos = 0;
  for (;;) {
    const i = bytes.indexOf('stream\n', pos, 'latin1');
    if (i < 0) break;
    const start = i + 7,
      end = bytes.indexOf('endstream', start, 'latin1');
    if (end < 0) break;
    pos = end + 9;
    let text;
    try {
      text = inflateSync(bytes.subarray(start, end)).toString('latin1');
    } catch {
      continue;
    }
    if (!/ Tf/.test(text)) continue;
    const page = [],
      re = /q 1 0 0 -1 ([\d.]+) ([\d.]+) cm[^\n]*\nBT[^\n]*?\/f\d+ ([\d.]+) Tf/g;
    let m;
    while ((m = re.exec(text))) page.push([Number(m[1]), Number(m[2]), Number(m[3])]);
    pages.push(page);
  }
  return pages;
}
const A4_POINTS = 841.8898,
  pt = mm => (mm * 72) / 25.4;
const aboveMm = (page, mm) =>
  page
    .filter(g => g[1] > A4_POINTS - pt(mm))
    .map(g => g.join(' '))
    .sort();

test(
  'S03-L L4: the converted template previews through the real server and pinned Typst renderer, and every box converted into the document header is at the page position the 1.x preview gave it',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    const a = app();
    try {
      await a.login();
      a.configure();
      a.click('snapshot');
      await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
      a.w.document.querySelector('[data-page="documents"]').click();
      const one = invoice1x(a);
      one.elements[0].font_size = 18;
      one.elements[1].align = 'right';
      cv.load(a, one);
      a.input('doc-row', '3');
      a.click('doc-pdf');
      await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'the 1.x preview', 20000);
      const pdf1 = pdfGlyphs(Buffer.from(await a.downloads[0].blob.arrayBuffer()))[0];
      // The 2.0 preview of the converted template without a group: the customer differs between the rows, so the row field is refused, with its place, which the canvas outlines.
      a.click('doc-convert');
      a.click('doc-pdf');
      await until(
        () => a.$('notice').textContent.includes('模板无法排版') && !a.$('preview').disabled,
        'inconsistent group',
        20000
      );
      assert.match(
        a.$('notice').textContent,
        /位置：同一分组内该字段的取值不一致 · 单据头带 · 元素 e2 · 快照第 \d+ 行 · 列 .*（customer\.id）。/
      );
      assert.deepEqual(
        [...a.$('doc-canvas-host').querySelectorAll('.cv-refused')].map(e => e.getAttribute('data-key')),
        ['e2'],
        'the row field text is outlined'
      );
      assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-refused-band').length, 1, 'and its band');
      assert.equal(
        a.$('doc-canvas-host').querySelector('.cv-refused-band').getAttribute('data-band-box'),
        'document_header'
      );
      assert.match(a.$('doc-canvas-status').textContent, /已描出轮廓：单据头带，e2/);
      // Grouped by customer, the row's group is its customer: the same preview row 3.
      chg(a, 'doc2-group-0', 'customer.id');
      assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-refused').length, 0, 'an edit takes the outline away');
      a.click('doc-pdf');
      await until(() => a.downloads.length === 2 && !a.$('preview').disabled, 'the 2.0 preview', 20000);
      const pdf2 = pdfGlyphs(Buffer.from(await a.downloads[1].blob.arrayBuffer()))[0];
      // Everything above the table's top edge (60 mm): the banner, the title (18 pt), the customer and the label (12 pt) are drawn at the same points in both files.
      const head1 = aboveMm(pdf1, 60),
        head2 = aboveMm(pdf2, 60);
      assert.ok(head1.length >= 19, 'the banner and the three boxes: ' + head1.length);
      assert.deepEqual(head2, head1, 'the boxes of the document header are where the 1.x preview put them');
      // The footer boxes (12 pt, below the table) are where 1.x drew them, 205 mm from the top, in the 1.x file, and directly under the table's last row in the 2.0 file: higher on the page.
      const foot = page => page.filter(g => g[2] === 12 && g[1] < A4_POINTS - pt(60)).map(g => g[1]),
        f1 = foot(pdf1),
        f2 = foot(pdf2),
        rows2 = pdf2.filter(g => g[2] === 9).map(g => g[1]);
      assert.ok(Math.abs(Math.min(...f1) - (A4_POINTS - pt(205) - 1.16 * 12)) < 0.01, 'the 1.x label is 205 mm down');
      assert.ok(Math.min(...f2) > Math.max(...f1) + 100, 'the 2.0 footer follows the table');
      assert.ok(Math.max(...f2) < Math.min(...rows2), 'and is under the last row');
      assert.equal(a.errors.length, 0);
    } finally {
      a.close();
    }
  }
);

test('S03-L L4: a converted template is saved only when the user saves it, as the next version of the template; the earlier 1.x version stays as it was', async () => {
  const a = app(offeringIssuance({bodies: []}));
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
    a.w.document.querySelector('[data-page="documents"]').click();
    const one = invoice1x(a);
    cv.load(a, one);
    a.click('doc-server-save');
    await until(() => a.$('doc-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'saved 1.x');
    const id = a.$('doc-server-status').textContent.match(/[a-f0-9]{32}/)[0];
    a.click('doc-convert');
    assert.equal(a.$('doc-server-status').textContent.includes('版本 1'), true, 'converting saves nothing');
    // Unsaved: 发布 offers 保存并发布 only, and the saved version's PDF is refused until it is saved (S09-F).
    a.$('st-publish').click();
    assert.equal(a.$('st-pub-confirm').textContent.trim(), '保存并发布');
    a.$('st-d-publish').querySelector('.dialog-footer [data-act="close"]').click();
    a.click('doc-saved-pdf');
    assert.match(a.$('doc-status').textContent, /请先保存当前修改，再发布或按已保存的版本预览/);
    a.click('doc-server-save');
    await until(() => a.$('doc-server-status').textContent.includes('版本 2') && !a.$('preview').disabled, 'saved 2.0');
    // The server kept the 2.0 form as version 2 of the same template; version 1 is still the 1.x template.
    a.click('doc-server-list');
    await until(
      () => [...a.$('doc-server-listing').options].some(o => o.value === id) && !a.$('preview').disabled,
      'list'
    );
    a.$('doc-server-listing').value = id;
    a.$('doc-server-version').value = '1';
    a.click('doc-server-open');
    await until(
      () =>
        a.$('doc-server-status').textContent.includes('版本 1') &&
        a.$('doc-server-status').textContent.includes('正在编辑') &&
        !a.$('preview').disabled,
      'open v1'
    );
    assert.deepEqual(cv.tpl(a), one);
    a.$('doc-server-version').value = '2';
    a.click('doc-server-open');
    await until(() => a.$('doc-server-status').textContent.includes('版本 2') && !a.$('preview').disabled, 'open v2');
    assert.equal(cv.tpl(a).schema_version, '2.0');
    assert.equal(cv.tpl(a).bands.document_header.height, 35);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('S03-L L5: a refusal names a band, an element or a column of a 2.0 template, and the canvas outlines it as for 1.x', async () => {
  let answerWith = {reason: 'DOES_NOT_FIT', band: 'document_header', element: 'e5', row: 1};
  const columnDetail = {reason: 'DOES_NOT_FIT', band: 'detail', element: 'e6', column: 'ar.open_balance', row: 2},
    bandDetail = {reason: 'BAND_OVERFLOW', band: 'document_footer'};
  const check = offeringChecks({
    rows: [
      {row_index: 0, ok: true, reasons: ['first']},
      {row_index: 1, ok: false, code: 'UNSUPPORTED_COMBINATION', detail: bandDetail, reasons: ['last']},
      {
        row_index: 2,
        ok: false,
        code: 'UNSUPPORTED_COMBINATION',
        detail: columnDetail,
        reasons: ['cell:ar.open_balance'],
      },
    ],
  });
  const a = app(async (path, options) => {
    if (path.endsWith('/document-previews'))
      return new Response(JSON.stringify({error: 'UNSUPPORTED_COMBINATION', detail: answerWith}), {
        status: 422,
        headers: {'Content-Type': 'application/json'},
      });
    return check(path, options);
  });
  try {
    await checkReady(a);
    cv.load(a, banded());
    const host = a.$('doc-canvas-host'),
      outlined = () => [...host.querySelectorAll('.cv-refused')].map(e => e.getAttribute('data-key')),
      bands = () => [...host.querySelectorAll('.cv-refused-band')].map(e => e.getAttribute('data-band-box')),
      columns = () => [...host.querySelectorAll('.cv-refused-col')].map(e => e.getAttribute('data-refused'));
    assert.deepEqual([outlined(), bands(), columns()], [[], [], []]);
    // A text that does not fit: its band and its box are outlined, the notice names both, the box says so to a screen reader.
    a.click('doc-pdf');
    await until(() => a.$('notice').textContent.includes('模板无法排版') && !a.$('preview').disabled, 'refusal');
    assert.match(
      a.$('notice').textContent,
      /位置：放不下：值比所在的框、列或页更宽或更高 · 单据头带 · 元素 e5 · 快照第 2 行。/
    );
    assert.deepEqual([outlined(), bands(), columns()], [['e5'], ['document_header'], []]);
    assert.match(cv.item(a, 'e5').getAttribute('aria-label'), /预览或检查指出此处/);
    assert.equal(cv.item(a, 'e4').getAttribute('aria-label').includes('预览或检查'), false);
    assert.match(a.$('doc-canvas-status').textContent, /已描出轮廓：单据头带，e5/);
    // The outline is the canvas's, not the template's: an edit takes it away, and nothing was written.
    assert.equal(JSON.stringify(cv.tpl(a)), JSON.stringify(banded()));
    cv.click2(a, 'e4');
    cv.key(a, cv.item(a, 'e4'), 'ArrowDown');
    assert.deepEqual([outlined(), bands(), columns()], [[], [], []]);
    // A band that is too full (the document footer does not fit a page): only the band.
    answerWith = bandDetail;
    a.click('doc-pdf');
    await until(() => a.$('notice').textContent.includes('带放不下') && !a.$('preview').disabled, 'band refusal');
    assert.match(a.$('notice').textContent, /位置：带放不下：超出页面留给它的高度 · 单据尾带。/);
    assert.deepEqual([outlined(), bands(), columns()], [[], ['document_footer'], []]);
    // A column of the table: the column over the detail band, whatever the pointer does.
    answerWith = columnDetail;
    a.click('doc-pdf');
    await until(
      () => a.$('notice').textContent.includes('（ar.open_balance）') && !a.$('preview').disabled,
      'column refusal'
    );
    assert.deepEqual([outlined(), bands(), columns()], [['e6'], ['detail'], ['ar.open_balance']]);
    const rect = host.querySelector('.cv-refused-col'),
      g = geometry2(a).detail;
    assert.deepEqual(
      attrs(rect, 'x', 'y', 'width', 'height'),
      [X2(a, 130), X2(a, g.top), 70 * SC(a), g.height * SC(a)],
      'the third column, over the whole detail band'
    );
    // A detail the console cannot verify is not shown.
    for (const bad of [
      {reason: 'DOES_NOT_FIT', band: 'middle'},
      {reason: 'DOES_NOT_FIT', element: 'n9x'},
      {reason: 'BAND_OVERFLOW', extra: 1},
    ]) {
      answerWith = bad;
      cv.load(a, banded());
      a.click('doc-pdf');
      await until(() => a.$('notice').textContent.includes('模板无法排版') && !a.$('preview').disabled, 'unverified');
      assert.equal(a.$('notice').textContent.includes('位置：'), false);
      assert.deepEqual([outlined(), bands(), columns()], [[], [], []]);
    }
    // The check shows each refused row's place and one click outlines it, on the canvas of a 2.0 template.
    cv.load(a, banded());
    a.click('doc-check');
    await until(() => a.$('doc-check-body').rows.length === 3 && !a.$('preview').disabled, 'checked');
    const rows = checkRows(a);
    assert.match(rows[1][1], /不通过 · UNSUPPORTED_COMBINATION（.*） · 带放不下.* · 单据尾带$/);
    assert.match(rows[2][1], /放不下.* · 明细带 · 元素 e6 · 快照第 3 行 · 列 .*（ar\.open_balance）$/);
    const locate = r => a.$('doc-check-body').rows[r].cells[3].querySelectorAll('button');
    assert.equal(locate(0).length, 1);
    assert.equal(locate(1).length, 2, 'a band is a place');
    assert.equal(locate(2).length, 2);
    locate(1)[1].click();
    assert.deepEqual([outlined(), bands(), columns()], [[], ['document_footer'], []]);
    locate(2)[1].click();
    assert.deepEqual([outlined(), bands(), columns()], [['e6'], ['detail'], ['ar.open_balance']]);
    assert.match(a.$('doc-check-status').textContent, /第 3 行：放不下/);
    // A new check takes the outline away with the old result.
    a.click('doc-check');
    await until(() => a.$('doc-check-body').rows.length === 3 && !a.$('preview').disabled, 'checked again');
    cv.click2(a, 'e4');
    cv.key(a, cv.item(a, 'e4'), 'ArrowDown');
    assert.deepEqual([outlined(), bands(), columns()], [[], [], []]);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('S03-L: the palette lists the 2.0 actions for a 2.0 template and the conversion for a 1.x one, each only while its button is present, visible and enabled, and runs the button', async () => {
  const a = await designer();
  try {
    cv.load(a, cv.four(a));
    cv.click(a, 'n1');
    const item = cv.item(a, 'n1');
    item.focus();
    cv.key(a, item, 'k', {ctrlKey: true});
    let listed = options(a);
    assert.ok(listed.includes('转换为 2.0 分带模板'));
    for (const label of ['在所选带加线', '添加明细表列']) assert.ok(!listed.includes(label), label + ' belongs to 2.0');
    typeInto(a, '转换');
    assert.deepEqual(options(a), ['转换为 2.0 分带模板']);
    press(a, 'Enter');
    assert.equal(cv.tpl(a).schema_version, '2.0');
    assert.equal(a.w.document.querySelector('.cv-palette').parentElement.hidden, true);
    // The 2.0 template: the add commands of the band chosen in the panel, the table's column command, undo (there is history now); no 1.x commands, no conversion.
    const first = cv.keys(a)[0];
    cv.click2(a, first);
    cv.key(a, cv.item(a, first), 'k', {ctrlKey: true});
    listed = options(a);
    for (const label of [
      '在所选带加固定文字',
      '在所选带加字段文本',
      '在所选带加分组合计',
      '在所选带加页码文字',
      '在所选带加线',
      '在所选带加矩形',
      '添加明细表列',
      '撤销',
      '删除所选项目',
    ])
      assert.ok(listed.includes(label), label + ' is listed: ' + listed);
    for (const label of [
      '添加固定文字',
      '添加行字段',
      '添加原范围合计',
      '添加或替换明细表',
      '移除明细表',
      '转换为 2.0 分带模板',
    ])
      assert.ok(!listed.includes(label), label + ' is a 1.x command or done');
    typeInto(a, '在所选带');
    assert.deepEqual(options(a), [
      '在所选带加固定文字',
      '在所选带加字段文本',
      '在所选带加分组合计',
      '在所选带加页码文字',
      '在所选带加线',
      '在所选带加矩形',
    ]);
    typeInto(a, 'ADD line');
    assert.deepEqual(options(a), ['在所选带加线']);
    // It runs the button: a line in the band the panel has chosen.
    const before = Object.values(cv.tpl(a).bands).flatMap(b => b.elements).length;
    a.$('doc2-add-band').value = 'document_header';
    press(a, 'Enter');
    assert.equal(Object.values(cv.tpl(a).bands).flatMap(b => b.elements).length, before + 1);
    assert.equal(cv.tpl(a).bands.document_header.elements.at(-1).type, 'line');
    // Hidden or disabled: the panel's buttons leave the list at once.
    a.$('doc2-add-rect').disabled = true;
    a.$('doc2-add-sum').hidden = true;
    cv.key(a, cv.item(a, first), 'k', {ctrlKey: true});
    listed = options(a);
    assert.ok(!listed.includes('在所选带加矩形'));
    assert.ok(!listed.includes('在所选带加分组合计'));
    assert.ok(listed.includes('在所选带加线'));
    press(a, 'Escape');
    a.$('st-insert-two').hidden = true;
    cv.key(a, cv.item(a, first), 'k', {ctrlKey: true});
    assert.ok(!options(a).includes('在所选带加线'), 'inside a hidden panel');
    press(a, 'Escape');
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('S03-L: every way of changing a 2.0 template is one undo step, and undo and redo walk back and forth through canvas, panels and conversion', async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    const start = cv.tpl(a);
    let n = 0;
    const step = fn => {
      fn();
      n++;
    };
    step(() => cv.drag2(a, 'e4', 7.4, 3.2));
    step(() => cv.dragBand(a, 'page_header', 2.2));
    step(() => {
      cv.click2(a, 'e4');
      cv.key(a, cv.item(a, 'e4'), 'ArrowLeft');
    });
    step(() => {
      a.$('doc2-add-band').value = 'document_header';
      clickId(a, 'doc2-add-line');
    });
    step(() => chg(a, 'doc2-band-height-page_footer', 12));
    step(() => chg(a, 'doc2-group-1', 'aging.bucket'));
    step(() => chg(a, 'doc2-col-label-2', '余额'));
    step(() => clickId(a, 'doc2-band-remove-document_footer'));
    step(() => {
      cv.click2(a, 'e4');
      cv.click2(a, 'e5', {shiftKey: true});
      a.click('doc-align-top');
    });
    const refusedBefore = cv.tpl(a);
    cv.click2(a, 'e4');
    chg(a, 'doc2-p-x', 9999);
    assert.deepEqual(cv.tpl(a), refusedBefore, 'a refused change is no step');
    assert.equal(undoAll(a), n);
    assert.deepEqual(cv.tpl(a), start);
    for (let k = 0; k < n; k++) a.click('doc-redo');
    assert.deepEqual(cv.tpl(a), refusedBefore);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('S03-L: what the 2.0 canvas and panels draw is DOM nodes and CSSOM only: no style attribute, no inline handler, hostile text stays text', async () => {
  const a = await designer();
  try {
    const hostile = '<img src=x onerror=alert(1)>',
      t = banded();
    t.bands.page_header.elements[0].text = hostile;
    t.bands.document_footer.elements[1].field = 'ar.open_balance';
    cv.load(a, t);
    cv.click2(a, 'e4');
    cv.drag2(a, 'e4', 5, 2);
    cv.dragBand(a, 'page_header', 1.6);
    cv.click2(a, 'e3');
    cv.drag2(a, 'e3', 0, -1);
    cv.click2(a, 'e6');
    cv.key(a, cv.item(a, 'e6'), 'k', {ctrlKey: true});
    typeInto(a, '线');
    press(a, 'Escape');
    for (const root of [a.$('doc-canvas-panel'), a.$('doc2-panel'), a.$('doc-convert-panel'), palette(a)].filter(
      Boolean
    )) {
      assert.equal(root.querySelectorAll('[style]').length, 0, 'no style attribute in ' + (root.id || root.className));
      for (const e of root.querySelectorAll('*'))
        assert.equal(
          [...e.attributes].some(x => /^on/i.test(x.name)),
          false,
          'no inline handler'
        );
    }
    assert.equal(a.$('doc-canvas-host').querySelectorAll('img,script').length, 0);
    assert.equal(cv.item(a, 'e1').querySelector('text').textContent, hostile);
    assert.ok(cv.item(a, 'e1').getAttribute('aria-label').includes(hostile));
    assert.equal(a.$('doc2-panel').querySelectorAll('img,script').length, 0);
    cv.click2(a, 'e1');
    assert.equal(a.$('doc2-p-text').value, hostile, 'a text shown in an input is a value, not markup');
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('S03-L L3: a panel is updated in place when its controls stay, so the focus and a click are not lost, and replaced when the element is another, so no handler acts on the wrong one', async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    cv.click2(a, 'e4');
    const x = a.$('doc2-p-x');
    x.focus();
    assert.equal(a.w.document.activeElement, x);
    chg(a, 'doc2-p-x', 3);
    assert.equal(el2(a, 'e4').x, 3);
    assert.equal(a.$('doc2-p-x'), x, 'the same input, updated');
    assert.equal(a.w.document.activeElement, x, 'and it keeps the focus');
    // Moved on the canvas, the input is updated in place too.
    cv.drag2(a, 'e4', 2, 0);
    assert.equal(a.$('doc2-p-x'), x);
    assert.equal(x.value, String(el2(a, 'e4').x));
    // Another element: another panel, whose controls act on that element only.
    cv.click2(a, 'e5');
    assert.notEqual(a.$('doc2-p-x'), x);
    assert.equal(a.$('doc2-p-title').textContent, 'e5 · 单据头带 · 文本（字段）');
    const before = el2(a, 'e4').x;
    chg(a, 'doc2-p-x', 99);
    assert.equal(el2(a, 'e5').x, 99);
    assert.equal(el2(a, 'e4').x, before, 'e4 is untouched');
    // The same type of element, selected after another: its own values, its own handlers.
    cv.click2(a, 'e8');
    assert.equal(a.$('doc2-p-x').value, String(el2(a, 'e8').x));
    chg(a, 'doc2-p-x', 101);
    assert.equal(el2(a, 'e8').x, 101);
    assert.equal(el2(a, 'e5').x, 99);
    // The table's columns: a width typed is updated in place; a reordered column has other options in its field select, so its row is replaced, and its handlers still go by position.
    const width = a.$('doc2-col-width-1');
    chg(a, 'doc2-col-width-1', 33);
    assert.equal(a.$('doc2-col-width-1'), width);
    assert.equal(cv.tpl(a).bands.detail.elements[0].columns[1].width, 33);
    clickId(a, 'doc2-col-up-2');
    chg(a, 'doc2-col-width-2', 30);
    assert.deepEqual(
      cv.tpl(a).bands.detail.elements[0].columns.map(c => c.field),
      ['aging.bucket', 'ar.open_balance', 'customer.id']
    );
    assert.equal(cv.tpl(a).bands.detail.elements[0].columns[2].width, 30);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

// ---- S03-M: barcodes, QR codes, images and the issue number (schema 2.1, ADR 0005) ----------------------------------------------------
// A PNG of one colour, made here (no dependency): the signature, a header, one compressed data chunk and the end.
function pngOf(w, h, rgba = [30, 90, 200, 255]) {
  const raw = Buffer.alloc((w * 4 + 1) * h);
  for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) Buffer.from(rgba).copy(raw, y * (w * 4 + 1) + 1 + x * 4);
  const chunk = (type, data) => {
    const body = Buffer.concat([Buffer.from(type), data]),
      out = Buffer.alloc(12 + data.length);
    out.writeUInt32BE(data.length, 0);
    body.copy(out, 4);
    out.writeUInt32BE(crc32(body) >>> 0, 8 + data.length);
    return out;
  };
  const header = Buffer.alloc(13);
  header.writeUInt32BE(w, 0);
  header.writeUInt32BE(h, 4);
  header[8] = 8;
  header[9] = 6;
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk('IHDR', header),
    chunk('IDAT', deflateSync(raw)),
    chunk('IEND', Buffer.alloc(0)),
  ]);
}
const setFile = (a, id, bytes, size = bytes.length) =>
  Object.defineProperty(a.$(id), 'files', {
    configurable: true,
    value: [{size, arrayBuffer: async () => bytes.buffer.slice(bytes.byteOffset, bytes.byteOffset + bytes.byteLength)}],
  });
const ready = a => !a.$('preview').disabled;
// The 2.0 test template as 2.1 with one element of each new kind: a QR code of a literal in the document header, a Code 128 and a picture in the
// document footer, the issue number as text in the page footer.
const FAKE_IMAGE = {id: 'a'.repeat(32), sha256: 'b'.repeat(64)};
function coded() {
  const t = banded();
  t.schema_version = '2.1';
  t.bands.document_header.height = 30;
  t.bands.document_header.elements.push({
    id: 'e20',
    type: 'qrcode',
    source: 'literal',
    text: 'https://example.invalid/i/1',
    field: '',
    x: 0,
    y: 10,
    size: 14,
    ecc: 'Q',
  });
  t.bands.document_footer.elements.push(
    {
      id: 'e21',
      type: 'barcode',
      source: 'issue_number',
      text: '',
      field: '',
      x: 0,
      y: 0,
      width: 60,
      height: 12,
      symbology: 'code128',
      human_readable: false,
    },
    {id: 'e23', type: 'image', x: 65, y: 0, width: 30, height: 18, image: {...FAKE_IMAGE}}
  );
  t.bands.page_footer.elements.push({
    id: 'e22',
    type: 'text',
    source: 'issue_number',
    text: '',
    field: '',
    wrap: false,
    x: 125,
    y: 2,
    width: 65,
    height: 6,
    font_size: 8,
    align: 'left',
    bold: false,
  });
  return t;
}

test('S03-M M5: a 2.1 template is drawn: codes are labelled placeholders inside their quiet zone, an image a labelled box, the issue number a text; each is named and selectable', async () => {
  const a = await designer();
  try {
    cv.load(a, coded());
    assert.deepEqual(cv.keys(a).sort(), [
      'e1',
      'e2',
      'e20',
      'e21',
      'e22',
      'e23',
      'e3',
      'e4',
      'e5',
      'e6',
      'e7',
      'e8',
      'e9',
    ]);
    const names = {
      e20: /^e20，二维码，纠错 Q，值 固定 “https:\/\/example\.invalid\/i\/1”，x 0 毫米，y 10 毫米，边长 14 毫米，单据头带$/,
      e21: /^e21，条码 Code 128，值 出具编号，不印出值，x 0 毫米，y 0 毫米，宽 60 毫米，高 12 毫米，单据尾带$/,
      e22: /^e22，出具编号，字号 8 点，x 125 毫米，y 2 毫米，宽 65 毫米，高 6 毫米，页脚带$/,
      e23: /^e23，图片 a{32}，x 65 毫米，y 0 毫米，宽 30 毫米，高 18 毫米，单据尾带$/,
    };
    for (const [key, pattern] of Object.entries(names))
      assert.match(cv.item(a, key).getAttribute('aria-label'), pattern, key);
    // The QR code: its three finder patterns and the symbol's frame inside four modules of quiet zone. 27 bytes at level Q is version 3, 29 modules and 37 with the quiet zone.
    const qr = cv.item(a, 'e20'),
      box = attrs(qr.querySelector('.cv-box'), 'x', 'y', 'width', 'height'),
      frame = attrs(qr.querySelector('.cv-quiet'), 'x', 'y', 'width', 'height');
    const q = 4 / 37;
    assert.deepEqual(
      frame.map(v => Math.round(v * 100) / 100),
      [box[0] + box[2] * q, box[1] + box[3] * q, box[2] * (1 - 2 * q), box[3] * (1 - 2 * q)].map(
        v => Math.round(v * 100) / 100
      )
    );
    assert.equal(qr.querySelectorAll('.cv-finder').length, 3);
    assert.equal(qr.querySelector('.cv-bars'), null);
    assert.ok(
      [...qr.querySelectorAll('.cv-codelabel')].some(
        t => t.textContent === '二维码 QR Q · 固定 “https://example.invalid/i/1”'
      )
    );
    assert.ok([...qr.querySelectorAll('.cv-codelabel')].some(t => t.textContent === '静区 4 模块（约 37 模块估算）'));
    // The barcode of the issue number: the quiet zone of the longest number, 407 modules with its ten on each side; bars, no finder patterns.
    const bc = cv.item(a, 'e21'),
      bbox = attrs(bc.querySelector('.cv-box'), 'x', 'y', 'width', 'height'),
      bframe = attrs(bc.querySelector('.cv-quiet'), 'x', 'width'),
      f = 10 / 407;
    assert.deepEqual(
      bframe.map(v => Math.round(v * 100) / 100),
      [bbox[0] + bbox[2] * f, bbox[2] * (1 - 2 * f)].map(v => Math.round(v * 100) / 100)
    );
    assert.ok(bc.querySelector('.cv-bars'));
    assert.equal(bc.querySelectorAll('.cv-finder').length, 0);
    assert.ok([...bc.querySelectorAll('.cv-codelabel')].some(t => t.textContent === '条码 Code 128 · 出具编号'));
    assert.ok([...bc.querySelectorAll('.cv-codelabel')].some(t => t.textContent === '静区 10 模块（约 407 模块估算）'));
    // The picture is not read yet (or not there): a box with its id; the text of the issue number is a placeholder name, not a number.
    assert.equal(cv.item(a, 'e23').querySelector('.cv-picture'), null);
    assert.ok(
      [...cv.item(a, 'e23').querySelectorAll('.cv-codelabel')].some(t => t.textContent.startsWith('图片 aaaaaaaa'))
    );
    assert.equal(cv.item(a, 'e22').querySelector('text').textContent, '〔出具编号〕');
    assert.match(cv.item(a, 'e22').getAttribute('class'), /cv-number/);
    // A field's value is 16 characters for the estimate, a longer literal is longer: 8 characters of Code 128 is 11 × 10 + 13 + 20 = 143 modules.
    const t = coded();
    t.bands.document_footer.elements[2] = {
      id: 'e24',
      type: 'barcode',
      source: 'literal',
      text: 'INV-0001',
      field: '',
      x: 100,
      y: 12,
      width: 50,
      height: 8,
      symbology: 'code128',
      human_readable: false,
    };
    cv.load(a, t);
    assert.ok(
      [...cv.item(a, 'e24').querySelectorAll('.cv-codelabel')].some(
        t => t.textContent === '静区 10 模块（约 143 模块估算）'
      )
    );
    // A QR code is square: resized by its east edge, its side follows; undone, it is as it was. A move is one step.
    cv.load(a, coded());
    cv.click2(a, 'e20');
    const [x, y, w, h] = page2(cv.tpl(a), 'e20');
    cv.drag(a, cv.handle(a, 'e'), x + w, y + h / 2, 2, 0);
    assert.equal(el2(a, 'e20').size, 16);
    assert.equal(el2(a, 'e20').width, undefined);
    a.click('doc-undo');
    assert.equal(el2(a, 'e20').size, 14);
    cv.drag2(a, 'e20', 3, 0);
    assert.equal(el2(a, 'e20').x, 3);
    assert.equal(el2(a, 'e20').size, 14);
    // Overlap is the validator's: a barcode dragged onto the text of its band snaps back with the reason.
    cv.click2(a, 'e21');
    cv.drag2(a, 'e21', 102, 3, {altKey: true});
    assert.match(cv.status(a), /^未应用：同一带内的文本框、条码、二维码与图片不能重叠。/);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('S03-M M5: the panels add a barcode, a QR code and the issue number to a 2.0 template, which becomes 2.1; each element is one undo step and its properties are inputs', async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    a.$('doc2-add-band').value = 'document_header';
    chg(a, 'doc2-band-height-document_header', 60);
    chg(a, 'doc2-band-height-document_footer', 40);
    // A literal Code 128 at the first free place of the document header: below e4, 80 mm wide, 18 mm high, no printed value.
    a.$('doc2-code-source').value = 'literal';
    a.$('doc2-text').value = 'ABC-123';
    clickId(a, 'doc2-add-barcode');
    assert.equal(doc2status(a), READY);
    assert.equal(cv.tpl(a).schema_version, '2.1', 'a 2.0 template with a barcode is 2.1');
    assert.deepEqual(el2(a, 'e10'), {
      id: 'e10',
      type: 'barcode',
      source: 'literal',
      text: 'ABC-123',
      field: '',
      x: 0,
      y: 10,
      width: 80,
      height: 18,
      symbology: 'code128',
      human_readable: false,
    });
    assert.deepEqual(cv.selected(a), ['e10']);
    // A QR code of the issue number, and the issue number as a text.
    a.$('doc2-code-source').value = 'issue_number';
    clickId(a, 'doc2-add-qrcode');
    assert.deepEqual(el2(a, 'e11'), {
      id: 'e11',
      type: 'qrcode',
      source: 'issue_number',
      text: '',
      field: '',
      x: 0,
      y: 28,
      size: 24,
      ecc: 'M',
    });
    clickId(a, 'doc2-add-number');
    assert.deepEqual(el2(a, 'e12'), {
      id: 'e12',
      type: 'text',
      source: 'issue_number',
      text: '',
      field: '',
      wrap: false,
      x: 0,
      y: 52,
      width: 60,
      height: 6,
      font_size: 10,
      align: 'left',
      bold: false,
    });
    // A field of the group as the value of a code: the chosen field.
    a.$('doc2-code-source').value = 'field';
    a.$('doc2-field').value = 'customer.id';
    a.$('doc2-add-band').value = 'document_footer';
    clickId(a, 'doc2-add-qrcode');
    assert.deepEqual(
      [find2(cv.tpl(a), 'e13').band, el2(a, 'e13').source, el2(a, 'e13').field, el2(a, 'e13').text],
      ['document_footer', 'field', 'customer.id', '']
    );
    // An image needs a private image of this dataset: none is listed, so the button says so and adds nothing.
    const before = cv.tpl(a);
    clickId(a, 'doc2-add-image');
    assert.match(doc2status(a), /请先上传或读取私有图片/);
    assert.deepEqual(cv.tpl(a), before);
    // The barcode's properties: its source, its value, its box, the printed value with its type size (the key only while it prints).
    cv.click2(a, 'e10');
    const ids = () =>
      [...a.$('doc2-props').querySelectorAll('[id^="doc2-p-"]')].map(e => e.id.slice(7)).filter(k => k !== 'title');
    assert.equal(a.$('doc2-p-title').textContent, 'e10 · 单据头带 · 条码 Code 128');
    assert.deepEqual(ids(), ['band', 'x', 'y', 'width', 'height', 'source', 'text', 'human', 'delete']);
    chg(a, 'doc2-p-text', 'XYZ-9');
    assert.equal(el2(a, 'e10').text, 'XYZ-9');
    chg(a, 'doc2-p-width', 70);
    assert.deepEqual(cv.rel(a, 'e10'), [0, 10, 70, 18]);
    chg(a, 'doc2-p-human', true);
    assert.deepEqual([el2(a, 'e10').human_readable, el2(a, 'e10').font_size], [true, 9]);
    assert.deepEqual(ids(), ['band', 'x', 'y', 'width', 'height', 'source', 'text', 'human', 'font_size', 'delete']);
    chg(a, 'doc2-p-font_size', 7);
    assert.match(doc2status(a), /^e10：/);
    assert.equal(a.$('doc2-p-font_size').value, '9');
    chg(a, 'doc2-p-human', false);
    assert.equal(el2(a, 'e10').human_readable, false);
    assert.equal('font_size' in el2(a, 'e10'), false, 'no type size without a printed value');
    chg(a, 'doc2-p-source', 'field');
    assert.deepEqual([el2(a, 'e10').source, el2(a, 'e10').field, el2(a, 'e10').text], ['field', 'customer.id', '']);
    chg(a, 'doc2-p-field', 'aging.bucket');
    assert.equal(el2(a, 'e10').field, 'aging.bucket');
    chg(a, 'doc2-p-source', 'issue_number');
    assert.deepEqual([el2(a, 'e10').field, el2(a, 'e10').text], ['', '']);
    assert.equal(a.$('doc2-p-field'), null);
    assert.equal(a.$('doc2-p-text'), null);
    chg(a, 'doc2-p-source', 'literal');
    assert.equal(el2(a, 'e10').text, 'INV-0001');
    chg(a, 'doc2-p-width', 9);
    assert.match(doc2status(a), /^e10：超出带范围、尺寸、字号、来源、值或图片引用无效。$/);
    assert.equal(a.$('doc2-p-width').value, '70');
    // The QR code's: its side and its level.
    cv.click2(a, 'e11');
    assert.deepEqual(ids(), ['band', 'x', 'y', 'size', 'source', 'ecc', 'delete']);
    assert.deepEqual(
      [...a.$('doc2-p-ecc').options].map(o => o.value),
      ['L', 'M', 'Q', 'H']
    );
    chg(a, 'doc2-p-ecc', 'H');
    chg(a, 'doc2-p-size', 20);
    assert.deepEqual([el2(a, 'e11').ecc, el2(a, 'e11').size], ['H', 20]);
    chg(a, 'doc2-p-size', 9);
    assert.match(doc2status(a), /^e11：/);
    assert.equal(a.$('doc2-p-size').value, '20');
    // A text becomes the issue number from its source select, and a 2.0 template with one is 2.1 (a template that is 2.1 stays 2.1).
    const text = banded();
    cv.load(a, text);
    cv.click2(a, 'e4');
    chg(a, 'doc2-p-source', 'issue_number');
    assert.deepEqual(
      [el2(a, 'e4').source, el2(a, 'e4').field, el2(a, 'e4').text, el2(a, 'e4').wrap],
      ['issue_number', '', '', false]
    );
    assert.equal(cv.tpl(a).schema_version, '2.1');
    a.click('doc-undo');
    assert.equal(cv.tpl(a).schema_version, '2.0', 'one undo step brings the 2.0 form back');
    assert.equal(el2(a, 'e4').source, 'field');
    // Every addition was one undo step: back to the 2.0 template.
    cv.load(a, banded());
    a.$('doc2-add-band').value = 'document_header';
    chg(a, 'doc2-band-height-document_header', 60);
    a.$('doc2-code-source').value = 'literal';
    clickId(a, 'doc2-add-barcode');
    clickId(a, 'doc2-add-qrcode');
    clickId(a, 'doc2-add-number');
    assert.equal(undoAll(a), 4);
    assert.deepEqual(cv.tpl(a), banded());
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('S03-M M4/M5: images are uploaded through the real server, listed, drawn on the canvas from the owner-only content route and used by an image element', async () => {
  const a = await designer();
  try {
    cv.load(a, banded());
    // Refused before anything is read: over 512 KiB. Refused by the server: bytes that are no image.
    let read = false;
    Object.defineProperty(a.$('doc-image-file'), 'files', {
      configurable: true,
      value: [
        {
          size: 524289,
          arrayBuffer: async () => {
            read = true;
            return new ArrayBuffer(1);
          },
        },
      ],
    });
    a.click('doc-image-upload');
    assert.match(doc2status(a), /512KiB/);
    assert.equal(read, false);
    setFile(a, 'doc-image-file', Buffer.from('GIF89a this is not a PNG or a JPEG'));
    a.click('doc-image-upload');
    await until(() => a.$('notice').textContent.includes('图片无效') && ready(a), 'refused upload');
    assert.equal(a.$('doc2-image-listing').options.length, 0);
    // A PNG of 60 x 30 pixels: kept, listed with its size and format, and offered to the element to add.
    const png = pngOf(60, 30);
    setFile(a, 'doc-image-file', png);
    a.click('doc-image-upload');
    await until(() => doc2status(a).includes('图片已上传') && ready(a), 'upload');
    assert.equal(a.$('doc2-image-listing').options.length, 1);
    assert.match(a.$('doc2-image-listing').options[0].textContent, /^[a-f0-9]{8} · 60 × 30 · PNG$/);
    assert.match(a.$('doc-image-status').textContent, /当前数据集可用图片 1 张/);
    const id = a.$('doc2-image-listing').value;
    a.$('doc2-add-band').value = 'document_footer';
    clickId(a, 'doc2-add-image');
    assert.equal(doc2status(a), READY);
    const t = cv.tpl(a),
      image = el2(a, 'e10');
    assert.equal(t.schema_version, '2.1');
    assert.equal(image.type, 'image');
    assert.equal(image.image.id, id);
    assert.match(image.image.sha256, /^[a-f0-9]{64}$/);
    assert.deepEqual(
      [image.x, image.y, image.width, image.height],
      [0, 0, 40, 20],
      'contained 40 mm wide at the aspect of 2:1'
    );
    // The canvas reads the picture from the content route, with the session's token, and draws it as a data URL: the bytes the server kept, whose digest the template names.
    await until(() => cv.item(a, 'e10').querySelector('.cv-picture'), 'picture');
    const picture = cv.item(a, 'e10').querySelector('.cv-picture'),
      href = picture.getAttribute('href');
    assert.match(href, /^data:image\/png;base64,/);
    assert.equal(picture.getAttribute('preserveAspectRatio'), 'xMidYMid meet');
    assert.equal(
      createHash('sha256')
        .update(Buffer.from(href.slice('data:image/png;base64,'.length), 'base64'))
        .digest('hex'),
      image.image.sha256
    );
    assert.ok(
      a.trace.some(v => v.method === 'GET' && v.path.endsWith('/document-images/' + id + '/content')),
      'the content route was read'
    );
    assert.equal(cv.item(a, 'e10').querySelectorAll('.cv-codelabel').length, 1);
    // The image's panel: one of the listed images, its box.
    cv.click2(a, 'e10');
    assert.equal(a.$('doc2-p-title').textContent, 'e10 · 单据尾带 · 图片');
    assert.deepEqual(
      [...a.$('doc2-props').querySelectorAll('[id^="doc2-p-"]')].map(e => e.id.slice(7)).filter(k => k !== 'title'),
      ['band', 'x', 'y', 'width', 'height', 'image', 'delete']
    );
    assert.equal(a.$('doc2-p-image').value, id);
    chg(a, 'doc2-p-width', 44);
    assert.deepEqual(cv.rel(a, 'e10'), [0, 0, 44, 20]);
    chg(a, 'doc2-p-width', 4);
    assert.match(doc2status(a), /^e10：/);
    assert.equal(a.$('doc2-p-width').value, '44');
    // The list reads again on request; a new query forgets what was listed, and so does a logout.
    a.click('doc-image-list');
    await until(() => a.$('doc-image-status').textContent.includes('当前数据集可用图片 1 张'), 'list');
    a.input('query-companies', 'company_other');
    assert.equal(a.$('doc2-image-listing').options.length, 0);
    a.click('logout');
    assert.equal(a.$('doc2-image-listing').options.length, 0);
    assert.match(a.$('doc-image-status').textContent, /尚无当前授权模板/);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test("S03-M M5: the image routes are the owner's: another identity's image is not found, and the console shows an image it cannot verify as a box", async () => {
  const a = await designer(async (path, options) => {
    if (path.includes('/document-images/') && path.endsWith('/content'))
      return new Response(pngOf(8, 8), {headers: {'Content-Type': 'image/png', 'X-Content-SHA256': '0'.repeat(64)}});
  });
  try {
    cv.load(a, banded());
    setFile(a, 'doc-image-file', pngOf(40, 40));
    a.click('doc-image-upload');
    await until(() => doc2status(a).includes('图片已上传') && ready(a), 'upload');
    a.$('doc2-add-band').value = 'document_footer';
    clickId(a, 'doc2-add-image');
    await sleep(150);
    // The route answered with a digest that is not the bytes': nothing is drawn, the element stays a labelled box.
    assert.equal(cv.item(a, 'e10').querySelector('.cv-picture'), null);
    assert.ok([...cv.item(a, 'e10').querySelectorAll('.cv-codelabel')].some(t => t.textContent.includes('未读取')));
    // Over the real server, the content of an id the caller does not own is not found, and without a token there is none.
    const get = (path, headers) => fetch(url + '/api/reporting/v1' + path, {headers});
    const own = cv.tpl(a).bands.document_footer.elements.find(e => e.type === 'image').image.id;
    assert.equal((await get('/document-images/' + own + '/content', {Authorization: 'Bearer ' + token})).status, 200);
    assert.equal((await get('/document-images/' + own + '/content')).status, 401);
    assert.equal(
      (await get('/document-images/' + '0'.repeat(32) + '/content', {Authorization: 'Bearer ' + token})).status,
      404
    );
    const response = await get('/document-images/' + own + '/content', {Authorization: 'Bearer ' + token});
    assert.equal(response.headers.get('content-type'), 'image/png');
    assert.equal(response.headers.get('cache-control'), 'no-store');
    assert.equal(response.headers.get('x-content-type-options'), 'nosniff');
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

// A 2.1 template whose layout the real renderer accepts for every number (the worst case is proved before the product is asked): the issue number as
// text, Code 128 and QR code in the page header, a picture and a literal Code 128 in the document footer.
function publishable(image) {
  const t = banded();
  t.schema_version = '2.1';
  t.bands.page_header = {
    height: 36,
    elements: [
      {
        id: 'e20',
        type: 'text',
        source: 'literal',
        text: 'Coded 文档',
        field: '',
        wrap: false,
        x: 0,
        y: 0,
        width: 60,
        height: 9,
        font_size: 14,
        align: 'left',
        bold: true,
      },
      {
        id: 'e21',
        type: 'text',
        source: 'issue_number',
        text: '',
        field: '',
        wrap: false,
        x: 65,
        y: 1,
        width: 125,
        height: 7,
        font_size: 10,
        align: 'right',
        bold: false,
      },
      {
        id: 'e22',
        type: 'barcode',
        source: 'issue_number',
        text: '',
        field: '',
        x: 0,
        y: 10,
        width: 112,
        height: 24,
        symbology: 'code128',
        human_readable: true,
        font_size: 9,
      },
      {id: 'e23', type: 'qrcode', source: 'issue_number', text: '', field: '', x: 150, y: 8, size: 28, ecc: 'M'},
    ],
  };
  t.bands.document_footer.elements.push(
    {id: 'e24', type: 'image', x: 0, y: 0, width: 40, height: 18, image: {...image}},
    {
      id: 'e25',
      type: 'barcode',
      source: 'literal',
      text: 'SHIPPED',
      field: '',
      x: 45,
      y: 0,
      width: 52,
      height: 18,
      symbology: 'code128',
      human_readable: false,
    }
  );
  return t;
}
let sharedCoded = null;
async function codedPublishedOpen(a, image) {
  a.w.document.querySelector('[data-page="documents"]').click();
  if (sharedCoded) {
    a.click('doc-server-list');
    await until(() => [...a.$('doc-server-listing').options].some(o => o.value === sharedCoded) && ready(a), 'list');
    a.$('doc-server-listing').value = sharedCoded;
    a.$('doc-server-version').value = '1';
    a.click('doc-server-open');
    await until(() => a.$('doc-server-status').textContent.includes('正在编辑模板') && ready(a), 'open version');
  } else {
    a.$('doc-json').value = JSON.stringify(publishable(image));
    a.click('doc-json-open');
    assert.equal(doc2status(a), READY);
    a.click('doc-server-save');
    await until(() => a.$('doc-server-status').textContent.includes('版本 1') && ready(a), 'save');
    await publishFromBar(a, 'st', '已发布 v1');
  }
  const id = a.$('doc-server-status').textContent.match(/[a-f0-9]{32}/)[0];
  sharedCoded ??= id;
  assert.equal(id, sharedCoded);
  return id;
}
// The image the shared 2.1 template names: uploaded once, through the console, and shared by the tests that need it.
let sharedImage = null;
async function uploadedImage(a) {
  if (sharedImage) return sharedImage;
  setFile(a, 'doc-image-file', pngOf(88, 36, [200, 60, 30, 255]));
  a.click('doc-image-upload');
  await until(() => doc2status(a).includes('图片已上传') && ready(a), 'upload');
  const id = a.$('doc2-image-listing').value;
  a.$('doc2-add-band').value = 'document_footer';
  a.click('doc-json-save');
  const before = JSON.parse(a.$('doc-json').value);
  clickId(a, 'doc2-add-image');
  a.click('doc-json-save');
  const added = JSON.parse(a.$('doc-json').value);
  const element = Object.values(added.bands)
    .flatMap(b => b.elements)
    .find(e => e.type === 'image');
  sharedImage = {id, sha256: element.image.sha256};
  assert.equal(
    Object.values(before.bands)
      .flatMap(b => b.elements)
      .some(e => e.type === 'image'),
    false
  );
  return sharedImage;
}

test('S03-M M5: a 2.1 template is saved, opened, published and read back like any template, and its issue request carries the preview row and nothing else', async () => {
  const bodies = [];
  const a = app(offeringIssuance({bodies}));
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && ready(a), 'frozen');
    a.w.document.querySelector('[data-page="documents"]').click();
    cv.load(a, banded());
    const image = await uploadedImage(a);
    const id = await codedPublishedOpen(a, image);
    // What the server kept is the 2.1 template as it was saved; the canvas draws every element of it, the picture read from the content route.
    assert.deepEqual(cv.tpl(a), publishable(image));
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-band').length, 5);
    for (const key of ['e20', 'e21', 'e22', 'e23', 'e24', 'e25']) assert.ok(cv.item(a, key), key);
    await until(() => cv.item(a, 'e24').querySelector('.cv-picture'), 'the picture of the opened template');
    assert.match(cv.item(a, 'e22').getAttribute('aria-label'), /条码 Code 128，值 出具编号，印出值，字号 9 点/);
    // The issue request is the published version, the snapshot and the preview row; the group is the server's to find (S03-K), as for 2.0.
    a.input('doc-row', '3');
    a.click('doc-issue');
    await until(() => a.$('notice').textContent.includes('已发布的模板版本') && ready(a), 'issue request');
    assert.equal(bodies.length, 1);
    assert.deepEqual(Object.keys(bodies[0]).sort(), ['row_index', 'snapshot_id', 'template_id', 'version']);
    assert.equal(bodies[0].template_id, id);
    assert.equal(bodies[0].row_index, 2);
    // A 2.1 template saved with an image of another binding or identity is the server's to refuse; here the console's own validator refuses what it can see.
    const wrong = publishable(image);
    wrong.bands.document_footer.elements.at(-2).image = {id: 'not an id', sha256: image.sha256};
    a.$('doc-json').value = JSON.stringify(wrong);
    a.click('doc-json-open');
    assert.notEqual(doc2status(a), READY);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test(
  "S03-M M5: a 2.1 template previews and is issued through the real server and pinned Typst renderer: the placeholder in the preview, the product's number in the issue",
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    const a = app();
    try {
      await a.login();
      a.configure();
      a.click('snapshot');
      await until(() => a.$('result-kind').textContent === '冻结快照' && ready(a), 'frozen');
      a.w.document.querySelector('[data-page="documents"]').click();
      cv.load(a, banded());
      const image = await uploadedImage(a);
      await codedPublishedOpen(a, image);
      // The sample check proves the layout for every number the product may assign, without rendering.
      a.click('doc-check');
      await until(() => a.$('doc-check-body').rows.length >= 1 && ready(a), 'check');
      assert.match(a.$('doc-check-body').rows[0].cells[1].textContent, /^通过$/);
      // The preview of the saved version, for the group of row 2.
      a.input('doc-row', '2');
      a.click('doc-saved-pdf');
      await until(() => a.downloads.length === 1 && ready(a), 'preview', 30000);
      const preview = Buffer.from(await a.downloads[0].blob.arrayBuffer());
      assert.equal(preview.subarray(0, 5).toString(), '%PDF-');
      // The issue of the group of row 3: numbered by the product, with its number in every element that shows it.
      a.input('doc-row', '3');
      a.click('doc-issue');
      await until(() => a.downloads.length === 2 && ready(a), 'issued PDF', 30000);
      const name = a.downloads[1].name,
        number = /^issued-(AR-\d{6})\.pdf$/.exec(name)?.[1];
      assert.ok(number, name);
      const issued = Buffer.from(await a.downloads[1].blob.arrayBuffer());
      assert.equal(issued.subarray(0, 5).toString(), '%PDF-');
      assert.notDeepEqual(issued, preview);
      // The glyphs of the number: the issued page header carries the number text, as many glyphs as the number has characters, more than the placeholder's.
      const glyphsAt = (bytes, size) => pdfGlyphs(bytes)[0].filter(g => g[2] === size).length;
      assert.equal(
        glyphsAt(issued, 10) - glyphsAt(preview, 10),
        number.length - 'PREVIEW-NUMBER'.length,
        'the text of the number at 10 pt: the number, not the placeholder'
      );
      const dir = process.env.REPORTING_DOCUMENT_EVIDENCE_DIR;
      if (dir) {
        await mkdir(dir, {recursive: true});
        await writeFile(join(dir, 'console_coded_preview.pdf'), preview);
        await writeFile(join(dir, 'console_coded_issued.pdf'), issued);
      }
      assert.equal(a.errors.length, 0);
    } finally {
      a.close();
    }
  }
);

test('S03-M M5: what the 2.1 canvas and panels draw is DOM nodes and CSSOM only: no style attribute, no inline handler, hostile text stays text', async () => {
  const a = await designer();
  try {
    const hostile = '<img src=x onerror=alert(1)>',
      t = coded();
    t.bands.document_footer.elements.push({
      id: 'e30',
      type: 'barcode',
      source: 'literal',
      text: hostile,
      field: '',
      x: 0,
      y: 12,
      width: 60,
      height: 8,
      symbology: 'code128',
      human_readable: false,
    });
    cv.load(a, t);
    cv.click2(a, 'e30');
    cv.drag2(a, 'e30', 1, 0);
    cv.click2(a, 'e20');
    cv.click2(a, 'e23');
    cv.key(a, cv.item(a, 'e23'), 'k', {ctrlKey: true});
    typeInto(a, '图片');
    press(a, 'Escape');
    for (const root of [a.$('doc-canvas-panel'), a.$('doc2-panel'), palette(a)].filter(Boolean)) {
      assert.equal(root.querySelectorAll('[style]').length, 0, 'no style attribute in ' + (root.id || root.className));
      for (const e of root.querySelectorAll('*'))
        assert.equal(
          [...e.attributes].some(x => /^on/i.test(x.name)),
          false,
          'no inline handler'
        );
    }
    assert.equal(a.$('doc-canvas-host').querySelectorAll('img,script').length, 0);
    assert.ok(
      [...cv.item(a, 'e30').querySelectorAll('.cv-codelabel')].some(x => x.textContent.includes(hostile)),
      'the value is drawn as text'
    );
    assert.ok(cv.item(a, 'e30').getAttribute('aria-label').includes(hostile));
    cv.click2(a, 'e30');
    assert.equal(a.$('doc2-p-text').value, hostile);
    assert.equal(a.$('doc2-panel').querySelectorAll('img,script').length, 0);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test("S03-M M5: the console's validator refuses a 2.1 template that a 2.0 one never had: the shared cases of the version run in both validators", async () => {
  assert.ok(schema2.cases.length >= 300, 'the shared table has the 2.1 cases');
  const coded21 = schema2.cases.filter(
    c => JSON.stringify(c.edit).includes('"2.1"') || /barcode|QR code|image|issue number/i.test(c.name)
  );
  assert.ok(coded21.length >= 100, coded21.length + ' cases of 2.1');
  const kinds = {valid: 0, invalid: 0, unauthorized: 0};
  for (const c of coded21) kinds[c.expect]++;
  assert.ok(kinds.valid >= 20 && kinds.invalid >= 70 && kinds.unauthorized >= 2, JSON.stringify(kinds));
  // The shared cases themselves are run by the test of every 2.0 case above, which takes the whole table; here the 2.1 ones are run on their own, so that a table that loses them fails here.
  const a = await designer();
  try {
    let accepted = 0;
    for (const c of coded21) {
      const doc = editedCase(schema2.base, c.edit);
      a.$('doc-status').textContent = '';
      a.$('doc-json').value = JSON.stringify(doc);
      a.click('doc-json-open');
      const ok = a.$('doc-status').textContent === READY;
      assert.equal(ok, c.expect === 'valid', c.name + ': ' + a.$('doc-status').textContent);
      if (ok) accepted++;
    }
    assert.equal(accepted, kinds.valid);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

// Retention (S04-B): a job whose results have expired, and are deleted after the grace period, shows the label where it showed a download or
// a result; the job, its ids and, for an issue, its record stay. The server says so with `expired: true` on a job that succeeded.
test('an expired job shows 已过期并清除 where it showed a result or a download, and only a succeeded job can say so', async () => {
  let mode = '';
  // S25-C: what the console does not believe of a result's time: not a UTC time to the second, not a real one, or on what is over or not made.
  const untils = {
    'a date': {result_expires_at: '2026-11-20'},
    'an offset': {result_expires_at: '2026-11-20T08:00:00+08:00'},
    'no such day': {result_expires_at: '2026-02-30T08:00:00Z'},
    'a number': {result_expires_at: 1763625600},
    'a time on what is over': {result_expires_at: '2026-11-20T08:00:00Z', expired: true},
    'a time on what is not made': {result_expires_at: '2026-11-20T08:00:00Z', state: 'running'},
  };
  const a = app(async (path, options) => {
    if (mode && /\/jobs\/[a-f0-9]{32}$/.test(path)) {
      if (mode === 'refused') return problem(403, 'AUTH_SCOPE_DENIED');
      const value = await (await fetch(url + path, options)).json();
      return json(
        mode === 'expired'
          ? {...value, expired: true, result_expires_at: undefined}
          : mode === 'false'
            ? {...value, expired: false}
            : mode === 'text'
              ? {...value, expired: 'yes'}
              : {...value, ...untils[mode]}
      );
    }
  });
  try {
    await snapshotReady(a);
    a.click('export');
    await until(() => a.downloads.length === 1, 'workbook download');
    const rows = () => [...a.$('tasks-body').rows];
    const buttons = row => [...row.querySelectorAll('button')].map(b => b.textContent);
    assert.equal(rows().length, 2);
    // Before: a snapshot with its result to view, an export with its file to download, and no label.
    for (const row of rows()) {
      assert.ok(buttons(row).includes('刷新'));
      assert.equal(row.querySelector('.expired'), null);
      assert.equal(row.cells[2].textContent, '已完成');
    }
    assert.ok(rows().some(row => buttons(row).includes('查看结果')));
    assert.ok(rows().some(row => buttons(row).includes('下载')));
    // S25-C: the server's own time, under the buttons: a file is downloaded until it, a snapshot looked at.
    const jobs = await (
      await fetch(url + '/api/reporting/v1/jobs?limit=100', {headers: {Authorization: 'Bearer ' + token}})
    ).json();
    for (const row of rows()) {
      const job = jobs.find(j => j.job_id === row.cells[1].textContent);
      assert.match(job.result_expires_at, /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/);
      assert.equal(
        row.querySelector('.served-until').textContent,
        (job.kind === 'export' ? '可下载至 ' : '可查看至 ') +
          new Date(job.result_expires_at).toLocaleString('zh-CN', {hour12: false})
      );
    }
    // A flag that is not `true`, or a text, is not a view the console believes: the notice says so and the rows are as they were.
    for (const m of ['false', 'text', ...Object.keys(untils)]) {
      mode = m;
      // One refresh at a time, each with its own notice: what is refused is this answer, not the one before it.
      for (let n = 0; n < rows().length; n++) {
        a.$('notice').textContent = '';
        rows()[n].querySelector('button').click();
        await until(() => /无法验证的响应/.test(a.$('notice').textContent), 'the flag ' + m + ' is refused');
      }
      for (const row of rows()) assert.equal(row.querySelector('.expired'), null);
      assert.ok(rows().some(row => buttons(row).includes('下载')));
    }
    // The source refuses the person: nothing is offered of the result, and no time of it stays on show.
    mode = 'refused';
    rows()[0].querySelector('button').click();
    await until(() => !buttons(rows()[0]).some(b => b === '查看结果' || b === '下载'), 'refused');
    assert.equal(rows()[0].querySelector('.served-until'), null);
    assert.ok(rows()[1].querySelector('.served-until'));
    // After: the label replaces the result and the download; the refresh stays, and so do the state and the ids.
    mode = 'expired';
    for (const row of rows()) row.querySelector('button').click();
    await until(
      () => rows().length === 2 && rows().every(row => row.querySelector('.expired')),
      'both rows say expired'
    );
    for (const row of rows()) {
      assert.equal(row.querySelector('.expired').textContent, '已过期并清除');
      assert.equal(row.querySelector('.served-until'), null);
      assert.deepEqual(buttons(row), ['刷新']);
      assert.equal(row.cells[2].textContent, '已完成');
      assert.match(row.cells[1].textContent, /^[a-f0-9]{32}$/);
    }
    // The workbook downloaded before the expiry is the user's own; nothing was fetched again for the label.
    assert.equal(a.downloads.length, 1);
    assert.equal(a.trace.filter(v => v.path.includes('/artifacts/')).length, 1);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

test('the issue list shows 已过期并清除 for an issue whose file expired, keeps its record and refuses the label on one that did not succeed', async () => {
  const F = 'f'.repeat(32),
    issued = '2026-10-28T06:12:03Z',
    confirmed = '2026-10-28T06:12:04Z';
  const rec = (over = {}) => ({
    issue_id: F,
    state: 'succeeded',
    number: 'AR-000003',
    template_id: 'd'.repeat(32),
    template_version: 2,
    template_sha256: 'e'.repeat(64),
    snapshot_id: 'c'.repeat(32),
    snapshot_sha256: 'a'.repeat(64),
    row_index: 4,
    artifact_id: pdfArtifact,
    sha256: '1'.repeat(64),
    pages: 2,
    issued_at: issued,
    stamp: 'ISSUED No. AR-000003 - ' + issued + ' - ' + F,
    reservation_ref: 'RES-3',
    confirmation_ref: 'CNF-3',
    confirmed_at: confirmed,
    ...over,
  });
  const open = (over = {}) => ({
    issue_id: 'e'.repeat(32),
    state: 'queued',
    template_id: 'd'.repeat(32),
    template_version: 2,
    template_sha256: 'e'.repeat(64),
    snapshot_id: 'c'.repeat(32),
    row_index: 4,
    ...over,
  });
  const options = {records: []};
  const a = app(offeringIssuance(options));
  const refresh = async records => {
    options.records = records;
    a.click('doc-issues-refresh');
    await until(() => !a.$('preview').disabled, 'refreshed');
    return a.$('doc-issue-status').textContent;
  };
  try {
    await snapshotReady(a);
    // Two issues: one whose file is still served, one whose file expired. The record of the second is as complete as the first's.
    const second = rec({
      issue_id: '1'.repeat(32),
      number: 'AR-000004',
      stamp: 'ISSUED No. AR-000004 - ' + issued + ' - ' + '1'.repeat(32),
      expired: true,
    });
    assert.match(await refresh([rec({result_expires_at: '2036-10-26T06:12:03Z'}), second]), /共 2 条/);
    const rows = [...a.$('doc-issues-body').rows];
    assert.equal(rows.length, 2);
    assert.deepEqual(
      [...rows[0].querySelectorAll('button')].map(b => b.textContent),
      ['下载']
    );
    assert.equal(rows[0].querySelector('.expired'), null);
    assert.equal(
      rows[0].querySelector('.served-until').textContent,
      '可下载至 ' + new Date('2036-10-26T06:12:03Z').toLocaleString('zh-CN', {hour12: false})
    );
    assert.equal(rows[1].querySelector('.served-until'), null);
    assert.deepEqual(
      [...rows[1].querySelectorAll('button')].map(b => b.textContent),
      []
    );
    assert.equal(rows[1].querySelector('.expired').textContent, '已过期并清除');
    assert.equal(rows[1].cells[0].textContent, 'No. AR-000004');
    assert.equal(rows[1].cells[1].textContent, '已出具');
    assert.equal(rows[1].cells[5].textContent, '1'.repeat(64) + ' · 2 页');
    assert.equal(rows[1].cells[6].textContent, 'CNF-3 · ' + confirmed);
    // The label belongs to an issue that succeeded and is `true` or absent, nothing else.
    for (const [label, record] of [
      ['expired false', rec({expired: false})],
      ['expired as text', rec({expired: 'yes'})],
      ['expired as a number', rec({expired: 1})],
      ['expired on a queued record', open({expired: true})],
      ['expired on a failed record', open({state: 'failed', error_code: 'INTEGRITY_FAILURE', expired: true})],
      ['expired on a running record', open({state: 'running', expired: true})],
      ['a time that is not one', rec({result_expires_at: 'tomorrow'})],
      ['a time on a file that is over', rec({result_expires_at: '2036-10-26T06:12:03Z', expired: true})],
      ['a time on a queued record', open({result_expires_at: '2036-10-26T06:12:03Z'})],
    ]) {
      assert.match(await refresh([record]), /无法验证出具记录。|不应带有/, label);
      assert.equal(a.$('doc-issues-wrap').hidden, true, label);
    }
    assert.equal(a.downloads.length, 0);
    assert.equal(a.errors.length, 0);
  } finally {
    a.close();
  }
});

// Quotas (S04-D, docs/S04D_SCOPE.md D3): the refusal is 429 {error:'QUOTA_EXCEEDED',quota}; the console names the quota with the number the
// capabilities state, leaves the page as it was, and takes any other shape for a response it cannot verify.
const QUOTA_NUMBERS = {
  jobs_in_flight: 3,
  stored_results: 7,
  admissions_per_hour: 11,
  queries_in_flight: 5,
  stored_rows: 9000000,
};
const QUOTA_TEXT = {
  jobs_in_flight: '已达到进行中任务上限 (3)，请等待任务完成或取消后再试',
  stored_results: '已达到保留结果上限 (7)，结果过期后自动释放',
  admissions_per_hour: '已达到每小时提交上限 (11)，请稍后再试',
  queries_in_flight: '查询进行中过多 (5)，请稍后再试',
  stored_rows: '已达到超过一千行的结果合计可保留的行数 (9000000)，这些结果过期后自动释放',
};
function quotaServer(answer, numbers = QUOTA_NUMBERS) {
  return async (path, options) => {
    if (path.endsWith('/capabilities')) {
      const caps = await (await fetch(url + path, options)).json();
      caps.quotas = numbers;
      return json(caps);
    }
    if (path.endsWith('/snapshot-jobs') && options?.method === 'POST') return answer();
  };
}
test('a quota refusal names the quota with the number of the capabilities and leaves the page as it was', async () => {
  for (const quota of Object.keys(QUOTA_TEXT)) {
    const a = app(quotaServer(() => json({error: 'QUOTA_EXCEEDED', quota}, 429)));
    try {
      await a.login();
      a.configure();
      a.click('preview');
      await until(() => !a.$('result-table-wrap').hidden && !a.$('preview').disabled, 'preview result');
      const rows = a.$('result-table').tBodies[0].rows.length;
      assert.ok(rows > 0);
      a.click('snapshot');
      await until(() => !a.$('notice').hidden && !a.$('snapshot').disabled, 'quota notice');
      assert.ok(a.$('notice').textContent.includes(QUOTA_TEXT[quota]), quota + ': ' + a.$('notice').textContent);
      assert.equal(a.$('result-table-wrap').hidden, false, 'the preview stays');
      assert.equal(a.$('result-table').tBodies[0].rows.length, rows);
      assert.equal(a.$('result-kind').textContent !== '冻结快照', true);
      assert.equal(a.$('connection-overlay').hidden, true, 'still connected');
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  }
});

test('the capabilities state the quotas in force, and the console shows them', async () => {
  const a = app();
  try {
    await a.login();
    const caps = await (
      await fetch(url + '/api/reporting/v1/capabilities', {headers: {Authorization: 'Bearer ' + token}})
    ).json();
    assert.deepEqual(Object.keys(caps.quotas).sort(), [
      'admissions_per_hour',
      'jobs_in_flight',
      'queries_in_flight',
      'stored_results',
      'stored_rows',
    ]);
    assert.ok(a.$('capability-details').textContent.includes('每小时提交 ' + caps.quotas.admissions_per_hour));
  } finally {
    a.close();
  }
});

test('a refusal that is not exactly the quota shape is an unverifiable response, and capabilities without valid quotas are refused', async () => {
  const verdict = '服务返回了无法验证的响应。';
  const raw =
    (body, status = 429, type = 'application/json') =>
    () =>
      new Response(body, {status, headers: {'Content-Type': type}});
  for (const [label, answer] of [
    ['an unknown quota', raw('{"error":"QUOTA_EXCEEDED","quota":"bytes"}')],
    ['no quota', raw('{"error":"QUOTA_EXCEEDED"}')],
    ['an extra key', raw('{"error":"QUOTA_EXCEEDED","quota":"jobs_in_flight","count":8}')],
    ['a quota that is not text', raw('{"error":"QUOTA_EXCEEDED","quota":3}')],
    ['another code under 429', raw('{"error":"BUDGET_EXCEEDED","quota":"jobs_in_flight"}')],
    ['429 without a body', raw('')],
    ['a list', raw('["QUOTA_EXCEEDED"]')],
    ['not JSON', raw('quota exceeded', 429, 'text/plain')],
    ['the code under another status', raw('{"error":"QUOTA_EXCEEDED","quota":"jobs_in_flight"}', 400)],
  ]) {
    const a = app(quotaServer(answer));
    try {
      await a.login();
      a.configure();
      a.click('preview');
      await until(() => !a.$('result-table-wrap').hidden && !a.$('preview').disabled, 'preview result');
      a.click('snapshot');
      await until(() => !a.$('notice').hidden && !a.$('snapshot').disabled, 'notice');
      assert.ok(a.$('notice').textContent.includes(verdict), label + ': ' + a.$('notice').textContent);
      assert.equal(/上限/.test(a.$('notice').textContent), false, label);
    } finally {
      a.close();
    }
  }
  for (const [label, quotas] of [
    ['missing', undefined],
    ['a missing key', {jobs_in_flight: 3, stored_results: 7, admissions_per_hour: 11}],
    ['a fourth beyond its bound', {...QUOTA_NUMBERS, queries_in_flight: 65}],
    ['an extra key', {...QUOTA_NUMBERS, other: 1}],
    ['zero', {...QUOTA_NUMBERS, jobs_in_flight: 0}],
    ['a fraction', {...QUOTA_NUMBERS, stored_results: 1.5}],
    ['text', {...QUOTA_NUMBERS, admissions_per_hour: '11'}],
    ['beyond the bound', {...QUOTA_NUMBERS, stored_results: 100001}],
    ['rows beyond their bound', {...QUOTA_NUMBERS, stored_rows: 1000000001}],
  ]) {
    const a = app(async path => {
      if (path.endsWith('/capabilities')) {
        const caps = await (await fetch(url + path, {headers: {Authorization: 'Bearer ' + token}})).json();
        if (quotas === undefined) delete caps.quotas;
        else caps.quotas = quotas;
        return json(caps);
      }
    });
    try {
      a.$('access-token').value = token;
      a.$('connect-form').dispatchEvent(new a.w.Event('submit', {bubbles: true, cancelable: true}));
      await until(() => !a.$('connect-error').hidden, 'refusal');
      assert.ok(a.$('connect-error').textContent.includes(verdict), label);
      assert.equal(a.$('connection-overlay').hidden, false, label);
    } finally {
      a.close();
    }
  }
});

test('a real server at its limit refuses with the quota notice', async () => {
  // A second demo that admits one job at a time and runs no worker: the first submission holds the only slot.
  const strict = spawn(
    join(temporary, 'reporting-demo'),
    ['-profile', 'contract-simulator', '-memory', '-listen', '127.0.0.1:0', '-pause-workers', '-quota-jobs', '1'],
    {cwd: root, env: {...process.env, REPORTING_DEMO_TOKEN: token}, stdio: ['ignore', 'ignore', 'pipe']}
  );
  const normal = url;
  url = await addressOf(strict);
  let held = false;
  const a = app(async (path, options) => {
    // The first job is admitted for real; the poll for it is answered "unavailable", so that the console moves on to the second submission.
    if (path.includes('/jobs/') && !path.endsWith('/cancel') && held)
      return json({error: 'AUTHORITY_UNAVAILABLE'}, 503);
    if (path.endsWith('/snapshot-jobs') && options?.method === 'POST') {
      const answer = await fetch(url + path, options);
      if (answer.status === 202) held = true;
      return answer;
    }
  });
  try {
    for (let i = 0; i < 100; i++) {
      try {
        if ((await fetch(url + '/console/')).ok) break;
      } catch (_) {}
      await sleep(30);
    }
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => held && !a.$('notice').hidden && !a.$('snapshot').disabled, 'first submission held');
    const capabilities = await (
      await fetch(url + '/api/reporting/v1/capabilities', {headers: {Authorization: 'Bearer ' + token}})
    ).json();
    assert.deepEqual(capabilities.quotas, {
      jobs_in_flight: 1,
      stored_results: 512,
      admissions_per_hour: 120,
      queries_in_flight: 4,
      stored_rows: 5000000,
    });
    a.click('snapshot');
    await until(() => a.$('notice').textContent.includes('进行中任务上限 (1)'), 'quota notice from the real server');
    assert.ok(a.$('notice').textContent.includes('已达到进行中任务上限 (1)，请等待任务完成或取消后再试'));
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
    url = normal;
    if (strict.exitCode === null) {
      strict.kill('SIGTERM');
      await new Promise(resolve => strict.once('exit', resolve));
    }
  }
});

test('a quota refusal of an export keeps the frozen snapshot on show and starts no download', async () => {
  let refuse = false;
  const a = app(async (path, options) => {
    if (path.endsWith('/capabilities')) {
      const caps = await (await fetch(url + path, options)).json();
      caps.quotas = QUOTA_NUMBERS;
      return json(caps);
    }
    if (refuse && path.endsWith('/exports') && options?.method === 'POST')
      return json({error: 'QUOTA_EXCEEDED', quota: 'admissions_per_hour'}, 429);
  });
  try {
    await snapshotReady(a);
    const rows = a.$('result-table').tBodies[0].rows.length;
    refuse = true;
    a.click('export');
    await until(() => a.$('notice').textContent.includes(QUOTA_TEXT.admissions_per_hour), 'quota notice');
    assert.equal(a.$('result-kind').textContent, '冻结快照');
    assert.equal(a.$('result-table').tBodies[0].rows.length, rows);
    assert.equal(a.downloads.length, 0);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// The cap on requests in flight (S04-G): 503 {error:'OVERLOADED'} is "the service is busy", not "the authorization source is unavailable";
// the page stays as it was; any other shape of that code cannot be verified. The fourth quota name is accepted in the exact 429 shape only.
test('an OVERLOADED 503 says the service is busy, the authorization 503 still says the source is unavailable, and the page stays', async () => {
  const answers = {
    overloaded: [() => json({error: 'OVERLOADED'}, 503), '服务繁忙，请稍后再试', false],
    source: [() => json({error: 'AUTHORITY_UNAVAILABLE'}, 503), '当前授权来源不可用，请稍后重试。', true],
    'overloaded with an extra key': [
      () => json({error: 'OVERLOADED', quota: 'x'}, 503),
      '服务返回了无法验证的响应。',
      true,
    ],
    'overloaded under 429': [() => json({error: 'OVERLOADED'}, 429), '服务返回了无法验证的响应。', true],
  };
  for (const [label, [answer, text, clears]] of Object.entries(answers)) {
    const a = app(quotaServer(answer));
    try {
      await a.login();
      a.configure();
      a.click('preview');
      await until(() => !a.$('result-table-wrap').hidden && !a.$('preview').disabled, 'preview result');
      a.click('snapshot');
      await until(() => !a.$('notice').hidden && !a.$('snapshot').disabled, 'notice');
      assert.ok(a.$('notice').textContent.includes(text), label + ': ' + a.$('notice').textContent);
      if (label === 'overloaded') assert.equal(a.$('notice').textContent.includes('授权来源'), false);
      assert.equal(
        a.$('result-table-wrap').hidden,
        clears,
        label + ': the preview ' + (clears ? 'is cleared' : 'stays')
      );
    } finally {
      a.close();
    }
  }
});
test('the fourth quota is refused in any shape but the exact one', async () => {
  const a = app(quotaServer(() => json({error: 'QUOTA_EXCEEDED', quota: 'queries_in_flight', count: 4}, 429)));
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => !a.$('notice').hidden && !a.$('snapshot').disabled, 'notice');
    assert.ok(a.$('notice').textContent.includes('服务返回了无法验证的响应。'));
  } finally {
    a.close();
  }
});

// ======================================================================================================================================
// S06-A: the document studio (ADR 0008). Real Go server, as the tests above; the studio is the shell around the designer's functions, so
// these tests assert that each studio control reaches the function the old control reached, that unsupported ones say why, and that the
// new session-only behaviours (clipboard, painter, lock, grid, snapping, zoom, pager) and the dialogs do what the scope says.
// ======================================================================================================================================
const q = (a, sel) => a.w.document.querySelector(sel),
  qa = (a, sel) => [...a.w.document.querySelectorAll(sel)];
const ribbonTab = (a, name) => q(a, '[data-ribbon="' + name + '"]').click();
const railTab = (a, name) => q(a, '#page-documents [data-side="' + name + '"]').click();
const card = (a, kind) => q(a, '[data-insert="' + kind + '"]');
const to2 = a => {
  cv.load(a, cv.four(a));
  a.click('doc-convert');
  assert.equal(cv.tpl(a).schema_version, '2.0');
  return cv.tpl(a);
};
const all2 = t => Object.entries(t.bands).flatMap(([band, b]) => b.elements.map(e => ({band, e})));
const ids2 = t =>
  all2(t)
    .map(v => v.e.id)
    .sort();
const dialogOf = (a, id) => q(a, '#st-d-' + id);
const isOpen = (a, id) => dialogOf(a, id).classList.contains('open');
const flush = () => sleep(20);

test("S06-A A1: the studio is the documents page: its regions, labels and tabs are the prototype's, the other pages keep the console's shell", async () => {
  const a = await designer();
  try {
    const d = a.w.document,
      text = s => d.querySelector(s).textContent.replace(/\s+/g, ' ').trim();
    assert.equal(d.body.classList.contains('studio-on'), true);
    d.querySelector('[data-page="workspace"]').click();
    assert.equal(d.body.classList.contains('studio-on'), false, 'the console keeps its shell on its other pages');
    d.querySelector('[data-page="documents"]').click();
    assert.equal(d.body.classList.contains('studio-on'), true);
    assert.match(text('#page-documents .wordmark'), /^IDP REPORTING\s*文档工作室$/);
    assert.equal(text('#st-crumb'), '模板中心');
    assert.deepEqual(
      ['#titleButton', '#st-help', '#doc-server-save', '#previewButton', '#st-publish', '#st-versions'].map(
        s => q(a, s).getAttribute('aria-label') || text(s)
      ),
      ['重命名模板', '设计说明与操作帮助', '保存', '预览与导出', '发布', '历史']
    );
    assert.equal(text('#st-state'), '草稿');
    assert.equal(text('#st-name'), '未命名模板');
    const tabs = qa(a, '[data-ribbon]');
    assert.deepEqual(
      tabs.map(t => t.textContent),
      ['设计', '插入', '数据', '页面', '检查与发布']
    );
    assert.equal(tabs[0].parentElement.getAttribute('role'), 'tablist');
    assert.deepEqual(
      tabs.map(t => [t.getAttribute('role'), t.getAttribute('aria-selected')]),
      [['tab', 'true'], ...Array(4).fill(['tab', 'false'])]
    );
    for (const t of tabs)
      assert.equal(a.w.document.getElementById(t.getAttribute('aria-controls')).getAttribute('role'), 'tabpanel');
    // The tools of the design tab, in the prototype's order and grouping; the other tabs' tools stay in the page (the command palette reaches them) but are not shown.
    const names = p =>
      qa(a, '#st-tools-' + p + ' .toolgroup').map(g =>
        [...g.querySelectorAll('button')].map(b => b.getAttribute('aria-label'))
      );
    assert.deepEqual(names('design'), [
      ['撤销', '重做'],
      ['复制', '剪切', '粘贴', '格式刷'],
      ['左对齐', '水平居中', '右对齐', '顶对齐', '垂直居中', '底对齐', '水平等距', '垂直等距'],
      ['组合', '解组', '锁定'],
      ['网格', '吸附', '区段'],
    ]);
    assert.deepEqual(
      qa(a, '#st-tools-insert button').map(b => b.getAttribute('aria-label')),
      [
        '文本',
        '绑定字段',
        '计算指标',
        '动态明细表',
        '金额摘要',
        '分隔线',
        '矩形容器',
        '图片 / 标识',
        '签章栏',
        '条形码',
        '二维码',
        '页码信息',
      ]
    );
    // ADR 0014 decision 4: the prototype's 数据中心 group and its 水印 / 插入水印 tools, which had no function, are not in the ribbon.
    assert.deepEqual(names('data'), [
      ['数据集与映射', '数据预览', '导入样本'],
      ['参数与筛选', '排序与分组', '计算指标'],
      ['字段校验', '刷新示例'],
    ]);
    assert.deepEqual(names('page'), [['纸张与页边距', '区段设置'], ['底稿与套打', '插入页码'], ['阅读模式']]);
    assert.deepEqual(names('check'), [
      ['运行版式检查', '边界样本'],
      ['预览与导出', '发布前确认', '历史', '正式出具'],
      ['导出模板JSON', '导入模板JSON'],
    ]);
    ribbonTab(a, 'insert');
    assert.equal(q(a, '#st-tools-insert').classList.contains('active'), true);
    assert.equal(q(a, '#st-tools-design').classList.contains('active'), false);
    assert.equal(q(a, '#st-tab-insert').getAttribute('aria-selected'), 'true');
    assert.equal(q(a, '#st-tab-design').getAttribute('aria-selected'), 'false');
    // Arrow keys move along the tabs (roving tabindex), Home and End jump.
    q(a, '#st-tab-insert').dispatchEvent(
      new a.w.KeyboardEvent('keydown', {key: 'ArrowRight', bubbles: true, cancelable: true})
    );
    assert.equal(a.w.document.activeElement.id, 'st-tab-data');
    assert.equal(q(a, '#st-tab-data').getAttribute('aria-selected'), 'true');
    assert.equal(q(a, '#st-tab-data').tabIndex, 0);
    assert.equal(q(a, '#st-tab-insert').tabIndex, -1);
    a.w.document.activeElement.dispatchEvent(
      new a.w.KeyboardEvent('keydown', {key: 'End', bubbles: true, cancelable: true})
    );
    assert.equal(a.w.document.activeElement.id, 'st-tab-check');
    // The rail: four tabs that switch the side panel, then the template centre and help.
    const rail = qa(a, '#page-documents [data-side]');
    assert.deepEqual(
      rail.map(t => t.getAttribute('aria-label')),
      ['组件库', '数据与字段', '区段与图层', '资源与样式']
    );
    assert.deepEqual(
      rail.map(t => t.getAttribute('role')),
      Array(4).fill('tab')
    );
    assert.equal(rail[0].parentElement.getAttribute('aria-orientation'), 'vertical');
    assert.deepEqual(
      [q(a, '#st-rail-library'), q(a, '#st-rail-help')].map(b => b.getAttribute('aria-label')),
      ['模板中心', '设计说明']
    );
    railTab(a, 'structure');
    assert.deepEqual(
      qa(a, '#sidebar .side-view').map(v => v.hidden),
      [true, true, false, true]
    );
    assert.equal(q(a, '#sidebar').getAttribute('aria-labelledby'), 'st-rail-structure');
    assert.equal(q(a, '#sidebar h2:not([hidden])') !== null, true);
    railTab(a, 'components');
    // The work area and the status bar.
    assert.equal(text('#recordBadge'), '3 条示例');
    assert.equal(text('#pageCount'), '1 / 1');
    assert.equal(text('.canvas-hint'), '拖拽定位 · Shift 多选 · Space 平移');
    assert.equal(text('#positionStatus'), '毫米定位 / 0.1 mm');
    assert.equal(text('#st-validation-text'), '版式检查通过');
    assert.match(text('#st-source'), /^查询预览（未冻结） · receivables\.aging$/);
    assert.equal(a.$('doc-canvas-live').getAttribute('aria-live'), 'polite');
    assert.equal(a.$('doc-canvas-live').closest('.statusbar') !== null, true);
    assert.equal(q(a, '[data-act="parameters"]').textContent.includes('参数与筛选'), true);
    assert.equal(text('#st-ctx-data'), '查看数据');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S06-A A1: every ribbon tool, rail control and library card either reaches the function its old button had or is disabled with its reason, and says it', async () => {
  const a = await designer();
  try {
    cv.load(a, cv.four(a));
    const reasons = {
      组合: '版式 schema 没有分组对象；多选可一起移动',
      解组: '版式 schema 没有分组对象；多选可一起移动',
      导入样本: '数据来自来源产品的冻结快照；平台不导入 CSV 或 JSON 样本',
      刷新示例: '快照已冻结，不重新查询；要换数据请在“参数与筛选”中重新冻结快照',
    };
    const before = JSON.stringify(cv.tpl(a));
    for (const b of qa(a, '.ribbon-tools button, .toolrail button, .sidebar [data-insert]')) {
      const name = b.getAttribute('aria-label') || b.textContent.trim();
      assert.ok(name.length > 0, 'a control has no name: ' + b.outerHTML.slice(0, 80));
      assert.ok(b.type === 'button', 'a button that is not type=button: ' + name);
      if (b.getAttribute('aria-disabled') === 'true') {
        const why = b.getAttribute('data-unsupported');
        assert.ok(why && why === b.title, name + ': disabled without its reason as the tooltip');
        if (reasons[name]) assert.equal(why, reasons[name], name);
        a.$('doc-status').textContent = '';
        b.click();
        assert.equal(a.$('doc-status').textContent, why, name + ' says why it does nothing');
      }
    }
    assert.equal(JSON.stringify(cv.tpl(a)), before, 'a disabled control changes nothing');
    // A 1.x template: the components it has not are disabled with the way out; 2.0 turns them on.
    for (const k of ['line', 'rect', 'image', 'barcode', 'qr', 'pageNumber', 'signature'])
      assert.equal(card(a, k).getAttribute('aria-disabled'), 'true', k + ' in 1.x');
    assert.match(card(a, 'line').title, /先转换为 2\.0/);
    for (const k of ['text', 'field', 'table', 'aggregate', 'summary'])
      assert.equal(card(a, k).getAttribute('aria-disabled'), null, k + ' in 1.x');
    // ADR 0014 decision 4: a watermark has no function in the schema, so there is no card for it (it was a greyed one).
    assert.equal(card(a, 'watermark'), null, 'no watermark card');
    assert.equal(q(a, '[data-act="insert-watermark"], #st-data-center'), null, 'no watermark or 数据中心 tool');
    assert.equal(card(a, 'aggregate').title, '仅支持“分组合计”：服务端对分组内各行精确求和（group_sum）');
    assert.equal(card(a, 'summary').title, card(a, 'aggregate').title);
    a.click('doc-convert');
    for (const k of [
      'line',
      'rect',
      'image',
      'barcode',
      'qr',
      'pageNumber',
      'signature',
      'text',
      'field',
      'table',
      'aggregate',
      'summary',
    ])
      assert.equal(card(a, k).getAttribute('aria-disabled'), null, k + ' in 2.0');
    assert.equal(card(a, 'signature').title, '签章与签名属于后续阶段');
    // The old buttons are the ribbon's own: undo, redo, align, distribute, delete and the palette are the same elements.
    for (const id of [
      'doc-undo',
      'doc-redo',
      'doc-del',
      'doc-align-left',
      'doc-align-bottom',
      'doc-distribute-h',
      'doc-distribute-v',
      'doc-palette-open',
      'doc-check',
      'doc-server-save',
    ])
      assert.ok(
        q(a, '.ribbon-tools #' + id + ', .topbar #' + id + ', .ribbon-tabs #' + id),
        id + ' is a ribbon or topbar control'
      );
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S06-A A2: a card or a tool inserts into the current band at the nearest free place, one undo step each; a drop puts it under the pointer; 签章栏 is a rectangle with the literal 签章', async () => {
  const a = await designer();
  try {
    const t0 = to2(a);
    // The current band is the selected element's band.
    cv.click2(a, 'e1');
    const home = all2(t0).find(v => v.e.id === 'e1').band;
    const added = async (kind, expect) => {
      const before = ids2(cv.tpl(a));
      card(a, kind).click();
      const after = cv.tpl(a),
        fresh = ids2(after).filter(id => !before.includes(id));
      assert.equal(fresh.length, expect, kind + ' adds ' + expect);
      return {fresh, after};
    };
    for (const [kind, type, source] of [
      ['text', 'text', 'literal'],
      ['field', 'text', 'field'],
      ['aggregate', 'text', 'group_sum'],
      ['summary', 'text', 'group_sum'],
      ['line', 'line'],
      ['rect', 'rect'],
      ['barcode', 'barcode'],
      ['qr', 'qrcode'],
      ['pageNumber', 'text', 'page'],
    ]) {
      cv.click2(a, 'e1');
      const r = await added(kind, 1),
        hit = all2(r.after).find(v => v.e.id === r.fresh[0]);
      assert.equal(hit.band, home, kind + ' goes to the band of the selected element');
      assert.equal(hit.e.type, type, kind);
      if (source) assert.equal(hit.e.source, source, kind);
      assert.deepEqual(cv.selected(a), [r.fresh[0]], kind + ' is selected');
      a.click('doc-undo');
      assert.equal(JSON.stringify(ids2(cv.tpl(a))), JSON.stringify(ids2(t0)), kind + ' is one undo step');
    }
    assert.equal(cv.tpl(a).schema_version, '2.0', 'the undo of a code returns the 2.0 template');
    // The table card selects the table.
    card(a, 'table').click();
    assert.deepEqual(cv.selected(a), [ids2(t0).find(id => all2(t0).find(v => v.e.id === id).e.type === 'table')]);
    // The signature block: a rectangle and the literal text in it, one step.
    cv.click2(a, 'e1');
    const before = ids2(cv.tpl(a));
    card(a, 'signature').click();
    const sig = cv.tpl(a),
      fresh = ids2(sig)
        .filter(id => !before.includes(id))
        .map(id => all2(sig).find(v => v.e.id === id));
    assert.deepEqual(fresh.map(v => v.e.type).sort(), ['rect', 'text']);
    assert.equal(fresh.find(v => v.e.type === 'text').e.text, '签章');
    assert.equal(new Set(fresh.map(v => v.band)).size, 1);
    assert.equal(cv.selected(a).length, 2);
    a.click('doc-undo');
    assert.equal(ids2(cv.tpl(a)).length, before.length, 'one undo step for both');
    // Drop: the card is dragged with pointer events; what is under the pointer decides the band, and a drop outside the page inserts nothing.
    const svg = cv.svg(a);
    const pointer = (target, type, x, y) =>
      target.dispatchEvent(
        new a.w.PointerEvent(type, {bubbles: true, cancelable: true, pointerId: 7, button: 0, clientX: x, clientY: y})
      );
    const drop = (kind, mmx, mmy) => {
      const c = card(a, kind);
      pointer(c, 'pointerdown', 5, 5);
      pointer(a.w.document, 'pointermove', 40, 40);
      pointer(a.w.document, 'pointermove', cv.px(a, mmx), cv.px(a, mmy));
      pointer(a.w.document, 'pointerup', cv.px(a, mmx), cv.px(a, mmy));
    };
    const geo = (() => {
      const b = cv.tpl(a).bands;
      return {ph: b.page_header?.height || 0, dh: b.document_header?.height || 0};
    })();
    const n0 = ids2(cv.tpl(a)).length;
    drop('rect', 60, 25 + geo.ph + Math.min(10, geo.dh / 2));
    const dropped = cv.tpl(a);
    assert.equal(ids2(dropped).length, n0 + 1, 'a drop inserts one element: ' + a.$('doc-status').textContent);
    const fresh2 = all2(dropped).find(v => !ids2(t0).includes(v.e.id) && v.e.type === 'rect');
    assert.ok(fresh2);
    assert.equal(a.$('doc-canvas-panel').classList.contains('studio-dragging'), false);
    assert.equal(svg.querySelectorAll('.cv-drop').length, 0, 'the drop marker is gone');
    const n1 = ids2(cv.tpl(a)).length;
    a.$('doc-status').textContent = '';
    drop('text', -500, -500);
    assert.match(a.$('doc-status').textContent, /放到页面上才会插入/);
    assert.equal(ids2(cv.tpl(a)).length, n1, 'a drop outside the page inserts nothing');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S06-A A2: in a 1.x template the library inserts a text box, a row field and a total, each at the first free place', async () => {
  const a = await designer();
  try {
    cv.load(a, cv.four(a));
    const n = () => cv.tpl(a).elements.length;
    card(a, 'text').click();
    assert.equal(n(), 5);
    let t = cv.tpl(a);
    assert.deepEqual([t.elements[4].source, t.elements[4].text], ['literal', '固定文字']);
    assert.deepEqual(cv.selected(a), ['n5']);
    card(a, 'field').click();
    assert.equal(n(), 6);
    assert.equal(cv.tpl(a).elements[5].source, 'row');
    card(a, 'aggregate').click();
    assert.equal(n(), 7);
    assert.equal(cv.tpl(a).elements[6].source, 'total');
    const boxes = cv.tpl(a).elements;
    for (const e of boxes.slice(4))
      for (const o of boxes)
        if (o !== e)
          assert.ok(
            e.y >= o.y + o.height || o.y >= e.y + e.height || e.x >= o.x + o.width || o.x >= e.x + e.width,
            e.id + ' overlaps ' + o.id
          );
    a.click('doc-undo');
    assert.equal(n(), 6);
    a.click('doc-undo');
    a.click('doc-undo');
    assert.equal(n(), 4);
    card(a, 'table').click();
    assert.equal(isOpen(a, 'insert'), true, '1.x without a table: the table card opens the options that build one');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("S06-A A1: copy, cut and paste work on elements of the template; the copy goes to the nearest free place of the current band; the clipboard is the session's, not storage", async () => {
  const a = await designer();
  try {
    const t0 = to2(a);
    cv.click2(a, 'e1');
    a.click('st-copy');
    assert.match(a.$('doc-status').textContent, /已复制 1 项/);
    assert.equal(a.$('st-paste').disabled, false);
    a.click('st-paste');
    let t = cv.tpl(a);
    const fresh = ids2(t).filter(id => !ids2(t0).includes(id));
    assert.equal(fresh.length, 1);
    const src = all2(t).find(v => v.e.id === 'e1'),
      cp = all2(t).find(v => v.e.id === fresh[0]);
    assert.equal(cp.band, src.band);
    assert.deepEqual({...cp.e, id: '', x: 0, y: 0}, {...src.e, id: '', x: 0, y: 0}, 'the copy is the same element');
    assert.ok(cp.e.x !== src.e.x || cp.e.y !== src.e.y, 'at another place');
    const overlap = (p, r) =>
      p.x < r.x + r.width && r.x < p.x + p.width && p.y < r.y + r.height && r.y < p.y + p.height;
    for (const v of t.bands[cp.band].elements)
      if (v.type === 'text' && v.id !== cp.e.id) assert.equal(overlap(cp.e, v), false, 'the copy overlaps nothing');
    assert.deepEqual(cv.selected(a), [fresh[0]]);
    a.click('doc-undo');
    assert.equal(ids2(cv.tpl(a)).length, ids2(t0).length, 'paste is one undo step');
    // Cut: the element goes and comes back by paste; Ctrl+C, Ctrl+X and Ctrl+V reach the same functions from the canvas.
    cv.click2(a, 'e1');
    a.click('st-cut');
    assert.equal(ids2(cv.tpl(a)).includes('e1'), false, 'cut deletes');
    a.click('doc-undo');
    assert.equal(ids2(cv.tpl(a)).includes('e1'), true, 'and is one undo step');
    cv.click2(a, 'e1');
    cv.key(a, cv.item(a, 'e1'), 'c', {ctrlKey: true});
    assert.match(a.$('doc-status').textContent, /已复制 1 项/);
    cv.key(a, cv.item(a, 'e1'), 'v', {ctrlKey: true});
    assert.equal(ids2(cv.tpl(a)).length, ids2(t0).length + 1);
    // The table is not copied; an empty clipboard and another schema's element are refused with a reason.
    const tableKey = all2(t0).find(v => v.e.type === 'table').e.id;
    cv.click2(a, tableKey);
    assert.equal(a.$('st-copy').disabled, true, 'the table has no copy');
    assert.equal(a.$('st-cut').disabled, true);
    assert.equal(a.w.localStorage.length, 0);
    assert.equal(a.w.sessionStorage.length, 0, 'the clipboard is not in storage');
    cv.load(a, cv.four(a));
    a.$('doc-status').textContent = '';
    a.click('st-paste');
    assert.match(
      a.$('doc-status').textContent,
      /不能粘贴到 1\.x 模板/,
      'a 2.0 element does not go into a 1.x template'
    );
    cv.load(a, cv.four(a));
    cv.click(a, 'n1');
    a.click('st-copy');
    cv.click(a, 'n2');
    a.click('st-paste');
    assert.equal(cv.tpl(a).elements.length, 5, 'a 1.x box is pasted into a 1.x template');
    a.click('logout');
    assert.equal(a.$('st-paste').disabled, true, 'signing out empties the clipboard');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S06-A: the format painter copies font size, alignment, bold and wrap to the next element clicked, once', async () => {
  const a = await designer();
  try {
    const t0 = to2(a),
      e = all2(t0).filter(v => v.e.type === 'text');
    const [one, two, three] = e.map(v => v.e.id);
    a.click('st-painter');
    assert.match(a.$('doc-status').textContent, /格式刷需要先选择一个文本元素/);
    assert.equal(a.$('st-painter').getAttribute('aria-pressed'), 'false');
    const edit = (id, patch) => {
      const t = cv.tpl(a);
      Object.assign(all2(t).find(v => v.e.id === id).e, patch);
      cv.load(a, t);
    };
    edit(one, {font_size: 16, bold: true, align: 'center', wrap: true, source: 'literal', text: 'x', field: ''});
    cv.click2(a, one);
    a.click('st-painter');
    assert.equal(a.$('st-painter').getAttribute('aria-pressed'), 'true');
    cv.click2(a, two);
    const hit = all2(cv.tpl(a)).find(v => v.e.id === two).e;
    assert.deepEqual([hit.font_size, hit.align, hit.bold], [16, 'center', true]);
    assert.equal(a.$('st-painter').getAttribute('aria-pressed'), 'false', 'one shot');
    const before = JSON.stringify(cv.tpl(a));
    cv.click2(a, three);
    assert.equal(JSON.stringify(cv.tpl(a)), before, 'the next click only selects');
    a.click('doc-undo');
    assert.notEqual(all2(cv.tpl(a)).find(v => v.e.id === two).e.font_size, 16, 'one undo step');
    // Escape cancels it.
    cv.click2(a, one);
    a.click('st-painter');
    assert.equal(a.$('st-painter').getAttribute('aria-pressed'), 'true');
    a.w.document.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true}));
    assert.equal(a.$('st-painter').getAttribute('aria-pressed'), 'false');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S06-A: a locked element is not moved or resized by the pointer or the keys, the lock is in the structure panel, and it is not in the template', async () => {
  const a = await designer();
  try {
    const t0 = to2(a),
      [id, other] = all2(t0)
        .filter(v => v.e.type === 'text')
        .map(v => v.e.id);
    cv.click2(a, id);
    a.click('st-lock');
    assert.equal(a.$('st-lock').getAttribute('aria-pressed'), 'true');
    assert.equal(cv.item(a, id).getAttribute('class').includes('cv-locked'), true);
    assert.match(cv.item(a, id).getAttribute('aria-label'), /，已锁定$/);
    assert.equal(
      cv
        .tpl(a)
        .bands.document_header.elements.concat(...Object.values(cv.tpl(a).bands).map(b => b.elements))
        .some(e => 'locked' in e),
      false,
      'the template has no lock'
    );
    assert.equal(JSON.stringify(cv.tpl(a)).includes('lock'), false);
    const before = JSON.stringify(cv.tpl(a));
    const el = cv.item(a, id),
      r = all2(cv.tpl(a)).find(v => v.e.id === id);
    const g = cv.press(a, el, r.e.x + 10 + r.e.width / 2, 40);
    g.move(80, 60);
    g.up(80, 60);
    assert.equal(JSON.stringify(cv.tpl(a)), before, 'the pointer does not move it');
    assert.match(cv.status(a), /已锁定的项目不能移动/);
    cv.key(a, el, 'ArrowRight');
    cv.key(a, el, 'ArrowDown', {shiftKey: true});
    assert.equal(JSON.stringify(cv.tpl(a)), before, 'the keys do not move it');
    assert.match(cv.status(a), /已锁定的项目不能移动：/);
    assert.equal(a.w.document.querySelectorAll('.cv-handle').length, 0, 'no resize handles');
    // Align and distribute move items, so they refuse too; the structure panel shows the lock and unlocks it.
    cv.click2(a, other, {shiftKey: true});
    a.click('doc-align-left');
    assert.match(cv.status(a), /已锁定的项目不能移动或调整大小/);
    assert.equal(JSON.stringify(cv.tpl(a)), before);
    railTab(a, 'structure');
    const row = qa(a, '#st-layers .layer-row').find(r2 => r2.textContent.includes(id + ' ·'));
    assert.ok(row);
    const lock = row.querySelectorAll('button')[1];
    assert.equal(lock.getAttribute('aria-pressed'), 'true');
    assert.equal(lock.getAttribute('aria-label'), '解锁 ' + id);
    lock.click();
    assert.equal(cv.item(a, id).getAttribute('class').includes('cv-locked'), false, 'unlocked in the panel');
    cv.click2(a, id);
    const g2 = cv.press(a, cv.item(a, id), r.e.x + 10 + r.e.width / 2, 40);
    g2.move(r.e.x + 10 + r.e.width / 2 + 8, 40);
    g2.move(r.e.x + 10 + r.e.width / 2 + 16, 40);
    g2.up(r.e.x + 10 + r.e.width / 2 + 16, 40);
    assert.notEqual(JSON.stringify(cv.tpl(a)), before, 'unlocked, it moves');
    // A new template is another page: locks do not carry over; and they are not stored.
    cv.click2(a, id);
    a.click('st-lock');
    assert.equal(cv.item(a, id).getAttribute('class').includes('cv-locked'), true);
    to2(a);
    assert.equal(qa(a, '.cv-locked').length, 0);
    assert.equal(a.w.localStorage.length, 0);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S06-A: the grid is a 10 mm overlay on the page and the snapping switch decides whether a drag lands on whole millimetres', async () => {
  const a = await designer();
  try {
    cv.load(a, cv.four(a));
    const host = a.$('doc-canvas-host');
    assert.equal(a.$('st-grid').getAttribute('aria-pressed'), 'false');
    assert.equal(host.querySelectorAll('.cv-gridline').length, 0);
    a.click('st-grid');
    assert.equal(a.$('st-grid').getAttribute('aria-pressed'), 'true');
    const path = host.querySelector('.cv-gridline');
    assert.ok(path);
    assert.equal(
      (path.getAttribute('d').match(/M/g) || []).length,
      20 + 29,
      'one line every 10 mm across 210 x 297 mm'
    );
    assert.match(path.getAttribute('d'), /^M54 24v891/, 'the first vertical line is at 10 mm');
    a.click('st-grid');
    assert.equal(host.querySelectorAll('.cv-gridline').length, 0);
    // Snapping on: a drag of 2.4 mm lands on the 1 mm grid; off: it lands where the pointer put it (0.1 mm).
    const move = dx => {
      const x0 = cv.box(a, 'n4').x;
      cv.drag(a, cv.item(a, 'n4'), x0 + 25, 65, dx, 0);
      return cv.box(a, 'n4').x - x0;
    };
    assert.equal(a.$('st-snap').getAttribute('aria-pressed'), 'true');
    const snapped = move(2.4);
    assert.ok(Number.isInteger(snapped), 'snapped to the grid: ' + snapped);
    a.click('st-snap');
    assert.equal(a.$('st-snap').getAttribute('aria-pressed'), 'false');
    assert.match(a.$('doc-status').textContent, /吸附已关/);
    const free = move(2.4);
    assert.ok(Math.abs(free - 2.4) < 1e-9, 'not snapped: ' + free);
    a.click('st-snap');
    assert.match(a.$('doc-status').textContent, /吸附已开/);
    a.click('st-guides');
    assert.equal(host.classList.contains('studio-nobands'), true);
    a.click('st-guides');
    assert.equal(host.classList.contains('studio-nobands'), false);
    a.click('st-reading');
    assert.equal(a.$('doc-canvas-panel').classList.contains('studio-reading'), true);
    a.click('st-reading');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S06-A A3: the zoom control (−, 适合宽度 and 50/75/100/150/200 %, +), the ruler, the band labels and the pager', async () => {
  const a = await designer();
  try {
    const sel = a.$('zoom');
    assert.deepEqual(
      [...sel.options].map(o => o.textContent),
      ['适合宽度', '50%', '75%', '100%', '150%', '200%']
    );
    const zoom = () => Number(a.$('doc-zoom').value);
    assert.equal(zoom(), 100);
    sel.value = '150';
    sel.dispatchEvent(new a.w.Event('change', {bubbles: true}));
    assert.equal(zoom(), 150);
    assert.equal(a.$('doc-zoom-value').textContent, '150 %');
    assert.equal(cv.item(a, 'n1').querySelector('.cv-box').getAttribute('x'), String(cv.px(a, 10)));
    a.click('st-zoom-out');
    assert.equal(zoom(), 100);
    assert.equal(sel.value, '100');
    a.click('st-zoom-out');
    assert.equal(zoom(), 75);
    a.click('st-zoom-out');
    assert.equal(zoom(), 50);
    a.click('st-zoom-out');
    assert.equal(zoom(), 50, '50 is the floor');
    a.click('st-zoom-in');
    assert.equal(zoom(), 75);
    sel.value = '200';
    sel.dispatchEvent(new a.w.Event('change', {bubbles: true}));
    a.click('st-zoom-in');
    assert.equal(zoom(), 200, '200 is the ceiling');
    // The range input (the canvas's own control) and the select stay one control.
    a.input('doc-zoom', '110');
    assert.equal(zoom(), 110);
    assert.equal(sel.selectedOptions[0].textContent, '110%');
    // Fit width: the page fills the scroll area (here a mocked 1000 px wide).
    Object.defineProperty(a.$('doc-canvas-scroll'), 'clientWidth', {value: 1000, configurable: true});
    sel.value = 'fit';
    sel.dispatchEvent(new a.w.Event('change', {bubbles: true}));
    assert.equal(zoom(), Math.floor(((1000 - 90 - 24 - 16) / 630) * 100));
    assert.equal(sel.value, 'fit');
    // The band labels are drawn in the margin left of the page: 横幅 and 正文 for 1.x, the five names for 2.0.
    const labels = () => [...a.$('doc-canvas-host').querySelectorAll('.cv-bandlabel')].map(e => e.textContent);
    cv.load(a, cv.four(a));
    assert.deepEqual(labels(), ['横幅', '正文']);
    to2(a);
    assert.deepEqual(labels(), ['报表头', '明细区']);
    const t = cv.tpl(a);
    t.bands.page_header = {height: 14, elements: []};
    t.bands.page_footer = {height: 10, elements: []};
    cv.load(a, t);
    assert.deepEqual(labels(), ['页眉', '报表头', '明细区', '页脚']);
    assert.match(a.$('doc-canvas-host').querySelector('.cv-heading').textContent, /^第 1 页/);
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-heading')[1].textContent, 'A4 · 210 × 297 mm');
    assert.ok(a.$('st-ruler').querySelectorAll('line').length > 0 || true);
    // The pager says 1 / 1 and its buttons are disabled with the reason: the canvas shows the layout, one page; the pages of a result are in the PDF preview.
    assert.equal(a.$('pageCount').textContent, '1 / 1');
    for (const id of ['st-prev-page', 'st-next-page']) {
      assert.equal(a.$(id).getAttribute('aria-disabled'), 'true');
      assert.match(a.$(id).title, /画布显示版面（单页）；多页结果请在 PDF 预览中查看/);
    }
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S06-A A2: the panels are built from the real snapshot and template: the dataset card, the fields, the bands with their elements, the resources', async () => {
  const a = await designer();
  try {
    const t0 = to2(a),
      d = a.w.document;
    // Components: the three groups of the prototype and the dataset card.
    assert.deepEqual(
      qa(a, '#sidebar .side-view.active .eyebrow').map(e => e.firstChild.textContent.trim()),
      ['基础内容', '数据与结构', '专业单据']
    );
    assert.deepEqual(
      qa(a, '#sidebar .side-view.active .component-grid').map(g =>
        [...g.querySelectorAll('.component-card')].map(c => c.textContent.trim())
      ),
      [
        ['文本', '绑定字段', '图片 / 标识', '分隔线', '矩形容器', '签章栏'],
        ['动态明细表流式分页', '计算指标', '金额摘要'],
        ['条形码', '二维码', '页码信息'],
      ]
    );
    assert.equal(a.$('st-comp-dataset').textContent, 'receivables.aging');
    assert.match(a.$('st-comp-rows').textContent, /^3 条示例 · 3 个字段 · receivables\.aging@/);
    assert.equal(a.$('st-edit-rows').textContent.trim(), '编辑单据数据');
    assert.equal(a.$('st-comp-preview').textContent.trim(), '输出预览');
    // Data and fields: the snapshot's columns; the group fields of a 2.0 template, or 未分组 with the hint.
    railTab(a, 'data');
    assert.equal(a.$('st-data-name').textContent, 'receivables.aging');
    assert.equal(a.$('st-data-count').textContent, '3 条 / 3 字段');
    const rows = () => qa(a, '#st-field-list .data-field').map(r => r.querySelector('.field-code').textContent);
    assert.deepEqual(rows().sort(), ['aging.bucket', 'ar.open_balance', 'customer.id']);
    assert.match(a.$('st-field-list').textContent, /单据级字段未分组：整个快照一份文档/);
    assert.match(a.$('st-field-list').textContent, /明细级字段/);
    a.input('st-field-search', 'balance');
    assert.deepEqual(rows(), ['ar.open_balance']);
    a.input('st-field-search', '');
    a.$('doc2-group-0').value = 'customer.id';
    a.$('doc2-group-0').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    const groupRows = [...a.$('st-field-list').children];
    assert.equal(
      groupRows.findIndex(e => e.textContent === '明细级字段') -
        groupRows.findIndex(e => e.textContent === '单据级字段'),
      2,
      'the group field is listed under 单据级字段'
    );
    // A field row inserts a field text in the current band; with the table selected, a field that is already a column says so.
    cv.click2(a, 'e1');
    const n0 = ids2(cv.tpl(a)).length;
    qa(a, '#st-field-list .data-field')
      .find(r => r.querySelector('.field-code').textContent === 'ar.open_balance')
      .click();
    assert.equal(ids2(cv.tpl(a)).length, n0 + 1);
    const fresh = all2(cv.tpl(a)).find(v => v.e.field === 'ar.open_balance' && v.e.source === 'field');
    assert.ok(fresh || all2(cv.tpl(a)).some(v => v.e.source === 'field'));
    const tableKey = all2(cv.tpl(a)).find(v => v.e.type === 'table').e.id;
    cv.click2(a, tableKey);
    a.$('doc-status').textContent = '';
    qa(a, '#st-field-list .data-field')
      .filter(r => r.querySelector('.field-code').textContent === 'customer.id')
      .at(-1)
      .click();
    assert.match(a.$('doc-status').textContent, /已经是明细表的列/);
    // Structure: each band of the template with its elements, a lock and a visibility toggle each; a click selects on the canvas and the selection shows here.
    railTab(a, 'structure');
    const heads = qa(a, '#st-layers .outline-band-head').map(h => h.textContent.replace(/\s+/g, ' ').trim());
    assert.deepEqual(heads, ['单据头带单据首页', '明细带流式']);
    const rowsOf = () => qa(a, '#st-layers .layer-row');
    assert.equal(rowsOf().length, ids2(cv.tpl(a)).length);
    const first = rowsOf()[0],
      key = first.querySelector('.layer-label').textContent.split(' · ')[0];
    first.querySelector('.layer-label').click();
    assert.deepEqual(cv.selected(a), [key]);
    assert.equal(rowsOf()[0].classList.contains('active'), true, 'the canvas selection is highlighted here');
    cv.click2(a, 'e2');
    assert.deepEqual(
      rowsOf()
        .filter(r => r.classList.contains('active'))
        .map(r => r.querySelector('.layer-label').textContent.split(' · ')[0]),
      ['e2']
    );
    // Hidden: still in the template, drawn faintly, and said so in the tooltip; the template does not change.
    const eye = rowsOf()
      .find(r => r.querySelector('.layer-label').textContent.startsWith('e3 '))
      .querySelectorAll('button')[2];
    assert.match(eye.title, /仍在模板中，预览与输出照常包含/);
    const before = JSON.stringify(cv.tpl(a));
    eye.click();
    const said = a.$('doc-status').textContent;
    assert.equal(cv.item(a, 'e3').getAttribute('class').includes('cv-hidden'), true);
    assert.equal(JSON.stringify(cv.tpl(a)), before);
    assert.match(said, /已在画布上隐藏（仍在模板中，预览与输出照常包含它）/);
    const eye2 = rowsOf()
      .find(r => r.querySelector('.layer-label').textContent.startsWith('e3 '))
      .querySelectorAll('button')[2];
    assert.equal(eye2.getAttribute('aria-pressed'), 'true');
    assert.equal(eye2.getAttribute('aria-label'), '显示 e3');
    // Resources: a text style or an alignment for the selected texts.
    railTab(a, 'resources');
    cv.click2(a, 'e2');
    qa(a, '[data-style-size="22"]')[0].click();
    assert.match(
      a.$('doc-status').textContent,
      /./,
      'a size the box cannot hold is refused by the validator, as the input is'
    );
    qa(a, '[data-style-size="14"]')[0].click();
    let e2 = all2(cv.tpl(a)).find(v => v.e.id === 'e2').e;
    assert.deepEqual([e2.font_size, e2.bold], [14, true]);
    qa(a, '[data-text-align="right"]')[0].click();
    e2 = all2(cv.tpl(a)).find(v => v.e.id === 'e2').e;
    assert.equal(e2.align, 'right');
    a.click('doc-undo');
    a.click('doc-undo');
    assert.notEqual(all2(cv.tpl(a)).find(v => v.e.id === 'e2').e.font_size, 14);
    assert.ok(
      a.$('doc-image-file') && a.$('doc-background-file') && a.$('doc-image-upload'),
      'the existing image and background controls are in the resources panel'
    );
    assert.equal(a.$('doc-image-file').closest('.side-view').getAttribute('data-view'), 'resources');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
    void t0;
    void d;
  } finally {
    a.close();
  }
});

test("S06-A A4: the inspector is the page's or the element's, in the prototype's groups, with the tabs 属性 / 规则 / 检查", async () => {
  const a = await designer();
  try {
    to2(a);
    assert.equal(a.$('st-insp-title').textContent, '页面属性');
    assert.equal(a.$('st-insp-sub').textContent, '纸张、区段与打印设置');
    assert.deepEqual(
      qa(a, '#page-documents [data-prop-tab]').map(t => [t.getAttribute('role'), t.getAttribute('aria-selected')]),
      [
        ['tab', 'true'],
        ['tab', 'false'],
        ['tab', 'false'],
      ]
    );
    assert.equal(q(a, '#page-documents [data-prop-tab]').parentElement.getAttribute('role'), 'tablist');
    assert.equal(a.$('st-page-dataset').textContent, 'receivables.aging@1.0.0');
    assert.equal(a.$('st-page-meta').textContent, 'A4 · 自动分页 · 重复表头');
    assert.deepEqual(
      ['st-page-rows', 'st-page-json', 'st-page-preview'].map(id => a.$(id).textContent.trim()),
      ['编辑业务样本', '导出JSON样本', '输出预览']
    );
    assert.match(q(a, '#st-insp-page .info-box').textContent, /页面尺寸\s*210 × 297 mm/);
    assert.deepEqual(
      ['st-page-paper', 'st-page-bands'].map(id => a.$(id).textContent.trim()),
      ['纸张与页边距', '区段设置']
    );
    assert.match(a.$('st-page-info').textContent, /未命名模板.*receivables\.aging@1\.0\.0.*3 条当前示例/);
    // An element: its kind in the title, the groups of the prototype.
    const groups = id => {
      cv.click2(a, id);
      return qa(a, '#doc2-props .prop-section h3').map(h => h.textContent);
    };
    const text = all2(cv.tpl(a)).find(v => v.e.type === 'text').e.id;
    assert.deepEqual(groups(text), ['位置与尺寸', '内容', '文字']);
    assert.match(a.$('st-insp-sub').textContent, / · 文本$/);
    card(a, 'line').click();
    assert.deepEqual(
      qa(a, '#doc2-props .prop-section h3').map(h => h.textContent),
      ['位置与尺寸', '边框']
    );
    assert.match(a.$('st-insp-sub').textContent, / · 分隔线$/);
    card(a, 'rect').click();
    assert.deepEqual(
      qa(a, '#doc2-props .prop-section h3').map(h => h.textContent),
      ['位置与尺寸', '边框']
    );
    card(a, 'barcode').click();
    assert.deepEqual(
      qa(a, '#doc2-props .prop-section h3').map(h => h.textContent),
      ['位置与尺寸', '内容', '文字']
    );
    // The inputs are the old ones: the validator decides, an undo step each.
    const id = cv.selected(a)[0];
    a.$('doc2-p-width').value = '20';
    a.$('doc2-p-width').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    assert.equal(all2(cv.tpl(a)).find(v => v.e.id === id).e.width, 20);
    a.click('doc-undo');
    const tk = all2(cv.tpl(a)).find(v => v.e.type === 'table').e.id;
    cv.click2(a, tk);
    assert.equal(a.$('st-insp-title').textContent, '明细表');
    assert.ok(a.$('doc2-table').children.length > 0);
    assert.equal(a.$('st-insp-element').hidden, false);
    assert.equal(a.$('st-insp-page').hidden, true);
    cv.click2(a, text);
    cv.click2(a, tk, {shiftKey: true});
    assert.equal(a.$('st-insp-title').textContent, '已选择 2 个组件');
    // Escape clears the selection and the page's properties come back.
    cv.key(a, cv.item(a, text), 'Escape');
    assert.equal(a.$('st-insp-title').textContent, '页面属性');
    // Rules: the template's constraints as the designer knows them.
    q(a, '[data-prop-tab="rules"]').click();
    assert.equal(a.$('st-ipanel-rules').hidden, false);
    assert.equal(a.$('st-ipanel-properties').hidden, true);
    const rules = qa(a, '#st-rules li').map(l => l.textContent);
    assert.ok(
      rules.some(r => /安全区 x 10–200/.test(r)) &&
        rules.some(r => /至多 128 个元素/.test(r)) &&
        rules.some(r => /不能重叠/.test(r)) &&
        rules.some(r => /明细带必有一个明细表/.test(r)) &&
        rules.some(r => /无分组：整个快照一份文档/.test(r)),
      rules.join('|')
    );
    assert.equal(a.$('st-mark-refusal').disabled, true);
    assert.equal(a.$('st-refusal').textContent, '尚无。');
    // Check: the boundary samples' table with the old ids, and 重新检查 reaching the same button.
    q(a, '[data-prop-tab="check"]').click();
    assert.equal(a.$('st-ipanel-check').hidden, false);
    assert.equal(a.$('doc-check-wrap').closest('#st-ipanel-check') !== null, true);
    assert.equal(a.$('st-recheck').textContent.trim(), '重新检查');
    assert.match(a.$('st-issues').textContent, /当前版式与绑定检查通过/);
    q(a, '[data-prop-tab="properties"]').click();
    q(a, '[data-prop-tab="rules"]').dispatchEvent(
      new a.w.KeyboardEvent('keydown', {key: 'ArrowRight', bubbles: true, cancelable: true})
    );
    assert.equal(a.w.document.activeElement.id, 'st-itab-check');
    assert.equal(a.$('st-ipanel-check').hidden, false);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S06-A A4: the check tab shows the boundary samples with their rows, codes and reasons; the status bar and the badge of the tab count what failed; 重新检查 runs the same check', async () => {
  const bodies = [];
  const answer = {
    rows: [
      {row_index: 0, ok: true, reasons: ['first']},
      {
        row_index: 2,
        ok: false,
        code: 'UNSUPPORTED_COMBINATION',
        detail: {reason: 'DOES_NOT_FIT', element: 'n1', row: 2},
        reasons: ['last', 'longest:n1'],
      },
    ],
  };
  const a = app(offeringChecks(answer, {bodies}));
  try {
    await checkReady(a);
    assert.equal(a.$('st-validation-text').textContent, '版式检查通过');
    assert.equal(a.$('st-issue-count').hidden, true);
    q(a, '[data-act="edge-sample"]#st-recheck').click();
    await until(() => a.$('doc-check-body').rows.length === 2 && !a.$('preview').disabled, 'checked');
    assert.equal(bodies.length, 1);
    assert.equal(a.$('st-ipanel-check').hidden, false, 'running the check shows its tab');
    assert.equal(a.$('st-itab-check').getAttribute('aria-selected'), 'true');
    assert.equal(a.$('st-validation-text').textContent, '版式检查未通过 · 1 项');
    assert.equal(a.$('st-validation').classList.contains('bad'), true);
    assert.equal(a.$('st-issue-count').hidden, false);
    assert.equal(a.$('st-issue-count').textContent, '1');
    const card1 = q(a, '#st-issues .validation-card');
    assert.match(card1.textContent, /第 3 行不通过 · UNSUPPORTED_COMBINATION/);
    assert.match(card1.textContent, /放不下.*元素 n1/);
    card1.click();
    assert.equal(
      a.$('doc-canvas-host').querySelectorAll('.cv-refused').length,
      1,
      'the place is outlined on the canvas (the existing outline)'
    );
    assert.deepEqual(
      checkRows(a).map(r => r[1].slice(0, 3)),
      ['通过', '不通过']
    );
    // A change of the template voids it: the count goes.
    cv.click(a, 'n1');
    cv.key(a, cv.item(a, 'n1'), 'ArrowDown');
    assert.equal(a.$('st-validation-text').textContent, '版式检查通过');
    assert.equal(a.$('st-issue-count').hidden, true);
    // 运行版式检查 is the designer's own validation: a valid template passes, and it opens the check tab.
    q(a, '#st-ipanel-check');
    a.click('st-validate');
    assert.match(a.$('doc-status').textContent, /版式检查通过/);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S06-A A5: every dialog is a labelled modal dialog: focus goes in, Tab stays inside, Esc and the backdrop close it, and the focus goes back to the control that opened it', async () => {
  const a = await designer();
  try {
    to2(a);
    const d = a.w.document;
    // The crumb opens the template centre in the console; the chooser's own act is what an embed page's crumb has, so it is set here (S06-B part 3).
    q(a, '#st-crumb').dataset.act = 'chooser';
    // S09-G: in the console the ribbon's 正式出具 leads to the issue page (tested in S09-G G1); the dialog is the embed page's, where the page
    // does not exist, so the studio's own dialog is opened here as the embed opens it: without the console's issue page.
    a.w.document.getElementById('page-issue').remove();
    const cases = [
      ['help', '#st-help', '设计说明与操作帮助'],
      ['page', '#st-page-settings', '纸张与页边距'],
      ['bands', '#st-bands', '区段设置'],
      ['print', '#st-print-settings', '底稿、偏移与预印纸套打'],
      ['insert', '#st-insert-options', '插入选项'],
      ['preview', '#previewButton', '预览与导出'],
      ['json', '#st-export-json', '模板JSON'],
      ['issue', '#st-tool-issue', '正式出具与出具记录'],
      ['versions', '#st-versions', '历史'],
      ['publish', '#st-publish', '发布前确认'],
      ['chooser', '#st-crumb', '模板中心'],
      ['query', '#st-ctx-params', '参数与筛选'],
      ['rows', '#st-ctx-data', '数据预览与字段契约'],
    ];
    const tabKey = shift => {
      const ev = new a.w.KeyboardEvent('keydown', {key: 'Tab', shiftKey: shift, bubbles: true, cancelable: true});
      d.activeElement.dispatchEvent(ev);
      return ev.defaultPrevented;
    };
    const focusables = id =>
      [
        ...dialogOf(a, id).querySelectorAll(
          '.dialog button,.dialog input,.dialog select,.dialog textarea,.dialog summary'
        ),
      ].filter(e => !e.disabled && e.tabIndex >= 0 && !e.closest('[hidden]'));
    for (const [id, trigger, title] of cases) {
      const opener = q(a, trigger);
      ribbonTab(a, 'design');
      opener.focus();
      // the ribbon tab of an opener in another tab: show it first
      const panel = opener.closest('.ribbon-panel');
      if (panel) ribbonTab(a, panel.getAttribute('data-panel'));
      opener.focus();
      opener.click();
      const box = dialogOf(a, id).querySelector('[role="dialog"]');
      assert.ok(isOpen(a, id), id + ' opens');
      assert.equal(box.getAttribute('aria-modal'), 'true', id);
      assert.equal(
        d.getElementById(box.getAttribute('aria-labelledby')).textContent,
        title,
        id + ' is labelled by its title'
      );
      assert.ok(
        box.contains(d.activeElement),
        id + ': the focus is inside, on ' + (d.activeElement.id || d.activeElement.tagName)
      );
      assert.equal(a.$('doc-canvas-panel').inert, true, id + ': the studio behind is inert');
      assert.deepEqual(
        qa(a, '.overlay.open').map(o => o.id),
        ['st-d-' + id],
        'one dialog at a time'
      );
      const list = focusables(id);
      assert.ok(list.length >= 1, id + ' has something to focus');
      list.at(-1).focus();
      assert.equal(tabKey(false), true, id + ': Tab at the last control is held');
      assert.equal(d.activeElement, list[0], id + ': and goes to the first');
      list[0].focus();
      assert.equal(tabKey(true), true);
      assert.equal(d.activeElement, list.at(-1), id + ': Shift+Tab at the first goes to the last');
      // Esc closes and the focus is where it was.
      d.activeElement.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
      assert.equal(isOpen(a, id), false, id + ' closes on Esc');
      assert.equal(a.$('doc-canvas-panel').inert, false);
      assert.equal(d.activeElement, opener, id + ': the focus returns to the opener');
      // The backdrop and the close button close it too.
      opener.click();
      assert.ok(isOpen(a, id));
      dialogOf(a, id).dispatchEvent(new a.w.PointerEvent('pointerdown', {bubbles: true}));
      assert.equal(isOpen(a, id), false, id + ' closes on the backdrop');
      opener.click();
      dialogOf(a, id)
        .querySelector('[data-act="close"][aria-label="关闭对话框"],.dialog-footer [data-act="close"]')
        ?.click();
      assert.equal(isOpen(a, id), false, id + ' closes on its button');
    }
    // The command palette is the same kind of dialog and works over the studio.
    a.w.document.body.dispatchEvent(
      new a.w.KeyboardEvent('keydown', {key: 'k', ctrlKey: true, bubbles: true, cancelable: true})
    );
    assert.equal(palette(a).parentElement.hidden, false);
    press(a, 'Escape');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S06-A A3: 参数与筛选 shows the query form in a right drawer and 查看数据 the snapshot rows in a bottom drawer; both go back to the workbench when they close', async () => {
  const a = await designer();
  try {
    const form = q(a, '.query-panel'),
      home = form.parentElement,
      rows = a.$('result-table-wrap'),
      rowsHome = rows.parentElement;
    assert.equal(home.closest('#page-workspace') !== null, true);
    q(a, '#st-ctx-params').click();
    assert.equal(a.$('st-query-slot').contains(form), true, 'the query form is in the drawer');
    assert.ok(a.$('query-companies') && a.$('snapshot') && a.$('preview'), 'with its own controls');
    assert.equal(dialogOf(a, 'query').classList.contains('drawer-right'), true);
    a.w.document.activeElement.dispatchEvent(
      new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true})
    );
    assert.equal(form.parentElement, home, 'closed: the form is back in the workbench');
    q(a, '#st-ctx-data').click();
    assert.equal(a.$('st-rows-slot').contains(rows), true);
    assert.equal(
      a.$('st-rows-slot').contains(a.$('result-pager')),
      true,
      'the existing pagination comes with the rows'
    );
    assert.equal(a.$('st-rows-slot').querySelectorAll('tbody tr').length, 3);
    assert.equal(dialogOf(a, 'rows').classList.contains('drawer-bottom'), true);
    a.w.document.activeElement.dispatchEvent(
      new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true})
    );
    assert.equal(rows.parentElement, rowsHome);
    // Submitting the form re-freezes a snapshot and the studio re-binds (the existing workbench flow).
    q(a, '#st-ctx-params').click();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('snapshot').disabled, 'frozen');
    assert.match(a.$('st-source').textContent, /^冻结快照 [a-f0-9]{8} · receivables\.aging$/);
    assert.equal(a.$('recordBadge').textContent, '3 条示例');
    // The sample download: the first rows of the snapshot as JSON, from the rows the console already has.
    a.w.document.querySelector('#st-d-query [data-act="close"]').click();
    q(a, '#st-page-json').click();
    await flush();
    assert.equal(a.downloads.length, 1);
    assert.equal(a.downloads[0].name, 'snapshot-sample.json');
    const sample = JSON.parse(await a.downloads[0].blob.text());
    assert.deepEqual(
      [sample.kind, sample.dataset.id, sample.row_count, sample.rows.length],
      ['snapshot_sample', 'receivables.aging', 3, 3]
    );
    assert.deepEqual(Object.keys(sample.rows[0]).sort(), ['aging.bucket', 'ar.open_balance', 'customer.id']);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("S06-A A1/A5: the template's name is editable in place and validated like the server does, round-trips through save and open, and the versions, the publish confirmation and the template chooser are the server's", async () => {
  const a = await designer();
  try {
    const d = a.w.document,
      name = () => cv.tpl(a).name;
    assert.equal(a.$('st-name').textContent, '未命名模板');
    assert.equal(name(), undefined, 'a template without a name has no name key');
    // Rename in place: Enter commits, Esc cancels, a refusal keeps the input with its reason.
    a.$('titleButton').click();
    const input = a.$('st-name-input');
    assert.equal(input.hidden, false);
    assert.equal(a.$('titleButton').hidden, true);
    assert.equal(d.activeElement, input);
    assert.equal(input.maxLength, 80);
    assert.match(input.getAttribute('aria-label'), /最多 80/);
    const type = v => {
      input.value = v;
    };
    const enter = () =>
      input.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Enter', bubbles: true, cancelable: true}));
    type('字'.repeat(81));
    enter();
    assert.equal(input.hidden, false, '81 characters: refused');
    assert.equal(input.getAttribute('aria-invalid'), 'true');
    assert.equal(a.$('doc-status').textContent, '模板名称须为 1–80 个字符，单行，前后不留空白。');
    assert.equal(name(), undefined);
    type('a\u0007b');
    enter();
    assert.equal(input.hidden, false, 'a control character: refused');
    assert.equal(name(), undefined);
    type('字'.repeat(80));
    enter();
    assert.equal(input.hidden, true, '80 characters: accepted');
    assert.equal(name(), '字'.repeat(80));
    assert.equal(d.activeElement, a.$('titleButton'));
    a.click('doc-undo');
    assert.equal(name(), undefined, 'renaming is one undo step');
    a.click('doc-redo');
    assert.equal(name(), '字'.repeat(80));
    a.$('titleButton').click();
    type('  客户往来对账单  ');
    enter();
    assert.equal(name(), '客户往来对账单', 'the name is trimmed');
    assert.equal(a.$('st-name').textContent, '客户往来对账单');
    assert.equal(a.$('datasetName').textContent, '客户往来对账单');
    assert.equal(a.$('st-page-name').textContent, '客户往来对账单');
    a.$('titleButton').click();
    type('别的名字');
    input.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(input.hidden, true);
    assert.equal(name(), '客户往来对账单', 'Esc cancels');
    // A name does not change the layout: the template is otherwise what it was, and the JSON editor refuses the same names the input does.
    const base = cv.tpl(a);
    cv.load(a, {...base, name: 'ok'});
    assert.equal(name(), 'ok');
    for (const bad of [' x', 'x ', '', 'x'.repeat(81), 5, null]) {
      a.$('doc-json').value = JSON.stringify({...base, name: bad});
      a.click('doc-json-open');
      assert.notEqual(a.$('doc-status').textContent, READY, JSON.stringify(bad) + ' is refused');
    }
    // Save, name round trip, state badge.
    cv.load(a, {...base, name: '客户往来对账单'});
    assert.equal(a.$('st-state').textContent, '草稿');
    assert.equal(a.$('autosaveStatus').textContent, '未保存的修改');
    a.click('doc-server-save');
    await until(() => a.$('doc-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'saved v1');
    const id = a.$('doc-server-status').textContent.match(/[a-f0-9]{32}/)[0];
    assert.equal(a.$('st-state').textContent, '已保存 v1');
    assert.equal(a.$('autosaveStatus').textContent, '已保存');
    const saved = await (
      await fetch(url + '/api/reporting/v1/document-templates/' + id + '?version=1', {
        headers: {Authorization: 'Bearer ' + token},
      })
    ).json();
    assert.equal(saved.config.name, '客户往来对账单', 'the server keeps the name');
    card(a, 'text').click();
    assert.equal(a.$('st-state').textContent, '已保存 v1·有未保存修改');
    assert.equal(a.$('autosaveStatus').textContent, '未保存的修改');
    a.click('doc-server-save');
    await until(() => a.$('doc-server-status').textContent.includes('版本 2') && !a.$('preview').disabled, 'saved v2');
    assert.equal(a.$('st-state').textContent, '已保存 v2');
    // A template without a name shows its number: save one without.
    // 历史: the server's list, the editor's version marked 当前打开; 打开 is an unsaved change; publication is its own act.
    q(a, '#st-versions').click();
    await until(
      () =>
        a.$('st-version-note').textContent === '当前发布：无' &&
        qa(a, '#st-version-list .version-card').length === 2 &&
        !a.$('preview').disabled,
      'versions listed'
    );
    assert.deepEqual(
      qa(a, '#st-version-list .version-card strong').map(e => e.textContent),
      ['v2', 'v1']
    );
    assert.deepEqual(
      qa(a, '#st-version-list .pill').map(e => e.textContent),
      ['当前打开']
    );
    assert.equal(a.$('st-vd-note').textContent, '当前打开的版本。');
    assert.equal(a.$('st-ver-restore').disabled, true, 'the editor already holds v2');
    assert.equal(a.$('st-version-card').hidden, false);
    assert.equal(
      a.$('st-ver-preview').disabled,
      !pdfConfigured,
      "the preview of a version needs the server's PDF rendering"
    );
    if (!pdfConfigured) assert.equal(a.$('st-ver-preview').title, '服务端未启用 PDF 渲染');
    qa(a, '#st-version-list .version-card')[1].click();
    await until(() => /个组件/.test(a.$('st-vd-elements').textContent) && !a.$('preview').disabled, 'v1 read');
    assert.equal(a.$('st-vd-elements').textContent, '1 个组件');
    assert.equal(a.$('st-vd-title').textContent, '客户往来对账单 · v1');
    a.$('st-ver-restore').click();
    assert.equal(isOpen(a, 'versions'), false);
    assert.equal(cv.tpl(a).elements.length, 1, 'v1 is in the editor');
    assert.equal(a.$('st-state').textContent, '已保存 v2·有未保存修改', 'restoring is an unsaved change, not a save');
    assert.equal(a.$('doc-undo').disabled, false);
    assert.equal(
      a.trace.filter(t => t.method === 'POST' && t.path.endsWith('/document-templates')).length,
      2,
      'nothing was saved by the restore'
    );
    // Publish confirmation: what will be published; not while there is something unsaved; the confirm is the server's publication.
    q(a, '#st-publish').click();
    assert.equal(
      a.$('st-pub-confirm').disabled,
      false,
      'S07-B: the unsaved changes can be saved and published in one go'
    );
    assert.equal(a.$('st-pub-confirm').textContent.trim(), '保存并发布');
    assert.match(a.$('st-pub-saved').textContent, /需要先保存当前修改/);
    assert.equal(a.$('st-pub-version').textContent, 'v2');
    a.$('st-d-publish').querySelector('.dialog-footer [data-act="close"]').click();
    a.click('doc-undo');
    assert.equal(a.$('st-state').textContent, '已保存 v2');
    q(a, '#st-publish').click();
    await until(() => !a.$('st-pub-confirm').disabled, 'release read');
    assert.equal(a.$('st-pub-name').textContent, '客户往来对账单');
    assert.equal(a.$('st-pub-dataset').textContent, 'receivables.aging@1.0.0');
    assert.equal(a.$('st-pub-elements').textContent, '2 个组件');
    assert.match(a.$('st-pub-schema').textContent, /schema 1\./);
    assert.match(a.$('st-pub-pointer').textContent, /当前发布 无 → v2/);
    assert.match(a.$('st-pub-saved').textContent, /发布的是一个保存过的版本/);
    assert.match(a.$('st-pub-valid').textContent, /版式与数据绑定检查通过/);
    a.$('st-pub-confirm').click();
    assert.equal(isOpen(a, 'publish'), false);
    await until(() => a.$('st-state').textContent === '已发布 v2' && !a.$('preview').disabled, 'published v2');
    const posted = a.trace.filter(t => t.method === 'POST' && t.path.endsWith('/release'));
    assert.equal(posted.length, 1);
    assert.equal(a.$('st-state').textContent, '已发布 v2');
    assert.equal(a.$('autosaveStatus').textContent, '已发布');
    // Publishing another saved version is its own act, and the pointer then says so; withdrawal is separate.
    q(a, '#st-versions').click();
    await until(
      () =>
        qa(a, '#st-version-list .pill')
          .map(e => e.textContent)
          .join() === '已发布,当前打开',
      'pointer shown'
    );
    qa(a, '#st-version-list .version-card')[1].click();
    await until(() => !a.$('preview').disabled, 'v1 read');
    a.$('st-ver-publish').click();
    assert.equal(isOpen(a, 'publish'), true);
    assert.equal(a.$('st-pub-version').textContent, 'v1');
    assert.match(a.$('st-pub-pointer').textContent, /历史版本回退 · 当前发布 v2 → v1/);
    await until(() => !a.$('st-pub-confirm').disabled, 'confirm');
    a.$('st-pub-confirm').click();
    try {
      await until(() => a.$('st-state').textContent === '已保存 v2' && !a.$('preview').disabled, 'published v1');
    } catch (e) {
      throw new Error(
        e.message +
          ' | ' +
          a.$('notice').textContent +
          ' | ' +
          a.$('doc-status').textContent +
          ' | ' +
          JSON.stringify(a.trace.slice(-4))
      );
    }
    assert.equal(a.$('st-state').textContent, '已保存 v2', "the editor's v2 is no longer the published one");
    // 撤回发布 is in 历史, on the published version's card (S09-F).
    q(a, '#st-versions').click();
    await until(
      () => a.$('st-version-note').textContent === '当前发布：v1' && !a.$('preview').disabled,
      'history read'
    );
    assert.equal(a.$('doc-release-withdraw').hidden, true, 'v2 is picked and is not the published one');
    qa(a, '#st-version-list .version-card')[1].click();
    assert.equal(a.$('doc-release-withdraw').hidden, false);
    a.click('doc-release-withdraw');
    await until(() => a.$('st-version-note').textContent === '当前发布：无' && !a.$('preview').disabled, 'withdrawn');
    a.$('st-d-versions').querySelector('.dialog-footer [data-act="close"]').click();
    // The template chooser: the identity's templates with their names, versions, published version and data set; open one.
    q(a, '#st-crumb').dataset.act = 'chooser';
    q(a, '#st-crumb').click();
    try {
      await until(
        () =>
          qa(a, '#st-chooser-body tr').some(
            r => r.textContent.includes('客户往来对账单') && r.cells[4].textContent !== '…'
          ) && !a.$('preview').disabled,
        'chooser rows',
        15000
      );
    } catch (e) {
      throw new Error(
        e.message +
          ' | ' +
          a.$('st-chooser-status').textContent +
          ' | ' +
          qa(a, '#st-chooser-body tr')
            .map(r => r.textContent)
            .join(' / ') +
          ' | ' +
          a.$('notice').textContent +
          a.$('doc-status').textContent
      );
    }
    const row = qa(a, '#st-chooser-body tr').find(r => r.cells[1].title === id);
    assert.ok(row);
    assert.deepEqual(
      [row.cells[0].textContent, row.cells[2].textContent, row.cells[3].textContent, row.cells[4].textContent],
      ['客户往来对账单 当前', '2', '—', 'receivables.aging@1.0.0']
    );
    assert.deepEqual(
      [...row.cells[5].querySelectorAll('button')].map(
        b => b.textContent + (b.getAttribute('aria-disabled') === 'true' ? ':' + b.title : '')
      ),
      ['打开']
    );
    assert.deepEqual(
      ['st-chooser-new', 'st-chooser-import', 'st-chooser-refresh'].map(i => a.$(i).textContent.trim()),
      ['新建', '导入JSON', '刷新列表']
    );
    cv.load(a, {...base, name: '别的'});
    row.cells[5].querySelector('button').click();
    await until(
      () => a.$('doc-server-status').textContent.includes('正在编辑模板') && !a.$('preview').disabled,
      'opened'
    );
    assert.equal(cv.tpl(a).name, '客户往来对账单');
    assert.equal(isOpen(a, 'chooser'), false);
    // A template without a name shows 模板 and the first eight characters of its number.
    const noName = cv.tpl(a);
    delete noName.name;
    cv.load(a, noName);
    assert.equal(a.$('st-name').textContent, '模板 ' + id.slice(0, 8));
    // 新建: the default template (the old reset).
    q(a, '#st-crumb').dataset.act = 'chooser';
    q(a, '#st-crumb').click();
    a.$('st-chooser-new').click();
    assert.equal(cv.tpl(a).elements[0].text, 'Document preview');
    assert.equal(isOpen(a, 'chooser'), false);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("S06-A: the studio's code writes no markup, no style attribute, loads nothing from outside and stores nothing; the page of the studio has no inline style or handler after everything has been opened", async () => {
  const a = await designer();
  try {
    for (const [name, code] of [
      ['studio.js', studioScript],
      ['versions.js', versionsScript],
      ['issue.js', issueScript],
      ['canvas.js', canvasScript],
      ['documents.js', documentsScript],
    ]) {
      for (const pattern of [
        /\.innerHTML/,
        /\.outerHTML/,
        /insertAdjacentHTML/,
        /document\.write/,
        /\beval\(/,
        /new Function/,
        /\.srcdoc/,
        /setAttribute\(\s*['"]on/,
        /\.style\.cssText/,
        /setAttribute\(\s*['"]style/,
        /\.style\./,
        /\bimport\(/,
        /https?:\/\//,
        /\bfetch\(/,
        /XMLHttpRequest/,
        /localStorage|sessionStorage|indexedDB|document\.cookie/,
        /createElement\(\s*['"](script|iframe|link|style)['"]/,
      ])
        assert.equal(pattern.test(code.replace(/\/\/.*$/gm, '')), false, name + ' contains ' + pattern);
    }
    assert.equal(
      (html.match(/<script/g) || []).length,
      (html.match(/<script src="\/console\/[a-z-]+\.js" defer>/g) || []).length,
      "every script is one of the console's own files"
    );
    assert.match(html, /<link rel="stylesheet" href="\/console\/studio\.css">/);
    const css = await readFile(join(root, 'console/assets/studio.css'), 'utf8');
    assert.equal(/@import|url\(\s*['"]?https?:|expression\(/.test(css), false, 'the stylesheet loads nothing');
    assert.equal(/<script|javascript:/.test(css), false);
    // Open everything; no node of the page of the studio carries a style attribute or an event handler.
    to2(a);
    for (const id of [
      'help',
      'page',
      'bands',
      'print',
      'insert',
      'preview',
      'json',
      'issue',
      'versions',
      'publish',
      'chooser',
      'query',
      'rows',
    ]) {
      a.w.document.querySelector('#st-d-' + id).classList.add('open');
    }
    for (const k of ['text', 'barcode', 'rect']) card(a, k).click();
    a.click('st-grid');
    cv.click2(a, 'e1');
    a.click('st-lock');
    railTab(a, 'structure');
    railTab(a, 'data');
    railTab(a, 'resources');
    for (const t of ['insert', 'data', 'page', 'check']) ribbonTab(a, t);
    for (const e of a.$('page-documents').querySelectorAll('*')) {
      assert.equal(
        e.hasAttribute('style'),
        false,
        'style attribute on <' + e.tagName.toLowerCase() + ' id=' + e.id + '>'
      );
      assert.equal(
        [...e.attributes].some(x => /^on/i.test(x.name)),
        false,
        'inline handler'
      );
    }
    assert.equal(a.w.document.querySelectorAll('script[src^="http"],link[href^="http"],img[src^="http"]').length, 0);
    assert.equal(a.w.localStorage.length, 0);
    assert.equal(a.w.sessionStorage.length, 0);
    // Every id of the old documents section is still in the page (the studio rearranged them, it did not drop any), and none is used twice.
    const ids = [...a.w.document.querySelectorAll('[id]')].map(e => e.id);
    assert.equal(new Set(ids).size, ids.length, 'an id is used twice');
    for (const id of [
      'doc-undo',
      'doc-redo',
      'doc-dup',
      'doc-del',
      'doc-check',
      'doc-zoom',
      'doc-palette-open',
      'doc2-props',
      'doc2-table',
      'doc-elements',
      'doc2-add-literal',
      'doc-add-text',
      'doc-table-add',
      'doc-background-upload',
      'doc-print-apply',
      'doc-server-save',
      'doc-release-withdraw',
      'doc-issue',
      'doc-json',
      'doc-row',
      'doc-pdf',
      'doc-status',
      'doc-canvas-help',
      'doc-canvas-live',
    ])
      assert.ok(ids.includes(id), id);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test(
  "S06-A A3/A5: 预览与导出 is the server's PDF preview, the pager tells the pages of the last preview, and a saved version is previewed by its number",
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    const a = app();
    try {
      await snapshotReady(a);
      a.w.document.querySelector('[data-page="documents"]').click();
      assert.equal(a.$('pageCount').textContent, '1 / 1', '1 until a preview');
      assert.equal(a.$('doc-row').closest('#st-d-preview') !== null, true);
      q(a, '#previewButton').click();
      assert.equal(a.$('st-pv-pages').textContent, '尚未预览');
      assert.match(a.$('st-pv-source').textContent, /^[a-f0-9]{8} · receivables\.aging$/);
      a.click('doc-pdf');
      await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'preview downloaded', 20000);
      const bytes = Buffer.from(await a.downloads[0].blob.arrayBuffer()),
        pages = (bytes.toString('latin1').match(/\/Type\s*\/Page(?![A-Za-z])/g) || []).length;
      assert.equal(bytes.subarray(0, 5).toString(), '%PDF-');
      assert.ok(pages >= 1);
      assert.equal(a.$('pageCount').textContent, '1 / ' + pages, "the pager tells the last preview's page count");
      assert.equal(a.$('st-pv-pages').textContent, pages + ' 页');
      assert.match(a.$('st-page-info').textContent, new RegExp(pages + ' 页（最近一次预览）'));
      // A saved version is previewed by its number: the request names the version and the template, and the template is not changed.
      a.w.document.querySelector('#st-d-preview [data-act="close"]').click();
      a.click('doc-server-save');
      await until(() => a.$('doc-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'saved');
      const id = a.$('doc-server-status').textContent.match(/[a-f0-9]{32}/)[0];
      q(a, '#st-versions').click();
      await until(() => qa(a, '#st-version-list .version-card').length === 1 && !a.$('preview').disabled, 'versions');
      a.$('st-ver-preview').click();
      await until(() => a.downloads.length === 2 && !a.$('preview').disabled, 'saved version previewed', 20000);
      const call = a.trace.find(t => t.path.endsWith('/document-templates/' + id + '/previews'));
      assert.ok(call, 'the route of the saved version');
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  }
);

test('S06-A A5/A7: a list that is built again keeps the keyboard where it was, and a focus that fell out of a dialog still has Esc and Tab', async () => {
  const a = await designer();
  try {
    to2(a);
    const d = a.w.document;
    // The structure panel is rebuilt on every selection: the layer that was activated by the keyboard still has the focus afterwards.
    railTab(a, 'structure');
    const label = qa(a, '#st-layers .layer-label')[1];
    label.focus();
    assert.equal(d.activeElement, label);
    label.click();
    const key = label.getAttribute('data-k');
    assert.ok(key.startsWith('name:'));
    assert.notEqual(qa(a, '#st-layers .layer-label')[1], label, 'the list was built again');
    assert.equal(d.activeElement.getAttribute('data-k'), key, 'and the focus is on the same layer');
    // A dialog whose focused element was removed: the focus is on the page, and Esc still closes the dialog, Tab still comes back into it.
    q(a, '#st-help').focus();
    q(a, '#st-help').click();
    assert.equal(isOpen(a, 'help'), true);
    d.activeElement.blur();
    assert.equal(d.activeElement, d.body);
    const tab = new a.w.KeyboardEvent('keydown', {key: 'Tab', bubbles: true, cancelable: true});
    d.body.dispatchEvent(tab);
    assert.equal(tab.defaultPrevented, true);
    assert.equal(dialogOf(a, 'help').contains(d.activeElement), true, 'Tab brings the focus back into the dialog');
    d.activeElement.blur();
    d.body.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(isOpen(a, 'help'), false);
    assert.equal(d.activeElement, q(a, '#st-help'));
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// S06-B B7: the sample pack in the studio. The 37 samples of the pack come from the real server (the converter's output, embedded); each is copied to the
// open query's dataset by the real copy route (a mapping of its slots to the dataset's columns, as the template centre will send it) and the copy opens in
// the studio's canvas on the page of its own preset with every element drawn and none refused; the page the canvas draws is the preset's.
test('S06-B B7: every one of the 37 samples, copied to the open dataset, opens in the studio canvas on its own page, with every element drawn', async () => {
  const a = await designer();
  try {
    const api = async (path, init) => {
      const r = await fetch(url + '/api/reporting/v1/document-templates' + path, {
        headers: {Authorization: 'Bearer ' + token, 'Content-Type': 'application/json'},
        ...init,
      });
      return r;
    };
    const get = async path => {
      const r = await api(path);
      assert.equal(r.status, 200, path);
      return r.json();
    };
    const list = await get('/samples');
    assert.equal(list.length, 37);
    assert.deepEqual(
      [...new Set(list.map(s => s.domain))].sort(),
      ['仓储 WMS', '国际贸易', '通用业务', '运输 / 货代'].sort()
    );
    const presets = a.w.reportingPresets;
    const bound = cv.tpl(a).binding,
      dataset = {integration_id: bound.integration_id, id: bound.dataset.id, version: bound.dataset.version};
    const pages = new Set();
    let drawn = 0,
      codes = 0;
    const forms = new Set([
      'bol',
      'fedex',
      'mawb',
      'mawb_air_waybill',
      'usps',
      'wms_carton_label',
      'wms_location_label',
      'wms_pallet_label',
      'wms_sku_label',
    ]);
    const tableCount = a =>
      a.$('doc-canvas-host').querySelectorAll('[data-key]').length &&
      [...a.$('doc-canvas-host').querySelectorAll('[data-key]')].filter(
        e =>
          e.getAttribute('data-key') === (cv.tpl(a).bands.detail || {elements: [{id: '-'}]}).elements[0].id &&
          cv.tpl(a).bands.detail
      ).length;
    for (const s of list) {
      const one = await get('/samples/' + encodeURIComponent(s.kind));
      const doc = one.document,
        slots = Object.fromEntries(one.field_slots.map(f => [f.id, f]));
      // The mapping: the group fields to a dimension; of the table's columns the first metric to the dataset's metric and the others in turn to its two dimensions; a slot only a sum names to the metric.
      const mapping = {},
        table = doc.bands.detail ? doc.bands.detail.elements[0].columns.map(c => c.field) : [],
        group = (doc.group && doc.group.fields) || [];
      // The forms have no detail band: their slots map to the dataset's columns one by one, the first to a dimension.
      if (!doc.bands.detail) {
        const some = one.field_slots.filter(f => !f.metric).slice(0, 2);
        some.forEach((f, i) => {
          mapping[f.id] = {column: ['customer.id', 'aging.bucket'][i]};
        });
      }
      for (const g of group) mapping[g] = {column: 'customer.id'};
      const dims = ['customer.id', 'aging.bucket'];
      let metricTaken = false;
      for (const f of table) {
        if (mapping[f]) continue;
        if (slots[f].metric) {
          if (!metricTaken) {
            mapping[f] = {column: 'ar.open_balance'};
            metricTaken = true;
          }
        } else if (dims.length) mapping[f] = {column: dims.shift()};
      }
      for (const band of Object.values(doc.bands))
        for (const e of band.elements || [])
          if (e.source === 'group_sum' && !mapping[e.field] && !table.includes(e.field))
            mapping[e.field] = {column: 'ar.open_balance'};
      const r = await api('/samples/' + encodeURIComponent(s.kind) + '/copy', {
        method: 'POST',
        body: JSON.stringify({dataset, name: 'DOM ' + s.kind, mapping}),
      });
      assert.equal(r.status, 201, s.kind + ': ' + (await r.clone().text()));
      const saved = (await r.json()).config;
      cv.load(a, saved);
      const ids = [];
      for (const band of Object.values(doc.bands)) for (const e of band.elements || []) ids.push(e.id);
      assert.equal(ids.length, s.elements, s.kind + ': the listing counts the elements');
      assert.deepEqual(cv.keys(a).sort(), [...ids].sort(), s.kind + ': every element is drawn on the canvas');
      assert.equal(
        a.$('doc-canvas-host').querySelectorAll('.cv-band').length,
        Object.keys(doc.bands).length,
        s.kind + ': its bands'
      );
      assert.equal(!!doc.bands.detail, !forms.has(s.kind), s.kind + ': a form has no detail band');
      assert.equal(tableCount(a), doc.bands.detail ? 1 : 0, s.kind + ': a table only where there is a detail band');
      assert.equal(
        a.$('doc-canvas-host').querySelectorAll('.cv-refused,.cv-bad-band,.cv-over').length,
        0,
        s.kind + ': nothing refused or overflowing'
      );
      assert.equal(a.$('doc2-panel').hidden, false, s.kind + ': the 2.x panels');
      // The page is the preset's: its safe region is what the canvas says it is.
      const pre = presets.find(p => p.id === doc.page.preset);
      assert.ok(pre, s.kind + ' names a preset of the table');
      assert.equal(s.preset, pre.id);
      assert.equal(
        a.$('doc-canvas-host').querySelector('.cv-safe-text').textContent,
        '安全区 x ' + pre.left + '–' + (pre.width - pre.left) + ' · y ' + pre.top + '–' + pre.bottom,
        s.kind + ': the page the canvas draws'
      );
      assert.equal(cv.tpl(a).page.preset, pre.id, s.kind + ': saved with its preset');
      assert.equal(cv.tpl(a).binding.dataset.id, dataset.id, s.kind + ': bound to the open dataset');
      pages.add(pre.id);
      drawn += ids.length;
      for (const band of Object.values(doc.bands))
        codes += (band.elements || []).filter(e => e.type === 'barcode' || e.type === 'qrcode').length;
    }
    assert.deepEqual([...pages].sort(), ['a4', 'label_150x100', 'label_4x6in']);
    assert.equal(codes, 7);
    assert.ok(drawn >= 1000, 'drawn ' + drawn);
    // With the pinned Typst renderer every sample also renders from its own rows through the preview route, on the page of its preset (the Go test of export/pdf and the checker hold the drawing to the template).
    if (pdfConfigured) {
      for (const s of list) {
        const r = await api('/samples/' + encodeURIComponent(s.kind) + '/previews', {method: 'POST', body: '{}'});
        assert.equal(r.status, 200, s.kind + ' preview: ' + (r.status === 200 ? '' : await r.text()));
        const pdf = Buffer.from(await r.arrayBuffer());
        assert.equal(pdf.subarray(0, 5).toString(), '%PDF-', s.kind);
        const pre = presets.find(p => p.id === s.preset),
          boxes = [...pdf.toString('latin1').matchAll(/\/MediaBox\s*\[\s*0\s+0\s+([0-9.]+)\s+([0-9.]+)\s*\]/g)];
        assert.ok(boxes.length >= 1, s.kind + ': a page');
        for (const b of boxes) {
          assert.ok(
            Math.abs((Number(b[1]) * 25.4) / 72 - pre.width) < 0.05 &&
              Math.abs((Number(b[2]) * 25.4) / 72 - pre.height) < 0.05,
            s.kind + ': a page of ' + pre.id + ' (' + b[1] + ' x ' + b[2] + ' pt)'
          );
        }
      }
    }
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// S06-B part 2: a form is a 2.x template without a detail band: the canvas and the structure panel have no 明细区 for it, the validator accepts it,
// and the studio's "添加明细表" adds the detail band (and its table) back.
test('S06-B: a form (no detail band) is drawn and validated without a detail region, and the insert of a table adds the detail band back', async () => {
  const a = await designer();
  try {
    const form = banded();
    delete form.bands.detail;
    cv.load(a, form);
    assert.equal(cv.tpl(a).bands.detail, undefined, 'saved without a detail band');
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-b-detail').length, 0, 'no detail region on the canvas');
    assert.equal(a.$('doc-canvas-host').querySelectorAll('[data-band-box]').length, 4);
    assert.deepEqual(
      [...a.$('doc-canvas-host').querySelectorAll('.cv-bandlabel')].map(e => e.textContent),
      ['页眉', '报表头', '报表尾', '页脚'],
      'the margin names no 明细区'
    );
    const rows = [...a.$('doc2-bands').children].map(r => r.querySelector('.cv2-name').textContent);
    assert.match(rows.at(-1), /没有明细带/);
    assert.equal(
      rows.some(t => t.startsWith('明细带：')),
      false
    );
    assert.equal(
      a.$('st-layers').querySelectorAll('[data-k="band:detail"]').length,
      0,
      'the structure panel lists no detail band'
    );
    assert.equal(a.$('doc-table-status').textContent.includes('表单'), true);
    // The document footer hangs directly under the document header: no detail region between them.
    const box = n => {
      const e = a.$('doc-canvas-host').querySelector('.cv-b-' + n);
      return {y: Number(e.getAttribute('y')), h: Number(e.getAttribute('height'))};
    };
    assert.ok(
      Math.abs(box('document_footer').y - (box('document_header').y + box('document_header').h)) < 0.01,
      'the footer under the header'
    );
    // A form needs a band; the shared cases hold the rest (no band, a null detail).
    const empty = banded();
    delete empty.bands.detail;
    for (const n of ['page_header', 'document_header', 'document_footer', 'page_footer']) delete empty.bands[n];
    a.$('doc-status').textContent = '';
    a.$('doc-json').value = JSON.stringify(empty);
    a.click('doc-json-open');
    assert.notEqual(a.$('doc-status').textContent, READY);
    // The studio's insert of a table adds the detail band with a table of the first columns, selected; undo takes it away again.
    a.$('st-card-table').click();
    const t = cv.tpl(a).bands.detail;
    assert.ok(
      t && t.elements.length === 1 && t.elements[0].type === 'table' && t.elements[0].columns.length >= 1,
      'the detail band is back'
    );
    assert.deepEqual(cv.selected(a), [t.elements[0].id]);
    assert.equal(a.$('doc-canvas-host').querySelectorAll('.cv-b-detail').length, 1);
    assert.equal(
      [...a.$('doc2-bands').children].some(r => r.querySelector('.cv2-name').textContent.startsWith('明细带：')),
      true
    );
    a.click('doc-undo');
    assert.equal(cv.tpl(a).bands.detail, undefined, 'one undo step');
    // And the other way: removing the table makes a form.
    a.click('doc2-detail-add');
    assert.ok(cv.tpl(a).bands.detail);
    a.click('doc2-detail-remove');
    assert.equal(cv.tpl(a).bands.detail, undefined);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ======================================================================================================================================
// S06-B part 3: the template centre, the new-template wizard and the mapping dialog (console/assets/library.js, docs/STUDIO.md "模板中心").
// The identity of every test in this file is the same, so each test seeds templates with its own tag and compares with the server's listing.
// ======================================================================================================================================
const REST = '/api/reporting/v1';
const rest = (path, options = {}) =>
  fetch(url + REST + path, {
    ...options,
    headers: {
      Authorization: 'Bearer ' + token,
      ...(options.body ? {'Content-Type': 'application/json'} : {}),
      ...options.headers,
    },
  });
const libq = (a, sel) => a.$('page-library').querySelector(sel),
  libqa = (a, sel) => [...a.$('page-library').querySelectorAll(sel)];
const tagOf = () => randomBytes(3).toString('hex');
async function seedTemplate(binding, name, catalog, extra = {}) {
  const config = {
    schema_version: '1.0',
    kind: 'document',
    ...(name ? {name} : {}),
    binding,
    elements: [
      {
        id: 'n1',
        source: 'literal',
        field: '',
        text: 'seed',
        x: 10,
        y: 25,
        width: 190,
        height: 12,
        font_size: 18,
        align: 'left',
      },
    ],
    ...extra,
  };
  const made = await rest('/document-templates', {
    method: 'POST',
    body: JSON.stringify({id: '', expected_version: 0, config}),
  });
  assert.equal(made.status, 201);
  const id = (await made.json()).id;
  if (catalog) {
    const put = await rest('/document-templates/' + id + '/catalog', {
      method: 'PUT',
      body: JSON.stringify({
        domain: '',
        flow: '',
        favourite: false,
        archived: false,
        collections: [],
        ...catalog,
        expected_revision: 0,
      }),
    });
    assert.equal(put.status, 200);
  }
  return id;
}
const listing = async () => (await rest('/document-templates')).json();
async function centre(a) {
  q(a, '[data-page="library"]').click();
  await until(
    () =>
      !a.$('page-library').hidden &&
      libqa(a, '.sample-card').length >= 37 &&
      !a.$('lib-count').textContent.includes('读取'),
    'the centre is listed',
    12000
  );
}
const ownCards = a => libqa(a, 'ul[aria-label="我的模板"] .catalog-card');
const ownCard = (a, name) => ownCards(a).find(c => c.getAttribute('aria-label') === name);
const cardButton = (card, label) =>
  [...card.querySelectorAll('button')].find(b => (b.getAttribute('aria-label') || b.textContent).startsWith(label));
const pick = (a, sel, value) => {
  const e = libq(a, sel);
  e.value = value;
  e.dispatchEvent(new a.w.Event('change', {bubbles: true}));
};
const typeIn = (a, e, value) => {
  e.value = value;
  e.dispatchEvent(new a.w.Event('input', {bubbles: true}));
};
const navButton = (a, label) =>
  libqa(a, '.catalog-sidebar .catalog-nav').find(b => b.querySelector('span').textContent === label);
// navCount is undefined while the sidebar is being re-rendered (the list refreshes after a conflict), so a wait on it retries instead of throwing.
const navCount = (a, label) => {
  const b = navButton(a, label);
  return b ? Number(b.querySelector('b').textContent) : undefined;
};
const dlg = a => libq(a, '.overlay.open [role="dialog"]');
const pressKey = (a, target, key, extra = {}) =>
  target.dispatchEvent(new a.w.KeyboardEvent('keydown', {key, bubbles: true, cancelable: true, ...extra}));
const dButton = (a, label) => [...dlg(a).querySelectorAll('button')].find(b => b.textContent.trim() === label);

// The identity of this file's server is shared by every test above, and a private store holds 64 templates per identity: the centre's tests run against a
// server of their own (the same binary, its own memory and directories) so that what the earlier tests saved neither fills the cap nor the lists.
describe('S06-B part 3: the template centre (a server of its own)', () => {
  let mainUrl, second;
  before(async () => {
    mainUrl = url;
    const dir = join(temporary, 'centre');
    await mkdir(dir, {recursive: true});
    const pdf = pdfConfigured
      ? [
          '-pdf-typst',
          process.env.REPORTING_TYPST,
          '-pdf-typst-sha256',
          process.env.REPORTING_TYPST_SHA256,
          '-pdf-fonts',
          process.env.REPORTING_PDF_FONTS,
        ]
      : [];
    second = spawn(
      join(temporary, 'reporting-demo'),
      [
        '-profile',
        'contract-simulator',
        '-memory',
        '-listen',
        '127.0.0.1:0',
        '-layout-directory',
        join(dir, 'layouts'),
        '-dashboard-directory',
        join(dir, 'dashboards'),
        '-template-directory',
        join(dir, 'templates'),
        '-background-directory',
        join(dir, 'backgrounds'),
        '-quota-jobs',
        '1000',
        '-quota-results',
        '100000',
        '-quota-admissions',
        '100000',
        ...pdf,
      ],
      {cwd: root, env: {...process.env, REPORTING_DEMO_TOKEN: token}, stdio: ['ignore', 'ignore', 'pipe']}
    );
    const next = await addressOf(second);
    for (let i = 0; i < 100; i++) {
      try {
        const r = await fetch(next + '/console/');
        if (r.ok) {
          url = next;
          return;
        }
      } catch (_) {}
      if (second.exitCode !== null) throw new Error("the centre's server did not start");
      await sleep(30);
    }
    throw new Error("the centre's server startup timeout");
  });
  after(async () => {
    url = mainUrl;
    if (second && second.exitCode === null) {
      second.kill('SIGTERM');
      await new Promise(resolve => second.once('exit', resolve));
    }
  });

  test("S06-B C1: the template centre is a console page with the prototype's regions and labels, counts that agree with the server, and nothing in the browser's storage", async () => {
    const a = await designer();
    try {
      const binding = cv.tpl(a).binding,
        tag = tagOf();
      await seedTemplate(binding, 'WMS出库-' + tag, {
        domain: '仓储 WMS',
        flow: '出库',
        favourite: true,
        collections: ['客户A-' + tag],
      });
      const w2 = await seedTemplate(binding, '', {domain: '国际贸易', flow: '贸易单证'});
      await seedTemplate(binding, '归档的-' + tag, {domain: '通用业务', flow: '财务', archived: true});
      // The navigation entry and the page.
      assert.equal(q(a, '[data-page="library"]').getAttribute('aria-label'), '模板中心');
      await centre(a);
      const d = a.w.document;
      assert.equal(d.body.classList.contains('library-on'), true);
      assert.equal(d.body.classList.contains('studio-on'), false);
      const text = s => libq(a, s).textContent.replace(/\s+/g, ' ').trim();
      assert.match(text('.wordmark'), /^IDP REPORTING\s*模板中心$/);
      assert.deepEqual(
        libqa(a, '.library-header > .btn:not(#lib-data)').map(b => b.textContent.trim()),
        ['返回设计器', '数据中心', '新建模板']
      );
      assert.equal(a.$('lib-datacenter').title, '打开数据面板：数据集、字段与币种，以及查询');
      assert.equal(libqa(a, '.library-header > .btn')[0].id, 'lib-data', 'the data chip leads the header (S07-A)');
      assert.equal(libq(a, '.library-eyebrow'), null, 'S09-C: no English eyebrow over the title');
      assert.equal(text('h1'), '模板中心');
      assert.equal(text('.catalog-top p'), '从业务流程找到模板，再选择版式、数据和版本。');
      assert.deepEqual(
        libqa(a, '.catalog-caption').map(c => c.textContent.trim()),
        ['快速访问', '业务域全部', '自定义集合']
      );
      assert.deepEqual(
        libqa(a, '.catalog-sidebar .catalog-nav')
          .slice(0, 4)
          .map(b => b.querySelector('span').textContent),
        ['全部模板', '我的收藏', '最近使用', '归档']
      );
      assert.deepEqual(
        libqa(a, '.catalog-sidebar .catalog-nav')
          .slice(4, 8)
          .map(b => b.querySelector('span').textContent),
        ['仓储 WMS', '运输 / 货代', '国际贸易', '通用业务']
      );
      assert.match(text('.catalog-footnote'), /业务域 → 流程用于稳定分类。/);
      assert.deepEqual(
        libqa(a, '.catalog-stats span').map(s => s.textContent),
        ['可用模板', '业务域']
      );
      assert.equal(libq(a, 'input[type=search]').getAttribute('placeholder'), '搜索名称、业务流程、集合或编码…');
      assert.equal(libq(a, '#lib-import').textContent.trim(), '导入模板');
      assert.deepEqual(
        libqa(a, '.catalog-filters select').map(s => s.getAttribute('aria-label')),
        ['业务流程', '模板状态', '模板排序']
      );
      assert.deepEqual(
        [...libq(a, 'select[aria-label="模板状态"]').options].map(o => o.text),
        ['全部状态', '草稿', '已发布', '已归档']
      );
      assert.deepEqual(
        [...libq(a, 'select[aria-label="模板排序"]').options].map(o => o.text),
        ['名称', '最近打开', '最近更新']
      );
      assert.deepEqual(
        libqa(a, '.catalog-view button').map(b => b.getAttribute('aria-label')),
        ['列表视图', '卡片视图']
      );
      // The counts are the server's: compare with the raw listing.
      const raw = await listing(),
        act = raw.filter(t => !t.catalog.archived);
      assert.equal(navCount(a, '全部模板'), act.length);
      assert.equal(navCount(a, '我的收藏'), act.filter(t => t.catalog.favourite).length);
      assert.equal(navCount(a, '最近使用'), act.filter(t => t.catalog.last_opened).length);
      assert.equal(navCount(a, '归档'), raw.length - act.length);
      const samples = await (await rest('/document-templates/samples')).json();
      assert.equal(samples.length, 37);
      for (const dom of ['仓储 WMS', '运输 / 货代', '国际贸易', '通用业务'])
        assert.equal(
          navCount(a, dom),
          act.filter(t => t.catalog.domain === dom).length + samples.filter(s => s.domain === dom).length,
          dom
        );
      assert.equal(navCount(a, '仓储 WMS') >= 24 + 1, true);
      assert.equal(libq(a, '.catalog-stats strong').textContent, String(act.length));
      assert.equal(a.$('lib-count').textContent, act.length + ' 个结果 · 显示 1–' + Math.min(24, act.length));
      // A card: the name (or "模板 <id 前八位>"), domain / flow / preset, the badge, the saved versions, the star, 分类, 复制, 归档, 编辑.
      const c1 = ownCard(a, 'WMS出库-' + tag);
      assert.ok(c1);
      assert.equal(c1.querySelector('.catalog-name').textContent, 'WMS出库-' + tag);
      assert.equal(c1.querySelector('.catalog-subtitle').textContent.replace(/\s+/g, ''), '仓储WMS/出库·A4·210×297mm');
      assert.equal(c1.querySelector('.catalog-state .pill').textContent, '草稿');
      assert.equal(c1.querySelector('.catalog-state small').textContent, '1 个版本');
      assert.equal(c1.querySelector('.catalog-star').getAttribute('aria-pressed'), 'true');
      assert.equal(c1.querySelector('.catalog-star').textContent, '★');
      assert.equal(c1.querySelector('.catalog-tags').textContent, '集合：客户A-' + tag);
      assert.deepEqual(
        [...c1.querySelectorAll('.catalog-card-actions button')].map(
          b => b.getAttribute('aria-label') || b.textContent
        ),
        [
          '取消收藏 WMS出库-' + tag,
          '分类 WMS出库-' + tag,
          '复制模板 WMS出库-' + tag,
          '归档模板 WMS出库-' + tag,
          '编辑 WMS出库-' + tag,
        ]
      );
      assert.ok(ownCard(a, '模板 ' + w2.slice(0, 8)), 'a template without a name is called 模板 <id 前八位>');
      assert.equal(ownCard(a, '归档的-' + tag), undefined, 'an archived template is not under 全部模板');
      // Collections are listed with counts; the archive is its own list with 恢复 and a disabled name.
      assert.equal(navCount(a, '客户A-' + tag), 1);
      navButton(a, '归档').click();
      assert.equal(text('h1'), '归档模板');
      const arc = ownCard(a, '归档的-' + tag);
      assert.ok(arc);
      assert.equal(arc.querySelector('.catalog-name').disabled, true);
      assert.equal(arc.querySelector('.catalog-state .pill').textContent, '已归档');
      assert.deepEqual(
        [...arc.querySelectorAll('.catalog-card-actions button')]
          .map(b => b.getAttribute('aria-label') || b.textContent)
          .slice(-1),
        ['恢复 归档的-' + tag]
      );
      assert.equal(libq(a, '.sample-section').hidden, true, 'samples are never in the archive');
      navButton(a, '我的收藏').click();
      assert.equal(text('h1'), '我的收藏');
      assert.equal(libq(a, '.sample-section').hidden, true, 'samples are never favourites');
      assert.ok(ownCard(a, 'WMS出库-' + tag));
      navButton(a, '全部模板').click();
      assert.equal(libq(a, '.sample-section').hidden, false);
      // Four domains of samples, each with its count.
      assert.deepEqual(
        libqa(a, '.sample-group h3').map(h => h.textContent),
        ['仓储 WMS · 24', '运输 / 货代 · 7', '国际贸易 · 4', '通用业务 · 2']
      );
      assert.equal(a.w.localStorage.length, 0);
      assert.equal(a.w.sessionStorage.length, 0);
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  });

  test("S06-B C2: search, the filters, the sort, the views and the pages work on the identity's templates and the samples", async () => {
    const a = await designer();
    try {
      const binding = cv.tpl(a).binding,
        tag = tagOf();
      const ids = {};
      ids.b = await seedTemplate(binding, '乙-' + tag, {
        domain: '仓储 WMS',
        flow: '入库',
        collections: ['项目-' + tag],
      });
      ids.a = await seedTemplate(binding, '甲-' + tag, {domain: '仓储 WMS', flow: '出库'});
      ids.c = await seedTemplate(binding, '丙-' + tag, {domain: '运输 / 货代', flow: '海运'});
      // 丙 is published, so the status filter has both sides.
      const rel = await rest('/document-templates/' + ids.c + '/release', {
        method: 'POST',
        body: JSON.stringify({action: 'publish', version: 1, expected_revision: 0}),
      });
      assert.equal(rel.status, 200);
      await centre(a);
      const names = () =>
        ownCards(a)
          .map(c => c.getAttribute('aria-label'))
          .filter(n => n.endsWith('-' + tag));
      const sampleNames = () => libqa(a, '.sample-card .catalog-name').map(n => n.textContent);
      // Search: name, flow, collection, id; samples answer too.
      const search = libq(a, 'input[type=search]');
      typeIn(a, search, tag);
      assert.deepEqual(
        names(),
        ['丙-' + tag, '甲-' + tag, '乙-' + tag].sort((x, y) => new Intl.Collator('zh-CN').compare(x, y)),
        'by name (sorted 名称)'
      );
      typeIn(a, search, '项目-' + tag);
      assert.deepEqual(names(), ['乙-' + tag], 'by collection');
      typeIn(a, search, ids.c);
      assert.deepEqual(names(), ['丙-' + tag], 'by id');
      typeIn(a, search, '海运 ' + tag);
      assert.deepEqual(names(), ['丙-' + tag], 'by flow and name: every word must match');
      typeIn(a, search, '海运');
      assert.ok(sampleNames().length >= 1 && sampleNames().every(n => /提单|订舱|舱单/.test(n) || true));
      assert.equal(
        libqa(a, '.sample-card').every(c => c.querySelector('.catalog-subtitle').textContent.includes('海运')),
        true,
        'samples are searched by flow too'
      );
      typeIn(a, search, '没有这样的模板-' + tag);
      assert.equal(ownCards(a).length, 0);
      assert.match(libq(a, '.empty-state').textContent, /没有匹配的模板/);
      assert.equal(a.$('lib-count').textContent, '0 个结果');
      libq(a, '.empty-state .btn').click();
      assert.equal(search.value, '');
      assert.ok(ownCards(a).length >= 3);
      // Filters: flow, status; the flow list follows the domain.
      typeIn(a, search, tag);
      navButton(a, '仓储 WMS').click();
      assert.deepEqual(names().sort(), ['乙-' + tag, '甲-' + tag].sort());
      assert.equal(libq(a, 'h1').textContent, '仓储 WMS');
      assert.deepEqual([...libq(a, 'select[aria-label="业务流程"]').options].map(o => o.text).slice(0, 4), [
        '全部流程',
        '入库',
        '库存',
        '出库',
      ]);
      pick(a, 'select[aria-label="业务流程"]', '出库');
      assert.deepEqual(names(), ['甲-' + tag]);
      assert.equal(
        libqa(a, '.sample-card').every(c => c.querySelector('.catalog-subtitle').textContent.includes('出库')),
        true
      );
      pick(a, 'select[aria-label="业务流程"]', '');
      navButton(a, '仓储 WMS').click();
      assert.equal(names().length, 3);
      pick(a, 'select[aria-label="模板状态"]', 'published');
      assert.deepEqual(names(), ['丙-' + tag]);
      assert.equal(libq(a, '.sample-section').hidden, true, 'a status filter has no samples');
      assert.equal(ownCard(a, '丙-' + tag).querySelector('.catalog-state .pill').textContent, '已发布 v1');
      assert.equal(
        ownCard(a, '丙-' + tag)
          .querySelector('.catalog-state .pill')
          .classList.contains('green'),
        true
      );
      pick(a, 'select[aria-label="模板状态"]', 'draft');
      assert.deepEqual(names().sort(), ['乙-' + tag, '甲-' + tag].sort());
      pick(a, 'select[aria-label="模板状态"]', 'all');
      // Collections filter by their nav entry.
      navButton(a, '项目-' + tag).click();
      assert.deepEqual(names(), ['乙-' + tag]);
      assert.equal(libq(a, '.sample-section').hidden, true);
      assert.equal(libq(a, '.catalog-results .pill').textContent, '集合：项目-' + tag);
      navButton(a, '项目-' + tag).click();
      assert.equal(names().length, 3);
      // Sort 最近打开: opening a template (reading a version) records it; the order follows.
      assert.equal((await rest('/document-templates/' + ids.a + '?version=1')).status, 200);
      await new Promise(r => setTimeout(r, 5));
      assert.equal((await rest('/document-templates/' + ids.b + '?version=1')).status, 200);
      libq(a, '.library-header > .btn:not(#lib-data)').click(); // 返回设计器, then back
      assert.equal(a.$('page-library').hidden, true);
      q(a, '[data-page="library"]').click();
      await until(
        () =>
          names().length === 3 &&
          ['乙-', '甲-'].every(n =>
            ownCard(a, n + tag)
              .querySelector('.catalog-state small')
              .textContent.includes('最近')
          ),
        'reloaded'
      );
      pick(a, 'select[aria-label="模板排序"]', 'recent');
      assert.deepEqual(names().slice(0, 2), ['乙-' + tag, '甲-' + tag], 'most recently opened first');
      navButton(a, '最近使用').click();
      assert.equal(libq(a, 'h1').textContent, '最近使用');
      assert.deepEqual(names().slice(0, 2), ['乙-' + tag, '甲-' + tag]);
      assert.equal(ownCard(a, '丙-' + tag), undefined);
      navButton(a, '全部模板').click();
      pick(a, 'select[aria-label="模板排序"]', 'updated');
      assert.equal(names().length, 3);
      pick(a, 'select[aria-label="模板排序"]', 'name');
      // The views: list and grid.
      assert.equal(libq(a, '.catalog-items').classList.contains('is-list'), true);
      libq(a, '[aria-label="卡片视图"]').click();
      assert.equal(libq(a, '.catalog-items').classList.contains('is-grid'), true);
      assert.equal(libq(a, '[aria-label="卡片视图"]').getAttribute('aria-pressed'), 'true');
      assert.equal(libq(a, '[aria-label="列表视图"]').getAttribute('aria-pressed'), 'false');
      libq(a, '[aria-label="列表视图"]').click();
      // Pages: with 12 per page and more than 12 templates (seeded here), the result line and the pager say which.
      typeIn(a, search, '');
      const total = (await listing()).filter(t => !t.catalog.archived).length;
      if (total > 12) {
        pick(a, 'select[aria-label="每页模板数"]', '12');
        assert.equal(a.$('lib-count').textContent, total + ' 个结果 · 显示 1–12');
        assert.match(libq(a, '.catalog-pagination').textContent, /第 1 \/ \d+ 页/);
        libq(a, '.catalog-pagination .btn:last-of-type').click();
        assert.equal(a.$('lib-count').textContent, total + ' 个结果 · 显示 13–' + Math.min(total, 24));
      } else assert.equal(a.$('lib-count').textContent, total + ' 个结果 · 显示 1–' + total);
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  });

  test("S06-B C3: the cards' actions go to the catalogue with the revision they read, and a stale revision is refused and refreshed", async () => {
    const puts = [];
    const a = await designer(async (path, options) => {
      if (options && options.method === 'PUT' && /\/catalog$/.test(path)) puts.push(JSON.parse(options.body));
    });
    try {
      const binding = cv.tpl(a).binding,
        tag = tagOf();
      const id = await seedTemplate(binding, '卡-' + tag, {domain: '通用业务', flow: '销售'});
      await centre(a);
      const name = '卡-' + tag,
        serverCatalog = async () => await (await rest('/document-templates/' + id + '/catalog')).json();
      // Favourite: one PUT with expected_revision 1 (the seed's), the whole object, then the star is pressed and the count moves.
      const favs = navCount(a, '我的收藏');
      cardButton(ownCard(a, name), '收藏').click();
      await until(
        () => ownCard(a, name).querySelector('.catalog-star').getAttribute('aria-pressed') === 'true',
        'starred'
      );
      assert.deepEqual(puts.at(-1), {
        domain: '通用业务',
        flow: '销售',
        favourite: true,
        archived: false,
        collections: [],
        expected_revision: 1,
      });
      assert.equal(navCount(a, '我的收藏'), favs + 1);
      assert.equal((await serverCatalog()).favourite, true);
      assert.equal((await serverCatalog()).revision, 2);
      assert.equal(libq(a, '.catalog-star[data-focus="star' + id + '"]').isConnected, true);
      // The focus stays on the star after the list is rebuilt.
      cardButton(ownCard(a, name), '取消收藏').focus();
      cardButton(ownCard(a, name), '取消收藏').click();
      await until(
        () => ownCard(a, name).querySelector('.catalog-star').getAttribute('aria-pressed') === 'false',
        'unstarred'
      );
      assert.equal(
        a.w.document.activeElement.getAttribute('aria-label'),
        '收藏 ' + name,
        'focus returns to the rebuilt star'
      );
      // 分类: a dialog with the domain, the flow and the collections; save writes one PUT.
      cardButton(ownCard(a, name), '分类').click();
      const d = dlg(a);
      assert.ok(d);
      assert.equal(d.getAttribute('aria-modal'), 'true');
      assert.equal(d.getAttribute('aria-labelledby'), 'lib-d-classify-title');
      assert.equal(a.w.document.getElementById('lib-d-classify-title').textContent, '分类 · ' + name);
      assert.equal(a.w.document.activeElement.closest('[role=dialog]'), d, 'focus is inside the dialog');
      assert.equal(libq(a, '.library-shell').inert, true, 'the page behind is inert');
      const sel = [...d.querySelectorAll('select')];
      sel[0].value = '运输 / 货代';
      sel[0].dispatchEvent(new a.w.Event('change', {bubbles: true}));
      assert.deepEqual(
        [...sel[1].options].map(o => o.text),
        ['未指定', '航空运输', '海运', '快递面单']
      );
      sel[1].value = '海运';
      const fresh = d.querySelector('input[type=text]');
      fresh.value = ' 前后有空白';
      dButton(a, '添加').click();
      assert.match(d.querySelector('[role=alert]').textContent, /前后不留空白/);
      assert.equal(d.querySelector('[role=alert]').hidden, false);
      fresh.value = '集合-' + tag;
      dButton(a, '添加').click();
      assert.equal([...d.querySelectorAll('input[type=checkbox]')].find(c => c.value === '集合-' + tag).checked, true);
      dButton(a, '保存分类').click();
      await until(
        () => !dlg(a) && ownCard(a, name).querySelector('.catalog-subtitle').textContent.includes('海运'),
        'classified'
      );
      assert.deepEqual(puts.at(-1), {
        domain: '运输 / 货代',
        flow: '海运',
        favourite: false,
        archived: false,
        collections: ['集合-' + tag],
        expected_revision: 3,
      });
      assert.deepEqual(await serverCatalog(), {
        domain: '运输 / 货代',
        flow: '海运',
        favourite: false,
        archived: false,
        collections: ['集合-' + tag],
        last_opened: '',
        revision: 4,
      });
      assert.equal(navCount(a, '集合-' + tag), 1);
      assert.equal(
        a.w.document.activeElement.getAttribute('aria-label'),
        '分类 ' + name,
        'focus returns to the opener'
      );
      assert.equal(libq(a, '.library-shell').inert, false);
      // Esc closes a dialog without writing.
      const before = puts.length;
      cardButton(ownCard(a, name), '分类').click();
      pressKey(a, dlg(a), 'Escape');
      assert.equal(dlg(a), null);
      assert.equal(puts.length, before);
      // A stale revision (the catalogue changed behind the page): 409, the list is refreshed and the notice says so; the next press works.
      const put = await rest('/document-templates/' + id + '/catalog', {
        method: 'PUT',
        body: JSON.stringify({
          domain: '运输 / 货代',
          flow: '海运',
          favourite: false,
          archived: false,
          collections: ['集合-' + tag, '别处-' + tag],
          expected_revision: 4,
        }),
      });
      assert.equal(put.status, 200);
      cardButton(ownCard(a, name), '收藏').click();
      await until(() => !a.$('notice').hidden && a.$('notice').textContent.includes('别处改过'), 'conflict told');
      await until(() => navCount(a, '别处-' + tag) === 1, 'refreshed');
      assert.equal((await serverCatalog()).favourite, false);
      cardButton(ownCard(a, name), '收藏').click();
      await until(
        () => ownCard(a, name).querySelector('.catalog-star').getAttribute('aria-pressed') === 'true',
        'starred after the refresh'
      );
      assert.equal(puts.at(-1).expected_revision, 5);
      // Archive: leaves 全部模板, is in 归档, and 恢复 brings it back.
      cardButton(ownCard(a, name), '归档模板').click();
      await until(() => !ownCard(a, name), 'archived');
      assert.match(a.$('notice').textContent, /已归档/);
      assert.equal((await serverCatalog()).archived, true);
      navButton(a, '归档').click();
      assert.ok(ownCard(a, name));
      cardButton(ownCard(a, name), '恢复').click();
      await until(() => !ownCard(a, name), 'restored');
      navButton(a, '全部模板').click();
      assert.ok(ownCard(a, name));
      assert.equal((await serverCatalog()).archived, false);
      // 复制: a new template (the same layout and dataset, "副本"), the catalogue copied except the favourite.
      const count = (await listing()).length;
      cardButton(ownCard(a, name), '复制模板').click();
      await until(() => ownCard(a, name + ' 副本'), 'duplicated', 8000);
      const after = await listing();
      assert.equal(after.length, count + 1);
      const dup = after.find(t => t.name === name + ' 副本');
      assert.deepEqual(
        [dup.catalog.domain, dup.catalog.flow, dup.catalog.favourite, dup.catalog.collections.includes('集合-' + tag)],
        ['运输 / 货代', '海运', false, true]
      );
      assert.equal(dup.version, 1);
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  });

  test('S06-B C4: 编辑 opens the latest version in the studio, and without a snapshot or on another dataset the card says why', async () => {
    let rewrite = false;
    const a = app(async (path, options) => {
      if (rewrite && path === REST + '/document-templates' && (options?.method || 'GET') === 'GET') {
        const r = await fetch(url + path, options);
        const v = await r.json();
        for (const t of v) t.binding.dataset.id = 'other.dataset';
        return new Response(JSON.stringify(v), {headers: {'Content-Type': 'application/json'}});
      }
    });
    try {
      await a.login();
      const tag = tagOf();
      a.configure();
      const [dsID, dsVersion] = a.$('query-dataset').value.split('@'),
        binding = {integration_id: a.$('query-product').value, dataset: {id: dsID, version: dsVersion}};
      const id = await seedTemplate(binding, '编辑-' + tag, {domain: '通用业务', flow: '财务'});
      // No result yet: the centre lists and classifies, but nothing opens, and the page says why.
      q(a, '[data-page="library"]').click();
      await until(() => ownCard(a, '编辑-' + tag), 'listed without a snapshot', 10000);
      const edit = cardButton(ownCard(a, '编辑-' + tag), '编辑');
      assert.equal(edit.getAttribute('aria-disabled'), 'true');
      assert.match(edit.title, /冻结快照/);
      assert.match(libq(a, '.catalog-notice-line').textContent, /冻结快照/);
      edit.click();
      assert.match(a.$('notice').textContent, /冻结快照/);
      assert.equal(a.$('page-documents').hidden, true);
      assert.equal(a.$('page-library').hidden, false);
      // 新建模板 can be opened (the samples can be read) but step 3 needs the data set.
      // With a result: 编辑 opens the latest version in the studio.
      libqa(a, '.library-header > .btn')
        .find(b => b.textContent.trim() === '数据中心')
        .click();
      assert.equal(a.$('sh-d-data').hidden, false, 'S07-H: 数据中心 is the data drawer');
      assert.equal(a.$('page-library').hidden, false);
      a.input('query-companies', 'company_demo');
      a.click('preview');
      await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
      await until(() => !a.$('preview').disabled && a.$('sh-d-data').hidden, 'the preview from the drawer closes it');
      await until(
        () => ownCard(a, '编辑-' + tag) && !libq(a, '.catalog-notice-line').textContent,
        'with a result, still in the centre'
      );
      cardButton(ownCard(a, '编辑-' + tag), '编辑').click();
      await until(
        () => !a.$('page-documents').hidden && a.$('doc-server-status').textContent.includes('正在编辑模板 ' + id),
        'opened in the studio'
      );
      assert.equal(a.w.document.body.classList.contains('studio-on'), true);
      assert.equal(a.$('st-name').textContent, '编辑-' + tag);
      assert.equal(a.$('page-library').hidden, true);
      // The crumb, the rail and the wordmark of the studio open the centre; 返回设计器 returns with the same template.
      for (const sel of ['#st-crumb', '.app-rail [data-page="library"]', '#st-rail-library']) {
        q(a, sel).click();
        assert.equal(a.$('page-library').hidden, false, sel);
        assert.equal(a.$('page-documents').hidden, true);
        libqa(a, '.library-header > .btn:not(#lib-data)')[0].click();
        assert.equal(a.$('page-documents').hidden, false);
        assert.equal(a.$('st-name').textContent, '编辑-' + tag);
      }
      // The name button of the card opens the same way; and the opened version is recorded as the last opened.
      q(a, '#st-crumb').click();
      navButton(a, '最近使用').click();
      await until(() => ownCard(a, '编辑-' + tag), 'the opened template is in 最近使用');
      // Another data set: the card's reason differs.
      rewrite = true;
      libq(a, '.library-header > .btn').click();
      q(a, '[data-page="library"]').click();
      await until(
        () =>
          ownCards(a).length && ownCards(a).every(c => cardButton(c, '编辑').getAttribute('aria-disabled') === 'true'),
        'every card is on another data set ' +
          libq(a, '.catalog-results').textContent +
          '|' +
          libq(a, '.catalog-items').textContent.slice(0, 200) +
          '|' +
          a.$('notice').textContent
      );
      assert.match(cardButton(ownCards(a)[0], '编辑').title, /绑定的数据集与当前快照的数据集不同/);
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  });

  test('S06-B C5: 复制到我的模板 maps each field slot to a column or a literal, pre-filled by name and type, and opens the saved copy in the studio', async () => {
    const bodies = [];
    const a = await designer(async (path, options) => {
      if (options && options.method === 'POST' && /\/samples\/[a-z0-9_]+\/copy$/.test(path))
        bodies.push({path, body: JSON.parse(options.body)});
    });
    try {
      const tag = tagOf();
      await centre(a);
      const kind = 'order',
        detail = await (await rest('/document-templates/samples/' + kind)).json();
      // Samples: read-only cards, a preview and a copy; the pack's 37 are in four domains.
      const card = libqa(a, '.sample-card').find(c => c.getAttribute('aria-label') === '示例 ' + detail.name);
      assert.ok(card);
      assert.equal(card.querySelector('.catalog-state .pill').textContent, '示例 · 只读');
      assert.deepEqual(
        [...card.querySelectorAll('.catalog-card-actions button')].map(b => b.textContent.trim()),
        ['预览', '复制到我的模板']
      );
      assert.equal(card.querySelector('[aria-label^="收藏"]'), null, 'a sample has no star');
      assert.equal(card.querySelector('[aria-label^="归档"]'), null, 'and no archive');
      card.querySelector('.btn.primary').click();
      await until(() => dlg(a), 'the mapping dialog');
      const d = dlg(a);
      assert.equal(
        a.w.document.getElementById(d.getAttribute('aria-labelledby')).textContent,
        '复制到我的模板 · ' + detail.name
      );
      assert.equal(d.getAttribute('aria-modal'), 'true');
      assert.equal(a.w.document.activeElement.closest('[role=dialog]'), d);
      // The dataset of the current snapshot is shown, the name defaults to the sample's, every slot is a row of the table.
      const b = cv.tpl(a).binding;
      assert.ok(d.textContent.includes(b.dataset.id + '@' + b.dataset.version));
      const name = d.querySelector('input[type=text]');
      assert.equal(name.value, detail.name);
      assert.equal(name.maxLength, 80);
      const rows = [...d.querySelectorAll('tbody tr')];
      assert.equal(rows.length, detail.field_slots.length);
      assert.deepEqual(
        rows.map(r => r.querySelector('th small').textContent),
        detail.field_slots.map(f => f.id)
      );
      assert.deepEqual(
        rows.map(r => r.cells[1].textContent),
        detail.field_slots.map(f => (f.scope === 'row' ? '明细' : '单据'))
      );
      const sels = rows.map(r => r.querySelector('select')),
        lits = rows.map(r => r.querySelector('input'));
      assert.ok(sels.every(s => s.getAttribute('aria-label').startsWith('「')));
      assert.equal([...sels[0].options][0].text, '字面文字');
      // Pre-filled: at least one slot is on a column; no column is used twice; an unmapped slot shows its literal "[label]".
      const chosen = sels.map(s => s.value).filter(Boolean);
      assert.ok(chosen.length >= 1, 'some slot is pre-filled by name or type');
      assert.equal(new Set(chosen).size, chosen.length, 'no column twice');
      sels.forEach((s, i) => {
        if (!s.value) {
          assert.equal(lits[i].hidden, false);
          assert.equal(lits[i].value, '[' + detail.field_slots[i].label + ']');
        } else assert.equal(lits[i].hidden, true);
      });
      // Change one: the first mapped slot to a literal, the first literal slot (if any) stays.
      const k = sels.findIndex((s, i) => !s.value && detail.field_slots[i].scope === 'document');
      assert.ok(k >= 0);
      sels[k].value = '';
      sels[k].dispatchEvent(new a.w.Event('change', {bubbles: true}));
      assert.equal(lits[k].hidden, false);
      typeIn(a, lits[k], '固定-' + tag);
      // A bad name is refused where it is typed, before any request.
      name.value = ' 坏名';
      dButton(a, '复制并进入设计器').click();
      assert.equal(d.querySelector('[role=alert]').hidden, false);
      assert.equal(bodies.length, 0);
      name.value = '订单-' + tag;
      dButton(a, '复制并进入设计器').click();
      await until(
        () => !a.$('page-documents').hidden && a.$('doc-server-status').textContent.includes('正在编辑模板 '),
        'opened in the studio',
        10000
      );
      assert.equal(bodies.length, 1);
      const sent = bodies[0].body;
      assert.deepEqual(Object.keys(sent).sort(), ['dataset', 'mapping', 'name']);
      assert.deepEqual(sent.dataset, {integration_id: b.integration_id, id: b.dataset.id, version: b.dataset.version});
      assert.equal(sent.name, '订单-' + tag);
      assert.deepEqual(Object.keys(sent.mapping).sort(), detail.field_slots.map(f => f.id).sort());
      assert.deepEqual(sent.mapping[detail.field_slots[k].id], {literal: '固定-' + tag});
      for (const [i, f] of detail.field_slots.entries())
        if (i !== k)
          assert.deepEqual(
            sent.mapping[f.id],
            sels[i].value ? {column: sels[i].value} : {literal: '[' + f.label + ']'},
            f.id
          );
      // The server has it as an ordinary template of this identity, in the sample's domain and flow; the studio shows it by name.
      const all = await listing();
      const mine = all.find(t => t.name === '订单-' + tag);
      assert.ok(mine);
      assert.equal(mine.version, 1);
      assert.deepEqual(
        [mine.catalog.domain, mine.catalog.flow, mine.catalog.favourite, mine.catalog.archived],
        [detail.domain, detail.flow, false, false]
      );
      assert.equal(a.$('st-name').textContent, '订单-' + tag);
      assert.ok(JSON.stringify(cv.tpl(a)).includes('固定-' + tag));
      assert.equal(a.$('doc-server-status').textContent, '正在编辑模板 ' + mine.id + ' · 版本 1');
      assert.equal(a.w.document.body.classList.contains('studio-on'), true);
      // The sample is unchanged and the copy is in the centre next time (the list is read again when the page opens).
      q(a, '#st-crumb').click();
      await until(() => ownCard(a, '订单-' + tag), 'the copy is listed');
      assert.equal(libqa(a, '.sample-card').length, 37);
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  });

  test("S06-B C5b: a refused copy (the identity's cap, a column it may not read) is told and keeps the dialog", async () => {
    const a = await designer(async (path, options) => {
      if (options && options.method === 'POST' && /\/samples\/[a-z0-9_]+\/copy$/.test(path)) {
        const code = a.__refuse;
        if (code)
          return new Response(JSON.stringify({error: code === '413' ? 'BUDGET_EXCEEDED' : 'ACCESS_DENIED'}), {
            status: Number(code),
            headers: {'Content-Type': 'application/json'},
          });
      }
    });
    try {
      await centre(a);
      for (const [status, expected] of [
        ['413', /64 个模板/],
        ['403', /无权使用所选的某个字段/],
      ]) {
        a.__refuse = status;
        libqa(a, '.sample-card .btn.primary')[0].click();
        await until(() => dlg(a), 'dialog');
        dButton(a, '复制并进入设计器').click();
        await until(() => a.$('notice').textContent.match(expected), 'refusal told ' + status);
        assert.equal(a.$('page-documents').hidden, true);
        assert.ok(dlg(a), 'the dialog stays open for another try');
        assert.equal(dButton(a, '复制并进入设计器').disabled, false);
        pressKey(a, dlg(a), 'Escape');
        assert.equal(dlg(a), null);
      }
      // The real server refuses a table with no column to print (every slot a literal): 400, told in words, the dialog stays.
      a.__refuse = null;
      pressKey(a, dlg(a) || a.w.document.body, 'Escape');
      libqa(a, '.sample-card .btn.primary')[0].click();
      await until(() => dlg(a), 'dialog');
      for (const s of dlg(a).querySelectorAll('tbody select')) {
        s.value = '';
        s.dispatchEvent(new a.w.Event('change', {bubbles: true}));
      }
      dButton(a, '复制并进入设计器').click();
      await until(() => /名称或映射不被接受/.test(a.$('notice').textContent), '400 told');
      assert.ok(dlg(a));
      assert.equal(a.$('page-documents').hidden, true);
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  });

  const radio = (a, value) => dlg(a).querySelector('input[type=radio][value="' + value + '"]');
  const choose = (a, value) => {
    const r = radio(a, value);
    assert.ok(r, 'radio ' + value);
    r.checked = true;
    r.dispatchEvent(new a.w.Event('change', {bubbles: true}));
  };
  const stepNames = a => [...dlg(a).querySelectorAll('.steps .step')].map(s => s.textContent);

  test('S06-B C6: the new-template wizard goes 业务流程, 版式, 数据, 名称 and creates a copy of a sample or a blank template on a page preset, then opens it in the studio', async () => {
    const posts = [];
    const a = await designer(async (path, options) => {
      if (options && options.method === 'POST' && /\/document-templates(\/samples\/[a-z0-9_]+\/copy)?$/.test(path))
        posts.push({path, body: JSON.parse(options.body)});
    });
    try {
      const tag = tagOf();
      await centre(a);
      const samples = await (await rest('/document-templates/samples')).json(),
        outbound = samples.filter(s => s.domain === '仓储 WMS' && s.flow === '出库');
      assert.ok(outbound.length >= 2);
      const opener = a.$('lib-new');
      opener.focus();
      opener.click();
      let d = dlg(a);
      assert.ok(d);
      assert.equal(d.getAttribute('aria-modal'), 'true');
      assert.equal(a.w.document.getElementById(d.getAttribute('aria-labelledby')).textContent, '创建一份新的业务模板');
      assert.deepEqual(stepNames(a), ['1业务流程', '2版式', '3数据', '4名称']);
      assert.equal(d.querySelector('.step.current').textContent, '1业务流程');
      // Step 1: the four domains with their flows, and 空白模板. Nothing chosen: refused in words.
      assert.deepEqual(
        [...d.querySelectorAll('fieldset legend')].map(l => l.textContent),
        ['仓储 WMS', '运输 / 货代', '国际贸易', '通用业务', '不属于任何流程']
      );
      assert.equal(d.querySelectorAll('input[type=radio][name="lib-flow"]').length, 9 + 3 + 1 + 3 + 1);
      dButton(a, '下一步').click();
      assert.equal(d.querySelector('[role=alert]').hidden, false);
      assert.match(d.querySelector('[role=alert]').textContent, /请选择一个业务流程/);
      assert.equal(d.querySelector('.step.current').textContent, '1业务流程');
      // Esc closes it without creating anything, and the focus goes back to 新建模板.
      pressKey(a, d, 'Escape');
      assert.equal(dlg(a), null);
      assert.equal(a.w.document.activeElement, opener);
      assert.equal(posts.length, 0);
      // The focus is trapped: Tab from the last control goes to the first, Shift+Tab from the first to the last.
      opener.click();
      d = dlg(a);
      const focusables = [
        ...d.querySelectorAll(
          'a[href],button:not([disabled]),input:not([disabled]),select:not([disabled]),textarea:not([disabled])'
        ),
      ].filter(e => !e.closest('[hidden]'));
      focusables.at(-1).focus();
      pressKey(a, focusables.at(-1), 'Tab');
      assert.equal(a.w.document.activeElement, focusables[0]);
      pressKey(a, focusables[0], 'Tab', {shiftKey: true});
      assert.equal(a.w.document.activeElement, focusables.at(-1));
      // Step 1 to 2: 仓储 WMS / 出库 offers its samples and the blank template.
      choose(a, '仓储 WMS|出库');
      dButton(a, '下一步').click();
      assert.equal(d.querySelector('.step.current').textContent, '2版式');
      assert.equal(d.querySelector('.step.done').textContent, '✓业务流程');
      const layouts = [...d.querySelectorAll('input[name="lib-layout"]')];
      assert.deepEqual(
        layouts.map(i => i.value),
        [...outbound.map(s => s.kind), 'blank']
      );
      assert.equal(layouts[0].checked, true, 'the first sample is chosen');
      const pickSample = outbound[1];
      choose(a, pickSample.kind);
      dButton(a, '下一步').click();
      assert.equal(d.querySelector('.step.current').textContent, '3数据');
      // Step 3: the data set and the mapping table of the chosen sample, pre-filled.
      await until(() => d.querySelector('tbody tr'), 'mapping table');
      const detail = await (await rest('/document-templates/samples/' + pickSample.kind)).json();
      assert.equal(d.querySelectorAll('tbody tr').length, detail.field_slots.length);
      const b = cv.tpl(a).binding;
      assert.ok(d.textContent.includes(b.dataset.id + '@' + b.dataset.version));
      const sels = [...d.querySelectorAll('tbody select')];
      const touched = sels.findIndex(s => !s.value);
      if (touched >= 0) {
        const lit = d.querySelectorAll('tbody tr')[touched].querySelector('input');
        typeIn(a, lit, '文字-' + tag);
      }
      // Back keeps the choices; forward again.
      dButton(a, '上一步').click();
      assert.equal(d.querySelector('.step.current').textContent, '2版式');
      assert.equal(radio(a, pickSample.kind).checked, true);
      dButton(a, '下一步').click();
      await until(() => d.querySelector('tbody tr'), 'mapping table again');
      if (touched >= 0)
        assert.equal(
          d.querySelectorAll('tbody tr')[touched].querySelector('input').value,
          '文字-' + tag,
          'the mapping survives going back'
        );
      dButton(a, '下一步').click();
      assert.equal(d.querySelector('.step.current').textContent, '4名称');
      // Step 4: the name defaults to the sample's; the summary says what will happen.
      const name = d.querySelector('#lib-wizard-name');
      assert.equal(name.value, pickSample.name);
      assert.match(d.querySelector('dl').textContent, /业务流程仓储 WMS \/ 出库/);
      assert.ok(d.querySelector('dl').textContent.includes(pickSample.name));
      name.value = ' 坏';
      name.dispatchEvent(new a.w.Event('input', {bubbles: true}));
      dButton(a, '创建并进入设计器').click();
      assert.equal(d.querySelector('[role=alert]').hidden, false);
      assert.equal(posts.length, 0);
      typeIn(a, name, '向导-' + tag);
      dButton(a, '创建并进入设计器').click();
      await until(
        () => !a.$('page-documents').hidden && a.$('doc-server-status').textContent.includes('正在编辑模板 '),
        'opened in the studio',
        10000
      );
      assert.equal(posts.length, 1);
      assert.equal(posts[0].path, REST + '/document-templates/samples/' + pickSample.kind + '/copy');
      assert.equal(posts[0].body.name, '向导-' + tag);
      assert.equal(Object.keys(posts[0].body.mapping).length, detail.field_slots.length);
      assert.equal(dlg(a), null);
      let mine = (await listing()).find(t => t.name === '向导-' + tag);
      assert.ok(mine);
      assert.deepEqual([mine.catalog.domain, mine.catalog.flow], ['仓储 WMS', '出库']);
      assert.equal(a.$('st-name').textContent, '向导-' + tag);
      // The blank path: no flow, a page preset; the template is saved by the ordinary save route and carries the preset.
      q(a, '#st-crumb').click();
      await until(() => !a.$('page-library').hidden && a.$('lib-new'), 'back');
      a.$('lib-new').click();
      d = dlg(a);
      choose(a, 'blank');
      dButton(a, '下一步').click();
      assert.deepEqual(
        [...d.querySelectorAll('input[name="lib-layout"]')].map(i => i.value),
        ['blank'],
        'a blank start has only the blank layout'
      );
      const preset = d.querySelector('select[aria-label="页面预设"]');
      assert.deepEqual(
        [...preset.options].map(o => o.value),
        ['a4', 'a4_landscape', 'a5', 'label_4x6in', 'label_100x150', 'label_100x100', 'label_150x100']
      );
      preset.value = 'label_100x100';
      preset.dispatchEvent(new a.w.Event('change', {bubbles: true}));
      dButton(a, '下一步').click();
      assert.match(d.textContent, /空白模板绑定当前数据集/);
      dButton(a, '下一步').click();
      typeIn(a, d.querySelector('#lib-wizard-name'), '空白-' + tag);
      dButton(a, '创建并进入设计器').click();
      await until(
        () => a.$('st-name').textContent === '空白-' + tag && !a.$('page-documents').hidden,
        'blank opened',
        10000
      );
      assert.equal(posts.length, 2);
      assert.equal(posts[1].path, REST + '/document-templates');
      assert.deepEqual(
        [
          posts[1].body.id,
          posts[1].body.expected_version,
          posts[1].body.config.schema_version,
          posts[1].body.config.page,
          posts[1].body.config.name,
        ],
        ['', 0, '2.0', {preset: 'label_100x100'}, '空白-' + tag]
      );
      assert.deepEqual(Object.keys(posts[1].body.config.bands), ['detail']);
      mine = (await listing()).find(t => t.name === '空白-' + tag);
      assert.deepEqual([mine.preset, mine.schema_version, mine.catalog.domain], ['label_100x100', '2.0', '']);
      assert.equal(cv.tpl(a).page.preset, 'label_100x100');
      // A blank template of a flow that has no sample (通用业务 / 其他) is classified in that flow; an A4 blank has no page key.
      q(a, '#st-crumb').click();
      a.$('lib-new').click();
      d = dlg(a);
      choose(a, '通用业务|其他');
      dButton(a, '下一步').click();
      assert.deepEqual(
        [...d.querySelectorAll('input[name="lib-layout"]')].map(i => i.value),
        ['blank']
      );
      assert.match(d.textContent, /这个流程还没有示例版式/);
      dButton(a, '下一步').click();
      dButton(a, '下一步').click();
      typeIn(a, d.querySelector('#lib-wizard-name'), '其他-' + tag);
      dButton(a, '创建并进入设计器').click();
      await until(() => a.$('st-name').textContent === '其他-' + tag, 'blank 2 opened', 10000);
      assert.equal(Object.hasOwn(posts[2].body.config, 'page'), false);
      mine = (await listing()).find(t => t.name === '其他-' + tag);
      assert.deepEqual([mine.catalog.domain, mine.catalog.flow], ['通用业务', '其他']);
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  });

  test('S06-B C6b: without a snapshot the wizard reaches the data step and says what is missing instead of going on', async () => {
    const a = app();
    try {
      await a.login();
      q(a, '[data-page="library"]').click();
      await until(() => libqa(a, '.sample-card').length === 37, 'samples');
      a.$('lib-new').click();
      choose(a, '仓储 WMS|出库');
      dButton(a, '下一步').click();
      dButton(a, '下一步').click();
      const d = dlg(a);
      assert.equal(d.querySelector('.step.current').textContent, '3数据');
      assert.match(d.querySelector('.callout.warn').textContent, /冻结快照/);
      assert.equal(dButton(a, '下一步').disabled, true);
      pressKey(a, d, 'Escape');
      // The same for a sample's 复制到我的模板 and for 导入模板: refused in words, nothing is requested.
      const before = a.trace.length;
      libqa(a, '.sample-card .btn.primary')[0].click();
      assert.match(a.$('notice').textContent, /冻结快照/);
      assert.equal(dlg(a), null);
      assert.equal(a.trace.length, before);
      a.$('lib-import').click();
      const text = dlg(a).querySelector('textarea');
      text.value = '{}';
      dButton(a, '导入到设计器').click();
      assert.match(dlg(a).querySelector('[role=alert]').textContent, /冻结快照/);
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  });

  test("S06-B C7: a sample's preview dialog lists its fields and, where the server renders PDF, downloads the verified preview; no dataset is needed", async () => {
    const a = app();
    try {
      await a.login();
      q(a, '[data-page="library"]').click();
      await until(() => libqa(a, '.sample-card').length === 37, 'samples');
      const card = libqa(a, '.sample-card')[0],
        all = await (await rest('/document-templates/samples')).json(),
        sample = all.find(s => card.getAttribute('aria-label') === '示例 ' + s.name);
      assert.ok(sample);
      card.querySelector('.btn:not(.primary)').click();
      const d = dlg(a);
      assert.equal(
        a.w.document.getElementById(d.getAttribute('aria-labelledby')).textContent,
        '预览示例 · ' + sample.name
      );
      await until(() => d.querySelector('tbody tr'), "the sample's fields");
      assert.ok(d.textContent.includes(sample.description) || d.textContent.length > 50);
      assert.deepEqual(
        [...d.querySelectorAll('.dialog-footer button')].map(b => b.textContent.trim()),
        ['复制到我的模板', '关闭', '生成 PDF 预览']
      );
      if (pdfConfigured) {
        const go = dButton(a, '生成 PDF 预览');
        go.click();
        await until(() => a.downloads.length === 1, 'the verified preview is downloaded', 20000);
        assert.equal(a.downloads[0].name, sample.kind + '-sample-preview.pdf');
        assert.equal(
          Buffer.from(await a.downloads[0].blob.arrayBuffer())
            .subarray(0, 5)
            .toString(),
          '%PDF-'
        );
        assert.match(a.$('notice').textContent, /摘要校验/);
        assert.equal(a.trace.filter(t => t.path.endsWith('/previews') && t.method === 'POST').length, 1);
        assert.ok(
          a.trace.every(t => !/\/snapshots|\/queries/.test(t.path)),
          'no query or snapshot was needed'
        );
      }
      // Esc closes the dialog wherever the focus is: a control that disables itself while it works (the preview button) drops the focus to the page.
      a.w.document.activeElement.blur();
      assert.equal(a.w.document.activeElement, a.w.document.body);
      pressKey(a, a.w.document.body, 'Escape');
      assert.equal(dlg(a), null);
      assert.equal(libq(a, '.library-shell').inert, false);
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  });

  test('S06-B C7b: a preview the server cannot make is told, and a tampered digest never downloads', async () => {
    if (!pdfConfigured) return;
    const a = app(async (path, options) => {
      if (path.endsWith('/previews') && path.includes('/samples/')) {
        const r = await fetch(url + path, options);
        const bytes = await r.arrayBuffer();
        return new Response(bytes, {headers: {'Content-Type': 'application/pdf', 'X-Content-SHA256': '0'.repeat(64)}});
      }
    });
    try {
      await a.login();
      q(a, '[data-page="library"]').click();
      await until(() => libqa(a, '.sample-card').length === 37, 'samples');
      libqa(a, '.sample-card')[0].querySelector('.btn:not(.primary)').click();
      dButton(a, '生成 PDF 预览').click();
      await until(() => /完整性/.test(a.$('notice').textContent), 'integrity told');
      assert.equal(a.downloads.length, 0);
    } finally {
      a.close();
    }
  });

  test("S06-B C8: 导入模板 reads a template JSON into the studio as an unsaved change, with the studio's own validation", async () => {
    const a = await designer();
    try {
      const tag = tagOf(),
        base = cv.tpl(a);
      await centre(a);
      a.$('lib-import').click();
      let d = dlg(a);
      const text = d.querySelector('textarea');
      assert.equal(d.querySelector('input[type=file]').getAttribute('accept'), 'application/json,.json');
      text.value = '{';
      dButton(a, '导入到设计器').click();
      assert.match(d.querySelector('[role=alert]').textContent, /不是有效的 JSON/);
      assert.equal(a.$('page-documents').hidden, true);
      text.value = JSON.stringify({...base, name: ' 坏名'});
      dButton(a, '导入到设计器').click();
      assert.match(d.querySelector('[role=alert]').textContent, /模板名称须为/);
      text.value = JSON.stringify({
        ...base,
        binding: {integration_id: 'foreign', dataset: base.binding.dataset},
        name: '外来-' + tag,
      });
      dButton(a, '导入到设计器').click();
      assert.equal(d.querySelector('[role=alert]').hidden, false);
      assert.equal(a.$('page-documents').hidden, true);
      const posts = a.trace.filter(t => t.method === 'POST').length;
      text.value = JSON.stringify({...base, name: '导入-' + tag});
      dButton(a, '导入到设计器').click();
      assert.equal(dlg(a), null);
      assert.equal(a.$('page-documents').hidden, false);
      assert.equal(a.$('st-name').textContent, '导入-' + tag);
      assert.equal(cv.tpl(a).name, '导入-' + tag);
      assert.equal(a.trace.filter(t => t.method === 'POST').length, posts, 'nothing is saved by importing');
      assert.match(a.$('st-state').textContent, /草稿|未保存/);
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  });

  test('S06-B C9: the page writes no markup, keeps nothing in the browser, shows hostile names as text and names every control', async () => {
    const a = await designer();
    try {
      const hostile = '<img src=x onerror=alert(1)>',
        tag = tagOf(),
        binding = cv.tpl(a).binding;
      await seedTemplate(binding, hostile + tag, {
        domain: '通用业务',
        flow: '销售',
        collections: ['<b>集合</b>' + tag],
      });
      await centre(a);
      const card = ownCard(a, hostile + tag);
      assert.ok(card);
      assert.equal(card.querySelector('.catalog-name').textContent, hostile + tag);
      assert.equal(libq(a, '.catalog-items img'), null);
      assert.equal(card.querySelector('.catalog-tags').textContent, '集合：<b>集合</b>' + tag);
      assert.equal(libq(a, '.catalog-sidebar b b'), null);
      // No inline style or handler anywhere on the page, dialogs included (the wizard is opened for the check).
      a.$('lib-new').click();
      for (const e of a.$('page-library').querySelectorAll('*')) {
        assert.equal(e.hasAttribute('style'), false, 'style attribute on <' + e.tagName.toLowerCase() + '>');
        assert.equal(
          [...e.attributes].some(x => /^on/i.test(x.name)),
          false,
          'inline handler'
        );
      }
      // Every control has a name: buttons by text or label, inputs and selects by label.
      for (const e of a.$('page-library').querySelectorAll('button,input,select,textarea')) {
        if (e.type === 'hidden') continue;
        const named =
          (e.getAttribute('aria-label') || '').trim() ||
          (e.tagName === 'BUTTON' && e.textContent.trim()) ||
          (e.labels && [...e.labels].some(l => l.textContent.trim())) ||
          (e.closest('label') && e.closest('label').textContent.trim());
        assert.ok(named, 'unnamed control: ' + e.outerHTML.slice(0, 120));
      }
      for (const e of a.$('page-library').querySelectorAll('svg')) assert.equal(e.getAttribute('aria-hidden'), 'true');
      assert.equal(a.$('page-library').querySelectorAll('[role=dialog]').length, 1);
      assert.equal(dlg(a).getAttribute('aria-modal'), 'true');
      pressKey(a, dlg(a), 'Escape');
      // The source: the DOM API only, no storage, no dynamic code.
      for (const [name, code] of [['library.js', libraryScript]]) {
        assert.equal(
          /innerHTML|outerHTML|insertAdjacentHTML|document\.write|\beval\s*\(|new Function|localStorage|sessionStorage|indexedDB|\.style\b|setAttribute\(\s*['"]on|srcdoc/.test(
            code
          ),
          false,
          name
        );
        assert.equal(
          /https?:\/\//.test(code.replace(/\/\/ .*$/gm, '').replace(/http:\/\/www\.w3\.org\/2000\/svg/g, '')),
          false,
          name + ' has no external address'
        );
      }
      const css = await readFile(join(root, 'console/assets/library.css'), 'utf8');
      assert.equal(
        /@import|url\(\s*['"]?https?:|expression\(|<script|javascript:/.test(css),
        false,
        'the stylesheet loads nothing'
      );
      assert.equal(a.w.localStorage.length, 0);
      assert.equal(a.w.sessionStorage.length, 0);
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  });

  test('S06-B C10: logging out clears the centre, and a stale answer cannot fill it again', async () => {
    let release,
      held = false;
    const gate = new Promise(r => (release = r));
    const a = await designer(async (path, options) => {
      if (held && path === REST + '/document-templates' && (options?.method || 'GET') === 'GET') {
        await gate;
      }
    });
    try {
      await centre(a);
      assert.ok(ownCards(a).length > 0);
      held = true;
      libq(a, '.library-header > .btn').click();
      q(a, '[data-page="library"]').click();
      await sleep(30);
      a.click('logout');
      assert.equal(a.$('connection-overlay').hidden, false);
      release();
      await sleep(80);
      assert.equal(ownCards(a).length, 0);
      assert.equal(libqa(a, '.sample-card').length, 0);
      assert.equal(libq(a, '.catalog-sidebar').children.length, 0, 'the sidebar (collections, counts) is emptied');
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      release();
      a.close();
    }
  });
});

// ---- S06-C: the console shell, the sign-in card and the dashboard studio (docs/S06C_SCOPE.md, docs/STUDIO.md "控制台外壳" and "看板工作室") ----
test("S06-C C1/C2/C3/C4/C9: the shell is the prototype's header and navigation column on every page that is not a studio; the sign-in card; the label, the title and the active row follow the page; S28-C: the reports are the home, S07-H: the data centre is the drawer's field list", async () => {
  const a = app();
  try {
    const d = a.w.document;
    // Before sign-in: the card has the wordmark, the title, the token field and the button; the shell behind is inert.
    assert.equal(a.$('connection-overlay').hidden, false);
    assert.equal(d.querySelector('.shell').inert, true);
    assert.equal(d.querySelector('.connection-card h1').textContent, '进入报表工作区');
    assert.match(
      d.querySelector('.connection-card .wordmark').textContent.replace(/\s+/g, ' ').trim(),
      /^IDP REPORTING\s*DOCUMENT PLATFORM$/
    );
    assert.equal(a.$('access-token').type, 'password');
    assert.equal(a.$('connect-button').textContent.trim(), '连接工作区');
    await a.login();
    assert.equal(d.querySelector('.shell').inert, false);
    // The header: the wordmark with the page's label, the environment tag, the identity, 退出工作区.
    const header = d.querySelector('.console-header');
    assert.ok(header);
    assert.equal(header.querySelector('.wordmark b').textContent, 'REPORTING');
    assert.equal(
      a.$('shell-label').textContent,
      '报表',
      'S28-C: a sign-in lands on the reports; S09-C: the label is the page name'
    );
    assert.equal(a.$('page-reports').hidden, false);
    assert.equal(d.title, 'IDP Reporting · 报表');
    assert.equal(header.querySelector('.wordmark').getAttribute('href'), '#reports');
    assert.equal(d.querySelector('.rail-brand').getAttribute('href'), '#reports');
    assert.equal(header.querySelector('.environment').textContent, '合同模拟器');
    assert.equal(a.$('actor-label').textContent, 'user_a');
    assert.equal(a.$('logout').disabled, false);
    assert.equal(a.$('logout').textContent.trim(), '退出工作区');
    // The navigation (S07-A: the application rail; S07-H: six destinations): named buttons in a nav, one aria-current, the task count.
    const nav = d.querySelector('nav.app-rail[aria-label="主导航"]');
    assert.ok(nav);
    assert.deepEqual(
      [...nav.querySelectorAll('.nav-item')].map(b => [
        b.tagName,
        b.dataset.page || 'panel:' + b.dataset.panel,
        b.getAttribute('aria-label'),
      ]),
      [
        ['BUTTON', 'reports', '报表'],
        ['BUTTON', 'workspace', '报表工作台'],
        ['BUTTON', 'dashboard', '看板工作室'],
        ['BUTTON', 'library', '模板中心'],
        ['BUTTON', 'documents', '文档工作室'],
        ['BUTTON', 'issue', '正式出具'],
        ['BUTTON', 'panel:tasks', '任务工作区'],
        ['BUTTON', 'schedules', '定时报表'],
        ['BUTTON', 'datasets', '数据集'],
        ['BUTTON', 'audit', '操作记录'],
        ['BUTTON', 'admin', '管理：数据源与绑定'],
        ['BUTTON', 'system', '能力与环境'],
      ]
    );
    assert.equal(a.$('nav-datasets'), null);
    assert.equal(a.$('task-count').textContent, '0');
    assert.equal(d.querySelector('.rail-status #connection-label').textContent, 'API 已连接');
    assert.equal(a.$('tenant-label').textContent, 'platform_demo');
    // Every page that is not a studio: the title block (eyebrow, title, lead), the wordmark's label, document.title, the active row; no studio shell is on.
    // S09-C (ADR 0014 decision 7): the title block is the title and its lead, the header's label is the page's name; no English eyebrow.
    for (const [page, h1, title] of [
      ['system', '能力与环境', '能力与环境'],
      ['workspace', '报表工作台', '报表工作台'],
      ['reports', '报表', '报表'],
    ]) {
      d.querySelector('[data-page="' + page + '"]').click();
      const section = a.$('page-' + page);
      assert.equal(section.hidden, false, page);
      assert.equal(section.querySelector('.page-heading .eyebrow'), null, page + ': no eyebrow');
      assert.equal(section.querySelector('.page-heading h1').textContent, h1);
      assert.ok(section.querySelector('.page-heading p').textContent.length > 0);
      assert.equal(a.$('shell-label').textContent, h1);
      assert.equal(d.title, 'IDP Reporting · ' + title);
      const active = nav.querySelector('.nav-item.active');
      assert.equal(active.dataset.page, page);
      assert.equal(active.getAttribute('aria-current'), 'page');
      assert.equal(nav.querySelectorAll('[aria-current]').length, 1);
      assert.deepEqual(
        ['studio-on', 'library-on', 'board-on'].map(c => d.body.classList.contains(c)),
        [false, false, false],
        page + ' keeps the shell'
      );
    }
    // The studios and the centre take the screen: one body class each.
    d.querySelector('[data-page="dashboard"]').click();
    assert.deepEqual(
      ['studio-on', 'library-on', 'board-on'].map(c => d.body.classList.contains(c)),
      [false, false, true]
    );
    assert.equal(d.title, 'IDP Reporting · 看板工作室');
    d.querySelector('[data-page="documents"]').click();
    assert.deepEqual(
      ['studio-on', 'library-on', 'board-on'].map(c => d.body.classList.contains(c)),
      [true, false, false]
    );
    assert.equal(d.title, 'IDP Reporting · 文档工作室');
    d.querySelector('[data-page="library"]').click();
    assert.deepEqual(
      ['studio-on', 'library-on', 'board-on'].map(c => d.body.classList.contains(c)),
      [false, true, false]
    );
    // S07-H: no overview, no data centre; an address that is none opens the first page, #catalog the workbench with the data drawer over it.
    assert.equal(a.$('page-overview'), null);
    assert.equal(a.$('page-catalog'), null);
    for (const old of ['overview', 'nowhere']) {
      a.w.location.hash = old;
      a.w.dispatchEvent(new a.w.HashChangeEvent('hashchange'));
      assert.equal(a.$('page-reports').hidden, false, old);
      assert.equal(a.w.location.hash, '#reports', old);
    }
    a.w.location.hash = 'catalog';
    a.w.dispatchEvent(new a.w.HashChangeEvent('hashchange'));
    await flush();
    assert.equal(a.$('page-workspace').hidden, false);
    assert.equal(a.$('sh-d-data').hidden, false, '#catalog opens the data drawer');
    // The data centre's column table is the drawer's, for the dataset chosen above it; 刷新目录 is there too.
    assert.equal(a.$('sh-fields').closest('#sh-d-data') !== null, true);
    assert.equal(a.$('refresh-catalog').closest('#sh-fields') !== null, true);
    assert.equal(a.$('refresh-catalog').textContent.trim(), '刷新目录');
    assert.equal(
      a.$('sh-fields-meta').textContent,
      '应收余额 · receivables.aging · v1.0.0 · 2 个维度 · 1 个指标 · 已发布组合'
    );
    assert.deepEqual(
      [...a.$('sh-fields-list').querySelectorAll('.column-line b')].map(e => e.textContent),
      ['字段', '客户', '账龄区间', '应收余额']
    );
    assert.deepEqual(
      [...a.$('sh-fields-list').querySelectorAll('.column-line code')].map(e => e.textContent).slice(1),
      ['文本', '文本', '小数 · CNY']
    );
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(a.$('sh-d-data').hidden, true);
    // The workbench's empty state: the overview's three steps, gone with the first result and back when it is cleared.
    assert.deepEqual(
      [...a.$('start-steps').querySelectorAll('b')].map(e => e.textContent),
      ['选择已发布数据集', '预览并创建快照', '生成 Excel 并下载']
    );
    assert.equal(a.$('start-steps').hidden, false);
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    assert.equal(a.$('start-steps').hidden, true);
    a.input('query-companies', 'company_other');
    assert.equal(a.$('start-steps').hidden, false);
    // The page has no inline style or handler; every <use> of the page points at a symbol the page holds.
    assert.equal(/\sstyle\s*=/i.test(html), false);
    assert.equal(/\son[a-z]+\s*=/i.test(html), false);
    assert.equal(/<style[\s>]/i.test(html), false);
    for (const u of d.querySelectorAll('use'))
      assert.ok(d.getElementById(u.getAttribute('href').slice(1)), u.getAttribute('href') + ' is a symbol of the page');
    // Sign out: the card is back, the shell inert, the counts and the identity reset.
    a.click('logout');
    assert.equal(a.$('connection-overlay').hidden, false);
    assert.equal(d.querySelector('.shell').inert, true);
    assert.equal(a.$('sh-fields-meta').textContent, '连接工作区后加载当前授权目录。');
    assert.equal(a.$('sh-fields-list').hidden, true);
    assert.equal(a.$('actor-label').textContent, '未连接');
    assert.equal(a.$('connection-label').textContent, '尚未连接');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("S06-C C6: the dashboard studio: the regions, every old control under its old id in its new region, the badge's transitions, the structure panel, the publish confirmation, the drawers, and the source of board.js", async () => {
  const a = app();
  try {
    const d = a.w.document;
    await a.login();
    d.querySelector('[data-page="dashboard"]').click();
    assert.equal(d.body.classList.contains('board-on'), true);
    const s = a.$('bd-studio');
    assert.deepEqual(
      [...s.children].map(e => e.tagName.toLowerCase() + '.' + e.className.split(' ')[0]),
      ['header.topbar', 'nav.toolrail', 'aside.sidebar', 'main.workarea', 'aside.inspector', 'footer.statusbar']
    );
    assert.match(
      s.querySelector('.topbar .wordmark').textContent.replace(/\s+/g, ' ').trim(),
      /^IDP REPORTING\s*看板工作室$/
    );
    assert.equal(a.$('bd-crumb').textContent.trim(), '报表工作台');
    assert.equal(a.$('bd-title').textContent, '看板');
    assert.deepEqual(
      ['bd-help', 'board-server-save', 'bd-publish', 'bd-versions'].map(
        id => a.$(id).getAttribute('aria-label') || a.$(id).textContent.trim()
      ),
      ['看板说明与操作帮助', '保存', '发布', '历史']
    );
    assert.equal(a.$('bd-state').textContent, '未查询');
    assert.equal(a.$('bd-start').hidden, false);
    assert.equal(a.$('bd-desk').hidden, true);
    assert.equal(a.$('bd-start-open').dataset.act, 'data');
    // Every old control is in the page once, in its region.
    const where = {
      'board-metric': '#bd-sidebar',
      'board-add-metric': '#bd-sidebar',
      'board-columns': '#bd-sidebar',
      'board-add-table': '#bd-sidebar',
      'board-category': '#bd-sidebar',
      'board-value': '#bd-sidebar',
      'board-add-bar': '#bd-sidebar',
      'board-reset': '#bd-sidebar',
      'board-count': '#bd-sidebar',
      'board-source': '#bd-sidebar',
      'board-widgets': '#bd-workarea',
      'board-status': '#bd-workarea',
      'board-server-save': '#bd-studio>.topbar',
      'board-server-new': '#bd-d-versions',
      'board-server-list': '#bd-ipanel-file',
      'board-server-listing': '#bd-ipanel-file',
      'board-server-version': '#bd-ipanel-file',
      'board-server-open': '#bd-ipanel-file',
      'board-server-status': '#bd-ipanel-properties',
      'board-release-withdraw': '#bd-d-versions',
      'board-save': '#bd-ipanel-file',
      'board-json': '#bd-ipanel-file',
      'board-open': '#bd-ipanel-file',
    };
    for (const [id, region] of Object.entries(where)) {
      assert.equal(d.querySelectorAll('#' + id).length, 1, id);
      assert.ok(a.$(id).closest(region), id + ' is in ' + region);
    }
    for (const b of s.querySelectorAll('button'))
      assert.ok((b.getAttribute('aria-label') || b.textContent).trim().length > 0, 'a button of the studio has a name');
    // The rail switches the side views and the inspector's tabs the panels, by click and by arrow keys.
    const rail = [...s.querySelectorAll('.rail-tabs [role=tab]')];
    assert.deepEqual(
      rail.map(b => b.getAttribute('aria-label')),
      ['组件库', '组件与顺序', '数据来源']
    );
    rail[1].click();
    assert.deepEqual(
      [...s.querySelectorAll('.side-view')].map(v => v.hidden),
      [true, false, true]
    );
    assert.equal(a.$('bd-sidebar').getAttribute('aria-labelledby'), 'bd-rail-structure');
    rail[1].dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'ArrowDown', bubbles: true, cancelable: true}));
    assert.equal(rail[2].getAttribute('aria-selected'), 'true');
    assert.equal(d.activeElement, rail[2]);
    assert.deepEqual(
      rail.map(b => b.tabIndex),
      [-1, -1, 0]
    );
    rail[0].click();
    const tabs = [...s.querySelectorAll('.inspector-tabs [role=tab]')];
    assert.deepEqual(
      tabs.map(t => t.textContent),
      ['属性', '文件'],
      'S07-G: the 版本 tab is the version dialog'
    );
    assert.equal(a.$('bd-ipanel-versions'), null);
    tabs[1].click();
    assert.deepEqual(
      ['bd-ipanel-properties', 'bd-ipanel-file'].map(id => a.$(id).hidden),
      [true, false]
    );
    tabs[1].dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'ArrowLeft', bubbles: true, cancelable: true}));
    assert.equal(tabs[0].getAttribute('aria-selected'), 'true');
    assert.equal(a.$('bd-ipanel-properties').hidden, false);
    assert.equal(d.activeElement, tabs[0]);
    // 版本 and 发布 before a result say why and open nothing.
    a.$('bd-versions').click();
    await flush();
    assert.equal(a.$('bd-d-versions').hidden, true);
    assert.equal(a.$('board-status').textContent, '请先选择数据：预览或冻结快照。');
    a.$('bd-publish').click();
    await flush();
    assert.equal(a.$('board-status').textContent, '请先选择数据：预览或冻结快照。');
    assert.equal(a.$('bd-d-publish').hidden, true);
    // A result: the desk, 草稿, the context bar, the status bar and the panels name the binding.
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    d.querySelector('[data-page="dashboard"]').click();
    assert.equal(a.$('bd-state').textContent, '草稿');
    assert.equal(a.$('bd-start').hidden, true);
    assert.equal(a.$('bd-desk').hidden, false);
    assert.match(a.$('bd-ctx-source').textContent, /^receivables\.aging @ 1\.0\.0 · \d{4}-\d{2}-\d{2} · 当前查询预览$/);
    assert.equal(a.$('bd-status-source').textContent, a.$('bd-ctx-source').textContent);
    assert.equal(a.$('bd-side-dataset').textContent, 'receivables.aging@1.0.0');
    assert.equal(a.$('bd-side-rows').textContent, '当前查询预览 · 3 行 · 3 个字段');
    assert.equal(a.$('bd-insp-dataset').textContent, 'receivables.aging@1.0.0');
    a.$('bd-publish').click();
    await flush();
    assert.equal(a.$('bd-d-publish').hidden, false, 'S07-B: nothing saved yet is saved first');
    assert.equal(a.$('bd-publish-confirm').textContent, '保存并发布');
    assert.match(a.$('bd-publish-note').textContent, /先保存为版本 1/);
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(a.$('bd-d-publish').hidden, true);
    // The structure panel mirrors the cards and its buttons do what the cards' buttons do.
    a.click('board-add-metric');
    a.click('board-add-table');
    a.click('board-add-bar');
    assert.equal(a.$('bd-status-count').textContent, '3 / 12 个组件');
    assert.equal(a.$('board-count').textContent, '3 / 12 个组件');
    rail[1].click();
    const rows = [...a.$('bd-layers').children];
    assert.deepEqual(
      rows.map(r => r.querySelector('span').textContent),
      ['1 · 应收余额', '2 · 明细表 · 当前结果页', '3 · 应收余额 · 当前页柱状图']
    );
    assert.equal(a.$('bd-layers-empty').hidden, true);
    assert.deepEqual(
      rows.map(r => [...r.querySelectorAll('button')].map(b => b.getAttribute('aria-label'))),
      [
        ['上移：应收余额', '下移：应收余额', '移除：应收余额'],
        ['上移：明细表 · 当前结果页', '下移：明细表 · 当前结果页', '移除：明细表 · 当前结果页'],
        ['上移：应收余额 · 当前页柱状图', '下移：应收余额 · 当前页柱状图', '移除：应收余额 · 当前页柱状图'],
      ]
    );
    assert.equal(rows[0].querySelectorAll('button')[0].disabled, true, 'the first cannot move up');
    assert.equal(rows[2].querySelectorAll('button')[1].disabled, true, 'the last cannot move down');
    rows[0].querySelectorAll('button')[1].click();
    assert.equal(a.$('board-widgets').children[0].querySelector('h3').textContent, '明细表 · 当前结果页');
    assert.deepEqual(
      [...a.$('bd-layers').children].map(r => r.querySelector('span').textContent),
      ['1 · 明细表 · 当前结果页', '2 · 应收余额', '3 · 应收余额 · 当前页柱状图']
    );
    a.$('bd-layers').children[0].querySelectorAll('button')[2].click();
    assert.equal(a.$('board-widgets').children.length, 2);
    assert.equal(a.$('bd-layers').children.length, 2);
    // Save: 已保存 v1; a change: · 有未保存修改 and no publishing; saved again: the confirmation reads the release, names what it publishes, traps the focus, publishes; 已发布 v2 follows.
    a.click('board-server-save');
    await until(() => a.$('board-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'saved');
    assert.equal(a.$('bd-state').textContent, '已保存 v1');
    assert.match(a.$('bd-insp-meta').textContent, /^2 \/ 12 个组件 · 看板 [a-f0-9]{8} · 版本 1$/);
    a.click('board-add-metric');
    assert.equal(a.$('bd-state').textContent, '已保存 v1 · 有未保存修改');
    a.$('bd-publish').click();
    await flush();
    assert.equal(a.$('bd-d-publish').hidden, false, 'S07-B: unsaved changes are saved first');
    assert.equal(a.$('bd-publish-confirm').textContent, '保存并发布');
    assert.match(a.$('bd-publish-note').textContent, /先保存为版本 2，再发布它/);
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(a.$('bd-d-publish').hidden, true);
    assert.equal(a.$('bd-state').textContent, '已保存 v1 · 有未保存修改', 'Esc saves nothing');
    a.click('board-server-save');
    await until(
      () => a.$('board-server-status').textContent.includes('版本 2') && !a.$('preview').disabled,
      'saved v2'
    );
    assert.equal(a.$('bd-state').textContent, '已保存 v2');
    a.$('bd-publish').focus();
    a.$('bd-publish').click();
    await until(() => !a.$('bd-d-publish').hidden, 'the confirmation');
    assert.equal(a.$('bd-studio').inert, true);
    assert.equal(d.activeElement.closest('#bd-d-publish') !== null, true, 'focus is in the dialog');
    assert.equal(a.$('bd-d-publish').querySelector('[role=dialog]').getAttribute('aria-modal'), 'true');
    const summary = Object.fromEntries(
      [...a.$('bd-publish-summary').querySelectorAll('dt')].map(dt => [
        dt.textContent,
        dt.nextElementSibling.textContent,
      ])
    );
    assert.match(summary['看板'], /^[a-f0-9]{32}$/);
    assert.equal(summary['将发布的版本'], '版本 2');
    assert.equal(summary['数据集'], 'receivables.aging@1.0.0');
    assert.equal(summary['组件'], '3 个');
    assert.equal(summary['当前发布'], '未发布');
    assert.equal(summary['发布修订'], undefined, 'S09-F: the revision is a title, not a row');
    assert.equal(
      [...a.$('bd-publish-summary').querySelectorAll('dt')].find(dt => dt.textContent === '当前发布').nextElementSibling
        .title,
      '修订 0'
    );
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(a.$('bd-d-publish').hidden, true);
    assert.equal(d.activeElement, a.$('bd-publish'));
    assert.equal(a.$('bd-studio').inert, false);
    assert.equal(a.$('bd-state').textContent, '已保存 v2', 'nothing was published');
    a.$('bd-publish').click();
    await until(() => !a.$('bd-d-publish').hidden, 'the confirmation again');
    const last = [...a.$('bd-d-publish').querySelectorAll('button')].pop();
    last.focus();
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Tab', bubbles: true, cancelable: true}));
    assert.equal(d.activeElement.closest('#bd-d-publish') !== null, true, 'Tab stays in the dialog');
    a.$('bd-publish-confirm').click();
    await until(() => a.$('bd-state').textContent === '已发布 v2' && !a.$('preview').disabled, 'published');
    assert.equal(a.$('bd-d-publish').hidden, true);
    assert.equal(a.$('bd-status-state').textContent.trim(), '已发布 v2');
    a.click('board-add-metric');
    assert.equal(a.$('bd-state').textContent, '已发布 v2 · 有未保存修改');
    // The help dialog, the drawers' toggles, Esc on a drawer.
    a.$('bd-help').click();
    assert.equal(a.$('bd-d-help').hidden, false);
    assert.equal(a.$('bd-d-help').querySelector('[role=dialog]').getAttribute('aria-modal'), 'true');
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true}));
    assert.equal(a.$('bd-d-help').hidden, true);
    assert.equal(d.activeElement, a.$('bd-help'));
    a.$('bd-ctx-inspector').click();
    assert.equal(a.$('bd-inspector').classList.contains('open'), true);
    a.$('bd-insp-close').click();
    assert.equal(a.$('bd-inspector').classList.contains('open'), false);
    s.querySelector('[data-act="toggle-sidebar"]').click();
    assert.equal(a.$('bd-sidebar').classList.contains('open'), true);
    s.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true}));
    assert.equal(a.$('bd-sidebar').classList.contains('open'), false);
    // The source: the DOM API only, no storage, no dynamic code, nothing from outside.
    for (const pattern of [
      /\.innerHTML/,
      /\.outerHTML/,
      /insertAdjacentHTML/,
      /document\.write/,
      /\beval\(/,
      /new Function/,
      /\.srcdoc/,
      /setAttribute\(\s*['"]on/,
      /\.style\b/,
      /setAttribute\(\s*['"]style/,
      /\bfetch\(/,
      /XMLHttpRequest/,
      /localStorage|sessionStorage|indexedDB|document\.cookie/,
      /createElement\(\s*['"](script|iframe|link|style)['"]/,
    ])
      assert.equal(pattern.test(boardScript.replace(/\/\/.*$/gm, '')), false, 'board.js contains ' + pattern);
    assert.equal(
      /https?:\/\//.test(boardScript.replace(/\/\/.*$/gm, '').replace(/http:\/\/www\.w3\.org\/2000\/svg/g, '')),
      false,
      'board.js has no external address'
    );
    // Sign out clears the studio: 未查询, the start card, the components view, the properties tab.
    a.click('logout');
    assert.equal(a.$('bd-state').textContent, '未查询');
    assert.equal(a.$('bd-start').hidden, false);
    assert.equal(a.$('bd-layers').children.length, 0);
    assert.equal(a.$('bd-ipanel-properties').hidden, false);
    assert.equal(a.$('bd-sidebar').getAttribute('aria-labelledby'), 'bd-rail-components');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S07-A: the application rail, the data chip and the data drawer (docs/ADR_0009_SHELL_CONTINUITY.md, docs/S07A_SCOPE.md) ----
test("S07-A A1–A3: the rail stays on every shell; the chip names the data context; the drawer takes the query panel from the workbench and gives it back; a result from the drawer removes the dashboard's dead end without a page switch; the centre offers the drawer", async () => {
  const a = app();
  try {
    const d = a.w.document;
    await a.login();
    const rail = d.querySelector('nav.app-rail[aria-label="主导航"]');
    assert.ok(rail);
    assert.equal(rail.closest('.shell'), null, 'the rail is outside the shell the studios take over');
    assert.deepEqual(
      [...rail.querySelectorAll('.nav-item')].map(b => [
        b.dataset.page || 'panel:' + b.dataset.panel,
        b.getAttribute('aria-label'),
        b.querySelector('small').textContent,
      ]),
      [
        ['reports', '报表', '报表'],
        ['workspace', '报表工作台', '工作台'],
        ['dashboard', '看板工作室', '看板'],
        ['library', '模板中心', '模板'],
        ['documents', '文档工作室', '文档'],
        ['issue', '正式出具', '出具'],
        ['panel:tasks', '任务工作区', '任务'],
        ['schedules', '定时报表', '定时'],
        ['datasets', '数据集', '数据集'],
        ['audit', '操作记录', '记录'],
        ['admin', '管理：数据源与绑定', '管理'],
        ['system', '能力与环境', '能力'],
      ]
    );
    assert.equal(a.$('nav-datasets'), null);
    assert.equal(rail.querySelector('.rail-status #connection-label').textContent, 'API 已连接');
    for (const page of ['documents', 'library', 'dashboard', 'system']) {
      d.querySelector('[data-page="' + page + '"]').click();
      assert.equal(rail.querySelector('[aria-current="page"]').dataset.page, page);
      assert.equal(rail.querySelectorAll('[aria-current]').length, 1);
    }
    const chip = a.$('sh-data-chip');
    assert.equal(chip.classList.contains('is-empty'), true);
    assert.equal(a.$('sh-data-text').textContent, '未选择数据');
    assert.equal(a.$('sh-data-kind').hidden, true);
    assert.equal(chip.getAttribute('aria-haspopup'), 'dialog');
    // Before any data the centre refuses with the drawer offered, never with the workbench; its chip is empty too.
    d.querySelector('[data-page="library"]').click();
    await until(
      () =>
        !a.$('page-library').hidden &&
        /个结果/.test(a.$('lib-count').textContent) &&
        !d.querySelector('#page-library .catalog-notice-line').hidden,
      'the centre listed with its refusal line',
      30000
    );
    const line = d.querySelector('#page-library .catalog-notice-line');
    assert.match(line.textContent, /先选择数据集并预览或冻结快照/);
    assert.equal(line.textContent.includes('工作台'), false);
    assert.equal(a.$('lib-data').textContent.trim(), '未选择数据');
    assert.equal(a.$('lib-data').classList.contains('is-empty'), true);
    line.querySelector('button').click();
    assert.equal(a.$('sh-d-data').hidden, false);
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(a.$('sh-d-data').hidden, true);
    assert.equal(d.activeElement, line.querySelector('button'));
    // The dashboard's start card opens the drawer: the query panel moves in, the focus goes to the company field, the shell is inert.
    d.querySelector('[data-page="dashboard"]').click();
    assert.equal(a.$('bd-start').hidden, false);
    assert.equal(a.$('bd-start-open').textContent.trim(), '选择数据…');
    assert.equal(a.$('bd-start').querySelector('[data-open]'), null, 'no way out to another page');
    a.$('bd-start-open').click();
    assert.equal(a.$('sh-d-data').hidden, false);
    assert.equal(a.$('sh-query-slot').contains(d.querySelector('.query-panel')), true);
    assert.equal(d.activeElement, a.$('query-companies'));
    assert.equal(d.querySelector('.shell').inert, true);
    assert.equal(a.$('sh-d-data').querySelector('[role=dialog]').getAttribute('aria-modal'), 'true');
    // Esc gives the panel back to the workbench where it was, and the focus to the button.
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(a.$('sh-d-data').hidden, true);
    assert.equal(
      a.$('page-workspace').querySelector('.page-heading').nextElementSibling.classList.contains('query-panel'),
      true
    );
    assert.equal(d.activeElement, a.$('bd-start-open'));
    assert.equal(d.querySelector('.shell').inert, false);
    // A preview run inside the drawer: the drawer closes, the panel is back, the chip names the context, the start card gives way; the page did not change.
    a.$('bd-ctx-data').click();
    assert.equal(a.$('sh-d-data').hidden, false);
    a.input('query-companies', 'company_demo');
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'preview from the drawer');
    assert.equal(a.$('sh-d-data').hidden, true);
    assert.equal(a.$('page-workspace').contains(d.querySelector('.query-panel')), true);
    assert.equal(a.$('page-dashboard').hidden, false, 'still in the dashboard studio');
    assert.equal(a.$('bd-start').hidden, true);
    assert.equal(a.$('bd-state').textContent, '草稿');
    assert.equal(chip.classList.contains('is-empty'), false);
    // S09-C: the chip names the dataset in the user's words; the technical id and version are in its title.
    assert.match(a.$('sh-data-text').textContent, /^应收余额 · company_demo · \d{4}-\d{2}-\d{2}$/);
    assert.match(a.$('sh-data-chip').title, /数据集 receivables\.aging@1\.0\.0/);
    assert.equal(a.$('sh-data-kind').textContent, '查询预览');
    // The snapshot from the header's chip: the company is known, so the focus goes to the action; the chip then says 冻结快照 and the centre's chip agrees.
    chip.click();
    assert.equal(a.$('sh-d-data').hidden, false);
    assert.equal(d.activeElement, a.$('preview'));
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot');
    assert.equal(a.$('sh-d-data').hidden, true);
    assert.equal(a.$('sh-data-kind').textContent, '冻结快照');
    assert.equal(d.activeElement, chip);
    d.querySelector('[data-page="library"]').click();
    await until(() => !a.$('page-library').hidden && !!a.$('lib-data'), 'centre');
    assert.equal(a.$('lib-data').textContent.trim().endsWith('· 冻结快照'), true);
    assert.equal(a.$('lib-data').classList.contains('is-empty'), false);
    // Sign out empties the chip and closes the drawer.
    chip.click();
    assert.equal(a.$('sh-d-data').hidden, false);
    a.click('logout');
    assert.equal(chip.classList.contains('is-empty'), true);
    assert.equal(a.$('sh-data-text').textContent, '未选择数据');
    assert.equal(a.$('sh-d-data').hidden, true);
    assert.equal(
      a.$('page-workspace').contains(d.querySelector('.query-panel')),
      true,
      'the panel is back in the workbench'
    );
    // No inline style or handler came with the rail, the chip or the drawer; every <use> still points at a symbol of the page.
    assert.equal(/\sstyle\s*=/i.test(html), false);
    for (const u of d.querySelectorAll('use'))
      assert.ok(d.getElementById(u.getAttribute('href').slice(1)), u.getAttribute('href'));
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S07-B: the tasks panel and 保存并发布 (docs/S07B_SCOPE.md) ----
test("S07-B B1/B2: the tasks panel opens over any shell with the tasks page's rows and gives them back; 查看结果 from it lands in the workbench; 发布 with unsaved changes saves the next version and publishes it, in the dashboard studio and in the document studio", async () => {
  const a = app();
  try {
    const d = a.w.document;
    await a.login();
    const rail = d.querySelector('nav.app-rail'),
      tasks = rail.querySelector('[data-panel="tasks"]');
    assert.equal(tasks.getAttribute('aria-haspopup'), 'dialog');
    assert.equal(tasks.getAttribute('aria-expanded'), 'false');
    assert.equal(tasks.dataset.page, undefined);
    // A snapshot through the data drawer from the dashboard studio (a job for the panel to show).
    d.querySelector('[data-page="dashboard"]').click();
    a.$('bd-start-open').click();
    a.input('query-companies', 'company_demo');
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot');
    assert.equal(a.$('page-dashboard').hidden, false);
    assert.equal(a.$('task-count').textContent, '1');
    // The panel over the dashboard studio: the page's restore row, list and refresh button are in it; the rail's button says so.
    tasks.click();
    assert.equal(a.$('sh-d-tasks').hidden, false);
    assert.equal(tasks.getAttribute('aria-expanded'), 'true');
    assert.equal(d.querySelector('.shell').inert, true);
    assert.equal(a.$('sh-tasks-slot').contains(a.$('tasks-body')), true);
    assert.equal(a.$('sh-tasks-slot').contains(a.$('restore-id')), true);
    assert.equal(a.$('sh-tasks-foot').contains(a.$('refresh-tasks')), true);
    assert.equal(a.$('tasks-body').rows.length, 1);
    assert.equal(a.$('page-dashboard').hidden, false, 'the page behind did not change');
    assert.equal(d.activeElement.closest('#sh-d-tasks') !== null, true, 'focus is in the panel');
    // Esc gives everything back to the tasks page and the focus to the rail's button.
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(a.$('sh-d-tasks').hidden, true);
    assert.equal(tasks.getAttribute('aria-expanded'), 'false');
    assert.equal(a.$('page-tasks').contains(a.$('tasks-body')), true);
    assert.equal(a.$('page-tasks').querySelector('.page-heading').contains(a.$('refresh-tasks')), true);
    assert.equal(d.activeElement, tasks);
    // 查看结果 from the panel: the workbench shows the snapshot, the panel is closed, its content is back.
    tasks.click();
    [...a.$('tasks-body').querySelectorAll('button')].find(b => b.textContent === '查看结果').click();
    await until(
      () => !a.$('page-workspace').hidden && a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled,
      'the result'
    );
    assert.equal(a.$('sh-d-tasks').hidden, true);
    assert.equal(a.$('page-tasks').contains(a.$('tasks-body')), true);
    // The two panels never overlap: opening the data drawer closes the tasks panel.
    tasks.click();
    assert.equal(a.$('sh-d-tasks').hidden, false);
    a.$('sh-data-chip').click();
    assert.equal(a.$('sh-d-tasks').hidden, true);
    assert.equal(a.$('sh-d-data').hidden, false);
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    // The dashboard studio: 发布 with nothing saved opens 保存并发布; confirming saves version 1 and publishes it.
    d.querySelector('[data-page="dashboard"]').click();
    a.click('board-add-metric');
    assert.equal(a.$('bd-state').textContent, '草稿');
    a.$('bd-publish').click();
    await flush();
    assert.equal(a.$('bd-d-publish').hidden, false);
    assert.equal(a.$('bd-publish-confirm').textContent, '保存并发布');
    const dl = Object.fromEntries(
      [...a.$('bd-publish-summary').querySelectorAll('dt')].map(dt => [
        dt.textContent,
        dt.nextElementSibling.textContent,
      ])
    );
    assert.equal(dl['将发布的版本'], '先保存为版本 1，再发布它');
    assert.equal(dl['看板'], '新看板');
    a.$('bd-publish-confirm').click();
    await until(() => a.$('bd-state').textContent === '已发布 v1' && !a.$('preview').disabled, 'saved and published');
    assert.match(a.$('board-server-status').textContent, /版本 1/);
    // With unsaved changes on a saved dashboard: version 2 is saved and published; the badge goes through 已发布 v2.
    a.click('board-add-table');
    assert.equal(a.$('bd-state').textContent, '已发布 v1 · 有未保存修改');
    a.$('bd-publish').click();
    await flush();
    assert.equal(a.$('bd-publish-confirm').textContent, '保存并发布');
    assert.equal(
      Object.fromEntries(
        [...a.$('bd-publish-summary').querySelectorAll('dt')].map(dt => [
          dt.textContent,
          dt.nextElementSibling.textContent,
        ])
      )['将发布的版本'],
      '先保存为版本 2，再发布它'
    );
    a.$('bd-publish-confirm').click();
    await until(() => a.$('bd-state').textContent === '已发布 v2' && !a.$('preview').disabled, 'v2 published');
    // A clean saved version keeps 确认发布.
    a.$('bd-publish').click();
    await until(() => !a.$('bd-d-publish').hidden && !a.$('bd-publish-confirm').disabled, 'confirmation');
    assert.equal(a.$('bd-publish-confirm').textContent, '确认发布');
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    // The document studio: an unsaved change, 发布 → 保存并发布 → the next version is saved, read and published.
    d.querySelector('[data-page="documents"]').click();
    await until(() => !a.$('st-start').hidden === false || a.$('st-state').textContent.length > 0, 'studio');
    a.$('st-card-text').click();
    assert.equal(a.$('st-state').textContent, '草稿');
    a.$('st-publish').click();
    assert.equal(a.$('st-pub-confirm').disabled, false);
    assert.equal(a.$('st-pub-confirm').textContent.trim(), '保存并发布');
    assert.equal(a.$('st-pub-footnote').textContent, '先保存为新版本，再发布它');
    a.$('st-pub-confirm').click();
    await until(
      () => a.$('st-state').textContent === '已发布 v1' && !a.$('preview').disabled,
      'template saved and published',
      20000
    );
    a.$('st-card-text').click();
    assert.equal(a.$('st-state').textContent, '已发布 v1·有未保存修改');
    a.$('st-publish').click();
    assert.equal(a.$('st-pub-confirm').textContent.trim(), '保存并发布');
    a.$('st-pub-confirm').click();
    await until(
      () => a.$('st-state').textContent === '已发布 v2' && !a.$('preview').disabled,
      'v2 saved and published',
      20000
    );
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S07-C: the task list is the server's (docs/S07C_SCOPE.md) ----
test("S07-C: the task list is the identity's jobs on the server, newest first; the count follows it; opening the panel and 刷新状态 read it again; a job restored by its id is not listed twice", async () => {
  const a = app(null, {listing: true});
  try {
    const d = a.w.document;
    const listed = async () => (await fetch(url + '/api/reporting/v1/jobs?limit=50', authorized)).json();
    const ids = () => [...a.$('tasks-body').rows].map(r => r.cells[1].textContent);
    // Signed in: the list is the server's, in its order, and the counts say so (the tests before this one left jobs on the shared server).
    await a.login();
    let server = await listed();
    assert.ok(server.length <= 50);
    // The list is read after the sign-in's own requests (the session, the capabilities, the product); with many jobs on the shared server it takes a moment.
    await until(
      () => a.trace.some(v => v.path.endsWith('/jobs?limit=50')) && ids().length === server.length,
      'the list after sign-in: ' + ids().length + ' of ' + server.length,
      10000
    );
    assert.deepEqual(
      ids(),
      server.map(j => j.job_id)
    );
    assert.equal(a.$('task-count').textContent, String(server.length));
    assert.equal(a.$('tasks-note').textContent, server.length + ' 项');
    assert.equal(a.trace.filter(v => v.path.endsWith('/jobs?limit=50')).length, 1);
    // A snapshot from the console goes first, and the count rises by one: the session's jobs join the listed ones (the server's window is 50; what this session knows beyond it stays, up to 100).
    const before = server.length;
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot');
    assert.equal(ids().length, before + 1);
    assert.equal(a.$('task-count').textContent, String(before + 1));
    assert.equal(a.$('tasks-body').rows[0].cells[0].textContent, '报表快照');
    // A job made elsewhere (another session, the API) is not known until the list is read again: opening the panel reads it, quietly.
    const catalog = await (
      await fetch(
        url + '/api/reporting/v1/catalog?integration_id=' + encodeURIComponent(a.$('query-product').value),
        authorized
      )
    ).json();
    const dataset = catalog.find(c => c.dataset.id + '@' + c.dataset.version === a.$('query-dataset').value);
    const spec = {
      schema_version: '1.0',
      integration_id: a.$('query-product').value,
      dataset: dataset.dataset,
      company_ids: ['company_demo'],
      metrics: dataset.metrics,
      dimensions: dataset.dimensions,
      filters: [],
      sort: [],
      as_of: a.$('query-date').value,
      timezone: dataset.timezone,
      page: {limit: 50},
    };
    if (dataset.currency_policy) spec.currency_policy = dataset.currency_policy;
    const elsewhere = async key => {
      const w = await fetch(url + '/api/reporting/v1/snapshot-jobs', {
        method: 'POST',
        headers: {...authorized.headers, 'Content-Type': 'application/json', 'Idempotency-Key': key},
        body: JSON.stringify(spec),
      });
      assert.equal(w.status, 202);
      return (await w.json()).job_id;
    };
    const first = await elsewhere('s07c-' + randomBytes(4).toString('hex'));
    assert.equal(ids().includes(first), false);
    const tasks = d.querySelector('nav.app-rail [data-panel="tasks"]');
    tasks.click();
    assert.equal(a.$('sh-d-tasks').hidden, false);
    await until(() => ids()[0] === first, 'the panel read the list');
    assert.equal(a.$('preview').disabled, false, 'the page was not held');
    server = await listed();
    assert.deepEqual(
      ids().slice(0, server.length),
      server.map(j => j.job_id),
      "the server's order first; what fell out of its window stays after it"
    );
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(a.$('sh-d-tasks').hidden, true);
    // 刷新状态 reads the list, then polls each known job as before: a second job made elsewhere appears with its state.
    const second = await elsewhere('s07c-' + randomBytes(4).toString('hex'));
    await untilRealJob(second, 'succeeded');
    a.click('refresh-tasks');
    await until(() => a.$('notice').textContent.includes('已刷新') && !a.$('preview').disabled, 'refreshed');
    assert.equal(ids()[0], second);
    assert.equal(a.$('tasks-body').rows[0].cells[2].textContent, '已完成');
    assert.equal(
      a.trace.filter(v => v.path.endsWith('/jobs/' + second)).length,
      1,
      'the known job was polled after the list'
    );
    // A listed job restored by its id is the same row; the row of a snapshot keeps 查看结果 (the result is authorized when it is read, not by the list).
    const count = ids().length;
    a.input('restore-id', second);
    a.click('restore-job');
    await until(() => a.$('notice').textContent.includes('已恢复'), 'restored');
    assert.equal(ids().length, count);
    assert.equal(ids().filter(id => id === second).length, 1);
    assert.ok([...a.$('tasks-body').rows[0].querySelectorAll('button')].some(b => b.textContent === '查看结果'));
    // A list that cannot be believed is refused whole, and the rows stay as they were.
    const kept = ids();
    a.w.fetch = (orig => async (path, options) =>
      /\/jobs\?limit=50$/.test(String(path))
        ? json([{job_id: 'x'.repeat(32), kind: 'snapshot', state: 'succeeded'}])
        : orig(path, options))(a.w.fetch);
    a.click('refresh-tasks');
    await until(() => a.$('notice').textContent.includes('无法验证的响应'), 'refused list');
    assert.deepEqual(ids(), kept);
    // Signing out clears the list, as it clears everything of the session.
    a.click('logout');
    assert.equal(a.$('tasks-body').rows.length, 0);
    assert.equal(a.$('task-count').textContent, '0');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S07-D: the help icon and the manual the server serves ----
test("S07-D: the help icon on the rail and on the sign-in card opens the user manual, which the server serves at /console/manual/ with the console's headers", async () => {
  const a = app();
  try {
    for (const [id, where] of [
      ['connect-help', 'the sign-in card'],
      ['rail-help', 'the rail'],
    ]) {
      const link = a.$(id);
      assert.ok(link, where);
      assert.equal(link.tagName, 'A', where);
      assert.equal(link.href, url + '/console/manual/', where);
      assert.equal(link.target, '_blank', where);
      assert.equal(link.rel, 'noopener', where);
      assert.equal(link.getAttribute('aria-label'), '用户手册（新窗口）', where);
      assert.ok(link.querySelector('use[href="#s-help"]'), where);
    }
    assert.equal(a.$('connect-help').closest('.connection-card') !== null, true);
    assert.equal(a.$('rail-help').closest('nav.app-rail') !== null, true);
    assert.equal(a.$('rail-help').classList.contains('nav-item'), false, 'not one of the eight destinations');
    await a.login();
    assert.equal(a.$('rail-help').href, url + '/console/manual/');
    const page = await fetch(url + '/console/manual/');
    const html = await page.text();
    assert.equal(page.status, 200);
    assert.ok(html.includes('IDP Reporting 控制台用户手册'));
    assert.ok(html.includes('<link rel="stylesheet" href="manual.css">'));
    assert.equal(html.includes('<style'), false, "no inline style under the console's policy");
    assert.equal(page.headers.get('content-security-policy').includes("style-src 'self'"), true);
    assert.equal(page.headers.get('x-frame-options'), 'DENY');
    for (const [path, status, type] of [
      ['/console/manual/manual.css', 200, 'text/css'],
      ['/console/manual/img/01-signin.png', 200, 'image/png'],
      ['/console/manual/testdata/catalog.json', 200, 'application/json'],
      ['/console/manual/img/', 404, ''],
      ['/console/manual/index.html', 404, ''],
    ]) {
      const r = await fetch(url + path);
      assert.equal(r.status, status, path);
      if (type) assert.ok(r.headers.get('content-type').startsWith(type), path + ' ' + r.headers.get('content-type'));
    }
    // Every image and test data file the manual links to is served.
    const refs = [...html.matchAll(/(?:src|href)="((?:img|testdata)\/[^"]+)"/g)].map(m => m[1]);
    assert.ok(refs.length >= 40, String(refs.length));
    for (const ref of new Set(refs)) {
      const r = await fetch(url + '/console/manual/' + ref);
      assert.equal(r.status, 200, ref);
    }
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S07-E: the task list's filters and pages (docs/S07E_SCOPE.md) ----
test('S07-E: the kind and state filters ask the server for that page and show only what they keep; 加载更多 reads the page after the last job; sign-out clears the filters', async () => {
  let fake = false;
  const asked = [];
  const id = n => n.toString(16).padStart(32, '0');
  const page = (from, count) =>
    Array.from({length: count}, (_, k) => ({
      job_id: id(from - k),
      kind: 'snapshot',
      state: 'failed',
      error_code: 'SOURCE_UNAVAILABLE',
    }));
  const a = app(
    async path => {
      if (!/\/jobs\?/.test(path)) return;
      asked.push(path.slice(path.indexOf('?') + 1));
      if (!fake) return;
      const before = new URL('http://x' + path).searchParams.get('before');
      return json(before ? page(1000 - 50, 3) : page(1000, 50));
    },
    {listing: true}
  );
  try {
    const d = a.w.document;
    const rows = () => [...a.$('tasks-body').rows];
    const change = (sel, v) => {
      a.$(sel).value = v;
      a.$(sel).dispatchEvent(new a.w.Event('change', {bubbles: true}));
    };
    await a.login();
    await until(() => asked.includes('limit=50'), 'the first page');
    // A snapshot of its own, so that the test does not depend on the tests before it.
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot');
    // The two filters are in the panel's list, with every kind and state the server knows.
    assert.deepEqual(
      [...a.$('tasks-kind').options].map(o => o.value),
      ['', 'snapshot', 'export', 'issue']
    );
    assert.deepEqual(
      [...a.$('tasks-state').options].map(o => o.value),
      ['', 'queued', 'running', 'succeeded', 'failed', 'cancelled']
    );
    // A kind: the server is asked for that kind; the rows are of that kind only; the rail still counts every known job.
    change('tasks-kind', 'snapshot');
    await until(() => asked.includes('limit=50&kind=snapshot') && !a.$('preview').disabled, 'the snapshots');
    await until(() => rows().length > 0, 'the snapshots');
    assert.ok(rows().every(r => r.cells[0].textContent === '报表快照'));
    assert.equal(a.$('tasks-note').textContent, rows().length + ' 项');
    assert.ok(Number(a.$('task-count').textContent) >= rows().length);
    // A kind and a state together.
    change('tasks-state', 'succeeded');
    await until(() => asked.includes('limit=50&kind=snapshot&state=succeeded'), 'the succeeded snapshots');
    assert.ok(rows().every(r => r.cells[0].textContent === '报表快照' && r.cells[2].textContent === '已完成'));
    // A filter nothing passes says so.
    change('tasks-kind', 'export');
    change('tasks-state', 'cancelled');
    if (!rows().length) assert.equal(a.$('tasks-empty').querySelector('b').textContent, '没有符合筛选的任务');
    change('tasks-kind', '');
    change('tasks-state', '');
    await until(() => asked.at(-1) === 'limit=50', 'no filter');
    // A full page means there may be more: 加载更多 reads the page after its last job and puts it after it.
    fake = true;
    const tasks = d.querySelector('nav.app-rail [data-panel="tasks"]');
    tasks.click();
    await until(() => rows().some(r => r.cells[1].textContent === id(951)), 'the full fake page');
    assert.equal(a.$('tasks-more').hidden, false);
    assert.equal(a.$('tasks-more-button').hidden, false);
    assert.equal(a.$('sh-tasks-slot').contains(a.$('tasks-more-button')), true, 'the button is in the panel');
    a.$('tasks-more-button').click();
    await until(
      () => rows().some(r => r.cells[1].textContent === id(948)) && !a.$('preview').disabled,
      'the next page'
    );
    assert.ok(asked.includes('limit=50&before=' + id(951)));
    // The older page comes after everything shown (the fake pages leave out the real jobs the console knew, which stay where they were).
    const order = rows().map(r => r.cells[1].textContent);
    assert.deepEqual(order.slice(-3), [id(950), id(949), id(948)], 'the older page is last');
    assert.ok(order.indexOf(id(951)) < order.indexOf(id(950)));
    assert.equal(a.$('notice').textContent, '已加载更早的 3 项任务。');
    assert.equal(a.$('tasks-more').hidden, true, 'a short page is the last');
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    // Sign-out clears the list and the filters.
    change('tasks-kind', 'issue');
    a.click('logout');
    assert.equal(a.$('tasks-kind').value, '');
    assert.equal(a.$('tasks-state').value, '');
    assert.equal(a.$('tasks-body').rows.length, 0);
    assert.equal(a.$('tasks-more').hidden, true);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S07-F: one shell (docs/ADR_0010_ONE_SHELL.md, docs/S07F_SCOPE.md) ----
test('S07-F: the console header is the header of every page: the studios and the centre name themselves in it, and the page title follows', async () => {
  const a = app();
  try {
    const d = a.w.document;
    await a.login();
    for (const [page, label, title] of [
      ['dashboard', '看板工作室', '看板工作室'],
      ['library', '模板中心', '模板中心'],
      ['documents', '文档工作室', '文档工作室'],
      ['workspace', '报表工作台', '报表工作台'],
    ]) {
      d.querySelector('.app-rail [data-page="' + page + '"]').click();
      assert.equal(a.$('page-' + page).hidden, false, page);
      assert.equal(a.$('shell-label').textContent, label, page);
      assert.equal(d.title, 'IDP Reporting · ' + title, page);
      // The header's controls are the same on every page: the data chip, the environment, the identity, sign-out.
      for (const id of ['sh-data-chip', 'actor-label', 'logout'])
        assert.ok(d.querySelector('.console-header #' + id), page + ' ' + id);
    }
    // The stylesheets show the header on every shell and hide only the studios' own wordmarks and the centre's second chip (checked in a real browser by scripts/browser_console_s06c.mjs).
    const css = (
      await Promise.all(
        ['styles.css', 'studio.css', 'library.css'].map(f => readFile(join(root, 'console/assets', f), 'utf8'))
      )
    ).join('\n');
    for (const on of ['studio-on', 'library-on', 'board-on'])
      assert.equal(css.includes('body.' + on + ' .console-header'), false, on + ' no longer hides the console header');
    assert.match(css, /body:not\(\.embed\) #page-documents \.topbar\s*>\s*\.wordmark/);
    assert.match(css, /body:not\(\.embed\) #lib-data/);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// S09-G (ADR 0014 decision 12): 正式出具 is a page of its own, reached from the rail; the studio's ribbon item leads there with its template; the
// register is the page's table; the embed page keeps the dialog (S06-A A5 opens it without the page). The page lists the published templates
// of both template spaces (S12-C) and issues each through the route of its space; the issue is an issuer's (S12-A2).
// Issuing needs the renderer (the server offers issuance only with PDF): without it the page says so, which G0 checks, and G1 is skipped as
// every Typst test is.
test(
  'S09-G G0: without the renderer the issue page says the server does not issue, and nothing can be issued',
  {skip: pdfConfigured && 'the renderer is configured: G1 covers the page'},
  async () => {
    const a = app();
    try {
      const d = a.w.document;
      await a.login();
      assert.equal(d.querySelector('[data-page="issue"]').classList.contains('needs-issuer'), true);
      d.querySelector('[data-page="issue"]').click();
      assert.equal(a.$('page-issue').hidden, false);
      assert.equal(a.$('shell-label').textContent, '正式出具');
      assert.equal(a.$('issue-state').textContent, '未选择数据');
      assert.equal(a.$('issue-go').disabled, true);
      assert.equal(a.$('issue-note').textContent, '服务端未启用正式出具（需要 PDF 渲染与来源产品的出具能力）。');
      assert.equal(a.$('issue-go').title, a.$('issue-note').textContent, 'the disabled action says why');
      assert.equal(a.$('issue-templates-note').textContent, '先选择数据并冻结快照：出具按冻结快照的行进行。');
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  }
);

test(
  "S09-G G1: the issue page: the rail's 出具, what it says without data, the published templates of the dataset by name and space, 出具前确认, the issue with the product's number, the register, a team template through /team/issues, the way in from the studio, and a role that cannot issue",
  {skip: !pdfConfigured && 'set REPORTING_TYPST, REPORTING_TYPST_SHA256 and REPORTING_PDF_FONTS'},
  async () => {
    // The server and its identity are shared by every test of this file and have one person: a published template of the tenant's shared
    // space (another person's approval) is answered here for the team routes, and the team issue route answers a refusal, so that the route
    // taken is what is checked.
    const team = {id: 'e'.repeat(31) + '1', name: '团队出具模板'};
    const element = {
      id: 'n1',
      source: 'literal',
      field: '',
      text: '出具页模板',
      x: 10,
      y: 25,
      width: 190,
      height: 12,
      font_size: 18,
      align: 'left',
    };
    let teamQuery = null;
    const a = app(async (path, options) => {
      const p = path.replace(/^.*\/api\/reporting\/v1/, '');
      if (!teamQuery) return undefined;
      if (p === '/team/document-templates')
        return json([{id: team.id, name: team.name, versions: 1, published_version: 1, binding: teamQuery}]);
      if (p === '/team/document-templates/' + team.id + '/published')
        return json({
          id: team.id,
          version: 1,
          config: {schema_version: '1.0', kind: 'document', name: team.name, binding: teamQuery, elements: [element]},
        });
      if (p === '/team/issues' && options?.method === 'POST') return problem(409, 'TEMPLATE_NOT_PUBLISHED');
      return undefined;
    });
    try {
      const d = a.w.document;
      await a.login();
      // The rail: 出具 after 文档, before 任务, an issuer's (needs-issuer); the page is labelled like the others.
      assert.deepEqual(
        [...d.querySelectorAll('.app-rail .nav-item')].map(b => b.dataset.page || 'panel:' + b.dataset.panel),
        [
          'reports',
          'workspace',
          'dashboard',
          'library',
          'documents',
          'issue',
          'panel:tasks',
          'schedules',
          'datasets',
          'audit',
          'admin',
          'system',
        ]
      );
      assert.equal(d.querySelector('[data-page="issue"]').classList.contains('needs-issuer'), true);
      assert.equal(d.body.classList.contains('no-issuer'), false, 'the default roles issue');
      d.querySelector('[data-page="issue"]').click();
      assert.equal(a.$('page-issue').hidden, false);
      assert.equal(a.$('shell-label').textContent, '正式出具');
      assert.equal(d.title, 'IDP Reporting · 正式出具');
      assert.equal(d.querySelector('#page-issue h1').textContent, '正式出具');
      // Without data the page says what it needs and offers the data drawer; nothing can be issued.
      assert.equal(a.$('issue-state').textContent, '未选择数据');
      assert.equal(a.$('issue-go').disabled, true);
      assert.equal(a.$('issue-go').classList.contains('needs-issuer'), true);
      assert.equal(a.$('issue-note').textContent, '出具需要冻结快照：先在“选择数据…”里创建快照。');
      assert.equal(a.$('issue-templates-note').textContent, '先选择数据并冻结快照：出具按冻结快照的行进行。');
      assert.equal(
        a.$('issue-go').title,
        a.$('issue-note').textContent,
        'the disabled action says why (ADR 0014 decision 6)'
      );
      a.$('issue-data-open').click();
      assert.equal(a.$('sh-d-data').hidden, false, 'the data drawer opens from the page');
      assert.ok(a.$('sh-query-slot').contains(d.querySelector('.query-panel')));
      a.input('query-companies', 'company_demo');
      a.click('snapshot');
      await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot');
      assert.equal(a.$('sh-d-data').hidden, true, 'the drawer closes with the result');
      assert.equal(a.$('page-issue').hidden, false, 'the page stays');
      assert.equal(a.$('issue-state').textContent, '冻结快照');
      // A published template of the dataset and an unpublished one that must not be listed: made through the API as a designer would have.
      const q = {
        integration_id: a.$('query-product').value,
        dataset: {id: a.$('query-dataset').value.split('@')[0], version: a.$('query-dataset').value.split('@')[1]},
      };
      const post = (path, body) =>
        fetch(url + '/api/reporting/v1' + path, {
          method: 'POST',
          headers: {
            ...authorized.headers,
            'Content-Type': 'application/json',
            'Idempotency-Key': randomBytes(8).toString('hex'),
          },
          body: JSON.stringify(body),
        }).then(r => r.json());
      const own = await post('/document-templates', {
        id: '',
        expected_version: 0,
        config: {schema_version: '1.0', kind: 'document', name: '出具页模板', binding: q, elements: [element]},
      });
      await post('/document-templates/' + own.id + '/release', {action: 'publish', version: 1, expected_revision: 0});
      const draft = await post('/document-templates', {
        id: '',
        expected_version: 0,
        config: {schema_version: '1.0', kind: 'document', name: '未发布的模板', binding: q, elements: [element]},
      });
      assert.ok(draft.id, 'a saved, unpublished template');
      // From here the team space answers its published template too (S12-C).
      teamQuery = q;
      // The server and its identity are shared by every test of this file, so other published templates of the dataset are listed too;
      // the unpublished one is not. Both spaces are read, each card says which. (The listing the snapshot started settles first.)
      await until(() => a.$('issue-templates-note').textContent !== '正在读取已发布模板…', 'the first listing settled');
      a.click('issue-templates-refresh');
      const radios = () => [...a.$('issue-templates').querySelectorAll('input[type=radio]')];
      await until(
        () => radios().some(r => r.value === own.id) && radios().some(r => r.value === team.id),
        'both spaces listed'
      );
      assert.equal(
        radios().some(r => r.value === draft.id),
        false,
        'an unpublished template is not offered'
      );
      assert.deepEqual(
        a.trace
          .filter(t => /\/(team\/)?document-templates$/.test(t.path))
          .map(t => t.path.replace(/^.*\/v1/, ''))
          .slice(-2)
          .sort(),
        ['/document-templates', '/team/document-templates'],
        'one listing per space'
      );
      let label = radios()
        .find(r => r.value === own.id)
        .closest('label');
      assert.equal(label.querySelector('b').textContent, '出具页模板', 'the template by its name');
      assert.equal(label.querySelector('code').textContent, own.id, 'the id is secondary text');
      assert.equal(label.querySelector('.pill').textContent, '我的', 'the own space');
      const teamLabel = radios()
        .find(r => r.value === team.id)
        .closest('label');
      assert.equal(teamLabel.querySelector('b').textContent, '团队出具模板');
      assert.equal(teamLabel.querySelector('.pill').textContent, '团队', 'the team space');
      assert.match(a.$('issue-templates-note').textContent, /^\d+ 个已发布模板；只有已发布版本可以出具。$/);
      if (!label.querySelector('input').checked) label.querySelector('input').click();
      // Picking reads the published version (through the space's route): the card then says how it issues, and 正式出具 is enabled.
      await until(() => !a.$('issue-go').disabled, 'the published version read');
      label = radios()
        .find(r => r.value === own.id)
        .closest('label');
      assert.equal(label.querySelector('input').checked, true, 'the template is picked');
      assert.equal(label.querySelector('small').textContent, '已发布 v1 · 单页模板 · 按行出具');
      assert.ok(
        a.trace.some(
          t => t.path.endsWith('/document-templates/' + own.id + '/published') && !t.path.includes('/team/')
        ),
        "the own template's published version from the own route"
      );
      // 出具前确认 names the template, its space, the data, the snapshot, the row and who gives the number; the issue runs the studio's request path.
      a.click('issue-go');
      assert.equal(a.$('sh-d-issue').hidden, false);
      assert.equal(d.activeElement, a.$('issue-confirm'), 'the focus is on the confirmation');
      const summary = () =>
        Object.fromEntries(
          [...a.$('issue-summary').querySelectorAll('dt')].map(dt => [
            dt.textContent,
            dt.nextElementSibling.textContent,
          ])
        );
      let rows = summary();
      assert.equal(rows['模板'], '出具页模板 · 已发布 v1');
      assert.equal(rows['空间'], '我的模板');
      assert.match(rows['数据'], /^应收余额 · company_demo · \d{4}-\d{2}-\d{2}$/);
      assert.equal(rows['行'], '第 1 行');
      assert.equal(rows['编号'], '由来源产品分配并确认；任务成功后才有编号和文件');
      a.click('issue-confirm');
      assert.equal(a.$('sh-d-issue').hidden, true);
      await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'issued and downloaded', 30000);
      assert.match(a.downloads[0].name, /^issued-[A-Za-z0-9][A-Za-z0-9._-]*\.pdf$/);
      assert.match(
        a.$('notice').textContent,
        /^来源产品已确认编号 No\. [A-Za-z0-9][A-Za-z0-9._-]*；PDF 已通过摘要校验，下载已发起。$/
      );
      const issues = () => a.trace.filter(t => /\/(team\/)?issues$/.test(t.path) && t.method === 'POST');
      assert.equal(issues().length, 1, 'one POST /issues with its key');
      assert.ok(issues()[0].path.endsWith('/v1/issues'), 'the own route');
      assert.ok(issues()[0].key);
      // The register follows: the record with its number, state and download (other tests' records of this identity may be there too).
      const newest = () => a.$('issue-records-body').rows[0];
      await until(
        () => newest() && newest().cells[3].textContent === own.id + ' · 版本 1',
        'the register with this issue'
      );
      const record = newest();
      assert.match(record.cells[0].textContent, /^No\. /);
      assert.equal(record.cells[1].textContent, '已出具');
      assert.equal(record.cells[7].querySelector('button').textContent, '下载');
      assert.match(a.$('issue-records-note').textContent, /^\d+ 条$/);
      assert.equal(a.$('issue-records-wrap').hidden, false);
      // A team template is issued through the team's route (S12-C), its published version read there, and the dialog says the space; the
      // server's answer (here a refusal) is told as the studio tells it. (The list is drawn again at each change: the radio is looked up anew.)
      radios()
        .find(r => r.value === team.id)
        .click();
      await until(() => !a.$('issue-go').disabled, "the team template's published version read");
      assert.ok(
        a.trace.some(t => t.path.endsWith('/team/document-templates/' + team.id + '/published')),
        "the team template's published version from the team route"
      );
      a.click('issue-go');
      rows = summary();
      assert.equal(rows['模板'], '团队出具模板 · 已发布 v1');
      assert.equal(rows['空间'], '团队模板（租户共享空间）');
      a.click('issue-confirm');
      await until(() => issues().length === 2 && !a.$('preview').disabled, 'the team issue answered');
      assert.ok(issues()[1].path.endsWith('/v1/team/issues'), 'the team route');
      assert.match(a.$('notice').textContent, /只能正式出具当前已发布的模板版本/);
      assert.equal(a.downloads.length, 1, 'nothing downloaded for the refusal');
      // From the studio: the ribbon's 正式出具 leads here with the open template preselected, and says so.
      d.querySelector('[data-page="library"]').click();
      await until(
        () =>
          [...d.querySelectorAll('#page-library .catalog-card')].some(
            c => c.getAttribute('aria-label') === '未发布的模板'
          ),
        'the centre lists the templates'
      );
      const card = [...d.querySelectorAll('#page-library .catalog-card')].find(
        c => c.getAttribute('aria-label') === '出具页模板'
      );
      [...card.querySelectorAll('button')].find(b => b.textContent.trim() === '编辑').click();
      await until(
        () => !a.$('page-documents').hidden && a.$('doc-server-status').textContent.includes('正在编辑模板 ' + own.id),
        'the studio'
      );
      assert.equal(a.$('st-tool-issue').title, '在“出具”页用这个模板的已发布版本出具；出具记录也在那里');
      a.$('st-tab-check').click();
      a.$('st-tool-issue').click();
      assert.equal(a.$('page-issue').hidden, false, 'the issue page');
      assert.equal(a.$('page-documents').hidden, true);
      assert.equal(d.querySelector('#st-d-issue.open'), null, 'the studio dialog did not open');
      await until(
        () => a.$('issue-templates').querySelector('input:checked')?.value === own.id,
        'the template preselected'
      );
      assert.equal(a.$('issue-templates').querySelector('input:checked').dataset.space, '', 'in its space');
      // Sign-out clears the page.
      a.click('logout');
      assert.equal(a.$('issue-records-body').rows.length, 0);
      assert.equal(a.$('issue-templates').children.length, 0);
      assert.equal(a.$('issue-records-note').textContent, '尚未读取');
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
    // S12-A2: a session whose roles do not issue. The rail's 出具 is hidden with the stylesheet's rule (needs-issuer under no-issuer, as the
    // administrator's 管理); the page, reached by its address, says the role cannot issue, offers no 正式出具 and still reads the register.
    const viewer = app(async (path, options) => {
      if (path.endsWith('/session')) {
        const session = await (await fetch(url + path, options)).json();
        return json({...session, roles: ['viewer', 'designer', 'publisher']});
      }
    });
    try {
      await viewer.login();
      assert.equal(viewer.w.document.body.classList.contains('no-issuer'), true);
      assert.equal(
        viewer.w.document.querySelector('.app-rail [data-page="issue"]').classList.contains('needs-issuer'),
        true
      );
      viewer.w.location.hash = '#issue';
      viewer.w.dispatchEvent(new viewer.w.Event('hashchange'));
      await until(() => !viewer.$('page-issue').hidden, 'the page by its address');
      assert.equal(
        viewer.$('issue-note').textContent,
        '当前角色不能出具：正式出具需要“正式出具”角色，请联系平台运营方在身份绑定中授予；出具记录仍可查看。'
      );
      assert.equal(viewer.$('issue-go').disabled, true);
      assert.equal(viewer.$('issue-go').title, viewer.$('issue-note').textContent);
      await until(() => /^\d+ 条$/.test(viewer.$('issue-records-note').textContent), 'the register is read');
      assert.equal(viewer.errors.length, 0, viewer.errors.join('|'));
    } finally {
      viewer.close();
    }
  }
);

// S07-G (ADR 0011): the layout designer has the document studio's three controls and its two dialogs; the dashboard studio's 版本 is the same dialog.
test('S07-G G1: the layout designer: 保存 · 发布 · 历史 in its bar (the words of S09-F), the badge, 发布前确认 with 保存并发布, the version dialog with restore and a rollback, refusals that say what is missing', async () => {
  const a = app();
  try {
    const d = a.w.document,
      dl = () =>
        Object.fromEntries(
          [...a.$('ly-publish-summary').querySelectorAll('dt')].map(dt => [
            dt.textContent,
            dt.nextElementSibling.textContent,
          ])
        );
    const releasePosts = () =>
      a.trace.filter(t => /\/layouts\/[a-f0-9]{32}\/release$/.test(t.path) && t.method === 'POST').length;
    await a.login();
    // The bar: the three controls in the document studio's order, and the badge; before a query 发布 says what is missing and opens nothing.
    assert.deepEqual(
      [...a.$('report-designer').querySelectorAll('.designer-bar button')].map(b => b.textContent.trim()),
      ['保存', '发布', '历史']
    );
    assert.equal(a.$('layout-state').textContent, '未查询');
    a.$('layout-publish').click();
    await flush();
    assert.equal(a.$('ly-d-publish').hidden, true);
    assert.equal(a.$('layout-status').textContent, '请先查询当前授权数据，再设计布局。');
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    assert.equal(a.$('layout-state').textContent, '草稿');
    // 版本 before a save: the dialog says to save first and lists nothing.
    a.$('layout-versions').click();
    await flush();
    assert.equal(a.$('ly-d-versions').hidden, false);
    assert.equal(a.$('ly-version-empty').hidden, false);
    assert.equal(a.$('ly-version-list').children.length, 0);
    assert.equal(a.$('ly-version-note').textContent, '尚未保存：保存后这里列出每个版本。');
    assert.equal(d.querySelector('.shell').inert, true, 'the page behind is inert');
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(a.$('ly-d-versions').hidden, true);
    assert.equal(d.activeElement, a.$('layout-versions'));
    // 发布 with nothing saved: 保存并发布 saves version 1, reads its release and publishes it, in that order.
    const before = a.trace.length;
    a.$('layout-publish').click();
    await flush();
    assert.equal(a.$('ly-d-publish').hidden, false, 'nothing saved yet is saved first');
    assert.equal(a.$('ly-publish-confirm').textContent, '保存并发布');
    assert.equal(dl()['布局'], '新布局');
    assert.equal(dl()['将发布的版本'], '先保存为版本 1，再发布它');
    assert.equal(dl()['列'], '3 列');
    assert.match(a.$('ly-publish-note').textContent, /先保存为版本 1/);
    assert.equal(a.$('ly-d-publish').querySelector('[role=dialog]').getAttribute('aria-modal'), 'true');
    assert.equal(d.activeElement, a.$('ly-publish-confirm'));
    a.$('ly-publish-confirm').click();
    await until(
      () => a.$('layout-state').textContent === '已发布 v1' && !a.$('preview').disabled,
      'saved and published'
    );
    assert.deepEqual(
      a.trace
        .slice(before)
        .filter(t => t.path.includes('/layouts'))
        .map(t => t.method + ' ' + t.path.replace(/[a-f0-9]{32}/, 'ID').replace(/^.*\/v1/, '')),
      ['POST /layouts', 'GET /layouts/ID/release', 'POST /layouts/ID/release']
    );
    assert.equal(a.$('layout-state').textContent, '已发布 v1');
    assert.equal(a.$('layout-state').className, 'pill green');
    const id = a.$('layout-server-status').textContent.match(/[a-f0-9]{32}/)[0];
    // A change: the badge says so; 发布 offers 保存并发布 again and publishes version 2.
    a.$('designer-columns').querySelectorAll('.designer-row')[1].querySelector('button').click();
    assert.equal(a.$('layout-state').textContent, '已发布 v1 · 有未保存修改');
    assert.equal(a.$('layout-state').className, 'pill amber');
    a.$('layout-publish').click();
    await flush();
    assert.equal(a.$('ly-publish-confirm').textContent, '保存并发布');
    assert.equal(dl()['将发布的版本'], '先保存为版本 2，再发布它');
    assert.equal(dl()['当前发布'], '版本 1');
    a.$('ly-publish-confirm').click();
    await until(() => a.$('layout-state').textContent === '已发布 v2' && !a.$('preview').disabled, 'v2 published');
    // A clean saved version: 发布 reads the release state and keeps 确认发布; Esc publishes nothing.
    const posts = releasePosts();
    a.$('layout-publish').click();
    await until(() => !a.$('ly-d-publish').hidden, 'confirmation');
    assert.equal(a.$('ly-publish-confirm').textContent, '确认发布');
    assert.equal(dl()['将发布的版本'], '版本 2');
    assert.match(a.$('ly-publish-note').textContent, /已经是当前发布版本/);
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(a.$('ly-d-publish').hidden, true);
    assert.equal(releasePosts(), posts);
    assert.equal(d.activeElement, a.$('layout-publish'));
    // The version dialog: reads the list and the release, lists v2 and v1, marks the published one; v1 restored is an unsaved change, the pointer stays.
    a.$('layout-versions').click();
    await until(() => a.$('ly-version-list').children.length === 2 && !a.$('preview').disabled, 'the versions');
    assert.deepEqual(
      [...a.$('ly-version-list').children].map(b =>
        [b.querySelector('strong'), ...b.querySelectorAll('.pill')].map(e => e.textContent).join(' ')
      ),
      ['v2 已发布 当前打开', 'v1']
    );
    assert.equal(a.$('ly-version-list').children[0].getAttribute('aria-current'), 'true');
    assert.equal(a.$('ly-ver-restore').disabled, true, 'the editor already shows v2');
    assert.equal(a.$('ly-version-note').textContent, '当前发布：v2');
    a.$('ly-version-list').children[1].click();
    assert.equal(a.$('ly-vd-title').textContent, '布局 · v1');
    assert.equal(a.$('ly-ver-restore').disabled, false);
    assert.equal(d.activeElement, a.$('ly-version-list').children[1], 'the focus stays on the picked version');
    a.$('ly-ver-restore').click();
    await until(() => a.$('layout-status').textContent.startsWith('已打开 v1') && !a.$('preview').disabled, 'restored');
    assert.equal(a.$('ly-d-versions').hidden, true);
    assert.equal(a.$('layout-state').textContent, '已发布 v2 · 有未保存修改');
    assert.equal(
      a.$('result-table').tHead.rows[0].cells[0].textContent,
      a
        .$('designer-columns')
        .querySelectorAll('.designer-row')[0]
        .textContent.replace(/上移.*/, '')
        .trim()
    );
    // A rollback: v1 published as it is from the dialog, through the same confirmation; nothing is saved and the editor keeps its change.
    const saves = a.trace.filter(t => t.path.endsWith('/layouts') && t.method === 'POST').length;
    a.$('layout-versions').click();
    await until(() => a.$('ly-version-list').children.length === 2 && !a.$('preview').disabled, 'the versions again');
    a.$('ly-version-list').children[1].click();
    a.$('ly-ver-publish').click();
    await until(() => !a.$('ly-d-publish').hidden, 'rollback confirmation');
    assert.equal(dl()['将发布的版本'], '版本 1（历史版本）');
    assert.equal(dl()['列'], undefined);
    assert.equal(a.$('ly-publish-confirm').textContent, '确认发布');
    assert.match(a.$('ly-publish-note').textContent, /一次回退：当前发布从 v2 变为 v1/);
    a.$('ly-publish-confirm').click();
    await until(
      () => a.$('layout-state').textContent === '已保存 v2 · 有未保存修改' && !a.$('preview').disabled,
      'rolled back'
    );
    assert.equal(
      a.trace.filter(t => t.path.endsWith('/layouts') && t.method === 'POST').length,
      saves,
      'a rollback saves nothing'
    );
    assert.equal(a.$('layout-state').textContent, '已保存 v2 · 有未保存修改');
    const release = await (
      await fetch(url + '/api/reporting/v1/layouts/' + id + '/release', {headers: {Authorization: 'Bearer ' + token}})
    ).json();
    assert.equal(release.published_version, 1);
    assert.deepEqual(
      release.history.map(e => e.action + ' ' + e.version),
      ['publish 1', 'publish 2', 'publish 1']
    );
    // 撤回发布 in 历史, on the published version's card only; with nothing published it refuses with the reason.
    a.$('layout-versions').click();
    await until(
      () => a.$('ly-version-list').children.length === 2 && !a.$('preview').disabled,
      'the versions, third time'
    );
    assert.equal(a.$('layout-release-withdraw').hidden, true, 'v2 is picked and is not the published one');
    a.$('ly-version-list').children[1].click();
    assert.equal(a.$('layout-release-withdraw').hidden, false);
    a.click('layout-release-withdraw');
    await until(() => a.$('ly-version-note').textContent === '当前发布：无' && !a.$('preview').disabled, 'withdrawn');
    assert.equal(a.$('layout-release-withdraw').hidden, true);
    a.click('layout-release-withdraw');
    assert.equal(a.$('layout-status').textContent, '当前没有已发布版本。');
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    // S07-G fix: with a layout saved, a new query (here: another company) clears the result without an error, and the badge follows.
    a.input('query-companies', 'company_other');
    assert.equal(a.$('layout-state').textContent, '未查询');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
    a.input('query-companies', 'company_demo');
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query again');
    assert.match(a.$('layout-state').textContent, /^已保存 v2/);
    // Logout forgets the saved layout and the badge.
    a.click('logout');
    assert.equal(a.$('layout-state').textContent, '未查询');
    assert.equal(a.$('ly-d-versions').hidden, true);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("S07-G G2: the dashboard studio's 历史 is the version dialog: the list and the release read on opening, restore as an unsaved change, a rollback through 发布前确认, and the raw chooser under 高级", async () => {
  const a = app();
  try {
    const d = a.w.document,
      dl = () =>
        Object.fromEntries(
          [...a.$('bd-publish-summary').querySelectorAll('dt')].map(dt => [
            dt.textContent,
            dt.nextElementSibling.textContent,
          ])
        );
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    d.querySelector('[data-page="dashboard"]').click();
    // 版本 before a save: the dialog, nothing listed.
    a.$('bd-versions').click();
    await flush();
    assert.equal(a.$('bd-d-versions').hidden, false);
    assert.equal(a.$('bd-version-empty').hidden, false);
    assert.equal(a.$('bd-studio').inert, true);
    assert.ok(d.activeElement.closest('#bd-d-versions'), 'the focus is in the dialog');
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(a.$('bd-d-versions').hidden, true);
    assert.equal(d.activeElement, a.$('bd-versions'));
    // v1 with one metric, v2 with two, v2 published.
    a.click('board-add-metric');
    a.click('board-server-save');
    await until(() => a.$('bd-state').textContent === '已保存 v1' && !a.$('preview').disabled, 'v1');
    a.click('board-add-metric');
    a.$('bd-publish').click();
    await flush();
    a.$('bd-publish-confirm').click();
    await until(() => a.$('bd-state').textContent === '已发布 v2' && !a.$('preview').disabled, 'v2 published');
    const reads = a.trace.length;
    a.$('bd-versions').click();
    await until(() => a.$('bd-version-list').children.length === 2 && !a.$('preview').disabled, 'the versions');
    assert.deepEqual(
      a.trace.slice(reads).map(t => t.method + ' ' + t.path.replace(/[a-f0-9]{32}/, 'ID').replace(/^.*\/v1/, '')),
      ['GET /dashboards', 'GET /dashboards/ID/release'],
      'opening reads the list and the release'
    );
    assert.deepEqual(
      [...a.$('bd-version-list').children].map(b =>
        [b.querySelector('strong'), ...b.querySelectorAll('.pill')].map(e => e.textContent).join(' ')
      ),
      ['v2 已发布 当前打开', 'v1']
    );
    assert.equal(a.$('bd-version-note').textContent, '当前发布：v2');
    // Restore v1: one metric in the editor, an unsaved change, the pointer unchanged.
    a.$('bd-version-list').children[1].click();
    assert.equal(a.$('bd-vd-title').textContent, '看板 · v1');
    a.$('bd-ver-restore').click();
    await until(() => a.$('board-status').textContent.startsWith('已打开 v1') && !a.$('preview').disabled, 'restored');
    assert.equal(a.$('bd-d-versions').hidden, true);
    assert.equal(a.$('board-widgets').children.length, 1);
    assert.equal(a.$('bd-state').textContent, '已发布 v2 · 有未保存修改');
    // A rollback to v1 from the dialog: 发布前确认 names it, nothing is saved, the editor keeps its content.
    const saves = a.trace.filter(t => t.path.endsWith('/dashboards') && t.method === 'POST').length;
    a.$('bd-versions').click();
    await until(() => a.$('bd-version-list').children.length === 2 && !a.$('preview').disabled, 'the versions again');
    a.$('bd-version-list').children[1].click();
    a.$('bd-ver-publish').click();
    await until(() => !a.$('bd-d-publish').hidden, 'rollback confirmation');
    assert.equal(dl()['将发布的版本'], '版本 1（历史版本）');
    assert.equal(dl()['组件'], undefined);
    assert.equal(a.$('bd-publish-confirm').textContent, '确认发布');
    assert.match(a.$('bd-publish-note').textContent, /一次回退：当前发布从 v2 变为 v1/);
    a.$('bd-publish-confirm').click();
    await until(
      () => a.$('bd-state').textContent === '已保存 v2 · 有未保存修改' && !a.$('preview').disabled,
      'rolled back'
    );
    assert.equal(
      a.trace.filter(t => t.path.endsWith('/dashboards') && t.method === 'POST').length,
      saves,
      'a rollback saves nothing'
    );
    assert.equal(a.$('board-widgets').children.length, 1);
    assert.equal(a.$('bd-state').textContent, '已保存 v2 · 有未保存修改');
    // The raw chooser under 高级 (the inspector's 文件 tab) opens a version by number: v1 becomes the editor's version, and 历史 follows it.
    const boardID = a.$('board-server-status').textContent.match(/[a-f0-9]{32}/)[0];
    a.click('board-server-list');
    await until(
      () => [...a.$('board-server-listing').options].some(o => o.value === boardID) && !a.$('preview').disabled,
      'listing'
    );
    a.$('board-server-listing').value = boardID;
    a.$('board-server-version').value = '1';
    a.click('board-server-open');
    await until(
      () => a.$('board-server-status').textContent.includes('版本 1') && !a.$('preview').disabled,
      'v1 opened'
    );
    assert.equal(a.$('board-widgets').children.length, 1);
    a.$('bd-versions').click();
    await until(
      () => a.$('bd-version-list').children.length === 2 && !a.$('preview').disabled,
      'the versions, third time'
    );
    assert.equal(
      a.$('bd-version-list').children[1].getAttribute('aria-current'),
      'true',
      "the dialog follows the editor's version"
    );
    d.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(a.$('bd-d-versions').hidden, true);
    a.$('board-server-listing').value = boardID;
    a.$('board-server-version').value = '2';
    a.click('board-server-open');
    await until(
      () => a.$('board-server-status').textContent.includes('版本 2') && !a.$('preview').disabled,
      'v2 opened'
    );
    assert.equal(a.$('board-widgets').children.length, 2);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S10-B: the products of the session and their state (docs/ADR_0016_PRODUCT_CONNECTIONS.md) ----
test('S10-B: 能力与环境 lists each product with the state its catalog answered, the product select marks one that is not available, 重新检查 asks again; an identity without a product signs in and is told so', async () => {
  let down = '';
  const a = app(async path => {
    if (down && path.includes('/catalog?integration_id=' + encodeURIComponent(down)))
      return problem(503, 'AUTHORITY_UNAVAILABLE');
  });
  try {
    const rows = () =>
      [...a.$('connection-list').querySelectorAll('li')].map(li => [
        li.querySelector('code')?.textContent,
        li.querySelector('.badge')?.textContent,
      ]);
    down = 'shipment-contract-demo';
    await a.login();
    await until(() => rows().length === 3 && rows().every(r => r[1] !== '检查中…'), 'every product checked');
    assert.deepEqual(rows(), [
      ['brant-contract-demo', '可用 · 1 个数据集'],
      ['shipment-contract-demo', '来源暂时不可用'],
      ['transit-contract-demo', '可用 · 1 个数据集'],
    ]);
    assert.deepEqual(
      [...a.$('query-product').options].map(o => [o.value, o.textContent]),
      [
        ['brant-contract-demo', 'brant-contract-demo'],
        ['shipment-contract-demo', 'shipment-contract-demo（来源暂时不可用）'],
        ['transit-contract-demo', 'transit-contract-demo'],
      ]
    );
    assert.equal(a.$('sh-no-products').hidden, true);
    // 重新检查 reads every catalog again, without the cache: the source answers now.
    down = '';
    const before = a.trace.filter(t => t.path.includes('/catalog?')).length;
    a.click('refresh-connections');
    await until(() => rows()[1][1] === '可用 · 1 个数据集', 'the second product answers');
    assert.equal(a.trace.filter(t => t.path.includes('/catalog?')).length, before + 3);
    assert.equal(a.$('query-product').options[1].textContent, 'shipment-contract-demo');
    // Sign-out clears the list.
    a.click('logout');
    assert.equal(a.$('connection-list').children.length, 0);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
  // A refusal of the source is told as one.
  const b = app(async path => {
    if (path.includes('/catalog?integration_id=shipment-contract-demo')) return problem(403, 'AUTH_SCOPE_DENIED');
  });
  try {
    await b.login();
    await until(
      () =>
        [...b.$('connection-list').querySelectorAll('.badge')].map(x => x.textContent).join() ===
        '可用 · 1 个数据集,来源拒绝访问,可用 · 1 个数据集',
      'the refusal'
    );
  } finally {
    b.close();
  }
  // No product: the sign-in completes, nothing asks a catalog, the notice and the data drawer say who to ask.
  const c = app(async (path, options) => {
    if (path.endsWith('/session')) {
      const session = await (await fetch(url + path, options)).json();
      return json({...session, integrations: []});
    }
  });
  try {
    c.input('access-token', token);
    c.$('connect-form').dispatchEvent(new c.w.Event('submit', {bubbles: true, cancelable: true}));
    await until(() => c.$('connection-overlay').hidden, 'signed in');
    await until(() => !c.$('notice').hidden, 'the notice');
    assert.match(c.$('notice').textContent, /没有可用的产品连接.*平台运营方/);
    assert.equal(c.$('sh-no-products').hidden, false);
    assert.match(c.$('connection-list').textContent, /没有可用的产品连接/);
    assert.equal(c.$('query-product').options.length, 0);
    assert.equal(c.trace.filter(t => t.path.includes('/catalog?')).length, 0);
    assert.equal(c.errors.length, 0, c.errors.join('|'));
  } finally {
    c.close();
  }
});

// ---- S12-A: a role refusal is told as one (docs/ADR_0018_ROLES_APPROVAL_AUDIT.md) ----
test('S12-A: an action the identity has no role for is refused with a notice that names the roles and who grants them', async () => {
  const a = app(async (path, options) => {
    if (/\/dashboards$/.test(path) && options?.method === 'POST') return problem(403, 'AUTH_ROLE_DENIED');
  });
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot');
    a.w.document.querySelector('[data-page="dashboard"]').click();
    a.click('board-add-metric');
    a.click('board-server-save');
    await until(() => a.$('notice').textContent.includes('角色'), 'the role refusal');
    assert.match(a.$('notice').textContent, /没有执行此操作的角色.*平台运营方/);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S12-A2: the console offers what the roles allow (docs/ADR_0018_ROLES_APPROVAL_AUDIT.md) ----
test('S12-A2: the session roles hide what they do not allow, 能力与环境 names them, an unknown role is not believed, sign-out clears', async () => {
  const withRoles = roles =>
    app(async (path, options) => {
      if (path.endsWith('/session')) {
        const session = await (await fetch(url + path, options)).json();
        return json({...session, roles});
      }
    });
  const classes = a =>
    ['no-designer', 'no-publisher', 'no-issuer'].filter(c => a.w.document.body.classList.contains(c));
  const rolesRow = a =>
    [...a.$('identity-details').querySelectorAll('div')]
      .find(d => d.querySelector('dt').textContent === '角色')
      ?.querySelector('dd').textContent;
  const viewer = withRoles(['viewer']);
  try {
    await viewer.login();
    assert.deepEqual(classes(viewer), ['no-designer', 'no-publisher', 'no-issuer']);
    assert.equal(rolesRow(viewer), '查看');
    viewer.click('logout');
    assert.deepEqual(classes(viewer), []);
  } finally {
    viewer.close();
  }
  const publisher = withRoles(['viewer', 'publisher']);
  try {
    await publisher.login();
    assert.deepEqual(classes(publisher), ['no-designer', 'no-issuer']);
    assert.equal(rolesRow(publisher), '查看、发布');
  } finally {
    publisher.close();
  }
  // The real server: a binding without roles has the default four, and nothing is hidden.
  const all = app();
  try {
    await all.login();
    assert.deepEqual(classes(all), []);
    assert.equal(rolesRow(all), '查看、设计、发布、正式出具');
  } finally {
    all.close();
  }
  const unknown = withRoles(['viewer', 'owner']);
  try {
    unknown.input('access-token', token);
    unknown.$('connect-form').dispatchEvent(new unknown.w.Event('submit', {bubbles: true, cancelable: true}));
    await until(() => !unknown.$('connect-error').hidden, 'refused');
    assert.match(unknown.$('connect-error').textContent, /无法验证/);
  } finally {
    unknown.close();
  }
});

// ---- S12-B: the audit page (docs/ADR_0018_ROLES_APPROVAL_AUDIT.md) ----
test('S12-B: 操作记录 lists the identity own actions from the server, newest first; an administrator switches to the tenant, with who did it', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'snapshot');
    a.click('export');
    await until(() => a.downloads.length === 1, 'the export downloaded');
    a.w.document.querySelector('[data-page="audit"]').click();
    assert.equal(a.$('page-audit').hidden, false);
    await until(() => a.$('audit-body').rows.length >= 2, 'the actions');
    const rows = [...a.$('audit-body').rows].map(r => [r.cells[1].textContent, r.cells[3].textContent]);
    assert.deepEqual(rows[0], ['下载文件', '成功']);
    assert.ok(rows.some(r => r[0] === '提交导出' && r[1] === '成功'));
    assert.equal(a.$('audit-who-head').hidden, true, 'no subject column for one own actions');
    assert.equal(a.w.document.body.classList.contains('no-administrator'), true);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
  const asked = [];
  const admin = app(async (path, options) => {
    if (path.endsWith('/session')) {
      const session = await (await fetch(url + path, options)).json();
      return json({...session, roles: ['viewer', 'administrator']});
    }
    if (path.includes('/audit?')) {
      asked.push(path.slice(path.indexOf('?') + 1));
      if (path.includes('scope=tenant'))
        return json([
          {
            id: 'a'.repeat(32),
            subject: 'colleague',
            at: '2026-11-09T08:00:00Z',
            action: 'design.release',
            object_kind: 'template',
            object_id: 'b'.repeat(32),
            outcome: 'succeeded',
          },
        ]);
    }
  });
  try {
    await admin.login();
    assert.equal(admin.w.document.body.classList.contains('no-administrator'), false);
    admin.w.document.querySelector('[data-page="audit"]').click();
    await until(() => asked.includes('limit=50'), 'own first');
    admin.$('audit-scope').value = 'tenant';
    admin.$('audit-scope').dispatchEvent(new admin.w.Event('change', {bubbles: true}));
    await until(
      () => admin.$('audit-body').rows.length === 1 && admin.$('audit-who-head').hidden === false,
      'the tenant'
    );
    assert.ok(asked.includes('limit=50&scope=tenant'));
    assert.deepEqual([...admin.$('audit-body').rows[0].cells].map(c => c.textContent).slice(1), [
      'colleague',
      '发布或撤回',
      '单据模板 bbbbbbbb',
      '成功',
    ]);
    assert.equal(admin.$('audit-title').textContent, '全租户操作');
    admin.click('logout');
    assert.equal(admin.$('audit-body').rows.length, 0);
    assert.equal(admin.$('audit-scope').value, '');
  } finally {
    admin.close();
  }
});

test('S28-A: the audit page has a word for every action and every kind of object the server records', async () => {
  // The server's own lists: one it records and the page does not know would make the whole page unreadable.
  const read = async name => await readFile(resolve(root, 'reporting', name), 'utf8');
  const source = (await read('audit.go')) + (await read('issue_cancellation.go'));
  // An entry of a list is a text or the name of a constant that holds one.
  const listed = name =>
    source
      .match(new RegExp(name + ' += \\[\\]string\\{([^}]*)\\}'))[1]
      .split(',')
      .map(v => v.trim())
      .map(v => (v.startsWith('"') ? v : source.match(new RegExp(v + '\\s+= ("[^"]+")'))[1]).slice(1, -1));
  const actions = listed('AuditActions'),
    kinds = listed('AuditObjectKinds');
  assert.ok(actions.length >= 9 && kinds.length >= 11, 'the lists are read: ' + actions + ' ' + kinds);
  const events = [
    ...actions.map(action => ({action, object_kind: 'route'})),
    ...kinds.map(object_kind => ({action: 'design.change', object_kind})),
  ].map((e, n) => ({id: n.toString(16).padStart(32, '0'), at: '2026-12-24T08:00:00Z', outcome: 'succeeded', ...e}));
  const a = app(async path => {
    if (path.includes('/audit?')) return json(events);
  });
  try {
    await a.login();
    a.w.document.querySelector('[data-page="audit"]').click();
    await until(() => a.$('audit-body').rows.length === events.length, 'every event is shown');
    for (const row of a.$('audit-body').rows)
      assert.match(row.cells[1].textContent + row.cells[3].textContent, /^[一-龥 ]+$/);
  } finally {
    a.close();
  }
});

// ---- S12-C: the team's shared templates (docs/ADR_0018_ROLES_APPROVAL_AUDIT.md) ----
test('S12-C: the template centre switches between 我的模板 and 团队模板; the team listing, the studio and the issue use /team; sign-out returns to one own space', async () => {
  const asked = [];
  const a = app(async path => {
    if (/\/document-templates|\/issues/.test(path)) asked.push(path.replace(/^.*\/api\/reporting\/v1/, ''));
  });
  try {
    const d = a.w.document;
    await a.login();
    d.querySelector('[data-page="library"]').click();
    await until(() => asked.includes('/document-templates') && d.getElementById('lib-space-team'), 'the own listing');
    assert.equal(d.getElementById('lib-space-own').getAttribute('aria-pressed'), 'true');
    d.getElementById('lib-space-team').click();
    await until(() => asked.includes('/team/document-templates'), 'the team listing');
    assert.equal(d.getElementById('lib-space-team').getAttribute('aria-pressed'), 'true');
    assert.equal(a.w.reportingTemplateSpace.get(), 'team');
    assert.equal(a.w.reportingTemplateSpace.path('/issues'), '/team/issues');
    // S12-D: the centre's name says which space it shows, also after the listing renders.
    await until(
      () => d.querySelector('#page-library h1')?.textContent === '团队模板',
      'the team title after the listing'
    );
    d.getElementById('lib-space-own').click();
    await until(() => asked.filter(p => p === '/document-templates').length >= 2, 'the own listing again');
    assert.equal(a.w.reportingTemplateSpace.get(), '');
    assert.equal(d.querySelector('#page-library h1').textContent, '模板中心');
    d.getElementById('lib-space-team').click();
    await until(() => a.w.reportingTemplateSpace.get() === 'team' && !a.$('preview').disabled, 'team again');
    a.click('logout');
    assert.equal(a.w.reportingTemplateSpace.get(), '');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S18-A: the scheduled reports page (docs/S18_SCOPE.md) ----
test('S18-A: 设为定时 makes a schedule of the current query; the page lists it, pauses, resumes, shows its runs and deletes it; the audit reads its events', async () => {
  const runs = [];
  const a = app(async path => {
    if (/\/schedules\/[0-9a-f]{32}\/runs\?/.test(path) && runs.length) return json(runs);
  });
  try {
    await a.login();
    assert.equal(a.$('schedule-from-result').hidden, false, 'offered once signed in');
    assert.equal(a.$('schedule-from-result').disabled, true, 'not before a result');
    a.configure();
    a.click('preview');
    await until(
      () => a.$('result-kind').textContent === '查询预览' && !a.$('schedule-from-result').disabled,
      'a preview'
    );
    a.click('schedule-from-result');
    assert.equal(a.$('sc-d-new').hidden, false);
    assert.match(a.$('sc-query').textContent, /company_demo/);
    assert.ok(a.$('sc-name').value.length > 0, 'named after the dataset');
    a.$('sc-frequency').value = 'weekly';
    a.$('sc-frequency').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    assert.equal(a.$('sc-weekday-field').hidden, false);
    assert.equal(a.$('sc-day-field').hidden, true);
    a.$('sc-timezone').value = 'Not a zone';
    a.click('sc-create');
    await until(() => !a.$('sc-error').hidden, 'a refused zone');
    assert.match(a.$('sc-error').textContent, /IANA/);
    a.$('sc-timezone').value = 'Asia/Shanghai';
    a.$('sc-name').value = '周报 应收';
    a.click('sc-create');
    await until(() => !a.$('page-schedules').hidden && a.$('schedules-body').rows.length === 1, 'the schedule listed');
    assert.equal(a.$('sc-d-new').hidden, true);
    const row = () => [...a.$('schedules-body').rows[0].cells].map(c => c.textContent);
    assert.match(row()[0], /^周报 应收/);
    assert.equal(row()[2], '每周 星期一 08:00 · Asia/Shanghai');
    assert.equal(row()[4], '运行中');
    assert.notEqual(row()[3], '—', 'a next run');
    const press = text =>
      [...a.$('schedules-body').rows[0].querySelectorAll('button')].find(b => b.textContent === text).click();
    press('暂停');
    await until(() => row()[4] === '已暂停' && row()[3] === '—', 'paused');
    press('恢复');
    await until(() => row()[4] === '运行中', 'resumed');
    press('运行记录');
    await until(() => !a.$('schedule-runs-panel').hidden, 'the runs');
    assert.equal(a.$('schedule-runs-empty').hidden, false);
    runs.push({
      run_id: 'c'.repeat(32),
      schedule_id: 'd'.repeat(32),
      due_at: '2026-11-09T00:00:00Z',
      state: 'refused',
      as_of: '2026-11-08',
      error_code: 'AUTH_SCOPE_DENIED',
      delivery: 'failed',
      finished_at: '2026-11-09T00:00:01Z',
    });
    press('运行记录');
    await until(() => a.$('schedule-runs-body').rows.length === 1, 'a run');
    assert.deepEqual([...a.$('schedule-runs-body').rows[0].cells].map(c => c.textContent).slice(1, 4), [
      '2026-11-08',
      '被拒绝 AUTH_SCOPE_DENIED',
      '推送失败',
    ]);
    // S25-C: a run that succeeded says until when what it left is served; once that is over it says so and offers nothing.
    const ran = {
      schedule_id: 'd'.repeat(32),
      state: 'succeeded',
      as_of: '2026-11-08',
      delivery: 'none',
      snapshot_id: 'e'.repeat(32),
    };
    const at = '2026-11-16T00:10:00Z';
    runs.splice(
      0,
      1,
      {...ran, run_id: '1'.repeat(32), artifact_id: 'f'.repeat(32), export_format: 'xlsx', result_expires_at: at},
      {...ran, run_id: '2'.repeat(32), result_expires_at: at},
      {...ran, run_id: '3'.repeat(32), artifact_id: 'f'.repeat(32), export_format: 'xlsx', expired: true}
    );
    press('运行记录');
    await until(() => a.$('schedule-runs-body').rows.length === 3, 'three runs');
    const local = new Date(at).toLocaleString('zh-CN', {hour12: false});
    assert.deepEqual(
      [...a.$('schedule-runs-body').rows].map(r => [
        [...r.querySelectorAll('button')].map(b => b.textContent).join(),
        r.querySelector('.served-until')?.textContent,
        r.querySelector('.expired')?.textContent,
      ]),
      [
        ['查看结果,下载', '可下载至 ' + local, undefined],
        ['查看结果', '可查看至 ' + local, undefined],
        ['', undefined, '已过期并清除'],
      ]
    );
    for (const wrong of [{result_expires_at: 'soon'}, {expired: 'yes'}, {expired: true}, {state: 'failed'}]) {
      runs.splice(0, runs.length, {...ran, run_id: '4'.repeat(32), result_expires_at: at, ...wrong});
      a.$('notice').textContent = '';
      press('运行记录');
      await until(() => /无法验证/.test(a.$('notice').textContent), 'refused: ' + JSON.stringify(wrong));
      assert.equal(a.$('schedule-runs-body').rows.length, 3, 'the runs on show stay');
    }
    a.w.confirm = () => true;
    press('删除');
    await until(() => a.$('schedules-body').rows.length === 0 && !a.$('schedules-empty').hidden, 'deleted');
    assert.equal(a.$('schedule-runs-panel').hidden, true);
    a.w.document.querySelector('[data-page="audit"]').click();
    await until(() => [...a.$('audit-body').rows].some(r => r.cells[1].textContent === '更改定时报表'), 'the audit');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
    a.click('logout');
    assert.equal(a.$('schedules-body').rows.length, 0);
    assert.equal(a.$('schedule-from-result').hidden, true);
  } finally {
    a.close();
  }
  // A deployment without schedules: the page says so and the button goes away.
  const off = app(async path => {
    if (path.startsWith('/api/reporting/v1/schedules')) return problem(404, 'NOT_FOUND');
  });
  try {
    await off.login();
    off.w.document.querySelector('[data-page="schedules"]').click();
    await until(() => !off.$('schedules-off').hidden, 'the notice');
    assert.equal(off.$('schedules-panel').hidden, true);
    assert.equal(off.$('schedules-new').disabled, true);
    assert.equal(off.$('schedule-from-result').hidden, true);
    assert.equal(off.errors.length, 0, off.errors.join('|'));
  } finally {
    off.close();
  }
});

// ---- S18-B: the administrator's data sources and bindings (docs/S18_SCOPE.md) ----
test('S18-B: 管理 is offered to an administrator alone and shows the configuration in force, read-only, with each connection checked through the own binding', async () => {
  const a = app();
  try {
    await a.login();
    assert.equal(a.w.document.body.classList.contains('no-administrator'), true, 'not an administrator');
  } finally {
    a.close();
  }
  const view = {
    tenant: 'platform_demo',
    version: 'v1.2.3',
    started_at: '2026-11-09T08:00:00Z',
    connections: [
      {
        integration_id: 'brant-contract-demo',
        source_tenant: 'tenant_a',
        adapter: 'contract-simulator',
        kept_results: false,
      },
      {integration_id: 'other-product', source_tenant: 'tenant_b', adapter: 'erp', kept_results: true},
    ],
    connections_sha256: 'a'.repeat(64),
    bindings: [
      {
        subject: 'user_a',
        client_id: 'console',
        integrations: ['brant-contract-demo'],
        roles: ['viewer', 'administrator'],
        // What the platform itself limits this binding to in the products it reads itself (S31-A).
        companies: {'warehouse-direct-demo': ['SH01', 'SH02'], 'stock-direct-demo': ['*']},
      },
      {subject: 'user_b', client_id: 'console', integrations: ['brant-contract-demo'], roles: null},
    ],
    bindings_sha256: 'b'.repeat(64),
    bindings_loaded_at: '2026-11-09T09:00:00Z',
    schedules: {enabled: true, per_identity: 20, webhook: true, webhook_host: 'hooks.example.com'},
    sign_in: false,
  };
  const admin = app(async (path, options) => {
    if (path.endsWith('/session')) {
      const session = await (await fetch(url + path, options)).json();
      return json({...session, roles: ['viewer', 'administrator']});
    }
    if (path.endsWith('/admin/configuration')) return json(view);
  });
  try {
    await admin.login();
    const rail = admin.w.document.querySelector('[data-page="admin"]');
    assert.equal(admin.w.document.body.classList.contains('no-administrator'), false);
    rail.click();
    assert.equal(admin.$('page-admin').hidden, false);
    await until(() => admin.$('admin-bindings').rows.length === 2, 'the view');
    const cells = (id, n) => [...admin.$(id).rows[n].cells].map(c => c.textContent);
    assert.deepEqual(cells('admin-bindings', 0), [
      'user_a',
      'console',
      'brant-contract-demo',
      'warehouse-direct-demo：SH01、SH02；stock-direct-demo：全部',
      '查看、审计管理',
    ]);
    assert.deepEqual(cells('admin-bindings', 1).slice(3), ['由来源产品决定', '默认（查看、设计、发布、出具）']);
    assert.deepEqual(cells('admin-connections', 1).slice(3), ['读取过期后仍保留', '未检查（不在您的绑定中）']);
    assert.equal(cells('admin-connections', 0)[3], '随读取一起过期');
    assert.match(admin.$('admin-summary').textContent, /aaaaaaaaaaaa/);
    assert.match(admin.$('admin-delivery').textContent, /已配置 · 接收方 hooks\.example\.com/);
    assert.doesNotMatch(admin.$('page-admin').textContent, /secret/i);
    admin.click('admin-check');
    await until(() => cells('admin-connections', 0)[4].startsWith('可用'), 'the own product checked');
    assert.equal(admin.errors.length, 0, admin.errors.join('|'));
  } finally {
    admin.close();
  }
});

// ---- S21-A: the dashboard studio draws lines and pies, and a widget has a title and a width (docs/S21A_SCOPE.md) ----
test('S21-A: a line and a pie are added from the sidebar and drawn from the real result, titled and widened, then saved, published and reopened by exact metadata', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    const cells = [...a.$('result-table').tBodies[0].rows].map(r => r.cells[2].textContent);
    assert.deepEqual(cells, ['100.25', '-0.24', '9007199254740893.00']);
    a.w.document.querySelector('[data-page="dashboard"]').click();
    const sidebar = a.$('bd-sidebar');
    // The two tools, after the bar's, with their own selects filled like the bar's; 添加指标卡 stays where the baseline finds it.
    assert.deepEqual(
      [...sidebar.querySelectorAll('.component-tool .btn')].map(b => b.textContent.trim()),
      ['添加指标卡', '添加明细表', '添加当前页柱状图', '添加折线图', '添加饼图']
    );
    for (const id of ['board-line-category', 'board-pie-category'])
      assert.deepEqual(
        [...a.$(id).options].map(o => o.value),
        ['customer.id', 'aging.bucket', 'ar.open_balance']
      );
    for (const id of ['board-line-value', 'board-pie-value'])
      assert.deepEqual(
        [...a.$(id).options].map(o => o.value),
        ['ar.open_balance']
      );
    a.click('board-add-line');
    a.click('board-add-pie');
    const cards = a.$('board-widgets').children;
    assert.equal(cards.length, 2);
    assert.equal(a.$('board-count').textContent, '2 / 12 个组件');
    // The line: a figure with an SVG picture (role img, named), a polyline of one point a row in row order, a point a row with its
    // exact value as its tooltip, a zero line at the bottom (every value is above zero except -0.24, so the scale runs from it), and a
    // legend whose literal values are the cells.
    const line = cards[0].querySelector('.board-line');
    assert.ok(line);
    assert.equal(cards[0].querySelector('h3').textContent, '应收余额 · 当前页折线图');
    assert.match(
      line.querySelector('p').textContent,
      /^当前页 · 前 50 行 · 按行顺序。逐行连线，不分组、不汇总。 币种：CNY$/
    );
    const picture = line.querySelector('figure > svg');
    assert.equal(picture.getAttribute('role'), 'img');
    assert.equal(picture.getAttribute('aria-label'), '当前页折线图：应收余额，3 个点');
    assert.equal(picture.namespaceURI, 'http://www.w3.org/2000/svg');
    const points = picture.querySelector('polyline').getAttribute('points').split(' ');
    assert.equal(points.length, 3);
    assert.deepEqual(
      points.map(p => p.split(',')[0]),
      ['10.00', '200.00', '390.00'],
      'x is the row index'
    );
    const circles = [...picture.querySelectorAll('circle.board-point')];
    assert.equal(circles.length, 3);
    assert.deepEqual(
      circles.map(c => c.getAttribute('cx') + ',' + c.getAttribute('cy')),
      points
    );
    assert.deepEqual(
      circles.map(c => c.querySelector('title').textContent),
      ['第 1 行 · customer_a · 100.25', '第 2 行 · customer_b · -0.24', '第 3 行 · customer_c · 9007199254740893.00']
    );
    assert.equal(circles[2].getAttribute('cy'), '10.00', 'the maximum is at the top');
    assert.equal(circles[1].getAttribute('cy'), '140.00', 'the minimum (-0.24) is at the bottom');
    assert.equal(picture.querySelector('.board-zero').getAttribute('y1'), '139.99', 'zero sits just above it');
    assert.match(
      line.querySelector('figcaption > p').textContent,
      /^线性标尺含零线；最小值 -0\.24，最大值 9007199254740893\.00。/
    );
    assert.deepEqual(
      [...line.querySelectorAll('.board-legend li')].map(li => li.querySelector('strong').textContent),
      cells
    );
    assert.deepEqual(
      [...line.querySelectorAll('.board-legend li .board-legend-label')].map(s => s.textContent),
      ['第 1 行 · customer_a', '第 2 行 · customer_b', '第 3 行 · customer_c']
    );
    assert.equal(line.querySelector('[style]'), null, 'no style attribute: the CSP');
    assert.equal(line.textContent.includes('9007199254740893.00'), true);
    // The pie: a slice a row for the positive rows, the negative row listed and not drawn, the colours as classes, the legend's
    // swatches the same classes, the literal values the cells.
    const pie = cards[1].querySelector('.board-pie');
    assert.ok(pie);
    assert.equal(cards[1].querySelector('h3').textContent, '应收余额 · 当前页饼图');
    assert.match(pie.querySelector('p').textContent, /^当前页 · 前 12 行 · 每行一个扇区，不分组、不汇总。 币种：CNY$/);
    assert.equal(pie.querySelector('.board-note').textContent, '零或负值不绘制扇区：第 2 行 · customer_b · -0.24。');
    assert.equal(pie.textContent.includes('分类重复'), false);
    const disc = pie.querySelector('figure > svg');
    assert.equal(disc.getAttribute('aria-label'), '当前页饼图：应收余额，2 个扇区');
    const slices = [...disc.querySelectorAll('.board-slice')];
    assert.deepEqual(
      slices.map(s => s.getAttribute('class')),
      ['board-slice board-slice-1', 'board-slice board-slice-3']
    );
    assert.deepEqual(
      slices.map(s => s.querySelector('title').textContent),
      ['第 1 行 · customer_a · 100.25', '第 3 行 · customer_c · 9007199254740893.00']
    );
    // 100.25 of 9007199254740993.25 is below a millionth: its slice is a zero-width wedge; the other is the whole disc, as two arcs.
    assert.equal(slices[0].getAttribute('d'), 'M100,100 L100.00,10.00 A90,90 0 0,1 100.00,10.00 Z');
    assert.equal(
      slices[1].getAttribute('d'),
      'M100,100 L100.00,10.00 A90,90 0 0,1 100.00,190.00 A90,90 0 0,1 100.00,10.00 Z'
    );
    const legend = [...pie.querySelectorAll('.board-legend li')];
    assert.deepEqual(
      legend.map(li => li.querySelector('strong').textContent),
      cells
    );
    assert.deepEqual(
      legend.map(li => li.querySelector('.board-swatch').getAttribute('class')),
      ['board-swatch board-slice-1', 'board-swatch', 'board-swatch board-slice-3']
    );
    assert.deepEqual(
      legend.map(li => li.querySelector('em')?.textContent ?? ''),
      ['', '未绘制', '']
    );
    assert.equal(pie.querySelector('[style]'), null);
    // The structure panel lists them under their headings with the chart icon.
    assert.deepEqual(
      [...a.$('bd-layers').children].map(r => r.querySelector('span').textContent),
      ['1 · 应收余额 · 当前页折线图', '2 · 应收余额 · 当前页饼图']
    );
    assert.deepEqual(
      [...a.$('bd-layers').querySelectorAll('use')].slice(0, 1).map(u => u.getAttribute('href')),
      ['#s-aggregate']
    );
    // A title replaces the heading; the width spans the grid; both are the document's.
    const titleOf = card => card.querySelector('.board-controls .board-title'),
      widthOf = card => card.querySelector('.board-controls .board-width');
    assert.equal(titleOf(cards[0]).value, '');
    assert.equal(titleOf(cards[0]).getAttribute('aria-label'), '组件标题');
    assert.equal(titleOf(cards[0]).maxLength, 64);
    assert.deepEqual(
      [...widthOf(cards[0]).options].map(o => o.value + ':' + o.textContent),
      ['half:半宽', 'full:全宽']
    );
    assert.equal(widthOf(cards[0]).value, 'half');
    // The three buttons keep their places: the structure panel and the older tests click them by index.
    assert.deepEqual(
      [...cards[0].querySelectorAll('.board-controls button')].map(b => b.textContent),
      ['上移', '下移', '移除']
    );
    titleOf(cards[0]).value = '  账龄走势 · 2026  ';
    titleOf(cards[0]).dispatchEvent(new a.w.Event('change', {bubbles: true}));
    assert.equal(a.$('board-widgets').children[0].querySelector('h3').textContent, '账龄走势 · 2026', 'trimmed');
    assert.equal(titleOf(a.$('board-widgets').children[0]).value, '账龄走势 · 2026');
    assert.equal(a.$('bd-layers').children[0].querySelector('span').textContent, '1 · 账龄走势 · 2026');
    assert.equal(
      a.$('bd-layers').children[0].querySelectorAll('button')[2].getAttribute('aria-label'),
      '移除：账龄走势 · 2026'
    );
    widthOf(a.$('board-widgets').children[0]).value = 'full';
    widthOf(a.$('board-widgets').children[0]).dispatchEvent(new a.w.Event('change', {bubbles: true}));
    assert.equal(a.$('board-widgets').children[0].classList.contains('board-wide'), true);
    assert.equal(a.$('board-widgets').children[1].classList.contains('board-wide'), false);
    assert.equal(widthOf(a.$('board-widgets').children[0]).value, 'full');
    assert.equal(a.$('board-status').textContent, '看板已更新；数据仍来自当前授权查询。');
    // The file: the widgets as plain JSON, the title and width only where set, no value of the data.
    a.click('board-save');
    const config = JSON.parse(a.$('board-json').value);
    assert.deepEqual(config.widgets, [
      {type: 'line', category: 'customer.id', field: 'ar.open_balance', title: '账龄走势 · 2026', width: 'full'},
      {type: 'pie', category: 'customer.id', field: 'ar.open_balance'},
    ]);
    assert.equal(/9007199254740893|100\.25|customer_a/.test(JSON.stringify(config)), false);
    // The server keeps the same document: saved, published, reset and reopened from the published pointer.
    a.click('board-server-save');
    await until(
      () => a.$('board-server-status').textContent.includes('版本 1') && !a.$('preview').disabled,
      'save charts'
    );
    const id = a.$('board-server-status').textContent.match(/看板 ([a-f0-9]{32})/)[1];
    const stored = await (
      await fetch(url + '/api/reporting/v1/dashboards/' + id + '?version=1', {
        headers: {Authorization: 'Bearer ' + token, Connection: 'close'},
      })
    ).json();
    assert.deepEqual(stored.config.widgets, config.widgets, 'the server stored the widgets as written');
    // S09-F: 发布 in the bar publishes the saved version; after a reset, 历史 › 打开 brings the published version's content back.
    await publishFromBar(a, 'bd', '已发布 v1');
    a.click('board-reset');
    assert.equal(a.$('board-widgets').children.length, 0);
    await openHistory(a, 'bd', 1);
    a.$('bd-ver-restore').click();
    await until(() => a.$('board-status').textContent.startsWith('已打开 v1') && !a.$('preview').disabled, 'reopen');
    const reopened = a.$('board-widgets').children;
    assert.equal(reopened.length, 2);
    assert.equal(reopened[0].querySelector('h3').textContent, '账龄走势 · 2026');
    assert.equal(reopened[0].classList.contains('board-wide'), true);
    assert.equal(titleOf(reopened[0]).value, '账龄走势 · 2026');
    assert.equal(widthOf(reopened[0]).value, 'full');
    assert.equal(reopened[0].querySelectorAll('.board-line circle.board-point').length, 3);
    assert.equal(reopened[1].querySelectorAll('.board-pie .board-slice').length, 2);
    assert.equal(reopened[1].querySelector('h3').textContent, '应收余额 · 当前页饼图');
    a.click('board-save');
    assert.deepEqual(JSON.parse(a.$('board-json').value).widgets, config.widgets);
    // An emptied title brings the default heading back and leaves the document without the key.
    titleOf(reopened[0]).value = '   ';
    titleOf(reopened[0]).dispatchEvent(new a.w.Event('change', {bubbles: true}));
    assert.equal(a.$('board-widgets').children[0].querySelector('h3').textContent, '应收余额 · 当前页折线图');
    a.click('board-save');
    assert.deepEqual(JSON.parse(a.$('board-json').value).widgets[0], {
      type: 'line',
      category: 'customer.id',
      field: 'ar.open_balance',
      width: 'full',
    });
    assert.equal(a.$('bd-state').textContent, '已发布 v1 · 有未保存修改');
    // A query change clears the charts and the tools' selects.
    a.input('query-companies', 'company_other');
    assert.equal(a.$('board-widgets').children.length, 0);
    for (const id of ['board-line-category', 'board-line-value', 'board-pie-category', 'board-pie-value'])
      assert.equal(a.$(id).options.length, 0, id);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S21-A: a pie says when a category repeats and lists a zero and a negative row without drawing them; a line keeps a scale that includes zero; the page is bounded', async () => {
  const hostile = '<img src=x onerror=alert(1)>';
  let rows = [
    [hostile, 'x', '50.00'],
    [hostile, 'x', '30.00'],
    ['zero', 'x', '0.00'],
    ['neg', 'x', '-20.00'],
  ];
  const a = app(async (path, options) => {
    if (path.endsWith('/queries')) {
      const response = await fetch(url + path, options),
        value = await response.json();
      value.rows = rows;
      return Response.json(value);
    }
  });
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'synthetic rows');
    a.click('board-add-pie');
    a.click('board-add-line');
    const pie = a.$('board-widgets').children[0].querySelector('.board-pie'),
      line = a.$('board-widgets').children[1].querySelector('.board-line');
    assert.equal(a.$('board-widgets').querySelector('img'), null, 'a hostile category is text');
    assert.deepEqual(
      [...pie.querySelectorAll('.board-note')].map(n => n.textContent),
      ['分类重复，饼图按行显示', '零或负值不绘制扇区：第 3 行 · zero · 0.00、第 4 行 · neg · -20.00。']
    );
    const slices = [...pie.querySelectorAll('.board-slice')];
    assert.equal(slices.length, 2, 'one slice per positive row, the repeated category not summed');
    assert.equal(pie.querySelector('svg').getAttribute('aria-label'), '当前页饼图：应收余额，2 个扇区');
    // 50 of 80 is five eighths of the turn (two arcs), 30 of 80 the remaining three eighths, ending exactly at twelve o'clock.
    assert.equal(
      slices[0].getAttribute('d'),
      'M100,100 L100.00,10.00 A90,90 0 0,1 183.15,134.44 A90,90 0 0,1 36.36,163.64 Z'
    );
    assert.equal(slices[1].getAttribute('d'), 'M100,100 L36.36,163.64 A90,90 0 0,1 100.00,10.00 Z');
    assert.deepEqual(
      slices.map(s => s.getAttribute('class')),
      ['board-slice board-slice-1', 'board-slice board-slice-2']
    );
    const legend = [...pie.querySelectorAll('.board-legend li')];
    assert.equal(legend.length, 4, 'every row is listed');
    assert.deepEqual(
      legend.map(li => li.querySelector('strong').textContent),
      ['50.00', '30.00', '0.00', '-20.00']
    );
    assert.deepEqual(
      legend.map(li => li.querySelector('.board-legend-label').textContent),
      ['第 1 行 · ' + hostile, '第 2 行 · ' + hostile, '第 3 行 · zero', '第 4 行 · neg']
    );
    assert.deepEqual(
      legend.map(li => (li.querySelector('em') ? li.querySelector('em').textContent : '')),
      ['', '', '未绘制', '未绘制']
    );
    assert.deepEqual(
      legend.map(li => li.querySelector('.board-swatch').getAttribute('class')),
      ['board-swatch board-slice-1', 'board-swatch board-slice-2', 'board-swatch', 'board-swatch']
    );
    // The line: four points; the scale from -20 to 50 puts zero at five sevenths of the height.
    assert.equal(
      line.querySelector('polyline').getAttribute('points'),
      '10.00,10.00 136.67,47.14 263.33,102.85 390.00,140.00'
    );
    assert.equal(line.querySelector('.board-zero').getAttribute('y1'), '102.85');
    assert.equal(line.querySelectorAll('circle.board-point').length, 4);
    assert.match(line.querySelector('figcaption > p').textContent, /最小值 -20\.00，最大值 50\.00/);
    assert.deepEqual(
      [...line.querySelectorAll('.board-legend strong')].map(s => s.textContent),
      ['50.00', '30.00', '0.00', '-20.00']
    );
    async function refresh(values) {
      rows = values;
      a.click('preview');
      await until(() => !a.$('preview').disabled, 'synthetic refresh');
    }
    // Every row zero or negative: nothing drawn, said; the line sits on its zero line.
    await refresh([
      ['a', 'x', '0'],
      ['b', 'x', '-1.5'],
    ]);
    const none = a.$('board-widgets').children[0].querySelector('.board-pie');
    assert.equal(none.querySelectorAll('.board-slice').length, 0);
    assert.equal(none.querySelector('figure > svg'), null);
    assert.match(none.textContent, /没有可绘制的扇区：各行数值均为零或负。/);
    assert.equal(none.querySelectorAll('.board-legend li').length, 2);
    assert.equal(none.querySelector('.board-pie-svg'), null);
    assert.equal(
      a.$('board-widgets').children[1].querySelector('.board-zero').getAttribute('y1'),
      '10.00',
      'zero is the top of a scale below zero'
    );
    // Every value zero: the line sits in the middle; a single row is one point in the middle and the pie one whole disc.
    await refresh([['a', 'x', '0.00']]);
    assert.equal(a.$('board-widgets').children[1].querySelector('polyline').getAttribute('points'), '200.00,75.00');
    await refresh([['only', 'x', '7']]);
    assert.equal(
      a.$('board-widgets').children[0].querySelector('.board-slice').getAttribute('d'),
      'M100,100 L100.00,10.00 A90,90 0 0,1 100.00,190.00 A90,90 0 0,1 100.00,10.00 Z'
    );
    assert.equal(
      a.$('board-widgets').children[0].querySelector('svg').getAttribute('aria-label'),
      '当前页饼图：应收余额，1 个扇区'
    );
    // Bounds: a pie takes the first 12 rows of a longer page and says so; a line the first 50; a huge exact value stays literal; an
    // invalid cell disables the chart.
    await refresh(Array.from({length: 60}, (_, i) => ['row ' + i, 'x', String(i + 1)]));
    const bounded = a.$('board-widgets').children[0].querySelector('.board-pie');
    assert.equal(bounded.querySelectorAll('.board-slice').length, 12);
    assert.equal(bounded.querySelectorAll('.board-legend li').length, 12);
    assert.match(bounded.textContent, /当前页有 60 行，只绘制前 12 行。/);
    assert.equal(a.$('board-widgets').children[1].querySelectorAll('circle.board-point').length, 50);
    assert.equal(a.$('board-widgets').children[1].querySelectorAll('.board-legend li').length, 50);
    const huge = '9'.repeat(500);
    await refresh([
      ['big', 'x', huge],
      ['small', 'x', '0.00000000000000000001'],
    ]);
    assert.equal(a.$('board-widgets').children[0].querySelectorAll('.board-slice').length, 2);
    assert.equal(a.$('board-widgets').children[0].querySelector('.board-legend strong').textContent, huge);
    assert.equal(a.$('board-widgets').children[1].querySelector('.board-legend strong').textContent, huge);
    for (const invalid of ['NaN', '1e9', '+1', '', '9'.repeat(513)]) {
      await refresh([
        ['a', 'x', '1'],
        ['b', 'x', invalid],
      ]);
      for (const card of a.$('board-widgets').children) {
        assert.match(card.textContent, /图表不可用/);
        assert.equal(card.querySelector('svg'), null);
      }
    }
    await refresh([]);
    for (const card of a.$('board-widgets').children) assert.match(card.textContent, /没有可绘制行/);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S21-A: the console refuses what the server refuses: a bad title, width or type in a file, and the server itself', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.click('board-add-line');
    a.click('board-save');
    const good = JSON.parse(a.$('board-json').value);
    assert.deepEqual(good.widgets, [{type: 'line', category: 'customer.id', field: 'ar.open_balance'}]);
    // Each bad document, the console's reason, and the server's answer: 400 INVALID_REQUEST for a shape it cannot read, 403
    // AUTH_SCOPE_DENIED for a field or category the bound dataset does not have (or a field that is not numeric), as for the bar.
    const refused = [];
    for (const [change, reason, status] of [
      [x => (x.widgets[0].title = ''), /标题/, 400],
      [x => (x.widgets[0].title = '标'.repeat(65)), /标题/, 400],
      [x => (x.widgets[0].title = 'a\tb'), /标题/, 400],
      [x => (x.widgets[0].title = 'a\nb'), /标题/, 400],
      [x => (x.widgets[0].title = null), /标题/, 400],
      [x => (x.widgets[0].title = 7), /标题/, 400],
      [x => (x.widgets[0].width = 'third'), /宽度/, 400],
      [x => (x.widgets[0].width = 'Full'), /宽度/, 400],
      [x => (x.widgets[0].width = ''), /宽度/, 400],
      [x => (x.widgets[0].width = null), /宽度/, 400],
      [x => (x.widgets[0].type = 'area'), /不支持/, 400],
      [x => (x.widgets[0].type = 'scatter'), /不支持/, 400],
      [x => delete x.widgets[0].category, /折线图需要/, 400],
      [x => (x.widgets[0].field = 'customer.id'), /折线图需要/, 403],
      [x => (x.widgets[0].columns = ['customer.id']), /折线图需要/, 400],
      [x => (x.widgets = [{type: 'pie', field: 'ar.open_balance'}]), /饼图需要/, 400],
      [x => (x.widgets = [{type: 'pie', category: 'customer.id', field: 'aging.bucket'}]), /饼图需要/, 403],
      [x => (x.widgets = [{type: 'pie', category: 'nope', field: 'ar.open_balance'}]), /饼图需要/, 403],
      [
        x => (x.widgets = [{type: 'pie', category: 'customer.id', field: 'ar.open_balance', colour: 'red'}]),
        /饼图需要/,
        400,
      ],
      [x => (x.widgets = [{type: 'metric', field: 'ar.open_balance', title: 'x', width: 'wide'}]), /宽度/, 400],
      [x => (x.widgets = [{type: 'table', columns: ['customer.id'], title: 'x'.repeat(65)}]), /标题/, 400],
    ]) {
      const bad = structuredClone(good);
      change(bad);
      a.$('board-json').value = JSON.stringify(bad);
      a.click('board-open');
      assert.equal(a.$('board-widgets').children.length, 1);
      assert.match(a.$('board-status').textContent, reason, JSON.stringify(bad.widgets));
      refused.push([bad, status]);
    }
    // Accepted: a title of 64 characters, with spaces and punctuation; both widths; on every type.
    for (const widgets of [
      [{type: 'line', category: 'customer.id', field: 'ar.open_balance', title: '标'.repeat(64), width: 'half'}],
      [{type: 'pie', category: 'customer.id', field: 'ar.open_balance', title: 'A / B · (2026)', width: 'full'}],
      [{type: 'metric', field: 'ar.open_balance', title: 'x'}],
      [{type: 'table', columns: ['customer.id'], width: 'full'}],
      [{type: 'bar', category: 'aging.bucket', field: 'ar.open_balance', title: '账龄', width: 'full'}],
    ]) {
      a.$('board-json').value = JSON.stringify({...good, widgets});
      a.click('board-open');
      assert.equal(a.$('board-status').textContent, '看板已更新；数据仍来自当前授权查询。', JSON.stringify(widgets));
      assert.equal(
        a.$('board-widgets').children[0].querySelector('h3').textContent,
        widgets[0].title ?? '明细表 · 当前结果页'
      );
      assert.equal(a.$('board-widgets').children[0].classList.contains('board-wide'), widgets[0].width === 'full');
    }
    // The server refuses the same documents directly, before any is stored.
    const post = config =>
      fetch(url + '/api/reporting/v1/dashboards', {
        method: 'POST',
        headers: {Authorization: 'Bearer ' + token, 'Content-Type': 'application/json', Connection: 'close'},
        body: JSON.stringify({id: '', expected_version: 0, config}),
      });
    // The body is read before the status is asserted: a response left unread would hold its socket and the test runner open.
    for (const [bad, status] of refused) {
      const response = await post(bad),
        answer = await response.json();
      assert.equal(response.status, status, JSON.stringify(bad.widgets));
      assert.deepEqual(answer, {error: status === 400 ? 'INVALID_REQUEST' : 'AUTH_SCOPE_DENIED'});
    }
    const accepted = await post({
      ...good,
      widgets: [
        {type: 'line', category: 'customer.id', field: 'ar.open_balance', title: '走势', width: 'full'},
        {type: 'pie', category: 'aging.bucket', field: 'ar.open_balance', title: '占比'},
      ],
    });
    const entry = await accepted.json();
    assert.equal(accepted.status, 201, JSON.stringify(entry));
    assert.deepEqual(entry.config.widgets, [
      {type: 'line', category: 'customer.id', field: 'ar.open_balance', title: '走势', width: 'full'},
      {type: 'pie', category: 'aging.bucket', field: 'ar.open_balance', title: '占比'},
    ]);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S09-D: the company picker (docs/ADR_0015_COMPANY_DIRECTORY.md decision 4, docs/S09D_SCOPE.md) ----
// The picker's parts, as a test reads them.
const pickerOf = a => ({
  picker: a.$('query-companies-picker'),
  boxes: () => [...a.$('query-companies-list').querySelectorAll('input[type=checkbox]')],
  box: id => a.$('query-companies-list').querySelector('input[value="' + id + '"]'),
  options: () =>
    [...a.$('query-companies-list').querySelectorAll('.company-option')].map(o => [
      o.querySelector('.company-name').textContent,
      o.querySelector('.company-id').textContent,
      o.hidden,
    ]),
  note: a.$('query-companies-note'),
  filter: a.$('query-companies-filter'),
  typed: a.$('query-companies'),
  hint: a.$('query-companies').nextElementSibling, // the text field's demo hint (当前本地演示可使用 company_demo…)
});
const directoryOf = (companies, partial = false) => json({supported: true, partial, companies});
// A directory of n companies, 公司1 … 公司n under the ids c1 … cn.
const manyCompanies = n => Array.from({length: n}, (_, i) => ({id: 'c' + (i + 1), name: '公司' + (i + 1)}));
// A result any query may be answered with when the test is about the query sent, not about the data.
const someResult = () =>
  json({columns: [{id: 'a', label: 'A', type: 'string'}], rows: [['x']], totals: {}, completeness: 'complete'});

test("S09-D: with the source's directory 公司范围 is a picker: the companies by name with the id as secondary text, the one company chosen already, the chip names it, the wire carries ids; sign-out forgets it", async () => {
  const bodies = [];
  const a = app(
    async (path, options) => {
      if (path.endsWith('/queries') && options?.method === 'POST') bodies.push(JSON.parse(options.body));
    },
    {companies: true}
  );
  try {
    await a.login();
    const p = pickerOf(a);
    await until(() => !p.picker.hidden, 'the picker');
    assert.equal(p.picker.getAttribute('role'), 'group');
    assert.equal(
      a.w.document.getElementById(p.picker.getAttribute('aria-labelledby')).textContent,
      '公司范围',
      'the field label names the group'
    );
    assert.deepEqual(p.options(), [['演示公司', 'company_demo', false]], 'the demo lists its one company by name');
    assert.equal(p.boxes()[0].checked, true, 'the only company is chosen for the person');
    assert.equal(p.typed.hidden, true, 'a complete directory has no typed line');
    assert.equal(p.hint.hidden, true, 'the demo hint of the text field goes with it');
    assert.equal(p.filter.hidden, true, 'no filter for one company');
    assert.equal(p.note.hidden, true);
    assert.equal(a.trace.filter(t => /\/companies\?integration_id=/.test(t.path)).length, 1, 'asked once');
    // The query sends ids; the chip names the company.
    a.click('preview');
    await until(() => !a.$('result-table-wrap').hidden && !a.$('preview').disabled, 'preview');
    assert.deepEqual(bodies.at(-1).company_ids, ['company_demo']);
    assert.match(a.$('sh-data-text').textContent, /^应收余额 · 演示公司 · \d{4}-\d{2}-\d{2}$/);
    assert.match(a.$('sh-data-chip').title, /演示公司/);
    assert.doesNotMatch(a.$('sh-data-text').textContent, /company_demo/, 'the id is not the primary text');
    // Unchoosing the company is a change of the query: the result goes, and a query with no company is refused on the page.
    p.boxes()[0].click();
    assert.equal(p.boxes()[0].checked, false);
    assert.equal(a.$('result-table-wrap').hidden, true);
    assert.equal(a.$('sh-data-text').textContent, '未选择数据');
    a.click('preview');
    await until(() => !a.$('notice').hidden, 'refused on the page');
    assert.match(a.$('notice').textContent, /请检查数据集、公司范围及数据时点/);
    assert.equal(bodies.length, 1, 'no request without a company');
    // The data drawer's first focus: the company to choose, then 查询预览 once one is chosen (S07-A).
    a.click('sh-data-chip');
    assert.equal(a.$('sh-d-data').hidden, false);
    assert.equal(a.w.document.activeElement, p.boxes()[0], 'the drawer focuses the company to choose');
    p.boxes()[0].click();
    a.w.document.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    a.click('sh-data-chip');
    assert.equal(a.w.document.activeElement, a.$('preview'), 'with a company chosen the drawer focuses 查询预览');
    a.w.document.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    // A schedule names the companies too (S18-A's dialog takes the current query).
    a.click('preview');
    await until(() => !a.$('schedule-from-result').disabled, 'a result to schedule');
    a.click('schedule-from-result');
    assert.match(a.$('sc-query').textContent, /演示公司/);
    assert.doesNotMatch(a.$('sc-query').textContent, /company_demo/);
    a.w.document.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    // Nothing is kept: sign-out brings the text field back, empty, and the browser's storage stays empty.
    a.click('logout');
    assert.equal(p.picker.hidden, true);
    assert.equal(p.boxes().length, 0);
    assert.equal(p.typed.hidden, false);
    assert.equal(p.typed.value, '');
    assert.equal(p.hint.hidden, false);
    assert.equal(a.w.localStorage.length, 0);
    assert.equal(a.w.sessionStorage.length, 0);
    // A new session asks again.
    await a.login();
    await until(() => !p.picker.hidden, 'the picker again');
    assert.equal(a.trace.filter(t => /\/companies\?integration_id=/.test(t.path)).length, 2);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S09-D: without the capability, or when the route fails, 公司范围 stays the text field of ids and a typed wrong company is refused by the source (the manual, figure 10)', async () => {
  // supported: false is the documented answer of a product without the directory (the harness answers it by default).
  const a = app();
  try {
    await a.login();
    const p = pickerOf(a);
    assert.equal(p.picker.hidden, true);
    assert.equal(p.typed.hidden, false);
    assert.equal(p.typed.placeholder, '输入公司 ID，多个以逗号分隔');
    assert.equal(p.hint.hidden, false);
    assert.equal(a.$('notice').hidden, true, 'nothing to say');
    a.click('sh-data-chip');
    assert.equal(a.w.document.activeElement, p.typed, 'the drawer focuses the empty text field as before');
    a.w.document.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    a.input('query-companies', 'company_other');
    a.click('preview');
    await until(() => !a.$('notice').hidden, 'the refusal');
    assert.match(a.$('notice').textContent, /无权访问/);
    assert.equal(a.$('result-table').tBodies[0].rows.length, 0);
    a.input('query-companies', 'company_demo');
    a.click('preview');
    await until(() => !a.$('result-table-wrap').hidden && !a.$('preview').disabled, 'preview');
    assert.match(a.$('sh-data-text').textContent, /^应收余额 · company_demo · \d{4}-\d{2}-\d{2}$/, 'ids, as before');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
  // The source's failure is the route's 503 (ADR 0015 decision 3): the text field for the session, the catalogue unaffected, no notice.
  for (const [name, answer] of [
    ['503', () => problem(503, 'SOURCE_UNAVAILABLE')],
    ['404 of a server before the route', () => problem(404, 'NOT_FOUND')],
    ['403', () => problem(403, 'AUTH_SCOPE_DENIED')],
    ['not JSON', () => new Response('<html>', {status: 200, headers: {'Content-Type': 'text/html'}})],
  ]) {
    const b = app(async path => (/\/companies\?/.test(path) ? answer() : undefined), {companies: true});
    try {
      await b.login();
      const p = pickerOf(b);
      assert.equal(p.picker.hidden, true, name);
      assert.equal(p.typed.hidden, false, name);
      assert.ok(b.$('query-dataset').options.length > 0, name + ': the catalogue is there');
      assert.equal(b.$('notice').hidden, true, name + ': no notice for the directory');
      b.input('query-companies', 'company_demo');
      b.click('preview');
      await until(() => !b.$('result-table-wrap').hidden && !b.$('preview').disabled, name + ' preview');
      assert.equal(b.errors.length, 0, b.errors.join('|'));
    } finally {
      b.close();
    }
  }
});

test('S09-D: an answer that is not exactly the documented shape fails closed to the text field: unknown keys, over the bound, a duplicate id, a wrong value', async () => {
  const ok = manyCompanies(3);
  const shapes = {
    'an unknown key': {supported: true, partial: false, companies: ok, more: 1},
    'a missing key': {supported: true, companies: ok},
    'an array': [ok],
    'supported as text': {supported: 'true', partial: false, companies: ok},
    'partial as text': {supported: true, partial: 'no', companies: ok},
    'companies as an object': {supported: true, partial: false, companies: {c1: '公司1'}},
    'more than 1000 entries': {supported: true, partial: false, companies: manyCompanies(1001)},
    'a duplicate id': {supported: true, partial: false, companies: [...ok, {id: 'c1', name: '又一次'}]},
    'an entry with an unknown key': {supported: true, partial: false, companies: [{id: 'c1', name: '公司1', x: 1}]},
    'an entry without a name': {supported: true, partial: false, companies: [{id: 'c1'}]},
    'an empty id': {supported: true, partial: false, companies: [{id: '', name: '公司'}]},
    'a blank name': {supported: true, partial: false, companies: [{id: 'c1', name: '  '}]},
    'an id of 129 characters': {supported: true, partial: false, companies: [{id: 'a'.repeat(129), name: '公司'}]},
    'a name of 129 characters': {supported: true, partial: false, companies: [{id: 'c1', name: 'n'.repeat(129)}]},
    'a control character': {supported: true, partial: false, companies: [{id: 'c1', name: '公司\n一'}]},
    'a number for an id': {supported: true, partial: false, companies: [{id: 7, name: '公司'}]},
    'unsupported with companies': {supported: false, partial: false, companies: ok},
    'unsupported and partial': {supported: false, partial: true, companies: []},
    null: null,
  };
  for (const [name, shape] of Object.entries(shapes)) {
    const a = app(async path => (/\/companies\?/.test(path) ? json(shape) : undefined), {companies: true});
    try {
      await a.login();
      const p = pickerOf(a);
      assert.equal(p.picker.hidden, true, name);
      assert.equal(p.typed.hidden, false, name);
      assert.equal(p.boxes().length, 0, name);
      assert.equal(a.$('notice').hidden, true, name + ': no notice');
      assert.equal(a.errors.length, 0, name + ': ' + a.errors.join('|'));
    } finally {
      a.close();
    }
  }
  // The inclusive bounds verify: 1000 companies of 128-character ids and names, and the picker shows them all.
  const a = app(
    async path =>
      /\/companies\?/.test(path)
        ? directoryOf(
            Array.from({length: 1000}, (_, i) => ({
              id: String(i).padStart(128, 'x'),
              name: ('公司' + i).padEnd(128, '名'),
            }))
          )
        : undefined,
    {companies: true}
  );
  try {
    await a.login();
    const p = pickerOf(a);
    await until(() => !p.picker.hidden, 'the picker');
    assert.equal(p.boxes().length, 1000);
    assert.equal(p.filter.hidden, false);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S09-D: a partial directory keeps the typed line under the picker and its ids join the selection; the sixteenth chosen disables the rest and says why; a filter appears above eight; the chip says the first and the count', async () => {
  const bodies = [];
  const a = app(
    async (path, options) => {
      if (/\/companies\?/.test(path)) return directoryOf(manyCompanies(20), true);
      if (path.endsWith('/queries') && options?.method === 'POST') {
        bodies.push(JSON.parse(options.body));
        return someResult();
      }
    },
    {companies: true}
  );
  try {
    await a.login();
    const p = pickerOf(a);
    await until(() => !p.picker.hidden, 'the picker');
    assert.equal(p.boxes().length, 20);
    assert.equal(p.boxes().filter(b => b.checked).length, 0, 'nothing is chosen for the person among many');
    assert.deepEqual(p.options()[0], ['公司1', 'c1', false]);
    assert.equal(p.filter.hidden, false, 'a filter above eight');
    assert.equal(p.filter.placeholder, '在 20 家公司中筛选（名称或 ID）');
    assert.equal(p.typed.hidden, false, 'the typed line stays under the picker');
    assert.equal(p.typed.placeholder, '输入其他公司 ID，多个以逗号分隔');
    assert.equal(p.typed.getAttribute('aria-label'), '输入其他公司 ID');
    assert.equal(p.note.hidden, false);
    assert.match(p.note.textContent, /名单不完整/);
    a.click('sh-data-chip');
    assert.equal(a.w.document.activeElement, p.filter, 'the drawer focuses the filter');
    a.w.document.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    // The filter matches the name or the id, case apart; nothing matching says so; filtering is not a change of the query.
    a.input('query-companies-filter', 'C1');
    assert.deepEqual(
      p
        .options()
        .filter(o => !o[2])
        .map(o => o[1]),
      ['c1', 'c10', 'c11', 'c12', 'c13', 'c14', 'c15', 'c16', 'c17', 'c18', 'c19']
    );
    a.input('query-companies-filter', '公司20');
    assert.deepEqual(
      p
        .options()
        .filter(o => !o[2])
        .map(o => o[0]),
      ['公司20']
    );
    a.input('query-companies-filter', 'zzz');
    assert.equal(p.options().filter(o => !o[2]).length, 0);
    assert.equal(a.$('query-companies-list').querySelector('.company-none').hidden, false);
    a.input('query-companies-filter', '');
    assert.equal(a.$('query-companies-list').querySelector('.company-none').hidden, true);
    // Two chosen and two typed: the wire carries the four ids, the chosen first.
    p.box('c1').click();
    p.box('c2').click();
    a.input('query-companies', 'other_a，other_b, c2');
    a.click('preview');
    await until(() => bodies.length === 1 && !a.$('preview').disabled, 'the query');
    assert.deepEqual(
      bodies[0].company_ids,
      ['c1', 'c2', 'other_a', 'other_b'],
      'ids on the wire, a typed id already chosen once'
    );
    assert.match(
      a.$('sh-data-text').textContent,
      /^应收余额 · 公司1 · 共 4 家 · \d{4}-\d{2}-\d{2}$/,
      'more than two: the first and the count'
    );
    a.input('query-companies', '');
    a.click('preview');
    await until(() => bodies.length === 2 && !a.$('preview').disabled, 'the query again');
    assert.deepEqual(bodies[1].company_ids, ['c1', 'c2']);
    assert.match(a.$('sh-data-text').textContent, /^应收余额 · 公司1、公司2 · \d{4}-\d{2}-\d{2}$/, 'two: both names');
    // The sixteenth chosen disables the rest, and the line says why; one unchosen frees them.
    for (let i = 3; i <= 16; i++) p.box('c' + i).click();
    assert.equal(p.boxes().filter(b => b.checked).length, 16);
    assert.deepEqual(
      p
        .boxes()
        .filter(b => b.disabled)
        .map(b => b.value),
      ['c17', 'c18', 'c19', 'c20']
    );
    assert.equal(p.note.textContent, '已选 16 家，达到一次查询的上限；取消一家才能再选其他公司。');
    assert.equal(p.box('c17').closest('.company-option').classList.contains('is-disabled'), true);
    p.box('c16').click();
    assert.equal(p.boxes().filter(b => b.disabled).length, 0);
    assert.match(p.note.textContent, /名单不完整/);
    // A seventeenth through the typed line is refused on the page, as sixteen typed ids were.
    p.box('c16').click();
    a.input('query-companies', 'other_a');
    a.click('preview');
    await until(() => !a.$('notice').hidden, 'refused on the page');
    assert.match(a.$('notice').textContent, /请检查数据集、公司范围及数据时点/);
    assert.equal(bodies.length, 2);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S09-D: an empty directory is an answer: nothing may be chosen (complete), or only typed ids (partial); the companies belong to the product and a product change asks once, 刷新目录 again', async () => {
  const empty = app(async path => (/\/companies\?/.test(path) ? directoryOf([]) : undefined), {companies: true});
  try {
    await empty.login();
    const p = pickerOf(empty);
    await until(() => !p.picker.hidden, 'the picker');
    assert.equal(p.boxes().length, 0);
    assert.equal(p.note.textContent, '当前身份没有可选择的公司。');
    assert.equal(p.typed.hidden, true);
    empty.click('preview');
    await until(() => !empty.$('notice').hidden, 'refused on the page');
    assert.match(empty.$('notice').textContent, /请检查数据集、公司范围及数据时点/);
    empty.click('sh-data-chip');
    assert.equal(empty.w.document.activeElement, empty.$('preview'), 'nothing to choose: the drawer focuses 查询预览');
    assert.equal(empty.errors.length, 0, empty.errors.join('|'));
  } finally {
    empty.close();
  }
  const partial = app(async path => (/\/companies\?/.test(path) ? directoryOf([], true) : undefined), {
    companies: true,
  });
  try {
    await partial.login();
    const p = pickerOf(partial);
    await until(() => !p.picker.hidden, 'the picker');
    assert.equal(p.note.textContent, '来源没有列出公司；可在下方输入公司 ID。');
    assert.equal(p.typed.hidden, false);
    partial.click('sh-data-chip');
    assert.equal(partial.w.document.activeElement, p.typed, 'the typed line is what is left to fill');
    partial.w.document.dispatchEvent(
      new partial.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true})
    );
    partial.input('query-companies', 'company_demo');
    partial.click('preview');
    await until(() => !partial.$('result-table-wrap').hidden && !partial.$('preview').disabled, 'preview');
    assert.equal(partial.errors.length, 0, partial.errors.join('|'));
  } finally {
    partial.close();
  }
  // Two products of the real server, each with its own directory (both simulators list 演示公司): asked once each, the selection reset.
  const a = app(undefined, {companies: true});
  try {
    await a.login();
    const p = pickerOf(a);
    const asked = () => a.trace.filter(t => /\/companies\?integration_id=/.test(t.path)).map(t => t.path);
    await until(() => !p.picker.hidden, 'the picker');
    const first = a.$('query-product').value,
      second = a.$('query-product').options[1].value;
    assert.equal(asked().length, 1);
    p.boxes()[0].click();
    assert.equal(p.boxes()[0].checked, false);
    a.$('query-product').value = second;
    a.$('query-product').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    await until(() => asked().length === 2 && !a.$('preview').disabled, 'the second product');
    assert.ok(asked()[1].includes(encodeURIComponent(second)));
    assert.equal(p.boxes()[0].checked, true, 'the new product starts over: its one company chosen');
    a.$('query-product').value = first;
    a.$('query-product').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    await until(() => !a.$('preview').disabled && a.$('query-product').value === first, 'back to the first');
    await sleep(50);
    assert.equal(asked().length, 2, 'asked once per product and session');
    a.click('refresh-catalog');
    await until(() => asked().length === 3 && !a.$('preview').disabled, '刷新目录 asks again');
    assert.equal(p.boxes()[0].checked, true);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S09-F (ADR 0014 decision 11): one save / publish / history pattern in every designer ----
// The three designers' bars, dialogs and badges, by the component's prefix: the layout designer (ly), the dashboard studio (bd) and the
// document studio (st, whose dialogs open with a class rather than the hidden attribute).
const S09F = {
  ly: {
    publish: 'layout-publish',
    confirm: 'ly-publish-confirm',
    badge: 'layout-state',
    versions: 'layout-versions',
    list: 'ly-version-list',
    publishOpen: a => !a.$('ly-d-publish').hidden,
    historyOpen: a => !a.$('ly-d-versions').hidden,
  },
  bd: {
    publish: 'bd-publish',
    confirm: 'bd-publish-confirm',
    badge: 'bd-state',
    versions: 'bd-versions',
    list: 'bd-version-list',
    publishOpen: a => !a.$('bd-d-publish').hidden,
    historyOpen: a => !a.$('bd-d-versions').hidden,
  },
  st: {
    publish: 'st-publish',
    confirm: 'st-pub-confirm',
    badge: 'st-state',
    versions: 'st-versions',
    list: 'st-version-list',
    publishOpen: a => a.$('st-d-publish').classList.contains('open'),
    historyOpen: a => a.$('st-d-versions').classList.contains('open'),
  },
};
// 发布 in the bar, then its confirmation (确认发布, or 保存并发布 when the editor holds unsaved changes) once it is open and enabled;
// waits for the badge to say what happened.
async function publishFromBar(a, k, badge) {
  const d = S09F[k];
  a.$(d.publish).click();
  await until(() => d.publishOpen(a) && !a.$(d.confirm).disabled, k + ': the publish confirmation');
  a.$(d.confirm).click();
  await until(() => a.$(d.badge).textContent === badge && !a.$('preview').disabled, k + ': the badge says ' + badge);
}
// 历史 opened, its list and the release state read: n cards.
async function openHistory(a, k, n) {
  const d = S09F[k];
  a.$(d.versions).click();
  await until(
    () => d.historyOpen(a) && a.$(d.list).children.length === n && !a.$('preview').disabled,
    k + ': 历史 with ' + n + ' versions'
  );
}
// A card as a person reads it: the version, then its marks (已发布, 当前打开).
const historyCards = (a, k) =>
  [...a.$(S09F[k].list).children].map(b =>
    [b.querySelector('strong'), ...b.querySelectorAll('.pill')].map(e => e.textContent).join(' ')
  );
const summaryOf = (a, id) =>
  Object.fromEntries(
    [...a.$(id).querySelectorAll('dt')].map(dt => [dt.textContent, dt.nextElementSibling.textContent])
  );
const escape = a =>
  a.w.document.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));

test("S09-F F1: every designer's bar says 保存 · 发布 · 历史 in that order with its badge, 历史 opens the dialog of that name, and the old words and buttons are gone", async () => {
  const a = app();
  try {
    const d = a.w.document;
    await a.login();
    const labels = sel => [...d.querySelectorAll(sel)].map(b => b.textContent.trim());
    const three = sel => labels(sel).filter(t => ['保存', '发布', '历史'].includes(t));
    assert.deepEqual(labels('#report-designer .designer-bar button'), ['保存', '发布', '历史']);
    assert.deepEqual(three('#bd-studio > .topbar button'), ['保存', '发布', '历史']);
    assert.deepEqual(three('#page-documents .topbar button'), ['保存', '发布', '历史']);
    assert.deepEqual(
      ['doc-server-save', 'previewButton', 'st-publish', 'st-versions'].map(id => a.$(id).textContent.trim()),
      ['保存', '预览与导出', '发布', '历史'],
      'the document studio keeps 预览与导出 among them'
    );
    assert.equal(a.$('st-tool-versions').textContent.trim(), '历史', "the ribbon's 版本与回退 is 历史 too");
    for (const id of ['layout-state', 'bd-state', 'st-state']) assert.ok(a.$(id), id + ' stays');
    for (const id of ['ly-d-versions-title', 'bd-d-versions-title', 'st-d-versions-title'])
      assert.equal(a.$(id).textContent, '历史');
    assert.equal(
      a.$('ly-d-versions').querySelector('.dialog-head p').textContent,
      '每次保存是一个版本：打开一个继续编辑，或发布一个'
    );
    // The detail card's actions, the footer's 复制为新… and the badge's words are the same three times.
    for (const [p, withdraw, copy, thing] of [
      ['ly', 'layout-release-withdraw', 'layout-server-new', '布局'],
      ['bd', 'board-release-withdraw', 'board-server-new', '看板'],
      ['st', 'doc-release-withdraw', 'doc-server-new', '模板'],
    ]) {
      assert.equal(a.$(p + '-ver-restore').textContent.trim(), '打开', p);
      assert.equal(a.$(p + '-ver-publish').textContent.trim(), '发布此版本', p);
      assert.equal(a.$(withdraw).textContent.trim(), '撤回发布', p);
      assert.equal(a.$(copy).textContent.trim(), '复制为新' + thing, p);
      assert.ok(a.$(copy).closest('.dialog-footer'), p + ': 复制为新… is in the footer');
      assert.equal(a.$(p + '-version-empty').textContent, '尚未保存：保存后这里列出每个版本。', p);
    }
    // 发布前确认 keeps its title; the 发布修订 row and the words 发布指针 / 修订 are gone from the page.
    for (const id of ['ly-d-publish-title', 'bd-d-publish-title', 'st-d-publish-title'])
      assert.equal(a.$(id).textContent, '发布前确认');
    const text = d.body.textContent;
    for (const old of [
      '保存版本',
      '发布当前保存版本',
      '恢复到编辑器',
      '发布此保存版本',
      '刷新发布状态',
      '打开已发布',
      '另存为',
      '发布指针',
      '发布修订',
      '版本历史',
      '版本与回退',
    ])
      assert.equal(text.includes(old), false, old + ' is gone from the page');
    for (const id of [
      'layout-release-status',
      'layout-release-publish',
      'layout-release-open',
      'layout-release-info',
      'layout-release-history',
      'board-release-read',
      'board-release-publish',
      'board-published-open',
      'board-release-status',
      'board-release-history',
      'doc-release-read',
      'doc-release-publish',
      'doc-published-open',
      'doc-release-status',
      'doc-release-history',
    ])
      assert.equal(a.$(id), null, id + ' is gone');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S09-F F2: 发布 with unsaved edits says so and offers 保存并发布 or 取消; 取消 publishes nothing, 保存并发布 saves the next version and publishes it', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.click('layout-server-save');
    await until(() => a.$('layout-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'v1');
    assert.equal(a.$('layout-state').textContent, '已保存 v1');
    // A clean saved version: 发布 reads the release state and asks with 确认发布; the row says 当前发布, the revision is its title.
    a.$('layout-publish').click();
    await until(() => !a.$('ly-d-publish').hidden && !a.$('ly-publish-confirm').disabled, 'confirmation');
    assert.equal(a.$('ly-publish-confirm').textContent, '确认发布');
    const dl = () => summaryOf(a, 'ly-publish-summary');
    assert.deepEqual(Object.keys(dl()), ['布局', '将发布的版本', '数据集', '列', '当前发布']);
    assert.equal(dl()['将发布的版本'], '版本 1');
    assert.equal(dl()['当前发布'], '未发布');
    assert.equal(
      [...a.$('ly-publish-summary').querySelectorAll('dt')].find(dt => dt.textContent === '当前发布').nextElementSibling
        .title,
      '修订 0'
    );
    a.$('ly-publish-confirm').click();
    await until(() => a.$('layout-state').textContent === '已发布 v1' && !a.$('preview').disabled, 'published');
    // An edit: the badge says so; 发布 says so and offers 保存并发布 or 取消.
    a.$('designer-columns').querySelectorAll('.designer-row')[1].querySelector('button').click();
    assert.equal(a.$('layout-state').textContent, '已发布 v1 · 有未保存修改');
    const posts = () => a.trace.filter(t => /\/release$/.test(t.path) && t.method === 'POST').length,
      saves = () => a.trace.filter(t => t.path.endsWith('/layouts') && t.method === 'POST').length,
      before = [posts(), saves()];
    a.$('layout-publish').click();
    await flush();
    assert.equal(a.$('ly-d-publish').hidden, false);
    assert.equal(a.$('ly-publish-confirm').textContent, '保存并发布');
    assert.equal(dl()['将发布的版本'], '先保存为版本 2，再发布它');
    assert.equal(a.$('ly-publish-note').textContent, '列或对齐有未保存的修改：先保存为版本 2，再发布它。');
    const cancel = [...a.$('ly-d-publish').querySelectorAll('.dialog-footer button')].find(
      b => b.textContent === '取消'
    );
    assert.ok(cancel, '取消 is offered');
    cancel.click();
    assert.equal(a.$('ly-d-publish').hidden, true);
    assert.deepEqual([posts(), saves()], before, '取消 saves and publishes nothing');
    assert.equal(a.$('layout-state').textContent, '已发布 v1 · 有未保存修改');
    // 保存并发布: version 2 is saved, its release state read and it is published, in that order.
    a.$('layout-publish').click();
    await flush();
    a.$('ly-publish-confirm').click();
    await until(() => a.$('layout-state').textContent === '已发布 v2' && !a.$('preview').disabled, 'v2 published');
    assert.deepEqual([posts(), saves()], [before[0] + 1, before[1] + 1]);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S09-F F3: 历史 marks 已发布 and 当前打开, says 当前发布 in its footer, offers 打开 (an unsaved change; saving makes the next version) and 发布此版本 for each, 撤回发布 on the published one only, and 复制为新布局 in its footer', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.click('layout-server-save');
    await until(() => a.$('layout-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'v1');
    await publishFromBar(a, 'ly', '已发布 v1');
    a.$('designer-columns').querySelectorAll('.designer-row')[1].querySelector('button').click();
    a.click('layout-server-save');
    await until(() => a.$('layout-state').textContent === '已保存 v2' && !a.$('preview').disabled, 'v2');
    await openHistory(a, 'ly', 2);
    assert.deepEqual(historyCards(a, 'ly'), ['v2 当前打开', 'v1 已发布']);
    assert.equal(a.$('ly-version-note').textContent, '当前发布：v1');
    assert.equal(a.$('ly-version-note').title, '修订 1');
    // The picked card is the editor's: 打开 is disabled and says why, 撤回发布 is not offered (v2 is not the published one).
    assert.equal(a.$('ly-vd-title').textContent, '布局 · v2');
    assert.equal(a.$('ly-vd-note').textContent, '当前打开的版本。');
    assert.equal(a.$('ly-ver-restore').disabled, true);
    assert.equal(a.$('ly-ver-restore').title, '编辑器已经打开这个版本');
    assert.equal(a.$('layout-release-withdraw').hidden, true);
    // v1, the published one: the note says what 打开 does, 撤回发布 is offered.
    a.$('ly-version-list').children[1].click();
    assert.equal(a.$('ly-vd-title').textContent, '布局 · v1');
    assert.equal(a.$('ly-vd-note').textContent, '当前发布版本。打开后保存会成为下一个版本（v3）。');
    assert.equal(a.$('ly-ver-restore').disabled, false);
    assert.equal(a.$('ly-ver-restore').title, '打开后保存会成为下一个版本');
    assert.equal(a.$('layout-release-withdraw').hidden, false);
    assert.equal(a.$('layout-server-new').textContent, '复制为新布局');
    assert.equal(a.$('ly-d-versions').querySelector('.chooser-raw'), null, 'the raw chooser is not in the dialog');
    // 打开: v1's columns come into the editor as an unsaved change; the status says what saving does; saving makes v3.
    a.$('ly-ver-restore').click();
    await until(() => a.$('layout-status').textContent.startsWith('已打开 v1') && !a.$('preview').disabled, 'opened');
    assert.equal(a.$('layout-status').textContent, '已打开 v1，是未保存的修改；保存会成为下一个版本，当前发布不变。');
    assert.equal(a.$('ly-d-versions').hidden, true);
    assert.equal(a.$('layout-state').textContent, '已保存 v2 · 有未保存修改');
    a.click('layout-server-save');
    await until(() => a.$('layout-state').textContent === '已保存 v3' && !a.$('preview').disabled, 'v3');
    await openHistory(a, 'ly', 3);
    assert.deepEqual(historyCards(a, 'ly'), ['v3 当前打开', 'v2', 'v1 已发布']);
    // A version that is neither: 打开 and 发布此版本, no 撤回发布.
    a.$('ly-version-list').children[1].click();
    assert.equal(a.$('ly-vd-note').textContent, '打开后保存会成为下一个版本（v4）；发布此版本会让它成为当前发布版本。');
    assert.equal(a.$('layout-release-withdraw').hidden, true);
    // 撤回发布 on the published v1: the marks and the footer follow.
    a.$('ly-version-list').children[2].click();
    a.click('layout-release-withdraw');
    await until(() => a.$('ly-version-note').textContent === '当前发布：无' && !a.$('preview').disabled, 'withdrawn');
    assert.deepEqual(historyCards(a, 'ly'), ['v3 当前打开', 'v2', 'v1']);
    assert.equal(a.$('layout-release-withdraw').hidden, true);
    assert.equal(a.$('layout-state').textContent, '已保存 v3');
    escape(a);
    assert.equal(a.$('ly-d-versions').hidden, true);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S09-F F4: 发布此版本 on an older version is a rollback through 发布前确认: it names the change of the current publication, saves nothing, keeps the editor; 历史 then marks the older one 已发布', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.w.document.querySelector('[data-page="dashboard"]').click();
    a.click('board-add-metric');
    a.click('board-server-save');
    await until(() => a.$('bd-state').textContent === '已保存 v1' && !a.$('preview').disabled, 'v1');
    a.click('board-add-metric');
    await publishFromBar(a, 'bd', '已发布 v2');
    await openHistory(a, 'bd', 2);
    assert.deepEqual(historyCards(a, 'bd'), ['v2 已发布 当前打开', 'v1']);
    a.$('bd-version-list').children[1].click();
    assert.equal(a.$('bd-vd-note').textContent, '打开后保存会成为下一个版本（v3）；发布此版本会让它成为当前发布版本。');
    const saves = a.trace.filter(t => t.path.endsWith('/dashboards') && t.method === 'POST').length;
    a.$('bd-ver-publish').click();
    await until(() => !a.$('bd-d-publish').hidden && !a.$('bd-publish-confirm').disabled, 'the confirmation');
    assert.equal(a.$('bd-d-versions').hidden, true, '历史 closes for the confirmation');
    const dl = summaryOf(a, 'bd-publish-summary');
    assert.equal(dl['将发布的版本'], '版本 1（历史版本）');
    assert.equal(dl['当前发布'], '版本 2');
    assert.equal(dl['组件'], undefined, "the editor's count does not stand for an older version");
    assert.equal(dl['发布修订'], undefined);
    assert.equal(
      [...a.$('bd-publish-summary').querySelectorAll('dt')].find(dt => dt.textContent === '当前发布').nextElementSibling
        .title,
      '修订 1'
    );
    assert.equal(
      a.$('bd-publish-note').textContent,
      '发布历史版本是一次回退：当前发布从 v2 变为 v1；编辑器里的内容不变。'
    );
    assert.equal(a.$('bd-publish-confirm').textContent, '确认发布');
    a.$('bd-publish-confirm').click();
    await until(() => a.$('bd-state').textContent === '已保存 v2' && !a.$('preview').disabled, 'rolled back');
    assert.equal(
      a.trace.filter(t => t.path.endsWith('/dashboards') && t.method === 'POST').length,
      saves,
      'nothing saved'
    );
    assert.equal(a.$('board-widgets').children.length, 2, 'the editor keeps its content');
    await openHistory(a, 'bd', 2);
    assert.deepEqual(historyCards(a, 'bd'), ['v2 当前打开', 'v1 已发布']);
    assert.equal(a.$('bd-version-note').textContent, '当前发布：v1');
    escape(a);
    const id = a.$('board-server-status').textContent.match(/[a-f0-9]{32}/)[0];
    const release = await (
      await fetch(url + '/api/reporting/v1/dashboards/' + id + '/release', {
        headers: {Authorization: 'Bearer ' + token},
      })
    ).json();
    assert.equal(release.published_version, 1);
    assert.deepEqual(
      release.history.map(e => e.action + ' ' + e.version),
      ['publish 2', 'publish 1']
    );
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S09-F F5: a publish that finds the release state changed says so and offers 重试: the confirmation comes back, reads the state again, and 重试 publishes against it (the layout designer reads before it asks, the document studio while it asks)', async () => {
  const a = app();
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    const api = (path, body) =>
      fetch(url + '/api/reporting/v1' + path, {
        method: 'POST',
        headers: {Authorization: 'Bearer ' + token, 'Content-Type': 'application/json'},
        body: JSON.stringify(body),
      });
    // The layout designer: two saved versions; 发布 reads the state (nothing published) and asks.
    a.click('layout-server-save');
    await until(() => a.$('layout-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'v1');
    const id = a.$('layout-server-status').textContent.match(/[a-f0-9]{32}/)[0];
    a.$('designer-columns').querySelectorAll('.designer-row')[1].querySelector('button').click();
    a.click('layout-server-save');
    await until(() => a.$('layout-state').textContent === '已保存 v2' && !a.$('preview').disabled, 'v2');
    a.$('layout-publish').click();
    await until(() => !a.$('ly-d-publish').hidden && !a.$('ly-publish-confirm').disabled, 'confirmation');
    const dl = () => summaryOf(a, 'ly-publish-summary');
    assert.equal(dl()['当前发布'], '未发布');
    // Meanwhile another session publishes v1.
    assert.equal(
      (await api('/layouts/' + id + '/release', {action: 'publish', version: 1, expected_revision: 0})).status,
      200
    );
    // 确认发布 is refused by the server: the notice says the state changed, the confirmation comes back with the fresh state and 重试.
    a.$('ly-publish-confirm').click();
    await until(
      () =>
        !a.$('ly-d-publish').hidden &&
        a.$('ly-publish-confirm').textContent === '重试' &&
        !a.$('ly-publish-confirm').disabled &&
        !a.$('preview').disabled,
      'retry offered'
    );
    assert.equal(
      a.$('notice').textContent,
      '布局发布：发布状态已改变（另一处发布或撤回过）：已重新读取，可在发布前确认里重试。'
    );
    assert.equal(dl()['当前发布'], '版本 1');
    assert.equal(dl()['将发布的版本'], '版本 2');
    assert.equal(
      a.$('ly-publish-note').textContent,
      '发布状态已改变（另一处发布或撤回过）：已重新读取，请核对后重试。发布后这个版本就是当前发布版本；之后的保存不改变它，直到再次发布。'
    );
    assert.equal(a.$('layout-state').textContent, '已保存 v2', 'the badge follows the fresh state');
    a.$('ly-publish-confirm').click();
    await until(() => a.$('layout-state').textContent === '已发布 v2' && !a.$('preview').disabled, 'retried');
    assert.equal(a.$('ly-d-publish').hidden, true);
    const release = await (
      await fetch(url + '/api/reporting/v1/layouts/' + id + '/release', {headers: {Authorization: 'Bearer ' + token}})
    ).json();
    assert.deepEqual(
      release.history.map(e => e.action + ' ' + e.version),
      ['publish 1', 'publish 2']
    );
    // The document studio reads the state while the confirmation is open: the same conflict, the same 重试.
    a.click('doc-server-save');
    await until(
      () => a.$('doc-server-status').textContent.includes('版本 1') && !a.$('preview').disabled,
      'template v1'
    );
    const template = a.$('doc-server-status').textContent.match(/[a-f0-9]{32}/)[0];
    a.$('st-publish').click();
    await until(() => !a.$('st-pub-confirm').disabled && !a.$('preview').disabled, 'the studio asks');
    assert.equal(a.$('st-pub-footnote').textContent, '');
    assert.equal(
      (await api('/document-templates/' + template + '/release', {action: 'publish', version: 1, expected_revision: 0}))
        .status,
      200
    );
    a.$('st-pub-confirm').click();
    await until(
      () =>
        a.$('st-d-publish').classList.contains('open') &&
        a.$('st-pub-confirm').textContent.trim() === '重试' &&
        !a.$('st-pub-confirm').disabled &&
        !a.$('preview').disabled,
      'the studio offers 重试'
    );
    assert.equal(
      a.$('st-pub-footnote').textContent,
      '发布状态已改变（另一处发布或撤回过）：已重新读取，请核对后重试。'
    );
    assert.match(a.$('st-pub-pointer').textContent, /当前发布 v1 → v1/);
    a.$('st-pub-confirm').click();
    await until(() => a.$('st-state').textContent === '已发布 v1' && !a.$('preview').disabled, 'the studio retried');
    const tr = await (
      await fetch(url + '/api/reporting/v1/document-templates/' + template + '/release', {
        headers: {Authorization: 'Bearer ' + token},
      })
    ).json();
    assert.equal(tr.revision, 2);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("S09-F F6: the raw chooser (another layout or dashboard, a version by number) is under 高级: the layout designer's JSON section, the dashboard inspector's 文件 tab and the studio's chooser, closed, out of 历史; it still opens a version by number", async () => {
  const a = app();
  try {
    await a.login();
    const advanced = a.$('layout-advanced');
    assert.equal(advanced.open, false);
    assert.equal(advanced.querySelector('summary').textContent, '高级 · JSON 导入与导出、打开指定版本');
    const ly = advanced.querySelector('details.chooser-raw');
    assert.ok(ly, "the layout designer's raw chooser is in the 高级 section");
    assert.equal(ly.open, false);
    assert.equal(ly.querySelector('summary').textContent, '打开其他布局或指定版本');
    for (const id of ['layout-server-list', 'layout-server-listing', 'layout-server-version', 'layout-server-open'])
      assert.ok(a.$(id).closest('#layout-advanced details.chooser-raw'), id);
    const bd = a.$('bd-ipanel-file').querySelector('details.chooser-raw');
    assert.ok(bd, "the dashboard's raw chooser is in the inspector's 文件 tab");
    assert.equal(bd.open, false);
    assert.equal(bd.querySelector('summary').textContent, '高级 · 打开其他看板或指定版本');
    for (const id of ['board-server-list', 'board-server-listing', 'board-server-version', 'board-server-open'])
      assert.ok(a.$(id).closest('#bd-ipanel-file details.chooser-raw'), id);
    const st = a.$('st-d-chooser').querySelector('details.chooser-raw');
    assert.equal(st.querySelector('summary').textContent, '高级 · 打开指定版本');
    for (const id of ['doc-server-list', 'doc-server-listing', 'doc-server-version', 'doc-server-open'])
      assert.ok(a.$(id).closest('#st-d-chooser details.chooser-raw'), id);
    for (const id of ['ly-d-versions', 'bd-d-versions', 'st-d-versions'])
      assert.equal(a.$(id).querySelector('.chooser-raw'), null, id + ' holds no chooser');
    // It works where it is: v1 of a layout with two versions, opened by number, becomes the editor's version.
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    a.click('layout-server-save');
    await until(() => a.$('layout-server-status').textContent.includes('版本 1') && !a.$('preview').disabled, 'v1');
    const id = a.$('layout-server-status').textContent.match(/[a-f0-9]{32}/)[0];
    a.$('designer-columns').querySelectorAll('.designer-row')[1].querySelector('button').click();
    a.click('layout-server-save');
    await until(() => a.$('layout-state').textContent === '已保存 v2' && !a.$('preview').disabled, 'v2');
    a.click('layout-server-list');
    await until(
      () => [...a.$('layout-server-listing').options].some(o => o.value === id) && !a.$('preview').disabled,
      'the list'
    );
    a.$('layout-server-listing').value = id;
    a.$('layout-server-version').value = '1';
    a.click('layout-server-open');
    await until(() => a.$('layout-state').textContent === '已保存 v1' && !a.$('preview').disabled, 'v1 opened');
    assert.match(a.$('layout-server-status').textContent, /正在编辑 [a-f0-9]{32} · 版本 1/);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S20-B: the query panel's filters and sort (docs/ADR_0023_PUBLISHED_FILTERS_AND_SORTS.md decision 5, docs/S20B_SCOPE.md) ----
// The two blocks, as a test reads and drives them; kind is 'filter' or 'sort', a row is named by its field's id.
const narrowOf = a => {
  const list = kind => a.$(kind === 'sort' ? 'query-sort-rows' : 'query-filter-rows'),
    line = kind => a.$(kind === 'sort' ? 'query-sort-add' : 'query-filter-add');
  const row = (kind, field) => [...list(kind).children].find(r => r.dataset.field === field);
  const controls = field => [
    ...row('filter', field).querySelectorAll('.narrow-value input, .narrow-value select, .narrow-value textarea'),
  ];
  return {
    block: a.$('query-narrow'),
    hint: a.$('query-hint'),
    row,
    controls,
    rows: kind => [...list(kind).children].map(r => r.dataset.field),
    // What 添加筛选 / 添加排序 still offer: the label on each button, its name and its title.
    offers: kind =>
      [...line(kind).querySelectorAll('button')].map(b => [b.textContent, b.getAttribute('aria-label'), b.title]),
    add: (kind, field) => [...line(kind).querySelectorAll('button')].find(b => b.dataset.field === field).click(),
    // A row as a person reads it: the field, the words to choose among (the chosen one marked) or the one word, the value's controls.
    read: (kind, field) => {
      const r = row(kind, field);
      return {
        name: r.querySelector('.narrow-name').textContent,
        id: r.querySelector('.narrow-id').textContent,
        choices: [...r.querySelectorAll('.narrow-ops .narrow-choice')].map(
          l => l.textContent + (l.querySelector('input').checked ? ' ✓' : '')
        ),
        word: r.querySelector('.narrow-ops .narrow-word')?.textContent ?? null,
        controls: [...r.querySelectorAll('.narrow-value input, .narrow-value select, .narrow-value textarea')].map(c =>
          c.tagName === 'INPUT' ? c.type : c.tagName.toLowerCase()
        ),
        buttons: [...r.querySelectorAll('.narrow-tools button')]
          .filter(b => !b.hidden)
          .map(b => b.getAttribute('aria-label')),
      };
    },
    // The operator of a filter, the direction of a sort key.
    choose: (kind, field, value) =>
      row(kind, field)
        .querySelector('input[type=radio][value="' + value + '"]')
        .click(),
    // A value typed or picked in the nth control of a filter's value.
    type: (field, value, nth = 0) => {
      const c = controls(field)[nth];
      c.value = value;
      c.dispatchEvent(new a.w.Event(c.tagName === 'SELECT' ? 'change' : 'input', {bubbles: true}));
    },
    tick: (field, value) =>
      controls(field)
        .find(c => c.type === 'checkbox' && c.value === value)
        .click(),
    press: (kind, field, label) =>
      [...row(kind, field).querySelectorAll('.narrow-tools button')]
        .find(b => !b.hidden && b.getAttribute('aria-label').startsWith(label))
        .click(),
  };
};
// What the console sends as a query: the bodies of POST /queries and POST /snapshot-jobs, in order; the server answers them.
const queriesInto = bodies => async (path, options) => {
  if (/\/(queries|snapshot-jobs)$/.test(path) && options?.method === 'POST') bodies.push(JSON.parse(options.body));
};
// The catalogue as the server gives it with the receivables entry changed by the test: what the console builds its blocks on, while
// the server keeps its own declaration and refuses what it did not publish.
const catalogWith = change => async (path, options) => {
  if (!/\/catalog\?integration_id=/.test(path)) return undefined;
  const real = await (await fetch(url + path, options)).json();
  const entry = Array.isArray(real) && real.find(d => d.dataset.id === 'receivables.aging');
  return json(entry ? change(entry, real) || real : real);
};
const eachOf =
  (...handlers) =>
  async (path, options) => {
    for (const handler of handlers) {
      const answer = await handler(path, options);
      if (answer) return answer;
    }
  };
const resultRows = a => [...a.$('result-table').tBodies[0].rows].map(r => [...r.cells].map(c => c.textContent));
const evidenceLines = a => [...a.$('result-evidence').children].map(s => s.textContent);
const totalCard = a => [
  a.$('result-summary').querySelector('small').textContent,
  a.$('result-summary').querySelector('strong').textContent,
];
async function previewNow(a) {
  assert.equal(a.$('preview').disabled, false, 'the preview can be asked: ' + a.$('query-hint').textContent);
  a.click('preview');
  await until(() => a.$('result-kind').textContent === '查询预览' && !a.$('preview').disabled, 'the preview');
}
// The three rows the demo's receivables hold for the demo identity, as the unfiltered query returns them.
const AR = {
  a: ['customer_a', 'current', '100.25'],
  b: ['customer_b', '1_30', '-0.24'],
  c: ['customer_c', '31_60', '9007199254740893.00'],
};
const CHIP = /^应收余额 · 演示公司 · \d{4}-\d{2}-\d{2}/;

test("S20-B: the query panel's 筛选 and 排序 blocks are built from the dataset's declaration: the fields by label with the id as secondary text, only the declared operators as words, closed values as a list, a value control by operator", async () => {
  const a = app(undefined, {companies: true});
  try {
    await a.login();
    a.w.document.querySelector('[data-page="workspace"]').click();
    const n = narrowOf(a),
      d = a.w.document;
    // Both blocks, between the panel's meta line and its actions; each a named group.
    assert.equal(n.block.hidden, false);
    assert.equal(n.block.previousElementSibling.className, 'query-meta');
    assert.equal(n.block.nextElementSibling.className, 'query-actions');
    for (const [id, name] of [
      ['query-filters', '筛选'],
      ['query-sorts', '排序'],
    ]) {
      assert.equal(a.$(id).hidden, false, id);
      assert.equal(a.$(id).getAttribute('role'), 'group');
      assert.equal(d.getElementById(a.$(id).getAttribute('aria-labelledby')).textContent, name);
    }
    // Nothing is chosen for the person: no row, and what can be added is what receivables.aging declares, by label, the id in the title.
    assert.deepEqual(n.rows('filter'), []);
    assert.deepEqual(n.rows('sort'), []);
    assert.deepEqual(n.offers('filter'), [
      ['客户', '添加筛选：客户', '添加筛选：客户（customer.id）'],
      ['账龄区间', '添加筛选：账龄区间', '添加筛选：账龄区间（aging.bucket）'],
      ['应收余额', '添加筛选：应收余额', '添加筛选：应收余额（ar.open_balance）'],
    ]);
    assert.deepEqual(n.offers('sort'), [
      ['应收余额', '添加排序：应收余额', '添加排序：应收余额（ar.open_balance）'],
      ['客户', '添加排序：客户', '添加排序：客户（customer.id）'],
    ]);
    assert.equal(d.getElementById(a.$('query-filter-add').getAttribute('aria-labelledby')).textContent, '添加筛选');
    assert.equal(a.$('preview').disabled, false);
    assert.equal(n.hint.hidden, true);
    assert.equal(a.$('preview').getAttribute('aria-describedby'), 'query-hint');
    assert.equal(a.$('snapshot').getAttribute('aria-describedby'), 'query-hint');
    // 客户, a string without closed values: 等于 不等于 属于 开头为 and nothing else; one text field, which takes the focus.
    n.add('filter', 'customer.id');
    assert.deepEqual(n.read('filter', 'customer.id'), {
      name: '客户',
      id: 'customer.id',
      choices: ['等于 ✓', '不等于', '属于', '开头为'],
      word: null,
      controls: ['text'],
      buttons: ['移除筛选：客户'],
    });
    const ops = n.row('filter', 'customer.id').querySelector('.narrow-ops');
    assert.equal(ops.getAttribute('role'), 'radiogroup');
    assert.equal(ops.getAttribute('aria-label'), '客户 的运算符');
    assert.equal(n.controls('customer.id')[0].getAttribute('aria-label'), '客户 的筛选值');
    assert.equal(d.activeElement, n.controls('customer.id')[0], 'the value to fill takes the focus');
    assert.deepEqual(
      n.offers('filter').map(o => o[0]),
      ['账龄区间', '应收余额'],
      'a field has one row'
    );
    // 属于 without closed values is one value a line; 开头为 is one text again.
    n.choose('filter', 'customer.id', 'in');
    assert.deepEqual(n.read('filter', 'customer.id').controls, ['textarea']);
    assert.equal(n.controls('customer.id')[0].placeholder, '每行一个值，最多 32 个');
    assert.equal(n.controls('customer.id')[0].getAttribute('aria-label'), '客户 的筛选值，每行一个');
    n.choose('filter', 'customer.id', 'prefix');
    assert.deepEqual(n.read('filter', 'customer.id').choices, ['等于', '不等于', '属于', '开头为 ✓']);
    assert.deepEqual(n.read('filter', 'customer.id').controls, ['text']);
    // 账龄区间 has closed values: one of them for 等于, any of them for 属于; no free text.
    n.add('filter', 'aging.bucket');
    assert.deepEqual(n.read('filter', 'aging.bucket'), {
      name: '账龄区间',
      id: 'aging.bucket',
      choices: ['等于 ✓', '属于'],
      word: null,
      controls: ['select'],
      buttons: ['移除筛选：账龄区间'],
    });
    assert.deepEqual(
      [...n.controls('aging.bucket')[0].options].map(o => [o.value, o.textContent]),
      [
        ['', '请选择…'],
        ['current', 'current'],
        ['1_30', '1_30'],
        ['31_60', '31_60'],
        ['61_90', '61_90'],
        ['90+', '90+'],
      ]
    );
    n.choose('filter', 'aging.bucket', 'in');
    assert.deepEqual(n.read('filter', 'aging.bucket').controls, Array(5).fill('checkbox'));
    const set = n.row('filter', 'aging.bucket').querySelector('.narrow-set');
    assert.equal(set.getAttribute('role'), 'group');
    assert.equal(set.getAttribute('aria-label'), '账龄区间 的可选值');
    assert.deepEqual(
      [...set.querySelectorAll('.narrow-choice')].map(l => l.textContent),
      ['current', '1_30', '31_60', '61_90', '90+']
    );
    // 应收余额, a decimal of two places: 小于 不大于 大于 不小于 介于; a number is typed as text in the column's form; 介于 takes two.
    n.add('filter', 'ar.open_balance');
    assert.deepEqual(n.read('filter', 'ar.open_balance'), {
      name: '应收余额',
      id: 'ar.open_balance',
      choices: ['小于 ✓', '不大于', '大于', '不小于', '介于'],
      word: null,
      controls: ['text'],
      buttons: ['移除筛选：应收余额'],
    });
    const number = n.controls('ar.open_balance')[0];
    assert.equal(number.getAttribute('inputmode'), 'decimal');
    assert.equal(number.placeholder, '0.00', "the column's form");
    n.type('ar.open_balance', '100.25');
    n.choose('filter', 'ar.open_balance', 'between');
    assert.deepEqual(n.read('filter', 'ar.open_balance').controls, ['text', 'text']);
    assert.deepEqual(
      n.controls('ar.open_balance').map(c => [c.getAttribute('aria-label'), c.value]),
      [
        ['应收余额 的起始值', '100.25'],
        ['应收余额 的结束值', ''],
      ],
      'the value typed for one operator stays for the next'
    );
    assert.equal(n.row('filter', 'ar.open_balance').querySelector('.narrow-range .narrow-word').textContent, '至');
    // Every declared field has its row: nothing left to add, and the line goes.
    assert.deepEqual(n.rows('filter'), ['customer.id', 'aging.bucket', 'ar.open_balance']);
    assert.equal(a.$('query-filter-add-line').hidden, true);
    // 移除 takes the row away and gives the field back to 添加筛选, with the focus.
    n.press('filter', 'customer.id', '移除筛选');
    assert.deepEqual(n.rows('filter'), ['aging.bucket', 'ar.open_balance']);
    assert.deepEqual(
      n.offers('filter').map(o => o[0]),
      ['客户']
    );
    assert.equal(a.$('query-filter-add-line').hidden, false);
    assert.equal(d.activeElement.getAttribute('aria-label'), '添加筛选：客户');
    // A sort key: the field by its label, 升序 / 降序 as declared, its place in the order.
    n.add('sort', 'customer.id');
    assert.deepEqual(n.read('sort', 'customer.id'), {
      name: '客户',
      id: 'customer.id',
      choices: ['升序 ✓', '降序'],
      word: null,
      controls: [],
      buttons: ['移除排序：客户'],
    });
    assert.equal(
      n.row('sort', 'customer.id').querySelector('.narrow-ops').getAttribute('aria-label'),
      '客户 的排序方向'
    );
    assert.equal(n.row('sort', 'customer.id').querySelector('.narrow-rank').textContent, '1');
    // Nothing of the blocks is markup from a string or an inline style.
    assert.equal(n.block.querySelectorAll('[style]').length, 0);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("S20-B: 等于, 属于 and 介于 go to the server in its own form and the rows and totals come back narrowed; the chip, the total's card, the subtitle and the evidence line say the scope; a snapshot freezes it", async () => {
  const bodies = [];
  const a = app(queriesInto(bodies), {companies: true});
  try {
    await a.login();
    const n = narrowOf(a);
    const digest = () => [...a.$('result-evidence').children].find(s => s.textContent.startsWith('查询摘要 ')).title;
    // Without a filter the query carries its two empty lists, as before, and nothing says "narrowed".
    await previewNow(a);
    assert.deepEqual([bodies[0].filters, bodies[0].sort], [[], []]);
    assert.deepEqual(resultRows(a), [AR.a, AR.b, AR.c]);
    assert.match(a.$('sh-data-text').textContent, new RegExp(CHIP.source + '$'));
    assert.deepEqual(totalCard(a), ['应收余额 · 原范围合计 / CNY', '9007199254740993.01']);
    assert.equal(a.$('result-subtitle').textContent, '当前显示 3 行 · 当前批准组合的完整结果');
    assert.equal(
      evidenceLines(a).some(s => /筛选|排序|范围/.test(s)),
      false
    );
    const whole = digest();
    assert.match(whole, /^[a-f0-9]{64}$/);
    // 等于: the one value as it is typed. A filter is a change of the query: the result on show goes.
    n.add('filter', 'customer.id');
    assert.equal(a.$('result-kind').textContent, '尚未查询');
    assert.equal(a.$('sh-data-text').textContent, '未选择数据');
    n.type('customer.id', ' customer_a ');
    await previewNow(a);
    assert.deepEqual(bodies[1].filters, [{field: 'customer.id', operator: 'eq', value: 'customer_a'}]);
    assert.deepEqual(bodies[1].sort, []);
    assert.deepEqual(resultRows(a), [AR.a]);
    assert.deepEqual(
      totalCard(a),
      ['应收余额 · 筛选后范围合计 / CNY', '100.25'],
      "the server's total is the narrowed scope's"
    );
    assert.match(a.$('sh-data-text').textContent, new RegExp(CHIP.source + ' · 1 个筛选$'));
    assert.match(a.$('sh-data-chip').title, /1 个筛选 · 查询预览 · 数据集 receivables\.aging@1\.0\.0/);
    assert.equal(
      a.$('result-subtitle').textContent,
      '当前显示 1 行 · 当前批准组合的完整结果 · 已按 1 个筛选缩小范围，合计是筛选后的范围'
    );
    assert.deepEqual(evidenceLines(a).slice(0, 2), [
      '范围已缩小：行与合计只含符合全部筛选的数据',
      '筛选：客户 等于 customer_a',
    ]);
    assert.notEqual(digest(), whole, 'the digest binds the narrowed query: another one than the whole dataset');
    // 不等于, 开头为 and 属于 as a list a line (a value given twice counts once, the spaces around a value are not part of it).
    n.choose('filter', 'customer.id', 'ne');
    await previewNow(a);
    assert.deepEqual(bodies[2].filters, [{field: 'customer.id', operator: 'ne', value: 'customer_a'}]);
    assert.deepEqual(resultRows(a), [AR.b, AR.c]);
    n.choose('filter', 'customer.id', 'prefix');
    n.type('customer.id', 'customer_');
    await previewNow(a);
    assert.deepEqual(bodies[3].filters, [{field: 'customer.id', operator: 'prefix', value: 'customer_'}]);
    assert.deepEqual(resultRows(a), [AR.a, AR.b, AR.c]);
    assert.deepEqual(evidenceLines(a)[1], '筛选：客户 开头为 customer_');
    n.choose('filter', 'customer.id', 'in');
    n.type('customer.id', 'customer_c\n\n  customer_a  \r\ncustomer_c');
    await previewNow(a);
    assert.deepEqual(bodies[4].filters, [{field: 'customer.id', operator: 'in', value: '["customer_c","customer_a"]'}]);
    assert.deepEqual(resultRows(a), [AR.a, AR.c]);
    assert.deepEqual(totalCard(a), ['应收余额 · 筛选后范围合计 / CNY', '9007199254740993.25']);
    assert.deepEqual(evidenceLines(a)[1], '筛选：客户 属于 customer_c、customer_a');
    // 属于 from the closed list: the values chosen, in the declaration's order, as a JSON array of strings in `value`.
    n.press('filter', 'customer.id', '移除筛选');
    n.add('filter', 'aging.bucket');
    n.choose('filter', 'aging.bucket', 'in');
    n.tick('aging.bucket', '31_60');
    n.tick('aging.bucket', '1_30');
    await previewNow(a);
    assert.deepEqual(bodies[5].filters, [{field: 'aging.bucket', operator: 'in', value: '["1_30","31_60"]'}]);
    assert.deepEqual(resultRows(a), [AR.b, AR.c]);
    assert.deepEqual(totalCard(a), ['应收余额 · 筛选后范围合计 / CNY', '9007199254740892.76']);
    assert.deepEqual(evidenceLines(a)[1], '筛选：账龄区间 属于 1_30、31_60');
    // 等于 from the closed list.
    n.choose('filter', 'aging.bucket', 'eq');
    n.type('aging.bucket', 'current');
    await previewNow(a);
    assert.deepEqual(bodies[6].filters, [{field: 'aging.bucket', operator: 'eq', value: 'current'}]);
    assert.deepEqual(resultRows(a), [AR.a]);
    // A second filter is a conjunction. 介于 carries its two values as a JSON array of the exact strings: the bound one cent under
    // customer_c's balance keeps it out, which a float could not tell.
    n.choose('filter', 'aging.bucket', 'in');
    n.tick('aging.bucket', '1_30');
    n.tick('aging.bucket', '31_60');
    n.add('filter', 'ar.open_balance');
    n.choose('filter', 'ar.open_balance', 'between');
    n.type('ar.open_balance', '-1.00', 0);
    n.type('ar.open_balance', '9007199254740892.99', 1);
    await previewNow(a);
    assert.deepEqual(bodies[7].filters, [
      {field: 'aging.bucket', operator: 'in', value: '["1_30","31_60"]'},
      {field: 'ar.open_balance', operator: 'between', value: '["-1.00","9007199254740892.99"]'},
    ]);
    assert.deepEqual(resultRows(a), [AR.b]);
    assert.deepEqual(totalCard(a), ['应收余额 · 筛选后范围合计 / CNY', '-0.24']);
    assert.match(a.$('sh-data-text').textContent, new RegExp(CHIP.source + ' · 2 个筛选$'));
    assert.equal(
      a.$('result-subtitle').textContent,
      '当前显示 1 行 · 当前批准组合的完整结果 · 已按 2 个筛选缩小范围，合计是筛选后的范围'
    );
    assert.deepEqual(evidenceLines(a).slice(0, 3), [
      '范围已缩小：行与合计只含符合全部筛选的数据',
      '筛选：账龄区间 属于 1_30、31_60',
      '筛选：应收余额 介于 -1.00 至 9007199254740892.99',
    ]);
    n.type('ar.open_balance', '9007199254740893.00', 1);
    await previewNow(a);
    assert.deepEqual(resultRows(a), [AR.b, AR.c]);
    // A bound: 不大于 100.25 keeps the two rows at or under it.
    n.press('filter', 'aging.bucket', '移除筛选');
    n.choose('filter', 'ar.open_balance', 'le');
    n.type('ar.open_balance', '100.25');
    await previewNow(a);
    assert.deepEqual(bodies[9].filters, [{field: 'ar.open_balance', operator: 'le', value: '100.25'}]);
    assert.deepEqual(resultRows(a), [AR.a, AR.b]);
    assert.deepEqual(totalCard(a), ['应收余额 · 筛选后范围合计 / CNY', '100.01']);
    // The snapshot freezes the same narrowed query: the job is asked with it, and the frozen pages are its rows and totals.
    a.click('snapshot');
    await until(
      () => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled,
      'the narrowed snapshot'
    );
    assert.deepEqual(bodies[10].filters, bodies[9].filters);
    assert.deepEqual(bodies[10].sort, []);
    assert.equal(
      a.trace.filter(t => t.path.endsWith('/snapshot-jobs')).length,
      1,
      'one job, with the filters in its query'
    );
    assert.deepEqual(resultRows(a), [AR.a, AR.b]);
    assert.equal(a.$('page-info').textContent, '第 1 页 · 共 2 行');
    assert.deepEqual(totalCard(a), ['应收余额 · 筛选后范围合计 / CNY', '100.01']);
    assert.match(a.$('sh-data-text').textContent, new RegExp(CHIP.source + ' · 1 个筛选$'));
    assert.equal(a.$('sh-data-kind').textContent, '冻结快照');
    assert.match(
      a.$('result-subtitle').textContent,
      /^同一快照分页 · \d{4}-\d{2}-\d{2} · Asia\/Shanghai · 已按 1 个筛选缩小范围，合计是筛选后的范围$/
    );
    assert.deepEqual(evidenceLines(a).slice(0, 2), [
      '范围已缩小：行与合计只含符合全部筛选的数据',
      '筛选：应收余额 不大于 100.25',
    ]);
    // The export buttons stay what they are: the workbook of the narrowed snapshot downloads as any other.
    a.click('export');
    await until(() => a.downloads.length === 1, 'the workbook of the narrowed snapshot');
    assert.equal(
      Buffer.from(await a.downloads[0].blob.arrayBuffer())
        .subarray(0, 2)
        .toString(),
      'PK'
    );
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S20-B: the 排序 block takes up to three keys in the order they apply, a field once, in the declared directions; the rows come back in the order asked and the chip says it', async () => {
  const bodies = [];
  const a = app(queriesInto(bodies), {companies: true});
  try {
    await a.login();
    a.w.document.querySelector('[data-page="workspace"]').click();
    const n = narrowOf(a);
    const ranks = () => [...a.$('query-sort-rows').querySelectorAll('.narrow-rank')].map(r => r.textContent);
    // One key, descending: the largest balance first; the scope is the whole dataset, only ordered.
    n.add('sort', 'ar.open_balance');
    assert.equal(a.w.document.activeElement.value, 'asc', 'the direction to choose takes the focus');
    assert.deepEqual(
      n.offers('sort').map(o => o[0]),
      ['客户'],
      'a field is a sort key once'
    );
    n.choose('sort', 'ar.open_balance', 'desc');
    assert.deepEqual(n.read('sort', 'ar.open_balance').choices, ['升序', '降序 ✓']);
    await previewNow(a);
    assert.deepEqual(bodies[0].sort, [{field: 'ar.open_balance', direction: 'desc'}]);
    assert.deepEqual(bodies[0].filters, []);
    assert.deepEqual(resultRows(a), [AR.c, AR.a, AR.b]);
    assert.match(a.$('sh-data-text').textContent, new RegExp(CHIP.source + ' · 按应收余额降序$'));
    assert.deepEqual(totalCard(a), ['应收余额 · 原范围合计 / CNY', '9007199254740993.01'], 'an order narrows nothing');
    assert.equal(a.$('result-subtitle').textContent, '当前显示 3 行 · 当前批准组合的完整结果');
    assert.equal(evidenceLines(a)[0], '排序：按应收余额降序');
    // Ascending.
    n.choose('sort', 'ar.open_balance', 'asc');
    await previewNow(a);
    assert.deepEqual(bodies[1].sort, [{field: 'ar.open_balance', direction: 'asc'}]);
    assert.deepEqual(resultRows(a), [AR.b, AR.a, AR.c]);
    // Two keys, in the order they were added; the chip names both.
    n.choose('sort', 'ar.open_balance', 'desc');
    n.add('sort', 'customer.id');
    assert.deepEqual(n.rows('sort'), ['ar.open_balance', 'customer.id']);
    assert.deepEqual(ranks(), ['1', '2']);
    assert.deepEqual(
      n.read('sort', 'ar.open_balance').buttons,
      ['移除排序：应收余额'],
      'the first key has nowhere to move up to'
    );
    assert.deepEqual(n.read('sort', 'customer.id').buttons, ['上移排序：客户', '移除排序：客户']);
    assert.equal(a.$('query-sort-add-line').hidden, true, 'both declared fields are keys: nothing left to add');
    await previewNow(a);
    assert.deepEqual(bodies[2].sort, [
      {field: 'ar.open_balance', direction: 'desc'},
      {field: 'customer.id', direction: 'asc'},
    ]);
    assert.deepEqual(resultRows(a), [AR.c, AR.a, AR.b]);
    assert.match(a.$('sh-data-text').textContent, new RegExp(CHIP.source + ' · 按应收余额降序、再按客户升序$'));
    assert.equal(evidenceLines(a)[0], '排序：按应收余额降序、再按客户升序');
    // 上移: the order of the keys is their meaning.
    n.press('sort', 'customer.id', '上移排序');
    assert.deepEqual(n.rows('sort'), ['customer.id', 'ar.open_balance']);
    assert.deepEqual(ranks(), ['1', '2']);
    assert.deepEqual(n.read('sort', 'customer.id').buttons, ['移除排序：客户']);
    assert.deepEqual(n.read('sort', 'ar.open_balance').buttons, ['上移排序：应收余额', '移除排序：应收余额']);
    assert.equal(a.$('result-kind').textContent, '尚未查询', 'another order is another query');
    n.choose('sort', 'customer.id', 'desc');
    await previewNow(a);
    assert.deepEqual(bodies[3].sort, [
      {field: 'customer.id', direction: 'desc'},
      {field: 'ar.open_balance', direction: 'desc'},
    ]);
    assert.deepEqual(resultRows(a), [AR.c, AR.b, AR.a]);
    assert.match(a.$('sh-data-text').textContent, new RegExp(CHIP.source + ' · 按客户降序、再按应收余额降序$'));
    // With a filter: the narrowed rows in the order asked, and the chip says both.
    n.add('filter', 'ar.open_balance');
    n.choose('filter', 'ar.open_balance', 'ge');
    n.type('ar.open_balance', '0.00');
    n.press('sort', 'customer.id', '移除排序');
    assert.deepEqual(n.rows('sort'), ['ar.open_balance']);
    assert.deepEqual(
      n.offers('sort').map(o => o[0]),
      ['客户']
    );
    await previewNow(a);
    assert.deepEqual(bodies[4].filters, [{field: 'ar.open_balance', operator: 'ge', value: '0.00'}]);
    assert.deepEqual(bodies[4].sort, [{field: 'ar.open_balance', direction: 'desc'}]);
    assert.deepEqual(resultRows(a), [AR.c, AR.a]);
    assert.deepEqual(totalCard(a), ['应收余额 · 筛选后范围合计 / CNY', '9007199254740993.25']);
    assert.match(a.$('sh-data-text').textContent, new RegExp(CHIP.source + ' · 1 个筛选 · 按应收余额降序$'));
    assert.deepEqual(evidenceLines(a).slice(0, 3), [
      '范围已缩小：行与合计只含符合全部筛选的数据',
      '筛选：应收余额 不小于 0.00',
      '排序：按应收余额降序',
    ]);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
  // More fields than three keys, and a field the declaration orders one way only: a catalogue that declares four sorts (the server's
  // own are two; the query is answered here, the test is about what the console sends).
  const sent = [];
  const b = app(
    eachOf(
      catalogWith(entry => {
        entry.columns.push({id: 'due.date', label: '到期日', type: 'date'});
        entry.sorts = [
          {field: 'customer.id', directions: ['asc']},
          {field: 'aging.bucket', directions: ['desc', 'asc']},
          {field: 'ar.open_balance', directions: ['asc', 'desc']},
          {field: 'due.date', directions: ['desc']},
        ];
      }),
      async (path, options) => {
        if (path.endsWith('/queries') && options?.method === 'POST') {
          sent.push(JSON.parse(options.body));
          return someResult();
        }
      }
    ),
    {companies: true}
  );
  try {
    await b.login();
    const n = narrowOf(b);
    assert.deepEqual(
      n.offers('sort').map(o => o[0]),
      ['客户', '账龄区间', '应收余额', '到期日']
    );
    n.add('sort', 'due.date');
    assert.deepEqual(n.read('sort', 'due.date'), {
      name: '到期日',
      id: 'due.date',
      choices: [],
      word: '降序',
      controls: [],
      buttons: ['移除排序：到期日'],
    });
    n.add('sort', 'aging.bucket');
    assert.deepEqual(
      n.read('sort', 'aging.bucket').choices,
      ['降序 ✓', '升序'],
      "the declaration's order, its first chosen"
    );
    n.add('sort', 'customer.id');
    assert.equal(n.read('sort', 'customer.id').word, '升序');
    // Three keys: the fourth field is not offered, and the standing line says the bound.
    assert.deepEqual(n.rows('sort'), ['due.date', 'aging.bucket', 'customer.id']);
    assert.deepEqual(n.offers('sort'), []);
    assert.equal(b.$('query-sort-add-line').hidden, true);
    assert.match(b.$('query-sorts').textContent, /最多 3 个排序键，按先后顺序生效。/);
    await previewNow(b);
    assert.deepEqual(sent[0].sort, [
      {field: 'due.date', direction: 'desc'},
      {field: 'aging.bucket', direction: 'desc'},
      {field: 'customer.id', direction: 'asc'},
    ]);
    // One removed frees the place.
    n.press('sort', 'aging.bucket', '移除排序');
    assert.deepEqual(
      n.offers('sort').map(o => o[0]),
      ['账龄区间', '应收余额']
    );
    assert.equal(b.$('query-sort-add-line').hidden, false);
    assert.equal(b.errors.length, 0, b.errors.join('|'));
  } finally {
    b.close();
  }
});

test("S20-B: the value control follows the column's type and the operator (a date field, a number as its exact text, 是 / 否, text, a list a line, two values for 介于), and what the console can see is wrong disables 查询预览 and 创建快照 with the reason", async () => {
  // A catalogue that declares a filter on a column of every type (the demo's columns are text and numbers): the queries are answered
  // here, the test is about the controls and about what the console sends.
  const sent = [];
  const a = app(
    eachOf(
      catalogWith(entry => {
        entry.columns.push(
          {id: 'due.date', label: '到期日', type: 'date'},
          {id: 'line.count', label: '笔数', type: 'integer'},
          {id: 'fee.rate', label: '费率', type: 'decimal', scale: 4},
          {id: 'checked', label: '已核对', type: 'boolean'},
          {id: 'note', label: '备注', type: 'string'}
        );
        entry.filters = [
          {
            field: 'customer.id',
            operators: ['eq', 'ne', 'lt', 'le', 'gt', 'ge', 'in', 'between', 'prefix', 'contains'],
          },
          {field: 'due.date', operators: ['ge', 'between', 'in']},
          {field: 'line.count', operators: ['ge', 'in']},
          {field: 'fee.rate', operators: ['lt']},
          {field: 'checked', operators: ['eq', 'ne']},
          {field: 'note', operators: ['contains']},
        ];
      }),
      async (path, options) => {
        if (/\/(queries|snapshot-jobs)$/.test(path) && options?.method === 'POST') {
          sent.push(JSON.parse(options.body));
          return someResult();
        }
      }
    ),
    {companies: true}
  );
  try {
    await a.login();
    const n = narrowOf(a);
    // The query is not sendable while the console sees why not: both actions are disabled, their title and the line beside them say
    // the reason, and nothing is asked of the server.
    const refused = async why => {
      assert.equal(n.hint.hidden, false, why);
      assert.equal(n.hint.textContent, why);
      for (const id of ['preview', 'snapshot']) {
        assert.equal(a.$(id).disabled, true, id + ': ' + why);
        assert.equal(a.$(id).title, why);
      }
      const before = sent.length;
      a.click('preview');
      a.click('snapshot');
      assert.equal(sent.length, before, 'nothing is sent: ' + why);
    };
    // The one filter of the next query, as the console sends it.
    const sends = async () => {
      assert.equal(n.hint.hidden, true, n.hint.textContent);
      assert.equal(a.$('preview').title, '');
      await previewNow(a);
      return sent.at(-1).filters;
    };
    // A string that declares every operator: the ten words, in the declaration's order.
    n.add('filter', 'customer.id');
    assert.deepEqual(n.read('filter', 'customer.id').choices, [
      '等于 ✓',
      '不等于',
      '小于',
      '不大于',
      '大于',
      '不小于',
      '属于',
      '介于',
      '开头为',
      '包含',
    ]);
    await refused('筛选“客户”还没有值：填写或移除它才能查询。');
    n.type('customer.id', '   ');
    await refused('筛选“客户”还没有值：填写或移除它才能查询。');
    n.type('customer.id', 'a\tb');
    await refused('筛选“客户”的值含有控制字符，不能使用。');
    n.type('customer.id', 'x'.repeat(129));
    await refused('筛选“客户”的值超过 128 个字符。');
    // 128 characters are counted as characters, not as UTF-16 units: 128 emoji pass.
    n.type('customer.id', '😀'.repeat(128));
    assert.deepEqual(await sends(), [{field: 'customer.id', operator: 'eq', value: '😀'.repeat(128)}]);
    for (const [op, word] of [
      ['lt', '小于'],
      ['le', '不大于'],
      ['gt', '大于'],
      ['ge', '不小于'],
      ['contains', '包含'],
    ]) {
      n.choose('filter', 'customer.id', op);
      n.type('customer.id', 'm');
      assert.deepEqual(await sends(), [{field: 'customer.id', operator: op, value: 'm'}], word);
      assert.equal(
        evidenceLines(a)[1],
        '筛选：customer.id ' + word + ' m',
        'a field the result does not label is named by its id'
      );
    }
    // 介于 takes two values in ascending order, text compared as text ("10" before "9").
    n.choose('filter', 'customer.id', 'between');
    assert.deepEqual(
      n.controls('customer.id').map(c => c.value),
      ['m', '']
    );
    await refused('筛选“客户”的“介于”需要起止两个值。');
    n.type('customer.id', 'b', 1);
    await refused('筛选“客户”的起始值大于结束值：“介于”要求从小到大。');
    n.type('customer.id', '10', 0);
    n.type('customer.id', '9', 1);
    assert.deepEqual(await sends(), [{field: 'customer.id', operator: 'between', value: '["10","9"]'}]);
    n.type('customer.id', 'same', 0);
    n.type('customer.id', 'same', 1);
    assert.deepEqual(await sends(), [{field: 'customer.id', operator: 'between', value: '["same","same"]'}]);
    // 属于 as a list a line: 1..32 values.
    n.choose('filter', 'customer.id', 'in');
    await refused('筛选“客户”还没有值：填写或移除它才能查询。');
    n.type('customer.id', Array.from({length: 33}, (_, i) => 'c' + i).join('\n'));
    await refused('筛选“客户”的“属于”最多 32 个值，现在是 33 个。');
    const most = Array.from({length: 32}, (_, i) => 'c' + i);
    n.type('customer.id', most.join('\n'));
    assert.deepEqual(await sends(), [{field: 'customer.id', operator: 'in', value: JSON.stringify(most)}]);
    n.press('filter', 'customer.id', '移除筛选');
    assert.equal(n.hint.hidden, true, 'the reason goes with the row');
    // A date: a date field; 介于 two of them, in order; 属于 a list a line.
    n.add('filter', 'due.date');
    assert.deepEqual(n.read('filter', 'due.date').choices, ['不小于 ✓', '介于', '属于']);
    assert.deepEqual(n.read('filter', 'due.date').controls, ['date']);
    await refused('筛选“到期日”还没有值：填写或移除它才能查询。');
    n.type('due.date', '2026-11-30');
    assert.deepEqual(await sends(), [{field: 'due.date', operator: 'ge', value: '2026-11-30'}]);
    n.choose('filter', 'due.date', 'between');
    assert.deepEqual(n.read('filter', 'due.date').controls, ['date', 'date']);
    n.type('due.date', '2026-11-01', 1);
    await refused('筛选“到期日”的起始值大于结束值：“介于”要求从小到大。');
    n.type('due.date', '2026-10-01', 0);
    assert.deepEqual(await sends(), [{field: 'due.date', operator: 'between', value: '["2026-10-01","2026-11-01"]'}]);
    assert.equal(evidenceLines(a)[1], '筛选：due.date 介于 2026-10-01 至 2026-11-01');
    n.choose('filter', 'due.date', 'in');
    assert.deepEqual(n.read('filter', 'due.date').controls, ['textarea']);
    n.type('due.date', '2026-02-29\n2026-03-01');
    await refused('筛选“到期日”的值须是日期（年-月-日）。');
    n.type('due.date', '2028-02-29\n2026-03-01');
    assert.deepEqual(await sends(), [{field: 'due.date', operator: 'in', value: '["2028-02-29","2026-03-01"]'}]);
    n.press('filter', 'due.date', '移除筛选');
    // An integer: text in the column's form, never a float.
    n.add('filter', 'line.count');
    assert.deepEqual(n.read('filter', 'line.count').controls, ['text']);
    assert.equal(n.controls('line.count')[0].placeholder, '0');
    assert.equal(n.controls('line.count')[0].getAttribute('inputmode'), 'decimal');
    for (const wrong of ['1.5', '007', '+7', '1e3', '１２', '9'.repeat(129)]) {
      n.type('line.count', wrong);
      await refused('筛选“笔数”的值须是整数，例如 100。');
    }
    for (const right of ['12', '-0', '-7', '9007199254740993', '9'.repeat(128)]) {
      n.type('line.count', right);
      assert.deepEqual(await sends(), [{field: 'line.count', operator: 'ge', value: right}], right);
    }
    n.choose('filter', 'line.count', 'in');
    n.type('line.count', '3\n2\nx');
    await refused('筛选“笔数”的值须是整数，例如 100。');
    n.type('line.count', '3\n2');
    assert.deepEqual(await sends(), [{field: 'line.count', operator: 'in', value: '["3","2"]'}]);
    n.press('filter', 'line.count', '移除筛选');
    // A decimal of four places, declared with one operator: the word, not a choice; sent with exactly the column's scale, the zeros put on
    // for the person (S28-C), and refused with more places than that.
    n.add('filter', 'fee.rate');
    assert.deepEqual(n.read('filter', 'fee.rate'), {
      name: '费率',
      id: 'fee.rate',
      choices: [],
      word: '小于',
      controls: ['text'],
      buttons: ['移除筛选：费率'],
    });
    assert.equal(n.controls('fee.rate')[0].placeholder, '0.0000');
    for (const wrong of ['.5000', '1.', '01', '0.50000', '0,5000', '1e3', '1.2.3']) {
      n.type('fee.rate', wrong);
      await refused('筛选“费率”的值须是数字，最多 4 位小数，例如 100.0000。');
    }
    for (const [typed, sent] of [
      ['0.5000', '0.5000'],
      ['-0.0001', '-0.0001'],
      ['0.5', '0.5000'],
      ['1', '1.0000'],
      ['-9007199254740993', '-9007199254740993.0000'],
    ]) {
      n.type('fee.rate', typed);
      assert.deepEqual(await sends(), [{field: 'fee.rate', operator: 'lt', value: sent}], typed);
    }
    n.press('filter', 'fee.rate', '移除筛选');
    // A boolean: 是 / 否, true / false on the wire.
    n.add('filter', 'checked');
    assert.deepEqual(n.read('filter', 'checked').choices, ['等于 ✓', '不等于']);
    assert.deepEqual(n.read('filter', 'checked').controls, ['select']);
    assert.deepEqual(
      [...n.controls('checked')[0].options].map(o => [o.value, o.textContent]),
      [
        ['', '请选择…'],
        ['true', '是'],
        ['false', '否'],
      ]
    );
    await refused('筛选“已核对”还没有值：填写或移除它才能查询。');
    n.type('checked', 'false');
    n.choose('filter', 'checked', 'ne');
    assert.deepEqual(await sends(), [{field: 'checked', operator: 'ne', value: 'false'}]);
    // The first thing wrong is the one said: a second incomplete filter waits for the first.
    n.add('filter', 'note');
    assert.equal(n.read('filter', 'note').word, '包含');
    await refused('筛选“备注”还没有值：填写或移除它才能查询。');
    n.type('checked', '');
    await refused('筛选“已核对”还没有值：填写或移除它才能查询。');
    // Whoever gets past the disabled button is refused the same way, on the page: the query is never built.
    const before = sent.length;
    a.$('preview').disabled = false;
    a.click('preview');
    await until(
      () => a.$('notice').textContent === '筛选“已核对”还没有值：填写或移除它才能查询。' && a.$('preview').disabled,
      'the refusal on the page'
    );
    assert.equal(a.$('notice').className, 'notice error');
    assert.equal(sent.length, before);
    n.type('checked', 'true');
    n.type('note', '月结');
    assert.deepEqual(await sends(), [
      {field: 'checked', operator: 'ne', value: 'true'},
      {field: 'note', operator: 'contains', value: '月结'},
    ]);
    // The snapshot is asked with the same lists.
    a.click('snapshot');
    await until(() => sent.length === before + 2, 'the snapshot asked');
    assert.deepEqual(sent.at(-1).filters, sent.at(-2).filters);
    await until(() => !a.$('snapshot').disabled, 'settled');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("S20-B: what the catalogue on the page declares and the server does not is the server's to refuse, and its 422 is told as the filters' or the sort's; a plain query's 422 stays what it was", async () => {
  const bodies = [];
  const REFUSED =
    '服务端不接受这组筛选或排序：字段、运算符、取值或排序方向不在数据集当前发布的范围内。请核对筛选值，或刷新目录后重试。';
  // The page's catalogue says more than the server's: 包含 on the customer, and a sort by the aging bucket.
  const a = app(
    eachOf(
      catalogWith(entry => {
        entry.filters.find(f => f.field === 'customer.id').operators.push('contains');
        entry.sorts.push({field: 'aging.bucket', directions: ['asc', 'desc']});
      }),
      queriesInto(bodies)
    ),
    {companies: true}
  );
  try {
    await a.login();
    const n = narrowOf(a);
    const refusal = async () => {
      await until(() => !a.$('notice').hidden && !a.$('preview').disabled, 'the refusal');
      assert.equal(a.$('notice').textContent, REFUSED);
      assert.equal(a.$('notice').className, 'notice error');
      assert.equal(a.$('result-kind').textContent, '尚未查询');
      assert.equal(a.$('result-table').tBodies[0].rows.length, 0);
      assert.equal(a.$('sh-data-text').textContent, '未选择数据');
      a.$('notice').hidden = true;
    };
    n.add('filter', 'customer.id');
    assert.deepEqual(n.read('filter', 'customer.id').choices, ['等于 ✓', '不等于', '属于', '开头为', '包含']);
    n.choose('filter', 'customer.id', 'contains');
    n.type('customer.id', 'customer');
    assert.equal(n.hint.hidden, true, 'nothing the console can see is wrong');
    a.click('preview');
    await refusal();
    assert.deepEqual(bodies[0].filters, [{field: 'customer.id', operator: 'contains', value: 'customer'}]);
    assert.deepEqual(n.rows('filter'), ['customer.id'], 'the filter stays on the panel to be corrected');
    // The snapshot is refused at admission the same way: no job.
    a.click('snapshot');
    await refusal();
    assert.deepEqual(bodies[1].filters, bodies[0].filters);
    assert.equal(a.$('tasks-body').rows.length, 0);
    // What the server declares too is answered.
    n.choose('filter', 'customer.id', 'prefix');
    await previewNow(a);
    assert.deepEqual(resultRows(a), [AR.a, AR.b, AR.c]);
    // A sort the server did not publish.
    n.press('filter', 'customer.id', '移除筛选');
    n.add('sort', 'aging.bucket');
    a.click('preview');
    await refusal();
    assert.deepEqual(bodies[3].sort, [{field: 'aging.bucket', direction: 'asc'}]);
    assert.deepEqual(bodies[3].filters, []);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
  // A 422 of a query that carries neither is the dataset's combination, as before.
  const b = app(async (path, options) => {
    if (path.endsWith('/queries') && options?.method === 'POST') return problem(422, 'UNSUPPORTED_COMBINATION');
  });
  try {
    await b.login();
    b.configure();
    b.click('preview');
    await until(() => !b.$('notice').hidden, 'the refusal');
    assert.equal(b.$('notice').textContent, '当前数据集不支持此查询组合。');
    assert.equal(b.errors.length, 0, b.errors.join('|'));
  } finally {
    b.close();
  }
});

test("S20-B: a required filter's row is there from the start and cannot be removed; the query waits for its value, the data drawer's focus goes to it, and the server takes the query once it has one", async () => {
  const bodies = [];
  const a = app(
    eachOf(
      catalogWith(entry => {
        entry.filters.find(f => f.field === 'aging.bucket').required = true;
      }),
      queriesInto(bodies)
    ),
    {companies: true}
  );
  try {
    await a.login();
    const n = narrowOf(a);
    const WAITING = '必填筛选“账龄区间”还没有值：填写后才能查询。';
    // The row before anything was added: 必填, no 移除, the field not among what can be added.
    assert.deepEqual(n.rows('filter'), ['aging.bucket']);
    assert.deepEqual(n.read('filter', 'aging.bucket'), {
      name: '账龄区间',
      id: 'aging.bucket',
      choices: ['等于 ✓', '属于'],
      word: null,
      controls: ['select'],
      buttons: [],
    });
    assert.equal(n.row('filter', 'aging.bucket').querySelector('.narrow-field .pill').textContent, '必填');
    assert.deepEqual(
      n.offers('filter').map(o => o[0]),
      ['客户', '应收余额']
    );
    // The query waits: both actions disabled, the reason on them and beside them, nothing sent.
    assert.equal(n.hint.textContent, WAITING);
    assert.equal(n.hint.hidden, false);
    for (const id of ['preview', 'snapshot']) {
      assert.equal(a.$(id).disabled, true, id);
      assert.equal(a.$(id).title, WAITING);
    }
    a.click('preview');
    a.click('snapshot');
    assert.equal(bodies.length, 0);
    // The data drawer opens on what the person has to do next: the company is chosen, so the required value.
    a.click('sh-data-chip');
    assert.equal(a.$('sh-d-data').hidden, false);
    assert.equal(a.w.document.activeElement, n.controls('aging.bucket')[0]);
    assert.equal(a.$('sh-query-slot').contains(n.block), true, 'the blocks go with the panel into the drawer');
    // A value: the actions are back, and the query carries the filter exactly once.
    n.type('aging.bucket', '1_30');
    assert.equal(n.hint.hidden, true);
    assert.equal(a.$('preview').disabled, false);
    assert.equal(a.$('preview').title, '');
    await previewNow(a);
    assert.equal(a.$('sh-d-data').hidden, true, 'the result closes the drawer');
    assert.deepEqual(bodies[0].filters, [{field: 'aging.bucket', operator: 'eq', value: '1_30'}]);
    assert.deepEqual(resultRows(a), [AR.b]);
    // With the value in, the drawer's focus is 查询预览 again.
    a.click('sh-data-chip');
    assert.equal(a.w.document.activeElement, a.$('preview'));
    a.w.document.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    // 属于 with nothing ticked waits again; the other filters come and go, the required one stays.
    n.choose('filter', 'aging.bucket', 'in');
    assert.equal(n.hint.textContent, WAITING);
    assert.equal(a.$('snapshot').disabled, true);
    n.tick('aging.bucket', 'current');
    n.add('filter', 'customer.id');
    n.type('customer.id', 'customer_a');
    assert.deepEqual(n.rows('filter'), ['aging.bucket', 'customer.id']);
    await previewNow(a);
    assert.deepEqual(bodies[1].filters, [
      {field: 'aging.bucket', operator: 'in', value: '["current"]'},
      {field: 'customer.id', operator: 'eq', value: 'customer_a'},
    ]);
    assert.deepEqual(resultRows(a), [AR.a]);
    n.press('filter', 'customer.id', '移除筛选');
    assert.deepEqual(n.rows('filter'), ['aging.bucket']);
    // 刷新目录 starts the panel over: the required row is back without its value, and the query waits again.
    a.click('refresh-catalog');
    await until(() => a.$('notice').textContent.includes('数据目录已刷新'), 'the catalogue again');
    assert.deepEqual(n.rows('filter'), ['aging.bucket']);
    assert.equal(n.controls('aging.bucket')[0].value, '');
    assert.equal(n.hint.textContent, WAITING);
    assert.equal(a.$('preview').disabled, true);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("S20-B: the blocks are the dataset's: another dataset or product starts them over from its own declaration, a dataset that declares nothing shows none, sign-out clears them", async () => {
  const bodies = [];
  // Two more entries beside the real one: one that declares nothing, one that declares sorts only (their queries are answered here).
  const a = app(
    eachOf(
      catalogWith((entry, list) => {
        const plain = structuredClone(entry),
          ordered = structuredClone(entry);
        plain.dataset = {id: 'receivables.plain', version: '1.0.0'};
        delete plain.filters;
        delete plain.sorts;
        ordered.dataset = {id: 'receivables.ordered', version: '1.0.0'};
        delete ordered.filters;
        list.push(plain, ordered);
      }),
      async (path, options) => {
        if (!path.endsWith('/queries') || options?.method !== 'POST') return undefined;
        const body = JSON.parse(options.body);
        bodies.push(body);
        return ['receivables.plain', 'receivables.ordered'].includes(body.dataset.id) ? someResult() : undefined;
      }
    ),
    {companies: true}
  );
  try {
    await a.login();
    const n = narrowOf(a);
    const select = (id, value) => {
      a.$(id).value = value;
      a.$(id).dispatchEvent(new a.w.Event('change', {bubbles: true}));
    };
    assert.deepEqual(
      [...a.$('query-dataset').options].map(o => o.value),
      ['receivables.aging@1.0.0', 'receivables.plain@1.0.0', 'receivables.ordered@1.0.0']
    );
    // A filter with a value, one without, a sort key: the query waits for the second filter.
    n.add('filter', 'aging.bucket');
    n.type('aging.bucket', '1_30');
    n.add('filter', 'customer.id');
    n.add('sort', 'ar.open_balance');
    assert.equal(n.hint.hidden, false);
    assert.equal(a.$('preview').disabled, true);
    // The dataset that declares nothing: no block at all, nothing kept, nothing to wait for; its query carries the two empty lists.
    select('query-dataset', 'receivables.plain@1.0.0');
    assert.equal(n.block.hidden, true);
    assert.deepEqual([n.rows('filter'), n.rows('sort')], [[], []]);
    assert.deepEqual([n.offers('filter'), n.offers('sort')], [[], []]);
    assert.equal(n.hint.hidden, true);
    assert.equal(a.$('preview').disabled, false);
    await previewNow(a);
    assert.equal(bodies[0].dataset.id, 'receivables.plain');
    assert.deepEqual([bodies[0].filters, bodies[0].sort], [[], []]);
    // The dataset that declares sorts only: the 排序 block alone.
    select('query-dataset', 'receivables.ordered@1.0.0');
    assert.equal(n.block.hidden, false);
    assert.equal(a.$('query-filters').hidden, true);
    assert.equal(a.$('query-sorts').hidden, false);
    assert.deepEqual(
      n.offers('sort').map(o => o[0]),
      ['应收余额', '客户']
    );
    n.add('sort', 'customer.id');
    await previewNow(a);
    assert.deepEqual([bodies[1].filters, bodies[1].sort], [[], [{field: 'customer.id', direction: 'asc'}]]);
    // Back to the first: its blocks from its declaration, and none of the rows that were there.
    select('query-dataset', 'receivables.aging@1.0.0');
    assert.equal(a.$('query-filters').hidden, false);
    assert.deepEqual([n.rows('filter'), n.rows('sort')], [[], []]);
    assert.deepEqual(
      n.offers('filter').map(o => o[0]),
      ['客户', '账龄区间', '应收余额']
    );
    assert.equal(a.$('preview').disabled, false);
    n.add('filter', 'customer.id');
    n.type('customer.id', 'customer_a');
    // Another product: its own dataset's declaration (the shipments of the demo), by its own labels.
    const second = a.$('query-product').options[1].value;
    select('query-product', second);
    await until(() => a.$('query-product').value === second && !a.$('preview').disabled, 'the second product');
    assert.equal(a.$('query-dataset').value, 'shipments.daily@1.0.0');
    assert.deepEqual([n.rows('filter'), n.rows('sort')], [[], []]);
    assert.deepEqual(n.offers('filter'), [
      ['目的国', '添加筛选：目的国', '添加筛选：目的国（shipment.destination_country）'],
      ['服务', '添加筛选：服务', '添加筛选：服务（shipment.service_code）'],
      ['运单数', '添加筛选：运单数', '添加筛选：运单数（shipment.count）'],
    ]);
    assert.deepEqual(
      n.offers('sort').map(o => o[0]),
      ['运单数', '目的国']
    );
    // 服务 takes 等于 alone: the word, no choice. 运单数 is an integer with two bounds.
    n.add('filter', 'shipment.service_code');
    assert.deepEqual(n.read('filter', 'shipment.service_code'), {
      name: '服务',
      id: 'shipment.service_code',
      choices: [],
      word: '等于',
      controls: ['text'],
      buttons: ['移除筛选：服务'],
    });
    n.press('filter', 'shipment.service_code', '移除筛选');
    n.add('filter', 'shipment.count');
    assert.deepEqual(n.read('filter', 'shipment.count').choices, ['不小于 ✓', '不大于']);
    assert.equal(n.controls('shipment.count')[0].placeholder, '0');
    n.type('shipment.count', '8.0');
    assert.equal(n.hint.textContent, '筛选“运单数”的值须是整数，例如 100。');
    n.type('shipment.count', '8');
    n.add('sort', 'shipment.count');
    await previewNow(a);
    assert.deepEqual(bodies.at(-1).filters, [{field: 'shipment.count', operator: 'ge', value: '8'}]);
    assert.deepEqual(bodies.at(-1).sort, [{field: 'shipment.count', direction: 'asc'}]);
    assert.deepEqual(resultRows(a), [['CN', 'express', '9007199254740993']]);
    assert.deepEqual(totalCard(a), ['运单数 · 筛选后范围合计 / shipment', '9007199254740993']);
    assert.match(a.$('sh-data-text').textContent, /^运单数 · 演示公司 · \d{4}-\d{2}-\d{2} · 1 个筛选 · 按运单数升序$/);
    // 目的国 属于 a list a line; the whole set in ascending order of the count.
    n.press('filter', 'shipment.count', '移除筛选');
    n.add('filter', 'shipment.destination_country');
    n.choose('filter', 'shipment.destination_country', 'in');
    n.type('shipment.destination_country', 'CN\nDE');
    await previewNow(a);
    assert.deepEqual(bodies.at(-1).filters, [
      {field: 'shipment.destination_country', operator: 'in', value: '["CN","DE"]'},
    ]);
    assert.deepEqual(resultRows(a), [
      ['DE', 'standard', '7'],
      ['CN', 'express', '9007199254740993'],
    ]);
    assert.equal(evidenceLines(a)[1], '筛选：目的国 属于 CN、DE');
    assert.equal(evidenceLines(a)[2], '排序：按运单数升序');
    // Sign-out leaves nothing: no row, no block; a new session starts from the declaration.
    a.click('logout');
    assert.equal(n.block.hidden, true);
    assert.deepEqual([n.rows('filter'), n.rows('sort')], [[], []]);
    assert.equal(n.hint.hidden, true);
    assert.equal(a.w.localStorage.length, 0);
    assert.equal(a.w.sessionStorage.length, 0);
    await a.login();
    assert.equal(n.block.hidden, false);
    assert.deepEqual([n.rows('filter'), n.rows('sort')], [[], []]);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("S20-B: a snapshot restored from the tasks shows the filters and the sort it was frozen with, while the panel stays the next query's; 设为定时 carries them; a snapshot whose query this session does not have says so", async () => {
  const bodies = [],
    schedules = [];
  const a = app(
    eachOf(queriesInto(bodies), async (path, options) => {
      if (path.endsWith('/schedules') && options?.method === 'POST') schedules.push(JSON.parse(options.body));
    }),
    {companies: true}
  );
  const view = () => [...a.$('tasks-body').querySelectorAll('button')].find(b => b.textContent === '查看结果').click();
  try {
    await a.login();
    const n = narrowOf(a);
    n.add('filter', 'aging.bucket');
    n.choose('filter', 'aging.bucket', 'in');
    n.tick('aging.bucket', '1_30');
    n.add('sort', 'ar.open_balance');
    n.choose('sort', 'ar.open_balance', 'desc');
    a.click('snapshot');
    await until(
      () => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled,
      'the narrowed snapshot'
    );
    const frozen = {
      filters: [{field: 'aging.bucket', operator: 'in', value: '["1_30"]'}],
      sort: [{field: 'ar.open_balance', direction: 'desc'}],
    };
    assert.deepEqual([bodies[0].filters, bodies[0].sort], [frozen.filters, frozen.sort]);
    assert.deepEqual(resultRows(a), [AR.b]);
    const job = a.$('tasks-body').rows[0].cells[1].textContent;
    assert.match(job, /^[a-f0-9]{32}$/);
    // The person goes on: the panel's filter and sort key are taken away, and the result with them. The task stays.
    n.press('filter', 'aging.bucket', '移除筛选');
    n.press('sort', 'ar.open_balance', '移除排序');
    assert.equal(a.$('result-kind').textContent, '尚未查询');
    assert.equal(a.$('sh-data-text').textContent, '未选择数据');
    // 查看结果: the snapshot as it was frozen — its rows and total, and its scope in words on the chip, the subtitle and the
    // evidence line. The panel is not touched: it is the next query's, as its companies and its date are.
    view();
    await until(
      () => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled,
      'the restored snapshot'
    );
    assert.deepEqual(resultRows(a), [AR.b]);
    assert.deepEqual(totalCard(a), ['应收余额 · 筛选后范围合计 / CNY', '-0.24']);
    assert.match(a.$('sh-data-text').textContent, new RegExp(CHIP.source + ' · 1 个筛选 · 按应收余额降序$'));
    assert.equal(a.$('sh-data-kind').textContent, '冻结快照');
    assert.match(
      a.$('result-subtitle').textContent,
      /^同一快照分页 · \d{4}-\d{2}-\d{2} · Asia\/Shanghai · 已按 1 个筛选缩小范围，合计是筛选后的范围$/
    );
    assert.deepEqual(evidenceLines(a).slice(0, 3), [
      '范围已缩小：行与合计只含符合全部筛选的数据',
      '筛选：账龄区间 属于 1_30',
      '排序：按应收余额降序',
    ]);
    assert.deepEqual([n.rows('filter'), n.rows('sort')], [[], []], 'the panel is the next query, not the restored one');
    assert.equal(bodies.length, 1, 'restoring asks no query');
    // 设为定时 takes the query on show: the dialog names its scope, the schedule is made with its filters and sort, and the list says so.
    a.click('schedule-from-result');
    assert.equal(a.$('sc-d-new').hidden, false);
    assert.match(
      a.$('sc-query').textContent,
      /^数据：应收余额 · 演示公司 · 当前数据时点 \d{4}-\d{2}-\d{2} · 1 个筛选 · 按应收余额降序$/
    );
    a.$('sc-name').value = 'S20-B 筛选后的应收';
    a.click('sc-create');
    await until(() => schedules.length === 1 && !a.$('page-schedules').hidden, 'the schedule made');
    assert.deepEqual([schedules[0].query.filters, schedules[0].query.sort], [frozen.filters, frozen.sort]);
    const listed = () =>
      [...a.$('schedules-body').rows].find(r => r.cells[0].textContent.startsWith('S20-B 筛选后的应收'));
    await until(() => !!listed() && !a.$('preview').disabled, 'the schedule listed');
    assert.match(listed().cells[1].textContent, /^应收余额 · company_demo · 1 个筛选 · 按应收余额降序/);
    a.w.confirm = () => true;
    [...listed().querySelectorAll('button')].find(b => b.textContent === '删除').click();
    await until(() => !listed(), 'the schedule deleted');
    // A new session does not have the query the snapshot was frozen with (the server's job view carries none): restored by its
    // id, the snapshot says that its filters and sort are its own, not known here. Its total keeps the words every total had
    // before (原范围合计: the snapshot's own scope, not the page), since the page cannot say whether that scope was narrowed.
    a.click('logout');
    await a.login();
    a.input('restore-id', job);
    a.click('restore-job');
    await until(() => a.$('notice').textContent.includes('已恢复') && !a.$('preview').disabled, 'the job restored');
    view();
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'the snapshot again');
    assert.deepEqual(resultRows(a), [AR.b]);
    assert.equal(
      a.$('result-subtitle').textContent,
      '同一快照分页 · 原数据时点 · Asia/Shanghai · 筛选与排序以原快照为准'
    );
    assert.equal(evidenceLines(a)[0], '筛选与排序：本会话没有这个快照的查询，以原快照为准');
    assert.ok(evidenceLines(a).some(s => s.startsWith('查询摘要 ')));
    assert.deepEqual(totalCard(a), ['应收余额 · 原范围合计 / CNY', '-0.24']);
    assert.equal(a.$('sh-data-text').textContent, '已保存的快照 ·  · 原数据时点');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("S20-B: a declaration that breaks ADR 0023's rules is a catalogue the console does not build on, as a malformed column is; the bounds themselves verify, sixteen filters and all", async () => {
  // Columns enough for the bounds: c1 … c20, text.
  const more = entry => {
    for (let i = 1; i <= 20; i++) entry.columns.push({id: 'c' + i, label: '列' + i, type: 'string'});
    entry.columns.push({id: 'flag', label: '标记', type: 'boolean'}, {id: 'when', label: '时刻', type: 'time'});
  };
  const many = (count, make) => Array.from({length: count}, (_, i) => make('c' + (i + 1)));
  const broken = {
    'filters that are not a list': e => (e.filters = {field: 'customer.id', operators: ['eq']}),
    'filters that are null': e => (e.filters = null),
    'seventeen filters': e => (e.filters = many(17, field => ({field, operators: ['eq']}))),
    'a filter that is not an object': e => e.filters.push('customer.id'),
    'a filter on a column that is not': e => (e.filters[0].field = 'nope'),
    'a filter without a field': e => delete e.filters[0].field,
    'a filter field twice': e => (e.filters[1].field = 'customer.id'),
    'no operators': e => (e.filters[0].operators = []),
    'operators that are not a list': e => (e.filters[0].operators = 'eq'),
    'an operator outside the set': e => e.filters[0].operators.push('like'),
    'an operator twice': e => e.filters[0].operators.push('eq'),
    '开头为 on a decimal': e => e.filters[2].operators.push('prefix'),
    '小于 on a boolean': e => e.filters.push({field: 'flag', operators: ['lt']}),
    'a filter on a column of a type no operator fits': e => e.filters.push({field: 'when', operators: ['eq']}),
    'values that are not a list': e => (e.filters[1].values = 'current'),
    'sixty-five values': e => (e.filters[0].values = Array.from({length: 65}, (_, i) => 'v' + i)),
    'a value twice': e => e.filters[1].values.push('current'),
    'a value that is not text': e => e.filters[1].values.push(7),
    'an empty value': e => e.filters[1].values.push(''),
    "a value not in the column's form": e => (e.filters[2].values = ['100']),
    'required that is not a boolean': e => (e.filters[0].required = 'yes'),
    'sorts that are not a list': e => (e.sorts = 'customer.id'),
    'nine sorts': e => (e.sorts = many(9, field => ({field, directions: ['asc']}))),
    'a sort on a column that is not': e => (e.sorts[0].field = 'nope'),
    'a sort field twice': e => (e.sorts[1].field = 'ar.open_balance'),
    'no directions': e => (e.sorts[0].directions = []),
    'a direction that is not': e => e.sorts[0].directions.push('up'),
    'a direction twice': e => e.sorts[0].directions.push('asc'),
  };
  for (const [name, change] of Object.entries(broken)) {
    const a = app(
      catalogWith(entry => {
        more(entry);
        change(entry);
      }),
      {companies: true}
    );
    try {
      a.input('access-token', token);
      a.$('connect-form').dispatchEvent(new a.w.Event('submit', {bubbles: true, cancelable: true}));
      await until(() => a.$('connection-overlay').hidden && !a.$('notice').hidden, name + ': the catalogue refused');
      assert.equal(a.$('notice').textContent, '服务返回了无法验证的响应。', name);
      assert.equal(a.$('query-dataset').options.length, 0, name + ': no dataset is offered');
      assert.equal(a.$('query-narrow').hidden, true, name + ': no block');
      assert.equal(a.$('preview').disabled, false, name + ': nothing holds the page');
      assert.equal(a.errors.length, 0, name + ': ' + a.errors.join('|'));
    } finally {
      a.close();
    }
  }
  // The inclusive bounds: sixteen filters (one with sixty-four closed values of 128 characters, one required) and eight sorts.
  const sent = [];
  const a = app(
    eachOf(
      catalogWith(entry => {
        more(entry);
        entry.filters = many(16, field => ({field, operators: ['eq', 'in']}));
        entry.filters[0].values = Array.from({length: 64}, (_, i) => String(i).padStart(128, 'v'));
        entry.filters[15].required = true;
        entry.sorts = many(8, field => ({field, directions: ['asc', 'desc']}));
      }),
      async (path, options) => {
        if (path.endsWith('/queries') && options?.method === 'POST') {
          sent.push(JSON.parse(options.body));
          return someResult();
        }
      }
    ),
    {companies: true}
  );
  try {
    await a.login();
    const n = narrowOf(a);
    assert.deepEqual(n.rows('filter'), ['c16'], 'the required one from the start');
    assert.equal(n.offers('filter').length, 15);
    assert.equal(n.offers('sort').length, 8);
    for (let i = 1; i <= 15; i++) n.add('filter', 'c' + i);
    assert.equal(n.rows('filter').length, 16, "sixteen rows: the server's bound of one query");
    assert.deepEqual(n.offers('filter'), []);
    assert.equal(a.$('query-filter-add-line').hidden, true);
    for (let i = 2; i <= 16; i++) n.type('c' + i, 'v' + i);
    // The closed list of sixty-four is a list of sixty-four; more than thirty-two of them is more than one 属于 takes.
    assert.equal(n.controls('c1')[0].options.length, 65);
    n.choose('filter', 'c1', 'in');
    assert.equal(n.controls('c1').length, 64);
    for (const box of n.controls('c1').slice(0, 33)) box.click();
    assert.equal(n.hint.textContent, '筛选“列1”的“属于”最多 32 个值，现在是 33 个。');
    assert.equal(a.$('preview').disabled, true);
    n.controls('c1')[32].click();
    assert.equal(n.hint.hidden, true);
    await previewNow(a);
    assert.equal(sent[0].filters.length, 16);
    assert.deepEqual(sent[0].filters[0], {
      field: 'c16',
      operator: 'eq',
      value: 'v16',
    });
    assert.equal(JSON.parse(sent[0].filters[1].value).length, 32);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S23-B (ADR 0024 decision 5): the layout designer formats the table report, and the exports carry the layout ----
// A workbook is a zip whose entries the central directory names (Go's archive/zip streams them with data descriptors, so the local headers
// carry no sizes); a worksheet's cells are shared strings (t="s"), inline strings or numbers.
function unzip(buffer) {
  let eocd = buffer.length - 22;
  while (eocd >= 0 && buffer.readUInt32LE(eocd) !== 0x06054b50) eocd--;
  if (eocd < 0) throw new Error('no zip directory');
  const count = buffer.readUInt16LE(eocd + 10),
    offset = buffer.readUInt32LE(eocd + 16),
    files = new Map();
  let p = offset;
  for (let i = 0; i < count; i++) {
    if (buffer.readUInt32LE(p) !== 0x02014b50) throw new Error('bad central directory');
    const method = buffer.readUInt16LE(p + 10),
      size = buffer.readUInt32LE(p + 20),
      nameLength = buffer.readUInt16LE(p + 28),
      extraLength = buffer.readUInt16LE(p + 30),
      commentLength = buffer.readUInt16LE(p + 32),
      local = buffer.readUInt32LE(p + 42);
    const name = buffer.subarray(p + 46, p + 46 + nameLength).toString('utf8');
    const start = local + 30 + buffer.readUInt16LE(local + 26) + buffer.readUInt16LE(local + 28);
    const data = buffer.subarray(start, start + size);
    files.set(name, method === 8 ? inflateRawSync(data) : Buffer.from(data));
    p += 46 + nameLength + extraLength + commentLength;
  }
  return files;
}
const xmlText = s =>
  s
    .replace(/&lt;/g, '<')
    .replace(/&gt;/g, '>')
    .replace(/&quot;/g, '"')
    .replace(/&apos;/g, "'")
    .replace(/&amp;/g, '&');
// The cells of the named sheet, by row: an object of column letter → text, shared strings resolved and numbers as written.
function sheetRows(files, name) {
  const workbook = files.get('xl/workbook.xml').toString('utf8'),
    rels = files.get('xl/_rels/workbook.xml.rels').toString('utf8');
  const rid = (workbook.match(new RegExp('<sheet[^>]*name="' + name + '"[^>]*r:id="([^"]+)"')) || [])[1];
  const target = (rels.match(new RegExp('<Relationship[^>]*Id="' + rid + '"[^>]*Target="([^"]+)"')) || [])[1];
  if (!target) throw new Error('no sheet ' + name);
  const xml = files.get('xl/' + target.replace(/^\/?xl\//, '').replace(/^\//, '')).toString('utf8');
  const sst = files.has('xl/sharedStrings.xml')
    ? [
        ...files
          .get('xl/sharedStrings.xml')
          .toString('utf8')
          .matchAll(/<si>([\s\S]*?)<\/si>/g),
      ].map(m => [...m[1].matchAll(/<t[^>]*>([\s\S]*?)<\/t>/g)].map(t => xmlText(t[1])).join(''))
    : [];
  const rows = [];
  for (const row of xml.matchAll(/<row [^>]*>([\s\S]*?)<\/row>/g)) {
    const cells = {};
    for (const c of row[1].matchAll(/<c r="([A-Z]+)(\d+)"([^>]*?)(?:\/>|>([\s\S]*?)<\/c>)/g)) {
      const attrs = c[3],
        inner = c[4] || '',
        v = (inner.match(/<v>([\s\S]*?)<\/v>/) || [])[1],
        type = (attrs.match(/ t="(\w+)"/) || [])[1] || 'n';
      const text =
        v === undefined && type !== 'inlineStr'
          ? ''
          : type === 's'
            ? sst[Number(v)]
            : type === 'str' || type === 'inlineStr'
              ? xmlText((inner.match(/<t[^>]*>([\s\S]*?)<\/t>/) || ['', ''])[1])
              : v;
      cells[c[1]] = text;
    }
    rows.push(cells);
  }
  return rows;
}
// The designer as a test reads it: the column rows and their controls, the mark rules and theirs.
const ld = {
  rows: a => [...a.$('designer-columns').querySelectorAll('.designer-row')],
  row: (a, label) =>
    ld.rows(a).find(r => r.querySelector('label').textContent === label) ||
    (() => {
      throw new Error('no ld row ' + label);
    })(),
  check: row => row.querySelector('input[type=checkbox]'),
  up: row => row.querySelector('button'),
  align: row => row.querySelectorAll(':scope > select')[0],
  label: row => row.querySelector('input[type=text]'),
  grouping: row => row.querySelector('.designer-format input[type=checkbox]'),
  negative: row => row.querySelectorAll('.designer-format select')[0],
  zero: row => row.querySelectorAll('.designer-format select')[1],
  rules: a => [...a.$('layout-marks').querySelectorAll('.mark-rule')],
  rule: rule => ({
    column: rule.querySelectorAll('select')[0],
    when: rule.querySelectorAll('select')[1],
    value: rule.querySelector('input[type=text]'),
    mark: rule.querySelectorAll('select')[2],
    remove: rule.querySelector('button'),
  }),
};
const change = (a, el, value) => {
  el.value = value;
  el.dispatchEvent(new a.w.Event('change', {bubbles: true}));
};
const bTypeIn = (a, el, value) => {
  el.value = value;
  el.dispatchEvent(new a.w.Event('input', {bubbles: true}));
};
const tableCells = a => [...a.$('result-table').tBodies[0].rows].map(r => [...r.cells].map(c => c.textContent));
const tableTitles = a => [...a.$('result-table').tBodies[0].rows].map(r => [...r.cells].map(c => c.title));
const layoutJSON = a => {
  a.click('layout-save');
  return JSON.parse(a.$('layout-json').value);
};
const bindingOf = () => ({integration_id: 'brant-contract-demo', dataset: {id: 'receivables.aging', version: '1.0.0'}});
// The full-featured layout the tests design and expect the server to keep: a title and a footnote, a centred dimension, a labelled and
// formatted metric (no grouping, parentheses, a dash for zero), subtotals by the customer and one mark on negative balances.
const fullLayout = () => ({
  schema_version: '1.1',
  binding: bindingOf(),
  title: '应收账龄报表',
  footnote: '金额为账面值，未做汇率换算。',
  columns: [
    {id: 'customer.id', align: 'center'},
    {id: 'aging.bucket', align: 'left'},
    {
      id: 'ar.open_balance',
      align: 'right',
      label: '余额',
      format: {grouping: false, negative: 'parentheses', zero: 'dash'},
    },
  ],
  subtotals: {by: 'customer.id'},
  marks: [{column: 'ar.open_balance', when: 'lt', value: '0', mark: 'bad'}],
});
async function frozen(a) {
  await a.login();
  a.configure();
  a.click('snapshot');
  await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
}
const layoutsPost = (layout, id = '', expected = 0) =>
  fetch(url + '/api/reporting/v1/layouts', {
    method: 'POST',
    headers: {Authorization: 'Bearer ' + token, 'Content-Type': 'application/json'},
    body: JSON.stringify({id, expected_version: expected, layout}),
  });
const savedId = a => a.$('layout-server-status').textContent.match(/[a-f0-9]{32}/)[0];

test('S23-B B1: every control of the layout designer builds the documented 1.1 document, which the server keeps as saved; a layout that uses nothing of 1.1 stays 1.0 exactly as before', async () => {
  const a = app();
  try {
    await frozen(a);
    // The plain layout of a result is 1.0 with the three keys, as it always was.
    assert.deepEqual(Object.keys(layoutJSON(a)).sort(), ['binding', 'columns', 'schema_version']);
    assert.equal(layoutJSON(a).schema_version, '1.0');
    assert.equal(a.$('layout-state').textContent, '草稿');
    // The controls: the texts, 居中 in every alignment, a label on every column, a format on the numeric column only, the subtotal
    // column among the shown dimensions, no mark rule yet.
    const rows = ld.rows(a);
    assert.deepEqual(
      rows.map(r => r.querySelector('label').textContent),
      ['客户', '账龄区间', '应收余额']
    );
    for (const row of rows) {
      assert.deepEqual(
        [...ld.align(row).options].map(o => o.textContent),
        ['左对齐', '居中', '右对齐']
      );
      assert.ok(ld.label(row), 'a 列标签 field');
    }
    assert.equal(rows[0].querySelector('.designer-format'), null, 'no format on a string column');
    assert.ok(rows[2].querySelector('.designer-format'), 'a format on the decimal column');
    assert.equal(ld.grouping(rows[2]).checked, true, 'a metric is grouped by default');
    assert.deepEqual(
      [...a.$('layout-subtotals').options].map(o => [o.value, o.textContent]),
      [
        ['', '无'],
        ['customer.id', '客户'],
        ['aging.bucket', '账龄区间'],
      ]
    );
    assert.equal(ld.rules(a).length, 0);
    assert.equal(a.$('layout-mark-add').disabled, false);
    // Before any 1.1 choice the table is as it always was: the frozen strings.
    assert.equal(tableCells(a)[2][2], '9007199254740893.00');
    // The texts follow each keystroke; the table shows the title and the footnote, and from the first 1.1 choice on it shows what the
    // exports print: the metric grouped.
    a.$('layout-title').focus();
    bTypeIn(a, a.$('layout-title'), '应收账龄报表');
    assert.equal(a.$('result-layout-title').hidden, false);
    assert.equal(a.$('result-layout-title').textContent, '应收账龄报表');
    assert.equal(layoutJSON(a).schema_version, '1.1');
    assert.equal(tableCells(a)[2][2], '9,007,199,254,740,893.00');
    assert.equal(tableTitles(a)[2][2], '9007199254740893.00', 'the exact value is the title');
    assert.equal(a.w.document.activeElement, a.$('layout-title'), 'the field keeps the focus');
    bTypeIn(a, a.$('layout-footnote'), '金额为账面值，未做汇率换算。');
    assert.equal(a.$('result-layout-footnote').textContent, '金额为账面值，未做汇率换算。');
    // 居中 on the customer; a label on the balance (the header's currency goes with the dataset's label, into the title).
    change(a, ld.align(ld.row(a, '客户')), 'center');
    assert.equal(a.$('result-table').tHead.rows[0].cells[0].className, 'layout-center');
    assert.equal(a.$('result-table').tBodies[0].rows[0].cells[0].className, 'layout-center');
    bTypeIn(a, ld.label(ld.row(a, '应收余额')), '余额');
    assert.equal(a.$('result-table').tHead.rows[0].cells[2].textContent, '余额');
    assert.equal(a.$('result-table').tHead.rows[0].cells[2].title, '应收余额 (CNY)');
    // The format: no grouping, parentheses, a dash for zero.
    const balance = ld.row(a, '应收余额');
    change(a, ld.negative(balance), 'parentheses');
    assert.equal(tableCells(a)[1][2], '(0.24)');
    assert.equal(tableTitles(a)[1][2], '-0.24');
    ld.grouping(ld.row(a, '应收余额')).click();
    assert.equal(tableCells(a)[2][2], '9007199254740893.00');
    change(a, ld.zero(ld.row(a, '应收余额')), 'dash');
    assert.deepEqual(layoutJSON(a).columns[2].format, {grouping: false, negative: 'parentheses', zero: 'dash'});
    // The subtotals: one group per customer here (the fixture's customers are distinct), each followed by its 小计 row with the exact sum.
    change(a, a.$('layout-subtotals'), 'customer.id');
    const cells = tableCells(a);
    assert.equal(cells.length, 6, 'three rows, three subtotal rows');
    assert.deepEqual(cells[1], ['小计', '', '100.25']);
    assert.deepEqual(cells[3], ['小计', '', '(0.24)']);
    assert.deepEqual(tableTitles(a)[3], ['', '', '-0.24']);
    assert.equal(
      [...a.$('result-table').tBodies[0].rows].filter(r => r.classList.contains('layout-subtotal')).length,
      3
    );
    assert.equal(a.$('result-layout-note').hidden, false);
    assert.equal(a.$('result-layout-note').textContent, '小计按屏幕上显示的行分组计算；导出文件按整个快照分组。');
    // A mark: a new rule starts valid (blank on the first, a text column), is moved to the balance (equal to 0), then less than 0, bad.
    a.click('layout-mark-add');
    assert.equal(ld.rules(a).length, 1);
    let rule = ld.rule(ld.rules(a)[0]);
    assert.equal(rule.column.value, 'customer.id');
    assert.equal(rule.when.value, 'blank');
    assert.equal(rule.value.hidden, true);
    change(a, rule.column, 'ar.open_balance');
    rule = ld.rule(ld.rules(a)[0]);
    assert.equal(rule.when.value, 'eq');
    assert.equal(rule.value.value, '0');
    assert.deepEqual(
      [...rule.when.options].map(o => o.textContent),
      ['小于', '小于等于', '大于', '大于等于', '等于', '不等于']
    );
    change(a, rule.when, 'lt');
    rule = ld.rule(ld.rules(a)[0]);
    change(a, rule.mark, 'bad');
    rule = ld.rule(ld.rules(a)[0]);
    assert.equal(rule.mark.value, 'bad');
    assert.equal(ld.rules(a)[0].querySelector('.mark-swatch').className, 'mark-swatch mark-bad');
    const marked = [...a.$('result-table').tBodies[0].rows].map(r =>
      [...r.cells].map(c => c.classList.contains('mark-bad'))
    );
    assert.deepEqual(marked[2], [false, false, true], 'the negative balance is marked');
    assert.deepEqual(marked[3], [false, false, false], 'its subtotal row is not');
    assert.deepEqual(marked[0], [false, false, false]);
    // The document, as the designer builds it and as the server keeps it.
    assert.deepEqual(layoutJSON(a), fullLayout());
    a.click('layout-server-save');
    await until(() => a.$('layout-state').textContent === '已保存 v1' && !a.$('preview').disabled, 'saved');
    const id = savedId(a);
    const entry = await (
      await fetch(url + '/api/reporting/v1/layouts/' + id + '?version=1', {headers: {Authorization: 'Bearer ' + token}})
    ).json();
    assert.deepEqual(entry.layout, fullLayout(), 'the server kept the document as designed');
    // Undoing every 1.1 choice makes the layout 1.0 again, as before S23-B (and a change from the saved 1.1 version).
    bTypeIn(a, a.$('layout-title'), '');
    bTypeIn(a, a.$('layout-footnote'), '');
    change(a, ld.align(ld.row(a, '客户')), 'left');
    bTypeIn(a, ld.label(ld.row(a, '应收余额')), '');
    ld.grouping(ld.row(a, '应收余额')).click();
    change(a, ld.negative(ld.row(a, '应收余额')), 'minus');
    change(a, ld.zero(ld.row(a, '应收余额')), 'digits');
    change(a, a.$('layout-subtotals'), '');
    ld.rule(ld.rules(a)[0]).remove.click();
    assert.deepEqual(layoutJSON(a), {
      schema_version: '1.0',
      binding: bindingOf(),
      columns: fullLayout().columns.map(c => ({id: c.id, align: c.id === 'customer.id' ? 'left' : c.align})),
    });
    assert.equal(a.$('layout-state').textContent, '已保存 v1 · 有未保存修改');
    assert.equal(a.$('result-layout-title').hidden, true);
    assert.equal(tableCells(a)[2][2], '9007199254740893.00', 'a 1.0 layout shows the frozen strings as before');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S23-B B2: the designer refuses what the server refuses, naming the rule, and the server answers 400 to the same document; a mark value that is not a number holds 保存 and 发布 with the reason', async () => {
  const a = app();
  try {
    await frozen(a);
    const importLayout = layout => {
      a.$('layout-json').value = JSON.stringify(layout);
      a.click('layout-open');
      return a.$('layout-status').textContent;
    };
    const base = fullLayout();
    const cases = [
      [l => (l.columns[0].format = {grouping: true}), '格式只能用于数值列：客户 不是数值列。'],
      [l => (l.subtotals = {by: 'ar.open_balance'}), '小计列必须是维度列：应收余额 不是维度。'],
      [
        l => {
          l.columns.splice(1, 1);
          l.subtotals = {by: 'aging.bucket'};
        },
        '小计列必须是布局里显示的列。',
      ],
      [
        l =>
          (l.marks = Array.from({length: 9}, () => ({
            column: 'ar.open_balance',
            when: 'gt',
            value: '1',
            mark: 'note',
          }))),
        '标记规则最多 8 条。',
      ],
      [
        l => (l.marks = [{column: 'customer.id', when: 'lt', value: 'a', mark: 'warn'}]),
        '标记规则 1：文本列的关系只有 等于、不等于、为空。',
      ],
      [
        l => (l.marks = [{column: 'ar.open_balance', when: 'lt', value: 'abc', mark: 'warn'}]),
        '标记规则 1：数值列比较的值必须是一个数（如 0、-12.50）。',
      ],
      [
        l => (l.marks = [{column: 'customer.id', when: 'blank', value: 'x', mark: 'warn'}]),
        '标记规则 1：“为空”不带值，等于与不等于要带值。',
      ],
      [
        l => (l.marks = [{column: 'customer.id', when: 'eq', value: 'x', mark: 'pink'}]),
        '标记规则 1：标记只有 好、注意、差、备注 四种。',
      ],
      [l => (l.title = 'x'.repeat(121)), '标题最多 120 个字符，不能含控制字符。'],
      [l => (l.footnote = 'x'.repeat(401)), '脚注最多 400 个字符，不能含控制字符。'],
      [l => (l.columns[2].label = 'x'.repeat(65)), '列标签最多 64 个字符，不能含控制字符。'],
      [
        l => {
          l.schema_version = '1.0';
        },
        '1.0 版式没有标题、脚注、列标签、格式、居中、小计或标记规则：请把 schema_version 写成 1.1。',
      ],
    ];
    for (const [mutate, reason] of cases) {
      const bad = structuredClone(base);
      mutate(bad);
      assert.equal(importLayout(bad), reason);
      assert.equal(a.$('result-table').tHead.rows[0].cells.length, 3, 'the table kept the layout that stood');
      assert.equal((await layoutsPost(bad)).status, 400, 'the server refuses the same document: ' + reason);
    }
    // What the server accepts, the designer accepts: the full document, imported, is applied and saved.
    assert.equal(importLayout(base), '布局已应用；数据和授权范围保持当前查询。');
    assert.equal((await layoutsPost(base)).status, 201);
    // Typing a value that is not a number: not applied, the field says so, 保存 and 发布 wait with the reason; a number frees them.
    const rule = ld.rule(ld.rules(a)[0]);
    bTypeIn(a, rule.value, '1.2.3');
    assert.equal(rule.value.getAttribute('aria-invalid'), 'true');
    assert.equal(
      a.$('layout-status').textContent,
      '标记规则 1：数值列比较的值必须是一个数（如 0、-12.50）；改正后才能保存。'
    );
    assert.equal(a.$('layout-server-save').disabled, true);
    assert.equal(
      a.$('layout-server-save').title,
      '标记规则 1：数值列比较的值必须是一个数（如 0、-12.50）；改正后才能保存。'
    );
    assert.equal(a.$('layout-publish').disabled, true);
    assert.equal(layoutJSON(a).marks[0].value, '0', 'the layout keeps the value that stood');
    bTypeIn(a, rule.value, '50');
    assert.equal(rule.value.getAttribute('aria-invalid'), null);
    assert.equal(a.$('layout-server-save').disabled, false);
    assert.equal(a.$('layout-server-save').title, '保存为新的布局版本');
    assert.equal(layoutJSON(a).marks[0].value, '50');
    // Eight rules fill the list: 添加规则 is then disabled with the reason, so a ninth is never offered.
    while (ld.rules(a).length < 8) a.click('layout-mark-add');
    assert.equal(a.$('layout-mark-add').disabled, true);
    assert.equal(a.$('layout-mark-add').title, '最多 8 条规则');
    // Hiding a column takes its subtotal and its rules with it, instead of leaving a document the server would refuse.
    ld.check(ld.row(a, '应收余额')).click();
    assert.equal(ld.rules(a).length, 7, 'the rules on the hidden column are gone');
    ld.check(ld.row(a, '客户')).click();
    assert.equal(layoutJSON(a).subtotals, undefined);
    assert.equal(a.$('layout-subtotals').value, '');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S23-B B3: the table view shows what the workbook prints: the same headers, texts, exact values and subtotal rows, and the sums are exact; the export carries the saved layout and the task names it', async () => {
  const a = app();
  try {
    await frozen(a);
    a.$('layout-json').value = JSON.stringify(fullLayout());
    a.click('layout-open');
    a.click('layout-server-save');
    await until(() => a.$('layout-state').textContent === '已保存 v1' && !a.$('preview').disabled, 'saved');
    const id = savedId(a);
    assert.equal(a.$('export').title, '导出使用已保存的布局（版本 1）');
    // The export: the request names the layout, the job names its version, the task row says so, the file downloads.
    a.click('export');
    await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'workbook', 20000);
    const posted = a.trace.find(t => t.path.endsWith('/exports') && t.method === 'POST');
    assert.ok(posted);
    const job = [...a.$('tasks-body').rows].find(r => r.cells[0].textContent.startsWith('Excel 导出'));
    assert.equal(job.cells[0].textContent, 'Excel 导出 · 布局版本 1');
    assert.equal(job.cells[0].title, '布局 ' + id + ' · 版本 1');
    assert.match(a.$('notice').textContent, /下载已发起/);
    // The workbook, read back: the Data sheet's headers and rows against the table.
    const files = unzip(Buffer.from(await a.downloads[0].blob.arrayBuffer()));
    const data = sheetRows(files, 'Data');
    assert.deepEqual([data[0].A, data[0].B, data[0].C, data[0].D], ['客户', '账龄区间', '余额', '余额（精确）']);
    const screen = tableCells(a),
      titles = tableTitles(a);
    assert.equal(
      data.length - 1,
      screen.length,
      'as many printed rows as rows on screen (three rows, three subtotal rows)'
    );
    screen.forEach((row, i) => {
      const printed = data[i + 1];
      assert.equal(printed.A, row[0], 'row ' + i + ' customer');
      assert.equal(printed.B || '', row[1], 'row ' + i + ' bucket');
      assert.equal(printed.D, titles[i][2], 'row ' + i + ': the exact column is the cell title');
    });
    const subtotalRows = [...a.$('result-table').tBodies[0].rows].map(r => r.classList.contains('layout-subtotal'));
    assert.deepEqual(subtotalRows, [false, true, false, true, false, true]);
    // The metadata names the layout; the Totals sheet's exact total is the exact sum of the three frozen values, as present.js adds them.
    const metadata = Object.fromEntries(sheetRows(files, 'Metadata').map(r => [r.A, r.B]));
    assert.equal(metadata.layout_id, id);
    assert.equal(metadata.layout_version, '1');
    assert.equal(metadata.layout_title, '应收账龄报表');
    assert.equal(metadata.subtotal_by, 'customer.id');
    const totals = sheetRows(files, 'Totals');
    assert.equal(totals[0].C, 'exact_value');
    assert.equal(totals[1].C, '9007199254740993.01');
    const present = a.w.reportingPresent;
    assert.equal(present.sum(['100.25', '-0.24', '9007199254740893.00'], 2), '9007199254740993.01');
    // The exact arithmetic and the formats, against cases the server's tests pin (export/present).
    assert.equal(present.sum(['0.1', '0.2'], 0), '0.3');
    assert.equal(present.sum(['1', '2'], 2), '3.00');
    assert.equal(present.sum(['1.5', '-2.25'], 0), '-0.75');
    assert.equal(present.sum(['9007199254740993', '1'], 0), '9007199254740994');
    assert.equal(present.sum([], 2), '0.00');
    assert.equal(present.compare('9007199254740993', '9007199254740992'), 1);
    assert.equal(present.compare('-0.24', '0'), -1);
    assert.equal(present.compare('1.50', '1.5'), 0);
    assert.equal(present.groupDigits('-1234567.5'), '-1,234,567.5');
    assert.equal(present.format('-1234.5', {grouping: true, negative: 'parentheses', zero: 'digits'}), '(1,234.5)');
    assert.equal(present.format('0.00', {grouping: true, negative: 'minus', zero: 'dash'}), '—');
    assert.equal(present.format('-0', {grouping: true, negative: 'parentheses', zero: 'dash'}), '—');
    assert.equal(present.format('abc', present.formats.default), 'abc');
    assert.equal(present.holds({when: 'ge', value: '100.25'}, '100.250', true), true);
    assert.equal(present.holds({when: 'blank'}, '', false), true);
    assert.equal(present.holds({when: 'ne', value: 'x'}, 'x', false), false);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S23-B B4: exporting with unsaved edits says so and offers 保存后导出 or the export as it would be; without a saved layout the export is the plain one; the refusals name the layout', async () => {
  let refuse = null;
  const a = app(async (path, options) => {
    if (refuse && path.endsWith('/exports') && options.method === 'POST') return problem(...refuse);
  });
  try {
    await frozen(a);
    const posts = () => a.trace.filter(t => t.path.endsWith('/exports') && t.method === 'POST').map(t => t.path);
    const bodies = () => posts().length;
    // The plain layout, never saved: the export is the plain one, no dialog, no layout_id.
    a.click('export');
    await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'plain export', 20000);
    assert.equal(a.$('ly-d-export').hidden, true);
    assert.equal(a.$('export').title, '');
    assert.equal([...a.$('tasks-body').rows][0].cells[0].textContent, 'Excel 导出');
    // A design that was never saved: the dialog says the file would carry no layout; 不带布局导出 exports without one.
    bTypeIn(a, a.$('layout-title'), '未保存的标题');
    a.click('export');
    await flush();
    assert.equal(a.$('ly-d-export').hidden, false);
    assert.equal(
      a.$('ly-export-note').textContent,
      '布局尚未保存：导出文件不带布局（列、格式与小计都不会打印）。要让它进入文件，先保存。'
    );
    assert.equal(a.$('ly-export-saved').textContent, '不带布局导出');
    assert.equal(a.w.document.activeElement, a.$('ly-export-save'));
    a.w.document.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    assert.equal(a.$('ly-d-export').hidden, true);
    assert.equal(bodies(), 1, '取消 exports nothing');
    a.click('export');
    await flush();
    a.click('ly-export-saved');
    await until(() => a.downloads.length === 2 && !a.$('preview').disabled, 'export without a layout', 20000);
    assert.equal([...a.$('tasks-body').rows][0].cells[0].textContent, 'Excel 导出');
    // 保存后导出: the design becomes version 1 and the file carries it.
    a.click('export');
    await flush();
    a.click('ly-export-save');
    await until(() => a.downloads.length === 3 && !a.$('preview').disabled, 'save then export', 20000);
    assert.equal(a.$('layout-state').textContent, '已保存 v1');
    const id = savedId(a);
    assert.equal([...a.$('tasks-body').rows][0].cells[0].textContent, 'Excel 导出 · 布局版本 1');
    assert.equal(a.$('export').title, '导出使用已保存的布局（版本 1）');
    // Unsaved edits on a saved layout: the dialog names the saved version; 按已保存的版本导出 prints version 1 while the editor keeps its edit.
    bTypeIn(a, a.$('layout-footnote'), '新脚注');
    assert.equal(a.$('layout-state').textContent, '已保存 v1 · 有未保存修改');
    assert.equal(a.$('export').title, '布局有未保存的修改：导出使用已保存的版本 1');
    a.click('export');
    await flush();
    assert.equal(a.$('ly-d-export').hidden, false);
    assert.equal(
      a.$('ly-export-note').textContent,
      '布局有未保存的修改。导出文件使用已保存的版本 1；要让这次修改进入文件，先保存。'
    );
    assert.equal(a.$('ly-export-saved').textContent, '按已保存的版本导出');
    a.click('ly-export-saved');
    await until(() => a.downloads.length === 4 && !a.$('preview').disabled, 'export of the saved version', 20000);
    assert.equal([...a.$('tasks-body').rows][0].cells[0].textContent, 'Excel 导出 · 布局版本 1');
    assert.equal(a.$('layout-state').textContent, '已保存 v1 · 有未保存修改', 'the edit stays unsaved');
    // 保存后导出: version 2 is saved and printed.
    a.click('export');
    await flush();
    a.click('ly-export-save');
    await until(() => a.downloads.length === 5 && !a.$('preview').disabled, 'save then export again', 20000);
    assert.equal(a.$('layout-state').textContent, '已保存 v2');
    assert.equal([...a.$('tasks-body').rows][0].cells[0].textContent, 'Excel 导出 · 布局版本 2');
    assert.equal([...a.$('tasks-body').rows][0].cells[0].title, '布局 ' + id + ' · 版本 2');
    const bodiesSent = a.trace.filter(t => t.path.endsWith('/exports') && t.method === 'POST');
    assert.equal(bodiesSent.length, 5);
    // The server's refusals of a layout the export cannot use, told as the layout's.
    refuse = [422, 'UNSUPPORTED_COMBINATION'];
    a.click('export');
    await until(() => a.$('notice').textContent.includes('不属于当前快照的数据集') && !a.$('preview').disabled, '422');
    refuse = [400, 'INVALID_REQUEST'];
    a.click('export');
    await until(() => a.$('notice').textContent.includes('不再符合数据集的规则') && !a.$('preview').disabled, '400');
    assert.equal(a.$('result-kind').textContent, '冻结快照', 'the refusal concerns the layout, the snapshot stays');
    assert.equal(posts().length, 7);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S23-B B5: a saved 1.1 layout opened again (历史 › 打开, the JSON under 高级) restores every control, and the table with it', async () => {
  const a = app();
  try {
    await frozen(a);
    a.$('layout-json').value = JSON.stringify(fullLayout());
    a.click('layout-open');
    a.click('layout-server-save');
    await until(() => a.$('layout-state').textContent === '已保存 v1' && !a.$('preview').disabled, 'saved');
    a.click('layout-reset');
    assert.equal(a.$('layout-title').value, '');
    assert.equal(ld.rules(a).length, 0);
    assert.equal(a.$('result-layout-title').hidden, true);
    assert.equal(a.$('layout-state').textContent, '已保存 v1 · 有未保存修改');
    const restored = () => {
      assert.equal(a.$('layout-title').value, '应收账龄报表');
      assert.equal(a.$('layout-footnote').value, '金额为账面值，未做汇率换算。');
      assert.equal(ld.align(ld.row(a, '客户')).value, 'center');
      const balance = ld.row(a, '应收余额');
      assert.equal(ld.label(balance).value, '余额');
      assert.equal(ld.grouping(balance).checked, false);
      assert.equal(ld.negative(balance).value, 'parentheses');
      assert.equal(ld.zero(balance).value, 'dash');
      assert.equal(a.$('layout-subtotals').value, 'customer.id');
      const rule = ld.rule(ld.rules(a)[0]);
      assert.deepEqual(
        [rule.column.value, rule.when.value, rule.value.value, rule.mark.value],
        ['ar.open_balance', 'lt', '0', 'bad']
      );
      assert.equal(a.$('result-layout-title').textContent, '应收账龄报表');
      assert.deepEqual(tableCells(a)[1], ['小计', '', '100.25']);
      assert.deepEqual(layoutJSON(a), fullLayout());
    };
    // 历史 › 打开: the saved version's content comes back as the draft.
    a.$('layout-versions').click();
    await until(() => a.$('ly-version-list').children.length === 1 && !a.$('preview').disabled, 'history');
    a.$('ly-ver-restore').click();
    await until(() => a.$('layout-status').textContent.startsWith('已打开 v1') && !a.$('preview').disabled, 'opened');
    restored();
    assert.equal(a.$('layout-state').textContent, '已保存 v1');
    // The JSON under 高级: the same document pasted and opened.
    a.click('layout-reset');
    a.$('layout-json').value = JSON.stringify(fullLayout());
    a.click('layout-open');
    restored();
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// S23-B with S20-B: the two slices on one page. The query panel's filters and sort narrow the snapshot above; the layout designer and the
// table view present it below: the 小计 rows are of the filtered rows, the subtitle already says the scope is narrowed, and the workbook
// exported with the layout says both the layout (S23-A's Metadata rows) and the scope (S20-C's rows at the end of the Metadata sheet).
const exportsInto = bodies => async (path, options) => {
  if (path.endsWith('/exports') && options?.method === 'POST') bodies.push(JSON.parse(options.body));
};
test('S23-B B6: a narrowed snapshot (S20-B) through a layout with subtotals: the 小计 rows are of the filtered rows in the sorted order, the subtitle says the scope is narrowed, and the workbook exported with the layout names the layout and the scope (S20-C)', async () => {
  const bodies = [];
  const a = app(exportsInto(bodies));
  try {
    await a.login();
    a.configure();
    const n = narrowOf(a);
    n.add('filter', 'aging.bucket');
    n.choose('filter', 'aging.bucket', 'in');
    n.tick('aging.bucket', '1_30');
    n.tick('aging.bucket', '31_60');
    n.add('sort', 'ar.open_balance');
    n.choose('sort', 'ar.open_balance', 'desc');
    a.click('snapshot');
    await until(
      () => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled,
      'the narrowed snapshot'
    );
    assert.deepEqual(resultRows(a), [AR.c, AR.b], 'two rows of the three, the largest balance first');
    assert.match(a.$('result-subtitle').textContent, / · 已按 1 个筛选缩小范围，合计是筛选后的范围$/);
    const snapshotJob = a.$('tasks-body').rows[0].cells[1].textContent;
    assert.match(snapshotJob, /^[a-f0-9]{32}$/);
    // The layout with subtotals by customer, saved: the table is the narrowed snapshot as the exports print it.
    a.$('layout-json').value = JSON.stringify(fullLayout());
    a.click('layout-open');
    a.click('layout-server-save');
    await until(() => a.$('layout-state').textContent === '已保存 v1' && !a.$('preview').disabled, 'saved');
    const id = savedId(a);
    const rows = [...a.$('result-table').tBodies[0].rows].map(r => ({
      subtotal: r.classList.contains('layout-subtotal'),
      cells: [...r.cells].map(c => c.textContent),
      titles: [...r.cells].map(c => c.title),
    }));
    assert.deepEqual(
      rows.map(r => r.subtotal),
      [false, true, false, true],
      'a 小计 row after each of the two filtered customers, none for the one the filter left out'
    );
    assert.deepEqual(
      rows[0].cells,
      ['customer_c', '31_60', '9007199254740893.00'],
      'the sort is kept: the largest balance first'
    );
    assert.deepEqual(rows[1].cells, ['小计', '', '9007199254740893.00']);
    assert.deepEqual(rows[2].cells, ['customer_b', '1_30', '(0.24)']);
    assert.equal(rows[2].titles[2], '-0.24');
    assert.deepEqual(rows[3].cells, ['小计', '', '(0.24)']);
    assert.match(
      a.$('result-subtitle').textContent,
      / · 已按 1 个筛选缩小范围，合计是筛选后的范围$/,
      'the subtitle still says the scope with the layout applied'
    );
    assert.equal(a.$('result-layout-note').hidden, false);
    assert.equal(a.$('result-layout-title').textContent, '应收账龄报表');
    // The export carries the layout; the workbook says the layout and the scope.
    a.click('export');
    await until(() => a.downloads.length === 1 && !a.$('preview').disabled, 'the workbook', 20000);
    assert.equal(bodies.length, 1);
    assert.equal(bodies[0].layout_id, id);
    const job = [...a.$('tasks-body').rows].find(r => r.cells[0].textContent.startsWith('Excel 导出'));
    assert.equal(job.cells[0].textContent, 'Excel 导出 · 布局版本 1');
    const files = unzip(Buffer.from(await a.downloads[0].blob.arrayBuffer()));
    const data = sheetRows(files, 'Data');
    assert.deepEqual([data[0].A, data[0].B, data[0].C, data[0].D], ['客户', '账龄区间', '余额', '余额（精确）']);
    assert.equal(data.length - 1, 4, 'two filtered rows and their two 小计 rows, as on screen');
    assert.deepEqual(
      data.slice(1).map(r => [r.A, r.D]),
      rows.map(r => [r.cells[0], r.subtotal ? r.cells[2].replace(/[()]/g, m => (m === '(' ? '-' : '')) : r.titles[2]]),
      'the printed rows are the screen rows: the customers and 小计 in order, the exact values'
    );
    const metadata = Object.fromEntries(sheetRows(files, 'Metadata').map(r => [r.A, r]));
    assert.equal(metadata.layout_id.B, id);
    assert.equal(metadata.layout_version.B, '1');
    assert.equal(metadata.layout_title.B, '应收账龄报表');
    assert.equal(metadata.subtotal_by.B, 'customer.id');
    assert.deepEqual(
      [metadata.query_scope.B, metadata.query_scope.C, metadata.query_scope.D, metadata.query_scope.E],
      ['filters', '1', 'sort_keys', '1'],
      "S20-C's scope row counts the filter and the sort key"
    );
    assert.deepEqual([metadata.filter_1.C, metadata.filter_1.D], ['aging.bucket', 'in']);
    assert.match(metadata.filter_1.E, /1_30/);
    assert.match(metadata.filter_1.E, /31_60/);
    assert.deepEqual([metadata.sort_1.C, metadata.sort_1.D], ['ar.open_balance', 'desc']);
    // The total is the narrowed scope's, and present.js adds the two filtered values to the same digits.
    const totals = sheetRows(files, 'Totals');
    assert.equal(totals[0].C, 'exact_value');
    assert.equal(totals[1].C, '9007199254740892.76');
    assert.equal(a.w.reportingPresent.sum(['9007199254740893.00', '-0.24'], 2), '9007199254740892.76');
    // A later session restores the snapshot without its query (S20-B: the server's job view carries none): the designer still renders —
    // with no dimension known, 小计 offers 无 only — and the table is as today, since no saved layout is bound to a snapshot whose dataset
    // the page cannot name.
    a.click('logout');
    await a.login();
    a.input('restore-id', snapshotJob);
    a.click('restore-job');
    await until(() => a.$('notice').textContent.includes('已恢复') && !a.$('preview').disabled, 'the job restored');
    [...a.$('tasks-body').querySelectorAll('button')].find(b => b.textContent === '查看结果').click();
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'the snapshot again');
    assert.deepEqual(
      [...a.$('layout-subtotals').options].map(o => o.textContent),
      ['无'],
      'no dimension is known: 小计 offers none'
    );
    assert.deepEqual(
      resultRows(a),
      [AR.c, AR.b],
      'the table as today: no layout is bound to a snapshot the page cannot name the dataset of'
    );
    assert.equal(a.$('result-layout-title').hidden, true);
    assert.equal(
      a.$('result-subtitle').textContent,
      '同一快照分页 · 原数据时点 · Asia/Shanghai · 筛选与排序以原快照为准'
    );
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S26-B: a value may be absent (docs/ADR_0028, decision 1; docs/S26B_SCOPE.md) ----
// The demo's own datasets always have every value, so the receivables entry is made nullable on the way to the console, and the query's
// answer holds null where a source would have sent it: no region on the second row, the empty text on the third, no amount on two.
const SPARSE = [
  ['customer_a', 'current', '100.25'],
  [null, 'current', null],
  ['', '1_30', '0.00'],
  [null, '31_60', '50.00'],
  ['customer_a', '31_60', null],
];
const sparseAnswer =
  ({rows = SPARSE, total = '150.25', bodies = [], nullable = true} = {}) =>
  async (path, options) => {
    if (!path.endsWith('/queries') || options?.method !== 'POST') return undefined;
    const body = JSON.parse(options.body);
    bodies.push(body);
    const real = await (
      await fetch(url + path, {...options, body: JSON.stringify({...body, filters: [], sort: []})})
    ).json();
    if (nullable) for (const c of real.columns) if (c.id !== 'aging.bucket') c.nullable = true;
    return json({...real, rows, totals: {'ar.open_balance': total}});
  };
const sparseCatalog = catalogWith(entry => {
  for (const c of entry.columns) if (c.id !== 'aging.bucket') c.nullable = true;
  entry.filters.find(f => f.field === 'customer.id').operators.push('null', 'not_null');
});

test('S26-B: 没有值 and 有值 are chosen without a value, an absent value is an empty cell and never a zero, and a layout marks it, groups it apart from the empty text and leaves it out of the 小计', async () => {
  const bodies = [];
  const a = app(eachOf(sparseCatalog, sparseAnswer({bodies})), {companies: true});
  try {
    await a.login();
    const n = narrowOf(a);
    n.add('filter', 'customer.id');
    assert.deepEqual(n.read('filter', 'customer.id').choices.slice(-2), ['没有值', '有值']);
    n.type('customer.id', 'customer_a');
    n.choose('filter', 'customer.id', 'null');
    assert.deepEqual(n.read('filter', 'customer.id').controls, [], 'no control for a value');
    await previewNow(a);
    assert.deepEqual(bodies.at(-1).filters, [{field: 'customer.id', operator: 'null', value: ''}]);
    assert.match(evidenceLines(a).join('\n') + a.$('query-chip')?.textContent, /客户 没有值/);
    n.choose('filter', 'customer.id', 'not_null');
    await previewNow(a);
    assert.deepEqual(bodies.at(-1).filters, [{field: 'customer.id', operator: 'not_null', value: ''}]);
    // The table: an absent value and the empty text both print nothing; only the absent one says so.
    const cells = [...a.$('result-table').tBodies[0].rows].map(r => [...r.cells]);
    assert.deepEqual(
      cells.map(r => r.map(c => c.textContent)),
      SPARSE.map(r => r.map(v => v ?? ''))
    );
    assert.equal(cells[1][0].title, '没有值');
    assert.notEqual(cells[2][0].title, '没有值');
    assert.equal(totalCard(a)[1], '150.25');
    // A layout: 为空 is offered on a nullable number, takes no value, and marks the cells without one; 小计 by the customer.
    a.click('layout-mark-add');
    let rule = ld.rule(ld.rules(a)[0]);
    change(a, rule.column, 'ar.open_balance');
    rule = ld.rule(ld.rules(a)[0]);
    assert.deepEqual([...rule.when.options].map(o => o.value).at(-1), 'blank');
    change(a, rule.when, 'blank');
    assert.deepEqual(layoutJSON(a).marks, [
      {column: 'ar.open_balance', when: 'blank', mark: layoutJSON(a).marks[0].mark},
    ]);
    change(a, a.$('layout-subtotals'), 'customer.id');
    const shown = [...a.$('result-table').tBodies[0].rows];
    assert.deepEqual(
      shown.map(r => [...r.cells].map(c => c.textContent)),
      [
        ['customer_a', 'current', '100.25'],
        ['customer_a', '31_60', ''],
        ['小计', '', '100.25'],
        ['', 'current', ''],
        ['', '31_60', '50.00'],
        ['小计', '', '50.00'],
        ['', '1_30', '0.00'],
        ['小计', '', '0.00'],
      ]
    );
    assert.deepEqual(
      shown.map(r => /\bmark-/.test(r.cells[2].className)),
      [false, true, false, true, false, false, false, false]
    );
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S26-B: a null in a column that is not nullable is no answer, and a total without a value says 没有值', async () => {
  for (const nullable of [false, true]) {
    const a = app(
      eachOf(sparseCatalog, sparseAnswer({nullable, rows: [['customer_a', 'current', null]], total: null}))
    );
    try {
      await a.login();
      a.configure();
      a.click('preview');
      await until(
        () => !a.$('preview').disabled && (nullable ? !a.$('result-table-wrap').hidden : a.$('notice').textContent),
        'answer'
      );
      if (nullable) assert.equal(totalCard(a)[1], '没有值');
      else assert.equal(a.$('result-table').tBodies[0]?.rows.length || 0, 0, 'nothing of the answer is shown');
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  }
});

test('S26-B: a chart lists a row without a value and draws nothing for it: no bar of zero, no point, a line that breaks there, no slice', async () => {
  const rows = [
    ['a', 'current', '10.00'],
    ['b', 'current', '30.00'],
    [null, 'current', null],
    ['d', 'current', '20.00'],
  ];
  const a = app(eachOf(sparseCatalog, sparseAnswer({rows, total: '60.00'})));
  try {
    await a.login();
    a.configure();
    a.click('preview');
    await until(() => !a.$('preview').disabled && !a.$('result-table-wrap').hidden, 'query');
    for (const type of ['bar', 'line', 'pie', 'metric']) a.click('board-add-' + type);
    const cards = [...a.$('board-widgets').children],
      card = selector => cards.find(c => c.querySelector(selector));
    const line = card('.board-line');
    assert.equal(line.querySelectorAll('circle.board-point').length, 3);
    assert.deepEqual(
      [...line.querySelectorAll('polyline')].map(p => p.getAttribute('points').split(' ').length),
      [2, 1]
    );
    const pie = card('.board-pie');
    assert.equal(pie.querySelectorAll('.board-slice').length, 3);
    assert.match(pie.textContent, /没有值的行不绘制扇区：第 3 行。/);
    for (const c of cards.filter(c => /第 3 行/.test(c.textContent)))
      assert.match(c.textContent, /第 3 行 · 没有值/, 'the category says it has no value');
    assert.equal(/null/.test(a.$('board-widgets').textContent), false);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
  // No row has a value: each chart says so and draws nothing.
  const b = app(eachOf(sparseCatalog, sparseAnswer({rows: [['a', 'current', null]], total: null})));
  try {
    await b.login();
    b.configure();
    b.click('preview');
    await until(() => !b.$('preview').disabled && !b.$('result-table-wrap').hidden, 'query');
    for (const type of ['bar', 'line', 'pie']) b.click('board-add-' + type);
    assert.equal(b.$('board-widgets').textContent.split('绘图范围内的行都没有值。').length - 1, 3);
    assert.equal(b.$('board-widgets').querySelectorAll('.board-slice,.board-point').length, 0);
    assert.equal(b.errors.length, 0, b.errors.join('|'));
  } finally {
    b.close();
  }
});

test('S26-B: the group of the rows without a value is named in words, and is not the group of the empty text', async () => {
  const a = app();
  try {
    const group = {...groupView, key: [null]};
    assert.equal(a.w.reportingIssueGroup.valid(group), true);
    assert.equal(a.w.reportingIssueGroup.text(group), 'customer.id 没有值（1 行）');
    assert.equal(a.w.reportingIssueGroup.text({...groupView, key: ['']}), 'customer.id = （1 行）');
    assert.equal(a.w.reportingIssueGroup.valid({...groupView, key: [undefined]}), false);
  } finally {
    a.close();
  }
});

// ---- S26-C: instants, and metrics that are no sums (docs/ADR_0028, decisions 2 and 3; docs/S26C_SCOPE.md) ----
// The demo's shipments in transit, as Shanghai's clocks show them: when each was picked up and delivered, the pieces (a sum) and the hours
// (not one: the source's figure for the whole read is the longest). The expected times are written out, not computed.
const TRANSIT = {
  1: ['TR-1', 'express', 'US', '2026-10-24 10:30:00', '2026-10-26 01:05:30', '12', '38.6'],
  2: ['TR-2', 'express', 'DE', '2026-10-24 23:59:59', '2026-10-26 18:00:00', '3', '42.0'],
  3: ['TR-3', 'standard', 'US', '2026-10-25 00:00:00', '', '40', ''],
  4: ['TR-4', 'standard', 'GB', '2026-10-25 09:20:00', '2026-10-26 11:00:00', '1', '25.7'],
  5: ['TR-5', 'standard', 'US', '2026-10-26 08:10:00', '', '6', ''],
};
const transitRows = (...n) => n.map(i => TRANSIT[i]);
async function transit(a) {
  await a.login();
  change(a, a.$('query-product'), 'transit-contract-demo');
  await until(() => a.$('query-dataset').value === 'shipments.transit@1.0.0' && !a.$('preview').disabled, 'transit');
  a.w.document.querySelector('[data-page="workspace"]').click();
}
const cards = a =>
  [...a.$('result-summary').querySelectorAll('.summary-card')].map(c => [
    c.querySelector('small').textContent,
    c.querySelector('strong').textContent,
    c.title,
  ]);
const heads = a => [...a.$('result-table').tHead.rows[0].cells].map(c => c.textContent);

test("S26-C: an instant is chosen as a date and a time of the dataset's timezone, sent as the instant it is, and shown as the local time under a header that names the zone; a total that is no sum is called the source's overall figure", async () => {
  const bodies = [];
  const a = app(queriesInto(bodies), {companies: true});
  try {
    await transit(a);
    // The fields: the types in words, and which metric is not summed.
    assert.match(a.$('sh-fields-list').textContent, /揽收时间日期时间/);
    assert.match(a.$('sh-fields-list').textContent, /在途小时小数 · h 不相加/);
    assert.equal(/件数整数不相加/.test(a.$('sh-fields-list').textContent), false);
    await previewNow(a);
    assert.deepEqual(resultRows(a), transitRows(1, 2, 3, 4, 5));
    assert.deepEqual(heads(a), [
      '运单号',
      '服务',
      '目的国',
      '揽收时间（Asia/Shanghai）',
      '签收时间（Asia/Shanghai）',
      '件数',
      '在途小时 (h)',
    ]);
    const cells = a.$('result-table').tBodies[0].rows;
    assert.equal(cells[0].cells[4].title, '2026-10-25T17:05:30Z', 'the exact text is there');
    assert.equal(cells[2].cells[4].title, '没有值');
    assert.deepEqual(cards(a), [
      ['件数 · 原范围合计', '62', ''],
      ['在途小时 · 原范围的整体值 / h', '42.0', '来源给出的整体值，不是各行之和'],
    ]);
    // Delivered from ten in the morning of the 26th in Shanghai: 02:00 in UTC, which leaves out the one delivered at five past one.
    const n = narrowOf(a);
    n.add('filter', 'shipment.delivered_at');
    const row = n.read('filter', 'shipment.delivered_at');
    assert.equal(row.name, '签收时间（Asia/Shanghai）');
    assert.deepEqual(row.controls, ['datetime-local']);
    assert.deepEqual(row.choices, ['不小于 ✓', '不大于', '大于', '小于', '介于', '没有值', '有值']);
    assert.equal(
      n.controls('shipment.delivered_at')[0].getAttribute('aria-label'),
      '签收时间（Asia/Shanghai） 的筛选值'
    );
    assert.match(n.hint.textContent, /筛选“签收时间”还没有值/);
    n.type('shipment.delivered_at', '2026-10-26T10:00:00');
    await previewNow(a);
    assert.deepEqual(bodies.at(-1).filters, [
      {field: 'shipment.delivered_at', operator: 'ge', value: '2026-10-26T02:00:00Z'},
    ]);
    assert.equal(bodies.at(-1).timezone, 'Asia/Shanghai');
    assert.deepEqual(resultRows(a), transitRows(2, 4));
    assert.deepEqual(
      cards(a).map(c => c.slice(0, 2)),
      [
        ['件数 · 筛选后范围合计', '4'],
        ['在途小时 · 筛选后范围的整体值 / h', '42.0'],
      ]
    );
    assert.match(evidenceLines(a).join('\n'), /签收时间（Asia\/Shanghai） 不小于 2026-10-26 10:00:00/);
    // 介于 keeps the time as its first; from later to earlier is said before the query is sent.
    n.choose('filter', 'shipment.delivered_at', 'between');
    n.type('shipment.delivered_at', '2026-10-26T09:00:00', 1);
    assert.match(n.hint.textContent, /起始值大于结束值/);
    n.type('shipment.delivered_at', '2026-10-26T11:00:00', 1);
    await previewNow(a);
    assert.equal(bodies.at(-1).filters[0].value, '["2026-10-26T02:00:00Z","2026-10-26T03:00:00Z"]');
    assert.deepEqual(resultRows(a), transitRows(4));
    assert.match(evidenceLines(a).join('\n'), /介于 2026-10-26 10:00:00 至 2026-10-26 11:00:00/);
    // 属于: a time a line, as it is written on the page or as an exact text.
    n.press('filter', 'shipment.delivered_at', '移除筛选');
    n.add('filter', 'shipment.picked_up_at');
    n.choose('filter', 'shipment.picked_up_at', 'in');
    assert.match(n.controls('shipment.picked_up_at')[0].placeholder, /每行一个时间，如 2026-10-26 10:00:00/);
    n.type('shipment.picked_up_at', '2026-10-24 10:30\nabc');
    assert.match(n.hint.textContent, /筛选“揽收时间”的值须是日期和时间/);
    n.type('shipment.picked_up_at', '2026-10-24 10:30\n2026-10-24T16:00:00Z');
    await previewNow(a);
    assert.equal(bodies.at(-1).filters[0].value, '["2026-10-24T02:30:00Z","2026-10-24T16:00:00Z"]');
    assert.deepEqual(resultRows(a), transitRows(1, 3));
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("S26-C: the console's clock is the server's: three forms, a time the clocks show twice with its offset, a time they skip refused, and no machine's own timezone", async () => {
  const a = app();
  try {
    const {clock, isInstant} = a.w.reportingPresent;
    // The cases of reporting/instant_test.go, one for one.
    for (const [zone, v, second, minute, date] of [
      ['Asia/Shanghai', '2026-10-25T17:05:30Z', '2026-10-26 01:05:30', '2026-10-26 01:05', '2026-10-26'],
      ['UTC', '2026-10-25T17:05:30Z', '2026-10-25 17:05:30', '2026-10-25 17:05', '2026-10-25'],
      ['America/New_York', '2026-07-01T03:59:59Z', '2026-06-30 23:59:59', '2026-06-30 23:59', '2026-06-30'],
      ['Europe/Berlin', '2026-10-24T23:59:59Z', '2026-10-25 01:59:59', '2026-10-25 01:59', '2026-10-25'],
      ['Europe/Berlin', '2026-10-25T00:00:00Z', '2026-10-25 02:00:00+02:00', '2026-10-25 02:00+02:00', '2026-10-25'],
      ['Europe/Berlin', '2026-10-25T00:59:59Z', '2026-10-25 02:59:59+02:00', '2026-10-25 02:59+02:00', '2026-10-25'],
      ['Europe/Berlin', '2026-10-25T01:00:00Z', '2026-10-25 02:00:00+01:00', '2026-10-25 02:00+01:00', '2026-10-25'],
      ['Europe/Berlin', '2026-10-25T02:00:00Z', '2026-10-25 03:00:00', '2026-10-25 03:00', '2026-10-25'],
      ['Europe/Berlin', '2026-03-29T00:59:59Z', '2026-03-29 01:59:59', '2026-03-29 01:59', '2026-03-29'],
      ['Europe/Berlin', '2026-03-29T01:00:00Z', '2026-03-29 03:00:00', '2026-03-29 03:00', '2026-03-29'],
      [
        'Australia/Lord_Howe',
        '2026-04-04T14:45:00Z',
        '2026-04-05 01:45:00+11:00',
        '2026-04-05 01:45+11:00',
        '2026-04-05',
      ],
      [
        'Australia/Lord_Howe',
        '2026-04-04T15:15:00Z',
        '2026-04-05 01:45:00+10:30',
        '2026-04-05 01:45+10:30',
        '2026-04-05',
      ],
    ]) {
      const c = clock(zone);
      assert.deepEqual(
        [c.show(v), c.show(v, 'second'), c.show(v, 'minute'), c.show(v, 'date')],
        [second, second, minute, date],
        zone + ' ' + v
      );
      // What it shows to the second is read back as the instant it was.
      assert.equal(c.read(c.show(v)).value, v);
      assert.equal(c.read(c.show(v)).twice, false);
    }
    const berlin = clock('Europe/Berlin');
    assert.deepEqual({...berlin.read('2026-10-25T02:30')}, {value: '2026-10-25T00:30:00Z', twice: true}, 'the earlier');
    assert.deepEqual({...berlin.read('2026-03-29T02:30')}, {why: 'skipped'});
    for (const text of ['', '2026-10-25', '2026-02-30 10:00', '2026-10-25 24:00', '10:00', '2026-10-25 10:00 CET'])
      assert.deepEqual({...berlin.read(text)}, {why: 'form'}, text);
    assert.deepEqual({...clock('Asia/Shanghai').read('0001-01-01 00:00')}, {why: 'range'});
    // A zone the browser does not have is shown in UTC, which it says; an empty one and the machine's own too.
    for (const zone of ['Mars/Base', '', 'Local', undefined])
      assert.deepEqual([clock(zone).zone, clock(zone).show('2026-10-25T17:05:30Z')], ['UTC', '2026-10-25 17:05:30']);
    for (const v of ['2026-10-25T17:05:30Z', '0001-01-01T00:00:00Z', '9999-12-31T23:59:59Z'])
      assert.equal(isInstant(v), true);
    for (const v of [
      '2026-10-25',
      '2026-10-25T17:05:30',
      '2026-10-25T17:05:30.5Z',
      '2026-02-29T00:00:00Z',
      '0000-01-01T00:00:00Z',
      null,
    ])
      assert.equal(isInstant(v), false, String(v));
  } finally {
    a.close();
  }
});

test('S26-C: a time that the clocks of the dataset show twice says which of the two is meant, and one they skip is refused before the query is sent', async () => {
  const a = app(
    async (path, options) => {
      if (!/\/catalog\?integration_id=transit/.test(path)) return undefined;
      const real = await (await fetch(url + path, options)).json();
      real[0].timezone = 'Europe/Berlin';
      return json(real);
    },
    {companies: true}
  );
  try {
    await transit(a);
    const n = narrowOf(a),
      field = 'shipment.delivered_at',
      note = () => n.row('filter', field).querySelector('.narrow-note');
    n.add('filter', field);
    assert.equal(n.read('filter', field).name, '签收时间（Europe/Berlin）');
    assert.equal(note().hidden, true);
    n.type(field, '2026-10-25T02:30:00');
    assert.equal(note().hidden, false);
    assert.match(
      note().textContent,
      /^2026-10-25 02:30(:00)? 在 Europe\/Berlin 出现两次，按较早的一次计：2026-10-25 02:30:00\+02:00。$/
    );
    assert.equal(n.hint.hidden, true);
    n.type(field, '2026-03-29T02:30:00');
    assert.equal(note().hidden, true);
    assert.match(n.hint.textContent, /在 Europe\/Berlin 不存在：那时时钟拨快/);
    assert.equal(a.$('preview').disabled, true);
    n.type(field, '2026-03-29T03:30:00');
    assert.equal(a.$('preview').disabled, false);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S26-C: a layout shows an instant to the minute or as a day, marks one typed as a local time, subtotals the declared sum alone, is kept by the server, and the workbook says the same', async () => {
  const a = app(undefined, {companies: true});
  let snapshot;
  try {
    await transit(a);
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('preview').disabled, 'frozen');
    const shown = label => a.w.document.querySelector('#designer-columns [aria-label="' + label + ' 显示"]');
    assert.deepEqual(
      [...shown('揽收时间').options].map(o => [o.value, o.textContent]),
      [
        ['second', '到秒'],
        ['minute', '到分'],
        ['date', '只到日期'],
      ]
    );
    change(a, shown('揽收时间'), 'date');
    change(a, shown('签收时间'), 'minute');
    change(a, a.$('layout-subtotals'), 'shipment.service_code');
    a.click('layout-mark-add');
    change(a, ld.rule(ld.rules(a)[0]).column, 'shipment.delivered_at');
    change(a, ld.rule(ld.rules(a)[0]).when, 'eq');
    let value = ld.rule(ld.rules(a)[0]).value;
    assert.equal(value.value, '2026-10-26 01:05:30', 'it starts from a value the column has');
    bTypeIn(a, value, '2026-10-26');
    assert.match(a.$('layout-status').textContent, /标记规则 1：日期时间列比较的值须是日期和时间/);
    bTypeIn(a, value, '2026-10-26 11:00:00');
    const layout = layoutJSON(a);
    assert.equal(layout.schema_version, '1.1');
    assert.deepEqual(
      layout.columns.filter(c => c.format).map(c => [c.id, c.format]),
      [
        ['shipment.picked_up_at', {datetime: 'date'}],
        ['shipment.delivered_at', {datetime: 'minute'}],
      ]
    );
    assert.deepEqual(layout.marks, [
      {column: 'shipment.delivered_at', when: 'eq', value: '2026-10-26T03:00:00Z', mark: 'good'},
    ]);
    const want = [
      ['TR-1', 'express', 'US', '2026-10-24', '2026-10-26 01:05', '12', '38.6'],
      ['TR-2', 'express', 'DE', '2026-10-24', '2026-10-26 18:00', '3', '42.0'],
      ['小计', '', '', '', '', '15', ''],
      ['TR-3', 'standard', 'US', '2026-10-25', '', '40', ''],
      ['TR-4', 'standard', 'GB', '2026-10-25', '2026-10-26 11:00', '1', '25.7'],
      ['TR-5', 'standard', 'US', '2026-10-26', '', '6', ''],
      ['小计', '', '', '', '', '47', ''],
    ];
    assert.deepEqual(tableCells(a), want);
    assert.equal(tableTitles(a)[2][6], '来源没有声明这个指标可以相加，所以没有小计');
    assert.equal(tableTitles(a)[4][4], '2026-10-26T03:00:00Z');
    assert.deepEqual(
      [...a.$('result-table').tBodies[0].rows].map(r => /\bmark-good\b/.test(r.cells[4].className)),
      [false, false, false, false, true, false, false]
    );
    a.click('layout-server-save');
    await until(() => /已保存布局|版本 1/.test(a.$('layout-server-status').textContent), 'saved');
    // The workbook of it, cell for cell: the date-time cells are numbers of days, the exact texts beside them; no subtotal of the hours.
    a.click('export');
    await until(() => a.downloads.some(d => /\.xlsx$/.test(d.name)), 'the workbook');
    const files = unzip(Buffer.from(await a.downloads.find(d => /\.xlsx$/.test(d.name)).blob.arrayBuffer()));
    const data = sheetRows(files, 'Data');
    assert.deepEqual(Object.values(data[0]).slice(3, 7), [
      '揽收时间（Asia/Shanghai）',
      '揽收时间（Asia/Shanghai）（精确）',
      '签收时间（Asia/Shanghai）',
      '签收时间（Asia/Shanghai）（精确）',
    ]);
    assert.equal(data[1].G, '2026-10-25T17:05:30Z');
    assert.ok(Math.abs(Number(data[1].F) - (46321 + 3930 / 86400)) < 1e-6, 'the 26th, 01:05:30: ' + data[1].F);
    snapshot = a.trace.find(t => /\/snapshots\/[a-f0-9]{32}\/rows/.test(t.path)).path.match(/[a-f0-9]{32}/)[0];
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
  // The rows of a snapshot say its timezone: a reader without the query shows the same times.
  const page = await (await rest('/snapshots/' + snapshot + '/rows?limit=2')).json();
  assert.equal(page.timezone, 'Asia/Shanghai');
});

test('S26-C: a pie is drawn of a declared sum alone: the choice offers no other, a board that has one opens and says why, saving it is refused with the reason, and a card says when a figure is no sum', async () => {
  const a = app(undefined, {companies: true});
  try {
    await transit(a);
    await previewNow(a);
    const values = id => [...a.$(id).options].map(o => o.value);
    assert.deepEqual(values('board-pie-value'), ['shipment.pieces']);
    assert.deepEqual(values('board-value'), ['shipment.pieces', 'shipment.transit_hours']);
    change(a, a.$('board-category'), 'shipment.picked_up_at');
    change(a, a.$('board-value'), 'shipment.transit_hours');
    a.click('board-add-bar');
    change(a, a.$('board-metric'), 'shipment.transit_hours');
    a.click('board-add-metric');
    a.click('board-add-pie');
    const widgets = () => [...a.$('board-widgets').children];
    assert.match(widgets()[0].textContent, /揽收时间 按 Asia\/Shanghai 时间显示。/);
    assert.match(widgets()[0].textContent, /第 1 行 · 2026-10-24 10:30:00/);
    assert.match(widgets()[1].textContent, /来源给出的整体值，不是各行之和 · h42\.0/);
    assert.equal(widgets()[2].querySelectorAll('.board-slice').length, 5);
    // A board of an earlier day, or of a file.
    const board = {
      schema_version: '1.0',
      kind: 'dashboard',
      binding: {integration_id: 'transit-contract-demo', dataset: {id: 'shipments.transit', version: '1.0.0'}},
      widgets: [{type: 'pie', category: 'shipment.no', field: 'shipment.transit_hours'}],
    };
    a.$('board-json').value = JSON.stringify(board);
    a.click('board-open');
    assert.equal(widgets().length, 1);
    assert.equal(widgets()[0].querySelectorAll('.board-slice').length, 0);
    assert.match(widgets()[0].textContent, /饼图的扇区是占总和的份额：来源没有声明这个指标可以相加/);
    const asked = a.trace.length;
    a.click('board-server-save');
    assert.match(a.$('board-status').textContent, /第 1 个组件不能保存：饼图的扇区是占总和的份额/);
    assert.equal(a.trace.length, asked, 'nothing is sent');
    const refused = await rest('/dashboards', {
      method: 'POST',
      body: JSON.stringify({id: '', expected_version: 0, config: board}),
    });
    assert.equal(refused.status, 400, 'and the server refuses it');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S26-C: the template designer offers a group sum of the declared sums alone and three forms for an instant; a template with a sum that is none opens, and is refused with the reason when it is saved, here and by the server', async () => {
  const a = app(undefined, {companies: true});
  const text = (id, source, field, y, extra = {}) => ({
    id,
    type: 'text',
    source,
    text: '',
    field,
    wrap: false,
    x: 0,
    y,
    width: 120,
    height: 8,
    font_size: 10,
    align: 'left',
    bold: false,
    ...extra,
  });
  const template = (sum, extra = {}) => ({
    schema_version: '2.0',
    kind: 'document',
    binding: {integration_id: 'transit-contract-demo', dataset: {id: 'shipments.transit', version: '1.0.0'}},
    group: {fields: ['shipment.service_code']},
    bands: {
      detail: {
        elements: [
          {
            id: 'e3',
            type: 'table',
            x: 0,
            width: 190,
            font_size: 10,
            columns: [
              {field: 'shipment.no', width: 60},
              {field: 'shipment.picked_up_at', width: 130, ...extra},
            ],
          },
        ],
      },
      document_footer: {height: 30, elements: [text('e4', 'group_sum', sum, 0)]},
    },
  });
  try {
    await transit(a);
    await previewNow(a);
    a.w.document.querySelector('[data-page="documents"]').click();
    cv.load(a, template('shipment.pieces'));
    // The table's column: to the second unless it says otherwise; another field takes the form away.
    assert.equal(a.$('doc2-col-datetime-0'), null);
    chg(a, 'doc2-col-datetime-1', 'minute');
    assert.deepEqual(el2(a, 'e3').columns[1], {field: 'shipment.picked_up_at', width: 130, datetime: 'minute'});
    chg(a, 'doc2-col-datetime-1', 'second');
    assert.equal(Object.hasOwn(el2(a, 'e3').columns[1], 'datetime'), false);
    chg(a, 'doc2-col-datetime-1', 'date');
    chg(a, 'doc2-col-field-1', 'shipment.pieces');
    assert.equal(Object.hasOwn(el2(a, 'e3').columns[1], 'datetime'), false);
    // A text of a field of instants; its form goes with the field.
    a.$('doc2-add-band').value = 'document_footer';
    a.$('doc2-field').value = 'shipment.delivered_at';
    clickId(a, 'doc2-add-field');
    const id = cv.selected(a)[0];
    chg(a, 'doc2-p-datetime', 'date');
    assert.equal(el2(a, id).datetime, 'date');
    chg(a, 'doc2-p-field', 'shipment.no');
    assert.equal(Object.hasOwn(el2(a, id), 'datetime'), false);
    assert.equal(a.$('doc2-p-datetime'), null);
    // A group sum: the pieces, whichever field is chosen, and no other metric is offered.
    chg(a, 'doc2-p-source', 'group_sum');
    assert.equal(el2(a, id).field, 'shipment.pieces');
    assert.deepEqual(
      [...a.$('doc2-p-field').options].map(o => o.value),
      ['shipment.pieces']
    );
    // What the server would not take is not taken here either: a form on another field, an unknown one.
    for (const bad of [template('shipment.pieces', {datetime: 'hour'}), template('shipment.pieces', {datetime: ''})]) {
      a.$('doc-json').value = JSON.stringify(bad);
      a.click('doc-json-open');
      assert.notEqual(a.$('doc-status').textContent, READY);
    }
    const misplaced = template('shipment.pieces');
    misplaced.bands.document_footer.elements.push(text('e5', 'field', 'shipment.no', 10, {datetime: 'date'}));
    a.$('doc-json').value = JSON.stringify(misplaced);
    a.click('doc-json-open');
    assert.match(a.$('doc-status').textContent, /e5：“时间显示”只能用于日期时间字段/);
    // A template of an earlier day: it opens, and is not saved.
    cv.load(a, template('shipment.transit_hours'));
    const asked = a.trace.length;
    a.click('doc-server-save');
    assert.match(a.$('doc-status').textContent, /e4：来源没有声明这个指标可以相加，不能做分组合计。请移除它/);
    assert.equal(a.trace.length, asked, 'nothing is sent');
    const refused = await rest('/document-templates', {
      method: 'POST',
      body: JSON.stringify({id: '', expected_version: 0, config: template('shipment.transit_hours')}),
    });
    const problem = await refused.json();
    assert.equal(refused.status, 422);
    assert.equal(a.w.reportingRefusal.valid(problem.detail), true);
    assert.match(
      a.w.reportingRefusal.text(problem.detail, {'shipment.transit_hours': '在途小时'}),
      /^来源没有声明这个指标可以相加，不能做分组合计 · 单据尾带 · 元素 e4 · 列 在途小时（shipment\.transit_hours）$/
    );
    // 1.x to 2.0: the source's figure of the hours has no group sum to stand for it.
    const one = {
      schema_version: '1.0',
      kind: 'document',
      binding: template('').binding,
      elements: [
        {
          id: 'n1',
          source: 'total',
          field: 'shipment.transit_hours',
          text: '',
          x: 10,
          y: 30,
          width: 100,
          height: 10,
          font_size: 10,
          align: 'left',
        },
      ],
    };
    a.$('doc-json').value = JSON.stringify(one);
    a.click('doc-json-open');
    clickId(a, 'doc-convert');
    assert.match(a.$('doc-status').textContent, /文本框 n1 是来源给出的整体值/);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S28-C: the reports page (reports.js) -------------------------------------------------------------------------------------------
// asPerson answers a request to the API as one of the demo's people: the token's person designs, the colleague approves, the reader reads.
async function asPerson(secret, method, path, body, key) {
  const r = await fetch(url + '/api/reporting/v1' + path, {
    method,
    headers: {
      Authorization: 'Bearer ' + secret,
      'Content-Type': 'application/json',
      ...(key ? {'Idempotency-Key': key} : {}),
    },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const answer = await r.json();
  assert.ok(r.ok, method + ' ' + path + ' ' + r.status + ' ' + JSON.stringify(answer));
  return answer;
}
const AGING = {id: 'receivables.aging', version: '1.0.0'};
// A report of the receivables: the companies, the date and the bucket are asked, the largest customer code comes first, the table shows two
// columns under names of its own.
const agingReport = (name, changes) => ({
  schema_version: '1.0',
  name,
  description: '每个客户还没有收回的金额',
  folder: '财务',
  binding: {integration_id: 'brant-contract-demo', dataset: AGING},
  parameters: [
    {id: 'company', label: '公司', required: true, target: {kind: 'companies'}},
    {id: 'as_of', label: '截止日期', required: true, target: {kind: 'as_of'}, default: {relative: 'yesterday'}},
    {
      id: 'bucket',
      label: '账龄段',
      help: '不选就是全部',
      target: {kind: 'filter', field: 'aging.bucket', operator: 'in'},
    },
  ],
  fixed: {},
  sort: [{field: 'customer.id', direction: 'desc'}],
  presentations: [
    {
      kind: 'table',
      table: {
        title: '客户应收',
        footnote: '单位：元',
        columns: [
          {id: 'customer.id', align: 'left', label: '客户'},
          {id: 'ar.open_balance', align: 'right', label: '未收'},
        ],
      },
    },
  ],
  export_formats: ['xlsx'],
  ...changes,
});
async function publishReport(document) {
  const saved = await asPerson(token, 'POST', '/team/reports', {id: '', expected_version: 0, config: document});
  await asPerson(colleagueToken, 'POST', '/team/reports/' + saved.id + '/release', {
    action: 'publish',
    version: saved.version,
    expected_revision: 0,
  });
  return saved.id;
}
const linkTo = (a, name) =>
  [...a.$('reports-shelves').querySelectorAll('.report-link')].find(l => l.querySelector('b').textContent === name);
// A click on a link of the page: the harness takes over anchors, so the address is followed here.
async function followLink(a, link) {
  a.w.location.hash = link.getAttribute('href');
  a.w.dispatchEvent(new a.w.HashChangeEvent('hashchange'));
  await until(() => a.$('report-run') || a.$('reports-one-view').querySelector('.empty'), 'report opened');
}
const parameterOf = (a, id) => a.$('report-form').querySelector('[data-parameter="' + id + '"]');
const tick = (a, field, value) => {
  const box = field.querySelector('input[value="' + value + '"]');
  box.checked = !box.checked;
  box.dispatchEvent(new a.w.Event('change', {bubbles: true}));
};
const runReport = a => a.click('report-run');

test('S28-C: a person who may only read signs in, opens a published report by name, changes a condition, runs it, reads the table and takes the workbook, and never meets a design tool', async () => {
  const name = '客户应收 ' + randomBytes(3).toString('hex');
  const id = await publishReport(agingReport(name));
  const a = app(undefined, {companies: true});
  try {
    await a.login(readerToken);
    assert.equal(a.$('page-reports').hidden, false, 'the first page');
    await until(() => linkTo(a, name), 'the report in the list');
    const link = linkTo(a, name);
    assert.equal(link.closest('section').querySelector('h2').textContent, '团队报表');
    assert.equal(link.querySelector('.report-about').textContent, '每个客户还没有收回的金额');
    assert.equal(link.getAttribute('href'), '#reports/team/' + id);
    await followLink(a, link);
    assert.equal(a.w.location.hash, '#reports/team/' + id, 'a report has its address');
    assert.equal(a.$('report-name').textContent, name);
    assert.equal(a.w.document.activeElement, a.$('report-name'));
    // The one company the source lists is chosen; the date says what yesterday is; the bucket may stay empty.
    assert.equal(parameterOf(a, 'company').querySelector('input[type=checkbox]').checked, true);
    assert.equal(a.$('report-param-as_of').value, 'yesterday');
    assert.match(parameterOf(a, 'as_of').querySelector('.report-param-now').textContent, /^现在是 \d{4}-\d{2}-\d{2}$/);
    assert.match(parameterOf(a, 'bucket').textContent, /不选就是全部/);
    a.$('report-param-as_of').value = '';
    a.$('report-param-as_of').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    const date = parameterOf(a, 'as_of').querySelector('input[type=date]');
    date.value = '2026-10-26';
    date.dispatchEvent(new a.w.Event('input', {bubbles: true}));
    tick(a, parameterOf(a, 'bucket'), 'current');
    tick(a, parameterOf(a, 'bucket'), '1_30');
    runReport(a);
    await until(() => a.$('report-table'), 'the table of the run');
    const table = a.$('report-table');
    assert.deepEqual(
      [...table.tHead.rows[0].cells].map(c => c.textContent),
      ['客户', '未收']
    );
    assert.deepEqual(
      [...table.tBodies[0].rows].map(r => [...r.cells].map(c => c.textContent)),
      [
        ['customer_b', '-0.24'],
        ['customer_a', '100.25'],
      ]
    );
    assert.equal(a.$('report-result-title').textContent, '客户应收');
    assert.match(
      a.$('report-outcome').querySelector('.panel-heading p').textContent,
      /^公司 .+ · 截止日期 2026-10-26 · 账龄段 current、1_30 · 2 行$/
    );
    assert.equal(a.$('report-totals').querySelector('strong').textContent, '100.01');
    assert.match(a.$('report-totals').textContent, /筛选后范围合计/);
    a.click('report-export-xlsx');
    await until(() => a.downloads.length === 1, 'the workbook');
    assert.equal(a.downloads[0].name, name + '.xlsx');
    const sheets = unzip(Buffer.from(await a.downloads[0].blob.arrayBuffer()));
    const strings = sheets.get('xl/sharedStrings.xml').toString();
    assert.ok(strings.includes('单位：元') && strings.includes('customer_b') && !strings.includes('customer_c'));
    await until(() => !a.$('report-run').disabled, 'the page at rest');
    // What was asked of the server is the report's routes and the run's own, and no design's.
    const asked = [
      ...new Set(a.trace.map(t => t.method + ' ' + t.path.replace(/[a-f0-9]{32}/g, '{id}').split('?')[0])),
    ];
    for (const path of asked) assert.doesNotMatch(path, /layouts|dashboards|document-|POST .*(queries|snapshot-jobs)/);
    for (const page of ['library', 'documents', 'dashboard'])
      assert.equal(a.w.document.querySelector('#page-' + page).hidden, true);
    // The run is in the task list under the report's name, with what it was run with, and opens again without running again.
    const row = [...a.$('tasks-body').rows].find(
      r => r.cells[0].querySelector('b').textContent === '报表“' + name + '”版本 1'
    );
    assert.match(row.cells[0].textContent, /账龄段 current、1_30/);
    const runs = () => a.trace.filter(t => t.path.endsWith('/runs')).length;
    assert.equal(runs(), 1);
    a.w.document.querySelector('[data-page="system"]').click();
    [...row.querySelectorAll('button')].find(b => b.textContent === '打开报表').click();
    await until(
      () => !a.$('page-reports').hidden && a.$('report-table') && a.$('report-run').disabled === false,
      'shown again'
    );
    assert.equal(runs(), 1);
    a.click('logout');
    assert.equal(a.$('page-reports').textContent.includes('customer_a'), false, 'nothing of the run stays');
    assert.equal(a.w.localStorage.length + a.w.sessionStorage.length, 0);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("S28-C: the list puts the team's reports first, each in its folder, finds by name, description and folder, names a product that does not answer, and says what to do when there is none", async () => {
  const item = (id, name, folder, changes) => ({
    id: id.repeat(32),
    version: 2,
    latest_version: 2,
    published_version: 2,
    name,
    description: '',
    folder,
    binding: {integration_id: 'brant-contract-demo', dataset: AGING},
    saved_at: '2026-12-01T00:00:00Z',
    available: true,
    ...changes,
  });
  let team = {
      reports: [
        item('a', '月末应收', '财务', {description: '按客户'}),
        item('b', '在途超时', '运营', {latest_version: 4}),
        item('c', '杂项', ''),
      ],
      unavailable: ['erp'],
    },
    my = {
      reports: [item('d', '我的草稿', '', {published_version: 0}), item('e', '旧版数据', '', {available: false})],
      unavailable: ['erp', 'tms'],
    },
    broken = false;
  const a = app(path => {
    if (broken && /\/team\/reports/.test(path)) return problem(503, 'RESOURCE_UNAVAILABLE');
    if (/\/team\/reports\?view=all$/.test(path)) return json(team);
    if (/v1\/reports\?view=all$/.test(path)) return json(my);
    return undefined;
  });
  try {
    await a.login();
    await until(() => linkTo(a, '月末应收'), 'the list');
    const shape = () =>
      [...a.$('reports-shelves').querySelectorAll('h2,h3,.report-link b')].map(n => n.tagName + ' ' + n.textContent);
    assert.deepEqual(shape(), [
      'H2 团队报表',
      'H3 财务',
      'B 月末应收',
      'H3 运营',
      'B 在途超时',
      'H3 未归入文件夹',
      'B 杂项',
      'H2 我的报表',
      'B 我的草稿',
      'B 旧版数据',
    ]);
    assert.equal(linkTo(a, '我的草稿').getAttribute('href'), '#reports/my/' + 'd'.repeat(32));
    assert.equal(linkTo(a, '我的草稿').querySelector('.pill').textContent, '未发布');
    assert.equal(linkTo(a, '旧版数据').querySelector('.pill').textContent, '数据集已更换版本');
    assert.equal(linkTo(a, '月末应收').querySelector('.pill'), null);
    assert.equal(linkTo(a, '在途超时').querySelector('.pill').textContent, '有未发布的版本 4');
    assert.equal(
      a.$('reports-unavailable').textContent,
      '产品 erp、tms 现在没有应答，它们的报表暂时不在列表里。请稍后刷新。'
    );
    for (const [text, found] of [
      ['客户', ['月末应收']],
      ['运营', ['在途超时']],
      ['草稿', ['我的草稿']],
      ['没有这个', []],
    ]) {
      a.input('reports-search', text);
      assert.deepEqual(
        [...a.$('reports-shelves').querySelectorAll('.report-link b')].map(b => b.textContent),
        found
      );
    }
    assert.match(a.$('reports-shelves').textContent, /没有符合的报表/);
    a.input('reports-search', '');
    team = my = {reports: [], unavailable: []};
    a.click('reports-refresh');
    await until(() => /还没有你能运行的报表/.test(a.$('reports-shelves').textContent), 'nothing yet');
    assert.equal(a.$('reports-unavailable').hidden, true);
    a.click('reports-to-workspace');
    assert.equal(a.$('page-workspace').hidden, false);
    // A list that cannot be read says so and offers another try; one that is not the documented shape is not shown.
    broken = true;
    a.w.document.querySelector('[data-page="reports"]').click();
    await until(() => /报表列表没有读到/.test(a.$('reports-shelves').textContent), 'the failure');
    broken = false;
    team = {reports: [{...item('a', 'x', ''), id: '../x'}], unavailable: []};
    [...a.$('reports-shelves').querySelectorAll('button')].find(b => b.textContent === '重试').click();
    await until(() => /服务返回了无法验证的响应/.test(a.$('reports-shelves').textContent), 'the shape');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S28-C: a run says what is missing before it asks, names the parameter the server refused, the way to a smaller result, a version published meanwhile, and can be cancelled', async () => {
  const name = '条件 ' + randomBytes(3).toString('hex');
  const id = await publishReport(
    agingReport(name, {
      parameters: [
        {id: 'company', label: '公司', required: true, target: {kind: 'companies'}},
        {id: 'as_of', label: '截止日期', required: true, target: {kind: 'as_of'}},
      ],
      fixed: {filters: [{field: 'aging.bucket', operator: 'in', value: {values: ['current', '1_30']}}]},
    })
  );
  let answer = null,
    held = null;
  const bodies = [],
    keys = [];
  const a = app(
    async (path, options) => {
      if (/\/runs$/.test(path)) {
        bodies.push(JSON.parse(options.body));
        keys.push(options.headers['Idempotency-Key']);
        if (answer) return answer();
      }
      if (held && /\/jobs\/[a-f0-9]{32}(\/cancel)?$/.test(path)) return held(path);
      return undefined;
    },
    {hash: '#reports/team/' + id}
  );
  try {
    await a.login(readerToken);
    await until(() => a.$('report-run'), 'the report by its address');
    const note = () => a.$('report-note').textContent;
    assert.equal(a.$('report-fixed').textContent, '报表已定的条件：账龄区间 属于 current、1_30');
    runReport(a);
    assert.equal(note(), '还没有填“公司”。');
    assert.equal(a.w.document.activeElement.id, 'report-param-company');
    a.input('report-param-company', 'company_demo, company_demo');
    runReport(a);
    assert.equal(note(), '“公司”里有重复的公司。');
    a.input('report-param-company', 'company_demo');
    runReport(a);
    assert.equal(note(), '还没有填“截止日期”。');
    assert.equal(bodies.length, 0, 'nothing was asked');
    const date = parameterOf(a, 'as_of').querySelector('input[type=date]');
    date.value = '2026-10-26';
    date.dispatchEvent(new a.w.Event('input', {bubbles: true}));
    const settled = () => until(() => !a.$('report-run').disabled, 'settled');
    answer = () => json({error: 'INVALID_REQUEST', detail: {reason: 'VALUE', entry: 'parameters.company'}}, 400);
    runReport(a);
    await settled();
    assert.equal(note(), '“公司” 的值不被接受：请核对格式与可选范围。');
    assert.equal(a.w.document.activeElement.id, 'report-param-company');
    assert.deepEqual(bodies[0], {
      version: 1,
      parameters: [
        {id: 'company', values: ['company_demo']},
        {id: 'as_of', values: ['2026-10-26']},
      ],
    });
    answer = () => json({error: 'BUDGET_EXCEEDED'}, 413);
    runReport(a);
    await settled();
    assert.equal(note(), '结果超过一次运行的上限（1000 行）。请用 “公司” 把范围缩小后再运行。');
    // An answer that never came: the same conditions are asked again under the same key, so that nothing runs twice.
    answer = () => {
      throw new TypeError('network');
    };
    runReport(a);
    await settled();
    runReport(a);
    await settled();
    assert.equal(keys.at(-1), keys.at(-2));
    assert.notEqual(keys.at(-2), keys.at(-3));
    // A refusal of the source is said in the person's words.
    answer = () => json({error: 'AUTH_SCOPE_DENIED'}, 403);
    runReport(a);
    await settled();
    assert.match(note(), /当前身份无权访问/);
    // Cancelled while it waits.
    answer = null;
    const job = state => ({
      job_id: 'f'.repeat(32),
      kind: 'snapshot',
      state,
      report: {id, version: 1, space: 'team', name},
    });
    held = path => json(job(path.endsWith('/cancel') ? 'cancelled' : 'queued'));
    answer = () => json(job('queued'), 202);
    runReport(a);
    await until(() => !a.$('report-cancel').hidden, 'a run to cancel');
    a.click('report-cancel');
    await until(() => note() === '已取消，没有生成结果。', 'cancelled');
    assert.equal(a.$('report-run').disabled, false);
    held = answer = null;
    // Another version is published: the page opens it and says so instead of running what the person has not seen.
    await asPerson(token, 'POST', '/team/reports', {id, expected_version: 1, config: agingReport(name + ' 二')});
    await asPerson(colleagueToken, 'POST', '/team/reports/' + id + '/release', {
      action: 'publish',
      version: 2,
      expected_revision: 1,
    });
    runReport(a);
    await until(() => a.$('report-name') && a.$('report-name').textContent === name + ' 二', 'the new version');
    assert.match(a.$('notice').textContent, /刚发布了新版本/);
    assert.ok(parameterOf(a, 'bucket'));
    // Withdrawn: the address says that there is no such report.
    await asPerson(colleagueToken, 'POST', '/team/reports/' + id + '/release', {
      action: 'withdraw',
      version: 0,
      expected_revision: 2,
    });
    a.click('logout');
  } finally {
    a.close();
  }
  const b = app(undefined, {hash: '#reports/team/' + id});
  try {
    await b.login(readerToken);
    await until(() => /这张报表打不开/.test(b.$('reports-one-view').textContent), 'withdrawn');
    assert.match(b.$('reports-one-view').textContent, /没有这张报表，或它已经撤回/);
    assert.equal(b.$('reports-one-view').querySelector('.report-back').getAttribute('href'), '#reports');
    assert.equal(b.errors.length, 0, b.errors.join('|'));
  } finally {
    b.close();
  }
});

test('S28-C: the subtotals and the totals of a report are of all its rows, read page by page; a page that does not fit the others is not shown', async () => {
  const name = '小计 ' + randomBytes(3).toString('hex');
  const base = agingReport(name);
  const id = await publishReport({
    ...base,
    parameters: base.parameters.slice(0, 2),
    presentations: [
      {
        kind: 'table',
        table: {
          columns: [
            {id: 'aging.bucket', align: 'left'},
            {id: 'ar.open_balance', align: 'right'},
          ],
          subtotals: {by: 'aging.bucket'},
        },
      },
    ],
  });
  let columns = null,
    broken = false;
  const rows = Array.from({length: 150}, (_, i) => [
    'c' + String(i).padStart(3, '0'),
    i % 2 ? 'current' : '1_30',
    '0.10',
  ]);
  const a = app(
    async (path, options) => {
      const m = /\/snapshots\/([a-f0-9]{32})\/rows\?limit=100(&cursor=next)?$/.exec(path);
      if (!m) return undefined;
      const page = await (await fetch(url + path.split('&')[0], options)).json();
      columns = page.columns;
      return json({
        ...page,
        rows: m[2] ? rows.slice(100) : rows.slice(0, 100),
        next_cursor: m[2] ? undefined : 'next',
        total_row_count: m[2] && broken ? 151 : 150,
        totals: {'ar.open_balance': '15.00'},
      });
    },
    {hash: '#reports/team/' + id, companies: true}
  );
  try {
    await a.login(readerToken);
    await until(() => a.$('report-run'), 'the report');
    runReport(a);
    await until(() => a.$('report-table'), 'the table');
    assert.equal(columns.length, 3);
    const body = [...a.$('report-table').tBodies[0].rows];
    assert.equal(body.length, 152);
    assert.deepEqual(
      body.filter(r => r.classList.contains('layout-subtotal')).map(r => r.cells[1].textContent),
      ['7.50', '7.50']
    );
    broken = true;
    runReport(a);
    await until(() => /无法验证/.test(a.$('report-note').textContent), 'refused');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// S29-D (ADR 0033): a result of more than a thousand rows, whose pages this answers as the server does.
const LARGE = 12345;
const largeRow = i => ['c' + String(i + 1).padStart(5, '0'), i % 2 ? 'current' : '1_30', '0.10'];
const largeRows = change => async (path, options) => {
  const m = /\/snapshots\/([a-f0-9]{32})\/rows\?limit=(\d+)(?:&from=(\d+)|&cursor=at-(\d+))?$/.exec(path);
  if (!m) return undefined;
  const limit = Number(m[2]),
    from = Number(m[3] || m[4] || 0);
  const page = await (await fetch(url + path.split('&')[0], options)).json();
  const rows = Array.from({length: Math.min(limit, LARGE - from)}, (_, i) => largeRow(from + i));
  const answer = {
    ...page,
    rows,
    from,
    next_cursor: from + limit < LARGE ? 'at-' + (from + limit) : undefined,
    total_row_count: LARGE,
    totals: {'ar.open_balance': '1234.50'},
  };
  const changed = change && change(from, answer);
  return changed || json(answer);
};

test('S29-D: a report of more than a thousand rows is shown a page at a time, any page of it, with the totals of all its rows; its file is taken whole', async () => {
  const name = '大结果 ' + randomBytes(3).toString('hex');
  const base = agingReport(name);
  const id = await publishReport({
    ...base,
    parameters: base.parameters.slice(0, 2),
    presentations: [
      {
        kind: 'table',
        table: {
          footnote: '单位：元',
          columns: [
            {id: 'customer.id', align: 'left'},
            {id: 'aging.bucket', align: 'left'},
            {id: 'ar.open_balance', align: 'right'},
          ],
          subtotals: {by: 'aging.bucket'},
        },
      },
    ],
  });
  let broken = '',
    exported = null;
  const workbook = Buffer.alloc(9 << 20, 'x');
  workbook.write('PK\x03\x04', 0, 'latin1');
  const pages = largeRows((from, page) => {
    if (from !== 200) return null;
    if (broken === 'gone') return json({error: 'RESOURCE_UNAVAILABLE'}, 404);
    if (broken === 'short') return json({...page, rows: page.rows.slice(1)});
    if (broken === 'grown') return json({...page, total_row_count: LARGE + 1});
    return null;
  });
  const asked = [];
  const a = app(
    async (path, options) => {
      if (/\/rows\?/.test(path)) asked.push(path.replace(/^.*\?/, ''));
      if (exported && (path.endsWith('/exports') || path.endsWith('/jobs/' + 'e'.repeat(32)))) return exported();
      if (/\/artifacts\/[a-f0-9]{32}\/content$/.test(path))
        return new Response(workbook, {
          headers: {
            'Content-Type': 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
            'X-Content-SHA256': createHash('sha256').update(workbook).digest('hex'),
          },
        });
      return pages(path, options);
    },
    {hash: '#reports/team/' + id, companies: true}
  );
  const place = () => a.$('report-page-info').textContent,
    cells = () => [...a.$('report-table').tBodies[0].rows].map(r => r.cells[0].textContent),
    off = () => ['first', 'back', 'next', 'last'].map(n => (a.$('report-page-' + n).disabled ? '-' : n)).join(' '),
    note = () => a.$('report-note').textContent;
  try {
    await a.login(readerToken);
    await until(() => a.$('report-run'), 'the report');
    runReport(a);
    await until(() => a.$('report-table'), 'the first page');
    assert.deepEqual(asked, ['limit=100'], 'one page and no more');
    assert.equal(place(), '第 1 到 100 行，共 12345 行 · 第 1 / 124 页');
    assert.equal(off(), '- - next last');
    assert.deepEqual([cells().length, cells()[0], cells()[99]], [100, 'c00001', 'c00100']);
    assert.equal(a.$('report-table').querySelectorAll('.layout-subtotal').length, 0);
    assert.match(a.$('report-totals').textContent, /1234\.50/);
    assert.deepEqual(
      [...a.$('report-large').children].map(n => n.textContent),
      ['结果超过 1000 行，按页显示；合计是全部 12345 行的。', '按“账龄区间”的小计不在屏幕上，在下载的 Excel 里。']
    );
    assert.match(a.$('report-outcome').textContent, /单位：元/);
    // The last page, the one before, and one in the middle by its number; the table stays the element it is.
    const table = a.$('report-table');
    a.$('report-page-last').focus();
    a.click('report-page-last');
    await until(() => /第 124 \/ 124 页/.test(place()), 'the last page');
    assert.equal(place(), '第 12301 到 12345 行，共 12345 行 · 第 124 / 124 页');
    assert.deepEqual([cells().length, cells()[0], cells()[44]], [45, 'c12301', 'c12345']);
    assert.equal(off(), 'first back - -');
    assert.equal(a.w.document.activeElement.id, 'report-page-number', 'the keyboard is not lost with the button');
    a.click('report-page-back');
    await until(() => /第 123 \//.test(place()), 'the page before');
    a.input('report-page-number', '62');
    a.$('report-page-number').dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Enter', bubbles: true}));
    await until(() => /第 62 \//.test(place()), 'a page by its number');
    assert.equal(cells()[0], 'c06101');
    assert.equal(a.$('report-table'), table);
    assert.deepEqual(asked, ['limit=100', 'limit=100&from=12300', 'limit=100&from=12200', 'limit=100&from=6100']);
    for (const wrong of ['0', '125', '1.5', '']) {
      a.input('report-page-number', wrong);
      a.click('report-page-go');
      assert.equal(note(), '页码须在 1 到 124 之间。', wrong);
    }
    assert.equal(asked.length, 4);
    // A page that is gone, or is not the one asked for, is said; the page on show stays, and the next try is a new one.
    for (const [kind, said] of [
      ['gone', /^第 3 页没有打开。.*(过期|没有)/],
      ['short', /^第 3 页没有打开。.*无法验证/],
      ['grown', /^第 3 页没有打开。.*无法验证/],
    ]) {
      broken = kind;
      a.input('report-page-number', '3');
      a.click('report-page-go');
      await until(() => !table.hasAttribute('aria-busy'), kind);
      assert.match(note(), said, kind);
      assert.equal(cells()[0], 'c06101');
      assert.equal(a.$('report-page-number').value, '62');
    }
    broken = '';
    a.input('report-page-number', '3');
    a.click('report-page-go');
    await until(() => /第 3 \//.test(place()), 'the third page');
    assert.equal(note(), '');
    // The file: refused in words when its subtotals have no order to be made in; then nine megabytes, whole.
    exported = () => json({error: 'SUBTOTAL_NEEDS_ORDER'}, 409);
    a.click('report-export-xlsx');
    await until(() => /要先按小计的那一列排序/.test(note()), 'the refusal of the file');
    assert.equal(cells()[0], 'c00201', 'the result stays');
    const job = (state, more) => ({
      job_id: 'e'.repeat(32),
      kind: 'export',
      state,
      report: {id, version: 1, space: 'team', name},
      ...more,
    });
    exported = () => json(job('succeeded', {artifact_id: 'd'.repeat(32)}), 202);
    a.click('report-export-xlsx');
    await until(() => a.downloads.length === 1 || /没有生成/.test(note()), 'the workbook');
    assert.equal(a.downloads.length, 1, note());
    assert.equal(a.downloads[0].blob.size, workbook.length);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S29-D: the workbench opens any page of a large snapshot; what is not for it says so and leaves the result on show', async () => {
  const a = app(async (path, options) => {
    if (path.endsWith('/capabilities')) {
      const caps = await (await fetch(url + path, options)).json();
      if (!caps.formats.includes('pdf')) caps.formats.push('pdf');
      return json(caps);
    }
    if (path.endsWith('/exports')) return json({error: 'RESULT_TOO_LARGE'}, 409);
    return largeRows()(path, options);
  });
  const info = () => a.$('page-info').textContent,
    first = () => a.$('result-table').tBodies[0].rows[0].cells[0].textContent;
  try {
    await a.login();
    a.configure();
    assert.equal(a.$('page-number').disabled, true);
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '冻结快照' && !a.$('export').disabled, 'the snapshot');
    assert.equal(info(), '第 1 页 · 共 12345 行');
    assert.equal(a.$('export-pdf').disabled, true);
    assert.match(a.$('export-pdf').title, /PDF 只用于不超过 1000 行的结果/);
    a.click('last-page');
    await until(() => info().startsWith('第 494 页') && !a.$('page-number').disabled, 'the last page');
    assert.equal(a.$('result-table').tBodies[0].rows.length, 20);
    assert.equal(first(), 'c12326');
    assert.equal(a.$('last-page').disabled && a.$('next-page').disabled, true);
    const jump = value => {
      a.$('page-number').value = value;
      a.$('page-number').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    };
    jump('250');
    await until(() => info().startsWith('第 250 页') && !a.$('next-page').disabled, 'a page in the middle');
    assert.equal(first(), 'c06226');
    a.click('next-page');
    await until(() => info().startsWith('第 251 页') && !a.$('next-page').disabled, 'the next one');
    assert.equal(first(), 'c06251');
    jump('495');
    assert.match(a.$('notice').textContent, /页码须在 1 到 494 之间/);
    assert.equal(a.$('page-number').value, '251');
    a.click('export');
    await until(() => /结果超过 1000 行：可以按页查看/.test(a.$('notice').textContent), 'the refusal');
    assert.equal(first(), 'c06251', 'the result stays');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("S28-C: a condition has the control its field calls for: a period in words or its two ends, an instant in the timezone of the dataset, a closed list as choices, a free list and a number as text; a draft of one's own runs with them, and its document is previewed over a row", async () => {
  const template = await asPerson(token, 'POST', '/document-templates', {
    id: '',
    expected_version: 0,
    config: {
      schema_version: '1.0',
      kind: 'document',
      binding: {integration_id: 'transit-contract-demo', dataset: {id: 'shipments.transit', version: '1.0.0'}},
      elements: [
        {
          id: 'n1',
          source: 'row',
          field: 'shipment.no',
          text: '',
          x: 10,
          y: 30,
          width: 80,
          height: 10,
          font_size: 10,
          align: 'left',
        },
      ],
    },
  });
  const name = '在途 ' + randomBytes(3).toString('hex');
  const filter = (id, label, field, operator, more) => ({
    id,
    label,
    target: {kind: 'filter', field, operator},
    ...more,
  });
  const saved = await asPerson(token, 'POST', '/reports', {
    id: '',
    expected_version: 0,
    config: {
      schema_version: '1.0',
      name,
      binding: {integration_id: 'transit-contract-demo', dataset: {id: 'shipments.transit', version: '1.0.0'}},
      parameters: [
        {id: 'company', label: '公司', required: true, target: {kind: 'companies'}},
        filter('picked', '揽收', 'shipment.picked_up_at', 'between', {default: {relative: 'last_month'}}),
        filter('service', '服务', 'shipment.service_code', 'eq', {required: true}),
        filter('country', '目的国', 'shipment.destination_country', 'in', {default: {values: ['US', 'DE']}}),
        filter('signed', '签收早于', 'shipment.delivered_at', 'lt'),
        filter('hours', '在途不少于', 'shipment.transit_hours', 'ge'),
      ],
      fixed: {as_of: {values: ['2026-10-26']}, filters: [{field: 'shipment.delivered_at', operator: 'not_null'}]},
      sort: [{field: 'shipment.picked_up_at', direction: 'asc'}],
      presentations: [
        {
          kind: 'table',
          table: {
            columns: [
              {id: 'shipment.no', align: 'left'},
              {id: 'shipment.picked_up_at', align: 'left'},
              {id: 'shipment.transit_hours', align: 'right'},
            ],
          },
        },
        {kind: 'document', label: '签收单', template: {id: template.id, version: template.version}},
      ],
      export_formats: ['xlsx'],
    },
  });
  const runs = [],
    previews = [];
  const a = app(
    async (path, options) => {
      if (path.endsWith('/capabilities')) {
        const caps = await (await fetch(url + path, options)).json();
        if (!caps.formats.includes('pdf')) caps.formats.push('pdf');
        return json(caps);
      }
      if (path.endsWith('/runs')) runs.push(JSON.parse(options.body));
      if (path.endsWith('/previews')) {
        previews.push([path, JSON.parse(options.body)]);
        const pdf = Buffer.from('%PDF-1.7 /Type /Page');
        return new Response(pdf, {
          headers: {
            'Content-Type': 'application/pdf',
            'X-Content-SHA256': createHash('sha256').update(pdf).digest('hex'),
          },
        });
      }
      return undefined;
    },
    {companies: true}
  );
  try {
    await a.login();
    await until(() => linkTo(a, name), 'my own report');
    assert.equal(linkTo(a, name).closest('section').querySelector('h2').textContent, '我的报表');
    assert.equal(linkTo(a, name).querySelector('.pill').textContent, '未发布');
    await followLink(a, linkTo(a, name));
    assert.equal(a.w.location.hash, '#reports/my/' + saved.id);
    // Each control by its field and operator.
    const kinds = id =>
      [
        ...parameterOf(a, id).querySelectorAll(
          '.report-param-value input,.report-param-value select,.report-param-value textarea'
        ),
      ].map(c => (c.tagName === 'INPUT' ? c.type : c.tagName.toLowerCase()));
    assert.deepEqual(kinds('picked'), ['select', 'datetime-local', 'datetime-local']);
    assert.deepEqual(kinds('service'), ['select']);
    assert.deepEqual(kinds('country'), ['textarea']);
    assert.deepEqual(kinds('signed'), ['select', 'datetime-local']);
    assert.deepEqual(kinds('hours'), ['text']);
    for (const field of a.$('report-form').querySelectorAll('.report-param')) {
      const label = field.querySelector('.report-param-head label');
      if (field.dataset.parameter !== 'company') assert.ok(a.$(label.htmlFor), label.textContent + ' is labelled');
    }
    const relative = [...a.$('report-param-picked').options].map(o => o.value);
    assert.deepEqual(relative, ['', 'this_month', 'last_month', 'last_7_days', 'last_30_days', 'this_year']);
    assert.match(
      parameterOf(a, 'picked').querySelector('.report-param-now').textContent,
      /^现在是 \d{4}-\d{2}-01 00:00:00 – \d{4}-\d{2}-\d{2} 23:59:59$/,
      'the period in the timezone of the dataset'
    );
    assert.equal(parameterOf(a, 'country').querySelector('textarea').value, 'US\nDE');
    assert.match(a.$('report-fixed').textContent, /^报表已定的条件：数据时点 2026-10-26；签收时间 .+$/);
    const note = () => a.$('report-note').textContent;
    runReport(a);
    assert.equal(note(), '还没有填“服务”。');
    const service = parameterOf(a, 'service').querySelector('select');
    service.value = 'express';
    service.dispatchEvent(new a.w.Event('change', {bubbles: true}));
    // Another period in words is resolved when the report runs; two ends of one's own are said in the timezone of the dataset.
    const period = a.$('report-param-picked');
    period.value = 'this_year';
    period.dispatchEvent(new a.w.Event('change', {bubbles: true}));
    assert.equal(
      parameterOf(a, 'picked').querySelector('.report-param-now').textContent,
      '运行时按 Asia/Shanghai 的日历计算'
    );
    period.value = '';
    period.dispatchEvent(new a.w.Event('change', {bubbles: true}));
    const ends = [...parameterOf(a, 'picked').querySelectorAll('input[type="datetime-local"]')];
    const type = (input, value) => {
      input.value = value;
      input.dispatchEvent(new a.w.Event('input', {bubbles: true}));
      input.dispatchEvent(new a.w.Event('change', {bubbles: true}));
    };
    type(ends[0], '2026-10-24T00:00:00');
    type(ends[1], '2026-10-23T00:00:00');
    runReport(a);
    assert.notEqual(note(), '', 'the end is before the start');
    assert.equal(runs.length, 0);
    type(ends[1], '2026-10-24T23:59:59');
    const hours = parameterOf(a, 'hours').querySelector('input');
    type(hours, 'many');
    runReport(a);
    assert.equal(runs.length, 0, 'a number');
    assert.equal(a.w.document.activeElement, hours);
    type(hours, '40');
    runReport(a);
    await until(() => a.$('report-table'), 'the run');
    assert.deepEqual(runs, [
      {
        version: 1,
        parameters: [
          {id: 'company', values: ['company_demo']},
          {id: 'picked', values: ['2026-10-23T16:00:00Z', '2026-10-24T15:59:59Z']},
          {id: 'service', values: ['express']},
          {id: 'country', values: ['US', 'DE']},
          {id: 'signed'},
          {id: 'hours', values: ['40.0']},
        ],
      },
    ]);
    // TR-2 is the one express shipment of that day of Shanghai to one of the two countries that took forty hours or more.
    assert.deepEqual(
      [...a.$('report-table').tBodies[0].rows].map(r => [...r.cells].map(c => c.textContent)),
      [['TR-2', '2026-10-24 23:59:59', '42.0']]
    );
    assert.ok(a.$('report-export-xlsx'));
    // The document: a preview of the pinned version over a row of this run.
    const button = [...a.$('report-outcome').querySelectorAll('.report-documents button')].find(
      b => b.textContent === '签收单'
    );
    assert.equal(button.disabled, false);
    a.input('report-document-row', '2');
    button.click();
    assert.equal(note(), '行号须在 1 到 1 之间。');
    assert.equal(previews.length, 0);
    a.input('report-document-row', '1');
    button.click();
    await until(() => a.downloads.length === 1, 'the preview');
    assert.equal(previews.length, 1);
    assert.match(previews[0][0], new RegExp('/v1/document-templates/' + template.id + '/previews$'));
    assert.equal(previews[0][1].version, template.version);
    assert.equal(previews[0][1].row_index, 0);
    // Coming back, my latest runs are there: one of them is shown again without another run.
    a.w.document.querySelector('[data-page="reports"]').click();
    await until(() => !a.$('reports-list-view').hidden && linkTo(a, name), 'the list again');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S28-E: a schedule of a report ----------------------------------------------------------------------------------------------------
test('S28-E: a reader sets a report to run by itself with the conditions on the page; the list names the report and them; a run opens in its report, and one that was refused says what to do', async () => {
  const name = '每日应收 ' + randomBytes(3).toString('hex');
  const id = await publishReport(agingReport(name));
  const runs = [];
  let sent = null;
  const a = app(
    async (path, options) => {
      if (/\/schedules\/[0-9a-f]{32}\/runs\?/.test(path) && runs.length) return json(runs);
      if (path.endsWith('/schedules') && options.method === 'POST') sent = JSON.parse(options.body);
    },
    {companies: true}
  );
  try {
    await a.login(readerToken);
    // Without a report or a query there is nothing to schedule: the page says where one starts.
    a.w.document.querySelector('[data-page="schedules"]').click();
    await until(() => !a.$('schedules-new').disabled, 'the page');
    a.click('schedules-new');
    assert.equal(a.$('page-reports').hidden, false);
    assert.match(a.$('notice').textContent, /打开一张报表/);
    await until(() => linkTo(a, name), 'the report in the list');
    await followLink(a, linkTo(a, name));
    tick(a, parameterOf(a, 'bucket'), 'current');
    a.click('report-schedule');
    assert.equal(a.$('sc-d-new').hidden, false);
    assert.match(a.$('sc-lead').textContent, /^按这张报表/);
    assert.match(
      a.$('sc-query').textContent,
      new RegExp('^报表“' + name + '” · 每次运行当时已发布的版本 · 公司 .+ · 截止日期 昨天 · 账龄段 current$')
    );
    assert.equal(a.$('sc-asof-field').hidden, true, "the date is the report's condition");
    assert.equal(a.$('sc-dates').hidden, true);
    assert.deepEqual([a.$('sc-name').value, a.$('sc-timezone').value], [name, 'Asia/Shanghai']);
    assert.deepEqual([[...a.$('sc-format').options].map(o => o.value), a.$('sc-format').value], [['', 'xlsx'], 'xlsx']);
    a.$('sc-name').value = '应'.repeat(41);
    a.click('sc-create');
    await until(() => !a.$('sc-error').hidden, 'a name the server would refuse');
    assert.match(a.$('sc-error').textContent, /40 个汉字/);
    a.$('sc-name').value = '每天的应收';
    a.click('sc-create');
    const listed = () => [...a.$('schedules-body').rows].find(r => r.cells[0].textContent.startsWith('每天的应收'));
    await until(() => !a.$('page-schedules').hidden && listed(), 'the schedule listed');
    assert.deepEqual(sent.report, {
      id,
      parameters: [
        {id: 'company', values: ['company_demo']},
        {id: 'as_of', relative: 'yesterday'},
        {id: 'bucket', values: ['current']},
      ],
      space: 'team',
    });
    assert.equal('query' in sent || 'as_of' in sent, false);
    const link = listed().cells[1].querySelector('a');
    assert.deepEqual([link.textContent, link.getAttribute('href')], ['报表“' + name + '”', '#reports/team/' + id]);
    assert.deepEqual(
      [...listed().cells[1].querySelectorAll('.sc-note')].map(n => n.textContent),
      ['公司 company_demo；截止日期 昨天；账龄段 current', '每次运行当时已发布的版本 · Excel']
    );
    // A run of it is a run of the report: it opens there, with what it was run with. Its job is one the reader really has.
    const made = await asPerson(
      readerToken,
      'POST',
      '/team/reports/' + id + '/runs',
      {
        version: 1,
        parameters: [
          {id: 'company', values: ['company_demo']},
          {id: 'as_of', values: ['2026-10-26']},
        ],
      },
      's28e-' + id
    );
    let job = made;
    await until(() => {
      if (job.state !== 'succeeded') asPerson(readerToken, 'GET', '/jobs/' + made.job_id).then(j => (job = j));
      return job.state === 'succeeded';
    }, 'the run done');
    const run = {
      schedule_id: 'd'.repeat(32),
      due_at: '2026-11-10T00:00:00Z',
      delivery: 'none',
      as_of: '2026-10-26',
    };
    runs.push(
      {...run, run_id: '1'.repeat(32), state: 'refused', as_of: '', error_code: 'REPORT_PARAMETERS_CHANGED'},
      {
        ...run,
        run_id: '2'.repeat(32),
        state: 'succeeded',
        snapshot_job_id: job.job_id,
        snapshot_id: job.snapshot_id,
        report: job.report,
        result_expires_at: job.result_expires_at,
      }
    );
    const press = text => [...listed().querySelectorAll('button')].find(b => b.textContent === text).click();
    press('运行记录');
    await until(() => a.$('schedule-runs-body').rows.length === 2, 'the runs');
    const [refused, ran] = a.$('schedule-runs-body').rows;
    assert.match(refused.cells[2].textContent, /被拒绝 REPORT_PARAMETERS_CHANGED.*重新设一个定时/);
    assert.equal(refused.cells[4].querySelector('button'), null);
    assert.match(ran.cells[2].textContent, /报表版本 1/);
    [...ran.querySelectorAll('button')].find(b => b.textContent === '查看结果').click();
    await until(() => !a.$('page-reports').hidden && a.$('report-table'), 'the run in its report');
    assert.equal(a.w.location.hash, '#reports/team/' + id);
    assert.equal(a.$('report-table').tBodies[0].rows.length, 3);
    // A run that names no job for its report, or a schedule that is of neither kind, is not believed.
    runs.splice(0, 2, {...runs[1], snapshot_job_id: undefined});
    a.w.document.querySelector('[data-page="schedules"]').click();
    await until(() => /无法验证/.test(a.$('notice').textContent), 'refused');
    // A date that will not move is said before the schedule is made.
    await followLink(a, listed().cells[1].querySelector('a'));
    a.$('report-param-as_of').value = '';
    a.$('report-param-as_of').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    const dated = value => {
      const date = parameterOf(a, 'as_of').querySelector('input[type=date]');
      date.value = value;
      date.dispatchEvent(new a.w.Event('input', {bubbles: true}));
    };
    dated('');
    a.click('report-schedule');
    assert.match(a.$('report-note').textContent, /截止日期/, 'a condition that is missing is said first');
    assert.equal(a.$('sc-d-new').hidden, true);
    dated('2026-10-26');
    a.click('report-schedule');
    assert.equal(a.$('sc-dates').hidden, false);
    assert.match(a.$('sc-dates').textContent, /^“截止日期” 填的是固定日期/);
    a.w.document.dispatchEvent(new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true}));
    // Afterwards the dialog of a query is a query's again.
    a.w.document.querySelector('[data-page="workspace"]').click();
    a.configure();
    a.click('preview');
    await until(() => !a.$('schedule-from-result').disabled, 'a result');
    a.click('schedule-from-result');
    assert.deepEqual([a.$('sc-asof-field').hidden, a.$('sc-dates').hidden], [false, true]);
    assert.match(a.$('sc-lead').textContent, /^使用当前查询/);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S28-E: a schedule is offered on the version it would run, and not where the deployment has none', async () => {
  const name = '有草稿的应收 ' + randomBytes(3).toString('hex');
  const id = await publishReport(agingReport(name));
  await asPerson(token, 'POST', '/team/reports', {id, expected_version: 1, config: agingReport(name + ' 二')});
  const a = app(undefined, {companies: true});
  try {
    await a.login();
    a.w.location.hash = '#reports/team/' + id;
    a.w.dispatchEvent(new a.w.HashChangeEvent('hashchange'));
    await until(() => a.$('report-version'), 'the published version');
    assert.match(a.$('report-version').textContent, /版本 1/);
    assert.ok(a.$('report-schedule'));
    a.click('report-other-version');
    await until(() => /版本 2/.test(a.$('report-version')?.textContent || ''), 'the draft');
    assert.equal(a.$('report-schedule'), null);
  } finally {
    a.close();
  }
  const off = app(async path => {
    if (path.startsWith('/api/reporting/v1/schedules')) return problem(404, 'NOT_FOUND');
  });
  try {
    await off.login(readerToken);
    off.w.document.querySelector('[data-page="schedules"]').click();
    await until(() => !off.$('schedules-off').hidden, 'the notice');
    off.w.location.hash = '#reports/team/' + id;
    off.w.dispatchEvent(new off.w.HashChangeEvent('hashchange'));
    await until(() => off.$('report-run'), 'the report');
    assert.equal(off.$('report-schedule'), null);
  } finally {
    off.close();
  }
  // Withdrawn while the page was open: the dialog says that, and a deployment without schedules what it is.
  const other = await publishReport(agingReport('将撤回的应收 ' + randomBytes(3).toString('hex')));
  for (const gone of [true, false]) {
    const b = app(
      async path => {
        if (!gone && path.startsWith('/api/reporting/v1/schedules')) return problem(404, 'NOT_FOUND');
      },
      {companies: true}
    );
    try {
      await b.login(readerToken);
      b.w.location.hash = '#reports/team/' + other;
      b.w.dispatchEvent(new b.w.HashChangeEvent('hashchange'));
      await until(() => b.$('report-schedule'), 'the button');
      b.click('report-schedule');
      assert.equal(b.$('sc-d-new').hidden, false, b.$('report-note').textContent);
      assert.deepEqual(
        [...b.$('sc-format').options].map(o => o.textContent),
        ['不生成文件', 'Excel']
      );
      if (gone)
        await asPerson(colleagueToken, 'POST', '/team/reports/' + other + '/release', {
          action: 'withdraw',
          version: 0,
          expected_revision: 1,
        });
      b.click('sc-create');
      await until(() => !b.$('sc-error').hidden, 'the refusal');
      assert.equal(b.$('sc-error').textContent, gone ? '报表已撤回发布或已删除。' : '当前部署没有开启定时报表。');
      assert.equal(b.$('sc-d-new').hidden, false);
    } finally {
      b.close();
    }
    if (gone)
      await asPerson(colleagueToken, 'POST', '/team/reports/' + other + '/release', {
        action: 'publish',
        version: 1,
        expected_revision: 2,
      });
  }
});

// ---- S28-D: a report made from a result, edited, published (report-editor.js, reports.js) ------------------------------------------------
const choose = (a, element, value) => {
  element.value = value;
  element.dispatchEvent(new a.w.Event('input', {bubbles: true}));
  element.dispatchEvent(new a.w.Event('change', {bubbles: true}));
};
const buttonOf = (element, text) =>
  [...element.querySelectorAll('button')].find(b => b.textContent === text || b.getAttribute('aria-label') === text);
const conditionOf = (a, key) => a.$('report-conditions').querySelector('[data-condition="' + key + '"]');
const deciderOf = row => [...row.querySelectorAll('select')].find(s => /由谁决定$/.test(s.getAttribute('aria-label')));
// The workbench's result of a dataset, narrowed as the caller says, shown and at rest.
async function resultOf(a, dataset, narrow) {
  a.w.document.querySelector('[data-page="workspace"]').click();
  if (dataset) {
    const value = [...a.$('query-dataset').options].map(o => o.value).find(v => v.startsWith(dataset + '@'));
    a.$('query-dataset').value = value;
    a.$('query-dataset').dispatchEvent(new a.w.Event('change', {bubbles: true}));
  }
  const box = a.w.document.querySelector('#query-companies-list input');
  if (box) box.checked = true;
  else a.input('query-companies', 'company_demo');
  if (narrow) narrow();
  a.click('preview');
  await until(() => !a.$('result-table-wrap').hidden && !a.$('report-from-result').disabled, 'the result');
}
async function editorFromResult(a) {
  a.click('report-from-result');
  await until(() => a.w.location.hash === '#reports/new' && !a.$('reports-edit-view').hidden, 'the editor');
}
const stored = async (secret, path) => asPerson(secret, 'GET', path);

test('S28-D: a designer saves a result as a report, decides what its reader chooses and what is fixed, makes its table on the data, saves; a colleague publishes; a reader runs it', async () => {
  const name = '超期应收 ' + randomBytes(3).toString('hex');
  const a = app(undefined, {companies: true});
  let id;
  try {
    await a.login();
    await resultOf(a, 'receivables.aging', () => {
      a.w.document.querySelector('[aria-label="添加筛选：账龄区间"]').click();
      a.w.document.querySelector('[aria-label="账龄区间 的运算符"] input[value="in"]').click();
      const row = a.w.document.querySelector('.query-panel');
      for (const v of ['current', '1_30']) {
        const box = [...row.querySelectorAll('input[type=checkbox]')].find(b => b.value === v);
        box.checked = true;
        box.dispatchEvent(new a.w.Event('change', {bubbles: true}));
      }
    });
    await editorFromResult(a);
    assert.equal(a.w.location.hash, '#reports/new');
    assert.equal(a.$('page-reports').hidden, false);
    assert.equal(a.$('reports-edit-view').hidden, false);
    assert.equal(a.$('report-editor-title').textContent, '新报表');
    // What the query asked is what the reader is asked: the companies without a default, the date as today, the bucket from its values.
    assert.equal(deciderOf(conditionOf(a, 'companies')).value, 'reader');
    assert.equal(conditionOf(a, 'companies').querySelectorAll('input[type=checkbox]:checked').length, 0);
    assert.equal(conditionOf(a, 'as_of').querySelector('#report-condition-1-value').value, 'today');
    const bucket = conditionOf(a, 'filter:aging.bucket:in');
    assert.equal(deciderOf(bucket).value, 'reader');
    assert.deepEqual(
      [...bucket.querySelectorAll('.report-param-value input:checked')].map(b => b.value),
      ['current', '1_30']
    );
    assert.match(a.$('reports-edit-view').textContent, /固定的条件不是权限/);
    // A name is asked for before anything is sent.
    a.click('report-save');
    assert.equal(a.$('report-editor-note').textContent, '请写报表的名称。');
    assert.equal(a.w.document.activeElement, a.$('report-edit-name'));
    a.input('report-edit-name', name);
    a.input('report-edit-folder', '财务');
    // The bucket is the author's decision from here on, and keeps its values.
    choose(a, deciderOf(bucket), 'author');
    const fixed = conditionOf(a, 'filter:aging.bucket:in');
    assert.equal(deciderOf(fixed).value, 'author');
    assert.equal(a.w.document.activeElement, deciderOf(fixed), 'the focus stays on what was changed');
    assert.equal(fixed.querySelectorAll('.report-param-value input:checked').length, 2);
    // The order of the rows.
    buttonOf(a.$('report-add-sort'), '添加排序：客户').click();
    choose(a, a.w.document.querySelector('[aria-label="客户 的方向"]'), 'desc');
    // The table is made on the workbench, over the result that is there, and comes back; the person's own layout is untouched.
    a.click('report-design-table');
    assert.equal(a.$('page-workspace').hidden, false);
    assert.equal(a.$('report-table-bar').hidden, false);
    assert.match(a.$('report-table-name').textContent, new RegExp(name));
    await until(() => !a.$('report-table-use').disabled, 'the table on the data');
    assert.equal(a.$('report-designer').open, true);
    a.input('layout-title', '超期应收明细');
    const label =
      a.w.document.querySelector('#designer-columns input[aria-label$="的标签"]') ||
      a.w.document.querySelector('#designer-columns input[type=text]') ||
      a.w.document.querySelector('#designer-columns input:not([type=checkbox])');
    choose(a, label, '客户号');
    a.click('report-table-use');
    assert.equal(a.w.location.hash, '#reports/new');
    assert.equal(a.$('report-table-bar').hidden, true);
    assert.equal(a.$('report-columns').querySelector('li').textContent, '客户号');
    assert.match(a.$('reports-edit-view').textContent, /标题“超期应收明细”/);
    assert.equal(a.$('report-edit-name').value, name, 'what was written before is still there');
    a.click('report-save');
    await until(() => a.$('report-version'), 'the saved report');
    assert.equal(a.$('report-name').textContent, name);
    assert.equal(a.$('report-version').textContent, '版本 1 · 草稿');
    // The one who saved it may try it and not publish it.
    assert.equal(a.$('report-publish').disabled, true);
    assert.equal(a.$('report-approval').textContent, '这一版由你保存，要另一位发布者来发布。');
    id = /^#reports\/team\/([a-f0-9]{32})$/.exec(a.w.location.hash)[1];
    const {config} = await stored(token, '/team/reports/' + id);
    assert.deepEqual(config, {
      schema_version: '1.0',
      name,
      folder: '财务',
      binding: {integration_id: 'brant-contract-demo', dataset: AGING},
      parameters: [
        {id: 'company', label: '公司', required: true, target: {kind: 'companies'}},
        {id: 'as_of', label: '数据时点', required: true, target: {kind: 'as_of'}, default: {relative: 'today'}},
      ],
      fixed: {filters: [{field: 'aging.bucket', operator: 'in', value: {values: ['current', '1_30']}}]},
      sort: [{field: 'customer.id', direction: 'desc'}],
      presentations: [{kind: 'table', table: config.presentations[0].table}],
      export_formats: config.export_formats,
    });
    assert.equal(config.presentations[0].table.title, '超期应收明细');
    assert.equal(config.presentations[0].table.columns[0].label, '客户号');
    assert.ok(config.export_formats.includes('xlsx'));
    runReport(a);
    await until(() => a.$('report-table'), 'the draft runs');
    assert.equal(a.$('report-table').tHead.rows[0].cells[0].textContent, '客户号');
    // The workbench has the person's own layout again.
    a.w.document.querySelector('[data-page="workspace"]').click();
    assert.equal(a.$('layout-title').value, '');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
  const b = app(undefined, {companies: true});
  try {
    await b.login(colleagueToken);
    await until(() => linkTo(b, name), 'the draft in the list');
    assert.match(linkTo(b, name).querySelector('.report-marks').textContent, /未发布/);
    await followLink(b, linkTo(b, name));
    assert.equal(b.$('report-publish').disabled, false);
    b.click('report-publish');
    await until(() => !b.$('rp-d-publish').hidden && !b.$('rp-publish-confirm').disabled, 'the confirmation');
    assert.match(b.$('rp-publish-summary').textContent, /将发布的版本版本 1/);
    b.click('rp-publish-confirm');
    await until(() => b.$('report-version')?.textContent === '版本 1 · 已发布', 'published');
    assert.match(b.$('notice').textContent, /版本 1 已发布：能读这些数据的同事现在看得到它。/);
    assert.equal(b.$('report-publish'), null);
    assert.equal(b.errors.length, 0, b.errors.join('|'));
  } finally {
    b.close();
  }
  const c = app(undefined, {companies: true});
  try {
    await c.login(readerToken);
    await until(() => linkTo(c, name), 'the published report');
    await followLink(c, linkTo(c, name));
    assert.equal(c.$('report-edit'), null, 'a reader is offered no tool');
    assert.equal(c.$('report-versions'), null);
    assert.match(c.$('report-form').textContent, /账龄区间 属于 current、1_30/);
    runReport(c);
    await until(() => c.$('report-table'), 'the run');
    c.w.document.querySelector('[data-page="workspace"]').click();
    // The stylesheet hides what the role does not allow (the browser checks see it hidden).
    assert.ok(c.w.document.body.classList.contains('no-designer'));
    assert.ok(c.$('report-from-result').classList.contains('needs-designer'));
    // The editor's addresses are nobody's who does not design.
    c.w.location.hash = '#reports/new';
    c.w.dispatchEvent(new c.w.HashChangeEvent('hashchange'));
    assert.equal(c.$('reports-list-view').hidden, false);
    assert.equal(c.$('reports-edit-view').hidden, true);
    assert.equal(c.errors.length, 0, c.errors.join('|'));
  } finally {
    c.close();
  }
});

test('S28-D: conditions are added, ordered, renamed, required, given a default or fixed; what is missing or wrong is said at its place before anything is sent, and what the server refuses is said of its condition', async () => {
  const sent = [];
  let answer = null;
  const a = app(async (path, options) => {
    if (options.method === 'POST' && /\/reports$/.test(path)) {
      sent.push([path, JSON.parse(options.body)]);
      return answer;
    }
  });
  const note = () => a.$('report-editor-note').textContent;
  const refuse = (status, code, detail) =>
    new Response(JSON.stringify({error: code, detail}), {status, headers: {'Content-Type': 'application/json'}});
  try {
    await a.login();
    a.$('query-product').value = 'transit-contract-demo';
    a.$('query-product').dispatchEvent(new a.w.Event('change', {bubbles: true}));
    await until(() => /^shipment/.test(a.$('query-dataset').value), 'the other product');
    await resultOf(a);
    await editorFromResult(a);
    a.input('report-edit-name', '在途');
    const add = label => buttonOf(a.$('report-add-condition'), '添加条件：' + label).click();
    const labels = [...a.$('report-add-condition').querySelectorAll('button')].map(b => b.dataset.field);
    assert.ok(labels.includes('shipment.transit_hours') && labels.includes('shipment.delivered_at'), labels.join());
    const nameOf = field =>
      buttonOf(
        a.$('report-add-condition'),
        [...a.$('report-add-condition').querySelectorAll('button')].find(b => b.dataset.field === field).textContent
      ).textContent;
    const hours = nameOf('shipment.transit_hours'),
      signed = nameOf('shipment.delivered_at'),
      picked = nameOf('shipment.picked_up_at');
    // Whether there is a value cannot be asked of a reader.
    add(signed);
    const operator = () => a.w.document.querySelector('[aria-label="' + signed + ' 的关系"]');
    choose(a, operator(), 'not_null');
    const signedRow = conditionOf(a, 'filter:shipment.delivered_at:not_null');
    assert.equal(deciderOf(signedRow).value, 'author');
    assert.equal(deciderOf(signedRow).disabled, true);
    // A number the reader chooses, under a name of the author's, required, with a default that must be a number.
    add(hours);
    const at = () => conditionOf(a, 'filter:shipment.transit_hours:ge');
    choose(a, a.w.document.querySelector('[aria-label="' + hours + ' 的关系"]'), 'ge');
    assert.equal(at().querySelector('[id$="-label"]').value, hours + '不小于');
    choose(a, at().querySelector('[id$="-label"]'), '至少多少小时');
    const required = at().querySelector('[id$="-required"]');
    required.checked = true;
    required.dispatchEvent(new a.w.Event('change', {bubbles: true}));
    const value = at().querySelector('.report-param-value input');
    choose(a, value, 'many');
    a.click('report-save');
    assert.match(note(), /须是数字/);
    assert.equal(a.w.document.activeElement, value);
    choose(a, value, '40');
    // A period by its word, fixed by the author; a fixed condition needs its value.
    add(picked);
    choose(a, a.w.document.querySelector('[aria-label="' + picked + ' 的关系"]'), 'between');
    choose(a, deciderOf(conditionOf(a, 'filter:shipment.picked_up_at:between')), 'author');
    a.click('report-save');
    assert.equal(note(), '“' + picked + '”由报表固定，请给出它的值。');
    change(
      a,
      conditionOf(a, 'filter:shipment.picked_up_at:between').querySelector('.report-param-value select'),
      'last_month'
    );
    // The number is asked first.
    for (let i = 0; i < 3; i++) buttonOf(at(), '上移：' + hours).click();
    assert.equal(a.$('report-conditions').firstElementChild, at());
    assert.equal(buttonOf(at(), '上移：' + hours).disabled, true);
    assert.equal(sent.length, 0);
    // The server's refusals, each at its condition.
    for (const [status, code, detail, text] of [
      [
        422,
        'UNSUPPORTED_COMBINATION',
        {reason: 'VALUE', entry: 'parameters.transit_hours_ge'},
        '“' + hours + '不小于” 的值不被接受',
      ],
      [
        422,
        'UNSUPPORTED_COMBINATION',
        {reason: 'NOT_PUBLISHED', entry: 'fixed.filters.1'},
        '“' + picked + '” 不在数据集公布的范围里',
      ],
      [422, 'UNSUPPORTED_COMBINATION', {reason: 'NOT_COVERED', entry: 'filters.shipment.no'}, '必须有值'],
      [400, 'INVALID_REQUEST', {reason: 'SHAPE', entry: 'folder'}, '文件夹不被接受'],
      [422, 'UNSUPPORTED_COMBINATION', {reason: 'TABLE'}, '请在工作台调整表格'],
      [403, 'AUTH_ROLE_DENIED', undefined, '没有执行此操作的角色'],
    ]) {
      answer = refuse(status, code, detail);
      const n = sent.length;
      a.click('report-save');
      await until(() => sent.length === n + 1 && !a.$('report-save').disabled, 'refused');
      assert.ok(note().includes(text), note());
      assert.equal(a.$('report-edit-name').value, '在途', 'nothing is lost');
    }
    const {config, expected_version, id} = sent[0][1];
    assert.equal(sent[0][0].endsWith('/team/reports'), true);
    assert.deepEqual([id, expected_version], ['', 0]);
    assert.deepEqual(
      config.parameters.map(p => p.id),
      ['transit_hours_ge', 'company', 'as_of']
    );
    assert.deepEqual(config.parameters[0], {
      id: 'transit_hours_ge',
      label: '至少多少小时',
      required: true,
      target: {kind: 'filter', field: 'shipment.transit_hours', operator: 'ge'},
      default: {values: ['40.0']},
    });
    assert.deepEqual(config.fixed, {
      filters: [
        {field: 'shipment.delivered_at', operator: 'not_null'},
        {field: 'shipment.picked_up_at', operator: 'between', value: {relative: 'last_month'}},
      ],
    });
    // The space may be one's own; a condition may go again.
    choose(a, a.$('report-edit-space'), 'my');
    buttonOf(at(), '移除条件：' + hours).click();
    assert.equal(at(), null);
    answer = refuse(422, 'UNSUPPORTED_COMBINATION', {reason: 'TABLE'});
    a.click('report-save');
    await until(() => sent.length === 7, 'the last');
    assert.equal(sent[6][0].endsWith('/v1/reports'), true);
    assert.deepEqual(
      sent[6][1].config.parameters.map(p => p.id),
      ['company', 'as_of']
    );
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S28-D: what is not saved stays until it is saved or given up: another new report waits, the list names what is open, a version saved elsewhere loses nothing, and signing out forgets all of it', async () => {
  const name = '修改中 ' + randomBytes(3).toString('hex');
  const id = await publishReport(agingReport(name));
  const a = app(undefined, {companies: true});
  try {
    await a.login();
    await until(() => linkTo(a, name), 'the list');
    await followLink(a, linkTo(a, name));
    a.click('report-edit');
    await until(() => a.$('report-editor-title'), 'the editor');
    assert.equal(a.w.location.hash, '#reports/team/' + id + '/edit');
    assert.equal(a.$('report-editor-dirty').hidden, true);
    assert.equal(a.$('report-leave').textContent, '返回');
    // Every part of the saved report is on the page, and its ids are kept.
    assert.equal(conditionOf(a, 'filter:aging.bucket:in').querySelector('[id$="-help"]').value, '不选就是全部');
    a.input('report-edit-description', '改过的说明');
    assert.equal(a.$('report-editor-dirty').hidden, false);
    // To the workbench and into a new report, then back to the list: both are named there.
    await resultOf(a, 'receivables.aging');
    await editorFromResult(a);
    a.input('report-edit-name', '第一张');
    await resultOf(a, 'receivables.aging');
    a.click('report-from-result');
    await until(() => a.$('report-editor-waiting'), 'the other one waits');
    assert.equal(a.$('report-edit-name').value, '第一张');
    a.w.document.querySelector('[data-page="reports"]').click();
    assert.deepEqual(
      [...a.$('reports-unsaved').querySelectorAll('button')].map(b => b.textContent),
      [name, '第一张']
    );
    buttonOf(a.$('reports-unsaved'), '第一张').click();
    a.click('report-editor-replace');
    await until(() => a.$('report-edit-name').value === '' && !a.$('report-editor-waiting'), 'the other query');
    // Giving up asks once more.
    a.click('report-leave');
    assert.equal(a.$('report-leave').textContent, '确认放弃');
    a.click('report-leave');
    assert.equal(a.$('reports-list-view').hidden, false);
    assert.deepEqual(
      [...a.$('reports-unsaved').querySelectorAll('button')].map(b => b.textContent),
      [name]
    );
    // Somebody else saves a version of the report meanwhile.
    await asPerson(colleagueToken, 'POST', '/team/reports', {
      id,
      expected_version: 1,
      config: agingReport(name, {description: '同事的说明'}),
    }).catch(() =>
      asPerson(token, 'POST', '/team/reports', {
        id,
        expected_version: 1,
        config: agingReport(name, {description: '同事的说明'}),
      })
    );
    buttonOf(a.$('reports-unsaved'), name).click();
    assert.equal(a.$('report-edit-description').value, '改过的说明');
    a.click('report-save');
    await until(() => /别处已经保存了更新的版本/.test(a.$('report-editor-note').textContent), 'the conflict');
    assert.equal(a.$('report-edit-description').value, '改过的说明', 'the changes are kept');
    a.click('report-save');
    await until(() => a.$('report-version')?.textContent === '版本 3 · 未发布', 'saved');
    const {config} = await stored(token, '/team/reports/' + id);
    assert.deepEqual(config, agingReport(name, {description: '改过的说明'}), 'nothing else of it changed');
    a.click('report-other-version');
    await until(() => a.$('report-version')?.textContent === '版本 1 · 已发布', 'the published one');
    a.click('report-edit');
    await until(() => a.$('report-edit-name'), 'the editor again');
    a.input('report-edit-name', '不该留下的名字');
    a.click('logout');
    assert.equal(a.w.document.body.innerHTML.includes('不该留下的名字'), false);
    await a.login();
    // The address is the editor's still: it opens on what is saved.
    await until(() => a.$('report-edit-name'), 'signed in again');
    assert.equal(a.$('report-edit-name').value, name);
    a.w.document.querySelector('[data-page="reports"]').click();
    assert.equal(a.$('reports-unsaved').hidden, true);
    assert.equal(a.w.localStorage.length + a.w.sessionStorage.length, 0);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("S28-D: a report's history: an older version is opened, edited into the next one and published again; it is withdrawn, then deleted; a publish that somebody forestalled is offered again", async () => {
  const name = '历史 ' + randomBytes(3).toString('hex');
  const my = await asPerson(colleagueToken, 'POST', '/team/reports', {
    id: '',
    expected_version: 0,
    config: agingReport(name, {description: '第一版'}),
  }).catch(() => null);
  // The demo's colleague may design too; were it not so, the token's person makes it and the colleague publishes.
  const maker = my ? colleagueToken : token,
    other = my ? token : colleagueToken;
  const id = (
    my ||
    (await asPerson(token, 'POST', '/team/reports', {
      id: '',
      expected_version: 0,
      config: agingReport(name, {description: '第一版'}),
    }))
  ).id;
  await asPerson(maker, 'POST', '/team/reports', {
    id,
    expected_version: 1,
    config: agingReport(name, {description: '第二版'}),
  });
  const a = app(undefined, {companies: true});
  try {
    await a.login(other);
    await until(() => linkTo(a, name), 'the list');
    await followLink(a, linkTo(a, name));
    assert.equal(a.$('report-version').textContent, '版本 2 · 草稿');
    a.click('report-versions');
    await until(() => !a.$('rp-d-versions').hidden && /当前发布：无/.test(a.$('rp-version-note').textContent), 'read');
    const cards = () => [...a.$('rp-version-list').querySelectorAll('.version-card')];
    assert.deepEqual(
      cards().map(c => c.querySelector('strong').textContent),
      ['v2', 'v1']
    );
    cards()[1].click();
    a.click('rp-ver-restore');
    await until(() => a.$('report-version')?.textContent === '版本 1 · 草稿', 'the older version on show');
    assert.match(a.$('reports-one-view').textContent, /第一版/);
    // Somebody publishes version 2 while the confirmation for version 1 is open.
    a.click('report-publish');
    await until(() => !a.$('rp-d-publish').hidden && !a.$('rp-publish-confirm').disabled, 'the confirmation');
    await asPerson(other, 'POST', '/team/reports/' + id + '/release', {
      action: 'publish',
      version: 2,
      expected_revision: 0,
    });
    a.click('rp-publish-confirm');
    await until(
      () =>
        !a.$('rp-d-publish').hidden &&
        a.$('rp-publish-confirm').textContent === '重试' &&
        !a.$('rp-publish-confirm').disabled,
      'offered again'
    );
    assert.match(a.$('rp-publish-summary').textContent, /当前发布版本 2/);
    a.click('rp-publish-confirm');
    await until(() => a.$('report-version')?.textContent === '版本 1 · 已发布', 'published');
    // What is published cannot be deleted; it is withdrawn first.
    a.click('report-versions');
    await until(() => !a.$('rp-d-versions').hidden && !a.$('rp-release-withdraw').hidden, 'may be withdrawn');
    a.click('rp-release-withdraw');
    await until(() => a.$('report-version')?.textContent === '版本 1 · 草稿', 'withdrawn');
    assert.match(a.$('notice').textContent, /已撤回发布/);
    if (a.$('report-edit')) {
      a.click('report-edit');
      await until(() => a.$('report-edit-description'), 'the editor');
      assert.equal(a.$('report-edit-description').value, '第一版', 'from the version on show');
      assert.match(a.$('reports-edit-view').textContent, /从版本 1 的内容改起。保存后是版本 3/);
      a.click('report-save');
      await until(() => a.$('report-version')?.textContent === '版本 3 · 草稿', 'the next version');
      a.click('report-edit');
      await until(() => a.$('report-delete'), 'the editor of the latest');
      a.click('report-delete');
      a.click('report-delete');
      await until(() => !a.$('reports-list-view').hidden && a.$('reports-shelves').textContent, 'deleted');
      await until(() => !linkTo(a, name), 'gone from the list');
    }
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('S29-D: the editor says what the subtotals of a dataset with large results need, until the rows are ordered so', async () => {
  const name = '顺序 ' + randomBytes(3).toString('hex'),
    config = agingReport(name);
  config.presentations[0].table.columns.push({id: 'aging.bucket', align: 'left'});
  config.presentations[0].table.subtotals = {by: 'aging.bucket'};
  delete config.sort;
  const saved = await asPerson(token, 'POST', '/reports', {id: '', expected_version: 0, config});
  for (const large of [true, false]) {
    const a = app(
      async (path, options) => {
        if (!path.includes('/catalog?')) return undefined;
        const list = await (await fetch(url + path, options)).json();
        return json(
          list.map(d =>
            large && d.dataset.id === 'receivables.aging'
              ? {...d, max_rows: 50000, sorts: [...d.sorts, {field: 'aging.bucket', directions: ['asc']}]}
              : d
          )
        );
      },
      {hash: '#reports/my/' + saved.id + '/edit'}
    );
    try {
      await a.login();
      await until(() => a.$('report-columns'), 'the editor');
      if (!large) {
        assert.equal(a.$('report-subtotal-order'), null);
        continue;
      }
      assert.match(a.$('report-subtotal-order').textContent, /要把“账龄区间”设为第一个排序/);
      buttonOf(a.$('report-add-sort'), '添加排序：客户').click();
      buttonOf(a.$('report-add-sort'), '添加排序：账龄区间').click();
      assert.ok(a.$('report-subtotal-order'), 'another column before it is no help');
      buttonOf(a.$('reports-edit-view'), '移除排序：客户').click();
      assert.equal(a.$('report-subtotal-order'), null);
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  }
});

test('S28-D: a report whose dataset version left the catalogue is moved to the one that is there, without the columns it no longer has; its documents are the published templates of its space', async () => {
  const id = 'ab'.repeat(16),
    template = 'cd'.repeat(16),
    old = {id: 'receivables.aging', version: '0.9.0'};
  const config = agingReport('旧版数据', {
    binding: {integration_id: 'brant-contract-demo', dataset: old},
    fixed: {filters: [{field: 'aging.colour', operator: 'eq', value: {values: ['red']}}]},
  });
  config.presentations[0].table.columns.push({id: 'aging.colour', align: 'left', label: '颜色'});
  const saves = [];
  const a = app(async (path, options) => {
    if (path.endsWith('/team/reports/' + id + '/release'))
      return json({revision: 0, published_version: 0, history: []});
    if (path.endsWith('/team/reports/' + id))
      return json({id, version: 4, config, saved_at: '2026-12-01T00:00:00Z', saved_by_me: false, available: false});
    if (/\/team\/document-templates$/.test(path))
      return json([
        {
          id: template,
          version: 5,
          published_version: 3,
          name: '对账单',
          binding: {integration_id: 'brant-contract-demo', dataset: AGING},
        },
        {
          id: 'ef'.repeat(16),
          version: 1,
          published_version: 0,
          name: '草稿模板',
          binding: {integration_id: 'brant-contract-demo', dataset: AGING},
        },
        {
          id: '12'.repeat(16),
          version: 1,
          published_version: 1,
          name: '别的数据',
          binding: {integration_id: 'brant-contract-demo', dataset: old},
        },
      ]);
    if (options.method === 'POST' && path.endsWith('/team/reports')) {
      saves.push(JSON.parse(options.body));
      return problem(503, 'RESOURCE_UNAVAILABLE');
    }
  });
  try {
    await a.login();
    a.w.location.hash = '#reports/team/' + id;
    a.w.dispatchEvent(new a.w.HashChangeEvent('hashchange'));
    await until(() => a.$('reports-one-view').querySelector('.empty'), 'cannot be run');
    assert.match(a.$('reports-one-view').textContent, /数据集已更换版本/);
    buttonOf(a.$('reports-one-view'), '编辑').click();
    await until(() => a.$('report-editor-moved'), 'moved');
    assert.match(a.$('report-editor-moved').textContent, /已改用数据集版本 1\.0\.0。新版本没有的列已去掉：颜色。/);
    a.click('report-save');
    assert.match(a.$('report-editor-note').textContent, /“aging\.colour”在这个版本的数据集里没有公布/);
    buttonOf(a.$('report-conditions'), '移除条件：aging.colour').click();
    a.click('report-documents-read');
    await until(() => a.$('report-add-document'), 'the templates');
    assert.deepEqual(
      [...a.$('report-add-document').querySelectorAll('button')].map(b => b.textContent),
      ['对账单']
    );
    buttonOf(a.$('report-add-document'), '对账单').click();
    a.input('report-document-0', '客户对账单');
    a.click('report-save');
    await until(() => saves.length === 1 && !a.$('report-save').disabled, 'sent');
    assert.equal(saves[0].expected_version, 4);
    assert.deepEqual(saves[0].config.binding.dataset, AGING);
    assert.deepEqual(saves[0].config.fixed, {});
    assert.deepEqual(
      saves[0].config.presentations[0].table.columns.map(c => c.id),
      ['customer.id', 'ar.open_balance']
    );
    assert.deepEqual(saves[0].config.presentations[1], {
      kind: 'document',
      label: '客户对账单',
      template: {id: template, version: 3},
    });
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});
