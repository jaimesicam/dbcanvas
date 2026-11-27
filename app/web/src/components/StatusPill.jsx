import { Icon } from './Icons.jsx'

// StatusPill — how DBCanvas says what state something is in: a stack, a node, a deployment, a
// benchmark run, an alert. One vocabulary everywhere — the canvas, tables, notifications, Health —
// so "warning" looks the same wherever it appears.
//
// Never colour alone: every pill carries an icon for its tone and the word, so it reads in
// greyscale and to a colour-blind reader. The tones are the theme's status palette.

const TONE = {
  success: { cls: 'bg-success/15 text-success', icon: Icon.StatusOk },
  warning: { cls: 'bg-warning/15 text-warning', icon: Icon.StatusWarn },
  danger: { cls: 'bg-danger/15 text-danger', icon: Icon.StatusCrit },
  info: { cls: 'bg-info/15 text-info', icon: Icon.StatusInfo },
  progress: { cls: 'bg-info/15 text-info', icon: null }, // a spinner instead of an icon
  primary: { cls: 'bg-primary/15 text-primary', icon: null },
  muted: { cls: 'bg-muted/15 text-muted', icon: null },
}
export const STATUS_TONES = Object.keys(TONE)

// StatusPill draws one. tone is one of STATUS_TONES; label is the word. A muted or primary pill
// has no icon of its own — it is not a verdict — but a dot shaped by its tone.
export function StatusPill({ tone = 'muted', label, title, className = '' }) {
  const t = TONE[tone] || TONE.muted
  const Ico = t.icon
  return (
    <span title={title} className={`inline-flex items-center gap-1 rounded-full px-[7px] py-px text-[10.5px] font-medium ${t.cls} ${className}`}>
      {tone === 'progress'
        ? <span aria-hidden="true" className="h-2 w-2 animate-spin rounded-full border border-current border-t-transparent" />
        : Ico ? <Ico size={11} aria-hidden="true" /> : <span aria-hidden="true" className="h-1.5 w-1.5 rounded-full bg-current" />}
      {label}
    </span>
  )
}

// The states DBCanvas has, as pills. deployState is a node's deployment record
// (app/store.go); runState a benchmark or generator run; severity a notification or alert.
const DEPLOY = { pending: ['muted', 'Pending'], provisioning: ['progress', 'Provisioning'], running: ['success', 'Running'], stopped: ['muted', 'Stopped'], error: ['danger', 'Failed'] }
const RUN = { running: ['progress', 'Running'], preparing: ['progress', 'Preparing'], loading: ['progress', 'Loading'], warmup: ['progress', 'Warming up'], done: ['success', 'Done'], error: ['danger', 'Failed'], stopped: ['warning', 'Stopped'], canceled: ['warning', 'Canceled'] }
const SEVERITY = { success: ['success', 'OK'], info: ['info', 'Info'], warning: ['warning', 'Warning'], error: ['danger', 'Error'] }

const pick = (map, key) => {
  const v = map[key]
  return v ? { tone: v[0], label: v[1] } : { tone: 'muted', label: key ? String(key)[0].toUpperCase() + String(key).slice(1) : 'Unknown' }
}
export const deployStatus = (state) => pick(DEPLOY, state)
export const runStatus = (status) => pick(RUN, status)
export const severityStatus = (sev) => pick(SEVERITY, sev)
