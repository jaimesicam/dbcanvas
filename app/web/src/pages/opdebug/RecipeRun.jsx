import { useEffect, useState } from 'react'
import { Badge, Button } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { Time } from '../../lib/time.js'
import { leftOf, patchRun, placePlan, readRun, runOf, setRun, verdictOf } from '../../lib/opdDo.js'
import { plural } from '../../lib/opdShell.js'
import { DoDialog, passTime } from './DoMenu.jsx'
import { Busy, H, Panel, Say, useAlive, useNow } from './doParts.jsx'
import { Expected } from './RecipesTab.jsx'

// RecipeRun follows a recipe that was started: what came of its markers and its trigger, read as it
// comes, beside what to expect. Props: { ctx, run }. startRecipe(ctx, recipe) begins one.

const attached = (s) => s?.status === 'running' || s?.status === 'stopped'
// A snapshot attaches for the moment it takes and leaves again by itself.
const needsDebugger = (r) => r.level !== 'watch' || r.markers.length > 0
const EVERY = 3000

// startRecipe sets a recipe's markers. Its trigger is asked for afterwards, on the page.
export async function startRecipe(ctx, recipe) {
  const plan = placePlan(recipe, ctx.state)
  const at = Date.now()
  setRun(ctx.src, { recipe, at, back: plan.back, phase: 'placing' })
  try {
    if (plan.level) await ctx.call('level', { level: plan.level }) // attaches, with the markers of that level only
    else if (needsDebugger(recipe) && !attached(ctx.state)) await ctx.call('attach')
    if (Object.keys(plan.groups).length) await ctx.call('groups', { groups: { ...ctx.state?.groups, ...plan.groups } })
    if (plan.set.length) await ctx.call('markers', { set: plan.set })
    patchRun(ctx.src, { phase: 'on', asking: recipe.trigger?.action ? 'run' : '' })
  } catch (e) { patchRun(ctx.src, { phase: 'on', err: e.message }); return }
  if (recipe.snapshot && !recipe.trigger?.action) await snap(ctx)
}

async function snap(ctx) {
  patchRun(ctx.src, { snapping: true, snapErr: '' })
  try {
    const s = await ctx.call('snapshot')
    const id = s?.id || s?.snapshot?.id
    patchRun(ctx.src, { snapping: false, snapshot: { id, at: s?.at || Date.now(), verdict: s?.verdict || s?.snapshot?.verdict || '' } })
  } catch (e) { patchRun(ctx.src, { snapping: false, snapErr: e.message }) }
}

// endRecipe takes a run's markers off and puts back what it changed.
export async function endRecipe(ctx, run) {
  const s = ctx.state
  const ids = leftOf(run, s).map((m) => m.id)
  if (ids.length) await ctx.call('unmark', { ids })
  const mine = run.back?.markers || []
  if (mine.length) await ctx.call('markers', { set: mine.map(({ verified, message, hits, atLine, atFile, ...m }) => m) }) // eslint-disable-line no-unused-vars
  if (Object.keys(run.back?.groups || {}).length) await ctx.call('groups', { groups: { ...s?.groups, ...run.back.groups } })
  if (s?.status === 'stopped') await ctx.call('continue')
  if (run.back?.level && s?.level === run.recipe.level) await ctx.call('level', { level: run.back.level })
}

