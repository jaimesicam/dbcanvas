import { useEffect, useMemo, useRef, useState } from 'react'
import { engineName } from '../lib/engines.js'
import { Icon } from './Icons.jsx'
import { EngineDot } from './ui.jsx'
import { getSharedTarget, setSharedTarget, isSharedTarget, onSharedTarget } from '../lib/sharedTarget.js'

// TargetPicker — what a tool runs against, picked the same way everywhere: stack › cluster ›
// node › endpoint, with whole clusters and proxies as targets in their own right. Every tool that
// talks to a database (Data Generator, Query Runner, Benchmark, Explorer, Sample Client Code)
// names its target with targetLabel, so a target reads the same in all of them.
//
// A target is { key, stackId, stackName, cluster?, node?: { id, label, type }, endpoint?, kind,
// engine?, hint?, disabled?, reason? }: kind is 'node', 'cluster' (the whole cluster, through
// whatever it offers for that) or 'proxy'. key is the tool's own identity for it.

// nodeTarget is a tool's server entry ({ stackId, stackName, nodeId, label, engine, type } — the
// Query Runner, Benchmark and Data Generator lists) as a picker target. key is the tool's own id
// for it; the entry itself rides along as `src`.
// An entry with `via` is a proxy's endpoint (app/proxyqrtarget.go: "HAProxy → PXC"), listed as a
// proxy rather than a node; picking one does not change the shared node.
export function nodeTarget(t, key = `${t.stackId}:${t.nodeId}`) {
  return {
    key, stackId: t.stackId, stackName: t.stackName, kind: t.via ? 'proxy' : 'node', engine: t.engine, cluster: t.cluster || undefined,
    node: { id: t.nodeId, label: t.label || t.nodeId, type: t.type },
    hint: t.via ? [t.via, t.readOnly ? 'read only' : ''].filter(Boolean).join(' · ') : engineName(t.engine, t.type), src: t,
  }
}

// targetLabel is the one way a target is written: "lab › pxc-01 › pxc-01-2 › 3306".
export function targetLabel(t) {
  if (!t) return ''
  const node = t.kind === 'cluster' && t.cluster ? 'whole cluster' : t.node?.label || t.node?.id
  return [t.stackName, t.cluster, node, t.endpoint].filter(Boolean).join(' › ')
}

// groupTargets orders targets for the list: by stack, then cluster (whole cluster first, then
// its members), then the ones outside a cluster; proxies after databases.
export function groupTargets(targets) {
  const byStack = new Map()
  for (const t of targets) {
    if (!byStack.has(t.stackName)) byStack.set(t.stackName, [])
    byStack.get(t.stackName).push(t)
  }
  const rank = (t) => (t.kind === 'proxy' ? 2 : t.kind === 'cluster' ? 0 : 1)
  return [...byStack].map(([stack, list]) => [stack, list.slice().sort((a, b) =>
    (a.cluster || '￿').localeCompare(b.cluster || '￿') || rank(a) - rank(b) || targetLabel(a).localeCompare(targetLabel(b)))])
}

