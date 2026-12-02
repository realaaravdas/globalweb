import { Constellation, TYPE_COLORS } from './constellation.js';

const $ = (s) => document.querySelector(s);
const TYPE_LABELS = {
  person: 'People', place: 'Places', org: 'Organisations', work: 'Creative works', event: 'Events',
  being: 'Living things', concept: 'Concepts', thing: 'Objects', time: 'Time', other: 'Other topics',
};
const EXAMPLES = ['Albert Einstein', 'Ada Lovelace', 'Jazz', 'Mount Everest', 'Roman Empire', 'Black hole', 'Marie Curie', 'The Beatles'];
const MAX_TOTAL = 900;

const state = {
  lang: 'en', root: null, expanded: new Set(), crawl: null, busy: false,
  settings: { depth: 2, breadth: 16, maxNodes: 260, incoming: false },
};
let cons;

// ------------------------------------------------------------ utils
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
const fmt = (n) => (n >= 1e6 ? (n / 1e6).toFixed(1) + 'M' : n >= 1e3 ? (n / 1e3).toFixed(1) + 'k' : String(Math.round(n)));
const debounce = (fn, ms) => { let t; return (...a) => { clearTimeout(t); t = setTimeout(() => fn(...a), ms); }; };
const slug = (t) => encodeURIComponent(t.replace(/ /g, '_')).replace(/%2F/g, '/');
const store = {
  get(k, d) { try { const v = localStorage.getItem('wikinova.' + k); return v == null ? d : JSON.parse(v); } catch { return d; } },
  set(k, v) { try { localStorage.setItem('wikinova.' + k, JSON.stringify(v)); } catch { /* storage unavailable */ } },
};
async function api(path, opts) {
  const r = await fetch(path, opts);
  const j = await r.json().catch(() => ({}));
  if (!r.ok) throw new Error(j.error?.message || `HTTP ${r.status}`);
  return j;
}
function status(text, busy, isErr) {
  $('#stStatus').textContent = text;
  $('.prog').classList.toggle('busy', !!busy);
  $('.sb').classList.toggle('err', !!isErr);
}
function toast(text) { status(text, false); }

// ------------------------------------------------------------ crawl (NDJSON stream)
async function runCrawl(title, { depth, breadth, maxNodes, isRoot, quiet }) {
  state.crawl?.abort();
  state.lastError = null;
  const ctl = new AbortController();
  state.crawl = ctl;
  state.busy = true;
  status(`Mapping “${title}”…`, true);
  const t0 = performance.now();
  let failed = null;
  state.skipped = 0;
  try {
    const res = await fetch('/api/crawl', {
      method: 'POST', signal: ctl.signal, headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({
        title, lang: state.lang, depth, breadth, maxNodes, incoming: state.settings.incoming,
        known: cons.nodes.map((n) => n.id), expanded: isRoot ? [] : [...state.expanded],
      }),
    });
    if (!res.ok) {
      const j = await res.json().catch(() => ({}));
      throw new Error(j.error?.message || `HTTP ${res.status}`);
    }
    const reader = res.body.getReader();
    const dec = new TextDecoder();
    let buf = '';
    for (;;) {
      const { value, done } = await reader.read();
      if (done) break;
      buf += dec.decode(value, { stream: true });
      let nl;
      while ((nl = buf.indexOf('\n')) >= 0) {
        const line = buf.slice(0, nl).trim();
        buf = buf.slice(nl + 1);
        if (line) { const err = handleEvent(JSON.parse(line), title, isRoot); if (err) failed = err; }
      }
    }
  } catch (e) {
    if (e.name !== 'AbortError') failed = e.message;
  }
  if (state.crawl === ctl) { state.busy = false; state.crawl = null; }
  if (failed) { state.lastError = failed; if (!quiet) status('Unable to complete: ' + failed, false, true); return false; }
  if (ctl.signal.aborted) return false;
  state.expanded.add(title);
  refreshInfo();
  if (isRoot) for (const ms of [1200, 4500]) setTimeout(() => { if (state.crawl === null) cons.resetView(); }, ms);
  if (quiet) return true;
  const took = ((performance.now() - t0) / 1000).toFixed(1);
  if (state.skipped) status(`Completed in ${took} s. ${state.skipped} topic(s) could not be expanded because Wikipedia is rate limiting requests; double-click them to retry.`, false, true);
  else status(`Completed in ${took} s`, false);
  return true;
}

