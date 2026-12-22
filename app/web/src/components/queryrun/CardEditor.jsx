import { useEffect, useRef, useState } from 'react'
import { Field, inputCls, Button } from '../ui.jsx'
import { Help } from '../Tooltip.jsx'
import { TargetPicker, nodeTarget } from '../TargetPicker.jsx'
import { TOOL_HELP } from '../../lib/help.js'
import { targetKey, queryrunApi } from '../../lib/queryrunApi.js'
import { NodeTools } from './Faults.jsx'
import {
  fieldProblems, startSentence, gateSentence, stopSentence, paceSentence, labelOf, wouldCycle, clip, fmtMs,
} from './model.js'

// Query Runner — a card opened in place: its Setup / Body / Teardown on the left, its server
// and numbers on the right, and its rules as chips under both. A chip opens a popover that
// reads as a sentence with choices in it (spec 8.5).

const TABS = [['setupSQL', 'Setup'], ['sql', 'Body'], ['teardownSQL', 'Teardown']]
const TAB_HINT = {
  setupSQL: 'Run once per session after it connects, not timed: SET SESSION …, BEGIN.',
  sql: 'Run each iteration, statement by statement. -- @sleep 2s on its own line pauses; {{thread}}, {{iteration}} and {{rand a b}} are filled in.',
  teardownSQL: 'Run once per session at the end, also after a cut or Stop: ROLLBACK.',
}

export function ProblemText({ problems }) {
  if (!problems?.length) return null
  return (
    <div className="mt-1 space-y-0.5">
      {problems.map((p, i) => (
        <p key={i} className={`text-[11px] ${p.warning ? 'text-warning' : 'text-danger'}`} role={p.warning ? undefined : 'alert'}>{p.message}</p>
      ))}
    </div>
  )
}

const bad = (list) => (list.some((p) => !p.warning) ? 'border-danger ring-1 ring-danger/40' : '')

function ScriptEditor({ value, onChange, onRun, readOnly, label, invalid }) {
  const onKey = (e) => {
    if ((e.metaKey || e.ctrlKey) && e.key === 'Enter') { e.preventDefault(); onRun?.() }
    if (e.key === 'Tab' && !e.shiftKey && !readOnly) {
      // Two spaces, so Tab stays in the editor instead of leaving it mid-statement.
      e.preventDefault()
      const el = e.currentTarget
      const s = el.selectionStart
      onChange(value.slice(0, s) + '  ' + value.slice(el.selectionEnd))
      requestAnimationFrame(() => { el.selectionStart = el.selectionEnd = s + 2 })
    }
  }
  return (
    <textarea aria-label={label} value={value || ''} readOnly={readOnly} onChange={(e) => onChange(e.target.value)} onKeyDown={onKey}
      spellCheck={false} rows={7}
      className={`h-[200px] min-h-[120px] w-full resize-y rounded-md border bg-bg p-3 font-mono text-[13px] leading-relaxed outline-none focus:border-primary ${invalid ? 'border-danger' : ''}`}
      placeholder={label === 'Body' ? 'SELECT …   ⌘/Ctrl+Enter runs the scenario' : '(none)'} />
  )
}

