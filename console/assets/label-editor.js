'use strict';
// The label canvas (L3, docs/ADR_0035_LABELS_AND_PHI.md decisions 5 and 7, docs/L3_SCOPE.md): a label is drawn by dragging and typing instead
// of being written as a file. labels.js opens it and takes over again when a version is saved.
//
// The canvas has PHI's own picture under it. After every change PHI is asked for a new one; until it comes, what was changed is sketched in
// blue on top of the old picture, so that nobody takes the sketch for what the printer does. When PHI refuses the label or does not answer,
// the page says why and marks the element.
//
// Coordinates are whole tenths of a millimetre, as in the template. Rotation turns a box about its centre, so that the edges of a turned box
// can lie on half a tenth: what somebody sees on the label (seen, put) is therefore counted in half tenths.
window.reportingLabelModel = (() => {
  // A copy of what labels.Validate holds a template to; TestTheEditorKnowsTheRules (labels/editor_test.go) fails when it differs. The table is
  // JSON and stays on one line: the test parses it as it stands.
  // prettier-ignore
  const RULES = /*rules:begin*/{"min_side":5,"max_side":1000,"min_font":4,"max_font":144,"max_text":500,"max_number":15,"max_label":40,"max_name":80,"max_fields":50,"max_elements":100,"operators":{"text":["eq","ne","empty","not_empty"],"integer":["eq","ne","gt","gte","lt","lte","empty","not_empty"],"decimal":["gt","gte","lt","lte","empty","not_empty"],"date":["eq","ne","empty","not_empty"]}}; /*rules:end*/
  // The codes whose length follows the value. Of the others the sample is a value that is known to be one.
  const FREE = ['code128', 'code39', 'code93', 'qrcode', 'datamatrix'];
  const U = mm => Math.round(mm * 10),
    M = u => u / 10,
    clone = v => JSON.parse(JSON.stringify(v)),
    turned = el => (el.rotation || 0) % 180 !== 0;

  // Where the element is seen on the label, in half tenths.
  function seen(el) {
    const w = U(el.width),
      h = U(el.height),
      [across, down] = turned(el) ? [h, w] : [w, h];
    return {left: 2 * U(el.x) + w - across, top: 2 * U(el.y) + h - down, width: 2 * across, height: 2 * down};
  }
  // The least height of a text's box, as labels.textFits has it.
  const textHeight = (size, lines) => Math.ceil((size * (10 + 12 * (lines - 1)) * 254) / 720);
  // The least size in which the element can be printed, before it is turned.
  function leastOf(el) {
    if (el.type === 'text') return {w: 1, h: textHeight(el.font_size, (el.text || '').split('\n').length)};
    if (el.type === 'rect') return {w: 2 * U(el.border), h: 2 * U(el.border)};
    return {w: 1, h: 1};
  }
  // The one place that writes where an element is: seen at left and top (half tenths), with the size (tenths) it has before it is turned. It is
  // kept on the label, and made smaller only when the label is.
  function put(t, el, to) {
    const on = turned(el),
      W = U(t.width),
      H = U(t.height);
    const least = leastOf(el);
    let w = Math.min(Math.max(least.w, Math.round(to.width)), on ? H : W),
      h = Math.min(Math.max(least.h, Math.round(to.height)), on ? W : H);
    // A turned box whose sides differ by an odd number of tenths lies on half a tenth, and then cannot be as wide as the label.
    if (on && (w + h) % 2) {
      if (h === W) h--;
      else if (w === H) w--;
    }
    const half = on ? (w + h) % 2 : 0,
      [across, down] = on ? [h, w] : [w, h];
    const settle = (at, room) => {
      const v = Math.max(0, Math.min(Math.round(at), room));
      return v % 2 === half ? v : half && v < room ? v + 1 : v - 1;
    };
    el.x = M((settle(to.left, 2 * (W - across)) + across - w) / 2);
    el.y = M((settle(to.top, 2 * (H - down)) + down - h) / 2);
    el.width = M(w);
    el.height = M(h);
  }
  const inside = (t, el) => {
    const s = seen(el);
    return s.left >= 0 && s.top >= 0 && s.left + s.width <= 2 * U(t.width) && s.top + s.height <= 2 * U(t.height);
  };

  function move(t, el, dx, dy) {
    const s = seen(el);
    put(t, el, {left: s.left + 2 * dx, top: s.top + 2 * dy, width: U(el.width), height: U(el.height)});
  }
  // Turned about its centre, and pushed back onto the label.
  function turn(t, el, rotation) {
    const s = seen(el),
      w = U(el.width),
      h = U(el.height);
    if (rotation) el.rotation = rotation;
    else delete el.rotation;
    const [across, down] = turned(el) ? [h, w] : [w, h];
    put(t, el, {left: s.left + s.width / 2 - across, top: s.top + s.height / 2 - down, width: w, height: h});
  }
  // The edges of dir ('n', 'se', ...) are moved by dx and dy tenths; the others stay.
  function resize(t, el, dir, dx, dy) {
    const s = seen(el),
      on = turned(el),
      least = leastOf(el),
      [narrow, low] = on ? [least.h, least.w] : [least.w, least.h],
      W = 2 * U(t.width),
      H = 2 * U(t.height);
    let across = s.width / 2,
      down = s.height / 2;
    const odd = (across + down) % 2;
    if (dir.includes('e')) across = Math.min(across + dx, Math.floor((W - s.left) / 2));
    if (dir.includes('w')) across = Math.min(across - dx, Math.floor((s.left + s.width) / 2));
    if (dir.includes('s')) down = Math.min(down + dy, Math.floor((H - s.top) / 2));
    if (dir.includes('n')) down = Math.min(down - dy, Math.floor((s.top + s.height) / 2));
    across = Math.max(narrow, across);
    down = Math.max(low, down);
    // The edges that stay are where they are only while the sides differ by the same half.
    if (on && (across + down) % 2 !== odd) {
      if (/[ew]/.test(dir)) across += across > narrow ? -1 : 1;
      else down += down > low ? -1 : 1;
    }
    put(t, el, {
      left: dir.includes('w') ? s.left + s.width - 2 * across : s.left,
      top: dir.includes('n') ? s.top + s.height - 2 * down : s.top,
      width: on ? down : across,
      height: on ? across : down,
    });
  }

  // ---- what a label is drawn with ----------------------------------------------------------------------------------------------------------
  const samples = t => Object.fromEntries(t.fields.filter(f => f.sample).map(f => [f.name, f.sample]));
  // The longest value a field takes: that is what has to fit. A code of a fixed length keeps its sample.
  function longest(t) {
    const fixed = new Set(
      t.elements.filter(el => el.field && el.symbology && !FREE.includes(el.symbology)).map(el => el.field)
    );
    const of = f => {
      const n = f.max_length || 0;
      if (f.type === 'date') return f.sample || '2026-12-31';
      if (fixed.has(f.name)) return f.sample || '';
      if (f.type === 'integer') return '9'.repeat(n);
      if (f.type === 'decimal') {
        const after = f.sample && f.sample.includes('.') ? f.sample.length - f.sample.indexOf('.') - 1 : 0;
        return after && n > after + 1 ? '9'.repeat(n - after - 1) + '.' + '9'.repeat(after) : '9'.repeat(n);
      }
      const signs = [...(f.sample || 'X')];
      return Array.from({length: n}, (_, i) => signs[i % signs.length]).join('');
    };
    return Object.fromEntries(t.fields.map(f => [f.name, of(f)]).filter(([, v]) => v));
  }
  const needed = t => {
    const all = samples(t);
    return Object.fromEntries(t.fields.filter(f => f.required && all[f.name]).map(f => [f.name, all[f.name]]));
  };

  const nextID = t => 'e' + (1 + Math.max(0, ...t.elements.map(el => Number(el.id.slice(1)) || 0)));
  // How a field can be asked about in a condition: a required one is never empty.
  const operators = f => RULES.operators[f.type].filter(o => !f.required || !/empty$/.test(o));
  const usedBy = (t, name) =>
    t.elements.filter(el => el.field === name || (el.when && el.when.field === name)).map(el => el.id);
  // What the text below a bar code takes, in tenths: it is printed outside of the element's box.
  const BELOW = 35;
  // The place an element takes with that text, as seen: the text is on the side that the turned element has down.
  function taken(el) {
    const s = seen(el),
      more = el.human_readable ? 2 * BELOW : 0,
      side = more ? el.rotation || 0 : 0;
    return {
      left: s.left - (side === 90 ? more : 0),
      top: s.top - (side === 180 ? more : 0),
      width: s.width + (side === 90 || side === 270 ? more : 0),
      height: s.height + (side === 0 || side === 180 ? more : 0),
    };
  }
  // The first place where a box of this size (tenths) lies on nothing and has a millimetre around it, else the middle.
  function freePlace(t, w, h) {
    const W = U(t.width),
      H = U(t.height),
      others = t.elements.map(taken),
      gap = 20;
    for (let y = 20; y + h <= H; y += 10)
      for (let x = 20; x + w <= W; x += 10)
        if (
          !others.some(
            s =>
              2 * x < s.left + s.width + gap &&
              s.left < 2 * (x + w) + gap &&
              2 * y < s.top + s.height + gap &&
              s.top < 2 * (y + h) + gap
          )
        )
          return {left: 2 * x, top: 2 * y};
    return {left: W - w, top: Math.max(0, H - h)};
  }
  // The codes that can be put on a label are those every printer language of PHI has, as labels.Capabilities.Offers says.
  const offers = (list, type) =>
    list.symbologies.filter(
      s =>
        s.kind === (type === 'matrix' ? 'matrix' : 'linear') &&
        list.output_formats.every(f => s.output_formats.includes(f))
    );
  // What PHI said of a label, in the console's words where they are known. Its own words are shown beside them.
  function explain(reason) {
    const small = /needs at least ([\d.]+) mm .* the node has ([\d.]+) mm/.exec(reason);
    if (small)
      return '条码要 ' + small[1] + ' 毫米才放得下，它的框只有 ' + small[2] + ' 毫米：把框拉大，或把字段的最长字数改小';
    if (/extends beyond the label/.test(reason)) return '条码或它两边要留的空白超出了标签的边';
    return '';
  }
  const named = reason => (/^(?:\S+: )*node (e\d+) /.exec(reason) || /\bnode (e\d+)\b/.exec(reason) || [])[1] || '';

  return {
    ...{RULES, U, M, clone, turned, seen, put, inside, move, turn, resize, samples, longest, needed},
    ...{nextID, operators, usedBy, freePlace, offers, explain, named, BELOW},
  };
})();

