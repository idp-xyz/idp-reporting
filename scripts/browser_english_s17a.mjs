// Real-browser check of the English console (S17-A, docs/S17A_SCOPE.md): the console opened with ?lang=en in a real Chrome over the
// DevTools Protocol, signed in with real input, and the sign-in card, Explore data (preview and snapshot), the dashboards with
// three components, the template designer, the document templates, the tasks panel, the audit log and the system page shown at 1440 and
// 390 px. Each is screenshotted and measured: no horizontal overflow of the page or the console header, no visible button or tab
// whose English is wider than the control (cut off), and no visible text of the console's own left in Chinese (the server's data,
// the switch's 中文 and the document on the canvas aside). Last, the 中文 switch brings the Chinese back and removes the stored
// choice, so the browser profile is left as it was found (scripts/ci_browser_evidence.sh runs this after the Chinese checks).
// Not part of `npm test`; CI runs it through scripts/ci_browser_evidence.sh (job "browser"). It exits 1 when a check fails.
// Usage: node scripts/browser_english_s17a.mjs --out DIR --token-file FILE [--base http://127.0.0.1:PORT] [--cdp PORT]
import {readFileSync, writeFileSync, mkdirSync} from 'node:fs';
import {parseArgs} from 'node:util';
import {join} from 'node:path';
import {
  demoReports,
  labelReport,
  publishDemoReports,
  publishLabelReport,
  summaryReport,
  publishStatementTemplate,
} from './demo_reports.mjs';

const {values: args} = parseArgs({
  options: {
    out: {type: 'string'},
    'token-file': {type: 'string'},
    'colleague-token-file': {type: 'string'},
    base: {type: 'string'},
    cdp: {type: 'string'},
  },
  strict: true,
});
if (!args.out || !args['token-file']) {
  console.error(
    'usage: --out DIR --token-file FILE [--base http://127.0.0.1:PORT] [--cdp PORT] [--colleague-token-file FILE]'
  );
  process.exit(2);
}
const base = args.base || 'http://127.0.0.1:7860',
  cdp = args.cdp || '9347',
  outDir = args.out;
const baseUrl = new URL(base);
if (baseUrl.protocol !== 'http:' || !['127.0.0.1', 'localhost', '[::1]'].includes(baseUrl.hostname)) {
  console.error('--base must be an http loopback address');
  process.exit(2);
}
const token = readFileSync(args['token-file'], 'utf8').trim();
const sleep = ms => new Promise(r => setTimeout(r, ms));
mkdirSync(outDir, {recursive: true});
const checks = [],
  evidence = {};
