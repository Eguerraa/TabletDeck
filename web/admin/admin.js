'use strict';
(() => {
  const $ = s => document.querySelector(s);
  const $$ = s => [...document.querySelectorAll(s)];
  const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const when = t => (!t || t.startsWith('0001')) ? '–' : new Date(t).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' });
  const clone = o => JSON.parse(JSON.stringify(o));
  const getPath = (o, p) => p.split('.').reduce((x, k) => (x == null ? x : x[k]), o);
  // setPath creates missing objects/arrays; empty values delete the key so the saved config stays clean.
  function setPath(o, p, v) {
    const ks = p.split('.');
    let x = o;
    for (let i = 0; i < ks.length - 1; i++) {
      if (x[ks[i]] == null) x[ks[i]] = /^\d+$/.test(ks[i + 1]) ? [] : {};
      x = x[ks[i]];
    }
    const last = ks[ks.length - 1];
    const empty = v === undefined || v === '' || (Array.isArray(v) && !v.length);
    if (empty && !Array.isArray(x)) delete x[last]; else x[last] = v;
  }

  async function api(method, path, body) {
    const r = await fetch(`/admin/api/${path}`, {
      method, headers: { 'Content-Type': 'application/json', 'X-TabletDeck': '1' },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
    const data = await r.json().catch(() => ({}));
    if (!r.ok) throw new Error(data.error || r.statusText);
    return data;
  }

  let toastTimer;
  function toast(msg) {
    const t = $('#toast'); t.textContent = msg; t.classList.add('show');
    clearTimeout(toastTimer); toastTimer = setTimeout(() => t.classList.remove('show'), 3500);
  }

  // Two-step confirm inside the page (native confirm() dialogs don't show in every webview).
  function armed(btn, label = 'Click again') {
    if (btn.classList.contains('arming')) return true;
    btn.classList.add('arming'); btn.dataset.label = btn.textContent; btn.textContent = label;
    setTimeout(() => { if (btn.isConnected) { btn.classList.remove('arming'); btn.textContent = btn.dataset.label; } }, 3000);
    return false;
  }

  // ---------- tabs ----------
  function showTab(name) {
    if (!$(`section.tab[data-tab="${name}"]`)) name = 'deck';
    $$('#tabs button').forEach(b => b.classList.toggle('active', b.dataset.tab === name));
    $$('section.tab').forEach(s => { s.hidden = s.dataset.tab !== name; });
    try { localStorage.setItem('td-admin-tab', name); } catch {}
    if (name === 'screens' && cfg) loadScreens();
    if (name === 'integrations') refreshVars();
  }
  $('#tabs').addEventListener('click', e => { const t = e.target.closest('button')?.dataset.tab; if (t) showTab(t); });

  // ---------- config state ----------
  let cfg = null, savedJSON = '', machines = [], catalog = [], intStatus = {}, varList = [];
  const dirty = () => !!cfg && JSON.stringify(cfg) !== savedJSON;
  function changed() {
    $('#savebar').hidden = !dirty();
    $('#savebar').classList.remove('error');
    $('#save-msg').textContent = 'Unsaved changes';
  }
  // normalize fills the fields the server leaves out, so comparisons don't see false changes.
  function normalize(c) {
    c.pages ||= []; c.widgets ||= []; c.extraNetworks ||= []; c.localAgent ||= {}; c.integrations ||= [];
    for (const p of c.pages) p.buttons ||= [];
    for (const i of c.integrations) i.settings ||= {};
    c.alerts ||= {}; c.alerts.rules ||= []; c.alerts.destinations ||= [];
    c.panel ||= {}; c.layouts ||= [];
    return c;
  }
  function adopt(c) { cfg = normalize(c); savedJSON = JSON.stringify(cfg); }
  async function loadConfig() { adopt(await api('GET', 'config')); renderAll(); changed(); }

  $('#save').addEventListener('click', async () => {
    try {
      const r = await api('PUT', 'config', cfg);
      savedJSON = JSON.stringify(cfg); changed();
      toast(r.restartNeeded ? 'Saved. Restart the hub for the new ports.' : 'Saved. Tablets are updated.');
      setTimeout(refreshIntStatus, 800);
    } catch (e) {
      $('#savebar').classList.add('error'); $('#save-msg').textContent = e.message;
    }
  });
  $('#discard').addEventListener('click', () => { cfg = JSON.parse(savedJSON); selId = null; renderAll(); changed(); });
  document.addEventListener('keydown', e => { if ((e.metaKey || e.ctrlKey) && e.key === 's') { e.preventDefault(); if (dirty()) $('#save').click(); } });

  function renderAll() {
    renderDeck(); renderWidgets(); renderNetwork(); renderSecurity(); renderGeneral(); renderIntegrations(); renderAlerts(); renderLayouts();
    if (!$('section.tab[data-tab="screens"]').hidden) loadScreens();
  }

  // ---------- icons and action types ----------
  const ICONS = {
    'vol-up': '<path d="M11 5 6 9H3v6h3l5 4z"/><path d="M15.5 8.5a5 5 0 0 1 0 7M19 5a10 10 0 0 1 0 14"/>',
    'vol-down': '<path d="M11 5 6 9H3v6h3l5 4z"/><path d="M15.5 8.5a5 5 0 0 1 0 7"/>',
    mute: '<path d="M11 5 6 9H3v6h3l5 4z"/><path d="m22 9-6 6M16 9l6 6"/>',
    mic: '<rect x="9" y="3" width="6" height="11" rx="3"/><path d="M5 11a7 7 0 0 0 14 0M12 18v3"/>',
    play: '<path d="M6 4v16l7-8zM15 5v14M19 5v14"/>',
    prev: '<path d="M19 20 9 12l10-8zM5 4v16"/>',
    next: '<path d="m5 4 10 8-10 8zM19 4v16"/>',
    camera: '<path d="M4 8h3l2-3h6l2 3h3v11H4z"/><circle cx="12" cy="13" r="3.5"/>',
    moon: '<path d="M20 14.5A8 8 0 1 1 9.5 4a6.5 6.5 0 0 0 10.5 10.5z"/>',
    grid: '<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/>',
    left: '<path d="M15 18 9 12l6-6"/>',
    right: '<path d="m9 18 6-6-6-6"/>',
    link: '<path d="M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1"/><path d="M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1"/>',
    folder: '<path d="M3 6h6l2 2h10v11H3z"/>',
    terminal: '<path d="m5 8 4 4-4 4M12 17h7"/>',
    lock: '<rect x="5" y="11" width="14" height="10" rx="2"/><path d="M8 11V7a4 4 0 0 1 8 0v4"/>',
    power: '<path d="M12 3v9M6.3 6.3a8 8 0 1 0 11.4 0"/>',
    bolt: '<path d="M13 2 4 14h7l-1 8 9-12h-7z"/>',
  };
  const svg = name => `<svg viewBox="0 0 24 24">${ICONS[name] || ICONS.bolt}</svg>`;
  const iconOptions = sel => Object.keys(ICONS).map(k => `<option${k === sel ? ' selected' : ''}>${k}</option>`).join('');

  const ACTIONS = {
    open_app: 'Open an app', open_url: 'Open a website', open_path: 'Open a file or folder',
    builtin: 'System control', hotkey: 'Keyboard shortcut', integration: 'Integration action', page: 'Go to page',
    layout: 'Window layout', docker: 'Docker container', shortcut: 'Run a Shortcut', snippet: 'Type a snippet', mirror: 'Mirror an app on the tablet', browser: 'Tablet browser page',
    shell: 'Run a command', script: 'Run a script', applescript: 'AppleScript',
  };
  // name: [label, icon, toggle]
  const BUILTINS = {
    volume_up: ['Volume up', 'vol-up'], volume_down: ['Volume down', 'vol-down'],
    mute_toggle: ['Mute', 'mute', 'muted'], mic_toggle: ['Microphone', 'mic', 'micMuted'],
    media_playpause: ['Play/Pause', 'play'], media_next: ['Next', 'next'], media_previous: ['Previous', 'prev'],
    screenshot: ['Screenshot', 'camera'], display_sleep: ['Screen off', 'moon'],
  };
  const BUILTIN_NAMES = { volume_up: 'Volume up', volume_down: 'Volume down', mute_toggle: 'Mute / unmute', mic_toggle: 'Microphone on / off',
    media_playpause: 'Play / pause', media_next: 'Next track', media_previous: 'Previous track', screenshot: 'Screenshot to Desktop', display_sleep: 'Turn screens off' };
  const DEFAULT_ICON = { open_url: 'link', open_path: 'folder', hotkey: 'grid', shell: 'terminal', script: 'terminal', applescript: 'terminal', page: 'right', integration: 'bolt', layout: 'grid', docker: 'power', shortcut: 'bolt', snippet: 'terminal', mirror: 'grid', browser: 'link' };
  // Variable prefix of a machine, as the hub builds it ("local", or the agent name made safe).
  const machineVarKey = m => !m || m === 'local' ? 'local' : m.toLowerCase().replace(/[^a-z0-9_]+/g, '-').replace(/^-|-$/g, '');
  const specOf = type => catalog.find(c => c.type === type);
  const intById = id => cfg.integrations.find(i => i.id === id);

  // ---------- deck editor ----------
  let pageIdx = 0, selId = null, gtab = 'tap';
  const page = () => cfg.pages[pageIdx];
  const findBtn = id => page()?.buttons.find(b => b.id === id);
  // A small mark for the system a computer runs, next to its name.
  const OS_ICON = {
    darwin: '<path d="M16.4 12.7c0-2.3 1.9-3.4 2-3.5-1.1-1.6-2.8-1.8-3.4-1.8-1.4-.1-2.8.9-3.5.9-.7 0-1.8-.8-3-.8-1.5 0-3 .9-3.8 2.3-1.6 2.8-.4 7 1.2 9.3.8 1.1 1.7 2.4 2.9 2.3 1.2 0 1.6-.7 3-.7s1.8.7 3 .7c1.3 0 2.1-1.1 2.8-2.3.9-1.3 1.3-2.6 1.3-2.6s-2.5-1-2.5-3.8zM14.1 5.8c.6-.8 1.1-1.8 1-2.8-.9 0-2 .6-2.6 1.4-.6.7-1.1 1.7-1 2.7 1 .1 2-.5 2.6-1.3z"/>',
    windows: '<path d="M3 5.6 10.4 4.6v7.1H3zM11.4 4.4 21 3v8.7h-9.6zM3 12.7h7.4v7.1L3 18.8zM11.4 12.7H21V21l-9.6-1.4z"/>',
    linux: '<path d="M12 2.5c-2.2 0-3.6 1.8-3.6 4.3 0 1.4-.4 2.3-1.3 3.6-1.2 1.7-2.4 3.9-2.4 6 0 .9.3 1.6.8 2.1-.5.4-1.5.8-1.5 1.6 0 .9 1.4 1 3 1.4 1.1.3 1.8.9 2.6.9.8 0 1.2-.5 2.4-.5s1.6.5 2.4.5c.8 0 1.5-.6 2.6-.9 1.6-.4 3-.5 3-1.4 0-.8-1-1.2-1.5-1.6.5-.5.8-1.2.8-2.1 0-2.1-1.2-4.3-2.4-6-.9-1.3-1.3-2.2-1.3-3.6 0-2.5-1.4-4.3-3.6-4.3z"/><ellipse cx="12" cy="15" rx="3.1" ry="4.3" fill="var(--bg, #000)" opacity=".55"/><circle cx="10.6" cy="6.6" r=".9" fill="var(--bg, #000)"/><circle cx="13.4" cy="6.6" r=".9" fill="var(--bg, #000)"/>',
  };
  const osIcon = os => OS_ICON[os] ? `<svg class="os" viewBox="0 0 24 24" fill="currentColor" aria-label="${({ darwin: 'macOS', windows: 'Windows', linux: 'Linux' })[os]}" role="img">${OS_ICON[os]}</svg>` : '';
  // The hub's own machine, named after its system: "This Mac", "This PC" or "This computer".
  const hereName = () => ({ darwin: 'Mac', windows: 'PC' })[machines.find(m => m.local)?.os] || 'computer';
  const machineName = ref => !ref || ref === 'local' ? 'This ' + hereName() : ref;
  const btnMachine = b => b.machine || page().machine || 'local';
  const iconURL = (m, app) => `/admin/api/appicon?machine=${encodeURIComponent(m)}&app=${encodeURIComponent(app)}`;
  const isLive = b => /\{[\w.-]+\}/.test(b.label || '') || (b.states || []).length > 0 || !!b.toggle;

  function slug(label) {
    const base = (label || 'button').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-|-$/g, '').slice(0, 40) || 'button';
    const all = new Set(cfg.pages.flatMap(p => p.buttons.map(b => b.id)));
    let id = base, n = 2;
    while (all.has(id)) id = `${base}-${n++}`;
    return id;
  }

  function machineOptions(selected, withDefault, defaultLabel = 'Same as page') {
    const opts = [];
    if (withDefault) opts.push(['', defaultLabel]);
    opts.push(['local', 'This ' + hereName()]);
    for (const m of machines) if (!m.local) opts.push([m.name, m.name + (m.online ? '' : ' (offline)')]);
    return opts.map(([v, l]) => `<option value="${esc(v)}"${v === (selected ?? '') ? ' selected' : ''}>${esc(l)}</option>`).join('');
  }

  function renderDeck() {
    if (!cfg) return;
    if (pageIdx >= cfg.pages.length) pageIdx = Math.max(0, cfg.pages.length - 1);
    $('#page-tabs').innerHTML = cfg.pages.map((p, i) =>
      `<button data-i="${i}" class="${i === pageIdx ? 'active' : ''}">${esc(p.name)}</button>`).join('');
    const p = page();
    if (!p) {
      $('#page-settings').innerHTML = '<p class="muted">No pages yet. Add one to start.</p>';
      $('#grid-preview').innerHTML = ''; $('#grid-preview').hidden = true; $('#inspector').innerHTML = '';
      return;
    }
    $('#grid-preview').hidden = false;
    $('#page-settings').innerHTML = `
      <label>Page name <input data-p="name" value="${esc(p.name)}" maxlength="30"></label>
      <label>Columns <select data-p="columns">${[2, 3, 4, 5, 6].map(n => `<option${n === p.columns ? ' selected' : ''}>${n}</option>`).join('')}</select></label>
      <label>Buttons control <select data-p="machine">${machineOptions(p.machine || 'local', false)}</select></label>
      <label class="check" style="flex-direction:row;align-items:center;gap:6px;color:var(--text)"><input type="checkbox" data-p="hidden"${p.hidden ? ' checked' : ''}> Folder (hidden from the page bar)</label>
      <label>Show automatically for apps <input data-p="apps" value="${esc((p.apps || []).join(', '))}" placeholder="e.g. Visual Studio Code, Xcode" list="apps-list-page" spellcheck="false"></label>
      <datalist id="apps-list-page"></datalist>
      <button data-pa="left" ${pageIdx === 0 ? 'disabled' : ''}>Move left</button>
      <button data-pa="right" ${pageIdx === cfg.pages.length - 1 ? 'disabled' : ''}>Move right</button>
      <button data-pa="delete" class="danger">Delete page</button>`;
    appsFor(p.machine || 'local').then(list => { const dl = $('#apps-list-page'); if (dl) dl.innerHTML = (list || []).map(n => `<option value="${esc(n)}">`).join(''); });
    renderGrid(); renderInspector();
  }

  function tileHTML(b) {
    const a = b.action || {};
    const m = btnMachine(b);
    const ic = a.type === 'open_app' && a.app
      ? `<span class="ic img"><img alt="" src="${iconURL(m, a.app)}"></span>`
      : `<span class="ic">${svg(b.icon)}</span>`;
    const where = m !== (page().machine || 'local') ? `<span class="where">${esc(machineName(m))}</span>` : '';
    const extras = [(b.steps || []).length ? `+${b.steps.length}` : '', b.hold ? 'hold' : '', b.double ? '2×' : ''].filter(Boolean).join(' · ');
    return `${isLive(b) ? '<span class="live" title="Live label or state"></span>' : ''}${where}${ic}<span class="lbl">${esc(b.label || '(no label)')}</span>${extras ? `<span class="badges">${extras}</span>` : ''}`;
  }

  function renderGrid() {
    const p = page(), grid = $('#grid-preview');
    if (!p) return;
    grid.style.gridTemplateColumns = `repeat(${p.columns}, minmax(0, 1fr))`;
    const focused = grid.contains(document.activeElement) ? document.activeElement.dataset : null;
    // Tiles are divs because Firefox can't drag a <button>.
    const asButton = el => { el.tabIndex = 0; el.setAttribute('role', 'button'); };
    grid.innerHTML = '';
    for (const b of p.buttons) {
      const el = document.createElement('div');
      el.className = 'tile' + (b.id === selId ? ' sel' : '');
      el.dataset.id = b.id; el.draggable = true;
      asButton(el);
      el.setAttribute('aria-pressed', b.id === selId);
      el.setAttribute('aria-keyshortcuts', 'Alt+ArrowLeft Alt+ArrowRight');
      if (b.color) el.style.setProperty('--c', b.color);
      el.innerHTML = tileHTML(b);
      el.querySelector('img')?.addEventListener('error', ev => { const ic = ev.target.parentElement; ic.classList.remove('img'); ic.innerHTML = svg('bolt'); });
      grid.append(el);
    }
    const add = document.createElement('div');
    add.className = 'tile add'; add.dataset.add = '1'; add.textContent = '+ Add button';
    asButton(add);
    grid.append(add);
    if (focused) [...grid.children].find(t => t.dataset.id === focused.id && t.dataset.add === focused.add)?.focus();
  }

  // moveButton moves a button one place earlier (-1) or later (1) on the page.
  function moveButton(id, step) {
    const list = page().buttons, i = list.findIndex(b => b.id === id), to = i + step;
    if (i < 0 || to < 0 || to >= list.length) return false;
    [list[i], list[to]] = [list[to], list[i]];
    return true;
  }

  // drag to reorder
  let dragId = null;
  $('#grid-preview').addEventListener('dragstart', e => { dragId = e.target.closest('.tile')?.dataset.id || null; e.dataTransfer.effectAllowed = 'move'; e.dataTransfer.setData('text/plain', dragId || ''); });
  $('#grid-preview').addEventListener('dragover', e => {
    const t = e.target.closest('.tile'); if (!t || !dragId) return;
    e.preventDefault(); $$('.tile.drop').forEach(x => x.classList.remove('drop')); t.classList.add('drop');
  });
  $('#grid-preview').addEventListener('drop', e => {
    e.preventDefault();
    const t = e.target.closest('.tile'); if (!t || !dragId || t.dataset.id === dragId) return;
    const list = page().buttons, from = list.findIndex(b => b.id === dragId);
    const [moved] = list.splice(from, 1);
    const to = t.dataset.add ? list.length : list.findIndex(b => b.id === t.dataset.id);
    list.splice(to < 0 ? list.length : to, 0, moved);
    dragId = null; renderGrid(); changed();
  });
  $('#grid-preview').addEventListener('dragend', () => { dragId = null; $$('.tile.drop').forEach(x => x.classList.remove('drop')); });

  $('#grid-preview').addEventListener('click', e => {
    const t = e.target.closest('.tile'); if (!t) return;
    if (t.dataset.add) {
      const b = { id: slug('New button'), label: 'New button', action: { type: 'open_app', app: '' } };
      page().buttons.push(b); selId = b.id; changed();
    } else selId = t.dataset.id;
    gtab = 'tap';
    renderGrid(); renderInspector();
    $('#inspector [data-path="label"]')?.focus();
  });

  $('#grid-preview').addEventListener('keydown', e => {
    const t = e.target.closest('.tile'); if (!t) return;
    if (e.key === 'Enter' || e.key === ' ') {
      e.preventDefault();
      if (!e.repeat) t.click();
    } else if (e.altKey && (e.key === 'ArrowLeft' || e.key === 'ArrowRight')) {
      e.preventDefault(); // Alt+arrow is also the browser's back and forward
      if (moveButton(t.dataset.id, e.key === 'ArrowLeft' ? -1 : 1)) { renderGrid(); changed(); }
    }
  });

  $('#page-tabs').addEventListener('click', e => {
    const i = e.target.closest('button')?.dataset.i; if (i === undefined) return;
    pageIdx = Number(i); selId = null; renderDeck();
  });
  $('#add-page').addEventListener('click', () => {
    cfg.pages.push({ name: `Page ${cfg.pages.length + 1}`, columns: 4, buttons: [] });
    pageIdx = cfg.pages.length - 1; selId = null; renderDeck(); changed();
  });
  $('#page-settings').addEventListener('input', e => {
    const k = e.target.dataset.p; if (!k) return;
    const p = page();
    if (k === 'hidden') { if (e.target.checked) p.hidden = true; else delete p.hidden; changed(); return; }
    if (k === 'apps') { const a = e.target.value.split(',').map(x => x.trim()).filter(Boolean); if (a.length) p.apps = a; else delete p.apps; changed(); return; }
    if (k === 'columns') p.columns = Number(e.target.value);
    else if (k === 'machine') { if (e.target.value === 'local') delete p.machine; else p.machine = e.target.value; }
    else p[k] = e.target.value;
    const tab = $('#page-tabs').querySelector(`[data-i="${pageIdx}"]`); if (tab) tab.textContent = p.name;
    renderGrid(); if (k !== 'name') renderInspector(); changed();
  });
  $('#page-settings').addEventListener('click', e => {
    const btn = e.target.closest('button'); const a = btn?.dataset.pa; if (!a) return;
    const ps = cfg.pages;
    if (a === 'delete') {
      const n = page().buttons.length;
      if (!armed(btn, n ? `Delete page and its ${n} button${n === 1 ? '' : 's'}?` : 'Click again')) return;
      ps.splice(pageIdx, 1);
    } else {
      const j = a === 'left' ? pageIdx - 1 : pageIdx + 1;
      [ps[pageIdx], ps[j]] = [ps[j], ps[pageIdx]]; pageIdx = j;
    }
    selId = null; renderDeck(); changed();
  });

  // ---------- inspector ----------
  const appsCache = {};
  function appsFor(m) {
    if (!appsCache[m]) appsCache[m] = api('GET', `machines/${encodeURIComponent(m)}/apps`).catch(() => []);
    return appsCache[m];
  }

  const shortcutsCache = {};
  function shortcutsFor(m) {
    if (!shortcutsCache[m]) shortcutsCache[m] = api('GET', `machines/${encodeURIComponent(m)}/shortcuts`).catch(() => []);
    return shortcutsCache[m];
  }

  // actionEditor draws the fields of one action stored at `path` inside the selected button.
  function actionEditor(path, a, m) {
    a ||= {};
    const sec = cfg.localAgent || {};
    const offNote = (on, what) => m === 'local' && !on ? `<p class="note">${what} are off on this ${hereName()}. Turn them on in Security.</p>` : '';
    const P = k => `data-path="${path}.${k}"`;
    let f = '';
    switch (a.type) {
      case 'open_app':
        f = `<label>App <span class="app-pick"><img alt="" ${a.app ? `src="${iconURL(m, a.app)}"` : 'hidden'} data-preview="${path}">
          <input ${P('app')} list="apps-list" value="${esc(a.app)}" placeholder="Start typing an app name" spellcheck="false"></span></label>`;
        break;
      case 'open_url': f = `<label>Website address <input ${P('url')} value="${esc(a.url)}" placeholder="https://…" spellcheck="false"></label>`; break;
      case 'open_path': f = `<label>File or folder <input ${P('path')} value="${esc(a.path)}" placeholder="~/Documents" spellcheck="false"></label>`; break;
      case 'builtin':
        f = `<label>Control <select ${P('name')}>${Object.keys(BUILTINS).map(k => `<option value="${k}"${k === a.name ? ' selected' : ''}>${BUILTIN_NAMES[k]}</option>`).join('')}</select></label>`;
        break;
      case 'hotkey':
        f = `<label>Key <input ${P('key')} value="${esc(a.key)}" placeholder="k, return, up, f5…" spellcheck="false"></label>
          <div class="mods">${['cmd', 'shift', 'alt', 'ctrl'].map(k =>
            `<label><input type="checkbox" ${P('modifiers')} data-kind="mod" value="${k}"${(a.modifiers || []).includes(k) ? ' checked' : ''}>${{ cmd: '⌘ Cmd', shift: '⇧ Shift', alt: '⌥ Option', ctrl: '⌃ Ctrl' }[k]}</label>`).join('')}</div>
          <label>Send to app (optional) <input ${P('app')} value="${esc(a.app)}" placeholder="Empty: the active app" spellcheck="false"></label>`;
        break;
      case 'integration': {
        if (!cfg.integrations.length) { f = '<p class="note">No integrations yet. Add one in Integrations.</p>'; break; }
        const inst = intById(a.integration), spec = inst && specOf(inst.type);
        f = `<label>Integration <select ${P('integration')} data-kind="rerender"><option value="">Choose…</option>${cfg.integrations.map(i =>
            `<option value="${esc(i.id)}"${i.id === a.integration ? ' selected' : ''}>${esc(i.name || specOf(i.type)?.name || i.type)} (${esc(i.id)})</option>`).join('')}</select></label>`;
        if (spec) {
          f += `<label>Action <select ${P('name')} data-kind="rerender">${spec.actions.map(x => `<option value="${x.name}"${x.name === a.name ? ' selected' : ''}>${esc(x.label)}</option>`).join('')}</select></label>`;
          const act = spec.actions.find(x => x.name === a.name) || spec.actions[0];
          for (const prm of act?.params || []) {
            const cur = a.params?.[prm.key] ?? '';
            if (prm.type === 'select') {
              const [listKey, field] = (prm.optionsFrom || '').split('.');
              const opts = prm.options?.map(o => [o.value, o.label]) || (inst.settings?.[listKey] || []).map(it => [it[field], it[field]]);
              f += `<label>${esc(prm.label)} <select ${P('params.' + prm.key)}><option value="">${prm.required ? 'Choose…' : 'All'}</option>${opts.map(([v, l]) =>
                `<option value="${esc(v)}"${v === cur ? ' selected' : ''}>${esc(l)}</option>`).join('')}</select></label>`;
            } else {
              f += `<label>${esc(prm.label)} <input ${P('params.' + prm.key)} value="${esc(cur)}" placeholder="${esc(prm.placeholder || '')}"></label>`;
            }
          }
        }
        break;
      }
      case 'mirror':
        f = `<label>App <span class="app-pick"><img alt="" ${a.app ? `src="${iconURL(m, a.app)}"` : 'hidden'} data-preview="${path}">
          <input ${P('app')} list="apps-list" value="${esc(a.app)}" placeholder="Google Chrome" spellcheck="false"></span></label>
          <label class="check"><input type="checkbox" ${P('audio')} data-kind="check"${a.audio ? ' checked' : ''}> Play its sound on the tablet</label>
          <p class="help">Shows the app's biggest window on the tablet. Tap to click, drag to scroll, hold then drag to drag. Add an "Open a website" step first to mirror a page.</p>${offNote(sec.allowMirror, 'Mirroring')}`;
        break;
      case 'browser':
        f = `<label>Address <input ${P('url')} value="${esc(a.url)}" placeholder="https://www.youtube.com" spellcheck="false"></label>
          <label class="check"><input type="checkbox" ${P('audio')} data-kind="check"${a.audio ? ' checked' : ''}> Play its sound on the tablet</label>
          <p class="help">Opens the page in the tablet browser: a separate Brave or Chrome window on the Mac that the tablet controls in the background, without moving the Mac's pointer or switching apps. Sign in once in that window.</p>${offNote(sec.allowMirror, 'Mirroring')}`;
        break;
      case 'page':
        f = `<label>Page <select ${P('page')}><option value="">Choose…</option><option value="<back>"${a.page === '<back>' ? ' selected' : ''}>← Back (previous page)</option>${cfg.pages.map(pg => `<option${pg.name === a.page ? ' selected' : ''}>${esc(pg.name)}${pg.hidden ? ' (folder)' : ''}</option>`).join('')}</select></label>`;
        break;
      case 'layout':
        f = cfg.layouts.length
          ? `<label>Layout <select ${P('layout')}><option value="">Choose…</option>${cfg.layouts.map(l => `<option${l.name === a.layout ? ' selected' : ''}>${esc(l.name)}</option>`).join('')}</select></label>`
          : '<p class="note">No layouts yet. Capture one in Screens.</p>';
        break;
      case 'docker': {
        const key = machineVarKey(m), re = new RegExp(`^${key}\\.docker\\.(.+)\\.state$`);
        const names = varList.map(v => re.exec(v.name)?.[1]).filter(Boolean);
        f = `<label>Do <select ${P('name')}>${['restart', 'start', 'stop'].map(v => `<option${v === a.name ? ' selected' : ''}>${v}</option>`).join('')}</select></label>
          <label>Container <input ${P('container')} list="docker-list" value="${esc(a.container)}" placeholder="${names[0] || 'container name'}" spellcheck="false"></label>
          <datalist id="docker-list">${names.map(n => `<option value="${esc(n)}">`).join('')}</datalist>
          ${m === 'local' && !sec.allowDocker ? `<p class="note">Docker buttons are off on this ${hereName()}. Turn them on in Security.</p>` : ''}
          ${!names.length ? '<p class="help">No running Docker found on that machine right now.</p>' : ''}`;
        break;
      }
      case 'shell':
        f = `<label>Command, one argument per line <textarea ${P('argv')} data-kind="lines" spellcheck="false">${esc((a.argv || []).join('\n'))}</textarea></label>${offNote(sec.allowShell, 'Commands')}`;
        break;
      case 'script':
        f = `<label>Script file in the scripts folder <input ${P('path')} value="${esc(a.path)}" placeholder="backup.sh" spellcheck="false"></label>
          <label>Arguments, one per line <textarea ${P('args')} data-kind="lines" spellcheck="false">${esc((a.args || []).join('\n'))}</textarea></label>${offNote(sec.allowScripts, 'Scripts')}`;
        break;
      case 'shortcut':
        f = `<label>Shortcut <input ${P('name')} list="shortcuts-list" value="${esc(a.name)}" placeholder="Name in the Shortcuts app" spellcheck="false"></label>
          <datalist id="shortcuts-list"></datalist>
          <p class="help">Tip: a Shortcut with one "Set Focus" step turns a Focus mode on or off.</p>${offNote(sec.allowScripts, 'Shortcut buttons')}`;
        shortcutsFor(m).then(list => { const dl = $('#shortcuts-list'); if (dl) dl.innerHTML = (list || []).map(n => `<option value="${esc(n)}">`).join(''); });
        break;
      case 'snippet':
        f = `<label>Text <textarea ${P('text')} maxlength="10000" spellcheck="false">${esc(a.text)}</textarea></label>
          <label>How <select ${P('mode')}><option value="paste"${a.mode !== 'type' ? ' selected' : ''}>Paste (fast; the text stays on the clipboard)</option><option value="type"${a.mode === 'type' ? ' selected' : ''}>Type it key by key (clipboard untouched)</option></select></label>
          <p class="help">Goes into whatever app is active on that machine. Needs Accessibility permission.</p>`;
        break;
      case 'applescript':
        f = `<label>AppleScript <textarea ${P('script')} spellcheck="false">${esc(a.script)}</textarea></label>${offNote(sec.allowShell, 'AppleScript buttons')}`;
        break;
    }
    return `<label>Action <select ${P('type')} data-kind="type">${Object.entries(ACTIONS).map(([k, v]) => `<option value="${k}"${k === a.type ? ' selected' : ''}>${v}</option>`).join('')}</select></label>${f}`;
  }

  function stepsEditor(path, steps, m) {
    const list = (steps || []).map((st, i) => `<div class="step">
      <div class="step-head"><span>Then, after</span>
        <input type="number" min="0" max="60000" step="100" style="width:80px" data-path="${path}.${i}.delayMs" data-kind="num" value="${st.delayMs || 0}"> ms on
        <select data-path="${path}.${i}.machine" data-kind="rerender" style="width:auto">${machineOptions(st.machine || '', true, 'same machine')}</select>
        <button data-ba="del-step" data-path="${path}.${i}" class="danger">✕</button></div>
      ${actionEditor(`${path}.${i}.action`, st.action, st.machine || m)}</div>`).join('');
    return `${list}<button data-ba="add-step" data-path="${path}">+ Then do another action</button>`;
  }

  function renderInspector() {
    const box = $('#inspector'), b = findBtn(selId);
    if (!b) { box.innerHTML = '<h3>Button</h3><p class="muted small">Select a button to edit it, or add a new one.</p>'; return; }
    b.action ||= { type: 'open_app' };
    const m = btnMachine(b);
    let gesture;
    if (gtab === 'tap') gesture = actionEditor('action', b.action, m) + stepsEditor('steps', b.steps, m);
    else if (!b[gtab]) gesture = `<p class="muted small">Nothing happens on ${gtab === 'hold' ? 'press and hold' : 'double tap'}.</p><button data-ba="add-g">Add a ${gtab === 'hold' ? 'hold' : 'double-tap'} action</button>`;
    else gesture = actionEditor(`${gtab}.action`, b[gtab].action, m) + stepsEditor(`${gtab}.steps`, b[gtab].steps, m) + ` <button data-ba="del-g" class="danger">Remove</button>`;

    const rules = (b.states || []).map((r, i) => `<div class="rule">
      <label class="full">When <input data-path="states.${i}.when" list="vars-list" value="${esc(r.when)}" placeholder="local.cpu > 90" spellcheck="false"></label>
      <label>Label <input data-path="states.${i}.label" value="${esc(r.label)}" placeholder="unchanged"></label>
      <label>Icon <select data-path="states.${i}.icon"><option value="">unchanged</option>${iconOptions(r.icon)}</select></label>
      <label>Colour <input type="color" data-path="states.${i}.color" value="${esc(r.color || '#e5484d')}"></label>
      <label class="check"><input type="checkbox" data-path="states.${i}.on" data-kind="check"${r.on ? ' checked' : ''}> Highlight</label>
      <button data-ba="del-rule" data-i="${i}" class="danger full">Remove rule</button></div>`).join('');

    box.innerHTML = `<h3>Button</h3>
      <label>Label <input data-path="label" value="${esc(b.label)}" maxlength="40"></label>
      <label>Insert a live value <select data-kind="insert"><option value="">Choose…</option>${varList.map(v => `<option value="${esc(v.name)}">${esc(v.name)} = ${esc(String(v.value))}</option>`).join('')}</select></label>
      <label>Runs on <select data-path="machine" data-kind="rerender">${machineOptions(b.machine || '', true)}</select></label>
      <div class="gtabs">${['tap', 'hold', 'double'].map(g => `<button data-g="${g}" class="${g === gtab ? 'active' : ''}${g !== 'tap' && b[g] ? ' has' : ''}">${{ tap: 'Tap', hold: 'Hold', double: 'Double tap' }[g]}</button>`).join('')}</div>
      ${gesture}
      <div class="sec-title">Look</div>
      ${b.action.type !== 'open_app' ? `<label>Icon <select data-path="icon">${iconOptions(b.icon || 'bolt')}</select></label>` : ''}
      <label>Colour <span class="color-row"><input type="color" data-path="color" value="${esc(b.color || '#1b1f26')}"><button data-ba="nocolor">No colour</button></span></label>
      <label class="check"><input type="checkbox" data-path="confirm" data-kind="check"${b.confirm ? ' checked' : ''}> Ask for a second tap</label>
      <div class="sec-title">Live state</div>
      <p class="help">The first rule whose condition is true changes the button. Example: <code>local.cpu &gt; 90</code>, <code>checks.nas.up == false</code>.</p>
      ${rules}<button data-ba="add-rule">+ Add a rule</button>
      <div class="sec-title"></div>
      <div class="actions">
        <button data-ba="left">← Move</button><button data-ba="right">Move →</button>
        <button data-ba="dup">Duplicate</button><button data-ba="del" class="danger">Delete</button>
      </div>
      <datalist id="apps-list"></datalist>
      <datalist id="vars-list">${varList.map(v => `<option value="${esc(v.name)}">`).join('')}</datalist>`;
    appsFor(m).then(list => { const dl = $('#apps-list'); if (dl) dl.innerHTML = (list || []).map(n => `<option value="${esc(n)}">`).join(''); });
  }

  // Mute and mic buttons light up on the tablet while that state is on.
  function syncToggle(b) {
    const t = b.action?.type === 'builtin' ? BUILTINS[b.action.name]?.[2] : undefined;
    if (t) { b.toggle = t; b.color ||= '#e5484d'; } else delete b.toggle;
  }
  const lastApp = new Map(); // editor-only, never saved

  function freshAction(type) {
    const a = { type };
    if (type === 'builtin') a.name = 'volume_up';
    if (type === 'docker') a.name = 'restart';
    if (type === 'integration' && cfg.integrations[0]) {
      a.integration = cfg.integrations[0].id;
      a.name = specOf(cfg.integrations[0].type)?.actions[0]?.name;
    }
    return a;
  }

  $('#inspector').addEventListener('input', e => {
    const b = findBtn(selId); if (!b) return;
    const t = e.target, kind = t.dataset.kind, path = t.dataset.path;
    if (kind === 'insert') {
      if (t.value) { b.label = `${b.label || ''}{${t.value}}`; $('#inspector [data-path="label"]').value = b.label; t.value = ''; }
    } else if (!path) return;
    else if (kind === 'type') {
      const ap = path.slice(0, -'.type'.length);
      setPath(b, ap, freshAction(t.value));
      if (ap === 'action') {
        b.icon = t.value === 'builtin' ? BUILTINS.volume_up[1] : DEFAULT_ICON[t.value];
        if (!b.icon) delete b.icon;
        syncToggle(b);
      }
      renderInspector();
    } else if (kind === 'lines') setPath(b, path, t.value.split('\n').map(s => s.trim()).filter(Boolean));
    else if (kind === 'mod') {
      const mods = new Set(getPath(b, path) || []);
      t.checked ? mods.add(t.value) : mods.delete(t.value);
      setPath(b, path, [...mods]);
    } else if (kind === 'num') setPath(b, path, Number(t.value) || undefined);
    else if (kind === 'check') setPath(b, path, t.checked || undefined);
    else if (kind === 'rerender') {
      setPath(b, path, t.value || undefined);
      if (path.endsWith('.integration')) { const ap = path.slice(0, -'.integration'.length); const inst = intById(t.value); setPath(b, ap + '.name', specOf(inst?.type)?.actions[0]?.name); setPath(b, ap + '.params', undefined); }
      if (path.endsWith('.name')) setPath(b, path.slice(0, -'.name'.length) + '.params', undefined);
      renderInspector();
    } else {
      setPath(b, path, t.value);
      if (path === 'action.name' && b.action.type === 'builtin') {
        const [label, icon] = BUILTINS[b.action.name];
        b.icon = icon;
        if (!b.label || Object.values(BUILTINS).some(v => v[0] === b.label) || b.label === 'New button') b.label = label;
        syncToggle(b); renderInspector();
      }
      if (path.endsWith('.app') && getPath(b, path.slice(0, -4) + '.type') === 'open_app') {
        const img = $(`#inspector [data-preview="${path.slice(0, -4)}"]`);
        if (img && t.value) { img.hidden = false; img.src = iconURL(btnMachine(b), t.value); }
        if (path === 'action.app') {
          const l = $('#inspector [data-path="label"]');
          if (l && (!b.label || b.label === 'New button' || b.label === lastApp.get(b.id))) { b.label = t.value; l.value = t.value; }
          lastApp.set(b.id, t.value);
        }
      }
    }
    renderGrid(); changed();
  });

  $('#inspector').addEventListener('click', e => {
    const btn = e.target.closest('button'); if (!btn) return;
    const b = findBtn(selId); if (!b) return;
    if (btn.dataset.g) { gtab = btn.dataset.g; renderInspector(); return; }
    const act = btn.dataset.ba; if (!act) return;
    const list = page().buttons, i = list.findIndex(x => x.id === selId);
    switch (act) {
      case 'nocolor': delete b.color; break;
      case 'left': moveButton(b.id, -1); break;
      case 'right': moveButton(b.id, 1); break;
      case 'dup': { const c = clone(b); c.id = slug(c.label); list.splice(i + 1, 0, c); selId = c.id; break; }
      case 'del': if (!armed(btn)) return; list.splice(i, 1); selId = null; break;
      case 'add-g': b[gtab] = { action: freshAction('builtin') }; break;
      case 'del-g': delete b[gtab]; break;
      case 'add-step': { const arr = getPath(b, btn.dataset.path) || []; arr.push({ action: freshAction('builtin') }); setPath(b, btn.dataset.path, arr); break; }
      case 'del-step': {
        const p = btn.dataset.path, base = p.slice(0, p.lastIndexOf('.')), idx = Number(p.slice(p.lastIndexOf('.') + 1));
        const arr = getPath(b, base); arr.splice(idx, 1); if (!arr.length) setPath(b, base, undefined); break;
      }
      case 'add-rule': (b.states ||= []).push({ when: '', color: '#e5484d' }); break;
      case 'del-rule': b.states.splice(Number(btn.dataset.i), 1); if (!b.states.length) delete b.states; break;
    }
    renderInspector(); renderGrid(); changed();
    if (act === 'left' || act === 'right') $(`#inspector [data-ba="${act}"]`)?.focus();
  });

  // ---------- integrations ----------
  function fieldInput(f, path, val) {
    const P = `data-ipath="${path}"`;
    switch (f.type) {
      case 'number': return `<label>${esc(f.label)} <input type="number" step="any" ${P} data-kind="num" value="${esc(val ?? '')}" placeholder="${esc(f.placeholder || '')}">${f.help ? `<span class="help">${esc(f.help)}</span>` : ''}</label>`;
      case 'bool': return `<label class="check"><input type="checkbox" ${P} data-kind="check"${val ? ' checked' : ''}> ${esc(f.label)}</label>`;
      case 'select': return `<label>${esc(f.label)} <select ${P}>${(f.options || []).map(o => `<option value="${esc(o.value)}"${o.value === val ? ' selected' : ''}>${esc(o.label)}</option>`).join('')}</select>${f.help ? `<span class="help">${esc(f.help)}</span>` : ''}</label>`;
      default: return `<label>${esc(f.label)} <input ${P} value="${esc(val ?? '')}" placeholder="${esc(f.placeholder || '')}" spellcheck="false">${f.help ? `<span class="help">${esc(f.help)}</span>` : ''}</label>`;
    }
  }

  function settingsForm(fields, base, obj) {
    const simple = fields.filter(f => f.type !== 'list' && f.type !== 'secret');
    let html = simple.length ? `<div class="fgrid">${simple.map(f => fieldInput(f, `${base}.${f.key}`, obj?.[f.key])).join('')}</div>` : '';
    for (const f of fields.filter(f => f.type === 'list')) {
      const items = obj?.[f.key] || [];
      html += `<div class="list-field"><div class="lf-head">${esc(f.label)}</div>
        ${items.map((it, j) => `<div class="list-item">${f.fields.map(sf => fieldInput(sf, `${base}.${f.key}.${j}.${sf.key}`, it?.[sf.key])).join('')}
          <button class="danger" data-ia="del-item" data-ipath="${base}.${f.key}" data-j="${j}">✕</button></div>`).join('')}
        <button data-ia="add-item" data-ipath="${base}.${f.key}">+ Add</button></div>`;
    }
    return html;
  }

  function renderIntegrations() {
    $('#int-type').innerHTML = catalog.map(c => `<option value="${c.type}">${esc(c.name)}</option>`).join('');
    const saved = JSON.parse(savedJSON || '{}').integrations || [];
    $('#int-list').innerHTML = cfg.integrations.length ? cfg.integrations.map((inst, i) => {
      const spec = specOf(inst.type);
      if (!spec) return `<div class="int-card"><header><h2>${esc(inst.id)}</h2><span class="badge bad">unknown type ${esc(inst.type)}</span><button class="danger" data-ia="remove" data-i="${i}">Remove</button></header></div>`;
      const st = intStatus[inst.id], isSaved = saved.some(s => s.id === inst.id);
      const badge = inst.disabled ? '<span class="badge">off</span>'
        : !isSaved ? '<span class="badge warn">not saved yet</span>'
        : st?.error ? `<span class="badge bad" title="${esc(st.error)}">error</span>`
        : st?.running ? '<span class="badge ok">running</span>' : '<span class="badge">starting…</span>';
      const secrets = spec.settings.filter(f => f.type === 'secret');
      const quick = spec.actions.filter(a => !(a.params || []).length);
      return `<div class="int-card"><header>
          <h2>${esc(spec.name)} <span class="muted small">· variables start with <code>${esc(inst.id)}.</code></span></h2>${badge}
          <label class="check"><input type="checkbox" data-ipath="${i}.disabled" data-kind="enabled"${inst.disabled ? '' : ' checked'}> On</label>
          <button class="danger" data-ia="remove" data-i="${i}">Remove</button></header>
        <p class="desc">${esc(spec.description)}${spec.internet ? ' <span class="warn-text">This integration contacts the internet.</span>' : ''}</p>
        ${st?.error ? `<p class="err">${esc(st.error)}</p>` : ''}
        ${settingsForm(spec.settings, `${i}.settings`, inst.settings)}
        ${secrets.map(f => `<div class="row" style="margin-top:10px"><label>${esc(f.label)} ${(st?.secrets || []).includes(f.key) ? '<span class="badge ok">set</span>' : '<span class="badge">not set</span>'}
          <input type="password" data-secret="${esc(f.key)}" data-int="${esc(inst.id)}" placeholder="${isSaved ? 'Enter a new value' : 'Save first'}" ${isSaved ? '' : 'disabled'}></label>
          <button data-ia="set-secret" data-key="${esc(f.key)}" data-int="${esc(inst.id)}" ${isSaved ? '' : 'disabled'}>Set</button></div>`).join('')}
        ${quick.length && isSaved ? `<div class="actions" style="margin-top:10px">${quick.map(a => `<button data-ia="test" data-int="${esc(inst.id)}" data-name="${esc(a.name)}">${esc(a.label)}</button>`).join('')}</div>` : ''}
      </div>`;
    }).join('') : '<p class="muted">No integrations yet.</p>';
  }

  $('#int-add').addEventListener('click', () => {
    const type = $('#int-type').value, spec = specOf(type); if (!spec) return;
    let id = type, n = 2;
    while (cfg.integrations.some(i => i.id === id)) id = `${type}${n++}`;
    const settings = {};
    for (const f of spec.settings) if (f.type === 'list') settings[f.key] = [{}];
    cfg.integrations.push({ id, type, settings });
    renderIntegrations(); changed();
  });

  $('#int-list').addEventListener('input', e => {
    const t = e.target, path = t.dataset.ipath; if (!path || t.dataset.secret) return;
    const kind = t.dataset.kind;
    if (kind === 'enabled') setPath(cfg.integrations, path, t.checked ? undefined : true);
    else if (kind === 'num') setPath(cfg.integrations, path, t.value === '' ? undefined : Number(t.value));
    else if (kind === 'check') setPath(cfg.integrations, path, t.checked || undefined);
    else setPath(cfg.integrations, path, t.value);
    if (kind === 'enabled') renderIntegrations();
    changed();
  });

  $('#int-list').addEventListener('click', async e => {
    const btn = e.target.closest('button[data-ia]'); if (!btn) return;
    const a = btn.dataset.ia;
    if (a === 'remove') { if (!armed(btn, 'Click again to remove')) return; cfg.integrations.splice(Number(btn.dataset.i), 1); }
    else if (a === 'add-item') { const arr = getPath(cfg.integrations, btn.dataset.ipath) || []; arr.push({}); setPath(cfg.integrations, btn.dataset.ipath, arr); }
    else if (a === 'del-item') { getPath(cfg.integrations, btn.dataset.ipath).splice(Number(btn.dataset.j), 1); }
    else if (a === 'set-secret') {
      const input = $(`#int-list input[data-secret="${btn.dataset.key}"][data-int="${btn.dataset.int}"]`);
      try { await api('PUT', `integrations/${encodeURIComponent(btn.dataset.int)}/secrets`, { [btn.dataset.key]: input.value }); input.value = ''; toast('Secret saved'); refreshIntStatus(); }
      catch (err) { toast(err.message); }
      return;
    } else if (a === 'test') {
      // These run the real action (a reboot, a shutdown…), so ask for a second click first.
      if (!armed(btn, `Run ${btn.textContent}?`)) return;
      btn.classList.remove('arming'); btn.textContent = btn.dataset.label;
      try { await api('POST', `integrations/${encodeURIComponent(btn.dataset.int)}/act`, { name: btn.dataset.name }); toast('Done'); setTimeout(refreshVars, 1500); }
      catch (err) { toast(err.message); }
      return;
    }
    renderIntegrations(); changed();
  });

  async function refreshIntStatus() {
    try { intStatus = await api('GET', 'integrations/status'); } catch { return; }
    if (!$('section.tab[data-tab="integrations"]').hidden && !$('#int-list').contains(document.activeElement)) renderIntegrations();
  }
  async function refreshVars() {
    try { varList = await api('GET', 'variables'); } catch { return; }
    $('#vars').innerHTML = varList.length ? varList.map(v => `<tr><td>{${esc(v.name)}}</td><td>${esc(typeof v.value === 'number' ? Math.round(v.value * 10) / 10 : v.value)}</td></tr>`).join('')
      : '<tr class="empty"><td>No values yet.</td></tr>';
  }

  // ---------- alerts ----------
  let alertsData = { firing: [], history: [], secrets: [] };
  const DEST_NAMES = { tablet: 'Banner on the tablets', ntfy: 'ntfy', webhook: 'Webhook' };
  function secretRow(destId, key, label, saved) {
    const isSet = (alertsData.secrets || []).includes(`${destId}.${key}`);
    return `<div class="row" style="margin-top:8px"><label>${esc(label)} ${isSet ? '<span class="badge ok">set</span>' : '<span class="badge">not set</span>'}
      <input type="password" data-asecret="${esc(destId)}.${key}" placeholder="${saved ? 'Enter a new value' : 'Save first'}" ${saved ? '' : 'disabled'}></label>
      <button data-aa="set-secret" data-key="${esc(destId)}.${key}" ${saved ? '' : 'disabled'}>Set</button></div>`;
  }
  function renderAlerts() {
    const A = cfg.alerts, saved = JSON.parse(savedJSON || '{}').alerts || {};
    const savedDest = id => (saved.destinations || []).some(d => d.id === id);
    $('#dest-list').innerHTML = A.destinations.length ? A.destinations.map((d, i) => {
      const ok = savedDest(d.id);
      let f = '';
      if (d.type === 'ntfy') {
        f = `<div class="fgrid"><label>Server <input data-apath="destinations.${i}.server" value="${esc(d.server)}" placeholder="https://ntfy.sh (internet) or your own" spellcheck="false"></label></div>
          ${secretRow(d.id, 'topic', 'Topic (keep it hard to guess on ntfy.sh)', ok)}${secretRow(d.id, 'token', 'Access token (optional)', ok)}`;
      } else if (d.type === 'webhook') {
        f = `<div class="fgrid"><label>Format <select data-apath="destinations.${i}.format">${[['', 'JSON (generic)'], ['discord', 'Discord'], ['slack', 'Slack / Teams workflow'], ['text', 'Plain text']].map(([v, l]) =>
          `<option value="${v}"${(d.format || '') === v ? ' selected' : ''}>${l}</option>`).join('')}</select></label></div>${secretRow(d.id, 'url', 'Webhook URL', ok)}`;
      } else f = '<p class="muted small">Shows a banner on every connected tablet and wakes it from the screensaver.</p>';
      return `<div class="dest"><header><b>${esc(DEST_NAMES[d.type] || d.type)}</b>
        <input data-apath="destinations.${i}.name" value="${esc(d.name)}" placeholder="Name (optional)" style="max-width:200px">
        ${ok ? `<button data-aa="test" data-id="${esc(d.id)}">Send test</button>` : '<span class="badge warn">not saved yet</span>'}
        <button class="danger" data-aa="del-dest" data-i="${i}">Remove</button></header>${f}</div>`;
    }).join('') : '<p class="muted">No destinations yet. Add one so alerts have somewhere to go.</p>';

    $('#rule-list').innerHTML = A.rules.length ? A.rules.map((r, i) => {
      const firing = (alertsData.firing || []).includes(r.id);
      return `<div class="arule${firing ? ' firing' : ''}"><header>
        <b><input data-apath="rules.${i}.name" value="${esc(r.name)}" placeholder="Alert name"></b>
        ${firing ? '<span class="badge bad">firing now</span>' : ''}
        <label class="check"><input type="checkbox" data-apath="rules.${i}.disabled" data-kind="enabled"${r.disabled ? '' : ' checked'}> On</label>
        <button class="danger" data-aa="del-rule" data-i="${i}">Remove</button></header>
        <div class="fgrid">
          <label>When <input data-apath="rules.${i}.when" list="vars-list-alerts" value="${esc(r.when)}" placeholder="local.cpu > 90" spellcheck="false"></label>
          <label>For at least (minutes) <input type="number" min="0" step="0.5" data-apath="rules.${i}.forSec" data-kind="min" value="${(r.forSec || 0) / 60}"></label>
          <label>Then wait at least (minutes) before repeating <input type="number" min="1" data-apath="rules.${i}.cooldownSec" data-kind="min" value="${(r.cooldownSec || 900) / 60}"></label>
          <label>Message <input data-apath="rules.${i}.message" value="${esc(r.message)}" placeholder="CPU at {local.cpu}%"></label>
        </div>
        <div class="chips" style="margin-top:8px"><span class="muted small">Send to:</span>${A.destinations.map(d =>
          `<label><input type="checkbox" data-apath="rules.${i}.notify" data-kind="notify" value="${esc(d.id)}"${(r.notify || []).includes(d.id) ? ' checked' : ''}> ${esc(d.name || DEST_NAMES[d.type])}</label>`).join('')}
          <span class="muted small">(none ticked = all)</span>
          <label><input type="checkbox" data-apath="rules.${i}.resolved" data-kind="check"${r.resolved ? ' checked' : ''}> Also tell me when it's back to normal</label></div>
      </div>`;
    }).join('') + `<datalist id="vars-list-alerts">${varList.map(v => `<option value="${esc(v.name)}">`).join('')}</datalist>`
      : '<p class="muted">No rules yet.</p>';
    renderAlertHistory();
  }
  function renderAlertHistory() {
    const h = alertsData.history || [];
    $('#alert-history').innerHTML = h.length ? h.slice(0, 50).map(ev => `<tr><td>${when(ev.time)}</td>
      <td class="st-${esc(ev.state)}">${esc(ev.name)}</td><td>${esc(ev.message)}</td>
      <td>${esc((ev.sent || []).join(', ') || '–')}${(ev.errors || []).length ? `<div class="err">${esc(ev.errors.join('; '))}</div>` : ''}</td></tr>`).join('')
      : '<tr class="empty"><td colspan="4">Nothing yet.</td></tr>';
    const n = (alertsData.firing || []).length;
    $('#firing-count').hidden = !n; $('#firing-count').textContent = n;
  }
  function uniqueId(prefix, list) { let id = prefix, n = 2; while (list.some(x => x.id === id)) id = `${prefix}${n++}`; return id; }
  $('#dest-add').addEventListener('click', () => {
    const type = $('#dest-type').value, A = cfg.alerts;
    A.destinations.push({ id: uniqueId(type, A.destinations), type });
    renderAlerts(); changed();
  });
  $('#rule-add').addEventListener('click', () => {
    const A = cfg.alerts;
    A.rules.push({ id: uniqueId('alert', A.rules), name: 'New alert', when: 'local.cpu > 90', forSec: 300, message: 'CPU at {local.cpu}%' });
    renderAlerts(); changed();
  });
  for (const sel of ['#dest-list', '#rule-list']) {
    $(sel).addEventListener('input', e => {
      const t = e.target, path = t.dataset.apath; if (!path) return;
      const A = cfg.alerts, kind = t.dataset.kind;
      if (kind === 'enabled') setPath(A, path, t.checked ? undefined : true);
      else if (kind === 'check') setPath(A, path, t.checked || undefined);
      else if (kind === 'min') setPath(A, path, t.value === '' ? undefined : Math.round(Number(t.value) * 60) || undefined);
      else if (kind === 'notify') {
        const set = new Set(getPath(A, path) || []); t.checked ? set.add(t.value) : set.delete(t.value);
        setPath(A, path, [...set]);
      } else setPath(A, path, t.value);
      changed();
    });
    $(sel).addEventListener('click', async e => {
      const btn = e.target.closest('button[data-aa]'); if (!btn) return;
      const A = cfg.alerts, a = btn.dataset.aa;
      if (a === 'del-dest' || a === 'del-rule') {
        if (!armed(btn, 'Click again to remove')) return;
        if (a === 'del-dest') {
          const [d] = A.destinations.splice(Number(btn.dataset.i), 1);
          for (const r of A.rules) if (r.notify) { r.notify = r.notify.filter(x => x !== d.id); if (!r.notify.length) delete r.notify; }
        } else A.rules.splice(Number(btn.dataset.i), 1);
        renderAlerts(); changed();
      } else if (a === 'test') {
        try { await api('POST', `alerts/test/${encodeURIComponent(btn.dataset.id)}`); toast('Test sent'); } catch (err) { toast(err.message); }
        refreshAlerts();
      } else if (a === 'set-secret') {
        const input = $(`input[data-asecret="${btn.dataset.key}"]`);
        try { await api('PUT', 'alerts/secrets', { [btn.dataset.key]: input.value }); input.value = ''; toast('Saved'); refreshAlerts(true); } catch (err) { toast(err.message); }
      }
    });
  }
  async function refreshAlerts(full) {
    try { alertsData = await api('GET', 'alerts'); } catch { return; }
    const tab = !$('section.tab[data-tab="alerts"]').hidden;
    if (full || (tab && !$('section.tab[data-tab="alerts"]').contains(document.activeElement))) renderAlerts(); else renderAlertHistory();
  }

  // ---------- dashboard widgets ----------
  const WIDGETS = { clock: 'Clock and computer name', cpu: 'CPU', memory: 'Memory', network: 'Network', disk: 'Disk', battery: 'Battery', volume: 'Audio levels', top: 'Top processes' };
  function renderWidgets() {
    const on = cfg.widgets, off = Object.keys(WIDGETS).filter(w => !on.includes(w));
    $('#widget-list').innerHTML = [...on, ...off].map(w => {
      const i = on.indexOf(w), en = i >= 0;
      return `<li class="${en ? '' : 'off'}"><input type="checkbox" data-w="${w}"${en ? ' checked' : ''}><span>${WIDGETS[w] || w}</span>
        <button data-wm="up" data-w="${w}" ${!en || i === 0 ? 'disabled' : ''}>↑</button><button data-wm="down" data-w="${w}" ${!en || i === on.length - 1 ? 'disabled' : ''}>↓</button></li>`;
    }).join('');
  }
  $('#widget-list').addEventListener('change', e => {
    const w = e.target.dataset.w; if (!w) return;
    cfg.widgets = e.target.checked ? [...cfg.widgets, w] : cfg.widgets.filter(x => x !== w);
    renderWidgets(); changed();
  });
  $('#widget-list').addEventListener('click', e => {
    const b = e.target.closest('button[data-wm]'); if (!b) return;
    const list = cfg.widgets, i = list.indexOf(b.dataset.w), j = b.dataset.wm === 'up' ? i - 1 : i + 1;
    [list[i], list[j]] = [list[j], list[i]]; renderWidgets(); changed();
  });

  // ---------- screens ----------
  async function loadScreens() {
    const tb = $('#screens');
    let ds = [];
    try { ds = await api('GET', 'machines/local/displays'); } catch (e) { tb.innerHTML = `<tr class="empty"><td colspan="3">${esc(e.message)}</td></tr>`; return; }
    const names = cfg.localAgent.displayNames || {};
    tb.innerHTML = ds.length ? ds.map(d => `<tr><td>${esc(d.id)}${d.main ? ' <span class="muted">(main)</span>' : ''}</td><td>${d.width}×${d.height}</td>
      <td><input data-display="${esc(d.id)}" value="${esc(names[d.id] || '')}" placeholder="${esc(d.main ? 'Main' : d.id)}" maxlength="24"></td></tr>`).join('')
      : '<tr class="empty"><td colspan="3">No displays found.</td></tr>';
  }
  $('#screens').addEventListener('input', e => {
    const id = e.target.dataset.display; if (!id) return;
    const names = cfg.localAgent.displayNames ||= {};
    const v = e.target.value.trim();
    if (v) names[id] = v; else delete names[id];
    changed();
  });

  // ---------- window layouts ----------
  function renderLayouts() {
    $('#layout-machine').innerHTML = machineOptions('local', false);
    const saved = JSON.parse(savedJSON || '{}').layouts || [];
    $('#layouts').innerHTML = cfg.layouts.length ? cfg.layouts.map((l, i) => {
      const apps = [...new Set(l.windows.map(w => w.app))];
      const isSaved = saved.some(x => x.name === l.name);
      return `<tr><td><input data-layout-name="${i}" value="${esc(l.name)}" maxlength="30"></td><td>${esc(machineName(l.machine))}</td>
        <td title="${esc(apps.join(', '))}">${l.windows.length} windows · ${esc(apps.slice(0, 4).join(', '))}${apps.length > 4 ? '…' : ''}</td>
        <td>${isSaved ? `<button data-layout-apply="${esc(l.name)}">Apply now</button> ` : '<span class="badge warn">not saved yet</span> '}<button class="danger" data-layout-del="${i}">Remove</button></td></tr>`;
    }).join('') : '<tr class="empty"><td colspan="4">No layouts yet.</td></tr>';
  }
  $('#layout-capture').addEventListener('click', async () => {
    const name = $('#layout-name').value.trim(), machine = $('#layout-machine').value;
    if (!name) return toast('Give the layout a name first');
    try {
      const windows = await api('GET', `machines/${encodeURIComponent(machine)}/windows`);
      if (!windows.length) return toast('No windows found (is Accessibility allowed for tabletdeck?)');
      const existing = cfg.layouts.findIndex(l => l.name.toLowerCase() === name.toLowerCase());
      const l = { name, windows };
      if (machine !== 'local') l.machine = machine;
      if (existing >= 0) cfg.layouts[existing] = l; else cfg.layouts.push(l);
      $('#layout-name').value = '';
      renderLayouts(); changed(); toast(`Captured ${windows.length} windows. Save to keep it.`);
    } catch (e) { toast(e.message); }
  });
  $('#layouts').addEventListener('input', e => {
    const i = e.target.dataset.layoutName; if (i === undefined) return;
    cfg.layouts[Number(i)].name = e.target.value; changed();
  });
  $('#layouts').addEventListener('click', async e => {
    const btn = e.target.closest('button'); if (!btn) return;
    if (btn.dataset.layoutDel !== undefined) {
      if (!armed(btn, 'Click again to remove')) return;
      cfg.layouts.splice(Number(btn.dataset.layoutDel), 1); renderLayouts(); changed();
    } else if (btn.dataset.layoutApply) {
      try { await api('POST', 'layouts/apply', { name: btn.dataset.layoutApply }); toast('Layout applied'); } catch (err) { toast(err.message); }
    }
  });

  // ---------- network ----------
  const isAuto = () => cfg.allowedNetworks == null || cfg.allowedNetworks === 'auto' || (Array.isArray(cfg.allowedNetworks) && cfg.allowedNetworks.includes('auto'));
  const currentExtra = () => [...(Array.isArray(cfg.allowedNetworks) ? cfg.allowedNetworks.filter(n => n !== 'auto') : []), ...cfg.extraNetworks];
  function renderNetwork() {
    $('#net-auto').checked = isAuto();
    $('#net-public').checked = !!cfg.allowPublic;
    $('#port').value = cfg.port; $('#agent-port').value = cfg.agentPort;
    const extra = currentExtra();
    $('#net-list').innerHTML = extra.length ? extra.map(n => `<li>${esc(n)}<button data-net="${esc(n)}" class="danger">Remove</button></li>`).join('')
      : `<li class="empty">${isAuto() ? 'None.' : 'None. Only this computer can connect.'}</li>`;
  }
  function setNetworks(auto, extra) { cfg.allowedNetworks = auto ? 'auto' : []; cfg.extraNetworks = extra; renderNetwork(); changed(); }
  $('#net-auto').addEventListener('change', e => setNetworks(e.target.checked, currentExtra()));
  $('#net-public').addEventListener('change', e => { cfg.allowPublic = e.target.checked; changed(); });
  const NET_RE = /^(\d{1,3}(\.\d{1,3}){3}(\/\d{1,2})?|[0-9a-f]*:[0-9a-f:]+(\/\d{1,3})?)$/i;
  function addNetwork() {
    const v = $('#net-new').value.trim();
    if (!NET_RE.test(v)) { $('#net-err').textContent = 'Use an address like 192.168.50.0/24 or 10.0.0.5'; return; }
    $('#net-err').textContent = ''; $('#net-new').value = '';
    const ex = currentExtra(); if (!ex.includes(v)) ex.push(v);
    setNetworks(isAuto(), ex);
  }
  $('#net-add').addEventListener('click', addNetwork);
  $('#net-new').addEventListener('keydown', e => { if (e.key === 'Enter') addNetwork(); });
  $('#net-list').addEventListener('click', e => {
    const n = e.target.closest('button')?.dataset.net; if (!n) return;
    setNetworks(isAuto(), currentExtra().filter(x => x !== n));
  });
  $('#port').addEventListener('input', e => { cfg.port = Number(e.target.value); changed(); });
  $('#agent-port').addEventListener('input', e => { cfg.agentPort = Number(e.target.value); changed(); });

  // ---------- security / general ----------
  function renderSecurity() {
    $('#allow-shell').checked = !!cfg.localAgent.allowShell;
    $('#allow-scripts').checked = !!cfg.localAgent.allowScripts;
    $('#allow-docker').checked = !!cfg.localAgent.allowDocker;
    $('#allow-mirror').checked = !!cfg.localAgent.allowMirror;
    $('#scripts-dir').value = cfg.localAgent.scriptsDir || '';
  }
  $('#allow-shell').addEventListener('change', e => { cfg.localAgent.allowShell = e.target.checked; renderInspector(); changed(); });
  $('#allow-scripts').addEventListener('change', e => { cfg.localAgent.allowScripts = e.target.checked; renderInspector(); changed(); });
  $('#allow-docker').addEventListener('change', e => { if (e.target.checked) cfg.localAgent.allowDocker = true; else delete cfg.localAgent.allowDocker; renderInspector(); changed(); });
  $('#allow-mirror').addEventListener('change', e => { if (e.target.checked) cfg.localAgent.allowMirror = true; else delete cfg.localAgent.allowMirror; renderInspector(); changed(); });
  $('#scripts-dir').addEventListener('input', e => { const v = e.target.value.trim(); if (v) cfg.localAgent.scriptsDir = v; else delete cfg.localAgent.scriptsDir; changed(); });

  function renderGeneral() {
    $('#g-title').value = cfg.title || '';
    $('#g-layout').value = cfg.layout || 'split';
    $('#p-saver').value = cfg.panel.screensaver || 'clock';
    $('#p-idle').value = Math.round((cfg.panel.idleSec || 300) / 60);
    $('#g-autopages').checked = !!cfg.autoPages;
    renderCalendarFrom();
  }
  function renderCalendarFrom() {
    const opts = [['', 'Automatic (this Mac, or the first Mac connected)']];
    for (const m of machines) if (m.os === 'darwin' || m.name === cfg.calendarMachine) opts.push([m.local ? 'local' : m.name, m.local ? 'This Mac' : m.name + (m.online ? '' : ' (offline)')]);
    $('#g-calendar').innerHTML = opts.map(([v, l]) => `<option value="${esc(v)}"${v === (cfg.calendarMachine || '') ? ' selected' : ''}>${esc(l)}</option>`).join('');
  }
  $('#g-calendar').addEventListener('change', e => { if (e.target.value) cfg.calendarMachine = e.target.value; else delete cfg.calendarMachine; changed(); });
  $('#p-saver').addEventListener('change', e => { if (e.target.value === 'clock') delete cfg.panel.screensaver; else cfg.panel.screensaver = e.target.value; changed(); });
  $('#p-idle').addEventListener('input', e => { const m = Number(e.target.value); if (m > 0 && m !== 5) cfg.panel.idleSec = m * 60; else delete cfg.panel.idleSec; changed(); });
  $('#g-autopages').addEventListener('change', e => { if (e.target.checked) cfg.autoPages = true; else delete cfg.autoPages; changed(); });
  $('#g-title').addEventListener('input', e => { cfg.title = e.target.value; changed(); });
  $('#g-layout').addEventListener('change', e => { cfg.layout = e.target.value; changed(); });

  // ---------- status: devices, machines, hub facts ----------
  let deviceCount = -1;
  async function refreshStatus() {
    let s;
    try { s = await api('GET', 'status'); $('#hub-dot').classList.add('on'); }
    catch { $('#hub-dot').classList.remove('on'); return; }
    $('#title').textContent = s.title;
    $('#networks').textContent = s.networks;
    $('#net-auto-list').textContent = 'Allowed right now: ' + s.networks;
    $('#addresses').textContent = (s.addresses || []).map(a => `http://${a}:${s.port}`).join('  ·  ') || '–';
    $('#fingerprint').textContent = s.fingerprint;

    const devices = s.devices || [];
    $('#devices').innerHTML = devices.length ? devices.map(d => `<tr>
      <td>${esc(d.name)}</td><td>${when(d.created)}</td><td>${when(d.lastSeen)}${d.lastIp ? ' · ' + esc(d.lastIp) : ''}</td>
      <td><button class="danger" data-device="${esc(d.id)}">Remove</button></td></tr>`).join('')
      : '<tr class="empty"><td colspan="4">No devices paired yet.</td></tr>';
    if (deviceCount >= 0 && devices.length > deviceCount && !$('#pairing').hidden) {
      stopPairing(); toast(`Paired ${devices[devices.length - 1].name}`);
    }
    deviceCount = devices.length;

    const agents = s.agents || [];
    $('#agents').innerHTML = `<tr><td>${osIcon(s.localOS)}${esc(s.local)} <span class="muted">(this ${hereName()})</span></td><td class="status-on">online</td><td>–</td><td></td></tr>` +
      agents.map(a => `<tr><td>${osIcon(a.os)}${esc(a.name)}</td>
        <td class="${a.online ? 'status-on' : 'status-off'}">${a.online ? 'online' : 'offline'}</td><td>${when(a.created)}</td>
        <td><button class="danger" data-agent="${esc(a.id)}">Remove</button></td></tr>`).join('');

    try { machines = await api('GET', 'machines'); } catch {}
    if (cfg && document.activeElement !== $('#g-calendar')) renderCalendarFrom();
  }

  let countdownTimer;
  async function startPairing() {
    showTab('devices');
    try {
      const p = await api('POST', 'pair', {});
      $('#qr').src = p.qr; $('#pin').textContent = p.pin; $('#manual-url').textContent = p.manualUrl;
      $('#pairing').hidden = false;
      const end = new Date(p.expires).getTime();
      clearInterval(countdownTimer);
      const tick = () => {
        const left = Math.max(0, Math.round((end - Date.now()) / 1000));
        $('#countdown').textContent = `${Math.floor(left / 60)}:${String(left % 60).padStart(2, '0')}`;
        if (!left) stopPairing();
      };
      tick(); countdownTimer = setInterval(tick, 1000);
    } catch (e) { toast(e.message); }
  }
  function stopPairing() { clearInterval(countdownTimer); $('#pairing').hidden = true; $('#qr').removeAttribute('src'); }
  $('#pair-btn').addEventListener('click', startPairing);
  $('#pair-cancel').addEventListener('click', async () => { stopPairing(); try { await api('POST', 'pair/cancel', {}); } catch {} });

  $('#enroll-btn').addEventListener('click', async () => {
    try {
      const e = await api('POST', 'enroll', {});
      $('#enroll-cmd').textContent = e.command; $('#enroll').hidden = false;
      $('#enroll-copy').onclick = async () => {
        try { await navigator.clipboard.writeText(e.command); toast('Command copied'); } catch { toast('Select the text and copy it'); }
      };
    } catch (err) { toast(err.message); }
  });

  document.addEventListener('click', async e => {
    const btn = e.target.closest('[data-device],[data-agent]'); if (!btn) return;
    if (!armed(btn, 'Click again to remove')) return;
    try {
      await api('DELETE', btn.dataset.device ? `devices/${btn.dataset.device}` : `agents/${btn.dataset.agent}`);
      refreshStatus();
    } catch (err) { toast(err.message); }
  });

  // The menu bar's "Pair a Device…" opens /admin/#pair.
  function pairFromHash() {
    if (location.hash === '#pair') { history.replaceState(null, '', location.pathname); startPairing(); }
  }
  window.addEventListener('hashchange', pairFromHash);

  // ---------- start ----------
  (async () => {
    let tab = 'deck';
    try { tab = localStorage.getItem('td-admin-tab') || 'deck'; } catch {}
    await refreshStatus();
    try { catalog = await api('GET', 'integrations/catalog'); } catch {}
    await Promise.all([refreshVars(), refreshIntStatus(), refreshAlerts()]);
    try { await loadConfig(); } catch (e) { toast(`Could not load the config: ${e.message}`); }
    showTab(tab);
    pairFromHash();
    setInterval(refreshStatus, 3000);
    setInterval(() => { refreshVars(); refreshIntStatus(); refreshAlerts(); }, 4000);
    // Pick up hand edits of hub.json while nothing is being edited here.
    setInterval(async () => {
      if (dirty()) return;
      try {
        const c = await api('GET', 'config');
        if (JSON.stringify(normalize(c)) !== savedJSON) { adopt(c); renderAll(); }
      } catch {}
    }, 10000);
  })();
})();
