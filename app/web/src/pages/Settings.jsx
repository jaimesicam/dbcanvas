import { useEffect, useState } from 'react'
import { Icon } from '../components/Icons.jsx'
import { Button, Field, Toggle, inputCls, pageTabs, pageTab } from '../components/ui.jsx'
import { Help } from '../components/Tooltip.jsx'
import { HELP } from '../lib/help.js'
import { api } from '../lib/api.js'
import { coreApi } from '../lib/coreApi.js'
import { useSettings } from '../settings/SettingsProvider.jsx'
import { DEFAULT_THEME, THEMES } from '../theme/ThemeProvider.jsx'
import { TERMINAL_MODES, XTERM_DARK } from '../lib/terminalTheme.js'
import { hashPage, hashSection } from '../lib/route.js'
import { Time } from '../lib/time.js'
import { sendHandoff, nudgeHandoff } from '../lib/handoff.js'

// Settings — preferences, saved on the server (not in the browser) as soon as they are
// changed.

// Tooltips are on for everybody who has not said otherwise: DBCanvas asks for a lot of
// decisions before anything deploys, and the bubbles are where most of the answers live.
// The switch is for the other case — somebody who knows this app and would rather the
// "?" beside every label were not there.
//
// What it covers is this app's own explanations (components/Tooltip.jsx), which is where
// every one of them lives. A native `title` on an icon-only button is not one of those:
// it is that control's NAME, the only one it has, so it stays either way and the hint
// below says so rather than letting "Hidden" promise silence it cannot deliver.
export const TOOLTIP_MODES = [
  { id: 'on', label: 'Shown', hint: 'Hover or focus a "?" for what a control is for, what happens if you leave it alone, and when to change it.' },
  { id: 'off', label: 'Hidden', hint: 'No hover explanations, and the "?" buttons go with them. The short hint under a field stays, and so does the browser\'s own label on a button that is only an icon.' },
]

const NODE_LIBRARIES = [
  { id: 'docked', label: 'Docked library', hint: 'Keeps the Infrastructure Library column on the left of the designer, with its search box and recently-used list. The canvas menu keeps working either way.' },
  { id: 'menu', label: 'Canvas menu', hint: 'Right-click the canvas to add a node, and it lands where you clicked. Categories are the first level of the menu.' },
]

// Upload limits are entered in whole units rather than bytes — nobody types
// 4294967296. The server stores and enforces bytes; these are only the display.
const SIZE_UNITS = [
  { id: 'MiB', bytes: 1024 ** 2 },
  { id: 'GiB', bytes: 1024 ** 3 },
  { id: 'TiB', bytes: 1024 ** 4 },
]

// splitSize picks the largest unit the byte count divides into exactly, so a
// value round-trips through the form unchanged instead of drifting.
function splitSize(bytes) {
  for (const u of [...SIZE_UNITS].reverse()) {
    if (bytes >= u.bytes && bytes % u.bytes === 0) return { value: bytes / u.bytes, unit: u.id }
  }
  return { value: Math.max(1, Math.round(bytes / SIZE_UNITS[0].bytes)), unit: 'MiB' }
}

// Row is one setting: a titled card with a hint.
function Row({ title, hint, children }) {
  return (
    <div className="space-y-2 rounded-xl border bg-surface p-4">
      <div>
        <div className="text-sm font-semibold">{title}</div>
        <div className="text-xs text-muted">{hint}</div>
      </div>
      {children}
    </div>
  )
}

// UploadLimit is the ceiling on a file drop onto a node (StackDesigner).
function UploadLimit() {
  const { system, saveSystem } = useSettings()

  const [draft, setDraft] = useState(() => splitSize(system.maxUploadBytes))
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [saved, setSaved] = useState(false)

  // Re-seed once the server's value arrives (the provider starts on a default).
  useEffect(() => { setDraft(splitSize(system.maxUploadBytes)) }, [system.maxUploadBytes])

  const unit = SIZE_UNITS.find((u) => u.id === draft.unit) || SIZE_UNITS[1]
  const bytes = Math.round(draft.value * unit.bytes)
  const dirty = bytes !== system.maxUploadBytes

  const apply = async () => {
    setErr(''); setBusy(true); setSaved(false)
    try {
      await saveSystem({ maxUploadBytes: bytes })
      setSaved(true)
      setTimeout(() => setSaved(false), 2000)
    } catch (e) {
      setErr(e.message)
      setDraft(splitSize(system.maxUploadBytes))
    } finally {
      setBusy(false)
    }
  }

  return (
    <Row
      title="Node file uploads"
      hint="The largest single drop of host files onto a deployed node, in the Stack Designer."
    >
      {/* inputCls carries w-full, so the width has to come from a wrapper —
          setting w-28 on the control itself loses to it in the stylesheet. */}
      <div className="flex flex-wrap items-center gap-2">
        <div className="w-24">
          <input aria-label="Upload size limit"
            type="number" min="1" step="1" disabled={busy}
            className={`${inputCls} disabled:cursor-not-allowed disabled:opacity-55`}
            value={draft.value}
            onChange={(e) => setDraft({ ...draft, value: Math.max(1, Number(e.target.value) || 1) })}
          />
        </div>
        <div className="w-24">
          <select aria-label="Upload size limit unit"
            disabled={busy}
            className={`${inputCls} disabled:cursor-not-allowed disabled:opacity-55`}
            value={draft.unit}
            onChange={(e) => setDraft({ ...draft, unit: e.target.value })}
          >
            {SIZE_UNITS.map((u) => <option key={u.id} value={u.id}>{u.id}</option>)}
          </select>
        </div>
        <Button onClick={apply} disabled={!dirty || busy} why="Nothing has changed.">{busy ? 'Saving…' : 'Save'}</Button>
        {saved && <span className="flex items-center gap-1 text-xs text-success"><Icon.Check size={14} /> Saved</span>}
      </div>
      {err && <div className="rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-xs text-danger">{err}</div>}
      <div className="text-xs text-muted">
        Default 4 GiB. Between 1 MiB and 1 TiB — the upload streams to the node rather than being held in memory, so the practical bound is temporary disk space, not RAM.
      </div>
    </Row>
  )
}

