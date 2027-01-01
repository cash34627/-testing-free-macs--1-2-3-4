'use strict';

const [token, look] = location.hash.slice(1).split('&');
const $ = (id) => document.getElementById(id);
const main = $('main'), dialog = $('dialog'), tip = $('tip');
if (look) document.body.classList.add(look);

const state = {
  view: 'apps', apps: null, sizes: {}, survey: { running: false, total: 0, done: 0, now: [], finished: null }, status: { access: 'unknown', settled: true, trashed: [], vault: 0 },
  disk: null, folder: null, app: null, picked: new Set(), working: false, job: null, sort: 'size', filter: 'all', query: '', order: null, browsing: false,
};

const CATEGORY = {
  app: 'The app', data: 'Its data', settings: 'Settings', cache: 'Caches', logs: 'Logs',
  background: 'Background helpers', plugin: 'Plug-ins', other: 'Other files',
};

// ---------- helpers ----------

// Everything on screen is built as text nodes: file names come from the disk
// and must never be interpreted as markup.
function h(tag, props = {}, ...kids) {
  const [name, ...classes] = tag.split('.');
  const el = document.createElement(name);
  if (classes.length) el.className = classes.join(' ');
  for (const [k, v] of Object.entries(props || {})) {
    if (v === null || v === undefined || v === false) continue;
    if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else if (k in el) el[k] = v;
    else el.setAttribute(k, v === true ? '' : v);
  }
  el.append(...kids.flat(Infinity).filter((x) => x !== null && x !== undefined && x !== false));
  return el;
}

function glyph(path) {
  const NS = 'http://www.w3.org/2000/svg';
  const s = document.createElementNS(NS, 'svg'), p = document.createElementNS(NS, 'path');
  for (const [k, v] of Object.entries({ viewBox: '0 0 20 20', fill: 'none', stroke: 'currentColor', 'stroke-width': 1.6, 'stroke-linecap': 'round', 'stroke-linejoin': 'round', 'aria-hidden': 'true' })) s.setAttribute(k, v);
  p.setAttribute('d', path);
  s.append(p);
  return s;
}

