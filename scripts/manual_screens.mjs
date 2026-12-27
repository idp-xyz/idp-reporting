// Takes the user manual's figures (docs/manual/img/01-signin.png … 56-label-print.png; the captions of docs/manual/index.html say what each
// must show) from the running console by real mouse and keyboard input over the Chrome DevTools Protocol, so that the manual follows the
// console (ADR 0014, S09-A/B: the type scale, the 56 px header, the studios' chrome) without anyone taking screenshots by hand.
// The run is one session of an identity with nothing saved yet (a fresh memory-store demo, as the CI scripts assume): the sign-in card,
// the workbench (the data drawer and the dataset's fields, a refused company, the second product connection, a preview, a snapshot, the
// layout designer's versions), the dashboard studio (three widgets, the structure panel, 保存并发布, the versions), the tasks panel and a
// restore by ID, the template centre (a sample's preview, the wizard, the classification, the card view, a copy with a field mapping), the
// document studio (the ribbon tabs, the data panel, the edge-sample check, the versions, the publish confirmation, the PDF preview), the
// official issue of a published template, the system page, the dark scheme and the phone width. What clicking would only make slow is seeded
// through the public API with the same token (the identity's own templates and the second dataset's jobs, as scripts/seed_demo_data.mjs
// makes them); every figure is the real state of the page.
// Every figure is 1440 × 900 at device scale 1, the phone figures 390 × 844: the sizes the manual's figures have had since they were first taken;
// a figure of another size is an error. Not part of `npm test`; scripts/manual_screens.sh builds and starts the demo and a Chrome, runs this and
// stops both. By hand it needs a running reporting-demo (memory store, the private directories, the PDF flags for the PDF figures) and a Chrome
// started with --headless=new --remote-debugging-port=<cdp> --user-data-dir=<empty temp dir> --no-proxy-server
// It exits 1 when a figure could not be taken or the run aborts, and 2 on bad arguments.
// Safety: --base must be loopback because the bearer token is typed into the page. The script writes only the figures into --out (and, when it
// aborts, one screenshot of the failure state into the OS temp directory, whose path it prints); it removes nothing.
// S28-E: the published reports, one of them run, its editor and its schedule (39–42). --colleague-token-file is the person who approves them
// (REPORTING_DEMO_COLLEAGUE_TOKEN).
// L3: --labels says that the demo has a real PHI: the label canvas, a code that does not fit, and a published label (53–55). What the figures
// show is PHI's drawing, so the stand-in of the tests is not used here; without the flag these three are left as they are.
// Usage: node scripts/manual_screens.mjs --token-file FILE --colleague-token-file FILE --base http://127.0.0.1:PORT --cdp PORT [--out docs/manual/img] [--labels]
import {readFileSync, writeFileSync, mkdirSync} from 'node:fs';
import {tmpdir} from 'node:os';
import {parseArgs} from 'node:util';
import {join} from 'node:path';
import {demoReports, publishDemoReports, publishStatementTemplate, summaryReport} from './demo_reports.mjs';

const usage = why => {
  console.error(
    why +
      '\nusage: --token-file FILE --colleague-token-file FILE --base http://127.0.0.1:PORT --cdp PORT [--out docs/manual/img] [--labels]'
  );
  process.exit(2);
};
let args;
try {
  ({values: args} = parseArgs({
    options: {
      'token-file': {type: 'string'},
      'colleague-token-file': {type: 'string'},
      base: {type: 'string'},
      cdp: {type: 'string'},
      out: {type: 'string'},
      labels: {type: 'boolean'},
    },
    strict: true,
  }));
} catch (e) {
  usage(e.message);
}
if (!args['token-file'] || !args['colleague-token-file']) usage('--token-file and --colleague-token-file are required');
const base = args.base || 'http://127.0.0.1:7880',
  cdp = args.cdp || '9370',
  outDir = args.out || 'docs/manual/img';
let baseUrl;
try {
  baseUrl = new URL(base);
} catch {
  usage('--base is not a valid URL');
}
if (baseUrl.protocol !== 'http:' || !['127.0.0.1', 'localhost', '[::1]'].includes(baseUrl.hostname))
  usage('--base must be an http loopback address');
if (!/^\d+$/.test(cdp)) usage('--cdp must be a port number');
const token = readFileSync(args['token-file'], 'utf8').trim();
const sleep = ms => new Promise(r => setTimeout(r, ms));
mkdirSync(outDir, {recursive: true});

// The figures and their sizes (docs/manual/index.html; the phone figures are 36 to 38).
const DESKTOP = [1440, 900],
  PHONE = [390, 844];
const FIGURES = {
  '01-signin': DESKTOP,
  '02-home': DESKTOP,
  '03-data-fields': DESKTOP,
  '04-dashboard-start': DESKTOP,
  '05-data-drawer': DESKTOP,
  '06-workbench-empty': DESKTOP,
  '07-workbench-preview': DESKTOP,
  '08-workbench-snapshot': DESKTOP,
  '09-layout-designer': DESKTOP,
  '10-refused-company': DESKTOP,
  '11-shipment-preview': DESKTOP,
  '12-dashboard-widgets': DESKTOP,
  '13-dashboard-structure': DESKTOP,
  '14-dashboard-save-publish': DESKTOP,
  '15-dashboard-versions': DESKTOP,
  '16-tasks-panel': DESKTOP,
  '17-tasks-restored': DESKTOP,
  '18-library': DESKTOP,
  '19-sample-preview': DESKTOP,
  '20-sample-mapping': DESKTOP,
  '21-wizard': DESKTOP,
  '22-classify': DESKTOP,
  '23-library-grid': DESKTOP,
  '24-studio': DESKTOP,
  '25-studio-insert': DESKTOP,
  '26-studio-data-panel': DESKTOP,
  '27-studio-check': DESKTOP,
  '28-studio-versions': DESKTOP,
  '29-studio-publish': DESKTOP,
  '30-studio-preview': DESKTOP,
  '31-issue-page': DESKTOP,
  '32-issued': DESKTOP,
  '33-system': DESKTOP,
  '34-dark-workbench': DESKTOP,
  '35-dark-dashboard': DESKTOP,
  '36-phone-workbench': PHONE,
  '37-phone-library': PHONE,
  '38-phone-studio': PHONE,
  '39-reports': DESKTOP,
  '40-report-run': DESKTOP,
  '41-report-editor': DESKTOP,
  '42-report-schedule': DESKTOP,
  '43-dataset': DESKTOP,
  '44-dataset-preview': DESKTOP,
  '45-table': DESKTOP,
  '46-table-confirm': DESKTOP,
  '47-issue-batch': DESKTOP,
  '48-issue-void': DESKTOP,
  '49-report-print': DESKTOP,
  '50-report-summary': DESKTOP,
  '51-report-cross-tab': DESKTOP,
  '52-dashboard-groups': DESKTOP,
  '53-label-canvas': DESKTOP,
  '54-label-no-room': DESKTOP,
  '55-label-published': DESKTOP,
  '56-label-print': DESKTOP,
  '57-dashboards-team': DESKTOP,
  '58-fill-designer': DESKTOP,
  '59-fill': DESKTOP,
  '60-fill-many': DESKTOP,
};
const notes = []; // what a figure shows instead of the intended state, reported at the end
const note = text => {
  notes.push(text);
  console.log('NOTE', text);
};

