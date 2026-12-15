'use strict';
(() => {
  const $ = s => document.querySelector(s);
  const store = {
    get(k) { try { return localStorage.getItem(k); } catch { return null; } },
    set(k, v) { try { localStorage.setItem(k, v); } catch {} },
    del(k) { try { localStorage.removeItem(k); } catch {} },
  };
  const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  // The Dashboard's layout and edit state (see "Dashboard board" below). Declared first: the view
  // code at start-up already looks at it.
  const board = { layout: null, saved: null, others: false, values: {}, editing: false };

  let token = store.get('td-token');
  let config = null, machines = [], stats = {}, displays = [];
  const fronts = {}; // the app in front on each machine, kept while its stats are dropped
  let page = Number(store.get('td-page') || 0);
  let selected = store.get('td-machine') || 'local';
  let target = store.get('td-target') || '';

  // ---------- pairing ----------
  // QR codes open /pair#s=<secret>. The secret stays in the fragment, never in a request line.
  const pairSecret = new URLSearchParams(location.hash.slice(1)).get('s');
  if (pairSecret) history.replaceState(null, '', '/');

  function guessName() {
    const ua = navigator.userAgent;
    const m = /Android[^;]*;\s*([^;)]+?)(?:\sBuild|\))/.exec(ua);
    if (m && m[1] && !/^(K|wv)$/.test(m[1].trim())) return m[1].trim();
    if (/iPad/.test(ua)) return 'iPad';
    if (/iPhone/.test(ua)) return 'iPhone';
    if (/Android/.test(ua)) return 'Android device';
    return 'Browser';
  }

  // A Home Screen web app (iPhone/iPad "Add to Home Screen", or an installed PWA).
  const homeScreenApp = navigator.standalone === true ||
    matchMedia('(display-mode: standalone), (display-mode: fullscreen)').matches;

  function showPair(msg = '') {
    $('#pair').hidden = false;
    $('#pair-err').textContent = msg;
    $('#pair-name').value ||= guessName();
    const viaQR = !!pairSecret;
    $('#pair-pin').hidden = viaQR;
    $('#pair-text').innerHTML = viaQR
      ? 'Name this device, then tap Connect.'
      : homeScreenApp
        // The camera opens a QR link in Safari, not in this app, so only the PIN works here.
        ? 'On the computer, open the admin page and click <b>Pair a device</b>, then enter the 6-digit PIN here.'
        : 'On the computer, open the admin page and click <b>Pair a device</b>. Scan the QR code, or enter the 6-digit PIN here.';
  }

  $('#pair-form').addEventListener('submit', async e => {
    e.preventDefault();
    const pin = $('#pair-pin').value.replace(/\D/g, '');
    if (!pairSecret && pin.length !== 6) { $('#pair-err').textContent = 'Enter the 6-digit PIN'; return; }
    $('#pair-go').disabled = true;
    try {
      const r = await fetch('/api/pair', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ secret: pairSecret || '', pin: pairSecret ? '' : pin, name: $('#pair-name').value.trim() }),
      });
      const body = await r.json().catch(() => ({}));
      if (!r.ok) { $('#pair-err').textContent = body.error || 'Pairing failed'; return; }
      token = body.token; store.set('td-token', token); store.del('td-token-seq'); store.del('td-dash-asked');
      $('#pair').hidden = true;
      connect();
    } catch { $('#pair-err').textContent = "Can't reach the computer"; }
    finally { $('#pair-go').disabled = false; }
  });

  // ---------- WebSocket ----------
  let ws = null, retry = 0, seq = 0, pageBuild = null;
  const pending = new Map();

  // Reconnects on its own: quickly at first, then every 5 s at most (it's the local network,
  // and the hub is usually back within seconds of a restart).
  let lastMsg = 0, retryTimer = null;
  function connect() {
    // Another tab on this device may have received a newer token.
    token = store.get('td-token') || token;
    if (!token) return showPair();
    clearTimeout(retryTimer); retryTimer = null;
    const sent = token;
    const sock = new WebSocket(`${location.protocol === 'https:' ? 'wss' : 'ws'}://${location.host}/ws`);
    ws = sock;
    sock.onopen = () => { lastMsg = Date.now(); sock.send(JSON.stringify({ type: 'auth', data: { token: sent } })); };
    sock.onmessage = e => { if (sock !== ws) return; lastMsg = Date.now(); try { onMessage(JSON.parse(e.data)); } catch (err) { console.error(err); } };
    sock.onclose = e => {
      if (sock !== ws) return; // an old socket we already replaced
      lost();
      if (e.code === 4001) {
        // The token changes on every connection; another tab may already have a newer one.
        const saved = store.get('td-token');
        if (e.reason !== 'expired' && saved && saved !== sent) { token = saved; retryTimer = setTimeout(connect, 250); return; }
        // This tab's own newest token may still work even if the saved one doesn't.
        if (e.reason !== 'expired' && token && token !== sent) { store.set('td-token', token); retryTimer = setTimeout(connect, 250); return; }
        store.del('td-token'); store.del('td-token-seq'); token = null;
        showPair(e.reason === 'expired'
          ? "This device wasn't used for 30 days, so it was unpaired. Pair it again."
          : 'This device is no longer paired. Pair it again.');
        return;
      }
      retry = Math.min(retry + 1, 6);
      retryTimer = setTimeout(connect, Math.min(5000, 250 * 2 ** retry));
    };
  }
  function lost() {
    $('#conn').classList.remove('on');
    for (const p of pending.values()) p.reject(new Error('connection lost'));
    pending.clear();
  }
  // A connection can die without closing (the tablet's Wi-Fi slept, the Mac woke from sleep).
  // The hub sends stats every 2 s, so 15 s of silence means it's gone: drop it and dial again.
  function reconnectNow() {
    if (!token) return;
    const old = ws;
    if (old && old.readyState <= 1) { ws = null; try { old.close(); } catch {} lost(); }
    retry = 0;
    connect();
  }
  setInterval(() => {
    if (ws?.readyState === 1 && Date.now() - lastMsg > 15000) reconnectNow();
  }, 5000);
  // Waking the screen or getting the network back: try at once instead of waiting for the timer.
  // After Wi-Fi sleep the socket often still says open but is dead; the hub sends stats every
  // 2 s, so more than 5 s of silence on wake means it's gone (#46).
  const wakeUp = () => {
    if (document.hidden) return;
    const silent = ws?.readyState === 1 && Date.now() - lastMsg > 5000; // open but dead; a socket still opening is left alone
    if (!ws || ws.readyState > 1 || retryTimer || silent) reconnectNow();
  };
  document.addEventListener('visibilitychange', wakeUp);
  window.addEventListener('online', wakeUp);
  window.addEventListener('pageshow', wakeUp);

  function request(type, machine, data) {
    return new Promise((resolve, reject) => {
      if (!ws || ws.readyState !== 1) return reject(new Error('not connected'));
      const id = `r${++seq}`;
      pending.set(id, { resolve, reject });
      ws.send(JSON.stringify({ type, id, machine, data }));
      setTimeout(() => { if (pending.delete(id)) reject(new Error('no answer')); }, 35000);
    });
  }

  // Tokens are numbered, so with several tabs open the newest one is the one kept. The hub is
  // told a few seconds later, once the browser has written it to disk: from then on the token
  // before it stops working.
  let ackTimer = null;
  function saveToken(t, seq) {
    if (!t) return;
    token = t;
    if (seq && seq < Number(store.get('td-token-seq') || 0) && store.get('td-token')) return; // a tab has a newer one
    store.set('td-token', t);
    if (seq) store.set('td-token-seq', String(seq));
    const sock = ws;
    clearTimeout(ackTimer);
    ackTimer = setTimeout(() => {
      if (sock === ws && sock.readyState === WebSocket.OPEN && store.get('td-token') === t) {
        try { sock.send(JSON.stringify({ type: 'tokenSaved', data: { token: t } })); } catch {}
      }
    }, 5000);
  }

  function onMessage(m) {
    switch (m.type) {
      case 'token': // the hub sends a new token now and then while connected
        saveToken(m.data?.token, m.data?.seq);
        break;
      case 'ready':
        // A new token on every connection. Once it's saved, the one before stops working.
        saveToken(m.data?.token, m.data?.seq);
        retry = 0; $('#conn').classList.add('on');
        // The hub was updated while this page stayed open: load the new version.
        if (m.data?.build) { if (pageBuild && pageBuild !== m.data.build) return location.reload(); pageBuild = m.data.build; }
        board.saved = m.data?.dashboard || null; board.others = !!m.data?.otherDashboards;
        if (!board.editing) { board.layout = board.saved || defaultLayout(); renderBoard(); }
        maybeAskCopy();
        break;
      case 'dashboard': // saved in another tab of this tablet
        board.saved = m.data;
        if (!board.editing) { board.layout = m.data; renderBoard(); }
        break;
      case 'values':
        board.values = m.data || {}; renderBoard();
        break;
      case 'config':
        config = m.data;
        document.title = config.title; $('#title').textContent = config.title;
        // Follow the hub's default view when it changes; a view tapped on this tablet wins until then.
        const seen = store.get('td-layout');
        if (!store.get('td-view')) setView(config.layout);
        else if (seen && config.layout && seen !== config.layout) { store.set('td-view', config.layout); setView(config.layout); }
        if (config.layout) store.set('td-layout', config.layout);
        renderPages(); renderGrid(); renderDash(); renderBoard(); wake();
        break;
      case 'machines':
        machines = m.data || [];
        if (!machines.some(x => x.id === selected)) selected = 'local';
        // An offline machine's last numbers aren't shown as if they were live (#45).
        for (const x of machines) if (!x.online) delete stats[x.id];
        // Only the offline marks change: rebuilding the grid would reset a confirm button that's
        // waiting for its second tap, and reload the app icons (#49).
        renderMachines(); markOffline(); renderDash(); renderBoard(); loadDisplays();
        break;
      case 'stats': {
        // The app in front is remembered apart from the stats, which are dropped while a machine
        // is offline: its first stats after reconnecting aren't an app change.
        const prevFront = fronts[m.machine];
        fronts[m.machine] = m.data.front;
        stats[m.machine] = m.data;
        if (m.machine === selected || $('#main').classList.contains('dash-only')) renderDash();
        if (isHome()) renderBoard();
        if (m.data.front && m.data.front !== prevFront) autoPage(m.machine, m.data.front);
        break;
      }
      case 'alert':
        showAlert(m.data);
        break;
      case 'states':
        states = m.data || {}; applyStates();
        break;
      case 'result': {
        const p = pending.get(m.id); if (!p) return;
        pending.delete(m.id);
        m.error ? p.reject(new Error(m.error)) : p.resolve(m.data);
        break;
      }
    }
  }

  // ---------- views ----------
  const VIEW_CLASS = { home: 'home-only', split: 'split', dash: 'dash-only', deck: 'deck-only' };
  function setView(v) {
    if (!VIEW_CLASS[v]) v = 'split';
    if (v !== 'home' && board.editing) endEdit(false); // leaving cancels editing
    $('#main').className = VIEW_CLASS[v];
    $('#board-edit-btn').hidden = v !== 'home';
    document.querySelectorAll('#views button').forEach(b => b.classList.toggle('active', b.dataset.view === v));
    if (v === 'home') setTimeout(() => { renderBoard(); renderHome(); loadHome(); maybeAskCopy(); }); // after the home code below has loaded
    else setTimeout(() => renderDash());
  }
  $('#views').addEventListener('click', e => {
    const v = e.target.closest('button')?.dataset.view;
    if (v) { setView(v); store.set('td-view', v); }
  });
  setView(store.get('td-view') || 'split');
  // iPhone Safari has no full screen for web pages (iPad has the webkit- one). There the only way
  // is a Home Screen web app, which opens without Safari's bars, so the button explains that. A
  // Home Screen app keeps its own storage, so it asks for a new pairing the first time.
  const docEl = document.documentElement;
  const canFullscreen = !!(docEl.requestFullscreen || docEl.webkitRequestFullscreen);
  if (homeScreenApp && !canFullscreen) $('#fullscreen').hidden = true;
  $('#fullscreen').addEventListener('click', () => {
    if (document.fullscreenElement || document.webkitFullscreenElement) {
      const p = (document.exitFullscreen || document.webkitExitFullscreen).call(document);
      p?.catch?.(() => {});
    } else if (canFullscreen) {
      const p = (docEl.requestFullscreen || docEl.webkitRequestFullscreen).call(docEl);
      p?.catch?.(() => {});
    } else {
      toast(/iPhone|iPod/.test(navigator.userAgent)
        ? 'For full screen on iPhone: tap Share, then Add to Home Screen, and open TabletDeck from there. Pair it once more with the PIN.'
        : "This browser can't go full screen. Add TabletDeck to the home screen from its menu instead.", 9000);
    }
  });

  // ---------- machines ----------
  // A small mark for the system a computer runs, next to its name.
  const OS_ICON = {
    darwin: '<path d="M16.4 12.7c0-2.3 1.9-3.4 2-3.5-1.1-1.6-2.8-1.8-3.4-1.8-1.4-.1-2.8.9-3.5.9-.7 0-1.8-.8-3-.8-1.5 0-3 .9-3.8 2.3-1.6 2.8-.4 7 1.2 9.3.8 1.1 1.7 2.4 2.9 2.3 1.2 0 1.6-.7 3-.7s1.8.7 3 .7c1.3 0 2.1-1.1 2.8-2.3.9-1.3 1.3-2.6 1.3-2.6s-2.5-1-2.5-3.8zM14.1 5.8c.6-.8 1.1-1.8 1-2.8-.9 0-2 .6-2.6 1.4-.6.7-1.1 1.7-1 2.7 1 .1 2-.5 2.6-1.3z"/>',
    windows: '<path d="M3 5.6 10.4 4.6v7.1H3zM11.4 4.4 21 3v8.7h-9.6zM3 12.7h7.4v7.1L3 18.8zM11.4 12.7H21V21l-9.6-1.4z"/>',
    linux: '<path d="M12 2.5c-2.2 0-3.6 1.8-3.6 4.3 0 1.4-.4 2.3-1.3 3.6-1.2 1.7-2.4 3.9-2.4 6 0 .9.3 1.6.8 2.1-.5.4-1.5.8-1.5 1.6 0 .9 1.4 1 3 1.4 1.1.3 1.8.9 2.6.9.8 0 1.2-.5 2.4-.5s1.6.5 2.4.5c.8 0 1.5-.6 2.6-.9 1.6-.4 3-.5 3-1.4 0-.8-1-1.2-1.5-1.6.5-.5.8-1.2.8-2.1 0-2.1-1.2-4.3-2.4-6-.9-1.3-1.3-2.2-1.3-3.6 0-2.5-1.4-4.3-3.6-4.3z"/><ellipse cx="12" cy="15" rx="3.1" ry="4.3" fill="var(--bg, #000)" opacity=".55"/><circle cx="10.6" cy="6.6" r=".9" fill="var(--bg, #000)"/><circle cx="13.4" cy="6.6" r=".9" fill="var(--bg, #000)"/>',
  };
  const osIcon = os => OS_ICON[os] ? `<svg class="os" viewBox="0 0 24 24" fill="currentColor" aria-label="${({ darwin: 'macOS', windows: 'Windows', linux: 'Linux' })[os]}" role="img">${OS_ICON[os]}</svg>` : '';
  function renderMachines() {
    const nav = $('#machines');
    nav.hidden = machines.length < 2;
    nav.innerHTML = machines.map(m =>
      `<button data-id="${esc(m.id)}" class="${m.id === selected ? 'active' : ''}"><i class="${m.online ? 'on' : ''}"></i>${osIcon(m.os)}${esc(m.name)}</button>`).join('');
  }
  function selectMachine(id) {
    if (!id) return;
    selected = id; store.set('td-machine', id);
    target = ''; store.set('td-target', '');
    renderMachines(); renderDash(); loadDisplays();
    // On the Dashboard, show the new machine's music at once: first the hub's last reading of it,
    // then a fresh one.
    if (isHome()) loadHome(true);
  }
  $('#machines').addEventListener('click', e => selectMachine(e.target.closest('button')?.dataset.id));
  const online = id => machines.find(m => m.id === id)?.online ?? id === 'local';

  // ---------- icons ----------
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

  // ---------- deck ----------
  // Hidden pages are folders: not in the page bar, opened by a "Go to page" button, with a Back pill.
  const pageHistory = [];
  let autoFrom = null; // page we were on before an automatic switch
  function setPage(i, { push = true, auto = false } = {}) {
    if (i === page || i < 0 || i >= config.pages.length) return;
    if (push) pageHistory.push(page);
    if (pageHistory.length > 20) pageHistory.shift();
    if (!auto) autoFrom = null;
    page = i; store.set('td-page', page); renderPages(); renderGrid();
  }
  function renderPages() {
    if (!config) return;
    if (page >= config.pages.length) page = 0;
    const back = config.pages[page]?.hidden ? '<button data-back="1" class="back">← Back</button>' : '';
    $('#pages').innerHTML = back + config.pages.map((p, i) => p.hidden ? '' :
      `<button data-i="${i}" class="${i === page ? 'active' : ''}">${esc(p.name)}</button>`).join('');
  }
  $('#pages').addEventListener('click', e => {
    const btn = e.target.closest('button'); if (!btn) return;
    if (btn.dataset.back) return goBack();
    if (btn.dataset.i !== undefined) setPage(Number(btn.dataset.i));
  });
  function goBack() {
    let i = pageHistory.pop();
    while (i !== undefined && i >= config.pages.length) i = pageHistory.pop();
    if (i === undefined) i = config.pages.findIndex(p => !p.hidden);
    setPage(i, { push: false });
  }

  // Automatic page switching: show the page whose apps include the one in front.
  function autoPage(machine, front) {
    if (!config?.autoPages || !front) return;
    const f = front.toLowerCase();
    const i = config.pages.findIndex(p => p.machine === machine && (p.apps || []).some(a => a.toLowerCase() === f));
    if (i >= 0 && i !== page) {
      if (autoFrom === null) autoFrom = page;
      setPage(i, { push: false, auto: true });
    } else if (i < 0 && autoFrom !== null && config.pages[page]?.machine === machine) {
      const back = autoFrom; autoFrom = null;
      setPage(back, { push: false, auto: true });
    }
  }

  function renderGrid() {
    if (!config) return;
    const p = config.pages[page]; if (!p) return;
    const grid = $('#grid');
    grid.style.gridTemplateColumns = `repeat(${p.columns}, minmax(0, 1fr))`;
    grid.innerHTML = '';
    for (const b of p.buttons || []) grid.append(buildButton(b));
    applyStates();
  }

  // One deck button, with its gestures. The Dashboard's button widgets use it too.
  function buildButton(b) {
    const el = document.createElement('button');
    el.className = 'btn'; el.dataset.id = b.id;
    if (!online(b.machine)) el.classList.add('offline');
    if (b.toggle) el.dataset.toggle = b.toggle;
    if (b.color) el.style.setProperty('--c', b.color);
    const ic = document.createElement('span'); ic.className = 'ic';
    if (b.appIcon) {
      ic.classList.add('img');
      const img = new Image(); img.alt = ''; img.src = `/api/icon/${encodeURIComponent(b.id)}`;
      img.onerror = () => { ic.classList.remove('img'); ic.innerHTML = svg('bolt'); };
      ic.append(img);
    } else ic.innerHTML = svg(b.icon);
    const lbl = document.createElement('span'); lbl.className = 'lbl'; lbl.textContent = b.label;
    el.append(ic, lbl);
    bindGestures(el, b);
    return el;
  }
  // A button anywhere in the deck, by id.
  const findButton = id => { for (const p of config?.pages || []) { const b = (p.buttons || []).find(x => x.id === id); if (b) return b; } return null; };

  function markOffline() {
    document.querySelectorAll('#grid .btn, #home .btn').forEach(el => {
      const b = findButton(el.dataset.id);
      if (!b) return;
      const off = !online(b.machine);
      // An app icon that failed to load while its machine was away is fetched again when it's back.
      if (!off && el.classList.contains('offline') && b.appIcon && !el.querySelector('.ic img')) {
        const ic = el.querySelector('.ic'); ic.classList.add('img'); ic.innerHTML = '';
        const img = new Image(); img.alt = ''; img.src = `/api/icon/${encodeURIComponent(b.id)}?r=${Date.now()}`;
        img.onerror = () => { ic.classList.remove('img'); ic.innerHTML = svg('bolt'); };
        ic.append(img);
      }
      el.classList.toggle('offline', off);
    });
  }

  // Tap, double tap and hold. Double-tap detection waits briefly, so only buttons that
  // have a double-tap action pay that delay.
  const HOLD_MS = 550, DOUBLE_MS = 260;
  function bindGestures(el, b) {
    let holdTimer = null, held = false, lastTap = 0, tapTimer = null;
    el.addEventListener('contextmenu', e => e.preventDefault());
    el.addEventListener('pointerdown', () => {
      held = false;
      if (b.hold) holdTimer = setTimeout(() => { held = true; el.classList.add('pressed'); press(el, b, 'hold'); }, HOLD_MS);
    });
    const cancelHold = () => { clearTimeout(holdTimer); holdTimer = null; el.classList.remove('pressed'); };
    el.addEventListener('pointerleave', cancelHold);
    el.addEventListener('pointercancel', cancelHold);
    el.addEventListener('pointerup', () => {
      cancelHold();
      if (held) return;
      if (!b.double) return press(el, b, 'tap');
      const now = Date.now();
      if (now - lastTap < DOUBLE_MS) { clearTimeout(tapTimer); lastTap = 0; press(el, b, 'double'); return; }
      lastTap = now;
      tapTimer = setTimeout(() => press(el, b, 'tap'), DOUBLE_MS);
    });
  }

  async function press(el, b, gesture = 'tap') {
    if (gesture === 'tap' && b.confirm && !el.classList.contains('arming')) {
      el.classList.add('arming');
      // One timer per button: an older one mustn't end a newer arming early (#50).
      clearTimeout(el._armT);
      el._armT = setTimeout(() => el.classList.remove('arming'), 2500);
      return;
    }
    clearTimeout(el._armT);
    el.classList.remove('arming', 'ok', 'fail');
    navigator.vibrate?.(gesture === 'hold' ? 30 : 12);
    // The screen picker belongs to the selected machine, so it only applies to its buttons.
    const display = gesture === 'tap' && b.appIcon && target && b.machine === selected ? target : '';
    try {
      const res = await request('press', b.machine, { button: b.id, display, gesture });
      flash(el, 'ok');
      if (res?.page) goToPage(res.page);
      if (res?.mirror) startMirror(res.mirror.machine, res.mirror.browser ? { browser: true, url: res.mirror.url } : { app: res.mirror.app }, res.mirror.audio);
    } catch (e) { flash(el, 'fail'); toast(`${b.label}: ${e.message}`); }
  }

  function goToPage(name) {
    if (name === '<back>') return goBack();
    const i = config.pages.findIndex(p => p.name.toLowerCase() === String(name).toLowerCase());
    if (i < 0) return toast(`No page called ${name}`);
    setPage(i);
  }

  function flash(el, cls) { el.classList.add(cls); setTimeout(() => el.classList.remove(cls), 1200); }

  // Live looks computed on the hub from variables (labels like "CPU {local.cpu}%",
  // state rules, mute/mic toggles).
  let states = {};
  function applyStates() {
    document.querySelectorAll('#grid .btn, #home .btn').forEach(el => {
      const st = states[el.dataset.id]; if (!st) return;
      const b = findButton(el.dataset.id); if (!b) return;
      el.querySelector('.lbl').textContent = st.label ?? b.label;
      if (st.color) el.style.setProperty('--c', st.color); else el.style.removeProperty('--c');
      if (!b.appIcon && st.icon && el.dataset.icon !== st.icon) { el.dataset.icon = st.icon; el.querySelector('.ic').innerHTML = svg(st.icon); }
      el.classList.toggle('on', !!st.on);
    });
  }

  // ---------- screens ----------
  async function loadDisplays() {
    try { displays = (await request('displays', selected)) || []; } catch { displays = []; }
    if (target && !displays.some(d => d.id === target)) target = '';
    renderScreens();
  }
  function renderScreens() {
    $('#screens').hidden = displays.length < 2;
    $('#screens-list').innerHTML = [{ id: '', label: 'Default' }, ...displays].map(d =>
      `<button data-id="${esc(d.id)}" class="${d.id === target ? 'active' : ''}">${esc(d.label)}</button>`).join('');
    $('#move-front').disabled = !target;
  }
  $('#screens-list').addEventListener('click', e => {
    const btn = e.target.closest('button'); if (!btn) return;
    target = btn.dataset.id; store.set('td-target', target); renderScreens();
  });
  $('#move-front').addEventListener('click', async () => {
    if (!target) return;
    navigator.vibrate?.(12);
    try { await request('moveWindow', selected, { display: target }); toast('Moved'); }
    catch (e) { toast(e.message); }
  });
  setInterval(() => { if (ws?.readyState === 1) loadDisplays(); }, 30000);

  // ---------- dashboard ----------
  const fmtBytes = (n, per = '') => {
    if (!Number.isFinite(n)) return '–';
    const u = ['B', 'KB', 'MB', 'GB', 'TB']; let i = 0;
    while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
    return `${n.toFixed(n < 10 && i ? 1 : 0)} ${u[i]}${per}`;
  };
  const fmtUptime = s => { const d = Math.floor(s / 86400), h = Math.floor(s % 86400 / 3600), m = Math.floor(s % 3600 / 60); return d ? `${d}d ${h}h` : `${h}h ${m}m`; };
  const pct = n => Number.isFinite(n) ? Math.round(n) : '–';
  const level = p => p >= 90 ? 'bad' : p >= 75 ? 'warn' : '';
  const meter = (p, cls) => `<div class="meter"><i class="${cls ?? level(p)}" data-w="${Math.max(0, Math.min(100, p || 0))}"></i></div>`;
  function spark(series, max) {
    const all = series.flat();
    const m = max || Math.max(1, ...all);
    return `<svg class="spark" viewBox="0 0 100 40" preserveAspectRatio="none">${series.map((s, k) => {
      if (!s || s.length < 2) return '';
      const d = 'M' + s.map((v, i) => `${(i / (s.length - 1) * 100).toFixed(2)} ${(40 - (v / m) * 38).toFixed(2)}`).join(' L');
      return (k === 0 ? `<path class="area" d="${d} L100 40 L0 40 Z"/>` : '') + `<path class="line ${k ? 'alt' : ''}" d="${d}"/>`;
    }).join('')}</svg>`;
  }

  const WIDGETS = {
    clock: s => {
      const d = new Date();
      return { cls: 'clock', html: `<h3>${esc(s.host)}</h3>
        <div class="big">${d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}</div>
        <div class="sub">${d.toLocaleDateString([], { weekday: 'long', day: 'numeric', month: 'long' })}</div>
        <div class="sub">Up ${fmtUptime(s.uptime)}${s.load ? ' · load ' + s.load.map(n => n.toFixed(1)).join(' ') : ''}</div>` };
    },
    cpu: s => ({ html: `<h3>CPU</h3><div class="big">${pct(s.cpu.percent)}<small>%</small></div>
      <div class="sub">${s.cpu.cores || ''} cores</div>${spark([s.history?.cpu || []], 100)}` }),
    memory: s => ({ html: `<h3>Memory</h3><div class="big">${pct(s.mem.percent)}<small>%</small></div>
      <div class="sub">${fmtBytes(s.mem.used)} of ${fmtBytes(s.mem.total)}</div>${meter(s.mem.percent)}` }),
    disk: s => ({ html: `<h3>Disk</h3><div class="big">${fmtBytes(s.disk.free)}<small>free</small></div>
      <div class="sub">${pct(s.disk.percent)}% used of ${fmtBytes(s.disk.total)}</div>${meter(s.disk.percent)}` }),
    network: s => ({ cls: 'wide', html: `<h3>Network · ${esc(s.net.iface)}</h3>
      <div class="legend"><span class="in">Down <b>${fmtBytes(s.net.rx, '/s')}</b></span><span class="out">Up <b>${fmtBytes(s.net.tx, '/s')}</b></span></div>
      ${spark([s.history?.netIn || [], s.history?.netOut || []])}` }),
    battery: s => s.battery ? ({ html: `<h3>Battery</h3><div class="big">${s.battery.percent}<small>%</small></div>
      <div class="sub">${esc(s.battery.state)}${s.battery.ac ? ' · on power' : ''}</div>${meter(s.battery.percent, s.battery.percent <= 15 ? 'bad' : s.battery.percent <= 30 ? 'warn' : '')}` }) : null,
    volume: s => s.volume ? ({ html: `<h3>Audio</h3>
      <div class="vol-row">Output <b>${s.volume.muted ? '<span class="pill bad">muted</span>' : s.volume.output + '%'}</b></div>
      <div class="vol-row">Mic <b>${s.volume.input === 0 ? '<span class="pill bad">muted</span>' : s.volume.input + '%'}</b></div>` }) : null,
    top: s => s.top?.length ? ({ cls: 'wide', html: `<h3>Top processes</h3><ul class="procs">
      <li class="sub"><span>Name</span><span>CPU</span><span>Mem</span></li>
      ${s.top.slice(0, 5).map(p => `<li><span>${esc(p.name)}</span><span>${p.cpu.toFixed(0)}%</span><span>${p.mem.toFixed(1)}%</span></li>`).join('')}</ul>` }) : null,
  };

  // Monitoring: every machine at once (this computer first, then the agents), one compact panel
  // each so they fit on one screen. In Split, where space is short, the machine picked in the top
  // bar gets the detailed cards.
  const OS_NAME = { darwin: 'macOS', windows: 'Windows', linux: 'Linux' };
  function machinePanel(m, s) {
    const on = m.online ?? true;
    const head = `<header class="mon-head"><i class="${on ? 'on' : ''}"></i>${osIcon(m.os)}<b>${esc(m.name || m.id)}</b><span>${esc([OS_NAME[m.os] || m.os, s && on ? 'up ' + fmtUptime(s.uptime) : on ? 'waiting for data' : 'offline'].filter(Boolean).join(' · '))}</span></header>`;
    if (!s || !on) return head;
    const row = (label, value, p, cls) => `<div class="mp-row"><span>${label}</span><b>${value}</b></div>${p == null ? '' : meter(p, cls)}`;
    return head + `
      <div class="mp-cpu"><div><span class="cap">CPU</span><div class="big">${pct(s.cpu.percent)}<small>%</small></div><div class="sub">${s.cpu.cores || ''} cores${s.load ? ' · load ' + s.load[0].toFixed(1) : ''}</div></div>${spark([s.history?.cpu || []], 100)}</div>
      ${row('Memory', `${fmtBytes(s.mem.used)} of ${fmtBytes(s.mem.total)}`, s.mem.percent)}
      ${row('Disk', `${fmtBytes(s.disk.free)} free`, s.disk.percent)}
      <div class="mp-row"><span>Network</span><b><span class="dn">↓</span> ${fmtBytes(s.net.rx, '/s')} <span class="up">↑</span> ${fmtBytes(s.net.tx, '/s')}</b></div>
      ${s.battery ? row('Battery', `${s.battery.percent}%${s.battery.ac ? ' · on power' : ''}`, s.battery.percent, s.battery.percent <= 15 ? 'bad' : s.battery.percent <= 30 ? 'warn' : '') : ''}
      ${s.top?.length ? `<ul class="procs">${s.top.slice(0, 3).map(p => `<li><span>${esc(p.name)}</span><span>${p.cpu.toFixed(0)}%</span><span>${p.mem.toFixed(1)}%</span></li>`).join('')}</ul>` : ''}`;
  }
  function renderDash() {
    const dash = $('#dash');
    if (!config) return;
    // Hidden in the Dashboard and Deck views: nothing to draw, so don't rebuild it every 2 s (#48).
    const view = $('#main').className;
    if (view === 'home-only' || view === 'deck-only') return;
    const all = $('#main').classList.contains('dash-only') && machines.length > 1;
    dash.classList.toggle('all', all);
    if (all) {
      const list = [...machines].sort((a, b) => (b.local || b.id === 'local') - (a.local || a.id === 'local') || a.name.localeCompare(b.name));
      dash.querySelectorAll(':scope > :not(.mon.panel)').forEach(n => n.remove());
      const keep = new Set(list.map(m => m.id));
      dash.querySelectorAll(':scope > .mon.panel').forEach(n => { if (!keep.has(n.dataset.m)) n.remove(); });
      for (const m of list) {
        let sec = dash.querySelector(`:scope > .mon.panel[data-m="${CSS.escape(m.id)}"]`);
        if (!sec) { sec = document.createElement('section'); sec.className = 'mon panel'; sec.dataset.m = m.id; }
        dash.append(sec);
        setHTML(sec, machinePanel(m, stats[m.id]));
        sec.querySelectorAll('.meter > i').forEach(i => { i.style.width = `${i.dataset.w}%`; });
      }
      return;
    }
    dash.querySelectorAll(':scope > .mon.panel').forEach(n => n.remove());
    const s = online(selected) ? stats[selected] : null;
    if (!s) {
      dash.innerHTML = `<div class="card"><h3>${esc(machines.find(m => m.id === selected)?.name || 'Machine')}</h3><div class="sub">${online(selected) ? 'Waiting for data…' : 'Offline'}</div></div>`;
      return;
    }
    dash.querySelector('.card:not([data-widget])')?.remove();
    for (const id of config.widgets || Object.keys(WIDGETS)) {
      const w = WIDGETS[id] && WIDGETS[id](s);
      let card = dash.querySelector(`:scope > [data-widget="${id}"]`);
      if (!w) { card?.remove(); continue; }
      if (!card) { card = document.createElement('div'); card.dataset.widget = id; dash.append(card); }
      card.className = `card ${w.cls || ''}`;
      setHTML(card, w.html); // only when it changed
      card.querySelectorAll('.meter > i').forEach(i => { i.style.width = `${i.dataset.w}%`; });
    }
  }
  setInterval(renderDash, 15000); // keeps the clock fresh

  let toastTimer;
  function toast(msg, ms = 3500) {
    const t = $('#toast'); t.textContent = msg; t.classList.add('show');
    clearTimeout(toastTimer); toastTimer = setTimeout(() => t.classList.remove('show'), ms);
  }

  // ---------- alert banners ----------
  let bannerTimer;
  function showAlert(ev) {
    const b = $('#banner');
    b.className = `banner ${ev.state}`;
    b.innerHTML = `<b>${esc(ev.name)}</b><span>${esc(ev.message)}</span>`;
    b.hidden = false;
    navigator.vibrate?.([60, 40, 60]);
    wake();
    clearTimeout(bannerTimer);
    bannerTimer = setTimeout(() => { b.hidden = true; }, ev.state === 'firing' ? 30000 : 10000);
  }
  $('#banner').addEventListener('click', () => { $('#banner').hidden = true; });

  // ---------- mirroring ----------
  // The hub only relays the WebRTC offer and answer; video, sound and input go straight
  // between this tablet and the computer on the local network.
  const mir = { pc: null, dc: null, session: null, machine: null, muted: false, active: false };
  const video = $('#mirror-video');
  $('#mirror-audio').checked = store.get('td-mirror-audio') !== '0';
  $('#mirror-audio').addEventListener('change', e => store.set('td-mirror-audio', e.target.checked ? '1' : '0'));

  function mirrorStatus(text) { $('#mirror-status').textContent = text || ''; }

  async function openMirror(machine = selected) {
    mir.machine = machine;
    $('#mirror').hidden = false;
    $('#mirror-pick').hidden = false;
    $('#mirror-play').hidden = true;
    $('#mirror-machine').textContent = machines.find(m => m.id === machine)?.name || machine;
    const list = $('#mirror-list');
    list.innerHTML = '<p class="mirror-empty">Looking for windows…</p>';
    try {
      const t = await request('mirrorList', machine);
      const wins = (t.windows || []).filter(w => w.title || w.onScreen);
      wins.sort((a, b) => (b.onScreen - a.onScreen) || a.app.localeCompare(b.app) || a.title.localeCompare(b.title));
      const item = (attrs, title, sub, cls = '') => `<button class="mirror-item ${cls}" ${attrs}><b>${esc(title)}</b><span>${esc(sub)}</span></button>`;
      list.innerHTML = (t.browser ? '<h3>Tablet browser</h3>' + item('data-browser="1"', 'Tablet browser', `${t.browser}, controlled without touching the Mac`) : '') +
        (wins.length ? '<h3>Windows</h3>' : '') +
        wins.map(w => item(`data-window="${w.id}"`, w.app, w.title || 'Untitled window', w.onScreen ? '' : 'hidden-win')).join('') +
        '<h3>Whole screen</h3>' +
        (t.displays || []).map((d, i) => item(`data-display="${d.id}"`, d.main ? 'Main display' : `Display ${i + 1}`, `${d.w} × ${d.h}`)).join('');
    } catch (e) {
      list.innerHTML = `<p class="mirror-empty">${esc(e.message)}</p>`;
    }
  }

  // The tablet's screen in pixels, landscape. The Mac shows it as a HiDPI display of half that in
  // points, so things look the same size as on the tablet's own pages.
  function extendSize() {
    const r = window.screen, dpr = window.devicePixelRatio || 1;
    const w = Math.round(Math.max(r.width, r.height) * dpr), h = Math.round(Math.min(r.width, r.height) * dpr);
    return [w & ~1, h & ~1];
  }

  // Stream quality, switched from the toolbar while mirroring. The Mac changes the picture size
  // on the fly, so a second monitor keeps its windows.
  const lightStream = () => store.get('td-mirror-light') === '1';
  function showQuality() {
    const b = $('#mirror-quality'), light = lightStream();
    b.textContent = light ? 'Quality: Lighter' : 'Quality: Full';
    b.classList.toggle('light', light);
    b.setAttribute('aria-pressed', String(light));
  }
  showQuality();
  $('#mirror-quality').addEventListener('click', () => {
    store.set('td-mirror-light', lightStream() ? '' : '1');
    showQuality();
    if (mir.dc?.readyState === 'open') mir.dc.send(JSON.stringify({ t: 'quality', q: lightStream() ? 0.75 : 1 }));
    toast(lightStream() ? 'Lighter stream: less delay, softer text' : 'Full quality');
  });
  // The Screen menu in the top bar: the tablet as a second monitor, or the list of apps to mirror.
  const menu = $('#mirror-menu'), menuBtn = $('#mirror-open');
  // The menu says which computer it will use (the one picked in the top bar) and greys out what
  // that computer can't do: both features need macOS or Windows.
  function menuTarget() {
    const m = machines.find(x => x.id === selected) || { id: selected, name: selected === 'local' ? 'this computer' : selected, os: '', online: true };
    const why = !m.online ? `${m.name} is offline` : m.os && m.os !== 'darwin' && m.os !== 'windows' ? `Needs a Mac or a Windows PC; ${m.name} runs ${({ linux: 'Linux' })[m.os] || m.os}` : '';
    const many = machines.length > 1, pcs = $('#menu-pcs');
    setText($('#menu-on'), many ? 'Computer' : `On ${m.name}`);
    pcs.hidden = !many;
    if (many) setHTML(pcs, machines.map(x => `<button role="radio" aria-checked="${x.id === selected}" data-id="${esc(x.id)}" class="${x.id === selected ? 'active' : ''}"><i class="${x.online ? 'on' : ''}"></i>${osIcon(x.os)}${esc(x.name)}</button>`).join(''));
    for (const [id, text] of [['menu-extend', 'Use this tablet as a second monitor'], ['menu-apps', 'Show a window, a whole screen or the tablet browser']]) {
      const b = $('#' + id); b.disabled = !!why; setText(b.querySelector('span'), why || text);
    }
  }
  const setMenu = open => { if (open) menuTarget(); menu.hidden = !open; menuBtn.setAttribute('aria-expanded', String(open)); };
  menuBtn.addEventListener('click', e => { e.stopPropagation(); setMenu(menu.hidden); });
  document.addEventListener('click', e => { if (!menu.hidden && !e.target.closest('.mmenu')) setMenu(false); });
  $('#menu-apps').addEventListener('click', () => { setMenu(false); openMirror(); });
  // picking a computer inside the menu: same as the top bar, and the menu stays open
  $('#menu-pcs').addEventListener('click', e => {
    e.stopPropagation();
    const id = e.target.closest('button')?.dataset.id;
    if (id && id !== selected) { selectMachine(id); menuTarget(); }
  });
  $('#menu-extend').addEventListener('click', () => {
    setMenu(false);
    const [w, h] = extendSize();
    startMirror(selected, { extend: true, extendW: w, extendH: h }, false);
  });
  $('#mirror-refresh').addEventListener('click', () => openMirror(mir.machine));
  $('#mirror-close').addEventListener('click', closeMirror);
  $('#mirror-list').addEventListener('click', e => {
    const b = e.target.closest('.mirror-item'); if (!b) return;
    if (b.dataset.extend) { const [w, h] = extendSize(); startMirror(mir.machine, { extend: true, extendW: w, extendH: h }, false); return; }
    const target = b.dataset.browser ? { browser: true } : b.dataset.window ? { window: Number(b.dataset.window) } : { display: Number(b.dataset.display) };
    startMirror(mir.machine, target, $('#mirror-audio').checked);
  });

  async function startMirror(machine, target, audio) {
    await stopMirror();
    mir.machine = machine; mir.active = true; mir.muted = !audio; mir.extend = !!target.extend;
    $('#mirror-nav').hidden = !target.browser;
    $('#mirror-nav-show').classList.add('off');
    $('#mirror').hidden = false; $('#mirror-pick').hidden = true; $('#mirror-play').hidden = false;
    $('#mirror-mute').classList.toggle('off', mir.muted);
    mirrorStatus(target.browser ? 'Opening the tablet browser…' : target.extend ? 'Adding the display…' : 'Connecting…');
    const pc = new RTCPeerConnection({ iceServers: [] });
    mir.pc = pc;
    pc.ontrack = e => {
      try { e.receiver.jitterBufferTarget = 0; } catch {}
      try { e.receiver.playoutDelayHint = 0; } catch {}
      if (video.srcObject !== e.streams[0]) video.srcObject = e.streams[0];
      video.muted = mir.muted;
      video.play().catch(() => { video.muted = true; mir.muted = true; $('#mirror-mute').classList.add('off'); video.play().catch(() => {}); });
    };
    pc.ondatachannel = e => {
      if (e.channel.label === 'moves') { mir.fast = e.channel; mir.fast.onmessage = m => { try { pointerAt(JSON.parse(m.data)); } catch {} }; return; }
      mir.dc = e.channel;
      mir.dc.onmessage = m => {
        let info; try { info = JSON.parse(m.data); } catch { return; }
        if (info.img) { pointerImage(info); return; }
        if (info.ended || info.error) { toast(info.ended || info.error); openMirror(machine); }
        else if (info.notice) toast(info.notice);
      };
    };
    pc.onconnectionstatechange = () => {
      if (pc !== mir.pc) return;
      if (pc.connectionState === 'connected') mirrorStatus('');
      if (pc.connectionState === 'failed') { mirrorStatus("Can't reach the computer directly. Is the tablet on the same network?"); }
    };
    video.onplaying = () => mirrorStatus('');
    try {
      const r = window.screen, dpr = window.devicePixelRatio || 1;
      const offer = await request('mirrorStart', machine, { target, audio, scale: lightStream() ? 0.75 : undefined, maxW: Math.round(Math.max(r.width, r.height) * dpr), maxH: Math.round(Math.min(r.width, r.height) * dpr) });
      if (pc !== mir.pc) { request('mirrorStop', machine, { session: offer.session }).catch(() => {}); return; }
      mir.session = offer.session;
      await pc.setRemoteDescription({ type: 'offer', sdp: offer.sdp });
      await pc.setLocalDescription(await pc.createAnswer());
      await new Promise(res => {
        if (pc.iceGatheringState === 'complete') return res();
        pc.addEventListener('icegatheringstatechange', () => pc.iceGatheringState === 'complete' && res());
        setTimeout(res, 2000);
      });
      await request('mirrorAnswer', machine, { session: offer.session, sdp: pc.localDescription.sdp });
    } catch (e) {
      if (pc !== mir.pc) return;
      await stopMirror();
      toast(e.message);
      openMirror(machine);
    }
  }

  // Connection details, from the tablet's own WebRTC statistics: where the delay comes from.
  let statsTimer = 0, statsPrev = null;
  function showStats(on) {
    $('#mirror-stats').hidden = !on;
    const b = $('#mirror-stats-btn'); b.classList.toggle('off', !on); b.setAttribute('aria-pressed', String(on));
    clearInterval(statsTimer); statsPrev = null;
    if (on) { readStats(); statsTimer = setInterval(readStats, 1000); }
  }
  async function readStats() {
    const pc = mir.pc; if (!pc) return;
    let v, pair;
    (await pc.getStats()).forEach(s => {
      if (s.type === 'inbound-rtp' && s.kind === 'video') v = s;
      if (s.type === 'candidate-pair' && s.nominated && s.state === 'succeeded') pair = s;
    });
    if (!v) return;
    const p = statsPrev, dt = p ? (v.timestamp - p.timestamp) / 1000 : 0;
    const per = (a, b) => (p && b - (p[a] ?? 0) > 0 ? b - (p[a] ?? 0) : 0);
    const frames = per('framesDecoded', v.framesDecoded);
    const row = (k, val) => `<div><span>${k}</span><b>${val}</b></div>`;
    const ms = x => `${Math.round(x)} ms`;
    setHTML($('#mirror-stats'),
      row('Network', pair?.currentRoundTripTime != null ? ms(pair.currentRoundTripTime * 500) : '–') +
      row('Frames', dt ? `${Math.round(frames / dt)} fps` : '–') +
      row('Decode', frames ? ms(per('totalDecodeTime', v.totalDecodeTime) / frames * 1000) : '–') +
      row('Buffer', per('jitterBufferEmittedCount', v.jitterBufferEmittedCount) ? ms(per('jitterBufferDelay', v.jitterBufferDelay) / per('jitterBufferEmittedCount', v.jitterBufferEmittedCount) * 1000) : '–') +
      row('Picture', v.frameWidth ? `${v.frameWidth} × ${v.frameHeight}` : '–') +
      row('Data', dt ? `${(per('bytesReceived', v.bytesReceived) * 8 / dt / 1e6).toFixed(1)} Mbps` : '–') +
      row('Lost', `${v.packetsLost || 0} packets`));
    statsPrev = { timestamp: v.timestamp, framesDecoded: v.framesDecoded, totalDecodeTime: v.totalDecodeTime, jitterBufferDelay: v.jitterBufferDelay, jitterBufferEmittedCount: v.jitterBufferEmittedCount, bytesReceived: v.bytesReceived };
  }
  $('#mirror-stats-btn').addEventListener('click', () => showStats($('#mirror-stats').hidden));

  // The Mac's pointer, drawn here from its position (sent ~120 times a second, apart from the
  // video) so it moves without the video's delay. Only for whole-display streams.
  const pointer = { x: -1, y: -1, img: null };
  function videoBox() {
    const r = video.getBoundingClientRect(), vw = video.videoWidth, vh = video.videoHeight;
    if (!vw || !vh) return null;
    const s = Math.min(r.width / vw, r.height / vh), w = vw * s, h = vh * s;
    return { left: (r.width - w) / 2, top: (r.height - h) / 2, w, h };
  }
  function pointerImage(info) {
    pointer.img = info;
    const c = $('#mcursor');
    c.style.backgroundImage = `url("${info.img}")`;
    placePointer();
  }
  function pointerAt(p) { pointer.x = p.x; pointer.y = p.y; placePointer(); }
  function placePointer() {
    const c = $('#mcursor'), b = videoBox(), im = pointer.img;
    if (!b || !im || pointer.x < 0) { c.hidden = true; return; }
    const w = im.w * b.w, h = im.h * b.h;
    c.style.width = `${w}px`; c.style.height = `${h}px`;
    c.style.transform = `translate(${b.left + pointer.x * b.w - im.hx * w}px, ${b.top + pointer.y * b.h - im.hy * h}px)`;
    c.hidden = false;
  }
  window.addEventListener('resize', placePointer);

  async function stopMirror() {
    pointer.img = null; $('#mcursor').hidden = true;
    showStats(false);
    const { pc, session, machine } = mir;
    mir.pc = mir.dc = mir.fast = mir.session = null; mir.active = false;
    video.srcObject = null;
    pc?.close();
    if (session) await request('mirrorStop', machine, { session }).catch(() => {});
  }
  async function closeMirror() { $('#mirror').hidden = true; await stopMirror(); }
  $('#mirror-stop').addEventListener('click', closeMirror);
  $('#mirror-back').addEventListener('click', async () => { await stopMirror(); openMirror(mir.machine); });
  $('#mirror-mute').addEventListener('click', () => {
    mir.muted = !mir.muted; video.muted = mir.muted;
    $('#mirror-mute').classList.toggle('off', mir.muted);
    if (!mir.muted) video.play().catch(() => {});
  });

  // Tablet browser: navigation runs in the browser over DevTools, not through the Mac's UI.
  $('#mirror-nav-back').addEventListener('click', () => sendInput({ t: 'back' }));
  $('#mirror-nav-reload').addEventListener('click', () => sendInput({ t: 'reload' }));
  $('#mirror-nav-go').addEventListener('click', () => {
    const u = prompt('Address or search'); if (u && u.trim()) sendInput({ t: 'nav', url: u.trim() });
  });
  $('#mirror-nav-show').addEventListener('click', e => {
    const show = e.currentTarget.classList.toggle('off') === false;
    sendInput({ t: show ? 'show' : 'hide' });
    toast(show ? 'The tablet browser is on the Mac screen' : 'The tablet browser is tucked away on the Mac');
  });
  $('#mirror-nav-quit').addEventListener('click', () => { if (confirm('Quit the tablet browser on the Mac?')) sendInput({ t: 'close' }); });

  // ---------- mirroring: touch ----------
  // Tap = click, double tap = double click, drag = scroll, hold then drag = mouse drag,
  // two-finger tap = right click. Positions are sent as fractions of the picture.
  // Moves and scrolling use the unordered channel (a late one is useless, the next replaces it);
  // clicks, presses and typing use the reliable one.
  function sendInput(ev) {
    const ch = (ev.t === 'move' || ev.t === 'wheel') && mir.fast?.readyState === 'open' ? mir.fast : mir.dc;
    if (ch?.readyState === 'open') ch.send(JSON.stringify(ev));
  }
  function norm(cx, cy) {
    const r = video.getBoundingClientRect(), vw = video.videoWidth, vh = video.videoHeight;
    if (!vw || !vh) return null;
    const s = Math.min(r.width / vw, r.height / vh), w = vw * s, h = vh * s;
    const x = (cx - r.left - (r.width - w) / 2) / w, y = (cy - r.top - (r.height - h) / 2) / h;
    return x >= 0 && x <= 1 && y >= 0 && y <= 1 ? { x, y, w, h } : null;
  }
  const touch = { pts: new Map(), mode: null, start: null, last: null, timer: 0, wheel: null, raf: 0 };

  // External screen: the finger is the mouse, as with Sidecar. Touching presses the button and
  // moving drags at once; lifting releases. Two fingers scroll, and a two-finger tap right-clicks.
  // The press waits 70 ms so a second finger can still turn it into a scroll.
  const dt = { pts: new Map(), mode: null, start: null, timer: 0, last: null, c0: null, moved: false, wheel: null, raf: 0 };
  const centroid = () => { let x = 0, y = 0; for (const p of dt.pts.values()) { x += p.x; y += p.y; } return { x: x / dt.pts.size, y: y / dt.pts.size }; };
  function directDown(e) {
    dt.pts.set(e.pointerId, { x: e.clientX, y: e.clientY });
    if (dt.pts.size === 1) {
      const p = norm(e.clientX, e.clientY);
      if (!p) { dt.mode = 'none'; return; }
      dt.mode = 'wait'; dt.start = { cx: e.clientX, cy: e.clientY, ...p }; dt.last = p;
      mark(e.clientX, e.clientY, 'down');
      clearTimeout(dt.timer);
      dt.timer = setTimeout(() => { if (dt.mode === 'wait') { dt.mode = 'press'; sendInput({ t: 'down', x: dt.start.x, y: dt.start.y }); } }, 70);
    } else if (dt.pts.size === 2 && dt.mode === 'wait') {
      clearTimeout(dt.timer); dt.mode = 'two'; dt.c0 = centroid(); dt.moved = false; mark(0, 0, 'up');
    }
  }
  function directMove(e) {
    if (!dt.pts.has(e.pointerId)) return;
    const prev = dt.pts.get(e.pointerId);
    dt.pts.set(e.pointerId, { x: e.clientX, y: e.clientY });
    if (dt.mode === 'wait' && Math.hypot(e.clientX - dt.start.cx, e.clientY - dt.start.cy) > 6) {
      clearTimeout(dt.timer); dt.mode = 'press'; sendInput({ t: 'down', x: dt.start.x, y: dt.start.y });
    }
    if (dt.mode === 'press') {
      const p = norm(e.clientX, e.clientY);
      if (p) { dt.last = p; sendInput({ t: 'move', x: p.x, y: p.y }); }
      mark(e.clientX, e.clientY, 'drag');
    } else if (dt.mode === 'two' && dt.pts.size === 2) {
      const c = centroid();
      if (Math.hypot(c.x - dt.c0.x, c.y - dt.c0.y) > 6) dt.moved = true;
      const p = norm(dt.start.cx, dt.start.cy); if (!p) return;
      dt.wheel ||= { dx: 0, dy: 0, x: p.x, y: p.y };
      dt.wheel.dx += (e.clientX - prev.x) / 2 / p.w; dt.wheel.dy += (e.clientY - prev.y) / 2 / p.h;
      dt.raf ||= requestAnimationFrame(() => { dt.raf = 0; if (dt.wheel) sendInput({ t: 'wheel', ...dt.wheel }); dt.wheel = null; });
    }
  }
  function directUp(e) {
    if (!dt.pts.delete(e.pointerId)) return;
    if (dt.mode === 'wait') { // a quick tap: press and release together
      clearTimeout(dt.timer); sendInput({ t: 'click', x: dt.start.x, y: dt.start.y });
    } else if (dt.mode === 'press' && dt.pts.size === 0) {
      sendInput({ t: 'up', x: dt.last.x, y: dt.last.y });
    } else if (dt.mode === 'two' && dt.pts.size === 0 && !dt.moved) {
      sendInput({ t: 'click', x: dt.start.x, y: dt.start.y, b: 1 });
    }
    if (dt.pts.size === 0) { mark(0, 0, 'up'); dt.mode = null; }
  }

  video.addEventListener('pointerdown', e => {
    if (mir.extend) { e.preventDefault(); video.setPointerCapture(e.pointerId); return directDown(e); }
    e.preventDefault();
    video.setPointerCapture(e.pointerId);
    touch.pts.set(e.pointerId, { x: e.clientX, y: e.clientY });
    if (touch.pts.size === 1) mark(e.clientX, e.clientY, 'down');
    if (touch.pts.size === 1) {
      const p = norm(e.clientX, e.clientY);
      if (!p) { touch.mode = 'none'; return; }
      touch.mode = 'pending'; touch.start = { cx: e.clientX, cy: e.clientY, ...p }; touch.last = { x: e.clientX, y: e.clientY };
      clearTimeout(touch.timer);
      touch.timer = setTimeout(() => {
        if (touch.mode !== 'pending') return;
        touch.mode = 'drag'; navigator.vibrate?.(15);
        sendInput({ t: 'down', x: touch.start.x, y: touch.start.y });
        mark(touch.start.cx, touch.start.cy, 'drag');
      }, 300);
    } else if (touch.mode === 'pending') {
      clearTimeout(touch.timer); touch.mode = 'two';
    }
  });
  video.addEventListener('pointermove', e => {
    if (mir.extend) return directMove(e);
    if (!touch.pts.has(e.pointerId) || touch.pts.size > 1 || !touch.start) return;
    const dx = e.clientX - touch.last.x, dy = e.clientY - touch.last.y;
    if (touch.mode === 'pending' && Math.hypot(e.clientX - touch.start.cx, e.clientY - touch.start.cy) > 10) {
      clearTimeout(touch.timer); touch.mode = 'scroll';
    }
    if (touch.mode === 'scroll') {
      const p = norm(touch.start.cx, touch.start.cy); if (!p) return;
      touch.wheel ||= { dx: 0, dy: 0, x: p.x, y: p.y };
      touch.wheel.dx += dx / p.w; touch.wheel.dy += dy / p.h;
      touch.raf ||= requestAnimationFrame(() => {
        touch.raf = 0;
        if (touch.wheel) sendInput({ t: 'wheel', ...touch.wheel });
        touch.wheel = null;
      });
    } else if (touch.mode === 'drag') {
      const p = norm(e.clientX, e.clientY);
      if (p) sendInput({ t: 'move', x: p.x, y: p.y });
      mark(e.clientX, e.clientY, 'drag');
    }
    touch.last = { x: e.clientX, y: e.clientY };
  });
  function pointerEnd(e) {
    if (mir.extend) return directUp(e);
    if (!touch.pts.delete(e.pointerId)) return;
    if (touch.pts.size > 0) return;
    clearTimeout(touch.timer);
    const s = touch.start;
    mark(0, 0, 'up');
    if (touch.mode === 'pending') sendInput({ t: 'click', x: s.x, y: s.y });
    else if (touch.mode === 'two') sendInput({ t: 'click', x: s.x, y: s.y, b: 1 });
    else if (touch.mode === 'drag') {
      const p = norm(e.clientX, e.clientY) || s;
      sendInput({ t: 'up', x: p.x, y: p.y });
    }
    touch.mode = null; touch.start = null;
  }
  // The Mac's own pointer comes back with the video, a few frames later. A mark under the finger
  // shows the touch at once: a ring on a tap, a dot that follows while dragging.
  function mark(x, y, kind) {
    const m = $('#touch-mark');
    if (kind === 'up') { m.classList.remove('drag'); m.classList.add('lift'); return; }
    m.hidden = false;
    m.style.transform = `translate(${x}px, ${y}px)`;
    if (kind === 'down') { m.classList.remove('drag', 'lift'); void m.offsetWidth; m.classList.add('tap'); }
    else m.classList.add('drag');
  }
  video.addEventListener('pointerup', pointerEnd);
  video.addEventListener('pointercancel', pointerEnd);
  video.addEventListener('contextmenu', e => e.preventDefault());

  // ---------- mirroring: keyboard ----------
  // The hidden field always holds two spaces, so Backspace on an empty line still fires.
  const kbd = $('#mirror-kbd'), SENTINEL = '  ';
  const resetKbd = () => { kbd.value = SENTINEL; kbd.setSelectionRange(2, 2); };
  $('#mirror-kbd-btn').addEventListener('click', () => {
    if (document.activeElement === kbd) { kbd.blur(); return; }
    resetKbd(); kbd.focus();
  });
  kbd.addEventListener('input', e => {
    if (e.isComposing) return;
    if (e.inputType === 'insertText' && e.data) sendInput({ t: 'text', s: e.data });
    else if (e.inputType === 'insertLineBreak') sendInput({ t: 'keycode', k: 'enter' });
    else if (e.inputType === 'deleteContentBackward') sendInput({ t: 'keycode', k: 'backspace' });
    resetKbd();
  });
  kbd.addEventListener('compositionend', e => { if (e.data) sendInput({ t: 'text', s: e.data }); resetKbd(); });
  const KEYS = { Enter: 'enter', Tab: 'tab', Escape: 'escape', ArrowLeft: 'left', ArrowRight: 'right', ArrowUp: 'up', ArrowDown: 'down', Delete: 'delete', Home: 'home', End: 'end', PageUp: 'pageup', PageDown: 'pagedown' };
  kbd.addEventListener('keydown', e => {
    if (e.isComposing || !KEYS[e.key]) return;
    e.preventDefault(); sendInput({ t: 'keycode', k: KEYS[e.key] });
  });


  // ---------- home screen ----------
  // Today's agenda from the hub (ICS feeds and the Mac's Calendar app), the weather and
  // what's playing on the selected machine. Meeting links stay on the hub: Join sends only
  // the event id. The background colours follow the cover art, else the weather and hour.
  const home = { data: null, at: 0, art: '', busy: false, n: 0, mm: '', hh: '', song: '', pal: '' };
  const isHome = () => $('#main').classList.contains('home-only');
  const hm = t => new Date(t * 1000).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
  const hh = t => new Date(t * 1000).toLocaleTimeString([], { hour: 'numeric' });
  const mmss = s => { s = Math.max(0, Math.floor(s || 0)); return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`; };
  function dur(sec) {
    const m = Math.max(0, Math.round(sec / 60));
    if (m < 1) return 'now';
    if (m < 60) return `${m} min`;
    const h = Math.floor(m / 60), r = m % 60;
    return r ? `${h} h ${r} min` : `${h} h`;
  }
  const dayKey = t => { const d = new Date(t * 1000); return `${d.getFullYear()}-${d.getMonth()}-${d.getDate()}`; };
  // The page's Content-Security-Policy blocks style="" attributes in markup, but not styles
  // set from script: positions and colours go in data-s and are applied here.
  // Write text only when it changes: rewriting the same text every second still repaints it.
  const setText = (el, v) => { v = String(v); if (el.textContent !== v) el.textContent = v; };
  const setHTML = (el, html) => {
    if (el.dataset.html === html) return;
    const edit = el.querySelector(':scope > .w-edit'); // the Dashboard's edit controls stay
    el.innerHTML = html; el.dataset.html = html;
    if (edit) el.append(edit);
    el.querySelectorAll('[data-s]').forEach(x => { x.style.cssText = x.dataset.s; });
  };

  // ----- weather icons (animated SVG; "still" for the small hourly ones)
  function wxKind(code, day) {
    if (code <= 1) return day ? 'sun' : 'moon';
    if (code === 2) return day ? 'partly' : 'partlynight';
    if (code === 3) return 'cloud';
    if (code === 45 || code === 48) return 'fog';
    if ((code >= 71 && code <= 77) || code === 85 || code === 86) return 'snow';
    if (code >= 95) return 'storm';
    return 'rain';
  }
  const CLOUD = 'M7 19h10.5a4 4 0 0 0 .5-7.97A6 6 0 0 0 6.3 12 3.5 3.5 0 0 0 7 19z';
  function wxIcon(code, day, still) {
    const k = wxKind(code, day);
    const sun = (cx, cy, r) => `<g class="rays">${[0, 45, 90, 135, 180, 225, 270, 315].map(a => {
      const c = Math.cos(a * Math.PI / 180), s2 = Math.sin(a * Math.PI / 180);
      return `<line x1="${cx + c * (r + 2)}" y1="${cy + s2 * (r + 2)}" x2="${cx + c * (r + 4)}" y2="${cy + s2 * (r + 4)}"/>`; }).join('')}</g><circle class="sun" cx="${cx}" cy="${cy}" r="${r}"/>`;
    const moon = (cx, cy) => `<path class="moon" d="M${cx + 3} ${cy - 6}a6.5 6.5 0 1 0 4 11 5.2 5.2 0 0 1-4-11z"/><circle class="star" cx="${cx + 7}" cy="${cy - 5}" r=".7"/><circle class="star" data-s="animation-delay:-1.5s" cx="${cx + 9}" cy="${cy + 1}" r=".5"/>`;
    const cloud = (cls = '', tx = 0, ty = 0, sc = 1) => `<path class="cloud ${cls}" transform="translate(${tx} ${ty}) scale(${sc})" d="${CLOUD}"/>`;
    let g = '';
    switch (k) {
      case 'sun': g = sun(12, 12, 4.6); break;
      case 'moon': g = moon(9, 12); break;
      case 'partly': g = sun(9, 8, 3.6) + cloud('', 2, 3, .85); break;
      case 'partlynight': g = moon(6, 8) + cloud('', 2, 3, .85); break;
      case 'cloud': g = cloud('back', -3, -3, .8) + cloud('', 1, 1, .9); break;
      case 'fog': g = cloud('back', 0, -4, .85) + [15, 18, 21].map((y, i) => `<line class="fog" data-s="animation-delay:-${i * 1.3}s" x1="${4 + i}" y1="${y}" x2="${20 - i}" y2="${y}"/>`).join(''); break;
      case 'snow': g = cloud('', 0, -4) + [7, 11, 15, 9, 13].map((x, i) => `<circle class="flake" data-s="animation-delay:-${i * .5}s" cx="${x}" cy="${18 + (i % 2) * 2}" r=".9"/>`).join(''); break;
      case 'storm': g = cloud('back', -2, -6, .8) + cloud('', 0, -4) + '<path class="bolt" d="M12.5 14l-3 5h2.5l-1.5 4 4.5-6h-2.6l1.6-3z"/>'; break;
      default: g = cloud('', 0, -4) + [8, 11.5, 15].map((x, i) => `<line class="drop" data-s="animation-delay:-${i * .37}s" x1="${x}" y1="17" x2="${x - 1}" y2="19.5"/>`).join('');
    }
    return `<svg class="wi${still ? ' still' : ''}" viewBox="0 0 24 24">${g}</svg>`;
  }

  // ----- palette: from the cover art, else from the weather and the hour
  const PALETTES = {
    sun: ['#ffb547', '#ff5f8a', '#22d3c5'], moon: ['#5b6cff', '#a24dff', '#1fb6ff'], partly: ['#ffa94d', '#5b8cff', '#2ec5d3'],
    partlynight: ['#4f6bff', '#8a4dff', '#2b9bd8'], cloud: ['#6d8fc7', '#8f7fd1', '#3e6e8e'], fog: ['#8aa0b8', '#6f7f96', '#a3b5c7'],
    rain: ['#2f7bff', '#3fd0ff', '#5546d6'], snow: ['#9fc2ff', '#d6e4ff', '#7a8cff'], storm: ['#8b3dff', '#ff2e93', '#2b3a99'],
  };
  function setPalette(p) {
    const key = p.join();
    if (home.pal === key) return;
    home.pal = key;
    const r = document.documentElement.style;
    r.setProperty('--c1', p[0]); r.setProperty('--c2', p[1]); r.setProperty('--c3', p[2]);
  }
  function fallbackPalette() {
    const w = home.data?.weather;
    if (w) return PALETTES[wxKind(w.code, w.isDay)];
    const h = new Date().getHours();
    return h >= 6 && h < 11 ? PALETTES.partly : h >= 11 && h < 17 ? PALETTES.sun : h >= 17 && h < 21 ? ['#ff6a5c', '#b44dff', '#ffb547'] : PALETTES.moon;
  }
  let artPalette = null;
  function paletteFromImage(src) {
    const img = new Image();
    img.onload = () => {
      try {
        const c = document.createElement('canvas'); c.width = c.height = 32;
        const x = c.getContext('2d', { willReadFrequently: true }); x.drawImage(img, 0, 0, 32, 32);
        const px = x.getImageData(0, 0, 32, 32).data, buckets = new Map();
        for (let i = 0; i < px.length; i += 4) {
          const r = px[i] / 255, g = px[i + 1] / 255, b = px[i + 2] / 255;
          const mx = Math.max(r, g, b), mn = Math.min(r, g, b), l = (mx + mn) / 2, d = mx - mn;
          if (d < .12 || l < .12 || l > .9) continue;
          let h = mx === r ? ((g - b) / d) % 6 : mx === g ? (b - r) / d + 2 : (r - g) / d + 4;
          h = Math.round(((h * 60) + 360) % 360 / 24);
          const e = buckets.get(h) || { n: 0, r: 0, g: 0, b: 0 };
          const wgt = d * (1 - Math.abs(l - .55));
          e.n += wgt; e.r += px[i] * wgt; e.g += px[i + 1] * wgt; e.b += px[i + 2] * wgt; buckets.set(h, e);
        }
        const top = [...buckets.values()].sort((a, b) => b.n - a.n).slice(0, 3)
          .map(e => '#' + [e.r, e.g, e.b].map(v => Math.min(255, Math.round(v / e.n * 1.15)).toString(16).padStart(2, '0')).join(''));
        const fb = fallbackPalette();
        artPalette = top.length ? [top[0], top[1] || fb[1], top[2] || top[0]] : null;
      } catch { artPalette = null; }
      applyPalette();
    };
    img.src = src;
  }
  // Between songs the new cover takes a few seconds to arrive. Keep the last cover's colours
  // meanwhile (up to 20 s): dropping to the weather colours and back recoloured the whole
  // screen twice and looked like a flash.
  function applyPalette() {
    const recent = artPalette && (home.art || Date.now() - (home.artGone || 0) < 20000);
    setPalette(recent ? artPalette : fallbackPalette());
  }

  function artLayers() { return [...document.querySelectorAll('#np-art .np-img')]; }
  // Crossfade to a new picture; a video's next frame just replaces the one on screen.
  function showArt(src, inPlace) {
    const [a, b] = artLayers(), cur = a.classList.contains('on') ? a : b.classList.contains('on') ? b : null;
    if (inPlace && cur) { cur.style.backgroundImage = `url("${src}")`; return; }
    const next = cur === a ? b : a;
    next.style.backgroundImage = `url("${src}")`;
    next.classList.add('on');
    cur?.classList.remove('on');
  }
  function hideArt() { artLayers().forEach(l => l.classList.remove('on')); }

  async function loadHome(quick = false) {
    if (document.hidden || !isHome() || !ws || ws.readyState !== 1) return;
    // A read already running for another machine: ask again when it's back.
    if (home.busy) { if (quick || home.busyFor !== selected) home.again = quick ? 'quick' : 'full'; return; }
    home.busy = true;
    const machine = home.busyFor = selected;
    let again = '';
    try {
      home.icons ||= {};
      const d = await request('home', machine, { haveArt: home.art, haveIcons: Object.keys(home.icons), quick });
      // The tablet switched machines while this was on its way: drop it and read the new one.
      if (machine !== selected) { again = 'quick'; return; }
      if (quick) again = 'full';
      for (const u of d.unread || []) if (u.icon) home.icons[u.app] = u.icon;
      const art = $('#np-art');
      // One failed read of the player shouldn't blank the cover and flip the colours: keep the
      // last picture until two polls in a row come back without one.
      // …but only for the same song: a new song shows the placeholder until its own cover arrives.
      const song = (d.now?.title || '') + '|' + (d.now?.artist || '');
      if (!d.artKey && home.art && !home.artMiss && home.artSong === song) { home.artMiss = true; d.artKey = home.art; d.artLive = home.live; }
      else home.artMiss = false;
      if (d.artData) {
        const sameVideo = d.artLive && home.live && home.artSong === song;
        // Decode first, so the old picture stays until the new one is ready (no blank frame).
        const img = new Image(); img.src = d.artData;
        try { await img.decode(); } catch { /* show it anyway */ }
        showArt(d.artData, sameVideo);
        art.classList.remove('waiting'); clearTimeout(home.waitT);
        // A video sends a new frame every poll. Recolour the screen only for a new video, or once a
        // minute while it plays; recolouring every frame makes the whole page pulse.
        if (!sameVideo || Date.now() - (home.palAt || 0) > 60000) { home.palAt = Date.now(); paletteFromImage(d.artData); }
        home.artSong = song;
      }
      if (!d.artKey) {
        if (home.art) home.artGone = Date.now();
        if (home.art && home.artSong !== song) {
          // A new song whose cover isn't here yet: keep the old one, dimmed, so nothing blinks.
          // If none comes within 15 s, fade to the placeholder.
          art.classList.add('waiting');
          clearTimeout(home.waitT);
          home.waitT = setTimeout(() => { hideArt(); art.classList.remove('waiting', 'has'); }, 15000);
        } else if (!art.classList.contains('waiting')) hideArt();
        home.artSong = '';
      }
      home.art = d.artKey || '';
      home.live = !!d.artLive;
      art.classList.toggle('video', home.live);
      art.classList.toggle('has', !!d.artKey || art.classList.contains('waiting'));
      home.data = d; home.at = Date.now();
      applyPalette();
      renderHome();
    } catch { /* keep the last data */ } finally {
      home.busy = false;
      again = home.again || again; home.again = '';
      if (again) loadHome(again === 'quick');
    }
  }

  const clockFmt = new Intl.DateTimeFormat([], { hour: '2-digit', minute: '2-digit' });
  function renderClock() {
    const d = new Date(), parts = clockFmt.formatToParts(d);
    const get = t => parts.find(p => p.type === t)?.value || '';
    const H = get('hour'), M = get('minute'), ap = get('dayPeriod');
    const flip = (id, v, key) => { if (home[key] !== v) { const el = $(id); el.textContent = v; el.classList.remove('tick'); void el.offsetWidth; el.classList.add('tick'); home[key] = v; } };
    flip('#h-hh', H, 'hh'); flip('#h-mm', M, 'mm');
    setText($('#h-ampm'), ap);
    setHTML($('#h-date'), `<b>${esc(d.toLocaleDateString([], { weekday: 'long' }))}</b> · ${esc(d.toLocaleDateString([], { day: 'numeric', month: 'long' }))}`);
  }

  // A bar for the whole day: the part already gone, daylight above it, meetings as coloured
  // blocks and a glowing dot for now.
  function renderDayLine(evs, now) {
    const d0 = new Date(); d0.setHours(0, 0, 0, 0);
    const s0 = d0 / 1000, pct = t => Math.max(0, Math.min(100, (t - s0) / 864));
    const today = evs.filter(e => !e.allDay && dayKey(e.start) === dayKey(now));
    const left = today.filter(e => e.start > now).length;
    let track = '';
    const w = home.data?.weather;
    const at = hm => { const [h, m] = hm.split(':').map(Number); return (h * 60 + m) / 14.4; };
    if (w?.sunrise && w?.sunset) track += `<span class="sun" data-s="left:${at(w.sunrise)}%;width:${at(w.sunset) - at(w.sunrise)}%"></span>`;
    for (const e of today) track += `<span class="ev" data-s="left:${pct(e.start)}%;width:${Math.max(1.2, pct(e.end) - pct(e.start))}%;background:${esc(e.color || '#9db4ff')}"></span>`;
    track += '<span class="done"></span>';
    const bar = `<div class="dl-track">${track}</div><span class="nowdot"></span>`;
    let lbl = '';
    for (const t of [0, 6, 12, 18, 24]) lbl += `<span data-s="left:${t / .24}%">${String(t).padStart(2, '0')}:00</span>`;
    const head = `<div class="dl-head"><span class="cap">Your day</span><span class="left">${left ? `${left} meeting${left > 1 ? 's' : ''} left` : 'No more meetings'}${w?.sunset ? ` · sunset ${esc(w.sunset)}` : ''}</span></div>`;
    const el = $('#h-day');
    setHTML(el, `${head}<div class="dl-bar">${bar}</div><div class="dl-lbls">${lbl}</div>`);
    // Only these move every second; rebuilding the bar would restart its glow and flicker.
    const p = `${pct(now).toFixed(2)}%`;
    el.querySelector('.done').style.width = p;
    el.querySelector('.nowdot').style.left = p;
  }

  function renderWeather(now) {
    const w = home.data?.weather, el = $('#h-weather');
    if (!w) {
      setHTML(el, `<span class="cap">Weather</span><div class="wx-empty">Add the <b>Weather</b> integration in the admin page (Integrations → Weather) and type your city. It's free and needs no account.</div>`);
      return;
    }
    const deg = '°';
    const hours = (w.hours || []).filter(x => x.t >= now - 3600).slice(0, 8);
    let spark = '';
    if (hours.length > 1) {
      const ts = hours.map(x => x.temp), mx = Math.max(...ts), mn = Math.min(...ts), span = Math.max(1, mx - mn);
      const pts = ts.map((t, i) => [((i + .5) / hours.length) * 100, 34 - ((t - mn) / span) * 26]);
      const line = pts.map((p, i) => `${i ? 'L' : 'M'}${p[0].toFixed(1)} ${p[1].toFixed(1)}`).join(' ');
      spark = `<svg class="spark" viewBox="0 0 100 40" preserveAspectRatio="none"><defs><linearGradient id="wxg" x1="0" x2="0" y1="0" y2="1"><stop offset="0" stop-color="var(--c1)" stop-opacity=".45"/><stop offset="1" stop-color="var(--c1)" stop-opacity="0"/></linearGradient></defs>
        <path d="${line} L${pts.at(-1)[0]} 40 L${pts[0][0]} 40Z" fill="url(#wxg)"/><path d="${line}" fill="none" stroke="var(--c1)" stroke-width="1.5" vector-effect="non-scaling-stroke"/></svg>`;
    }
    setHTML(el, `<span class="cap">${esc(w.place || 'Weather')}</span>
      <div class="wx-now">${wxIcon(w.code, w.isDay)}
        <div><div class="wx-temp">${Math.round(w.temp)}<sup>${deg}</sup></div></div>
        <div><div class="wx-desc">${esc(w.summary)}</div>
          <div class="wx-sub">H ${Math.round(w.high)}${deg} · L ${Math.round(w.low)}${deg}</div>
          <div class="wx-sub">Feels ${Math.round(w.feels)}${deg}${w.rainChance ? ` · ${Math.round(w.rainChance)}% rain` : ''}</div></div>
      </div>
      <div class="wx-hours">${spark}${hours.map((x, i) => `<div class="wx-h"><b>${Math.round(x.temp)}${deg}</b>${wxIcon(x.code, x.isDay, true)}<span class="rain">${x.rain >= 20 ? Math.round(x.rain) + '%' : ''}</span><span>${i === 0 && x.t <= now ? 'Now' : esc(hh(x.t))}</span></div>`).join('')}</div>`);
  }

  function renderNext(evs, now) {
    const timed = evs.filter(e => !e.allDay);
    const cur = timed.filter(e => e.start <= now && e.end > now).sort((a, b) => (b.hasLink - a.hasLink))[0];
    const next = timed.find(e => e.start > now);
    const C = 2 * Math.PI * 44;
    let ringFrac = 1;
    const ring = (frac, big, small) => (ringFrac = frac, '') + `<div class="ring"><svg viewBox="0 0 100 100"><defs><linearGradient id="rg" x1="0" x2="1" y1="0" y2="1"><stop offset="0" stop-color="var(--c1)"/><stop offset="1" stop-color="var(--c2)"/></linearGradient></defs>
      <circle class="trk" cx="50" cy="50" r="44" fill="none" stroke-width="7"/><circle class="val" cx="50" cy="50" r="44" fill="none" stroke-width="7" stroke-linecap="round" stroke-dasharray="${C.toFixed(1)}"/></svg>
      <div class="in"><b>${big}</b><small>${small}</small></div></div>`;
    const join = e => e.hasLink ? `<button class="join" data-join="${esc(e.id)}">Join meeting</button>` : '';
    const el = $('#h-next');
    let html, cls = 'h-next glass reveal';
    // Time left as the ring shows it: under an hour the circle is 60 minutes, from an hour on
    // it's 12 hours, like a clock face. The label is minutes ("42") or hours and minutes ("3:42").
    const left = s => {
      const m = Math.max(0, Math.round(s / 60));
      return m < 60 ? [m, 'min', m / 60] : [`${Math.floor(m / 60)}:${String(m % 60).padStart(2, '0')}`, 'hours', Math.min(1, m / 720)];
    };
    if (cur) {
      cls += ' live';
      const [n, u] = left(cur.end - now);
      html = ring((cur.end - now) / Math.max(60, cur.end - cur.start), n, `${u} left`) +
        `<div><span class="cap">Now</span><div class="t">${esc(cur.title || 'Busy')}</div><div class="w">Until ${hm(cur.end)}${next && dayKey(next.start) === dayKey(now) ? ` · then ${esc(next.title)}` : ''}</div>${join(cur)}</div>`;
    } else if (next) {
      const tomorrow = dayKey(next.start) !== dayKey(now);
      if (next.start - now <= 300) cls += ' soon';
      const [n, u, frac] = left(next.start - now);
      html = ring(tomorrow ? 1 : frac, tomorrow ? hm(next.start).replace(/\s?[AP]M$/i, '') : n, tomorrow ? 'tomorrow' : u) +
        `<div><span class="cap">${tomorrow ? 'Tomorrow' : 'Up next'}</span><div class="t">${esc(next.title || 'Busy')}</div><div class="w">${tomorrow ? hm(next.start) : `In ${dur(next.start - now)} · ${hm(next.start)}`}${next.location && !/^https?:|[/\\]{2}/i.test(next.location) ? ` · ${esc(next.location)}` : ''}</div>${join(next)}</div>`;
    } else {
      html = ring(1, '✓', 'free') + `<div><span class="cap">Up next</span><div class="free">You're free</div><div class="w">No more meetings today</div></div>`;
    }
    // Only its own states: the grid's size classes are on this element too.
    el.classList.toggle('live', / live\b/.test(cls)); el.classList.toggle('soon', / soon\b/.test(cls));
    setHTML(el, html);
    el.querySelector('.ring .val')?.setAttribute('stroke-dashoffset', (C * (1 - Math.max(.02, Math.min(1, ringFrac)))).toFixed(1));
  }

  function renderAgenda(evs, now) {
    const today = dayKey(now), days = [];
    for (const e of evs) {
      const k = e.allDay ? dayKey(Math.max(e.start, now)) : dayKey(e.start);
      let day = days.find(x => x.k === k);
      if (!day) days.push(day = { k, all: [], list: [] });
      (e.allDay ? day.all : day.list).push(e);
    }
    if (!days.some(x => x.k === today)) days.unshift({ k: today, all: [], list: [] });
    let ag = '', i = 0;
    for (const day of days) {
      const isToday = day.k === today;
      ag += `<span class="cap">${isToday ? 'Today' : 'Tomorrow'}</span>`;
      if (day.all.length) ag += `<div class="chips">${day.all.map(e => `<span class="chip" data-s="--ec:${esc(e.color || 'var(--c1)')}">${esc(e.title)}</span>`).join('')}</div>`;
      if (!day.list.length) { ag += `<div class="none">${isToday ? 'Nothing else today' : 'No events'}</div>`; continue; }
      ag += '<div class="tl">';
      let nowShown = !isToday;
      // Today keeps only the last two events that are over, so the now line sits near the middle
      // and the rest of the day has room below it.
      let list = day.list.slice().sort((a, b) => a.start - b.start || a.end - b.end);
      if (isToday) {
        const done = list.filter(e => e.end <= now);
        const keep = new Set(done.slice(-2));
        list = list.filter(e => e.end > now || keep.has(e));
        if (done.length > 2) ag += `<div class="earlier">${done.length - 2} earlier</div>`;
      }
      for (const e of list) {
        if (!nowShown && e.start > now) { ag += '<div class="nowline"></div>'; nowShown = true; }
        const past = e.end <= now, live = e.start <= now && !past;
        ag += `<div class="it${past ? ' past' : ''}${live ? ' live' : ''}" data-s="--i:${i++};--ec:${esc(e.color || 'var(--c1)')}">
          <span class="h">${hm(e.start)}<br>${hm(e.end)}</span>
          <span><div class="n">${esc(e.title || 'Busy')}</div><div class="l">${esc(e.location && !/^https?:|[/\\]{2}/i.test(e.location) ? e.location : e.calendar || '')}</div></span>
          ${e.hasLink && !past ? `<button class="j" data-join="${esc(e.id)}">Join</button>` : '<span></span>'}</div>`;
      }
      if (!nowShown) ag += '<div class="nowline"></div>';
      ag += '</div>';
    }
    for (const p of home.data.problems || []) ag += `<div class="warn">${esc(p)}</div>`;
    setHTML($('#h-agenda'), ag);
  }

  function renderHome() {
    renderClock();
    const data = home.data;
    if (!data) return;
    const now = Date.now() / 1000, evs = data.events || [];
    renderDayLine(evs, now);
    renderWeather(now);
    renderNext(evs, now);
    renderAgenda(evs, now);
    renderMusic();
    renderUnread(data.unread || []);
  }

  // Apps with unread items (the counts on their Dock icons): Outlook, Mail, Teams, Slack…
  // Tapping one opens it on the computer.
  function renderUnread(list) {
    const el = $('#h-unread');
    const shown = list.filter(u => home.icons?.[u.app]);
    setHTML(el, shown.length ? `<span class="cap">Unread</span><div class="ur-row">${shown.map(u =>
      `<button class="ur" data-open="${esc(u.app)}" aria-label="${esc(u.app)}: ${esc(u.count)} unread"><img src="${home.icons[u.app]}" alt=""><b>${esc(u.count)}</b></button>`).join('')}</div>` : '');
  }

  function renderMusic() {
    const data = home.data;
    if (!data) return;
    const np = data.now;
    const playing = np?.state === 'playing';
    let title = 'Nothing playing', artist = '', note = '';
    if (np?.state === 'denied') {
      title = `Allow access to ${np.player}`;
      note = `System Settings → Privacy & Security → Automation → tabletdeck → ${np.player}`;
    } else if (np?.title) {
      title = np.title; artist = [np.artist, np.album].filter(Boolean).join(' · ');
      if (np.note === 'js') note = `For play state and progress: in ${np.player}, View → Developer → Allow JavaScript from Apple Events`;
    } else if (data.media) {
      note = 'Buttons use the media keys';
    }
    if (!data.media) note = "This computer can't take media commands";
    $('#h-music').classList.toggle('playing', playing);
    setText($('#np-src'), np?.title ? np.player : '');
    const key = title + '|' + artist;
    if (home.song !== key) {
      const first = home.song === undefined;
      home.song = key;
      const t = $('#np-text'), put = () => { setText($('#np-title'), title); setText($('#np-artist'), artist); };
      // Fade the old title out, swap the text, fade it back in.
      if (first) put();
      else { t.classList.add('fade'); clearTimeout(home.textT); home.textT = setTimeout(() => { put(); t.classList.remove('fade'); }, 280); }
    }
    setText($('#np-note'), note);
    const d = np?.duration || 0;
    const pos = Math.min(d, (np?.position || 0) + (playing ? (Date.now() - home.at) / 1000 : 0));
    $('#np-bar').parentElement.classList.toggle('seekable', !!(d && data.media && np?.state !== 'unknown'));
    if (!home.seek) { // while dragging, the finger sets the bar and time
      $('#np-bar').style.width = d ? `${(pos / d) * 100}%` : '0';
      setText($('#np-pos'), d ? mmss(pos) : '');
    }
    setText($('#np-dur'), d ? mmss(d) : '');
    const playIcon = $('#np-play-icon'), pd = playing ? 'M7 4h3v16H7zM14 4h3v16h-3z' : 'M7 4l13 8-13 8z';
    if (playIcon.dataset.d !== pd) { playIcon.innerHTML = `<path d="${pd}"/>`; playIcon.dataset.d = pd; }
    document.querySelectorAll('.np-btn').forEach(b => { b.disabled = !data.media; });
    const v = data.volume;
    $('#np-vol').hidden = !v;
    if (v) {
      const level = v.muted ? 0 : v.output;
      $('#np-vbar').style.width = `${level}%`;
      setText($('#np-vpct'), v.muted ? 'Muted' : `${v.output}%`);
      $('#np-vol').classList.toggle('muted', !!v.muted);
      const icon = v.muted ? 'M4 9h4l5-4v14l-5-4H4zM16 9l5 6M21 9l-5 6'
        : level < 35 ? 'M4 9h4l5-4v14l-5-4H4zM16 9.5a3.5 3.5 0 0 1 0 5'
        : 'M4 9h4l5-4v14l-5-4H4zM16 9.5a3.5 3.5 0 0 1 0 5M18.5 7a7 7 0 0 1 0 10';
      const svg = $('#np-vol-icon');
      if (svg.dataset.d !== icon) { svg.innerHTML = `<path d="${icon}"/>`; svg.dataset.d = icon; }
    }
  }

  // Drag (or tap) the progress bar to jump in the track. The bar follows the finger, and the
  // jump is sent when the finger lifts.
  {
    const bar = document.querySelector('.np-bar');
    const frac = e => { const r = bar.getBoundingClientRect(); return Math.min(1, Math.max(0, (e.clientX - r.left) / r.width)); };
    const show = f => { const d = home.data?.now?.duration || 0; $('#np-bar').style.width = `${f * 100}%`; setText($('#np-pos'), mmss(f * d)); };
    bar.addEventListener('pointerdown', e => {
      if (!bar.classList.contains('seekable')) return;
      home.seek = { f: frac(e) };
      bar.setPointerCapture(e.pointerId); bar.classList.add('dragging'); show(home.seek.f);
    });
    bar.addEventListener('pointermove', e => { if (home.seek) { home.seek.f = frac(e); show(home.seek.f); } });
    const end = async e => {
      if (!home.seek) return;
      const np = home.data?.now, position = home.seek.f * (np?.duration || 0);
      home.seek = null; bar.classList.remove('dragging');
      if (e.type === 'pointercancel' || !np) return renderMusic();
      // Show the new position right away; the next poll confirms it.
      np.position = position; home.at = Date.now(); renderMusic();
      try { await request('homeMedia', selected, { cmd: 'seek', player: np.player || '', position }); }
      catch (err) { toast(err.message); }
      setTimeout(loadHome, 700);
    };
    bar.addEventListener('pointerup', end);
    bar.addEventListener('pointercancel', end);
  }

  $('#home').addEventListener('click', async e => {
    const o = e.target.closest('[data-open]');
    if (o) {
      try { await request('homeOpen', selected, { app: o.dataset.open }); toast(`Opening ${o.dataset.open}…`); }
      catch (err) { toast(err.message); }
      return;
    }
    const j = e.target.closest('[data-join]');
    if (j) {
      try { await request('homeJoin', selected, { id: j.dataset.join }); toast('Opening the meeting…'); }
      catch (err) { toast(err.message); }
      return;
    }
    const m = e.target.closest('[data-media]');
    if (!m) return;
    const np = home.data?.now;
    const vol = home.data?.volume, cmd = m.dataset.media;
    if (vol && (cmd === 'volup' || cmd === 'voldown' || cmd === 'mute')) {
      // Same 6-point step as the agent; the next poll confirms it.
      if (cmd === 'mute') vol.muted = !vol.muted;
      else { vol.muted = false; vol.output = Math.max(0, Math.min(100, vol.output + (cmd === 'volup' ? 6 : -6))); }
      renderMusic();
      try { await request('homeMedia', selected, { cmd }); } catch (err) { toast(err.message); }
      clearTimeout(home.volT); home.volT = setTimeout(loadHome, 700);
      return;
    }
    if (m.dataset.media === 'playpause' && np && (np.state === 'playing' || np.state === 'paused')) {
      // Show the change right away; the next poll confirms it.
      np.position = (np.position || 0) + (np.state === 'playing' ? (Date.now() - home.at) / 1000 : 0);
      home.at = Date.now();
      np.state = np.state === 'playing' ? 'paused' : 'playing';
      renderMusic();
    }
    try { await request('homeMedia', selected, { cmd: m.dataset.media, player: np?.player || '' }); }
    catch (err) { toast(err.message); }
    setTimeout(loadHome, m.dataset.media === 'playpause' ? 800 : 500);
  });

  setInterval(() => {
    if (!isHome() || document.hidden) return;
    renderHome();
    if (++home.n % 4 === 0) loadHome();
  }, 1000);
  document.addEventListener('visibilitychange', () => { if (!document.hidden) loadHome(); });
  applyPalette();

  // ---------- wall-panel screensaver ----------
  let idleTimer, saverClock;
  function wake() {
    clearTimeout(idleTimer);
    const saver = $('#saver');
    if (!saver.hidden) { saver.hidden = true; clearInterval(saverClock); }
    const p = config?.panel;
    if (!p || p.screensaver === 'off' || !token) return;
    idleTimer = setTimeout(sleep, (p.idleSec || 300) * 1000);
  }
  function sleep() {
    if (mir.active || isHome()) return wake(); // never cover a mirrored window or the home screen
    const saver = $('#saver'), p = config?.panel;
    saver.className = `saver ${p.screensaver}`;
    saver.hidden = false;
    if (p.screensaver === 'clock') {
      const tick = () => {
        const d = new Date(), s = stats[selected];
        setText($('#saver-time'), d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' }));
        setText($('#saver-date'), d.toLocaleDateString([], { weekday: 'long', day: 'numeric', month: 'long' }));
        setText($('#saver-info'), s ? `${s.host} · CPU ${Math.round(s.cpu.percent)}% · Memory ${Math.round(s.mem.percent)}%` : '');
      };
      tick(); clearInterval(saverClock); saverClock = setInterval(tick, 10000);
    }
  }
  // A touch on the screensaver only wakes the tablet; it doesn't press what's underneath.
  // Buttons act on pointerup, so the screensaver swallows the whole tap and only hides
  // once the finger is lifted.
  const swallow = e => { e.preventDefault(); e.stopPropagation(); };
  $('#saver').addEventListener('pointerdown', swallow, true);
  $('#saver').addEventListener('click', swallow, true);
  $('#saver').addEventListener('pointerup', e => { swallow(e); setTimeout(wake, 0); }, true);
  for (const ev of ['pointerdown', 'keydown']) document.addEventListener(ev, e => { if ($('#saver').hidden && !e.defaultPrevented) wake(); }, true);


  // ---------- Dashboard board ----------
  // The Dashboard is a grid of widgets from a layout saved on the hub for this tablet (null: the
  // default below). Sizes are columns x rows; the hub checks layouts against the same table
  // (internal/hub/dashboard.go widgetKinds), so keep the two in step.
  const KINDS = {
    clock: { name: 'Clock', cat: 'Dashboard', sizes: ['2x1', '3x1', '4x1', '2x2'], one: true, el: '.h-clock' },
    next: { name: 'Next meeting', cat: 'Dashboard', sizes: ['2x1', '3x1', '4x1'], one: true, el: '#h-next' },
    music: { name: 'Now playing', cat: 'Dashboard', sizes: ['2x3', '2x2', '3x2', '4x2'], one: true, el: '#h-music' },
    weather: { name: 'Weather', cat: 'Dashboard', sizes: ['2x2', '1x1', '2x1'], one: true, el: '#h-weather' },
    agenda: { name: 'Agenda', cat: 'Dashboard', sizes: ['2x2', '2x3', '3x2', '4x2'], one: true, el: '#h-agenda' },
    'machine.panel': { name: 'Machine overview', cat: 'Machine', sizes: ['2x2', '2x3', '3x3'], opts: 'machine' },
    'machine.cpu': { name: 'CPU', cat: 'Machine', sizes: ['1x1', '2x1'], opts: 'machine' },
    'machine.memory': { name: 'Memory', cat: 'Machine', sizes: ['1x1', '2x1'], opts: 'machine' },
    'machine.disk': { name: 'Disk', cat: 'Machine', sizes: ['1x1', '2x1'], opts: 'machine' },
    'machine.network': { name: 'Network', cat: 'Machine', sizes: ['2x1', '2x2', '4x1'], opts: 'machine' },
    'machine.battery': { name: 'Battery', cat: 'Machine', sizes: ['1x1', '2x1'], opts: 'machine' },
    'machine.volume': { name: 'Audio', cat: 'Machine', sizes: ['1x1', '2x1'], opts: 'machine' },
    'machine.top': { name: 'Top processes', cat: 'Machine', sizes: ['2x1', '2x2', '4x1'], opts: 'machine' },
    value: { name: 'Value', cat: 'Value', sizes: ['1x1', '2x1'], opts: 'value' },
    buttons: { name: 'Buttons', cat: 'Buttons', sizes: ['2x1', '1x1', '4x1', '2x2'], opts: 'buttons' },
  };
  const defaultLayout = () => ({ version: 1, widgets: [
    { id: 'clock', kind: 'clock', size: '2x1' }, { id: 'next', kind: 'next', size: '2x1' },
    { id: 'music', kind: 'music', size: '2x3' }, { id: 'weather', kind: 'weather', size: '2x2' },
    { id: 'agenda', kind: 'agenda', size: '2x2' }] });
  board.layout = defaultLayout();
  const portrait = () => matchMedia('(orientation: portrait)').matches;
  const boardCols = () => portrait() ? 4 : 6;
  const sizeOf = w => { const [c, r] = String(w.size).split('x').map(Number); return { c: c || 1, r: r || 1 }; };
  const machineName = id => id === 'selected' ? (machines.find(m => m.id === selected)?.name || 'This computer') : (machines.find(m => m.id === id)?.name || 'Removed machine');

  // Rows: three fill a landscape screen, five a portrait one; more than that scrolls.
  function sizeRows() {
    const home = $('#home'); if (!home.clientHeight) return;
    home.style.setProperty('--row', `${Math.max(110, Math.floor(home.clientHeight / (portrait() ? 5 : 3)))}px`);
  }
  window.addEventListener('resize', () => { sizeRows(); renderBoard(); });

  function renderBoard() {
    const home = $('#home'), hold = $('#board-hold');
    const lay = board.layout || defaultLayout(), cols = boardCols();
    home.style.setProperty('--cols', cols);
    sizeRows();
    const keep = new Set();
    let prev = home.querySelector(':scope > .aurora');
    for (const w of lay.widgets || []) {
      const k = KINDS[w.kind]; if (!k) continue;
      let el = k.el ? $(k.el) : home.querySelector(`:scope > .wg[data-wid="${CSS.escape(w.id)}"]`);
      if (!el) { el = document.createElement('section'); el.className = 'wg'; }
      el.classList.add('wg'); el.dataset.wid = w.id; el.dataset.kind = w.kind;
      const { c, r } = sizeOf(w);
      el.style.gridColumn = `span ${Math.min(c, cols)}`; el.style.gridRow = `span ${r}`;
      el.className = el.className.replace(/\bs-\d+x\d+\b/g, '').trim() + ` s-${c}x${r}`;
      keep.add(el);
      // In layout order. Only moved when out of place: moving a card restarts its animations.
      if (prev.nextElementSibling !== el) prev.after(el);
      prev = el;
      if (!k.el) fillWidget(el, w);
    }
    for (const el of [...home.children]) {
      if (el.classList.contains('aurora') || keep.has(el)) continue;
      if (Object.values(KINDS).some(k => k.el && el.matches(k.el))) hold.append(el); // keep it for its renderer
      else el.remove();
    }
    if (board.editing) decorateEdit();
    else home.querySelectorAll('.w-edit').forEach(n => n.remove());
  }

  // Fills a widget from its data. The content goes in an inner element, so redrawing it every
  // 2 s leaves the edit controls (and a drag in progress) alone.
  function fillWidget(host, w) {
    let el = host.querySelector(':scope > .w-body');
    if (!el) { el = document.createElement('div'); el.className = 'w-body'; host.prepend(el); }
    const o = w.opts || {};
    if (w.kind.startsWith('machine.')) {
      const id = o.machine === 'selected' ? selected : o.machine;
      const m = machines.find(x => x.id === id), s = m && online(id) ? stats[id] : null;
      const src = `<div class="w-src">${esc(machineName(o.machine))}</div>`;
      // Never the last numbers of a machine that's gone: offline, or waiting for its first stats.
      if (!s) return setHTML(el, `${src}<div class="w-off">${!m ? 'Not connected' : online(id) ? 'Waiting for data…' : 'Offline'}</div>`);
      if (w.kind === 'machine.panel') {
        host.classList.add('mon');
        setHTML(el, machinePanel(m, s));
      } else {
        const r = WIDGETS[w.kind.slice('machine.'.length)]?.(s);
        setHTML(el, src + (r ? r.html : '<div class="w-off">Not available on this machine</div>'));
      }
      el.querySelectorAll('.meter > i').forEach(i => { i.style.width = `${i.dataset.w}%`; });
      return;
    }
    if (w.kind === 'value') {
      const has = Object.hasOwn(board.values, o.var), v = board.values[o.var];
      const title = esc(o.title || o.var);
      let body;
      if (o.style === 'updown') {
        const up = v === true || /^(up|on|ok|online|running|true|yes)$/i.test(String(v));
        const down = v === false || /^(down|off|offline|stopped|false|no|error)$/i.test(String(v));
        body = `<div class="w-dot ${up ? 'up' : down ? 'down' : ''}"><i></i><span>${has && v != null ? esc(up ? 'Up' : down ? 'Down' : v) : '–'}</span></div>`;
      } else {
        let t = has && v != null ? v : '–';
        if (o.style === 'number' && typeof v === 'number') t = Math.abs(v) >= 100 ? Math.round(v) : Math.round(v * 10) / 10;
        body = `<div class="big">${esc(t)}${o.unit && t !== '–' ? `<small>${esc(o.unit)}</small>` : ''}</div>`;
      }
      return setHTML(el, `<h3>${title}</h3>${body}`);
    }
    if (w.kind === 'buttons') {
      const ids = (o.buttons || []).filter(id => findButton(id));
      const have = [...el.querySelectorAll(':scope > .w-btns > .btn')].map(b => b.dataset.id);
      if (have.join() === ids.join() && el.querySelector('.w-btns')) return;
      el.innerHTML = '';
      if (!ids.length) { el.innerHTML = '<div class="w-off">Its buttons were removed from the deck</div>'; return; }
      const row = document.createElement('div'); row.className = 'w-btns'; row.style.setProperty('--n', ids.length);
      for (const id of ids) row.append(buildButton(findButton(id)));
      el.append(row);
      applyStates();
    }
  }


  // ---------- Dashboard edit mode ----------
  // Pencil in the bar, or a long press on empty board space. Cards get ✕ and a size chip; a
  // drag moves a card; a tap opens its settings. Done saves on the hub, Cancel puts it back.
  const clone = x => JSON.parse(JSON.stringify(x));
  const newId = () => 'w' + Date.now().toString(36) + Math.random().toString(36).slice(2, 6);
  function startEdit() {
    if (board.editing) return;
    board.editing = true; board.before = clone(board.layout || defaultLayout());
    board.layout = clone(board.before);
    document.body.classList.add('board-editing'); $('#board-bar').hidden = false;
    navigator.vibrate?.(15);
    renderBoard();
  }
  async function endEdit(save) {
    if (!board.editing) return;
    if (save) {
      try {
        const saved = await request('dashboardSave', '', board.layout);
        board.saved = saved; board.layout = saved;
      } catch (e) { toast(`Not saved: ${e.message}`); return; }
    } else board.layout = board.before;
    board.editing = false; closeSheet();
    document.body.classList.remove('board-editing'); $('#board-bar').hidden = true;
    document.querySelectorAll('#home .w-edit').forEach(n => n.remove());
    renderBoard(); renderHome();
  }
  $('#board-edit-btn').addEventListener('click', () => board.editing ? endEdit(true) : startEdit());
  $('#board-done').addEventListener('click', () => endEdit(true));
  $('#board-cancel').addEventListener('click', () => endEdit(false));
  $('#board-add').addEventListener('click', openAddSheet);
  {
    let t = null;
    $('#home').addEventListener('pointerdown', e => {
      if (board.editing || e.target !== $('#home')) return;
      t = setTimeout(startEdit, 600);
    });
    for (const ev of ['pointerup', 'pointercancel', 'pointerleave']) $('#home').addEventListener(ev, () => clearTimeout(t));
  }

  const widgetOf = id => (board.layout.widgets || []).find(w => w.id === id);
  function decorateEdit() {
    for (const el of $('#home').querySelectorAll(':scope > .wg')) {
      const w = widgetOf(el.dataset.wid); if (!w) continue;
      let ov = el.querySelector(':scope > .w-edit');
      if (!ov) {
        ov = document.createElement('div'); ov.className = 'w-edit';
        ov.innerHTML = `<button class="w-x" aria-label="Remove">×</button><span class="w-name"></span><button class="w-size" aria-label="Change size"></button>`;
        el.append(ov);
        bindEditCard(ov);
      }
      const k = KINDS[w.kind];
      ov.querySelector('.w-name').textContent = k.name + (k.opts === 'machine' ? ` · ${machineName(w.opts?.machine)}` : k.opts === 'value' ? ` · ${w.opts?.title || w.opts?.var || ''}` : '');
      const sz = ov.querySelector('.w-size');
      sz.textContent = w.size.replace('x', ' × '); sz.hidden = k.sizes.length < 2;
    }
  }
  function bindEditCard(ov) {
    const id = () => ov.parentElement?.dataset.wid;
    ov.querySelector('.w-x').addEventListener('click', e => {
      e.stopPropagation();
      board.layout.widgets = board.layout.widgets.filter(w => w.id !== id()); renderBoard();
    });
    ov.querySelector('.w-size').addEventListener('click', e => {
      e.stopPropagation();
      const w = widgetOf(id()), sizes = KINDS[w.kind].sizes;
      w.size = sizes[(sizes.indexOf(w.size) + 1) % sizes.length]; renderBoard();
    });
    // Drag to move: the card under the finger takes the dragged card's place, so the others make
    // room as it goes. A press that doesn't move is a tap: it opens the card's settings. The
    // listeners are on the window: reordering moves the card in the page, which would end a
    // pointer capture.
    ov.addEventListener('pointerdown', e => {
      if (e.target.closest('button')) return;
      const card = ov.parentElement, wid = id(), start = { x: e.clientX, y: e.clientY };
      let dragging = false;
      const move = ev => {
        if (ev.pointerId !== e.pointerId) return;
        if (!dragging && Math.hypot(ev.clientX - start.x, ev.clientY - start.y) < 10) return;
        dragging = true; card.classList.add('dragging');
        const over = document.elementsFromPoint(ev.clientX, ev.clientY).find(n => n.matches?.('#home > .wg') && n !== card);
        if (!over) return;
        const list = board.layout.widgets, from = list.findIndex(w => w.id === wid), to = list.findIndex(w => w.id === over.dataset.wid);
        if (from < 0 || to < 0 || from === to) return;
        const [w] = list.splice(from, 1); list.splice(to, 0, w);
        renderBoard();
      };
      const up = ev => {
        if (ev.pointerId !== e.pointerId) return;
        removeEventListener('pointermove', move); removeEventListener('pointerup', up); removeEventListener('pointercancel', up);
        card.classList.remove('dragging');
        if (!dragging && ev.type === 'pointerup') { const w = widgetOf(wid); if (w && KINDS[w.kind].opts) openOptions(w, false); }
      };
      addEventListener('pointermove', move); addEventListener('pointerup', up); addEventListener('pointercancel', up);
    });
  }

  // ---------- sheets ----------
  // Each sheet gets a new element, so listeners from the last one can't act on this one.
  function openSheet(html) {
    const old = $('#sheet-body'), body = old.cloneNode(false);
    body.innerHTML = html; old.replaceWith(body); $('#sheet').hidden = false;
    return body;
  }
  function closeSheet() { $('#sheet').hidden = true; $('#sheet-body').innerHTML = ''; }
  $('#sheet').addEventListener('click', e => { if (e.target === $('#sheet') || e.target.closest('[data-close]')) closeSheet(); });

  function openAddSheet() {
    const have = new Set((board.layout.widgets || []).map(w => w.kind));
    const cats = {};
    for (const [kind, k] of Object.entries(KINDS)) {
      if (k.one && have.has(kind)) continue;
      (cats[k.cat] ||= []).push(`<button class="sh-item" data-kind="${kind}"><b>${esc(k.name)}</b><span>${k.sizes[0].replace('x', ' × ')}</span></button>`);
    }
    const body = openSheet(`<header class="sh-head"><h2>Add a widget</h2><button class="bb-btn" data-close>Close</button></header>
      ${Object.entries(cats).map(([c, items]) => `<h3 class="sh-cat">${esc(c)}</h3><div class="sh-grid">${items.join('')}</div>`).join('')}
      <h3 class="sh-cat">Layout</h3><div class="sh-grid">
        <button class="sh-item" data-act="copy"><b>Copy layout from…</b><span>another tablet</span></button>
        <button class="sh-item" data-act="reset"><b>Reset to default</b><span>today's five cards</span></button></div>`);
    body.addEventListener('click', e => {
      const b = e.target.closest('.sh-item'); if (!b) return;
      if (b.dataset.act === 'reset') { board.layout = defaultLayout(); closeSheet(); return renderBoard(); }
      if (b.dataset.act === 'copy') return openCopySheet(false);
      const kind = b.dataset.kind, k = KINDS[kind];
      const w = { id: k.one ? kind : newId(), kind, size: k.sizes[0] };
      if (k.opts) return openOptions(w, true);
      board.layout.widgets.push(w); closeSheet(); renderBoard();
    });
  }

  // The settings of a widget: which machine, which value, which buttons.
  async function openOptions(w, isNew) {
    const k = KINDS[w.kind], o = clone(w.opts || {});
    const finish = () => {
      w.opts = o;
      if (isNew) board.layout.widgets.push(w);
      closeSheet(); renderBoard();
    };
    const head = `<header class="sh-head"><h2>${esc(k.name)}</h2><button class="bb-btn" data-close>Cancel</button><button class="bb-btn primary" data-ok>${isNew ? 'Add' : 'Done'}</button></header>`;
    if (k.opts === 'machine') {
      o.machine ||= 'selected';
      const list = [{ id: 'selected', name: 'The machine picked in the top bar' }, ...machines];
      const body = openSheet(`${head}<div class="sh-list">${list.map(m => `<label class="sh-row"><input type="radio" name="m" value="${esc(m.id)}" ${o.machine === m.id ? 'checked' : ''}><span>${esc(m.name || m.id)}</span>${m.id === 'selected' || m.online ? '' : '<em>offline</em>'}</label>`).join('')}</div>`);
      body.addEventListener('change', e => { o.machine = e.target.value; });
      body.querySelector('[data-ok]').addEventListener('click', finish);
    } else if (k.opts === 'value') {
      o.style ||= 'text';
      const body = openSheet(`${head}
        <div class="sh-form">
          <label>Title<input id="vo-title" maxlength="200" value="${esc(o.title || '')}" placeholder="The variable's name"></label>
          <label>Unit<input id="vo-unit" maxlength="20" value="${esc(o.unit || '')}" placeholder="%, °C, ms…"></label>
          <label>Show as<select id="vo-style">${[['text', 'Text'], ['number', 'Number'], ['updown', 'Up/down dot']].map(([v, t]) => `<option value="${v}" ${o.style === v ? 'selected' : ''}>${t}</option>`).join('')}</select></label>
        </div>
        <input class="sh-filter" id="vo-filter" placeholder="Find a variable…" autocomplete="off">
        <div class="sh-list" id="vo-list"><div class="sh-note">Loading…</div></div>`);
      let all = [];
      const draw = () => {
        const f = $('#vo-filter').value.toLowerCase();
        const rows = all.filter(v => v.name.toLowerCase().includes(f)).slice(0, 200);
        $('#vo-list').innerHTML = rows.length ? rows.map(v => `<label class="sh-row"><input type="radio" name="v" value="${esc(v.name)}" ${o.var === v.name ? 'checked' : ''}><span>${esc(v.name)}</span><em>${esc(String(v.value ?? ''))}</em></label>`).join('') : '<div class="sh-note">No variables match.</div>';
      };
      try { all = (await request('varList', '', {})) || []; } catch (e) { all = []; toast(e.message); }
      if ($('#vo-list')) draw();
      $('#vo-filter')?.addEventListener('input', draw);
      body.addEventListener('change', e => { if (e.target.name === 'v') o.var = e.target.value; });
      body.querySelector('[data-ok]').addEventListener('click', () => {
        if (!o.var) return toast('Pick a variable first');
        o.title = $('#vo-title').value.trim(); o.unit = $('#vo-unit').value.trim(); o.style = $('#vo-style').value;
        for (const key of ['title', 'unit']) if (!o[key]) delete o[key];
        finish();
      });
    } else if (k.opts === 'buttons') {
      o.buttons = (o.buttons || []).filter(id => findButton(id));
      const pages = (config?.pages || []).map(p => ({ name: p.name, buttons: (p.buttons || []).filter(b => !b.page) })).filter(p => p.buttons.length);
      const body = openSheet(`${head}<div class="sh-note">Pick up to four. They work as on the deck.</div>
        ${pages.map(p => `<h3 class="sh-cat">${esc(p.name)}</h3><div class="sh-list">${p.buttons.map(b => `<label class="sh-row"><input type="checkbox" value="${esc(b.id)}" ${o.buttons.includes(b.id) ? 'checked' : ''}><span>${esc(b.label)}</span></label>`).join('')}</div>`).join('') || '<div class="sh-note">The deck has no buttons yet.</div>'}`);
      body.addEventListener('change', e => {
        if (e.target.type !== 'checkbox') return;
        const id = e.target.value;
        if (e.target.checked) { if (o.buttons.length >= 4) { e.target.checked = false; return toast('At most four buttons'); } o.buttons.push(id); }
        else o.buttons = o.buttons.filter(x => x !== id);
      });
      body.querySelector('[data-ok]').addEventListener('click', () => { if (!o.buttons.length) return toast('Pick at least one button'); finish(); });
    }
  }

  // Copy another tablet's layout. With first=true it's the question a new tablet gets.
  async function openCopySheet(first) {
    let list = [];
    try { list = ((await request('dashboardList', '', {})) || []).filter(i => i.name !== undefined); } catch (e) { return toast(e.message); }
    const fmt = t => new Date(t).toLocaleDateString([], { day: 'numeric', month: 'short', year: 'numeric' });
    const body = openSheet(`<header class="sh-head"><h2>${first ? 'Set up this Dashboard' : 'Copy a layout'}</h2>${first ? '' : '<button class="bb-btn" data-close>Cancel</button>'}</header>
      ${first ? '<div class="sh-note">Other tablets have their own Dashboard. Copy one of them, or start with the default.</div>' : ''}
      <div class="sh-list">${list.map(i => `<button class="sh-row sh-pick" data-id="${esc(i.id)}"><span>${esc(i.name)}</span><em>${i.removed ? 'unpaired · ' : ''}changed ${fmt(i.changed)}</em></button>`).join('')}</div>
      ${first ? '<div class="sh-foot"><button class="bb-btn primary" data-fresh>Start fresh</button></div>' : ''}`);
    body.addEventListener('click', async e => {
      const pick = e.target.closest('.sh-pick');
      if (e.target.closest('[data-fresh]')) {
        try { board.saved = await request('dashboardSave', '', defaultLayout()); board.layout = board.saved; } catch (err) { return toast(err.message); }
        closeSheet(); return renderBoard();
      }
      if (!pick) return;
      try {
        const lay = await request('dashboardCopy', '', { from: pick.dataset.id });
        board.saved = lay; board.layout = lay;
        if (board.editing) { board.editing = false; document.body.classList.remove('board-editing'); $('#board-bar').hidden = true; document.querySelectorAll('#home .w-edit').forEach(n => n.remove()); }
        closeSheet(); renderBoard(); renderHome();
      } catch (err) { toast(err.message); }
    });
  }
  // A tablet with no layout of its own, when other tablets have one: ask once.
  // Remembered on the tablet, so closing the question without answering doesn't bring it back
  // on every reload; the default layout is used meanwhile.
  function maybeAskCopy() {
    if (board.saved || !board.others || board.asked || store.get('td-dash-asked') || !isHome()) return;
    board.asked = true; store.set('td-dash-asked', '1');
    openCopySheet(true);
  }

  if (pairSecret || !token) showPair(); else connect();
})();
