// Real-browser acceptance for the S06-C console shell and dashboard studio (ADR 0008 §4, docs/S06C_SCOPE.md, docs/STUDIO.md "控制台外壳" and "看板"):
// real mouse and keyboard input over the Chrome DevTools Protocol. The console's pages are shown at 1440 px beside the prototype's two non-studio
// screens (IDP_Reporting_Designer_UIUX_V3.0.html: the 单据模板 view, whose header and left column are the shell's specification, and the 数据中心 view),
// alone at 1280, 768 and 390 px in the light and the dark scheme (no horizontal overflow, the contrast of every visible text measured), and a session
// follows: sign in (the workbench is the home since S07-H), the data drawer with the dataset's fields, the workbench (preview, snapshot), the dashboard studio (three widgets, then S21-A's line and pie
// with a title and a full width, the structure panel, save, the versions tab, the publish confirmation, the help), the tasks page, the system page, sign out.
// Visual sameness is judged by a person from the screenshots (docs/STUDIO.md says so); this script measures what it can and records the rest.
// Not part of `npm test`; CI runs it through scripts/ci_browser_evidence.sh (job "browser"). By hand it needs a running reporting-demo started with a dashboard directory, and a Chrome started with
//   --headless=new --remote-debugging-port=<cdp> --user-data-dir=<empty temp dir> --no-proxy-server
// It exits 1 when any check fails or the run aborts, and 2 on bad arguments; report.json is written either way.
// Safety: --base must be loopback because the bearer token is typed into the page. The prototype is served from a loopback port of its own (--proto-port) for the
// duration of the run. The script reads and writes only the page it drives and its own files in --out (PNGs and report.json); it removes nothing else.
// Usage: node scripts/browser_console_s06c.mjs --out DIR --token-file FILE [--proto FILE] [--base http://127.0.0.1:PORT] [--cdp PORT] [--proto-port PORT]
import {readFileSync, writeFileSync, mkdirSync, readdirSync, rmSync} from 'node:fs';
import {createServer} from 'node:http';
import {parseArgs} from 'node:util';
import {join} from 'node:path';
import {
  demoReports,
  publishDemoReports,
  publishLabelReport,
  publishStatementTemplate,
  summaryReport,
} from './demo_reports.mjs';

const usage = why => {
  console.error(
    why +
      '\nusage: --out DIR --token-file FILE [--proto FILE] [--base http://127.0.0.1:PORT] [--cdp PORT] [--proto-port PORT] [--colleague-token-file FILE]'
  );
  process.exit(2);
};
let args;
try {
  ({values: args} = parseArgs({
    options: {
      out: {type: 'string'},
      'token-file': {type: 'string'},
      proto: {type: 'string'},
      base: {type: 'string'},
      cdp: {type: 'string'},
      'proto-port': {type: 'string'},
      'colleague-token-file': {type: 'string'},
    },
    strict: true,
  }));
} catch (e) {
  usage(e.message);
}
if (!args.out || !args['token-file']) usage('--out and --token-file are required');
const base = args.base || 'http://127.0.0.1:7850',
  cdp = args.cdp || '9347',
  protoPort = Number(args['proto-port'] || 7851),
  outDir = args.out;
let baseUrl;
try {
  baseUrl = new URL(base);
} catch {
  usage('--base is not a valid URL');
}
if (baseUrl.protocol !== 'http:' || !['127.0.0.1', 'localhost', '[::1]'].includes(baseUrl.hostname))
  usage('--base must be an http loopback address');
const token = readFileSync(args['token-file'], 'utf8').trim(),
  proto = args.proto ? readFileSync(args.proto) : null; // without --proto (CI: the prototype is not in the repository) the prototype's screens and the side-by-side pairs are skipped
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
const waitFor = async (expr, label, limit = 15000) => {
  const end = Date.now() + limit;
  while (Date.now() < end) {
    if (await evalJs(`Boolean(${expr})`).catch(() => false)) return;
    await sleep(80);
  }
  throw new Error('timeout waiting for: ' + label);
};
const OWN_FILE = /^(proto|console|pair|session|zz-failure)-[\w-]+\.png$|^report\.json$/;
for (const f of readdirSync(outDir)) if (OWN_FILE.test(f)) rmSync(join(outDir, f));
const shots = new Map();
const shot = async name => {
  const data = (await send('Page.captureScreenshot', {format: 'png'})).data;
  shots.set(name, data);
  writeFileSync(join(outDir, name + '.png'), Buffer.from(data, 'base64'));
  console.log('shot', name);
};
const viewport = async (w, h, scheme = 'light', mobile = false) => {
  await send('Emulation.setDeviceMetricsOverride', {width: w, height: h, deviceScaleFactor: 1, mobile});
  await send('Emulation.setEmulatedMedia', {features: [{name: 'prefers-color-scheme', value: scheme}]});
  await sleep(500);
};

// ---- real input -------------------------------------------------------------------------------------------------------------------
const mouse = (type, x, y) =>
  send('Input.dispatchMouseEvent', {
    type,
    x,
    y,
    button: type === 'mouseMoved' ? 'none' : 'left',
    buttons: type === 'mouseReleased' || type === 'mouseMoved' ? 0 : 1,
    clickCount: type === 'mouseMoved' ? 0 : 1,
  });
const KEYS = {
  Escape: [27, 'Escape'],
  Enter: [13, 'Enter'],
  Tab: [9, 'Tab'],
  ArrowDown: [40, 'ArrowDown'],
  ArrowRight: [39, 'ArrowRight'],
};
const key = async (name, shift = false) => {
  const [vk, code] = KEYS[name],
    modifiers = shift ? 8 : 0;
  await send('Input.dispatchKeyEvent', {
    type: 'rawKeyDown',
    key: name,
    code,
    windowsVirtualKeyCode: vk,
    nativeVirtualKeyCode: vk,
    modifiers,
  });
  await send('Input.dispatchKeyEvent', {
    type: 'keyUp',
    key: name,
    code,
    windowsVirtualKeyCode: vk,
    nativeVirtualKeyCode: vk,
    modifiers,
  });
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
  await sleep(80);
};
const q = sel => `document.querySelector(${JSON.stringify(sel)})`;
const click = sel => clickExpr(q(sel), sel);
const btnIn = (scope, text) =>
  `[...document.querySelectorAll(${JSON.stringify(scope + ' button')})].find(b=>(b.getAttribute('aria-label')||b.textContent).trim().startsWith(${JSON.stringify(text)}))`;
const clickBtn = (scope, text) => clickExpr(btnIn(scope, text), scope + ' ' + text);
const typeInto = async (sel, text) => {
  await click(sel);
  await evalJs(`${q(sel)}.select()`);
  await send('Input.insertText', {text});
  await sleep(120);
};
const idle = () => waitFor(`!document.getElementById('preview').disabled`, 'the console is idle', 40000);
// S09-D (ADR 0015 decision 4): the company scope is the source's directory as a picker when the product lists the companies (the demo
// lists 演示公司, chosen already as the one company), the text field of ids otherwise: whichever the page shows is driven.
const chooseCompany = async () => {
  const state = await evalJs(
    `(()=>{const p=document.getElementById('query-companies-picker');if(!p||p.hidden)return 'text';const boxes=[...p.querySelectorAll('input[type=checkbox]')];return boxes.some(b=>b.checked)?'chosen':'listed';})()`
  );
  if (state === 'chosen') return;
  if (state === 'listed')
    await clickExpr(
      `[...document.querySelectorAll('#query-companies-picker .company-option label')].find(l=>l.textContent.includes('company_demo'))`,
      '演示公司'
    );
  else await typeInto('#query-companies', 'company_demo');
};
// The picker as the page shows it: the one company by name with its id as secondary text, chosen, no typed line and no filter.
const PICKER = `(()=>{const p=document.getElementById('query-companies-picker');if(!p||p.hidden)return null;const o=p.querySelector('.company-option'),b=p.getBoundingClientRect();return {name:o&&o.querySelector('.company-name').textContent,id:o&&o.querySelector('.company-id').textContent,chosen:!!o&&o.querySelector('input').checked,typedHidden:document.getElementById('query-companies').hidden,filterHidden:document.getElementById('query-companies-filter').hidden,count:p.querySelectorAll('.company-option').length,left:b.left,right:b.right,width:b.width,inner:innerWidth};})()`;
// S20-B (ADR 0023 decision 5): the query panel's filters and sort (filters.js). What 添加筛选 / 添加排序 offer for a field, a word of a row
// (an operator, a value of a closed list, a direction: its label is clicked), a row's 移除, and the blocks as the page shows them.
const offerOf = (line, field) =>
  `[...document.querySelectorAll('#${line} button')].find(b=>b.dataset.field===${JSON.stringify(field)})`;
const rowOf = (list, field) =>
  `[...document.querySelectorAll('#${list} .narrow-row')].find(r=>r.dataset.field===${JSON.stringify(field)})`;
const wordOf = (list, field, value) =>
  `${rowOf(list, field)}?.querySelector('input[value=${JSON.stringify(value)}]')?.closest('label')`;
const removeOf = (list, field) =>
  `[...(${rowOf(list, field)}?.querySelectorAll('.narrow-tools button')||[])].find(b=>b.getAttribute('aria-label').startsWith('移除'))`;
const NARROW = `(()=>{const b=document.getElementById('query-narrow');if(!b||b.hidden)return null;const box=e=>{const r=e.getBoundingClientRect();return {left:Math.round(r.left),right:Math.round(r.right),width:Math.round(r.width)};};const rows=id=>[...document.querySelectorAll('#'+id+' .narrow-row')].map(r=>({field:r.dataset.field,name:r.querySelector('.narrow-name').textContent,id:r.querySelector('.narrow-id').textContent,words:[...r.querySelectorAll('.narrow-ops label')].map(l=>l.textContent+(l.querySelector('input').checked?'*':'')),values:[...r.querySelectorAll('.narrow-value input')].filter(i=>i.type==='text'||i.checked).map(i=>i.value),...box(r)}));const body=b.closest('.dialog-body');return {filters:rows('query-filter-rows'),sorts:rows('query-sort-rows'),offers:[...b.querySelectorAll('.narrow-offers button')].map(x=>x.textContent),hint:document.getElementById('query-hint').hidden?'':document.getElementById('query-hint').textContent,previewDisabled:document.getElementById('preview').disabled,snapshotDisabled:document.getElementById('snapshot').disabled,previewTitle:document.getElementById('preview').title,scrolls:body?body.scrollWidth>body.clientWidth+1:false,inner:innerWidth,...box(b)};})()`;
// A studio or the centre hides the console's navigation: the way out is their own wordmark, as a person would take it.
// S07-A: the application rail is on every shell, so a page is one click away from anywhere.
// On a phone the rail is a drawer behind the menu button (ADR 0037).
const openRail = async () => {
  if (await evalJs(`!!document.getElementById('nav-toggle').offsetParent`)) {
    await click('#nav-toggle');
    await sleep(300);
  }
};
const nav = async page => {
  if (page === 'tasks' && (await evalJs(`!!document.querySelector('[data-panel="tasks"]')`))) {
    await evalJs(
      `document.querySelectorAll('.sh-overlay').forEach(o=>{if(!o.hidden)o.querySelector('[data-act=close]').click();})`
    );
    await openRail();
    await click('.app-rail [data-panel="tasks"]');
    await waitFor(`!document.getElementById('sh-d-tasks').hidden`, 'the tasks panel');
    await sleep(250);
    return;
  }
  await evalJs(
    `document.querySelectorAll('.sh-overlay').forEach(o=>{if(!o.hidden)o.querySelector('[data-act=close]').click();})`
  );
  await openRail();
  await click(`.app-rail [data-page="${page}"]`);
  await waitFor(`!document.getElementById('page-${page}').hidden`, 'page ' + page);
  await sleep(250);
};
// The document, and in the dashboard studio each panel's own content (a closed drawer sits off-screen by a transform inside the studio's overflow:hidden box; that is not overflow a person sees).
const overflow = () =>
  evalJs(
    `(()=>{const d=document.documentElement,on=document.body.classList.contains('board-on');const panels=on?['bd-desk','bd-sidebar','bd-inspector','bd-studio'].map(id=>{const e=document.getElementById(id);const inner=id==='bd-studio'?[e.querySelector('.topbar'),e.querySelector('.statusbar')]:[e];return [id,...inner.map(x=>[x.scrollWidth,x.clientWidth])];}):[];const bad=panels.some(p=>p.slice(1).some(([s,c])=>s>c+1));return {doc:[d.scrollWidth,d.clientWidth],panels,over:d.scrollWidth>d.clientWidth+1||bad};})()`
  );
const api = (method, path, body) =>
  evalJs(
    `(async()=>{const r=await fetch('/api/reporting/v1'+${JSON.stringify(path)},{method:${JSON.stringify(method)},headers:{Authorization:'Bearer '+${JSON.stringify(token)},'Content-Type':'application/json'},body:${body === undefined ? 'undefined' : JSON.stringify(JSON.stringify(body))}});const t=await r.text();return {status:r.status,body:t?JSON.parse(t):null};})()`
  );

