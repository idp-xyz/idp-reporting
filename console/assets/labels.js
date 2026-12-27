'use strict';
// The labels (L2, L3, docs/ADR_0035_LABELS_AND_PHI.md, docs/L2_SCOPE.md): kept here in versions, drawn and printed by PHI. A label is designed
// on the canvas (label-editor.js) or comes as a file; this page shows PHI's picture of it, and saves and publishes its versions. What a
// label may be, what PHI prints and where a version stands are the server's answers; the page puts them in words and decides nothing.
//
// A version that is published is not yet one that can be printed: until PHI has it the page says that it waits.
//
// Ports (app.js): call(path, options) → the server's answer; it throws the failure, whose label says why a label was refused;
// stale(error), message(error), notify(text, type).
window.reportingLabelRefusal = (() => {
  const REASONS = {
    SHAPE: '缺少设置、设置超出范围，或有这种元素没有的设置',
    DUPLICATE: '字段名或元素编号重复',
    FIELD_NAME: '字段名要以英文字母开头，只能有字母、数字和下划线，最多 40 个',
    LENGTH: '没有写最长字数，或超出范围',
    SAMPLE: '样例值不符合这个字段自己的要求',
    ROTATION: '旋转只能是 0、90、180 或 270 度',
    OUTSIDE: '元素超出了标签的边',
    CONTENT: '元素没有内容、有两份内容，或内容印不出来',
    PLACEHOLDER: '固定文字里有 {{，PHI 会照原样印出来；字段的值请用单独的元素',
    UNKNOWN_FIELD: '用到了没有声明的字段',
    CONDITION: '这个字段不能这样比较，或永远不会等于这个值',
    DOES_NOT_FIT: '文字比它的框高',
    NAME: '标签要有名称；PHI 已经有的标签不能改名',
    PHI_INCOMPATIBLE: 'PHI 的版本和平台不符，请联系平台运营方',
    NOT_PRINTED: 'PHI 不能打印这个分辨率、元素、旋转或条码，或只有一种打印机能打印',
    IMAGE: '图片已经不在，或不是标签里写的那一张',
    NO_PHI: '这里没有连接打印产品 PHI，请联系平台运营方',
  };
  const CODES = {
    PHI_UNAVAILABLE: 'PHI 没有应答',
    PHI_DENIED: 'PHI 不接受这个平台的密钥，请联系平台运营方',
    PHI_ANSWER: '应答的不是平台认识的 PHI，请联系平台运营方',
    PHI_NOT_CONFIGURED: '服务器配置里没有这个租户的 PHI，请联系平台运营方',
    PHI_REFUSED: 'PHI 拒绝了这个标签',
    PHI_CONFLICT: 'PHI 里已经有内容不同的同一版本，或名称被另一个标签用了；没有覆盖任何内容',
    INTEGRITY_FAILURE: '保存的内容和它的校验值不符，没有发给 PHI，请联系平台运营方',
  };
  const place = v => v === undefined || (typeof v === 'string' && v.length <= 200);
  const known = (words, v) => typeof v === 'string' && Object.hasOwn(words, v);
  return {
    codes: CODES,
    // What a refusal says of a label, or nothing when it is not one the page knows.
    read(problem) {
      const d = problem && problem.detail,
        p = problem && problem.phi;
      if (
        p &&
        known(CODES, p.code) &&
        (p.reason === undefined || (typeof p.reason === 'string' && p.reason.length <= 1000))
      )
        return {phi: true, code: p.code, text: CODES[p.code], reason: p.reason || ''};
      if (d && known(REASONS, d.reason) && place(d.element) && place(d.field))
        return {phi: false, code: d.reason, text: REASONS[d.reason], element: d.element || '', field: d.field || ''};
      return undefined;
    },
  };
})();
window.createReportingLabels = function (ports) {
  const root = document.getElementById('page-labels');
  if (!root) return null;
  const refusal = window.reportingLabelRefusal;
  const node = (tag, text, className) => {
    const n = document.createElement(tag);
    if (text !== undefined) n.textContent = text;
    if (className) n.className = className;
    return n;
  };
  // A name or a text a person or PHI gave is not the console's to translate (lang.js).
  const verbatim = n => {
    n.setAttribute('translate', 'no');
    return n;
  };
  const icon = name => {
    const s = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    s.setAttribute('class', 'ic');
    s.setAttribute('aria-hidden', 'true');
    s.setAttribute('focusable', 'false');
    const u = document.createElementNS('http://www.w3.org/2000/svg', 'use');
    u.setAttribute('href', '#s-' + name);
    s.append(u);
    return s;
  };
  const button = (text, fn, className, iconName, id) => {
    const b = node('button', undefined, className || 'btn');
    b.type = 'button';
    if (iconName) b.append(icon(iconName));
    b.append(document.createTextNode(text));
    if (id) b.id = id;
    b.addEventListener('click', fn);
    return b;
  };
  const field = (id, name, control) => {
    const box = node('div', undefined, 'field'),
      label = node('label', name);
    label.htmlFor = control.id = id;
    box.append(label, control);
    return box;
  };
  const refused = () => Object.assign(new Error('INVALID_RESPONSE'), {status: 0, code: 'INVALID_RESPONSE'});
  const words = (v, max) => typeof v === 'string' && v.length <= max;
  const whole = (v, least) => Number.isSafeInteger(v) && v >= least;
  const validID = v => typeof v === 'string' && /^[a-f0-9]{32}$/.test(v);
  const when = at => {
    const t = new Date(at);
    return isNaN(t) ? '' : t.toLocaleString('zh-CN', {hour12: false});
  };
  const MAX_BYTES = 128 << 10; // labels.MaxBytes
  const LEAD = '标签在这里保存和发布，由打印产品 PHI 画出和打印。';
  const STATUS = {
    waiting: ['等待送到 PHI', 'amber'],
    in_phi: ['PHI 可以打印', 'green'],
    refused: ['被 PHI 拒绝', 'red'],
    withdrawing: ['正在撤回', 'amber'],
    withdrawn: ['已撤回', 'neutral'],
  };
  const TYPES = {text: '文字', integer: '整数', decimal: '小数', date: '日期'};
  const LANGUAGES = {zpl: 'ZPL（Zebra 等）', tspl: 'TSPL（TSC 等）'};

  // ---- what the page holds ---------------------------------------------------------------------------------------------------------------
  let listing = null, // {phi, labels}
    view = null, // the version on show, or a file that is not saved yet
    reads = 0, // the latest read
    busy = false,
    list = null, // what PHI prints
    watching = 0;

  const formats = () => (list ? list.output_formats : null);
  const model = window.reportingLabelModel;
  const editor = window.createReportingLabelEditor({
    ...{
      root,
      call: ports.call,
      stale: ports.stale,
      notify: ports.notify,
      quiet: ports.quiet,
      said,
      capabilities,
      languages: LANGUAGES,
    },
    ui: {node, button, field, verbatim, heading},
    left: () => leave(),
    saved: id => show(id),
  });
  // Something else is on the page than the list.
  const elsewhere = () => !!view || editor.active();

  // ---- answers, checked -------------------------------------------------------------------------------------------------------------------
  const validStanding = v =>
    !!v &&
    whole(v.version, 1) &&
    Object.hasOwn(STATUS, v.status) &&
    whole(v.attempts, 0) &&
    (v.code === undefined || words(v.code, 40)) &&
    (v.reason === undefined || words(v.reason, 1000));
  const validCapabilities = c =>
    !!c &&
    [c.dpi, c.rotations, c.output_formats, c.symbologies].every(Array.isArray) &&
    c.output_formats.length > 0 &&
    c.output_formats.every(f => words(f, 20)) &&
    c.dpi.every(n => whole(n, 1)) &&
    c.symbologies.every(s => !!s && words(s.id, 40) && words(s.kind, 20) && Array.isArray(s.output_formats));
  // Asked once: what a PHI prints changes with its version.
  async function capabilities() {
    if (!list) {
      const c = await ports.call('/labels/capabilities');
      if (!validCapabilities(c)) throw refused();
      list = c;
    }
    return list;
  }
  const validItem = v =>
    !!v &&
    validID(v.id) &&
    words(v.name, 200) &&
    whole(v.latest_version, 1) &&
    whole(v.revision, 0) &&
    Array.isArray(v.versions) &&
    v.versions.every(validStanding);
  const validField = f => !!f && words(f.name, 40) && words(f.label, 200) && Object.hasOwn(TYPES, f.type);
  const validEntry = v =>
    !!v &&
    validID(v.id) &&
    whole(v.version, 1) &&
    typeof v.saved_by_me === 'boolean' &&
    !!v.template &&
    words(v.template.name, 200) &&
    Array.isArray(v.template.fields) &&
    v.template.fields.every(validField);
  const validRelease = v =>
    !!v &&
    whole(v.revision, 0) &&
    Array.isArray(v.versions) &&
    v.versions.every(validStanding) &&
    Array.isArray(v.history) &&
    v.history.every(h => !!h && whole(h.version, 1) && ['publish', 'withdraw'].includes(h.action));

  // Why something was not done: PHI's words, the label's own fault with its place, or what the console says of every failure.
  function said(error) {
    const l = error.label;
    if (!l) return error.status === 409 ? '标签已经被改过，请重新打开后再试' : ports.message(error);
    if (l.reason) return l.text + '：' + l.reason;
    if (l.element) return '元素 ' + l.element + '：' + l.text;
    if (l.field) return '字段 ' + l.field + '：' + l.text;
    return l.text;
  }
  const tell = (what, error) => {
    if (!ports.stale(error)) ports.notify(what + '：' + said(error), 'error');
  };

  // ---- the list ----------------------------------------------------------------------------------------------------------------------------
  function heading(title, lead, own, ...tools) {
    const top = node('div', undefined, 'page-heading'),
      text = node('div'),
      h = node('h1', title);
    h.tabIndex = -1;
    if (own) verbatim(h);
    text.append(h, node('p', lead));
    top.append(text);
    const box = node('div', undefined, 'page-actions');
    box.append(...tools);
    top.append(box);
    return top;
  }
  function empty(title, text, ...more) {
    const box = node('div', undefined, 'empty'),
      picture = node('span', undefined, 'empty-icon');
    picture.append(icon('page'));
    box.append(picture, node('b', title), node('p', text), ...more);
    return box;
  }
  async function load(focus) {
    const read = ++reads;
    if (!listing) root.replaceChildren(heading('标签', LEAD), node('p', '正在读取…', 'help'));
    try {
      const v = await ports.call('/labels');
      if (typeof v.phi !== 'boolean' || !Array.isArray(v.labels) || !v.labels.every(validItem)) throw refused();
      if (read !== reads) return;
      listing = v;
      if (!elsewhere()) renderList(focus);
    } catch (error) {
      if (ports.stale(error) || read !== reads || elsewhere()) return;
      root.replaceChildren(
        heading('标签', LEAD),
        empty(
          '标签没有读到',
          ports.message(error),
          button('重试', () => load())
        )
      );
    }
  }
  const pill = (version, status) =>
    node('span', '版本 ' + version + ' · ' + STATUS[status][0], 'pill ' + STATUS[status][1]);
  // The input that takes a label's file, and the button that opens it.
  function taker(text, className, id, onto) {
    const file = node('input');
    file.type = 'file';
    file.accept = '.json,application/json';
    file.hidden = true;
    file.id = id + '-file';
    file.addEventListener('change', () => {
      const chosen = file.files[0];
      file.value = '';
      if (chosen) take(chosen, onto);
    });
    return [button(text, () => file.click(), className + ' needs-designer', 'upload', id), file];
  }
  function renderList(focus) {
    const tools = [button('刷新', () => load(), 'btn ghost', 'refresh', 'labels-refresh')];
    if (listing.phi)
      tools.push(
        ...taker('上传标签', 'btn', 'labels-new', null),
        button(
          '新建标签',
          () => {
            if (editor.unsaved()) return ports.notify('有未保存的修改：先保存或放弃。', 'error');
            reads++;
            editor.create();
          },
          'btn primary needs-designer',
          'plus',
          'labels-create'
        )
      );
    root.replaceChildren(heading('标签', LEAD, false, ...tools));
    const left = editor.unsaved();
    if (left) {
      const note = node('div', undefined, 'dataset-unsaved report-line');
      note.id = 'labels-unsaved';
      note.append(
        node('span', '有未保存的修改：'),
        left.name ? verbatim(node('b', left.name)) : node('b', '没有名称的标签'),
        button('继续编辑', () => editor.resume(), 'btn small', undefined, 'labels-resume'),
        button(
          '放弃修改',
          () => {
            editor.drop();
            renderList(true);
          },
          'btn small ghost',
          undefined,
          'labels-discard'
        )
      );
      root.append(note);
    }
    if (!listing.phi)
      root.append(
        node(
          'p',
          '这里没有连接打印产品 PHI，所以不能保存和发布标签。平台运营方在服务器配置里写入 PHI 以后才能使用；已有的标签仍可以查看、撤回和删除。',
          'report-silent'
        )
      );
    if (!listing.labels.length) {
      root.append(
        empty(
          '还没有标签',
          listing.phi ? '新建一个标签，在画布上设计，保存以后发布给 PHI。' : '连接 PHI 以后，在这里保存第一个标签。'
        )
      );
      return;
    }
    const panel = node('article', undefined, 'panel'),
      wrap = node('div', undefined, 'table-wrap'),
      table = node('table', undefined, 'tasks-table'),
      head = node('tr'),
      thead = node('thead'),
      body = node('tbody');
    table.id = 'labels-table';
    for (const t of ['标签', '状态', '最近保存']) head.append(node('th', t));
    thead.append(head);
    for (const v of listing.labels) {
      const row = node('tr'),
        name = node('td'),
        state = node('td'),
        open = button(v.name, () => show(v.id), 'link-button');
      open.dataset.label = v.id;
      name.append(verbatim(open));
      const shown = v.versions.filter(s => s.status !== 'withdrawn' || s.version === v.latest_version);
      for (const s of shown) state.append(pill(s.version, s.status), ' ');
      if (!shown.some(s => s.version === v.latest_version))
        state.append(node('span', '版本 ' + v.latest_version + ' · 未发布', 'pill neutral'));
      row.append(name, state, node('td', when(v.saved_at)));
      body.append(row);
    }
    table.append(thead, body);
    wrap.append(table);
    panel.append(wrap);
    root.append(panel);
    if (focus) root.querySelector('h1').focus({preventScroll: true});
  }

  // ---- a label on show ---------------------------------------------------------------------------------------------------------------------
  async function show(id, version) {
    const read = ++reads,
      path = '/labels/' + id;
    try {
      const [latest, release] = await Promise.all([ports.call(path), ports.call(path + '/release')]);
      const entry = version && version !== latest.version ? await ports.call(path + '?version=' + version) : latest;
      if (!validEntry(latest) || !validEntry(entry) || !validRelease(release)) throw refused();
      if (read !== reads) return;
      view = {
        id,
        version: entry.version,
        latest: latest.version,
        template: entry.template,
        mine: entry.saved_by_me,
        at: entry.saved_at,
        release,
        phi: !listing || listing.phi,
        values: null,
      };
      render(true);
      draw(view);
      watch();
    } catch (error) {
      if (read === reads) tell('标签', error);
    }
  }
  // A file somebody chose: looked at like a saved version, and saved only when they say so.
  async function take(file, onto) {
    let template;
    if (file.size > MAX_BYTES) return ports.notify('标签文件最多 128 KiB。', 'error');
    try {
      template = JSON.parse(new TextDecoder('utf-8', {fatal: true}).decode(new Uint8Array(await file.arrayBuffer())));
    } catch (_) {
      return ports.notify('这个文件不是 JSON，没有读入。', 'error');
    }
    if (!template || typeof template !== 'object' || template.kind !== 'label')
      return ports.notify('这个文件不是标签：标签文件的 kind 是 label。', 'error');
    reads++;
    view = {
      id: onto ? onto.id : '',
      version: 0,
      latest: onto ? onto.latest : 0,
      template,
      phi: true,
      values: null,
    };
    render(true);
    draw(view);
  }
  function leave() {
    reads++;
    view = null;
    if (listing) renderList(true);
    load(true);
  }
  const fieldsOf = t => (Array.isArray(t.fields) ? t.fields.filter(validField) : []);

  // PHI's picture of what is on show, with the samples or with the values somebody typed.
  async function draw(v) {
    if (!v.phi) return;
    v.picture = null;
    v.trouble = null;
    renderPicture(v);
    try {
      await capabilities();
      v.format = v.format || formats()[0];
      const asked = {template: v.template, output_format: v.format};
      if (v.values) asked.values = v.values;
      const bytes = await ports.call('/labels/previews', {method: 'POST', body: asked, binary: 'image/png'});
      let raw = '';
      for (const b of bytes) raw += String.fromCharCode(b);
      const img = node('img');
      img.id = 'label-image';
      img.alt = 'PHI 画出的标签';
      img.src = 'data:image/png;base64,' + btoa(raw);
      // Shown when it can be seen at once, in its size: what is below it, the buttons above all, does not move under somebody's hand. What is
      // no picture is not published on.
      if (img.decode)
        await img.decode().catch(() => {
          throw refused();
        });
      v.picture = img;
    } catch (error) {
      if (ports.stale(error)) return;
      v.trouble = error;
    }
    if (view === v) {
      renderPicture(v);
      renderActions(v);
    }
  }
  function renderPicture(v) {
    const box = document.getElementById('label-picture');
    if (!box || !v.phi) return;
    box.style.minHeight = v.picture || v.trouble ? '' : room(v.template, box);
    if (!v.picture && !v.trouble) box.replaceChildren(node('p', 'PHI 正在画…', 'help'));
    else if (v.trouble) {
      // PHI's own words stand by themselves: they are not the console's to translate.
      const l = v.trouble.label,
        known = l && l.reason ? model.explain(l.reason) : '',
        p = node('p', (l && l.reason ? known || l.text : said(v.trouble)) + '。没有预览，也不能发布。', 'report-wrong');
      p.id = 'label-trouble';
      box.replaceChildren(p);
      if (l && l.reason) box.append(verbatim(node('code', l.reason)));
      box.append(button('再试一次', () => draw(v), 'btn small', 'refresh', 'label-redraw'));
    } else {
      box.replaceChildren(v.picture);
    }
  }
  // The height the picture will have, kept free for it: PHI draws a dot of the printer as a pixel, and the style bounds it.
  function room(t, box) {
    const [w, h] = [t.width, t.height].map(mm => (mm / 25.4) * t.dpi),
      height = h * Math.min(1, box.clientWidth / w, (0.6 * window.innerHeight) / h);
    return height > 0 && height < 10000 ? Math.round(height) + 'px' : '';
  }
  function picturePanel(v) {
    const panel = node('article', undefined, 'panel label-look'),
      head = node('div', undefined, 'panel-heading'),
      text = node('div'),
      body = node('div', undefined, 'label-body'),
      side = node('form', undefined, 'label-values'),
      box = node('div');
    text.append(
      node('h2', 'PHI 画出的样子'),
      node('p', '这就是打印机会收到的内容。先用样例值，也可以换成别的值看看。')
    );
    head.append(text);
    box.id = 'label-picture';
    box.setAttribute('aria-live', 'polite');
    if (!v.phi) box.append(node('p', '这里没有连接 PHI，不能预览。', 'help'));
    else {
      const language = node('select');
      for (const f of formats() || []) {
        const o = node('option', LANGUAGES[f] || f);
        o.value = f;
        language.append(o);
      }
      if (formats()) {
        language.value = v.format || formats()[0];
        side.append(field('label-format', '打印机', language));
        language.addEventListener('change', () => {
          v.format = language.value;
          draw(v);
        });
      }
      const inputs = new Map();
      for (const f of fieldsOf(v.template)) {
        const i = node('input');
        i.type = 'text';
        i.autocomplete = 'off';
        i.value = v.values && Object.hasOwn(v.values, f.name) ? v.values[f.name] : String(f.sample || '');
        inputs.set(f.name, i);
        const line = field('label-value-' + f.name, f.label, i);
        verbatim(line.querySelector('label'));
        side.append(line);
      }
      if (inputs.size) {
        const go = button('用这些值再画', () => {}, 'btn small', 'refresh', 'label-values-go');
        go.type = 'submit';
        // The longest values are what has to fit: a designer sees them without typing them.
        const fill = button(
          '填最长的值',
          () => {
            const longest = model.longest(v.template);
            for (const [name, i] of inputs) i.value = longest[name] ?? '';
            side.requestSubmit();
          },
          'btn small',
          undefined,
          'label-values-longest'
        );
        const line = node('div', undefined, 'report-line');
        line.append(go, fill);
        side.append(line);
      }
      side.addEventListener('submit', event => {
        event.preventDefault();
        v.values = Object.fromEntries([...inputs].map(([name, i]) => [name, i.value]));
        draw(v);
      });
    }
    body.append(box, side);
    panel.append(head, body);
    return panel;
  }

  // ---- where the versions stand, and what can be done ------------------------------------------------------------------------------------
  const standing = (v, version) => v.release && v.release.versions.find(s => s.version === version);
  // One sentence a piece, so that each is translated by itself.
  function explain(s) {
    const why = s.code && refusal.codes[s.code] ? refusal.codes[s.code] : '';
    if (s.status === 'in_phi') return ['PHI 已经有这个版本。'];
    if (s.status === 'withdrawn') return ['PHI 不再打印这个版本。'];
    if (s.status === 'refused') return [why || 'PHI 没有收下这个版本'];
    const start =
      s.status === 'waiting' ? 'PHI 还没有这个版本，现在还打印不了。' : '撤回还没有送到 PHI，它可能还会打印。';
    return why ? [start, '已经试了 ' + s.attempts + ' 次，会自动再试。', why] : [start];
  }
  function renderActions(v) {
    const box = document.getElementById('label-actions');
    if (!box) return;
    box.replaceChildren();
    if (!v.version) {
      const save = button(
        v.id ? '保存为版本 ' + (v.latest + 1) : '保存为新标签',
        () => store(v),
        'btn primary needs-designer',
        'save',
        'label-save'
      );
      save.disabled = busy;
      // The canvas opens a file whose template is sound: PHI drew it, or its fault is one that only PHI or its image can have. A file with
      // another fault may lack what the canvas draws with.
      const l = v.trouble && v.trouble.label;
      if (v.picture || (l && (l.phi || ['IMAGE', 'NOT_PRINTED'].includes(l.code))))
        box.append(button('在画布上改', () => edit(v), 'btn needs-designer', 'edit', 'label-edit'));
      box.append(
        save,
        button('不保存', () => (v.id ? show(v.id) : leave()), 'btn', undefined, 'label-drop')
      );
      return;
    }
    if (v.asking) return box.append(confirmation(v));
    const s = standing(v, v.version);
    if (!s || s.status === 'refused') {
      const publish = button(
        s ? '再次发布版本 ' + v.version : '发布版本 ' + v.version,
        () => ask(v, 'publish'),
        'btn primary needs-publisher',
        'publish',
        'label-publish'
      );
      publish.disabled = busy || !v.picture;
      box.append(publish);
    }
    if (s && (s.status === 'waiting' || s.status === 'in_phi')) {
      const withdraw = button(
        '撤回版本 ' + v.version,
        () => ask(v, 'withdraw'),
        'btn needs-publisher',
        undefined,
        'label-withdraw'
      );
      withdraw.disabled = busy;
      box.append(withdraw);
    }
    // A label goes only when PHI has nothing of it.
    if (!v.release.versions.some(x => ['waiting', 'in_phi', 'withdrawing'].includes(x.status))) {
      const remove = button('删除标签', () => ask(v, 'delete'), 'btn ghost needs-designer', 'trash', 'label-delete');
      remove.disabled = busy;
      box.append(remove);
    }
  }
  // The canvas goes on from this version, or from the file that is not saved.
  function edit(v) {
    const taken = s => ['waiting', 'in_phi', 'withdrawing'].includes(s.status);
    if (editor.unsaved()) return ports.notify('有未保存的修改：先保存或放弃。', 'error');
    reads++;
    view = null;
    editor
      .start({
        ...{id: v.id, latest: v.latest, base: v.version, template: v.template, unsaved: !v.version},
        locked: !!v.release && v.release.versions.some(taken),
      })
      .then(() => {
        // PHI did not say what it prints: the page stays as it is.
        if (!editor.active() && !view) view = v;
      });
  }
  function ask(v, action) {
    v.asking = action;
    renderActions(v);
    document.getElementById('label-confirm')?.focus();
  }
  function confirmation(v) {
    const box = node('div', undefined, 'dataset-ask'),
      line = node('div', undefined, 'report-line');
    box.setAttribute('role', 'group');
    box.setAttribute('aria-label', '确认');
    box.append(
      node(
        'p',
        v.asking === 'publish'
          ? '发布以后，版本 ' + v.version + ' 会送到 PHI，业务系统就能用它打印。请先看上面的图：打印出来就是这个样子。'
          : v.asking === 'withdraw'
            ? '撤回以后，PHI 不再打印版本 ' + v.version + '，这个版本也不能再发布。已经打印的不受影响。'
            : '所有版本都会删除，不能恢复。'
      )
    );
    line.append(
      button(
        v.asking === 'publish' ? '确认发布' : v.asking === 'withdraw' ? '确认撤回' : '确认删除',
        () => (v.asking === 'delete' ? remove(v) : release(v, v.asking)),
        v.asking === 'delete' ? 'btn danger' : 'btn primary', // what cannot be undone looks it
        undefined,
        'label-confirm'
      ),
      button('取消', () => {
        v.asking = null;
        renderActions(v);
      })
    );
    box.append(line);
    return box;
  }
  function renderStandings(v) {
    const box = document.getElementById('label-standings');
    if (!box) return;
    box.replaceChildren();
    if (!v.release.versions.length) box.append(node('p', '还没有发布过。', 'help'));
    const list = node('ul', undefined, 'dataset-versions');
    for (const s of [...v.release.versions].sort((a, b) => b.version - a.version)) {
      const line = node('li'),
        text = node('span', undefined, 'help');
      for (const t of explain(s)) text.append(node('span', t), ' ');
      line.dataset.version = s.version;
      line.append(pill(s.version, s.status), text);
      if (s.status === 'refused' && s.reason) line.append(verbatim(node('code', s.reason)));
      list.append(line);
    }
    box.append(list);
    if (v.release.history.length) {
      const more = node('details', undefined, 'dataset-history'),
        lines = node('ul');
      more.append(node('summary', '经过'));
      for (const h of [...v.release.history].reverse())
        lines.append(
          node(
            'li',
            when(h.at) +
              ' · ' +
              (h.action === 'publish' ? '发布版本 ' + h.version : '撤回版本 ' + h.version) +
              ' · ' +
              (h.by_me ? '由您' : '由同事')
          )
        );
      more.append(lines);
      box.append(more);
    }
  }
  function render(focus) {
    const v = view,
      t = v.template,
      back = button('全部标签', leave, 'btn small ghost', 'left', 'label-back'),
      size = [t.width, t.height].every(n => typeof n === 'number') ? t.width + ' × ' + t.height + ' 毫米' : '',
      facts = [
        v.version
          ? '版本 ' + v.version + '，共 ' + v.latest + ' 个'
          : v.id
            ? '还没有保存，会成为版本 ' + (v.latest + 1)
            : '还没有保存',
        size,
        Number.isSafeInteger(t.dpi) ? t.dpi + ' dpi' : '',
        v.version ? when(v.at) + ' ' + (v.mine ? '由您保存' : '由同事保存') : '',
      ];
    const tools = [];
    if (v.version) {
      if (v.latest > 1) {
        const pick = node('select');
        pick.setAttribute('aria-label', '版本');
        pick.id = 'label-version';
        for (let n = v.latest; n > 0; n--) {
          const o = node('option', '版本 ' + n);
          o.value = n;
          pick.append(o);
        }
        pick.value = String(v.version);
        pick.addEventListener('change', () => show(v.id, Number(pick.value)));
        tools.push(pick);
      }
      tools.push(button('下载文件', () => download(v), 'btn', 'download', 'label-download'));
      if (v.phi)
        tools.push(
          ...taker('上传新版本', 'btn', 'label-next', {id: v.id, latest: v.latest}),
          button('编辑', () => edit(v), 'btn needs-designer', 'edit', 'label-edit')
        );
    }
    root.replaceChildren(
      back,
      heading(
        words(t.name, 200) && t.name ? t.name : '没有名称的标签',
        facts.filter(Boolean).join(' · '),
        true,
        ...tools
      ),
      picturePanel(v)
    );
    const panel = node('article', undefined, 'panel label-state'),
      head = node('div', undefined, 'panel-heading'),
      text = node('div'),
      body = node('div', undefined, 'label-body'),
      actions = node('div', undefined, 'report-line');
    text.append(node('h2', v.version ? '发布到 PHI' : '保存'));
    head.append(text);
    actions.id = 'label-actions';
    if (v.version) {
      const list = node('div');
      list.id = 'label-standings';
      list.setAttribute('aria-live', 'polite');
      body.append(list);
    }
    body.append(actions);
    panel.append(head, body);
    root.append(panel, fieldsPanel(t));
    if (v.version) renderStandings(v);
    renderPicture(v);
    renderActions(v);
    if (focus) root.querySelector('h1').focus({preventScroll: true});
  }
  // What whoever prints has to send.
  function fieldsPanel(t) {
    const panel = node('article', undefined, 'panel'),
      head = node('div', undefined, 'panel-heading'),
      text = node('div'),
      fields = fieldsOf(t);
    text.append(node('h2', '打印时要给的值'), node('p', '业务系统按字段名把值交给 PHI。'));
    head.append(text);
    panel.append(head);
    if (!fields.length) {
      panel.append(empty('这个标签没有字段', '每次打印的内容都一样。'));
      return panel;
    }
    const wrap = node('div', undefined, 'table-wrap'),
      table = node('table', undefined, 'tasks-table'),
      titles = node('tr'),
      thead = node('thead'),
      body = node('tbody');
    table.id = 'label-fields';
    for (const c of ['字段名', '含义', '类型', '必填', '最长']) titles.append(node('th', c));
    thead.append(titles);
    for (const f of fields) {
      const row = node('tr'),
        name = node('td');
      name.append(node('code', f.name));
      row.append(
        name,
        verbatim(node('td', f.label)),
        node('td', TYPES[f.type]),
        node('td', f.required === true ? '是' : '否'),
        node('td', whole(f.max_length, 1) ? String(f.max_length) : '—')
      );
      body.append(row);
    }
    table.append(thead, body);
    wrap.append(table);
    panel.append(wrap);
    return panel;
  }

  // ---- what is done ------------------------------------------------------------------------------------------------------------------------
  // One thing at a time; the page says how it ended.
  async function act(v, what, work) {
    if (busy) return;
    busy = true;
    renderActions(v);
    try {
      await work();
    } catch (error) {
      tell(what, error);
    } finally {
      busy = false;
      if (view === v) renderActions(v);
    }
  }
  const store = v =>
    act(v, '保存标签', async () => {
      const saved = await ports.call('/labels', {
        method: 'POST',
        body: {id: v.id, expected_version: v.latest, template: v.template},
      });
      if (!validEntry(saved)) throw refused();
      ports.notify('已保存为版本 ' + saved.version + '。发布以后 PHI 才能打印它。', 'success');
      if (view === v) await show(saved.id);
    });
  const release = (v, action) =>
    act(v, action === 'publish' ? '发布标签' : '撤回标签', async () => {
      v.asking = null;
      const state = await ports.call('/labels/' + v.id + '/release', {
        method: 'POST',
        body: {action, version: v.version, expected_revision: v.release.revision},
      });
      if (!validRelease(state)) throw refused();
      v.release = state;
      v.told = v.version;
      ports.notify(
        action === 'publish'
          ? '版本 ' + v.version + ' 已发布，正在送到 PHI。'
          : '版本 ' + v.version + ' 已撤回，正在告诉 PHI。',
        'success'
      );
      if (view !== v) return;
      renderStandings(v);
      watch();
    });
  const remove = v =>
    act(v, '删除标签', async () => {
      v.asking = null;
      await ports.call('/labels/' + v.id, {method: 'DELETE'});
      ports.notify('标签已删除。', 'success');
      if (view === v) leave();
    });
  function download(v) {
    const url = URL.createObjectURL(new Blob([JSON.stringify(v.template, null, 2) + '\n'], {type: 'application/json'})),
      link = node('a');
    link.href = url;
    link.download = 'label-' + v.id.slice(0, 8) + '-v' + v.version + '.json';
    document.body.append(link);
    link.click();
    link.remove();
    setTimeout(() => URL.revokeObjectURL(url), 1000);
  }
  // The message at the top said that a version is on its way: how that ended replaces it.
  function arrived(v) {
    const s = v.told && standing(v, v.told);
    if (!s || s.status === 'waiting' || s.status === 'withdrawing') return;
    v.told = 0;
    if (s.status === 'in_phi') ports.notify('版本 ' + s.version + ' 已经到 PHI，可以打印了。', 'success');
    else if (s.status === 'withdrawn') ports.notify('版本 ' + s.version + ' 已撤回，PHI 不再打印它。', 'success');
    else ports.notify('PHI 拒绝了版本 ' + s.version + '，原因见下面。', 'error');
  }
  // While a version is on its way the page asks how it went: soon at first, then every half minute, and not while nobody looks at it.
  function watch() {
    clearTimeout(watching);
    let wait = 1000;
    const next = () => {
      const v = view;
      if (!v || !v.release || !v.release.versions.some(s => s.status === 'waiting' || s.status === 'withdrawing'))
        return;
      watching = setTimeout(async () => {
        wait = Math.min(wait * 2, 30000);
        if (view !== v) return;
        if (!root.hidden && !document.hidden)
          try {
            const state = await ports.call('/labels/' + v.id + '/release');
            if (view !== v || !validRelease(state)) return;
            v.release = state;
            renderStandings(v);
            arrived(v);
            if (!v.asking) renderActions(v);
          } catch (error) {
            // The next round asks again; signed out, there is none.
            if (ports.stale(error)) return;
          }
        next();
      }, wait);
    };
    next();
  }

  return {
    show() {
      if (editor.active()) return;
      if (view && view.version) show(view.id, view.version);
      else if (view) render(true);
      else load();
    },
    clear() {
      reads++;
      clearTimeout(watching);
      listing = view = list = null;
      busy = false;
      editor.clear();
      root.replaceChildren();
    },
  };
};
