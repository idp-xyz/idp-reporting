// S31-C (docs/S31C_SCOPE.md): the datasets page in jsdom against the real Go server, whose demo reads a few synthetic tables itself
// (-direct demonstration). A modeler makes a dataset, a second one publishes it, a reader sees their own warehouse. Software DOM tests,
// not browser/visual QA (scripts/ux_baseline_s07.mjs walks the same way in a real browser, against a real database).
import {test, before, after} from 'node:test';
import assert from 'node:assert/strict';
import {readFile, mkdtemp, rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join, resolve} from 'node:path';
import {spawn, execFileSync} from 'node:child_process';
import {randomBytes, webcrypto} from 'node:crypto';
import {JSDOM, VirtualConsole} from 'jsdom';
import {SCRIPTS} from '../scripts/i18n_extract.mjs';

const root = resolve(import.meta.dirname, '..'),
  assets = join(root, 'console/assets');
const html = await readFile(join(assets, 'index.html'), 'utf8');
const scripts = {};
// index.html's order, which is the order the page loads them in.
const ORDER = [...html.matchAll(/<script[^>]* src="[^"]*?([a-z-]+\.js)[^"]*"/g)].map(m => m[1]);
for (const name of ORDER) scripts[name] = await readFile(join(assets, name), 'utf8');
const people = {
  maker: randomBytes(32).toString('hex'),
  colleague: randomBytes(32).toString('hex'),
  reader: randomBytes(32).toString('hex'),
};
const PRODUCT = 'warehouse-direct-demo',
  API = '/data-sources/' + PRODUCT;
let temporary, child, url;
const sleep = ms => new Promise(done => setTimeout(done, ms));
async function until(fn, label, limit = 8000) {
  const end = Date.now() + limit;
  while (Date.now() < end) {
    if (fn()) return;
    await sleep(15);
  }
  throw new Error('DOM condition not reached: ' + label);
}
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), 'reporting-s31c-dom-'));
  execFileSync(
    process.env.REPORTING_GO || 'go',
    ['build', '-o', join(temporary, 'reporting-demo'), './cmd/reporting-demo'],
    {cwd: root, env: {...process.env, GOTOOLCHAIN: 'local'}, stdio: ['ignore', 'pipe', 'pipe'], timeout: 120000}
  );
  const kept = name => ['-' + name + '-directory', join(temporary, name)];
  child = spawn(
    join(temporary, 'reporting-demo'),
    [
      '-profile',
      'contract-simulator',
      '-memory',
      '-listen',
      '127.0.0.1:0',
      '-direct',
      'demonstration',
      '-files',
    ].concat(kept('layout'), kept('dashboard'), kept('template'), kept('background')),
    {
      cwd: root,
      env: {
        ...process.env,
        REPORTING_DEMO_TOKEN: people.maker,
        REPORTING_DEMO_COLLEAGUE_TOKEN: people.colleague,
        REPORTING_DEMO_READER_TOKEN: people.reader,
      },
      stdio: ['ignore', 'ignore', 'pipe'],
    }
  );
  url = await new Promise((done, fail) => {
    let seen = '';
    const timer = setTimeout(() => fail(new Error('Go fixture startup timeout')), 60000);
    child.stderr.on('data', chunk => {
      if (seen === null) return;
      seen += chunk;
      const m = /listening at (http:\/\/127\.0\.0\.1:\d+)/.exec(seen);
      if (m) {
        clearTimeout(timer);
        seen = null;
        done(m[1]);
      }
    });
    child.once('exit', () => {
      clearTimeout(timer);
      if (seen !== null) fail(new Error('Go fixture did not start: ' + seen.slice(-400)));
    });
  });
});
after(async () => {
  if (child && child.exitCode === null) {
    child.kill('SIGTERM');
    await new Promise(done => child.once('exit', done));
  }
  if (temporary) await rm(temporary, {recursive: true});
});

async function api(person, method, path, body) {
  const answer = await fetch(url + '/api/reporting/v1' + path, {
    method,
    headers: {
      Authorization: 'Bearer ' + people[person],
      ...(body ? {'Content-Type': 'application/json'} : {}),
      ...(method === 'POST' ? {'Idempotency-Key': webcrypto.randomUUID()} : {}),
    },
    body: body ? JSON.stringify(body) : undefined,
  });
  const text = await answer.text();
  return {status: answer.status, body: text ? JSON.parse(text) : null};
}
const answered = (body, status = 200) =>
  new Response(JSON.stringify(body), {status, headers: {'Content-Type': 'application/json'}});