// CardEditor edits one card. Every change goes through onChange(patch).
export function CardEditor({ card, cards, targets, problems, readOnly, onChange, onRun, onDuplicate, onRemove, onSkip, onExplore, openRule, setOpenRule, lastServer, startPreset }) {
  const [tab, setTab] = useState('sql')
  const p = (field) => fieldProblems(problems, card.id, field)
  const set = (patch) => !readOnly && onChange(patch)
  const setIn = (key, patch) => set({ [key]: { ...card[key], ...patch } })
  const pickerTargets = (targets || []).map((t) => nodeTarget(t, targetKey(t)))
  const value = card.stackId && card.nodeId ? `${card.stackId}:${card.nodeId}` : null
  return (
    <div className="border-t bg-surface px-3 py-3" onKeyDown={(e) => { if (e.key === 'Escape' && !openRule) e.stopPropagation() }}>
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-[minmax(0,1fr)_340px]">
        <div className="min-w-0">
          <div role="tablist" aria-label="Card scripts" className="mb-1.5 flex items-center gap-1">
            {TABS.map(([k, l]) => {
              const n = p(k).filter((x) => !x.warning).length
              const filled = k !== 'sql' && (card[k] || '').trim()
              return (
                <button key={k} type="button" role="tab" aria-selected={tab === k} onClick={() => setTab(k)}
                  className={`rounded-md px-2.5 py-1 text-xs ${tab === k ? 'bg-primary/15 font-semibold text-primary' : 'text-muted hover:bg-surface2'}`}>
                  {l}{filled ? ' •' : ''}{n ? <span className="ml-1 text-danger">({n})</span> : null}
                </button>
              )
            })}
            <span className="ml-2 min-w-0 truncate text-[11px] text-muted">{TAB_HINT[tab]}</span>
          </div>
          <ScriptEditor label={TABS.find((t) => t[0] === tab)[1]} value={card[tab]} readOnly={readOnly}
            onChange={(v) => set({ [tab]: v })} onRun={onRun} invalid={p(tab).some((x) => !x.warning)} />
          <ProblemText problems={p(tab)} />
          <p className="mt-1 text-[11px] text-muted">
            Placeholders: <code className="font-mono">{'{{thread}}'}</code> <code className="font-mono">{'{{iteration}}'}</code> <code className="font-mono">{'{{rand 1 100}}'}</code> · directive <code className="font-mono">-- @sleep 2s</code> · DELIMITER works for procedures.
          </p>
        </div>
        <div className="space-y-2.5">
          <div className="grid grid-cols-2 gap-2">
            <Field label="Label" help={TOOL_HELP.qrLabel}>
              <input value={card.label || ''} readOnly={readOnly} onChange={(e) => set({ label: e.target.value })} className={`${inputCls} ${bad(p('label'))}`} aria-invalid={p('label').length > 0} />
              <ProblemText problems={p('label')} />
            </Field>
            <Field label="Database" help={TOOL_HELP.qrDatabase}>
              <input value={card.database || ''} readOnly={readOnly} onChange={(e) => set({ database: e.target.value })} className={inputCls} placeholder="(default)" />
            </Field>
          </div>
          <Field label="Server" help={TOOL_HELP.qrServer}>
            <div className={readOnly ? 'pointer-events-none opacity-80' : ''}>
              <TargetPicker label="Server" targets={pickerTargets} value={value}
                onChange={(t) => set({ stackId: t.src?.stackId ?? t.stackId, nodeId: t.src?.nodeId ?? t.node?.id, account: '' })}
                adopt={!value && !lastServer} placeholder="Pick a running server" empty="No running MySQL/PXC or PostgreSQL server yet." />
            </div>
            <ProblemText problems={p('server')} />
          </Field>
          <AccountField card={card} readOnly={readOnly} problems={p('account')} onChange={(account) => set({ account })} />
          {card.stackId && card.nodeId && (
            <NodeTools stackId={card.stackId} nodeId={card.nodeId} readOnly={readOnly}
              label={(targets || []).find((t) => String(t.stackId) === String(card.stackId) && t.nodeId === card.nodeId)?.label || card.nodeId} />
          )}
          <div className="grid grid-cols-3 gap-2">
            <Field label="Threads" help={TOOL_HELP.qrThreads}>
              <input type="number" min="1" max="64" value={card.threads} readOnly={readOnly} onChange={(e) => set({ threads: e.target.value })} className={`${inputCls} ${bad(p('threads'))}`} aria-invalid={p('threads').length > 0} />
            </Field>
            <Field label="Runs" help={TOOL_HELP.qrCount}>
              <input type="number" min="0" value={card.count} readOnly={readOnly} onChange={(e) => set({ count: e.target.value })} className={`${inputCls} ${bad(p('count'))}`} aria-invalid={p('count').length > 0} />
            </Field>
            <Field label="Time limit s" help={TOOL_HELP.qrTimeLimit}>
              <input type="number" min="1" max="3600" value={card.timeLimitS} readOnly={readOnly} onChange={(e) => set({ timeLimitS: e.target.value })} className={`${inputCls} ${bad(p('timeLimitS'))}`} aria-invalid={p('timeLimitS').length > 0} />
            </Field>
          </div>
          <ProblemText problems={[...p('threads'), ...p('count'), ...p('timeLimitS')]} />
          <p className="-mt-1 text-[11px] text-muted">Threads 1 to 64 per card · Runs 0 = until stopped</p>
          <div className="grid grid-cols-3 gap-2">
            <Field label="Transaction" help={TOOL_HELP.qrTxn}>
              <select value={card.txn?.mode || ''} disabled={readOnly} onChange={(e) => setIn('txn', { mode: e.target.value })} className={inputCls}>
                <option value="">None</option>
                <option value="iteration">One per run</option>
              </select>
            </Field>
            <Field label="Isolation">
              <select value={card.txn?.isolation || ''} disabled={readOnly || card.txn?.mode !== 'iteration'} onChange={(e) => setIn('txn', { isolation: e.target.value })} className={inputCls}>
                <option value="">Server default</option>
                <option value="read uncommitted">Read uncommitted</option>
                <option value="read committed">Read committed</option>
                <option value="repeatable read">Repeatable read</option>
                <option value="serializable">Serializable</option>
              </select>
            </Field>
            <Field label="Ends with">
              <select value={card.txn?.end || ''} disabled={readOnly || card.txn?.mode !== 'iteration'} onChange={(e) => setIn('txn', { end: e.target.value })} className={inputCls}>
                <option value="">Commit</option>
                <option value="rollback">Rollback</option>
              </select>
            </Field>
          </div>
          <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs">
            <label className="inline-flex items-center gap-1.5">
              Keep results of the first
              <input type="number" min="0" max="100" value={card.keepResults} readOnly={readOnly} onChange={(e) => set({ keepResults: e.target.value })} className={`${inputCls} w-16 py-0.5 ${bad(p('keepResults'))}`} aria-label="Keep results for this many iterations" />
              runs <Help text={TOOL_HELP.qrKeep} />
            </label>
            <label className="inline-flex items-center gap-1.5">
              <input type="checkbox" checked={!!card.leaveRunning} disabled={readOnly} onChange={(e) => set({ leaveRunning: e.target.checked })} />
              Leave a cut statement running <Help text={TOOL_HELP.qrLeave} />
            </label>
          </div>
        </div>
      </div>
      <div className="mt-3 flex flex-wrap items-center gap-2 border-t pt-3">
        <RuleChip name="Start" text={startSentence(card, cards)} problems={p('start')} open={openRule === 'start'} onOpen={() => setOpenRule(openRule === 'start' ? null : 'start')} disabled={readOnly}>
          <StartPicker card={card} cards={cards} preset={startPreset} onApply={(start) => { set({ start }); setOpenRule(null) }} onCancel={() => setOpenRule(null)} />
        </RuleChip>
        <RuleChip name="Run condition" text={gateSentence(card)} problems={p('gate')} open={openRule === 'gate'} onOpen={() => setOpenRule(openRule === 'gate' ? null : 'gate')} disabled={readOnly}>
          <GatePopover card={card} targets={targets} onApply={(gate) => { set({ gate, ...(gate.enabled ? {} : { start: card.start?.kind === 'gate' ? { kind: '' } : card.start, stop: { ...card.stop, gateCloses: false } }) }); setOpenRule(null) }} onCancel={() => setOpenRule(null)} />
        </RuleChip>
        <RuleChip name="Stop" text={stopSentence(card, cards)} problems={p('stop')} open={openRule === 'stop'} onOpen={() => setOpenRule(openRule === 'stop' ? null : 'stop')} disabled={readOnly}>
          <StopPopover card={card} cards={cards} onApply={(stop) => { set({ stop }); setOpenRule(null) }} onCancel={() => setOpenRule(null)} />
        </RuleChip>
        <RuleChip name="Pace" text={paceSentence(card)} problems={p('pace')} open={openRule === 'pace'} onOpen={() => setOpenRule(openRule === 'pace' ? null : 'pace')} disabled={readOnly}>
          <PacePopover card={card} onApply={(pace) => { set({ pace }); setOpenRule(null) }} onCancel={() => setOpenRule(null)} />
        </RuleChip>
        <span className="ml-auto flex items-center gap-1.5">
          {!readOnly && <>
            {onExplore && <Button size="sm" variant="subtle" onClick={onExplore} title="Open the Body in a Database Explorer tab on this server, with the Setup offered first. Nothing runs there until you press Run.">Open in Database Explorer</Button>}
            <Button size="sm" variant="subtle" onClick={onDuplicate} title="Duplicate (⌘/Ctrl+D)">Duplicate</Button>
            <Button size="sm" variant="subtle" onClick={onSkip}>{card.skip ? 'Include in runs' : 'Skip in this run'}</Button>
            <Button size="sm" variant="subtle" onClick={onRemove} className="text-danger">Remove</Button>
          </>}
        </span>
      </div>
    </div>
  )
}