function handleEvent(ev, rootTitle, isRoot) {
  switch (ev.type) {
    case 'node': {
      const parent = ev.parent || null;
      const n = cons.addNode(ev.node, ev.depth || 0, parent);
      if (n && isRoot && !ev.depth) {
        cons.setRoot(n.id);
        state.root = n.id;
        cons.select(n.id);
        cons.resetView();
      }
      break;
    }
    case 'edge':
      cons.addEdge(ev.source, ev.target, ev.weight, { zone: ev.zone, reason: ev.reason, mutual: ev.mutual });
      break;
    case 'progress':
      status(`Mapping… ${ev.expanded} pages analysed`, true);
      refreshInfoSoon();
      break;
    case 'warn': state.skipped = (state.skipped || 0) + 1; break;
    case 'error': return ev.message;
  }
  return null;
}

async function start(title, { push = true } = {}) {
  title = title.trim();
  if (!title) return;
  $('#welcome').classList.add('gone');
  cons.clear();
  state.expanded.clear();
  state.root = null;
  closeInfo();
  const s = state.settings;
  const ok = await runCrawl(title, { depth: s.depth, breadth: s.breadth, maxNodes: s.maxNodes, isRoot: true });
  if (ok && state.root && push) {
    history.replaceState(null, '', `#/${state.lang}/${slug(state.root)}`);
    document.title = `${state.root} · Wikinova`;
  }
  if (!state.root && !state.busy) $('#welcome').classList.remove('gone');
}

const expanding = new Set();
async function expandNode(id, depth = 1) {
  if (cons.nodes.length >= MAX_TOTAL) return toast('The map has reached its size limit');
  if (expanding.has(id)) return;
  // Never cancel a crawl that is already running; ask the user to wait instead.
  if (state.busy) return toast('Another expansion is still running. Try again in a moment.');
  expanding.add(id);
  refreshInfo();
  const s = state.settings;
  const before = cons.nodes.length;
  let ok = false;
  // Wikipedia throttles bursts, so retry transient failures with a back-off.
  for (let attempt = 1; attempt <= 3 && !ok; attempt++) {
    if (attempt > 1) {
      status(`Wikipedia is busy. Retrying “${id}” (attempt ${attempt} of 3)…`, true);
      await new Promise((r) => setTimeout(r, 2500 * attempt));
    }
    ok = await runCrawl(id, { depth, breadth: s.breadth, maxNodes: Math.min(s.maxNodes, 80), isRoot: false, quiet: true });
    if (!ok && !state.lastError) break; // cancelled, not an error
  }
  expanding.delete(id);
  if (ok) {
    cons.reheat();
    const added = cons.nodes.length - before;
    if (state.skipped) state.expanded.delete(id);
    status(added > 0
      ? `Added ${added} related topic${added === 1 ? '' : 's'} around “${id}”`
      : `No new related topics found around “${id}”`, false);
  } else if (state.lastError) {
    status(`Could not expand “${id}”: ${state.lastError}. Press Expand to try again.`, false, true);
  }
  refreshInfo();
}

// Keep the constellation growing: expand the most promising unexpanded star.
setInterval(() => {
  if (!$('#grow').checked || state.busy || !state.root || cons.nodes.length >= MAX_TOTAL) return;
  const cand = cons.nodes.filter((n) => !state.expanded.has(n.id) && n.strength > 0)
    .sort((a, b) => b.strength * (0.4 + b.data.importance) - a.strength * (0.4 + a.data.importance))[0];
  if (cand) expandNode(cand.id);
}, 1500);

