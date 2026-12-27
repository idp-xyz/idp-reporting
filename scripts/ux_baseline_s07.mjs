// UX task baseline for S07 (docs/ADR_0009_SHELL_CONTINUITY.md, docs/UX_BASELINE_S07.md): nine tasks a person does in the console, driven with real
// mouse and keyboard input over the Chrome DevTools Protocol, counting what the person pays for each: clicks, texts typed, page switches (a
// section shown in place of another), shell changes (the chrome around the page replaced: console shell ↔ document studio ↔ template centre ↔
// dashboard studio), dialogs opened and dead ends (the page telling the person to go somewhere else first). The same script runs before and after a
// change; the numbers go side by side into docs/UX_BASELINE_S07.md. It judges nothing else: not looks, not speed.
// Not part of `npm test`; CI runs it through scripts/ci_browser_evidence.sh (job "browser") and holds its totals. By hand it needs a running reporting-demo (dashboard and template directories, the PDF flags are not needed) and a
// Chrome started with --headless=new --remote-debugging-port=<cdp> --user-data-dir=<empty temp dir> --no-proxy-server.
// Safety: --base must be loopback because the bearer token is typed into the page. The script writes one JSON file (--out) and nothing else.
// S12-D: --tasks team runs instead the three tasks of ADR 0018's team space, which need two people of one tenant: the demo started with
// REPORTING_DEMO_COLLEAGUE_TOKEN, whose token --colleague-token-file names (docs/UX_BASELINE_S07.md, "团队任务"). Its totals are held apart.
// Usage: node scripts/ux_baseline_s07.mjs --out FILE.json --token-file FILE --label before|after [--base http://127.0.0.1:PORT] [--cdp PORT]
//   [--tasks core|team|reader|modeler|files|large|summary|print|issue|fill --colleague-token-file FILE [--reader-token-file FILE]]
// S23-B adds T11 to the core set (选列、设置格式和小计、保存、导出 Excel) after S20-B's T9; T10 is reserved, so the names skip.
// S25-C adds T12 (打开定时报表的一次运行 → 下载它的文件). Its schedule is made by the script over the API before the task, not by the person: the
// demo runs it at the next whole minute. The demo must have its schedules on and vouch for the scope of its reads (-scope-lifetime 24h), as
// scripts/ci_browser_evidence.sh starts it: T12 fails when the run's file says no time or one within the ten minutes its read lasts.
// S26-C adds T13 (按数据集的时区找出某个时刻之后的行), on the demo's transit-contract-demo.
// S28-C: --tasks reader runs the acceptance task of M1 (ADR 0031): somebody who holds the viewer role alone (REPORTING_DEMO_READER_TOKEN,
// --reader-token-file) signs in, opens a published report by its name, changes a condition, runs it and takes the workbook. The reports are
// made over the API before the task (scripts/demo_reports.mjs). Its totals are held apart, like the team's.
// S28-E adds R2 to it: the same person has the report run by itself and opens what the run left. The demo must run its schedules (-schedule-interval 1s).
// S31-C: --tasks modeler runs the acceptance task of M2 (ADR 0032): a modeler makes a dataset over a view of a business database (D1), a second one
// publishes it (D2), a designer makes a report of it that a colleague publishes (D3), and a reader opens that and sees their own warehouse (D4),
// with no code written anywhere. The demo must read the database itself (-direct FILE, on what scripts/demo_warehouse.sql makes).
// S31-F: --tasks files does the same for data that no system holds (ADR 0012): a modeler pastes a table (F1), a second one confirms it and makes a
// dataset over it (F2), the first publishes that and reads it in the workbench (F3). The demo must run with -files.
// S29-D: --tasks large runs the acceptance task of M3 (ADR 0033): somebody who holds the viewer role alone opens a published detail report whose
// result has more than a thousand rows, goes to a page in the middle and to the last one, and takes the whole workbook (L1), whose every row and
// total is held to what the source made. The demo must run with -lines 23456.
// S30-D: --tasks summary runs the acceptance task of M5 (ADR 0036): the same person opens a report of the same many lines, reads them added up by
// service and country with subtotals, turns that into a cross-tab by week and takes the workbook (S1), whose every sum is held to what this
// script adds up itself. The demo must run with -lines 23456.
// S32-B: --tasks print runs the acceptance task of M4's printing (ADR 0034): the same person opens a report of three hundred lines that wait for
// a label, takes one out of the choice and gets the others as one PDF, a page each (P1). The demo must run with -lines 6300 and the PDF flags.
// S24-C: --tasks issue runs the other half of M4's acceptance (ADR 0025): an issuer issues the three documents of a snapshot at once, each under its
// own number (B1), and cancels one of them with a reason (B2). The demo must run with the PDF flags.
// ADR 0041: --tasks fill does without any data: a designer makes a template with fields of its own, publishes it, fills one in and takes the PDF
// (W1); a person who may only read makes two documents of rows copied from a spreadsheet, of a template of the company's (W2). The demo must run
// with the PDF flags.
import {readFileSync, writeFileSync, mkdirSync} from 'node:fs';
import {parseArgs} from 'node:util';
import {dirname} from 'node:path';
import {inflateRawSync} from 'node:zlib';
import {
  demoReports,
  largeReport,
  publishDemoReports,
  publishLabelReport,
  publishStatementTemplate,
  summaryReport,
} from './demo_reports.mjs';

const usage = why => {
  console.error(
    why +
      '\nusage: --out FILE.json --token-file FILE --label TEXT [--base http://127.0.0.1:PORT] [--cdp PORT] [--tasks core|team|reader|modeler|files|large|summary|print|issue|fill --colleague-token-file FILE [--reader-token-file FILE]]'
  );
  process.exit(2);
};
let args;
try {
  ({values: args} = parseArgs({
    options: {
      out: {type: 'string'},
      'token-file': {type: 'string'},
      label: {type: 'string'},
      base: {type: 'string'},
      cdp: {type: 'string'},
      tasks: {type: 'string'},
      'colleague-token-file': {type: 'string'},
      'reader-token-file': {type: 'string'},
    },
    strict: true,
  }));
} catch (e) {
  usage(e.message);
}
if (!args.out || !args['token-file'] || !args.label) usage('--out, --token-file and --label are required');
const base = args.base || 'http://127.0.0.1:7811',
  cdp = args.cdp || '9347';
let baseUrl;
try {
  baseUrl = new URL(base);
} catch {
  usage('--base is not a valid URL');
}
if (baseUrl.protocol !== 'http:' || !['127.0.0.1', 'localhost', '[::1]'].includes(baseUrl.hostname))
  usage('--base must be an http loopback address');
const set = args.tasks || 'core';
if (!['core', 'team', 'reader', 'modeler', 'files', 'large', 'summary', 'print', 'issue', 'fill'].includes(set))
  usage('--tasks is core, team, reader, modeler, files, large, summary, print, issue or fill');
if ((set !== 'core') !== !!args['colleague-token-file'])
  usage('--colleague-token-file goes with every --tasks but core, and only with them');
const reads = ['reader', 'modeler', 'large', 'summary', 'print', 'fill'].includes(set);
if (reads !== !!args['reader-token-file'])
  usage('--reader-token-file goes with --tasks reader, modeler, large, summary, print and fill, and only with them');
const token = readFileSync(args['token-file'], 'utf8').trim();
const colleagueToken = set !== 'core' ? readFileSync(args['colleague-token-file'], 'utf8').trim() : '';
const readerToken = reads ? readFileSync(args['reader-token-file'], 'utf8').trim() : '';
const sleep = ms => new Promise(r => setTimeout(r, ms));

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
const waitFor = async (expr, label, limit = 30000) => {
  const end = Date.now() + limit;
  while (Date.now() < end) {
    if (await evalJs(`Boolean(${expr})`).catch(() => false)) return;
    await sleep(80);
  }
  throw new Error('timeout waiting for: ' + label);
};
const mouse = (type, x, y) =>
  send('Input.dispatchMouseEvent', {
    type,
    x,
    y,
    button: type === 'mouseMoved' ? 'none' : 'left',
    buttons: type === 'mouseReleased' || type === 'mouseMoved' ? 0 : 1,
    clickCount: type === 'mouseMoved' ? 0 : 1,
  });
const q = sel => `document.querySelector(${JSON.stringify(sel)})`;
const btnIn = (scope, text) =>
  `[...document.querySelectorAll(${JSON.stringify(scope + ' button')})].find(b=>!b.disabled&&b.getAttribute('aria-disabled')!=='true'&&(b.getAttribute('aria-label')||b.textContent).trim().startsWith(${JSON.stringify(text)})&&b.getBoundingClientRect().width>0)`;

// ---- the meter: what the page shows changing, and what the person does ------------------------------------------------------------------
const METER = `(()=>{if(window.__ux)return;const u=window.__ux={pages:0,shells:0,dialogs:0,deadEnds:0,log:[]};
// A shell is the chrome around the page: the console header while it is on screen (on every page since S07-F), else the full-screen box that replaced it.
const shellOf=()=>{const h=document.querySelector('.console-header');if(h&&getComputedStyle(h).display!=='none')return 'console';return ['studio-on','library-on','board-on'].find(c=>document.body.classList.contains(c))||'console';};
const pageOf=()=>[...document.querySelectorAll('section.page')].find(s=>!s.hidden)?.id||'';
let page=pageOf(),shell=shellOf();
const dialogsNow=()=>[...document.querySelectorAll('[role=dialog]')].filter(d=>{const r=d.getBoundingClientRect();return r.width>0&&r.height>0&&!d.closest('[hidden]')&&!d.closest('.overlay:not(.open):not(#page-dashboard .overlay)')&&!d.closest('#connection-overlay');}).length;
let dialogs=dialogsNow();
const tick=()=>{const p=pageOf(),s=shellOf();if(p!==page){u.pages++;u.log.push('page '+page+' → '+p);page=p;}if(s!==shell){u.shells++;u.log.push('shell '+shell+' → '+s);shell=s;}const d=dialogsNow();if(d>dialogs){u.dialogs+=d-dialogs;u.log.push('dialog +'+(d-dialogs));}dialogs=d;};
new MutationObserver(tick).observe(document.body,{attributes:true,subtree:true,attributeFilter:['hidden','class'],childList:true});
u.deadEnd=()=>{u.deadEnds++;};})()`;
const meter = async () => {
  await evalJs(METER);
};
const read = () => evalJs(`JSON.stringify(window.__ux)`).then(JSON.parse);

let clicks = 0,
  texts = 0;