// The console with one person signed in. intercept answers a request in the server's place, or nothing; sent keeps the page's own requests.
async function opened(person, intercept, search = '') {
  const errors = [],
    sent = [],
    virtualConsole = new VirtualConsole();
  virtualConsole.on('jsdomError', error => {
    if (!error.message.includes('navigation')) errors.push(error.message);
  });
  const dom = new JSDOM(html, {
    url: url + '/console/' + search,
    runScripts: 'outside-only',
    pretendToBeVisual: true,
    virtualConsole,
  });
  const w = dom.window;
  Object.defineProperty(w, 'crypto', {value: webcrypto});
  Object.assign(w, {TextDecoder, TextEncoder, Blob, AbortController});
  w.URL.createObjectURL = () => 'blob:fixture';
  w.URL.revokeObjectURL = () => {};
  w.HTMLAnchorElement.prototype.click = function () {};
  w.fetch = async (path, options) => {
    const at = String(path);
    if (at.includes('/data-sources'))
      sent.push({
        method: (options && options.method) || 'GET',
        path: at.replace('/api/reporting/v1', ''),
        body: options && options.body ? JSON.parse(options.body) : null,
      });
    return (intercept && (await intercept(at, options))) || fetch(url + at, options);
  };
  for (const name of ORDER) w.eval(scripts[name]);
  const $ = id => w.document.getElementById(id),
    page = $('page-datasets');
  const fire = (el, type) => el.dispatchEvent(new w.Event(type, {bubbles: true, cancelable: true}));
  const a = {
    w,
    $,
    page,
    sent,
    errors,
    text: () => page.textContent.replace(/\s+/g, ' '),
    notice: () => $('notice').textContent,
    type(id, value) {
      $(id).value = value;
      fire($(id), 'input');
    },
    choose(id, value) {
      $(id).value = value;
      assert.equal($(id).value, value, id + ' has no such choice');
      fire($(id), 'change');
    },
    tick(id, on) {
      assert.notEqual($(id).checked, on, id + ' is already so');
      $(id).click();
    },
    press(id) {
      assert.equal($(id).disabled, false, id + ' is disabled');
      $(id).click();
    },
    named: name => [...page.querySelectorAll('button')].find(b => b.textContent === name || b.title === name),
    go: name => w.document.querySelector('[data-page="' + name + '"]').click(),
    // The control of a column's row: column('freight', 'more').
    column(id, control) {
      const row = page.querySelector('tr[data-column="' + id + '"]');
      return control ? $(row.querySelector('input').id.replace(/label$/, control)) : row;
    },
    order: () => [...page.querySelectorAll('tr[data-column]')].map(r => r.dataset.column),
    async signIn(who) {
      $('access-token').value = people[who];
      fire($('access-token'), 'input');
      fire($('connect-form'), 'submit');
      await until(() => $('connection-overlay').hidden, 'signed in');
    },
    // From the list to a new dataset on one relation, its columns proposed.
    async start(relation) {
      a.go('datasets');
      await until(() => $('datasets-new'), 'the list');
      a.press('datasets-new');
      await until(() => $('dataset-relation'), 'the relations');
      a.choose(
        'dataset-relation',
        [...$('dataset-relation').options].find(o => o.textContent.includes(relation)).value
      );
      await until(() => $('dataset-columns'), 'the columns');
    },
    async look() {
      const before = $('dataset-note') && $('dataset-note').textContent;
      a.press('dataset-look');
      await until(() => $('dataset-look') && !$('dataset-look').disabled, 'the preview (' + before + ')');
    },
    rows: () => [...$('dataset-preview-table').tBodies[0].rows].map(r => [...r.cells].map(c => c.textContent)),
    close() {
      w.close();
      assert.deepEqual(errors, []);
    },
  };
  await a.signIn(person);
  return a;
}
const OPERATORS = {
  string: ['eq', 'in', 'contains', 'prefix'],
  number: ['eq', 'ge', 'le', 'between'],
  datetime: ['ge', 'le', 'between'],
};
const both = field => ({field, directions: ['asc', 'desc']});
// What the page makes of warehouse.shipments with nothing changed but whose the rows are: written out, as a person would expect it.
const SHIPMENTS = {
  id: 'shipments',
  name: '发货明细',
  relation: {schema: 'warehouse', name: 'shipments'},
  timezone: 'Asia/Shanghai',
  scope: 'warehouse',
  as_of: {column: 'shipped_on', match: 'on'},
  columns: [
    {id: 'warehouse', label: '仓库代码', role: 'dimension', type: 'string', source: 'warehouse'},
    {id: 'order_no', label: '发货单号', role: 'dimension', type: 'string', source: 'order_no'},
    {id: 'customer_name', label: '客户名称', role: 'dimension', type: 'string', source: 'customer_name'},
    {id: 'carrier', label: '承运商', role: 'dimension', type: 'string', nullable: true, source: 'carrier'},
    {id: 'shipped_on', label: '发货日期', role: 'dimension', type: 'date', source: 'shipped_on'},
    {
      id: 'shipped_at',
      label: '发货时间',
      role: 'dimension',
      type: 'datetime',
      source: 'shipped_at',
      cut_fraction: true,
    },
    {id: 'pieces', label: '件数', role: 'metric', type: 'integer', aggregation: 'sum', source: 'pieces'},
    {
      id: 'weight_kg',
      label: '重量（千克）',
      role: 'metric',
      type: 'decimal',
      scale: 1,
      aggregation: 'sum',
      source: 'weight_kg',
    },
    {
      id: 'freight',
      label: '运费（人民币）',
      role: 'metric',
      type: 'decimal',
      scale: 2,
      nullable: true,
      aggregation: 'sum',
      source: 'freight',
    },
  ],
  filters: [
    {operators: OPERATORS.string, field: 'warehouse'},
    {operators: OPERATORS.string, field: 'order_no'},
    {operators: OPERATORS.string, field: 'customer_name'},
    {operators: [...OPERATORS.string, 'null', 'not_null'], field: 'carrier'},
    {operators: OPERATORS.number, field: 'shipped_on'},
    {operators: OPERATORS.datetime, field: 'shipped_at'},
  ],
  // Eight at most: the figures, the dates, then the first texts.
  sorts: ['warehouse', 'order_no', 'customer_name', 'shipped_on', 'shipped_at', 'pieces', 'weight_kg', 'freight'].map(
    both
  ),
};
async function saved(definition, version = 0) {
  const made = await api('maker', 'POST', API + '/datasets', {expected_version: version, definition});
  assert.equal(made.status, 201, JSON.stringify(made.body));
  return made.body;
}
async function release(person, id, version, action = 'publish') {
  const now = await api(person, 'GET', API + '/datasets/' + id + '/release');
  return api(person, 'POST', API + '/datasets/' + id + '/release', {
    action,
    version,
    expected_revision: now.body.revision,
  });
}
// The shipments of today as the API answers them, for what the page shows of them.
async function today(companies) {
  const day = new Intl.DateTimeFormat('en-CA', {timeZone: 'Asia/Shanghai'}).format(new Date());
  const got = await api('maker', 'POST', API + '/previews', {
    definition: {...SHIPMENTS, id: 'asked'},
    companies,
    as_of: day,
  });
  assert.equal(got.status, 200, JSON.stringify(got.body));
  assert.equal(got.body.problem, undefined);
  return got.body.rows;
}
const cents = text => BigInt(text.replace(/[.,]/g, ''));

test('S31-C: the page loads the scripts the extraction reads, and every script once', () => {
  assert.deepEqual([...new Set(ORDER)], ORDER);
  assert.deepEqual(
    [...SCRIPTS].filter(n => n !== 'embed.js' && !ORDER.includes(n)),
    []
  );
});

