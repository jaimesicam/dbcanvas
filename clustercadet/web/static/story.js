'use strict';
// The story shell: the same engine, laid out as a story. Pages: the Log (home), the ship log,
// a site, the evidence board, mail, a storm, the night (the finale), the books. Everything
// it shows comes from GET /api/state (view.story) and the catalog's story; every move goes to
// POST /api/act like the course's.

const Story = (() => {
  const ROUTES = ['log', 'shiplog', 'site', 'evidence', 'mail', 'storm', 'night', 'books', 'recall'];

  function def () {
    const st = S.view?.story?.state;
    return (S.catalog?.stories || []).find((x) => x.id === st?.story) || (S.catalog?.stories || [])[0];
  }
  const q = (d, id) => (d.questions || []).find((x) => x.id === id) || {};
  const site = (d, id) => (d.sites || []).find((x) => x.id === id);
  const book = (d, id) => (d.books || []).find((x) => x.id === id);
  const chapterOf = (d, cid) => { for (const b of d.books || []) for (const c of b.chapters || []) if (c.id === cid) return { book: b, chapter: c }; return {}; };
  const mail = (d, id) => (d.mail || []).find((x) => x.id === id);
  const storm = (d, id) => (d.storms || []).find((x) => x.id === id);
  const findingDef = (d, id) => {
    for (const s of d.sites || []) if (s.finding.id === id) return { ...s.finding, site: s };
    for (const s of d.storms || []) if (s.finding?.id === id) return { ...s.finding, storm: s };
    return { id, text: id };
  };
  const nodeName = (v, host) => v.story?.nodes?.[host] || host;
  const k = (s) => `<span class="k">${h(s)}</span>`;
  const time = (iso) => (iso || '').slice(0, 16).replace('T', ' ');
  // para turns blank-line separated text into paragraphs.
  const para = (s) => String(s || '').split(/\n\s*\n/).filter((x) => x.trim()).map((x) => `<p>${md(x.trim())}</p>`).join('');

  // ------------------------------------------------------------ routing and the frame

  function handles (v) {
    return v?.ready && (!v.mode || v.mode === 'story');
  }

  function route () {
    const p = location.hash.replace(/^#\/?/, '').split('/');
    if (!ROUTES.includes(p[0])) return { page: 'log' };
    return { page: p[0], id: p[1] ? decodeURIComponent(p[1]) : '' };
  }

  function header (v) {
    document.body.classList.toggle('dr', v?.mode === 'story' || (v?.ready && !v.mode));
    const nav = $('.nav');
    if (!nav.dataset.course) nav.dataset.course = nav.innerHTML;
    if (v?.mode !== 'story') {
      if (nav.dataset.mode !== 'course') { nav.innerHTML = nav.dataset.course; nav.dataset.mode = 'course'; nav.dataset.html = ''; $('.brand-name').textContent = 'Cluster Cadet'; }
      return false;
    }
    const sv = v.story || {};
    const r = route();
    const item = (page, label, extra = '') => `<a href="#/${page}" ${r.page === page ? 'aria-current="page"' : ''}>${label}${extra}</a>`;
    const html = item('log', 'log') + item('shiplog', 'ship log') + item('evidence', 'evidence') +
      item('mail', 'mail', sv.unread ? ` <span class="badge">${sv.unread}</span>` : '') + item('books', 'books');
    if (nav.dataset.html !== html) { nav.innerHTML = html; nav.dataset.html = html; nav.dataset.mode = 'story'; }
    const d = def();
    $('.brand-name').textContent = d?.title || 'Cluster Cadet';
    const st = sv.state || {};
    const open = (st.open || []).length;
    const pill = $('#track-pill');
    pill.textContent = '';
    const day = st.day || 0;
    $('#status').innerHTML = `<span class="k">open questions <b>${open}</b></span><span class="k">findings <b>${(st.findings || []).length}</b></span>` +
      `<span class="k day ${day >= 28 ? 'late' : ''}">day ${day > 30 ? 31 : day} / 30</span>` +
      `<button class="ghost tiny" data-s="mode" data-mode="course" title="Switch to the course: the skill map and its levels">course</button>`;
    return true;
  }

  // ------------------------------------------------------------ pages

  function page (v) {
    if (!v.mode) return chooser(v);
    const d = def();
    if (!d) return '<div class="card">No story is in the content packs.</div>';
    const st = v.story?.state;
    if (!st) return books(v, d);
    const r = route();
    // A storm's tickets and the night's steps have their own pages; a site's lab is shown on its site.
    const x = v.exam;
    let html = '';
    if (x && x.state !== 'done' && x.kind === 'storm' && r.page !== 'storm') html += `<div class="banner">A storm is running: ticket ${x.idx + 1} of ${x.tasks.length}. <a href="#/storm/${h(x.storm)}">Back to the storm</a></div>`;
    if (v.story.finale === 'running' && r.page !== 'night') html += `<div class="banner">The night is running: ${h(v.story.clock)}. <a href="#/night">Back to the night</a></div>`;
    if (v.lab && v.lab.kind === 'site' && !['passed', 'failed'].includes(v.lab.state) && !(r.page === 'site' && r.id === v.lab.site)) html += `<div class="banner">You are at a site. <a href="#/site/${h(v.lab.site)}">Back to ${h(site(d, v.lab.site)?.title || 'the site')}</a></div>`;
    switch (r.page) {
      case 'shiplog': return html + shipLog(v, d, r.id);
      case 'site': return html + sitePage(v, d, r.id);
      case 'evidence': return html + evidence(v, d);
      case 'mail': return html + mailPage(v, d, r.id);
      case 'storm': return html + stormPage(v, d, r.id);
      case 'night': return html + night(v, d);
      case 'books': return html + books(v, d);
      case 'recall': return html + recall(v);
      default: return html + logPage(v, d);
    }
  }

  function chooser (v) {
    const d = (S.catalog?.stories || [])[0];
    const course = (v.today?.mastered || 0) > 0;
    return `<div class="chooser"><h1>How do you want to learn?</h1>
      <p class="muted">The labs, the cluster and your progress are the same either way. You can switch later.</p>
      <div class="grid g2">
        <div class="card choice"><div class="k">COURSE</div><h2>Pick a track and a module. Drill it.</h2>
          <p class="small">The skill map: learn, memorize, a guided lab and a gate for every level, with reviews and the Friday rush. ${course ? 'Your progress so far is here.' : ''}</p>
          <button class="primary" data-s="mode" data-mode="course">Open the course</button></div>
        ${d ? `<div class="card choice story"><div class="k">STORY</div><h2>${h(d.title)}</h2>
          <p class="small">${md(d.tagline || '')}</p>
          <button class="primary" data-s="story-start" data-story="${h(d.id)}">Begin</button>
          <p class="tiny muted">Or start with a later book: <a href="#/books" data-s="mode" data-mode="story">the books</a>.</p></div>` : ''}
      </div></div>`;
  }

  function books (v, d) {
    const st = v.story?.state || {};
    let html = `<div class="card"><div class="k">${h(d.title)}</div><h1>${h(d.tagline || d.title)}</h1>${para(d.premise)}</div>`;
    for (const b of d.books) {
      const done = (st.done || []).includes(b.id); const recap = (st.recap || []).includes(b.id);
      const cur = st.book === b.id;
      const started = st.started?.[b.id];
      const label = done ? (recap ? 'from the recap' : 'done') : cur ? 'in progress' : started ? 'started' : 'not started';
      html += `<div class="card book ${cur ? 'cur' : ''}"><div class="row spread"><div><div class="k">BOOK ${d.books.indexOf(b) + 1} · ${h(b.track)} · days ${b.days[0]}–${b.days[1]} · ${label}</div><h2>${h(b.title)}</h2></div>
        <button class="${cur ? '' : 'primary'}" data-s="story-start" data-story="${h(d.id)}" data-book="${h(b.id)}">${cur ? 'Continue' : started ? 'Go back to it' : 'Start this book'}</button></div>
        ${para(b.opening)}
        ${!started && d.books.indexOf(b) > 0 ? '<p class="tiny muted">Starting here gives you the earlier books as a recap: their findings are in your log, marked as from the recap.</p>' : ''}</div>`;
    }
    if (v.story?.state) html += '<p class="tiny muted">Start the story over: <button class="ghost tiny" data-s="story-restart">forget every finding, email and claim</button> (the course is not touched).</p>';
    return html;
  }

  // The Log: what is open, what was found, what came in.
  function logPage (v, d) {
    const sv = v.story; const st = sv.state;
    const b = book(d, st.book) || {};
    let html = '<div class="grid g2"><div>';
    if (sv.world?.running) html += '<div class="card"><span class="spinner"></span> Priya\'s attachment is downloading: the world is being laid out on the cluster. A few minutes.</div>';
    else if (sv.world && !sv.world.ok) html += `<div class="badbox small">The world could not be laid out: ${h((sv.world.problems || []).join('; '))} <button data-s="world">Try again</button></div>`;
    if (sv.bookDone && (!d.finale || d.finale.book !== b.id)) {
      const next = sv.nextBook && book(d, sv.nextBook);
      html += `<div class="card ending"><div class="k">END OF ${h(b.title.toUpperCase())}</div>${para(b.ending)}
        ${next ? `<button class="primary" data-s="story-start" data-story="${h(d.id)}" data-book="${h(next.id)}">Begin ${h(next.title)}</button>` : ''}</div>`;
    }
    for (const id of st.pending || []) {
      const s = storm(d, id);
      if (s) html += `<div class="card storm-card"><div class="k">WEATHER</div><h2>${h(s.title)}</h2>${para(s.intro)}<a class="btn primary" href="#/storm/${h(id)}">Go to the cluster</a></div>`;
    }
    if (sv.finale === 'open') html += `<div class="card night-card"><div class="k">DAY 30</div><h2>${h(d.finale.title)}</h2>${para(d.finale.intro)}<a class="btn primary" href="#/night">The night</a></div>`;
    if (sv.finale === 'won' || sv.finale === 'lost') html += `<div class="card night-card"><div class="k">THE NIGHT · ${sv.finale === 'won' ? 'FIX OBTAINED' : 'MIDNIGHT'}</div><a class="btn" href="#/night">Read it again</a></div>`;
    html += `<div class="row spread" style="margin-top:4px"><h2 style="margin:0">Open questions</h2><span class="muted small">Any order. A question closes when the cluster answers it.</span></div>`;
    const open = (st.open || []).map((id) => q(d, id)).filter((x) => x.id);
    if (!open.length) html += '<p class="muted">No open questions.</p>';
    for (const qq of open) {
      const sites = (d.sites || []).filter((s) => s.answers === qq.id);
      html += `<div class="card q"><div class="k">${h(chapterLine(d, sites[0]))}</div><h3>${md(qq.text)}</h3>${qq.detail ? `<p class="small muted">${md(qq.detail)}</p>` : ''}
        <div class="sites">${sites.map((s) => siteLink(v, s)).join('')}</div></div>`;
    }
    const recent = (st.findings || []).slice(-5).reverse();
    if (recent.length) {
      html += '<div class="card"><div class="k">RECENT FINDINGS</div>';
      for (const f of recent) {
        const fd = findingDef(d, f.id);
        html += `<div class="finding-row"><span class="k">day ${f.day}</span><span>${md(fd.text)}${f.own ? `<span class="own">in your words: “${h(f.own)}”</span>` : ''}${f.uncertain ? ' <span class="uncertain">uncertain</span>' : ''}${f.recap ? ' <span class="k">from the recap</span>' : ''}</span></div>`;
      }
      html += '<a class="small" href="#/shiplog">All of them on the ship log</a></div>';
    }
    html += '</div><div>';
    const left = sv.leaseLeft;
    html += `<div class="card"><div class="k">THE LEASE</div><div class="big">${st.day > 30 ? 'ended' : left}</div><div class="muted small">${st.day > 30 ? 'The cage is dark.' : `${left === 1 ? 'day' : 'days'} left after today. The lease ends at midnight on day 30.`}</div>
      <div class="days">${Array.from({ length: 30 }, (_, i) => `<span class="${i + 1 < st.day ? 'past' : i + 1 === st.day ? 'today' : ''} ${i === 29 ? 'last' : ''}"></span>`).join('')}</div>
      <button class="ghost tiny" data-s="day-end" ${v.lab && !['passed', 'failed', 'error', 'blocked'].includes(v.lab.state) ? 'disabled' : ''}>End the day</button>
      <p class="tiny muted">A day passes when you end a session. Nothing found is ever lost.</p></div>`;
    const unread = (st.mail || []).filter((m) => !m.read);
    if (unread.length) {
      const m = mail(d, unread[unread.length - 1].id) || {};
      html += `<div class="card"><div class="k">MAIL · ${unread.length} NEW</div><div class="small" style="margin-top:6px"><strong>${h(m.from)}</strong> · ${h(m.subject)}</div><a class="small" href="#/mail/${h(m.id)}">Read it</a></div>`;
    }
    if (v.today?.dueCards) html += `<div class="card"><div class="k">WHAT DO YOU STILL KNOW?</div><p class="small">${v.today.dueCards} things you found are due to be re-derived, without the log.${sv.uncertain ? ` ${sv.uncertain} finding${sv.uncertain > 1 ? 's are' : ' is'} uncertain.` : ''}</p><a class="btn" href="#/recall">Re-derive</a></div>`;
    html += `<div class="card"><div class="k">THE CLUSTER</div>${nodeLegend(v)}</div>`;
    html += '</div></div>';
    return html;
  }

  function nodeLegend (v) {
    const rows = (v.nodes || []).map((n) => `<div class="mono small">${h(nodeName(v, n.host))} <span class="muted">· ${h(n.host)}${n.role === 'control-plane' ? ' · control plane' : ''}</span></div>`).join('');
    return rows || '<p class="small muted">Waiting for DBCanvas to link the cluster.</p>';
  }

  function chapterLine (d, s) {
    if (!s) return '';
    const { book: b, chapter: c } = chapterOf(d, s.chapter);
    return `${b ? b.title : ''} · ${c ? c.title : ''}`;
  }

  function siteLink (v, s) {
    const state = v.story.sites[s.id];
    const why = v.story.why[s.id];
    return `<a class="site-link ${state}" href="#/site/${h(s.id)}" ${state === 'locked' ? `title="${h(why)}"` : ''}><span class="k">${state === 'done' ? 'DONE' : state === 'open' ? 'SITE' : 'NOT YET'} · ${h(s.place || '')}</span><span>${h(s.title)}</span></a>`;
  }

  // The ship log: every finding and question, chapter by chapter; later books in the fog.
  function shipLog (v, d, sel) {
    const st = v.story.state;
    let html = '<div class="row spread"><h1 style="margin:0">Ship log</h1><span class="muted small">Everything you know about Vantage, and what each thing made you ask.</span></div>';
    for (const b of d.books) {
      const reached = st.started?.[b.id] || (st.done || []).includes(b.id);
      html += `<section class="card"><div class="k">BOOK ${d.books.indexOf(b) + 1}${(st.recap || []).includes(b.id) ? ' · FROM THE RECAP' : ''}</div><h2>${reached ? h(b.title) : '?'}</h2>`;
      if (!reached) { html += '<p class="muted small">In the fog. It opens when you reach it.</p></section>'; continue; }
      for (const c of b.chapters) {
        const sites = (d.sites || []).filter((s) => s.chapter === c.id);
        const any = sites.some((s) => v.story.sites[s.id] !== 'locked');
        html += `<div class="chapter"><div class="k">${any ? h(c.title) : '?'}</div><div class="nodes">`;
        for (const s of sites) {
          const state = v.story.sites[s.id];
          const f = (st.findings || []).find((x) => x.id === s.finding.id);
          const qq = q(d, s.answers);
          if (state === 'done' && f) {
            html += `<a class="node finding ${sel === s.id ? 'sel' : ''}" href="#/shiplog/${h(s.id)}"><span class="k">FINDING · day ${f.day}${f.uncertain ? ' · uncertain' : ''}</span>${md(s.finding.text)}</a>`;
          } else if (state === 'open') {
            html += `<a class="node question" href="#/site/${h(s.id)}"><span class="k">OPEN${s.optional ? ' · DIG FURTHER' : ''}</span>${md(s.optional ? s.title : (qq.text || s.title))}</a>`;
          } else {
            html += `<span class="node fog"><span class="k">NOT YET</span>?</span>`;
          }
        }
        html += '</div></div>';
      }
      html += '</section>';
    }
    const s = sel && site(d, sel);
    const f = s && (st.findings || []).find((x) => x.id === s.finding.id);
    if (s && f) {
      html += `<div class="dlg-side card"><div class="k">${h(chapterLine(d, s))} · ${h(s.place || '')}</div><h2>${md(s.finding.text)}</h2>${s.finding.detail ? para(s.finding.detail) : ''}
        <form data-words="${h(f.id)}" class="words"><label class="k" for="w-${h(f.id)}">IN YOUR WORDS (THIS IS WHAT THE LOG KEEPS)</label><input type="text" id="w-${h(f.id)}" value="${h(f.own || '')}"><button>Keep</button></form>
        ${evidenceOf(st, s.id)}<a class="btn" href="#/site/${h(s.id)}">Go back to the site</a></div>`;
    }
    return html;
  }

  function evidenceOf (st, siteID) {
    const evs = (st.evidence || []).filter((e) => e.site === siteID);
    if (!evs.length) return '';
    return `<div class="k" style="margin-top:12px">EVIDENCE PICKED UP HERE</div>${evs.map((e) => `<details class="ev"><summary>${h(e.label)}</summary><pre class="mono">${h(e.value)}</pre></details>`).join('')}`;
  }

  // A site: the question, the frame, and the lab as the place where you find the answer.
  function sitePage (v, d, id) {
    const s = site(d, id);
    if (!s) return '<div class="card">No such site.</div>';
    const st = v.story.state;
    const state = v.story.sites[s.id];
    const qq = q(d, s.answers);
    const l = v.lab && v.lab.site === s.id && v.lab.kind === 'site' ? v.lab : null;
    let html = `<div class="k">SITE · ${h(s.place || '')} · ${h(chapterLine(d, s))}</div><h1 class="site-q">${md(s.optional ? s.title : qq.text || s.title)}</h1>`;
    html += '<div class="grid g2"><div>';
    if (l) html += `<div class="card">${labView(v, l, s)}</div>`;
    else {
      html += `<div class="card">${para(s.frame)}`;
      if (state === 'locked') html += `<p class="muted small">${h(v.story.why[s.id] || 'Not yet.')}</p>`;
      else {
        const busy = v.lab && !['passed', 'failed', 'error', 'blocked'].includes(v.lab.state);
        html += `<button class="primary" data-s="site-enter" data-site="${h(s.id)}" ${busy || v.story.world?.running ? 'disabled' : ''}>${state === 'done' ? 'Go back in' : 'Go in'}</button>
          ${busy ? '<p class="tiny muted">You are somewhere else on the cluster. Finish there first.</p>' : ''}
          ${v.story.world?.running ? '<p class="tiny muted">The world is still being laid out.</p>' : ''}`;
      }
      html += '</div>';
    }
    html += '</div><div>';
    const f = (st.findings || []).find((x) => x.id === s.finding.id);
    if (f) {
      html += `<div class="card found"><div class="k">FINDING · day ${f.day}${f.recap ? ' · from the recap' : ''}</div><p>${md(s.finding.text)}</p>${s.finding.detail ? `<div class="small muted">${para(s.finding.detail)}</div>` : ''}
        <form data-words="${h(f.id)}" class="words"><label class="k" for="w-${h(f.id)}">IN YOUR WORDS</label><input type="text" id="w-${h(f.id)}" value="${h(f.own || '')}" placeholder="what you would tell the next person"><button>Keep</button></form>
        ${evidenceOf(st, s.id)}</div>`;
    }
    if (s.teoKnew) html += `<details class="card teo"><summary class="k">? WHAT TEO WOULD HAVE KNOWN</summary>${teoKnew(s.teoKnew)}</details>`;
    html += `<div class="card"><div class="k">THE CLUSTER</div>${nodeLegend(v)}</div>`;
    html += '</div></div>';
    return html;
  }

  // teoKnew is a level's concept card, never shown first.
  function teoKnew (ref) {
    const [pack, skill, level] = ref.split('/');
    const s = S.idx?.skills[pack + '/' + skill];
    const L = s?.levels?.[level];
    if (!L) return '<p class="small muted">Nothing written down.</p>';
    let html = `<p class="small muted">${h(s.title)} · ${h(LEVEL_NAME[level] || level)}</p>`;
    for (const [i, b] of (L.card || []).entries()) if (b.kind === 'text' || b.kind === 'try_it' || b.kind === 'yaml' || b.kind === 'picture') html += block(`teo-${ref}-${i}`, b);
    if ((L.imperative || []).length) html += `<div class="pane"><h3>Imperative</h3>${cmds(L.imperative)}</div>`;
    if ((L.knowByHeart || []).length) html += `<div class="kbh small" style="margin-top:10px">${L.knowByHeart.map((c) => `<span>${md(c.prompt)}</span><span class="a">${h(c.answer)}</span>`).join('')}</div>`;
    return html;
  }

  // labView is a site's (or the night's) lab: the question stays on top, the checks are what the
  // cluster will confirm, and no hints are given.
  function labView (v, l, s) {
    const v2 = l.view || {};
    let html = '';
    switch (l.state) {
      case 'preflight': return '<p><span class="spinner"></span> Checking the cluster is healthy…</p>';
      case 'setup': return '<p><span class="spinner"></span> Getting to the site…</p>';
      case 'blocked': return blockedView(l);
      case 'error': return `<div class="badbox">${h(l.error)}</div><p><button data-act="lab-close">Close</button></p>`;
    }
    if (s?.frame && l.kind === 'site') html += `<details class="frame"><summary class="k">WHY YOU ARE HERE</summary>${para(s.frame)}</details>`;
    if (l.state === 'ready') {
      html += `<div class="row spread"><div class="k">${l.kind === 'finale' ? 'THE NIGHT' : 'AT THE SITE'}</div><div class="timer small" id="lab-timer">${fmtSecs((Date.now() - Date.parse(l.started)) / 1000)}</div></div>`;
      html += `<div class="task">${md(v2.task)}</div>`;
      html += `<div class="row">${(v.nodes || []).map((n) => `<button data-term="${h(n.nodeId)}" data-host="${h(n.host)}" title="A root terminal on ${h(n.host)}">⌨ ${h(nodeName(v, n.host))}</button>`).join('')}</div>`;
      html += `<div class="k" style="margin-top:14px">THE CLUSTER WILL CONFIRM</div><ul class="checks">${(l.checks || []).map(checkLine).join('')}</ul>`;
      html += `<div class="row" style="margin-top:14px"><button class="primary" data-act="lab-check" ${l.checking ? 'disabled' : ''}>${l.checking ? '<span class="spinner"></span> Looking…' : 'Look'}</button>
        <button class="danger" data-act="lab-giveup">${l.kind === 'finale' ? 'Stop the night' : 'Leave the site'}</button></div>`;
      if (l.error) html += `<div class="warnbox small" style="margin-top:10px">${h(l.error)}</div>`;
      html += '<p class="tiny muted">The cluster is checked every few seconds while this page is open. No hints; the kubernetes.io docs are fine.</p>';
      return html;
    }
    const passed = l.state === 'passed';
    html += `<div class="verdict ${passed ? '' : 'bad-text'}">${passed ? md(l.verdict) : h(l.verdict || 'You left the site.')}</div>`;
    if (passed) html += `<p class="tiny muted">${fmtSecs(l.secs)} at the site.</p>`;
    const sol = v2.solution || {};
    if ((sol.imperative || []).length || sol.yaml) html += `<details class="small"><summary>How Teo would have done it</summary>${cmds(sol.imperative)}${sol.yaml ? `<pre><code>${h(sol.yaml)}</code></pre>` : ''}</details>`;
    if (l.kind === 'finale') {
      html += '<div class="row" style="margin-top:12px">' + (v.story.finale === 'running' ? '<button class="primary" data-s="finale-next">The next thing</button>' : '') + '</div>';
    } else {
      html += `<div class="row" style="margin-top:12px"><button class="primary" data-act="lab-close" ${l.resetted ? '' : 'disabled'}>${l.resetted ? 'Back to the log' : '<span class="spinner"></span> Leaving the site as you found it…'}</button></div>`;
    }
    return html;
  }

  // The evidence board: claims, and the evidence pinned to them.
  function evidence (v, d) {
    const st = v.story.state;
    const evs = st.evidence || [];
    const pinned = new Set((st.claims || []).flatMap((c) => c.pins || []));
    let html = `<div class="row spread"><div><div class="k">EVIDENCE BOARD</div><h1 style="margin:0">Every claim needs evidence pinned to it.</h1><p class="small muted">Claims without evidence do not go in the account.</p></div>
      <div class="row"><button data-s="claim-add">Add a claim</button><button data-s="account">Preview the account</button></div></div>`;
    html += '<div class="grid g2"><div>';
    if (!(st.claims || []).length) html += '<p class="muted">No claims yet. A claim is one sentence you can prove from the cluster.</p>';
    for (const c of st.claims || []) {
      const ok = (c.pins || []).length > 0;
      html += `<div class="card claim ${ok ? 'proven' : ''}"><div class="row spread"><span class="k">${ok ? `${c.pins.length} PIN${c.pins.length > 1 ? 'S' : ''}` : 'NOT IN THE ACCOUNT · NO EVIDENCE'}</span><span><button class="ghost tiny" data-s="claim-edit" data-card="${h(c.id)}">edit</button><button class="ghost tiny" data-s="claim-delete" data-card="${h(c.id)}">remove</button></span></div>
        <p>${md(c.text)}</p><div class="pins">${(c.pins || []).map((p) => { const e = evs.find((x) => x.id === p); return `<button class="ev-chip on" data-s="claim-unpin" data-card="${h(c.id)}" data-note="${h(p)}" title="Unpin">● ${h(e?.label || p)}</button>`; }).join('')}
        <select data-pin="${h(c.id)}" aria-label="Pin evidence"><option value="">+ pin evidence</option>${evs.filter((e) => !(c.pins || []).includes(e.id)).map((e) => `<option value="${h(e.id)}">${h(e.label)}</option>`).join('')}</select></div></div>`;
    }
    html += '</div><div>';
    const actor = d.actor;
    if ((st.actor || []).length) {
      html += `<div class="card"><div class="k">${h(actor?.user || 'the other user')} · WHAT THE AUDIT TRAIL SHOWS</div>`;
      for (const run of st.actor) for (const r of run.requests || []) html += `<div class="mono small audit-row ${r.allowed ? '' : 'denied'}"><span>${h(time(r.at))}</span><span>${h(r.verb)}</span><span>${h(r.object)}</span><span>${r.allowed ? 'allowed' : 'denied'}</span></div>`;
      html += `<button class="ghost tiny" data-s="audit">Read the audit trail on the cluster</button>${(v.audit || []).length ? `<pre class="mono small">${h(v.audit.join('\n'))}</pre>` : ''}</div>`;
    }
    html += `<div class="card"><div class="k">EVIDENCE · ${evs.length}${evs.length ? ` · ${evs.length - pinned.size} UNPINNED` : ''}</div>${evs.length ? '' : '<p class="small muted">Evidence is copied off the cluster when a site is done.</p>'}${evs.map((e) => `<details class="ev ${pinned.has(e.id) ? 'pinned' : ''}"><summary>${h(e.label)}</summary><pre class="mono">${h(e.value)}</pre><div class="tiny muted">${h(time(e.at))}</div></details>`).join('')}</div>`;
    html += '</div></div>';
    if (S.account) html += account(v, d);
    return html;
  }

  function account (v, d) {
    const st = v.story.state;
    const evs = st.evidence || [];
    const claims = (st.claims || []).filter((c) => (c.pins || []).length);
    let txt = `ACCOUNT OF ACCESS · ${d.title}\nPrepared on day ${st.day}\n\n`;
    claims.forEach((c, i) => {
      txt += `${i + 1}. ${c.text}\n`;
      for (const p of c.pins) { const e = evs.find((x) => x.id === p); if (e) txt += `   - ${e.label}${e.at ? ' (' + time(e.at) + ')' : ''}\n`; }
      txt += '\n';
    });
    const left = (st.claims || []).length - claims.length;
    if (left) txt += `${left} claim${left > 1 ? 's' : ''} left out: no evidence.\n`;
    return `<div class="card"><div class="row spread"><div class="k">THE ACCOUNT · ${claims.length} CLAIMS</div><button class="ghost tiny" data-s="account">close</button></div><pre class="mono small">${h(txt)}</pre></div>`;
  }

  function mailPage (v, d, id) {
    const st = v.story.state;
    const list = (st.mail || []).slice().reverse();
    const sel = id || list[0]?.id;
    const m = sel && mail(d, sel);
    if (m && !(st.mail.find((x) => x.id === sel) || {}).read) setTimeout(() => act({ do: 'mail-read', id: sel }), 0);
    let html = '<div class="grid g2 mail"><div>';
    html += list.map((x) => { const mm = mail(d, x.id) || {}; return `<a class="mail-row ${x.id === sel ? 'sel' : ''} ${x.read ? '' : 'unread'}" href="#/mail/${h(x.id)}"><span class="k">day ${x.day}</span><strong>${h(mm.from)}</strong><span>${h(mm.subject)}</span></a>`; }).join('') || '<p class="muted">No mail.</p>';
    html += '</div><div>';
    if (m) {
      html += `<div class="card"><div class="mono small mail-head"><span>from</span><span>${h(m.from)}</span><span>subject</span><span>${h(m.subject)}</span>${(m.attachments || []).length ? `<span>attached</span><span>${m.attachments.map(h).join(' · ')}</span>` : ''}</div>
        <div class="mail-body">${para(m.body)}</div>${m.note ? `<p class="small muted">${md(m.note)}</p>` : ''}</div>`;
    }
    return html + '</div></div>';
  }

  // A storm: the rush engine with the story's tickets.
  function stormPage (v, d, id) {
    const x = v.exam;
    const s = storm(d, id || x?.storm);
    if (!s) return '<div class="card">No such storm.</div>';
    if (x && x.kind === 'storm' && x.storm === s.id && x.state !== 'done') {
      return `<div class="k">STORM · ${h(s.title)}</div>` + examRunning(v, x).replace(/Friday rush · [^<]*·/, 'Storm ·').replace(/End the rush/g, 'Let it pass');
    }
    const st = v.story.state;
    const past = (st.storms || []).filter((r) => r.id === s.id);
    let html = `<div class="card storm-card"><div class="k">WEATHER</div><h1>${h(s.title)}</h1>${para(s.intro)}
      <ul class="small"><li>${s.tickets.length} things break, one after the other, on your cluster. Each is checked when you say it is handled.</li><li>No hints. The kubernetes.io docs are fine.</li><li>Nothing you have found is lost, whatever happens.</li></ul>`;
    if (x && x.kind === 'storm' && x.storm === s.id && x.state === 'done') {
      html += `<div class="${x.passed ? 'okbox' : 'warnbox'}" style="margin:10px 0">${x.tasks.filter((t) => t.state === 'passed').length} of ${x.tasks.length} handled.</div>${para(s.debrief)}<button class="primary" data-act="exam-close">Back to the log</button>`;
    } else {
      html += `<button class="primary" data-s="storm-start" data-id="${h(s.id)}">Go to the cluster</button>`;
    }
    if (past.length) html += `<p class="tiny muted">Weathered before: ${past.map((r) => `${r.handled}/${r.tickets} on ${time(r.at)}`).join(', ')}.</p>`;
    return html + '</div>';
  }

  // The night: the finale's steps against the clock, and the other user in the audit trail.
  function night (v, d) {
    const fin = d.finale; const sv = v.story; const st = sv.state; const f = st.finale;
    if (!fin) return '';
    if (sv.finale === 'locked') return '<div class="card">Not yet.</div>';
    let html = `<div class="row spread"><div><div class="k">DAY 30 · THE LEASE ENDS AT 00:00</div><h1 style="margin:0">${h(fin.title)}</h1></div><div class="clock ${sv.finale === 'running' && sv.left < 600 ? 'late' : ''}">${h(sv.clock || fin.startClock)}</div></div>`;
    if (sv.finale === 'open') {
      html += `<div class="card">${para(fin.intro)}<p class="small muted">${fin.steps.length} steps, in order, against the clock. If midnight comes first, the night can be played again.</p><button class="primary" data-s="finale-start">Begin the night</button></div>`;
      return html;
    }
    if (sv.finale === 'won' || sv.finale === 'lost') {
      html += `<div class="card ending">${para(sv.finale === 'won' ? fin.won : fin.lost)}</div>`;
      if (sv.finale === 'won' && fin.epilogue) html += `<div class="card ending"><div class="k">DAY 31</div>${para(fin.epilogue)}</div>`;
      if (sv.finale === 'lost') html += '<button class="primary" data-s="finale-start">Day 30, again</button>';
      return html;
    }
    html += '<div class="grid g2"><div>';
    const l = v.lab && v.lab.kind === 'finale' ? v.lab : null;
    const step = fin.steps[f.step] || fin.steps[fin.steps.length - 1];
    if (l) html += `<div class="card"><div class="k">${h(step.clock)} · ${h(step.title)}</div>${labView(v, l)}</div>`;
    html += `<div class="card"><div class="k">THE NIGHT · ${f.step} / ${fin.steps.length}</div>${fin.steps.map((s, i) => `<div class="step ${i < f.step ? 'done' : i === f.step ? 'cur' : ''}"><span class="mono">${h(s.clock)}</span><span>${h(s.title)}</span></div>`).join('')}</div>`;
    html += '</div><div>';
    const runs = (st.actor || []).filter((r) => fin.steps.some((s) => s.actor === r.id));
    html += `<div class="card"><div class="k">AUDIT · LIVE · ${h(d.actor?.user || '')}</div>${runs.length ? runs.map((r) => (r.requests || []).map((x) => `<div class="mono small audit-row ${x.allowed ? '' : 'denied'}"><span>${h(time(x.at).slice(11))}</span><span>${h(x.verb)}</span><span>${h(x.object)}</span><span>${x.allowed ? 'allowed' : 'denied'}</span></div>`).join('')).join('') : '<p class="small muted">Quiet. They do not know tonight is the night.</p>'}</div>`;
    html += '</div></div>';
    return html;
  }

  function recall (v) {
    return `<div class="k">WHAT DO YOU STILL KNOW?</div><p class="small muted">Re-derive what you found, without the log. A miss marks the finding uncertain until you confirm it again.</p>` + pageReviews(v);
  }

  // ------------------------------------------------------------ moves

  document.addEventListener('click', async (ev) => {
    const el = ev.target.closest('[data-s]');
    if (!el) return;
    ev.preventDefault();
    const d = el.dataset;
    switch (d.s) {
      case 'mode':
        await act({ do: 'mode', mode: d.mode });
        if (d.mode === 'course') location.hash = '/today'; else location.hash = '/books';
        return;
      case 'story-start': {
        const r = await act({ do: 'story-start', story: d.story, book: d.book || '' });
        if (r) location.hash = '/log';
        return;
      }
      case 'site-enter': await act({ do: 'site-enter', site: d.site }); return;
      case 'story-restart':
        if (await ask({ title: 'Start the story over?', body: 'Every finding, email, piece of evidence and claim is forgotten. What you did on the cluster stays there.', ok: 'Start over' })) {
          if (await act({ do: 'story-restart' })) location.hash = '/';
        }
        return;
      case 'day-end':
        if (await ask({ title: 'End the day?', body: 'The next time you sit down it is the next day. Mail that comes overnight is waiting.', ok: 'End the day' })) await act({ do: 'day-end' });
        return;
      case 'world': await act({ do: 'world' }); return;
      case 'storm-start':
        if (await ask({ title: 'Go to the cluster?', body: 'Several things break, one after the other. Each is checked when you say it is handled.', ok: 'Go' })) await act({ do: 'storm-start', id: d.id });
        return;
      case 'finale-start':
        if (await ask({ title: 'Begin the night?', body: 'The steps run in order against the clock. Midnight ends it.', ok: 'Begin' })) await act({ do: 'finale-start' });
        return;
      case 'finale-next': await act({ do: 'finale-next' }); return;
      case 'audit': await act({ do: 'audit' }); return;
      case 'account': S.account = !S.account; render(); return;
      case 'claim-add': {
        const text = await ask({ title: 'A claim', body: 'One sentence you can prove from the cluster.', ok: 'Add', input: { placeholder: 'On 12 Nov at 02:14 admin@vantage deleted relay from outside the cluster.' } });
        if (text) await act({ do: 'claim', kind: 'add', answer: text });
        return;
      }
      case 'claim-edit': {
        const text = await ask({ title: 'Edit the claim', ok: 'Keep', input: { placeholder: '' } });
        if (text) await act({ do: 'claim', kind: 'edit', card: d.card, answer: text });
        return;
      }
      case 'claim-delete': await act({ do: 'claim', kind: 'delete', card: d.card }); return;
      case 'claim-unpin': await act({ do: 'claim', kind: 'unpin', card: d.card, note: d.note });
    }
  });
  document.addEventListener('change', (ev) => {
    const p = ev.target.dataset?.pin;
    if (p && ev.target.value) act({ do: 'claim', kind: 'pin', card: p, note: ev.target.value });
  });
  document.addEventListener('submit', async (ev) => {
    const f = ev.target.closest('[data-words]');
    if (!f) return;
    ev.preventDefault();
    const r = await act({ do: 'words', id: f.dataset.words, text: f.querySelector('input').value });
    if (r) toast('Kept in the log.');
  });

  return { handles, header, page, route };
})();
