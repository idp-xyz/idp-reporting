// L3 (docs/L3_SCOPE.md): what the label canvas computes, without a page: where an element lies, how it is moved, turned and resized, and with
// which values a label is drawn. The expected numbers are written out; a label is in millimetres with one decimal.
import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import {join, resolve} from 'node:path';
import vm from 'node:vm';

const source = await readFile(join(resolve(import.meta.dirname, '..'), 'console/assets/label-editor.js'), 'utf8');
const context = vm.createContext({window: {}, structuredClone});
vm.runInContext(source, context);
const m = context.window.reportingLabelModel;
// Objects of the script's own realm are compared by what they hold.
const plain = v => JSON.parse(JSON.stringify(v));

const label = (elements, more) => ({width: 100, height: 50, dpi: 203, fields: [], elements, ...more});
const box = (x, y, width, height, more) => ({id: 'e1', type: 'barcode', x, y, width, height, ...more});
const at = el => [el.x, el.y, el.width, el.height];

test('L3: a move stays on the label, also of a turned element', () => {
  for (const [name, el, dx, dy, want] of [
    ['a millimetre', box(10, 10, 40, 10), 10, -5, [11, 9.5, 40, 10]],
    ['against the right and the lower edge', box(10, 10, 40, 10), 9999, 9999, [60, 40, 40, 10]],
    ['against the left and the upper edge', box(10, 10, 40, 10), -9999, -9999, [0, 0, 40, 10]],
    // 40 × 10 turned by 90° is seen as 10 × 40: at the left edge its own x is 15 mm to the left of the label.
    ['turned, to the left edge', box(20, 20, 40, 10, {rotation: 90}), -9999, 0, [-15, 20, 40, 10]],
    ['turned, to the upper edge', box(20, 20, 40, 10, {rotation: 270}), 0, -9999, [20, 15, 40, 10]],
    ['turned by half a circle', box(20, 20, 40, 10, {rotation: 180}), -9999, 9999, [0, 40, 40, 10]],
  ]) {
    m.move(label([el]), el, dx, dy);
    assert.deepEqual(at(el), want, name);
  }
});

test('L3: an element is turned about its middle, and is on the label afterwards', () => {
  const el = box(20, 20, 40, 10);
  m.turn(label([el]), el, 90);
  assert.deepEqual([...at(el), el.rotation], [20, 20, 40, 10, 90]);
  assert.deepEqual(plain(m.seen(el)), {left: 700, top: 100, width: 200, height: 800});
  m.turn(label([el]), el, 0);
  assert.deepEqual([...at(el), 'rotation' in el], [20, 20, 40, 10, false]);
  // 80 mm long on a label of 50: turned it has to be shorter.
  const long = box(10, 20, 80, 10);
  m.turn(label([long]), long, 90);
  assert.deepEqual(at(long), [25, 20, 50, 10]);
  assert.equal(m.inside(label([long]), long), true);
  // At the edge it is pushed back.
  const edge = box(0, 0, 40, 10);
  m.turn(label([edge]), edge, 90);
  assert.deepEqual(at(edge), [0, 15, 40, 10]);
});

test('L3: the edge that is pulled moves and the opposite one stays, turned or not', () => {
  for (const [name, el, dir, dx, dy, want] of [
    ['right', box(10, 10, 40, 10), 'e', 50, 0, [10, 10, 45, 10]],
    ['left', box(10, 10, 40, 10), 'w', 50, 0, [15, 10, 35, 10]],
    ['up and to the left', box(10, 10, 40, 10), 'nw', -50, -20, [5, 8, 45, 12]],
    ['not over the edge of the label', box(10, 10, 40, 10), 'se', 9999, 9999, [10, 10, 90, 40]],
    ['not through itself', box(10, 10, 40, 10), 'e', -9999, 0, [10, 10, 0.1, 10]],
    // Seen as 10 × 40 with its left upper corner at (35, 5). Pulling its lower edge by 5 mm makes it 45 long.
    ['turned, down', box(20, 20, 40, 10, {rotation: 90}), 's', 0, 50, [17.5, 22.5, 45, 10]],
    ['turned, to the right', box(20, 20, 40, 10, {rotation: 90}), 'e', 20, 0, [21, 19, 40, 12]],
  ]) {
    const before = m.seen(el);
    m.resize(label([el]), el, dir, dx, dy);
    assert.deepEqual(at(el), want, name);
    const after = m.seen(el);
    if (!dir.includes('w')) assert.equal(after.left, before.left, name + ': the left edge stays');
    else assert.equal(after.left + after.width, before.left + before.width, name + ': the right edge stays');
    if (!dir.includes('n')) assert.equal(after.top, before.top, name + ': the upper edge stays');
    else assert.equal(after.top + after.height, before.top + before.height, name + ': the lower edge stays');
  }
});

