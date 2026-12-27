'use strict';
// The tables people keep in the platform (S31-F, docs/ADR_0012_MANUAL_DATASETS.md, docs/S31F_SCOPE.md): what no system holds, a budget, targets, a
// mapping. A person copies a table out of a spreadsheet or chooses a CSV file, sees what the platform read of it and saves a version; another
// person holds it against the one in force and confirms it. datasets.js shows this beside the datasets of the same product.
//
// The server reads the text and says what is wrong with it: the page sends it as it is, and guesses nothing. What was pasted stays in memory until
// it is saved, given up or the person signs out.
//
// Kit (datasets.js): its root element, its elements and words, and its ports. leave() → back to the list; define(id) → a new dataset over the
// table; released(integration) → what a dataset can be made of has changed.
window.reportingFileRefusal = (() => {
  const whole = (v, least) => Number.isSafeInteger(v) && v >= least,
    list = (v, ok) => Array.isArray(v) && v.length > 0 && v.length <= 1000 && v.every(x => !!x && ok(x)),
    code = v => typeof v === 'string' && /^[A-Z_]{1,40}$/.test(v),
    word = v => typeof v === 'string' && v.length <= 64;
  const place = v => (v === undefined ? true : whole(v, 1));
  const problems = v => list(v, p => place(p.row) && place(p.column) && code(p.code)),
    datasets = v =>
      list(v, p => word(p.dataset) && word(p.version) && window.reportingDatasetProblems.valid([p.problem])),
    refs = v => list(v, p => word(p.id) && word(p.version));
  return {
    problems,
    datasets,
    // What a refusal says of a table (transport/httpapi/files.go), or undefined.
    read(answer) {
      const out = {};
      if (problems(answer.file_problems) && whole(answer.problem_count, answer.file_problems.length))
        Object.assign(out, {problems: answer.file_problems, count: answer.problem_count});
      if (datasets(answer.dataset_problems)) out.datasets = answer.dataset_problems;
      if (refs(answer.used_by)) out.usedBy = answer.used_by;
      return Object.keys(out).length ? out : undefined;
    },
  };
})();
window.createReportingFiles = function (kit) {
  const {root, ports, node, verbatim, button, field, options, part, heading, when, words, whole, ID} = kit;
  const refused = kit.refused,
    pathOf = integration => kit.pathOf(integration) + '/files';
  const MAX_BODY = (1 << 20) - 4096, // the most a request may carry (transport/httpapi/files.go), less its other fields
    PAGE = 100;
  const TYPES = [
    ['string', '文本'],
    ['integer', '整数'],
    ['decimal', '小数'],
    ['date', '日期'],
    ['time', '日期时间（不带时区）'],
    ['instant', '日期时间（带时区）'],
    ['boolean', '是/否'],
  ];
  const familyName = family => (TYPES.find(t => t[0] === family) || [family, family])[1];
  // The words of the server's codes (adapters/direct/files); one it does not know is shown as it is.
  const PROBLEMS = {
    NO_ROWS: '没有数据：第一行是列名，下面至少要有一行',
    TOO_MANY_ROWS: '行数超过 10,000',
    TOO_MANY_COLUMNS: '列数超过 200',
    COLUMN_WITHOUT_A_NAME: '这一列有数据却没有列名',
    COLUMN_NAMED_TWICE: '列名和前面的一列重复',
    COLUMN_NAME_TOO_LONG: '列名太长',
    ROW_OF_ANOTHER_WIDTH: '这一行的列数和列名那一行不一样',
    QUOTES_DO_NOT_CLOSE: '从这一行开始的引号没有配对',
    UNREADABLE_CHARACTER: '有读不出来的字符，文件的编码可能不对',
    TEXT_TOO_LONG: '文字太长',
    SPREADSHEET_ERROR: '这是电子表格的出错值，例如 #N/A',
    DIGITS_LOST: '数字已经被电子表格缩成科学记数，后面的位数丢了：请把那一列设成文本或数值格式再复制',
    NOT_A_NUMBER: '不是数字',
    NOT_A_WHOLE_NUMBER: '不是整数',
    NUMBER_TOO_LONG: '数字太长',
    PERCENT: '是百分数：平台不猜 5% 是 5 还是 0.05，请改成要用的那个数字',
    CURRENCY_SIGN: '带货币符号或“元”：请只留数字',
    NEGATIVE_IN_PARENTHESES: '用括号表示负数：请改成减号',
    NOT_A_DATE: '不是日期',
    DATE_WITHOUT_THE_YEAR_FIRST: '日期没有把年份写在最前：平台不猜哪个是月、哪个是日，请改成 2026-01-31 这样的写法',
    NOT_A_TIME: '不是日期时间',
    NOT_TRUE_OR_FALSE: '不是“是/否”',
    TYPE_OF_NO_COLUMN: '选了类型的列已经不在表里',
  };
  const NOTES = {
    MOSTLY_ANOTHER_TYPE:
      '大部分是数字或日期，因为有的行不是（或位数太多、以 0 开头），整列按文本保存。应当是数字的话，请在下面选类型',
    GROUPED_NUMBERS: '带千分位的数字已按数字读取',
    DIGITS_MAY_BE_LOST: '超过 15 位的数字末尾都是 0：电子表格可能已经改掉了后面的位数，请核对',
    ROW_LOOKS_LIKE_A_TOTAL: '这一行像是合计：如果是，请去掉它，否则报表会重复计算',
    BLANK_ROWS_LEFT_OUT: '空行没有读入',
  };
  const said = code => PROBLEMS[code] || code;

  // ---- answers, checked -------------------------------------------------------------------------------------------------------------------
  const cells = v =>
    Array.isArray(v) && v.every(row => Array.isArray(row) && row.every(c => c === null || typeof c === 'string'));
  const validColumn = v => !!v && words(v.name, 1024) && !!v.name && words(v.type, 256) && words(v.family, 16);
  const validLook = v =>
    !!v &&
    whole(v.rows, 0) &&
    Array.isArray(v.columns) &&
    v.columns.every(
      c => validColumn(c) && whole(c.filled, 0) && (c.total === undefined || /^-?\d+(\.\d+)?$/.test(c.total))
    );
  const validChange = v =>
    !!v && whole(v.added, 0) && whole(v.removed, 0) && cells(v.added_rows) && cells(v.removed_rows);
  const validItem = v =>
    !!v &&
    ID.test(v.id) &&
    words(v.name, 200) &&
    whole(v.latest_version, 1) &&
    whole(v.current_version, 0) &&
    whole(v.revision, 0) &&
    whole(v.rows, 0);
  const validVersion = v =>
    !!v &&
    whole(v.version, 1) &&
    words(v.name, 200) &&
    whole(v.rows, 0) &&
    typeof v.saved_by_me === 'boolean' &&
    typeof v.emptied === 'boolean';
  const validRelease = v =>
    !!v && whole(v.revision, 0) && whole(v.current_version, 0) && Array.isArray(v.history) && v.history.every(Boolean);
  // What a version is beside the one in force: of a check and of a version alike.
  const validBeside = v =>
    (v.look === undefined || validLook(v.look)) &&
    (v.current === undefined || (!!v.current && whole(v.current.version, 1) && validLook(v.current.look))) &&
    (v.change === undefined || validChange(v.change)) &&
    (v.dataset_problems === undefined ||
      (Array.isArray(v.dataset_problems) &&
        (!v.dataset_problems.length || window.reportingFileRefusal.datasets(v.dataset_problems))));
  const validCheck = v =>
    !!v &&
    Array.isArray(v.columns) &&
    v.columns.every(validColumn) &&
    cells(v.sample) &&
    Array.isArray(v.problems) &&
    (!v.problems.length || window.reportingFileRefusal.problems(v.problems)) &&
    whole(v.problem_count, v.problems.length) &&
    Array.isArray(v.notes) &&
    v.notes.every(n => !!n && words(n.code, 40) && (n.rows === undefined || Array.isArray(n.rows))) &&
    validBeside(v);

  // ---- what the page holds ----------------------------------------------------------------------------------------------------------------
  let open = null, // the table on show
    list = null, // the tables of the product on show
    reads = 0,
    busy = false;
  const drafts = new Map(); // what was pasted and not saved, by product and id
  const keyOf = f => f.integration + ':' + (f.latest ? f.id : '');
  const bytes = text => new TextEncoder().encode(text).length;
  const fail = error => {
    if (!ports.stale(error)) ports.notify('数据表：' + ports.message(error), 'error');
  };

  // ---- the tables of a product, a part of the datasets page --------------------------------------------------------------------------------
  // panel answers the part at once and fills it when the server has answered.
  function panel(integration, keeper) {
    const read = ++reads,
      box = node('article', undefined, 'panel manual-tables'),
      head = node('div', undefined, 'panel-heading'),
      text = node('div'),
      body = node('div');
    text.append(
      node('h2', '人工维护的数据表'),
      node(
        'p',
        keeper
          ? '没有系统可取的数据，例如预算、目标和对照表：从电子表格里复制一张表进来，另一位建模者确认以后生效。'
          : '数据表里是所有公司的行，只有能读这个产品全部数据的建模者才能打开和更新。'
      )
    );
    head.append(text);
    if (keeper) head.append(button('新建数据表', () => create(integration), 'btn', 'plus', 'manual-new'));
    body.append(node('p', '正在读取…', 'help manual-note'));
    box.append(head, body);
    ports.call(pathOf(integration)).then(
      v => {
        if (read !== reads) return;
        if (!v || !Array.isArray(v.files) || !v.files.every(validItem)) return failed(refused());
        list = v.files;
        body.replaceChildren(tables(integration, keeper));
      },
      error => failed(error)
    );
    function failed(error) {
      if (ports.stale(error) || read !== reads) return;
      body.replaceChildren(node('p', '数据表没有读到：' + ports.message(error), 'help manual-note report-wrong'));
    }
    return box;
  }
  function tables(integration, keeper) {
    const out = document.createDocumentFragment();
    for (const f of drafts.values()) {
      if (f.integration !== integration) continue;
      const line = node('div', undefined, 'report-line manual-note');
      line.append(
        node('span', f.latest ? '有没保存的一版：“' + f.name + '”' : '有一张没保存的新数据表'),
        button('继续编辑', () => resume(f), 'btn small'),
        button(
          '放弃',
          () => {
            drafts.delete(keyOf(f));
            line.remove();
          },
          'btn small ghost'
        )
      );
      out.append(line);
    }
    if (!list.length) {
      out.append(node('p', '还没有数据表。', 'help manual-note'));
      return out;
    }
    const wrap = node('div', undefined, 'table-wrap'),
      table = node('table', undefined, 'tasks-table'),
      head = node('tr'),
      thead = node('thead'),
      body = node('tbody');
    table.id = 'manual-table-list';
    table.setAttribute('aria-label', '人工维护的数据表');
    for (const t of ['数据表', '标识', '状态', '最近保存']) head.append(node('th', t));
    thead.append(head);
    for (const v of list) {
      const row = node('tr'),
        name = node('td'),
        id = node('td'),
        state = node('td');
      if (keeper) {
        const go = button(v.name, () => show(integration, v.id), 'link-button');
        go.dataset.table = v.id;
        name.append(verbatim(go));
      } else name.append(verbatim(node('b', v.name)));
      id.append(node('code', v.id));
      state.append(
        v.current_version
          ? node('span', '生效版本 ' + v.current_version, 'pill green')
          : node('span', '没有生效的版本', 'pill neutral')
      );
      if (v.latest_version > v.current_version)
        state.append(' ', node('span', '待确认版本 ' + v.latest_version, 'pill orange'));
      row.append(name, id, state, node('td', when(v.saved_at)));
      body.append(row);
    }
    table.append(thead, body);
    wrap.append(table);
    out.append(wrap);
    return out;
  }

  // ---- a table on show ----------------------------------------------------------------------------------------------------------------------
  function blank(integration) {
    return {integration, id: '', name: '', latest: 0, text: '', types: {}, check: null, wrong: null, view: null};
  }
  function resume(f) {
    open = f;
    render(true);
  }
  function create(integration) {
    const f = drafts.get(integration + ':') || blank(integration);
    if (!f.id) {
      let n = 1;
      while ((list || []).some(v => v.id === 'table-' + n)) n++;
      f.id = 'table-' + n;
    }
    resume(f);
  }
  async function state(f) {
    const path = pathOf(f.integration) + '/' + encodeURIComponent(f.id),
      [versions, release] = await Promise.all([ports.call(path + '/versions'), ports.call(path + '/release')]);
    if (!versions || !Array.isArray(versions.versions) || !versions.versions.length) throw refused();
    if (!versions.versions.every(validVersion) || !validRelease(release)) throw refused();
    f.versions = versions.versions;
    f.release = release;
    f.latest = f.versions[0].version;
  }
  async function show(integration, id) {
    const known = drafts.get(integration + ':' + id),
      f = known || Object.assign(blank(integration), {id});
    const read = ++reads;
    try {
      await state(f);
      if (!known) f.name = f.versions[0].name;
      if (read !== reads) return;
      open = f;
      // The latest version that is not in force is what somebody comes to look at.
      const latest = f.versions[0];
      if (!known && !latest.emptied) await look(f, latest.version);
      if (open === f) render(true);
    } catch (error) {
      if (read === reads) fail(error);
    }
  }
  function leave() {
    open = null;
    reads++;
    kit.leave();
  }
  function changed(f) {
    f.check = f.wrong = null;
    if (f.text) drafts.set(keyOf(f), f);
    else drafts.delete(keyOf(f));
  }

  async function work(f, fn) {
    if (busy) return;
    busy = true;
    for (const b of root.querySelectorAll('button.btn')) if (b.id !== 'manual-back') b.disabled = true;
    try {
      await fn();
    } catch (error) {
      fail(error);
    } finally {
      busy = false;
      if (open === f) render();
    }
  }
  function render(first) {
    const f = open,
      active = !first && root.contains(document.activeElement) ? document.activeElement.id : '',
      top = heading(f.latest ? f.name : '新数据表', f.integration + (f.latest ? ' · ' + f.id : ''));
    if (f.latest) verbatim(top.querySelector('h1'));
    root.replaceChildren(
      button('全部数据表', () => leave(), 'btn small ghost', 'left', 'manual-back'),
      top
    );
    if (f.latest) root.append(versionPart(f));
    if (f.view) root.append(viewPart(f));
    root.append(givePart(f));
    const target = active && document.getElementById(active);
    if (target) target.focus();
    else if (first) root.querySelector('h1').focus({preventScroll: true});
  }

  // ---- a version is given ---------------------------------------------------------------------------------------------------------------------
  function givePart(f) {
    const p = part(
        f.latest ? '给出新的一版' : '给出数据',
        '在电子表格里选中整张表（第一行是列名），复制后粘贴到这里；或选择一个 CSV 文件。每一版都是完整的一张表，不是增补。'
      ),
      body = node('div', undefined, 'report-part-body'),
      area = node('textarea'),
      file = node('input');
    area.rows = 8;
    area.spellcheck = false;
    area.value = f.text;
    area.className = 'manual-text';
    area.addEventListener('input', () => {
      f.text = area.value;
      const had = f.check || f.wrong;
      changed(f);
      if (had) document.getElementById('manual-result')?.replaceChildren();
      const go = document.getElementById('manual-check');
      if (go) go.disabled = busy || !f.text.trim();
    });
    file.type = 'file';
    file.accept = '.csv,.tsv,.txt,text/csv,text/plain';
    file.addEventListener('change', () => {
      if (file.files && file.files[0]) take(f, file.files[0]);
    });
    const line = node('div', undefined, 'report-line');
    const check = button('检查', () => examine(f), 'btn primary', 'eye', 'manual-check');
    check.disabled = busy || !f.text.trim();
    line.append(field('manual-file', '或选择 CSV 文件', file), check);
    body.append(field('manual-text', '表格内容', area), line);
    const result = node('div', undefined, 'manual-result');
    result.id = 'manual-result';
    result.setAttribute('aria-live', 'polite');
    if (f.wrong) result.append(wrongList(f.wrong.problems, f.wrong.count, []));
    if (f.check) checked(result, f);
    body.append(result);
    p.append(body);
    return p;
  }
  // The text of a file: UTF-8, or GB18030 as a Chinese spreadsheet writes a CSV file.
  async function take(f, file) {
    const say = text => ports.notify(text, 'error');
    if (/\.(xlsx?|xlsm|xlsb|ods|numbers|et)$/i.test(file.name))
      return say('这是电子表格文件：请打开它，选中整张表复制后粘贴到这里，或另存为 CSV 再选。');
    if (file.size > MAX_BODY) return say('文件超过 1 MiB：请分成几张表。');
    const raw = new Uint8Array(await file.arrayBuffer());
    let text;
    for (const encoding of ['utf-8', 'gb18030']) {
      try {
        text = new TextDecoder(encoding, {fatal: true}).decode(raw);
        break;
      } catch (_) {}
    }
    if (text === undefined || text.includes('\u0000'))
      return say('文件不是 UTF-8 或 GB18030 编码的文字：请另存为“CSV UTF-8”再选。');
    if (open !== f) return;
    f.text = text;
    f.types = {};
    changed(f);
    if (!f.latest && !f.name) f.name = file.name.replace(/\.[^.]*$/, '').slice(0, 60);
    return examine(f);
  }
  function examine(f) {
    if (bytes(JSON.stringify(f.text)) > MAX_BODY) {
      ports.notify('表格超过 1 MiB：请分成几张表。', 'error');
      return;
    }
    return work(f, async () => {
      const body = {text: f.text};
      if (f.latest) body.file_id = f.id;
      if (Object.keys(f.types).length) body.types = f.types;
      const look = async () => {
        const v = await ports.call(kit.pathOf(f.integration) + '/file-checks', {method: 'POST', body});
        if (!validCheck(v)) throw refused();
        return v;
      };
      let v = await look();
      // A type that was chosen for a column of the table before, which this one has not, goes with it.
      if (v.problems.some(p => p.code === 'TYPE_OF_NO_COLUMN')) {
        const names = v.columns.map(c => c.name);
        f.types = Object.fromEntries(Object.entries(f.types).filter(([name]) => names.includes(name)));
        if (Object.keys(f.types).length) body.types = f.types;
        else delete body.types;
        v = await look();
      }
      f.check = v;
      f.wrong = null;
    });
  }
  function wrongList(problems, count, columns) {
    const box = node('div', undefined, 'manual-wrong'),
      items = node('ul');
    items.id = 'manual-problems';
    box.append(node('p', '这张表还不能用，有 ' + count + ' 处要改。请在电子表格里改好，再重新粘贴。', 'report-wrong'));
    for (const v of problems) {
      const item = node('li'),
        name = v.column && columns[v.column - 1] && columns[v.column - 1].name;
      item.append(
        node(
          'b',
          v.row
            ? v.column
              ? '第 ' + v.row + ' 行第 ' + v.column + ' 列'
              : '第 ' + v.row + ' 行'
            : v.column
              ? '第 ' + v.column + ' 列'
              : '整张表'
        )
      );
      if (name) item.append(' ', verbatim(node('code', name)));
      item.append(' ', node('span', said(v.code)));
      items.append(item);
    }
    box.append(items);
    if (count > problems.length) box.append(node('p', '只列出前 ' + problems.length + ' 处。', 'help'));
    return box;
  }
  function checked(box, f) {
    const v = f.check;
    if (v.problem_count) box.append(wrongList(v.problems, v.problem_count, v.columns));
    else
      box.append(
        node('p', '读到 ' + v.look.rows + ' 行、' + v.columns.length + ' 列。请和您的表核对行数与合计。', 'manual-read')
      );
    if (v.notes.length) {
      const notes = node('ul', undefined, 'manual-notes');
      notes.id = 'manual-notes';
      for (const n of v.notes) {
        const item = node('li'),
          name = n.column && v.columns[n.column - 1] && v.columns[n.column - 1].name;
        if (name) item.append(verbatim(node('code', name)), ' ');
        item.append(node('span', NOTES[n.code] || said(n.code)));
        if (n.rows && n.rows.length)
          item.append(
            ' ',
            node(
              'span',
              n.count > n.rows.length
                ? '（第 ' + n.rows.join('、') + ' 行等 ' + n.count + ' 行）'
                : '（第 ' + n.rows.join('、') + ' 行）',
              'help'
            )
          );
        notes.append(item);
      }
      box.append(notes);
    }
    if (v.columns.length) box.append(columnTable(f, v, true));
    if (v.problem_count) return;
    beside(box, f, v, 'manual-check-');
    if (v.sample.length) {
      const more = node('details', undefined, 'manual-rows');
      more.append(node('summary', '前 ' + v.sample.length + ' 行'), rowTable(v.columns, v.sample, '前几行'));
      box.append(more);
    }
    box.append(saving(f));
  }
  // The columns of a table: what each holds, how many rows have a value and what they add up to, beside the version in force.
  function columnTable(f, v, choosing) {
    const wrap = node('div', undefined, 'table-wrap'),
      table = node('table', undefined, 'tasks-table manual-columns'),
      head = node('tr'),
      thead = node('thead'),
      body = node('tbody'),
      now = v.current && v.current.look,
      titles = ['列', '类型', '有值的行', '合计'];
    if (now) titles.push('生效版本 ' + v.current.version + ' 的合计');
    table.id = choosing ? 'manual-columns' : 'manual-view-columns';
    table.setAttribute('aria-label', '列');
    titles.forEach((t, i) => head.append(node('th', t, i > 1 ? 'manual-number' : '')));
    thead.append(head);
    v.columns.forEach((c, i) => {
      const row = node('tr'),
        look = v.look && v.look.columns[i],
        type = node('td'),
        amount = text => {
          const td = verbatim(node('td', text === undefined ? '' : grouped(text), 'manual-number'));
          return td;
        };
      if (choosing) {
        const s = options(TYPES, c.family, value => {
          f.types[c.name] = value;
          examine(f);
        });
        s.id = 'manual-type-' + i;
        s.setAttribute('aria-label', '类型：' + c.name);
        type.append(s);
      } else type.append(node('span', familyName(c.family)));
      row.append(
        verbatim(node('td', c.name)),
        type,
        node('td', look ? String(look.filled) : '', 'manual-number'),
        amount(look && look.total)
      );
      if (now) {
        const before = now.columns.find(k => k.name === c.name);
        row.append(amount(before && before.total));
      }
      body.append(row);
    });
    table.append(thead, body);
    wrap.append(table);
    return wrap;
  }
  const grouped = text => text.replace(/^(-?)(\d+)/, (_, sign, n) => sign + n.replace(/\B(?=(\d{3})+$)/g, ','));
  function rowTable(columns, rows, name) {
    const wrap = node('div', undefined, 'table-wrap dataset-preview'),
      table = node('table'),
      head = node('tr'),
      thead = node('thead'),
      body = node('tbody'),
      right = columns.map(c => c.family === 'integer' || c.family === 'decimal');
    wrap.tabIndex = 0;
    wrap.setAttribute('role', 'region');
    wrap.setAttribute('aria-label', name);
    columns.forEach((c, i) => head.append(node('th', c.name, right[i] ? 'manual-number' : '')));
    thead.append(head);
    for (const cellsOf of rows) {
      const row = node('tr');
      cellsOf.forEach((c, i) =>
        row.append(node('td', c === null ? '' : right[i] ? grouped(c) : c, right[i] ? 'manual-number' : ''))
      );
      body.append(row);
    }
    table.append(thead, body);
    wrap.append(verbatim(table));
    return wrap;
  }
  // What a version changes against the one in force, and which published datasets could not be read from it.
  function beside(box, f, v, key) {
    if (v.current) {
      const line = node('p', undefined, 'manual-change');
      line.id = key + 'change';
      box.append(line);
      if (!v.change) line.textContent = '与生效的版本 ' + v.current.version + ' 的列不一样，没有逐行比较。';
      else if (!v.change.added && !v.change.removed)
        line.textContent = '与生效的版本 ' + v.current.version + ' 的行完全相同。';
      else {
        line.textContent =
          '与生效的版本 ' +
          v.current.version +
          ' 相比：多出 ' +
          v.change.added +
          ' 行，少了 ' +
          v.change.removed +
          ' 行。改过的一行两边各算一次。';
        for (const [title, rows, count] of [
          ['多出的行', v.change.added_rows, v.change.added],
          ['少了的行', v.change.removed_rows, v.change.removed],
        ]) {
          if (!count) continue;
          const more = node('details', undefined, 'manual-rows');
          more.append(
            node('summary', count > rows.length ? title + '（前 ' + rows.length + ' 行）' : title),
            rowTable(v.columns, rows, title)
          );
          box.append(more);
        }
      }
    }
    if (v.dataset_problems && v.dataset_problems.length) box.append(stopped(v.dataset_problems, key));
  }
  function stopped(problems, key) {
    const box = node('div', undefined, 'manual-wrong'),
      items = node('ul');
    items.id = key + 'datasets';
    box.append(node('p', '这一版不能生效：下面已发布的数据集会读不出来。', 'report-wrong'));
    for (const v of problems) {
      const item = node('li');
      item.append(
        verbatim(node('code', v.dataset + '@' + v.version + (v.problem.column ? ' · ' + v.problem.column : ''))),
        ' ',
        node('span', kit.said(v.problem.code))
      );
      items.append(item);
    }
    box.append(items);
    return box;
  }
  function saving(f) {
    const box = node('div', undefined, 'manual-save'),
      grid = node('div', undefined, 'report-identity');
    const input = (value, max, set) => {
      const i = node('input');
      i.type = 'text';
      i.autocomplete = 'off';
      i.maxLength = max;
      i.value = value;
      i.addEventListener('input', () => set(i.value));
      return i;
    };
    grid.append(
      field(
        'manual-name',
        '名称',
        input(f.name, 120, v => (f.name = v)),
        '例如“2026 年预算”。'
      )
    );
    if (!f.latest)
      grid.append(
        field(
          'manual-id',
          '标识',
          input(f.id, 64, v => (f.id = v)),
          '数据集按它引用这张表：英文字母、数字、点、下划线和连字符。保存以后不能改。'
        )
      );
    const line = node('div', undefined, 'report-line'),
      go = button(
        f.latest ? '保存为版本 ' + (f.latest + 1) : '保存',
        () => keep(f),
        'btn primary',
        'save',
        'manual-save'
      );
    go.disabled = busy;
    line.append(go, node('span', '保存以后还不生效：要另一位能读全部数据的建模者核对并确认。', 'help'));
    box.append(grid, line);
    return box;
  }
  function keep(f) {
    f.name = f.name.trim();
    f.id = f.id.trim();
    if (!f.name || !ID.test(f.id)) {
      ports.notify(
        f.name ? '标识以字母或数字开头，只能有英文字母、数字、点、下划线和连字符，最多 64 个' : '请填写名称。',
        'error'
      );
      document.getElementById(f.name ? 'manual-id' : 'manual-name')?.focus();
      return;
    }
    return work(f, async () => {
      const before = keyOf(f),
        body = {id: f.id, name: f.name, expected_version: f.latest, text: f.text};
      if (Object.keys(f.types).length) body.types = f.types;
      let v;
      try {
        v = await ports.call(pathOf(f.integration), {method: 'POST', body});
      } catch (error) {
        if (error.file && error.file.problems) {
          f.check = null;
          f.wrong = error.file;
          return;
        }
        if (error.status !== 409 || error.code !== 'IDEMPOTENCY_CONFLICT') throw error;
        ports.notify(
          f.latest
            ? '没有保存：别人刚保存了更新的一版。已重新读取，请核对后再保存。'
            : '没有保存：这个标识已经用过（删除的数据表也算）。请换一个标识。',
          'error'
        );
        if (f.latest) {
          await state(f);
          f.check = null;
        }
        return;
      }
      if (!validVersion(v)) throw refused();
      drafts.delete(before);
      Object.assign(f, {text: '', types: {}, check: null, wrong: null, latest: v.version});
      await state(f);
      await look(f, v.version);
      ports.notify('已保存版本 ' + v.version + '。请另一位建模者核对并确认，它才会生效。', 'success');
    });
  }

  // ---- the versions -----------------------------------------------------------------------------------------------------------------------------
  async function look(f, version, from) {
    const path = pathOf(f.integration) + '/' + encodeURIComponent(f.id);
    if (!from) {
      const v = await ports.call(path + '?version=' + version);
      if (!v || !validVersion(v.file) || v.file.emptied || !Array.isArray(v.columns) || !v.columns.every(validColumn))
        throw refused();
      if (!validLook(v.look) || !validBeside(v)) throw refused();
      f.view = v;
    }
    const page = await ports.call(path + '/rows?version=' + version + '&from=' + (from || 1));
    if (!page || !cells(page.rows) || !whole(page.total, 1) || !whole(page.from, 1)) throw refused();
    f.view.page = page;
  }
  function viewPart(f) {
    const v = f.view,
      version = v.file.version,
      current = f.release.current_version === version,
      p = part('版本 ' + version, '共 ' + v.file.rows + ' 行 · 保存于 ' + when(v.file.saved_at)),
      body = node('div', undefined, 'report-part-body');
    p.id = 'manual-view';
    body.append(columnTable(f, v, false));
    beside(body, f, v, 'manual-view-');
    const total = v.page.total,
      from = v.page.from,
      last = Math.min(from + v.page.rows.length - 1, total),
      line = node('div', undefined, 'report-line');
    body.append(rowTable(v.columns, v.page.rows, '数据表的行'));
    line.append(node('span', '第 ' + from + ' 到 ' + last + ' 行，共 ' + total + ' 行', 'help'));
    if (total > PAGE) {
      const turn = to => () => work(f, () => look(f, version, to)),
        back = button('上一页', turn(Math.max(1, from - PAGE)), 'btn small', undefined, 'manual-rows-back'),
        next = button('下一页', turn(from + PAGE), 'btn small', undefined, 'manual-rows-next');
      back.disabled = busy || from <= 1;
      next.disabled = busy || last >= total;
      line.append(back, next);
    }
    body.append(line);
    if (!current) {
      const go = button('确认生效', () => ask(f, 'confirm', version), 'btn primary', 'publish', 'manual-confirm'),
        act = node('div', undefined, 'report-line');
      act.append(go);
      const why = v.file.saved_by_me
        ? '这一版由您保存，要另一位建模者来确认。'
        : v.dataset_problems && v.dataset_problems.length
          ? '先改好这张表，或改数据集并发布新版本。'
          : '';
      go.disabled = busy || !!why;
      if (why) {
        const text = node('span', why, 'help');
        text.id = 'manual-approval';
        act.append(text);
      }
      body.append(act);
    }
    if (f.asking && f.asking.action === 'confirm') body.append(question(f));
    p.append(body);
    return p;
  }
  function versionPart(f) {
    const p = part('版本', '一次只有一个版本生效。报表读的是生效的版本；已经生成的结果保留它读到的那一版。'),
      body = node('div', undefined, 'report-part-body'),
      items = node('ul', undefined, 'dataset-versions'),
      current = f.release.current_version;
    items.id = 'manual-versions';
    if (!current) body.append(node('p', '现在没有生效的版本：用这张表的报表不能运行。', 'help'));
    for (const v of f.versions) {
      const item = node('li'),
        live = v.version === current;
      item.dataset.version = v.version;
      item.append(node('b', '版本 ' + v.version), node('span', v.rows + ' 行 · ' + when(v.saved_at), 'help'));
      if (live) item.append(node('span', '生效中', 'pill green'));
      if (v.emptied) item.append(node('span', '行已清空', 'pill neutral'));
      else if (f.view && f.view.file.version === v.version) item.append(node('span', '当前打开', 'pill blue'));
      else item.append(button('打开', () => work(f, () => look(f, v.version)), 'btn small'));
      if (live) item.append(button('停用', () => ask(f, 'suspend', v.version), 'btn small ghost'));
      else if (!v.emptied) item.append(button('清空', () => ask(f, 'empty', v.version), 'btn small ghost'));
      items.append(item);
    }
    body.append(items);
    if (f.asking && f.asking.action !== 'confirm') body.append(question(f));
    if (f.release.history.length) {
      const past = node('details', undefined, 'dataset-history'),
        events = node('ul');
      past.append(node('summary', '确认记录'));
      for (const e of f.release.history.slice().reverse())
        events.append(
          node(
            'li',
            e.action === 'confirm' ? when(e.at) + ' · 确认版本 ' + e.version : when(e.at) + ' · 停用版本 ' + e.version
          )
        );
      past.append(events);
      body.append(past);
    }
    const line = node('div', undefined, 'report-line');
    if (current) line.append(button('用它新建数据集', () => define(f), 'btn small', 'plus', 'manual-define'));
    else line.append(button('删除数据表', () => ask(f, 'delete', 0), 'btn small ghost', 'trash', 'manual-delete'));
    body.append(line);
    p.append(body);
    return p;
  }
  function define(f) {
    open = null;
    reads++;
    kit.define(f.id);
  }
  function ask(f, action, version) {
    f.asking = {action, version};
    render();
    document.getElementById('manual-sure')?.focus();
  }
  // What it means is said where it is asked, before it is done.
  function question(f) {
    const {action, version} = f.asking,
      box = node('div', undefined, 'dataset-ask'),
      line = node('div', undefined, 'report-line');
    box.setAttribute('role', 'group');
    box.setAttribute('aria-label', '确认');
    box.append(
      node(
        'p',
        action === 'confirm'
          ? '确认版本 ' + version + ' 以后，下一次读取起报表用的就是它。请先核对行数、合计和变化的行。'
          : action === 'suspend'
            ? '停用以后，用这张表的报表不能再运行，直到再次确认一个版本。已经生成的结果不变。'
            : action === 'empty'
              ? '清空以后，版本 ' +
                version +
                ' 的行从平台里删除，不能恢复；只留下它保存过、有多少行的记录。已经用它生成的结果和文件按各自的期限保存。'
              : '删除以后，所有版本的行都从平台里删除，不能恢复，标识也不能再用。已经用它生成的结果和文件按各自的期限保存。'
      )
    );
    line.append(
      button(
        {confirm: '确认生效', suspend: '确认停用', empty: '确认清空', delete: '确认删除'}[action],
        () => act(f, action, version),
        action === 'empty' || action === 'delete' ? 'btn danger' : 'btn primary', // what cannot be undone looks it
        undefined,
        'manual-sure'
      ),
      button('取消', () => {
        f.asking = null;
        render();
      })
    );
    box.append(line);
    return box;
  }
  function act(f, action, version) {
    const path = pathOf(f.integration) + '/' + encodeURIComponent(f.id);
    return work(f, async () => {
      f.asking = null;
      try {
        if (action === 'delete') {
          await ports.call(path, {method: 'DELETE'});
          drafts.delete(keyOf(f));
          ports.notify('已删除数据表“' + f.name + '”。', 'success');
          kit.released(f.integration);
          return leave();
        }
        if (action === 'empty') {
          await ports.call(path + '/versions/' + version, {method: 'DELETE'});
          if (f.view && f.view.file.version === version) f.view = null;
          ports.notify('版本 ' + version + ' 的行已清空。', 'success');
        } else {
          const v = await ports.call(path + '/release', {
            method: 'POST',
            body: {action, version, expected_revision: f.release.revision},
          });
          if (!validRelease(v)) throw refused();
          kit.released(f.integration);
          ports.notify(
            action === 'confirm'
              ? '版本 ' + version + ' 已生效：下一次读取起报表用的就是它。'
              : '版本 ' + version + ' 已停用。',
            'success'
          );
        }
      } catch (error) {
        if (error.code === 'APPROVAL_REQUIRED') ports.notify('这一版由您保存，要另一位建模者来确认。', 'error');
        else if (error.file && error.file.usedBy)
          ports.notify(
            '没有删除：已发布的数据集还在用它（' +
              error.file.usedBy.map(d => d.id + '@' + d.version).join('、') +
              '）。请先撤回。',
            'error'
          );
        else if (error.file && error.file.datasets)
          ports.notify('没有生效：已发布的数据集读不出这一版，下面列出了原因。', 'error');
        else if (error.status === 409 && error.code === 'IDEMPOTENCY_CONFLICT')
          ports.notify('状态刚被别人改过，已重新读取。请核对后再试。', 'error');
        else throw error;
      }
      await state(f);
      if (f.view) await look(f, f.view.file.version);
    });
  }

  return {
    panel,
    // Whether a table is on show; back then goes to it, as a page that is left and come back to.
    opened: () => !!open,
    back: () => render(true),
    clear() {
      reads++;
      open = list = null;
      busy = false;
      drafts.clear();
    },
  };
};
