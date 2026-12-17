'use strict';
// Lessons, exercises and drills. A level with a lesson is read section by section, each
// section with something to do on the cluster or on the page; the terminal can sit beside
// the text (Read + Do). Exercises are small checked tasks in the lesson, never required.
// Drills are short timed labs on their own page. app.js draws the rest of the page and owns
// the helpers used here (h, md, ext, src, act, render, toast, skillURL, block, labPanel).

const LESSON = {
  layout: (() => { try { return localStorage.getItem('cc-layout') || 'read' } catch { return 'read' } })(),
  fs: (() => { try { return +localStorage.getItem('cc-lesson-fs') || 16 } catch { return 16 } })(),
  predicted: {}, // block key -> option picked
  quiz: {}, // block key + question -> option picked
  hunts: {}, // block key + item -> { ok, tried }
  covered: {}, // annotated YAML key -> covering
  revealed: {}, // annotated YAML key:line -> shown
  note: {}, // annotated YAML key -> line whose note is open
  ran: {}, // terminal step key -> ran
  exHints: {}, // exercise instance -> hints shown
  watch: {}, // lab instance -> solution being played
  seenView: {}, // lesson key -> section last reported
  resumed: {},
  gotoSec: '',
}
window.ccToast = (m) => toast(m)

function lessonKey (skill, level) { return skill + '|' + level }
const FS_STEPS = [14, 15, 16, 17, 18, 20, 22]

// sub fills a lesson's placeholders: {{ns}} is the skill's lesson namespace, and
// {{control_plane}} the cluster's control-plane node.
function sub (s, ctx) {
  const v = S.view || {}
  return String(s ?? '').replace(/\{\{\s*ns\s*\}\}/g, ctx.ns).replace(/\{\{\s*control_plane\s*\}\}/g, v.cluster?.controlPlane || 'the control plane')
}
function lessonNS (skillID) { return 'cc-learn-' + String(skillID).split('/').pop() }

// taskHTML is a lab's task as paragraphs: a single line break inside a paragraph is only
// where the author wrapped the line, so it reads as one flowing paragraph.
function taskHTML (t) {
  return String(plainTicket(t) || '').trim().split(/\n\s*\n/).map((p) => `<p>${md(p.replace(/\s*\n\s*/g, ' '))}</p>`).join('')
}

// paras turns text with blank lines into paragraphs.
function paras (s) { return String(s || '').split(/\n\s*\n/).map((p) => `<p>${gl(md(p))}</p>`).join('') }

// ---------------------------------------------------------------- glossary

function glossary () {
  if (S.glossKey === S.catHash) return S.gloss
  const all = []
  for (const p of S.catalog?.packs || []) for (const g of p.glossary || []) all.push(g)
  all.sort((a, b) => b.term.length - a.term.length)
  S.gloss = all
  S.glossKey = S.catHash
  return all
}

// gl underlines glossary terms in rendered text (outside tags and code), once per block.
function gl (html) {
  const terms = glossary()
  if (!terms.length) return html
  const used = new Set()
  let inCode = 0
  return html.split(/(<[^>]+>)/).map((part) => {
    if (part.startsWith('<')) {
      if (/^<code\b/i.test(part)) inCode++
      else if (/^<\/code>/i.test(part)) inCode = Math.max(0, inCode - 1)
      return part
    }
    if (inCode || !part) return part
    for (const g of terms) {
      if (used.has(g.term)) continue
      const re = new RegExp(`(^|[^\\w-])(${g.term.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')})(?=$|[^\\w-])`, 'i')
      if (re.test(part)) {
        used.add(g.term)
        part = part.replace(re, (m, pre, t) => `${pre}<span class="gl" tabindex="0" data-gl="${h(g.term)}">${t}<span class="gl-pop" role="tooltip">${h(g.text)}</span></span>`)
      }
    }
    return part
  }).join('')
}

// ---------------------------------------------------------------- the lesson