test('S31-C: a modeler defines a view, a second one publishes it, a reader sees their own warehouse, a withdrawal closes it', async () => {
  const a = await opened('maker');
  try {
    a.go('datasets');
    await until(() => a.page.querySelector('.empty'), 'no datasets yet');
    assert.match(a.text(), /还没有数据集/);
    await a.start('shipments');
    assert.equal(a.$('dataset-name').value, '发货明细', "the first words of the view's comment");
    assert.equal(a.$('dataset-id').value, 'shipments');
    assert.equal(a.$('dataset-scope').value, '', 'whose the rows are is not guessed');
    assert.deepEqual(
      a.order(),
      SHIPMENTS.columns.map(c => c.id)
    );
    assert.equal(a.column('carrier', 'sort').disabled, true, 'eight columns can be sorted by already');

    // Undecided: neither a look nor a save goes to the server.
    const before = a.sent.length;
    await a.look();
    assert.equal(a.sent.length, before);
    assert.equal(a.$('dataset-scope').getAttribute('aria-invalid'), 'true');
    assert.match(a.text(), /请选择哪一列说明一行属于谁/);
    assert.equal(a.w.document.activeElement, a.$('dataset-scope'), 'the focus goes to what is missing');
    a.press('dataset-save');
    await until(() => !a.$('dataset-save').disabled, 'not saved');
    assert.equal(a.sent.length, before);

    a.choose('dataset-scope', 'warehouse');
    assert.equal(a.$('dataset-scope').hasAttribute('aria-invalid'), false);
    await a.look();
    const look = a.sent.filter(s => s.method === 'POST');
    assert.deepEqual(
      look.map(s => s.path),
      [API + '/checks', API + '/previews']
    );
    assert.deepEqual(look[1].body.definition, SHIPMENTS);
    assert.deepEqual(look[1].body.companies, ['*']);
    const all = await today(['*']),
      shown = a.rows();
    assert.deepEqual(
      shown.map(r => r[1]),
      all.map(r => r[1])
    );
    assert.deepEqual([...new Set(shown.map(r => r[0]))], ['SH01', 'SH02', 'CD01']);
    // The exact figures: the digits of the source, grouped by thousands at most.
    assert.deepEqual(
      shown.map(r => r[7].replace(/,/g, '')),
      all.map(r => r[7])
    );
    assert.equal(
      shown.some(r => r[8] === '' && r[3] === ''),
      true,
      'a shipment without a carrier has no freight and shows none'
    );
    a.choose('dataset-preview-company', 'CD01');
    await a.look();
    assert.deepEqual([...new Set(a.rows().map(r => r[0]))], ['CD01']);

    a.press('dataset-save');
    await until(() => a.$('dataset-publish'), 'saved');
    assert.deepEqual(a.sent.at(-1), {
      method: 'POST',
      path: API + '/datasets',
      body: {expected_version: 0, definition: SHIPMENTS},
    });
    assert.match(a.notice(), /已保存版本 1/);
    assert.equal(a.$('dataset-publish').disabled, true, 'who saved a version does not publish it');
    assert.match(a.$('dataset-approval').textContent, /要另一位建模者来发布/);
    assert.equal(a.$('dataset-save').disabled, true, 'nothing to save');
    assert.equal(a.$('dataset-id'), null, 'the ID is fixed now');
  } finally {
    a.close();
  }

  const b = await opened('colleague');
  try {
    b.go('datasets');
    await until(() => b.page.querySelector('.dataset-open'), 'the list');
    assert.match(b.text(), /版本 1 · 未发布/);
    b.page.querySelector('.dataset-open').click();
    await until(() => b.$('dataset-publish') && b.$('dataset-columns'), 'the dataset');
    b.press('dataset-publish');
    assert.equal(b.w.document.activeElement, b.$('dataset-confirm'));
    assert.equal(
      b.sent.some(s => s.path.endsWith('/release') && s.method === 'POST'),
      false,
      'asked first'
    );
    b.named('取消').click();
    assert.equal(b.$('dataset-confirm'), null);
    b.press('dataset-publish');
    b.press('dataset-confirm');
    await until(() => /已发布/.test(b.$('dataset-version').textContent), 'published');
    assert.deepEqual(b.sent.at(-1).body, {action: 'publish', version: 1, expected_revision: 0});
    // What can be chosen has changed for the publisher too, without signing in again.
    b.go('workspace');
    b.choose('query-product', PRODUCT);
    await until(() => /发货明细/.test(b.$('query-dataset').textContent), 'the dataset in the workbench');
    b.go('system');
    await until(
      () =>
        [...b.$('connection-list').children].some(r => /warehouse-direct-demo.*可用 · 1 个数据集/.test(r.textContent)),
      'the connection has one dataset'
    );
    b.go('audit');
    await until(() => /发布或撤回/.test(b.$('page-audit').textContent), 'the audit');
    assert.match(b.$('page-audit').textContent, /数据集\s*shipments/);
  } finally {
    b.close();
  }

  const c = await opened('reader');
  try {
    assert.equal(c.w.document.body.classList.contains('no-modeler'), true, 'a reader has no datasets page');
    c.go('workspace');
    c.choose('query-product', PRODUCT);
    await until(() => /发货明细/.test(c.$('query-dataset').textContent), 'the dataset');
    await until(() => !c.$('query-companies-picker').hidden, 'their warehouses');
    const boxes = [...c.$('query-companies-list').querySelectorAll('input[type=checkbox]')];
    assert.equal(boxes.length, 1);
    assert.match(c.$('query-companies-list').textContent, /上海一号仓/);
    if (!boxes[0].checked) boxes[0].click();
    c.$('preview').click();
    await until(() => !c.$('result-table-wrap').hidden, 'the rows');
    const mine = (await today(['*'])).filter(r => r[0] === 'SH01');
    assert.deepEqual(
      [...c.$('result-table').tBodies[0].rows].map(r => r.cells[1].textContent),
      mine.map(r => r[1])
    );
    const other = await api('reader', 'GET', API + '/datasets');
    assert.equal(other.status, 403, 'the page is not the guard');
  } finally {
    c.close();
  }

  // The withdrawal: asked, done, and the reader's next read is refused.
  const d = await opened('maker');
  try {
    d.go('datasets');
    await until(() => d.page.querySelector('.dataset-open'), 'the list');
    assert.match(d.text(), /已发布版本 1/);
    d.page.querySelector('.dataset-open').click();
    await until(() => d.$('dataset-versions'), 'the versions');
    assert.equal(d.$('dataset-publish'), null);
    assert.equal(d.$('dataset-delete'), null, 'a published dataset is not deleted');
    d.named('撤回').click();
    assert.match(d.text(), /用它的报表不能再运行/);
    d.press('dataset-confirm');
    await until(() => /未发布/.test(d.$('dataset-version').textContent), 'withdrawn');
    assert.match(d.page.querySelector('.dataset-history').textContent, /撤回版本 1.*发布版本 1/);
    const left = await api('reader', 'GET', '/catalog?integration_id=' + PRODUCT);
    assert.deepEqual(left.body, []);
    d.press('dataset-delete');
    assert.match(d.text(), /标识也不能再用/);
    d.press('dataset-confirm');
    await until(() => d.page.querySelector('.empty'), 'deleted');
    assert.match(d.notice(), /已删除数据集“发货明细”/);
  } finally {
    d.close();
  }
});

test("S31-C: what does not fit is said at its column, in the user's words, and nothing is rounded", async () => {
  const a = await opened('maker');
  try {
    await a.start('shipments');
    a.choose('dataset-scope', 'warehouse');
    // The source's own check: a decimal cut to whole numbers.
    a.column('weight_kg', 'more').click();
    a.choose(a.column('weight_kg', 'scale').id, '0');
    await a.look();
    assert.equal(a.$('dataset-preview-table'), null);
    const said = a.column('weight_kg').nextElementSibling;
    assert.match(said.textContent, /重量（千克）：.*平台不四舍五入/);
    assert.match(a.$('dataset-note').textContent, /有 1 处要改/);
    a.choose(a.column('weight_kg', 'scale').id, '1');
    assert.equal(a.page.querySelector('.dataset-wrong'), null, 'a change takes the old word off');
    // A column that cannot be without a value, and is.
    a.column('freight', 'more').click();
    a.tick(a.column('freight', 'nullable').id, false);
    await a.look();
    assert.match(a.column('freight').nextElementSibling.textContent, /有的行没有值/);
    a.tick(a.column('freight', 'nullable').id, true);
    // Two columns of one ID, a time zone that is none, and an empty name: each at its place, all at once.
    a.type(a.column('freight', 'id').id, 'pieces');
    a.type('dataset-timezone', 'Shanghai');
    a.type('dataset-name', '  ');
    await a.look();
    assert.equal(a.$('dataset-timezone').getAttribute('aria-invalid'), 'true');
    assert.equal(a.$('dataset-name').getAttribute('aria-invalid'), 'true');
    assert.match(a.text(), /标识和另一列重复/);
    assert.match(a.text(), /时区要写成 Asia\/Shanghai 这样的名称/);
    // Typing takes the marks off and keeps the focus where it is.
    a.$('dataset-name').focus();
    a.type('dataset-name', '发货');
    assert.equal(a.w.document.activeElement, a.$('dataset-name'));
    assert.equal(a.page.querySelector('[aria-invalid], .dataset-wrong'), null);
    a.type('dataset-timezone', 'Asia/Shanghai');
    a.type('dataset-c8-id', 'freight');
    await a.look();
    assert.ok(a.$('dataset-preview-table'), a.notice() + a.text());
  } finally {
    a.close();
  }
});

