'use strict';
// Issuing many documents of one snapshot (S24-C, docs/S24C_SCOPE.md, ADR 0025 decisions 7 to 11). A batch is many ordinary issues: the server says
// which documents the snapshot is and checks each, a person chooses among them, and this page issues them one request each, a few at a time,
// under one label. Nothing goes on when the page is gone: what was issued stands and is in the register, and opening the batch again offers the
// rest. A document that was issued from this snapshot already is shown with its number and cannot be chosen. issue.js has the page around it.
//
// Ports: node, button; call(path, options) → the server's answer or a thrown error, whatever the workbench does meanwhile; stale(error);
// message(error); path(path, space); check(records), job(view) → throw for an answer that cannot be verified; reason(record) → why it failed;
// issues() → whether this session may issue; previews(), preview(template, snapshot, row) → one of them as a PDF without a number;
// download(record) → the file of one; ask(opener, words, then) → the confirmation; after(label) → the batch came to rest.
window.createReportingIssueBatch = function (ports) {
  const {node, button} = ports;
  const AT_ONCE = 4,
    MOST = 500,
    TRIES = 5,
    LEFT_OUT = 20; // how many documents that cannot be issued are named before the template is what is wrong
  const isTime = v =>
      typeof v === 'string' && /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$/.test(v) && !Number.isNaN(Date.parse(v)),
    pause = ms => new Promise(done => setTimeout(done, ms)),
    unverified = () => Object.assign(new Error('unverified'), {status: 0, code: 'INVALID_RESPONSE'}),
    newLabel = () => crypto.randomUUID().replaceAll('-', '');

  // ---- the panel -----------------------------------------------------------------------------------------------------------------------------
  const root = node('section', undefined, 'issue-batch');
  root.id = 'issue-batch';
  root.hidden = true;
  root.setAttribute('aria-label', '要出具的单据');
  const rowsField = node('div', undefined, 'issue-row'),
    rowsLabel = node('label', '哪些行（不填就是全部）'),
    rowsInput = node('input'),
    rowsButton = button('列出单据', () => list(), 'btn small', '', 'issue-batch-list-rows');
  rowsLabel.htmlFor = rowsInput.id = 'issue-batch-rows';
  rowsInput.type = 'text';
  rowsInput.placeholder = '1-20, 25';
  rowsInput.addEventListener('keydown', e => {
    if (e.key === 'Enter') list();
  });
  rowsField.append(rowsLabel, rowsInput, rowsButton);
  const note = node('p', '', 'help issue-batch-note');
  note.id = 'issue-batch-note';
  note.setAttribute('role', 'status');
  const refused = node('div', undefined, 'print-refused');
  refused.id = 'issue-batch-refused';
  const picks = window.createReportingPicks({node, button}, 'issue-batch', '要出具的单据', () => count());
  const bar = node('progress');
  bar.id = 'issue-batch-progress';
  bar.setAttribute('aria-label', '出具进度');
  const foot = node('div', undefined, 'print-actions'),
    said = node('p', '', 'print-chosen'),
    ends = node('span', '', 'help'),
    look = button('预览 PDF', () => preview(), 'btn', 'eye', 'issue-preview'),
    again = button('重试', () => list(), 'btn small', '', 'issue-batch-again'),
    stop = button('停止', () => halt(), 'btn', '', 'issue-batch-stop'),
    go = button('正式出具…', () => confirm(), 'btn primary needs-issuer', 'stamp', 'issue-batch-go');
  said.id = 'issue-batch-chosen';
  said.setAttribute('role', 'status');
  ends.id = 'issue-batch-ends';
  foot.append(said, ends, look, stop, go);
  again.hidden = true;
  const plan = node('div', undefined, 'print-plan');
  plan.append(refused, picks.tools, picks.list, bar, foot);
  root.append(rowsField, note, again, plan);
  plan.hidden = true;

  // ---- state ---------------------------------------------------------------------------------------------------------------------------------
  let b = null, // the batch on show: {template, byRow, snapshot, columns, zone, words, label, until, items, place}
    asked = 0, // the latest reading of a plan
    running = 0, // the run on its way, or 0
    runs = 0,
    stopping = false,
    carried = null; // what an earlier snapshot left: {template, keys}; a group's key means the same in the next snapshot
  // One sentence, or several: each is a text of its own.
  const says = (text, bad) => {
    note.replaceChildren(
      ...[text]
        .flat()
        .filter(Boolean)
        .map(t => node('span', t))
    );
    note.hidden = !note.childNodes.length;
    note.classList.toggle('report-wrong', !!bad);
  };
  const keyOf = v => (v.group ? JSON.stringify(Array.isArray(v.group) ? v.group : v.group.key) : String(v.row_index));
  const templateKey = t => t.space + ':' + t.id;

  // ---- which documents ------------------------------------------------------------------------------------------------------------------------
  // The rows a person wrote ("1-20, 25"), counted from 1: their places from 0 in order; null for all of them.
  function written(text) {
    const parts = text
      .split(/[,，、;；\s]+/)
      .map(p => p.trim())
      .filter(Boolean);
    if (!parts.length) return null;
    const rows = new Set();
    for (const part of parts) {
      const m = /^(\d{1,4})(?:[-–~～](\d{1,4}))?$/.exec(part),
        from = m && Number(m[1]),
        to = m && Number(m[2] || m[1]);
      if (!m || from < 1 || to < from || to > 1000)
        throw Error('行号请写成“1-20, 25”这样，每个在 1 到 1000 之间，小的在前。');
      for (let n = from; n <= to; n++) rows.add(n - 1);
    }
    if (rows.size > MOST) throw Error('一次最多出具 ' + MOST + ' 份，现在是 ' + rows.size + ' 行。');
    return [...rows].sort((x, y) => x - y);
  }
  function valid(answer, byRow, fields) {
    const only = (v, keys) => !!v && typeof v === 'object' && Object.keys(v).sort().join() === keys;
    const items = answer && answer.items;
    return (
      only(answer, 'issue_until,items,total') &&
      isTime(answer.issue_until) &&
      Array.isArray(items) &&
      items.length <= MOST &&
      answer.total === items.length &&
      new Set(items.map(keyOf)).size === items.length &&
      items.every(v =>
        byRow
          ? only(v, 'row_index') && Number.isSafeInteger(v.row_index) && v.row_index >= 0 && v.row_index < 1000
          : only(v, 'group,row_count') &&
            Array.isArray(v.group) &&
            v.group.length === fields &&
            v.group.every(x => x === null || typeof x === 'string') &&
            Number.isSafeInteger(v.row_count) &&
            v.row_count >= 1
      )
    );
  }
  // The rows of the snapshot up to a place, for the names of documents that are rows, and for the groups when one of them is refused.
  async function rowsOf(batch, upTo) {
    while (batch.rows.length < upTo) {
      const page = await ports.call('/snapshots/' + batch.snapshot + '/rows?limit=100&from=' + batch.rows.length);
      if (!page || page.snapshot_id !== batch.snapshot || !Array.isArray(page.rows) || !Array.isArray(page.columns))
        throw unverified();
      batch.columns = page.columns;
      batch.rows.push(...page.rows);
      if (page.rows.length < 100) break;
    }
    return batch.rows;
  }
  // The plan of a selection. A document that cannot be issued refuses the whole plan and is named by its place: it is taken out, with its
  // reason, and the rest is asked again.
  async function planned(batch, rows) {
    const out = [];
    let select = rows ? {rows} : {all: true};
    for (;;) {
      try {
        const answer = await ports.call(ports.path('/issue-plans', batch.template.space), {
          method: 'POST',
          body: {
            template_id: batch.template.id,
            version: batch.template.version,
            snapshot_id: batch.snapshot,
            select,
          },
        });
        if (!valid(answer, batch.byRow, batch.fields.length)) throw unverified();
        return {answer, out};
      } catch (error) {
        if (error.item === undefined || out.length >= LEFT_OUT) throw error;
        let all = select.rows || select.groups;
        if (!all) {
          const read = await rowsOf(batch, 1000);
          if (batch.byRow) all = read.map((_, n) => n);
          else {
            const at = batch.fields.map(f => batch.columns.findIndex(c => c.id === f));
            if (at.includes(-1)) throw error;
            all = [...new Map(read.map(row => at.map(i => row[i])).map(key => [JSON.stringify(key), key])).values()];
          }
        }
        if (error.item >= all.length) throw unverified();
        out.push({document: all[error.item], error});
        const rest = all.filter((_, n) => n !== error.item);
        select = batch.byRow ? {rows: rest} : {groups: rest};
      }
    }
  }
  // What was issued from this snapshot through this template already, by document: the newest record that counts. The register is read from
  // its newest page back while it still has records of the snapshot.
  async function earlier(batch) {
    const found = new Map();
    let before = '';
    for (let page = 0; page < 10; page++) {
      const records = await ports.call('/issues?limit=100' + (before && '&before=' + before));
      ports.check(records);
      const ours = records.filter(v => v.snapshot_id === batch.snapshot);
      for (const v of ours)
        if (
          v.template_id === batch.template.id &&
          !['failed', 'cancelled'].includes(v.state) &&
          !v.cancellation &&
          !found.has(keyOf(v))
        )
          found.set(keyOf(v), v);
      if (!ours.length || records.length < 100) break;
      before = records.at(-1).issue_id;
    }
    return found;
  }
  function nameOf(batch, document) {
    const name = node('span', undefined, 'print-key'),
      value = (v, column) => {
        if (v === null) return node('i', '没有值');
        const n = node('span', window.reportingPresent.said(v, column, batch.zone));
        n.setAttribute('translate', 'no');
        return n;
      };
    if (!batch.byRow) {
      if (!document.length) name.append(node('span', '全部行'));
      document.forEach((v, i) => {
        if (i) name.append(node('span', ' · '));
        name.append(
          value(
            v,
            batch.columns.find(c => c.id === batch.fields[i])
          )
        );
      });
      return name;
    }
    name.append(node('span', '第 ' + (document + 1) + ' 行'));
    const row = batch.rows[document];
    if (row)
      batch.columns
        .map((c, i) => [c, row[i]])
        .filter(([c]) => !['integer', 'decimal'].includes(c.type))
        .slice(0, 3)
        .forEach(([c, v]) => name.append(node('span', ' · '), value(v, c)));
    return name;
  }
  function plainWhy(batch, error) {
    const labels = Object.fromEntries(batch.columns.map(c => [c.id, c.label]));
    return error.detail && window.reportingRefusal.valid(error.detail)
      ? window.reportingRefusal.text(error.detail, labels)
      : error.code === 'BUDGET_EXCEEDED' || error.code === 'RESULT_TOO_LARGE'
        ? '一份单据太大'
        : '数据无法按模板排版';
  }
  async function list() {
    if (!b || running) return;
    const batch = b,
      mine = ++asked;
    let rows = null;
    plan.hidden = true;
    try {
      if (batch.byRow) rows = written(rowsInput.value);
    } catch (e) {
      rowsInput.focus();
      return says(e.message, true);
    }
    says('正在列出单据…');
    again.hidden = true;
    rowsButton.disabled = true;
    try {
      const {answer, out} = await planned(batch, rows),
        before = await earlier(batch);
      if (batch.byRow && answer.items.length)
        await rowsOf(batch, Math.max(...answer.items.map(v => v.row_index), ...out.map(o => o.document)) + 1);
      if (mine !== asked || b !== batch) return;
      show(batch, answer, out, before);
    } catch (error) {
      if (mine !== asked || b !== batch || ports.stale(error)) return;
      says(refusal(batch, error), true);
      if (batch.byRow && error.status === 413) rowsField.hidden = false;
      again.hidden = !rowsField.hidden;
    } finally {
      if (mine === asked) rowsButton.disabled = false;
    }
  }
  function refusal(batch, error) {
    if (error.status === 413 && error.count)
      return batch.byRow
        ? '一共 ' + error.count + ' 行，一次最多出具 500 份：请填要出具的行号。'
        : '一共 ' + error.count + ' 份单据，一次最多出具 500 份：请先用筛选缩小范围，分几次出具。';
    if (error.item !== undefined) return '很多单据都不能出具，例如：' + plainWhy(batch, error) + '。请先检查模板。';
    if (over(error)) return '这批数据已经过期，不能再出具。请重新取数。';
    if (error.status === 422)
      return '不能批量出具：业务系统或服务器不支持用这个模板出具，或模板用到的底稿、图片现在不可用。';
    return ports.message(error);
  }
  // The read of a snapshot lasts minutes. A refusal of the snapshot after its time is about the time.
  const over = error =>
    !!b && b.until && [403, 404, 409].includes(error.status) && Date.now() > Date.parse(b.until) - 5000;

  function show(batch, answer, out, before) {
    batch.until = answer.issue_until;
    batch.items = answer.items.map(v => {
      const record = before.get(keyOf(v)),
        item = {
          document: batch.byRow ? v.row_index : v.group,
          rows: v.row_count,
          id: '',
          key: '',
          state: 'left',
          number: '',
        };
      if (record)
        Object.assign(item, {
          state: record.number ? 'issued' : 'sent',
          number: record.number || '',
          id: record.issue_id,
        });
      return item;
    });
    // A few are ticked in the list; rows are written only where there are many.
    rowsField.hidden = !batch.byRow || (!rowsInput.value && batch.items.length <= 20);
    batch.place = new Map(answer.items.map((v, n) => [keyOf(v), n]));
    // The same batch goes on under its label, so that the register shows it as one.
    const known = [...before.values()].find(v => v.batch);
    if (!batch.label && known) batch.label = known.batch;
    refused.replaceChildren();
    refused.hidden = !out.length;
    if (out.length) {
      const names = node('ul');
      for (const o of out) {
        const line = node('li');
        line.append(nameOf(batch, o.document), node('span', plainWhy(batch, o.error), 'help'));
        names.append(line);
      }
      refused.append(node('p', out.length + ' 份不能出具：'), names);
    }
    // An official number cannot be taken back, so nothing is ticked for a person but the only one there is, and what a stopped batch left.
    const left = batch.items.filter(i => i.state === 'left').length,
      had = batch.items.length - left,
      carry = carried && carried.template === templateKey(batch.template) ? carried : null,
      ticked = item => {
        if (item.state !== 'left') return false;
        if (carry && !batch.byRow) return carry.keys.has(JSON.stringify(item.document));
        return !had && !carry && batch.items.length === 1;
      };
    picks.fill(
      batch.items.map((item, n) => ({
        n,
        name: nameOf(batch, item.document),
        help: wordOf(item),
        on: ticked(item),
        off: item.state !== 'left',
      }))
    );
    batch.items.forEach((item, n) => mark(n));
    plan.hidden = !batch.items.length;
    picks.tools.hidden = batch.items.length < 2;
    bar.hidden = true;
    says(
      !batch.items.length
        ? out.length
          ? '没有可以出具的单据。'
          : '没有可以出具的单据。'
        : carry && batch.byRow
          ? '数据重新取过，行号可能变了，所以没有替您勾选：请核对后勾选要出具的行。'
          : carry
            ? '上次没有出具完的 ' + picks.chosen().length + ' 份已经勾上，请核对。'
            : had
              ? '已经出具了 ' + had + ' 份，还有 ' + left + ' 份：请勾选要出具的。'
              : '',
      false
    );
    if (!batch.items.length && out.length) plan.hidden = false;
    foot.hidden = picks.list.hidden = !batch.items.length;
    count();
  }
  // What stands beside a document: what became of it, or how many rows it has.
  const wordOf = item =>
    item.state === 'issued'
      ? 'No. ' + item.number
      : item.state === 'void'
        ? 'No. ' + item.number + ' 已作废'
        : item.state === 'sent'
          ? '正在出具…'
          : item.state === 'failed'
            ? '没有出具：' + item.why
            : item.state === 'unknown'
              ? '没有得到答复，请刷新出具记录核对'
              : item.rows
                ? item.rows + ' 行'
                : '';
  function mark(n, on) {
    const item = b.items[n];
    if (item.state === 'left' && on === undefined) return;
    picks.set(
      n,
      wordOf(item),
      {issued: 'issue-done', failed: 'issue-bad', unknown: 'issue-bad'}[item.state] || '',
      on === true,
      !!running || ['issued', 'sent'].includes(item.state)
    );
  }
  function count() {
    if (!b || !b.items || running) return;
    const n = picks.chosen().length;
    said.textContent = n
      ? '已选 ' + n + ' 份'
      : b.items.every(i => ['issued', 'sent'].includes(i.state))
        ? '都已经出具'
        : '还没有选单据';
    stop.hidden = true;
    go.hidden = false;
    go.disabled = !n || !ports.issues();
    look.hidden = !ports.previews();
    look.disabled = !n;
    look.title = n > 1 ? '预览勾选的第一份' : '';
    clock();
  }
  function clock() {
    if (!b || !b.until) return;
    const minutes = Math.floor((Date.parse(b.until) - Date.now()) / 60000);
    ends.textContent =
      minutes >= 1
        ? '这批数据还可以出具 ' + minutes + ' 分钟'
        : Date.parse(b.until) > Date.now()
          ? '这批数据还可以出具不到 1 分钟'
          : '这批数据已经过期，不能再出具';
    ends.classList.toggle('issue-bad', minutes < 2);
  }
  setInterval(() => {
    if (!root.hidden && !plan.hidden) clock();
  }, 5000);

  // The first of those ticked, as it will be, without a number. The server finds a group by a row of it.
  async function preview() {
    const batch = b,
      n = picks.chosen()[0];
    if (!batch || running || n === undefined) return;
    const {document: which} = batch.items[n];
    look.disabled = true;
    try {
      let row = which;
      if (!batch.byRow) {
        const rows = await rowsOf(batch, 1000),
          at = batch.fields.map(f => batch.columns.findIndex(c => c.id === f));
        row = rows.findIndex(r => at.every((i, k) => r[i] === which[k]));
        if (row < 0) throw unverified();
      }
      if (b === batch) await ports.preview(batch.template, batch.snapshot, row);
    } catch (error) {
      if (b === batch && !ports.stale(error)) says(ports.message(error), true);
    } finally {
      count();
    }
  }

  // ---- the issuing -----------------------------------------------------------------------------------------------------------------------------
  function confirm() {
    const chosen = picks.chosen();
    if (!b || running || !chosen.length) return;
    const batch = b;
    ports.ask(
      go,
      {
        lead:
          chosen.length === 1
            ? '编号由业务系统给出，出具以后只能作废，不能撤回'
            : '每份单据各有自己的编号；出具以后只能作废，不能撤回',
        rows: [
          ['单据', batch.template.name || '未命名模板'],
          ['数据', batch.words || '—'],
          chosen.length === 1
            ? ['出具', nameOf(batch, batch.items[chosen[0]].document).textContent]
            : ['份数', chosen.length + ' 份'],
        ],
        note:
          chosen.length === 1
            ? '出具完成后，文件会自动下载。'
            : '出具期间请不要关闭这个页面。可以随时停止，已经出具的不受影响。文件在下面的出具记录里逐份下载。',
        action: chosen.length === 1 ? '确认出具' : '出具 ' + chosen.length + ' 份',
      },
      () => {
        if (b === batch && !running) run(chosen);
      }
    );
  }
  function halt() {
    if (!running || stopping) return;
    stopping = true;
    stop.disabled = true;
    says('正在停止：等已经提交的几份有结果…');
  }
  function progress(chosen) {
    const of = state => chosen.filter(n => b.items[n].state === state).length,
      issued = of('issued'),
      failed = of('failed') + of('unknown');
    said.replaceChildren(node('span', '已出具 ' + issued + ' / ' + chosen.length));
    if (failed) said.append(node('span', '没有出具 ' + failed, 'print-files'));
    bar.max = chosen.length;
    bar.value = issued + failed;
    clock();
    return {issued, failed, left: chosen.length - issued - failed};
  }
  async function run(chosen) {
    const batch = b,
      mine = (running = ++runs),
      left = chosen.slice(),
      out = new Set(), // submitted, and not yet at an end
      gone = () => mine !== running;
    let hold = 0, // nothing is submitted before this time
      tries = 0,
      lost = 0,
      full = false,
      refusals = 0, // one after another
      trouble = '';
    stopping = false;
    batch.label = batch.label || newLabel();
    for (const n of chosen) {
      const item = batch.items[n];
      // One whose answer was lost is asked for again with the key and the label it had, and is the same issue if it was one.
      if (['failed', 'void'].includes(item.state)) item.key = '';
      Object.assign(item, {state: 'left', id: '', number: '', why: ''});
    }
    picks.lock(true);
    rowsInput.disabled = rowsButton.disabled = true;
    ports.turned();
    look.hidden = true;
    go.hidden = true;
    stop.hidden = stop.disabled = false;
    stop.focus();
    bar.hidden = false;
    says('');
    progress(chosen);
    const place = n => {
      const item = batch.items[n];
      return batch.byRow ? {row_index: item.document} : {group: item.document};
    };
    // One admission. Its key stays the document's until the server has answered, so that asking again is the same request.
    async function submit(n) {
      const item = batch.items[n];
      if (!item.key) Object.assign(item, {key: crypto.randomUUID(), label: batch.label});
      const job = await ports.call(ports.path('/issues', batch.template.space), {
        method: 'POST',
        key: item.key,
        body: {
          template_id: batch.template.id,
          version: batch.template.version,
          snapshot_id: batch.snapshot,
          ...place(n),
          batch: item.label,
        },
      });
      if (gone()) return;
      ports.job(job);
      if (
        job.kind !== 'issue' ||
        job.issue.template_id !== batch.template.id ||
        job.issue.template_version !== batch.template.version ||
        keyOf(job.issue) !== keyOf(place(n))
      )
        throw unverified();
      item.id = job.job_id;
    }
    // The label's newest records say what became of what was submitted; there are never more on their way than one page has.
    async function settle() {
      const newest = new Map();
      for (const label of new Set([...out].map(n => batch.items[n].label))) {
        const records = await ports.call('/issues?batch=' + label + '&limit=100');
        if (gone()) return;
        ports.check(records);
        for (const v of records) if (!newest.has(v.issue_id)) newest.set(v.issue_id, v);
      }
      for (const n of [...out]) {
        const item = batch.items[n],
          v = newest.get(item.id);
        if (!v || ['queued', 'running'].includes(v.state)) continue;
        item.state = v.state === 'succeeded' ? 'issued' : 'failed';
        item.number = v.number || '';
        item.record = v;
        item.why = v.state === 'succeeded' ? '' : v.state === 'cancelled' ? '任务已取消' : ports.reason(v);
        out.delete(n);
        mark(n, false);
      }
    }
    while ((left.length && !stopping) || out.size) {
      while (left.length && !stopping && out.size < AT_ONCE && Date.now() >= hold) {
        const n = left[0],
          item = batch.items[n];
        try {
          await submit(n);
          if (gone()) return;
          left.shift();
          item.state = 'sent';
          out.add(n);
          mark(n, true);
          if (tries || hold) says('');
          tries = hold = refusals = 0;
        } catch (error) {
          if (gone() || ports.stale(error)) return;
          if (error.status === 429) {
            // The caller's own quota: what is running makes room, or the hour does.
            hold = Date.now() + (error.quota === 'jobs_in_flight' ? 1000 : 10000);
            if (error.quota !== 'jobs_in_flight' || !out.size) says([ports.message(error), '正在等待，会自动继续。']);
          } else if (error.status === 422 && ++refusals < 3) {
            // This document cannot be issued; the others may. Three in a row are not about a document.
            Object.assign(item, {state: 'failed', why: plainWhy(batch, error)});
            left.shift();
            mark(n, false);
          } else if (error.status === 413 && !full) {
            // A label has five hundred issues at most, those that failed among them.
            full = true;
            batch.label = newLabel();
            item.key = '';
          } else if (
            !(error.status >= 400 && error.status < 500) &&
            error.code !== 'INVALID_RESPONSE' &&
            ++tries < TRIES
          ) {
            hold = Date.now() + 1000 * tries;
            says('服务器没有答复，正在重试…');
          } else {
            if (!error.status) {
              item.state = 'unknown';
              left.shift();
              mark(n, false);
            }
            trouble = over(error) ? '这批数据已经过期。' : ports.message(error);
            stopping = true;
          }
        }
      }
      if (out.size) {
        try {
          await settle();
          lost = 0;
        } catch (error) {
          if (gone() || ports.stale(error)) return;
          if (++lost >= TRIES) {
            for (const n of out) {
              batch.items[n].state = 'unknown';
              mark(n, false);
            }
            out.clear();
            trouble = ports.message(error);
            stopping = true;
          }
        }
        if (gone()) return;
      }
      progress(chosen);
      if (out.size || (left.length && !stopping)) await pause(lost ? 1000 * lost : 400);
      if (gone()) return;
    }
    running = 0;
    ports.turned();
    picks.lock(false);
    for (const n of chosen) mark(n, batch.items[n].state === 'left');
    rowsInput.disabled = rowsButton.disabled = false;
    const end = progress(chosen);
    bar.hidden = true;
    // What is left keeps its tick, and is known again by its key in the next snapshot.
    carried = left.length
      ? {template: templateKey(batch.template), keys: new Set(left.map(n => JSON.stringify(batch.items[n].document)))}
      : null;
    says(
      trouble
        ? [
            trouble,
            left.length
              ? '已出具 ' + end.issued + ' 份，还有 ' + left.length + ' 份没有出具。'
              : '已出具 ' + end.issued + ' 份。',
            !left.length || Date.now() <= Date.parse(batch.until) - 5000
              ? ''
              : batch.byRow
                ? '请重新取数再出具其余的；重新取数后行号可能会变。'
                : '请重新取数，没有出具的会替您勾上。',
          ]
        : left.length
          ? '已停止。已出具 ' + end.issued + ' 份，还有 ' + left.length + ' 份没有出具，仍然勾着。'
          : end.failed && chosen.length === 1
            ? '没有出具：' + batch.items[chosen[0]].why
            : chosen.length === 1
              ? '已出具，编号 No. ' + batch.items[chosen[0]].number + '，文件正在下载。'
              : end.failed
                ? '已出具 ' + end.issued + ' 份，' + end.failed + ' 份没有出具，原因写在名单里。'
                : '已出具 ' + end.issued + ' 份，编号写在名单里，文件在下面的出具记录里下载。',
      !!trouble || end.failed > 0
    );
    count();
    if (document.activeElement === document.body && !root.hidden) (go.disabled ? picks.list : go).focus();
    // One is wanted at once; many are fetched one by one from the register.
    const one = chosen.length === 1 && batch.items[chosen[0]];
    if (one && one.state === 'issued' && one.record) ports.download(one.record);
    ports.after(chosen.length === 1 ? '' : batch.label);
  }
  // A closed page issues nothing more: the browser asks before it closes one that is at it.
  window.addEventListener('beforeunload', e => {
    if (running) e.preventDefault();
  });

  function hide() {
    if (running) return;
    root.hidden = true;
    asked++;
    b = null;
    again.hidden = true;
  }
  return {
    root,
    running: () => !!running,
    // The documents of a snapshot through a published template: {id, space, version, name, config}, whether it is issued by row, the snapshot, and
    // the columns, the timezone and the words of its data.
    open(template, byRow, snapshot, data) {
      if (running) return;
      const same =
        b &&
        b.snapshot === snapshot &&
        templateKey(b.template) === templateKey(template) &&
        b.template.version === template.version;
      if (same) return;
      root.hidden = false;
      const group = template.config.group;
      b = {
        template,
        byRow,
        snapshot,
        fields: byRow || !group ? [] : group.fields,
        columns: data.columns,
        zone: data.zone,
        words: data.words,
        rows: [],
        label: '',
        until: '',
        items: null,
      };
      rowsInput.value = '';
      rowsField.hidden = true;
      list();
    },
    // The page's template or snapshot is another one now: what is listed here is not of it.
    follow(key, snapshot) {
      if (b && !running && (templateKey(b.template) !== key || b.snapshot !== snapshot)) hide();
    },
    // One of them was cancelled: it may be issued again, under another number.
    voided(id) {
      const n = b && b.items ? b.items.findIndex(i => i.id === id) : -1;
      if (n < 0 || running) return;
      b.items[n].state = 'void';
      mark(n, false);
      count();
    },
    clear() {
      running = 0;
      stopping = false;
      carried = null;
      picks.lock(false);
      rowsInput.disabled = rowsButton.disabled = false;
      picks.fill([]);
      refused.replaceChildren();
      plan.hidden = true;
      says('');
      hide();
    },
  };
};
