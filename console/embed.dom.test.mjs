// Software DOM + real loopback Go HTTP tests of the embed pages (S03-N, ADR 0006); this is NOT browser/visual QA (scripts/browser_embed_s03n.mjs is).
// The embed page is the one the real server serves for a listed parent origin; its parent is a stub window whose postMessage records what the page
// says and to which origin. Messages to the page are dispatched with the source and origin a browser would give them.
import {test, before, after} from 'node:test';
import assert from 'node:assert/strict';
import {readFile, mkdtemp, rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join, resolve} from 'node:path';
import {spawn, execFileSync} from 'node:child_process';
import {randomBytes, webcrypto} from 'node:crypto';
import {JSDOM, VirtualConsole} from 'jsdom';

const root = resolve(import.meta.dirname, '..');
const read = name => readFile(join(root, 'console/assets', name), 'utf8');
const [
  indexHtml,
  embedHtml,
  appScript,
  dashboardScript,
  canvasScript,
  versionsScript,
  studioScript,
  documentsScript,
  embedScript,
  boardScript,
  englishScript,
  languageScript,
  companiesScript,
  filtersScript,
  presentScript,
  summariesScript,
  printsScript,
  reportsScript,
] = await Promise.all(
  [
    'index.html',
    'embed.html',
    'app.js',
    'dashboard.js',
    'canvas.js',
    'versions.js',
    'studio.js',
    'documents.js',
    'embed.js',
    'board.js',
    'en.js',
    'lang.js',
    'companies.js',
    'filters.js',
    'present.js',
    'summaries.js',
    'prints.js',
    'reports.js',
  ].map(read)
);
const token = randomBytes(32).toString('hex'),
  colleague = randomBytes(32).toString('hex'),
  reader = randomBytes(32).toString('hex');
const pdfConfigured = ['REPORTING_TYPST', 'REPORTING_TYPST_SHA256', 'REPORTING_PDF_FONTS'].every(k => process.env[k]);
if (process.env.REPORTING_PDF_REQUIRE === '1' && !pdfConfigured)
  throw new Error('REPORTING_PDF_REQUIRE=1 but the Typst binary, its checksum or the fonts are not configured');
// The parent origin the demo is told to allow (nothing listens there: the parent is a stub window) and one it is not told about.
const HOST = 'http://127.0.0.1:7811',
  STRANGER = 'http://127.0.0.1:7899',
  FINANCE = 'brant-contract-demo',
  SHIPMENT = 'shipment-contract-demo';
const DATASET = {id: 'receivables.aging', version: '1.0.0'};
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

before(async () => {
  temporary = await mkdtemp(join(tmpdir(), 'reporting-s03n-dom-'));
  const go = process.env.REPORTING_GO || 'go';
  execFileSync(go, ['build', '-o', join(temporary, 'reporting-demo'), './cmd/reporting-demo'], {
    cwd: root,
    env: {...process.env, GOTOOLCHAIN: 'local'},
    stdio: ['ignore', 'pipe', 'pipe'],
    timeout: 120000,
  });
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
      '-embed-origin',
      FINANCE + '=' + HOST,
      '-embed-origin',
      SHIPMENT + '=' + HOST,
      '-quota-jobs',
      '1000',
      '-quota-results',
      '100000',
      '-quota-admissions',
      '100000',
      '-quota-queries',
      '64',
      ...pdf,
    ],
    {
      cwd: root,
      env: {
        ...process.env,
        REPORTING_DEMO_TOKEN: token,
        REPORTING_DEMO_COLLEAGUE_TOKEN: colleague,
        REPORTING_DEMO_READER_TOKEN: reader,
      },
      stdio: ['ignore', 'ignore', 'pipe'],
    }
  );
  // The demo binds a free port itself and says which (S18): a port picked here and handed over could be taken in between by the demo of
  // another suite running at the same time, which then answers this suite's requests.
  url = await new Promise((resolve, reject) => {
    let seen = '';
    const timer = setTimeout(() => reject(new Error('Go fixture startup timeout')), 60000);
    child.stderr.on('data', chunk => {
      if (seen === null) return;
      seen += chunk;
      const m = /listening at (http:\/\/127\.0\.0\.1:\d+)/.exec(seen);
      if (m) {
        clearTimeout(timer);
        seen = null;
        resolve(m[1]);
      } else if (seen.length > 65536) seen = seen.slice(-4096);
    });
    child.once('exit', () => {
      clearTimeout(timer);
      if (seen !== null) reject(new Error('Go fixture did not start'));
    });
  });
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

const api = (path, options = {}) =>
  fetch(url + '/api/reporting/v1' + path, {
    ...options,
    headers: {
      Authorization: 'Bearer ' + token,
      ...(options.body ? {'Content-Type': 'application/json'} : {}),
      ...options.headers,
    },
  });
async function seedDashboard(integration = FINANCE) {
  const config = {
    schema_version: '1.0',
    kind: 'dashboard',
    binding: {integration_id: integration, dataset: DATASET},
    widgets: [{type: 'metric', field: 'ar.open_balance'}],
  };
  const r = await api('/dashboards', {method: 'POST', body: JSON.stringify({id: '', expected_version: 0, config})});
  assert.equal(r.status, 201);
  return (await r.json()).id;
}
async function seedTemplate(text = 'Embedded title') {
  const config = {
    schema_version: '1.0',
    kind: 'document',
    binding: {integration_id: FINANCE, dataset: DATASET},
    elements: [
      {
        id: 'n1',
        source: 'literal',
        field: '',
        text,
        x: 10,
        y: 25,
        width: 190,
        height: 12,
        font_size: 18,
        align: 'left',
      },
    ],
  };
  const r = await api('/document-templates', {
    method: 'POST',
    body: JSON.stringify({id: '', expected_version: 0, config}),
  });
  assert.equal(r.status, 201);
  return (await r.json()).id;
}
const problem = (status, code) =>
  new Response(JSON.stringify({error: code}), {status, headers: {'Content-Type': 'application/json'}});
// The tokens a page may be given in these tests: the real one, and these that the harness translates to it (any other token is refused by the real server).
const FRESH = 'fresh-token-1',
  FRESH2 = 'fresh-token-2';
const accepted = new Map([
  [token, token],
  [FRESH, token],
  [FRESH2, token],
  [reader, reader],
]);

// An embed page: served by the real server for the given view and resource, run in jsdom with a stub parent. intercept(path, options, who) may answer a request.
// The company directory (S09-D, GET /companies) is answered as a product without the capability unless companies=true lets the server's
// through: the 公司 field stays the text field of ids these tests type into, as the console's suite does (console/dom.test.mjs).
async function embedPage({
  view = 'dashboard',
  resource,
  integration = FINANCE,
  parent = HOST,
  intercept,
  framed = true,
  location,
  observer = true,
  shrink = false,
  companies = false,
} = {}) {
  const resourceKey = {report: 'dataset', dashboard: 'dashboard', 'document-designer': 'template'}[view];
  const params = new URLSearchParams({integration, parent});
  for (const [k, v] of Object.entries(
    resource || {[resourceKey]: resourceKey === 'dataset' ? DATASET.id + '@' + DATASET.version : '0'.repeat(32)}
  ))
    params.set(k, v);
  const target = '/embed/' + view + '?' + params;
  const served = await fetch(url + target);
  assert.equal(served.status, 200, 'the real server serves the embed page');
  const html = await served.text();
  const errors = [],
    sent = [],
    trace = [],
    timers = [],
    observers = [],
    virtualConsole = new VirtualConsole();
  virtualConsole.on('jsdomError', error => {
    if (!error.message.includes('navigation')) errors.push(error.message);
  });
  const dom = new JSDOM(html, {
    url: location || url + target,
    runScripts: 'outside-only',
    pretendToBeVisual: true,
    virtualConsole,
  });
  const w = dom.window;
  // The parent: another window, whose postMessage records what the page says and to which origin.
  const hostWindow = new JSDOM('', {url: parent + '/'}).window;
  hostWindow.postMessage = (message, targetOrigin) =>
    sent.push({message: JSON.parse(JSON.stringify(message)), targetOrigin});
  if (framed) Object.defineProperty(w, 'parent', {value: hostWindow, configurable: true});
  Object.defineProperty(w, 'crypto', {value: webcrypto});
  w.TextDecoder = TextDecoder;
  w.TextEncoder = TextEncoder;
  w.Blob = Blob;
  w.AbortController = AbortController;
  const blobs = new Map(),
    downloads = [];
  w.URL.createObjectURL = blob => {
    const id = 'blob:fixture-' + blobs.size;
    blobs.set(id, blob);
    return id;
  };
  w.URL.revokeObjectURL = id => blobs.delete(id);
  w.HTMLAnchorElement.prototype.click = function () {
    if (this.download) downloads.push({name: this.download, blob: blobs.get(this.href)});
  };
  const realSet = w.setTimeout.bind(w);
  w.setTimeout = (fn, ms, ...rest) => {
    timers.push({fn, ms});
    return realSet(fn, shrink && ms === 10000 ? 30 : ms, ...rest);
  };
  if (observer)
    w.ResizeObserver = class {
      constructor(callback) {
        observers.push(callback);
      }
      observe() {}
      disconnect() {}
    };
  w.fetch = async (path, options = {}) => {
    const headers = {...(options.headers || {})};
    const entry = {
      method: options.method || 'GET',
      path: String(path),
      headers,
      credentials: options.credentials,
      body: options.body,
      answered: false,
    };
    trace.push(entry);
    const given = (headers.Authorization || '').replace(/^Bearer /, '');
    try {
      if (intercept) {
        const answer = await intercept(String(path), options, given);
        if (answer) return answer;
      }
      if (!companies && /\/companies\?/.test(String(path)))
        return new Response(JSON.stringify({supported: false, partial: false, companies: []}), {
          status: 200,
          headers: {'Content-Type': 'application/json'},
        });
      return await fetch(url + path, {
        ...options,
        headers: {...headers, ...(accepted.has(given) ? {Authorization: 'Bearer ' + accepted.get(given)} : {})},
      });
    } finally {
      entry.answered = true;
    }
  };
  w.eval(dashboardScript);
  w.eval(canvasScript);
  w.eval(versionsScript);
  w.eval(studioScript);
  w.eval(documentsScript);
  w.eval(boardScript);
  w.eval(embedScript);
  w.eval(companiesScript);
  w.eval(filtersScript);
  w.eval(presentScript);
  w.eval(summariesScript);
  w.eval(printsScript);
  w.eval(reportsScript);
  w.eval(appScript);
  const $ = id => w.document.getElementById(id);
  const input = (id, value) => {
    $(id).value = value;
    $(id).dispatchEvent(new w.Event('input', {bubbles: true}));
  };
  const click = id => $(id).click();
  // A message as a browser delivers it: from a window, with that window's origin.
  const post = (data, {origin = parent, source = hostWindow} = {}) =>
    w.dispatchEvent(new w.MessageEvent('message', {data, origin, source}));
  const give = (value = token, extra = {}) => post({type: 'reporting:token', v: 1, token: value, ...extra});
  const messages = type => sent.map(s => s.message).filter(m => m.type === type);
  async function connected() {
    await until(
      () => $('connection-overlay').hidden && $('query-dataset').options.length > 0 && !$('preview').disabled,
      'session, catalog and the resource'
    );
  }
  return {
    w,
    $,
    input,
    click,
    post,
    give,
    messages,
    connected,
    sent,
    trace,
    timers,
    observers,
    errors,
    downloads,
    hostWindow,
    close: () => w.close(),
    dom,
    target,
  };
}
const PAGES = {report: 'page-workspace', dashboard: 'page-dashboard', 'document-designer': 'page-documents'};
const queried = async a => {
  a.input('query-companies', 'company_demo');
  a.click('preview');
  await until(() => !a.$('result-table-wrap').hidden && !a.$('preview').disabled, 'query result');
};
// Everything that left the page as a request or a message, searched for a secret.
const everything = a => JSON.stringify([a.trace.map(t => [t.method, t.path, t.body || '']), a.sent]);

