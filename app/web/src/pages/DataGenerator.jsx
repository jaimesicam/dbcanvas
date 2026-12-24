import { useEffect, useMemo, useState } from 'react'
import { Reveal } from '../components/Reveal.jsx'
import { engineName } from '../lib/engines.js'
import { Icon } from '../components/Icons.jsx'
import { Card, Button, Badge, Field, inputCls, FirstUse, EmptyState, ConfirmButton, pageTabs, pageTab } from '../components/ui.jsx'
import { datagenApi, genLabel, BSON_TYPES, mongoChoices, defaultGenFor, jobEndpoint } from '../lib/datagenApi.js'
import { usePolling } from '../lib/usePolling.jsx'
import { TOOL_HELP } from '../lib/help.js'
import { useLiveRefresh } from '../lib/useRefresh.jsx'
import { TargetPicker } from '../components/TargetPicker.jsx'
import { sendHandoff, useHandoff } from '../lib/handoff.js'
import { openStackInDesigner } from '../lib/stackNav.js'

// Data Generator — pick a running PostgreSQL/MySQL/MongoDB connection provisioned by Database
// Stacks, then either fill an existing table (or collection) with a generator per column, or
// create a whole related schema from a scenario (an online store, an HR application, …) and
// fill it in one job. Jobs are listed beside, running and recent: a job started before leaving
// the page is still there to watch and cancel when coming back.

// metaToMFields converts an introspected MongoDB field tree into the editable client schema,
// recursing into embedded documents and array elements.
const metaToMFields = (cols) => (cols || []).map((c) => ({
  // A JSON Schema's enum or range, or a reference's collection, start as the options.
  name: c.name, udt: c.udt, generator: c.generator, options: { ...(c.suggest || {}) }, note: c.note,
  // Skip _id by default so MongoDB assigns it server-side — otherwise a second run collides on
  // the duplicate key. Untick to generate ObjectIds client-side.
  skip: c.name === '_id',
  fields: c.fields ? metaToMFields(c.fields).map((f) => ({ ...f, skip: false })) : (c.udt === 'object' ? [] : undefined),
  elem: c.elem ? { ...metaToMFields([c.elem])[0], skip: false } : undefined,
}))

// mfieldToCfg serializes one editable field (and its nesting) back into the request schema.
const mfieldToCfg = (f) => ({
  name: f.name, udt: f.udt, generator: f.generator, skip: !!f.skip, options: cleanOpts(f.options),
  fields: f.udt === 'object' && f.fields ? f.fields.map(mfieldToCfg) : undefined,
  elem: f.udt === 'array' && f.elem ? mfieldToCfg(f.elem) : undefined,
})

// cleanOpts drops options left empty, so an emptied box means "the default".
const cleanOpts = (o) => Object.fromEntries(Object.entries(o || {}).filter(([, v]) => v !== undefined && v !== ''))

// connTarget is a connection as a target of the shared picker.
const connTarget = (c) => ({
  key: `${c.stackId}:${c.nodeId}`, stackId: c.stackId, stackName: c.stackName, kind: 'node', engine: c.engine,
  node: { id: c.nodeId, label: c.label || c.nodeId, type: c.type }, conn: c,
  // A replica is listed but marked (its inserts would be refused); a proxy says what it fronts.
  hint: c.role === 'proxy' ? `proxy → ${c.via || engineName(c.engine, c.type)}`
    : c.role === 'replica' ? `${engineName(c.engine, c.type)} · replica, refuses writes` : engineName(c.engine, c.type),
})

const STATUS_TONE = { done: 'success', running: 'primary', partial: 'warning', canceled: 'warning', interrupted: 'warning', error: 'danger' }

