// L2 (docs/L2_SCOPE.md): the labels page in jsdom against the real Go server, whose demo talks to a stand-in for PHI written here: it
// answers what the page's steps need and is not PHI (scripts/check_labels_phi.py asks a real one). Software DOM tests, not browser QA.
import {test, before, after, beforeEach} from 'node:test';
import assert from 'node:assert/strict';
import {readFile, mkdtemp, rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join, resolve} from 'node:path';
import {createServer} from 'node:http';
import {spawn, execFileSync} from 'node:child_process';
import {randomBytes, webcrypto} from 'node:crypto';
import {JSDOM, VirtualConsole} from 'jsdom';

const root = resolve(import.meta.dirname, '..'),
  assets = join(root, 'console/assets');
const html = await readFile(join(assets, 'index.html'), 'utf8');
const ORDER = [...html.matchAll(/<script[^>]* src="[^"]*?([a-z-]+\.js)[^"]*"/g)].map(m => m[1]);
const scripts = {};
for (const name of ORDER) scripts[name] = await readFile(join(assets, name), 'utf8');
const people = {maker: randomBytes(32).toString('hex'), reader: randomBytes(32).toString('hex')};
const KEY = 'key-of-the-stand-in';
const PNG = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAAAAAA6fptVAAAACklEQVR4nGNgAAAAAgABSK+kcQAAAABJRU5ErkJggg==',
  'base64'
);
const sleep = ms => new Promise(done => setTimeout(done, ms));
async function until(fn, label, limit = 8000) {
  const end = Date.now() + limit;
  while (Date.now() < end) {
    if (fn()) return;
    await sleep(15);
  }
  throw new Error('DOM condition not reached: ' + label);
}

// ---- the stand-in for PHI -------------------------------------------------------------------------------------------------------------------
// slow: how long it takes to answer a publication or a withdrawal; look: to draw.
const phi = {away: false, refuse: '', slow: 0, look: 0, drawn: [], kept: new Map()};
beforeEach(() => Object.assign(phi, {away: false, refuse: '', slow: 0, look: 0, drawn: []}));
const BOTH = ['zpl', 'tspl'];
const CAPABILITIES = {
  source_format: 'phi-node-ir',
  compiler_version: 'phi-node-ir/v1',
  unit: '0.01mm',
  dpi: [203],
  rotations: [0],
  output_formats: BOTH,
  max_image_bytes: 1024,
  node_types: ['text', 'group'].map(type => ({type, output_formats: BOTH})),
  symbologies: [],
};
const printer = createServer(async (req, res) => {
  let body = '';
  for await (const chunk of req) body += chunk;
  const answer = (status, value) => {
    res.writeHead(status, {'Content-Type': 'application/json'});
    res.end(JSON.stringify(value));
  };
  if (phi.away) return answer(503, {});
  if (req.headers['x-api-key'] !== KEY) return answer(401, {});
  if (req.url === '/v1/label-capabilities') return answer(200, CAPABILITIES);
  if (req.url === '/v1/previews') {
    const asked = JSON.parse(body);
    phi.drawn.push(asked.output_format + ' ' + JSON.stringify(asked.parameters));
    await sleep(phi.look);
    res.writeHead(200, {'Content-Type': 'image/png'});
    return res.end(PNG);
  }
  await sleep(phi.slow);
  const [, id, version, withdraw] = /^\/v1\/templates\/([^/]+)\/versions\/(\d+)(\/withdraw)?$/.exec(req.url),
    key = id + '/' + version;
  if (!withdraw && phi.refuse) return answer(422, {error: {code: 'REFUSED', message: phi.refuse}});
  if (!withdraw) phi.kept.set(key, JSON.parse(body).source_checksum);
  answer(200, {
    template_id: id,
    version: Number(version),
    status: withdraw ? 'withdrawn' : 'published',
    source_checksum: phi.kept.get(key),
  });
});