// TokenLifetime is the longest expiry an API token may have. Same shape as UploadLimit.
function TokenLifetime() {
  const { system, saveSystem } = useSettings()

  const [draft, setDraft] = useState(system.maxTokenDays ?? 90)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [saved, setSaved] = useState(false)

  useEffect(() => { setDraft(system.maxTokenDays ?? 90) }, [system.maxTokenDays])

  const dirty = draft !== system.maxTokenDays

  const apply = async () => {
    setErr(''); setBusy(true); setSaved(false)
    try {
      await saveSystem({ maxTokenDays: draft })
      setSaved(true)
      setTimeout(() => setSaved(false), 2000)
    } catch (e) {
      setErr(e.message)
      setDraft(system.maxTokenDays ?? 90)
    } finally {
      setBusy(false)
    }
  }

  return (
    <Row
      title="API token lifetime"
      hint="The longest expiry an API token may have."
    >
      <div className="flex flex-wrap items-center gap-2">
        <div className="w-24">
          <input aria-label="API token lifetime"
            type="number" min="1" max="365" step="1" disabled={busy}
            className={`${inputCls} disabled:cursor-not-allowed disabled:opacity-55`}
            value={draft}
            onChange={(e) => setDraft(Math.min(365, Math.max(1, Number(e.target.value) || 1)))}
          />
        </div>
        <span className="text-sm text-muted">days</span>
        <Help text={HELP.maxTokenDays} />
        <Button onClick={apply} disabled={!dirty || busy} why="Nothing has changed.">{busy ? 'Saving…' : 'Save'}</Button>
        {saved && <span className="flex items-center gap-1 text-xs text-success"><Icon.Check size={14} /> Saved</span>}
      </div>
      {err && <div className="rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-xs text-danger">{err}</div>}
      <div className="text-xs text-muted">
        Default 90 days, between 1 and 365. A request for longer is shortened to this rather than refused, so lowering it never breaks the create form — and it does not shorten tokens that already exist.
      </div>
    </Row>
  )
}

// InternalWrites unlocks the databases the Database Explorer otherwise exposes
// read-only: PMM Server's own PostgreSQL and its Query Analytics ClickHouse.
//
// It is here rather than in the Explorer because of what it is — a decision about the
// whole installation, made once and knowingly — and it is deliberately not the only
// lock: a query tab still has to be armed for writes before one is sent. What the
// setting buys is that "what happens to PMM when its inventory is wrong" becomes a
// scenario you can test at all, without it ever becoming one you reach by accident.
export function InternalWrites() {
  const { system, saveSystem } = useSettings()
  const on = !!system.internalWrites

  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const [armed, setArmed] = useState(false)

  useEffect(() => {
    if (!armed) return undefined
    const t = setTimeout(() => setArmed(false), 4000)
    return () => clearTimeout(t)
  }, [armed])

  const apply = async (next) => {
    setErr(''); setBusy(true)
    try {
      await saveSystem({ internalWrites: next })
    } catch (e) {
      setErr(e.message)
    } finally {
      setBusy(false)
      setArmed(false)
    }
  }

  return (
    <Row
      title="Writes to internal databases"
      hint="Whether the Database Explorer may write to PMM Server's own PostgreSQL and ClickHouse. Off by default."
    >
      <div className="flex flex-wrap items-center gap-2">
        <span className={`inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-xs font-medium ${
          on ? 'bg-danger/15 text-danger' : 'bg-muted/15 text-muted'}`}>
          {on ? <Icon.StatusWarn size={13} /> : <Icon.Check size={13} />}
          {on ? 'Writes allowed' : 'Read only'}
        </span>
        <Help text={HELP.internalWrites} />
        {(on
          ? <Button variant="subtle" onClick={() => apply(false)} disabled={busy}>{busy ? 'Saving…' : 'Make read-only again'}</Button>
          : armed
            ? <Button variant="danger" onClick={() => apply(true)} disabled={busy}>{busy ? 'Saving…' : 'Yes — allow writes'}</Button>
            : <Button variant="outline" onClick={() => setArmed(true)} disabled={busy}>Allow writes…</Button>)}
      </div>
      {err && <div className="rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-xs text-danger">{err}</div>}
      <div className={`text-xs ${on ? 'text-danger' : 'text-muted'}`}>
        {on
          ? 'PMM\u2019s internal databases can be written to from the Database Explorer, once a query tab is armed for it. Modifying PMM internal data may corrupt or break the PMM installation \u2014 which is the point when you are testing that, and a hazard the rest of the time.'
          : 'PMM\u2019s internal PostgreSQL and ClickHouse are exposed for inspection only, and the databases themselves refuse writes on those sessions. Turn this on to test what a broken PMM inventory does; turn it off again afterwards.'}
      </div>
    </Row>
  )
}