test('S29-D: a dataset says how many rows one read may have; what is no such number is said at its place, and the number is kept', async () => {
  const a = await opened('maker');
  try {
    await a.start('shipments');
    a.choose('dataset-scope', 'warehouse');
    a.type('dataset-id', 'many-lines');
    assert.equal(a.$('dataset-max-rows').value, '');
    const before = a.sent.length;
    a.type('dataset-max-rows', '2万');
    await a.look();
    assert.equal(a.sent.length, before, 'no number goes nowhere');
    assert.equal(a.$('dataset-max-rows').getAttribute('aria-invalid'), 'true');
    // The bounds are the server's: 900 is what every dataset has, and nine columns of 300000 rows are too much.
    for (const wrong of ['900', '300000']) {
      a.type('dataset-max-rows', wrong);
      assert.equal(a.$('dataset-max-rows').hasAttribute('aria-invalid'), false);
      await a.look();
      assert.equal(a.sent.at(-1).body.definition.max_rows, Number(wrong));
      assert.equal(a.$('dataset-max-rows').getAttribute('aria-invalid'), 'true', wrong);
      assert.match(a.text(), /最多行数是 1001 到 100000 的整数/);
    }
    a.type('dataset-max-rows', ' 20000 ');
    await a.look();
    assert.ok(a.$('dataset-preview-table'), a.text());
    a.press('dataset-save');
    await until(() => a.$('dataset-publish'), 'saved');
    assert.deepEqual(a.sent.at(-1).body.definition, {...SHIPMENTS, id: 'many-lines', max_rows: 20000});
  } finally {
    a.close();
  }
  const b = await opened('colleague');
  try {
    b.go('datasets');
    const listed = () => b.page.querySelector('.dataset-open[data-dataset="many-lines"]');
    await until(listed, 'the list');
    listed().click();
    await until(() => b.$('dataset-max-rows'), 'the dataset again');
    assert.equal(b.$('dataset-max-rows').value, '20000');
    // Emptied, it is a dataset like any other.
    b.type('dataset-max-rows', '');
    b.press('dataset-save');
    await until(() => /版本 2/.test(b.notice()), 'saved again');
    assert.equal('max_rows' in b.sent.at(-1).body.definition, false);
  } finally {
    b.close();
  }
});

test('S31-C: rows of one group become one: the sums and the counts are exact', async () => {
  const a = await opened('maker');
  try {
    await a.start('shipments');
    a.choose('dataset-scope', 'warehouse');
    for (const id of ['order_no', 'customer_name', 'carrier', 'shipped_at', 'pieces']) a.column(id, 'remove').click();
    assert.equal(a.$('dataset-add-count'), null, 'a row count needs groups');
    a.tick('dataset-grouped', true);
    a.press('dataset-add-count');
    a.column('row_count', 'up').click();
    assert.deepEqual(a.order(), ['warehouse', 'shipped_on', 'weight_kg', 'row_count', 'freight']);
    await a.look();
    const rows = await today(['*']),
      expected = ['CD01', 'SH01', 'SH02'].map(w => {
        const of = rows.filter(r => r[0] === w);
        return [
          w,
          of.reduce((n, r) => n + cents(r[7]), 0n),
          of.length,
          of.reduce((n, r) => n + (r[8] === null ? 0n : cents(r[8])), 0n),
        ];
      });
    assert.deepEqual(
      a
        .rows()
        .map(r => [r[0], cents(r[2]), Number(r[3]), cents(r[4])])
        .sort((x, y) => (x[0] < y[0] ? -1 : 1)),
      expected
    );
    // Counting the rows with a value: the shipments that have a freight.
    a.column('freight', 'more').click();
    a.choose(a.column('freight', 'fold').id, 'count');
    assert.equal(a.column('freight', 'type').value, 'integer');
    await a.look();
    assert.deepEqual(
      a
        .rows()
        .map(r => [r[0], Number(r[4])])
        .sort((x, y) => (x[0] < y[0] ? -1 : 1)),
      ['CD01', 'SH01', 'SH02'].map(w => [w, rows.filter(r => r[0] === w && r[8] !== null).length])
    );
    // Without groups the row count goes, the rest stays.
    a.tick('dataset-grouped', false);
    assert.deepEqual(a.order(), ['warehouse', 'shipped_on', 'weight_kg', 'freight']);
    // The state now: a relation without a date has no as-of date, and the preview reads today.
    a.choose('dataset-asof', '');
    assert.equal(a.$('dataset-match'), null);
    assert.equal(a.$('dataset-preview-day'), null);
  } finally {
    a.close();
  }
});

test('S31-C: prices are not added up, item numbers are not figures, and a person can choose otherwise', async () => {
  const a = await opened('maker', async at => {
    if (!at.includes('/columns?')) return undefined;
    const answer = await (await fetch(url + at, {headers: {Authorization: 'Bearer ' + people.maker}})).json();
    answer.columns.push(
      {name: 'item_id', type: 'int8', family: 'integer', nullable: false},
      {name: 'counted_at', type: 'timestamp', family: 'time', nullable: true, comment: '盘点时间：仓库当地'},
      {name: 'photo', type: 'bytea', family: 'other', nullable: true},
      {name: '单位毛重', type: 'numeric', family: 'decimal', nullable: false}
    );
    return answered(answer);
  });
  try {
    await a.start('stock');
    assert.deepEqual(a.order(), [
      'warehouse',
      'item_no',
      'item_name',
      'item_id',
      'counted_at',
      'on_hand',
      'unit_cost',
      'c',
    ]);
    assert.equal(a.column('item_id', 'type').value, 'string', 'a number that names something is a text');
    assert.match(a.text(), /这些列的类型平台不读：photo（bytea）/);
    assert.equal(a.$('dataset-asof').value, '', 'a time without a zone is not taken for the business date');
    a.column('unit_cost', 'more').click();
    assert.equal(a.column('unit_cost', 'sum').value, 'none');
    a.column('on_hand', 'more').click();
    assert.equal(a.column('on_hand', 'sum').value, 'sum');
    a.column('counted_at', 'more').click();
    assert.equal(a.column('counted_at', 'label').value, '盘点时间');
    assert.equal(a.column('counted_at', 'clock').value, 'local');
    assert.equal(a.column('counted_at', 'cut').checked, true);
    a.choose('dataset-asof', 'counted_at');
    assert.equal(a.$('dataset-asof-clock').value, 'local');
    // A metric made a dimension moves before the other metrics: dimensions come first.
    a.choose(a.column('unit_cost', 'role').id, 'dimension');
    assert.deepEqual(a.order().slice(-3), ['unit_cost', 'on_hand', 'c']);
    a.choose(a.column('unit_cost', 'role').id, 'metric');
    assert.deepEqual(a.order().slice(-3), ['unit_cost', 'on_hand', 'c']);
    // Taken away and added again.
    a.column('item_name', 'remove').click();
    assert.equal(a.$('dataset-add-column').value, 'item_name');
    a.press('dataset-add');
    assert.equal(a.order().includes('item_name'), true);
    assert.equal(a.$('dataset-add'), null, 'nothing is left to add');
  } finally {
    a.close();
  }
});

