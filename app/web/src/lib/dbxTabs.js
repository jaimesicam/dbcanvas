// dbxTabs.js — the Database Explorer's query tabs across a reload. They are kept by the server,
// sealed (app/dbexplorer_history.go), never in browser storage: a statement can hold a password.
//
// What comes back is where a tab was and what was written in it. Not its result, not its session
// (the server has closed it or will), and not its arming: a tab that could write to a read-only
// database comes back unable to.
//
// Two windows share the kept tabs. Each tab has an id and a rev, and a window sends only the tabs it
// changed and the ids it closed, so it never writes over the others' tabs. When both changed the
// same one, the server keeps both and says which id the later one got.
import { useEffect, useRef } from 'react'
import { dbxApi } from './dbxApi.js'

const VIEWS = new Set(['results', 'chart', 'explain'])
const ROWS = new Set(['grid', 'records', 'transposed']) // how a result reads (DbxGrid's modes)

const blank = (t) => !t.connectionId && !(t.sql || '').trim() && !(t.command || '').trim() && !((t.mongo && t.mongo.collection) || '')
const some = (o) => o && Object.keys(o).length > 0

// tabToKeep is one tab as it is kept, null for one with nothing in it. splitOf is the id of the tab it
// stands beside.
export function tabToKeep(t, splitOf = '') {
  if (blank(t) || t.kept) return null // a result in a tab of its own is not kept across a reload
  const pinned = t.pinned && t.pinned.set ? t.pinned.set.statement : t.pinnedStatement
  return {
    title: t.title, connectionId: t.connectionId, database: t.database, schema: t.schema, sql: t.sql, command: t.command,
    ...(t.mongo && t.mongo.collection ? { mongo: t.mongo } : {}), ...(some(t.params) ? { params: t.params } : {}), ...(some(t.paramTypes) ? { paramTypes: t.paramTypes } : {}),
    limit: t.limit, view: VIEWS.has(t.view) ? t.view : 'results', ...(t.runAs ? { runAs: t.runAs } : {}), ...(pinned ? { pinned } : {}), ...(ROWS.has(t.rowsView) ? { rowsView: t.rowsView } : {}),
    ...(t.measure ? { measure: true } : {}), ...(t.rowsOn === 'server' ? { rowsOn: 'server' } : {}), ...(splitOf ? { splitOf } : {}),
  }
}

// tabsFromKept makes tabs of what was kept. Only the fields named here are read, so nothing else
// in an answer could arm a tab or give it a session.
export function tabsFromKept(kept, newTab) {
  const from = (kept && kept.tabs) || []
  const tabs = from.map((k) => newTab({
    ...(k.title ? { title: k.title } : {}), connectionId: k.connectionId || '', database: k.database || '', schema: k.schema || '',
    sql: k.sql || '', command: k.command || '', ...(k.mongo ? { mongo: k.mongo } : {}), ...(k.params ? { params: k.params } : {}), ...(k.paramTypes ? { paramTypes: k.paramTypes } : {}),
    ...(k.limit ? { limit: k.limit } : {}), view: VIEWS.has(k.view) ? k.view : 'results', ...(k.runAs ? { runAs: k.runAs } : {}), ...(k.pinned ? { pinnedStatement: k.pinned } : {}), ...(ROWS.has(k.rowsView) ? { rowsView: k.rowsView } : {}),
    ...(k.measure === true ? { measure: true, options: { measure: true } } : {}), ...(k.rowsOn === 'server' ? { rowsOn: 'server' } : {}),
  }))
  // Two that stood side by side do so again.
  from.forEach((k, i) => {
    const j = k.splitOf ? from.findIndex((x) => x.id === k.splitOf) : -1
    if (j < 0 || j === i || tabs[j].split || tabs[j].splitOf || tabs[i].split) return
    Object.assign(tabs[j], { split: tabs[i].key, splitAt: Date.now() })
    tabs[i].splitOf = tabs[j].key
  })
  return tabs
}

const newId = () => `t${Date.now().toString(36)}${Math.random().toString(36).slice(2, 10)}`