const clickExpr = async (expr, label) => {
  const at = await evalJs(
    `(()=>{const e=${expr};if(!e)return null;e.scrollIntoView({block:'center',inline:'nearest'});const b=e.getBoundingClientRect();return [b.left+b.width/2,b.top+b.height/2];})()`
  );
  if (!at) throw new Error('nothing to click: ' + (label || expr));
  clicks++;
  await mouse('mouseMoved', at[0], at[1]);
  await mouse('mousePressed', at[0], at[1]);
  await mouse('mouseReleased', at[0], at[1]);
  await sleep(120);
};
const click = sel => clickExpr(q(sel), sel);
const clickBtn = (scope, text) => clickExpr(btnIn(scope, text), scope + ' ' + text);
const typeInto = async (sel, text) => {
  await click(sel);
  clicks--;
  texts++;
  await evalJs(`${q(sel)}.select()`);
  await send('Input.insertText', {text});
  await sleep(120);
};
// S23-B: a choice in a list box is one click (the person opens the list and picks an entry; the pick is the change event, as T7 chooses its
// dataset): the script pays the click and then sets the value.
const choose = async (expr, value, label) => {
  await clickExpr(expr, label);
  await evalJs(
    `(()=>{const s=${expr};s.value=${JSON.stringify(value)};s.dispatchEvent(new Event('change',{bubbles:true}));})()`
  );
  await sleep(120);
};
const idle = () => waitFor(`!document.getElementById('preview').disabled`, 'idle', 60000);
// S09-D (ADR 0015 decision 4): the company scope. With the source's directory (the demo lists 演示公司 since S19-B) the field is a picker of
// the companies by name: the one company the demo lists is chosen already, so the person has nothing to do here; a listed company not yet
// chosen is one click on its name; without the directory the field is the text field of ids, one typed text, as before S09-D. The task
// pays what the page asks, as everywhere in this script.
async function chooseCompany() {
  const state = await evalJs(
    `(()=>{const p=document.getElementById('query-companies-picker');if(!p||p.hidden)return document.getElementById('query-companies').value?'typed':'text';const boxes=[...p.querySelectorAll('input[type=checkbox]')];return boxes.some(b=>b.checked)?'chosen':boxes.length?'listed':'none';})()`
  );
  if (state === 'chosen' || state === 'typed') return;
  if (state === 'listed') {
    await clickExpr(
      `[...document.querySelectorAll('#query-companies-picker .company-option label')].find(l=>l.textContent.includes('company_demo'))`,
      '演示公司'
    );
    return;
  }
  await typeInto('#query-companies', 'company_demo');
}

const tasks = [];
async function task(name, fn) {
  const before = await read();
  const c0 = clicks,
    t0 = texts;
  const started = Date.now();
  try {
    await fn();
  } catch (e) {
    tasks.push({name, error: String(e.message)});
    console.log('TASK', name, 'FAILED', e.message);
    return;
  }
  const after = await read();
  const row = {
    name,
    clicks: clicks - c0,
    texts: texts - t0,
    pages: after.pages - before.pages,
    shells: after.shells - before.shells,
    dialogs: after.dialogs - before.dialogs,
    deadEnds: after.deadEnds - before.deadEnds,
    seconds: Math.round((Date.now() - started) / 100) / 10,
    log: after.log.slice(before.log.length),
  };
  tasks.push(row);
  console.log('TASK', name, JSON.stringify({...row, log: undefined}));
}
async function signIn(with_ = token) {
  await typeInto('#access-token', with_);
  await clickBtn('.connection-card', '登录');
  await waitFor(
    `document.getElementById('connection-overlay').hidden&&document.getElementById('query-dataset').options.length>0`,
    'signed in'
  );
  await sleep(300);
}
async function openPage(name) {
  // A person does not click their way to the page they are on (S07-H, ADR 0011 decision 7).
  if (await evalJs(`(()=>{const p=document.getElementById('page-${name}');return !!p&&!p.hidden;})()`)) return;
  // The way a person gets to a page from wherever they are: the navigation if it is on screen (the rail of S07-A, or the console's column), else the way out the current shell offers.
  const onScreen = await evalJs(
    `(()=>{const b=document.querySelector('[data-page="${name}"]');if(!b)return false;const r=b.getBoundingClientRect();if(r.width===0)return false;const at=document.elementFromPoint(r.left+r.width/2,r.top+r.height/2);return !!at&&(at===b||b.contains(at));})()`
  );
  if (onScreen) {
    await click(`[data-page="${name}"]`);
    await waitFor(`!document.getElementById('page-${name}').hidden`, 'page ' + name);
    await sleep(250);
    return;
  }
  // S07-B: the tasks are a panel over the current page when the rail offers one.
  if (name === 'tasks' && (await evalJs(`!!document.querySelector('[data-panel="tasks"]')`))) {
    await click('[data-panel="tasks"]');
    await waitFor(`!document.getElementById('sh-d-tasks').hidden`, 'the tasks panel');
    await sleep(250);
    return;
  }
  const shell = await evalJs(
    `['studio-on','library-on','board-on'].find(c=>document.body.classList.contains(c))||'console'`
  );
  if (shell === 'board-on') await click('#bd-wordmark');
  else if (shell === 'studio-on') {
    await click('#st-wordmark');
    await waitFor(`!document.getElementById('page-library').hidden`, 'centre');
    await sleep(300);
    await clickBtn('#page-library .library-header', '数据中心');
  } else if (shell === 'library-on') await clickBtn('#page-library .library-header', '数据中心');
  if (name !== 'catalog' || shell === 'console') await click(`[data-page="${name}"]`);
  await waitFor(`!document.getElementById('page-${name}').hidden`, 'page ' + name);
  await sleep(250);
}

// The schedule T12 opens: the receivables' report as a daily workbook, due at the next whole minute that is at least five seconds away.
const reportName = '应收日报';
const api = async (method, path, body, as = token) => {
  const response = await fetch(base + '/api/reporting/v1' + path, {
    method,
    headers: {
      Authorization: 'Bearer ' + as,
      ...(body ? {'Content-Type': 'application/json', 'Idempotency-Key': 'baseline-schedule'} : {}),
    },
    body: body && JSON.stringify(body),
  });
  if (!response.ok) throw new Error(method + ' ' + path + ': ' + response.status + ' ' + (await response.text()));
  return response.json();
};
const makeSchedule = () =>
  api('POST', '/schedules', {
    name: reportName,
    export_format: 'xlsx',
    as_of: 'previous_day',
    recurrence: {
      frequency: 'daily',
      at: new Date(Date.now() + 65000).toISOString().slice(11, 16),
      timezone: 'UTC',
    },
    query: {
      schema_version: '1.0',
      integration_id: 'brant-contract-demo',
      dataset: {id: 'receivables.aging', version: '1.0.0'},
      company_ids: ['company_demo'],
      metrics: [{id: 'ar.open_balance', version: '1.0.0'}],
      dimensions: ['customer.id', 'aging.bucket'],
      filters: [],
      sort: [],
      as_of: '2026-10-26',
      timezone: 'Asia/Shanghai',
      currency_policy: {id: 'ledger_base', version: '1.0.0'},
      page: {limit: 50},
    },
  });
async function finishedRun(id, as = token) {
  for (const started = Date.now(); Date.now() - started < 150000; await sleep(1000)) {
    const [run] = await api('GET', '/schedules/' + id + '/runs?limit=1', undefined, as);
    if (run?.state === 'succeeded') return run;
    if (run && !['due', 'snapshot', 'export'].includes(run.state))
      throw new Error('the scheduled run ended ' + run.state + ' ' + (run.error_code || ''));
  }
  throw new Error('the scheduled run did not finish');
}