export default function DataGenerator() {
  const [conns, setConns] = useState(null)
  const [conn, setConn] = useState(null)
  const [mode, setMode] = useState('table') // table | set | scenario
  const [deployOpen, setDeployOpen] = useState(false) // the "deploy a server for a scenario" card
  const [dbs, setDbs] = useState([]) // null while a connection's databases are being read
  const [sampling, setSampling] = useState(false)
  const [db, setDb] = useState('')
  const [tables, setTables] = useState([])
  const [tableFilter, setTableFilter] = useState('')
  const [sel, setSel] = useState(null) // {schema, table}
  const [meta, setMeta] = useState(null)
  const [cfg, setCfg] = useState({}) // column name -> {generator, skip, options}
  const [mfields, setMfields] = useState([]) // MongoDB: editable field schema (add/remove/retype)
  const [opts, setOpts] = useState({ rows: 1000, batch: 1000, threads: 4, seed: 0, stopOnError: true, fkSampleSize: 500, mode: 'rows', rateLimit: 0, targetMiB: 1024, truncate: false, truncateConfirm: '', churnUpdate: 0, churnDelete: 0, output: '' })
  const [preview, setPreview] = useState(null)
  const [previewRows, setPreviewRows] = useState(10)
  const [test, setTest] = useState(null)
  const [job, setJob] = useState(null)
  const [busy, setBusy] = useState('')
  const [err, setErr] = useState('')
  const [jobsTick, setJobsTick] = useState(0)

  const loadConns = () => datagenApi
    .connections()
    .then((d) => setConns(Array.isArray(d) ? d : []))
    .catch((e) => {
      setErr(`Could not load connections: ${e.message}. If you just updated, rebuild & restart the backend.`)
      setConns([])
    })
  useEffect(() => { loadConns() }, [])

  // Refresh re-reads the lists down to where the user has got — connections, then
  // that connection's databases, then that database's tables — and stops short of
  // the table's columns, which would throw away the generators picked for them.
  useLiveRefresh(async () => {
    await loadConns()
    setJobsTick((n) => n + 1)
    if (!conn || conn.engine === 'valkey') return
    try {
      setDbs((await datagenApi.databases(conn.stackId, conn.nodeId)) || [])
      if (db) setTables((await datagenApi.tables(conn.stackId, conn.nodeId, db)) || [])
    } catch (e) { setErr(e.message) }
  })

  async function pickConn(c) {
    setConn(c); setDb(''); setDbs(null); setTables([]); setSel(null); setMeta(null); setPreview(null); setTest(null); setJob(null); setErr('')
    if (c.engine === 'valkey') { setDbs([]); return } // keys, not databases: the Valkey panel
    try {
      const list = await datagenApi.databases(c.stackId, c.nodeId)
      setDbs(list || [])
    } catch (e) { setDbs([]); setErr(e.message) }
  }

  // A fresh server has nothing to fill: this creates dbcanvas_sample (the starter scenario:
  // customers and orders, filled) and opens it, so step 2 always has a way forward.
  async function createSample() {
    setSampling(true); setErr('')
    try {
      const out = await datagenApi.sampleSchema(conn.stackId, conn.nodeId)
      setDbs((await datagenApi.databases(conn.stackId, conn.nodeId)) || [])
      await pickDb(out.database)
      setJobsTick((n) => n + 1)
    } catch (e) { setErr(e.message) } finally { setSampling(false) }
  }
  const sampleButton = (
    <Button size="sm" onClick={createSample} disabled={sampling}>
      {sampling ? 'Creating and filling…' : 'Create a sample data set'}
    </Button>
  )

  async function pickDb(name, c = conn) {
    setDb(name); setSel(null); setMeta(null); setPreview(null); setTest(null); setErr('')
    try { const list = (await datagenApi.tables(c.stackId, c.nodeId, name)) || []; setTables(list); return list }
    catch (e) { setErr(e.message); return [] }
  }

  // A table sent by the Database Explorer: its server, database and table picked, nothing generated.
  const [sent, setSent] = useState(null)
  useHandoff('dg.open', (raw) => { try { setSent(JSON.parse(raw)) } catch { /* not one of ours */ } })
  useEffect(() => {
    if (!sent || conns === null) return
    const h = sent
    setSent(null)
    const c = h.nodeIds.map((id) => conns.find((x) => String(x.stackId) === String(h.stackId) && String(x.nodeId) === id)).find(Boolean)
    if (!c) { setErr(`${h.label || 'That server'} is not among the servers this page can fill.`); return }
    setMode('table')
    ;(async () => {
      await pickConn(c)
      if (!h.database) return
      const list = await pickDb(h.database, c)
      const t = list.find((x) => x.table === h.table && (!h.schema || !x.schema || x.schema === h.schema))
      if (t) await pickTable(t, c, h.database)
      else if (h.table) setErr(`${h.table} is not among the tables of ${h.database} on ${c.label || c.nodeId}.`)
    })()
  }, [sent, conns]) // eslint-disable-line react-hooks/exhaustive-deps

  const isMongo = conn?.engine === 'mongodb'
  const isValkey = conn?.engine === 'valkey'
  // MongoDB has no foreign keys, so no Several tables tab.
  useEffect(() => { if (isMongo && mode === 'set') setMode('table') }, [isMongo, mode])

  async function pickTable(t, c = conn, database = db) {
    setSel(t); setMeta(null); setPreview(null); setTest(null); setJob(null); setErr('')
    try {
      const m = await datagenApi.columns(c.stackId, c.nodeId, database, t.schema || '', t.table)
      setMeta(m)
      if (c.engine === 'mongodb') {
        setMfields(metaToMFields(m.columns))
      } else {
        const c0 = {}
        for (const col of m.columns) c0[col.name] = { generator: col.generator, skip: false, options: {} }
        setCfg(c0)
      }
    } catch (e) { setErr(e.message) }
  }

  const buildCfg = () => ({
    database: db, schema: sel.schema || '', table: sel.table,
    rows: Number(opts.rows), batch: Number(opts.batch), threads: Number(opts.threads),
    seed: Number(opts.seed), stopOnError: opts.stopOnError, fkSampleSize: Number(opts.fkSampleSize),
    // Run modes (app/datagen_modes.go): a row count, a size on disk, or a trickle until stopped.
    mode: opts.mode === 'rows' ? '' : opts.mode, rateLimit: Number(opts.rateLimit) || 0,
    targetBytes: opts.mode === 'size' ? Math.round(Number(opts.targetMiB) * 1048576) : 0,
    truncate: !!opts.truncate, truncateConfirm: opts.truncate ? opts.truncateConfirm : '',
    // Churn (app/datagen_churn.go): updates and deletes after the load.
    churnUpdatePct: isMongo ? 0 : Number(opts.churnUpdate) || 0, churnDeletePct: isMongo ? 0 : Number(opts.churnDelete) || 0,
    // Write to a file (app/datagen_file.go) instead of the table.
    output: isMongo ? '' : opts.output,
    columns: isMongo
      ? mfields.map(mfieldToCfg)
      : meta.columns.map((c) => ({
          name: c.name, generator: cfg[c.name]?.generator || c.generator,
          skip: !!cfg[c.name]?.skip, options: cleanOpts(cfg[c.name]?.options),
        })),
  })

  // A template brings its row count, batch and workers along when it saved them.
  const applyTplOpts = (t) => setOpts((o) => ({ ...o, ...(t.rows ? { rows: t.rows } : {}), ...(t.batch ? { batch: t.batch } : {}), ...(t.threads ? { threads: t.threads } : {}) }))

  // The page refuses what the server would refuse, before sending it.
  const optProblem = (() => {
    const n = (v) => Number(v)
    const churning = !isMongo && (n(opts.churnUpdate) > 0 || n(opts.churnDelete) > 0)
    if (!(n(opts.churnUpdate) >= 0 && n(opts.churnUpdate) <= 100 && n(opts.churnDelete) >= 0 && n(opts.churnDelete) <= 100)) return 'Churn percentages go from 0 to 100'
    if (churning && opts.mode === 'trickle') return 'A trickle never ends, so churn cannot come after it'
    if (opts.output && (opts.mode !== 'rows' || opts.truncate || churning)) return 'Writing to a file goes with a row count only: no size target, trickle, emptying or churn'
    if (opts.mode === 'rows' && !(n(opts.rows) >= 1 && n(opts.rows) <= 1e9) && !(n(opts.rows) === 0 && churning)) return 'Total rows must be between 1 and 1,000,000,000 (0 with churn: only update and delete)'
    if (opts.mode === 'size' && !(n(opts.targetMiB) >= 1 && n(opts.targetMiB) <= 16 * 1048576)) return 'The target size must be between 1 MiB and 16 TiB'
    if (!(n(opts.rateLimit) >= 0 && n(opts.rateLimit) <= 1e7)) return 'Rows per second must be between 0 (no limit) and 10,000,000'
    if (opts.mode === 'trickle' && !(n(opts.rateLimit) > 0)) return 'A trickle needs a rate: set rows per second'
    if (!(n(opts.batch) >= 1 && n(opts.batch) <= 20000)) return 'Batch size must be between 1 and 20,000'
    if (!(n(opts.threads) >= 1 && n(opts.threads) <= 16)) return 'Workers must be between 1 and 16'
    if (!isMongo && !(n(opts.fkSampleSize) >= 1 && n(opts.fkSampleSize) <= 100000)) return 'FK sample must be between 1 and 100,000'
    return ''
  })()

  // Emptying the table first is confirmed by typing its name; only Generate waits for that
  // (Preview and Test insert never empty anything, so they are sent without it).
  const runProblem = optProblem || (opts.truncate && opts.truncateConfirm !== sel?.table ? `Type ${sel?.table} to confirm emptying it first` : '')
  const dryCfg = () => ({ ...buildCfg(), truncate: false, truncateConfirm: '', churnUpdatePct: 0, churnDeletePct: 0, output: '', rows: Math.max(1, Number(opts.rows) || 0) })

  async function doPreview() {
    setBusy('preview'); setErr(''); setPreview(null)
    try { setPreview(await datagenApi.preview(conn.stackId, conn.nodeId, dryCfg(), previewRows)) }
    catch (e) { setErr(e.message) }
    finally { setBusy('') }
  }

  async function doTest() {
    setBusy('test'); setErr(''); setTest(null)
    try { setTest(await datagenApi.testInsert(conn.stackId, conn.nodeId, dryCfg())) }
    catch (e) { setErr(e.message) }
    finally { setBusy('') }
  }

  async function doGenerate() {
    setBusy('generate'); setErr('')
    try {
      const { jobId } = await datagenApi.generate(conn.stackId, conn.nodeId, buildCfg())
      setJob({ id: jobId, status: 'running', inserted: 0, total: opts.mode === 'rows' ? Number(opts.rows) : 0, mode: opts.mode === 'rows' ? '' : opts.mode, phase: 'test insert' })
      setJobsTick((n) => n + 1)
    } catch (e) { setErr(e.message) }
    finally { setBusy('') }
  }

  // Poll job progress while running; when it ends, the table's row count is refreshed.
  const jobId = job?.id
  const running = job?.status === 'running'
  usePolling(async () => {
    try {
      const j = await datagenApi.job(jobId)
      setJob(j)
      if (j.status !== 'running') {
        setJobsTick((n) => n + 1)
        if (conn && db) datagenApi.tables(conn.stackId, conn.nodeId, db).then((t) => setTables(t || [])).catch(() => {})
      }
    } catch { /* keep last */ }
  }, 800, { enabled: !!jobId && running })

  const setGen = (name, generator) => setCfg((p) => ({ ...p, [name]: { ...p[name], generator, options: {} } }))
  const setSkip = (name, skip) => setCfg((p) => ({ ...p, [name]: { ...p[name], skip } }))
  const setOpt = (name, k, v) => setCfg((p) => ({ ...p, [name]: { ...p[name], options: { ...(p[name]?.options || {}), [k]: v } } }))
  const addField = () => setMfields((p) => [...p, newMField(p.length + 1)])
  const bulk = (fn) => setCfg((p) => {
    const next = { ...p }
    for (const c of meta.columns) next[c.name] = fn(c, next[c.name] || {})
    return next
  })

  const filteredTables = useMemo(
    () => tables.filter((t) => `${t.schema}.${t.table}`.toLowerCase().includes(tableFilter.toLowerCase())),
    [tables, tableFilter],
  )
  const insertCols = meta?.columns.filter((c) => {
    const g = cfg[c.name]?.generator || c.generator
    return !cfg[c.name]?.skip && g !== 'skip' && g !== 'default' && !c.isGenerated
  }) || []
  const fkCols = meta?.columns.filter((c) => c.fk) || []
  const mongoInsertCount = mfields.filter((f) => !f.skip && f.generator !== 'skip').length

  return (
    <div className="grid gap-4 xl:grid-cols-[minmax(0,1fr)_320px]">
      <div className="min-w-0 space-y-4">
        <Reveal of={err} role="alert" className="flex items-center gap-2 rounded-lg border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">
          <Icon.Bell size={16} /> <span className="min-w-0 break-words">{err}</span>
        </Reveal>

        {/* Step 1 — connection */}
        <Card title="1 · Connection">
          {conns === null ? (
            <p className="text-sm text-muted">Loading connections…</p>
          ) : conns.length === 0 ? (
            <EmptyState icon={<Icon.Database size={18} />} title="No database is running"
              text="The generator fills a table on a running PostgreSQL, MySQL or MongoDB node. Deploy a stack that has one, and it is listed here — or deploy a server for a scenario below."
              action={<span className="flex gap-2">
                <Button size="sm" onClick={() => setDeployOpen(true)}><Icon.Sparkles size={14} /> Deploy a server for a scenario</Button>
                <Button size="sm" variant="outline" onClick={() => { location.hash = 'stacks' }}><Icon.Stacks size={14} /> Open Stacks</Button>
              </span>} />
          ) : (
            // The shared target picker (components/TargetPicker.jsx): the node, named as every tool
            // names a target — stack › node.
            <div className="flex max-w-3xl flex-wrap items-end gap-3">
              <div className="min-w-0 flex-1">
                <TargetPicker label="Connection" targets={conns.map(connTarget)}
                  value={conn ? `${conn.stackId}:${conn.nodeId}` : null}
                  onChange={(t) => pickConn(t.conn)} placeholder="Pick a running database node" />
              </div>
              <button type="button" className="pb-2 text-sm text-primary hover:underline" onClick={() => setDeployOpen((v) => !v)}>or deploy a new server for a scenario</button>
            </div>
          )}
        </Card>

        {deployOpen && <DeployForScenario onClose={() => setDeployOpen(false)} onChanged={() => { loadConns(); setJobsTick((n) => n + 1) }} />}

        {!conn && conns?.length > 0 && (
          <FirstUse title="How it goes" steps={[
            { title: 'Pick a running node', text: 'Under Connection, above: any PostgreSQL, MySQL or MongoDB node that is running.' },
            { title: 'Fill a table, or create a data set', text: 'Fill a table that exists, or pick a scenario — an online store, an HR application — and DBCanvas creates the tables and fills them.' },
            { title: 'Generate', text: 'Check the shape with Preview and Test insert, then watch it fill. Jobs stay listed on the right.' },
          ]} />
        )}

        {conn && isValkey && (
          <ValkeyPanel key={`${conn.stackId}:${conn.nodeId}`} conn={conn} onChanged={() => setJobsTick((n) => n + 1)} />
        )}

        {conn && !isValkey && (
          <div className={pageTabs} role="tablist">
            <button role="tab" aria-selected={mode === 'table'} className={pageTab(mode === 'table')} onClick={() => setMode('table')}>
              <Icon.Table size={14} /> Existing {isMongo ? 'collection' : 'table'}
            </button>
            {!isMongo && (
              <button role="tab" aria-selected={mode === 'set'} className={pageTab(mode === 'set')} onClick={() => setMode('set')}>
                <Icon.Database size={14} /> Several tables
              </button>
            )}
            <button role="tab" aria-selected={mode === 'scenario'} className={pageTab(mode === 'scenario')} onClick={() => setMode('scenario')}>
              <Icon.Sparkles size={14} /> Scenario
            </button>
          </div>
        )}

        {conn && !isValkey && mode === 'set' && !isMongo && (
          <SetPanel key={`${conn.stackId}:${conn.nodeId}`} conn={conn} onChanged={() => setJobsTick((n) => n + 1)} />
        )}

        {conn && !isValkey && mode === 'scenario' && (
          <ScenarioPanel key={`${conn.stackId}:${conn.nodeId}`} conn={conn} onChanged={() => { setJobsTick((n) => n + 1); pickConn(conn).then(() => setMode('scenario')) }} />
        )}

        {/* Step 2 — database + table */}
        {conn && !isValkey && mode === 'table' && (
          <Card title={`2 · Database & ${isMongo ? 'collection' : 'table'}`} subtitle={`Browse databases, then pick a target ${isMongo ? 'collection' : 'table'}`}>
            {dbs === null && <div className="mb-3 text-sm text-muted">Reading databases…</div>}
            {dbs?.length === 0 && (
              <EmptyState icon={<Icon.Database size={18} />} title="No databases on this node yet"
                text={`Create dbcanvas_sample with customers and orders ${isMongo ? 'collections' : 'tables'}, filled, or open the Scenario tab for a whole data set.`}
                action={sampleButton} />
            )}
            <div className="mb-3 flex flex-wrap gap-2">
              {(dbs || []).map((d) => (
                <button key={d} onClick={() => pickDb(d)}
                  className={`rounded-md border px-2.5 py-1 text-sm ${db === d ? 'border-primary bg-primary/10' : 'hover:bg-surface2'}`}>
                  {d}
                </button>
              ))}
            </div>
            {db && (
              <>
                <input aria-label={isMongo ? 'Filter collections' : 'Filter tables'} value={tableFilter} onChange={(e) => setTableFilter(e.target.value)} placeholder={`Filter ${isMongo ? 'collections' : 'tables'}…`} className={`${inputCls} mb-2`} />
                <div className="max-h-56 overflow-auto rounded-lg border">
                  {filteredTables.length === 0 && (tables.length === 0
                    ? <EmptyState title={`No ${isMongo ? 'collections' : 'tables'} in ${db}`}
                        text={`The generator fills an existing ${isMongo ? 'collection' : 'table'}. Create the sample data set, or a scenario, or create your own and press Refresh.`}
                        action={sampleButton} />
                    : <div className="px-3 py-4 text-center text-sm text-muted">No {isMongo ? 'collections' : 'tables'} match</div>)}
                  {filteredTables.map((t) => {
                    const on = sel && sel.schema === t.schema && sel.table === t.table
                    return (
                      <button key={`${t.schema}.${t.table}`} onClick={() => pickTable(t)}
                        className={`flex w-full items-center justify-between px-3 py-1.5 text-sm ${on ? 'bg-primary/10 text-primary' : 'hover:bg-surface2'}`}>
                        <span className="flex items-center gap-2">
                          <span>{t.schema ? <span className="text-muted">{t.schema}.</span> : null}{t.table}</span>
                          {t.partitioned && <Badge tone="accent">partitioned</Badge>}
                        </span>
                        <span className="text-xs text-muted">{t.exact ? '' : '~'}{(t.estRows || 0).toLocaleString()} {isMongo ? 'docs' : 'rows'}</span>
                      </button>
                    )
                  })}
                </div>
              </>
            )}
          </Card>
        )}

        {/* Step 3 — MongoDB field editor */}
        {mode === 'table' && meta && isMongo && (
          <Card
            title="3 · Field template"
            subtitle={`${meta.database}.${meta.table} · all BSON types, nested fields included`}
            action={<Button size="sm" variant="subtle" onClick={addField}><Icon.Plus size={14} /> Add field</Button>}
          >
            <TemplateBar engine={conn.engine} meta={meta} opts={opts} current={() => mfields.map(mfieldToCfg)}
              apply={(t) => { setMfields(t.columns.map(cfgToMField)); applyTplOpts(t) }} />
            <MongoFieldList fields={mfields} onChange={setMfields} depth={0} />
          </Card>
        )}

        {/* Step 3 — column template */}
        {mode === 'table' && meta && !isMongo && (
          <Card
            title="3 · Column template"
            subtitle={`${meta.schema}.${meta.table}${meta.storageEngine ? ` · ${meta.storageEngine}` : ''}`}
            action={
              <div className="flex flex-wrap items-center gap-1">
                {meta.isHypertable && <Badge tone="primary">TimescaleDB hypertable · {meta.timeColumn}</Badge>}
                {meta.partitioned && <Badge tone="accent">partitioned</Badge>}
                <Button size="sm" variant="ghost" title="Every column back to its inferred generator" onClick={() => bulk((c) => ({ generator: c.generator, skip: false, options: {} }))}>Reset</Button>
                <Button size="sm" variant="ghost" title="Skip every column that may be NULL" onClick={() => bulk((c, cur) => ({ ...cur, skip: c.nullable && !c.isPrimaryKey ? true : cur.skip }))}>Skip nullable</Button>
              </div>
            }
          >
            <TemplateBar engine={conn.engine} meta={meta} opts={opts}
              current={() => meta.columns.map((c) => ({ name: c.name, generator: cfg[c.name]?.generator || c.generator, skip: !!cfg[c.name]?.skip, options: cleanOpts(cfg[c.name]?.options) }))}
              apply={(t) => {
                const by = Object.fromEntries(t.columns.map((c) => [c.name, c]))
                setCfg(Object.fromEntries(meta.columns.map((c) => [c.name, by[c.name]
                  ? { generator: by[c.name].generator || c.generator, skip: !!by[c.name].skip, options: by[c.name].options || {} }
                  : { generator: c.generator, skip: false, options: {} }])))
                applyTplOpts(t)
              }} />
            {meta.warnings?.length > 0 && (
              <ul className="mb-3 space-y-1 rounded-lg border border-warning/40 bg-warning/10 px-3 py-2 text-xs text-warning">
                {meta.warnings.map((w) => <li key={w}>{w}</li>)}
              </ul>
            )}
            {meta.uniqueGroups?.length > 0 && (
              <p className="mb-2 text-xs text-muted">Unique together: {meta.uniqueGroups.map((g) => `(${g.join(', ')})`).join(' · ')}</p>
            )}
            <div className="overflow-auto rounded-lg border">
              <table className="w-full text-sm">
                <thead className="bg-surface2 text-xs text-muted">
                  <tr>
                    <th className="px-3 py-2 text-left">Column</th>
                    <th className="px-3 py-2 text-left">Type</th>
                    <th className="px-3 py-2 text-left">Flags</th>
                    <th className="px-3 py-2 text-left">Generator</th>
                    <th className="px-3 py-2 text-left">Options</th>
                  </tr>
                </thead>
                <tbody>
                  {meta.columns.map((c) => {
                    const g = cfg[c.name]?.generator || c.generator
                    const skip = !!cfg[c.name]?.skip
                    return (
                      <tr key={c.name} className={`border-t align-top ${skip ? 'opacity-40' : ''} ${test && !test.ok && test.column === c.name ? 'bg-danger/10' : ''}`}>
                        <td className="px-3 py-1.5 font-medium">{c.name}</td>
                        <td className="px-3 py-1.5 text-muted">
                          {c.dataType}{c.vectorDim > 0 ? ` (${c.vectorDim})` : ''}
                          {c.domain && <div className="text-[11px]">domain</div>}
                        </td>
                        <td className="px-3 py-1.5"><ColumnFlags c={c} /></td>
                        <td className="min-w-[11rem] px-3 py-1.5">
                          <select aria-label={`Generator for ${c.name}`} value={g} onChange={(e) => setGen(c.name, e.target.value)} className={`${inputCls} py-1`}>
                            {c.generators.map((o) => <option key={o} value={o}>{genLabel(o)}{o === c.generator ? ' ·' : ''}</option>)}
                          </select>
                        </td>
                        <td className="px-3 py-1.5">
                          <div className="flex flex-wrap items-center gap-2">
                            <GenOptions gen={g} nullable={c.nullable} vectorDim={c.vectorDim} opts={cfg[c.name]?.options || {}} setOpt={(k, v) => setOpt(c.name, k, v)}
                              columns={meta.columns.map((x) => x.name).filter((n) => n !== c.name)} />
                            <label className="flex items-center gap-1 text-xs text-muted">
                              <input type="checkbox" checked={skip} onChange={(e) => setSkip(c.name, e.target.checked)} /> skip
                            </label>
                          </div>
                        </td>
                      </tr>
                    )
                  })}
                </tbody>
              </table>
            </div>
            <p className="mt-2 text-xs text-muted">A dot after a generator's name marks the one inferred for the column.</p>
          </Card>
        )}

        {/* Step 4 — options + run */}
        {mode === 'table' && meta && (
          <Card title="4 · Generate" subtitle="Rows, workers, and batching">
            <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
              {!isMongo && (
                <Field label="Write to">
                  <select aria-label="Write to" value={opts.output} onChange={(e) => setOpts({ ...opts, output: e.target.value })} className={inputCls}>
                    <option value="">the table</option>
                    <option value="sql">a SQL file</option>
                    <option value="csv">a CSV file</option>
                    <option value="ndjson">an NDJSON file</option>
                  </select>
                </Field>
              )}
              <Field label="Run until">
                <select aria-label="Run until" value={opts.mode} onChange={(e) => setOpts({ ...opts, mode: e.target.value })} className={inputCls}>
                  <option value="rows">a row count</option>
                  <option value="size">a size on disk</option>
                  <option value="trickle">stopped (trickle)</option>
                </select>
              </Field>
              {opts.mode === 'rows' && <Field label="Total rows" help={TOOL_HELP.dgTotalRows}><input type="number" min="1" value={opts.rows} onChange={(e) => setOpts({ ...opts, rows: e.target.value })} className={inputCls} /></Field>}
              {opts.mode === 'size' && <Field label="Target size (MiB)" hint={isMongo ? 'of documents' : 'table and indexes'}><input type="number" min="1" value={opts.targetMiB} onChange={(e) => setOpts({ ...opts, targetMiB: e.target.value })} className={inputCls} /></Field>}
              <Field label="Rows per second" hint={opts.mode === 'trickle' ? 'required' : '0 = no limit'}><input type="number" min="0" value={opts.rateLimit} onChange={(e) => setOpts({ ...opts, rateLimit: e.target.value })} className={inputCls} /></Field>
              <Field label="Batch size" help={TOOL_HELP.dgBatchSize}><input type="number" min="1" max="20000" value={opts.batch} onChange={(e) => setOpts({ ...opts, batch: e.target.value })} className={inputCls} /></Field>
              <Field label="Workers" help={TOOL_HELP.dgWorkers}><input type="number" min="1" max="16" value={opts.threads} onChange={(e) => setOpts({ ...opts, threads: e.target.value })} className={inputCls} /></Field>
              {!isMongo && <Field label="FK sample" help={TOOL_HELP.dgFKSample}><input type="number" min="1" value={opts.fkSampleSize} onChange={(e) => setOpts({ ...opts, fkSampleSize: e.target.value })} className={inputCls} /></Field>}
              <Field label="Seed (0=random)" help={TOOL_HELP.dgSeed}><input type="number" value={opts.seed} onChange={(e) => setOpts({ ...opts, seed: e.target.value })} className={inputCls} /></Field>
              <Field label="On error" help={TOOL_HELP.dgOnError}>
                <label className="flex h-9 items-center gap-2 text-sm"><input type="checkbox" checked={opts.stopOnError} onChange={(e) => setOpts({ ...opts, stopOnError: e.target.checked })} /> stop</label>
              </Field>
            </div>

            <div className="mt-3 flex flex-wrap items-center gap-3 text-sm">
              <label className="flex items-center gap-2">
                <input type="checkbox" checked={opts.truncate} onChange={(e) => setOpts({ ...opts, truncate: e.target.checked, truncateConfirm: '' })} />
                Empty the {isMongo ? 'collection' : 'table'} first
              </label>
              {!isMongo && opts.mode !== 'trickle' && (
                <span className="flex flex-wrap items-center gap-2" title="After the rows go in: rewrite some rows' ordinary columns with new values, then delete some rows — dead tuples, fragmentation and purge lag on purpose. Needs a one-column integer primary key.">
                  Then churn: update
                  <input aria-label="Churn: percent of rows to update" type="number" min="0" max="100" value={opts.churnUpdate} onChange={(e) => setOpts({ ...opts, churnUpdate: e.target.value })} className={`${inputCls} w-20 py-1`} />
                  % and delete
                  <input aria-label="Churn: percent of rows to delete" type="number" min="0" max="100" value={opts.churnDelete} onChange={(e) => setOpts({ ...opts, churnDelete: e.target.value })} className={`${inputCls} w-20 py-1`} />
                  % of the table's rows
                </span>
              )}
              {opts.truncate && (
                <>
                  <input aria-label={`Type ${sel.table} to confirm`} placeholder={sel.table} value={opts.truncateConfirm} onChange={(e) => setOpts({ ...opts, truncateConfirm: e.target.value })} className={`${inputCls} w-48 py-1`} />
                  <span className="text-xs text-danger">deletes its {tables.find((t) => t.table === sel.table && (t.schema || '') === (sel.schema || ''))?.estRows?.toLocaleString() ?? 'current'} rows; type its name to confirm</span>
                </>
              )}
            </div>


            {test && (
              <Reveal of={test} role="status" className={`mt-3 rounded-lg border px-3 py-2 text-sm ${test.ok ? 'border-success/40 bg-success/10' : 'border-danger/40 bg-danger/10'}`}>
                {test.ok
                  ? <span>{test.skipped ? `Test insert skipped: ${test.skipped}.` : `${test.rows} rows went in and were rolled back: the table takes these values.`}</span>
                  : <span><b>The table refuses these values{test.column ? <> in <code>{test.column}</code></> : ''}.</b> {test.message}</span>}
              </Reveal>
            )}

            <Reveal of={preview}>
              {preview?.warnings?.length > 0 && (
                <ul className="mt-3 space-y-1 text-xs text-warning">{preview.warnings.map((w) => <li key={w}>{w}</li>)}</ul>
              )}
              {preview && preview.documents && (
                <div className="mt-3 space-y-2">
                  {preview.documents.map((d, i) => (
                    <pre key={i} className="overflow-auto rounded-lg border bg-surface2/50 px-3 py-2 font-mono text-xs">
                      {JSON.stringify(d, null, 2)}
                    </pre>
                  ))}
                </div>
              )}
              {preview && preview.columns && (
                <>
                  <div className="mt-3 overflow-auto rounded-lg border">
                    <table className="w-full text-xs">
                      <thead className="bg-surface2 text-muted">
                        <tr>{preview.columns.map((c) => <th key={c} className="px-2 py-1 text-left">{c}</th>)}</tr>
                      </thead>
                      <tbody>
                        {preview.rows.map((row, i) => (
                          <tr key={i} className="border-t">
                            {preview.columns.map((c) => <td key={c} className="px-2 py-1 font-mono">{String(row[c])}</td>)}
                          </tr>
                        ))}
                      </tbody>
                    </table>
                  </div>
                  {preview.insertSql && (
                    <div className="mt-2">
                      <Button size="sm" variant="ghost" onClick={() => navigator.clipboard?.writeText(preview.insertSql)}><Icon.Copy size={14} /> Copy as INSERT</Button>
                    </div>
                  )}
                </>
              )}
            </Reveal>

            <Reveal of={job?.id}>
              {job && <JobProgress job={job} onCancel={() => datagenApi.cancel(job.id).then(setJob).catch(() => {})}
                onViewRows={(job.status === 'done' || job.status === 'partial') && conn && sel ? viewRowsFn(conn, db, sel) : null} />}
            </Reveal>
          </Card>
        )}

        {/* The run bar: outside the cards, so it stays in view while the template and the
            options scroll under it (F12). */}
        {mode === 'table' && meta && (
          <div className="sticky bottom-0 z-10 rounded-xl border bg-surface/95 p-3 shadow-sm backdrop-blur">
            <div className="flex flex-wrap items-center gap-2 rounded-lg border bg-surface2/50 px-3 py-2 text-xs text-muted">
              {isMongo ? (
                <>
                  <span>Inserting into <b className="text-fg">{meta.database}.{meta.table}</b></span>
                  <span>· {mongoInsertCount} field(s)</span>
                  <span>· {mfields.length - mongoInsertCount} skipped</span>
                </>
              ) : (
                <>
                  <span>Inserting into <b className="text-fg">{meta.schema}.{meta.table}</b></span>
                  <span>· {insertCols.length} column(s)</span>
                  <span>· {meta.columns.length - insertCols.length} skipped/DB-managed</span>
                  {fkCols.length > 0 && <span>· {fkCols.length} foreign-key column(s) sampled from their parents</span>}
                </>
              )}
            </div>
            {runProblem && <p className="mt-2 text-xs text-danger">{runProblem}</p>}

            <div className="mt-3 flex flex-wrap gap-2">
              <Button variant="subtle" onClick={doPreview} disabled={!!busy || !!optProblem}><Icon.Monitor size={16} /> {busy === 'preview' ? 'Previewing…' : 'Preview'}</Button>
              <select aria-label="Rows to preview" value={previewRows} onChange={(e) => setPreviewRows(Number(e.target.value))} className={`${inputCls} w-24 py-1`} disabled={!!busy}>
                <option value={10}>10 rows</option>
                <option value={50}>50 rows</option>
              </select>
              {!isMongo && (
                <Button variant="subtle" onClick={doTest} disabled={!!busy || !!optProblem} title="Insert 20 generated rows and roll them back, to find a value the table refuses before anything is written">
                  <Icon.Check size={16} /> {busy === 'test' ? 'Testing…' : 'Test insert'}
                </Button>
              )}
              <Button onClick={doGenerate} disabled={!!busy || running || !!runProblem} why={runProblem || (running ? 'A job is running' : '')}>
                <Icon.Arrow size={16} /> {busy === 'generate' ? 'Starting…' : 'Generate'}
              </Button>
            </div>
          </div>
        )}
      </div>

      <JobsPanel conn={conn} tick={jobsTick} />
    </div>
  )
}

