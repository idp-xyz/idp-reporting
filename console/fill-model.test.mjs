// ADR 0041: what a template that people fill in computes without a page: its fields, what is typed, the numbers that are worked out and a table
// copied from a spreadsheet. The server holds what is typed to the same rules (doctemplates/fill_test.go); here they are the page's.
import {test} from 'node:test';
import assert from 'node:assert/strict';
import {readFile} from 'node:fs/promises';
import {join, resolve} from 'node:path';
import vm from 'node:vm';

const source = await readFile(join(resolve(import.meta.dirname, '..'), 'console/assets/fill-model.js'), 'utf8');
const context = vm.createContext({window: {}});
vm.runInContext(source, context);
const m = context.window.reportingFillModel;
// Objects of the script's own realm are compared by what they hold.
const plain = v => JSON.parse(JSON.stringify(v));
const same = (got, want, name) => assert.deepEqual(plain(got), want, name);

const FIELDS = [
  {id: 'customer', label: '客户', type: 'text', scope: 'document', required: true},
  {id: 'day', label: '日期', type: 'date', scope: 'document'},
  {id: 'name', label: '品名', type: 'text', scope: 'row', required: true},
  {id: 'qty', label: '数量', type: 'integer', scope: 'row'},
  {id: 'price', label: '单价', type: 'decimal', scope: 'row', scale: 2},
  {id: 'amount', label: '金额', type: 'decimal', scope: 'row', scale: 2, sum: true, product: ['qty', 'price']},
];
const field = (type, more) => ({id: 'a', label: '甲', type, scope: 'document', ...more});

test('ADR 0041: a value is taken in one form only, and what is wrong is said', () => {
  for (const [f, text, value, code] of [
    [field('integer'), '12', '12', ''],
    [field('integer'), '-3', '-3', ''],
    [field('integer'), '1.0', '', 'TOO_MANY_DECIMALS'],
    [field('integer'), '012', '', 'NOT_A_NUMBER'],
    [field('decimal', {scale: 2}), '3.2', '3.20', ''],
    [field('decimal', {scale: 2}), '3', '3.00', ''],
    [field('decimal', {scale: 2}), '3.255', '', 'TOO_MANY_DECIMALS'],
    [field('decimal', {scale: 2}), '1,234', '', 'NOT_A_NUMBER'],
    [field('decimal', {scale: 2}), '1e3', '', 'NOT_A_NUMBER'],
    [field('decimal', {scale: 2}), '9'.repeat(26), '9'.repeat(26) + '.00', ''],
    [field('decimal', {scale: 2}), '9'.repeat(27), '', 'TOO_LONG'],
    [field('date'), '2028-02-29', '2028-02-29', ''],
    [field('date'), '2026-02-29', '', 'NOT_A_DATE'],
    [field('date'), '2026-2-1', '', 'NOT_A_DATE'],
    [field('date'), '0000-01-01', '', 'NOT_A_DATE'],
    [field('choice', {options: ['自提', '快递']}), '快递', '快递', ''],
    [field('choice', {options: ['自提', '快递']}), '专车', '', 'NOT_AN_OPTION'],
    [field('text'), 'a\nb', '', 'NOT_PRINTABLE'],
    [field('text', {multiline: true}), 'a\r\nb', 'a\nb', ''],
    [field('text', {multiline: true}), 'a\tb', '', 'NOT_PRINTABLE'],
    [field('text', {max_length: 2}), '𠮷野', '𠮷野', ''],
    [field('text', {max_length: 2}), '𠮷野家', '', 'TOO_LONG'],
    [field('text'), '   ', '', ''],
    [field('integer'), undefined, '', ''],
  ]) {
    const got = m.value(f, text);
    assert.deepEqual([got.value, got.code], [value, code], f.type + ' ' + text);
    assert.equal(!!got.wrong, !!code, 'it is said: ' + text);
  }
  // What is asked for in return is a number of the field's own kind.
  assert.equal(m.value(field('integer'), 'abc').wrong, '请填整数，例如 12');
  assert.equal(m.value(field('decimal', {scale: 2}), 'abc').wrong, '请填数字，例如 12.5');
});