function lessonView (s, level, L, open, st) {
  const v = S.view
  const key = lessonKey(s.id, level)
  const ls = v.lessons?.[key] || { sections: {} }
  const secs = L.lesson || []
  const done = secs.filter((x) => ls.sections?.[x.id]?.done).length
  const ctx0 = { s, level, ns: lessonNS(s.id) }
  const doMode = LESSON.layout === 'do' && Term.available()
  const mins = L.minutes || secs.reduce((a, x) => a + (x.minutes || 0), 0)
  let html = `<div class="lesson ${doMode ? 'do' : 'read'}" style="--lfs:${LESSON.fs}px">`
  if (st?.newContent) {
    html += `<div class="banner row spread"><span><strong>New in this level:</strong> the lesson was rewritten since you mastered it. Your mastery stays; its new cards are in today's reviews.</span><button data-act="seen-new" data-skill="${h(s.id)}" data-level="${level}">Got it</button></div>`
  }
  html += `<div class="card lesson-head">
    ${L.story ? `<div class="ticket-line">${md(S.view?.mode === 'course' ? plainTicket(L.story) : L.story)}</div>` : ''}
    <div class="row spread"><div><h2>${h(L.title)}</h2><div class="tiny muted">${secs.length} sections${mins ? ` · about ${mins} min` : ''} · ${done}/${secs.length} done</div></div>
    <div class="row lesson-tools">
      ${Term.available() ? `<span class="seg" role="group" aria-label="Layout"><button data-layout="read" aria-pressed="${!doMode}" title="The lesson alone">Read</button><button data-layout="do" aria-pressed="${doMode}" title="The lesson with the terminal beside it">Read + Do</button></span>` : ''}
      <span class="seg" role="group" aria-label="Text size"><button data-lfs="-1" aria-label="Smaller text">A−</button><button data-lfs="1" aria-label="Larger text">A+</button></span>
      <button class="ghost" data-search title="Search lessons, terms and commands (Ctrl+K)">⌕ Search</button>
    </div></div>
    <div class="bar" style="margin-top:10px"><span style="width:${secs.length ? Math.round(100 * done / secs.length) : 0}%"></span></div>
  </div>`
  html += '<div class="lesson-grid">'
  // Table of contents.
  html += `<nav class="toc" aria-label="Sections"><div class="tiny muted toc-h">Sections</div><ol>${secs.map((x, i) => {
    const xs = ls.sections?.[x.id] || {}
    const mark = xs.done ? '<span class="ok-text">✓</span>' : xs.skipped ? '<span class="muted">–</span>' : `<span class="muted">${i + 1}</span>`
    return `<li class="${ls.last === x.id ? 'cur' : ''}"><a href="#" data-goto-sec="${h(x.id)}">${mark}<span>${h(x.title)}</span>${xs.note ? `<span class="toc-note" title="${h(xs.note)}" aria-label="Has a note">✎</span>` : ''}${x.minutes ? `<em>${x.minutes}′</em>` : ''}</a></li>`
  }).join('')}</ol>
  <div class="tiny muted toc-keys"><span class="kbd">J</span> <span class="kbd">K</span> next / previous · <span class="kbd">Ctrl</span>+<span class="kbd">\`</span> terminal</div></nav>`
  // Sections.
  html += '<div class="lesson-main">'
  secs.forEach((sec, i) => {
    const xs = ls.sections?.[sec.id] || {}
    const ctx = { ...ctx0, sec: sec.id, key: `L|${s.id}|${level}|${i}` }
    html += `<section class="lsec ${xs.done ? 'done' : ''}" id="sec-${h(sec.id)}" data-sec="${h(sec.id)}" data-skill="${h(s.id)}" data-level="${level}">
      <div class="lsec-head"><span class="num">${xs.done ? '✓' : i + 1}</span><h2>${h(sec.title)}</h2>${sec.minutes ? `<span class="tiny muted">${sec.minutes} min</span>` : ''}
        <span class="lsec-acts">
          <button class="ghost tiny" data-lnote="${h(sec.id)}" title="Pin a note to this section">✎ Note</button>
          ${xs.done ? '' : xs.skipped ? `<button class="ghost tiny" data-lunskip="${h(sec.id)}">Skipped · undo</button>` : `<button class="ghost tiny" data-lskip="${h(sec.id)}" title="Skip it, with a reason: exercises are never required">Skip</button><button class="ghost tiny" data-ldone="${h(sec.id)}">Mark done</button>`}
        </span></div>
      ${xs.note ? `<div class="lnote">✎ ${h(xs.note)}</div>` : ''}
      ${(sec.blocks || []).map((b, bi) => lblock({ ...ctx, bkey: ctx.key + '|' + bi }, b)).join('')}
    </section>`
  })
  html += `<div class="card lesson-end"><h3>Done reading?</h3>
    <p class="small muted">Next you type the know-by-heart items from memory. You can come back to any section, and do any exercise, at any time.</p>
    <div class="row">${open && st && st.stage === 'learn' ? `<button class="primary" data-act="learn-done" data-skill="${h(s.id)}" data-level="${level}">I have it: next</button>${level === 'basic' && !st.lastFail ? `<button data-act="test-out" data-skill="${h(s.id)}" data-level="${level}" title="Take the gate now: recall, questions and a timed lab">Already know it? Test out</button>` : ''}` : ''}
    <button class="ghost" data-report="${h(s.id)}" data-level="${level}">Report a mismatch with the docs</button></div></div>`
  html += '</div>'
  // The rail: what to keep, where to look, traps.
  html += `<aside class="rail">${lessonRail(s, level, L)}</aside>`
  html += '</div></div>'
  return html
}

function lessonRail (s, level, L) {
  let html = ''
  if ((L.knowByHeart || []).length) html += kbhCard(L, s.id + level)
  if ((L.imperative || []).length || L.yaml) {
    html += `<div class="card"><h3>Imperative and YAML</h3><div class="stack" style="margin-top:8px">${cmds(L.imperative) || ''}${L.yaml ? `<details><summary class="small">Generated YAML</summary><pre><code>${h(L.yaml)}</code></pre></details>` : ''}</div>${L.handEdits ? `<p class="small"><strong>Hand edits:</strong> ${md(L.handEdits)}</p>` : ''}</div>`
  }
  if ((L.lookItUp || []).length) html += `<div class="card"><h3>Know where to look</h3><ul class="small" style="padding-left:18px;margin-bottom:0">${L.lookItUp.map((x) => `<li>${md(x)}</li>`).join('')}</ul></div>`
  if (L.hook) html += `<div class="card"><h3>Memory hook</h3><p class="small" style="margin-bottom:0">${md(L.hook)}</p></div>`
  const gi = LEVELS.indexOf(level)
  const gotchas = (S.idx.skills[s.id]?.gotchas || []).filter((g) => LEVELS.indexOf(g.level) <= gi)
  if (gotchas.length) html += `<div class="card"><h3>Gotchas</h3>${gotchas.map((g) => `<p class="small">${md(g.text)}${src(g.source)}</p>`).join('')}</div>`
  if ((L.readMore || []).length) html += `<div class="card"><h3>Read more</h3><ul class="small" style="padding-left:18px;margin-bottom:0">${L.readMore.map((d) => `<li>${ext(d.url, d.title)}</li>`).join('')}</ul></div>`
  return html
}

// kbhCard lists the know-by-heart items with their answers covered: recall first, then look.
function kbhCard (L, key) {
  return `<div class="card"><div class="row spread"><h3>Know by heart</h3><button class="ghost tiny" data-kbh-all="${h(key)}">Show all</button></div>
    <p class="tiny muted">Say each answer to yourself, then tap to check.</p>
    <div class="kbh2">${L.knowByHeart.map((c) => `<div class="kq"><div class="small">${md(c.prompt)} ${ext(c.source, 'verify')}</div><button class="kans ${S.kbhShown?.[c.id] ? 'shown' : ''}" data-kbh="${h(c.id)}" aria-label="Show the answer"><code>${h(c.answer)}</code></button></div>`).join('')}</div></div>`
}

// ---------------------------------------------------------------- blocks

