import { el, fmtCount, fmtK, isComposingEnter, sectionChanged, setText, syncSelectOptions } from './ui-primitives.js';

/* 共享模型列表过滤、服务商行内勾选器（conn-picker）与三步向导模型列表渲染。
   核心不变量：勾选、筛选、添加自定义模型采用 keyed 局部更新，绝不销毁父容器或冲掉焦点与滚动位。 */

const STANDARD_ONBOARD_EFFORTS = ['low', 'medium', 'high', 'xhigh', 'max'];

function filterCatalogRows(rows, query) {
  const list = Array.isArray(rows) ? rows : [];
  const q = String(query || '').trim().toLowerCase();
  if (!q) return list;
  return list.filter((row) => row && [row.upstreamModelId, row.id, row.name, row.description]
    .some((value) => String(value || '').toLowerCase().includes(q)));
}

function formatCatalogRowMeta(row, { includeName = true } = {}) {
  if (!row) return '';
  const parts = [];
  const uid = row.upstreamModelId || row.id || '';
  if (includeName && row.name && row.name !== uid) parts.push(row.name);
  if (Number(row.contextWindow) > 0) parts.push((includeName ? '' : '上下文 ') + fmtK(row.contextWindow));
  if (!includeName && Number(row.maxOutputTokens) > 0) parts.push('输出 ' + fmtK(row.maxOutputTokens));
  const caps = [];
  if (row.tools === true) caps.push('工具');
  if (row.reasoning === true) caps.push('思考');
  if (row.vision === true) caps.push(includeName ? '视觉' : '图片');
  if (caps.length) parts.push(caps.join(includeName ? ' / ' : ' · '));
  return parts.join(' · ');
}

function appendModelBadges(head, row, saved) {
  if (row.featured === true) head.append(el('span', 'tag tag--featured', '推荐'));
  if (row.manualAdded === true) head.append(el('span', 'tag tag--manual', '手动添加'));
  if (saved) head.append(el('span', 'tag tag--saved', '已启用'));
}

/* ---------- 服务商行内勾选器（conn-picker） ---------- */

function createPickerItemNode(row, { selected, saved, saving }) {
  const uid = row.upstreamModelId || row.id;
  const li = el('li', 'conn-picker__item');
  li.dataset.connPickerRow = uid;

  const label = el('label', 'check conn-picker__check');
  const checkbox = document.createElement('input');
  checkbox.type = 'checkbox';
  checkbox.checked = selected;
  checkbox.disabled = saving;
  checkbox.dataset.connPickerItem = uid;

  const body = el('span', 'conn-picker__item-body');
  const head = el('span', 'conn-picker__item-head');
  head.append(el('span', 'mono conn-picker__item-id', uid));
  appendModelBadges(head, row, saved);
  body.append(head);

  const metaText = formatCatalogRowMeta(row);
  if (metaText) body.append(el('span', 'conn-picker__item-meta', metaText));
  label.append(checkbox, body);
  li.append(label);
  li.dataset.rowMetaSig = `${saved ? 1 : 0}|${row.featured ? 1 : 0}|${row.manualAdded ? 1 : 0}|${metaText}`;
  return li;
}

function reconcileKeyedChildren(container, desiredNodes) {
  if (!container) return;
  const current = Array.from(container.children || []);
  if (current.length === desiredNodes.length && current.every((n, i) => n === desiredNodes[i])) return;
  const desiredSet = new Set(desiredNodes);
  for (const node of current) if (!desiredSet.has(node)) node.remove();
  for (let i = 0; i < desiredNodes.length; i++) {
    if (container.children[i] !== desiredNodes[i]) container.insertBefore(desiredNodes[i], container.children[i] || null);
  }
}