// ---- the DevTools connection ------------------------------------------------------------------------------------------------------
function connect(url) {
  const ws = new WebSocket(url),
    pending = new Map();
  let nextId = 1;
  ws.onmessage = ev => {
    const m = JSON.parse(ev.data);
    if (m.id && pending.has(m.id)) {
      const {res, rej} = pending.get(m.id);
      pending.delete(m.id);
      m.error ? rej(new Error(m.error.message)) : res(m.result);
    }
  };
  ws.onclose = () => {
    for (const {rej} of pending.values()) rej(new Error('CDP connection closed'));
    pending.clear();
  };
  const ready = new Promise((res, rej) => {
    ws.onopen = res;
    ws.onerror = () => rej(new Error('websocket failed: ' + url));
  });
  const send = (method, params = {}, timeout = 40000) =>
    new Promise((res, rej) => {
      const id = nextId++,
        timer = setTimeout(() => {
          pending.delete(id);
          rej(new Error('CDP timeout: ' + method));
        }, timeout);
      pending.set(id, {
        res: v => {
          clearTimeout(timer);
          res(v);
        },
        rej: e => {
          clearTimeout(timer);
          rej(e);
        },
      });
      ws.send(JSON.stringify({id, method, params}));
    });
  return {ready, send, close: () => ws.close()};
}
let page;
const send = (...a) => page.send(...a);
const evalJs = async expr => {
  const r = await send('Runtime.evaluate', {expression: expr, awaitPromise: true, returnByValue: true});
  if (r.exceptionDetails)
    throw new Error('eval failed: ' + (r.exceptionDetails.exception?.description || r.exceptionDetails.text));
  return r.result.value;
};
const waitFor = async (expr, label, limit = 20000) => {
  const end = Date.now() + limit;
  while (Date.now() < end) {
    if (await evalJs(`Boolean(${expr})`).catch(() => false)) return;
    await sleep(80);
  }
  throw new Error('timeout waiting for: ' + label);
};
const pngSize = buf => [buf.readUInt32BE(16), buf.readUInt32BE(20)];
const taken = new Set();
// A figure: the page as it is, at the size the manual has for it; the file name is fixed by the manual.
const shot = async name => {
  if (!FIGURES[name]) throw new Error('not a figure of the manual: ' + name);
  await sleep(450); // transitions and toasts settle
  const png = Buffer.from((await send('Page.captureScreenshot', {format: 'png'})).data, 'base64');
  const [w, h] = pngSize(png),
    [ew, eh] = FIGURES[name];
  if (w !== ew || h !== eh) throw new Error(`${name}: ${w}×${h}, the manual's figure is ${ew}×${eh}`);
  writeFileSync(join(outDir, name + '.png'), png);
  taken.add(name);
  console.log('figure', name, `${w}×${h}`, png.length + ' B');
};
const viewport = async (w, h, scheme = 'light', mobile = false) => {
  await send('Emulation.setDeviceMetricsOverride', {width: w, height: h, deviceScaleFactor: 1, mobile});
  await send('Emulation.setEmulatedMedia', {features: [{name: 'prefers-color-scheme', value: scheme}]});
  await sleep(500);
};

// ---- real input (as scripts/browser_console_s06c.mjs) --------------------------------------------------------------------------------
const mouse = (type, x, y) =>
  send('Input.dispatchMouseEvent', {
    type,
    x,
    y,
    button: type === 'mouseMoved' ? 'none' : 'left',
    buttons: type === 'mouseReleased' || type === 'mouseMoved' ? 0 : 1,
    clickCount: type === 'mouseMoved' ? 0 : 1,
  });
const KEYS = {Escape: [27, 'Escape'], Enter: [13, 'Enter'], Tab: [9, 'Tab']};
const key = async name => {
  const [vk, code] = KEYS[name];
  for (const type of ['rawKeyDown', 'keyUp'])
    await send('Input.dispatchKeyEvent', {type, key: name, code, windowsVirtualKeyCode: vk, nativeVirtualKeyCode: vk});
};
const centreOf = expr =>
  evalJs(
    `(()=>{const e=${expr};if(!e)return null;e.scrollIntoView({block:'center',inline:'nearest'});const b=e.getBoundingClientRect();return [b.left+b.width/2,b.top+b.height/2];})()`
  );
const clickExpr = async (expr, label) => {
  const at = await centreOf(expr);
  if (!at) throw new Error('nothing to click: ' + (label || expr));
  await mouse('mouseMoved', at[0], at[1]);
  await mouse('mousePressed', at[0], at[1]);
  await mouse('mouseReleased', at[0], at[1]);
  await sleep(100);
};
const q = sel => `document.querySelector(${JSON.stringify(sel)})`;
const click = sel => clickExpr(q(sel), sel);
// A button of a scope by the start of its text or label.
const btnIn = (scope, text) =>
  `[...document.querySelectorAll(${JSON.stringify(scope + ' button')})].find(b=>(b.getAttribute('aria-label')||b.textContent).trim().startsWith(${JSON.stringify(text)}))`;
const clickBtn = (scope, text) => clickExpr(btnIn(scope, text), scope + ' ' + text);
const typeInto = async (sel, text) => {
  await click(sel);
  await evalJs(`${q(sel)}.select()`);
  await send('Input.insertText', {text});
  await sleep(120);
};
const setSelect = (sel, value) =>
  evalJs(
    `(()=>{const e=${q(sel)};e.value=${JSON.stringify(value)};e.dispatchEvent(new Event('change',{bubbles:true}));return e.value;})()`
  );
// 公司: one listed company is chosen already; otherwise the demo's is ticked by its name.
const chooseCompany = async () => {
  await waitFor(`document.querySelectorAll('#query-companies-picker input[type=checkbox]').length>0`, 'the companies');
  if (await evalJs(`!document.querySelector('#query-companies-picker input[type=checkbox]:checked')`))
    await clickExpr(
      `[...document.querySelectorAll('#query-companies-picker .company-option label')].find(l=>l.textContent.includes('company_demo'))`,
      '演示公司'
    );
};
const idle = () => waitFor(`!document.getElementById('preview').disabled`, 'the console is idle', 60000);
const noticeHas = (text, limit = 30000) =>
  waitFor(`document.getElementById('notice').textContent.includes(${JSON.stringify(text)})`, 'notice ' + text, limit);
const closeOverlays = () =>
  evalJs(
    `document.querySelectorAll('.sh-overlay').forEach(o=>{if(!o.hidden)o.querySelector('[data-act=close]').click();})`
  );
// S07-A: the application rail is on every shell; the tasks panel opens over the current page.
const nav = async target => {
  await closeOverlays();
  if (target === 'tasks') {
    await click('.app-rail [data-panel="tasks"]');
    await waitFor(`!document.getElementById('sh-d-tasks').hidden`, 'the tasks panel');
  } else {
    // On a phone the rail is a drawer behind the menu button (ADR 0037).
    if (await evalJs(`!!document.getElementById('nav-toggle').offsetParent`)) {
      await click('#nav-toggle');
      await sleep(300);
    }
    await click(`.app-rail [data-page="${target}"]`);
    await waitFor(`!document.getElementById('page-${target}').hidden`, 'page ' + target);
  }
  await sleep(300);
};
const top = () => evalJs(`window.scrollTo(0,0)`);
const api = (method, path, body, idempotent) =>
  evalJs(
    `(async()=>{const r=await fetch('/api/reporting/v1'+${JSON.stringify(path)},{method:${JSON.stringify(method)},headers:{Authorization:'Bearer '+${JSON.stringify(token)},'Content-Type':'application/json'${idempotent ? `,'Idempotency-Key':crypto.randomUUID()` : ''}},body:${body === undefined ? 'undefined' : JSON.stringify(JSON.stringify(body))}});const t=await r.text();let j=null;try{j=t?JSON.parse(t):null;}catch{j={raw:t.slice(0,200)};}return {status:r.status,body:j};})()`
  );
