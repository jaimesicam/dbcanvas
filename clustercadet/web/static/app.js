'use strict';
// Cluster Cadet's page. It draws what GET /api/state says and sends every move to
// POST /api/act; the engine in the server decides everything.

const S = {
  view: null, viewText: '', rev: 0,
  catalog: null, catHash: '', idx: null,
  route: { page: 'today' },
  selModule: '',
  hints: {},          // lab instance -> hints shown
  scenes: {},         // scene key -> step index
  predicted: {},      // scene key + step -> chosen option
  conceptAnswer: null,
  busy: false,
};

const LEVELS = ['basic', 'intermediate', 'advanced'];
const LEVEL_NAME = { basic: 'Basic', intermediate: 'Intermediate', advanced: 'Advanced' };
const STATUS_NAME = { none: 'Coming later', locked: 'Locked', unlocked: 'Ready to start', in_progress: 'In progress', mastered: 'Mastered', fluent: 'Fluent', needs: 'Needs more from the stack' };
const STAGES = [['learn', 'Learn'], ['memorize', 'Memorize'], ['guided', 'Guided lab'], ['gate', 'Gate']];

// ---------------------------------------------------------------- helpers

const $ = (sel, root = document) => root.querySelector(sel);
function h (s) { return String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c])); }
// md: escaped text with `code` and **bold**.
function md (s) {
  return h(s).replace(/`([^`]+)`/g, '<code>$1</code>').replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>').replace(/(^|[\s(])\*([^*\s][^*]*?)\*(?=[\s.,;:!?)]|$)/g, '$1<em>$2</em>');
}
function ext (url, label) {
  if (!/^https:\/\//.test(url || '')) return h(label || url || '');
  return `<a class="ext" href="${h(url)}" target="_blank" rel="noopener noreferrer">${h(label || shortURL(url))}</a>`;
}
function shortURL (u) {
  try { const x = new URL(u); return x.hostname.replace(/^www\./, '') + x.pathname.replace(/\/$/, '') + (x.hash || ''); } catch { return u; }
}
function src (url) { return url ? `<div class="src muted">Source: ${ext(url)}</div>` : ''; }
function toast (msg) {
  const t = $('#toast');
  t.textContent = msg;
  t.classList.add('show');
  clearTimeout(toast.t);
  toast.t = setTimeout(() => t.classList.remove('show'), 3200);
}
// ask shows an in-page dialog instead of the browser's built-in ones: a title, a short
// explanation, and two buttons; with input it also takes a line of text. It resolves to true (or
// the text) when confirmed, and to false (or null) on Cancel, Escape or a click outside.
function ask ({ title, body = '', ok = 'OK', cancel = 'Cancel', danger = false, input = null }) {
  return new Promise((resolve) => {
    const prev = document.activeElement;
    const wrap = document.createElement('div');
    wrap.className = 'dlg-back';
    wrap.innerHTML = `<div class="dlg" role="dialog" aria-modal="true" aria-labelledby="dlg-t">
      <h3 id="dlg-t">${h(title)}</h3>${body ? `<p class="small muted">${h(body)}</p>` : ''}
      ${input ? `<input type="text" class="dlg-in" placeholder="${h(input.placeholder || '')}" aria-label="${h(input.label || title)}">` : ''}
      <div class="row dlg-btns"><button data-dlg="no">${h(cancel)}</button><button class="${danger ? 'primary danger-fill' : 'primary'}" data-dlg="yes">${h(ok)}</button></div></div>`;
    const field = wrap.querySelector('.dlg-in');
    const done = (yes) => {
      wrap.remove(); document.removeEventListener('keydown', key, true);
      if (prev && prev.focus) prev.focus();
      resolve(input ? (yes ? field.value.trim() || null : null) : yes);
    };
    const key = (e) => {
      if (e.key === 'Escape') { e.preventDefault(); done(false); }
      if (e.key === 'Enter' && (input || document.activeElement?.dataset?.dlg !== 'no')) { e.preventDefault(); done(true); }
      if (e.key === 'Tab') { // keep focus inside the dialog
        const f = [...wrap.querySelectorAll('input,button')];
        const i = f.indexOf(document.activeElement);
        if (e.shiftKey && i <= 0) { e.preventDefault(); f[f.length - 1].focus(); } else if (!e.shiftKey && i === f.length - 1) { e.preventDefault(); f[0].focus(); }
      }
    };
    wrap.addEventListener('click', (e) => { if (e.target === wrap) done(false); const b = e.target.closest('[data-dlg]'); if (b) done(b.dataset.dlg === 'yes'); });
    document.addEventListener('keydown', key, true);
    document.body.appendChild(wrap);
    (field || wrap.querySelector('[data-dlg="yes"]')).focus();
  });
}
// cmds shows commands one per line; a long one wraps with a hanging indent instead of being cut.
// plainTicket drops a ticket's sender: the course reads as plain tickets.
function plainTicket (t) { return String(t || '').replace(/^\*\*(LL-\d+) from [^:*]+:\*\*/, '**Ticket $1:**'); }
function cmds (list) {
  if (!(list || []).length) return '';
  return `<pre class="cmds"><code>${list.map((c) => `<span class="cmd">${h(c)}</span>`).join('')}</code></pre>`;
}
function fmtSecs (s) { s = Math.max(0, s | 0); return s < 60 ? `${s}s` : `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`; }
function skillURL (id, level, stage) { return `#/skill/${encodeURIComponent(id)}/${level}${stage ? '/' + stage : ''}`; }

async function act (body) {
  if (S.busy) return null;
  S.busy = true;
  try {
    const r = await fetch('api/act', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) });
    const j = await r.json().catch(() => ({}));
    if (!r.ok) { toast(j.error || `Failed (${r.status})`); return null; }
    return j.result ?? {};
  } catch (e) {
    toast('The app did not answer: ' + e.message);
    return null;
  } finally {
    S.busy = false;
    poll(true);
  }
}

function buildIndex (cat) {
  const ix = { skills: {}, modules: {}, labs: {}, cards: {} };
  for (const p of cat?.packs || []) {
    for (const m of p.modules || []) ix.modules[m.id] = m;
    for (const s of p.skills || []) {
      ix.skills[s.id] = s;
      for (const lv of Object.keys(s.levels || {})) for (const c of s.levels[lv].knowByHeart || []) ix.cards[c.id] = { skill: s.id, level: lv, card: c };
    }
    for (const l of p.labs || []) ix.labs[l.id] = l;
  }
  return ix;
}

// ---------------------------------------------------------------- polling

async function poll (force) {
  try {
    const r = await fetch(`api/state?since=${force ? 0 : S.rev}`, { cache: 'no-store' });
    if (r.status === 204) return;
    const text = await r.text();
    const v = JSON.parse(text);
    S.rev = v.rev;
    if (v.catalogHash && v.catalogHash !== S.catHash) {
      const c = await fetch('api/catalog', { cache: 'no-store' });
      S.catalog = await c.json();
      S.idx = buildIndex(S.catalog);
      S.catHash = v.catalogHash;
      S.viewText = '';
    }
    if (text === S.viewText) return;
    S.view = v;
    S.viewText = text;
    if (v.now) S.skew = Date.parse(v.now) - Date.now();
    render();
  } catch { /* the next poll tries again */ }
}
setInterval(poll, 1000);

// The lab timer and the exam's countdown tick without redrawing the page.
setInterval(() => {
  const el = $('#lab-timer');
  const l = S.view?.lab;
  if (el && l && l.state === 'ready') el.textContent = fmtSecs((Date.now() - Date.parse(l.started)) / 1000);
  for (const e of document.querySelectorAll('[data-exam-left]')) e.textContent = fmtLeft(examLeft(S.view?.exam));
}, 500);

// ---------------------------------------------------------------- routing