test('the embed page shows nothing and says ready to the exact parent origin, once, holding no credential', async () => {
  for (const view of ['report', 'dashboard', 'document-designer']) {
    const a = await embedPage({view});
    try {
      assert.equal(a.errors.length, 0, view + ': ' + a.errors.join('|'));
      assert.equal(a.$('connection-overlay').hidden, false);
      assert.equal(a.w.document.querySelector('.shell').hidden, true);
      assert.deepEqual(a.sent, [{message: {type: 'reporting:ready', v: 1}, targetOrigin: HOST}]);
      assert.equal(a.trace.length, 0, 'no request before the parent gives a token');
      // No token form, no logout, no navigation: nothing to type a token into.
      assert.equal(a.$('access-token'), null);
      assert.equal(a.$('connect-form'), null);
      assert.equal(a.$('logout'), null);
      assert.equal(a.w.document.querySelector('input[type=password]'), null);
      assert.equal(
        a.w.document.querySelector('[data-page], nav[aria-label="主导航"], .brand, .shell > aside, .body'),
        null,
        'no console navigation'
      );
      assert.equal(a.w.localStorage.length, 0);
      assert.equal(a.w.sessionStorage.length, 0);
    } finally {
      a.close();
    }
  }
});

test('a token is taken from the parent window and origin only, in the closed form, and nothing else starts a session', async () => {
  const a = await embedPage();
  try {
    const stranger = new JSDOM('', {url: HOST + '/'}).window,
      wrong = new JSDOM('', {url: STRANGER + '/'}).window;
    const good = {type: 'reporting:token', v: 1, token};
    const attempts = [
      ['the right window, another origin', good, {origin: STRANGER}],
      ['another window, the right origin', good, {source: stranger}],
      ['another window, another origin', good, {source: wrong, origin: STRANGER}],
      ['no source', good, {source: null}],
      ['the page itself', good, {source: a.w}],
      ['the origin null', good, {origin: 'null'}],
      ['the origin with a path', good, {origin: HOST + '/'}],
      ['a sub-domain lookalike', good, {origin: 'http://127.0.0.1.evil.example:7811'}],
      ['version 2', {...good, v: 2}, {}],
      ['version as text', {...good, v: '1'}, {}],
      ['no version', {type: good.type, token}, {}],
      ['another type', {...good, type: 'reporting:token-x'}, {}],
      ['an unknown type', {type: 'reporting:login', v: 1, token}, {}],
      ['the type of the other direction', {...good, type: 'reporting:ready'}, {}],
      ['a string', JSON.stringify(good), {}],
      ['an array', [good], {}],
      ['null', null, {}],
      ['a number', 1, {}],
      ['no token', {type: good.type, v: 1}, {}],
      ['a number as the token', {...good, token: 123}, {}],
      ['an object as the token', {...good, token: {x: token}}, {}],
      ['an empty token', {...good, token: ''}, {}],
      ['a token with a space', {...good, token: 'abc def'}, {}],
      ['a token with a newline', {...good, token: 'abc\ndef'}, {}],
      ['a token with a semicolon', {...good, token: 'abc;def'}, {}],
      ['a token with a Bearer prefix', {...good, token: 'Bearer ' + token}, {}],
      ['a token with non-ASCII text', {...good, token: 'abcé'}, {}],
      ['a token over 32 KiB', {...good, token: 'a'.repeat(32769)}, {}],
      ['a token with equals in the middle', {...good, token: 'abc=def'}, {}],
    ];
    for (const [, data, where] of attempts) {
      a.post(data, where);
    }
    await sleep(80);
    assert.equal(a.trace.length, 0, 'a request was made after a message that must be ignored');
    assert.equal(a.$('connection-overlay').hidden, false);
    assert.deepEqual(a.messages('reporting:token-request'), []);
    // The same token from the parent starts the session.
    a.give();
    await a.connected();
    assert.equal(a.trace[0].path, '/api/reporting/v1/session');
    assert.equal(a.trace[0].headers.Authorization, 'Bearer ' + token);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("the token is only ever the Bearer header of requests to the page's own origin, and is nowhere else", async () => {
  const a = await embedPage({view: 'report'});
  try {
    a.give();
    await a.connected();
    await queried(a);
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '已取数' && !a.$('export').disabled, 'snapshot');
    a.click('export');
    await until(() => a.downloads.length === 1, 'workbook');
    assert.ok(a.trace.length >= 6);
    for (const t of a.trace) {
      assert.ok(t.path.startsWith('/api/reporting/v1/'), 'a request to another place: ' + t.path);
      assert.equal(t.headers.Authorization, 'Bearer ' + token);
      assert.equal(t.credentials, 'omit');
      assert.equal(
        Object.entries(t.headers)
          .filter(([k, v]) => String(v).includes(token))
          .map(([k]) => k)
          .join(),
        'Authorization',
        'the token is in a header other than Authorization'
      );
      assert.equal(t.path.includes(token) || String(t.body || '').includes(token), false);
    }
    assert.equal(everything(a).includes(token), false);
    assert.equal(a.w.localStorage.length, 0);
    assert.equal(a.w.sessionStorage.length, 0);
    assert.equal(a.w.document.cookie, '');
    assert.equal(a.w.location.href.includes(token), false);
    assert.equal(a.w.document.documentElement.outerHTML.includes(token), false);
    for (const e of a.w.document.querySelectorAll('input,textarea,select'))
      assert.equal(String(e.value).includes(token), false);
    assert.equal(a.w.document.body.textContent.includes(token), false);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('each view shows only its page, with the integration of its address and the query panel where the view needs one', async () => {
  const dashboard = await seedDashboard();
  for (const [view, resource, page] of [
    ['report', {dataset: DATASET.id}, 'page-workspace'],
    ['dashboard', {dashboard}, 'page-dashboard'],
    ['document-designer', {template: await seedTemplate()}, 'page-documents'],
  ]) {
    const a = await embedPage({view, resource});
    try {
      a.give();
      await a.connected();
      for (const [name, id] of Object.entries(PAGES)) assert.equal(a.$(id).hidden, id !== page, view + ': ' + name);
      assert.equal(a.w.document.querySelector('.query-panel').closest('.page').id, page);
      assert.equal(a.$('page-workspace').hidden, page !== 'page-workspace');
      assert.deepEqual(
        [...a.$('query-product').options].map(o => o.value),
        [FINANCE]
      );
      assert.equal(a.$('query-product').value, FINANCE);
      assert.equal(a.w.document.querySelector('.shell').hidden, false);
      assert.equal(a.errors.length, 0, view + ': ' + a.errors.join('|'));
    } finally {
      a.close();
    }
  }
});

test("the report viewer selects the dataset its address names, and refuses one that is not the identity's or not unique", async () => {
  const a = await embedPage({view: 'report', resource: {dataset: DATASET.id + '@' + DATASET.version}});
  try {
    a.give();
    await a.connected();
    await until(() => a.$('query-dataset').value === DATASET.id + '@' + DATASET.version, 'dataset selected');
    assert.equal(a.messages('reporting:error').length, 0);
    assert.notEqual(a.$('query-date').value, '');
  } finally {
    a.close();
  }
  for (const dataset of [DATASET.id + '@9.9.9', 'unknown.dataset', 'receivables']) {
    const b = await embedPage({view: 'report', resource: {dataset}});
    try {
      b.give();
      await until(() => b.messages('reporting:error').length > 0, 'refusal');
      assert.deepEqual(b.messages('reporting:error'), [{type: 'reporting:error', v: 1, code: 'RESOURCE_UNAVAILABLE'}]);
      assert.match(b.$('notice').textContent, /未找到/);
    } finally {
      b.close();
    }
  }
});

test("a saved dashboard named by the address opens when its authorized result is on the page, and only if it is the identity's and its integration's", async () => {
  const id = await seedDashboard();
  const a = await embedPage({view: 'dashboard', resource: {dashboard: id}});
  try {
    a.give();
    await a.connected();
    await until(() => a.$('query-dataset').value === DATASET.id + '@' + DATASET.version, 'dataset of the dashboard');
    assert.equal(
      a.$('board-widgets').children.length,
      0,
      'the dashboard is not shown before there is an authorized result'
    );
    await queried(a);
    await until(
      () => a.$('board-widgets').children.length === 1 && a.$('board-server-status').textContent.includes(id),
      'dashboard opened'
    );
    assert.match(a.$('board-widgets').textContent, /9,007,199,254,740,993\.01/);
    // The same address never opened anything the page did not first read through the API under the Bearer header.
    assert.ok(a.trace.some(t => t.path === '/api/reporting/v1/dashboards/' + id + '?version=1'));
    assert.equal(a.messages('reporting:error').length, 0);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
  // Not the identity's: no dashboard of that id in the list.
  const b = await embedPage({view: 'dashboard', resource: {dashboard: 'a'.repeat(32)}});
  try {
    b.give();
    await until(() => b.messages('reporting:error').length > 0, 'refusal');
    assert.deepEqual(b.messages('reporting:error')[0], {type: 'reporting:error', v: 1, code: 'RESOURCE_UNAVAILABLE'});
  } finally {
    b.close();
  }
  // Bound to another integration than the one the page is embedded for.
  const c = await embedPage({view: 'dashboard', integration: SHIPMENT, resource: {dashboard: id}});
  try {
    c.give();
    await until(() => c.messages('reporting:error').length > 0, 'refusal');
    assert.deepEqual(c.messages('reporting:error')[0], {type: 'reporting:error', v: 1, code: 'RESOURCE_UNAVAILABLE'});
    assert.equal(c.$('board-widgets').children.length, 0);
  } finally {
    c.close();
  }
});

test("ADR 0039: a dashboard of the team's opens in the embed page once it is published, to be read and not changed", async () => {
  const config = {
    schema_version: '1.0',
    kind: 'dashboard',
    name: '团队的',
    binding: {integration_id: FINANCE, dataset: DATASET},
    widgets: [{type: 'metric', field: 'ar.open_balance'}],
  };
  const saved = await api('/team/dashboards', {
    method: 'POST',
    body: JSON.stringify({id: '', expected_version: 0, config}),
  });
  assert.equal(saved.status, 201);
  const {id} = await saved.json();
  const waiting = await embedPage({view: 'dashboard', resource: {dashboard: id}});
  try {
    waiting.give();
    await until(() => waiting.messages('reporting:error').length > 0, 'refusal');
    assert.deepEqual(waiting.messages('reporting:error')[0], {
      type: 'reporting:error',
      v: 1,
      code: 'RESOURCE_UNAVAILABLE',
    });
  } finally {
    waiting.close();
  }
  const release = await api('/team/dashboards/' + id + '/release', {
    method: 'POST',
    headers: {Authorization: 'Bearer ' + colleague},
    body: JSON.stringify({action: 'publish', version: 1, expected_revision: 0}),
  });
  assert.equal(release.status, 200);
  const a = await embedPage({view: 'dashboard', resource: {dashboard: id}});
  try {
    a.give();
    await a.connected();
    await queried(a);
    await until(() => /9,007,199,254,740,993\.01/.test(a.$('board-widgets').textContent), 'dashboard opened');
    assert.ok(a.w.document.querySelector('.is-viewing'));
    assert.equal(a.$('bd-edit').hidden, true);
    assert.equal(a.$('bd-state').textContent, '团队看板 v1');
    assert.equal(a.trace.filter(t => /team\/dashboards\/.*(release|version=)/.test(t.path)).length, 0);
    assert.equal(a.messages('reporting:error').length, 0);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('a saved template named by the address, with or without a version, opens in the designer after the query; saves and publishes are told to the parent by id', async () => {
  const id = await seedTemplate('Embedded title');
  const a = await embedPage({view: 'document-designer', resource: {template: id}});
  try {
    a.give();
    await a.connected();
    await until(() => a.$('query-dataset').value === DATASET.id + '@' + DATASET.version, 'dataset of the template');
    await queried(a);
    await until(() => a.$('doc-server-status').textContent.includes('正在编辑模板 ' + id), 'template opened');
    assert.match(a.$('doc-elements').textContent, /Embedded title/, "the template's text is in the designer");
    assert.equal(a.messages('reporting:event').length, 0, 'opening is not an event');
    a.input('doc-text', 'Second line');
    a.click('doc-add-text');
    a.click('doc-server-save');
    await until(() => a.$('doc-server-status').textContent.includes('版本 2') && !a.$('preview').disabled, 'saved');
    assert.deepEqual(a.messages('reporting:event'), [
      {type: 'reporting:event', v: 1, name: 'saved', template_id: id, version: 2},
    ]);
    // S09-F: 发布 in the bar reads the release state and asks; 确认发布 publishes the saved version.
    a.$('st-publish').click();
    await until(() => !a.$('st-pub-confirm').disabled && !a.$('preview').disabled, 'release state');
    a.$('st-pub-confirm').click();
    await until(() => a.$('st-state').textContent === '已发布 v2' && !a.$('preview').disabled, 'published');
    assert.deepEqual(
      a.messages('reporting:event').map(m => [m.name, m.template_id, m.version]),
      [
        ['saved', id, 2],
        ['published', id, 2],
      ]
    );
    // A withdrawal (撤回发布 in 历史) is not an event, and neither is a refused save: the parent hears of saves and publishes only.
    a.$('st-versions').click();
    await until(
      () => a.$('st-version-note').textContent === '当前发布：v2' && !a.$('preview').disabled,
      'history read'
    );
    a.click('doc-release-withdraw');
    await until(() => a.$('st-state').textContent === '已保存 v2' && !a.$('preview').disabled, 'withdrawn');
    assert.equal(a.messages('reporting:event').length, 2);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
  // An address that names a version opens that version, not the latest.
  const b = await embedPage({view: 'document-designer', resource: {template: id, version: '1'}});
  try {
    b.give();
    await b.connected();
    await queried(b);
    await until(
      () => b.$('doc-server-status').textContent.includes('正在编辑模板 ' + id + ' · 版本 1'),
      'version 1 opened'
    );
    assert.equal(b.messages('reporting:error').length, 0);
  } finally {
    b.close();
  }
  const c = await embedPage({view: 'document-designer', resource: {template: id, version: '20'}});
  try {
    c.give();
    await until(() => c.messages('reporting:error').length > 0, 'no version 20');
    assert.equal(c.messages('reporting:error')[0].code, 'NOT_FOUND');
  } finally {
    c.close();
  }
  const d = await embedPage({view: 'document-designer', resource: {template: 'b'.repeat(32)}});
  try {
    d.give();
    await until(() => d.messages('reporting:error').length > 0, 'unknown template');
    assert.equal(d.messages('reporting:error')[0].code, 'RESOURCE_UNAVAILABLE');
  } finally {
    d.close();
  }
});

test(
  'an official issue is told to the parent by job id once the job has succeeded',
  {skip: !pdfConfigured && 'needs the pinned Typst renderer'},
  async () => {
    const id = await seedTemplate('Issued title');
    const a = await embedPage({view: 'document-designer', resource: {template: id}});
    try {
      a.give();
      await a.connected();
      await queried(a);
      await until(() => a.$('doc-server-status').textContent.includes('正在编辑模板 ' + id), 'opened');
      a.click('snapshot');
      await until(() => a.$('result-kind').textContent === '已取数' && !a.$('preview').disabled, 'frozen');
      // S09-F: 发布 publishes the open v1; the editor then holds the published version, which is what the dialog's issue needs.
      a.$('st-publish').click();
      await until(() => !a.$('st-pub-confirm').disabled && !a.$('preview').disabled, 'release');
      a.$('st-pub-confirm').click();
      await until(() => a.$('st-state').textContent === '已发布 v1' && !a.$('preview').disabled, 'published');
      a.input('doc-row', '1');
      a.click('doc-issue');
      await until(() => a.messages('reporting:event').some(m => m.name === 'issued'), 'issued event', 20000);
      const issued = a.messages('reporting:event').find(m => m.name === 'issued');
      assert.deepEqual(Object.keys(issued).sort(), ['job_id', 'name', 'type', 'v']);
      assert.match(issued.job_id, /^[a-f0-9]{32}$/);
      await until(() => a.downloads.length === 1, 'issued download', 20000);
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  }
);

test('a 401 asks the parent for a fresh token once, waits for it, and retries the request once with it', async () => {
  let refused = 0;
  const a = await embedPage({
    view: 'report',
    intercept: async (path, options, who) => {
      if (path.endsWith('/queries') && who === token) {
        refused++;
        return problem(401, 'AUTH_SCOPE_DENIED');
      }
    },
  });
  try {
    a.give();
    await a.connected();
    a.input('query-companies', 'company_demo');
    a.click('preview');
    await until(() => a.messages('reporting:token-request').length === 1, 'token request');
    await sleep(60);
    assert.equal(
      a.trace.filter(t => t.path.endsWith('/queries')).length,
      1,
      'the request is not retried before a fresh token has come'
    );
    assert.equal(a.$('connection-overlay').hidden, true, 'a 401 does not sign out while a fresh token may come');
    // The same token again is no fresh token; another window's token is none either.
    a.give(token);
    a.post({type: 'reporting:token', v: 1, token: FRESH}, {source: new JSDOM('', {url: HOST + '/'}).window});
    a.give(FRESH, {});
    await until(() => a.$('result-table').tBodies[0].rows.length > 0, 'retried with the fresh token');
    const queries = a.trace.filter(t => t.path.endsWith('/queries'));
    assert.deepEqual(
      queries.map(t => t.headers.Authorization),
      ['Bearer ' + token, 'Bearer ' + FRESH]
    );
    assert.equal(a.messages('reporting:token-request').length, 1, 'one request for one 401');
    assert.equal(a.$('connection-overlay').hidden, true);
    assert.equal(refused, 1);
    // The fresh token is in use from now on, and was checked as the same user's first.
    assert.ok(
      a.trace.some(t => t.path === '/api/reporting/v1/session' && t.headers.Authorization === 'Bearer ' + FRESH)
    );
    a.click('refresh-result');
    await until(() => !a.$('preview').disabled, 'again');
    assert.equal(a.trace.filter(t => t.path.endsWith('/queries')).at(-1).headers.Authorization, 'Bearer ' + FRESH);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test("a second 401 is the console's signed-out state: data cleared, one error code to the parent, no loop, and a new token starts over", async () => {
  let queries = 0;
  const a = await embedPage({
    view: 'report',
    intercept: async (path, options, who) => {
      if (path.endsWith('/queries') && (who === token || who === FRESH)) {
        queries++;
        return problem(401, 'AUTH_SCOPE_DENIED');
      }
    },
  });
  try {
    a.give();
    await a.connected();
    a.input('query-companies', 'company_demo');
    a.click('preview');
    await until(() => a.messages('reporting:token-request').length === 1, 'token request');
    a.give(FRESH);
    await until(() => a.$('connection-overlay').hidden === false, 'signed out');
    assert.equal(queries, 2, 'one request, one retry');
    assert.equal(a.messages('reporting:token-request').length, 1);
    assert.deepEqual(a.messages('reporting:error'), [{type: 'reporting:error', v: 1, code: 'UNAUTHENTICATED'}]);
    assert.equal(a.$('connect-error').hidden, false);
    assert.equal(a.w.document.querySelector('.shell').hidden, true);
    assert.equal(a.$('result-table').tBodies[0].rows.length, 0);
    assert.equal(a.$('query-dataset').options.length, 0);
    assert.equal(a.$('identity-details').children.length, 0);
    await sleep(100);
    assert.equal(queries, 2);
    assert.equal(a.messages('reporting:token-request').length, 1, 'no loop');
    // The parent can start it again with a token, or the person can ask it to.
    a.click('embed-retry');
    assert.equal(a.messages('reporting:token-request').length, 2);
    a.give(FRESH2);
    await a.connected();
    assert.equal(a.$('connect-error').hidden, true);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('no fresh token in time is signed out, and the token that failed is never taken for a fresh one', async () => {
  const a = await embedPage({
    view: 'report',
    shrink: true,
    intercept: async (path, options, who) => {
      if (path.endsWith('/queries') && who === token) return problem(401, 'AUTH_SCOPE_DENIED');
    },
  });
  try {
    a.give();
    await a.connected();
    a.input('query-companies', 'company_demo');
    a.click('preview');
    await until(() => a.messages('reporting:token-request').length === 1, 'token request');
    a.give(token);
    await until(() => a.$('connection-overlay').hidden === false, 'signed out after the wait');
    assert.deepEqual(a.messages('reporting:error'), [{type: 'reporting:error', v: 1, code: 'UNAUTHENTICATED'}]);
    assert.equal(
      a.trace.filter(t => t.path.endsWith('/queries')).length,
      1,
      'nothing was retried with the token that failed'
    );
  } finally {
    a.close();
  }
});

test('a token of another identity is not a refresh: the page starts over and nothing of the previous user stays', async () => {
  const OTHER = 'other-identity-token';
  accepted.set(OTHER, token);
  try {
    let expire = false;
    const a = await embedPage({
      view: 'report',
      intercept: async (path, options, who) => {
        if (expire && path.endsWith('/queries') && who === token) return problem(401, 'AUTH_SCOPE_DENIED');
        if (path.endsWith('/session') && who === OTHER)
          return new Response(
            JSON.stringify({
              identity: {tenant: 'tenant_a', issuer: 'issuer', subject: 'another-subject'},
              integrations: [FINANCE],
            }),
            {headers: {'Content-Type': 'application/json'}}
          );
      },
    });
    try {
      a.give();
      await a.connected();
      await queried(a);
      assert.ok(a.$('result-table').tBodies[0].rows.length > 0, "the previous user's result is on the page");
      // A 401 for the first user's next request, and the parent answers with another user's token.
      expire = true;
      a.click('refresh-result');
      await until(() => a.messages('reporting:token-request').length === 1, 'token request');
      a.give(OTHER);
      await until(() => a.$('actor-label').textContent === 'another-subject', 'started over as the other identity');
      assert.equal(a.$('result-table').tBodies[0].rows.length, 0, "the previous user's rows are gone");
      assert.equal(a.$('result-table-wrap').hidden, true);
      assert.equal(
        a.trace.filter(t => t.path.endsWith('/queries') && t.headers.Authorization === 'Bearer ' + OTHER).length,
        0,
        'the request of the previous user was not repeated as the other user'
      );
      assert.equal(a.messages('reporting:error').length, 0);
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  } finally {
    accepted.delete(OTHER);
  }
});

test('a token a parent pushes unasked is adopted only for the same identity, and asked again before it expires', async () => {
  const jwt = exp => 'e30.' + Buffer.from(JSON.stringify({exp})).toString('base64url') + '.c2ln';
  const expiring = jwt(Math.floor(Date.now() / 1000) + 90);
  accepted.set(expiring, token);
  try {
    const a = await embedPage({view: 'report'});
    try {
      a.give(expiring);
      await a.connected();
      // A timer was set for about 30 s (a minute before the stated expiry); it asks again when it comes due, not before.
      const timer = a.timers.find(t => t.ms > 26000 && t.ms <= 31000);
      assert.ok(timer, 'no renewal timer: ' + JSON.stringify(a.timers.map(t => t.ms)));
      const before = a.timers.length;
      timer.fn();
      assert.equal(a.messages('reporting:token-request').length, 0, 'asked too early');
      assert.equal(a.timers.length, before + 1, 'it waits again');
      a.w.eval('window.__now=Date.now;Date.now=()=>window.__now()+45000');
      a.timers.at(-1).fn();
      assert.equal(a.messages('reporting:token-request').length, 1, 'asked a minute before the expiry');
      a.w.eval('Date.now=window.__now');
      // The reply, unasked or not, is adopted for the same identity: the next request carries it.
      // Adopted once the session check with it has been answered and read (the request alone is not the adoption: a slow answer left the next request on the old token).
      a.give(FRESH);
      await until(
        () =>
          a.trace.some(t => t.path.endsWith('/session') && t.headers.Authorization === 'Bearer ' + FRESH && t.answered),
        'checked'
      );
      await sleep(60);
      a.input('query-companies', 'company_demo');
      a.click('preview');
      await until(() => !a.$('result-table-wrap').hidden, 'result');
      assert.equal(a.trace.filter(t => t.path.endsWith('/queries')).at(-1).headers.Authorization, 'Bearer ' + FRESH);
      // A token that is not a JWT has no expiry to read: nothing is scheduled for it (the first one scheduled the only one).
      const count = a.timers.filter(t => t.ms > 26000 && t.ms <= 2147483647).length;
      a.give(FRESH2);
      await sleep(60);
      assert.equal(a.timers.filter(t => t.ms > 26000 && t.ms <= 2147483647).length, count);
    } finally {
      a.close();
    }
  } finally {
    accepted.delete(expiring);
  }
});

test('the size is told to the parent in whole pixels whenever it changes, and nothing else about the content', async () => {
  const a = await embedPage({view: 'report'});
  try {
    let height = 412.2;
    a.w.document.body.getBoundingClientRect = () => ({height});
    a.give();
    await a.connected();
    await until(() => a.messages('reporting:resize').length >= 1, 'first size');
    assert.deepEqual(a.messages('reporting:resize').at(-1), {type: 'reporting:resize', v: 1, height: 413});
    const count = a.messages('reporting:resize').length;
    a.observers[0]();
    await sleep(90);
    assert.equal(a.messages('reporting:resize').length, count, 'an unchanged height is not repeated');
    // A change is told once its 50 ms timer has run: the test waits for the message, then a while longer to see that no second one follows.
    height = 980;
    a.observers[0]();
    a.observers[0]();
    await until(() => a.messages('reporting:resize').length > count, 'the new size');
    await sleep(90);
    assert.deepEqual(
      a.messages('reporting:resize').slice(count),
      [{type: 'reporting:resize', v: 1, height: 980}],
      'coalesced into one'
    );
    height = 0;
    a.observers[0]();
    await until(() => a.messages('reporting:resize').at(-1).height === 0, 'a zero height');
    for (const s of a.sent) assert.equal(s.targetOrigin, HOST);
  } finally {
    a.close();
  }
});

test('the parent can ask for a light or a dark theme, from its window and origin only', async () => {
  const a = await embedPage({view: 'report'});
  try {
    const root = a.w.document.documentElement;
    assert.equal(root.getAttribute('data-theme'), null);
    a.post({type: 'reporting:theme', v: 1, theme: 'dark'});
    assert.equal(root.getAttribute('data-theme'), 'dark');
    a.post({type: 'reporting:theme', v: 1, theme: 'light'});
    assert.equal(root.getAttribute('data-theme'), 'light');
    for (const [data, where] of [
      [{type: 'reporting:theme', v: 1, theme: 'dark'}, {origin: STRANGER}],
      [{type: 'reporting:theme', v: 1, theme: 'dark'}, {source: new JSDOM('', {url: HOST + '/'}).window}],
      [{type: 'reporting:theme', v: 1, theme: 'solarized'}, {}],
      [{type: 'reporting:theme', v: 1, theme: '<img>'}, {}],
      [{type: 'reporting:theme', v: 1}, {}],
      [{type: 'reporting:theme', v: 2, theme: 'dark'}, {}],
      [{type: 'reporting:theme', theme: 'dark'}, {}],
    ])
      a.post(data, where);
    assert.equal(root.getAttribute('data-theme'), 'light');
  } finally {
    a.close();
  }
});

test('every message to the parent is of the closed list, version 1, with the exact origin as its target, and carries no value', async () => {
  const id = await seedTemplate('A title that is a business value');
  const a = await embedPage({
    view: 'document-designer',
    resource: {template: id},
    shrink: true,
    intercept: async (path, options, who) => {
      if (path.endsWith('/queries') && who === token) return problem(401, 'AUTH_SCOPE_DENIED');
    },
  });
  try {
    a.w.document.body.getBoundingClientRect = () => ({height: 700});
    a.give();
    await a.connected();
    a.input('query-companies', 'company_demo');
    a.click('preview');
    await until(() => a.messages('reporting:token-request').length === 1, 'request');
    a.give(FRESH);
    await until(() => a.$('doc-server-status').textContent.includes('正在编辑模板'), 'opened', 9000);
    a.input('doc-text', 'Another business value');
    a.click('doc-add-text');
    a.click('doc-server-save');
    await until(() => a.messages('reporting:event').length === 1, 'saved');
    a.input('query-companies', 'company_other');
    a.click('preview');
    await until(() => a.messages('reporting:error').length > 0, 'an error');
    const shapes = {
      'reporting:ready': ['type', 'v'],
      'reporting:token-request': ['type', 'v'],
      'reporting:resize': ['height', 'type', 'v'],
      'reporting:error': ['code', 'type', 'v'],
    };
    const codes = [
      'UNAUTHENTICATED',
      'FORBIDDEN',
      'NOT_FOUND',
      'RESOURCE_UNAVAILABLE',
      'UNAVAILABLE',
      'INVALID_RESPONSE',
      'INTEGRITY_FAILURE',
      'REQUEST_FAILED',
    ];
    assert.ok(a.sent.length >= 5);
    for (const {message: m, targetOrigin} of a.sent) {
      assert.equal(targetOrigin, HOST);
      assert.notEqual(targetOrigin, '*');
      assert.equal(m.v, 1);
      if (m.type === 'reporting:event') {
        assert.ok(['saved', 'published', 'issued'].includes(m.name));
        assert.deepEqual(
          Object.keys(m).sort(),
          m.name === 'issued' ? ['job_id', 'name', 'type', 'v'] : ['name', 'template_id', 'type', 'v', 'version']
        );
        for (const key of ['template_id', 'job_id']) if (key in m) assert.match(m[key], /^[a-f0-9]{32}$/);
        if ('version' in m) assert.ok(Number.isSafeInteger(m.version) && m.version >= 1 && m.version <= 20);
      } else {
        assert.deepEqual(Object.keys(m).sort(), shapes[m.type], m.type);
        if (m.type === 'reporting:error') assert.ok(codes.includes(m.code), m.code);
        if (m.type === 'reporting:resize') assert.ok(Number.isSafeInteger(m.height) && m.height >= 0);
      }
    }
    const text = JSON.stringify(a.sent);
    for (const secret of [
      token,
      FRESH,
      'business value',
      'company_demo',
      'company_other',
      '9007199254740993',
      'receivables',
    ])
      assert.equal(text.includes(secret), false, 'a message carries ' + secret);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

test('an embed page that is not framed, or whose address is not one the server serves, never talks and never takes a token', async () => {
  const a = await embedPage({view: 'report', framed: false});
  try {
    assert.equal(a.w.parent, a.w);
    assert.equal(a.sent.length, 0);
    assert.equal(a.$('connect-error').hidden, false);
    assert.equal(a.$('embed-retry').hidden, true);
    a.post({type: 'reporting:token', v: 1, token}, {origin: HOST, source: a.w});
    a.post({type: 'reporting:token', v: 1, token}, {origin: url, source: a.w});
    await sleep(60);
    assert.equal(a.trace.length, 0);
    assert.equal(a.$('connection-overlay').hidden, false);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
  for (const location of [
    '/embed/report?integration=' + FINANCE + '&parent=' + encodeURIComponent(HOST + '/x') + '&dataset=a',
    '/embed/report?integration=' + FINANCE + '&parent=*&dataset=a',
    '/embed/report?integration=' + FINANCE + '&parent=' + encodeURIComponent(HOST),
    '/embed/report?integration=' +
      FINANCE +
      '&parent=' +
      encodeURIComponent(HOST) +
      '&dataset=a&dashboard=' +
      'a'.repeat(32),
    '/embed/dashboard?integration=' + FINANCE + '&parent=' + encodeURIComponent(HOST) + '&dashboard=short',
    '/embed/other?integration=' + FINANCE + '&parent=' + encodeURIComponent(HOST) + '&dataset=a',
    '/embed/report?integration=' + FINANCE + '&parent=' + encodeURIComponent('http://example.com') + '&dataset=a',
  ]) {
    const b = await embedPage({view: 'report', location: url + location});
    try {
      assert.equal(b.sent.length, 0, location);
      assert.equal(b.$('connect-error').hidden, false);
      b.give();
      await sleep(40);
      assert.equal(b.trace.length, 0);
    } finally {
      b.close();
    }
  }
});

test("the token of an identity without the page's integration is refused with a coded error, and nothing is shown", async () => {
  const a = await embedPage({
    view: 'report',
    location: url + '/embed/report?integration=unlisted-integration&parent=' + encodeURIComponent(HOST) + '&dataset=a',
  });
  try {
    a.give();
    await until(() => a.messages('reporting:error').length > 0, 'refusal');
    assert.deepEqual(a.messages('reporting:error'), [{type: 'reporting:error', v: 1, code: 'FORBIDDEN'}]);
    assert.equal(a.$('connection-overlay').hidden, false);
    assert.equal(a.$('query-dataset').options.length, 0);
    assert.equal(a.w.document.querySelector('.shell').hidden, true);
  } finally {
    a.close();
  }
});

test('the console page loads none of the embed code, and answers no message', async () => {
  assert.equal(indexHtml.includes('embed'), false);
  const errors = [],
    virtualConsole = new VirtualConsole();
  virtualConsole.on('jsdomError', e => errors.push(e.message));
  const dom = new JSDOM(indexHtml, {url: url + '/console/', runScripts: 'outside-only', virtualConsole});
  const w = dom.window;
  const calls = [];
  w.fetch = async p => {
    calls.push(p);
    return new Response('{}');
  };
  Object.defineProperty(w, 'crypto', {value: webcrypto});
  w.TextDecoder = TextDecoder;
  w.TextEncoder = TextEncoder;
  w.eval(dashboardScript);
  w.eval(canvasScript);
  w.eval(versionsScript);
  w.eval(studioScript);
  w.eval(documentsScript);
  w.eval(boardScript);
  w.eval(companiesScript);
  w.eval(filtersScript);
  w.eval(presentScript);
  w.eval(summariesScript);
  w.eval(printsScript);
  w.eval(reportsScript);
  w.eval(appScript);
  const other = new JSDOM('', {url: HOST + '/'}).window;
  w.dispatchEvent(
    new w.MessageEvent('message', {data: {type: 'reporting:token', v: 1, token}, origin: HOST, source: other})
  );
  await sleep(40);
  // The one request is the console's question before sign-in (S15-A, unauthenticated): the message answered nothing.
  assert.deepEqual(calls, ['/api/reporting/v1/sign-in']);
  assert.equal(w.document.getElementById('connection-overlay').hidden, false);
  assert.equal(w.createReportingEmbed, undefined);
  assert.equal(errors.length, 0, errors.join('|'));
  w.close();
});

test('the embed page is the console\'s own views and scripts, byte for byte, and its code never writes markup or posts to "*"', async () => {
  const idsOf = html => [...html.matchAll(/\sid="([^"]+)"/g)].map(m => m[1]);
  const section = (html, id) => {
    const start = html.indexOf('<section class="page" id="' + id + '"');
    assert.ok(start >= 0, id);
    return html.slice(start, html.indexOf('</section>', start) + 10);
  };
  for (const id of ['page-workspace', 'page-dashboard', 'page-documents'])
    assert.equal(section(embedHtml, id), section(indexHtml, id), id + " differs from the console's");
  const consoleIds = new Set(idsOf(indexHtml)),
    embedIds = new Set(idsOf(embedHtml));
  assert.equal(new Set(idsOf(embedHtml)).size, idsOf(embedHtml).length, 'an id is used twice in the embed page');
  // Everything the shared scripts look up is there, except what the embed must not have: the token form, the logout, the navigation of the pages it leaves out.
  const notInEmbed = [
    'logout',
    // The console says what its deployment is, defines datasets (S31-C) and keeps labels (L2); a product's page does none of these.
    'environment',
    'environment-note',
    'page-datasets',
    'page-labels',
    'page-fills',
    'page-audit',
    'audit-refresh',
    'audit-title',
    'audit-lead',
    'audit-scope',
    'audit-empty',
    'audit-table-wrap',
    'audit-who-head',
    'audit-body',
    'audit-more',
    'audit-more-button',
    'connection-list',
    'refresh-connections',
    'connections-title',
    'sh-no-products',
    'connect-form',
    'access-token',
    'connect-button',
    'connect-help',
    'sso',
    'sso-button',
    'sso-or',
    'rail-help',
    'tasks-kind',
    'tasks-state',
    'tasks-more',
    'tasks-more-button',
    'tasks-more-note',
    'page-library',
    'page-issue',
    's-stamp',
    's-print',
    's-undo',
    's-redo',
    'sh-d-issue',
    'sh-d-issue-title',
    'issue-summary',
    'issue-confirm-lead',
    'issue-confirm-note',
    'issue-confirm',
    'issue-void-form',
    'issue-void-summary',
    'issue-void-reason',
    'issue-void-note',
    'issue-void-confirm',
    'sh-d-void',
    'sh-d-void-title',
    'page-tasks',
    'page-system',
    'page-schedules',
    'schedules-refresh',
    'schedules-new',
    'schedules-off',
    'schedules-panel',
    'schedules-lead',
    'schedules-empty',
    'schedules-table-wrap',
    'schedules-body',
    'schedule-runs-panel',
    'schedule-runs-title',
    'schedule-runs-lead',
    'schedule-runs-close',
    'schedule-runs-empty',
    'schedule-runs-wrap',
    'schedule-runs-body',
    'page-admin',
    'admin-refresh',
    'admin-summary',
    'admin-check',
    'admin-connections',
    'admin-bindings',
    'admin-delivery',
    'rp-d-versions',
    'rp-d-versions-title',
    'rp-version-list',
    'rp-version-empty',
    'rp-version-card',
    'rp-vd-title',
    'rp-vd-note',
    'rp-ver-restore',
    'rp-ver-publish',
    'rp-release-withdraw',
    'rp-version-note',
    'rp-d-publish',
    'rp-d-publish-title',
    'rp-publish-summary',
    'rp-publish-note',
    'rp-publish-confirm',
    'sc-d-new',
    'sc-d-new-title',
    'sc-form',
    'sc-query',
    'sc-name',
    'sc-frequency',
    'sc-weekday-field',
    'sc-weekday',
    'sc-day-field',
    'sc-day',
    'sc-at',
    'sc-timezone',
    'sc-asof',
    'sc-asof-field',
    'sc-dates',
    'sc-lead',
    'sc-format',
    'sc-error',
    'sc-create',
    'sh-data-chip',
    'sh-data-text',
    'sh-data-kind',
    'sh-d-data',
    'sh-d-data-title',
    'sh-query-slot',
    'sh-d-tasks',
    'sh-d-tasks-title',
    'sh-tasks-slot',
    'sh-tasks-foot',
    // ADR 0037: the console's shell (the groups of its rail, the drawer of a phone, the account), its list of dashboards and the question
    // before unsaved work is left: the parent page has its own.
    'account',
    'app-rail',
    'nav-admin',
    'nav-dashboard',
    'nav-documents',
    'nav-make',
    'nav-scrim',
    'nav-toggle',
    'nav-use',
    'page-boards',
    's-menu',
    'sh-d-unsaved',
    'sh-d-unsaved-title',
    'sh-unsaved-go',
    'sh-unsaved-stay',
    'sh-unsaved-text',
  ];
  assert.deepEqual([...consoleIds].filter(id => !embedIds.has(id)).sort(), notInEmbed.sort());
  assert.deepEqual([...embedIds].filter(id => !consoleIds.has(id)).sort(), [
    'embed-inert',
    'embed-retry',
    'embed-state',
  ]);
  for (const html of [embedHtml]) {
    const lower = html.toLowerCase();
    for (const banned of [
      '<style',
      ' style=',
      ' onclick=',
      ' onload=',
      ' onerror=',
      'javascript:',
      '<iframe',
      '<form',
      '<a ',
    ])
      assert.equal(lower.includes(banned), false, 'the embed page contains ' + banned);
    assert.equal(
      [...html.matchAll(/<script/g)].length,
      [...html.matchAll(/<script src="\/console\/[a-z-]+\.js" defer>/g)].length
    );
  }
  for (const [name, code] of [
    ['app.js', appScript],
    ['embed.js', embedScript],
    ['dashboard.js', dashboardScript],
    ['documents.js', documentsScript],
    ['versions.js', versionsScript],
    ['lang.js', languageScript],
    ['filters.js', filtersScript],
    ['summaries.js', summariesScript],
    ['prints.js', printsScript],
    ['reports.js', reportsScript],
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
    ])
      assert.equal(pattern.test(code), false, name + ' contains ' + pattern);
  }
  // One door out, with the origin it was served for: no wildcard target anywhere, and no other posting code.
  assert.equal([...embedScript.matchAll(/postMessage\(/g)].length, 1);
  assert.match(embedScript, /parent\.postMessage\(Object\.assign\(\{type: '', v: 1\}, fields\), origin\)/);
  for (const [name, code] of [
    ['app.js', appScript],
    ['embed.js', embedScript],
    ['dashboard.js', dashboardScript],
    ['documents.js', documentsScript],
    ['studio.js', studioScript],
    ['versions.js', versionsScript],
    ['canvas.js', canvasScript],
    ['en.js', englishScript],
    ['lang.js', languageScript],
    ['filters.js', filtersScript],
    ['summaries.js', summariesScript],
    ['prints.js', printsScript],
    ['reports.js', reportsScript],
  ]) {
    assert.equal(/postMessage\(/.test(code) && name !== 'embed.js', false, name + ' posts a message');
    assert.equal(/['"`]\*['"`]\s*\)/.test(code.replace(/\/\*[\s\S]*?\*\//g, '')), false, name + ' has a "*" argument');
    // S15-A (ADR 0019): the one exception is app.js's sign-in entry, under its one key, for one navigation to the provider.
    // S17-A (docs/S17A_SCOPE.md): lang.js keeps the console's language under its one key, and only the choice of English.
    const own =
      name === 'app.js'
        ? code.replace(/sessionStorage\.(getItem|setItem|removeItem)\(signInKey\b/g, '')
        : name === 'lang.js'
          ? code.replace(/localStorage\.(getItem|setItem|removeItem)\(KEY\b/g, '')
          : code;
    assert.equal(
      /localStorage|sessionStorage|indexedDB|document\.cookie|caches\./.test(own),
      false,
      name + ' uses storage'
    );
  }
  // The token has one place to go in app.js: the Authorization header of attempt().
  const uses = [...appScript.matchAll(/state\.token/g)].length,
    headerUses = [...appScript.matchAll(/'Bearer '\s*\+/g)].length;
  assert.equal(headerUses, 1);
  assert.ok(uses > 0);
  assert.equal(/location\.(search|hash)[^;]*token/i.test(appScript + embedScript), false);
  assert.equal(/history\.(push|replace)State/.test(embedScript), false);
});

// A quota refusal (S04-D) is the caller's own limit, not an error of the frame: the page names it for the user and tells the host nothing,
// so that reporting:error stays the closed list of the frame's failures.
test('the embed page shows a quota refusal and does not post it to the host', async () => {
  for (const quota of ['jobs_in_flight', 'stored_results', 'admissions_per_hour', 'queries_in_flight', 'stored_rows']) {
    const a = await embedPage({
      view: 'report',
      resource: {dataset: DATASET.id + '@' + DATASET.version},
      intercept: async (path, options) => {
        if (path.endsWith('/snapshot-jobs') && options.method === 'POST')
          return new Response(JSON.stringify({error: 'QUOTA_EXCEEDED', quota}), {
            status: 429,
            headers: {'Content-Type': 'application/json', 'Retry-After': '60'},
          });
      },
    });
    try {
      a.give();
      await a.connected();
      await queried(a);
      const before = a.sent.length;
      a.click('snapshot');
      await until(
        () =>
          a.trace.some(t => t.path.endsWith('/snapshot-jobs')) && !a.$('notice').hidden && !a.$('snapshot').disabled,
        'quota notice'
      );
      assert.match(
        a.$('notice').textContent,
        {
          jobs_in_flight: /已达到进行中任务上限 \(1000\)/,
          stored_results: /已达到保留结果上限 \(100000\)/,
          admissions_per_hour: /已达到每小时提交上限 \(100000\)/,
          queries_in_flight: /查询进行中过多 \(64\)，请稍后再试/,
          stored_rows: /可保留的行数 \(5000000\)/,
        }[quota]
      );
      assert.equal(a.messages('reporting:error').length, 0, 'no error code reaches the host');
      assert.equal(
        JSON.stringify(a.sent.slice(before)).includes('quota'),
        false,
        'nothing about the quota reaches the host'
      );
      assert.equal(a.$('result-table-wrap').hidden, false, 'the page stays as it was');
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  }
});

// S06-A: the embed page shows the same studio (the section is byte for byte the console's, tested above); the wordmark is what the embed hides, the
// query form waits in the start card until the data is there, and the publish confirmation reports to the parent like the old button.
test('the embedded studio: the query form is in its start card, the wordmark is the one link out and is hidden, and publishing through the confirmation tells the parent', async () => {
  const id = await seedTemplate('Studio title');
  const a = await embedPage({view: 'document-designer', resource: {template: id}});
  try {
    const css = await readFile(join(root, 'console/assets/embed.css'), 'utf8');
    assert.match(css, /\.embed \[data-open\]\s*\{\s*display:\s*none/);
    assert.deepEqual(
      [...a.w.document.querySelectorAll('#page-documents [data-open]')].map(e => e.id),
      ['st-wordmark', 'st-start-open', 'st-leave'].filter(i => a.$(i)),
      "the controls that open another console page are the wordmark, the start card's button and the chooser's way out; the embed hides every one of them"
    );
    a.give();
    await a.connected();
    await until(() => a.$('query-dataset').value === DATASET.id + '@' + DATASET.version, 'dataset of the template');
    assert.equal(
      a.$('st-start').contains(a.w.document.querySelector('.query-panel')),
      true,
      'the query form waits in the start card'
    );
    assert.equal(a.$('st-start').hidden, false);
    await queried(a);
    await until(() => a.$('doc-server-status').textContent.includes('正在编辑模板 ' + id), 'template opened');
    assert.equal(a.$('st-start').hidden, true, 'the data is here: the canvas takes over');
    assert.equal(a.$('st-state').textContent, '已保存 v1');
    a.$('st-publish').click();
    await until(() => !a.$('st-pub-confirm').disabled, 'confirmation ready');
    a.$('st-pub-confirm').click();
    await until(() => a.$('st-state').textContent === '已发布 v1' && !a.$('preview').disabled, 'published');
    assert.deepEqual(
      a.messages('reporting:event').map(m => [m.name, m.template_id, m.version]),
      [['published', id, 1]]
    );
    assert.equal(a.$('st-state').textContent, '已发布 v1');
    // The parameters drawer takes the form over from the start card and gives it back.
    a.$('st-ctx-params').click();
    assert.equal(a.$('st-query-slot').contains(a.w.document.querySelector('.query-panel')), true);
    a.w.document.activeElement.dispatchEvent(
      new a.w.KeyboardEvent('keydown', {key: 'Escape', bubbles: true, cancelable: true})
    );
    assert.equal(
      a.$('st-start').contains(a.w.document.querySelector('.query-panel')),
      true,
      'it goes back where it was'
    );
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// S06-B part 3: the template centre is a page of the console only. The embed page has no page for it, loads none of its code, shares no new section
// (the sections above are still byte for byte the console's), and its studio keeps the template chooser as the crumb's way to other templates.
test('the embed page is not touched by the template centre: no page, no script, no stylesheet, and the crumb still opens the chooser', async () => {
  assert.equal(/page-library|library\.(js|css)|page-issue|issue\.js/.test(embedHtml), false);
  assert.equal(/library\.(js|css)/.test(indexHtml), true);
  assert.match(indexHtml, /id="page-library"/);
  const section = (html, id) => {
    const start = html.indexOf('<section class="page" id="' + id + '"');
    assert.ok(start >= 0, id);
    return html.slice(start, html.indexOf('</section>', start) + 10);
  };
  for (const id of ['page-workspace', 'page-dashboard', 'page-documents'])
    assert.equal(section(embedHtml, id), section(indexHtml, id), id + " differs from the console's");
  assert.equal(/createReportingLibrary|openPage\('library'\)/.test(embedScript), false);
  const id = await seedTemplate('Centre-free title');
  const a = await embedPage({view: 'document-designer', resource: {template: id}});
  try {
    assert.equal(a.w.createReportingLibrary, undefined);
    assert.equal(a.$('page-library'), null);
    a.give();
    await a.connected();
    await queried(a);
    await until(() => a.$('doc-server-status').textContent.includes('正在编辑模板 ' + id), 'template opened');
    a.$('st-crumb').click();
    assert.equal(
      a.$('st-d-chooser').classList.contains('open'),
      true,
      'with no centre in the embed, the crumb opens the template chooser'
    );
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// S06-C: the embed page shows the same dashboard studio (the section is byte for byte the console's, tested above); the query form waits in the
// start card until the data is there; the controls that open another console page all carry data-open, which the embed's one rule hides; no chrome.
test('the embedded dashboard studio: the query form waits in its start card, the studio takes the frame without the console chrome, and the controls that open another page are the hidden ones', async () => {
  const id = await seedDashboard();
  const a = await embedPage({view: 'dashboard', resource: {dashboard: id}});
  try {
    a.give();
    await a.connected();
    await until(() => a.$('query-dataset').value === DATASET.id + '@' + DATASET.version, 'dataset of the dashboard');
    assert.equal(a.w.document.body.classList.contains('board-on'), true, 'the dashboard studio is on');
    assert.equal(
      a.$('bd-start').contains(a.w.document.querySelector('.query-panel')),
      true,
      'the query form waits in the start card'
    );
    assert.equal(a.$('bd-start').hidden, false);
    assert.equal(a.$('bd-state').textContent, '还没有数据');
    assert.deepEqual(
      [...a.w.document.querySelectorAll('#page-dashboard [data-open]')].map(e => e.id || e.textContent.trim()),
      ['bd-wordmark', 'bd-crumb', 'bd-start-open'],
      "the controls that open another console page: the wordmark, the crumb and the start card's; the embed hides both (S07-A: the data buttons open the console's drawer and are hidden here by the page's other rule)"
    );
    assert.deepEqual(
      [...a.w.document.querySelectorAll('#page-dashboard [data-act="data"]')].map(e => e.id),
      ['bd-data-open', 'bd-ctx-data'],
      "the data buttons: the data panel's, the context bar's"
    );
    assert.match(
      await readFile(join(root, 'console/assets/embed.css'), 'utf8'),
      /\.embed #page-dashboard \[data-act="data"\]\s*\{\s*display:\s*none/
    );
    assert.equal(
      a.w.document.querySelector('.console-header, .console-nav, nav[aria-label="主导航"], .console-footer'),
      null,
      'no console chrome in the frame'
    );
    await queried(a);
    await until(
      () => a.$('board-widgets').children.length === 1 && a.$('board-server-status').textContent.includes(id),
      'dashboard opened'
    );
    assert.equal(a.$('bd-start').hidden, true, 'the data is here: the desk takes over');
    assert.equal(a.$('bd-desk').hidden, false);
    assert.equal(a.$('bd-state').textContent, '已保存 v1');
    assert.equal(a.$('bd-status-count').textContent, '1 / 12 个组件');
    assert.match(a.$('bd-ctx-source').textContent, /^应收余额 · /);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// S09-D (ADR 0015 decision 4): the embed page's query panel behaves as the console's: the source's directory makes 公司 a picker of the
// companies by name, the id secondary, the one company chosen; the wire carries ids; a product without the directory keeps the text field.
// The names cross to the frame and nowhere else: nothing of them goes to the parent page.
test("S09-D: the embed page's 公司 is the same picker as the console's, ids on the wire, nothing of it told to the parent; without the directory the text field", async () => {
  const bodies = [];
  const a = await embedPage({
    view: 'report',
    companies: true,
    intercept: async (path, options) => {
      if (path.endsWith('/queries') && options?.method === 'POST') bodies.push(JSON.parse(options.body));
    },
  });
  try {
    assert.match(
      embedHtml,
      /<script src="\/console\/companies\.js" defer>/,
      'the embed page loads the picker before app.js'
    );
    assert.ok(embedHtml.indexOf('companies.js') < embedHtml.indexOf('app.js'));
    assert.ok(embedHtml.indexOf('present.js') < embedHtml.indexOf('app.js'));
    a.give();
    await a.connected();
    const picker = a.$('query-companies-picker');
    await until(() => !picker.hidden, 'the picker');
    const option = a.$('query-companies-list').querySelector('.company-option');
    assert.equal(option.querySelector('.company-name').textContent, '演示公司');
    assert.equal(option.querySelector('.company-id').textContent, 'company_demo');
    assert.equal(option.querySelector('input[type=checkbox]').checked, true, 'the one company is chosen');
    assert.equal(a.$('query-companies').hidden, true, 'a complete directory has no typed line');
    assert.equal(a.trace.filter(t => /\/companies\?integration_id=/.test(t.path)).length, 1, 'asked once');
    a.click('preview');
    await until(() => !a.$('result-table-wrap').hidden && !a.$('preview').disabled, 'query result');
    assert.deepEqual(bodies.at(-1).company_ids, ['company_demo'], 'ids on the wire');
    assert.equal(JSON.stringify(a.sent).includes('演示公司'), false, 'no name goes to the parent');
    assert.equal(JSON.stringify(a.sent).includes('company_demo'), false);
    assert.equal(a.w.localStorage.length, 0);
    assert.equal(a.w.sessionStorage.length, 0);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
  const b = await embedPage({view: 'report'});
  try {
    b.give();
    await b.connected();
    assert.equal(b.$('query-companies-picker').hidden, true, 'without the directory: no picker');
    assert.equal(b.$('query-companies').hidden, false, 'the text field of ids as before');
    await queried(b);
    assert.equal(b.errors.length, 0, b.errors.join('|'));
  } finally {
    b.close();
  }
});

// S20-B (ADR 0023 decision 5): the embed page's query panel has the console's filters and sort (the section is the console's own, byte
// for byte, and filters.js is loaded before app.js): built from the dataset's declaration, sent in the server's form, the narrowed
// rows and totals back from the real server. A filter's field and values are the user's query: nothing of them goes to the parent page.
test("S20-B: the embed page's query panel filters and sorts as the console's does: the blocks from the declaration, the server's form on the wire, the narrowed rows and totals, nothing of it told to the parent; a designer view has them with its panel", async () => {
  const bodies = [];
  const offers = (a, id) => [...a.$(id).querySelectorAll('button')];
  const row = (a, list, field) => [...a.$(list).children].find(r => r.dataset.field === field);
  const a = await embedPage({
    view: 'report',
    companies: true,
    intercept: async (path, options) => {
      if (/\/(queries|snapshot-jobs)$/.test(path) && options?.method === 'POST') bodies.push(JSON.parse(options.body));
    },
  });
  try {
    assert.match(embedHtml, /<script src="\/console\/filters\.js" defer>/);
    assert.ok(
      embedHtml.indexOf('filters.js') < embedHtml.indexOf('app.js'),
      'the embed page loads the blocks before app.js'
    );
    a.give();
    await a.connected();
    assert.equal(a.$('query-narrow').hidden, false);
    assert.deepEqual(
      offers(a, 'query-filter-add').map(b => b.textContent),
      ['客户', '账龄区间', '应收余额']
    );
    assert.deepEqual(
      offers(a, 'query-sort-add').map(b => b.textContent),
      ['应收余额', '客户']
    );
    // 账龄区间 属于 1_30、31_60, the largest balance first. Until the filter has a value the query waits and says why.
    offers(a, 'query-filter-add')
      .find(b => b.dataset.field === 'aging.bucket')
      .click();
    const bucket = row(a, 'query-filter-rows', 'aging.bucket');
    assert.equal(bucket.querySelector('.narrow-name').textContent, '账龄区间');
    assert.equal(bucket.querySelector('.narrow-id').textContent, 'aging.bucket');
    assert.equal(a.$('preview').disabled, true);
    assert.equal(a.$('snapshot').disabled, true);
    assert.equal(a.$('query-hint').textContent, '筛选“账龄区间”还没有值：填写或移除它才能查询。');
    assert.equal(a.$('query-hint').hidden, false);
    bucket.querySelector('input[type=radio][value="in"]').click();
    for (const value of ['31_60', '1_30']) bucket.querySelector('input[type=checkbox][value="' + value + '"]').click();
    offers(a, 'query-sort-add')
      .find(b => b.dataset.field === 'ar.open_balance')
      .click();
    row(a, 'query-sort-rows', 'ar.open_balance').querySelector('input[type=radio][value="desc"]').click();
    assert.equal(a.$('query-hint').hidden, true);
    assert.equal(a.$('preview').disabled, false);
    a.click('preview');
    await until(() => !a.$('result-table-wrap').hidden && !a.$('preview').disabled, 'the narrowed result');
    assert.deepEqual(bodies[0].filters, [{field: 'aging.bucket', operator: 'in', value: '["1_30","31_60"]'}]);
    assert.deepEqual(bodies[0].sort, [{field: 'ar.open_balance', direction: 'desc'}]);
    const rows = () => [...a.$('result-table').tBodies[0].rows].map(r => [...r.cells].map(c => c.textContent));
    assert.deepEqual(rows(), [
      ['customer_c', '31_60', '9,007,199,254,740,893.00'],
      ['customer_b', '1_30', '-0.24'],
    ]);
    assert.equal(a.$('result-summary').querySelector('small').textContent, '应收余额 · 筛选后范围合计 / CNY');
    assert.equal(a.$('result-summary').querySelector('strong').textContent, '9,007,199,254,740,892.76');
    assert.equal(
      a.$('result-subtitle').textContent,
      '当前显示 2 行 · 这就是全部 · 已按 1 个筛选缩小范围，合计是筛选后的范围'
    );
    assert.deepEqual([...a.$('result-evidence').children].map(s => s.textContent).slice(0, 3), [
      '范围已缩小：行与合计只含符合全部筛选的数据',
      '筛选：账龄区间 属于 1_30、31_60',
      '排序：按应收余额降序',
    ]);
    // The snapshot freezes the same query.
    a.click('snapshot');
    await until(() => a.$('result-kind').textContent === '已取数' && !a.$('export').disabled, 'the narrowed snapshot');
    assert.deepEqual([bodies[1].filters, bodies[1].sort], [bodies[0].filters, bodies[0].sort]);
    assert.deepEqual(rows(), [
      ['customer_c', '31_60', '9,007,199,254,740,893.00'],
      ['customer_b', '1_30', '-0.24'],
    ]);
    // The parent page learns nothing of the filters, the sort or the rows.
    const told = JSON.stringify(a.sent);
    for (const word of ['aging.bucket', '1_30', '31_60', 'ar.open_balance', '账龄区间', '筛选', 'customer_'])
      assert.equal(told.includes(word), false, 'told to the parent: ' + word);
    assert.equal(a.w.localStorage.length, 0);
    assert.equal(a.w.sessionStorage.length, 0);
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
  // The dashboard view: the query panel sits above the view with its blocks, for the dataset the dashboard is bound to.
  const b = await embedPage({view: 'dashboard', resource: {dashboard: await seedDashboard()}, companies: true});
  try {
    b.give();
    await b.connected();
    const panel = b.w.document.querySelector('.query-panel');
    assert.equal(panel.closest('.page').id, 'page-dashboard');
    assert.equal(panel.contains(b.$('query-narrow')), true);
    assert.equal(b.$('query-narrow').hidden, false);
    assert.deepEqual(
      offers(b, 'query-filter-add').map(e => e.textContent),
      ['客户', '账龄区间', '应收余额']
    );
    offers(b, 'query-sort-add')
      .find(e => e.dataset.field === 'customer.id')
      .click();
    b.click('preview');
    await until(() => !b.$('result-table-wrap').hidden && !b.$('preview').disabled, 'the ordered result');
    assert.equal(b.errors.length, 0, b.errors.join('|'));
  } finally {
    b.close();
  }
});

// S23-B: the embedded report view shares the layout designer (the section is byte for byte the console's, tested above): its new controls
// are there, and a 1.1 choice shows the table as the exports print it.
test('the embedded report view shares the layout designer: its controls, the title above the table and the formatted metric', async () => {
  const a = await embedPage({view: 'report'});
  try {
    a.give();
    await a.connected();
    await queried(a);
    for (const id of ['layout-title', 'layout-footnote', 'layout-subtotals', 'layout-mark-add', 'ly-d-export'])
      assert.ok(a.$(id), id + ' is in the embed page');
    assert.equal(a.$('result-table').tBodies[0].rows[2].cells[2].textContent, '9,007,199,254,740,893.00');
    a.$('layout-title').value = '嵌入的报表';
    a.$('layout-title').dispatchEvent(new a.w.Event('input', {bubbles: true}));
    assert.equal(a.$('result-layout-title').hidden, false);
    assert.equal(a.$('result-layout-title').textContent, '嵌入的报表');
    assert.equal(a.$('result-table').tBodies[0].rows[2].cells[2].textContent, '9,007,199,254,740,893.00');
    assert.equal(a.$('result-table').tBodies[0].rows[2].cells[2].title, '9007199254740893.00');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
  } finally {
    a.close();
  }
});

// ---- S28-E: one report in a product's page --------------------------------------------------------------------------------------------
async function seedReport({publish = true, parameters} = {}) {
  const answer = async (secret, path, body) => {
    const r = await api(path, {
      method: 'POST',
      body: JSON.stringify(body),
      headers: {Authorization: 'Bearer ' + secret},
    });
    assert.ok(r.ok, path + ' ' + r.status);
    return r.json();
  };
  const {id} = await answer(token, '/team/reports', {
    id: '',
    expected_version: 0,
    config: {
      schema_version: '1.0',
      name: '嵌入的应收',
      binding: {integration_id: FINANCE, dataset: DATASET},
      parameters: parameters || [
        {id: 'company', label: '公司', required: true, target: {kind: 'companies'}},
        {id: 'as_of', label: '截止日期', required: true, target: {kind: 'as_of'}, default: {relative: 'yesterday'}},
      ],
      fixed: {},
      presentations: [{kind: 'table', table: {columns: [{id: 'customer.id', align: 'left', label: '客户'}]}}],
      export_formats: ['xlsx'],
    },
  });
  if (publish)
    await answer(colleague, '/team/reports/' + id + '/release', {action: 'publish', version: 1, expected_revision: 0});
  return id;
}

test('S28-E: a product puts one published report in its page: the reader fills its conditions, runs it and takes the file, and meets no list, no workbench and no other version', async () => {
  const id = await seedReport();
  const a = await embedPage({view: 'report', resource: {report: id}, companies: true});
  try {
    const active = a.w.document.activeElement;
    a.give();
    await until(() => a.$('report-run'), 'the report');
    assert.equal(a.$('page-reports').hidden, false);
    for (const page of ['workspace', 'dashboard', 'documents']) assert.equal(a.$('page-' + page).hidden, true, page);
    assert.equal(a.$('report-name').textContent, '嵌入的应收');
    assert.equal(a.w.document.activeElement, active, "the focus stays the product page's");
    // The token is a designer's: what is shown is what is published, without the tools of whoever works on it.
    for (const absent of ['report-version', 'report-edit', 'report-versions', 'report-publish', 'report-schedule'])
      assert.equal(a.$(absent), null, absent);
    assert.equal(a.w.document.querySelector('.report-back'), null, 'there is no list to go back to');
    assert.equal(a.$('reports-list-view').hidden, true);
    assert.equal(
      a.trace.some(t => /\/reports(\?|$)/.test(t.path)),
      false,
      'nor is it asked for'
    );
    // The product's frame has no allow-forms: a browser would stop a submission before the page hears of it, so 运行 is no submit button.
    assert.equal(a.$('report-form').querySelector('button:not([type]),button[type=submit],input[type=submit]'), null);
    a.click('report-run');
    await until(() => a.$('report-table'), 'the table');
    assert.deepEqual(
      [...a.$('report-table').tBodies[0].rows].map(r => r.cells[0].textContent),
      ['customer_a', 'customer_b', 'customer_c']
    );
    a.click('report-export-xlsx');
    await until(() => a.downloads.length === 1, 'the file');
    assert.equal(a.downloads[0].name, '嵌入的应收.xlsx');
    const runs = () => a.trace.filter(t => t.method === 'POST' && t.path.endsWith('/runs')).length;
    assert.equal(runs(), 1);
    await until(() => !a.$('report-run').disabled, 'the page at rest');
    const enter = new a.w.KeyboardEvent('keydown', {key: 'Enter', bubbles: true, cancelable: true});
    a.$('report-form').querySelector('input').dispatchEvent(enter);
    assert.equal(enter.defaultPrevented, true);
    await until(
      () => runs() === 2 && a.$('report-table') && !a.$('report-run').disabled,
      'Enter in a field runs it too'
    );
    assert.deepEqual(a.messages('reporting:error'), []);
    assert.doesNotMatch(JSON.stringify(a.sent), /customer_|嵌入的应收|company_demo/, 'no value crosses');
    assert.equal(a.errors.length, 0, a.errors.join('|'));
    // Another person's token starts over: nothing of the first stays, and the report is there for them too.
    a.give(reader);
    await until(() => a.$('report-run') && !a.$('report-table'), 'started over');
    assert.equal(a.$('page-reports').textContent.includes('customer_a'), false);
  } finally {
    a.close();
  }
});

test("S28-E: a report that is not published, not there or not of the frame's product is one refusal, and the product page hears its class", async () => {
  for (const [what, resource, integration] of [
    ['a draft', {report: await seedReport({publish: false})}, FINANCE],
    ['unknown', {report: '0'.repeat(32)}, FINANCE],
    ["another product's", {report: await seedReport()}, SHIPMENT],
  ]) {
    const a = await embedPage({view: 'report', resource, integration});
    try {
      a.give();
      await until(() => a.$('reports-one-view').querySelector('.empty'), what);
      assert.match(a.$('reports-one-view').textContent, /没有这张报表，或它已经撤回/, what);
      assert.doesNotMatch(a.$('reports-one-view').textContent, /嵌入的应收/, what);
      assert.deepEqual(
        a.messages('reporting:error').map(m => m.code),
        ['RESOURCE_UNAVAILABLE'],
        what
      );
      assert.equal(a.errors.length, 0, a.errors.join('|'));
    } finally {
      a.close();
    }
  }
});

test('S28-E: the address of a report view names a dataset or a report, never both', () => {
  const w = new JSDOM('', {url: HOST + '/', runScripts: 'outside-only'}).window;
  w.eval(embedScript);
  const base = '?integration=' + FINANCE + '&parent=' + encodeURIComponent(HOST),
    id = 'a'.repeat(32);
  const read = extra => w.reportingEmbedRequest('/embed/report', base + extra);
  assert.deepEqual(JSON.parse(JSON.stringify(read('&report=' + id))), {
    page: 'reports',
    integration: FINANCE,
    parent: HOST,
    resource: {kind: 'report', id, version: 0},
  });
  assert.equal(read('&dataset=receivables.aging').page, 'workspace');
  for (const wrong of [
    '',
    '&report=',
    '&report=' + id + 'a',
    '&report=' + id + '&dataset=x',
    '&report=' + id + '&version=1',
  ])
    assert.equal(read(wrong), null, wrong);
  assert.equal(w.reportingEmbedRequest('/embed/dashboard', base + '&report=' + id), null);
  assert.equal(w.reportingEmbedRequest('constructor', base + '&report=' + id), null);
});
