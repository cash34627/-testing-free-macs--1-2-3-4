'use strict';

const [token, look] = location.hash.slice(1).split('&');
const $ = (id) => document.getElementById(id);
const main = $('main'), dialog = $('dialog'), tip = $('tip');
if (look) document.body.classList.add(look);

const state = {
  view: 'home', apps: null, sizes: {}, survey: { running: false, total: 0, done: 0, now: [], finished: null }, status: { access: 'unknown', settled: true, trashed: [], vault: 0 },
  disk: null, app: null, picked: new Set(), working: false, job: null, sort: 'size', filter: 'all', only: 'all', query: '', order: null, browsing: false,
  world: null, place: 'all:', shown: null, // world is everything by what it belongs to, place is where one is in it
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
  if (!a.path || a.loose) return letter();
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
      if (state.view === 'home' && !state.working && !state.job) {
        const grew = v.done !== was.done || v.running !== was.running;
        if (was.running && !v.running) { await loadApps(); state.order = null; }
        if (!$('inside') && !$('first')) renderHome();
        else if ($('first') && v.running) firstUpdate();
        else if ($('first')) renderHome();
        else if (grew) await refresh();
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

// refresh brings the numbers on the page up to date without moving anything.
async function refresh() {
  await loadWorld();
  if (state.view === 'home' && state.shown === 'all:' && $('rows') && menuBox.hidden && !dialog.open) fillList();
}

// The map fills in by itself once the apps are done.
let measuring = false;
async function measureQuietly() {
  if (measuring || state.working || state.status.access === 'off') return;
  measuring = true;
  try { state.disk = await api('disk/measure', { quiet: true }); await refresh(); follow(); if (state.shown === 'all:' && $('easy')) easy($('easy')).catch(() => {}); } catch { /* the Storage page says why */ } finally { measuring = false; }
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
    h('div.buttons.center', {}, h('button.btn', { onclick: () => { state.browsing = true; renderHome(); } }, 'Look Around Meanwhile'))));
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

// ---------- everything in one place ----------

// The sidebar narrows the one list down. Nothing in it is a page of its own.
const FILTERS = {
  all: ['Everything', null, 'Everything on your startup disk, by what it belongs to. Right-click anything to uninstall or remove it.'],
  app: ['Apps', ['app'], 'Each app with all its files, wherever the app itself is.'],
  loose: ['Without an App', ['loose'], 'Software that has files here but no app: what deleted apps left behind, and tools that never had one.'],
  yours: ['Your Files', ['yours'], 'Your own folders, without what apps keep in them.'],
  rest: ['Everything Else', ['rest'], 'Developer tools, and what macOS and several apps share. Open it to see the folders.'],
  mac: ['macOS', ['system', 'builtin', 'hidden'], 'Your Mac needs all of this, so it can’t be uninstalled.'],
};
const GROUPS = [['app', 'Apps', ['app']], ['loose', 'Without an app', ['loose']], ['yours', 'Your files', ['yours']], ['rest', 'Everything else', ['rest']], ['system', 'macOS', ['system', 'builtin', 'hidden']]];
const groupSize = (kinds) => (state.world?.entries ?? []).reduce((n, e) => n + (kinds.includes(e.kind) ? e.size : 0), 0);
const GEAR = 'M3 6h8m4 0h2M3 14h2m4 0h8M13 4.2v3.6M7 12.2v3.6', FOLDER = 'M2.5 5.5h5l1.6 2h8.4v8.5h-15z', FILE = 'M5 2.5h6.5L15 6v11.5H5zM11.5 2.5V6H15', MAC = 'M3 4h14v10H3zM7 17h6', BOX = 'M4 4h12v12H4zM4 9.5h12M10 9.5V16',
  DOTS = 'M4.5 10h.01M10 10h.01M15.5 10h.01', IN = 'M8 4.5l5.5 5.5L8 15.5';

function renderSidebar() {
  const home = state.view === 'home', root = state.disk?.root, folders = home && state.place === root;
  const item = (on, pic, name, size, act) => h('button', { 'aria-current': on && 'page', onclick: act }, pic, h('span', {}, name), size > 0 && h('small.num', {}, bytes(size)));
  $('nav').replaceChildren(
    ...Object.entries(FILTERS).map(([k, [name, kinds]]) => item(home && !folders && state.filter === k, kinds ? h('i.dot.d-' + kinds[0]) : glyph(BOX), name, kinds ? groupSize(kinds) : state.world?.size, () => filterBy(k))),
    h('hr'),
    item(folders, glyph(FOLDER), 'All Folders', 0, () => visit(root)),
    item(['settings', 'access'].includes(state.view), glyph(GEAR), 'Settings', 0, () => go('settings')));
  renderScanning();
}

const filterBy = (k) => { state.filter = k; state.more = false; state.query = ''; return visit('all:'); };
// visit shows a place, from whatever page one is on.
const visit = (path) => { if (path) { state.place = path; go('home'); } };

const appOf = (path) => state.apps?.find((a) => a.path === path);
const isSoft = (e) => e.kind === 'app' && e.app || e.kind === 'loose' || e.kind === 'builtin';
const ownerOf = (e) => (isSoft(e) ? { path: e.path, name: e.name, fixed: e.kind === 'builtin' } : e.owner);
const target = (e) => (isSoft(e) ? 'app:' + e.path : e.path);
const isReal = (p) => p?.startsWith('/');
const isMac = (e) => ['system', 'hidden', 'builtin'].includes(e.kind) && !(e.owner && !e.owner.fixed);
const locked = (e) => isMac(e) || (e.why && !e.open && !(ownerOf(e) && !ownerOf(e).fixed));
const free = (e) => isReal(e.path) && !isMac(e) && !e.why && !ownerOf(e);
const nameOf = (e) => (e.path === state.disk?.home ? 'Home' : isReal(e.path) && e.path.endsWith('/.Trash') ? 'Trash' : e.name);
const tilde = (p) => (state.disk?.home && p.startsWith(state.disk.home + '/') ? '~' + p.slice(state.disk.home.length) : p);

function renderHome() {
  if (!state.apps) return show(h('div.wait', { role: 'status' }, h('h1', {}, 'Looking for apps…')));
  const v = state.survey;
  if (!v.finished && !state.browsing) return v.running ? renderFirst() : state.status.access === 'off' ? renderWelcome() : (scanAll(), renderFirst());
  const search = h('input', { id: 'search', type: 'search', placeholder: 'Search apps and folders', 'aria-label': 'Search', autocomplete: 'off', spellcheck: false, value: state.query, oninput: () => { state.query = search.value; if (state.place !== 'all:') browse('all:'); else fillList(); } });
  const float = h('div.float', { hidden: true });
  state.shown = null;
  show([h('header.title', {}, h('div', { id: 'title' }), h('div.tools', {}, search, h('button.round', { 'aria-label': 'Scan again', title: 'Scan again', onclick: again }, glyph('M15.5 7.5A6 6 0 1 0 16 11M16 3.5v4h-4')))),
    h('div.card.pad', { id: 'disk' }), h('div', { id: 'inside' })], float);
  float.id = 'float';
  drawDisk();
  return browse(state.place);
}

// again brings everything up to date, while the page stays as it is.
function again() {
  toast('Scanning again. Everything stays on screen meanwhile.');
  scanAll(true);
  measureQuietly();
}

function drawDisk() {
  const d = state.disk, box = $('disk');
  if (d?.total) put($('room'), `${bytes(d.free + (d.spare ?? 0))} available`);
  if (!box) return;
  box.hidden = !d?.total;
  if (!box.hidden) box.replaceChildren(diskBar(d));
}

// diskBar draws the whole disk, used and free.
function diskBar(d) {
  // Finder counts what macOS clears by itself as available, so this does too.
  const spare = d.spare ?? 0, room = d.free + spare;
  const shown = GROUPS.map(([k, name, kinds]) => [k, name, groupSize(kinds)]).filter(([, , n]) => n > 0);
  if (!shown.length) shown.push(['rest', 'Used', d.total - room]);
  if (spare > 1e8) shown.push(['spare', 'Cleared when needed', spare]);
  shown.push(['free', 'Free', d.free]);
  const act = { app: () => filterBy('app'), loose: () => filterBy('loose'), yours: () => filterBy('yours'), system: () => filterBy('mac'), rest: () => filterBy('rest') };
  const light = (k) => (e) => { for (const el of e.currentTarget.closest('.disk').querySelectorAll('[data-kind]')) el.classList.toggle('dim', !!k && el.dataset.kind !== k); };
  const bar = h('div.bar.tall', { role: 'img', 'aria-label': shown.map(([, name, n]) => `${name} ${bytes(n)}`).join(', ') }, shown.map(([k, name, n]) => {
    const share = 100 * n / d.total, part = h('i.d-' + k, { 'data-kind': k, onclick: act[k], onmouseenter: light(k),
      onmousemove: (e) => hint(e, `${name}: ${bytes(n)}, ${share < 1 ? 'less than 1' : Math.round(share)}%`), onmouseleave: (e) => { tip.hidden = true; light(null)(e); } });
    part.style.flex = `${n} 1 0`;
    return part;
  }));
  return h('div.disk', {}, h('div.sums', {}, h('p.total.num', {}, bytes(d.total - room) + ' ', h('small.soft', {}, `used of ${bytes(d.total)}`)), h('p.total.num', {}, bytes(room) + ' ', h('small.soft', {}, 'available'))), bar);
}

async function loadWorld() {
  state.world = await api('disk/look', { path: 'all:' });
  renderSidebar();
  drawDisk();
}

const openPlace = (path, from) => ($('inside') ? browse(path, from).catch((e) => tell('Could not open that', e.message)) : visit(path));

let latest = 0;
async function browse(path, from) {
  const turn = ++latest, all = path === 'all:', slot = $('inside');
  tip.hidden = true;
  closeMenu();
  if (all || !state.world) { await loadWorld(); if (!all && turn !== latest) return; }
  let f = all ? state.world : await api('disk/look', { path }).catch(() => null);
  if (turn !== latest || !slot.isConnected) return; // another place was opened since
  if (!f) f = state.world; // it is gone, so show what is there
  const before = state.shown;
  Object.assign(state, { place: f.path, shown: f.path, here: f });
  renderSidebar();
  heading(f);
  if (f.path === 'all:') {
    const kept = slot.querySelector('.map') ?? h('div.map', { role: 'group' });
    if (!$('narrow')) {
      for (const el of [...slot.children]) if (el !== kept) el.remove();
      if (!kept.isConnected) slot.append(kept);
      kept.before(h('div', { id: 'narrow' }));
      kept.after(h('div', { id: 'easy' }), h('div', { id: 'rows' }));
    }
    const extra = $('easy'), tools = $('narrow');
    narrowing(tools);
    fillList(from, before);
    easy(extra).catch(() => {});
    return;
  }
  const map = h('div.map', { role: 'group' }), old = slot.querySelector('.map');
  const keep = old ?? map, crumbs = trail(f), list = h('div.card', { id: 'rows' });
  fillRows(list, f.entries, f, 14);
  if (f.rest > 1e5) list.append(cell('Everything smaller', 'Too small to list one by one', h('b.num', {}, bytes(f.rest))));
  // The map keeps its place among its neighbours, so opening a folder moves nothing.
  for (const el of [...slot.children]) if (el !== keep) el.remove();
  if (!keep.isConnected) slot.append(keep);
  keep.before(crumbs);
  keep.after(list);
  treemap(keep, f, from, before);
  setFloat();
}

function trail(f) {
  const up = f.trail.at(-2);
  return h('div.crumbs', {}, h('button.round', { disabled: !up, 'aria-label': 'Go up', title: up ? 'Back to ' + up.name : null, onclick: () => openPlace(up.path) }, glyph('M12 4.5 6.5 10l5.5 5.5')),
    h('span', {}, f.trail.map((c, i) => [i > 0 && ' › ', i === f.trail.length - 1 ? h('b', {}, c.name) : h('button.text', { onclick: () => openPlace(c.path) }, c.name)])), h('b.num', {}, bytes(f.size)));
}

function heading(f) {
  const box = $('title'), o = f.path.startsWith('app:') ? f.owner : null;
  box.entry = null;
  if (f.path === 'all:') return box.replaceChildren(h('h1', {}, FILTERS[state.filter][0]), h('p.lede', {}, FILTERS[state.filter][2]));
  if (!o) return box.replaceChildren(h('h1', {}, f.trail.at(-1).name), h('p.lede', {}, f.owner ? [`Belongs to ${f.owner.name}. `, !fixed(f.owner) && h('button.text', { onclick: () => uninstall(f.owner) }, `Uninstall ${f.owner.name}…`)] : f.path.startsWith('macos:') ? FILTERS.mac[2] : 'Right-click anything to remove it, or to uninstall what it belongs to.'));
  const a = appOf(o.path) ?? { path: o.path, name: o.name, archs: [] };
  box.entry = { kind: 'app', app: true, path: o.path, name: o.name, size: f.size };
  box.replaceChildren(h('header.head', {}, icon(a, true), h('div', {}, h('h1', {}, a.name), h('p.soft', {}, describe(a) || 'Part of macOS')),
    h('div.buttons', {}, fixed(o) ? h('span.soft', {}, 'This comes with macOS and can’t be uninstalled.') : [h('button.btn.red', { onclick: () => uninstall(o) }, 'Uninstall…'), h('button.btn', { onclick: () => openApp(a) }, 'Choose What Goes…')])));
}

const fixed = (o) => { const a = appOf(o.path); return !!(o.fixed || a?.system || a?.nested); };
const describe = (a) => [a.version && 'Version ' + a.version, where(a), !a.loose && used(a), isIntel(a) && 'Made for Intel'].filter(Boolean).join(' · ');
const where = (a) => (a.loose ? (a.trashed ? 'Its app is in the Trash' : 'No app found for it') : a.disk ? `On the disk “${a.disk}”` : a.stray ? 'In ' + tilde(a.path.slice(0, a.path.lastIndexOf('/'))) : null);

// ---------- the list ----------

const FILTER = { all: ['All', () => true], stale: ['Not opened in six months', isStale], intel: ['Made for Intel Macs', isIntel], stray: ['Outside Applications', (a) => a.stray] };
function narrowing(box) {
  const choose = (label, options, on, change) => h('select', { 'aria-label': label, onchange: (e) => { change(e.target.value); state.order = null; fillList(); } }, options.map(([k, t]) => h('option', { value: k, selected: k === on }, t)));
  const apps = state.filter === 'app';
  box.className = 'tools';
  box.replaceChildren(h('h2', { id: 'count' }), apps ? choose('Show', Object.entries(FILTER).map(([k, [t]]) => [k, t]), state.only, (x) => { state.only = x; }) : '',
    choose('Sort by', [['size', 'Largest first'], ['name', 'By name'], ...(apps ? [['used', 'Longest unused first']] : [])], state.sort === 'used' && !apps ? 'size' : state.sort, (x) => { state.sort = x; }));
}

// matching are the things that the sidebar, the search and the menus leave.
function matching() {
  const q = state.query.trim().toLowerCase(), kinds = FILTERS[state.filter][1], only = state.filter === 'app' ? FILTER[state.only][1] : null;
  const rows = (state.world?.entries ?? []).filter((e) => (!kinds || kinds.includes(e.kind)) && (!q || nameOf(e).toLowerCase().includes(q) || appOf(e.path)?.bundleId?.toLowerCase().includes(q)) && (!only || only(appOf(e.path) ?? { archs: [] })));
  // While apps are being scanned the order stays put, so nothing jumps from
  // under the pointer.
  if (!state.order || !state.survey.running) {
    const t = (e) => new Date(appOf(e.path)?.lastUsed ?? 0), by = { size: (a, b) => b.size - a.size, name: () => 0, used: (a, b) => t(a) - t(b) }[state.sort];
    state.order = new Map([...state.world.entries].sort((a, b) => by(a, b) || nameOf(a).localeCompare(nameOf(b))).map((e, i) => [e.path, i]));
  }
  return rows.sort((a, b) => (state.order.get(a.path) ?? 1e9) - (state.order.get(b.path) ?? 1e9));
}

function fillList(from, before) {
  const rows = $('rows'), map = document.querySelector('#inside .map');
  if (!map || !$('count')) return; // still opening, and it will be filled then
  const list = matching(), q = state.query.trim(), size = list.reduce((n, e) => n + e.size, 0);
  const f = { ...state.world, path: 'all:', entries: [...list].sort((a, b) => b.size - a.size), size };
  put($('count'), `${count(list.length, 'item')}, ${bytes(size)}`);
  treemap(map, f, from, before);
  const card = h('div.card'), small = list.filter((e) => e.known && e.size < 1e6 && e.kind === 'loose'), main = small.length > 2 && !q && !state.more ? list.filter((e) => !small.includes(e)) : list;
  fillRows(card, main, f, 30);
  if (main !== list) card.append(h('div.cell', {}, h('button.text', { onclick: () => { state.more = true; fillList(); } }, `Show ${small.length} smaller than 1 MB`)));
  if (!list.length) card.append(q ? cell(`Nothing matches “${q}”`, 'If you deleted it already, its files may still be here under another name.', h('button.btn', { onclick: () => findDeleted(q) }, 'Look for Its Files')) : cell('Nothing here', null));
  rows.replaceChildren(card);
  if (state.filter === 'loose') past(rows).catch(() => {});
  setFloat();
}

function fillRows(card, entries, f, few) {
  const most = Math.max(1, ...entries.map((e) => e.size));
  const fill = (n) => {
    card.replaceChildren(...entries.slice(0, n).map((e) => row(e, f, most)));
    if (entries.length > n) card.append(h('div.cell', {}, h('button.text', { onclick: () => fill(1000) }, `Show ${Math.min(entries.length, 1000) - n} more`)));
  };
  fill(few);
  if (!entries.length && f.path !== 'all:') card.append(h('div.cell', {}, h('div', {}, 'Nothing larger than 1 MB is in here.')));
}

function row(e, f, most) {
  const o = ownerOf(e), soft = isSoft(e), a = soft ? appOf(e.path) ?? { path: e.path, name: e.name, archs: [] } : null, mine = o && !fixed(o), inApp = f.path.startsWith('app:'), owned = f.owner;
  const pic = soft ? icon(a) : e.kind === 'system' && !isReal(e.path) ? apple() : o && appOf(o.path) && !owned ? icon(appOf(o.path)) : h('span.icon.sheet.d-' + e.kind, { 'aria-hidden': 'true' }, glyph(e.open ? FOLDER : FILE));
  const open = e.open && (() => openPlace(target(e))), part = h('i.d-' + e.kind), rest = soft && e.kind === 'app' && state.sizes[e.path]?.files > 0 && h('i.d-data');
  const share = Math.max(1, 100 * e.size / most);
  part.style.width = (rest ? share * (1 - state.sizes[e.path].files / Math.max(1, e.size)) : share) + '%';
  if (rest) rest.style.width = share * state.sizes[e.path].files / Math.max(1, e.size) + '%';
  const about = !e.known ? 'Waiting to be scanned'
    : e.path === 'macos:' ? 'Your Mac can’t run without it'
    : e.kind === 'builtin' ? 'What this part of macOS has stored'
      : e.kind === 'loose' ? [where(a), count(e.files, 'file or folder', 'files and folders'), a.doubt && `may be used by ${a.doubt}`].filter(Boolean).join(' · ')
        : soft ? [state.sizes[e.path] && split(a), used(a), isIntel(a) && 'Intel', where(a)].filter(Boolean).join(' · ')
          : inApp ? `${CATEGORY[e.kind] ?? 'Other files'} · ${tilde(e.path)}`
            : o && !owned ? `Belongs to ${o.name}` : e.kind === 'rest' && isReal(e.path) && e.name !== 'Everything else' ? tilde(e.path) : e.why && !e.open && !owned ? sentence(e.why) : count(e.files, 'file');
  const box = f.path === 'all:' && mine && h('input', { type: 'checkbox', 'aria-label': 'Select ' + e.name, checked: state.picked.has(e.path), onchange: () => { box.checked ? state.picked.add(e.path) : state.picked.delete(e.path); setFloat(); } });
  const el = h('div.cell.app', { 'data-path': e.path, 'data-kind': e.kind }, f.path === 'all:' && (box || h('span.nobox')), h(open ? 'button.open' : 'div.open', { onclick: open || null, 'aria-label': open ? 'Open ' + nameOf(e) : null },
    pic, h('span.name', {}, h('b', {}, nameOf(e)), h('p', { title: inApp ? tilde(e.path) : null }, about)), h('span.meter', { 'aria-hidden': 'true' }, part, rest), h('b.num', {}, e.known ? bytes(e.size) : '–')),
  h('span.act', {}, e.name === 'Not measured yet' ? h('button.btn', { onclick: measure }, 'Measure…') : mine && !owned ? h('button.btn', { 'aria-label': 'Uninstall ' + o.name, onclick: () => uninstall(o) }, 'Uninstall…') : locked(e) ? lock(sentence(e.why || 'Your Mac needs this')) : free(e) ? h('button.btn', { 'aria-label': 'Remove ' + nameOf(e), onclick: () => remove(e) }, 'Remove…') : null),
  h('button.round.dots', { 'aria-label': 'More for ' + nameOf(e), 'aria-haspopup': 'menu', onclick: (ev) => { const r = ev.currentTarget.getBoundingClientRect(); openMenu(e, r.right, r.bottom + 4, true); } }, glyph(DOTS)));
  el.entry = e;
  return el;
}

// setFloat shows the bar for the apps that are ticked.
function setFloat() {
  const float = $('float'), on = state.place === 'all:' ? (state.world?.entries ?? []).filter((e) => state.picked.has(e.path)) : [];
  if (!float) return;
  float.hidden = !on.length;
  main.classList.toggle('floating', on.length > 0);
  float.replaceChildren(h('span.num', {}, `${count(on.length, 'app')} · ${bytes(on.reduce((n, e) => n + e.size, 0))}`),
    h('button.btn', { onclick: () => { state.picked.clear(); for (const b of document.querySelectorAll('#rows input')) b.checked = false; setFloat(); } }, 'Clear'),
    h('button.btn.red', { onclick: () => (on.length === 1 ? uninstall(ownerOf(on[0])) : scanPicked(on.map((e) => appOf(e.path)).filter(Boolean)).catch((e) => problem('Could not scan', e))) }, 'Uninstall…'));
}

// put changes text only when it differs, which spares the page a redraw.
const put = (el, text) => { if (el && el.textContent !== text) el.textContent = text; };

// past lists what was removed before, to search for it again.
async function past(rows) {
  const rs = await api('removed');
  if (state.filter !== 'loose' || !rows.isConnected || !rs.length || $('past')) return;
  rows.append(h('div', { id: 'past' }, section('Removed with Extirpate', rs.map((r) => cell(r.name, new Date(r.when).toLocaleDateString(undefined, { dateStyle: 'medium' }) + (r.held ? ` · ${bytes(r.held)} still in the Trash` : ''),
    h('button.btn', { 'aria-label': 'Search again for ' + r.name, onclick: () => scanAgain(r) }, 'Search Again'))))));
}

async function scanAgain(r) {
  state.view = 'app';
  try {
    const s = await watch(`Searching again for ${r.name}`, null, 'recheck', { id: r.id }, () => go('home'));
    if (!s) return;
    review({ ...s, name: r.name, back: () => go('home'), title: s.findings.length ? `Still here from ${r.name}` : `Nothing is left of ${r.name}`,
      intro: s.findings.length ? 'You left these last time, or they came back since.' : `Went through ${count(s.looked, 'item')} on this Mac.` });
  } catch (e) { await go('home'); tell('Could not search again', e.message); }
}

// easy lists things that can usually go.
async function easy(slot) {
  if (!state.disk?.shares) return slot.replaceChildren();
  const groups = await api('disk/cleanup'), back = () => go('home');
  if (slot.isConnected) slot.replaceChildren(...(groups.length ? [h('div.easy', {}, h('span.soft', {}, 'Easy to clear:'), groups.map((g) => h('button.chip', { 'aria-label': 'Review ' + g.title, title: g.text, onclick: () => review({ key: 'clean:' + g.id, name: g.title, title: g.title, findings: g.items, files: true, back, intro: g.text + ' Nothing is ticked until you tick it.' }) }, g.title, h('span.soft.num', {}, bytes(g.size)))))] : []));
}

// ---------- the menu on everything ----------

const menuBox = $('menu');
let menuFrom = null;
function closeMenu() {
  if (menuBox.hidden) return;
  menuBox.hidden = true;
  menuFrom?.isConnected && menuFrom.focus({ preventScroll: true });
}

// openMenu offers everything that can be done with one thing. Where a thing is
// part of some software, the first choice is always to uninstall all of that.
function openMenu(e, x, y, right) {
  const o = ownerOf(e), mine = o && !fixed(o), self = o && e.path === o.path, place = target(e), items = [];
  if (mine) items.push([`Uninstall ${o.name}…`, () => uninstall(o), 'red'], ['Choose What Goes…', () => openApp(appOf(o.path) ?? { path: o.path, name: o.name, archs: [] })]);
  else if (free(e)) items.push([isReal(e.path) && e.path.includes('/.Trash/') ? 'Delete for Good…' : 'Move to Trash…', () => remove(e), 'red']);
  else items.push([isMac(e) || o ? 'Part of macOS, can’t be removed' : `Can’t be removed: ${e.why || 'several things are in here'}`, null]);
  items.push(null);
  if (e.open && place !== state.shown) items.push(['Look Inside', () => openPlace(place)]);
  if (o && !self && 'app:' + o.path !== state.shown) items.push([`Show All of ${o.name}`, () => openPlace('app:' + o.path)]);
  if (isReal(e.path) && e.path !== state.disk?.root) items.push(['Show in Finder', () => api('reveal', { path: e.path }).catch((err) => tell('Could not show it', err.message))]);
  if (items.at(-1) === null) items.pop();
  tip.hidden = true;
  menuFrom = document.activeElement;
  menuBox.replaceChildren(h('p', {}, h('b', {}, nameOf(e)), h('span.soft.num', {}, e.known === false ? '' : bytes(e.size))),
    ...items.map((i) => (i ? h('button' + (i[2] ? '.' + i[2] : ''), { role: 'menuitem', disabled: !i[1], onclick: () => { menuFrom = null; closeMenu(); i[1](); } }, i[0]) : h('hr'))));
  menuBox.hidden = false;
  const w = menuBox.offsetWidth, t = menuBox.offsetHeight;
  menuBox.style.left = Math.max(8, Math.min(right ? x - w : x, innerWidth - w - 8)) + 'px';
  menuBox.style.top = Math.max(8, y + t + 8 > innerHeight ? Math.max(8, y - t) : y) + 'px';
  menuBox.focus({ preventScroll: true });
}
const closeQuietly = () => { menuFrom = null; closeMenu(); };
addEventListener('contextmenu', (e) => {
  if (e.target.closest('input')) return; // for cutting and pasting
  e.preventDefault();
  if (state.working || dialog.open || e.target.closest('#menu')) return;
  let el = e.target;
  while (el && !el.entry) el = el.parentElement;
  if (el) openMenu(el.entry, e.clientX, e.clientY); else closeQuietly();
});
addEventListener('mousedown', (e) => { if (!e.target.closest('#menu')) closeQuietly(); }, true);
addEventListener('wheel', () => closeQuietly(), { passive: true });
addEventListener('resize', closeQuietly);
addEventListener('blur', closeQuietly);
menuBox.addEventListener('keydown', (e) => {
  const all = [...menuBox.querySelectorAll('button:not(:disabled)')], at = all.indexOf(document.activeElement);
  if (e.key === 'Escape') closeMenu();
  else if (e.key === 'ArrowDown') all[(at + 1) % all.length]?.focus();
  else if (e.key === 'ArrowUp') all[(at <= 0 ? all.length : at) - 1]?.focus();
  else return;
  e.preventDefault();
});

// remove takes one file or folder of the person's own.
async function remove(e) {
  try {
    const { key, finding } = await api('disk/pick', { path: e.path }), gone = e.path.includes('/.Trash/'), name = nameOf(e);
    if (!await sheet(gone ? `Delete “${name}” for good?` : `Move “${name}” to the Trash?`, `${bytes(finding.size)}, ${count(e.files, 'file')}. It is at ${finding.display}.` + (gone ? ' This can’t be undone.' : ''), [['Cancel', null], [gone ? 'Delete' : 'Move to Trash', true, 'red']])) return;
    await deleted(await removal(gone ? 'Deleting' : 'Moving to the Trash', { key, paths: [e.path] }, { name }), () => go('home'));
  } catch (err) { if (!$('inside')) await go('home'); tell('Nothing changed', err.message); }
}

// uninstall removes an app or program as a whole, after one question.
async function uninstall(o) {
  if (state.working || dialog.open) return;
  cancelJob();
  const a = appOf(o.path) ?? { path: o.path, name: o.name, archs: [] }, job = state.job = new AbortController();
  const note = h('p.soft', { role: 'status' }, 'Starting…'), fill = h('i'), body = h('div.ask', {}, h('div.track.full', {}, fill), note);
  const close = () => { dialog.onclose = null; dialog.close(); }, red = h('button.btn.red', { disabled: true }, 'Uninstall'), choose = h('button.btn', { hidden: true }, 'Choose…');
  dialog.onclose = () => { dialog.onclose = null; if (state.job === job) cancelJob(); };
  dialog.replaceChildren(h('header.head', {}, icon(a, true), h('div', {}, h('h2', {}, `Uninstall ${a.name}?`), h('p.soft', {}, describe(a)))), body, h('div.buttons', {}, h('button.btn', { onclick: () => dialog.close() }, 'Cancel'), choose, red));
  dialog.showModal();
  const poll = setInterval(async () => {
    try { const p = await api('progress', undefined, job.signal); if (p.text && note.isConnected) { put(note, p.text); fill.style.width = 100 * p.part + '%'; } } catch { /* the scan itself reports problems */ }
  }, 300);
  let s;
  try { s = { ...await api('scan', { path: a.path }, job.signal), name: a.name, app: a, back: () => go('home') }; }
  catch (e) { if (!job.signal.aborted) { close(); tell(`Could not look for the files of ${a.name}`, e.message); } return; }
  finally { clearInterval(poll); if (state.job === job) state.job = null; }
  if (!dialog.open) return;
  const sure = s.findings.filter((f) => f.selected), maybe = s.findings.filter((f) => !f.selected), big = [...sure].sort((x, y) => y.size - x.size);
  const extra = maybe.length > 0 && tick(maybe.length === 1 ? `Also remove ${maybe[0].display} (${bytes(maybe[0].size)}), which may belong to it` : `Also remove ${maybe.length} things that may belong to it (${bytes(total(maybe))})`);
  const passwords = s.secrets?.length > 0 && tick(`Also delete ${count(s.secrets.length, 'saved password')}, which can’t be undone`);
  const sum = h('p.total.num'), update = () => { const n = [...sure, ...(extra?.box?.checked ? maybe : [])]; sum.replaceChildren(bytes(total(n)) + ' ', h('small.soft', {}, `in ${count(n.length, 'item')}, all to the Trash`)); red.disabled = !n.length; };
  if (extra) extra.box.onchange = update;
  body.replaceChildren(sum, h('div.parts', {}, big.slice(0, 4).map((f) => h('div.cell', {}, h('div.path', {}, f.display), h('span.num.soft', {}, bytes(f.size)))), big.length > 4 && h('div.cell', {}, h('div.soft', {}, `and ${big.length - 4} more`), h('span.num.soft', {}, bytes(total(big.slice(4)))))),
    ...[a.running && `${a.name} is open and will be closed first.`, s.busy, sure.some((f) => f.note?.startsWith('Contains documents')) && 'This includes documents kept inside the app. Copy out anything you want first.', ...(s.warnings ?? []),
      s.hidden?.length > 0 && 'macOS hid some folders, so there may be more. Turn on Full Disk Access in Settings to find it.'].filter(Boolean).map((t) => h('p.soft', {}, t)),
    extra?.el ?? '', maybe.length > 1 ? h('p.fine', {}, maybe.slice(0, 5).map((f) => f.display).join(', ') + (maybe.length > 5 ? '…' : '')) : '', passwords?.el ?? '');
  update();
  choose.hidden = false;
  choose.onclick = () => { close(); state.view = 'app'; state.app = a; renderSidebar(); review(s); };
  red.onclick = () => { close(); state.app = a; carryOut(s, [...sure, ...(extra?.box?.checked ? maybe : [])], { whole: true, passwords: !!passwords?.box?.checked }); };
  red.focus();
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
    const scan = await watch(`Scanning ${a.name}`, a, 'scan', { path: a.path, fresh }, () => go('home'));
    if (!scan || state.app !== a) return;
    review({ ...scan, name: a.name, app: a, back: () => go('home') });
    if (fresh) follow();
  } catch (e) { if (state.app === a) problem('Could not scan this app', e); }
}