// KeptTabs is what a window knows of the kept tabs: for each of its own the id, the rev it last
// read and what it was then.
export class KeptTabs {
  constructor() { this.known = new Map() }

  // read takes the kept tabs and the page's tabs made from them, in the same order.
  read(kept, tabs) {
    kept.tabs.forEach((k, i) => this.known.set(tabs[i].key, { id: k.id, rev: k.rev || 0, was: '' }))
    for (const t of tabs) this.known.get(t.key).was = JSON.stringify(tabToKeep(t, this.beside(t)))
  }

  // beside is the kept id of the tab a split's second half stands beside.
  beside(t) { return (t.splitOf && (this.known.get(t.splitOf) || {}).id) || '' }

  // changes is what to send, null when nothing changed since the last time.
  changes(tabs, active) {
    const out = { active: '', tabs: [], closed: [] }
    const keys = new Set()
    for (const t of tabs) {
      const k = tabToKeep(t, this.beside(t))
      if (!k) continue
      keys.add(t.key)
      if (!this.known.has(t.key)) this.known.set(t.key, { id: newId(), rev: 0, was: '' })
      const mine = this.known.get(t.key)
      if (JSON.stringify(k) !== mine.was) out.tabs.push({ id: mine.id, rev: mine.rev, ...k })
      if (t.key === active) out.active = mine.id
    }
    for (const [key, v] of this.known) if (!keys.has(key)) out.closed.push(v.id)
    const same = !out.tabs.length && !out.closed.length && out.active === this.active
    return same ? null : out
  }

  // saved takes the server's answer to changes.
  saved(sent, answer) {
    this.active = (answer.copies || {})[sent.active] || sent.active
    const closed = new Set(sent.closed)
    const byId = new Map(sent.tabs.map(({ id, rev, ...k }) => [id, k]))
    for (const [key, v] of [...this.known]) {
      if (closed.has(v.id)) { this.known.delete(key); continue }
      if (!byId.has(v.id)) continue
      const id = (answer.copies || {})[v.id] || v.id
      this.known.set(key, { id, rev: (answer.revs || {})[id] || v.rev, was: JSON.stringify(byId.get(v.id)) })
    }
  }
}

// useKeptTabs brings the tabs back once, before what was opened meanwhile, and keeps them from
// then on. Until the kept ones were read nothing is saved, so a slow answer cannot be overwritten
// by an empty page.
export function useKeptTabs({ tabs, active, setTabs, setActive, newTab, say }) {
  const ready = useRef(false)
  const kept = useRef(null)
  if (!kept.current) kept.current = new KeptTabs()
  const busy = useRef(false)
  const now = useRef(null)
  now.current = { tabs, active }
  useEffect(() => {
    let on = true
    dbxApi.tabs().then((d) => {
      if (!on) return
      const back = tabsFromKept(d, newTab)
      if (back.length) kept.current.read(d, back)
      ready.current = true
      if (!back.length) return
      const opened = now.current.tabs.filter((t) => !blank(t))
      setTabs([...back, ...opened])
      setActive(opened.length ? now.current.active : (back[d.active] || back[0]).key)
    }).catch(() => {}) // not read: nothing is saved over them either
    return () => { on = false }
  }, []) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!ready.current) return undefined
    let timer
    const send = async () => {
      if (busy.current) { timer = setTimeout(send, 300); return } // one at a time: each needs the revs of the last
      const out = kept.current.changes(now.current.tabs, now.current.active)
      if (!out) return
      busy.current = true
      try {
        const answer = await dbxApi.saveTabs(out)
        kept.current.saved(out, answer || {})
        if (say && Object.keys((answer && answer.copies) || {}).length) say('This tab was changed in another window too. Both are kept.')
      } catch { /* the next change tries again */ } finally { busy.current = false }
    }
    timer = setTimeout(send, 600)
    return () => clearTimeout(timer)
  }, [tabs, active]) // eslint-disable-line react-hooks/exhaustive-deps
}