// Every element that the canvas makes is one the server takes: a whole number of tenths, on the label, not below its least size. Tried with
// many moves one after the other, because the halves of a turned box are where this goes wrong.
test('L3: whatever is done to an element, it lies on the label in whole tenths', () => {
  let seed = 7;
  const random = n => (seed = (seed * 48271) % 2147483647) % n;
  for (const type of ['text', 'rect', 'line', 'barcode']) {
    const el = {...box(10, 10, 30, 12.3), type};
    if (type === 'text') Object.assign(el, {text: 'a\nb', font_size: 10});
    if (type === 'rect') el.border = 0.3;
    const t = label([el], {width: 60.1, height: 40.3});
    for (let i = 0; i < 3000; i++) {
      const [dx, dy] = [random(301) - 150, random(301) - 150];
      if (i % 3 === 0 && !['rect', 'line'].includes(type)) m.turn(t, el, 90 * random(4));
      else if (i % 3 === 1) m.move(t, el, dx, dy);
      else m.resize(t, el, ['n', 's', 'e', 'w', 'ne', 'nw', 'se', 'sw'][random(8)], dx, dy);
      for (const v of at(el)) assert.equal(v, Number(v.toFixed(1)), type + ' ' + i + ': ' + v);
      assert.ok(m.inside(t, el), type + ' ' + i + ': ' + JSON.stringify(el));
      assert.ok(el.width > 0 && el.height > 0, type + ' ' + i);
      if (type === 'text') assert.ok(el.height >= 7.8, 'two lines of 10 pt: ' + el.height); // 22 pt = 7.76 mm
      if (type === 'rect') assert.ok(Math.min(el.width, el.height) >= 0.6, 'its two borders');
    }
  }
});

const fields = [
  {name: 'sku', label: 'x', type: 'text', required: true, max_length: 5, sample: 'AB'},
  {name: 'ean', label: 'x', type: 'text', required: true, max_length: 13, sample: '400638133393'},
  {name: 'count', label: 'x', type: 'integer', max_length: 4, sample: '12'},
  {name: 'weight', label: 'x', type: 'decimal', max_length: 7, sample: '1.25'},
  {name: 'day', label: 'x', type: 'date', sample: '2027-01-02'},
  {name: 'note', label: 'x', type: 'text', max_length: 3},
];

test('L3: a label is drawn with its samples, its longest values or only what is needed', () => {
  const t = label([{...box(0, 0, 40, 10), symbology: 'ean13', field: 'ean'}], {fields});
  assert.deepEqual(plain(m.samples(t)), {
    sku: 'AB',
    ean: '400638133393',
    count: '12',
    weight: '1.25',
    day: '2027-01-02',
  });
  // The sample's own characters, repeated: a code that takes digits only is not given letters. A code of a fixed length keeps its sample.
  assert.deepEqual(plain(m.longest(t)), {
    sku: 'ABABA',
    ean: '400638133393',
    count: '9999',
    weight: '9999.99',
    day: '2027-01-02',
    note: 'XXX',
  });
  assert.deepEqual(plain(m.needed(t)), {sku: 'AB', ean: '400638133393'});
});

test('L3: a new element comes where there is room, with room for the text below a bar code', () => {
  assert.deepEqual(plain(m.freePlace(label([]), 400, 50)), {left: 40, top: 40});
  // Beside the first one, a millimetre away.
  assert.deepEqual(plain(m.freePlace(label([box(2, 2, 40, 5)]), 400, 50)), {left: 860, top: 40});
  // Below a bar code of the whole width: 17 mm and 3.5 of text and one of air are 21.5, in steps of one.
  const wide = box(2, 2, 96, 15, {human_readable: true});
  assert.deepEqual(plain(m.freePlace(label([wide]), 400, 50)), {left: 40, top: 440});
  // None left: the middle.
  assert.deepEqual(plain(m.freePlace(label([box(0, 0, 100, 50)]), 400, 50)), {left: 600, top: 450});
});

test("L3: codes, conditions, fields in use, and PHI's words", () => {
  const list = {
    output_formats: ['zpl', 'tspl'],
    symbologies: [
      {id: 'code128', kind: 'linear', output_formats: ['zpl', 'tspl']},
      {id: 'codabar', kind: 'linear', output_formats: ['zpl']},
      {id: 'qrcode', kind: 'matrix', output_formats: ['tspl', 'zpl']},
    ],
  };
  assert.deepEqual(plain(m.offers(list, 'barcode').map(s => s.id)), ['code128']);
  assert.deepEqual(plain(m.offers(list, 'matrix').map(s => s.id)), ['qrcode']);
  assert.deepEqual(plain(m.operators(fields[0])), ['eq', 'ne']);
  assert.deepEqual(plain(m.operators(fields[5])), ['eq', 'ne', 'empty', 'not_empty']);
  assert.deepEqual(plain(m.operators({...fields[2], required: true})), ['eq', 'ne', 'gt', 'gte', 'lt', 'lte']);
  const used = label([
    {id: 'e1', type: 'text', field: 'sku'},
    {id: 'e4', type: 'line', when: {field: 'sku', operator: 'eq', value: '1'}},
    {id: 'e7', type: 'text', text: 'sku'},
  ]);
  assert.deepEqual(plain(m.usedBy(used, 'sku')), ['e1', 'e4']);
  assert.equal(m.nextID(used), 'e8');
  assert.equal(m.nextID(label([])), 'e1');
  // Words of a real PHI Control, as scripts/check_labels_phi.py met them.
  const small =
    'zpl: node e2 (barcode): symbol of 143 modules, white space on both sides included, needs at least 35.8 mm at 203 dpi, the node has 15.0 mm';
  assert.equal(m.explain(small), '条码要 35.8 毫米才放得下，它的框只有 15.0 毫米：把框拉大，或把字段的最长字数改小');
  assert.equal(m.named(small), 'e2');
  assert.equal(m.explain('something new about node e12 (text)'), '');
  assert.equal(m.named('something new about node e12 (text)'), 'e12');
  assert.equal(m.named('nothing about an element'), '');
});