// GuestSessions is the switch for shared sessions (app/share.go): whether a live
// session may be shared through a link, and the longest a link may last. Off by
// default — a link admits people who have no account here.
export function GuestSessions() {
  const { system, saveSystem } = useSettings()
  const on = !!system.allowGuestSessions
  const [minutes, setMinutes] = useState(system.maxGuestMinutes ?? 120)
  const [days, setDays] = useState(system.sessionRetentionDays ?? 90)
  const [recDays, setRecDays] = useState(system.recordingRetentionDays ?? 30)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  useEffect(() => { setMinutes(system.maxGuestMinutes ?? 120) }, [system.maxGuestMinutes])
  useEffect(() => { setDays(system.sessionRetentionDays ?? 90) }, [system.sessionRetentionDays])
  useEffect(() => { setRecDays(system.recordingRetentionDays ?? 30) }, [system.recordingRetentionDays])

  const apply = async (patch) => {
    setErr(''); setBusy(true)
    try { await saveSystem(patch) } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  const dirty = Number(minutes) !== system.maxGuestMinutes
  const daysDirty = Number(days) !== system.sessionRetentionDays
  const recDirty = Number(recDays) !== system.recordingRetentionDays

  return (
    <Row
      title="Shared sessions"
      hint="Whether you may share a live session with guests through a link, and how long a link may last. Off by default."
    >
      <div className="flex flex-wrap items-center gap-2">
        <span className={`inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-xs font-medium ${
          on ? 'bg-primary/15 text-primary' : 'bg-muted/15 text-muted'}`}>
          {on ? <Icon.Check size={13} /> : <Icon.Close size={13} />}
          {on ? 'Allowed' : 'Off'}
        </span>
        <Help text={HELP.guestSessions} />
        <Button variant={on ? 'subtle' : 'outline'} onClick={() => apply({ allowGuestSessions: !on })} disabled={busy}>
          {busy ? 'Saving…' : on ? 'Turn off (ends live sessions)' : 'Allow shared sessions'}
        </Button>
      </div>
      <div className="flex flex-wrap items-center gap-2 text-sm">
        <span className="text-muted">Longest link</span>
        <input aria-label="Longest link"
          type="number" min="5" max="120" step="5" disabled={busy}
          value={minutes} onChange={(e) => setMinutes(e.target.value)}
          className="w-20 rounded-lg border bg-bg px-2 py-1 text-sm"
        />
        <span className="text-muted">minutes (5 to 120)</span>
        <Button size="sm" onClick={() => apply({ maxGuestMinutes: Number(minutes) })} disabled={busy || !dirty} why="Nothing has changed.">Save</Button>
      </div>
      <div className="flex flex-wrap items-center gap-2 text-sm">
        <span className="text-muted">Keep ended sessions</span>
        <input aria-label="Keep ended sessions"
          type="number" min="0" max="3650" step="1" disabled={busy}
          value={days} onChange={(e) => setDays(e.target.value)}
          className="w-20 rounded-lg border bg-bg px-2 py-1 text-sm"
        />
        <span className="text-muted">days (0 keeps them)</span>
        <Help text={HELP.sessionRetention} />
        <Button size="sm" onClick={() => apply({ sessionRetentionDays: Math.max(0, Math.round(Number(days) || 0)) })} disabled={busy || !daysDirty} why="Nothing has changed.">Save</Button>
      </div>
      <div className="flex flex-wrap items-center gap-2 text-sm">
        <span className="text-muted">Purge recordings after</span>
        <input aria-label="Purge recordings after"
          type="number" min="1" max="3650" step="1" disabled={busy}
          value={recDays} onChange={(e) => setRecDays(e.target.value)}
          className="w-20 rounded-lg border bg-bg px-2 py-1 text-sm"
        />
        <span className="text-muted">days</span>
        <Help text={HELP.recordingRetention} />
        <Button size="sm" onClick={() => apply({ recordingRetentionDays: Math.max(1, Math.round(Number(recDays) || 30)) })} disabled={busy || !recDirty} why="Nothing has changed.">Save</Button>
      </div>
      {err && <div className="rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-xs text-danger">{err}</div>}
      <div className="text-xs text-muted">
        {system.publicUrl
          ? <>Links are built on <span className="font-mono text-fg">{system.publicUrl}</span> (publicUrl in ~/.dbcanvas/config.yaml).</>
          : 'Links use the address your browser is on. DBCanvas listens on this machine only: to share with colleagues, put a reverse proxy or a tunnel in front of it and set publicUrl in ~/.dbcanvas/config.yaml to that address.'}
      </div>
    </Row>
  )
}

// LiveWatch is how often the server samples every deployed stack for its history, timeline and
// alerts (app/livewatch.go). Each pass execs into every database node.
export function LiveWatch() {
  const { system, saveSystem } = useSettings()
  const [sec, setSec] = useState(system.liveWatchSeconds ?? 30)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  useEffect(() => { setSec(system.liveWatchSeconds ?? 30) }, [system.liveWatchSeconds])
  const apply = async (v) => {
    setErr(''); setBusy(true)
    try { await saveSystem({ liveWatchSeconds: v }) } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  const on = (system.liveWatchSeconds ?? 30) > 0
  return (
    <Row
      title="Stack history and alerts"
      hint="How often the server samples every deployed stack: the trend lines of the last day, the timeline of role changes and failovers, and the alerts in the notification bell. Off means none of these are recorded."
    >
      <div className="flex flex-wrap items-center gap-2 text-sm">
        <span className={`inline-flex items-center gap-1.5 rounded-full px-2.5 py-1 text-xs font-medium ${on ? 'bg-primary/15 text-primary' : 'bg-muted/15 text-muted'}`}>
          {on ? `Every ${system.liveWatchSeconds}s` : 'Off'}
        </span>
        <span className="text-muted">Sample every</span>
        <input aria-label="Sample every" type="number" min="0" max="600" step="5" disabled={busy}
          value={sec} onChange={(e) => setSec(e.target.value)}
          className="w-20 rounded-lg border bg-bg px-2 py-1 text-sm" />
        <span className="text-muted">seconds (15 to 600; 0 switches it off)</span>
        <Button variant="primary" onClick={() => apply(Math.max(0, Math.round(Number(sec) || 0)))}
          disabled={busy || Number(sec) === system.liveWatchSeconds} why="Nothing has changed.">Save</Button>
      </div>
      {err && <div className="rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-xs text-danger">{err}</div>}
    </Row>
  )
}



// CoreMemory is the memory of the analysis clients that read core dumps (app/corememory.go).
// `initial` is what GET /api/gdb/memory answers, for the render checks.
export function CoreMemory({ initial }) {
  const { system, saveSystem } = useSettings()
  const stored = system.coreClientMemoryGB ?? 0
  const [info, setInfo] = useState(initial ?? null)
  const [own, setOwn] = useState(stored > 0)
  const [gb, setGB] = useState(stored || 12)
  const [busy, setBusy] = useState(false)
  const [err, setErr] = useState('')
  const load = () => coreApi().memory().then(setInfo).catch(() => { /* the row works without it */ })
  useEffect(() => { if (!initial) load() }, []) // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(() => { setOwn(stored > 0); if (stored > 0) setGB(stored) }, [stored])
  const want = own ? Math.max(0, Math.round(Number(gb) || 0)) : 0
  const max = info?.maxGB || 0
  const apply = async () => {
    setErr(''); setBusy(true)
    try { await saveSystem({ coreClientMemoryGB: want }); if (!initial) await load() } catch (e) { setErr(e.message) } finally { setBusy(false) }
  }
  const env = info?.envGB || 0
  const auto = info?.auto
  return (
    <Row
      title="Memory for core dump analysis"
      hint="The most memory each analysis client may use. gdb with a large MySQL core open, and the readers beside it, can need more than 8 GB; when it runs out, the gdb session ends."
    >
      {env > 0 ? (
        <div className="text-sm">
          <span className="font-medium">{env} GB</span>
          <span className="text-muted"> from <span className="font-mono text-xs">CORE_CLIENT_MEMORY_GB</span>, which is used instead of this setting. Remove it from the environment or config.yaml to choose here.</span>
        </div>
      ) : (
        <div className="flex flex-wrap items-center gap-2 text-sm">
          <select aria-label="Memory for core dump analysis" disabled={busy} value={own ? 'own' : 'auto'}
            onChange={(e) => setOwn(e.target.value === 'own')}
            className="rounded-lg border bg-bg px-2 py-1 text-sm">
            <option value="auto">Automatic</option>
            <option value="own">Own limit</option>
          </select>
          {own && <>
            <input aria-label="Gigabytes for each analysis client" type="number" min="2" max={max ? Math.floor(max) : 1024} step="1" disabled={busy}
              value={gb} onChange={(e) => setGB(e.target.value)}
              className="w-20 rounded-lg border bg-bg px-2 py-1 text-sm" />
            <span className="text-muted">GB for each client</span>
          </>}
          <Button variant="primary" onClick={apply} disabled={busy || want === stored || (own && want < 2)}
            why={own && want < 2 ? 'At least 2 GB.' : 'Nothing has changed.'}>{busy ? 'Saving…' : 'Save'}</Button>
        </div>
      )}
      {err && <div className="rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-xs text-danger">{err}</div>}
      {!env && own && max > 0 && want > max && (
        <div className="text-xs text-warning">Docker has {info.hostGB} GB, so a client gets at most {max} GB.</div>
      )}
      {!env && own && want >= 2 && want < (info?.lowGB || 6) && (
        <div className="text-xs text-warning">Below {info?.lowGB || 6} GB, gdb may be stopped while it reads a MySQL or PXC core.</div>
      )}
      <div className="text-xs text-muted">
        {info?.hostGB > 0 && <>Docker has {info.hostGB} GB; a client gets at most {max} GB. </>}
        {!env && auto && <>Automatic gives {auto.mysql} GB for MySQL and PXC, {auto.mongodb} GB for MongoDB and {auto.other} GB for the others. </>}
        {!env && 'More memory reaches existing clients at once, less when nothing runs on them.'}
        {info?.waiting > 0 && ` ${info.waiting} ${info.waiting === 1 ? 'client waits' : 'clients wait'} to be lowered.`}
      </div>
    </Row>
  )
}

// TooltipOptions is the Tooltips row. Exported for the render checks: the page itself
// needs an authenticated session to render, so a row worth a
// render check has to be reachable without one.
export function TooltipOptions({ value, onPick }) {
  return (
    <Row title="Tooltips" hint="The hover explanations on labels, fields and menu rows, across the whole app.">
      <div className="grid gap-2 sm:grid-cols-2">
        {TOOLTIP_MODES.map((m) => {
          const on = value === m.id
          return (
            <button key={m.id} onClick={() => onPick(m.id)}
              className={`flex items-start gap-2.5 rounded-lg border p-3 text-left transition ${on ? 'border-primary bg-primary/10' : 'hover:bg-surface2'}`}>
              <span className={`mt-0.5 ${on ? 'text-primary' : 'text-muted'}`}>
                <Icon.Help size={16} />
              </span>
              <span className="min-w-0">
                <span className="flex items-center gap-1.5 text-sm font-medium">
                  {m.label}
                  {m.id === 'on' && <span className="text-[10px] font-normal text-muted">(default)</span>}
                  {on && <Icon.Check size={14} />}
                </span>
                <span className="block text-xs text-muted">{m.hint}</span>
              </span>
            </button>
          )
        })}
      </div>
    </Row>
  )
}

// Keeping Scratchboard boards is allowed by default (app/scratchboard.go); a board is still
// temporary until it is pinned. Switching it off deletes every board the account kept, so that
// choice takes a second click.
export const SCRATCHBOARD_MODES = [
  { id: 'on', label: 'Allow keeping boards', hint: 'Pin a board on the Scratchboard to keep it: it is saved to your account, encrypted, in the DBCanvas database. Unpinned boards stay temporary.' },
  { id: 'off', label: 'Temporary only', hint: 'Every board lives in this browser tab and is gone when it reloads. Nothing is sent to the server.' },
]

// ScratchboardOptions is the Scratchboard row, exported for the render checks.
export function ScratchboardOptions({ value, onPick }) {
  const [armed, setArmed] = useState(false)
  useEffect(() => {
    if (!armed) return
    const t = setTimeout(() => setArmed(false), 4000)
    return () => clearTimeout(t)
  }, [armed])
  const pick = (id) => {
    if (id === value) return
    if (id === 'off' && !armed) { setArmed(true); return }
    setArmed(false)
    onPick(id)
  }
  return (
    <Row title="Scratchboard" hint="Whether Scratchboard boards can be kept across reloads.">
      <div className="grid gap-2 sm:grid-cols-2">
        {SCRATCHBOARD_MODES.map((m) => {
          const on = value === m.id
          const confirm = armed && m.id === 'off'
          return (
            <button key={m.id} onClick={() => pick(m.id)} aria-pressed={on}
              className={`flex items-start gap-2.5 rounded-lg border p-3 text-left transition ${confirm ? 'border-danger bg-danger/10' : on ? 'border-primary bg-primary/10' : 'hover:bg-surface2'}`}>
              <span className={`mt-0.5 ${on ? 'text-primary' : 'text-muted'}`}>
                {m.id === 'on' ? <Icon.Pin size={16} /> : <Icon.Pencil size={16} />}
              </span>
              <span className="min-w-0">
                <span className="flex items-center gap-1.5 text-sm font-medium">
                  {m.label}
                  {m.id === 'on' && <span className="text-[10px] font-normal text-muted">(default)</span>}
                  {on && <Icon.Check size={14} />}
                </span>
                <span className={`block text-xs ${confirm ? 'text-danger' : 'text-muted'}`}>
                  {confirm ? 'Click again to switch it off and delete every board you kept. This cannot be undone.' : m.hint}
                </span>
              </span>
            </button>
          )
        })}
      </div>
    </Row>
  )
}

// ---------------------------------------------------------------- the audit log

// AUDIT_ACTIONS: an entry's action in words (app/corereaders_secrets.go writes them).
export const AUDIT_ACTIONS = {
  'core.reveal': 'Revealed a masked value',
}

// auditDetail reads a Reveal's detail, "reader mysql.threadmap, field s1 (statement: IDENTIFIED
// BY)", as { reader, field, label }; anything else stays text.
export function auditDetail(detail) {
  const m = /^reader (\S+), field (\S+?)(?: \((.*)\))?$/.exec(String(detail || ''))
  return m ? { reader: m[1], field: m[2], label: m[3] || '' } : { text: String(detail || '') }
}

// auditCore: a core's id (<stackId>~<nodeId>~<core file>) as what the page names.
export function auditCore(id) {
  const [st, node, ...rest] = String(id || '').split('~')
  return rest.length ? { stack: st, node, core: rest.join('~') } : null
}

// openAuditCore opens the core on the Core dump page, at the reader the value was in.
function openAuditCore(target, reader) {
  if (reader) sendHandoff('dbcanvas.openCoreAt', JSON.stringify({ kind: 'core', core: target, reader }))
  else sendHandoff('dbcanvas.openCore', target)
  location.hash = 'diagnose/core-dump'
  nudgeHandoff()
}

// AuditLogTable is one page of entries, newest first. Exported for the render checks.
export function AuditLogTable({ entries }) {
  if (!entries?.length) {
    return <p className="text-xs text-muted">Nothing has been written to the audit log yet. A Reveal of a masked value in a core dump is.</p>
  }
  return (
    <div className="overflow-x-auto">
      <table className="w-full border-collapse text-xs">
        <caption className="sr-only">The audit log, newest first</caption>
        <thead>
          <tr className="border-b text-left text-[11px] text-muted">
            <th scope="col" className="px-2 py-1.5 font-medium">When</th>
            <th scope="col" className="px-2 py-1.5 font-medium">Who</th>
            <th scope="col" className="px-2 py-1.5 font-medium">What</th>
            <th scope="col" className="px-2 py-1.5 font-medium">Core</th>
            <th scope="col" className="px-2 py-1.5 font-medium">Reader and field</th>
          </tr>
        </thead>
        <tbody>
          {entries.map((e) => {
            const d = auditDetail(e.detail)
            const c = e.action?.startsWith('core.') ? auditCore(e.target) : null
            return (
              <tr key={e.id} className="border-b align-top last:border-0">
                <td className="whitespace-nowrap px-2 py-1.5"><Time at={e.at} /></td>
                <td className="px-2 py-1.5 text-fg">{e.who}</td>
                <td className="px-2 py-1.5 text-fg" title={e.action}>{AUDIT_ACTIONS[e.action] || e.action}</td>
                <td className="px-2 py-1.5">
                  {c ? (
                    <button type="button" onClick={() => openAuditCore(e.target, d.reader)}
                      title="Open this core on the Core dump page"
                      className="text-left font-mono text-fg underline decoration-dotted underline-offset-2 hover:text-primary focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-primary/40">
                      {c.core}
                    </button>
                  ) : <span className="font-mono">{e.target}</span>}
                  {c && <span className="block text-[11px] text-muted">{`${c.node}, stack ${c.stack}`}</span>}
                </td>
                <td className="px-2 py-1.5">
                  {d.reader ? (
                    <>
                      <span className="font-mono text-fg">{d.reader}</span>
                      <span className="text-muted">{', field '}</span>
                      <span className="font-mono text-fg">{d.field}</span>
                      {d.label && <span className="block text-[11px] text-muted">{d.label}</span>}
                    </>
                  ) : <span className="text-muted">{d.text}</span>}
                </td>
              </tr>
            )
          })}
        </tbody>
      </table>
    </div>
  )
}

const AUDIT_PAGE = 50

// AuditLog is the Administration tab's audit log: who revealed what, a page at a time. Admin
// only on the server; a guest never sees Settings, and a refusal says so here.
export function AuditLog({ load = api.audit }) {
  const [pages, setPages] = useState([]) // the before of each page shown so far: [0, next, …]
  const [data, setData] = useState(null)
  const [err, setErr] = useState('')
  const [busy, setBusy] = useState(false)
  const before = pages[pages.length - 1] || 0
  const fetchPage = (b) => {
    setBusy(true); setErr('')
    return load({ limit: AUDIT_PAGE, before: b })
      .then((r) => setData({ entries: r?.entries || [], next: r?.next || 0 }))
      .catch((e) => setErr(e.status === 403 || e.status === 401 ? 'admins only' : e.message))
      .finally(() => setBusy(false))
  }
  useEffect(() => { fetchPage(before) }, [before]) // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <Row title="Audit log"
      hint="What must be answerable for later, newest first: today every Reveal of a masked value in a core dump — who, when, which core, reader and field. Never the value itself.">
      <div className="flex flex-wrap items-center gap-2">
        <Button size="sm" variant="outline" onClick={() => fetchPage(before)} disabled={busy}>{busy ? 'Loading…' : 'Refresh'}</Button>
        {pages.length > 0 && <Button size="sm" variant="ghost" onClick={() => setPages([])} disabled={busy}>Newest</Button>}
        {pages.length > 0 && <Button size="sm" variant="ghost" onClick={() => setPages((p) => p.slice(0, -1))} disabled={busy}>Newer</Button>}
        {data?.next > 0 && <Button size="sm" variant="ghost" onClick={() => setPages((p) => [...p, data.next])} disabled={busy}>Older</Button>}
        {pages.length > 0 && <span className="text-xs text-muted">{`Page ${pages.length + 1}`}</span>}
      </div>
      {err === 'admins only'
        ? <p className="text-xs text-muted">The audit log is for admins only.</p>
        : err ? <div className="rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-xs text-danger">{err}</div>
          : data ? <AuditLogTable entries={data.entries} /> : <p className="text-xs text-muted" role="status">Reading the audit log…</p>}
    </Row>
  )
}

// SectionHead names a group of settings inside a tab.
function SectionHead({ title, hint }) {
  return (
    <div className="pt-2">
      <h2 className="text-base font-semibold">{title}</h2>
      {hint && <p className="text-xs text-muted">{hint}</p>}
    </div>
  )
}

export default function Settings() {
  const { settings, save, loaded } = useSettings()
  const [err, setErr] = useState('')
  // Two tabs: Preferences are this account's own (how DBCanvas looks and how you work in it);
  // Administration is what the installation allows and who can get in. The URL names the tab
  // (#settings/administration), so a link opens it; with none, the tab last used in this
  // browser. The four older tab names still open the tab their settings moved to.
  const tabs = [
    ['preferences', 'Preferences'],
    ['administration', 'Administration'],
  ]
  const OLD = { appearance: 'preferences', workspace: 'preferences', access: 'administration', system: 'administration' }
  const tabOf = (id) => (tabs.some(([t]) => t === id) ? id : OLD[id] || null)
  const known = (id) => !!tabOf(id)
  const [tab, setTab] = useState(() => {
    if (hashPage() === 'settings' && known(hashSection())) return tabOf(hashSection())
    try {
      const v = localStorage.getItem('dbcanvas.settingsTab')
      if (known(v)) return tabOf(v)
    } catch { /* not kept */ }
    return 'preferences'
  })
  const pickTab = (id) => {
    setTab(id)
    try { localStorage.setItem('dbcanvas.settingsTab', id) } catch { /* not kept */ }
    // replaceState, not location.hash: it fires no hashchange, so the shell does not treat it
    // as navigation, and the back button is not filled with tab clicks.
    if (hashPage() === 'settings') history.replaceState(null, '', `#settings/${id}`)
  }
  // A link to another tab while Settings is already open.
  useEffect(() => {
    const onHash = () => {
      if (hashPage() === 'settings' && known(hashSection())) setTab(tabOf(hashSection()))
    }
    addEventListener('hashchange', onHash)
    return () => removeEventListener('hashchange', onHash)
  }, [])
  const two = 'grid items-start gap-4 lg:grid-cols-2'
  // set saves one of this account's preferences, and shows why when it cannot.
  const set = async (patch) => {
    setErr('')
    try { await save(patch) } catch (e) { setErr(e.message) }
  }

  return (
    <div className="max-w-6xl space-y-4">
      {err && <div className="rounded-lg border border-danger/30 bg-danger/15 px-3 py-2 text-xs text-danger">{err}</div>}
      {!loaded && <div className="text-xs text-muted">Loading your settings…</div>}

      <div className={pageTabs} role="tablist" aria-label="Settings">
        {tabs.map(([id, text]) => (
          <button key={id} type="button" role="tab" aria-selected={tab === id} onClick={() => pickTab(id)}
            className={pageTab(tab === id)}>
            {text}
          </button>
        ))}
      </div>

      {tab === 'preferences' && (
        <>
        <SectionHead title="Appearance" hint="How DBCanvas looks for you, on any browser you sign in from." />
        <div className={two}>
          <div className="space-y-4">
            <Row title="Theme" hint="Canvas, light or dark. System follows your computer's setting. Applied now and whenever you sign in, on any browser.">
              <div className="grid gap-2 sm:grid-cols-3">
                {THEMES.map((t) => {
                  const on = settings.theme === t.id
                  return (
                    <button key={t.id} onClick={() => set({ theme: t.id })} aria-pressed={on}
                      className={`flex items-center gap-2 rounded-lg border p-2.5 text-left transition ${on ? 'border-primary bg-primary/10' : 'hover:bg-surface2'}`}>
                      <span className="h-5 w-5 shrink-0 rounded-full border" style={{ background: t.swatch }} />
                      <span className="flex-1 truncate text-sm font-medium">{t.label}{t.id === DEFAULT_THEME && <span className="ml-1.5 text-[10px] font-normal text-muted">(default)</span>}</span>
                      {on && <Icon.Check size={16} />}
                    </button>
                  )
                })}
              </div>
            </Row>
            <Row title="Terminal" hint="The colours of node consoles. By default they follow the theme above.">
              <div role="group" aria-label="Terminal" className="grid gap-2 sm:grid-cols-2">
                {TERMINAL_MODES.map((m) => {
                  const on = (settings.terminalTheme || 'follow') === m.id
                  return (
                    <button key={m.id} type="button" aria-pressed={on} onClick={() => set({ terminalTheme: m.id })}
                      className={`flex items-start gap-2 rounded-lg border p-2.5 text-left transition ${on ? 'border-primary bg-primary/10' : 'hover:bg-surface2'}`}>
                      <span className="mt-0.5 shrink-0 rounded px-1 font-mono text-[11px]" aria-hidden="true"
                        style={m.id === 'dark' ? { background: XTERM_DARK.background, color: XTERM_DARK.green } : { background: 'var(--surface2)', color: 'var(--success)' }}>&gt;_</span>
                      <span className="min-w-0 flex-1">
                        <span className="flex items-center gap-1.5 text-sm font-medium">
                          {m.label}
                          {m.id === 'follow' && <span className="text-[10px] font-normal text-muted">(default)</span>}
                        </span>
                        <span className="block text-xs text-muted">{m.hint}</span>
                      </span>
                      {on && <Icon.Check size={16} />}
                    </button>
                  )
                })}
              </div>
            </Row>
            <TooltipOptions value={settings.tooltips || 'on'} onPick={(id) => set({ tooltips: id })} />
            <Row title="Times" hint="The zone every time in DBCanvas is shown in. Hover a time to see it in the other one.">
              <div role="group" aria-label="Times" className="grid gap-2 sm:grid-cols-2">
                {[['local', 'Local time', 'This computer\'s time zone (default)'], ['utc', 'UTC', 'Coordinated Universal Time, marked UTC']].map(([id, label, hint]) => {
                  const on = (settings.timeZone || 'local') === id
                  return (
                    <button key={id} type="button" aria-pressed={on} onClick={() => set({ timeZone: id })}
                      className={`flex items-start gap-2 rounded-lg border p-2.5 text-left transition ${on ? 'border-primary bg-primary/10' : 'hover:bg-surface2'}`}>
                      <span className="min-w-0 flex-1">
                        <span className="block text-sm font-medium">{label}</span>
                        <span className="block text-xs text-muted">{hint}</span>
                      </span>
                      {on && <Icon.Check size={16} />}
                    </button>
                  )
                })}
              </div>
            </Row>
          </div>
        </div>

        <SectionHead title="Workspace" hint="How the canvas and the Scratchboard work for you." />
        <div className={two}>
          <div className="space-y-4">
          <Row title="Adding nodes" hint="How the Stack Designer offers the Infrastructure Library.">
            <div className="grid gap-2 sm:grid-cols-2">
              {NODE_LIBRARIES.map((m) => {
                const on = (settings.nodeLibrary || 'docked') === m.id
                return (
                  <button key={m.id} onClick={() => set({ nodeLibrary: m.id })}
                    className={`flex items-start gap-2.5 rounded-lg border p-3 text-left transition ${on ? 'border-primary bg-primary/10' : 'hover:bg-surface2'}`}>
                    <span className={`mt-0.5 ${on ? 'text-primary' : 'text-muted'}`}>
                      <Icon.Grid size={16} />
                    </span>
                    <span className="min-w-0">
                      <span className="flex items-center gap-1.5 text-sm font-medium">
                        {m.label}
                        {m.id === 'docked' && <span className="text-[10px] font-normal text-muted">(default)</span>}
                        {on && <Icon.Check size={14} />}
                      </span>
                      <span className="block text-xs text-muted">{m.hint}</span>
                    </span>
                  </button>
                )
              })}
            </div>
          </Row>

          </div>
          <div className="space-y-4">

          <ScratchboardOptions value={settings.scratchboard || 'on'} onPick={(id) => set({ scratchboard: id })} />
          </div>
        </div>
        </>
      )}

      {tab === 'administration' && (
        <>
        <SectionHead title="Access & security" hint="Who can get in, and for how long." />
        <div className={two}>
          <div className="space-y-4">
            <GuestSessions />
          </div>
          <div className="space-y-4">
            <TokenLifetime />
          </div>
        </div>

        <SectionHead title="System" hint="What this installation allows, and how long it keeps things." />
        <div className={two}>
          <div className="space-y-4">
            <UploadLimit />
            <InternalWrites />
          </div>
          <div className="space-y-4">
            <LiveWatch />
            <CoreMemory />
          </div>
        </div>

        <SectionHead title="Audit log" hint="Who did what that must be answerable for later." />
        <AuditLog />
        </>
      )}
    </div>
  )
}
