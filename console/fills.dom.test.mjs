// ADR 0041 (docs/FILL_SCOPE.md): templates that people fill in, in jsdom against the real Go server: one is made in the template centre and the
// designer, published, filled in on the page 填写单据, saved, changed and put out, by its designer and by a person who only reads. Software DOM
// tests, not browser QA. What needs the renderer is skipped where Typst is not configured, as in dom.test.mjs.
import {test, before, after} from 'node:test';
import assert from 'node:assert/strict';
import {readFile, mkdtemp, rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join, resolve} from 'node:path';
import {spawn, execFileSync} from 'node:child_process';
import {randomBytes, webcrypto} from 'node:crypto';
import {JSDOM, VirtualConsole} from 'jsdom';

const root = resolve(import.meta.dirname, '..'),
  assets = join(root, 'console/assets');
const html = await readFile(join(assets, 'index.html'), 'utf8');
const ORDER = [...html.matchAll(/<script[^>]* src="[^"]*?([a-z-]+\.js)[^"]*"/g)].map(m => m[1]);
const scripts = {};
for (const name of ORDER) scripts[name] = await readFile(join(assets, name), 'utf8');
const people = Object.fromEntries(['maker', 'colleague', 'reader'].map(k => [k, randomBytes(32).toString('hex')]));
const pdf = ['REPORTING_TYPST', 'REPORTING_TYPST_SHA256', 'REPORTING_PDF_FONTS'].every(k => process.env[k]);
if (process.env.REPORTING_PDF_REQUIRE === '1' && !pdf)
  throw new Error('REPORTING_PDF_REQUIRE=1 but the Typst binary, its checksum or the fonts are not configured');
const rendered = {skip: pdf ? false : 'Typst is not configured'};
const sleep = ms => new Promise(done => setTimeout(done, ms));
async function until(fn, label, limit = 10000) {
  const end = Date.now() + limit;
  while (Date.now() < end) {
    if (fn()) return;
    await sleep(15);
  }
  throw new Error('DOM condition not reached: ' + label);
}

