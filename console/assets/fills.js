'use strict';
// The page 填写单据 (ADR 0041): a published template that asks for values is filled in here, without a data source, and comes out as a PDF.
// What was filled in is kept for the person who typed it and for nobody else.
//
// The page shows one of three things: what can be filled in and what this person filled in before; a document that is being filled in, the
// values on the left and the server's picture of the page on the right; or a record whose template is no longer published, to read.
//
// Nothing here decides: the server holds every value to the template again (doctemplates.FillIn) and draws the picture with the code that makes
// the file. A picture is asked for once somebody stops typing, one at a time, and an answer to what is no longer typed is dropped.
//
// Ports (app.js): call(path, options) → the answer (Stale when the page moved on); stale(error); message(error) → words; notify(text, kind);
// quiet() hides the notice; discard(text) → whether unsaved work may go; keep(bytes, name) saves a file; print(bytes, name) opens it to be
// printed and answers whether it did (else it is saved); design() leads to the page where templates are made.
window.createReportingFills = function (ports) {
  const root = document.getElementById('page-fills');
  if (!root) return null;
  const model = window.reportingFillModel,
    {call, stale, notify, quiet} = ports;
  const WAIT = 600, // ms without a change before the picture is asked for
    MANY = 8; // templates or records before there is a search
  const node = (tag, text, className) => {
    const n = document.createElement(tag);
    if (text !== undefined) n.textContent = text;
    if (className) n.className = className;
    return n;
  };
  // What a person named or typed is not the console's to translate (lang.js).
  const verbatim = n => {
    n.setAttribute('translate', 'no');
    return n;
  };
  const icon = name => {
    const s = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    s.setAttribute('class', 'ic');
    s.setAttribute('aria-hidden', 'true');
    s.setAttribute('focusable', 'false');
    const u = document.createElementNS('http://www.w3.org/2000/svg', 'use');
    u.setAttribute('href', '#s-' + name);
    s.append(u);
    return s;
  };
  const button = (text, fn, className, iconName, id) => {
    const b = node('button', undefined, className || 'btn');
    b.type = 'button';
    if (iconName) b.append(icon(iconName));
    b.append(document.createTextNode(text));
    if (id) b.id = id;
    b.addEventListener('click', fn);
    return b;
  };
  const field = (id, name, control) => {
    const box = node('div', undefined, 'field'),
      label = node('label', name);
    label.htmlFor = control.id = id;
    box.append(label, control);
    return box;
  };
  const option = (value, name) => {
    const o = node('option', name);
    o.value = value;
    return o;
  };
  const $ = id => document.getElementById(id);
  const refused = () => Object.assign(new Error('INVALID_RESPONSE'), {status: 0, code: 'INVALID_RESPONSE'});
  const words = (v, max) => typeof v === 'string' && v.length <= max;
  const whole = (v, least) => Number.isSafeInteger(v) && v >= least;
  const validID = v => typeof v === 'string' && /^[a-f0-9]{32}$/.test(v);
  const SPACES = {team: '公司的', own: '我自己的'};
  const LEAD = '选一张单据，填好内容就能下载 PDF 或打印，不需要数据源。';
  const NAMELESS = '没有名称的模板';
  const when = at => {
    const t = new Date(at);
    return isNaN(t) ? '' : t.toLocaleString('zh-CN', {hour12: false});
  };

  let listing = null, // {pdf, templates, fills}
    d = null, // what is being filled in
    past = null, // a record of a template that is not published any more
    reads = 0, // the latest read of the page
    sought = '';

  // ---- answers, checked -------------------------------------------------------------------------------------------------------------------
  const validTemplate = t =>
    !!t &&
    Object.hasOwn(SPACES, t.space) &&
    validID(t.id) &&
    whole(t.version, 1) &&
    words(t.name, 400) &&
    typeof t.table === 'boolean' &&
    whole(t.field_count, 1);
  const validFields = (fields, none) =>
    Array.isArray(fields) && (none && !fields.length ? true : model.wrongFields(fields) === '');
  const validHead = f =>
    !!f &&
    validID(f.id) &&
    words(f.name, 400) &&
    !!f.template &&
    Object.hasOwn(SPACES, f.template.space) &&
    validID(f.template.id) &&
    whole(f.template.version, 1) &&
    words(f.template.name, 400) &&
    whole(f.document_count, 1) &&
    whole(f.revision, 1) &&
    words(f.updated_at, 40);
  const texts = v => !!v && typeof v === 'object' && !Array.isArray(v) && Object.values(v).every(t => words(t, 4000));
  const validDocuments = list =>
    Array.isArray(list) &&
    list.length > 0 &&
    list.every(
      o => !!o && texts(o.values) && (o.rows === undefined || (Array.isArray(o.rows) && o.rows.every(r => texts(r))))
    );
  const at = t => '/fill-templates/' + t.space + '/' + t.id;
  async function template(space, id) {
    const t = await call(at({space, id}));
    if (
      !validTemplate(t) ||
      !validFields(t.fields) ||
      typeof t.pdf !== 'boolean' ||
      !whole(t.max_rows, 1) ||
      !whole(t.max_documents, 1) ||
      !texts(t.places)
    )
      throw refused();
    return t;
  }
  async function record(id) {
    const f = await call('/fills/' + id);
    if (
      !validHead(f) ||
      !validDocuments(f.documents) ||
      !whole(f.published_version, 0) ||
      typeof f.table !== 'boolean' ||
      !validFields(f.fields, true)
    )
      throw refused();
    return f;
  }

  // Why something was not done.
  function said(error) {
    if (error.status === 413)
      return '内容太多：一份记录最多 256 KB，每人最多保存 500 份记录。请删掉不用的，或分成几次。';
    if (error.code === 'IDEMPOTENCY_CONFLICT') return '这份记录在别的窗口改过。';
    if (error.code === 'TEMPLATE_NOT_PUBLISHED') return '这个模板刚刚换了版本，或者已经撤回。';
    if (error.fillProblems) return '还有没填好的地方。';
    if (error.detail) return refusal(error);
    if (error.status === 422) return '这些内容排不出单据，请检查填的值。';
    return ports.message(error);
  }
  // A value that does not fit its place is told by the name of its field, not of the element that shows it.
  function refusal(error) {
    const v = error.detail,
      reason = window.reportingRefusal.reasons[v.reason],
      f = d && d.template.fields.find(o => o.id === (v.column || d.template.places[v.element]));
    return [
      whole(error.document, 0) && d && d.docs.length > 1 ? '第 ' + (error.document + 1) + ' 份' : '',
      f ? '“' + f.label + '”' : '',
      v.row !== undefined ? '明细第 ' + (v.row + 1) + ' 行' : '',
      reason,
    ]
      .filter(Boolean)
      .join('，');
  }

  // ---- the page's parts ---------------------------------------------------------------------------------------------------------------------
  function heading(title, lead, own, ...tools) {
    const top = node('div', undefined, 'page-heading'),
      text = node('div'),
      h = node('h1', title),
      box = node('div', undefined, 'page-actions');
    h.tabIndex = -1;
    if (own) verbatim(h);
    text.append(h, node('p', lead));
    box.append(...tools);
    top.append(text, box);
    return top;
  }
  function empty(title, text, ...more) {
    const box = node('div', undefined, 'empty'),
      picture = node('span', undefined, 'empty-icon');
    picture.append(icon('edit'));
    box.append(picture, node('b', title), node('p', text), ...more);
    return box;
  }
  function panel(title, lead, ...content) {
    const p = node('article', undefined, 'panel'),
      head = node('div', undefined, 'panel-heading'),
      text = node('div');
    text.append(node('h2', title), node('p', lead));
    head.append(text);
    p.append(head, ...content);
    return p;
  }
  function table(id, heads, last) {
    const t = node('table', undefined, 'tasks-table'),
      row = node('tr'),
      thead = node('thead'),
      body = node('tbody'),
      wrap = node('div', undefined, 'table-wrap');
    t.id = id;
    for (const h of heads) row.append(node('th', h));
    const act = node('th', '');
    act.setAttribute('aria-label', last);
    row.append(act);
    thead.append(row);
    t.append(thead, body);
    wrap.append(t);
    return {wrap, body};
  }

  // ---- the list -----------------------------------------------------------------------------------------------------------------------------
  async function load(focus) {
    const read = ++reads;
    if (!listing) root.replaceChildren(heading('填写单据', LEAD), node('p', '正在读取…', 'help'));
    try {
      const [t, f] = await Promise.all([call('/fill-templates'), call('/fills')]);
      if (
        typeof t.pdf !== 'boolean' ||
        !Array.isArray(t.templates) ||
        !t.templates.every(validTemplate) ||
        !Array.isArray(f.fills) ||
        !f.fills.every(validHead)
      )
        throw refused();
      if (read !== reads) return;
      listing = {pdf: t.pdf, templates: t.templates, fills: f.fills};
      if (!d && !past) renderList(focus);
    } catch (error) {
      if (stale(error) || read !== reads || d || past) return;
      root.replaceChildren(
        heading('填写单据', LEAD),
        empty(
          '单据没有读到',
          ports.message(error),
          button('重试', () => load())
        )
      );
    }
  }
  function renderList(focus) {
    const design = () => button('新建填写式模板', () => ports.design(), 'btn needs-designer', 'plus', 'fills-design');
    root.replaceChildren(
      heading(
        '填写单据',
        LEAD,
        false,
        button('刷新', () => load(), 'btn ghost', 'refresh', 'fills-refresh'),
        design()
      )
    );
    if (!listing.pdf)
      root.append(
        node('p', '这里没有配置 PDF：可以填写和保存，但不能看效果、下载和打印。请联系平台运营方。', 'report-silent')
      );
    if (!listing.templates.length)
      root.append(
        empty(
          '还没有可以填写的单据',
          '在“单据模板”里新建模板时选“不用数据源”，自己定义要填的内容。设计好并发布以后，就会出现在这里。'
        )
      );
    else {
      const t = table('fills-templates', ['单据', '来自', '要填的内容'], '填写');
      for (const v of listing.templates) {
        const row = node('tr'),
          name = node('td'),
          act = node('td'),
          open = button(v.name || NAMELESS, () => begin(v.space, v.id), 'link-button'),
          go = button('填写', () => begin(v.space, v.id), 'btn small', 'edit');
        row.dataset.name = v.name.toLowerCase();
        if (v.name) verbatim(open);
        open.id = 'fills-name-' + v.space + '-' + v.id;
        go.dataset.fill = v.id;
        go.setAttribute('aria-describedby', open.id);
        name.append(open);
        act.append(go);
        row.append(
          name,
          node('td', SPACES[v.space]),
          node('td', v.field_count + ' 项' + (v.table ? '，有明细' : '')),
          act
        );
        t.body.append(row);
      }
      root.append(panel('可以填写的单据', '已经发布的填写式模板。', t.wrap));
    }
    const f = table('fills-records', ['名称', '单据', '份数', '最近保存'], '删除');
    for (const v of listing.fills) {
      const row = node('tr'),
        name = node('td'),
        act = node('td'),
        open = button(v.name, () => reopen(v.id), 'link-button'),
        drop = button('', () => askRemove(v, row), 'quiet danger', 'trash');
      row.dataset.name = (v.name + ' ' + v.template.name).toLowerCase();
      row.dataset.record = v.id;
      verbatim(open);
      open.id = 'fills-record-' + v.id;
      drop.setAttribute('aria-label', '删除');
      drop.title = '删除';
      drop.setAttribute('aria-describedby', open.id);
      name.append(open);
      act.append(drop);
      const from = node('td', v.template.name || NAMELESS);
      if (v.template.name) verbatim(from);
      row.append(name, from, node('td', v.document_count + ' 份'), node('td', when(v.updated_at)), act);
      f.body.append(row);
    }
    if (listing.fills.length)
      root.append(panel('我填过的', '只有你自己看得到。可以打开修改、重新下载，不用了就删除。', f.wrap));
    if (listing.templates.length > MANY || listing.fills.length > MANY)
      root.querySelector('.page-heading').after(search());
    if (focus) root.querySelector('h1').focus({preventScroll: true});
  }
  function search() {
    const box = node('div', undefined, 'report-search'),
      input = node('input'),
      none = node('p', '没有这个名字的单据。', 'help');
    input.type = 'search';
    input.id = 'fills-search';
    input.placeholder = '按名称查找';
    input.setAttribute('aria-label', '按名称查找');
    input.value = sought;
    const look = () => {
      sought = input.value;
      const text = sought.trim().toLowerCase(),
        rows = [...root.querySelectorAll('#fills-templates tbody tr, #fills-records tbody tr:not(.fills-ask)')];
      for (const row of rows) row.hidden = !row.dataset.name.includes(text);
      none.hidden = rows.some(row => !row.hidden);
    };
    input.addEventListener('input', look);
    queueMicrotask(look);
    box.append(input, none);
    return box;
  }
  // A question at the place it is about, with what it does on the button.
  function question(text, yes, go, no) {
    const box = node('div', undefined, 'dataset-ask'),
      line = node('div', undefined, 'report-line');
    box.setAttribute('role', 'group');
    box.setAttribute('aria-label', '确认');
    const sure = button(yes, go, 'btn danger', undefined, 'fills-confirm');
    line.append(sure, button('取消', no));
    box.append(node('p', text), line);
    return box;
  }
  function askRemove(v, row) {
    root.querySelector('.fills-ask')?.remove();
    const line = node('tr', undefined, 'fills-ask'),
      cell = node('td');
    cell.colSpan = 5;
    cell.append(
      question(
        '填过的内容会删除，不能恢复。已经下载的文件不受影响。',
        '确认删除',
        () => remove(v, line),
        () => {
          line.remove();
          row.querySelector('.danger').focus();
        }
      )
    );
    line.append(cell);
    row.after(line);
    $('fills-confirm').focus();
  }
  async function remove(v, line) {
    for (const b of line.querySelectorAll('button')) b.disabled = true;
    try {
      await call('/fills/' + v.id, {method: 'DELETE'});
    } catch (error) {
      if (stale(error)) return;
      if (error.status !== 404) {
        for (const b of line.querySelectorAll('button')) b.disabled = false;
        return notify('没有删除：' + said(error), 'error');
      }
    }
    past = null;
    notify('已经删除。', 'success');
    load(true);
  }

  // ---- what is filled in --------------------------------------------------------------------------------------------------------------------
  const blank = t => ({values: {}, rows: t.table ? [{}] : []});
  const bare = doc =>
    !Object.values(doc.values).some(v => v.trim()) && !doc.rows.some(r => Object.values(r).some(v => v.trim()));
  const doc = () => d.docs[d.at];
  const scoped = scope => d.template.fields.filter(f => f.scope === scope);
  const content = v => v.docs.map(o => model.clean(v.template.fields, o, v.template.table));
  const state = v => JSON.stringify([v.name.trim(), content(v)]);
  const dirty = () => !!d && (state(d) !== d.saved || d.sent.length > 0);
  // The name of the record that is made of this form, whatever happens to the request that makes it.
  const newKey = () =>
    [...crypto.getRandomValues(new Uint8Array(16))].map(b => b.toString(16).padStart(2, '0')).join('');
  function start(t, docs, rec, note) {
    d = {
      ...{key: newKey(), sent: []},
      ...{template: t, docs, at: 0, record: rec, name: rec ? rec.name : '', note: note || ''},
      ...{busy: '', page: 1, pages: 0, asked: '', picture: null, trouble: null, drawing: false, checked: false},
    };
    d.saved = state(d);
    past = null;
  }
  async function begin(space, id) {
    if (dirty() && !fresh() && !(await ports.discard('正在填写的单据还没有保存。继续会丢掉填的内容。'))) return;
    close();
    const read = ++reads;
    quiet();
    try {
      const t = await template(space, id);
      if (read !== reads) return;
      start(t, [blank(t)], null);
      render();
      first();
    } catch (error) {
      if (stale(error) || read !== reads) return;
      notify(error.status === 404 ? '这个模板已经撤回，现在不能填写。' : '单据没有打开：' + said(error), 'error');
      load();
    }
  }
  // What was typed for one version, in the boxes of another: a field that is gone takes its value along, and that is said.
  function carried(t, documents, fields) {
    const lost = new Set(),
      has = new Map(t.fields.filter(f => !f.product).map(f => [f.id, f.scope])),
      pick = (scope, given) => {
        const out = {};
        for (const [id, v] of Object.entries(given || {}))
          if (has.get(id) === scope) out[id] = v;
          else if (v) lost.add('“' + (fields.find(f => f.id === id) || {label: id}).label + '”');
        return out;
      };
    const docs = documents.map(o => {
      const rows = (o.rows || []).map(r => pick('row', r));
      return {values: pick('document', o.values), rows: t.table ? (rows.length ? rows : [{}]) : []};
    });
    return {docs, lost: [...lost]};
  }
  async function reopen(id) {
    const read = ++reads;
    quiet();
    try {
      const f = await record(id),
        t = f.published_version ? await template(f.template.space, f.template.id) : null;
      if (read !== reads) return;
      const rec = {id: f.id, revision: f.revision, name: f.name};
      if (!t) {
        d = null;
        past = f;
        return renderPast();
      }
      const {docs, lost} = carried(t, f.documents, f.fields);
      start(
        t,
        docs,
        rec,
        t.version === f.template.version
          ? ''
          : '模板在上次保存以后换了新版本，请核对一遍再保存。' +
              (lost.length ? '新版本里没有这些内容了：' + lost.join('、') + '。' : '')
      );
      // It is another version's until it is saved again.
      if (t.version !== f.template.version) d.saved = '';
      render();
      root.querySelector('h1').focus({preventScroll: true});
    } catch (error) {
      if (stale(error) || read !== reads) return;
      notify('没有打开：' + said(error), 'error');
      load();
    }
  }

  // ---- the boxes ----------------------------------------------------------------------------------------------------------------------------
  const boxID = (f, row) => 'fl-' + (row === null ? 'v' : 'r' + row) + '-' + f.id;
  const holder = row => (row === null ? doc().values : doc().rows[row]);
  function control(f, row) {
    const given = holder(row)[f.id] || '';
    let input;
    if (f.type === 'choice') {
      input = node('select');
      input.append(option('', f.required ? '请选择' : '不填'));
      for (const o of f.options) input.append(verbatim(option(o, o)));
      // What was typed for another version, or copied, stays to be seen until something else is chosen.
      if (given && !f.options.includes(given)) input.append(verbatim(option(given, given)));
    } else if (f.multiline && row === null) {
      input = node('textarea');
      input.rows = 3;
    } else {
      input = node('input');
      // A date that is none yet would vanish from a date box.
      input.type = f.type === 'date' && !model.value(f, given).wrong ? 'date' : 'text';
      if (f.type === 'integer') input.inputMode = 'numeric';
      if (f.type === 'decimal') input.inputMode = 'decimal';
    }
    input.id = boxID(f, row);
    input.value = given;
    input.autocomplete = 'off';
    if (input.tagName !== 'SELECT') input.spellcheck = false;
    if (f.required) input.setAttribute('aria-required', 'true');
    input.addEventListener('input', () => {
      holder(row)[f.id] = input.value;
      if (input.getAttribute('aria-invalid') === 'true') mark(f, row, check(f, row));
      changed();
    });
    input.addEventListener('change', () => {
      const v = model.tidy(f, input.value);
      if (v !== input.value && !(input.type === 'date' && !v)) {
        input.value = v;
        holder(row)[f.id] = v;
        changed();
      }
      mark(f, row, check(f, row));
    });
    input.addEventListener('keydown', event => {
      // Enter also ends the choice of a Chinese word: that one is the input method's. In a box of many lines it is a new line.
      if (event.key !== 'Enter' || event.isComposing || input.tagName === 'TEXTAREA') return;
      event.preventDefault();
      next(input, row);
    });
    if (row !== null) input.addEventListener('paste', event => pasteAt(event, f, row));
    return input;
  }
  function check(f, row) {
    const got = model.value(f, model.tidy(f, holder(row)[f.id]));
    return got.wrong || (d.checked && f.required && !got.value ? model.REASONS.MISSING : '');
  }
  function mark(f, row, text) {
    const input = $(boxID(f, row));
    if (!input) return;
    input.setAttribute('aria-invalid', String(!!text));
    const note = $(input.id + '-wrong');
    if (note) note.textContent = text;
    else input.title = text;
    if (row !== null) rowNote(row);
  }
  // What is wrong in a row stands under it once, with the names of its columns: the cells have no room for it.
  function rowNote(row) {
    const line = $('fl-wrong-' + row);
    if (!line) return;
    const all = scoped('row')
      .filter(f => !f.product && $(boxID(f, row))?.getAttribute('aria-invalid') === 'true')
      .map(f => '“' + f.label + '”：' + check(f, row));
    line.hidden = !all.length;
    line.firstChild.textContent = all.join('；');
  }
  function next(input, row) {
    const all = [...root.querySelectorAll('#fl-form input, #fl-form select, #fl-form textarea')].filter(
        n => n.id !== 'fl-name' && !n.closest('#fl-paste')
      ),
      after = all[all.indexOf(input) + 1];
    if (after) return focus(after.id);
    // The end of the last row: whoever types many goes on with the next one.
    if (row !== null && !bareRow(doc().rows[row])) return addRow();
    ($('fl-pdf') || $('fl-save')).focus();
  }
  const bareRow = r => !Object.values(r).some(v => v.trim());
  function focus(id) {
    const n = $(id);
    if (!n) return;
    n.focus();
    if (n.select && n.type === 'text') n.select();
  }
  const first = () => {
    const f = d.template.fields.find(o => !o.product && o.scope === 'document') || scoped('row').find(o => !o.product);
    if (f) focus(boxID(f, f.scope === 'document' ? null : 0));
  };
  function valueBox(f) {
    const input = control(f, null),
      box = field(input.id, f.label, input),
      note = node('p', '', 'report-wrong'),
      name = verbatim(box.querySelector('label'));
    if (!f.required) {
      const line = node('div', undefined, 'lp-name');
      name.replaceWith(line);
      line.append(name, node('span', '可以不填', 'help'));
    }
    if (f.type !== 'text' || (f.max_length && f.max_length <= 40)) box.classList.add('fl-short');
    note.id = input.id + '-wrong';
    input.setAttribute('aria-describedby', note.id);
    box.append(note);
    return box;
  }
  const made = (f, row) => {
    const n = node('output', '', 'fl-made');
    n.id = boxID(f, row);
    return verbatim(n);
  };

  // ---- the detail ---------------------------------------------------------------------------------------------------------------------------
  function addRow() {
    if (doc().rows.length >= d.template.max_rows) return tell('明细最多 ' + d.template.max_rows + ' 行。', 'wrong');
    doc().rows.push({});
    renderRows();
    changed();
    const f = scoped('row').find(o => !o.product);
    if (f) focus(boxID(f, doc().rows.length - 1));
  }
  function dropRow(row) {
    doc().rows.splice(row, 1);
    if (!doc().rows.length) doc().rows.push({});
    renderRows();
    changed();
    const f = scoped('row').find(o => !o.product);
    if (f) focus(boxID(f, Math.min(row, doc().rows.length - 1)));
  }
  // A block of cells that was copied goes in from this cell to the right and down, as in a spreadsheet; one cell is typed text.
  function pasteAt(event, f, row) {
    const text = event.clipboardData ? event.clipboardData.getData('text/plain') : '';
    if (!/[\t\n]/.test(text.replace(/\r?\n$/, ''))) return;
    event.preventDefault();
    const inputs = scoped('row').filter(o => !o.product),
      from = inputs.indexOf(f),
      cells = model.cells(
        text.includes('\t')
          ? text
          : text
              .replace(/\r?\n$/, '')
              .split(/\r?\n/)
              .map(l => '"' + l.replace(/"/g, '""') + '"')
              .join('\n')
      ),
      rows = doc().rows,
      room = d.template.max_rows - row;
    cells.slice(0, room).forEach((line, i) => {
      const to = rows[row + i] || (rows[row + i] = {});
      line.forEach((v, k) => {
        const o = inputs[from + k];
        if (o) to[o.id] = model.tidy(o, v);
      });
    });
    renderRows();
    markAll();
    changed();
    if (cells.length > room)
      tell('明细最多 ' + d.template.max_rows + ' 行，后面的 ' + (cells.length - room) + ' 行没有放进来。', 'wrong');
    focus(boxID(f, row));
  }
  function renderRows() {
    const box = $('fl-rows');
    if (!box) return;
    const fields = scoped('row'),
      t = node('table', undefined, 'fl-table'),
      head = node('tr'),
      thead = node('thead'),
      body = node('tbody'),
      wrap = node('div', undefined, 'table-wrap');
    head.append(node('th', '行号', 'fl-no'));
    for (const f of fields) {
      const th = node('th');
      th.append(verbatim(node('span', f.label)));
      if (model.number(f)) th.className = 'fl-number';
      if (!f.product && !f.required) th.append(' ', node('small', '可以不填'));
      if (f.product) th.append(' ', node('small', '自动算'));
      head.append(th);
    }
    const act = node('th', '');
    act.setAttribute('aria-label', '删除');
    head.append(act);
    thead.append(head);
    doc().rows.forEach((r, i) => {
      const row = node('tr'),
        wrong = node('tr', undefined, 'fl-row-wrong'),
        cell = node('td', '', 'report-wrong'),
        drop = button('', () => dropRow(i), 'quiet danger', 'trash'),
        last = node('td');
      row.append(node('td', String(i + 1), 'fl-no'));
      for (const f of fields) {
        const td = node('td', undefined, 'fl-' + f.type + (model.number(f) ? ' fl-number' : ''));
        if (f.product) td.append(made(f, i));
        else {
          const input = control(f, i);
          input.setAttribute('aria-label', '“' + f.label + '”，第 ' + (i + 1) + ' 行');
          input.setAttribute('aria-describedby', 'fl-wrong-text-' + i);
          td.append(input);
        }
        row.append(td);
      }
      drop.setAttribute('aria-label', '删除第 ' + (i + 1) + ' 行');
      drop.title = '删除第 ' + (i + 1) + ' 行';
      last.append(drop);
      row.append(last);
      wrong.id = 'fl-wrong-' + i;
      cell.id = 'fl-wrong-text-' + i;
      wrong.hidden = true;
      cell.colSpan = fields.length + 2;
      wrong.append(cell);
      body.append(row, wrong);
    });
    t.append(thead, body);
    if (fields.some(f => f.sum)) {
      const foot = node('tfoot'),
        row = node('tr');
      row.append(node('td', '合计', 'fl-no'));
      for (const f of fields) {
        const td = node('td', '', model.number(f) ? 'fl-number' : '');
        if (f.sum) td.id = 'fl-sum-' + f.id;
        row.append(verbatim(td));
      }
      row.append(node('td', ''));
      foot.append(row);
      t.append(foot);
    }
    wrap.append(t);
    box.replaceChildren(wrap);
    work();
  }
  // The numbers that are worked out, as far as what they are made of is there.
  function work() {
    const got = model.read(d.template.fields, tidied(doc()), d.template.table, false);
    for (const f of d.template.fields) {
      if (f.product) {
        if (f.scope === 'document') $(boxID(f, null)).textContent = got.values[f.id] || '—';
        else got.rows.forEach((r, i) => ($(boxID(f, i)).textContent = r[f.id] || '—'));
      }
      if (f.sum && $('fl-sum-' + f.id)) $('fl-sum-' + f.id).textContent = got.sums[f.id];
    }
  }
  const tidied = o => {
    const each = given =>
      Object.fromEntries(d.template.fields.filter(f => given[f.id]).map(f => [f.id, model.tidy(f, given[f.id])]));
    return {values: each(o.values), rows: o.rows.map(each)};
  };
  function markAll() {
    for (const f of d.template.fields)
      if (!f.product)
        if (f.scope === 'document') mark(f, null, check(f, null));
        else if (d.template.table)
          doc().rows.forEach((_, i) => mark(f, i, bareRow(doc().rows[i]) && !alone(i) ? '' : check(f, i)));
  }
  // An empty row is left out of the file, unless there is no other.
  const alone = i => doc().rows.every((r, k) => k === i || bareRow(r));

  // ---- a table that was copied ---------------------------------------------------------------------------------------------------------------
  // into: 'rows' for the detail of this document, 'documents' for many documents at once.
  function askPaste(into) {
    const box = $('fl-paste'),
      many = into === 'documents',
      fields = d.template.fields.filter(f => !f.product && (many || f.scope === 'row')),
      area = node('textarea'),
      mapping = node('div', undefined, 'fl-map'),
      note = node('p', '', 'help'),
      line = node('div', undefined, 'report-line'),
      ask = node('div', undefined, 'dataset-ask');
    let table = [],
      map = [],
      named = false;
    const go = button(many ? '做成单据' : '加到明细里', put, 'btn primary', undefined, 'fl-paste-go');
    area.rows = 5;
    const show = () => {
      table = model.cells(area.value);
      const got = model.columns(table, fields);
      map = got.fields;
      named = got.named;
      renderMap();
      seen(go);
    };
    // The bar at the foot does not lie over what has just opened.
    const seen = el => el.scrollIntoView && el.scrollIntoView({block: 'nearest'});
    function renderMap() {
      mapping.replaceChildren();
      const rows = named ? table.slice(1) : table;
      map.forEach((id, i) => {
        const select = node('select'),
          sample = rows.map(r => r[i] || '').find(v => v.trim()) || '';
        select.append(option('', '不用这一列'));
        for (const f of fields) select.append(verbatim(option(f.id, f.label)));
        select.value = id;
        select.addEventListener('change', () => {
          // A field takes one column: the other one lets go of it.
          map = map.map((v, k) => (k === i ? select.value : v === select.value ? '' : v));
          renderMap();
          $('fl-map-' + i).focus();
        });
        const one = field('fl-map-' + i, '第 ' + (i + 1) + ' 列', select);
        one.append(verbatim(node('span', sample.slice(0, 40), 'help')));
        mapping.append(one);
      });
      if (table.length) {
        const tick = node('input'),
          label = node('label', undefined, 'report-check');
        tick.type = 'checkbox';
        tick.id = 'fl-paste-named';
        tick.checked = named;
        tick.addEventListener('change', () => {
          named = tick.checked;
          renderMap();
          $('fl-paste-named').focus();
        });
        label.append(tick, document.createTextNode('第一行是列名，不是内容'));
        mapping.append(label);
      }
      const {count, over} = result();
      go.disabled = !count || over;
      note.className = over ? 'report-wrong' : 'help';
      note.textContent = !table.length
        ? ''
        : !count
          ? '请给至少一列选择它是什么内容。'
          : over
            ? many
              ? '一次最多 ' + d.template.max_documents + ' 份，这里会有 ' + count + ' 份。'
              : '明细最多 ' + d.template.max_rows + ' 行，这里会有 ' + count + ' 行。'
            : many
              ? '会做成 ' + count + ' 份单据。'
              : '会加 ' + count + ' 行明细。';
    }
    function result() {
      const rows = named ? table.slice(1) : table;
      if (!many) {
        const add = model.taken(rows, map, fields),
          kept = doc().rows.filter(r => !bareRow(r)).length;
        return {add, count: add.length, over: kept + add.length > d.template.max_rows};
      }
      const add = model.batch(rows, map, fields, d.template.table),
        kept = d.docs.filter(o => !bare(o)).length;
      return {
        add,
        count: add.length,
        over: kept + add.length > d.template.max_documents || add.some(o => o.rows.length > d.template.max_rows),
      };
    }
    function put() {
      const {add} = result();
      if (many) {
        const kept = d.docs.filter(o => !bare(o));
        for (const o of add) if (d.template.table && !o.rows.length) o.rows.push({});
        d.docs = [...kept, ...add];
        d.at = kept.length;
        d.page = 1;
        renderForm();
      } else {
        doc().rows = [...doc().rows.filter(r => !bareRow(r)), ...add];
        box.replaceChildren();
        renderRows();
      }
      markAll();
      changed();
      tell(many ? '做好了 ' + add.length + ' 份，请翻看核对。' : '加了 ' + add.length + ' 行。');
      $(many ? 'fl-docs' : 'fl-paste-rows')?.focus();
    }
    area.addEventListener('input', show);
    ask.setAttribute('role', 'group');
    ask.setAttribute('aria-label', many ? '一次做多份' : '从 Excel 粘贴明细');
    ask.append(
      node(
        'p',
        many
          ? d.template.table
            ? '在 Excel 里复制整张表，粘贴到下面：一行是一条明细，抬头内容相同的相邻几行合成一份单据。'
            : '在 Excel 里复制整张表，粘贴到下面：一行做成一份单据。'
          : '在 Excel 里复制几行，粘贴到下面。带着列名一起复制，会自动对应。'
      ),
      field('fl-paste-text', '粘贴在这里', area),
      mapping,
      note,
      line
    );
    line.append(
      go,
      button('复制列名', async () => {
        try {
          await navigator.clipboard.writeText(model.tsv([fields.map(f => f.label)]));
          notify('列名已复制，可以粘贴到 Excel 的第一行。', 'success');
        } catch (_) {
          notify('浏览器没有允许复制。列名是：' + fields.map(f => '“' + f.label + '”').join('、'), 'error');
        }
      }),
      button('取消', () => {
        box.replaceChildren();
        $(many ? 'fl-paste-docs' : 'fl-paste-rows')?.focus();
      })
    );
    box.replaceChildren(ask);
    // It opens where it is asked for: the detail's under its buttons, that of many documents above the boxes.
    (many ? $('fl-docs') : $('fl-rows-tools')).after(box);
    renderMap();
    area.focus();
    seen(ask);
  }

  // ---- several documents --------------------------------------------------------------------------------------------------------------------
  function turn(to) {
    d.at = to;
    d.page = 1;
    renderForm();
    markAll();
    draw(0);
  }
  function renderDocs() {
    const bar = $('fl-docs'),
      n = d.docs.length;
    bar.replaceChildren();
    if (n > 1) {
      const back = button('', () => turn(d.at - 1), 'quiet', 'left', 'fl-doc-back'),
        on = button('', () => turn(d.at + 1), 'quiet', 'right', 'fl-doc-next');
      back.setAttribute('aria-label', '上一份');
      on.setAttribute('aria-label', '下一份');
      back.disabled = d.at === 0;
      on.disabled = d.at === n - 1;
      const place = node('b', '第 ' + (d.at + 1) + ' 份，共 ' + n + ' 份');
      place.setAttribute('role', 'status');
      bar.append(
        back,
        place,
        on,
        button(
          '删掉这一份',
          () => {
            d.docs.splice(d.at, 1);
            turn(Math.min(d.at, d.docs.length - 1));
            changed();
          },
          'btn small ghost',
          'trash',
          'fl-doc-drop'
        )
      );
    }
    bar.append(
      button(
        '再加一份',
        () => {
          if (n >= d.template.max_documents) return tell('一次最多 ' + d.template.max_documents + ' 份。', 'wrong');
          d.docs.push(blank(d.template));
          turn(d.docs.length - 1);
          changed();
          first();
        },
        'btn small',
        'plus',
        'fl-doc-add'
      ),
      button('从 Excel 一次做多份', () => askPaste('documents'), 'btn small', 'table', 'fl-paste-docs')
    );
  }

  // ---- the picture --------------------------------------------------------------------------------------------------------------------------
  // The page as the server draws it, from what is right so far: what is not is left out of it, and said.
  function drawn() {
    const t = d.template,
      o = model.clean(t.fields, doc(), t.table);
    let left = 0;
    const sound = given =>
      Object.fromEntries(
        Object.entries(given).filter(([id, v]) => {
          const ok = !model.value(
            t.fields.find(f => f.id === id),
            v
          ).wrong;
          if (!ok) left++;
          return ok;
        })
      );
    const out = {values: sound(o.values)};
    if (o.rows) out.rows = o.rows.map(sound);
    return {document: out, left};
  }
  function draw(wait) {
    clearTimeout(d && d.timer);
    const v = d;
    if (!v || !v.template.pdf) return;
    v.timer = setTimeout(async () => {
      if (d !== v || v.drawing) return; // the answer that is waited for asks again
      const {document: body, left} = drawn(),
        asked = JSON.stringify([v.at, v.page, body]);
      if (asked === v.asked) return renderPicture();
      v.asked = asked;
      v.drawing = true;
      renderPicture();
      let picture = null,
        trouble = null;
      const facts = {};
      try {
        const bytes = await call(at(v.template) + '/previews', {
          method: 'POST',
          body: {version: v.template.version, document: body, page: v.page},
          binary: 'image/png',
          facts,
        });
        if (!whole(facts.page, 1) || !whole(facts.pages, facts.page)) throw refused();
        let raw = '';
        for (const b of bytes) raw += String.fromCharCode(b);
        picture = node('img');
        picture.id = 'fl-image';
        picture.alt = '单据的效果';
        picture.src = 'data:image/png;base64,' + btoa(raw);
        if (picture.decode)
          await picture.decode().catch(() => {
            throw refused();
          });
      } catch (error) {
        trouble = error;
      }
      v.drawing = false;
      if (d !== v || (trouble && stale(trouble))) return;
      v.trouble = trouble;
      if (trouble) v.asked = '';
      if (picture) Object.assign(v, {picture, left, page: facts.page, pages: facts.pages, shows: v.at});
      if (picture) v.asked = JSON.stringify([JSON.parse(asked)[0], facts.page, body]);
      renderPicture();
      // Something was typed meanwhile, or another page was asked for.
      const now = JSON.stringify([v.at, v.page, drawn().document]);
      if (now !== asked && now !== v.asked) draw(trouble ? WAIT : 0);
    }, wait);
  }
  function renderPicture() {
    const box = $('fl-picture');
    if (!box) return;
    const note = node('p', '', 'help'),
      bar = node('div', undefined, 'fl-pages');
    note.id = 'fl-state';
    if (!d.template.pdf) {
      note.textContent = '这里没有配置 PDF，看不到效果。';
      return box.replaceChildren(note);
    }
    box.replaceChildren(note);
    box.classList.toggle('fl-old', d.drawing || !!d.trouble);
    if (d.trouble && !d.drawing) {
      note.className = 'report-wrong';
      note.textContent = said(d.trouble);
      if (d.trouble.code === 'TEMPLATE_NOT_PUBLISHED' || d.trouble.status === 404) box.append(renewal());
      else box.append(button('再试一次', () => draw(0), 'btn small', 'refresh', 'fl-redraw'));
    } else if (!d.picture) note.textContent = '正在画…';
    else
      note.textContent = d.left
        ? '有 ' + d.left + ' 处还没填对，图上先空着。'
        : '下载的 PDF 就是这个样子，只是没有 PREVIEW 那一行。';
    if (d.picture) {
      if (d.pages > 1) {
        const back = button('', () => page(d.page - 1), 'quiet', 'left', 'fl-page-back'),
          on = button('', () => page(d.page + 1), 'quiet', 'right', 'fl-page-next');
        back.setAttribute('aria-label', '上一页');
        on.setAttribute('aria-label', '下一页');
        back.disabled = d.page <= 1;
        on.disabled = d.page >= d.pages;
        bar.append(back, node('span', '第 ' + d.page + ' 页，共 ' + d.pages + ' 页'), on);
        box.append(bar);
      }
      box.append(d.picture);
    }
  }
  function page(to) {
    const from = document.activeElement && document.activeElement.id;
    d.page = to;
    renderPicture();
    if ($(from)) $(from).focus();
    draw(0);
  }

  // ---- saving and the file ------------------------------------------------------------------------------------------------------------------
  function tell(text, kind) {
    const p = $('fl-note');
    if (!p) return;
    p.className = kind === 'wrong' ? 'report-wrong' : 'help';
    p.replaceChildren(document.createTextNode(text));
  }
  function changed() {
    tell('');
    work();
    renderActions();
    draw(WAIT);
  }
  function renderActions() {
    const save = $('fl-save'),
      state = $('fl-saved');
    if (!save) return;
    for (const id of ['fl-save', 'fl-pdf', 'fl-print']) if ($(id)) $(id).disabled = !!d.busy;
    save.lastChild.textContent = d.busy === 'save' ? '正在保存…' : '保存';
    if ($('fl-pdf')) $('fl-pdf').lastChild.textContent = d.busy === 'pdf' ? '正在生成…' : '下载 PDF';
    if ($('fl-print')) $('fl-print').lastChild.textContent = d.busy === 'print' ? '正在生成…' : '打印';
    state.textContent = dirty() ? (d.record ? '有未保存的修改' : '') : d.record ? '已保存' : '';
  }
  // A record that got no name of its own is called by its template and the first thing that was typed.
  function called() {
    if (d.name.trim()) return d.name.trim();
    const t = d.template,
      o = model.clean(t.fields, d.docs[0], t.table),
      f = t.fields.find(x => x.scope === 'document' && x.type === 'text' && o.values[x.id]),
      parts = [t.name || '填写的单据', f ? o.values[f.id].replace(/\s+/g, ' ') : ''].filter(Boolean);
    return [...parts.join(' · ')].slice(0, model.LIMITS.name).join('').trim();
  }
  // An answer that did not come, or was none, leaves open whether what was asked for was done.
  const unsure = error => !(error.status >= 400 && error.status < 500);
  // What a record says, however its parts are ordered.
  function says(o) {
    const sorted = given => Object.entries(given || {}).sort(([a], [b]) => (a < b ? -1 : 1));
    return JSON.stringify([o.version, o.name, o.documents.map(x => [sorted(x.values), (x.rows || []).map(sorted)])]);
  }
  // One request that keeps something. v.sent has what was sent without an answer, and may be there or not.
  async function keep(v, body, path, options) {
    if (!v.sent.includes(body)) v.sent.push(body);
    try {
      const got = await call(path, options);
      if (!validHead(got)) throw refused();
      v.record = {id: got.id, revision: got.revision, name: got.name};
      v.sent = [];
      return got;
    } catch (error) {
      if (!unsure(error)) v.sent = v.sent.filter(o => o !== body);
      throw error;
    }
  }
  const make = (v, body) =>
    keep(v, body, '/fills', {
      method: 'POST',
      key: v.key,
      body: {space: v.template.space, template_id: v.template.id, ...body},
    });
  const change = (v, body) =>
    keep(v, body, '/fills/' + v.record.id, {
      method: 'PUT',
      body: {expected_revision: v.record.revision, ...body},
    });
  // What was typed is kept as it is; whether it is complete is asked when the file is made. When an answer was lost, nothing is kept twice: a new
  // record is asked for again as it was, with the same key, and the server answers the one it made then; and a change that finds the record
  // changed looks whether it was changed by the one that had no answer.
  async function put() {
    const v = d,
      body = {version: v.template.version, name: called(), documents: content(v)};
    let got = null;
    if (!v.record) {
      let made = v.sent[0] || body;
      try {
        got = await make(v, made);
      } catch (error) {
        // It is not there, and the server would not have it now: what is typed now goes in its place.
        if (made === body || unsure(error) || error.code === 'IDEMPOTENCY_CONFLICT') throw error;
        got = await make(v, (made = body));
      }
      if (says(made) !== says(body)) got = null;
    }
    if (!got) {
      const before = v.sent.map(says);
      try {
        got = await change(v, body);
      } catch (error) {
        if (error.code !== 'IDEMPOTENCY_CONFLICT' || !before.length) throw error;
        const now = await record(v.record.id),
          there = says({version: now.template.version, name: now.name, documents: now.documents});
        if (!before.includes(there)) throw error;
        v.record.revision = now.revision;
        if (there === says(body)) {
          v.sent = [];
          got = now;
        } else got = await change(v, body);
      }
    }
    const typed = v.name.trim() ? v.name.trim() : got.name;
    v.saved = JSON.stringify([typed, body.documents]);
    if (!v.name.trim()) {
      v.name = got.name;
      if (d === v && $('fl-name')) $('fl-name').value = got.name;
    }
    v.note = '';
    if (d === v) $('fl-changed')?.remove();
  }
  async function act(what, fn) {
    const v = d;
    if (v.busy) return;
    v.busy = what;
    quiet();
    tell('');
    renderActions();
    try {
      await fn(v);
    } catch (error) {
      if (stale(error)) return;
      if (d !== v) notify(said(error), 'error');
      else trouble(error);
    } finally {
      v.busy = '';
      if (d === v) renderActions();
    }
  }
  const save = () =>
    act('save', async v => {
      await put();
      if (d === v) tell('已经保存。只有你自己看得到。');
    });
  function trouble(error) {
    if (error.fillProblems) {
      d.checked = true;
      const p = error.fillProblems[0];
      if (p.document < d.docs.length && p.document !== d.at) turn(p.document);
      markAll();
      return tell('还有没填好的地方。', 'wrong');
    }
    if (whole(error.document, 0) && error.document < d.docs.length && error.document !== d.at) turn(error.document);
    // Without a status there was no answer, and what was sent may have come through.
    if (!error.status && d.sent.length)
      return tell('没有等到答复，还不知道有没有保存。再按一次就行，不会存成两份。', 'wrong');
    tell('没有完成：' + said(error), 'wrong');
    if (error.code === 'TEMPLATE_NOT_PUBLISHED' || error.status === 404) $('fl-note').append(' ', renewal());
    if (error.code === 'IDEMPOTENCY_CONFLICT')
      $('fl-note').append(
        ' ',
        button(
          '另存为新的一份',
          () => {
            Object.assign(d, {record: null, saved: '', key: newKey(), sent: []});
            save();
          },
          'btn small',
          undefined,
          'fl-apart'
        )
      );
  }
  // The template has another version now, or none: what was typed goes over to it, or stays where it was saved.
  function renewal() {
    return button(
      '换到现在的版本',
      async () => {
        const v = d;
        try {
          const t = await template(v.template.space, v.template.id);
          if (d !== v) return;
          const {docs, lost} = carried(t, content(v), v.template.fields),
            rec = v.record,
            name = v.name;
          start(
            t,
            docs,
            rec,
            '已经换到模板的新版本，请核对一遍。' +
              (lost.length ? '新版本里没有这些内容了：' + lost.join('、') + '。' : '')
          );
          Object.assign(d, {name, saved: '', key: v.key, sent: v.sent});
          render();
          root.querySelector('h1').focus({preventScroll: true});
        } catch (error) {
          if (stale(error) || d !== v) return;
          tell(
            error.status === 404
              ? '这个模板已经撤回，不能再出单据。保存过的内容还在“我填过的”里。'
              : '没有完成：' + said(error),
            'wrong'
          );
        }
      },
      'btn small',
      'refresh',
      'fl-renew'
    );
  }
  // Everything that is still wrong in all the documents; the first one that has any comes on show, with the focus in the box.
  function complete() {
    const t = d.template;
    let count = 0,
      place = null;
    d.docs.forEach((o, n) => {
      const rows = o.rows.map((r, i) => i).filter(i => !bareRow(o.rows[i])),
        got = model.read(t.fields, model.clean(t.fields, o, t.table), t.table, true);
      count += got.problems.length;
      if (!place && got.problems.length) {
        const p = got.problems[0];
        place = {n, field: p.field, row: p.row === null ? null : rows[p.row]};
      }
    });
    if (!count) return true;
    d.checked = true;
    if (place.n !== d.at) turn(place.n);
    markAll();
    tell(d.docs.length > 1 ? '第 ' + (place.n + 1) + ' 份还没有填好。' : '还有 ' + count + ' 处没有填好。', 'wrong');
    const f = t.fields.find(o => o.id === place.field) || scoped('row').find(o => !o.product);
    if (f) focus(boxID(f, f.scope === 'document' ? null : place.row || 0));
    return false;
  }
  function output(what) {
    if (d.busy || !complete()) return;
    act(what, async v => {
      if (dirty() || !v.record) await put();
      const bytes = await call('/fills/' + v.record.id + '/outputs', {
        method: 'POST',
        body: {revision: v.record.revision},
        binary: 'application/pdf',
      });
      const name =
        [...v.record.name]
          .filter(c => !/[\\/:*?"<>|\x00-\x1f]/.test(c))
          .join('')
          .trim() || 'filled-in';
      const beside = what === 'print' && ports.print(bytes, name + '.pdf');
      if (what !== 'print') ports.keep(bytes, name + '.pdf');
      if (d === v)
        tell(
          what !== 'print'
            ? 'PDF 已开始下载，内容也保存了。'
            : beside
              ? '已在新标签页打开，在那里打印。内容也保存了。'
              : '浏览器没有允许打开新标签页，PDF 已开始下载：打开它就能打印。'
        );
    });
  }

  // ---- the view of a document that is filled in -----------------------------------------------------------------------------------------------
  function renderForm() {
    const form = $('fl-form'),
      head = scoped('document'),
      name = node('input'),
      docs = node('div', undefined, 'report-line'),
      paste = node('div');
    name.type = 'text';
    name.value = d.name;
    name.maxLength = model.LIMITS.name;
    name.placeholder = '不写就用单据名和第一项内容';
    name.autocomplete = 'off';
    name.addEventListener('input', () => {
      d.name = name.value;
      renderActions();
    });
    docs.id = 'fl-docs';
    docs.tabIndex = -1;
    paste.id = 'fl-paste';
    form.replaceChildren(docs, paste);
    if (head.length) {
      const box = node('div', undefined, 'fl-values');
      for (const f of head)
        if (f.product) {
          const one = node('div', undefined, 'field fl-short'),
            line = node('div', undefined, 'lp-name');
          line.append(verbatim(node('span', f.label)), node('span', '自动算', 'help'));
          one.append(line, made(f, null));
          box.append(one);
        } else box.append(valueBox(f));
      form.append(box);
    }
    if (d.template.table) {
      const rows = node('div'),
        tools = node('div', undefined, 'report-line');
      rows.id = 'fl-rows';
      tools.id = 'fl-rows-tools';
      tools.append(
        button('加一行', addRow, 'btn small', 'plus', 'fl-row-add'),
        button('从 Excel 粘贴', () => askPaste('rows'), 'btn small', 'table', 'fl-paste-rows')
      );
      form.append(node('h3', '明细'), rows, tools);
    }
    form.append(field('fl-name', '这份记录的名称（只给你自己看）', name));
    renderDocs();
    if (d.template.table) renderRows();
    else work();
  }
  function render() {
    const t = d.template,
      form = node('form'),
      side = node('div'),
      note = node('p', '', 'help'),
      saved = node('span', '', 'help'),
      box = node('article', undefined, 'panel fl-panel'),
      left = node('div', undefined, 'fl-left');
    form.id = 'fl-form';
    form.noValidate = true;
    form.addEventListener('submit', event => event.preventDefault());
    side.id = 'fl-picture';
    note.id = 'fl-note';
    note.setAttribute('role', 'status');
    saved.id = 'fl-saved';
    // What is done with it stays in sight however long the form is.
    const tools = node('div', undefined, 'page-actions'),
      bar = node('div', undefined, 'fl-bar');
    tools.append(saved, button('保存', save, 'btn', 'save', 'fl-save'));
    if (t.pdf)
      tools.append(
        button('打印', () => output('print'), 'btn', 'print', 'fl-print'),
        button('下载 PDF', () => output('pdf'), 'btn primary', 'download', 'fl-pdf')
      );
    left.append(form);
    box.append(left, side);
    root.replaceChildren(
      button('全部单据', leave, 'btn small ghost', 'left', 'fl-back'),
      heading(t.name || NAMELESS, '填的内容只有你自己看得到。PDF 的页脚会写明“人工填写”。', !!t.name)
    );
    if (d.note) {
      const p = node('p', d.note, 'report-silent');
      p.id = 'fl-changed';
      root.append(p);
    }
    bar.append(note, tools);
    root.append(box, bar);
    renderForm();
    renderPicture();
    renderActions();
    draw(0);
  }
  // A record whose template was withdrawn or deleted: it is read, and may be deleted.
  function renderPast() {
    const f = past,
      name = id => (f.fields.find(o => o.id === id) || {label: id}).label,
      ask = node('div'),
      body = node('div', undefined, 'label-body');
    f.documents.forEach((o, n) => {
      if (f.documents.length > 1) body.append(node('h3', '第 ' + (n + 1) + ' 份'));
      const list = node('dl', undefined, 'fl-past');
      for (const [id, v] of Object.entries(o.values))
        list.append(verbatim(node('dt', name(id))), verbatim(node('dd', v)));
      body.append(list);
      if (!o.rows || !o.rows.length) return;
      const ids = f.fields.length
          ? f.fields.filter(x => x.scope === 'row' && !x.product).map(x => x.id)
          : [...new Set(o.rows.flatMap(r => Object.keys(r)))],
        t = node('table', undefined, 'tasks-table'),
        head = node('tr'),
        thead = node('thead'),
        rows = node('tbody'),
        wrap = node('div', undefined, 'table-wrap');
      for (const id of ids) head.append(verbatim(node('th', name(id))));
      for (const r of o.rows) {
        const row = node('tr');
        for (const id of ids) row.append(verbatim(node('td', r[id] || '')));
        rows.append(row);
      }
      thead.append(head);
      t.append(thead, rows);
      wrap.append(t);
      body.append(wrap);
    });
    const box = node('article', undefined, 'panel');
    box.append(body);
    root.replaceChildren(
      button('全部单据', leave, 'btn small ghost', 'left', 'fl-back'),
      heading(
        f.name,
        '这个模板已经撤回，不能再出单据。这里是你填过的内容。',
        true,
        button(
          '删除',
          () => {
            ask.replaceChildren(
              question(
                '填过的内容会删除，不能恢复。已经下载的文件不受影响。',
                '确认删除',
                () => remove(f, ask),
                () => {
                  ask.replaceChildren();
                  $('fl-remove').focus();
                }
              )
            );
            $('fills-confirm').focus();
          },
          'btn danger',
          'trash',
          'fl-remove'
        )
      ),
      ask,
      box
    );
    root.querySelector('h1').focus({preventScroll: true});
  }
  function close() {
    clearTimeout(d && d.timer);
    d = past = null;
  }
  async function leave() {
    if (dirty() && !fresh() && !(await ports.discard('这份单据有未保存的内容。继续会丢掉这些内容。'))) return;
    close();
    if (listing) renderList(true);
    load(true);
  }
  // Nothing was typed yet.
  const fresh = () => !d.record && !d.name.trim() && d.docs.every(bare);
  window.addEventListener('beforeunload', event => {
    if (dirty() && !fresh()) event.preventDefault();
  });

  return {
    // The page is looked at: what was being filled in is still there. With a template it is opened to be filled in.
    show(target) {
      if (target) return begin(target.space, target.id);
      if (d) return draw(0);
      if (past) return;
      load();
    },
    unsaved: () => dirty() && !fresh(),
    clear() {
      close();
      reads++;
      listing = null;
      sought = '';
      root.replaceChildren();
    },
  };
};