const check = (name, ok, detail) => {
  checks.push({name, ok: !!ok, detail: ok ? undefined : detail});
  console.log(ok ? 'PASS' : 'FAIL', name, ok ? '' : JSON.stringify(detail));
};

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
  const ready = new Promise((res, rej) => {
    ws.onopen = res;
    ws.onerror = () => rej(new Error('websocket failed: ' + url));
  });
  const send = (method, params = {}) =>
    new Promise((res, rej) => {
      const id = nextId++,
        timer = setTimeout(() => {
          pending.delete(id);
          rej(new Error('CDP timeout: ' + method));
        }, 40000);
      pending.set(id, {
        res: v => (clearTimeout(timer), res(v)),
        rej: e => (clearTimeout(timer), rej(e)),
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
const shot = async name => {
  const data = (await send('Page.captureScreenshot', {format: 'png'})).data;
  writeFileSync(join(outDir, name + '.png'), Buffer.from(data, 'base64'));
  console.log('shot', name);
};
const viewport = async (w, h, mobile = false) => {
  await send('Emulation.setDeviceMetricsOverride', {width: w, height: h, deviceScaleFactor: 1, mobile});
  await sleep(500);
};
const mouse = (type, x, y) =>
  send('Input.dispatchMouseEvent', {
    type,
    x,
    y,
    button: type === 'mouseMoved' ? 'none' : 'left',
    buttons: type === 'mousePressed' ? 1 : 0,
    clickCount: type === 'mouseMoved' ? 0 : 1,
  });
const q = sel => `document.querySelector(${JSON.stringify(sel)})`;
const click = async sel => {
  const at = await evalJs(
    `(()=>{const e=${q(sel)};if(!e)return null;e.scrollIntoView({block:'center',inline:'nearest'});const b=e.getBoundingClientRect();return [b.left+b.width/2,b.top+b.height/2];})()`
  );
  if (!at) throw new Error('nothing to click: ' + sel);
  await mouse('mouseMoved', at[0], at[1]);
  await mouse('mousePressed', at[0], at[1]);
  await mouse('mouseReleased', at[0], at[1]);
  await sleep(100);
};
const typeInto = async (sel, text) => {
  await click(sel);
  await evalJs(`${q(sel)}.select()`);
  await send('Input.insertText', {text});
  await sleep(120);
};
const closeDrawers = () =>
  evalJs(
    `document.querySelectorAll('.sh-overlay').forEach(o=>{if(!o.hidden)o.querySelector('[data-act=close]').click();})`
  );
const nav = async p => {
  await closeDrawers();
  // On a phone the rail is a drawer behind the menu button (ADR 0037).
  if (await evalJs(`!!document.getElementById('nav-toggle').offsetParent`)) {
    await click('#nav-toggle');
    await sleep(300);
  }
  await click(`.app-rail [data-page="${p}"]`);
  await waitFor(`!document.getElementById('page-${p}').hidden`, 'page ' + p);
  await sleep(500);
};

// What a person sees that is wrong in English: the page or the header wider than the window, a visible control whose text is cut
// (its content wider than its box, with no ellipsis by design), and visible text with Chinese once the data is taken out.
// The longest name of the data goes out first: one may be the beginning of another.
const MEASURE = data => `(()=>{
const data=${JSON.stringify([...data].sort((a, b) => b.length - a.length))};const HAN=/[\\u3400-\\u9fff]/;
const vis=e=>{const b=e.getBoundingClientRect();const cs=getComputedStyle(e);return b.width>0&&b.height>0&&cs.visibility!=='hidden'&&b.bottom>0&&b.top<innerHeight&&b.right>0&&b.left<innerWidth&&!e.closest('[hidden],[inert],.sr-only,[aria-hidden="true"]');};
const d=document.documentElement,h=document.querySelector('.console-header');
const cut=[];for(const b of document.querySelectorAll('button,[role=tab],.nav-item,.pill,.badge')){if(!vis(b)||b.closest('svg'))continue;const cs=getComputedStyle(b);if(cs.textOverflow==='ellipsis'||cs.overflow==='visible'&&cs.whiteSpace!=='nowrap')continue;if(b.scrollWidth>b.clientWidth+2&&b.textContent.trim())cut.push((b.id||b.className||b.tagName)+': '+b.textContent.trim().slice(0,40)+' '+b.scrollWidth+'>'+b.clientWidth);}
const chinese=[];const w=document.createTreeWalker(document.body,NodeFilter.SHOW_TEXT);let n;
while(n=w.nextNode()){const t=n.nodeValue;if(!HAN.test(t))continue;const el=n.parentElement;if(!el||!vis(el)||el.closest('script,style,textarea,[translate="no"],[lang^="zh"]'))continue;let rest=t;for(const x of data)rest=rest.split(x).join('');if(HAN.test(rest)&&!data.some(x=>x.replace(/\\s+/g,'').includes(t.replace(/\\s+/g,''))))chinese.push(t.trim().slice(0,60));}
return {doc:[d.scrollWidth,d.clientWidth],header:h?[h.scrollWidth,h.clientWidth]:null,cut:cut.slice(0,12),chinese:[...new Set(chinese)].slice(0,12)};})()`;
let data = [];
const measure = async name => {
  const r = await evalJs(MEASURE(data));
  evidence[name] = r;
  check(
    `no horizontal overflow (${name})`,
    r.doc[0] <= r.doc[1] + 1 && (!r.header || r.header[0] <= r.header[1] + 1),
    r
  );
  check(`no control's English cut off (${name})`, r.cut.length === 0, r.cut);
  check(`no Chinese of the console visible (${name})`, r.chinese.length === 0, r.chinese);
};

async function main() {
  const list = await (await fetch(`http://127.0.0.1:${cdp}/json/list`)).json();
  const target = list.find(t => t.type === 'page');
  if (!target) throw new Error('no page target on the debugging port');
  page = connect(target.webSocketDebuggerUrl);
  await page.ready;
  await send('Page.enable');
  await send('Runtime.enable');
  await send('Page.bringToFront');
  await send('Emulation.setFocusEmulationEnabled', {enabled: true});
  await viewport(1440, 900);
  await send('Page.navigate', {url: base + '/console/?lang=en'});
  await waitFor(
    `document.documentElement.lang==='en'&&document.getElementById('connect-title').textContent==='Sign in'`,
    'the English sign-in'
  );
  await sleep(400);
  check(
    '?lang=en leaves the address and is stored',
    await evalJs(`location.search===''&&localStorage.getItem('reporting-console-lang')==='en'`),
    await evalJs('location.href')
  );
  const title = await evalJs('document.title');
  check('the title is English', /^IDP Reporting · /.test(title) && !/[\u3400-\u9fff]/.test(title), title);
  await shot('en-signin-1440');
  await measure('sign-in 1440');
  await typeInto('#access-token', token);
  await click('#connect-button');
  await waitFor(`document.getElementById('connection-overlay').hidden`, 'signed in');
  await waitFor(`document.getElementById('query-dataset').options.length>0`, 'the catalog');
  // The server's data, as the API gives it to this identity: what may stay Chinese.
  data =
    await evalJs(`(async()=>{const ask=async p=>(await fetch('/api/reporting/v1'+p,{headers:{Authorization:'Bearer '+${JSON.stringify(token)}}})).json();
const found=new Set();const c=v=>{if(typeof v==='string'){if(/[\\u3400-\\u9fff]/.test(v))found.add(v);}else if(v&&typeof v==='object')Object.values(v).forEach(c);};
const s=await ask('/session');for(const id of s.integrations){c(await ask('/catalog?integration_id='+encodeURIComponent(id)));c(await ask('/companies?integration_id='+encodeURIComponent(id)));}
const samples=await ask('/document-templates/samples');c(samples);for(const x of samples)c(await ask('/document-templates/samples/'+encodeURIComponent(x.kind)));
return [...found].sort((a,b)=>b.length-a.length);})()`);
  await nav('workspace');
  // S09-D: the companies is the source's directory as a picker (the demo lists 演示公司, chosen already); the text field otherwise.
  const company = await evalJs(
    `(()=>{const p=document.getElementById('query-companies-picker');if(!p||p.hidden)return 'text';return [...p.querySelectorAll('input[type=checkbox]')].some(b=>b.checked)?'chosen':'listed';})()`
  );
  if (company === 'listed') await click('#query-companies-picker .company-option label');
  else if (company === 'text') await typeInto('#query-companies', 'company_demo');
  // S20-B: the filters and the sort of the query panel in English. 账龄区间 属于 its three buckets (the dataset's rows all stay), a
  // filter on 客户 that waits for its value (the reason beside the disabled actions), 应收余额 降序: measured as they stand, then the
  // customer filter is given 开头为 customer_ and the query runs narrowed, so every page below shows the scope in English too.
  const narrowRow = (list, field) =>
    `[...document.querySelectorAll('#${list} .narrow-row')].find(r=>r.dataset.field==='${field}')`;
  await evalJs(
    `(()=>{const add=(line,f)=>[...document.querySelectorAll('#'+line+' button')].find(b=>b.dataset.field===f).click();add('query-filter-add','aging.bucket');const bucket=${narrowRow('query-filter-rows', 'aging.bucket')};bucket.querySelector('input[value="in"]').click();for(const v of ['current','1_30','31_60'])bucket.querySelector('input[value="'+v+'"]').click();add('query-filter-add','customer.id');add('query-sort-add','ar.open_balance');${narrowRow('query-sort-rows', 'ar.open_balance')}.querySelector('input[value="desc"]').click();})()`
  );
  await sleep(300);
  check(
    'a filter without a value holds the query, and the reason is said in English',
    await evalJs(
      `document.getElementById('preview').disabled&&!document.getElementById('query-hint').hidden&&!/[\\u3400-\\u9fff]/.test(document.getElementById('query-hint').textContent.replace('客户',''))`
    ),
    await evalJs(`document.getElementById('query-hint').textContent`)
  );
  await shot('en-filters-1440');
  await measure('filters and sort 1440');
  await evalJs(`${narrowRow('query-filter-rows', 'customer.id')}.querySelector('input[value="prefix"]').click()`);
  await typeInto('#query-filter-rows .narrow-row[data-field="customer.id"] .narrow-value input', 'customer_');
  await waitFor(`!document.getElementById('preview').disabled`, 'the filters are complete');
  await click('#preview');
  await waitFor(`!document.getElementById('result-table-wrap').hidden`, 'the preview');
  await click('#snapshot');
  await waitFor(`!document.getElementById('export').disabled`, 'the snapshot', 40000);
  await sleep(400);
  await shot('en-workspace-1440');
  await measure('workbench 1440');
  // ADR 0037: the dashboards are a list, and a new one opens with the data of its dataset.
  await nav('boards');
  await shot('en-boards-1440');
  await measure('dashboards, none yet 1440');
  await click('#boards-new');
  await waitFor(`!!document.querySelector('#boards-dataset option[value]')`, 'the datasets', 30000);
  await typeInto('#boards-name', 'Weekly receivables');
  await shot('en-board-new-1440');
  await measure('a new dashboard 1440');
  await click('#boards-create');
  await waitFor(
    `!document.getElementById('page-dashboard').hidden&&!document.getElementById('bd-desk').hidden&&!document.getElementById('preview').disabled`,
    'the new dashboard with its data',
    40000
  );
  await sleep(300);
  await click('#sh-data-chip');
  await sleep(500);
  await shot('en-data-drawer-1440');
  await measure('data drawer 1440');
  await closeDrawers();
  for (const id of ['board-add-metric', 'board-add-table', 'board-add-bar']) {
    await evalJs(`document.getElementById(${JSON.stringify(id)}).click()`);
    await sleep(150);
  }
  await sleep(400);
  await shot('en-dashboard-1440');
  await measure('dashboards 1440');
  await evalJs(
    `(()=>{const s=document.querySelector('#board-widgets .board-scope');s.value='top.5';s.dispatchEvent(new Event('change',{bubbles:true}));})()`
  );
  await waitFor(`!!document.querySelector('.board-groups figure')`, 'the groups of a chart');
  await shot('en-dashboard-groups-1440');
  await measure('the groups of a chart on a dashboard 1440');
  // ADR 0039: the dashboards of the team beside one's own, and the two questions under a card.
  await evalJs(`document.getElementById('board-server-save').click()`);
  await waitFor(`/^Saved/.test(document.getElementById('bd-state').textContent)`, 'the dashboard saved');
  await nav('boards');
  await waitFor(`!!document.querySelector('#boards-list .board-share')`, 'the dashboard on the list');
  await click('#boards-list .board-share');
  await sleep(200);
  await shot('en-boards-share-1440');
  await measure('sharing a dashboard 1440');
  await click('#boards-list .board-sure');
  await waitFor(`!!document.querySelector('#boards-team .board-delete')`, 'the dashboard of the team');
  await click('#boards-team .board-delete');
  await sleep(200);
  await shot('en-boards-delete-1440');
  await measure('deleting a dashboard 1440');
  await click('#boards-team .board-sure');
  await waitFor(`!document.querySelector('#boards-team .board-card')`, 'the dashboard deleted');
  await nav('library');
  await waitFor(`document.querySelectorAll('#page-library .sample-card').length>10`, 'the document templates', 30000);
  await sleep(400);
  await shot('en-library-1440');
  await measure('document templates 1440');
  await click('#page-library .sample-card .btn.primary');
  await waitFor(`!!document.querySelector('#page-library [role=dialog] tbody tr')`, 'the mapping of the copy', 30000);
  await sleep(300);
  await shot('en-sample-copy-1440');
  await measure('the copy of a sample 1440');
  await evalJs(`[...document.querySelectorAll('#page-library [role=dialog] .btn.primary')].at(-1).click()`);
  await waitFor(`!document.getElementById('page-documents').hidden`, 'the copy in the designer', 40000);
  await sleep(800);
  await shot('en-studio-1440');
  await measure('template designer 1440');
  await closeDrawers();
  await click('.app-rail [data-panel="tasks"]');
  await waitFor(`!document.getElementById('sh-d-tasks').hidden`, 'the tasks panel');
  await sleep(400);
  await shot('en-tasks-1440');
  await measure('tasks panel 1440');
  // S09-G: the issue page, with the snapshot above and no published template yet.
  for (const p of ['issue', 'audit', 'system']) {
    await nav(p);
    await shot('en-' + p + '-1440');
    await measure(p + ' 1440');
  }
  // ADR 0041: a document that people fill in, whose fields have English names here; what is wrong with it is said in English.
  await nav('fills');
  await shot('en-fills-empty-1440');
  await measure('documents to fill in, none yet 1440');
  {
    const names = ['Customer', 'Date', 'Item', 'Quantity', 'Price', 'Amount'];
    const config = JSON.parse(
      await evalJs(`JSON.stringify(window.reportingFillModel.starter('Delivery note',{id:'a4',width:210,left:10}))`)
    );
    config.fields.forEach((f, i) => (f.label = names[i]));
    const ask = async (path, body) => {
      const r = await fetch(base + '/api/reporting/v1' + path, {
        method: 'POST',
        headers: {Authorization: 'Bearer ' + token, 'Content-Type': 'application/json'},
        body: JSON.stringify(body),
      });
      if (!r.ok) throw new Error(path + ' ' + r.status + ' ' + (await r.text()));
      return r.json();
    };
    const {id} = await ask('/document-templates', {id: '', expected_version: 0, config});
    await ask('/document-templates/' + id + '/release', {action: 'publish', version: 1, expected_revision: 0});
    await click('#fills-refresh');
    await waitFor(`!!document.querySelector('[data-fill="${id}"]')`, 'the template to fill in');
    await shot('en-fills-1440');
    await measure('documents to fill in 1440');
    await click(`[data-fill="${id}"]`);
    await waitFor(`!!document.getElementById('fl-image')`, 'the page as it will be', 30000);
    await click('#fl-paste-rows');
    await evalJs(
      `(()=>{const e=document.getElementById('fl-paste-text');e.value='Item\\tQuantity\\tPrice\\nBox\\tabc\\t3.25\\n';e.dispatchEvent(new Event('input',{bubbles:true}));})()`
    );
    await sleep(300);
    await measure('rows from a spreadsheet 1440');
    await click('#fl-paste-go');
    await click('#fl-pdf');
    await waitFor(`!!document.querySelector('#page-fills [aria-invalid="true"]')`, 'what is missing or wrong');
    await shot('en-fill-1440');
    await measure('a document to fill in 1440');
    await viewport(390, 844, true);
    await sleep(400);
    await shot('en-fill-390');
    await measure('a document to fill in 390');
    await viewport(1440, 900);
    await sleep(300);
    await click('#fl-save');
    await waitFor(`document.getElementById('fl-saved').textContent==='Saved'`, 'saved');
  }
  // S28-C: the reports, empty and with the demo's two, and one of them run. Their own words are the author's and stay as written.
  await nav('reports');
  await waitFor(`!!document.getElementById('reports-to-workspace')`, 'the empty list');
  await shot('en-reports-empty-1440');
  await measure('reports, none yet 1440');
  if (args['colleague-token-file']) {
    await publishDemoReports(base, token, readFileSync(args['colleague-token-file'], 'utf8').trim());
    const words = [];
    const collect = v => {
      if (typeof v === 'string') {
        if (/[\u3400-\u9fff]/.test(v)) words.push(v);
      } else if (v && typeof v === 'object') Object.values(v).forEach(collect);
    };
    collect(demoReports);
    collect(labelReport(null));
    collect(summaryReport);
    data = [...new Set([...data, ...words])].sort((a, b) => b.length - a.length);
    await click('#reports-refresh');
    await waitFor(`document.querySelectorAll('#reports-shelves .report-link').length===2`, 'the reports');
    await shot('en-reports-1440');
    await measure('reports 1440');
    for (const [i, report] of demoReports.entries()) {
      await nav('reports');
      await waitFor(`document.querySelectorAll('#reports-shelves .report-link').length===2`, 'the reports');
      await evalJs(
        `[...document.querySelectorAll('#reports-shelves .report-link')].find(a=>a.querySelector('b').textContent===${JSON.stringify(report.name)}).click()`
      );
      await waitFor(`!!document.getElementById('report-run')`, 'the report');
      await click('#report-run');
      await waitFor(`!!document.getElementById('report-table')`, 'the run', 40000);
      await waitFor(`!document.getElementById('report-run').disabled`, 'the page at rest', 40000);
      await sleep(200);
      await shot('en-report-' + (i + 1) + '-1440');
      await measure('report ' + (i + 1) + ' 1440');
      await viewport(390, 844, true);
      await sleep(300);
      await shot('en-report-' + (i + 1) + '-390');
      await measure('report ' + (i + 1) + ' 390');
      await viewport(1440, 900);
    }
    // S28-E: the dialog that schedules the report, and the list that names it.
    await click('#report-schedule');
    await waitFor(`!document.getElementById('sc-d-new').hidden`, 'the schedule dialog');
    await sleep(300);
    await shot('en-report-schedule-1440');
    await measure('the schedule of a report 1440');
    await viewport(390, 844, true);
    await sleep(300);
    await shot('en-report-schedule-390');
    await measure('the schedule of a report 390');
    await viewport(1440, 900);
    await click('#sc-create');
    await waitFor(`!!document.querySelector('#schedules-body a')`, 'the schedule in the list', 30000);
    await shot('en-schedules-report-1440');
    await measure('schedules with one of a report 1440');
    await evalJs(`document.querySelector('#schedules-body a').click()`);
    await waitFor(
      `!document.getElementById('page-reports').hidden&&!!document.getElementById('report-versions')`,
      'the report again'
    );
    // S28-D: the report's page for its designer, its history, the editor, and Explore data with the report's table.
    await click('#report-versions');
    await waitFor(`!document.getElementById('rp-d-versions').hidden`, 'the history');
    await shot('en-report-versions-1440');
    await measure('the history of a report 1440');
    await click('#rp-d-versions .dialog-footer button');
    await click('#report-edit');
    await waitFor(`!!document.getElementById('report-documents-read')`, 'the editor');
    await click('#report-documents-read');
    await waitFor(`!document.getElementById('report-documents-read')`, 'the templates asked');
    await evalJs(`document.getElementById('report-conditions').scrollIntoView()`);
    await shot('en-report-editor-1440');
    await measure('the editor of a report 1440');
    await viewport(390, 844, true);
    await sleep(300);
    await shot('en-report-editor-390');
    await measure('the editor of a report 390');
    await viewport(1440, 900);
    await click('#report-design-table');
    await waitFor(`!document.getElementById('report-table-bar').hidden`, 'Explore data');
    await sleep(300);
    await shot('en-report-table-1440');
    await measure("Explore data with a report's table 1440");
    await click('#report-table-drop');
    await waitFor(`!document.getElementById('reports-edit-view').hidden`, 'the editor again');
    await click('#report-leave');
    // S31-C: the datasets page: a dataset proposed from a view with every column's settings open, and its preview.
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
    await evalJs(
      `(()=>{for(const id of ['dataset-c5-more','dataset-c8-more'])document.getElementById(id).click();})()`
    );
    await click('#dataset-look');
    await waitFor(`!!document.getElementById('dataset-preview-table')`, 'the preview');
    await sleep(200);
    await shot('en-dataset-1440');
    await measure('a dataset 1440');
    await viewport(390, 844, true);
    await sleep(300);
    await shot('en-dataset-390');
    await measure('a dataset 390');
    await viewport(1440, 900);
    // L2: a label with its picture, the values it is printed with and the question before it is published.
    await nav('labels');
    await waitFor(`!!document.getElementById('labels-new')`, 'the labels');
    const label = readFileSync(new URL('../labels/testdata/shelf.json', import.meta.url), 'utf8');
    await evalJs(
      `(()=>{const t=new DataTransfer(),i=document.getElementById('labels-new-file');t.items.add(new File([${JSON.stringify(label)}],'label.json'));i.files=t.files;i.dispatchEvent(new Event('change',{bubbles:true}));})()`
    );
    await waitFor(`!!document.getElementById('label-image')`, 'the picture');
    await click('#label-save');
    await waitFor(
      `!!document.getElementById('label-publish')&&!document.getElementById('label-publish').disabled`,
      'the saved label'
    );
    await click('#label-publish');
    await sleep(200);
    await shot('en-label-1440');
    await measure('a label 1440');
    await viewport(390, 844, true);
    await sleep(300);
    await shot('en-label-390');
    await measure('a label 390');
    await viewport(1440, 900);
    // L4: the print of the label, before and after.
    await click('#label-confirm');
    await waitFor(`!!document.getElementById('label-print')`, 'the published label');
    await click('#label-print');
    await waitFor(
      `!!document.getElementById('lp-printer')&&!!document.getElementById('lp-image')`,
      'the print of the label'
    );
    await evalJs(
      `document.querySelectorAll('[id^="lp-value-"]').forEach(i=>{i.value=i.placeholder.replace(/^(例：|e\\.g\\. )/,'');i.dispatchEvent(new Event('input',{bubbles:true}));})`
    );
    await evalJs(
      `(()=>{const s=document.getElementById('lp-printer');s.value=[...s.options].find(o=>o.textContent==='一号门 Zebra').value;s.dispatchEvent(new Event('change',{bubbles:true}));})()`
    );
    await click('#lp-go');
    await waitFor(
      `/^Your 1 just now/.test(document.getElementById('lp-mine')?.textContent||'')`,
      'what became of the print'
    );
    await sleep(200);
    await shot('en-label-print-1440');
    await measure('the print of a label 1440');
    await viewport(390, 844, true);
    await sleep(300);
    await shot('en-label-print-390');
    await measure('the print of a label 390');
    await viewport(1440, 900);
    await click('#lp-look');
    await waitFor(`!!document.getElementById('label-edit')`, 'the design of the label');
    // L3: the canvas with a bar code selected, its condition, and the form of a field.
    await click('#label-edit');
    await waitFor(`/^Drawn by PHI/.test(document.getElementById('le-state')?.textContent||'')`, "PHI's picture");
    await click('#le-item-e2');
    await evalJs(`(()=>{const w=document.getElementById('le-when');if(!w.checked)w.click();})()`);
    await click('#le-field-new');
    await sleep(300);
    await shot('en-label-canvas-1440');
    await measure('the label canvas 1440');
    await viewport(390, 844, true);
    await sleep(300);
    await shot('en-label-canvas-390');
    await measure('the label canvas 390');
    await viewport(1440, 900);
    await click('#label-back');
    await waitFor(`!!document.getElementById('labels-discard')`, 'the unsaved work');
    await click('#labels-discard');
    await click('#labels-create');
    await waitFor(`!!document.getElementById('le-new-go')`, 'the questions about a new label');
    await sleep(200);
    await shot('en-label-new-1440');
    await measure('a new label 1440');
    await click('#le-new-cancel');
    // S30: the summaries of a run and the settings of one.
    await publishDemoReports(base, token, readFileSync(args['colleague-token-file'], 'utf8').trim(), [summaryReport]);
    await nav('reports');
    await click('#reports-refresh');
    const summed = `[...document.querySelectorAll('#reports-shelves .report-link')].find(a=>a.querySelector('b').textContent===${JSON.stringify(summaryReport.name)})`;
    await waitFor(`!!${summed}`, summaryReport.name);
    await evalJs(`location.hash=${summed}.getAttribute('href')`);
    await waitFor(`!!document.getElementById('report-run')`, 'the report of summaries');
    await click('#report-run');
    await waitFor(
      `document.querySelectorAll('#report-summaries .summary-table').length===3&&!document.getElementById('report-run').disabled`,
      'the summaries',
      60000
    );
    await click('#report-summary-0-turn');
    await evalJs(`document.getElementById('report-summaries').scrollIntoView({block:'start',behavior:'instant'})`);
    await shot('en-report-summary-1440');
    await measure('the summaries of a run 1440');
    await viewport(390, 844, true);
    await sleep(300);
    await shot('en-report-summary-390');
    await measure('the summaries of a run 390');
    await viewport(1440, 900);
    // S32-B: the documents of a run that may be printed, and the print in the task list.
    const labels = await publishLabelReport(base, token, readFileSync(args['colleague-token-file'], 'utf8').trim());
    await nav('reports');
    await evalJs(`location.hash='#reports/team/${labels.id}'`);
    await waitFor(`!!document.querySelector('[data-parameter="country"] select')`, 'the report of the labels');
    for (const [parameter, value] of [
      ['service', 'express'],
      ['country', 'CA'],
    ])
      await evalJs(
        `(()=>{const s=document.querySelector('[data-parameter="${parameter}"] select');s.value='${value}';s.dispatchEvent(new Event('change',{bubbles:true}));})()`
      );
    await click('#report-run');
    await waitFor(
      `!!document.getElementById('report-print-open-1')&&!document.getElementById('report-run').disabled`,
      'the offer to print',
      40000
    );
    await click('#report-print-open-1');
    await waitFor(`!!document.getElementById('report-print-go')`, 'the labels of the run', 60000);
    await evalJs(`document.getElementById('report-prints').scrollIntoView({block:'start',behavior:'instant'})`);
    await shot('en-report-print-1440');
    await measure('the labels of a run 1440');
    await viewport(390, 844, true);
    await sleep(300);
    await shot('en-report-print-390');
    await measure('the labels of a run 390');
    await viewport(1440, 900);
    await click('#report-print-go');
    await waitFor(`/is downloaded/.test(document.getElementById('report-note').textContent)`, 'the print', 60000);
    // The page of the tasks, by its address: the rail opens their panel.
    await evalJs(`location.hash='#tasks'`);
    await waitFor(
      `/^Print of 300/.test(document.querySelector('#tasks-body td').textContent)`,
      'the print in the tasks'
    );
    await shot('en-tasks-print-1440');
    await measure('the tasks with a print 1440');
    // S24-C: many documents issued at once, and one of them cancelled.
    const statement = await publishStatementTemplate(
      base,
      token,
      readFileSync(args['colleague-token-file'], 'utf8').trim()
    );
    data.push(statement.name);
    await evalJs(`location.hash='#issue'`);
    await waitFor(`!document.getElementById('page-issue').hidden`, 'the issue page');
    await waitFor(
      `!!document.querySelector('#issue-templates input[type=radio][data-space=team]')`,
      'the template',
      60000
    );
    await evalJs(`document.querySelector('#issue-templates input[type=radio][data-space=team]').click()`);
    await waitFor(`document.querySelectorAll('#issue-batch-list .print-item').length===3`, 'the documents', 30000);
    await evalJs(`document.getElementById('issue-batch').scrollIntoView({block:'center',behavior:'instant'})`);
    await shot('en-issue-batch-1440');
    await measure('the documents to issue 1440');
    await viewport(390, 844, true);
    await sleep(300);
    await shot('en-issue-batch-390');
    await measure('the documents to issue 390');
    await viewport(1440, 900);
    await evalJs(
      `document.querySelectorAll('#issue-batch-list input[type=checkbox]').forEach(i=>{if(!i.checked)i.click();})`
    );
    await click('#issue-batch-go');
    await waitFor(`!document.getElementById('sh-d-issue').hidden`, 'the confirmation');
    await measure('the confirmation of three documents 1440');
    await click('#issue-confirm');
    await waitFor(`/^3 issued/.test(document.getElementById('issue-batch-note').textContent)`, 'issued', 60000);
    await waitFor(`document.querySelectorAll('#issue-records-body button.danger').length===3`, 'the register', 30000);
    await evalJs(`document.querySelectorAll('#issue-records-body button.danger')[1].click()`);
    await waitFor(`!document.getElementById('sh-d-void').hidden`, 'the dialog of the cancellation');
    await shot('en-issue-void-1440');
    await measure('the cancellation of a document 1440');
    await viewport(390, 844, true);
    await sleep(300);
    await shot('en-issue-void-390');
    await measure('the cancellation of a document 390');
    await viewport(1440, 900);
    await evalJs(`document.getElementById('issue-void-reason').value='Returned by the customer'`);
    await click('#issue-void-confirm');
    await waitFor(
      `/Cancelled/.test(document.getElementById('issue-records-body').textContent)`,
      'the register says so',
      30000
    );
    await shot('en-issue-voided-1440');
    await measure('the register with a cancelled document 1440');
    await viewport(390, 844, true);
    await sleep(300);
    await shot('en-issue-voided-390');
    await measure('the register with a cancelled document 390');
    await viewport(1440, 900);
  }
  await viewport(390, 844, true);
  for (const p of ['reports', 'workspace', 'boards', 'dashboard', 'documents', 'library', 'system']) {
    await nav(p);
    await shot('en-' + p + '-390');
    await measure(p + ' 390');
  }
  // Back to Chinese by the switch: the page is Chinese again and the stored choice is gone.
  await viewport(1440, 900);
  await click('.console-header .lang-switch [data-lang="zh"]');
  await sleep(300);
  const back = await evalJs(
    `({lang:document.documentElement.lang,title:document.title,stored:localStorage.getItem('reporting-console-lang'),label:document.querySelector('[data-page="workspace"]').getAttribute('aria-label')})`
  );
  check(
    '中文 brings the Chinese back and removes the stored choice',
    back.lang === 'zh-CN' && back.stored === null && back.label === '自助查询',
    back
  );
  await shot('zh-after-switch-1440');
}

let failed = false;
try {
  await main();
} catch (e) {
  failed = true;
  console.error('ABORT', e.message);
  checks.push({name: 'run', ok: false, detail: e.message});
  // Whatever happened, the profile keeps no English choice for the next run.
  await evalJs(`localStorage.removeItem('reporting-console-lang')`).catch(() => {});
}
writeFileSync(join(outDir, 'report.json'), JSON.stringify({checks, evidence}, null, 2));
const bad = checks.filter(c => !c.ok).length;
console.log(`${checks.length - bad}/${checks.length} checks passed`);
if (page) page.close();
process.exit(failed || bad ? 1 : 0);
