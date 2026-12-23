import { useEffect, useMemo, useRef, useState } from 'react'
import { Badge, Button, EmptyState } from '../../components/ui.jsx'
import { Icon } from '../../components/Icons.jsx'
import { KIND_MARK, KIND_WORD, byLevel, levelText, markerText, recipeBlocked, recipesOf, shortFunc, takeRecipe, useAsked, useRun, yamlOf } from '../../lib/opdDo.js'
import { Busy, H, Panel, Say, Window, Code, saveText, useAlive } from './doParts.jsx'
import RecipeRun, { startRecipe } from './RecipeRun.jsx'

// RecipesTab: start from a question. A recipe sets the markers, makes it happen and says what to
// expect. One that runs is followed above the list, and goes on while another tab is open.
// Props: { ctx }. Another tab opens a recipe here with askRecipe(id) of lib/opdDo.js, then setTab.
export default function RecipesTab({ ctx }) {
  const [data, setData] = useState(null)
  const [err, setErr] = useState('')
  const [pick, setPick] = useState('')
  const [sets, setSets] = useState(false)
  const src = ctx?.src
  const run = useRun(src)
  const asked = useAsked()
  const alive = useAlive()
  const operator = `${src} ${ctx?.target?.level} ${ctx?.target?.operatorVer}`
  const load = () => {
    setErr('')
    ctx.api.recipes().then((d) => { if (alive.current) setData({ operator, recipes: recipesOf(d) }) }).catch((e) => { if (alive.current) setErr(e.message) })
  }
  useEffect(() => { if (src) load() }, [operator]) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { if (asked) setPick(takeRecipe()) }, [asked])
  if (!src) return null
  const recipes = data?.operator === operator ? data.recipes : null
  return (
    <div className="space-y-3">
      {run && <RecipeRun ctx={ctx} run={run} />}
      <RecipesView recipes={recipes} err={err} pick={pick} onPick={setPick} ctx={ctx} live={!!run && !run.over} onRetry={load}
        onRun={(r) => startRecipe(ctx, r)} onSets={() => setSets(true)} />
      {sets && <MarkerSets ctx={ctx} onClose={() => setSets(false)} />}
    </div>
  )
}

export function RecipesView({ recipes, err, pick, onPick, ctx, live, onRetry, onRun, onSets }) {
  const box = useRef(null)
  const groups = useMemo(() => byLevel(recipes || []), [recipes])
  const flat = groups.flatMap((g) => g.rows)
  const r = flat.find((x) => x.id === pick) || flat[0]
  const walk = (e) => {
    const step = { ArrowDown: 1, ArrowUp: -1 }[e.key]
    if (!step || !flat.length) return
    e.preventDefault()
    const next = flat[(flat.indexOf(r) + step + flat.length) % flat.length]
    onPick(next.id)
    box.current?.querySelector(`[data-recipe="${CSS.escape(next.id)}"]`)?.focus()
  }
  const step = ctx.target?.level !== 'watch'
  return (
    <div className="grid items-start gap-3 min-[1100px]:grid-cols-[minmax(300px,2fr)_3fr]">
      <Panel title="Start from a question" sub="A recipe sets the markers, makes it happen and says what to expect." body="p-2"
        action={step && <Button size="sm" variant="outline" onClick={onSets} title="Save the markers of this session to a file, or load them from one">Marker sets…</Button>}>
        {err ? <div className="space-y-2 p-2"><Say tone="danger">{err}</Say><Button size="sm" variant="outline" onClick={onRetry}>Try again</Button></div>
          : !recipes ? <div className="p-2"><Busy>Reading the recipes…</Busy></div>
            : !flat.length ? <EmptyState icon={<Icon.Flask size={18} />} title="No recipes for this operator" text="There are recipes for the four Percona operators. This one can be watched on the Passes tab." />
              : (
                <div ref={box} onKeyDown={walk}>
                  {groups.map((g) => (
                    <div key={g.id} role="group" aria-label={g.label} className="mb-2">
                      <div className="px-2 pb-1 pt-1.5"><span className="text-xs font-semibold text-fg">{g.label}</span><span className="block text-[11px] text-muted">{g.does}</span></div>
                      {g.rows.map((x) => {
                        const on = x === r
                        return (
                          <button key={x.id} type="button" data-recipe={x.id} aria-pressed={on} tabIndex={on ? 0 : -1} onClick={() => onPick(x.id)}
                            className={`flex w-full items-start justify-between gap-2 rounded-lg px-2 py-1.5 text-left text-[13px] ${on ? 'bg-primary/10 font-medium text-fg' : 'text-fg hover:bg-surface2'}`}>
                            <span className="min-w-0">{x.title}</span>
                            <span className="shrink-0 pt-0.5 text-[11px] font-normal text-muted">{x.can ? levelText(x) : 'not here'}</span>
                          </button>
                        )
                      })}
                    </div>
                  ))}
                </div>
              )}
      </Panel>
      {r && <RecipeDetail r={r} ctx={ctx} live={live} onRun={onRun} />}
    </div>
  )
}