function parseRoute () {
  const p = location.hash.replace(/^#\/?/, '').split('/');
  if (p[0] === 'map') return { page: 'map' };
  if (p[0] === 'reviews') return { page: 'reviews' };
  if (p[0] === 'rush') return { page: 'exam' };
  if (p[0] === 'drills') return { page: 'drills' };
  if (p[0] === 'skill' && p[1]) return { page: 'skill', skill: decodeURIComponent(p[1]), level: p[2] || '', stage: p[3] || '' };
  return { page: 'today' };
}
addEventListener('hashchange', () => { S.route = parseRoute(); S.conceptAnswer = null; render(); $('#main').focus({ preventScroll: true }); scrollTo(0, 0); });
S.route = parseRoute();

// ---------------------------------------------------------------- render

// render redraws the page and keeps what the reader had opened: a <details> stays open (or
// shut) across a redraw, and a scrolled <pre> stays where it was.
function render () {
  const key = (d, i) => (d.id || d.querySelector('summary')?.textContent.trim() || '') + '#' + i;
  const state = {}; const count = {};
  const each = (fn) => { for (const k in count) delete count[k]; for (const d of document.querySelectorAll('#main details')) { const t = d.id || d.querySelector('summary')?.textContent.trim() || ''; count[t] = (count[t] || 0) + 1; fn(d, key(d, count[t])); } };
  each((d, k) => { state[k] = { open: d.open, top: d.querySelector('pre')?.scrollTop || 0 }; });
  const y = scrollY;
  renderPage();
  each((d, k) => { const o = state[k]; if (!o) return; d.open = o.open; const pre = d.querySelector('pre'); if (pre && o.top) pre.scrollTop = o.top; });
  if (S.keepScroll !== location.hash) S.keepScroll = location.hash; else if (Math.abs(scrollY - y) > 2) scrollTo(0, y);
}

function renderPage () {
  const v = S.view;
  // Keep what is being typed across a redraw.
  const focused = document.activeElement?.id;
  const typed = {};
  for (const i of document.querySelectorAll('input[type=text]')) typed[i.id] = i.value;

  renderHeader(v);
  if (v?.stack?.id) Term.hello(v.stack.id);
  autoTerminal(v);
  const main = $('#main');
  if (!v) { main.innerHTML = '<p class="muted pad">Loading…</p>'; return; }
  if (!v.ready) {
    main.innerHTML = `<div class="card"><h2>Waiting for DBCanvas</h2><p class="muted">Cluster Cadet gets its content packs and your saved progress from DBCanvas, which syncs with this app every few seconds once the stack is deployed.</p>${problems(v)}</div>`;
    return;
  }
  if (Story.handles(v)) {
    main.innerHTML = problems(v) + Story.page(v);
    for (const [id, val] of Object.entries(typed)) { const i = document.getElementById(id); if (i && !i.value) i.value = val; }
    const f = focused && document.getElementById(focused);
    if (f) f.focus();
    afterRender();
    return;
  }
  let html = problems(v);
  // A Friday rush's lab is shown on the rush page only: elsewhere it would give its skill,
  // its checks and its hints away.
  const pv = v.lab?.kind === 'exam' && S.route.page !== 'exam' ? { ...v, lab: null } : v;
  const x = v.exam;
  if (x && x.state !== 'done' && !['exam', 'today'].includes(S.route.page)) html += `<div class="banner">Friday rush in progress: ticket ${x.idx + 1} of ${x.tasks.length}, <span data-exam-left>${fmtLeft(examLeft(x))}</span> left. <a href="#/rush">Back to the rush</a></div>`;
  switch (S.route.page) {
    case 'map': html += pageMap(pv); break;
    case 'reviews': html += pageReviews(pv); break;
    case 'skill': html += pageSkill(pv); break;
    case 'exam': html += pageExam(v); break;
    case 'drills': html += pageDrills(pv); break;
    default: html += pageToday(pv);
  }
  main.innerHTML = html;
  for (const [id, val] of Object.entries(typed)) { const i = document.getElementById(id); if (i && !i.value) i.value = val; }
  const f = focused && document.getElementById(focused);
  if (f) f.focus();
  else { const auto = $('[data-autofocus]'); if (auto) auto.focus(); }
  afterRender();
}

function problems (v) {
  return (v.problems || []).map((p) => `<div class="warnbox small" style="margin-bottom:12px">${h(p)}</div>`).join('');
}

function renderHeader (v) {
  if (Story.header(v)) return;
  for (const a of document.querySelectorAll('[data-nav]')) {
    if (a.dataset.nav === S.route.page) a.setAttribute('aria-current', 'page'); else a.removeAttribute('aria-current');
  }
  // More than one track: the pill picks which skill map is shown. Progress is shared.
  const tracks = v?.track?.tracks || [];
  const pill = $('#track-pill');
  if (tracks.length > 1) {
    const want = tracks.map((t) => t.url + t.title).join() + v.track.id;
    if (pill.dataset.key !== want) {
      pill.dataset.key = want;
      pill.innerHTML = `<select id="track-select" aria-label="Track">${tracks.map((t) => `<option value="${h(t.url)}" ${t.url === v.track.id ? 'selected' : ''}>${h(t.title)}</option>`).join('')}</select>`;
    }
  } else pill.textContent = v?.track?.title || '';
  const b = $('#due-badge');
  const due = v?.today?.dueCards || 0;
  b.hidden = !due;
  b.textContent = due;
  if (!v) return;
  const c = v.cluster || {};
  const nodes = 1 + (c.workers || []).length;
  let cl = '';
  if (!v.online) cl = '<span><span class="dot bad"></span>DBCanvas not syncing</span>';
  else if (c.error) cl = `<span title="${h(c.error)}"><span class="dot warn"></span>${h(v.stack?.frame || 'cluster')}: ${h(c.error).slice(0, 60)}</span>`;
  else if (c.controlPlane) cl = `<span><span class="dot ok"></span>${h(v.stack?.frame || 'cluster')} · ${nodes} node${nodes > 1 ? 's' : ''} · ${h(c.version || '')}</span>`;
  const streak = v.today?.streak ? `<span>${v.today.streak}-day streak</span>` : '';
  const story = v.mode === 'course' && (S.catalog?.stories || []).length ? '<button class="ghost tiny" data-s="mode" data-mode="story" title="Switch to the story: the same labs, as a story">story</button>' : '';
  $('#status').innerHTML = streak + cl + story;
}

// ---------------------------------------------------------------- Today

function pageToday (v) {
  const t = v.today || {};
  let html = t.resume ? `<div class="banner">${h(t.resume)}</div>` : '';
  html += '<div class="grid g2"><div>';
  const x = v.exam;
  if (x && x.state !== 'done') html += `<div class="card next"><div style="flex:1"><div class="label">Friday rush in progress</div><div class="what">Ticket ${x.idx + 1} of ${x.tasks.length} · <span data-exam-left>${fmtLeft(examLeft(x))}</span> left</div></div><a class="btn primary" href="#/rush">Back to the rush</a></div>`;
  else if (v.lab && v.lab.kind !== 'exam' && (!['passed', 'failed'].includes(v.lab.state) || v.lab.kind === 'review')) html += `<div class="card">${labPanel(v)}</div>`;
  if (!v.lab && (v.repair || (v.health && !v.health.ok))) {
    html += `<div class="card"><h3>Cluster health</h3>${v.health && !v.health.ok ? `<ul class="small">${(v.health.problems || []).map((p) => `<li>${h(p)}</li>`).join('')}</ul>` : ''}<button data-act="health-check">Check again</button>${repairPanel(v)}</div>`;
  }
  const n = t.next;
  if (n) {
    let btn = '';
    if (n.kind === 'cards') btn = '<a class="btn primary" href="#/reviews" style="background:var(--brand);color:#fff;border-color:var(--brand)">Review cards</a>';
    else if (n.kind === 'review' || n.kind === 'refresh') btn = `<button class="primary" data-act="lab-start" data-skill="${h(n.skill)}" data-level="${n.level}" data-kind="review">Start the lab</button>`;
    else if (n.skill) btn = `<a class="btn" href="${skillURL(n.skill, n.level)}" style="background:var(--brand);color:#fff;border-color:var(--brand);font-weight:600">${n.kind === 'start' ? 'Start' : 'Continue'}</a>`;
    html += `<div class="card next"><div style="flex:1"><div class="label">Next up</div><div class="what">${h(n.text)}</div></div>${btn}</div>`;
  }
  if ((t.dueLabs || []).length > 1) {
    html += `<div class="card"><h3>Labs due</h3>${t.dueLabs.map((d) => `<div class="skill-row"><span>${h(d.text)}</span><button data-act="lab-start" data-skill="${h(d.skill)}" data-level="${d.level}" data-kind="review">Start</button></div>`).join('')}</div>`;
  }
  html += todayExtras(v);
  html += storyCard(v);
  html += '</div><div>';
  html += `<div class="card"><div class="grid g3" style="gap:8px">
    <div><div class="stat">${t.mastered || 0}<span class="muted small">/${t.total || 0}</span></div><div class="tiny muted">levels mastered</div></div>
    <div><div class="stat">${t.dueCards || 0}</div><div class="tiny muted">cards due</div></div>
    <div><div class="stat">${t.streak || 0}</div><div class="tiny muted">day streak</div></div></div></div>`;
  html += goalCard(v);
  html += `<div class="card"><h3>Areas</h3>${(v.track?.areas || []).map((a) => `<div style="margin-top:10px"><div class="row spread small"><span>${h(a.title)}</span><span class="muted">${a.mastered}/${a.total}</span></div><div class="bar"><span style="width:${a.total ? Math.round(100 * a.mastered / a.total) : 0}%"></span></div></div>`).join('')}</div>`;
  html += '</div></div>';
  return html;
}

// goalCard is today's practice against the daily goal, and the learner's settings.
function goalCard (v) {
  const t = v.today || {}; const st = v.settings || {};
  const goal = t.goal || 10; const done = t.goalDone || 0;
  const pct = Math.min(100, Math.round(100 * done / goal));
  const opt = (val, cur, label) => `<option value="${val}" ${String(val) === String(cur) ? 'selected' : ''}>${label}</option>`;
  const goals = [5, 10, 20, 30, 50]; if (!goals.includes(goal)) goals.push(goal);
  return `<div class="card"><div class="row spread small"><h3 style="margin:0">Today</h3><span class="muted">${done}/${goal} steps${done >= goal ? ' · goal reached' : ''}</span></div>
    <div class="bar" style="margin-top:8px"><span style="width:${pct}%"></span></div>
    <p class="tiny muted">A step is a card answered, a stage finished or a lab checked.</p>
    <div class="row small" style="gap:12px;flex-wrap:wrap">
      <label>Daily goal <select id="goal-select">${goals.sort((a, b) => a - b).map((g) => opt(g, goal, g + ' steps')).join('')}</select></label>
      <label>Animations <select id="motion-select">${opt('normal', st.motion, 'normal')}${opt('slow', st.motion, 'slow')}${opt('off', st.motion, 'off')}</select></label>
    </div></div>`;
}

function storyCard (v) {
  const story = v.track?.story;
  // The course reads as plain tickets; the story is a mode of its own.
  if (!story || v.mode === 'course') return '';
  return `<div class="card"><h3>Load meets Ladle</h3><p class="small muted" style="margin-bottom:0">${md(story)}</p></div>`;
}

// ---------------------------------------------------------------- skill map

const COL_W = 168; const ROW_PAD = 12;
// Every chip is one height and a row is that plus a gap, so a two-line title cannot run into
// the chip under it.
const CHIP_H = 80; const ROW_H = 92;

// moduleState is what a module's chip says at a glance, from its levels: where the learner
// can go now comes first, then what is done, then why not.
function moduleState (m) {
  const ls = LEVELS.map((l) => m.levels[l]).filter((x) => x && x !== 'none');
  const done = ls.filter((x) => x === 'mastered' || x === 'fluent').length;
  if (ls.includes('in_progress')) return { cls: 'progress', label: 'In progress' };
  if (ls.includes('unlocked')) return { cls: 'ready', label: done ? `Ready · ${done}/${ls.length}` : 'Ready' };
  if (ls.length && done === ls.length) return { cls: 'done', label: '✓ Mastered' };
  if (done) return { cls: 'part', label: `${done}/${ls.length} mastered` };
  if (ls.includes('needs')) return { cls: 'locked', label: 'Not on this stack' };
  if (!ls.length) return { cls: 'locked', label: 'Coming later' };
  return { cls: 'locked', label: 'Locked' };
}

function pageMap (v) {
  const t = v.track;
  if (!t) return '<div class="card">No track in the content packs.</div>';
  const byArea = {};
  for (const m of t.modules) (byArea[m.area] = byArea[m.area] || []).push(m);
  const sel = S.selModule && t.modules.find((m) => m.id === S.selModule);
  let lanes = '';
  // A module in area "none" (the working kit) counts in no area: it gets a lane of its own first.
  const lanesOf = (byArea.none ? [{ id: 'none', title: 'Before the areas', none: true }] : []).concat(t.areas);
  for (const a of lanesOf) {
    const ms = byArea[a.id] || [];
    // Modules in the same column of one lane stack.
    const used = {};
    const chips = ms.map((m) => {
      const k = m.col;
      const slot = used[k] = (used[k] ?? -1) + 1;
      const ms2 = moduleState(m);
      return `<button class="chip ${ms2.cls} ${sel && sel.id === m.id ? 'sel' : ''}" data-module="${h(m.id)}" style="left:${m.col * COL_W}px;top:${ROW_PAD + slot * ROW_H}px;height:${CHIP_H}px" aria-label="${h(m.code + ' ' + m.title + ': ' + ms2.label.replace('✓ ', ''))}" title="${h(m.title)}">
        <span class="chead"><span class="code">${h(m.code)}</span><span class="state">${ms2.cls === 'locked' ? LOCK : ''}${h(ms2.label)}</span></span><span class="t">${h(m.title)}</span>
        <span class="dots">${LEVELS.map((l) => `<span class="lv ${m.levels[l]}" title="${LEVEL_NAME[l]}: ${STATUS_NAME[m.levels[l]] || m.levels[l]}"></span>`).join('')}</span></button>`;
    }).join('');
    const h2 = Math.max(1, ...Object.values(used).map((n) => n + 1)) * ROW_H + ROW_PAD;
    lanes += `<div class="lane" data-area="${h(a.id)}"><div class="lane-title">${h(a.title)}${a.none ? '<small>counts in no area</small>' : `<small>${a.mastered}/${a.total} mastered</small>`}</div><div class="lane-cells" style="height:${h2}px;min-width:${(Math.max(0, ...ms.map((m) => m.col)) + 1) * COL_W}px">${chips}</div></div>`;
  }
  const legend = `<div class="legend"><span class="key ready">Ready</span><span class="key progress">In progress</span><span class="key done">Mastered</span><span class="key locked">${LOCK}Locked</span>
    <span class="sep"></span><span>Dots: Basic · Intermediate · Advanced</span>
    <span><span class="lv"></span>locked</span><span><span class="lv unlocked"></span>ready</span><span><span class="lv in_progress"></span>in progress</span><span><span class="lv mastered"></span>mastered</span><span><span class="lv fluent"></span>fluent</span><span><span class="lv none"></span>coming later</span></div>`;
  return `<div class="grid map-grid ${sel ? 'picked' : ''}"><div class="card"><div class="row spread"><h2>${h(t.title)}</h2>${legend}</div>
    <p class="small muted" style="margin:8px 0 0">${sel ? '' : 'Pick a module to see its skills and what it requires, or right-click one for its levels and documentation. Locked skills can still be read; the gate decides when they count.'}</p>
    <div class="map-wrap" style="margin-top:10px"><div class="lanes" id="lanes">${lanes}<svg class="edges" id="edges"></svg></div></div></div>
    ${sel ? `<div class="side">${moduleSide(v, sel)}</div>` : ''}</div>`;
}

// LOCK is a small padlock for a chip that cannot be started yet.
const LOCK = '<svg class="lock" viewBox="0 0 12 12" width="10" height="10" aria-hidden="true"><rect x="2.2" y="5.4" width="7.6" height="5.4" rx="1.2" fill="currentColor"/><path d="M4 5.4V3.9a2 2 0 0 1 4 0v1.5" fill="none" stroke="currentColor" stroke-width="1.3"/></svg>';

function moduleSide (v, m) {
  if (!m) return '<div class="card"><h3>Pick a module</h3><p class="small muted">Select a module to see its skills and what it requires. Locked skills can still be read; the gate decides when they count.</p></div>';
  const mod = S.idx.modules[m.id] || {};
  const req = (m.requires || []).map((r) => { const x = v.track.modules.find((y) => y.id === r); return x ? `${x.code} ${x.title}` : r; });
  let html = `<div class="card"><div class="code mono tiny muted">${h(m.code)}</div><h2>${h(m.title)}</h2>`;
  html += `<p class="small muted">${req.length ? 'Requires ' + h(req.join(', ')) : 'Where everything starts.'}</p>`;
  for (const sid of m.skills) {
    const s = S.idx.skills[sid];
    if (!s) continue;
    html += `<div class="skill-row" style="flex-direction:column;align-items:stretch"><strong>${h(s.title)}</strong><div class="row" style="margin-top:6px">`;
    for (const l of LEVELS) {
      if (!s.levels[l]) continue;
      const st = v.skills[sid]?.[l]?.status || 'locked';
      html += `<a class="status-tag ${st}" href="${skillURL(sid, l)}">${LEVEL_NAME[l]} · ${STATUS_NAME[st]}</a>`;
    }
    html += '</div></div>';
  }
  if ((mod.docs || []).length) html += `<div class="small" style="margin-top:12px">Docs: ${mod.docs.map((d) => ext(d.url, d.title)).join(' · ')}</div>`;
  return html + '</div>';
}

function drawEdges () {
  const svg = $('#edges'); const lanes = $('#lanes');
  if (!svg || !lanes) return;
  const box = lanes.getBoundingClientRect();
  svg.setAttribute('width', lanes.scrollWidth);
  svg.setAttribute('height', lanes.scrollHeight);
  const pos = {};
  for (const c of lanes.querySelectorAll('.chip')) {
    const r = c.getBoundingClientRect();
    pos[c.dataset.module] = { x1: r.left - box.left, x2: r.right - box.left, y: r.top - box.top + r.height / 2 };
  }
  let paths = '';
  for (const m of S.view.track.modules) {
    for (const r of m.requires || []) {
      const a = pos[r]; const b = pos[m.id];
      if (!a || !b) continue;
      const hot = S.selModule === m.id || S.selModule === r;
      // A link into a module that can be worked on is drawn; one into a locked module is faint.
      const open = moduleState(m).cls !== 'locked';
      const mx = (a.x2 + b.x1) / 2;
      paths += `<path class="${hot ? 'hot' : open ? 'open' : ''}" d="M${a.x2},${a.y} C${mx},${a.y} ${mx},${b.y} ${b.x1},${b.y}"/>`;
    }
  }
  svg.innerHTML = paths;
}

// ---------------------------------------------------------------- chip menu

// A right-click on a chip, or the menu key (Shift+F10) on a focused one, opens the module's
// properties: each level with where the learner stands, a link into it, and the module's
// documentation.
function chipMenu (chip, x, y) {
  closeChipMenu();
  const m = (S.view?.track?.modules || []).find((x) => x.id === chip.dataset.module);
  if (!m) return;
  const mod = S.idx.modules[m.id] || {};
  const many = m.skills.length > 1;
  let html = `<div class="cm-head"><span class="code mono tiny muted">${h(m.code)}</span><strong>${h(m.title)}</strong></div>`;
  for (const sid of m.skills) {
    const s = S.idx.skills[sid];
    if (!s) continue;
    if (many) html += `<div class="cm-label">${h(s.title)}</div>`;
    for (const l of LEVELS) {
      const st = s.levels[l] ? S.view.skills[sid]?.[l]?.status || 'locked' : 'none';
      const tag = `<span class="status-tag ${st}">${STATUS_NAME[st] || st}</span>`;
      html += st === 'none'
        ? `<span class="cm-item" role="menuitem" aria-disabled="true" tabindex="-1"><span class="lv none"></span>${LEVEL_NAME[l]}${tag}</span>`
        : `<a class="cm-item" role="menuitem" tabindex="-1" href="${skillURL(sid, l)}"><span class="lv ${st}"></span>${LEVEL_NAME[l]}${tag}</a>`;
    }
  }
  html += '<div class="cm-sep" role="separator"></div><div class="cm-label">Documentation</div>';
  const docs = (mod.docs || []).filter((d) => /^https:\/\//.test(d.url || ''));
  html += docs.length
    ? docs.map((d) => `<a class="cm-item ext" role="menuitem" tabindex="-1" href="${h(d.url)}" target="_blank" rel="noopener noreferrer">${h(d.title || shortURL(d.url))}</a>`).join('')
    : '<span class="cm-item" role="menuitem" aria-disabled="true" tabindex="-1">No documentation linked</span>';
  const menu = document.createElement('div');
  menu.className = 'chip-menu';
  menu.setAttribute('role', 'menu');
  menu.setAttribute('aria-label', `${m.code} ${m.title}: properties`);
  menu.dataset.for = m.id;
  menu.innerHTML = html;
  document.body.appendChild(menu);
  // Kept inside the window: a menu opened near the right or bottom edge opens the other way.
  const r = menu.getBoundingClientRect();
  menu.style.left = Math.max(4, Math.min(x, innerWidth - r.width - 4)) + 'px';
  menu.style.top = Math.max(4, y + r.height > innerHeight - 4 ? y - r.height : y) + 'px';
  menu.querySelector('a.cm-item')?.focus();
}

function closeChipMenu (refocus) {
  const menu = $('.chip-menu');
  if (!menu) return;
  menu.remove();
  if (refocus) document.querySelector(`.chip[data-module="${CSS.escape(menu.dataset.for)}"]`)?.focus();
}

document.addEventListener('contextmenu', (ev) => {
  // Inside the menu the browser's own menu opens, to copy a documentation link.
  if (ev.target.closest('.chip-menu')) return;
  const chip = ev.target.closest('.chip');
  if (!chip) { closeChipMenu(); return; }
  ev.preventDefault();
  if (ev.clientX || ev.clientY) chipMenu(chip, ev.clientX, ev.clientY);
  else { const r = chip.getBoundingClientRect(); chipMenu(chip, r.left, r.bottom + 4); }
});
document.addEventListener('keydown', (ev) => {
  // Not every browser turns the menu key or Shift+F10 into a contextmenu event.
  const chip = ev.target.closest?.('.chip');
  if (chip && (ev.key === 'ContextMenu' || (ev.shiftKey && ev.key === 'F10'))) {
    ev.preventDefault();
    const r = chip.getBoundingClientRect();
    chipMenu(chip, r.left, r.bottom + 4);
    return;
  }
  const menu = $('.chip-menu');
  if (!menu) return;
  if (ev.key === 'Escape') { ev.preventDefault(); closeChipMenu(true); return; }
  if (ev.key === 'Tab') { closeChipMenu(true); ev.preventDefault(); return; }
  if (ev.key !== 'ArrowDown' && ev.key !== 'ArrowUp' && ev.key !== 'Home' && ev.key !== 'End') return;
  ev.preventDefault();
  const items = [...menu.querySelectorAll('a.cm-item')];
  if (!items.length) return;
  const i = items.indexOf(document.activeElement);
  const n = ev.key === 'Home' ? 0 : ev.key === 'End' ? items.length - 1
    : ev.key === 'ArrowDown' ? (i + 1) % items.length : (i - 1 + items.length) % items.length;
  items[n].focus();
}, true);
// A click anywhere closes the menu; one on a level follows its link first.
document.addEventListener('mousedown', (ev) => { if (!ev.target.closest('.chip-menu')) closeChipMenu(); }, true);
document.addEventListener('click', (ev) => { if (ev.target.closest('.chip-menu a')) setTimeout(() => closeChipMenu(), 0); });
// Only the page or the map moving closes it: a terminal in the dock scrolling with output does not.
addEventListener('scroll', (ev) => { if (ev.target === document || ev.target.classList?.contains('map-wrap')) closeChipMenu(); }, true);
addEventListener('resize', () => closeChipMenu());
addEventListener('blur', () => closeChipMenu());
addEventListener('hashchange', () => closeChipMenu());

// ---------------------------------------------------------------- skill page

function pageSkill (v) {
  const s = S.idx.skills[S.route.skill];
  if (!s) return '<div class="card">That skill is not in the content packs.</div>';
  const states = v.skills[s.id] || {};
  let level = S.route.level;
  if (!s.levels[level]) level = LEVELS.find((l) => s.levels[l] && !['mastered', 'fluent'].includes(states[l]?.status)) || LEVELS.find((l) => s.levels[l]);
  const L = s.levels[level];
  const st = states[level] || { status: 'locked' };
  const mod = S.idx.modules[s.module] || {};
  const open = !['locked', 'needs', 'none'].includes(st.status);
  const mastered = ['mastered', 'fluent'].includes(st.status);
  // Opening a level that can be started puts it in progress (and makes it current).
  if (open && !st.stage && !mastered && S.openedFor !== s.id + level) { S.openedFor = s.id + level; act({ do: 'open', skill: s.id, level }); }
  let stage = S.route.stage || (mastered ? 'done' : st.stage || 'learn');
  if (v.memo && v.memo.done && v.memo.skill === s.id && v.memo.level === level && !S.route.stage && !mastered) stage = 'memorize';
  if (v.gate && v.gate.skill === s.id && v.gate.level === level && !S.route.stage) stage = 'gate';
  if (v.lab && v.lab.skill === s.id && v.lab.level === level && !S.route.stage) stage = v.lab.kind === 'gate' ? 'gate' : v.lab.kind === 'review' ? 'done' : 'guided';

  let html = `<div class="crumbs"><a href="#/map">Skill map</a> › ${h(mod.code || '')} ${h(mod.title || '')}</div>`;
  html += `<div class="row spread"><h1>${h(s.title)}</h1><span class="status-tag ${st.status}">${STATUS_NAME[st.status] || st.status}</span></div>`;
  html += `<div class="tabs" role="group" aria-label="Level">${LEVELS.filter((l) => s.levels[l]).map((l) => `<button aria-pressed="${l === level}" data-href="${skillURL(s.id, l)}">${LEVEL_NAME[l]} · ${STATUS_NAME[states[l]?.status] || ''}</button>`).join('')}</div>`;
  if (!open) {
    const why = st.status === 'needs' ? `This skill needs ${h(st.needs)}, which the linked stack does not have.` : st.status === 'none' ? 'This level has no content yet.' : 'Locked: master what this module requires first. You can read ahead; it counts once the gate is passed.';
    html += `<div class="warnbox small" style="margin-bottom:14px">${why}</div>`;
    return html + learnView(s, level, L, false);
  }
  // Stepper.
  const reached = mastered ? 4 : ({ learn: 0, memorize: 1, guided: 2, gate: 3 }[st.stage] ?? 0);
  html += `<div class="stepper" role="group" aria-label="Stage">${STAGES.map(([k, name], i) => {
    if (k === 'guided' && !L.labs?.guided) return '';
    if (k === 'memorize' && !(L.knowByHeart || []).length) return '';
    const cls = i < reached ? 'done' : i === reached ? 'cur' : '';
    return `<button class="${cls}" aria-pressed="${stage === k}" data-href="${skillURL(s.id, level, k)}" ${i > reached ? 'disabled' : ''}>${i < reached ? '✓ ' : ''}${name}</button>`;
  }).join('')}${mastered ? `<button class="done" aria-pressed="${stage === 'done'}" data-href="${skillURL(s.id, level, 'done')}">★ Mastered</button>` : ''}</div>`;
  if (st.lastFail && stage === st.stage && stage !== 'gate') html += `<div class="warnbox small" style="margin-bottom:14px">The last gate attempt failed at <strong>${h(st.lastFail.failed)}</strong>. ${{ learn: 'Read the card again', memorize: 'Type the cards right twice in a row again', guided: 'Do the guided lab once more' }[stage] || 'Finish this stage'}, and the gate opens again.</div>`;
  switch (stage) {
    case 'memorize': html += memorizeView(v, s, level, L, st); break;
    case 'guided': html += guidedView(v, s, level, L, st); break;
    case 'gate': html += mastered && !(v.gate && v.gate.skill === s.id && v.gate.level === level) ? doneView(v, s, level, L, st) : gateView(v, s, level, L, st); break;
    case 'done': html += doneView(v, s, level, L, st); break;
    default: html += learnView(s, level, L, true, st);
  }
  return html;
}

function learnView (s, level, L, open, st) {
  if ((L.lesson || []).length) return lessonView(s, level, L, open, st);
  let html = '<div class="grid g2"><div>';
  if (L.story) html += `<div class="card ticket"><div class="who">Ticket</div>${md(L.story)}</div>`;
  html += `<div class="card"><h2>${h(L.title)}</h2>${(L.card || []).map((b, i) => block(s.id + ':' + level + ':' + i, b)).join('')}</div>`;
  if ((L.imperative || []).length || L.yaml) {
    html += `<div class="card"><h2>Imperative and YAML</h2><div class="panes" style="margin-top:10px">
      <div class="pane"><h3>Imperative</h3>${cmds(L.imperative) || '<pre><code>YAML only</code></pre>'}</div>
      <div class="pane"><h3>Generated YAML</h3><pre><code>${h(L.yaml || '')}</code></pre></div></div>
      ${L.handEdits ? `<p class="small" style="margin-bottom:0"><strong>Hand edits:</strong> ${md(L.handEdits)}</p>` : ''}</div>`;
  }
  html += '</div><div>';
  // The answers are covered: recalling them before looking is what makes them stick.
  if ((L.knowByHeart || []).length) html += kbhCard(L, s.id + level);
  if ((L.lookItUp || []).length) html += `<div class="card"><h3>Know where to look</h3><ul class="small" style="padding-left:18px;margin-bottom:0">${L.lookItUp.map((x) => `<li>${md(x)}</li>`).join('')}</ul></div>`;
  if (L.hook) html += `<div class="card"><h3>Memory hook</h3><p class="small" style="margin-bottom:0">${md(L.hook)}</p></div>`;
  const gi = LEVELS.indexOf(level);
  const gotchas = (s.gotchas || []).filter((g) => LEVELS.indexOf(g.level) <= gi);
  if (gotchas.length) html += `<div class="card"><h3>Gotchas</h3>${gotchas.map((g) => `<p class="small">${md(g.text)}${src(g.source)}</p>`).join('')}</div>`;
  if ((L.readMore || []).length) html += `<div class="card"><h3>Read more</h3><ul class="small" style="padding-left:18px;margin-bottom:0">${L.readMore.map((d) => `<li>${ext(d.url, d.title)}</li>`).join('')}</ul></div>`;
  if (open && st && st.stage === 'learn') html += `<div class="card"><p class="small muted">${st.lastFail ? 'Read the card again, then go on.' : 'Read the card and play the animation. Next you type the know-by-heart items from memory.'}</p><div class="row"><button class="primary" data-act="learn-done" data-skill="${h(s.id)}" data-level="${level}">I have it: next</button>${level === 'basic' && !st.lastFail ? `<button data-act="test-out" data-skill="${h(s.id)}" data-level="${level}" title="Take the gate now: recall, questions and a timed lab">Already know it? Test out</button>` : ''}</div></div>`;
  html += `<div class="card small"><button class="ghost" data-report="${h(s.id)}" data-level="${level}">Report a mismatch with the docs</button></div>`;
  return html + '</div></div>';
}

function block (key, b) {
  switch (b.kind) {
    case 'text': return `<div class="block"><p class="one-liner" style="margin:0">${md(b.text)}</p>${src(b.source)}</div>`;
    case 'picture': return `<div class="block figure">${b.svg || ''}${b.caption ? `<div class="caption">${md(b.caption)}</div>` : ''}${src(b.source)}</div>`;
    case 'try_it': return `<div class="block"><div class="tiny muted">Try it in the terminal</div><pre><code>${h(b.text)}</code></pre>${b.caption ? `<div class="small muted">${md(b.caption)}</div>` : ''}${src(b.source)}</div>`;
    case 'yaml': return `<div class="block"><pre><code>${h(b.text)}</code></pre>${b.caption ? `<div class="caption">${md(b.caption)}</div>` : ''}${src(b.source)}</div>`;
    case 'before_after': return `<div class="block panes"><div class="pane"><h3>Before</h3><pre><code>${h(b.before)}</code></pre></div><div class="pane"><h3>After</h3><pre><code>${h(b.after)}</code></pre></div>${b.caption ? `<div class="small muted" style="grid-column:1/-1">${md(b.caption)}</div>` : ''}<div style="grid-column:1/-1">${src(b.source)}</div></div>`;
    case 'scene': return `<div class="block">${scene(key, b.scene)}${b.caption ? `<div class="caption">${md(b.caption)}</div>` : ''}${src(b.source)}</div>`;
    case 'sandbox': return `<div class="block">${sandbox(key, b.sandbox)}${b.caption ? `<div class="caption">${md(b.caption)}</div>` : ''}${src(b.source)}</div>`;
  }
  return '';
}

// ---------------------------------------------------------------- scenes

// sceneState replays steps 0..i: what is shown, hidden and highlighted at step i.
function sceneState (sc, i) {
  const hidden = new Set([...sc.boxes.filter((b) => b.hidden).map((b) => b.id), ...(sc.arrows || []).filter((a) => a.hidden).map((a) => a.id)]);
  let hl = [];
  for (let k = 0; k <= i && k < sc.steps.length; k++) {
    const st = sc.steps[k];
    for (const id of st.show || []) hidden.delete(id);
    for (const id of st.hide || []) hidden.add(id);
    hl = st.highlight || [];
  }
  return { hidden, hl: new Set(hl) };
}

function scene (key, sc) {
  if (!sc) return '';
  const i = S.scenes[key] ?? -1;
  const { hidden, hl } = sceneState(sc, i);
  const box = (id) => sc.boxes.find((b) => b.id === id);
  const W = sc.width || 640; const H = sc.height || 300;
  let svg = `<svg viewBox="0 0 ${W} ${H}" role="img" aria-label="Animated diagram"><defs><marker id="ah" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0,0 L10,5 L0,10 z" fill="#5d5a72"/></marker></defs>`;
  for (const a of sc.arrows || []) {
    const f = box(a.from); const t = box(a.to);
    if (!f || !t) continue;
    const [x1, y1, x2, y2] = edge(f, t);
    svg += `<g class="${hidden.has(a.id) ? 'gone' : ''}" data-arrow="${h(a.id)}"><line x1="${x1}" y1="${y1}" x2="${x2}" y2="${y2}" marker-end="url(#ah)"/>${a.label ? `<text class="arrow-label" x="${(x1 + x2) / 2 + 4}" y="${(y1 + y2) / 2 - 4}">${h(a.label)}</text>` : ''}</g>`;
  }
  for (const b of sc.boxes) {
    svg += `<g class="box ${h(b.tone || 'plain')} ${hidden.has(b.id) ? 'gone' : ''} ${hl.has(b.id) ? 'hl' : ''}"><rect x="${b.x}" y="${b.y}" width="${b.w}" height="${b.h}" rx="9"/>
      <text x="${b.x + b.w / 2}" y="${b.y + (b.sub ? b.h / 2 - 2 : b.h / 2 + 5)}" text-anchor="middle">${h(b.label)}</text>${b.sub ? `<text class="sub" x="${b.x + b.w / 2}" y="${b.y + b.h / 2 + 14}" text-anchor="middle">${h(b.sub)}</text>` : ''}</g>`;
  }
  svg += '<circle class="token" r="6" cx="-20" cy="-20" data-token/></svg>';
  const step = sc.steps[i];
  const next = sc.steps[i + 1];
  const pk = key + '#' + (i + 1);
  let predict = '';
  if (next?.predict && S.predicted[pk] === undefined) {
    predict = `<div class="predict"><strong>Predict first:</strong> ${md(next.predict.q)}<div class="opts">${next.predict.options.map((o, n) => `<button data-predict="${h(key)}" data-opt="${n}">${md(o)}</button>`).join('')}</div></div>`;
  } else if (step?.predict && S.predicted[key + '#' + i] !== undefined) {
    const right = S.predicted[key + '#' + i] === step.predict.answer;
    predict = `<div class="predict"><span class="${right ? 'ok-text' : 'bad-text'}">${right ? 'Right.' : 'Not quite: the answer is “' + h(step.predict.options[step.predict.answer]) + '”. The guess is what makes it stick.'}</span></div>`;
  }
  const cap = i < 0 ? 'Press Play to watch it step by step.' : md(step.caption);
  return `<div class="scene" data-scene="${h(key)}">${svg}<div class="scene-bar">
    <button data-scene-prev="${h(key)}" ${i < 0 ? 'disabled' : ''} aria-label="Previous step">◀</button>
    <button class="primary" data-scene-next="${h(key)}" ${!next || predict.includes('data-predict') ? 'disabled' : ''}>${i < 0 ? '▶ Play' : 'Next ▶'}</button>
    <span class="tiny muted">${Math.max(0, i + 1)}/${sc.steps.length}</span>
    <span class="scene-cap" aria-live="polite">${cap}</span></div>${predict}</div>`;
}

// diagram draws boxes and arrows with some hidden and some highlighted (no steps).
function diagram (sc, hidden, hl) {
  const box = (id) => sc.boxes.find((b) => b.id === id);
  let svg = `<svg viewBox="0 0 ${sc.width || 640} ${sc.height || 300}" role="img" aria-label="Diagram"><defs><marker id="ah" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0,0 L10,5 L0,10 z" fill="#5d5a72"/></marker></defs>`;
  for (const a of sc.arrows || []) {
    const f = box(a.from); const t = box(a.to);
    if (!f || !t) continue;
    const [x1, y1, x2, y2] = edge(f, t);
    svg += `<g class="${hidden.has(a.id) ? 'gone' : ''}"><line x1="${x1}" y1="${y1}" x2="${x2}" y2="${y2}" marker-end="url(#ah)"/>${a.label ? `<text class="arrow-label" x="${(x1 + x2) / 2 + 4}" y="${(y1 + y2) / 2 - 4}">${h(a.label)}</text>` : ''}</g>`;
  }
  for (const b of sc.boxes) {
    svg += `<g class="box ${h(b.tone || 'plain')} ${hidden.has(b.id) ? 'gone' : ''} ${hl.has(b.id) ? 'hl' : ''}"><rect x="${b.x}" y="${b.y}" width="${b.w}" height="${b.h}" rx="9"/>
      <text x="${b.x + b.w / 2}" y="${b.y + (b.sub ? b.h / 2 - 2 : b.h / 2 + 5)}" text-anchor="middle">${h(b.label)}</text>${b.sub ? `<text class="sub" x="${b.x + b.w / 2}" y="${b.y + b.h / 2 + 14}" text-anchor="middle">${h(b.sub)}</text>` : ''}</g>`;
  }
  return svg + '</svg>';
}

// sandbox: switches the learner flips; the first outcome that matches redraws the diagram.
function sandbox (key, sb) {
  if (!sb) return '';
  S.sandboxes = S.sandboxes || {};
  const on = S.sandboxes[key] = S.sandboxes[key] || Object.fromEntries(sb.switches.map((s) => [s.id, !!s.on]));
  const o = sb.outcomes.find((x) => Object.entries(x.when || {}).every(([k, v]) => !!on[k] === v)) || { text: '' };
  const hidden = new Set([...sb.boxes.filter((b) => b.hidden).map((b) => b.id), ...(sb.arrows || []).filter((a) => a.hidden).map((a) => a.id)]);
  for (const id of o.show || []) hidden.delete(id);
  for (const id of o.hide || []) hidden.add(id);
  const sw = sb.switches.map((s) => `<button class="${on[s.id] ? 'primary' : ''}" aria-pressed="${!!on[s.id]}" data-sandbox="${h(key)}" data-switch="${h(s.id)}">${on[s.id] ? '● ' : '○ '}${md(s.label)}</button>`).join('');
  return `<div class="scene"><div class="tiny muted" style="margin-bottom:6px">Sandbox: flip the switches</div><div class="row">${sw}</div>${diagram(sb, hidden, new Set(o.highlight || []))}<div class="scene-cap" aria-live="polite" style="margin-top:6px">${md(o.text)}</div></div>`;
}

function edge (f, t) {
  const cx = (b) => b.x + b.w / 2; const cy = (b) => b.y + b.h / 2;
  const dx = cx(t) - cx(f); const dy = cy(t) - cy(f);
  const cut = (b, sx, sy) => {
    const kx = sx ? (b.w / 2) / Math.abs(sx) : Infinity; const ky = sy ? (b.h / 2) / Math.abs(sy) : Infinity;
    const k = Math.min(kx, ky);
    return [sx * k, sy * k];
  };
  const [ax, ay] = cut(f, dx, dy); const [bx, by] = cut(t, -dx, -dy);
  return [cx(f) + ax, cy(f) + ay, cx(t) + bx, cy(t) + by];
}

function travel (key, arrowID) {
  const root = document.querySelector(`[data-scene="${CSS.escape(key)}"]`);
  const g = root?.querySelector(`[data-arrow="${CSS.escape(arrowID)}"] line`);
  const tok = root?.querySelector('[data-token]');
  const motion = S.view?.settings?.motion || 'normal';
  if (!g || !tok || motion === 'off' || matchMedia('(prefers-reduced-motion: reduce)').matches) return;
  const x1 = +g.getAttribute('x1'); const y1 = +g.getAttribute('y1'); const x2 = +g.getAttribute('x2'); const y2 = +g.getAttribute('y2');
  const t0 = performance.now(); const d = motion === 'slow' ? 2000 : 900;
  const f = (now) => {
    const p = Math.min(1, (now - t0) / d); const e = p < 0.5 ? 2 * p * p : 1 - Math.pow(-2 * p + 2, 2) / 2;
    tok.setAttribute('cx', x1 + (x2 - x1) * e); tok.setAttribute('cy', y1 + (y2 - y1) * e);
    if (p < 1) requestAnimationFrame(f); else setTimeout(() => { tok.setAttribute('cx', -20); tok.setAttribute('cy', -20); }, 400);
  };
  requestAnimationFrame(f);
}

function sceneByKey (key) {
  if (key.startsWith('L|')) {
    const [, sid, lv, si, bi] = key.split('|');
    return S.idx.skills[sid]?.levels[lv]?.lesson?.[+si]?.blocks?.[+bi]?.scene;
  }
  const [sid, level, i] = key.split(':');
  return S.idx.skills[sid]?.levels[level]?.card?.[+i]?.scene;
}

// ---------------------------------------------------------------- memorize

function memorizeView (v, s, level, L, st) {
  const m = v.memo && v.memo.skill === s.id && v.memo.level === level ? v.memo : null;
  const streaks = `<div class="streaks">${(L.knowByHeart || []).map((c) => { const n = st.streak?.[c.id] || 0; return `<span class="s${Math.min(n, 2)}" title="${h(c.prompt)}">${'●'.repeat(Math.min(n, 2))}${'○'.repeat(2 - Math.min(n, 2))}</span>`; }).join('')}</div>`;
  let html = `<div class="grid g2"><div class="card"><div class="row spread"><h2>Memorize</h2>${streaks}</div><p class="small muted">Type each item from memory. Each one needs two right answers in a row. Flags may come in any order.</p>`;
  if (!m) {
    const done = (L.knowByHeart || []).every((c) => (st.streak?.[c.id] || 0) >= 2) || st.stage !== 'memorize';
    html += done ? `<div class="okbox">Every card is memorized. <a href="${skillURL(s.id, level, st.stage)}">${stageGo(st.stage)}</a>.</div><p><button data-act="memo-start" data-skill="${h(s.id)}" data-level="${level}">Practise them again</button></p>` : `<button class="primary" data-act="memo-start" data-skill="${h(s.id)}" data-level="${level}">Start</button>`;
  } else if (m.done) {
    html += `<div class="okbox">${m.practice ? 'Practice done: every card typed right.' : 'Every card typed right twice in a row. They join your review queue.'}</div><p class="row"><a class="btn" href="${skillURL(s.id, level, st.stage)}" data-memo-close>${stageGo(st.stage, true)}</a>${m.practice ? `<button data-act="memo-start" data-skill="${h(s.id)}" data-level="${level}">Practise them again</button>` : ''}</p>`;
  } else {
    html += (m.practice ? '<p class="tiny muted">Practice: nothing here changes your progress.</p>' : '') + cardForm('memo', m, 'memo-answer');
  }
  html += feedback(v, 'memo', s.id, level) + '</div>';
  html += `<div><div class="card"><h3>Why typed?</h3><p class="small muted" style="margin-bottom:0">The terminal grades what you type, not what you recognise. Typing it here is the same recall the lab needs.</p></div>${L.hook ? `<div class="card"><h3>Memory hook</h3><p class="small" style="margin:0">${md(L.hook)}</p></div>` : ''}</div></div>`;
  return html;
}

// stageGo words the way on from a finished stage to the one the level is on.
function stageGo (stage, next) {
  const to = { learn: 'the card', memorize: 'memorizing', guided: 'the guided lab', gate: 'the gate' }[stage] || 'the level';
  return next ? 'Next: ' + to : (stage === 'learn' ? 'Back to ' : 'Go on to ') + to;
}

function cardForm (id, p, move) {
  if (!p || !p.card) return '';
  return `<form data-card-form="${move}"><div class="tiny muted">${h(p.kind || '')} · ${p.left} left</div><div class="prompt">${md(p.prompt)}</div>
    <div class="row" style="flex-wrap:nowrap"><input type="text" id="in-${id}" autocomplete="off" autocapitalize="off" spellcheck="false" aria-label="Your answer" data-autofocus><button class="primary" type="submit">Check</button></div>
    <div class="tiny muted" style="margin-top:6px">Press <span class="kbd">Enter</span> to check.</div></form>`;
}

// feedback shows the answer to the last card typed, on the page that asked it only.
function feedback (v, mode, skill, level) {
  const f = v.feedback;
  if (!f || (f.mode || mode) !== mode) return '';
  if (skill && f.skill && (f.skill !== skill || f.level !== level)) return '';
  return `<div class="fb ${f.ok ? 'okbox' : 'badbox'} small">${f.ok ? '✓ Right' : '✗ Not quite'}: <code>${h(f.answer)}</code>${f.ok ? '' : ` (you typed <code>${h(f.typed)}</code>)`} ${ext(f.source, 'verify')}${f.message ? '<br>' + h(f.message) : ''}</div>`;
}

// ---------------------------------------------------------------- labs

function guidedView (v, s, level, L, st) {
  const mine = v.lab && v.lab.skill === s.id && v.lab.level === level;
  let html = '<div class="card">';
  if (mine) html += labPanel(v);
  else if (v.lab && !['passed', 'failed', 'error', 'blocked'].includes(v.lab.state)) html += `<div class="warnbox">Another lab is running: <a href="${skillURL(v.lab.skill, v.lab.level)}">${h(S.idx.skills[v.lab.skill]?.title || v.lab.skill)}</a>.</div>`;
  else {
    const lab = S.idx.labs[L.labs.guided] || {};
    html += `<h2>Guided lab${lab.title ? ': ' + h(lab.title) : ''}</h2><p class="small muted">A real task on ${h(v.stack?.frame || 'the cluster')}. Hints and docs are allowed and never block a pass. ${lab.targetTime ? 'Target time ' + fmtSecs(lab.targetTime) + '.' : ''}</p>
      ${st.guidedPassed ? `<div class="okbox small" style="margin-bottom:10px">Passed already. ${st.stage === 'gate' ? `<a href="${skillURL(s.id, level, 'gate')}">The gate is open</a>` : 'The gate is open'}; another rep never hurts.</div>` : ''}
      <button class="${st.guidedPassed ? '' : 'primary'}" data-act="lab-start" data-skill="${h(s.id)}" data-level="${level}" data-kind="guided">Start the lab</button>`;
  }
  return html + '</div>';
}

// stepSeen says whether Kubernetes States in DBCanvas saw what the step expects. It knows only
// while that page has the cluster open.
function stepSeen (l, st) {
  if (!st.expect) return '';
  const seen = (l.seen || {})[st.expect];
  const text = seen === true ? '✓ Kubernetes States saw it happen' : seen === false ? 'Kubernetes States has not seen it yet' : 'Kubernetes States in DBCanvas shows it as it happens';
  return `<p class="tiny muted">${text}: ${h(st.expect)}</p>`;
}

// labSteps shows a lab's task as its sub-steps, each with the checks that test it and its
// own Check button; checks in no step follow under "Also checked".
function labSteps (l, v2) {
  const checks = l.checks || [];
  const why = (i) => (v2.explains || [])[i];
  const guided = l.kind === 'guided';
  const inStep = new Set();
  let html = '<h3 style="margin-top:14px">Steps</h3><ol class="lsteps">';
  v2.steps.forEach((st, si) => {
    const cs = (st.checks || []).filter((n) => n >= 1 && n <= checks.length);
    cs.forEach((n) => inStep.add(n));
    const done = cs.length && cs.every((n) => checks[n - 1].ok);
    const tried = cs.some((n) => checks[n - 1].detail);
    const asked = l.step === si + 1;
    html += `<li class="lstep ${done ? 'ok' : tried ? 'bad' : ''}"><div class="row spread"><strong>${done ? '✓ ' : ''}${md(st.title)}</strong>
      <button class="tiny ${done ? 'ghost' : ''}" data-act="lab-check" data-step="${si + 1}" ${l.checking ? 'disabled' : ''}>${l.checking && asked ? '<span class="spinner"></span> Checking…' : 'Check this step'}</button></div>
      <ul class="checks">${cs.map((n) => checkStep(checks[n - 1], why(n - 1), guided && !!checks[n - 1].detail)).join('')}</ul>${stepSeen(l, st)}</li>`;
  });
  html += '</ol>';
  const rest = checks.map((c, i) => [c, i]).filter(([, i]) => !inStep.has(i + 1));
  if (rest.length) html += `<h3 style="margin-top:10px">Also checked</h3><ul class="checks">${rest.map(([c, i]) => checkStep(c, why(i), guided && !!c.detail)).join('')}</ul>`;
  return html;
}

function nodeButtons (v) {
  return (v.nodes || []).map((n) => `<button data-term="${h(n.nodeId)}" data-host="${h(n.host)}" title="Open a root terminal on ${h(n.host)}">⌨ ${h(n.host)}${n.role === 'control-plane' ? ' (control plane)' : ''}</button>`).join('');
}

function labPanel (v) {
  const l = v.lab;
  const lab = S.idx.labs[l.lab] || {};
  const s = S.idx.skills[l.skill] || {};
  const kindName = { guided: 'Guided lab', gate: 'Gate lab', review: 'Review lab', drill: 'Drill' }[l.kind];
  let html = `<div class="lab-head"><div><div class="tiny muted">${kindName} · ${h(s.title || '')}${l.level ? ` (${l.level})` : ''}</div><h2>${h(l.view?.title || lab.title || l.lab)}</h2></div>`;
  if (l.state === 'ready') html += `<div style="text-align:right"><div class="timer" id="lab-timer">${fmtSecs((Date.now() - Date.parse(l.started)) / 1000)}</div><div class="tiny muted">target ${fmtSecs(l.view?.targetTime || lab.targetTime)}${l.best ? ' · best ' + fmtSecs(l.best) : ''}</div></div>`;
  html += '</div>';
  switch (l.state) {
    case 'preflight': return html + '<p><span class="spinner"></span> Checking the cluster is healthy before setting up…</p>';
    case 'setup': return html + '<p><span class="spinner"></span> Setting up the lab on the cluster…</p>';
    case 'blocked': return html + blockedView(l);
    case 'error': return html + `<div class="badbox">${h(l.error)}</div><p><button data-act="lab-close">Close</button></p>`;
  }
  const v2 = l.view || {};
  if (l.state === 'ready') {
    html += `<div class="task" style="margin:12px 0">${taskHTML(v2.task)}</div>`;
    html += `<div class="row">${nodeButtons(v)}</div>${window.parent === window ? '<p class="tiny muted">Terminals open when Cluster Cadet is opened from DBCanvas (the node menu, Open).</p>' : ''}`;
    html += (v2.steps || []).length ? labSteps(l, v2) : `<h3 style="margin-top:14px">${l.kind === 'guided' ? 'Steps' : 'Checks'}</h3><ol class="checks steps">${(l.checks || []).map((c, i) => checkStep(c, (v2.explains || [])[i], l.kind === 'guided' && !!c.detail)).join('')}</ol>`;
    const shown = S.hints[l.id] || [];
    html += shown.map((x, i) => `<div class="hint" style="margin-top:8px"><strong>Hint ${i + 1}:</strong> ${md(x)}</div>`).join('');
    html += `<div class="row" style="margin-top:14px"><button class="primary" data-act="lab-check" ${l.checking ? 'disabled' : ''}>${l.checking ? '<span class="spinner"></span> Checking…' : 'Check'}</button>
      ${l.kind === 'guided' && shown.length < (v2.hints || []).length ? `<button data-act="lab-hint">Hint ${shown.length + 1} of ${(v2.hints || []).length}</button>` : ''}
      <button class="danger" data-act="lab-giveup">Give up</button></div>`;
    if (l.error) html += `<div class="warnbox small" style="margin-top:10px">${h(l.error)}</div>`;
    if (l.kind === 'drill') html += '<p class="tiny muted">From memory and against the clock: no hints. It is checked as you work.</p>';
    else if (l.kind !== 'guided') html += '<p class="tiny muted">From memory: no hints. Docs only for the know-where-to-look items.</p>';
    return html;
  }
  // passed or failed: the debrief.
  const passed = l.state === 'passed';
  html += `<div class="verdict ${passed ? 'ok-text' : 'bad-text'}" style="margin-top:8px">${passed ? '✓ ' : ''}${h(l.verdict || (passed ? 'Passed' : 'Given up'))}</div>`;
  if (passed) html += `<p class="small">Time ${fmtSecs(l.secs)}${l.best && l.best !== l.secs ? `, personal best ${fmtSecs(Math.min(l.best, l.secs))}${l.secs < l.best ? ' (new best!)' : ''}` : ''}${l.hints ? `, ${l.hints} hint(s)` : ''}.</p>`;
  html += `<ol class="checks steps">${(l.checks || []).map((c, i) => checkStep(c, (v2.explains || [])[i], true)).join('')}</ol>`;
  const sol = v2.solution || {};
  if ((sol.imperative || []).length || sol.yaml) {
    const w = LESSON.watch[l.id];
    html += `<div class="row spread" style="margin-top:14px"><h3>Reference solution</h3>${(sol.imperative || []).length ? `<button class="ghost tiny" data-watch="${h(l.id)}">${w ? '■ Stop' : '▶ Watch it solved'}</button>` : ''}</div>${w ? `<pre class="watch" id="watch-${h(l.id)}"></pre>` : ''}<div class="panes ${sol.yaml ? '' : 'one'}" style="margin-top:8px"><div class="pane"><h3>Imperative</h3>${cmds(sol.imperative)}</div>${sol.yaml ? `<div class="pane"><h3>YAML</h3><pre><code>${h(sol.yaml)}</code></pre></div>` : ''}</div>`;
  }
  const faster = fasterWay(sol);
  if (faster || sol.tip) html += `<p class="small"><strong>Faster way:</strong> ${md(faster || sol.tip)}</p>`;
  if ((v2.docs || []).length) html += `<p class="small">Docs: ${v2.docs.map((d) => ext(d.url, d.title)).join(' · ')}</p>`;
  html += `<div class="row" style="margin-top:12px"><span class="small muted">This lab was</span>${['too_easy', 'about_right', 'too_hard'].map((r) => `<button class="ghost" data-rate="${r}" data-skill="${h(l.skill)}" data-level="${l.level}">${r.replace('_', ' ')}</button>`).join('')}</div>`;
  // A drill moves on from the drill set's own buttons.
  if (l.kind !== 'drill') html += `<div class="row" style="margin-top:12px"><button class="primary" data-act="lab-close" ${l.resetted ? '' : 'disabled'}>${l.resetted ? 'Continue' : '<span class="spinner"></span> Cleaning up…'}</button></div>`;
  return html;
}

// autoTerminal opens a terminal on the control plane when a lab is ready, and sends the
// commands typed during a lab to the attempts log when it ends.
function autoTerminal (v) {
  const l = v?.lab;
  S.labsSeen = S.labsSeen || {};
  if (!l) return;
  const seen = S.labsSeen[l.id] = S.labsSeen[l.id] || {};
  // A new lab starts with clean terminals. Not when a lab ends: its screen is still there to read.
  // The start is the first sight of the lab while it is being set up, or just after: a quick
  // setup can be over between two looks. A lab found already running (the page was reloaded)
  // keeps its screen.
  const starting = l.state === 'preflight' || l.state === 'setup' || (l.state === 'ready' && Date.now() - Date.parse(l.started) < 8000);
  if (starting && !seen.reset) { seen.reset = true; Term.resetHistory(); Term.fresh(); }
  if (l.state === 'ready' && !seen.opened) {
    seen.opened = true;
    const cp = (v.nodes || []).find((n) => n.role === 'control-plane');
    if (cp && Term.available()) Term.open(v.stack.id, cp.nodeId, cp.host);
  }
  if ((l.state === 'passed' || l.state === 'failed') && !seen.sent) {
    seen.sent = true;
    const lines = Term.history();
    if (lines.length) act({ do: 'history', skill: l.skill, level: l.level, card: l.lab, lines });
  }
}

// fasterWay compares what was typed during the lab with the reference solution.
function fasterWay (sol) {
  const typed = Term.history().map((t) => t.replace(/^k\s/, 'kubectl '));
  const ref = (sol.imperative || []).filter((c) => c.startsWith('kubectl '));
  if (!typed.length || !ref.length) return '';
  const verb = (c) => c.split(/\s+/).slice(0, 3).join(' ');
  const missing = ref.filter((c) => !typed.some((t) => t.startsWith(verb(c))));
  const wroteYAML = typed.some((t) => /^(vi|vim|nano)\b|<<\s*['"]?EOF|^cat\s*>/.test(t));
  if (wroteYAML && missing.length) return `you wrote YAML by hand; \`${verb(missing[0])} …\` does it in one line: \`${missing[0]}\``;
  if (typed.length > ref.length * 3 + 2) return `you typed ${typed.length} commands; the reference solution takes ${ref.length}.`;
  return '';
}

function checkLine (c) {
  const cls = c.ok ? 'ok' : c.detail ? 'bad' : '';
  return `<li class="${cls}"><span class="mark">${c.ok ? '✓' : c.detail ? '✗' : '·'}</span><span>${md(c.name)}${c.detail && !c.ok ? `<span class="detail">${h(c.detail)}</span>` : ''}</span></li>`;
}

function blockedView (l) {
  const v = S.view;
  const probs = (l.health?.problems || []).map((p) => `<li>${h(p)}</li>`).join('');
  return `<div class="badbox"><strong>The cluster is not healthy, so the lab was not set up.</strong><ul class="small">${probs}</ul></div>
    <p class="small">Fix it yourself from a terminal (the problems above say where to look) and check again, or let Cluster Cadet repair it.</p>
    <div class="row"><button class="primary" data-act="health-check">Check again</button><button data-act="lab-close">Close</button></div>
    ${repairPanel(v)}`;
}

// repairPanel offers the two in-place repairs, in order, and the redeploy steps when both fail.
function repairPanel (v) {
  const rp = v.repair;
  if (rp?.running) return `<div class="card" style="margin-top:12px"><span class="spinner"></span> ${rp.kind === 'reinit' ? 'Re-initializing the cluster with kubeadm (a few minutes)…' : 'Resetting the cluster to its baseline (about a minute)…'}</div>`;
  let html = '<div class="card" style="margin-top:12px"><h3>Repair the cluster</h3>';
  if (rp && !rp.ok) html += `<div class="badbox small" style="margin:8px 0">${rp.kind === 'reinit' ? 'Re-initializing' : 'Resetting to base'} did not bring the cluster back: ${h((rp.health?.problems || [rp.error]).filter(Boolean).join('; '))}</div>`;
  if (rp && rp.ok) html += `<div class="okbox small" style="margin:8px 0">The cluster is healthy again.</div>`;
  html += `<p class="small"><strong>Reset to base</strong> puts back the static Pod manifests, kubelet config, kubeconfig and node taints Cluster Cadet recorded when it first found the cluster healthy, and removes every lab namespace.</p>
    <button data-repair="base">Reset to base</button>`;
  if (rp && !rp.ok) {
    html += `<p class="small" style="margin-top:12px"><strong>Re-initialize</strong> runs kubeadm reset on every node and builds the cluster again the way DBCanvas deployed it. Everything on the cluster is lost.</p>
      <button class="danger" data-repair="reinit">Re-initialize the cluster</button>`;
  }
  if (rp && !rp.ok && rp.kind === 'reinit') {
    html += `<div class="warnbox small" style="margin-top:12px"><strong>Only a new stack will help now.</strong> In DBCanvas: Stacks › ${h(v.stack?.name || 'this stack')} › Destroy, then deploy <strong>Kubernetes (kubeadm) + Cluster Cadet</strong> again. Your progress is kept in DBCanvas's data folder, and Cluster Cadet picks up where you left off.</div>`;
  }
  return html + '</div>';
}

// ---------------------------------------------------------------- gate

function gateView (v, s, level, L, st) {
  const g = v.gate && v.gate.skill === s.id && v.gate.level === level ? v.gate : null;
  let html = '<div class="grid g2"><div class="card">';
  if (!g) {
    const n = (L.knowByHeart || []).length;
    const recall = Math.round(100 * (s.gate?.recallMin || 0.9));
    html += `<h2>The gate</h2><p class="small">Three parts, in one sitting:</p><ol class="small"><li><strong>Recall:</strong> all ${n} card(s) from memory, at least ${recall}% right first time; misses retyped.</li><li><strong>Understanding:</strong> ${Math.min(2, (L.conceptChecks || []).length)} scenario question(s).</li><li><strong>Lab:</strong> a fresh variant, no hints, within ${s.gate?.labTimeFactor || 2}× the target time.</li></ol>`;
    html += st.gateWait ? `<div class="warnbox small">Do one other thing first, then retry: ${n ? `<a href="${skillURL(s.id, level, 'memorize')}">practise the cards</a>, ` : ''}a review, a lab or another skill.</div>` : `<button class="primary" data-act="gate-start" data-skill="${h(s.id)}" data-level="${level}">Start the gate</button>`;
  } else if (g.phase === 'recall' || g.phase === 'fix') {
    html += `<h2>Gate · ${g.phase === 'recall' ? 'Recall' : 'Fix the misses'}</h2>${g.phase === 'fix' ? '<p class="small muted">Recall passed. Type the ones you missed correctly once.</p>' : ''}${cardForm('gate', g.prompt, 'gate-answer')}${feedback(v, 'gate', s.id, level)}`;
  } else if (g.phase === 'concepts' || (g.phase === 'lab' && S.conceptAnswer && !v.lab)) {
    // The question just answered stays, with why, until Next: the gate has moved on already.
    const a = S.conceptAnswer;
    const q = a ? a.q : g.concept;
    html += `<h2>Gate · Understanding</h2><p class="prompt">${md(q.q)}</p><div class="stack">${q.options.map((o, i) => `<button style="width:100%;justify-content:flex-start" data-concept="${i}" ${a ? 'disabled' : ''}>${a && i === a.picked ? '✓ ' : ''}${md(o)}</button>`).join('')}</div>`;
    if (a) html += `<div class="fb okbox small">✓ Right. ${md(a.why)}</div><p><button class="primary" data-concept-next>${g.phase === 'lab' ? 'Next: the gate lab' : 'Next question'}</button></p>`;
  } else if (g.phase === 'lab') {
    if (v.lab && v.lab.kind === 'gate' && v.lab.skill === s.id) html += labPanel(v);
    else html += `<h2>Gate · Lab</h2><p class="small">Recall and understanding passed. Last part: a fresh lab, no hints, within ${s.gate?.labTimeFactor || 2}× the target time.</p><button class="primary" data-act="lab-start" data-skill="${h(s.id)}" data-level="${level}" data-kind="gate">Start the gate lab</button>`;
  } else if (g.phase === 'passed') {
    if (v.lab && v.lab.kind === 'gate') html += labPanel(v);
    html += `<div class="okbox" style="margin-top:12px"><strong>${LEVEL_NAME[level]} mastered.</strong> What it unlocks is open on the skill map; it comes back as a review lab when it is due.</div><p class="row"><a class="btn" href="#/map" data-gate-close>Skill map</a><a class="btn" href="#/today" data-gate-close>Today</a><button data-act="gate-close">Close the gate</button></p>`;
  } else if (g.phase === 'failed') {
    if (v.lab && v.lab.kind === 'gate' && v.lab.skill === s.id) html += labPanel(v);
    const back = { recall: 'memorize', understanding: 'learn', lab: 'guided' }[g.failed];
    const missed = (g.missed || []).map((id) => (L.knowByHeart || []).find((c) => c.id === id)?.prompt).filter(Boolean);
    const todo = { recall: 'Type the cards you missed right twice in a row again', understanding: 'Read the card again', lab: 'Do the guided lab once more' }[g.failed];
    html += `<div class="badbox" style="margin-top:12px"><strong>Not yet: ${h(g.failed)}.</strong> ${md(g.why || '')}</div>${g.failed === 'recall' ? feedback(v, 'gate', s.id, level) : ''}`;
    if (g.failed === 'recall' && missed.length) html += `<p class="small" style="margin-bottom:4px">Missed:</p><ul class="small" style="padding-left:18px">${missed.map((m) => `<li>${md(m)}</li>`).join('')}</ul>`;
    html += `<p class="small">${todo}, then the gate opens again.</p><p class="row"><a class="btn" href="${skillURL(s.id, level, back)}" data-gate-close>Back to ${{ recall: 'memorizing', understanding: 'the card', lab: 'the guided lab' }[g.failed]}</a></p>`;
  }
  html += '</div><div class="card"><h3>Why a gate?</h3><p class="small muted" style="margin-bottom:0">What comes next builds on this. The gate checks you can do it from memory, understand why, and do it on the cluster in time, before the next skill unlocks.</p></div></div>';
  return html;
}

function doneView (v, s, level, L, st) {
  let html = '<div class="grid g2"><div>';
  if (v.lab && v.lab.skill === s.id && v.lab.level === level && v.lab.kind === 'review') html += `<div class="card">${labPanel(v)}</div>`;
  html += `<div class="card"><h2>${LEVEL_NAME[level]} mastered</h2>`;
  if (st.gate) html += `<p class="small">Gate passed ${h(st.gate.passed_at.slice(0, 10))}: recall ${Math.round(100 * st.gate.recall)}%, lab ${fmtSecs(st.gate.lab_secs)}.</p>`;
  if (st.needsRefresh) html += '<div class="warnbox small">Needs a refresh: the reviews lapsed or the content changed.</div>';
  html += `<p class="small muted">Next review ${h(st.due || 'scheduled')}. Three fast reviews from memory across three weeks make it fluent.</p>`;
  html += `<div class="row"><button class="primary" data-act="lab-start" data-skill="${h(s.id)}" data-level="${level}" data-kind="review">Do a review lab now</button><a class="btn" href="${skillURL(s.id, level, 'learn')}">Read the card again</a></div></div>`;
  html += '</div><div>';
  const next = LEVELS[LEVELS.indexOf(level) + 1];
  if (next && s.levels[next]) html += `<div class="card"><h3>Next level</h3><p class="small">${h(s.levels[next].title)}</p><a class="btn" href="${skillURL(s.id, next)}">Open ${LEVEL_NAME[next]}</a></div>`;
  return html + '</div></div>';
}

// ---------------------------------------------------------------- reviews

// levelNotes lists the notes the learner pinned to a level's lesson sections, shown again
// with that level's review cards.
function levelNotes (v, skill, level) {
  const ls = v.lessons?.[skill + '|' + level];
  const secs = S.idx.skills[skill]?.levels?.[level]?.lesson || [];
  const notes = secs.map((x) => [x, ls?.sections?.[x.id]?.note]).filter(([, n]) => n);
  if (!notes.length) return '';
  return `<div class="rnotes"><div class="tiny muted">Your notes on this level</div>${notes.map(([x, n]) => `<div class="lnote"><strong>${h(x.title)}:</strong> ${h(n)}</div>`).join('')}</div>`;
}

function pageReviews (v) {
  const r = v.review;
  let html = '<div class="grid g2"><div class="card">';
  if (!r) {
    const n = v.today?.dueCards || 0;
    html += `<h2>Reviews</h2><p class="small muted">Cards come back just before you would forget them (90% target retention). Typed answers, graded the way the terminal would.</p>${n ? `<div class="row"><button class="primary" data-act="review-start">Review ${Math.min(n, 20)} of ${n} card(s)</button>${n > 10 ? '<button data-act="review-start" data-kind="ten" title="The ten most overdue and least stable first: a long backlog in small bites">Do 10</button>' : ''}</div>` : '<div class="okbox small">Nothing due. Come back tomorrow, or learn something new.</div>'}`;
  } else if (r.done) {
    html += '<div class="okbox"><strong>Reviews done.</strong> The misses come back sooner.</div><p><button data-act="review-close">Close</button></p>';
  } else {
    const s = S.idx.skills[r.skill];
    html += `<div class="tiny muted">${h(s?.title || '')} (${h(r.level)})</div>${cardForm('review', r, 'review-answer')}${levelNotes(v, r.skill, r.level)}`;
  }
  html += feedback(v, 'review') + '</div>';
  html += `<div class="card"><h3>Labs due</h3>${(v.today?.dueLabs || []).length ? v.today.dueLabs.map((d) => `<div class="skill-row"><span class="small">${h(d.text)}</span><button data-act="lab-start" data-skill="${h(d.skill)}" data-level="${d.level}" data-kind="review">Start</button></div>`).join('') : '<p class="small muted">None today.</p>'}</div></div>`;
  return html;
}

// ---------------------------------------------------------------- events

function afterRender () {
  if (S.route.page === 'map') requestAnimationFrame(drawEdges);
  afterLesson();
}
addEventListener('resize', () => { if (S.route.page === 'map') drawEdges(); });

document.addEventListener('click', async (ev) => {
  const el = ev.target.closest('button, [data-href]');
  if (!el) return;
  const d = el.dataset;
  if (d.href) { location.hash = d.href.slice(1); return; }
  if (d.module) { S.selModule = S.selModule === d.module ? '' : d.module; render(); return; }
  if (d.term) {
    const v = S.view;
    if (window.parent === window) { toast('Open Cluster Cadet from DBCanvas (the node menu, Open) to get terminals.'); return; }
    if (!Term.open(v.stack.id, d.term, d.host)) window.parent.postMessage({ type: 'dbcanvas:open-terminal', stackId: v.stack.id, nodeId: d.term, title: `${d.host} · Cluster Cadet` }, location.origin);
    return;
  }
  if (d.sceneNext || d.scenePrev) {
    const key = d.sceneNext || d.scenePrev;
    const sc = sceneByKey(key);
    const i = (S.scenes[key] ?? -1) + (d.sceneNext ? 1 : -1);
    S.scenes[key] = Math.max(-1, Math.min(sc.steps.length - 1, i));
    render();
    const st = sc.steps[S.scenes[key]];
    if (d.sceneNext && st?.travel) travel(key, st.travel);
    return;
  }
  if (d.repair) {
    const msg = d.repair === 'reinit'
      ? 'Re-initialize the cluster? kubeadm reset runs on every node; everything you created on the cluster is lost (your progress is not).'
      : 'Reset the cluster to its baseline? Lab namespaces are deleted, and static Pod manifests, kubelet config and taints go back to how they were.';
    if (await ask({ title: d.repair === 'reinit' ? 'Re-initialize the cluster?' : 'Reset the cluster to its baseline?', body: msg, ok: d.repair === 'reinit' ? 'Re-initialize' : 'Reset', danger: true })) await act({ do: 'repair', kind: d.repair });
    return;
  }
  if (d.sandbox) {
    const st = S.sandboxes[d.sandbox];
    st[d.switch] = !st[d.switch];
    render();
    return;
  }
  if (d.predict) {
    const key = d.predict; const sc = sceneByKey(key);
    const i = (S.scenes[key] ?? -1) + 1;
    S.predicted[key + '#' + i] = +d.opt;
    S.scenes[key] = i;
    render();
    if (sc.steps[i]?.travel) travel(key, sc.steps[i].travel);
    return;
  }
  if (d.concept !== undefined) {
    const q = S.view?.gate?.concept;
    const r = await act({ do: 'gate-concept', option: +d.concept });
    // A wrong answer ends the gate, and its page says why.
    S.conceptAnswer = r && r.ok && q ? { ...r, q, picked: +d.concept } : null;
    render();
    return;
  }
  if (el.hasAttribute('data-concept-next')) { S.conceptAnswer = null; render(); return; }
  if (d.rate) { await act({ do: 'feedback', skill: d.skill, level: d.level, rating: d.rate }); toast('Thanks: it tunes what comes next.'); return; }
  if (d.report) {
    const note = await ask({ title: 'Report a mismatch with the docs', body: 'What does not match the Kubernetes documentation: the card, a command, or a link?', ok: 'Send', input: { placeholder: 'For example: the drain command needs --ignore-daemonsets' } });
    if (note) { await act({ do: 'report', skill: d.report, level: d.level, note }); toast('Recorded for the authors.'); }
    return;
  }
  if (d.act) {
    if (d.act === 'lab-giveup') {
      // The words fit what is being left: a course lab, a story site or the story's last night.
      const kind = S.view?.lab?.kind;
      const q = kind === 'site' ? { title: 'Leave the site?', body: 'Nothing you found is lost. The site is put back as you found it, and you can go back in at any time.', ok: 'Leave', cancel: 'Stay' }
        : kind === 'finale' ? { title: 'Stop the night?', body: 'The night ends here, as lost. Day 30 can be played again.', ok: 'Stop the night', cancel: 'Keep going' }
          : { title: 'Give up this lab?', body: kind === 'gate' ? 'The solution is shown, the gate counts as not passed, and one more guided lab opens it again.' : kind === 'review' ? 'The solution is shown, and the review counts as not passed: it comes back sooner.' : 'The solution is shown. You can start the lab again at any time.', ok: 'Give up', cancel: 'Keep working' };
      if (!await ask({ ...q, danger: true })) return;
    }
    if (d.act === 'exam-start') {
      const r = S.view?.track?.rush;
      const full = d.kind === 'full' ? (r ? `${r.ticketsMin === r.ticketsMax ? r.ticketsMin : r.ticketsMin + ' to ' + r.ticketsMax} tickets, ${r.minutes} minutes` : '15 tickets, 1½ to 2 hours') : '6 tickets, 30 to 50 minutes';
      if (!await ask({ title: d.kind === 'full' ? `Start full rush${d.id && d.id !== 'random' ? ' ' + d.id : ', random'}?` : 'Start a short Friday rush?', body: full + ', one after the other on your cluster. Each ticket is checked when you submit it; the results come in the debrief at the end.', ok: 'Start the rush' })) return;
    }
    if (d.act === 'exam-end' && !await ask({ title: 'End the rush now?', body: 'The current ticket is checked as it stands, and the tickets after it count as missed.', ok: 'End the rush', cancel: 'Keep going', danger: true })) return;
    if (d.act === 'exam-submit' && !await ask(d.kind === 'skip'
      ? { title: 'Skip this ticket?', body: 'It counts as missed, and you cannot come back to it.', ok: 'Skip it', cancel: 'Keep working' }
      : { title: 'Submit this ticket?', body: 'Your work on the cluster is checked now, as it stands, and you cannot come back to it. The result shows in the debrief at the end of the rush.', ok: 'Submit and check', cancel: 'Keep working' })) return;
    if (d.act === 'gate-start' || d.act === 'test-out') S.conceptAnswer = null;
    const lab = S.view?.lab;
    const r = await act({ do: d.act, skill: d.skill, level: d.level, kind: d.kind, step: +d.step || 0, ...(d.id ? { id: d.id } : {}) });
    // A passed guided lab opens the gate: the page follows the level there, off a pinned stage.
    if (d.act === 'lab-close' && r && lab && lab.kind === 'guided' && lab.state === 'passed' && S.route.page === 'skill' && S.route.stage === 'guided') location.hash = skillURL(lab.skill, lab.level).slice(1);
    if (d.act === 'ex-hint' && r?.hint) {
      const x = S.view.ex;
      (LESSON.exHints[x.id] = LESSON.exHints[x.id] || []).push(r.hint);
      render();
    }
    if (d.act === 'lab-hint' && r?.hint) {
      const l = S.view.lab;
      (S.hints[l.id] = S.hints[l.id] || []).push(r.hint);
      render();
    }
    if (d.act === 'lab-start' && r && d.skill && S.route.page !== 'skill' && d.kind === 'review') location.hash = skillURL(d.skill, d.level, 'done').slice(1);
    // The level moves on from the card, so the page follows it rather than staying on a pinned stage.
    if (d.act === 'learn-done' && r && S.route.stage) location.hash = skillURL(d.skill, d.level).slice(1);
    if (d.act === 'test-out' && r) location.hash = skillURL(d.skill, d.level, 'gate').slice(1);
    if (d.act === 'exam-start' && r) location.hash = '/rush';
  }
});

document.addEventListener('click', (ev) => {
  if (ev.target.closest('[data-gate-close]')) act({ do: 'gate-close' });
  if (ev.target.closest('[data-memo-close]')) act({ do: 'memo-close' });
}, true);

document.addEventListener('change', (ev) => {
  if (ev.target.id === 'track-select') { S.selModule = ''; act({ do: 'track', track: ev.target.value }); }
  if (ev.target.id === 'goal-select') act({ do: 'settings', goal: +ev.target.value });
  if (ev.target.id === 'motion-select') act({ do: 'settings', motion: ev.target.value });
});

document.addEventListener('submit', async (ev) => {
  const f = ev.target.closest('[data-card-form]');
  if (!f) return;
  ev.preventDefault();
  const input = f.querySelector('input');
  const answer = input.value;
  if (!answer.trim()) return;
  input.value = '';
  await act({ do: f.dataset.cardForm, answer });
});

poll(true);

// ---------------------------------------------------------------- Friday rush (a timed run of tickets)

// examLeft is the task time left: the clock runs only while a task is ready to work on.
function examLeft (x) {
  if (!x || x.state === 'done') return 0;
  let left = x.limit - x.used;
  const l = S.view?.lab;
  if (x.state === 'running' && l?.kind === 'exam' && l.state === 'ready') left -= (Date.now() + (S.skew || 0) - Date.parse(l.started)) / 1000;
  return Math.max(0, left);
}
function fmtLeft (s) {
  s = Math.ceil(s);
  const hh = Math.floor(s / 3600); const mm = Math.floor((s % 3600) / 60); const ss = s % 60;
  return hh ? `${hh}:${String(mm).padStart(2, '0')}:${String(ss).padStart(2, '0')}` : `${mm}:${String(ss).padStart(2, '0')}`;
}
function areaTitle (v, id) { return (v.track?.areas || []).find((a) => a.id === id)?.title || id; }

function pageExam (v) {
  const x = v.exam;
  if (!x) return examIntro(v);
  if (x.state === 'done') return examResults(v, x);
  return examRunning(v, x);
}

function examIntro (v) {
  const busy = v.lab && !['passed', 'failed', 'error', 'blocked'].includes(v.lab.state);
  let html = `<div class="card"><h2>Friday rush: ${h(v.track?.title || '')}</h2>
    <p>The bake sale is on and the tickets pile up. A Friday rush is a timed run of tickets from the whole track, in the proportions of its areas and at any level, including some you have not reached yet:</p>
    <ul class="small">
      <li>One ticket at a time on your cluster, with its own terminals. The clock runs while a ticket is on screen; setting up and checking do not count.</li>
      <li>No hints and no checks while you work. When you submit a ticket it is checked as it stands, and you move on; there is no going back. Every result is in the debrief.</li>
      <li>The kubernetes.io docs are allowed. Each ticket is worth points in proportion to its size; ${v.track?.passMark || 66}% of the points means the rush was handled.</li>
      <li>Your levels and reviews do not change; the debrief shows what to practise.</li>
    </ul>
    ${busy ? `<div class="warnbox small">A lab is running. Finish it or give up first.</div>` : ''}
    ${rushButtons(v, busy)}</div>`;
  const past = (v.exams || []).slice().reverse();
  if (past.length) {
    html += `<div class="card"><h3>Your last rushes</h3><table class="exam-table"><thead><tr><th>When</th><th>Track</th><th>Size</th><th>Points</th><th>Time</th></tr></thead><tbody>${past.map((r) =>
      `<tr><td>${h(r.at.slice(0, 16).replace('T', ' '))}</td><td>${h((v.track?.tracks || []).find((t) => t.url === r.track)?.title || r.track)}</td><td>${h(r.size)}</td><td class="${r.passed ? 'ok-text' : 'bad-text'}">${r.score}% ${r.passed ? 'handled' : 'not yet'}</td><td>${fmtLeft(r.secs)}</td></tr>`).join('')}</tbody></table></div>`;
  }
  return html;
}

// rushButtons are the rush sizes: a short one, and the full one as the track shapes it (fixed
// variants to retake, and a random one), or the default full one.
function rushButtons (v, busy) {
  const r = v.track?.rush;
  const dis = busy ? 'disabled' : '';
  let html = `<div class="row" style="margin-top:12px"><button data-act="exam-start" data-kind="short" ${dis}>Short rush: 6 tickets</button>`;
  if (!r) {
    return html + `<button class="primary" data-act="exam-start" data-kind="full" ${dis}>Full rush: 15 tickets</button></div>
      <p class="tiny muted">The clock allows one and a half times the tickets' target times: usually 30 to 50 minutes for a short rush, and 1½ to 2 hours for a full one.</p>`;
  }
  const n = r.ticketsMin === r.ticketsMax ? `${r.ticketsMin}` : `${r.ticketsMin} to ${r.ticketsMax}`;
  for (let i = 0; i < (r.fixedVariants || 0); i++) {
    const id = String.fromCharCode(65 + i);
    html += `<button class="${i === 0 ? 'primary' : ''}" data-act="exam-start" data-kind="full" data-id="${id}" ${dis}>Full rush ${id}</button>`;
  }
  html += `<button data-act="exam-start" data-kind="full" data-id="random" ${dis}>Full rush, random</button></div>
    <p class="tiny muted">A full rush is ${n} tickets on a ${r.minutes}-minute clock${(r.contexts || []).length ? `, spread over ${r.contexts.length} "clusters": each ticket names the kubeconfig context to switch to first` : ''}${r.minNodeTickets ? `, with at least ${r.minNodeTickets} tickets on a node` : ''}. ${r.fixedVariants ? `Rushes ${Array.from({ length: r.fixedVariants }, (_, i) => String.fromCharCode(65 + i)).join(' and ')} are the same tickets every time, to measure progress; the random one draws afresh.` : ''} The short rush's clock allows one and a half times its tickets' target times.</p>`;
  return html;
}

function examDots (x) {
  return `<div class="exam-dots" aria-label="Tickets">${x.tasks.map((t, i) => `<span class="dot-task ${i === x.idx && x.state !== 'done' ? 'cur' : t.state === 'pending' ? '' : 'done'}" title="Ticket ${i + 1}${i === x.idx && x.state !== 'done' ? ': now' : t.state === 'pending' ? '' : ': submitted and checked'}">${i + 1}</span>`).join('')}</div>`;
}

function examRunning (v, x) {
  const t = x.tasks[x.idx];
  const l = v.lab && v.lab.kind === 'exam' ? v.lab : null;
  const total = x.tasks.reduce((n, k) => n + k.weight, 0);
  let html = `<div class="card"><div class="lab-head"><div><div class="tiny muted">Friday rush · ${h(v.track?.title || '')} · ${h(areaTitle(v, t.area))}</div>
    <h2>Ticket ${x.idx + 1} of ${x.tasks.length}${l?.view?.title ? ': ' + h(l.view.title) : ''}</h2>
    <div class="tiny muted">Worth ${t.weight} of ${total} points (${Math.round(100 * t.weight / total)}%)</div></div>
    <div style="text-align:right"><div class="timer" data-exam-left>${fmtLeft(examLeft(x))}</div><div class="tiny muted">left</div></div></div>${examDots(x)}`;
  if (x.state === 'grading' || !l) {
    html += `<p><span class="spinner"></span> ${x.timeUp ? 'Time is up. ' : ''}Checking your work on ticket ${x.idx + 1} and cleaning up the cluster for the next one…</p></div>`;
    return html;
  }
  const skip = '<button data-act="exam-submit" data-kind="skip">Skip this ticket</button>';
  switch (l.state) {
    case 'preflight': return html + '<p><span class="spinner"></span> Checking the cluster is healthy…</p></div>';
    case 'setup': return html + '<p><span class="spinner"></span> Setting up the ticket on the cluster…</p></div>';
    case 'blocked': return html + blockedView(l).replace('<button data-act="lab-close">Close</button>', skip) + '</div>';
    case 'error': return html + `<div class="badbox">This ticket could not be set up: ${h(l.error)}</div><p class="row">${skip}</p></div>`;
  }
  if (t.context) html += `<div class="ctxline"><span class="tiny muted">This ticket is on cluster <strong>${h(t.context)}</strong>. First:</span><pre class="cmd">kubectl config use-context ${h(t.context)}</pre></div>`;
  html += `<div class="task" style="margin:12px 0">${t.node ? '<span class="badge">Node ticket</span> ' : ''}${md(plainTicket(l.view?.task))}</div>`;
  html += `<div class="row">${nodeButtons(v)}</div>${window.parent === window ? '<p class="tiny muted">Terminals open when Cluster Cadet is opened from DBCanvas (the node menu, Open).</p>' : ''}`;
  html += `<div class="row" style="margin-top:14px"><button class="primary" data-act="exam-submit">${x.idx + 1 < x.tasks.length ? `Submit ticket ${x.idx + 1} and take the next` : 'Submit the last ticket'}</button>
    <button data-act="exam-submit" data-kind="skip">Skip</button>
    <button class="danger" data-act="exam-end">End the rush</button></div>
    <p class="tiny muted">When you are done, submit: your work on the cluster is checked at that moment, and the next ticket is set up. As in a real rush there are no hints and no pass or fail along the way; every result is in the debrief. The kubernetes.io docs are allowed.</p></div>`;
  return html;
}

function examResults (v, x) {
  const total = x.tasks.reduce((n, k) => n + k.weight, 0);
  const byArea = {};
  for (const a of v.track?.areas || []) byArea[a.id] = { got: 0, total: 0 };
  for (const t of x.tasks) {
    const a = byArea[t.area] = byArea[t.area] || { got: 0, total: 0 };
    a.total += t.weight;
    if (t.state === 'passed') a.got += t.weight;
  }
  for (const [id, a] of Object.entries(byArea)) if (!a.total) delete byArea[id];
  let html = `<div class="card"><div class="lab-head"><div><div class="tiny muted">Friday rush · ${h(v.track?.title || '')} · ${h(x.size)}${x.variant ? ' · ' + (x.variant === 'random' ? 'random' : 'rush ' + h(x.variant)) : ''}</div>
    <h2 class="${x.passed ? 'ok-text' : 'bad-text'}">${x.score}% of the points: ${x.passed ? 'rush handled' : 'the rush got ahead of you'}</h2>
    <div class="small muted">Handling a rush takes ${x.passMark}%. ${x.timeUp ? 'Time ran out' : `Finished in ${fmtLeft(x.used)}`} of the ${fmtLeft(x.limit)} on the clock.</div></div></div>`;
  html += `<h3 style="margin-top:14px">By area</h3>${Object.entries(byArea).map(([id, a]) => `<div style="margin-top:8px"><div class="row spread small"><span>${h(areaTitle(v, id))}</span><span class="muted">${a.got}/${a.total} points</span></div><div class="bar"><span style="width:${Math.round(100 * a.got / a.total)}%"></span></div></div>`).join('')}`;
  html += `<h3 style="margin-top:16px">Tickets</h3><table class="exam-table"><thead><tr><th>#</th><th>Ticket</th><th>Area</th><th>Points</th><th>Time</th><th>Result</th><th></th></tr></thead><tbody>`;
  x.tasks.forEach((t, i) => {
    const sk = S.idx.skills[t.skill] || {};
    const res = t.state === 'passed' ? '<span class="ok-text">✓ passed</span>' : t.state === 'failed' ? '<span class="bad-text">✗ failed</span>' : '<span class="muted">missed</span>';
    const why = (t.failed || []).length ? `<div class="tiny muted">Not met: ${t.failed.map((f) => md(f)).join('; ')}</div>` : '';
    const docs = (t.docs || []).length ? `<div class="tiny">${t.docs.map((d) => ext(d.url, d.title)).join(' · ')}</div>` : '';
    html += `<tr><td>${i + 1}</td><td><strong>${h(t.title)}</strong><div class="tiny muted">${h(sk.title || t.skill)} · ${LEVEL_NAME[t.level] || t.level}</div>${why}${docs}</td><td class="small">${h(areaTitle(v, t.area))}</td><td>${t.state === 'passed' ? t.weight : 0}/${t.weight}</td><td>${t.secs ? fmtSecs(t.secs) : '–'}</td><td>${res}</td>
      <td>${t.state !== 'passed' ? `<a href="${skillURL(t.skill, t.level)}">Practise</a>` : ''}</td></tr>`;
  });
  html += `</tbody></table><p class="tiny muted" style="margin-top:10px">Points are in proportion to each ticket's size. The solutions are on each level's guided and gate labs; practise a level to see them.</p>
    <div class="row" style="margin-top:12px"><button class="primary" data-act="exam-close">Close</button></div></div>`;
  return html;
}