// The contrast of every visible text of the page against the colour behind it (WCAG ratio; the colour behind is composited from the ancestors' fills).
// Decorative glyphs (aria-hidden), screen-reader-only text, hidden sections, closed dialogs and disabled controls are left out.
const AUDIT = `(()=>{
const parse=c=>{const m=c.match(/rgba?\\(([^)]+)\\)/);if(!m)return null;const p=m[1].split(/[ ,\\/]+/).filter(Boolean).map(Number);return {r:p[0],g:p[1],b:p[2],a:p.length>3?p[3]:1};};
const lum=c=>{const f=v=>{v/=255;return v<=.03928?v/12.92:Math.pow((v+.055)/1.055,2.4);};return .2126*f(c.r)+.7152*f(c.g)+.0722*f(c.b);};
const over=(t,b)=>({r:t.r*t.a+b.r*(1-t.a),g:t.g*t.a+b.g*(1-t.a),b:t.b*t.a+b.b*(1-t.a),a:1});
const bgOf=el=>{const layers=[];for(let e=el;e;e=e.parentElement){const c=parse(getComputedStyle(e).backgroundColor);if(c&&c.a>0){layers.push(c);if(c.a>=1)break;}}let out=layers.length&&layers[layers.length-1].a>=1?layers.pop():parse(getComputedStyle(document.documentElement).backgroundColor)||{r:255,g:255,b:255,a:1};for(let i=layers.length-1;i>=0;i--)out=over(layers[i],out);return out;};
const out=[],root=document.body,walker=document.createTreeWalker(root,NodeFilter.SHOW_TEXT),seen=new Set();let n;
const controls=root.querySelectorAll('input,select,textarea');
const visible=el=>{const cs=getComputedStyle(el);if(cs.visibility==='hidden'||cs.display==='none')return false;const b=el.getBoundingClientRect();return b.width>0&&b.height>0&&b.right>0&&b.bottom>0&&b.left<innerWidth&&b.top<innerHeight*4;};
// The content of a closed <details> (other than its summary) is not on screen; a newer Chrome keeps it as skipped content whose boxes still report a size, so it is left out by name.
const closedDetails=el=>{for(let d=el.closest('details');d;d=d.parentElement?d.parentElement.closest('details'):null){if(!d.open){const s=d.querySelector(':scope > summary');if(!(s&&s.contains(el)))return true;}}return false;};
const audit=(el,t)=>{if(!visible(el))return;const cs=getComputedStyle(el);const fg=parse(cs.color),bg=bgOf(el),f2=over({...fg,a:fg.a*(parseFloat(cs.opacity)||1)},bg),L1=lum(f2),L2=lum(bg),r=(Math.max(L1,L2)+.05)/(Math.min(L1,L2)+.05);out.push({text:String(t).slice(0,28),ratio:Math.round(r*100)/100,size:cs.fontSize,disabled:!!el.closest('button:disabled,[aria-disabled="true"],:disabled'),id:el.id||String(el.className).slice(0,24)});};
while(n=walker.nextNode()){const t=n.nodeValue.trim();if(!t)continue;const el=n.parentElement;if(seen.has(el))continue;seen.add(el);
 if(el.closest('svg')||el.closest('.sr-only')||el.closest('[hidden]')||el.closest('[aria-hidden="true"]')||el.closest('.empty-icon')||el.closest('noscript')||el.closest('.overlay:not(.open)')&&!el.closest('#page-dashboard')||el.closest('.connection-overlay')&&document.getElementById('connection-overlay').hidden)continue;
 if(el.closest('[inert]')||closedDetails(el))continue;
 audit(el,t);}
for(const c of controls){if(c.closest('[hidden]')||c.closest('[inert]')||closedDetails(c))continue;if(c.tagName==='SELECT'&&c.selectedOptions[0])audit(c,c.selectedOptions[0].text);else if(c.value)audit(c,c.value);}
const bad=out.filter(o=>o.ratio<4.5&&!o.disabled);return {total:out.length,failing:bad.length,worst:bad.sort((a,b)=>a.ratio-b.ratio).slice(0,12)};})()`;
const contrast = async (name, least = 10) => {
  const r = await evalJs(AUDIT);
  evidence['contrast ' + name] = r;
  check(`contrast of every visible text ≥ 4.5:1 (${name})`, r.failing === 0 && r.total > least, r);
};

// ADR 0014 decision 10, held like the task baseline (these may go down, never up): the smallest visible interface text is 11px
// (captions and help lines), and only letter-spaced uppercase eyebrows, badges, the rail's and tool rails' labels and keyboard hints
// may be 10px; nothing is smaller. The canvas drawing (the paper and its rulers) is not interface text. And the main content of a shell begins within the top quarter of a 900px
// viewport: 225px, measured as the top of the workbench's query panel, the document studio's canvas area and the dashboard's desk.
const SMALL_ALLOWED =
  '.eyebrow,.library-eyebrow,.wordmark small,.pill,.badge,.state-badge,.nav-count,.nav-item small,.nav-item b,.rail-help,.toolrail small,kbd,.ribbon-tip,.canvas-hint,.environment';
const LEGIBILITY = `(()=>{const closedDetails=el=>{for(let d=el.closest('details');d;d=d.parentElement?d.parentElement.closest('details'):null){if(!d.open){const s=d.querySelector(':scope > summary');if(!(s&&s.contains(el)))return true;}}return false;};
const vis=e=>{const b=e.getBoundingClientRect();const cs=getComputedStyle(e);return b.width>0&&b.height>0&&cs.visibility!=='hidden'&&cs.opacity!=='0'&&!e.closest('[hidden]')&&!e.closest('[inert]')&&!e.closest('svg')&&!e.closest('.cv-panel,.cv-scroll,#st-ruler,.ruler')&&!closedDetails(e);};
let min=99,minText='',minSmall=99,minSmallText='';const sizes={};
for(const e of document.querySelectorAll('body *')){if(!vis(e))continue;if(![...e.childNodes].some(n=>n.nodeType===3&&n.nodeValue.trim()))continue;const s=parseFloat(getComputedStyle(e).fontSize);if(!s)continue;sizes[s]=(sizes[s]||0)+1;
 if(e.closest(${JSON.stringify(SMALL_ALLOWED)})){if(s<minSmall){minSmall=s;minSmallText=e.textContent.trim().slice(0,30);}}else if(s<min){min=s;minText=e.textContent.trim().slice(0,30)+' <'+(e.id||e.className)+'>';}}
const top=sel=>{const e=document.querySelector(sel);return e?Math.round(e.getBoundingClientRect().top):null;};
return {min,minText,minSmall,minSmallText,sizes,starts:{workbench:top('#page-workspace:not([hidden]) .query-panel'),studio:top('#page-documents:not([hidden]) .ruler'),dashboard:top('#page-dashboard:not([hidden]) #bd-desk:not([hidden]), #page-dashboard:not([hidden]) #bd-start:not([hidden])')}};})()`;
const legibility = async (name, shell) => {
  const r = await evalJs(LEGIBILITY);
  evidence['legibility ' + name] = r;
  check(
    `legibility (${name}): the smallest text ≥ 11px outside eyebrows, badges, rail labels and hints, and ≥ 10px anywhere`,
    r.min >= 11 && r.minSmall >= 10,
    r
  );
  if (shell)
    check(
      `content begins within the top quarter at 1440×900 (${name}): ≤ 225px`,
      r.starts[shell] !== null && r.starts[shell] <= 225,
      r.starts
    );
};

// A composite of two screenshots side by side (the prototype left, the console right), drawn on the page's own canvas.
async function pair(name, left, right) {
  if (!proto) return;
  const png = await evalJs(
    `(async()=>{const load=d=>new Promise((res,rej)=>{const i=new Image();i.onload=()=>res(i);i.onerror=rej;i.src='data:image/png;base64,'+d;});const a=await load(${JSON.stringify(shots.get(left))}),b=await load(${JSON.stringify(shots.get(right))});const c=document.createElement('canvas');c.width=a.width+b.width+20;c.height=Math.max(a.height,b.height);const x=c.getContext('2d');x.fillStyle='#888';x.fillRect(0,0,c.width,c.height);x.drawImage(a,0,0);x.drawImage(b,a.width+20,0);return c.toDataURL('image/png').split(',')[1];})()`
  );
  writeFileSync(join(outDir, name + '.png'), Buffer.from(png, 'base64'));
  console.log('shot', name);
}