function reconcilePickerList(listEl, visible, { selectedSet, savedSet, saving }) {
  if (!listEl) return;
  const scrollTop = typeof listEl.scrollTop === 'number' ? listEl.scrollTop : 0;
  const existingMap = new Map();
  for (const child of Array.from(listEl.children || [])) {
    if (child?.dataset?.connPickerRow) existingMap.set(child.dataset.connPickerRow, child);
  }
  const desired = visible.map((row) => {
    const uid = row.upstreamModelId || row.id;
    const saved = savedSet.has(uid);
    const metaText = formatCatalogRowMeta(row);
    const metaSig = `${saved ? 1 : 0}|${row.featured ? 1 : 0}|${row.manualAdded ? 1 : 0}|${metaText}`;
    const existing = existingMap.get(uid);
    if (existing && existing.dataset.rowMetaSig === metaSig) {
      const box = existing.querySelector('[data-conn-picker-item]');
      if (box) {
        const nextChecked = selectedSet.has(uid);
        if (box.checked !== nextChecked) box.checked = nextChecked;
        if (box.disabled !== saving) box.disabled = saving;
      }
      return existing;
    }
    return createPickerItemNode(row, { selected: selectedSet.has(uid), saved, saving });
  });
  reconcileKeyedChildren(listEl, desired);
  if (typeof listEl.scrollTop === 'number') listEl.scrollTop = scrollTop;
}

function buildConnectionPickerPanel(row, cp, savedSet, { modal = false } = {}) {
  const panel = el('div', modal ? 'conn-picker conn-picker--modal' : 'conn-picker');
  panel.dataset.connPicker = row.id;
  panel.setAttribute('role', 'region');
  panel.setAttribute('aria-label', '管理 ' + (row.name || row.id) + ' 的模型');

  const head = el('div', 'conn-picker__head');
  const titleWrap = document.createElement('div');
  const count = el('span', 'mono conn-picker__count');
  count.dataset.connPickerCount = row.id;
  titleWrap.append(el('strong', '', '选择要启用的模型'), count);

  const headActions = el('div', 'conn-picker__head-actions');
  const reloadBtn = el('button', 'btn btn--outline btn--sm', cp.loading ? '正在刷新…' : '刷新列表');
  reloadBtn.type = 'button';
  reloadBtn.dataset.connPickerReload = row.id;
  headActions.append(reloadBtn);
  if (!modal) {
    const closeBtn = el('button', 'btn btn--quiet btn--sm', '收起');
    closeBtn.type = 'button';
    closeBtn.dataset.connPickerClose = row.id;
    headActions.append(closeBtn);
  }
  head.append(titleWrap, headActions);
  panel.append(head);

  const note = el('p', 'hint conn-picker__note', cp.sourceNote || '');
  note.dataset.connPickerNote = row.id;
  const err = el('p', 'errors conn-picker__error', cp.error || '');
  err.dataset.connPickerError = row.id;
  panel.append(note, err);

  const customBar = el('div', 'conn-picker__custom');
  const customInput = document.createElement('input');
  customInput.type = 'text';
  customInput.className = 'mono conn-picker__custom-input';
  customInput.placeholder = '输入任意模型 ID（如 MiniMax-M3.1-Flash 或自定义名称），回车添加';
  customInput.autocomplete = 'off';
  customInput.spellcheck = false;
  customInput.dataset.connPickerCustomInput = row.id;
  customInput.setAttribute('aria-label', '手动添加自定义模型');
  customInput.addEventListener('keydown', (event) => {
    if (event.key === 'Enter' && isComposingEnter(event)) {
      event.stopImmediatePropagation();
      event.stopPropagation();
    }
  });
  const customAdd = el('button', 'btn btn--outline btn--sm', '添加');
  customAdd.type = 'button';
  customAdd.dataset.connPickerCustomAdd = row.id;
  customBar.append(customInput, customAdd);
  panel.append(customBar);

  const tools = el('div', 'conn-picker__tools');
  const search = document.createElement('input');
  search.type = 'search';
  search.className = 'conn-picker__search';
  search.placeholder = '按关键词筛选模型名称或 ID';
  search.value = cp.query || '';
  search.dataset.connPickerQuery = row.id;
  search.setAttribute('aria-label', '筛选模型列表');
  const featuredBtn = el('button', 'btn btn--outline btn--sm', '仅选推荐');
  featuredBtn.type = 'button';
  featuredBtn.dataset.connPickerFeatured = row.id;
  featuredBtn.hidden = true;
  const selectAll = el('button', 'btn btn--outline btn--sm');
  selectAll.type = 'button';
  selectAll.dataset.connPickerSelectAll = row.id;
  tools.append(search, featuredBtn, selectAll);
  panel.append(tools);

  const list = el('ul', 'conn-picker__list');
  list.dataset.connPickerList = row.id;
  const empty = el('p', 'empty conn-picker__empty', '没有匹配的模型，换一个关键词或直接在上方输入模型名称添加。');
  empty.dataset.connPickerEmpty = row.id;
  panel.append(list, empty);

  const foot = el('div', 'action-line conn-picker__foot');
  const manualBtn = el('button', 'btn btn--quiet btn--sm conn-picker__manual-btn', '手动填写完整参数');
  manualBtn.type = 'button';
  manualBtn.dataset.connPickerManual = row.id;
  const cancelBtn = el('button', 'btn btn--quiet btn--sm', '取消');
  cancelBtn.type = 'button';
  cancelBtn.dataset.connPickerClose = row.id;
  const saveBtn = el('button', 'btn btn--primary btn--sm');
  saveBtn.type = 'button';
  saveBtn.dataset.connPickerSave = row.id;
  foot.append(manualBtn, cancelBtn, saveBtn);
  panel.append(foot);

  syncConnectionPickerPanel(panel, cp, savedSet);
  return panel;
}

