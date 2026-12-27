'use strict';
// The print of a label (L4, docs/ADR_0038_PRINT_FROM_HERE.md, docs/L4_SCOPE.md): the values are typed or scanned, a printer is chosen, and
// PHI is handed the label with them. labels.js opens this view and takes over again when somebody leaves it.
//
// It is made for a person who stands at a printer with a scanner: the first box has the focus, Enter goes to the next one and never prints by
// itself, and after a print the first box has the focus again with its value selected.
//
// Nobody knows whether PHI has a print it did not answer to. The same content is therefore sent again under the same key, which PHI prints
// once; other content is another print. What came of a print is PHI's word: the page never says that paper came out when PHI does not.
//
// Ports (labels.js): root; ui (its builders); call, stale, notify, quiet as app.js gives them; said(error) → why something failed;
// capabilities() → what PHI prints; languages → their names; look(id, version) → the label's own page; left() → the list again.
window.createReportingLabelPrint = function (ports) {
  const {root, call, stale, notify, said, capabilities, languages} = ports,
    {node, button, field, verbatim, heading, when} = ports.ui,
    model = window.reportingLabelModel;
  const MAX_COPIES = 500, // labels.MaxCopies
    WAIT = 500, // ms without a change before PHI is asked for the picture
    REST = 1000; // ms after a print in which a second click of the same hand prints nothing
  // PHI's stages in words, and what somebody does about them.
  const STAGES = {
    WAITING: ['等待打印', 'amber', ''],
    PRINTING: ['正在打印', 'blue', ''],
    SENT: ['已送到打印机', 'green', ''],
    PRINTED: ['已打印', 'green', ''],
    CHECK: ['需要核对', 'amber', '不能确定有没有印出来：先看打印机，再决定要不要重新打印。'],
    STOPPED: ['没有开始', 'red', ''],
    NOT_PRINTED: ['没有印出来', 'red', '可以重新打印。'],
    CANCELED: ['已取消', 'neutral', ''],
  };
  const HOLDS = {
    RENDER_FAILED: 'PHI 画不出这张标签，请检查填的值。',
    ROUTING_NO_ELIGIBLE_PRINTER: '这台打印机不能用，请换一台再打印。',
    DISPATCH_FAILED: '没有送到打印机所在的电脑，请重新打印。',
  };
  const MOVING = ['WAITING', 'PRINTING'];

  let d = null, // the label that is being printed
    last = null, // the printer that was used last, for the next label
    list = 0, // the latest question for the prints
    polling = 0,
    drawing = 0;
  const known = new Map(); // what this page printed: PHI's job → its values in one line

  const $ = id => document.getElementById(id);
  const words = (v, max) => typeof v === 'string' && v.length <= max;
  const validPrinter = p =>
    !!p &&
    ['device', 'printer', 'name', 'site', 'language'].every(k => words(p[k], 400)) &&
    p.printer !== '' &&
    typeof p.online === 'boolean';
  const validPrint = p =>
    !!p &&
    ['id', 'stage', 'device', 'printer', 'at'].every(k => words(p[k], 400)) &&
    Number.isSafeInteger(p.copies) &&
    (p.hold === undefined || words(p.hold, 64));
  const refused = () => Object.assign(new Error('INVALID_RESPONSE'), {status: 0, code: 'INVALID_RESPONSE'});
  const nameOf = p => p.device + '\n' + p.printer;
  const chosen = () => d.printers && d.printers.find(p => nameOf(p) === d.printer);

  // ---- the values -------------------------------------------------------------------------------------------------------------------------
  // What is wrong with a value, or nothing. The server holds it to the same rules; here it is said while somebody still looks at the box.
  function wrong(f, v) {
    if (!v.trim()) return f.required ? '请填写' : '';
    const n = [...v].length;
    if (f.max_length && n > f.max_length) return '最多 ' + f.max_length + ' 个字，现在是 ' + n + ' 个';
    if (f.type === 'integer' && !/^-?\d+$/.test(v)) return '请填整数，例如 12';
    if (f.type === 'decimal' && !/^-?\d+(\.\d+)?$/.test(v)) return '请填数字，例如 12.5';
    if (f.type === 'date' && !/^\d{4}-\d\d-\d\d$/.test(v)) return '请选择日期';
    return '';
  }
  // What is sent: a field that was left empty is not in it.
  const values = () => Object.fromEntries([...d.values].filter(([, v]) => v.trim() !== ''));
  const sound = () => d.fields.every(f => !wrong(f, d.values.get(f.name)));
  function mark(name, text) {
    const input = $('lp-value-' + name),
      p = $('lp-wrong-' + name);
    if (!input) return;
    p.textContent = text;
    input.setAttribute('aria-invalid', String(!!text));
  }
  function valueBox(f, at) {
    const input = node('input');
    input.type = f.type === 'date' ? 'date' : 'text';
    input.autocomplete = 'off';
    input.spellcheck = false;
    if (f.type === 'integer') input.inputMode = 'numeric';
    if (f.type === 'decimal') input.inputMode = 'decimal';
    if (f.sample) input.placeholder = '例：' + f.sample;
    input.value = d.values.get(f.name);
    const box = field('lp-value-' + f.name, f.label, input),
      note = node('p', '', 'report-wrong');
    const name = verbatim(box.querySelector('label'));
    if (!f.required) {
      const line = node('div', undefined, 'lp-name');
      name.replaceWith(line);
      line.append(name, node('span', '可以不填', 'help'));
    }
    // Two short values stand side by side, so that a label of many still fits on the screen with its button.
    if (f.type !== 'text' || (f.max_length && f.max_length <= 20)) box.classList.add('lp-short');
    note.id = 'lp-wrong-' + f.name;
    input.setAttribute('aria-describedby', note.id);
    if (f.required) input.required = true;
    box.append(note);
    input.addEventListener('input', () => {
      d.values.set(f.name, input.value);
      if (note.textContent) mark(f.name, wrong(f, input.value));
      changed();
      draw(WAIT);
    });
    input.addEventListener('change', () => mark(f.name, input.value ? wrong(f, input.value) : ''));
    input.addEventListener('keydown', event => {
      // Enter also ends the choice of a Chinese word: that one is the input method's.
      if (event.key !== 'Enter' || event.isComposing) return;
      event.preventDefault();
      const next = d.fields[at + 1];
      if (next) focus('lp-value-' + next.name);
      else ($('lp-printer') && !d.printer ? $('lp-printer') : $('lp-go')).focus();
    });
    return box;
  }
  function focus(id) {
    const el = $(id);
    if (!el) return;
    el.focus();
    if (el.select && el.type === 'text') el.select();
  }

  // ---- the printer ------------------------------------------------------------------------------------------------------------------------
  async function printers() {
    const v = d;
    v.printers = v.away = null;
    renderPrinters();
    try {
      const got = await call('/labels/printers');
      if (!got || !Array.isArray(got.printers) || !got.printers.every(validPrinter)) throw refused();
      v.printers = got.printers;
    } catch (error) {
      if (stale(error)) return;
      v.away = error;
    }
    if (d !== v) return;
    if (v.printers) {
      const there = name => v.printers.some(p => nameOf(p) === name);
      if (!there(v.printer)) v.printer = there(last) ? last : v.printers.length === 1 ? nameOf(v.printers[0]) : '';
    }
    renderPrinters();
    renderPrints();
    draw(0);
  }
  function renderPrinters() {
    const box = $('lp-printers');
    if (!box) return;
    const again = () => button('重新读取', printers, 'btn small', 'refresh', 'lp-printers-again');
    if (!d.printers && !d.away) return box.replaceChildren(node('p', '正在读取打印机…', 'help'));
    if (d.away) {
      box.replaceChildren(node('p', '打印机没有读到：' + said(d.away), 'report-wrong'), again());
      return renderGo();
    }
    if (!d.printers.length) {
      box.replaceChildren(
        node('p', '这里还没有打印机。先在打印机所在的电脑上安装并连接 PHI，打印机就会出现在这里。', 'report-wrong'),
        again()
      );
      return renderGo();
    }
    const select = node('select'),
      none = node('option', '选择打印机'),
      sites = [...new Set(d.printers.map(p => p.site))];
    none.value = '';
    if (!d.printer) select.append(none);
    // Those that can print now come first, by site when there is a choice of them. An office printer would print the commands of a label as
    // text: what PHI does not know as a label printer is not mixed in with them.
    const add = (name, some, own) => {
      if (!some.length) return;
      const group = name ? node('optgroup') : select;
      if (name) {
        group.label = name;
        if (own) verbatim(group);
        select.append(group);
      }
      for (const p of some) {
        // Two queues of one name are told apart by their computers.
        const twin = d.printers.some(o => o !== p && o.name === p.name),
          o = node(
            'option',
            [p.name, twin ? p.device : '', !own && sites.length > 1 ? p.site : ''].filter(Boolean).join(' · ')
          );
        o.value = nameOf(p);
        group.append(verbatim(o));
      }
    };
    const ready = d.printers.filter(p => p.online && p.language);
    if (sites.length > 1)
      for (const site of sites)
        add(
          site,
          ready.filter(p => p.site === site),
          true
        );
    else add('', ready);
    add(
      '没有联机',
      d.printers.filter(p => !p.online && p.language)
    );
    add(
      '不确定是不是标签打印机',
      d.printers.filter(p => !p.language)
    );
    select.value = d.printer;
    select.addEventListener('change', () => {
      d.printer = select.value;
      none.remove();
      renderLanguage();
      changed();
      draw(0);
    });
    box.replaceChildren(field('lp-printer', '打印机', select));
    renderLanguage();
    renderGo();
  }
  // What is to be known of the chosen printer: that its computer is off, and what it speaks when PHI cannot tell.
  function renderLanguage() {
    const box = $('lp-language-box'),
      p = chosen();
    if (!box) return;
    box.replaceChildren();
    if (!p) return;
    if (!p.online) {
      const note = node('p', '这台打印机的电脑没有联机：标签会等到它联机再打印。', 'lp-offline');
      note.id = 'lp-offline';
      box.append(note);
    }
    if (p.language) return;
    const select = node('select');
    for (const [value, name] of [['', '选择打印机语言'], ...Object.entries(languages)]) {
      const o = node('option', name);
      o.value = value;
      select.append(o);
    }
    select.value = d.language;
    select.addEventListener('change', () => {
      d.language = select.value;
      changed();
      draw(0);
    });
    box.append(
      field('lp-language', '打印机语言', select),
      node(
        'p',
        'PHI 认不出这台打印机。只有标签打印机才能打印标签：Zebra 选 ZPL，TSC 选 TSPL；办公打印机会印出一堆乱码。',
        'help'
      )
    );
  }
  const language = () => {
    const p = chosen();
    return (p && p.language) || d.language;
  };

  // ---- PHI's picture ----------------------------------------------------------------------------------------------------------------------
  // Drawn with the values once they are all there, before that with the samples. The picture that is there stays until the next one is.
  function draw(wait) {
    clearTimeout(drawing);
    const v = d;
    drawing = setTimeout(async () => {
      const own = v.fields.length > 0 && sound(),
        said = own ? values() : null;
      let format = language();
      const asked = JSON.stringify([said, format]);
      if (asked === v.asked) return;
      v.asked = asked;
      v.pending = true;
      renderPicture();
      let picture = null,
        trouble = null;
      try {
        if (!format) format = (await capabilities()).output_formats[0];
        const body = {template: v.template, output_format: format};
        if (said) body.values = said;
        const bytes = await call('/labels/previews', {method: 'POST', body, binary: 'image/png'});
        let raw = '';
        for (const b of bytes) raw += String.fromCharCode(b);
        picture = node('img');
        picture.id = 'lp-image';
        picture.alt = 'PHI 画出的标签';
        picture.src = 'data:image/png;base64,' + btoa(raw);
        if (picture.decode)
          await picture.decode().catch(() => {
            throw refused();
          });
      } catch (error) {
        if (stale(error)) return;
        trouble = error;
      }
      // An answer to what is no longer in the boxes says nothing.
      if (d !== v || v.asked !== asked) return;
      v.pending = false;
      v.trouble = trouble;
      if (picture) Object.assign(v, {picture, own});
      // PHI may have been away: the next change, or a print, asks again.
      if (trouble) v.asked = '';
      if (trouble && trouble.label && !trouble.label.phi && trouble.label.field)
        mark(trouble.label.field, trouble.label.text);
      renderPicture();
      renderGo();
    }, wait);
  }
  function renderPicture() {
    const box = $('lp-picture');
    if (!box) return;
    const l = d.trouble && d.trouble.label,
      note = node('p', '', 'help');
    note.id = 'lp-state';
    box.replaceChildren(note);
    box.classList.toggle('lp-old', !!d.pending || !!d.trouble);
    if (d.trouble && !d.pending) {
      note.className = 'report-wrong';
      note.textContent = l && l.reason ? '这些值印不出来：' + (model.explain(l.reason) || l.text) : said(d.trouble);
      if (l && l.reason) box.append(verbatim(node('code', l.reason)));
      else box.append(button('再试一次', () => draw(0), 'btn small', 'refresh', 'lp-redraw'));
    } else if (!d.picture) note.textContent = 'PHI 正在画…';
    else if (!d.fields.length) note.textContent = '打印出来就是这个样子。';
    else
      note.textContent = d.own
        ? '按你填的值画的，打印出来就是这个样子。'
        : '这是用样例值画的。填好以后，这里会换成你的内容。';
    if (d.picture) box.append(d.picture);
  }

  // ---- printing ---------------------------------------------------------------------------------------------------------------------------
  // Other content is another print, under a key of its own.
  function changed() {
    d.key = '';
    renderGo();
  }
  function tell(text, kind) {
    const p = $('lp-note');
    if (!p) return;
    p.textContent = text;
    p.className = kind === 'wrong' ? 'report-wrong' : kind === 'unsure' ? 'lp-unsure' : 'help';
  }
  function renderGo() {
    const go = $('lp-go');
    if (!go) return;
    const l = d.trouble && d.trouble.label;
    go.lastChild.textContent = d.sending
      ? '正在交给 PHI…'
      : d.trial
        ? '试打一张'
        : d.copies > 1
          ? '打印 ' + d.copies + ' 张'
          : '打印';
    // What PHI has just refused to draw it does not print either.
    go.disabled = d.sending || d.resting || !d.printers || !d.printers.length || (!!l && l.code === 'PHI_REFUSED');
  }
  function newKey() {
    return [...crypto.getRandomValues(new Uint8Array(16))].map(b => b.toString(16).padStart(2, '0')).join('');
  }
  async function print() {
    const v = d;
    if (v.sending || v.resting) return;
    let first = '';
    for (const f of v.fields) {
      const text = wrong(f, v.values.get(f.name));
      mark(f.name, text);
      if (text && !first) first = 'lp-value-' + f.name;
    }
    if (first) {
      tell('还有没填好的地方。', 'wrong');
      return focus(first);
    }
    const p = chosen();
    if (!p) {
      tell('请选择打印机。', 'wrong');
      return $('lp-printer').focus();
    }
    if (!p.language && !v.language) {
      tell('请选择打印机语言。', 'wrong');
      return $('lp-language').focus();
    }
    if (!Number.isSafeInteger(v.copies) || v.copies < 1 || v.copies > MAX_COPIES) {
      tell('张数要在 1 到 ' + MAX_COPIES + ' 之间。', 'wrong');
      return focus('lp-copies');
    }
    const body = {
      version: v.version,
      values: values(),
      copies: v.copies,
      printer: {device: p.device, printer: p.printer},
    };
    if (!p.language) body.output_format = v.language;
    v.key = v.key || newKey();
    v.sending = true;
    ports.quiet();
    tell('');
    renderGo();
    try {
      const job = await call('/labels/' + v.id + '/prints', {method: 'POST', body, key: v.key});
      if (!validPrint(job)) throw refused();
      last = nameOf(p);
      if (known.size > 100) known.delete(known.keys().next().value);
      known.set(
        job.id,
        v.fields
          .map(f => body.values[f.name])
          .filter(Boolean)
          .slice(0, 3)
          .join(' · ')
      );
      Object.assign(v, {key: '', resting: true});
      setTimeout(() => {
        v.resting = false;
        if (d === v) renderGo();
      }, REST);
      if (d !== v) return;
      tell('');
      v.mine = job.id;
      v.prints = [job, ...(v.prints || []).filter(o => o.id !== job.id)];
      renderPrints();
      poll(700);
      if (v.fields.length) focus('lp-value-' + v.fields[0].name);
    } catch (error) {
      if (stale(error)) return;
      if (d !== v) return notify('打印标签：' + said(error), 'error');
      const l = error.label;
      if (error.status >= 400 && error.status < 500) {
        // A definite no: nothing was printed, and the next try is a new one.
        v.key = '';
        if (l && l.field && !l.phi) {
          mark(l.field, l.text);
          focus('lp-value-' + l.field);
        }
        tell(
          error.code === 'TEMPLATE_NOT_PUBLISHED' ? '这个版本已经撤回，不能再打印。' : '没有打印：' + said(error),
          'wrong'
        );
        if (l && l.code === 'PRINTER') printers();
      } else tell('没有得到应答，不知道 PHI 收到了没有。内容不变时再按一次，不会多印。', 'unsure');
    } finally {
      v.sending = false;
      if (d === v) renderGo();
    }
  }

  // ---- what came of the prints --------------------------------------------------------------------------------------------------------------
  function poll(wait) {
    clearTimeout(polling);
    const v = d;
    polling = setTimeout(async () => {
      if (d !== v) return;
      if (!root.hidden && !document.hidden) await prints();
      if (d === v && v.prints && v.prints.some(p => MOVING.includes(p.stage))) poll(Math.min(wait * 1.6, 15000));
    }, wait);
  }
  async function prints() {
    const v = d,
      read = ++list;
    try {
      const got = await call('/labels/' + v.id + '/prints');
      if (!got || !Array.isArray(got.prints) || !got.prints.every(validPrint)) throw refused();
      if (d !== v || read !== list) return;
      v.prints = got.prints;
      v.lost = null;
    } catch (error) {
      if (stale(error) || d !== v || read !== list) return;
      v.lost = error;
    }
    renderPrints();
  }
  // Where a print is, and what that asks of somebody.
  function standing(p) {
    const [text, colour, help] = Object.hasOwn(STAGES, p.stage) ? STAGES[p.stage] : [p.stage, 'neutral', ''],
      printer = d.printers && d.printers.find(o => nameOf(o) === nameOf(p));
    return {
      pill: node('span', text, 'pill ' + colour),
      printer: (printer || {}).name || p.printer,
      more:
        p.stage === 'STOPPED'
          ? HOLDS[p.hold] || '没有送到打印机，请重新打印。'
          : p.stage === 'WAITING' && printer && !printer.online
            ? '打印机的电脑没有联机，联机以后会打印。'
            : help,
    };
  }
  // The print of just now is said at the button, where the eyes are.
  function renderMine() {
    const box = $('lp-mine'),
      p = d.mine && (d.prints || []).find(o => o.id === d.mine);
    if (!box) return;
    box.replaceChildren();
    if (!p) return;
    const s = standing(p);
    box.append(node('span', '刚才的 ' + p.copies + ' 张'), s.pill, verbatim(node('span', s.printer)));
    if (s.more) box.append(node('span', s.more, 'help'));
  }
  function renderPrints() {
    const box = $('lp-prints');
    if (!box) return;
    renderMine();
    box.replaceChildren();
    if (d.lost) box.append(node('p', '打印结果没有读到：' + said(d.lost), 'report-wrong'));
    if (!d.prints) {
      if (!d.lost) box.append(node('p', '正在读取…', 'help'));
      return;
    }
    if (!d.prints.length) return box.append(node('p', '这个标签还没有打印过。', 'help'));
    const all = node('ul', undefined, 'dataset-versions');
    for (const p of d.prints) {
      const line = node('li'),
        s = standing(p),
        what = known.get(p.id),
        facts = node('span', undefined, 'lp-facts');
      line.dataset.print = p.id;
      facts.append(node('span', when(p.at)), node('span', p.copies + ' 张'), verbatim(node('span', s.printer)));
      if (what) facts.append(verbatim(node('b', what)));
      line.append(s.pill, facts);
      if (s.more) line.append(node('span', s.more, 'help'));
      all.append(line);
    }
    box.append(all);
  }

  // ---- the view ---------------------------------------------------------------------------------------------------------------------------
  function render() {
    const t = d.template,
      form = node('form', undefined, 'lp-form'),
      picture = node('div'),
      panel = node('article', undefined, 'panel lp-panel'),
      result = node('article', undefined, 'panel'),
      head = node('div', undefined, 'panel-heading'),
      title = node('div'),
      body = node('div', undefined, 'label-body'),
      note = node('p', '', 'help'),
      go = button('打印', print, 'btn primary lp-go', 'print', 'lp-go'),
      mine = node('div', undefined, 'lp-facts'),
      choice = node('div'),
      speaks = node('div');
    form.addEventListener('submit', event => event.preventDefault());
    form.noValidate = true;
    if (d.trial) form.append(node('p', '这个版本还没有发布。这里先试打一张，看看印在纸上的样子。', 'report-silent'));
    d.fields.forEach((f, i) => form.append(valueBox(f, i)));
    if (!d.fields.length) form.append(node('p', '这个标签没有要填的值，每次打印的内容都一样。', 'help'));
    choice.id = 'lp-printers';
    speaks.id = 'lp-language-box';
    form.append(choice);
    if (!d.trial) {
      const copies = node('input');
      copies.type = 'number';
      copies.min = 1;
      copies.max = MAX_COPIES;
      copies.step = 1;
      copies.value = d.copies;
      copies.addEventListener('input', () => {
        d.copies = Number(copies.value);
        changed();
      });
      copies.addEventListener('focus', () => copies.select());
      copies.addEventListener('keydown', event => {
        if (event.key !== 'Enter') return;
        event.preventDefault();
        go.focus();
      });
      const box = field('lp-copies', '张数', copies);
      box.classList.add('lp-copies');
      form.append(box);
    }
    note.id = 'lp-note';
    note.setAttribute('role', 'status');
    mine.id = 'lp-mine';
    mine.setAttribute('role', 'status');
    form.append(speaks, go, note, mine);
    picture.id = 'lp-picture';
    panel.append(form, picture);
    title.append(node('h2', '最近的打印'), node('p', '大家打印这个标签的结果，最新的在前。'));
    head.append(
      title,
      button('刷新', () => prints(), 'btn small ghost', 'refresh', 'lp-prints-again')
    );
    const results = node('div');
    results.id = 'lp-prints';
    body.append(results);
    result.append(head, body);
    root.replaceChildren(
      button('全部标签', leave, 'btn small ghost', 'left', 'label-back'),
      heading(
        t.name || '没有名称的标签',
        '打印版本 ' + d.version + ' · ' + t.width + ' × ' + t.height + ' 毫米',
        true,
        button(
          '查看设计',
          () => {
            const v = d;
            close();
            ports.look(v.id, v.version);
          },
          'btn',
          'page',
          'lp-look'
        )
      ),
      panel,
      result
    );
    renderPrinters();
    renderPicture();
    renderGo();
    renderPrints();
  }
  function close() {
    d = null;
    list++;
    clearTimeout(polling);
    clearTimeout(drawing);
  }
  function leave() {
    close();
    ports.left();
  }

  return {
    active: () => !!d,
    // from: {id, version, template, trial}. trial: the version was not published yet, and its designer tries it on paper with the samples.
    open(from) {
      close();
      const fields = from.template.fields;
      d = {
        ...from,
        fields,
        values: new Map(fields.map(f => [f.name, (from.trial && f.sample) || ''])),
        ...{printers: null, printer: '', language: '', copies: 1, key: '', asked: null},
      };
      render();
      if (fields.length) focus('lp-value-' + fields[0].name);
      else root.querySelector('h1').focus({preventScroll: true});
      printers();
      prints().then(() => {
        if (d && d.prints && d.prints.some(p => MOVING.includes(p.stage))) poll(1500);
      });
    },
    // The page is looked at again.
    again() {
      prints();
    },
    clear() {
      close();
      known.clear();
      last = null;
    },
  };
};
