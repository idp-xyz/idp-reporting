// L2, L3, L4 (docs/L2_SCOPE.md, docs/L3_SCOPE.md, docs/L4_SCOPE.md): the labels page, the label canvas and the print view in jsdom against the real Go server, whose demo talks to the stand-in for PHI of
// scripts/phi_stand_in.mjs. Software DOM tests, not browser QA.
import {test, before, after, beforeEach} from 'node:test';
import assert from 'node:assert/strict';
import {readFile, mkdtemp, rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join, resolve} from 'node:path';
import {spawn, execFileSync} from 'node:child_process';
import {randomBytes, webcrypto} from 'node:crypto';
import {JSDOM, VirtualConsole} from 'jsdom';
import {standIn} from '../scripts/phi_stand_in.mjs';

const root = resolve(import.meta.dirname, '..'),
  assets = join(root, 'console/assets');
const html = await readFile(join(assets, 'index.html'), 'utf8');
const ORDER = [...html.matchAll(/<script[^>]* src="[^"]*?([a-z-]+\.js)[^"]*"/g)].map(m => m[1]);
const scripts = {};
for (const name of ORDER) scripts[name] = await readFile(join(assets, name), 'utf8');
const people = {maker: randomBytes(32).toString('hex'), reader: randomBytes(32).toString('hex')};
const KEY = 'key-of-the-stand-in';
const sleep = ms => new Promise(done => setTimeout(done, ms));
async function until(fn, label, limit = 8000) {
  const end = Date.now() + limit;
  while (Date.now() < end) {
    if (fn()) return;
    await sleep(15);
  }
  throw new Error('DOM condition not reached: ' + label);
}

const printer = standIn(KEY),
  phi = printer.state,
  PNG = printer.png;
const PRINTERS = phi.printers;
beforeEach(() =>
  Object.assign(phi, {
    ...{away: false, lost: false, refuse: '', deny: '', stage: 'SENT', hold: '', look: 0},
    ...{printers: PRINTERS, drawn: [], jobs: []},
  })
);