async function findDeleted(q) {
  state.view = 'app'; state.app = null;
  renderSidebar();
  try {
    const s = await watch(`Looking for ${q}`, null, 'search', { query: q }, () => go('home'));
    if (s) review({ ...s, name: q, back: () => go('home'), title: s.findings.length ? `Possible files of ${q}` : `Nothing found for ${q}`,
      intro: s.findings.length ? 'A name alone proves little, so nothing is ticked. Tick what you recognize.' : 'No file on this Mac carries that name.' });
  } catch (e) { await go('home'); tell('Could not search', e.message); }
}

const problem = (title, e) => show(h('div.wait', { role: 'alert' }, h('h1', {}, title), h('p.soft', {}, e.message), h('p', {}, h('button.btn', { onclick: () => go('home') }, 'Back'))));

// ---------- what was found ----------

const byKind = (fs) => Object.keys(CATEGORY).map((c) => [c, fs.filter((f) => f.category === c)]).filter(([, g]) => g.length);

// review lists what can go. s is a report plus {name, app?, back?, title?, intro?}.
function review(s) {
  const fs = s.findings, chosen = new Set(fs.filter((f) => f.selected).map((f) => f.path));
  const sure = s.app ? fs.filter((f) => f.confidence !== 'possible') : fs, unsure = s.app ? fs.filter((f) => f.confidence === 'possible') : [];
  const chart = h('div.card.pad'), float = h('div.float'), syncs = [];
  const refresh = () => {
    syncs.forEach((f) => f());
    const picked = fs.filter((f) => chosen.has(f.path)), keepsApp = s.app && !s.app.trashed && !s.app.loose && !chosen.has(s.app.path);
    if (sure.length && s.app) chart.replaceChildren(...storage(byKind(sure), chosen, picked));
    float.replaceChildren(h('span.num', {}, `${picked.length} of ${count(fs.length, 'item')} · ${bytes(total(picked))}`),
      h('button.btn.red', { disabled: !picked.length, onclick: () => confirmRemoval(s, picked, keepsApp) }, s.app && !keepsApp && (!s.app.trashed || s.app.loose) ? 'Uninstall…' : 'Remove…'));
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
    h('p.soft', {}, a.trashed && !a.loose ? 'In the Trash' : describe(a), kind && h('span.tag', {}, kind))));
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
  const documents = picked.some((f) => f.note?.startsWith('Contains documents')), whole = s.app && !keepsApp && (!s.app.trashed || s.app.loose);
  const passwords = whole && s.secrets?.length > 0 && tick(`Also delete ${count(s.secrets.length, 'password')} it saved. Passwords don’t go to the Trash, so this can’t be undone.`);
  const n = `${count(picked.length, 'item')} (${bytes(total(picked))})`, gone = s.key === 'clean:trash';
  const ok = await sheet(gone ? 'Delete these for good?' : whole ? `Uninstall ${s.name}?` : 'Move these to the Trash?', [
    gone ? `${n} will be deleted from the Trash. This can’t be undone.`
      : keepsApp ? `${s.name} itself stays. ${n} it created will be moved to the Trash, so it starts like new.`
        : whole ? `${n} will be moved to the Trash.` : `${n} will be moved there.`,
    whole && s.app.running && `${s.name} is open and will be closed first.`,
    s.busy,
    documents && 'This includes documents kept inside the app. Copy out anything you want first.',
    passwords?.el,
  ], [['Cancel', null], [gone ? 'Delete' : 'Move to Trash', true, 'red']]);
  if (!ok) return;
  return carryOut(s, picked, { whole, gone, keepsApp, passwords: !!passwords?.box?.checked });
}