const newMField = (n) => ({ name: `field${n}`, udt: 'string', generator: 'text', options: {}, skip: false })

// ColumnFlags is a column's keys, references and constraints, as badges.
// cfgToMField turns a saved MongoDB field config back into the editable field tree.
const cfgToMField = (c) => ({
  name: c.name, udt: c.udt, generator: c.generator, options: c.options || {}, skip: !!c.skip,
  fields: c.fields ? c.fields.map(cfgToMField) : (c.udt === 'object' ? [] : undefined),
  elem: c.elem ? cfgToMField(c.elem) : undefined,
})

// TemplateBar saves the column choices of this table under a name, and offers the ones saved
// for any table of the same shape (engine, column names and types: meta.signature). A template
// exports as a YAML file and imports from one (app/datagen_templates.go).
function TemplateBar({ engine, meta, current, apply, opts }) {
  const [list, setList] = useState([])
  const [pick, setPick] = useState('')
  const [name, setName] = useState('')
  const [msg, setMsg] = useState('')
  const load = () => datagenApi.templates(engine, meta.signature).then((l) => setList(Array.isArray(l) ? l : [])).catch(() => setList([]))
  useEffect(() => { setPick(''); setMsg(''); if (meta.signature) load() }, [engine, meta.signature])
  if (!meta.signature) return null
  const chosen = list.find((t) => t.id === pick)

  async function save() {
    setMsg('')
    try {
      const t = await datagenApi.saveTemplate({
        name: name.trim(), engine, signature: meta.signature, table: `${meta.database}.${meta.table}`,
        columns: current(), rows: Number(opts.rows) || 0, batch: Number(opts.batch) || 0, threads: Number(opts.threads) || 0,
      })
      await load(); setPick(t.id); setName(''); setMsg(`Saved “${t.name}”.`)
    } catch (e) { setMsg(e.message) }
  }
  async function remove() {
    if (!chosen) return
    try { await datagenApi.deleteTemplate(chosen.id); setPick(''); await load(); setMsg(`Deleted “${chosen.name}”.`) } catch (e) { setMsg(e.message) }
  }
  async function importFile(e) {
    const f = e.target.files?.[0]
    e.target.value = ''
    if (!f) return
    setMsg('')
    try {
      const t = await datagenApi.importTemplate(await f.text())
      await load()
      if (t.signature === meta.signature) { setPick(t.id); setMsg(`Imported “${t.name}”.`) }
      else setMsg(`Imported “${t.name}”, but it was saved from a table of another shape (${t.table || 'unknown'}), so it is offered there, not here.`)
    } catch (err) { setMsg(err.message) }
  }

  return (
    <div className="mb-3 flex flex-wrap items-center gap-2 rounded-lg border bg-surface2/40 px-3 py-2 text-sm">
      <span className="text-xs font-medium text-muted">Saved templates</span>
      <select aria-label="Saved templates for this table's shape" value={pick} onChange={(e) => setPick(e.target.value)} className={`${inputCls} w-56 py-1`}>
        <option value="">{list.length ? `${list.length} for this shape…` : 'none for this shape yet'}</option>
        {list.map((t) => <option key={t.id} value={t.id}>{t.name}{t.table ? ` (${t.table})` : ''}</option>)}
      </select>
      <Button size="sm" variant="subtle" disabled={!chosen} onClick={() => { apply(chosen); setMsg(`Applied “${chosen.name}”.`) }}>Apply</Button>
      {chosen && <a className="text-xs text-primary hover:underline" href={`/api/datagen/templates/${encodeURIComponent(chosen.id)}?format=yaml`} download>Export YAML</a>}
      {chosen && <ConfirmButton size="sm" variant="ghost" confirmLabel={`Delete “${chosen.name}”?`} onConfirm={remove}><Icon.Trash size={12} /></ConfirmButton>}
      <span className="mx-1 h-4 w-px bg-border" />
      <input aria-label="Template name" value={name} onChange={(e) => setName(e.target.value)} placeholder="Save these choices as…" className={`${inputCls} w-48 py-1`} />
      <Button size="sm" variant="subtle" disabled={!name.trim()} onClick={save}>Save</Button>
      <label className="cursor-pointer text-xs text-primary hover:underline">
        Import YAML<input type="file" accept=".yaml,.yml,.json,application/yaml" className="hidden" onChange={importFile} />
      </label>
      {msg && <span className="w-full text-xs text-muted">{msg}</span>}
    </div>
  )
}

