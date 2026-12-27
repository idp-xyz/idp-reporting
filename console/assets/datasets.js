'use strict';
// The datasets of the products the platform reads itself (S31-C, docs/ADR_0032_DIRECT_SOURCES.md, docs/S31C_SCOPE.md): a modeler chooses a
// table or a view, says what its columns are and which one says whose a row is, looks at a few rows and saves; another modeler publishes.
// The page writes no SQL and shows none: everything a definition says is a field of it. It decides nothing either: what fits the source,
// who may read which rows and who may publish are the server's answers, and the page puts each of them where it belongs.
//
// What is not saved stays in memory until it is saved, given up or the person signs out. Nothing is stored in the browser.
//
// Ports (app.js): call(path, options) → the server's answer; it throws the failure, whose problems say what is wrong with a definition;
// stale(error), message(error), notify(text, type); directory(integration) → the product's companies or null; table(element, built) →
// app.js's rendering; today(zone) → the date there; types(type) → a column type in words; changed(integration): what readers can choose
// has changed.
window.reportingDatasetProblems = (() => {
  const paths =
    /^(id|name|description|relation|timezone|scope|max_rows|filters|columns|as_of\.(column|match|clock)|columns\[\d{1,3}\](\.[a-z_]{1,20})?)$/;
  return {
    valid: list =>
      Array.isArray(list) &&
      list.length > 0 &&
      list.length <= 1000 &&
      list.every(
        p =>
          !!p &&
          typeof p === 'object' &&
          Object.keys(p).every(k => ['path', 'column', 'code'].includes(k)) &&
          typeof p.path === 'string' &&
          paths.test(p.path) &&
          (p.column === undefined || (typeof p.column === 'string' && p.column.length <= 1024)) &&
          typeof p.code === 'string' &&
          /^[A-Z_]{1,40}$/.test(p.code)
      ),
  };
})();
window.createReportingDatasets = function (ports) {
  const root = document.getElementById('page-datasets');
  if (!root) return null;
  const present = window.reportingPresent;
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
    if (text) b.append(document.createTextNode(text));
    if (id) b.id = id;
    b.addEventListener('click', fn);
    return b;
  };
  const quiet = (iconName, text, fn, id) => {
    const b = button('', fn, 'quiet', iconName, id);
    b.setAttribute('aria-label', text);
    b.title = text;
    return b;
  };
  const copy = v => JSON.parse(JSON.stringify(v)),
    bytes = text => new TextEncoder().encode(text).length;
  const words = (v, max) => typeof v === 'string' && v.length <= max;
  const whole = (v, least) => Number.isSafeInteger(v) && v >= least;
  const ID = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/;
  const refused = () => Object.assign(new Error('INVALID_RESPONSE'), {status: 0, code: 'INVALID_RESPONSE'});
  const pathOf = integration => '/data-sources/' + encodeURIComponent(integration);
  const MAX_COLUMNS = 64, // direct.MaxColumns
    MAX_FILTERS = 16, // reporting.MaxDeclaredFilters
    MAX_SORTS = 8; // reporting.MaxDeclaredSorts
  const numeric = type => type === 'integer' || type === 'decimal';

  // ---- what a definition can say, by what the source's column holds ----------------------------------------------------------------------
  const TYPES = {
    string: ['string'],
    integer: ['integer', 'decimal', 'string'],
    decimal: ['decimal', 'integer', 'string'],
    date: ['date'],
    time: ['datetime'],
    instant: ['datetime'],
    boolean: ['boolean'],
  };
  const FAMILIES = {
    string: '文本',
    integer: '整数',
    decimal: '小数',
    date: '日期',
    time: '日期时间（不带时区）',
    instant: '日期时间（带时区）',
    boolean: '是/否',
    other: '平台不读的类型',
  };
  const OPERATORS = {
    string: ['eq', 'in', 'contains', 'prefix'],
    integer: ['eq', 'ge', 'le', 'between'],
    decimal: ['eq', 'ge', 'le', 'between'],
    date: ['eq', 'ge', 'le', 'between'],
    datetime: ['ge', 'le', 'between'],
    boolean: ['eq'],
  };
  const operatorsOf = (type, nullable) => OPERATORS[type].concat(nullable ? ['null', 'not_null'] : []);
  const ZONES = ['Asia/Shanghai', 'Asia/Hong_Kong', 'Asia/Singapore', 'Asia/Tokyo', 'Europe/London', 'Europe/Berlin'];
  ZONES.push('America/New_York', 'America/Los_Angeles', 'UTC');
  // The words of the server's codes (adapters/direct); one it does not know is shown as it is.
  const PROBLEMS = {
    INVALID_ID: '标识以字母或数字开头，只能有英文字母、数字、点、下划线和连字符，最多 64 个',
    INVALID_TEXT: '不能为空，也不能太长或含有换行',
    INVALID_RELATION: '请选择一张表、一个视图、一个查询或一个接口',
    INVALID_TIMEZONE: '时区要写成 Asia/Shanghai 这样的名称',
    INVALID_SOURCE_NAME: '请选择来源里的一列',
    INVALID_MATCH: '请选择业务日期怎样比较',
    INVALID_CLOCK: '请选择时间按哪个时区理解',
    INVALID_COLUMN_COUNT: '至少要有 1 列，最多 64 列',
    DIMENSIONS_FIRST: '维度要排在指标前面',
    INVALID_ROLE: '请选择这一列是维度还是指标',
    INVALID_TYPE: '类型或小数位不对，小数位是 0 到 18',
    DUPLICATE_ID: '标识和另一列重复',
    INVALID_AGGREGATION: '只有数字指标可以相加',
    INVALID_FOLD: '请选择这个指标怎样汇总',
    INVALID_CUT_FRACTION: '只有日期时间可以舍去秒以下',
    INVALID_MAX_ROWS: '最多行数是 1001 到 100000 的整数，而且行数乘以列数不能超过 200 万',
    INVALID_FILTERS_OR_SORTS: '筛选或排序的设置与列不相符：最多 16 列可筛选、8 列可排序',
    SCHEMA_NOT_ALLOWED: '平台运营方没有开放这个 schema',
    QUERY_NOT_CONFIGURED: '平台运营方没有配置这个查询或接口',
    RELATION_NOT_READABLE: '来源里没有它，或平台没有读它的权限',
    COLUMN_MISSING: '来源里已经没有这一列',
    SOURCE_TYPE_DOES_NOT_FIT: '来源这一列的类型不能这样用',
    CLOCK_NEEDED: '来源的时间不带时区：请选择按哪个时区理解',
    CLOCK_NOT_NEEDED: '来源的时间自带时区，不用再选',
    VALUE_MISSING: '有的行没有值：请勾选“可能没有值”，或在来源里补上',
    VALUE_DOES_NOT_FIT: '有的值放不进这个类型：小数位比声明的多、秒以下没有舍去，或文本太长。平台不四舍五入',
    ROW_OUTSIDE_QUERY: '来源返回了不该有的行，已停止读取',
    TOO_MANY_ROWS: '行数超过一次读取的上限',
    STATEMENT_TIMED_OUT: '来源在限定时间内没有答完',
    STATEMENT_FAILED: '来源没有完成这次读取，常见的原因是视图本身出错，或接口的应答和它的配置不符',
    REQUEST_TAKES_ANOTHER_DATE: '这个接口按自己的业务日期取数，数据集要用同一列、同样的比较方式',
    KEY_REFUSED: '业务系统的接口不接受平台的密钥，请联系平台运营方',
  };
  const said = code => PROBLEMS[code] || code;

  // ---- what the page holds ---------------------------------------------------------------------------------------------------------------
  let sources = null, // [{integration_id, datasets, files, keeper}] or null before the first answer
    product = '', // the product on show
    listing = null, // its datasets
    reads = 0, // the latest read
    draft = null, // the dataset on show, or null for the list
    busy = false;
  const drafts = new Map(), // what is not saved, by product and id
    tables = new Map(); // the relations of a product
  const keyOf = d => d.integration + ':' + (d.version ? d.definition.id : '');

  // ---- answers, checked -------------------------------------------------------------------------------------------------------------------
  const validRelation = v =>
    !!v &&
    ((words(v.schema, 128) && !!v.schema && words(v.name, 128) && !!v.name) || (words(v.query, 64) && !!v.query)) &&
    // The business date of a request that is asked for a day (S31-E).
    (v.as_of === undefined ||
      (!!v.as_of && words(v.as_of.column, 128) && !!v.as_of.column && [undefined, 'on'].includes(v.as_of.match)));
  const validSourceColumn = v =>
    !!v &&
    words(v.name, 128) &&
    !!v.name &&
    words(v.type, 256) &&
    typeof v.nullable === 'boolean' &&
    Object.hasOwn(FAMILIES, v.family) &&
    (v.comment === undefined || typeof v.comment === 'string');
  const validDefinition = v =>
    !!v &&
    words(v.id, 64) &&
    words(v.name, 200) &&
    validRelation(v.relation) &&
    words(v.timezone, 64) &&
    Array.isArray(v.columns) &&
    v.columns.length > 0 &&
    v.columns.length <= MAX_COLUMNS &&
    v.columns.every(c => !!c && words(c.id, 64) && words(c.label, 256) && Object.hasOwn(OPERATORS, c.type));
  const validVersion = v =>
    !!v && whole(v.version, 1) && validDefinition(v.definition) && typeof v.saved_by_me === 'boolean';
  const validRelease = v =>
    !!v &&
    whole(v.revision, 0) &&
    Array.isArray(v.published_versions) &&
    v.published_versions.every(n => whole(n, 1)) &&
    Array.isArray(v.history);
  const validItem = v =>
    !!v &&
    ID.test(v.id) &&
    words(v.name, 200) &&
    whole(v.latest_version, 1) &&
    Array.isArray(v.published_versions) &&
    v.published_versions.every(n => whole(n, 1));

  const relationName = v => v.query || v.schema + '.' + v.name;
  const sameRelation = (a, b) => !!a && !!b && a.schema === b.schema && a.name === b.name && a.query === b.query;
  const when = at => {
    const t = new Date(at);
    return isNaN(t) ? '' : t.toLocaleString('zh-CN', {hour12: false});
  };

  // ---- the list ----------------------------------------------------------------------------------------------------------------------------
  function heading(title, lead, ...tools) {
    const top = node('div', undefined, 'page-heading'),
      text = node('div'),
      h = node('h1', title);
    h.tabIndex = -1;
    text.append(h, node('p', lead));
    top.append(text);
    if (tools.length) {
      const box = node('div', undefined, 'page-actions');
      box.append(...tools);
      top.append(box);
    }
    return top;
  }
  function empty(title, text, ...more) {
    const box = node('div', undefined, 'empty');
    const picture = node('span', undefined, 'empty-icon');
    picture.append(icon('database'));
    box.append(picture, node('b', title), node('p', text), ...more);
    return box;
  }
  async function load() {
    const read = ++reads;
    if (!sources) root.replaceChildren(heading('数据集', LEAD), node('p', '正在读取…', 'help'));
    try {
      const v = await ports.call('/data-sources').catch(error => {
        // A deployment without a directly read product does not have the route.
        if (error.status === 404) return {data_sources: []};
        throw error;
      });
      if (
        !Array.isArray(v.data_sources) ||
        !v.data_sources.every(
          s =>
            !!s &&
            words(s.integration_id, 128) &&
            ['platform', 'file'].includes(s.datasets) &&
            [undefined, true].includes(s.files) &&
            [undefined, true].includes(s.keeper)
        )
      )
        throw refused();
      if (read !== reads) return;
      sources = v.data_sources;
      if (!sources.some(s => s.integration_id === product)) product = sources.length ? sources[0].integration_id : '';
      if (product) {
        const list = await ports.call(pathOf(product) + '/datasets');
        if (
          !list ||
          !Array.isArray(list.datasets) ||
          !list.datasets.every(validItem) ||
          !Array.isArray(list.file_datasets) ||
          !list.file_datasets.every(f => !!f && words(f.version, 64) && validDefinition(f.definition))
        )
          throw refused();
        if (read !== reads) return;
        listing = list;
      }
      if (!draft && !files.opened()) renderList();
    } catch (error) {
      if (ports.stale(error) || read !== reads || draft || files.opened()) return;
      root.replaceChildren(
        heading('数据集', LEAD),
        empty(
          '数据集没有读到',
          ports.message(error),
          button('重试', () => load())
        )
      );
    }
  }
  const LEAD = '把业务系统里的一张表、一个视图或一个接口，定义成报表可以使用的数据集。';
  const sourceOf = integration => (sources || []).find(s => s.integration_id === integration) || {};
  function renderList(focus) {
    const own = listing && listing.kept_in === 'file',
      tools = [button('刷新', () => load(), 'btn ghost', 'refresh', 'datasets-refresh')];
    if (product && !own) tools.push(button('新建数据集', () => create(), 'btn primary', 'plus', 'datasets-new'));
    const kept = sourceOf(product).files;
    root.replaceChildren(heading('数据集', kept ? '把人工维护的数据表，定义成报表可以使用的数据集。' : LEAD, ...tools));
    if (!product) {
      root.append(
        empty(
          '没有由平台直接读取的数据来源',
          '平台运营方在服务器配置里加入一个只读的业务数据库，或业务系统的一个接口，并把它写进您的账号权限以后，就能在这里定义数据集。'
        )
      );
      return;
    }
    if (sources.length > 1) {
      const line = node('div', undefined, 'report-line dataset-product'),
        field = select(
          'datasets-product',
          '数据来源',
          sources.map(s => [s.integration_id, s.integration_id]),
          product,
          v => {
            product = v;
            listing = null;
            load();
          }
        );
      line.append(field);
      root.append(line);
    }
    for (const d of drafts.values()) {
      if (d.integration !== product) continue;
      const line = node('div', undefined, 'report-silent report-line dataset-unsaved');
      line.append(
        node('span', '有未保存的修改：' + (d.definition.name || '新数据集')),
        button(
          '继续编辑',
          () => {
            draft = d;
            render();
          },
          'btn small'
        ),
        button(
          '放弃修改',
          () => {
            drafts.delete(keyOf(d));
            renderList();
          },
          'btn small ghost'
        )
      );
      root.append(line);
    }
    if (kept) root.append(files.panel(product, !!sourceOf(product).keeper));
    const panel = node('article', undefined, 'panel');
    if (own) {
      const head = node('div', undefined, 'panel-heading'),
        text = node('div');
      text.append(
        node('h2', '由配置文件给出的数据集'),
        node('p', '这个产品的数据集由平台运营方在服务器的文件里维护，这里只能查看。')
      );
      head.append(text);
      panel.append(head);
    }
    const rows = own
      ? listing.file_datasets.map(f => ({
          name: f.definition.name,
          id: f.definition.id,
          about: f.definition.description,
          state: ['版本 ' + f.version, '已发布'],
          tone: 'green',
          from: relationName(f.definition.relation),
        }))
      : listing.datasets.map(v => ({
          name: v.name,
          id: v.id,
          about: v.description,
          state: v.published_versions.length
            ? ['已发布版本 ' + v.published_versions.join('、')].concat(
                v.latest_version > Math.max(...v.published_versions) ? ['有未发布的版本 ' + v.latest_version] : []
              )
            : ['版本 ' + v.latest_version + ' · 未发布'],
          tone: v.published_versions.length ? 'green' : 'neutral',
          at: when(v.saved_at),
        }));
    if (!rows.length)
      root.append(
        own
          ? empty('文件里没有数据集', '请联系平台运营方。')
          : empty(
              '还没有数据集',
              kept
                ? '数据表确认生效以后，用它新建一个数据集：确认每一列是什么，预览无误后保存，再请另一位建模者发布。'
                : '新建一个：选一张表、一个视图或一个接口，确认每一列是什么，预览无误后保存，再请另一位建模者发布。'
            )
      );
    else {
      const wrap = node('div', undefined, 'table-wrap'),
        table = node('table', undefined, 'tasks-table'),
        head = node('tr'),
        body = node('tbody');
      table.id = 'datasets-table';
      for (const t of ['数据集', '标识', '状态', own ? '来源' : '最近保存']) head.append(node('th', t));
      const thead = node('thead');
      thead.append(head);
      for (const v of rows) {
        const row = node('tr'),
          name = node('td');
        if (own) name.append(verbatim(node('b', v.name)));
        else {
          const open = button(v.name, () => show(v.id), 'link-button dataset-open');
          open.dataset.dataset = v.id;
          name.append(verbatim(open));
        }
        if (v.about) name.append(verbatim(node('p', v.about, 'help')));
        const state = node('td'),
          id = node('td');
        id.append(node('code', v.id));
        v.state.forEach((t, i) => state.append(node('span', t, 'pill ' + (i ? 'neutral' : v.tone)), ' '));
        row.append(name, id, state, node('td', own ? v.from : v.at));
        body.append(row);
      }
      table.append(thead, body);
      wrap.append(table);
      panel.append(wrap);
      root.append(panel);
    }
    if (focus) root.querySelector('h1').focus({preventScroll: true});
  }

  // ---- a dataset on show -------------------------------------------------------------------------------------------------------------------
  function create(relation) {
    const key = product + ':';
    if (relation) drafts.delete(key);
    draft = drafts.get(key) || {
      integration: product,
      version: 0,
      latest: 0,
      definition: {
        id: '',
        name: '',
        description: '',
        relation: relation || null,
        timezone: 'Asia/Shanghai',
        scope: null,
        as_of: null,
      },
      rows: [],
      columns: null,
      dirty: false,
      problems: [],
      release: null,
      chosenID: false,
    };
    render(true);
    const d = draft;
    // The columns come after the list of the relations: what a table is called is in it.
    readTables(d).then(() => {
      if (relation && draft === d) readColumns(d, true);
    });
  }
  async function show(id, version) {
    const read = ++reads,
      integration = product,
      known = drafts.get(integration + ':' + id);
    if (known && !version) {
      draft = known;
      return render(true);
    }
    const path = pathOf(integration) + '/datasets/' + encodeURIComponent(id);
    try {
      const [latest, release] = await Promise.all([ports.call(path), ports.call(path + '/release')]);
      const view = version && version !== latest.version ? await ports.call(path + '?version=' + version) : latest;
      if (!validVersion(latest) || !validVersion(view) || !validRelease(release)) throw refused();
      if (read !== reads) return;
      const {columns, ...definition} = copy(view.definition);
      draft = {
        integration,
        version: view.version,
        latest: latest.version,
        savedByMe: view.saved_by_me,
        savedAt: view.saved_at,
        definition: Object.assign({description: '', as_of: null}, definition, {scope: definition.scope || ''}),
        rows: columns.map(c =>
          Object.assign({}, c, {
            filter: (definition.filters || []).find(f => f.field === c.id) || null,
            sort: (definition.sorts || []).find(s => s.field === c.id) || null,
          })
        ),
        columns: null,
        dirty: false,
        problems: [],
        release,
        chosenID: true,
      };
      render(true);
      readTables(draft);
      readColumns(draft);
    } catch (error) {
      if (!ports.stale(error) && read === reads) ports.notify('数据集：' + ports.message(error), 'error');
    }
  }
  function leave() {
    draft = null;
    if (listing) renderList(true);
    load();
  }
  function touched(structure) {
    draft.dirty = true;
    drafts.set(keyOf(draft), draft);
    draft.preview = null;
    draft.asking = null;
    if (structure) {
      draft.problems = [];
      draft.checked = '';
      return render();
    }
    // While somebody types, only what no longer holds is taken off the page: what was found wrong, looked at or could be published before.
    draft.problems = [];
    draft.checked = '';
    document.getElementById('dataset-dirty').hidden = false;
    for (const e of root.querySelectorAll('.dataset-wrong')) e.remove();
    for (const e of root.querySelectorAll('[aria-invalid]')) e.removeAttribute('aria-invalid');
    for (const id of ['dataset-preview', 'dataset-release', 'dataset-note'])
      document.getElementById(id)?.replaceChildren();
    const save = document.getElementById('dataset-save');
    if (save) save.disabled = busy;
  }

  async function readTables(d) {
    if (tables.has(d.integration)) return;
    try {
      const v = await ports.call(pathOf(d.integration) + '/relations');
      if (!v || !Array.isArray(v.relations) || !v.relations.every(validRelation)) throw refused();
      tables.set(d.integration, v.relations);
    } catch (error) {
      if (ports.stale(error)) return;
      d.unread = ports.message(error);
    }
    if (draft === d) render();
  }
  async function readColumns(d, propose) {
    const rel = d.definition.relation,
      query = rel.query
        ? 'query=' + encodeURIComponent(rel.query)
        : 'schema=' + encodeURIComponent(rel.schema) + '&name=' + encodeURIComponent(rel.name);
    d.columns = null;
    d.unread = '';
    try {
      const v = await ports.call(pathOf(d.integration) + '/columns?' + query);
      if (!v || !Array.isArray(v.columns) || !v.columns.every(validSourceColumn)) throw refused();
      if (d.definition.relation !== rel) return;
      d.columns = v.columns;
      if (propose) proposal(d);
    } catch (error) {
      if (ports.stale(error) || d.definition.relation !== rel) return;
      d.unread = error.status === 404 ? said('RELATION_NOT_READABLE') + '。' : ports.message(error);
    }
    if (draft === d) render();
  }

  // ---- a first draft from the source's own words -----------------------------------------------------------------------------------------
  function idFrom(name, taken) {
    const base =
      name
        .replace(/[^A-Za-z0-9._-]+/g, '_')
        .replace(/^[^A-Za-z0-9]+/, '')
        .slice(0, 56) || 'c';
    let id = base;
    for (let n = 2; taken.includes(id); n++) id = base + '_' + n;
    return id;
  }
  const lineOf = (text, max) => {
    let out = text.replace(/\s+/g, ' ').trim();
    while (bytes(out) > max) out = out.slice(0, -1);
    return out;
  };
  // A comment starts with the name and goes on with the explanation: the first words are the name.
  const titleOf = comment => lineOf((comment || '').split(/[，,；;。:：\n]/)[0], 120);
  const NAMING =
      /(^|_)(id|no|code|num|number|year|month|phone|zip)$|编号|代码|编码|单号|工号|账号|(年度|年份|月份|期间|科目)$/i,
    NOT_A_SUM = /price|cost|rate|ratio|percent|avg|average|单价|成本|比率|比例|率$/i;
  // One column as it most likely is: a number that names something is a text, a price is not added up. The person changes what is wrong.
  function proposed(c, d) {
    const row = {
      id: idFrom(
        c.name,
        d.rows.map(r => r.id)
      ),
      label: titleOf(c.comment) || c.name,
      role: 'dimension',
      type: TYPES[c.family][0],
      source: c.name,
      nullable: c.nullable,
      filter: null,
      sort: null,
    };
    if (numeric(row.type)) {
      if (row.type === 'integer' && NAMING.test(c.name)) row.type = 'string';
      else {
        row.role = 'metric';
        row.aggregation = NOT_A_SUM.test(c.name) ? 'none' : 'sum';
        if (row.type === 'decimal') {
          const scale = /,\s*(\d+)\s*\)/.exec(c.type);
          row.scale = scale ? Math.min(18, Number(scale[1])) : 2;
        }
        if (d.definition.grouped) row.fold = 'sum';
      }
    }
    if (row.type === 'datetime') {
      row.cut_fraction = true;
      if (c.family === 'time') row.clock = 'local';
    }
    return row;
  }
  function add(d, c) {
    const row = proposed(c, d);
    if (row.role === 'dimension' && d.rows.filter(r => r.filter).length < MAX_FILTERS)
      row.filter = {operators: operatorsOf(row.type, row.nullable)};
    d.rows.push(row);
    inOrder(d);
    return row;
  }
  function inOrder(d) {
    d.rows = d.rows.filter(r => r.role !== 'metric').concat(d.rows.filter(r => r.role === 'metric'));
  }
  const knownRelation = d => (tables.get(d.integration) || []).find(v => sameRelation(v, d.definition.relation));
  function proposal(d) {
    const known = knownRelation(d),
      name = d.definition.relation.query || d.definition.relation.name;
    d.rows = [];
    for (const c of d.columns.filter(c => c.family !== 'other').slice(0, MAX_COLUMNS)) add(d, c);
    // People order by the figures and the dates first; a dataset has at most eight such columns.
    const rank = r => (r.role === 'metric' ? 0 : r.type === 'date' || r.type === 'datetime' ? 1 : 2);
    for (const r of d.rows
      .slice()
      .sort((a, b) => rank(a) - rank(b))
      .slice(0, MAX_SORTS))
      r.sort = {directions: ['asc', 'desc']};
    d.definition.scope = null;
    // A table people keep is the state it was confirmed in: the month of a budget is something to filter by, not the day it is read for.
    const day =
      known && known.as_of
        ? {name: known.as_of.column}
        : known && known.kind === 'file'
          ? undefined
          : d.columns.find(c => c.family === 'date');
    d.definition.as_of = day ? {column: day.name, match: 'on'} : null;
    if (day && familyOf(d, day.name) === 'time') d.definition.as_of.clock = 'local';
    if (!d.version) {
      if (!d.chosenID) d.definition.id = idFrom(name, []);
      if (!d.definition.name) d.definition.name = titleOf(known && known.comment) || name;
    }
  }

  // ---- the definition the page stands for ---------------------------------------------------------------------------------------------------
  function build(d) {
    const of = d.definition,
      out = {id: of.id.trim(), name: of.name.trim()};
    if (of.description.trim()) out.description = of.description.trim();
    out.relation = of.relation.query
      ? {query: of.relation.query}
      : {schema: of.relation.schema, name: of.relation.name};
    out.timezone = of.timezone.trim();
    if (of.scope) out.scope = of.scope;
    if (of.as_of) out.as_of = copy(of.as_of);
    if (of.grouped) out.grouped = true;
    if (of.max_rows) out.max_rows = Number(of.max_rows);
    out.columns = d.rows.map(r => {
      const c = {id: r.id.trim(), label: r.label.trim(), role: r.role, type: r.type};
      if (r.type === 'decimal' && r.scale) c.scale = r.scale;
      for (const key of ['currency', 'unit']) if (r[key] && r[key].trim()) c[key] = r[key].trim();
      if (r.nullable) c.nullable = true;
      if (r.role === 'metric' && r.aggregation) c.aggregation = r.aggregation;
      if (r.source) c.source = r.source;
      if (r.fold) c.fold = r.fold;
      if (r.clock) c.clock = r.clock;
      if (r.cut_fraction) c.cut_fraction = true;
      return c;
    });
    const named = (key, r) => Object.assign({}, copy(r[key]), {field: r.id.trim()});
    const filters = d.rows.filter(r => r.filter).map(r => named('filter', r)),
      sorts = d.rows.filter(r => r.sort).map(r => named('sort', r));
    if (filters.length) out.filters = filters;
    if (sorts.length) out.sorts = sorts;
    return out;
  }
  // What only the page can know is not decided yet; everything else is the server's to judge.
  function undecided(d) {
    if (!d.definition.relation) return [{path: 'relation', code: 'INVALID_RELATION'}];
    if (d.definition.scope === null) return [{path: 'scope', code: 'UNDECIDED'}];
    if (d.definition.max_rows && !/^[1-9][0-9]{0,6}$/.test(d.definition.max_rows))
      return [{path: 'max_rows', code: 'INVALID_MAX_ROWS'}];
    return [];
  }
  PROBLEMS.UNDECIDED = '请选择哪一列说明一行属于谁，或选“没有这样的列”';

  // ---- the page of one dataset ----------------------------------------------------------------------------------------------------------------
  function field(id, name, control, help) {
    const box = node('div', undefined, 'field'),
      label = node('label', name);
    label.htmlFor = control.id = id;
    box.append(label, control);
    if (help) {
      const h = node('p', help, 'help');
      h.id = id + '-help';
      control.setAttribute('aria-describedby', h.id);
      box.append(h);
    }
    return box;
  }
  function input(value, max, set) {
    const i = node('input');
    i.type = 'text';
    i.autocomplete = 'off';
    i.maxLength = max;
    i.value = value;
    i.addEventListener('input', () => {
      set(i.value);
      touched();
    });
    return i;
  }
  function options(pairs, value, set, name) {
    const s = node('select');
    if (name) s.setAttribute('aria-label', name);
    for (const [v, text] of pairs) {
      const o = node('option', text);
      o.value = v;
      s.append(o);
    }
    s.value = value;
    s.addEventListener('change', () => set(s.value));
    return s;
  }
  function select(id, name, pairs, value, set, help) {
    return field(id, name, options(pairs, value, set), help);
  }
  function check(id, text, on, set, hidden) {
    const box = node('label', undefined, 'report-check'),
      i = node('input');
    i.type = 'checkbox';
    i.id = id;
    i.checked = on;
    i.addEventListener('change', () => set(i.checked));
    if (hidden) i.setAttribute('aria-label', text);
    box.append(i);
    if (!hidden) box.append(document.createTextNode(text));
    return box;
  }
  let parts = 0;
  function part(title, lead) {
    const p = node('section', undefined, 'panel report-part'),
      head = node('div', undefined, 'panel-heading'),
      text = node('div'),
      h = node('h2', title);
    h.id = 'dataset-part-' + ++parts;
    p.setAttribute('aria-labelledby', h.id);
    text.append(h);
    if (lead) text.append(node('p', lead));
    head.append(text);
    p.append(head);
    return p;
  }
  const at = path => draft.problems.filter(p => p.path === path || p.path.startsWith(path + '.'));
  // What is wrong with a field, under it.
  function wrong(box, path, whole) {
    const found = at(path);
    if (!found.length) return box;
    box.append(node('p', found.map(v => said(v.code)).join('；'), 'report-wrong dataset-wrong'));
    if (!whole) box.querySelector('input, select').setAttribute('aria-invalid', 'true');
    return box;
  }
  function render(first) {
    const d = draft,
      active = !first && root.contains(document.activeElement) ? document.activeElement.id : '';
    parts = 0;
    const back = button('全部数据集', () => leave(), 'btn small ghost', 'left', 'dataset-back');
    root.replaceChildren(back);
    const title = d.version ? d.definition.name || d.definition.id : '新数据集';
    const marks = node('div', undefined, 'report-manage');
    if (d.version) {
      const published = d.release.published_versions.includes(d.version),
        badge = node('span', '版本 ' + d.version + (published ? ' · 已发布' : ' · 未发布'), 'badge neutral');
      badge.id = 'dataset-version';
      marks.append(badge);
    }
    const dirty = node('span', '有未保存的修改', 'badge warning');
    dirty.id = 'dataset-dirty';
    dirty.hidden = !d.dirty;
    marks.append(dirty);
    const top = heading(title, d.integration + (d.version ? ' · ' + d.definition.id : ''));
    if (d.version) verbatim(top.querySelector('h1'));
    top.append(marks);
    root.append(top, sourcePart());
    if (d.definition.relation && (d.columns || d.rows.length))
      root.append(identityPart(), scopePart(), columnPart(), actionPart());
    if (d.version) root.append(versionPart());
    const target = active && document.getElementById(active);
    if (target) target.focus();
    else if (first) root.querySelector('h1').focus({preventScroll: true});
  }
  function sourcePart() {
    const d = draft,
      kept = sourceOf(d.integration).files,
      p = part(
        '来源',
        kept
          ? '读的是数据表生效的版本：确认新的一版以后，下一次读取用的就是新的，数据集不用改。'
          : '平台只读取它，不写任何东西。需要几张表合起来，或需要换算时，请在来源里做好，例如数据库里的一个视图。'
      ),
      body = node('div', undefined, 'report-part-body'),
      list = tables.get(d.integration);
    if (list) {
      const pairs = [['', '请选择…']].concat(
        list.map((v, i) => [
          String(i),
          v.kind === 'file'
            ? lineOf(v.comment || v.query, 120) + '（' + v.query + '）'
            : relationName(v) +
              (v.kind === 'view'
                ? '（视图）'
                : v.kind === 'query'
                  ? '（查询）'
                  : v.kind === 'request'
                    ? '（接口）'
                    : '') +
              (v.comment ? ' · ' + lineOf(v.comment, 120) : ''),
        ])
      );
      let now = list.findIndex(v => sameRelation(v, d.definition.relation));
      if (now < 0 && d.definition.relation) {
        pairs.push(['now', relationName(d.definition.relation)]);
        now = 'now';
      }
      const box = select(
        'dataset-relation',
        kept ? '数据表' : '表、视图、查询或接口',
        pairs,
        now === -1 ? '' : String(now),
        v => {
          if (v === 'now') return;
          const chosen = v === '' ? null : list[Number(v)];
          d.definition.relation =
            chosen && (chosen.query ? {query: chosen.query} : {schema: chosen.schema, name: chosen.name});
          d.problems = [];
          d.preview = null;
          d.dirty = true;
          drafts.set(keyOf(d), d);
          d.columns = null;
          // A dataset that is saved keeps its columns: its new relation is often the same view under another name.
          if (!d.version) d.rows = [];
          render();
          if (chosen) readColumns(d, !d.version);
        }
      );
      body.append(wrong(box, 'relation'));
      if (!list.length)
        body.append(
          node(
            'p',
            kept
              ? '还没有生效的数据表：先给出一张，再请另一位建模者确认。'
              : '平台读不到任何表、视图或接口。请联系平台运营方。',
            'help'
          )
        );
    } else if (!d.unread) body.append(node('p', '正在读取来源的清单…', 'help'));
    if (d.unread) {
      const line = node('div', undefined, 'report-line');
      line.append(
        node('span', '来源没有答复：' + d.unread, 'report-wrong'),
        button(
          '重试',
          () => {
            d.unread = '';
            render();
            readTables(d);
            if (d.definition.relation) readColumns(d, !d.version && !d.rows.length);
          },
          'btn small'
        )
      );
      body.append(line);
    } else if (d.definition.relation && !d.columns) body.append(node('p', '正在读取列…', 'help'));
    const skipped = (d.columns || []).filter(c => c.family === 'other');
    if (skipped.length)
      body.append(
        node(
          'p',
          '这些列的类型平台不读：' +
            skipped.map(c => c.name + '（' + c.type + '）').join('、') +
            '。需要的话，请在视图里转成文本、日期或定点小数。',
          'help'
        )
      );
    p.append(body);
    return p;
  }
  function identityPart() {
    const d = draft,
      of = d.definition,
      p = part('名称'),
      grid = node('div', undefined, 'report-part-body report-identity');
    grid.append(
      wrong(
        field(
          'dataset-name',
          '名称',
          input(of.name, 120, v => (of.name = v)),
          '做报表的人按它选择数据集。'
        ),
        'name'
      ),
      wrong(
        field(
          'dataset-description',
          '说明（可不填）',
          input(of.description, 600, v => (of.description = v))
        ),
        'description'
      )
    );
    if (d.version) {
      const fixed = node('div', undefined, 'field');
      fixed.append(node('label', '标识'), node('p', of.id, 'report-fact'));
      grid.append(fixed);
    } else
      grid.append(
        wrong(
          field(
            'dataset-id',
            '标识',
            input(of.id, 64, v => {
              of.id = v;
              d.chosenID = true;
            }),
            '保存以后不能改，删除以后也不能再用。'
          ),
          'id'
        )
      );
    const zones = node('datalist');
    zones.id = 'dataset-zones';
    for (const z of ZONES) {
      const o = node('option');
      o.value = z;
      zones.append(o);
    }
    const zone = input(of.timezone, 64, v => (of.timezone = v));
    zone.setAttribute('list', zones.id);
    const box = field('dataset-timezone', '时区', zone, '日期按它划分，时间按它显示。');
    box.append(zones);
    grid.append(wrong(box, 'timezone'));
    // S29-C (ADR 0033 decision 10): how many rows one read may have.
    const most = input(of.max_rows ? String(of.max_rows) : '', 7, v => {
      const text = v.trim();
      if (text) of.max_rows = text;
      else delete of.max_rows;
    });
    most.inputMode = 'numeric';
    most.placeholder = '1000';
    grid.append(
      wrong(
        field(
          'dataset-max-rows',
          '一次最多读多少行',
          most,
          '不填是 1000 行。明细报表需要更多时填这里，最多 100000 行；超过 1000 行的结果按页显示，能下载 Excel，不能做 PDF、看板和单据。'
        ),
        'max_rows'
      )
    );
    p.append(grid);
    return p;
  }
  const sourceColumns = (d, families, now) => {
    const out = (d.columns || [])
      .filter(c => families.includes(c.family))
      .map(c => [c.name, c.name + (c.comment ? ' · ' + lineOf(c.comment, 90) : '')]);
    if (now && !out.some(([name]) => name === now)) out.push([now, now]);
    return out;
  };
  const familyOf = (d, name) => ((d.columns || []).find(c => c.name === name) || {}).family;
  function scopePart() {
    const d = draft,
      of = d.definition,
      p = part('谁能看到哪些行', '平台按这一列和账号权限里的公司名单，只读出每个人自己的行。'),
      grid = node('div', undefined, 'report-part-body report-identity');
    const NONE = '\u0000none',
      pairs = sourceColumns(d, ['string', 'integer'], of.scope);
    if (of.scope === null) pairs.unshift(['', '请选择…']);
    pairs.push([NONE, '没有这样的列（只有能读全部的人可用）']);
    grid.append(
      wrong(
        select(
          'dataset-scope',
          '一行属于谁（公司、仓库、门店或客户的代码）',
          pairs,
          of.scope === null ? '' : of.scope || NONE,
          v => {
            of.scope = v === '' ? null : v === NONE ? '' : v;
            touched(true);
          },
          '这一列没有值的行，只有能读全部的人看得到。'
        ),
        'scope'
      )
    );
    // A request that is asked for a day answers only for its own business date: there is nothing else to choose.
    const known = knownRelation(d),
      asked = known && known.as_of;
    let dates = [['', '没有：读到的是当时的状态，数据日期只能选今天']].concat(
      sourceColumns(d, ['date', 'time', 'instant'], of.as_of && of.as_of.column)
    );
    if (asked) dates = dates.filter(v => v[0] === asked.column || v[0] === (of.as_of ? of.as_of.column : ''));
    grid.append(
      wrong(
        select(
          'dataset-asof',
          '业务日期',
          dates,
          of.as_of ? of.as_of.column : '',
          v => {
            of.as_of = v ? {column: v, match: of.as_of ? of.as_of.match : 'on'} : null;
            if (v && familyOf(d, v) === 'time') of.as_of.clock = 'local';
            touched(true);
          },
          asked ? '这个接口就是按这一列取数的。' : undefined
        ),
        'as_of.column'
      )
    );
    if (of.as_of) {
      grid.append(
        wrong(
          select(
            'dataset-match',
            '报表选了数据日期以后，读',
            [
              ['on', '那一天的行'],
              ['up_to', '到那一天为止的行'],
            ].filter(v => !asked || !asked.match || v[0] === asked.match || v[0] === of.as_of.match),
            of.as_of.match,
            v => {
              of.as_of.match = v;
              touched(true);
            }
          ),
          'as_of.match'
        )
      );
      if (of.as_of.clock || familyOf(d, of.as_of.column) === 'time')
        grid.append(
          wrong(
            select('dataset-asof-clock', '业务日期的时间没有时区，它是', CLOCKS, of.as_of.clock || '', v => {
              if (v) of.as_of.clock = v;
              else delete of.as_of.clock;
              touched(true);
            }),
            'as_of.clock'
          )
        );
    }
    p.append(grid);
    return p;
  }
  const CLOCKS = [
    ['', '请选择…'],
    ['local', '数据集时区的钟点'],
    ['utc', 'UTC 的钟点'],
  ];
  function columnPart() {
    const d = draft,
      p = part('列', '从来源的名称、注释和类型推断而来，请逐列核对。维度用来分组和筛选，指标是要看的数。'),
      body = node('div', undefined, 'report-part-body');
    body.append(
      check('dataset-grouped', '按维度汇总：来源里维度相同的多行合成一行', !!d.definition.grouped, on => {
        d.definition.grouped = on;
        if (on) {
          for (const r of d.rows) if (r.role === 'metric') r.fold = numeric(r.type) ? 'sum' : undefined;
        } else {
          d.rows = d.rows.filter(r => r.fold !== 'count' || r.source);
          for (const r of d.rows) delete r.fold;
        }
        touched(true);
      })
    );
    const wrap = node('div', undefined, 'table-wrap'),
      table = node('table', undefined, 'tasks-table dataset-columns'),
      head = node('tr'),
      thead = node('thead'),
      rows = node('tbody');
    table.id = 'dataset-columns';
    for (const t of ['来源列', '名称', '用作', '类型', '筛选', '排序', '']) head.append(node('th', t));
    head.lastChild.append(node('span', '操作', 'sr-only'));
    thead.append(head);
    d.rows.forEach((r, i) => rows.append(...columnRows(d, r, i)));
    table.append(thead, rows);
    wrap.append(table);
    body.append(wrap);
    if (!d.rows.length) body.append(node('p', '还没有列。', 'help'));
    wrong(body, 'columns', true);
    wrong(body, 'filters', true);
    const spare = (d.columns || []).filter(c => c.family !== 'other' && !d.rows.some(r => r.source === c.name)),
      line = node('div', undefined, 'report-add');
    if (spare.length && d.rows.length < MAX_COLUMNS) {
      const chosen = options(
        spare.map(c => [c.name, c.name + (c.comment ? ' · ' + lineOf(c.comment, 90) : '')]),
        spare[0].name,
        () => {},
        '要添加的列'
      );
      chosen.id = 'dataset-add-column';
      line.append(
        chosen,
        button(
          '添加这一列',
          () => {
            add(
              d,
              spare.find(c => c.name === chosen.value)
            );
            touched(true);
          },
          'btn small',
          'plus',
          'dataset-add'
        )
      );
    }
    if (d.definition.grouped && d.rows.length < MAX_COLUMNS && !d.rows.some(r => r.fold === 'count' && !r.source))
      line.append(
        button(
          '添加行数',
          () => {
            const id = idFrom(
              'row_count',
              d.rows.map(r => r.id)
            );
            d.rows.push({
              id,
              label: '行数',
              role: 'metric',
              type: 'integer',
              fold: 'count',
              aggregation: 'sum',
              filter: null,
              sort: null,
            });
            touched(true);
          },
          'btn small',
          'plus',
          'dataset-add-count'
        )
      );
    if (line.childNodes.length) body.append(line);
    p.append(body);
    return p;
  }
  function columnRows(d, r, i) {
    const row = node('tr'),
      name = r.label || r.id,
      key = 'dataset-c' + i + '-',
      cell = (...of) => {
        const td = node('td');
        td.append(...of);
        row.append(td);
        return td;
      };
    row.dataset.column = r.id;
    const source = (d.columns || []).find(c => c.name === r.source),
      family = source ? source.family : '';
    const from = cell(node('code', r.source || '—'));
    if (source) {
      from.append(node('small', ' ' + FAMILIES[source.family]));
      from.title = source.type;
    } else if (r.source && d.columns) from.append(node('p', said('COLUMN_MISSING'), 'report-wrong dataset-wrong'));
    const label = input(r.label, 256, v => (r.label = v));
    label.id = key + 'label';
    label.setAttribute('aria-label', '名称：' + r.id);
    cell(label);
    const role = options(
      [
        ['dimension', '维度'],
        ['metric', '指标'],
      ],
      r.role,
      v => {
        r.role = v;
        delete r.fold;
        delete r.aggregation;
        if (v === 'metric') {
          r.aggregation = numeric(r.type) ? 'sum' : 'none';
          if (d.definition.grouped && numeric(r.type)) r.fold = 'sum';
        }
        inOrder(d);
        touched(true);
      },
      '用作：' + name
    );
    role.id = key + 'role';
    role.disabled = r.fold === 'count' && !r.source;
    cell(role);
    const kinds = (TYPES[family] || [r.type]).slice();
    if (!kinds.includes(r.type)) kinds.push(r.type);
    const type = options(
      kinds.map(t => [t, ports.types(t)]),
      r.type,
      v => {
        r.type = v;
        delete r.scale;
        if (v === 'decimal') r.scale = 2;
        if (r.role === 'metric' && !numeric(v)) r.aggregation = 'none';
        if (r.filter) r.filter = {operators: operatorsOf(v, r.nullable)};
        touched(true);
      },
      '类型：' + name
    );
    type.id = key + 'type';
    type.disabled = r.fold === 'count';
    cell(type);
    const filters = d.rows.filter(x => x.filter).length,
      sorts = d.rows.filter(x => x.sort).length;
    const filter = check(
      key + 'filter',
      '可筛选：' + name,
      !!r.filter,
      on => {
        r.filter = on ? {operators: operatorsOf(r.type, r.nullable)} : null;
        touched(true);
      },
      true
    );
    filter.firstChild.disabled = !r.filter && filters >= MAX_FILTERS;
    cell(filter);
    const sort = check(
      key + 'sort',
      '可排序：' + name,
      !!r.sort,
      on => {
        r.sort = on ? {directions: ['asc', 'desc']} : null;
        touched(true);
      },
      true
    );
    sort.firstChild.disabled = !r.sort && sorts >= MAX_SORTS;
    cell(sort);
    const move = step => {
      const to = i + step;
      [d.rows[i], d.rows[to]] = [d.rows[to], d.rows[i]];
      touched(true);
    };
    const up = quiet('up', '上移：' + name, () => move(-1), key + 'up'),
      down = quiet('down', '下移：' + name, () => move(1), key + 'down'),
      more = quiet(
        'settings',
        (r.open ? '收起设置：' : '更多设置：') + name,
        () => {
          r.open = !r.open;
          render();
        },
        key + 'more'
      ),
      remove = quiet(
        'trash',
        '去掉这一列：' + name,
        () => {
          d.rows.splice(i, 1);
          touched(true);
        },
        key + 'remove'
      );
    more.setAttribute('aria-expanded', String(!!r.open));
    up.disabled = !i || d.rows[i - 1].role !== r.role;
    down.disabled = i === d.rows.length - 1 || d.rows[i + 1].role !== r.role;
    const tools = node('div', undefined, 'dataset-tools');
    tools.append(up, down, more, remove);
    cell(tools);
    const out = [row],
      found = at('columns[' + i + ']');
    if (found.length) {
      const line = node('tr', undefined, 'dataset-detail dataset-wrong'),
        td = node('td');
      td.colSpan = 7;
      td.append(node('p', name + '：' + found.map(v => said(v.code)).join('；'), 'report-wrong'));
      line.append(td);
      out.push(line);
      row.classList.add('dataset-bad');
    }
    if (r.open || found.some(v => /\.(id|clock|cut_fraction|fold|aggregation|currency|unit)$/.test(v.path)))
      out.push(detailRow(d, r, key));
    return out;
  }
  function detailRow(d, r, key) {
    const line = node('tr', undefined, 'dataset-detail'),
      td = node('td'),
      grid = node('div', undefined, 'report-identity');
    td.colSpan = 7;
    grid.append(
      field(
        key + 'id',
        '标识',
        input(r.id, 64, v => (r.id = v)),
        '表格样式、报表和单据按它引用这一列；发布以后请不要改。'
      )
    );
    if (r.type === 'decimal')
      grid.append(
        select(
          key + 'scale',
          '小数位',
          Array.from({length: 19}, (_, n) => [String(n), String(n)]),
          String(r.scale || 0),
          v => {
            r.scale = Number(v);
            touched(true);
          },
          '来源里小数位更多的值会让读取停下，不会四舍五入。'
        )
      );
    if (r.role === 'metric' && numeric(r.type)) {
      grid.append(
        select(
          key + 'sum',
          '合计',
          [
            ['sum', '可以相加：有合计和小计'],
            ['none', '不能相加（单价、比率、某一时点的余额）'],
          ],
          r.aggregation === 'sum' ? 'sum' : 'none',
          v => {
            r.aggregation = v;
            touched(true);
          }
        )
      );
      if (d.definition.grouped && r.source)
        grid.append(
          select(
            key + 'fold',
            '同一组的多行',
            [
              ['sum', '求和'],
              ['count', '数有值的行'],
            ],
            r.fold || 'sum',
            v => {
              r.fold = v;
              if (v === 'count') {
                r.type = 'integer';
                r.nullable = false;
                delete r.scale;
              }
              touched(true);
            }
          )
        );
      grid.append(
        field(
          key + 'currency',
          '币种（可不填）',
          input(r.currency || '', 32, v => (r.currency = v))
        ),
        field(
          key + 'unit',
          '单位（可不填）',
          input(r.unit || '', 32, v => (r.unit = v))
        )
      );
    }
    if (r.type === 'datetime') {
      if (r.clock || familyOf(d, r.source) === 'time')
        grid.append(
          select(key + 'clock', '来源的时间没有时区，它是', CLOCKS, r.clock || '', v => {
            if (v) r.clock = v;
            else delete r.clock;
            touched(true);
          })
        );
      grid.append(
        check(key + 'cut', '舍去秒以下（不勾选时，带秒以下的值会让读取停下）', !!r.cut_fraction, on => {
          r.cut_fraction = on;
          touched(true);
        })
      );
    }
    if (r.fold !== 'count')
      grid.append(
        check(key + 'nullable', '可能没有值（不勾选时，没有值的行会让读取停下）', !!r.nullable, on => {
          r.nullable = on;
          if (r.filter) {
            const kept = r.filter.operators.filter(o => o !== 'null' && o !== 'not_null');
            r.filter.operators = on ? kept.concat('null', 'not_null') : kept;
          }
          touched(true);
        })
      );
    if (r.filter)
      grid.append(
        check(key + 'required', '每次读取都必须筛选这一列', !!r.filter.required, on => {
          if (on) r.filter.required = true;
          else delete r.filter.required;
          touched(true);
        })
      );
    td.append(grid);
    line.append(td);
    return line;
  }

  // ---- look, save ----------------------------------------------------------------------------------------------------------------------------
  let companies = null, // the select or the input of the preview
    day = null;
  function actionPart() {
    const d = draft,
      p = part('预览与保存', '预览按您自己的公司范围读最多 50 行，不留存。'),
      body = node('div', undefined, 'report-part-body'),
      line = node('div', undefined, 'report-line');
    const list = d.companies;
    if (list === undefined) {
      d.companies = null;
      ports.directory(d.integration).then(
        found => {
          d.companies = found && found.companies && found.companies.length ? found.companies : null;
          if (draft === d && d.companies) render();
        },
        () => {}
      );
    }
    companies = list
      ? options(
          list.map(c => [c.id, c.id === '*' || c.name === c.id ? c.name : c.name + '（' + c.id + '）']),
          d.company || list[0].id,
          v => (d.company = v)
        )
      : node('input');
    if (!list) {
      companies.type = 'text';
      companies.value = d.company || '';
      companies.addEventListener('input', () => (d.company = companies.value));
    }
    line.append(field('dataset-preview-company', '公司', companies));
    day = null;
    if (d.definition.as_of) {
      day = node('input');
      day.type = 'date';
      day.value = d.day || ports.today(d.definition.timezone);
      day.addEventListener('input', () => (d.day = day.value));
      line.append(field('dataset-preview-day', '数据日期', day));
    }
    const look = button('检查并预览', () => preview(), 'btn', 'eye', 'dataset-look');
    look.disabled = busy; // the companies may arrive while a check is under way
    line.append(look);
    body.append(line);
    const shown = node('div');
    shown.id = 'dataset-preview';
    shown.setAttribute('aria-live', 'polite');
    if (d.preview) renderPreview(shown, d);
    body.append(shown);
    p.append(body);
    const bar = node('div', undefined, 'query-actions report-actions'),
      note = node('span', '', 'help');
    note.id = 'dataset-note';
    note.setAttribute('role', 'status');
    if (d.problems.length) {
      note.textContent = '有 ' + d.problems.length + ' 处要改，已标在对应的位置。';
      note.classList.add('report-wrong');
    } else if (d.checked) note.textContent = d.checked;
    const buttons = node('div'),
      save = button(
        d.latest ? '保存为版本 ' + (d.latest + 1) : '保存',
        () => keep(),
        'btn primary',
        'save',
        'dataset-save'
      );
    save.disabled = busy || (d.version > 0 && !d.dirty && d.version === d.latest);
    buttons.append(save);
    bar.append(note, buttons);
    p.append(bar);
    return p;
  }
  // A refusal of the definition is shown where it belongs; true when it was one.
  function placed(d, error) {
    if (!error.problems) return false;
    d.problems = error.problems;
    d.preview = null;
    d.checked = '';
    if (draft === d) {
      render();
      root.querySelector('[aria-invalid="true"], .dataset-bad input')?.focus();
    }
    return true;
  }
  const refuse = problems => Object.assign(new Error('INVALID_REQUEST'), {status: 400, problems});
  async function work(d, fn) {
    if (busy) return;
    busy = true;
    for (const id of ['dataset-look', 'dataset-save'])
      if (document.getElementById(id)) document.getElementById(id).disabled = true;
    try {
      await fn();
    } catch (error) {
      if (!ports.stale(error) && !placed(d, error)) ports.notify('数据集：' + ports.message(error), 'error');
    } finally {
      busy = false;
      if (draft === d) render();
    }
  }
  function preview() {
    const d = draft;
    return work(d, async () => {
      d.problems = [];
      d.checked = '';
      if (undecided(d).length) throw refuse(undecided(d));
      const definition = build(d),
        found = await ports.call(pathOf(d.integration) + '/checks', {method: 'POST', body: {definition}});
      if (!found || !Array.isArray(found.problems)) throw refused();
      if (found.problems.length) {
        if (!window.reportingDatasetProblems.valid(found.problems)) throw refused();
        throw refuse(found.problems);
      }
      const company = companies.value.trim(),
        asOf = (day && day.value) || ports.today(definition.timezone);
      if (!company || !asOf) {
        ports.notify(day ? '预览需要一家公司和一个数据日期。' : '预览需要一家公司。', 'error');
        return;
      }
      const v = await ports.call(pathOf(d.integration) + '/previews', {
        method: 'POST',
        body: {definition, companies: [company], as_of: asOf},
      });
      if (!v || !Array.isArray(v.rows) || !Array.isArray(v.columns) || !v.columns.every(present.validColumn))
        throw refused();
      if (v.problem) {
        if (!window.reportingDatasetProblems.valid([v.problem])) throw refused();
        throw refuse([v.problem]);
      }
      if (!v.rows.every(row => Array.isArray(row) && row.length === v.columns.length)) throw refused();
      d.preview = {view: v, definition};
      d.checked = '定义与来源相符。';
    });
  }
  function renderPreview(box, d) {
    const {view, definition} = d.preview;
    if (!view.rows.length) {
      box.append(node('p', '这家公司在这个时点没有数据。定义与来源相符。', 'help'));
      return;
    }
    const metrics = definition.columns.filter(c => c.role === 'metric').map(c => ({id: c.id, version: '1'})),
      dimensions = definition.columns.filter(c => c.role !== 'metric').map(c => c.id);
    const wrap = node('div', undefined, 'table-wrap dataset-preview'),
      table = node('table');
    table.id = 'dataset-preview-table';
    table.setAttribute('aria-label', '预览');
    table.append(node('thead'), node('tbody'));
    wrap.append(table);
    wrap.tabIndex = 0;
    wrap.setAttribute('role', 'region');
    wrap.setAttribute('aria-label', '预览的行');
    ports.table(
      table,
      present.build(
        {columns: view.columns, rows: view.rows},
        {metrics, dimensions, timezone: definition.timezone},
        {schema_version: '1.0', columns: view.columns.map(c => ({id: c.id, align: numeric(c.type) ? 'right' : 'left'}))}
      )
    );
    box.append(
      wrap,
      node(
        'p',
        view.more ? '只显示前 ' + view.rows.length + ' 行，来源里还有。' : '共 ' + view.rows.length + ' 行。',
        'help'
      )
    );
  }
  function keep() {
    const d = draft;
    return work(d, async () => {
      d.problems = [];
      d.checked = '';
      if (undecided(d).length) throw refuse(undecided(d));
      const before = keyOf(d);
      let v;
      try {
        v = await ports.call(pathOf(d.integration) + '/datasets', {
          method: 'POST',
          body: {expected_version: d.latest, definition: build(d)},
        });
      } catch (error) {
        if (error.status !== 409 || error.code !== 'IDEMPOTENCY_CONFLICT') throw error;
        ports.notify(
          d.version
            ? '没有保存：别人已经保存了更新的版本。请记下您的修改，放弃后重新打开。'
            : '没有保存：这个标识已经用过（删除的数据集也算）。请换一个标识。',
          'error'
        );
        return;
      }
      if (!validVersion(v)) throw refused();
      drafts.delete(before);
      // The ID as it was saved: without the spaces somebody typed around it.
      d.definition.id = v.definition.id;
      Object.assign(d, {
        version: v.version,
        latest: v.version,
        savedByMe: v.saved_by_me,
        savedAt: v.saved_at,
        dirty: false,
      });
      d.release = d.release || {revision: 0, published_versions: [], history: []};
      ports.notify('已保存版本 ' + v.version + '。发布以后，做报表的人才能选到它。', 'success');
    });
  }

  // ---- versions, publication -----------------------------------------------------------------------------------------------------------------
  function versionPart() {
    const d = draft,
      p = part('版本与发布', '报表写明它用的是哪个版本，所以几个版本可以同时发布：改报表到新版本以后，再撤回旧的。'),
      body = node('div', undefined, 'report-part-body'),
      published = d.release.published_versions;
    const box = node('div');
    box.id = 'dataset-release';
    if (!published.includes(d.version)) {
      const line = node('div', undefined, 'report-line'),
        go = button(
          '发布版本 ' + d.version,
          () => ask('publish', d.version),
          'btn primary',
          'publish',
          'dataset-publish'
        );
      line.append(go);
      const why = d.savedByMe
        ? '这一版由您保存，要另一位建模者来发布。'
        : d.dirty
          ? '有未保存的修改：先保存或放弃。'
          : '';
      if (why) {
        go.disabled = true;
        const text = node('span', why, 'help');
        text.id = 'dataset-approval';
        line.append(text);
      }
      box.append(line);
    }
    if (d.asking) box.append(confirmation(d));
    body.append(box);
    const list = node('ul', undefined, 'dataset-versions');
    list.id = 'dataset-versions';
    for (let v = d.latest; v >= 1; v--) {
      const item = node('li'),
        isOut = published.includes(v);
      item.append(
        node('b', '版本 ' + v),
        node('span', isOut ? '已发布' : '未发布', 'pill ' + (isOut ? 'green' : 'neutral'))
      );
      if (v === d.version) item.append(node('span', '当前打开', 'pill blue'));
      else item.append(button('打开', () => other(v), 'btn small'));
      if (isOut) item.append(button('撤回', () => ask('withdraw', v), 'btn small ghost'));
      list.append(item);
    }
    body.append(list);
    if (d.release.history.length) {
      const past = node('details', undefined, 'dataset-history');
      past.append(node('summary', '发布记录'));
      const events = node('ul');
      for (const e of d.release.history.slice().reverse())
        events.append(
          node(
            'li',
            e.action === 'publish' ? when(e.at) + ' · 发布版本 ' + e.version : when(e.at) + ' · 撤回版本 ' + e.version
          )
        );
      past.append(events);
      body.append(past);
    }
    if (!published.length) {
      const line = node('div', undefined, 'report-line');
      line.append(button('删除数据集', () => ask('delete', 0), 'btn small ghost', 'trash', 'dataset-delete'));
      body.append(line);
    }
    p.append(body);
    return p;
  }
  function other(version) {
    if (draft.dirty) {
      ports.notify('有未保存的修改：先保存，或回到列表放弃修改，再打开另一个版本。', 'error');
      return;
    }
    show(draft.definition.id, version);
  }
  function ask(action, version) {
    draft.asking = {action, version};
    render();
    document.getElementById('dataset-confirm')?.focus();
  }
  // What it means is said where it is asked, before it is done.
  function confirmation(d) {
    const {action, version} = d.asking,
      box = node('div', undefined, 'dataset-ask');
    box.setAttribute('role', 'group');
    box.setAttribute('aria-label', '确认');
    box.append(
      node(
        'p',
        action === 'publish'
          ? '发布版本 ' +
              version +
              ' 以后，有这个产品权限的人都能用它做报表、看报表，各自只看到账号权限里的公司。请先确认“谁能看到哪些行”没有选错。'
          : action === 'withdraw'
            ? '撤回版本 ' +
              version +
              ' 以后，用它的报表不能再运行，已经生成的结果和文件也打不开；再次发布同一版本会恢复。'
            : '删除以后不能恢复，标识也不能再用。'
      )
    );
    const line = node('div', undefined, 'report-line');
    line.append(
      button(
        action === 'publish' ? '确认发布' : action === 'withdraw' ? '确认撤回' : '确认删除',
        () => (action === 'delete' ? remove() : release(action, version)),
        action === 'delete' ? 'btn danger' : 'btn primary', // what cannot be undone looks it
        undefined,
        'dataset-confirm'
      ),
      button('取消', () => {
        d.asking = null;
        render();
      })
    );
    box.append(line);
    return box;
  }
  async function release(action, version) {
    const d = draft,
      path = pathOf(d.integration) + '/datasets/' + encodeURIComponent(d.definition.id) + '/release';
    return work(d, async () => {
      d.asking = null;
      try {
        const v = await ports.call(path, {
          method: 'POST',
          body: {action, version, expected_revision: d.release.revision},
        });
        if (!validRelease(v)) throw refused();
        d.release = v;
        ports.changed(d.integration);
        ports.notify(
          action === 'publish'
            ? '版本 ' + version + ' 已发布：现在就能在自助查询里选到它。'
            : '版本 ' + version + ' 已撤回：下一次请求起不能再读它。',
          'success'
        );
      } catch (error) {
        if (error.code === 'APPROVAL_REQUIRED') return ports.notify('这一版由您保存，要另一位建模者来发布。', 'error');
        if (error.problems) {
          ports.notify('没有发布：来源现在与这个定义不相符，已标出不符的地方。', 'error');
          throw error;
        }
        if (error.status !== 409 || error.code !== 'IDEMPOTENCY_CONFLICT') throw error;
        const now = await ports.call(path);
        if (!validRelease(now)) throw refused();
        d.release = now;
        ports.notify('发布状态刚被别人改过，已重新读取。请核对后再试。', 'error');
      }
    });
  }
  function remove() {
    const d = draft;
    return work(d, async () => {
      d.asking = null;
      await ports.call(pathOf(d.integration) + '/datasets/' + encodeURIComponent(d.definition.id), {method: 'DELETE'});
      drafts.delete(keyOf(d));
      ports.notify('已删除数据集“' + d.definition.name + '”。', 'success');
      leave();
    });
  }

  const files = window.createReportingFiles({
    root,
    ports,
    node,
    verbatim,
    button,
    field,
    options,
    part,
    heading,
    when,
    words,
    whole,
    ID,
    refused,
    pathOf,
    said,
    leave,
    define: id => create({query: id}),
    released: integration => tables.delete(integration),
  });

  return {
    show() {
      if (draft) render(true);
      else if (files.opened()) files.back();
      else load();
    },
    clear() {
      reads++;
      files.clear();
      sources = listing = draft = null;
      product = '';
      busy = false;
      drafts.clear();
      tables.clear();
      root.replaceChildren();
    },
  };
};