test('S31-C: what is not saved stays until it is saved, given up or the person signs out; two people do not overwrite each other', async () => {
  await saved({...SHIPMENTS, id: 'kept', name: '留存'});
  const a = await opened('colleague');
  try {
    a.go('datasets');
    await until(() => a.page.querySelector('.dataset-open'), 'the list');
    const open = async () => {
      a.page.querySelector('.dataset-open[data-dataset="kept"]').click();
      await until(() => a.$('dataset-columns') && /仓库代码/.test(a.$('dataset-scope').textContent), 'the dataset');
    };
    await open();
    assert.equal(a.$('dataset-dirty').hidden, true);
    assert.equal(a.$('dataset-publish').disabled, false);
    a.type('dataset-description', '每日');
    assert.equal(a.$('dataset-dirty').hidden, false);
    assert.equal(a.$('dataset-publish'), null, 'what is on the page is not what would be published');
    a.go('reports');
    a.go('datasets');
    assert.equal(a.$('dataset-description').value, '每日', 'another page does not lose it');
    a.press('dataset-back');
    await until(() => a.page.querySelector('.dataset-unsaved'), 'the list says what is not saved');
    a.named('继续编辑').click();
    assert.equal(a.$('dataset-description').value, '每日');

    // Somebody else saves version 2 meanwhile: this one is not saved over it.
    await saved({...SHIPMENTS, id: 'kept', name: '留存二'}, 1);
    a.press('dataset-save');
    await until(() => /没有保存：别人已经保存了更新的版本/.test(a.notice()), 'the conflict');
    assert.equal(a.$('dataset-description').value, '每日', 'the change is still there to be noted');
    a.press('dataset-back');
    await until(() => a.named('放弃修改'), 'the list');
    a.named('放弃修改').click();
    assert.equal(a.page.querySelector('.dataset-unsaved'), null);
    await until(() => /留存二/.test(a.text()), 'the list read again');
    await open();
    assert.match(a.$('dataset-version').textContent, /版本 2/);
    // An older version can be opened, and what is saved from it is the next one.
    a.named('打开').click();
    await until(() => /版本 1/.test(a.$('dataset-version').textContent), 'version 1');
    assert.equal(a.$('dataset-save').textContent, '保存为版本 3');
    assert.equal(a.$('dataset-save').disabled, false);
    a.type('dataset-description', '还没存');

    a.$('logout').click();
    await until(() => !a.$('connection-overlay').hidden, 'signed out');
    assert.equal(a.page.childNodes.length, 0, 'nothing of it is left on the page');
    await a.signIn('maker');
    a.go('datasets');
    await until(() => a.page.querySelector('.dataset-open'), 'the list');
    assert.equal(a.page.querySelector('.dataset-unsaved'), null, "the next person does not see the last one's changes");

    // An ID that has been used is said, and another one is taken.
    await a.start('shipments');
    a.choose('dataset-scope', 'warehouse');
    a.type('dataset-id', 'kept');
    a.press('dataset-save');
    await until(() => /没有保存：这个标识已经用过/.test(a.notice()), 'the used ID');
    a.type('dataset-id', ' kept.b ');
    a.press('dataset-save');
    await until(() => a.$('dataset-versions'), 'saved under another');
    assert.match(a.text(), /warehouse-direct-demo · kept\.b/);
  } finally {
    a.close();
  }
  // Two versions published at once, one of them behind the newest: the list says both.
  assert.equal((await release('colleague', 'kept', 1)).status, 200);
  assert.equal((await release('colleague', 'kept', 2)).status, 200);
  await saved({...SHIPMENTS, id: 'kept', name: '留存三'}, 2);
  const b = await opened('maker');
  try {
    b.go('datasets');
    await until(() => b.page.querySelector('.dataset-open[data-dataset="kept"]'), 'the list');
    assert.match(b.text(), /已发布版本 1、2 有未发布的版本 3/);
    // Published by somebody else in between: told, read again, and nothing is done twice.
    b.page.querySelector('.dataset-open[data-dataset="kept"]').click();
    await until(() => b.$('dataset-versions'), 'the versions');
    assert.equal((await release('colleague', 'kept', 2, 'withdraw')).status, 200);
    b.named('撤回').click();
    b.press('dataset-confirm');
    await until(() => /发布状态刚被别人改过/.test(b.notice()), 'the conflict');
    assert.deepEqual((await api('maker', 'GET', API + '/datasets/kept/release')).body.published_versions, [1]);
  } finally {
    b.close();
  }
});

test('S31-C: datasets of a file are only shown, no connection is explained, a source that does not answer can be asked again', async () => {
  const one = {data_sources: [{integration_id: PRODUCT, datasets: 'file'}]};
  const a = await opened('maker', at =>
    /\/data-sources$/.test(at)
      ? answered(one)
      : at.endsWith('/datasets')
        ? answered({kept_in: 'file', datasets: [], file_datasets: [{version: '7', definition: SHIPMENTS}]})
        : undefined
  );
  try {
    a.go('datasets');
    await until(() => a.$('datasets-table'), 'the file');
    assert.match(a.text(), /由配置文件给出的数据集/);
    assert.match(a.$('datasets-table').textContent, /发货明细.*shipments.*版本 7.*已发布.*warehouse\.shipments/);
    assert.equal(a.$('datasets-new'), null);
    assert.equal(a.page.querySelector('.dataset-open'), null);
  } finally {
    a.close();
  }

  const b = await opened('maker', at => (/\/data-sources$/.test(at) ? answered({data_sources: []}) : undefined));
  try {
    b.go('datasets');
    await until(() => b.page.querySelector('.empty'), 'no product');
    assert.match(b.text(), /没有由平台直接读取的数据来源/);
    assert.equal(b.$('datasets-new'), null);
  } finally {
    b.close();
  }

  let down = true;
  const c = await opened('maker', at =>
    down && at.includes('/relations') ? answered({error: {code: 'SOURCE_UNAVAILABLE'}}, 503) : undefined
  );
  try {
    c.go('datasets');
    await until(() => c.$('datasets-new'), 'the list');
    c.press('datasets-new');
    await until(() => /来源没有答复/.test(c.text()), 'the source does not answer');
    down = false;
    c.named('重试').click();
    await until(() => c.$('dataset-relation'), 'asked again');
  } finally {
    c.close();
  }

  // An answer that is not of the known shape is not shown.
  const d = await opened('maker', at =>
    at.endsWith('/datasets') ? answered({kept_in: 'platform', datasets: [{id: 'x'}], file_datasets: []}) : undefined
  );
  try {
    d.go('datasets');
    await until(() => /数据集没有读到/.test(d.text()), 'refused');
  } finally {
    d.close();
  }
});