// RuleChip is a rule as a chip: its name, the rule as words, and a popover to change it.
// AccountField is the account the card's sessions connect as: those DBCanvas holds a password for on
// the server. Only the name is ever here. Nothing is drawn where there is no choice.
export function AccountField({ card, readOnly, problems = [], onChange, held: given }) {
  const [held, setHeld] = useState(given || null)
  useEffect(() => {
    if (given || !card.stackId || !card.nodeId) return undefined
    let live = true
    setHeld(null)
    queryrunApi.accounts(card.stackId, card.nodeId).then((d) => { if (live) setHeld(d.accounts || []) }).catch(() => { if (live) setHeld([]) })
    return () => { live = false }
  }, [card.stackId, card.nodeId]) // eslint-disable-line react-hooks/exhaustive-deps
  const list = held || []
  if (!card.account && list.length < 2 && !problems.length) return null
  const usual = (list.find((h) => h.current) || {}).name || ''
  return (
    <Field label="Account">
      <select value={card.account || ''} disabled={readOnly} onChange={(e) => onChange(e.target.value)} className={`${inputCls} ${bad(problems)}`} aria-invalid={problems.length > 0}
        title="The account this card's sessions connect as. What the run reads and ends statements with stays the usual account.">
        <option value="">{usual ? `${usual} (the usual one)` : 'The usual one'}</option>
        {list.filter((h) => !h.current).map((h) => <option key={h.name} value={h.name}>{h.name} ({h.what})</option>)}
        {card.account && !list.some((h) => h.name === card.account && !h.current) && <option value={card.account}>{card.account}{held ? ', not held for this server' : ''}</option>}
      </select>
      <ProblemText problems={problems} />
    </Field>
  )
}