// carryOut removes what was decided on, and shows how it went.
async function carryOut(s, picked, { whole, gone, keepsApp, passwords }) {
  state.query = ''; // what was searched for may be gone afterwards
  const req = { key: s.key, paths: picked.map((f) => f.path), passwords: !!passwords };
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
const refreshApps = () => loadApps().then(checkStatus).then(() => { follow(); if (state.view === 'home' && !state.job) renderHome(); }).catch(() => {});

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
    h('div.back', {}, h('button.text', { onclick: d.back ?? (() => go('home')) }, '‹ Back')),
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
    const s = await watch(`Scanning ${a.name} (${i + 1} of ${apps.length})`, a, 'scan', { path: a.path }, () => go('home'));
    if (!s) return;
    scans.push({ ...s, name: a.name, app: a, picked: s.findings.filter((f) => f.selected) });
  }
  if (scans.length === 1) { state.picked.clear(); return review({ ...scans[0], back: () => go('home') }); }
  // Two apps being removed together may both claim a file; it goes with the first.
  const seen = new Set();
  for (const s of scans) s.picked = s.picked.filter((f) => !seen.has(f.path) && seen.add(f.path));
  const sum = scans.reduce((n, s) => n + total(s.picked), 0);
  show([h('div.back', {}, h('button.text', { onclick: () => go('home') }, '‹ Back')), h('h1', {}, `Uninstall ${count(scans.length, 'app')}`),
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
  show([h('div.back', {}, h('button.text', { onclick: () => go('home') }, '‹ Back')), h('h1', {}, `${fine.length} of ${count(done.length, 'app')} removed`), h('p.lede', {}, 'Each app was searched for again afterwards.'),
    h('div.card', {}, went.length > 0 && inTrash(went.map((d) => d.record), (now) => results(done.map((d) => (d.record ? { ...d, record: now[went.indexOf(d)] } : d)))),
      done.map((d) => h('div.cell', { 'data-name': d.name }, d.record && !d.record.error && d.record.gone === d.record.all && !d.left?.findings.length ? MARK() : null,
        h('div', {}, h('h3', {}, d.name), h('p', {}, say(d))),
        d.record && h('button.btn', { 'aria-label': 'Details of ' + d.name, onclick: () => result({ ...d, back: () => results(done) }) }, 'Details')))),
  ]);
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

// ---------- measuring ----------

async function measure() {
  try {
    const m = await watch('Measuring your disk', null, 'disk/measure', {}, () => go('home'));
    if (m) { state.disk = m; go('home'); follow(); }
  } catch (e) { problem('Could not measure the disk', e); }
}

// ---------- the map ----------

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
  map.setAttribute('aria-label', 'Sizes in ' + (f.trail?.at(-1)?.name ?? 'this Mac'));
  const layer = () => {
    const W = map.wide = map.clientWidth, H = map.clientHeight, to = h('div.layer'), GAP = 3, HEAD = 27;
    map.high = H;
    if (!items.length) { to.append(h('p.empty', {}, f.path === 'all:' && state.query ? 'Nothing matches.' : 'Nothing larger than 1 MB is in here.')); return to; }
    for (const [e, l, u, w, t] of squares(items, W + GAP, H + GAP)) {
      const wide = w - GAP, high = t - GAP;
      if (wide < 2 || high < 2) continue;
      const named = wide > 48 && high > 24, tall = high > 44, name = nameOf(e);
      const tile = place(h((e.open ? 'button' : 'div') + '.tile.d-' + e.kind, { 'data-path': e.path, 'aria-label': `${name}, ${bytes(e.size)}`, onclick: e.open && (() => openPlace(target(e), tile)) }), l, u, wide, high);
      if (e.path) tile.entry = e;
      tile.tip = [`${name}: ${bytes(e.size)}`, e.owner && !f.owner && `Belongs to ${e.owner.name}`, e.path && 'Right-click for more'].filter(Boolean).join('\n');
      const inner = named && e.kids?.length > 0 && wide > 90 && high > 76;
      if (named) tile.append(h('span.label' + (inner || !tall ? '.line' : ''), {}, h('b', {}, name), h('span.num', {}, bytes(e.size)), locked(e) && wide > 150 && lock('Can’t be removed')));
      if (inner) {
        const kids = [...e.kids], rest = e.size - kids.reduce((n, k) => n + k.size, 0), iw = wide - 10, ih = high - HEAD - 5;
        if (rest > 0) kids.push({ size: rest, kind: e.kind, rest: true });
        kids.sort((a, b) => b.size - a.size);
        for (const [k, kl, ku, kw, kt] of squares(kids, iw + 2, ih + 2)) {
          if (kw < 5 || kt < 5) continue;
          const kid = place(h('span.kid.d-' + (isSoft(e) || e.kind === 'yours' ? e.kind : k.kind) + (k.rest ? '.rest' : ''), {}, kw > 56 && kt > 22 && !k.rest && h('span', {}, k.name)), kl + 5, ku + HEAD, kw - 2, kt - 2);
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

const PAGES = { home: renderHome, access: renderAccess, settings: renderSettings };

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
  if (m.command === 'find') { if (state.view !== 'home') await go('home'); $('search')?.focus(); }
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
  renderHome();
  api('disk').then((d) => { state.disk ??= d; drawDisk(); }).catch(() => {});
  try {
    const first = await checkStatus();
    [state.survey] = await Promise.all([api('survey'), loadApps()]);
    state.sizes = state.survey.sizes;
    await checkStatus(); // apps in the Trash are judged against the list of apps
    // The first scan waits for Full Disk Access, or for a decision against it.
    if (state.survey.finished || state.survey.running || first.access !== 'off') await scanAll();
    if (state.view === 'home') renderHome();
    if (first.open) openPath(first.open);
  } catch (e) { problem('Something went wrong', e); }
})();