// S31-E (docs/S31E_SCOPE.md): the source is an API of a business system. Its list and its columns are answered here in the server's place;
// the rest of the page and the check of a definition's own rules are the real ones.
test('S31-E: a request of an API is a source like another, with the business date it is asked for and no other', async () => {
  const column = (name, type, family, nullable = false) => ({name, type, family, nullable});
  const lists = as_of => [
    {query: 'receipts', kind: 'request', comment: '收货明细，每行一次收货', ...(as_of ? {as_of} : {})},
    {schema: 'warehouse', name: 'shipments', kind: 'view'},
  ];
  const columns = [
    column('site', 'string', 'string'),
    column('booked_on', 'date', 'date'),
    column('received_at', 'time', 'time'),
    column('pieces', 'integer', 'integer'),
  ];
  const over = as_of => at => {
    if (at.endsWith('/relations')) return answered({relations: lists(as_of)});
    if (at.includes('/columns?query=receipts')) return answered({columns});
  };
  const choices = (a, id) => [...a.$(id).options].map(o => o.value);

  // Asked for one day by a time without a zone: not the first date of the columns, which would otherwise be proposed.
  const a = await opened('maker', over({column: 'received_at', match: 'on'}));
  try {
    await a.start('receipts');
    const chosen = a.$('dataset-relation').selectedOptions[0].textContent;
    assert.match(chosen, /^receipts（接口） · 收货明细，每行一次收货$/);
    assert.equal(a.$('dataset-name').value, '收货明细');
    assert.equal(a.$('dataset-id').value, 'receipts');
    assert.deepEqual(choices(a, 'dataset-asof'), ['received_at'], 'no other date and not none');
    assert.deepEqual(choices(a, 'dataset-match'), ['on']);
    assert.equal(a.$('dataset-asof-clock').value, 'local');
    assert.match(a.text(), /这个接口就是按这一列取数的。/);
    a.choose('dataset-scope', 'site');
    a.press('dataset-save');
    await until(() => a.sent.some(v => v.method === 'POST' && v.path.endsWith('/datasets')), 'sent');
    const {definition} = a.sent.find(v => v.method === 'POST' && v.path.endsWith('/datasets')).body;
    assert.deepEqual(definition.relation, {query: 'receipts'});
    assert.deepEqual(definition.as_of, {column: 'received_at', match: 'on', clock: 'local'});
  } finally {
    a.close();
  }

  // Asked for up to a day: a dataset may be of the day or up to it.
  const b = await opened('maker', over({column: 'booked_on'}));
  try {
    await b.start('receipts');
    assert.deepEqual(choices(b, 'dataset-asof'), ['booked_on']);
    assert.deepEqual(choices(b, 'dataset-match'), ['on', 'up_to']);
    assert.equal(b.$('dataset-asof-clock'), null);
  } finally {
    b.close();
  }

  // Asked for no day: every date of the columns, and none, as for a table.
  const c = await opened('maker', over());
  try {
    await c.start('receipts');
    assert.deepEqual(choices(c, 'dataset-asof'), ['', 'booked_on', 'received_at']);
    assert.equal(c.$('dataset-asof').value, 'booked_on');
    assert.doesNotMatch(c.text(), /这个接口就是按这一列取数的/);
  } finally {
    c.close();
  }

  // What the server says of it is said in words, at the field; a list of an unknown shape is not shown.
  const refusedAs = [
    {path: 'as_of.column', code: 'REQUEST_TAKES_ANOTHER_DATE'},
    {path: 'relation', code: 'KEY_REFUSED'},
  ];
  const d = await opened('maker', (at, options) => {
    if (at.endsWith('/checks') && options.method === 'POST') return answered({problems: refusedAs});
    return over({column: 'booked_on'})(at);
  });
  try {
    await d.start('receipts');
    d.choose('dataset-scope', 'site');
    await d.look();
    assert.match(d.text(), /这个接口按自己的业务日期取数/);
    assert.match(d.text(), /业务系统的接口不接受平台的密钥/);
    assert.equal(d.$('dataset-asof').getAttribute('aria-invalid'), 'true');
  } finally {
    d.close();
  }
  for (const wrong of [{}, {column: ''}, {column: 'booked_on', match: 'up_to'}]) {
    const e = await opened('maker', over(wrong));
    try {
      e.go('datasets');
      await until(() => e.$('datasets-new'), 'the list');
      e.press('datasets-new');
      await until(() => /来源没有答复/.test(e.text()), 'refused: ' + JSON.stringify(wrong));
      assert.equal(e.$('dataset-relation'), null);
    } finally {
      e.close();
    }
  }
});

// S31-F: a product whose tables are what people give the platform.
const MANUAL = 'manual-files-demo',
  FILES = '/data-sources/' + MANUAL + '/files';
const JANUARY = '仓库\t月份\t预算金额\nSH01\t2026/1/31\t1,200.50\nCD01\t2026/1/31\t80\n';
async function atTables(a) {
  a.go('datasets');
  await until(() => a.$('datasets-product'), 'the products');
  if (a.$('datasets-product').value !== MANUAL) a.choose('datasets-product', MANUAL);
  await until(() => a.page.querySelector('.manual-tables .manual-note, #manual-table-list'), 'the tables');
  await until(() => !/正在读取/.test(a.text()), 'the tables were read');
}
async function checkedTable(a, text) {
  if (text !== undefined) a.type('manual-text', text);
  a.press('manual-check');
  await until(() => a.$('manual-columns') || a.$('manual-problems'), 'the table was looked at');
  await until(() => !a.$('manual-check').disabled, 'and shown');
}
const listOf = (a, id) => [...a.$(id).children].map(n => n.textContent);
const tableOf = (a, id) => [...a.$(id).tBodies[0].rows].map(row => [...row.cells].map(c => c.textContent));