let temporary, child, url;
before(async () => {
  await new Promise(done => printer.listen(0, '127.0.0.1', done));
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
      ...['-phi', 'http://127.0.0.1:' + printer.address().port, '-phi-tenant', 'demo'],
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
  printer.closeAllConnections();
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

test('L2: a label from its file to PHI and back: looked at, saved, published, a second version, withdrawn', async () => {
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
    assert.match(a.text(), /版本 1，共 1 个.*由你保存.*还没有发布过/);

    // PHI takes a while: until it has the version the page does not say that it can be printed.
    phi.slow = 700;
    await a.release('publish', 1);
    assert.equal(a.state(1), '版本 1 · 等待送到 PHI');
    assert.match(a.text(), /PHI 还没有这个版本，现在还打印不了/);
    assert.equal(a.$('label-delete'), null, 'what is on its way to PHI is not deleted');
    assert.equal(a.notice(), '版本 1 已发布，正在送到 PHI。');
    await until(() => a.state(1) === '版本 1 · PHI 可以打印', 'PHI has it');
    assert.equal(a.notice(), '版本 1 已经到 PHI，可以打印了。');
    phi.slow = 0;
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
    assert.deepEqual(a.pills(), ['版本 1 · PHI 可以打印', '版本 2 · 未发布']);

    // The first one is withdrawn; it cannot be published again.
    a.page.querySelector('[data-label]').click();
    await until(() => a.$('label-version'), 'the label');
    a.$('label-version').value = '1';
    a.fire(a.$('label-version'), 'change');
    await until(() => a.$('label-withdraw'), 'version 1');
    await a.release('withdraw', 1);
    await until(() => a.state(1) === '版本 1 · 已撤回', 'withdrawn');
    assert.equal(a.notice(), '版本 1 已撤回，PHI 不再打印它。');
    assert.equal(a.$('label-publish'), null);
    assert.deepEqual(
      [...a.page.querySelectorAll('.dataset-history li')].map(li => li.textContent.replace(/^.*?· /, '')),
      ['撤回版本 1 · 由你', '发布版本 1 · 由你']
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

    // PHI does not take it: its own words, which the English page leaves alone.
    phi.refuse = 'nodes[0]: 太宽 <i>';
    await until(() => !a.$('label-publish').disabled, 'ready');
    await a.release('publish', 1);
    await until(() => a.state(1) === '版本 1 · 被 PHI 拒绝', 'refused');
    assert.equal(a.notice(), 'PHI 拒绝了版本 1，原因见下面。');
    const words = a.page.querySelector('li[data-version="1"] code');
    assert.equal(words.textContent, 'nodes[0]: 太宽 <i>');
    assert.equal(words.getAttribute('translate'), 'no');
    assert.equal(a.$('label-publish').textContent, '再次发布版本 1');
    phi.refuse = '';
    await a.release('publish', 1);
    await until(() => a.state(1) === '版本 1 · PHI 可以打印', 'taken at last');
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
    if (path.endsWith('/labels')) return answered({phi: false, labels: [item]});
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

test('L2: the page in English has no Chinese left but the data', async () => {
  const a = await opened('maker', undefined, '?lang=en');
  const left = () => {
    const found = [],
      walker = a.w.document.createTreeWalker(a.page, a.w.NodeFilter.SHOW_TEXT);
    for (let t = walker.nextNode(); t; t = walker.nextNode())
      if (/[㐀-鿿，；：、。]/.test(t.nodeValue) && !t.parentElement.closest('[translate="no"]'))
        found.push(t.nodeValue);
    for (const el of a.page.querySelectorAll('*'))
      for (const name of ['aria-label', 'title', 'placeholder', 'alt'])
        if (/[㐀-鿿，；：、。]/.test(el.getAttribute(name) || '')) found.push(name + ' ' + el.getAttribute(name));
    return found;
  };
  try {
    await sleep(60);
    assert.deepEqual(left(), [], 'the list');
    a.give('labels-new', label('英文'));
    await a.drawn();
    await sleep(60);
    assert.deepEqual(left(), [], 'a file');
    a.press('label-save');
    await until(() => a.$('label-publish') && a.$('label-image'), 'saved');
    phi.refuse = '不行';
    await a.release('publish', 1);
    await until(() => a.state(1) === 'Version 1 · Refused by PHI', 'refused');
    await sleep(60);
    assert.deepEqual(left(), [], 'a refusal');
    a.press('label-publish');
    await sleep(60);
    assert.deepEqual(left(), [], 'the question');
    assert.match(a.text(), /Once published, version 1 is sent to PHI/);
  } finally {
    a.close();
  }
});