function syncConnectionPickerPanel(host, cp, savedSet, { selectionOnly = false } = {}) {
  if (!host || !cp) return;
  const q = (sel) => host.querySelector(sel);
  const listEl = q('[data-conn-picker-list]');
  const selectedSet = new Set(cp.selectedIds || []);
  const saving = cp.saving === true;
  const visible = filterCatalogRows(cp.models, cp.query);

  if (selectionOnly && listEl?.querySelectorAll) {
    for (const box of listEl.querySelectorAll('[data-conn-picker-item]')) {
      const uid = box?.dataset?.connPickerItem;
      if (!uid) continue;
      const checked = selectedSet.has(uid);
      if (box.checked !== checked) box.checked = checked;
      if (box.disabled !== saving) box.disabled = saving;
    }
  } else {
    reconcilePickerList(listEl, visible, { selectedSet, savedSet, saving });
  }

  const noteEl = q('[data-conn-picker-note]');
  if (noteEl) { setText(noteEl, cp.sourceNote || ''); noteEl.hidden = !cp.sourceNote; }
  const errEl = q('[data-conn-picker-error]');
  if (errEl) { setText(errEl, cp.error || ''); errEl.hidden = !cp.error; }
  const reloadBtn = q('[data-conn-picker-reload]');
  if (reloadBtn) { reloadBtn.disabled = cp.loading || saving; setText(reloadBtn, cp.loading ? '正在刷新…' : '刷新列表'); }
  for (const btn of (host.querySelectorAll ? host.querySelectorAll('[data-conn-picker-close]') : [])) btn.disabled = saving;
  const customInput = q('[data-conn-picker-custom-input]');
  if (customInput) customInput.disabled = saving;
  const customAdd = q('[data-conn-picker-custom-add]');
  if (customAdd) customAdd.disabled = saving;
  const searchEl = q('[data-conn-picker-query]');
  if (searchEl) searchEl.disabled = cp.loading || saving;
  const emptyEl = q('[data-conn-picker-empty]');
  if (emptyEl) emptyEl.hidden = cp.loading || !cp.models.length || visible.length > 0;
  const countEl = q('[data-conn-picker-count]');
  if (countEl) {
    setText(countEl, cp.loading ? '正在获取…'
      : '已选 ' + fmtCount(selectedSet.size) + ' / 共 ' + fmtCount((cp.models || []).length)
        + (cp.query ? '（匹配 ' + fmtCount(visible.length) + '）' : ''));
  }
  const featuredBtn = q('[data-conn-picker-featured]');
  if (featuredBtn) {
    const hasFeatured = (cp.models || []).some((r) => r?.featured === true);
    featuredBtn.hidden = !hasFeatured;
    featuredBtn.disabled = cp.loading || saving || !hasFeatured;
  }
  const selectAllBtn = q('[data-conn-picker-select-all]');
  if (selectAllBtn) {
    const allVisible = visible.length > 0 && visible.every((r) => selectedSet.has(r.upstreamModelId || r.id));
    selectAllBtn.disabled = cp.loading || saving || visible.length === 0;
    selectAllBtn.setAttribute('aria-pressed', String(allVisible));
    setText(selectAllBtn, allVisible ? '取消全选当前结果' : '全选当前结果');
  }
  const manualBtn = q('[data-conn-picker-manual]');
  if (manualBtn) manualBtn.disabled = saving;
  const saveBtn = q('[data-conn-picker-save]');
  if (saveBtn) { saveBtn.disabled = cp.loading || saving; setText(saveBtn, saving ? '正在保存…' : '保存所选模型'); }
}