const FOCUSABLE = 'button:not([disabled]), [href], input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])'

function RuleChip({ name, text, problems, open, onOpen, disabled, children }) {
  const ref = useRef(null)
  const btnRef = useRef(null)
  const dlgRef = useRef(null)
  const err = problems.some((x) => !x.warning)
  useEffect(() => {
    if (!open) return undefined
    const close = (e) => { if (ref.current && !ref.current.contains(e.target)) onOpen() }
    const t = setTimeout(() => document.addEventListener('pointerdown', close), 0)
    return () => { clearTimeout(t); document.removeEventListener('pointerdown', close) }
  }, [open])
  // Focus moves into the popover when it opens and back to its chip when it closes.
  const wasOpen = useRef(false)
  useEffect(() => {
    if (open) {
      const first = dlgRef.current?.querySelector(FOCUSABLE)
      first?.focus()
    } else if (wasOpen.current) {
      // Not when the popover closed because someone clicked elsewhere: focus is there.
      const a = document.activeElement
      if (!a || a === document.body || ref.current?.contains(a)) btnRef.current?.focus()
    }
    wasOpen.current = open
  }, [open])
  // Tab and Shift+Tab stay inside the popover while it is open.
  const trap = (e) => {
    if (e.key !== 'Tab' || !dlgRef.current) return
    const items = [...dlgRef.current.querySelectorAll(FOCUSABLE)].filter((el) => el.offsetParent !== null)
    if (!items.length) return
    const first = items[0]
    const last = items[items.length - 1]
    if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus() }
    else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus() }
  }
  return (
    <div ref={ref} className="relative">
      <button ref={btnRef} type="button" disabled={disabled} onClick={onOpen} aria-expanded={open} aria-haspopup="dialog"
        aria-label={`${name}: ${text}${err ? ' (has a problem)' : ''}`} title={problems.map((x) => x.message).join('\n') || `${name}: ${text}`}
        className={`inline-flex max-w-[360px] items-center gap-1.5 rounded-full border px-2.5 py-1 text-xs ${err ? 'border-danger text-danger' : 'hover:border-primary/50'} ${open ? 'border-primary bg-primary/10' : 'bg-bg'} disabled:cursor-default`}>
        <span className="text-muted">{name}</span>
        <span className="truncate font-medium text-fg">{text}</span>
        {err && <span aria-hidden="true" className="h-1.5 w-1.5 rounded-full bg-danger" />}
      </button>
      {open && (
        <div ref={dlgRef} role="dialog" aria-modal="false" aria-label={name} className="absolute bottom-full left-0 z-30 mb-1.5 max-h-[70vh] overflow-y-auto w-[440px] max-w-[90vw] rounded-lg border bg-surface p-3 shadow-lg"
          onKeyDown={(e) => { if (e.key === 'Escape') { e.stopPropagation(); onOpen() } else trap(e) }}>
          {children}
          {problems.length > 0 && <ProblemText problems={problems} />}
        </div>
      )}
    </div>
  )
}