let temporary, child, url;
before(async () => {
  const port = await printer.listen(0);
  temporary = await mkdtemp(join(tmpdir(), 'reporting-l2-dom-'));
  execFileSync(
    process.env.REPORTING_GO || 'go',
    ['build', '-o', join(temporary, 'reporting-demo'), './cmd/reporting-demo'],
    {cwd: root, env: {...process.env, GOTOOLCHAIN: 'local'}, stdio: ['ignore', 'pipe', 'pipe'], timeout: 120000}
  );
  child = spawn(
    join(temporary, 'reporting-demo'),
    [
      ...['-profile', 'contract-simulator', '-memory', '-listen', '127.0.0.1:0'],
      ...['-phi', 'http://127.0.0.1:' + port, '-phi-tenant', 'demo'],
    ],
    {
      cwd: root,
      env: {
        ...process.env,
        REPORTING_DEMO_TOKEN: people.maker,
        REPORTING_DEMO_READER_TOKEN: people.reader,
        REPORTING_DEMO_PHI_KEY: KEY,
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
  printer.close();
  if (temporary) await rm(temporary, {recursive: true});
});

const label = (name, more) => ({
  schema_version: '1.0',
  kind: 'label',
  name,
  width: 100,
  height: 50,
  dpi: 203,
  fields: [{name: 'sku', label: '物料编号', type: 'text', required: true, max_length: 20, sample: 'A-1'}],
  elements: [{id: 'e1', type: 'text', x: 2, y: 2, width: 50, height: 10, field: 'sku', font_size: 10}],
  ...more,
});

// The console on the labels page with one person signed in. intercept answers a request in the server's place, or nothing.
async function opened(person, intercept, search = '') {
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
  const files = [];
  w.URL.createObjectURL = blob => files.push(blob) && 'blob:fixture';
  w.URL.revokeObjectURL = () => {};
  w.HTMLAnchorElement.prototype.click = function () {};
  w.fetch = async (path, options) =>
    (intercept && (await intercept(String(path), options))) || fetch(url + path, options);
  for (const name of ORDER) w.eval(scripts[name]);
  const $ = id => w.document.getElementById(id),
    page = $('page-labels');
  const fire = (el, type) => el.dispatchEvent(new w.Event(type, {bubbles: true, cancelable: true}));
  $('access-token').value = people[person];
  fire($('access-token'), 'input');
  fire($('connect-form'), 'submit');
  await until(() => $('connection-overlay').hidden, 'signed in');
  w.document.querySelector('[data-page="labels"]').click();
  await until(() => $('labels-refresh') || /没有读到/.test(page.textContent), 'the list');
  const a = {
    w,
    $,
    page,
    files,
    text: () => page.textContent.replace(/\s+/g, ' '),
    notice: () => $('notice').textContent,
    press(id) {
      assert.ok($(id), id + ' is not there');
      assert.equal($(id).disabled, false, id + ' is disabled');
      $(id).click();
    },
    // What somebody's file dialog gives the page.
    give(id, content) {
      const bytes = new TextEncoder().encode(typeof content === 'string' ? content : JSON.stringify(content));
      Object.defineProperty($(id + '-file'), 'files', {
        configurable: true,
        value: [{size: bytes.length, arrayBuffer: async () => bytes.buffer}],
      });
      fire($(id + '-file'), 'change');
    },
    fill(id, value) {
      $(id).value = value;
      fire($(id), 'input');
    },
    fire,
    async drawn() {
      await until(() => $('label-image'), 'the picture');
      assert.match($('label-image').getAttribute('src'), /^data:image\/png;base64,./);
    },
    pills: () => [...page.querySelectorAll('.pill')].map(p => p.textContent),
    state: version => page.querySelector('li[data-version="' + version + '"] .pill')?.textContent,
    async release(action, version) {
      a.press(action === 'publish' ? 'label-publish' : 'label-withdraw');
      assert.equal(w.document.activeElement, $('label-confirm'), 'the question has the focus');
      a.press('label-confirm');
      await until(() => a.state(version), 'the state after ' + action);
    },
    close() {
      w.close();
      assert.deepEqual(errors, []);
    },
  };
  return a;
}
const answered = (body, status = 200) =>
  new Response(JSON.stringify(body), {status, headers: {'Content-Type': 'application/json'}});

test('L2: a label from its file to a published version and back: looked at, saved, published, a second version, withdrawn', async () => {
  const a = await opened('maker');
  try {
    assert.match(a.text(), /还没有标签/);
    a.give('labels-new', label('箱唛 <b>1</b>'));
    await a.drawn();
    // Nothing is saved by looking.
    assert.equal(a.page.querySelector('h1').textContent, '箱唛 <b>1</b>');
    assert.equal(a.page.querySelector('h1 b'), null, 'a name is text');
    assert.match(a.text(), /还没有保存 · 100 × 50 毫米 · 203 dpi/);
    assert.equal(a.$('label-image').src, 'data:image/png;base64,' + PNG.toString('base64'), "PHI's bytes");
    assert.equal(a.$('label-publish'), null);
    assert.deepEqual(phi.drawn, ['zpl {"sku":"A-1"}']);
    phi.look = 400;
    a.press('label-save');
    await until(() => a.$('label-publish'), 'the saved version');
    assert.equal(a.$('label-publish').disabled, true, 'published only after PHI has drawn it');
    await a.drawn();
    phi.look = 0;
    assert.match(a.text(), /版本 1，共 1 个.*由您保存.*还没有发布过/);

    await a.release('publish', 1);
    await until(() => a.state(1) === '版本 1 · 已发布', 'published');
    assert.equal(a.notice(), '版本 1 已发布，大家可以打印了。');
    assert.equal(a.$('label-delete'), null, 'what is printed is not deleted');
    assert.equal(a.$('label-print').textContent, '打印');
    assert.equal(a.$('label-publish'), null, 'there is nothing left to publish');

    // The next version, from a file again. While it is not published the first one is printed.
    a.give('label-next', label('箱唛 <b>1</b>', {height: 60}));
    await until(() => a.$('label-save'), 'the file');
    await a.drawn();
    assert.equal(a.$('label-save').textContent, '保存为版本 2');
    a.press('label-save');
    await until(() => a.$('label-version'), 'two versions');
    assert.equal(a.$('label-version').value, '2');
    a.press('label-back');
    await until(() => a.$('labels-table'), 'the list');
    assert.deepEqual(a.pills(), ['版本 1 · 已发布', '版本 2 · 未发布']);

    // The first one is withdrawn; it cannot be published again.
    a.page.querySelector('[data-label]').click();
    await until(() => a.$('label-version'), 'the label');
    a.$('label-version').value = '1';
    a.fire(a.$('label-version'), 'change');
    await until(() => a.$('label-withdraw'), 'version 1');
    await a.release('withdraw', 1);
    await until(() => a.state(1) === '版本 1 · 已撤回', 'withdrawn');
    assert.equal(a.notice(), '版本 1 已撤回，不再打印。');
    assert.equal(a.$('label-print'), null, 'what is withdrawn is not printed');
    assert.equal(a.$('label-publish'), null);
    assert.deepEqual(
      [...a.page.querySelectorAll('.dataset-history li')].map(li => li.textContent.replace(/^.*?· /, '')),
      ['撤回版本 1 · 由您', '发布版本 1 · 由您']
    );

    // The file that comes back is the one that was given.
    a.press('label-download');
    assert.deepEqual(JSON.parse(await a.files.at(-1).text()), label('箱唛 <b>1</b>'));
    a.press('label-delete');
    a.press('label-confirm');
    await until(() => /还没有标签/.test(a.text()), 'the label is gone');
  } finally {
    a.close();
  }
});

test('L2: the picture is asked for with other values and for the other printer', async () => {
  const a = await opened('maker');
  try {
    a.give('labels-new', label('试'));
    await a.drawn();
    a.fill('label-value-sku', '很长的一个值');
    a.fire(a.page.querySelector('.label-values'), 'submit');
    await until(() => phi.drawn.length === 2, 'drawn again');
    await a.drawn();
    a.press('label-drop');
    await until(() => a.$('labels-refresh'), 'the list');
    a.give('labels-new', label('试'));
    await a.drawn();
    a.$('label-format').value = 'tspl';
    a.fire(a.$('label-format'), 'change');
    await until(() => phi.drawn.length === 4, 'the other printer');
    assert.deepEqual(phi.drawn.slice(1), ['zpl {"sku":"很长的一个值"}', 'zpl {"sku":"A-1"}', 'tspl {"sku":"A-1"}']);
  } finally {
    a.close();
  }
});

test('L2: while PHI is away there is no picture and nothing is published, and the page says why', async () => {
  const a = await opened('maker');
  try {
    a.give('labels-new', label('离线'));
    await a.drawn();
    phi.away = true;
    a.press('label-save');
    await until(() => a.$('label-trouble'), 'the reason');
    assert.equal(a.$('label-trouble').textContent, 'PHI 没有应答。没有预览，也不能发布。');
    assert.equal(a.$('label-publish').disabled, true);
    phi.away = false;
    a.press('label-redraw');
    await a.drawn();
    // It goes away between the picture and the publication: the server asks again and publishes nothing.
    phi.away = true;
    a.press('label-publish');
    a.press('label-confirm');
    await until(() => /发布标签：PHI 没有应答/.test(a.notice()), 'the refusal');
    assert.match(a.text(), /还没有发布过/);
    phi.away = false;

    await until(() => !a.$('label-publish').disabled, 'ready');
    await a.release('publish', 1);
    await until(() => a.state(1) === '版本 1 · 已发布', 'published at last');
  } finally {
    a.close();
  }
});

test('L2: a file that is no label, and a label with a fault, say what is wrong and where', async () => {
  const a = await opened('maker');
  try {
    for (const [content, says] of [
      ['{', /不是 JSON/],
      ['[]', /不是标签/],
      [{kind: 'document'}, /不是标签/],
      ['"' + 'x'.repeat(128 << 10) + '"', /最多 128 KiB/],
    ]) {
      a.give('labels-new', content);
      await until(() => says.test(a.notice()), String(says));
      assert.ok(a.$('labels-refresh'), 'the list stays');
    }
    const outside = label('出界');
    outside.elements[0].x = 90;
    a.give('labels-new', outside);
    await until(() => a.$('label-trouble'), 'the fault');
    assert.equal(a.$('label-trouble').textContent, '元素 e1：元素超出了标签的边。没有预览，也不能发布。');
    a.press('label-save');
    await until(() => /保存标签：元素 e1：元素超出了标签的边/.test(a.notice()), 'the server refuses it too');
    a.press('label-drop');
    await until(() => a.$('labels-refresh'), 'the list');
    // Fields of a file nobody has checked yet do not break the page.
    a.give('labels-new', {kind: 'label', name: 7, fields: [null, {name: 'x'}], elements: 'no'});
    await until(() => a.$('label-trouble'), 'a file of nonsense');
    assert.equal(a.page.querySelector('h1').textContent, '没有名称的标签');
  } finally {
    a.close();
  }
});

test('L2: a reader looks at a label and is not offered to change it', async () => {
  const maker = await opened('maker');
  maker.give('labels-new', label('大家看'));
  await maker.drawn();
  maker.press('label-save');
  await until(() => maker.$('label-publish'), 'saved');
  maker.close();
  const a = await opened('reader');
  try {
    [...a.page.querySelectorAll('[data-label]')].find(b => b.textContent === '大家看').click();
    await a.drawn();
    assert.equal(a.w.document.body.classList.contains('no-designer'), true);
    assert.equal(a.w.document.body.classList.contains('no-publisher'), true);
    // Printing is everybody's (ADR 0038), so the way to the page does not stand among what only a designer sees.
    assert.equal(a.w.document.querySelector('[data-page="labels"]').closest('[class*="needs-"]'), null);
    for (const id of ['label-next', 'label-delete']) assert.ok(a.$(id).classList.contains('needs-designer'), id);
    assert.ok(a.$('label-publish').classList.contains('needs-publisher'));
    assert.match(a.text(), /由同事保存/);
  } finally {
    a.close();
  }
});

test('L2: a deployment without PHI says so, shows what there is and offers no upload', async () => {
  const item = {id: 'a'.repeat(32), name: '旧标签', latest_version: 1, revision: 0, versions: []},
    entry = {id: item.id, version: 1, saved_by_me: true, saved_at: '2026-12-25T00:00:00Z', template: label('旧标签')},
    asked = [];
  const a = await opened('maker', path => {
    if (!path.includes('/labels')) return undefined;
    asked.push(path);
    if (path.endsWith('/labels')) return answered({phi: false, printing: false, labels: [item]});
    return answered(path.endsWith('/release') ? {revision: 0, versions: [], history: []} : entry);
  });
  try {
    assert.match(a.text(), /这里没有连接打印产品 PHI/);
    assert.equal(a.$('labels-new'), null);
    a.page.querySelector('[data-label]').click();
    await until(() => a.$('label-picture'), 'the label');
    assert.equal(a.$('label-picture').textContent, '这里没有连接 PHI，不能预览。');
    assert.equal(a.$('label-next'), null);
    assert.equal(a.$('label-publish').disabled, true);
    assert.equal(a.$('label-delete').disabled, false);
    assert.equal(
      asked.some(path => /capabilities|previews/.test(path)),
      false
    );
  } finally {
    a.close();
  }
  const b = await opened('maker', path => (/\/labels$/.test(path) ? answered({labels: 'none'}) : undefined));
  try {
    assert.match(b.text(), /标签没有读到/, 'an answer that is none is not shown as an empty list');
  } finally {
    b.close();
  }
});

// The Chinese a page has left but the data, in its texts and in the attributes that are read out.
function chinese(a) {
  const found = [],
    walker = a.w.document.createTreeWalker(a.page, a.w.NodeFilter.SHOW_TEXT);
  for (let t = walker.nextNode(); t; t = walker.nextNode())
    if (/[㐀-鿿，；：、。]/.test(t.nodeValue) && !t.parentElement.closest('[translate="no"]')) found.push(t.nodeValue);
  for (const el of a.page.querySelectorAll('*'))
    for (const name of ['aria-label', 'title', 'placeholder', 'alt', 'label'])
      if (/[㐀-鿿，；：、。]/.test(el.getAttribute(name) || '')) found.push(name + ' ' + el.getAttribute(name));
  return found;
}

test('L2: the page in English has no Chinese left but the data', async () => {
  const a = await opened('maker', undefined, '?lang=en');
  const left = () => chinese(a);
  try {
    await sleep(60);
    assert.deepEqual(left(), [], 'the list');
    a.give('labels-new', label('英文'));
    await a.drawn();
    await sleep(60);
    assert.deepEqual(left(), [], 'a file');
    a.press('label-save');
    await until(() => a.$('label-publish') && a.$('label-image'), 'saved');
    a.press('label-publish');
    await sleep(60);
    assert.deepEqual(left(), [], 'the question');
    assert.match(a.text(), /Once published, everybody can print version 1/);
    a.press('label-confirm');
    await until(() => /^Version 1 · published$/i.test(a.state(1)), 'published');
    await sleep(60);
    assert.deepEqual(left(), [], 'published');
  } finally {
    a.close();
  }
});

// ---- L3: the canvas ---------------------------------------------------------------------------------------------------------------------------

// A new label of 100 × 50 mm on the canvas.
async function canvas(a, name) {
  a.press('labels-create');
  await until(() => a.$('le-new-go'), 'the questions');
  a.fill('le-new-name', name);
  a.press('le-new-go');
  await until(() => a.$('le-canvas'), 'the canvas');
}
const pictured = a => until(() => /^PHI 画的/.test(a.$('le-state').textContent), "PHI's picture");
const choose = (a, id, value) => {
  a.$(id).value = value;
  assert.equal(a.$(id).value, value, id + ' has no ' + value);
  a.fire(a.$(id), 'change');
};
function field(a, values) {
  for (const [key, value] of Object.entries(values)) a.fill('le-field-' + key, value);
  a.press('le-field-ok');
}
const press = (a, key, more = {}, on = a.w.document.activeElement) =>
  on.dispatchEvent(new a.w.KeyboardEvent('keydown', {key, bubbles: true, cancelable: true, ...more}));
// The label as the server keeps it.
async function kept(id) {
  const v = await fetch(url + '/api/reporting/v1/labels/' + id, {headers: {Authorization: 'Bearer ' + people.maker}});
  return v.json();
}
const idOf = async name => {
  const v = await fetch(url + '/api/reporting/v1/labels', {headers: {Authorization: 'Bearer ' + people.maker}});
  return (await v.json()).labels.find(l => l.name === name).id;
};

test('L3: a label is designed from nothing: fields, elements, conditions, undo; what is saved is what was drawn', async () => {
  const a = await opened('maker');
  try {
    a.press('labels-create');
    await until(() => a.$('le-new-go'), 'the questions');
    a.press('le-new-go');
    assert.equal(a.page.querySelector('.le-new .report-wrong').textContent, '请写标签的名称。');
    assert.equal(a.w.document.activeElement, a.$('le-new-name'));
    a.fill('le-new-name', ' 发货 <b>标签</b> ');
    choose(a, 'le-new-size', '60x40');
    assert.deepEqual([a.$('le-new-width').value, a.$('le-new-height').value], ['60', '40']);
    a.fill('le-new-width', '4.9');
    assert.equal(a.$('le-new-size').value, '', 'no longer one of the sizes');
    a.press('le-new-go');
    assert.equal(a.page.querySelector('.le-new .report-wrong').textContent, '宽和高要在 5 到 1000 毫米之间。');
    a.fill('le-new-width', '80.5');
    // The resolutions are those PHI prints with.
    assert.deepEqual(
      [...a.$('le-new-dpi').options].map(o => o.value),
      ['203', '300']
    );
    choose(a, 'le-new-dpi', '300');
    a.press('le-new-go');
    await until(() => a.$('le-canvas'), 'the canvas');
    assert.equal(a.page.querySelector('h1').textContent, '发货 <b>标签</b>');
    assert.equal(a.$('le-save').disabled, true, 'a label without an element is not saved');
    assert.equal(a.$('le-state').textContent, '先往标签上加一个元素。');
    assert.deepEqual(phi.drawn, [], 'PHI is not asked for an empty label');

    // A field: what is wrong is said at the box it is about.
    a.press('le-field-new');
    for (const [values, says, at] of [
      [{label: ''}, /请写这个值是什么/, 'label'],
      [{label: '运单号', name: '运单'}, /字段名要以英文字母开头/, 'name'],
      [{name: 'waybill', length: '501'}, /最长字数要在 1 到 500 之间/, 'length'],
      [{length: '12'}, /必填的字段要有样例值/, 'sample'],
      [{sample: '1234567890123'}, /样例值比最长字数还长/, 'sample'],
    ]) {
      field(a, values);
      assert.match(a.page.querySelector('.le-field-form .report-wrong').textContent, says);
      assert.equal(a.w.document.activeElement, a.$('le-field-' + at));
    }
    field(a, {sample: 'SF100'});
    a.press('le-field-new');
    field(a, {label: '再来一个', name: 'WAYBILL', sample: '1'});
    assert.match(a.page.querySelector('.le-field-form .report-wrong').textContent, /已经有这个名字的字段/);
    a.press('le-field-cancel');

    // On the label as text, and in a bar code.
    a.press('le-field-put-0');
    assert.equal(a.$('le-content').value, 'waybill');
    a.press('le-add-barcode');
    assert.deepEqual(
      [...a.$('le-code').options].map(o => o.textContent),
      ['EAN-13', 'Code 128', 'Code 39', 'newcode'],
      'the codes that every printer language of PHI has'
    );
    choose(a, 'le-code', 'newcode');
    assert.match(
      a.$('le-properties').textContent,
      /words of the stand-in/,
      "a code without a name here has PHI's words"
    );
    choose(a, 'le-code', 'code39');
    choose(a, 'le-content', 'waybill');
    a.press('le-add-matrix');
    assert.equal(a.$('le-ecc').value, 'M');
    choose(a, 'le-code', 'datamatrix');
    assert.equal(a.$('le-ecc'), null);

    // A line of 20 × 0.5 mm at (5, 30), printed only when the number is a certain one.
    a.press('le-add-line');
    for (const [id, value] of [
      ['le-width', '20'],
      ['le-height', '0.5'],
      ['le-x', '5'],
      ['le-y', '30'],
    ]) {
      a.fill(id, value);
      a.fire(a.$(id), 'change');
    }
    a.$('le-when').click();
    assert.deepEqual(
      [...a.$('le-when-operator').options].map(o => o.value),
      ['eq', 'ne'],
      'a required field always has a value'
    );
    a.fill('le-when-value', 'SF200');
    a.fire(a.$('le-when-value'), 'change');

    // Taken back and done again.
    a.press('le-add-rect');
    assert.equal(a.page.querySelectorAll('[data-element]').length, 5);
    a.press('le-undo');
    assert.equal(a.page.querySelectorAll('[data-element]').length, 4);
    a.press('le-redo');
    a.press('le-remove');
    await pictured(a);
    assert.equal(phi.drawn.at(-1), 'zpl {"waybill":"SF100"}');
    choose(a, 'le-mode', 'longest');
    await until(() => phi.drawn.at(-1) === 'zpl {"waybill":"SF100SF100SF"}', 'the longest value');
    await pictured(a);

    // The field has another name: whoever used it follows. While it is in use it cannot be taken away.
    a.press('le-field-edit-0');
    field(a, {name: 'tracking'});
    a.press('le-field-drop-0');
    assert.equal(a.notice(), '元素 e1、e2、e4 用着这个字段：先改掉它们，再删除字段。');
    await pictured(a);
    assert.equal(a.$('le-dirty').hidden, false);
    a.press('le-save');
    await until(() => a.$('label-publish'), 'the saved version');
    assert.deepEqual((await kept(await idOf('发货 <b>标签</b>'))).template, {
      schema_version: '1.0',
      kind: 'label',
      name: '发货 <b>标签</b>',
      width: 80.5,
      height: 40,
      dpi: 300,
      fields: [{name: 'tracking', label: '运单号', type: 'text', required: true, max_length: 12, sample: 'SF100'}],
      elements: [
        {id: 'e1', type: 'text', x: 2, y: 2, width: 40, height: 5, field: 'tracking', font_size: 10},
        {
          ...{id: 'e2', type: 'barcode', x: 2, y: 8, width: 40, height: 15},
          ...{field: 'tracking', symbology: 'code39', human_readable: true},
        },
        {id: 'e3', type: 'matrix', x: 43, y: 2, width: 20, height: 20, text: '12345678', symbology: 'datamatrix'},
        {
          ...{id: 'e4', type: 'line', x: 5, y: 30, width: 20, height: 0.5},
          when: {field: 'tracking', operator: 'eq', value: 'SF200'},
        },
      ],
    });
  } finally {
    a.close();
  }
});

test('L3: elements are moved with the pointer and with the keys', async () => {
  const a = await opened('maker');
  try {
    await canvas(a, '移动');
    a.press('le-add-text');
    a.press('le-add-text');
    const svg = a.$('le-canvas'),
      scale = (Number(svg.getAttribute('width')) - 28) / 1000, // pixels a tenth of a millimetre; 14 pixels around the label
      where = () => ['le-x', 'le-y', 'le-width', 'le-height'].map(id => Number(a.$(id).value));
    const point = (type, x, y, more = {}) => {
      const target = more.on || svg;
      target.dispatchEvent(
        new a.w.MouseEvent(type, {
          ...{bubbles: true, cancelable: true, button: 0},
          ...{clientX: 14 + x * 10 * scale, clientY: 14 + y * 10 * scale, ...more.keys},
        })
      );
    };
    // The first one is at (2, 2) and 40 × 5 mm large: it is carried by 10 and 13.3 mm.
    point('pointerdown', 20, 4);
    assert.equal(a.$('le-item-e1').getAttribute('aria-pressed'), 'true');
    point('pointermove', 30, 17.3, {keys: {altKey: true}});
    assert.match(a.$('le-state').textContent, /草图/, 'what moves is not what PHI drew');
    assert.deepEqual(where(), [2, 2, 40, 5], 'nothing is changed before it is let go');
    point('pointerup', 30, 17.3);
    assert.deepEqual(where(), [12, 15.3, 40, 5]);
    // Near the left edge of the other one, at 43 mm, it goes there.
    point('pointerdown', 20, 17);
    point('pointermove', 50.6, 17);
    assert.equal(svg.querySelectorAll('.le-guides line').length, 1);
    point('pointerup', 50.6, 17);
    assert.deepEqual(where(), [43, 15.3, 40, 5]);
    // Escape leaves it where it was.
    point('pointerdown', 50, 17);
    point('pointermove', 60, 40);
    press(a, 'Escape');
    point('pointerup', 60, 40);
    assert.deepEqual(where(), [43, 15.3, 40, 5]);
    // The handle at the right makes it wider.
    const handle = svg.querySelector('.le-e');
    point('pointerdown', 83, 17.8, {on: handle});
    point('pointermove', 90, 17.8, {keys: {altKey: true}});
    point('pointerup', 90, 17.8);
    assert.deepEqual(where(), [43, 15.3, 47, 5]);

    // Keys: a tenth, with Shift a millimetre; one press after the other is one step back.
    a.page.querySelector('[data-element="e1"]').focus();
    press(a, 'ArrowLeft');
    press(a, 'ArrowDown', {shiftKey: true});
    assert.deepEqual(where(), [42.9, 16.3, 47, 5]);
    assert.equal(a.$('le-said').textContent, '左 42.9，上 16.3，宽 47，高 5 毫米');
    press(a, 'z', {ctrlKey: true});
    assert.deepEqual(where(), [43, 15.3, 47, 5]);
    press(a, 'd', {ctrlKey: true});
    assert.equal(a.w.document.activeElement.dataset.element, 'e3', 'the copy has the focus');
    press(a, 'Delete');
    assert.equal(a.page.querySelectorAll('[data-element]').length, 2);
    press(a, 'z', {ctrlKey: true});
    assert.equal(a.$('le-item-e3').getAttribute('aria-pressed'), 'true', 'what comes back is selected');
    press(a, 'y', {ctrlKey: true});
    assert.equal(a.page.querySelectorAll('[data-element]').length, 2);
    // Also while a box to tick has the focus.
    a.press('le-item-e1');
    a.$('le-bold').click();
    a.$('le-bold').focus();
    press(a, 'z', {ctrlKey: true});
    assert.equal(a.$('le-bold').checked, false);
    // In a box the keys are the box's.
    a.press('le-item-e1');
    a.$('le-text').focus();
    press(a, 'Delete');
    press(a, 'ArrowLeft');
    assert.deepEqual(where(), [43, 15.3, 47, 5]);
    // Turned, it is seen upright; its own width stays.
    choose(a, 'le-turn', '90');
    assert.deepEqual(where(), [64, 0, 47, 5]);
    // Of 47 by 5.1 mm the turned edges lie on half a tenth. What was typed is what stands there.
    for (const [id, value] of [
      ['le-height', '5.1'],
      ['le-x', '10'],
      ['le-y', '1'],
    ]) {
      a.fill(id, value);
      a.fire(a.$(id), 'change');
    }
    assert.deepEqual(where(), [10, 1, 47, 5.1]);
    // The focus goes from one element to the next.
    a.page.querySelector('[data-element="e2"]').focus();
    assert.equal(a.$('le-item-e2').getAttribute('aria-pressed'), 'true');
    press(a, 'Escape');
    assert.equal(a.$('le-name').value, '移动', 'nothing is selected: the settings of the label');
  } finally {
    a.close();
  }
});

test('L3: PHI is asked once at a time and for the newest; what it refuses is named, and its absence is said', async () => {
  const a = await opened('maker');
  try {
    await canvas(a, '预览');
    phi.look = 400;
    a.press('le-add-text');
    await until(() => phi.drawn.length === 1, 'asked');
    for (const text of ['一', '一二', '一二三']) {
      a.fill('le-text', text);
      await sleep(30);
    }
    await sleep(500);
    phi.look = 0;
    await pictured(a);
    assert.equal(phi.drawn.length, 2, 'not for every letter');
    // What was typed in one box is one step.
    a.press('le-undo');
    assert.equal(a.$('le-text').value, '文字');

    phi.deny =
      'zpl: node e2 (barcode): symbol of 143 modules, white space on both sides included, needs at least 35.8 mm at 203 dpi, the node has 9.0 mm';
    a.press('le-add-barcode');
    await until(() => a.$('le-trouble').textContent, 'the refusal');
    assert.equal(
      a.$('le-trouble').querySelector('p').textContent,
      '元素 e2：条码要 35.8 毫米才放得下，它的框只有 9.0 毫米：把框拉大，或把字段的最长字数改小'
    );
    assert.equal(a.$('le-trouble').querySelector('code').textContent, phi.deny);
    assert.equal(a.$('le-trouble').querySelector('code').getAttribute('translate'), 'no');
    assert.ok(a.$('le-item-e2').classList.contains('bad'));
    assert.equal(a.$('le-state').textContent, '蓝色的部分是草图，不是打印出来的样子。');
    assert.equal(a.$('le-save').disabled, false, 'a label with a fault can be kept');
    a.press('le-item-e1');
    a.press('le-accused');
    assert.equal(a.w.document.activeElement.dataset.element, 'e2');

    phi.deny = '';
    phi.away = true;
    a.press('le-remove');
    await until(() => /PHI 没有应答/.test(a.$('le-trouble').textContent), 'PHI is away');
    phi.away = false;
    a.press('le-again');
    await pictured(a);
    assert.equal(a.$('le-trouble').textContent, '');
  } finally {
    a.close();
  }
});

test('L3: unsaved work stays while somebody looks around, and is not lost to a colleague or a second label', async () => {
  const a = await opened('maker');
  try {
    await canvas(a, '没存完');
    const leaving = () => !a.w.dispatchEvent(new a.w.Event('beforeunload', {cancelable: true}));
    assert.equal(leaving(), false, 'nothing is lost yet');
    a.press('le-add-text');
    assert.equal(leaving(), true, 'the browser asks before the page is closed');
    a.press('label-back');
    await until(() => a.$('labels-unsaved'), 'the list');
    assert.match(a.$('labels-unsaved').textContent, /有未保存的修改：没存完/);
    a.press('labels-create');
    assert.equal(a.notice(), '有未保存的修改：先保存或放弃。');
    a.press('labels-resume');
    await pictured(a);
    a.press('le-save');
    await until(() => a.$('label-publish'), 'version 1');

    // On from there; meanwhile somebody saves version 2.
    a.press('label-edit');
    await until(() => a.$('le-canvas'), 'the canvas');
    assert.equal(a.$('le-dirty').hidden, true);
    assert.equal(a.$('le-save').textContent, '保存为版本 2');
    a.fill('le-name', '没存完了');
    a.fire(a.$('le-name'), 'change');
    const id = await idOf('没存完'),
      first = (await kept(id)).template;
    const other = await fetch(url + '/api/reporting/v1/labels', {
      method: 'POST',
      headers: {Authorization: 'Bearer ' + people.maker, 'Content-Type': 'application/json'},
      body: JSON.stringify({id, expected_version: 1, template: {...first, height: 60}}),
    });
    assert.equal(other.status, 201);
    a.press('le-save');
    await until(() => /别处已经保存了更新的版本/.test(a.notice()), 'the conflict');
    assert.equal(a.$('le-save').textContent, '保存为版本 3');
    assert.equal(a.$('le-name').value, '没存完了', 'the work is still there');
    a.press('le-save');
    await until(() => a.$('label-version'), 'version 3');
    const now = await kept(id);
    assert.deepEqual([now.version, now.template.name, now.template.height], [3, '没存完了', 50]);

    // From an older version, thrown away.
    choose(a, 'label-version', '2');
    await until(() => a.$('label-edit') && a.$('label-version').value === '2' && /60 毫米/.test(a.text()), 'version 2');
    a.press('label-edit');
    await until(() => a.$('le-canvas'), 'the canvas');
    assert.match(a.text(), /从版本 2 改起/);
    assert.equal(a.$('le-save').textContent, '保存为版本 4');
    a.press('le-add-line');
    a.press('label-back');
    await until(() => a.$('labels-discard'), 'the list');
    a.press('labels-discard');
    assert.equal(a.$('labels-unsaved'), null);
    assert.equal(leaving(), false);
  } finally {
    a.close();
  }
});

test('L3: what is changed while a version is being saved is not lost', async () => {
  let saving = false;
  const a = await opened('maker', async (path, options) => {
    if (!path.endsWith('/labels') || options?.method !== 'POST') return;
    saving = true;
    await sleep(300);
  });
  try {
    await canvas(a, '边存边改');
    a.press('le-add-text');
    a.press('le-save');
    await until(() => saving, 'the request');
    a.fill('le-text', '后来写的');
    await until(() => a.$('le-save').textContent === '保存为版本 2', 'version 1');
    assert.equal(a.$('le-dirty').hidden, false);
    assert.equal(a.page.querySelector('.le-words').textContent, '后来写的');
    assert.equal((await kept(await idOf('边存边改'))).template.elements[0].text, '文字');
    a.press('le-save');
    await until(() => a.$('label-version'), 'version 2');
    assert.equal((await kept(await idOf('边存边改'))).template.elements[0].text, '后来写的');
  } finally {
    a.close();
  }
});

test('L3: a file can be changed on the canvas, and so can a label that is published, with its name', async () => {
  const a = await opened('maker');
  try {
    a.give('labels-new', label('来自文件'));
    await a.drawn();
    a.press('label-edit');
    await until(() => a.$('le-canvas'), 'the canvas');
    assert.equal(a.$('le-dirty').hidden, false, 'a file is not saved yet');
    assert.equal(a.$('le-name').readOnly, false);
    a.press('le-save');
    await until(() => a.$('label-publish') && a.$('label-image'), 'saved');
    await a.release('publish', 1);
    await until(() => a.state(1) === '版本 1 · 已发布', 'published');
    a.press('label-edit');
    await until(() => a.$('le-canvas'), 'the canvas');
    assert.equal(a.$('le-name').readOnly, false);

    // A file from elsewhere, whose image is not here: it is put right on the canvas. One that is no sound label is not opened there.
    a.press('label-back');
    await until(() => a.$('labels-new'), 'the list');
    const element = {id: 'e1', type: 'image', x: 2, y: 2, width: 20, height: 20};
    a.give(
      'labels-new',
      label('外来的', {elements: [{...element, image: {id: 'a'.repeat(32), sha256: 'b'.repeat(64)}}]})
    );
    await until(() => a.$('label-trouble'), 'the missing image');
    a.press('label-edit');
    await until(() => a.$('le-trouble')?.textContent, 'the canvas');
    assert.equal(a.$('le-trouble').textContent, '元素 e1：图片已经不在，或不是标签里写的那一张选中这个元素');
    a.press('le-item-e1');
    a.press('le-remove');
    a.press('le-add-text');
    await pictured(a);
    a.press('label-back');
    await until(() => a.$('labels-discard'), 'the list');
    a.press('labels-discard');
    a.give('labels-new', label('坏的', {elements: [{...element, type: 'text', x: 'left'}]}));
    await until(() => a.$('label-trouble'), 'a file with a fault');
    assert.equal(a.$('label-edit'), null);
  } finally {
    a.close();
  }
});

test('L3: an image is uploaded, put on the label, and not deleted while a label shows it', async () => {
  const a = await opened('maker');
  const upload = bytes => {
    Object.defineProperty(a.$('le-image-file'), 'files', {
      configurable: true,
      value: [{size: bytes.length, arrayBuffer: async () => new Uint8Array(bytes).buffer}],
    });
    a.fire(a.$('le-image-file'), 'change');
  };
  try {
    await canvas(a, '有图');
    a.press('le-add-image');
    await until(() => a.$('le-image-file'), 'the choice');
    upload(Buffer.alloc((512 << 10) + 1));
    assert.match(a.notice(), /图片最多 512 KiB/);
    upload(Buffer.from('no picture'));
    await until(() => /图片没有上传：这不是 PNG 或 JPEG/.test(a.notice()), 'the refusal');
    upload(PNG); // 480 × 400 pixels
    await until(() => a.page.querySelector('[data-element="e1"]'), 'the element');
    assert.deepEqual([a.$('le-width').value, a.$('le-height').value], ['20', '16.7'], 'as the picture is, 20 mm long');
    await until(() => a.page.querySelector('.le-thumb img'), 'its small picture');
    await pictured(a);
    // On this label: not deleted. After it is saved, the server says so too.
    const drop = () => a.page.querySelector('.le-image .btn').click();
    drop();
    await until(() => a.notice() === '这张图片在这个标签上，不能删除。', 'kept');
    a.press('le-save');
    await until(() => a.$('label-publish'), 'saved');
    const saved = (await kept(await idOf('有图'))).template.elements[0];
    assert.deepEqual(Object.keys(saved.image), ['id', 'sha256']);
    a.press('label-back');
    await until(() => a.$('labels-create'), 'the list');
    await canvas(a, '没有图');
    a.press('le-add-image');
    await until(() => a.page.querySelector('.le-image .btn'), 'the images');
    drop();
    await until(() => a.notice() === '有标签的某个版本用着这张图片，不能删除。', 'the server keeps it');
    a.press('le-image-cancel');
    assert.ok(a.$('le-name'));
  } finally {
    a.close();
  }
});

test('L3: who only reads is not offered the canvas, and without PHI there is none', async () => {
  const id = await made('只能看', {}, false),
    reader = await opened('reader');
  try {
    assert.ok(reader.$('labels-create').classList.contains('needs-designer'));
    reader.page.querySelector('[data-label="' + id + '"]').click();
    await until(() => reader.$('label-edit'), 'a label');
    assert.ok(reader.$('label-edit').classList.contains('needs-designer'));
  } finally {
    reader.close();
  }
  const a = await opened('maker', path =>
    path.endsWith('/labels') ? answered({phi: false, printing: false, labels: []}) : undefined
  );
  try {
    assert.equal(a.$('labels-create'), null);
    assert.match(a.text(), /这里没有连接打印产品 PHI/);
  } finally {
    a.close();
  }
});

test('L3: the canvas in English has no Chinese left but the data', async () => {
  const a = await opened('maker', undefined, '?lang=en');
  const none = async what => {
    await sleep(60);
    assert.deepEqual(chinese(a), [], what);
  };
  try {
    a.press('labels-create');
    await until(() => a.$('le-new-go'), 'the questions');
    a.press('le-new-go');
    await none('the questions');
    a.fill('le-new-name', '英文画布');
    a.press('le-new-go');
    await until(() => a.$('le-canvas'), 'the canvas');
    await none('an empty label');
    a.press('le-field-new');
    field(a, {label: '备注', name: 'note', sample: '1'});
    a.press('le-field-edit-0');
    await none('a field');
    a.press('le-field-cancel');
    for (const type of ['text', 'barcode', 'matrix', 'line', 'rect']) {
      a.press('le-add-' + type);
      a.$('le-when').click();
      await none(type);
    }
    a.press('le-add-image');
    await until(() => a.page.querySelector('.le-image'), 'the images');
    await none('the images');
    phi.deny = 'node e1 (text): 不行';
    a.press('le-image-cancel');
    choose(a, 'le-mode', 'longest');
    await until(() => a.$('le-trouble').textContent, 'a refusal');
    await none('a refusal');
    phi.deny = '';
    a.press('label-back');
    await until(() => a.$('labels-unsaved'), 'the list');
    await none('unsaved work on the list');
  } finally {
    a.close();
  }
});

// ---- L4: printing ------------------------------------------------------------------------------------------------------------------------------

// A label of three fields, of which the last can stay empty.
const fields = [
  {name: 'sku', label: '物料编号', type: 'text', required: true, max_length: 20, sample: 'A-1'},
  {name: 'qty', label: '数量', type: 'integer', required: true, max_length: 6, sample: '12'},
  {name: 'expiry', label: '有效期', type: 'date', required: false, sample: '2027-01-31'},
];
// The label as the API keeps it, published or not.
async function made(name, more = {fields}, publish = true) {
  const call = async (path, body) => {
    const answer = await fetch(url + '/api/reporting/v1/labels' + path, {
      method: 'POST',
      headers: {Authorization: 'Bearer ' + people.maker, 'Content-Type': 'application/json'},
      body: JSON.stringify(body),
    });
    assert.ok(answer.ok, path + ' ' + answer.status);
    return answer.json();
  };
  const {id} = await call('', {id: '', expected_version: 0, template: label(name, more)});
  if (publish) await call('/' + id + '/release', {action: 'publish', version: 1, expected_revision: 0});
  phi.drawn = [];
  return id;
}
async function printing(a, id) {
  a.page.querySelector('[data-print="' + id + '"]').click();
  await until(() => a.$('lp-printer') && a.$('lp-prints').textContent !== '正在读取…', 'the print view');
}
const wrong = (a, name) => a.$('lp-wrong-' + name).textContent;
const rested = a => until(() => !a.$('lp-go').disabled, 'ready for the next print');

test('L4: a reader opens a label, fills it in with a scanner, prints it and sees what came of it', async () => {
  const id = await made('收货 <b>标签</b>');
  const a = await opened('reader');
  try {
    // For somebody who only reads, the name of the label is the way to print it too.
    a.page.querySelector('[data-label="' + id + '"]').click();
    await until(() => a.$('lp-printer'), 'the print view');
    assert.equal(a.page.querySelector('h1').textContent, '收货 <b>标签</b>');
    assert.match(a.text(), /打印版本 1 · 100 × 50 毫米/);
    assert.equal(a.w.document.activeElement, a.$('lp-value-sku'), 'the first box has the focus');
    assert.equal(a.$('lp-value-sku').value, '', 'a sample is not printed by mistake');
    assert.equal(a.$('lp-value-sku').placeholder, '例：A-1');
    assert.equal(a.$('lp-value-expiry').type, 'date');
    await until(() => a.$('lp-image'), 'the picture');
    assert.match(a.$('lp-state').textContent, /用样例值画的/);
    assert.match(a.$('lp-prints').textContent, /还没有打印过/);

    // The scanner types and ends with Enter: that goes on, and prints nothing.
    a.fill('lp-value-sku', '6901234567892');
    press(a, 'Enter');
    assert.equal(a.w.document.activeElement, a.$('lp-value-qty'));
    a.fill('lp-value-qty', '40');
    press(a, 'Enter');
    press(a, 'Enter');
    assert.equal(a.w.document.activeElement, a.$('lp-printer'), 'the printer is still to be chosen');
    assert.deepEqual(
      [...a.$('lp-printer').options].map(o => o.textContent),
      ['选择打印机', '一号门 Zebra', '旧打印机'],
      'those of the site'
    );
    assert.equal(a.page.querySelector('#lp-printer optgroup').label, '不确定是不是标签打印机');
    choose(a, 'lp-printer', 'pc-1\nZebra');
    await until(() => /按你填的值画的/.test(a.$('lp-state').textContent), 'the picture of the values');
    assert.equal(phi.drawn.at(-1), 'zpl {"qty":"40","sku":"6901234567892"}');
    a.fill('lp-copies', '3');
    assert.equal(a.$('lp-go').textContent, '打印 3 张');
    phi.stage = 'WAITING';
    a.press('lp-go');
    a.$('lp-go').click();
    await until(() => a.page.querySelector('[data-print="job-1"]'), 'the print');
    a.$('lp-go').click();
    assert.match(a.$('lp-mine').textContent, /^刚才的 3 张等待打印一号门 Zebra$/);
    assert.equal(a.w.document.activeElement, a.$('lp-value-sku'), 'on to the next label');
    const line = () => a.page.querySelector('[data-print="job-1"]').textContent;
    assert.match(line(), /^等待打印.*3 张.*一号门 Zebra.*6901234567892 · 40$/);
    phi.jobs[0].stage = 'SENT';
    await until(() => /^已送到打印机/.test(line()), 'the page asks on');
    assert.match(a.$('lp-mine').textContent, /^刚才的 3 张已送到打印机/);
    assert.equal(phi.jobs.length, 1, 'three clicks are one print');
    const {label: design, parameters, copies, target, business_ref} = phi.jobs[0];
    assert.deepEqual(
      [parameters, copies, target, business_ref],
      [
        {sku: '6901234567892', qty: '40'},
        3,
        {site_id: 'default', device_id: 'pc-1', printer_id: 'Zebra'},
        {type: 'label', id: '收货 <b>标签</b> / 1'},
      ]
    );
    assert.deepEqual(Object.keys(design).sort(), ['compiler_version', 'schema_json', 'source']);

    // The same again is a print of its own, once the first is done with.
    await rested(a);
    a.press('lp-go');
    await until(() => phi.jobs.length === 2, 'the second print');

    // Another label is printed on the same printer unless somebody says otherwise.
    a.press('label-back');
    await until(() => a.$('labels-table'), 'the list');
    await printing(a, id);
    assert.equal(a.$('lp-printer').value, 'pc-1\nZebra');
    a.press('lp-look');
    await a.drawn();
    assert.equal(a.w.document.body.classList.contains('no-designer'), true);
  } finally {
    a.close();
  }
});

test('L4: what is wrong is said at its box before anything is sent, and PHI refuses in its own words', async () => {
  const id = await made('错的');
  const a = await opened('maker');
  try {
    await printing(a, id);
    a.press('lp-go');
    assert.deepEqual([wrong(a, 'sku'), wrong(a, 'qty'), wrong(a, 'expiry')], ['请填写', '请填写', '']);
    assert.equal(a.$('lp-value-sku').getAttribute('aria-invalid'), 'true');
    assert.equal(a.w.document.activeElement, a.$('lp-value-sku'));
    // Nothing of a scan is cut off: it is said to be too long.
    a.fill('lp-value-sku', 'x'.repeat(21));
    assert.equal(wrong(a, 'sku'), '最多 20 个字，现在是 21 个');
    a.fill('lp-value-sku', 'A');
    assert.equal(wrong(a, 'sku'), '');
    a.fill('lp-value-qty', '1.5');
    a.press('lp-go');
    assert.equal(wrong(a, 'qty'), '请填整数，例如 12');
    a.fill('lp-value-qty', '1');
    a.press('lp-go');
    assert.equal(a.$('lp-note').textContent, '请选择打印机。');
    // A printer that is off and of which nobody knows what it speaks.
    choose(a, 'lp-printer', 'pc-2\nOld');
    assert.match(a.$('lp-offline').textContent, /没有联机/);
    a.press('lp-go');
    assert.equal(a.$('lp-note').textContent, '请选择打印机语言。');
    choose(a, 'lp-language', 'tspl');
    a.fill('lp-copies', '501');
    a.press('lp-go');
    assert.equal(a.$('lp-note').textContent, '张数要在 1 到 500 之间。');
    a.fill('lp-copies', '1');
    assert.equal(phi.jobs.length, 0);
    phi.stage = 'WAITING';
    a.press('lp-go');
    await until(() => a.page.querySelector('[data-print="job-1"]'), 'the print');
    assert.deepEqual(phi.jobs[0].options, {output_format: 'tspl'});
    assert.match(a.page.querySelector('[data-print="job-1"]').textContent, /联机以后会打印/);

    // PHI cannot draw the values: they are not sent either.
    phi.deny = 'nodes[0]: 太宽 <i>';
    a.fill('lp-value-sku', 'B');
    await until(() => /这些值印不出来/.test(a.$('lp-state').textContent), 'the refusal');
    assert.equal(a.page.querySelector('#lp-picture code').textContent, 'nodes[0]: 太宽 <i>');
    await sleep(1100);
    assert.equal(a.$('lp-go').disabled, true);
    phi.deny = '';
    a.fill('lp-value-sku', 'C');
    await rested(a);
    // It refuses the print itself, and what stopped is said with what to do.
    phi.refuse = 'nodes[0]: 不行';
    a.press('lp-go');
    await until(() => /没有打印：PHI 拒绝了这个标签：nodes\[0\]: 不行/.test(a.$('lp-note').textContent), 'refused');
    Object.assign(phi, {refuse: '', stage: 'STOPPED', hold: 'RENDER_FAILED'});
    a.press('lp-go');
    await until(() => a.page.querySelector('[data-print="job-2"]'), 'the second print');
    assert.match(a.page.querySelector('[data-print="job-2"]').textContent, /^没有开始.*请检查填的值/);
  } finally {
    a.close();
  }
});

test('L4: when no answer comes the same print is sent again and printed once; other content is another print', async () => {
  const id = await made('没有应答');
  const a = await opened('maker');
  try {
    await printing(a, id);
    a.fill('lp-value-sku', 'A');
    a.fill('lp-value-qty', '1');
    choose(a, 'lp-printer', 'pc-1\nZebra');
    phi.lost = true;
    a.press('lp-go');
    await until(() => /没有得到应答.*不会多印/.test(a.$('lp-note').textContent), 'no answer');
    assert.equal(phi.jobs.length, 1, 'PHI has it');
    phi.lost = false;
    await rested(a);
    a.press('lp-go');
    await until(() => a.page.querySelector('[data-print="job-1"]'), 'the print');
    assert.equal(phi.jobs.length, 1, 'once');
    await rested(a);
    phi.lost = true;
    a.press('lp-go');
    await until(() => phi.jobs.length === 2 && /没有得到应答/.test(a.$('lp-note').textContent), 'no answer again');
    phi.lost = false;
    a.fill('lp-value-qty', '2');
    a.press('lp-go');
    await until(() => phi.jobs.length === 3, 'another content is another print');

    // Withdrawn meanwhile.
    await rested(a);
    await fetch(url + '/api/reporting/v1/labels/' + id + '/release', {
      method: 'POST',
      headers: {Authorization: 'Bearer ' + people.maker, 'Content-Type': 'application/json'},
      body: JSON.stringify({action: 'withdraw', version: 1, expected_revision: 1}),
    });
    a.press('lp-go');
    await until(() => a.$('lp-note').textContent === '这个版本已经撤回，不能再打印。', 'withdrawn');
    assert.equal(phi.jobs.length, 3);
  } finally {
    a.close();
  }
});

test('L4: a version that is not published is tried on paper by its designer, one copy with the samples', async () => {
  const id = await made('试打', {fields}, false);
  const reader = await opened('reader');
  try {
    assert.equal(reader.page.querySelector('[data-print="' + id + '"]'), null, 'nothing to print yet');
    reader.page.querySelector('[data-label="' + id + '"]').click();
    await until(() => reader.$('label-print'), 'the label');
    assert.ok(reader.$('label-print').classList.contains('needs-designer-or-publisher'));
  } finally {
    reader.close();
  }
  const a = await opened('maker');
  try {
    a.page.querySelector('[data-label="' + id + '"]').click();
    await a.drawn();
    a.press('label-print');
    await until(() => a.$('lp-printer'), 'the print view');
    assert.equal(a.$('lp-value-sku').value, 'A-1');
    assert.equal(a.$('lp-copies'), null);
    assert.equal(a.$('lp-go').textContent, '试打一张');
    choose(a, 'lp-printer', 'pc-1\nZebra');
    a.press('lp-go');
    await until(() => phi.jobs.length === 1, 'the print');
    assert.deepEqual([phi.jobs[0].copies, phi.jobs[0].parameters.expiry], [1, '2027-01-31']);
  } finally {
    a.close();
  }
});

test('L4: without a site, a printer or an answer the page says what is missing', async () => {
  const id = await made('没有打印机');
  const none = await opened('maker', async (path, options) => {
    if (!path.endsWith('/labels') || options?.method === 'POST') return undefined;
    const got = await (await fetch(url + path, options)).json();
    return answered({...got, printing: false});
  });
  try {
    assert.match(none.text(), /还不能从这里打印/);
    assert.equal(none.page.querySelector('[data-print]'), null);
  } finally {
    none.close();
  }
  const a = await opened('maker');
  try {
    phi.printers = [];
    a.page.querySelector('[data-print="' + id + '"]').click();
    await until(() => a.$('lp-printers-again'), 'no printer');
    assert.match(a.text(), /这里还没有打印机/);
    assert.equal(a.$('lp-go').disabled, true);
    phi.away = true;
    a.press('lp-printers-again');
    await until(() => /打印机没有读到：PHI 没有应答/.test(a.text()), 'PHI is away');
    phi.away = false;
    phi.printers = PRINTERS.slice(0, 1);
    a.press('lp-printers-again');
    await until(() => a.$('lp-printer'), 'a printer');
    assert.equal(a.$('lp-printer').value, 'pc-1\nZebra', 'the only one there is');
  } finally {
    a.close();
  }
});

test('L4: many labels are found by their name', async () => {
  const item = n => ({
    ...{id: String(n).padStart(32, '0'), name: n === 3 ? '出库 Box' : '标签 ' + n, latest_version: 1, revision: 0},
    ...{saved_at: '2026-12-25T00:00:00Z', versions: []},
  });
  const labels = Array.from({length: 9}, (_, n) => item(n));
  const a = await opened('maker', (path, options) =>
    path.endsWith('/labels') && options?.method !== 'POST' ? answered({phi: true, printing: true, labels}) : undefined
  );
  try {
    a.fill('labels-search', ' box ');
    const shown = () => [...a.$('labels-table').tBodies[0].rows].filter(r => !r.hidden).map(r => r.dataset.name);
    assert.deepEqual(shown(), ['出库 box']);
    a.fill('labels-search', '没有的');
    assert.deepEqual(shown(), []);
    assert.match(a.text(), /没有这个名字的标签/);
    a.fill('labels-search', '');
    assert.equal(shown().length, 9);
  } finally {
    a.close();
  }
});

test('L4: the print view in English has no Chinese left but the data', async () => {
  const id = await made('英文打印');
  const a = await opened('maker', undefined, '?lang=en');
  const none = async what => {
    await sleep(60);
    assert.deepEqual(chinese(a), [], what);
  };
  try {
    await printing(a, id);
    await until(() => a.$('lp-image'), 'the picture');
    await none('the view');
    a.press('lp-go');
    await none('what is missing');
    a.fill('lp-value-sku', 'A');
    a.fill('lp-value-qty', '1');
    choose(a, 'lp-printer', 'pc-2\nOld');
    await none('a printer that is off');
    choose(a, 'lp-language', 'tspl');
    for (const stage of [
      'WAITING',
      'PRINTING',
      'SENT',
      'PRINTED',
      'CHECK',
      'STOPPED',
      'NOT_PRINTED',
      'CANCELED',
      'RESTING',
    ])
      phi.jobs.push({
        ...{id: 'old-' + stage, stage, idempotency_key: 'idp-reporting-label-' + id + '-' + stage, copies: 2},
        ...{created_at: '2026-12-25T00:00:00Z', target: {site_id: 'default', device_id: 'pc-1', printer_id: 'Zebra'}},
      });
    phi.lost = true;
    a.press('lp-go');
    await until(() => /No answer came/.test(a.$('lp-note').textContent), 'no answer');
    a.press('lp-prints-again');
    await until(() => a.page.querySelector('[data-print="old-RESTING"]'), 'every stage');
    await none('every stage');
  } finally {
    a.close();
  }
});