export default function RecipeRun({ ctx, run }) {
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const alive = useAlive()
  const now = useNow(!run.over, 1000)
  const got = readRun(run, { passes: ctx.passes, state: run.over ? null : ctx.state, errors: ctx.errors, loops: ctx.loops, now })
  // What came of it, as the server reads it against the question. An undo is not part of the answer.
  const [verdict, setVerdict] = useState(null)
  const until = run.undoneAt || run.until || 0
  const { id } = run.recipe
  useEffect(() => {
    let on = true
    const read = () => ctx.api.recipeOutcome(id, run.at, until).then((r) => { if (on) setVerdict(verdictOf(r)) }).catch(() => { /* the passes below still tell */ })
    if (run.phase === 'placing') { setVerdict(null); return undefined }
    read()
    const t = until ? null : setInterval(read, EVERY)
    return () => { on = false; clearInterval(t) }
  }, [ctx.src, id, run.at, run.phase, until]) // eslint-disable-line react-hooks/exhaustive-deps
  // Its outcome is told on the panel, which is still there after a stop has moved the page to Step.
  const asks = run.asking === 'undo' ? run.undo : run.asking ? run.recipe.trigger : null
  const end = async () => {
    setBusy(true); setErr('')
    try { if (needsDebugger(run.recipe)) await endRecipe(ctx, run); patchRun(ctx.src, { over: Date.now(), until: Date.now(), asking: false }) } catch (e) { if (alive.current) setErr(e.message) }
    if (alive.current) setBusy(false)
  }
  return (
    <>
      <RunView run={run} got={got} verdict={verdict} state={ctx.state} now={now} busy={busy} err={err} driving={ctx.driving !== false}
        onTrigger={() => patchRun(ctx.src, { asking: 'run' })} onUndo={() => patchRun(ctx.src, { asking: 'undo' })} onSnapshot={() => snap(ctx)} onEnd={end} onClose={() => setRun(ctx.src, null)} onAgain={() => startRecipe(ctx, run.recipe)}
        onPass={(id) => ctx.openPass?.(id)} onStop={(n) => ctx.openStop?.(n)} onOpenSnapshot={(id) => ctx.openSnapshot?.(id)} />
      {asks?.action && (
        <DoDialog key={run.asking} ctx={ctx} action={asks.action} args={asks.args} title={run.asking === 'undo' ? 'Undo the trigger' : `Trigger: ${asks.label || asks.says || run.recipe.title}`}
          onRan={(r) => patchRun(ctx.src, run.asking === 'undo' ? { asking: false, undone: r.says, undoneAt: r.at, undo: null } : { asking: false, undone: '', undoneAt: 0, triggeredAt: r.at, triggered: r.says, undo: r.undo })} onClose={() => { if (runOf(ctx.src)) patchRun(ctx.src, { asking: false }) }} />
      )}
    </>
  )
}

const since = (ms) => { const s = Math.max(0, Math.round(ms / 1000)); return s >= 60 ? `${Math.floor(s / 60)} min ${s % 60} s` : `${s} s` }
const SHOWN = 8

