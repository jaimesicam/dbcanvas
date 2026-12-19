import { useState } from 'react'
import { Badge } from '../ui.jsx'
import { pktApi, pktBytesFmt } from '../../lib/pktApi.js'
import { pktClockText, pktTapStateTone } from '../../lib/pktTaps.js'

// TapLines is one line per tap of a path capture (9.8 of the spec, Starting, Capturing and
// Reading): its state, what tcpdump has written and counted on the node, and drops. While
// a capture runs these are the only live numbers there are, because tcpdump reports its
// packet count when it exits; the bytes grow as it writes blocks. Each tap's command line
// is shown once it has started, so what ran on every node is on the page.
export function TapLines({ cap }) {
  const taps = cap?.taps || []
  if (taps.length < 2) return null
  return (
    <ul aria-label="Taps" className="mt-3 space-y-1.5">
      {taps.map((t) => (
        <li key={t.id} className="rounded-lg border bg-bg px-3 py-1.5 text-xs">
          <div className="flex flex-wrap items-center gap-2">
            <span className="font-mono text-muted">{t.id}</span>
            <span className="font-medium">{t.label}</span>
            <Badge tone={pktTapStateTone(t.state)}>{t.state}</Badge>
            {t.iface && <span className="text-muted">iface <span className="font-mono text-fg">{t.iface}</span></span>}
            <span className="text-muted tabular-nums">
              {t.bytes > 0 ? pktBytesFmt(t.bytes) : t.state === 'capturing' ? 'nothing written yet' : '0 B'}
            </span>
            {t.nodePackets > 0 && <span className="text-muted tabular-nums">{t.nodePackets.toLocaleString()} packets on node</span>}
            {t.state === 'ready' && <span className="text-muted tabular-nums">{(t.packets || 0).toLocaleString()} decoded</span>}
            {t.kernelDropped > 0 && <span className="text-warning">{t.kernelDropped} dropped by kernel</span>}
            {t.sizeCapped && <span className="text-warning">reached its share of the size limit</span>}
            {t.error && <span className="text-danger">{t.error}</span>}
          </div>
          {t.command && (
            <pre className="mt-1 overflow-x-auto rounded-md bg-surface2 px-2 py-1 font-mono text-[11px] text-muted">{t.command}</pre>
          )}
        </li>
      ))}
    </ul>
  )
}

// TapsLine is the Taps summary of a ready capture of several taps: each tap's packets and
// how its clock was put on the capture's. A tap with nothing in it, or whose clock could
// not be aligned, is said in warning colour, because every time between it and another
// tap depends on it.
export function TapsLine({ cap }) {
  const taps = cap?.taps || []
  if (taps.length < 2) return null
  return (
    <div className="mt-3 flex flex-wrap items-center gap-1.5 text-[11px]">
      <span className="text-xs text-muted">Taps:</span>
      {taps.map((t) => {
        const off = t.state === 'skipped' || t.state === 'error'
        const warn = off || !t.packets || t.clock?.how === 'none'
        return (
          <span key={t.id} className={`rounded-md border px-2 py-0.5 ${warn ? 'border-warning/40 bg-warning/10' : 'bg-bg'}`}
            title={t.command || undefined}>
            <span className="font-mono text-muted">{t.id}</span>{' '}
            <span className="font-medium">{t.label}</span>
            {' · '}
            {off
              ? <span className="text-warning">{t.state}{t.error ? `: ${t.error}` : ''}</span>
              : (
                <>
                  <span className={t.packets ? '' : 'text-warning'}>{(t.packets || 0).toLocaleString()} packets</span>
                  {' · '}
                  <span className={t.clock?.how === 'none' ? 'text-warning' : 'text-muted'}>{pktClockText(t.clock)}</span>
                </>
              )}
          </span>
        )
      })}
    </div>
  )
}

// TapDownloads is the download link of a capture: one .pcap as always for a capture of
// one tap, and a menu with a file per tap for several, because each tap is its own
// recording on its own clock and Wireshark reads them as such.
export function TapDownloads({ cap }) {
  const [open, setOpen] = useState(false)
  const taps = (cap?.taps || []).filter((t) => t.state === 'ready')
  if ((cap?.taps?.length || 0) < 2) {
    return (
      <a className="text-xs underline text-muted hover:text-fg" href={pktApi.downloadURL(cap.id)}>
        download .pcap
      </a>
    )
  }
  const menuId = `pkt-dl-${cap.id}`
  return (
    <div className="relative" onKeyDown={(e) => { if (e.key === 'Escape') setOpen(false) }}>
      <button type="button" className="text-xs underline text-muted hover:text-fg"
        aria-haspopup="true" aria-expanded={open} aria-controls={menuId}
        onClick={() => setOpen((v) => !v)}>
        download .pcap per tap ▾
      </button>
      {open && (
        <ul id={menuId} aria-label="Download one tap's capture"
          className="absolute left-0 z-20 mt-1 min-w-56 rounded-lg border bg-surface p-1 text-xs shadow-lg">
          {taps.length === 0 && <li className="px-2 py-1 text-muted">No tap has a file.</li>}
          {taps.map((t) => (
            <li key={t.id}>
              <a className="flex items-center gap-2 rounded-md px-2 py-1 hover:bg-surface2"
                href={pktApi.downloadURL(cap.id, t.id)} onClick={() => setOpen(false)}>
                <span className="font-mono text-muted">{t.id}</span>
                <span className="font-medium">{t.label}</span>
                <span className="ml-auto text-muted">{(t.packets || 0).toLocaleString()} packets</span>
              </a>
            </li>
          ))}
        </ul>
      )}
    </div>
  )
}