const PAGES = ['reports', 'workspace', 'boards', 'dashboard', 'issue', 'tasks', 'system'];
let protoServer;
async function main() {
  if (proto) {
    protoServer = createServer((req, res) => {
      res.writeHead(200, {'content-type': 'text/html; charset=utf-8'});
      res.end(proto);
    });
    await new Promise((res, rej) => {
      protoServer.once('error', rej);
      protoServer.listen(protoPort, '127.0.0.1', res);
    });
  }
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
  await viewport(1440, 900);

  // ---- the prototype's two non-studio screens: the library (the shell's specification) and the data centre --------------------------
  let protoGeo = null;
  if (proto) {
    await send('Page.navigate', {url: `http://127.0.0.1:${protoPort}/`});
    await waitFor(`document.readyState==='complete'&&!!document.querySelector('.ribbon-tabs')`, 'the prototype');
    await sleep(900);
    await evalJs(`document.querySelector('.toolrail [data-act="library"]').click()`);
    await sleep(900);
    await shot('proto-library');
    protoGeo = await evalJs(
      `(()=>{const r=s=>{const e=document.querySelector(s);if(!e)return null;const b=e.getBoundingClientRect();return {x:b.left,y:b.top,w:b.width,h:b.height};};return {header:r('.library-header'),side:r('.catalog-sidebar'),top:r('.catalog-top')};})()`
    );
    evidence.prototypeGeometry = protoGeo;
    await evalJs(
      `(()=>{const b=[...document.querySelectorAll('.library-header button')].find(b=>b.textContent.trim().startsWith('数据中心'));if(b)b.click();})()`
    );
    await sleep(900);
    const dcShown = await evalJs(`(()=>{const v=document.getElementById('dataCenterView');return !!v&&!v.hidden;})()`);
    check('the prototype opens its 数据中心 view from the library header', dcShown, dcShown);
    await shot('proto-datacenter');
    evidence.prototypeDataCentre = await evalJs(
      `(()=>{const r=s=>{const e=document.querySelector(s);if(!e)return null;const b=e.getBoundingClientRect();return {x:b.left,y:b.top,w:b.width,h:b.height};};return {sidebar:r('#dataCenterView .dc-sidebar'),main:r('#dataCenterView .dc-main'),head:r('#dataCenterView .dc-page-head')};})()`
    );
  } else evidence.prototype = 'skipped: no --proto';

  // ---- the console: the sign-in card --------------------------------------------------------------------------------------------------
  await send('Page.navigate', {url: base + '/console/'});
  await waitFor(`document.readyState==='complete'&&!!document.getElementById('access-token')`, 'the console');
  await sleep(400);
  await evalJs(`window.addEventListener('error',e=>{(window.__errors||(window.__errors=[])).push(e.message);})`);
  check(
    'the sign-in card: the wordmark, 登录, a password field, 登录; the shell behind is inert',
    await evalJs(
      `(()=>{const c=document.querySelector('.connection-card');return c.querySelector('h1').textContent==='登录'&&/IDP REPORTING\\s*DOCUMENT PLATFORM/.test(c.querySelector('.wordmark').textContent.replace(/\\s+/g,' '))&&document.getElementById('access-token').type==='password'&&document.getElementById('connect-button').textContent.trim()==='登录'&&document.querySelector('.shell').inert===true;})()`
    )
  );
  await shot('console-00-signin');
  await contrast('sign-in 1440 light', 3);
  await typeInto('#access-token', token);
  await clickBtn('.connection-card', '登录');
  await waitFor(
    `document.getElementById('connection-overlay').hidden&&document.getElementById('query-dataset').options.length>0`,
    'signed in',
    30000
  );
  await sleep(400);

  // ---- S28-C: the first page is the reports. Nothing is published yet: the page says what will be here and offers the workbench ---------
  check(
    "a sign-in lands on the reports (S28-C): the rail's first entry is active, the header names the page, the empty list offers the workbench",
    await evalJs(
      `!document.getElementById('page-reports').hidden&&document.querySelector('.app-rail [aria-current="page"]').dataset.page==='reports'&&document.getElementById('shell-label').textContent==='报表'&&!!document.getElementById('reports-to-workspace')`
    ),
    await evalJs(`document.getElementById('page-reports').innerText.slice(0,300)`)
  );
  await shot('console-01a-reports-empty');
  await contrast('the empty list of reports 1440 light', 3);
  await click('#reports-to-workspace');
  await waitFor(`!document.getElementById('page-workspace').hidden`, 'the workbench');
  await sleep(300);

  // ---- the shell at 1440, beside the prototype's library and data centre ----------------------------------------------------------------
  const geo = await evalJs(
    `(()=>{const r=s=>{const b=document.querySelector(s).getBoundingClientRect();return {x:b.left,y:b.top,w:b.width,h:b.height};};return {header:r('.console-header'),rail:r('.app-rail'),heading:r('#page-workspace .page-heading'),logout:r('#logout')};})()`
  );
  evidence.geometry = geo;
  check(
    "geometry at 1440: header 56 px (S09-B, ADR 0014 decision 2; it was the prototype's 68), the rail a list of names, 196 px, beside a page that is read (ADR 0037; it was 56 px of icons), content 34 px from it",
    geo.header.h === 56 && geo.rail.w === 196 && geo.rail.x === 0 && Math.abs(geo.heading.x - 230) <= 1,
    {geo, protoGeo}
  );
  check(
    'the navigation (ADR 0037): what one reads, what one makes, what one manages, each by the name of its page; a studio only while something is open in it; the workbench active',
    await evalJs(
      `(()=>{const n=document.querySelector('nav.app-rail[aria-label="主导航"]');const rows=[...n.querySelectorAll('.nav-item')].map(b=>b.getAttribute('aria-label'));return JSON.stringify(rows)===JSON.stringify(['报表','自助查询','看板','打开的看板','出具单据','填写单据','标签','定时报表','任务与下载','单据模板','正在编辑的模板','数据集','操作记录','连接与权限','系统状态'])&&document.getElementById('nav-dashboard').hidden&&document.getElementById('nav-documents').hidden&&n.querySelector('[aria-current="page"]').dataset.page==='workspace'&&!document.getElementById('page-workspace').hidden;})()`
    ),
    await evalJs(
      `[...document.querySelectorAll('.app-rail .nav-item')].map(b=>[b.getAttribute('aria-label'),b.hidden])`
    )
  );
  check(
    'the header: the page named 自助查询 (S09-C), the environment tag, the identity, 退出; the empty workbench says what to do and offers nothing to do with a result',
    await evalJs(
      `document.getElementById('shell-label').textContent==='自助查询'&&!document.getElementById('result-empty').hidden&&document.getElementById('result-tools').hidden&&document.getElementById('sh-data-chip').hidden&&document.querySelector('.console-header .environment').textContent==='演示数据'&&document.getElementById('actor-label').textContent.length>0&&!document.getElementById('logout').disabled`
    )
  );
  await shot('console-01-home');
  await legibility('workbench 1440', 'workbench');
  await pair('pair-shell', 'proto-library', 'console-01-home');
  check('no horizontal overflow at 1440 (light)', !(await overflow()).over, await overflow());
  await contrast('home 1440 light');
  // The columns of the chosen dataset (S07-H), folded under 关于这个数据集 (ADR 0037).
  await click('.query-facts > summary');
  await waitFor(`!document.getElementById('sh-fields-list').hidden`, 'the fields of the dataset');
  await sleep(250);
  check(
    "关于这个数据集 lists the chosen dataset's columns, types and currencies, and 刷新目录",
    await evalJs(
      `(()=>{const l=document.getElementById('sh-fields-list');return l.querySelectorAll('.column-line').length===4&&/小数 · CNY/.test(l.textContent)&&/receivables\\.aging · v1\\.0\\.0/.test(document.getElementById('sh-fields-meta').textContent)&&document.getElementById('refresh-catalog').closest('.query-facts')!==null;})()`
    )
  );
  await shot('console-02-data-fields');
  await pair('pair-datacenter', 'proto-datacenter', 'console-02-data-fields');
  await contrast('the fields of the dataset 1440 light');
  await click('.query-facts > summary');
  // 看板 is a list (ADR 0037): none yet, and one button to make the first.
  await nav('boards');
  await waitFor(
    `/还没有看板/.test(document.getElementById('boards-empty').textContent)`,
    'the empty list of dashboards'
  );
  check(
    'the list of dashboards before the first: it says what a dashboard is, and 新建看板 asks for a name and a dataset',
    await evalJs(
      `document.getElementById('shell-label').textContent==='看板'&&!document.getElementById('boards-new').disabled&&document.getElementById('boards-form').hidden`
    )
  );
  await shot('console-05-dashboards');
  await contrast('dashboards 1440 light', 3);
  await legibility('dashboards 1440');
  await nav('workspace');
  await shot('console-03-workbench');
  await contrast('workbench 1440 light');

  // ---- the session: the workbench ----------------------------------------------------------------------------------------------------
  await nav('workspace');
  check(
    'the workbench has the dataset selected',
    await evalJs(
      `document.getElementById('query-dataset').value==='receivables.aging@1.0.0'&&document.querySelector('.app-rail [aria-current="page"]').dataset.page==='workspace'`
    )
  );
  // S09-D (ADR 0015 decision 4): the company scope is the source's directory as a picker, open on the page: 演示公司 by name with company_demo
  // as secondary text, chosen as the one company listed; a complete directory has no typed line, one company no filter.
  const picker1440 = await evalJs(PICKER);
  check(
    'the company picker at 1440: 演示公司 by name, company_demo as secondary text, chosen; no typed line, no filter for one company',
    !!picker1440 &&
      picker1440.name === '演示公司' &&
      picker1440.id === 'company_demo' &&
      picker1440.chosen &&
      picker1440.typedHidden &&
      picker1440.filterHidden &&
      picker1440.count === 1 &&
      picker1440.width > 0,
    picker1440
  );
  await shot('console-03a-company-picker');
  await contrast('company picker 1440 light');
  check('no horizontal overflow with the picker at 1440', !(await overflow()).over, await overflow());
  // S20-B (ADR 0023 decision 5): the filters and the sort, open on the page between the panel's meta line and its actions. What the
  // dataset declares is offered by label; a filter without a value holds the query and says why; then two filters (a closed list, a
  // number typed in the column's form) and a sort key, in the light and the dark scheme; the narrowed preview; and 移除 gives the
  // whole dataset back for the checks that follow.
  await chooseCompany();
  const narrow0 = await evalJs(NARROW);
  check(
    'the query panel offers the filters and the sorts the dataset declares, by label, and nothing is chosen for the person',
    !!narrow0 &&
      JSON.stringify(narrow0.offers) === JSON.stringify(['客户', '账龄区间', '应收余额', '应收余额', '客户']) &&
      narrow0.filters.length === 0 &&
      narrow0.sorts.length === 0 &&
      narrow0.hint === '' &&
      !narrow0.previewDisabled,
    narrow0
  );
  await clickExpr(offerOf('query-filter-add', 'aging.bucket'), '添加筛选：账龄区间');
  const waiting = await evalJs(NARROW);
  check(
    'a filter without a value holds 快速预览 and 创建快照; their title and the line beside them say why',
    waiting.filters.length === 1 &&
      waiting.previewDisabled &&
      waiting.snapshotDisabled &&
      waiting.hint === '筛选“账龄区间”还没有值：填写或移除它才能查询。' &&
      waiting.previewTitle === waiting.hint,
    waiting
  );
  await shot('console-03c-filter-waiting');
  await contrast('a filter waiting for its value 1440 light');
  await clickExpr(wordOf('query-filter-rows', 'aging.bucket', 'in'), '属于');
  await clickExpr(wordOf('query-filter-rows', 'aging.bucket', '1_30'), '1_30');
  await clickExpr(wordOf('query-filter-rows', 'aging.bucket', '31_60'), '31_60');
  await clickExpr(offerOf('query-filter-add', 'ar.open_balance'), '添加筛选：应收余额');
  await clickExpr(wordOf('query-filter-rows', 'ar.open_balance', 'le'), '不大于');
  await typeInto('#query-filter-rows .narrow-row[data-field="ar.open_balance"] .narrow-value input', '100.005');
  const malformed = await evalJs(NARROW);
  check(
    "a number that is not in the column's form holds the query and says the form",
    malformed.previewDisabled && malformed.hint === '筛选“应收余额”的值须是数字，最多 2 位小数，例如 100.00。',
    malformed
  );
  await typeInto(
    '#query-filter-rows .narrow-row[data-field="ar.open_balance"] .narrow-value input',
    '9007199254740893.00'
  );
  await clickExpr(offerOf('query-sort-add', 'ar.open_balance'), '添加排序：应收余额');
  await clickExpr(wordOf('query-sort-rows', 'ar.open_balance', 'desc'), '降序');
  await sleep(150);
  const narrow1 = await evalJs(NARROW);
  check(
    'two filter rows and a sort key at 1440: the field by its label with the id as secondary text, the declared operators as words with the chosen one marked, the values, inside the panel',
    narrow1.filters.length === 2 &&
      narrow1.filters[0].name === '账龄区间' &&
      narrow1.filters[0].id === 'aging.bucket' &&
      JSON.stringify(narrow1.filters[0].words) === JSON.stringify(['等于', '属于*']) &&
      JSON.stringify(narrow1.filters[0].values) === JSON.stringify(['1_30', '31_60']) &&
      narrow1.filters[1].name === '应收余额' &&
      narrow1.filters[1].id === 'ar.open_balance' &&
      JSON.stringify(narrow1.filters[1].words) === JSON.stringify(['小于', '不大于*', '大于', '不小于', '介于']) &&
      JSON.stringify(narrow1.filters[1].values) === JSON.stringify(['9007199254740893.00']) &&
      narrow1.sorts.length === 1 &&
      narrow1.sorts[0].name === '应收余额' &&
      JSON.stringify(narrow1.sorts[0].words) === JSON.stringify(['升序', '降序*']) &&
      JSON.stringify(narrow1.offers) === JSON.stringify(['客户', '客户']) &&
      narrow1.hint === '' &&
      !narrow1.previewDisabled &&
      [...narrow1.filters, ...narrow1.sorts].every(r => r.left >= narrow1.left && r.right <= narrow1.right + 1) &&
      narrow1.right <= narrow1.inner,
    narrow1
  );
  await shot('console-03d-filters-and-sort');
  await contrast('filters and sort 1440 light');
  await legibility('workbench with filters and sort 1440');
  check('no horizontal overflow with the filters and the sort at 1440', !(await overflow()).over, await overflow());
  // The scheme changes while another page is shown, as in the dark pass at the end of this script. The layout designer below the
  // panel is a closed <details>: Chrome restyles what it does not render only when something reads it, so after a change made with
  // the workbench on screen the audit's own reading starts the 0.15 s background transition of the designer's buttons and measures
  // its first frame, the new scheme's text on the old scheme's fill (1.22:1, on something nobody sees). The rows stay in the panel.
  const schemeOf = async scheme => {
    await nav('system');
    await viewport(1440, 900, scheme);
    await nav('workspace');
  };
  await schemeOf('dark');
  const narrowDark1440 = await evalJs(NARROW);
  check(
    'the rows are still in the panel in the dark scheme, inside it',
    !!narrowDark1440 &&
      narrowDark1440.filters.length === 2 &&
      narrowDark1440.sorts.length === 1 &&
      [...narrowDark1440.filters, ...narrowDark1440.sorts].every(
        r => r.left >= narrowDark1440.left && r.right <= narrowDark1440.right + 1
      ),
    narrowDark1440
  );
  await contrast('filters and sort 1440 dark');
  check(
    'no horizontal overflow with the filters and the sort at 1440 dark',
    !(await overflow()).over,
    await overflow()
  );
  await shot('console-1440-dark-filters-and-sort');
  await schemeOf('light');
  await clickBtn('#page-workspace', '快速预览');
  await waitFor(
    `!document.getElementById('result-table-wrap').hidden&&!document.getElementById('preview').disabled`,
    'the narrowed preview',
    30000
  );
  const narrowedResult = await evalJs(
    `({rows:[...document.querySelectorAll('#result-table tbody tr')].map(r=>r.cells[0].textContent),card:document.querySelector('#result-summary small').textContent,total:document.querySelector('#result-summary strong').textContent,chip:document.getElementById('sh-data-text').textContent,subtitle:document.getElementById('result-subtitle').textContent,evidence:[...document.getElementById('result-evidence').children].map(s=>s.textContent).slice(0,4)})`
  );
  check(
    'the narrowed preview: the rows of the two buckets, the largest balance first; the total is theirs and its card says so; the chip, the subtitle and the evidence line say the scope',
    JSON.stringify(narrowedResult.rows) === JSON.stringify(['customer_c', 'customer_b']) &&
      narrowedResult.card === '应收余额 · 筛选后范围合计 / CNY' &&
      narrowedResult.total === '9,007,199,254,740,892.76' &&
      /^应收余额 · 演示公司 · \d{4}-\d{2}-\d{2} · 2 个筛选 · 按应收余额降序$/.test(narrowedResult.chip) &&
      narrowedResult.subtitle === '当前显示 2 行 · 这就是全部 · 已按 2 个筛选缩小范围，合计是筛选后的范围' &&
      JSON.stringify(narrowedResult.evidence) ===
        JSON.stringify([
          '范围已缩小：行与合计只含符合全部筛选的数据',
          '筛选：账龄区间 属于 1_30、31_60',
          '筛选：应收余额 不大于 9007199254740893.00',
          '排序：按应收余额降序',
        ]),
    narrowedResult
  );
  await shot('console-03e-narrowed-preview');
  await contrast('narrowed preview 1440 light');
  check('no horizontal overflow with the narrowed preview at 1440', !(await overflow()).over, await overflow());
  for (const [list, field] of [
    ['query-filter-rows', 'aging.bucket'],
    ['query-filter-rows', 'ar.open_balance'],
    ['query-sort-rows', 'ar.open_balance'],
  ])
    await clickExpr(removeOf(list, field), '移除 ' + field);
  const narrow2 = await evalJs(NARROW);
  check(
    '移除 takes the rows away, and the narrowed result with them: the whole dataset is the query again',
    narrow2.filters.length === 0 &&
      narrow2.sorts.length === 0 &&
      narrow2.offers.length === 5 &&
      (await evalJs(`document.getElementById('result-tools').hidden&&!document.getElementById('result-empty').hidden`)),
    narrow2
  );
  await clickBtn('#page-workspace', '快速预览');
  await waitFor(
    `!document.getElementById('result-table-wrap').hidden&&!document.getElementById('preview').disabled`,
    'preview',
    30000
  );
  check(
    'the preview: 快速预览 badge, rows in the table, the total card',
    await evalJs(
      `document.getElementById('result-kind').textContent==='快速预览'&&document.querySelectorAll('#result-table tbody tr').length===3&&document.querySelector('#result-summary strong').textContent==='9,007,199,254,740,993.01'`
    )
  );
  check(
    'the data chip names the company (S09-D), the id in the title only',
    await evalJs(
      `/^应收余额 · 演示公司 · \\d{4}-\\d{2}-\\d{2}$/.test(document.getElementById('sh-data-text').textContent)&&!/company_demo/.test(document.getElementById('sh-data-text').textContent)`
    ),
    await evalJs(`document.getElementById('sh-data-text').textContent`)
  );
  await clickBtn('#page-workspace', '查询');
  await waitFor(
    `document.getElementById('result-kind').textContent==='已取数'&&!document.getElementById('export').disabled`,
    'snapshot',
    60000
  );
  await sleep(400);
  await shot('console-04-workbench-snapshot');
  await contrast('workbench snapshot 1440 light');
  check(
    'the query: all of the rows, the pager, and what one can do with them',
    await evalJs(
      `document.getElementById('result-kind').textContent==='已取数'&&document.getElementById('result-kind').hidden&&!document.getElementById('result-pager').hidden&&!document.getElementById('result-tools').hidden&&document.getElementById('task-count').hidden`
    )
  );
  // S07-G (ADR 0011): the layout designer's bar; 发布 with nothing saved opens 发布前确认 offering 保存并发布, in the centred frame of the shell.
  await click('#report-designer > summary');
  await sleep(200);
  check(
    "the layout designer's bar: 保存, 发布, 历史 (S09-F) and the 草稿 badge",
    await evalJs(
      `[...document.querySelectorAll('#report-designer .designer-bar button')].map(b=>b.textContent.trim()).join(',')==='保存,发布,历史'&&document.getElementById('layout-state').textContent==='草稿'`
    )
  );
  await clickBtn('#report-designer .designer-bar', '发布');
  await waitFor(`!document.getElementById('ly-d-publish').hidden`, 'the layout publish confirmation', 20000);
  await sleep(250);
  check(
    '发布 with nothing saved offers 保存并发布 and holds the focus',
    await evalJs(
      `document.getElementById('ly-publish-confirm').textContent==='保存并发布'&&!!document.activeElement.closest('#ly-d-publish')&&document.querySelector('.shell').inert`
    )
  );
  await shot('console-04a-layout-publish');
  await contrast('layout publish confirmation 1440 light');
  await clickBtn('#ly-d-publish', '保存并发布');
  await waitFor(`document.getElementById('layout-state').textContent==='已发布 v1'`, 'the layout published', 30000);
  await idle();
  await sleep(200);
  await clickBtn('#report-designer .designer-bar', '历史');
  await waitFor(`document.getElementById('ly-version-list').children.length===1`, 'the layout version dialog', 20000);
  await idle();
  await sleep(250);
  check(
    "the layout's 历史 lists v1 as 已发布 and 当前打开, and says the current publication (S09-F)",
    await evalJs(
      `[...document.querySelectorAll('#ly-version-list .pill')].map(p=>p.textContent).join(',')==='已发布,当前打开'&&document.getElementById('ly-version-note').textContent==='当前发布：v1'&&document.getElementById('ly-ver-restore').textContent==='打开'&&document.getElementById('layout-server-new').textContent==='复制为新表格样式'`
    )
  );
  await shot('console-04b-layout-versions');
  await contrast('layout version dialog 1440 light');
  await key('Escape');
  await sleep(150);

  // S23-B (ADR 0024 decision 5): the designer formats the table report. A title and a footnote, 余额 as the metric's label with its format
  // (parentheses for negatives, a dash for zero), subtotals by customer and one mark on negative balances; saved as version 2, the table shows
  // what the workbook prints: the title above, the labels, (0.24) in a marked cell with the exact value as its tooltip, a 小计 row after each
  // customer, the note that the screen groups the rows it shows, and 导出 Excel names the saved version. The designer stays open from here on,
  // so the later passes (1440 dark; 1280, 768 and 390 in both schemes) look at its controls and at the formatted table too.
  const designerRow = label =>
    `[...document.querySelectorAll('#designer-columns .designer-row')].find(r=>r.querySelector('label')?.textContent===${JSON.stringify(label)})`;
  const pick = async (expr, value) => {
    await evalJs(
      `(()=>{const s=${expr};s.value=${JSON.stringify(value)};s.dispatchEvent(new Event('change',{bubbles:true}));})()`
    );
    await sleep(120);
  };
  const typeExpr = async (expr, text) => {
    await clickExpr(expr, text);
    await evalJs(`${expr}.select()`);
    await send('Input.insertText', {text});
    await sleep(120);
  };
  await typeInto('#layout-title', '应收账龄报表');
  await typeInto('#layout-footnote', '金额为账面值，未做汇率换算。');
  await typeExpr(`${designerRow('应收余额')}.querySelector('input[type=text]')`, '余额');
  await pick(`${designerRow('应收余额')}.querySelectorAll('.designer-format select')[0]`, 'parentheses');
  await pick(`${designerRow('应收余额')}.querySelectorAll('.designer-format select')[1]`, 'dash');
  await pick(`document.getElementById('layout-subtotals')`, 'customer.id');
  await clickBtn('#report-designer', '添加规则');
  await sleep(150);
  const ruleSelect = n => `document.querySelector('#layout-marks .mark-rule').querySelectorAll('select')[${n}]`;
  await pick(ruleSelect(0), 'ar.open_balance');
  await pick(ruleSelect(1), 'lt');
  await typeExpr(`document.querySelector('#layout-marks .mark-rule input[type=text]')`, '0');
  await pick(ruleSelect(2), 'bad');
  await clickBtn('#report-designer .designer-bar', '保存');
  await waitFor(
    `document.getElementById('layout-server-status').textContent.includes('版本 2')`,
    'the layout saved as version 2',
    30000
  );
  await idle();
  await sleep(200);
  const formatted = await evalJs(
    `(()=>{const t=document.getElementById('result-table');const rows=[...t.tBodies[0].rows];const marked=t.querySelector('td.mark-bad');return {heads:[...t.tHead.rows[0].cells].map(c=>c.textContent),title:document.getElementById('result-layout-title').textContent,footnote:document.getElementById('result-layout-footnote').textContent,noteShown:!document.getElementById('result-layout-note').hidden,subtotals:rows.filter(r=>r.classList.contains('layout-subtotal')).map(r=>[...r.cells].map(c=>c.textContent)),marked:marked&&{text:marked.textContent,title:marked.title},exportTitle:document.getElementById('export').title,state:document.getElementById('layout-state').textContent};})()`
  );
  check(
    'the formatted report (S23-B): the title above the table, 余额 as the label, (0.24) marked with -0.24 as its tooltip, a 小计 row after each of the three customers, the note on screen grouping, and 导出 Excel says it prints version 2',
    formatted.title === '应收账龄报表' &&
      formatted.footnote === '金额为账面值，未做汇率换算。' &&
      formatted.heads.includes('余额') &&
      formatted.marked?.text === '(0.24)' &&
      formatted.marked?.title === '-0.24' &&
      formatted.subtotals.length === 3 &&
      formatted.subtotals.every(r => r.includes('小计')) &&
      formatted.noteShown &&
      /版本 2/.test(formatted.exportTitle),
    formatted
  );
  // The look of it at a width and scheme: the designer with its controls, then the table with its subtotal rows and the marked cell, whose text
  // keeps 4.5:1 on the 差 colour (ADR 0024: the marks are fills behind the regular ink).
  const MARKED = `(()=>{const td=document.querySelector('#result-table td.mark-bad');if(!td)return null;const parse=c=>{const m=c.match(/rgba?\\(([^)]+)\\)/);const p=m[1].split(/[ ,\\/]+/).filter(Boolean).map(Number);return {r:p[0],g:p[1],b:p[2]};};const lum=c=>{const f=v=>{v/=255;return v<=.03928?v/12.92:Math.pow((v+.055)/1.055,2.4);};return .2126*f(c.r)+.7152*f(c.g)+.0722*f(c.b);};const cs=getComputedStyle(td),L1=lum(parse(cs.color)),L2=lum(parse(cs.backgroundColor));const b=td.getBoundingClientRect();return {text:td.textContent,ratio:Math.round((Math.max(L1,L2)+.05)/(Math.min(L1,L2)+.05)*100)/100,visible:b.width>0&&b.top>=0&&b.bottom<=innerHeight,subtotalRows:document.querySelectorAll('#result-table tr.layout-subtotal').length};})()`;
  const layoutLook = async tag => {
    await nav('workspace');
    await evalJs(`document.getElementById('report-designer').scrollIntoView({block:'start'})`);
    await sleep(250);
    const o = await overflow();
    check(`no horizontal overflow with the layout designer and its controls at ${tag}`, !o.over, o);
    await contrast(`layout designer ${tag}`);
    await legibility(`layout designer ${tag}`);
    await shot(`console-layout-designer-${tag}`);
    await evalJs(`document.getElementById('result-layout-title').scrollIntoView({block:'start'})`);
    await sleep(250);
    const m = await evalJs(MARKED);
    check(
      `the formatted table at ${tag}: three 小计 rows, the marked cell (0.24) on screen with contrast ≥ 4.5:1`,
      !!m && m.text === '(0.24)' && m.ratio >= 4.5 && m.visible && m.subtotalRows === 3,
      m
    );
    await contrast(`formatted table ${tag}`);
    await shot(`console-layout-table-${tag}`);
    await evalJs(`scrollTo(0,0)`);
    await sleep(150);
  };
  await layoutLook('1440-light');

  // ---- the session: the dashboard studio ----------------------------------------------------------------------------------------------
  await nav('boards');
  await clickBtn('#page-boards', '新建看板');
  await waitFor(`!!document.querySelector('#boards-dataset option[value]')`, 'the datasets', 30000);
  await typeInto('#boards-name', '每周应收');
  await shot('console-05b-new-dashboard');
  await contrast('new dashboard 1440 light', 3);
  await click('#boards-create');
  await waitFor(
    `!document.getElementById('page-dashboard').hidden&&!document.getElementById('bd-desk').hidden&&!document.getElementById('preview').disabled`,
    'the new dashboard with its data',
    40000
  );
  await sleep(300);
  check(
    'a new dashboard opens with its data: the name, 草稿, the dataset by name in the context bar, the panels and the status bar; the studio stands beside the rail and below the header; the rail has it while it is open',
    await evalJs(
      `(()=>{const s=document.getElementById('bd-studio').getBoundingClientRect(),t=id=>document.getElementById(id).textContent;return document.getElementById('bd-start').hidden&&t('bd-title')==='每周应收'&&t('bd-state')==='还没有保存'&&/^应收余额.* · \\d{4}-\\d{2}-\\d{2}$/.test(t('bd-ctx-source'))&&t('bd-status-source')===t('bd-ctx-source')&&/^应收余额/.test(t('bd-side-dataset'))&&!document.getElementById('nav-dashboard').hidden&&getComputedStyle(document.getElementById('bd-wordmark')).display==='none'&&Math.abs(s.left-68)<=1&&Math.abs(s.top-document.querySelector('.console-header').getBoundingClientRect().bottom)<=1;})()`
    ),
    await evalJs(
      `['bd-title','bd-state','bd-ctx-source','bd-status-source','bd-side-dataset'].map(id=>document.getElementById(id).textContent)`
    )
  );
  await legibility('dashboard studio 1440', 'dashboard');
  // The data drawer from the context bar (S07-A): the query panel moves in and back.
  await click('#bd-ctx-data');
  await waitFor(`!document.getElementById('sh-d-data').hidden`, 'the data drawer');
  await sleep(250);
  check(
    "the context bar opens the data drawer with the workbench's query panel inside, the focus in it",
    await evalJs(
      `document.getElementById('sh-query-slot').contains(document.querySelector('.query-panel'))&&!!document.activeElement.closest('#sh-d-data')&&document.querySelector('.shell').inert`
    ),
    await evalJs(`document.activeElement.id`)
  );
  await shot('console-05c-data-drawer');
  await contrast('data drawer 1440 light');
  await key('Escape');
  await sleep(200);
  check(
    'Esc gives the panel back to the workbench and the focus to the button',
    await evalJs(
      `document.getElementById('sh-d-data').hidden&&document.getElementById('page-workspace').contains(document.querySelector('.query-panel'))&&document.activeElement.id==='bd-ctx-data'`
    )
  );
  await clickBtn('#bd-sidebar', '添加指标卡');
  await clickBtn('#bd-sidebar', '添加明细表');
  await clickBtn('#bd-sidebar', '添加柱状图');
  await sleep(300);
  check(
    'three widgets on the desk, counted in the panel and the status bar',
    await evalJs(
      `document.getElementById('board-widgets').children.length===3&&document.getElementById('bd-status-count').textContent==='3 / 12 个组件'&&document.getElementById('board-count').textContent==='3 / 12 个组件'`
    )
  );
  await legibility('a new dashboard 1440', 'dashboard');
  // S21-A: a line and a pie from the two tools after the bar's; drawn from the snapshot's page (three rows, one of them negative), their
  // legends print the cells' literal values; a title typed into the line's card becomes its heading, and the pie takes the full width.
  // Since S23-B the workbench table is formatted by the saved layout: the literal value is a formatted cell's title, and the 小计 rows are not data.
  await clickBtn('#bd-sidebar', '添加折线图');
  await clickBtn('#bd-sidebar', '添加饼图');
  await sleep(300);
  // ADR 0037: a chart of a frozen result starts as the groups of the whole of it; these two are set back to the page, whose rows are checked here.
  for (const n of [4, 5])
    await evalJs(
      `(()=>{const s=document.querySelector('#board-widgets > article:nth-child(${n}) .board-scope');s.value='';s.dispatchEvent(new Event('change',{bubbles:true}));})()`
    );
  await sleep(300);
  const charts = await evalJs(
    `(()=>{const cards=[...document.getElementById('board-widgets').children],line=cards[3],pie=cards[4];const cells=[...document.querySelectorAll('#result-table tbody tr:not(.layout-subtotal)')].map(r=>(r.cells[2].title||r.cells[2].textContent).replaceAll(',',''));const values=el=>[...el.querySelectorAll('.board-legend strong')].map(s=>s.textContent.replaceAll(',',''));return {count:cards.length,status:document.getElementById('bd-status-count').textContent,cells,points:line?line.querySelectorAll('.board-line circle.board-point').length:0,lineValues:line?values(line):[],slices:pie?pie.querySelectorAll('.board-pie .board-slice').length:0,pieValues:pie?values(pie):[],notDrawn:pie?[...pie.querySelectorAll('.board-legend em')].map(e=>e.textContent):[],note:pie?(pie.querySelector('.board-note')||{}).textContent:null,headings:cards.map(c=>c.querySelector('h3').textContent),styled:document.querySelectorAll('#board-widgets .board-line [style],#board-widgets .board-pie [style]').length,svg:[...document.querySelectorAll('#board-widgets svg[role=img]')].map(s=>s.getAttribute('aria-label'))};})()`
  );
  check(
    'S21-A: a line of one point a row and a pie of one slice a positive row, the negative row listed and not drawn, the legends the literal cells, five widgets counted, no style attribute in the charts (the bar sets its widths through the CSSOM)',
    charts.count === 5 &&
      charts.status === '5 / 12 个组件' &&
      charts.cells.length === 3 &&
      charts.points === 3 &&
      JSON.stringify(charts.lineValues) === JSON.stringify(charts.cells) &&
      charts.slices === 2 &&
      JSON.stringify(charts.pieValues) === JSON.stringify(charts.cells) &&
      JSON.stringify(charts.notDrawn) === JSON.stringify(['未绘制']) &&
      /^零或负值不绘制扇区：第 2 行 · customer_b · -0\.24。$/.test(charts.note || '') &&
      charts.headings[3] === '应收余额 · 当前页折线图' &&
      charts.headings[4] === '应收余额 · 当前页饼图' &&
      charts.styled === 0 &&
      JSON.stringify(charts.svg) ===
        JSON.stringify(['当前页折线图：应收余额，3 个点', '当前页饼图：应收余额，2 个扇区']),
    charts
  );
  await typeInto('#board-widgets > article:nth-child(4) .board-title', '账龄走势');
  await key('Tab');
  await sleep(200);
  await evalJs(`document.querySelector('#board-widgets > article:nth-child(5) .board-width').focus()`);
  await key('ArrowDown');
  await sleep(250);
  const titled = await evalJs(
    `(()=>{const cards=[...document.getElementById('board-widgets').children];return {heading:cards[3].querySelector('h3').textContent,input:cards[3].querySelector('.board-title').value,wide:cards[4].classList.contains('board-wide'),width:cards[4].querySelector('.board-width').value,layers:[...document.querySelectorAll('#bd-layers .layer-row span')].map(e=>e.textContent),state:document.getElementById('bd-state').textContent,pieWidth:Math.round(cards[4].getBoundingClientRect().width),deskWidth:Math.round(document.getElementById('board-widgets').getBoundingClientRect().width)};})()`
  );
  check(
    "S21-A: the typed title is the line's heading and its name in the structure panel; the pie at 全宽 spans the grid",
    titled.heading === '账龄走势' &&
      titled.input === '账龄走势' &&
      titled.wide &&
      titled.width === 'full' &&
      titled.layers[3] === '4 · 账龄走势' &&
      titled.layers[4] === '5 · 应收余额 · 当前页饼图' &&
      titled.state === '还没有保存' &&
      Math.abs(titled.pieWidth - titled.deskWidth) <= 1,
    titled
  );
  await shot('console-06-dashboard-widgets');
  await contrast('dashboard 1440 light');
  check('no horizontal overflow in the dashboard studio at 1440', !(await overflow()).over, await overflow());
  await click('#bd-rail-structure');
  await sleep(250);
  await shot('console-07-dashboard-structure');
  const before = await evalJs(`[...document.querySelectorAll('#bd-layers .layer-row span')].map(e=>e.textContent)`);
  await clickExpr(
    `document.querySelectorAll('#bd-layers .layer-row')[0].querySelectorAll('button')[1]`,
    'move the first widget down'
  );
  await sleep(200);
  const after = await evalJs(`[...document.querySelectorAll('#bd-layers .layer-row span')].map(e=>e.textContent)`);
  check(
    "the structure panel's 下移 reorders the desk like the card's button",
    before[0].endsWith('应收余额') &&
      after[0].endsWith('明细') &&
      (await evalJs(`document.getElementById('board-widgets').children[0].querySelector('h3').textContent==='明细'`)),
    {before, after}
  );
  await click('#bd-rail-components');
  // The rail by keyboard: ArrowDown moves the selection and the focus.
  await click('#bd-rail-components');
  await key('ArrowDown');
  await sleep(120);
  check(
    'the rail is a vertical tablist: ArrowDown selects and focuses the next panel',
    await evalJs(
      `document.activeElement.id==='bd-rail-structure'&&document.getElementById('bd-rail-structure').getAttribute('aria-selected')==='true'&&!document.querySelector('#bd-sidebar [data-view="structure"]').hidden`
    )
  );
  await click('#bd-rail-components');
  await clickBtn('#bd-studio .topbar', '保存');
  await waitFor(`document.getElementById('bd-state').textContent==='已保存 v1'`, 'saved', 30000);
  await idle();
  check(
    '保存 in the topbar saves on the server: the badge says 已保存 v1, the inspector names the dashboard',
    await evalJs(`/12 个组件 · 版本 1/.test(document.getElementById('bd-insp-meta').textContent)`),
    await evalJs(`document.getElementById('bd-insp-meta').textContent`)
  );
  await clickBtn('#bd-studio .topbar', '历史');
  await waitFor(`document.getElementById('bd-version-list').children.length===1`, 'the version dialog', 20000);
  await idle();
  await sleep(250);
  check(
    '历史 opens the version dialog (S07-G; the word of S09-F): v1 listed and picked, the focus inside, the studio inert',
    await evalJs(
      `!document.getElementById('bd-d-versions').hidden&&document.getElementById('bd-version-list').children[0].getAttribute('aria-current')==='true'&&!!document.activeElement.closest('#bd-d-versions')&&document.getElementById('bd-studio').inert`
    )
  );
  await shot('console-08-dashboard-versions');
  await contrast('dashboard version dialog 1440 light');
  await key('Escape');
  await sleep(150);
  check(
    'Esc closes the version dialog and returns the focus to 历史',
    await evalJs(`document.getElementById('bd-d-versions').hidden&&document.activeElement.id==='bd-versions'`)
  );
  await clickBtn('#bd-sidebar', '添加指标卡');
  await sleep(150);
  check(
    'a change after the save: · 有未保存修改, and 发布 refuses with the reason',
    await evalJs(`document.getElementById('bd-state').textContent==='已保存 v1 · 有未保存修改'`)
  );
  await clickBtn('#bd-studio .topbar', '发布');
  await sleep(300);
  await waitFor(`!document.getElementById('bd-d-publish').hidden`, 'the confirmation offering 保存并发布', 30000);
  await sleep(250);
  check(
    '发布 with unsaved changes offers 保存并发布 (S07-B)',
    await evalJs(
      `document.getElementById('bd-publish-confirm').textContent==='保存并发布'&&/先保存为版本 2/.test(document.getElementById('bd-publish-summary').textContent)`
    )
  );
  await shot('console-09a-dashboard-save-publish');
  await key('Escape');
  await sleep(200);
  await clickBtn('#bd-studio .topbar', '保存');
  await waitFor(`document.getElementById('bd-state').textContent==='已保存 v2'`, 'saved v2', 30000);
  await idle();
  await clickBtn('#bd-studio .topbar', '发布');
  await waitFor(`!document.getElementById('bd-d-publish').hidden`, 'the publish confirmation', 30000);
  await sleep(250);
  const summary = await evalJs(
    `Object.fromEntries([...document.querySelectorAll('#bd-publish-summary dt')].map(dt=>[dt.textContent,dt.nextElementSibling.textContent]))`
  );
  check(
    'the confirmation names the saved version, the dataset, the widgets and the current pointer, and holds the focus',
    summary['将发布的版本'] === '版本 2' &&
      summary['发布修订'] === undefined &&
      /^应收余额/.test(summary['数据集']) &&
      summary['组件'] === '6 个' &&
      summary['当前发布'] === '未发布' &&
      (await evalJs(`!!document.activeElement.closest('#bd-d-publish')&&document.getElementById('bd-studio').inert`)),
    summary
  );
  await shot('console-09-dashboard-publish-confirm');
  await contrast('publish confirmation 1440 light');
  await key('Tab');
  await key('Tab');
  await key('Tab');
  await key('Tab');
  check('Tab stays inside the confirmation', await evalJs(`!!document.activeElement.closest('#bd-d-publish')`));
  await key('Escape');
  await sleep(150);
  check(
    'Esc closes the confirmation, publishes nothing and returns the focus to 发布',
    await evalJs(
      `document.getElementById('bd-d-publish').hidden&&document.activeElement.id==='bd-publish'&&!document.getElementById('bd-studio').inert&&document.getElementById('bd-state').textContent==='已保存 v2'`
    )
  );
  await clickBtn('#bd-studio .topbar', '发布');
  await waitFor(`!document.getElementById('bd-d-publish').hidden`, 'the confirmation again', 30000);
  await clickBtn('#bd-d-publish', '确认发布');
  await waitFor(`document.getElementById('bd-state').textContent==='已发布 v2'`, 'published', 30000);
  await idle();
  await sleep(200);
  check(
    '确认发布 publishes the saved version: 已发布 v2 in the badge and the status bar',
    await evalJs(`document.getElementById('bd-status-state').textContent.trim()==='已发布 v2'`)
  );
  await shot('console-10-dashboard-published');
  const boards = (await api('GET', '/dashboards')).body;
  const release = boards.length === 1 ? (await api('GET', `/dashboards/${boards[0].id}/release`)).body : null;
  check(
    'the server agrees: one dashboard, version 2 published',
    boards.length === 1 && boards[0].version === 2 && release && release.published_version === 2,
    {boards, release}
  );
  await clickBtn('#bd-studio .topbar', '看板说明与操作帮助');
  await waitFor(`!document.getElementById('bd-d-help').hidden`, 'the help');
  await sleep(200);
  await shot('console-11-dashboard-help');
  await key('Escape');
  await sleep(150);
  check(
    'the help dialog closes on Esc and returns the focus',
    await evalJs(`document.getElementById('bd-d-help').hidden&&document.activeElement.id==='bd-help'`)
  );

  // ---- the session: tasks, system ---------------------------------------------------------------------------------------------------------
  await nav('tasks');
  check(
    "the tasks panel (S07-B, S07-C) opens over the current page with the identity's jobs from the server, the session's snapshot job first and finished",
    await evalJs(
      `!document.getElementById('sh-d-tasks').hidden&&document.getElementById('sh-tasks-slot').contains(document.getElementById('tasks-body'))&&document.querySelectorAll('#tasks-body tr').length>=1&&/^查询/.test(document.querySelector('#tasks-body tr').cells[0].textContent)&&/已完成/.test(document.querySelector('#tasks-body tr').textContent)`
    )
  );
  await shot('console-12-tasks');
  await contrast('tasks panel 1440 light');
  await key('Escape');
  await sleep(200);
  await nav('system');
  check(
    'the system page: the identity and the capabilities as definition lists',
    await evalJs(
      `document.getElementById('shell-label').textContent==='系统状态'&&document.querySelectorAll('#identity-details dt').length===5&&document.querySelectorAll('#capability-details dt').length>=5`
    )
  );
  // ADR 0016 (S10-B): the session's products, each with the state its catalog answered; on the demo all of them answer (S31-C: the last is the one the platform reads itself; S32-B: the one of many lines).
  await waitFor(
    `document.querySelectorAll('#connection-list li .badge').length===5&&[...document.querySelectorAll('#connection-list li .badge')].every(b=>b.textContent.startsWith('可用'))`,
    'the product connections checked'
  );
  check(
    'the system page lists the five products of the session, each 可用 with its number of datasets',
    await evalJs(
      `JSON.stringify([...document.querySelectorAll('#connection-list li code')].map(c=>c.textContent).sort())===JSON.stringify(['brant-contract-demo','lines-contract-demo','shipment-contract-demo','transit-contract-demo','warehouse-direct-demo'])`
    )
  );
  await shot('console-13-system');
  await contrast('system 1440 light');
  // The centre and the studio keep their own shells; the console chrome gives way to them too.
  await nav('library');
  await waitFor(`document.querySelectorAll('#page-library .sample-card').length>=37`, 'the centre', 30000);
  await sleep(300);
  check(
    'the template centre takes the screen beside the rail and below the console header (S07-F), with no header of its own (ADR 0037)',
    await evalJs(
      `document.body.classList.contains('library-on')&&getComputedStyle(document.querySelector('.console-header')).display!=='none'&&document.getElementById('shell-label').textContent==='单据模板'&&Math.abs(document.getElementById('page-library').getBoundingClientRect().left-196)<=1&&Math.abs(document.getElementById('page-library').getBoundingClientRect().top-document.querySelector('.console-header').getBoundingClientRect().bottom)<=1&&!document.querySelector('#page-library .library-header')`
    )
  );
  await shot('console-14-library');
  await clickExpr(`document.querySelector('#page-library .sample-card .btn.primary')`, 'copy a sample');
  await waitFor(`!!document.querySelector('#page-library [role=dialog] tbody tr')`, 'the mapping of the copy', 30000);
  await clickBtn('#page-library [role=dialog]', '复制并打开');
  await waitFor(`!document.getElementById('page-documents').hidden`, 'the copy in the studio', 40000);
  await sleep(600);
  check(
    'the document studio takes the screen beside the rail and below the console header (S07-F), its own wordmark hidden',
    await evalJs(
      `document.body.classList.contains('studio-on')&&getComputedStyle(document.querySelector('.console-header')).display!=='none'&&document.getElementById('shell-label').textContent==='模板设计器'&&getComputedStyle(document.getElementById('st-wordmark')).display==='none'&&Math.abs(document.querySelector('#page-documents .studio').getBoundingClientRect().left-68)<=1&&Math.abs(document.querySelector('#page-documents .studio').getBoundingClientRect().top-document.querySelector('.console-header').getBoundingClientRect().bottom)<=1`
    )
  );
  await shot('console-15-studio');
  await legibility('document studio 1440', 'studio');

  // ---- dark at 1440 ----------------------------------------------------------------------------------------------------------------------
  await viewport(1440, 900, 'dark');
  for (const p of PAGES) {
    await nav(p);
    await contrast(`${p} 1440 dark`);
    check(`no horizontal overflow at 1440 dark (${p})`, !(await overflow()).over, await overflow());
    if (['workspace', 'dashboard'].includes(p)) await shot(`console-1440-dark-${p}`);
  }
  await layoutLook('1440-dark');
  await viewport(1440, 900, 'light');

  // ---- alone at 1280, 768, 390, light and dark ---------------------------------------------------------------------------------------------
  for (const [w, h, mobile] of [
    [1280, 800, false],
    [768, 900, false],
    [390, 844, true],
  ]) {
    for (const scheme of ['light', 'dark']) {
      await viewport(w, h, scheme, mobile);
      await sleep(300);
      for (const p of PAGES) {
        await nav(p);
        const o = await overflow();
        check(`no horizontal overflow at ${w} ${scheme} (${p})`, !o.over, o);
        await contrast(`${p} ${w} ${scheme}`, w <= 700 ? 5 : 10);
        if (['workspace', 'dashboard'].includes(p)) await shot(`console-${w}-${scheme}-${p}`);
      }
    }
    await viewport(w, h, 'light', mobile);
    const navGeo = await evalJs(
      `(()=>{const n=document.querySelector('.app-rail'),b=n.getBoundingClientRect();return {w:b.width,left:b.left,seen:getComputedStyle(n).visibility==='visible',names:!document.body.matches('.studio-on,.board-on')};})()`
    );
    check(
      `the rail at ${w}: ${w <= 700 ? 'a drawer behind the menu button, out of the way until it is asked for' : w < 1200 ? '68 px at the left edge' : 'the list of names, 196 px'}`,
      w <= 700 ? !navGeo.seen : navGeo.left === 0 && navGeo.w === (w < 1200 ? 68 : 196),
      navGeo
    );
    // The dashboard studio's drawers at the narrow widths.
    await nav('dashboard');
    if (w <= 950) {
      await click('#bd-ctx-inspector');
      await sleep(350);
      check(
        `the inspector opens as a drawer at ${w} and fits`,
        await evalJs(
          `(()=>{const i=document.getElementById('bd-inspector'),b=i.getBoundingClientRect();return i.classList.contains('open')&&b.right<=innerWidth+1&&b.left>=0;})()`
        ),
        await evalJs(`JSON.stringify(document.getElementById('bd-inspector').getBoundingClientRect())`)
      );
      await shot(`console-${w}-dashboard-inspector`);
      await key('Escape');
      await sleep(250);
      check(
        `Esc closes the drawer at ${w}`,
        await evalJs(`!document.getElementById('bd-inspector').classList.contains('open')`)
      );
    }
    if (w <= 660) {
      await click('#bd-rail-structure');
      await sleep(350);
      check(
        `the side panel opens as a drawer at ${w} and fits`,
        await evalJs(
          `(()=>{const s=document.getElementById('bd-sidebar'),b=s.getBoundingClientRect();return s.classList.contains('open')&&b.left>=0&&b.right<=innerWidth+1;})()`
        ),
        await evalJs(`JSON.stringify(document.getElementById('bd-sidebar').getBoundingClientRect())`)
      );
      await shot(`console-${w}-dashboard-sidebar`);
      await key('Escape');
      await sleep(250);
    }
    if (w === 390) {
      // S23-B: the designer's controls and the formatted table at the phone width, light and dark.
      await layoutLook('390-light');
      await viewport(w, h, 'dark', mobile);
      await layoutLook('390-dark');
      await viewport(w, h, 'light', mobile);
      // S09-D: the company picker at 390, where it goes with the query panel: the data drawer. It fits the drawer, no overflow, contrast.
      await nav('dashboard');
      await click('#sh-data-chip');
      await waitFor(`!document.getElementById('sh-d-data').hidden`, 'the data drawer at 390');
      await sleep(300);
      const picker390 = await evalJs(PICKER);
      check(
        'the company picker at 390 is in the data drawer and fits it: 演示公司 with company_demo, chosen',
        !!picker390 &&
          picker390.name === '演示公司' &&
          picker390.chosen &&
          picker390.width > 0 &&
          picker390.left >= 0 &&
          picker390.right <= picker390.inner + 1 &&
          (await evalJs(
            `document.getElementById('sh-query-slot').contains(document.getElementById('query-companies-picker'))`
          )),
        picker390
      );
      const o390 = await overflow();
      check('no horizontal overflow with the picker open at 390', !o390.over, o390);
      await contrast('company picker 390 light');
      await shot('console-390-company-picker');
      // S20-B: the filters and the sort at 390, in the data drawer with the rest of the panel: a filter row and a sort key stack
      // inside the drawer (the field and its 移除, then the operators, then the value), nothing scrolls sideways, and the text is
      // legible and holds its contrast in both schemes. 移除 leaves the panel as it was found.
      await clickExpr(offerOf('query-filter-add', 'aging.bucket'), '添加筛选：账龄区间');
      await clickExpr(wordOf('query-filter-rows', 'aging.bucket', 'in'), '属于');
      await clickExpr(wordOf('query-filter-rows', 'aging.bucket', '1_30'), '1_30');
      await clickExpr(offerOf('query-filter-add', 'ar.open_balance'), '添加筛选：应收余额');
      await clickExpr(wordOf('query-filter-rows', 'ar.open_balance', 'between'), '介于');
      await clickExpr(offerOf('query-sort-add', 'ar.open_balance'), '添加排序：应收余额');
      await clickExpr(wordOf('query-sort-rows', 'ar.open_balance', 'desc'), '降序');
      await sleep(200);
      const narrow390 = await evalJs(NARROW);
      check(
        'two filter rows and a sort key at 390 are in the data drawer and fit it; the filter without its two values holds the query and says why',
        !!narrow390 &&
          narrow390.filters.length === 2 &&
          narrow390.sorts.length === 1 &&
          [...narrow390.filters, ...narrow390.sorts].every(
            r => r.width > 0 && r.left >= 0 && r.right <= narrow390.inner
          ) &&
          narrow390.right <= narrow390.inner &&
          !narrow390.scrolls &&
          narrow390.previewDisabled &&
          narrow390.hint === '筛选“应收余额”的“介于”需要起止两个值。' &&
          (await evalJs(`document.getElementById('sh-query-slot').contains(document.getElementById('query-narrow'))`)),
        narrow390
      );
      const narrowOver = await overflow();
      check('no horizontal overflow with the filters and the sort open at 390', !narrowOver.over, narrowOver);
      await contrast('filters and sort 390 light');
      await legibility('data drawer with filters and sort 390');
      await shot('console-390-filters-and-sort');
      await viewport(390, 844, 'dark', true);
      await contrast('filters and sort 390 dark');
      const narrowDark = await overflow();
      check('no horizontal overflow with the filters and the sort open at 390 dark', !narrowDark.over, narrowDark);
      await shot('console-390-dark-filters-and-sort');
      await viewport(390, 844, 'light', true);
      for (const [list, field] of [
        ['query-filter-rows', 'aging.bucket'],
        ['query-filter-rows', 'ar.open_balance'],
        ['query-sort-rows', 'ar.open_balance'],
      ])
        await clickExpr(removeOf(list, field), '移除 ' + field);
      check(
        '移除 at 390 leaves no row and nothing to wait for',
        await evalJs(
          `document.querySelectorAll('#query-narrow .narrow-row').length===0&&document.getElementById('query-hint').hidden&&!document.getElementById('preview').disabled`
        ),
        await evalJs(NARROW)
      );
      await key('Escape');
      await sleep(250);
    }
  }
  await viewport(1440, 900, 'light');

  // ---- S09-D: the picker with many companies. The demo lists one; a directory of twenty, partial, is answered by a stub of the page's
  // fetch for the route alone, in a new session: the filter above eight, the typed line of a partial list, the bound of sixteen, the
  // layout and the contrast of it all. The DOM tests hold the behaviour; this is the real browser's look at it.
  await nav('workspace');
  await clickBtn('.console-header', '退出');
  await waitFor(`!document.getElementById('connection-overlay').hidden`, 'signed out before the stubbed directory');
  await evalJs(
    `(()=>{window.__realFetch=window.fetch;window.fetch=(url,o)=>String(url).includes('/companies?')?Promise.resolve(new Response(JSON.stringify({supported:true,partial:true,companies:Array.from({length:20},(_,i)=>({id:'c'+(i+1),name:'公司'+(i+1)}))}),{status:200,headers:{'Content-Type':'application/json'}})):window.__realFetch(url,o);})()`
  );
  await typeInto('#access-token', token);
  await clickBtn('.connection-card', '登录');
  await waitFor(
    `document.getElementById('connection-overlay').hidden&&document.querySelectorAll('#query-companies-picker .company-option').length===20&&!document.getElementById('preview').disabled`,
    'the picker with twenty companies',
    30000
  );
  await sleep(300);
  const many = await evalJs(PICKER);
  check(
    'twenty companies: the filter above eight, the typed line of a partial list, nothing chosen for the person, the list inside its cell',
    !!many && many.count === 20 && !many.filterHidden && !many.typedHidden && !many.chosen && many.width > 0,
    many
  );
  await typeInto('#query-companies-filter', '公司2');
  check(
    'the filter narrows the list by name',
    await evalJs(
      `[...document.querySelectorAll('#query-companies-picker .company-option:not([hidden])')].map(o=>o.querySelector('.company-name').textContent).join()==='公司2,公司20'`
    ),
    await evalJs(
      `[...document.querySelectorAll('#query-companies-picker .company-option:not([hidden])')].map(o=>o.querySelector('.company-name').textContent)`
    )
  );
  await evalJs(
    `(()=>{const f=document.getElementById('query-companies-filter');f.value='';f.dispatchEvent(new Event('input',{bubbles:true}));})()`
  );
  for (let i = 1; i <= 16; i++) await click(`#query-companies-picker input[value="c${i}"]`);
  check(
    'the sixteenth chosen disables the rest, and the line under the list says why',
    await evalJs(
      `[...document.querySelectorAll('#query-companies-picker input[type=checkbox]')].filter(b=>b.disabled).length===4&&document.getElementById('query-companies-note').textContent.startsWith('已选 16 家')&&!document.getElementById('query-companies-note').hidden`
    ),
    await evalJs(`document.getElementById('query-companies-note').textContent`)
  );
  await shot('console-03b-company-picker-many');
  await contrast('company picker with twenty companies 1440 light');
  check('no horizontal overflow with twenty companies at 1440', !(await overflow()).over, await overflow());
  await evalJs(`window.fetch=window.__realFetch`);

  // ---- S28-C: two published reports, one of them run ---------------------------------------------------------------------------------------
  if (args['colleague-token-file']) {
    // In a session of its own: the one above holds the stubbed directory of twenty companies.
    await clickBtn('.console-header', '退出');
    await waitFor(`!document.getElementById('connection-overlay').hidden`, 'signed out of the stubbed directory');
    await typeInto('#access-token', token);
    await clickBtn('.connection-card', '登录');
    await waitFor(
      `document.getElementById('connection-overlay').hidden&&document.getElementById('query-dataset').options.length>0`,
      'signed in again',
      30000
    );
    await publishDemoReports(base, token, readFileSync(args['colleague-token-file'], 'utf8').trim());
    await nav('reports');
    await click('#reports-refresh');
    const link = name =>
      `[...document.querySelectorAll('#reports-shelves .report-link')].find(a=>a.querySelector('b').textContent===${JSON.stringify(name)})`;
    await waitFor(link(demoReports[1].name), 'the published reports');
    const look = async (what, shotName) => {
      for (const [w, h, scheme, mobile] of [
        [1440, 900, 'light', false],
        [1440, 900, 'dark', false],
        [768, 900, 'light', false],
        [390, 844, 'light', true],
        [390, 844, 'dark', true],
      ]) {
        await viewport(w, h, scheme, mobile);
        await sleep(300);
        const o = await overflow();
        check(`no horizontal overflow at ${w} ${scheme} (${what})`, !o.over, o);
        await contrast(`${what} ${w} ${scheme}`, 3);
        await shot(`${shotName}-${w}-${scheme}`);
      }
      await viewport(1440, 900, 'light');
      await sleep(200);
    };
    await look('the list of reports', 'reports-list');
    for (const report of demoReports) {
      await nav('reports');
      await waitFor(link(report.name), report.name);
      await clickExpr(link(report.name), report.name);
      await waitFor(q('#report-run'), 'the report');
      await sleep(200);
      check(
        `${report.name}: a condition of every parameter, inside the panel, each control at least 28 px high`,
        await evalJs(
          `(()=>{const f=document.getElementById('report-form').getBoundingClientRect();const all=[...document.querySelectorAll('.report-param')];return all.length===${report.parameters.length}&&all.every(p=>{const b=p.getBoundingClientRect();return b.left>=f.left-1&&b.right<=f.right+1&&[...p.querySelectorAll('input:not([type=checkbox]),select,textarea')].filter(c=>c.offsetParent).every(c=>{const r=c.getBoundingClientRect();return r.height>=28&&r.right<=b.right+1;});});})()`
        ),
        await evalJs(
          `[...document.querySelectorAll('.report-param')].map(p=>[p.dataset.parameter,Math.round(p.getBoundingClientRect().width),[...p.querySelectorAll('input,select,textarea')].filter(c=>c.offsetParent).map(c=>c.tagName+' '+Math.round(c.getBoundingClientRect().width)+'×'+Math.round(c.getBoundingClientRect().height))])`
        )
      );
      await click('#report-run');
      await waitFor(q('#report-table'), 'the table of the report', 40000);
      await waitFor(`!document.getElementById('report-run').disabled`, 'the page at rest', 40000);
      await look(report.name, 'report-' + (demoReports.indexOf(report) + 1));
    }
    check(
      'a report has its address, which opens it again',
      await evalJs(`/^#reports\\/team\\/[a-f0-9]{32}$/.test(location.hash)`),
      await evalJs('location.hash')
    );

    // ---- S28-E: the report that runs by itself: the dialog with the conditions, and the list that names it ----------------------------------
    await click('#report-schedule');
    await waitFor(`!document.getElementById('sc-d-new').hidden`, 'the schedule dialog');
    await sleep(300);
    check(
      'the schedule dialog says the report, its conditions and which date is fixed, and asks for no as-of rule',
      await evalJs(
        `document.getElementById('sc-query').textContent.includes(${JSON.stringify('报表“' + demoReports[1].name + '”')})&&!document.getElementById('sc-dates').hidden&&document.getElementById('sc-dates').textContent.includes('揽收时间')&&!document.getElementById('sc-asof').offsetParent&&document.getElementById('sc-format').value==='xlsx'`
      ),
      await evalJs(
        `document.getElementById('sc-query').textContent+' | '+document.getElementById('sc-dates').textContent`
      )
    );
    await look('the schedule dialog of a report', 'report-schedule');
    await click('#sc-create');
    const scheduled = `[...document.querySelectorAll('#schedules-body a')].find(a=>a.textContent===${JSON.stringify('报表“' + demoReports[1].name + '”')})`;
    await waitFor(scheduled, 'the schedule in the list', 30000);
    await look('the schedules with one of a report', 'schedules-report');
    await clickExpr(scheduled, 'the link to the report');
    await waitFor(`!document.getElementById('page-reports').hidden&&${q('#report-run')}`, 'the report of the schedule');

    // ---- S28-D: the editor of a report, the table made on the workbench, the report's page for whoever works on it --------------------------
    const parts = `[...document.querySelectorAll('#reports-edit-view .report-part')]`;
    await click('#report-edit');
    await waitFor(q('#report-editor-title'), 'the editor');
    check(
      'the editor (S28-D): every part inside the page, every control at least 28 px high and inside its part, the address its own',
      await evalJs(
        `/\\/edit$/.test(location.hash)&&${parts}.length===7&&${parts}.every(p=>{const f=p.getBoundingClientRect();return [...p.querySelectorAll('input:not([type=checkbox]),select,textarea,button')].filter(c=>c.offsetParent).every(c=>{const r=c.getBoundingClientRect();return r.height>=28&&r.left>=f.left-1&&r.right<=f.right+1;});})`
      ),
      await evalJs(
        `[location.hash,${parts}.length,${parts}.flatMap(p=>[...p.querySelectorAll('input:not([type=checkbox]),select,textarea,button')].filter(c=>c.offsetParent).map(c=>[c.id||c.textContent,Math.round(c.getBoundingClientRect().height)]).filter(c=>c[1]<28))]`
      )
    );
    const inSight = id =>
      `(()=>{const r=document.getElementById('${id}').getBoundingClientRect(),e=document.elementFromPoint(r.left+r.width/2,r.top+r.height/2);return r.top>=0&&r.bottom<=innerHeight&&!!e&&!!e.closest('#${id}');})()`;
    await evalJs(`window.scrollTo(0,document.body.scrollHeight/3)`);
    await sleep(200);
    check('保存 stays in sight in the middle of the editor', await evalJs(inSight('report-save')));
    await shot('report-editor-middle');
    await evalJs(`window.scrollTo(0,0)`);
    await look('the editor of a report', 'report-editor');
    await click('#report-design-table');
    await waitFor(`!document.getElementById('report-table-bar').hidden`, 'the workbench for the table');
    await chooseCompany();
    await clickBtn('#page-workspace', '快速预览');
    await waitFor(`!document.getElementById('report-table-use').disabled`, 'the table on the data', 40000);
    check(
      "the workbench as the place of a report's table: the bar names the report, the designer is open, the person's own layout has no buttons",
      await evalJs(
        `document.getElementById('report-table-name').textContent.includes(${JSON.stringify(demoReports[1].name)})&&document.getElementById('report-designer').open&&['layout-server-save','layout-publish','layout-versions','report-from-result'].every(id=>!document.getElementById(id).offsetParent)`
      )
    );
    await evalJs(`document.getElementById('report-designer').scrollIntoView({block:'start'})`);
    await sleep(200);
    check('用到报表 stays in sight while the columns are changed', await evalJs(inSight('report-table-use')));
    await shot('report-table-middle');
    await evalJs(`window.scrollTo(0,0)`);
    await look('the table of a report on the workbench', 'report-table');
    await click('#report-table-use');
    await waitFor(`!document.getElementById('reports-edit-view').hidden`, 'the editor again');
    await click('#report-save');
    await waitFor(
      `document.getElementById('report-version')?.textContent==='版本 2 · 未发布'`,
      'the saved version',
      30000
    );
    check(
      'the one who saved a version of the team cannot publish it, and the page says who can',
      await evalJs(
        `document.getElementById('report-publish').disabled&&document.getElementById('report-approval').textContent.includes('另一位发布者')`
      )
    );
    await look('the page of a report for its designer', 'report-manage');
    await click('#report-versions');
    await waitFor(
      `!document.getElementById('rp-d-versions').hidden&&document.querySelectorAll('#rp-version-list .version-card').length===2`,
      'the history'
    );
    await sleep(300);
    await contrast('the history of a report 1440 light', 3);
    await shot('report-versions');
    await clickBtn('#rp-d-versions', '关闭');

    // ---- S30: the summaries of a report, its reader's settings, and the groups of a dashboard's charts ----------------------------------------
    await publishDemoReports(base, token, readFileSync(args['colleague-token-file'], 'utf8').trim(), [summaryReport]);
    await nav('reports');
    await click('#reports-refresh');
    await waitFor(link(summaryReport.name), summaryReport.name);
    await clickExpr(link(summaryReport.name), summaryReport.name);
    await waitFor(q('#report-run'), 'the report of summaries');
    await click('#report-run');
    await waitFor(
      `document.querySelectorAll('#report-summaries .summary-table').length===3&&!document.getElementById('report-run').disabled`,
      'the summaries',
      60000
    );
    await click('#report-summary-0-turn');
    await waitFor(q('#report-summary-0-form'), 'the settings of a summary');
    check(
      'a summary (S30): every heading over its figures, the total in sight at the foot, the marks of its chart inside their place',
      await evalJs(
        `(()=>{const t=document.querySelector('#report-summary-1 .summary-table'),w=t.closest('.table-wrap').getBoundingClientRect(),f=t.rows[t.rows.length-1].cells[0].getBoundingClientRect(),h=[...t.tHead.rows[0].cells],b=[...t.tBodies[0].rows[0].cells],s=document.querySelector('#report-summary-1 svg').getBoundingClientRect(),bars=[...document.querySelectorAll('#report-summary-2 .summary-bar')].every(x=>{const a=x.getBoundingClientRect(),p=x.parentElement.getBoundingClientRect();return a.left>=p.left-1&&a.right<=p.right+1;});return h.length===5&&h.every((c,i)=>Math.abs(c.getBoundingClientRect().right-b[i].getBoundingClientRect().right)<1)&&f.bottom<=w.bottom+1&&s.width>300&&s.height>90&&bars;})()`
      )
    );
    await look('the summaries of a run', 'report-summary');
    // The same rows on a dashboard: a chart that draws the groups of the whole snapshot.
    const setTo = (id, value) =>
      evalJs(
        `(()=>{const s=document.getElementById('${id}');s.value=${JSON.stringify(value)};s.dispatchEvent(new Event('change',{bubbles:true}));})()`
      );
    await nav('boards');
    await clickBtn('#page-boards', '新建看板');
    await waitFor(`!!document.querySelector('#boards-dataset option[value]')`, 'the datasets', 30000);
    await typeInto('#boards-name', '每日运费');
    await evalJs(
      `(()=>{const s=document.getElementById('boards-dataset');s.value=[...s.options].find(o=>o.textContent.startsWith('件数 / 重量 / 运费')).value;s.dispatchEvent(new Event('change',{bubbles:true}));})()`
    );
    await click('#boards-create');
    await waitFor(
      `!document.getElementById('page-dashboard').hidden&&!document.getElementById('bd-desk').hidden&&!document.getElementById('preview').disabled`,
      'the dashboard of many rows',
      60000
    );
    for (const [kind, prefix, category, value] of [
      ['bar', 'board-', 'line.service_code', 'line.charge'],
      ['line', 'board-line-', 'line.booked_on', 'line.pieces'],
      ['pie', 'board-pie-', 'line.destination_country', 'line.charge'],
    ]) {
      await setTo(prefix + 'category', category);
      await setTo(prefix + 'value', value);
      await evalJs(`document.getElementById('board-add-${kind}').click()`);
    }
    for (const [i, scope] of ['all', 'by.day', 'top.5'].entries())
      await evalJs(
        `(()=>{const s=document.getElementById('board-widgets').children[${i}].querySelector('.board-scope');s.value='${scope}';s.dispatchEvent(new Event('change',{bubbles:true}));})()`
      );
    await waitFor(`document.querySelectorAll('.board-groups figure').length===3`, 'the groups of the charts', 30000);
    check(
      'the charts of a dashboard over the whole snapshot (S30-D): each inside its card, its scope chosen on it, its figures under it',
      await evalJs(
        `[...document.getElementById('board-widgets').children].every(card=>{const c=card.getBoundingClientRect(),f=card.querySelector('.board-groups figure').getBoundingClientRect(),s=card.querySelector('.board-scope').getBoundingClientRect();return f.left>=c.left&&f.right<=c.right+1&&f.bottom<=c.bottom+1&&f.height>80&&s.height>=24&&!!card.querySelector('.board-groups details table');})`
      )
    );
    await look('the groups on a dashboard', 'dashboard-groups');

    // ---- ADR 0039: the dashboard is shared with the team, published by a colleague, and deleted; with the mouse -----------------------------------
    const colleague = readFileSync(args['colleague-token-file'], 'utf8').trim();
    const boardItem = (section, name) =>
      `[...document.querySelectorAll('#${section} .board-item')].find(c=>c.querySelector('b').textContent===${JSON.stringify(name)})`;
    await evalJs(`document.getElementById('board-server-save').click()`);
    await waitFor(`document.getElementById('bd-state').textContent==='已保存 v1'`, 'the dashboard saved', 30000);
    await nav('boards');
    await waitFor(boardItem('boards-list', '每日运费'), 'the dashboard on the list');
    await clickExpr(boardItem('boards-list', '每日运费') + `.querySelector('.board-share')`, '共享给团队');
    check(
      'the question of a dashboard stands under its card, has the focus, and moves no other card',
      await evalJs(
        `(()=>{const q=document.querySelector('.board-ask'),c=q.closest('.board-item').querySelector('.board-card').getBoundingClientRect(),b=q.getBoundingClientRect(),all=[...document.querySelectorAll('#boards-list .board-card')].map(x=>x.getBoundingClientRect());return b.top>=c.bottom&&b.left>=c.left-1&&b.right<=c.right+1&&q.contains(document.activeElement)&&all.every(r=>r.height<170);})()`
      )
    );
    await look('sharing a dashboard', 'boards-share');
    await clickExpr(`document.querySelector('.board-ask .board-sure')`, '共享');
    await waitFor(boardItem('boards-team', '每日运费'), 'the dashboard of the team');
    const shared = (await api('GET', '/team/dashboards')).body.find(d => d.name === '每日运费');
    const approval = await fetch(`${base}/api/reporting/v1/team/dashboards/${shared.id}/release`, {
      method: 'POST',
      headers: {Authorization: 'Bearer ' + colleague, 'Content-Type': 'application/json'},
      body: JSON.stringify({action: 'publish', version: 1, expected_revision: 0}),
    });
    check('a colleague publishes the dashboard of the team', approval.status === 200, approval.status);
    await nav('reports');
    await nav('boards');
    await waitFor(
      boardItem('boards-team', '每日运费') + `?.querySelector('.board-marks').textContent==='已发布 v1'`,
      'published'
    );
    await clickExpr(boardItem('boards-team', '每日运费') + `.querySelector('.board-delete')`, '删除');
    await look('deleting a dashboard of the team', 'boards-delete');
    await clickExpr(`document.querySelector('.board-ask .board-sure')`, '确认删除');
    await waitFor(`!(${boardItem('boards-team', '每日运费')})`, 'deleted');
    check(
      'the dashboard of the team is gone, and one’s own is not',
      (await api('GET', '/team/dashboards')).body.length === 0 &&
        (await api('GET', '/dashboards')).body.some(d => d.name === '每日运费')
    );
    // One's own is open still, and is changed: that change is what is asked about before other data takes its place, below.
    await nav('dashboard');
    await evalJs(`document.getElementById('board-add-metric').click()`);
    await waitFor(`document.getElementById('bd-state').textContent.includes('有未保存修改')`, 'an unsaved change');

    // ---- S32-B: the documents of a run that may be printed: hundreds in a list that scrolls inside itself ------------------------------------
    const labels = await publishLabelReport(base, token, readFileSync(args['colleague-token-file'], 'utf8').trim());
    await nav('reports');
    await click('#reports-refresh');
    await waitFor(link(labels.name), labels.name);
    await clickExpr(link(labels.name), labels.name);
    await waitFor(q('#report-run'), 'the report of the labels');
    for (const [parameter, value] of [
      ['service', 'express'],
      ['country', 'CA'],
    ])
      await evalJs(
        `(()=>{const s=document.querySelector('[data-parameter="${parameter}"] select');s.value='${value}';s.dispatchEvent(new Event('change',{bubbles:true}));})()`
      );
    await click('#report-run');
    await waitFor(q('#report-print-open-1'), 'the offer to print', 40000);
    await waitFor(`!document.getElementById('report-run').disabled`, 'the page at rest', 40000);
    await click('#report-print-open-1');
    await waitFor(q('#report-print-go'), 'the labels of the run', 60000);
    await evalJs(`document.getElementById('report-prints').scrollIntoView({block:'start',behavior:'instant'})`);
    check(
      'the labels (S32-B): three hundred lines inside a list of their own height, the button that prints them below it and in the panel',
      await evalJs(
        `(()=>{const l=document.getElementById('report-print-list'),p=document.getElementById('report-print-plan').getBoundingClientRect(),g=document.getElementById('report-print-go').getBoundingClientRect(),b=l.getBoundingClientRect();return l.children.length===300&&b.height<=340&&l.scrollHeight>b.height&&g.top>=b.bottom-1&&g.bottom<=p.bottom+1&&g.right<=p.right+1&&[...l.children].slice(0,20).every(i=>i.getBoundingClientRect().height>=24);})()`
      )
    );
    await look('the labels of a run', 'report-print');
    await click('#report-print-go');
    await waitFor(`/^已下载 300 份/.test(document.getElementById('report-note').textContent)`, 'the print', 60000);
    // The page of the tasks, by its address: the rail opens their panel.
    await evalJs(`location.hash='#tasks'`);
    await waitFor(
      `/^打印 300 份/.test(document.querySelector('#tasks-body td').textContent)`,
      'the print in the tasks'
    );
    check(
      'what can be done with a task: every button as wide as its text, none over another',
      await evalJs(
        `[...document.querySelectorAll('#tasks-body tr')].every(row=>{const b=[...row.querySelectorAll('button')].map(b=>[b.scrollWidth<=b.clientWidth+1,b.getBoundingClientRect()]);return b.every(([fits,r],i)=>fits&&b.every(([,o],k)=>k<=i||r.right<=o.left+1||r.bottom<=o.top+1));})`
      )
    );
    await look('the tasks with a print', 'tasks-print');

    // ---- S24-C: many documents issued at once, and one of them cancelled --------------------------------------------------------------------
    await publishStatementTemplate(base, token, readFileSync(args['colleague-token-file'], 'utf8').trim());
    await evalJs(`location.hash='#issue'`);
    await waitFor(`!document.getElementById('page-issue').hidden`, 'the issue page');
    await waitFor(
      `!!document.querySelector('#issue-templates input[type=radio][data-space=team]')`,
      'the template',
      60000
    );
    await evalJs(`document.querySelector('#issue-templates input[type=radio][data-space=team]').click()`);
    // ADR 0037: the document's data takes the place of the dashboard's, which was not saved: that is asked first, and nothing goes unsaid.
    await waitFor(`!document.getElementById('sh-d-unsaved').hidden`, 'the question about the unsaved dashboard');
    check(
      'what would be lost is named before other data is fetched, and staying is the first answer',
      await evalJs(
        `/看板“每日运费”有未保存的修改/.test(document.getElementById('sh-unsaved-text').textContent)&&document.activeElement.id==='sh-unsaved-stay'`
      )
    );
    await look('the question about unsaved work', 'unsaved');
    await click('#sh-unsaved-go');
    await waitFor(`document.querySelectorAll('#issue-batch-list .print-item').length===3`, 'the documents', 30000);
    check(
      'no document is ticked for a person: an official number cannot be taken back',
      await evalJs(
        `!document.querySelector('#issue-batch-list input:checked')&&document.getElementById('issue-batch-go').disabled`
      )
    );
    await clickBtn('#issue-batch', '全选');
    await evalJs(`document.getElementById('issue-batch').scrollIntoView({block:'center',behavior:'instant'})`);
    await look('the documents to issue', 'issue-batch');
    await click('#issue-batch-go');
    await waitFor(`!document.getElementById('sh-d-issue').hidden`, 'the confirmation');
    await click('#issue-confirm');
    await waitFor(`/^已出具 3 份，/.test(document.getElementById('issue-batch-note').textContent)`, 'issued', 60000);
    const voids = `[...document.querySelectorAll('#issue-records-body button')].filter(b=>b.textContent==='作废…')`;
    await waitFor(`${voids}.length===3`, 'the batch in the register', 30000);
    await evalJs(`document.getElementById('issue-batch').scrollIntoView({block:'center',behavior:'instant'})`);
    await look('three documents issued', 'issue-batch-done');
    await clickExpr(voids + '[1]', '作废…');
    await waitFor(`!document.getElementById('sh-d-void').hidden`, 'the dialog of the cancellation');
    check(
      'the cancellation (S24-C): the focus is on the reason, and the dialog says which number',
      await evalJs(
        `document.activeElement.id==='issue-void-reason'&&/No\\. [A-Z]+-\\d+/.test(document.getElementById('issue-void-summary').textContent)`
      )
    );
    await look('the cancellation of a document', 'issue-void');
    await evalJs(`document.getElementById('issue-void-reason').value='客户退回：金额有误'`);
    await click('#issue-void-confirm');
    await waitFor(
      `/已作废/.test(document.getElementById('issue-records-body').textContent)`,
      'the register says so',
      30000
    );
    await evalJs(`document.getElementById('issue-records-wrap').scrollIntoView({block:'center',behavior:'instant'})`);
    await look('the register with a cancelled document', 'issue-voided');

    // ---- S31-C: the datasets page: the first words, a dataset proposed from a view, what is wrong said at its column, the preview, the versions ----
    await nav('datasets');
    await waitFor(q('#datasets-new'), 'the datasets');
    await look('the datasets before the first', 'datasets-empty');
    await click('#datasets-new');
    await waitFor(q('#dataset-relation'), 'the views of the source');
    const choose = (id, value) =>
      evalJs(
        `(()=>{const s=document.getElementById(${JSON.stringify(id)});s.value=${value};s.dispatchEvent(new Event('change',{bubbles:true}));})()`
      );
    await choose('dataset-relation', `[...s.options].find(o=>o.textContent.startsWith('warehouse.shipments')).value`);
    await waitFor(q('#dataset-columns'), 'its columns');
    await choose('dataset-scope', `'warehouse'`);
    await click('[data-column="weight_kg"] button[id$="more"]');
    await choose('dataset-c7-scale', `'0'`);
    await click('#dataset-look');
    await waitFor(q('.dataset-bad'), 'what does not fit');
    await sleep(200);
    check(
      'what does not fit is said under its column (S31-C), and the control that puts it right is open there',
      await evalJs(
        `(()=>{const r=document.querySelector('[data-column="weight_kg"]').getBoundingClientRect(),w=document.querySelector('tr.dataset-wrong').getBoundingClientRect(),s=document.getElementById('dataset-c7-scale').getBoundingClientRect();return Math.abs(w.top-r.bottom)<=2&&s.top>=w.bottom-1&&s.height>=28;})()`
      )
    );
    await look('a dataset that does not fit its source', 'datasets-wrong');
    await choose('dataset-c7-scale', `'1'`);
    await click('#dataset-look');
    await waitFor(q('#dataset-preview-table'), 'the preview');
    await sleep(200);
    check(
      'the definition: every control at least 28 px high and inside its part, the save in sight at the end of the page',
      await evalJs(
        `[...document.querySelectorAll('#page-datasets .report-part')].every(p=>{const f=p.getBoundingClientRect();return [...p.querySelectorAll('input:not([type=checkbox]),select')].filter(c=>c.offsetParent).every(c=>{const r=c.getBoundingClientRect();return r.height>=28&&r.left>=f.left-1&&r.right<=f.right+1;});})`
      ),
      await evalJs(
        `[...document.querySelectorAll('#page-datasets input:not([type=checkbox]),#page-datasets select')].filter(c=>c.offsetParent).map(c=>[c.id,Math.round(c.getBoundingClientRect().height)]).filter(c=>c[1]<28)`
      )
    );
    await look('a dataset with its preview', 'datasets-preview');
    await click('#dataset-save');
    await waitFor(q('#dataset-publish'), 'the saved dataset');
    check(
      'the one who saved a dataset cannot publish it, and the page says who can',
      await evalJs(
        `document.getElementById('dataset-publish').disabled&&document.getElementById('dataset-approval').textContent.includes('另一位建模者')`
      )
    );
    await click('#dataset-delete');
    await waitFor(q('#dataset-confirm'), 'the question');
    await look('a dataset with its versions and a question', 'datasets-versions');
    await click('#dataset-back');
    await waitFor(q('#datasets-table'), 'the list');
    await look('the list of datasets', 'datasets-list');

    // ---- ADR 0041: a template that people fill in: the designer with its fields, the document as it is typed, many of them from a table ----
    await nav('fills');
    await waitFor(q('#fills-design'), 'the documents to fill in');
    await look('no document to fill in yet', 'fills-empty');
    const {body: note} = await api('POST', '/document-templates', {
      id: '',
      expected_version: 0,
      config: JSON.parse(
        await evalJs(`JSON.stringify(window.reportingFillModel.starter('送货单',{id:'a4',width:210,left:10}))`)
      ),
    });
    await api('POST', '/document-templates/' + note.id + '/release', {
      action: 'publish',
      version: 1,
      expected_revision: 0,
    });
    await click('#fills-refresh');
    await waitFor(q(`[data-fill="${note.id}"]`), 'the template');
    await click(`[data-fill="${note.id}"]`);
    await waitFor(q('#fl-image'), 'the page as it will be', 30000);
    const type = (id, value) =>
      evalJs(
        `(()=>{const e=document.getElementById(${JSON.stringify(id)});e.value=${JSON.stringify(value)};e.dispatchEvent(new Event('input',{bubbles:true}));e.dispatchEvent(new Event('change',{bubbles:true}));})()`
      );
    await type('fl-v-f1', '上海远方贸易有限公司');
    await click('#fl-paste-rows');
    await type('fl-paste-text', '品名\t数量\t单价\n纸箱\t1200\t3.25\n气泡膜\tabc\t45.5\n');
    await click('#fl-paste-go');
    await click('#fl-pdf');
    await waitFor(q('#page-fills [aria-invalid="true"]'), 'what is missing or wrong');
    await look('a document with something missing and a number that is none', 'fills-form');
    check(
      'the buttons of the document are in sight without scrolling, and the page as it will be stands beside the fields',
      await evalJs(
        `(()=>{const b=document.getElementById('fl-pdf').getBoundingClientRect(),i=document.getElementById('fl-image').getBoundingClientRect(),f=document.getElementById('fl-v-f1').getBoundingClientRect();return b.top>=0&&b.bottom<=innerHeight&&i.left>=f.right;})()`
      )
    );
    await click('#fl-paste-docs');
    await type('fl-paste-text', '客户\t品名\t数量\t单价\n甲公司\t笔\t10\t2\n乙公司\t尺\t7\t1.2\n');
    await sleep(300);
    await look('a table that becomes two documents', 'fills-paste');
    await click('#fl-save');
    await waitFor(`document.getElementById('fl-saved').textContent==='已保存'`, 'saved');

    // ---- L2: the labels, with a stand-in for PHI: a file looked at, saved, published ----
    await nav('labels');
    await waitFor(q('#labels-new'), 'the labels');
    await look('the labels before the first', 'labels-empty');
    const label = readFileSync(new URL('../labels/testdata/shelf.json', import.meta.url), 'utf8');
    await evalJs(
      `(()=>{const t=new DataTransfer(),i=document.getElementById('labels-new-file');t.items.add(new File([${JSON.stringify(label)}],'label.json'));i.files=t.files;i.dispatchEvent(new Event('change',{bubbles:true}));})()`
    );
    await waitFor(q('#label-image'), 'the picture');
    await sleep(200);
    check(
      "the label as PHI draws it: the picture is there in its own proportions, inside its part, and nothing asked for an address that is none (a real browser asks for an image's empty address)",
      await evalJs(
        `(()=>{const i=document.getElementById('label-image'),r=i.getBoundingClientRect(),p=i.closest('.panel').getBoundingClientRect();return i.complete&&i.naturalWidth===480&&Math.abs(r.width/r.height-480/400)<0.02&&r.left>=p.left&&r.right<=p.right&&!performance.getEntriesByType('resource').some(e=>/undefined|null/.test(e.name));})()`
      )
    );
    await click('#label-save');
    await waitFor(`${q('#label-publish')}&&!document.getElementById('label-publish').disabled`, 'the saved label');
    await click('#label-publish');
    await waitFor(q('#label-confirm'), 'the question');
    await look('a label and the question before it is published', 'labels-publish');
    await click('#label-confirm');
    await waitFor(
      `/大家可以打印这个版本/.test(document.getElementById('label-standings')?.textContent||'')`,
      'the published label'
    );
    await look('a published label', 'labels-published');

    // ---- L4: the label is filled in and printed ----
    await click('#label-print');
    await waitFor(q('#lp-printer'), 'the printers');
    await waitFor(q('#lp-image'), 'the picture of the samples');
    await look('a label to fill in', 'labels-print');
    await evalJs(
      `document.querySelectorAll('[id^="lp-value-"]').forEach(i=>{i.value=i.placeholder.replace(/^(例：|e\\.g\\. )/,'');i.dispatchEvent(new Event('input',{bubbles:true}));})`
    );
    await evalJs(
      `(()=>{const s=document.getElementById('lp-printer');s.value=[...s.options].find(o=>o.textContent==='一号门 Zebra').value;s.dispatchEvent(new Event('change',{bubbles:true}));})()`
    );
    await click('#lp-go');
    await waitFor(
      `/已送到打印机/.test(document.getElementById('lp-mine')?.textContent||'')`,
      'what became of the print'
    );
    await look('a label that was printed', 'labels-printed');
    check(
      'the button and what became of the print are in sight together, without scrolling',
      await evalJs(
        `(()=>{document.getElementById('lp-go').scrollIntoView({block:'nearest',behavior:'instant'});return document.getElementById('lp-mine').getBoundingClientRect().bottom<=innerHeight;})()`
      )
    );
    await click('#lp-look');
    await waitFor(q('#label-edit'), 'the design of the label');

    // ---- L3: the canvas: PHI's picture lies exactly on the paper, and an element comes to lie where the mouse lets it go ----
    const drawn = () =>
      waitFor(`/^PHI 画的/.test(document.getElementById('le-state')?.textContent||'')`, "PHI's picture on the canvas");
    await click('#label-edit');
    await drawn();
    await click('#le-item-e2');
    await look('a label on the canvas', 'labels-canvas');
    check(
      "the canvas: the whole label is in sight without scrolling, PHI's picture covers the paper and nothing else, and the frame of what is selected lies on its element",
      await evalJs(
        `(()=>{const box=s=>document.querySelector(s).getBoundingClientRect(),near=(a,b)=>['left','top','right','bottom'].every(k=>Math.abs(a[k]-b[k])<=1.5);const d=document.getElementById('le-desk'),paper=box('.le-paper rect'),h=[...document.querySelectorAll('.le-handle')].map(e=>e.getBoundingClientRect()),on=box('[data-element="e2"] rect');return d.scrollWidth<=d.clientWidth+1&&d.scrollHeight<=d.clientHeight+1&&near(paper,box('#le-picture'))&&h.length>=4&&Math.abs(Math.min(...h.map(r=>r.left+r.width/2))-on.left)<=1.5&&Math.abs(Math.max(...h.map(r=>r.bottom-r.height/2))-on.bottom)<=1.5;})()`
      )
    );
    await evalJs(`document.getElementById('le-desk').scrollIntoView({block:'center',behavior:'instant'})`);
    const seat = () =>
      evalJs(
        `(()=>{const r=document.querySelector('[data-element="e2"] rect').getBoundingClientRect(),p=document.querySelector('.le-paper rect').getBoundingClientRect();return {x:r.left+r.width/2,y:r.top+r.height/2,left:r.left-p.left,top:r.top-p.top,mm:p.width/60,values:['le-x','le-y'].map(id=>Number(document.getElementById(id).value))};})()`
      );
    const from = await seat(),
      // Alt: without the snapping, so that the place is the mouse's.
      hold = (type, x, y) =>
        send('Input.dispatchMouseEvent', {
          ...{type, x, y, button: 'left', clickCount: 1, modifiers: 1},
          buttons: type === 'mouseReleased' ? 0 : 1,
        });
    await hold('mousePressed', from.x, from.y);
    for (let i = 1; i <= 6; i++) await hold('mouseMoved', from.x - 10 * i, from.y + 3 * i);
    check(
      'while it is carried the page draws it in blue and says that this is a sketch',
      await evalJs(
        `document.querySelector('.le-sketch g')!==null&&/草图/.test(document.getElementById('le-state').textContent)`
      )
    );
    await hold('mouseReleased', from.x - 60, from.y + 18);
    await drawn();
    const to = await seat();
    check(
      'the element lies where it was let go, and its place in millimetres says so',
      Math.abs(to.left - (from.left - 60)) <= 1 &&
        Math.abs(to.top - (from.top + 18)) <= 1 &&
        Math.abs(to.values[0] - (from.values[0] - 60 / from.mm)) <= 0.15 &&
        Math.abs(to.values[1] - (from.values[1] + 18 / from.mm)) <= 0.15,
      {from, to}
    );
    await click('#le-field-new');
    await look('the canvas with the form of a field', 'labels-field');
    await click('#label-back');
    await waitFor(q('#labels-unsaved'), 'the unsaved work');
    await look('the list with unsaved work', 'labels-unsaved');
    await click('#labels-discard');
    await click('#labels-create');
    await waitFor(q('#le-new-go'), 'the questions about a new label');
    await look('the questions about a new label', 'labels-create');
    await click('#le-new-cancel');
    await waitFor(q('#labels-table'), 'the list');
    await look('the list of labels', 'labels-list');
  }

  // ---- sign out --------------------------------------------------------------------------------------------------------------------------
  await nav('workspace');
  await clickBtn('.console-header', '退出');
  await sleep(300);
  check(
    "退出: the card is back, the shell inert, the identity and the counts cleared, nothing in the browser's storage",
    await evalJs(
      `!document.getElementById('connection-overlay').hidden&&document.querySelector('.shell').inert===true&&document.getElementById('actor-label').textContent==='未登录'&&document.getElementById('sh-fields-list').hidden&&document.getElementById('access-token').value===''&&localStorage.length===0&&sessionStorage.length===0`
    )
  );
  await shot('session-signout');
  check('no page error', await evalJs(`!window.__errors`), await evalJs(`JSON.stringify(window.__errors||[])`));
}

let failure = null;
try {
  await main();
} catch (e) {
  failure = e;
  console.error('ABORT', e.stack || e);
  try {
    await shot('zz-failure-state');
  } catch {}
}
protoServer?.close();
const failed = checks.filter(c => !c.ok);
writeFileSync(
  join(outDir, 'report.json'),
  JSON.stringify(
    {
      generated: new Date().toISOString(),
      base,
      checks,
      failed: failed.length,
      evidence,
      abort: failure ? String(failure.message) : null,
    },
    null,
    2
  )
);
console.log(
  `${checks.length - failed.length}/${checks.length} checks passed${failure ? '; aborted: ' + failure.message : ''}`
);
page?.close();
process.exit(failure || failed.length ? 1 : 0);