export function RunView({ run, got, verdict, state, now, busy, err, driving, onTrigger, onUndo, onSnapshot, onEnd, onClose, onAgain, onPass, onStop, onOpenSnapshot }) {
  const [all, setAll] = useState(false)
  const r = run.recipe
  const mine = leftOf(run, state)
  const placed = mine.filter((m) => m.verified).length
  const live = !run.over
  const placing = run.phase === 'placing'
  const rows = all ? got.passes : got.passes.slice(0, SHOWN)
  const marks = needsDebugger(r)
  return (
    <Panel label={`Running: ${r.title}`} title={r.title} className={live ? 'border-primary' : ''} sub={live ? `Running for ${since(now - run.at)}. It goes on while you look at another tab.` : <>Stopped at <Time at={run.over} format="time" />{marks ? '. Its markers are off.' : '.'}</>}
      action={live ? <>
        {r.trigger?.action && <Button size="sm" variant="outline" disabled={placing} onClick={onTrigger}>{run.triggeredAt ? 'Trigger it again…' : 'Trigger it…'}</Button>}
        {r.snapshot && <Button size="sm" variant="outline" disabled={placing || run.snapping || !driving} why={driving ? 'A moment' : 'Take over first'} onClick={onSnapshot}>{run.snapshot ? 'Another snapshot' : 'Take a snapshot'}</Button>}
        <Button size="sm" disabled={busy || placing || (marks && !driving)} why={!driving ? 'Take over the session first' : 'A moment'} onClick={onEnd}>{busy ? 'Cleaning up…' : marks ? 'Stop and clean up its markers' : 'Stop following'}</Button>
      </> : <>
        <Button size="sm" variant="outline" disabled={marks && !driving} why="Take over the session first" onClick={onAgain}>Run it again</Button>
        <Button size="sm" variant="ghost" onClick={onClose}>Close</Button>
      </>}>
      <div className="grid items-start gap-4 min-[1100px]:grid-cols-[3fr_2fr]">
        <div className="min-w-0 space-y-3">
          {placing ? <Busy>Setting its markers…</Busy> : (
            <ul className="space-y-1.5" aria-label="How far it is">
              {run.err ? <li><Say tone="danger">{`It could not be set up: ${run.err}`}</Say></li>
                : live && marks && r.markers.length > 0 && <li><Say tone={placed === mine.length && placed ? 'ok' : 'warn'}>{placed || mine.length ? `${placed} of ${plural(mine.length, 'marker')} in place, reached ${plural(got.hits, 'time')}.` : 'None of its markers is in the session any more.'}</Say></li>}
              {r.trigger && <li>{run.triggeredAt ? <Say tone="ok"><Time at={run.triggeredAt} format="time" />{` ${run.triggered || r.trigger.says}`}{run.undo?.says && <span className="block text-muted">{`To undo it: ${run.undo.says}`}</span>}{run.undo?.action && <button type="button" className="text-primary hover:underline" onClick={onUndo}>Undo it…</button>}</Say>
                : live && <Say tone="info">{r.trigger.action ? 'Its trigger has not been run. The passes below came by themselves.' : r.trigger.says}</Say>}</li>}
              {run.undoneAt > 0 && <li><Say tone="ok"><Time at={run.undoneAt} format="time" />{` Undone: ${run.undone}`}</Say></li>}
              {run.snapping && <li><Busy>Taking a snapshot…</Busy></li>}
              {run.snapErr && <li><Say tone="danger">{`No snapshot: ${run.snapErr}`}</Say></li>}
              {run.snapshot && !run.snapping && <li><Say tone="ok">{`Snapshot: ${run.snapshot.verdict || 'taken'}`} {run.snapshot.id && <button type="button" className="text-primary hover:underline" onClick={() => onOpenSnapshot(run.snapshot.id)}>Open the snapshot</button>}</Say></li>}
            </ul>
          )}
          {err && <Say tone="danger">{`Not cleaned up: ${err}`}</Say>}
          {!placing && (
            <section className="space-y-2 rounded-lg border bg-surface2/50 p-3" aria-live="polite" aria-label="What came of it">
              <div className="flex flex-wrap items-center gap-2 text-sm font-semibold text-fg">
                <Say tone={got.tone} role="status" className="!text-sm">{got.title}</Say>
                {got.stop > 0 && <Button size="sm" onClick={() => onStop(got.stop)}>Open the stop</Button>}
              </div>
              {verdict && got.passes.length + (run.snapshot ? 1 : 0) > 0 && <Verdict v={verdict} onPass={onPass} />}
              {got.text && <p className="text-xs text-muted">{got.text}</p>}
              {got.lines.map((l) => <Say key={l.text} tone={l.tone} role="note">{l.text}{l.pass && <> <button type="button" className="text-primary hover:underline" onClick={() => onPass(l.pass)}>Open the pass</button></>}</Say>)}
            </section>
          )}
          {rows.length > 0 && (
            <section className="space-y-1.5">
              <H>The passes that came</H>
              <ul className="divide-y rounded-lg border">
                {rows.map((p) => (
                  <li key={p.id}>
                    <button type="button" onClick={() => onPass(p.id)} aria-label={`Open the pass over ${p.object}: ${p.err || p.did}`} className="grid w-full grid-cols-[64px_minmax(0,1fr)_auto] items-start gap-2 px-2.5 py-1.5 text-left text-xs hover:bg-surface2">
                      <Time at={p.start} format="time" className="font-mono text-[11px] leading-4 text-muted" />
                      <span className="min-w-0"><span className="block break-words text-fg">{p.err || p.did || 'Running'}</span><span className="block truncate text-[11px] text-muted">{[p.object, p.why?.text, p.fold > 1 && `${p.fold} like it`].filter(Boolean).join(' · ')}</span></span>
                      <span className="flex items-center gap-1.5 font-mono text-[11px] text-muted">{p.class === 'errors' ? <Badge tone="danger">error</Badge> : p.class === 'changes' ? <Badge tone="success">change</Badge> : null}{passTime(p.durMs)}</span>
                    </button>
                  </li>
                ))}
              </ul>
              {got.passes.length > SHOWN && <button type="button" aria-expanded={all} className="text-xs text-primary hover:underline" onClick={() => setAll(!all)}>{all ? 'Show fewer' : `Show all ${got.passes.length}`}</button>}
            </section>
          )}
        </div>
        <Expected r={r} />
      </div>
    </Panel>
  )
}

// Verdict is the answer to the recipe's question as far as it can be read, and what it is read from.
function Verdict({ v, onPass }) {
  return (
    <div className="space-y-1.5" aria-label="The answer so far" role="group">
      <Say tone={v.tone} role="note" className="!text-[13px]">{v.says}</Say>
      {v.rows.length > 0 && (
        <details className="text-xs"><summary className="cursor-pointer text-muted hover:text-fg">{`Read from ${plural(v.rows.length, 'thing')} that happened`}</summary>
          <ul className="mt-1.5 space-y-1">{v.rows.map((r, i) => <li key={i}><Say tone={r.tone} role="note">{r.text}{r.pass && <> <button type="button" className="text-primary hover:underline" onClick={() => onPass(r.pass)}>Open the pass</button></>}</Say></li>)}</ul>
        </details>
      )}
    </div>
  )
}
