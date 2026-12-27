'use strict';
// What a layout or binding refusal says (S03-J): a reason and, where they apply, the band, the element, the snapshot row and the
// column's field id: names and indices, never values. The server adds it as `detail` to a problem answer and to a check's rows.
window.reportingRefusal = (() => {
  const reasons = {
    DOES_NOT_FIT: '放不下：值比所在的框、列或页更宽或更高',
    NOT_COVERED:
      '无法按原样打印：含字体不支持的字符、控制字符或预览横幅文字；条码与二维码的值还须在其字符集内（Code 128 只含 ASCII 32–126）且不能为空',
    INCONSISTENT_GROUP: '同一分组内该字段的取值不一致',
    NOT_SUMMED: '来源没有声明这个指标可以相加，不能做分组合计',
    TOO_MANY_PAGES: '超过 100 页',
    BAND_OVERFLOW: '带放不下：超出页面留给它的高度',
    ISSUE_NUMBER: '显示正式出具的编号，不能不带编号打印',
  };
  const bandLabels = {
    page_header: '页眉带',
    document_header: '单据头带',
    detail: '明细带',
    document_footer: '单据尾带',
    page_footer: '页脚带',
  };
  const valid = v =>
    !!v &&
    typeof v === 'object' &&
    !Array.isArray(v) &&
    Object.keys(v).every(k => ['reason', 'band', 'element', 'row', 'column'].includes(k)) &&
    Object.hasOwn(reasons, v.reason) &&
    (v.band === undefined || Object.hasOwn(bandLabels, v.band)) &&
    (v.element === undefined ||
      (typeof v.element === 'string' &&
        /^(?:n(?:[1-9]|1[0-9]|2[0-4])|e(?:[1-9]|[1-9][0-9]|1[01][0-9]|12[0-8]))$/.test(v.element))) &&
    (v.row === undefined || (Number.isSafeInteger(v.row) && v.row >= 0 && v.row < 1000000)) &&
    (v.column === undefined ||
      (typeof v.column === 'string' &&
        v.column.length >= 1 &&
        v.column.length <= 128 &&
        !/[\x00-\x1f\x7f]/.test(v.column)));
  // labels: the field ids of the current result and their labels, to name a column.
  const text = (v, labels) =>
    [
      reasons[v.reason],
      v.band ? bandLabels[v.band] : '',
      v.element ? '元素 ' + v.element : '',
      v.row !== undefined ? '第 ' + (v.row + 1) + ' 行' : '',
      v.column
        ? '列 ' + (labels && Object.hasOwn(labels, v.column) ? labels[v.column] + '（' + v.column + '）' : v.column)
        : '',
    ]
      .filter(Boolean)
      .join(' · ');
  return {valid, text, reasons, bandLabels};
})();
// The group a schema 2.0 issue names in place of a row (S03-K): the template's group fields, the key values in their order,
// how many rows the group has and the digest of those rows. The key values are the caller's own data, shown as text.
// S12-C (ADR 0018): the template space the console works in: '' (one's own) or 'team' (the tenant's shared space, under /team/...). The
// template centre switches it; the studio, the previews and the official issue follow it. The embed page stays in its own space.
// path(path, space) names a space other than the current one: the issue page (S09-G) lists the published templates of both spaces and
// issues each through the route of its own.
window.reportingTemplateSpace = (() => {
  let space = '';
  return {
    get: () => space,
    set: value => {
      space = value === 'team' ? 'team' : '';
    },
    path: (path, of = space) => (of === 'team' ? '/team' : '') + path,
  };
})();
// Until when a result is served (S25-C, ADR 0026), as the server says it on a job, an issue record and a schedule's run: a UTC time to the
// second, only on one that succeeded and is not expired. It is shown, never judged by this browser's clock: the server refuses what is
// over, and the source product what the person may no longer read. One wording for the task list, the register and the runs.
window.reportingServedUntil = (() => {
  const valid = v =>
    v.result_expires_at === undefined ||
    (typeof v.result_expires_at === 'string' &&
      /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/.test(v.result_expires_at) &&
      Number.isFinite(Date.parse(v.result_expires_at)) &&
      new Date(v.result_expires_at).toISOString().slice(0, 19) + 'Z' === v.result_expires_at &&
      v.state === 'succeeded' &&
      v.expired === undefined);
  // The note under a result's buttons; null when the server said no time. A file is downloaded, a snapshot is looked at.
  const note = (v, file) => {
    if (!v.result_expires_at) return null;
    const n = document.createElement('small');
    n.className = 'served-until';
    const at = new Date(v.result_expires_at).toLocaleString('zh-CN', {hour12: false});
    n.textContent = file ? '可下载至 ' + at : '可查看至 ' + at;
    return n;
  };
  return {valid, note};
})();
// What a cancelled document carries (S24-A, ADR 0025 decision 3): the product's reference and time, and the reason a person gave.
window.reportingCancellation = {
  valid: c =>
    !!c &&
    typeof c === 'object' &&
    Object.keys(c).sort().join() === 'cancelled_at,reason,ref' &&
    typeof c.ref === 'string' &&
    c.ref.length >= 1 &&
    c.ref.length <= 128 &&
    typeof c.cancelled_at === 'string' &&
    /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/.test(c.cancelled_at) &&
    Number.isFinite(Date.parse(c.cancelled_at)) &&
    typeof c.reason === 'string' &&
    c.reason.length >= 1 &&
    c.reason.length <= 400,
};
window.reportingIssueGroup = (() => {
  const valid = g =>
    !!g &&
    typeof g === 'object' &&
    !Array.isArray(g) &&
    Object.keys(g).sort().join() === 'fields,key,row_count,rows_sha256' &&
    Array.isArray(g.fields) &&
    g.fields.length <= 3 &&
    g.fields.every((f, i) => typeof f === 'string' && f.length >= 1 && f.length <= 128 && g.fields.indexOf(f) === i) &&
    Array.isArray(g.key) &&
    g.key.length === g.fields.length &&
    // null is the group of the rows without a value in the field (S26-B).
    g.key.every(v => v === null || (typeof v === 'string' && v.length <= 4096)) &&
    Number.isSafeInteger(g.row_count) &&
    g.row_count >= 1 &&
    g.row_count <= 1000 &&
    typeof g.rows_sha256 === 'string' &&
    /^[a-f0-9]{64}$/.test(g.rows_sha256);
  const clip = v => {
    const c = Array.from(v);
    return c.length > 40 ? c.slice(0, 40).join('') + '…' : v;
  };
  // By its values, as the list it was issued from names it: a field's id says nothing to a person. Without fields the group is the whole snapshot.
  const text = g =>
    (g.fields.length ? g.key.map(v => (v === null ? '没有值' : v === '' ? '空白' : clip(v))).join(' · ') : '全部数据') +
    '（' +
    g.row_count +
    ' 行）';
  return {valid, text};
})();
window.createReportingDocuments = function (ports) {
  const $ = id => document.getElementById(id),
    node = (tag, text) => {
      const e = document.createElement(tag);
      if (text !== undefined) e.textContent = text;
      return e;
    };
  let serverList = [],
    result = null,
    query = null,
    config = null,
    saved = null,
    release = null,
    backgrounds = [],
    past = [],
    future = [],
    scope = '',
    checks = null,
    images = [],
    imageUrls = new Map(),
    imagesAsked = false;
  // A template that people fill in (ADR 0041) has its own fields in the place of a dataset, and no data. While one is open, what the designer asks
  // of a dataset (its columns, what adds up) is made of the fields, anew with every change of them; the data on show elsewhere is kept aside.
  const fill = window.reportingFillModel;
  let filling = false,
    aside = null;
  const filledIn = d => !!fill && fill.isFill(d?.binding);
  const basis = d => (filling && filledIn(d) ? fill.data(d.fields) : {result, query});
  const snapshot = () => (filling ? '' : ports.snapshot());
  function adopt() {
    if (!filling) return;
    ({result, query} = fill.data(config ? config.fields : []));
    fieldOptions();
  }
  // What a text of a band may show, and what a column of the table: of a dataset both show any column; a field that is filled in once in a
  // document can stand in either, one that is filled in in every row only in the table.
  const bandColumns = () => (filling ? result.columns.filter(c => c.scope === 'document') : result.columns);
  const rowColumns = () =>
    filling
      ? [...result.columns.filter(c => c.scope === 'row'), ...result.columns.filter(c => c.scope !== 'row')]
      : result.columns;
  const optionText = c => (filling ? c.label : c.label + '（' + c.id + '）');
  const HISTORY = 200;
  const keys = (v, k) =>
    v && typeof v === 'object' && !Array.isArray(v) && Object.keys(v).sort().join(',') === k.slice().sort().join(',');
  // The template's display name (S06-A): optional, one line of 1 to 80 characters with no space around it, in every schema; the same rule as doctemplates.validName. It is for people and is not part of the layout.
  const nameOk = n =>
    typeof n === 'string' && n.length > 0 && [...n].length <= 80 && !/[\x00-\x1f\x7f]/.test(n) && n.trim() === n;
  const withName = (d, list) => (d && Object.hasOwn(d, 'name') ? [...list, 'name'] : list);
  const NAME_RULE = '模板名称须为 1–80 个字符，单行，前后不留空白。';
  // Schema 2.0 and 2.1 are one family: bands over row groups; 2.1 adds barcodes, QR codes, images and the issue number (ADR 0005).
  const is2 = d => d?.schema_version === '2.0' || d?.schema_version === '2.1';
  const binding = () => ({
    integration_id: query.integration_id,
    dataset: {id: query.dataset.id, version: query.dataset.version},
  });
  function validate(d) {
    if (is2(d)) return validate2(d);
    if (filledIn(d)) throw Error('不用数据源的模板只能是新版模板。');
    if (Array.isArray(d?.elements) && d.elements.length < 1) throw Error('至少保留一个文本框。');
    if (Array.isArray(d?.elements) && d.elements.length > 24) throw Error('最多24个文本框。');
    const expected =
      d?.schema_version === '1.3'
        ? d.background === undefined
          ? ['schema_version', 'kind', 'binding', 'elements', 'print', 'table']
          : ['schema_version', 'kind', 'binding', 'elements', 'print', 'background', 'table']
        : d?.schema_version === '1.2'
          ? ['schema_version', 'kind', 'binding', 'elements', 'print', 'background']
          : d?.schema_version === '1.1'
            ? ['schema_version', 'kind', 'binding', 'elements', 'print']
            : ['schema_version', 'kind', 'binding', 'elements'];
    if (d && Object.hasOwn(d, 'name') && !nameOk(d.name)) throw Error(NAME_RULE);
    if (
      !keys(d, withName(d, expected)) ||
      !['1.0', '1.1', '1.2', '1.3'].includes(d.schema_version) ||
      d.kind !== 'document' ||
      !keys(d.binding, ['integration_id', 'dataset']) ||
      !keys(d.binding.dataset, ['id', 'version']) ||
      d.binding.integration_id !== query.integration_id ||
      d.binding.dataset.id !== query.dataset.id ||
      d.binding.dataset.version !== query.dataset.version ||
      !Array.isArray(d.elements) ||
      d.elements.length < 1 ||
      d.elements.length > 24 ||
      new TextEncoder().encode(JSON.stringify(d)).length > 65536
    )
      throw Error('模板的内容无效，或它用的是另一个数据集。');
    const grid = n => typeof n === 'number' && Number.isFinite(n) && Math.abs(n * 10 - Math.round(n * 10)) < 1e-7,
      units = n => Math.round(n * 10);
    if (
      d.schema_version !== '1.0' &&
      (!keys(d.print, ['mode', 'offset_x', 'offset_y']) ||
        !['full', 'variables'].includes(d.print.mode) ||
        !grid(d.print.offset_x) ||
        !grid(d.print.offset_y) ||
        Math.abs(d.print.offset_x) > 10 ||
        Math.abs(d.print.offset_y) > 10)
    )
      throw Error('套打模式或偏移无效；偏移限正负10毫米、步长0.1毫米。');
    if (
      (d.schema_version === '1.2' || (d.schema_version === '1.3' && d.background !== undefined)) &&
      !validBackground(d.background)
    )
      throw Error('底稿引用无效。');
    if (d.schema_version === '1.3') validateTable(d);
    const ids = new Set();
    for (const [i, e] of d.elements.entries()) {
      if (
        !keys(e, ['id', 'source', 'field', 'text', 'x', 'y', 'width', 'height', 'font_size', 'align']) ||
        typeof e.id !== 'string' ||
        !/^n(?:[1-9]|1[0-9]|2[0-4])$/.test(e.id) ||
        ids.has(e.id) ||
        !Number.isSafeInteger(e.font_size) ||
        !['x', 'y', 'width', 'height'].every(
          k => grid(e[k]) && (d.schema_version !== '1.0' || Number.isSafeInteger(e[k]))
        ) ||
        e.x < 10 ||
        e.y < 25 ||
        e.width < 10 ||
        e.height < 5 ||
        units(e.x) + units(e.width) > 2000 ||
        units(e.y) + units(e.height) > 2700 ||
        e.font_size < 8 ||
        e.font_size > 28 ||
        units(e.height) * 72 < e.font_size * 400 ||
        !['left', 'center', 'right'].includes(e.align)
      )
        throw Error('文本框超出A4安全区、重复或尺寸无效。');
      ids.add(e.id);
      if (e.source === 'literal') {
        if (e.field !== '' || typeof e.text !== 'string' || [...e.text].length > 256 || /[\x00-\x1f]/.test(e.text))
          throw Error('固定文字需要单行，最多256字符。');
      } else if (['row', 'total'].includes(e.source)) {
        if (
          e.text !== '' ||
          typeof e.field !== 'string' ||
          !result.columns.some(c => c.id === e.field) ||
          (e.source === 'total' && !Object.hasOwn(result.totals, e.field))
        )
          throw Error('当前数据里没有这个字段。');
      } else throw Error('不支持的文本来源。');
      if (d.print && (d.print.mode === 'full' || e.source !== 'literal')) {
        const x = units(e.x) + units(d.print.offset_x),
          y = units(e.y) + units(d.print.offset_y);
        if (x < 100 || y < 250 || x + units(e.width) > 2000 || y + units(e.height) > 2700)
          throw Error('偏移后的打印文本框超出安全区。');
      }
      for (const p of d.elements.slice(0, i))
        if (
          units(e.x) < units(p.x) + units(p.width) &&
          units(p.x) < units(e.x) + units(e.width) &&
          units(e.y) < units(p.y) + units(p.height) &&
          units(p.y) < units(e.y) + units(e.height)
        )
          throw Error('文本框不能重叠。');
    }
    if (d.print?.mode === 'variables' && !d.elements.some(e => e.source !== 'literal') && !d.table)
      throw Error('变量层至少需要一个行字段、合计字段或明细表。');
  }
  const labelMinimum = {8: 28.2, 9: 31.4, 10: 34.7, 11: 38, 12: 41.2};
  function validateTable(d) {
    const t = d.table,
      grid = n => typeof n === 'number' && Number.isFinite(n) && Math.abs(n * 10 - Math.round(n * 10)) < 1e-7,
      units = n => Math.round(n * 10);
    if (
      !keys(t, ['x', 'y', 'width', 'height', 'font_size', 'columns']) ||
      !['x', 'y', 'width', 'height'].every(k => grid(t[k])) ||
      t.x < 10 ||
      t.y < 25 ||
      t.width < 8 ||
      t.height < 30 ||
      units(t.x) + units(t.width) > 2000 ||
      units(t.y) + units(t.height) > 2700 ||
      !Number.isSafeInteger(t.font_size) ||
      t.font_size < 8 ||
      t.font_size > 12 ||
      !Array.isArray(t.columns) ||
      t.columns.length < 1 ||
      t.columns.length > 12
    )
      throw Error('明细表区域、字号或列数无效（区域在安全区内、至少30毫米高、8–12点、1–12列）。');
    const x = units(t.x) + units(d.print.offset_x),
      y = units(t.y) + units(d.print.offset_y);
    if (x < 100 || y < 250 || x + units(t.width) > 2000 || y + units(t.height) > 2700)
      throw Error('偏移后的明细表超出安全区。');
    const fields = new Set();
    let total = 0;
    for (const c of t.columns) {
      if (
        !keys(c, ['field', 'width']) ||
        typeof c.field !== 'string' ||
        !result.columns.some(v => v.id === c.field) ||
        fields.has(c.field) ||
        !grid(c.width) ||
        c.width < 8
      )
        throw Error('明细表列必须是当前结果的不同字段，每列至少8毫米。');
      fields.add(c.field);
      total += units(c.width);
    }
    if (total !== units(t.width)) throw Error('明细表各列宽度之和必须等于表宽。');
    if (units(t.columns[0].width) < units(labelMinimum[t.font_size]))
      throw Error('第一列须容纳承前/过次标签：' + t.font_size + ' 点字号至少 ' + labelMinimum[t.font_size] + ' 毫米。');
    for (const e of d.elements)
      if (
        units(t.x) < units(e.x) + units(e.width) &&
        units(e.x) < units(t.x) + units(t.width) &&
        units(t.y) < units(e.y) + units(e.height) &&
        units(e.y) < units(t.y) + units(t.height)
      )
        throw Error('明细表不能与文本框重叠。');
  }

  function canonical(d) {
    if (is2(d)) return canonical2(d);
    const value = {
      schema_version: d.schema_version,
      kind: d.kind,
      binding: {
        integration_id: d.binding.integration_id,
        dataset: {id: d.binding.dataset.id, version: d.binding.dataset.version},
      },
      elements: d.elements.map(e => ({
        id: e.id,
        source: e.source,
        field: e.field,
        text: e.text,
        x: e.x,
        y: e.y,
        width: e.width,
        height: e.height,
        font_size: e.font_size,
        align: e.align,
      })),
    };
    if (d.schema_version !== '1.0')
      value.print = {mode: d.print.mode, offset_x: d.print.offset_x, offset_y: d.print.offset_y};
    if (d.schema_version === '1.2' || (d.schema_version === '1.3' && d.background))
      value.background = {id: d.background.id, sha256: d.background.sha256};
    if (d.schema_version === '1.3')
      value.table = {
        x: d.table.x,
        y: d.table.y,
        width: d.table.width,
        height: d.table.height,
        font_size: d.table.font_size,
        columns: d.table.columns.map(c => ({field: c.field, width: c.width})),
      };
    if (d.name !== undefined) value.name = d.name;
    return value;
  }
  const bandLabels = window.reportingRefusal.bandLabels;
  // ---- schema 2.0 (S03-J): bands over row groups. The same closed form as the server's validator (doctemplates.validateBanded) and the same shared cases. ----
  const bandNames = ['page_header', 'document_header', 'detail', 'document_footer', 'page_footer'];
  const fixedBands = ['page_header', 'document_header', 'document_footer', 'page_footer'];
  const fillNames = ['grey1', 'grey2', 'grey3', 'grey4'];
  const itemKeys = {
    text: ['id', 'type', 'source', 'text', 'field', 'wrap', 'x', 'y', 'width', 'height', 'font_size', 'align', 'bold'],
    line: ['id', 'type', 'x1', 'y1', 'x2', 'y2', 'stroke'],
    rect: ['id', 'type', 'x', 'y', 'width', 'height', 'stroke', 'fill'],
    table: ['id', 'type', 'x', 'width', 'font_size', 'columns'],
    // Schema 2.1. A barcode has font_size only when it prints its value; the key is then required, and otherwise absent.
    barcode: ['id', 'type', 'source', 'text', 'field', 'x', 'y', 'width', 'height', 'symbology', 'human_readable'],
    qrcode: ['id', 'type', 'source', 'text', 'field', 'x', 'y', 'size', 'ecc'],
    image: ['id', 'type', 'x', 'y', 'width', 'height', 'image'],
  };
  const codedTypes = ['barcode', 'qrcode', 'image'],
    eccLevels = ['L', 'M', 'Q', 'H'];
  const hex = (v, n) => typeof v === 'string' && v.length === n && /^[a-f0-9]+$/.test(v);
  // The keys an element must have: those of its type, a barcode's font_size when it prints its value, and the form a text shows an instant in
  // when it names one (S26-C: `datetime`, optional; without it an instant is shown to the second).
  const keysOf = e =>
    e.type === 'barcode' && e.human_readable === true
      ? [...itemKeys.barcode, 'font_size']
      : e.type === 'text' && Object.hasOwn(e, 'datetime')
        ? [...itemKeys.text, 'datetime']
        : itemKeys[e.type];
  const instantForms = {second: '到秒', minute: '到分', date: '只到日期'};
  // A text, a code and an image own a box of their band.
  const boxedType = t => t === 'text' || codedTypes.includes(t),
    extentOf = e => (e.type === 'qrcode' ? [e.size, e.size] : [e.width, e.height]);
  const overlapping = (a, b) => {
    const [aw, ah] = extentOf(a),
      [bw, bh] = extentOf(b);
    return (
      tenths(a.x) < tenths(b.x) + tenths(bw) &&
      tenths(b.x) < tenths(a.x) + tenths(aw) &&
      tenths(a.y) < tenths(b.y) + tenths(bh) &&
      tenths(b.y) < tenths(a.y) + tenths(ah)
    );
  };
  const inRange = (n, lo, hi) => typeof n === 'number' && n >= lo && n <= hi,
    onGrid = n => typeof n === 'number' && Number.isFinite(n) && Math.abs(n * 10 - Math.round(n * 10)) < 1e-7,
    tenths = n => Math.round(n * 10);
  const quarter = (n, lo, hi) => inRange(n, lo, hi) && Math.abs(n * 4 - Math.round(n * 4)) < 1e-9;
  const runes = s => [...s].length;
  // One line takes no control; a wrapped text may hold line breaks. Limits: 256 characters, wrapped 1024, a column label 64.
  const printable = (s, wrap, limit) =>
    typeof s === 'string' && runes(s) <= limit && !(wrap ? /[\x00-\x09\x0b-\x1f\x7f]/ : /[\x00-\x1f\x7f]/).test(s);
  const placeholders = s => {
    const found = s.match(/\{pages\}|\{page\}/g) || [];
    return found.length >= 1 && !/[{}]/.test(s.replace(/\{pages\}|\{page\}/g, ''));
  };
  const minDetail = size => Math.floor(((400 + 146 * size) * 4 * 254 + 7199) / 7200);
  // The page of the template under validation (S06-B): its preset's band width and the safe region's height, from window.reportingPresets (canvas.js), the copy of the platform's table.
  let geo = {bw: 190, bwT: 1900, safeH: 2450};
  const presetById = id => (window.reportingPresets || []).find(x => x.id === id);
  function validPage2(p) {
    if (!p || typeof p !== 'object' || Array.isArray(p)) return false;
    const ks = Object.keys(p);
    if (ks.length < 1 || !ks.every(k => k === 'preset' || k === 'print')) return false;
    if (Object.hasOwn(p, 'preset') && (typeof p.preset !== 'string' || !presetById(p.preset))) return false;
    if (Object.hasOwn(p, 'print')) {
      const q = p.print;
      if (!q || typeof q !== 'object' || Array.isArray(q)) return false;
      const qk = Object.keys(q);
      if (
        !['offset_x', 'offset_y', 'variables_only'].every(k => qk.includes(k)) ||
        !qk.every(k => ['offset_x', 'offset_y', 'variables_only', 'background'].includes(k))
      )
        return false;
      if (
        typeof q.offset_x !== 'number' ||
        typeof q.offset_y !== 'number' ||
        !onGrid(q.offset_x) ||
        !onGrid(q.offset_y) ||
        Math.abs(q.offset_x) > 10 ||
        Math.abs(q.offset_y) > 10 ||
        typeof q.variables_only !== 'boolean'
      )
        return false;
      if (Object.hasOwn(q, 'background') && !validBackground(q.background)) return false;
    }
    return true;
  }
  // Whether the offset leaves everything the profile prints inside the safe region (Go: overprintFits).
  function overprintFits2(d, pre) {
    const q = d.page && d.page.print;
    if (!q) return true;
    const dx = tenths(q.offset_x),
      dy = tenths(q.offset_y);
    if (dx === 0 && dy === 0) return true;
    const h = n => (d.bands[n] ? tenths(d.bands[n].height) : 0),
      ph = h('page_header'),
      dh = h('document_header'),
      df = h('document_footer'),
      pf = h('page_footer'),
      top = tenths(pre.top),
      bottom = tenths(pre.bottom),
      bw = geo.bwT;
    if (d.bands.detail) {
      const t = d.bands.detail.elements[0];
      if (
        tenths(t.x) + dx < 0 ||
        tenths(t.x) + tenths(t.width) + dx > bw ||
        top + ph + dh + dy < top ||
        bottom - pf + dy > bottom
      )
        return false;
    }
    const omitted = e =>
      e.type === 'text' || e.type === 'barcode' || e.type === 'qrcode' ? e.source === 'literal' : true;
    const box = e => {
      if (e.type === 'line')
        return [
          Math.min(tenths(e.x1), tenths(e.x2)),
          Math.min(tenths(e.y1), tenths(e.y2)),
          Math.max(tenths(e.x1), tenths(e.x2)),
          Math.max(tenths(e.y1), tenths(e.y2)),
        ];
      const w = e.type === 'qrcode' ? e.size : e.width,
        hh = e.type === 'qrcode' ? e.size : e.height;
      return [tenths(e.x), tenths(e.y), tenths(e.x) + tenths(w), tenths(e.y) + tenths(hh)];
    };
    for (const [name, low, high] of [
      ['page_header', top, top],
      ['document_header', top + ph, top + ph],
      ['document_footer', top + ph + dh, bottom - pf - df],
      ['page_footer', bottom - pf, bottom - pf],
    ]) {
      if (!d.bands[name]) continue;
      for (const e of d.bands[name].elements) {
        if (q.variables_only && omitted(e)) continue;
        const [x0, y0, x1, y1] = box(e);
        if (x0 + dx < 0 || x1 + dx > bw || low + y0 + dy < top || high + y1 + dy > bottom) return false;
      }
    }
    return true;
  }
  function validate2(d) {
    const fail = m => {
        throw Error(m);
      },
      {result, query} = basis(d),
      own = filledIn(d);
    if (Object.hasOwn(d, 'name') && !nameOk(d.name)) fail(NAME_RULE);
    if (
      !keys(
        d,
        withName(d, [
          'schema_version',
          'kind',
          'binding',
          ...(own ? ['fields'] : []),
          ...(d.page !== undefined ? ['page'] : []),
          ...(d.group !== undefined ? ['group'] : []),
          'bands',
        ])
      ) ||
      d.kind !== 'document' ||
      !keys(d.binding, ['integration_id', 'dataset']) ||
      !keys(d.binding.dataset, ['id', 'version']) ||
      d.binding.integration_id !== query.integration_id ||
      d.binding.dataset.id !== query.dataset.id ||
      d.binding.dataset.version !== query.dataset.version ||
      new TextEncoder().encode(JSON.stringify(d)).length > 65536
    )
      fail('模板的内容无效、用的是另一个数据集，或超过 64 KiB。');
    if (d.page !== undefined && !validPage2(d.page)) fail('页面预设或套印设置无效。');
    const pre = presetById((d.page && d.page.preset) || 'a4');
    if (!pre) fail('页面预设无效。');
    geo = {
      bw: pre.width - 2 * pre.left,
      bwT: tenths(pre.width - 2 * pre.left),
      safeH: tenths(pre.bottom) - tenths(pre.top),
    };
    if (own) {
      const wrong = fill.wrongFields(d.fields) || (d.group !== undefined ? '自己定义字段的模板不能分组。' : '');
      if (wrong) fail(wrong);
    }
    const columns = new Set(result.columns.map(c => c.id)),
      once = new Set(result.columns.filter(c => !own || c.scope === 'document').map(c => c.id)),
      instants = new Set(result.columns.filter(c => c.type === 'datetime').map(c => c.id)),
      metrics = new Set((query.metrics || []).map(m => m.id)),
      dimensions = new Set(query.dimensions || []),
      coded21 = d.schema_version === '2.1';
    if (d.group !== undefined) {
      const f = d.group?.fields;
      if (
        !keys(d.group, ['fields']) ||
        !Array.isArray(f) ||
        f.length < 1 ||
        f.length > 3 ||
        !f.every(v => typeof v === 'string' && v.length >= 1 && v.length <= 128) ||
        new Set(f).size !== f.length
      )
        fail('分组字段需为1–3个不同的维度字段。');
      if (!f.every(v => columns.has(v))) fail('分组字段不在当前结果中。');
      if (!f.every(v => dimensions.has(v))) fail('分组字段必须是维度，不能是指标。');
    }
    const b = d.bands;
    if (!b || typeof b !== 'object' || Array.isArray(b) || !Object.keys(b).every(k => bandNames.includes(k)))
      fail('带只能是页眉、单据头、明细、单据尾、页脚；明细带可以没有（没有明细带的是表单）。');
    let stack = 0,
      total = 0;
    const ids = new Set();
    for (const name of fixedBands) {
      const band = b[name];
      if (band === undefined) continue;
      if (
        !keys(band, ['height', 'elements']) ||
        !onGrid(band.height) ||
        !inRange(band.height, 5, geo.safeH / 10) ||
        !Array.isArray(band.elements) ||
        band.elements.length > 96
      )
        fail(bandLabels[name] + '的高度须为5–' + geo.safeH / 10 + '毫米（0.1毫米步长），至多96个元素。');
      if (name !== 'document_footer') stack += tenths(band.height);
      total += band.elements.length;
      for (const [i, e] of band.elements.entries()) {
        if (
          !e ||
          typeof e !== 'object' ||
          Array.isArray(e) ||
          typeof e.id !== 'string' ||
          !/^e(?:[1-9]|[1-9][0-9]|1[01][0-9]|12[0-8])$/.test(e.id) ||
          ids.has(e.id)
        )
          fail('元素编号须为 e1–e128 且不重复。');
        ids.add(e.id);
        if (!Object.hasOwn(itemKeys, e.type) || e.type === 'table' || (!coded21 && codedTypes.includes(e.type)))
          fail(
            '元素类型只能是 text、line、rect' +
              (coded21 ? '、barcode、qrcode、image' : '；条码、二维码与图片属于模板 2.1') +
              '。'
          );
        if (!keys(e, keysOf(e))) fail(e.id + '：键缺失或多余。');
        if (!validItem2(e, tenths(band.height), coded21))
          fail(
            e.id +
              (codedTypes.includes(e.type) || e.source === 'issue_number'
                ? '：超出带范围、尺寸、字号、来源、值或图片引用无效。'
                : '：超出带范围、尺寸、字号、来源或文字无效。')
          );
        if (boxedType(e.type))
          for (const p of band.elements.slice(0, i))
            if (boxedType(p.type) && overlapping(e, p))
              fail(
                codedTypes.includes(e.type) || codedTypes.includes(p.type)
                  ? '同一带内的文本框、条码、二维码与图片不能重叠。'
                  : '同一带内的文本框不能重叠。'
              );
        if (own && e.source === 'issue_number') fail(e.id + '：不用数据源的模板没有正式编号。');
        if (
          (e.type === 'text' || e.type === 'barcode' || e.type === 'qrcode') &&
          e.source === 'field' &&
          !once.has(e.field)
        )
          fail(own ? e.id + '：这里只能放整张单据填一次的字段。' : e.id + '：字段不在当前结果中。');
        if (e.type === 'text' && e.source === 'group_sum' && (!columns.has(e.field) || !metrics.has(e.field)))
          fail(own ? e.id + '：合计需要一个打开了“合计”的明细字段。' : e.id + '：分组合计需要当前结果中的指标字段。');
        if (e.type === 'text' && e.datetime !== undefined && !instants.has(e.field))
          fail(e.id + '：“时间显示”只能用于日期时间字段。');
      }
    }
    const detail = b.detail;
    if (detail === undefined) {
      // A form (S06-B): no detail band and no table; it needs a band to draw, and the bands' stack is the layout's to refuse (DOES_NOT_FIT).
      if (total > 128 || !fixedBands.some(n => b[n] !== undefined))
        fail('表单（没有明细带的模板）至少要有一个带，元素至多128个。');
    } else {
      if (
        !keys(detail, ['elements']) ||
        !Array.isArray(detail.elements) ||
        detail.elements.length !== 1 ||
        detail.elements[0]?.type !== 'table'
      )
        fail('明细带必须恰有一个明细表，且不含其他元素。');
      const t = detail.elements[0];
      total += 1;
      if (
        total > 128 ||
        !keys(t, itemKeys.table) ||
        typeof t.id !== 'string' ||
        !/^e(?:[1-9]|[1-9][0-9]|1[01][0-9]|12[0-8])$/.test(t.id) ||
        ids.has(t.id) ||
        !validTable2(t)
      )
        fail('明细表或元素总数无效（至多128个元素；表宽、字号8–12点、1–12个不同的列，各列至少8毫米且之和等于表宽）。');
      if (!t.columns.every(c => columns.has(c.field))) fail('明细表列必须是当前结果的字段。');
      if (!t.columns.every(c => c.datetime === undefined || instants.has(c.field)))
        fail('明细表的“时间显示”只能用于日期时间字段。');
      if (stack + minDetail(t.font_size) > geo.safeH) fail('页眉、单据头与页脚的高度加上明细表的最小高度超出安全区。');
    }
    if (!overprintFits2(d, pre)) fail('套印偏移使元素或明细表超出安全区。');
  }
  // The value a barcode or a QR code takes: a literal (one line, 1 to 64 characters; a QR code's at most 256 bytes), a field of the group or the issue number.
  // Whether the symbology can encode it is the layout's to say, as the fonts' coverage is for a text.
  function validCodeValue2(e, maxRunes, maxBytes) {
    if (typeof e.text !== 'string' || typeof e.field !== 'string') return false;
    if (e.source === 'literal')
      return (
        e.field === '' &&
        e.text !== '' &&
        new TextEncoder().encode(e.text).length <= maxBytes &&
        printable(e.text, false, maxRunes)
      );
    if (e.source === 'field') return e.text === '' && e.field.length >= 1 && e.field.length <= 128;
    return e.source === 'issue_number' && e.text === '' && e.field === '';
  }
  const inBand2 = (x, y, w, h, height) =>
    [x, y, w, h].every(onGrid) &&
    inRange(x, 0, geo.bw) &&
    inRange(y, 0, height / 10) &&
    tenths(x) + tenths(w) <= geo.bwT &&
    tenths(y) + tenths(h) <= height;
  const validRef2 = r => keys(r, ['id', 'sha256']) && hex(r.id, 32) && hex(r.sha256, 64);
  function validItem2(e, height, coded) {
    const H = height / 10;
    if (e.type === 'barcode')
      return (
        coded &&
        inBand2(e.x, e.y, e.width, e.height, height) &&
        inRange(e.width, 10, geo.bw) &&
        inRange(e.height, 5, H) &&
        e.symbology === 'code128' &&
        typeof e.human_readable === 'boolean' &&
        (e.human_readable
          ? Number.isSafeInteger(e.font_size) && e.font_size >= 8 && e.font_size <= 28
          : e.font_size === undefined) &&
        validCodeValue2(e, 64, 256)
      );
    if (e.type === 'qrcode')
      return (
        coded &&
        inBand2(e.x, e.y, e.size, e.size, height) &&
        inRange(e.size, 10, geo.bw) &&
        eccLevels.includes(e.ecc) &&
        validCodeValue2(e, 256, 256)
      );
    if (e.type === 'image')
      return (
        coded &&
        inBand2(e.x, e.y, e.width, e.height, height) &&
        inRange(e.width, 5, geo.bw) &&
        inRange(e.height, 5, H) &&
        !!e.image &&
        typeof e.image === 'object' &&
        validRef2(e.image)
      );
    if (e.type === 'line')
      return (
        [e.x1, e.y1, e.x2, e.y2].every(onGrid) &&
        inRange(e.x1, 0, geo.bw) &&
        inRange(e.x2, 0, geo.bw) &&
        inRange(e.y1, 0, H) &&
        inRange(e.y2, 0, H) &&
        (tenths(e.x1) !== tenths(e.x2) || tenths(e.y1) !== tenths(e.y2)) &&
        quarter(e.stroke, 0.25, 2)
      );
    if (e.type === 'rect')
      return (
        [e.x, e.y, e.width, e.height].every(onGrid) &&
        inRange(e.x, 0, geo.bw) &&
        inRange(e.y, 0, H) &&
        inRange(e.width, 0.1, geo.bw) &&
        inRange(e.height, 0.1, H) &&
        tenths(e.x) + tenths(e.width) <= geo.bwT &&
        tenths(e.y) + tenths(e.height) <= height &&
        quarter(e.stroke, 0, 2) &&
        (fillNames.includes(e.fill) || e.fill === 'none') &&
        (e.stroke > 0 || fillNames.includes(e.fill))
      );
    if (
      !['x', 'y', 'width', 'height'].every(k => onGrid(e[k])) ||
      !inRange(e.x, 0, geo.bw) ||
      !inRange(e.y, 0, H) ||
      !inRange(e.width, 10, geo.bw) ||
      !inRange(e.height, 5, H) ||
      tenths(e.x) + tenths(e.width) > geo.bwT ||
      tenths(e.y) + tenths(e.height) > height ||
      !Number.isSafeInteger(e.font_size) ||
      e.font_size < 8 ||
      e.font_size > 28 ||
      tenths(e.height) * 72 < e.font_size * 400 ||
      !['left', 'center', 'right'].includes(e.align) ||
      typeof e.wrap !== 'boolean' ||
      typeof e.bold !== 'boolean' ||
      typeof e.text !== 'string' ||
      typeof e.field !== 'string'
    )
      return false;
    if (Object.hasOwn(e, 'datetime') && (e.source !== 'field' || !Object.hasOwn(instantForms, e.datetime)))
      return false;
    if (e.source === 'literal') return e.field === '' && printable(e.text, e.wrap, e.wrap ? 1024 : 256);
    if (e.source === 'page') return e.field === '' && !e.wrap && placeholders(e.text) && printable(e.text, false, 256);
    if (e.source === 'field' || e.source === 'group_sum')
      return e.text === '' && e.field.length >= 1 && e.field.length <= 128;
    if (e.source === 'issue_number') return coded && e.text === '' && e.field === '' && !e.wrap;
    return false;
  }
  function validTable2(t) {
    if (
      !onGrid(t.x) ||
      !onGrid(t.width) ||
      !inRange(t.x, 0, geo.bw) ||
      !inRange(t.width, 8, geo.bw) ||
      tenths(t.x) + tenths(t.width) > geo.bwT ||
      !Number.isSafeInteger(t.font_size) ||
      t.font_size < 8 ||
      t.font_size > 12 ||
      !Array.isArray(t.columns) ||
      t.columns.length < 1 ||
      t.columns.length > 12
    )
      return false;
    const seen = new Set();
    let sum = 0;
    for (const c of t.columns) {
      if (
        !c ||
        typeof c !== 'object' ||
        Array.isArray(c) ||
        !Object.keys(c).every(k => ['field', 'width', 'align', 'label', 'datetime'].includes(k)) ||
        typeof c.field !== 'string' ||
        typeof c.width !== 'number' ||
        c.field.length < 1 ||
        c.field.length > 128 ||
        seen.has(c.field) ||
        !onGrid(c.width) ||
        !inRange(c.width, 8, geo.bw)
      )
        return false;
      if (c.align !== undefined && !['left', 'center', 'right'].includes(c.align)) return false;
      if (c.label !== undefined && (c.label === '' || !printable(c.label, false, 64))) return false;
      if (c.datetime !== undefined && !Object.hasOwn(instantForms, c.datetime)) return false;
      seen.add(c.field);
      sum += tenths(c.width);
    }
    return sum === tenths(t.width);
  }
  // The canonical form is the server's: the keys of each type in the server's order, an optional key only when set.
  function canonical2(d) {
    const item = e =>
      e.type === 'text'
        ? {
            id: e.id,
            type: e.type,
            source: e.source,
            text: e.text,
            field: e.field,
            wrap: e.wrap,
            x: e.x,
            y: e.y,
            width: e.width,
            height: e.height,
            font_size: e.font_size,
            align: e.align,
            bold: e.bold,
            ...(e.datetime !== undefined ? {datetime: e.datetime} : {}),
          }
        : e.type === 'line'
          ? {id: e.id, type: e.type, x1: e.x1, y1: e.y1, x2: e.x2, y2: e.y2, stroke: e.stroke}
          : e.type === 'rect'
            ? {id: e.id, type: e.type, x: e.x, y: e.y, width: e.width, height: e.height, stroke: e.stroke, fill: e.fill}
            : e.type === 'barcode'
              ? e.human_readable
                ? {
                    id: e.id,
                    type: e.type,
                    source: e.source,
                    text: e.text,
                    field: e.field,
                    x: e.x,
                    y: e.y,
                    width: e.width,
                    height: e.height,
                    symbology: e.symbology,
                    human_readable: true,
                    font_size: e.font_size,
                  }
                : {
                    id: e.id,
                    type: e.type,
                    source: e.source,
                    text: e.text,
                    field: e.field,
                    x: e.x,
                    y: e.y,
                    width: e.width,
                    height: e.height,
                    symbology: e.symbology,
                    human_readable: false,
                  }
              : e.type === 'qrcode'
                ? {
                    id: e.id,
                    type: e.type,
                    source: e.source,
                    text: e.text,
                    field: e.field,
                    x: e.x,
                    y: e.y,
                    size: e.size,
                    ecc: e.ecc,
                  }
                : e.type === 'image'
                  ? {
                      id: e.id,
                      type: e.type,
                      x: e.x,
                      y: e.y,
                      width: e.width,
                      height: e.height,
                      image: {id: e.image.id, sha256: e.image.sha256},
                    }
                  : {
                      id: e.id,
                      type: e.type,
                      x: e.x,
                      width: e.width,
                      font_size: e.font_size,
                      columns: e.columns.map(c => {
                        const o = {field: c.field, width: c.width};
                        if (c.align !== undefined) o.align = c.align;
                        if (c.label !== undefined) o.label = c.label;
                        if (c.datetime !== undefined) o.datetime = c.datetime;
                        return o;
                      }),
                    };
    const bands = {};
    for (const name of bandNames) {
      const band = d.bands[name];
      if (band === undefined) continue;
      bands[name] =
        name === 'detail'
          ? {elements: band.elements.map(item)}
          : {height: band.height, elements: band.elements.map(item)};
    }
    const value = {
      schema_version: d.schema_version,
      kind: d.kind,
      binding: {
        integration_id: d.binding.integration_id,
        dataset: {id: d.binding.dataset.id, version: d.binding.dataset.version},
      },
    };
    if (filledIn(d)) value.fields = d.fields.map(fill.canonical);
    if (d.page !== undefined) {
      value.page = {};
      if (d.page.preset !== undefined) value.page.preset = d.page.preset;
      if (d.page.print !== undefined) {
        const q = d.page.print;
        value.page.print = {offset_x: q.offset_x, offset_y: q.offset_y};
        if (q.background !== undefined)
          value.page.print.background = {id: q.background.id, sha256: q.background.sha256};
        value.page.print.variables_only = q.variables_only;
      }
    }
    if (d.group !== undefined) value.group = {fields: [...d.group.fields]};
    if (d.name !== undefined) value.name = d.name;
    value.bands = bands;
    return value;
  }

  const sameBinding = d =>
    d?.binding?.integration_id === query?.integration_id &&
    d.binding.dataset.id === query.dataset.id &&
    d.binding.dataset.version === query.dataset.version;
  const validBackground = b =>
    keys(b, ['id', 'sha256']) &&
    typeof b.id === 'string' &&
    /^[a-f0-9]{32}$/.test(b.id) &&
    typeof b.sha256 === 'string' &&
    /^[a-f0-9]{64}$/.test(b.sha256);
  const validID = id => typeof id === 'string' && /^[a-f0-9]{32}$/.test(id);
  function resetRelease() {
    release = null;
    touch();
  }
  function serverEntry(v, id, version) {
    if (
      !v ||
      !validID(v.id) ||
      !Number.isSafeInteger(v.version) ||
      v.version < 1 ||
      v.version > 20 ||
      (id && v.id !== id) ||
      (version && v.version !== version)
    )
      throw Error('无法验证模板版本。');
    validate(v.config);
    return v;
  }
  function savedID() {
    if (!saved || !sameBinding(saved.config)) throw Error('请先保存或打开当前数据集的模板。');
    return saved.id;
  }
  function cleanSaved() {
    const id = savedID();
    if (JSON.stringify(canonical(config)) !== JSON.stringify(canonical(saved.config)))
      throw Error('请先保存当前修改，再发布或按已保存的版本预览。');
    return id;
  }
  function showRelease(v) {
    if (
      !keys(v, ['revision', 'published_version', 'history']) ||
      !Number.isSafeInteger(v.revision) ||
      v.revision < 0 ||
      v.revision > 64 ||
      !Number.isSafeInteger(v.published_version) ||
      v.published_version < 0 ||
      v.published_version > 20 ||
      !Array.isArray(v.history) ||
      v.history.length !== v.revision
    )
      throw Error('无法验证模板发布状态。');
    let published = 0;
    for (const [i, e] of v.history.entries()) {
      if (
        !keys(e, ['revision', 'action', 'version', 'at']) ||
        e.revision !== i + 1 ||
        !['publish', 'withdraw'].includes(e.action) ||
        !Number.isSafeInteger(e.version) ||
        (e.action === 'publish' ? e.version < 1 || e.version > 20 : e.version !== 0) ||
        typeof e.at !== 'string' ||
        !Number.isFinite(Date.parse(e.at))
      )
        throw Error('无法验证发布历史。');
      published = e.action === 'publish' ? e.version : 0;
    }
    if (published !== v.published_version) throw Error('模板的发布状态与发布记录不一致。');
    release = v;
    touch();
  }
  // The metrics whose source declares that they may be added (S26-C, ADR 0028 decision 3): the only ones a group sum adds.
  const summedIds = () =>
    result && query ? result.columns.filter(c => window.reportingPresent.summed(c, query)).map(c => c.id) : [];
  // What the server refuses when a template is saved (transport/httpapi/documents.go acceptDocument), said here first. A template that was
  // stored before the rule still opens, to be corrected; its preview and its issue are refused with the same reason.
  function acceptable(d) {
    if (!is2(d)) return;
    const may = summedIds();
    for (const name of fixedBands)
      for (const e of d.bands[name] ? d.bands[name].elements : [])
        if (e.type === 'text' && e.source === 'group_sum' && !may.includes(e.field))
          throw Error(e.id + '：' + window.reportingRefusal.reasons.NOT_SUMMED + '。请移除它，或改选可以相加的指标。');
  }
  // A template that people fill in takes its pictures along when it is saved to another space, where they have other ids and the same content.
  const unplaced = d => {
    const out = canonical(d);
    if (!filledIn(d)) return out;
    if (out.page?.print?.background) out.page.print.background.id = '';
    for (const n of fixedBands) for (const e of out.bands[n]?.elements || []) if (e.image) e.image.id = '';
    return out;
  };
  function saveServer(fresh, then) {
    action(() => {
      validate(config);
      acceptable(config);
      const prior = !fresh && saved && sameBinding(saved.config) ? saved : null,
        document = canonical(config);
      resetRelease();
      ports.exchange(
        window.reportingTemplateSpace.path('/document-templates'),
        {method: 'POST', body: {id: prior?.id || '', expected_version: prior?.version || 0, config: document}},
        v => {
          serverEntry(v, prior?.id, (prior?.version || 0) + 1);
          if (JSON.stringify(unplaced(v.config)) !== JSON.stringify(unplaced(document)))
            throw Error('服务器保存内容不一致。');
          saved = v;
          // The pictures of a shared one are the team's from now on: the template names them as the server does.
          if (filling && JSON.stringify(canonical(v.config)) !== JSON.stringify(document)) {
            config = canonical(v.config);
            render();
          }
          resetRelease();
          if (then) setTimeout(then, 0);
          $('doc-server-status').textContent = '已保存模板 ' + v.id + ' · 版本 ' + v.version;
        },
        '模板保存'
      );
    });
  }
  $('doc-server-save').addEventListener('click', () => saveServer(false));
  $('doc-server-new').addEventListener('click', () => saveServer(true));
  function listServer(then) {
    action(() =>
      ports.exchange(
        window.reportingTemplateSpace.path('/document-templates'),
        undefined,
        values => {
          if (
            !Array.isArray(values) ||
            values.length > 64 ||
            !values.every(v => validID(v.id) && Number.isSafeInteger(v.version) && v.version >= 1 && v.version <= 20)
          )
            throw Error('无法验证模板列表。');
          $('doc-server-listing').replaceChildren();
          for (const v of values) {
            const o = node('option', v.id + ' · 最新版本 ' + v.version);
            o.value = v.id;
            o.dataset.version = String(v.version);
            $('doc-server-listing').append(o);
          }
          $('doc-server-version').value = String(values[0]?.version || 1);
          $('doc-server-status').textContent = '您有 ' + values.length + ' 个模板。';
          serverList = values;
          if (then) setTimeout(() => then(values), 0);
        },
        '模板列表'
      )
    );
  }
  $('doc-server-list').addEventListener('click', () => listServer());
  $('doc-server-listing').addEventListener('change', () => {
    $('doc-server-version').value = $('doc-server-listing').selectedOptions[0]?.dataset.version || '1';
  });
  // The console's button and the embed page (S03-N) open a server version the same way: through this one function and its checks.
  function openServer(id, version, then) {
    action(() => {
      if (!validID(id) || !Number.isSafeInteger(version) || version < 1 || version > 20)
        throw Error('请选择有效模板版本。');
      resetRelease();
      ports.exchange(
        window.reportingTemplateSpace.path('/document-templates/') + id + '?version=' + version,
        undefined,
        v => {
          turn(v?.config?.binding);
          serverEntry(v, id, version);
          replaceTemplate(v.config);
          saved = v;
          resetRelease();
          $('doc-server-status').textContent = '正在编辑模板 ' + id + ' · 版本 ' + version;
          if (then) setTimeout(then, 0);
        },
        '模板打开'
      );
    });
  }
  $('doc-server-open').addEventListener('click', () =>
    openServer($('doc-server-listing').value, Number($('doc-server-version').value))
  );
  function readRelease(then) {
    action(() => {
      const id = savedID();
      resetRelease();
      ports.exchange(
        window.reportingTemplateSpace.path('/document-templates/') + id + '/release',
        undefined,
        v => {
          showRelease(v);
          if (then) setTimeout(then, 0);
        },
        '模板发布状态'
      );
    });
  }
  // pick: a version picked in 历史, published as it is (the editor's own content then does not matter; an older one is a rollback); without
  // it the editor's version, which must be saved as it is. conflict: told when the server refused because the release state had changed
  // since it was read (S09-F: the studio's 发布前确认 reads it again and offers 重试).
  function changeRelease(name, pick, conflict) {
    action(() => {
      const picked = name === 'publish' && !!pick,
        id = name === 'publish' && !picked ? cleanSaved() : savedID();
      if (!release) throw Error('尚未读取到发布状态，请重试。');
      if (name === 'withdraw' && !release.published_version) throw Error('当前没有发布版本。');
      const expected = release.revision,
        version = name === 'publish' ? pick || saved.version : 0;
      resetRelease();
      ports.exchange(
        window.reportingTemplateSpace.path('/document-templates/') + id + '/release',
        {method: 'POST', body: {action: name, version, expected_revision: expected}},
        v => {
          if (v.revision !== expected + 1 || v.published_version !== version)
            throw Error('服务器返回了意外的发布状态，请打开“历史”核对。');
          showRelease(v);
        },
        '模板发布变更',
        name === 'publish' ? conflict : undefined
      );
    });
  }
  $('doc-release-withdraw').addEventListener('click', () => changeRelease('withdraw'));
  // The number is the source product's (1..32 of A-Za-z0-9._-, starting with a letter or digit): a string, present only on a succeeded record.
  const validNumber = n => typeof n === 'string' && /^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$/.test(n);
  function issuance() {
    previews();
    if (!ports.issuance()) throw Error('这里没有启用正式出具。');
  }
  // The dialog's issue (the embed page; the console has the 出具 page, S09-G) takes the published version only: the editor must hold the
  // saved version the release state names, unchanged. The state is read here when this session has not read it yet (S09-F: there is no
  // 打开已发布模板 ritual; a version is opened as it is through 高级 · 打开指定版本, or by the address the embed was given).
  $('doc-issue').addEventListener('click', () =>
    action(() => {
      issuance();
      const id = cleanSaved();
      if (!release) {
        readRelease(() => $('doc-issue').click());
        return;
      }
      if (release.published_version !== saved.version)
        throw Error(
          '正式出具只接受当前发布版本' +
            (release.published_version ? '（v' + release.published_version + '）' : '（尚未发布）') +
            '：编辑器打开的是 v' +
            saved.version +
            '。'
        );
      const row = Number($('doc-row').value);
      if (!snapshot() || !Number.isSafeInteger(row) || row < 1 || row > 1000)
        throw Error('请先查询数据，再填写有效的行号。');
      // A 2.0 template is issued for the row group that holds the row (S03-K): the server finds the group by the row and freezes it.
      // A form without group fields is issued by row, as a 1.x template is: one document per row.
      const byRow = is2(config) && !config.bands.detail && !config.group,
        banded = is2(config) && !byRow;
      const said = banded ? '正在出具第 ' + row + ' 行所在的那一组…' : '正在出具第 ' + row + ' 行…',
        body = {template_id: id, version: saved.version, snapshot_id: snapshot(), row_index: row - 1};
      $('doc-issue-status').textContent = said;
      // The register says how it ended, whatever that was: the line above it is not left at what was begun.
      Promise.resolve(ports.issue(body, banded)).then(() => {
        if ($('doc-issue-status').textContent === said) $('doc-issues-refresh').click();
      });
    })
  );
  const issueStates = {queued: '排队中', running: '执行中', succeeded: '已出具', failed: '失败', cancelled: '已取消'};
  // A failed record shows its code, and for these two what it means; other codes stand as they are.
  const issueFailures = {
    AUTH_SCOPE_DENIED: '业务系统拒绝出具',
    ISSUE_UNRECONCILED: '未能通知业务系统作废预留，请联系管理员',
  };
  function showIssues(values) {
    try {
      checkIssues(values);
    } catch (e) {
      $('doc-issues-body').replaceChildren();
      $('doc-issues-wrap').hidden = true;
      $('doc-issue-status').textContent = e.message;
      return;
    }
    issueRows($('doc-issues-body'), values, v => action(() => ports.issued(v.artifact_id, v.number, v.sha256)));
    $('doc-issues-wrap').hidden = !values.length;
    $('doc-issue-status').textContent = values.length
      ? '您共有 ' + values.length + ' 条出具记录（最新在前，最多显示 50 条）。'
      : '您还没有出具记录。';
  }
  // The rows of the register, for the studio's dialog and the issue page alike (S09-G): the values must have passed checkIssues.
  // more(v) → what else may be done with a record: nodes of the page that shows them (S24-C), or nothing.
  function issueRows(body, values, onDownload, {more, name = () => ''} = {}) {
    body.replaceChildren();
    for (const v of values) {
      const state = v.cancellation ? '已作废' : issueStates[v.state] + (v.error_code ? ' · ' + issueReason(v) : '');
      const row = node('tr');
      // Number, state, issue time, template, row or group, pages, then the action; what an auditor compares is behind 核对信息.
      for (const text of [
        v.state === 'succeeded' ? 'No. ' + v.number : '—',
        state,
        v.issued_at ? new Date(v.issued_at).toLocaleString('zh-CN', {hour12: false}) : '—',
        (name(v) || '模板 ' + v.template_id.slice(0, 8)) + ' · v' + v.template_version,
        v.group ? window.reportingIssueGroup.text(v.group) : '第 ' + (v.row_index + 1) + ' 行',
        v.pages ? v.pages + ' 页' : '—',
      ])
        row.append(node('td', text));
      if (v.cancellation) {
        const why = node('small', v.cancellation.cancelled_at + ' · ');
        const reason = node('span', v.cancellation.reason);
        reason.setAttribute('translate', 'no');
        why.className = 'issue-void';
        why.append(reason);
        row.cells[1].append(why);
      }
      const actions = node('td');
      // A cancelled document is no longer handed out, whether its file is kept or not.
      if (v.cancellation) actions.append(node('span', '不再提供下载'));
      else if (v.state === 'succeeded' && v.expired) {
        const l = node('span', '已过期并清除');
        l.className = 'badge neutral expired';
        actions.append(l);
      } else if (v.state === 'succeeded') {
        const b = node('button', '下载');
        b.type = 'button';
        b.className = 'button secondary';
        b.addEventListener('click', () => onDownload(v));
        actions.append(b);
        const until = window.reportingServedUntil.note(v, true);
        if (until) actions.append(until);
      }
      if (more) actions.append(...more(v));
      const facts = node('details'),
        dl = node('dl');
      facts.className = 'issue-facts';
      for (const [k, text] of [
        ['记录 ID', v.issue_id],
        ['模板 ID', v.template_id],
        ['数据 ID', v.snapshot_id],
        ['PDF 摘要', v.sha256],
        ['来源确认', v.confirmation_ref ? v.confirmation_ref + ' · ' + v.confirmed_at : ''],
        ['出具时间（UTC）', v.issued_at],
      ])
        if (text) dl.append(node('dt', k), node('dd', text));
      facts.append(node('summary', '核对信息'), dl);
      actions.append(facts);
      row.append(actions);
      body.append(row);
    }
  }
  const issueReason = v =>
    v.error_code + (Object.hasOwn(issueFailures, v.error_code) ? '（' + issueFailures[v.error_code] + '）' : '');
  const hex64 = v => typeof v === 'string' && /^[a-f0-9]{64}$/.test(v),
    reference = v => typeof v === 'string' && v.length >= 1 && v.length <= 128;
  // A UTC time to the second as the server writes it (YYYY-MM-DDTHH:MM:SSZ) that is a real instant; the fixed width makes string order time order.
  const utc = v =>
    typeof v === 'string' &&
    /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/.test(v) &&
    Number.isFinite(Date.parse(v)) &&
    new Date(v).toISOString().slice(0, 19) + 'Z' === v;
  const confirmedFields = [
    'number',
    'artifact_id',
    'snapshot_sha256',
    'sha256',
    'pages',
    'stamp',
    'issued_at',
    'reservation_ref',
    'confirmation_ref',
    'confirmed_at',
  ];
  function checkIssues(values) {
    if (!Array.isArray(values) || values.length > 100) throw Error('无法验证出具记录列表。');
    for (const v of values) {
      if (
        !v ||
        typeof v !== 'object' ||
        !validID(v.issue_id) ||
        !Object.hasOwn(issueStates, v.state) ||
        !validID(v.template_id) ||
        !Number.isSafeInteger(v.template_version) ||
        v.template_version < 1 ||
        !hex64(v.template_sha256) ||
        !validID(v.snapshot_id) ||
        !(v.group === undefined
          ? Number.isSafeInteger(v.row_index) && v.row_index >= 0
          : v.row_index === undefined && window.reportingIssueGroup.valid(v.group)) ||
        (v.error_code !== undefined &&
          (v.state !== 'failed' || typeof v.error_code !== 'string' || !/^[A-Z][A-Z0-9_]{0,63}$/.test(v.error_code))) ||
        (v.expired !== undefined && (v.expired !== true || v.state !== 'succeeded')) ||
        (v.batch !== undefined && !validID(v.batch)) ||
        (v.integration_id !== undefined && (typeof v.integration_id !== 'string' || !v.integration_id)) ||
        (v.cancellation !== undefined &&
          (v.state !== 'succeeded' || !window.reportingCancellation.valid(v.cancellation))) ||
        !window.reportingServedUntil.valid(v)
      )
        throw Error('无法验证出具记录。');
      // Until the source product has confirmed there is no number, no file and no confirmation.
      if (v.state !== 'succeeded') {
        if (confirmedFields.some(k => v[k] !== undefined)) throw Error('未完成的出具不应带有编号、产物或确认信息。');
        continue;
      }
      if (
        !validNumber(v.number) ||
        !validID(v.artifact_id) ||
        !hex64(v.sha256) ||
        !hex64(v.snapshot_sha256) ||
        !Number.isSafeInteger(v.pages) ||
        v.pages < 1 ||
        v.pages > 100 ||
        !utc(v.issued_at) ||
        !reference(v.reservation_ref) ||
        !reference(v.confirmation_ref) ||
        !utc(v.confirmed_at)
      )
        throw Error('无法验证出具记录。');
      if (v.confirmed_at < v.issued_at) throw Error('出具记录的确认时间早于出具时间。');
      if (v.stamp !== 'ISSUED No. ' + v.number + ' - ' + v.issued_at + ' - ' + v.issue_id)
        throw Error('出具记录与其印章不一致。');
    }
  }
  $('doc-issues-refresh').addEventListener('click', () =>
    action(() => ports.exchange('/issues?limit=50', undefined, showIssues, '出具记录'))
  );
  function previews() {
    if (!ports.previews()) throw Error('这里没有启用 PDF，不能预览。');
  }
  function previewSaved(version) {
    previews();
    const id = version ? savedID() : cleanSaved(),
      row = Number($('doc-row').value);
    if (filling) {
      if (!version || version === saved.version) previewFill(saved.config);
      else fetchVersion(version, v => action(() => previewFill(v.config)));
      return;
    }
    if (!snapshot() || !Number.isSafeInteger(row) || row < 1 || row > 1000)
      throw Error('请先查询数据，再填写有效的行号。');
    ports.download(
      {version: version || saved.version, snapshot_id: snapshot(), row_index: row - 1},
      window.reportingTemplateSpace.path('/document-templates/') + id + '/previews',
      refusalFor()
    );
  }
  // A template that people fill in is shown with its fields' samples.
  function previewFill(d) {
    ports.download(
      {config: JSON.parse(JSON.stringify(d)), space: window.reportingTemplateSpace.get() === 'team' ? 'team' : 'own'},
      undefined,
      refusalFor()
    );
  }
  $('doc-saved-pdf').addEventListener('click', () => action(() => previewSaved()));
  function action(fn) {
    try {
      if (!ports.active() || !result) throw Error('请先查询数据并等待操作结束。');
      fn();
    } catch (e) {
      $('doc-status').textContent = e.message;
    }
  }
  // Every applied change passes here. An edit is one undo step (an unchanged result is none, a refused one never gets here); opening or resetting a template replaces it and clears the history.
  function install(d, label) {
    validate(d);
    const next = canonical(d);
    if (label === undefined) {
      past = [];
      future = [];
      conversion = [];
      canvas.reset();
    } else if (config && JSON.stringify(next) !== JSON.stringify(config)) {
      past.push({config, label});
      if (past.length > HISTORY) past.shift();
      future = [];
    }
    config = next;
    adopt();
    showChecks(null);
    render();
    $('doc-status').textContent = '模板已更新。';
  }
  const apply = (d, label) => install(d, label || '修改'),
    replaceTemplate = d => install(d);
  function stepBack(from, to, verb) {
    const step = from.pop();
    try {
      validate(step.config);
    } catch (e) {
      past = [];
      future = [];
      render();
      throw Error('历史记录与当前查询不符，已清空。');
    }
    to.push({config, label: step.label});
    config = step.config;
    adopt();
    showChecks(null);
    render();
    $('doc-status').textContent = verb + '：' + step.label + '。';
  }
  function undo() {
    if (!past.length) throw Error('没有可撤销的修改。');
    stepBack(past, future, '已撤销');
  }
  function redo() {
    if (!future.length) throw Error('没有可重做的修改。');
    stepBack(future, past, '已重做');
  }
  $('doc-undo').addEventListener('click', () => action(undo));
  $('doc-redo').addEventListener('click', () => action(redo));
  // What the canvas calls: the same validation and canonical form as the inputs, answered instead of thrown.
  function edit(d, label) {
    try {
      if (!ports.active() || !result) throw Error('请先查询数据并等待操作结束。');
      apply(d, label);
      return {ok: true};
    } catch (e) {
      return {ok: false, message: e.message};
    }
  }
  function test(d) {
    try {
      validate(d);
      return '';
    } catch (e) {
      return e.message;
    }
  }
  function syncPrint() {
    $('doc-background-status').textContent = config?.background
      ? '当前底稿 ' + config.background.id
      : '当前模板无底稿。';
    $('doc-background-status').title = config?.background ? 'SHA256 ' + config.background.sha256 : '';
    const p = config?.print || {mode: 'full', offset_x: 0, offset_y: 0};
    $('doc-print-mode').value = p.mode;
    $('doc-offset-x').value = String(p.offset_x);
    $('doc-offset-y').value = String(p.offset_y);
    $('doc-print-status').textContent = is2(config)
      ? '模板 ' + config.schema_version + ' · 分带版面（无套打层与底稿，预览仍含PREVIEW标记）'
      : '模板 ' +
        (config?.schema_version || '—') +
        ' · ' +
        (p.mode === 'variables' ? '变量层对位预览（仍含PREVIEW标记）' : '完整文本预览') +
        ' · 偏移 ' +
        p.offset_x +
        ' / ' +
        p.offset_y +
        ' mm';
  }
  // The studio shell (studio.js) is optional: without it the designer is the same functions with no studio around them. It is told after every change (update) and after every draw of the canvas (drawn).
  let studio = null;
  const touch = () => {
    if (studio) studio.update();
  };
  const titleText = () => config?.name || (saved ? '模板 ' + saved.id.slice(0, 8) : '未命名模板');
  const canvas = window.createReportingCanvas({
    title: titleText,
    drawn: () => {
      if (studio) studio.drawn();
    },
    clipboard: op => ({copy: clipCopy, cut: clipCut, paste: clipPaste})[op](),
    image: ref => imageUrl(ref),
    columns: () => (result ? result.columns : []),
    metrics: () => new Set((query?.metrics || []).map(m => m.id)),
    minDetail,
    edit,
    test,
    columnMinimum: (font, i, band) => (band ? 8 : i === 0 ? Math.max(8, labelMinimum[font] || 0) : 8),
    canUndo: () => past.length > 0,
    canRedo: () => future.length > 0,
    selected: () => {
      renderProps();
      painterTarget();
      touch();
    },
  });
  // The place a refused preview names (the template cannot change while a preview is being made: edits wait for the operation to end).
  const refusalFor = () => refused;
  function refused(detail) {
    if (!window.reportingRefusal.valid(detail) || !config) return;
    $('doc-status').textContent = '预览指出的位置：' + window.reportingRefusal.text(detail, labelsOf()) + '。';
    canvas.mark(detail);
    lastRefusal = detail;
    touch();
  }
  function render() {
    lastRefusal = null;
    renderCore();
    touch();
  }
  let lastRefusal = null;
  function renderCore() {
    syncPrint();
    canvas.mark(null);
    const target = $('doc-elements'),
      two = is2(config);
    target.replaceChildren();
    for (const id of [
      'doc-panel-elements',
      'doc-panel-table',
      'doc-panel-background',
      'doc-panel-print',
      'st-elements-one',
    ])
      $(id).hidden = two;
    for (const id of ['doc2-panel', 'st-insert-two', 'st-props-two', 'st-table-two']) $(id).hidden = !two;
    renderConvert();
    if (!config) {
      canvas.show(null);
      renderBanded();
      return;
    }
    // Panels follow the template: 1.x inputs, or the 2.0 groups, bands and elements.
    if (is2(config)) {
      $('doc-table-status').textContent = tableOf2(config)
        ? config.schema_version +
          ' 分带模板：明细表 ' +
          tableOf2(config).columns.length +
          ' 列，按分组生成每份文档，超过一页自动续页并承前过次。'
        : config.schema_version +
          ' 表单（没有明细带）：只画页眉、单据头、单据尾与页脚，一页，没有明细表；“添加明细表”可加回明细带。';
      canvas.show(config);
      renderBanded();
      return;
    }
    for (const e of config.elements) {
      const item = node('div');
      item.className = 'designer-row';
      item.append(node('span', e.id + ' · ' + e.source + ' · ' + (e.source === 'literal' ? e.text : e.field)));
      for (const k of ['x', 'y', 'width', 'height', 'font_size']) {
        const label = node('label', k),
          input = node('input');
        input.type = 'number';
        input.step = k === 'font_size' ? '1' : '0.1';
        input.value = e[k];
        input.setAttribute('aria-label', e.id + ' ' + k);
        input.addEventListener('change', () =>
          action(() => {
            const d = JSON.parse(JSON.stringify(config));
            d.elements.find(v => v.id === e.id)[k] = Number(input.value);
            if (k !== 'font_size' && !Number.isInteger(Number(input.value)) && d.schema_version === '1.0') {
              d.schema_version = '1.1';
              d.print = {mode: 'full', offset_x: 0, offset_y: 0};
            }
            apply(d, '修改 ' + e.id + ' ' + k);
          })
        );
        label.append(input);
        item.append(label);
      }
      const remove = node('button', '移除');
      remove.type = 'button';
      remove.addEventListener('click', () =>
        action(() => apply({...config, elements: config.elements.filter(v => v.id !== e.id)}, '移除 ' + e.id))
      );
      item.append(remove);
      target.append(item);
    }
    if (config.table) {
      const t = config.table,
        item = node('div');
      item.className = 'designer-row';
      item.append(node('span', '明细表 · ' + t.columns.map(c => c.field + ' ' + c.width + 'mm').join('、')));
      for (const k of ['x', 'y', 'width', 'height', 'font_size']) {
        const label = node('label', k),
          input = node('input');
        input.type = 'number';
        input.step = k === 'font_size' ? '1' : '0.1';
        input.value = t[k];
        input.setAttribute('aria-label', 'table ' + k);
        input.addEventListener('change', () =>
          action(() => {
            const d = JSON.parse(JSON.stringify(config));
            d.table[k] = Number(input.value);
            apply(d, '修改明细表 ' + k);
          })
        );
        label.append(input);
        item.append(label);
      }
      const remove = node('button', '移除明细表');
      remove.type = 'button';
      remove.addEventListener('click', () => action(() => removeTable()));
      item.append(remove);
      target.append(item);
    }
    $('doc-table-status').textContent = config.table
      ? '明细表：' + config.table.columns.length + ' 列，列出全部行，超过一页自动续页并承前过次。'
      : '无明细表。';
    canvas.show(config);
    renderBanded();
  }
  // A template with a table is 1.3 whatever else changes (print settings, background); without one the given version applies.
  const schemaFor = (c, otherwise) => (c.table ? '1.3' : otherwise);
  const noSum = () =>
      filling
        ? '还没有打开了“合计”的明细字段：先在“数据”里打开它。'
        : '当前数据没有来源声明可以相加的指标，不能添加分组合计。',
    noField = '还没有整张单据填一次的字段：先在“数据”里添加。';
  const only1x = () => {
    if (is2(config))
      throw Error(
        '新版模板请在画布与“新版模板”面板编辑（或用模板元数据JSON）；文本框、明细表、套打与底稿设置只适用于旧版模板。'
      );
  };
  // ---- schema 2.0 panels (S03-L): groups, bands, the element to add, the selected element's properties, the table's columns. Every
  // change builds a configuration and goes through apply (validate + canonical + one undo step); a refusal says why and the inputs go back. ----
  const clone = v => JSON.parse(JSON.stringify(v));
  const bandOrder = ['page_header', 'document_header', 'document_footer', 'page_footer'],
    bandDefaults = {page_header: 15, document_header: 30, document_footer: 20, page_footer: 12};
  const sourceLabels = {
      literal: '固定文字',
      field: '字段',
      group_sum: '分组合计',
      page: '页码文字',
      issue_number: '出具编号',
    },
    codeSources = {literal: '固定文字', field: '字段', issue_number: '出具编号'},
    alignLabels = {left: '左对齐', center: '居中', right: '右对齐'},
    fillLabels = {none: '无填充', grey1: '浅灰 1', grey2: '浅灰 2', grey3: '灰 3', grey4: '深灰 4'};
  const sources = labels =>
    Object.entries(labels)
      .filter(([k]) => !filling || k !== 'issue_number')
      .map(([k, t]) => [k, filling && k === 'group_sum' ? '合计' : t]);
  const propLabels = {
    x: 'x（毫米）',
    y: 'y（毫米）',
    width: '宽（毫米）',
    height: '高（毫米）',
    size: '边长（毫米）',
    font_size: '字号（点）',
    x1: 'x1（毫米）',
    y1: 'y1（毫米）',
    x2: 'x2（毫米）',
    y2: 'y2（毫米）',
    stroke: '线宽 stroke（点）',
  };
  const named = text => {
    const e = node('span', text);
    e.className = 'cv2-name';
    return e;
  };
  const ctl = (tag, id, fn) => {
    const e = node(tag);
    if (id) e.id = id;
    if (fn) fn(e);
    return e;
  };
  const wrapped = (text, control, className) => {
    const l = node('label', text);
    if (className) l.className = className;
    l.append(control);
    return l;
  };
  const numberInput = (id, value, step, commit) =>
    ctl('input', id, i => {
      i.type = 'number';
      i.step = step;
      i.value = String(value);
      i.addEventListener('change', () => commit(Number(i.value)));
    });
  const selectInput = (id, options, value, commit) =>
    ctl('select', id, s => {
      for (const [v, t] of options) {
        const o = node('option', t);
        o.value = v;
        s.append(o);
      }
      s.value = value;
      s.addEventListener('change', () => commit(s.value));
    });
  const checkInput = (id, value, commit) =>
    ctl('input', id, i => {
      i.type = 'checkbox';
      i.checked = !!value;
      i.addEventListener('change', () => commit(i.checked));
    });
  const buttonOf = (id, text, fn) =>
    ctl('button', id, b => {
      b.textContent = text;
      b.type = 'button';
      b.className = 'button secondary small';
      b.addEventListener('click', fn);
    });
  const only2 = () => {
    if (!is2(config)) throw Error('只有新版模板有区段与组件面板。');
  };
  const elementOf = (d, id) => {
    for (const n of bandNames) {
      const b = d.bands[n];
      if (!b) continue;
      const e = b.elements.find(v => v.id === id);
      if (e) return {band: n, e};
    }
    return null;
  };
  const tableOf2 = d => (d.bands.detail ? d.bands.detail.elements[0] : null);
  // An edit of the open 2.0 template: fn changes a copy; a refusal (from apply, or fn's own) is shown and the panels go back to the template.
  // A 2.0 template that gets an element only 2.1 has (a barcode, a QR code, an image, the issue number) becomes a 2.1 template: the same template in the form
  // that has it, kept by the next version it is saved as.
  const uses21 = d =>
    Object.values(d.bands || {}).some(b =>
      (b.elements || []).some(e => codedTypes.includes(e.type) || (e.type === 'text' && e.source === 'issue_number'))
    );
  const upgrade = d => {
    if (d.schema_version === '2.0' && uses21(d)) d.schema_version = '2.1';
    return d;
  };
  const edit2 = (label, fn) =>
    action(() => {
      try {
        only2();
        const d = clone(config);
        fn(d);
        upgrade(d);
        apply(d, label);
      } catch (e) {
        renderBanded();
        throw e;
      }
    });
  const freeId = d => {
    const used = new Set();
    for (const n of bandNames) for (const e of d.bands[n]?.elements || []) used.add(e.id);
    for (let k = 1; k <= 64; k++) if (!used.has('e' + k)) return 'e' + k;
    throw Error('最多64个元素。');
  };
  // The detail band a form lacks: a table of the first columns of the result (at most six, across the whole band at 10 pt), under the bands above it. The bands' stack must leave it the least room.
  const addDetail = d => {
    if (d.bands.detail) throw Error('已有明细带。');
    const columns = filling ? result.columns.filter(c => c.scope === 'row') : result.columns,
      n = Math.min(6, columns.length);
    if (!n) throw Error(filling ? '请先添加一个“明细每行填一个”的字段。' : '当前结果没有字段可作为明细表的列。');
    const stack = ['page_header', 'document_header', 'page_footer'].reduce(
      (s, k) => s + (d.bands[k] ? tenths(d.bands[k].height) : 0),
      0
    );
    if (stack + minDetail(10) > geo.safeH)
      throw Error('页眉、单据头与页脚的高度没有给明细表留下至少 ' + minDetail(10) / 10 + ' 毫米：请先调低这些带。');
    const bw = geo.bwT,
      each = Math.floor(bw / n);
    d.bands.detail = {
      elements: [
        {
          id: freeId(d),
          type: 'table',
          x: 0,
          width: bw / 10,
          font_size: 10,
          columns: columns
            .slice(0, n)
            .map((c, k) => ({field: c.id, width: (k === n - 1 ? bw - each * (n - 1) : each) / 10})),
        },
      ],
    };
  };
  // A panel is rebuilt after every applied change. When the rebuilt panel has the same shape as the one on the page (the same controls, with the same
  // options), the controls already there are updated in place, so that the focus stays where the user's Tab or Enter left it and a click is not lost to a
  // control that was replaced between the press and the release; otherwise (another element selected, another list) the panel is replaced. `key` says
  // what the panel is about: the controls' handlers hold on to it.
  // The text a control was written with (S17-A: the English console shows a translation of it; the comparison is of what was written).
  const written = n => (window.reportingLanguage ? window.reportingLanguage.source(n) : n.textContent);
  const shape = n =>
    n.nodeType === 3
      ? '#'
      : n.tagName +
        '#' +
        n.id +
        (n.type ? '/' + n.type : '') +
        (n.tagName === 'SELECT' ? '[' + [...n.options].map(o => o.value + '=' + written(o)).join('|') + ']' : '') +
        '(' +
        [...n.childNodes].map(shape).join(',') +
        ')';
  function patch(old, next) {
    if (old.nodeType === 3) {
      old.nodeValue = next.nodeValue;
      return;
    }
    if (old.tagName === 'INPUT') {
      old.value = next.value;
      old.checked = next.checked;
      old.placeholder = next.placeholder;
    } else if (old.tagName === 'SELECT') old.value = next.value;
    old.childNodes.forEach((c, i) => patch(c, next.childNodes[i]));
  }
  function reconcile(container, nodes, key = '') {
    const probe = node('div');
    probe.append(...nodes);
    if (
      container.getAttribute('data-for') === key &&
      [...container.childNodes].map(shape).join(',') === [...probe.childNodes].map(shape).join(',')
    )
      container.childNodes.forEach((c, i) => patch(c, probe.childNodes[i]));
    else {
      container.replaceChildren(...probe.childNodes);
      container.setAttribute('data-for', key);
    }
  }
  // The options of a select that lists something: replaced only when the list changed; the value stays when it is still there.
  function listOptions(select, pairs) {
    if (
      [...select.options].map(o => o.value + '=' + written(o)).join('|') === pairs.map(p => p[0] + '=' + p[1]).join('|')
    )
      return;
    const prev = select.value;
    select.replaceChildren(
      ...pairs.map(([v, t]) => {
        const o = node('option', t);
        o.value = v;
        return o;
      })
    );
    if (pairs.some(p => p[0] === prev)) select.value = prev;
  }
  function renderBanded() {
    if (!config || !result || !query || !is2(config)) {
      for (const id of ['doc2-group', 'doc2-bands', 'doc2-table']) $(id).replaceChildren();
      renderProps();
      return;
    }
    const lab = labelsOf(),
      dims = (query.dimensions || []).filter(id => result.columns.some(c => c.id === id)),
      fields = config.group?.fields || [];
    // Group: up to three dimension fields, in order, or none.
    reconcile(
      $('doc2-group'),
      [0, 1, 2].map(n =>
        wrapped(
          '分组字段 ' + (n + 1),
          selectInput(
            'doc2-group-' + n,
            [['', '（无）'], ...dims.map(id => [id, (lab[id] || id) + '（' + id + '）'])],
            fields[n] || '',
            () => setGroup()
          )
        )
      )
    );
    $('doc2-group').hidden = filling;
    $('doc2-group-status').textContent = filling
      ? '填一次就是一份单据，不用分组。'
      : fields.length
        ? '分组：' + fields.join('、') + '。每个不同取值一份文档；预览、检查与出具按所给行号所在的分组。'
        : '不分组：全部数据一份单据。字段文本须在全部行取值相同，否则请选择分组字段。';
    // Bands: add or remove each optional band, set its height.
    const rows = bandOrder.map(name => {
      const band = config.bands[name],
        row = node('div');
      row.className = 'cv2-row';
      if (band)
        row.append(
          named(bandLabels[name] + '（' + band.elements.length + ' 个元素）'),
          wrapped(
            '高度（毫米）',
            numberInput('doc2-band-height-' + name, band.height, '0.1', v =>
              edit2('修改' + bandLabels[name] + '高度', d => {
                d.bands[name].height = v;
              })
            )
          ),
          buttonOf('doc2-band-remove-' + name, '移除' + bandLabels[name], () =>
            edit2('移除' + bandLabels[name], d => {
              delete d.bands[name];
            })
          )
        );
      else
        row.append(
          named(bandLabels[name] + '：未设置'),
          buttonOf('doc2-band-add-' + name, '添加' + bandLabels[name], () =>
            edit2('添加' + bandLabels[name], d => {
              d.bands[name] = {height: bandDefaults[name], elements: []};
            })
          )
        );
      return row;
    });
    const detail = node('div');
    detail.className = 'cv2-row';
    if (tableOf2(config))
      detail.append(
        named(
          bandLabels.detail +
            '：只放一个明细表；高度随页面伸展（至少 ' +
            minDetail(tableOf2(config).font_size) / 10 +
            ' 毫米：表头、承前行、一行明细与过次或合计行）。'
        ),
        buttonOf('doc2-detail-remove', '移除明细表（变成表单）', () =>
          edit2('移除明细表', d => {
            delete d.bands.detail;
          })
        )
      );
    else
      detail.append(
        named('没有明细带：这是一份表单，只画页眉、单据头、单据尾与页脚，一页，没有明细行、承前与合计。'),
        buttonOf('doc2-detail-add', '添加明细表', () => edit2('添加明细表', d => addDetail(d)))
      );
    reconcile($('doc2-bands'), [...rows, detail]);
    // The band a new element goes to.
    listOptions(
      $('doc2-add-band'),
      bandOrder.filter(n => config.bands[n]).map(n => [n, bandLabels[n]])
    );
    renderTable2();
    renderProps();
  }
  function setGroup() {
    edit2('分组字段', d => {
      const f = [0, 1, 2].map(n => $('doc2-group-' + n).value).filter(Boolean);
      if (f.length) d.group = {fields: f};
      else delete d.group;
    });
  }
  // A free place for a text box of this size in the band: down the left column, then the right; the first that overlaps no other text box.
  function freeSpot(band, w, h, what = '文本框') {
    const H = tenths(band.height),
      texts = band.elements
        .filter(e => boxedType(e.type))
        .map(e => {
          const [ew, eh] = extentOf(e);
          return [tenths(e.x), tenths(e.y), tenths(ew), tenths(eh)];
        });
    for (const x of [0, 100])
      for (let y = 0; y * 10 + h * 10 <= H; y++) {
        const a = [x * 10, y * 10, w * 10, h * 10];
        if (!texts.some(t => a[0] < t[0] + t[2] && t[0] < a[0] + a[2] && a[1] < t[1] + t[3] && t[1] < a[1] + a[3]))
          return {x, y};
      }
    throw Error('带内没有放得下新' + what + '的空位：请先调高该带，或移动其他元素。');
  }
  // The band a studio insert goes to when no point is given: the band of the selected element, else the band last used, else the one the insert options name.
  let lastBand = '';
  const fixedNames = () => bandOrder.filter(n => config && config.bands && config.bands[n]);
  function currentBand() {
    const sel = canvas.selection(),
      hit = sel.length ? elementOf(config, sel[0]) : null;
    if (hit && hit.band !== 'detail') return hit.band;
    if (lastBand && config.bands[lastBand]) return lastBand;
    const picked = $('doc2-add-band').value;
    return config.bands[picked] ? picked : fixedNames()[0] || '';
  }
  // The fixed band at a page point (millimetres), if any; and the point in that band's own frame.
  function bandAtPoint(at) {
    const g = canvas.ops.geo(config),
      y = Math.round(at.y * 10);
    return fixedNames().find(n => y >= g[n].top && y < g[n].top + g[n].h) || '';
  }
  function relToBand(name, at) {
    const top = canvas.ops.geo(config)[name].top / 10;
    return {x: Math.max(0, Math.round((at.x - 10) * 10) / 10), y: Math.max(0, Math.round((at.y - top) * 10) / 10)};
  }
  // The free place nearest a wanted one (a drop point, a copy's old place): every whole-millimetre position in the band where a box of this size overlaps no other
  // text, code or image, the wanted place itself first when it is free.
  function nearestSpot(band, w, h, want, what = '文本框') {
    const H = tenths(band.height),
      boxes = band.elements
        .filter(e => boxedType(e.type))
        .map(e => {
          const [ew, eh] = extentOf(e);
          return [tenths(e.x), tenths(e.y), tenths(ew), tenths(eh)];
        });
    const maxX = Math.floor(1900 - w * 10) / 10,
      maxY = Math.floor(H - h * 10) / 10;
    if (maxX < 0 || maxY < 0) throw Error('带内没有放得下新' + what + '的空位：请先调高该带，或移动其他元素。');
    const free = (x, y) => {
      const a = [tenths(x), tenths(y), tenths(w), tenths(h)];
      return !boxes.some(t => a[0] < t[0] + t[2] && t[0] < a[0] + a[2] && a[1] < t[1] + t[3] && t[1] < a[1] + a[3]);
    };
    const cx = Math.min(maxX, Math.max(0, want.x)),
      cy = Math.min(maxY, Math.max(0, want.y));
    if (free(cx, cy)) return {x: cx, y: cy};
    let best = null;
    for (let y = 0; y <= maxY; y++)
      for (let x = 0; x <= maxX; x++) {
        if (!free(x, y)) continue;
        const d = (x - cx) ** 2 + (y - cy) ** 2;
        if (!best || d < best.d) best = {x, y, d};
      }
    if (!best) throw Error('带内没有放得下新' + what + '的空位：请先调高该带，或移动其他元素。');
    return {x: best.x, y: best.y};
  }
  const sourceOf = {literal: 'literal', field: 'field', sum: 'group_sum', page: 'page'};
  function add2(kind, opts) {
    const o = opts || {};
    action(() => {
      only2();
      const name = (o.at ? bandAtPoint(o.at) : '') || (o.studio || o.at ? currentBand() : $('doc2-add-band').value),
        d = clone(config),
        band = d.bands[name],
        rel = o.at ? relToBand(name, o.at) : null,
        spot = (w, h, what) => (rel ? nearestSpot(band, w, h, rel, what) : freeSpot(band, w, h, what));
      if (!band) throw Error('请先添加并选择一个带。');
      const id = freeId(d),
        H = tenths(band.height),
        metricIds = summedIds();
      if (kind === 'sum' && !metricIds.length) throw Error(noSum());
      if (kind === 'number' && filling) throw Error('不用数据源的模板没有正式编号。');
      if (kind === 'field' && filling && !bandColumns().some(c => c.id === (o.field || $('doc2-field').value)))
        throw Error(o.field ? '这个字段是明细每行填一个的，只能放在明细表里。' : noField);
      let e;
      if (kind === 'line')
        e = rel
          ? {
              id,
              type: 'line',
              x1: Math.min(130, rel.x),
              y1: Math.min(H / 10, rel.y),
              x2: Math.min(130, rel.x) + 60,
              y2: Math.min(H / 10, rel.y),
              stroke: 0.5,
            }
          : {id, type: 'line', x1: 0, y1: H / 10, x2: 190, y2: H / 10, stroke: 0.5};
      else if (kind === 'rect') {
        const rh = Math.min(10, H / 10);
        e = {
          id,
          type: 'rect',
          x: rel ? Math.min(130, rel.x) : 0,
          y: rel ? Math.min(H / 10 - rh, rel.y) : 0,
          width: 60,
          height: rh,
          stroke: 0.5,
          fill: 'none',
        };
      } else if (kind === 'barcode' || kind === 'qrcode') {
        const source = o.source || $('doc2-code-source').value,
          typed = o.text !== undefined ? o.text : $('doc2-text').value,
          chosen = o.field || $('doc2-field').value,
          w = kind === 'qrcode' ? 24 : 80,
          h = kind === 'qrcode' ? 24 : 18,
          at = spot(w, h, '元素');
        const base = {
          id,
          type: kind,
          source,
          text: source === 'literal' ? typed || (kind === 'barcode' ? 'INV-0001' : 'https://example.invalid/') : '',
          field: source === 'field' ? chosen : '',
          x: at.x,
          y: at.y,
        };
        e =
          kind === 'qrcode'
            ? {...base, size: w, ecc: 'M'}
            : {...base, width: w, height: h, symbology: 'code128', human_readable: false};
      } else if (kind === 'image') {
        const pick = images.find(v => v.id === $('doc2-image-listing').value);
        if (!pick) throw Error('请先上传或读取私有图片，并在列表中选择一张。');
        const w = 40,
          h = Math.min(H / 10, Math.max(5, Math.round(((w * pick.height) / pick.width) * 10) / 10)),
          at = spot(w, h, '元素');
        e = {id, type: 'image', x: at.x, y: at.y, width: w, height: h, image: {id: pick.id, sha256: pick.sha256}};
      } else if (kind === 'number') {
        const size = H >= 60 ? 10 : 8,
          h = size === 10 ? 6 : 5,
          at = spot(60, h, '元素');
        e = {
          id,
          type: 'text',
          source: 'issue_number',
          text: '',
          field: '',
          wrap: false,
          x: at.x,
          y: at.y,
          width: 60,
          height: h,
          font_size: size,
          align: 'left',
          bold: false,
        };
      } else {
        const size = H >= 60 ? 10 : 8,
          h = size === 10 ? 6 : 5,
          w = kind === 'page' ? 60 : 80,
          at = spot(w, h),
          typed = o.text !== undefined ? o.text : $('doc2-text').value,
          chosen = o.field || $('doc2-field').value,
          field = kind === 'sum' && !metricIds.includes(chosen) ? metricIds[0] || chosen : chosen;
        e = {
          id,
          type: 'text',
          source: sourceOf[kind],
          text:
            kind === 'literal'
              ? typed || '固定文字'
              : kind === 'page'
                ? /\{pages?\}/.test(typed)
                  ? typed
                  : 'Page {page} of {pages}'
                : '',
          field: kind === 'field' || kind === 'sum' ? field : '',
          wrap: false,
          x: at.x,
          y: at.y,
          width: w,
          height: h,
          font_size: size,
          align: 'left',
          bold: false,
        };
      }
      band.elements.push(e);
      upgrade(d);
      apply(d, '添加 ' + id);
      lastBand = name;
      canvas.select([id]);
    });
  }
  for (const kind of ['literal', 'field', 'sum', 'page', 'line', 'rect', 'barcode', 'qrcode', 'image', 'number'])
    $('doc2-add-' + kind).addEventListener('click', () => add2(kind));
  // ---- images (schema 2.1, ADR 0005): the caller's private images of this dataset, uploaded and listed here and drawn on the canvas from the content route. ----
  const imageFormatNames = {png: 'PNG', jpeg: 'JPEG'};
  const imageText = v => v.id.slice(0, 8) + ' · ' + v.width + ' × ' + v.height + ' · ' + imageFormatNames[v.format];
  const validImage = v =>
    !!v &&
    keys(v, ['id', 'sha256', 'binding', 'format', 'width', 'height']) &&
    validID(v.id) &&
    hex(v.sha256, 64) &&
    Object.hasOwn(imageFormatNames, v.format) &&
    Number.isSafeInteger(v.width) &&
    v.width >= 1 &&
    v.width <= 2000 &&
    Number.isSafeInteger(v.height) &&
    v.height >= 1 &&
    v.height <= 2000 &&
    keys(v.binding, ['integration_id', 'dataset']) &&
    keys(v.binding.dataset, ['id', 'version']);
  function showImages(values) {
    if (!Array.isArray(values) || values.length > 16 || !values.every(validImage)) throw Error('无法验证图片列表。');
    images = values.filter(sameBinding);
    listOptions(
      $('doc2-image-listing'),
      images.map(v => [v.id, imageText(v)])
    );
    $('doc-image-status').textContent = filling
      ? '可用图片 ' + images.length + ' 张（私有，只有您自己可见；上传后不可修改）。'
      : '当前数据集可用图片 ' + images.length + ' 张（私有，只有您自己可见；上传后不可修改）。';
    if (config && is2(config)) renderBanded();
  }
  // The listing says which format the bytes of an id are; it is read once the template names an image, or when asked.
  function loadImages() {
    imagesAsked = true;
    if (
      !ports.background ||
      !ports.background(
        '/document-images',
        values => {
          try {
            showImages(values);
            canvas.refresh();
          } catch (e) {
            $('doc-image-status').textContent = e.message;
          }
        },
        () => {
          $('doc-image-status').textContent = '读取图片列表失败：这里没有启用图片，或您无权使用。';
        }
      )
    )
      imagesAsked = false;
  }
  // The picture for the canvas: a data URL once the content route has answered (the console checks its digest), else nothing and a labelled box.
  function imageUrl(ref) {
    const have = imageUrls.get(ref.id);
    if (have) return have.sha === ref.sha256 ? have.url : '';
    if (!imagesAsked && config && query) loadImages();
    // The team's picture of a shared template that people fill in is in nobody's own list: its route says itself what it is.
    const known =
      images.find(v => v.id === ref.id && v.sha256 === ref.sha256) ||
      (filling && window.reportingTemplateSpace.get() === 'team' ? {...ref, space: 'team'} : null);
    if (!known || !ports.fetchImage) return '';
    if (
      ports.fetchImage(known, url => {
        imageUrls.set(ref.id, {sha: ref.sha256, url: url || ''});
        canvas.refresh();
      })
    )
      imageUrls.set(ref.id, {sha: ref.sha256, url: ''});
    return '';
  }
  $('doc-image-upload').addEventListener('click', () =>
    action(() => {
      const file = $('doc-image-file').files[0];
      if (!file || file.size < 1 || file.size > 524288)
        throw Error('请选择不超过512KiB的PNG或JPEG图片（最多2000 × 2000 像素）。');
      $('doc-image-file').value = '';
      ports.uploadImage(file, binding(), summary => {
        if (!validImage(summary) || !sameBinding(summary)) throw Error('无法验证上传结果。');
        showImages([...images.filter(v => v.id !== summary.id), summary]);
        $('doc-status').textContent = '图片已上传；可在“添加图片”中使用，或在所选图片元素的属性中换用。';
      });
    })
  );
  $('doc-image-list').addEventListener('click', () =>
    action(() => {
      imageUrls = new Map();
      loadImages();
      $('doc-image-status').textContent = '正在读取图片列表…';
    })
  );
  // Whether a field of the current result holds instants, which are shown to the second, to the minute or as a day (S26-C).
  const instantField = id => !!result && result.columns.some(c => c.id === id && c.type === 'datetime');
  // The selected element: every key its type has, each a validated input (the validator decides; a refusal puts the value back).
  function renderProps() {
    const box = $('doc2-props'),
      out = [];
    if (!config || !result || !query || !is2(config)) {
      reconcile(box, []);
      return;
    }
    const sel = canvas.selection();
    if (sel.length !== 1) {
      reconcile(box, [
        node(
          'p',
          sel.length
            ? '已选择 ' + sel.length + ' 项：属性一次编辑一个元素，请只选一项。'
            : '在画布上点击一个元素，这里列出它的每个属性。'
        ),
      ]);
      return;
    }
    const hit = elementOf(config, sel[0]);
    if (!hit) {
      reconcile(box, []);
      return;
    }
    const {band, e} = hit,
      id = e.id,
      G = {pos: node('div'), content: node('div'), text: node('div'), border: node('div')},
      fl = (t, c, k) => wrapped(t, c, k || 'field-label'),
      set = (key, v) =>
        edit2('修改 ' + id + ' ' + key, d => {
          elementOf(d, id).e[key] = v;
        }),
      num = (key, step) =>
        fl(
          propLabels[key] || key,
          numberInput('doc2-p-' + key, e[key], step || '0.1', v => set(key, v))
        );
    for (const g of Object.values(G)) g.className = 'form-grid';
    const head = node(
      'p',
      id +
        ' · ' +
        bandLabels[band] +
        ' · ' +
        (e.type === 'text'
          ? '文本（' + sourceLabels[e.source] + '）'
          : {line: '线', rect: '矩形', table: '明细表', barcode: '条码 Code 128', qrcode: '二维码', image: '图片'}[
              e.type
            ])
    );
    head.id = 'doc2-p-title';
    out.push(head);
    if (e.type === 'table') {
      out.push(node('p', '明细表的位置、宽度、字号和各列在下方“明细表”区域编辑。'));
      reconcile(box, out, id);
      return;
    }
    G.pos.append(
      fl(
        '所在带',
        selectInput(
          'doc2-p-band',
          bandOrder.filter(n => config.bands[n]).map(n => [n, bandLabels[n]]),
          band,
          v =>
            edit2('移动 ' + id + ' 到' + bandLabels[v], d => {
              const h = elementOf(d, id);
              if (h.band === v) return;
              d.bands[h.band].elements.splice(d.bands[h.band].elements.indexOf(h.e), 1);
              d.bands[v].elements.push(h.e);
            })
        )
      )
    );
    if (e.type === 'text') {
      G.content.append(
        fl(
          '来源',
          selectInput('doc2-p-source', sources(sourceLabels), e.source, v =>
            edit2('修改 ' + id + ' 来源', d => {
              const x = elementOf(d, id).e,
                metricIds = summedIds(),
                first = bandColumns()[0]?.id || '';
              if (v === 'group_sum' && !metricIds.length) throw Error(noSum());
              if (v === 'field' && !first) throw Error(noField);
              x.source = v;
              if (v !== 'field') delete x.datetime;
              if (v === 'literal') {
                x.field = '';
                x.text = x.text || '固定文字';
              } else if (v === 'page') {
                x.field = '';
                x.wrap = false;
                if (!/\{pages?\}/.test(x.text)) x.text = 'Page {page} of {pages}';
              } else if (v === 'issue_number') {
                x.text = '';
                x.field = '';
                x.wrap = false;
              } else {
                x.text = '';
                x.field =
                  v === 'group_sum' && !metricIds.includes(x.field) ? metricIds[0] || x.field : x.field || first;
              }
            })
          )
        )
      );
      if (e.source === 'literal' || e.source === 'page')
        G.content.append(
          fl(
            '文字',
            ctl('input', 'doc2-p-text', i => {
              i.value = e.text;
              i.maxLength = e.source === 'page' ? 256 : 1024;
              i.addEventListener('change', () => set('text', i.value));
            })
          )
        );
      else if (e.source !== 'issue_number')
        G.content.append(
          fl(
            '字段',
            selectInput(
              'doc2-p-field',
              (e.source === 'group_sum'
                ? result.columns.filter(c => c.id === e.field || summedIds().includes(c.id))
                : bandColumns()
              ).map(c => [c.id, optionText(c)]),
              e.field,
              v =>
                edit2('修改 ' + id + ' field', d => {
                  const x = elementOf(d, id).e;
                  x.field = v;
                  if (!instantField(v)) delete x.datetime;
                })
            )
          )
        );
      if (e.source === 'field' && instantField(e.field))
        G.content.append(
          fl(
            '时间显示（' + window.reportingPresent.clock(query.timezone).zone + '）',
            selectInput('doc2-p-datetime', Object.entries(instantForms), e.datetime || 'second', v =>
              edit2('修改 ' + id + ' 时间显示', d => {
                const x = elementOf(d, id).e;
                if (v === 'second') delete x.datetime;
                else x.datetime = v;
              })
            )
          )
        );
      for (const key of ['x', 'y', 'width', 'height']) G.pos.append(num(key));
      G.text.append(
        num('font_size', '1'),
        fl(
          'align',
          selectInput('doc2-p-align', Object.entries(alignLabels), e.align, v => set('align', v))
        ),
        fl(
          '自动换行（wrap）',
          checkInput('doc2-p-wrap', e.wrap, v => set('wrap', v)),
          'cv2-check toggle-row'
        ),
        fl(
          '粗体（bold）',
          checkInput('doc2-p-bold', e.bold, v => set('bold', v)),
          'cv2-check toggle-row'
        )
      );
    } else if (e.type === 'barcode' || e.type === 'qrcode') {
      // The value: a literal, a field of the group or the issue number (the platform prints a placeholder in a preview, proves the fit for every number
      // before issuing and prints the product's in the issue).
      G.content.append(
        fl(
          '值的来源',
          selectInput('doc2-p-source', sources(codeSources), e.source, v =>
            edit2('修改 ' + id + ' 来源', d => {
              const x = elementOf(d, id).e;
              x.source = v;
              if (v === 'literal') {
                x.field = '';
                x.text = x.text || (x.type === 'barcode' ? 'INV-0001' : 'https://example.invalid/');
              } else if (v === 'field') {
                x.text = '';
                x.field = x.field || bandColumns()[0]?.id || '';
              } else {
                x.text = '';
                x.field = '';
              }
            })
          )
        )
      );
      if (e.source === 'literal')
        G.content.append(
          fl(
            '值（文字）',
            ctl('input', 'doc2-p-text', i => {
              i.value = e.text;
              i.maxLength = 256;
              i.addEventListener('change', () => set('text', i.value));
            })
          )
        );
      else if (e.source === 'field')
        G.content.append(
          fl(
            '字段',
            selectInput(
              'doc2-p-field',
              bandColumns().map(c => [c.id, optionText(c)]),
              e.field,
              v => set('field', v)
            )
          )
        );
      if (e.type === 'barcode') {
        for (const key of ['x', 'y', 'width', 'height']) G.pos.append(num(key));
        G.text.append(
          fl(
            '在条下印出值（human_readable）',
            checkInput('doc2-p-human', e.human_readable, v =>
              edit2('修改 ' + id + ' 印出值', d => {
                const x = elementOf(d, id).e;
                x.human_readable = v;
                if (v) x.font_size = x.font_size || 9;
                else delete x.font_size;
              })
            ),
            'cv2-check toggle-row'
          )
        );
        if (e.human_readable) G.text.append(num('font_size', '1'));
      } else {
        for (const key of ['x', 'y', 'size']) G.pos.append(num(key));
        G.content.append(
          fl(
            '纠错级别（ecc）',
            selectInput(
              'doc2-p-ecc',
              eccLevels.map(l => [l, l]),
              e.ecc,
              v => set('ecc', v)
            )
          )
        );
      }
    } else if (e.type === 'image') {
      for (const key of ['x', 'y', 'width', 'height']) G.pos.append(num(key));
      // The picture: one of the caller's private images of this dataset; the template holds its id and digest and the picture is drawn contained in the box.
      const known = images.some(v => v.id === e.image.id && v.sha256 === e.image.sha256),
        pairs = [
          ...(known ? [] : [[e.image.id, e.image.id.slice(0, 8) + '…（当前引用）']]),
          ...images.map(v => [v.id, imageText(v)]),
        ];
      G.content.append(
        fl(
          '图片',
          selectInput('doc2-p-image', pairs, e.image.id, v =>
            edit2('修改 ' + id + ' 图片', d => {
              const pick = images.find(w => w.id === v);
              if (!pick) throw Error('列表中没有这张图片。');
              elementOf(d, id).e.image = {id: pick.id, sha256: pick.sha256};
            })
          )
        )
      );
    } else if (e.type === 'line') {
      for (const key of ['x1', 'y1', 'x2', 'y2']) G.pos.append(num(key));
      G.border.append(num('stroke', '0.25'));
    } else {
      for (const key of ['x', 'y', 'width', 'height']) G.pos.append(num(key));
      G.border.append(
        num('stroke', '0.25'),
        fl(
          'fill',
          selectInput('doc2-p-fill', Object.entries(fillLabels), e.fill, v => set('fill', v))
        )
      );
    }
    const section = (title, g) => {
      if (!g.childNodes.length) return null;
      const sec = node('div'),
        h = node('h3', title);
      sec.className = 'prop-section';
      sec.append(h, g);
      return sec;
    };
    out.push(
      ...[
        section('位置与尺寸', G.pos),
        section('内容', G.content),
        section('文字', G.text),
        section('边框', G.border),
      ].filter(Boolean),
      ctl('div', null, d => {
        d.className = 'cv2-actions prop-section';
        d.append(
          buttonOf('doc2-p-delete', '删除此元素', () =>
            edit2('删除 ' + id, x => {
              const h = elementOf(x, id);
              x.bands[h.band].elements.splice(x.bands[h.band].elements.indexOf(h.e), 1);
            })
          )
        );
      })
    );
    reconcile(box, out, id);
  }
  // The table: place, width (the columns scale with it), type size, and its columns: field, width, header label, alignment, order.
  function renderTable2() {
    if (!tableOf2(config)) {
      $('doc2-table').replaceChildren(
        node('p', '这份模板没有明细表（表单）。在“添加明细表”或结构面板里加回明细带。', 'prop-note')
      );
      listOptions($('doc2-col-field'), []);
      $('doc2-col-add').disabled = true;
      return;
    }
    $('doc2-col-add').disabled = false;
    const t = tableOf2(config),
      lab = labelsOf(),
      metrics = new Set((query.metrics || []).map(m => m.id)),
      box = $('doc2-table'),
      top = node('div'),
      used = new Set(t.columns.map(c => c.field));
    top.className = 'cv2-grid';
    const tset = (key, label, fn) => edit2('修改明细表' + label, d => fn(tableOf2(d)));
    top.append(
      wrapped(
        'x（毫米，相对带）',
        numberInput('doc2-table-x', t.x, '0.1', v =>
          tset('x', 'x', x => {
            x.x = v;
          })
        )
      ),
      wrapped(
        '表宽（毫米）',
        numberInput('doc2-table-width', t.width, '0.1', v =>
          tset('width', '宽度', x => {
            canvas.ops.scaleColumns(x, Math.round(v * 10));
            x.width = v;
          })
        )
      ),
      wrapped(
        '字号（点）',
        numberInput('doc2-table-font', t.font_size, '1', v =>
          tset('font', '字号', x => {
            x.font_size = v;
          })
        )
      )
    );
    const rows = t.columns.map((c, k) => {
      const row = node('div'),
        col = fn => edit2('修改明细表第 ' + (k + 1) + ' 列', d => fn(tableOf2(d).columns, tableOf2(d).columns[k]));
      row.className = 'cv2-row';
      row.append(
        named('第 ' + (k + 1) + ' 列'),
        wrapped(
          '字段',
          selectInput(
            'doc2-col-field-' + k,
            rowColumns()
              .filter(x => x.id === c.field || !used.has(x.id))
              .map(x => [x.id, optionText(x)]),
            c.field,
            v =>
              col((cols, x) => {
                x.field = v;
                if (!instantField(v)) delete x.datetime;
              })
          )
        ),
        ...(instantField(c.field)
          ? [
              wrapped(
                '时间显示',
                selectInput('doc2-col-datetime-' + k, Object.entries(instantForms), c.datetime || 'second', v =>
                  col((cols, x) => {
                    if (v === 'second') delete x.datetime;
                    else x.datetime = v;
                  })
                )
              ),
            ]
          : []),
        wrapped(
          '宽（毫米）',
          numberInput('doc2-col-width-' + k, c.width, '0.1', v =>
            col((cols, x) => {
              const other = cols[k < cols.length - 1 ? k + 1 : k - 1];
              if (!other) throw Error('只有一列时宽度等于表宽。');
              const diff = tenths(v) - tenths(x.width);
              x.width = tenths(v) / 10;
              other.width = (tenths(other.width) - diff) / 10;
            })
          )
        ),
        wrapped(
          '表头文字',
          ctl('input', 'doc2-col-label-' + k, i => {
            i.value = c.label || '';
            i.placeholder = lab[c.field] || c.field;
            i.maxLength = 64;
            i.addEventListener('change', () =>
              col((cols, x) => {
                if (i.value === '') delete x.label;
                else x.label = i.value;
              })
            );
          })
        ),
        wrapped(
          '对齐',
          selectInput(
            'doc2-col-align-' + k,
            [['', '默认（' + (metrics.has(c.field) ? '右' : '左') + '）'], ...Object.entries(alignLabels)],
            c.align || '',
            v =>
              col((cols, x) => {
                if (v === '') delete x.align;
                else x.align = v;
              })
          )
        ),
        buttonOf('doc2-col-up-' + k, '上移', () =>
          col(cols => {
            if (k < 1) throw Error('已是第一列。');
            [cols[k - 1], cols[k]] = [cols[k], cols[k - 1]];
          })
        ),
        buttonOf('doc2-col-down-' + k, '下移', () =>
          col(cols => {
            if (k >= cols.length - 1) throw Error('已是最后一列。');
            [cols[k + 1], cols[k]] = [cols[k], cols[k + 1]];
          })
        ),
        buttonOf('doc2-col-remove-' + k, '移除', () =>
          col(cols => {
            if (cols.length < 2) throw Error('明细表至少保留一列。');
            const [gone] = cols.splice(k, 1),
              to = cols[k > 0 ? k - 1 : 0];
            to.width = (tenths(to.width) + tenths(gone.width)) / 10;
          })
        )
      );
      return row;
    });
    reconcile(box, [top, ...rows]);
    listOptions(
      $('doc2-col-field'),
      rowColumns()
        .filter(c => !used.has(c.id))
        .map(c => [c.id, optionText(c)])
    );
  }
  // A new column takes half of the widest column (both at least 8 mm), next to it; the table keeps its width.
  $('doc2-col-add').addEventListener('click', () =>
    edit2('添加明细表列', d => {
      const t = tableOf2(d),
        field = $('doc2-col-field').value;
      if (!field) throw Error('可用字段都已是明细表的列，没有可添加的字段。');
      if (t.columns.length >= 12) throw Error('明细表最多 12 列。');
      let at = 0;
      t.columns.forEach((c, k) => {
        if (tenths(c.width) > tenths(t.columns[at].width)) at = k;
      });
      const w = tenths(t.columns[at].width);
      if (w < 160) throw Error('没有可让出宽度的列：需要某一列至少 16 毫米。');
      const take = Math.floor(w / 2);
      t.columns[at].width = (w - take) / 10;
      t.columns.splice(at + 1, 0, {field, width: take / 10});
    })
  );
  $('doc2-reset').addEventListener('click', () => $('doc-reset').click());
  // ---- the 1.x to 2.0 conversion (S03-L, ADR 0004 decision 1): the console builds the 2.0 configuration when the user asks; the server converts nothing. ----
  // Boxes above the table (all of them when there is no table) become the document header, positions made relative to the top of the safe region
  // (25 mm) and the band reaching the table's top, so they print where the 1.x preview puts them; the table becomes the detail band's table; boxes
  // below the table's region become the document footer, positions relative to the table region's bottom edge (2.0 places that band after the last
  // row, not at the old page position). A row box becomes a group field text, a total box a group sum, a literal stays. No group. A box that
  // overlaps the table's vertical extent is refused by name. Returns {config, notes}.
  function convertTo2(d) {
    // A 1.x total is the source's figure; a 2.0 group sum is added by the platform, so only a metric that may be added has one (S26-C).
    for (const e of d.elements)
      if (e.source === 'total' && !summedIds().includes(e.field))
        throw Error(
          '文本框 ' +
            e.id +
            ' 是来源给出的整体值，来源没有声明这个指标可以相加，新版模板的分组合计不能代替它：请先移除它再转换。'
        );
    const u = n => Math.round(n * 10),
      t = d.table,
      notes = [];
    const above = [],
      below = [];
    if (t) {
      const top = u(t.y),
        bottom = top + u(t.height);
      for (const e of d.elements) {
        const a = u(e.y),
          b = a + u(e.height);
        if (b <= top) above.push(e);
        else if (a >= bottom) below.push(e);
        else
          throw Error(
            '文本框 ' +
              e.id +
              ' 与明细表的纵向范围重叠（y ' +
              e.y +
              '–' +
              (a + u(e.height)) / 10 +
              ' 毫米，表 ' +
              t.y +
              '–' +
              (top + u(t.height)) / 10 +
              ' 毫米），无法升级为新版：请先把它移到表的上方或下方。'
          );
      }
    } else above.push(...d.elements);
    let next = 0;
    const id = () => 'e' + ++next,
      text = (e, top) => ({
        id: id(),
        type: 'text',
        source: e.source === 'row' ? 'field' : e.source === 'total' ? 'group_sum' : 'literal',
        text: e.source === 'literal' ? e.text : '',
        field: e.source === 'literal' ? '' : e.field,
        wrap: false,
        x: (u(e.x) - 100) / 10,
        y: (u(e.y) - top) / 10,
        width: e.width,
        height: e.height,
        font_size: e.font_size,
        align: e.align,
        bold: false,
      });
    const bands = {};
    // The table: the 1.x table, or, when there is none (2.0 needs a detail table), the first columns of the result at 10 pt across the whole width.
    let table;
    if (t)
      table = {
        id: '',
        type: 'table',
        x: (u(t.x) - 100) / 10,
        width: t.width,
        font_size: t.font_size,
        columns: t.columns.map(c => ({field: c.field, width: c.width})),
      };
    else {
      const n = Math.min(6, result.columns.length),
        each = Math.floor(1900 / n);
      table = {
        id: '',
        type: 'table',
        x: 0,
        width: 190,
        font_size: 10,
        columns: result.columns
          .slice(0, n)
          .map((c, k) => ({field: c.id, width: (k === n - 1 ? 1900 - each * (n - 1) : each) / 10})),
      };
      const low = Math.max(...above.map(e => u(e.y) + u(e.height)));
      if (low - 250 + minDetail(10) > 2450)
        throw Error(
          '这个旧版模板没有明细表，而新版必须有明细带：文本框最低处（y ' +
            low / 10 +
            ' 毫米）没有给默认明细表留下至少 ' +
            minDetail(10) / 10 +
            ' 毫米的空间；请先上移文本框，或先添加明细表。'
        );
      notes.push(
        '旧版模板没有明细表，而新版的明细带必须有一个明细表：已加入默认明细表（结果的前 ' +
          n +
          ' 个字段，10 点，全宽），请按需要调整列。'
      );
    }
    if (above.length) {
      const top = 250,
        height = t ? u(t.y) - top : Math.max(...above.map(e => u(e.y) + u(e.height))) - top;
      bands.document_header = {height: height / 10, elements: above.map(e => text(e, top))};
    } else if (t && u(t.y) > 250)
      notes.push(
        '明细表原在第一页 y ' +
          t.y +
          ' 毫米；新版模板的明细表紧接在上方各带之后，现在位于安全区顶部（y 25 毫米）。需要留白时请添加单据头带。'
      );
    table.id = id();
    bands.detail = {elements: [table]};
    if (below.length) {
      const edge = u(t.y) + u(t.height),
        height = Math.max(...below.map(e => u(e.y) + u(e.height))) - edge;
      bands.document_footer = {height: height / 10, elements: below.map(e => text(e, edge))};
      notes.push(
        '表格下方的 ' +
          below.length +
          ' 个文本框已移到单据尾带：新版把单据尾带放在明细表最后一行（含合计）之后，不再停在原来的页面位置，与 旧版预览不同；单据头中的文本框位置不变。'
      );
    }
    const rows = d.elements.filter(e => e.source === 'row').length,
      totals = d.elements.filter(e => e.source === 'total').length;
    if (rows)
      notes.push(
        rows +
          ' 个行字段文本框已改为分组字段文本。新版模板按分组生成单据，字段文本须是分组字段，或在组内各行取值相同，否则不能预览（有问题的元素会被描出）；现在不分组（全部数据一份单据），请在“分组字段”中选择维度字段。'
      );
    if (totals) notes.push(totals + ' 个合计文本框已改为分组合计（对分组内各行精确求和；不分组时即全部数据）。');
    const p = d.print;
    if (p && p.mode === 'variables')
      notes.push('警告：变量层模式不属于新版模板，已丢弃；新版打印全部文本（含固定文字）。');
    if (p && (p.offset_x !== 0 || p.offset_y !== 0))
      notes.push(
        '警告：整体偏移 ' +
          p.offset_x +
          ' / ' +
          p.offset_y +
          ' 毫米不属于新版模板，已丢弃；文本位置按偏移前的位置转换。'
      );
    if (d.background) notes.push('警告：底稿引用不属于新版模板，已丢弃；新版预览不叠加底稿。');
    if (t) notes.push('明细表的“高”不属于新版模板：明细带占满上下各带留下的页面空间，续页从页眉带下方开始。');
    return {
      config: {
        schema_version: '2.0',
        kind: 'document',
        ...(d.name !== undefined ? {name: d.name} : {}),
        binding: clone(d.binding),
        bands,
      },
      notes,
    };
  }
  let conversion = [];
  function renderConvert() {
    const two = is2(config);
    $('doc-convert').hidden = !config || two;
    $('doc-convert-panel').hidden = !!two && !conversion.length;
    $('doc-convert-status').textContent = !config
      ? '尚无打开的模板。'
      : two
        ? conversion.length
          ? '本模板由旧版升级而来，尚未保存；转换时的说明如下。'
          : '这是新版模板。'
        : '这是旧版模板，放不了图片、线和条码，也不能按分组出具。升级以后就可以；升级可以撤销，保存以后才生效。';
    $('doc-convert-notes').replaceChildren(...(two ? conversion : []).map(n => node('li', n)));
  }
  $('doc-convert').addEventListener('click', () =>
    action(() => {
      if (!config || is2(config)) throw Error('只有旧版模板可以升级为新版。');
      const out = convertTo2(config);
      apply(out.config, '升级为新版');
      conversion = out.notes;
      renderConvert();
      $('doc-status').textContent =
        '已升级为新版（未保存）：' +
        (out.notes.some(n => n.startsWith('警告')) ? '有被丢弃的设置，见下方说明；' : '') +
        '请先生成预览核对，再保存为新版本。';
    })
  );

  function removeTable() {
    only1x();
    if (!config.table) return;
    const d = {...config, schema_version: config.background ? '1.2' : '1.1'};
    delete d.table;
    apply(d, '移除明细表');
  }
  function addTable() {
    action(() => {
      only1x();
      const chosen = [...$('doc-table-columns').selectedOptions].map(o => o.value);
      if (chosen.length < 1 || chosen.length > 12) throw Error('请选择1–12个明细表字段。');
      const width = Number($('doc-table-width').value),
        size = Number($('doc-table-font').value),
        first =
          chosen.length === 1
            ? width
            : Math.max(labelMinimum[size] || 42, Math.floor((width * 10) / chosen.length) / 10),
        rest = chosen.length - 1,
        each = rest ? Math.floor(((width - first) * 10) / rest) / 10 : 0;
      const columns = chosen.map((field, i) => ({
        field,
        width:
          i === 0 ? first : i === chosen.length - 1 ? Math.round((width - first - each * (rest - 1)) * 10) / 10 : each,
      }));
      const table = {
        x: Number($('doc-table-x').value),
        y: Number($('doc-table-y').value),
        width,
        height: Number($('doc-table-height').value),
        font_size: Number($('doc-table-font').value),
        columns,
      };
      const d = {
        ...config,
        schema_version: '1.3',
        print: config.print || {mode: 'full', offset_x: 0, offset_y: 0},
        table,
      };
      if (!config.background) delete d.background;
      apply(d, '添加明细表');
    });
  }
  $('doc-table-add').addEventListener('click', addTable);
  $('doc-table-remove').addEventListener('click', () => action(removeTable));
  // A free place for a 1.x box: the first y (0.1 mm) from the safe region's top where it overlaps no other box or the table.
  function freeY1(x, w, h, from) {
    const hit = y =>
      [
        ...config.elements.map(e => [e.x, e.y, e.width, e.height]),
        ...(config.table ? [[config.table.x, config.table.y, config.table.width, config.table.height]] : []),
      ].some(
        t =>
          tenths(x) < tenths(t[0]) + tenths(t[2]) &&
          tenths(t[0]) < tenths(x) + tenths(w) &&
          y < tenths(t[1]) + tenths(t[3]) &&
          tenths(t[1]) < y + tenths(h)
      );
    for (let y = Math.max(250, tenths(from)); y + tenths(h) <= 2700; y++) if (!hit(y)) return y / 10;
    throw Error('页面上没有放得下新文本框的空位。');
  }
  function add(source, opts) {
    action(() => {
      only1x();
      const o = opts || {},
        used = new Set(config.elements.map(e => e.id));
      let n = 1;
      while (used.has('n' + n)) n++;
      const w = o.at ? 90 : 190,
        x = o.at ? Math.min(110, Math.max(10, Math.round(o.at.x * 10) / 10)) : 10,
        y = o.at
          ? freeY1(x, w, 10, Math.min(260, o.at.y))
          : o.studio
            ? freeY1(x, w, 10, 25)
            : 25 + config.elements.length * 15;
      const picked = o.field || $('doc-field').value,
        metricIds = (query.metrics || []).map(m => m.id),
        e = {
          id: 'n' + n,
          source,
          field:
            source === 'literal'
              ? ''
              : source === 'total' && o.studio && !metricIds.includes(picked)
                ? metricIds[0] || picked
                : picked,
          text:
            source === 'literal'
              ? o.text !== undefined
                ? o.text
                : $('doc-text').value || (o.studio ? '固定文字' : '')
              : '',
          x,
          y,
          width: w,
          height: 10,
          font_size: 12,
          align: 'left',
        };
      apply({...config, elements: [...config.elements, e]}, '添加 ' + e.id);
      if (o.studio || o.at) canvas.select([e.id]);
    });
  }
  $('doc-add-text').addEventListener('click', () => add('literal'));
  $('doc-add-row').addEventListener('click', () => add('row'));
  $('doc-add-total').addEventListener('click', () => add('total'));
  $('doc-reset').addEventListener('click', () =>
    action(() => {
      if (filling) return replaceTemplate(fill.starter(config?.name, presetById(config?.page?.preset || 'a4')));
      replaceTemplate({
        schema_version: '1.0',
        kind: 'document',
        binding: binding(),
        elements: [
          {
            id: 'n1',
            source: 'literal',
            field: '',
            text: 'Document preview',
            x: 10,
            y: 25,
            width: 190,
            height: 12,
            font_size: 18,
            align: 'left',
          },
        ],
      });
    })
  );
  $('doc-print-apply').addEventListener('click', () =>
    action(() => {
      only1x();
      apply(
        {
          ...config,
          schema_version: schemaFor(config, config.schema_version === '1.2' ? '1.2' : '1.1'),
          print: {
            mode: $('doc-print-mode').value,
            offset_x: Number($('doc-offset-x').value),
            offset_y: Number($('doc-offset-y').value),
          },
        },
        '套打设置'
      );
    })
  );
  function applyBackground(ref) {
    only1x();
    if (!validBackground(ref)) throw Error('无法验证底稿引用。');
    apply(
      {
        ...config,
        schema_version: schemaFor(config, '1.2'),
        print: config.print || {mode: 'full', offset_x: 0, offset_y: 0},
        background: {id: ref.id, sha256: ref.sha256},
      },
      '应用底稿'
    );
  }
  $('doc-background-upload').addEventListener('click', () =>
    action(() => {
      const file = $('doc-background-file').files[0];
      if (!file || file.size < 1 || file.size > 524288) throw Error('请选择不超过512KiB的A4 PNG。');
      $('doc-background-file').value = '';
      ports.upload(file, binding(), ref => {
        applyBackground(ref);
        $('doc-status').textContent = '底稿已上传并应用；请保存模板版本。';
      });
    })
  );
  $('doc-background-list').addEventListener('click', () =>
    action(() =>
      ports.exchange(
        '/document-backgrounds',
        undefined,
        values => {
          if (
            !Array.isArray(values) ||
            values.length > 8 ||
            !values.every(
              v =>
                validBackground({id: v.id, sha256: v.sha256}) &&
                keys(v, ['id', 'sha256', 'binding', 'width', 'height']) &&
                Number.isSafeInteger(v.width) &&
                v.width >= 210 &&
                v.width <= 1240 &&
                Number.isSafeInteger(v.height) &&
                v.height >= 297 &&
                v.height <= 1754
            )
          )
            throw Error('无法验证底稿列表。');
          backgrounds = values.filter(v => sameBinding(v));
          $('doc-background-listing').replaceChildren();
          for (const v of backgrounds) {
            const o = node('option', v.id + ' · ' + v.width + ' × ' + v.height);
            o.value = v.id;
            $('doc-background-listing').append(o);
          }
          $('doc-status').textContent = '当前数据集可用底稿 ' + backgrounds.length + ' 个。';
        },
        '底稿列表'
      )
    )
  );
  $('doc-background-apply').addEventListener('click', () =>
    action(() => {
      const v = backgrounds.find(v => v.id === $('doc-background-listing').value);
      if (!v) throw Error('请先读取并选择当前数据集底稿。');
      applyBackground({id: v.id, sha256: v.sha256});
    })
  );
  $('doc-background-remove').addEventListener('click', () =>
    action(() => {
      only1x();
      if (!config.background) return;
      const d = {...config, schema_version: schemaFor(config, '1.1')};
      delete d.background;
      apply(d, '移除底稿');
    })
  );
  $('doc-json-save').addEventListener('click', () =>
    action(() => {
      $('doc-json').value = JSON.stringify(config, null, 2);
      $('doc-status').textContent = 'JSON 已生成，可以复制保存；不包含数据。';
    })
  );
  $('doc-json-open').addEventListener('click', () =>
    action(() => {
      const text = $('doc-json').value;
      if (new TextEncoder().encode(text).length > 65536) throw Error('模板超过64KiB。');
      replaceTemplate(JSON.parse(text));
    })
  );
  $('doc-pdf').addEventListener('click', () =>
    action(() => {
      previews();
      validate(config);
      if (filling) return previewFill(config);
      const row = Number($('doc-row').value);
      if (!snapshot() || !Number.isSafeInteger(row) || row < 1 || row > 1000)
        throw Error('请先查询数据，再填写有效的行号。');
      ports.download(
        {config: JSON.parse(JSON.stringify(config)), snapshot_id: snapshot(), row_index: row - 1},
        undefined,
        refusalFor()
      );
    })
  );
  // Sample check (S03-I): the template against the first and last row and the longest and shortest value of each row-field box, by the layout the issue worker runs, without rendering.
  const checkReasons = {first: '首行', last: '末行', most_rows: '行数最多的分组', fewest_rows: '行数最少的分组'},
    checkCodes = {UNSUPPORTED_COMBINATION: '值放不下所在框或列，或含字体不支持的字符'};
  const labelsOf = () => Object.fromEntries((result ? result.columns : []).map(c => [c.id, c.label]));
  const reasonText = r => {
    const m = /^(longest|shortest):((?:n|e)\d+)$/.exec(r),
      c = /^cell:(.+)$/.exec(r);
    return (
      checkReasons[r] ||
      (m
        ? m[2] + (m[1] === 'longest' ? ' 最长' : ' 最短')
        : c
          ? '列 ' + (labelsOf()[c[1]] || c[1]) + ' 最长的单元格'
          : r)
    );
  };
  function checkShape(v) {
    if (!keys(v, ['rows']) || !Array.isArray(v.rows) || v.rows.length > 50) throw Error('无法验证样本检查结果。');
    let last = -1;
    for (const r of v.rows) {
      if (
        !r ||
        typeof r !== 'object' ||
        Array.isArray(r) ||
        !Object.keys(r).every(k => ['row_index', 'ok', 'code', 'detail', 'reasons'].includes(k)) ||
        !Number.isSafeInteger(r.row_index) ||
        r.row_index <= last ||
        r.row_index >= 1000000 ||
        typeof r.ok !== 'boolean' ||
        (r.ok
          ? r.code !== undefined || r.detail !== undefined
          : typeof r.code !== 'string' ||
            !/^[A-Z][A-Z0-9_]{0,63}$/.test(r.code) ||
            (r.detail !== undefined && !window.reportingRefusal.valid(r.detail))) ||
        (r.reasons !== undefined &&
          (!Array.isArray(r.reasons) ||
            r.reasons.length > 50 ||
            !r.reasons.every(
              x =>
                typeof x === 'string' &&
                /^(first|last|most_rows|fewest_rows|(longest|shortest):(?:n(?:[1-9]|1[0-9]|2[0-4])|e(?:[1-9]|[1-5][0-9]|6[0-4]))|cell:[^\x00-\x1f\x7f]{1,128})$/.test(
                  x
                )
            )))
      )
        throw Error('无法验证样本检查结果。');
      last = r.row_index;
    }
  }
  function showChecks(v, request) {
    showChecksCore(v, request);
    touch();
  }
  function showChecksCore(v, request) {
    const body = $('doc-check-body'),
      wrap = $('doc-check-wrap'),
      line = $('doc-check-status');
    body.replaceChildren();
    wrap.hidden = true;
    if (v === null) {
      if (checks) line.textContent = '模板或数据变了，上一次的检查结果已作废；请重新检查样本。';
      checks = null;
      return;
    }
    checks = null;
    if (!request || request.snapshot_id !== snapshot() || JSON.stringify(request.config) !== JSON.stringify(config))
      return;
    try {
      checkShape(v);
    } catch (e) {
      line.textContent = e.message;
      return;
    }
    for (const r of v.rows) {
      const row = node('tr'),
        load = node('button', '载入预览行号');
      load.type = 'button';
      load.className = 'button secondary small';
      load.addEventListener('click', () => {
        $('doc-row').value = String(r.row_index + 1);
        line.textContent = '预览行号已设为 ' + (r.row_index + 1) + '。';
      });
      const act = node('td');
      act.append(load);
      // A refusal that names an element or a column of a 1.x template can be shown on the canvas (S03-J).
      if (r.detail && (r.detail.element || r.detail.column || (r.detail.band && is2(config)))) {
        const where = node('button', '在画布定位');
        where.type = 'button';
        where.className = 'button secondary small';
        where.addEventListener('click', () => {
          canvas.mark(r.detail);
          line.textContent =
            '第 ' + (r.row_index + 1) + ' 行：' + window.reportingRefusal.text(r.detail, labelsOf()) + '。';
        });
        act.append(where);
      }
      row.append(
        node('td', '第 ' + (r.row_index + 1) + ' 行'),
        node(
          'td',
          r.ok
            ? '通过'
            : '不通过 · ' +
                r.code +
                (checkCodes[r.code] ? '（' + checkCodes[r.code] + '）' : '') +
                (r.detail ? ' · ' + window.reportingRefusal.text(r.detail, labelsOf()) : '')
        ),
        node('td', (r.reasons || []).map(reasonText).join('、') || '—'),
        act
      );
      body.append(row);
    }
    const bad = v.rows.filter(r => !r.ok).length;
    checks = v;
    line.textContent = v.rows.length
      ? '已检查 ' +
        v.rows.length +
        ' 行：通过 ' +
        (v.rows.length - bad) +
        ' 行，不通过 ' +
        bad +
        ' 行。这里只核对放不放得下（字体、字符与尺寸），最后的样子以 PDF 预览为准。'
      : '没有可检查的行。';
    wrap.hidden = !v.rows.length;
  }
  $('doc-check').addEventListener('click', () =>
    action(() => {
      previews();
      validate(config);
      if (!snapshot()) throw Error('请先查询数据，再检查样本。');
      const body = {config: JSON.parse(JSON.stringify(config)), snapshot_id: snapshot(), samples: 'boundary'};
      $('doc-check-status').textContent = '正在检查样本…';
      ports.check(body, v => showChecks(v, body));
    })
  );
  // ---- the studio's functions (S06-A): each one is the function an old button called, or a new one built on the same apply/validate/undo path ----
  const status = text => {
    $('doc-status').textContent = text;
  };
  const dirty = () =>
    !!config &&
    !!saved &&
    sameBinding(saved.config) &&
    JSON.stringify(canonical(config)) !== JSON.stringify(canonical(saved.config));
  const own = () => !!saved && sameBinding(saved.config);
  // The published version as far as this session knows: the release state once it was read (历史 and 发布 read it; S09-F).
  const pointer = () => (!own() ? 0 : release ? release.published_version : 0);
  function badge() {
    if (!own()) return '草稿';
    const pub = pointer(),
      text = pub && pub === saved.version ? '已发布 v' + pub : '已保存 v' + saved.version;
    return text + (dirty() ? '·有未保存修改' : '');
  }
  const slot = () =>
    !own() || dirty() ? '未保存的修改' : pointer() && pointer() === saved.version ? '已发布' : '已保存';
  const countOf = d =>
    !d
      ? 0
      : is2(d)
        ? bandNames.reduce((n, b) => n + (d.bands[b]?.elements.length || 0), 0)
        : d.elements.length + (d.table ? 1 : 0);
  // The designer's own reading of the template: the validator's refusal, the boundary samples that failed, the place the last preview refused.
  function issues() {
    const out = [];
    if (!config || !result || !query) return out;
    try {
      validate(config);
    } catch (e) {
      out.push({title: '模板不符合规则', detail: e.message});
    }
    if (checks)
      for (const r of checks.rows)
        if (!r.ok)
          out.push({
            title: '第 ' + (r.row_index + 1) + ' 行不通过 · ' + r.code,
            detail:
              (checkCodes[r.code] || '') + (r.detail ? ' · ' + window.reportingRefusal.text(r.detail, labelsOf()) : ''),
            mark: r.detail,
          });
    if (lastRefusal)
      out.push({
        title: '预览指出的位置',
        detail: window.reportingRefusal.text(lastRefusal, labelsOf()),
        mark: lastRefusal,
      });
    return out;
  }
  // Rename in place: an empty name removes it (the studio then shows the template's number). The result is '' or the refusal.
  function rename(value) {
    if (!config || !result || !query || !ports.active()) return '请先查询数据并等待操作结束。';
    const v = value.trim(),
      d = clone(config);
    if (v === '') delete d.name;
    else d.name = v;
    if (v !== '' && !nameOk(v)) return NAME_RULE;
    let failure = '';
    action(() => {
      try {
        validate(d);
      } catch (e) {
        failure = e.message;
        throw e;
      }
      if (JSON.stringify(canonical(d)) !== JSON.stringify(canonical(config))) apply(d, '重命名');
    });
    return failure;
  }
  // ---- insert: the library's cards, the ribbon's tools and a drop on the page ----
  function insert(kind, opts) {
    const o = {...(opts || {}), studio: true};
    let result2 = '';
    action(() => {
      if (is2(config)) {
        if (kind === 'table') {
          if (!tableOf2(config)) {
            const d = clone(config);
            addDetail(d);
            apply(d, '添加明细表');
            canvas.select([tableOf2(config).id]);
            return;
          }
          canvas.select([tableOf2(config).id]);
          return;
        }
        if (kind === 'signature') {
          addSignature(o);
          return;
        }
        const map = {
          text: 'literal',
          field: 'field',
          aggregate: 'sum',
          summary: 'sum',
          line: 'line',
          rect: 'rect',
          image: 'image',
          barcode: 'barcode',
          qr: 'qrcode',
          pageNumber: 'page',
        };
        if (!map[kind]) throw Error('这个组件不受支持。');
        add2(map[kind], o);
        return;
      }
      const map = {text: 'literal', field: 'row', aggregate: 'total', summary: 'total'};
      if (kind === 'table') {
        if (config.table) canvas.select(['table']);
        else result2 = 'table-options';
        return;
      }
      if (!map[kind]) throw Error('旧版模板放不了这个组件：请先升级模板（页面 › 区段设置）。');
      add(map[kind], o);
    });
    return result2;
  }
  // 签章栏: a rectangle with the literal "签章" in it; signatures and stamps belong to a later phase.
  function addSignature(o) {
    only2();
    const name = (o.at ? bandAtPoint(o.at) : '') || currentBand(),
      d = clone(config),
      band = d.bands[name];
    if (!band) throw Error('请先添加并选择一个带。');
    const rel = o.at ? relToBand(name, o.at) : {x: 0, y: 0},
      H = tenths(band.height) / 10,
      h = Math.min(14, H);
    const at = nearestSpot(band, 60, h, rel, '签章栏'),
      rect = {id: freeId(d), type: 'rect', x: at.x, y: at.y, width: 60, height: h, stroke: 0.5, fill: 'none'};
    band.elements.push(rect);
    const text = {
      id: freeId(d),
      type: 'text',
      source: 'literal',
      text: '签章',
      field: '',
      wrap: false,
      x: at.x + 2,
      y: at.y + Math.max(0, Math.round(((h - 8) / 2) * 10) / 10),
      width: 56,
      height: Math.min(8, h),
      font_size: 10,
      align: 'center',
      bold: false,
    };
    band.elements.push(text);
    upgrade(d);
    apply(d, '添加签章栏');
    lastBand = name;
    canvas.select([rect.id, text.id]);
  }
  // A field of the data panel: a field text; with the table selected, a column of it.
  function insertField(field, detail, at) {
    action(() => {
      if (
        is2(config) &&
        detail &&
        tableOf2(config) &&
        (filling || (canvas.selection().length === 1 && canvas.selection()[0] === tableOf2(config).id))
      ) {
        if (![...$('doc2-col-field').options].some(o => o.value === field)) throw Error('这个字段已经是明细表的列。');
        $('doc2-col-field').value = field;
        $('doc2-col-add').click();
        return;
      }
      if (is2(config)) add2('field', {studio: true, field, at});
      else add('row', {studio: true, field, at});
    });
  }
  // ---- the fields of a template that people fill in (ADR 0041) ----
  // Where a field stands on the page: in how many texts and codes, and in how many columns of the table.
  function usesOf(d, id) {
    const out = {texts: 0, columns: 0};
    if (!is2(d)) return out;
    for (const n of fixedBands) out.texts += (d.bands[n]?.elements || []).filter(e => e.field === id).length;
    out.columns = (tableOf2(d)?.columns || []).filter(c => c.field === id).length;
    return out;
  }
  // One change of the fields: '' or why it was refused.
  function changeFields(label, fn) {
    if (!filling || !config || !ports.active()) return '请等待上一个操作结束。';
    try {
      const d = clone(config);
      fn(d);
      apply(d, label);
      return '';
    } catch (e) {
      return e.message;
    }
  }
  // f without an id is a new one, and is put on the page too where place says so.
  function putField(f, place) {
    const fresh = !f.id,
      field = fill.canonical(fresh ? {...f, id: fill.freeID(config ? config.fields : [])} : f);
    return changeFields((fresh ? '添加字段“' : '修改字段“') + field.label + '”', d => {
      const at = d.fields.findIndex(o => o.id === field.id),
        used = usesOf(d, field.id);
      if (at >= 0) {
        if (field.scope === 'row' && used.texts && !(field.sum && d.fields[at].sum))
          throw Error('它已经放在单据的 ' + used.texts + ' 个位置上：请先从版面上移除，再改成明细字段。');
        d.fields[at] = field;
      } else d.fields.push(field);
      const wrong = fill.wrongFields(d.fields);
      if (wrong) throw Error(wrong);
      if (at < 0 && place) placeField(d, field);
    });
  }
  // A new field is seen at once: a column of the table, or its name and its value in the band that is worked in, which grows when it is full.
  function placeField(d, field) {
    if (field.scope === 'row') {
      const t = tableOf2(d);
      if (!t) {
        const kept = result;
        // addDetail takes the columns of the fields as they are now.
        result = fill.data(d.fields).result;
        try {
          addDetail(d);
        } finally {
          result = kept;
        }
        return;
      }
      let at = 0;
      t.columns.forEach((c, k) => {
        if (tenths(c.width) > tenths(t.columns[at].width)) at = k;
      });
      const w = tenths(t.columns[at].width),
        take = Math.floor(w / 2);
      if (t.columns.length >= 12 || w < 160)
        throw Error('明细表放不下新的一列：请先移除或调窄别的列，或不选“同时放到版面上”。');
      t.columns[at].width = (w - take) / 10;
      t.columns.push({field: field.id, width: take / 10, ...(fill.number(field) ? {align: 'right'} : {})});
      return;
    }
    const name = currentBand() || 'document_header';
    if (!d.bands[name]) d.bands[name] = {height: bandDefaults[name], elements: []};
    const band = d.bands[name],
      small = band.height < 6 ? 8 : 10,
      h = small === 8 ? 5 : 6,
      words = field.label + '：',
      w = Math.min(40, Math.max(12, Math.ceil(runes(words) * small * 0.36) + 2)),
      total = Math.min(geo.bw, w + 50);
    let at;
    try {
      at = freeSpot(band, total, h);
    } catch (e) {
      at = {x: 0, y: Math.ceil(band.height)};
      band.height = at.y + h + 1;
    }
    if (at.x + total > geo.bw) at = {x: 0, y: Math.ceil(band.height)};
    if (at.y + h > band.height) band.height = at.y + h + 1;
    const box = {type: 'text', wrap: false, y: at.y, height: h, font_size: small, align: 'left', bold: false};
    band.elements.push({...box, id: freeId(d), source: 'literal', text: words, field: '', x: at.x, width: w});
    band.elements.push({
      ...box,
      id: freeId(d),
      source: 'field',
      text: '',
      field: field.id,
      x: at.x + w,
      width: Math.round((total - w) * 10) / 10,
    });
  }
  const moveField = (id, by) =>
    changeFields('移动字段', d => {
      const at = d.fields.findIndex(o => o.id === id),
        same = d.fields.map((o, i) => (o.scope === d.fields[at]?.scope ? i : -1)).filter(i => i >= 0),
        to = same[same.indexOf(at) + by];
      if (at < 0 || to === undefined) return;
      [d.fields[at], d.fields[to]] = [d.fields[to], d.fields[at]];
    });
  // A field that is taken away leaves the page too. The table goes with its last column.
  const dropField = id =>
    changeFields('删除字段', d => {
      const f = d.fields.find(o => o.id === id);
      if (!f) return;
      const of = d.fields.find(o => o.product && o.product.includes(id));
      if (of) throw Error('“' + of.label + '”是用它算出来的：请先改掉或删除“' + of.label + '”。');
      if (d.fields.length < 2) throw Error('至少要有一个字段。');
      d.fields = d.fields.filter(o => o !== f);
      for (const n of fixedBands)
        if (d.bands[n]) d.bands[n].elements = d.bands[n].elements.filter(e => e.field !== id || e.source === 'literal');
      const t = tableOf2(d),
        k = t ? t.columns.findIndex(c => c.field === id) : -1;
      if (k < 0) return;
      const [gone] = t.columns.splice(k, 1);
      if (!t.columns.length) delete d.bands.detail;
      else {
        const next = t.columns[k > 0 ? k - 1 : 0];
        next.width = (tenths(next.width) + tenths(gone.width)) / 10;
      }
      if (!fixedBands.some(n => d.bands[n]) && !d.bands.detail) d.bands.document_header = {height: 30, elements: []};
    });
  // ---- the clipboard: elements of the template, kept for this session (no data, no storage) ----
  let clip = null;
  function picked() {
    const sel = canvas.selection();
    return is2(config)
      ? sel.map(k => elementOf(config, k)).filter(h => h && h.e.type !== 'table')
      : sel.map(k => config.elements.find(e => e.id === k)).filter(Boolean);
  }
  function clipCopy() {
    if (!config || !result) return false;
    const hits = picked();
    if (!hits.length) {
      status('没有可复制的项目：请先选择元素（明细表不能复制）。');
      return false;
    }
    clip = {two: is2(config), items: hits.map(h => (is2(config) ? {band: h.band, e: clone(h.e)} : {e: clone(h)}))};
    status('已复制 ' + hits.length + ' 项（模板内剪贴板，只在本次会话；不含数据）。');
    touch();
    return true;
  }
  function clipCut() {
    if (!clipCopy()) return false;
    const ids = picked().map(h => (is2(config) ? h.e.id : h.id));
    if (is2(config))
      edit2('剪切', d => {
        for (const id of ids) {
          const h = elementOf(d, id);
          d.bands[h.band].elements.splice(d.bands[h.band].elements.indexOf(h.e), 1);
        }
      });
    else action(() => apply({...config, elements: config.elements.filter(e => !ids.includes(e.id))}, '剪切'));
    return true;
  }
  // Each copy goes to the nearest free place of the current band (a 1.x copy: of the page), under the lowest free id.
  function clipPaste() {
    action(() => {
      if (!clip) throw Error('剪贴板是空的：先复制或剪切项目。');
      if (clip.two !== is2(config))
        throw Error(clip.two ? '新版模板里的组件不能粘贴到旧版模板。' : '旧版模板里的组件不能粘贴到新版模板。');
      const made = [];
      if (is2(config)) {
        const d = clone(config),
          name = currentBand(),
          band = d.bands[name];
        if (!band) throw Error('请先添加并选择一个带。');
        const H = tenths(band.height) / 10;
        for (const item of clip.items) {
          const e = clone(item.e),
            same = item.band === name;
          e.id = freeId(d);
          if (boxedType(e.type)) {
            const [w, h] = extentOf(e),
              at = nearestSpot(band, w, h, same ? {x: e.x, y: e.y} : {x: 0, y: 0});
            e.x = at.x;
            e.y = at.y;
          } else if (e.type === 'rect') {
            const x = same ? Math.min(190 - e.width, e.x + 2) : 0,
              y = same ? Math.min(Math.max(0, H - e.height), e.y + 2) : 0;
            e.x = x;
            e.y = y;
          } else if (e.type === 'line') {
            const w = Math.abs(e.x2 - e.x1),
              h = Math.abs(e.y2 - e.y1),
              x0 = Math.min(e.x1, e.x2),
              y0 = Math.min(e.y1, e.y2),
              nx = same ? Math.min(190 - w, x0 + 2) : 0,
              ny = same ? Math.min(Math.max(0, H - h), y0 + 2) : 0;
            e.x1 += nx - x0;
            e.x2 += nx - x0;
            e.y1 += ny - y0;
            e.y2 += ny - y0;
          }
          band.elements.push(e);
          made.push(e.id);
        }
        upgrade(d);
        apply(d, '粘贴');
        lastBand = name;
        canvas.select(made);
        return;
      }
      const d = clone(config);
      for (const item of clip.items) {
        const used = new Set(d.elements.map(e => e.id));
        let n = 1;
        while (used.has('n' + n)) n++;
        if (n > 24) throw Error('最多24个文本框。');
        const e = {...clone(item.e), id: 'n' + n},
          h = tenths(e.height),
          taken = [
            ...d.elements.map(o => [o.x, o.y, o.width, o.height]),
            ...(d.table ? [[d.table.x, d.table.y, d.table.width, d.table.height]] : []),
          ];
        const cand = [];
        for (let y = 250; y + h <= 2700; y++)
          if (
            !taken.some(
              t =>
                tenths(e.x) < tenths(t[0]) + tenths(t[2]) &&
                tenths(t[0]) < tenths(e.x) + tenths(e.width) &&
                y < tenths(t[1]) + tenths(t[3]) &&
                tenths(t[1]) < y + h
            )
          )
            cand.push(y);
        cand.sort((a, b) => Math.abs(a - tenths(item.e.y)) - Math.abs(b - tenths(item.e.y)) || a - b);
        let placed = false,
          failure = '';
        for (const y of cand.slice(0, 40)) {
          e.y = y / 10;
          const probe = clone({...d, elements: [...d.elements, e]});
          failure = test(canvas.ops.settle(probe));
          if (!failure) {
            placed = true;
            break;
          }
        }
        if (!placed) throw Error(failure || '页面上没有放得下副本的空位。');
        d.elements.push(e);
        made.push(e.id);
      }
      apply(canvas.ops.settle(d), '粘贴');
      canvas.select(made);
    });
  }
  // ---- the format painter: font size, alignment, bold and wrap of the selected text, to the next element clicked; one shot ----
  let painter = null;
  function painterStart() {
    if (painter) {
      painter = null;
      touch();
      status('格式刷已取消。');
      return false;
    }
    const hits = picked();
    const text = hits.length === 1 ? (is2(config) ? (hits[0].e.type === 'text' ? hits[0].e : null) : hits[0]) : null;
    if (!text) {
      status('格式刷需要先选择一个文本元素。');
      touch();
      return false;
    }
    painter = {from: text.id, font_size: text.font_size, align: text.align, bold: text.bold, wrap: text.wrap};
    touch();
    status('格式刷：点击要套用格式的文本（字号、对齐' + (is2(config) ? '、粗体、换行' : '') + '），只用一次。');
    return true;
  }
  function painterTarget() {
    const sel = canvas.selection();
    if (!painter || !config || sel.length !== 1 || sel[0] === painter.from) return;
    const p = painter,
      id = sel[0];
    painter = null;
    const set = x => {
      x.font_size = p.font_size;
      x.align = p.align;
      if (is2(config)) {
        x.bold = p.bold;
        if (x.source === 'literal' || x.source === 'field') x.wrap = p.wrap;
      }
    };
    if (is2(config)) {
      const hit = elementOf(config, id);
      if (!hit || hit.e.type !== 'text') {
        status('格式刷只作用于文本元素；已取消。');
        return;
      }
      edit2('格式刷', d => set(elementOf(d, id).e));
    } else {
      const e = config.elements.find(v => v.id === id);
      if (!e) {
        status('格式刷只作用于文本框；已取消。');
        return;
      }
      action(() => {
        const d = clone(config);
        set(d.elements.find(v => v.id === id));
        apply(d, '格式刷');
      });
    }
  }
  // The text styles of the resources panel: a size (and weight) or an alignment, for the selected texts.
  function styleSelected(patch) {
    const ids = picked().map(h => (is2(config) ? h.e.id : h.id));
    if (!ids.length) {
      status('请先选择文本元素。');
      return;
    }
    if (is2(config))
      edit2('文字样式', d => {
        for (const id of ids) {
          const e = elementOf(d, id).e;
          if (e.type !== 'text') continue;
          if (patch.font_size) e.font_size = patch.font_size;
          if (patch.bold !== undefined) e.bold = patch.bold;
          if (patch.align) e.align = patch.align;
        }
      });
    else
      action(() => {
        const d = clone(config);
        for (const id of ids) {
          const e = d.elements.find(v => v.id === id);
          if (patch.font_size) e.font_size = patch.font_size;
          if (patch.align) e.align = patch.align;
        }
        apply(d, '文字样式');
      });
  }
  // ---- versions, publication and the template list ----
  let latest = 0,
    versionCache = new Map(),
    chooserRows = [],
    pages = 1,
    previewed = false;
  function loadVersions(then) {
    action(() => {
      if (!own()) throw Error('请先保存或打开当前数据集的模板。');
      listServer(values => {
        const mine = values.find(v => v.id === saved.id);
        latest = mine ? mine.version : saved.version;
        readRelease(() => {
          touch();
          if (then) then();
        });
      });
    });
  }
  function fetchVersion(n, then) {
    action(() => {
      const id = savedID();
      if (versionCache.has(id + ':' + n)) {
        then(versionCache.get(id + ':' + n));
        return;
      }
      ports.exchange(
        window.reportingTemplateSpace.path('/document-templates/') + id + '?version=' + n,
        undefined,
        v => {
          serverEntry(v, id, n);
          versionCache.set(id + ':' + n, v);
          setTimeout(() => then(v), 0);
        },
        '模板版本'
      );
    });
  }
  // The saved version goes into the editor as an unsaved change (one undo step); the published pointer does not move and nothing is saved.
  function restoreVersion(n) {
    fetchVersion(n, v =>
      action(() => {
        apply(v.config, '恢复到版本 v' + n);
        status('已打开 v' + n + '，是未保存的修改；保存会成为下一个版本，当前发布不变。');
      })
    );
  }
  // The templates of this identity with what the chooser shows: the latest version's name and data set, the published version.
  function loadChooser(then) {
    chooserRows = [];
    listServer(values => {
      const rows = values.map(v => ({
        id: v.id,
        versions: v.version,
        name: '',
        binding: null,
        published: 0,
        known: false,
      }));
      chooserRows = rows;
      touch();
      const step = i => {
        if (i >= rows.length) {
          touch();
          if (then) then();
          return;
        }
        const row = rows[i];
        action(() =>
          ports.exchange(
            window.reportingTemplateSpace.path('/document-templates/') + row.id + '?version=' + row.versions,
            undefined,
            v => {
              const c = v && v.config;
              if (
                v &&
                v.id === row.id &&
                c &&
                typeof c === 'object' &&
                keys(c.binding, ['integration_id', 'dataset']) &&
                (c.name === undefined || nameOk(c.name))
              ) {
                row.name = c.name || '';
                row.binding = {
                  integration_id: c.binding.integration_id,
                  dataset: {id: c.binding.dataset.id, version: c.binding.dataset.version},
                };
                row.known = true;
              }
              setTimeout(
                () =>
                  action(() =>
                    ports.exchange(
                      window.reportingTemplateSpace.path('/document-templates/') + row.id + '/release',
                      undefined,
                      r => {
                        if (
                          r &&
                          Number.isSafeInteger(r.published_version) &&
                          r.published_version >= 0 &&
                          r.published_version <= 20
                        )
                          row.published = r.published_version;
                        touch();
                        setTimeout(() => step(i + 1), 0);
                      },
                      '模板发布状态'
                    )
                  ),
                0
              );
            },
            '模板'
          )
        );
      };
      step(0);
    });
  }
  // ---- what the studio reads ----
  function sampleJSON() {
    if (!result) return null;
    const rows = result.rows.slice(0, 100).map(r => Object.fromEntries(result.columns.map((c, i) => [c.id, r[i]])));
    return {
      kind: 'snapshot_sample',
      dataset: query ? {id: query.dataset.id, version: query.dataset.version} : null,
      columns: result.columns.map(c => ({id: c.id, label: c.label, type: c.type})),
      row_count: result.rows.length,
      rows,
    };
  }
  // What the template centre (library.js, S06-B part 3) needs of the studio: whether a data set is open, its binding and columns, a blank
  // schema 2.0 template on a page preset, the JSON import, and opening a saved version. It validates nothing the studio does not.
  const bridge = {
    ready: () => !!result && !!query && ports.active(),
    nameOk,
    // Whether a template that people fill in is open: it needs no data (app.js).
    filling: () => filling,
    turn,
    binding: () => (query ? binding() : null),
    columns: () => (result ? result.columns.map(c => ({id: c.id, label: c.label, type: c.type})) : []),
    blank(name, preset) {
      if (!result || !query) throw Error('请先查询数据。');
      if (name !== undefined && !nameOk(name)) throw Error(NAME_RULE);
      const pre = presetById(preset || 'a4');
      if (!pre) throw Error('页面预设无效。');
      if (filling) {
        const d = fill.starter(name, pre);
        validate(d);
        return d;
      }
      const total = Math.round((pre.width - 2 * pre.left) * 10),
        n = Math.min(result.columns.length, total >= 1500 ? 6 : total >= 1000 ? 4 : 2);
      if (n < 1) throw Error('当前数据集没有可用字段。');
      const each = Math.floor(total / n),
        table = {
          id: 'e1',
          type: 'table',
          x: 0,
          width: total / 10,
          font_size: 10,
          columns: result.columns
            .slice(0, n)
            .map((c, k) => ({field: c.id, width: (k === n - 1 ? total - each * (n - 1) : each) / 10})),
        };
      const d = {
        schema_version: '2.0',
        kind: 'document',
        ...(name !== undefined ? {name} : {}),
        binding: binding(),
        ...(pre.id === 'a4' ? {} : {page: {preset: pre.id}}),
        bands: {detail: {elements: [table]}},
      };
      validate(d);
      return d;
    },
    importJSON(text) {
      try {
        if (!ports.active() || !result) throw Error('请先查询数据并等待操作结束。');
        if (new TextEncoder().encode(text).length > 65536) throw Error('模板超过64KiB。');
        const d = JSON.parse(text);
        validate(d);
        replaceTemplate(d);
        return {ok: true};
      } catch (e) {
        return {ok: false, message: e instanceof SyntaxError ? '不是有效的 JSON。' : e.message};
      }
    },
    openServer,
    // The template on the canvas when it holds edits that are nowhere else: {name, binding}, or null. A template that was never saved
    // counts once somebody has changed it.
    unsaved: () =>
      config && (dirty() || (!own() && past.length)) ? {name: titleText() || '未命名', binding: config.binding} : null,
  };
  const api = {
    named: dataset =>
      fill && dataset.id === fill.BINDING.dataset.id && filling
        ? '不用数据源'
        : ports.named
          ? ports.named(dataset)
          : dataset.id,
    canvas,
    bandLabels,
    nameOk,
    NAME_RULE,
    touch,
    library: ports.library,
    cachedVersion: n => {
      const v = saved && versionCache.get(saved.id + ':' + n);
      return v
        ? {
            count: countOf(v.config),
            dataset: api.named(v.config.binding.dataset) + ' v' + v.config.binding.dataset.version,
            schema: 'schema ' + v.config.schema_version,
          }
        : null;
    },
    state() {
      return {
        ready: !!config && !!result && !!query,
        filling,
        config,
        result,
        query,
        saved: own() ? saved : null,
        release,
        pointer: pointer(),
        dirty: dirty(),
        badge: badge(),
        slot: slot(),
        name: titleText(),
        named: !!config?.name,
        count: countOf(config),
        issues: issues(),
        checks,
        snapshot: snapshot(),
        pages,
        previewed,
        previews: ports.previews(),
        issuance: ports.issuance(),
        active: ports.active(),
        clip: !!clip,
        painter: !!painter,
        undo: past.length,
        redo: future.length,
        refusal: lastRefusal,
        latest,
        chooser: chooserRows,
        serverList,
        bands: is2(config) ? fixedNames() : [],
        schema: config ? config.schema_version : '',
        table: !!config && (is2(config) || !!config.table),
      };
    },
    insert,
    insertField,
    // The fields of a template that people fill in (studio.js asks for them): each change is one step to undo. '' or why it was refused.
    fields: {
      list: () => (filling && config ? clone(config.fields) : []),
      uses: id => usesOf(config, id),
      put: putField,
      move: moveField,
      drop: dropField,
    },
    fill: ports.fill ? () => (own() ? ports.fill(saved.id, window.reportingTemplateSpace.get()) : null) : null,
    rename,
    pdfPages(n) {
      pages = n;
      previewed = true;
      touch();
    },
    clipboard: {copy: clipCopy, cut: clipCut, paste: clipPaste},
    painter: {toggle: painterStart},
    styleSelected,
    loadVersions,
    fetchVersion,
    restoreVersion,
    loadChooser,
    readRelease,
    listServer,
    previewVersion: n => action(() => previewSaved(n)),
    publish: (n, conflict) => changeRelease('publish', n, conflict),
    // 保存并发布 (S07-B): a save that calls back once the server has the version, so the studio can read the release and publish it in one go.
    save: then => saveServer(false, then),
    withdraw: () => changeRelease('withdraw'),
    validateNow() {
      const list = issues();
      status(
        list.length
          ? '版式检查未通过：' + list[0].detail
          : '版式检查通过：模板符合当前数据集的全部规则；边界样本与 PDF 预览另行检查。'
      );
      touch();
      return list;
    },
    sample: sampleJSON,
    // The bands (a 1.x template: the boxes and the table) with their elements in reading order: top to bottom, then left to right.
    elementsOf: () => {
      if (!config) return [];
      const top = e => (e.type === 'line' ? Math.min(e.y1, e.y2) : e.y),
        left = e => (e.type === 'line' ? Math.min(e.x1, e.x2) : e.x),
        order = (x, y) => top(x) - top(y) || left(x) - left(y);
      const row = e => ({key: e.id, type: e.type || 'text', source: e.source, text: e.text, field: e.field});
      if (is2(config))
        return bandNames
          .filter(n => config.bands[n])
          .map(n => ({band: n, items: [...config.bands[n].elements].sort(order).map(row)}));
      return [
        {band: 'elements', items: [...config.elements].sort(order).map(row)},
        ...(config.table ? [{band: 'table', items: [{key: 'table', type: 'table'}]}] : []),
      ];
    },
    labels: labelsOf,
    // S09-G (ADR 0014 decision 12): in the console, 正式出具 is a page of its own; the studio's ribbon item leads there with the template that is
    // open preselected, in the space the studio works in (S12-C). The embed page has no pages and keeps the dialog: the port is absent there.
    issuePage: ports.issuePage
      ? () => ports.issuePage(saved && saved.id ? saved.id : '', window.reportingTemplateSpace.get())
      : null,
  };
  function clear(logout = false) {
    past = [];
    future = [];
    conversion = [];
    $('doc2-panel').hidden = true;
    for (const id of ['doc-panel-elements', 'doc-panel-table', 'doc-panel-background', 'doc-panel-print'])
      $(id).hidden = false;
    $('doc-convert').hidden = true;
    $('doc-convert-status').textContent = '尚无打开的模板。';
    $('doc-convert-notes').replaceChildren();
    for (const id of [
      'doc2-group',
      'doc2-bands',
      'doc2-table',
      'doc2-props',
      'doc2-add-band',
      'doc2-field',
      'doc2-col-field',
    ])
      $(id).replaceChildren();
    scope = '';
    checks = null;
    $('doc-check-body').replaceChildren();
    $('doc-check-wrap').hidden = true;
    $('doc-check-status').textContent = '检查样本：用当前模板试排第一行、最后一行与各字段最长、最短的行，不生成 PDF。';
    $('doc-check').hidden = true;
    canvas.clear();
    backgrounds = [];
    $('doc-background-file').value = '';
    $('doc-background-listing').replaceChildren();
    images = [];
    imageUrls = new Map();
    imagesAsked = false;
    $('doc-image-file').value = '';
    $('doc2-image-listing').replaceChildren();
    $('doc-image-status').textContent = '尚无打开的模板。';
    $('doc-background-status').textContent = '尚无打开的模板。';
    $('doc-pdf').hidden = $('doc-saved-pdf').hidden = true;
    $('doc-issue').hidden = true;
    $('doc-issues-body').replaceChildren();
    $('doc-issues-wrap').hidden = true;
    $('doc-issue-status').textContent = '正式出具需要已发布的模板、数据与行号。';
    resetRelease();
    result = null;
    query = null;
    if (logout) {
      config = null;
      saved = null;
    }
    $('doc-print-mode').value = 'full';
    $('doc-offset-x').value = '0';
    $('doc-offset-y').value = '0';
    $('doc-print-status').textContent = '尚无打开的模板。';
    $('doc-server-listing').replaceChildren();
    $('doc-server-version').value = '1';
    $('doc-server-status').textContent = '查询数据后可以打开和保存模板。';
    $('doc-elements').replaceChildren();
    $('doc-field').replaceChildren();
    $('doc-table-columns').replaceChildren();
    $('doc-table-status').textContent = '无明细表。';
    $('doc-json').value = '';
    $('doc-text').value = '';
    $('doc-row').value = '1';
    $('doc-status').textContent = '先查询数据，再生成 PDF。';
    clip = null;
    painter = null;
    versionCache = new Map();
    chooserRows = [];
    latest = 0;
    serverList = [];
    pages = 1;
    previewed = false;
    if (studio) studio.reset(logout);
  }
  // The options of the lists of fields: of the dataset on show, or of the template's own.
  function fieldOptions() {
    const option = (id, list, text) =>
      $(id).replaceChildren(
        ...list.map(c => {
          const o = node('option', text(c));
          o.value = c.id;
          return o;
        })
      );
    option('doc-field', result.columns, c => c.label);
    option('doc-table-columns', result.columns, c => c.label);
    option('doc2-field', bandColumns(), optionText);
  }
  function refresh(value, q) {
    resetRelease();
    result = value;
    query = q;
    images = [];
    imageUrls = new Map();
    imagesAsked = false;
    $('doc2-image-listing').replaceChildren();
    $('doc-image-status').textContent = '图片按需读取：模板含图片时自动读取，也可点“读取私有图片”。';
    if (saved && !sameBinding(saved.config)) saved = null;
    $('doc-server-status').textContent = saved
      ? '正在编辑模板 ' + saved.id + ' · 版本 ' + saved.version
      : '还没有保存。';
    const key = JSON.stringify([q, snapshot()]);
    if (key !== scope) {
      past = [];
      future = [];
      scope = key;
      pages = 1;
      previewed = false;
    }
    try {
      if (!filling) validate(config);
    } catch {
      past = [];
      future = [];
      conversion = [];
      config = {
        schema_version: '1.0',
        kind: 'document',
        binding: binding(),
        elements: [
          {
            id: 'n1',
            source: 'literal',
            field: '',
            text: 'Document preview',
            x: 10,
            y: 25,
            width: 190,
            height: 12,
            font_size: 18,
            align: 'left',
          },
        ],
      };
    }
    fieldOptions();
    render();
    $('doc-pdf').hidden = $('doc-saved-pdf').hidden = !ports.previews();
    $('doc-check').hidden = filling || !ports.previews();
    $('doc-issue').hidden = filling || !ports.issuance();
    $('doc-status').textContent = ports.previews()
      ? '单页文本模板；填写要预览的行号后生成 PDF。'
      : '单页文本模板；这里没有启用 PDF，不能预览。';
    touch();
  }
  // Between a template of a dataset and one that people fill in: what was open is left (app.js asked about its changes), and the data that was
  // on show is there again afterwards.
  function turn(binding) {
    const to = filledIn({binding});
    if (to === filling) return;
    past = [];
    future = [];
    conversion = [];
    saved = null;
    config = null;
    clip = null;
    versionCache = new Map();
    showChecks(null);
    canvas.reset();
    const back = aside;
    filling = to;
    aside = to && result ? {value: result, query} : null;
    if (to) {
      const own = fill.data([]);
      refresh(own.result, own.query);
    } else if (back) refresh(back.value, back.query);
    else clear();
  }
  studio = window.createReportingStudio ? window.createReportingStudio(api) : null;
  return {
    openServer,
    bridge,
    // The register's checks and rows, shared with the issue page (S09-G): what the dialog shows and what the page shows are one rendering.
    issueRecords: {check: checkIssues, rows: issueRows, reason: issueReason},
    pdfPages: n => api.pdfPages(n),
    clear(logout = false) {
      // The data that was on show is gone; a template that people fill in is not made of it.
      if (filling && !logout) {
        aside = null;
        return;
      }
      filling = false;
      aside = null;
      clear(logout);
    },
    refresh(value, q) {
      // A template that people fill in goes on without the data that was read for something else.
      if (filling) aside = {value, query: q};
      else refresh(value, q);
    },
  };
};