/* ---------- 三步接入向导模型列表渲染 ---------- */

function renderOnboardModelsList(container, rows, { connectionId, attachedIds, rowKeyFn, findRowFn, onMutate, onSaveStateChange }) {
  if (!container) return;
  const signature = JSON.stringify([rows, connectionId, [...attachedIds]]);
  if (!sectionChanged('onboard-models', signature) && container.dataset?.signature === signature) return;

  const active = typeof document !== 'undefined' ? document.activeElement : null;
  const inside = Boolean(active && container.contains?.(active));
  const focusKey = inside ? (active.dataset?.onboardModel || '') : '';
  const focusControl = inside ? (active.dataset?.onboardFocus || '') : '';
  const scrollTop = typeof container.scrollTop === 'number' ? container.scrollTop : 0;
  if (container.dataset) container.dataset.signature = signature;

  if (!rows.length) { container.replaceChildren(); return; }

  const nodes = rows.map((row) => {
    const key = rowKeyFn(row);
    const li = el('li', 'onboard__model');
    li.dataset.onboardRow = key;

    const label = el('label', 'check check--model');
    const box = document.createElement('input');
    box.type = 'checkbox';
    box.checked = row.selected === true;
    box.dataset.onboardModel = key;
    box.dataset.onboardFocus = 'selected';
    box.addEventListener('change', () => {
      const t = findRowFn(key);
      if (t) t.selected = box.checked === true;
      onMutate();
    });

    const body = el('span', 'onboard__model-body');
    const head = el('span', 'onboard__model-head');
    head.append(el('span', 'mono onboard__model-id', row.id));
    if (row.name && row.name !== row.id) head.append(el('span', 'onboard__model-name', row.name));
    appendModelBadges(head, row, attachedIds.has(row.upstreamModelId || row.id));
    body.append(head);

    const facts = formatCatalogRowMeta(row, { includeName: false });
    if (facts) body.append(el('span', 'onboard__model-facts', facts));
    if (row.description) body.append(el('span', 'onboard__model-facts', row.description));
    label.append(box, body);
    li.append(label);
    if (row.selected !== true) return li;

    const identity = el('label', 'field field--inline');
    const nameInput = document.createElement('input');
    nameInput.type = 'text';
    nameInput.autocomplete = 'off';
    nameInput.spellcheck = false;
    nameInput.value = row.name || '';
    nameInput.placeholder = row.upstreamModelId || row.id;
    nameInput.dataset.onboardName = key;
    nameInput.dataset.onboardModel = key;
    nameInput.dataset.onboardFocus = 'name';
    nameInput.addEventListener('input', () => {
      const t = findRowFn(key);
      if (!t) return;
      const next = typeof nameInput.value === 'string' ? nameInput.value.slice(0, 200) : '';
      if ((t.name || '') !== next) { t.name = next; onSaveStateChange({ touched: true }); }
    });
    identity.append(el('span', 'field__label', '显示名称'), nameInput);
    li.append(identity);

    const budget = el('div', 'onboard__budget');
    const capWord = (v) => (typeof v === 'boolean' ? (v ? '支持' : '不支持') : '待确认');
    const provenance = row.metadataKind === 'manual' ? '手动设置'
      : row.metadataKind === 'preset' ? '官方预设（自动补全模型参数）' : '服务商返回';
    budget.append(document.createTextNode(`参数来源：${provenance}。工具${capWord(row.tools)}，思考${capWord(row.reasoning)}，图片${capWord(row.vision)}，视频${capWord(row.video)}。`));
    for (const [field, labelText] of [['contextWindow', '上下文长度'], ['maxOutputTokens', '最大输出（可选）']]) {
      const wrap = el('label', 'field field--inline');
      const input = document.createElement('input');
      input.type = 'number';
      input.min = '1';
      input.step = '1';
      input.placeholder = '待确认';
      input.value = Number(row[field]) > 0 ? String(row[field]) : '';
      input.dataset.onboardBudget = field;
      input.dataset.onboardModel = key;
      input.dataset.onboardFocus = field;
      input.addEventListener('input', () => {
        const t = findRowFn(key);
        if (!t) return;
        const raw = input.value.trim();
        t[field] = raw === '' ? undefined : Number(raw);
        t.metadataKind = 'manual';
        onSaveStateChange({ touched: true, refreshSave: true });
      });
      wrap.append(el('span', 'field__label', labelText), input);
      budget.append(wrap);
    }
    li.append(budget);

    if (row.reasoning === true) {
      const efforts = el('div', 'field onboard__efforts');
      const choices = el('div', 'chips');
      const selectedEfforts = Array.isArray(row.efforts) ? row.efforts : [];
      const known = STANDARD_ONBOARD_EFFORTS.concat(selectedEfforts).filter((v, i, arr) => arr.indexOf(v) === i);
      for (const value of known) {
        const choice = el('label', 'check');
        const check = document.createElement('input');
        check.type = 'checkbox';
        check.checked = selectedEfforts.includes(value);
        check.dataset.onboardEffort = value;
        check.dataset.onboardModel = key;
        check.dataset.onboardFocus = 'effort:' + value;
        check.addEventListener('change', () => {
          const t = findRowFn(key);
          if (t && t.reasoning === true) {
            const list = Array.isArray(t.efforts) ? t.efforts.slice() : [];
            const idx = list.indexOf(value);
            if (idx >= 0) list.splice(idx, 1); else list.push(value);
            t.efforts = list;
            if (t.defaultEffort && !list.includes(t.defaultEffort)) delete t.defaultEffort;
            t.metadataKind = 'manual';
          }
          onMutate();
        });
        choice.append(check, el('span', '', value));
        choices.append(choice);
      }
      efforts.append(el('span', 'field__label', '思考深度档位'), choices, el('span', 'field__hint', '按服务商实际支持勾选；不确定时可不选。'));
      li.append(efforts);

      const defaultField = el('label', 'field field--inline');
      const select = document.createElement('select');
      select.dataset.onboardDefault = key;
      select.dataset.onboardModel = key;
      select.dataset.onboardFocus = 'default';
      select.disabled = selectedEfforts.length === 0;
      syncSelectOptions(select, [{ value: '', label: '自动' }].concat(selectedEfforts.map((v) => ({ value: v, label: v }))), row.defaultEffort || '');
      select.addEventListener('change', () => {
        const t = findRowFn(key);
        if (t && t.reasoning === true) {
          if (Array.isArray(t.efforts) && t.efforts.includes(select.value)) t.defaultEffort = select.value;
          else delete t.defaultEffort;
        }
        onMutate();
      });
      defaultField.append(el('span', 'field__label', '默认思考深度'), select);
      li.append(defaultField);
    }

    const caps = el('div', 'onboard__caps');
    for (const [cap, text] of [['tools', '工具调用'], ['reasoning', '深度思考'], ['vision', '图片输入'], ['video', '视频输入']]) {
      const capLabel = el('label', 'check');
      const input = document.createElement('input');
      input.type = 'checkbox';
      input.checked = row[cap] === true;
      input.dataset.onboardCap = cap;
      input.dataset.onboardModel = key;
      input.dataset.onboardFocus = cap;
      input.addEventListener('change', () => {
        const t = findRowFn(key);
        if (t) {
          t[cap] = input.checked === true;
          t.metadataKind = 'manual';
          if (cap === 'reasoning' && t[cap] !== true) { t.efforts = []; delete t.defaultEffort; }
        }
        onMutate();
      });
      capLabel.append(input, el('span', '', text));
      caps.append(capLabel);
    }
    li.append(caps);
    return li;
  });

  container.replaceChildren(...nodes);
  if (typeof container.scrollTop === 'number') container.scrollTop = scrollTop;
  if (focusControl) {
    const target = Array.from(container.querySelectorAll('[data-onboard-focus]')).find((n) =>
      n.dataset.onboardModel === focusKey && n.dataset.onboardFocus === focusControl);
    if (target?.focus) {
      target.focus({ preventScroll: true });
      if (typeof target.setSelectionRange === 'function' && active?.selectionStart !== undefined) {
        try { target.setSelectionRange(active.selectionStart, active.selectionEnd); } catch { /* ignore */ }
      }
    }
  }
}