const sel = `${inputCls} inline-block w-auto py-1 text-sm`
const numIn = `${inputCls} inline-block w-24 py-1 text-sm`

function PopFoot({ onCancel, onApply, disabled, note }) {
  return (
    <div className="mt-3 flex items-center gap-2">
      {note && <span className="min-w-0 flex-1 text-[11px] text-muted">{note}</span>}
      <span className="ml-auto flex gap-2">
        <Button size="sm" variant="subtle" onClick={onCancel}>Cancel</Button>
        <Button size="sm" onClick={onApply} disabled={disabled}>Apply</Button>
      </span>
    </div>
  )
}

// StartPicker: "Start [after card ▾ holder] [has been running ▾] for [500] ms".
export function StartPicker({ card, cards, onApply, onCancel, preset }) {
  const [s, setS] = useState(() => ({ kind: '', delayMs: 500, card: '', event: 'starts', minRunningMs: 500, ...card.start, ...(preset || {}) }))
  const others = cards.filter((c) => c.id !== card.id)
  const loop = s.kind === 'card' && s.card && wouldCycle(cards, card.id, s.card)
  const skipped = s.kind === 'card' && cards.find((c) => c.id === s.card)?.skip
  const kind = s.kind || 'run'
  const out = () => {
    if (kind === 'delay') return { kind: 'delay', delayMs: Number(s.delayMs) || 0 }
    if (kind === 'card') return { kind: 'card', card: s.card, event: s.event, minRunningMs: s.event === 'running' ? Number(s.minRunningMs) || 0 : 0 }
    if (kind === 'gate') return { kind: 'gate' }
    return { kind: '' }
  }
  const planText = kind === 'card' && s.card && !loop
    ? `Plan: ${card.label || 'this card'} starts ${s.event === 'finishes' ? 'when' : 'once'} ${labelOf(cards, s.card)} ${s.event === 'finishes' ? 'finishes' : s.event === 'running' ? `has been running ${fmtMs(Number(s.minRunningMs) || 0)}` : 'starts'}. An arrow joins the two lanes.`
    : kind === 'gate' ? 'Plan: it waits, sessions connected, until its run condition first opens.' : ''
  return (
    <div>
      <p className="flex flex-wrap items-center gap-1.5 text-sm">
        <span className="font-medium">Start</span>
        <select aria-label="Start rule" value={kind} onChange={(e) => setS({ ...s, kind: e.target.value === 'run' ? '' : e.target.value })} className={sel}>
          <option value="run">with the run</option>
          <option value="delay">after a delay</option>
          <option value="card" disabled={!others.length}>after card</option>
          <option value="gate" disabled={!card.gate?.enabled}>when its run condition first opens</option>
        </select>
        {kind === 'delay' && <><input type="number" min="0" step="100" aria-label="Delay in ms" value={s.delayMs} onChange={(e) => setS({ ...s, delayMs: e.target.value })} className={numIn} /> ms</>}
        {kind === 'card' && <>
          <select aria-label="Card" value={s.card} onChange={(e) => setS({ ...s, card: e.target.value })} className={sel}>
            <option value="">choose…</option>
            {others.map((c) => <option key={c.id} value={c.id} disabled={wouldCycle(cards, card.id, c.id)}>{c.label || c.id}{wouldCycle(cards, card.id, c.id) ? ' (would loop)' : ''}</option>)}
          </select>
          <select aria-label="Event" value={s.event} onChange={(e) => setS({ ...s, event: e.target.value })} className={sel}>
            <option value="starts">starts</option>
            <option value="running">has been running</option>
            <option value="finishes">finishes</option>
          </select>
          {s.event === 'running' && <>for <input type="number" min="0" step="100" aria-label="Running for ms" value={s.minRunningMs} onChange={(e) => setS({ ...s, minRunningMs: e.target.value })} className={numIn} /> ms</>}
        </>}
      </p>
      {loop && <p className="mt-2 text-xs text-danger" role="alert">Not allowed: {labelOf(cards, s.card)} already starts after {card.label || 'this card'}, so this would make a loop.</p>}
      {skipped && <p className="mt-2 text-xs text-warning">{labelOf(cards, s.card)} is skipped in this run, so this card would not start.</p>}
      <p className="mt-2 text-[11px] text-muted">Other choices: with the run · after N ms · after a card starts, has been running N ms, or finishes · when its run condition first opens.</p>
      <PopFoot onCancel={onCancel} onApply={() => onApply(out())} disabled={loop || (kind === 'card' && !s.card)} note={planText} />
    </div>
  )
}