// adopt: with nothing chosen yet, start on the node picked last in any tool (lib/sharedTarget.js)
// when this tool can use it. Off for a picker that is not the tool's main one (a second query).
//
// multiple: several targets at once (Log Summary reads a cluster's nodes onto one timeline). value is
// then an array of keys and onChange gets an array of targets; the list stays open while you tick,
// each stack has All/None, and one node ticked alone is the shared node, as a single pick is.
// oneStack: with multiple, a target from another stack starts a new selection rather than mixing.
export function TargetPicker({ targets, value, onChange, label = 'Target', placeholder = 'Pick a target', empty = 'Nothing to pick yet.', adopt = true, multiple = false, oneStack = false }) {
  const [open, setOpen] = useState(false)
  const [q, setQ] = useState('')
  const [at, setAtState] = useState(0)
  // The highlight is read from a ref as well, so Enter right after an arrow key (one tick, no
  // render between) picks the row the arrow moved to.
  const atRef = useRef(0)
  const setAt = (f) => setAtState((cur) => { const n = typeof f === 'function' ? f(cur) : f; atRef.current = n; return n })
  const root = useRef(null)
  const search = useRef(null)
  const listId = useRef(`tp-${Math.random().toString(36).slice(2)}`).current
  const keys = multiple ? (Array.isArray(value) ? value : []) : (value ? [value] : [])
  const isOn = (t) => keys.includes(t.key)
  const chosenList = (targets || []).filter(isOn)
  const chosen = multiple ? chosenList[0] || null : (targets || []).find((t) => t.key === value) || null
  const empty0 = multiple ? keys.length === 0 : !value
  // emit hands the tool its new choice: one target, or (multiple) the list.
  const emit = (t) => onChange(multiple ? [t] : t)

  // Start where the person already is: the node picked last, in this tool or another.
  useEffect(() => {
    if (!adopt || !empty0 || !targets?.length) return
    const shared = getSharedTarget()
    const t = shared && targets.find((x) => !x.disabled && isSharedTarget(x, shared))
    if (t) emit(t)
  }, [adopt, empty0, targets]) // eslint-disable-line react-hooks/exhaustive-deps

  // Investigate on a node (lib/sharedTarget.js investigate): switch to it even with a node chosen.
  const latest = useRef({ targets, keys, emit })
  latest.current = { targets, keys, emit }
  useEffect(() => (adopt ? onSharedTarget((shared, { follow } = {}) => {
    if (!follow) return
    const { targets: ts, keys: ks, emit: put } = latest.current
    const t = shared && (ts || []).find((x) => !x.disabled && isSharedTarget(x, shared))
    if (t && !(ks.length === 1 && ks[0] === t.key)) put(t)
  }) : undefined), [adopt])

  const words = q.trim().toLowerCase().split(/\s+/).filter(Boolean)
  const shown = useMemo(() => (targets || []).filter((t) => {
    const text = `${targetLabel(t)} ${t.engine || ''} ${t.node?.type || ''} ${t.kind}`.toLowerCase()
    return words.every((w) => text.includes(w))
  }), [targets, q]) // eslint-disable-line react-hooks/exhaustive-deps
  const flat = groupTargets(shown).flatMap(([, list]) => list)

  useEffect(() => {
    if (!open) return undefined
    search.current?.focus()
    const away = (e) => { if (!root.current?.contains(e.target)) setOpen(false) }
    addEventListener('pointerdown', away, true)
    return () => removeEventListener('pointerdown', away, true)
  }, [open])
  useEffect(() => { setAt(0) }, [q]) // eslint-disable-line react-hooks/exhaustive-deps

  const share = (t) => {
    if (t?.kind === 'node' && t.node?.id) setSharedTarget({ stackId: t.stackId, nodeId: t.node.id, label: t.node.label, engine: t.engine })
  }
  // setMany is a multiple picker's new selection: one node alone is the shared node.
  const setMany = (list) => {
    if (list.length === 1) share(list[0])
    onChange(list)
  }
  const pick = (t) => {
    if (!t || t.disabled) return
    if (multiple) {
      const other = oneStack && chosenList.length && chosenList[0].stackId !== t.stackId
      setMany(isOn(t) ? chosenList.filter((x) => x.key !== t.key) : other ? [t] : [...chosenList, t])
      return
    }
    share(t)
    onChange(t)
    setOpen(false)
    setQ('')
  }
  // allOf is a stack's All / None in a multiple picker.
  const allOf = (list) => {
    const usable = list.filter((t) => !t.disabled)
    const all = usable.length > 0 && usable.every(isOn)
    if (all) setMany(chosenList.filter((x) => !usable.includes(x)))
    else setMany(oneStack ? usable : [...chosenList, ...usable.filter((t) => !isOn(t))])
  }
  const shownLabel = () => {
    if (!multiple || chosenList.length < 2) return chosen ? targetLabel(chosen) : ''
    const stacks = new Set(chosenList.map((t) => t.stackName))
    const names = chosenList.map((t) => t.node?.label || t.node?.id)
    return stacks.size === 1 ? `${chosenList[0].stackName} › ${names.join(', ')}` : `${chosenList.length} nodes on ${stacks.size} stacks`
  }
  const onKey = (e) => {
    if (e.key === 'ArrowDown') { e.preventDefault(); atRef.current = Math.min(flat.length - 1, atRef.current + 1); setAt(atRef.current) }
    else if (e.key === 'ArrowUp') { e.preventDefault(); atRef.current = Math.max(0, atRef.current - 1); setAt(atRef.current) }
    else if (e.key === 'Enter') { e.preventDefault(); pick(flat[atRef.current]) }
    else if (e.key === 'Escape') { e.stopPropagation(); setOpen(false) }
  }

  return (
    // Tools put the picker in a Field, which is a <label>: a click inside a label is replayed on
    // its first control — this button — so every click would open and at once close the list.
    // Cancelling the click's default stops the label replaying it; nothing in here needs it.
    <div ref={root} className="relative" onClick={(e) => e.preventDefault()}>
      <button type="button" aria-haspopup="listbox" aria-expanded={open} aria-label={`${label}: ${chosen ? shownLabel() : 'none chosen'}`}
        onClick={() => setOpen((v) => !v)}
        className="ui-input flex w-full items-center gap-2 rounded-lg border bg-bg px-3 py-2 text-left text-sm hover:bg-surface2">
        {chosen?.engine && <EngineDot engine={chosen.engine} />}
        <span className={`min-w-0 flex-1 truncate ${chosen ? 'text-fg' : 'text-muted'}`}>{chosen ? shownLabel() : placeholder}</span>
        {multiple && chosenList.length > 1 && <span className="shrink-0 rounded-full bg-primary-soft px-1.5 text-[11px] text-primary">{chosenList.length}</span>}
        <Icon.Chevron size={14} className="shrink-0 text-muted" />
      </button>
      {open && (
        <div className="absolute left-0 right-0 z-30 mt-1 rounded-[14px] border bg-surface/95 p-1.5 shadow-xl backdrop-blur-xl">
          <label className="mb-1 flex items-center gap-2 rounded-lg border bg-bg px-2.5 py-1.5 text-muted">
            <Icon.Search size={13} />
            <input ref={search} value={q} onChange={(e) => setQ(e.target.value)} onKeyDown={onKey} aria-label={`Find a ${label.toLowerCase()}`}
              aria-controls={listId} aria-activedescendant={flat[at] ? `${listId}-${at}` : undefined}
              placeholder="Stack, cluster, node or engine" className="min-w-0 flex-1 bg-transparent text-sm text-fg outline-none" />
          </label>
          <div id={listId} role="listbox" aria-label={label} aria-multiselectable={multiple || undefined} className="max-h-72 overflow-auto">
            {!flat.length && <div className="px-2.5 py-3 text-sm text-muted">{(targets || []).length ? 'Nothing matches.' : empty}</div>}
            {groupTargets(shown).map(([stack, list]) => (
              <div key={stack} role="group" aria-label={stack}>
                <div className="flex items-center px-2.5 pb-0.5 pt-1.5 text-[11px] font-semibold uppercase tracking-wide text-muted">
                  <span className="min-w-0 flex-1 truncate">{stack}</span>
                  {multiple && (
                    <button type="button" onClick={() => allOf(list)} className="shrink-0 rounded px-1 font-normal normal-case tracking-normal text-muted underline hover:text-fg">
                      {list.filter((t) => !t.disabled).every(isOn) ? 'None' : 'All'}
                    </button>
                  )}
                </div>
                {list.map((t) => {
                  const i = flat.indexOf(t)
                  return (
                    <div key={t.key} id={`${listId}-${i}`} role="option" aria-selected={isOn(t)} aria-disabled={t.disabled || undefined}
                      onPointerEnter={() => setAt(i)} onClick={() => pick(t)}
                      className={`flex cursor-pointer items-start gap-2 rounded-lg px-2.5 py-1.5 text-sm ${i === at ? 'bg-surface2' : ''} ${t.disabled ? 'cursor-not-allowed opacity-60' : ''}`}>
                      {multiple && (
                        <span aria-hidden="true" className={`mt-0.5 flex h-4 w-4 shrink-0 items-center justify-center rounded border ${isOn(t) ? 'border-primary bg-primary text-primary-fg' : 'bg-bg'}`}>
                          {isOn(t) && <Icon.Check size={11} />}
                        </span>
                      )}
                      <span className="mt-1.5">{t.engine ? <EngineDot engine={t.engine} /> : <span className="block h-2 w-2" />}</span>
                      <span className="min-w-0 flex-1">
                        <span className="block truncate">{[t.cluster, t.kind === 'cluster' && t.cluster ? 'whole cluster' : t.node?.label || t.node?.id, t.endpoint].filter(Boolean).join(' › ')}</span>
                        {(t.reason || t.hint) && <span className="block truncate text-xs text-muted">{t.disabled ? t.reason : t.hint}</span>}
                      </span>
                      {t.kind !== 'node' && <span className="shrink-0 rounded-full bg-surface2 px-1.5 text-[10px] text-muted">{t.kind === 'cluster' ? 'cluster' : 'proxy'}</span>}
                      {!multiple && t.key === value && <Icon.Check size={14} className="mt-0.5 shrink-0 text-primary" />}
                    </div>
                  )
                })}
              </div>
            ))}
          </div>
        </div>
      )}
    </div>
  )
}
