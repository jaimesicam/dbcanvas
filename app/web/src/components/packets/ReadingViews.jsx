import { useEffect, useMemo, useState } from 'react'
import { pageTab } from '../ui.jsx'
import { pktApi } from '../../lib/pktApi.js'
import { pktLadderKey, pktRowFrame, pktWaterfall, pktMapModel, pktRowForFrame, pktExchangeForFrame } from '../../lib/pktViews.js'
import { FilterBar } from './FilterBar.jsx'
import { FindingsStrip } from './FindingsStrip.jsx'
import { Ladder } from './Ladder.jsx'
import { Waterfall } from './Waterfall.jsx'
import { MapView } from './MapView.jsx'

// ReadingViews is the view strip of the Packets card (spec 8.1): Ladder · Waterfall · Map ·
// Table, the findings above them and the filter line. The Table is the page's packet list,
// passed in as `table`; the other three read the capture as exchanges and chains
// (pktview.go) and fetch only what the view on screen draws.
//
// view is the page's choice ('' until the person picks one): the Ladder for a capture of
// several taps or with any chain, the Table otherwise. While a capture runs and its frames
// are readable (cap.live), the view on screen is fetched again as the packet count grows.
//
// focusFrame ({ capId, frame, ts, n }, n changing on every request) asks for a frame to be
// selected in the Ladder: the chain that holds it is opened (in the Ladder and in the
// chain panel), and its row selected and scrolled to. A frame that is in no exchange stays
// in the Table. The page uses it for a flight recorder's hit.

export const PKT_VIEWS = [['ladder', 'Ladder'], ['waterfall', 'Waterfall'], ['map', 'Map'], ['table', 'Table']]

// pktDefaultView is the view a capture opens on when the person has not picked one.
export const pktDefaultView = (cap, chainCount) =>
  ((cap?.taps?.length || 0) > 1 || chainCount > 0 ? 'ladder' : 'table')

