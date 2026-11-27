import { useRef } from 'react'
import { DIAGNOSE_TABS } from '../lib/route.js'

// DiagnoseTabs is the head of the Diagnose workspace: its title, and a tab per tool. Each tab
// is a page of its own (App.jsx keeps every opened page mounted), so a capture being read in
// one tab keeps going while another is shown. The Kubernetes tools sit together at the end.
// Arrow keys move between tabs, Home and End jump to the ends.
export default function DiagnoseTabs({ active, nav, onOpen }) {
  const list = useRef(null)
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
      </div>
      <div ref={list} role="tablist" aria-label="Diagnose tools" onKeyDown={key}
        className="flex items-center gap-1 overflow-x-auto overflow-y-hidden border-b">
        {tabs.map(([id, , label], i) => {
          const on = id === active
          const k8sStart = id === 'k8s-states' && i > 0
          return (
            <span key={id} className="flex items-center">
              {k8sStart && <span aria-hidden="true" className="mx-2 h-4 w-px bg-current opacity-20" />}
              <button type="button" role="tab" data-tab={id} aria-selected={on} tabIndex={on ? 0 : -1}
                onClick={() => onOpen(id)}
                className={`-mb-px whitespace-nowrap border-b-2 px-3 py-2 text-[13px] ${on ? 'border-primary font-semibold text-fg' : 'border-transparent text-muted hover:text-fg'}`}>
                {label}
              </button>
            </span>
          )
        })}
      </div>
    </div>
  )
}