test('S31-F: a table is pasted, confirmed by a second person, made a dataset, replaced, and taken out of force', async () => {
  const a = await opened('maker');
  try {
    await atTables(a);
    assert.match(a.text(), /还没有数据表/);
    assert.match(a.text(), /数据表确认生效以后，用它新建一个数据集/);
    a.press('manual-new');
    assert.equal(a.$('manual-check').disabled, true, 'nothing to look at yet');

    // What cannot be read is said by its place, in words, and nothing can be saved. A type that was chosen stays with its column, and goes with it.
    await checkedTable(a, '仓库\t日期\t金额\nSH01\t1/2/2026\t(5)\nSH01\t#N/A\t5%\n');
    assert.match(a.text(), /有 1 处要改/);
    assert.deepEqual(listOf(a, 'manual-problems'), ['第 3 行第 2 列 日期 这是电子表格的出错值，例如 #N/A']);
    assert.equal(a.$('manual-save'), null);
    a.choose('manual-type-2', 'decimal');
    await until(() => a.$('manual-problems') && a.$('manual-problems').children.length === 3, 'as numbers');
    assert.deepEqual(a.sent.at(-1).body.types, {金额: 'decimal'});
    assert.match(a.text(), /用括号表示负数/);
    assert.match(a.text(), /平台不猜 5% 是 5 还是 0.05/);

    a.choose('manual-type-0', 'string');
    await until(() => !a.$('manual-check').disabled, 'looked at again');
    await checkedTable(a, JANUARY);
    assert.deepEqual(a.sent.at(-2).body.types, {仓库: 'string', 金额: 'decimal'});
    assert.deepEqual(a.sent.at(-1).body.types, {仓库: 'string'});
    assert.match(a.text(), /读到 2 行、3 列/);
    const columns = [...a.$('manual-columns').tBodies[0].rows].map(row => [
      row.cells[0].textContent,
      row.querySelector('select').value,
      row.cells[2].textContent,
      row.cells[3].textContent,
    ]);
    assert.deepEqual(columns, [
      ['仓库', 'string', '2', ''],
      ['月份', 'date', '2', ''],
      ['预算金额', 'decimal', '2', '1,280.50'],
    ]);
    assert.match(a.$('manual-notes').textContent, /预算金额 带千分位的数字已按数字读取 （第 2 行）/);
    assert.equal(a.$('manual-id').value, 'table-1');
    a.press('manual-save');
    assert.match(a.notice(), /请填写名称/);
    assert.equal(a.w.document.activeElement, a.$('manual-name'));
    a.type('manual-name', '2026 年预算');
    a.type('manual-id', 'budget-2026');
    a.press('manual-save');
    await until(() => a.$('manual-versions'), 'saved');
    const kept = a.sent.filter(s => s.method === 'POST').at(-1);
    assert.equal(kept.path, FILES);
    assert.deepEqual(
      [kept.body.id, kept.body.name, kept.body.expected_version, kept.body.text],
      ['budget-2026', '2026 年预算', 0, JANUARY]
    );
    assert.match(a.text(), /现在没有生效的版本/);
    assert.equal(a.$('manual-confirm').disabled, true, 'who saved a version does not confirm it');
    assert.match(a.$('manual-approval').textContent, /要另一位建模者来确认/);
    assert.equal(a.$('manual-text').value, '', 'nothing is left to save');
    a.press('manual-back');
    await until(() => a.$('manual-table-list'), 'the list');
    assert.match(a.$('manual-table-list').textContent, /没有生效的版本 待确认版本 1/);
  } finally {
    a.close();
  }

  const b = await opened('colleague');
  try {
    await atTables(b);
    b.page.querySelector('[data-table="budget-2026"]').click();
    await until(() => b.$('manual-confirm'), 'the version to confirm');
    assert.deepEqual(tableOf(b, 'manual-view-columns')[2], ['预算金额', '小数', '2', '1,280.50']);
    assert.match(b.$('manual-view').textContent, /第 1 到 2 行，共 2 行/);
    b.press('manual-confirm');
    assert.equal(b.w.document.activeElement, b.$('manual-sure'));
    assert.equal(
      b.sent.some(s => s.method === 'POST'),
      false,
      'asked first'
    );
    b.press('manual-sure');
    await until(() => /生效中/.test(b.$('manual-versions').textContent), 'in force');
    assert.deepEqual(b.sent.filter(s => s.method === 'POST').at(-1), {
      method: 'POST',
      path: FILES + '/budget-2026/release',
      body: {action: 'confirm', version: 1, expected_revision: 0},
    });

    // From the table to a dataset over it, its columns proposed.
    b.press('manual-define');
    await until(() => b.$('dataset-columns'), 'the proposal');
    assert.equal(b.$('dataset-relation').selectedOptions[0].textContent, '2026 年预算（budget-2026）');
    assert.equal(b.$('dataset-name').value, '2026 年预算');
    assert.equal(b.$('dataset-id').value, 'budget-2026');
    b.choose('dataset-scope', '仓库');
    assert.equal(b.$('dataset-asof').value, '', 'a table is the state it was confirmed in');
    await b.look();
    assert.deepEqual(b.rows(), [
      ['SH01', '2026-01-31', '1,200.50'],
      ['CD01', '2026-01-31', '80.00'],
    ]);
    b.press('dataset-save');
    await until(() => b.$('dataset-publish'), 'the dataset is saved');
  } finally {
    b.close();
  }
  const at = '/data-sources/' + MANUAL + '/datasets/budget-2026/release';
  const out = await api('maker', 'POST', at, {action: 'publish', version: 1, expected_revision: 0});
  assert.equal(out.status, 200, JSON.stringify(out.body));

  // The next version is held against the one in force, and against the dataset that is read from it.
  const c = await opened('maker');
  try {
    await atTables(c);
    c.page.querySelector('[data-table="budget-2026"]').click();
    await until(() => c.$('manual-versions'), 'the table');
    await checkedTable(c, JANUARY.replace('1,200.50', '1200.505'));
    assert.match(c.$('manual-check-datasets').textContent, /budget-2026@1 · c_3 有的值放不进这个类型/);
    await checkedTable(c, JANUARY.replace('80', '90') + 'SH02\t2026/1/31\t9\n');
    assert.match(c.$('manual-check-change').textContent, /版本 1 相比：多出 2 行，少了 1 行/);
    assert.deepEqual(tableOf(c, 'manual-columns')[2].slice(3), ['1,299.50', '1,280.50']);
    // What is pasted stays when the person looks at another page.
    c.go('workspace');
    c.go('datasets');
    assert.match(c.$('manual-text').value, /SH02/);
    c.press('manual-back');
    await until(() => /有没保存的一版/.test(c.text()), 'the list says so');
    c.named('继续编辑').click();
    c.press('manual-save');
    await until(() => /版本 2/.test(c.$('manual-versions').textContent), 'version 2');
    assert.match(c.$('manual-view-change').textContent, /多出 2 行，少了 1 行/);
    // Somebody saves meanwhile: nothing is overwritten.
    const beside = {id: 'budget-2026', name: '2026 年预算', expected_version: 2, text: JANUARY};
    assert.equal((await api('colleague', 'POST', FILES, beside)).status, 201);
    await checkedTable(c, JANUARY);
    c.press('manual-save');
    await until(() => /别人刚保存了更新的一版/.test(c.notice()), 'refused');
    assert.equal(c.$('manual-text').value, JANUARY);
    await until(() => c.$('manual-versions').children.length === 3, 'the version of the other person');

    // The rows of a version that should not have been given are removed; asked first.
    const third = () => c.$('manual-versions').querySelector('[data-version="3"]');
    [...third().querySelectorAll('button')].find(n => n.textContent === '清空').click();
    assert.match(c.text(), /清空以后，版本 3 的行从平台里删除，不能恢复/);
    c.press('manual-sure');
    await until(() => /行已清空/.test(third().textContent), 'emptied');
    const current = c.$('manual-versions').querySelector('[data-version="1"]');
    [...current.querySelectorAll('button')].find(n => n.textContent === '停用').click();
    c.press('manual-sure');
    await until(() => c.$('manual-delete'), 'out of force');
    c.press('manual-delete');
    c.press('manual-sure');
    await until(() => /已发布的数据集还在用它（budget-2026@1）/.test(c.notice()), 'a dataset is over it');
    c.go('audit');
    await until(() => /数据表\s*budget-2026/.test(c.$('page-audit').textContent), 'the audit names the table');
  } finally {
    c.close();
  }
});