function lblock (ctx, b) {
  const k = ctx.bkey
  switch (b.kind) {
    case 'text': return `<div class="lb ltext">${paras(sub(b.text, ctx))}${b.caption ? `<div class="caption">${md(b.caption)}</div>` : ''}${src(b.source)}</div>`
    case 'callout': return calloutBlock(ctx, b)
    case 'table': return `<div class="lb">${b.caption ? `<div class="small muted" style="margin-bottom:6px">${md(b.caption)}</div>` : ''}<div class="tbl-wrap"><table class="ltable"><thead><tr>${b.columns.map((c) => `<th>${md(c)}</th>`).join('')}</tr></thead><tbody>${b.rows.map((r) => `<tr>${r.map((c) => `<td>${md(sub(c, ctx))}</td>`).join('')}</tr>`).join('')}</tbody></table></div>${src(b.source)}</div>`
    case 'terminal_step': return stepBlock(ctx, b)
    case 'exercise': return exBlock(ctx, b)
    case 'predict': return predictBlock(ctx, b)
    case 'quiz': return quizBlock(ctx, b)
    case 'annotated_yaml': return yamlBlock(ctx, b)
    case 'file_edit': return fileBlock(ctx, b)
    case 'docs_hunt': return huntBlock(ctx, b)
    case 'yaml': return `<div class="lb"><pre><code>${h(sub(b.text, ctx))}</code></pre>${b.caption ? `<div class="caption">${md(b.caption)}</div>` : ''}${src(b.source)}</div>`
    default: return `<div class="lb">${block(k, b)}</div>`
  }
}

function calloutBlock (ctx, b) {
  const label = { why: 'Why it matters', trap: 'Trap', fast: 'Under time pressure', deeper: 'Deeper' }[b.style] || ''
  const body = `${paras(sub(b.text, ctx))}${src(b.source)}`
  if (b.style === 'deeper') return `<details class="lb callout deeper"><summary>${label}</summary>${body}</details>`
  return `<div class="lb callout ${h(b.style)}"><div class="cl-h">${label}</div>${body}</div>`
}

// stepBlock is a command to type: Paste puts it in the terminal without Enter, Run (for
// read-only commands only) runs it, and it counts as run once it shows up in what was typed.
function stepBlock (ctx, b) {
  const k = ctx.bkey
  const list = (b.commands || []).map((c) => sub(c, ctx))
  S.steps = S.steps || {}
  S.steps[k] = { list, ctx }
  const ran = LESSON.ran[k]
  const expect = sub(b.expect || '', ctx)
  const notice = sub(b.notice || '', ctx)
  const can = Term.available()
  return `<div class="lb tstep ${ran ? 'ran' : ''}" data-tstep="${h(k)}">
    <div class="tstep-h"><span>⌨ In the terminal</span>${ran ? '<span class="ok-text">ran ✓</span>' : ''}</div>
    ${cmds(list)}
    <div class="row tstep-btns">
      ${can ? `<button data-paste="${h(k)}" title="Type it into the terminal without pressing Enter: read it, then press Enter there">Paste</button>${b.safe ? `<button class="primary" data-run="${h(k)}" title="Read-only: type it and press Enter">▶ Run</button>` : ''}` : ''}
      <button class="ghost" data-copy="${h(k)}">Copy</button>
      ${can ? '' : '<span class="tiny muted">Terminals open when Cluster Cadet is opened from DBCanvas.</span>'}
    </div>
    ${expect ? `<details class="expect" ${ran ? 'open' : ''}><summary>What you should see</summary><pre>${expectHTML(expect, notice)}</pre></details>` : ''}
    ${notice ? `<div class="notice"><strong>Look at:</strong> ${md(notice)}</div>` : ''}
    ${src(b.source)}</div>`
}