async function coreTasks() {
  // T1 · 登录到第一眼数据：sign in, reach the workbench, scope the query, preview it (the export is T9's; it was in T1 until S12-D).
  await task('T1 登录 → 自助查询 → 快速预览', async () => {
    await signIn();
    await previewData();
  });

  // T2 · 发布一个看板, starting from a signed-in console with no query made yet (a fresh session): the dashboard first, as a person would.
  await task('T2 从空会话发布一个带指标卡的看板', async () => {
    await clickBtn('.console-header', '退出');
    await waitFor(`!document.getElementById('connection-overlay').hidden`, 'signed out');
    await signIn();
    // ADR 0037: the boards have a list; a new one is named, given its data and opened with it.
    await openPage('boards');
    await clickBtn('#page-boards', '新建看板');
    await waitFor(`!!document.querySelector('#boards-dataset option[value]')`, 'the datasets', 30000);
    await typeInto('#boards-name', '基线看板');
    await click('#boards-create');
    await waitFor(`!document.getElementById('page-dashboard').hidden`, 'the board', 60000);
    await idle();
    await clickBtn('#bd-sidebar', '添加指标卡');
    // Publishing: a person presses 发布. Before S07-B the studio refused unsaved work (a dead end: save first, then 发布 again); after, the confirmation offers 保存并发布.
    await clickBtn('#bd-studio .topbar', '发布');
    await sleep(400);
    if (await evalJs(`document.getElementById('bd-d-publish').hidden`)) {
      await evalJs(`window.__ux.deadEnd()`);
      await clickBtn('#bd-studio .topbar', '保存');
      await waitFor(`document.getElementById('bd-state').textContent==='已保存 v1'`, 'saved', 30000);
      await idle();
      await clickBtn('#bd-studio .topbar', '发布');
      await waitFor(`!document.getElementById('bd-d-publish').hidden`, 'confirmation', 30000);
      await clickBtn('#bd-d-publish', '确认发布');
    } else await clickBtn('#bd-d-publish', '保存并发布');
    await waitFor(`document.getElementById('bd-state').textContent==='已发布 v1'`, 'published', 30000);
    await idle();
  });

  // T3 · 把一个样例变成自己的模板并发布, from the template centre, with the session's data already queried (a preview, not a snapshot).
  await task('T3 从单据模板复制样例 → 设计器 → 保存 → 发布', async () => {
    await openPage('library');
    await waitFor(`document.querySelectorAll('#page-library .sample-card').length>=37`, 'centre', 30000);
    await sleep(300);
    await clickExpr(
      `[...document.querySelectorAll('#page-library .sample-card button')].find(b=>(b.getAttribute('aria-label')||'').startsWith('复制示例')&&b.getAttribute('aria-disabled')!=='true')`,
      '复制示例'
    );
    await waitFor(`${q('#page-library .overlay.open tbody tr')}`, 'mapping');
    await sleep(250);
    await typeInto('#page-library .overlay.open input[type=text]', '基线复制件');
    await clickBtn('#page-library .overlay.open', '复制并打开');
    await waitFor(
      `!document.getElementById('page-documents').hidden&&document.getElementById('doc-server-status').textContent.includes('正在编辑模板 ')`,
      'studio',
      60000
    );
    await idle();
    await sleep(400);
    await clickBtn('#page-documents .topbar', '发布');
    await waitFor(`${q('#st-d-publish.open')}`, 'publish confirm', 30000);
    await sleep(200);
    await clickBtn('#st-d-publish', '确认发布');
    await waitFor(`document.getElementById('st-state').textContent.startsWith('已发布')`, 'published', 60000);
    await idle();
  });

  // T4 · 冻结一个快照，再从任务与下载找到它并查看它的结果.
  await task('T4 冻结快照 → 任务与下载 → 查看结果', async () => {
    await openPage('workspace');
    await clickBtn('#page-workspace', '查询');
    await waitFor(
      `document.getElementById('result-kind').textContent==='已取数'&&!document.getElementById('export').disabled`,
      'snapshot',
      60000
    );
    await openPage('tasks');
    await clickBtn('#tasks-body', '查看结果');
    await waitFor(
      `!document.getElementById('page-workspace').hidden&&document.getElementById('result-kind').textContent==='已取数'`,
      'result',
      60000
    );
    await idle();
  });

  // Not a task: T12's schedule is made here, after the last task that reads the task list, so that its run is over by the time T12 needs it.
  const schedule = await makeSchedule();

  // T5 · 三个设计面之间来回：模板设计器 → 看板 → 单据模板 → 模板设计器.
  await task('T5 模板设计器 → 看板 → 单据模板 → 模板设计器', async () => {
    await openPage('documents');
    await sleep(300);
    await openPage('boards');
    await sleep(300);
    await openPage('library');
    await waitFor(`document.querySelectorAll('#page-library .sample-card').length>=37`, 'centre', 30000);
    await sleep(300);
    await openPage('documents');
    await sleep(300);
  });

  // T6 · 自助查询里调整一列、保存并发布表格样式 (ADR 0011), on the result T4 left on the workbench. Publishing as in T2: a person presses 发布 first.
  // Before S07-G the layout designer refuses twice (nothing saved yet, then the release state not read): each refusal is a dead end, and the person
  // does the step it asks for and presses 发布 again. After S07-G 发布 opens a confirmation offering 保存并发布 (or 确认发布), and the script presses it.
  await task('T6 自助查询：调整一列 → 保存 → 发布表格样式', async () => {
    await openPage('workspace');
    if (await evalJs(`document.getElementById('result-table-wrap').hidden`))
      throw new Error('no result on the workbench for the layout designer');
    if (!(await evalJs(`document.getElementById('report-designer').open`))) await click('#report-designer > summary');
    await waitFor(`document.querySelectorAll('#designer-columns .designer-row').length>=2`, 'the designer columns');
    await clickExpr(
      `[...document.querySelectorAll('#designer-columns .designer-row')][1]?.querySelector('button')`,
      '上移'
    );
    await waitFor(
      `document.getElementById('layout-status').textContent.startsWith('表格样式已应用')`,
      'the column moved'
    );
    const published = `document.getElementById('layout-state').textContent.startsWith('已发布 v')`;
    const confirm = `(${btnIn('[role=dialog]', '保存并发布')}||${btnIn('[role=dialog]', '确认发布')})`;
    for (let refusals = 0; ; refusals++) {
      await clickBtn('#report-designer', '发布');
      await sleep(400);
      await idle();
      if (await evalJs(`!!${confirm}`)) {
        await clickExpr(confirm, '保存并发布 / 确认发布');
        await waitFor(published, 'published', 30000);
        await idle();
        break;
      }
      if (await evalJs(published)) break;
      await evalJs(`window.__ux.deadEnd()`);
      if (refusals >= 2)
        throw new Error(
          '发布 refused three times: ' + (await evalJs(`document.getElementById('layout-status').textContent`))
        );
      if (!(await evalJs(`document.getElementById('layout-server-status').textContent.startsWith('已保存 ')`))) {
        await clickBtn('#report-designer', '保存服务器版本');
        await waitFor(
          `document.getElementById('layout-server-status').textContent.startsWith('已保存 ')`,
          'saved',
          30000
        );
        await idle();
      } else {
        await clickBtn('#report-designer', '读取发布状态');
        await waitFor(
          `document.getElementById('layout-release-info').textContent.includes('发布修订')`,
          'the release state',
          30000
        );
        await idle();
      }
    }
  });

  // T7 · 查看一个数据集的字段与币种，再用它查询预览 (ADR 0011 decision 7). The person reads the columns, their types and currencies where the console
  // shows them, then queries that dataset. Until S07-H that was the data centre and its 打开自助查询; then the data drawer; since ADR 0037 the page
  // of the query says it itself, under 关于这个数据集.
  await task('T7 查看数据集的字段与币种 → 用它查询预览', async () => {
    await openPage('workspace');
    if (await evalJs(`document.getElementById('query-dataset').value!=='receivables.aging@1.0.0'`)) {
      await click('#query-dataset');
      await evalJs(
        `(()=>{const s=document.getElementById('query-dataset');s.value='receivables.aging@1.0.0';s.dispatchEvent(new Event('change',{bubbles:true}));})()`
      );
    }
    await click('#page-workspace .query-facts > summary');
    await waitFor(
      `[...document.querySelectorAll('#sh-fields .column-line code')].some(c=>c.offsetParent&&c.textContent.includes('CNY'))`,
      'the columns with their currency'
    );
    await chooseCompany();
    await clickBtn('#page-workspace', '快速预览');
    await waitFor(
      `document.getElementById('result-kind').textContent==='快速预览'&&!document.getElementById('result-table-wrap').hidden&&!document.getElementById('preview').disabled`,
      'preview',
      60000
    );
    await idle();
  });

  // T8 · 用已发布模板出具一份正式文件并下载 (ADR 0014 decision 12). T7 left a preview on the workbench, so the person freezes a snapshot first, then
  // issues from a published template. Before S09-G the way runs through the design tool: the centre, 编辑 on the template, 检查与发布, 正式出具,
  // 正式出具 — which is refused until 打开已发布模板 was pressed in 版本 (a dead end), then 正式出具 again. After S09-G the rail has 出具: the page lists
  // the published templates of both spaces (one's own and the team's, S12-C), the person picks the template, presses 正式出具 and confirms.
  await task('T8 冻结快照 → 用已发布模板出具 → 下载', async () => {
    // The precondition, not a step of the task: a published 1.x template of the current dataset that the source product issues (the sample T3
    // copied is a banded 2.0 template whose values the renderer refuses to print). It is made through the API with the session's token, as
    // scripts/manual_screens.mjs seeds the manual's templates; no click is counted for it.
    const api = (method, path, body, idempotent) =>
      evalJs(
        `(async()=>{const r=await fetch('/api/reporting/v1'+${JSON.stringify(path)},{method:${JSON.stringify(method)},headers:{Authorization:'Bearer '+${JSON.stringify(token)},'Content-Type':'application/json'${idempotent ? `,'Idempotency-Key':crypto.randomUUID()` : ''}},body:${body === undefined ? 'undefined' : JSON.stringify(JSON.stringify(body))}});const t=await r.text();return {status:r.status,body:t?JSON.parse(t):null};})()`
      );
    const must = (r, what) => {
      if (r.status < 200 || r.status >= 300)
        throw new Error(`${what}: ${r.status} ${JSON.stringify(r.body).slice(0, 200)}`);
      return r.body;
    };
    const binding = await evalJs(
      `(()=>{const s=document.getElementById('query-dataset').value.split('@');return {integration_id:document.getElementById('query-product').value,dataset:{id:s[0],version:s[1]}};})()`
    );
    const config = {
      schema_version: '1.0',
      kind: 'document',
      name: '基线出具模板',
      binding,
      elements: [
        {
          id: 'n1',
          source: 'literal',
          field: '',
          text: '基线出具模板',
          x: 10,
          y: 25,
          width: 190,
          height: 12,
          font_size: 18,
          align: 'left',
        },
      ],
    };
    const t = must(await api('POST', '/document-templates', {id: '', expected_version: 0, config}), 'the template');
    must(
      await api('POST', `/document-templates/${t.id}/release`, {action: 'publish', version: 1, expected_revision: 0}),
      'its publication'
    );
    // ADR 0037: the page of official documents takes the data itself. The person picks the document, ticks the one to issue and confirms.
    await openPage('issue');
    await waitFor(`${q('#issue-templates input[type=radio]')}`, 'the published templates', 30000);
    await clickExpr(
      `[...document.querySelectorAll('#issue-templates label')].find(l=>l.textContent.includes('基线出具模板'))`,
      '基线出具模板'
    );
    await waitFor(`!!document.querySelector('#issue-batch-list input[type=checkbox]')`, 'what can be issued', 60000);
    await idle();
    await click('#issue-batch-list input[type=checkbox]');
    await waitFor(`!document.getElementById('issue-batch-go').disabled`, 'one is ticked', 30000);
    await click('#issue-batch-go');
    await waitFor(`!document.getElementById('sh-d-issue').hidden`, 'the confirmation');
    await clickBtn('#sh-d-issue', '确认出具');
    await waitFor(`/已出具.*No\\. /.test(document.getElementById('issue-batch-note').textContent)`, 'issued', 90000);
    await idle();
  });

  // T9 · 筛选后冻结并导出 (S20-B, ADR 0023 decision 5): narrow the dataset by a filter it publishes, order it, freeze exactly that and
  // export the workbook — what a person did in Excel, after exporting the whole dataset, before the catalogue could publish filters.
  // From wherever T8 left the person: 自助查询; 添加筛选 账龄区间, 属于, 1_30; 添加排序 应收余额, 降序; 查询; 导出 Excel, all on one page. A console whose query panel has no filters (before S20-B) cannot do it at all:
  // the task says so before it clicks anything, and a task that failed is not in the totals.
  await task('T9 筛选后冻结并导出', async () => {
    if (!(await evalJs(`!!document.getElementById('query-filter-add')`)))
      throw new Error('not possible: the query panel has no filters and no sort (before S20-B)');
    const offer = (line, field) =>
      `[...document.querySelectorAll('#${line} button')].find(b=>b.dataset.field===${JSON.stringify(field)}&&!b.disabled)`;
    const choice = (list, field, value) =>
      `[...document.querySelectorAll('#${list} .narrow-row')].find(r=>r.dataset.field===${JSON.stringify(field)})?.querySelector('input[value=${JSON.stringify(value)}]')?.closest('label')`;
    await openPage('workspace');
    await waitFor(`!!${offer('query-filter-add', 'aging.bucket')}`, 'the filters the dataset publishes');
    await clickExpr(offer('query-filter-add', 'aging.bucket'), '添加筛选：账龄区间');
    await clickExpr(choice('query-filter-rows', 'aging.bucket', 'in'), '属于');
    await clickExpr(choice('query-filter-rows', 'aging.bucket', '1_30'), '1_30');
    await clickExpr(offer('query-sort-add', 'ar.open_balance'), '添加排序：应收余额');
    await clickExpr(choice('query-sort-rows', 'ar.open_balance', 'desc'), '降序');
    await waitFor(`!document.getElementById('snapshot').disabled`, 'the narrowed query can be frozen');
    await clickBtn('#page-workspace', '查询');
    await waitFor(
      `document.getElementById('result-kind').textContent==='已取数'&&!document.getElementById('export').disabled`,
      'the narrowed snapshot',
      60000
    );
    // The snapshot is the narrowed one: the one row of the 1_30 bucket, and the chip says the scope.
    const frozen = await evalJs(
      `({rows:document.querySelectorAll('#result-table tbody tr').length,chip:document.getElementById('sh-data-text').textContent})`
    );
    if (frozen.rows !== 1 || !frozen.chip.endsWith(' · 1 个筛选 · 按应收余额降序'))
      throw new Error('the snapshot is not the narrowed one: ' + JSON.stringify(frozen));
    await clickBtn('#page-workspace', '导出 Excel');
    await waitFor(
      `document.getElementById('notice').textContent.includes('Excel 已开始下载')`,
      'the workbook of the narrowed snapshot',
      90000
    );
    await idle();
  });

  // T11 · 选列、设置格式和小计、保存、导出 Excel (S23-B, ADR 0024 decision 5), on the frozen snapshot the person has (T9's narrowed one, on the
  // workbench where T9 ended; a snapshot is frozen first if there is none): the person opens the layout designer if it is closed, hides a
  // column, puts negative amounts in parentheses, asks for subtotals by customer, saves the layout and exports the workbook, which prints it (the
  // export button sends the saved layout; a saved and unchanged layout asks nothing more; the file says the layout and the snapshot's scope).
  // The task cannot run before S23-B: the designer had no format and no subtotal control. T10 is reserved.
  await task('T11 选列、设置格式和小计、保存、导出 Excel', async () => {
    await openPage('workspace');
    if (await evalJs(`document.getElementById('result-kind').textContent!=='已取数'`)) {
      await clickBtn('#page-workspace', '查询');
      await waitFor(
        `document.getElementById('result-kind').textContent==='已取数'&&!document.getElementById('export').disabled`,
        'snapshot',
        60000
      );
    }
    if (!(await evalJs(`document.getElementById('report-designer').open`))) await click('#report-designer > summary');
    const row = label =>
      `[...document.querySelectorAll('#designer-columns .designer-row')].find(r=>r.querySelector('label')?.textContent===${JSON.stringify(label)})`;
    await waitFor(
      `${row('应收余额')}?.querySelector('.designer-format select')&&${q('#layout-subtotals option[value="customer.id"]')}`,
      'the designer with its format and subtotal controls'
    );
    await clickExpr(`${row('账龄区间')}?.querySelector('input[type=checkbox]')`, '显示 账龄区间');
    await waitFor(`!${row('账龄区间')}?.querySelector('input[type=checkbox]').checked`, 'the column hidden');
    await choose(`${row('应收余额')}?.querySelector('.designer-format select')`, 'parentheses', '应收余额 负数');
    await choose(q('#layout-subtotals'), 'customer.id', '小计');
    await waitFor(
      `document.querySelectorAll('#result-table tr.layout-subtotal').length>0`,
      'the subtotal rows on screen'
    );
    const status = await evalJs(`document.getElementById('layout-server-status').textContent`);
    await clickBtn('#report-designer', '保存');
    await waitFor(
      `(()=>{const t=document.getElementById('layout-server-status').textContent;return t.startsWith('已保存 ')&&t!==${JSON.stringify(status)};})()`,
      'saved',
      30000
    );
    await idle();
    // The export's end is the download notice written after this click (T9's notice is the same words, so the text alone cannot tell).
    await evalJs(
      `(()=>{const n=document.getElementById('notice');window.__t11Downloaded=false;new MutationObserver(()=>{if(n.textContent.includes('已开始下载'))window.__t11Downloaded=true;}).observe(n,{childList:true,characterData:true,subtree:true});})()`
    );
    await clickBtn('#page-workspace .result-actions', '导出 Excel');
    await waitFor(`window.__t11Downloaded`, 'the workbook with the layout', 90000);
    await idle();
  });

  // T12 · 打开定时报表的一次运行并下载 (S25-C, ADR 0026): the report ran by itself; the person opens 定时报表, the report's runs, and takes the
  // workbook, which says until when it can be downloaded: days, not the ten minutes of the read it was made from.
  const run = await finishedRun(schedule.schedule_id);
  await task('T12 定时报表 → 运行记录 → 下载结果', async () => {
    const days = (Date.parse(run.result_expires_at || '') - Date.now()) / 86400000;
    if (!(days > 0.5)) throw new Error('the run is served until ' + run.result_expires_at);
    await openPage('schedules');
    const report = `[...document.querySelectorAll('#schedules-body tr')].find(r=>r.textContent.includes(${JSON.stringify(reportName)}))`;
    await waitFor(report, 'the schedule', 30000);
    await clickExpr(`[...${report}.querySelectorAll('button')].find(b=>b.textContent==='运行记录')`, '运行记录');
    await waitFor(
      `document.querySelector('#schedule-runs-body .served-until')?.textContent.startsWith('可下载至 ')`,
      'the run and until when its file is served',
      30000
    );
    await evalJs(
      `(()=>{const n=document.getElementById('notice');window.__t12Downloaded=false;new MutationObserver(()=>{if(n.textContent.includes('已开始下载'))window.__t12Downloaded=true;}).observe(n,{childList:true,characterData:true,subtree:true});})()`
    );
    await clickBtn('#schedule-runs-body', '下载');
    await waitFor(`window.__t12Downloaded`, "the run's workbook", 60000);
    await idle();
  });

  // T13 · 找出某个时刻之后签收的运单 (S26-C, ADR 0028 decision 2): "what was delivered after ten this morning", asked and answered in the
  // dataset's own time. The person goes to the workbench, picks the product, adds the filter 签收时间, gives a date and a time as Shanghai's
  // clocks show it (不小于 is chosen already) and asks for the preview. TR-1, delivered at five past one that night, is the row that a
  // console which read the time in UTC, or in the machine's own timezone, would get wrong. A console without instants has no such dataset.
  await task('T13 找出 10:00 以后签收的运单', async () => {
    await openPage('workspace');
    if (!(await evalJs(`!!${q('#query-product option[value="transit-contract-demo"]')}`)))
      throw new Error('not possible: no dataset has an instant (before S26-C)');
    await choose(q('#query-product'), 'transit-contract-demo', '数据来源');
    const add = `[...document.querySelectorAll('#query-filter-add button')].find(b=>b.dataset.field==='shipment.delivered_at'&&!b.disabled)`;
    await waitFor(add, 'the filters of the dataset', 30000);
    await chooseCompany();
    await clickExpr(add, '添加筛选：签收时间');
    // The control is the browser's own date-time field, whose parts take keys in the order of the browser's locale; the script sets the text
    // the field would hold and pays one typed text for it.
    texts++;
    await evalJs(
      `(()=>{const i=document.querySelector('#query-filter-rows input[type="datetime-local"]');i.value='2026-10-26T10:00';i.dispatchEvent(new Event('input',{bubbles:true}));})()`
    );
    await idle();
    await clickBtn('#page-workspace', '快速预览');
    await waitFor(
      `document.getElementById('result-kind').textContent==='快速预览'&&document.querySelector('#result-table thead')?.textContent.includes('签收时间（Asia/Shanghai）')&&!document.getElementById('preview').disabled`,
      'the shipments',
      60000
    );
    const found = await evalJs(
      `[...document.querySelectorAll('#result-table tbody tr')].map(r=>r.cells[0].textContent+' '+r.cells[4].textContent).join(', ')`
    );
    if (found !== 'TR-2 2026-10-26 18:00:00, TR-4 2026-10-26 11:00:00')
      throw new Error('the shipments found are ' + found);
  });
}