// ------------------------------------------------------------ search
const qInput = $('#q'), sugg = $('#suggest');
let suggItems = [], suggIdx = -1, searchSeq = 0;
const doSearch = debounce(async () => {
  const q = qInput.value.trim();
  if (q.length < 2) return hideSugg();
  const seq = ++searchSeq;
  try {
    const r = await api(`/api/search?q=${encodeURIComponent(q)}&lang=${state.lang}&limit=8`);
    if (seq !== searchSeq) return;
    suggItems = r.hits;
    suggIdx = -1;
    sugg.innerHTML = r.hits.map((h, i) => `<li role="option" data-i="${i}"><b>${esc(h.title)}</b><small>${h.snippet.replace(/<(?!\/?mark)[^>]*>/g, '')}</small></li>`).join('')
      || '<li><small>No results</small></li>';
    sugg.hidden = false;
  } catch { hideSugg(); }
}, 180);
function hideSugg() { sugg.hidden = true; suggItems = []; suggIdx = -1; }
function markSugg() { [...sugg.children].forEach((li, i) => li.classList.toggle('on', i === suggIdx)); }
qInput.addEventListener('input', doSearch);
qInput.addEventListener('keydown', (e) => {
  if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
    if (!suggItems.length) return;
    e.preventDefault();
    suggIdx = (suggIdx + (e.key === 'ArrowDown' ? 1 : -1) + suggItems.length) % suggItems.length;
    markSugg();
  } else if (e.key === 'Escape') { hideSugg(); qInput.blur(); }
});
sugg.addEventListener('mousedown', (e) => {
  const li = e.target.closest('li[data-i]');
  if (!li) return;
  e.preventDefault();
  pickSuggestion(suggItems[+li.dataset.i]);
});
function pickSuggestion(h) { qInput.value = h.title; hideSugg(); qInput.blur(); start(h.title); }
$('#searchForm').addEventListener('submit', (e) => {
  e.preventDefault();
  const h = suggItems[suggIdx >= 0 ? suggIdx : 0];
  if (h && suggIdx >= 0) return pickSuggestion(h);
  hideSugg();
  start(qInput.value);
  qInput.blur();
});
qInput.addEventListener('blur', () => setTimeout(hideSugg, 120));
document.addEventListener('keydown', (e) => {
  if (e.key === '/' && document.activeElement !== qInput && !e.target.closest?.('input,textarea,select')) { e.preventDefault(); qInput.focus(); qInput.select(); }
  if (e.key === 'Escape') {
    if (!$('#drawer').hidden) closeArticle();
    else if (!$('#settings').hidden) toggleSettings(false);
    else if (cons?.selectedId) cons.select(null);
  }
});
$('#lang').addEventListener('change', (e) => { state.lang = e.target.value; store.set('lang', state.lang); if (state.root) start(qInput.value || state.root); });
$('#btnRandom').addEventListener('click', async () => {
  try { const r = await api(`/api/random?lang=${state.lang}`); qInput.value = r.title; start(r.title); } catch (e) { status('Unable to load: ' + e.message, false, true); }
});

// ------------------------------------------------------------ settings
function bindSetting(id, outId, key, fmtFn = (v) => v) {
  const el = $('#' + id), out = $('#' + outId);
  const apply = () => { state.settings[key] = +el.value; out.textContent = fmtFn(+el.value); store.set('settings', state.settings); };
  el.value = state.settings[key];
  el.addEventListener('input', apply);
  out.textContent = fmtFn(+el.value);
}
function toggleSettings(open) {
  const p = $('#settings');
  p.hidden = !open;
  $('#btnSettings').setAttribute('aria-expanded', String(open));
}
$('#btnSettings').addEventListener('click', () => toggleSettings($('#settings').hidden));
document.addEventListener('pointerdown', (e) => { if (!$('#settings').hidden && !e.target.closest('#settings, #btnSettings')) toggleSettings(false); });
$('#incoming').addEventListener('change', (e) => { state.settings.incoming = e.target.checked; store.set('settings', state.settings); });
$('#minw').addEventListener('input', (e) => { cons.setMinWeight(+e.target.value / 100); $('#oMin').textContent = e.target.value + '%'; });
$('#rotate').addEventListener('change', (e) => cons.setAutoRotate(e.target.checked));
$('#freeze').addEventListener('change', (e) => cons.setPaused(e.target.checked));
$('#showAll').addEventListener('change', (e) => cons.setShowAll(e.target.checked));

// ------------------------------------------------------------ legend
function renderLegend() {
  const counts = {};
  for (const n of cons.nodes) counts[n.data.type] = (counts[n.data.type] || 0) + 1;
  const hidden = cons.hiddenTypes;
  $('#legend').hidden = !cons.nodes.length;
  $('#legend').innerHTML = '<h3>Topic types</h3>' + Object.keys(TYPE_LABELS).filter((t) => counts[t] || hidden.has(t)).map((t) =>
    `<button data-t="${t}" class="${hidden.has(t) ? 'off' : ''}" style="color:${TYPE_COLORS[t]}"><i></i><span>${TYPE_LABELS[t]}</span><em>${counts[t] || 0}</em></button>`).join('')
    + '<div class="key"><b>Reading the map</b><br>Distance from the centre: relevance to the root topic.<br>Size: notability. Line weight: relationship strength.</div>';
}
$('#legend').addEventListener('click', (e) => {
  const b = e.target.closest('button[data-t]');
  if (!b) return;
  cons.setTypeHidden(b.dataset.t, !cons.hiddenTypes.has(b.dataset.t));
  renderLegend();
});