const must = (r, what) => {
  if (r.status < 200 || r.status >= 300)
    throw new Error(`${what}: ${r.status} ${JSON.stringify(r.body).slice(0, 200)}`);
  return r.body;
};
const pollJob = async (id, limit = 60000) => {
  const end = Date.now() + limit;
  while (Date.now() < end) {
    const j = must(await api('GET', '/jobs/' + id), 'job ' + id);
    if (['succeeded', 'failed', 'cancelled'].includes(j.state)) return j;
    await sleep(300);
  }
  throw new Error('job did not finish: ' + id);
};
const dateIn = zone => {
  const p = new Intl.DateTimeFormat('en', {
    timeZone: zone,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
  }).formatToParts(new Date());
  const g = t => p.find(x => x.type === t).value;
  return `${g('year')}-${g('month')}-${g('day')}`;
};

// ---- what the API seeds: the second dataset's jobs and the identity's own templates (scripts/seed_demo_data.mjs makes the same) ------
const PREFIX = '演示';
const ISSUED_TEMPLATE = `${PREFIX} · 出库装箱单`; // a published 1.x template: the manual's case C15 issues it
async function seed() {
  const session = must(await api('GET', '/session'), 'session'),
    caps = must(await api('GET', '/capabilities'), 'capabilities');
  const catalogs = {};
  for (const i of session.integrations)
    catalogs[i] = must(await api('GET', '/catalog?integration_id=' + encodeURIComponent(i)), 'catalog ' + i);
  const finance = session.integrations.find(i => catalogs[i].some(d => d.dataset.id === 'receivables.aging'));
  if (!finance) throw new Error('the demo has no receivables.aging dataset');
  const fin = catalogs[finance].find(d => d.dataset.id === 'receivables.aging');
  const binding = {integration_id: finance, dataset: {id: fin.dataset.id, version: fin.dataset.version}};
  // Every dataset's snapshot and exports: tasks the session did not make, as a real task list has them (scripts/seed_demo_data.mjs "jobs").
  for (const integration of session.integrations)
    for (const d of catalogs[integration].filter(d => !d.max_rows)) {
      const spec = {
        schema_version: '1.0',
        integration_id: integration,
        dataset: {id: d.dataset.id, version: d.dataset.version},
        company_ids: ['company_demo'],
        metrics: d.metrics,
        dimensions: d.dimensions,
        filters: [],
        sort: [],
        as_of: dateIn(d.timezone),
        timezone: d.timezone,
        page: {limit: 50},
        ...(d.currency_policy ? {currency_policy: d.currency_policy} : {}),
      };
      const job = await pollJob(must(await api('POST', '/snapshot-jobs', spec, true), 'snapshot job').job_id);
      if (job.state !== 'succeeded') {
        note(`the seeded snapshot of ${d.dataset.id} ended ${job.state}`);
        continue;
      }
      await pollJob(must(await api('POST', '/exports', {snapshot_id: job.snapshot_id}, true), 'export').job_id);
      if (caps.formats.includes('pdf'))
        await pollJob(
          must(await api('POST', '/exports', {snapshot_id: job.snapshot_id, format: 'pdf'}, true), 'pdf export').job_id
        );
    }
  // The identity's own 1.x templates with catalogue metadata: four domains, collections, favourites, an archived one, published ones.
  const element = (text, id = 'n1', y = 25, size = 18) => ({
    id,
    source: 'literal',
    field: '',
    text,
    x: 10,
    y,
    width: 190,
    height: 12,
    font_size: size,
    align: 'left',
  });
  const templates = [
    ['客户往来对账单', '通用业务', '财务', {favourite: true, collections: ['客户A']}, true],
    ['销售订单', '通用业务', '销售', {}, false],
    ['出库装箱单', '仓储 WMS', '出库', {collections: ['上海仓']}, true],
    ['波次拣货单', '仓储 WMS', '出库', {}, false],
    ['海运订舱委托 · Ocean Booking', '运输 / 货代', '海运', {}, true],
    ['商业发票 · Commercial Invoice', '国际贸易', '贸易单证', {collections: ['客户A']}, true],
    ['航空运单 · Air Waybill (MAWB)', '运输 / 货代', '航空运输', {favourite: true}, true],
    ['旧版入库单（已归档）', '仓储 WMS', '入库', {archived: true}, false],
  ];
  for (const [name, domain, flow, extra, publish] of templates) {
    const full = `${PREFIX} · ${name}`;
    const config = {schema_version: '1.0', kind: 'document', name: full, binding, elements: [element(name)]};
    const t = must(await api('POST', '/document-templates', {id: '', expected_version: 0, config}), 'template ' + full);
    must(
      await api('PUT', `/document-templates/${t.id}/catalog`, {
        domain,
        flow,
        favourite: !!extra.favourite,
        archived: !!extra.archived,
        collections: extra.collections || [],
        expected_revision: 0,
      }),
      'catalogue ' + full
    );
    if (publish)
      must(
        await api('POST', `/document-templates/${t.id}/release`, {action: 'publish', version: 1, expected_revision: 0}),
        'publish ' + full
      );
    if (name === '客户往来对账单' || name === '销售订单')
      must(
        await api('POST', '/document-templates', {
          id: t.id,
          expected_version: 1,
          config: {...config, elements: [element(name), element('第 2 版新增的一行', 'n2', 45, 12)]},
        }),
        'version 2 of ' + full
      );
  }
  return {pdf: caps.formats.includes('pdf')};
}

