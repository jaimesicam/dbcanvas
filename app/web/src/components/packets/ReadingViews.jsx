import { useEffect, useMemo, useState } from 'react'
import { pageTab } from '../ui.jsx'
import { pktApi } from '../../lib/pktApi.js'
import { pktLadderKey, pktRowFrame, pktWaterfall, pktMapModel } from '../../lib/pktViews.js'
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

export const PKT_VIEWS = [['ladder', 'Ladder'], ['waterfall', 'Waterfall'], ['map', 'Map'], ['table', 'Table']]

// pktDefaultView is the view a capture opens on when the person has not picked one.
export const pktDefaultView = (cap, chainCount) =>
  ((cap?.taps?.length || 0) > 1 || chainCount > 0 ? 'ladder' : 'table')

export function ReadingViews({ cap, view, setView, table, onPickFrame, chainId, onOpenChain, onCloseChain }) {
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
    setFindings(null); setChainCount(0); setExById(null); setSelKey(''); setLoadErr('')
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
      pktApi.overview(id, { filter, buckets: 40 })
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
            selectedKey={selKey}
            firstTs={cap?.summary?.firstTs} exById={exById} live={liveNow} />
        )}
        {shown === 'waterfall' && (
          <Waterfall model={wf} onOpenChain={openChain} onPickRow={pickRow} selectedKey={selKey} chainId={chainId} onClose={onCloseChain} />
        )}
        {shown === 'map' && <MapView model={mapModel} filter={filter} onFilter={(f) => { setFilterErr(''); setFilter(f) }} />}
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
