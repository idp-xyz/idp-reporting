'use strict';
// The list of one's dashboards (ADR 0037): where 看板 begins. A card opens a dashboard with its data already there; 新建看板 asks for a name and
// a dataset and nothing else. The studio (board.js, dashboard.js) is the page behind it. It writes no markup, loads nothing and stores nothing.
//
// Ports (app.js): call(path, options, label) → the answer, or a refusal that the person was told of; stale(error); prepare(binding, 'dashboard')
// → whether the data of the dataset is there; datasets() → the datasets one may use; current() → the binding of the data on show or null;
// dashboard → dashboard.js (openServer, create); open(page); editing(on) → the studio shows its tools; designer() → whether one may save.
window.createReportingBoardHome = function (ports) {
  const root = document.getElementById('page-boards');
  if (!root) return null;
  const SVG = 'http://www.w3.org/2000/svg';
  const node = (tag, text, className) => {
    const n = document.createElement(tag);
    if (text !== undefined) n.textContent = text;
    if (className) n.className = className;
    return n;
  };
  function button(text, fn, className, icon) {
    const b = node('button', undefined, className || 'btn');
    b.type = 'button';
    if (icon) {
      const s = document.createElementNS(SVG, 'svg'),
        u = document.createElementNS(SVG, 'use');
      s.setAttribute('class', 'ic');
      s.setAttribute('aria-hidden', 'true');
      s.setAttribute('focusable', 'false');
      u.setAttribute('href', '#s-' + icon);
      s.append(u);
      b.append(s);
    }
    b.append(text);
    b.addEventListener('click', fn);
    return b;
  }
  const validID = id => typeof id === 'string' && /^[a-f0-9]{32}$/.test(id);
  const same = (a, b) =>
    !!a &&
    !!b &&
    a.integration_id === b.integration_id &&
    a.dataset.id === b.dataset.id &&
    a.dataset.version === b.dataset.version;
  let boards = [],
    sets = [],
    loaded = false,
    failed = '',
    asked = 0,
    busy = false;

  // ---- the page ------------------------------------------------------------------------------------------------------------------------------
  const head = node('div', undefined, 'page-heading'),
    title = node('div');
  title.append(node('h1', '看板'), node('p', '把常看的几个数和图放在一起。打开就是最新的数据，只有您自己看得到。'));
  const fresh = button('新建看板', () => toggle(true), 'btn primary needs-designer', 'plus');
  fresh.id = 'boards-new';
  head.append(title, fresh);
  const form = node('form', undefined, 'panel boards-form');
  form.id = 'boards-form';
  form.hidden = true;
  form.noValidate = true;
  form.setAttribute('aria-label', '新建看板');
  const name = node('input'),
    set = node('select'),
    wrong = node('p', '', 'field-error');
  name.type = 'text';
  name.id = 'boards-name';
  name.maxLength = 64;
  name.autocomplete = 'off';
  name.placeholder = '例如：每周应收';
  set.id = 'boards-dataset';
  wrong.setAttribute('role', 'alert');
  wrong.hidden = true;
  const fields = node('div', undefined, 'query-fields');
  for (const [label, input] of [
    ['名称', name],
    ['数据集', set],
  ]) {
    const f = node('div', undefined, 'field'),
      l = node('label', label);
    l.htmlFor = input.id;
    f.append(l, input);
    fields.append(f);
  }
  const make = button('新建并打开', () => {}, 'btn primary');
  make.id = 'boards-create';
  make.type = 'submit';
  const foot = node('div', undefined, 'boards-foot');
  foot.append(
    wrong,
    node('span', undefined, 'flex'),
    button('取消', () => toggle(false)),
    make
  );
  form.append(fields, foot);
  const list = node('ul', undefined, 'boards-list'),
    empty = node('div', undefined, 'empty');
  list.id = 'boards-list';
  empty.id = 'boards-empty';
  root.append(head, form, list, empty);

  const say = text => {
    wrong.textContent = text;
    wrong.hidden = !text;
  };
  function toggle(on) {
    form.hidden = !on;
    say('');
    if (!on) {
      fresh.focus();
      return;
    }
    name.value = '';
    set.replaceChildren(
      ...sets.map((d, i) => {
        const o = node('option', d.title);
        o.value = String(i);
        return o;
      })
    );
    set.value = String(
      Math.max(
        0,
        sets.findIndex(d => same(d, ports.current()))
      )
    );
    name.focus();
  }
  const nameOf = b => b.name || '未命名看板 ' + b.id.slice(0, 8);
  const titleOf = b => (sets.find(d => same(d, b.binding)) || {title: b.binding.dataset.id}).title;
  function render() {
    list.replaceChildren(
      ...boards.map(b => {
        const item = node('li'),
          card = node('button', undefined, 'board-card');
        card.type = 'button';
        card.append(node('b', nameOf(b)), node('span', titleOf(b), 'help'));
        if (b.published_version) card.append(node('span', '已发布 v' + b.published_version, 'pill green'));
        card.addEventListener('click', () => open(b));
        item.append(card);
        return item;
      })
    );
    list.hidden = !boards.length;
    empty.hidden = !!boards.length;
    empty.replaceChildren(
      node('b', failed || (loaded ? '还没有看板' : '正在读取…')),
      ...(loaded && !failed
        ? [
            node(
              'p',
              ports.designer()
                ? '新建一张，选一个数据集，再加上想看的数和图。'
                : '您的账号不能新建看板；需要时请联系平台运营方。'
            ),
          ]
        : [])
    );
  }
  async function load() {
    const n = ++asked;
    failed = '';
    render();
    try {
      const [answer, choices] = await Promise.all([ports.call('/dashboards', undefined, '看板列表'), ports.datasets()]);
      if (n !== asked) return;
      if (
        !Array.isArray(answer) ||
        answer.length > 16 ||
        !answer.every(
          b =>
            b &&
            validID(b.id) &&
            Number.isSafeInteger(b.version) &&
            b.version >= 1 &&
            b.version <= 20 &&
            b.binding &&
            b.binding.dataset &&
            (b.name === undefined || typeof b.name === 'string')
        )
      )
        throw Error('无法验证看板列表。');
      boards = answer;
      sets = choices;
      loaded = true;
    } catch (error) {
      if (n !== asked || ports.stale(error)) return;
      failed = '看板列表读取失败。';
    }
    render();
  }
  // One at a time: a second press while the data is on its way opens nothing twice.
  async function once(fn) {
    if (busy) return;
    busy = true;
    root.setAttribute('aria-busy', 'true');
    make.disabled = true;
    try {
      await fn();
    } finally {
      busy = false;
      root.removeAttribute('aria-busy');
      make.disabled = false;
    }
  }
  const open = b =>
    once(async () => {
      ports.notify('正在打开看板…');
      if (!(await ports.prepare(b.binding, 'dashboard'))) return;
      await ports.dashboard.openServer(b.id, b.version);
      ports.quiet();
      ports.editing(false);
      ports.open('dashboard');
    });
  form.addEventListener('submit', e => {
    e.preventDefault();
    const text = name.value.trim(),
      chosen = sets[Number(set.value)];
    if (!text || /\p{Cc}/u.test(text)) {
      say('请给看板起个名字。');
      name.focus();
      return;
    }
    if (!chosen) {
      say('没有可用的数据集。');
      return;
    }
    once(async () => {
      const binding = {
        integration_id: chosen.integration_id,
        dataset: {id: chosen.dataset.id, version: chosen.dataset.version},
      };
      if (!(await ports.prepare(binding, 'dashboard'))) return;
      ports.dashboard.create(text);
      form.hidden = true;
      ports.editing(true);
      ports.open('dashboard');
    });
  });
  render();
  return {
    show: load,
    clear() {
      asked++;
      boards = [];
      sets = [];
      loaded = false;
      failed = '';
      form.hidden = true;
      render();
    },
  };
};
