'use strict';
// The issue page (S09-G, ADR 0014 decision 12; ADR 0037): 出具单据 as a page of its own, in the console only (the embed page has no pages and
// keeps the document studio's dialog). Two steps and a register. First the document: every published template one may issue, one's own and the
// tenant's shared space (S12-C), of whatever dataset; picking one fetches the data it is of (ports.prepare), and where a person has more than
// one company they say which, since an official number is not to be given to the wrong one. Then the documents of that data, by name, to tick
// and issue (issue-batch.js; one or many is the same act, each with its own number). The register (出具记录) is the page's main table.
// The rules do not move: only a published version is issued (TEMPLATE_NOT_PUBLISHED), the number is the source product's, nothing is stored in
// the browser. The issue is an issuer's (S12-A2, ADR 0018): without the role the rail hides the page and the page, reached by its address,
// says so; the register stays readable.
//
// Ports (app.js): call(path, options, label) → the server's answer or a thrown, already notified error; snapshot() → the current frozen
// snapshot id or null; dataSummary() → the chip's summary or null; query() → the current query (integration_id, dataset) or null;
// prepare(binding) → whether the data of the dataset is there, fetched on the way; again() → the same data, fetched anew; datasets() → the
// datasets one may use, by title; issuance() → the server offers issuing; previews() → PDF rendering is on; issuer() → the session's roles
// allow the issue; issued(id, number, sha256) → one file, verified; preview(body, path); records → the register's checks and rows;
// steady, stale, message, job, notify, refresh, result, cancels; data(from) → the data drawer; open(page).
window.createReportingIssuePage = function (ports) {
  const $ = id => document.getElementById(id);
  const node = (tag, text, className) => {
    const n = document.createElement(tag);
    if (text !== undefined) n.textContent = text;
    if (className) n.className = className;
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
  const root = $('page-issue');
  if (!root) return null;
  const validID = id => typeof id === 'string' && /^[a-f0-9]{32}$/.test(id);
  const is2 = c => c && (c.schema_version === '2.0' || c.schema_version === '2.1');
  // The two template spaces (S12-C): one's own and the tenant's shared one, each with its routes and its word on a card.
  const spaces = [
    {space: '', word: '我的', pill: 'pill neutral'},
    {space: 'team', word: '团队', pill: 'pill blue'},
  ];
  const spaceOf = value => (value === 'team' ? 'team' : '');
  const spaceWord = space => spaces.find(s => s.space === space).word;
  const pathOf = (path, space) => window.reportingTemplateSpace.path(path, space);

  // ---- the page's regions -----------------------------------------------------------------------------------------------------------------
  const heading = node('div', undefined, 'page-heading');
  const titleBlock = node('div');
  titleBlock.append(
    node('h1', '出具单据'),
    node('p', '选好单据，勾上要出具的，生成带正式编号的 PDF。编号由业务系统给出。')
  );
  heading.append(titleBlock);

  const step = (n, text, help) => {
    const head = node('div', undefined, 'panel-heading'),
      block = node('div'),
      h2 = node('h2');
    h2.append(node('span', String(n), 'step-number'), node('span', text));
    block.append(h2);
    if (help) block.append(node('p', help));
    head.append(block);
    return head;
  };
  // 1. Which document.
  const first = node('article', undefined, 'panel');
  const formHead = step(1, '选单据');
  const refreshTemplates = button(
    '刷新',
    () => loadTemplates(),
    'btn ghost small',
    'refresh',
    'issue-templates-refresh'
  );
  formHead.append(refreshTemplates);
  const templates = node('div', undefined, 'issue-templates');
  templates.id = 'issue-templates';
  templates.setAttribute('role', 'radiogroup');
  templates.setAttribute('aria-label', '已发布模板');
  const templatesNote = node('p', '', 'help');
  templatesNote.id = 'issue-templates-note';
  first.append(formHead, templates, templatesNote);

  // 2. Which of them: the data it is of, and its documents.
  const second = node('article', undefined, 'panel');
  const context = node('div', undefined, 'issue-context');
  const contextText = node('span', '');
  contextText.id = 'issue-data-text';
  const contextButton = button('换公司或日期…', () => ports.data(contextButton), 'btn small', '', 'issue-data-open');
  const againButton = button('重新取数', () => ports.again(), 'btn ghost small', 'refresh', 'issue-data-again');
  const fetchButton = button('取数', () => fetchData(), 'btn primary small', '', 'issue-data-fetch');
  context.append(contextText, fetchButton, contextButton, againButton);
  const actionsNote = node('p', '', 'help issue-note');
  actionsNote.id = 'issue-note';
  actionsNote.setAttribute('role', 'status');
  const batch = window.createReportingIssueBatch({
    node,
    button,
    call: ports.steady,
    stale: ports.stale,
    message: ports.message,
    path: pathOf,
    check: ports.records.check,
    job: ports.job,
    reason: ports.records.reason,
    issues: () => ports.issuance() && ports.issuer(),
    previews: ports.previews,
    preview: (template, snapshot, row) =>
      ports.preview(
        {version: template.version, snapshot_id: snapshot, row_index: row},
        pathOf('/document-templates/' + template.id + '/previews', template.space)
      ),
    download: v => ports.issued(v.artifact_id, v.number, v.sha256),
    ask: (opener, words, then) => ask(opener, words, then),
    // A run began or ended: while it goes on, neither the document nor the data can be another one.
    turned: () => {
      for (const r of templates.querySelectorAll('input')) r.disabled = batch.running();
      renderActions();
    },
    after: label => {
      only = label;
      loadRecords();
      ports.refresh();
    },
  });
  second.append(step(2, '勾选要出具的'), context, actionsNote, batch.root);

  // The register: the page's main table.
  const register = node('article', undefined, 'panel');
  const registerHead = node('div', undefined, 'panel-heading');
  const registerTitle = node('div');
  registerTitle.append(
    node('h2', '出具记录'),
    node('p', '最近出具的 50 份，最新的在前。文件过了保留期会清除，记录一直在。')
  );
  const registerCount = node('span', '尚未读取', 'badge neutral');
  registerCount.id = 'issue-records-note';
  const registerRefresh = button(
    '刷新记录',
    () => loadRecords(),
    'btn ghost small',
    'refresh',
    'issue-records-refresh'
  );
  // S24-C: the register of one batch, and back to all of it.
  const registerAll = button(
    '显示全部记录',
    () => {
      only = '';
      loadRecords();
      registerRefresh.focus();
    },
    'btn ghost small',
    '',
    'issue-records-all'
  );
  registerAll.hidden = true;
  const registerTools = node('div', undefined, 'row');
  registerTools.append(registerCount, registerAll, registerRefresh);
  registerHead.append(registerTitle, registerTools);
  const registerEmpty = node('div', undefined, 'empty');
  registerEmpty.id = 'issue-records-empty';
  registerEmpty.append(node('b', '还没有出具过'), node('p', '出具的单据会按编号列在这里，可以再次下载。'));
  const registerWrap = node('div', undefined, 'table-wrap');
  registerWrap.id = 'issue-records-wrap';
  registerWrap.hidden = true;
  const table = node('table', undefined, 'tasks-table');
  const thead = node('thead');
  const headRow = node('tr');
  for (const h of ['编号', '状态', '出具时间', '单据', '行/分组', '页数', '操作']) headRow.append(node('th', h));
  thead.append(headRow);
  const tbody = node('tbody');
  tbody.id = 'issue-records-body';
  table.append(thead, tbody);
  registerWrap.append(table);
  const registerNote = node('p', '', 'help');
  registerNote.id = 'issue-void-where';
  registerNote.hidden = true;
  register.append(registerHead, registerEmpty, registerWrap, registerNote);

  root.append(heading, first, second, register);

  // ---- state --------------------------------------------------------------------------------------------------------------------------------
  let dialog = {open() {}, close() {}, isOpen: () => false},
    voidDialog = dialog,
    voiding = null, // the record the dialog of 作废 is about
    asking = false, // a cancellation is on its way
    only = '', // the batch the register shows, or '' for all of it
    reads = 0; // the latest reading of the register
  // A template is known by its space and id (an id is unique, the space names its routes).
  const keyOf = (space, id) => space + ':' + id;
  let list = [], // the published templates of every dataset, both spaces: {key, id, space, version, name, binding, dataset, config}
    picked = '', // the key of the picked template
    last = '', // the key a person picked last: it is picked again when the data was frozen anew
    preselect = null, // {id, space} the studio asked for, until the list has it
    loading = false,
    generation = 0, // the latest reading of the list: an earlier one that answers later is dropped
    loaded = false,
    fetching = false, // the data of the picked template is on its way
    names = new Map(), // template id → its name, for the register: every template one has, published or not
    recordsLoaded = false;
  const chosen = () => list.find(t => t.key === picked) || null;
  const wanted = t => !!preselect && t.id === preselect.id && t.space === preselect.space;
  // The data on show is the picked template's.
  const matches = t => {
    const q = ports.query();
    return (
      !!t &&
      !!q &&
      q.integration_id === t.binding.integration_id &&
      q.dataset.id === t.binding.dataset.id &&
      q.dataset.version === t.binding.dataset.version
    );
  };
  // Ready to issue: a picked template whose published version is known (its config decides row or group) and a snapshot of its data, a server
  // that issues and a session whose roles allow it.
  const ready = () =>
    !!chosen() && !!chosen().config && matches(chosen()) && !!ports.snapshot() && ports.issuance() && ports.issuer();

  // ---- rendering ----------------------------------------------------------------------------------------------------------------------------
  function renderTemplates() {
    templates.replaceChildren();
    if (loading && !list.length) {
      templatesNote.textContent = '正在读取…';
      return;
    }
    if (!list.length) {
      templatesNote.textContent = '还没有可以出具的单据。先在“单据模板”里做好一张并发布。';
      return;
    }
    for (const t of list) {
      const label = node('label', undefined, 'issue-template');
      const radio = node('input');
      radio.type = 'radio';
      radio.name = 'issue-template';
      radio.value = t.id;
      radio.dataset.space = t.space;
      radio.checked = t.key === picked;
      radio.disabled = batch.running();
      radio.addEventListener('change', () => {
        picked = last = t.key;
        render();
        loadPicked();
        fetchData();
      });
      const text = node('span', undefined, 'issue-template-text');
      text.append(node('b', t.name || '未命名模板'), node('small', t.dataset));
      // The space the template is in (S12-C): its word, and the title says what that means for the issue.
      const space = node('span', spaceWord(t.space), spaces.find(s => s.space === t.space).pill);
      space.title = t.space === 'team' ? '团队共用的模板' : '您自己的模板';
      label.title = '已发布 v' + t.version;
      label.append(radio, text, space);
      templates.append(label);
    }
    templatesNote.textContent = '';
  }
  function renderActions() {
    const t = chosen(),
      s = ports.dataSummary(),
      here = matches(t) && !!ports.snapshot();
    context.hidden = !t || !ports.issuer() || !ports.issuance();
    contextText.textContent = here && s ? s.text : '';
    contextText.hidden = !here;
    fetchButton.hidden = here || fetching;
    contextButton.hidden = againButton.hidden = !here;
    contextButton.disabled = againButton.disabled = batch.running();
    actionsNote.textContent = !ports.issuer()
      ? '您还没有出具单据的权限，请联系平台运营方开通；出具记录仍可查看。'
      : !ports.issuance()
        ? '这里没有启用正式出具（需要 PDF 和业务系统的支持）。'
        : !t
          ? '先在上面选一张单据。'
          : t.failed
            ? '没有读到这张单据，请按上面的“刷新”再试。'
            : fetching || (here && !t.config)
              ? '正在取数…'
              : here
                ? ''
                : '还没有这张单据的数据。';
    actionsNote.hidden = !actionsNote.textContent;
  }
  function render() {
    renderTemplates();
    renderActions();
    batch.follow(picked, ports.snapshot());
    const result = ready() && !root.hidden && ports.result();
    if (result) {
      const t = chosen(),
        s = ports.dataSummary();
      batch.open(t, !byGroup(t.config), ports.snapshot(), {...result, words: s ? s.text : ''});
    }
  }
  // The data of the picked template, fetched on the way.
  async function fetchData() {
    const t = chosen();
    if (!t || fetching || !ports.issuer() || !ports.issuance()) return;
    fetching = true;
    render();
    try {
      await ports.prepare(t.binding);
    } finally {
      fetching = false;
      render();
    }
    // Another one was picked meanwhile.
    if (chosen() && chosen() !== t) fetchData();
  }

  // ---- the published templates, in both spaces ------------------------------------------------------------------------------------------
  function loadTemplates() {
    const reading = ++generation;
    loading = true;
    render();
    Promise.all([
      ports.datasets(),
      ...spaces.map(s => ports.call(pathOf('/document-templates', s.space), undefined, '已发布模板')),
    ])
      .then(([sets, ...listings]) => {
        if (reading !== generation) return;
        const own = [],
          titles = new Map(sets.map(d => [d.integration_id + '@' + d.dataset.id + '@' + d.dataset.version, d.title]));
        names = new Map();
        listings.forEach((entries, i) => {
          if (!Array.isArray(entries) || entries.length > 1000) throw Error('无法验证模板列表。');
          for (const e of entries) {
            if (!e || !validID(e.id)) continue;
            if (typeof e.name === 'string' && e.name) names.set(e.id, e.name);
            if (
              Number.isSafeInteger(e.published_version) &&
              e.published_version >= 1 &&
              e.binding &&
              e.binding.dataset &&
              typeof e.binding.integration_id === 'string'
            )
              own.push({entry: e, space: spaces[i].space});
          }
        });
        // The listing names each template, its latest version's name and its published version; the published version itself is read
        // when a template is picked (loadPicked), since it decides whether the issue is by row or by group.
        list = own.map(({entry, space}) => ({
          key: keyOf(space, entry.id),
          id: entry.id,
          space,
          version: entry.published_version,
          name: typeof entry.name === 'string' ? entry.name : '',
          binding: entry.binding,
          dataset:
            titles.get(
              entry.binding.integration_id + '@' + entry.binding.dataset.id + '@' + entry.binding.dataset.version
            ) || entry.binding.dataset.id,
          config: null,
        }));
        loaded = true;
        const asked = list.find(wanted),
          here = ports.snapshot() ? list.filter(matches) : [];
        if (asked) picked = last = asked.key;
        else if (!list.some(t => t.key === picked))
          // The one a person had, or the only one of the data that is here already.
          picked = list.some(t => t.key === last) ? last : here.length === 1 ? here[0].key : '';
        preselect = null;
        loadPicked();
        if (asked) fetchData();
        loadRecords();
      })
      .catch(error => {
        if (reading === generation && (!error || !error.stale)) {
          list = [];
          picked = '';
        }
      })
      .finally(() => {
        if (reading !== generation) return;
        loading = false;
        render();
      });
  }

  // The published version of the picked template: what will be issued (its name and whether it is banded), read once per template
  // through the routes of its space.
  function loadPicked() {
    const t = chosen();
    if (!t || t.config || t.loading) return;
    t.loading = true;
    t.failed = false;
    ports
      .call(pathOf('/document-templates/' + t.id + '/published', t.space), undefined, '已发布模板')
      .then(v => {
        if (!list.includes(t)) return;
        if (!v || v.id !== t.id || !Number.isSafeInteger(v.version) || v.version !== t.version || !v.config)
          throw Error('无法验证已发布模板。');
        t.config = v.config;
        if (typeof v.config.name === 'string' && v.config.name) t.name = v.config.name;
      })
      .catch(() => {
        t.failed = true;
      })
      .finally(() => {
        t.loading = false;
        render();
      });
  }

  // ---- the register ----------------------------------------------------------------------------------------------------------------------
  function showRecords(pages) {
    const values = pages.flat();
    try {
      for (const page of pages) ports.records.check(page);
    } catch (e) {
      registerNote.hidden = true;
      tbody.replaceChildren();
      registerWrap.hidden = true;
      registerEmpty.hidden = false;
      registerEmpty.replaceChildren(node('b', '出具记录无法验证'), node('p', e.message));
      registerCount.textContent = '无法验证';
      return;
    }
    // A batch of one is a document like any other.
    together = new Set(values.map(v => v.batch).filter((b, i, all) => b && all.indexOf(b) !== i));
    ports.records.rows(tbody, values, v => ports.issued(v.artifact_id, v.number, v.sha256), {
      more,
      name: v => names.get(v.template_id),
    });
    registerWrap.hidden = !values.length;
    registerEmpty.hidden = !!values.length;
    registerEmpty.replaceChildren(node('b', '还没有出具过'), node('p', '出具的单据会按编号列在这里，可以再次下载。'));
    registerCount.textContent = only ? '这一批 ' + values.length + ' 条' : values.length + ' 条';
    registerAll.hidden = !only;
    // Where a document is cancelled when its product cannot be asked from here.
    registerNote.hidden = !ports.issuer() || !values.some(v => standing(v) && !ports.cancels(v.integration_id));
    registerNote.textContent = '有的记录没有“作废…”：它们的业务系统不能从这里申请作废，请到业务系统里办理。';
    recordsLoaded = true;
  }
  let together = new Set();
  const standing = v => v.state === 'succeeded' && !v.cancellation;
  // What else may be done with a record: the batch it is of, and its cancellation.
  function more(v) {
    const nodes = [];
    if (v.batch && v.batch !== only && together.has(v.batch))
      nodes.push(
        button(
          '看这一批',
          () => {
            only = v.batch;
            loadRecords();
            registerAll.hidden = false;
            registerAll.focus();
          },
          'button quiet'
        )
      );
    if (standing(v) && ports.issuer() && ports.cancels(v.integration_id)) {
      const b = button('作废…', () => openVoid(v, b), 'button danger');
      b.setAttribute('aria-label', '作废 No. ' + v.number);
      nodes.push(b);
    }
    return nodes;
  }
  function loadRecords() {
    const mine = ++reads,
      label = only;
    // A batch is shown whole: five pages at most, since a label has five hundred issues at most.
    const read = async () => {
      const pages = [];
      let before = '';
      do {
        const page = await ports.call(
          label ? '/issues?batch=' + label + '&limit=100' + (before && '&before=' + before) : '/issues?limit=50',
          undefined,
          '出具记录'
        );
        pages.push(page);
        before = label && Array.isArray(page) && page.length === 100 && page[99] ? page[99].issue_id : '';
      } while (validID(before) && pages.length < 5);
      return pages;
    };
    read()
      .then(pages => {
        if (mine === reads) showRecords(pages);
      })
      .catch(() => {});
  }

  // ---- the cancellation of a document (S24-C) ----------------------------------------------------------------------------------------------
  // The source product decides; the page asks, says what it answered, and shows the register's record. Asked again after a lost answer, the
  // product answers what it did, so that nothing is cancelled twice.
  const voidReason = $('issue-void-reason'),
    voidNote = $('issue-void-note'),
    voidButton = $('issue-void-confirm');
  const voidSays = (text, bad) => {
    voidNote.textContent = text;
    voidNote.classList.toggle('report-wrong', !!bad);
  };
  function openVoid(v, from) {
    if (asking) return ports.notify('上一份单据的作废申请还没有答复，请稍等。');
    voiding = v;
    voidReason.value = '';
    voidSays('', false);
    const dl = $('issue-void-summary');
    dl.replaceChildren();
    for (const [k, text] of [
      ['编号', 'No. ' + v.number],
      ['模板', (names.get(v.template_id) || v.template_id) + ' · 版本 ' + v.template_version],
      ['单据', v.group ? '分组 ' + window.reportingIssueGroup.text(v.group) : '第 ' + (v.row_index + 1) + ' 行'],
      ['出具时间（UTC）', v.issued_at],
    ])
      dl.append(node('dt', k), node('dd', text));
    voidDialog.open(from);
  }
  function voidRefusal(error) {
    if (error.code === 'AUDIT_UNAVAILABLE' || error.code === 'AUTHORITY_UNAVAILABLE' || !error.status)
      return '没有得到确认，这份单据可能已经在业务系统里作废。请稍后再点一次“申请作废”：会先核对，不会重复作废。';
    if (error.status === 403 && error.code === 'AUTH_SCOPE_DENIED')
      return '业务系统不同意作废：您在业务系统里可能没有作废的权限，或者它的规则不允许（例如已经结账）。';
    if (error.code === 'IDEMPOTENCY_CONFLICT')
      return '业务系统里没有这份已确认的单据，不能作废。请联系管理员核对编号。';
    if (error.status === 422) return '这个业务系统不能从这里申请作废，请到业务系统里办理。';
    if (error.status === 400) return '作废理由写成一行文字，1 到 200 个字。';
    return ports.message(error);
  }
  $('issue-void-form').addEventListener('submit', async e => {
    e.preventDefault();
    const v = voiding,
      reason = voidReason.value.trim();
    if (!v || asking) return;
    if (!reason) {
      voidSays('请写明作废理由。', true);
      return voidReason.focus();
    }
    asking = voidButton.disabled = true;
    voidSays('正在向业务系统申请…', false);
    let failed = '';
    try {
      const view = await ports.steady('/issues/' + v.issue_id + '/cancellation', {method: 'POST', body: {reason}});
      ports.records.check([view]);
      if (view.issue_id !== v.issue_id || !view.cancellation) throw Error('unverified');
    } catch (error) {
      if (ports.stale(error)) return;
      failed = voidRefusal(error);
    } finally {
      asking = voidButton.disabled = false;
    }
    // The dialog may have been closed, or be about another document by now.
    const here = voiding === v && voidDialog.isOpen();
    if (failed) {
      if (here) voidSays(failed, true);
      else ports.notify('No. ' + v.number + ' 的作废申请：' + failed, 'error');
      return;
    }
    if (here) {
      voiding = null;
      voidDialog.close();
      registerRefresh.focus();
    }
    ports.notify('No. ' + v.number + ' 已作废，文件不再提供下载。');
    batch.voided(v.issue_id);
    loadRecords();
    ports.refresh();
  });

  // ---- the issue ------------------------------------------------------------------------------------------------------------------------------
  // The confirmation before anything is issued, for one document and for many (S24-C): what it says, and what happens after the yes.
  let agreed = null;
  function ask(opener, words, then) {
    agreed = then;
    $('issue-confirm-lead').textContent = words.lead;
    const dl = $('issue-summary');
    dl.replaceChildren();
    for (const [k, v] of words.rows) dl.append(node('dt', k), node('dd', v));
    $('issue-confirm-note').textContent = words.note;
    $('issue-confirm').textContent = words.action;
    dialog.open(opener);
  }
  $('issue-confirm').addEventListener('click', () => {
    if (!agreed) return;
    const then = agreed;
    agreed = null;
    dialog.close();
    then();
  });
  // A 2.x template is issued for the row group that holds the row (S03-K), as the studio does; a form without group fields by row.
  const byGroup = c => is2(c) && !(!c.bands.detail && !c.group);
  return {
    // The shell's 出具前确认 drawer, once the shell has made it.
    dialog(d, v) {
      dialog = d;
      voidDialog = v;
    },
    // Told when the page opens, with the template to preselect ({id, space}) when the studio led here: the context is drawn, the
    // templates read for the current dataset, the register read once.
    show(detail) {
      if (detail && validID(detail.id)) preselect = {id: detail.id, space: spaceOf(detail.space)};
      render();
      if (!loaded) loadTemplates();
      else if (preselect) {
        const asked = list.find(wanted);
        if (asked) {
          picked = last = asked.key;
          preselect = null;
          loadPicked();
          fetchData();
        } else loadTemplates();
        render();
      } else loadTemplates();
      if (!recordsLoaded) loadRecords();
    },
    // Told when the data context changed (a query, a snapshot, a cleared result): the page follows it when it is on screen.
    sync() {
      if (!root.hidden) render();
    },
    // After an issue finished: the register is the page's record of it.
    issued: () => loadRecords(),
    clear() {
      generation++;
      list = [];
      picked = last = '';
      preselect = null;
      loaded = fetching = false;
      names = new Map();
      loading = false;
      recordsLoaded = false;
      agreed = voiding = null;
      asking = voidButton.disabled = false;
      only = '';
      reads++;
      batch.clear();
      tbody.replaceChildren();
      registerNote.hidden = registerAll.hidden = true;
      registerWrap.hidden = true;
      registerEmpty.hidden = false;
      registerCount.textContent = '尚未读取';
      render();
    },
  };
};