// ---- S12-D: the team space (ADR 0018 decisions 2 and 3), two people of one tenant -------------------------------------------------------
const teamTemplate = '团队月度对账单';
async function openTeamSpace() {
  await openPage('library');
  if (!(await evalJs(`${q('#lib-space-team')}.getAttribute('aria-pressed')==='true'`))) await click('#lib-space-team');
  await waitFor(
    `[...document.querySelectorAll('#page-library h1')].some(h=>h.textContent==='团队模板')&&!(document.getElementById('lib-count')?.textContent||'').startsWith('正在读取')`,
    'the team space',
    30000
  );
  await sleep(400);
}
async function previewData() {
  await openPage('workspace');
  await chooseCompany();
  await click('#preview');
  await waitFor(
    `document.getElementById('result-kind').textContent==='快速预览'&&!document.getElementById('result-table-wrap').hidden`,
    'preview',
    60000
  );
  await idle();
}
const editTeamTemplate = () =>
  clickExpr(
    `[...document.querySelectorAll('#page-library button')].find(b=>(b.getAttribute('aria-label')||'')===${JSON.stringify('编辑 ' + teamTemplate)})`,
    '编辑 ' + teamTemplate
  );
const inStudio = `!document.getElementById('page-documents').hidden&&document.getElementById('doc-server-status').textContent.includes('正在编辑模板 ')`;
async function publishInStudio() {
  await clickBtn('#page-documents .topbar', '发布');
  await waitFor(`${q('#st-d-publish.open')}`, 'publish confirm', 30000);
  await sleep(200);
  await clickBtn('#st-d-publish', '确认发布');
}
async function teamTasks() {
  // T8 · 在团队空间新建模板并请求发布: the saver's own publication is refused and says who can publish it.
  await task('T8 团队模板：预览数据 → 新建模板 → 发布（需同事审批）', async () => {
    await signIn();
    await openPage('workspace');
    await chooseCompany();
    await click('#preview');
    await waitFor(
      `document.getElementById('result-kind').textContent==='快速预览'&&!document.getElementById('result-table-wrap').hidden`,
      'preview',
      60000
    );
    await idle();
    await openTeamSpace();
    await click('#lib-new');
    await waitFor(`${q('#page-library .overlay.open input[name=lib-flow][value=blank]')}`, 'wizard', 30000);
    await click('#page-library .overlay.open input[name=lib-flow][value=blank]');
    // The wizard's steps, as many as the blank path has: 下一步 until the last step, which names the template.
    while (!(await evalJs(`!!document.getElementById('lib-wizard-name')`))) {
      await clickBtn('#page-library .overlay.open', '下一步');
      await sleep(300);
    }
    await typeInto('#lib-wizard-name', teamTemplate);
    await clickBtn('#page-library .overlay.open', '创建并打开');
    await waitFor(
      `!document.getElementById('page-documents').hidden&&document.getElementById('doc-server-status').textContent.includes('正在编辑模板 ')`,
      'studio',
      60000
    );
    await idle();
    await sleep(400);
    await publishInStudio();
    await waitFor(`document.body.innerText.includes('另一位有发布权限的同事')`, 'the approval refusal', 30000);
    await sleep(300);
  });

  // T9 · 同事审批: sign out, the colleague signs in, finds the template in the team space and publishes it.
  await task('T9 同事：登录 → 团队模板 → 打开 → 发布（审批）', async () => {
    // Back to the console, the way a person leaves the studio (the rail), and out of the workspace.
    await openPage('workspace');
    await click('#logout');
    await waitFor(`!document.getElementById('connection-overlay').hidden`, 'signed out', 30000);
    await sleep(300);
    await signIn(colleagueToken);
    await openTeamSpace();
    await editTeamTemplate();
    // The studio needs the colleague's own authorized data first (the source decides every read): the centre says so, which is a dead end
    // for someone who came only to approve. Recorded as one, then done the way a person would: preview, back, open again.
    await sleep(600);
    if (!(await evalJs(inStudio))) {
      await evalJs(`window.__ux.deadEnd()`);
      await previewData();
      await openTeamSpace();
      await editTeamTemplate();
    }
    await waitFor(inStudio, 'studio', 60000);
    await idle();
    await sleep(400);
    await publishInStudio();
    await waitFor(`document.getElementById('st-state').textContent.startsWith('已发布')`, 'published', 60000);
    await idle();
  });

  // T10 · 操作记录: the colleague finds the approval in their own record.
  await task('T10 操作记录：找到这次审批', async () => {
    await openPage('audit');
    await waitFor(
      `[...document.querySelectorAll('#audit-body tr')].some(r=>r.textContent.includes('发布'))`,
      'the approval in the record',
      30000
    );
    await sleep(300);
  });

  // T14 · 把查询存为报表，由同事发布 (S28-D, ADR 0031): the designer's half and the approver's half of what a reader opens in R1.
  const name = '应收一览';
  await task('T14 自助查询：查询 → 存为报表 → 保存；同事：打开 → 发布', async () => {
    await openPage('workspace');
    await click('#logout');
    await waitFor(`!document.getElementById('connection-overlay').hidden`, 'signed out', 30000);
    await sleep(300);
    await signIn();
    await previewData();
    await click('#report-from-result');
    await waitFor(q('#report-edit-name'), 'the editor', 30000);
    await typeInto('#report-edit-name', name);
    await click('#report-save');
    await waitFor(
      `document.getElementById('report-version')?.textContent==='版本 1 · 草稿'`,
      'the saved report',
      30000
    );
    if (!(await evalJs(`document.getElementById('report-publish').disabled`)))
      throw new Error('the one who saved it may publish it');
    await click('#logout');
    await waitFor(`!document.getElementById('connection-overlay').hidden`, 'signed out', 30000);
    await sleep(300);
    // The address is the report's still: whoever signs in here opens it, as a link sent by the designer would.
    await signIn(colleagueToken);
    await waitFor(`${q('#report-publish')}&&!${q('#report-publish')}.disabled`, 'the report for its approver', 30000);
    await click('#report-publish');
    await waitFor(`!document.getElementById('rp-d-publish').hidden`, 'the confirmation', 30000);
    await click('#rp-publish-confirm');
    await waitFor(`document.getElementById('report-version')?.textContent==='版本 1 · 已发布'`, 'published', 30000);
    await idle();
  });
}