// ------------------------------------------------------------ info panel
function closeInfo() { $('#info').hidden = true; document.body.classList.remove('docked'); }
function refreshInfo() { if (cons.selectedId) showInfo(cons.get(cons.selectedId)); }
const refreshInfoSoon = debounce(refreshInfo, 400);

function showInfo(n) {
  const el = $('#info');
  if (!n) { closeInfo(); return; }
  const d = n.data, color = TYPE_COLORS[d.type] || TYPE_COLORS.other;
  const rel = n.id === state.root ? 1 : n.strength;
  const nb = cons.neighbors(n.id);
  const expanded = state.expanded.has(n.id);
  el.innerHTML = `
    ${d.thumbnail ? `<img class="thumb" src="${esc(d.thumbnail)}" alt="" referrerpolicy="no-referrer">` : ''}
    <button class="btn sm close" data-a="close" aria-label="Close">✕</button>
    <div class="body">
      <h2>${esc(d.title)}</h2>
      <div class="sub"><span class="tag"><i style="background:${color}"></i>${esc(d.typeLabel)}</span>${esc(d.description || '')}</div>
      ${d.extract ? `<p class="ext">${esc(d.extract)}</p>` : ''}
      <div class="stats">
        <div><b>${n.id === state.root ? 'Root' : Math.round(rel * 100) + '%'}</b><small>relevance to “${esc(state.root || 'root')}”</small><div class="meter"><i style="width:${Math.round(rel * 100)}%"></i></div></div>
        <div><b>${nb.length}</b><small>direct relationships</small></div>
        <div><b>${fmt(d.viewsPerDay)}</b><small>page views per day</small></div>
        <div><b>${fmt(d.langLinks)}</b><small>language editions</small></div>
      </div>
      <button class="btn expand" data-a="expand" ${expanded || expanding.has(n.id) ? 'disabled' : ''}>${expanding.has(n.id) ? 'Expanding…' : expanded ? '✓ Related topics shown' : '＋ Expand: show related topics'}</button>
      <div class="actions">
        <button class="btn sm outline" data-a="read">Read article</button>
        <button class="btn sm outline" data-a="focus">Focus</button>
        <button class="btn sm outline" data-a="pin">${n.pinned ? 'Unpin' : 'Pin'}</button>
        <button class="btn sm outline" data-a="root" ${n.id === state.root ? 'disabled' : ''}>Set as root</button>
        <a class="btn sm ghost" href="${esc(d.url)}" target="_blank" rel="noopener noreferrer">View on Wikipedia</a>
      </div>
      <h4>Strongest relationships</h4>
      <ul class="rel">${nb.slice(0, 14).map((x) => `<li data-id="${esc(x.node.id)}"><i style="background:${TYPE_COLORS[x.node.data.type] || '#aaa'}"></i><span>${esc(x.node.id)}</span><small title="${esc(x.edge.reason || '')}">${Math.round(x.edge.w * 100)}%</small></li>`).join('') || '<li><small>No relationships yet</small></li>'}</ul>
    </div>`;
  el.hidden = false;
  document.body.classList.add('docked');
}
$('#info').addEventListener('click', (e) => {
  const li = e.target.closest('li[data-id]');
  if (li) { cons.select(li.dataset.id); cons.focus(li.dataset.id); return; }
  const b = e.target.closest('button[data-a]');
  if (!b) return;
  const id = cons.selectedId;
  switch (b.dataset.a) {
    case 'close': cons.select(null); break;
    case 'read': openArticle(id); break;
    case 'expand': expandNode(id); break;
    case 'focus': cons.focus(id); break;
    case 'pin': cons.pin(id, !cons.get(id).pinned); refreshInfo(); break;
    case 'root': qInput.value = id; start(id); break;
  }
});