const DIALOG = '#page-library .overlay.open';
const studioDialog = id => `document.querySelector('#${id}.open')`;
async function main() {
  const list = await (await fetch(`http://127.0.0.1:${cdp}/json/list`)).json();
  const target = list.find(t => t.type === 'page');
  if (!target) throw new Error('no page target on the debugging port');
  page = connect(target.webSocketDebuggerUrl);
  await page.ready;
  await send('Page.enable');
  // A preview opens in a tab of its own (ADR 0037); refused one, the console gives the file, and the file is the evidence here.
  await send('Page.addScriptToEvaluateOnNewDocument', {source: 'window.open = () => null;'});
  await send('Runtime.enable');
  await send('Page.bringToFront');
  await send('Emulation.setFocusEmulationEnabled', {enabled: true});
  await send('Browser.setDownloadBehavior', {behavior: 'deny'}).catch(() => {});
  await viewport(...DESKTOP);

  // ---- 01 the sign-in card; the seeding happens before the sign-in, so the rail's task count and the centre's listing are the server's ----
  await send('Page.navigate', {url: base + '/console/'});
  await waitFor(`document.readyState==='complete'&&!!document.getElementById('access-token')`, 'the console');
  await sleep(500);
  await shot('01-signin');
  const caps = await seed();
  await publishDemoReports(base, token, readFileSync(args['colleague-token-file'], 'utf8').trim());
  if (!caps.pdf)
    note('the demo has no PDF renderer: the PDF preview, the check and the issue show the console without one');

  // ---- 02 the workbench after the sign-in; 03 the data drawer with the fields; 04/05 the dashboard's start card and its drawer; 06 ------
  await typeInto('#access-token', token);
  await clickBtn('.connection-card', '登录');
  await waitFor(
    `document.getElementById('connection-overlay').hidden&&document.getElementById('query-dataset').options.length>0`,
    'signed in',
    30000
  );
  await idle();
  await sleep(400);
  // ---- 39–42 the first page: the published reports, one of them run, its schedule and its editor -------------------------------------------
  const [receivables] = demoReports;
  const report = `[...document.querySelectorAll('#reports-shelves .report-link')].find(a=>a.querySelector('b').textContent===${JSON.stringify(receivables.name)})`;
  await waitFor(report, 'the published reports', 30000);
  await shot('39-reports');
  await clickExpr(report, receivables.name);
  await waitFor(
    `!!document.getElementById('report-run')&&!!document.querySelector('[data-parameter="company"] input:checked')`,
    'the report'
  );
  await sleep(300);
  await click('#report-run');
  await waitFor(
    `!!document.getElementById('report-table')&&!document.getElementById('report-run').disabled`,
    'the run of the report',
    40000
  );
  await top();
  await shot('40-report-run');
  await click('#report-schedule');
  await waitFor(`!document.getElementById('sc-d-new').hidden`, 'the schedule dialog');
  await shot('42-report-schedule');
  await key('Escape');
  await sleep(200);
  await click('#report-edit');
  await waitFor(`!!document.getElementById('report-editor-title')`, 'the editor');
  await sleep(300);
  await top();
  await shot('41-report-editor');
  await click('#report-leave');
  await nav('workspace');
  await top();
  await shot('02-home');
  await click('#page-workspace .query-facts > summary');
  await waitFor(`!document.getElementById('sh-fields-list').hidden`, 'the fields of the dataset');
  await shot('03-data-fields');
  await click('#page-workspace .query-facts > summary');
  await shot('06-workbench-empty');
  await nav('boards');
  await waitFor(`/还没有看板/.test(document.getElementById('boards-empty').textContent)`, 'the list of dashboards');
  await shot('04-dashboard-start');
  await nav('workspace');

  // ---- 11 the second product connection; 07 the preview; 08 the snapshot ----------------------------------------------------------------------
  const finance = await evalJs(`document.getElementById('query-product').value`);
  const shipping = (await evalJs(`[...document.getElementById('query-product').options].map(o=>o.value)`)).find(
    p => p !== finance
  );
  if (shipping) {
    await setSelect('#query-product', shipping);
    await waitFor(
      `document.getElementById('query-dataset').options.length>0&&!document.getElementById('preview').disabled`,
      'the second product connection'
    );
    const shipments = await evalJs(
      `[...document.getElementById('query-dataset').options].map(o=>o.value).find(v=>v.startsWith('shipments.'))`
    );
    if (shipments) await setSelect('#query-dataset', shipments);
    await chooseCompany();
    await click('#preview');
    await waitFor(`!document.getElementById('result-table-wrap').hidden`, 'the shipments preview', 30000);
    await idle();
    await top();
    await shot('11-shipment-preview');
    await setSelect('#query-product', finance);
    await waitFor(
      `document.getElementById('query-dataset').options.length>0&&!document.getElementById('preview').disabled`,
      'the first product connection again'
    );
    await setSelect('#query-dataset', 'receivables.aging@1.0.0');
  } else note('the demo has one product connection: 11-shipment-preview shows the first one');
  await chooseCompany();
  await click('#preview');
  await waitFor(
    `!document.getElementById('result-table-wrap').hidden&&document.getElementById('result-kind').textContent==='快速预览'`,
    'the preview',
    30000
  );
  await idle();
  await top();
  if (!shipping) await shot('11-shipment-preview');
  await shot('07-workbench-preview');
  await click('#snapshot');
  await waitFor(`document.getElementById('result-kind').textContent==='已取数'`, 'the snapshot', 60000);
  await idle();
  // The caption names the pager (每页 2 / 25 / 50 行), which the larger type of S09-A puts just below the fold at 900 px: the page is shown
  // from the pager up; the title with its 冻结快照 badge and the export buttons stay in view.
  await evalJs(`document.getElementById('result-pager').scrollIntoView({block:'end'});window.scrollBy(0,24)`);
  await sleep(250);
  await shot('08-workbench-snapshot');
  await top();

  // ---- 09 the layout designer: 发布 with nothing saved offers 保存并发布 (S07-G); the versions dialog then lists v1 as published ---------------
  await click('#report-designer > summary');
  await sleep(250);
  await clickBtn('#report-designer .designer-bar', '发布');
  await waitFor(`!document.getElementById('ly-d-publish').hidden`, 'the layout publish confirmation');
  await clickBtn('#ly-d-publish', '保存并发布');
  await waitFor(`document.getElementById('layout-state').textContent==='已发布 v1'`, 'the layout published', 30000);
  await idle();
  await clickBtn('#report-designer .designer-bar', '历史');
  await waitFor(`document.getElementById('ly-version-list').children.length>=1`, 'the layout versions');
  await idle();
  await shot('09-layout-designer');
  await key('Escape');
  await sleep(200);
  await click('#report-designer > summary');
  await top();

  // ---- 12–15 the dashboard studio: three widgets, the structure panel, 保存并发布, the versions --------------------------------------------
  await nav('boards');
  await clickBtn('#page-boards', '新建看板');
  await waitFor(`!!document.querySelector('#boards-dataset option[value]')`, 'the datasets', 30000);
  await typeInto('#boards-name', '每周应收');
  await shot('05-data-drawer');
  await click('#boards-create');
  await waitFor(
    `!document.getElementById('page-dashboard').hidden&&!document.getElementById('bd-desk').hidden`,
    'the desk',
    40000
  );
  await idle();
  await clickBtn('#bd-sidebar', '添加指标卡');
  await clickBtn('#bd-sidebar', '添加明细表');
  await clickBtn('#bd-sidebar', '添加柱状图');
  await waitFor(`document.getElementById('board-widgets').children.length===3`, 'three widgets');
  // The clicks scrolled the component panel down to the last button: back to its top, as a person sees it first.
  await evalJs(
    `(()=>{let e=document.getElementById('board-add-metric');while(e&&e.scrollHeight<=e.clientHeight)e=e.parentElement;if(e)e.scrollTop=0;})()`
  );
  await shot('12-dashboard-widgets');
  await click('#bd-rail-structure');
  await sleep(250);
  await shot('13-dashboard-structure');
  await click('#bd-rail-components');
  await clickBtn('#bd-studio .topbar', '保存');
  await waitFor(`document.getElementById('bd-state').textContent==='已保存 v1'`, 'the dashboard saved', 30000);
  await idle();
  await clickBtn('#bd-sidebar', '添加指标卡');
  await waitFor(`document.getElementById('bd-state').textContent.includes('有未保存修改')`, 'an unsaved change');
  await clickBtn('#bd-studio .topbar', '发布');
  await waitFor(
    `!document.getElementById('bd-d-publish').hidden&&document.getElementById('bd-publish-confirm').textContent==='保存并发布'`,
    'the confirmation offering 保存并发布',
    30000
  );
  await shot('14-dashboard-save-publish');
  await clickBtn('#bd-d-publish', '保存并发布');
  await waitFor(`document.getElementById('bd-state').textContent==='已发布 v2'`, 'the dashboard published', 30000);
  await idle();
  await clickBtn('#bd-studio .topbar', '历史');
  await waitFor(`document.getElementById('bd-version-list').children.length>=2`, 'the dashboard versions');
  await idle();
  await shot('15-dashboard-versions');
  await key('Escape');
  await sleep(200);

  // ---- 57 the team's dashboards beside one's own (ADR 0039): one that is published with a later version that waits, one that waits; given over the
  // API and taken away again, so that the later figures are what they were ----------------------------------------------------------------------
  {
    const as = async (secret, method, path, body) => {
      const r = await fetch(base + '/api/reporting/v1' + path, {
        method,
        headers: {Authorization: 'Bearer ' + secret, 'Content-Type': 'application/json'},
        body: body && JSON.stringify(body),
      });
      const answer = await r.json();
      if (!r.ok) throw new Error(method + ' ' + path + ' ' + r.status + ' ' + JSON.stringify(answer));
      return answer;
    };
    const approver = readFileSync(args['colleague-token-file'], 'utf8').trim();
    const own = (await as(token, 'GET', '/dashboards'))[0];
    const {config} = await as(token, 'GET', '/dashboards/' + own.id + '?version=' + own.version);
    const save = (id, expected_version, name) =>
      as(token, 'POST', '/team/dashboards', {id, expected_version, config: {...config, name}});
    const read = await save('', 0, '团队应收'),
      release = '/team/dashboards/' + read.id + '/release';
    await as(approver, 'POST', release, {action: 'publish', version: 1, expected_revision: 0});
    await save(read.id, 1, '团队应收');
    const waits = await save('', 0, '月末账龄');
    await nav('boards');
    await waitFor(`document.querySelectorAll('#boards-team .board-card').length===2`, 'the dashboards of the team');
    await shot('57-dashboards-team');
    await as(approver, 'POST', release, {action: 'withdraw', version: 0, expected_revision: 1});
    for (const d of [read, waits]) await as(token, 'DELETE', '/team/dashboards/' + d.id);
    await nav('dashboard');
  }

  // ---- 16/17 the tasks panel over the dashboard, and a restore by ID ---------------------------------------------------------------------
  await nav('tasks');
  await waitFor(`document.querySelectorAll('#tasks-body tr').length>=1`, 'the task list');
  await idle();
  await shot('16-tasks-panel');
  const jobId = await evalJs(
    `(()=>{const rows=[...document.querySelectorAll('#tasks-body tr')];const r=rows[rows.length-1]||rows[0];return r?r.querySelector('.task-id').title:'';})()`
  );
  await click('#sh-d-tasks .restore-more > summary');
  await typeInto('#restore-id', jobId);
  await clickBtn('#sh-d-tasks', '打开任务');
  await noticeHas('已打开这次任务');
  await idle();
  await shot('17-tasks-restored');
  await key('Escape');
  await sleep(250);

  // ---- 18–23 the template centre: the listing, a sample's preview, the wizard, the classification, the card view; 20 a copy with its mapping --
  await nav('library');
  await waitFor(
    `document.querySelectorAll('#page-library .sample-card').length>=37&&document.querySelectorAll('#page-library ul[aria-label="我的模板"] .catalog-card').length>=7`,
    'the centre is listed',
    30000
  );
  await shot('18-library');
  await clickBtn('#page-library .sample-card[aria-label="示例 出库装箱单"]', '预览示例');
  await waitFor(q(DIALOG + ' tbody tr'), 'the sample preview');
  await shot('19-sample-preview');
  await key('Escape');
  await waitFor(`!${q(DIALOG)}`, 'the preview closed');
  await click('#lib-new');
  await waitFor(q(DIALOG), 'the wizard');
  await shot('21-wizard');
  await key('Escape');
  await waitFor(`!${q(DIALOG)}`, 'the wizard closed');
  await clickBtn('#page-library', `分类 ${PREFIX} · 销售订单`);
  await waitFor(q(DIALOG), 'the classification');
  await shot('22-classify');
  await key('Escape');
  await waitFor(`!${q(DIALOG)}`, 'the classification closed');
  await click('#page-library [aria-label="卡片视图"]');
  await sleep(300);
  await top();
  await shot('23-library-grid');
  await click('#page-library [aria-label="列表视图"]');
  await sleep(200);
  const SAMPLE = 'WMS · 波次拣货单',
    COPY = `${PREFIX} · ${SAMPLE}`;
  await clickBtn(`#page-library .sample-card[aria-label="示例 ${SAMPLE}"]`, '复制示例');
  await waitFor(q(DIALOG + ' tbody tr'), 'the mapping dialog');
  await typeInto(`${DIALOG} input[type=text]`, COPY);
  await shot('20-sample-mapping');
  // The document-level slots (the header's party, number, date) become literals, as a person maps them for this dataset: the snapshot's
  // three rows are three customers, and a header field must agree across the rows of one document, or the PDF is refused.
  await evalJs(
    `[...document.querySelectorAll(${JSON.stringify(DIALOG + ' tbody tr')})].forEach(tr=>{const s=tr.querySelector('select');if(tr.cells[1].textContent==='单据'&&s&&s.value){s.value='';s.dispatchEvent(new Event('change',{bubbles:true}));}})`
  );
  await clickBtn(DIALOG, '复制并打开');
  await waitFor(
    `!document.getElementById('page-documents').hidden&&document.getElementById('st-name').textContent===${JSON.stringify(COPY)}`,
    'the copy opens in the studio',
    40000
  );
  await idle();
  await sleep(600);

  // ---- 24–30 the document studio with the copy: the design tab, 插入, the data panel, the edge-sample check, the versions, the publish
  // confirmation, the PDF preview ---------------------------------------------------------------------------------------------------------
  await shot('24-studio');
  await click('#st-tab-insert');
  await sleep(200);
  await shot('25-studio-insert');
  await click('#st-tab-design');
  await click('#st-rail-data');
  await sleep(250);
  await shot('26-studio-data-panel');
  await click('#st-rail-components');
  await click('#st-tab-check');
  await sleep(150);
  if (await evalJs(`!document.getElementById('doc-check').hidden`)) {
    const before = await evalJs(`document.getElementById('doc-check-status').textContent`);
    await click('#doc-check');
    await waitFor(
      `!document.getElementById('doc-check-wrap').hidden||document.getElementById('doc-check-status').textContent!==${JSON.stringify(before)}`,
      'the edge-sample check',
      40000
    );
    await idle();
  } else
    note('27-studio-check: the demo has no PDF renderer, so 边界样本 is not offered; the figure shows the check tab');
  if (!(await evalJs(`document.getElementById('st-itab-check').classList.contains('active')`)))
    await click('#st-itab-check');
  await sleep(250);
  await shot('27-studio-check');
  await click('#st-versions');
  await waitFor(
    `${studioDialog('st-d-versions')}&&document.getElementById('st-version-list').children.length>=1`,
    'the versions'
  );
  await idle();
  await shot('28-studio-versions');
  await key('Escape');
  await sleep(200);
  await click('#st-publish');
  await waitFor(studioDialog('st-d-publish'), 'the publish confirmation');
  await idle();
  await shot('29-studio-publish');
  await key('Escape');
  await sleep(200);
  await click('#previewButton');
  await waitFor(studioDialog('st-d-preview'), 'the preview dialog');
  if (await evalJs(`!document.getElementById('doc-pdf').hidden`)) {
    await typeInto('#doc-row', '1');
    await click('#doc-pdf');
    await waitFor(
      `document.getElementById('st-pv-pages').textContent.endsWith('页')||document.getElementById('notice').textContent.includes('PDF预览：')`,
      'the PDF preview',
      60000
    );
    await idle();
    if (!(await evalJs(`document.getElementById('st-pv-pages').textContent.endsWith('页')`)))
      note(
        '30-studio-preview: the PDF preview was refused: ' +
          (await evalJs(`document.getElementById('notice').textContent`))
      );
  } else note('30-studio-preview: the demo has no PDF renderer, so 生成预览 is not offered');
  await shot('30-studio-preview');
  await key('Escape');
  await sleep(200);

  // ---- 31/32 the official issue on its page (S09-G): the published 1.x template, for the snapshot's first row ------------------------------------
  const statement = await publishStatementTemplate(
    base,
    token,
    readFileSync(args['colleague-token-file'], 'utf8').trim()
  );
  await nav('issue');
  await waitFor(q('#issue-templates input[type=radio]'), 'the published templates', 30000);
  await clickExpr(
    `[...document.querySelectorAll('#issue-templates label')].find(l=>l.textContent.includes(${JSON.stringify(ISSUED_TEMPLATE)}))`,
    ISSUED_TEMPLATE
  );
  await waitFor(`!!document.querySelector('#issue-batch-list input[type=checkbox]')`, 'what can be issued', 60000);
  await idle();
  await click('#issue-batch-list input[type=checkbox]');
  await top();
  await shot('31-issue-page');
  const issues = await evalJs(`!document.getElementById('issue-batch-go').disabled`);
  if (issues) {
    await click('#issue-batch-go');
    await waitFor(`!document.getElementById('sh-d-issue').hidden`, 'the confirmation');
    await clickBtn('#sh-d-issue', '确认出具');
    await waitFor(
      `/已出具|出具失败|没有出具/.test(document.getElementById('issue-batch-note').textContent)`,
      'the issue finished',
      90000
    );
    await idle();
    const said = await evalJs(`document.getElementById('issue-batch-note').textContent`);
    if (!/No\. [A-Za-z0-9._-]+/.test(said)) note('32-issued: the issue did not finish with a number: ' + said);
    await top();
  } else note('32-issued: the demo offers no official issue (no PDF renderer or issuance); the figure shows the page');
  await shot('32-issued');

  // ---- 47/48 a document for every customer at once, and one of them made void (S24-C) ---------------------------------------------------------
  await evalJs(`document.querySelector('#issue-templates input[type=radio][data-space=team]').click()`);
  if (issues) {
    await waitFor(
      `(l=>l.length===3&&l.every(i=>!/^第/.test(i.querySelector('.print-key').textContent)))([...document.querySelectorAll('#issue-batch-list .print-item')])`,
      'the documents',
      30000
    );
    await evalJs(
      `document.querySelectorAll('#issue-batch-list input[type=checkbox]').forEach(i=>{if(!i.checked)i.click();})`
    );
    await click('#issue-batch-go');
    await waitFor(`!document.getElementById('sh-d-issue').hidden`, 'the confirmation');
    await click('#issue-confirm');
    await waitFor(
      `/^已出具 3 份，/.test(document.getElementById('issue-batch-note').textContent)`,
      'the three documents issued',
      90000
    );
    await idle();
    await evalJs(`document.getElementById('issue-batch').scrollIntoView({block:'center',behavior:'instant'})`);
    await sleep(200);
    await shot('47-issue-batch');
    const voids = `[...document.querySelectorAll('#issue-records-body button')].filter(b=>b.textContent==='作废…')`;
    await waitFor(voids + '.length===3', 'the records of the batch');
    await clickExpr(voids + '[1]', '作废…');
    await waitFor(`!document.getElementById('sh-d-void').hidden`, 'the dialog that makes a document void');
    await typeInto('#issue-void-reason', '客户退回：金额有误');
    await shot('48-issue-void');
    await key('Escape');
    await sleep(200);
  } else {
    note('47, 48: the demo offers no official issue; the figures show the page');
    await shot('47-issue-batch');
    await shot('48-issue-void');
  }

  // ---- 49 the documents of a report's run, printed without a number (S32-B) -------------------------------------------------------------------
  const printed = {
    ...receivables,
    name: '客户对账单',
    description: '每个客户一张对账单，运行以后可以打印。',
    presentations: [
      receivables.presentations[0],
      {kind: 'document', label: '对账单', template: {id: statement.id, version: 1}, print: true},
    ],
  };
  await publishDemoReports(base, token, readFileSync(args['colleague-token-file'], 'utf8').trim(), [printed]);
  await nav('reports');
  await evalJs(`document.getElementById('reports-refresh')?.click()`);
  const printable = `[...document.querySelectorAll('#reports-shelves .report-link')].find(a=>a.querySelector('b').textContent===${JSON.stringify(printed.name)})`;
  await waitFor(printable, 'the report that prints', 30000);
  await clickExpr(printable, printed.name);
  await waitFor(`!!document.querySelector('[data-parameter="company"] input:checked')`, 'its conditions');
  await sleep(300);
  await click('#report-run');
  await waitFor(
    `!!document.getElementById('report-table')&&!document.getElementById('report-run').disabled`,
    'its run',
    40000
  );
  if (await evalJs(`!!document.getElementById('report-print-open-1')`)) {
    await click('#report-print-open-1');
    await waitFor(`!!document.getElementById('report-print-go')`, 'the documents to print', 40000);
    await evalJs(`document.getElementById('report-prints').scrollIntoView({block:'center',behavior:'instant'})`);
    await sleep(200);
  } else note('49-report-print: the demo prints no document (no PDF renderer); the figure shows the report');
  await shot('49-report-print');

  // ---- 43/44 a dataset made over a view of the product that the platform reads itself (S31-C) -----------------------------------------------
  await nav('datasets');
  await waitFor(`!!document.getElementById('datasets-new')`, 'the datasets');
  await click('#datasets-new');
  await waitFor(`!!document.getElementById('dataset-relation')`, 'the views of the source');
  const choose = (id, value) =>
    evalJs(
      `(()=>{const s=document.getElementById(${JSON.stringify(id)});s.value=${value};s.dispatchEvent(new Event('change',{bubbles:true}));})()`
    );
  await choose('dataset-relation', `[...s.options].find(o=>o.textContent.startsWith('warehouse.shipments')).value`);
  await waitFor(`!!document.getElementById('dataset-columns')`, 'its columns');
  await choose('dataset-scope', `'warehouse'`);
  await top();
  await shot('43-dataset');
  await click('#dataset-look');
  await waitFor(`!!document.getElementById('dataset-preview-table')`, 'the preview');
  await evalJs(`document.getElementById('dataset-look').scrollIntoView({block:'start'});window.scrollBy(0,-160)`);
  await sleep(200);
  await shot('44-dataset-preview');

  // ---- 45/46 a table that people keep (S31-F): given here; the next version, which the colleague saved over the API, is this person's to confirm --
  const files = '/api/reporting/v1/data-sources/manual-files-demo/files',
    colleague = readFileSync(args['colleague-token-file'], 'utf8').trim(),
    budget = (food, more = '') =>
      '仓库\t月份\t品类\t预算金额\t预算件数\n' +
      `SH01\t2026/1/31\t日用品\t1,200,500.50\t300\nSH01\t2026/1/31\t食品\t${food}\t1200\nSH02\t2026/1/31\t日用品\t95,000.25\t410\nCD01\t2026/1/31\t食品\t60,300\t95\n${more}`;
  const post = async (path, who, body) => {
    const a = await fetch(base + path, {
      method: 'POST',
      headers: {'Content-Type': 'application/json', Authorization: 'Bearer ' + who},
      body: JSON.stringify(body),
    });
    if (!a.ok) throw new Error('POST ' + path + ' answers ' + a.status);
  };
  const saved = (expected_version, text) => ({id: 'budget-2026', name: '2026 年预算', expected_version, text});
  await post(files, colleague, saved(0, budget('80,000')));
  await post(files + '/budget-2026/release', token, {action: 'confirm', version: 1, expected_revision: 0});
  await post(files, colleague, saved(1, budget('82,000', 'CD01\t2026/1/31\t日用品\t41,000\t60\n')));
  await clickBtn('#page-datasets', '全部数据集');
  await waitFor(`!!document.getElementById('datasets-product')`, 'the products');
  await choose('datasets-product', `'manual-files-demo'`);
  await waitFor(`!!document.getElementById('manual-new')`, 'the tables');
  await click('#manual-new');
  await typeInto('#manual-text', budget('80,000'));
  await click('#manual-check');
  await waitFor(`!!document.getElementById('manual-save')`, 'what was read');
  await evalJs(`document.getElementById('manual-text').scrollIntoView({block:'start'});window.scrollBy(0,-170)`);
  await sleep(200);
  await shot('45-table');
  await click('#manual-back');
  await waitFor(`!!document.querySelector('#manual-table-list .link-button')`, 'the list of tables');
  await click('#manual-table-list .link-button');
  await waitFor(`!!document.getElementById('manual-confirm')`, 'the version to confirm');
  await evalJs(`document.getElementById('manual-confirm').scrollIntoView({block:'end'});window.scrollBy(0,40)`);
  await sleep(200);
  await shot('46-table-confirm');

  // ---- 33 the system page; 34/35 the dark scheme; 36–38 the phone width ------------------------------------------------------------------
  await nav('system');
  await shot('33-system');
  await viewport(...DESKTOP, 'dark');
  await nav('workspace');
  await top();
  await shot('34-dark-workbench');
  await nav('dashboard');
  await shot('35-dark-dashboard');
  await viewport(...DESKTOP, 'light');
  await viewport(...PHONE, 'light', true);
  await nav('workspace');
  await top();
  await shot('36-phone-workbench');
  await nav('library');
  await waitFor(`document.querySelectorAll('#page-library .sample-card').length>=37`, 'the centre at 390');
  await top();
  await shot('37-phone-library');
  await nav('documents');
  await sleep(400);
  await shot('38-phone-studio');
  await viewport(...DESKTOP, 'light');

  // ---- 50/51 the summaries of a report and one of them turned by its reader; 52 the groups of a whole result on a dashboard (S30) -------------
  const setTo = (id, value) =>
    evalJs(
      `(()=>{const s=document.getElementById(${JSON.stringify(id)});s.value=${JSON.stringify(value)};for(const t of ['input','change'])s.dispatchEvent(new Event(t,{bubbles:true}));})()`
    );
  await publishDemoReports(base, token, colleague, [summaryReport]);
  await nav('reports');
  await evalJs(`document.getElementById('reports-refresh')?.click()`);
  const summed = `[...document.querySelectorAll('#reports-shelves .report-link')].find(a=>a.querySelector('b').textContent===${JSON.stringify(summaryReport.name)})`;
  await waitFor(summed, 'the report of summaries', 30000);
  await clickExpr(summed, summaryReport.name);
  await waitFor(`!!document.getElementById('report-run')`, 'the report');
  await sleep(300);
  await click('#report-run');
  await waitFor(
    `document.querySelectorAll('#report-summaries .summary-table').length===3&&!document.getElementById('report-run').disabled`,
    'the summaries',
    60000
  );
  await evalJs(`document.getElementById('report-summary-1').scrollIntoView({block:'start'});window.scrollBy(0,-90)`);
  await sleep(200);
  await shot('50-report-summary');
  await click('#report-summary-0-turn');
  await waitFor(`!!document.getElementById('report-summary-0-form')`, 'its settings');
  await click('#report-summary-0-form-row-1-off');
  await setTo('report-summary-0-form-across', 'line.booked_on');
  await waitFor(`!!document.getElementById('report-summary-0-form-across-by')`, 'the periods');
  await setTo('report-summary-0-form-across-by', 'week');
  await waitFor(
    `document.querySelectorAll('#report-summary-0 .summary-table thead tr').length===2&&!document.getElementById('report-run').disabled`,
    'the cross-tab',
    30000
  );
  await evalJs(`document.getElementById('report-summary-0').scrollIntoView({block:'start'});window.scrollBy(0,-90)`);
  await sleep(200);
  await shot('51-report-cross-tab');
  await nav('workspace');
  await setTo('query-product', 'lines-contract-demo');
  await waitFor(
    `document.getElementById('query-dataset').value.startsWith('shipments.lines@')&&!document.getElementById('snapshot').disabled`,
    'the dataset of many rows',
    30000
  );
  await click('#snapshot');
  await waitFor(
    `document.getElementById('result-kind').textContent==='已取数'&&!document.getElementById('preview').disabled`,
    'the snapshot of many rows',
    60000
  );
  await nav('dashboard');
  await evalJs(`document.getElementById('board-reset').click()`);
  for (const [kind, prefix, category, value] of [
    ['line', 'board-line-', 'line.booked_on', 'line.charge'],
    ['bar', 'board-', 'line.destination_country', 'line.charge'],
    ['pie', 'board-pie-', 'line.service_code', 'line.charge'],
  ]) {
    await setTo(prefix + 'category', category);
    await setTo(prefix + 'value', value);
    await evalJs(`document.getElementById('board-add-${kind}').click()`);
  }
  for (const [i, scope] of ['by.day', 'top.5', 'all'].entries())
    await evalJs(
      `(()=>{const s=document.getElementById('board-widgets').children[${i}].querySelector('.board-scope');s.value='${scope}';s.dispatchEvent(new Event('change',{bubbles:true}));})()`
    );
  await waitFor(`document.querySelectorAll('.board-groups figure').length===3`, 'the groups of the charts', 30000);
  await sleep(300);
  await shot('52-dashboard-groups');

  // ---- 53 to 56 a label: on the canvas, with a code that has no room, published and printed (L3, L4) ------------------------------------------------------------
  if (args.labels) {
    const drawnByPHI = `/^PHI 画的/.test(document.getElementById('le-state')?.textContent||'')`;
    // The sample without its image, which this demo does not have.
    const carton = JSON.parse(readFileSync(new URL('../labels/testdata/carton.json', import.meta.url), 'utf8'));
    carton.elements = carton.elements.filter(e => e.type !== 'image');
    const label = JSON.stringify(carton);
    await nav('labels');
    await waitFor(`!!document.getElementById('labels-new')`, 'the labels');
    await evalJs(
      `(()=>{const t=new DataTransfer(),i=document.getElementById('labels-new-file');t.items.add(new File([${JSON.stringify(label)}],'label.json'));i.files=t.files;i.dispatchEvent(new Event('change',{bubbles:true}));})()`
    );
    await waitFor(`!!document.getElementById('label-image')`, "PHI's picture");
    await click('#label-save');
    await waitFor(`!!document.getElementById('label-publish')`, 'the saved label');
    await click('#label-edit');
    await waitFor(drawnByPHI, "PHI's picture on the canvas");
    const code = carton.elements.find(e => e.type === 'barcode').id;
    await evalJs(`document.getElementById('le-item-${code}').click()`);
    await top();
    await sleep(300);
    await shot('53-label-canvas');
    await setTo('le-width', '30');
    await setTo('le-mode', 'longest');
    await waitFor(`document.getElementById('le-trouble').textContent!==''`, 'the refusal');
    await evalJs(`window.scrollTo(0,130)`);
    await sleep(300);
    await shot('54-label-no-room');
    await click('#le-undo');
    await click('#label-back');
    await waitFor(`!!document.querySelector('#labels-table [data-label]')`, 'the list');
    await click('#labels-table [data-label]');
    await waitFor(
      `document.getElementById('label-publish')&&!document.getElementById('label-publish').disabled`,
      'the label'
    );
    await click('#label-publish');
    await click('#label-confirm');
    await waitFor(
      `/大家可以打印这个版本/.test(document.getElementById('label-standings')?.textContent||'')`,
      'the published label'
    );
    await sleep(300);
    await evalJs(
      `document.getElementById('label-standings').closest('.panel').scrollIntoView({block:'end'});window.scrollBy(0,60)`
    );
    await sleep(200);
    await shot('55-label-published');
    await click('#label-print');
    await waitFor(`document.getElementById('lp-printer')?.options.length>1`, "PHI's printers", 30000);
    for (const f of carton.fields) await setTo('lp-value-' + f.name, f.sample);
    await evalJs(
      `(()=>{const s=document.getElementById('lp-printer');s.value=s.options[1].value;s.dispatchEvent(new Event('change',{bubbles:true}));})()`
    );
    await setTo('lp-copies', '2');
    await waitFor(
      `/^按你填的值画的/.test(document.getElementById('lp-state')?.textContent||'')`,
      "PHI's picture of the values",
      30000
    );
    await click('#lp-go');
    await waitFor(`!!document.getElementById('lp-mine')?.textContent`, 'what became of the print', 30000);
    await top();
    await sleep(300);
    await shot('56-label-print');
  }

  // ---- 58–60 a template that people fill in (ADR 0041): its fields in the designer, one filled in, many at once from a spreadsheet; the
  // template is given over the API --------------------------------------------------------------------------------------------------------
  {
    const made = await evalJs(
      `(()=>{const m=window.reportingFillModel,d=m.starter('送货单',{id:'a4',width:210,left:10});
d.fields.splice(2,0,{id:'f7',label:'送货方式',type:'choice',scope:'document',options:['自提','快递','专车'],sample:'专车'});
const t=(id,x,o)=>({id,type:'text',source:'literal',text:'',field:'',wrap:false,x,y:24,width:18,height:6,font_size:10,align:'left',bold:false,...o});
d.bands.document_header.height=34;
d.bands.document_header.elements.push(t('e9',0,{text:'方式：'}),t('e10',18,{width:70,source:'field',field:'f7'}));
return JSON.stringify(d)})()`
    );
    const ask = async (path, body) => {
      const r = await fetch(base + '/api/reporting/v1' + path, {
        method: 'POST',
        headers: {Authorization: 'Bearer ' + token, 'Content-Type': 'application/json'},
        body: JSON.stringify(body),
      });
      const answer = await r.json();
      if (!r.ok) throw new Error(path + ' ' + r.status + ' ' + JSON.stringify(answer));
      return answer;
    };
    const {id} = await ask('/document-templates', {id: '', expected_version: 0, config: JSON.parse(made)});
    await ask('/document-templates/' + id + '/release', {action: 'publish', version: 1, expected_revision: 0});
    await nav('library');
    await waitFor(q('article[aria-label="送货单"] .catalog-name'), 'the template');
    await click('article[aria-label="送货单"] .catalog-name');
    await waitFor(q('#st-field-list .ff-row'), 'its fields', 30000);
    // The figures before this one left the inspector at the checks.
    await click('#st-itab-properties');
    await sleep(800);
    await shot('58-fill-designer');
    await nav('fills');
    await waitFor(q(`[data-fill="${id}"]`), 'the template to fill in');
    await click(`[data-fill="${id}"]`);
    await waitFor(q('#fl-image'), 'the picture', 30000);
    const put = (field, value) =>
      evalJs(
        `(()=>{const e=document.getElementById(${JSON.stringify(field)});e.value=${JSON.stringify(value)};e.dispatchEvent(new Event('input',{bubbles:true}));e.dispatchEvent(new Event('change',{bubbles:true}));})()`
      );
    await put('fl-v-f1', '上海远方贸易有限公司');
    await put('fl-v-f2', '2026-12-27');
    await put('fl-v-f7', '专车');
    await click('#fl-paste-rows');
    await put('fl-paste-text', '品名\t数量\t单价\n纸箱 60×40×40\t1200\t3.25\n气泡膜\t30\t45.5\n封箱胶带\t120\t2.8\n');
    await click('#fl-paste-go');
    await sleep(600);
    await waitFor(`!${q('#fl-picture')}.classList.contains('fl-old')`, 'the picture of what was typed', 30000);
    await evalJs(`document.activeElement.blur()`);
    await top();
    await shot('59-fill');
    await click('#fl-paste-docs');
    await put(
      'fl-paste-text',
      '客户\t日期\t品名\t数量\t单价\n甲公司\t2026/12/1\t笔\t10\t2\n甲公司\t2026/12/1\t本子\t5\t6.5\n乙公司\t2026/12/2\t尺\t7\t1.2\n'
    );
    await sleep(300);
    await shot('60-fill-many');
    // Nothing is left to be asked about.
    await click('#fl-save');
    await waitFor(`document.getElementById('fl-saved').textContent==='已保存'`, 'saved');
  }

  // ---- 10 a company the source refuses, last because it needs a session of its own: the demo lists its one company whole, so nothing else can
  // be typed. The figure is of a product whose list is not whole (the answer of /companies says so here); the refusal is the server's. ---------
  await nav('workspace');
  await clickBtn('.console-header', '退出');
  await waitFor(`!document.getElementById('connection-overlay').hidden`, 'signed out');
  await evalJs(
    `(()=>{const real=window.fetch;window.fetch=async(url,o)=>{const r=await real(url,o);if(!String(url).includes('/companies?')||!r.ok)return r;return new Response(JSON.stringify({...(await r.json()),partial:true}),{status:200,headers:{'Content-Type':'application/json'}});};})()`
  );
  await typeInto('#access-token', token);
  await clickBtn('.connection-card', '登录');
  await waitFor(
    `document.getElementById('connection-overlay').hidden&&document.getElementById('query-dataset').options.length>0`,
    'signed in to the list that is not whole',
    30000
  );
  await idle();
  await nav('workspace');
  await waitFor(`!!document.getElementById('query-companies').offsetParent`, 'the line for another id');
  await typeInto('#query-companies', 'company_other');
  await click('#preview');
  await noticeHas('无权');
  await idle();
  await top();
  await shot('10-refused-company');

  const missing = Object.keys(FIGURES).filter(n => !taken.has(n) && (args.labels || !/-label-/.test(n)));
  if (missing.length) throw new Error('figures not taken: ' + missing.join(', '));
}

let failure = null;
try {
  await main();
} catch (e) {
  failure = e;
  console.error('ABORT', e.stack || e);
  try {
    const file = join(tmpdir(), 'manual-screens-failure.png');
    writeFileSync(file, Buffer.from((await send('Page.captureScreenshot', {format: 'png'})).data, 'base64'));
    console.error('the failure state is in', file);
  } catch {}
}
page?.close();
console.log(
  `${taken.size}/${Object.keys(FIGURES).length} figures written to ${outDir}${failure ? '; aborted: ' + failure.message : ''}`
);
if (notes.length) console.log('notes:\n- ' + notes.join('\n- '));
process.exit(failure ? 1 : 0);