// expectHTML marks the output line the notice is about: the line sharing the most words with it.
function expectHTML (expect, notice) {
  const lines = expect.replace(/\n$/, '').split('\n')
  const words = new Set(String(notice).toLowerCase().match(/[a-z0-9.:"_-]{4,}/g) || [])
  let best = -1; let score = 0
  lines.forEach((l, i) => {
    const n = (l.toLowerCase().match(/[a-z0-9.:"_-]{4,}/g) || []).filter((w) => words.has(w)).length
    if (n > score) { score = n; best = i }
  })
  return lines.map((l, i) => i === best ? `<mark>${h(l)}</mark>` : h(l)).join('\n')
}

function predictBlock (ctx, b) {
  const k = ctx.bkey
  const p = LESSON.predicted[k]
  if (p === undefined) {
    return `<div class="lb predict"><div class="cl-h">Predict first</div><p>${md(sub(b.q, ctx))}</p><div class="opts">${b.options.map((o, i) => `<button data-lpredict="${h(k)}" data-opt="${i}" data-sec="${h(ctx.sec)}">${md(sub(o, ctx))}</button>`).join('')}</div></div>`
  }
  const right = p === b.answer
  return `<div class="lb predict"><div class="cl-h">Predict first</div><p>${md(sub(b.q, ctx))}</p><div class="${right ? 'okbox' : 'warnbox'} small">${right ? '✓ Right.' : `You said “${md(sub(b.options[p], ctx))}”. The answer is “${md(sub(b.options[b.answer], ctx))}”.`} ${b.why ? md(b.why) : 'Now run it and see.'}</div></div>`
}

function quizBlock (ctx, b) {
  const k = ctx.bkey
  return `<div class="lb quiz"><div class="cl-h">Check yourself</div>${b.questions.map((q, qi) => {
    const p = LESSON.quiz[k + '#' + qi]
    if (p === undefined) return `<div class="qq"><p>${md(sub(q.q, ctx))}</p><div class="opts">${q.options.map((o, i) => `<button data-lquiz="${h(k)}" data-q="${qi}" data-opt="${i}" data-sec="${h(ctx.sec)}">${md(sub(o, ctx))}</button>`).join('')}</div></div>`
    const right = p === q.answer
    return `<div class="qq"><p>${md(sub(q.q, ctx))}</p><div class="${right ? 'okbox' : 'badbox'} small">${right ? '✓ Right.' : `✗ It is “${md(sub(q.options[q.answer], ctx))}”.`} ${md(q.why)}</div></div>`
  }).join('')}</div>`
}

// yamlBlock is YAML with a note per line: click a line for its note. Cover blanks the
// covered lines' values, to fill in from memory before revealing them.
function yamlBlock (ctx, b) {
  const k = ctx.bkey
  const lines = sub(b.text, ctx).replace(/\n$/, '').split('\n')
  const notes = b.notes || {}
  const cover = new Set(b.cover || [])
  const covering = !!LESSON.covered[k]
  const openN = LESSON.note[k]
  const rows = lines.map((l, i) => {
    const n = i + 1
    const note = notes[n]
    const hidden = covering && cover.has(n) && !LESSON.revealed[k + ':' + n]
    const m = /^(\s*[^:#]+:\s?)(.*)$/.exec(l)
    const shown = hidden && m ? `${h(m[1])}<span class="blank">${'·'.repeat(Math.max(3, Math.min(24, m[2].length)))}</span>` : h(l)
    return `<div class="al ${note ? 'has' : ''} ${openN === n ? 'on' : ''}" ${note ? `data-al="${h(k)}" data-n="${n}" tabindex="0"` : ''}><span class="ln">${n}</span><code>${shown || '&nbsp;'}</code>${note ? '<span class="ai">ⓘ</span>' : ''}</div>${openN === n && note ? `<div class="al-note">${md(sub(note, ctx))}</div>` : ''}`
  }).join('')
  return `<div class="lb ayaml"><div class="row spread"><span class="tiny muted">${cover.size ? 'Click a line for its note. Cover blanks the key values: say them, then click to check.' : 'Click a line for its note.'}</span>${cover.size ? `<button class="ghost tiny" data-cover="${h(k)}" data-sec="${h(ctx.sec)}">${covering ? 'Uncover' : 'Cover'}</button>` : ''}</div>
    <div class="ay">${rows}</div>${b.caption ? `<div class="caption">${md(b.caption)}</div>` : ''}${src(b.source)}</div>`
}

function fileBlock (ctx, b) {
  const k = ctx.bkey
  const before = sub(b.before || '', ctx).replace(/\n$/, '').split('\n')
  const after = sub(b.after || '', ctx).replace(/\n$/, '').split('\n')
  const had = new Set(before)
  const diff = after.map((l) => had.has(l) ? `<span class="ctx">  ${h(l)}</span>` : `<span class="add">+ ${h(l)}</span>`).join('\n')
  let html = `<div class="lb fedit"><div class="tstep-h"><span>✎ Edit on the node</span><code>${h(sub(b.path, ctx))}</code></div>${b.text ? paras(sub(b.text, ctx)) : ''}<pre class="diff">${diff}</pre>`
  if ((b.commands || []).length) html += stepBlock({ ...ctx, bkey: k + '|c' }, { commands: b.commands, notice: b.notice, expect: b.expect }).replace('class="lb tstep', 'class="tstep inner')
  return html + `${src(b.source)}</div>`
}

function huntBlock (ctx, b) {
  const k = ctx.bkey
  return `<div class="lb hunt"><div class="cl-h">Find it in the docs</div><p class="tiny muted">Open kubernetes.io (or the tool's docs) in a tab, find the page and the heading, and paste its address here. The real test keeps the docs open: finding things fast is the skill.</p>${b.items.map((it, i) => {
    const st = LESSON.hunts[k + '#' + i] || {}
    return `<div class="hq"><p>${md(sub(it.q, ctx))}</p>${st.ok || st.shown ? `<div class="${st.ok ? 'okbox' : 'warnbox'} small">${st.ok ? '✓ That is it.' : 'Here it is.'} ${ext(it.accept[0], h(it.path))}</div>` : `<form class="row" data-hunt="${h(k)}" data-i="${i}" data-sec="${h(ctx.sec)}"><input type="text" id="hunt-${h(k)}-${i}" placeholder="https://kubernetes.io/docs/…#heading" aria-label="The page's address" autocomplete="off" spellcheck="false"><button type="submit">Check</button><button type="button" class="ghost" data-hunt-show="${h(k)}" data-i="${i}">Show me</button></form>${st.tried ? '<div class="tiny bad-text">Not that page or heading. Look for the heading in the page\'s table of contents and copy its link.</div>' : ''}`}</div>`
  }).join('')}</div>`
}

// normURL makes two addresses of one docs page and heading compare equal.
function normURL (u) {
  try {
    const x = new URL(String(u).trim())
    const path = x.pathname.replace(/\/+$/, '').replace(/^\/(en|zh-cn|ja|ko|de|fr|es|pt-br|id|ru|uk|vi|pl|it|hi|bn)\//, '/')
    return (x.hostname.replace(/^www\./, '') + path + (x.hash || '')).toLowerCase()
  } catch { return '' }
}

// ---------------------------------------------------------------- exercises

function exBlock (ctx, b) {
  const lab = S.idx.labs[b.lab] || {}
  const x = S.view?.ex && S.view.ex.lab === b.lab ? S.view.ex : null
  const prog = S.view?.labs?.[b.lab]
  let html = `<div class="lb exer" data-ex="${h(b.lab)}"><div class="exer-h"><span class="cl-h">Exercise</span><strong>${h(x?.view?.title || lab.title || b.lab)}</strong>${prog?.count ? `<span class="tiny ok-text">done ${prog.count}× · best ${fmtSecs(prog.best)}</span>` : ''}</div>`
  if (!x || x.state === 'closed') {
    const busy = S.view?.ex && !['closed', 'passed', 'error'].includes(S.view.ex.state) && S.view.ex.lab !== b.lab
    return html + `<p class="small muted">A small task on the cluster, checked as you work. It runs in its own namespace and does not count towards mastery.</p><div class="row"><button class="primary" data-ex-start="${h(b.lab)}" ${S.view?.online ? '' : 'disabled'}>Start the exercise</button>${busy ? '<span class="tiny muted">The other exercise is put away first.</span>' : ''}</div></div>`
  }
  const vw = x.view || {}
  switch (x.state) {
    case 'waiting': case 'setup': return html + '<p><span class="spinner"></span> Setting it up on the cluster…</p></div>'
    case 'resetting': return html + '<p><span class="spinner"></span> Putting it away…</p></div>'
    case 'error': return html + `<div class="badbox small">${h(x.error)}</div><p class="row"><button data-ex-start="${h(b.lab)}">Try again</button><button class="ghost" data-act="ex-close">Close</button></p></div>`
  }
  html += `<div class="task">${taskHTML(vw.task)}</div>`
  html += `<ol class="checks steps">${(x.checks || []).map((c, i) => checkStep(c, (vw.explains || [])[i], x.state === 'passed' || (c.detail && !c.ok))).join('')}</ol>`
  const shown = LESSON.exHints[x.id] || []
  html += shown.map((t, i) => `<div class="hint" style="margin-top:8px"><strong>Hint ${i + 1}:</strong> ${md(t)}</div>`).join('')
  const sol = vw.solution || {}
  if (x.state === 'passed') {
    html += `<div class="okbox small" style="margin-top:10px">✓ Done in ${fmtSecs(x.secs)}${x.best && x.best !== x.secs ? `, best ${fmtSecs(Math.min(x.best, x.secs))}` : ''}.</div>`
    html += solutionHTML(sol, x.id)
    return html + `<div class="row" style="margin-top:10px"><button data-ex-start="${h(b.lab)}" data-again="1">Do it again</button><button class="ghost" data-act="ex-close">Put it away</button></div></div>`
  }
  html += `<div class="row" style="margin-top:12px"><button class="primary" data-act="ex-check" ${x.checking && !x.passive ? 'disabled' : ''}>${x.checking && !x.passive ? '<span class="spinner"></span> Checking…' : 'Check'}</button>
    ${shown.length < (vw.hints || []).length ? `<button data-act="ex-hint">Hint ${shown.length + 1} of ${(vw.hints || []).length}</button>` : ''}
    ${x.shown ? '' : '<button class="ghost" data-act="ex-show">Show me</button>'}
    <button class="ghost" data-act="ex-close">Put it away</button>
    <span class="tiny muted">Checked every few seconds as you work.</span></div>`
  if (x.error) html += `<div class="warnbox small" style="margin-top:8px">${h(x.error)}</div>`
  if (x.shown) html += solutionHTML(sol, x.id)
  return html + '</div>'
}

// solutionHTML is a reference solution with a Paste per line and Watch it solved.
function solutionHTML (sol, id) {
  if (!(sol.imperative || []).length && !sol.yaml) return ''
  const w = LESSON.watch[id]
  let html = `<div class="sol"><div class="row spread"><h3>Solution</h3>${(sol.imperative || []).length ? `<button class="ghost tiny" data-watch="${h(id)}">${w ? '■ Stop' : '▶ Watch it solved'}</button>` : ''}</div>`
  if (w) html += `<pre class="watch" id="watch-${h(id)}"></pre>`
  html += `<pre class="cmds"><code>${(sol.imperative || []).map((c) => `<span class="cmd">${h(c)}</span>`).join('')}</code></pre>`
  if (sol.yaml) html += `<pre style="margin-top:8px"><code>${h(sol.yaml)}</code></pre>`
  if (sol.tip) html += `<p class="small">${md(sol.tip)}</p>`
  return html + '</div>'
}

// checkStep is one check of a lab or exercise, numbered as a step, with why it matters
// when it failed or the lab is over.
function checkStep (c, explain, showWhy) {
  const cls = c.ok ? 'ok' : c.detail ? 'bad' : ''
  return `<li class="${cls}"><span class="mark">${c.ok ? '✓' : c.detail ? '✗' : '·'}</span><span>${md(c.name)}${c.detail && !c.ok ? `<span class="detail">${h(c.detail)}</span>` : ''}${explain && showWhy && !c.ok ? `<span class="why">${md(explain)}</span>` : ''}</span></li>`
}

// watchPlay types a solution out, line by line, in a read-only panel.
function watchPlay (id, lines) {
  const el = document.getElementById('watch-' + id)
  if (!el) return
  let i = 0; let j = 0; let out = ''
  const tick = () => {
    if (!LESSON.watch[id]) return
    const el2 = document.getElementById('watch-' + id)
    if (!el2) return
    if (i >= lines.length) { el2.textContent = out + '\n✓'; return }
    if (j === 0) out += '$ '
    out += lines[i][j] || ''
    j++
    if (j > lines[i].length) { out += '\n'; i++; j = 0; el2.textContent = out; setTimeout(tick, 700); return }
    el2.textContent = out + '▍'
    setTimeout(tick, 28)
  }
  tick()
}

// ---------------------------------------------------------------- drills

const DRILL_MODES = [
  ['warmup', 'Warm-up', '5 drills, one from each area in turn. About 5 minutes.'],
  ['weak', 'Weak spots', '5 drills from what you failed, gave up, or did over time.'],
  ['area', 'Area sprint', '6 drills from one area.'],
  ['timed', 'Timed set', '10 mixed drills against your personal bests.'],
]

function pageDrills (v) {
  const d = v.drills
  const areas = v.track?.areas || []
  const labsOf = (a) => Object.values(S.idx.labs).filter((l) => l.kind === 'drill' && (!a || l.area === a))
  let html = '<div class="grid g2"><div>'
  if (!d) {
    html += `<div class="card"><h2>Drills</h2><p class="small muted">Short tasks on your cluster against the clock, from memory. They keep what you learned fast. Only drills of modules you have started are picked.</p>
      <div class="drill-modes">${DRILL_MODES.map(([m, t, why]) => `<div class="dm"><h3>${t}</h3><p class="small muted">${why}</p>${m === 'area' ? (() => { const first = areas.find((a) => labsOf(a.id).length)?.id; return `<select id="drill-area" aria-label="Area">${areas.map((a) => { const n = labsOf(a.id).length; return `<option value="${h(a.id)}" ${n ? '' : 'disabled'} ${a.id === first ? 'selected' : ''}>${h(a.title)} (${n})</option>` }).join('')}</select>` })() : ''}<button class="primary" data-drill-set="${m}">Start</button></div>`).join('')}</div></div>`
  } else {
    const n = d.queue.length
    const doneAll = d.idx >= n
    html += `<div class="card"><div class="row spread"><h2>${h((DRILL_MODES.find((x) => x[0] === d.mode) || [])[1] || 'Drills')}${d.area ? ' · ' + h(areaTitle(v, d.area)) : ''}</h2><span class="drill-dots">${d.queue.map((id, i) => { const r = d.results?.[i]; return `<span class="${r ? (r.ok ? 'ok' : 'bad') : i === d.idx ? 'cur' : ''}" title="${h(S.idx.labs[id]?.title || id)}"></span>` }).join('')}</span></div>`
    if (doneAll) {
      html += `<table class="ltable" style="margin-top:12px"><thead><tr><th>Drill</th><th>Result</th><th>Time</th><th>Target</th></tr></thead><tbody>${(d.results || []).map((r) => `<tr><td>${h(S.idx.labs[r.lab]?.title || r.lab)}</td><td>${r.ok ? '<span class="ok-text">✓</span>' : '<span class="bad-text">✗</span>'}${r.best ? ' ★ best' : ''}</td><td>${r.ok ? fmtSecs(r.secs) : '–'}</td><td>${r.target ? fmtSecs(r.target) : ''}</td></tr>`).join('')}</tbody></table>
        <div class="row" style="margin-top:12px"><button class="primary" data-act="drill-end">Done</button></div>`
    } else if (v.lab && v.lab.kind === 'drill') {
      html += labPanel(v)
      if (['passed', 'failed', 'error', 'blocked'].includes(v.lab.state)) html += `<div class="row" style="margin-top:12px"><button class="primary" data-act="drill-next" ${v.lab.resetted || ['error', 'blocked'].includes(v.lab.state) ? '' : 'disabled'}>${d.idx + 1 >= n ? 'Finish the set' : 'Next drill'}</button><button class="ghost" data-act="drill-end">End the set</button></div>`
    } else {
      html += `<p class="small muted">Drill ${d.idx + 1} of ${n}.</p><div class="row"><button class="primary" data-act="drill-next">Start it</button><button class="ghost" data-act="drill-end">End the set</button></div>`
    }
    html += '</div>'
  }
  html += '</div><div>'
  html += `<div class="card"><h3>Your drills</h3>${areas.map((a) => {
    const list = labsOf(a.id)
    const done = list.filter((l) => v.labs?.[l.id]?.best).length
    return `<div style="margin-top:10px"><div class="row spread small"><span>${h(a.title)}</span><span class="muted">${done}/${list.length}</span></div><div class="bar"><span style="width:${list.length ? Math.round(100 * done / list.length) : 0}%"></span></div></div>`
  }).join('')}<p class="tiny muted" style="margin-top:10px">A drill counts once you have a time for it. No points: only your own bests.</p></div>`
  return html + '</div></div>'
}

// ---------------------------------------------------------------- Today additions

function todayExtras (v) {
  let html = ''
  // Continue the lesson where it was left.
  const cur = v.current
  if (cur && cur.stage === 'learn') {
    const L = S.idx.skills[cur.skill]?.levels?.[cur.level]
    const ls = v.lessons?.[lessonKey(cur.skill, cur.level)]
    if (L && (L.lesson || []).length && ls?.last) {
      const i = L.lesson.findIndex((x) => x.id === ls.last)
      if (i >= 0) html += `<div class="card next"><div style="flex:1"><div class="label">Continue reading</div><div class="what">${h(S.idx.skills[cur.skill].title)}: ${h(L.lesson[i].title)} <span class="tiny muted">(section ${i + 1} of ${L.lesson.length})</span></div></div><a class="btn" href="${skillURL(cur.skill, cur.level, 'learn')}" data-goto-after="${h(ls.last)}">Continue</a></div>`
    }
  }
  const any = Object.values(S.idx?.labs || {}).some((l) => l.kind === 'drill')
  if (any) {
    // Weak spots: skills with a failed gate, a lapsed refresh, or new content.
    const weak = []
    for (const [sid, lv] of Object.entries(v.skills || {})) {
      for (const [l, x] of Object.entries(lv)) if (x.lastFail || x.needsRefresh) weak.push({ sid, l })
    }
    html += `<div class="card"><div class="row spread"><h3>Drills</h3><a href="#/drills" class="small">All drills</a></div>
      <div class="row" style="margin-top:8px"><button class="primary" data-drill-set="warmup">5-minute warm-up</button>${weak.length ? '<button data-drill-set="weak">Weak spots</button>' : ''}</div>
      ${weak.length ? `<p class="small muted" style="margin:10px 0 0">Weak spots now: ${weak.slice(0, 3).map((w) => `<a href="${skillURL(w.sid, w.l)}">${h(S.idx.skills[w.sid]?.title || w.sid)} (${w.l})</a>`).join(', ')}</p>` : ''}</div>`
  }
  return html
}

// ---------------------------------------------------------------- search (Ctrl+K)

function searchIndex () {
  if (S.searchKey === S.catHash && S.searchIx) return S.searchIx
  const ix = []
  const track = new Set((S.view?.track?.modules || []).flatMap((m) => m.skills || []))
  for (const s of Object.values(S.idx?.skills || {})) {
    if (track.size && !track.has(s.id)) continue
    for (const lv of LEVELS) {
      const L = s.levels?.[lv]
      if (!L) continue
      ix.push({ kind: 'Level', title: `${s.title} · ${LEVEL_NAME[lv]}: ${L.title}`, text: '', skill: s.id, level: lv })
      for (const sec of L.lesson || []) {
        let text = ''
        for (const b of sec.blocks || []) text += ' ' + [b.text, b.notice, ...(b.commands || []), b.q].filter(Boolean).join(' ')
        ix.push({ kind: 'Section', title: `${sec.title} — ${s.title} (${lv})`, text, skill: s.id, level: lv, sec: sec.id })
      }
      for (const c of L.imperative || []) ix.push({ kind: 'Command', title: c, text: s.title, skill: s.id, level: lv })
    }
  }
  for (const g of glossary()) ix.push({ kind: 'Term', title: g.term, text: g.text, url: g.source })
  S.searchIx = ix
  S.searchKey = S.catHash
  return ix
}

function openSearch () {
  if (document.querySelector('.search-back')) return
  const wrap = document.createElement('div')
  wrap.className = 'dlg-back search-back'
  wrap.innerHTML = '<div class="dlg search" role="dialog" aria-modal="true" aria-label="Search"><input type="text" class="dlg-in" placeholder="Search sections, terms and commands" aria-label="Search" autocomplete="off" spellcheck="false"><div class="sres" role="listbox"></div><div class="tiny muted">Enter opens the first result · Esc closes</div></div>'
  document.body.appendChild(wrap)
  const input = wrap.querySelector('input')
  const res = wrap.querySelector('.sres')
  let hits = []
  const run = () => {
    const q = input.value.trim().toLowerCase()
    const words = q.split(/\s+/).filter(Boolean)
    hits = !words.length ? [] : searchIndex().map((x) => {
      const t = x.title.toLowerCase(); const b = x.text.toLowerCase()
      if (!words.every((w) => t.includes(w) || b.includes(w))) return null
      return { x, score: words.filter((w) => t.includes(w)).length * 3 + (x.kind === 'Section' ? 1 : 0) }
    }).filter(Boolean).sort((a, b) => b.score - a.score).slice(0, 12).map((r) => r.x)
    res.innerHTML = hits.map((x, i) => `<button class="sr" data-sr="${i}"><span class="tiny muted">${x.kind}</span> ${h(x.title)}${x.kind === 'Term' ? `<span class="tiny muted"> — ${h(x.text)}</span>` : ''}</button>`).join('') || (words.length ? '<p class="small muted">Nothing found.</p>' : '')
  }
  const go = (x) => {
    close()
    if (!x) return
    if (x.url && !x.skill) { window.open(x.url, '_blank', 'noopener'); return }
    LESSON.gotoSec = x.sec || ''
    location.hash = skillURL(x.skill, x.level, x.sec ? 'learn' : '').slice(1)
    if (x.sec) setTimeout(() => gotoSection(x.sec), 50)
  }
  const close = () => { wrap.remove(); document.removeEventListener('keydown', key, true) }
  const key = (e) => {
    if (e.key === 'Escape') { e.preventDefault(); close() }
    if (e.key === 'Enter') { e.preventDefault(); go(hits[0]) }
  }
  input.addEventListener('input', run)
  wrap.addEventListener('click', (e) => { if (e.target === wrap) close(); const b = e.target.closest('[data-sr]'); if (b) go(hits[+b.dataset.sr]) })
  document.addEventListener('keydown', key, true)
  input.focus()
}

// ---------------------------------------------------------------- moving around

function gotoSection (id) {
  const el = document.getElementById('sec-' + id)
  if (!el) return false
  el.scrollIntoView({ behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth', block: 'start' })
  el.classList.add('flash')
  setTimeout(() => el.classList.remove('flash'), 1200)
  return true
}

// sectionDone tells the engine a section's activity was done.
function sectionDone (skill, level, sec) {
  const ls = S.view?.lessons?.[lessonKey(skill, level)]
  if (ls?.sections?.[sec]?.done) return
  act({ do: 'section', skill, level, id: sec, kind: 'done' })
}

// The section on screen is the one the lesson resumes at.
let lessonObs = null
function afterLesson () {
  if (lessonObs) { lessonObs.disconnect(); lessonObs = null }
  const secs = [...document.querySelectorAll('.lsec[data-sec]')]
  if (!secs.length) return
  const first = secs[0]
  const key = lessonKey(first.dataset.skill, first.dataset.level)
  // Resume at the last section the first time the lesson is drawn in this visit.
  if (!LESSON.resumed[key]) {
    LESSON.resumed[key] = true
    const want = LESSON.gotoSec || S.view?.lessons?.[key]?.last
    LESSON.gotoSec = ''
    if (want && want !== secs[0].dataset.sec) setTimeout(() => gotoSection(want), 30)
  }
  lessonObs = new IntersectionObserver((entries) => {
    for (const e of entries) {
      if (!e.isIntersecting) continue
      const sec = e.target.dataset.sec
      if (LESSON.seenView[key] === sec) continue
      LESSON.seenView[key] = sec
      clearTimeout(afterLesson.t)
      afterLesson.t = setTimeout(() => act({ do: 'section', skill: e.target.dataset.skill, level: e.target.dataset.level, id: sec, kind: 'view' }), 1200)
    }
  }, { rootMargin: '-20% 0px -60% 0px' })
  for (const s of secs) lessonObs.observe(s)
  // A solution being watched keeps playing across a redraw only by starting again.
  for (const id of Object.keys(LESSON.watch)) if (LESSON.watch[id] && document.getElementById('watch-' + id) && !document.getElementById('watch-' + id).textContent) watchPlay(id, LESSON.watch[id])
}

// A command typed in the terminal that matches a lesson step marks the step (and its
// section) as done.
Term.onLine((line) => {
  const norm = (x) => String(x).replace(/\s+/g, ' ').trim()
  const l = norm(line)
  for (const [k, st] of Object.entries(S.steps || {})) {
    if (LESSON.ran[k]) continue
    if (st.list.some((c) => norm(c) === l || (norm(c).length > 12 && l.startsWith(norm(c).slice(0, Math.min(40, norm(c).length)))))) {
      LESSON.ran[k] = true
      sectionDone(st.ctx.s.id, st.ctx.level, st.ctx.sec)
      render()
    }
  }
})

// The terminal Ctrl+` and pastes ask for when none is open: one on the control plane.
Term.want(() => {
  const v = S.view
  const cp = (v?.nodes || []).find((n) => n.role === 'control-plane')
  if (cp && v?.stack?.id) Term.open(v.stack.id, cp.nodeId, cp.host)
})

document.addEventListener('click', async (ev) => {
  const el = ev.target.closest('[data-layout], [data-lfs], [data-search], [data-goto-sec], [data-lnote], [data-lskip], [data-lunskip], [data-ldone], [data-kbh], [data-kbh-all], [data-paste], [data-run], [data-copy], [data-lpredict], [data-lquiz], [data-al], [data-cover], [data-hunt-show], [data-ex-start], [data-watch], [data-drill-set], [data-goto-after]')
  if (!el) return
  const d = el.dataset
  const secEl = el.closest('.lsec')
  const skill = secEl?.dataset.skill; const level = secEl?.dataset.level
  if (d.gotoAfter) { LESSON.gotoSec = d.gotoAfter; LESSON.resumed = {}; return }
  ev.preventDefault()
  ev.stopPropagation()
  if (d.layout) {
    LESSON.layout = d.layout
    try { localStorage.setItem('cc-layout', d.layout) } catch { /* */ }
    if (d.layout === 'do') { Term.setMode('side'); if (!Term.any()) Term.toggle() }
    render(); return
  }
  if (d.lfs) {
    const i = Math.max(0, Math.min(FS_STEPS.length - 1, FS_STEPS.indexOf(LESSON.fs) + +d.lfs))
    LESSON.fs = FS_STEPS[i] || 16
    try { localStorage.setItem('cc-lesson-fs', LESSON.fs) } catch { /* */ }
    render(); return
  }
  if (d.search !== undefined) { openSearch(); return }
  if (d.gotoSec) { gotoSection(d.gotoSec); return }
  if (d.lnote) {
    const cur = S.view?.lessons?.[lessonKey(skill, level)]?.sections?.[d.lnote]?.note || ''
    const note = await ask({ title: 'A note on this section', body: cur ? `Now: ${cur}` : 'It is kept with your progress and shown here, and with the cards of this level.', ok: 'Save', input: { placeholder: 'For example: --dry-run=server, not client' } })
    if (note !== null) await act({ do: 'section', skill, level, id: d.lnote, kind: 'note', text: note })
    return
  }
  if (d.lskip) {
    const why = await ask({ title: 'Skip this section?', body: 'Exercises are never required. A short reason helps you later: it shows here.', ok: 'Skip', input: { placeholder: 'For example: I do this at work every day' } })
    if (why !== null) await act({ do: 'section', skill, level, id: d.lskip, kind: 'skip', text: why || 'skipped' })
    return
  }
  if (d.lunskip) { await act({ do: 'section', skill, level, id: d.lunskip, kind: 'unskip' }); return }
  if (d.ldone) { await act({ do: 'section', skill, level, id: d.ldone, kind: 'done' }); return }
  if (d.kbh) { S.kbhShown = S.kbhShown || {}; S.kbhShown[d.kbh] = !S.kbhShown[d.kbh]; render(); return }
  if (d.kbhAll) { S.kbhShown = S.kbhShown || {}; for (const b of document.querySelectorAll('[data-kbh]')) S.kbhShown[b.dataset.kbh] = true; render(); return }
  if (d.paste || d.run) {
    const st = S.steps?.[d.paste || d.run]
    if (!st) return
    if (!Term.paste(st.list.join('\n'), !!d.run)) toast('Open a terminal first: Ctrl+`')
    if (d.run) { LESSON.ran[d.run] = true; sectionDone(st.ctx.s.id, st.ctx.level, st.ctx.sec); render() }
    return
  }
  if (d.copy) {
    const st = S.steps?.[d.copy]
    try { await navigator.clipboard.writeText(st.list.join('\n')); toast('Copied.') } catch { toast('The browser did not allow copying here.') }
    return
  }
  if (d.lpredict) { LESSON.predicted[d.lpredict] = +d.opt; sectionDone(skill, level, d.sec); render(); return }
  if (d.lquiz) { LESSON.quiz[d.lquiz + '#' + d.q] = +d.opt; sectionDone(skill, level, d.sec); render(); return }
  if (d.al) {
    const k = d.al; const n = +d.n
    if (LESSON.covered[k] && !LESSON.revealed[k + ':' + n]) LESSON.revealed[k + ':' + n] = true
    LESSON.note[k] = LESSON.note[k] === n ? 0 : n
    render(); return
  }
  if (d.cover) {
    LESSON.covered[d.cover] = !LESSON.covered[d.cover]
    if (LESSON.covered[d.cover]) { for (const r of Object.keys(LESSON.revealed)) if (r.startsWith(d.cover + ':')) delete LESSON.revealed[r] } else sectionDone(skill, level, d.sec)
    render(); return
  }
  if (d.huntShow) { LESSON.hunts[d.huntShow + '#' + d.i] = { shown: true }; render(); return }
  if (d.exStart) {
    const r = await act({ do: 'ex-start', id: d.exStart })
    if (r && Term.available() && !Term.any()) Term.want && Term.toggle()
    return
  }
  if (d.watch) {
    const x = S.view?.ex?.id === d.watch ? S.view.ex : S.view?.lab?.id === d.watch ? S.view.lab : null
    const lines = x?.view?.solution?.imperative || []
    LESSON.watch[d.watch] = LESSON.watch[d.watch] ? null : lines
    render()
    if (LESSON.watch[d.watch]) watchPlay(d.watch, lines)
    return
  }
  if (d.drillSet) {
    const area = d.drillSet === 'area' ? document.getElementById('drill-area')?.value : ''
    const r = await act({ do: 'drill-set', mode: d.drillSet, text: area })
    if (r && S.route.page !== 'drills') location.hash = '/drills'
  }
}, true)

document.addEventListener('submit', (ev) => {
  const f = ev.target.closest('[data-hunt]')
  if (!f) return
  ev.preventDefault()
  ev.stopPropagation()
  const k = f.dataset.hunt; const i = +f.dataset.i
  const [, sid, lv, si, bi] = k.split('|')
  const b = S.idx.skills[sid]?.levels?.[lv]?.lesson?.[+si]?.blocks?.[+bi]
  const it = b?.items?.[i]
  if (!it) return
  const got = normURL(f.querySelector('input').value)
  const ok = it.accept.some((u) => normURL(u) === got)
  LESSON.hunts[k + '#' + i] = ok ? { ok: true } : { tried: true }
  if (ok) sectionDone(sid, lv, f.dataset.sec)
  render()
}, true)

document.addEventListener('keydown', (ev) => {
  const typing = ev.target.closest?.('input, textarea, select, .xterm, [contenteditable]')
  if ((ev.ctrlKey || ev.metaKey) && (ev.key === 'k' || ev.key === 'K') && !ev.altKey) { ev.preventDefault(); openSearch(); return }
  if (typing || ev.ctrlKey || ev.metaKey || ev.altKey) return
  const secs = [...document.querySelectorAll('.lsec[data-sec]')]
  if (!secs.length || (ev.key !== 'j' && ev.key !== 'k')) return
  const top = secs.findIndex((s) => s.getBoundingClientRect().top > 90)
  const cur = top < 0 ? secs.length - 1 : Math.max(0, top - 1)
  const next = ev.key === 'j' ? Math.min(secs.length - 1, cur + 1) : Math.max(0, cur - (secs[cur].getBoundingClientRect().top < 60 ? 0 : 1))
  ev.preventDefault()
  gotoSection(secs[next === cur && ev.key === 'j' ? Math.min(secs.length - 1, cur + 1) : next].dataset.sec)
})
