// Schema: the schema picture, schema notes, users and privileges, compare, and finding an object.
//
// Props, the same for every page of the Explorer (pages/DatabaseExplorer.jsx, PAGES):
//   conn, conns   the connection of the tab in use (or null), and all of them
//   tab           that tab: database, schema, sql, session
//   openTab(p)    a new query tab with these fields; the page switches to Query
//   openObject(conn, ref)  an object's own tab
//   runTab(tab)   run a tab returned by openTab
//   goPage(id)    another page of the Explorer
//   say(text)     a toast
//   onOpenValue   the value viewer
// Notes and Users get all of these, and the database and schema picked here.
import { useState } from 'react'
import { Icon } from '../Icons.jsx'
import { EmptyState } from '../ui.jsx'
import { ENGINE_LABEL } from '../../lib/dbxApi.js'
import { AccessView } from './AccessView.jsx'
import { SchemaNotes } from './SchemaNotes.jsx'
import { Compare } from './schema/Compare.jsx'
import { FindPane } from './schema/Find.jsx'
import { Picture } from './schema/Picture.jsx'
import { Where } from './schema/Where.jsx'

const VIEWS = [['picture', 'Picture'], ['notes', 'Notes'], ['users', 'Users'], ['compare', 'Compare'], ['find', 'Find']]

// What was open last, while the app is: going to a query and back returns to the same place.
let last = { view: 'picture', conn: '', where: { database: '', schema: '' }, around: '' }

// showInPicture makes this page open on the picture around one table (the table's Overview does).
export function showInPicture(conn, where, table) { last = { view: 'picture', conn: conn.id, where, around: table } }

export function SchemaPane(props) {
  const { conn, conns = [], tab, openObject, say } = props
  const [view, setViewState] = useState(last.view)
  const [own, setOwn] = useState({ conn: last.conn, ...last.where })
  // A database is picked for one connection; another connection starts at its tab's.
  const where = conn && own.conn === conn.id ? { database: own.database, schema: own.schema } : { database: (tab && tab.database) || '', schema: (tab && tab.schema) || '' }
  const setWhere = (w) => { last = { ...last, conn: conn.id, where: w, around: '' }; setOwn({ conn: conn.id, ...w }) }
  const setView = (v) => { last = { ...last, view: v }; setViewState(v) }

  const drawn = conn && ['mysql', 'postgres', 'mongodb'].includes(conn.engine)
  const needsConn = !conn && (view === 'picture' || view === 'notes' || view === 'users')
  const perDatabase = view === 'picture' ? drawn : view === 'notes' || view === 'users'
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-2 border-b bg-surface2/40 px-2 py-1">
        <div role="tablist" aria-label="Schema" className="flex items-center gap-0.5">
          {VIEWS.map(([id, label]) => (
            <button key={id} type="button" role="tab" aria-selected={view === id} onClick={() => setView(id)}
              className={`rounded px-2 py-1 text-xs ${view === id ? 'bg-surface font-medium shadow-sm' : 'text-muted hover:bg-surface/60'}`}>{label}</button>
          ))}
        </div>
        {conn && perDatabase && <Where key={conn.id} conn={conn} value={where} onChange={setWhere} />}
      </div>
      <div className="min-h-0 flex-1 overflow-hidden">
        {needsConn && <EmptyState icon={<Icon.Database size={18} />} title="Pick a connection" text="Click one in the list on the left. This page reads the connection of the tab in use." />}
        {view === 'picture' && conn && (drawn
          ? <Picture key={conn.id} conn={conn} where={where} start={last.conn === conn.id ? last.around : ''} openObject={openObject} say={say} />
          : <EmptyState icon={<Icon.Table size={18} />} title="No picture for this connection" text={`${ENGINE_LABEL[conn.engine] || 'This database'} has no references between ${conn.engine === 'valkey' ? 'keys' : 'tables'} to draw.`} />)}
        {view === 'notes' && conn && <SchemaNotes {...props} database={where.database} schema={where.schema} />}
        {view === 'users' && conn && <AccessView {...props} database={where.database} schema={where.schema} />}
        {view === 'compare' && <Compare conn={conn} conns={conns} where={where} say={say} openTab={props.openTab} />}
        {view === 'find' && <FindPane conn={conn} conns={conns} openObject={openObject} autoFocus />}
      </div>
    </div>
  )
}