// ---- S28-C: what M1 is for (ADR 0031): somebody who may only read, and a published report ------------------------------------------------
async function readerTasks() {
  const [report] = demoReports;
  await publishDemoReports(base, token, colleagueToken);
  const session = await (
    await fetch(base + '/api/reporting/v1/session', {headers: {Authorization: 'Bearer ' + readerToken}})
  ).json();
  if (JSON.stringify(session.roles) !== '["viewer"]')
    throw new Error('the reader holds ' + JSON.stringify(session.roles));
  await task('R1 只读者：登录 → 打开已发布报表 → 改条件 → 运行 → 下载 Excel', async () => {
    await signIn(readerToken);
    const link = `[...document.querySelectorAll('#reports-shelves .report-link')].find(a=>a.querySelector('b').textContent===${JSON.stringify(report.name)})`;
    await waitFor(`!document.getElementById('page-reports').hidden&&${link}`, 'the published reports', 30000);
    await clickExpr(link, report.name);
    await waitFor(q('#report-run'), 'the report', 30000);
    // One bucket instead of all of them; the company is chosen and the date has its default.
    const box = `[...document.querySelectorAll('[data-parameter="bucket"] label')].find(l=>l.textContent.trim()==='current')`;
    await clickExpr(box, '账龄段 current');
    await click('#report-run');
    await waitFor(q('#report-table'), 'the table of the run', 60000);
    const found = await evalJs(
      `[...document.querySelectorAll('#report-table tbody tr')].map(r=>[...r.cells].map(c=>c.textContent).join(' ')).join(', ')`
    );
    if (found !== 'current customer_a 100.25, 小计  100.25') throw new Error('the table reads ' + found);
    await evalJs(
      `(()=>{const n=document.getElementById('notice');window.__reportDownloaded=false;new MutationObserver(()=>{if(n.textContent.includes('已开始下载'))window.__reportDownloaded=true;}).observe(n,{childList:true,characterData:true,subtree:true});})()`
    );
    await click('#report-export-xlsx');
    await waitFor(`window.__reportDownloaded`, "the report's workbook", 60000);
    await waitFor(`!document.getElementById('report-run').disabled`, 'the page at rest', 30000);
  });
  // R2 · 让这张报表每天自己运行，再看它运行的结果 (S28-E, ADR 0031 decision 5): on the report as R1 left it, with the bucket chosen there. The page
  // proposes everything but the time. The run is the server's own, at the next whole minute that is at least five seconds away; the wait is not
  // the person's cost. What opens is the report with the rows of that run, for the day the run was due.
  await task('R2 只读者：设为定时 → 运行记录 → 打开那次结果', async () => {
    await click('#report-schedule');
    await waitFor(`!document.getElementById('sc-d-new').hidden`, 'the schedule dialog');
    const at = await evalJs(
      `(()=>{const p=new Intl.DateTimeFormat('en-GB',{timeZone:document.getElementById('sc-timezone').value,hour:'2-digit',minute:'2-digit',hourCycle:'h23'}).formatToParts(new Date(Date.now()+65000));const g=t=>p.find(x=>x.type===t).value;return g('hour')+':'+g('minute');})()`
    );
    // The browser's own time field takes keys in the order of its locale: the script sets its text and pays one typed text for it.
    texts++;
    await evalJs(
      `(()=>{const i=document.getElementById('sc-at');i.value=${JSON.stringify(at)};i.dispatchEvent(new Event('input',{bubbles:true}));})()`
    );
    await click('#sc-create');
    const row = `[...document.querySelectorAll('#schedules-body tr')].find(r=>r.textContent.includes(${JSON.stringify('报表“' + report.name + '”')}))`;
    await waitFor(`!document.getElementById('page-schedules').hidden&&${row}`, 'the schedule in the list', 30000);
    const said = await evalJs(`${row}.cells[1].textContent`);
    if (!said.includes('账龄段 current') || !said.includes('每次运行当时已发布的版本'))
      throw new Error('the list says ' + said);
    const id = (await api('GET', '/schedules?limit=1', undefined, readerToken))[0].schedule_id;
    const run = await finishedRun(id, readerToken);
    if (!run.artifact_id || run.report?.version !== 1) throw new Error('the run is ' + JSON.stringify(run));
    await clickExpr(`[...${row}.querySelectorAll('button')].find(b=>b.textContent==='运行记录')`, '运行记录');
    const open = `[...document.querySelectorAll('#schedule-runs-body button')].find(b=>b.textContent==='查看结果')`;
    await waitFor(open, 'the run', 30000);
    await clickExpr(open, '查看结果');
    await waitFor(
      `!document.getElementById('page-reports').hidden&&${q('#report-table')}`,
      'the run in its report',
      60000
    );
    const found = await evalJs(
      `[...document.querySelectorAll('#report-table tbody tr')].map(r=>[...r.cells].map(c=>c.textContent).join(' ')).join(', ')`
    );
    if (found !== 'current customer_a 100.25, 小计  100.25') throw new Error('the run reads ' + found);
  });
}

// ---- S31-C: what M2 is for (ADR 0032): from a view of a business database to a report that a reader opens, and no code ----------------------
async function modelerTasks() {
  const product = 'warehouse-direct-demo',
    name = '每日发货';
  // The rows of scripts/demo_warehouse.sql as a person reads them: warehouse, the order's last digits, customer, carrier, pieces, weight, freight.
  // They are the same on every day it has. One freight is past what a binary floating point number holds. The thousands' commas are the page's.
  const expected = {
    SH01: [
      'SH01 101 华东贸易 顺丰 12 30.5 118.20',
      'SH01 102 蓉城商贸 德邦 40 210.0 90071992547409.93',
      'SH01 103 远航电子  3 4.2 ',
    ],
    others: [
      'CD01 301 蓉城商贸 德邦 9 27.3 88.88',
      'SH02 201 华东贸易 顺丰 7 18.0 64.00',
      'SH02 202 远航电子 中通 25 96.4 233.10',
    ],
  };
  const rowsOf = async table =>
    JSON.parse(
      await evalJs(
        `JSON.stringify([...document.querySelectorAll('${table} tbody tr')].map(r=>[...r.cells].map(c=>c.textContent)))`
      )
    )
      .map(r => [r[0], r[1].split('-')[1], r[2], r[3], ...r.slice(6).map(n => n.replaceAll(',', ''))].join(' '))
      .sort();
  const reads = async (table, rows, who) => {
    const found = await rowsOf(table);
    if (JSON.stringify(found) !== JSON.stringify(rows)) throw new Error(who + ' reads ' + JSON.stringify(found));
  };
  const leave = async () => {
    await click('#logout');
    await waitFor(`!document.getElementById('connection-overlay').hidden`, 'signed out', 30000);
    await sleep(300);
  };
  await task('D1 建模者：登录 → 新建数据集 → 选视图 → 选公司列 → 预览 → 保存', async () => {
    await signIn();
    await openPage('datasets');
    await waitFor(q('#datasets-new'), 'the datasets', 30000);
    await click('#datasets-new');
    await waitFor(q('#dataset-relation'), "the database's views", 30000);
    const view = await evalJs(
      `[...document.getElementById('dataset-relation').options].find(o=>o.textContent.startsWith('warehouse.shipments')).value`
    );
    await choose(q('#dataset-relation'), view, 'the view');
    await waitFor(q('#dataset-columns'), 'its columns', 30000);
    await choose(q('#dataset-scope'), 'warehouse', 'whose a row is');
    await click('#dataset-look');
    await waitFor(q('#dataset-preview-table'), 'the preview', 30000);
    await reads(
      '#dataset-preview-table',
      expected.others.slice(0, 1).concat(expected.SH01, expected.others.slice(1)),
      'the modeler'
    );
    await click('#dataset-save');
    await waitFor(q('#dataset-publish'), 'the saved dataset', 30000);
    if (!(await evalJs(`document.getElementById('dataset-publish').disabled`)))
      throw new Error('the one who saved it may publish it');
  });
  await task('D2 另一位建模者：登录 → 打开数据集 → 发布', async () => {
    await leave();
    await signIn(colleagueToken);
    await openPage('datasets');
    await waitFor(q('.dataset-open'), 'the list', 30000);
    await click('.dataset-open');
    await waitFor(`${q('#dataset-publish')}&&!${q('#dataset-publish')}.disabled`, 'the dataset', 30000);
    await click('#dataset-publish');
    await waitFor(q('#dataset-confirm'), 'the question');
    await click('#dataset-confirm');
    await waitFor(`/已发布/.test(document.getElementById('dataset-version').textContent)`, 'published', 30000);
  });
  await task('D3 设计者：登录 → 查询新数据集 → 存为报表 → 保存；同事：打开 → 发布', async () => {
    await leave();
    await signIn();
    await openPage('workspace');
    await choose(q('#query-product'), product, 'the product');
    await waitFor(`document.getElementById('query-dataset').textContent.includes('发货明细')`, 'the dataset', 30000);
    const box = `[...document.querySelectorAll('#query-companies-picker .company-option label')].find(l=>l.textContent.includes('上海一号仓'))`;
    await waitFor(box, 'the warehouses', 30000);
    await clickExpr(box, '上海一号仓');
    await click('#preview');
    await waitFor(`!document.getElementById('result-table-wrap').hidden`, 'the rows', 60000);
    await click('#report-from-result');
    await waitFor(q('#report-edit-name'), 'the editor', 30000);
    await typeInto('#report-edit-name', name);
    await click('#report-save');
    await waitFor(
      `document.getElementById('report-version')?.textContent==='版本 1 · 草稿'`,
      'the saved report',
      30000
    );
    await leave();
    await signIn(colleagueToken);
    await waitFor(`${q('#report-publish')}&&!${q('#report-publish')}.disabled`, 'the report for its approver', 30000);
    await click('#report-publish');
    await waitFor(`!document.getElementById('rp-d-publish').hidden`, 'the confirmation', 30000);
    await click('#rp-publish-confirm');
    await waitFor(`document.getElementById('report-version')?.textContent==='版本 1 · 已发布'`, 'published', 30000);
  });
  await task('D4 只读者：登录 → 打开报表 → 运行，只看到自己的仓库', async () => {
    await leave();
    // The person came with the report's address in the browser; a reader of their own starts at the reports.
    await evalJs(`(()=>{location.hash='';})()`);
    await signIn(readerToken);
    const link = `[...document.querySelectorAll('#reports-shelves .report-link')].find(a=>a.querySelector('b').textContent===${JSON.stringify(name)})`;
    await waitFor(link, 'the published reports', 30000);
    await clickExpr(link, name);
    await waitFor(q('#report-run'), 'the report', 30000);
    await click('#report-run');
    await waitFor(q('#report-table'), 'the table of the run', 60000);
    await reads('#report-table', expected.SH01, 'the reader');
    await waitFor(`!document.getElementById('report-run').disabled`, 'the page at rest', 30000);
  });
}