function ColumnFlags({ c }) {
  const fk = c.fk
  return (
    <div className="flex flex-wrap gap-1">
      {c.isPrimaryKey && <Badge tone="primary">PK</Badge>}
      {c.isUnique && !c.isPrimaryKey && <Badge tone="primary">UNIQUE</Badge>}
      {fk && <span title={`constraint ${fk.constraint}`}><Badge tone="warning">FK→{fk.schema ? `${fk.schema}.` : ''}{fk.table}({(fk.refColumns || [fk.column]).join(', ')})</Badge></span>}
      {c.isIdentity && <Badge tone="muted">identity</Badge>}
      {c.isGenerated && <Badge tone="muted">generated</Badge>}
      {!c.nullable && <Badge tone="muted">NOT NULL</Badge>}
      {c.default && !c.isIdentity && <span title={c.default}><Badge tone="muted">DEFAULT</Badge></span>}
      {c.check && <span title={c.check.expr}><Badge tone={c.check.handled ? 'muted' : 'warning'}>CHECK</Badge></span>}
      {c.partition && <Badge tone="accent">partition key</Badge>}
      {c.kind === 'unsupported' && <Badge tone="danger">unsupported type</Badge>}
    </div>
  )
}

// GenOptions is the options a generator takes, for a SQL column or a MongoDB field.
function GenOptions({ gen, nullable, vectorDim, opts, setOpt, columns = [] }) {
  const o = opts || {}
  const label = { nullPct: 'Null percentage', min: 'Minimum', max: 'Maximum', start: 'Start value', dim: 'Vector dimensions',
    devices: 'Number of devices', len: 'Length', mean: 'Mean', stddev: 'Standard deviation', minAge: 'Youngest age', maxAge: 'Oldest age',
    minLen: 'Fewest elements', maxLen: 'Most elements', truePct: 'Percentage true', maxDays: 'At most this many days later',
    rootPct: 'Percentage of rows that are roots', depth: 'Levels in the tree', fanOut: 'Most children per row',
    per: 'Rows per parent', perMin: 'Fewest rows per parent', perMax: 'Most rows per parent' }
  const num = (k, ph, w = 'w-20') => (
    <input aria-label={label[k] || k} type="number" placeholder={ph} value={o[k] ?? ''} onChange={(e) => setOpt(k, e.target.value === '' ? undefined : Number(e.target.value))}
      className={`${inputCls} ${w} py-1`} />
  )
  const txt = (k, ph, w = 'w-36', aria) => (
    <input aria-label={aria || k} placeholder={ph} value={o[k] ?? ''} onChange={(e) => setOpt(k, e.target.value)} className={`${inputCls} ${w} py-1`} />
  )
  const tag = (t, el, key) => <span key={key || t} className="flex items-center gap-1 text-xs">{t}{el}</span>
  const out = []
  if (nullable && gen !== 'default' && gen !== 'skip' && gen !== 'null') out.push(tag('null%', num('nullPct', '0', 'w-16'), 'np'))
  if (['randint', 'randbigint', 'decimal', 'ts_metric', 'price', 'pct', 'int64', 'double', 'decimal128', 'age', 'year'].includes(gen)) out.push(<span key="mm" className="flex items-center gap-1 text-xs">{num('min', 'min')}{num('max', 'max')}</span>)
  if (gen === 'normal') out.push(<span key="nm" className="flex items-center gap-1 text-xs">{num('mean', 'mean')}{num('stddev', 'sd')}{num('min', 'min')}{num('max', 'max')}</span>)
  if (gen === 'pgvector') out.push(tag('dim', num('dim', String(vectorDim || 3)), 'dim'))
  if (gen === 'constant') out.push(<span key="cv">{txt('value', 'value', 'w-28', 'Constant value')}</span>)
  if (gen === 'seqint') out.push(tag('start', num('start', 'next'), 'st'))
  if (gen === 'ts_device') out.push(tag('devices', num('devices', '100'), 'dv'))
  if (gen === 'binary' || gen === 'bytes' || gen === 'token') out.push(tag('length', num('len', gen === 'binary' ? '12' : 'auto'), 'ln'))
  if (gen === 'oneof' || gen === 'weighted' || gen === 'enum') out.push(<span key="vals">{txt('values', gen === 'weighted' ? 'a:3, b:1' : 'a, b, c', 'w-40', 'Values')}</span>)
  if (gen === 'pattern' || gen === 'sku') out.push(<span key="pat">{txt('pattern', '[A-Z]{3}-[0-9]{5}', 'w-40', 'Pattern')}</span>)
  if (gen === 'mongo_ref') out.push(<span key="ref" className="flex items-center gap-1 text-xs">from {txt('collection', 'collection', 'w-32', 'Collection it refers to')} field {txt('field', '_id', 'w-24', 'Field it takes')}</span>)
  if (['date', 'timestamp', 'recent', 'bson_date', 'bson_ts'].includes(gen)) out.push(<span key="ft" className="flex items-center gap-1 text-xs">{txt('from', 'from: -2y', 'w-24', 'From')}{txt('to', 'to: now', 'w-24', 'To')}</span>)
  if (gen === 'dob') out.push(<span key="age" className="flex items-center gap-1 text-xs">age {num('minAge', '18', 'w-14')}–{num('maxAge', '80', 'w-14')}</span>)
  if (gen === 'after') {
    out.push(
      <span key="after" className="flex items-center gap-1 text-xs">after
        <select aria-label="Column it comes after" value={o.col || ''} onChange={(e) => setOpt('col', e.target.value)} className={`${inputCls} w-32 py-1`}>
          <option value="">(inferred)</option>
          {columns.map((c) => <option key={c} value={c}>{c}</option>)}
        </select>
        {num('maxDays', '90 days', 'w-20')}
      </span>,
    )
  }
  if (gen === 'self_tree') out.push(<span key="tr" className="flex items-center gap-1 text-xs">roots % {num('rootPct', '5', 'w-14')} levels {num('depth', 'any', 'w-14')} children {num('fanOut', 'any', 'w-14')}</span>)
  if (gen === 'fk') {
    out.push(
      <span key="fkd" className="flex items-center gap-1 text-xs">
        <select aria-label="How rows spread over the parents" value={o.dist || ''} onChange={(e) => setOpt('dist', e.target.value || undefined)} className={`${inputCls} w-36 py-1`}>
          <option value="">evenly</option>
          <option value="zipf">long tail (zipf)</option>
          <option value="exactly">exactly N per parent</option>
          <option value="perParent">min–max per parent</option>
        </select>
        {o.dist === 'exactly' && num('per', '3', 'w-14')}
        {o.dist === 'perParent' && <>{num('perMin', '0', 'w-14')}–{num('perMax', '3', 'w-14')}</>}
      </span>,
    )
  }
  if (gen === 'expr') out.push(<span key="ex" title="Other columns by name, numbers, + − × ÷, durations (3d, 2h), now(), normal(mean, sd), uniform(a, b), round(x, n), min, max, oneof(…)">{txt('expr', 'quantity * price', 'w-56', 'Expression')}</span>)
  if (gen === 'copy') {
    out.push(
      <span key="cp" className="flex items-center gap-1 text-xs">of
        <select aria-label="Column to copy" value={o.from || ''} onChange={(e) => setOpt('from', e.target.value)} className={`${inputCls} w-32 py-1`}>
          <option value="">choose…</option>
          {columns.map((c) => <option key={c} value={c}>{c}</option>)}
        </select>
      </span>,
    )
  }
  if (gen === 'array_of' || gen === 'array') out.push(<span key="al" className="flex items-center gap-1 text-xs">elements {num('minLen', '1', 'w-14')}–{num('maxLen', '4', 'w-14')}</span>)
  if (gen === 'bool') out.push(tag('true%', num('truePct', '50', 'w-16'), 'tp'))
  return <div className="flex flex-wrap items-center gap-1">{out}</div>
}

// MongoFieldList — the MongoDB field template. Fully editable: fields can be added, removed,
// renamed and retyped at any depth, so a document can be built even on an empty collection.
function MongoFieldList({ fields, onChange, depth }) {
  const update = (i, next) => onChange(fields.map((f, j) => (j === i ? next : f)))
  const remove = (i) => onChange(fields.filter((_, j) => j !== i))
  if (fields.length === 0) {
    return <div className="px-3 py-3 text-sm text-muted">{depth === 0 ? 'No fields — add one to build the document.' : 'No sub-fields yet.'}</div>
  }
  return (
    <div className={depth === 0 ? 'overflow-auto rounded-lg border' : 'border-l-2 border-primary/30 pl-3'}>
      {fields.map((f, i) => (
        <MongoField key={i} f={f} depth={depth} onChange={(next) => update(i, next)} onRemove={() => remove(i)} />
      ))}
    </div>
  )
}

function MongoField({ f, depth, onChange, onRemove, isElem }) {
  const setType = (udt) => onChange({
    ...f, udt, generator: defaultGenFor(udt), options: {},
    fields: udt === 'object' ? (f.fields || []) : undefined,
    elem: udt === 'array' ? (f.elem || { name: '', udt: 'string', generator: 'text', options: {}, skip: false }) : undefined,
  })
  const addSub = () => onChange({ ...f, fields: [...(f.fields || []), newMField((f.fields || []).length + 1)] })
  return (
    <div className={`${depth === 0 && !isElem ? 'border-t first:border-t-0' : ''} px-3 py-1.5 ${f.skip ? 'opacity-40' : ''}`}>
      <div className="flex flex-wrap items-center gap-2">
        {isElem
          ? <span className="w-36 text-xs text-muted">each element</span>
          : <input aria-label="Field name" value={f.name} onChange={(e) => onChange({ ...f, name: e.target.value })} className={`${inputCls} w-36 py-1`} />}
        <select aria-label={`Type of ${f.name || 'element'}`} value={f.udt} onChange={(e) => setType(e.target.value)} className={`${inputCls} w-40 py-1`}>
          {BSON_TYPES.map((t) => <option key={t.udt} value={t.udt}>{t.label}</option>)}
        </select>
        <select aria-label={`Generator for ${f.name || 'element'}`} value={f.generator} onChange={(e) => onChange({ ...f, generator: e.target.value, options: {} })} className={`${inputCls} w-44 py-1`}>
          {mongoChoices(f.udt).map((o) => <option key={o} value={o}>{genLabel(o)}</option>)}
        </select>
        <GenOptions gen={f.generator} nullable opts={f.options} setOpt={(k, v) => onChange({ ...f, options: { ...(f.options || {}), [k]: v } })} />
        {f.note && <span className="text-xs text-muted">({f.note})</span>}
        {!isElem && (
          <span className="ml-auto flex items-center gap-2">
            {f.udt === 'object' && <Button size="sm" variant="ghost" onClick={addSub}><Icon.Plus size={12} /> sub-field</Button>}
            <label className="flex items-center gap-1 text-xs text-muted">
              <input type="checkbox" checked={!!f.skip} onChange={(e) => onChange({ ...f, skip: e.target.checked })} /> skip
            </label>
            <button onClick={onRemove} className="text-muted hover:text-danger" title="Remove field" aria-label={`Remove ${f.name}`}><Icon.Trash size={14} /></button>
          </span>
        )}
      </div>
      {f.udt === 'object' && (
        <div className="mt-1.5">
          <MongoFieldList fields={f.fields || []} onChange={(fields) => onChange({ ...f, fields })} depth={depth + 1} />
        </div>
      )}
      {f.udt === 'array' && f.elem && (
        <div className="mt-1.5 border-l-2 border-primary/30 pl-3">
          <MongoField f={f.elem} depth={depth + 1} isElem onChange={(elem) => onChange({ ...f, elem })} />
        </div>
      )}
    </div>
  )
}