export function RecipeDetail({ r, ctx, live, onRun }) {
  const driver = ctx.state?.viewers?.find((v) => v.id === ctx.state.driver)?.name
  const no = recipeBlocked(r, { level: ctx.target?.level, driving: ctx.driving !== false, driver })
  const why = live ? 'Another recipe is running. Stop it first.' : no
  const makes = ctx.target?.level === 'watch' && ctx.target.canMake
  return (
    <Panel title={r.title} sub={r.says}
      action={<><Badge tone={r.level === 'step' ? 'warning' : 'muted'}>{levelText(r)}</Badge><Button size="sm" disabled={!!why} why={why} onClick={() => onRun(r)}><Icon.Play size={12} />Run</Button></>}>
      <div className="space-y-4">
        {no && <Say tone="warn">{no}{r.can && !makes && ctx.driving === false && <> <button type="button" className="text-primary hover:underline" onClick={() => ctx.send('take')}>Take over</button></>}</Say>}
        <section className="space-y-1.5">
          <H>What it does</H>
          <ol className="list-decimal space-y-1.5 pl-4 text-xs text-fg">
            <li>
              {r.markers.length ? `Sets ${r.markers.length === 1 ? 'one marker' : `${r.markers.length} markers`}${Object.keys(r.groups).length ? `, and records ${groupWords(r.groups)}` : ''}.`
                : Object.keys(r.groups).length ? `Records ${groupWords(r.groups)}.` : 'Sets no markers: it reads what the operator reports.'}
              {r.markers.length > 0 && <ul className="mt-1.5 space-y-1">{r.markers.map((m, i) => <MarkerLine key={m.id || i} m={m} onOpen={m.file && ctx.goto ? () => ctx.goto({ file: m.file, line: m.line, func: m.func }) : null} />)}</ul>}
            </li>
            {r.trigger && <li>{r.trigger.action ? `Then asks before it does this: ${r.trigger.says || r.trigger.action}` : r.trigger.says}</li>}
            {r.snapshot && <li>Takes a snapshot: one pause of under a second in which every goroutine, a task of the operator, is read.</li>}
            <li>{`Follows the passes that come, until you stop it.${r.markers.length ? ' Then its markers are taken off again.' : ''}`}</li>
          </ol>
        </section>
        <Expected r={r} />
        {(r.versions || r.checked) && <p className="text-[11px] text-muted">{[r.versions && `Made for ${r.versions}.`, r.checked && `Its functions were found in the running operator of ${r.checked}.`].filter(Boolean).join(' ')}</p>}
      </div>
    </Panel>
  )
}

const GROUPS = { api: 'its writes to Kubernetes', reads: 'its reads from Kubernetes', db: 'its calls to the database', exec: 'the commands it runs in pods', step: 'the steps of each pass' }
const groupWords = (groups) => { const w = Object.entries(groups).filter(([, on]) => on).map(([g]) => GROUPS[g] || g); return w.length > 1 ? `${w.slice(0, -1).join(', ')} and ${w.at(-1)}` : w[0] || '' }

function MarkerLine({ m, onOpen }) {
  const where = m.func ? shortFunc(m.func) : `${m.file}:${m.line}`
  return (
    <li className="flex items-start gap-2 rounded-lg border px-2 py-1.5">
      <span className="flex shrink-0 items-center gap-1 text-[11px] text-muted"><span aria-hidden="true" className={m.kind === 'trace' ? 'text-primary' : 'text-danger'}>{KIND_MARK[m.kind] || '●'}</span>{KIND_WORD[m.kind] || m.kind}</span>
      <span className="min-w-0 flex-1">
        <span className="block break-words">{markerText(m)}</span>
        {m.exprs?.length > 0 && <span className="block break-words text-[11px] text-muted">reads <code className="font-mono">{m.exprs.join(', ')}</code></span>}
        {m.verified === false && m.message && <span className="block text-[11px] text-warning">{`Cannot be placed: ${m.message}`}</span>}
      </span>
      {onOpen && <button type="button" className="shrink-0 text-[11px] text-primary hover:underline" onClick={onOpen} aria-label={`Open the code of ${where}`}>Open the code</button>}
    </li>
  )
}

export function Expected({ r }) {
  if (!r.expect.length && !r.unusual.length) return null
  const part = (title, rows, I, cls) => rows.length > 0 && (
    <section className="min-w-0 space-y-1.5"><H>{title}</H><ul className="space-y-1 text-xs text-fg">{rows.map((x) => <li key={x} className="flex items-start gap-1.5"><I size={13} aria-hidden="true" className={`mt-0.5 shrink-0 ${cls}`} /><span className="min-w-0">{x}</span></li>)}</ul></section>
  )
  return <div className="grid gap-4 min-[1300px]:grid-cols-2">{part('What to expect', r.expect, Icon.Check, 'text-success')}{part('What would be unusual', r.unusual, Icon.StatusWarn, 'text-warning')}</div>
}

// ---------------------------------------------------------------- marker sets