// GatePopover: "Run only while [a statement matching ▾] `ALTER…` [is running ▾] on ps-01, checked [before each run ▾]".
function GatePopover({ card, targets, onApply, onCancel }) {
  const [g, setG] = useState(() => ({ enabled: true, on: 'text', pattern: '', condition: 'match', minAgeMs: 0, pollMs: 0, check: 'every', metric: { sql: '', op: '>', value: 0 }, ...card.gate, enabled: true }))
  const [test, setTest] = useState(null)
  const server = (targets || []).find((t) => String(t.stackId) === String(card.stackId) && t.nodeId === card.nodeId)
  const doTest = async () => {
    setTest({ busy: true })
    try {
      const gate = { ...g, minAgeMs: Number(g.minAgeMs) || 0, pollMs: Number(g.pollMs) || 0, metric: g.on === 'metric' ? { ...g.metric, value: Number(g.metric.value) || 0 } : undefined }
      setTest(await queryrunApi.gateTest(Number(card.stackId), card.nodeId, gate))
    } catch (e) { setTest({ error: e.message }) }
  }
  let reErr = ''
  if (g.on !== 'metric' && g.pattern) { try { new RegExp(g.pattern) } catch (e) { reErr = e.message } }
  const emptyPattern = g.on !== 'metric' && !g.pattern.trim()
  return (
    <div>
      <p className="flex flex-wrap items-center gap-1.5 text-sm">
        <span className="font-medium">Run only while</span>
        <select aria-label="What to watch" value={g.on} onChange={(e) => setG({ ...g, on: e.target.value })} className={sel}>
          <option value="text">a statement matching</option>
          <option value="state">a session in state</option>
          <option value="metric">a number from SQL</option>
        </select>
        {g.on !== 'metric' ? <>
          <input aria-label="Pattern" value={g.pattern} onChange={(e) => setG({ ...g, pattern: e.target.value })} placeholder={g.on === 'state' ? 'metadata lock|Lock:' : 'ALTER TABLE\\s+t\\b'}
            className={`${inputCls} inline-block w-48 py-1 font-mono text-sm ${reErr || emptyPattern ? 'border-danger' : ''}`} />
          <select aria-label="Condition" value={g.condition} onChange={(e) => setG({ ...g, condition: e.target.value })} className={sel}>
            <option value="match">is running</option>
            <option value="no_match">is not running</option>
          </select>
        </> : <>
          <input aria-label="Metric SQL" value={g.metric?.sql || ''} onChange={(e) => setG({ ...g, metric: { ...g.metric, sql: e.target.value } })}
            placeholder="SELECT VARIABLE_VALUE FROM performance_schema.global_status WHERE VARIABLE_NAME='Innodb_row_lock_current_waits'"
            className={`${inputCls} block w-full py-1 font-mono text-xs`} />
          <select aria-label="Comparison" value={g.metric?.op || '>'} onChange={(e) => setG({ ...g, metric: { ...g.metric, op: e.target.value } })} className={sel}>
            {['>', '>=', '<', '<=', '=', '!='].map((o) => <option key={o}>{o}</option>)}
          </select>
          <input type="number" aria-label="Value" value={g.metric?.value ?? 0} onChange={(e) => setG({ ...g, metric: { ...g.metric, value: e.target.value } })} className={numIn} />
        </>}
        <span>on {server ? server.label : 'its server'}, checked</span>
        <select aria-label="Checked" value={g.check || 'every'} onChange={(e) => setG({ ...g, check: e.target.value })} className={sel}>
          <option value="every">before each run</option>
          <option value="once">once, to start</option>
        </select>
      </p>
      {g.on !== 'metric' && (
        <p className="mt-2 flex flex-wrap items-center gap-1.5 text-xs text-muted">
          and running for at least <input type="number" min="0" step="100" aria-label="Minimum statement age ms" value={g.minAgeMs} onChange={(e) => setG({ ...g, minAgeMs: e.target.value })} className={`${numIn} w-20 text-xs`} /> ms
          · read every <input type="number" min="0" step="50" aria-label="Poll ms" value={g.pollMs || ''} placeholder="200" onChange={(e) => setG({ ...g, pollMs: e.target.value })} className={`${numIn} w-20 text-xs`} /> ms
        </p>
      )}
      {reErr && <p className="mt-1 text-xs text-danger">Not a valid pattern: {reErr}</p>}
      {emptyPattern && <p className="mt-1 text-xs text-danger">A pattern is needed (an empty one matches everything).</p>}
      <p className="mt-2 text-[11px] text-muted">Read from the server's processlist (performance_schema.processlist, or pg_stat_activity), leaving out this card's own statements. MySQL ages are whole seconds.</p>
      <div className="mt-2 rounded-md border bg-bg p-2 text-xs">
        <div className="flex items-center gap-2">
          <Button size="sm" variant="subtle" onClick={doTest} disabled={!card.stackId || test?.busy || !!reErr || emptyPattern}>Test against now</Button>
          <span className="text-muted">{card.stackId ? `reads ${server?.label || 'the server'} once` : 'choose a server first'}</span>
        </div>
        {test && !test.busy && (test.error ? <p className="mt-1 text-danger">{test.error}</p> : (
          <div className="mt-1.5">
            {g.on === 'metric' ? (
              <p>Value now: <span className="font-mono">{test.value}</span> — the condition is {test.open ? 'open' : 'closed'}.</p>
            ) : <>
              {(test.matches || []).length > 0 && (
                <table className="mb-1 w-full text-[11px]">
                  <thead><tr className="text-left text-muted"><th scope="col">Id</th><th scope="col">Age</th><th scope="col">Statement / state</th></tr></thead>
                  <tbody className="font-mono">
                    {test.matches.slice(0, 6).map((m) => <tr key={m.id}><td>{m.id}</td><td>{fmtMs(m.ageMs)}</td><td className="truncate">{clip(g.on === 'state' ? m.state : m.text, 70)}</td></tr>)}
                  </tbody>
                </table>
              )}
              <p>{(test.matches || []).length} {(test.matches || []).length === 1 ? 'match' : 'matches'} now: the condition is {test.open ? 'open' : 'closed'}.</p>
            </>}
          </div>
        ))}
      </div>
      <div className="mt-3 flex items-center gap-2">
        {card.gate?.enabled && <Button size="sm" variant="subtle" className="text-danger" onClick={() => onApply({ ...card.gate, enabled: false })}>Remove condition</Button>}
        <span className="ml-auto flex gap-2">
          <Button size="sm" variant="subtle" onClick={onCancel}>Cancel</Button>
          <Button size="sm" disabled={!!reErr || emptyPattern || (g.on === 'metric' && !g.metric?.sql?.trim())}
            onClick={() => onApply({ ...g, minAgeMs: Number(g.minAgeMs) || 0, pollMs: Number(g.pollMs) || 0, metric: g.on === 'metric' ? { ...g.metric, value: Number(g.metric.value) || 0 } : undefined })}>Apply</Button>
        </span>
      </div>
    </div>
  )
}