// ScenarioPanel creates a related schema on the node and fills it: pick a scenario, set the
// database, scale and seed, preview what it makes, run it, and see its checks.
function ScenarioPanel({ conn, onChanged }) {
  const [list, setList] = useState(null)
  const [name, setName] = useState('')
  const [form, setForm] = useState({ database: '', scale: 1, seed: 0, asOf: '', foreignKeys: true, indexes: true, verify: true, threads: 4, enumTypes: false })
  const [preview, setPreview] = useState(null)
  const [confirm, setConfirm] = useState('')
  const [how, setHow] = useState('append') // an existing data set of this scenario: append | recreate
  const [job, setJob] = useState(null)
  const [busy, setBusy] = useState('')
  const [err, setErr] = useState('')
  const [sets, setSets] = useState([])
  const isMongo = conn.engine === 'mongodb'

  const loadList = () => datagenApi.scenarios().then((l) => setList(Array.isArray(l) ? l : [])).catch((e) => { setErr(e.message); setList([]) })
  useEffect(() => { loadList() }, [])
  // Importing a scenario defined in YAML alone; a name already taken asks before replacing.
  const [pending, setPending] = useState(null) // { text, error } waiting for "replace"
  async function importText(text, replace) {
    setErr(''); setPending(null)
    try {
      const s = await datagenApi.importScenario(text, replace)
      await loadList()
      choose(s)
    } catch (e) {
      if (/already exists/.test(e.message)) setPending({ text, error: e.message })
      else setErr(e.message)
    }
  }
  async function removeScenario(s) {
    setErr('')
    try {
      await datagenApi.deleteScenario(s.name)
      if (name === s.name) { setName(''); setPreview(null) }
      await loadList()
    } catch (e) { setErr(e.message) }
  }
  const loadSets = () => datagenApi.datasets(conn.stackId, conn.nodeId).then((s) => setSets(Array.isArray(s) ? s : [])).catch(() => setSets([]))
  useEffect(() => { loadSets() }, [conn.stackId, conn.nodeId])

  const def = list?.find((s) => s.name === name)
  const choose = (s) => {
    setName(s.name); setPreview(null); setJob(null); setErr(''); setConfirm('')
    setForm((f) => ({ ...f, database: s.database, scale: s.scale?.default || 1 }))
  }
  const body = () => ({
    scenario: name, database: form.database, scale: Number(form.scale), seed: Number(form.seed) || 0, asOf: form.asOf,
    foreignKeys: form.foreignKeys, indexes: form.indexes, verify: form.verify, threads: Number(form.threads), enumTypes: conn.engine === 'postgres' && form.enumTypes,
  })

  async function doPreview() {
    setBusy('preview'); setErr('')
    try { setPreview(await datagenApi.scenarioPreview(conn.stackId, conn.nodeId, body())) } catch (e) { setErr(e.message) } finally { setBusy('') }
  }
  const target = preview?.target
  const blocked = target?.exists && !target?.empty
  // Rows can be added to a data set of the same scenario, unless the scenario's rules forbid it.
  const canAdd = blocked && target?.marker && String(target.marker.scenario) === name && !def?.noAppend
  const adding = canAdd && how === 'append'
  async function doRun() {
    setBusy('run'); setErr('')
    try {
      const b = body()
      if (adding) b.mode = 'append'
      else if (blocked) { b.mode = 'recreate'; b.confirm = confirm }
      const { jobId } = await datagenApi.scenarioRun(conn.stackId, conn.nodeId, b)
      setJob({ id: jobId, status: 'running', kind: 'scenario', inserted: 0, total: preview?.totalRows || 0, tables: [] })
    } catch (e) { setErr(e.message) } finally { setBusy('') }
  }
  const running = job?.status === 'running'
  usePolling(async () => {
    try {
      const j = await datagenApi.job(job.id)
      setJob(j)
      if (j.status !== 'running') { loadSets(); onChanged?.() }
    } catch { /* keep last */ }
  }, 1000, { enabled: !!job?.id && running })

  async function drop(dbName) {
    setErr('')
    try { await datagenApi.dropDataset(conn.stackId, conn.nodeId, dbName); loadSets(); setPreview(null); onChanged?.() } catch (e) { setErr(e.message) }
  }

  return (
    <div className="space-y-4">
      <Reveal of={err} role="alert" className="rounded-lg border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">{err}</Reveal>
      <Card title="2 · Scenario" subtitle="A related schema DBCanvas creates and fills in one job"
        action={
          <label className="cursor-pointer text-sm text-primary hover:underline" title="A scenario defined in YAML alone: its columns say how they are filled (docs/DATA_GENERATOR.md)">
            Import a scenario (YAML)
            <input type="file" accept=".yaml,.yml,.json" className="hidden" onChange={async (e) => {
              const f = e.target.files?.[0]
              e.target.value = ''
              if (f) importText(await f.text(), false)
            }} />
          </label>
        }>
        {pending && (
          <div className="mb-3 rounded-lg border border-warning/40 bg-warning/10 px-3 py-2 text-sm">
            {pending.error}.{' '}
            <button type="button" className="text-primary underline" onClick={() => importText(pending.text, true)}>Replace it</button>{' · '}
            <button type="button" className="text-primary underline" onClick={() => setPending(null)}>Cancel</button>
          </div>
        )}
        {list === null ? <p className="text-sm text-muted">Loading scenarios…</p> : (
          <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
            {list.map((s) => (
              <button key={s.name} onClick={() => choose(s)} aria-pressed={name === s.name}
                className={`rounded-lg border p-3 text-left transition ${name === s.name ? 'border-primary bg-primary/10' : 'hover:bg-surface2'}`}>
                <div className="flex items-center justify-between gap-2">
                  <span className="font-semibold">{s.title || s.name}</span>
                  <span className="flex items-center gap-1">
                    {s.user && <Badge tone="primary">yours</Badge>}
                    <Badge tone="muted">{s.tables.length} tables</Badge>
                  </span>
                </div>
                <p className="mt-1 text-xs text-muted">{s.description}</p>
                <p className="mt-2 flex items-center justify-between text-xs text-muted">
                  <span>{(s.rowsAtScale1 || 0).toLocaleString()} rows at scale 1 · {s.checks} checks</span>
                  {s.user && (
                    <span role="button" tabIndex={0} className="text-danger hover:underline"
                      onClick={(e) => { e.stopPropagation(); removeScenario(s) }}
                      onKeyDown={(e) => { if (e.key === 'Enter') { e.stopPropagation(); removeScenario(s) } }}>Remove</span>
                  )}
                </p>
              </button>
            ))}
          </div>
        )}
      </Card>

      {def && (
        <Card title="3 · Target and size" subtitle={`${def.title} on ${conn.label || conn.nodeId}`}>
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
            <Field label="Database"><input value={form.database} onChange={(e) => { setForm({ ...form, database: e.target.value }); setPreview(null) }} className={inputCls} /></Field>
            <Field label="Scale" hint={`0.01 to ${def.scale?.max || 1000}`}><input type="number" min="0.01" step="0.1" value={form.scale} onChange={(e) => { setForm({ ...form, scale: e.target.value }); setPreview(null) }} className={inputCls} /></Field>
            <Field label="Seed (0=random)"><input type="number" value={form.seed} onChange={(e) => setForm({ ...form, seed: e.target.value })} className={inputCls} /></Field>
            <Field label="As of" hint="empty = now"><input type="date" value={form.asOf} onChange={(e) => setForm({ ...form, asOf: e.target.value })} className={inputCls} /></Field>
            <Field label="Workers"><input type="number" min="1" max="16" value={form.threads} onChange={(e) => setForm({ ...form, threads: e.target.value })} className={inputCls} /></Field>
          </div>
          <div className="mt-3 flex flex-wrap gap-4 text-sm">
            {!isMongo && <label className="flex items-center gap-2"><input type="checkbox" checked={form.foreignKeys} onChange={(e) => setForm({ ...form, foreignKeys: e.target.checked })} /> foreign keys</label>}
            <label className="flex items-center gap-2"><input type="checkbox" checked={form.indexes} onChange={(e) => setForm({ ...form, indexes: e.target.checked })} /> secondary indexes (after the load)</label>
            <label className="flex items-center gap-2"><input type="checkbox" checked={form.verify} onChange={(e) => setForm({ ...form, verify: e.target.checked })} /> run the checks</label>
            {conn.engine === 'postgres' && (
              <label className="flex items-center gap-2" title="Each enum column a type of its own (CREATE TYPE … AS ENUM) instead of a varchar with a CHECK. The types live in this database, so dropping it removes them.">
                <input type="checkbox" checked={form.enumTypes} onChange={(e) => setForm({ ...form, enumTypes: e.target.checked })} /> enum columns as PostgreSQL types
              </label>
            )}
          </div>
          <div className="mt-3 flex flex-wrap gap-2">
            <Button variant="subtle" onClick={doPreview} disabled={!!busy || running}><Icon.Monitor size={16} /> {busy === 'preview' ? 'Previewing…' : 'Preview'}</Button>
            <Button onClick={doRun} disabled={!preview || !!busy || running || (blocked && !adding && (!target.marker || confirm !== form.database))}
              why={!preview ? 'Preview first' : blocked && !target.marker ? 'The database exists and was not made by a scenario' : blocked && !adding ? 'Type the database name to replace it' : ''}>
              <Icon.Play size={16} /> {adding ? 'Add rows' : blocked && target.marker ? 'Drop and recreate' : 'Create and fill'}
            </Button>
          </div>

          {preview && (
            <Reveal of={preview} className="mt-4 space-y-3">
              <div className="flex flex-wrap gap-x-4 gap-y-1 text-sm">
                <span><b>{preview.totalRows.toLocaleString()}</b> rows in {preview.tables.length} tables</span>
                <span className="text-muted">about {fmtBytes(preview.estimatedBytes)} on disk</span>
                {preview.scale > 1 && <span className="text-muted">counts above scale 1 are estimates</span>}
              </div>
              {blocked && (
                <div className="rounded-lg border border-warning/40 bg-warning/10 px-3 py-2 text-sm">
                  {target.marker
                    ? <>
                        <b>{form.database}</b> holds the {String(target.marker.scenario)} data set (scale {String(target.marker.scale)}, seed {String(target.marker.seed)}, as of {String(target.marker.asOf).replace('T', ' ').replace('Z', ' UTC')}).
                        {String(target.marker.scenario) === name && (
                          <div className="mt-2 space-y-1">
                            <label className={`flex items-center gap-2 ${def?.noAppend ? 'text-muted' : ''}`}>
                              <input type="radio" name="scn-how" checked={canAdd && how === 'append'} disabled={!!def?.noAppend} onChange={() => setHow('append')} />
                              Add more rows: this scale again, ids continuing from the highest, on the same timeline
                            </label>
                            {def?.noAppend && <div className="pl-6 text-xs text-muted">Not for this scenario: {def.noAppend}.</div>}
                            <label className="flex items-center gap-2">
                              <input type="radio" name="scn-how" checked={!adding} onChange={() => setHow('recreate')} />
                              Drop and recreate
                            </label>
                          </div>
                        )}
                        {!adding && (
                          <div className="mt-2 flex items-center gap-2">
                            <input aria-label="Type the database name to confirm" placeholder={form.database} value={confirm} onChange={(e) => setConfirm(e.target.value)} className={`${inputCls} w-56 py-1`} />
                            <span className="text-xs text-muted">recreating drops it first: type its name to confirm</span>
                          </div>
                        )}
                      </>
                    : <>
                        <b>{form.database}</b> already exists and was not made by a scenario, so it is left alone. Choose another name
                        {' '}(<button type="button" className="text-primary underline" onClick={() => { setForm({ ...form, database: `${def.name}_${Date.now().toString(36).slice(-4)}` }); setPreview(null) }}>suggest one</button>).
                      </>}
                </div>
              )}
              <div className="overflow-auto rounded-lg border">
                <table className="w-full text-sm">
                  <thead className="bg-surface2 text-xs text-muted"><tr><th className="px-3 py-1.5 text-left">{isMongo ? 'Table (source)' : 'Table'}</th><th className="px-3 py-1.5 text-right">Rows</th><th className="px-3 py-1.5 text-left">How many</th></tr></thead>
                  <tbody>
                    {preview.tables.map((t) => (
                      <tr key={t.name} className="border-t align-top">
                        <td className="px-3 py-1.5">
                          <details>
                            <summary className="cursor-pointer font-medium">{t.name}</summary>
                            <div className="mt-1 overflow-auto">
                              <table className="text-xs">
                                <thead className="text-muted"><tr>{t.columns.map((c) => <th key={c} className="px-1.5 text-left">{c}</th>)}</tr></thead>
                                <tbody>{(t.sample || []).map((r, i) => <tr key={i}>{r.map((v, j) => <td key={j} className="max-w-[14rem] truncate px-1.5 font-mono">{v}</td>)}</tr>)}</tbody>
                              </table>
                            </div>
                          </details>
                        </td>
                        <td className="px-3 py-1.5 text-right tabular-nums">{t.rows.toLocaleString()}</td>
                        <td className="px-3 py-1.5 text-xs text-muted">{t.fill}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              <details>
                <summary className="cursor-pointer text-sm text-muted">{isMongo ? 'Collections and indexes' : 'DDL'}</summary>
                <pre className="mt-2 max-h-80 overflow-auto rounded-lg border bg-surface2/50 px-3 py-2 font-mono text-xs">{preview.ddl}</pre>
              </details>
            </Reveal>
          )}

          <Reveal of={job?.id}>
            {job && <ScenarioJob job={job} conn={conn} queries={preview?.queries || []} onCancel={() => datagenApi.cancel(job.id).then(setJob).catch(() => {})} onDrop={drop} />}
          </Reveal>
        </Card>
      )}

      {sets.length > 0 && (
        <Card title="Data sets on this node" subtitle="Databases a scenario made; only these can be dropped from here">
          <div className="divide-y rounded-lg border">
            {sets.map((s) => (
              <div key={s.database} className="flex flex-wrap items-center gap-3 px-3 py-2 text-sm">
                <span className="font-medium">{s.database}</span>
                <span className="text-xs text-muted">{String(s.scenario)} · scale {String(s.scale)} · seed {String(s.seed)} · as of {String(s.asOf || '').slice(0, 10)}</span>
                <ConfirmButton size="sm" variant="ghost" className="ml-auto" confirmLabel={`Drop ${s.database}?`} onConfirm={() => drop(s.database)}>
                  <Icon.Trash size={14} /> Drop
                </ConfirmButton>
              </div>
            ))}
          </div>
        </Card>
      )}
    </div>
  )
}

// ScenarioJob is a scenario run's progress: the phase, every table, and the checks.
function ScenarioJob({ job, conn, queries, onCancel, onDrop }) {
  const pct = job.total > 0 ? Math.min(100, Math.round(((job.inserted || 0) / job.total) * 100)) : 0
  const failed = (job.checks || []).filter((c) => !c.passed)
  const finished = job.status !== 'running'
  const open = (sql, title) => {
    sendHandoff('dbx-open', JSON.stringify({ connectionId: `${conn.stackId}~n~${conn.nodeId}`, database: job.database, sql, title, run: true }))
    location.hash = 'database-explorer'
  }
  return (
    <div className="mt-4 space-y-3 rounded-lg border p-3">
      <div className="flex flex-wrap items-center gap-2">
        <Badge tone={STATUS_TONE[job.status] || 'muted'}>{job.status}</Badge>
        <span className="text-sm font-medium">{(job.inserted || 0).toLocaleString()} / {(job.total || 0).toLocaleString()} rows</span>
        {job.phase && <span className="text-xs text-muted">{job.phase}…</span>}
        {job.seed ? <span className="text-xs text-muted">seed {job.seed}</span> : null}
        {!finished && <Button size="sm" variant="subtle" className="ml-auto" onClick={onCancel}>Cancel</Button>}
      </div>
      <div className="h-2 overflow-hidden rounded-full bg-surface2"><div className={`h-full transition-all ${job.status === 'error' ? 'bg-danger' : 'bg-primary'}`} style={{ width: `${pct}%` }} /></div>
      {job.message && <div className="rounded bg-surface2 px-2 py-1 font-mono text-xs text-muted">{job.message}</div>}
      {job.tables?.length > 0 && (
        <div className="grid gap-x-4 gap-y-1 text-xs sm:grid-cols-2">
          {job.tables.map((t) => (
            <div key={t.name} className="flex items-center gap-2">
              <span className="w-36 truncate">{t.name}</span>
              <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-surface2">
                <div className={`h-full ${t.status === 'error' ? 'bg-danger' : 'bg-primary'}`} style={{ width: `${t.total ? Math.min(100, Math.round((t.inserted / t.total) * 100)) : 0}%` }} />
              </div>
              <span className="w-16 text-right tabular-nums text-muted">{(t.inserted || 0).toLocaleString()}</span>
            </div>
          ))}
        </div>
      )}
      {job.checks?.length > 0 && (
        <div>
          <p className="mb-1 text-sm font-medium">{failed.length === 0 ? `All ${job.checks.length} checks passed` : `${failed.length} of ${job.checks.length} checks failed`}</p>
          <ul className="space-y-0.5 text-xs">
            {job.checks.map((c) => (
              <li key={c.name} className={c.passed ? 'text-muted' : 'text-danger'}>
                {c.passed ? '✓' : '✗'} no {c.name}{!c.passed && (c.error ? ` — ${c.error}` : ` — ${c.rows} found`)}
              </li>
            ))}
          </ul>
        </div>
      )}
      {finished && (job.status === 'done' || job.status === 'partial') && (
        <div className="space-y-2">
          <div className="flex flex-wrap gap-2">
            {conn.engine !== 'mongodb' && job.tables?.[0] && (
              <Button size="sm" variant="subtle" onClick={() => open(`SELECT * FROM ${quoteFor(conn.engine, job.tables[0].name)} LIMIT 100`, job.tables[0].name)}>
                <Icon.Explorer size={14} /> Open in Explorer
              </Button>
            )}
            <ConfirmButton size="sm" variant="ghost" confirmLabel={`Drop ${job.database}?`} onConfirm={() => onDrop(job.database)}>
              <Icon.Trash size={14} /> Drop this data set
            </ConfirmButton>
          </div>
          {queries.length > 0 && (
            <details>
              <summary className="cursor-pointer text-sm text-muted">Sample queries ({queries.length})</summary>
              <ul className="mt-1 space-y-1 text-sm">
                {queries.map((q) => (
                  <li key={q.name}><button className="text-primary hover:underline" onClick={() => open(q.sql, q.name)}>{q.name}</button></li>
                ))}
              </ul>
            </details>
          )}
        </div>
      )}
    </div>
  )
}

const quoteFor = (engine, name) => (engine === 'mysql' ? `\`${name.replaceAll('`', '``')}\`` : `"${name.replaceAll('"', '""')}"`)

function fmtBytes(n) {
  if (!n) return '0 B'
  const u = ['B', 'KB', 'MB', 'GB', 'TB']
  let i = 0
  while (n >= 1024 && i < u.length - 1) { n /= 1024; i++ }
  return `${n.toFixed(n < 10 && i > 0 ? 1 : 0)} ${u[i]}`
}

// JobsPanel lists the running and recent jobs (of the picked connection's stack, or all),
// with cancel, and a copy of each job's settings as an API call.
// SetPanel fills several existing tables in one job (app/datagen_set.go): pick the tables (or
// all of them), and the plan orders them parents first from their foreign keys and proposes
// a row count for each from a number of children per parent row. Counts and ratios can be
// changed before running; a cycle is broken at a nullable key, and one with none is refused.
function SetPanel({ conn, onChanged }) {
  const [dbs, setDbs] = useState(null)
  const [db, setDb] = useState('')
  const [tables, setTables] = useState([])
  const [picked, setPicked] = useState({})
  const [opts, setOpts] = useState({ baseRows: 1000, ratio: 5, seed: 0, threads: 4, batch: 1000, stopOnError: true })
  const [rowsOver, setRowsOver] = useState({})
  const [ratios, setRatios] = useState({})
  const [plan, setPlan] = useState(null)
  const [job, setJob] = useState(null)
  const [busy, setBusy] = useState('')
  const [err, setErr] = useState('')

  useEffect(() => {
    datagenApi.databases(conn.stackId, conn.nodeId).then((d) => setDbs(d || [])).catch((e) => { setDbs([]); setErr(e.message) })
  }, [conn.stackId, conn.nodeId])

  async function pickDb(name) {
    setDb(name); setPicked({}); setPlan(null); setJob(null); setRowsOver({}); setRatios({}); setErr('')
    try { setTables((await datagenApi.tables(conn.stackId, conn.nodeId, name)) || []) } catch (e) { setErr(e.message) }
  }
  const keyOf = (t) => `${t.schema}.${t.table}`
  const chosen = tables.filter((t) => picked[keyOf(t)])
  const toggle = (t) => { setPicked((p) => ({ ...p, [keyOf(t)]: !p[keyOf(t)] })); setPlan(null) }
  const allOn = tables.length > 0 && chosen.length === tables.length
  const toggleAll = () => { setPicked(allOn ? {} : Object.fromEntries(tables.map((t) => [keyOf(t), true]))); setPlan(null) }

  const body = () => ({
    database: db,
    tables: chosen.map((t) => ({ schema: t.schema, table: t.table, rows: Number(rowsOver[keyOf(t)]) || 0 })),
    baseRows: Number(opts.baseRows), ratio: Number(opts.ratio), ratios: Object.fromEntries(Object.entries(ratios).filter(([, v]) => Number(v) > 0).map(([k, v]) => [k, Number(v)])),
    seed: Number(opts.seed) || 0, threads: Number(opts.threads), batch: Number(opts.batch), stopOnError: opts.stopOnError,
  })
  async function doPlan() {
    setBusy('plan'); setErr('')
    try { setPlan(await datagenApi.setPlan(conn.stackId, conn.nodeId, body())) } catch (e) { setErr(e.message); setPlan(null) } finally { setBusy('') }
  }
  async function doRun() {
    setBusy('run'); setErr('')
    try {
      const { jobId } = await datagenApi.setRun(conn.stackId, conn.nodeId, body())
      setJob({ id: jobId, status: 'running', inserted: 0, total: plan?.total || 0, tables: [] })
      onChanged?.()
    } catch (e) { setErr(e.message) } finally { setBusy('') }
  }
  const running = job?.status === 'running'
  usePolling(async () => {
    try {
      const j = await datagenApi.job(job.id)
      setJob(j)
      if (j.status !== 'running') { onChanged?.(); datagenApi.tables(conn.stackId, conn.nodeId, db).then((t) => setTables(t || [])).catch(() => {}) }
    } catch { /* keep last */ }
  }, 1000, { enabled: !!job?.id && running })

  const blocked = plan && ((plan.refused?.length > 0) || (plan.tables || []).some((t) => t.problem))
  const set = (k, v) => { setOpts((o) => ({ ...o, [k]: v })); setPlan(null) }

  return (
    <div className="space-y-4">
      <Reveal of={err} role="alert" className="rounded-lg border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">{err}</Reveal>
      <Card title="2 · Tables" subtitle="Pick several tables; their foreign keys decide the order and the row counts">
        {dbs === null && <p className="text-sm text-muted">Reading databases…</p>}
        <div className="mb-3 flex flex-wrap gap-2">
          {(dbs || []).map((d) => (
            <button key={d} onClick={() => pickDb(d)} className={`rounded-md border px-2.5 py-1 text-sm ${db === d ? 'border-primary bg-primary/10' : 'hover:bg-surface2'}`}>{d}</button>
          ))}
        </div>
        {db && (
          tables.length === 0 ? <p className="text-sm text-muted">{db} has no tables.</p> : (
            <>
              <label className="mb-2 flex items-center gap-2 text-sm"><input type="checkbox" checked={allOn} onChange={toggleAll} /> All {tables.length} tables</label>
              <div className="grid max-h-56 gap-x-4 overflow-auto rounded-lg border p-2 sm:grid-cols-2 lg:grid-cols-3">
                {tables.map((t) => (
                  <label key={keyOf(t)} className="flex items-center gap-2 py-0.5 text-sm">
                    <input type="checkbox" checked={!!picked[keyOf(t)]} onChange={() => toggle(t)} />
                    <span className="truncate">{t.schema && t.schema !== db ? `${t.schema}.` : ''}{t.table}</span>
                    <span className="ml-auto text-xs text-muted">{t.exact ? '' : '~'}{(t.estRows || 0).toLocaleString()}</span>
                  </label>
                ))}
              </div>
            </>
          )
        )}
      </Card>

      {chosen.length > 0 && (
        <Card title="3 · Sizes" subtitle={`${chosen.length} table${chosen.length === 1 ? '' : 's'} in ${db}`}>
          <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
            <Field label="Rows without a parent" hint="a table with no parent in the set"><input type="number" min="1" value={opts.baseRows} onChange={(e) => set('baseRows', e.target.value)} className={inputCls} /></Field>
            <Field label="Rows per parent row" hint="changeable per key below"><input type="number" min="0.01" step="0.5" value={opts.ratio} onChange={(e) => set('ratio', e.target.value)} className={inputCls} /></Field>
            <Field label="Seed (0=random)"><input type="number" value={opts.seed} onChange={(e) => set('seed', e.target.value)} className={inputCls} /></Field>
            <Field label="Workers"><input type="number" min="1" max="16" value={opts.threads} onChange={(e) => set('threads', e.target.value)} className={inputCls} /></Field>
            <Field label="Batch size"><input type="number" min="1" max="20000" value={opts.batch} onChange={(e) => set('batch', e.target.value)} className={inputCls} /></Field>
            <Field label="On error"><label className="flex h-9 items-center gap-2 text-sm"><input type="checkbox" checked={opts.stopOnError} onChange={(e) => set('stopOnError', e.target.checked)} /> stop</label></Field>
          </div>
          <div className="mt-3 flex flex-wrap gap-2">
            <Button variant="subtle" onClick={doPlan} disabled={!!busy || running}><Icon.Monitor size={16} /> {busy === 'plan' ? 'Planning…' : plan ? 'Plan again' : 'Plan'}</Button>
            <Button onClick={doRun} disabled={!plan || blocked || !!busy || running}
              why={!plan ? 'Plan first' : blocked ? 'Fix what the plan reports first' : ''}>
              <Icon.Play size={16} /> Fill {plan ? `${plan.tables.length} tables, ${plan.total.toLocaleString()} rows` : 'the tables'}
            </Button>
          </div>

          {plan && (
            <Reveal of={plan} className="mt-4 space-y-3">
              {plan.refused?.length > 0 && (
                <div className="rounded-lg border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">
                  These tables reference each other with no nullable key, so neither can be filled first: {plan.refused.join('; ')}. Leave one of them out.
                </div>
              )}
              {plan.warnings?.length > 0 && (
                <ul className="space-y-0.5 rounded-lg border border-warning/40 bg-warning/10 px-3 py-2 text-xs">
                  {plan.warnings.map((w) => <li key={w}>{w}</li>)}
                </ul>
              )}
              <div className="overflow-auto rounded-lg border">
                <table className="w-full text-sm">
                  <thead className="bg-surface2 text-xs text-muted">
                    <tr><th className="px-3 py-1.5 text-left">#</th><th className="px-3 py-1.5 text-left">Table</th><th className="px-3 py-1.5 text-left">Parents</th><th className="px-3 py-1.5 text-right">Has</th><th className="px-3 py-1.5 text-right">Rows to add</th></tr>
                  </thead>
                  <tbody>
                    {plan.tables.map((t, i) => {
                      const k = `${t.schema}.${t.table}`
                      return (
                        <tr key={k} className="border-t align-top">
                          <td className="px-3 py-1.5 text-muted">{i + 1}</td>
                          <td className="px-3 py-1.5 font-medium">
                            {t.table}
                            {t.problem && <div className="text-xs font-normal text-danger">{t.problem}</div>}
                          </td>
                          <td className="px-3 py-1.5 text-xs">
                            {!(t.parents?.length > 0) && <span className="text-muted">none</span>}
                            {(t.parents || []).map((e) => (
                              <div key={e.key} className="flex flex-wrap items-center gap-1.5">
                                <span>{(e.columns || []).join(', ')} → {e.parent.split('.').pop()}</span>
                                {e.inSet && !e.deferred && (
                                  <label className="flex items-center gap-1 text-muted">×
                                    <input aria-label={`Rows per ${e.parent} row`} type="number" min="0.01" step="0.5" value={ratios[e.key] ?? e.ratio}
                                      onChange={(ev) => { setRatios((r) => ({ ...r, [e.key]: ev.target.value })); setRowsOver((r) => ({ ...r, [k]: '' })) }}
                                      className={`${inputCls} w-16 py-0.5`} />
                                  </label>
                                )}
                                {e.deferred && <Badge tone="warning">set after the load</Badge>}
                                {!e.inSet && <span className="text-muted">(existing rows)</span>}
                              </div>
                            ))}
                          </td>
                          <td className="px-3 py-1.5 text-right tabular-nums text-muted">{(t.existing || 0).toLocaleString()}</td>
                          <td className="px-3 py-1.5 text-right">
                            <input aria-label={`Rows for ${t.table}`} type="number" min="1" value={rowsOver[k] || t.rows}
                              onChange={(ev) => setRowsOver((r) => ({ ...r, [k]: ev.target.value }))} className={`${inputCls} ml-auto w-28 py-0.5 text-right`} />
                          </td>
                        </tr>
                      )
                    })}
                  </tbody>
                </table>
              </div>
              <p className="text-xs text-muted">Changed a count or a ratio? Plan again to see the counts below it follow.</p>
            </Reveal>
          )}

          <Reveal of={job?.id}>{job && <SetJob job={job} onCancel={() => datagenApi.cancel(job.id).catch(() => {})} />}</Reveal>
        </Card>
      )}
    </div>
  )
}

function SetJob({ job, onCancel }) {
  const pct = job.total > 0 ? Math.min(100, Math.round(((job.inserted || 0) / job.total) * 100)) : 0
  return (
    <div className="mt-4 space-y-3 rounded-lg border p-3">
      <div className="flex flex-wrap items-center gap-2">
        <Badge tone={STATUS_TONE[job.status] || 'muted'}>{job.status}</Badge>
        <span className="text-sm font-medium">{(job.inserted || 0).toLocaleString()} / {(job.total || 0).toLocaleString()} rows</span>
        {job.phase && <span className="text-xs text-muted">{job.phase}…</span>}
        {job.status === 'running' && <Button size="sm" variant="subtle" className="ml-auto" onClick={onCancel}>Cancel</Button>}
      </div>
      <div className="h-2 overflow-hidden rounded-full bg-surface2"><div className={`h-full transition-all ${job.status === 'error' ? 'bg-danger' : 'bg-primary'}`} style={{ width: `${pct}%` }} /></div>
      {job.message && <div className="rounded bg-surface2 px-2 py-1 font-mono text-xs text-muted">{job.message}</div>}
      {job.tables?.length > 0 && (
        <div className="grid gap-x-4 gap-y-1 text-xs sm:grid-cols-2">
          {job.tables.map((t) => (
            <div key={t.name} className="flex items-center gap-2">
              <span className="w-40 truncate" title={t.name}>{t.name.split('.').pop()}</span>
              <div className="h-1.5 flex-1 overflow-hidden rounded-full bg-surface2">
                <div className={`h-full ${t.status === 'error' ? 'bg-danger' : 'bg-primary'}`} style={{ width: `${t.total ? Math.min(100, Math.round((t.inserted / t.total) * 100)) : 0}%` }} />
              </div>
              <span className="w-20 text-right tabular-nums text-muted">{t.status === 'queued' || t.status === 'skipped' ? t.status : (t.inserted || 0).toLocaleString()}</span>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}

function JobsPanel({ conn, tick }) {
  const [jobs, setJobs] = useState(null)
  const load = () => datagenApi.jobs(conn?.stackId).then((j) => setJobs(Array.isArray(j) ? j : [])).catch(() => setJobs([]))
  useEffect(() => { load() }, [conn?.stackId, tick])
  const anyRunning = (jobs || []).some((j) => j.status === 'running')
  usePolling(load, anyRunning ? 2000 : 15000, { enabled: true })
  // Collapsed to a count while nothing runs, unless opened; a running job opens it.
  const [open, setOpen] = useState(null)
  const shown = open ?? anyRunning
  const copy = async (j) => {
    try {
      const full = await datagenApi.job(j.id)
      const cmd = `curl -sS -H "Authorization: Bearer $DBCANVAS_TOKEN" -H 'Content-Type: application/json' -X POST "$URL${jobEndpoint(full)}" -d '${JSON.stringify(full.config || {}).replaceAll("'", "'\\''")}'`
      await navigator.clipboard?.writeText(cmd)
    } catch { /* nothing to copy */ }
  }
  const [rerunErr, setRerunErr] = useState('')
  const rerun = async (j) => {
    setRerunErr('')
    try { await datagenApi.rerun(await datagenApi.job(j.id)); load() } catch (e) { setRerunErr(`${j.database}: ${e.message}`) }
  }
  return (
    <aside className="min-w-0">
      <Card title={jobs?.length ? `Jobs (${jobs.length})` : 'Jobs'} subtitle={conn ? `On ${conn.stackName}` : 'All stacks'}
        action={jobs?.length > 0 && <button type="button" className="text-sm text-muted hover:text-fg" onClick={() => setOpen(!shown)} aria-expanded={shown}>{shown ? 'Hide' : 'Show'}</button>}>
        {rerunErr && <div className="mb-2 rounded-lg border border-danger/40 bg-danger/10 px-2 py-1 text-xs text-danger">{rerunErr}</div>}
        {jobs !== null && jobs.length > 0 && !shown ? (
          <p className="text-sm text-muted">{jobs.length} recent job{jobs.length === 1 ? '' : 's'}, none running.</p>
        ) : jobs === null ? <p className="text-sm text-muted">Loading…</p> : jobs.length === 0 ? (
          <p className="text-sm text-muted">No jobs yet.</p>
        ) : (
          <ul className="max-h-[70vh] space-y-2 overflow-auto">
            {jobs.slice(0, 30).map((j) => (
              <li key={j.id} className="rounded-lg border px-2.5 py-2 text-xs">
                <div className="flex items-center gap-2">
                  <Badge tone={STATUS_TONE[j.status] || 'muted'}>{j.status}</Badge>
                  <span className="truncate font-medium" title={`${j.database}.${j.table}`}>{j.kind === 'scenario' ? `${j.table} → ${j.database}` : j.kind === 'set' ? `${j.database} · ${j.table}` : `${j.database}.${j.table}`}</span>
                </div>
                <div className="mt-1 text-muted">{j.stackName} › {j.nodeLabel || j.nodeId}</div>
                <div className="mt-1 flex flex-wrap gap-x-3 text-muted">
                  <span>{(j.inserted || 0).toLocaleString()} {j.engine === 'mongodb' ? 'docs' : 'rows'}</span>
                  {j.errors > 0 && <span className="text-danger">{j.errors.toLocaleString()} failed</span>}
                  <span>{Math.round(j.elapsedSec || 0)}s</span>
                  <span>{new Date(j.start).toLocaleString()}</span>
                </div>
                {j.status === 'running' && j.phase && <div className="mt-1 text-muted">{j.phase}…</div>}
                {j.message && j.status !== 'done' && <div className="mt-1 line-clamp-2 break-words font-mono text-[11px] text-muted" title={j.message}>{j.message}</div>}
                <div className="mt-1.5 flex gap-1">
                  {j.status === 'running' && <Button size="sm" variant="ghost" onClick={() => datagenApi.cancel(j.id).then(load).catch(() => {})}>Cancel</Button>}
                  {j.status !== 'running' && <Button size="sm" variant="ghost" onClick={() => rerun(j)} title="Start this job again with the same settings and seed"><Icon.Play size={12} /> Run again</Button>}
                  {j.status !== 'running' && <Button size="sm" variant="ghost" onClick={() => copy(j)} title="Copy this job's settings as a curl call to the API"><Icon.Copy size={12} /> Copy as API call</Button>}
                </div>
              </li>
            ))}
          </ul>
        )}
      </Card>
    </aside>
  )
}

// viewRowsFn is the next step after a fill: the rows in Database Explorer, read (run: a SELECT
// with a LIMIT) in a new query tab named after the table, on
// the same node (Explorer names a deployed node "<stack>~n~<node>", app/dbexplorer.go). SQL only:
// Explorer's MongoDB tab takes a different query, and the collection is a click away in its tree.
export function viewRowsFn(conn, db, sel) {
  const q = (name, quote) => `${quote}${String(name).replaceAll(quote, quote + quote)}${quote}`
  let sql
  if (conn.engine === 'mysql') sql = `SELECT * FROM ${db ? `${q(db, '`')}.` : ''}${q(sel.table, '`')} LIMIT 100`
  else if (conn.engine === 'postgres') sql = `SELECT * FROM ${sel.schema ? `${q(sel.schema, '"')}.` : ''}${q(sel.table, '"')} LIMIT 100`
  else return null
  return () => {
    sendHandoff('dbx-open', JSON.stringify({ connectionId: `${conn.stackId}~n~${conn.nodeId}`, database: db || '', sql, title: sel.table, run: true }))
    location.hash = 'database-explorer'
  }
}

function JobProgress({ job, onCancel, onViewRows }) {
  const sized = job.mode === 'size' && job.targetBytes > 0
  const pct = sized ? Math.min(100, Math.round(((job.bytes || 0) / job.targetBytes) * 100))
    : job.total > 0 ? Math.min(100, Math.round(((job.inserted || 0) / job.total) * 100)) : 0
  return (
    <div className="mt-4 rounded-lg border p-3">
      <div className="mb-2 flex flex-wrap items-center gap-2">
        <Badge tone={STATUS_TONE[job.status] || 'muted'}>{job.status}</Badge>
        <span className="text-sm font-medium">
          {(job.inserted || 0).toLocaleString()}{job.total > 0 ? ` / ${job.total.toLocaleString()}` : ''} {job.kind === 'valkey' ? 'keys' : 'rows'}{job.config?.output ? ' written to the file' : ''}
          {sized && <span className="font-normal text-muted"> · {fmtBytes(job.bytes || 0)} of {fmtBytes(job.targetBytes)}</span>}
          {job.mode === 'trickle' && job.status === 'running' && <span className="font-normal text-muted"> · trickling until stopped</span>}
        </span>
        {job.status === 'running' && job.phase && <span className="text-xs text-muted">{job.phase}…</span>}
        {job.status === 'running' && <Button variant="subtle" size="sm" className="ml-auto" onClick={onCancel}>{job.mode === 'trickle' ? 'Stop' : 'Cancel'}</Button>}
        {job.config?.output && job.status !== 'running'
          ? job.inserted > 0 && <a className="ml-auto text-sm text-primary underline" href={`/api/datagen/jobs/${encodeURIComponent(job.id)}/file`} download>Download the {job.config.output.toUpperCase()} file</a>
          : onViewRows && <Button variant="subtle" size="sm" className="ml-auto" onClick={onViewRows}>View the rows in Explorer</Button>}
      </div>
      <div className="h-2 overflow-hidden rounded-full bg-surface2">
        <div className={`h-full transition-all ${job.status === 'error' ? 'bg-danger' : job.status === 'partial' ? 'bg-warning' : 'bg-primary'}`} style={{ width: `${pct}%` }} />
      </div>
      <div className="mt-2 flex flex-wrap gap-x-4 gap-y-1 text-xs text-muted">
        <span>{Math.round(job.rowsPerSec || 0).toLocaleString()} rows/s</span>
        <span>elapsed {Math.round(job.elapsedSec || 0)}s</span>
        {job.status === 'running' && job.total > 0 && <span>ETA {Math.round(job.etaSec || 0)}s</span>}
        {job.errors > 0 && <span className="text-danger">{job.errors.toLocaleString()} rows failed</span>}
        {(job.updated > 0 || job.deleted > 0) && <span>churn: {(job.updated || 0).toLocaleString()} updated · {(job.deleted || 0).toLocaleString()} deleted</span>}
      </div>
      {job.warnings?.length > 0 && <ul className="mt-2 space-y-0.5 text-xs text-warning">{job.warnings.map((w) => <li key={w}>{w}</li>)}</ul>}
      {job.errorList?.length > 0 ? (
        <ul className="mt-2 space-y-1">
          {job.errorList.map((e) => (
            <li key={e.message} className="rounded bg-surface2 px-2 py-1 font-mono text-xs text-muted">
              {e.column && <b>{e.column}: </b>}{e.message} <span className="text-danger">({e.rows.toLocaleString()} rows)</span>
            </li>
          ))}
        </ul>
      ) : job.message && <div className="mt-2 rounded bg-surface2 px-2 py-1 font-mono text-xs text-muted">{job.message}</div>}
    </div>
  )
}

// ValkeyPanel writes keys to a standalone Valkey node: a pattern, a count, a type and its
// values, and an optional TTL (app/datagen_valkey.go).
const VALKEY_GENS = ['word', 'sentence', 'paragraph', 'firstname', 'lastname', 'fullname', 'email', 'city', 'int', 'decimal', 'uuid', 'json', 'timestamp', 'bool', 'bytes']
function ValkeyPanel({ conn, onChanged }) {
  const [f, setF] = useState({ db: 0, keyPattern: 'user:{n}', count: 10000, type: 'hash', value: 'sentence', size: 64,
    fields: 'name:fullname, email:email, city:city, visits:int, updated:timestamp', minLen: 3, maxLen: 10, scoreMin: 0, scoreMax: 1000,
    ttlMin: 0, ttlMax: 0, seed: 0, threads: 4, batch: 500 })
  const [preview, setPreview] = useState(null)
  const [job, setJob] = useState(null)
  const [busy, setBusy] = useState('')
  const [err, setErr] = useState('')
  const set = (k) => (e) => setF({ ...f, [k]: e.target.value })
  const body = () => ({
    db: Number(f.db), keyPattern: f.keyPattern, count: Number(f.count), type: f.type, value: f.type === 'hash' ? '' : f.value, size: Number(f.size),
    fields: f.type === 'hash' ? f.fields.split(',').map((x) => x.trim()).filter(Boolean).map((x) => { const [name, gen] = x.split(':').map((y) => y.trim()); return { name, gen: gen || 'word' } }) : [],
    minLen: Number(f.minLen), maxLen: Number(f.maxLen), scoreMin: Number(f.scoreMin), scoreMax: Number(f.scoreMax),
    ttlMin: Number(f.ttlMin), ttlMax: Number(f.ttlMax), seed: Number(f.seed) || 0, threads: Number(f.threads), batch: Number(f.batch),
  })
  async function doPreview() {
    setBusy('preview'); setErr('')
    try { setPreview(await datagenApi.valkeyPreview(conn.stackId, conn.nodeId, body())) } catch (e) { setErr(e.message) } finally { setBusy('') }
  }
  async function doRun() {
    setBusy('run'); setErr('')
    try {
      const { jobId } = await datagenApi.valkeyRun(conn.stackId, conn.nodeId, body())
      setJob({ id: jobId, status: 'running', inserted: 0, total: Number(f.count) })
    } catch (e) { setErr(e.message) } finally { setBusy('') }
  }
  const running = job?.status === 'running'
  usePolling(async () => {
    try {
      const j = await datagenApi.job(job.id)
      setJob(j)
      if (j.status !== 'running') onChanged?.()
    } catch { /* keep last */ }
  }, 1000, { enabled: !!job?.id && running })
  const coll = f.type === 'list' || f.type === 'set' || f.type === 'zset'
  return (
    <div className="space-y-4">
      <Reveal of={err} role="alert" className="rounded-lg border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">{err}</Reveal>
      <Card title="2 · Keys" subtitle={`Keys on ${conn.label || conn.nodeId}: a pattern, a type and its values, an optional TTL`}>
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
          <Field label="Key pattern" hint="{n} {uuid} {word} {int}"><input value={f.keyPattern} onChange={set('keyPattern')} className={inputCls} /></Field>
          <Field label="Keys"><input type="number" min="1" value={f.count} onChange={set('count')} className={inputCls} /></Field>
          <Field label="Type">
            <select aria-label="Type" value={f.type} onChange={set('type')} className={inputCls}>
              {['string', 'hash', 'list', 'set', 'zset'].map((t) => <option key={t} value={t}>{t === 'zset' ? 'sorted set' : t}</option>)}
            </select>
          </Field>
          {f.type !== 'hash' && (
            <Field label={f.type === 'string' ? 'Value' : 'Members'}>
              <select aria-label="Value generator" value={f.value} onChange={set('value')} className={inputCls}>
                {VALKEY_GENS.map((g) => <option key={g} value={g}>{g}</option>)}
              </select>
            </Field>
          )}
          {f.value === 'bytes' && f.type !== 'hash' && <Field label="Bytes"><input type="number" min="1" value={f.size} onChange={set('size')} className={inputCls} /></Field>}
          {coll && <Field label="Members per key" hint="min – max"><span className="flex gap-1"><input type="number" min="1" value={f.minLen} onChange={set('minLen')} className={inputCls} /><input type="number" min="1" value={f.maxLen} onChange={set('maxLen')} className={inputCls} /></span></Field>}
          {f.type === 'zset' && <Field label="Scores" hint="min – max"><span className="flex gap-1"><input type="number" value={f.scoreMin} onChange={set('scoreMin')} className={inputCls} /><input type="number" value={f.scoreMax} onChange={set('scoreMax')} className={inputCls} /></span></Field>}
          <Field label="TTL (seconds)" hint="min – max; 0 none"><span className="flex gap-1"><input type="number" min="0" value={f.ttlMin} onChange={set('ttlMin')} className={inputCls} /><input type="number" min="0" value={f.ttlMax} onChange={set('ttlMax')} className={inputCls} /></span></Field>
          <Field label="Database" hint="0–15"><input type="number" min="0" max="15" value={f.db} onChange={set('db')} className={inputCls} /></Field>
          <Field label="Seed (0=random)"><input type="number" value={f.seed} onChange={set('seed')} className={inputCls} /></Field>
          <Field label="Connections"><input type="number" min="1" max="16" value={f.threads} onChange={set('threads')} className={inputCls} /></Field>
        </div>
        {f.type === 'hash' && (
          <Field label="Hash fields" hint={`name:generator, … — generators: ${VALKEY_GENS.join(', ')}`}>
            <input value={f.fields} onChange={set('fields')} className={`${inputCls} mt-1 w-full`} />
          </Field>
        )}
        <div className="mt-3 flex flex-wrap gap-2">
          <Button variant="subtle" onClick={doPreview} disabled={!!busy || running}><Icon.Monitor size={16} /> {busy === 'preview' ? 'Previewing…' : 'Preview'}</Button>
          <Button onClick={doRun} disabled={!!busy || running}><Icon.Play size={16} /> Write keys</Button>
        </div>
        {preview && (
          <Reveal of={preview} className="mt-3 space-y-2 text-sm">
            {preview.keysNow !== undefined && <div className="text-muted">The database holds {Number(preview.keysNow).toLocaleString()} keys now; keys the pattern repeats are overwritten.</div>}
            {preview.warning && <div className="text-warning">{preview.warning}</div>}
            <pre className="max-h-64 overflow-auto rounded-lg border bg-surface2 p-2 font-mono text-xs">{(preview.commands || []).join('\n')}</pre>
          </Reveal>
        )}
        <Reveal of={job?.id}>{job && <JobProgress job={job} onCancel={() => datagenApi.cancel(job.id).catch(() => {})} />}</Reveal>
      </Card>
    </div>
  )
}

// DeployForScenario deploys a one-node stack through the normal stack path (apply a stack file,
// deploy, wait for the node) and then loads a scenario on it — the page's `dbcanvas up NAME
// --node ps --data ps-01=library`. Nothing is deployed before the button, and the card says what
// will run. The stack is an ordinary one with a TTL: it stays if the page is closed, and the
// load can then be started from the Scenario tab.
const DEPLOY_KINDS = [
  { kind: 'ps', engine: 'mysql', product: 'Percona Server for MySQL' },
  { kind: 'pg', engine: 'postgres', product: 'Percona Distribution for PostgreSQL' },
  { kind: 'psm', engine: 'mongodb', product: 'Percona Server for MongoDB' },
]
function DeployForScenario({ onClose, onChanged }) {
  const [list, setList] = useState(null)
  const [f, setF] = useState({ scenario: '', kind: 'ps', version: '', memoryGb: 2, name: '', ttl: '8h', scale: 1, seed: 0 })
  const [step, setStep] = useState('') // what is happening now
  const [stack, setStack] = useState(null) // { id, nodeId }
  const [job, setJob] = useState(null)
  const [err, setErr] = useState('')
  useEffect(() => { datagenApi.scenarios().then((l) => setList(Array.isArray(l) ? l : [])).catch((e) => setErr(e.message)) }, [])
  const sc = list?.find((s) => s.name === f.scenario)
  const kinds = DEPLOY_KINDS.filter((k) => !sc || (sc.engines || []).includes(k.engine))
  const kind = DEPLOY_KINDS.find((k) => k.kind === f.kind) || DEPLOY_KINDS[0]
  const name = f.name || (f.scenario ? `${f.scenario.replace(/_/g, '-')}-lab` : '')
  const nodeLabel = `${f.kind}-01`
  const set = (k) => (e) => setF({ ...f, [k]: e.target.value })
  const busy = !!step && !job
  const api = async (method, path, body) => {
    const res = await fetch(path, { method, credentials: 'same-origin', headers: body ? { 'Content-Type': 'application/json' } : {}, body: body ? JSON.stringify(body) : undefined })
    const data = await res.json().catch(() => null)
    if (!res.ok) throw new Error((data && (data.error || data.issues?.map((i) => i.message).join('; '))) || `Request failed (${res.status})`)
    return data
  }
  async function go() {
    setErr(''); setJob(null)
    const node = [f.kind, f.version && `version=${f.version}`, Number(f.memoryGb) > 0 && `memoryGb=${Number(f.memoryGb)}`].filter(Boolean).join(',')
    const file = `apiVersion: dbcanvas/v1\nkind: Stack\nname: ${name}\nttl: ${f.ttl}\nnodes:\n  - ${node}\n`
    try {
      setStep('creating the stack')
      const plan = await api('POST', '/api/stacks/apply', { file })
      if (plan.action !== 'create') throw new Error(`a stack named ${name} already exists: choose another name`)
      if (!plan.ok && plan.ok !== undefined) throw new Error('the design has errors')
      setStep('deploying')
      await api('POST', `/api/stacks/${plan.stackId}/deploy`)
      // The node, once the stack lists it, then its state until it runs.
      // Up to an hour: a fresh node downloads its packages, and a slow mirror can take most of that.
      let nid = ''
      let running = false
      for (let i = 0; i < 720; i++) {
        const st = await api('GET', `/api/stacks/${plan.stackId}`)
        const nodes = st.nodes || st.design?.nodes || []
        nid = nid || (nodes.find((n) => n.label === nodeLabel) || nodes.find((n) => n.type === f.kind) || {}).id || ''
        if (nid) {
          setStack({ id: plan.stackId, nodeId: nid })
          const n = await api('GET', `/api/stacks/${plan.stackId}/nodes/${nid}`).catch(() => null)
          const state = n?.state || ''
          setStep(`deploying ${nodeLabel}${state ? ` (${state})` : ''}`)
          if (state === 'running') { running = true; break }
          if (state === 'failed' || state === 'error') throw new Error(`${nodeLabel} did not deploy: see the stack`)
        }
        await new Promise((r) => setTimeout(r, 5000))
      }
      if (!running) throw new Error(`${nodeLabel} is still deploying after an hour: once it runs, load ${f.scenario} on it from the Scenario tab`)
      setStep(`loading ${f.scenario}`)
      const { jobId } = await datagenApi.scenarioRun(plan.stackId, nid, { scenario: f.scenario, scale: Number(f.scale), seed: Number(f.seed) || 0 })
      setJob({ id: jobId, status: 'running', inserted: 0, total: Math.round((sc?.rowsAtScale1 || 0) * Number(f.scale)) })
      onChanged?.()
    } catch (e) { setErr(e.message); setStep('') }
  }
  usePolling(async () => {
    try {
      const j = await datagenApi.job(job.id)
      setJob(j)
      if (j.status !== 'running') onChanged?.()
    } catch { /* keep last */ }
  }, 1500, { enabled: !!job?.id && job.status === 'running' })
  return (
    <Card title="Deploy a server for a scenario" subtitle="A new stack with one database node, then the scenario loaded on it"
      action={<button type="button" className="text-sm text-muted hover:text-fg" onClick={onClose} disabled={busy}>Close</button>}>
      {err && <div className="mb-3 rounded-lg border border-danger/40 bg-danger/10 px-3 py-2 text-sm text-danger">{err}</div>}
      <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
        <Field label="Scenario">
          <select aria-label="Scenario" value={f.scenario} onChange={(e) => {
            const s = list.find((x) => x.name === e.target.value)
            const ok = DEPLOY_KINDS.filter((k) => (s?.engines || []).includes(k.engine))
            setF({ ...f, scenario: e.target.value, kind: ok.some((k) => k.kind === f.kind) ? f.kind : (ok[0]?.kind || 'ps') })
          }} className={inputCls} disabled={busy}>
            <option value="">{list ? 'Choose…' : 'Loading…'}</option>
            {(list || []).map((s) => <option key={s.name} value={s.name}>{s.title || s.name}</option>)}
          </select>
        </Field>
        <Field label="Database">
          <select aria-label="Database server" value={f.kind} onChange={set('kind')} className={inputCls} disabled={busy}>
            {kinds.map((k) => <option key={k.kind} value={k.kind}>{k.product}</option>)}
          </select>
        </Field>
        <Field label="Version" hint="empty: the latest"><input value={f.version} onChange={set('version')} placeholder="latest" className={inputCls} disabled={busy} /></Field>
        <Field label="Memory (GiB)" hint="0: no limit"><input type="number" min="0" value={f.memoryGb} onChange={set('memoryGb')} className={inputCls} disabled={busy} /></Field>
        <Field label="Stack name"><input value={name} onChange={set('name')} placeholder="scenario-lab" className={inputCls} disabled={busy} /></Field>
        <Field label="Expires after" hint="e.g. 8h, 2d"><input value={f.ttl} onChange={set('ttl')} className={inputCls} disabled={busy} /></Field>
        <Field label="Scale"><input type="number" min="0.01" step="0.1" value={f.scale} onChange={set('scale')} className={inputCls} disabled={busy} /></Field>
        <Field label="Seed (0=random)"><input type="number" value={f.seed} onChange={set('seed')} className={inputCls} disabled={busy} /></Field>
      </div>
      {f.scenario && (
        <p className="mt-3 text-sm text-muted">
          Creates the stack <b className="text-fg">{name}</b> with one container, <b className="text-fg">{nodeLabel}</b>: {kind.product}
          {f.version ? ` ${f.version}` : ' (latest version)'}, {Number(f.memoryGb) > 0 ? `limited to ${Number(f.memoryGb)} GiB of memory` : 'with no memory limit'},
          expiring after {f.ttl}. Once it runs, loads {sc?.title || f.scenario} at scale {f.scale} (about {Math.round((sc?.rowsAtScale1 || 0) * Number(f.scale || 0)).toLocaleString()} rows).
          The stack stays if you close this page; remove it from Stacks when you are done.
        </p>
      )}
      <div className="mt-3 flex flex-wrap items-center gap-3">
        <Button onClick={go} disabled={!f.scenario || !name || busy || !!job}><Icon.Play size={16} /> Deploy and load</Button>
        {step && !job && <span className="text-sm text-muted">{step}…</span>}
        {stack && <button type="button" className="text-sm text-primary hover:underline" onClick={() => openStackInDesigner(null, stack.id, stack.nodeId)}>Open the stack</button>}
      </div>
      {job && <JobProgress job={job} onCancel={() => datagenApi.cancel(job.id).catch(() => {})} />}
    </Card>
  )
}