let temporary, child, url;
before(async () => {
  temporary = await mkdtemp(join(tmpdir(), 'reporting-fills-dom-'));
  execFileSync(
    process.env.REPORTING_GO || 'go',
    ['build', '-o', join(temporary, 'reporting-demo'), './cmd/reporting-demo'],
    {cwd: root, env: {...process.env, GOTOOLCHAIN: 'local'}, stdio: ['ignore', 'pipe', 'pipe'], timeout: 120000}
  );
  child = spawn(
    join(temporary, 'reporting-demo'),
    [
      ...['-profile', 'contract-simulator', '-memory', '-listen', '127.0.0.1:0'],
      ...['-template-directory', join(temporary, 'templates'), '-background-directory', join(temporary, 'backgrounds')],
      ...['-dashboard-directory', join(temporary, 'dashboards')],
      ...['-quota-jobs', '1000', '-quota-results', '100000', '-quota-admissions', '100000'],
      ...(pdf
        ? [
            ...['-pdf-typst', process.env.REPORTING_TYPST, '-pdf-typst-sha256', process.env.REPORTING_TYPST_SHA256],
            ...['-pdf-fonts', process.env.REPORTING_PDF_FONTS],
          ]
        : []),
    ],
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
  const r = await fetch(url + '/api/reporting/v1' + path, {
    method,
    headers: {Authorization: 'Bearer ' + people[person], ...(body ? {'Content-Type': 'application/json'} : {})},
    ...(body ? {body: JSON.stringify(body)} : {}),
  });
  const answer = await r.json();
  assert.ok(r.ok, method + ' ' + path + ' ' + r.status + ' ' + JSON.stringify(answer));
  return answer;
}
const FIELDS = [
  {id: 'customer', label: '客户', type: 'text', scope: 'document', required: true, sample: '示例'},
  {id: 'day', label: '日期', type: 'date', scope: 'document'},
  {id: 'way', label: '方式', type: 'choice', scope: 'document', options: ['自提', '快递']},
  {id: 'name', label: '品名', type: 'text', scope: 'row', required: true},
  {id: 'qty', label: '数量', type: 'integer', scope: 'row', required: true},
  {id: 'price', label: '单价', type: 'decimal', scope: 'row', scale: 2},
  {id: 'amount', label: '金额', type: 'decimal', scope: 'row', scale: 2, sum: true, product: ['qty', 'price']},
];
const text = (id, y, fieldID, width = 40) => ({
  ...{id, type: 'text', source: 'field', text: '', field: fieldID, wrap: false},
  ...{x: 0, y, width, height: 6, font_size: 10, align: 'left', bold: false},
});
const layout = (name, fields = FIELDS) => ({
  schema_version: '2.0',
  kind: 'document',
  name,
  binding: {integration_id: '~fill', dataset: {id: 'fill', version: '1'}},
  fields,
  bands: {
    document_header: {height: 22, elements: [text('e1', 0, 'customer'), text('e2', 7, 'day'), text('e3', 14, 'way')]},
    detail: {
      elements: [
        {
          ...{id: 'e4', type: 'table', x: 0, width: 160, font_size: 10},
          columns: fields.filter(f => f.scope === 'row').map(f => ({field: f.id, width: 40})),
        },
      ],
    },
  },
});
// A published template, in one's own space or the team's.
async function published(name, space = '', fields) {
  const v = await api('maker', 'POST', space + '/document-templates', {
    id: '',
    expected_version: 0,
    config: layout(name, fields),
  });
  await release(space, v.id, 1, 0);
  return v.id;
}
const release = (space, id, version, revision) =>
  api(space ? 'colleague' : 'maker', 'POST', space + '/document-templates/' + id + '/release', {
    action: version ? 'publish' : 'withdraw',
    version,
    expected_revision: revision,
  });

async function opened(person, {search = '', page = 'fills'} = {}) {
  const errors = [],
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
  const files = [],
    names = [];
  w.URL.createObjectURL = blob => files.push(blob) && 'blob:fixture';
  w.URL.revokeObjectURL = () => {};
  w.HTMLAnchorElement.prototype.click = function () {
    names.push(this.download);
  };
  w.fetch = (path, options) => fetch(url + path, options);
  for (const name of ORDER) w.eval(scripts[name]);
  const $ = id => w.document.getElementById(id),
    fire = (el, type) => el.dispatchEvent(new w.Event(type, {bubbles: true, cancelable: true}));
  const a = {
    ...{w, $, fire, files, names, page: $('page-fills')},
    text: (el = $('page-fills')) => el.textContent.replace(/\s+/g, ' '),
    q: s => w.document.querySelector(s),
    notice: () => $('notice').textContent,
    press(at) {
      const el = typeof at === 'string' ? $(at) : at;
      assert.ok(el, at + ' is not there');
      assert.equal(el.disabled, false, at + ' is disabled');
      el.click();
    },
    // The button of a text, among those of a part of the page.
    button: (within, words) =>
      [...w.document.querySelectorAll(within + ' button')].find(b => b.textContent.trim() === words),
    type(at, value) {
      const el = typeof at === 'string' ? $(at) : at;
      assert.ok(el, at + ' is not there');
      if (el.type === 'checkbox' || el.type === 'radio') el.checked = value;
      else el.value = value;
      fire(el, 'input');
      fire(el, 'change');
    },
    paste(id, words) {
      const event = new w.Event('paste', {bubbles: true, cancelable: true});
      event.clipboardData = {getData: () => words};
      $(id).dispatchEvent(event);
      return event.defaultPrevented;
    },
    async list() {
      await until(() => $('fills-refresh') && !/正在读取/.test(a.text()), 'the list');
    },
    async open(name) {
      a.press([...w.document.querySelectorAll('#page-fills .link-button')].find(b => b.textContent === name));
      await until(() => $('fl-form'), 'the document to fill in');
    },
    async saved() {
      a.press('fl-save');
      await until(() => $('fl-saved')?.textContent === '已保存', 'saved');
    },
    values: () =>
      [...w.document.querySelectorAll('#fl-rows tbody tr:not(.fl-row-wrong)')].map(r => [
        ...[...r.querySelectorAll('input, select, output')].map(n =>
          n.tagName === 'OUTPUT' ? n.textContent : n.value
        ),
      ]),
    close() {
      w.close();
      assert.deepEqual(errors, []);
    },
  };
  a.type('access-token', people[person]);
  fire($('connect-form'), 'submit');
  await until(() => $('connection-overlay').hidden, 'signed in');
  a.q('[data-page="' + page + '"]').click();
  if (page === 'fills') await a.list();
  return a;
}

test('ADR 0041: a template without a data source is made, given fields, published and opened to be filled in', async () => {
  const a = await opened('maker');
  try {
    assert.match(a.text(), /还没有可以填写的单据/);
    a.press('fills-design');
    await until(() => a.$('lib-d-wizard-title'), 'the questions about a new template');
    const step = () => a.press(a.button('#page-library .dialog-footer', '下一步'));
    a.type(a.q('input[name="lib-flow"][value="blank"]'), true);
    step();
    step();
    assert.equal(
      a.q('input[name="lib-source"][value="fill"]').checked,
      true,
      'whoever comes from the page wants one to fill in'
    );
    await until(() => !a.button('#page-library .dialog-footer', '下一步').disabled, 'the next step');
    step();
    a.type('lib-wizard-name', '送货单');
    assert.equal(a.q('input[name="lib-who"][value=""]').checked, true);
    a.press(a.button('#page-library .dialog-footer', '创建并打开'));
    await until(() => !a.$('page-documents').hidden && a.q('#st-field-list .ff-row'), 'the designer with its fields');
    const rows = () =>
      [...a.w.document.querySelectorAll('#st-field-list .ff-row .data-field > span:nth-child(2) > span')].map(
        n => n.textContent
      );
    assert.deepEqual(rows(), ['客户', '日期', '品名', '数量', '单价', '金额']);
    assert.equal(a.$('st-tool-issue').hidden, true, 'there is no official document of it');
    assert.equal(a.$('sh-data-chip').hidden, true, 'and no data');
    assert.equal(a.$('doc-check-status').hidden, true, 'nor rows of it to try the layout with');
    assert.doesNotMatch(a.text(a.$('st-issues')), /边界样本/);

    // A field with choices, put on the page with its name.
    a.press('ff-add-document');
    a.press('ff-save');
    assert.match(a.$('ff-wrong').textContent, /请写字段的名称/);
    a.type('ff-label', '送货方式');
    a.type('ff-kind', 'choice');
    a.press('ff-save');
    assert.match(a.$('ff-wrong').textContent, /请写可以选的内容/);
    a.type('ff-options', '自提\n快递\n');
    a.press('ff-save');
    await until(() => rows().includes('送货方式'), 'the new field');
    // A field that another one is worked out from does not go; one on the page asks once more.
    const open = name =>
      a.press([...a.w.document.querySelectorAll('#st-field-list .data-field')].find(b => b.textContent.includes(name)));
    open('单价');
    a.press('ff-drop');
    a.press('ff-drop');
    assert.match(a.$('ff-wrong').textContent, /“单价”是用它算出来的|是用它算出来的/);
    a.press(a.button('[data-dialog="field"]', '取消'));
    open('送货方式');
    a.press('ff-drop');
    assert.match(a.$('ff-wrong').textContent, /版面上有 1 处用到它/);
    a.press('ff-drop');
    await until(() => !rows().includes('送货方式'), 'the field is gone');
    a.press('doc-undo');
    await until(() => rows().includes('送货方式'), 'and is back');

    // It can be filled in once it is published.
    a.press('st-tool-fill');
    assert.match(a.$('doc-status').textContent, /先保存并发布/);
    a.press('doc-server-save');
    await until(() => /已保存 v2/.test(a.$('page-documents').textContent), 'saved');
    const all = await api('maker', 'GET', '/document-templates'),
      made = all.find(t => t.name === '送货单');
    assert.equal(made.filled_in, true);
    await release('', made.id, 2, 0);
    a.q('[data-page="fills"]').click();
    await until(() => a.$('fills-templates'), 'the template in the list');
    await a.open('送货单');
    assert.deepEqual(
      [
        ...a.$(
          'fl-v-' +
            (await api('maker', 'GET', '/fill-templates/own/' + made.id)).fields.find(f => f.label === '送货方式').id
        ).options,
      ].map(o => o.textContent),
      ['不填', '自提', '快递']
    );
    // What is open in the designer is still there.
    assert.equal(a.$('nav-documents').hidden, false);
  } finally {
    a.close();
  }
});

test('ADR 0041: a document is typed, copied from a spreadsheet, saved, opened again, changed and deleted', async () => {
  const id = await published('发货单 <b>1</b>');
  const a = await opened('maker');
  try {
    await a.open('发货单 <b>1</b>');
    assert.equal(a.page.querySelector('h1 b'), null, 'a name is text');
    assert.equal(a.w.document.activeElement, a.$('fl-v-customer'), 'the first box has the focus');
    a.type('fl-v-customer', '甲方');
    a.type('fl-v-day', '2026-12-27');
    a.type('fl-v-way', '快递');
    a.type('fl-r0-name', '笔');
    a.type('fl-r0-qty', '1,200');
    assert.equal(a.$('fl-r0-qty').value, '1200', 'it is brought into one form');
    a.type('fl-r0-price', '3.255');
    assert.equal(a.$('fl-r0-price').getAttribute('aria-invalid'), 'true');
    assert.match(a.$('fl-wrong-0').textContent, /“单价”：小数位数太多，最多 2 位/);
    assert.equal(a.$('fl-r0-amount').textContent, '—');
    a.type('fl-r0-price', '3.25');
    assert.equal(a.$('fl-wrong-0').hidden, true);
    assert.equal(a.$('fl-r0-amount').textContent, '3900.00');
    // Enter in the last box of the last line begins another one.
    const enter = new a.w.KeyboardEvent('keydown', {key: 'Enter', bubbles: true, cancelable: true});
    a.$('fl-r0-price').dispatchEvent(enter);
    assert.equal(a.w.document.activeElement, a.$('fl-r1-name'));
    // A block of cells goes in from where it is pasted; a word is typed text.
    assert.equal(a.paste('fl-r1-name', '一个词'), false);
    assert.equal(a.paste('fl-r1-name', '尺\t2\t￥1.50\n本\t3\tx\n'), true);
    assert.deepEqual(a.values(), [
      ['笔', '1200', '3.25', '3900.00'],
      ['尺', '2', '1.50', '3.00'],
      ['本', '3', 'x', '—'],
    ]);
    assert.equal(a.$('fl-r2-price').getAttribute('aria-invalid'), 'true');
    assert.equal(a.$('fl-sum-amount').textContent, '3903.00');
    a.press(a.q('[aria-label="删除第 3 行"]'));
    // By the names of the columns, in any order.
    a.press('fl-paste-rows');
    a.type('fl-paste-text', '单价\t备注\t品名\t数量\n2\t无\t夹\t5\n');
    assert.deepEqual(
      [0, 1, 2, 3].map(i => a.$('fl-map-' + i).value),
      ['price', '', 'name', 'qty']
    );
    a.type('fl-map-1', 'price');
    assert.equal(a.$('fl-map-0').value, '', 'a field takes one column');
    a.type('fl-map-0', 'price');
    assert.match(a.text(a.$('fl-paste')), /会加 1 行明细/);
    a.press('fl-paste-go');
    assert.deepEqual(a.values().at(-1), ['夹', '5', '2', '10.00']);
    assert.equal(a.$('fl-saved').textContent, '');
    await a.saved();
    assert.equal(a.$('fl-name').value, '发货单 <b>1</b> · 甲方', 'it got a name');
    const {fills} = await api('maker', 'GET', '/fills'),
      kept = await api('maker', 'GET', '/fills/' + fills.find(f => f.template.id === id).id);
    assert.deepEqual(kept.documents, [
      {
        values: {customer: '甲方', day: '2026-12-27', way: '快递'},
        rows: [
          {name: '笔', qty: '1200', price: '3.25'},
          {name: '尺', qty: '2', price: '1.50'},
          {name: '夹', qty: '5', price: '2'},
        ],
      },
    ]);

    // Opened again, changed and saved: the same record.
    a.press('fl-back');
    await a.list();
    await until(() => a.$('fills-records'), 'the records');
    await a.open('发货单 <b>1</b> · 甲方');
    assert.equal(a.$('fl-saved').textContent, '已保存');
    a.type('fl-v-customer', '乙方');
    assert.equal(a.$('fl-saved').textContent, '有未保存的修改');
    // Leaving asks; staying keeps what was typed, on the other pages too.
    a.press('fl-back');
    await until(() => !a.$('sh-d-unsaved').hidden, 'the question');
    a.press('sh-unsaved-stay');
    a.q('[data-page="reports"]').click();
    a.q('[data-page="fills"]').click();
    assert.equal(a.$('fl-v-customer').value, '乙方');
    // Another window saved it meanwhile: nothing is overwritten.
    await api('maker', 'PUT', '/fills/' + kept.id, {
      expected_revision: 1,
      version: 1,
      name: '别处',
      documents: [{values: {customer: '丙方'}}],
    });
    a.press('fl-save');
    await until(() => a.$('fl-apart'), 'the way out');
    assert.match(a.text(a.$('fl-note')), /在别的窗口改过/);
    a.press('fl-apart');
    await until(() => a.$('fl-saved').textContent === '已保存', 'saved apart');
    assert.equal((await api('maker', 'GET', '/fills')).fills.filter(f => f.template.id === id).length, 2);
    a.press('fl-back');
    await a.list();
    await until(() => a.q('[data-record="' + kept.id + '"]'), 'both records');
    a.press(a.q('[data-record="' + kept.id + '"] .danger'));
    assert.match(a.text(a.q('.fills-ask')), /不能恢复/);
    a.press('fills-confirm');
    await until(() => !a.q('[data-record="' + kept.id + '"]'), 'it is gone');
    assert.equal((await api('maker', 'GET', '/fills')).fills.filter(f => f.template.id === id).length, 1);
  } finally {
    a.close();
  }
});

test('ADR 0041: what is missing is shown before a file is made; the file is of what was saved', rendered, async () => {
  await published('出库单');
  const a = await opened('maker');
  try {
    await a.open('出库单');
    await until(() => a.$('fl-image'), 'the picture');
    assert.match(a.$('fl-image').src, /^data:image\/png;base64,./);
    a.press('fl-pdf');
    assert.match(a.$('fl-note').textContent, /还有 2 处没有填好/);
    assert.equal(a.w.document.activeElement, a.$('fl-v-customer'));
    assert.equal(a.$('fl-v-customer-wrong').textContent, '请填写');
    assert.match(a.$('fl-wrong-0').textContent, /“品名”：请填写；“数量”：请填写/);
    a.type('fl-v-customer', '甲/方');
    a.type('fl-r0-name', '笔');
    a.type('fl-r0-qty', '2');
    a.press('fl-row-add'); // an empty line is left out
    a.press('fl-pdf');
    await until(() => /已开始下载/.test(a.$('fl-note').textContent), 'the file');
    assert.deepEqual(a.names, ['出库单 · 甲方.pdf']);
    assert.equal((await a.files[0].text()).slice(0, 5), '%PDF-');
    assert.equal(a.$('fl-saved').textContent, '已保存');
    // Printed from a tab of its own, or saved where the browser gives none.
    a.w.open = () => ({});
    a.press('fl-print');
    await until(() => /已在新标签页打开/.test(a.$('fl-note').textContent), 'the tab');
    assert.equal(a.names.length, 1);
    // A value that does not fit is told by the name of its field.
    a.type('fl-v-customer', '很长的名称'.repeat(12));
    a.press('fl-pdf');
    await until(() => /没有完成/.test(a.$('fl-note').textContent), 'the refusal');
    assert.match(a.$('fl-note').textContent, /“客户”，放不下/);
    await until(() => a.$('fl-state').className === 'report-wrong', 'the picture says so too');
    // A long document has pages.
    a.type('fl-v-customer', '甲');
    a.paste('fl-r1-name', Array.from({length: 80}, (_, i) => '货 ' + i + '\t1').join('\n'));
    await until(() => a.$('fl-page-next'), 'the second page');
    a.press('fl-page-next');
    await until(
      () => /第 2 页，共 \d 页/.test(a.text(a.$('fl-picture'))) && !a.$('fl-picture').classList.contains('fl-old'),
      'its picture'
    );
  } finally {
    a.close();
  }
});

test('ADR 0041: many documents are made from one table', async () => {
  await published('签收单');
  const a = await opened('maker');
  try {
    await a.open('签收单');
    a.press('fl-paste-docs');
    assert.equal(a.$('fl-paste-go').disabled, true);
    a.type(
      'fl-paste-text',
      '客户\t日期\t品名\t数量\n甲\t2026/12/1\t笔\t1\n甲\t2026/12/1\t尺\t2\n乙\t2026/12/2\t本\t\n'
    );
    assert.match(a.text(a.$('fl-paste')), /会做成 2 份单据/);
    a.press('fl-paste-go');
    assert.match(a.text(a.$('fl-docs')), /第 1 份，共 2 份/);
    assert.equal(a.$('fl-v-day').value, '2026-12-01');
    assert.equal(a.values().length, 2);
    a.press('fl-doc-next');
    assert.equal(a.$('fl-v-customer').value, '乙');
    a.press('fl-doc-add');
    assert.match(a.text(a.$('fl-docs')), /第 3 份，共 3 份/);
    assert.equal(a.$('fl-v-customer').value, '');
    a.press('fl-doc-drop');
    assert.match(a.text(a.$('fl-docs')), /第 2 份，共 2 份/);
    if (pdf) {
      a.press('fl-doc-back');
      a.press('fl-pdf');
      assert.match(a.$('fl-note').textContent, /第 2 份还没有填好/);
      assert.equal(a.w.document.activeElement, a.$('fl-r0-qty'), 'in the document it is about');
      a.type('fl-r0-qty', '3');
      a.press('fl-pdf');
      await until(() => a.names.length === 1, 'one file of both');
    }
    // More than there may be is refused before it is made.
    a.press('fl-paste-docs');
    a.type('fl-paste-text', Array.from({length: 99}, (_, i) => '客户' + i).join('\n'));
    assert.match(a.text(a.$('fl-paste')), /一次最多 100 份，这里会有 99 份/);
    assert.equal(a.$('fl-paste-go').disabled, true);
  } finally {
    a.close();
  }
});

test('ADR 0041: a new version takes over what was typed and says what it has no more; a withdrawn one leaves it to read', async () => {
  const id = await published('回单');
  const a = await opened('maker');
  try {
    await a.open('回单');
    a.type('fl-v-customer', '甲方');
    a.type('fl-v-way', '快递');
    a.type('fl-r0-name', '笔');
    await a.saved();
    // The next version has no 方式, and is published while the document is open.
    const next = layout(
      '回单',
      FIELDS.filter(f => f.id !== 'way')
    );
    next.bands.document_header.elements.pop();
    await api('maker', 'POST', '/document-templates', {id, expected_version: 1, config: next});
    await release('', id, 2, 1);
    a.type('fl-v-customer', '乙方');
    a.press('fl-save');
    await until(() => a.$('fl-renew'), 'the way to the new version');
    a.press('fl-renew');
    await until(() => a.$('fl-changed'), 'the new version');
    assert.match(a.$('fl-changed').textContent, /没有这些内容了：“方式”/);
    assert.equal(a.$('fl-v-way'), null);
    assert.equal(a.$('fl-v-customer').value, '乙方', 'what was typed is there');
    await a.saved();
    assert.equal(a.$('fl-changed'), null);
    await release('', id, 0, 2);
    a.press('fl-back');
    await a.list();
    const record = () =>
      [...a.page.querySelectorAll('#fills-records .link-button')].find(b => b.textContent === '回单 · 甲方');
    await until(() => record() && !a.q('[data-fill="' + id + '"]'), 'the record without its template');
    a.press(record());
    await until(() => a.$('fl-remove'), 'the record, to read');
    assert.match(a.text(), /已经撤回，不能再出单据.*客户\s?乙方.*品名.*笔/);
    a.press('fl-remove');
    a.press('fills-confirm');
    await until(() => a.$('fills-refresh') && !/回单/.test(a.text()), 'deleted');
  } finally {
    a.close();
  }
});

test('ADR 0041: a template is shared with the company, published by a colleague and filled in by somebody who only reads', async () => {
  await published('公司送货单');
  const a = await opened('maker', {page: 'library'});
  try {
    const card = () => a.q('#page-library article[aria-label="公司送货单"]');
    await until(card, 'the template');
    assert.match(card().textContent, /自己填写，不用数据源/);
    a.press(a.button('article[aria-label="公司送货单"]', '共享给公司'));
    await until(() => a.$('lib-space-team').getAttribute('aria-pressed') === 'true' && card(), 'the team has it');
    assert.equal(a.button('article[aria-label="公司送货单"]', '填写'), undefined, 'not before it is published');
  } finally {
    a.close();
  }
  const shared = (await api('maker', 'GET', '/team/document-templates')).find(t => t.name === '公司送货单');
  await release('/team', shared.id, 1, 0);
  const b = await opened('reader');
  try {
    assert.match(b.text(b.$('fills-templates')), /公司送货单\s?公司的\s?7 项，有明细/);
    await b.open('公司送货单');
    b.type('fl-v-customer', '读者的客户');
    b.type('fl-r0-name', '笔');
    b.type('fl-r0-qty', '1');
    await b.saved();
    if (pdf) {
      b.press('fl-pdf');
      await until(() => b.names.length === 1, 'the file');
    }
    assert.ok(!(await api('maker', 'GET', '/fills')).fills.some(f => /读者的客户/.test(f.name)), 'nobody else sees it');
    // Whoever signs in next finds nothing of it.
    b.press('logout');
    assert.equal(b.$('page-fills').textContent, '');
  } finally {
    b.close();
  }
});

test('ADR 0041: a sample is taken without a dataset, and a template that is filled in is connected to one later', async () => {
  await published('应收单');
  const a = await opened('maker', {page: 'library'});
  try {
    await until(() => a.q('.sample-card .needs-designer') && a.q('article[aria-label="应收单"]'), 'the samples');
    a.press(a.q('.sample-card .needs-designer'));
    await until(() => a.$('lib-d-copy-title'), 'the questions');
    a.type(a.q('input[name="lib-copy-source"][value="fill"]'), true);
    const name = a.q('#page-library .dialog input[type=text]');
    a.type(name, '照示例做的');
    a.press(a.button('#page-library .dialog-footer', '复制并打开'));
    await until(() => !a.$('page-documents').hidden && a.q('#st-field-list .ff-row'), 'the designer');
    a.q('[data-page="library"]').click();
    await until(() => a.q('article[aria-label="照示例做的"]'), 'the copy');
    a.press(a.button('article[aria-label="应收单"]', '接数据源'));
    await until(() => a.$('lib-d-bind-title') && a.q('.map-to select'), 'the fields and the columns');
    // Only what has the same name is matched for a person; a table without a column is told before it is saved.
    const maps = [...a.w.document.querySelectorAll('.map-to select')];
    assert.deepEqual(
      maps.map(s => s.value),
      ['customer.id', '', '', '', '', '', '']
    );
    a.press(a.button('#page-library .dialog-footer', '另存并打开'));
    assert.match(a.text(a.q('#page-library .dialog')), /有 6 项没有同名的字段.*明细里至少要有一项对应到字段/);
    assert.equal(a.w.document.activeElement, maps[3]);
    a.type(maps[3], 'aging.bucket');
    a.type(maps[6], 'ar.open_balance');
    a.press(a.button('#page-library .dialog-footer', '另存并打开'));
    await until(() => a.q('article[aria-label="应收单（接数据）"]') || a.$('lib-d-bind-title') === null, 'saved');
    const all = await api('maker', 'GET', '/document-templates'),
      bound = all.find(t => t.name === '应收单（接数据）');
    assert.equal(bound.filled_in, false);
    assert.notEqual(bound.binding.integration_id, '~fill');
    // From one that is filled in to one of a dataset and back, the designer goes along.
    await until(
      () => !a.$('page-documents').hidden && !a.q('#st-field-list .ff-row') && a.q('#st-field-list .data-field'),
      'the columns of the dataset',
      20000
    );
    assert.equal(a.$('st-tool-issue').hidden, false);
  } finally {
    a.close();
  }
});

test('ADR 0041: opening a template that people fill in leaves a dashboard with changes alone and does not ask about it', async () => {
  await published('便条');
  const a = await opened('maker', {page: 'boards'});
  try {
    await until(() => a.$('boards-empty') && !a.$('boards-empty').textContent.startsWith('正在'), 'the dashboards');
    a.press('boards-new');
    a.type('boards-name', '没保存的看板');
    a.$('boards-form').requestSubmit();
    await until(() => !a.$('page-dashboard').hidden && !a.$('nav-dashboard').hidden, 'the new dashboard');
    await until(() => !a.$('sh-data-chip').hidden, 'and its data');
    a.q('[data-page="library"]').click();
    const card = () => a.q('article[aria-label="便条"] .catalog-name');
    await until(card, 'the templates');
    a.press(card());
    await until(
      () => !a.$('page-documents').hidden && a.q('#st-field-list .ff-row'),
      'the designer, without a question'
    );
    assert.equal(a.$('sh-d-unsaved').hidden, true);
    a.$('nav-dashboard').click();
    await until(() => !a.$('page-dashboard').hidden, 'the dashboard again');
    assert.match(a.text(a.$('page-dashboard')), /没保存的看板/);
  } finally {
    a.close();
  }
});

test('ADR 0041: when an answer is lost, saving again keeps one document, with what was typed last', async () => {
  const id = await published('断网单');
  const a = await opened('maker');
  // The next request of this method: it arrives and its answer is lost, or it does not arrive.
  let lose = null;
  const sent = [],
    real = a.w.fetch;
  a.w.fetch = async (path, options) => {
    const method = (options && options.method) || 'GET',
      write = /\/fills(\/[a-f0-9]{32})?$/.test(path) && method !== 'GET';
    if (write) sent.push(method);
    if (write && lose && lose.method === method) {
      const {arrives} = lose;
      lose = null;
      if (arrives) await real(path, options);
      throw new TypeError('network');
    }
    return real(path, options);
  };
  const mine = async () => (await api('maker', 'GET', '/fills')).fills.filter(f => f.template.id === id);
  const lost = async (method, arrives) => {
    lose = {method, arrives};
    a.press('fl-save');
    await until(() => /没有等到答复，还不知道有没有保存/.test(a.text(a.$('fl-note'))), 'it says so');
    assert.notEqual(a.$('fl-saved').textContent, '已保存');
  };
  const again = async (customer, revision) => {
    sent.length = 0;
    await a.saved();
    const all = await mine();
    assert.equal(all.length, 1);
    const kept = await api('maker', 'GET', '/fills/' + all[0].id);
    assert.equal(kept.documents[0].values.customer, customer);
    assert.equal(kept.revision, revision);
    return [...sent];
  };
  try {
    await a.open('断网单');
    a.type('fl-v-customer', '一');
    await lost('POST', true);
    assert.equal((await mine()).length, 1, 'it was kept');
    assert.deepEqual(await again('一', 1), ['POST']);
    // Changed in between: the change goes on the record that is there.
    a.type('fl-v-customer', '二');
    await lost('PUT', true);
    a.type('fl-v-customer', '三');
    assert.deepEqual(await again('三', 3), ['PUT', 'PUT']);
    a.type('fl-v-customer', '四');
    await lost('PUT', true);
    assert.deepEqual(await again('四', 4), ['PUT']);
    a.type('fl-v-customer', '五');
    await lost('PUT', false);
    assert.deepEqual(await again('五', 5), ['PUT']);
    // Another window's change is still not written over.
    a.type('fl-v-customer', '六');
    await lost('PUT', false);
    const [{id: record}] = await mine();
    await api('maker', 'PUT', '/fills/' + record, {
      ...{expected_revision: 5, version: 1, name: '别处', documents: [{values: {customer: '别处'}}]},
    });
    a.press('fl-save');
    await until(() => a.$('fl-apart'), 'the way out');
    assert.equal((await api('maker', 'GET', '/fills/' + record)).documents[0].values.customer, '别处');
    a.press('fl-apart');
    await until(() => a.$('fl-saved').textContent === '已保存', 'saved apart');
    assert.equal((await mine()).length, 2);
  } finally {
    a.close();
  }
  // A new document whose answer was lost, and that was changed before it is sent again.
  const other = await published('断网单二'),
    b = await opened('maker');
  try {
    await b.open('断网单二');
    b.type('fl-v-customer', '一');
    const pass = b.w.fetch;
    let once = true;
    b.w.fetch = async (path, options) => {
      const got = await pass(path, options);
      if (once && /\/fills$/.test(path) && options.method === 'POST') {
        once = false;
        throw new TypeError('network');
      }
      return got;
    };
    b.press('fl-save');
    await until(() => /没有等到答复/.test(b.text(b.$('fl-note'))), 'it says so');
    b.type('fl-v-customer', '二');
    await b.saved();
    const all = (await api('maker', 'GET', '/fills')).fills.filter(f => f.template.id === other);
    assert.equal(all.length, 1);
    assert.equal((await api('maker', 'GET', '/fills/' + all[0].id)).documents[0].values.customer, '二');
  } finally {
    b.close();
  }
});

test('ADR 0041: a publisher sees which templates use the shared pictures and deletes what none needs', async () => {
  const binding = {integration_id: '~fill', dataset: {id: 'fill', version: '1'}};
  const PIXEL = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==';
  const picture = await api('maker', 'POST', '/document-images', {binding, image: PIXEL});
  const config = layout('带图的单 <b>x</b>');
  config.schema_version = '2.1';
  config.bands.document_header.elements.push({
    ...{id: 'e9', type: 'image', x: 100, y: 0, width: 20, height: 20},
    image: {id: picture.id, sha256: picture.sha256},
  });
  const v = await api('maker', 'POST', '/team/document-templates', {id: '', expected_version: 0, config});
  await release('/team', v.id, 1, 0);
  const a = await opened('reader');
  try {
    assert.ok(a.w.document.body.classList.contains('no-publisher'));
    assert.ok(a.$('lib-pictures').classList.contains('needs-publisher'), 'not offered to who may not publish');
  } finally {
    a.close();
  }
  const b = await opened('colleague', {page: 'library'});
  try {
    assert.equal(b.w.document.body.classList.contains('no-publisher'), false);
    assert.equal(b.$('lib-pictures').hidden, true, 'one’s own templates share nothing');
    b.press('lib-space-team');
    await until(() => !b.$('lib-pictures').hidden, 'the button');
    const box = () => b.q('[data-dialog="pictures"]'),
      row = () => [...box().querySelectorAll('[data-picture]')].find(x => /带图的单/.test(x.textContent));
    b.press('lib-pictures');
    await until(() => box() && row() && row().querySelector('img'), 'the picture');
    assert.match(b.text(box()), /图片 1 张，最多 64 张；底稿 0 份，最多 32 份/);
    assert.match(row().querySelector('img').src, /^data:image\/png;base64,/);
    assert.match(b.text(row()), /图片 · 1 × 1 像素 · 1 KB\s?“带图的单 <b>x<\/b>”正在用，不能删除/);
    assert.equal(row().querySelector('button'), null);
    b.press(b.button('[data-dialog="pictures"]', '关闭'));
    // The published version goes on without it.
    await api('maker', 'POST', '/team/document-templates', {
      ...{id: v.id, expected_version: 1, config: layout('带图的单 <b>x</b>')},
    });
    await release('/team', v.id, 2, 1);
    b.press('lib-pictures');
    await until(() => box() && row(), 'the picture again');
    assert.match(b.text(row()), /“带图的单 <b>x<\/b>”的旧版本用过（版本 1）/);
    b.press(b.button('[data-picture]', '删除'));
    assert.match(b.text(row().querySelector('.shared-ask')), /不能恢复。用过它的旧版本以后打不开，也不能再发布/);
    b.press(b.button('.shared-ask', '取消'));
    assert.equal(row().querySelector('.shared-ask').hidden, true);
    b.press(b.button('[data-picture]', '删除'));
    b.press(b.button('.shared-ask', '确认删除'));
    await until(() => !box().querySelector('[data-picture]') && /图片 0 张/.test(b.text(box())), 'it is gone');
    assert.match(b.notice(), /已删除/);
    assert.deepEqual((await api('reader', 'GET', '/team/document-images')).images, []);
  } finally {
    b.close();
  }
});

test('ADR 0041: the page is in English too, and what people wrote stays as they wrote it', async () => {
  await published('英文页');
  const a = await opened('maker', {search: '?lang=en'});
  try {
    await until(() => a.$('fills-templates'), 'the list');
    await a.open('英文页');
    a.type('fl-r0-qty', 'x');
    a.press('fl-paste-docs');
    a.type('fl-paste-text', '客户\t品名\n甲\t笔\n');
    a.press('fl-doc-add');
    await sleep(50);
    const left = [];
    const walk = a.w.document.createTreeWalker(a.page, a.w.NodeFilter.SHOW_TEXT);
    while (walk.nextNode())
      if (
        /[㐀-鿿]/.test(walk.currentNode.data.replace(/“[^”]*”/g, '')) &&
        !walk.currentNode.parentElement.closest('[translate="no"]')
      )
        left.push(walk.currentNode.data);
    for (const el of a.page.querySelectorAll('[aria-label], [title], [placeholder]'))
      for (const k of ['aria-label', 'title', 'placeholder'])
        if (/[㐀-鿿]/.test((el.getAttribute(k) || '').replace(/“[^”]*”/g, ''))) left.push(k + ' ' + el.getAttribute(k));
    assert.deepEqual(left, []);
    assert.match(a.text(), /Document 2 of 2/);
  } finally {
    a.close();
  }
});
