'use strict';
(function () {
  const base = '/api/reporting/v1';
  const EVERY_COMPANY = '*'; // alone in a binding's list of companies
  // Embed mode (S03-N, ADR 0006, docs/EMBEDDING.md): the page served under /embed/ runs this same script for one view, with no token form. The
  // access token arrives from the parent page by postMessage (embed.js) and lives in state.token like the console's: in memory only, and sent only
  // as the Bearer header of requests to this origin.
  const embedded = location.pathname.startsWith('/embed/');
  let embed = null,
    embedRequest = null;
  const $ = id => document.getElementById(id);
  const pages = {
    reports: '报表',
    workspace: '自助查询',
    boards: '看板',
    dashboard: '看板',
    library: '单据模板',
    documents: '模板设计器',
    labels: '标签',
    fills: '填写单据',
    issue: '出具单据',
    tasks: '任务与下载',
    schedules: '定时报表',
    datasets: '数据集',
    audit: '操作记录',
    admin: '连接与权限',
    system: '系统状态',
  };
  let issuePage = null; // the issue page (issue.js, S09-G): the console only
  let reports = null; // the reports (reports.js, S28-C): the console's first page
  let datasets = null; // the datasets of the products the platform reads itself (datasets.js, S31-C): the console only
  let labels = null; // the labels that PHI prints (labels.js, L2): the console only
  let fills = null; // the documents that are filled in by hand (fills.js, ADR 0041): the console only
  let fillOpen = () => false; // whether the designer has a template on it that people fill in
  // The shell's wordmark names the page (S06-C) in the page's own words (S09-C, ADR 0014 decision 7); the studios and the centre carry
  // their own wordmarks, hidden inside the console.
  let board = null;
  const state = {
    token: '',
    epoch: 0,
    view: 0,
    catalogOperation: 0,
    catalogLoading: false,
    pageLimit: '25',
    session: null,
    capabilities: null,
    product: '',
    datasets: [],
    catalogs: new Map(),
    companies: new Map(), // S09-D: each product's verified company directory, asked once per product and session (ADR 0015)
    roles: null,
    audit: {events: [], more: '', scope: '', names: new Map()},
    schedules: {list: [], loaded: false, off: false, runsOf: '', runs: []},
    admin: null,
    connections: new Map(),
    jobs: new Map(),
    jobsFilter: {kind: '', state: ''},
    jobsMore: '',
    controllers: new Set(),
    releaseView: null,
    savedLayout: null,
    layoutLatest: 0,
    layout: null,
    layoutInvalid: '',
    snapshot: null,
    query: null,
    page: 0,
    cursor: '',
    lastResult: null,
    pending: null,
    busy: 0,
    starting: false,
    resource: null,
    opened: false,
  };
  const dashboard = window.createReportingDashboard({
    active: () => !!state.session && !!state.lastResult && !state.catalogLoading && !state.busy,
    changed: () => {
      if (board) board.sync();
    },
    named: dataset => datasetName(dataset),
    // S30-D: the groups of a chart are asked for beside the page, which goes on.
    call: async (path, options) => {
      const m = always();
      const value = await request(path, options);
      if (!current(m)) throw new Stale();
      return value;
    },
    stale: error => error instanceof Stale,
    message: error => errorMessage(error),
    // conflict (S09-F): told when a publish was refused because the release state had changed, so the studio's 发布前确认 can offer 重试.
    exchange: (path, options, apply, label, conflict) =>
      perform(
        async m => {
          let value;
          try {
            value = await request(path, options);
          } catch (error) {
            if (conflict && releaseConflict(error) && current(m)) setTimeout(conflict, 0);
            throw error;
          }
          if (!current(m)) throw new Stale();
          apply(value);
        },
        {
          label: label,
          uncertain: '操作结果尚未确认，保存操作请刷新看板列表；发布操作请打开“历史”核对当前发布。',
          conflict: conflict ? releaseConflictText : undefined,
        }
      ),
  });
  // A preview is to be looked at: it opens beside the console, in the browser's own reader. Where the browser does not let a page open one
  // (or in a product's page, which is not ours to leave), it is a file as before.
  function saveFile(url, name) {
    const link = node('a');
    link.href = url;
    link.download = name;
    document.body.append(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
  // A PDF in a tab of its own, or saved where the browser gives none (and in the embed page). It answers whether the tab is there.
  function openPDF(bytes, name) {
    const url = URL.createObjectURL(new Blob([bytes], {type: 'application/pdf'}));
    let beside = null;
    if (!embedded)
      try {
        beside = window.open(url, '_blank');
      } catch (error) {
        beside = null;
      }
    if (beside) setTimeout(() => URL.revokeObjectURL(url), 60000);
    else saveFile(url, name);
    return !!beside;
  }
  function showPreview(bytes, name) {
    notify(openPDF(bytes, name) ? '预览已在新标签页打开。' : 'PDF 预览已开始下载。', 'success');
  }
  const documentsPorts = {
    named: dataset => datasetName(dataset),
    // The studio's crumb, wordmark and rail go to the template centre (S06-B part 3); the embed page has no centre and keeps the template chooser.
    ...(embedded ? {} : {library: () => openPage('library')}),
    // S09-G: the ribbon's 正式出具 leads to the issue page with the open template preselected, in its space (the console only; the embed keeps
    // the dialog). It answers whether it did: without the page (the embed, or a page removed) the studio keeps its dialog.
    ...(embedded
      ? {}
      : {
          issuePage: (id, space) => {
            if (!issuePage || !$('page-issue')) return false;
            openPage('issue', {id, space});
            return true;
          },
          // The published version of a template that people fill in, on the page where they do.
          fill: (id, space) => openPage('fills', {id, space}),
        }),
    // Private images (schema 2.1): an upload like a background's; the listing and the bytes of an image are read in the background (no busy state, no notice: the canvas shows a labelled box until they arrive).
    uploadImage: (file, binding, apply) =>
      perform(
        async m => {
          if (file.size < 1 || file.size > 524288) throw Error('图片超过512KiB。');
          const bytes = new Uint8Array(await file.arrayBuffer());
          if (!current(m)) throw new Stale();
          if (bytes.length !== file.size) throw Error('文件读取长度不一致。');
          let raw = '';
          for (const b of bytes) raw += String.fromCharCode(b);
          let value;
          try {
            value = await request('/document-images', {method: 'POST', body: {binding, image: btoa(raw)}});
          } catch (error) {
            if (error && error.status === 400) error.code = 'IMAGE_INVALID';
            if (error && error.status === 413) error.code = 'IMAGE_LIMIT';
            if (error && error.status === 422) error.code = 'IMAGE_REFUSED';
            throw error;
          }
          if (!current(m)) throw new Stale();
          apply(value);
        },
        {label: '图片上传', uncertain: '上传结果未确认；请刷新图片列表核对，勿直接重复上传。'}
      ),
    background: (path, apply, failed) => {
      if (!state.session) return false;
      const m = mark();
      request(path)
        .then(value => {
          if (current(m)) apply(value);
        })
        .catch(error => {
          if (!(error instanceof Stale) && current(m)) failed(error);
        });
      return true;
    },
    fetchImage: (known, apply) => {
      // A picture of the team's comes without a word of its format: its first bytes say it.
      const team = known.space === 'team',
        media = {png: 'image/png', jpeg: 'image/jpeg'}[known.format] || (team ? 'image/' : '');
      if (!state.session || !media || !isID(known.id)) return false;
      const m = mark();
      request('/document-images/' + known.id + '/content' + (team ? '?space=team' : ''), {binary: media})
        .then(async bytes => {
          if (!current(m)) return;
          const actual = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', bytes)))
            .map(b => b.toString(16).padStart(2, '0'))
            .join('');
          if (!current(m)) return;
          if (actual !== known.sha256) {
            apply(null);
            return;
          }
          let raw = '';
          for (const b of bytes) raw += String.fromCharCode(b);
          apply('data:' + (team ? (bytes[0] === 0x89 ? 'image/png' : 'image/jpeg') : media) + ';base64,' + btoa(raw));
        })
        .catch(() => {
          if (current(m)) apply(null);
        });
      return true;
    },
    upload: (file, binding, apply) =>
      perform(
        async m => {
          if (file.size < 1 || file.size > 524288) throw Error('PNG超过512KiB。');
          const bytes = new Uint8Array(await file.arrayBuffer());
          if (!current(m)) throw new Stale();
          if (bytes.length !== file.size) throw Error('文件读取长度不一致。');
          let raw = '';
          for (const b of bytes) raw += String.fromCharCode(b);
          const value = await request('/document-backgrounds', {method: 'POST', body: {binding, png: btoa(raw)}});
          if (!current(m)) throw new Stale();
          apply(value);
        },
        {label: '底稿上传', uncertain: '上传结果未确认；请刷新底稿列表核对，勿直接重复上传。'}
      ),
    active: () => !!state.session && (!!state.lastResult || fillOpen()) && !state.catalogLoading && !state.busy,
    previews: () =>
      !!state.capabilities && Array.isArray(state.capabilities.formats) && state.capabilities.formats.includes('pdf'),
    issuance: () =>
      !!state.capabilities &&
      Array.isArray(state.capabilities.formats) &&
      state.capabilities.formats.includes('pdf') &&
      state.capabilities.issuance === true,
    snapshot: () => state.snapshot,
    // then: told when the issue finished (S09-G: the page's register follows); space: the template's space when it is not the one the console
    // works in (S09-G lists both spaces' published templates; the studio issues in its own).
    issue: (body, banded, then, space) =>
      perform(
        async m => {
          await createIssue(m, body, banded === true, space);
          if (then && current(m)) then();
        },
        {
          label: '正式出具',
          snapshot: body.snapshot_id,
          uncertain: '没有等到答复，还不知道是否已经出具。请先刷新出具记录核对，不要直接再出具一次。',
        }
      ),
    issued: (id, number, sha256) =>
      perform(m => download(id, m, 'pdf', issuedName(number), sha256), {label: '出具下载'}),
    // conflict (S09-F): told when a publish was refused because the release state had changed, so the studio's 发布前确认 can offer 重试.
    exchange: (path, options, apply, label, conflict) =>
      perform(
        async m => {
          let value;
          try {
            value = await request(path, options);
          } catch (error) {
            if (conflict && releaseConflict(error) && current(m)) setTimeout(conflict, 0);
            throw error;
          }
          if (!current(m)) throw new Stale();
          apply(value);
          if (embedded) announce(path, options, value);
        },
        {
          label,
          uncertain: '写入结果未确认；保存请刷新模板列表，发布请打开“历史”核对当前发布。',
          conflict: conflict ? releaseConflictText : undefined,
        }
      ),
    check: (body, apply) =>
      perform(
        async m => {
          let value;
          try {
            value = await request('/document-checks', {method: 'POST', body});
          } catch (error) {
            if (error && error.status === 404 && error.code === 'REQUEST_FAILED') {
              error.status = 0;
              error.code = 'CHECK_UNAVAILABLE';
            }
            if (error && error.status === 422) error.code = 'CHECK_UNSUPPORTED';
            throw error;
          }
          if (!current(m)) throw new Stale();
          apply(value);
        },
        {label: '样本检查', snapshot: body.snapshot_id}
      ),
    download: (body, path = '/document-previews', onRefusal) =>
      perform(
        async m => {
          let bytes;
          try {
            bytes = await request(path, {method: 'POST', body, binary: 'application/pdf'});
          } catch (error) {
            if (error && error.status === 422 && error.code === 'UNSUPPORTED_COMBINATION') {
              error.code = 'DOCUMENT_LAYOUT';
              if (error.detail && current(m) && onRefusal) onRefusal(error.detail);
            }
            throw error;
          }
          if (!current(m)) throw new Stale();
          if (String.fromCharCode(...bytes.subarray(0, 5)) !== '%PDF-') throw new Failure(409, 'INTEGRITY_FAILURE');
          documents.pdfPages(pdfPageCount(bytes));
          showPreview(bytes, 'document-preview.pdf');
        },
        {label: 'PDF预览', snapshot: body.snapshot_id, uncertain: '预览生成结果未确认；可重新生成，不会正式出具。'}
      ),
  };
  const documents = window.createReportingDocuments(documentsPorts);
  fillOpen = () => documents.bridge.filling();
  // The template centre (library.js; the console only, the embed page has no such page): its ports are the request function, one verified PDF download, the notice and the studio's bridge.
  const library =
    !embedded && window.createReportingLibrary && $('page-library')
      ? window.createReportingLibrary({
          // The templates are the session's, not a query's: opened while the first catalogue is still read, the page is not stale.
          call: async (path, options, label, messages) => {
            const m = always(),
              stale = () => Object.assign(Error('stale'), {stale: true});
            try {
              const value = await request(path, options);
              if (!current(m)) throw stale();
              return value;
            } catch (error) {
              if (error instanceof Stale || error.stale || !current(m)) throw stale();
              notify(label + '：' + ((messages && messages[error.status]) || errorMessage(error)), 'error');
              throw error;
            }
          },
          pdf: async (path, label, name) => {
            const m = mark();
            try {
              const bytes = await request(path, {method: 'POST', binary: 'application/pdf'});
              if (!current(m)) throw new Stale();
              if (String.fromCharCode(...bytes.subarray(0, 5)) !== '%PDF-') throw new Failure(409, 'INTEGRITY_FAILURE');
              showPreview(bytes, name || 'sample-preview.pdf');
            } catch (error) {
              if (error instanceof Stale || !current(m)) throw Object.assign(Error('stale'), {stale: true});
              notify(label + '：' + errorMessage(error), 'error');
              throw error;
            }
          },
          // A picture to be shown, and nothing said when there is none.
          picture: async (path, media) => {
            const m = always(),
              bytes = await request(path, {binary: media});
            if (!current(m)) throw new Stale();
            let raw = '';
            for (const b of bytes) raw += String.fromCharCode(b);
            return 'data:' + media + ';base64,' + btoa(raw);
          },
          notify,
          open: page => openPage(page),
          previews: () =>
            !!state.capabilities &&
            Array.isArray(state.capabilities.formats) &&
            state.capabilities.formats.includes('pdf'),
          studio: () => documents.bridge,
          prepare: (binding, opening) => templateData(binding, opening),
          fill: (id, space) => openPage('fills', {id, space}),
          datasets: () => datasetChoices(),
          current: () => (state.query && state.query.dataset ? layoutBinding() : null),
        })
      : null;
  // The dashboard studio (board.js, S06-C): the studio's regions around the dashboard's controls, in the console and in the embed page alike.
  board = window.createReportingBoardStudio
    ? window.createReportingBoardStudio({
        dashboard,
        named: dataset => datasetName(dataset),
        open: page => openPage(page),
        can: role => Array.isArray(state.roles) && state.roles.includes(role),
        ...(embedded ? {} : {data: from => drawer.open(from)}),
      })
    : null;
  const boardHome =
    !embedded && window.createReportingBoardHome && $('page-boards')
      ? window.createReportingBoardHome({
          call: async (path, options, label) => {
            const m = always();
            try {
              const value = await request(path, options);
              if (!current(m)) throw new Stale();
              return value;
            } catch (error) {
              if (!(error instanceof Stale)) notify(label + '：' + errorMessage(error), 'error');
              throw error;
            }
          },
          stale: error => error instanceof Stale,
          prepare: (binding, opening) => withData(binding, {opening, whole: true}),
          datasets: () => datasetChoices(),
          current: () => (state.query && state.query.dataset ? layoutBinding() : null),
          dashboard,
          editing: on => board.editing(on),
          can: role => Array.isArray(state.roles) && state.roles.includes(role),
          // The dashboard that was open is gone: its place in the navigation goes with it.
          closed: () => {
            $('nav-dashboard').hidden = true;
          },
          notify,
          quiet: () => {
            $('notice').hidden = true;
          },
          open: page => openPage(page),
        })
      : null;
  // The issue page (issue.js, S09-G, ADR 0014 decision 12): the console only. Its ports are the request function with the console's
  // notices, the data context, the session's issuer role (S12-A2), the studio's issue and download ports (one request path for issuing,
  // the template's space naming the route, S12-C), documents.js's register rendering, the shell's 出具前确认 drawer and the data drawer.
  issuePage =
    !embedded && window.createReportingIssuePage && $('page-issue')
      ? window.createReportingIssuePage({
          // The page's own reading goes on while its data is fetched: it is stale only when the session has changed.
          call: async (path, options, label) => {
            const m = always(),
              stale = () => Object.assign(Error('stale'), {stale: true});
            try {
              const value = await request(path, options);
              if (!current(m)) throw stale();
              return value;
            } catch (error) {
              if (error instanceof Stale || error.stale || !current(m)) throw stale();
              notify(label + '：' + errorMessage(error), 'error');
              throw error;
            }
          },
          snapshot: () => state.snapshot,
          dataSummary: () => dataSummary(),
          query: () =>
            state.query && typeof state.query.integration_id === 'string' && state.query.dataset
              ? {integration_id: state.query.integration_id, dataset: copy(state.query.dataset)}
              : null,
          issuance: () =>
            !!state.capabilities &&
            Array.isArray(state.capabilities.formats) &&
            state.capabilities.formats.includes('pdf') &&
            state.capabilities.issuance === true,
          previews: () =>
            !!state.capabilities &&
            Array.isArray(state.capabilities.formats) &&
            state.capabilities.formats.includes('pdf'),
          // S12-A2 (ADR 0018): whether the session's roles allow the official issue; the server refuses it anyway (AUTH_ROLE_DENIED).
          issuer: () => Array.isArray(state.roles) && state.roles.includes('issuer'),
          issue: (body, banded, then, space) => documentsPorts.issue(body, banded, then, space),
          issued: (id, number, sha256) => documentsPorts.issued(id, number, sha256),
          preview: (body, path) => documentsPorts.download(body, path),
          records: documents.issueRecords,
          // S24-C: a batch and a cancellation are not the workbench's: they are stale only when the session has changed.
          steady: async (path, options) => {
            const m = always();
            const value = await request(path, options);
            if (!current(m)) throw new Stale();
            return value;
          },
          stale: error => error instanceof Stale,
          message: error => errorMessage(error),
          job: checkJob,
          notify,
          refresh: () => loadJobs().catch(() => {}),
          result: () =>
            state.lastResult && state.query ? {columns: state.lastResult.columns, zone: state.query.timezone} : null,
          // Whether the product of a record can be asked to cancel a document (S24-A).
          cancels: id =>
            !!state.capabilities &&
            !!state.capabilities.issue_cancellation &&
            state.capabilities.issue_cancellation[id] === true,
          data: from => drawer.open(from),
          prepare: binding => withData(binding, {whole: true, certain: true}),
          again: () => perform(createSnapshot, {label: '重新取数'}),
          datasets: () => datasetChoices(),
          open: page => openPage(page),
        })
      : null;
  // The reports (reports.js, S28-C, ADR 0031): the list a person starts from and the page of one report. It has its own state and does not
  // take part in the workbench's: what it asks is stale only when the session has changed, never because a query of the workbench did.
  const always = () => ({
    epoch: state.epoch,
    get view() {
      return state.view;
    },
  });
  // In the embed page (S28-E) it is one published report of the shared space, for whoever may run it, and nothing around it.
  reports =
    window.createReportingReports && $('page-reports')
      ? window.createReportingReports({
          embedded: embedded ? () => embedRequest.integration : null,
          refused: error => {
            if (!embed || error.code === 'QUOTA_EXCEEDED') return;
            const absent = error.status === 404 || (error.detail && error.detail.reason === 'DATASET_ABSENT');
            embed.error(absent ? 'RESOURCE_UNAVAILABLE' : embedCode(error));
          },
          // S28-E: whether the deployment runs schedules, as far as the console knows, and the dialog for one of the report on show.
          schedules: () => !embedded && !state.schedules.off,
          schedule: (report, from) => openScheduleDialog(from, report),
          // A new report of a dataset: its data, then the editor with a table of all its columns (ADR 0037).
          datasets: () => datasetChoices(),
          titled: d => datasetTitle(d),
          begin: async binding => {
            if (!(await withData(binding))) return false;
            let made = false;
            await perform(async () => {
              made = await reports.editor.compose(state.query, matchingLayout() ? state.layout : defaultLayout());
            });
            if (made) openPage('reports/new');
            return made;
          },
          call: async (path, options) => {
            const m = always();
            const value = await request(path, options);
            if (!current(m)) throw new Stale();
            return value;
          },
          stale: error => error instanceof Stale,
          message: error => errorMessage(error),
          notify,
          company: id => companyName(id),
          catalog: id => catalogOf(id),
          directory: async id => {
            const epoch = state.epoch;
            if (!state.companies.has(id)) {
              const directory = await askCompanies(id);
              if (epoch !== state.epoch) throw new Stale();
              state.companies.set(id, directory);
            }
            return state.companies.get(id);
          },
          check: dataset => narrowing.check(dataset),
          field: (...of) => narrowing.field(...of),
          sentence: (...of) => narrowing.sentence(...of),
          remember: job => rememberJob(job),
          jobs: () => Array.from(state.jobs.values()).reverse(),
          rows: page => checkResult(page),
          table: (element, table) => tableInto(element, table),
          totals: (...of) => totalCards(...of),
          download: (id, format, name) => download(id, always(), format === 'xlsx' ? undefined : format, name),
          preview: (body, path, space) =>
            documentsPorts.download(body, window.reportingTemplateSpace.path(path, space)),
          previews: () =>
            !!state.capabilities &&
            Array.isArray(state.capabilities.formats) &&
            state.capabilities.formats.includes('pdf'),
          get formats() {
            return exportFormats;
          },
          makes: () => (state.capabilities ? state.capabilities.formats.filter(f => exportFormats[f]) : []),
          // S32-B: whether the server prints the documents of a run.
          printing: () => !!state.capabilities && state.capabilities.printing === true,
          can: role => !embedded && Array.isArray(state.roles) && state.roles.includes(role),
          operators: () => narrowing.operators,
          design: request => designReportTable(request).catch(error => fail(error)),
          open: (page, detail) => openPage(page, detail),
        })
      : null;
  datasets =
    !embedded && window.createReportingDatasets && $('page-datasets')
      ? window.createReportingDatasets({
          call: async (path, options) => {
            const m = always();
            const value = await request(path, options);
            if (!current(m)) throw new Stale();
            return value;
          },
          stale: error => error instanceof Stale,
          message: error => errorMessage(error),
          notify,
          directory: id => askCompanies(id),
          table: (element, table) => tableInto(element, table),
          today: zone => dateInZone(zone),
          types: type => typeName(type),
          // What was published or withdrawn is in the catalogue at the next request: the console asks again, for the workbench too when it is
          // on that product.
          changed: id => {
            state.catalogs.delete(id);
            state.connections.delete(id);
            if (state.product === id) loadProduct(id, true).catch(error => fail(error, null, {label: '数据目录'}));
            else checkConnections();
          },
        })
      : null;
  labels =
    !embedded && window.createReportingLabels && $('page-labels')
      ? window.createReportingLabels({
          call: async (path, options) => {
            const m = always();
            const value = await request(path, options);
            if (!current(m)) throw new Stale();
            return value;
          },
          stale: error => error instanceof Stale,
          message: error => errorMessage(error),
          notify,
          quiet: () => {
            $('notice').hidden = true;
          },
        })
      : null;
  fills =
    !embedded && window.createReportingFills && $('page-fills')
      ? window.createReportingFills({
          call: async (path, options) => {
            const m = always();
            const value = await request(path, options);
            if (!current(m)) throw new Stale();
            return value;
          },
          stale: error => error instanceof Stale,
          message: error => errorMessage(error),
          notify,
          quiet: () => {
            $('notice').hidden = true;
          },
          discard: text => askLeave(text),
          keep: (bytes, name) => saveFile(URL.createObjectURL(new Blob([bytes], {type: 'application/pdf'})), name),
          print: (bytes, name) => openPDF(bytes, name),
          design: () => openPage('library', {fill: true}),
        })
      : null;
  // The roles of ADR 0018 in the console's words (S12-A2).
  const roleNames = {
    viewer: '查看',
    designer: '设计',
    publisher: '发布',
    issuer: '正式出具',
    administrator: '审计管理',
    modeler: '数据建模',
  };
  // The roles whose absence hides what they would do (styles.css); everybody the console serves reads.
  const shownRoles = Object.keys(roleNames).filter(role => role !== 'viewer');
  // S31-C: what the deployment says it is (GET /capabilities), before anybody takes its numbers for a business's. The products say what
  // their data is one by one (the list of connections).
  function showEnvironment(caps) {
    const simulators = !!caps && caps.profile === 'S01-B-contract-simulators',
      word = !caps
        ? ''
        : simulators
          ? '演示数据'
          : /^simulated:/.test(caps.profile)
            ? '含模拟来源'
            : caps.production_approved === true
              ? ''
              : '试用环境';
    for (const id of ['environment', 'environment-note'])
      if ($(id)) {
        $(id).textContent = id === 'environment-note' && simulators ? '演示数据' : word;
        $(id).hidden = !word;
      }
  }
  // Where the data of a product comes from (reporting.DataClasses), in the user's words.
  const dataClasses = {
    'contract-simulator': '演示数据',
    'manual-entry': '人工录入',
    'business-data': '业务系统',
    'direct-read': '平台直接读取业务系统',
  };
  // S07-E: the most jobs the console keeps (the list, the pages read with 加载更多) and the size of a page of the server's listing.
  const maxKnownJobs = 500,
    jobsPage = 50;
  const statuses = {
    queued: '排队中',
    running: '执行中',
    succeeded: '已完成',
    failed: '失败',
    cancelled: '已取消',
    restricted: '访问受限',
  };
  // detail is a layout or binding refusal's reason and place (S03-J), when the server named them and the shape is the known one.
  class Failure extends Error {
    constructor(status, code, detail, problems, file) {
      super(code);
      this.status = status;
      this.code = code;
      if (detail !== undefined) this.detail = detail;
      if (problems !== undefined) this.problems = problems; // what is wrong with a dataset's definition (S31-B)
      if (file !== undefined) this.file = file; // what is wrong with a table somebody gave, or stands in the way of it (S31-F)
    }
  }
  class Stale extends Error {}
  function node(tag, text, className) {
    const n = document.createElement(tag);
    if (text !== undefined) n.textContent = text;
    if (className) n.className = className;
    return n;
  }
  // What the data says is never the console's to translate (S17-A, lang.js): a customer called 合计 stays 合计 on the English page.
  function verbatim(n) {
    n.setAttribute('translate', 'no');
    return n;
  }
  function button(text, fn, className) {
    const b = node('button', text, 'button ' + (className || 'quiet small'));
    b.type = 'button';
    b.addEventListener('click', fn);
    return b;
  }
  // An icon of the shell's sprite (index.html and embed.html hold the same symbols).
  function icon(name) {
    const s = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    s.setAttribute('class', 'ic');
    s.setAttribute('aria-hidden', 'true');
    s.setAttribute('focusable', 'false');
    const u = document.createElementNS('http://www.w3.org/2000/svg', 'use');
    u.setAttribute('href', '#s-' + name);
    s.append(u);
    return s;
  }
  function iconBox(name, className) {
    const box = node('span', undefined, className);
    box.append(icon(name));
    return box;
  }
  // S07-A (ADR 0009): one data context, reachable from everywhere. The workbench's query panel is moved into the data drawer while it is open and put
  // back after (the parking the document studio uses for its own 参数与筛选 drawer); the chip in the header, the centre and the dashboard studio names
  // the context the console already holds (state.query, state.lastResult, state.snapshot). The embed page has neither chip nor drawer.
  const parked = [];
  function park(el, slot) {
    if (!el || !slot || el.parentNode === slot) return;
    parked.push({el, parent: el.parentNode, next: el.nextSibling, slot});
    slot.append(el);
  }
  function unpark(slot) {
    for (let i = parked.length - 1; i >= 0; i--) {
      const p = parked[i];
      if (p.slot !== slot) continue;
      if (p.parent && p.parent.isConnected) {
        if (p.next && p.next.parentNode === p.parent) p.parent.insertBefore(p.el, p.next);
        else p.parent.append(p.el);
      }
      parked.splice(i, 1);
    }
  }
  // A drawer of the shell: modal, focus-trapped, Esc closes and the focus returns; while it is open the named console elements are parked in its slots and put back on close.
  function makeDrawer(id, parks, focusIn, onToggle) {
    const overlay = $(id);
    if (!overlay) return {open() {}, close() {}, isOpen: () => false};
    let opener = null;
    const focusable = () =>
      Array.from(
        overlay.querySelectorAll(
          'button:not([disabled]),a[href],input:not([disabled]),select:not([disabled]),textarea:not([disabled]),[tabindex]:not([tabindex="-1"])'
        )
      ).filter(e => !e.hidden && !e.closest('[hidden]'));
    function trap(e) {
      if (e.key === 'Escape') {
        e.preventDefault();
        e.stopPropagation();
        close();
        return;
      }
      if (e.key !== 'Tab') return;
      const list = focusable();
      if (!list.length) return;
      const first = list[0],
        last = list[list.length - 1];
      if (e.shiftKey && (document.activeElement === first || !overlay.contains(document.activeElement))) {
        e.preventDefault();
        last.focus();
      } else if (!e.shiftKey && document.activeElement === last) {
        e.preventDefault();
        first.focus();
      }
    }
    function open(from) {
      if (!overlay.hidden || !state.session) return;
      for (const d of drawers) if (d !== api) d.close();
      opener = from && from.focus ? from : document.activeElement;
      for (const [sel, slot] of parks) park(document.querySelector(sel), $(slot));
      overlay.hidden = false;
      document.querySelector('.shell').inert = true;
      document.addEventListener('keydown', trap, true);
      (focusIn() || focusable()[0] || overlay).focus();
      if (onToggle) onToggle(true);
    }
    function close() {
      if (overlay.hidden) return;
      overlay.hidden = true;
      document.removeEventListener('keydown', trap, true);
      for (const [, slot] of parks) unpark($(slot));
      document.querySelector('.shell').inert = false;
      if (onToggle) onToggle(false);
      if (opener && opener.isConnected) opener.focus();
      opener = null;
    }
    overlay.querySelectorAll('[data-act=close]').forEach(b => b.addEventListener('click', close));
    overlay.addEventListener('mousedown', e => {
      if (e.target === overlay) close();
    });
    const api = {open, close, isOpen: () => !overlay.hidden};
    drawers.push(api);
    return api;
  }
  const drawers = [];
  // The company scope (S09-D, ADR 0015 decision 4; companies.js): the source's directory as a picker when the product lists the companies,
  // the text field of ids otherwise. A change of the selection is a change of the query, as a typed id is.
  const companies = window.createReportingCompanyPicker({changed: () => queryChanged()});
  // The filters and the sort (S20-B, ADR 0023 decision 5; filters.js): the two blocks of the query panel, built from what the dataset
  // on show declares. A change of a filter or of a sort key is a change of the query, as a change of the companies is.
  const narrowing = window.createReportingFilters({
    changed: () => {
      queryChanged();
      queryHint();
    },
  });
  // The data drawer's first focus is what the person has to do next: the company to choose, then a filter the console can see is not
  // filled (快速预览 is disabled until it is, S20-B), then 快速预览.
  const drawer = makeDrawer(
    'sh-d-data',
    [['.query-panel', 'sh-query-slot']],
    () => {
      const next = companies.focus();
      return (next === $('preview') && narrowing.invalid()) || next;
    },
    on => {
      if (on || !waiting) return;
      const done = waiting;
      waiting = null;
      done();
    }
  );
  // What would be lost by going on (withData): closing it, in any way but the one button, keeps the edits.
  const unsavedDialog = $('sh-d-unsaved')
    ? makeDrawer(
        'sh-d-unsaved',
        [],
        () => $('sh-unsaved-stay'),
        on => {
          if (on || !leaving) return;
          const done = leaving;
          leaving = null;
          done(false);
        }
      )
    : null;
  if (unsavedDialog)
    $('sh-unsaved-go').addEventListener('click', () => {
      const done = leaving;
      leaving = null;
      unsavedDialog.close();
      if (done) done(true);
    });
  // The tasks panel (S07-B): the tasks page's restore row, list and refresh button, reachable from every shell through the rail.
  const tasksPanel = makeDrawer(
    'sh-d-tasks',
    [
      ['#page-tasks article.panel', 'sh-tasks-slot'],
      ['#page-tasks .restore-more', 'sh-tasks-slot'],
      ['#refresh-tasks', 'sh-tasks-foot'],
    ],
    () => $('tasks-body').querySelector('button') || $('restore-id'),
    on => {
      const b = document.querySelector('[data-panel="tasks"]');
      if (b) b.setAttribute('aria-expanded', String(on));
      // Opening the panel reads the server's list again (S07-C), quietly: it does not hold the page, and what is on screen stays until the answer.
      if (on && state.session && !state.starting) {
        const m = mark();
        loadJobs().catch(error => {
          if (!(error instanceof Stale)) fail(error, m, {label: '任务列表'});
        });
      }
    }
  );
  // The layout designer's version dialog and 发布前确认 are shell drawers; the shared component (versions.js) puts the focus in them.
  const lyDialogs = {
    versions: makeDrawer('ly-d-versions', [], () => null),
    publish: makeDrawer('ly-d-publish', [], () => null),
    export: makeDrawer('ly-d-export', [], () => $('ly-export-save')),
  };
  // The reports' own (S28-D).
  if (reports && $('rp-d-versions'))
    reports.dialogs({
      versions: makeDrawer('rp-d-versions', [], () => null),
      publish: makeDrawer('rp-d-publish', [], () => null),
    });
  // The issue page's 出具前确认 (S09-G) is a dialog of the shell like the layout designer's; the page gets it once the drawers exist.
  if (issuePage)
    issuePage.dialog(
      makeDrawer('sh-d-issue', [], () => $('issue-confirm')),
      makeDrawer('sh-d-void', [], () => $('issue-void-reason'))
    );
  // The name of the dataset a query names, in the user's words (S09-C): the catalogue entry's title where the console has it, the id otherwise.
  function datasetName(dataset, product) {
    const known = ((product && state.catalogs.get(product)) || state.datasets).find(
      d => d.dataset.id === dataset.id && d.dataset.version === dataset.version
    );
    return known ? datasetTitle(known) : dataset.id;
  }
  // The columns of the dataset a query names, from the catalogue the console read for the query's product (S20-B: the labels of the
  // fields a schedule's query narrows and orders by); none when the console has not read it, and the ids are shown.
  function knownColumns(query) {
    const known = (state.catalogs.get(query.integration_id) || []).find(
      d => d.dataset.id === query.dataset.id && d.dataset.version === query.dataset.version
    );
    return known ? known.columns : [];
  }
  function dataSummary() {
    if (!state.lastResult || !state.query) return null;
    const q = state.query;
    const dataset = q.dataset.id + '@' + q.dataset.version;
    // The companies by name where the product's directory names them (S09-D), by id otherwise; more than two: the first and the count.
    const scope = companies.text(q.company_ids, q.integration_id);
    // S20-B (ADR 0023 decisions 3 and 5): a narrowed query says so wherever it is named — the number of its filters and its order
    // after the date (· 2 个筛选 · 按应收余额降序), the fields by the labels of the result on show.
    const text = [datasetName(q.dataset), scope, q.as_of, ...narrowing.words(q, state.lastResult.columns).parts].join(
      ' · '
    );
    return {
      dataset,
      scope,
      date: q.as_of,
      kind: state.snapshot ? '已取数' : '快速预览',
      text,
    };
  }
  function updateChip() {
    const chip = $('sh-data-chip');
    if (!chip) return;
    const s = dataSummary();
    chip.classList.toggle('is-empty', !s);
    $('sh-data-text').textContent = s ? s.text : '未选择数据';
    // Data that is all there is the normal case and says nothing; only a preview is worth a word.
    $('sh-data-kind').hidden = !s || !!state.snapshot;
    $('sh-data-kind').textContent = s ? s.kind : '';
    $('sh-data-kind').className = 'pill ' + (s && s.kind === '已取数' ? 'green' : 'blue');
    // The technical id and version stay in the title (decision 7: identifiers are secondary text).
    chip.title = s
      ? '当前数据：' + s.text + ' · ' + s.kind + ' · 数据集 ' + s.dataset + '（点击修改）'
      : '选择数据来源、数据集、公司与日期';
    if (issuePage) issuePage.sync();
  }
  // The page count of a PDF the server rendered, read from its page tree (/Type /Page objects, or the /Count of /Pages), for the studio's pager; 1 when it cannot be read.
  function pdfPageCount(bytes) {
    let text = '';
    for (let i = 0; i < bytes.length; i += 8192) text += String.fromCharCode(...bytes.subarray(i, i + 8192));
    const leaves = (text.match(/\/Type\s*\/Page(?![A-Za-z])/g) || []).length,
      counts = [...text.matchAll(/\/Type\s*\/Pages[^>]*?\/Count\s+(\d+)/g)]
        .map(m => Number(m[1]))
        .concat([...text.matchAll(/\/Count\s+(\d+)[^>]*?\/Type\s*\/Pages/g)].map(m => Number(m[1])));
    const n = Math.max(leaves, ...counts, 1);
    return Number.isSafeInteger(n) && n <= 1000 ? n : 1;
  }
  function copy(value) {
    return JSON.parse(JSON.stringify(value));
  }
  function isID(id) {
    return typeof id === 'string' && /^[a-f0-9]{32}$/.test(id);
  }
  // The workbook is the export without a format; other formats are named in the request.
  const exportFormats = {
    xlsx: {
      label: 'Excel',
      media: 'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
      extension: 'xlsx',
      magic: 'PK',
    },
    pdf: {label: 'PDF', media: 'application/pdf', extension: 'pdf', magic: '%PDF-'},
  };
  function current(mark) {
    return mark.epoch === state.epoch && mark.view === state.view;
  }
  function mark() {
    return {epoch: state.epoch, view: state.view};
  }
  function notify(message, type) {
    $('notice').textContent = message;
    noticed = Date.now();
    $('notice').className = 'notice' + (type ? ' ' + type : '');
    $('notice').hidden = false;
    // Good news passes by itself; what went wrong stays until it is dealt with.
    clearTimeout(passing);
    if (type === 'success')
      passing = setTimeout(() => {
        $('notice').hidden = true;
      }, 6000);
  }
  let passing = 0;
  // One notification stack (ADR 0014 decision 3): on a studio page the shell's notice joins the studio's own toast stack (the document
  // studio's #st-toasts, the dashboard studio's .toast-stack), where the toasts are laid out in one column and never overlap; on every
  // other page it is the banner at the top of the main column, where it was. The element, its id, its classes and its role do not change.
  let noticed = 0;
  const noticeHome = {parent: null, next: null};
  function placeNotice(page) {
    const notice = $('notice');
    if (!notice) return;
    if (!noticeHome.parent) {
      noticeHome.parent = notice.parentNode;
      noticeHome.next = notice.nextSibling;
    }
    const stack =
      page === 'documents'
        ? $('st-toasts')
        : page === 'dashboard'
          ? document.querySelector('#page-dashboard .toast-stack')
          : null;
    if (stack) {
      if (notice.parentNode !== stack) stack.append(notice);
    } else if (notice.parentNode !== noticeHome.parent) {
      if (noticeHome.next && noticeHome.next.parentNode === noticeHome.parent)
        noticeHome.parent.insertBefore(notice, noticeHome.next);
      else noticeHome.parent.append(notice);
    }
  }
  // A disabled export says why (ADR 0014 decision 6): while a preview is on screen and no snapshot exists, the buttons carry the reason as
  // their title and the sentence stands beside them; with a snapshot, or before any result, nothing is said.
  function exportHint() {
    const needsSnapshot = !!state.session && !!state.lastResult && !state.snapshot;
    for (const id of ['export', 'export-pdf']) $(id).title = needsSnapshot ? '先查询，再导出' : exportLayoutTitle();
    if (pdfRefused()) $('export-pdf').title = 'PDF 只用于不超过 1000 行的结果，请下载 Excel 或缩小范围';
    if ($('export-hint')) $('export-hint').hidden = !needsSnapshot;
  }
  // S20-B (ADR 0014 decision 6): a query the console can see cannot be sent as it is — a filter without a value, a number not in the
  // column's form, 介于 out of order, too many values — keeps 快速预览 and 创建快照 disabled, and they say why: in their title and in the
  // line beside them. What the console cannot see is the server's to refuse (422).
  function queryHint() {
    const blocked = !state.session || state.busy > 0 || state.catalogLoading;
    const why = state.session && !state.catalogLoading ? narrowing.reason() : '';
    for (const id of ['preview', 'snapshot']) {
      $(id).disabled = blocked || !!why;
      $(id).title = why;
    }
    $('query-hint').textContent = why;
    $('query-hint').hidden = !why;
  }
  // S23-B (ADR 0024 decision 2): the export buttons say which saved layout the file will carry, and when the designer holds edits the
  // file will not (the export uses the latest saved version; the confirmation before exporting offers to save first).
  function exportLayoutTitle() {
    const saved = state.savedLayout && savedBindingMatches(state.savedLayout) ? state.savedLayout : null;
    if (!saved) return '';
    return layoutDirty()
      ? '表格样式有未保存的修改：导出使用已保存的版本 ' + saved.version
      : '导出使用已保存的表格样式（版本 ' + saved.version + '）';
  }
  function pagerButtons(blocked) {
    $('next-page').disabled = blocked || !state.cursor;
    $('first-page').disabled = blocked || state.page <= 1;
    $('last-page').disabled = blocked || !state.snapshot || state.page >= (state.pages || 1);
    $('page-size').disabled = $('page-number').disabled = blocked || !state.snapshot;
  }
  // A PDF is of a thousand rows at most (S29, ADR 0033 decision 7).
  const pdfRefused = () => !!state.snapshot && !!state.large;
  function busy(change) {
    state.busy = Math.max(0, state.busy + change);
    const blocked = !state.session || state.busy > 0 || state.catalogLoading;
    document.querySelectorAll('.action').forEach(b => (b.disabled = blocked));
    queryHint();
    $('export').disabled = blocked || !state.snapshot;
    $('export-pdf').disabled = blocked || !state.snapshot || pdfRefused();
    if ($('schedule-from-result')) $('schedule-from-result').disabled = blocked || !state.query || !state.lastResult;
    if ($('report-from-result')) $('report-from-result').disabled = blocked || !reportable();
    exportHint();
    pagerButtons(blocked);
    for (const id of ['query-dataset', 'query-companies', 'query-date', 'refresh-catalog'])
      $(id).disabled = !state.session || state.catalogLoading;
    companies.disable(!state.session || state.catalogLoading);
    narrowing.disable(!state.session || state.catalogLoading);
    // The centre tells what can be opened from whether the console is idle: a result that arrives while it is on screen (from the data drawer, S07-H) is shown once the work is done.
    if (change < 0 && !state.busy && library && library.data && !$('page-library').hidden) library.data();
  }
  function clearResult() {
    holdReportTable();
    dashboard.clear();
    documents.clear();
    $('designer-columns').replaceChildren();
    $('layout-marks').replaceChildren();
    $('layout-subtotals').replaceChildren();
    $('layout-title').value = '';
    $('layout-footnote').value = '';
    $('layout-mark-add').disabled = true;
    state.layoutInvalid = '';
    for (const id of ['result-layout-title', 'result-layout-footnote']) {
      $(id).textContent = '';
      $(id).hidden = true;
    }
    $('result-layout-note').hidden = true;
    $('layout-status').textContent = '查询数据后可调整表格。';
    state.snapshot = null;
    state.query = null;
    state.page = 0;
    state.cursor = '';
    state.lastResult = null;
    renderLayoutState();
    $('result-table').tHead.replaceChildren();
    $('result-table').tBodies[0].replaceChildren();
    $('result-summary').replaceChildren();
    $('result-summary').hidden = true;
    $('result-table-wrap').hidden = true;
    $('result-empty').hidden = false;
    $('result-empty').replaceChildren(
      iconBox('table', 'empty-icon'),
      node('b', '选好条件后按“查询”'),
      node('p', '结果显示在这里，可以翻页、导出、存为报表。')
    );
    $('result-pager').hidden = true;
    $('result-evidence').replaceChildren();
    $('result-evidence').hidden = true;
    $('result-kind').hidden = $('result-tools').hidden = true;
    $('result-kind').textContent = '尚未查询';
    $('result-kind').className = 'badge neutral';
    $('result-title').textContent = '查询结果';
    updateChip();
    $('result-subtitle').textContent = '';
    if ($('report-from-result')) $('report-from-result').disabled = true;
    $('refresh-result').disabled = true;
    $('export').disabled = true;
    $('export-pdf').disabled = true;
    exportHint();
  }
  function disconnect(message) {
    for (const d of drawers) d.close();
    dashboard.clear(true);
    documents.clear(true);
    if (library) library.clear();
    if (reports) reports.clear();
    if (board) board.clear();
    if (boardHome) boardHome.clear();
    if (!embedded) for (const id of ['nav-documents', 'nav-dashboard']) $(id).hidden = true;
    if (issuePage) issuePage.clear();
    state.epoch++;
    state.view++;
    state.catalogOperation++;
    state.catalogLoading = false;
    state.pageLimit = '25';
    $('page-size').value = '25';
    for (const c of state.controllers) c.abort();
    state.controllers.clear();
    state.releaseView = null;
    state.savedLayout = null;
    state.layoutLatest = 0;
    $('layout-server-listing').replaceChildren();
    $('layout-server-status').textContent = '还没有保存。';
    state.layout = null;
    state.reportTable = null;
    renderReportTable();
    $('layout-json').value = '';
    $('designer-columns').replaceChildren();
    $('layout-status').textContent = '查询数据后可调整表格。';
    state.token = '';
    state.session = null;
    state.capabilities = null;
    state.product = '';
    state.datasets = [];
    state.catalogs.clear();
    state.companies.clear();
    lastScope.clear();
    companies.clear();
    narrowing.clear();
    state.connections.clear();
    state.roles = null;
    for (const role of shownRoles) document.body.classList.remove('no-' + role);
    showEnvironment(null);
    if (datasets) datasets.clear();
    if (labels) labels.clear();
    if (fills) fills.clear();
    state.audit = {events: [], more: '', scope: '', names: new Map()};
    if ($('audit-scope')) $('audit-scope').value = '';
    if ($('audit-body')) renderAudit();
    state.schedules = {list: [], loaded: false, off: false, runsOf: '', runs: []};
    state.admin = null;
    if ($('schedules-body')) renderSchedules();
    if ($('admin-summary')) renderAdmin();
    if ($('connection-list')) $('connection-list').replaceChildren();
    if ($('sh-no-products')) $('sh-no-products').hidden = true;
    state.jobs.clear();
    state.jobsMore = '';
    state.jobsFilter = {kind: '', state: ''};
    for (const id of ['tasks-kind', 'tasks-state']) if ($(id)) $(id).value = '';
    state.pending = null;
    state.busy = 0;
    state.starting = false;
    state.resource = null;
    state.opened = false;
    clearResult();
    renderJobs();
    renderFields();
    $('identity-details').replaceChildren();
    $('capability-details').replaceChildren();
    $('export-pdf').hidden = true;
    for (const id of ['query-product', 'query-dataset']) $(id).replaceChildren();
    $('query-companies').value = '';
    $('query-date').value = '';
    $('query-timezone').textContent = '—';
    $('query-currency').textContent = '—';
    $('query-shape').textContent = '选择数据集后显示批准组合';
    $('restore-id').value = '';
    if (!embedded) $('access-token').value = '';
    $('actor-label').textContent = '未登录';
    $('tenant-label').textContent = '';
    $('connection-label').textContent = '未登录';
    $('connection-dot').className = 'status-dot';
    if (!embedded) $('logout').disabled = true;
    $('connection-overlay').hidden = false;
    document.querySelector('.shell').inert = true;
    if (!embedded) {
      $('connect-button').disabled = false;
      $('sso-button').disabled = !signInUsable();
      forgetSignIn();
    }
    $('notice').hidden = true;
    $('connect-error').hidden = !message;
    $('connect-error').textContent = message || '';
    busy(0);
    // The embed has nobody to sign in and must not take the focus from the product's page: it shows a card and waits for the parent's token.
    if (embedded) {
      document.querySelector('.shell').hidden = true;
      if (embed) embed.forget();
    } else if ($('access-token').hidden) $('sso-button').focus();
    else $('access-token').focus();
  }
  // The quotas of an identity (S04-D): the notice names the quota and gives the number the server states in its capabilities.
  const quotaNames = ['jobs_in_flight', 'stored_results', 'admissions_per_hour', 'queries_in_flight', 'stored_rows'];
  const quotaBounds = {queries_in_flight: 64, stored_rows: 1000000000};
  // The quotas a refusal may name: the capabilities' five, and the schedules one identity may hold (S16-A), which capabilities do not list.
  const refusalQuotas = [...quotaNames, 'schedules'];
  function validQuotas(q) {
    return (
      !!q &&
      typeof q === 'object' &&
      !Array.isArray(q) &&
      Object.keys(q).sort().join() === [...quotaNames].sort().join() &&
      quotaNames.every(k => Number.isSafeInteger(q[k]) && q[k] >= 1 && q[k] <= (quotaBounds[k] || 100000))
    );
  }
  function quotaMessage(name) {
    const n =
        state.capabilities && validQuotas(state.capabilities.quotas) ? state.capabilities.quotas[name] : undefined,
      at = n === undefined ? '' : ' (' + n + ')';
    return {
      jobs_in_flight: '已达到进行中任务上限' + at + '，请等待任务完成或取消后再试',
      stored_results: '已达到保留结果上限' + at + '，结果过期后自动释放',
      admissions_per_hour: '已达到每小时提交上限' + at + '，请稍后再试',
      queries_in_flight: '查询进行中过多' + at + '，请稍后再试',
      stored_rows: '已达到超过一千行的结果合计可保留的行数' + at + '，这些结果过期后自动释放',
      schedules: '已达到每人的定时报表上限，请删除不再需要的定时报表后再试',
    }[name];
  }
  // S09-F (ADR 0014 decision 11): a publish the server refused because the release state had changed since it was read (another publish
  // or withdrawal; the server's IDEMPOTENCY_CONFLICT). The designer's 发布前确认 reads the state again and offers 重试.
  const releaseConflict = error => !!error && error.status === 409 && error.code === 'IDEMPOTENCY_CONFLICT';
  const releaseConflictText = '发布状态已改变（另一处发布或撤回过）：已重新读取，可在发布前确认里重试。';
  function errorMessage(error) {
    if (error.code === 'QUOTA_EXCEEDED' && error.status === 429 && refusalQuotas.includes(error.quota))
      return quotaMessage(error.quota);
    if (error.status === 401) return '登录已失效，请重新登录。';
    // S12-A (ADR 0018): the binding's roles do not allow the action; the operator grants roles in the bindings.
    // S12-C: a version of the team's space is published by another publisher than the one who saved it.
    if (error.code === 'APPROVAL_REQUIRED') return '这一版由您保存，要另一位有发布权限的同事来发布。';
    if (error.status === 403 && error.code === 'AUTH_ROLE_DENIED')
      return '您没有执行此操作的角色，请联系平台运营方在账号权限中授予。';
    if (error.status === 403)
      return error.code === 'INSUFFICIENT_TOKEN_SCOPE'
        ? '您的账号没有开通报表，请联系平台运营方。'
        : '您无权访问，或原数据范围已被撤销。';
    if (error.status === 404) return '未找到您有权访问的资源；它也可能已过期。';
    if (error.code === 'OVERLOADED' && error.status === 503) return '服务繁忙，请稍后再试';
    if (error.status === 503) return '业务系统暂时不可用，请稍后重试。';
    if (error.code === 'INTEGRITY_FAILURE') return '资源完整性校验失败，内容已停止显示。';
    if (error.code === 'LAYOUT_EXPORT_UNSUPPORTED')
      return '这个表格样式属于另一个数据集，不能用于这次导出；请换一个，或不带表格样式导出。';
    if (error.code === 'LAYOUT_EXPORT_INVALID')
      return '已保存的表格样式不再符合数据集的规则（列或类型已变）：请在设计器里调整并保存，再导出。';
    if (error.code === 'ISSUE_CANCELLED') return '这份文件已作废，不再提供下载；出具记录里写着作废的时间和理由。';
    if (error.code === 'TEMPLATE_NOT_PUBLISHED')
      return '只能正式出具当前已发布的模板版本；当前发布可能刚改变，请核对后重试。';
    // S29 (ADR 0033): what a result of more than a thousand rows does not do, and the way out.
    if (error.code === 'RESULT_TOO_LARGE')
      return '结果超过 1000 行：可以按页查看、下载 Excel。PDF、单据和正式出具请先缩小范围。';
    if (error.code === 'SUBTOTAL_NEEDS_ORDER')
      return '结果超过 1000 行时，要先按小计的那一列排序，文件里才能有小计：请把它设为第一个排序，重新运行后再下载。';
    if (error.status === 409) return '请求冲突、资源失效或完整性检查未通过，请重新查询。';
    if (error.status === 413) return '结果超过当前限额，请缩小范围。';
    if (error.code === 'IMAGE_INVALID')
      return '图片无效：只接受 PNG 或 JPEG（不含 CMYK），最多 2000 × 2000 像素，格式以内容为准。';
    if (error.code === 'IMAGE_LIMIT') return '图片超过限额：每张最多 512KiB，每个数据集最多 16 张。';
    if (error.code === 'IMAGE_REFUSED') return '这张图片印不进 PDF，没有上传。请另存为普通的 PNG 或 JPEG 再试。';
    if (error.code === 'CHECK_UNSUPPORTED') return '不能检查：模板用到的底稿现在读不到。';
    if (error.code === 'CHECK_UNAVAILABLE') return '这个系统没有开启样本检查，请联系平台运营方。';
    if (error.code === 'DOCUMENT_LAYOUT')
      return (
        '模板无法排版：金额、累计金额或承前/过次/合计标签放不下所在列，表头或行高超过表区，条码或二维码需要的模块窄于最小值（条码 0.25 毫米、二维码 0.4 毫米）、条高不足或值无法编码，或超过 100 页；请加宽列或码框、减小字号或改用更短的值。' +
        (error.detail
          ? '位置：' +
            window.reportingRefusal.text(
              error.detail,
              Object.fromEntries(
                ((!fillOpen() && state.lastResult && state.lastResult.columns) || documents.bridge.columns()).map(c => [
                  c.id,
                  c.label,
                ])
              )
            ) +
            '。'
          : '')
      );
    if (error.code === 'ISSUE_UNSUPPORTED')
      return '这张单据现在不能正式出具。可能的原因：业务系统没有开放出具（新版模板还要开放按分组出具）；要出具的行里有印不出来的值；模板用到的底稿读不到。请联系平台运营方。';
    // S20-B: a 422 of a query that carried filters or a sort names them; the console's own refusal of a query it can see is not
    // complete says what is missing (the buttons say it too and are disabled, so this is reached only past them).
    if (error.code === 'NARROWING_UNSUPPORTED') return '这组筛选或排序不能用：请核对筛选的值，或刷新后重试。';
    if (error.code === 'QUERY_INCOMPLETE' && typeof error.reason === 'string') return error.reason;
    if (error.status === 422) return '当前数据集不支持此查询组合。';
    if (error.status === 400) return '请检查数据集、公司及数据日期。';
    if (error.code === 'INVALID_RESPONSE') return '服务返回了无法验证的响应。';
    return '没有等到答复，请稍后再试。';
  }
  // The result on show is as good as it was: only what was asked of it is not for a large one.
  const largeRefusals = ['RESULT_TOO_LARGE', 'SUBTOTAL_NEEDS_ORDER'];
  function fail(error, m, context) {
    if (error instanceof Stale || (m && !current(m)) || (error.name === 'AbortError' && !context?.uncertain)) return;
    const affectsResult = !context || (context.snapshot && context.snapshot === state.snapshot);
    if (
      affectsResult &&
      error.code !== 'TEMPLATE_NOT_PUBLISHED' &&
      error.code !== 'OVERLOADED' &&
      !largeRefusals.includes(error.code) &&
      ([403, 404, 409, 503].includes(error.status) || error.code === 'INVALID_RESPONSE')
    )
      clearResult();
    notify(
      (context ? context.label + '：' : '') +
        (context?.conflict && releaseConflict(error)
          ? context.conflict
          : context?.uncertain && !error.status && error.code !== 'INVALID_RESPONSE'
            ? context.uncertain
            : errorMessage(error)),
      'error'
    );
    // A quota refusal is the caller's own limit, not an error of the frame: the host is not told.
    if (embed && error.code !== 'QUOTA_EXCEEDED') embed.error(embedCode(error));
  }
  // arrived: called as each piece of the answer comes.
  async function readBounded(response, limit, arrived) {
    const declared = response.headers.get('Content-Length');
    if (declared && (!/^\d+$/.test(declared) || Number(declared) > limit)) throw new Failure(0, 'INVALID_RESPONSE');
    if (!response.body) throw new Failure(0, 'INVALID_RESPONSE');
    const reader = response.body.getReader();
    const chunks = [];
    let length = 0;
    try {
      while (true) {
        const next = await reader.read();
        if (next.done) break;
        length += next.value.length;
        if (length > limit) throw new Failure(0, 'INVALID_RESPONSE');
        chunks.push(next.value);
        if (arrived) arrived();
      }
    } finally {
      await reader.cancel().catch(() => {});
      reader.releaseLock();
    }
    const bytes = new Uint8Array(length);
    let offset = 0;
    for (const chunk of chunks) {
      bytes.set(chunk, offset);
      offset += chunk.length;
    }
    return bytes;
  }
  class Unauthorized extends Error {}
  // One try of one request with the given token: the only place a token leaves this page, as the Bearer header of a request to this origin
  // (never in a URL, a cookie, storage or a message). A 401 is not decided here: what it ends depends on the mode (request below).
  async function attempt(path, options, token) {
    if (!token) throw new Stale();
    const epoch = state.epoch;
    const controller = new AbortController();
    state.controllers.add(controller);
    // A file may be long in coming (S29-B: up to 256 MiB), and is given up when nothing more of it comes.
    let timer;
    const wait = () => {
      clearTimeout(timer);
      timer = setTimeout(() => controller.abort(), 25000);
    };
    wait();
    const headers = {Authorization: 'Bearer ' + token, Accept: 'application/json'};
    const settings = options || {};
    if (settings.body !== undefined) headers['Content-Type'] = 'application/json';
    if (settings.key) headers['Idempotency-Key'] = settings.key;
    try {
      const response = await fetch(base + path, {
        method: settings.method || 'GET',
        headers: headers,
        body: settings.body === undefined ? undefined : JSON.stringify(settings.body),
        signal: controller.signal,
        credentials: embedded ? 'omit' : 'same-origin',
        cache: 'no-store',
      });
      const file = !!settings.binary && response.ok;
      const bytes = await readBounded(response, file ? 256 << 20 : 2 << 20, file ? wait : undefined);
      if (epoch !== state.epoch) throw new Stale();
      if (!response.ok) {
        let code = 'REQUEST_FAILED',
          detail,
          problems,
          file,
          problem;
        try {
          problem = JSON.parse(new TextDecoder().decode(bytes));
          if (typeof problem.error === 'string') code = problem.error;
          if (window.reportingRefusal.valid(problem.detail)) detail = problem.detail;
          else if (window.reportingReportRefusal && window.reportingReportRefusal.valid(problem.detail))
            detail = problem.detail;
          if (window.reportingDatasetProblems && window.reportingDatasetProblems.valid(problem.problems))
            problems = problem.problems;
          if (window.reportingFileRefusal) file = window.reportingFileRefusal.read(problem);
        } catch (_) {}
        if (response.status === 401) throw new Unauthorized();
        // A quota refusal (S04-D) is exactly {error:'QUOTA_EXCEEDED',quota:<one of the three>} with status 429; the code in any other shape, or a
        // 429 with any other body, cannot be verified.
        if (response.status === 429 || code === 'QUOTA_EXCEEDED') {
          if (
            response.status !== 429 ||
            !problem ||
            typeof problem !== 'object' ||
            Array.isArray(problem) ||
            Object.keys(problem).sort().join() !== 'error,quota' ||
            code !== 'QUOTA_EXCEEDED' ||
            !refusalQuotas.includes(problem.quota)
          )
            throw new Failure(0, 'INVALID_RESPONSE');
          const refusal = new Failure(429, 'QUOTA_EXCEEDED');
          refusal.quota = problem.quota;
          throw refusal;
        }
        // The cap on requests in flight (S04-G) is exactly {error:'OVERLOADED'} with status 503; it is not the authorization source's 503.
        if (code === 'OVERLOADED') {
          if (
            response.status !== 503 ||
            !problem ||
            typeof problem !== 'object' ||
            Array.isArray(problem) ||
            Object.keys(problem).join() !== 'error'
          )
            throw new Failure(0, 'INVALID_RESPONSE');
          throw new Failure(503, 'OVERLOADED');
        }
        const refusal = new Failure(response.status, code, detail, problems, file);
        // L2: why a label was refused, in the words of the platform or of PHI.
        if (path.startsWith('/labels') && window.reportingLabelRefusal)
          refusal.label = window.reportingLabelRefusal.read(problem);
        // S24-B: which document of a plan the refusal is about, by its place, and how many a plan that is too large would have.
        for (const k of ['item', 'count'])
          if (problem && Number.isSafeInteger(problem[k]) && problem[k] >= 0) refusal[k] = problem[k];
        // ADR 0041: which of several documents that were filled in it is about, or everything that is wrong with them.
        if (window.reportingFillModel && path.startsWith('/fill'))
          Object.assign(refusal, window.reportingFillModel.refusal(problem));
        throw refusal;
      }
      if (settings.binary) {
        const media = response.headers.get('Content-Type') || '';
        if (settings.binary.endsWith('/') ? !media.startsWith(settings.binary) : media !== settings.binary)
          throw new Failure(409, 'INTEGRITY_FAILURE');
        const expected = response.headers.get('X-Content-SHA256');
        if (!/^[a-f0-9]{64}$/.test(expected || '') || !window.crypto.subtle)
          throw new Failure(409, 'INTEGRITY_FAILURE');
        const actual = Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256', bytes)))
          .map(b => b.toString(16).padStart(2, '0'))
          .join('');
        if (epoch !== state.epoch) throw new Stale();
        if (actual !== expected) throw new Failure(409, 'INTEGRITY_FAILURE');
        // A picture of one page says which one it is, and of how many.
        if (settings.facts)
          Object.assign(settings.facts, {
            page: Number(response.headers.get('X-Page')),
            pages: Number(response.headers.get('X-Pages')),
          });
        return bytes;
      }
      if (!response.headers.get('Content-Type')?.includes('application/json')) throw new Failure(0, 'INVALID_RESPONSE');
      try {
        return JSON.parse(new TextDecoder().decode(bytes));
      } catch (_) {
        throw new Failure(0, 'INVALID_RESPONSE');
      }
    } finally {
      clearTimeout(timer);
      state.controllers.delete(controller);
    }
  }
  async function request(path, options) {
    if (!state.token) throw new Stale();
    const used = state.token,
      epoch = state.epoch;
    try {
      return await attempt(path, options, used);
    } catch (error) {
      if (!(error instanceof Unauthorized)) throw error;
      // Embedded: a refused token is asked of the parent once; the request is retried once with the fresh one. A second 401 is signed out.
      if (embedded && (await refreshToken(used, epoch))) {
        try {
          return await attempt(path, options, state.token);
        } catch (second) {
          if (!(second instanceof Unauthorized)) throw second;
        }
      }
      if (epoch !== state.epoch) throw new Stale();
      disconnect(embedded ? '登录已失效，请按“重新登录”。' : '登录已失效，请重新登录。');
      if (embed) embed.error('UNAUTHENTICATED');
      throw new Stale();
    }
  }
  let refreshing = null;
  // Embed: a request was refused with 401. One fresh token is asked of the parent and waited for (a request that finds the token already
  // replaced just retries); false when none comes, or when it is not the same user's.
  function refreshToken(failed, epoch) {
    if (!embed || epoch !== state.epoch) return Promise.resolve(false);
    if (state.token && state.token !== failed) return Promise.resolve(true);
    if (!refreshing)
      refreshing = (async () => {
        try {
          const fresh = await embed.refresh(failed);
          return !!fresh && (await adoptToken(fresh, epoch));
        } finally {
          refreshing = null;
        }
      })();
    return refreshing;
  }
  // Embed: may this token replace the one in use? It must be accepted for /session and name the same user (tenant, issuer, subject) as the session
  // on the page. Another user's token is not a refresh: the page starts over with it, so that nothing of the previous user stays on screen.
  async function adoptToken(token, epoch) {
    let session;
    try {
      session = await attempt('/session', undefined, token);
    } catch (_) {
      return false;
    }
    if (epoch !== state.epoch || !embed) return false;
    const known = state.session && state.session.identity,
      now = session && session.identity;
    if (
      known &&
      (!now || now.tenant !== known.tenant || now.issuer !== known.issuer || now.subject !== known.subject)
    ) {
      start(token);
      return false;
    }
    state.token = token;
    embed.expect(token);
    return true;
  }
  // A token the parent sent unasked (the first one, a refresh it chose to push, one after being signed out).
  function embedToken(token) {
    if (state.starting) return;
    if (!state.session) {
      start(token);
      return;
    }
    adoptToken(token, state.epoch);
  }
  // The class of a failure, for the parent: a closed code, never the server's text.
  function embedCode(error) {
    if (['RESOURCE_UNAVAILABLE', 'INVALID_RESPONSE', 'INTEGRITY_FAILURE'].includes(error.code)) return error.code;
    return (
      {401: 'UNAUTHENTICATED', 403: 'FORBIDDEN', 404: 'NOT_FOUND', 503: 'UNAVAILABLE'}[error.status] || 'REQUEST_FAILED'
    );
  }
  // Template saves and publishes, and issues, are told to the parent by id and number only.
  function announce(path, options, value) {
    if (!options || options.method !== 'POST' || !value || typeof value !== 'object') return;
    if (path === '/document-templates') {
      embed.event('saved', {template_id: value.id, version: value.version});
      return;
    }
    const release = /^\/document-templates\/([a-f0-9]{32})\/release$/.exec(path);
    if (release && options.body && options.body.action === 'publish')
      embed.event('published', {template_id: release[1], version: value.published_version});
  }
  // The navigation of a phone slides over the page and goes with the choice, the scrim or Esc; at the other widths it is always there and
  // this changes nothing.
  function navigation(open) {
    if (embedded || document.body.classList.contains('nav-open') === open) return;
    document.body.classList.toggle('nav-open', open);
    $('nav-scrim').hidden = !open;
    $('nav-toggle').setAttribute('aria-expanded', String(open));
    document.querySelector('.shell').inert = open;
    if (open) (document.querySelector('.app-rail .nav-item.active') || $('app-rail')).focus();
    else $('nav-toggle').focus();
  }
  // The pages that work on the chosen data show it in the header; on the others it would say something of no use there.
  const dataPages = ['dashboard', 'documents']; // 自助查询 has the form itself
  let drawerAsked = false;
  // detail: what the page is opened with (S09-G: the issue page takes the template to preselect, {id, space}; S28-C: a report takes the
  // job of a run to show). The first page is the reports' (S28-C, ADR 0031 decision 6), and each report has its own address under it.
  function openPage(page, detail) {
    if (embedded) return;
    // What was said of the page one leaves is not of the next, unless it was said on the way there.
    if (Date.now() - noticed > 1500) $('notice').hidden = true;
    for (const d of drawers) d.close();
    navigation(false);
    const asked = page,
      address = reports && reports.address(page) ? page : '';
    if (address) page = 'reports';
    if (!pages[page] || !$('page-' + page)) page = asked === 'catalog' || !reports ? 'workspace' : 'reports';
    for (const name of Object.keys(pages)) $('page-' + name).hidden = name !== page;
    document.querySelectorAll('.nav-item').forEach(b => {
      const active = b.dataset.page === page;
      b.classList.toggle('active', active);
      if (active) b.setAttribute('aria-current', 'page');
      else b.removeAttribute('aria-current');
    });
    $('shell-label').textContent = pages[page];
    document.title = 'IDP Reporting · ' + pages[page];
    history.replaceState(null, '', '#' + (address || page));
    $('sh-data-chip').hidden = !dataPages.includes(page) || (page === 'documents' && fillOpen());
    document.body.classList.toggle('studio-on', page === 'documents');
    document.body.classList.toggle('library-on', page === 'library');
    document.body.classList.toggle('board-on', page === 'dashboard');
    placeNotice(page);
    if (page === 'reports' && reports && state.session) reports.show(address, detail);
    if (page === 'library' && library && state.session) library.show(detail && detail.fill === true);
    if (page === 'boards' && boardHome && state.session) boardHome.show();
    if (page === 'dashboard' && board) board.show();
    // What is open in a studio is a place of its own in the navigation, from the first time it is there until the sign-out.
    if (page === 'documents' && (state.lastResult || fillOpen())) $('nav-documents').hidden = false;
    if (page === 'dashboard' && state.lastResult) $('nav-dashboard').hidden = false;
    if (page === 'audit' && state.session) loadAudit(false).catch(error => fail(error, mark(), {label: '操作记录'}));
    if (page === 'schedules' && state.session) loadSchedules().catch(error => fail(error, mark(), {label: '定时报表'}));
    if (page === 'datasets' && datasets && state.session) datasets.show();
    if (page === 'labels' && labels && state.session) labels.show();
    if (page === 'fills' && fills && state.session)
      fills.show(detail && isID(detail.id) ? {id: detail.id, space: detail.space === 'team' ? 'team' : 'own'} : null);
    if (page === 'admin' && state.session) loadAdmin().catch(error => fail(error, mark(), {label: '连接与权限'}));
    if (page === 'issue' && issuePage && state.session)
      issuePage.show(detail && typeof detail === 'object' && typeof detail.id === 'string' ? detail : null);
    if (asked === 'catalog' && !embedded) {
      if (state.session) setTimeout(() => drawer.open($('sh-data-chip')), 0);
      else drawerAsked = true;
    }
  }
  function selected() {
    return state.datasets.find(d => d.dataset.id + '@' + d.dataset.version === $('query-dataset').value);
  }
  function datasetTitle(d) {
    if (d.name) return d.name; // S31-B: a dataset made in the platform has one
    const labels = d.columns.filter(c => ['decimal', 'integer'].includes(c.type)).map(c => c.label);
    return labels.length ? labels.join(' / ') : d.dataset.id;
  }
  // S20-B: the filters and sorts a dataset version declares (ADR 0023 decision 1) are part of the entry: a declaration that breaks the
  // ADR's rules is a catalogue the console cannot build on, like a malformed column (filters.js check; the server refuses to run it too).
  function validDataset(d) {
    return (
      d &&
      typeof d.dataset?.id === 'string' &&
      typeof d.dataset.version === 'string' &&
      Array.isArray(d.columns) &&
      d.columns.length <= 100 &&
      d.columns.every(present.validColumn) &&
      Array.isArray(d.metrics) &&
      Array.isArray(d.dimensions) &&
      typeof d.timezone === 'string' &&
      (d.name === undefined || (typeof d.name === 'string' && d.name.length <= 200)) &&
      (d.data_class === undefined || Object.hasOwn(dataClasses, d.data_class)) &&
      narrowing.check(d) !== null
    );
  }
  function dateInZone(zone) {
    try {
      const parts = new Intl.DateTimeFormat('en', {
        timeZone: zone,
        year: 'numeric',
        month: '2-digit',
        day: '2-digit',
      }).formatToParts(new Date());
      const get = t => parts.find(p => p.type === t).value;
      return get('year') + '-' + get('month') + '-' + get('day');
    } catch (_) {
      return '';
    }
  }
  function queryChanged() {
    if (state.catalogLoading) return;
    state.view++;
    clearResult();
    renderFields();
    const d = selected();
    $('query-timezone').textContent = d?.timezone || '—';
    $('query-currency').textContent = d?.currency_policy
      ? d.currency_policy.id + ' @ ' + d.currency_policy.version
      : '无换算政策';
    $('query-shape').textContent = d
      ? d.dimensions.length + ' 个维度 / ' + d.metrics.length + ' 个指标'
      : '选择数据集后显示批准组合';
  }
  // S07-H (ADR 0011 decision 6): the data centre's column table is the data drawer's, for the dataset chosen in the query panel.
  function renderCatalog() {
    renderFields();
  }
  function renderFields() {
    const list = $('sh-fields-list'),
      meta = $('sh-fields-meta');
    if (!list || !meta) return;
    list.replaceChildren();
    const d = selected();
    if (!d) {
      list.hidden = true;
      meta.textContent = state.catalogLoading
        ? '正在读取可用的数据集…'
        : state.session
          ? state.datasets.length
            ? '选择数据集后显示字段、类型与币种。'
            : '您还没有可用数据集。'
          : '登录后显示可用的数据集。';
      return;
    }
    meta.textContent =
      datasetTitle(d) +
      ' · ' +
      d.dataset.id +
      ' · v' +
      d.dataset.version +
      ' · ' +
      d.dimensions.length +
      ' 个维度 · ' +
      d.metrics.length +
      ' 个指标 · 已发布组合';
    const head = node('div', undefined, 'column-line');
    head.append(node('b', '字段'), node('code', '类型 · 币种或单位'));
    list.append(head);
    for (const c of d.columns) {
      const line = node('div', undefined, 'column-line');
      const type = node(
        'code',
        typeName(c.type) + (c.currency ? ' · ' + c.currency : '') + (c.unit ? ' · ' + c.unit : '')
      );
      // S26-C: a metric that its source does not declare to be a sum has no subtotal, no carried sum and no pie; the list of fields says so.
      if (present.metric(c, d) && !present.summed(c, d)) type.append(' ', node('small', '不相加', 'pill neutral'));
      type.title = c.type;
      line.append(node('b', c.label), type);
      list.append(line);
    }
    list.hidden = false;
  }
  // The column types of the catalogue (docs/s00/INTERFACES.md) in the user's words; an unknown type is shown as it comes (S09-C).
  const typeNames = {
    string: '文本',
    decimal: '小数',
    integer: '整数',
    date: '日期',
    datetime: '日期时间',
    time: '时间',
    boolean: '是/否',
    text: '文本',
  };
  function typeName(type) {
    return Object.hasOwn(typeNames, type) ? typeNames[type] : type;
  }
  // ADR 0016 (S10-B): each product of the session and what its catalog answered: the list on 系统状态 and the marks of the product select.
  // A catalog read is the source's own answer for this identity (DescribeCatalog), cached as loadProduct caches it.
  function connectionState(error) {
    if (!error) return null;
    if (error.code === 'INVALID_RESPONSE') return {tone: 'danger', text: '回答无法验证'};
    if (error.status === 403) return {tone: 'danger', text: '来源拒绝访问'};
    if (
      error.status === 0 ||
      error.status === 502 ||
      error.status === 503 ||
      error.status === 504 ||
      error.name === 'AbortError'
    )
      return {tone: 'warning', text: '来源暂时不可用'};
    return {tone: 'danger', text: '无法读取（' + (error.code || error.status) + '）'};
  }
  function renderConnections() {
    const list = $('connection-list');
    if (!list) return;
    list.replaceChildren();
    const products = state.session ? state.session.integrations : [];
    if (!products.length) {
      list.append(node('li', '您没有可用的数据来源。请联系平台运营方：先为租户配置连接，再把产品加入账号权限。'));
      return;
    }
    for (const id of products) {
      const row = node('li');
      const name = node('code', id);
      const known = state.connections.get(id);
      const badge = known
        ? known.ok
          ? node('span', '可用 · ' + known.count + ' 个数据集', 'badge')
          : node('span', known.state.text, 'badge ' + known.state.tone)
        : node('span', '检查中…', 'badge neutral');
      row.append(name);
      if (known && known.data) row.append(node('span', dataClasses[known.data], 'connection-data'));
      row.append(badge);
      list.append(row);
    }
    if (state.admin) renderAdmin();
    for (const option of $('query-product').options) {
      const known = state.connections.get(option.value);
      option.textContent = known && !known.ok ? option.value + '（' + known.state.text + '）' : option.value;
    }
  }
  async function checkConnections(fresh) {
    const epoch = state.epoch,
      products = state.session ? state.session.integrations.slice() : [];
    if (fresh) state.connections.clear();
    renderConnections();
    for (const id of products) {
      let entry;
      try {
        let datasets = fresh ? undefined : state.catalogs.get(id);
        if (!datasets) datasets = await request('/catalog?integration_id=' + encodeURIComponent(id));
        if (!Array.isArray(datasets) || datasets.length > 100 || !datasets.every(validDataset))
          throw new Failure(0, 'INVALID_RESPONSE');
        if (epoch !== state.epoch) return;
        if (!state.catalogs.has(id)) state.catalogs.set(id, datasets);
        entry = {ok: true, count: datasets.length, data: datasets.length ? datasets[0].data_class : undefined};
      } catch (error) {
        if (error instanceof Stale || epoch !== state.epoch) return;
        entry = {ok: false, state: connectionState(error)};
      }
      state.connections.set(id, entry);
      renderConnections();
    }
  }
  // S12-B (ADR 0018): the audit of people's actions. Everyone reads their own; an administrator may read the tenant's, each with its subject.
  const auditActions = {
    'design.change': '保存设计',
    'design.release': '发布或撤回',
    'issue.submit': '提交正式出具',
    'issue.cancel': '作废正式出具',
    'export.submit': '提交导出',
    'report.print': '打印单据',
    'label.print': '打印标签',
    'fill.output': '生成填写的单据',
    'artifact.download': '下载文件',
    'role.refused': '被角色拒绝',
    'schedule.change': '更改定时报表',
    'schedule.run': '定时运行',
  };
  const auditKinds = {
    layout: '表格样式',
    dashboard: '看板',
    template: '单据模板',
    background: '页面底图',
    image: '图片',
    issue: '正式出具',
    export: '导出',
    artifact: '文件',
    route: '操作',
    schedule: '定时报表',
    report: '报表',
    label: '标签',
    fill: '填写的单据',
    dataset: '数据集',
    file: '数据表',
  };
  const auditOutcomes = {requested: '已申请', succeeded: '成功', refused: '被拒绝', failed: '失败'};
  const datasetID = /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/, // direct.ValidID: the name a modeler gave a dataset or a table
    namedKinds = ['dataset', 'file'];
  function checkAudit(list) {
    if (!Array.isArray(list) || list.length > 200) throw new Failure(0, 'INVALID_RESPONSE');
    for (const e of list)
      if (
        !e ||
        !isID(e.id) ||
        typeof e.at !== 'string' ||
        !auditActions[e.action] ||
        !auditKinds[e.object_kind] ||
        !auditOutcomes[e.outcome] ||
        (e.subject !== undefined && (typeof e.subject !== 'string' || e.subject.length > 256)) ||
        (e.object_id !== undefined &&
          !(namedKinds.includes(e.object_kind) ? datasetID.test(e.object_id) : isID(e.object_id)))
      )
        throw new Failure(0, 'INVALID_RESPONSE');
  }
  function renderAudit() {
    const a = state.audit,
      tenant = a.scope === 'tenant';
    $('audit-title').textContent = tenant ? '全租户操作' : '我的操作';
    $('audit-lead').textContent = tenant ? '当前租户所有人的操作，最新在前（仅管理员可见）。' : '您的操作，最新在前。';
    $('audit-who-head').hidden = !tenant;
    $('audit-empty').hidden = a.events.length > 0;
    $('audit-table-wrap').hidden = a.events.length === 0;
    $('audit-more').hidden = !a.more;
    const body = $('audit-body');
    body.replaceChildren();
    // What must not run unrecorded is recorded twice, asked for and then ended. A person reads one line, how it ended.
    const ended = new Set();
    for (const e of a.events) {
      const of = [e.subject, e.action, e.object_kind, e.object_id].join(' ');
      if (e.outcome !== 'requested') ended.add(of);
      else if (ended.delete(of)) continue;
      const row = node('tr');
      const when = new Date(e.at);
      row.append(node('td', isNaN(when) ? e.at : when.toLocaleString('zh-CN', {hour12: false})));
      if (tenant) row.append(node('td', e.subject || ''));
      row.append(node('td', auditActions[e.action]));
      const what = node('td', auditKinds[e.object_kind]);
      if (e.object_id) {
        // By its name where the person can read it; the id is in the title, and stands where there is none.
        const known = a.names.get(e.object_id) || (namedKinds.includes(e.object_kind) ? e.object_id : ''),
          small = node(
            'small',
            known ? ' ' + known : ' 编号 ' + e.object_id.slice(0, 8),
            known ? 'audit-name' : 'task-id'
          );
        if (known) small.setAttribute('translate', 'no');
        small.title = e.object_id;
        what.append(small);
      }
      row.append(what);
      const result = node('td');
      result.append(
        node(
          'span',
          auditOutcomes[e.outcome],
          'badge' + (e.outcome === 'succeeded' ? '' : e.outcome === 'requested' ? ' neutral' : ' danger')
        )
      );
      row.append(result);
      body.append(row);
    }
  }
  let auditReads = 0;
  async function loadAudit(more) {
    const epoch = state.epoch,
      read = ++auditReads,
      a = state.audit,
      before = more ? a.more : '';
    if (more && !before) return;
    const list = await request(
      '/audit?limit=50' + (a.scope ? '&scope=' + a.scope : '') + (before ? '&before=' + before : '')
    );
    if (epoch !== state.epoch || read !== auditReads) throw new Stale();
    checkAudit(list);
    a.events = more ? a.events.concat(list.filter(e => !a.events.some(x => x.id === e.id))) : list;
    a.more = list.length === 50 ? list.at(-1).id : '';
    renderAudit();
    if (!more) nameAudit(epoch);
  }
  // The names of what the records are about, from the lists the person may read; one that does not answer names nothing.
  async function nameAudit(epoch) {
    const kinds = new Set(state.audit.events.map(e => e.object_kind)),
      names = state.audit.names,
      asked = [
        ['template', '/document-templates'],
        ['template', '/team/document-templates'],
        ['dashboard', '/dashboards'],
        ['dashboard', '/team/dashboards'],
        ['layout', '/layouts'],
        ['report', '/reports'],
        ['report', '/team/reports'],
        ['label', '/labels'],
        ['fill', '/fills'],
        ['schedule', '/schedules'],
        ['issue', '/issues?limit=100'],
      ].filter(([kind]) => kinds.has(kind));
    await Promise.all(
      asked.map(async ([, path]) => {
        try {
          const answer = await request(path),
            list = answer && !Array.isArray(answer) ? answer[path.split('/').pop()] : answer;
          if (epoch !== state.epoch || !Array.isArray(list)) return;
          for (const v of list) {
            const id = v && (v.id || v.schedule_id || v.issue_id),
              name = v && (v.number ? 'No. ' + v.number : v.name || v.title);
            if (isID(id) && typeof name === 'string' && name && [...name].length <= 200) names.set(id, name);
          }
        } catch (error) {
          // Not this person's to read, or not answered: the ids stand.
        }
      })
    );
    if (epoch === state.epoch && !$('page-audit').hidden) renderAudit();
  }
  // ---- S18-A: the scheduled reports (S16-A's routes): the person's own schedules, their runs, and a new one from the current query ----
  const scheduleStates = {active: '运行中', paused: '已暂停'};
  const runStates = {
    due: '等待运行',
    snapshot: '正在取数',
    export: '正在导出',
    succeeded: '成功',
    failed: '失败',
    refused: '被拒绝',
    cancelled: '已取消',
  };
  const deliveryStates = {none: '未配置推送', pending: '等待推送', delivered: '已推送', failed: '推送失败'};
  const weekdays = ['', '星期一', '星期二', '星期三', '星期四', '星期五', '星期六', '星期日'];
  const asOfRules = {run_date: '运行当天', previous_day: '运行日的前一天', fixed: '固定数据日期'};
  // A moment on the person's own clock; what runs by a clock of its own (a schedule) is told on that one.
  function when(text, zone) {
    const at = new Date(text);
    if (isNaN(at)) return text || '—';
    try {
      return at.toLocaleString('zh-CN', {hour12: false, ...(zone ? {timeZone: zone} : {})});
    } catch (error) {
      return at.toLocaleString('zh-CN', {hour12: false});
    }
  }
  function recurrenceText(c) {
    const at = c.at + ' · ' + c.timezone;
    if (c.frequency === 'weekly') return '每周 ' + (weekdays[c.weekday] || '?') + ' ' + at;
    if (c.frequency === 'monthly') return '每月 ' + c.day + ' 日 ' + at;
    return '每天 ' + at;
  }
  function validSchedule(v) {
    return (
      !!v &&
      isID(v.schedule_id) &&
      typeof v.name === 'string' &&
      !!scheduleStates[v.state] &&
      !!v.recurrence &&
      typeof v.recurrence.at === 'string' &&
      typeof v.recurrence.timezone === 'string' &&
      ['daily', 'weekly', 'monthly'].includes(v.recurrence.frequency) &&
      (v.report === undefined
        ? !!asOfRules[v.as_of] && !!v.query && !!v.query.dataset
        : v.query === undefined && v.as_of === undefined && validScheduledReport(v.report))
    );
  }
  // S28-E: a schedule names a report in place of a query: which one, and the values its owner gave.
  function validScheduledReport(v) {
    return (
      !!v &&
      isID(v.id) &&
      (v.space === undefined || v.space === 'team') &&
      typeof v.name === 'string' &&
      !!v.name &&
      (v.parameters === undefined ||
        (Array.isArray(v.parameters) &&
          v.parameters.length <= 32 &&
          v.parameters.every(
            p =>
              !!p &&
              typeof p.id === 'string' &&
              (p.label === undefined || typeof p.label === 'string') &&
              (p.relative === undefined || typeof p.relative === 'string') &&
              (p.values === undefined || (Array.isArray(p.values) && p.values.every(x => typeof x === 'string')))
          )))
    );
  }
  const reportAddress = v => 'reports/' + (v.space === 'team' ? 'team' : 'my') + '/' + v.id;
  const reportVersionRule = team => (team ? '每次运行当时已发布的版本' : '每次运行您保存的最新版本');
  // What stopped a run of a report, in words, where a person can do something about it.
  const reportRunWords = {
    REPORT_WITHDRAWN: '报表已撤回发布或已删除。',
    REPORT_PARAMETERS_CHANGED: '报表的条件变了：请打开报表，按现在的条件重新设一个定时，再删除这一个。',
    REPORT_FORMAT_REMOVED: '报表不再提供这种文件：请打开报表重新设一个定时，再删除这一个。',
    REPORT_DOES_NOT_FIT: '报表与现在的数据集不再相符，等设计者更新并发布后会继续运行。',
  };
  function validRun(v) {
    return (
      !!v &&
      isID(v.run_id) &&
      !!runStates[v.state] &&
      !!deliveryStates[v.delivery] &&
      (v.snapshot_id === undefined || isID(v.snapshot_id)) &&
      (v.artifact_id === undefined || isID(v.artifact_id)) &&
      (v.expired === undefined || (v.expired === true && v.state === 'succeeded')) &&
      (v.report === undefined || (validReportRun(v.report) && isID(v.snapshot_job_id))) &&
      window.reportingServedUntil.valid(v)
    );
  }
  function renderSchedules() {
    const sc = state.schedules;
    $('schedules-off').hidden = !sc.off;
    $('schedules-panel').hidden = sc.off;
    $('schedules-new').disabled = sc.off || !state.session;
    $('schedules-empty').hidden = sc.list.length > 0;
    $('schedules-table-wrap').hidden = sc.list.length === 0;
    if ($('schedule-from-result')) $('schedule-from-result').hidden = sc.off || !state.session || embedded;
    const body = $('schedules-body');
    body.replaceChildren();
    for (const v of sc.list) {
      const row = node('tr');
      const name = node('td');
      name.append(node('b', v.name));
      name.title = v.schedule_id;
      // S20-B: a schedule of a narrowed query says so, the fields by the labels of the product's catalogue where the console has it.
      const data = v.report
        ? node('td')
        : node(
            'td',
            [
              datasetName(v.query.dataset),
              (v.query.company_ids || []).map(companyName).join('、'),
              ...narrowing.words(v.query, knownColumns(v.query)).parts,
            ].join(' · ')
          );
      if (v.report) {
        const link = node('a', '报表“' + v.report.name + '”');
        link.href = '#' + reportAddress(v.report);
        data.append(link);
        const given = (v.report.parameters || []).map(p => reports.given(p)).join('；');
        if (given) data.append(node('span', given, 'sc-note'));
      }
      data.append(
        node(
          'small',
          (v.report ? reportVersionRule(v.report.space === 'team') : asOfRules[v.as_of]) +
            (v.export_format ? ' · ' + (exportFormats[v.export_format] || {label: v.export_format}).label : ''),
          'sc-note'
        )
      );
      const status = node('td');
      status.append(node('span', scheduleStates[v.state], 'badge' + (v.state === 'active' ? '' : ' neutral')));
      const actions = node('td');
      actions.append(button('运行记录', () => perform(() => loadRuns(v.schedule_id), {label: '运行记录'})));
      actions.append(
        v.state === 'active'
          ? button('暂停', () => perform(() => setScheduleState(v.schedule_id, 'pause'), {label: '暂停定时报表'}))
          : button('恢复', () => perform(() => setScheduleState(v.schedule_id, 'resume'), {label: '恢复定时报表'}))
      );
      actions.append(
        button(
          '删除',
          () => {
            if (window.confirm('删除定时报表「' + v.name + '」？已有的运行记录与结果保留到各自过期。'))
              perform(() => setScheduleState(v.schedule_id, 'delete'), {label: '删除定时报表'});
          },
          'danger'
        )
      );
      row.append(
        name,
        data,
        node('td', recurrenceText(v.recurrence)),
        node('td', v.state === 'active' ? when(v.next_run_at, v.recurrence.timezone) : '—'),
        status,
        actions
      );
      body.append(row);
    }
    renderRuns();
  }
  function renderRuns() {
    const sc = state.schedules,
      panel = $('schedule-runs-panel');
    const owner = sc.list.find(v => v.schedule_id === sc.runsOf);
    panel.hidden = !owner;
    if (!owner) return;
    $('schedule-runs-title').textContent = '运行记录：' + owner.name;
    $('schedule-runs-empty').hidden = sc.runs.length > 0;
    $('schedule-runs-wrap').hidden = sc.runs.length === 0;
    const body = $('schedule-runs-body');
    body.replaceChildren();
    for (const run of sc.runs) {
      const row = node('tr');
      const result = node('td');
      result.append(
        node(
          'span',
          runStates[run.state],
          'badge' +
            (run.state === 'succeeded'
              ? ''
              : ['due', 'snapshot', 'export'].includes(run.state)
                ? ' neutral'
                : run.state === 'cancelled'
                  ? ' neutral'
                  : ' danger')
        )
      );
      if (run.error_code) {
        result.title = run.error_code;
        result.append(
          node('small', reportRunWords[run.error_code] || jobFailures[run.error_code] || run.error_code, 'sc-note')
        );
      }
      if (run.report) result.append(node('small', '报表版本 ' + run.report.version, 'sc-note'));
      const delivery = node('td');
      delivery.append(
        node(
          'span',
          deliveryStates[run.delivery],
          'badge' + (run.delivery === 'delivered' ? '' : run.delivery === 'failed' ? ' danger' : ' neutral')
        )
      );
      const actions = node('td');
      // S25-C: what a run left is served until its time; after it the run and its ids stay, without a button that could only be refused.
      const served = run.state === 'succeeded' && !run.expired;
      if (run.expired) actions.append(node('span', '已过期并清除', 'badge neutral expired'));
      if (run.snapshot_id && served)
        actions.append(
          button('查看结果', () =>
            perform(
              async m => {
                if (run.report) {
                  const job = await refreshJob(run.snapshot_job_id);
                  if (!current(m)) throw new Stale();
                  openPage(reportAddress(run.report), {job});
                  return;
                }
                const query = copy(owner.query);
                if (run.as_of) query.as_of = run.as_of;
                await loadSnapshot(run.snapshot_id, query, m, true);
                if (current(m)) openPage('workspace');
              },
              {label: '定时运行结果'}
            )
          )
        );
      if (run.artifact_id && served)
        actions.append(
          button('下载', () =>
            perform(m => download(run.artifact_id, m, run.export_format === 'xlsx' ? undefined : run.export_format), {
              label: '定时运行下载',
            })
          )
        );
      const until = window.reportingServedUntil.note(run, !!run.artifact_id);
      if (until) actions.append(until);
      row.append(node('td', when(run.due_at)), node('td', run.as_of || '—'), result, delivery, actions);
      body.append(row);
    }
  }
  let scheduleReads = 0;
  async function loadSchedules() {
    const epoch = state.epoch,
      read = ++scheduleReads;
    let list;
    try {
      list = await request('/schedules?limit=100');
    } catch (error) {
      if (error && error.status === 404 && epoch === state.epoch) {
        state.schedules = {list: [], loaded: true, off: true, runsOf: '', runs: []};
        renderSchedules();
        return;
      }
      throw error;
    }
    if (epoch !== state.epoch || read !== scheduleReads) throw new Stale();
    if (!Array.isArray(list) || list.length > 100 || !list.every(validSchedule))
      throw new Failure(0, 'INVALID_RESPONSE');
    const sc = state.schedules;
    sc.list = list.filter(v => v.state !== 'deleted');
    sc.loaded = true;
    sc.off = false;
    if (!sc.list.some(v => v.schedule_id === sc.runsOf)) sc.runsOf = '';
    renderSchedules();
    learnCompanies(sc.list.map(v => v.integration_id)).then(learnt => learnt && renderSchedules());
    if (sc.runsOf) await loadRuns(sc.runsOf);
  }
  async function loadRuns(id) {
    const epoch = state.epoch;
    const list = await request('/schedules/' + id + '/runs?limit=50');
    if (epoch !== state.epoch) throw new Stale();
    if (!Array.isArray(list) || list.length > 100 || !list.every(validRun)) throw new Failure(0, 'INVALID_RESPONSE');
    state.schedules.runsOf = id;
    state.schedules.runs = list;
    renderRuns();
  }
  async function setScheduleState(id, action) {
    const epoch = state.epoch;
    await request('/schedules/' + id + (action === 'delete' ? '' : '/' + action), {
      method: action === 'delete' ? 'DELETE' : 'POST',
    });
    if (epoch !== state.epoch) throw new Stale();
    notify({pause: '定时报表已暂停。', resume: '定时报表已恢复。', delete: '定时报表已删除。'}[action], 'success');
    if (action === 'delete' && state.schedules.runsOf === id) state.schedules.runsOf = '';
    await loadSchedules();
  }
  // The dialog takes the current query (the workbench's dataset, companies, fields and as_of), or the report on show with the conditions its
  // reader gave (S28-E): the person never retypes a query.
  const scheduleDialog = makeDrawer('sc-d-new', [], () => $('sc-name'));
  let scheduleKey = '',
    scheduledReport = null; // {id, space, name, version, parameters, words, dates, zone, formats} or null: the current query
  function scheduleFormats() {
    const select = $('sc-format');
    const formats = scheduledReport
      ? scheduledReport.formats
      : state.capabilities && Array.isArray(state.capabilities.formats)
        ? state.capabilities.formats
        : ['xlsx'];
    select.replaceChildren(node('option', scheduledReport ? '不生成文件' : '只取数，不导出'));
    select.options[0].value = '';
    for (const f of formats)
      if (exportFormats[f]) {
        const o = node('option', exportFormats[f].label);
        o.value = f;
        select.append(o);
      }
  }
  function scheduleFields() {
    const f = $('sc-frequency').value;
    $('sc-weekday-field').hidden = f !== 'weekly';
    $('sc-day-field').hidden = f !== 'monthly';
  }
  function openScheduleDialog(from, report) {
    if (!report && (!state.query || !state.lastResult)) {
      notify(
        '打开一张报表，填好条件后按“设为定时”；没有合适的报表时，在自助查询里查询一次，再按结果上方的“设为定时”。',
        ''
      );
      openPage('reports');
      return;
    }
    scheduledReport = report || null;
    $('sc-lead').textContent = report
      ? '按这张报表和现在填的条件定时运行；每次运行以您的身份重新读取业务系统'
      : '使用当前查询的数据集、公司与字段；每次运行以您的身份重新读取业务系统';
    // A report's date is one of its conditions; the rule of a query's as-of date is not asked.
    $('sc-asof-field').hidden = !!report;
    $('sc-dates').hidden = !report || !report.dates.length;
    $('sc-dates').textContent =
      report && report.dates.length
        ? report.dates.map(label => '“' + label + '”').join('、') +
          ' 填的是固定日期，每次运行都一样。要随运行日变化，请先在报表里改选“今天”“上月”这样的相对日期。'
        : '';
    if (report) {
      $('sc-query').textContent = [
        '报表“' + report.name + '”',
        reportVersionRule(report.space === 'team'),
        ...report.words,
      ].join(' · ');
      $('sc-name').value = report.name.slice(0, 80);
      $('sc-timezone').value = report.zone;
      showScheduleDialog(from);
      // Whoever schedules a report wants its file: the first one the report offers.
      if (report.formats.length) $('sc-format').value = report.formats[0];
      return;
    }
    const q = state.query;
    const data =
      '数据：' +
      datasetName(q.dataset) +
      ' · ' +
      companies.text(q.company_ids, q.integration_id) +
      ' · 当前数据日期 ' +
      q.as_of;
    // S20-B: the schedule runs this query with its filters and its order; the line names them as the chip does.
    $('sc-query').textContent = [data, ...narrowing.words(q, state.lastResult.columns).parts].join(' · ');
    $('sc-name').value = datasetName(q.dataset);
    $('sc-timezone').value = q.timezone || 'Asia/Shanghai';
    showScheduleDialog(from);
  }
  function showScheduleDialog(from) {
    $('sc-error').hidden = true;
    scheduleFormats();
    scheduleFields();
    scheduleKey = crypto.randomUUID();
    scheduleDialog.open(from);
  }
  function scheduleInput() {
    const name = $('sc-name').value.trim(),
      frequency = $('sc-frequency').value,
      at = $('sc-at').value,
      timezone = $('sc-timezone').value.trim();
    if (!name || name.length > 80) return '名称须为 1–80 个字符。';
    // The server counts bytes; forty Chinese characters are its bound.
    if (new TextEncoder().encode(name).length > 120) return '名称太长：最多 40 个汉字或 120 个字母。';
    if (!/^([01][0-9]|2[0-3]):[0-5][0-9]$/.test(at)) return '时间须为 HH:MM。';
    if (!/^(UTC|[A-Z][A-Za-z]+(\/[A-Za-z0-9_+-]+){1,2})$/.test(timezone))
      return '时区须为 IANA 名称，例如 Asia/Shanghai 或 UTC。';
    const recurrence = {frequency, at, timezone};
    if (frequency === 'weekly') recurrence.weekday = Number($('sc-weekday').value);
    if (frequency === 'monthly') {
      const day = Number($('sc-day').value);
      if (!Number.isInteger(day) || day < 1 || day > 28) return '日期须为 1–28。';
      recurrence.day = day;
    }
    const input = scheduledReport
      ? {name, report: {id: scheduledReport.id, parameters: scheduledReport.parameters}, recurrence}
      : {name, query: copy(state.query), as_of: $('sc-asof').value, recurrence};
    if (scheduledReport && scheduledReport.space === 'team') input.report.space = 'team';
    if ($('sc-format').value) input.export_format = $('sc-format').value;
    return input;
  }
  async function createSchedule(m) {
    const input = scheduleInput();
    if (typeof input === 'string') {
      $('sc-error').textContent = input;
      $('sc-error').hidden = false;
      return;
    }
    let made;
    try {
      made = await request('/schedules', {method: 'POST', body: input, key: scheduleKey});
    } catch (error) {
      if (error instanceof Stale) throw error;
      // 404 is a deployment without schedules or, of a report, a report that is not there any more: the list tells them apart.
      const absent = error && error.status === 404;
      if (absent && scheduledReport) await loadSchedules();
      else if (absent) {
        state.schedules.off = true;
        renderSchedules();
      }
      $('sc-error').textContent = !absent
        ? errorMessage(error)
        : !state.schedules.off
          ? reportRunWords.REPORT_WITHDRAWN
          : '当前部署没有开启定时报表。';
      $('sc-error').hidden = false;
      return;
    }
    if (!current(m)) throw new Stale();
    if (!validSchedule(made)) throw new Failure(0, 'INVALID_RESPONSE');
    scheduleDialog.close();
    notify(
      '已创建定时报表「' + made.name + '」，下次运行：' + when(made.next_run_at, made.recurrence.timezone) + '。',
      'success'
    );
    openPage('schedules');
  }

  // ---- S18-B: the administrator's read-only view of the configuration in force ----
  function short(digest) {
    return typeof digest === 'string' && digest ? digest.slice(0, 12) : '—';
  }
  function renderAdmin() {
    const v = state.admin;
    for (const id of ['admin-summary', 'admin-delivery', 'admin-connections', 'admin-bindings'])
      $(id).replaceChildren();
    if (!v) return;
    addDetails('admin-summary', [
      ['租户', v.tenant],
      ['版本', v.version || '—'],
      ['启动时间', when(v.started_at)],
      ['连接摘要', short(v.connections_sha256)],
      ['权限配置摘要', short(v.bindings_sha256)],
      ['权限加载于', when(v.bindings_loaded_at)],
    ]);
    const held = state.session ? state.session.integrations : [];
    for (const c of v.connections) {
      const row = node('tr');
      const status = node('td');
      const known = state.connections.get(c.integration_id);
      status.append(
        !held.includes(c.integration_id)
          ? node('span', '没有检查（您没有权限）', 'badge neutral')
          : !known
            ? node('span', '未检查', 'badge neutral')
            : known.ok
              ? node('span', '可用 · ' + known.count + ' 个数据集', 'badge')
              : node('span', known.state.text, 'badge ' + known.state.tone)
      );
      row.append(
        node('td', c.integration_id),
        status,
        node('td', c.kept_results === undefined ? '—' : c.kept_results ? '读取过期后仍保留' : '随读取一起过期'),
        node('td', c.source_tenant),
        node('td', c.adapter)
      );
      $('admin-connections').append(row);
    }
    if (!v.connections.length) {
      const row = node('tr');
      const cell = node('td', '本租户没有数据来源。');
      cell.colSpan = 5;
      row.append(cell);
      $('admin-connections').append(row);
    }
    for (const b of v.bindings) {
      const row = node('tr');
      const roles = Array.isArray(b.roles)
        ? b.roles.map(r => roleNames[r] || r).join('、')
        : '默认（查看、设计、发布、出具）';
      // S31-A: whose rows the person may read of each product the platform reads itself.
      const companies = Object.entries(b.companies || {})
        .map(([id, list]) => id + '：' + (list[0] === EVERY_COMPANY ? '全部' : list.join('、')))
        .join('；');
      row.append(
        node('td', b.subject),
        node('td', roles, 'wrapped'),
        node('td', b.integrations.join('、') || '—', 'wrapped'),
        node('td', companies || '由业务系统决定', 'wrapped'),
        node('td', b.client_id)
      );
      $('admin-bindings').append(row);
    }
    const sc = v.schedules;
    addDetails('admin-delivery', [
      [
        '定时报表',
        sc.enabled ? '已开启' + (sc.per_identity ? ' · 每人最多 ' + sc.per_identity + ' 个' : '') : '未开启',
      ],
      // S16-C: whether the runs of this tenant go to an endpoint of its own or to the deployment's.
      [
        '推送',
        !sc.webhook
          ? '未配置'
          : sc.webhook_own
            ? '已配置 · 本租户自己的接收方 ' + (sc.webhook_host || '—')
            : '已配置 · 接收方 ' + (sc.webhook_host || '—'),
      ],
      ['浏览器登录', v.sign_in ? '已配置' : '未配置'],
    ]);
  }
  function validAdmin(v) {
    return (
      !!v &&
      typeof v.tenant === 'string' &&
      Array.isArray(v.connections) &&
      v.connections.length <= 256 &&
      v.connections.every(
        c =>
          c &&
          typeof c.integration_id === 'string' &&
          typeof c.adapter === 'string' &&
          (c.kept_results === undefined || typeof c.kept_results === 'boolean')
      ) &&
      Array.isArray(v.bindings) &&
      v.bindings.length <= 4096 &&
      v.bindings.every(b => b && typeof b.subject === 'string' && Array.isArray(b.integrations)) &&
      !!v.schedules &&
      typeof v.schedules.enabled === 'boolean'
    );
  }
  async function loadAdmin() {
    const epoch = state.epoch;
    const v = await request('/admin/configuration');
    if (epoch !== state.epoch) throw new Stale();
    if (!validAdmin(v)) throw new Failure(0, 'INVALID_RESPONSE');
    state.admin = v;
    renderAdmin();
  }
  // The company directory of a product (ADR 0015 decision 3): the verified answer, {supported: false} for a product without the capability,
  // or null when the route failed (the source's 503 among them) or answered anything but the documented shape; each of the last two leaves
  // the text field for the session. Only a lost session is passed on.
  async function askCompanies(id) {
    try {
      return companies.check(await request('/companies?integration_id=' + encodeURIComponent(id)));
    } catch (error) {
      if (error instanceof Stale) throw error;
      return null;
    }
  }
  async function loadProduct(id, refresh) {
    const epoch = state.epoch,
      operation = ++state.catalogOperation;
    state.product = id;
    state.view++;
    state.catalogLoading = true;
    clearResult();
    busy(0);
    $('query-product').value = id;
    state.datasets = [];
    renderCatalog();
    $('query-dataset').replaceChildren();
    // The companies belong to the product: the field starts over as the text field until the product's directory has answered.
    companies.show(id, null);
    // The filters and the sort belong to the dataset (S20-B): none until the product's catalogue has answered.
    narrowing.show(null);
    const active = () => epoch === state.epoch && operation === state.catalogOperation && id === state.product;
    try {
      let datasets = state.catalogs.get(id),
        directory = state.companies.get(id);
      const asks = [];
      if (!datasets || refresh)
        asks.push(request('/catalog?integration_id=' + encodeURIComponent(id)).then(v => (datasets = v)));
      // S09-D (ADR 0015 decisions 3 and 4): the product's company directory, asked with the catalogue, once per product and session
      // (刷新目录 asks again). It is advisory and fails closed: whatever does not verify leaves the text field.
      if (directory === undefined || refresh) asks.push(askCompanies(id).then(v => (directory = v)));
      await Promise.all(asks);
      if (!active()) throw new Stale();
      if (!Array.isArray(datasets) || datasets.length > 100 || !datasets.every(validDataset))
        throw new Failure(0, 'INVALID_RESPONSE');
      state.catalogs.set(id, datasets);
      state.companies.set(id, directory);
      companies.show(id, directory);
      state.datasets = datasets;
      $('query-dataset').replaceChildren();
      for (const d of datasets) {
        const option = node('option', datasetTitle(d) + ' · v' + d.dataset.version);
        option.value = d.dataset.id + '@' + d.dataset.version;
        $('query-dataset').append(option);
      }
      state.catalogLoading = false;
      renderCatalog();
      narrowing.show(selected());
      queryChanged();
      $('query-date').value = selected() ? dateInZone(selected().timezone) : '';
    } catch (error) {
      if (!active()) throw new Stale();
      throw error;
    } finally {
      if (active()) {
        state.catalogLoading = false;
        busy(0);
      }
    }
  }
  function addDetails(id, pairs) {
    const target = $(id);
    target.replaceChildren();
    for (const [label, value] of pairs) {
      const row = node('div');
      row.append(node('dt', label), node('dd', String(value)));
      target.append(row);
    }
  }
  // ---- S15-A (ADR 0019): the browser sign-in, OpenID Connect's authorization code with PKCE (S256), the code exchanged by the server ----
  // The provider cannot be called from this page (connect-src 'self'): the browser goes to its authorization endpoint by a top-level
  // navigation and comes back to /console/?code=…&state=…; the server exchanges the code (POST /sign-in/token). What must outlive that one
  // navigation, the state, the nonce and the PKCE verifier, is one session-storage entry of this tab, written just before leaving and removed
  // as the page loads again, before anything else and whether it is used or not; sign-out and a page restored from the back-forward cache remove
  // it too. Once the page runs nothing is stored: the token, like a pasted one, lives in state.token only.
  const signInKey = 'reporting-sign-in',
    signInLifetime = 10 * 60 * 1000;
  let signIn = null;
  // The addresses a sign-in comes back to: a page, or one report (S28-C).
  const pageAddress = /^(#([a-z-]{0,32}|reports\/(new|(team|my)\/[a-f0-9]{32}(\/edit)?)))?$/;
  const signInMessages = {
    state: '登录结果与本页发起的登录不符或已过期，请重新登录。',
    provider: '企业账号系统未完成登录（已取消或被拒绝），请重新登录。',
    SIGN_IN_REFUSED: '企业账号系统拒绝了此次登录结果，请重新登录。',
    SIGN_IN_REPLAYED: '此登录结果已使用过，请重新登录。',
    SIGN_IN_TOKEN_REFUSED: '企业账号系统签发的令牌不被本平台接受，请联系平台运营方。',
    unavailable: '企业账号系统暂时不可用，请稍后重试。',
    storage: '浏览器不允许本页暂存登录过程，无法使用企业账号登录。',
  };
  function forgetSignIn() {
    try {
      sessionStorage.removeItem(signInKey);
    } catch (_) {}
  }
  function base64url(bytes) {
    let text = '';
    for (const b of bytes) text += String.fromCharCode(b);
    return btoa(text).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  }
  function randomText(length) {
    const bytes = new Uint8Array(length);
    crypto.getRandomValues(bytes);
    return base64url(bytes);
  }
  // The return from the provider, read once as the page loads: the entry is removed whatever it holds, and the code and the state leave the
  // address at once (not in the history, a bookmark or a later Referer). null when this load is not a return.
  function takeSignInReturn() {
    let saved = null;
    try {
      saved = JSON.parse(sessionStorage.getItem(signInKey) || 'null');
    } catch (_) {}
    forgetSignIn();
    const params = new URLSearchParams(location.search);
    if (!['code', 'state', 'error'].some(k => params.has(k))) return null;
    const hash = saved && typeof saved.hash === 'string' && pageAddress.test(saved.hash) ? saved.hash : '';
    history.replaceState(null, '', location.pathname + hash);
    const one = k => (params.getAll(k).length === 1 ? params.get(k) : '');
    const age = saved && Number.isSafeInteger(saved.at) ? Date.now() - saved.at : -1;
    if (
      !saved ||
      typeof saved !== 'object' ||
      !['state', 'verifier', 'nonce'].every(
        k => typeof saved[k] === 'string' && /^[A-Za-z0-9_-]{22,128}$/.test(saved[k])
      ) ||
      !(age >= 0 && age < signInLifetime) ||
      one('state') !== saved.state
    )
      return {error: 'state'};
    const code = one('code');
    if (params.has('error') || !code || code.length > 2048 || !/^[\x20-\x7e]+$/.test(code)) return {error: 'provider'};
    return {code, verifier: saved.verifier, nonce: saved.nonce};
  }
  // A request of the sign-in, before there is a token: same origin, no credential, bounded.
  async function anonymous(path, body) {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), 25000);
    try {
      const response = await fetch(base + path, {
        method: body === undefined ? 'GET' : 'POST',
        headers:
          body === undefined
            ? {Accept: 'application/json'}
            : {Accept: 'application/json', 'Content-Type': 'application/json'},
        body: body === undefined ? undefined : JSON.stringify(body),
        signal: controller.signal,
        credentials: 'omit',
        cache: 'no-store',
      });
      const bytes = await readBounded(response, 64 << 10);
      let value = null;
      try {
        value = JSON.parse(new TextDecoder().decode(bytes));
      } catch (_) {}
      if (!response.ok)
        throw new Failure(response.status, value && typeof value.error === 'string' ? value.error : 'REQUEST_FAILED');
      if (!response.headers.get('Content-Type')?.includes('application/json') || !value || typeof value !== 'object')
        throw new Failure(0, 'INVALID_RESPONSE');
      return value;
    } finally {
      clearTimeout(timer);
    }
  }
  function validSignIn(c) {
    if (!c || typeof c !== 'object' || Array.isArray(c) || c.enabled !== true) return false;
    let target;
    try {
      target = new URL(c.authorization_endpoint);
    } catch (_) {
      return false;
    }
    const loopback = target.hostname === '127.0.0.1' || target.hostname === '[::1]';
    return (
      typeof c.authorization_endpoint === 'string' &&
      (target.protocol === 'https:' || (target.protocol === 'http:' && loopback)) &&
      !target.search &&
      !target.hash &&
      !target.username &&
      typeof c.client_id === 'string' &&
      /^[\x21-\x7e]{1,256}$/.test(c.client_id) &&
      typeof c.redirect_uri === 'string' &&
      typeof c.scope === 'string' &&
      /^[\x21-\x7e]+( [\x21-\x7e]+)*$/.test(c.scope) &&
      c.scope.length <= 512 &&
      (c.audience === undefined || (typeof c.audience === 'string' && /^[\x21-\x7e]{1,512}$/.test(c.audience))) &&
      c.code_challenge_method === 'S256' &&
      typeof c.paste_fallback === 'boolean'
    );
  }
  // The sign-in works only at the address the provider knows (its redirect URI is this page's).
  const signInUsable = () => !!signIn && signIn.redirect_uri === location.origin + '/console/';
  function signInError(message) {
    $('connect-error').textContent = message;
    $('connect-error').hidden = false;
  }
  // The paste form: hidden when the sign-in is on, unless the deployment keeps it (paste_fallback); the error line stays in the form.
  function showPaste(on) {
    for (const e of [$('access-token'), $('connect-button'), document.querySelector('label[for="access-token"]')])
      e.hidden = !on;
    $('sso-or').hidden = !on || !signIn;
  }
  async function setupSignIn(back) {
    $('sso-button').addEventListener('click', () => beginSignIn().catch(() => signInError(signInMessages.unavailable)));
    window.addEventListener('pageshow', event => {
      if (event.persisted) {
        forgetSignIn();
        $('sso-button').disabled = !!state.token || !signInUsable();
      }
    });
    if (back) $('sso-button').disabled = $('connect-button').disabled = true;
    let config = null;
    try {
      config = await anonymous('/sign-in');
    } catch (_) {}
    if (state.token || state.starting) return;
    if (validSignIn(config)) {
      signIn = config;
      $('sso').hidden = false;
      showPaste(config.paste_fallback);
      // The sign-in works only at the address the provider knows: the console says so instead of starting a sign-in that must fail.
      if (!back) $('sso-button').disabled = !signInUsable();
      if (!signInUsable()) {
        $('sso-button').disabled = true;
        signInError('单点登录只能从登记的地址使用，请改用此地址打开控制台：' + config.redirect_uri);
      } else if (!back && !config.paste_fallback) $('sso-button').focus();
    }
    if (!back) return;
    if (back.error) {
      $('sso-button').disabled = !signInUsable();
      $('connect-button').disabled = false;
      signInError(signInMessages[back.error]);
      return;
    }
    let answer;
    try {
      answer = await anonymous('/sign-in/token', {code: back.code, code_verifier: back.verifier, nonce: back.nonce});
    } catch (error) {
      $('sso-button').disabled = !signInUsable();
      $('connect-button').disabled = false;
      signInError(signInMessages[error.code] || signInMessages.unavailable);
      return;
    }
    if (typeof answer.access_token !== 'string' || !/^[\x21-\x7e]{1,16384}$/.test(answer.access_token)) {
      $('sso-button').disabled = !signInUsable();
      $('connect-button').disabled = false;
      signInError(signInMessages.unavailable);
      return;
    }
    return start(answer.access_token);
  }
  // Leaves for the provider: the state, the nonce and the verifier are random and new, the challenge is the verifier's SHA-256.
  async function beginSignIn() {
    if (!signInUsable() || state.token || state.starting || !window.crypto?.subtle) return;
    $('sso-button').disabled = true;
    $('connect-error').hidden = true;
    const verifier = randomText(32),
      stateValue = randomText(16),
      nonce = randomText(16);
    const digest = new Uint8Array(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(verifier)));
    const target = new URL(signIn.authorization_endpoint);
    for (const [k, v] of [
      ['response_type', 'code'],
      ['client_id', signIn.client_id],
      ['redirect_uri', signIn.redirect_uri],
      ['scope', signIn.scope],
      ...(signIn.audience ? [['audience', signIn.audience]] : []),
      ['state', stateValue],
      ['nonce', nonce],
      ['code_challenge', base64url(digest)],
      ['code_challenge_method', 'S256'],
    ])
      target.searchParams.set(k, v);
    const hash = pageAddress.test(location.hash) ? location.hash : '';
    try {
      sessionStorage.setItem(signInKey, JSON.stringify({state: stateValue, verifier, nonce, at: Date.now(), hash}));
    } catch (_) {
      forgetSignIn();
      $('sso-button').disabled = !signInUsable();
      signInError(signInMessages.storage);
      return;
    }
    const link = document.createElement('a');
    link.href = target.href;
    link.rel = 'noreferrer';
    link.click();
    // Still here after a while: the navigation did not happen; nothing stays stored.
    setTimeout(() => {
      forgetSignIn();
      if (!state.token) $('sso-button').disabled = !signInUsable();
    }, 15000);
  }
  function connect(event) {
    event.preventDefault();
    const token = $('access-token').value.trim();
    if (!token) return;
    return start(token);
  }
  // Starts a session with this token: the console's form gives it, in the embed the parent page does (embedToken).
  async function start(token) {
    disconnect();
    state.token = token;
    state.starting = true;
    if (!embedded) {
      $('connect-error').hidden = true;
      $('connect-button').disabled = true;
      $('sso-button').disabled = true;
    }
    const epoch = state.epoch;
    try {
      const session = await request('/session');
      const caps = await request('/capabilities');
      if (epoch !== state.epoch) throw new Stale();
      if (
        !session.identity ||
        !['tenant', 'issuer', 'subject'].every(k => typeof session.identity[k] === 'string' && session.identity[k]) ||
        !Array.isArray(session.integrations) ||
        session.integrations.length > 32 ||
        !session.integrations.every(i => typeof i === 'string' && i.length <= 128) ||
        !Array.isArray(caps.formats) ||
        !validQuotas(caps.quotas)
      )
        throw new Failure(0, 'INVALID_RESPONSE');
      // The embed shows one integration, the one its address names (and must be one the token's identity has).
      const offered = embedded
        ? session.integrations.filter(i => i === embedRequest.integration)
        : session.integrations;
      // ADR 0016: the server lists only the products it serves; an identity with none signs in and is told so (the embed needs its one).
      if (!offered.length && embedded) throw new Failure(403, 'AUTH_SCOPE_DENIED');
      // S12-A2 (ADR 0018): the roles the server enforces, so that the console does not offer what it would refuse. A session without the
      // field is a server before roles: the rights every identity had then.
      const roles = session.roles === undefined ? ['viewer', 'designer', 'publisher', 'issuer'] : session.roles;
      if (
        !Array.isArray(roles) ||
        roles.length > Object.keys(roleNames).length ||
        !roles.every(role => Object.hasOwn(roleNames, role))
      )
        throw new Failure(0, 'INVALID_RESPONSE');
      for (const role of shownRoles) document.body.classList.toggle('no-' + role, !roles.includes(role));
      state.roles = roles;
      state.session = session;
      state.capabilities = caps;
      showEnvironment(caps);
      $('export-pdf').hidden = !caps.formats.includes('pdf');
      if ($('schedule-from-result')) $('schedule-from-result').hidden = state.schedules.off || embedded;
      // The embed shows a report but makes none: the editor is the console's (S28-D).
      if ($('report-from-result')) $('report-from-result').hidden = embedded;
      for (const integration of offered) {
        const option = node('option', integration);
        option.value = integration;
        $('query-product').append(option);
      }
      $('actor-label').textContent = session.identity.subject;
      $('tenant-label').textContent = session.identity.tenant;
      $('connection-label').textContent = '已登录';
      $('connection-dot').className = 'status-dot connected';
      if (!embedded) $('logout').disabled = false;
      addDetails('identity-details', [
        ['账号', session.identity.subject],
        ['可以做', roles.map(role => roleNames[role]).join('、')],
        ['数据来源', session.integrations.length ? session.integrations.length + ' 个（状态见下方）' : '无'],
        ['租户', session.identity.tenant],
        ['登录由谁签发', session.identity.issuer],
      ]);
      addDetails('capability-details', [
        ['使用环境', caps.production_approved === true ? '正式' : '试用'],
        ['导出格式', caps.formats.map(f => (exportFormats[f] || {label: f}).label).join('、')],
        [
          '提交限额',
          '进行中任务 ' +
            caps.quotas.jobs_in_flight +
            ' · 保留结果 ' +
            caps.quotas.stored_results +
            ' · 每小时提交 ' +
            caps.quotas.admissions_per_hour +
            ' · 大结果的行 ' +
            caps.quotas.stored_rows,
        ],
        ['部署配置', caps.profile],
        ['查询方式', caps.query_shapes],
      ]);
      $('connection-overlay').hidden = true;
      document.querySelector('.shell').inert = false;
      busy(0);
      if (library && !$('page-library').hidden) library.show();
      if (issuePage && !$('page-issue').hidden) issuePage.show(null);
      if (embedded) {
        document.querySelector('.shell').hidden = false;
        showEmbedView();
        embed.expect(state.token);
      } else {
        openPage(location.hash.slice(1));
        $('main').focus({preventScroll: true});
        if (drawerAsked) {
          drawerAsked = false;
          setTimeout(() => drawer.open($('sh-data-chip')), 0);
        }
      }
      state.starting = false;
      if (!embedded) {
        $('sh-no-products').hidden = offered.length > 0;
        renderConnections();
      }
      if (!offered.length) {
        notify('您没有可用的数据来源，暂时不能查询。请联系平台运营方开通。', 'error');
        return;
      }
      try {
        await loadProduct(offered[0]);
        if (!embedded) checkConnections().catch(() => {});
        // The resource is prepared before anything can be started: a dataset selected under a query in flight would discard that query.
        if (embedded) {
          busy(1);
          try {
            await prepareResource();
          } finally {
            if (epoch === state.epoch) busy(-1);
          }
        }
        // The console's task list is the server's (S07-C); the embed shows one view and has no panel to fill.
        else await loadJobs();
      } catch (error) {
        fail(error);
      }
    } catch (error) {
      if (!(error instanceof Stale)) {
        disconnect(errorMessage(error));
        if (embed) embed.error(embedCode(error));
      }
    } finally {
      if (epoch === state.epoch) state.starting = false;
      if (!embedded && !state.session) {
        $('connect-button').disabled = false;
        $('sso-button').disabled = !signInUsable();
      }
    }
  }
  // Embed: only the view the address names is shown; the query panel (company scope and date) comes with a view that is not the report viewer.
  function showEmbedView() {
    for (const name of ['workspace', 'dashboard', 'documents', 'reports'])
      $('page-' + name).hidden = name !== embedRequest.page;
    document.body.classList.toggle('studio-on', embedRequest.page === 'documents');
    document.body.classList.toggle('board-on', embedRequest.page === 'dashboard');
    placeNotice(embedRequest.page);
    if (embedRequest.page === 'dashboard' && board) board.show();
    // A report asks its own conditions (S28-E).
    if (embedRequest.page === 'reports') return;
    const panel = document.querySelector('.query-panel'),
      target = $('page-' + embedRequest.page);
    if (panel.closest('.page') !== target) target.querySelector('.page-heading').after(panel);
  }
  function selectDataset(d) {
    $('query-dataset').value = d.dataset.id + '@' + d.dataset.version;
    narrowing.show(d);
    queryChanged();
    $('query-date').value = dateInZone(d.timezone);
  }
  // ---- the data a choice needs (ADR 0037 decision 2) ----
  // A template, a dashboard and a document to issue each name their dataset. Whoever opens one is not asked to choose it again and to make
  // a result of it first: the console does that, for the companies last used with the product, else the first one the person has. Only where
  // the product does not list its companies is the person asked, in the data drawer, and what was begun goes on after it.
  const sameBinding = (a, b) =>
    !!a &&
    !!b &&
    !!a.dataset &&
    !!b.dataset &&
    a.integration_id === b.integration_id &&
    a.dataset.id === b.dataset.id &&
    a.dataset.version === b.dataset.version;
  const lastScope = new Map(); // product → the companies it was last asked for
  let waiting = null; // told when the data drawer closes: whether the data is there
  const hasData = (binding, whole) =>
    !!state.lastResult && sameBinding(state.query, binding) && (!whole || !!state.snapshot);
  // The edits that opening something else would throw away: the template or the dashboard in its studio, saved or not.
  async function mayLeave(binding, opening) {
    const lost = [];
    const template = documents.bridge.unsaved(),
      board = dashboard.unsaved();
    // One that people fill in is not of the data on show, and stays when that changes.
    if (template && (opening === 'template' || (!isFill(template.binding) && !sameBinding(template.binding, binding))))
      lost.push('模板“' + template.name + '”');
    // Nor does a template that people fill in change the data under a dashboard.
    if (board && (opening === 'dashboard' || (!isFill(binding) && !sameBinding(board.binding, binding))))
      lost.push('看板“' + board.name + '”');
    if (!lost.length) return true;
    return askLeave(lost.join('和') + '有未保存的修改。继续会丢掉这些修改。');
  }
  const isFill = binding => !!window.reportingFillModel && window.reportingFillModel.isFill(binding);
  // What the designer needs for a template: the data of its dataset, or nothing for one that people fill in.
  async function templateData(binding, opening) {
    // It is about to open: "正在打开模板…" has said its part.
    const turned = () => {
      documents.bridge.turn(binding);
      $('notice').hidden = true;
      return true;
    };
    if (!isFill(binding)) {
      if (!(await withData(binding, {opening}))) return false;
      return turned();
    }
    if (!state.session) return false;
    if (!(await atRest())) {
      notify('上一个操作还没有结束，请稍候。');
      return false;
    }
    if (!(await mayLeave(binding, opening))) return false;
    return turned();
  }
  let leaving = null;
  function askLeave(text) {
    if (!unsavedDialog) return Promise.resolve(true);
    $('sh-unsaved-text').textContent = text;
    return new Promise(done => {
      leaving = done;
      unsavedDialog.open(document.activeElement);
    });
  }
  // Whether the page has come to rest, waiting ten seconds for it.
  async function atRest() {
    for (let i = 0; (state.busy || state.catalogLoading) && i < 200; i++)
      await new Promise(resolve => setTimeout(resolve, 50));
    return !state.busy && !state.catalogLoading;
  }
  // opening: 'template' or 'dashboard' where the binding is one's that is about to be opened; whole: a result to page, export and issue from.
  // certain: the companies are a person's choice (an official number is given for them), never the first of several.
  // Answers whether the data is there.
  let guessed = null; // the result whose company the console chose, being the first of several
  async function withData(binding, {opening = '', whole = false, certain = false, from = null} = {}) {
    if (!state.session) return false;
    // The page may still be reading the first product, or finishing what it was asked before.
    if (!(await atRest())) {
      notify('上一个操作还没有结束，请稍候。');
      return false;
    }
    if (!(await mayLeave(binding, opening))) return false;
    if (hasData(binding, whole) && !(certain && guessed === state.lastResult)) return true;
    const epoch = state.epoch;
    try {
      if (!state.session.integrations.includes(binding.integration_id)) throw new Failure(403, 'AUTH_SCOPE_DENIED');
      if (state.product !== binding.integration_id || !state.datasets.length) await loadProduct(binding.integration_id);
    } catch (error) {
      fail(error, null, {label: '准备数据'});
      return false;
    }
    if (epoch !== state.epoch) return false;
    const dataset = state.datasets.find(d => sameBinding({...binding, dataset: d.dataset}, binding));
    if (!dataset) {
      notify(
        '它使用的数据集（' + binding.dataset.id + ' v' + binding.dataset.version + '）已停用，或您无权使用。',
        'error'
      );
      return false;
    }
    if (selected() !== dataset) selectDataset(dataset);
    let guess = false;
    if (!companies.ids().length) {
      const listed = companies.listed(),
        known = lastScope.get(state.product) || (certain && listed.length > 1 ? [] : listed.slice(0, 1));
      if (known.length) companies.choose(known);
      guess = !lastScope.has(state.product) && listed.length > 1;
    }
    if (!companies.ids().length || narrowing.reason() || (certain && !!guessed && guessed === state.lastResult)) {
      notify('请先选择公司，然后按“查询”。');
      return new Promise(done => {
        // The drawer closes with the result, a moment before the request that brought it is done with; whatever is opened next is a request too.
        waiting = async () => done(hasData(binding, whole) && (await atRest()) && epoch === state.epoch);
        drawer.open(from || document.activeElement);
      });
    }
    await perform(createSnapshot, {label: '准备数据'});
    if (epoch !== state.epoch || !hasData(binding, whole)) return false;
    if (guess) guessed = state.lastResult;
    $('notice').hidden = true;
    return true;
  }
  // The datasets of every product the session has, for a choice of one before there is any data: {integration_id, dataset, title, columns}.
  // A product that does not answer is left out; the page of connections says why.
  async function datasetChoices() {
    const epoch = state.epoch,
      out = [];
    if (!state.session) return out;
    const lists = await Promise.all(
      state.session.integrations.map(async id => {
        try {
          return [id, await catalogOf(id)];
        } catch (error) {
          return [id, []];
        }
      })
    );
    if (epoch !== state.epoch) throw new Stale();
    for (const [id, list] of lists)
      for (const d of list)
        out.push({
          integration_id: id,
          dataset: copy(d.dataset),
          title: datasetTitle(d),
          columns: d.columns.map(c => ({id: c.id, label: c.label, type: c.type})),
        });
    return out;
  }
  async function catalogOf(id) {
    const epoch = state.epoch;
    let datasets = state.catalogs.get(id);
    if (!datasets) {
      datasets = await request('/catalog?integration_id=' + encodeURIComponent(id));
      if (epoch !== state.epoch) throw new Stale();
      if (!Array.isArray(datasets) || datasets.length > 100 || !datasets.every(validDataset))
        throw new Failure(0, 'INVALID_RESPONSE');
      state.catalogs.set(id, datasets);
    }
    return datasets;
  }
  // Embed: the resource the product asked for. A dataset is selected. A dashboard or a template is read once to learn which dataset it is bound to
  // (its latest version unless the address names one), and that dataset is selected; the user still gives the company scope and the date, and
  // openResource opens the saved version when the authorized result is on the page. Anything unknown, not the user's own or bound to another
  // integration is the same refusal.
  async function prepareResource() {
    const wanted = embedRequest.resource,
      missing = () => new Failure(404, 'RESOURCE_UNAVAILABLE');
    if (wanted.kind === 'report') {
      reports.show('reports/team/' + wanted.id);
      return;
    }
    const only = (id, version) => {
      const found = state.datasets.filter(
        d => d.dataset.id === id && (version === undefined || d.dataset.version === version)
      );
      if (found.length !== 1) throw missing();
      return found[0];
    };
    if (wanted.kind === 'dataset') {
      const [id, version] = wanted.id.split('@');
      selectDataset(only(id, version));
      return;
    }
    const route = wanted.kind === 'dashboard' ? '/dashboards' : '/document-templates';
    let version = wanted.version,
      team = false;
    if (!version) {
      const list = await request(route);
      const known = Array.isArray(list) ? list.find(v => v && v.id === wanted.id) : null;
      // A dashboard that is not one's own is the team's (ADR 0039), as it is published.
      team = !known && wanted.kind === 'dashboard';
      if (!team) {
        if (!known || !Number.isSafeInteger(known.version) || known.version < 1 || known.version > 20) throw missing();
        version = known.version;
      }
    }
    // One that is not there, not published or not this person's to read is the same refusal to the page around this one.
    const entry = await request(
        team ? '/team/dashboards/' + wanted.id + '/published' : route + '/' + wanted.id + '?version=' + version
      ).catch(error => {
        throw team && (error.status === 403 || error.status === 404) ? missing() : error;
      }),
      binding = entry && entry.config && entry.config.binding;
    if (team && entry && Number.isSafeInteger(entry.version)) version = entry.version;
    if (
      !entry ||
      entry.id !== wanted.id ||
      entry.version !== version ||
      !binding ||
      binding.integration_id !== embedRequest.integration ||
      !binding.dataset ||
      typeof binding.dataset.id !== 'string' ||
      typeof binding.dataset.version !== 'string'
    )
      throw missing();
    const d = only(binding.dataset.id, binding.dataset.version);
    state.resource = {kind: wanted.kind, id: wanted.id, version, ...(team ? {team} : {})};
    selectDataset(d);
  }
  function openResource() {
    const wanted = state.resource;
    if (!embedded || !wanted || state.opened || !state.lastResult) return;
    state.opened = true;
    if (wanted.team) {
      // It is there to be read; who works on it does so in the console.
      board.editing(false);
      $('bd-edit').hidden = true;
      dashboard.openServer(wanted.id, wanted.version, {space: 'team', published: true});
      return;
    }
    (wanted.kind === 'dashboard' ? dashboard : documents).openServer(wanted.id, wanted.version);
  }
  function startEmbed() {
    disconnect();
    embedRequest = window.reportingEmbedRequest(location.pathname, location.search);
    const stop = message => {
      $('connect-title').textContent = '此视图无法显示';
      $('embed-state').hidden = true;
      $('connect-error').textContent = message;
      $('connect-error').hidden = false;
      $('embed-retry').hidden = true;
    };
    if (!embedRequest) {
      stop('嵌入地址无效。');
      return;
    }
    try {
      embed = window.createReportingEmbed({
        parent: window.parent,
        origin: embedRequest.parent,
        token: embedToken,
        theme: name => document.documentElement.setAttribute('data-theme', name),
      });
    } catch (_) {
      stop('此视图只能由产品页面以框架嵌入。');
      return;
    }
    $('embed-retry').addEventListener('click', () => embed.tokenRequest());
    embed.watch(document.body);
    embed.ready();
  }
  function buildQuery() {
    const d = selected();
    // The chosen companies (S09-D): the picker's and the typed ids, or the typed ids alone; the wire carries ids either way.
    const scope = companies.ids();
    if (
      !d ||
      !scope.length ||
      scope.length > companies.limit ||
      new Set(scope).size !== scope.length ||
      scope.some(s => s.length > 128) ||
      !$('query-date').value
    )
      throw new Failure(400, 'INVALID_REQUEST');
    // S20-B (ADR 0023 decision 5): the filters and the sort of the panel, in the server's form. A query the console can see is not
    // complete is not sent: the buttons are disabled and say why (queryHint), and this is the same refusal for whoever gets past them.
    const why = narrowing.reason();
    if (why) throw Object.assign(new Failure(400, 'QUERY_INCOMPLETE'), {reason: why});
    const q = {
      schema_version: '1.0',
      integration_id: state.product,
      dataset: copy(d.dataset),
      company_ids: scope,
      metrics: copy(d.metrics),
      dimensions: copy(d.dimensions),
      filters: narrowing.filters(),
      sort: narrowing.sort(),
      as_of: $('query-date').value,
      timezone: d.timezone,
      page: {limit: 50},
    };
    if (d.currency_policy) q.currency_policy = copy(d.currency_policy);
    return q;
  }
  // A cell of a row and a total: a text, or null for an absent value where the column says that it may be (S26-B, ADR 0028 decision 1).
  const isCell = (v, column) => typeof v === 'string' || (v === null && !!column && column.nullable === true);
  function checkResult(result) {
    if (
      !result ||
      !Array.isArray(result.columns) ||
      result.columns.length > 100 ||
      !result.columns.every(present.validColumn) ||
      !Array.isArray(result.rows) ||
      result.rows.length > 1000 ||
      !result.rows.every(
        row =>
          Array.isArray(row) &&
          row.length === result.columns.length &&
          row.every((value, i) => isCell(value, result.columns[i]))
      ) ||
      !result.totals ||
      typeof result.totals !== 'object' ||
      !Object.entries(result.totals).every(([id, v]) =>
        isCell(
          v,
          result.columns.find(c => c.id === id)
        )
      )
    )
      throw new Failure(0, 'INVALID_RESPONSE');
  }
  function layoutBinding() {
    return {integration_id: state.query.integration_id, dataset: copy(state.query.dataset)};
  }
  function matchingLayout() {
    const binding = state.layout?.binding;
    return (
      binding &&
      binding.integration_id === state.query.integration_id &&
      binding.dataset.id === state.query.dataset.id &&
      binding.dataset.version === state.query.dataset.version
    );
  }
  function visibleColumns(result) {
    return matchingLayout()
      ? state.layout.columns
      : result.columns.map(c => ({id: c.id, align: ['decimal', 'integer'].includes(c.type) ? 'right' : 'left'}));
  }
  // S23-B (ADR 0024 decision 5): the table view shows what the exports print. With a 1.1 layout the rows go through the console's copy of the
  // server's presentation step (present.js): the layout's columns in order under their labels and alignments, the numbers in their format
  // with the exact frozen value as the cell's title, each subtotal group followed by its 小计 row (exact sums), the marks as cell classes,
  // the title above the table and the footnote under it. A 1.0 layout (columns, order and alignment only) and no layout show the table as
  // they always did: the frozen strings as they are, but for an instant (S26-C), which is shown in the dataset's timezone, named in its header,
  // with the exact text as the cell's title.
  // A figure in its groups of three, digit for digit as it came (the exact text is the title); anything else as it is said.
  const figure = (value, column) =>
    present.numericType(column.type)
      ? present.format(value, present.effectiveFormat(column, null, state.query))
      : present.said(value, column, state.query.timezone);
  function renderTable(result) {
    const header = node('tr'),
      body = $('result-table').tBodies[0],
      title = $('result-layout-title'),
      footnote = $('result-layout-footnote'),
      note = $('result-layout-note');
    body.replaceChildren();
    const layout = matchingLayout() ? state.layout : null;
    if (!layout || layout.schema_version !== '1.1') {
      for (const entry of visibleColumns(result)) {
        const c = result.columns.find(c => c.id === entry.id);
        header.append(
          verbatim(
            node(
              'th',
              present.headerOf(c, state.query.timezone),
              entry.align === 'right' ? 'layout-right' : 'layout-left'
            )
          )
        );
      }
      $('result-table').tHead.replaceChildren(header);
      for (const values of result.rows) {
        const row = node('tr');
        for (const entry of visibleColumns(result)) {
          const i = result.columns.findIndex(c => c.id === entry.id);
          // An absent value is an empty cell, as the exports write it; its title says so, and tells it from an empty text.
          const absent = values[i] === null;
          const cell = node(
            'td',
            absent ? '' : figure(values[i], result.columns[i]),
            entry.align === 'right' ? 'layout-right' : 'layout-left'
          );
          cell.title = absent ? '没有值' : values[i];
          row.append(absent ? cell : verbatim(cell));
        }
        body.append(row);
      }
      for (const el of [title, footnote]) {
        el.textContent = '';
        el.hidden = true;
      }
      note.hidden = true;
      return;
    }
    const table = present.build(result, state.query, layout);
    tableInto($('result-table'), table);
    verbatim(title).textContent = table.title;
    title.hidden = !table.title;
    verbatim(footnote).textContent = table.footnote;
    footnote.hidden = !table.footnote;
    note.hidden = !table.subtotalBy;
  }
  // A presented table (present.build) into a table element: the workbench's and a report's (S28-C).
  function tableInto(element, table) {
    const header = node('tr'),
      body = element.tBodies[0];
    body.replaceChildren();
    for (const c of table.columns) {
      const th = verbatim(node('th', c.header, 'layout-' + c.align));
      // A label replaces the dataset's label and its currency or unit (S23-A); the dataset's stays as the title.
      if (c.label)
        th.title =
          c.source.label +
          (c.source.currency ? ' (' + c.source.currency + ')' : c.source.unit ? ' (' + c.source.unit + ')' : '');
      header.append(th);
    }
    element.tHead.replaceChildren(header);
    for (const r of table.rows) {
      const row = node('tr', undefined, r.subtotal ? 'layout-subtotal' : undefined);
      r.cells.forEach((cell, k) => {
        const td = node('td', cell.text, 'layout-' + table.columns[k].align + (cell.mark ? ' mark-' + cell.mark : ''));
        if (cell.absent) td.title = '没有值';
        else if (cell.unsummed) td.title = '来源没有声明这个指标可以相加，所以没有小计';
        else if (cell.exact !== '') verbatim(td).title = cell.exact;
        row.append(td);
      });
      body.append(row);
    }
  }
  // The console's copy of the server's presentation step and layout rules (present.js, S23-B).
  const present = window.reportingPresent;
  // The default layout of a result: every column in catalogue order, numeric ones right-aligned, 1.0. A layout equal to it is no design.
  function defaultLayout() {
    return {
      schema_version: '1.0',
      binding: layoutBinding(),
      columns: state.lastResult.columns.map(c => ({
        id: c.id,
        align: ['decimal', 'integer'].includes(c.type) ? 'right' : 'left',
      })),
    };
  }
  // canonical is a layout as text with its keys in one order, for comparing two layouts whoever wrote them (the server marshals its struct's
  // order, the console its own).
  function canonical(value) {
    if (Array.isArray(value)) return '[' + value.map(canonical).join(',') + ']';
    if (value && typeof value === 'object')
      return (
        '{' +
        Object.keys(value)
          .sort()
          .map(k => JSON.stringify(k) + ':' + canonical(value[k]))
          .join(',') +
        '}'
      );
    return JSON.stringify(value);
  }
  // sameLayout says whether two layouts are the same document (S23-B: the whole document, not the columns alone).
  function sameLayout(a, b) {
    return canonical(a) === canonical(b);
  }
  // normalizeLayout drops what the server treats as absent (an empty title, footnote or label) and, when told to, writes the schema a
  // layout speaks: 1.1 when it uses anything 1.1 added, else 1.0 exactly as before S23-B. An imported or opened document keeps its own
  // schema (a 1.1 document that uses nothing of 1.1 is valid and stays 1.1 until the designer changes it).
  function normalizeLayout(layout, reschema) {
    if (!layout || typeof layout !== 'object' || !Array.isArray(layout.columns)) return layout;
    const next = copy(layout);
    for (const key of ['title', 'footnote']) if (next[key] === '') delete next[key];
    for (const c of next.columns) if (c && typeof c === 'object' && c.label === '') delete c.label;
    if (next.subtotals === null || (next.subtotals && next.subtotals.by === '')) delete next.subtotals;
    if (Array.isArray(next.marks) && !next.marks.length) delete next.marks;
    if (reschema) next.schema_version = present.uses11(next) ? '1.1' : '1.0';
    return next;
  }
  // applyLayout holds a document to the server's rules (layouts.Validate, layouts.Check against the current result and query) and makes it
  // the layout: the table and the designer follow. A shape that is not a layout is the query form's generic refusal (as before); a 1.1 rule
  // the server would refuse is a refusal that names the rule (present.Refusal, shown in the status line). keepDesigner: a text field's
  // keystroke redraws the table and the badge but not the designer, so that the field keeps the focus.
  function applyLayout(layout, allowPending = false, keepDesigner = false) {
    if (!state.session || !state.lastResult || state.catalogLoading || (state.busy && !allowPending))
      throw new Failure(400, 'INVALID_REQUEST');
    const keys = (value, names) =>
      value &&
      typeof value === 'object' &&
      !Array.isArray(value) &&
      Object.keys(value).sort().join(',') === names.sort().join(',');
    if (
      !layout ||
      typeof layout !== 'object' ||
      Array.isArray(layout) ||
      !keys(layout.binding, ['integration_id', 'dataset']) ||
      !keys(layout.binding.dataset, ['id', 'version']) ||
      layout.binding.integration_id !== state.query.integration_id ||
      layout.binding.dataset.id !== state.query.dataset.id ||
      layout.binding.dataset.version !== state.query.dataset.version
    )
      throw new Failure(400, 'INVALID_REQUEST');
    const next = normalizeLayout(layout, false);
    try {
      present.validate(next, state.lastResult, state.query);
    } catch (error) {
      if (error instanceof present.Refusal) throw new LayoutRefusal(error.message);
      throw new Failure(400, 'INVALID_REQUEST');
    }
    state.layout = next;
    state.layoutInvalid = '';
    renderTable(state.lastResult);
    if (keepDesigner) renderLayoutState();
    else {
      renderDesigner();
      $('layout-status').textContent = '表格样式已应用。';
    }
  }
  // The words of the designer's choices (the server's words are in the document).
  const alignWords = [
      ['left', '左对齐'],
      ['center', '居中'],
      ['right', '右对齐'],
    ],
    negativeWords = [
      ['minus', '负号'],
      ['parentheses', '括号'],
    ],
    zeroWords = [
      ['digits', '数字'],
      ['dash', '— 横线'],
    ],
    markWords = [
      ['good', '好'],
      ['warn', '注意'],
      ['bad', '差'],
      ['note', '备注'],
    ],
    numericWhens = [
      ['lt', '小于'],
      ['le', '小于等于'],
      ['gt', '大于'],
      ['ge', '大于等于'],
      ['eq', '等于'],
      ['ne', '不等于'],
    ],
    // S26-C: how far an instant is shown.
    instantWords = [
      ['second', '到秒'],
      ['minute', '到分'],
      ['date', '只到日期'],
    ],
    textWhens = [
      ['eq', '等于'],
      ['ne', '不等于'],
      ['blank', '为空'],
    ],
    // 为空 fits a nullable column of any type (S26-B): a number has no empty text, but it may have no value.
    whensOf = column =>
      !present.numericType(column.type)
        ? textWhens
        : column.nullable
          ? [...numericWhens, ['blank', '为空']]
          : numericWhens;
  function choice(ariaLabel, pairs, value) {
    const s = node('select');
    s.setAttribute('aria-label', ariaLabel);
    for (const [v, text] of pairs) {
      const option = node('option', text);
      option.value = v;
      s.append(option);
    }
    s.value = value;
    return s;
  }
  // A change of the designer: the document is rebuilt from the layout, normalized (its schema follows what it uses) and applied; a refusal
  // is shown in the status line and the designer drawn again from the layout that stands.
  function designed(fn, keepDesigner = false) {
    try {
      const next = copy(state.layout);
      fn(next);
      applyLayout(normalizeLayout(next, true), false, keepDesigner);
    } catch (error) {
      $('layout-status').textContent = error instanceof LayoutRefusal ? error.message : errorMessage(error);
      if (!keepDesigner) renderDesigner();
    }
  }
  // The value a comparison of an instant starts from: the first the result has in the column, so that there is one to correct.
  function firstInstant(id) {
    const at = state.lastResult.columns.findIndex(c => c.id === id),
      row = state.lastResult.rows.find(r => r[at] !== null);
    return row ? row[at] : '2000-01-01T00:00:00Z';
  }
  function renderDesigner() {
    const target = $('designer-columns'),
      marks = $('layout-marks'),
      subtotals = $('layout-subtotals');
    target.replaceChildren();
    marks.replaceChildren();
    subtotals.replaceChildren();
    state.layoutInvalid = '';
    if (!state.lastResult) {
      $('layout-title').value = '';
      $('layout-footnote').value = '';
      $('layout-mark-add').disabled = true;
      return;
    }
    if (state.savedLayout && !savedBindingMatches(state.savedLayout)) {
      state.savedLayout = null;
      state.releaseView = null;
      $('layout-server-status').textContent = '首次保存会为当前数据集创建新表格样式。';
    }
    if (!matchingLayout() || !state.layout.columns.every(c => state.lastResult.columns.some(k => k.id === c.id)))
      state.layout = defaultLayout();
    const layout = state.layout,
      entries = layout.columns,
      result = state.lastResult,
      query = state.query;
    // The report's texts: a keystroke follows into the layout without redrawing the designer (the field keeps the focus).
    for (const [id, key] of [
      ['layout-title', 'title'],
      ['layout-footnote', 'footnote'],
    ]) {
      const field = $(id);
      if (field.value !== (layout[key] || '')) field.value = layout[key] || '';
      field.oninput = () =>
        designed(next => {
          if (field.value) next[key] = field.value;
          else delete next[key];
        }, true);
    }
    const ordered = [
      ...entries.map(c => result.columns.find(k => k.id === c.id)),
      ...result.columns.filter(c => !entries.some(k => k.id === c.id)),
    ];
    for (const c of ordered) {
      const row = node('div', undefined, 'designer-row');
      const label = node('label');
      const check = node('input');
      check.type = 'checkbox';
      const index = entries.findIndex(k => k.id === c.id);
      const entry = entries[index];
      check.checked = index >= 0;
      check.setAttribute('aria-label', '显示 ' + c.label);
      label.append(check, document.createTextNode(c.label));
      row.append(label);
      const update = fn => designed(next => fn(next.columns, next));
      check.addEventListener('change', () =>
        update((cols, next) => {
          if (check.checked) cols.push({id: c.id, align: 'left'});
          else {
            cols.splice(
              cols.findIndex(k => k.id === c.id),
              1
            );
            // A column that is hidden takes its subtotal and its mark rules with it (the server refuses a subtotal or a mark on a column the layout does not show).
            if (next.subtotals && next.subtotals.by === c.id) delete next.subtotals;
            if (next.marks) next.marks = next.marks.filter(m => m.column !== c.id);
          }
        })
      );
      const up = button('上移', () =>
        update(cols => {
          [cols[index - 1], cols[index]] = [cols[index], cols[index - 1]];
        })
      );
      up.disabled = index <= 0;
      row.append(up);
      const align = choice(c.label + ' 对齐', alignWords, entry ? entry.align : 'left');
      align.disabled = index < 0;
      align.addEventListener('change', () =>
        update(cols => {
          cols[index].align = align.value;
        })
      );
      row.append(align);
      // 列标签 (S23-B): empty keeps the dataset's label.
      const text = node('input');
      text.type = 'text';
      text.maxLength = present.limits.label;
      text.placeholder = '列标签';
      text.setAttribute('aria-label', c.label + ' 列标签');
      text.value = entry && entry.label ? entry.label : '';
      text.disabled = index < 0;
      text.addEventListener('input', () =>
        designed(next => {
          if (text.value) next.columns[index].label = text.value;
          else delete next.columns[index].label;
        }, true)
      );
      row.append(text);
      // 格式 (S23-B), on a decimal or integer column only: the effective format is shown (a metric is grouped by default, a numeric dimension
      // plain); the document carries a format only when the choice differs from that default, so a layout that chooses nothing stays 1.0.
      if (present.numericType(c.type)) {
        const effective = present.effectiveFormat(c, entry, query),
          base = present.effectiveFormat(c, null, query),
          box = node('span', undefined, 'designer-format');
        const grouping = node('input');
        grouping.type = 'checkbox';
        grouping.checked = effective.grouping;
        grouping.setAttribute('aria-label', c.label + ' 千分位');
        const groupingLabel = node('label', undefined, 'designer-check');
        groupingLabel.append(grouping, document.createTextNode('千分位'));
        const negative = choice(c.label + ' 负数', negativeWords, effective.negative),
          zero = choice(c.label + ' 零', zeroWords, effective.zero);
        for (const el of [grouping, negative, zero]) {
          el.disabled = index < 0;
          el.addEventListener('change', () =>
            update(cols => {
              const chosen = {grouping: grouping.checked, negative: negative.value, zero: zero.value};
              if (canonical(chosen) === canonical(base)) delete cols[index].format;
              else cols[index].format = chosen;
            })
          );
        }
        box.append(groupingLabel, negative, zero);
        row.append(box);
      } else if (c.type === 'datetime') {
        const box = node('span', undefined, 'designer-format'),
          form = choice(c.label + ' 显示', instantWords, (entry && entry.format && entry.format.datetime) || 'second');
        form.disabled = index < 0;
        form.addEventListener('change', () =>
          update(cols => {
            if (form.value === 'second') delete cols[index].format;
            else cols[index].format = {datetime: form.value};
          })
        );
        box.append(form);
        row.append(box);
      }
      target.append(row);
    }
    // 小计 (S23-B): one dimension column the layout shows, or none. A snapshot shown without its query (restored by id in a later
    // session, S20-B) does not say which columns are dimensions: none is offered.
    const none = node('option', '无');
    none.value = '';
    subtotals.append(none);
    for (const entry of entries) {
      const c = result.columns.find(k => k.id === entry.id);
      if (!Array.isArray(query.dimensions) || !query.dimensions.includes(c.id)) continue;
      const option = node('option', c.label);
      option.value = c.id;
      subtotals.append(option);
    }
    subtotals.value = layout.subtotals ? layout.subtotals.by : '';
    subtotals.onchange = () =>
      designed(next => {
        if (subtotals.value) next.subtotals = {by: subtotals.value};
        else delete next.subtotals;
      });
    // 标记规则 (S23-B): up to eight; each a shown column, a relation the column's type allows, a value where the relation takes one, a mark.
    const rules = layout.marks || [];
    $('layout-mark-add').disabled = rules.length >= present.limits.marks || !entries.length;
    $('layout-mark-add').title = rules.length >= present.limits.marks ? '最多 ' + present.limits.marks + ' 条规则' : '';
    rules.forEach((rule, i) => {
      const row = node('div', undefined, 'designer-row mark-rule'),
        column = result.columns.find(k => k.id === rule.column),
        numeric = present.numericType(column.type),
        zoned = column.type === 'datetime' ? present.clock(query.timezone) : null,
        n = '规则 ' + (i + 1);
      row.append(node('span', n, 'mark-index'));
      const col = choice(
        n + ' 列',
        entries.map(e => [e.id, result.columns.find(k => k.id === e.id).label]),
        rule.column
      );
      col.addEventListener('change', () =>
        designed(next => {
          const m = next.marks[i],
            to = result.columns.find(k => k.id === col.value);
          m.column = col.value;
          // A relation the new column does not allow starts over with one it does: equal to 0 on a number, blank on a text.
          if (
            present.numericType(to.type) !== numeric ||
            (to.type === 'datetime') !== !!zoned ||
            !whensOf(to).some(([w]) => w === m.when)
          ) {
            if (present.numericType(to.type)) {
              m.when = 'eq';
              m.value = '0';
            } else {
              m.when = 'blank';
              delete m.value;
            }
          }
        })
      );
      const when = choice(n + ' 关系', whensOf(column), rule.when);
      when.addEventListener('change', () =>
        designed(next => {
          const m = next.marks[i];
          m.when = when.value;
          if (m.when === 'blank') delete m.value;
          else if (m.value === undefined) m.value = numeric ? '0' : zoned ? firstInstant(rule.column) : '';
        })
      );
      const value = node('input');
      value.type = 'text';
      value.maxLength = present.limits.value;
      value.setAttribute('aria-label', n + ' 值');
      value.placeholder = numeric ? '数，如 0 或 -12.50' : zoned ? '如 2026-10-26 10:00:00' : '文字';
      if (numeric) value.inputMode = 'decimal';
      if (zoned) value.title = zoned.zone + ' 的时间';
      value.value = rule.value === undefined ? '' : zoned ? zoned.show(rule.value) : rule.value;
      value.hidden = rule.when === 'blank';
      value.addEventListener('input', () => {
        // A number that is not one, or a time that is none, is not applied: the layout keeps its value, the field says so, and 保存 and 发布
        // wait with the reason. An instant is typed as the local time of the dataset's timezone and kept as the instant it is.
        const at = zoned ? zoned.read(value.value) : null;
        if (at ? !!at.why : numeric && !present.isExact(value.value)) {
          value.setAttribute('aria-invalid', 'true');
          state.layoutInvalid = at
            ? '标记规则 ' + (i + 1) + '：日期时间列比较的值须是日期和时间（年-月-日 时:分:秒）；改正后才能保存。'
            : '标记规则 ' + (i + 1) + '：数值列比较的值必须是一个数（如 0、-12.50）；改正后才能保存。';
          $('layout-status').textContent = state.layoutInvalid;
          renderLayoutState();
          return;
        }
        value.removeAttribute('aria-invalid');
        designed(next => {
          next.marks[i].value = at ? at.value : value.value;
        }, true);
        $('layout-status').textContent = '表格样式已应用。';
      });
      const mark = choice(n + ' 标记', markWords, rule.mark);
      const swatch = node('span', undefined, 'mark-swatch mark-' + rule.mark);
      swatch.setAttribute('aria-hidden', 'true');
      mark.addEventListener('change', () =>
        designed(next => {
          next.marks[i].mark = mark.value;
        })
      );
      const remove = button('移除', () =>
        designed(next => {
          next.marks.splice(i, 1);
        })
      );
      remove.setAttribute('aria-label', '移除' + n);
      row.append(col, when, value, swatch, mark, remove);
      marks.append(row);
    });
    renderLayoutState();
  }
  $('layout-mark-add').addEventListener('click', () =>
    layoutAction(() =>
      designed(next => {
        const first = next.columns[0],
          column = state.lastResult.columns.find(k => k.id === first.id),
          rule = present.numericType(column.type)
            ? {column: first.id, when: 'eq', value: '0', mark: 'good'}
            : {column: first.id, when: 'blank', mark: 'good'};
        next.marks = [...(next.marks || []), rule];
      })
    )
  );
  // A refusal of the layout designer names what is missing (S07-G, ADR 0011 §4); the server's answers keep the console's messages.
  class LayoutRefusal extends Error {}
  const refuse = reason => {
    throw new LayoutRefusal(reason);
  };
  function layoutAction(fn) {
    try {
      if (!state.session || state.catalogLoading) refuse('请先登录。');
      if (!state.lastResult || typeof state.query?.integration_id !== 'string') refuse('请先查询数据，再调整表格。');
      if (state.busy) refuse('请等待当前操作结束后再试。');
      fn();
    } catch (error) {
      $('layout-status').textContent = error instanceof LayoutRefusal ? error.message : errorMessage(error);
    } finally {
      renderLayoutState();
    }
  }
  $('layout-reset').addEventListener('click', () =>
    layoutAction(() => {
      state.layout = null;
      renderDesigner();
      renderTable(state.lastResult);
      $('layout-status').textContent = '已恢复全部列。';
    })
  );
  $('layout-save').addEventListener('click', () =>
    layoutAction(() => {
      const text = JSON.stringify(state.layout, null, 2);
      if (new TextEncoder().encode(text).length > 65536) throw new Failure(400, 'INVALID_REQUEST');
      $('layout-json').value = text;
      const url = URL.createObjectURL(new Blob([$('layout-json').value], {type: 'application/json'}));
      const link = node('a');
      link.href = url;
      link.download = 'report-layout.json';
      document.body.append(link);
      link.click();
      link.remove();
      setTimeout(() => URL.revokeObjectURL(url), 1000);
      $('layout-status').textContent = '表格样式文件已生成，不含业务行或访问令牌。';
    })
  );
  $('layout-open').addEventListener('click', () =>
    layoutAction(() => {
      const text = $('layout-json').value;
      if (new TextEncoder().encode(text).length > 65536) throw new Failure(400, 'INVALID_REQUEST');
      let layout;
      try {
        layout = JSON.parse(text);
      } catch (_) {
        throw new Failure(400, 'INVALID_REQUEST');
      }
      applyLayout(layout);
    })
  );
  // Without a query (cleared, signed out) no saved layout matches: the badge and the dialogs ask for this before reading state.query.
  function savedBindingMatches(saved) {
    if (!state.query || typeof state.query.integration_id !== 'string' || !state.query.dataset) return false;
    const b = saved?.layout?.binding;
    const current = layoutBinding();
    return (
      b &&
      b.integration_id === current.integration_id &&
      b.dataset.id === current.dataset.id &&
      b.dataset.version === current.dataset.version
    );
  }
  // The save request: the layout as it stands becomes the next version of the saved layout (or a new layout); the entry is returned.
  async function saveLayout(m, fresh) {
    const layout = copy(state.layout);
    const saved = !fresh && savedBindingMatches(state.savedLayout) ? state.savedLayout : null;
    const entry = await request('/layouts', {
      method: 'POST',
      body: {id: saved?.id || '', expected_version: saved?.version || 0, layout: layout},
    });
    if (!current(m)) throw new Stale();
    if (!isID(entry.id) || !Number.isSafeInteger(entry.version) || entry.version < 1)
      throw new Failure(0, 'INVALID_RESPONSE');
    setSavedLayout(entry);
    $('layout-server-status').textContent =
      '已保存 ' + entry.id + ' · 版本 ' + entry.version + '；再次保存会创建新版本。';
    return entry;
  }
  function saveServerLayout(fresh) {
    layoutAction(() => {
      if (state.layoutInvalid) refuse(state.layoutInvalid);
      perform(m => saveLayout(m, fresh), {
        label: '表格样式保存',
        uncertain: '保存结果尚未确认，请先刷新我的表格样式核对，再决定是否保存。',
      });
    });
  }
  $('layout-server-save').addEventListener('click', () => saveServerLayout(false));
  $('layout-server-new').addEventListener('click', () => saveServerLayout(true));
  $('layout-server-list').addEventListener('click', () =>
    perform(
      async m => {
        const list = await request('/layouts');
        if (!current(m)) throw new Stale();
        if (
          !Array.isArray(list) ||
          list.length > 16 ||
          !list.every(v => isID(v.id) && Number.isSafeInteger(v.version) && v.version >= 1 && v.version <= 20)
        )
          throw new Failure(0, 'INVALID_RESPONSE');
        $('layout-server-listing').replaceChildren();
        for (const item of list) {
          const option = node('option', item.id + ' · 最新版本 ' + item.version);
          option.value = item.id;
          option.dataset.version = String(item.version);
          $('layout-server-listing').append(option);
        }
        $('layout-server-version').value = String(list[0]?.version || 1);
        $('layout-server-status').textContent = '您有 ' + list.length + ' 个表格样式。';
      },
      {label: '表格样式目录'}
    )
  );
  $('layout-server-listing').addEventListener('change', () => {
    $('layout-server-version').value = $('layout-server-listing').selectedOptions[0]?.dataset.version || '1';
  });
  $('layout-server-open').addEventListener('click', () =>
    layoutAction(() => {
      const id = $('layout-server-listing').value,
        version = Number($('layout-server-version').value);
      if (!isID(id) || !Number.isSafeInteger(version) || version < 1 || version > 20)
        throw new Failure(400, 'INVALID_REQUEST');
      perform(
        async m => {
          const entry = await request('/layouts/' + id + '?version=' + version);
          if (!current(m)) throw new Stale();
          if (entry.id !== id || entry.version !== version) throw new Failure(0, 'INVALID_RESPONSE');
          applyLayout(entry.layout, true);
          setSavedLayout(entry);
          $('layout-server-status').textContent =
            '正在编辑 ' + id + ' · 版本 ' + version + '；旧版本保存若已过期会返回冲突。';
        },
        {label: '表格样式打开'}
      );
    })
  );
  function setSavedLayout(entry) {
    if (state.savedLayout?.id !== entry.id) {
      state.releaseView = null;
      state.layoutLatest = 0;
    }
    state.savedLayout = entry;
    state.layoutLatest = Math.max(state.layoutLatest || 0, entry.version);
    renderLayoutState();
  }
  function releaseTarget() {
    const saved = state.savedLayout;
    if (!saved || !savedBindingMatches(saved)) refuse('请先保存或打开当前数据集的表格样式。');
    return saved;
  }
  function layoutDirty() {
    return (
      !!state.layout &&
      !!state.savedLayout &&
      savedBindingMatches(state.savedLayout) &&
      !sameLayout(state.layout, state.savedLayout.layout)
    );
  }
  function showRelease(id, value) {
    if (
      !value ||
      !Number.isSafeInteger(value.revision) ||
      value.revision < 0 ||
      value.revision > 64 ||
      !Number.isSafeInteger(value.published_version) ||
      value.published_version < 0 ||
      value.published_version > 20 ||
      !Array.isArray(value.history) ||
      value.history.length !== value.revision ||
      !value.history.every(
        (e, i) =>
          e.revision === i + 1 &&
          ['publish', 'withdraw'].includes(e.action) &&
          typeof e.at === 'string' &&
          Number.isSafeInteger(e.version)
      )
    )
      throw new Failure(0, 'INVALID_RESPONSE');
    state.releaseView = {id: id, revision: value.revision, published: value.published_version};
    renderLayoutState();
  }
  // pick: a version picked in 历史, published as it is (an older one is a rollback); without it the editor's saved version, which must
  // match the editor. A publish the server refuses because the release state changed (409) hands the confirmation back for a 重试.
  function changeRelease(action, pick) {
    layoutAction(() => {
      const saved = releaseTarget(),
        release = state.releaseView,
        picked = action === 'publish' && !!pick;
      if (picked && (!Number.isSafeInteger(pick) || pick < 1 || pick > state.layoutLatest))
        refuse('请选择有效的版本。');
      if (!release || release.id !== saved.id) refuse('尚未读取到发布状态，请重试。');
      if (action === 'publish' && !picked && !sameLayout(state.layout, saved.layout))
        refuse('表格样式有未保存的修改：请先保存，或用“发布”的保存并发布。');
      if (action === 'withdraw' && !release.published) refuse('当前没有已发布版本。');
      perform(
        async m => {
          let value;
          try {
            value = await request('/layouts/' + saved.id + '/release', {
              method: 'POST',
              body: {
                action: action,
                version: action === 'publish' ? (picked ? pick : saved.version) : 0,
                expected_revision: release.revision,
              },
            });
          } catch (error) {
            if (action === 'publish' && releaseConflict(error) && current(m)) {
              state.releaseView = null;
              setTimeout(() => layoutVersions.conflict(), 0);
            }
            throw error;
          }
          if (!current(m)) throw new Stale();
          showRelease(saved.id, value);
        },
        {
          label: action === 'publish' ? '表格样式发布' : '撤回发布',
          uncertain: '操作结果尚未确认，请打开“历史”核对当前发布。',
          conflict: releaseConflictText,
        }
      );
    });
  }
  $('layout-release-withdraw').addEventListener('click', () => changeRelease('withdraw'));
  // ---- S07-G (ADR 0011): the layout designer's bar, its version dialog and 发布前确认, as the document studio has them ----
  // The saved layout of the current data set, and its release state once it was read (another layout's does not count).
  const layoutSaved = () => (state.savedLayout && savedBindingMatches(state.savedLayout) ? state.savedLayout : null);
  const layoutRelease = saved =>
    state.releaseView && saved && state.releaseView.id === saved.id ? state.releaseView : null;
  function renderLayoutState() {
    const el = $('layout-state');
    if (!el) return;
    const saved = layoutSaved(),
      release = layoutRelease(saved);
    let text = '未查询',
      tone = 'neutral';
    if (state.lastResult) {
      if (!saved) {
        text = '草稿';
      } else {
        const published = !!release && release.published === saved.version;
        text = (published ? '已发布 v' : '已保存 v') + saved.version;
        tone = published ? 'green' : 'blue';
        if (layoutDirty()) {
          text += ' · 有未保存修改';
          tone = 'amber';
        }
      }
    }
    el.textContent = text;
    el.className = 'pill ' + tone;
    // S23-B: a mark's value that is not a number holds 保存 and 发布 until it is one, with the reason; the export buttons name the saved layout.
    for (const [id, title] of [
      ['layout-server-save', '保存为新的表格样式版本'],
      ['layout-publish', ''],
    ]) {
      $(id).disabled = !!state.layoutInvalid;
      $(id).title = state.layoutInvalid || title;
    }
    exportHint();
    layoutVersions.sync();
  }
  // The latest version of this layout, from the listing (the dialog lists every saved version up to it).
  function readLayoutList(m) {
    return request('/layouts').then(list => {
      if (!current(m)) throw new Stale();
      if (
        !Array.isArray(list) ||
        list.length > 16 ||
        !list.every(v => isID(v.id) && Number.isSafeInteger(v.version) && v.version >= 1 && v.version <= 20)
      )
        throw new Failure(0, 'INVALID_RESPONSE');
      const mine = state.savedLayout && list.find(v => v.id === state.savedLayout.id);
      if (mine) state.layoutLatest = Math.max(mine.version, state.savedLayout.version);
      return list;
    });
  }
  function readLayoutRelease(m, saved) {
    return request('/layouts/' + saved.id + '/release').then(value => {
      if (!current(m)) throw new Stale();
      showRelease(saved.id, value);
    });
  }
  function restoreLayoutVersion(version) {
    layoutAction(() => {
      const saved = releaseTarget();
      if (!Number.isSafeInteger(version) || version < 1 || version > state.layoutLatest) refuse('请选择有效的版本。');
      perform(
        async m => {
          const entry = await request('/layouts/' + saved.id + '?version=' + version);
          if (!current(m)) throw new Stale();
          if (entry.id !== saved.id || entry.version !== version) throw new Failure(0, 'INVALID_RESPONSE');
          applyLayout(entry.layout, true);
          $('layout-status').textContent =
            '已打开 v' + version + '，是未保存的修改；保存会成为下一个版本，当前发布不变。';
          renderLayoutState();
        },
        {label: '表格样式版本'}
      );
    });
  }
  // The confirmed publish (S07-G): a saved version is published as it is (the picked one, or the editor's); unsaved changes, or no saved
  // version yet, become the next version first (保存并发布, as the studios since S07-B).
  function publishLayout(plan) {
    layoutAction(() => {
      const fresh = !state.savedLayout || !savedBindingMatches(state.savedLayout);
      if (!plan.saveFirst) {
        changeRelease('publish', plan.version || undefined);
        return;
      }
      // Save, read the new version's release state, publish it: the same three requests a person would make, in order, as one step.
      const layout = copy(state.layout),
        prior = fresh ? null : state.savedLayout;
      perform(
        async m => {
          const entry = await request('/layouts', {
            method: 'POST',
            body: {id: prior?.id || '', expected_version: prior?.version || 0, layout},
          });
          if (!current(m)) throw new Stale();
          if (!isID(entry.id) || !Number.isSafeInteger(entry.version) || entry.version < 1)
            throw new Failure(0, 'INVALID_RESPONSE');
          setSavedLayout(entry);
          $('layout-server-status').textContent =
            '已保存 ' + entry.id + ' · 版本 ' + entry.version + '；再次保存会创建新版本。';
          const state0 = await request('/layouts/' + entry.id + '/release');
          if (!current(m)) throw new Stale();
          showRelease(entry.id, state0);
          let value;
          try {
            value = await request('/layouts/' + entry.id + '/release', {
              method: 'POST',
              body: {action: 'publish', version: entry.version, expected_revision: state0.revision},
            });
          } catch (error) {
            if (releaseConflict(error) && current(m)) {
              state.releaseView = null;
              setTimeout(() => layoutVersions.conflict(), 0);
            }
            throw error;
          }
          if (!current(m)) throw new Stale();
          showRelease(entry.id, value);
          renderLayoutState();
        },
        {
          label: '表格样式保存并发布',
          uncertain: '保存或发布的结果尚未确认：请打开“历史”核对版本与当前发布，再决定是否重试。',
          conflict: releaseConflictText,
        }
      );
    });
  }
  // 历史 and 发布前确认 are the shared component (versions.js, S09-E; the words of S09-F); these ports are the layout designer's state,
  // requests and words. Opening 历史 reads the list and the release state; a publish that finds the state changed comes back as a 重试.
  const layoutVersions = window.createReportingVersions({
    prefix: 'ly',
    ids: {withdraw: 'layout-release-withdraw', versionsButton: 'layout-versions', publishButton: 'layout-publish'},
    dialogs: lyDialogs,
    texts: {
      thing: '表格样式',
      content: '列',
      dirty: '列或对齐有未保存的修改',
      count: ['列', '列'],
    },
    run: layoutAction,
    state() {
      const saved = layoutSaved(),
        release = layoutRelease(saved),
        dataset = state.query && state.query.dataset;
      return {
        saved,
        latest: state.layoutLatest,
        dirty: layoutDirty(),
        release: release ? {revision: release.revision, published_version: release.published} : null,
        dataset: dataset ? datasetName(dataset, state.query.integration_id) : '—',
        count: state.layout ? state.layout.columns.length : 0,
      };
    },
    readVersions(then) {
      const saved = layoutSaved();
      perform(
        async m => {
          await readLayoutList(m);
          await readLayoutRelease(m, saved);
          renderLayoutState();
          then();
        },
        {label: '表格样式版本'}
      );
    },
    readRelease(then) {
      const saved = layoutSaved();
      perform(
        async m => {
          await readLayoutRelease(m, saved);
          then();
        },
        {label: '发布状态'}
      );
    },
    restore: restoreLayoutVersion,
    publish: publishLayout,
  });
  // The totals of a result as cards: the workbench's and a report's (S28-C). narrowed: the query had filters. formatOf(column) is how the
  // table below the cards shows the column's digits; without it, as in the workbench, they are the source's own.
  function totalCards(summary, result, timezone, narrowed, formatOf) {
    summary.replaceChildren();
    for (const [id, value] of Object.entries(result.totals).slice(0, 20)) {
      const column = result.columns.find(c => c.id === id);
      const unit = column?.currency ? ' / ' + column.currency : column?.unit ? ' / ' + column.unit : '';
      const card = node('div', undefined, 'summary-card');
      // S26-C (ADR 0028 decision 3): the figure is the source's own. It is called a total only where the source declares the metric a sum;
      // of any other (the overall rate, the longest time) the rows on show do not add up to it, and the card says so.
      const sum = !!column && column.aggregation === 'sum';
      const name = column ? present.titled(column.label, column, timezone) : id;
      const said = value === null ? '没有值' : present.said(value, column, timezone);
      card.append(
        node(
          'small',
          sum
            ? narrowed
              ? name + ' · 筛选后范围合计' + unit
              : name + ' · 合计' + unit
            : narrowed
              ? name + ' · 筛选后范围的整体值' + unit
              : name + ' · 整体值' + unit
        ),
        node('strong', value !== null && column && formatOf ? present.format(said, formatOf(column)) : said)
      );
      if (!sum) card.title = '来源给出的整体值，不是各行之和';
      summary.append(card);
    }
  }
  // ---- S28-D (docs/ADR_0031_THE_REPORT.md): the workbench as the place where a report's table is made ----
  // A report carries its own table. Its editor (report-editor.js) sends the person here, where the data is: the report's columns become the
  // layout of the results of its dataset until 用到报表 takes them back or 放弃 leaves them; the person's own layout stands aside meanwhile.
  // state.reportTable: {key, name, binding, address, layout, before, placed, refused}.
  const bound = (binding, to) =>
    !!binding &&
    !!binding.dataset &&
    binding.integration_id === to.integration_id &&
    binding.dataset.id === to.dataset.id &&
    binding.dataset.version === to.dataset.version;
  // A result whose query is known can become a report: a snapshot restored without its query does not say what was asked.
  const reportable = () =>
    !!state.lastResult && !!state.query && !!state.query.integration_id && narrowing.words(state.query).known;
  function renderReportTable() {
    const t = state.reportTable;
    if (!$('report-table-bar')) return;
    document.body.classList.toggle('report-table-on', !!t);
    $('report-table-bar').hidden = !t;
    if (!t) return;
    $('report-table-name').textContent = '正在调整“' + t.name + '”的表格';
    $('report-table-note').textContent = t.refused
      ? '表格与这次的数据不相符：' + t.refused
      : t.placed
        ? '在下面的“调整表格”里改列、名称、格式与小计，改好后按“用到报表”。'
        : '选好公司，按“快速预览”：报表的表格会显示在真实数据上。';
    $('report-table-use').disabled = !t.placed;
  }
  // The layout on show is the report's while the result is of its dataset: kept before anything replaces it.
  function holdReportTable() {
    const t = state.reportTable;
    if (t && t.placed && state.layout && bound(state.layout.binding, t.binding)) t.layout = copy(state.layout);
  }
  function placeReportTable() {
    const t = state.reportTable;
    if (!t || !bound(state.query, t.binding)) return;
    holdReportTable();
    try {
      applyLayout(t.layout, true);
      t.placed = true;
      t.refused = '';
      $('report-designer').open = true;
    } catch (error) {
      t.refused = error instanceof LayoutRefusal ? error.message : errorMessage(error);
    }
    renderReportTable();
  }
  async function designReportTable(request) {
    const old = state.reportTable;
    state.reportTable = {
      key: request.key,
      name: request.name,
      binding: request.binding,
      address: request.address,
      layout: normalizeLayout(Object.assign({schema_version: '1.1', binding: request.binding}, request.table), true),
      before: old ? old.before : state.layout,
      placed: false,
      refused: '',
    };
    openPage('workspace');
    renderReportTable();
    if (state.lastResult && bound(state.query, request.binding)) return placeReportTable();
    if (state.product !== request.binding.integration_id) await loadProduct(request.binding.integration_id);
    const wanted = request.binding.dataset.id + '@' + request.binding.dataset.version;
    if ($('query-dataset').value !== wanted) {
      $('query-dataset').value = wanted;
      $('query-dataset').dispatchEvent(new Event('change'));
    }
  }
  function endReportTable(use) {
    const t = state.reportTable;
    if (!t) return;
    holdReportTable();
    state.reportTable = null;
    state.layout = t.before;
    if (state.lastResult) {
      renderDesigner();
      renderTable(state.lastResult);
      renderLayoutState();
    }
    renderReportTable();
    if (use && !reports.editor.table(t.key, t.layout)) {
      notify('这张报表的编辑已经结束，表格没有用上。', 'error');
      return openPage('reports');
    }
    openPage(t.address);
  }
  function renderResult(result, query, meta) {
    checkResult(result);
    holdReportTable();
    state.lastResult = result;
    state.query = copy(query);
    placeReportTable();
    renderDesigner();
    renderTable(result);
    dashboard.refresh(result, query, meta && {id: state.snapshot, total: meta.total});
    documents.refresh(result, query);
    // S20-B (ADR 0023 decision 5): the scope of this result in words. A query with filters is narrowed, and the rows and totals the
    // server returned are the narrowed scope's: the total cards, the subtitle and the evidence line say so, so that nobody reads a
    // filtered total as the whole. A snapshot shown without its query (loadSnapshot: restored by id, or listed by the server in a
    // later session) says that its filters and sort are the snapshot's own, not known here.
    const narrowed = narrowing.words(query, result.columns);
    const summary = $('result-summary');
    totalCards(summary, result, query.timezone, narrowed.count > 0, column =>
      present.effectiveFormat(column, null, query)
    );
    summary.hidden = !summary.children.length;
    $('result-table-wrap').hidden = !result.rows.length;
    $('result-empty').hidden = !!result.rows.length;
    if (!result.rows.length) {
      $('result-empty').replaceChildren(node('b', '没有符合条件的数据'), node('p', '请检查数据日期与公司选择。'));
    }
    $('result-title').textContent = datasetTitle(
      state.datasets.find(d => d.dataset.id === query.dataset.id && d.dataset.version === query.dataset.version) || {
        columns: result.columns,
        dataset: query.dataset,
      }
    );
    // All of the data is the normal case; only a preview is worth a word.
    $('result-kind').hidden = !!meta;
    $('result-tools').hidden = false;
    $('result-kind').textContent = meta ? '已取数' : '快速预览';
    $('result-kind').className = 'badge' + (meta ? '' : ' neutral');
    const subtitle = meta
      ? '数据日期 ' + query.as_of + ' · ' + query.timezone
      : '当前显示 ' +
        result.rows.length +
        ' 行 · ' +
        (result.completeness === 'preview' ? '只是前几行的预览' : '这就是全部');
    $('result-subtitle').textContent = [
      subtitle,
      ...(!narrowed.known
        ? ['筛选与排序以取数时为准']
        : narrowed.count
          ? ['已按 ' + narrowed.count + ' 个筛选缩小范围，合计是筛选后的范围']
          : []),
    ].join(' · ');
    const evidence = $('result-evidence');
    evidence.replaceChildren();
    // The scope first, then what binds it: the query digest covers the filters and the sort (ADR 0023 decision 3).
    if (!narrowed.known) evidence.append(node('span', '筛选与排序：以取数时为准'));
    else {
      if (narrowed.count) evidence.append(node('span', '范围已缩小：行与合计只含符合全部筛选的数据'));
      for (const line of narrowed.filters) evidence.append(node('span', '筛选：' + line));
      if (narrowed.order) evidence.append(node('span', '排序：' + narrowed.order));
    }
    const facts = node('details'),
      line = node('div', undefined, 'evidence-facts');
    facts.append(node('summary', '核对信息'), line);
    if (result.evidence)
      for (const [label, key] of [
        ['查询编号', 'query_hash'],
        ['来源引用', 'source_snapshot_ref'],
        ['数据版本', 'source_watermark'],
      ]) {
        const value = result.evidence[key];
        if (typeof value === 'string') {
          const span = node('span', label + ' ' + (value.length > 40 ? value.slice(0, 36) + '…' : value));
          span.title = value;
          line.append(span);
        }
      }
    if (line.children.length) evidence.append(facts);
    evidence.hidden = !evidence.children.length;
    $('refresh-result').disabled = false;
    $('result-pager').hidden = !meta;
    if (meta) {
      state.pages = Math.max(1, Math.ceil(meta.total / Number(state.pageLimit)));
      state.large = meta.total > 1000;
      $('page-info').textContent = '第 ' + state.page + ' 页 · 共 ' + meta.total + ' 行';
      $('page-number').max = String(state.pages);
      $('page-number').value = String(state.page);
      pagerButtons(false);
    }
    $('export').disabled = !state.snapshot || state.busy > 0;
    $('export-pdf').disabled = !state.snapshot || state.busy > 0 || pdfRefused();
    exportHint();
    updateChip();
    if (typeof query.integration_id === 'string' && Array.isArray(query.company_ids))
      lastScope.set(query.integration_id, query.company_ids.slice());
    if (drawer.isOpen()) drawer.close();
    if (embedded) setTimeout(openResource, 0);
  }
  function renderJobs() {
    // S07-E: the rail's badge counts every job the console knows; the list and its note show the ones the filter keeps.
    const all = Array.from(state.jobs.values()).reverse(),
      f = state.jobsFilter,
      filtered = !!(f.kind || f.state);
    const values = all.filter(j => (!f.kind || j.kind === f.kind) && (!f.state || j.state === f.state));
    // The navigation counts what is still on its way; what is done is no news.
    const going = all.filter(j => j.state === 'queued' || j.state === 'running').length;
    $('task-count').textContent = String(going);
    $('task-count').hidden = !going;
    $('tasks-note').textContent = values.length + ' 项';
    $('tasks-empty').hidden = !!values.length;
    $('tasks-table-wrap').hidden = !values.length;
    const body = $('tasks-body');
    body.replaceChildren();
    const emptyTitle = $('tasks-empty').querySelector('b');
    if (emptyTitle) emptyTitle.textContent = filtered ? '没有符合筛选的任务' : '还没有任务';
    if ($('tasks-more')) {
      const full = state.jobs.size >= maxKnownJobs;
      $('tasks-more').hidden = !state.jobsMore && !full;
      $('tasks-more-button').hidden = !state.jobsMore || full;
      $('tasks-more-note').textContent = full ? '已显示 ' + maxKnownJobs + ' 项；更早的任务请按编号打开。' : '';
    }
    for (const j of values) {
      const row = node('tr');
      const title = node('td');
      title.append(
        node(
          'b',
          j.kind === 'export'
            ? j.print
              ? '打印 ' + j.print.documents + ' 份单据 · “' + j.report.name + '”版本 ' + j.report.version
              : exportFormats[j.format || 'xlsx'].label +
                ' 导出' +
                (j.layout ? ' · 表格样式版本 ' + j.layout.version : '') +
                (j.report ? ' · “' + j.report.name + '”版本 ' + j.report.version : '')
            : j.kind === 'snapshot'
              ? j.report
                ? '报表“' + j.report.name + '”版本 ' + j.report.version
                : '查询'
              : j.kind === 'issue'
                ? issueTitle(j)
                : '私有任务'
        )
      );
      // S23-B: the layout an export printed, by id in the title (the version is in the words).
      if (j.layout) title.title = '表格样式 ' + j.layout.id + ' · 版本 ' + j.layout.version;
      // S28-C: what a report was run with, under its name.
      if (j.report && j.kind === 'snapshot' && j.report.parameters)
        title.append(
          node(
            'small',
            j.report.parameters.map(p => p.label + ' ' + p.values.map(companyName).join('、')).join('；'),
            'task-of'
          )
        );
      // Of what data: its dataset, companies and date; an export and an issue are of a result the list may still have the query of.
      const words = jobData(j);
      if (words) title.append(node('small', words, 'task-of'));
      const id = node('small', '编号 ' + j.job_id.slice(0, 8), 'task-id');
      id.title = j.job_id;
      title.append(id);
      const at = node('td', j.submitted_at ? when(j.submitted_at) : '—');
      const status = node('td');
      status.append(
        node(
          'span',
          j.kind === 'issue' && j.issue.cancellation
            ? '已作废'
            : (statuses[j.state] || '待刷新') +
                (j.state === 'failed' && j.error_code ? ' · ' + (jobFailures[j.error_code] || j.error_code) : ''),
          'badge' +
            (j.kind === 'issue' && j.issue.cancellation
              ? ' danger'
              : j.state === 'failed' || j.state === 'restricted'
                ? ' danger'
                : j.state === 'succeeded'
                  ? ''
                  : ' neutral')
        )
      );
      const actions = node('td');
      if (!['succeeded', 'failed', 'cancelled'].includes(j.state))
        actions.append(button('刷新', () => refreshTask(j.job_id)));
      // A job whose read has expired no longer has a result to view or a file to download (S04-B): what the server says is kept for good is the job, its ids and, for an issue, its record.
      if (j.expired && j.state === 'succeeded') actions.append(node('span', '已过期并清除', 'badge neutral expired'));
      const served = j.snapshot_id && j.state === 'succeeded' && !j.expired;
      // A run is shown by its report; its frozen rows, all their columns, are the workbench's to show as ever.
      if (served && j.report && j.kind === 'snapshot' && reports)
        actions.append(
          button('打开报表', () =>
            openPage('reports/' + (j.report.space === 'team' ? 'team' : 'my') + '/' + j.report.id, {job: j})
          )
        );
      if (served)
        actions.append(
          button(j.report ? '原始数据' : '查看结果', () =>
            perform(
              async m => {
                await loadSnapshot(j.snapshot_id, j.query || null, m, true);
                if (current(m)) openPage('workspace');
              },
              taskContext(j.job_id, '任务查看')
            )
          )
        );
      // S24-C: a cancelled document is no longer handed out.
      if (j.artifact_id && j.state === 'succeeded' && !j.expired && !(j.kind === 'issue' && j.issue.cancellation))
        actions.append(
          button('下载', () =>
            perform(
              m => download(j.artifact_id, m, j.format, j.kind === 'issue' ? issuedName(j.issue.number) : undefined),
              taskContext(j.job_id, '任务下载')
            )
          )
        );
      const until = window.reportingServedUntil.note(j, j.kind !== 'snapshot');
      if (until) actions.append(until);
      // A running issue job sits between the product's reservation and its confirmation: it finishes, or fails and voids. Only a queued one is cancelled.
      if (j.state === 'queued' || (j.state === 'running' && j.kind !== 'issue'))
        actions.append(button('取消', () => cancelJob(j.job_id), 'danger'));
      row.append(title, at, status, actions);
      if (j.error_code) status.title = j.error_code;
      body.append(row);
    }
  }
  // Why a task failed, in a person's words; the code is in the title, and stands where there are none.
  const jobFailures = {
    AUTH_SCOPE_DENIED: '没有权限，或数据已经变化',
    SOURCE_UNAVAILABLE: '业务系统没有应答',
    AUTHORITY_UNAVAILABLE: '业务系统没有应答',
    RESULT_TOO_LARGE: '结果太大，请缩小范围',
    BUDGET_EXCEEDED: '结果太大，请缩小范围',
    DOCUMENT_LAYOUT: '内容放不下，请调整版式',
    TEMPLATE_NOT_PUBLISHED: '模板没有发布',
    EXECUTION_FAILED: '没有完成，请重试',
    INTEGRITY_FAILURE: '数据核对不一致，请重试',
    UNSUPPORTED_COMBINATION: '这个数据集不支持这样的查询',
    RUN_TIMEOUT: '运行超时，请重试或缩小范围',
    LEASE_LOST: '运行中断，请重试',
    ISSUE_UNRECONCILED: '未能通知业务系统作废预留，请联系管理员',
  };
  // A company by its name wherever a directory of the session has it; any other value stands as it is.
  function companyName(value) {
    for (const directory of state.companies.values()) {
      const known = ((directory && directory.companies) || []).find(c => c.id === value);
      if (known) return known.name;
    }
    return value;
  }
  // The directories of the products a list speaks of, asked once; whether there is more to say than before. A directory that does not
  // answer leaves the ids.
  async function learnCompanies(products) {
    const epoch = state.epoch,
      held = state.session ? state.session.integrations : [],
      wanted = [...new Set(products)].filter(id => held.includes(id) && !state.companies.has(id));
    let learnt = false;
    for (const id of wanted.slice(0, 8)) {
      try {
        const directory = await askCompanies(id);
        if (epoch !== state.epoch) return false;
        if (!state.companies.has(id)) state.companies.set(id, directory);
        learnt = true;
      } catch (error) {
        if (epoch !== state.epoch) return false;
      }
    }
    return learnt;
  }
  function jobData(j) {
    const of =
      j.query ||
      (j.snapshot_id &&
        Array.from(state.jobs.values()).find(k => k.kind === 'snapshot' && k.snapshot_id === j.snapshot_id && k.query)
          ?.query);
    if (!of || !of.dataset || (j.report && j.kind === 'snapshot')) return '';
    return [datasetName(of.dataset, of.integration_id), companies.text(of.company_ids, of.integration_id), of.as_of]
      .filter(Boolean)
      .join(' · ');
  }
  // The number is the source product's: 1..32 of A-Za-z0-9._- starting with a letter or digit. A job view carries it only once the job succeeded.
  const validNumber = n => typeof n === 'string' && /^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$/.test(n);
  const issuedName = n => {
    if (!validNumber(n)) throw new Failure(0, 'INVALID_RESPONSE');
    return 'issued-' + n + '.pdf';
  };
  // A task shows its number once it has one; until then it waits for the product, and one that failed or was cancelled was never issued.
  // A 2.0 issue names its group instead of a row (S03-K): the title says which, with the key values the caller asked for.
  const issueGroup = j => (j.issue.group ? ' · 分组 ' + window.reportingIssueGroup.text(j.issue.group) : '');
  const issueTitle = j =>
    (validNumber(j.issue.number)
      ? '正式出具 No. ' + j.issue.number
      : j.state === 'failed' || j.state === 'cancelled'
        ? '正式出具（未出具）'
        : '正式出具（编号待业务系统确认）') + issueGroup(j);
  const validCode = c => typeof c === 'string' && /^[A-Z][A-Z0-9_]{0,63}$/.test(c);
  function checkIssue(v, state) {
    return (
      !!v &&
      typeof v === 'object' &&
      (state === 'succeeded' ? validNumber(v.number) : v.number === undefined) &&
      isID(v.template_id) &&
      Number.isSafeInteger(v.template_version) &&
      v.template_version >= 1 &&
      typeof v.template_sha256 === 'string' &&
      /^[a-f0-9]{64}$/.test(v.template_sha256) &&
      (v.batch === undefined || isID(v.batch)) &&
      (v.cancellation === undefined || (state === 'succeeded' && window.reportingCancellation.valid(v.cancellation))) &&
      (v.group === undefined
        ? Number.isSafeInteger(v.row_index) && v.row_index >= 0
        : v.row_index === undefined && window.reportingIssueGroup.valid(v.group))
    );
  }
  function checkJob(j) {
    if (
      !j ||
      !isID(j.job_id) ||
      !['snapshot', 'export', 'issue'].includes(j.kind) ||
      !Object.hasOwn(statuses, j.state) ||
      (j.snapshot_id && !isID(j.snapshot_id)) ||
      (j.artifact_id && !isID(j.artifact_id)) ||
      (j.format !== undefined &&
        (j.kind === 'snapshot' || j.format === 'xlsx' || !Object.hasOwn(exportFormats, j.format))) ||
      (j.kind === 'issue') !== (j.issue !== undefined) ||
      (j.kind === 'issue' && (j.format !== 'pdf' || !checkIssue(j.issue, j.state))) ||
      (j.error_code !== undefined && (j.state !== 'failed' || !validCode(j.error_code))) ||
      (j.expired !== undefined && (j.expired !== true || j.state !== 'succeeded')) ||
      !window.reportingServedUntil.valid(j) ||
      // S23-B: an export that carried a layout names it: {id, version}, nothing else; no other kind carries one.
      (j.layout !== undefined &&
        (j.kind !== 'export' ||
          !j.layout ||
          typeof j.layout !== 'object' ||
          Object.keys(j.layout).sort().join(',') !== 'id,version' ||
          !isID(j.layout.id) ||
          !Number.isSafeInteger(j.layout.version) ||
          j.layout.version < 1)) ||
      // S32-B: a print says how many documents its file has, through which template version.
      (j.print !== undefined &&
        (j.kind !== 'export' ||
          j.format !== 'pdf' ||
          !j.report ||
          !j.print ||
          typeof j.print !== 'object' ||
          Object.keys(j.print).sort().join(',') !== 'documents,template_id,template_version' ||
          !isID(j.print.template_id) ||
          !Number.isSafeInteger(j.print.template_version) ||
          j.print.template_version < 1 ||
          !Number.isSafeInteger(j.print.documents) ||
          j.print.documents < 1 ||
          j.print.documents > 500)) ||
      (j.report !== undefined && (j.kind === 'issue' || j.layout !== undefined || !validReportRun(j.report)))
    )
      throw new Failure(0, 'INVALID_RESPONSE');
  }
  // S28-B: which report a job is a run of, or an export of; the parameters go when retention clears the job's query.
  function validReportRun(v) {
    return (
      !!v &&
      typeof v === 'object' &&
      Object.keys(v).every(k => ['id', 'version', 'space', 'name', 'parameters'].includes(k)) &&
      isID(v.id) &&
      Number.isSafeInteger(v.version) &&
      v.version >= 1 &&
      (v.space === undefined || v.space === 'team') &&
      typeof v.name === 'string' &&
      v.name.length >= 1 &&
      v.name.length <= 200 &&
      (v.parameters === undefined ||
        (Array.isArray(v.parameters) &&
          v.parameters.length <= 32 &&
          v.parameters.every(
            p =>
              !!p &&
              typeof p.id === 'string' &&
              typeof p.label === 'string' &&
              Array.isArray(p.values) &&
              p.values.every(x => typeof x === 'string')
          )))
    );
  }
  // The server's listing of the identity's jobs (S07-C): a list of at most 100 job views, each checked as a poll's answer is, no id twice.
  function checkJobs(list) {
    if (!Array.isArray(list) || list.length > 100) throw new Failure(0, 'INVALID_RESPONSE');
    const seen = new Set();
    for (const j of list) {
      checkJob(j);
      if (seen.has(j.job_id)) throw new Failure(0, 'INVALID_RESPONSE');
      seen.add(j.job_id);
    }
  }
  // loadJobs makes the server's list the task list: the identity's newest 50 jobs in the server's order (GET /jobs), each keeping what this
  // session knew of it (the query behind a snapshot); what the session knows and the server did not list (a restored job outside the window)
  // stays, older than the listed. The list is read after sign-in, when the panel opens and by 刷新状态; what it says of a result is not an
  // authorization: 查看结果 and 下载 ask the server, which asks the source, as they always did.
  // S07-E: the page is the filter's (kind, state) and the next one starts after its last job (加载更多), until the console knows maxKnownJobs.
  function jobsPath(before) {
    const f = state.jobsFilter;
    return (
      '/jobs?limit=' +
      jobsPage +
      (f.kind ? '&kind=' + f.kind : '') +
      (f.state ? '&state=' + f.state : '') +
      (before ? '&before=' + encodeURIComponent(before) : '')
    );
  }
  // Only the latest read of the first page counts: one started by a filter, the panel or 刷新状态 may still be on its way when the next starts.
  let jobsReads = 0;
  async function loadJobs() {
    const epoch = state.epoch,
      read = ++jobsReads;
    const list = await request(jobsPath(''));
    if (epoch !== state.epoch || read !== jobsReads) throw new Stale();
    checkJobs(list);
    const next = new Map();
    for (const [id, j] of state.jobs) if (!list.some(v => v.job_id === id)) next.set(id, j);
    for (const j of list.slice().reverse()) next.set(j.job_id, Object.assign({}, state.jobs.get(j.job_id) || {}, j));
    state.jobs = next;
    state.jobsMore = list.length === jobsPage ? list.at(-1).job_id : '';
    renderJobs();
    return list.length;
  }
  // The older page goes before everything the console knows; a job it already knows keeps its place and what it knew.
  async function loadMoreJobs() {
    const epoch = state.epoch,
      before = state.jobsMore,
      read = jobsReads;
    if (!before) return 0;
    const list = await request(jobsPath(before));
    if (epoch !== state.epoch || state.jobsMore !== before || read !== jobsReads) throw new Stale();
    checkJobs(list);
    const next = new Map();
    for (const j of list.slice().reverse()) if (!state.jobs.has(j.job_id)) next.set(j.job_id, j);
    for (const [id, j] of state.jobs) next.set(id, j);
    while (next.size > maxKnownJobs) next.delete(next.keys().next().value);
    state.jobs = next;
    state.jobsMore = list.length === jobsPage ? list.at(-1).job_id : '';
    renderJobs();
    return list.length;
  }
  function rememberJob(j, context) {
    checkJob(j);
    const previous = state.jobs.get(j.job_id) || {};
    const known = Object.assign({}, previous, context || {}, j);
    // Until when the result is served is this answer's to say: a result that is over says no time, and an older one is not kept (S25-C).
    if (j.result_expires_at === undefined) delete known.result_expires_at;
    state.jobs.set(j.job_id, known);
    if (state.jobs.size > maxKnownJobs) state.jobs.delete(state.jobs.keys().next().value);
    renderJobs();
    return state.jobs.get(j.job_id);
  }
  async function refreshJob(id) {
    const epoch = state.epoch;
    try {
      const j = await request('/jobs/' + encodeURIComponent(id));
      if (epoch !== state.epoch) throw new Stale();
      return rememberJob(j);
    } catch (error) {
      if (epoch !== state.epoch) throw new Stale();
      const j = state.jobs.get(id);
      if (j && [403, 404, 503].includes(error.status) && error.code !== 'OVERLOADED') {
        j.state = 'restricted';
        delete j.snapshot_id;
        delete j.artifact_id;
        delete j.result_expires_at;
        renderJobs();
      }
      throw error;
    }
  }
  function taskContext(id, label) {
    return {snapshot: state.jobs.get(id)?.snapshot_id, label: label};
  }
  async function refreshTask(id, m = mark()) {
    const context = taskContext(id, '任务刷新');
    try {
      await refreshJob(id);
      return true;
    } catch (error) {
      fail(error, m, context);
      return false;
    }
  }
  async function cancelJob(id) {
    const m = mark(),
      context = taskContext(id, '任务取消');
    try {
      const j = await request('/jobs/' + encodeURIComponent(id) + '/cancel', {method: 'POST'});
      rememberJob(j);
      if (current(m))
        notify(
          j.state === 'cancelled'
            ? '任务已取消。'
            : j.kind === 'issue' && j.state === 'running'
              ? '出具任务已开始执行，不能取消；它会完成，或失败并通知业务系统作废预留。'
              : '任务已结束，未更改已发布结果。'
        );
    } catch (error) {
      fail(error, m, context);
    }
  }
  // space (an issue): the template's space when it is not the one the console works in (S09-G); the fingerprint of a pending submission
  // includes the route, so that one idempotency key never names two requests.
  async function submit(kind, payload, context, verify, space) {
    const path =
      kind === 'snapshot'
        ? '/snapshot-jobs'
        : kind === 'issue'
          ? window.reportingTemplateSpace.path('/issues', space)
          : '/exports';
    const fingerprint = kind + path + JSON.stringify(payload);
    if (!state.pending || state.pending.fingerprint !== fingerprint)
      state.pending = {fingerprint: fingerprint, key: crypto.randomUUID()};
    const key = state.pending.key;
    try {
      const job = await request(path, {
        method: 'POST',
        body: payload,
        key: key,
      });
      checkJob(job);
      if (verify) verify(job);
      rememberJob(job, context);
      state.pending = null;
      return job;
    } catch (error) {
      if (error.status >= 400 && error.status < 500) state.pending = null;
      throw error;
    }
  }
  async function poll(id, m) {
    for (let i = 0; i < 100; i++) {
      if (!current(m)) throw new Stale();
      const job = await refreshJob(id);
      if (!current(m)) throw new Stale();
      if (!['queued', 'running'].includes(job.state)) return job;
      await new Promise(resolve => setTimeout(resolve, 300));
    }
    if (!current(m)) throw new Stale();
    notify('任务仍在服务器执行，可在任务与下载继续查看。');
    return null;
  }
  async function perform(fn, context) {
    if (state.busy || state.catalogLoading) return;
    const m = mark();
    busy(1);
    try {
      await fn(m);
    } catch (error) {
      fail(error, m, context);
    } finally {
      if (m.epoch === state.epoch) busy(-1);
    }
  }
  // S20-B: a 422 of a query that carries filters or a sort is told as theirs. The console sent what the catalogue on the page declares
  // and what it could check; the server, or the source behind it, takes less (a catalogue that changed since, a value only the source
  // can judge), and its refusal is the truth.
  function narrowingRefused(error, q) {
    if (
      error &&
      error.status === 422 &&
      error.code === 'UNSUPPORTED_COMBINATION' &&
      (q.filters.length || q.sort.length)
    )
      error.code = 'NARROWING_UNSUPPORTED';
    return error;
  }
  async function preview(m) {
    const q = buildQuery();
    clearResult();
    const result = await request('/queries', {method: 'POST', body: q}).catch(error => {
      throw narrowingRefused(error, q);
    });
    if (!current(m)) throw new Stale();
    renderResult(result, q, null);
    notify('这是前几行的预览。要看全部或导出，请按“查询”。', 'success');
  }
  // first: from the first page; at: that page, by its number (S29-D); neither: the next one.
  async function loadSnapshot(id, query, m, first, at) {
    if (!isID(id)) throw new Failure(400, 'INVALID_REQUEST');
    if (!first && (state.snapshot !== id || (!at && !state.cursor))) throw new Failure(400, 'INVALID_REQUEST');
    const next = first || at ? '' : state.cursor,
      targetPage = first ? 1 : at || state.page + 1;
    const limit = $('page-size').value;
    if (!['2', '25', '50'].includes(limit)) throw new Failure(400, 'INVALID_REQUEST');
    state.pageLimit = limit;
    const page = await request(
      '/snapshots/' +
        id +
        '/rows?limit=' +
        encodeURIComponent(limit) +
        (next ? '&cursor=' + encodeURIComponent(next) : at > 1 ? '&from=' + (at - 1) * Number(limit) : '')
    );
    if (!current(m)) throw new Stale();
    checkResult(page);
    if (
      page.snapshot_id !== id ||
      !Number.isSafeInteger(page.total_row_count) ||
      page.total_row_count < 0 ||
      page.total_row_count > 1000000 ||
      (page.next_cursor && typeof page.next_cursor !== 'string')
    )
      throw new Failure(0, 'INVALID_RESPONSE');
    if (!query) {
      const known = Array.from(state.jobs.values()).find(j => j.snapshot_id === id);
      query = known?.query;
    }
    if (!query) {
      // The query is not known here; its timezone is, and the instants of the page are shown in it (S26-C).
      query = {
        dataset: {id: '保存的结果', version: ''},
        as_of: '原数据日期',
        timezone: typeof page.timezone === 'string' && page.timezone ? page.timezone : '数据的时区',
      };
    }
    state.snapshot = id;
    state.cursor = page.next_cursor || '';
    state.page = targetPage;
    renderResult(page, query, {total: page.total_row_count});
    busy(0);
  }
  async function createSnapshot(m) {
    // The result on show is cleared once the submission is answered, or refused for any reason but a quota: a quota refusal leaves the page as it was.
    const q = buildQuery();
    let job;
    try {
      job = await submit('snapshot', q, {query: copy(q), integration: q.integration_id});
    } catch (error) {
      if (error.code !== 'QUOTA_EXCEEDED' && error.code !== 'OVERLOADED') clearResult();
      throw narrowingRefused(error, q);
    }
    clearResult();
    if (!current(m)) throw new Stale();
    notify('正在查询…');
    const done = await poll(job.job_id, m);
    if (!done) return;
    if (done.state === 'succeeded' && done.snapshot_id) {
      await loadSnapshot(done.snapshot_id, q, m, true);
      if (current(m)) notify('查询完成，可以翻页查看或导出。', 'success');
    } else
      notify(
        done.state === 'cancelled' ? '查询已取消。' : '查询失败，请检查查询条件。',
        done.state === 'cancelled' ? '' : 'error'
      );
  }
  // layoutId (S23-B): the saved layout the file carries; the server uses its latest saved version and the job names it. Its refusals are
  // the layout's: 422 a layout of another dataset, 400 a saved layout that no longer fits the dataset's rules.
  async function createExport(m, format, layoutId) {
    const id = state.snapshot;
    const query = copy(state.query);
    const kind = exportFormats[format];
    if (!id || !kind || (layoutId !== undefined && !isID(layoutId))) throw new Failure(400, 'INVALID_REQUEST');
    const payload = format === 'xlsx' ? {snapshot_id: id} : {snapshot_id: id, format: format};
    if (layoutId) payload.layout_id = layoutId;
    let job;
    try {
      job = await submit('export', payload, {query: query, integration: query.integration_id});
    } catch (error) {
      if (layoutId && error && error.status === 422) error.code = 'LAYOUT_EXPORT_UNSUPPORTED';
      if (layoutId && error && error.status === 400) error.code = 'LAYOUT_EXPORT_INVALID';
      throw error;
    }
    if (!current(m)) throw new Stale();
    if (job.kind !== 'export' || (job.format || 'xlsx') !== format) throw new Failure(0, 'INVALID_RESPONSE');
    if (layoutId && (!job.layout || job.layout.id !== layoutId)) throw new Failure(0, 'INVALID_RESPONSE');
    notify(kind.label + ' 导出任务已提交' + (job.layout ? '（表格样式版本 ' + job.layout.version + '）' : '') + '。');
    const done = await poll(job.job_id, m);
    if (!done) return;
    if (done.state === 'succeeded' && done.artifact_id) await download(done.artifact_id, m, done.format);
    else
      notify(
        done.state === 'cancelled' ? '导出任务已取消。' : '导出任务失败，未生成可下载文件。',
        done.state === 'cancelled' ? '' : 'error'
      );
  }
  // space: the template's space (S12-C) when the caller names one; else the space the console works in.
  async function createIssue(m, body, banded, space) {
    const query = copy(state.query);
    if (!state.snapshot || body.snapshot_id !== state.snapshot) throw new Failure(400, 'INVALID_REQUEST');
    // The view must be the job that was asked for, before the key is spent or the task kept.
    const job = await submit(
      'issue',
      body,
      {query: query, integration: query.integration_id},
      j => {
        if (
          j.kind !== 'issue' ||
          j.issue.template_id !== body.template_id ||
          j.issue.template_version !== body.version ||
          (banded
            ? j.issue.group === undefined || j.issue.row_index !== undefined
            : j.issue.group !== undefined || j.issue.row_index !== body.row_index)
        )
          throw new Failure(0, 'INVALID_RESPONSE');
      },
      space
    ).catch(error => {
      // The product or the deployment cannot issue (or the row or the template cannot be printed): not the dataset's query shape, which is what a 422 otherwise says.
      if (error && error.status === 422 && error.code === 'UNSUPPORTED_COMBINATION') error.code = 'ISSUE_UNSUPPORTED';
      throw error;
    });
    if (!current(m)) throw new Stale();
    // The job view carries no number until the source product has confirmed the issue, so there is nothing to name before then.
    notify(
      '正式出具任务已提交' +
        (job.issue.group ? '（分组 ' + window.reportingIssueGroup.text(job.issue.group) + '）' : '') +
        '，正在等待业务系统确认编号；任务成功后才有编号和可下载的正式文件。'
    );
    const done = await poll(job.job_id, m);
    if (!done) return;
    if (done.state === 'succeeded') {
      if (!done.artifact_id) throw new Failure(0, 'INVALID_RESPONSE');
      if (embed) embed.event('issued', {job_id: done.job_id});
      await download(
        done.artifact_id,
        m,
        'pdf',
        issuedName(done.issue.number),
        undefined,
        '业务系统已确认编号 No. ' +
          done.issue.number +
          (done.issue.group ? '（分组 ' + window.reportingIssueGroup.text(done.issue.group) + '）' : '') +
          '；'
      );
    } else
      notify(
        done.state === 'cancelled' ? '出具任务已取消，未生成正式文件。' : issueFailure(done),
        done.state === 'cancelled' ? '' : 'error'
      );
  }
  // Why an issue job failed, in the source product's terms.
  function issueFailure(j) {
    if (j.error_code === 'AUTH_SCOPE_DENIED')
      return '出具失败（AUTH_SCOPE_DENIED）：业务系统拒绝出具——您没有出具权限、单据还没有批准，或数据已经变化。没有生成正式文件。';
    if (j.error_code === 'ISSUE_UNRECONCILED')
      return (
        '出具失败（ISSUE_UNRECONCILED）：平台未能通知业务系统作废其为本任务预留的编号，业务系统处可能仍保留该预留。请联系管理员，并提供任务 ID ' +
        j.job_id +
        '。'
      );
    return '出具任务失败（' + (j.error_code || '未知原因') + '）；未生成正式文件。';
  }
  async function download(id, m, format, name, expectedDigest, prefix) {
    const kind = exportFormats[format || 'xlsx'];
    if (!isID(id) || !kind || format === 'xlsx') throw new Failure(400, 'INVALID_REQUEST');
    const bytes = await request('/artifacts/' + id + '/content', {binary: kind.media});
    if (!current(m)) throw new Stale();
    if (String.fromCharCode(...bytes.subarray(0, kind.magic.length)) !== kind.magic)
      throw new Failure(409, 'INTEGRITY_FAILURE');
    if (expectedDigest) {
      const sum = new Uint8Array(await crypto.subtle.digest('SHA-256', bytes));
      if (!current(m)) throw new Stale();
      if (Array.from(sum, b => b.toString(16).padStart(2, '0')).join('') !== expectedDigest)
        throw new Failure(409, 'INTEGRITY_FAILURE');
    }
    const url = URL.createObjectURL(new Blob([bytes], {type: kind.media}));
    const link = node('a');
    link.href = url;
    link.download = name || 'report-' + id + '.' + kind.extension;
    document.body.append(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
    notify((prefix || '') + kind.label + ' 已开始下载。', 'success');
  }
  document.querySelectorAll('[data-page]').forEach(b => b.addEventListener('click', () => openPage(b.dataset.page)));
  document.querySelectorAll('[data-open]').forEach(b => b.addEventListener('click', () => openPage(b.dataset.open)));
  if (!embedded) {
    $('connect-form').addEventListener('submit', connect);
    $('logout').addEventListener('click', () => disconnect());
    $('sh-data-chip').addEventListener('click', () => drawer.open($('sh-data-chip')));
    $('nav-toggle').addEventListener('click', () => navigation(true));
    $('nav-scrim').addEventListener('click', () => navigation(false));
    $('app-rail').addEventListener('keydown', e => {
      if (e.key === 'Escape') navigation(false);
    });
    document.querySelectorAll('[data-panel="tasks"]').forEach(b =>
      b.addEventListener('click', () => {
        // On a phone the navigation goes as the panel comes, and its button has the focus back when the panel closes.
        const from = document.body.classList.contains('nav-open') ? $('nav-toggle') : b;
        navigation(false);
        if (tasksPanel.isOpen()) tasksPanel.close();
        else tasksPanel.open(from);
      })
    );
  }
  $('query-product').addEventListener('change', () =>
    loadProduct($('query-product').value).catch(error => fail(error))
  );
  $('query-dataset').addEventListener('change', () => {
    // S20-B: the filters and the sort are the dataset's: another dataset starts them over from its own declaration.
    narrowing.show(selected());
    queryChanged();
    queryHint();
    $('query-date').value = selected() ? dateInZone(selected().timezone) : '';
  });
  for (const id of ['query-companies', 'query-date']) $(id).addEventListener('input', queryChanged);
  // ADR 0016 (S10-B): 重新检查 asks every product's source again, without the cache.
  if ($('refresh-connections'))
    $('refresh-connections').addEventListener('click', () => {
      if (state.session) checkConnections(true).catch(() => {});
    });
  if ($('schedules-refresh')) {
    $('schedules-refresh').addEventListener('click', () => perform(() => loadSchedules(), {label: '定时报表'}));
    $('schedules-new').addEventListener('click', () => openScheduleDialog($('schedules-new')));
    $('schedule-from-result').addEventListener('click', () => openScheduleDialog($('schedule-from-result')));
    $('schedule-runs-close').addEventListener('click', () => {
      state.schedules.runsOf = '';
      renderRuns();
    });
    $('sc-frequency').addEventListener('change', scheduleFields);
    $('sc-create').addEventListener('click', () => perform(m => createSchedule(m), {label: '新建定时报表'}));
    $('sc-form').addEventListener('submit', e => e.preventDefault());
    $('admin-refresh').addEventListener('click', () => perform(() => loadAdmin(), {label: '连接与权限'}));
    $('admin-check').addEventListener('click', () => checkConnections(true));
  }
  if ($('audit-refresh')) {
    $('audit-refresh').addEventListener('click', () => perform(() => loadAudit(false), {label: '操作记录'}));
    $('audit-more-button').addEventListener('click', () => perform(() => loadAudit(true), {label: '操作记录'}));
    $('audit-scope').addEventListener('change', () => {
      state.audit = {events: [], more: '', scope: $('audit-scope').value, names: state.audit.names};
      renderAudit();
      perform(() => loadAudit(false), {label: '操作记录'});
    });
  }
  $('refresh-catalog').addEventListener('click', () => {
    if (state.product)
      loadProduct(state.product, true)
        .then(() => notify('数据目录已刷新。', 'success'))
        .catch(error => fail(error));
  });
  if ($('report-from-result')) {
    $('report-from-result').addEventListener('click', () =>
      perform(async () => {
        if (await reports.editor.compose(state.query, matchingLayout() ? state.layout : defaultLayout()))
          openPage('reports/new');
      })
    );
    $('report-table-use').addEventListener('click', () => {
      if (state.layoutInvalid)
        $('layout-status').textContent = $('report-table-note').textContent = state.layoutInvalid;
      else endReportTable(true);
    });
    $('report-table-drop').addEventListener('click', () => endReportTable(false));
  }
  $('preview').addEventListener('click', () => perform(preview));
  $('snapshot').addEventListener('click', () => perform(createSnapshot));
  // S23-B: an export carries the saved layout of the current dataset (its latest saved version). When the designer holds unsaved edits,
  // or a design that was never saved, the page says so first and offers 保存后导出 (the edits become the next version and the file
  // carries it) or an export as it would be anyway (按已保存的版本导出 / 不带表格样式导出); 取消 exports nothing.
  let pendingExport = null;
  function exportWithLayout(format) {
    if (!state.snapshot || state.busy || !state.lastResult) return;
    const saved = state.savedLayout && savedBindingMatches(state.savedLayout) ? state.savedLayout : null;
    if (saved && !layoutDirty()) return perform(m => createExport(m, format, saved.id));
    if (!saved && !(state.layout && matchingLayout() && !sameLayout(state.layout, defaultLayout())))
      return perform(m => createExport(m, format));
    pendingExport = {format, saved};
    $('ly-export-note').textContent = saved
      ? '表格样式有未保存的修改。导出文件使用已保存的版本 ' + saved.version + '；要让这次修改进入文件，先保存。'
      : '表格样式尚未保存：导出文件不带表格样式（列、格式与小计都不会打印）。要让它进入文件，先保存。';
    $('ly-export-saved').textContent = saved ? '按已保存的版本导出' : '不带表格样式导出';
    lyDialogs.export.open($(format === 'pdf' ? 'export-pdf' : 'export'));
    $('ly-export-save').focus();
  }
  $('export').addEventListener('click', () => exportWithLayout('xlsx'));
  $('export-pdf').addEventListener('click', () => exportWithLayout('pdf'));
  $('ly-export-saved').addEventListener('click', () => {
    const p = pendingExport;
    pendingExport = null;
    lyDialogs.export.close();
    if (p) perform(m => createExport(m, p.format, p.saved ? p.saved.id : undefined));
  });
  $('ly-export-save').addEventListener('click', () => {
    const p = pendingExport;
    pendingExport = null;
    lyDialogs.export.close();
    if (!p) return;
    if (state.layoutInvalid) {
      $('layout-status').textContent = state.layoutInvalid;
      return;
    }
    perform(
      async m => {
        const entry = await saveLayout(m, false);
        await createExport(m, p.format, entry.id);
      },
      {label: '保存并导出', uncertain: '保存或导出的结果尚未确认：请打开“历史”核对版本，再从任务列表查看导出。'}
    );
  });
  $('refresh-result').addEventListener('click', () =>
    perform(m => (state.snapshot ? loadSnapshot(state.snapshot, state.query, m, true) : preview(m)))
  );
  $('first-page').addEventListener('click', () => perform(m => loadSnapshot(state.snapshot, state.query, m, true)));
  $('next-page').addEventListener('click', () => perform(m => loadSnapshot(state.snapshot, state.query, m, false)));
  $('last-page').addEventListener('click', () =>
    perform(m => loadSnapshot(state.snapshot, state.query, m, false, state.pages))
  );
  $('page-number').addEventListener('change', () => {
    const page = Number($('page-number').value);
    if (state.busy || state.catalogLoading || !state.snapshot || page === state.page) return;
    if (!Number.isSafeInteger(page) || page < 1 || page > state.pages) {
      notify('页码须在 1 到 ' + state.pages + ' 之间。', 'error');
      $('page-number').value = String(state.page);
      return;
    }
    perform(m => loadSnapshot(state.snapshot, state.query, m, false, page));
  });
  $('page-size').addEventListener('change', () => {
    if (state.busy || state.catalogLoading) {
      $('page-size').value = state.pageLimit;
      return;
    }
    if (state.snapshot) {
      state.view++;
      perform(m => loadSnapshot(state.snapshot, state.query, m, true));
    }
  });
  $('restore-job').addEventListener('click', () => {
    const id = $('restore-id').value.trim();
    perform(
      async m => {
        if (!isID(id)) throw new Failure(400, 'INVALID_REQUEST');
        await refreshJob(id);
        if (current(m)) notify('已打开这次任务。', 'success');
      },
      taskContext(id, '任务恢复')
    );
  });
  // S07-E: a filter is applied at once to what is known and the server's first page under it is read; 加载更多 reads the next page.
  for (const id of ['tasks-kind', 'tasks-state'])
    if ($(id))
      $(id).addEventListener('change', () => {
        state.jobsFilter = {kind: $('tasks-kind').value, state: $('tasks-state').value};
        state.jobsMore = '';
        renderJobs();
        if (!state.session) return;
        const m = mark();
        loadJobs().catch(error => {
          if (!(error instanceof Stale)) fail(error, m, {label: '任务列表'});
        });
      });
  if ($('tasks-more-button'))
    $('tasks-more-button').addEventListener('click', () =>
      perform(
        async m => {
          const n = await loadMoreJobs();
          if (current(m)) notify(n ? '已加载更早的 ' + n + ' 项任务。' : '没有更早的任务了。', 'success');
        },
        {label: '任务列表'}
      )
    );
  $('refresh-tasks').addEventListener('click', () =>
    perform(
      async m => {
        await loadJobs();
        if (!current(m)) throw new Stale();
        let complete = true;
        for (const id of Array.from(state.jobs.keys())) {
          if (!current(m)) throw new Stale();
          if (!(await refreshTask(id, m))) complete = false;
        }
        if (complete && current(m)) notify('已知任务状态已刷新。', 'success');
      },
      {label: '任务刷新'}
    )
  );
  if (!embedded)
    $('connection-overlay').addEventListener('keydown', event => {
      if (event.key !== 'Tab') return;
      const first = $('sso').hidden ? $('access-token') : $('sso-button'),
        last = $('connect-button').hidden ? $('sso-button') : $('connect-button');
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    });
  if (!embedded) window.addEventListener('hashchange', () => openPage(location.hash.slice(1)));
  if (embedded) startEmbed();
  else {
    // First of all: the return from the provider (S15-A) is taken, and its entry removed, before anything else runs.
    const back = takeSignInReturn();
    openPage(location.hash.slice(1));
    disconnect();
    setupSignIn(back).catch(() => signInError(signInMessages.unavailable));
  }
})();