// tooltip
const tip = $('#tip');
function onHover(n, e) {
  if (!n) { tip.hidden = true; return; }
  const d = n.data;
  tip.innerHTML = `<b>${esc(d.title)}</b><small>${esc(d.typeLabel)}${d.description ? ' · ' + esc(d.description) : ''}</small>${n.id !== state.root ? `<small>${Math.round(n.strength * 100)}% relevance to root</small>` : ''}`;
  tip.hidden = false;
  if (e) {
    tip.style.left = Math.min(e.clientX + 16, innerWidth - 300) + 'px';
    tip.style.top = Math.min(e.clientY + 16, innerHeight - 90) + 'px';
  }
}

// ------------------------------------------------------------ article reader
const artHist = [];
let artCur = null;
async function openArticle(title, { back = false } = {}) {
  const dr = $('#drawer');
  dr.hidden = false; dr.setAttribute('aria-hidden', 'false');
  if (!back && artCur && artCur !== title) artHist.push(artCur);
  artCur = title;
  $('#dBack').disabled = artHist.length === 0;
  $('#dTitle').textContent = title;
  $('#dDesc').textContent = 'Loading…';
  $('#article').innerHTML = '<div class="load">Loading article…</div>';
  try {
    const a = await api(`/api/article?title=${encodeURIComponent(title)}&lang=${state.lang}`);
    if (artCur !== title) return;
    artCur = a.title;
    $('#dTitle').textContent = a.displayTitle || a.title;
    $('#dDesc').textContent = a.description || '';
    $('#dWiki').href = a.url;
    $('#article').innerHTML = a.html + `<div class="lic">Text from <a href="${esc(a.url)}" target="_blank" rel="noopener noreferrer">Wikipedia</a> (<a href="${esc(a.historyUrl)}" target="_blank" rel="noopener noreferrer">authors</a>), licensed <a href="${esc(a.license.url)}" target="_blank" rel="noopener noreferrer">${esc(a.license.name)}</a>.</div>`;
    $('#article').scrollTop = 0;
    $('#tabToc').innerHTML = a.toc.map((s) => `<a class="l${Math.min(s.level, 3)}" data-anchor="${esc(s.anchor)}">${esc(s.number)} ${esc(s.title)}</a>`).join('') || '<small>No sections</small>';
    $('#tabRefs').innerHTML = (a.references.length ? `<ol>${a.references.slice(0, 400).map((r) => `<li>${esc(r.text)}${r.url ? `<small><a href="${esc(r.url)}" target="_blank" rel="noopener noreferrer nofollow">${esc(r.domain || r.url)}</a></small>` : ''}</li>`).join('')}</ol>` : '<small>No references</small>')
      + (a.domains.length ? `<h5>Top sources</h5>${a.domains.map((d) => `<div class="row"><span>${esc(d.domain)}</span><span>${d.count}</span></div>`).join('')}` : '');
    $('#tabMeta').innerHTML = `<div class="row"><span>Words</span><span>${fmt(a.wordCount)}</span></div><div class="row"><span>Sections</span><span>${a.sectionCount}</span></div><div class="row"><span>Views / day</span><span>${fmt(a.viewsPerDay)}</span></div><div class="row"><span>Revision</span><span>${a.revisionId}</span></div>`
      + `<h5>Categories</h5>${a.categories.filter((c) => !c.hidden).slice(0, 30).map((c) => `<div class="row"><span>${esc(c.title)}</span></div>`).join('')}`;
  } catch (e) {
    if (artCur === title) { $('#dDesc').textContent = ''; $('#article').innerHTML = `<div class="load">Could not load this article: ${esc(e.message)}</div>`; }
  }
}
function closeArticle() { const d = $('#drawer'); d.hidden = true; d.setAttribute('aria-hidden', 'true'); artHist.length = 0; artCur = null; }
$('#dClose').addEventListener('click', closeArticle);
$('#dBack').addEventListener('click', () => { const t = artHist.pop(); if (t) openArticle(t, { back: true }); });
$('#dConst').addEventListener('click', () => { const t = artCur; closeArticle(); qInput.value = t; start(t); });
$('.drawer-side .tabs').addEventListener('click', (e) => {
  const b = e.target.closest('button[data-tab]');
  if (!b) return;
  document.querySelectorAll('.drawer-side .tabs button').forEach((x) => x.classList.toggle('on', x === b));
  for (const t of ['toc', 'refs', 'meta']) $('#tab' + t[0].toUpperCase() + t.slice(1)).hidden = t !== b.dataset.tab;
});
$('#tabToc').addEventListener('click', (e) => {
  const a = e.target.closest('a[data-anchor]');
  if (!a) return;
  const t = document.getElementById(a.dataset.anchor) || $('#article').querySelector(`[id="${CSS.escape(a.dataset.anchor)}"]`);
  t?.scrollIntoView({ behavior: 'smooth', block: 'start' });
});
$('#article').addEventListener('click', (e) => {
  const a = e.target.closest('a');
  if (!a) return;
  if (a.classList.contains('cx-wikilink')) { e.preventDefault(); openArticle(a.dataset.cxTitle); return; }
  const href = a.getAttribute('href') || '';
  if (href.startsWith('#')) { e.preventDefault(); document.getElementById(href.slice(1))?.scrollIntoView({ behavior: 'smooth' }); }
  else if (a.classList.contains('cx-redlink')) e.preventDefault();
});