function buildCandidateRow(model, protocolLabelFn = null) {
  const li = el('li', 'candidate');
  const btn = el('button', 'candidate__btn');
  btn.type = 'button';
  btn.dataset.candidateId = model.id;
  const head = el('span', 'candidate__head');
  head.append(el('span', 'candidate__id mono', model.id));
  if (model.name && model.name !== model.id) head.append(el('span', 'candidate__name', model.name));
  if (model.featured === true) head.append(el('span', 'tag tag--featured', '推荐'));
  const protoNote = Array.isArray(model.protocols) && model.protocols.length
    ? '支持 ' + model.protocols.map((p) => (typeof protocolLabelFn === 'function' ? protocolLabelFn(p) : p)).join('/')
    : '';
  const facts = [formatCatalogRowMeta(model), protoNote].filter(Boolean).join(' · ') || '服务商未提供详细参数';
  btn.append(head, el('span', 'candidate__facts', facts));
  li.append(btn);
  return li;
}

function renderModelPickerList(container, candidates, protocolLabelFn = null) {
  if (!container) return;
  const list = Array.isArray(candidates) ? candidates.filter((m) => m && typeof m.id === 'string') : [];
  const sig = JSON.stringify(list.map((m) => m.id));
  if (!sectionChanged('picker-list', sig) && container.dataset?.signature === sig) return;
  if (container.dataset) container.dataset.signature = sig;
  container.replaceChildren(...list.map((m) => buildCandidateRow(m, protocolLabelFn)));
}

export {
  buildCandidateRow,
  buildConnectionPickerPanel,
  filterCatalogRows,
  formatCatalogRowMeta,
  reconcileKeyedChildren,
  renderModelPickerList,
  renderOnboardModelsList,
  syncConnectionPickerPanel,
};