// MarkerSets saves the markers of the session as YAML and loads them again, here or elsewhere.
export function MarkerSets({ ctx, onClose, start = 'save' }) {
  const [tab, setTab] = useState(start)
  const [yaml, setYaml] = useState(null)
  const [text, setText] = useState('')
  const [err, setErr] = useState('')
  const [said, setSaid] = useState(null)
  const [busy, setBusy] = useState(false)
  const file = useRef(null)
  const alive = useAlive()
  const n = (ctx.state?.markers || []).length
  useEffect(() => {
    if (tab !== 'save' || !n) return
    setYaml(null); setErr('')
    ctx.api.exportMarkers().then((y) => { if (alive.current) setYaml(yamlOf(y)) }).catch((e) => { if (alive.current) setErr(e.message) })
  }, [tab, n]) // eslint-disable-line react-hooks/exhaustive-deps
  const load = async () => {
    setBusy(true); setErr(''); setSaid(null)
    try { const r = await ctx.api.importMarkers(text); if (alive.current) setSaid(importSays(r)) } catch (e) { if (alive.current) setErr(e.message) }
    if (alive.current) setBusy(false)
  }
  const name = `markers-${ctx.target?.operator || 'operator'}-${ctx.target?.operatorVer || ''}.yaml`.replace('-.', '.')
  const tabs = [['save', 'Save these markers'], ['load', 'Load a set']]
  return (
    <Window title="Marker sets" sub="Markers as a YAML file, for another cluster, another day or a colleague. A set names the operator and the versions it is for." onClose={onClose}>
      <div role="group" aria-label="What to do" className="mb-3 inline-flex rounded-lg border p-0.5 text-xs">
        {tabs.map(([id, l]) => <button key={id} type="button" aria-pressed={tab === id} onClick={() => { setTab(id); setErr(''); setSaid(null) }} className={`rounded-md px-2.5 py-1 ${tab === id ? 'bg-primary font-semibold text-primary-fg' : 'text-muted hover:text-fg'}`}>{l}</button>)}
      </div>
      {tab === 'save' ? (
        <div className="space-y-3">
          {!n ? <p className="text-xs text-muted">No markers are set. Set some on the Step tab, or run a recipe.</p> : err ? <Say tone="danger">{err}</Say> : yaml === null ? <Busy>Reading the markers…</Busy> : <Code text={yaml} label="the marker set" />}
          {n > 0 && yaml && <div className="flex justify-end"><Button size="sm" onClick={() => saveText(name, yaml, 'application/yaml')}>Download</Button></div>}
        </div>
      ) : (
        <form className="space-y-3" onSubmit={(e) => { e.preventDefault(); if (text.trim()) load() }}>
          <label className="block space-y-1 text-xs"><span className="font-medium text-muted">Paste a set, or open its file</span>
            <textarea rows={11} spellCheck={false} value={text} onChange={(e) => { setText(e.target.value); setSaid(null); setErr('') }} className="ui-input ui-field w-full rounded-lg border bg-bg font-mono text-[11px] text-fg outline-none focus:border-primary focus:ring-2 focus:ring-primary/30" /></label>
          <p className="text-xs text-muted">They are added to the markers that are set now. A place that has one takes the set’s.</p>
          {ctx.driving === false && <Say tone="warn">Somebody else drives this session. Take over to load markers.</Say>}
          {err && <Say tone="danger">{`Not loaded: ${err}`}</Say>}
          {said && <Say tone={said.tone} role="status">{said.text}</Say>}
          <div className="flex justify-end gap-2">
            <input ref={file} type="file" accept=".yaml,.yml,.txt" className="hidden" aria-label="The file of a marker set" onChange={async (e) => { const f = e.target.files?.[0]; e.target.value = ''; if (f) { setText(await f.text()); setSaid(null); setErr('') } }} />
            <Button type="button" size="sm" variant="outline" onClick={() => file.current?.click()}><Icon.Folder size={13} />Open a file</Button>
            <Button type="submit" size="sm" disabled={!text.trim() || busy || ctx.driving === false} why={ctx.driving === false ? 'Take over first' : 'Paste a set first'}>{busy ? 'Loading…' : 'Load'}</Button>
          </div>
        </form>
      )}
    </Window>
  )
}

const count = (v) => (Array.isArray(v) ? v.length : Number(v) || 0)
export function importSays(r) {
  const n = count(r?.added ?? r?.set ?? r?.markers)
  const left = (Array.isArray(r?.skipped) ? r.skipped : []).map((x) => (typeof x === 'string' ? x : [x.label || shortFunc(x.func), x.why || x.message].filter(Boolean).join(': ')))
  const warn = [r?.warn || r?.warning, ...(r?.warnings || [])].filter(Boolean)
  const text = [r?.says || `${n === 1 ? 'One marker was' : `${n} markers were`} loaded.`, ...warn, left.length ? `Left out: ${left.join('; ')}.` : ''].filter(Boolean).join(' ')
  return { tone: left.length || warn.length ? 'warn' : 'ok', text }
}