test('ADR 0041: what people write or copy is brought into that form, unless it could mean two things', () => {
  const money = field('decimal', {scale: 2});
  for (const [f, text, want] of [
    [money, ' 1,234.50 ', '1234.50'],
    [money, '￥88.00', '88.00'],
    [money, '-$1,000', '-1000'],
    [money, '１２．５', '12.5'],
    [money, '007.5', '7.5'],
    [money, '3.5000', '3.50'],
    [money, '3.2550', '3.2550'], // a digit that says something is not dropped
    [money, '1.234,5', '1.234,5'],
    [money, '12,34', '12,34'],
    [money, '五', '五'],
    [field('integer'), '3.00', '3'],
    [field('integer'), '1,200', '1200'],
    [field('date'), '2026/7/1', '2026-07-01'],
    [field('date'), '2026年7月1日', '2026-07-01'],
    [field('date'), '２０２６.７.１', '2026-07-01'],
    [field('date'), '01/02/2026', '01/02/2026'],
    [field('text'), ' a\tb\n', 'a b'],
    [field('text', {multiline: true}), ' a\r\nb ', ' a\nb '],
    [field('choice', {options: ['甲']}), ' 甲 ', '甲'],
  ])
    assert.equal(m.tidy(f, text), want, JSON.stringify(text));
});

test('ADR 0041: numbers are multiplied and added digit by digit, and rounded half away from zero as the server rounds them', () => {
  for (const [a, b, scale, want] of [
    ['3', '15.50', 2, '46.50'],
    ['0.1', '0.2', 2, '0.02'],
    ['1.005', '1', 2, '1.01'],
    ['-1.005', '1', 2, '-1.01'],
    ['0.333', '0.5', 2, '0.17'],
    ['-0.001', '1', 2, '0.00'],
    ['12', '12', 0, '144'],
    ['2.5', '1', 0, '3'],
    ['-2.5', '1', 0, '-3'],
    ['99999999999999.99', '99999999999999.99', 2, '9999999999999998000000000000.00'],
    ['', '2', 2, ''],
  ])
    assert.equal(m.multiply(a, b, scale), want, a + ' × ' + b);
  assert.equal(m.add(['0.10', '0.20', '', '-1.00'], 2), '-0.70');
  assert.equal(m.add([], 2), '0.00');
});

test('ADR 0041: a document is read with its places, its products and its totals', () => {
  const doc = {
    values: {customer: '甲方', day: '2026-13-01'},
    rows: [{name: '笔', qty: '3', price: '1.50'}, {name: '', qty: 'x', price: '2'}, {name: '尺'}],
  };
  const got = m.read(FIELDS, doc, true, true);
  same(
    got.problems.map(p => [p.row, p.field, p.code]),
    [
      [null, 'day', 'NOT_A_DATE'],
      [1, 'name', 'MISSING'],
      [1, 'qty', 'NOT_A_NUMBER'],
    ]
  );
  same(
    got.rows.map(r => r.amount),
    ['4.50', '', '']
  );
  same(got.sums, {amount: '4.50'});
  assert.equal(m.read(FIELDS, doc, true, false).problems.length, 2, 'what is missing is asked for at the end only');
  same(m.read(FIELDS, {values: {customer: '甲'}, rows: []}, true, true).problems.at(-1).code, 'NO_ROWS');
  same(m.read(FIELDS, {values: {customer: '甲'}}, false, true).problems, []);
  // What is sent: no empty value, no empty row, nothing that is worked out, nothing the template does not have.
  same(
    m.clean(
      FIELDS,
      {
        values: {customer: ' 甲方 ', day: '', gone: 'x'},
        rows: [{name: '笔', price: '￥1,000.5', amount: '9'}, {}, {qty: ' '}],
      },
      true
    ),
    {values: {customer: '甲方'}, rows: [{name: '笔', price: '1000.5'}]}
  );
  same(m.clean(FIELDS, {values: {}, rows: [{}]}, true), {values: {}});
});

test('ADR 0041: a copied table: its cells, which column is which, its rows, and many documents', () => {
  same(m.cells('a\tb\r\n"x\ty"\t"say ""hi""\nthere"\r\n\t\r\n'), [
    ['a', 'b'],
    ['x\ty', 'say "hi"\nthere'],
  ]);
  same(m.cells('\ufeffa,"b,c"\n1,2'), [
    ['a', 'b,c'],
    ['1', '2'],
  ]);
  same(m.cells('5" 管\t2'), [['5" 管', '2']]);
  const lines = FIELDS.filter(f => f.scope === 'row');
  same(
    m.columns(
      [
        ['单 价', '备注', '品名（*）'],
        ['1', '2', '3'],
      ],
      lines
    ),
    {named: true, fields: ['price', '', 'name']}
  );
  same(m.columns([['笔', '3', '1.5', '多']], lines), {named: false, fields: ['name', 'qty', 'price', '']});
  same(m.columns([['品名', '品名', '数量']], lines).fields, ['name', '', 'qty'], 'a name twice is taken once');
  same(
    m.taken(
      [
        ['笔', '1,200', '￥2'],
        ['', '', ''],
        ['尺', '', ''],
      ],
      ['name', 'qty', 'price'],
      lines
    ),
    [{name: '笔', qty: '1200', price: '2'}, {name: '尺'}]
  );
  const table = [
    ['甲', '2026/7/1', '笔', '1'],
    ['甲', '2026/7/1', '尺', '2'],
    ['', '', '本', '3'],
    ['乙', '2026/7/1', '笔', '4'],
    ['甲', '2026/7/1', '笔', '5'],
  ];
  same(m.batch(table, ['customer', 'day', 'name', 'qty'], FIELDS, true), [
    {
      values: {customer: '甲', day: '2026-07-01'},
      rows: [
        {name: '笔', qty: '1'},
        {name: '尺', qty: '2'},
        {name: '本', qty: '3'},
      ],
    },
    {values: {customer: '乙', day: '2026-07-01'}, rows: [{name: '笔', qty: '4'}]},
    {values: {customer: '甲', day: '2026-07-01'}, rows: [{name: '笔', qty: '5'}]},
  ]);
  // Without a detail every row is a document, also one like the row above it.
  same(m.batch([['甲'], ['甲'], ['']], ['customer'], FIELDS, false), [
    {values: {customer: '甲'}, rows: []},
    {values: {customer: '甲'}, rows: []},
  ]);
  // What a spreadsheet would take for a formula is a text there.
  assert.equal(m.tsv([['=1+1', '-3', '+甲', 'a\tb']]), '\'=1+1\t-3\t\'+甲\t"a\tb"');
});