// ---- S31-F: a table no system holds (ADR 0012): given, confirmed by a second person, a dataset, a result ------------------------------------
async function filesTasks() {
  const product = 'manual-files-demo';
  const leave = async () => {
    await click('#logout');
    await waitFor(`!document.getElementById('connection-overlay').hidden`, 'signed out', 30000);
    await sleep(300);
  };
  await task('F1 建模者：登录 → 新建数据表 → 粘贴 → 检查 → 命名 → 保存', async () => {
    await signIn();
    await openPage('datasets');
    await waitFor(q('#manual-new'), 'the tables', 30000);
    await click('#manual-new');
    await typeInto(
      '#manual-text',
      '仓库\t月份\t预算金额\nSH01\t2026/1/31\t1,200.50\nSH01\t2026/2/28\t90,071,992,547,409.93\nCD01\t2026/1/31\t80\n'
    );
    await click('#manual-check');
    await waitFor(q('#manual-save'), 'what was read', 30000);
    const total = await evalJs(`document.getElementById('manual-columns').tBodies[0].rows[2].cells[3].textContent`);
    if (total !== '90,071,992,548,690.43') throw new Error('the total is ' + total);
    await typeInto('#manual-name', '2026 年预算');
    await click('#manual-save');
    await waitFor(q('#manual-confirm'), 'the saved version', 30000);
    if (!(await evalJs(`document.getElementById('manual-confirm').disabled`)))
      throw new Error('the one who saved it may confirm it');
  });
  await task('F2 另一位建模者：登录 → 打开数据表 → 确认 → 用它新建数据集 → 选公司列 → 预览 → 保存', async () => {
    await leave();
    await signIn(colleagueToken);
    await openPage('datasets');
    await waitFor(q('#manual-table-list .link-button'), 'the list', 30000);
    await click('#manual-table-list .link-button');
    await waitFor(`${q('#manual-confirm')}&&!${q('#manual-confirm')}.disabled`, 'the version', 30000);
    await click('#manual-confirm');
    await waitFor(q('#manual-sure'), 'the question');
    await click('#manual-sure');
    await waitFor(q('#manual-define'), 'in force', 30000);
    await click('#manual-define');
    await waitFor(q('#dataset-columns'), 'the proposal', 30000);
    await choose(q('#dataset-scope'), '仓库', 'whose a row is');
    await click('#dataset-look');
    await waitFor(q('#dataset-preview-table'), 'the preview', 30000);
    await click('#dataset-save');
    await waitFor(q('#dataset-publish'), 'the saved dataset', 30000);
  });
  await task('F3 第一位建模者：登录 → 打开数据集 → 发布 → 在自助查询里查询', async () => {
    await leave();
    await signIn();
    await openPage('datasets');
    await waitFor(q('.dataset-open'), 'the list', 30000);
    await click('.dataset-open');
    await waitFor(`${q('#dataset-publish')}&&!${q('#dataset-publish')}.disabled`, 'the dataset', 30000);
    await click('#dataset-publish');
    await waitFor(q('#dataset-confirm'), 'the question');
    await click('#dataset-confirm');
    await waitFor(`/已发布/.test(document.getElementById('dataset-version').textContent)`, 'published', 30000);
    await openPage('workspace');
    await choose(q('#query-product'), product, 'the product');
    await waitFor(`document.getElementById('query-dataset').textContent.includes('2026 年预算')`, 'the dataset', 30000);
    await sleep(500);
    await click('#preview');
    await waitFor(`!document.getElementById('result-table-wrap').hidden`, 'the rows', 60000);
    const rows = await evalJs(
      `[...document.querySelectorAll('#result-table-wrap tbody tr')].map(r=>[...r.cells].map(c=>c.textContent).join(' ')).join(' | ')`
    );
    if (rows !== 'CD01 2026-01-31 80.00 | SH01 2026-01-31 1,200.50 | SH01 2026-02-28 90,071,992,547,409.93')
      throw new Error('the workbench reads ' + rows);
  });
}

// ---- S29: what M3 is for (ADR 0033): more than a thousand rows, any page of them, and all of them in one file ---------------------------------
// The files of a workbook, by their names (a zip whose directory is at its end).
function unzip(bytes) {
  const files = new Map(),
    end = bytes.lastIndexOf(Buffer.from('PK\x05\x06', 'latin1'));
  let at = bytes.readUInt32LE(end + 16);
  for (let n = bytes.readUInt16LE(end + 10); n > 0; n--) {
    const method = bytes.readUInt16LE(at + 10),
      size = bytes.readUInt32LE(at + 20),
      name = bytes.readUInt16LE(at + 28),
      local = bytes.readUInt32LE(at + 42),
      start = local + 30 + bytes.readUInt16LE(local + 26) + bytes.readUInt16LE(local + 28),
      data = bytes.subarray(start, start + size);
    files.set(bytes.toString('utf8', at + 46, at + 46 + name), method ? inflateRawSync(data) : data);
    at += 46 + name + bytes.readUInt16LE(at + 30) + bytes.readUInt16LE(at + 32);
  }
  return files;
}
// The texts of the cells of every row of a sheet.
const cellsOf = sheet =>
  [...sheet.matchAll(/<row [^>]*>(.*?)<\/row>/gs)].map(r =>
    [...r[1].matchAll(/<c [^>]*?(?:\/>|>(.*?)<\/c>)/gs)].map(c => (c[1] || '').replace(/<[^>]*>/g, ''))
  );
// The lines as adapters/contractsim/lines.go says it makes them, in thousandths and hundredths, in the order the reports ask for.
const LINES = 23456,
  fixed = (n, places) => String(Math.floor(n / 10 ** places)) + '.' + String(n % 10 ** places).padStart(places, '0'),
  grouped = text => text.replace(/^\d+/, d => d.replace(/\B(?=(\d{3})+$)/g, ',')),
  sourceLines = () =>
    Array.from({length: LINES}, (_, n) => ({
      day: '2026-10-' + String((n % 31) + 1).padStart(2, '0'),
      no: 'SL-' + String(n + 1).padStart(7, '0'),
      service: ['economy', 'express', 'standard'][n % 3],
      country: ['AU', 'CA', 'DE', 'FR', 'GB', 'JP', 'US'][n % 7],
      pieces: (n % 9) + 1,
      grams: ((n % 997) + 1) * 137,
      cents: ((n % 4999) + 1) * 1234,
    })).sort((a, b) => (a.day + a.no < b.day + b.no ? -1 : 1));
// The next file the page makes, and its bytes once it has.
const watchFile = () =>
  evalJs(
    `(()=>{const o=URL.createObjectURL.bind(URL);window.__file=null;URL.createObjectURL=b=>{window.__file=b;return o(b);};})()`
  );
async function fileMade() {
  await waitFor(
    `window.__file||/没有生成/.test(document.getElementById('report-note').textContent)`,
    'the workbook',
    60000
  );
  if (!(await evalJs(`!!window.__file`)))
    throw new Error('the page says ' + (await evalJs(`document.getElementById('report-note').textContent`)));
  return Buffer.from(
    await evalJs(
      `new Promise(done=>{const r=new FileReader();r.onload=()=>done(r.result.split(',')[1]);r.readAsDataURL(window.__file);})`
    ),
    'base64'
  );
}
async function largeTasks() {
  await publishDemoReports(base, token, colleagueToken, [largeReport]);
  const lines = sourceLines();
  const shown = l =>
      [l.day, l.no, l.service, l.country, l.pieces, grouped(fixed(l.grams, 3)), grouped(fixed(l.cents, 2))].join(' '),
    sums = list => list.reduce((a, l) => [a[0] + l.pieces, a[1] + l.grams, a[2] + l.cents], [0, 0, 0]);
  const pages = Math.ceil(LINES / 100),
    middle = Math.floor(pages / 2);
  const holds = async number => {
    await waitFor(
      `/第 ${number} \\/ ${pages} 页$/.test(document.getElementById('report-page-info').textContent)`,
      'page ' + number,
      30000
    );
    const rows = await evalJs(
        `[...document.querySelectorAll('#report-table tbody tr')].map(r=>[...r.cells].map(c=>c.textContent).join(' '))`
      ),
      want = lines.slice((number - 1) * 100, number * 100).map(shown);
    if (JSON.stringify(rows) !== JSON.stringify(want))
      throw new Error('page ' + number + ' reads ' + rows.length + ' rows, from ' + rows[0] + '; not ' + want[0]);
  };
  await task('L1 只读者：登录 → 打开明细报表 → 运行 → 翻到中间一页 → 最后一页 → 下载整张 Excel', async () => {
    await signIn(readerToken);
    const link = `[...document.querySelectorAll('#reports-shelves .report-link')].find(a=>a.querySelector('b').textContent===${JSON.stringify(largeReport.name)})`;
    await waitFor(`!document.getElementById('page-reports').hidden&&${link}`, 'the published reports', 30000);
    await clickExpr(link, largeReport.name);
    await waitFor(q('#report-run'), 'the report', 30000);
    await click('#report-run');
    await waitFor(q('#report-pager'), 'the first page of the result', 60000);
    await holds(1);
    const [pieces, grams, cents] = sums(lines),
      total = await evalJs(`document.getElementById('report-totals').textContent.replace(/,/g,'')`);
    for (const text of [String(pieces), fixed(grams, 3), fixed(cents, 2)])
      if (!total.includes(text)) throw new Error('the totals read ' + total + ' without ' + text);
    await typeInto('#report-page-number', String(middle));
    await click('#report-page-go');
    await holds(middle);
    await click('#report-page-last');
    await holds(pages);
    await watchFile();
    await click('#report-export-xlsx');
    const bytes = await fileMade();
    // The headings, every line with a subtotal after the last one of its day, and the totals; the cells as the source made them.
    const files = unzip(bytes),
      rows = cellsOf(files.get('xl/worksheets/sheet1.xml').toString('utf8'));
    const number = (n, places) => String(Number(fixed(n, places))),
      // Every figure is in the workbook twice: as a number and, exactly, as a text.
      figures = (p, g, c) => [String(p), number(g, 3), number(c, 2)].flatMap(v => [v, v]),
      raw = l => [l.day, l.no, l.service, l.country, ...figures(l.pieces, l.grams, l.cents)],
      want = [];
    for (let i = 0; i < lines.length;) {
      let end = i;
      while (end < lines.length && lines[end].day === lines[i].day) want.push(raw(lines[end++]));
      const [p, g, c] = sums(lines.slice(i, end));
      want.push(['小计', '', '', '', ...figures(p, g, c)]);
      i = end;
    }
    const first = rows.findIndex(r => r[0] === want[0][0]);
    if (first < 1) throw new Error('the workbook begins ' + JSON.stringify(rows.slice(0, 3)));
    want.forEach((w, i) => {
      const got = (rows[first + i] || []).map((v, k) => (k > 3 && v !== '' ? String(Number(v)) : v));
      if (JSON.stringify(got) !== JSON.stringify(w))
        throw new Error(
          'row ' + (first + i + 1) + ' of the workbook reads ' + JSON.stringify(got) + ', not ' + JSON.stringify(w)
        );
    });
    if (rows.length !== first + want.length)
      throw new Error('the workbook has ' + rows.length + ' rows, not ' + (first + want.length));
    // The totals are a sheet of their own, whose texts are among the workbook's strings.
    const strings = files.get('xl/sharedStrings.xml').toString('utf8');
    for (const text of [String(pieces), fixed(grams, 3), fixed(cents, 2)])
      if (!strings.includes('>' + text + '<')) throw new Error('the totals of the workbook are without ' + text);
    await waitFor(`!document.getElementById('report-run').disabled`, 'the page at rest', 30000);
  });
}

