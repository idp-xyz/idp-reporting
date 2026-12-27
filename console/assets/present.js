'use strict';
// The table report's presentation on screen (S23-B, docs/ADR_0024_TABLE_REPORT_FORMATTING.md decision 5): the console's copy of the
// server's presentation step (export/present) and of the layout rules (layouts.Validate and Check), so that the table view shows what the
// exports print and the designer refuses what the server refuses, in step with it. It changes how the frozen values are shown and never
// which values: a format groups the digits, signs a negative or shows a zero as a dash and changes no digit; a subtotal is the exact
// decimal sum of the frozen strings (scaled integers, BigInt: no JavaScript number ever holds a value); a mark colours a cell and hides,
// changes or adds nothing. An instant (S26-C, ADR 0028 decision 2) is shown as the local time of the dataset's timezone, which its header
// names, as the server's reporting.Clock shows it; the filters' and the dashboard's scripts show theirs through the same clock. It writes no
// DOM, loads nothing and stores nothing: app.js renders what build() returns.
window.reportingPresent = (function () {
  const EXACT = /^-?(0|[1-9][0-9]*)(\.[0-9]+)?$/;
  const isExact = v => typeof v === 'string' && EXACT.test(v);
  const numericType = t => t === 'decimal' || t === 'integer';
  // The words of a layout (reporting/presentation.go).
  const ALIGNS = ['left', 'center', 'right'],
    NEGATIVES = ['minus', 'parentheses'],
    ZEROS = ['digits', 'dash'],
    ORDERED = ['lt', 'le', 'gt', 'ge'],
    EQUALITY = ['eq', 'ne'],
    INSTANTS = ['second', 'minute', 'date'],
    MARKS = ['good', 'warn', 'bad', 'note'],
    DASH = '—';
  const DEFAULT_FORMAT = {grouping: true, negative: 'minus', zero: 'digits'},
    PLAIN_FORMAT = {grouping: false, negative: 'minus', zero: 'digits'};
  const LIMITS = {columns: 100, marks: 8, title: 120, footnote: 400, label: 64, value: 128, bytes: 65536};
  // The closed palette of mark colours (export/present.Palette): light tints under which near-black text stays legible, the same on screen
  // (styles.css .mark-* carries them), in the PDF and in the workbook.
  const PALETTE = {good: 'D9EAD3', warn: 'FFF2CC', bad: 'F4CCCC', note: 'CFE2F3'};
  // A printable literal of at most max characters: valid text without control characters (reporting.Literal).
  function literal(s, max) {
    if (typeof s !== 'string' || [...s].length > max) return false;
    for (const ch of s) {
      const c = ch.codePointAt(0);
      if (c < 32 || c === 0x7f || c === 0xfffe || c === 0xffff) return false;
    }
    return true;
  }
  // groupDigits puts thousands separators into the integer part of an exact decimal string; it changes no digit.
  function groupDigits(v) {
    let sign = '',
      rest = v;
    if (rest.startsWith('-')) {
      sign = '-';
      rest = rest.slice(1);
    }
    const dot = rest.indexOf('.'),
      whole = dot < 0 ? rest : rest.slice(0, dot),
      frac = dot < 0 ? '' : rest.slice(dot);
    let out = '';
    for (let i = 0; i < whole.length; i++) {
      if (i > 0 && (whole.length - i) % 3 === 0) out += ',';
      out += whole[i];
    }
    return sign + out + frac;
  }
  // format shows an exact decimal or integer string as the format says (export/present.Format): grouping, a minus sign or parentheses
  // for a negative, the digits or a dash for a zero. A string that is not an exact number is returned as it is.
  function format(v, f) {
    if (!isExact(v)) return v;
    let sign = '',
      rest = v;
    if (rest.startsWith('-')) {
      sign = '-';
      rest = rest.slice(1);
    }
    if (f.zero === 'dash' && /^[0.]*$/.test(rest)) return DASH;
    if (f.grouping) rest = groupDigits(rest);
    if (sign && f.negative === 'parentheses') return '(' + rest + ')';
    return sign + rest;
  }
  // scaled is an exact decimal string as a BigInt with frac fraction digits.
  function scaled(v, frac) {
    const neg = v.startsWith('-'),
      body = neg ? v.slice(1) : v,
      dot = body.indexOf('.'),
      whole = dot < 0 ? body : body.slice(0, dot),
      f = (dot < 0 ? '' : body.slice(dot + 1)).padEnd(frac, '0');
    const n = BigInt(whole + f);
    return neg ? -n : n;
  }
  const fracOf = v => {
    const dot = v.indexOf('.');
    return dot < 0 ? 0 : v.length - dot - 1;
  };
  // sum is the exact decimal sum of exact decimal strings (an absent value, null, is the caller's to leave out), scaled to the longest fraction seen or the column's declared scale
  // (export/present.Sum: the document tables' rule, one implementation in each place). A string that is not an exact number throws.
  function sum(values, scale) {
    let frac = 0;
    for (const v of values) {
      if (!isExact(v)) throw new Error('not an exact number: ' + v);
      frac = Math.max(frac, fracOf(v));
    }
    let total = 0n;
    for (const v of values) total += scaled(v, frac);
    const out = Math.max(frac, scale || 0);
    if (out > frac) total *= 10n ** BigInt(out - frac);
    const neg = total < 0n;
    let digits = (neg ? -total : total).toString();
    if (out > 0) {
      digits = digits.padStart(out + 1, '0');
      digits = digits.slice(0, -out) + '.' + digits.slice(-out);
    }
    return (neg ? '-' : '') + digits;
  }
  // compare compares two exact decimal strings numerically: -1, 0 or 1; anything else throws.
  function compare(a, b) {
    if (!isExact(a) || !isExact(b)) throw new Error('a comparison of something that is not an exact number');
    const frac = Math.max(fracOf(a), fracOf(b)),
      x = scaled(a, frac),
      y = scaled(b, frac);
    return x < y ? -1 : x > y ? 1 : 0;
  }
  // holds says whether a mark's relation holds for a value (export/present.Holds): an exact decimal comparison on a numeric column, an exact
  // string comparison or emptiness on any other. For an absent value (null, S26-B) 为空 holds on a column of any type, and no other relation.
  function holds(mark, v, numeric) {
    if (v === null) return mark.when === 'blank';
    if (numeric) {
      if (mark.when === 'blank') return false;
      const c = compare(v, mark.value);
      switch (mark.when) {
        case 'lt':
          return c < 0;
        case 'le':
          return c <= 0;
        case 'gt':
          return c > 0;
        case 'ge':
          return c >= 0;
        case 'eq':
          return c === 0;
        case 'ne':
          return c !== 0;
      }
      return false;
    }
    switch (mark.when) {
      case 'eq':
        return v === mark.value;
      case 'ne':
        return v !== mark.value;
      case 'blank':
        return v === '';
    }
    return false;
  }
  // ---- instants (S26-C, reporting/instant.go) -----------------------------------------------------------------------------------------
  // An instant is YYYY-MM-DDTHH:MM:SSZ: UTC, whole seconds, twenty characters, years 0001 to 9999.
  const INSTANT = /^(\d{4})-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/;
  const SECOND = 1000,
    HOUR = 3600 * SECOND;
  const two = n => String(n).padStart(2, '0');
  // The milliseconds of a calendar time read as UTC; null for one the calendar does not have (30 February, 24:00).
  function utc(y, m, d, h, i, s) {
    const t = new Date(0);
    t.setUTCFullYear(y, m - 1, d);
    t.setUTCHours(h, i, s, 0);
    const same =
      t.getUTCFullYear() === y &&
      t.getUTCMonth() === m - 1 &&
      t.getUTCDate() === d &&
      t.getUTCHours() === h &&
      t.getUTCMinutes() === i &&
      t.getUTCSeconds() === s;
    return same ? t.getTime() : null;
  }
  const FIRST = utc(1, 1, 1, 0, 0, 0),
    LAST = utc(9999, 12, 31, 23, 59, 59);
  function instantMs(v) {
    if (typeof v !== 'string' || !INSTANT.test(v) || v.startsWith('0000')) return null;
    return utc(...v.slice(0, -1).split(/[-T:]/).map(Number));
  }
  const isInstant = v => instantMs(v) !== null;
  const calendar = t =>
    String(t.getUTCFullYear()).padStart(4, '0') + '-' + two(t.getUTCMonth() + 1) + '-' + two(t.getUTCDate());
  const minutes = t => two(t.getUTCHours()) + ':' + two(t.getUTCMinutes());
  const canonicalInstant = ms => {
    const t = new Date(ms);
    return calendar(t) + 'T' + minutes(t) + ':' + two(t.getUTCSeconds()) + 'Z';
  };
  const signed = offset => {
    const abs = Math.abs(offset) / SECOND,
      rest = abs % 60;
    return (
      (offset < 0 ? '-' : '+') +
      two(Math.floor(abs / 3600)) +
      ':' +
      two(Math.floor(abs / 60) % 60) +
      (rest ? ':' + two(rest) : '')
    );
  };
  const clocks = new Map();
  // clock shows instants as the local time of a timezone, and reads a local time as the instant it is. A zone the browser does not have
  // (or a query whose zone is not known) is shown in UTC, and says so: never in the machine's own time.
  function clock(zone) {
    const name = typeof zone === 'string' && zone && zone !== 'Local' ? zone : 'UTC';
    if (clocks.has(name)) return clocks.get(name);
    let parts;
    try {
      parts = new Intl.DateTimeFormat('en-US', {
        timeZone: name,
        calendar: 'gregory',
        numberingSystem: 'latn',
        hourCycle: 'h23',
        era: 'short',
        year: 'numeric',
        month: 'numeric',
        day: 'numeric',
        hour: 'numeric',
        minute: 'numeric',
        second: 'numeric',
      });
    } catch (_) {
      const fallback = clock('UTC');
      clocks.set(name, fallback);
      return fallback;
    }
    // The zone's offset from UTC at an instant, in milliseconds.
    function offsetAt(ms) {
      const p = {};
      for (const {type, value} of parts.formatToParts(new Date(ms))) p[type] = value;
      const year = p.era === 'BC' ? 1 - Number(p.year) : Number(p.year);
      const wall = new Date(0);
      wall.setUTCFullYear(year, Number(p.month) - 1, Number(p.day));
      wall.setUTCHours(Number(p.hour), Number(p.minute), Number(p.second), 0);
      return wall.getTime() - ms;
    }
    // The instants a local time (as if it were UTC) is: none when the clocks skip it, two when they show it twice, the earlier first.
    // The offsets in force a day and more before and after are the only ones it can have.
    function instantsOf(wall) {
      const found = [];
      for (const offset of new Set([offsetAt(wall - 26 * HOUR), offsetAt(wall + 26 * HOUR)]))
        if (offsetAt(wall - offset) === offset) found.push(wall - offset);
      return found.sort((a, b) => a - b);
    }
    const self = {
      zone: name,
      label: label => label + '（' + name + '）',
      // `2026-12-24 15:30:00`, `2026-12-24 15:30` or `2026-12-24`; a local time the clocks show twice is followed by its offset. A text
      // that is no instant is shown as it is.
      show(v, form) {
        const ms = instantMs(v);
        if (ms === null) return v;
        const offset = offsetAt(ms),
          wall = ms + offset,
          t = new Date(wall);
        if (form === 'date') return calendar(t);
        const twice = instantsOf(wall).length > 1 ? signed(offset) : '';
        return calendar(t) + ' ' + minutes(t) + (form === 'minute' ? '' : ':' + two(t.getUTCSeconds())) + twice;
      },
      // A local time as a person writes it, `2026-12-24 15:30` with or without seconds, with a T for the space (a date and time field's
      // value), and with an offset or a Z when it has one: {value: the instant}, with twice: true when the clocks show the time twice and
      // no offset said which (the earlier is taken); or {why: 'form' | 'skipped' | 'range'}.
      read(text) {
        const m =
          /^(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2})(?::(\d{2}))?(?:\s*(Z|[+-]\d{2}:\d{2}(?::\d{2})?))?$/.exec(
            String(text).trim()
          );
        const wall = m && Number(m[1]) ? utc(...m.slice(1, 7).map(s => Number(s || 0))) : null;
        if (wall === null) return {why: 'form'};
        let ms,
          twice = false;
        if (m[7]) {
          const [h, i, s] = m[7] === 'Z' ? [0, 0, 0] : m[7].slice(1).split(':').map(Number);
          if (h > 23 || i > 59 || s > 59) return {why: 'form'};
          ms = wall - (m[7][0] === '-' ? -1 : 1) * (h * HOUR + i * 60 * SECOND + (s || 0) * SECOND);
        } else {
          const found = instantsOf(wall);
          if (!found.length) return {why: 'skipped'};
          ms = found[0];
          twice = found.length > 1;
        }
        if (ms < FIRST || ms > LAST) return {why: 'range'};
        return {value: canonicalInstant(ms), twice};
      },
    };
    clocks.set(name, self);
    return self;
  }
  // said is a value of a column as a person reads it outside a table: an instant in the clock's time, any other text as it is.
  const said = (v, column, zone) => (column && column.type === 'datetime' && v !== null ? clock(zone).show(v) : v);
  // titled is a column's label where its values are shown: an instant's names the timezone.
  const titled = (label, column, zone) => (column && column.type === 'datetime' ? clock(zone).label(label) : label);
  // A column's own header: its label with its currency or unit, or with the timezone its instants are shown in.
  const headerOf = (column, zone) =>
    titled(column.label, column, zone) +
    (column.currency ? ' (' + column.currency + ')' : column.unit ? ' (' + column.unit + ')' : '');
  // A metric is a numeric column among the query's metrics. It is summed, in a subtotal or in the whole of a pie, only when its source
  // declares that it may be (S26-C, ADR 0028 decision 3): the console adds nothing else.
  const metric = (column, query) =>
    numericType(column.type) && Array.isArray(query.metrics) && query.metrics.some(m => m && m.id === column.id);
  const summed = (column, query) => metric(column, query) && column.aggregation === 'sum';
  // The columns a catalogue or a result may have (reporting/validation.go validColumn, as far as the console relies on it).
  const validColumn = c =>
    !!c &&
    typeof c.id === 'string' &&
    typeof c.label === 'string' &&
    typeof c.type === 'string' &&
    (c.nullable === undefined || typeof c.nullable === 'boolean') &&
    (c.aggregation === undefined || c.aggregation === 'none' || (c.aggregation === 'sum' && numericType(c.type)));
  // effectiveFormat is how a numeric column shows its digits: its layout format, else grouped for a metric and plain for a dimension, as
  // the exports always printed them (export/present.Build).
  function effectiveFormat(column, entry, query) {
    if (entry && entry.format) return Object.assign({}, DEFAULT_FORMAT, entry.format);
    return metric(column, query) ? DEFAULT_FORMAT : PLAIN_FORMAT;
  }
  // uses11 says whether a layout uses anything schema 1.1 added: a layout that uses nothing is saved as 1.0, exactly as before S23-B.
  function uses11(layout) {
    return !!(
      layout.title ||
      layout.footnote ||
      layout.subtotals ||
      (layout.marks && layout.marks.length) ||
      layout.columns.some(c => c.label || c.format || c.align === 'center')
    );
  }
  const keysOf = (value, names) =>
    !!value && typeof value === 'object' && !Array.isArray(value) && Object.keys(value).every(k => names.includes(k));
  class Refusal extends Error {}
  const refuse = why => {
    throw new Refusal(why);
  };
  // validate holds a layout to the server's rules (layouts.Validate, then layouts.Check against the result's columns and the query's
  // dimensions): the shape, the 1.0 fence, the literals' bounds, a format on a numeric column only, a subtotal column that is a shown
  // dimension, marks that compare as their column's type allows. It throws a Refusal that names the rule, in the user's words; a shape
  // that is not a layout at all throws a plain Error (the caller's generic refusal). The binding is the caller's to check.
  function validate(layout, result, query) {
    if (!keysOf(layout, ['schema_version', 'binding', 'columns', 'title', 'footnote', 'subtotals', 'marks']))
      throw new Error('shape');
    if (!['1.0', '1.1'].includes(layout.schema_version)) throw new Error('schema');
    if (!Array.isArray(layout.columns) || !layout.columns.length || layout.columns.length > LIMITS.columns)
      throw new Error('columns');
    if (new Set(layout.columns.map(c => c && c.id)).size !== layout.columns.length) throw new Error('duplicate');
    const known = id => result.columns.find(c => c.id === id);
    for (const c of layout.columns) {
      if (!keysOf(c, ['id', 'align', 'label', 'format']) || typeof c.id !== 'string' || !known(c.id))
        throw new Error('column');
      if (!ALIGNS.includes(c.align)) throw new Error('align');
    }
    if (layout.schema_version === '1.0') {
      if (uses11(layout))
        refuse('1.0 版式没有标题、脚注、列标签、格式、居中、小计或标记规则：请把 schema_version 写成 1.1。');
      if ('title' in layout || 'footnote' in layout || 'subtotals' in layout || 'marks' in layout)
        throw new Error('1.0 keys');
      for (const c of layout.columns) if ('label' in c || 'format' in c) throw new Error('1.0 keys');
      return;
    }
    if (layout.title !== undefined && !literal(layout.title, LIMITS.title))
      refuse('标题最多 ' + LIMITS.title + ' 个字符，不能含控制字符。');
    if (layout.footnote !== undefined && !literal(layout.footnote, LIMITS.footnote))
      refuse('脚注最多 ' + LIMITS.footnote + ' 个字符，不能含控制字符。');
    for (const c of layout.columns) {
      const column = known(c.id);
      if (c.label !== undefined && !literal(c.label, LIMITS.label))
        refuse('列标签最多 ' + LIMITS.label + ' 个字符，不能含控制字符。');
      if (c.format !== undefined && column.type === 'datetime') {
        if (
          !keysOf(c.format, ['datetime']) ||
          (c.format.datetime !== undefined && !INSTANTS.includes(c.format.datetime))
        )
          refuse('日期时间列的格式只有 到秒、到分、只到日期 三种。');
      } else if (c.format !== undefined) {
        if (
          !keysOf(c.format, ['grouping', 'negative', 'zero']) ||
          (c.format.grouping !== undefined && typeof c.format.grouping !== 'boolean') ||
          (c.format.negative !== undefined && !NEGATIVES.includes(c.format.negative)) ||
          (c.format.zero !== undefined && !ZEROS.includes(c.format.zero))
        )
          refuse('格式只有 千分位（是/否）、负数（负号/括号）、零（数字/—）三项。');
        if (!numericType(column.type)) refuse('格式只能用于数值列：' + column.label + ' 不是数值列。');
      }
    }
    if (layout.subtotals !== undefined) {
      if (!keysOf(layout.subtotals, ['by']) || typeof layout.subtotals.by !== 'string') throw new Error('subtotals');
      const by = layout.columns.find(c => c.id === layout.subtotals.by);
      if (!by) refuse('小计列必须是表格样式里显示的列。');
      if (!Array.isArray(query.dimensions) || !query.dimensions.includes(layout.subtotals.by))
        refuse('小计列必须是维度列：' + known(by.id).label + ' 不是维度。');
    }
    if (layout.marks !== undefined) {
      if (!Array.isArray(layout.marks) || !layout.marks.length) throw new Error('marks');
      if (layout.marks.length > LIMITS.marks) refuse('标记规则最多 ' + LIMITS.marks + ' 条。');
      layout.marks.forEach((m, i) => {
        const n = '标记规则 ' + (i + 1) + '：';
        if (
          !keysOf(m, ['column', 'when', 'value', 'mark']) ||
          typeof m.column !== 'string' ||
          typeof m.when !== 'string'
        )
          throw new Error('mark');
        if (!layout.columns.some(c => c.id === m.column)) refuse(n + '列必须是表格样式里显示的列。');
        if (!MARKS.includes(m.mark)) refuse(n + '标记只有 好、注意、差、备注 四种。');
        if (m.value !== undefined && !literal(m.value, LIMITS.value))
          refuse(n + '值最多 ' + LIMITS.value + ' 个字符。');
        const column = known(m.column);
        if (m.when === 'blank' && column.nullable) {
          if (m.value !== undefined) refuse(n + '“为空”不带值，等于与不等于要带值。');
        } else if (numericType(column.type)) {
          if (![...ORDERED, ...EQUALITY].includes(m.when))
            refuse(n + '数值列的关系只有 小于、小于等于、大于、大于等于、等于、不等于。');
          if (!isExact(m.value)) refuse(n + '数值列比较的值必须是一个数（如 0、-12.50）。');
        } else {
          if (![...EQUALITY, 'blank'].includes(m.when)) refuse(n + '文本列的关系只有 等于、不等于、为空。');
          if (m.when === 'blank' ? m.value !== undefined : typeof m.value !== 'string')
            refuse(n + '“为空”不带值，等于与不等于要带值。');
        }
      });
    }
    if (new TextEncoder().encode(JSON.stringify(layout)).length > LIMITS.bytes) refuse('表格样式超过 64 KiB。');
  }
  // build presents a result through a layout (export/present.Build): the shown columns in the layout's order with their headers, alignments
  // and formats, the rows in print order (each subtotal group, by the exact strings of the subtotal column in the order of the groups' first
  // rows, followed by its subtotal row with the exact sum of each summed column and nothing for a metric that is not one: `unsummed`), and
  // the marks (the first rule in the layout's order that
  // holds colours the cell; a subtotal row is never marked). Every cell carries the exact string and the printed text; an absent value (null,
  // in a nullable column only) is an empty cell that says `absent`, is left out of a subtotal, and as the subtotal column's value makes a
  // group of its own, another than the empty text's; a subtotal whose values are all absent is empty, never a zero (ADR 0028 decision 1).
  function build(result, query, layout) {
    const index = new Map(result.columns.map((c, i) => [c.id, i]));
    const columns = layout.columns.map(entry => {
      const source = result.columns[index.get(entry.id)];
      const numeric = numericType(source.type);
      return {
        id: entry.id,
        index: index.get(entry.id),
        source,
        label: entry.label || '',
        header: entry.label ? titled(entry.label, source, query.timezone) : headerOf(source, query.timezone),
        align: entry.align,
        numeric,
        format: numeric ? effectiveFormat(source, entry, query) : null,
        instant: source.type === 'datetime' ? (entry.format && entry.format.datetime) || 'second' : '',
        metric: metric(source, query),
        summed: summed(source, query),
      };
    });
    const zone = columns.some(c => c.instant) ? clock(query.timezone) : null;
    const marks = new Map();
    for (const m of layout.marks || [])
      columns.forEach((c, k) => {
        if (c.id === m.column) marks.set(k, [...(marks.get(k) || []), m]);
      });
    const by = layout.subtotals ? index.get(layout.subtotals.by) : -1;
    const groups = [],
      position = new Map();
    result.rows.forEach((row, i) => {
      if (by < 0) {
        groups.push({key: '', rows: [i]});
        return;
      }
      const key = row[by];
      let g = position.get(key);
      if (!g) {
        g = {key, rows: []};
        position.set(key, g);
        groups.push(g);
      }
      g.rows.push(i);
    });
    const rows = [];
    for (const g of groups) {
      for (const i of g.rows) {
        const values = result.rows[i];
        rows.push({
          index: i,
          subtotal: false,
          group: g.key,
          cells: columns.map((c, k) => {
            const v = values[c.index];
            let mark = '';
            for (const m of marks.get(k) || [])
              if (holds(m, v, c.numeric)) {
                mark = m.mark;
                break;
              }
            if (v === null) return {exact: '', text: '', mark, absent: true};
            const text = c.instant ? zone.show(v, c.instant) : c.numeric && isExact(v) ? format(v, c.format) : v;
            return {exact: v, text, mark};
          }),
        });
      }
      if (by >= 0) {
        let labelled = false;
        rows.push({
          index: -1,
          subtotal: true,
          group: g.key,
          cells: columns.map(c => {
            if (c.summed) {
              const values = g.rows.map(i => result.rows[i][c.index]).filter(v => v !== null);
              if (!values.length) return {exact: '', text: '', mark: '', absent: true};
              const exact = sum(values, c.source.scale || 0);
              return {exact, text: format(exact, c.format), mark: ''};
            }
            if (c.metric) return {exact: '', text: '', mark: '', unsummed: true};
            if (!labelled) {
              labelled = true;
              return {exact: '', text: '小计', mark: ''};
            }
            return {exact: '', text: '', mark: ''};
          }),
        });
      }
    }
    return {
      title: layout.title || '',
      footnote: layout.footnote || '',
      columns,
      rows,
      subtotalBy: layout.subtotals ? layout.subtotals.by : '',
    };
  }
  return {
    isExact,
    numericType,
    literal,
    groupDigits,
    format,
    sum,
    compare,
    holds,
    isInstant,
    clock,
    said,
    titled,
    headerOf,
    validColumn,
    metric,
    summed,
    effectiveFormat,
    uses11,
    validate,
    build,
    Refusal,
    words: {
      aligns: ALIGNS,
      negatives: NEGATIVES,
      zeros: ZEROS,
      ordered: ORDERED,
      equality: EQUALITY,
      instants: INSTANTS,
      marks: MARKS,
      dash: DASH,
    },
    formats: {default: DEFAULT_FORMAT, plain: PLAIN_FORMAT},
    limits: LIMITS,
    palette: PALETTE,
  };
})();
