'use strict';
// The editor of a report (S28-D, docs/ADR_0031_THE_REPORT.md decisions 1, 2 and 6, docs/S28D_SCOPE.md): the page on which a designer says
// what a report asks, what the reader chooses, what is fixed, how it is sorted, which documents and which files it offers. It starts from a
// query of the workbench (存为报表) or from a saved version. The table is made where the data is: the workbench's layout designer, to which
// the page sends the person and from which it takes the columns back. The page holds a draft in memory and nothing else; saving makes a
// version, which nobody but the designers and publishers sees until it is published on the report's own page (reports.js).
//
// What is not saved stays in memory until it is saved, given up or the person signs out: the list says which reports have such changes, and
// going to another page and back loses nothing.
//
// Ports (reports.js, app.js): root; node, button; call(path, options), stale(error), message(error), notify(text, type); catalog(integration),
// directory(integration), check(dataset), valid(view, id); valueControl(of, changed): one value (reports.js); operators() → the operators in
// words; formats: the export formats by name; makes() → the ones this deployment makes; folders() → the folders in use; design(request) →
// the workbench with the report's table in its layout designer; saved(space, id, version), leave(space, id), deleted(): where to go next.
window.createReportingReportEditor = function (ports) {
  const {node, button, root} = ports;
  const pathOf = space => (space === 'team' ? '/team' : '') + '/reports';
  const copy = v => JSON.parse(JSON.stringify(v)),
    bytes = text => new TextEncoder().encode(text.trim()).length;
  const numeric = c => c.type === 'integer' || c.type === 'decimal';
  const MAX_PARAMETERS = 18, // reports.MaxParameters: every filter a query may carry, the companies and the date
    MAX_FIXED = 16,
    MAX_NAME = 120, // bytes of a name or a folder, as the server counts them
    MAX_SORT = 3,
    MAX_SHOWN = 8; // reports.MaxPresentations: the table, the summaries and the documents
  const summing = window.reportingSummaries;
  const drafts = new Map(); // what is being written, by key: 'new', or <space>:<id>
  let draft = null, // the one on the page
    waiting = null, // {query, layout}: 存为报表 pressed while another new report is not saved
    opening = 0,
    saving = false;

  // ---- a draft ----------------------------------------------------------------------------------------------------------------------
  const keyOf = c => c.kind + (c.kind === 'filter' ? ':' + c.field + ':' + c.operator : '');
  // A parameter's id is what a schedule and a link know it by, so it is made once, from what the parameter is, and kept.
  function idOf(c, taken) {
    let base =
      c.kind === 'companies'
        ? 'company'
        : c.kind === 'as_of'
          ? 'as_of'
          : c.field
              .split('.')
              .pop()
              .toLowerCase()
              .replace(/[^a-z0-9_]+/g, '_')
              .replace(/^[^a-z]+/, '') || 'filter';
    if (c.kind === 'filter' && !['eq', 'in', 'between'].includes(c.operator)) base += '_' + c.operator;
    base = base.slice(0, 28);
    let id = base;
    for (let n = 2; taken.includes(id); n++) id = base + '_' + n;
    return id;
  }
  const columnOf = id => draft.dataset.columns.find(c => c.id === id);
  const filterOf = field => draft.spec.filters.find(f => f.field === field);
  const valueless = op => op === 'null' || op === 'not_null';
  // The name a new condition has for its reader: the field, and the operator where a field alone would say something else.
  function labelOf(c) {
    if (c.kind === 'companies') return '公司';
    if (c.kind === 'as_of') return '数据时点';
    const column = columnOf(c.field),
      name = column ? column.label : c.field;
    return ['eq', 'in', 'between'].includes(c.operator) ? name : name + ports.operators()[c.operator];
  }
  const taken = () => draft.conditions.map(c => c.id).filter(Boolean);
  function condition(kind, field, operator, by, value) {
    const c = {kind, field, operator, by, value: value || null, help: '', required: kind !== 'filter'};
    c.label = labelOf(c);
    c.id = idOf(c, taken());
    return c;
  }
  // The date of a query as a word, where one says the same today: a report that always asks for the day it was made is of little use.
  function dateValue(date, zone) {
    const day = (ms, first) => {
      const p = new Intl.DateTimeFormat('en-CA', {timeZone: zone, year: 'numeric', month: '2-digit', day: '2-digit'});
      return p.format(new Date(ms)).slice(0, first ? 8 : 10) + (first ? '01' : '');
    };
    const now = Date.now();
    if (date === day(now)) return {relative: 'today'};
    if (date === day(now - 86400000)) return {relative: 'yesterday'};
    const first = day(now, true);
    if (date === first) return {relative: 'month_start'};
    if (date === new Date(Date.parse(first + 'T00:00:00Z') - 86400000).toISOString().slice(0, 10))
      return {relative: 'last_month_end'};
    return null;
  }
  const plainTable = dataset => ({
    columns: dataset.columns.map(c => ({id: c.id, align: numeric(c) ? 'right' : 'left'})),
  });
  // The report's table of a layout (ADR 0024): the same words without the layout's own envelope.
  function tableOf(layout) {
    const t = {columns: copy(layout.columns)};
    for (const key of ['title', 'footnote', 'subtotals', 'marks']) if (layout[key]) t[key] = copy(layout[key]);
    return t;
  }
  async function context(binding) {
    const [datasets, directory] = await Promise.all([
      ports.catalog(binding.integration_id),
      ports.directory(binding.integration_id),
    ]);
    const versions = datasets.filter(d => d.dataset.id === binding.dataset.id),
      dataset = versions.find(d => d.dataset.version === binding.dataset.version) || null;
    return {versions, dataset, directory};
  }
  // A new report of a query and a layout of the workbench. What the person narrowed by becomes a condition the reader may change, which
  // starts from the same value; whether there is a value cannot be asked of a reader, so it is fixed.
  async function compose(query, layout, anew) {
    const mine = ++opening;
    if (drafts.has('new') && !anew) {
      waiting = {query: copy(query), layout: layout && copy(layout)};
      return true;
    }
    waiting = null;
    const binding = {integration_id: query.integration_id, dataset: copy(query.dataset)};
    const {versions, dataset, directory} = await context(binding);
    if (mine !== opening) return false;
    if (!dataset) throw Object.assign(new Error('DATASET_ABSENT'), {status: 403, detail: {reason: 'DATASET_ABSENT'}});
    drafts.set('new', {
      key: 'new',
      space: 'team',
      id: '',
      version: 0,
      name: '',
      description: '',
      folder: '',
      binding,
      versions,
      dataset,
      directory,
      spec: ports.check(dataset),
      conditions: [],
      sort: copy(query.sort || []),
      table: layout ? tableOf(layout) : plainTable(dataset),
      summaries: [],
      documents: [],
      formats: ports.makes().filter(f => ports.formats[f]),
      dirty: true,
      problem: null,
    });
    draft = drafts.get('new');
    draft.conditions.push(
      condition('companies', undefined, undefined, 'reader', null),
      condition('as_of', undefined, undefined, 'reader', dateValue(query.as_of, dataset.timezone))
    );
    for (const f of query.filters || []) {
      let values = null;
      if (f.operator === 'in' || f.operator === 'between') values = JSON.parse(f.value);
      else if (!valueless(f.operator)) values = [f.value];
      const c = condition('filter', f.field, f.operator, values ? 'reader' : 'author', values && {values});
      const spec = filterOf(f.field);
      if (spec && spec.required) c.required = true;
      draft.conditions.push(c);
    }
    return true;
  }
  // A saved version, to be changed: the latest, or the one that was on show. A save makes the next version after the latest either way.
  async function open(space, id, from) {
    const key = space + ':' + id;
    const mine = ++opening;
    draft = drafts.get(key) || null;
    if (draft) return render();
    root.replaceChildren(node('p', '正在打开报表…', 'help'));
    try {
      const path = pathOf(space) + '/' + id,
        latest = await ports.call(path);
      if (!ports.valid(latest, id))
        throw Object.assign(new Error('INVALID_RESPONSE'), {status: 0, code: 'INVALID_RESPONSE'});
      const view = from && from < latest.version ? await ports.call(path + '?version=' + from) : latest;
      if (!ports.valid(view, id))
        throw Object.assign(new Error('INVALID_RESPONSE'), {status: 0, code: 'INVALID_RESPONSE'});
      const c = view.config,
        {versions, dataset, directory} = await context(c.binding);
      if (mine !== opening) return;
      // Its dataset version may have left the catalogue: the newest one of the same dataset is what the report can move to.
      const now = dataset || versions[versions.length - 1];
      if (!now) throw Object.assign(new Error('DATASET_ABSENT'), {status: 403, detail: {reason: 'DATASET_ABSENT'}});
      draft = {
        key,
        space,
        id,
        version: latest.version,
        from: view.version,
        name: c.name,
        description: c.description || '',
        folder: c.folder || '',
        binding: copy(c.binding),
        versions,
        dataset: now,
        directory,
        spec: ports.check(now),
        conditions: [],
        sort: copy(c.sort || []),
        table: null,
        summaries: [],
        documents: [],
        formats: (c.export_formats || []).slice(),
        dirty: view !== latest,
        problem: null,
      };
      drafts.set(key, draft);
      for (const p of c.parameters || [])
        draft.conditions.push({
          kind: p.target.kind,
          field: p.target.field,
          operator: p.target.operator,
          by: 'reader',
          id: p.id,
          label: p.label,
          help: p.help || '',
          required: p.required === true,
          value: p.default ? copy(p.default) : null,
        });
      const fixed = (kind, field, operator, value) => {
        const made = condition(kind, field, operator, 'author', value ? copy(value) : null);
        if (kind === 'filter') draft.conditions.push(made);
        else
          draft.conditions.splice(
            kind === 'companies' ? 0 : draft.conditions[0]?.kind === 'companies' ? 1 : 0,
            0,
            made
          );
      };
      if (c.fixed.company_ids) fixed('companies', undefined, undefined, {values: c.fixed.company_ids});
      if (c.fixed.as_of) fixed('as_of', undefined, undefined, c.fixed.as_of);
      for (const f of c.fixed.filters || []) fixed('filter', f.field, f.operator, f.value);
      for (const p of c.presentations)
        if (p.kind === 'table') draft.table = Object.assign({}, copy(p.table), p.label ? {label: p.label} : {});
        else if (p.kind === 'summary') draft.summaries.push({label: p.label, summary: copy(p.summary), named: true});
        else
          draft.documents.push({
            label: p.label,
            id: p.template.id,
            version: p.template.version,
            print: p.print === true,
          });
      if (!dataset) moveTo(now);
      render();
    } catch (error) {
      if (ports.stale(error) || mine !== opening) return;
      const words = said(error);
      drafts.delete(key);
      draft = null;
      const note = node('div', undefined, 'empty');
      note.append(
        node('b', '这张报表打不开'),
        node('p', words),
        button('返回', () => ports.leave(space, id))
      );
      root.replaceChildren(note);
    }
  }
  // The report on another version of its dataset: columns that are gone leave the table and the sort; a condition the version does not
  // publish stays on the page, marked, until the person removes or replaces it.
  function moveTo(dataset) {
    draft.dataset = dataset;
    draft.spec = ports.check(dataset);
    draft.binding.dataset = copy(dataset.dataset);
    const has = id => dataset.columns.some(c => c.id === id),
      gone = [];
    if (draft.table) {
      const t = draft.table;
      gone.push(...t.columns.filter(c => !has(c.id)).map(c => c.label || c.id));
      t.columns = t.columns.filter(c => has(c.id));
      if (t.subtotals && !has(t.subtotals.by)) delete t.subtotals;
      if (t.marks) t.marks = t.marks.filter(m => has(m.column));
      if (t.marks && !t.marks.length) delete t.marks;
      if (!t.columns.length) draft.table = plainTable(dataset);
    }
    // A summary whose groups are gone is gone with them; one that has lost a metric keeps the others.
    draft.summaries = draft.summaries.filter(v => {
      const s = v.summary;
      if (s.metrics) s.metrics = s.metrics.filter(m => summing.metricsOf(dataset).some(c => c.id === m.id));
      const kept = summing.fits(s, dataset);
      if (!kept) gone.push('汇总“' + v.label + '”');
      return kept;
    });
    draft.sort = draft.sort.filter(s =>
      draft.spec.sorts.some(o => o.field === s.field && o.directions.includes(s.direction))
    );
    draft.moved = gone.length
      ? '已改用数据集版本 ' + dataset.dataset.version + '。新版本没有的已去掉：' + gone.join('、') + '。'
      : '已改用数据集版本 ' + dataset.dataset.version + '。';
    draft.dirty = true;
  }

  // ---- the document the draft stands for -----------------------------------------------------------------------------------------------
  function build() {
    const d = draft,
      config = {schema_version: '1.0', name: d.name.trim()};
    if (d.description.trim()) config.description = d.description.trim();
    if (d.folder.trim()) config.folder = d.folder.trim();
    config.binding = copy(d.binding);
    const asked = d.conditions.filter(c => c.by === 'reader');
    if (asked.length)
      config.parameters = asked.map(c => {
        const p = {id: c.id, label: c.label.trim()};
        if (c.help.trim()) p.help = c.help.trim();
        if (c.required) p.required = true;
        p.target = c.kind === 'filter' ? {kind: 'filter', field: c.field, operator: c.operator} : {kind: c.kind};
        if (c.value) p.default = copy(c.value);
        return p;
      });
    config.fixed = {};
    const filters = [];
    for (const c of d.conditions.filter(c => c.by === 'author'))
      if (c.kind === 'companies') config.fixed.company_ids = c.value ? c.value.values : [];
      else if (c.kind === 'as_of') config.fixed.as_of = c.value ? copy(c.value) : {values: ['']};
      else filters.push(Object.assign({field: c.field, operator: c.operator}, c.value ? {value: copy(c.value)} : {}));
    if (filters.length) config.fixed.filters = filters;
    if (d.sort.length) config.sort = copy(d.sort);
    config.presentations = d.summaries.map(v => ({kind: 'summary', label: v.label.trim(), summary: copy(v.summary)}));
    if (d.table) {
      const {label, ...table} = d.table;
      config.presentations.push(Object.assign({kind: 'table'}, label ? {label} : {}, {table: copy(table)}));
    }
    for (const p of d.documents)
      config.presentations.push(
        Object.assign(
          {kind: 'document', label: p.label.trim(), template: {id: p.id, version: p.version}},
          p.print ? {print: true} : {}
        )
      );
    const formats = d.table || d.summaries.length ? d.formats.filter(f => ports.makes().includes(f)) : [];
    if (formats.length) config.export_formats = formats;
    return config;
  }

  // ---- the page ---------------------------------------------------------------------------------------------------------------------
  const addressOf = d => (d.id ? 'reports/' + d.space + '/' + d.id + '/edit' : 'reports/new');
  let note = null, // the line beside 保存
    state = null, // 有未保存的修改
    saveButton = null,
    rows = []; // the conditions on show: {condition, el, control}
  function says(text, bad) {
    if (!note) return;
    note.textContent = text;
    note.classList.toggle('report-wrong', !!bad);
  }
  function touched() {
    if (!draft) return;
    draft.dirty = true;
    draft.problem = null;
    says('');
    if (state) state.hidden = false;
  }
  function panel(title, lead) {
    const p = node('section', undefined, 'panel report-part'),
      h = node('h2', title);
    h.id = 'report-part-' + ++parts;
    p.setAttribute('aria-labelledby', h.id);
    const head = node('div', undefined, 'panel-heading'),
      words = node('div');
    words.append(h);
    if (lead) words.append(node('p', lead));
    head.append(words);
    p.append(head);
    return p;
  }
  let parts = 0;
  function textField(id, name, value, max, set, extra) {
    const box = node('div', undefined, 'field'),
      label = node('label', name),
      input = node('input');
    label.htmlFor = input.id = id;
    input.type = 'text';
    input.maxLength = max;
    input.autocomplete = 'off';
    input.value = value;
    input.addEventListener('input', () => {
      set(input.value);
      touched();
    });
    box.append(label, input);
    if (extra) box.append(extra);
    return box;
  }
  function select(name, pairs, value, chosen) {
    const s = node('select');
    s.setAttribute('aria-label', name);
    for (const [v, text] of pairs) {
      const o = node('option', text);
      o.value = v;
      s.append(o);
    }
    s.value = value;
    s.addEventListener('change', () => chosen(s.value));
    return s;
  }
  function quiet(name, text, fn) {
    const b = button('', fn, 'quiet', name);
    b.setAttribute('aria-label', text);
    b.title = text;
    return b;
  }
  // Drawn again after a change of what is on the page; the focus goes back to the control it was on, or to the one asked for.
  function render(focus) {
    if (!draft) return;
    const d = draft,
      active = focus || (root.contains(document.activeElement) && document.activeElement.id);
    parts = 0;
    root.replaceChildren();
    const top = node('div', undefined, 'page-heading'),
      words = node('div'),
      title = node('h1', d.id ? '编辑报表' : '新报表');
    title.id = 'report-editor-title';
    title.tabIndex = -1;
    words.append(
      title,
      node(
        'p',
        d.id
          ? d.from < d.version
            ? '从版本 ' +
              d.from +
              ' 的内容改起。保存后是版本 ' +
              (d.version + 1) +
              '。读者看到的是已发布的版本，发布以后才变。'
            : '保存后是版本 ' + (d.version + 1) + '。读者看到的是已发布的版本，发布以后才变。'
          : '保存以后只有设计者和发布者看得到，发布以后读者才能打开。'
      )
    );
    state = node('span', '有未保存的修改', 'badge neutral');
    state.id = 'report-editor-dirty';
    state.hidden = !d.dirty;
    top.append(words, state);
    root.append(top);
    if (waiting && d.key === 'new') {
      const line = node('div', undefined, 'report-silent report-line');
      line.id = 'report-editor-waiting';
      line.setAttribute('role', 'status');
      line.append(
        node('span', '这张新报表还没有保存。保存或放弃以后，才能把刚才的查询存为另一张。'),
        button(
          '放弃这张，改用刚才的查询',
          () => {
            const w = waiting;
            compose(w.query, w.layout, true).then(
              () => render('report-editor-title'),
              error => !ports.stale(error) && ports.notify(said(error), 'error')
            );
          },
          'btn small',
          undefined,
          'report-editor-replace'
        )
      );
      root.append(line);
    }
    if (d.moved) {
      const line = node('p', d.moved, 'report-silent');
      line.id = 'report-editor-moved';
      line.setAttribute('role', 'status');
      root.append(line);
    }
    root.append(identityPart(), conditionPart(), sortPart(), summaryPart(), tablePart(), documentPart(), actionPart());
    const target = active && document.getElementById(active);
    if (target) target.focus();
    else title.focus({preventScroll: true});
    if (d.problem) says(d.problem, true);
  }
  function identityPart() {
    const d = draft,
      p = panel('名称与位置'),
      grid = node('div', undefined, 'report-part-body report-identity');
    grid.append(
      textField('report-edit-name', '名称', d.name, 120, v => (d.name = v)),
      textField('report-edit-description', '说明（可不填）', d.description, 400, v => (d.description = v))
    );
    const folders = node('datalist');
    folders.id = 'report-edit-folders';
    for (const f of ports.folders()) {
      const o = node('option');
      o.value = f;
      folders.append(o);
    }
    const folder = textField('report-edit-folder', '文件夹（可不填）', d.folder, 120, v => (d.folder = v), folders);
    folder.querySelector('input').setAttribute('list', folders.id);
    grid.append(folder);
    const place = node('div', undefined, 'field'),
      label = node('label', '保存到');
    if (d.id) place.append(label, node('p', d.space === 'team' ? '团队报表' : '我的报表', 'report-fact'));
    else {
      const s = select(
        '保存到',
        [
          ['team', '团队报表：发布以后，能读这些数据的同事都看得到'],
          ['my', '我的报表：只有我自己'],
        ],
        d.space,
        v => {
          if (d.documents.length) d.documents = [];
          d.space = v;
          touched();
          render('report-edit-space');
        }
      );
      s.id = label.htmlFor = 'report-edit-space';
      place.append(label, s);
    }
    const data = node('div', undefined, 'field'),
      dataLabel = node('label', '数据集');
    if (d.versions.length > 1) {
      const s = select(
        '数据集',
        d.versions.map(v => [v.dataset.version, v.dataset.id + ' · 版本 ' + v.dataset.version]),
        d.dataset.dataset.version,
        v => {
          moveTo(d.versions.find(x => x.dataset.version === v));
          render('report-edit-dataset');
        }
      );
      s.id = dataLabel.htmlFor = 'report-edit-dataset';
      data.append(dataLabel, s);
    } else
      data.append(dataLabel, node('p', d.dataset.dataset.id + ' · 版本 ' + d.dataset.dataset.version, 'report-fact'));
    grid.append(place, data);
    p.append(grid);
    return p;
  }

  // ---- the conditions ---------------------------------------------------------------------------------------------------------------
  function conditionPart() {
    const d = draft,
      p = panel('条件', '每个条件要么由读者填写，要么由报表固定。'),
      list = node('ol', undefined, 'report-conditions');
    list.id = 'report-conditions';
    rows = [];
    d.conditions.forEach((c, i) => {
      const row = conditionRow(c, i);
      rows.push(row);
      list.append(row.el);
    });
    p.append(list);
    const free = [];
    for (const f of d.spec.filters) {
      const used = d.conditions.filter(c => c.kind === 'filter' && c.field === f.field).map(c => c.operator),
        left = f.operators.filter(o => !used.includes(o));
      // A field the dataset requires is asked exactly once.
      if (left.length && !(f.required && used.length)) free.push([f, left[0]]);
    }
    if (free.length && d.conditions.length < MAX_PARAMETERS) {
      const line = node('div', undefined, 'report-add'),
        label = node('span', '添加条件', 'help');
      line.id = 'report-add-condition';
      line.append(label);
      for (const [f, operator] of free) {
        const b = button(
          f.label,
          () => {
            const c = condition('filter', f.field, operator, valueless(operator) ? 'author' : 'reader', null);
            if (f.required) c.required = true;
            d.conditions.push(c);
            touched();
            render('report-condition-' + (d.conditions.length - 1) + '-by');
          },
          'btn small',
          'plus'
        );
        b.setAttribute('aria-label', '添加条件：' + f.label);
        b.dataset.field = f.field;
        line.append(b);
      }
      p.append(line);
    }
    p.append(
      node(
        'p',
        '固定的条件不是权限：能查询这个数据集的人，可以在工作台看到其余的数据。要限制谁能看什么，由来源产品的授权决定。',
        'help report-part-note'
      )
    );
    return p;
  }
  function conditionRow(c, i) {
    const d = draft,
      el = node('li', undefined, 'report-condition'),
      at = 'report-condition-' + i,
      column = c.kind === 'filter' ? columnOf(c.field) : null,
      entry = c.kind === 'filter' ? filterOf(c.field) : null,
      fits = c.kind !== 'filter' || (!!entry && !!column && entry.operators.includes(c.operator)),
      what = c.kind === 'companies' ? '公司' : c.kind === 'as_of' ? '数据时点' : column ? column.label : c.field;
    el.dataset.condition = keyOf(c);
    const head = node('div', undefined, 'report-condition-head'),
      name = node('b', what);
    if (c.kind === 'filter') name.title = c.field;
    head.append(name);
    if (c.kind === 'filter' && fits) {
      const others = d.conditions
        .filter(x => x !== c && x.kind === 'filter' && x.field === c.field)
        .map(x => x.operator);
      const usable = entry.operators.filter(o => !others.includes(o));
      if (usable.length > 1)
        head.append(
          Object.assign(
            select(
              what + ' 的关系',
              usable.map(o => [o, ports.operators()[o]]),
              c.operator,
              v => {
                const same = c.label === labelOf(c);
                c.operator = v;
                c.value = null;
                if (valueless(v)) c.by = 'author';
                if (same) c.label = labelOf(c);
                touched();
                render(at + '-operator');
              }
            ),
            {id: at + '-operator'}
          )
        );
      else head.append(node('span', ports.operators()[c.operator], 'pill neutral'));
    }
    const by = select(
      what + '：由谁决定',
      [
        ['reader', '读者填写'],
        ['author', '报表固定'],
      ],
      c.by,
      v => {
        c.by = v;
        touched();
        render(at + '-by');
      }
    );
    by.id = at + '-by';
    by.disabled = c.kind === 'filter' && valueless(c.operator);
    head.append(by);
    const tools = node('span', undefined, 'report-condition-tools');
    const move = step => {
      const [x] = d.conditions.splice(i, 1);
      d.conditions.splice(i + step, 0, x);
      touched();
      render('report-condition-' + (i + step) + (step < 0 ? '-up' : '-down'));
    };
    if (d.conditions.length > 1) {
      const up = quiet('up', '上移：' + what, () => move(-1)),
        down = quiet('down', '下移：' + what, () => move(1));
      up.id = at + '-up';
      down.id = at + '-down';
      up.disabled = i === 0;
      down.disabled = i === d.conditions.length - 1;
      tools.append(up, down);
    }
    if (c.kind === 'filter' && !(entry && entry.required))
      tools.append(
        quiet('close', '移除条件：' + what, () => {
          d.conditions.splice(i, 1);
          touched();
          render('report-editor-title');
        })
      );
    head.append(tools);
    el.append(head);
    if (!fits) {
      el.append(node('p', '这个版本的数据集没有公布这个条件，请移除它。', 'report-wrong'));
      return {condition: c, el, control: null, fits};
    }
    const body = node('div', undefined, 'report-condition-body');
    if (c.by === 'reader') {
      body.append(
        textField(at + '-label', '读者看到的名字', c.label, 64, v => (c.label = v)),
        textField(at + '-help', '说明（可不填）', c.help, 200, v => (c.help = v))
      );
      if (c.kind === 'filter' && !entry.required) {
        const box = node('label', undefined, 'report-check'),
          tick = node('input');
        tick.type = 'checkbox';
        tick.id = at + '-required';
        tick.checked = c.required;
        tick.addEventListener('change', () => {
          c.required = tick.checked;
          touched();
        });
        box.append(tick, document.createTextNode('必填'));
        body.append(box);
      }
    }
    let control = null;
    if (!(c.kind === 'filter' && valueless(c.operator))) {
      const field = node('div', undefined, 'field'),
        label = node('label', c.by === 'reader' ? '默认值（可不填）' : '固定为');
      field.append(label);
      control = ports.valueControl(
        {
          target: {kind: c.kind, field: c.field, operator: c.operator},
          entry,
          id: at + '-value',
          name: what,
          label,
          required: false,
          given: c.value,
          now: null,
          zone: d.dataset.timezone,
          integration: d.binding.integration_id,
          directory: d.directory,
          author: true,
        },
        () => {
          c.value = control.value();
          touched();
        }
      );
      field.append(control.el);
      body.append(field);
    }
    el.append(body);
    return {condition: c, el, control, fits};
  }

  // ---- the order, the table, the files, the documents ------------------------------------------------------------------------------------
  function sortPart() {
    const d = draft,
      p = panel('行的次序', d.spec.sorts.length ? '最多三个键，按次序起作用。' : '这个数据集没有公布可以排序的字段。'),
      body = node('div', undefined, 'report-part-body');
    d.sort.forEach((s, i) => {
      const spec = d.spec.sorts.find(o => o.field === s.field),
        line = node('div', undefined, 'report-line');
      line.append(
        node('span', String(i + 1), 'pill neutral'),
        node('b', spec.label),
        select(
          spec.label + ' 的方向',
          spec.directions.map(v => [v, v === 'asc' ? '升序' : '降序']),
          s.direction,
          v => {
            s.direction = v;
            touched();
          }
        ),
        quiet('close', '移除排序：' + spec.label, () => {
          d.sort.splice(i, 1);
          touched();
          render('report-editor-title');
        })
      );
      body.append(line);
    });
    const free = d.spec.sorts.filter(o => !d.sort.some(s => s.field === o.field));
    if (free.length && d.sort.length < MAX_SORT) {
      const line = node('div', undefined, 'report-add');
      line.id = 'report-add-sort';
      line.append(node('span', '添加排序', 'help'));
      for (const o of free) {
        const b = button(
          o.label,
          () => {
            d.sort.push({field: o.field, direction: o.directions[0]});
            touched();
            render('report-editor-title');
          },
          'btn small',
          'plus'
        );
        b.setAttribute('aria-label', '添加排序：' + o.label);
        line.append(b);
      }
      body.append(line);
    }
    if (body.children.length) p.append(body);
    return p;
  }
  const room = d => d.summaries.length + (d.table ? 1 : 0) + d.documents.length < MAX_SHOWN;
  // The summaries (S30-B), in the order they stand on the page and in the files, before the table.
  function summaryPart() {
    const d = draft,
      p = panel(
        '汇总',
        '按客户、按月等分组加总，显示在明细表上面。每个和都与来源的合计核对。读者可以换一种看法，不影响报表。'
      ),
      body = node('div', undefined, 'report-part-body');
    d.summaries.forEach((v, i) => {
      const at = 'report-summary-' + i,
        part = node('section', undefined, 'report-summary-edit'),
        head = node('div', undefined, 'report-line'),
        name = textField(at + '-label', '汇总的名称', v.label, 64, text => {
          v.label = text;
          v.named = true;
        });
      head.append(name);
      if (d.summaries.length > 1) {
        const move = step => {
          d.summaries.splice(i + step, 0, ...d.summaries.splice(i, 1));
          touched();
          render('report-summary-' + (i + step) + (step < 0 ? '-up' : '-down'));
        };
        const up = quiet('up', '上移：' + v.label, () => move(-1)),
          down = quiet('down', '下移：' + v.label, () => move(1));
        up.id = at + '-up';
        down.id = at + '-down';
        up.disabled = i === 0;
        down.disabled = i === d.summaries.length - 1;
        head.append(up, down);
      }
      head.append(
        quiet('close', '移除汇总：' + v.label, () => {
          d.summaries.splice(i, 1);
          touched();
          render(d.summaries.length ? 'report-summary-0-label' : 'report-summary-add');
        })
      );
      part.setAttribute('aria-label', '汇总 ' + (i + 1));
      part.append(
        head,
        summing.form({
          id: at + '-form',
          dataset: d.dataset,
          summary: v.summary,
          names: true,
          changed: next => {
            v.summary = next;
            // A name that nobody wrote follows what the summary is of.
            if (!v.named) name.querySelector('input').value = v.label = summing.named(next, d.dataset);
            touched();
          },
        })
      );
      body.append(part);
    });
    const first = summing.fresh(d.dataset);
    if (!first) body.append(node('p', '这个数据集没有可以分组的维度。', 'help'));
    else if (room(d))
      body.append(
        button(
          '添加汇总',
          () => {
            d.summaries.push({label: summing.named(first, d.dataset), summary: first, named: false});
            touched();
            render('report-summary-' + (d.summaries.length - 1) + '-label');
          },
          'btn small',
          'plus',
          'report-summary-add'
        )
      );
    p.append(body);
    return p;
  }
  function tablePart() {
    const d = draft,
      p = panel('表格与文件', '屏幕上看到的与下载的文件是同样的数据。'),
      body = node('div', undefined, 'report-part-body');
    if (d.table) {
      const t = d.table,
        list = node('ol', undefined, 'report-columns');
      list.id = 'report-columns';
      for (const c of t.columns) {
        const column = columnOf(c.id),
          item = node('li', c.label || (column ? column.label : c.id));
        item.title = c.id;
        list.append(item);
      }
      body.append(list);
      const more = [];
      if (t.title) more.push('标题“' + t.title + '”');
      if (t.subtotals) more.push('按 ' + ((columnOf(t.subtotals.by) || {}).label || t.subtotals.by) + ' 小计');
      if (t.marks) more.push(t.marks.length + ' 条标记规则');
      if (t.footnote) more.push('有脚注');
      if (more.length) body.append(node('p', more.join('；'), 'help'));
      // S29-B: the subtotals of more than a thousand rows are made as the rows come, one group after the other.
      if (t.subtotals && d.dataset && d.dataset.max_rows && (d.sort[0] || {}).field !== t.subtotals.by) {
        const by = (columnOf(t.subtotals.by) || {}).label || t.subtotals.by,
          hint = node(
            'p',
            '这个数据集的结果可能超过 1000 行。超过时，要把“' + by + '”设为第一个排序，下载的文件里才能有小计。',
            'help'
          );
        hint.id = 'report-subtotal-order';
        body.append(hint);
      }
      const line = node('div', undefined, 'report-line');
      line.append(
        button(
          '在工作台调整表格',
          () => {
            ports.design({
              key: d.key,
              name: d.name.trim() || '新报表',
              address: addressOf(d),
              binding: copy(d.binding),
              table: tableOf(t),
            });
          },
          'btn',
          'table',
          'report-design-table'
        ),
        node('span', '列、次序、名称、数字格式、小计与标记在工作台的布局设计器里改，看着真实数据改。', 'help')
      );
      if (d.summaries.length)
        line.append(
          button(
            '不要明细表',
            () => {
              d.table = null;
              touched();
              render('report-table-add');
            },
            'btn',
            undefined,
            'report-table-off'
          )
        );
      body.append(line);
    } else
      body.append(
        node(
          'p',
          d.summaries.length
            ? '这张报表没有明细表，页面和文件里只有汇总。'
            : '这张报表没有表格，只有单据，所以也没有文件可以下载。',
          'help'
        ),
        ...(room(d)
          ? [
              button(
                '加上表格',
                () => {
                  d.table = plainTable(d.dataset);
                  touched();
                  render('report-design-table');
                },
                'btn',
                'plus',
                'report-table-add'
              ),
            ]
          : [])
      );
    if (d.table || d.summaries.length) {
      const files = node('fieldset', undefined, 'report-files');
      files.append(node('legend', '读者可以下载'));
      for (const f of ports.makes()) {
        const kind = ports.formats[f];
        if (!kind) continue;
        const box = node('label', undefined, 'report-check'),
          tick = node('input');
        tick.type = 'checkbox';
        tick.value = f;
        tick.id = 'report-file-' + f;
        tick.checked = d.formats.includes(f);
        tick.addEventListener('change', () => {
          d.formats = d.formats.filter(x => x !== f);
          if (tick.checked) d.formats.push(f);
          touched();
        });
        box.append(tick, document.createTextNode(kind.label));
        files.append(box);
      }
      body.append(files);
    }
    p.append(body);
    return p;
  }
  // The published templates of the space on this dataset version, read when they are first asked for.
  function documentPart() {
    const d = draft,
      p = panel(
        '单据',
        '读者可以用这些模板预览某一行的单据，带预览标记。勾选“读者可以打印”后，还可以成批打印，不带编号。模板的版本固定在报表里。'
      ),
      body = node('div', undefined, 'report-part-body');
    d.documents.forEach((doc, i) => {
      const line = node('div', undefined, 'report-line report-document-line'),
        known = d.templates && d.templates.find(t => t.id === doc.id);
      line.append(
        textField('report-document-' + i, '读者看到的名字', doc.label, 64, v => (doc.label = v)),
        node('span', known ? known.name + ' · 版本 ' + doc.version : '版本 ' + doc.version, 'help')
      );
      if (known && known.published !== doc.version)
        line.append(
          button(
            '改用已发布的版本 ' + known.published,
            () => {
              doc.version = known.published;
              touched();
              render('report-document-' + i);
            },
            'btn small'
          )
        );
      const allow = node('label', undefined, 'report-check'),
        tick = node('input');
      tick.type = 'checkbox';
      tick.id = 'report-document-print-' + i;
      tick.checked = doc.print === true;
      tick.addEventListener('change', () => {
        doc.print = tick.checked;
        touched();
      });
      allow.append(tick, document.createTextNode('读者可以打印'));
      line.append(allow);
      line.append(
        quiet('close', '移除单据：' + (doc.label || i + 1), () => {
          d.documents.splice(i, 1);
          touched();
          render('report-editor-title');
        })
      );
      body.append(line);
    });
    if (room(d)) {
      if (!d.templates)
        body.append(button('添加单据', () => readTemplates(), 'btn small', 'plus', 'report-documents-read'));
      else {
        const free = d.templates.filter(t => !d.documents.some(x => x.id === t.id));
        if (!free.length)
          body.append(
            node(
              'p',
              d.space === 'team'
                ? '团队模板里没有更多用这个数据集版本、已经发布的模板。'
                : '我的模板里没有更多用这个数据集版本、已经发布的模板。',
              'help'
            )
          );
        else {
          const line = node('div', undefined, 'report-add');
          line.id = 'report-add-document';
          line.append(node('span', '添加单据', 'help'));
          for (const t of free)
            line.append(
              button(
                t.name,
                () => {
                  d.documents.push({label: t.name.slice(0, 64), id: t.id, version: t.published, print: false});
                  touched();
                  render('report-document-' + (d.documents.length - 1));
                },
                'btn small',
                'plus'
              )
            );
          body.append(line);
        }
      }
    }
    p.append(body);
    if (d.documents.length && !d.templates && !d.asked) readTemplates();
    return p;
  }
  async function readTemplates() {
    const d = draft;
    d.asked = true;
    try {
      const all = await ports.call((d.space === 'team' ? '/team' : '') + '/document-templates');
      if (draft !== d) return;
      if (!Array.isArray(all)) throw Object.assign(new Error('INVALID_RESPONSE'), {code: 'INVALID_RESPONSE'});
      const same = b =>
        !!b &&
        b.integration_id === d.binding.integration_id &&
        !!b.dataset &&
        b.dataset.id === d.binding.dataset.id &&
        b.dataset.version === d.binding.dataset.version;
      d.templates = all
        .filter(t => t && typeof t.id === 'string' && t.published_version >= 1 && same(t.binding))
        .map(t => ({id: t.id, name: String(t.name || t.id.slice(0, 8)), published: t.published_version}));
      render();
    } catch (error) {
      if (!ports.stale(error) && draft === d) ports.notify('单据模板：' + ports.message(error), 'error');
    }
  }
  function actionPart() {
    const d = draft,
      box = node('div', undefined, 'panel report-part report-actions'),
      line = node('div', undefined, 'query-actions'),
      buttons = node('div');
    note = node('span', '', 'help');
    note.id = 'report-editor-note';
    note.setAttribute('role', 'status');
    saveButton = button('保存', () => save(), 'btn primary', 'save', 'report-save');
    saveButton.disabled = saving;
    if (d.id) buttons.append(sure('删除报表', '确认删除', remove, 'report-delete'));
    buttons.append(
      d.dirty
        ? sure('放弃修改', '确认放弃', leave, 'report-leave')
        : button('返回', leave, 'btn', undefined, 'report-leave'),
      saveButton
    );
    line.append(note, buttons);
    box.append(line);
    return box;
  }
  // A button that takes something away asks once more, in its own place.
  function sure(text, again, fn, id) {
    const b = button(
      text,
      () => {
        if (b.dataset.asked) return fn();
        b.dataset.asked = '1';
        b.lastChild.textContent = again;
        b.classList.add('danger');
      },
      'btn',
      undefined,
      id
    );
    b.addEventListener('blur', () => {
      delete b.dataset.asked;
      b.lastChild.textContent = text;
      b.classList.remove('danger');
    });
    return b;
  }
  function done() {
    drafts.delete(draft.key);
    if (draft.key === 'new') waiting = null;
    draft = null;
  }
  function leave() {
    const {space, id} = draft;
    done();
    ports.leave(space, id);
  }

  // ---- saving -------------------------------------------------------------------------------------------------------------------------
  // What the page can see is missing, with the control to go to; null when it sees nothing.
  function wrong() {
    const d = draft,
      at = id => document.getElementById(id);
    if (!d.name.trim()) return ['请写报表的名称。', at('report-edit-name')];
    if (bytes(d.name) > MAX_NAME) return ['名称太长：最多 40 个汉字或 120 个字母。', at('report-edit-name')];
    if (bytes(d.folder) > MAX_NAME) return ['文件夹太长：最多 40 个汉字或 120 个字母。', at('report-edit-folder')];
    for (const [i, row] of rows.entries()) {
      const c = row.condition,
        what = row.el.querySelector('.report-condition-head b').textContent;
      if (!row.fits) return ['“' + what + '”在这个版本的数据集里没有公布，请移除它。', row.el.querySelector('button')];
      if (c.by === 'reader' && !c.label.trim())
        return ['请写“' + what + '”给读者看的名字。', at('report-condition-' + i + '-label')];
      if (!row.control) continue;
      if (c.by === 'author' && row.control.empty())
        return ['“' + what + '”由报表固定，请给出它的值。', row.control.focus()];
      if (!row.control.empty() && row.control.why()) return [row.control.why(), row.control.focus()];
    }
    if (d.conditions.filter(c => c.by === 'author' && c.kind === 'filter').length > MAX_FIXED)
      return ['固定的条件最多 ' + MAX_FIXED + ' 个。', at('report-conditions')];
    if (!d.table && !d.summaries.length && !d.documents.length)
      return ['报表至少要有一张表格、一份汇总或一张单据。', at('report-table-add')];
    const nameless = d.summaries.findIndex(v => !v.label.trim());
    if (nameless >= 0) return ['请写汇总的名称。', at('report-summary-' + nameless + '-label')];
    const unnamed = d.documents.findIndex(x => !x.label.trim());
    if (unnamed >= 0) return ['请写单据给读者看的名字。', at('report-document-' + unnamed)];
    return null;
  }
  // The server's refusal in the page's words, with the row it is of.
  function said(error) {
    const detail = error && error.detail;
    if (detail && window.reportingReportRefusal.valid(detail)) {
      const entry = detail.entry || '',
        asked = draft ? draft.conditions.filter(c => c.by === 'reader') : [],
        fixed = draft ? draft.conditions.filter(c => c.by === 'author' && c.kind === 'filter') : [];
      const m = /^(parameters|fixed\.filters)\.(.+)$/.exec(entry),
        c = m ? (m[1] === 'parameters' ? asked.find(x => x.id === m[2]) : fixed[Number(m[2])]) : null,
        name = c ? '“' + labelOf(c) + '”' : '';
      switch (detail.reason) {
        case 'DATASET_ABSENT':
          return '你的数据目录里没有这张报表要用的数据集。';
        case 'NOT_COVERED':
          return entry.startsWith('filters.')
            ? '数据集要求“' +
                ((columnOf(entry.slice(8)) || {}).label || entry.slice(8)) +
                '”必须有值：请加上它，设为必填或由报表固定。'
            : '公司与数据时点必须由读者填写或由报表固定。';
        case 'NOT_PUBLISHED':
          return (name || '一个条件或排序') + ' 不在数据集公布的范围里。';
        case 'VALUE':
          return (name || '一个条件') + ' 的值不被接受：请核对格式与可选范围。';
        case 'TWICE':
          return (name || '一个条件') + ' 出现了两次。';
        case 'TEMPLATE':
          return '一张单据的模板版本不在了，或不属于这个数据集版本：请重新选择。';
        case 'FORMAT':
          return '这台服务器不生成其中一种文件。';
        case 'NOT_PRINTED': {
          // The summaries and the table are the first of the presentations (build).
          const at = /^presentations\.(\d+)$/.exec(entry),
            doc = at && draft && draft.documents[Number(at[1]) - draft.summaries.length - (draft.table ? 1 : 0)];
          return (
            (doc && doc.label ? '单据“' + doc.label + '”' : '一张单据') +
            ' 不能让读者打印：它的模板显示出具编号，或是旧版（1.x）模板。请取消“读者可以打印”，或换一个模板。'
          );
        }
        case 'TABLE':
          return '表格与数据集不相符：请在工作台调整表格。';
        case 'NOT_A_DIMENSION':
        case 'NOT_A_DATE':
        case 'NOT_SUMMED': {
          const at = /^presentations\.(\d+)\./.exec(entry),
            of = at && draft && draft.summaries[Number(at[1])];
          return (of ? '汇总“' + of.label + '”' : '一份汇总') + ' 与这个版本的数据集不相符：请重新选择它的分组和数字。';
        }
        case 'SHAPE':
          if (entry === 'name') return '名称不被接受：只能是一行文字，最多 40 个汉字或 120 个字母。';
          if (entry === 'folder') return '文件夹不被接受：只能是一行文字，最多 40 个汉字或 120 个字母。';
          if (entry === 'description') return '说明不被接受：最多 400 个字。';
          return name
            ? name + ' 的名字或说明不被接受：名字最多 64 个字，说明最多 200 个字。'
            : '报表不被接受：请核对各项。';
      }
    }
    if (error && error.status === 404) return '没有这张报表，或它已经删除。';
    return ports.message(error);
  }
  async function save() {
    if (saving || !draft) return;
    const missing = wrong();
    if (missing) {
      says(missing[0], true);
      if (missing[1]) missing[1].focus();
      return;
    }
    const d = draft;
    saving = true;
    saveButton.disabled = true;
    says('正在保存…');
    try {
      const view = await ports.call(pathOf(d.space), {
        method: 'POST',
        body: {id: d.id, expected_version: d.version, config: build()},
      });
      drafts.delete(d.key);
      if (d.key === 'new') waiting = null;
      if (draft !== d) return;
      draft = null;
      ports.saved(d.space, view.id, view.version);
    } catch (error) {
      if (ports.stale(error) || draft !== d) return;
      // Somebody else saved a version: what is on the page is kept, and going on from theirs is the person's decision.
      if (error.status === 409 && d.id) {
        const latest = await ports.call(pathOf(d.space) + '/' + d.id).catch(() => null);
        if (draft !== d) return;
        d.problem =
          '别处已经保存了更新的版本，你的修改还没有保存，仍在这一页。再按“保存”会把它存为更新的一版，不带别处的改动；要在别处的版本上改，请放弃修改后重新编辑。';
        if (ports.valid(latest, d.id)) d.version = latest.version;
        saving = false;
        render('report-save');
      } else says(said(error), true);
    } finally {
      saving = false;
      if (draft === d && saveButton) saveButton.disabled = false;
    }
  }
  async function remove() {
    const d = draft;
    try {
      await ports.call(pathOf(d.space) + '/' + d.id, {method: 'DELETE'});
      drafts.delete(d.key);
      if (draft !== d) return;
      draft = null;
      ports.deleted();
    } catch (error) {
      if (ports.stale(error) || draft !== d) return;
      says(error.status === 409 ? '这张报表已经发布：先撤回发布，才能删除。' : said(error), true);
    }
  }
  return {
    compose,
    open,
    // The table as the workbench left it.
    table(key, layout) {
      const d = drafts.get(key);
      if (!d) return false;
      const label = d.table && d.table.label;
      d.table = Object.assign(tableOf(layout), label ? {label} : {});
      d.dirty = true;
      return true;
    },
    // The new report on the page again; false when there is none.
    resume() {
      opening++;
      draft = drafts.get('new') || null;
      if (draft) render();
      return !!draft;
    },
    unsaved: () =>
      Array.from(drafts.values())
        .filter(d => d.dirty)
        .map(d => ({key: d.key, name: d.name.trim(), address: addressOf(d)})),
    address: () => (draft ? addressOf(draft) : 'reports'),
    clear() {
      opening++;
      drafts.clear();
      waiting = draft = null;
      saving = false;
      rows = [];
      note = state = saveButton = null;
      root.replaceChildren();
    },
  };
};
