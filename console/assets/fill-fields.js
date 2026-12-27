'use strict';
// The fields of a template that people fill in, in the document studio (ADR 0041): the list in the place of a dataset's columns, and the dialog
// in which one is described. What a field may be is said by fill-model.js, and what a change does to the page by documents.js (`fields`); this
// file only asks. A field has no number here: its name is what people see, on this page and where the document is filled in.
//
// Ports (studio.js): host (the studio's page); node, icon (its builders); fields (documents.js's functions); open(onOpen), close() of the dialog
// this file adds; insert(id, row) puts a field on the page; drag(element, drop) makes one that can be dragged there.
window.createReportingFillFields = function (ports) {
  const {host, node, icon, fields} = ports,
    model = window.reportingFillModel;
  const $ = id => document.getElementById(id);
  // What somebody chooses from: the types, and the number that is worked out from two others.
  const KINDS = {
    text: '文字',
    integer: '整数',
    decimal: '小数、金额',
    date: '日期',
    choice: '从选项里选一个',
    product: '自动计算（两个数字相乘）',
  };
  const kindOf = f => (f.product ? 'product' : f.type);
  let f = null, // the field that is being described
    fresh = false;

  // ---- the dialog ---------------------------------------------------------------------------------------------------------------------------
  const button = (text, cls, fn) => {
    const b = node('button', text, cls);
    b.type = 'button';
    b.addEventListener('click', fn);
    return b;
  };
  const labelled = (id, text, control, help) => {
    const box = node('div', undefined, 'field-full'),
      l = node('label', text);
    control.id = id;
    l.htmlFor = id;
    box.append(l, control);
    if (help) {
      const p = node('p', help, 'tiny muted');
      p.id = id + '-help';
      control.setAttribute('aria-describedby', p.id);
      box.append(p);
    }
    return box;
  };
  const input = (type, more) => Object.assign(node('input'), {type, autocomplete: 'off'}, more);
  const check = (id, text, help) => {
    const l = node('label', undefined, 'ff-check'),
      i = input('checkbox', {id}),
      words = node('span', text);
    if (help) words.append(node('small', help));
    l.append(i, words);
    return l;
  };
  const options = (select, pairs, value) => {
    select.replaceChildren(
      ...pairs.map(([v, t]) => {
        const o = node('option', t);
        o.value = v;
        return o;
      })
    );
    select.value = value;
  };
  const overlay = node('div', undefined, 'overlay');
  overlay.id = 'st-d-field';
  overlay.setAttribute('data-dialog', 'field');
  const dialog = node('div', undefined, 'dialog medium');
  dialog.setAttribute('role', 'dialog');
  dialog.setAttribute('aria-modal', 'true');
  dialog.setAttribute('aria-labelledby', 'st-d-field-title');
  const head = node('div', undefined, 'dialog-head'),
    title = node('div', undefined, 'head-title'),
    mark = node('span', undefined, 'head-icon'),
    words = node('div'),
    h = node('h2', '添加字段');
  h.id = 'st-d-field-title';
  mark.append(icon('field'));
  words.append(h, node('p', '填写的人看到的就是这里的名称'));
  title.append(mark, words);
  const shut = node('button', undefined, 'quiet');
  shut.type = 'button';
  shut.setAttribute('data-act', 'close');
  shut.setAttribute('aria-label', '关闭对话框');
  shut.append(icon('close'));
  head.append(title, shut);
  const body = node('form', undefined, 'dialog-body ff-form');
  body.noValidate = true;
  const scopes = node('fieldset', undefined, 'ff-scope');
  scopes.append(node('legend', '在哪里填'));
  for (const [v, t] of Object.entries(model.SCOPES)) {
    const l = node('label', undefined, 'ff-check');
    l.append(input('radio', {name: 'ff-scope', value: v, id: 'ff-scope-' + v}), node('span', t));
    scopes.append(l);
  }
  const wrong = node('p', '', 'ff-wrong');
  wrong.id = 'ff-wrong';
  wrong.setAttribute('role', 'alert');
  const pair = node('div', undefined, 'ff-pair');
  pair.append(labelled('ff-of-0', '第一个数字', node('select')), labelled('ff-of-1', '乘以', node('select')));
  body.append(
    labelled(
      'ff-label',
      '名称 *',
      input('text', {maxLength: model.LIMITS.label, placeholder: '例如：客户、品名、数量'})
    ),
    scopes,
    labelled('ff-kind', '填什么', node('select')),
    labelled('ff-options', '可以选的内容，每行一个 *', Object.assign(node('textarea'), {rows: 4})),
    pair,
    labelled(
      'ff-scale',
      '小数位数',
      input('number', {min: '0', max: String(model.LIMITS.scale), step: '1'}),
      '金额一般是 2 位；算出来的数按这个位数四舍五入。'
    ),
    check('ff-multiline', '可以写多行'),
    labelled(
      'ff-max',
      '最多多少个字',
      input('number', {min: '1', step: '1'}),
      '不填就按一行 256 个字、多行 1000 个字。'
    ),
    check('ff-required', '必填', '没有填的时候，不能生成 PDF'),
    check('ff-sum', '在明细下面合计', '打开后，可以在“插入”里把合计放到版面上'),
    labelled('ff-sample', '示例内容', input('text'), '只在设计和预览时显示，不会带到填写页。'),
    check('ff-place', '同时放到版面上'),
    wrong
  );
  const foot = node('div', undefined, 'dialog-footer'),
    drop = button('删除字段', 'btn danger', remove),
    save = button('确定', 'btn primary', submit),
    cancel = node('button', '取消', 'btn');
  drop.id = 'ff-drop';
  save.id = 'ff-save';
  cancel.type = 'button';
  cancel.setAttribute('data-act', 'close');
  foot.append(drop, node('span', undefined, 'footer-note'), cancel, save);
  dialog.append(head, body, foot);
  overlay.append(dialog);
  host.append(overlay);

  const box = id => $(id).closest('.field-full,.ff-check');
  // The settings a kind of field has; the others are not shown.
  function shape() {
    const kind = $('ff-kind').value,
      row = $('ff-scope-row').checked;
    const show = (id, on) => {
      box(id).hidden = !on;
    };
    show('ff-options', kind === 'choice');
    pair.hidden = kind !== 'product';
    show('ff-scale', kind === 'decimal' || kind === 'product');
    show('ff-multiline', kind === 'text');
    show('ff-max', kind === 'text');
    show('ff-required', kind !== 'product');
    show('ff-sum', row && ['integer', 'decimal', 'product'].includes(kind));
    show('ff-sample', kind !== 'product');
    show('ff-place', fresh);
    if (kind === 'product') {
      const of = fields
          .list()
          .filter(o => model.number(o) && !o.product && o.id !== f.id && (row || o.scope === 'document')),
        pairs = of.map(o => [o.id, o.label]);
      for (const [n, id] of ['ff-of-0', 'ff-of-1'].entries()) {
        const now = $(id).value || (f.product ? f.product[n] : '');
        options($(id), pairs, pairs.some(p => p[0] === now) ? now : pairs[n] ? pairs[n][0] : '');
      }
    }
  }
  function show(field, scope) {
    fresh = !field;
    f = field || {label: '', type: 'text', scope, required: false};
    h.textContent = fresh ? '添加字段' : '修改字段';
    $('ff-label').value = f.label;
    $('ff-scope-' + f.scope).checked = true;
    options($('ff-kind'), Object.entries(KINDS), kindOf(f));
    $('ff-options').value = (f.options || []).join('\n');
    for (const id of ['ff-of-0', 'ff-of-1']) $(id).replaceChildren();
    $('ff-scale').value = String(f.scale === undefined && fresh ? 2 : f.scale || 0);
    $('ff-multiline').checked = !!f.multiline;
    $('ff-max').value = f.max_length ? String(f.max_length) : '';
    $('ff-required').checked = !!f.required;
    $('ff-sum').checked = !!f.sum;
    $('ff-sample').value = f.sample || '';
    $('ff-place').checked = true;
    wrong.textContent = '';
    drop.hidden = fresh;
    shape();
    ports.open(() => $('ff-label').focus());
  }
  // The field as it is described now: only the settings its kind has.
  function read() {
    const kind = $('ff-kind').value,
      whole = id => ($(id).value.trim() === '' ? 0 : Number($(id).value)),
      row = $('ff-scope-row').checked;
    const out = {
      ...(fresh ? {} : {id: f.id}),
      label: $('ff-label').value.trim(),
      type: kind === 'product' ? 'decimal' : kind,
      scope: row ? 'row' : 'document',
    };
    if (kind !== 'product') out.required = $('ff-required').checked;
    if (kind === 'text') {
      out.multiline = $('ff-multiline').checked;
      out.max_length = whole('ff-max');
    }
    if (kind === 'decimal' || kind === 'product') out.scale = whole('ff-scale');
    if (kind === 'choice')
      out.options = $('ff-options')
        .value.split('\n')
        .map(v => v.trim())
        .filter(Boolean);
    if (kind === 'product') out.product = [$('ff-of-0').value, $('ff-of-1').value];
    if (row && ['integer', 'decimal', 'product'].includes(kind)) out.sum = $('ff-sum').checked;
    if (kind !== 'product') out.sample = model.tidy(out, $('ff-sample').value);
    return out;
  }
  function submit() {
    const got = read(),
      all = fields.list().filter(o => o.id !== got.id);
    // Told by its box where it can be; the rest is one line above the buttons.
    wrong.textContent =
      model.wrongField({...got, id: got.id || 'f0'}, [...all, {...got, id: got.id || 'f0'}]) ||
      fields.put(got, fresh && $('ff-place').checked);
    if (!wrong.textContent) ports.close();
    else if (!got.label) $('ff-label').focus();
  }
  function remove() {
    const uses = fields.uses(f.id),
      n = uses.texts + uses.columns;
    // Said once, where the button is; the second click does it, and it can be undone.
    if (n && drop.dataset.sure !== f.id) {
      drop.dataset.sure = f.id;
      wrong.textContent = '版面上有 ' + n + ' 处用到它，会一起去掉。再按一次“删除字段”确认；之后可以撤销。';
      return;
    }
    delete drop.dataset.sure;
    wrong.textContent = fields.drop(f.id);
    if (!wrong.textContent) ports.close();
  }
  body.addEventListener('submit', event => {
    event.preventDefault();
    submit();
  });
  body.addEventListener('keydown', event => {
    if (event.key !== 'Enter' || event.isComposing || event.target.tagName !== 'INPUT') return;
    event.preventDefault();
    submit();
  });
  $('ff-kind').addEventListener('change', shape);
  for (const v of Object.keys(model.SCOPES)) $('ff-scope-' + v).addEventListener('change', shape);

  // ---- the list -------------------------------------------------------------------------------------------------------------------------------
  const typeMark = field =>
    model.number(field) ? '123' : field.type === 'date' ? '日' : field.type === 'choice' ? '≡' : 'T';
  function row(field, first, last) {
    const line = node('div', undefined, 'ff-row'),
      name = node('button', undefined, 'data-field'),
      text = node('span'),
      called = node('span', field.label),
      uses = fields.uses(field.id),
      on = uses.texts + uses.columns > 0,
      place = node('button', undefined, 'quiet');
    name.type = place.type = 'button';
    name.setAttribute('data-k', 'field:' + field.id);
    const about = [
      field.product ? '自动计算' : model.TYPES[field.type],
      ...(field.required ? ['必填'] : []),
      ...(field.sum ? ['合计'] : []),
    ];
    called.setAttribute('translate', 'no');
    text.append(called, node('small', about.join(' · '), 'field-code'));
    name.append(node('span', typeMark(field), 'field-type'), text);
    if (!on) name.append(node('span', '不在版面上', 'pill amber'));
    name.setAttribute('aria-label', '修改字段“' + field.label + '”');
    name.title = '点击修改；可拖到页面上';
    name.addEventListener('click', () => show(field));
    ports.drag(name, at => ports.insert(field.id, field.scope === 'row', at));
    place.append(icon('plus'));
    place.setAttribute('aria-label', '把“' + field.label + '”放到版面上');
    place.title = field.scope === 'row' ? '添加为明细表的一列' : '放到当前区段';
    place.setAttribute('data-k', 'place:' + field.id);
    place.addEventListener('click', () => ports.insert(field.id, field.scope === 'row'));
    const move = (by, words, sign, off) => {
      const b = button(sign, 'quiet', () => fields.move(field.id, by));
      b.setAttribute('aria-label', words + '“' + field.label + '”');
      b.title = words + '：填写页按这个顺序排';
      b.setAttribute('data-k', 'move:' + by + ':' + field.id);
      b.disabled = off;
      return b;
    };
    line.append(name, move(-1, '上移', '↑', first), move(1, '下移', '↓', last), place);
    return line;
  }
  function list(term) {
    const out = [],
      all = fields.list();
    for (const [scope, words] of Object.entries(model.SCOPES)) {
      const mine = all.filter(o => o.scope === scope),
        shown = mine.filter(o => o.label.toLowerCase().includes(term)),
        top = node('div', undefined, 'field-group-label ff-group'),
        add = button('添加', 'btn small ghost', () => show(null, scope));
      add.id = 'ff-add-' + scope;
      add.setAttribute('data-k', 'add:' + scope);
      add.setAttribute('aria-label', '添加字段：' + words);
      top.append(node('span', words), add);
      out.push(top);
      for (const o of shown) out.push(row(o, o === mine[0], o === mine.at(-1)));
      if (!shown.length)
        out.push(
          node(
            'p',
            mine.length
              ? '没有匹配的字段。'
              : scope === 'row'
                ? '还没有明细字段。品名、数量、单价这样每行都不同的内容加在这里。'
                : '还没有字段。客户、日期这样整张单据只有一个的内容加在这里。',
            'resource-status'
          )
        );
    }
    return out;
  }
  return {list, show};
};
