'use strict';
// The summaries of a frozen result on the page (S30-B, docs/ADR_0036_SUMMARIES.md): the rows in groups with exact sums, as the server adds
// them. This script asks for them, holds the answer to what was asked, and draws it: the table with its subtotals, or the cross-tab, and the
// chart above it. It adds nothing up itself but the slices of a pie that are too many to draw, and those exactly. The settings are one form,
// for whoever makes the report (report-editor.js) and for the reader who looks at their own rows in another way (reports.js); a dashboard's
// charts of groups are drawn here too (dashboard.js). It stores nothing.
//
// A summary is what the report says (reports.Grouped): {rows: [{field, by, label}], across, metrics: [{id, label, format}], count, order, top,
// chart, footnote}. dataset is what it is of: {columns, dimensions, metrics, timezone}.
window.reportingSummaries = (() => {
  const present = window.reportingPresent;
  const PERIODS = [
      ['day', '按日'],
      ['week', '按周'],
      ['month', '按月'],
      ['quarter', '按季度'],
      ['year', '按年'],
    ],
    CHARTS = [
      ['', '不画图'],
      ['bar', '柱状图'],
      ['line', '折线图'],
      ['pie', '饼图'],
    ];
  // The server's bounds (reporting/summary.go), and how much a chart shows before it says that the rest is in the table.
  const MAX = {rows: 3, metrics: 8, top: 100, across: 60, lines: 5000, label: 64, footnote: 400, summaries: 12},
    DRAWN = {bar: 30, line: 200, series: 8, pie: 8};
  const COUNT = '行数',
    NONE = '（空）';
  const node = (tag, text, className) => {
    const n = document.createElement(tag);
    if (text !== undefined) n.textContent = text;
    if (className) n.className = className;
    return n;
  };
  const verbatim = n => {
    n.setAttribute('translate', 'no');
    return n;
  };
  const shape = (tag, attributes) => {
    const n = document.createElementNS('http://www.w3.org/2000/svg', tag);
    for (const [k, v] of Object.entries(attributes || {})) n.setAttribute(k, String(v));
    return n;
  };
  const copy = v => JSON.parse(JSON.stringify(v));
  const whole = (v, least) => Number.isSafeInteger(v) && v >= least;
  const text = (v, max) => typeof v === 'string' && v.length > 0 && v.length <= max;
  const isDate = c => !!c && (c.type === 'date' || c.type === 'datetime');

  // ---- what may be asked of a dataset ------------------------------------------------------------------------------------------------
  const columnOf = (dataset, id) => dataset.columns.find(c => c.id === id);
  const groupsOf = dataset => dataset.dimensions.map(id => columnOf(dataset, id)).filter(Boolean);
  const metricsOf = dataset => dataset.columns.filter(c => present.summed(c, dataset));
  const nameOf = (dataset, g) => g.label || (columnOf(dataset, g.field || g.id) || {}).label || g.field || g.id;

  const validGroup = g =>
    !!g &&
    text(g.field, 128) &&
    (g.by === undefined || PERIODS.some(p => p[0] === g.by)) &&
    (g.label === undefined || text(g.label, 200));
  // A summary of a report as the server gives it.
  const valid = s =>
    !!s &&
    Array.isArray(s.rows) &&
    s.rows.length > 0 &&
    s.rows.length <= MAX.rows &&
    s.rows.every(validGroup) &&
    (s.across === undefined || validGroup(s.across)) &&
    (s.metrics === undefined ||
      (Array.isArray(s.metrics) &&
        s.metrics.length <= MAX.metrics &&
        s.metrics.every(m => !!m && text(m.id, 128) && (m.label === undefined || text(m.label, 200))))) &&
    (s.count === undefined || text(s.count, 200)) &&
    (s.top === undefined || whole(s.top, 1)) &&
    (s.chart === undefined || CHARTS.some(c => c[0] === s.chart)) &&
    (s.order === undefined || (!!s.order && ['asc', 'desc'].includes(s.order.direction))) &&
    (s.footnote === undefined || typeof s.footnote === 'string');
  // The dataset still has what the summary is made of.
  const fits = (s, dataset) =>
    [...s.rows, ...(s.across ? [s.across] : [])].every(
      g => dataset.dimensions.includes(g.field) && (!g.by || isDate(columnOf(dataset, g.field)))
    ) && (s.metrics || []).every(m => metricsOf(dataset).some(c => c.id === m.id));
  // The one to begin with: by the first dimension that is no date, of the first metric that may be added.
  function fresh(dataset) {
    const groups = groupsOf(dataset),
      by = groups.find(c => !isDate(c)) || groups[0],
      metric = metricsOf(dataset)[0];
    if (!by) return null;
    const s = {rows: [Object.assign({field: by.id}, isDate(by) ? {by: 'month'} : {})]};
    if (metric) s.metrics = [{id: metric.id}];
    else s.count = COUNT;
    return s;
  }
  // The name of a summary that nobody has named.
  function named(s, dataset) {
    const names = s.rows.map(g => nameOf(dataset, g)).join('、') + (s.across ? ' × ' + nameOf(dataset, s.across) : '');
    return [...('按' + names)].slice(0, MAX.label).join('');
  }

  // ---- asking --------------------------------------------------------------------------------------------------------------------------
  const asked = s =>
    Object.assign(
      {rows: s.rows.map(g => Object.assign({field: g.field}, g.by ? {by: g.by} : {}))},
      s.across ? {across: Object.assign({field: s.across.field}, s.across.by ? {by: s.across.by} : {})} : {},
      s.metrics && s.metrics.length ? {metrics: s.metrics.map(m => m.id)} : {},
      s.order ? {order: s.order} : {},
      s.top ? {top: s.top} : {}
    );
  const refused = () => Object.assign(new Error('INVALID_RESPONSE'), {status: 0, code: 'INVALID_RESPONSE'});
  const cell = v => v === null || typeof v === 'string';
  // checked holds an answer to what was asked: the shape, every line with its own figures, and every row in one group.
  function checked(answer, id, list, total) {
    const all = answer && answer.summaries;
    if (!answer || answer.snapshot_id !== id || !Array.isArray(all) || all.length !== list.length) throw refused();
    all.forEach((r, i) => {
      const s = list[i],
        metrics = (s.metrics || []).length,
        across = (r && r.across) || [];
      const figures = f =>
        !!f &&
        whole(f.count, 0) &&
        Array.isArray(f.sums) &&
        f.sums.length === metrics &&
        f.sums.every(v => v === null || present.isExact(v));
      const line = l =>
        figures(l) &&
        Array.isArray(l.key) &&
        l.key.every(cell) &&
        (l.across || []).length === across.length &&
        (l.across || []).every(figures);
      const kinds = {
        group: l => l.key.length === s.rows.length,
        subtotal: l => l.key.length > 0 && l.key.length < s.rows.length,
        rest: l => !l.key.length && !!s.top && whole(l.groups, 1),
      };
      if (
        !r ||
        r.rows !== total ||
        !Array.isArray(r.lines) ||
        r.lines.length > MAX.lines ||
        !Array.isArray(across) ||
        across.length > MAX.across ||
        (!s.across && across.length) ||
        !across.every(cell) ||
        !r.lines.every(l => line(l) && Object.hasOwn(kinds, l.kind) && kinds[l.kind](l)) ||
        !line(r.total) ||
        r.total.kind !== 'total' ||
        r.total.count !== total ||
        r.lines.reduce((sum, l) => sum + (l.kind === 'subtotal' ? 0 : l.count), 0) !== total
      )
        throw refused();
    });
    return all;
  }
  // The summaries of a snapshot of so many rows, in the order they are asked for.
  const ask = async (call, id, list, total) =>
    checked(
      await call('/snapshots/' + id + '/summaries', {method: 'POST', body: {summaries: list.map(asked)}}),
      id,
      list,
      total
    );
  // askEach asks for them in one pass. One that is refused says why, and the others are asked for again without it. Each is answered with
  // {result}, or {error, why}: the failure, and the page's words for it when it has some. It stops when nobody waits any more (going).
  async function askEach(call, id, list, total, going) {
    const out = list.map(() => ({}));
    let left = list.map((s, i) => i);
    while (left.length && going()) {
      try {
        const answers = await ask(
          call,
          id,
          left.map(i => list[i]),
          total
        );
        left.forEach((i, n) => (out[i].result = answers[n]));
        left = [];
      } catch (error) {
        const at = which(error),
          words = why(error);
        if (words && at >= 0 && at < left.length) Object.assign(out[left.splice(at, 1)[0]], {error, why: words});
        else {
          for (const i of left) Object.assign(out[i], {error, why: words});
          left = [];
        }
      }
    }
    return out;
  }
  const REASONS = [
    'TOO_MANY_GROUPS',
    'TOO_MANY_ACROSS',
    'TOO_MANY_LINES',
    'NOT_A_DIMENSION',
    'NOT_A_DATE',
    'NOT_SUMMED',
  ];
  // Why one was not made, in the page's words; '' for a failure that is no refusal of it.
  function why(error) {
    const detail = error && error.detail;
    if (!detail || !REASONS.includes(detail.reason)) return '';
    switch (detail.reason) {
      case 'TOO_MANY_ACROSS':
        return '横向的组超过 ' + MAX.across + ' 个：请换一个字段，或按更长的时期。';
      case 'TOO_MANY_LINES':
        return '分组太多，这一页放不下：请只要前几组、按更长的时期，或换一个字段。';
      case 'TOO_MANY_GROUPS':
        return '分组太多，算不下：请换一个字段，或按更长的时期。';
      default:
        return '汇总与现在的数据集不再相符，需要设计者更新后重新发布。';
    }
  }
  // The place in the list of the one that was refused; -1 when the error does not say.
  const which = error => {
    const at = /^(\d+)(\.|$)/.exec((error && error.detail && error.detail.entry) || '');
    return at ? Number(at[1]) : -1;
  };

  // ---- the answer as it is shown (export/present/summary.go) ----------------------------------------------------------------------------
  // model is the lines with every text a cell shows: {keys: [heading], across: [cell] or null, figures: [{label, format}], lines, total},
  // where a line is {kind, key: [cell], count, figures: [of each group across, then of all: [cell of each figure]]}, and a cell {text, exact, data}: data
  // says that its text is the data's and not the page's.
  function model(s, r, dataset) {
    const clock = present.clock(dataset.timezone);
    const heading = g => {
      const c = columnOf(dataset, g.field),
        label = g.label || c.label;
      return c.type === 'datetime' ? clock.label(label) : label;
    };
    const key = (g, v) => {
      const c = columnOf(dataset, g.field);
      if (v === null) return {text: NONE, exact: ''};
      return {text: c.type === 'datetime' && !g.by ? clock.show(v) : v, exact: v, data: true};
    };
    const figures = (s.metrics || []).map(m => {
      const c = columnOf(dataset, m.id);
      return {
        label: m.label || present.headerOf(c, dataset.timezone),
        data: true,
        format: Object.assign({}, present.formats.default, m.format),
      };
    });
    if (s.count) figures.push({label: s.count, data: s.count !== COUNT, format: present.formats.default});
    const shown = f =>
      figures.map((figure, i) => {
        const v = i < f.sums.length ? f.sums[i] : String(f.count);
        return v === null ? {text: '', exact: '', absent: true} : {text: present.format(v, figure.format), exact: v};
      });
    const line = l => {
      const cells = l.key.map((v, i) => key(s.rows[i], v));
      if (l.kind === 'subtotal') cells.push({text: '小计', exact: ''});
      if (l.kind === 'rest') cells.push({text: '其余 ' + l.groups + ' 项', exact: ''});
      if (l.kind === 'total') cells.push({text: '合计', exact: ''});
      while (cells.length < s.rows.length) cells.push({text: '', exact: ''});
      return {kind: l.kind, key: cells, count: l.count, figures: [...(l.across || []).map(shown), shown(l)]};
    };
    return {
      keys: s.rows.map(heading),
      across: s.across ? {label: heading(s.across), keys: (r.across || []).map(v => key(s.across, v))} : null,
      figures,
      lines: r.lines.map(line),
      total: line(r.total),
      rows: r.rows,
    };
  }
  const put = (n, c) => {
    n.textContent = c.text;
    return c.data ? verbatim(n) : n;
  };
  // table fills a table with a summary. A cross-tab of more than one figure has two rows of headings.
  function table(view, m) {
    const head = node('thead'),
      body = node('tbody'),
      first = node('tr'),
      second = node('tr'),
      twice = !!m.across && m.figures.length > 1;
    const heading = (c, className) => {
      const th = put(node('th', undefined, className), c);
      th.scope = 'col';
      return th;
    };
    for (const k of m.keys) {
      const th = heading({text: k, data: true});
      if (twice) th.rowSpan = 2;
      first.append(th);
    }
    if (m.across)
      for (const k of [...m.across.keys, {text: '合计'}]) {
        const th = heading(k, twice ? 'summary-over' : 'numeric');
        if (twice) {
          th.colSpan = m.figures.length;
          th.scope = 'colgroup';
          second.append(
            ...m.figures.map((f, i) => heading({text: f.label, data: f.data}, i ? 'numeric' : 'numeric summary-edge'))
          );
        }
        first.append(th);
      }
    else first.append(...m.figures.map(f => heading({text: f.label, data: f.data}, 'numeric')));
    head.append(first, ...(twice ? [second] : []));
    let before = [];
    for (const l of [...m.lines, m.total]) {
      const tr = node('tr', undefined, l.kind === 'group' ? '' : 'summary-' + l.kind);
      l.key.forEach((c, i) => {
        // The value of an outer group is said on every line, and stands back after its first one.
        const again =
            l.kind === 'group' &&
            i < l.key.length - 1 &&
            before.length &&
            l.key.slice(0, i + 1).every((k, j) => k.text === before[j]),
          n = put(node(i ? 'td' : 'th', undefined, again ? 'summary-again' : ''), c);
        if (!i) n.scope = 'row';
        tr.append(n);
      });
      before = l.kind === 'group' ? l.key.map(k => k.text) : [];
      l.figures.forEach(some =>
        some.forEach((c, i) => {
          const td = verbatim(node('td', c.text, 'precise numeric' + (twice && !i ? ' summary-edge' : '')));
          if (c.absent) td.title = '没有值';
          else if (c.text !== c.exact) td.title = c.exact;
          tr.append(td);
        })
      );
      body.append(tr);
    }
    view.replaceChildren(head, body);
  }
  // facts says what a summary is of, for the line under its name.
  function facts(s, m) {
    const line = node('p', undefined, 'help summary-facts'),
      period = g => (PERIODS.find(p => p[0] === g.by) || ['', ''])[1];
    const say = (word, list) => {
      const span = node('span');
      span.append(node('span', word));
      list.forEach(([name, g], i) => {
        span.append(verbatim(node('b', (i ? '、' : '') + name)));
        if (g.by) span.append(' · ', node('span', period(g)));
      });
      line.append(span);
    };
    say(
      '分组：',
      s.rows.map((g, i) => [m.keys[i], g])
    );
    if (m.across) {
      say('横向：', [[m.across.label, s.across]]);
      if (m.figures.length === 1) say('数字：', [[m.figures[0].label, {}]]);
    }
    line.append(node('span', '共 ' + present.groupDigits(String(m.rows)) + ' 行'));
    return line;
  }

  // ---- the chart ------------------------------------------------------------------------------------------------------------------------
  // Exact strings as integers of one scale; null for no value. Only what is drawn becomes a number, a share between 0 and 1.
  function integers(values) {
    const frac = Math.max(0, ...values.map(v => (v === null || !v.includes('.') ? 0 : v.length - v.indexOf('.') - 1)));
    return values.map(v => {
      if (v === null) return null;
      const dot = v.indexOf('.');
      return BigInt(
        (dot < 0 ? v : v.slice(0, dot) + v.slice(dot + 1)) + '0'.repeat(frac - (dot < 0 ? 0 : v.length - dot - 1))
      );
    });
  }
  const share = (part, all) => (all === 0n ? 0 : Number((part * 100000n) / all) / 100000);
  const percent = share => Number((share * 100).toFixed(3)) + '%';
  const said = c => (c.absent ? '没有值' : c.text);
  function legend(names, shares) {
    const list = node('ul', undefined, 'summary-legend');
    names.forEach((k, i) => {
      const item = node('li'),
        swatch = node('span', undefined, 'summary-swatch summary-series-' + k.series);
      swatch.setAttribute('aria-hidden', 'true');
      item.append(swatch, put(node('span'), k));
      if (shares) item.append(verbatim(node('strong', shares[i])));
      list.append(item);
    });
    return list;
  }
  // chart is a figure of the first of the figures, by the groups; of a cross-tab with a series for each group across. The table under it has every
  // value, so what is not drawn is said and is not lost. narrow: its place is half as wide as a page.
  function chart(kind, m, narrow) {
    const groups = m.lines.filter(l => l.kind === 'group'),
      box = node('figure', undefined, 'summary-chart summary-chart-' + kind),
      notes = [];
    if (!kind || !groups.length || !m.figures.length) return null;
    const series = m.across
      ? m.across.keys.slice(0, DRAWN.series).map((k, i) => Object.assign({at: i, series: i + 1}, k))
      : [{text: m.figures[0].label, data: m.figures[0].data, at: 0, series: 1}];
    if (m.across && m.across.keys.length > series.length)
      notes.push('横向有 ' + m.across.keys.length + ' 组，图上是前 ' + series.length + ' 组，其余在表里。');
    const caption = node('figcaption', undefined, 'summary-chart-name');
    caption.append(put(node('b'), {text: m.figures[0].label, data: m.figures[0].data}));
    box.append(caption);
    const many = DRAWN[kind];
    let lines = groups.slice(0, kind === 'pie' ? groups.length : many);
    if (lines.length < groups.length)
      notes.push('共 ' + groups.length + ' 组，图上是前 ' + lines.length + ' 组，其余在表里。');
    const rest = m.lines.find(l => l.kind === 'rest');
    if (rest && kind !== 'pie') notes.push('“' + rest.key[0].text + '”合在表里的一行，不在图上。');
    const values = l => series.map(k => l.figures[k.at][0]);
    if (kind === 'pie') pie(box, m, notes);
    else {
      const all = lines.flatMap(values),
        numbers = integers(all.map(c => (c.absent ? null : c.exact))),
        known = numbers.filter(v => v !== null);
      if (!known.length) {
        box.append(node('p', '这些组都没有值，没有可以画的。', 'help'));
        return box;
      }
      // The scale always has the zero: a bar begins there, and a line says how far from it it is.
      const low = known.reduce((a, b) => (b < a ? b : a), 0n),
        high = known.reduce((a, b) => (b > a ? b : a), 0n),
        at = v => share(v - low, high - low);
      if (m.across) box.append(legend(series));
      (kind === 'bar' ? bars : lineOf)(box, {
        lines,
        series,
        values,
        numbers,
        at,
        low,
        high,
        all,
        narrow: narrow || window.innerWidth < 700,
      });
    }
    for (const n of notes) box.append(node('p', n, 'help'));
    return box;
  }
  function bars(box, {lines, series, values, numbers, at}) {
    const list = node('ol', undefined, 'summary-bars'),
      zero = at(0n);
    lines.forEach((l, i) => {
      const item = node('li'),
        marks = node('div', undefined, 'summary-marks');
      item.append(put(node('span', undefined, 'summary-bar-name'), l.key[0]));
      values(l).forEach((c, j) => {
        const v = numbers[i * series.length + j],
          line = node('div', undefined, 'summary-bar-line'),
          track = node('span', undefined, 'summary-track'),
          bar = node('span', undefined, 'summary-bar summary-series-' + series[j].series);
        track.setAttribute('aria-hidden', 'true');
        if (v !== null) {
          const to = at(v);
          bar.style.left = percent(Math.min(zero, to));
          bar.style.width = percent(Math.abs(to - zero));
          if (v < 0n) bar.classList.add('summary-below');
          track.append(bar);
        }
        line.title = (series.length > 1 ? l.key[0].text + ' · ' + series[j].text : l.key[0].text) + ' · ' + said(c);
        const value = node('strong', said(c));
        if (series.length > 1) {
          const name = put(node('span', undefined, 'sr-only'), series[j]);
          line.append(name);
        }
        line.append(track, c.absent ? value : verbatim(value));
        marks.append(line);
      });
      item.append(marks);
      list.append(item);
    });
    box.append(list);
  }
  function lineOf(box, {lines, series, values, numbers, at, low, high, all, narrow}) {
    const W = narrow ? 340 : 720,
      H = narrow ? 180 : 220,
      PAD = 8;
    const x = i => (lines.length === 1 ? W / 2 : PAD + (i * (W - 2 * PAD)) / (lines.length - 1)),
      y = v => PAD + (H - 2 * PAD) * (1 - at(v));
    const picture = shape('svg', {
      viewBox: '0 0 ' + W + ' ' + H,
      role: 'img',
      focusable: 'false',
      class: 'summary-line-svg',
    });
    picture.setAttribute(
      'aria-label',
      '折线图：' + series.length + ' 条线，' + lines.length + ' 个点；每个点的值在下面的表里'
    );
    picture.append(shape('line', {class: 'summary-axis', x1: 0, x2: W, y1: y(0n).toFixed(2), y2: y(0n).toFixed(2)}));
    series.forEach((k, j) => {
      // The line breaks at a group without a value: nothing is drawn across it.
      const runs = [[]];
      lines.forEach((l, i) => {
        const v = numbers[i * series.length + j];
        if (v === null) runs.push([]);
        else runs[runs.length - 1].push([x(i).toFixed(2), y(v).toFixed(2)]);
      });
      for (const run of runs) {
        if (run.length > 1)
          picture.append(
            shape('polyline', {
              class: 'summary-line summary-series-' + k.series,
              points: run.map(p => p.join(',')).join(' '),
            })
          );
        // A point alone has no line to be seen by, and a short line is easier to read with its points.
        if (run.length === 1 || lines.length <= (narrow ? 20 : 40))
          for (const [cx, cy] of run)
            picture.append(shape('circle', {class: 'summary-dot summary-series-' + k.series, cx, cy, r: 4}));
      }
    });
    // One place to point at for every group, as high as the chart, which says all its values.
    const wide = lines.length === 1 ? W : (W - 2 * PAD) / (lines.length - 1);
    lines.forEach((l, i) => {
      const hit = shape('rect', {
          class: 'summary-hit',
          x: Math.max(0, x(i) - wide / 2).toFixed(2),
          y: 0,
          width: wide.toFixed(2),
          height: H,
        }),
        title = shape('title');
      title.textContent = [
        l.key[0].text,
        ...values(l).map((c, j) => (series.length > 1 ? series[j].text + ' ' : '') + said(c)),
      ].join(' · ');
      hit.append(title);
      picture.append(hit);
    });
    const frame = node('div', undefined, 'summary-frame'),
      scale = node('div', undefined, 'summary-scale'),
      names = node('div', undefined, 'summary-names');
    // The ends of the scale and its zero, as the figures are written.
    const written = v => (v === 0n ? '0' : all[numbers.findIndex(n => n === v)].text);
    for (const v of [...new Set([high, 0n, low])]) {
      const mark = verbatim(node('span', written(v)));
      mark.style.top = percent(y(v) / H);
      scale.append(mark);
    }
    scale.setAttribute('aria-hidden', 'true');
    names.setAttribute('aria-hidden', 'true');
    const few = Math.min(lines.length, narrow ? 3 : 6);
    for (let n = 0; n < few; n++) {
      const i = few === 1 ? 0 : Math.round((n * (lines.length - 1)) / (few - 1));
      names.append(put(node('span'), lines[i].key[0]));
    }
    frame.append(scale, picture, node('span'), names);
    box.append(frame);
  }
  // A pie is of the groups whose sum is more than zero, the largest first; past eight the smaller ones are one slice.
  function pie(box, m, notes) {
    const all = m.lines
        .filter(l => l.kind !== 'subtotal')
        .map(l => ({key: l.key[0], cell: l.figures[l.figures.length - 1][0], rest: l.kind === 'rest'})),
      numbers = integers(all.map(p => (p.cell.absent ? null : p.cell.exact)));
    all.forEach((p, i) => (p.value = numbers[i]));
    const drawn = all
        .filter(p => p.value !== null && p.value > 0n && !p.rest)
        .sort((a, b) => (a.value < b.value ? 1 : a.value > b.value ? -1 : 0)),
      rest = all.filter(p => p.rest && p.value !== null && p.value > 0n),
      left = all.filter(p => p.value === null || p.value <= 0n);
    if (left.length) notes.push('有 ' + left.length + ' 组没有值，或不大于零，不在图上，在表里。');
    if (!drawn.length) return box.append(node('p', '没有大于零的组，画不出饼图。', 'help'));
    const slices = drawn
        .slice(0, drawn.length > DRAWN.pie ? DRAWN.pie - 1 : DRAWN.pie)
        .map((p, i) => ({key: p.key, value: p.value, series: i + 1})),
      others = [...drawn.slice(slices.length), ...rest];
    if (others.length)
      slices.push({
        key: others.length === 1 ? others[0].key : {text: '其余'},
        value: others.reduce((sum, p) => sum + p.value, 0n),
        series: 'rest',
      });
    const total = slices.reduce((sum, p) => sum + p.value, 0n),
      picture = shape('svg', {viewBox: '0 0 200 200', role: 'img', focusable: 'false', class: 'summary-pie-svg'});
    picture.setAttribute('aria-label', '饼图：' + slices.length + ' 个扇区；份额在图例里');
    const point = turns => {
      const angle = 2 * Math.PI * turns - Math.PI / 2;
      return (100 + 94 * Math.cos(angle)).toFixed(2) + ',' + (100 + 94 * Math.sin(angle)).toFixed(2);
    };
    const arc = to => ' A94,94 0 0,1 ' + point(to),
      shares = slices.map(p => {
        const tenths = (p.value * 2000n + total) / (2n * total);
        return tenths === 0n ? '<0.1%' : tenths / 10n + '.' + (tenths % 10n) + '%';
      });
    let sum = 0n,
      start = 0;
    slices.forEach((p, i) => {
      sum += p.value;
      const end = sum === total ? 1 : share(sum, total),
        slice = shape('path', {
          class: 'summary-slice summary-series-' + p.series,
          d: 'M100,100 L' + point(start) + (end - start > 0.5 ? arc((start + end) / 2) : '') + arc(end) + ' Z',
        }),
        title = shape('title');
      title.textContent = p.key.text + ' · ' + shares[i];
      slice.append(title);
      picture.append(slice);
      start = end;
    });
    const line = node('div', undefined, 'summary-pie');
    line.append(
      picture,
      legend(
        slices.map(p => Object.assign({}, p.key, {series: p.series})),
        shares
      )
    );
    box.append(line);
  }

  // ---- the settings ---------------------------------------------------------------------------------------------------------------------
  // form is the settings of a summary; changed(summary) hears every change that leaves a whole one. names: also the headings, the formats and
  // the footnote, which are the author's. Its ids begin with id.
  function form({id, dataset, summary, names, changed}) {
    const s = copy(summary),
      el = node('div', undefined, 'summary-form'),
      groups = groupsOf(dataset),
      metrics = metricsOf(dataset);
    el.id = id;
    const control = (word, input, name) => {
      const box = node('div', undefined, 'field'),
        label = node('label', word);
      label.htmlFor = input.id = id + '-' + name;
      box.append(label, input);
      return box;
    };
    const select = (pairs, value, chosen) => {
      const n = node('select');
      for (const [v, word, data] of pairs) {
        const o = node('option', word);
        o.value = v;
        if (data) verbatim(o);
        n.append(o);
      }
      n.value = value;
      n.addEventListener('change', () => chosen(n.value));
      return n;
    };
    // After a change the form is drawn again, and the keyboard stays where it was or goes to the control that is asked for.
    const set = (change, focus) => {
      change();
      tidy();
      const at = focus || (document.activeElement && el.contains(document.activeElement) && document.activeElement.id);
      draw();
      const next = at && document.getElementById(at);
      if (next) next.focus();
      changed(copy(s));
    };
    // What no longer goes together is put right, as the page shows at once.
    function tidy() {
      if (s.rows.length > 1) {
        delete s.top;
        delete s.chart;
      }
      if (s.across && s.chart === 'pie') delete s.chart;
      if (s.metrics && !s.metrics.length) delete s.metrics;
      if (!s.metrics && !s.count) s.count = COUNT;
      if (s.order && s.order.by === 'metric' && (s.order.metric || 0) >= (s.metrics || []).length) delete s.order;
      if (s.footnote === '') delete s.footnote;
    }
    const taken = except =>
      [...s.rows, ...(s.across ? [s.across] : [])].filter(g => g !== except).map(g => g.field + ' ' + (g.by || ''));
    // The first way to group by a column that is not in use: a date by its month.
    const way = (c, except) =>
      (isDate(c) ? ['month', 'year', 'quarter', 'week', 'day', undefined] : [undefined]).find(
        by => !taken(except).includes(c.id + ' ' + (by || ''))
      );
    const group = (c, by) => Object.assign({field: c.id}, by ? {by} : {});
    function groupControl(g, word, name, none, put) {
      const line = node('div', undefined, 'summary-group'),
        pairs = groups.map(c => [c.id, c.label, true]);
      line.append(
        control(
          word,
          select(none ? [['', none], ...pairs] : pairs, g ? g.field : '', v =>
            set(() => {
              const c = columnOf(dataset, v);
              put(c ? group(c, way(c, g)) : null);
            })
          ),
          name
        )
      );
      const c = g && columnOf(dataset, g.field);
      if (isDate(c))
        line.append(
          control(
            '时期',
            select([...PERIODS, ['', c.type === 'date' ? '每个日期' : '每个时刻']], g.by || '', v =>
              set(() => {
                if (v) g.by = v;
                else delete g.by;
              })
            ),
            name + '-by'
          )
        );
      return line;
    }
    const press = (word, name, fn, label) => {
      const b = node('button', word, 'btn small');
      b.type = 'button';
      b.id = id + '-' + name;
      if (label) b.setAttribute('aria-label', label);
      b.addEventListener('click', fn);
      return b;
    };
    const tick = (word, data, on, name, fn) => {
      const box = node('label', undefined, 'report-check'),
        input = node('input');
      input.type = 'checkbox';
      input.id = id + '-' + name;
      input.checked = on;
      input.addEventListener('change', () => fn(input.checked));
      box.append(input, data ? verbatim(node('span', word)) : node('span', word));
      return box;
    };
    function draw() {
      const first = node('div', undefined, 'summary-groups');
      s.rows.forEach((g, i) => {
        const line = groupControl(g, i ? '再分组' : '分组字段', 'row-' + i, '', v => (s.rows[i] = v));
        if (s.rows.length > 1)
          line.append(
            press(
              '去掉',
              'row-' + i + '-off',
              () => set(() => s.rows.splice(i, 1), id + '-row-0'),
              '去掉第 ' + (i + 1) + ' 层分组'
            )
          );
        first.append(line);
      });
      const free = groups.find(c => !s.rows.some(g => g.field === c.id) && !(s.across && s.across.field === c.id));
      if (s.rows.length < MAX.rows && free)
        first.append(
          press('再分一层', 'row-more', () =>
            set(() => s.rows.push(group(free, way(free))), id + '-row-' + s.rows.length)
          )
        );
      if (groups.length > 1 || isDate(groups[0]))
        first.append(
          groupControl(s.across, '横向展开（交叉表）', 'across', '不展开', v => {
            if (v) s.across = v;
            else delete s.across;
          })
        );
      const sums = node('fieldset', undefined, 'report-files summary-metrics');
      sums.append(node('legend', '加总的数字'));
      const has = m => (s.metrics || []).find(x => x.id === m.id);
      for (const [i, m] of metrics.entries()) {
        const box = tick(m.label, true, !!has(m), 'metric-' + i, on =>
          set(() => {
            // Another one comes after those there are: a chart draws the first.
            const by = s.order && s.order.by === 'metric' ? s.metrics[s.order.metric || 0].id : '';
            s.metrics = (s.metrics || []).filter(x => x.id !== m.id);
            if (on) s.metrics.push({id: m.id});
            const at = s.metrics.findIndex(x => x.id === by);
            if (by && at < 0) delete s.order;
            else if (by) s.order.metric = at;
          })
        );
        box.querySelector('input').disabled = !has(m) && (s.metrics || []).length >= MAX.metrics;
        sums.append(box);
      }
      sums.append(
        tick(COUNT, false, !!s.count, 'count', on =>
          set(() => {
            if (on) s.count = COUNT;
            else delete s.count;
          })
        )
      );
      if (!metrics.length) sums.append(node('span', '这个数据集没有声明可以相加的指标，只能数行数。', 'help'));
      const more = node('div', undefined, 'summary-groups');
      const by = s.order || {by: 'key', direction: 'asc'},
        code = by.by === 'metric' ? 'metric.' + (by.metric || 0) : by.by;
      const order = (v, direction) =>
        set(() => {
          const at = /^metric\.(\d+)$/.exec(v);
          s.order = at ? {by: 'metric', metric: Number(at[1]), direction} : {by: v, direction};
          if (v === 'key' && direction === 'asc') delete s.order;
        });
      more.append(
        control(
          '次序',
          select(
            [
              ['key', '分组的值'],
              ...(s.metrics || []).map((m, i) => ['metric.' + i, nameOf(dataset, m), true]),
              ['count', COUNT],
            ],
            code,
            // Numbers are asked for from the largest down, names from the first up.
            v => order(v, v === 'key' ? 'asc' : 'desc')
          ),
          'order'
        ),
        control(
          '方向',
          select(
            [
              ['asc', '升序'],
              ['desc', '降序'],
            ],
            by.direction,
            v => order(code, v)
          ),
          'direction'
        )
      );
      if (s.rows.length === 1) {
        const top = node('input');
        top.type = 'number';
        top.min = '1';
        top.max = String(MAX.top);
        top.placeholder = '全部';
        top.value = s.top ? String(s.top) : '';
        top.addEventListener('change', () => {
          const n = Number(top.value);
          if (top.value && !(whole(n, 1) && n <= MAX.top)) {
            top.setCustomValidity('填 1 到 ' + MAX.top + '，或留空表示全部。');
            top.reportValidity();
            return;
          }
          set(() => {
            if (top.value) s.top = n;
            else delete s.top;
          });
        });
        top.addEventListener('input', () => top.setCustomValidity(''));
        more.append(
          control('只要前几组', top, 'top'),
          control(
            '图表',
            select(
              CHARTS.filter(c => c[0] !== 'pie' || !s.across),
              s.chart || '',
              v =>
                set(() => {
                  if (v) s.chart = v;
                  else delete s.chart;
                })
            ),
            'chart'
          )
        );
      }
      el.replaceChildren(first, sums, more, ...(names ? [wording()] : []));
    }
    // The author's words: the headings, how the digits are shown, the footnote.
    let open = false;
    function wording() {
      const box = node('details', undefined, 'summary-words'),
        grid = node('div', undefined, 'summary-groups');
      box.open = open;
      box.addEventListener('toggle', () => (open = box.open));
      box.append(node('summary', '名称、数字格式与脚注（可不填）'), grid);
      const line = (word, value, max, name, fn, hint) => {
        const input = node('input');
        input.type = 'text';
        input.maxLength = max;
        input.autocomplete = 'off';
        input.value = value || '';
        if (hint) verbatim(input).placeholder = hint;
        input.addEventListener('input', () => {
          fn(input.value.trim());
          changed(copy(s));
        });
        return control(word, input, name);
      };
      const label = target => v => {
        if (v) target.label = v;
        else delete target.label;
      };
      s.rows.forEach((g, i) =>
        grid.append(
          line(
            '第 ' + (i + 1) + ' 层的表头',
            g.label,
            MAX.label,
            'row-' + i + '-label',
            label(g),
            columnOf(dataset, g.field).label
          )
        )
      );
      if (s.across)
        grid.append(
          line(
            '横向的名称',
            s.across.label,
            MAX.label,
            'across-label',
            label(s.across),
            columnOf(dataset, s.across.field).label
          )
        );
      if (s.count) grid.append(line('行数的表头', s.count, MAX.label, 'count-label', v => (s.count = v || COUNT)));
      (s.metrics || []).forEach((m, i) => {
        const c = columnOf(dataset, m.id),
          row = node('div', undefined, 'summary-group'),
          f = Object.assign({}, present.formats.default, m.format);
        const formatted = change => {
          Object.assign(f, change);
          const own = Object.keys(f).filter(k => f[k] !== present.formats.default[k]);
          if (own.length) m.format = f.grouping ? Object.fromEntries(own.map(k => [k, f[k]])) : Object.assign({}, f);
          else delete m.format;
          changed(copy(s));
        };
        row.append(
          line('数字 ' + (i + 1) + ' 的表头', m.label, MAX.label, 'metric-' + i + '-label', label(m), c.label),
          control(
            '千分位',
            select(
              [
                ['1', '分组'],
                ['', '不分组'],
              ],
              f.grouping ? '1' : '',
              v => formatted({grouping: !!v})
            ),
            'metric-' + i + '-grouping'
          ),
          control(
            '负数',
            select(
              [
                ['minus', '负号'],
                ['parentheses', '括号'],
              ],
              f.negative,
              v => formatted({negative: v})
            ),
            'metric-' + i + '-negative'
          ),
          control(
            '零写作',
            select(
              [
                ['digits', '数字'],
                ['dash', '—'],
              ],
              f.zero,
              v => formatted({zero: v})
            ),
            'metric-' + i + '-zero'
          )
        );
        grid.append(row);
      });
      grid.append(
        line('脚注', s.footnote, MAX.footnote, 'footnote', v => {
          if (v) s.footnote = v;
          else delete s.footnote;
        })
      );
      return box;
    }
    tidy();
    draw();
    return el;
  }

  return {
    valid,
    fits,
    fresh,
    named,
    askEach,
    model,
    table,
    facts,
    chart,
    form,
    groupsOf,
    metricsOf,
    limits: MAX,
    periods: PERIODS,
    reasons: REASONS,
  };
})();