// ---- S30: what M5 is for (ADR 0036): the same many lines added up in the groups a reader asks for -----------------------------------------------
// The texts of a sheet of a workbook by its name, a shared string as itself.
function sheetNamed(files, name) {
  const attribute = (tag, a) => (new RegExp(`(?:^|\\s)${a}="([^"]*)"`).exec(tag) || [])[1],
    text = x =>
      x
        .replace(/<[^>]*>/g, '')
        .replace(/&lt;/g, '<')
        .replace(/&gt;/g, '>')
        .replace(/&amp;/g, '&'),
    file = path => files.get(path).toString('utf8');
  const sheet = [...file('xl/workbook.xml').matchAll(/<sheet [^>]*>/g)].find(m => attribute(m[0], 'name') === name);
  if (!sheet) throw new Error('the workbook has no sheet ' + name);
  const link = [...file('xl/_rels/workbook.xml.rels').matchAll(/<Relationship [^>]*>/g)].find(
    m => attribute(m[0], 'Id') === attribute(sheet[0], 'r:id')
  );
  const strings = [...file('xl/sharedStrings.xml').matchAll(/<si>(.*?)<\/si>/gs)].map(m => text(m[1]));
  return [
    ...file('xl/' + attribute(link[0], 'Target').replace(/^\/?(xl\/)?/, '')).matchAll(/<row [^>]*>(.*?)<\/row>/gs),
  ].map(r =>
    [...r[1].matchAll(/<c ([^>]*?)(?:\/>|>(.*?)<\/c>)/gs)].map(c => {
      const value = text(c[2] || '');
      return attribute(c[1], 't') === 's' ? strings[Number(value)] : value;
    })
  );
}
async function summaryTasks() {
  await publishDemoReports(base, token, colleagueToken, [summaryReport]);
  const lines = sourceLines();
  // The ISO weeks of October 2026, whose first day is a Thursday, by hand: the 5th is the Monday of week 41.
  const week = day => 'W' + (40 + Math.floor((Number(day.slice(-2)) + 2) / 7));
  const of = pick => {
      const list = lines.filter(pick);
      return {
        cents: list.reduce((n, l) => n + l.cents, 0),
        pieces: list.reduce((n, l) => n + l.pieces, 0),
        rows: list.length,
      };
    },
    services = ['economy', 'express', 'standard'],
    countries = ['AU', 'CA', 'DE', 'FR', 'GB', 'JP', 'US'],
    weeks = ['W40', 'W41', 'W42', 'W43', 'W44'];
  const shown = f => [grouped(fixed(f.cents, 2)), grouped(String(f.pieces)), grouped(String(f.rows))];
  const read = () =>
    evalJs(
      `[...document.querySelectorAll('#report-summary-0-table tr')].map(r=>[...r.cells].map(c=>c.textContent).join(' | '))`
    );
  const same = (got, want, what) => {
    if (JSON.stringify(got) === JSON.stringify(want)) return;
    const at = want.findIndex((w, i) => JSON.stringify(w) !== JSON.stringify(got[i]));
    throw new Error(
      `${what} has ${got.length} lines, not ${want.length}; line ${at + 1} reads ${JSON.stringify(got[at])}, not ${JSON.stringify(want[at])}`
    );
  };
  const levels = [
    ['服务', '目的国', '运费 (CNY)', '件数', '行数'],
    ...services.flatMap(s => [
      ...countries.map(c => [s, c, ...shown(of(l => l.service === s && l.country === c))]),
      [s, '小计', ...shown(of(l => l.service === s))],
    ]),
    ['合计', '', ...shown(of(() => true))],
  ].map(r => r.join(' | '));
  await task('S1 只读者：登录 → 打开汇总报表 → 运行 → 改成服务 × 周的交叉表 → 下载 Excel', async () => {
    await signIn(readerToken);
    const link = `[...document.querySelectorAll('#reports-shelves .report-link')].find(a=>a.querySelector('b').textContent===${JSON.stringify(summaryReport.name)})`;
    await waitFor(`!document.getElementById('page-reports').hidden&&${link}`, 'the published reports', 30000);
    await clickExpr(link, summaryReport.name);
    await waitFor(q('#report-run'), 'the report', 30000);
    await click('#report-run');
    await waitFor(
      `${q('#report-summary-0-table')}&&!document.getElementById('report-run').disabled`,
      'the summary',
      60000
    );
    same(await read(), levels, 'the summary');
    await click('#report-summary-0-turn');
    await click('#report-summary-0-form-row-1-off');
    await choose(q('#report-summary-0-form-across'), 'line.booked_on', 'the date across');
    await choose(q('#report-summary-0-form-across-by'), 'week', 'by week');
    await waitFor(
      `/2026-W44/.test(document.getElementById('report-summary-0-table').textContent)&&!document.querySelector('#report-summary-0 [aria-busy]')`,
      'the cross-tab',
      30000
    );
    // Every figure of every week, then of all of them; by service, then in all.
    const across = [...weeks.map(w => l => week(l.day) === w), () => true],
      cross = [...services.map(s => [s, l => l.service === s]), ['合计', () => true]].map(([name, pick]) => [
        name,
        across.map(a => of(l => pick(l) && a(l))),
      ]);
    same(
      await read(),
      [
        ['服务', ...weeks.map(w => '2026-' + w), '合计'],
        across.flatMap(() => ['运费 (CNY)', '件数', '行数']),
        ...cross.map(([name, figures]) => [name, ...figures.flatMap(shown)]),
      ].map(r => r.join(' | ')),
      'the cross-tab'
    );
    await watchFile();
    await click('#report-export-xlsx');
    const files = unzip(await fileMade()),
      sheet = sheetNamed(files, '按服务 × 下单日期'),
      from = sheet.findIndex(r => r[0] === 'economy');
    if (from < 0) throw new Error('the sheet of the summary reads ' + JSON.stringify(sheet.slice(0, 8)));
    same(
      sheet.slice(from).map(r => r.map((v, i) => (i ? String(Number(v)) : v))),
      cross.map(([name, figures]) => [
        name,
        ...figures.flatMap(f => [String(Number(fixed(f.cents, 2))), String(f.pieces), String(f.rows)]),
      ]),
      'the sheet of the summary'
    );
    // The lines themselves are in the workbook as before.
    const strings = files.get('xl/workbook.xml').toString('utf8');
    if (!/<sheet [^>]*name="Data"/.test(strings)) throw new Error('the workbook has no lines');
    await waitFor(`!document.getElementById('report-run').disabled`, 'the page at rest', 30000);
  });
}

// ---- S32: what M4's printing is for (ADR 0034): the labels of a wave in one file, by somebody who may only read --------------------------------
async function printTasks() {
  const report = await publishLabelReport(base, token, colleagueToken);
  // The lines of express to CA as adapters/contractsim/lines.go makes them: every 21st from the second, in the order the report asks for.
  const two = n => String(n).padStart(2, '0'),
    lines = Array.from({length: 6300}, (_, n) => n)
      .filter(n => n % 3 === 1 && n % 7 === 1)
      .map(n => ({day: '2026-10-' + two((n % 31) + 1), no: 'SL-' + String(n + 1).padStart(7, '0')}))
      .sort((a, b) => (a.day + a.no < b.day + b.no ? -1 : 1))
      .map(l => l.no),
    damaged = lines[lines.length >> 1];
  await task('P1 只读者：登录 → 打开报表 → 选服务和目的国 → 运行 → 打印标签：去掉一张，其余得到一个 PDF', async () => {
    await signIn(readerToken);
    const link = `[...document.querySelectorAll('#reports-shelves .report-link')].find(a=>a.querySelector('b').textContent===${JSON.stringify(report.name)})`;
    await waitFor(`!document.getElementById('page-reports').hidden&&${link}`, 'the published reports', 30000);
    await clickExpr(link, report.name);
    await waitFor(q('#report-run'), 'the report', 30000);
    await choose(`document.querySelector('[data-parameter="service"] select')`, 'express', '服务');
    await choose(`document.querySelector('[data-parameter="country"] select')`, 'CA', '目的国');
    await click('#report-run');
    await waitFor(`${q('#report-print-open-1')}&&!document.getElementById('report-run').disabled`, 'the run', 60000);
    await click('#report-print-open-1');
    await waitFor(
      `${q('#report-print-go')}||/。/.test(document.getElementById('report-print-note').textContent)`,
      'the labels of the run',
      60000
    );
    const title = await evalJs(
      `(document.getElementById('report-print-title')||document.getElementById('report-print-note')).textContent`
    );
    if (title !== `标签共 ${lines.length} 份，${lines.length} 页`) throw new Error('the plan reads ' + title);
    const listed = await evalJs(
      `[...document.querySelectorAll('#report-print-list .print-key')].map(k=>k.textContent)`
    );
    if (JSON.stringify(listed) !== JSON.stringify(lines))
      throw new Error('the list has ' + listed.length + ' labels, from ' + listed[0] + '; not ' + lines[0]);
    await typeInto('#report-print-search', damaged);
    await clickExpr(
      `[...document.querySelectorAll('#report-print-list .print-item')].find(l=>!l.hidden)`,
      '标签 ' + damaged
    );
    const chosen = await evalJs(`document.getElementById('report-print-chosen').textContent`);
    if (chosen !== `已选 ${lines.length - 1} 份，${lines.length - 1} 页`) throw new Error('chosen: ' + chosen);
    await evalJs(
      `(()=>{const o=URL.createObjectURL.bind(URL);window.__file=null;URL.createObjectURL=b=>{window.__file=b;return o(b);};})()`
    );
    await click('#report-print-go');
    await waitFor(
      `window.__file||/没有生成/.test(document.getElementById('report-note').textContent)`,
      'the print',
      60000
    );
    if (!(await evalJs(`!!window.__file`)))
      throw new Error('the page says ' + (await evalJs(`document.getElementById('report-note').textContent`)));
    const pdf = Buffer.from(
      await evalJs(
        `new Promise(done=>{const r=new FileReader();r.onload=()=>done(r.result.split(',')[1]);r.readAsDataURL(window.__file);})`
      ),
      'base64'
    ).toString('latin1');
    // A page for each label, of the label's own size: 100 mm are 283.46 points.
    const sheets = [...pdf.matchAll(/\/MediaBox\s*\[\s*0 0 ([\d.]+) ([\d.]+)\s*\]/g)].map(m => m.slice(1).map(Number));
    if (!pdf.startsWith('%PDF-') || sheets.length !== lines.length - 1)
      throw new Error('the file has ' + sheets.length + ' pages');
    if (sheets.some(s => s.some(side => Math.abs(side - 283.46) > 0.1)))
      throw new Error('a page is ' + sheets.find(s => s.some(side => Math.abs(side - 283.46) > 0.1)));
    await waitFor(`!document.getElementById('report-run').disabled`, 'the page at rest', 30000);
    const [job] = await api('GET', '/jobs?limit=1', undefined, readerToken);
    if (job.kind !== 'export' || job.print?.documents !== lines.length - 1)
      throw new Error('the job is ' + JSON.stringify(job));
  });
}

