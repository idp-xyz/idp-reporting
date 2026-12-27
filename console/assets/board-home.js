'use strict';
// The list of the dashboards (ADR 0037): where 看板 begins. A card opens a dashboard with its data already there; 新建看板 asks for a name and
// a dataset and nothing else. The studio (board.js, dashboard.js) is the page behind it. It writes no markup, loads nothing and stores nothing.
//
// The team's dashboards stand before one's own (ADR 0039). A reader has those that are published; a designer or a publisher also what waits, and for
// whom. 共享给团队 puts a copy of one's own there, which a colleague publishes; 删除 says what goes with it before it is done.
//
// Ports (app.js): call(path, options, label) → the answer, or a refusal that the person was told of; stale(error); prepare(binding, 'dashboard')
// → whether the data of the dataset is there; datasets() → the datasets one may use; current() → the binding of the data on show or null;
// dashboard → dashboard.js (openServer, create, readRelease, forget, state); open(page); editing(on) → the studio shows its tools; can(role);
// closed() → the dashboard that was open is no more.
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
  const MOST = 64; // the dashboards of one space (the server's bound)
  let boards = [],
    team = [],
    asking = null, // {b, what: 'share' | 'delete'}: the question that stands under a card
    sets = [],
    loaded = false,
    failed = '',
    asked = 0,
    busy = false;

  // ---- the page ------------------------------------------------------------------------------------------------------------------------------
  const head = node('div', undefined, 'page-heading'),
    title = node('div');
  title.append(node('h1', '看板'), node('p', '把常看的几个数和图放在一起，打开就是最新的数据。'));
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
  const teamTitle = node('h2', '团队看板', 'boards-title'),
    teamList = node('ul', undefined, 'boards-list'),
    ownTitle = node('h2', '我的看板', 'boards-title'),
    list = node('ul', undefined, 'boards-list'),
    empty = node('div', undefined, 'empty');
  teamTitle.id = 'boards-team-title';
  teamList.id = 'boards-team';
  teamList.setAttribute('aria-labelledby', 'boards-team-title');
  ownTitle.id = 'boards-own-title';
  list.id = 'boards-list';
  list.setAttribute('aria-labelledby', 'boards-own-title');
  empty.id = 'boards-empty';
  root.append(head, form, teamTitle, teamList, ownTitle, list, empty);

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
  const drafts = () => ports.can('designer') || ports.can('publisher');
  const pill = (text, tone) => node('span', text, 'pill ' + tone);
  // What there is to know of a card at a glance: what is published, and what waits for whom.
  function marks(b, shared) {
    const out = [];
    if (b.published_version && (!shared || drafts())) out.push(pill('已发布 v' + b.published_version, 'green'));
    if (shared && drafts() && b.version !== b.published_version) {
      // Of one that is published already it is the later version that waits.
      const which = b.published_version ? 'v' + b.version + ' · ' : '',
        whose = b.saved_by_me ? '等同事发布' : ports.can('publisher') ? '等您发布' : '还没有发布';
      out.push(pill(which + whose, b.saved_by_me || ports.can('publisher') ? 'amber' : 'neutral'));
    }
    if (b.available === false) out.push(pill('数据集已更换版本', 'amber'));
    return out;
  }
  function entry(b, shared) {
    const item = node('li', undefined, 'board-item'),
      card = node('button', undefined, 'board-card'),
      gone = b.available === false,
      acts = node('div', undefined, 'board-acts');
    card.type = 'button';
    card.append(node('b', nameOf(b)), node('span', titleOf(b), 'help'));
    const state = marks(b, shared);
    if (state.length) {
      const line = node('span', undefined, 'board-marks');
      line.append(...state);
      card.append(line);
    }
    if (gone) {
      card.disabled = true;
      card.append(node('span', '它用的数据集换了版本，已经打不开。请用新的版本重新做一张，再删除这一张。', 'help'));
    }
    card.addEventListener('click', () => open(b, shared));
    if (shared && !gone && drafts() && b.published_version && b.version !== b.published_version)
      acts.append(button('看新版本 v' + b.version, () => open(b, shared, true), 'btn small board-draft'));
    if (ports.can('designer')) {
      if (!shared && !gone) acts.append(button('共享给团队', () => ask(b, 'share'), 'btn small board-share'));
      const remove = button('删除', () => ask(b, 'delete'), 'btn small ghost board-delete', 'trash');
      remove.setAttribute('aria-label', '删除：' + nameOf(b));
      acts.append(remove);
    }
    item.append(card);
    if (asking && asking.b === b) item.append(question(b, shared, asking.what));
    else if (acts.children.length) item.append(acts);
    return item;
  }
  // The question under the card: what will happen, before it does.
  function ask(b, what) {
    asking = {b, what};
    render();
    root.querySelector('.board-ask button')?.focus();
  }
  function answered(b) {
    asking = null;
    render();
    const at = [...teamList.children, ...list.children][[...team, ...boards].indexOf(b)];
    if (at) at.querySelector('.board-acts button, .board-card')?.focus();
  }
  function question(b, shared, what) {
    const box = node('div', undefined, 'board-ask'),
      line = node('div', undefined, 'board-acts'),
      name = nameOf(b);
    let text,
      go = null;
    if (what === 'share' && team.length >= MOST) text = '团队看板已经有 64 张，放不下了。请先删除不用的，再来共享。';
    else if (what === 'share' && !b.name)
      text = '请先给它起个名字：打开看板，按“编辑”，在“看板属性”里填名称并保存，再来共享。';
    else if (what === 'share') {
      text =
        (team.some(t => t.name === b.name && same(t.binding, b.binding))
          ? '团队里已经有一张同名的看板；要更新它，请直接打开团队的那一张修改。继续会再放一张。'
          : '团队看板里会放一份“' + name + '”。') +
        '另一位有发布权限的同事发布以后，能读这些数据的同事都看得到。以后的修改在团队的那一份上做，您自己的这份不变。';
      go = button('共享', () => share(b), 'btn small primary board-sure');
    } else if (shared && b.published_version && !ports.can('publisher'))
      text = '这张看板已经发布，同事正在用。请先让有发布权限的同事撤回发布，再来删除。';
    else {
      text = shared
        ? (b.published_version ? '这张看板已经发布，同事正在用；删除会先撤回发布。' : '') +
          '删除以后，团队里谁都不能再打开它，所有版本一起删除，不能恢复。'
        : '所有版本一起删除，不能恢复。已经共享给团队的那一份不受影响。';
      go = button('确认删除', () => remove(b, shared), 'btn small danger board-sure');
    }
    box.setAttribute('role', 'group');
    box.setAttribute('aria-label', (what === 'share' ? '共享给团队：' : '删除：') + name);
    line.append(button(go ? '取消' : '知道了', () => answered(b), 'btn small'));
    if (go) line.append(go);
    box.append(node('p', text), line);
    return box;
  }
  function render() {
    teamList.replaceChildren(...team.map(b => entry(b, true)));
    list.replaceChildren(...boards.map(b => entry(b, false)));
    teamTitle.hidden = teamList.hidden = !team.length;
    // One's own alone needs no title.
    ownTitle.hidden = !team.length || !boards.length;
    list.hidden = !boards.length;
    empty.hidden = !!(team.length + boards.length);
    empty.replaceChildren(
      node('b', failed || (loaded ? '还没有看板' : '正在读取…')),
      ...(loaded && !failed
        ? [
            node(
              'p',
              ports.can('designer')
                ? '新建一张，选一个数据集，再加上想看的数和图。'
                : '同事发布到团队的看板会出现在这里。'
            ),
          ]
        : [])
    );
  }
  const known = answer =>
    Array.isArray(answer) &&
    answer.length <= MOST &&
    answer.every(
      b =>
        b &&
        validID(b.id) &&
        Number.isSafeInteger(b.version) &&
        b.version >= 1 &&
        b.version <= 20 &&
        (b.published_version === undefined || Number.isSafeInteger(b.published_version)) &&
        b.binding &&
        b.binding.dataset &&
        (b.name === undefined || typeof b.name === 'string')
    );
  async function load() {
    const n = ++asked;
    failed = '';
    render();
    try {
      const [shared, own, choices] = await Promise.all([
        ports.call('/team/dashboards', undefined, '团队看板'),
        ports.call('/dashboards', undefined, '看板列表'),
        ports.datasets(),
      ]);
      if (n !== asked) return;
      if (!known(shared) || !known(own)) throw Error('无法验证看板列表。');
      team = shared;
      boards = own;
      asking = null;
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
  // draft: the latest version of a dashboard of the team's of which an earlier one is published, for those who work on it.
  const open = (b, shared, draft) =>
    once(async () => {
      ports.notify('正在打开看板…');
      if (!(await ports.prepare(b.binding, 'dashboard'))) return;
      const published = !!shared && !!b.published_version && !draft;
      await ports.dashboard.openServer(b.id, published ? b.published_version : b.version, {
        space: shared ? 'team' : '',
        published,
        latest: b.version,
      });
      const now = ports.dashboard.state();
      // Withdrawn or deleted since the list was read: what was said of it stands, and the list is read again.
      if (!now.saved || now.saved.id !== b.id) return void load();
      if (shared && drafts()) await ports.dashboard.readRelease();
      ports.quiet();
      ports.editing(false);
      ports.open('dashboard');
    });
  const share = b =>
    once(async () => {
      try {
        const own = await ports.call('/dashboards/' + b.id + '?version=' + b.version, undefined, '共享看板');
        await ports.call(
          '/team/dashboards',
          {method: 'POST', body: {id: '', expected_version: 0, config: own.config}},
          '共享看板'
        );
        ports.notify('“' + nameOf(b) + '”已经放进团队看板，等另一位有发布权限的同事发布。', 'success');
      } catch (error) {
        if (ports.stale(error)) return;
      }
      await load();
    });
  const remove = (b, shared) =>
    once(async () => {
      const at = (shared ? '/team/dashboards/' : '/dashboards/') + b.id;
      try {
        if (shared && b.published_version) {
          const now = await ports.call(at + '/release', undefined, '撤回发布');
          if (now.published_version)
            await ports.call(
              at + '/release',
              {method: 'POST', body: {action: 'withdraw', version: 0, expected_revision: now.revision}},
              '撤回发布'
            );
        }
        await ports.call(at, {method: 'DELETE'}, '删除看板');
        if (ports.dashboard.forget(b.id)) ports.closed();
        ports.notify('已删除看板“' + nameOf(b) + '”。', 'success');
      } catch (error) {
        if (ports.stale(error)) return;
      }
      await load();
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
    if (boards.length >= MOST) {
      say('您已经有 64 张看板，放不下了。请先删除不用的，再新建。');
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
      team = [];
      asking = null;
      sets = [];
      loaded = false;
      failed = '';
      form.hidden = true;
      render();
    },
  };
};