function StopPopover({ card, cards, onApply, onCancel }) {
  const [s, setS] = useState(() => ({ gateCloses: false, afterCard: '', onError: false, errorPct: 0, ...card.stop }))
  const others = cards.filter((c) => c.id !== card.id)
  return (
    <div className="space-y-1.5 text-sm">
      <p className="font-medium">Stop this card</p>
      <label className="flex items-center gap-2">
        <input type="checkbox" checked={!!s.afterCard} disabled={!others.length} onChange={(e) => setS({ ...s, afterCard: e.target.checked ? others[0]?.id || '' : '' })} />
        when card
        <select aria-label="Card that ends this one" value={s.afterCard} disabled={!s.afterCard} onChange={(e) => setS({ ...s, afterCard: e.target.value })} className={sel}>
          {!s.afterCard && <option value="">—</option>}
          {others.map((c) => <option key={c.id} value={c.id}>{c.label || c.id}</option>)}
        </select>
        finishes
      </label>
      <label className={`flex items-center gap-2 ${card.gate?.enabled ? '' : 'opacity-50'}`}>
        <input type="checkbox" checked={!!s.gateCloses} disabled={!card.gate?.enabled} onChange={(e) => setS({ ...s, gateCloses: e.target.checked })} />
        when its run condition closes after having opened {!card.gate?.enabled && <span className="text-[11px] text-muted">(it has none)</span>}
      </label>
      <label className="flex items-center gap-2">
        <input type="checkbox" checked={!!s.onError} onChange={(e) => setS({ ...s, onError: e.target.checked })} /> on the first error
      </label>
      <label className="flex items-center gap-2">
        <input type="checkbox" checked={Number(s.errorPct) > 0} onChange={(e) => setS({ ...s, errorPct: e.target.checked ? 50 : 0 })} />
        when errors are above
        <input type="number" min="1" max="100" aria-label="Error percent" value={s.errorPct || ''} disabled={!(Number(s.errorPct) > 0)} onChange={(e) => setS({ ...s, errorPct: e.target.value })} className={`${numIn} w-16`} />
        % over 5 s
      </label>
      <p className="pt-1 text-[11px] text-muted">
        It always stops after {Number(card.count) > 0 ? `${card.count} runs or ` : ''}its time limit ({card.timeLimitS} s). A cut statement is ended on the server
        {card.leaveRunning ? ' — except that this card leaves it running.' : '.'}
      </p>
      <PopFoot onCancel={onCancel} onApply={() => onApply({ ...s, errorPct: Number(s.errorPct) || 0 })} />
    </div>
  )
}

