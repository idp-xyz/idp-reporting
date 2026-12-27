'use strict';
// What a template that people fill in is made of (ADR 0041, doctemplates/fill.go), without a page: its fields and what they may be, what is
// typed for them and what is wrong with it, the numbers that are worked out, and a table that was copied from a spreadsheet. The designer
// (documents.js, studio.js) and the page where such a template is filled in (fills.js) use the same. The server decides; here it is said
// while somebody still looks at the box. A number is never a float: it is digits, and is counted with whole numbers of any length.
window.reportingFillModel = (() => {
  const BINDING = Object.freeze({integration_id: '~fill', dataset: Object.freeze({id: 'fill', version: '1'})});
  const isFill = b => !!b && b.integration_id === BINDING.integration_id;
  const LIMITS = {
    fields: 128,
    options: 100,
    text: 1000,
    line: 256,
    digits: 28,
    scale: 6,
    rows: 500,
    documents: 100,
    label: 64,
    name: 120,
  };
  const TYPES = {text: '文字', integer: '整数', decimal: '小数', date: '日期', choice: '从选项里选'};
  const SCOPES = {document: '整张单据填一次', row: '明细每行填一个'};
  const REASONS = {
    MISSING: '请填写',
    NOT_A_NUMBER: '请填数字，例如 12.5',
    TOO_MANY_DECIMALS: '小数位数太多',
    NOT_A_DATE: '请填日期，例如 2026-12-27',
    NOT_AN_OPTION: '不在可选的内容里',
    TOO_LONG: '太长了',
    NOT_PRINTABLE: '有印不出来的字符',
    UNKNOWN_FIELD: '模板里没有这个字段',
    NO_ROWS: '明细至少要有一行',
    TOO_MANY_ROWS: '明细的行数太多，最多 ' + LIMITS.rows + ' 行',
  };
  const runes = s => [...s].length;
  const number = f => f.type === 'integer' || f.type === 'decimal';
  const limit = f => f.max_length || (f.multiline ? LIMITS.text : LIMITS.line);
  const label = (s, max) =>
    typeof s === 'string' && s.trim() === s && s !== '' && runes(s) <= max && !/[\x00-\x1f\x7f]/.test(s);

  // ---- the fields ---------------------------------------------------------------------------------------------------------------------------
  const KEYS = [
    'id',
    'label',
    'type',
    'scope',
    'required',
    'max_length',
    'multiline',
    'scale',
    'options',
    'sum',
    'product',
    'sample',
  ];
  // The server's form: its keys in its order, and nothing that is not set.
  function canonical(f) {
    const out = {};
    for (const k of KEYS) {
      const v = f[k];
      if (k === 'id' || k === 'label' || k === 'type' || k === 'scope') out[k] = v;
      else if (Array.isArray(v) ? v.length : v) out[k] = Array.isArray(v) ? [...v] : v;
    }
    return out;
  }
  // What is wrong with one field among all of them, or nothing.
  function wrongField(f, all) {
    if (!f || typeof f !== 'object' || Array.isArray(f) || !Object.keys(f).every(k => KEYS.includes(k)))
      return '字段的内容无效。';
    if (
      typeof f.id !== 'string' ||
      !/^[A-Za-z][A-Za-z0-9_]{0,39}$/.test(f.id) ||
      all.filter(o => o.id === f.id).length > 1
    )
      return '字段的编号重复或无效。';
    if (!label(f.label, LIMITS.label)) return '请写字段的名称：1–' + LIMITS.label + ' 个字，前后不留空白。';
    const name = '“' + f.label + '”';
    if (all.filter(o => o.label === f.label).length > 1) return '有两个字段都叫' + name + '，请改一个名称。';
    if (!Object.hasOwn(TYPES, f.type) || !Object.hasOwn(SCOPES, f.scope)) return name + '：没有这种字段。';
    const whole = v => v === undefined || (Number.isSafeInteger(v) && v >= 0),
      flag = v => v === undefined || typeof v === 'boolean';
    if (!whole(f.max_length) || !whole(f.scale) || ![f.required, f.multiline, f.sum].every(flag))
      return name + '：设置无效。';
    if (f.type !== 'text' && (f.max_length || f.multiline)) return name + '：只有文字可以限制字数或写多行。';
    if (f.max_length > (f.multiline ? LIMITS.text : LIMITS.line))
      return name + '：最多 ' + (f.multiline ? LIMITS.text : LIMITS.line) + ' 个字。';
    if (f.scale && f.type !== 'decimal') return name + '：只有小数有小数位数。';
    if (f.scale > LIMITS.scale) return name + '：最多 ' + LIMITS.scale + ' 位小数。';
    if (f.sum && (!number(f) || f.scope !== 'row')) return name + '：只有明细里的数字可以合计。';
    if ((f.type === 'choice') !== (Array.isArray(f.options) && f.options.length > 0))
      return f.type === 'choice' ? name + '：请写可以选的内容，每行一个。' : name + '：设置无效。';
    if (f.type === 'choice') {
      if (f.options.length > LIMITS.options) return name + '：最多 ' + LIMITS.options + ' 个选项。';
      const bad = f.options.find(o => !label(o, LIMITS.label));
      if (bad !== undefined) return name + '：每个选项 1–' + LIMITS.label + ' 个字，前后不留空白。';
      if (new Set(f.options).size !== f.options.length) return name + '：有重复的选项。';
    }
    if (f.product !== undefined) {
      const of = Array.isArray(f.product) ? f.product.map(id => all.find(o => o.id === id)) : [];
      if (f.type !== 'decimal' || of.length !== 2 || of[0] === of[1] || of.some(o => !o || !number(o) || o.product))
        return name + '：请选两个要相乘的数字字段。';
      if (f.scope === 'document' && of.some(o => o.scope !== 'document'))
        return name + '：整张单据的数字不能由明细里的数字相乘得到。';
      if (f.required || f.sample) return name + '：它是算出来的，不用填。';
    }
    if (f.sample !== undefined && (typeof f.sample !== 'string' || value(f, f.sample).wrong))
      return name + '：示例的内容不符合这个字段的要求（' + value(f, String(f.sample)).wrong + '）。';
    return '';
  }
  function wrongFields(fields) {
    if (!Array.isArray(fields) || !fields.length) return '至少要有一个字段。';
    if (fields.length > LIMITS.fields) return '最多 ' + LIMITS.fields + ' 个字段。';
    for (const f of fields) {
      const wrong = wrongField(f, fields);
      if (wrong) return wrong;
    }
    return '';
  }
  // An id nobody sees and nobody used before in the template.
  function freeID(fields) {
    const used = new Set(fields.map(f => f.id));
    for (let n = 1; ; n++) if (!used.has('f' + n)) return 'f' + n;
  }
  // The fields in the place of a dataset's columns, and their samples in the place of its rows.
  function data(fields) {
    const list = Array.isArray(fields) ? fields.filter(f => f && typeof f === 'object') : [],
      row = {};
    for (const f of list) row[f.id] = f.product ? '' : value(f, f.sample || '').value;
    for (const f of list) if (f.product) row[f.id] = multiply(row[f.product[0]], row[f.product[1]], f.scale || 0);
    const columns = list.map(f => ({
      id: f.id,
      label: f.label,
      type: number(f) || f.type === 'date' ? f.type : 'string',
      scale: f.scale || 0,
      nullable: true,
      scope: f.scope,
      ...(f.sum ? {aggregation: 'sum'} : {}),
    }));
    return {
      result: {
        columns,
        rows: list.length ? [list.map(f => row[f.id] || null)] : [],
        totals: {},
        completeness: 'complete',
      },
      query: {
        integration_id: BINDING.integration_id,
        dataset: {...BINDING.dataset},
        metrics: list.filter(f => f.sum).map(f => ({id: f.id, version: '1'})),
        dimensions: list.filter(f => !f.sum).map(f => f.id),
        timezone: 'UTC',
      },
    };
  }

  // ---- what is typed ------------------------------------------------------------------------------------------------------------------------
  // A text for a field, as it is printed; wrong says why it is not taken. Nothing typed is neither.
  function value(f, text) {
    const no = (code, more) => ({value: '', wrong: REASONS[code] + (more || ''), code});
    let v = String(text === undefined || text === null ? '' : text);
    if (f.multiline) v = v.replace(/\r\n?/g, '\n');
    if (v.trim() === '') return {value: '', wrong: '', code: ''};
    if (number(f)) {
      const scale = f.scale || 0,
        asWhole = code => ({value: '', wrong: '请填整数，例如 12', code});
      if (!/^-?(0|[1-9]\d*)(\.\d+)?$/.test(v)) return scale ? no('NOT_A_NUMBER') : asWhole('NOT_A_NUMBER');
      const [whole, frac = ''] = v.replace('-', '').split('.');
      if (frac.length > scale || (f.type === 'integer' && v.includes('.')))
        return scale ? no('TOO_MANY_DECIMALS', '，最多 ' + scale + ' 位') : asWhole('TOO_MANY_DECIMALS');
      if (whole.length + scale > LIMITS.digits) return no('TOO_LONG');
      return {
        value: scale ? (v.includes('.') ? v : v + '.') + '0'.repeat(scale - frac.length) : v,
        wrong: '',
        code: '',
      };
    }
    if (f.type === 'date') {
      const m = /^(\d{4})-(\d\d)-(\d\d)$/.exec(v),
        d = m && new Date(v + 'T00:00:00Z');
      if (!m || m[1] === '0000' || !Number.isFinite(d.getTime()) || d.toISOString().slice(0, 10) !== v)
        return no('NOT_A_DATE');
      return {value: v, wrong: '', code: ''};
    }
    if (f.type === 'choice') return f.options.includes(v) ? {value: v, wrong: '', code: ''} : no('NOT_AN_OPTION');
    if ((f.multiline ? /[\x00-\x09\x0b-\x1f\x7f]/ : /[\x00-\x1f\x7f]/).test(v)) return no('NOT_PRINTABLE');
    if (runes(v) > limit(f)) return no('TOO_LONG', '：最多 ' + limit(f) + ' 个字，现在是 ' + runes(v) + ' 个');
    return {value: v, wrong: '', code: ''};
  }
  // What somebody writes for a number or a date, or copies from a spreadsheet, in the one form there is: 1,234.50 and １２ are numbers, 2026/7/1
  // and 2026年7月1日 are dates. What could be read in two ways (01/02/2026, 1.234,5) stays as it is, and is refused.
  function tidy(f, text) {
    let v = String(text === undefined || text === null ? '' : text);
    if (f.multiline) return v.replace(/\r\n?/g, '\n');
    if (f.type === 'text') return v.replace(/[\r\n\t]+/g, ' ').trim();
    v = v.trim();
    if (f.type === 'choice') return v;
    v = v.replace(/[０-９．，－／]/g, c => String.fromCharCode(c.charCodeAt(0) - 0xfee0));
    if (f.type === 'date') {
      const m = /^(\d{4})\s*[-/.年]\s*(\d{1,2})\s*[-/.月]\s*(\d{1,2})\s*日?$/.exec(v);
      return m ? m[1] + '-' + m[2].padStart(2, '0') + '-' + m[3].padStart(2, '0') : v;
    }
    let n = v.replace(/^([-−]?)\s*[¥￥$€£]\s*/, '$1').replace(/^−/, '-');
    if (/^-?\d{1,3}(,\d{3})+(\.\d+)?$/.test(n)) n = n.replace(/,/g, '');
    if (!/^-?\d+(\.\d+)?$/.test(n)) return v;
    n = n.replace(/^(-?)0+(?=\d)/, '$1');
    // A spreadsheet writes 3.00 for three; digits that say something are never dropped.
    const scale = f.scale || 0,
      [whole, frac] = n.split('.');
    if (frac !== undefined && frac.length > scale && /^0*$/.test(frac.slice(scale)))
      n = scale ? whole + '.' + frac.slice(0, scale) : whole;
    return n;
  }
  const digits = v => {
    const [whole, frac = ''] = v.replace('-', '').split('.');
    return {n: BigInt(whole + frac) * (v.startsWith('-') ? -1n : 1n), scale: frac.length};
  };
  function written(n, scale) {
    const minus = n < 0n,
      s = (minus ? -n : n).toString().padStart(scale + 1, '0');
    return (minus ? '-' : '') + (scale ? s.slice(0, -scale) + '.' + s.slice(-scale) : s);
  }
  // Two numbers multiplied, rounded half away from zero to the scale, as the server does (doctemplates.product).
  function multiply(a, b, scale) {
    if (!a || !b) return '';
    const x = digits(a),
      y = digits(b);
    let n = x.n * y.n;
    const minus = n < 0n,
      drop = x.scale + y.scale - scale;
    if (minus) n = -n;
    if (drop > 0) n = (n + 10n ** BigInt(drop) / 2n) / 10n ** BigInt(drop);
    else n *= 10n ** BigInt(-drop);
    return written(minus ? -n : n, scale);
  }
  const add = (values, scale) => {
    let n = 0n;
    for (const v of values) {
      if (!v) continue;
      const x = digits(v);
      n += x.n * 10n ** BigInt(scale - x.scale);
    }
    return written(n, scale);
  };
  // The document that was typed so far: what is wrong with it, by place, and the numbers that are worked out. table says whether the template
  // shows rows. complete asks for what is required too.
  function read(fields, doc, table, complete) {
    const problems = [],
      inputs = scope => fields.filter(f => f.scope === scope && !f.product),
      made = scope => fields.filter(f => f.scope === scope && f.product);
    const one = (scope, given, row) => {
      const out = {};
      for (const f of inputs(scope)) {
        const got = value(f, given[f.id]);
        if (got.wrong) problems.push({row, field: f.id, text: got.wrong, code: got.code});
        else if (complete && f.required && !got.value)
          problems.push({row, field: f.id, text: REASONS.MISSING, code: 'MISSING'});
        out[f.id] = got.value;
      }
      return out;
    };
    const head = one('document', doc.values || {}, null),
      work = (scope, values) => {
        for (const f of made(scope)) values[f.id] = multiply(values[f.product[0]], values[f.product[1]], f.scale || 0);
        return values;
      };
    work('document', head);
    const given = table ? doc.rows || [] : [],
      rows = given.map((r, i) => work('row', {...head, ...one('row', r, i)}));
    if (table && complete && !rows.length)
      problems.push({row: null, field: '', text: REASONS.NO_ROWS, code: 'NO_ROWS'});
    if (rows.length > LIMITS.rows)
      problems.push({row: null, field: '', text: REASONS.TOO_MANY_ROWS, code: 'TOO_MANY_ROWS'});
    const sums = {};
    for (const f of fields)
      if (f.sum && table)
        sums[f.id] = add(
          rows.map(r => r[f.id]),
          f.scale || 0
        );
    return {problems, values: head, rows, sums};
  }
  // What is sent of a document: every value in the one form there is, nothing for what was left empty, no row that is empty.
  function clean(fields, doc, table) {
    const pick = (scope, given) => {
      const out = {};
      for (const f of fields)
        if (f.scope === scope && !f.product) {
          const v = tidy(f, given[f.id]);
          if (v.trim() !== '') out[f.id] = v;
        }
      return out;
    };
    const out = {values: pick('document', doc.values || {})};
    if (table) {
      const rows = (doc.rows || []).map(r => pick('row', r)).filter(r => Object.keys(r).length);
      if (rows.length) out.rows = rows;
    }
    return out;
  }

  // What the server's refusal says beyond its code: everything that is wrong with what was typed, or which of several documents it is about.
  function refusal(body) {
    const out = {},
      whole = v => Number.isSafeInteger(v) && v >= 0;
    if (!body || typeof body !== 'object') return out;
    if (whole(body.document)) out.document = body.document;
    const list = body.fill_problems;
    if (
      Array.isArray(list) &&
      list.length &&
      list.length <= 100 &&
      list.every(
        p =>
          !!p &&
          whole(p.document) &&
          (p.row === undefined || whole(p.row)) &&
          (p.field === undefined || (typeof p.field === 'string' && p.field.length <= 40)) &&
          Object.hasOwn(REASONS, p.reason)
      )
    )
      out.fillProblems = list;
    return out;
  }

  // ---- a table that was copied ----------------------------------------------------------------------------------------------------------------
  // The cells of a copied table: tabs between the cells as a spreadsheet copies them, or commas; a cell in quotes may hold either and new lines.
  function cells(text) {
    const s = String(text)
        .replace(/^\ufeff/, '')
        .replace(/\r\n?/g, '\n'),
      sep = s.includes('\t') ? '\t' : ',',
      out = [];
    let row = [],
      cell = '',
      quoted = false,
      fresh = true;
    for (let i = 0; i < s.length; i++) {
      const c = s[i];
      if (quoted) {
        if (c === '"' && s[i + 1] === '"') {
          cell += '"';
          i++;
        } else if (c === '"') quoted = false;
        else cell += c;
      } else if (c === '"' && fresh) {
        quoted = true;
        fresh = false;
      } else if (c === sep || c === '\n') {
        row.push(cell);
        cell = '';
        fresh = true;
        if (c === '\n') {
          out.push(row);
          row = [];
        }
      } else {
        cell += c;
        fresh = false;
      }
    }
    if (cell !== '' || row.length) out.push([...row, cell]);
    return out.filter(r => r.some(v => v.trim() !== ''));
  }
  const plain = s =>
    String(s)
      .toLowerCase()
      .replace(/[\s_.\-/（）()*：:]+/g, '');
  // Which column of a copied table is which field: by the names in its first row when there are any, else by the order. named says which it was.
  function columns(table, fields) {
    const asked = fields.filter(f => !f.product),
      width = Math.max(0, ...table.map(r => r.length)),
      head = (table[0] || []).map(plain),
      found = Array.from({length: width}, (_, i) =>
        asked.find(f => head[i] && (plain(f.label) === head[i] || plain(f.id) === head[i]))
      );
    const known = found.filter(Boolean).length;
    if (known && known >= Math.min(2, asked.length)) {
      const seen = new Set();
      return {
        named: true,
        fields: found.map(f => {
          if (!f || seen.has(f.id)) return '';
          seen.add(f.id);
          return f.id;
        }),
      };
    }
    return {named: false, fields: Array.from({length: width}, (_, i) => (asked[i] ? asked[i].id : ''))};
  }
  // The rows of a copied table as what is typed: map has the field of each column, or nothing for one that is left out.
  const taken = (table, map, fields) =>
    table
      .map(r => {
        const out = {};
        map.forEach((id, i) => {
          const f = id && fields.find(o => o.id === id && !o.product);
          if (!f) return;
          const v = tidy(f, r[i]);
          if (v.trim() !== '') out[id] = v;
        });
        return out;
      })
      .filter(r => Object.keys(r).length);
  // Many documents from one table. Without a detail every row is a document; with one, the rows below each other whose document fields are the
  // same are the detail of one document, and a row that leaves all of them empty goes on with the one above it.
  function batch(table, map, fields, detail) {
    const docs = [];
    let last = '';
    for (const row of taken(table, map, fields)) {
      const doc = {values: {}, rows: []},
        line = {};
      for (const f of fields) if (Object.hasOwn(row, f.id)) (f.scope === 'row' ? line : doc.values)[f.id] = row[f.id];
      const head = JSON.stringify(fields.filter(f => f.scope === 'document').map(f => doc.values[f.id] || '')),
        same = detail && docs.length > 0 && (head === last || !Object.keys(doc.values).length);
      if (!same) {
        docs.push(doc);
        last = head;
      }
      if (detail && Object.keys(line).length) docs.at(-1).rows.push(line);
    }
    return docs;
  }
  // A spreadsheet reads a cell that begins so as a formula; a text of ours is not one.
  const forSheet = v => (/^[=+\-@\t]/.test(v) && !/^-?\d+(\.\d+)?$/.test(v) ? "'" + v : v);
  const tsv = rows =>
    rows
      .map(r => r.map(v => (/["\t\n]/.test(v) ? '"' + v.replace(/"/g, '""') + '"' : forSheet(v))).join('\t'))
      .join('\n');

  // ---- what a new one begins with -------------------------------------------------------------------------------------------------------------
  const text = (id, x, y, width, height, more) => ({
    id,
    type: 'text',
    source: 'literal',
    text: '',
    field: '',
    wrap: false,
    x,
    y,
    width,
    height,
    font_size: 10,
    align: 'left',
    bold: false,
    ...more,
  });
  // A blank template that can be filled in at once: a title, two values, and on a page that is wide enough a table, which adds up what may be.
  function starter(name, preset) {
    const bw = Math.round((preset.width - 2 * preset.left) * 10) / 10,
      wide = bw >= 140;
    const fields = [
      {id: 'f1', label: '客户', type: 'text', scope: 'document', required: true, sample: '示例客户'},
      {id: 'f2', label: '日期', type: 'date', scope: 'document', required: true, sample: '2026-01-31'},
    ];
    const pair = (n, y, words, field, x, w) => [
      text('e' + n, x, y, 18, 6, {text: words}),
      text('e' + (n + 1), x + 18, y, Math.round((w - 18) * 10) / 10, 6, {source: 'field', field}),
    ];
    const half = Math.floor(bw / 2),
      title = text('e1', 0, 0, bw, 12, {text: name || '新单据', font_size: 18, align: 'center', bold: true});
    const elements = wide
      ? [title, ...pair(2, 16, '客户：', 'f1', 0, half), ...pair(4, 16, '日期：', 'f2', half, half)]
      : [title, ...pair(2, 16, '客户：', 'f1', 0, bw), ...pair(4, 24, '日期：', 'f2', 0, bw)];
    const bands = {document_header: {height: wide ? 26 : 34, elements}};
    if (wide) {
      fields.push(
        {id: 'f3', label: '品名', type: 'text', scope: 'row', required: true, sample: '示例品名'},
        {id: 'f4', label: '数量', type: 'integer', scope: 'row', required: true, sample: '2'},
        {id: 'f5', label: '单价', type: 'decimal', scope: 'row', required: true, scale: 2, sample: '15.50'},
        {id: 'f6', label: '金额', type: 'decimal', scope: 'row', scale: 2, sum: true, product: ['f4', 'f5']}
      );
      const each = Math.floor(bw / 6),
        right = w => ({width: w, align: 'right'});
      bands.detail = {
        elements: [
          {
            id: 'e6',
            type: 'table',
            x: 0,
            width: bw,
            font_size: 10,
            columns: [
              {field: 'f3', width: Math.round((bw - each * 3) * 10) / 10},
              {field: 'f4', ...right(each)},
              {field: 'f5', ...right(each)},
              {field: 'f6', ...right(each)},
            ],
          },
        ],
      };
    }
    return {
      schema_version: '2.0',
      kind: 'document',
      binding: {integration_id: BINDING.integration_id, dataset: {...BINDING.dataset}},
      fields,
      ...(preset.id === 'a4' ? {} : {page: {preset: preset.id}}),
      ...(name ? {name} : {}),
      bands,
    };
  }

  return {
    BINDING,
    LIMITS,
    TYPES,
    SCOPES,
    REASONS,
    isFill,
    number,
    limit,
    canonical,
    wrongField,
    wrongFields,
    freeID,
    data,
    value,
    tidy,
    multiply,
    add,
    read,
    refusal,
    clean,
    cells,
    columns,
    taken,
    batch,
    tsv,
    starter,
  };
})();