// ---- S24-C: many documents issued at once, and one of them cancelled (ADR 0025) ----------------------------------------------------------------
async function issueTasks() {
  // The precondition: a statement for each customer, designed in the team space by one person and published by another.
  await publishStatementTemplate(base, token, colleagueToken);
  const text = id => evalJs(`document.getElementById(${JSON.stringify(id)}).textContent`);
  let numbers;
  await task('B1 登录 → 出具单据 → 选对账单 → 全选 → 出具三份', async () => {
    await signIn();
    await openPage('issue');
    await waitFor(`${q('#issue-templates input[type=radio]')}`, 'the published templates', 30000);
    if (!(await evalJs(`!!document.querySelector('#issue-templates input[type=radio]:checked')`)))
      await click('#issue-templates input[type=radio]');
    await waitFor(`document.querySelectorAll('#issue-batch-list .print-item').length===3`, 'the documents', 30000);
    // None is ticked for a person (ADR 0037): the choice of all three is a click.
    await clickExpr(`[...document.querySelectorAll('#issue-batch button')].find(b=>b.textContent==='全选')`, '全选');
    await click('#issue-batch-go');
    await waitFor(`!document.getElementById('sh-d-issue').hidden`, 'the confirmation');
    await click('#issue-confirm');
    await waitFor(`/^已出具 3 份，/.test(document.getElementById('issue-batch-note').textContent)`, 'issued', 90000);
    const records = await api('GET', '/issues?limit=100');
    numbers = records.map(r => r.number);
    if (records.length !== 3 || new Set(numbers).size !== 3 || new Set(records.map(r => r.batch)).size !== 1)
      throw new Error('the register has ' + JSON.stringify(records.map(r => [r.number, r.batch])));
    const customers = records.map(r => r.group.key[0]).sort();
    if (customers.join() !== 'customer_a,customer_b,customer_c') throw new Error('the documents are of ' + customers);
  });
  await task('B2 作废其中一份，写明理由', async () => {
    const row = `[...document.querySelectorAll('#issue-records-body tr')].find(r=>r.cells[0].textContent===${JSON.stringify('No. ' + numbers[1])})`;
    await waitFor(`!!${row}`, 'the record');
    await clickExpr(`[...${row}.querySelectorAll('button')].find(b=>b.textContent==='作废…')`, '作废…');
    await waitFor(`!document.getElementById('sh-d-void').hidden`, 'the dialog');
    if (!(await text('issue-void-summary')).includes('No. ' + numbers[1])) throw new Error('another document');
    await typeInto('#issue-void-reason', '客户退回：金额有误');
    await click('#issue-void-confirm');
    await waitFor(`${row}?.cells[1].textContent.startsWith('已作废')`, 'the register says so', 30000);
    const records = await api('GET', '/issues?limit=100');
    const cancelled = records.filter(r => r.cancellation).map(r => [r.number, r.cancellation.reason]);
    if (JSON.stringify(cancelled) !== JSON.stringify([[numbers[1], '客户退回：金额有误']]))
      throw new Error('cancelled: ' + JSON.stringify(cancelled));
    const file = records.find(r => r.cancellation).artifact_id;
    const answer = await fetch(base + '/api/reporting/v1/artifacts/' + file + '/content', {
      headers: {Authorization: 'Bearer ' + token},
    });
    if (answer.status !== 409) throw new Error('its file is answered with ' + answer.status);
  });
}

// ---- ADR 0041: a document of what people type: designed, published, filled in, and many at once from a spreadsheet ------------------------------
async function fillTasks() {
  const leave = async () => {
    await click('#logout');
    await waitFor(`!document.getElementById('connection-overlay').hidden`, 'signed out', 30000);
    await sleep(300);
  };
  const next = () => clickBtn('#page-library .dialog-footer', '下一步');
  // The PDF a press of 下载 PDF gives, as text.
  const taken = async () => {
    await evalJs(
      `(()=>{const o=URL.createObjectURL.bind(URL);window.__file=null;URL.createObjectURL=b=>{window.__file=b;return o(b);};})()`
    );
    await click('#fl-pdf');
    await waitFor(`window.__file||/没有/.test(document.getElementById('fl-note').textContent)`, 'the file', 60000);
    if (!(await evalJs(`!!window.__file`)))
      throw new Error('the page says ' + (await evalJs(`document.getElementById('fl-note').textContent`)));
    const pdf = Buffer.from(
      await evalJs(
        `new Promise(done=>{const r=new FileReader();r.onload=()=>done(r.result.split(',')[1]);r.readAsDataURL(window.__file);})`
      ),
      'base64'
    ).toString('latin1');
    if (!pdf.startsWith('%PDF-')) throw new Error('the file is no PDF');
    return [...pdf.matchAll(/\/MediaBox\s*\[/g)].length;
  };
  await task('W1 登录 → 填写单据 → 新建填写式模板 → 加下拉字段 → 发布 → 去填写 → 下载 PDF', async () => {
    await signIn();
    await openPage('fills');
    await waitFor(q('#fills-design'), 'the page', 30000);
    await click('#fills-design');
    await waitFor(q('input[name="lib-flow"][value="blank"]'), 'the questions');
    await click('input[name="lib-flow"][value="blank"]');
    await next();
    await next();
    await waitFor(btnIn('#page-library .dialog-footer', '下一步'), 'the source');
    await next();
    await typeInto('#lib-wizard-name', '送货单');
    await clickBtn('#page-library .dialog-footer', '创建并打开');
    await waitFor(q('#ff-add-document'), 'the designer', 30000);
    await sleep(500);
    await click('#ff-add-document');
    await typeInto('#ff-label', '送货方式');
    await choose(q('#ff-kind'), 'choice', '填什么');
    await typeInto('#ff-options', '自提\n快递');
    await click('#ff-save');
    await waitFor(`document.getElementById('st-field-list').textContent.includes('送货方式')`, 'the field');
    await clickBtn('#page-documents .topbar', '发布');
    await waitFor(`${q('#st-d-publish.open')}`, 'the question');
    await sleep(200);
    await clickBtn('#st-d-publish', '保存并发布');
    await waitFor(`document.getElementById('st-state').textContent.startsWith('已发布')`, 'published', 60000);
    await clickBtn('#page-documents', '去填写');
    await waitFor(q('#fl-image'), 'the picture', 30000);
    const boxes = await evalJs(
      `[...document.querySelectorAll('#fl-form .fl-values [id^=fl-v-]')].map(e=>e.id+' '+e.type)`
    );
    const at = type => '#' + boxes.find(b => b.endsWith(' ' + type)).split(' ')[0];
    await typeInto(at('text'), '上海远方贸易有限公司');
    // The browser's own date field takes keys in the order of its locale: the script sets its text and pays one typed text for it.
    texts++;
    await evalJs(
      `(()=>{const e=${q(at('date'))};e.value='2026-12-27';e.dispatchEvent(new Event('input',{bubbles:true}));e.dispatchEvent(new Event('change',{bubbles:true}));})()`
    );
    await choose(q(at('select-one')), '快递', '送货方式');
    const cells = await evalJs(`[...document.querySelectorAll('#fl-rows tbody input')].map(e=>e.id)`);
    for (const [i, value] of ['纸箱', '1200', '3.25'].entries()) await typeInto('#' + cells[i], value);
    if ((await taken()) !== 1) throw new Error('the file has not one page');
    const sum = await evalJs(`document.querySelector('#fl-rows tfoot').textContent`);
    if (!sum.includes('3900.00')) throw new Error('the total is ' + sum);
  });
  // The precondition of W2: the template is the company's, published by a second person.
  const own = (await api('GET', '/document-templates')).find(t => t.name === '送货单'),
    {config} = await api('GET', '/document-templates/' + own.id + '?version=2'),
    shared = await api('POST', '/team/document-templates', {id: '', expected_version: 0, config});
  await api(
    'POST',
    '/team/document-templates/' + shared.id + '/release',
    {action: 'publish', version: 1, expected_revision: 0},
    colleagueToken
  );
  await task('W2 只读者：登录 → 填写单据 → 从 Excel 一次做两份 → 核对 → 下载 PDF', async () => {
    await leave();
    await signIn(readerToken);
    await openPage('fills');
    await waitFor(q('[data-fill]'), 'the templates', 30000);
    await click('[data-fill]');
    await waitFor(q('#fl-paste-docs'), 'the document');
    await click('#fl-paste-docs');
    await typeInto(
      '#fl-paste-text',
      '客户\t日期\t品名\t数量\t单价\n甲公司\t2026/12/1\t笔\t10\t2\n甲公司\t2026/12/1\t本子\t5\t6.5\n乙公司\t2026/12/2\t尺\t7\t1.2\n'
    );
    await waitFor(`document.getElementById('fl-paste').textContent.includes('会做成 2 份单据')`, 'what it makes');
    await click('#fl-paste-go');
    await waitFor(`document.getElementById('fl-docs').textContent.includes('共 2 份')`, 'the documents');
    const sum = await evalJs(`document.querySelector('#fl-rows tfoot').textContent`);
    if (!sum.includes('52.50')) throw new Error('the total is ' + sum);
    if ((await taken()) !== 2) throw new Error('the file has not two pages');
    const {fills} = await api('GET', '/fills', undefined, readerToken);
    if (fills.length !== 1 || fills[0].document_count !== 2) throw new Error('kept: ' + JSON.stringify(fills));
    if ((await api('GET', '/fills')).fills.some(f => f.id === fills[0].id)) throw new Error('somebody else sees it');
  });
}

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
  await send('Emulation.setFocusEmulationEnabled', {enabled: true});
  await send('Browser.setDownloadBehavior', {behavior: 'deny'}).catch(() => {});
  await send('Emulation.setDeviceMetricsOverride', {width: 1440, height: 900, deviceScaleFactor: 1, mobile: false});
  await send('Page.navigate', {url: base + '/console/'});
  await waitFor(`document.readyState==='complete'&&!!document.getElementById('access-token')`, 'the console');
  await sleep(400);
  await meter();

  if (set === 'team') await teamTasks();
  else if (set === 'reader') await readerTasks();
  else if (set === 'modeler') await modelerTasks();
  else if (set === 'files') await filesTasks();
  else if (set === 'large') await largeTasks();
  else if (set === 'summary') await summaryTasks();
  else if (set === 'print') await printTasks();
  else if (set === 'issue') await issueTasks();
  else if (set === 'fill') await fillTasks();
  else await coreTasks();

  const meterState = await read();
  const out = {
    label: args.label,
    generated: new Date().toISOString(),
    base,
    tasks,
    totals: tasks
      .filter(t => !t.error)
      .reduce(
        (a, t) => ({
          clicks: a.clicks + t.clicks,
          texts: a.texts + t.texts,
          pages: a.pages + t.pages,
          shells: a.shells + t.shells,
          dialogs: a.dialogs + t.dialogs,
          deadEnds: a.deadEnds + t.deadEnds,
        }),
        {clicks: 0, texts: 0, pages: 0, shells: 0, dialogs: 0, deadEnds: 0}
      ),
    log: meterState.log,
  };
  mkdirSync(dirname(args.out), {recursive: true});
  writeFileSync(args.out, JSON.stringify(out, null, 2));
  console.log('| 任务 | 点击 | 输入 | 页面切换 | 壳子切换 | 对话框 | 死胡同 |');
  console.log('|---|---|---|---|---|---|---|');
  for (const t of tasks)
    console.log(
      t.error
        ? `| ${t.name} | 失败：${t.error} |`
        : `| ${t.name} | ${t.clicks} | ${t.texts} | ${t.pages} | ${t.shells} | ${t.dialogs} | ${t.deadEnds} |`
    );
  console.log(
    `| 合计 | ${out.totals.clicks} | ${out.totals.texts} | ${out.totals.pages} | ${out.totals.shells} | ${out.totals.dialogs} | ${out.totals.deadEnds} |`
  );
  return tasks.some(t => t.error) ? 1 : 0;
}
let code = 1;
try {
  code = await main();
} catch (e) {
  console.error('ABORT', e.stack || e);
}
page?.close();
process.exit(code);
