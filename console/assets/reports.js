'use strict';
// The reports (S28-C, docs/ADR_0031_THE_REPORT.md, docs/S28C_SCOPE.md): the first page after sign-in lists the reports a person may run,
// and the page of one report asks its parameters, runs it and shows the answer: the table, the documents, the files. Nobody who reads
// reports has to choose a dataset or open a design tool for it. The page decides nothing about access: the listing is the server's, a run
// is the person's own snapshot, which the source authorizes, and the rows shown are the rows the files hold, in the same presentation
// (present.js is the server's presentation step). A report is reached by its address, #reports/team/<id> or #reports/my/<id>. Nothing is
// stored in the browser.
//
// Ports (app.js): call(path, options) → the server's answer; it throws the failure as it is, and stale(error) says that the session is no
// longer the one that asked; message(error) → its words; notify(text, type); catalog(integration) → the product's verified datasets;
// directory(integration) → its verified company directory or null; field(…), check(…), sentence(…) → filters.js; remember(job) → checks a
// job's view and keeps it in the task list; jobs() → what the list holds; rows(page) → checks a page of rows; table(element, built) and
// totals(element, result, timezone, narrowed, formatOf) → app.js's rendering; download(id, format, name) → a file, its digest checked;
// preview(body, template, space) → the PDF preview of a document template; formats → the export formats by name; makes() → the ones this
// deployment makes; can(role) → the session holds the role; embedded → null, or in the embed page the integration the frame is of;
// refused(error) tells the product page of a failure; schedules() → the deployment runs schedules; schedule(report, from) → the dialog for one; operators() → the operators in words; design(request) → the workbench with a
// report's table in its layout designer; open(page, detail). The host gives dialogs({versions, publish}) once its shell has them.
//
// S28-D (docs/S28D_SCOPE.md): whoever works on reports (a designer or a publisher; everybody on their own) sees drafts too, and on the
// page of a report its versions, 编辑 (report-editor.js), 发布 and 历史 (versions.js, the flow of the three designers). #reports/new and
// #reports/<space>/<id>/edit are the editor.
window.reportingReportRefusal = (() => {
  const reasons = [
    'SHAPE',
    'NOT_PUBLISHED',
    'NOT_COVERED',
    'TWICE',
    'VALUE',
    'REQUIRED',
    'UNKNOWN',
    'TEMPLATE',
    'FORMAT',
    'TABLE',
    'DATASET_ABSENT',
    'SUPERSEDED',
    'NOT_PRINTED',
    // Of a summary (S30, summaries.js), which says the bound too that was passed.
    'NOT_A_DIMENSION',
    'NOT_A_DATE',
    'NOT_SUMMED',
    'TOO_MANY_GROUPS',
    'TOO_MANY_ACROSS',
    'TOO_MANY_LINES',
  ];
  return {
    valid: v =>
      !!v &&
      typeof v === 'object' &&
      !Array.isArray(v) &&
      Object.keys(v).every(k => ['reason', 'entry', 'limit'].includes(k)) &&
      (v.limit === undefined || (Number.isSafeInteger(v.limit) && v.limit > 0)) &&
      reasons.includes(v.reason) &&
      (v.entry === undefined || (typeof v.entry === 'string' && v.entry.length <= 200)),
  };
})();
window.createReportingReports = function (ports) {
  const root = document.getElementById('page-reports');
  if (!root) return null;
  const present = window.reportingPresent,
    summing = window.reportingSummaries;
  // S28-E: the embed page shows one report, which the product page chose: no list, no way back to one, nobody's drafts.
  const framed = !!ports.embedded;
  const node = (tag, text, className) => {
    const n = document.createElement(tag);
    if (text !== undefined) n.textContent = text;
    if (className) n.className = className;
    return n;
  };
  // A name or a text a person gave is not the console's to translate (lang.js).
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
  const isID = id => typeof id === 'string' && /^[a-f0-9]{32}$/.test(id);
  const words = (v, max) => typeof v === 'string' && v.length <= max;
  const whole = (v, least) => Number.isSafeInteger(v) && v >= least;
  const pathOf = space => (space === 'team' ? '/team' : '') + '/reports';
  const hashOf = (space, id) => '#reports/' + (space === 'team' ? 'team' : 'my') + '/' + id;
  // The rows of a result that is read whole, and of one page of rows. A larger one (S29, ADR 0033), of a dataset that declares it, is shown a
  // page at a time, up to what a dataset may declare.
  const MAX_ROWS = 1000,
    LARGE_ROWS = 1000000,
    PAGE = 100;
  const refused = () => Object.assign(new Error('INVALID_RESPONSE'), {status: 0, code: 'INVALID_RESPONSE'});

  // ---- the page of the list ---------------------------------------------------------------------------------------------------------
  const listing = node('div');
  listing.id = 'reports-list-view';
  const heading = node('div', undefined, 'page-heading'),
    headingText = node('div');
  headingText.append(node('h1', '报表'), node('p', '打开一张报表，填好条件，运行后查看或下载结果。'));
  const refresh = button('刷新', () => load(), 'btn ghost', 'refresh', 'reports-refresh');
  // A new report begins with the data it is of; the editor does the rest.
  const fresh = button('新建报表', () => begin(true), 'btn primary needs-designer', 'plus', 'reports-new'),
    headingTools = node('div', undefined, 'page-actions');
  headingTools.append(refresh, fresh);
  heading.append(headingText, headingTools);
  const starting = node('form', undefined, 'panel boards-form');
  starting.id = 'reports-new-form';
  starting.hidden = true;
  starting.noValidate = true;
  starting.setAttribute('aria-label', '新建报表');
  const startSet = node('select'),
    startLabel = node('label', '这张报表用哪个数据集'),
    startField = node('div', undefined, 'field'),
    startFoot = node('div', undefined, 'boards-foot'),
    startGo = button('下一步', () => {}, 'btn primary', undefined, 'reports-new-go');
  startSet.id = startLabel.htmlFor = 'reports-new-dataset';
  startGo.type = 'submit';
  startField.append(startLabel, startSet);
  startFoot.append(
    node('span', undefined, 'flex'),
    button('取消', () => begin(false)),
    startGo
  );
  starting.append(startField, startFoot);
  let sets = [];
  async function begin(on) {
    starting.hidden = !on;
    if (!on) return fresh.focus();
    startGo.disabled = true;
    startSet.replaceChildren(node('option', '正在读取…'));
    try {
      sets = await ports.datasets();
    } catch (error) {
      if (ports.stale(error)) return;
      sets = [];
    }
    startSet.replaceChildren(
      ...(sets.length
        ? sets.map((d, i) => {
            const o = node('option', d.title);
            o.value = String(i);
            return o;
          })
        : [node('option', '没有可用的数据集')])
    );
    startGo.disabled = !sets.length;
    startSet.focus();
  }
  starting.addEventListener('submit', async event => {
    event.preventDefault();
    const d = sets[Number(startSet.value)];
    if (!d || startGo.disabled) return;
    startGo.disabled = true;
    try {
      if (await ports.begin({integration_id: d.integration_id, dataset: d.dataset})) starting.hidden = true;
    } finally {
      startGo.disabled = false;
    }
  });
  const search = node('input');
  search.id = 'reports-search';
  search.type = 'search';
  search.autocomplete = 'off';
  search.placeholder = '按名称、说明或文件夹查找';
  search.setAttribute('aria-label', '查找报表');
  const searchLine = node('div', undefined, 'report-search');
  searchLine.append(search);
  const silent = node('p', '', 'report-silent');
  silent.id = 'reports-unavailable';
  silent.setAttribute('role', 'status');
  silent.hidden = true;
  const shelves = node('div', undefined, 'report-shelves');
  shelves.id = 'reports-shelves';
  shelves.setAttribute('aria-live', 'polite');
  // What the editor holds that is not saved (S28-D), so that a page left in the middle is found again.
  const unsaved = node('div', undefined, 'report-silent report-line');
  unsaved.id = 'reports-unsaved';
  unsaved.hidden = true;
  listing.append(heading, starting, searchLine, silent, unsaved, shelves);

  // ---- the page of one report -------------------------------------------------------------------------------------------------------
  const single = node('div');
  single.id = 'reports-one-view';
  single.hidden = true;
  const editing = node('div');
  editing.id = 'reports-edit-view';
  editing.hidden = true;
  root.replaceChildren(listing, single, editing);
  const works = () => ports.can('designer') || ports.can('publisher');

  let reads = 0, // the latest read of the list
    opened = 0, // the latest report opened
    all = null, // {team: [...], my: [...], unavailable: [...]} or null before the first answer
    shown = null; // the report on show: {space, id, view, dataset, ...}

  function validItem(v) {
    return (
      !!v &&
      isID(v.id) &&
      whole(v.version, 1) &&
      whole(v.latest_version, 1) &&
      whole(v.published_version, 0) &&
      words(v.name, 200) &&
      !!v.name &&
      words(v.description, 1000) &&
      words(v.folder, 200) &&
      !!v.binding &&
      words(v.binding.integration_id, 128) &&
      !!v.binding.dataset &&
      words(v.binding.dataset.id, 128) &&
      words(v.binding.dataset.version, 128) &&
      typeof v.available === 'boolean'
    );
  }
  function validListing(v) {
    return (
      !!v &&
      Array.isArray(v.reports) &&
      v.reports.length <= 1000 &&
      v.reports.every(validItem) &&
      Array.isArray(v.unavailable) &&
      v.unavailable.every(p => words(p, 128))
    );
  }
  async function load() {
    const read = ++reads;
    refresh.disabled = true;
    if (!all) shelves.replaceChildren(node('p', '正在读取报表…', 'help'));
    const ask = async (key, path) => {
      const v = await ports.call(path);
      if (!validListing(v)) throw refused();
      return [key, v];
    };
    try {
      const answers = Object.fromEntries(
        await Promise.all([
          ask('team', '/team/reports?view=' + (works() ? 'all' : 'published')),
          ask('my', '/reports?view=all'),
        ])
      );
      if (read !== reads) return;
      all = {
        team: answers.team.reports,
        my: answers.my.reports,
        unavailable: [...new Set([...answers.team.unavailable, ...answers.my.unavailable])],
      };
      renderList();
    } catch (error) {
      if (ports.stale(error) || read !== reads) return;
      all = null;
      const note = node('div', undefined, 'empty');
      note.append(
        node('b', '报表列表没有读到'),
        node('p', ports.message(error)),
        button('重试', () => load())
      );
      shelves.replaceChildren(note);
    } finally {
      if (read === reads) refresh.disabled = false;
    }
  }
  function card(space, v) {
    const item = node('li', undefined, 'report-item'),
      link = node('a', undefined, 'report-link');
    link.href = hashOf(space, v.id);
    link.append(verbatim(node('b', v.name)));
    if (v.description) link.append(verbatim(node('span', v.description, 'report-about')));
    const marks = node('span', undefined, 'report-marks');
    if (!v.published_version) marks.append(node('span', '未发布', 'pill neutral'));
    else if (v.latest_version > v.published_version)
      marks.append(node('span', '有未发布的版本 ' + v.latest_version, 'pill neutral'));
    if (!v.available) marks.append(node('span', '数据集已更换版本', 'pill amber'));
    link.append(marks);
    link.title = v.binding.integration_id + ' · ' + v.binding.dataset.id + '@' + v.binding.dataset.version;
    item.append(link);
    return item;
  }
  function renderList() {
    if (!all) return;
    const needle = search.value.trim().toLowerCase();
    const hit = v => !needle || [v.name, v.description, v.folder].some(t => t.toLowerCase().includes(needle));
    silent.hidden = !all.unavailable.length;
    silent.textContent = all.unavailable.length
      ? '产品 ' + all.unavailable.join('、') + ' 现在没有应答，它们的报表暂时不在列表里。请稍后刷新。'
      : '';
    shelves.replaceChildren();
    const total = all.team.length + all.my.length;
    let count = 0;
    for (const [space, title] of [
      ['team', '团队报表'],
      ['my', '我的报表'],
    ]) {
      const found = all[space].filter(hit);
      if (!found.length) continue;
      count += found.length;
      const section = node('section', undefined, 'report-shelf'),
        head = node('h2', title);
      head.id = 'reports-' + space + '-title';
      section.setAttribute('aria-labelledby', head.id);
      section.append(head);
      // The server's order: by folder (those without one last), then by name.
      let folder = null,
        list = null;
      for (const v of found) {
        if (!list || v.folder !== folder) {
          folder = v.folder;
          if (folder) section.append(node('h3', folder, 'report-folder'));
          else if (list) section.append(node('h3', '未归入文件夹', 'report-folder'));
          list = node('ul', undefined, 'report-list');
          section.append(list);
        }
        list.append(card(space, v));
      }
      shelves.append(section);
    }
    if (count) return;
    const empty = node('div', undefined, 'empty');
    const picture = node('span', undefined, 'empty-icon');
    picture.append(icon(total ? 'search' : 'table'));
    empty.append(picture);
    if (total) empty.append(node('b', '没有符合的报表'), node('p', '换一个词，或清空查找框。'));
    else
      empty.append(
        node('b', '还没有您能运行的报表'),
        node(
          'p',
          ports.can('designer')
            ? '按“新建报表”选一个数据集，做出第一张。'
            : '同事发布到团队的报表会出现在这里。现在可以在自助查询里直接查询已发布的数据集。'
        ),
        button('打开自助查询', () => ports.open('workspace'), 'btn', 'table', 'reports-to-workspace')
      );
    shelves.append(empty);
  }
  search.addEventListener('input', renderList);

  // ---- opening one ------------------------------------------------------------------------------------------------------------------
  const validArgument = a =>
    !!a && words(a.id, 32) && Array.isArray(a.values) && a.values.every(v => typeof v === 'string');
  // The answer is the server's, which holds a report to its rules; what the page reads of it is checked here.
  function validView(v, id) {
    const c = v && v.config;
    return (
      !!c &&
      v.id === id &&
      whole(v.version, 1) &&
      typeof v.available === 'boolean' &&
      c.schema_version === '1.0' &&
      words(c.name, 200) &&
      !!c.binding &&
      words(c.binding.integration_id, 128) &&
      !!c.binding.dataset &&
      (c.parameters === undefined ||
        (Array.isArray(c.parameters) &&
          c.parameters.length <= 32 &&
          c.parameters.every(
            p =>
              !!p &&
              words(p.id, 32) &&
              words(p.label, 200) &&
              !!p.target &&
              ['companies', 'as_of', 'filter'].includes(p.target.kind)
          ))) &&
      !!c.fixed &&
      Array.isArray(c.presentations) &&
      c.presentations.length > 0 &&
      c.presentations.every(
        p =>
          !!p &&
          (p.kind === 'table'
            ? !!p.table && Array.isArray(p.table.columns) && p.table.columns.length > 0
            : p.kind === 'summary'
              ? words(p.label, 200) && !!p.label && summing.valid(p.summary)
              : p.kind === 'document' && !!p.template && isID(p.template.id) && whole(p.template.version, 1))
      ) &&
      (c.export_formats === undefined || Array.isArray(c.export_formats)) &&
      (v.defaults === undefined || (Array.isArray(v.defaults) && v.defaults.every(validArgument)))
    );
  }
  // A reader reads what is published. Whoever works on the report reads its latest version and its release state too, and is shown the
  // published version in the shared space and the latest of their own, or the version asked for.
  async function read(space, id, version) {
    const path = pathOf(space) + '/' + id;
    if (space === 'team' && !works()) {
      const view = await ports.call(path + '/published');
      return {view, latest: view.version, release: null, draft: false};
    }
    const [latest, release] = await Promise.all([ports.call(path), ports.call(path + '/release')]);
    if (!latest || !whole(latest.version, 1) || !validRelease(release)) throw refused();
    const wanted = version || (space === 'team' && release.published_version) || latest.version;
    return {
      view: wanted === latest.version ? latest : await ports.call(path + '?version=' + wanted),
      latest: latest.version,
      release,
      draft: wanted !== release.published_version,
    };
  }
  const validRelease = v => !!v && whole(v.revision, 0) && whole(v.published_version, 0);
  const datasetOf = (datasets, ref) =>
    datasets.find(d => d.dataset.id === ref.id && d.dataset.version === ref.version) || null;
  function back() {
    if (framed) return [];
    const a = node('a', undefined, 'report-back');
    a.href = '#reports';
    a.append(icon('left'), document.createTextNode('全部报表'));
    return [a];
  }
  // again: read it anew though it is on show; version: which one, for whoever works on it.
  async function open(space, id, again, version) {
    const mine = ++opened;
    listing.hidden = editing.hidden = true;
    single.hidden = false;
    if (shown && shown.space === space && shown.id === id && !again) return;
    halt();
    shown = null;
    single.replaceChildren(...back(), node('p', '正在打开报表…', 'help'));
    let view = null;
    try {
      const got = await read(space, id, version);
      view = got.view;
      if (!validView(view, id)) throw refused();
      const integration = view.config.binding.integration_id;
      // The frame is one product's: a report of another is as unknown there as one that does not exist.
      if (framed && integration !== ports.embedded())
        throw Object.assign(refused(), {status: 404, code: 'RESOURCE_UNAVAILABLE'});
      const [datasets, directory] = await Promise.all([ports.catalog(integration), ports.directory(integration)]);
      if (mine !== opened) return;
      const dataset = datasetOf(datasets, view.config.binding.dataset);
      if (!dataset) throw Object.assign(refused(), {status: 403, detail: {reason: 'DATASET_ABSENT'}});
      shown = Object.assign(got, {
        space,
        id,
        dataset,
        directory,
        spec: ports.check(dataset),
        result: null,
        job: null,
      });
      render();
    } catch (error) {
      if (ports.stale(error) || mine !== opened) return;
      ports.refused(error);
      const note = node('div', undefined, 'empty');
      // A designer whose catalogue has another version of the dataset can move the report to it.
      const movable = !!view && view.available === false && ports.can('designer');
      note.append(
        node('b', '这张报表打不开'),
        node('p', movable ? '数据集已更换版本：编辑这张报表，改用新的版本，再发布。' : refusal(error, null))
      );
      if (movable) note.append(button('编辑', () => ports.open(addressOf(space, id) + '/edit'), 'btn primary', 'edit'));
      note.append(button('重试', () => open(space, id, true, version)));
      single.replaceChildren(...back(), note);
    }
  }
  const addressOf = (space, id) => hashOf(space, id).slice(1);
  // The words of a refusal of a report or a run: what the server named, with the parameter by its label.
  function refusal(error, report) {
    const detail = error && error.detail;
    if (detail && window.reportingReportRefusal.valid(detail)) {
      const at = /^parameters\.(.+)$/.exec(detail.entry || ''),
        p = at && report && (report.view.config.parameters || []).find(p => p.id === at[1]),
        name = p ? '“' + p.label + '”' : '';
      switch (detail.reason) {
        case 'REQUIRED':
          return '还没有填 ' + (name || '必填的条件') + '。';
        case 'VALUE':
          return (name || '一个条件') + ' 的值不被接受：请核对格式与可选范围。';
        case 'DATASET_ABSENT':
          return '您的数据目录里没有这张报表要用的数据集版本。请联系报表的发布者或平台运营方。';
        case 'FORMAT':
          return '这张报表不提供这种文件格式。';
        case 'NOT_PRINTED':
          return '这张单据不能打印：请联系报表的发布者。';
        default:
          return '报表与现在的数据集不再相符，需要设计者更新后重新发布。';
      }
    }
    if (error && error.status === 404) return '没有这张报表，或它已经撤回。';
    return ports.message(error);
  }

  // ---- the parameters ---------------------------------------------------------------------------------------------------------------
  const DAYS = [
    ['today', '今天'],
    ['yesterday', '昨天'],
    ['month_start', '本月第一天'],
    ['last_month_end', '上月最后一天'],
  ];
  const PERIODS = [
    ['this_month', '本月'],
    ['last_month', '上月'],
    ['last_7_days', '最近 7 天（含今天）'],
    ['last_30_days', '最近 30 天（含今天）'],
    ['this_year', '今年'],
  ];
  // The relative dates a target takes (reports/resolve.go takes, reports.Check): a day for the as-of date and an operator with one value, a
  // period for 介于; on an instant only an operator that compares, since no instant equals a day.
  function relativesOf(target, column) {
    if (target.kind === 'as_of') return DAYS;
    if (!column || !['date', 'datetime'].includes(column.type)) return [];
    if (target.operator === 'between') return PERIODS;
    const single = column.type === 'date' ? ['eq', 'ne', 'lt', 'le', 'gt', 'ge'] : ['lt', 'le', 'gt', 'ge'];
    return single.includes(target.operator) ? DAYS : [];
  }
  // A literal date of the as-of parameter: the same shape as filters.js's controls.
  function dateField(label) {
    const input = node('input');
    input.type = 'date';
    input.setAttribute('aria-label', label);
    return {
      el: input,
      values: () => (input.value ? [input.value] : []),
      empty: () => !input.value,
      why: () => '',
      focus: () => input,
      set: values => (input.value = values[0] || ''),
      heard: fn => input.addEventListener('input', fn),
    };
  }
  // The control of one value of a target, whoever gives it: a reader for a parameter, or the author in the editor (report-editor.js) for what
  // is fixed and for a default. of: {target, entry (the declared filter of a filter target), id and name (of the control and of the value),
  // label (its element), required, given (a Value of the document: {values} or {relative}, or null), now (what a relative one is today, when
  // the server said), zone, integration, directory, next (what to focus after a company), names (what the companies are called, told)}.
  // {el, value() → the Value or null, empty(), why() → what is wrong with what was given, focus()}.
  function valueControl(of, changed) {
    const {target, entry, name, label, given} = of,
      literal = given && given.values ? given.values : null;
    if (target.kind === 'companies') {
      const el = node('div', undefined, 'report-param-value'),
        input = node('input');
      input.id = of.id;
      input.autocomplete = 'off';
      input.placeholder = '输入公司 ID，多个以逗号分隔';
      label.htmlFor = input.id;
      if (!label.id) label.id = input.id + '-label';
      el.append(input);
      const picker = window.createReportingCompanyPicker({changed, input, next: of.next});
      const group = el.querySelector('.company-picker');
      if (group) group.setAttribute('aria-labelledby', label.id);
      picker.show(of.integration, of.directory);
      // The author's page starts without a choice and keeps companies that this person's directory does not name until the choice changes.
      if (literal || of.author) picker.choose(literal || []);
      let kept = of.author ? literal : null;
      const listed = picker.ids(),
        unknown = kept ? kept.filter(id => !listed.includes(id)) : [];
      if (unknown.length)
        el.append(
          node('p', '不在您的公司名单里：' + unknown.join('、') + '。改动选择会去掉它们。', 'help report-unlisted')
        );
      const ids = () => kept || picker.ids();
      el.addEventListener('change', () => (kept = null), true);
      el.addEventListener('input', () => (kept = null), true);
      input.addEventListener('input', changed);
      if (of.names) of.names(ids => ids.map(id => picker.name(id) || id));
      return {
        el,
        value: () => (ids().length ? {values: ids()} : null),
        empty: () => !ids().length,
        why: () => {
          const all = ids();
          if (!kept && all.length > picker.limit) return '“' + name + '”最多 ' + picker.limit + ' 家公司。';
          if (new Set(all).size !== all.length) return '“' + name + '”里有重复的公司。';
          return '';
        },
        focus: () => (picker.picking() ? el.querySelector('input:not([hidden])') : input),
      };
    }
    // What the server said of a value is sent back as it was until somebody changes it: a control cannot show all that a source may take.
    let pristine = literal;
    const touched = () => {
      pristine = null;
      changed();
    };
    let inner;
    if (target.kind === 'as_of') {
      inner = dateField(name);
      inner.heard(touched);
    } else inner = ports.field(entry, target.operator, {label: name, required: of.required === true}, touched);
    const resolved = literal || of.now;
    if (resolved) inner.set(resolved);
    const line = node('div', undefined, 'report-param-value'),
      relatives = relativesOf(target, entry && entry.column);
    let select = null;
    if (relatives.length) {
      select = node('select');
      select.id = of.id;
      label.htmlFor = select.id;
      const own = node('option', target.operator === 'between' ? '指定起止' : '指定日期');
      own.value = '';
      select.append(own);
      for (const [value, text] of relatives) {
        const option = node('option', text);
        option.value = value;
        select.append(option);
      }
      const asked = given && relatives.some(([v]) => v === given.relative) ? given.relative : '';
      select.value = asked;
      const now = node('span', '', 'help report-param-now');
      const sync = () => {
        inner.el.hidden = !!select.value;
        now.hidden = !select.value;
        // What the relative value is now, as the server resolved it when the report was opened; another one is resolved when it runs.
        now.textContent = !select.value
          ? ''
          : select.value === asked && of.now
            ? '现在是 ' + shownValues(target, of.now, entry, null).join(' – ')
            : '运行时按 ' + of.zone + ' 的日历计算';
      };
      select.addEventListener('change', () => {
        sync();
        changed();
      });
      sync();
      line.append(select, inner.el, now);
    } else line.append(inner.el);
    const first = inner.el.matches('input,select,textarea')
      ? inner.el
      : inner.el.querySelector('input,select,textarea');
    if (!select && first && !['checkbox', 'radio'].includes(first.type)) {
      first.id = of.id;
      label.htmlFor = first.id;
    }
    const relative = () => (select ? select.value : '');
    return {
      el: line,
      value: () => (relative() ? {relative: relative()} : inner.empty() ? null : {values: pristine || inner.values()}),
      empty: () => !relative() && inner.empty(),
      why: () => (relative() ? '' : inner.why()),
      focus: () => (relative() ? select : inner.focus()),
    };
  }
  // One parameter: its label, what the author says of it, and its control. {el, argument(), why(), focus(), narrows, label}.
  function control(p, report, changed) {
    const el = node('div', undefined, 'report-param'),
      head = node('div', undefined, 'report-param-head'),
      wanted = p.required === true;
    el.dataset.parameter = p.id;
    const label = node('label', p.label);
    head.append(label);
    if (wanted) {
      const star = node('span', '*', 'required');
      star.setAttribute('role', 'img');
      star.setAttribute('aria-label', '必填');
      star.title = '必填';
      head.append(star);
    }
    el.append(head);
    const entry =
      p.target.kind === 'filter' && report.spec ? report.spec.filters.find(f => f.field === p.target.field) : null;
    if (p.target.kind === 'filter' && (!entry || !entry.operators.includes(p.target.operator))) throw refused();
    const now = (report.view.defaults || []).find(a => a.id === p.id);
    const inner = valueControl(
      {
        target: p.target,
        entry,
        id: 'report-param-' + p.id,
        name: p.label,
        label,
        required: wanted,
        given: p.default && p.default.relative ? p.default : now ? {values: now.values} : null,
        now: now ? now.values : null,
        zone: report.dataset.timezone,
        integration: report.view.config.binding.integration_id,
        directory: report.directory,
        next: runButton,
        names: told => (report.companyNames = told),
      },
      changed
    );
    el.append(inner.el);
    if (p.help) el.append(node('p', p.help, 'help'));
    return {
      el,
      label: p.label,
      narrows: p.target.kind !== 'as_of',
      empty: inner.empty,
      focus: inner.focus,
      why: () => {
        if (inner.empty()) return wanted ? '还没有填“' + p.label + '”。' : '';
        return inner.why();
      },
      argument: () => Object.assign({id: p.id}, inner.value()),
      // What a schedule will use, in words, and whether that is one date where the field could have followed the calendar.
      words: () => {
        const v = inner.value();
        if (!v || !v.values) return p.label + ' ' + (v ? valueWords(v) : '不限');
        const between = p.target.operator === 'between';
        return p.label + ' ' + shownValues(p.target, v.values, entry, report).join(between ? ' – ' : '、');
      },
      pinned: () => {
        const v = inner.value();
        return !!v && !!v.values && relativesOf(p.target, entry && entry.column).length > 0;
      },
    };
  }
  // Values as a person reads them: companies by name, an instant in the dataset's timezone.
  function shownValues(target, values, entry, report) {
    if (target.kind === 'companies') return report && report.companyNames ? report.companyNames(values) : values;
    if (target.kind === 'filter' && entry) return values.map(v => present.said(v, entry.column, entry.zone));
    return values;
  }
  // What the author fixed, in words: a reader must know what the figures leave out.
  function fixedWords(report) {
    const {fixed} = report.view.config,
      out = [];
    if (Array.isArray(fixed.company_ids)) {
      const named = report.directory && report.directory.supported ? report.directory.companies : [];
      out.push('公司 ' + fixed.company_ids.map(id => (named.find(c => c.id === id) || {name: id}).name).join('、'));
    }
    if (fixed.as_of) out.push('数据日期 ' + valueWords(fixed.as_of, null));
    for (const f of fixed.filters || []) {
      const column = report.dataset.columns.find(c => c.id === f.field),
        name = column ? column.label : f.field;
      if (f.value && f.value.relative) out.push(name + ' ' + valueWords(f.value, null));
      else {
        const values = f.value ? f.value.values : [];
        const value = f.operator === 'in' || f.operator === 'between' ? JSON.stringify(values) : values[0] || '';
        out.push(ports.sentence(name, {field: f.field, operator: f.operator, value}, column, report.dataset.timezone));
      }
    }
    return out;
  }
  function valueWords(v) {
    const known = [...DAYS, ...PERIODS].find(([word]) => word === v.relative);
    return known ? known[1] : (v.values || []).join('、');
  }

  // ---- the page's nodes that a run works on, made anew for every report ----------------------------------------------------------------
  let runButton = null,
    cancelButton = null,
    runNote = null,
    outcome = null,
    controls = [];
  function render() {
    const report = shown,
      c = report.view.config;
    single.replaceChildren(...back());
    const top = node('div', undefined, 'page-heading'),
      text = node('div'),
      title = verbatim(node('h1', c.name));
    title.id = 'report-name';
    title.tabIndex = -1;
    text.append(title);
    if (c.description) text.append(verbatim(node('p', c.description)));
    top.append(text);
    top.append(report.release ? manage(report) : node('span', '版本 ' + report.view.version, 'badge neutral'));

    const form = node('form', undefined, 'panel report-form');
    form.id = 'report-form';
    form.noValidate = true;
    form.setAttribute('aria-label', '运行条件');
    const grid = node('div', undefined, 'report-params');
    runButton = node('button', undefined, 'btn primary');
    runButton.type = 'button';
    runButton.addEventListener('click', () => run());
    runButton.id = 'report-run';
    runButton.append(icon('play'), document.createTextNode('运行'));
    controls = (c.parameters || []).map(p => control(p, report, () => says('')));
    for (const k of controls) grid.append(k.el);
    if (controls.length) form.append(grid);
    const fixed = fixedWords(report);
    if (fixed.length) {
      const line = node('p', '报表已定的条件：' + fixed.join('；'), 'help report-fixed');
      line.id = 'report-fixed';
      form.append(line);
    }
    const actions = node('div', undefined, 'query-actions'),
      buttons = node('div');
    runNote = node('span', '', 'help');
    runNote.id = 'report-note';
    runNote.setAttribute('role', 'status');
    cancelButton = button('取消', () => cancel(), 'btn', undefined, 'report-cancel');
    cancelButton.hidden = true;
    buttons.append(cancelButton);
    if (schedulable(report)) buttons.append(button('设为定时', () => schedule(), 'btn', 'clock', 'report-schedule'));
    buttons.append(runButton);
    actions.append(runNote, buttons);
    form.append(actions);
    // Not a submission: a product's page frames this one without allow-forms (docs/EMBEDDING.md), and a browser stops a submission there before
    // the page hears of it. Enter in a field runs the report, as a form's would.
    form.addEventListener('submit', e => e.preventDefault());
    form.addEventListener('keydown', e => {
      if (e.key !== 'Enter' || e.isComposing || e.defaultPrevented || !e.target.matches('input')) return;
      e.preventDefault();
      run();
    });
    outcome = node('div', undefined, 'report-outcome');
    outcome.id = 'report-outcome';
    single.append(top, form, outcome);
    before();
    // In a frame the focus is the product page's.
    if (!framed) title.focus({preventScroll: true});
  }
  // A schedule runs what is published of the shared space, and the latest of one's own: it is offered on that version only (S28-E).
  function schedulable(report) {
    if (!ports.schedules()) return false;
    return (
      !report.release ||
      report.view.version === (report.space === 'team' ? report.release.published_version : report.latest)
    );
  }
  function schedule() {
    if (running || !shown || !complete()) return;
    const c = shown.view.config,
      makes = ports.makes();
    ports.schedule(
      {
        id: shown.id,
        space: shown.space,
        name: c.name,
        parameters: controls.map(k => k.argument()),
        words: controls.map(k => k.words()),
        dates: controls.filter(k => k.pinned()).map(k => k.label),
        zone: shown.dataset.timezone,
        formats: c.presentations.some(p => p.kind === 'table')
          ? (c.export_formats || []).filter(f => makes.includes(f))
          : [],
      },
      document.getElementById('report-schedule')
    );
  }
  // What whoever works on the report has beside its name: which version is on show, the other one that matters, and what can be done.
  function manage(report) {
    const box = node('div', undefined, 'report-manage'),
      {view, latest, release} = report,
      published = release.published_version;
    const badge = node(
      'span',
      view.version === published
        ? '版本 ' + view.version + ' · 已发布'
        : published
          ? '版本 ' + view.version + ' · 未发布'
          : '版本 ' + view.version + ' · 草稿',
      'badge neutral'
    );
    badge.id = 'report-version';
    box.append(badge);
    const other = view.version !== latest ? latest : published && published !== view.version ? published : 0;
    if (other)
      box.append(
        button(
          other === published ? '看已发布的版本 ' + other : '看最新的版本 ' + other,
          () => open(report.space, report.id, true, other),
          'btn small',
          'eye',
          'report-other-version'
        )
      );
    if (ports.can('designer'))
      box.append(
        button(
          '编辑',
          () => ports.open(addressOf(report.space, report.id) + '/edit', {version: view.version}),
          'btn small',
          'edit',
          'report-edit'
        )
      );
    box.append(button('历史', () => versions.openVersions(), 'btn small', 'history', 'report-versions'));
    if (view.version !== published && ports.can('publisher')) {
      const go = button('发布', () => versions.openPublish(), 'btn small primary', 'publish', 'report-publish');
      box.append(go);
      if (report.space === 'team' && view.saved_by_me === true) {
        go.disabled = true;
        const why = node('p', '这一版由您保存，要另一位发布者来发布。', 'help report-approval');
        why.id = 'report-approval';
        box.append(why);
      }
    }
    return box;
  }
  // 历史 and 发布前确认: the flow of the three designers (versions.js), over the version on show. Opening a version shows it here; what
  // is published is a version that was saved, so nothing is ever unsaved on this page.
  let versions = null;
  function dialogs(given) {
    versions = window.createReportingVersions({
      prefix: 'rp',
      ids: {withdraw: 'rp-release-withdraw'},
      dialogs: given,
      texts: {thing: '报表', content: '内容', dirty: '', count: ['读者填写的条件', '个']},
      state: () => ({
        saved: shown && {id: shown.id, version: shown.view.version},
        latest: shown ? shown.latest : 0,
        dirty: false,
        release: shown && shown.release,
        name: shown ? shown.view.config.name : '',
        dataset: shown ? ports.titled(shown.dataset) : '—',
        count: shown ? (shown.view.config.parameters || []).length : 0,
      }),
      readVersions: then => reread(then),
      readRelease: then => reread(then),
      restore: v => open(shown.space, shown.id, true, v),
      publish: plan => release('publish', plan.version || shown.view.version),
    });
    document.getElementById('rp-release-withdraw').addEventListener('click', () => {
      given.versions.close();
      release('withdraw', 0);
    });
  }
  async function reread(then) {
    const report = shown,
      path = pathOf(report.space) + '/' + report.id;
    try {
      const [latest, state] = await Promise.all([ports.call(path), ports.call(path + '/release')]);
      if (shown !== report) return;
      if (!latest || !whole(latest.version, 1) || !validRelease(state)) throw refused();
      report.latest = latest.version;
      report.release = state;
      then();
    } catch (error) {
      if (!ports.stale(error) && shown === report) ports.notify('报表版本：' + refusal(error, report), 'error');
    }
  }
  async function release(action, version) {
    const report = shown;
    try {
      const state = await ports.call(pathOf(report.space) + '/' + report.id + '/release', {
        method: 'POST',
        body: {action, version, expected_revision: report.release.revision},
      });
      if (!validRelease(state)) throw refused();
      if (shown !== report) return;
      ports.notify(
        action === 'publish'
          ? report.space === 'team'
            ? '版本 ' + version + ' 已发布：能读这些数据的同事现在看得到它。'
            : '版本 ' + version + ' 已发布。'
          : '已撤回发布：读者不再看到这张报表。',
        'success'
      );
      open(report.space, report.id, true, action === 'publish' ? version : report.view.version);
    } catch (error) {
      if (ports.stale(error) || shown !== report) return;
      if (error.status === 409 && error.code === 'IDEMPOTENCY_CONFLICT' && action === 'publish') {
        // What is known of the release is out of date: the confirmation waits until it has been read again.
        report.release = null;
        return versions.conflict();
      }
      ports.notify(
        error.code === 'APPROVAL_REQUIRED'
          ? error.detail && error.detail.reason === 'TEMPLATE'
            ? '这一版所用的一张单据模板由您保存，要另一位发布者来发布这张报表。'
            : '这一版由您保存，要另一位发布者来发布。'
          : refusal(error, report),
        'error'
      );
    }
  }
  function says(text, bad) {
    if (!runNote) return;
    runNote.textContent = text;
    runNote.classList.toggle('report-wrong', !!bad);
  }
  // What was run before and can still be read (the person's own runs of this version, from the task list): opened without a new run.
  function before() {
    const earlier = ports
      .jobs()
      .filter(
        j =>
          j.kind === 'snapshot' &&
          j.state === 'succeeded' &&
          j.snapshot_id &&
          !j.expired &&
          j.report &&
          j.report.id === shown.id &&
          (j.report.space === 'team') === (shown.space === 'team') &&
          j.report.version === shown.view.version
      )
      .slice(0, 5);
    outcome.replaceChildren();
    if (!earlier.length) return;
    const box = node('section', undefined, 'panel report-earlier'),
      list = node('ul');
    box.append(node('h2', '我最近的运行'));
    for (const j of earlier) {
      const line = node('li');
      line.append(
        button(runWords(j.report).join('；') || '没有条件', () => follow(j), 'btn ghost small report-earlier-open')
      );
      const until = window.reportingServedUntil.note(j, false);
      if (until) line.append(until);
      list.append(line);
    }
    box.append(list);
    outcome.append(box);
  }
  // The conditions a run had, by the report's own labels.
  function runWords(run) {
    return (run.parameters || []).map(p => {
      const known = (shown.view.config.parameters || []).find(k => k.id === p.id),
        entry =
          known && known.target.kind === 'filter' && shown.spec
            ? shown.spec.filters.find(f => f.field === known.target.field)
            : null;
      const values = known ? shownValues(known.target, p.values, entry, shown) : p.values;
      return p.label + ' ' + values.join(known && known.target.operator === 'between' ? ' – ' : '、');
    });
  }

  // ---- a run ------------------------------------------------------------------------------------------------------------------------
  let running = 0, // the run on its way, or 0
    runs = 0,
    waiting = '', // its job, once it has one
    pending = null; // a submission whose answer never came: {fingerprint, key}
  const alive = mine => mine === running && !!shown;
  function working(on, text) {
    if (!runButton) return;
    runButton.disabled = on;
    cancelButton.hidden = !on || !waiting;
    // What makes a file of the result on show waits with the page, and is there again whatever came of it.
    if (outcome)
      for (const b of outcome.querySelectorAll('[id^="report-export-"],[id^="report-print-open-"],#report-print-go'))
        b.disabled = on || b.dataset.off === 'true';
    if (text !== undefined) says(text);
  }
  let stopping = null; // what a cancelled print says: some of its files may be on the disk
  function halt() {
    running = 0;
    waiting = '';
    stopping = null;
  }
  const pause = ms => new Promise(resolve => setTimeout(resolve, ms));
  // One submission: a key per set of conditions, kept while its answer is not known, so that asking again does not run it twice.
  async function submit(path, body) {
    const fingerprint = path + JSON.stringify(body);
    if (!pending || pending.fingerprint !== fingerprint) pending = {fingerprint, key: crypto.randomUUID()};
    try {
      const job = await ports.call(path, {method: 'POST', body, key: pending.key});
      pending = null;
      return ports.remember(job);
    } catch (error) {
      if (error.status >= 400 && error.status < 500) pending = null;
      throw error;
    }
  }
  // Waits for a job as long as the page's run is this one: often at first, then every two seconds; after five minutes it asks no more.
  async function done(id, mine, doing) {
    const end = Date.now() + 300000;
    for (let wait = 250; Date.now() < end; wait = Math.min(2000, wait * 1.4)) {
      const job = ports.remember(await ports.call('/jobs/' + id));
      if (!alive(mine)) return null;
      if (!['queued', 'running'].includes(job.state)) return job;
      says(job.state === 'queued' ? '已提交，正在排队…' : doing || '正在读取数据…');
      await pause(wait);
      if (!alive(mine)) return null;
    }
    working(false, '还在服务器上执行。可以稍后在“任务”里查看，或再次打开这张报表。');
    halt();
    return null;
  }
  // Whether every condition can be sent; the first that cannot is said and focused.
  function complete() {
    const wrong = controls.find(k => k.why());
    if (!wrong) return true;
    says(wrong.why(), true);
    const target = wrong.focus();
    if (target) target.focus();
    return false;
  }
  async function run() {
    if (running || !shown || !complete()) return;
    const report = shown,
      mine = (running = ++runs);
    waiting = '';
    working(true, '正在提交…');
    try {
      const job = await submit(pathOf(report.space) + '/' + report.id + '/runs', {
        version: report.view.version,
        parameters: controls.map(k => k.argument()),
      });
      if (!alive(mine)) return;
      if (
        job.kind !== 'snapshot' ||
        !job.report ||
        job.report.id !== report.id ||
        job.report.version !== report.view.version
      )
        throw refused();
      waiting = job.job_id;
      working(true, '已提交，正在排队…');
      const ended = await done(job.job_id, mine);
      if (ended) await finish(ended, mine);
    } catch (error) {
      if (ports.stale(error) || !alive(mine)) return;
      halt();
      if (error.detail && error.detail.reason === 'SUPERSEDED') {
        ports.notify('这张报表刚发布了新版本，已重新打开。请核对条件后再运行。', '');
        open(report.space, report.id, true);
        return;
      }
      working(false);
      failed(error);
    }
  }
  // Shows a run that was made before.
  async function follow(job) {
    if (running || !shown) return;
    const mine = (running = ++runs);
    working(true, '正在打开这次运行…');
    try {
      await finish(job, mine);
    } catch (error) {
      if (ports.stale(error) || !alive(mine)) return;
      halt();
      working(false);
      failed(error);
    }
  }
  async function finish(job, mine) {
    if (job.state === 'succeeded' && job.snapshot_id) {
      const result = await rows(job.snapshot_id, mine);
      if (!result || !alive(mine)) return;
      halt();
      shown.job = job;
      shown.result = result;
      shown.summaries = summariesOf(shown);
      renderResult();
      working(false, '');
      return;
    }
    halt();
    if (job.state === 'cancelled') return working(false, '已取消，没有生成结果。');
    working(false);
    // The bound of a result is the usual reason; the way out is a narrower question.
    if (['BUDGET_EXCEEDED', 'LIMIT_EXCEEDED'].includes(job.error_code)) return tooMany();
    failed(
      Object.assign(new Error(job.error_code), {
        status: {AUTH_SCOPE_DENIED: 403, SOURCE_UNAVAILABLE: 503, RESOURCE_UNAVAILABLE: 404}[job.error_code] || 409,
        code: job.error_code || 'EXECUTION_FAILED',
      })
    );
  }
  function failed(error) {
    ports.refused(error);
    if (error.status === 413 || error.code === 'BUDGET_EXCEEDED') return tooMany();
    const text = refusal(error, shown);
    says(text, true);
    const at = error.detail && /^parameters\.(.+)$/.exec(error.detail.entry || '');
    const k = at && controls.find(k => k.el.dataset.parameter === at[1]);
    if (k && k.focus()) k.focus().focus();
  }
  function tooMany() {
    const names = controls.filter(k => k.narrows).map(k => '“' + k.label + '”');
    says(
      '结果超过一次运行的上限（' +
        ((shown.dataset && shown.dataset.max_rows) || MAX_ROWS) +
        ' 行）。' +
        (names.length
          ? '请用 ' + names.join('、') + ' 把范围缩小后再运行。'
          : '这张报表没有可以缩小范围的条件，请联系它的发布者。'),
      true
    );
  }
  async function cancel() {
    const id = waiting,
      mine = running;
    if (!id) return;
    cancelButton.disabled = true;
    try {
      const job = ports.remember(await ports.call('/jobs/' + id + '/cancel', {method: 'POST'}));
      if (alive(mine) && job.state === 'cancelled') {
        const text = stopping ? stopping() : '已取消，没有生成结果。';
        halt();
        working(false, text);
      }
    } catch (error) {
      if (!ports.stale(error) && alive(mine)) ports.notify('取消运行：' + ports.message(error), 'error');
    } finally {
      cancelButton.disabled = false;
    }
  }
  // The whole snapshot, page by page: the table on show and its subtotals are of all its rows, as in the files. Of a large one, its first page.
  async function rows(id, mine) {
    let cursor = '',
      result = null;
    do {
      const page = await ports.call(
        '/snapshots/' + id + '/rows?limit=' + PAGE + (cursor ? '&cursor=' + encodeURIComponent(cursor) : '')
      );
      if (!alive(mine)) return null;
      ports.rows(page);
      const total = page.total_row_count;
      if (page.snapshot_id !== id || !whole(total, 0) || total > LARGE_ROWS) throw refused();
      if (total > MAX_ROWS) {
        if (result) throw refused();
        return largeOf(page, 1);
      }
      if (!result) result = {columns: page.columns, totals: page.totals, evidence: page.evidence, rows: [], total};
      else if (total !== result.total || JSON.stringify(page.columns) !== JSON.stringify(result.columns))
        throw refused();
      result.rows.push(...page.rows);
      cursor = page.next_cursor || '';
      if (result.rows.length > total || (cursor && !page.rows.length)) throw refused();
      if (cursor) says('正在读取结果：' + result.rows.length + ' / ' + total + ' 行…');
    } while (cursor);
    if (result.rows.length !== result.total) throw refused();
    return result;
  }
  // A page of a large result, by its number from 1: the rows of its place and no fewer, except on the last one.
  function largeOf(page, number) {
    const total = page.total_row_count,
      from = (number - 1) * PAGE;
    if ((page.from || 0) !== from || page.rows.length !== Math.min(PAGE, total - from)) throw refused();
    return {columns: page.columns, totals: page.totals, evidence: page.evidence, rows: page.rows, total, from, number};
  }
  // Turns to a page of the large result on show. The table and the pager are filled again and stay the elements they are, so that the keyboard
  // stays where it is.
  let turning = 0;
  async function turn(number, fill) {
    const report = shown,
      job = report.job,
      was = report.result,
      mine = ++turning,
      still = () => mine === turning && shown === report && report.job === job;
    try {
      const page = await ports.call(
        '/snapshots/' + job.snapshot_id + '/rows?limit=' + PAGE + '&from=' + (number - 1) * PAGE
      );
      if (!still()) return;
      ports.rows(page);
      if (
        page.snapshot_id !== job.snapshot_id ||
        page.total_row_count !== was.total ||
        JSON.stringify(page.columns) !== JSON.stringify(was.columns)
      )
        throw refused();
      report.result = largeOf(page, number);
      says('');
      fill();
    } catch (error) {
      if (ports.stale(error) || !still()) return;
      ports.refused(error);
      fill();
      says('第 ' + number + ' 页没有打开。' + refusal(error, report), true);
    }
  }
  // The pager of a large result: the pages beside the one on show, the first and the last, and any by its number.
  function pagerOf(table) {
    const box = node('div', undefined, 'pager'),
      place = node('span'),
      tools = node('div'),
      last = Math.ceil(shown.result.total / PAGE);
    box.id = 'report-pager';
    place.id = 'report-page-info';
    place.setAttribute('role', 'status');
    let busy = false;
    const go = number => {
      if (busy || running || number < 1 || number > last || number === shown.result.number) return;
      busy = true;
      table.setAttribute('aria-busy', 'true');
      turn(number, fill);
    };
    const step = (text, id, to) => button(text, () => go(to()), 'btn small', '', id);
    const first = step('第一页', 'report-page-first', () => 1),
      back = step('上一页', 'report-page-back', () => shown.result.number - 1),
      next = step('下一页', 'report-page-next', () => shown.result.number + 1),
      end = step('最后一页', 'report-page-last', () => last);
    const label = node('label', '到第几页', 'help'),
      input = node('input');
    input.id = 'report-page-number';
    label.htmlFor = input.id;
    input.type = 'number';
    input.min = '1';
    input.max = String(last);
    const asked = () => {
      const number = Number(input.value);
      if (whole(number, 1) && number <= last) return go(number);
      says('页码须在 1 到 ' + last + ' 之间。', true);
      input.focus();
    };
    input.addEventListener('keydown', event => {
      if (event.key === 'Enter') {
        event.preventDefault();
        asked();
      }
    });
    tools.append(first, back, label, input, button('打开', asked, 'btn small', '', 'report-page-go'), next, end);
    box.append(place, tools);
    function fill() {
      const {result} = shown;
      busy = false;
      table.removeAttribute('aria-busy');
      place.textContent =
        '第 ' +
        (result.from + 1) +
        ' 到 ' +
        (result.from + result.rows.length) +
        ' 行，共 ' +
        result.total +
        ' 行 · 第 ' +
        result.number +
        ' / ' +
        last +
        ' 页';
      input.value = String(result.number);
      ports.table(table, tableOf(shown));
      // A button that ends where it leads gives the keyboard to the number beside it, and not to the top of the page.
      const at = document.activeElement;
      first.disabled = back.disabled = result.number === 1;
      next.disabled = end.disabled = result.number === last;
      if (at && at.disabled && tools.contains(at)) input.focus();
    }
    fill();
    return box;
  }
  // The table of the rows on show. The rows of one group may lie on many pages of a large result: its subtotals are in the workbook only.
  function tableOf(report) {
    const {result, dataset} = report,
      layout = Object.assign(
        {schema_version: '1.1'},
        report.view.config.presentations.find(p => p.kind === 'table').table
      );
    if (result.number) delete layout.subtotals;
    return present.build(
      result,
      {metrics: dataset.metrics, dimensions: dataset.dimensions, timezone: dataset.timezone},
      layout
    );
  }

  // ---- the answer -------------------------------------------------------------------------------------------------------------------
  function renderResult() {
    const report = shown,
      {result, job, dataset} = report,
      c = report.view.config;
    outcome.replaceChildren();
    const box = node('article', undefined, 'panel report-result'),
      head = node('div', undefined, 'panel-heading'),
      text = node('div'),
      tools = node('div', undefined, 'result-actions');
    const table = c.presentations.find(p => p.kind === 'table'),
      documents = c.presentations.filter(p => p.kind === 'document'),
      summaries = report.summaries;
    const title = verbatim(node('h2', (table && table.table.title) || c.name));
    title.id = 'report-result-title';
    const scope = [...runWords(job.report), result.total + ' 行'];
    text.append(title, node('p', scope.join(' · ')));
    for (const format of c.export_formats || []) {
      const kind = ports.formats[format];
      // Of a large result a PDF is of the summaries alone (S30-C).
      if (!kind || !(table || summaries.length) || (result.number && format !== 'xlsx' && !summaries.length)) continue;
      const b = button('下载 ' + kind.label, () => save(format), 'btn', 'download', 'report-export-' + format);
      tools.append(b);
    }
    head.append(text, tools);
    box.append(head);
    const totals = node('div', undefined, 'result-summary');
    totals.id = 'report-totals';
    const narrowed =
      (job.report.parameters || []).some(p => {
        const known = (c.parameters || []).find(k => k.id === p.id);
        return known && known.target.kind === 'filter';
      }) || (c.fixed.filters || []).length > 0;
    // A total has the digits of its column in the table and in the files (present.effectiveFormat).
    ports.totals(totals, result, dataset.timezone, narrowed, column =>
      present.effectiveFormat(column, table && table.table.columns.find(e => e.id === column.id), dataset)
    );
    totals.hidden = !totals.children.length;
    box.append(totals);
    const contents = node('nav', undefined, 'report-contents');
    contents.setAttribute('aria-label', '这张报表的内容');
    box.append(contents);
    if (!result.rows.length) {
      const empty = node('div', undefined, 'empty');
      empty.append(node('b', '没有符合条件的数据'), node('p', '请核对条件；也可能是您的数据范围里没有。'));
      box.append(empty);
    } else {
      if (summaries.length) box.append(summaryBox(report));
      if (table) tablePart();
      else if (result.number) box.append(largeNote(null, documents));
    }
    function tablePart() {
      const wrap = node('div', undefined, 'table-wrap'),
        view = node('table');
      view.id = 'report-table';
      view.setAttribute('aria-labelledby', title.id);
      view.append(node('thead'), node('tbody'));
      wrap.append(view);
      wrap.tabIndex = 0;
      wrap.setAttribute('role', 'region');
      wrap.setAttribute('aria-labelledby', title.id);
      if (summaries.length) box.append(node('h3', '明细', 'report-rows-title'));
      if (result.number) {
        const pager = pagerOf(view);
        box.append(largeNote(table, documents), wrap, pager);
      } else {
        ports.table(view, tableOf(report));
        box.append(wrap);
      }
      if (table.table.footnote) box.append(node('p', table.table.footnote, 'layout-footnote'));
    }
    const printed = c.presentations
      .map((p, index) => ({index, label: p.label || '单据', print: p.kind === 'document' && p.print === true}))
      .filter(p => p.print);
    if (prints && printed.length && result.rows.length && ports.printing()) box.append(printBox(printed));
    if (documents.length && result.rows.length && !result.number) box.append(documentBox(documents));
    // A report of several parts says what they are, and goes there.
    for (const part of box.querySelectorAll(
      '.report-summary-head h3, .report-rows-title, .report-print h3, .report-documents h3'
    ))
      contents.append(
        verbatim(
          button(
            part.textContent,
            () => {
              part.tabIndex = -1;
              part.scrollIntoView({block: 'start'});
              part.focus({preventScroll: true});
            },
            'btn small'
          )
        )
      );
    // Under a table that is longer than the window, what is there to print would not be seen: then two parts are enough.
    const below = !!box.querySelector('.report-documents') && !!table && result.rows.length > 10;
    contents.hidden = contents.children.length < (below ? 1 : 3);
    const until = window.reportingServedUntil.note(job, false);
    const evidence = node('div', undefined, 'evidence');
    evidence.append(node('span', '下载的文件与屏幕上是同一批数据'));
    if (until) evidence.append(until);
    if (result.evidence && typeof result.evidence.source_watermark === 'string')
      evidence.append(node('span', '数据版本 ' + result.evidence.source_watermark));
    evidence.title = '任务 ' + job.job_id;
    box.append(evidence);
    outcome.append(box);
  }
  // What is another with a large result, in the words of this report.
  function largeNote(table, documents) {
    const {result, dataset, view, summaries} = shown,
      said = table ? ['结果超过 ' + MAX_ROWS + ' 行，按页显示；合计是全部 ' + result.total + ' 行的。'] : [];
    const files = (view.config.export_formats || []).filter(f => ports.formats[f]);
    if (table && table.table.subtotals) {
      const by = dataset.columns.find(c => c.id === table.table.subtotals.by);
      said.push('按“' + (by ? by.label : table.table.subtotals.by) + '”的小计不在屏幕上，在下载的 Excel 里。');
    }
    if (files.includes('pdf') && !summaries.length) said.push('PDF 只用于不超过 ' + MAX_ROWS + ' 行的结果。');
    if (files.includes('pdf') && summaries.length && table) said.push('PDF 里只有汇总，逐行明细在下载的 Excel 里。');
    if (documents.length) said.push('单据只能从不超过 ' + MAX_ROWS + ' 行的结果预览。');
    const p = node('p', undefined, 'help report-large');
    p.id = 'report-large';
    p.append(...said.map(text => node('span', text)));
    p.hidden = !said.length;
    return p;
  }
  // ---- the summaries of the run (S30-B) -----------------------------------------------------------------------------------------------
  // What the reader has on the page: the report's summaries, each as it was published or as the reader turned it. It is of this run and is
  // kept nowhere; a file has what is on the page.
  const summariesOf = report =>
    report.view.config.presentations
      .filter(p => p.kind === 'summary')
      .map(p => ({
        label: p.label,
        own: p.summary,
        now: p.summary,
        turned: false,
        open: false,
        answer: null,
        error: '',
        serial: 0,
      }));
  const labelOf = (report, v) => (v.turned ? summing.named(v.now, report.dataset) : v.label);
  function summaryBox(report) {
    const box = node('div', undefined, 'report-summaries');
    box.id = 'report-summaries';
    report.summaries.forEach((v, i) => {
      v.at = 'report-summary-' + i;
      v.el = node('section', undefined, 'report-summary');
      v.el.id = v.at;
      v.el.setAttribute('aria-labelledby', v.at + '-title');
      box.append(v.el);
      drawSummary(report, v);
    });
    askSummaries(report, report.summaries.slice());
    return box;
  }
  // The summary on the page: its name and its settings stay the elements they are, so that the keyboard stays where it is.
  function drawSummary(report, v) {
    const head = node('div', undefined, 'report-summary-head'),
      title = verbatim(node('h3', labelOf(report, v))),
      tools = node('div', undefined, 'result-actions');
    title.id = v.at + '-title';
    v.title = title;
    v.back = button(
      '恢复报表的设置',
      () => {
        Object.assign(v, {now: v.own, turned: false});
        settings();
        turnSummary(report, v);
        turn.focus();
      },
      'btn small',
      '',
      v.at + '-back'
    );
    const turn = button(
      '换一种看法',
      () => {
        v.open = !v.open;
        settings();
      },
      'btn small',
      '',
      v.at + '-turn'
    );
    const place = node('div', undefined, 'report-summary-settings');
    turn.setAttribute('aria-controls', (place.id = v.at + '-settings'));
    function settings() {
      turn.setAttribute('aria-expanded', String(v.open));
      v.back.hidden = !v.turned;
      place.hidden = !v.open;
      place.replaceChildren();
      if (!v.open) return;
      place.append(
        summing.form({
          id: v.at + '-form',
          dataset: report.dataset,
          summary: v.now,
          changed: next => {
            v.now = next;
            v.turned = JSON.stringify(next) !== JSON.stringify(v.own);
            v.back.hidden = !v.turned;
            turnSummary(report, v);
          },
        }),
        node('p', '只改变您自己看到和下载的，不改变报表。', 'help')
      );
    }
    tools.append(v.back, turn);
    head.append(title, tools);
    v.body = node('div', undefined, 'report-summary-body');
    v.el.replaceChildren(head, place, v.body);
    settings();
  }
  function turnSummary(report, v) {
    v.title.textContent = labelOf(report, v);
    askSummaries(report, [v]);
  }
  // Asks for some of the summaries in one request. One that is refused says so in its place, and the others are asked for without it.
  async function askSummaries(report, some) {
    const job = report.job,
      serials = some.map(v => ++v.serial),
      list = some.map(v => v.now),
      still = i => shown === report && report.job === job && some[i].serial === serials[i];
    for (const v of some) {
      v.error = '';
      v.body.setAttribute('aria-busy', 'true');
      if (!v.answer) v.body.replaceChildren(node('p', '正在汇总…', 'help'));
    }
    const answers = await summing.askEach(ports.call, job.snapshot_id, list, report.result.total, () =>
      some.some((v, i) => still(i))
    );
    let told = false;
    answers.forEach(({result, error, why}, i) => {
      if (!still(i) || (!result && !error) || (error && ports.stale(error))) return;
      if (error && !why && !told) {
        told = true;
        ports.refused(error);
      }
      some[i].answer = result ? {asked: list[i], result} : null;
      some[i].error = result ? '' : why || '汇总没有算出来。' + refusal(error, report);
      fillSummary(report, some[i]);
    });
  }
  function fillSummary(report, v) {
    v.body.removeAttribute('aria-busy');
    if (!v.answer) {
      const note = node('div', undefined, 'report-summary-failed');
      note.setAttribute('role', 'status');
      note.append(
        node('p', v.error, 'report-wrong'),
        button('重试', () => turnSummary(report, v), 'btn small', 'refresh', v.at + '-again')
      );
      v.body.replaceChildren(note);
      return;
    }
    const {asked, result} = v.answer,
      m = summing.model(asked, result, report.dataset),
      wrap = node('div', undefined, 'table-wrap'),
      view = node('table', undefined, 'summary-table');
    view.id = v.at + '-table';
    view.setAttribute('aria-labelledby', v.at + '-title');
    summing.table(view, m);
    wrap.append(view);
    const more = shorten(view, v);
    wrap.tabIndex = 0;
    wrap.setAttribute('role', 'region');
    wrap.setAttribute('aria-labelledby', v.at + '-title');
    const picture = summing.chart(asked.chart, m);
    v.body.replaceChildren(summing.facts(asked, m), ...(picture ? [picture] : []), wrap, ...(more ? [more] : []));
    if (asked.footnote) v.body.append(verbatim(node('p', asked.footnote, 'layout-footnote')));
  }
  // A long summary shows its first rows and its total: what stands under it is not to be a long way down.
  const SHORT = 10;
  function shorten(view, v) {
    const rows = [...view.tBodies[0].rows],
      rest = rows.slice(SHORT, -1);
    if (rest.length < 4) return null;
    const line = node('div', undefined, 'summary-more');
    const more = button(
      '',
      () => {
        v.whole = !v.whole;
        draw();
      },
      'btn ghost small',
      undefined,
      v.at + '-more'
    );
    function draw() {
      for (const r of rest) r.hidden = !v.whole;
      more.lastChild.textContent = v.whole ? '收起' : '展开全部 ' + (rows.length - 1) + ' 行';
      more.setAttribute('aria-expanded', String(!!v.whole));
    }
    draw();
    line.append(more);
    return line;
  }
  // The documents of the report: a preview of the pinned template version over one row of the run (a banded template takes the row's group).
  function documentBox(documents) {
    const box = node('section', undefined, 'report-documents');
    box.append(node('h3', '单据预览'));
    const line = node('div', undefined, 'issue-row'),
      label = node('label', '第几行（分组的单据按这一行所在的组）'),
      input = node('input');
    input.id = 'report-document-row';
    label.htmlFor = input.id;
    input.type = 'number';
    input.min = '1';
    input.max = String(shown.result.rows.length);
    input.value = '1';
    line.append(label, input);
    box.append(line);
    const list = node('div', undefined, 'result-actions');
    for (const d of documents) {
      const b = button(
        d.label || '单据',
        () => {
          const row = Number(input.value);
          if (!Number.isSafeInteger(row) || row < 1 || row > shown.result.rows.length) {
            says('行号须在 1 到 ' + shown.result.rows.length + ' 之间。', true);
            input.focus();
            return;
          }
          says('');
          ports.preview(
            {version: d.template.version, snapshot_id: shown.job.snapshot_id, row_index: row - 1},
            '/document-templates/' + d.template.id + '/previews',
            shown.space === 'team' ? 'team' : ''
          );
        },
        'btn',
        'eye'
      );
      b.disabled = !ports.previews();
      if (b.disabled) b.title = '这台服务器没有启用 PDF';
      list.append(b);
    }
    box.append(list, node('p', '预览带有标记，不是正式出具的单据。', 'help'));
    return box;
  }
  const plainName = text => text.replace(/[\\/:*?"<>|\u0000-\u001f\u007f]/g, '_').slice(0, 80);
  const fileName = report => plainName(report.view.config.name) || 'report';
  // S32-B: the documents of the run that the report lets its reader print (prints.js). A version that is not the published one prints nothing.
  const prints = window.createReportingPrints
    ? window.createReportingPrints({node, button, verbatim, stale: ports.stale, unverified: refused})
    : null;
  function printBox(documents) {
    const report = shown,
      path = pathOf(report.space) + '/' + report.id;
    return prints.box(documents, {
      columns: report.result.columns,
      zone: report.dataset.timezone,
      blocked:
        report.release && report.release.published_version !== report.view.version
          ? '这个版本还没有发布，发布之后才能打印。'
          : '',
      plan: index =>
        ports.call(path + '/print-plans', {
          method: 'POST',
          body: {snapshot_id: report.job.snapshot_id, presentation: index},
        }),
      print: stack,
      refused: error => printRefusal(error, report),
    });
  }
  function printRefusal(error, report) {
    ports.refused(error);
    if (error.detail && error.detail.reason === 'SUPERSEDED')
      return '这张报表换了版本，或已经撤回：请重新打开并运行后再打印。';
    if (error.detail && error.detail.reason === 'NOT_PRINTED') return '这张单据不能打印：请联系报表的发布者。';
    if (error.code === 'RESULT_TOO_LARGE') return '这次运行的行太多，不能打印（最多 20000 行）。请先缩小范围。';
    if (error.status === 413) return '这次运行的单据超过 2000 份，请先缩小范围。';
    return refusal(error, report);
  }
  // The files of a print, one after the other: each is asked for, waited for and handed over before the next one, so that what is on the disk is
  // always the first of them.
  async function stack(d, files) {
    if (running || !shown || !shown.job || !files.length) return;
    const report = shown,
      mine = (running = ++runs),
      total = files.reduce((sum, f) => sum + f.documents.length, 0);
    let made = 0;
    waiting = '';
    stopping = () => stopped(made);
    const doing = () =>
      files.length > 1 ? '正在生成第 ' + (made + 1) + ' 个打印文件，共 ' + files.length + ' 个…' : '正在生成打印文件…';
    try {
      for (const file of files) {
        waiting = '';
        working(true, doing());
        const job = await submit(pathOf(report.space) + '/' + report.id + '/prints', {
          snapshot_id: report.job.snapshot_id,
          presentation: d.index,
          documents: file.documents,
        });
        if (!alive(mine)) return;
        if (!job.print || job.print.documents !== file.documents.length || !job.report || job.report.id !== report.id)
          throw refused();
        waiting = job.job_id;
        working(true, doing());
        const ended = await done(job.job_id, mine, doing());
        if (!ended) return;
        if (ended.state === 'cancelled') {
          halt();
          return working(false, stopped(made));
        }
        if (ended.state !== 'succeeded' || !ended.artifact_id)
          throw Object.assign(new Error(ended.error_code), {status: 409, code: ended.error_code || 'EXECUTION_FAILED'});
        waiting = '';
        working(true, doing());
        await ports.download(
          ended.artifact_id,
          'pdf',
          fileName(report) + '-' + (plainName(d.label) || 'print') + (files.length > 1 ? '-' + (made + 1) : '') + '.pdf'
        );
        if (!alive(mine)) return;
        made++;
      }
      halt();
      working(false, '已下载 ' + total + ' 份单据的打印文件。打开后按实际大小打印。');
    } catch (error) {
      if (ports.stale(error) || !alive(mine)) return;
      halt();
      working(false);
      // A job that ended without a file says so by its code alone (the 409 made above).
      const reason =
        error.status === 409 && ['BUDGET_EXCEEDED', 'EXECUTION_FAILED'].includes(error.code)
          ? '请少选一些单据再试。'
          : error.status === 409 && error.code === 'UNSUPPORTED_COMBINATION'
            ? '有单据放不进模板。'
            : printRefusal(error, report);
      says(
        made
          ? '前 ' + made + ' 个文件已经下载，第 ' + (made + 1) + ' 个没有生成。' + reason
          : '打印文件没有生成。' + reason,
        true
      );
    }
  }
  const stopped = made => (made ? '已取消。前 ' + made + ' 个文件已经下载。' : '已取消，没有生成文件。');
  // A file of the run on show, through the table of the version that was run.
  async function save(format) {
    if (running || !shown || !shown.job) return;
    const report = shown,
      mine = (running = ++runs),
      kind = ports.formats[format];
    waiting = '';
    working(true, '正在生成 ' + kind.label + '…');
    try {
      const job = await submit(pathOf(report.space) + '/' + report.id + '/exports', {
        snapshot_id: report.job.snapshot_id,
        format,
        ...(report.summaries.some(v => v.turned)
          ? {summaries: report.summaries.map(v => ({label: labelOf(report, v), summary: v.now}))}
          : {}),
      });
      if (!alive(mine)) return;
      if (job.kind !== 'export' || (job.format || 'xlsx') !== format || !job.report || job.report.id !== report.id)
        throw refused();
      const ended = await done(job.job_id, mine);
      if (!ended) return;
      if (ended.state !== 'succeeded' || !ended.artifact_id)
        throw Object.assign(new Error(ended.error_code), {status: 409, code: ended.error_code || 'EXECUTION_FAILED'});
      await ports.download(ended.artifact_id, format, fileName(report) + '.' + kind.extension);
      if (!alive(mine)) return;
      halt();
      working(false, '');
    } catch (error) {
      if (ports.stale(error) || !alive(mine)) return;
      halt();
      working(false);
      says(
        error.code === 'EXECUTION_FAILED' || error.code === 'UNSUPPORTED_COMBINATION'
          ? kind.label + ' 没有生成：报表的内容放不进这种文件。可以换一种格式。'
          : kind.label + ' 没有生成。' + refusal(error, report),
        true
      );
    }
  }

  // ---- the host's ports ---------------------------------------------------------------------------------------------------------------
  // The editor (report-editor.js), where the deployment's page has it.
  const editor = window.createReportingReportEditor
    ? window.createReportingReportEditor({
        root: editing,
        node,
        button,
        call: ports.call,
        stale: ports.stale,
        message: ports.message,
        notify: ports.notify,
        catalog: ports.catalog,
        directory: ports.directory,
        check: ports.check,
        valid: validView,
        valueControl,
        operators: ports.operators,
        get formats() {
          return ports.formats;
        },
        makes: ports.makes,
        folders: () => [...new Set((all ? [...all.team, ...all.my] : []).map(v => v.folder).filter(Boolean))],
        design: ports.design,
        titled: ports.titled,
        saved: (space, id, version) => {
          ports.notify('已保存为版本 ' + version + '。', 'success');
          shown = null;
          wanted = version;
          ports.open(addressOf(space, id));
        },
        leave: (space, id) => ports.open(id ? addressOf(space, id) : 'reports'),
        deleted: () => {
          ports.notify('报表已删除。', 'success');
          shown = null;
          ports.open('reports');
        },
      })
    : null;
  let wanted = 0; // the version to show next, after a save
  function edit(space, id, version) {
    opened++;
    halt();
    shown = null;
    listing.hidden = single.hidden = true;
    editing.hidden = false;
    if (id) editor.open(space, id, version);
  }
  // The page as its address says: 'reports' the list, 'reports/team/<id>' or 'reports/my/<id>' one report, with '/edit' its editor,
  // 'reports/new' a new one, which only 存为报表 starts.
  // detail.job is a run to show once the report is open (the task list's 打开报表).
  const addresses = /^reports(\/new|\/(team|my)\/([a-f0-9]{32})(\/edit)?)?$/;
  function show(address, detail) {
    const at = addresses.exec(address || '') || [];
    if (editor && ports.can('designer')) {
      if (at[1] === '/new' && editor.resume()) return edit();
      if (at[4]) return edit(at[2], at[3], detail && detail.version);
    }
    if (at[1] === '/new') return ports.open('reports');
    if (at[3]) {
      const job = detail && detail.job,
        version = wanted;
      wanted = 0;
      open(at[2], at[3], !!version, version || (job && works() ? job.report.version : 0)).then(() => {
        if (!job || !shown || shown.id !== at[3] || shown.space !== at[2]) return;
        if (job.report.version === shown.view.version) follow(job);
        else
          says(
            '那次运行用的是版本 ' + job.report.version + '，现在是版本 ' + shown.view.version + '：请重新运行。',
            true
          );
      });
      return;
    }
    single.hidden = editing.hidden = true;
    listing.hidden = false;
    renderUnsaved();
    load();
  }
  function renderUnsaved() {
    const held = editor ? editor.unsaved() : [];
    unsaved.hidden = !held.length;
    unsaved.replaceChildren(node('span', '还没有保存的修改：'));
    for (const d of held) unsaved.append(button(d.name || '新报表', () => ports.open(d.address), 'btn small', 'edit'));
  }
  function clear() {
    reads++;
    opened++;
    halt();
    all = null;
    shown = null;
    controls = [];
    pending = null;
    runButton = cancelButton = runNote = outcome = null;
    search.value = '';
    unsaved.hidden = true;
    unsaved.replaceChildren();
    silent.hidden = true;
    shelves.replaceChildren();
    single.replaceChildren();
    single.hidden = editing.hidden = true;
    listing.hidden = false;
    wanted = 0;
    if (versions) versions.clear();
    if (editor) editor.clear();
  }
  const title = () => (shown && !single.hidden ? shown.view.config.name : '');
  // One condition of a schedule as it was given, by the label the report had then (S28-E).
  const given = p =>
    (p.label || p.id) +
    ' ' +
    (p.relative || (p.values || []).length
      ? valueWords(p.values ? {...p, values: p.values.map(v => ports.company(v))} : p)
      : '不限');
  return {show, clear, title, editor, dialogs, given, address: a => addresses.test(a)};
};