test('S31-F: a CSV file is read in either encoding; a workbook and what is no text are refused with a way on', async () => {
  const a = await opened('maker');
  try {
    await atTables(a);
    a.press('manual-new');
    const choose = async (name, bytes) => {
      const input = a.$('manual-file'),
        file = new a.w.File([], name);
      file.arrayBuffer = async () => new Uint8Array(bytes).buffer;
      Object.defineProperty(input, 'files', {value: [file], configurable: true});
      input.dispatchEvent(new a.w.Event('change', {bubbles: true}));
      await sleep(30);
    };
    await choose('预算.xlsx', [0x50, 0x4b, 3, 4]);
    assert.match(a.notice(), /选中整张表复制后粘贴到这里，或另存为 CSV/);
    await choose('bad.csv', [0x61, 0, 0x62]);
    assert.match(a.notice(), /不是 UTF-8 或 GB18030/);
    assert.equal(a.sent.filter(s => s.method === 'POST').length, 0);
    // “仓库,数量\r\n上海,"1,000"\r\n” as a Chinese spreadsheet writes it.
    const gb = [0xb2, 0xd6, 0xbf, 0xe2, 0x2c, 0xca, 0xfd, 0xc1, 0xbf, 13, 10, 0xc9, 0xcf, 0xba, 0xa3, 0x2c];
    await choose('盘点.csv', gb.concat([...'"1,000"\r\n'].map(c => c.charCodeAt(0))));
    await until(() => a.$('manual-columns'), 'read');
    assert.equal(a.$('manual-text').value.replace(/\r/g, ''), '仓库,数量\n上海,"1,000"\n');
    assert.equal(a.$('manual-name').value, '盘点');
    assert.equal(a.page.querySelector('#manual-columns tbody').rows[1].cells[3].textContent, '1,000');
    a.type('manual-text', '仓库\n');
    assert.equal(a.$('manual-columns'), null, 'what was found no longer holds');
    await checkedTable(a);
    assert.deepEqual(listOf(a, 'manual-problems'), ['整张表 没有数据：第一行是列名，下面至少要有一行']);
  } finally {
    a.close();
  }
});

test('S31-F: a modeler who may not read everything sees which tables there are and opens none', async () => {
  const a = await opened('maker', at => {
    if (at.endsWith('/data-sources'))
      return answered({data_sources: [{integration_id: MANUAL, datasets: 'platform', files: true}]});
    if (at.endsWith('/files'))
      return answered({
        files: [
          {
            id: 'x',
            name: '目标',
            latest_version: 3,
            current_version: 2,
            revision: 4,
            rows: 9,
            saved_at: '2026-12-24T00:00:00Z',
          },
        ],
      });
  });
  try {
    a.go('datasets');
    await until(() => a.$('manual-table-list'), 'the tables');
    assert.equal(a.$('manual-new'), null);
    assert.equal(a.$('manual-table-list').querySelector('button'), null);
    assert.match(a.$('manual-table-list').textContent, /目标x生效版本 2 待确认版本 3/);
    assert.match(a.text(), /只有能读这个产品全部数据的建模者才能打开和更新/);
    assert.ok(a.$('datasets-new'), 'they may still define a dataset');
  } finally {
    a.close();
  }
});

test('S31-C: the page in English has no Chinese but the data', async () => {
  const HAN = /[㐀-鿿]/,
    a = await opened('maker', undefined, '?lang=en');
  const data = new Set();
  const collect = v => {
    if (typeof v === 'string') HAN.test(v) && data.add(v);
    else if (v && typeof v === 'object') Object.values(v).forEach(collect);
  };
  collect((await api('maker', 'GET', API + '/relations')).body);
  for (const name of ['shipments', 'stock'])
    collect((await api('maker', 'GET', API + '/columns?schema=warehouse&name=' + name)).body);
  collect((await api('maker', 'GET', '/companies?integration_id=' + PRODUCT)).body);
  collect((await api('maker', 'GET', API + '/datasets')).body);
  collect(await today(['*']));
  collect(SHIPMENTS);
  collect('行数'); // the label the page proposes for a row count: from then on the dataset's own
  const known = [...data].sort((x, y) => y.length - x.length);
  const look = async where => {
    await sleep(80);
    const left = [],
      check = text => {
        let rest = text;
        for (const v of known) rest = rest.split(v).join('');
        if (HAN.test(rest)) left.push(text.trim());
      };
    const walker = a.w.document.createTreeWalker(a.page, a.w.NodeFilter.SHOW_TEXT);
    for (let t = walker.nextNode(); t; t = walker.nextNode()) check(t.nodeValue);
    for (const el of a.page.querySelectorAll('*'))
      for (const name of ['aria-label', 'title', 'placeholder']) check(el.getAttribute(name) || '');
    check(a.notice());
    assert.deepEqual(left, [], where);
  };
  try {
    a.go('datasets');
    await until(() => a.$('datasets-new'), 'the list');
    await look('the list');
    await a.start('shipments');
    for (const id of a.order()) a.column(id, 'more').click();
    await look('the proposal');
    await a.look();
    await look('undecided');
    a.choose('dataset-scope', 'warehouse');
    a.choose(a.column('weight_kg', 'scale').id, '0');
    a.type('dataset-timezone', 'nowhere');
    await a.look();
    await look('what is wrong');
    a.type('dataset-timezone', 'Asia/Shanghai');
    a.choose(a.column('weight_kg', 'scale').id, '1');
    a.tick('dataset-grouped', true);
    a.press('dataset-add-count');
    a.type('dataset-id', 'english');
    await a.look();
    assert.ok(a.$('dataset-preview-table'), a.text());
    await look('a preview');
    a.press('dataset-save');
    await until(() => a.$('dataset-versions'), 'saved');
    await look('saved');
    assert.equal((await release('colleague', 'english', 1)).status, 200);
    a.press('dataset-back');
    await until(() => a.page.querySelector('.dataset-open[data-dataset="english"]'), 'the list again');
    assert.match(a.text(), /Published version/);
    a.page.querySelector('.dataset-open[data-dataset="english"]').click();
    await until(() => a.named('Withdraw'), 'the versions');
    a.named('Withdraw').click();
    await look('a withdrawal asked');
    a.press('dataset-confirm');
    await until(() => a.page.querySelector('.dataset-history li + li'), 'withdrawn');
    await look('withdrawn');
    a.press('dataset-delete');
    await look('a deletion asked');
    a.press('dataset-back');

    // The tables people keep (S31-F).
    await until(() => a.$('datasets-product'), 'the products');
    known.push('英文表', '备注', '甲仓', '乙');
    a.choose('datasets-product', MANUAL);
    await until(() => a.$('manual-new') && !/Reading…/.test(a.text()), 'the tables');
    known.unshift('2026 年预算');
    await look('the tables');
    a.press('manual-new');
    await look('a new table');
    await checkedTable(a, '备注\tn\n甲仓\t(5)\n乙\t#N/A\n');
    await look('what is wrong with a table');
    await checkedTable(a, '备注\tn\n甲仓\t1,000\n乙\t2\n\n');
    a.type('manual-name', '英文表');
    a.type('manual-id', 'english');
    await look('a table that was read');
    a.press('manual-save');
    await until(() => a.$('manual-versions'), 'the version');
    await look('a version');
    const confirmed = {action: 'confirm', version: 1, expected_revision: 0};
    assert.equal((await api('colleague', 'POST', FILES + '/english/release', confirmed)).status, 200);
    a.press('manual-back');
    await until(() => a.page.querySelector('[data-table="english"]'), 'the tables again');
    a.page.querySelector('[data-table="english"]').click();
    await until(() => a.$('manual-define'), 'in force');
    await checkedTable(a, '备注\tn\n甲仓\t3\n');
    await look('a change');
    a.named('Take out of force').click();
    await look('a suspension asked');
    a.press('manual-sure');
    await until(() => a.$('manual-delete'), 'out of force');
    await look('out of force');
    a.named('Remove rows').click();
    await look('a removal asked');
    a.press('manual-delete');
    await look('a deletion of a table asked');
  } finally {
    a.close();
  }
});