// ------------------------------------------------------------ footer actions
function download(blob, name) {
  const u = URL.createObjectURL(blob), a = document.createElement('a');
  a.href = u; a.download = name; a.click();
  setTimeout(() => URL.revokeObjectURL(u), 2000);
}
$('#btnJson').addEventListener('click', () => {
  if (!cons.nodes.length) return;
  download(new Blob([JSON.stringify(cons.toJSON(), null, 1)], { type: 'application/json' }), `wikinova-${slug(state.root || 'graph')}.json`);
});
$('#btnShot').addEventListener('click', async () => {
  const b = await cons.screenshot();
  if (b) download(b, `wikinova-${slug(state.root || 'graph')}.png`); else toast('Image export is not available in this browser');
});
$('#btnShare').addEventListener('click', async () => {
  try { await navigator.clipboard.writeText(location.href); toast('Link copied to clipboard'); } catch { toast(location.href); }
});
$('#btnFit').addEventListener('click', () => cons.resetView());

function updateCounts() {
  $('#stCounts').textContent = cons.nodes.length ? `${cons.nodes.length} stars · ${cons.edges.length} links` : '';
  renderLegendSoon();
}
const renderLegendSoon = debounce(() => renderLegend(), 150);

// ------------------------------------------------------------ boot
function parseHash() {
  const m = location.hash.match(/^#\/([a-z][a-z0-9-]*)\/(.+)$/);
  return m ? { lang: m[1], title: decodeURIComponent(m[2]).replace(/_/g, ' ') } : null;
}

async function boot() {
  { const saved = store.get('settings', {}); if (saved.v !== 2) { saved.breadth = 16; saved.maxNodes = 260; saved.depth = Math.max(saved.depth || 2, 2); saved.v = 2; store.set('settings', saved); } Object.assign(state.settings, saved); }
  state.lang = store.get('lang', 'en');
  $('#lang').value = state.lang;
  if ($('#lang').value !== state.lang) state.lang = $('#lang').value;
  bindSetting('depth', 'oDepth', 'depth');
  bindSetting('breadth', 'oBreadth', 'breadth');
  bindSetting('maxNodes', 'oMax', 'maxNodes');
  $('#incoming').checked = !!state.settings.incoming;
  $('#oMin').textContent = '0%';
  $('#examples').innerHTML = EXAMPLES.map((t) => `<button>${esc(t)}</button>`).join('');
  $('#examples').addEventListener('click', (e) => { const b = e.target.closest('button'); if (b) { qInput.value = b.textContent; start(b.textContent); } });

  status('Starting renderer…', true);
  try {
    cons = await Constellation.create($('#stage'), {
      onSelect: (n) => showInfo(n),
      onHover,
      onOpen: (n) => { cons.select(n.id); if (!state.expanded.has(n.id)) expandNode(n.id); },
      onChange: updateCounts,
    });
  } catch (e) {
    status('The 3D renderer could not start: ' + e.message, false, true);
    return;
  }
  $('#stBackend').textContent = cons.backend;
  $('#stBackend').title = cons.backend === 'WebGPU' ? 'Rendering with WebGPU' : 'WebGPU unavailable: using WebGL2 fallback';
  status('Ready', false);
  window.wikinova = { cons, state, start, expandNode };

  const h = parseHash();
  if (h) { if (h.lang !== state.lang && [...$('#lang').options].some((o) => o.value === h.lang)) { state.lang = h.lang; $('#lang').value = h.lang; } qInput.value = h.title; start(h.title, { push: false }); }
  window.addEventListener('hashchange', () => { const x = parseHash(); if (x && x.title !== state.root) { qInput.value = x.title; start(x.title, { push: false }); } });
}
boot();