export function ReadingViews({ cap, view, setView, table, onPickFrame, chainId, onOpenChain, onCloseChain, focusFrame }) {
  const [filter, setFilter] = useState('')
  const [filterErr, setFilterErr] = useState('')
  const [loadErr, setLoadErr] = useState('')
  const [level, setLevel] = useState('chain')
  const [open, setOpen] = useState([])
  const [ladder, setLadder] = useState(null)
  const [wf, setWf] = useState(null)
  const [map, setMap] = useState(null)
  const [findings, setFindings] = useState(null)
  const [chainCount, setChainCount] = useState(0)
  const [exById, setExById] = useState(null)
  const [selKey, setSelKey] = useState('')
  const [axis, setAxis] = useState('rows')
  // The frame asked for by focusFrame, until the Ladder shows its row; then reveal is the
  // row to scroll to and focus.
  const [want, setWant] = useState(null)
  const [reveal, setReveal] = useState({ key: '', n: 0 })

  const id = cap?.id
  const liveNow = cap?.state === 'capturing' && !!cap?.live
  // tick changes when there is more to read: a new capture, a state change, or (live) more
  // packets.
  const tick = `${id}|${cap?.state}|${liveNow ? cap?.summary?.packets || 0 : ''}`
  const readable = cap?.state === 'ready' || liveNow
  const shown = view || pktDefaultView(cap, chainCount)

  // A new capture starts with no filter, nothing open and nothing selected.
  useEffect(() => {
    setFilter(''); setFilterErr(''); setOpen([]); setLadder(null); setWf(null); setMap(null)
    setFindings(null); setChainCount(0); setExById(null); setSelKey(''); setLoadErr(''); setWant(null)
  }, [id])

  const fail = (e) => {
    if (e?.status === 400) setFilterErr(e.message)
    else if (e?.status !== 409) setLoadErr(e?.message || String(e))
  }

  // Findings and the chain count (which decides the default view), once per tick.
  useEffect(() => {
    if (!id || !readable) return
    let gone = false
    pktApi.findings(id).then((f) => { if (!gone) setFindings(f) }).catch(() => {})
    pktApi.chains(id, { limit: 1 }).then((c) => { if (!gone) setChainCount(c?.matched || 0) }).catch(() => {})
    return () => { gone = true }
  }, [tick]) // eslint-disable-line react-hooks/exhaustive-deps

  // The view on screen.
  useEffect(() => {
    if (!id || !readable || shown === 'table') return
    let gone = false
    const ok = () => { if (!gone) { setFilterErr(''); setLoadErr('') } }
    if (shown === 'ladder') {
      pktApi.ladder(id, { level, open, filter })
        .then((d) => { if (!gone) { setLadder(d); ok() } })
        .catch((e) => { if (!gone) fail(e) })
    } else if (shown === 'waterfall') {
      Promise.all([pktApi.chains(id, { filter }), pktApi.ladder(id, { level: 'exchange', filter })])
        .then(([c, x]) => { if (!gone) { setWf(pktWaterfall(c?.chains || [], x?.rows || [])); ok() } })
        .catch((e) => { if (!gone) fail(e) })
    } else if (shown === 'map') {
      pktApi.overview(id, { filter, buckets: 120 })
        .then((o) => { if (!gone) { setMap(o); ok() } })
        .catch((e) => { if (!gone) fail(e) })
    }
    return () => { gone = true }
  }, [tick, shown, level, open.join(','), filter]) // eslint-disable-line react-hooks/exhaustive-deps

  // A weak link's tooltip names the exchanges it could have belonged to: those come from
  // /exchanges, fetched once a ladder with a weak row is on screen.
  const hasWeak = (ladder?.rows || []).some((r) => r.weak)
  useEffect(() => {
    if (!id || !hasWeak || exById) return
    pktApi.exchanges(id, { limit: 5000, folded: 1 })
      .then((d) => setExById(Object.fromEntries((d?.exchanges || []).map((x) => [x.id, x]))))
      .catch(() => {})
  }, [id, hasWeak]) // eslint-disable-line react-hooks/exhaustive-deps

  const mapModel = useMemo(() => (map ? pktMapModel(cap, map.lanes, ladder?.lifelines) : null), [map, cap?.hosts, cap?.taps, ladder?.lifelines]) // eslint-disable-line react-hooks/exhaustive-deps

  // A frame asked for from outside: find its exchange, open its chain, and wait for the row.
  useEffect(() => {
    if (!focusFrame || !id || (focusFrame.capId && focusFrame.capId !== id)) return undefined
    const { frame, ts } = focusFrame
    let gone = false
    const near = ts ? { from: (Number(ts) - 1).toFixed(6), to: (Number(ts) + 1).toFixed(6) } : {}
    pktApi.exchanges(id, { ...near, limit: 5000, folded: 1 })
      .then((d) => {
        if (gone) return
        const x = pktExchangeForFrame(d?.exchanges, frame, ts)
        if (!x) { setView('table'); return }
        setFilter(''); setFilterErr('')
        if (level === 'chain' && x.chain >= 0) setOpen((o) => (o.includes(x.chain) ? o : [...o, x.chain]))
        if (x.chain >= 0) onOpenChain?.(x.chain)
        setWant({ frame, exchange: x.id, n: focusFrame.n })
        setView('ladder')
      })
      .catch(() => { if (!gone) setView('table') })
    return () => { gone = true }
  }, [focusFrame?.n, id]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    if (!want || !ladder?.rows) return
    let i = pktRowForFrame(ladder.rows, want.frame)
    if (i < 0) i = ladder.rows.findIndex((r) => r.kind !== 'chain' && r.exchange === want.exchange)
    if (i < 0) return
    const key = pktLadderKey(ladder.rows[i])
    setSelKey(key)
    setReveal({ key, n: want.n })
    setWant(null)
  }, [ladder, want])

  const toggle = (cid) => setOpen((o) => (o.includes(cid) ? o.filter((x) => x !== cid) : [...o, cid]))
  const openChain = (cid) => {
    if (cid === null || cid === undefined || cid < 0) return
    setOpen((o) => (o.includes(cid) ? o : [...o, cid]))
    onOpenChain?.(cid)
  }
  const pickRow = (r) => {
    setSelKey(r.key || pktLadderKey(r))
    const f = pktRowFrame(r)
    if (f > 0) onPickFrame?.(f)
    else if (r.chain >= 0) onOpenChain?.(r.chain)
  }
  const fromFinding = (cid) => {
    if (shown !== 'ladder' && shown !== 'waterfall') setView('ladder')
    openChain(cid)
  }

  const tabKeys = (e) => {
    if (e.key !== 'ArrowRight' && e.key !== 'ArrowLeft') return
    e.preventDefault()
    const i = PKT_VIEWS.findIndex(([v]) => v === shown)
    const next = PKT_VIEWS[(i + (e.key === 'ArrowRight' ? 1 : PKT_VIEWS.length - 1)) % PKT_VIEWS.length][0]
    setView(next)
    document.getElementById(`pkt-view-${next}`)?.focus()
  }

  return (
    <div>
      <FindingsStrip data={findings} onOpen={fromFinding} />
      <div role="tablist" aria-label="View" className="mb-3 flex items-center gap-1 border-b" onKeyDown={tabKeys}>
        {PKT_VIEWS.map(([v, label]) => (
          <button key={v} type="button" role="tab" id={`pkt-view-${v}`} aria-selected={shown === v}
            aria-controls="pkt-view-panel" tabIndex={shown === v ? 0 : -1}
            className={pageTab(shown === v)} onClick={() => setView(v)}>
            {label}
          </button>
        ))}
        {liveNow && <span className="ml-auto text-[11px] text-primary" aria-live="polite">live: {Number(cap?.summary?.packets || 0).toLocaleString()} frames so far</span>}
      </div>
      <div role="tabpanel" id="pkt-view-panel" aria-labelledby={`pkt-view-${shown}`}>
        {shown !== 'table' && (
          <div className="mb-3">
            <FilterBar value={filter} error={filterErr} onApply={(v) => { setFilterErr(''); setFilter(v) }} />
          </div>
        )}
        {loadErr && shown !== 'table' && (
          <p role="alert" className="mb-2 text-xs text-danger"><span aria-hidden="true">✕ </span>{loadErr}</p>
        )}
        {shown === 'ladder' && (
          <Ladder data={ladder} level={level} setLevel={setLevel} open={open} onToggle={toggle}
            onOpenChain={openChain} onPickRow={pickRow} onClose={onCloseChain} chainId={chainId}
            selectedKey={selKey} axis={axis} setAxis={setAxis} revealKey={reveal.key} revealN={reveal.n}
            firstTs={cap?.summary?.firstTs} exById={exById} live={liveNow} />
        )}
        {shown === 'waterfall' && (
          <Waterfall model={wf} onOpenChain={openChain} onPickRow={pickRow} selectedKey={selKey} chainId={chainId} onClose={onCloseChain} />
        )}
        {shown === 'map' && <MapView model={mapModel} overview={map} filter={filter} onFilter={(f) => { setFilterErr(''); setFilter(f) }} />}
        {shown === 'table' && (
          <>
            <p className="mb-2 text-[11px] text-muted">Every frame once, with where it was seen. The range and filters in the Traffic Timeline above narrow it.</p>
            {table}
          </>
        )}
      </div>
    </div>
  )
}
