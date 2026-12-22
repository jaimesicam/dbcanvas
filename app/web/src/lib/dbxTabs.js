// dbxTabs.js — the Database Explorer's query tabs across a reload. They are kept by the server,
// sealed (app/dbexplorer_history.go), never in browser storage: a statement can hold a password.
//
// What comes back is where a tab was and what was written in it. Not its result, not its session
// (the server has closed it or will), and not its arming: a tab that could write to a read-only
// database comes back unable to.
import { useEffect, useRef } from 'react'
import { dbxApi } from './dbxApi.js'

const VIEWS = new Set(['results', 'chart', 'explain'])

const blank = (t) => !t.connectionId && !(t.sql || '').trim() && !(t.command || '').trim() && !((t.mongo && t.mongo.collection) || '')

export function tabsToKeep(tabs, active) {
  const kept = tabs.filter((t) => !blank(t))
  return {
    active: Math.max(0, kept.findIndex((t) => t.key === active)),
    tabs: kept.map((t) => ({
      title: t.title, connectionId: t.connectionId, database: t.database, schema: t.schema, sql: t.sql, command: t.command,
      ...(t.mongo && t.mongo.collection ? { mongo: t.mongo } : {}), ...(t.params ? { params: t.params } : {}),
      limit: t.limit, view: VIEWS.has(t.view) ? t.view : 'results',
    })),
  }
}

// tabsFromKept makes tabs of what was kept. Only the fields named here are read, so nothing else
// in an answer could arm a tab or give it a session.
export function tabsFromKept(kept, newTab) {
  return ((kept && kept.tabs) || []).map((k) => newTab({
    ...(k.title ? { title: k.title } : {}), connectionId: k.connectionId || '', database: k.database || '', schema: k.schema || '',
    sql: k.sql || '', command: k.command || '', ...(k.mongo ? { mongo: k.mongo } : {}), ...(k.params ? { params: k.params } : {}),
    ...(k.limit ? { limit: k.limit } : {}), view: VIEWS.has(k.view) ? k.view : 'results',
  }))
}

// useKeptTabs brings the tabs back once, before what was opened meanwhile, and keeps them from
// then on. Until the kept ones were read nothing is saved, so a slow answer cannot be overwritten
// by an empty page.
export function useKeptTabs({ tabs, active, setTabs, setActive, newTab }) {
  const ready = useRef(false)
  const sent = useRef('')
  const now = useRef(null)
  now.current = { tabs, active }
  useEffect(() => {
    let on = true
    dbxApi.tabs().then((d) => {
      if (!on) return
      const back = tabsFromKept(d, newTab)
      sent.current = JSON.stringify(tabsToKeep(back, (back[d.active] || {}).key))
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
    const t = setTimeout(() => {
      const keep = tabsToKeep(tabs, active)
      const j = JSON.stringify(keep)
      if (j === sent.current) return
      dbxApi.saveTabs(keep).then(() => { sent.current = j }).catch(() => {}) // the next change tries again
    }, 600)
    return () => clearTimeout(t)
  }, [tabs, active])
}