// Ports (labels.js): root; ui (its builders); call, stale, notify, quiet as app.js gives them; said(error) → why something failed; capabilities() → what
// PHI prints; saved(id) and left() → the page is labels.js's again.
window.createReportingLabelEditor = function (ports) {
  const {root, ui} = ports,
    {node, button, field, verbatim, heading} = ui,
    model = window.reportingLabelModel,
    {RULES, U, M, clone} = model;
  const NS = 'http://www.w3.org/2000/svg';
  const svg = (tag, attrs, text) => {
    const e = document.createElementNS(NS, tag);
    for (const [k, v] of Object.entries(attrs || {})) if (v !== undefined) e.setAttribute(k, String(v));
    if (text !== undefined) e.textContent = text;
    return e;
  };
  const $ = id => document.getElementById(id);

  // ---- words -------------------------------------------------------------------------------------------------------------------------------
  const TYPES = {text: '文字', barcode: '条码', matrix: '二维码', image: '图片', line: '线', rect: '框'};
  const KINDS = {text: '文字', integer: '整数', decimal: '小数', date: '日期'};
  const OPERATORS = {
    eq: '等于',
    ne: '不等于',
    gt: '大于',
    gte: '不小于',
    lt: '小于',
    lte: '不大于',
    empty: '没有值',
    not_empty: '有值',
  };
  // Names for codes that are known, and what they hold. Which there are is PHI's list alone; one that is not named here has PHI's name.
  const CODES = {
    code128: ['Code 128', '字母、数字和英文符号'],
    'gs1-128': ['GS1-128', '带括号的应用标识，比如 (01)09501101530003(10)ABC123'],
    code39: ['Code 39', '大写字母、数字、空格和 - . $ / + %'],
    code93: ['Code 93', '大写字母、数字、空格和 - . $ / + %'],
    codabar: ['Codabar', '数字和 - $ : / . +'],
    interleaved2of5: ['交叉 25 码', '数字，个数是双数'],
    itf14: ['ITF-14', '13 位数字，或带校验位的 14 位'],
    ean13: ['EAN-13', '12 位数字，或带校验位的 13 位'],
    ean8: ['EAN-8', '7 位数字，或带校验位的 8 位'],
    upca: ['UPC-A', '11 位数字，或带校验位的 12 位'],
    upce: ['UPC-E', '6 位数字'],
    qrcode: ['QR 码', '任何文字，也可以是中文'],
    datamatrix: ['Data Matrix', '字母、数字和英文符号'],
  };
  const SIZES = [
    [60, 40],
    [70, 50],
    [100, 50],
    [100, 100],
    [100, 150],
  ];
  const SKETCH = '蓝色的部分是草图，不是打印出来的样子。';
  const MODES = {samples: '样例值', longest: '最长的值', needed: '选填的都留空'};
  const ZOOMS = [1, 1.5, 2, 3, 4],
    STEPS = 100, // how often somebody can undo
    WAIT = 200, // ms without a change before PHI is asked
    MAX_IMAGE = 512 << 10; // doctemplates.MaxImageBytes

  // ---- what the page holds ---------------------------------------------------------------------------------------------------------------
  let d = null, // the label that is being drawn: it stays while somebody looks at something else
    shown = false, // whether the canvas is on the page
    asked = false, // whether the questions about a new label are
    list = null, // what PHI prints
    pictures = null, // {images, limit}: the tenant's images of labels
    timer = 0,
    asking = false,
    drag = null,
    panel = {shape: '', sync: []},
    listed = ''; // what the panel of the parts says
  const bytes = new Map(); // the images that were read, as data: addresses, by id

  const dirty = () => !!d && JSON.stringify(d.template) !== d.kept;
  const selected = () => (d && d.template.elements.find(el => el.id === d.selected)) || null;
  const values = t => model[d.mode](t);
  const nameOf = s => (Object.hasOwn(CODES, s) ? CODES[s][0] : s);
  const option = (value, text, own) => {
    const o = node('option', text);
    o.value = value;
    return own ? verbatim(o) : o;
  };
  const say = text => {
    const line = $('le-said');
    if (line) line.textContent = text;
  };

  // ---- a new label ---------------------------------------------------------------------------------------------------------------------------
  async function create() {
    try {
      list = await ports.capabilities();
    } catch (error) {
      if (!ports.stale(error)) ports.notify('新建标签：' + ports.said(error), 'error');
      return;
    }
    shown = false;
    asked = true;
    const form = node('form', undefined, 'panel le-new'),
      name = node('input'),
      size = node('select'),
      width = node('input'),
      height = node('input'),
      dpi = node('select'),
      wrong = node('p', undefined, 'report-wrong'),
      line = node('div', undefined, 'report-line');
    name.type = 'text';
    name.maxLength = RULES.max_name;
    name.autocomplete = 'off';
    for (const [w, h] of SIZES) size.append(option(w + 'x' + h, w + ' × ' + h + ' 毫米'));
    size.append(option('', '其他大小'));
    size.value = '100x50';
    for (const i of [width, height]) {
      i.type = 'number';
      i.min = RULES.min_side;
      i.max = RULES.max_side;
      i.step = 0.1;
    }
    for (const n of list.dpi) dpi.append(option(n, n + ' dpi'));
    const take = () => {
      if (size.value) [width.value, height.value] = size.value.split('x');
    };
    take();
    size.addEventListener('change', take);
    for (const i of [width, height])
      i.addEventListener('input', () => {
        const same = width.value + 'x' + height.value;
        size.value = [...size.options].some(o => o.value === same) ? same : '';
      });
    const measures = node('div', undefined, 'le-pair');
    measures.append(field('le-new-width', '宽（毫米）', width), field('le-new-height', '高（毫米）', height));
    wrong.setAttribute('role', 'alert');
    const go = button('开始设计', () => {}, 'btn primary', undefined, 'le-new-go');
    go.type = 'submit';
    line.append(go, button('取消', leave, 'btn', undefined, 'le-new-cancel'));
    form.noValidate = true;
    form.append(
      field('le-new-name', '名称', name),
      field('le-new-size', '标签纸的大小', size),
      measures,
      field('le-new-dpi', '打印机的分辨率', dpi),
      node('p', '分辨率写在打印机的铭牌或自检页上。标签要按打印它的那种打印机设计。', 'help'),
      wrong,
      line
    );
    form.addEventListener('submit', event => {
      event.preventDefault();
      const [w, h] = [width, height].map(i => Number(i.value)),
        fits = v => v >= RULES.min_side && v <= RULES.max_side;
      if (!name.value.trim()) return refuse(name, '请写标签的名称。');
      if (!fits(w)) return refuse(width, '宽和高要在 5 到 1000 毫米之间。');
      if (!fits(h)) return refuse(height, '宽和高要在 5 到 1000 毫米之间。');
      const template = {
        schema_version: '1.0',
        kind: 'label',
        name: name.value.trim(),
        ...{width: M(U(w)), height: M(U(h)), dpi: Number(dpi.value)},
        ...{fields: [], elements: []},
      };
      start({id: '', latest: 0, template, fresh: true});
    });
    function refuse(control, text) {
      wrong.textContent = text;
      control.focus();
    }
    ports.quiet();
    root.replaceChildren(heading('新建标签', '先说标签纸有多大，用什么打印机。以后都可以改。'), form);
    name.focus();
  }

  // ---- the label that is being drawn ---------------------------------------------------------------------------------------------------------
  // from: {id, latest, base, template, locked}. A new label has no id; base is the version it starts from; locked: PHI has its name.
  async function start(from) {
    if (dirty()) return ports.notify('有未保存的修改：先保存或放弃。', 'error');
    try {
      list = await ports.capabilities();
    } catch (error) {
      if (!ports.stale(error)) ports.notify('编辑标签：' + ports.said(error), 'error');
      return;
    }
    const template = clone(from.template);
    template.fields = template.fields || [];
    template.elements = template.elements || [];
    d = {
      ...{id: from.id, latest: from.latest, base: from.base || 0, locked: !!from.locked, template},
      // A label that nobody saved yet is unsaved work from its first element on.
      kept: from.id && !from.unsaved ? JSON.stringify(template) : from.fresh ? JSON.stringify(template) : '',
      ...{undo: [], redo: [], last: null, selected: null, choosing: false, field: null},
      ...{mode: 'samples', format: list.output_formats[0], zoom: 1, scale: 1},
      ...{pictured: null, trouble: null, busy: false},
    };
    ports.quiet();
    render();
  }
  function resume() {
    if (!d) return;
    ports.quiet();
    render();
  }
  function drop() {
    clearTimeout(timer);
    d = null;
    shown = asked = false;
  }

  // One step that can be undone. A change that goes on with the last one (typing in one box) has its key and is one step with it.
  function edit(change, key) {
    const next = clone(d.template);
    if (change(next) === false || JSON.stringify(next) === JSON.stringify(d.template)) return panels();
    if (!key || key !== d.last) {
      d.undo.push({template: d.template, selected: d.selected});
      if (d.undo.length > STEPS) d.undo.shift();
    }
    d.last = key || null;
    d.redo = [];
    d.template = next;
    changed();
  }
  const editElement = (change, key) =>
    edit(t => {
      const el = t.elements.find(x => x.id === d.selected);
      return el ? change(el, t) : false;
    }, key);
  function step(from, to) {
    if (!from.length) return;
    to.push({template: d.template, selected: d.selected});
    // What was selected then is selected again: a deletion that is taken back is where somebody goes on.
    const back = from.pop();
    Object.assign(d, {template: back.template, selected: back.selected, last: null});
    if (!selected()) d.selected = null;
    changed();
    say(from === d.undo ? '已撤销。' : '已重做。');
  }
  const undo = () => step(d.undo, d.redo),
    redo = () => step(d.redo, d.undo);
  function changed() {
    fit();
    paint();
    panels();
    actions();
    later();
    const el = selected();
    say(el ? where(el) : '');
  }
  function select(id, focus) {
    d.choosing = false;
    d.selected = id;
    paint();
    panels();
    actions();
    const el = selected();
    state();
    if (el) say(where(el));
    if (focus && id) items.get(id)?.focus({preventScroll: true});
  }
  // A turned box may lie on half a tenth, which is less than a printer's dot: people read whole ones.
  const tenths = half => Math.floor(half / 2) / 10;
  function where(el) {
    const s = model.seen(el);
    return '左 ' + tenths(s.left) + '，上 ' + tenths(s.top) + '，宽 ' + el.width + '，高 ' + el.height + ' 毫米';
  }

  function add(type, more) {
    if (d.template.elements.length >= RULES.max_elements) return ports.notify('一个标签最多 100 个元素。', 'error');
    const id = model.nextID(d.template),
      linear = model.offers(list, 'barcode'),
      square = model.offers(list, 'matrix'),
      first = (all, id) => (all.find(s => s.id === id) || all[0]).id;
    if ((type === 'barcode' && !linear.length) || (type === 'matrix' && !square.length))
      return ports.notify('PHI 没有这里的打印机都能打印的条码。', 'error');
    const made = {
      text: () => [400, 50, {text: '文字', font_size: 10}],
      barcode: () => [400, 150, {text: '12345678', symbology: first(linear, 'code128'), human_readable: true}],
      matrix: () => {
        const symbology = first(square, 'qrcode');
        return [200, 200, {text: '12345678', symbology, ...(symbology === 'qrcode' ? {ecc: 'M'} : {})}];
      },
      image: () => [200, 200, {}],
      line: () => [400, 5, {}],
      rect: () => [400, 200, {border: 0.3}],
    }[type]();
    const [w, h, own] = [...made.slice(0, 2), {...made[2], ...more}];
    if (own.field) delete own.text;
    edit(t => {
      const el = {id, type, x: 0, y: 0, width: M(own.w || w), height: M(own.h || h), ...own};
      delete el.w;
      delete el.h;
      const size = {
        width: Math.min(U(el.width), U(t.width) - 20),
        height: Math.min(U(el.height), U(t.height) - 20),
      };
      model.put(t, el, {
        ...model.freePlace(t, size.width, size.height + (el.human_readable ? model.BELOW : 0)),
        ...size,
      });
      t.elements.push(el);
    });
    select(id, true);
  }
  function duplicate() {
    const el = selected();
    if (!el) return;
    if (d.template.elements.length >= RULES.max_elements) return ports.notify('一个标签最多 100 个元素。', 'error');
    const id = model.nextID(d.template);
    edit(t => {
      const copy = {...clone(el), id},
        s = model.seen(el);
      // Beside the one it is made from, on the side where the label has room.
      const by = (at, size, room) => (at + size + 40 <= room ? 40 : -40);
      model.put(t, copy, {
        left: s.left + by(s.left, s.width, 2 * U(t.width)),
        top: s.top + by(s.top, s.height, 2 * U(t.height)),
        width: U(el.width),
        height: U(el.height),
      });
      t.elements.push(copy);
    });
    select(id, true);
  }
  function remove() {
    const el = selected();
    if (!el) return;
    const at = d.template.elements.indexOf(el);
    edit(t => void t.elements.splice(at, 1));
    select(null);
    say('元素 ' + el.id + ' 已删除，可以撤销。');
    $('le-desk')?.focus({preventScroll: true});
  }

  // ---- PHI's picture --------------------------------------------------------------------------------------------------------------------------
  const wanted = () => JSON.stringify([d.template, d.mode, d.format]);
  function later() {
    clearTimeout(timer);
    timer = setTimeout(draw, WAIT);
    state();
  }
  async function draw() {
    if (!shown || !d || asking) return; // whoever is asking looks again when it is done
    const v = d,
      key = wanted();
    if (!v.template.elements.length) {
      v.pictured = v.trouble = null;
      paint();
      return state();
    }
    if ((v.pictured && v.pictured.key === key) || (v.trouble && v.trouble.key === key)) return state();
    asking = true;
    const template = v.template,
      given = values(template);
    try {
      const raw = await ports.call('/labels/previews', {
        method: 'POST',
        body: {template, values: given, output_format: v.format},
        binary: 'image/png',
      });
      const href = await readable('image/png', raw);
      v.pictured = {key, template, values: given, href};
      v.trouble = null;
    } catch (error) {
      if (ports.stale(error)) return;
      v.trouble = {key, error};
    } finally {
      asking = false;
    }
    if (d !== v || !shown) return;
    paint();
    panels();
    if (wanted() === key) state();
    else later();
  }
  // The bytes as an address the page can show; what is no picture is not shown.
  async function readable(media, raw) {
    let text = '';
    for (const b of raw) text += String.fromCharCode(b);
    const href = 'data:' + media + ';base64,' + btoa(text),
      img = new Image();
    img.src = href;
    if (img.decode)
      await img.decode().catch(() => {
        throw Object.assign(new Error('INVALID_RESPONSE'), {status: 0, code: 'INVALID_RESPONSE'});
      });
    return href;
  }
  // Which element a refusal is about, when it says so.
  const accused = () => {
    const l = d.trouble && d.trouble.error.label;
    return l ? l.element || (l.reason ? model.named(l.reason) : '') : '';
  };
  function state() {
    const line = $('le-state'),
      box = $('le-trouble');
    if (!line || !d) return;
    const key = wanted(),
      trouble = d.trouble && d.trouble.key === key ? d.trouble.error : null;
    line.textContent = !d.template.elements.length
      ? '先往标签上加一个元素。'
      : trouble
        ? SKETCH
        : d.pictured && d.pictured.key === key
          ? 'PHI 画的，打印出来就是这个样子。'
          : 'PHI 正在画…';
    if (!trouble) {
      if (!d.trouble) box.replaceChildren();
      return;
    }
    const l = trouble.label,
      own = l && l.reason ? l.reason : '',
      why = own ? model.explain(own) || l.text : ports.said(trouble),
      id = accused(),
      words = (own && id ? '元素 ' + id + '：' : '') + why,
      tools = node('div', undefined, 'report-line');
    if (id && id !== d.selected && d.template.elements.some(el => el.id === id))
      tools.append(button('选中这个元素', () => select(id, true), 'btn small', undefined, 'le-accused'));
    if (!l || (l.phi && l.code !== 'PHI_REFUSED'))
      tools.append(
        button(
          '再试一次',
          () => {
            d.trouble = null;
            later();
          },
          'btn small',
          'refresh',
          'le-again'
        )
      );
    // The words are read out when they change, not whenever something is selected. PHI's own stand by themselves: they are not the console's
    // to translate.
    let text = box.firstChild;
    if (!text || text.said !== words + own) {
      text = node('div');
      text.said = words + own;
      text.setAttribute('role', 'alert');
      text.append(node('p', words, 'report-wrong'));
      if (own) text.append(verbatim(node('code', own)));
    }
    if (text !== box.firstChild) box.replaceChildren(text);
    while (text.nextSibling) text.nextSibling.remove();
    if (tools.childNodes.length) box.append(tools);
  }

  // ---- the canvas ------------------------------------------------------------------------------------------------------------------------------
  const items = new Map(); // element id → its group on the canvas
  let canvas = null,
    layers = null;
  const MARGIN = 14; // pixels around the label, for the handles
  function fit() {
    const desk = $('le-desk');
    if (!desk || !d) return;
    const w = (desk.offsetWidth || 700) - 2 * MARGIN - 6,
      h = Math.max(260, 0.62 * (window.innerHeight || 768)) - 2 * MARGIN,
      least = Math.min(w / U(d.template.width), h / U(d.template.height), 1.2);
    d.scale = least * d.zoom; // pixels a tenth
  }
  function build() {
    canvas = svg('svg', {id: 'le-canvas', translate: 'no', focusable: 'false'});
    layers = {};
    for (const n of ['paper', 'picture', 'sketch', 'items', 'guides', 'handles']) {
      layers[n] = svg('g', {class: 'le-' + n});
      canvas.append(layers[n]);
    }
    items.clear();
    canvas.addEventListener('pointerdown', grab);
    canvas.addEventListener('pointermove', pull);
    canvas.addEventListener('pointerup', () => release(true));
    canvas.addEventListener('pointercancel', () => release(false));
    return canvas;
  }
  const rotated = el => {
    if (!el.rotation) return undefined;
    return 'rotate(' + el.rotation + ' ' + (U(el.x) + U(el.width) / 2) + ' ' + (U(el.y) + U(el.height) / 2) + ')';
  };
  // An element as the page draws it until PHI has: near enough to work with. The colour says that it is not the print.
  function sketch(el, given) {
    const x = U(el.x),
      y = U(el.y),
      w = U(el.width),
      h = U(el.height),
      g = svg('g', {transform: rotated(el)}),
      text = el.field ? given[el.field] || '' : el.text || '';
    const at = (align, size, top, line, bold) =>
      svg(
        'text',
        {
          x: align === 'right' ? x + w : align === 'center' ? x + w / 2 : x,
          y: top,
          'font-size': size,
          'font-weight': bold ? 700 : undefined,
          'text-anchor': align === 'right' ? 'end' : align === 'center' ? 'middle' : undefined,
        },
        line
      );
    if (el.type === 'text') {
      const size = (el.font_size * 254) / 72;
      text.split('\n').forEach((line, i) => g.append(at(el.align, size, y + size * (0.82 + 1.2 * i), line, el.bold)));
    } else if (el.type === 'barcode' && text) {
      // Some bars, as wide as the box: how wide they are printed only PHI knows.
      let path = '';
      const unit = w / 67;
      for (let i = 4; i < 63; i += 3 + (i % 4))
        path +=
          'M' + (x + i * unit) + ' ' + y + 'h' + (1 + (i % 3)) * unit + 'v' + h + 'h-' + (1 + (i % 3)) * unit + 'z';
      g.append(svg('path', {d: path}));
      if (el.human_readable) g.append(at('center', 24, y + h + 22, text));
    } else if (el.type === 'matrix' && text) {
      const side = Math.min(w, h) * 0.8,
        [left, top, unit] = [x + (w - side) / 2, y + (h - side) / 2, side / 10];
      let path = '';
      for (let i = 0; i < 100; i++)
        if ((i * 7 + ((i / 10) | 0) * 3) % 5 < 2 || i < 3 || (i % 10 < 1 && i < 30))
          path +=
            'M' +
            (left + (i % 10) * unit) +
            ' ' +
            (top + ((i / 10) | 0) * unit) +
            'h' +
            unit +
            'v' +
            unit +
            'h-' +
            unit +
            'z';
      g.append(svg('path', {d: path}));
    } else if (el.type === 'image') {
      const href = el.image && bytes.get(el.image.id);
      if (href) g.append(svg('image', {x, y, width: w, height: h, href}));
      else
        g.append(
          svg('path', {class: 'le-stroke', d: 'M' + x + ' ' + y + 'h' + w + 'v' + h + 'h-' + w + 'zl' + w + ' ' + h})
        );
      if (el.image && !href) picture(el.image.id);
    } else if (el.type === 'line') g.append(svg('rect', {x, y, width: w, height: h}));
    else if (el.type === 'rect') g.append(frame(el, 'le-stroke'));
    return g;
  }
  const frame = (el, className, more = 0) => {
    const b = U(el.border);
    return svg('rect', {
      class: className,
      x: U(el.x) + b / 2,
      y: U(el.y) + b / 2,
      width: U(el.width) - b,
      height: U(el.height) - b,
      'stroke-width': b + more,
    });
  };
  // Paper over what PHI's picture shows of an element that is no longer there, or not like that. The picture is in the printer's dots, which
  // lie up to one dot beside the element's own edges.
  function patch(el) {
    if (el.type === 'rect') return frame(el, 'le-unframe', 4);
    return svg('rect', {
      class: 'le-patch',
      transform: rotated(el),
      x: U(el.x) - 2,
      y: U(el.y) - 2,
      width: U(el.width) + 4,
      height: U(el.height) + 4 + (el.human_readable ? model.BELOW : 0),
    });
  }
  function paint(t = d && d.template, lines = []) {
    if (!shown || !canvas || !t) return;
    const W = U(t.width),
      H = U(t.height),
      s = d.scale,
      m = MARGIN / s,
      given = values(t),
      bad = accused(),
      here = document.activeElement;
    canvas.setAttribute('width', Math.round(W * s + 2 * MARGIN));
    canvas.setAttribute('height', Math.round(H * s + 2 * MARGIN));
    canvas.setAttribute('viewBox', [-m, -m, W + 2 * m, H + 2 * m].join(' '));
    layers.paper.replaceChildren(svg('rect', {x: 0, y: 0, width: W, height: H}));
    const p = d.pictured;
    let image = layers.picture.firstChild;
    if (!p) image?.remove();
    else {
      if (!image) layers.picture.append((image = svg('image', {id: 'le-picture', preserveAspectRatio: 'none'})));
      if (image.getAttribute('href') !== p.href) image.setAttribute('href', p.href);
      for (const [k, v] of Object.entries({x: 0, y: 0, width: U(p.template.width), height: U(p.template.height)}))
        image.setAttribute(k, v);
    }
    // What the picture does not show as it is now.
    const like = (el, all) => JSON.stringify([el, el.field ? all[el.field] || '' : '']);
    const before = new Map(p ? p.template.elements.map(el => [el.id, el]) : []),
      now = new Map(t.elements.map(el => [el.id, el])),
      same = id => before.has(id) && now.has(id) && like(before.get(id), p.values) === like(now.get(id), given);
    layers.sketch.replaceChildren(
      ...[...before.values()].filter(el => !same(el.id)).map(patch),
      ...t.elements.filter(el => !same(el.id)).map(el => sketch(el, given))
    );
    for (const [id, g] of items)
      if (!now.has(id)) {
        g.remove();
        items.delete(id);
      }
    for (const el of t.elements) {
      const v = model.seen(el);
      let g = items.get(el.id);
      if (!g) {
        g = svg('g', {'data-element': el.id, role: 'button', tabindex: 0, 'aria-labelledby': 'le-item-' + el.id});
        g.append(svg('rect'));
        g.addEventListener('focus', () => {
          if (!drag && d.selected !== el.id) select(el.id);
        });
        items.set(el.id, g);
      }
      if (g.parentNode !== layers.items) layers.items.append(g);
      g.setAttribute('aria-pressed', String(el.id === d.selected));
      g.setAttribute(
        'class',
        ['le-item', el.id === d.selected && 'on', (el.id === bad || !model.inside(t, el)) && 'bad', el.when && 'maybe']
          .filter(Boolean)
          .join(' ')
      );
      for (const [k, n] of Object.entries({x: v.left / 2, y: v.top / 2, width: v.width / 2, height: v.height / 2}))
        g.firstChild.setAttribute(k, n);
    }
    layers.guides.replaceChildren(
      ...lines.map(l =>
        svg('line', l.x === undefined ? {x1: -m, x2: W + m, y1: l.y, y2: l.y} : {y1: -m, y2: H + m, x1: l.x, x2: l.x})
      )
    );
    const on = t.elements.find(el => el.id === d.selected);
    layers.handles.replaceChildren(...(on ? handles(on, s) : []));
    if (here && items.has(here.dataset?.element) && document.activeElement !== here) here.focus({preventScroll: true});
  }
  function handles(el, s) {
    const v = model.seen(el),
      size = 9 / s,
      [x, y, w, h] = [v.left / 2, v.top / 2, v.width / 2, v.height / 2];
    return ['nw', 'n', 'ne', 'e', 'se', 's', 'sw', 'w']
      .filter(dir => {
        // Where the element is too small for all of them the corners give way, and of a line both of its sides.
        const [wide, tall] = [w * s > 28, h * s > 28];
        if (el.type === 'line' && dir.length === 2) return false;
        if (dir === 'n' || dir === 's') return wide && (el.type !== 'line' || h > w);
        if (dir === 'e' || dir === 'w') return el.type === 'line' ? w >= h : tall || h * s < 18;
        return h * s >= 18 || dir === 'se';
      })
      .map(dir =>
        svg('rect', {
          'data-dir': dir,
          class: 'le-handle le-' + dir,
          width: size,
          height: size,
          x: x + (dir.includes('w') ? 0 : dir.includes('e') ? w : w / 2) - size / 2,
          y: y + (dir.includes('n') ? 0 : dir.includes('s') ? h : h / 2) - size / 2,
        })
      );
  }

  // ---- the pointer -------------------------------------------------------------------------------------------------------------------------------
  // What is under it: the smallest of what lies there, and a frame only when nothing lies in it.
  function under(ev) {
    const box = canvas.getBoundingClientRect(),
      s = d.scale,
      x = 2 * ((ev.clientX - box.left - MARGIN) / s),
      y = 2 * ((ev.clientY - box.top - MARGIN) / s),
      near = 10 / s; // five pixels
    return d.template.elements
      .map(el => ({el, v: model.seen(el)}))
      .filter(
        ({v}) => x >= v.left - near && x <= v.left + v.width + near && y >= v.top - near && y <= v.top + v.height + near
      )
      .sort(
        (a, b) => (a.el.type === 'rect') - (b.el.type === 'rect') || a.v.width * a.v.height - b.v.width * b.v.height
      )
      .map(({el}) => el)[0];
  }
  function grab(ev) {
    if (ev.button || !d) return;
    const dir = ev.target.getAttribute?.('data-dir') || '',
      el = dir ? selected() : under(ev);
    ev.preventDefault();
    select(el ? el.id : null, true);
    if (!el) return;
    drag = {id: el.id, dir, x: ev.clientX, y: ev.clientY, next: null};
    try {
      canvas.setPointerCapture(ev.pointerId);
    } catch (_) {
      // Without it the drag ends where the pointer leaves the canvas.
    }
  }
  function pull(ev) {
    if (!drag) return;
    const px = [ev.clientX - drag.x, ev.clientY - drag.y];
    if (!drag.next && Math.hypot(...px) < 3) return;
    let [dx, dy] = px.map(n => Math.round(n / d.scale));
    // With Shift a move stays on the line it began on.
    if (ev.shiftKey && !drag.dir) Math.abs(dx) > Math.abs(dy) ? (dy = 0) : (dx = 0);
    const {t, lines} = dragged(dx, dy, !ev.altKey);
    drag.next = t;
    paint(t, lines);
    $('le-state').textContent = SKETCH;
    say(where(t.elements.find(el => el.id === drag.id)));
  }
  // The label with the drag so far. The edges and the middle of what is moved go to those of the label and of the others when they are near.
  function dragged(dx, dy, snap) {
    const apply = (x, y) => {
      const t = clone(d.template),
        el = t.elements.find(v => v.id === drag.id);
      if (drag.dir) model.resize(t, el, drag.dir, x, y);
      else model.move(t, el, x, y);
      return {t, v: model.seen(el)};
    };
    let {t, v} = apply(dx, dy);
    if (!snap) return {t, lines: []};
    const near = 12 / d.scale; // six pixels, in half tenths
    const others = d.template.elements.filter(el => el.id !== drag.id).map(model.seen),
      dir = drag.dir;
    // Along one axis: the edges that move, and where they could go.
    const closest = (at, size, all, whole, back, on) => {
      if (dir && !dir.includes(back) && !dir.includes(on)) return null;
      const edges = dir ? [dir.includes(back) ? at : at + size] : [at, at + size / 2, at + size],
        places = [0, whole / 2, whole, ...all.flatMap(o => [o.at, o.at + o.size / 2, o.at + o.size])];
      let best = null;
      for (const e of edges)
        for (const p of places)
          if (Math.abs(p - e) <= near && (!best || Math.abs(p - e) < Math.abs(best.by))) best = {by: p - e, place: p};
      return best;
    };
    const X = closest(
        v.left,
        v.width,
        others.map(o => ({at: o.left, size: o.width})),
        2 * U(t.width),
        'w',
        'e'
      ),
      Y = closest(
        v.top,
        v.height,
        others.map(o => ({at: o.top, size: o.height})),
        2 * U(t.height),
        'n',
        's'
      );
    if (!X && !Y) return {t, lines: []};
    ({t, v} = apply(dx + (X ? Math.trunc(X.by / 2) : 0), dy + (Y ? Math.trunc(Y.by / 2) : 0)));
    const meets = (at, size, place) => [at, at + size / 2, at + size].some(e => Math.abs(e - place) <= 1);
    return {
      t,
      lines: [
        ...(X && meets(v.left, v.width, X.place) ? [{x: X.place / 2}] : []),
        ...(Y && meets(v.top, v.height, Y.place) ? [{y: Y.place / 2}] : []),
      ],
    };
  }
  function release(keep) {
    const done = drag;
    drag = null;
    if (!done || !d) return;
    if (keep && done.next) edit(t => void Object.assign(t, clone(done.next)));
    else if (done.next) {
      paint();
      state();
    }
  }

  // ---- the keyboard ------------------------------------------------------------------------------------------------------------------------------
  const ARROWS = {ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1]};
  function keys(ev) {
    if (!d || !shown || root.hidden) return;
    const typing = ev.target.matches('textarea, input:not([type="checkbox"])'),
      command = ev.ctrlKey || ev.metaKey,
      key = ev.key.toLowerCase();
    if (ev.key === 'Escape' && drag) {
      release(false);
      return;
    }
    if (typing) return;
    let done = true;
    if (command && key === 'z') (ev.shiftKey ? redo : undo)();
    else if (command && key === 'y') redo();
    else if (command && key === 'd' && selected()) duplicate();
    else if (command || !$('le-desk').contains(ev.target)) done = false;
    else if (ev.key === 'Escape') {
      select(null);
      $('le-desk').focus({preventScroll: true});
    } else if ((ev.key === 'Delete' || ev.key === 'Backspace') && selected()) remove();
    else if (ARROWS[ev.key] && selected()) {
      const [dx, dy] = ARROWS[ev.key].map(n => n * (ev.shiftKey ? 10 : 1));
      editElement((el, t) => model.move(t, el, dx, dy), 'move ' + d.selected);
    } else done = false;
    if (done) ev.preventDefault();
  }

  // ---- the panels -----------------------------------------------------------------------------------------------------------------------------------
  // The panel is made anew only when it has other controls than before; else its values are set. Who tabs out of a box keeps their place.
  function panels() {
    if (!shown || !d) return;
    const el = selected(),
      t = d.template,
      shape = JSON.stringify([
        d.choosing,
        el && [el.id, el.type, el.symbology, el.field || '', !!el.when, el.when && [el.when.field, el.when.operator]],
        el && el.type === 'image' && [el.image, pictures && pictures.images.map(v => [v.id, bytes.has(v.id)])],
        d.choosing && pictures && pictures.images.map(v => [v.id, bytes.has(v.id)]),
        el && t.fields.map(f => [f.name, f.label, f.type, !!f.required]),
      ]);
    keepFocus(() => {
      parts();
      if (shape !== panel.shape) {
        panel = {shape, sync: []};
        properties(el);
      }
    });
    for (const f of panel.sync) f();
  }
  function keepFocus(work) {
    const here = document.activeElement,
      id = here && here.id && root.contains(here) ? here.id : '';
    work();
    if (id && document.activeElement !== $(id)) $(id)?.focus({preventScroll: true});
  }
  // A control that shows a value of the label: read gives it, write takes what somebody chose. An input that changes while somebody types is
  // one step however long they type.
  function bound(control, read, write, live) {
    const sync = () => {
      const v = read();
      if (control.type === 'checkbox') control.checked = !!v;
      else if (control.value !== String(v)) control.value = v;
    };
    control.addEventListener(live ? 'input' : 'change', () =>
      write(control.type === 'checkbox' ? control.checked : control.value)
    );
    panel.sync.push(sync);
    sync();
    return control;
  }
  function number(id, name, read, write, least, most, unit = 0.1) {
    const i = node('input');
    i.type = 'number';
    i.step = unit;
    if (least !== undefined) i.min = least;
    if (most !== undefined) i.max = most;
    bound(i, read, v => {
      const n = Number(v);
      if (v === '' || !Number.isFinite(n)) return panels();
      write(Math.min(Math.max(n, least ?? -Infinity), most ?? Infinity));
    });
    return field(id, name, i);
  }
  function choice(id, name, options, read, write) {
    const s = node('select');
    s.append(...options);
    return field(id, name, bound(s, read, write));
  }
  function check(id, text, read, write) {
    const label = node('label', undefined, 'le-check'),
      i = node('input');
    i.type = 'checkbox';
    i.id = id;
    label.append(bound(i, read, write), node('span', text));
    return label;
  }
  function section(title, ...more) {
    const s = node('div', undefined, 'le-section');
    if (title) s.append(node('h3', title));
    s.append(...more.filter(Boolean));
    return s;
  }
  const pair = (...more) => {
    const p = node('div', undefined, 'le-pair');
    p.append(...more);
    return p;
  };
  const get =
    (key, none = '') =>
    () => {
      const el = selected();
      return el && el[key] !== undefined ? el[key] : none;
    };
  // Setting a value to what it is when it is absent takes it away: the label holds no setting that says nothing.
  const set = (key, none) => v =>
    editElement(el => {
      if (v === none) delete el[key];
      else el[key] = v;
    });

  function properties(el) {
    const box = $('le-properties');
    if (!box) return;
    if (d.choosing) return box.replaceChildren(node('h2', '选一张图片'), ...chooser(null));
    if (!el) return box.replaceChildren(node('h2', '标签的设置'), ...labelPanel());
    const head = node('div', undefined, 'le-head'),
      title = node('h2', TYPES[el.type]),
      tools = node('span');
    title.append(' ', verbatim(node('code', el.id)));
    tools.append(
      button('复制', duplicate, 'btn small', 'copy', 'le-copy'),
      ' ',
      button('删除', remove, 'btn small', 'trash', 'le-remove')
    );
    head.append(title, tools);
    box.replaceChildren(head);
    if (['text', 'barcode', 'matrix'].includes(el.type)) box.append(content(el));
    if (el.type === 'text')
      box.append(
        section(
          '字',
          pair(
            number(
              'le-size',
              '字号（磅）',
              get('font_size'),
              v => sized(Math.round(v)),
              RULES.min_font,
              RULES.max_font,
              1
            ),
            aligned('left')
          ),
          check('le-bold', '加粗', get('bold', false), set('bold', false))
        )
      );
    if (el.type === 'barcode' || el.type === 'matrix') box.append(code(el));
    if (el.type === 'image') box.append(section('图片', ...chooser(el)));
    if (el.type === 'rect')
      box.append(
        section(
          '线条',
          number('le-border', '粗细（毫米）', get('border'), v =>
            editElement(x => {
              x.border = M(Math.max(1, Math.min(U(v), Math.floor(Math.min(U(x.width), U(x.height)) / 2))));
            })
          )
        )
      );
    box.append(place(el), condition(el));
  }
  function sized(size) {
    editElement((el, t) => {
      el.font_size = size;
      const s = model.seen(el);
      model.put(t, el, {left: s.left, top: s.top, width: U(el.width), height: U(el.height)});
    });
  }
  const aligned = none =>
    choice(
      'le-align',
      '对齐',
      [option('left', '靠左'), option('center', '居中'), option('right', '靠右')],
      get('align', none),
      set('align', none)
    );
  function content() {
    const fields = d.template.fields,
      el = selected();
    const box = section(
      '内容',
      choice(
        'le-content',
        '印什么',
        [
          option('', '固定的文字'),
          ...fields.map(f => option(f.name, f.label, true)),
          ...(fields.length < RULES.max_fields ? [option(' ', '新的字段…')] : []),
        ],
        get('field'),
        v => {
          if (v === ' ') return openField('', d.selected);
          editElement(x => {
            if (v) {
              delete x.text;
              x.field = v;
            } else {
              const f = fields.find(o => o.name === x.field);
              delete x.field;
              x.text = (f && f.sample) || '文字';
            }
          });
        }
      )
    );
    if (el.field) box.append(node('p', '每次打印时由业务系统给出这个值。', 'help'));
    else {
      const i = node(el.type === 'text' ? 'textarea' : 'input');
      if (el.type === 'text') i.rows = 2;
      else i.type = 'text';
      i.maxLength = RULES.max_text;
      i.autocomplete = 'off';
      box.append(
        field(
          'le-text',
          '文字',
          bound(
            i,
            get('text'),
            v =>
              editElement((x, t) => {
                x.text = v;
                const s = model.seen(x);
                if (x.type === 'text')
                  model.put(t, x, {left: s.left, top: s.top, width: U(x.width), height: U(x.height)});
              }, 'text ' + el.id),
            true
          )
        )
      );
    }
    return box;
  }
  function code(el) {
    const known = model.offers(list, el.type),
      now = known.find(s => s.id === el.symbology),
      holds = Object.hasOwn(CODES, el.symbology) ? CODES[el.symbology][1] : '';
    const options = known.map(s => option(s.id, nameOf(s.id)));
    if (!now) options.push(option(el.symbology, nameOf(el.symbology) + '（这里的打印机不能都打印）'));
    const box = section(
      '码',
      choice('le-code', '种类', options, get('symbology'), v =>
        editElement(x => {
          x.symbology = v;
          if (v !== 'qrcode') delete x.ecc;
          else x.ecc = x.ecc || 'M';
        })
      )
    );
    if (holds) box.append(node('p', '能装：' + holds, 'help'));
    else if (now && now.data) box.append(verbatim(node('p', now.data, 'help')));
    if (el.type === 'barcode')
      box.append(
        check('le-readable', '在条码下面印出内容', get('human_readable', false), set('human_readable', false)),
        node('p', '印出的内容在框的下面，要在那里留出大约 3 毫米。', 'help'),
        aligned('center')
      );
    if (el.symbology === 'qrcode')
      box.append(
        choice(
          'le-ecc',
          '弄脏后还能读多少',
          [option('L', '7%'), option('M', '15%'), option('Q', '25%'), option('H', '30%')],
          get('ecc', 'M'),
          set('ecc')
        )
      );
    return box;
  }
  function place(el) {
    const W = d.template.width,
      H = d.template.height;
    const seen = side => () => {
      const x = selected();
      return x ? tenths(model.seen(x)[side]) : '';
    };
    const put = change =>
      editElement((x, t) => {
        const s = model.seen(x);
        model.put(t, x, {left: s.left, top: s.top, width: U(x.width), height: U(x.height), ...change});
      });
    const box = section(
      '位置和大小（毫米）',
      pair(
        number('le-x', '离左边', seen('left'), v => put({left: Math.round(v * 20)}), 0, W),
        number('le-y', '离上边', seen('top'), v => put({top: Math.round(v * 20)}), 0, H)
      ),
      pair(
        number('le-width', '宽', get('width'), v => put({width: U(v)}), 0.1, RULES.max_side),
        number('le-height', '高', get('height'), v => put({height: U(v)}), 0.1, RULES.max_side)
      )
    );
    if (el.type === 'line') box.append(node('p', '线的短边就是它的粗细。', 'help'));
    else if (el.type !== 'rect')
      box.append(
        choice(
          'le-turn',
          '旋转（顺时针）',
          [0, 90, 180, 270].filter(n => list.rotations.includes(n)).map(n => option(n, n + '°')),
          get('rotation', 0),
          v => editElement((x, t) => model.turn(t, x, Number(v)))
        ),
        node('p', '宽和高是转之前的。', 'help')
      );
    return box;
  }
  function condition(el) {
    const fields = d.template.fields;
    if (!fields.length && !el.when)
      return section(
        '什么时候打印',
        node('p', '每次都打印。标签有了字段以后，可以改成只在某个字段是某个值时打印。', 'help')
      );
    const start = f => {
      const operator = f.required ? model.operators(f)[0] : 'not_empty';
      return {field: f.name, operator, ...(operator === 'not_empty' ? {} : {value: f.sample || ''})};
    };
    const box = section(
      '什么时候打印',
      check(
        'le-when',
        '只在条件成立时打印',
        () => !!selected()?.when,
        on =>
          editElement(x => {
            if (on) x.when = start(fields[0]);
            else delete x.when;
          })
      )
    );
    if (!el.when) return box;
    const f = fields.find(x => x.name === el.when.field),
      part = key => () => selected()?.when?.[key] ?? '';
    box.append(
      choice(
        'le-when-field',
        '字段',
        fields.map(x => option(x.name, x.label, true)),
        part('field'),
        v => editElement(x => void (x.when = start(fields.find(o => o.name === v))))
      ),
      choice(
        'le-when-operator',
        '条件',
        (f ? model.operators(f) : [el.when.operator]).map(o => option(o, OPERATORS[o])),
        part('operator'),
        v =>
          editElement(x => {
            x.when.operator = v;
            if (/empty$/.test(v)) delete x.when.value;
            else x.when.value = x.when.value || (f && f.sample) || '';
          })
      )
    );
    if (!/empty$/.test(el.when.operator)) {
      const i = node('input');
      i.type = 'text';
      i.autocomplete = 'off';
      box.append(
        field(
          'le-when-value',
          '值',
          bound(i, part('value'), v => editElement(x => void (x.when.value = v)))
        )
      );
    }
    box.append(node('p', '画布上用虚线框住它：不满足条件时它不在图里。', 'help'));
    return box;
  }
  function labelPanel() {
    const t = d.template,
      name = node('input');
    name.type = 'text';
    name.maxLength = RULES.max_name;
    name.autocomplete = 'off';
    name.readOnly = d.locked;
    const size = key => v => edit(x => void (x[key] = M(U(v))));
    return [
      section(
        '',
        field(
          'le-name',
          '名称',
          bound(
            name,
            () => d.template.name || '',
            v => edit(x => void (x.name = v.trim()))
          )
        ),
        d.locked && node('p', 'PHI 已经有这个标签，名称不能再改。', 'help'),
        pair(
          number('le-label-width', '宽（毫米）', () => d.template.width, size('width'), RULES.min_side, RULES.max_side),
          number(
            'le-label-height',
            '高（毫米）',
            () => d.template.height,
            size('height'),
            RULES.min_side,
            RULES.max_side
          )
        ),
        choice(
          'le-dpi',
          '打印机的分辨率',
          [...new Set([...list.dpi, t.dpi])].map(n => option(n, n + ' dpi')),
          () => d.template.dpi,
          v => edit(x => void (x.dpi = Number(v)))
        )
      ),
      node('p', '点一下标签上的元素，这里就是它的设置。', 'help'),
    ];
  }

  // ---- images -------------------------------------------------------------------------------------------------------------------------------------
  const validImage = v =>
    !!v &&
    /^[a-f0-9]{32}$/.test(v.id) &&
    /^[a-f0-9]{64}$/.test(v.sha256) &&
    ['png', 'jpeg'].includes(v.format) &&
    v.width > 0;
  const refused = () => Object.assign(new Error('INVALID_RESPONSE'), {status: 0, code: 'INVALID_RESPONSE'});
  let reads = null;
  const images = () => (pictures ? null : (reads = reads || readImages().finally(() => (reads = null))));
  async function readImages() {
    try {
      const v = await ports.call('/labels/images');
      if (!Array.isArray(v.images) || !v.images.every(validImage)) throw refused();
      pictures = {images: v.images, limit: v.limit};
    } catch (error) {
      if (!ports.stale(error)) ports.notify('图片没有读到：' + ports.said(error), 'error');
      return;
    }
    panels();
  }
  // The bytes of an image, read once; what waits for them is drawn again.
  const reading = new Set();
  async function picture(id) {
    if (bytes.has(id) || reading.has(id)) return;
    reading.add(id);
    try {
      await images();
      const known = pictures && pictures.images.find(v => v.id === id);
      if (!known) return;
      const media = known.format === 'jpeg' ? 'image/jpeg' : 'image/png';
      bytes.set(id, await readable(media, await ports.call('/labels/images/' + id + '/content', {binary: media})));
      paint();
      panels();
    } catch (error) {
      // The place stays empty: PHI's picture shows the image, or says that it is gone.
      if (ports.stale(error)) return;
    } finally {
      reading.delete(id);
    }
  }
  function chooser(el) {
    const file = node('input');
    file.type = 'file';
    file.accept = 'image/png,image/jpeg';
    file.hidden = true;
    file.id = 'le-image-file';
    file.addEventListener('change', () => {
      const chosen = file.files[0];
      file.value = '';
      if (chosen) upload(chosen);
    });
    const out = [
      button('上传图片', () => file.click(), 'btn small', 'upload', 'le-image-new'),
      file,
      node('p', 'PNG 或 JPEG，最多 512 KiB，每边最多 2000 像素。标签打印机只有黑白：黑白分明的图最清楚。', 'help'),
    ];
    if (!pictures) {
      images();
      return [node('p', '正在读取…', 'help'), ...out];
    }
    const grid = node('div', undefined, 'le-images');
    for (const v of pictures.images) {
      const one = node('div', undefined, 'le-image'),
        pick = button('', () => use(v), 'le-thumb', undefined, 'le-image-' + v.id.slice(0, 8)),
        on = !!el && !!el.image && el.image.id === v.id;
      pick.setAttribute('aria-pressed', String(on));
      pick.setAttribute('aria-label', '图片，' + v.width + ' × ' + v.height + ' 像素');
      const href = bytes.get(v.id);
      if (href) {
        const img = node('img');
        img.alt = '';
        img.src = href;
        pick.append(img);
      } else picture(v.id);
      const drop = button('', () => discard(v), 'btn small ghost', 'trash');
      drop.setAttribute('aria-label', '删除这张图片');
      drop.title = '删除这张图片';
      one.append(pick, drop);
      grid.append(one);
    }
    if (pictures.images.length) out.unshift(grid);
    if (d.choosing) out.push(button('取消', () => select(null), 'btn small', undefined, 'le-image-cancel'));
    return out;
  }
  function use(v) {
    const image = {id: v.id, sha256: v.sha256};
    if (!d.choosing) return editElement(el => void (el.image = image));
    // As the picture is, twenty millimetres long.
    const long = 200 / Math.max(v.width, v.height);
    d.choosing = false;
    add('image', {image, w: Math.max(10, Math.round(v.width * long)), h: Math.max(10, Math.round(v.height * long))});
  }
  async function upload(file) {
    if (file.size > MAX_IMAGE) return ports.notify('图片最多 512 KiB。请先把它改小再上传。', 'error');
    try {
      const data = new Uint8Array(await file.arrayBuffer());
      let text = '';
      for (const b of data) text += String.fromCharCode(b);
      const v = await ports.call('/labels/images', {method: 'POST', body: {image: btoa(text)}});
      if (!validImage(v)) throw refused();
      if (pictures) pictures.images = [v, ...pictures.images.filter(o => o.id !== v.id)];
      if (d && shown && (d.choosing || selected()?.type === 'image')) use(v);
    } catch (error) {
      if (ports.stale(error)) return;
      const why =
        error.status === 400
          ? '这不是 PNG 或 JPEG，或每边超过 2000 像素'
          : error.status === 413
            ? '图片太大，或图片已经有 200 张：先删除不用的'
            : ports.said(error);
      ports.notify('图片没有上传：' + why + '。', 'error');
    }
  }
  async function discard(v) {
    try {
      if (d.template.elements.some(el => el.image && el.image.id === v.id))
        return ports.notify('这张图片在这个标签上，不能删除。', 'error');
      await ports.call('/labels/images/' + v.id, {method: 'DELETE'});
      pictures.images = pictures.images.filter(o => o.id !== v.id);
      bytes.delete(v.id);
      panels();
      ports.notify('图片已删除。', 'success');
    } catch (error) {
      if (ports.stale(error)) return;
      ports.notify(
        error.status === 409 ? '有标签的某个版本用着这张图片，不能删除。' : '图片没有删除：' + ports.said(error),
        'error'
      );
    }
  }

  // ---- what is on the label, and its fields ---------------------------------------------------------------------------------------------------------
  function parts() {
    const box = $('le-parts'),
      t = d.template,
      bad = accused(),
      label = d.trouble && d.trouble.error.label,
      wrongField = label && !label.element ? label.field : '',
      shape = JSON.stringify([
        d.selected,
        d.field,
        bad,
        wrongField,
        t.elements.map(el => [el.id, el.type, el.field, el.text]),
        t.fields,
      ]);
    if (!box || shape === listed) return;
    listed = shape;
    const adds = node('div', undefined, 'le-adds');
    for (const type of Object.keys(TYPES))
      adds.append(
        button(
          TYPES[type],
          () => {
            if (type !== 'image') return add(type);
            d.selected = null;
            d.choosing = true;
            paint();
            panels();
            $('le-image-new')?.focus();
          },
          'btn small',
          'plus',
          'le-add-' + type
        )
      );
    const all = node('ul', undefined, 'le-list');
    for (const el of t.elements) {
      const line = node('li'),
        b = button('', () => select(el.id, false), 'le-line', undefined, 'le-item-' + el.id),
        f = el.field && t.fields.find(x => x.name === el.field);
      b.setAttribute('aria-pressed', String(el.id === d.selected));
      if (el.id === bad) b.classList.add('bad');
      b.append(node('span', TYPES[el.type]), ' ', verbatim(node('code', el.id)));
      const words = f ? f.label : el.text || '';
      if (words) b.append(' ', verbatim(node('span', words, 'le-words')));
      line.append(b);
      all.append(line);
    }
    const names = node('ul', undefined, 'le-list');
    t.fields.forEach((f, i) => {
      const line = node('li');
      if (d.field === f.name) {
        line.append(fieldForm(f));
        return names.append(line);
      }
      const row = node('div', undefined, 'le-field' + (wrongField === f.name ? ' bad' : '')),
        words = node('span'),
        tools = node('span', undefined, 'le-tools');
      words.append(
        verbatim(node('b', f.label)),
        ' ',
        verbatim(node('code', f.name)),
        ' ',
        node('small', KINDS[f.type])
      );
      const tool = (text, name, id, fn) => {
        const b = button('', fn, 'btn small ghost', name, id);
        b.setAttribute('aria-label', text);
        b.title = text;
        return b;
      };
      tools.append(
        tool('放到标签上', 'plus', 'le-field-put-' + i, () => add('text', {field: f.name})),
        tool('改这个字段', 'edit', 'le-field-edit-' + i, () => openField(f.name)),
        tool('删除这个字段', 'trash', 'le-field-drop-' + i, () => removeField(f))
      );
      row.append(words, tools);
      line.append(row);
      names.append(line);
    });
    box.replaceChildren(
      section('加到标签上', adds),
      section('标签上有', t.elements.length ? all : node('p', '还没有元素。', 'help'))
    );
    const own = section('标签的字段', node('p', '字段是每次打印都不同的值，由业务系统给出。', 'help'), names);
    if (d.field === '') own.append(fieldForm(null));
    else if (t.fields.length < RULES.max_fields)
      own.append(button('加字段', () => openField(''), 'btn small', 'plus', 'le-field-new'));
    box.append(own);
  }
  // onto: the element that is to show the new field.
  function openField(name, onto = null) {
    Object.assign(d, {field: name, onto, typed: null});
    panels();
    $('le-field-label')?.focus();
  }
  // The form of one field. What somebody typed stays while the panel around it is made anew (d.typed).
  function fieldForm(f) {
    const form = node('form', undefined, 'le-field-form'),
      was = d.typed || (f ? {...f} : {name: '', label: '', type: 'text', required: true, max_length: 20, sample: ''}),
      wrong = node('p', undefined, 'report-wrong'),
      control = {};
    const input = (key, id, name, type) => {
      const i = node('input');
      i.type = type;
      i.autocomplete = 'off';
      i.value = was[key] ?? '';
      control[key] = i;
      return field(id, name, i);
    };
    const kind = node('select'),
      need = node('input'),
      needs = node('label', undefined, 'le-check');
    kind.append(...Object.entries(KINDS).map(([k, v]) => option(k, v)));
    kind.value = was.type;
    need.type = 'checkbox';
    need.id = 'le-field-required';
    need.checked = !!was.required;
    needs.append(need, node('span', '必填'));
    form.noValidate = true;
    const name = input('name', 'le-field-name', '字段名', 'text'),
      length = input('max_length', 'le-field-length', '最长几个字', 'number');
    control.max_length.min = 1;
    form.append(
      input('label', 'le-field-label', '含义', 'text'),
      name,
      node('p', '业务系统按这个名字给值：英文字母开头，只有字母、数字和下划线。', 'help'),
      pair(field('le-field-type', '类型', kind), length),
      input('sample', 'le-field-sample', '样例值', 'text'),
      needs,
      wrong
    );
    wrong.setAttribute('role', 'alert');
    const now = () => ({
      name: control.name.value.trim(),
      label: control.label.value.trim(),
      type: kind.value,
      required: need.checked,
      max_length: Number(control.max_length.value),
      sample: control.sample.value.trim(),
    });
    const kinds = () => {
      length.hidden = kind.value === 'date';
      control.max_length.max = kind.value === 'text' ? RULES.max_text : RULES.max_number;
      if (kind.value !== 'text' && Number(control.max_length.value) > RULES.max_number)
        control.max_length.value = RULES.max_number;
      control.sample.placeholder = {text: '', integer: '12', decimal: '12.50', date: '2026-12-31'}[kind.value];
    };
    kinds();
    kind.addEventListener('change', kinds);
    form.addEventListener('input', () => (d.typed = now()));
    form.addEventListener('change', () => (d.typed = now()));
    const line = node('div', undefined, 'report-line'),
      ok = button('确定', () => {}, 'btn small primary', undefined, 'le-field-ok');
    ok.type = 'submit';
    line.append(
      ok,
      button('取消', () => closeField(), 'btn small', undefined, 'le-field-cancel')
    );
    form.append(line);
    form.addEventListener('submit', event => {
      event.preventDefault();
      const v = now(),
        found = fault(v, f);
      if (found) {
        wrong.textContent = found[1];
        $(found[0]).focus();
        return;
      }
      keepField(v, f);
    });
    return form;
  }
  function fault(v, f) {
    const most = v.type === 'text' ? RULES.max_text : RULES.max_number;
    if (!v.label || [...v.label].length > RULES.max_label)
      return ['le-field-label', '请写这个值是什么，最多 40 个字。'];
    if (!/^[A-Za-z][A-Za-z0-9_]{0,39}$/.test(v.name))
      return ['le-field-name', '字段名要以英文字母开头，只能有字母、数字和下划线，最多 40 个。'];
    if (d.template.fields.some(o => o.name !== f?.name && o.name.toLowerCase() === v.name.toLowerCase()))
      return ['le-field-name', '已经有这个名字的字段。'];
    if (v.type !== 'date' && !(Number.isInteger(v.max_length) && v.max_length >= 1 && v.max_length <= most))
      return ['le-field-length', v.type === 'text' ? '最长字数要在 1 到 500 之间。' : '最长位数要在 1 到 15 之间。'];
    if (v.required && !v.sample) return ['le-field-sample', '必填的字段要有样例值：画布用它画出标签。'];
    if (v.type !== 'date' && [...v.sample].length > v.max_length) return ['le-field-sample', '样例值比最长字数还长。'];
    const form = {integer: /^(0|-?[1-9]\d*)$/, decimal: /^-?(0|[1-9]\d*)(\.\d+)?$/, date: /^\d{4}-\d\d-\d\d$/}[v.type];
    if (form && v.sample && !form.test(v.sample))
      return [
        'le-field-sample',
        {
          integer: '样例值要是整数，比如 12。',
          decimal: '样例值要是小数，比如 12.50。',
          date: '样例值要写成 2026-12-31 这样。',
        }[v.type],
      ];
    return null;
  }
  function keepField(v, f) {
    const kept = {name: v.name, label: v.label, type: v.type};
    if (v.required) kept.required = true;
    if (v.type !== 'date') kept.max_length = v.max_length;
    if (v.sample) kept.sample = v.sample;
    const onto = d.onto;
    d.field = d.typed = d.onto = null;
    edit(t => {
      if (!f) {
        t.fields.push(kept);
        const el = onto && t.elements.find(x => x.id === onto);
        if (el) {
          delete el.text;
          el.field = kept.name;
        }
        return;
      }
      t.fields[t.fields.findIndex(o => o.name === f.name)] = kept;
      for (const el of t.elements) {
        if (el.field === f.name) el.field = kept.name;
        if (el.when && el.when.field === f.name) {
          el.when.field = kept.name;
          // What the field can no longer be asked is asked no more.
          if (!model.operators(kept).includes(el.when.operator)) delete el.when;
        }
      }
    });
    $('le-field-new')?.focus();
  }
  function closeField() {
    d.field = d.typed = d.onto = null;
    panels();
    $('le-field-new')?.focus();
  }
  function removeField(f) {
    const used = model.usedBy(d.template, f.name);
    if (used.length)
      return ports.notify('元素 ' + used.join('、') + ' 用着这个字段：先改掉它们，再删除字段。', 'error');
    edit(t => void (t.fields = t.fields.filter(o => o.name !== f.name)));
    $('le-field-new')?.focus();
  }

  // In a frame of its own: what is drawn anew changes the page, and an observer that does that while it is told is reported as an error.
  const room = window.ResizeObserver
    ? new ResizeObserver(() =>
        requestAnimationFrame(() => {
          if (!shown || !d) return;
          const before = d.scale;
          fit();
          if (d.scale !== before && !drag) paint();
        })
      )
    : null;

  // ---- the page -------------------------------------------------------------------------------------------------------------------------------------
  function actions() {
    if (!shown || !d) return;
    $('le-undo').disabled = !d.undo.length;
    $('le-redo').disabled = !d.redo.length;
    $('le-out').disabled = d.zoom === ZOOMS[0];
    $('le-in').disabled = d.zoom === ZOOMS.at(-1);
    $('le-save').disabled = d.busy || !d.template.elements.length || !dirty();
    $('le-dirty').hidden = !dirty();
    root.querySelector('h1').textContent = d.template.name || '没有名称的标签';
  }
  function render() {
    shown = true;
    asked = false;
    panel = {shape: '', sync: []};
    listed = '';
    const tool = (text, name, id, fn) => {
      const b = button('', fn, 'btn small', name, id);
      b.setAttribute('aria-label', text);
      b.title = text;
      return b;
    };
    const save = button(d.id ? '保存为版本 ' + (d.latest + 1) : '保存', store, 'btn primary', 'save', 'le-save'),
      mark = node('span', '有未保存的修改', 'badge warning');
    mark.id = 'le-dirty';
    const page = heading(
      d.template.name || '没有名称的标签',
      d.base && d.base !== d.latest
        ? '从版本 ' + d.base + ' 改起。保存以后还要发布，PHI 才能打印。'
        : '保存以后还要发布，PHI 才能打印。',
      true,
      mark,
      save
    );
    const bar = node('div', undefined, 'le-bar'),
      mode = node('select'),
      desk = node('div', undefined, 'le-desk'),
      status = node('p', undefined, 'le-status'),
      trouble = node('div'),
      middle = node('div', undefined, 'le-middle'),
      left = node('div', undefined, 'panel le-side'),
      right = node('div', undefined, 'panel le-side'),
      grid = node('div', undefined, 'le-grid');
    const zoom = by => () => {
      d.zoom = ZOOMS[Math.max(0, Math.min(ZOOMS.length - 1, ZOOMS.indexOf(d.zoom) + by))];
      fit();
      paint();
      actions();
    };
    const group = (...more) => {
      const g = node('span', undefined, 'le-group');
      g.append(...more);
      return g;
    };
    mode.append(...Object.entries(MODES).map(([k, v]) => option(k, v)));
    mode.value = d.mode;
    mode.addEventListener('change', () => {
      d.mode = mode.value;
      paint();
      later();
    });
    bar.append(
      group(tool('撤销', 'undo', 'le-undo', undo), tool('重做', 'redo', 'le-redo', redo)),
      group(tool('缩小', 'minus', 'le-out', zoom(-1)), tool('放大', 'plus', 'le-in', zoom(1))),
      field('le-mode', '用什么值来画', mode)
    );
    if (list.output_formats.length > 1) {
      const language = node('select');
      language.append(...list.output_formats.map(f => option(f, ports.languages[f] || f)));
      language.value = d.format;
      language.addEventListener('change', () => {
        d.format = language.value;
        later();
      });
      bar.append(field('le-format', '打印机', language));
    }
    desk.id = 'le-desk';
    desk.tabIndex = -1;
    desk.setAttribute('role', 'group');
    desk.setAttribute('aria-label', '标签画布');
    desk.append(build());
    // The label is as large as the room it has, also when that changes: a window, or a page that got longer and has a scroll bar.
    room?.disconnect();
    room?.observe(desk);
    trouble.id = 'le-trouble';
    const now = node('span'),
      said = node('span');
    now.id = 'le-state';
    said.id = 'le-said';
    said.setAttribute('aria-live', 'polite');
    status.append(now, ' ', said);
    middle.append(
      bar,
      desk,
      status,
      trouble,
      node(
        'p',
        '拖动可以移动，拉边上的小方块可以改大小，会自动对齐；按住 Alt 不对齐。选中以后，方向键每次移动 0.1 毫米，加 Shift 是 1 毫米。',
        'help'
      )
    );
    left.id = 'le-parts';
    right.id = 'le-properties';
    grid.append(left, middle, right);
    root.replaceChildren(
      button('全部标签', () => leave(), 'btn small ghost', 'left', 'label-back'),
      page,
      grid
    );
    changed();
    root.querySelector('h1').focus({preventScroll: true});
  }
  function leave() {
    clearTimeout(timer);
    shown = asked = false;
    if (!dirty()) d = null;
    ports.left();
  }
  async function store() {
    const v = d;
    if (v.busy) return;
    if (!v.template.name) {
      select(null);
      ports.notify('请先写标签的名称。', 'error');
      return $('le-name').focus();
    }
    v.busy = true;
    actions();
    const sent = JSON.stringify(v.template);
    try {
      const kept = await ports.call('/labels', {
        method: 'POST',
        body: {id: v.id, expected_version: v.latest, template: v.template},
      });
      if (!kept || typeof kept.id !== 'string' || !Number.isSafeInteger(kept.version)) throw refused();
      ports.notify('已保存为版本 ' + kept.version + '。发布以后 PHI 才能打印它。', 'success');
      if (d !== v) return;
      // What was changed while the server was saving is not in that version: it stays here, on top of it.
      if (JSON.stringify(v.template) !== sent) {
        Object.assign(v, {id: kept.id, latest: kept.version, base: kept.version, kept: sent, busy: false});
        if (shown) render();
        return;
      }
      drop();
      ports.saved(kept.id);
    } catch (error) {
      if (ports.stale(error) || d !== v) return;
      // Somebody else saved a version: what is on the page is kept, and going on from it is the person's decision.
      if (error.status === 409 && v.id && !error.label) {
        const latest = await ports.call('/labels/' + v.id).catch(() => null);
        if (d !== v) return;
        if (latest && Number.isSafeInteger(latest.version) && latest.version > v.latest) {
          v.latest = latest.version;
          v.busy = false;
          if (shown) render();
          return ports.notify(
            '别处已经保存了更新的版本，你的修改还没有保存，仍在这一页。再按“保存”会把它存为更新的一版，不带别处的改动。',
            'error'
          );
        }
      }
      ports.notify('保存标签：' + ports.said(error), 'error');
    } finally {
      v.busy = false;
      if (d === v) actions();
    }
  }

  document.addEventListener('keydown', keys);
  // Closing the page loses what is not saved; the browser asks first.
  window.addEventListener('beforeunload', event => {
    if (dirty()) event.preventDefault();
  });

  return {
    ...{create, start, resume, drop},
    // Whether the page shows the canvas, or the questions about a new label.
    active: () => shown || asked,
    // The unsaved work, for the list.
    unsaved: () => (dirty() ? {name: d.template.name || ''} : null),
    clear() {
      drop();
      pictures = list = null;
      bytes.clear();
      items.clear();
      canvas = null;
    },
  };
};