function PacePopover({ card, onApply, onCancel }) {
  const [mode, setMode] = useState(Number(card.pace?.perS) > 0 ? 'rate' : Number(card.pace?.thinkMs) > 0 ? 'think' : 'none')
  const [perS, setPerS] = useState(card.pace?.perS || 100)
  const [think, setThink] = useState(card.pace?.thinkMs || 100)
  return (
    <div className="text-sm">
      <p className="flex flex-wrap items-center gap-1.5">
        <span className="font-medium">Pace</span>
        <select aria-label="Pace" value={mode} onChange={(e) => setMode(e.target.value)} className={sel}>
          <option value="none">as fast as it goes</option>
          <option value="rate">a target rate for the card</option>
          <option value="think">a think time after each run</option>
        </select>
        {mode === 'rate' && <><input type="number" min="0.1" step="any" aria-label="Runs per second" value={perS} onChange={(e) => setPerS(e.target.value)} className={numIn} /> runs/s</>}
        {mode === 'think' && <><input type="number" min="1" aria-label="Think time ms" value={think} onChange={(e) => setThink(e.target.value)} className={numIn} /> ms</>}
      </p>
      <p className="mt-2 text-[11px] text-muted">Closed loop: a session waits for its statement before the next one, so a slow server lowers the rate rather than queueing work. Open-loop load is Performance Sim's.</p>
      <PopFoot onCancel={onCancel} onApply={() => onApply(mode === 'rate' ? { perS: Number(perS) || 0, thinkMs: 0 } : mode === 'think' ? { perS: 0, thinkMs: Number(think) || 0 } : { perS: 0, thinkMs: 0 })} />
    </div>
  )
}