async function api(path, body, signal) {
  let res;
  try {
    res = await fetch('/api/' + path, {
      method: body === undefined ? 'GET' : 'POST', headers: { 'X-Token': token }, signal,
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch (e) {
    if (e.name === 'AbortError') throw e;
    throw new Error('Extirpate stopped responding. Quit and open it again.');
  }
  if (!res.ok && res.status !== 409) throw new Error('Extirpate stopped responding. Quit and open it again.');
  const data = await res.json();
  if (data?.failed) throw Object.assign(new Error(sentence(data.error)), data);
  return data;
}

const sentence = (s) => { if (!/^(macOS|iPhone|iPad|iCloud)/.test(s)) s = s.charAt(0).toUpperCase() + s.slice(1); return /[.!?]$/.test(s) ? s : s + '.'; };

function bytes(n) {
  if (n >= 1e9) return (n / 1e9).toFixed(n >= 1e10 ? 0 : 1) + ' GB';
  if (n >= 1e6) return (n / 1e6).toFixed(n >= 1e7 ? 0 : 1) + ' MB';
  return Math.max(n > 0 ? 1 : 0, Math.round(n / 1e3)) + ' KB';
}
const count = (n, one, many = one + 's') => `${n.toLocaleString()} ${n === 1 ? one : many}`;
const total = (fs) => fs.reduce((n, f) => n + f.size, 0);

const DAY = 864e5;
const used = (a) => (a.running ? 'Open now' : ago(a.lastUsed));
function ago(iso) {
  if (!iso) return null;
  const days = Math.floor((Date.now() - new Date(iso)) / DAY);
  if (days < 1) return 'Opened today';
  if (days < 45) return `Opened ${count(days, 'day')} ago`;
  if (days < 700) return `Opened ${count(Math.round(days / 30.4), 'month')} ago`;
  return `Opened ${count(Math.round(days / 365), 'year')} ago`;
}
const isIntel = (a) => !a.ios && a.archs.length > 0 && !a.archs.includes('arm64');
const isStale = (a) => !a.running && a.lastUsed && Date.now() - new Date(a.lastUsed) > 182 * DAY;

function icon(a, large) {
  const cls = large ? '.large' : '';
  const letter = () => h('span.icon.mono' + cls, { 'aria-hidden': 'true' }, (a.name.match(/[\p{L}\p{N}]/u) || ['?'])[0].toUpperCase());
  if (!a.path) return letter();
  const img = h('img.icon' + cls, { alt: '', loading: large ? 'eager' : 'lazy', decoding: 'async', src: `/api/icon?path=${encodeURIComponent(a.path)}&t=${token}` });
  img.addEventListener('error', () => img.replaceWith(letter()));
  return img;
}

// macOS itself is marked with Apple's own sign, which its system font holds.
const apple = (large) => h('span.icon.apple' + (large ? '.large' : ''), { 'aria-hidden': 'true' }, '\uF8FF');
const LOCK = 'M6 9V6.5a4 4 0 0 1 8 0V9M5 9h10v8H5z';
const lock = (why) => h('span.lock', { title: why, role: 'img', 'aria-label': 'Can’t be removed' }, glyph(LOCK));
const logo = () => h('img.logo', { src: 'icon.png', alt: '' });
const calm = () => matchMedia('(prefers-reduced-motion: reduce)').matches;

// sheet shows a dialog and resolves to the chosen button's value, or null.
function sheet(title, content, buttons) {
  return new Promise((resolve) => {
    const done = (v) => { dialog.onclose = null; dialog.close(); resolve(v); };
    dialog.onclose = () => resolve(null);
    dialog.replaceChildren(h('h2', {}, title), ...[content].flat(Infinity).filter(Boolean).map((c) => (typeof c === 'string' ? h('p.soft', {}, c) : c)),
      h('div.buttons', {}, buttons.map(([label, value, kind]) => h('button.btn' + (kind ? '.' + kind : ''), { onclick: () => done(value) }, label))));
    if (!dialog.open) dialog.showModal();
  });
}
// toast confirms something without getting in the way.
let toasting;
function toast(text) {
  const el = $('toast');
  el.textContent = text;
  el.hidden = false;
  clearTimeout(toasting);
  toasting = setTimeout(() => { el.hidden = true; }, 6000);
}
const tell = (title, text) => sheet(title, text, [['OK', null, 'main']]);
const tick = (label) => { const box = h('input', { type: 'checkbox' }); return { box, el: h('label', {}, box, h('span', {}, label)) }; };


// show replaces the page. Banners have a place of their own, so that they
// can change without touching anything else.
function show(content, float) {
  tip.hidden = true;
  main.replaceChildren(h('div.scroll', { onscroll: () => { tip.hidden = true; } }, h('div', { id: 'banners' }), content), ...(float ? [float] : []));
  banners();
}

function banners() {
  const s = state.status, to = $('banners');
  if (!to) return;
  const wanted = [
    !s.settled && ['settle', 'Extirpate works best from your Applications folder.', 'Move It There', settle],
    s.access === 'off' && state.view !== 'access' && !$('welcome') && ['access', 'macOS is hiding some files from Extirpate, so sizes are too low and it can’t remove everything.', 'Fix This…', () => go('access')],
    s.vault > 0 && ['vault', `An earlier version of Extirpate still holds ${bytes(s.vault)} it kept for “undo”.`, 'Move to the Trash', retireVault],
  ].filter(Boolean);
  const key = wanted.map((w) => w[1]).join('|');
  if (to.dataset.key === key) return;
  to.dataset.key = key;
  to.replaceChildren(...wanted.map(([, text, label, act]) => h('div.warning', { role: 'status' }, h('span', {}, text), h('button.btn', { onclick: act }, label))));
}

async function settle() {
  try { await api('settle', {}); show(h('div.wait', {}, h('h1', {}, 'Moving…'), h('p.soft', {}, 'Extirpate will open again by itself.'))); }
  catch (e) { tell('Could not move Extirpate', e.message); }
}

async function retireVault() {
  try { await api('vault', {}); toast('Moved to the Trash.'); }
  catch (e) { tell('Not everything was moved', e.message); }
  checkStatus().catch(() => {});
}

const section = (title, cells, extra) => [h('div.caption', {}, h('h2', {}, title), extra), h('div.card', {}, cells)];
const cell = (title, text, ...right) => h('div.cell', {}, h('div', {}, h('h3', {}, title), text && h('p', {}, text)), right);
const openTrash = () => api('trash', {}).catch((e) => tell('Could not open the Trash', e.message));

function reveal(path) {
  return h('button.text.quiet', { 'aria-label': 'Show in Finder: ' + path, onclick: () => api('reveal', { path }).catch((e) => tell('Could not show the file', e.message)) }, 'Show in Finder');
}

// ---------- sidebar ----------

const NAV = {
  apps: ['Apps', 'M4 4h5v5H4zM11 4h5v5h-5zM4 11h5v5H4zM11 11h5v5h-5z'],
  storage: ['Storage', 'M4 4h12v12H4zM4 9.5h12M10 9.5V16'],
  leftovers: ['Leftovers', 'M5 3h6l4 4v10H5zM11 3v4h4'],
  settings: ['Settings', 'M3 6h8m4 0h2M3 14h2m4 0h8M13 4.2v3.6M7 12.2v3.6'],
};

function renderSidebar() {
  const at = { app: 'apps', result: 'apps', access: 'settings' }[state.view] ?? state.view;
  $('nav').replaceChildren(...Object.entries(NAV).map(([v, [name, path]]) => h('button', { 'aria-current': at === v && 'page', onclick: () => go(v) }, glyph(path), name)));
  renderScanning();
}

// renderScanning is the small sign, on every page, that apps are being scanned.
function renderScanning() {
  const v = state.survey, box = $('scanning');
  box.hidden = !v.running || !!$('first'); // the first scan has a page of its own
  if (box.hidden) return;
  if (!box.firstChild) box.append(h('p', { role: 'status' }), h('div.track', {}, h('i')), h('p.soft'));
  const [title, track, now] = box.children;
  title.textContent = v.total ? `Scanning apps: ${v.done} of ${v.total}` : 'Looking for apps';
  track.firstChild.style.width = (v.total ? 100 * v.done / v.total : 0) + '%';
  now.textContent = v.now[0] ?? ' ';
}

// ---------- sizes ----------

const full = (a) => { const f = state.sizes[a.path]; return f ? f.app + f.files : null; };
const mine = () => (state.apps ?? []).filter((a) => !a.system && !a.nested);

async function loadApps() {
  state.apps = await api('apps');
  for (const p of state.picked) if (!mine().some((a) => a.path === p)) state.picked.delete(p);
  state.order = null;
}

// follow keeps the sizes on screen up to date while apps are being scanned.
let following = false;
async function follow() {
  if (following) return;
  following = true;
  try {
    for (;;) {
      const v = await api('survey'), was = state.survey;
      state.sizes = v.sizes;
      state.survey = v;
      renderScanning();
      if (state.view === 'apps' && !state.working && !state.job) {
        if (!$('rows') && !$('first')) renderApps();
        else if (was.running && !v.running) { state.order = null; renderApps(); }
        else (($('first') && firstUpdate) || appsUpdate)();
      }
      if (!v.running) break;
      await new Promise((ok) => setTimeout(ok, 700));
    }
  } catch { /* the next look at the status tries again */ } finally { following = false; }
  if (state.survey.finished && !state.disk?.shares) measureQuietly();
}

async function scanAll(all = false) {
  try { state.survey = await api('survey', { all }); state.sizes = state.survey.sizes; } catch (e) { return tell('Could not scan', e.message); }
  renderScanning();
  follow();
}

// The storage diagram fills in by itself once the apps are done.
let measuring = false;
async function measureQuietly() {
  if (measuring || state.working || state.status.access === 'off') return;
  measuring = true;
  try { state.disk = await api('disk/measure', { quiet: true }); drawDisk(); } catch { /* the Storage page says why */ } finally { measuring = false; }
}

// ---------- the first scan ----------

function renderWelcome() {
  show(h('div.wait.wide', { id: 'welcome' }, logo(), h('h1', {}, 'Let Extirpate see everything first'),
    h('p.soft', {}, 'macOS hides much of what apps store until you turn on Full Disk Access. Without it, sizes come out too low and files get left behind.'),
    h('div.buttons.center', {}, h('button.btn', { onclick: () => { scanAll(); renderFirst(); } }, 'Scan Without It'), h('button.btn.main', { onclick: () => go('access') }, 'Turn It On…'))));
}

let firstUpdate = null;
function renderFirst() {
  const fill = h('i'), text = h('p', { role: 'status' }), now = h('p.soft'), sum = h('p.total.num'), top = h('div.card');
  show(h('div.wait.wide', { id: 'first' }, logo(), h('h1', {}, 'Scanning every app on your Mac'),
    h('p.soft', {}, 'This happens once and can take several minutes. Extirpate looks for everything each app has stored, wherever it is.'),
    h('div.track.long', {}, fill), text, now, sum, top,
    h('div.buttons.center', {}, h('button.btn', { onclick: () => { state.browsing = true; renderApps(); } }, 'Look Around Meanwhile'))));
  const rows = new Map();
  firstUpdate = () => {
    const v = state.survey, known = mine().filter((a) => full(a) !== null).sort((a, b) => full(b) - full(a)).slice(0, 6);
    fill.style.width = (v.total ? 100 * v.done / v.total : 0) + '%';
    text.textContent = v.total ? `${v.done} of ${count(v.total, 'app')}` : 'Looking for apps…';
    now.textContent = v.now.length ? 'Now: ' + v.now.join(', ') : ' ';
    sum.textContent = v.done ? `${bytes(mine().reduce((n, a) => n + (full(a) ?? 0), 0))} found so far` : ' ';
    top.hidden = !known.length;
    top.replaceChildren(...known.map((a) => {
      if (!rows.has(a.path)) rows.set(a.path, h('div.cell', {}, icon(a), h('div', {}, h('h3', {}, a.name), h('p')), h('span.num')));
      const row = rows.get(a.path);
      row.children[1].lastChild.textContent = split(a);
      row.lastChild.textContent = bytes(full(a));
      return row;
    }));
  };
  firstUpdate();
  renderScanning();
}

const split = (a) => { const f = state.sizes[a.path]; return (f.files ? `App ${bytes(f.app)} + its files ${bytes(f.files)}` : `App ${bytes(f.app)}`) + (f.unsure > 5e6 ? ` · ${bytes(f.unsure)} more may be its` : ''); };

// ---------- apps ----------

const FILTER = {
  all: ['All apps', () => true],
  stale: ['Not opened in six months', isStale],
  intel: ['Made for Intel Macs', isIntel],
  stray: ['Outside Applications', (a) => a.stray],
  system: ['Comes with your Mac', null],
  nested: ['Inside other apps', null],
};
const FIXED = {
  system: null,
  nested: 'These belong to another app, or are on another disk. They go when you uninstall the app they came with.',
};

function visible() {
  const q = state.query.trim().toLowerCase(), pool = state.filter in FIXED ? state.apps.filter((a) => a[state.filter]) : mine().filter(FILTER[state.filter][1]);
  const rows = pool.filter((a) => !q || a.name.toLowerCase().includes(q) || a.bundleId.toLowerCase().includes(q));
  // While apps are being scanned their order stays put, so nothing jumps
  // from under the pointer.
  if (!state.order) {
    const by = { size: (a, b) => (full(b) ?? -1) - (full(a) ?? -1), name: () => 0, used: (a, b) => new Date(a.lastUsed ?? 0) - new Date(b.lastUsed ?? 0) }[state.sort];
    state.order = new Map([...state.apps].sort((a, b) => by(a, b) || a.name.localeCompare(b.name)).map((a, i) => [a.path, i]));
  }
  return rows.sort((a, b) => state.order.get(a.path) - state.order.get(b.path));
}

let appsUpdate = () => {};
function renderApps() {
  if (!state.apps) return show(h('div.wait', { role: 'status' }, h('h1', {}, 'Looking for apps…')));
  const v = state.survey;
  if (!v.finished && !state.browsing) return v.running ? renderFirst() : state.status.access === 'off' ? renderWelcome() : (scanAll(), renderFirst());

  const lede = h('p.lede'), rows = h('div', { id: 'rows' }), float = h('div.float', { hidden: true }), made = new Map();
  const search = h('input', { id: 'search', type: 'search', placeholder: 'Search', 'aria-label': 'Search apps', autocomplete: 'off', spellcheck: false, value: state.query, oninput: () => { state.query = search.value; fill(); } });
  const choose = (label, options, on, change) => h('select', { 'aria-label': label, onchange: (e) => { change(e.target.value); state.order = null; fill(); } }, options.map(([k, t]) => h('option', { value: k, selected: k === on }, t)));

  const row = (a) => {
    const box = h('input', { type: 'checkbox', 'aria-label': 'Select ' + a.name, onchange: () => { box.checked ? state.picked.add(a.path) : state.picked.delete(a.path); update(); } });
    const what = h('p'), size = h('b.num'), app = h('i.k-app'), files = h('i.k-data'), fixed = a.system || a.nested;
    const el = h('div.cell.app', { 'data-path': a.path }, !fixed && box, h(fixed ? 'div.open' : 'button.open', { onclick: fixed ? null : () => openApp(a), 'aria-label': fixed ? null : 'Open ' + a.name },
      icon(a), h('span.name', {}, h('b', {}, a.name), what), h('span.meter', { 'aria-hidden': 'true' }, app, files), size, fixed ? lock(a.system ? 'Part of macOS' : 'Part of another app') : h('span.chevron', { 'aria-hidden': 'true' }, '›')));
    const set = (most) => {
      const f = state.sizes[a.path], n = full(a);
      box.checked = state.picked.has(a.path);
      put(what, [n === null ? (v.running || state.survey.running ? 'Waiting to be scanned' : 'Not scanned yet') : split(a), a.nested ? whereabouts(a) : used(a), isIntel(a) && 'Intel', a.stray && 'Outside Applications'].filter(Boolean).join(' · '));
      put(size, n === null ? '–' : bytes(n));
      const k = n === null ? 0 : 100 / Math.max(most, n);
      app.style.width = k * (f?.app ?? 0) + '%';
      files.style.width = k * (f?.files ?? 0) + '%';
    };
    return { el, set };
  };
  const update = appsUpdate = () => {
    const all = mine(), known = all.filter((a) => full(a) !== null), sum = (k) => known.reduce((n, a) => n + state.sizes[a.path][k], 0);
    put(lede, !known.length ? `${count(all.length, 'app')} found. Their sizes appear as they are scanned.` : `${count(all.length, 'app')} take up ${bytes(sum('app') + sum('files'))}: ${bytes(sum('app'))} for the apps themselves and ${bytes(sum('files'))} for files they keep elsewhere.` + (state.survey.partial ? ' Some files are hidden, so the real numbers are higher.' : ''));
    const most = Math.max(1, ...known.map(full));
    for (const el of rows.querySelectorAll('[data-path]')) made.get(el.dataset.path)?.set(most);
    const on = all.filter((a) => state.picked.has(a.path));
    float.hidden = !on.length;
    main.classList.toggle('floating', on.length > 0);
    float.replaceChildren(h('span.num', {}, `${count(on.length, 'app')} · ${bytes(on.reduce((n, a) => n + (full(a) ?? 0), 0))}`),
      h('button.btn', { onclick: () => { state.picked.clear(); update(); } }, 'Clear'), h('button.btn.red', { onclick: () => scanPicked(on).catch((e) => problem('Could not scan', e)) }, 'Uninstall…'));
  };
  // What can't be uninstalled is listed too, because it takes up space.
  const built = (few) => {
    const q = state.query.trim().toLowerCase(), d = state.disk;
    const list = state.apps.filter((a) => a.system && (!q || a.name.toLowerCase().includes(q))).sort((a, b) => (full(b) ?? -1) - (full(a) ?? -1) || a.name.localeCompare(b.name));
    const os = d?.system > 0 && (!q || 'macos'.includes(q)) && h('div.cell.app', {}, h('div.open', {}, apple(), h('span.name', {}, h('b', {}, d.os || 'macOS'), h('p', {}, 'Your Mac can’t run without it')),
      h('span.meter', { 'aria-hidden': 'true' }, h('i.k-system')), h('b.num', {}, bytes(d.system)), lock('macOS itself')));
    if (os) os.querySelector('.meter i').style.width = '100%';
    if (!os && !list.length) return [];
    for (const a of list) if (!made.has(a.path)) made.set(a.path, row(a));
    const shown = few ? list.slice(0, 5) : list, slot = h('div', {});
    slot.append(...section('Comes with your Mac', [os, shown.map((a) => made.get(a.path).el),
      list.length > shown.length && h('div.cell', {}, h('button.text', { onclick: () => { slot.replaceWith(...built(false)); update(); } }, `Show ${list.length - shown.length} more`))], h('span.soft', {}, 'Can’t be uninstalled')));
    return [slot];
  };
  const fill = () => {
    const q = state.query.trim();
    if (state.filter === 'system') { rows.replaceChildren(...built(false)); return update(); }
    const list = visible();
    for (const a of list) if (!made.has(a.path)) made.set(a.path, row(a));
    rows.replaceChildren(...(FIXED[state.filter] ? [h('p.lede', {}, FIXED[state.filter])] : []), list.length ? h('div.card', {}, list.map((a) => made.get(a.path).el))
      : h('div.card', {}, q ? cell(`No app matches “${q}”`, 'If you deleted it already, its files may still be here.', h('button.btn', { onclick: () => findDeleted(q) }, 'Look for Its Files')) : cell('No apps here', null)), ...(state.filter === 'all' ? built(!q) : []));
    update();
  };
  show([h('h1', {}, 'Apps'), lede, h('div.card.pad', { id: 'disk' }), notices(),
    h('div.tools', { id: 'tools' }, search, choose('Show', Object.entries(FILTER).map(([k, [t]]) => [k, t]), state.filter, (x) => { state.filter = x; }),
      choose('Sort by', [['size', 'Largest first'], ['name', 'By name'], ['used', 'Longest unused first']], state.sort, (x) => { state.sort = x; })), rows], float);
  renderScanning();
  drawDisk();
  if (!state.disk) api('disk').then((d) => { state.disk ??= d; drawDisk(); if (rows.isConnected) fill(); }).catch(() => {});
  fill();
}

// put changes text only when it differs, which spares the page a redraw.
const put = (el, text) => { if (el.textContent !== text) el.textContent = text; };
const whereabouts = (a) => a.path.slice(0, a.path.lastIndexOf('/')).replace(state.disk?.home ?? '\0', '~');

function drawDisk() {
  const box = $('disk');
  if (state.disk?.total) $('room').textContent = `${bytes(state.disk.free + (state.disk.spare ?? 0))} available`;
  if (!box) return;
  box.hidden = !state.disk?.total;
  if (box.hidden) return;
  const here = state.view === 'storage';
  const on = here && state.folder?.startsWith('kind:') ? state.folder.slice(5) : null;
  const choose = here ? (k) => openPlace(on === k ? state.disk.root : 'kind:' + k) : (k) => { state.folder = 'kind:' + k; go('storage'); };
  box.replaceChildren(diskBar(state.disk, choose, on), ...(here ? [] : [h('div.more', {}, h('button.text', { onclick: () => go('storage') }, state.disk.shares ? 'Look Inside' : 'See What Uses It'))]));
}

// notices are apps thrown away in Finder, which leaves their files behind.
function notices() {
  const thrown = state.status.trashed;
  return thrown.length > 0 && section('Only half removed', thrown.map((a) => h('div.cell', {}, icon(a), h('div', {}, h('h3', {}, a.name),
    h('p', {}, 'You put the app in the Trash, but its other files are still on this Mac.')),
  h('button.btn', { 'aria-label': 'Find files of ' + a.name, onclick: () => openApp(a) }, 'Find Its Files'))));
}

// ---------- scanning one app ----------

function cancelJob() { state.job?.abort(); state.job = null; }

// watch runs a job with live progress. It returns null if it was cancelled.
async function watch(title, subject, path, body, onCancel) {
  cancelJob();
  const job = state.job = new AbortController();
  let done = 0, page = null;
  const fill = h('i'), text = h('p', { role: 'status' }, 'Starting…'), tally = h('p.soft.num', {}, '\u00a0');
  // Something that is ready at once should not flash a progress page.
  const appear = () => {
    page = h('div.wait', {}, subject && icon(subject, true), h('h1', {}, title), h('div.track', {}, fill), text, tally,
      onCancel && h('p', {}, h('button.btn', { onclick: () => { cancelJob(); onCancel(); } }, 'Cancel')));
    show(page);
  };
  const late = setTimeout(appear, state.working ? 0 : 150);
  const poll = setInterval(async () => {
    try {
      const p = await api('progress', undefined, job.signal);
      if (!p.text) return;
      done = Math.max(done, p.part);
      fill.style.width = 100 * done + '%';
      put(text, p.text);
      put(tally, p.looked ? `${count(p.looked, 'item')} checked` : '\u00a0');
    } catch { /* the job itself reports problems */ }
  }, 300);
  try { return await api(path, body, job.signal); }
  catch (e) { if (job.signal.aborted) return null; throw e; }
  finally { clearTimeout(late); clearInterval(poll); if (state.job === job) state.job = null; }
}

async function openApp(a, fresh = false) {
  if (state.working) return;
  state.view = 'app'; state.app = a;
  renderSidebar();
  try {
    const scan = await watch(`Scanning ${a.name}`, a, 'scan', { path: a.path, fresh }, () => go('apps'));
    if (!scan || state.app !== a) return;
    review({ ...scan, name: a.name, app: a, back: () => go('apps') });
    if (fresh) follow();
  } catch (e) { if (state.app === a) problem('Could not scan this app', e); }
}

async function findDeleted(q) {
  state.view = 'app'; state.app = null;
  renderSidebar();
  try {
    const s = await watch(`Looking for ${q}`, null, 'search', { query: q }, () => go('apps'));
    if (s) review({ ...s, name: q, back: () => go('apps'), title: s.findings.length ? `Possible files of ${q}` : `Nothing found for ${q}`,
      intro: s.findings.length ? 'A name alone proves little, so nothing is ticked. Tick what you recognize.' : 'No file on this Mac carries that name.' });
  } catch (e) { await go('apps'); tell('Could not search', e.message); }
}

const problem = (title, e) => show(h('div.wait', { role: 'alert' }, h('h1', {}, title), h('p.soft', {}, e.message), h('p', {}, h('button.btn', { onclick: () => go('apps') }, 'Back to Apps'))));

// ---------- what was found ----------

const byKind = (fs) => Object.keys(CATEGORY).map((c) => [c, fs.filter((f) => f.category === c)]).filter(([, g]) => g.length);

// review lists what can go. s is a report plus {name, app?, back?, title?, intro?}.
function review(s) {
  const fs = s.findings, chosen = new Set(fs.filter((f) => f.selected).map((f) => f.path));
  const sure = s.app ? fs.filter((f) => f.confidence !== 'possible') : fs, unsure = s.app ? fs.filter((f) => f.confidence === 'possible') : [];
  const chart = h('div.card.pad'), float = h('div.float'), syncs = [];
  const refresh = () => {
    syncs.forEach((f) => f());
    const picked = fs.filter((f) => chosen.has(f.path)), keepsApp = s.app && !s.app.trashed && !chosen.has(s.app.path);
    if (sure.length && s.app) chart.replaceChildren(...storage(byKind(sure), chosen, picked));
    float.replaceChildren(h('span.num', {}, `${picked.length} of ${count(fs.length, 'item')} · ${bytes(total(picked))}`),
      h('button.btn.red', { disabled: !picked.length, onclick: () => confirmRemoval(s, picked, keepsApp) }, s.app && !keepsApp && !s.app.trashed ? 'Uninstall…' : 'Remove…'));
  };
  show([
    s.back && h('div.back', {}, h('button.text', { onclick: s.back }, '‹ Back')),
    s.app ? appHead(s.app, s.app.path) : [h('h1', {}, s.title), h('p.lede', {}, s.intro)],
    s.app && sure.length ? chart : null,
    s.hidden?.length > 0 && h('div.warning', {}, h('span', {}, `macOS did not let Extirpate look inside ${s.hidden.slice(0, 3).join(', ')}${s.hidden.length > 3 ? ` and ${count(s.hidden.length - 3, 'other folder')}` : ''}. There may be more.`),
      h('button.btn', { onclick: () => go('access') }, 'Fix This…')),
    s.warnings?.map((w) => h('p.warning', {}, w)),
    s.files ? group('files', sure, chosen, refresh, syncs, 'Everything here') : byKind(sure).map(([c, g]) => group(c, g, chosen, refresh, syncs, CATEGORY[c])),
    unsure.length > 0 && [group('unsure', unsure, chosen, refresh, syncs, `Might belong to ${s.name}`), h('p.note', {}, 'These stay unless you tick them, because another app or macOS may need them.')],
    s.app && !fs.length && h('div.card', {}, cell('Nothing left', 'No other file on this Mac belongs to it.')),
    s.kept?.length > 0 && section('Extirpate leaves these alone', s.kept.map((k) => h('div.cell', {}, h('div', {}, h('div.path', {}, k.what), h('p', {}, k.why))))),
    s.looked > 0 && h('p.note', {}, `Checked ${count(s.looked, 'item')} on this Mac. `, s.app && h('button.text', { onclick: () => openApp(s.app, true) }, 'Scan Again')),
  ], fs.length ? float : null);
  main.classList.toggle('floating', fs.length > 0);
  refresh();
}

function appHead(a) {
  const kind = a.ios ? 'iPhone or iPad app' : isIntel(a) ? 'Made for Intel, runs through Rosetta' : null;
  return h('header.head', {}, icon(a, true), h('div', {}, h('h1', {}, a.name),
    h('p.soft', {}, [a.version && 'Version ' + a.version, a.trashed ? 'In the Trash' : used(a)].filter(Boolean).join(' · '), kind && h('span.tag', {}, kind))));
}

function storage(groups, chosen, picked) {
  const all = groups.flatMap(([, g]) => g);
  const bar = h('div.bar', { role: 'img', 'aria-label': groups.map(([c, g]) => `${CATEGORY[c]} ${bytes(total(g))}`).join(', ') },
    groups.map(([c, g]) => {
      const on = g.some((f) => chosen.has(f.path));
      const part = h('i.k-' + c + (on ? '' : '.off'), {
        onmousemove: (e) => hint(e, `${CATEGORY[c]}: ${bytes(total(g))}, ${count(g.length, 'item')}`), onmouseleave: () => { tip.hidden = true; },
      });
      part.style.flex = `${Math.max(total(g), 1)} 1 0`;
      return part;
    }));
  return [h('p.total.num', {}, bytes(total(all)) + ' ', h('small.soft', {}, 'in all' + (total(picked) === total(all) ? '' : `, ${bytes(total(picked))} ticked`))), bar,
    h('div.legend', {}, groups.map(([c, g]) => h('span', {}, h('i.dot.k-' + c), CATEGORY[c], h('span.soft.num', {}, bytes(total(g))))))];
}

function hint(e, text) {
  tip.textContent = text;
  tip.hidden = false;
  tip.style.left = Math.min(e.clientX + 12, innerWidth - tip.offsetWidth - 8) + 'px';
  tip.style.top = e.clientY + 16 + 'px';
}

function group(c, fs, chosen, changed, syncs, title) {
  const all = h('input', { type: 'checkbox', 'aria-label': 'Select all: ' + title });
  const boxes = [];
  const set = (f, on) => (on ? chosen.add(f.path) : chosen.delete(f.path));
  all.onchange = () => { fs.forEach((f) => set(f, all.checked)); changed(); };
  syncs.push(() => {
    const n = fs.filter((f) => chosen.has(f.path)).length;
    all.checked = n === fs.length;
    all.indeterminate = n > 0 && n < fs.length;
    boxes.forEach((b, i) => { b.checked = chosen.has(fs[i].path); });
  });
  return h('section', { id: 'g-' + c }, h('div.caption', {}, all, h('h2', {}, title), h('span.num.soft', {}, bytes(total(fs)))),
    h('div.card', {}, fs.map((f) => {
      const box = h('input', { type: 'checkbox', 'aria-label': f.display, onchange: (e) => { set(f, e.target.checked); changed(); } });
      boxes.push(box);
      return h('div.cell.find', {}, box, h('div', {}, h('div.path', {}, f.display),
        h('div.why', {}, f.reason && sentence(f.reason), f.admin && ' Needs your password.', f.note && h('em', {}, ' ' + sentence(f.note)))),
      reveal(f.path), h('span.num.soft', {}, bytes(f.size)));
    })));
}


// ---------- removing ----------

async function confirmRemoval(s, picked, keepsApp) {
  const documents = picked.some((f) => f.note?.startsWith('Contains documents')), whole = s.app && !keepsApp && !s.app.trashed;
  const passwords = whole && s.secrets?.length > 0 && tick(`Also delete ${count(s.secrets.length, 'password')} it saved. Passwords don’t go to the Trash, so this can’t be undone.`);
  const n = `${count(picked.length, 'item')} (${bytes(total(picked))})`, gone = s.key === 'clean:trash';
  const ok = await sheet(gone ? 'Delete these for good?' : whole ? `Uninstall ${s.name}?` : 'Move these to the Trash?', [
    gone ? `${n} will be deleted from the Trash. This can’t be undone.`
      : keepsApp ? `${s.name} itself stays. ${n} it created will be moved to the Trash, so it starts like new.`
        : whole ? `${n} will be moved to the Trash.` : `${n} will be moved there.`,
    whole && s.app.running && `${s.name} is open and will be closed first.`,
    documents && 'This includes documents kept inside the app. Copy out anything you want first.',
    passwords?.el,
  ], [['Cancel', null], [gone ? 'Delete' : 'Move to Trash', true, 'red']]);
  if (!ok) return;
  const req = { key: s.key, paths: picked.map((f) => f.path), passwords: !!passwords?.box?.checked };
  let r;
  try { r = await removal(whole ? `Uninstalling ${s.name}` : gone ? 'Deleting' : 'Moving to the Trash', req, s); }
  catch (e) { review(s); return tell('Nothing changed', e.message); }
  if (!r) return review(s);
  if (s.files) return deleted(r, s.back);
  state.app = null;
  refreshApps();
  result({ record: r, left: r.left, name: s.name, keepsApp, whole });
}

// refreshApps follows up on a removal in the background.
const refreshApps = () => loadApps().then(checkStatus).then(() => { follow(); if (state.view === 'apps' && !state.job) renderApps(); }).catch(() => {});

// deleted goes back to where files were chosen, and says how it went.
async function deleted(r, back) {
  const failed = r.items.filter((i) => i.state === 'failed'), done = r.items.filter((i) => i.state === 'moved' || i.state === 'purged');
  const size = bytes(done.reduce((n, i) => n + i.size, 0));
  await back();
  if (failed.length) tell(`${count(failed.length, 'item')} could not be removed`, failed.slice(0, 6).map((i) => `${i.display}: ${i.error}`));
  else toast(r.held ? `${count(done.length, 'item')} moved to the Trash. Empty it to free ${size}.` : `${count(done.length, 'item')} deleted (${size}).`);
}

function busyPage(title, text = 'macOS may ask for your password.') {
  show(h('div.wait', { role: 'status' }, h('h1', {}, title + '…'), h('p.soft', {}, text)));
}

// removal resolves to the record, or null if the person kept a stubborn app.
async function removal(title, req, s) {
  const run = (more) => watch(title, s.app, 'remove', { ...req, ...more });
  state.working = true;
  main.classList.remove('floating');
  try { return await run(); }
  catch (e) {
    if (!e.running) throw e;
    const force = await sheet(`${s.name} is still open`, 'It didn’t quit when asked, so it may have unsaved work. Save that first, or force it to quit and lose the changes.',
      [['Cancel', null], ['Force Quit', true, 'red']]);
    return force ? await run({ force: true }) : null;
  } finally { state.working = false; }
}

const MARK = (big) => h('span.mark' + (big ? '.big' : ''), { 'aria-hidden': 'true' }, '✓');

// inTrash is the line that says where things went, and offers to finish.
function inTrash(records, again) {
  const held = records.reduce((n, r) => n + r.held, 0);
  if (!held) return cell('Deleted', 'Nothing of it is in the Trash any more.');
  const erase = async () => {
    if (!await sheet('Delete for good?', `${bytes(held)} will be deleted from the Trash. Other things in the Trash stay. This can’t be undone.`, [['Cancel', null], ['Delete', true, 'red']])) return;
    state.working = true;
    busyPage('Deleting');
    const out = [], trouble = [];
    for (const r of records) {
      try {
        const now = await api('erase', { id: r.id });
        out.push(now);
        const stuck = now.items.filter((i) => i.state === 'moved' && i.error);
        if (now.error) trouble.push(sentence(now.error)); else if (stuck.length) trouble.push(`${stuck[0].display}: ${stuck[0].error}`);
      } catch (e) { out.push(r); trouble.push(e.message); }
    }
    state.working = false;
    again(out);
    if (trouble.length) tell('Not everything was deleted', [...trouble.slice(0, 5), 'You can also empty the Trash in Finder.']);
  };
  return h('div.cell', {}, h('div', {}, h('h3', {}, `${bytes(held)} is in the Trash`), h('p', {}, 'Empty the Trash to free the space. To get something back, open the Trash, right-click it and choose Put Back.')),
    h('div.buttons', {}, h('button.btn', { onclick: openTrash }, 'Open Trash'), h('button.btn', { onclick: erase }, 'Delete for Good…')));
}

// result shows one removal: what is gone, and what is left to decide.
// d is {record, left, name, keepsApp?, back?}.
function result(d) {
  state.view = 'result';
  renderSidebar();
  const { record: r, left } = d, open = left?.findings ?? [];
  const failed = r.items.filter((i) => i.state === 'failed' && !open.some((f) => f.path === i.path)), late = r.items.filter((i) => i.late && i.state !== 'failed');
  const clean = !r.error && !failed.length && r.gone === r.all, went = r.items.filter((i) => i.state !== 'failed');
  const chosen = new Set(open.filter((f) => f.selected).map((f) => f.path)), syncs = [], float = h('div.float');
  const picked = () => open.filter((f) => chosen.has(f.path));
  const refresh = () => {
    syncs.forEach((f) => f());
    float.replaceChildren(h('span.num', {}, `${picked().length} of ${count(open.length, 'item')} · ${bytes(total(picked()))}`),
      h('button.btn.red', { disabled: !picked().length, onclick: remove }, 'Move to Trash'));
  };
  const remove = async () => {
    const fs = picked();
    float.replaceChildren(h('span.spin'), h('span', { role: 'status' }, 'Moving to the Trash…'));
    state.working = true;
    try {
      const now = await api('more', { id: r.id, paths: fs.map((f) => f.path) }), gone = new Set(now.items.filter((i) => i.state !== 'failed').map((i) => i.path));
      state.working = false;
      result({ ...d, record: now, left: { ...left, findings: open.filter((f) => !(chosen.has(f.path) && gone.has(f.path))) } });
    } catch (e) { state.working = false; refresh(); tell('Nothing more was removed', e.message); }
  };
  show([
    h('div.back', {}, h('button.text', { onclick: d.back ?? (() => go('apps')) }, d.back ? '‹ Back' : '‹ Apps')),
    h('header.head', {}, clean && MARK(true), h('div', {},
      h('h1', {}, r.error ? 'Stopped part-way' : d.keepsApp ? `Files of ${d.name} were removed` : `${d.name} is gone`),
      h('p.soft', {}, r.gone === r.all ? `${count(r.all, 'item')} removed, and each one checked.` : `${r.gone} of ${count(r.all, 'item')} removed.`))),
    r.error && h('p.warning', {}, sentence(r.error)),
    h('div.card', {},
      left && h('div.cell', {}, open.length ? null : MARK(), h('div', {}, h('h3', {}, open.length ? `${count(open.length, 'item')} left for you to decide` : 'Searched again: nothing is left'),
        h('p', {}, open.length ? 'Listed below. Another app may need them, or you left them unticked.' : left.looked ? `Went through ${count(left.looked, 'item')} on this Mac.` : ''))),
      late.length > 0 && h('div.cell', {}, MARK(), h('div', {}, h('h3', {}, `${count(late.length, 'more item')} turned up afterwards and went too`), late.slice(0, 5).map((i) => h('p.path', {}, i.display)))),
      r.passwords > 0 && cell(`${count(r.passwords, 'saved password')} deleted`),
      went.length > 0 && inTrash([r], ([now]) => result({ ...d, record: { ...now, left: undefined } }))),
    left?.warnings?.map((w) => h('p.warning', {}, w)),
    left?.hidden?.length > 0 && h('div.warning', {}, h('span', {}, `macOS did not let Extirpate look inside ${count(left.hidden.length, 'folder')}, so it can’t be sure about those.`), h('button.btn', { onclick: () => go('access') }, 'Fix This…')),
    failed.length > 0 && section(`${count(failed.length, 'item')} could not be removed`, failed.map((i) => h('div.cell', {}, h('div', {}, h('div.path', {}, i.display), h('p', {}, i.error && sentence(i.error)))))),
    open.length > 0 && group('unsure', open, chosen, refresh, syncs, `Might belong to ${d.name}`),
    went.length > 0 && h('details', {}, h('summary', {}, `Everything that was removed (${went.length})`),
      h('div.card', {}, went.map((i) => h('div.cell', {}, h('div.path', {}, i.display), h('span.num.soft', {}, bytes(i.size)))))),
  ], open.length ? float : null);
  main.classList.toggle('floating', open.length > 0);
  refresh();
}

// ---------- several apps at once ----------

async function scanPicked(apps) {
  state.view = 'app';
  renderSidebar();
  const scans = [];
  for (const [i, a] of apps.entries()) {
    const s = await watch(`Scanning ${a.name} (${i + 1} of ${apps.length})`, a, 'scan', { path: a.path }, () => go('apps'));
    if (!s) return;
    scans.push({ ...s, name: a.name, app: a, picked: s.findings.filter((f) => f.selected) });
  }
  if (scans.length === 1) { state.picked.clear(); return review({ ...scans[0], back: () => go('apps') }); }
  // Two apps being removed together may both claim a file; it goes with the first.
  const seen = new Set();
  for (const s of scans) s.picked = s.picked.filter((f) => !seen.has(f.path) && seen.add(f.path));
  const sum = scans.reduce((n, s) => n + total(s.picked), 0);
  show([h('div.back', {}, h('button.text', { onclick: () => go('apps') }, '‹ Back')), h('h1', {}, `Uninstall ${count(scans.length, 'app')}`),
    h('p.lede', {}, 'Each app and everything that is certainly its own goes to the Trash. Anything doubtful stays, and you can decide about it afterwards.'),
    scans.flatMap((s) => (s.warnings ?? []).map((w) => h('p.warning', {}, `${s.name}: ${w}`))),
    h('div.card', {}, scans.map((s) => h('div.cell', {}, icon(s.app), h('div', {}, h('h3', {}, s.name),
      h('p', {}, count(s.picked.length, 'item') + (s.picked.some((f) => f.note?.startsWith('Contains documents')) ? ', including documents kept inside the app' : ''))),
    h('span.num.soft', {}, bytes(total(s.picked))))))],
  h('div.float', {}, h('span.num', {}, `${count(scans.length, 'app')} · ${bytes(sum)}`), h('button.btn.red', { onclick: () => removePicked(scans) }, 'Move to Trash')));
  main.classList.add('floating');
}

async function removePicked(scans) {
  const done = [];
  for (const [i, s] of scans.entries()) {
    const d = { name: s.name };
    try {
      d.record = await removal(`Uninstalling ${s.name} (${i + 1} of ${scans.length})`, { key: s.key, paths: s.picked.map((f) => f.path) }, s);
      d.left = d.record?.left;
      if (!d.record) d.error = 'You kept it open.';
    } catch (e) { d.error = e.message; }
    done.push(d);
  }
  state.picked.clear();
  refreshApps();
  results(done);
}

function results(done) {
  state.view = 'result';
  renderSidebar();
  const went = done.filter((d) => d.record), fine = went.filter((d) => !d.record.error);
  const say = ({ record: r, left, error }) => (!r ? error : r.error ? sentence(r.error) : (r.gone === r.all ? `${count(r.all, 'item')} removed. ` : `${r.gone} of ${count(r.all, 'item')} removed. `)
    + (left?.findings.length ? `${count(left.findings.length, 'item')} left for you to decide.` : 'Searched again: nothing is left.'));
  show([h('div.back', {}, h('button.text', { onclick: () => go('apps') }, '‹ Apps')), h('h1', {}, `${fine.length} of ${count(done.length, 'app')} removed`), h('p.lede', {}, 'Each app was searched for again afterwards.'),
    h('div.card', {}, went.length > 0 && inTrash(went.map((d) => d.record), (now) => results(done.map((d) => (d.record ? { ...d, record: now[went.indexOf(d)] } : d)))),
      done.map((d) => h('div.cell', { 'data-name': d.name }, d.record && !d.record.error && d.record.gone === d.record.all && !d.left?.findings.length ? MARK() : null,
        h('div', {}, h('h3', {}, d.name), h('p', {}, say(d))),
        d.record && h('button.btn', { 'aria-label': 'Details of ' + d.name, onclick: () => result({ ...d, back: () => results(done) }) }, 'Details')))),
  ]);
}

// ---------- leftovers ----------

async function renderLeftovers() {
  const slot = h('div', {}, section('Files without an app', h('div.cell', {}, h('span.spin'), h('div', { role: 'status' }, 'Looking…')))), past = h('div');
  show([h('h1', {}, 'Leftovers'), h('p.lede', {}, 'Files from apps that are no longer on this Mac.'), notices(), slot, past]);
  api('removed').then((rs) => {
    if (past.isConnected && rs.length) past.replaceChildren(...section('Apps you removed with Extirpate', rs.map((r) => cell(r.name, new Date(r.when).toLocaleDateString(undefined, { dateStyle: 'medium' }) + (r.held ? ` · ${bytes(r.held)} still in the Trash` : ''),
      h('button.btn', { 'aria-label': 'Search again for ' + r.name, onclick: () => scanAgain(r) }, 'Search Again')))));
  }).catch(() => {});
  const { groups: found, complete } = await api('orphans');
  const groups = found.filter((o) => !state.status.trashed.some((a) => a.bundleId === o.id)); // those are listed above
  if (!slot.isConnected) return;
  slot.replaceChildren(...section('Files without an app', groups.length ? groups.map((o) => h('div.cell', {}, h('div', {}, h('h3.path', {}, o.id), h('p', {}, count(o.findings.length, 'item'))),
    h('span.num.soft', {}, bytes(o.size)), h('button.btn', { 'aria-label': 'Review ' + o.id, onclick: () => review({ key: 'gone:' + o.id, name: o.id, findings: o.findings, back: () => go('leftovers'),
      title: o.id, intro: 'No app on this Mac uses this name. A command-line tool might, so leave anything you recognize.' }) }, 'Review')))
    : h('div.cell', {}, MARK(), h('div', {}, 'Every app file found belongs to an app you still have.'))));
  if (!complete) slot.append(h('p.note', {}, 'Spotlight is off, so some apps may have been overlooked. Look closely.'));
}

async function scanAgain(r) {
  try {
    const s = await watch(`Searching again for ${r.name}`, null, 'recheck', { id: r.id }, () => go('leftovers'));
    if (!s) return;
    review({ ...s, name: r.name, back: () => go('leftovers'), title: s.findings.length ? `Still here from ${r.name}` : `Nothing is left of ${r.name}`,
      intro: s.findings.length ? 'You left these last time, or they came back since.' : `Went through ${count(s.looked, 'item')} on this Mac.` });
  } catch (e) { await go('leftovers'); tell('Could not search again', e.message); }
}

// ---------- settings ----------

function renderSettings() {
  const access = { on: 'On. Extirpate can see everything.', off: 'Off, or tied to an earlier version. macOS hides some files from Extirpate.', unknown: 'Nothing on this Mac could tell whether it is on.' }[state.status.access];
  const v = state.survey, mac = state.status.mac, d = state.disk;
  show([h('h1', {}, 'Settings'), h('p.lede', {}), h('div.card.about', {}, h('img', { src: 'icon.png', alt: '' }), h('div', {}, h('h2', {}, 'Extirpate'), h('p.soft', {}, `Version ${state.status.version ?? ''}`)),
    h('div.this', {}, apple(), h('div', {}, h('b', {}, mac?.os || 'macOS'), h('p.soft', {}, [mac?.chip, d?.total && `${bytes(d.total)} disk`].filter(Boolean).join(' · ') || 'This Mac')))),
  h('div.card', {},
    cell('Full Disk Access', access, h('button.btn', { onclick: () => go('access') }, state.status.access === 'on' ? 'Details…' : 'Fix This…')),
    cell('App sizes', v.finished ? `Every app was scanned on ${new Date(v.finished).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })}. New and changed apps are scanned by themselves.` : 'Not every app has been scanned yet.',
      h('button.btn', { onclick: () => { scanAll(true); toast('Scanning every app again. The sizes stay on screen meanwhile.'); } }, 'Scan All Again')),
    cell('Uninstall Extirpate', 'Removes the app and everything it has stored.', h('button.btn', { onclick: uninstallSelf }, 'Uninstall…')))]);
}

// ---------- full disk access ----------

async function renderAccess() {
  const verdict = h('div.cell', { role: 'status' }), step = (n, title, text, ...right) => h('div.cell', {}, h('span.step', {}, n), h('div', {}, h('h3', {}, title), h('p', {}, text)), right);
  const open = (path) => () => api(path, {}).catch((e) => tell('Could not do that', e.message));
  const reopen = h('button.btn', { onclick: () => api('reopen', {}).then(() => show(h('div.wait', {}, h('h1', {}, 'Opening again…')))).catch((e) => tell('Could not reopen', e.message)) }, 'Reopen Extirpate');
  show([h('h1', {}, 'Full Disk Access'), h('p.lede', {}, 'macOS hides parts of your Library from every app until you allow it here.'),
    h('div.card', {}, verdict),
    section('How to turn it on', [
      step(1, 'Open the right place', 'Opens System Settings. If an earlier version of Extirpate is listed there, its switch no longer counts, so this clears it first.', h('button.btn', { onclick: open('access/repair') }, 'Open Settings')),
      step(2, 'Turn Extirpate on', 'If it isn’t in the list, click the plus button and choose Extirpate in Applications.'),
      step(3, 'Reopen Extirpate', 'macOS applies the change when the app starts.', reopen),
    ])]);
  const check = async () => {
    const { now, fresh } = await api('access/check', {});
    if (!verdict.isConnected) return;
    const on = now === 'on';
    if (on !== (state.status.access === 'on')) state.status.access = now;
    verdict.replaceChildren(on ? MARK() : fresh === 'on' ? MARK() : h('span.step', {}, '!'), h('div', {},
      h('h3', {}, on ? 'It’s on' : fresh === 'on' ? 'It’s on. Reopen Extirpate to use it' : now === 'off' ? 'macOS is refusing access' : 'Could not tell'),
      h('p', {}, on ? 'Extirpate can see everything it needs.' : fresh === 'on' ? 'macOS allows a newly opened Extirpate, but not this one yet.' : now === 'off' ? 'Extirpate just tried to open a protected folder and was turned away.' : 'None of the protected folders exist on this Mac yet.')));
    reopen.classList.toggle('main', !on && fresh === 'on');
    if (!on) setTimeout(() => { if (verdict.isConnected && !state.working) check().catch(() => {}); }, 3000);
  };
  await check();
}

// ---------- storage ----------

const KIND = {
  apps: 'Apps', appdata: 'App data', documents: 'Documents', media: 'Photos, music and films', downloads: 'Downloads', clutter: 'Caches, logs and Trash',
  developer: 'Developer', other: 'Other files', system: 'macOS', hidden: 'System data',
};
const ABOUT = {
  apps: 'The apps themselves.', appdata: 'What apps keep in your Library. Uninstall an app to remove what belongs to it.', documents: 'Files in your home folder, and those kept in iCloud and other synced folders.',
  media: 'Your Movies, Music and Pictures folders.', downloads: 'What you downloaded.', clutter: 'Mostly things that are made again when needed.', developer: 'Xcode, simulators and command-line tools.',
  other: 'Everything that fits nowhere else.', system: 'macOS itself and its working files. Your Mac needs all of it.', hidden: 'macOS counts this space but shows it to no app: snapshots, search indexes and other accounts.',
};

// diskBar draws the whole disk, used and free. choose is called with a kind.
function diskBar(d, choose, on) {
  // Finder counts what macOS clears by itself as available, so this does too.
  const spare = d.spare ?? 0, free = d.free + spare, known = d.shares ?? { system: d.system, other: d.total - free - d.system };
  const shown = Object.keys(KIND).filter((k) => known[k] > 0).map((k) => [k, d.shares ? KIND[k] : k === 'system' ? 'macOS' : 'Everything else', known[k]]);
  if (spare > 1e8) shown.push(['spare', 'Cleared when needed', spare]);
  shown.push(['free', 'Free', d.free]);
  const can = (k) => choose && d.shares && KIND[k];
  const light = (k) => (e) => { for (const el of e.currentTarget.closest('.disk').querySelectorAll('[data-kind]')) el.classList.toggle('dim', !!k && el.dataset.kind !== k); };
  const bar = h('div.bar.tall', { role: 'img', 'aria-label': shown.map(([, name, n]) => `${name} ${bytes(n)}`).join(', ') }, shown.map(([k, name, n]) => {
    const share = 100 * n / d.total, part = h('i.d-' + k + (on && on !== k ? '.off' : ''), { 'data-kind': k, onclick: can(k) && (() => choose(k)), onmouseenter: light(k),
      onmousemove: (e) => hint(e, `${name}: ${bytes(n)}, ${share < 1 ? 'less than 1' : Math.round(share)}%`), onmouseleave: (e) => { tip.hidden = true; light(null)(e); } });
    part.style.flex = `${n} 1 0`;
    return part;
  }));
  return h('div.disk', {}, h('div.sums', {}, h('p.total.num', {}, bytes(d.total - free) + ' ', h('small.soft', {}, `used of ${bytes(d.total)}`)), h('p.total.num', {}, bytes(free) + ' ', h('small.soft', {}, 'available'))), bar,
    h('div.legend', {}, shown.map(([k, name, n]) => h((can(k) ? 'button' : 'span') + '.key' + (on === k ? '.on' : ''), { 'data-kind': k, 'aria-pressed': can(k) ? String(on === k) : null, onclick: can(k) && (() => choose(k)), onmouseenter: light(k), onmouseleave: light(null) },
      h('i.dot.d-' + k), h('span', {}, name), h('span.soft.num', {}, bytes(n))))));
}

async function renderStorage() {
  if (state.disk?.shares) storagePage(); // at once, and then with the latest numbers
  const d = await api('disk');
  if (state.view !== 'storage' || state.job) return;
  const had = state.disk?.shares;
  state.disk = d;
  if (d.shares) { if (had) drawDisk(); else storagePage(); return; }
  if (state.status.access !== 'off') return measure();
  show([h('h1', {}, 'Storage'), h('div.card.pad', {}, diskBar(d)),
    section('Before looking inside', cell('Turn on Full Disk Access first', 'Without it macOS asks about one folder after another, and some are left out.', h('button.btn', { onclick: measure }, 'Look Anyway'), h('button.btn.main', { onclick: () => go('access') }, 'Turn It On…')))]);
}

async function measure() {
  try {
    const m = await watch('Measuring your disk', null, 'disk/measure', {}, () => go('apps'));
    if (m) { state.disk = m; if (state.view === 'storage') storagePage(); }
  } catch (e) { problem('Could not measure the disk', e); }
}

const openPlace = (path, from) => { const slot = $('inside'); return slot && browse(slot, path, from).catch((e) => tell('Could not open that', e.message)); };

function storagePage() {
  const d = state.disk, inside = h('div', { id: 'inside' }), clear = h('div');
  show([h('header.title', {}, h('div', {}, h('h1', {}, 'Storage'), h('p.lede', {}, 'Everything on your startup disk. Click a color or a block to look inside.')),
    h('button.btn', { onclick: () => { state.disk = null; measure(); } }, 'Measure Again')),
  h('div.card.pad', { id: 'disk' }), inside, clear,
  d.hidden.length > 0 && h('p.note', { title: d.hidden.slice(0, 40).join('\n') }, `${count(d.hidden.length, 'folder')} could not be opened, because ${d.hidden.length === 1 ? 'it belongs' : 'they belong'} to macOS or another account. That space counts as System data.`),
  d.snapshots > 0 && h('p.note', {}, `Time Machine keeps ${count(d.snapshots, 'recent copy', 'recent copies')} of this disk. Deleted files can stay in them for up to a day, so free space may grow a little later.`)]);
  drawDisk();
  browse(inside, state.folder ?? d.root).catch((e) => { inside.replaceChildren(h('p.warning', {}, e.message)); });
  easy(clear).catch(() => {});
}

// easy lists things that can usually go.
async function easy(slot) {
  const groups = await api('disk/cleanup'), back = () => go('storage');
  if (!slot.isConnected || !groups.length) return;
  slot.replaceChildren(...section('Easy to clear', groups.map((g) => h('div.cell', {}, h('div', {}, h('h3', {}, g.title), h('p', {}, `${g.text} ${count(g.items.length, 'item')}.`)),
    h('span.num.soft', {}, bytes(g.size)), h('button.btn', { 'aria-label': 'Review ' + g.title, onclick: () => review({ key: 'clean:' + g.id, name: g.title, title: g.title, findings: g.items, files: true, back, intro: g.text + ' Nothing is ticked until you tick it.' }) }, 'Review')))));
}

const FOLDER = 'M2.5 5.5h5l1.6 2h8.4v8.5h-15z', FILE = 'M5 2.5h6.5L15 6v11.5H5zM11.5 2.5V6H15';

// placeName is what the crumbs and the map call a folder.
const placeName = (p) => (!p ? '' : p === state.disk.root ? 'Startup disk' : p === state.disk.home ? 'Home' : p.endsWith('/.Trash') ? 'Trash' : p.startsWith('kind:') ? KIND[p.slice(5)] : p === 'macos:' ? state.disk.os || 'macOS' : p.slice(p.lastIndexOf('/') + 1));

// Only what can't be opened either is marked with a lock.
const locked = (e) => e.why && (!e.open || e.kind === 'system');
const STANDARD = /choose something inside/;
const nameOf = (e) => (e.path?.startsWith('/') && ['Home', 'Trash'].includes(placeName(e.path)) ? placeName(e.path) : e.name);

let latest = 0;
async function browse(slot, path, from) {
  const turn = ++latest, root = state.disk.root;
  tip.hidden = true;
  const f = await api('disk/look', { path }).catch((e) => { if (path === root) throw e; return api('disk/look', { path: root }); });
  if (turn !== latest || !slot.isConnected) return; // another folder was opened since
  const before = state.folder;
  state.folder = f.path;
  const kind = f.path.startsWith('kind:') && f.path.slice(5);
  drawDisk();
  const crumb = (p, last) => (last ? h('b', {}, placeName(p)) : h('button.text', { onclick: () => openPlace(p) }, placeName(p)));
  const trail = [root];
  if (kind || f.path === 'macos:') trail.push(f.path);
  else if (f.path !== root) f.path.slice(root.length).split('/').filter(Boolean).reduce((at, name) => { const p = at.replace(/\/$/, '') + '/' + name; if (p + '/' !== state.disk.home.slice(0, p.length + 1)) trail.push(p); return p; }, root);
  const up = trail.at(-2);
  const remove = async (e) => {
    try {
      const { key, finding } = await api('disk/pick', { path: e.path }), gone = e.path.includes('/.Trash/');
      if (!await sheet(gone ? `Delete “${e.name}” for good?` : `Move “${e.name}” to the Trash?`, `${bytes(finding.size)}, ${count(e.files, 'file')}. It is at ${finding.display}.` + (gone ? ' This can’t be undone.' : ''), [['Cancel', null], [gone ? 'Delete' : 'Move to Trash', true, 'red']])) return;
      await deleted(await removal(gone ? 'Deleting' : 'Moving to the Trash', { key, paths: [e.path] }, { name: e.name }), () => go('storage'));
    } catch (err) { if (!slot.isConnected) await go('storage'); tell('Nothing changed', err.message); }
  };
  const row = (e) => {
    const owner = e.owner && state.apps?.find((x) => x.path === e.owner.path), mineToo = owner && !owner.system && !owner.nested, real = e.path.startsWith('/');
    const pic = e.kind === 'system' && !real ? apple() : owner && (e.app || e.why) ? icon(owner) : e.app ? icon({ path: e.path, name: e.name }) : h('span.icon.sheet.d-' + e.kind, { 'aria-hidden': 'true' }, glyph(e.open ? FOLDER : FILE));
    const about = e.app && mineToo ? count(e.files, 'file') : owner && e.path !== owner.path ? `Belongs to ${owner.name}` : e.why && !(e.open && (STANDARD.test(e.why) || nameOf(e) === 'Trash')) ? sentence(e.why) : count(e.files, 'file');
    const part = h('i.d-' + e.kind), what = h('p', {}, about);
    part.style.width = Math.max(1, 100 * e.size / f.size) + '%';
    return h('div.cell.item', {}, pic, h('div', {}, e.open ? h('button.text.path', { onclick: () => openPlace(e.path) }, nameOf(e)) : h('div.path', {}, nameOf(e)), what),
      real && reveal(e.path), h('span.meter', { 'aria-hidden': 'true' }, part), h('b.num', {}, bytes(e.size)),
      h('span.act', {}, mineToo && (e.app || e.why) ? h('button.btn', { 'aria-label': `Uninstall ${owner.name}`, onclick: () => openApp(owner) }, 'Uninstall…')
        : locked(e) ? lock(sentence(e.why)) : e.why ? h('button.round', { 'aria-label': 'Open ' + nameOf(e), onclick: () => openPlace(e.path) }, glyph('M8 4.5l5.5 5.5L8 15.5')) : h('button.btn', { 'aria-label': 'Remove ' + e.name, onclick: () => remove(e) }, 'Remove…')));
  };
  const list = h('div.card'), FEW = 12;
  const fill = (n) => list.replaceChildren(...f.entries.slice(0, n).map(row),
    ...(f.entries.length > n ? [h('div.cell', {}, h('button.text', { onclick: () => fill(300) }, `Show ${Math.min(f.entries.length, 300) - n} more`))] : []),
    ...(f.rest > 1e5 && f.entries.length <= n ? [cell('Everything smaller', 'Too small to list one by one', h('b.num', {}, bytes(f.rest)), h('span.act'))] : []),
    ...(!f.entries.length && f.rest <= 1e5 ? [h('div.cell', {}, h('div', {}, 'Nothing larger than 1 MB is in here.'))] : []));
  fill(FEW);
  // The map keeps its place on the page, so opening a folder moves nothing.
  const [head, map] = slot.querySelector('.map') ? slot.children : [h('div.crumbs'), h('div.map', { role: 'group' })];
  head.replaceChildren(h('button.round', { disabled: !up, 'aria-label': 'Go up', title: up ? 'Back to ' + placeName(up) : null, onclick: () => openPlace(up) }, glyph('M12 4.5 6.5 10l5.5 5.5')),
    h('span', {}, trail.map((p, i) => [i > 0 && ' › ', crumb(p, i === trail.length - 1)])), h('b.num', {}, bytes(f.size)));
  const about = h('p.note', { id: 'about' }, kind ? ABOUT[kind] : f.path === 'macos:' ? ABOUT.system : 'Blocks are as large as what they hold. Those with a lock can’t be removed, because macOS or an app needs them.');
  if (!map.isConnected) slot.replaceChildren(head, map, about, list);
  else { slot.children[2].replaceWith(about); slot.children[3].replaceWith(list); }
  treemap(map, f, from, before);
}

// squares cuts a rectangle into pieces whose areas match the sizes, as close
// to squares as possible. items are sorted, largest first.
function squares(items, W, H) {
  const sum = items.reduce((n, e) => n + e.size, 0), out = [];
  if (!sum || W < 1 || H < 1) return out;
  let x = 0, y = 0, w = W, t = H, i = 0;
  const scale = W * H / sum, worst = (row, all, side) => Math.max(side * side * row[0] / (all * all), all * all / (side * side * row.at(-1)));
  while (i < items.length && w > .5 && t > .5) {
    const side = Math.min(w, t), row = [];
    let all = 0;
    while (i + row.length < items.length) {
      const next = items[i + row.length].size * scale;
      if (row.length && worst([...row, next], all + next, side) > worst(row, all, side)) break;
      row.push(next);
      all += next;
    }
    const depth = all / side, wide = w >= t;
    let at = 0;
    for (const v of row) {
      const len = v / depth, [px, py, pw, ph] = wide ? [x, y + at, depth, len] : [x + at, y, len, depth];
      at += len;
      // Edges fall on whole pixels, so neighbours meet without gaps or overlap.
      const l = Math.round(px), u = Math.round(py);
      out.push([items[i++], l, u, Math.round(px + pw) - l, Math.round(py + ph) - u]);
    }
    if (wide) { x += depth; w -= depth; } else { y += depth; t -= depth; }
  }
  return out;
}

const place = (el, l, u, w, t) => { Object.assign(el.style, { left: l + 'px', top: u + 'px', width: w + 'px', height: t + 'px' }); return el; };

// treemap gives every item an area that matches its size, with a glimpse of
// what is inside. from is the block that was clicked to get here.
const maps = new ResizeObserver(([e]) => { if (e.target.draw && (Math.abs(e.contentRect.width - e.target.wide) >= 1 || Math.abs(e.contentRect.height - e.target.high) >= 1)) e.target.draw(); });
function treemap(map, f, from, before) {
  const items = f.entries.slice(0, 60).filter((e) => e.size > 0), others = f.size - items.reduce((n, e) => n + e.size, 0);
  if (others > 1e5) items.push({ name: 'Everything smaller', size: others, kind: 'free' });
  items.sort((a, b) => b.size - a.size);
  map.setAttribute('aria-label', 'Sizes in ' + placeName(f.path));
  const layer = () => {
    const W = map.wide = map.clientWidth, H = map.clientHeight, to = h('div.layer'), GAP = 3, HEAD = 27;
    map.high = H;
    if (!items.length) { to.append(h('p.empty', {}, 'Nothing larger than 1 MB is in here.')); return to; }
    for (const [e, l, u, w, t] of squares(items, W + GAP, H + GAP)) {
      const wide = w - GAP, high = t - GAP;
      if (wide < 2 || high < 2) continue;
      const named = wide > 58 && high > 24, tall = high > 44, name = nameOf(e);
      const tile = place(h((e.open ? 'button' : 'div') + '.tile.d-' + e.kind, { 'data-path': e.path, 'aria-label': `${name}, ${bytes(e.size)}`, onclick: e.open && (() => openPlace(e.path, tile)) }), l, u, wide, high);
      tile.tip = [`${name}: ${bytes(e.size)}`, e.owner && !e.app && `Belongs to ${e.owner.name}`].filter(Boolean).join('\n');
      const inner = named && e.kids?.length > 0 && wide > 90 && high > 76;
      if (named) tile.append(h('span.label' + (inner || !tall ? '.line' : ''), {}, h('b', {}, name), h('span.num', {}, bytes(e.size)), locked(e) && !e.owner && wide > 150 && lock('Can’t be removed')));
      if (inner) {
        const kids = [...e.kids], rest = e.size - kids.reduce((n, k) => n + k.size, 0), iw = wide - 10, ih = high - HEAD - 5;
        if (rest > 0) kids.push({ size: rest, kind: e.kind, rest: true });
        kids.sort((a, b) => b.size - a.size);
        for (const [k, kl, ku, kw, kt] of squares(kids, iw + 2, ih + 2)) {
          if (kw < 5 || kt < 5) continue;
          const kid = place(h('span.kid.d-' + k.kind + (k.rest ? '.rest' : ''), {}, kw > 56 && kt > 22 && !k.rest && h('span', {}, k.name)), kl + 5, ku + HEAD, kw - 2, kt - 2);
          if (!k.rest) kid.tip = `${k.name}: ${bytes(k.size)}\nin ${name}`;
          tile.append(kid);
        }
      }
      to.append(tile);
    }
    return to;
  };
  map.draw = () => map.replaceChildren(layer());
  const old = map.lastElementChild, box = map.getBoundingClientRect(), next = layer();
  // Going in, the block grows into the map. Going out, the map shrinks into its block.
  const inward = from?.isConnected ? from : null, outward = !inward && before && next.querySelector(`[data-path="${CSS.escape(before)}"]`);
  if (!old || calm() || !(inward || outward)) map.replaceChildren(next);
  else {
    const spot = inward ? inward.getBoundingClientRect() : null;
    if (inward) map.replaceChildren(old, next); else map.replaceChildren(next, old);
    const r = spot ? [spot.left - box.left, spot.top - box.top, spot.width, spot.height] : ['left', 'top', 'width', 'height'].map((k) => parseFloat(outward.style[k]));
    const small = { transform: `translate(${r[0]}px, ${r[1]}px) scale(${r[2] / box.width}, ${r[3] / box.height})`, opacity: 0 }, whole = { transform: 'none', opacity: 1 };
    const moving = inward ? next : old, run = moving.animate(inward ? [small, whole] : [whole, small], { duration: 260, easing: 'cubic-bezier(.2, .8, .2, 1)', fill: 'both' });
    run.onfinish = () => { run.cancel(); if (old.isConnected && next.isConnected) old.remove(); };
  }
  if (map.watched) return;
  map.watched = true;
  maps.disconnect();
  maps.observe(map);
  map.addEventListener('mousemove', (e) => { const el = e.target.closest('.kid, .tile'), t = el?.tip ?? el?.closest('.tile')?.tip; if (t) hint(e, t); else tip.hidden = true; });
  map.addEventListener('mouseleave', () => { tip.hidden = true; });
}

// ---------- removing Extirpate ----------

async function uninstallSelf() {
  if (state.working || dialog.open) return;
  cancelJob();
  let parts;
  try { parts = await api('self'); } catch (e) { return tell('Could not start', e.message); }
  const row = (what, note, size) => h('div.cell', {}, h('div', {}, what, note && h('p', {}, note)), size !== undefined && h('span.num.soft', {}, bytes(size)));
  const ok = await sheet('Uninstall Extirpate?', [
    h('h3', {}, 'Goes'), h('div.parts', {}, parts.map((p) => row(p.what, p.note, p.size))),
    h('h3', {}, 'Stays'), h('div.parts', {}, row('Your other apps and all their files')),
  ], [['Cancel', null], ['Uninstall', true, 'red']]);
  if (!ok) return;
  state.working = true;
  busyPage('Uninstalling Extirpate');
  let res;
  try { res = await api('self/uninstall', {}); }
  catch (e) { state.working = false; await go('settings'); return tell('Could not uninstall', e.message); }
  while (res.stuck) {
    const retry = await sheet('macOS kept the app itself', [`Everything else is gone. The app is still at ${res.stuck}. Allow Extirpate to change it if macOS asks, or drag it to the Trash after quitting.`],
      [['Quit', null], ['Try Again', true, 'main']]);
    if (!retry) return quit();
    try { res = await api('self/retry', {}); } catch (e) { await tell('Could not try again', e.message); }
  }
  await sheet('Extirpate is uninstalled', res.left?.length ? `These could not be deleted: ${res.left.join(', ')}` : 'Nothing is left for you to clean up.', [['Done', null, 'main']]);
  quit();
}

function quit() {
  show(h('div.wait', {}, h('h1', {}, 'You can close this window')));
  api('quit', {}).catch(() => {});
}

// ---------- start ----------

const PAGES = { apps: renderApps, storage: renderStorage, access: renderAccess, leftovers: renderLeftovers, settings: renderSettings };

async function go(view) {
  if (state.working) return;
  cancelJob();
  Object.assign(state, { view, app: null });
  main.classList.remove('floating');
  renderSidebar();
  try { await PAGES[view](); } catch (e) { if (state.view === view) problem('Something went wrong', e); }
}

function openPath(path) {
  const a = [...mine(), ...state.status.trashed].find((x) => x.path === path);
  if (a) openApp(a);
  else tell('That app can’t be removed here', 'It is part of macOS, or belongs to another app.');
}

// receive takes messages from the app's menu bar and Dock icon.
async function receive(m) {
  if (state.working || dialog.open) return;
  if (m.open) return openPath(m.open);
  if (m.command === 'find') { if (state.view !== 'apps') await go('apps'); $('search')?.focus(); }
  if (m.command === 'settings') go('settings');
  if (m.command === 'uninstall') uninstallSelf();
  if (m.command === 'rescan') { if (state.app) openApp(state.app, true); else scanAll(true); }
}

addEventListener('blur', () => document.body.classList.add('inactive'));
addEventListener('focus', () => document.body.classList.remove('inactive'));

async function checkStatus() {
  const old = state.status, now = await api('status');
  state.status = now;
  banners();
  if (now.open && state.apps) receive({ open: now.open });
  else if (old.access !== 'on' && now.access === 'on' && state.apps) scanAll(); // more to see than before
  return now;
}
setInterval(() => { if (!state.working && !state.job && !dialog.open) checkStatus().catch(() => {}); }, 15000);

(async () => {
  renderSidebar();
  renderApps();
  api('disk').then((d) => { state.disk ??= d; drawDisk(); }).catch(() => {});
  try {
    const first = await checkStatus();
    [state.survey] = await Promise.all([api('survey'), loadApps()]);
    state.sizes = state.survey.sizes;
    await checkStatus(); // apps in the Trash are judged against the list of apps
    // The first scan waits for Full Disk Access, or for a decision against it.
    if (state.survey.finished || state.survey.running || first.access !== 'off') await scanAll();
    if (state.view === 'apps') renderApps();
    if (first.open) openPath(first.open);
  } catch (e) { problem('Something went wrong', e); }
})();
