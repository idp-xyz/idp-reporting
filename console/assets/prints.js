'use strict';
// The documents of a run that its report lets a reader print (S32-B, docs/S32B_SCOPE.md, ADR 0034): the server says what documents the run is
// and how large each one is, the reader picks some or takes all, and gets them as one file, or as several when they are more than one print may
// be. A document that cannot be printed is named with its reason and never left out in silence. reports.js has the run and makes the files.
// A choice among many documents (S32-B, S24-C): each with a tick, a search over their names, and all or none of what the search shows. changed is
// told of every change a person makes. fill takes [{n, name, help, on, off}]: the place, the node that names it, a word beside it, whether it is
// ticked, and whether it cannot be. The ids begin with prefix.
window.createReportingPicks = function ({node, button}, prefix, label, changed) {
  const SEARCH_FROM = 10;
  let rows = [];
  const list = node('div', undefined, 'print-list'),
    tools = node('div', undefined, 'print-tools'),
    search = node('input'),
    found = node('span', '', 'help');
  list.id = prefix + '-list';
  list.tabIndex = 0;
  list.setAttribute('role', 'group');
  list.setAttribute('aria-label', label);
  search.type = 'search';
  search.id = prefix + '-search';
  search.placeholder = '查找单据';
  search.setAttribute('aria-label', '查找单据');
  found.setAttribute('role', 'status');
  function look() {
    const text = search.value.trim().toLowerCase();
    for (const r of rows) r.line.hidden = !r.text.includes(text);
    found.textContent = text ? '找到 ' + rows.filter(r => !r.line.hidden).length + ' 份' : '';
  }
  search.addEventListener('input', look);
  // Both act on what the search shows: find a customer's, take none, and the rest stays as it was.
  const all = on => {
    for (const r of rows) if (!r.line.hidden && !r.tick.disabled) r.tick.checked = on;
    changed();
  };
  return {
    list,
    tools,
    fill(entries) {
      rows = entries.map(e => {
        const line = node('label', undefined, 'print-item'),
          tick = node('input'),
          help = node('span', e.help, 'help');
        tick.type = 'checkbox';
        tick.checked = e.on === true;
        tick.disabled = e.off === true;
        tick.value = String(e.n);
        tick.addEventListener('change', changed);
        line.append(tick, e.name, help);
        return {n: e.n, tick, line, help, text: e.name.textContent.toLowerCase()};
      });
      search.value = '';
      look();
      list.replaceChildren(...rows.map(r => r.line));
      tools.replaceChildren(
        ...(rows.length >= SEARCH_FROM ? [search] : []),
        button('全选', () => all(true), 'btn small', '', prefix + '-all'),
        button('全不选', () => all(false), 'btn small', '', prefix + '-none'),
        found
      );
    },
    chosen: () => rows.filter(r => r.tick.checked).map(r => r.n),
    // What became of one document: the word beside it (and how it is meant), whether it stays ticked and can be.
    set(n, help, kind, on, off) {
      const r = rows.find(x => x.n === n);
      if (!r) return;
      r.help.textContent = help;
      r.help.className = 'help' + (kind ? ' ' + kind : '');
      r.tick.checked = on;
      r.tick.disabled = off;
    },
    // While they are being made nothing is chosen anew.
    lock(on) {
      for (const r of rows) {
        if (on) r.locked = r.tick.disabled;
        r.tick.disabled = on || r.locked === true;
      }
      for (const b of tools.querySelectorAll('button')) b.disabled = on;
    },
  };
};
window.createReportingPrints = function (ports) {
  const {node, button, verbatim} = ports;
  const MAX_ITEMS = 2000;
  const whole = (v, least) => Number.isSafeInteger(v) && v >= least;
  const only = (v, keys) =>
    !!v && typeof v === 'object' && !Array.isArray(v) && Object.keys(v).every(k => keys.includes(k));
  function valid(plan, columns) {
    return (
      only(plan, ['fields', 'items', 'limits']) &&
      Array.isArray(plan.fields) &&
      plan.fields.every(f => columns.some(c => c.id === f)) &&
      only(plan.limits, ['documents', 'pages', 'size']) &&
      ['documents', 'pages', 'size'].every(k => whole(plan.limits[k], 1)) &&
      Array.isArray(plan.items) &&
      plan.items.length <= MAX_ITEMS &&
      plan.items.every(
        v =>
          only(v, ['key', 'rows', 'pages', 'size', 'error', 'detail']) &&
          Array.isArray(v.key) &&
          v.key.length === plan.fields.length &&
          v.key.every(x => x === null || (typeof x === 'string' && x.length <= 4096)) &&
          whole(v.rows, 1) &&
          (v.error === undefined
            ? whole(v.pages, 1) &&
              v.pages <= plan.limits.pages &&
              whole(v.size, 1) &&
              v.size <= plan.limits.size &&
              v.detail === undefined
            : typeof v.error === 'string' && v.pages === undefined && v.size === undefined)
      )
    );
  }
  // The files that the chosen documents take, in their order: each as full as one print may be.
  function divide(plan, chosen) {
    const files = [];
    let file = null;
    for (const n of chosen) {
      const {pages, size} = plan.items[n];
      if (
        !file ||
        file.documents.length >= plan.limits.documents ||
        file.pages + pages > plan.limits.pages ||
        file.size + size > plan.limits.size
      )
        files.push((file = {documents: [], pages: 0, size: 0}));
      file.documents.push(n);
      file.pages += pages;
      file.size += size;
    }
    return files;
  }
  const why = (item, labels) =>
    item.detail && window.reportingRefusal.valid(item.detail)
      ? window.reportingRefusal.text(item.detail, labels)
      : item.error === 'RESULT_TOO_LARGE'
        ? '一份单据超过 1000 行'
        : item.error === 'BUDGET_EXCEEDED'
          ? '一份单据太大'
          : '数据无法按模板排版';
  // box is the part of a result that prints. documents are the report's that may be printed, each {index, label}; run has the result's columns
  // and timezone, why nothing can be printed now (blocked), plan(index), print(document, files) and refused(error), the words of a refusal.
  function box(documents, run) {
    const section = node('section', undefined, 'report-documents report-prints'),
      openers = node('div', undefined, 'result-actions'),
      note = node('p', '', 'help'),
      place = node('div');
    section.id = 'report-prints';
    note.id = 'report-print-note';
    note.setAttribute('role', 'status');
    const says = (text, bad) => {
      note.textContent = text;
      note.classList.toggle('report-wrong', !!bad);
      note.hidden = !text;
    };
    let asked = 0;
    for (const d of documents) {
      const b = button(d.label, () => open(d), 'btn', 'page', 'report-print-open-' + d.index);
      verbatim(b);
      if (run.blocked) {
        b.disabled = true;
        b.dataset.off = 'true';
      }
      openers.append(b);
    }
    section.append(
      node('h3', '打印单据'),
      node('p', '不带编号，每页印有打印时间和任务号。', 'help'),
      openers,
      note,
      place
    );
    says(run.blocked || '');
    async function open(d) {
      const mine = ++asked;
      place.replaceChildren();
      says('正在排版…');
      try {
        const plan = await run.plan(d.index);
        if (mine !== asked || !section.isConnected) return;
        if (!valid(plan, run.columns)) throw ports.unverified();
        says('');
        place.append(chooser(d, plan));
        const go = document.getElementById('report-print-go');
        if (go) go.focus();
      } catch (error) {
        if (mine !== asked || !section.isConnected || ports.stale(error)) return;
        says(run.refused(error), true);
      }
    }
    function chooser(d, plan) {
      const part = node('div', undefined, 'print-plan'),
        labels = Object.fromEntries(run.columns.map(c => [c.id, c.label])),
        columns = plan.fields.map(f => run.columns.find(c => c.id === f)),
        present = window.reportingPresent;
      // What a person knows a document by. A value is the data's own; that there is none is the console's to say.
      const nameOf = item => {
        const name = node('span', undefined, 'print-key');
        if (!item.key.length) name.textContent = '全部行';
        item.key.forEach((v, i) => {
          if (i) name.append(document.createTextNode(' · '));
          name.append(v === null ? node('i', '没有值') : verbatim(node('span', present.said(v, columns[i], run.zone))));
        });
        return name;
      };
      const good = [],
        bad = [];
      plan.items.forEach((item, n) => (item.error === undefined ? good : bad).push(n));
      const pages = good.reduce((sum, n) => sum + plan.items[n].pages, 0);
      part.id = 'report-print-plan';
      part.setAttribute('role', 'group');
      const head = node('h4');
      head.id = 'report-print-title';
      part.setAttribute('aria-labelledby', head.id);
      head.append(
        verbatim(node('span', d.label)),
        node('span', '共 ' + plan.items.length + ' 份，' + pages + ' 页', 'help')
      );
      part.append(head);
      if (bad.length) {
        const refused = node('div', undefined, 'print-refused'),
          list = node('ul');
        refused.id = 'report-print-refused';
        refused.append(node('p', bad.length + ' 份不能打印，不在文件里：'), list);
        for (const n of bad) {
          const line = node('li');
          line.append(nameOf(plan.items[n]), node('span', why(plan.items[n], labels), 'help'));
          list.append(line);
        }
        part.append(refused);
      }
      if (!good.length) return part;
      const said = node('p', '', 'print-chosen'),
        go = button('下载打印文件', () => run.print(d, files), 'btn primary', 'download', 'report-print-go');
      said.id = 'report-print-chosen';
      said.setAttribute('role', 'status');
      let files = [];
      const picks = window.createReportingPicks(ports, 'report-print', '要打印的单据', count);
      picks.fill(
        good.map(n => {
          const item = plan.items[n];
          return {n, name: nameOf(item), help: item.rows + ' 行 · ' + item.pages + ' 页', on: true};
        })
      );
      function count() {
        files = divide(plan, picks.chosen());
        const documents = files.reduce((sum, f) => sum + f.documents.length, 0);
        said.replaceChildren(
          node(
            'span',
            documents
              ? '已选 ' + documents + ' 份，' + files.reduce((sum, f) => sum + f.pages, 0) + ' 页'
              : '还没有选单据'
          )
        );
        if (files.length > 1) said.append(node('span', '一个文件放不下，分成 ' + files.length + ' 个', 'print-files'));
        go.disabled = !documents;
        if (documents) delete go.dataset.off;
        else go.dataset.off = 'true';
      }
      const foot = node('div', undefined, 'print-actions');
      foot.append(said, go);
      if (good.length > 1) part.append(picks.tools);
      part.append(picks.list, foot);
      count();
      return part;
    }
    return section;
  }
  return {box, divide, valid};
};
