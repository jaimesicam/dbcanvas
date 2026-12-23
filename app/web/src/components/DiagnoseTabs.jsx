import { useEffect, useRef, useState } from 'react'
import { DIAGNOSE_TABS } from '../lib/route.js'
import { getSharedTarget, onSharedTarget } from '../lib/sharedTarget.js'
import { pageTabs, pageTab } from './ui.jsx'

const ENGINE_NAME = { mysql: 'MySQL', postgres: 'PostgreSQL', mongodb: 'MongoDB', valkey: 'Valkey' }

// whyNotFor says why a Diagnose tool cannot read the node being worked on (lib/sharedTarget.js),
// or '' when it can or there is no node yet. A greyed tab still opens: each of these also reads
// an upload from somewhere else.
export function whyNotFor(pageId, target) {
  const e = target?.engine
  if (!e) return ''
  const who = `${target.label || target.nodeId} is ${ENGINE_NAME[e] || e}`
  if (pageId === 'ftdc-summary' && e !== 'mongodb') return `FTDC is MongoDB's — ${who}. An uploaded diagnostic.data still opens here.`
  if (pageId === 'stalk-summary' && e !== 'mysql') return `pt-stalk captures MySQL and PXC — ${who}. An uploaded archive still opens here.`
  if (pageId === 'packet-inspector' && !ENGINE_NAME[e]) return `Packets decodes MySQL, PostgreSQL, MongoDB and Valkey — ${who}.`
  return ''
}

// DiagnoseTabs is the head of the Diagnose workspace: its title, and a tab per tool. Each tab
// is a page of its own (App.jsx keeps every opened page mounted), so a capture being read in
// one tab keeps going while another is shown. The Kubernetes tools sit together at the end.
// Arrow keys move between tabs, Home and End jump to the ends.
// Shift or Alt on a tab opens the tool in the second pane (lib/panes.js): two tools at once.
export default function DiagnoseTabs({ active, nav, onOpen, onOpenBeside }) {
  const list = useRef(null)
  const [target, setTarget] = useState(getSharedTarget)
  useEffect(() => onSharedTarget(setTarget), [])
  const tabs = DIAGNOSE_TABS.filter(([id]) => nav.some((n) => n.id === id))
  const key = (e) => {
    const i = tabs.findIndex(([id]) => id === active)
    const to = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: tabs.length - 1 }[e.key]
    if (to === undefined) return
    e.preventDefault()
    const [id] = tabs[(to + tabs.length) % tabs.length]
    onOpen(id)
    requestAnimationFrame(() => list.current?.querySelector(`[data-tab="${id}"]`)?.focus())
  }
  return (
    <div className="mb-4 flex flex-col gap-3">
      <div>
        <h1 className="text-[26px] font-semibold tracking-[-0.02em]">Diagnose</h1>
        <p className="mt-1 text-[13.5px] text-muted">Logs, captures and dumps from one node or a whole cluster, read in one place.</p>
        {/* Which node the tools are following, said where the tabs are: a tab used to be greyed
            because of a node this page showed nowhere. The line keeps its height whether or not
            there is something to say, so picking a node does not move what is under the pointer. */}
        <p role="note" className="mt-2 min-h-[1.2rem] text-[12.5px] text-muted">
          {target?.label || target?.nodeId
            ? <>Following <span className="font-medium text-fg">{target.label || target.nodeId}</span>{ENGINE_NAME[target.engine] ? ` (${ENGINE_NAME[target.engine]})` : ''}, the node picked last in any tool. </>
            : null}
          {whyNotFor(active, target) && <span className="text-warning">{whyNotFor(active, target)}</span>}
        </p>
      </div>
      <div ref={list} role="tablist" aria-label="Diagnose tools" onKeyDown={key}
        className={pageTabs}>
        {tabs.map(([id, , label, short], i) => {
          const on = id === active
          const why = whyNotFor(id, target)
          const k8sStart = id === 'k8s-states' && i > 0
          return (
            <span key={id} className="flex items-center">
              {/* The Kubernetes tools are a group with a name, so the first of them can be the
                  short "States" and the bar before them is not left to be guessed at. */}
              {k8sStart && <>
                <span aria-hidden="true" className="mx-2 h-4 w-px bg-current opacity-20" />
                <span aria-hidden="true" className="mr-1 text-[10px] font-semibold uppercase tracking-wide text-muted">Kubernetes</span>
              </>}
              <button type="button" role="tab" data-tab={id} aria-selected={on} tabIndex={on ? 0 : -1}
                onClick={(e) => ((e.shiftKey || e.altKey) && onOpenBeside ? onOpenBeside(id) : onOpen(id))} title={why || undefined} aria-description={why || undefined} aria-label={short ? label : undefined}
                className={`${pageTab(on)} max-[1180px]:px-2`}>
                {short || label}
                {/* A tool that cannot read the followed node is marked, not dimmed: it still
                    opens, for an upload. */}
                {why && !on && <span aria-hidden="true" className="ml-1 text-[10px] text-muted">·n/a</span>}
              </button>
            </span>
          )
        })}
      </div>
    </div>
  )
}