test('ADR 0041: the fields a template may have, and one that has just been made', () => {
  assert.equal(m.wrongFields(FIELDS), '');
  for (const [name, more] of [
    ['no name', {label: ''}],
    ['a space around the name', {label: ' 甲'}],
    ['a name that is taken', {label: '客户'}],
    ['a kind there is not', {type: 'money'}],
    ['a place there is not', {scope: 'page'}],
    ['a key there is not', {colour: 'red'}],
    ['decimals of a text', {scale: 2}],
    ['too many characters', {max_length: 257}],
    ['choices of a text', {options: ['甲']}],
    ['a choice without choices', {type: 'choice'}],
    ['a choice twice', {type: 'choice', options: ['甲', '甲']}],
    ['too many decimals', {type: 'decimal', scale: 7}],
    ['a total of a value of the document', {type: 'integer', sum: true}],
    ['a product of one number', {type: 'decimal', scope: 'row', product: ['qty', 'qty']}],
    ['a product of a product', {type: 'decimal', scope: 'row', product: ['qty', 'amount']}],
    ['a product of the lines in the document', {type: 'decimal', product: ['qty', 'price']}],
    ['a product somebody has to type', {type: 'decimal', scope: 'row', product: ['qty', 'price'], required: true}],
    ['a sample that is none', {type: 'date', sample: '昨天'}],
  ])
    assert.notEqual(
      m.wrongFields([...FIELDS, {id: 'x', label: '新的', type: 'text', scope: 'document', ...more}]),
      '',
      name
    );
  assert.notEqual(m.wrongFields([]), '');
  assert.equal(m.freeID([{id: 'f1'}, {id: 'f3'}]), 'f2');
  for (const [preset, table] of [
    [{id: 'a4', width: 210, left: 10}, true],
    [{id: 'label_100x100', width: 100, left: 4}, false],
  ]) {
    const d = plain(m.starter('送货单', preset));
    assert.equal(m.wrongFields(d.fields), '', preset.id);
    assert.equal(!!d.bands.detail, table, preset.id);
    assert.equal(m.isFill(d.binding), true);
    const wide = preset.width - 2 * preset.left;
    for (const e of [...d.bands.document_header.elements, ...(table ? d.bands.detail.elements : [])])
      assert.ok(e.x >= 0 && e.x + e.width <= wide + 0.05, preset.id + ' ' + e.id);
    if (table)
      assert.ok(
        Math.abs(d.bands.detail.elements[0].columns.reduce((n, c) => n + c.width, 0) - wide) < 0.05,
        'the columns fill the table'
      );
  }
  // The data of the designer: a sample in every place, the product worked out.
  const {result, query} = m.data([{...FIELDS[3], sample: '3'}, {...FIELDS[4], sample: '1.5'}, FIELDS[5]]);
  same(result.rows, [['3', '1.50', '4.50']]);
  same(query.metrics, [{id: 'amount', version: '1'}]);
});

test("ADR 0041: the server's refusal is taken as far as it is one", () => {
  same(m.refusal({error: 'x', document: 2}), {document: 2});
  same(m.refusal({fill_problems: [{document: 0, row: 1, field: 'qty', reason: 'MISSING'}]}).fillProblems.length, 1);
  for (const list of [[], 'x', [{document: 0, reason: 'SOMETHING'}], [{document: -1, reason: 'MISSING'}], [null]])
    same(m.refusal({fill_problems: list}), {}, JSON.stringify(list));
  same(m.refusal(null), {});
});
