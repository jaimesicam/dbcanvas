// opsBackups.js: the Backups tab's words and choices, away from the drawing. The shapes are
// app/opsbackup*.go's: opsBackupView, opsBackupSchedule, opsSlot, opsBackupRun.

export const STATES = {
  succeeded: ['good', 'Succeeded'], failed: ['bad', 'Failed'], missed: ['bad', 'Did not run'], running: ['change', 'Not over yet'], unknown: ['none', 'Not known'], none: ['none', 'Nothing was due'],
}
export const stateWord = (s) => (STATES[s] || STATES.unknown)[1]
export const stateTone = (s) => (STATES[s] || STATES.unknown)[0]

// runWord is a run's state, with the operator's own word where that says more.
export function runWord(r) {
  if (r.state === 'running' && r.said && !/^(running|active)$/i.test(r.said)) return r.said
  if (r.state === 'running') return r.said ? 'Running' : 'Not started'
  return stateWord(r.state)
}

const count = (n, one, many = one) => (n > 0 ? `${n} ${n === 1 ? one : many}` : '')
export const countText = (n) => [count(n.ok, 'succeeded'), count(n.failed, 'failed'), count(n.missed, 'did not run'), count(n.running, 'not over yet'), count(n.unknown, 'not known')].filter(Boolean).join(', ')

const MON = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']
export const dayText = (day) => { const [y, m, d] = day.split('-'); return `${+d} ${MON[m - 1]} ${y}` }
export const dayLabel = (d) => `${dayText(d.day)}: ${d.state === 'none' ? 'nothing was due' : countText(d.n)}`

// months groups the days of a strip for the line above it: [{ label, n }].
export function months(days) {
  const out = []
  for (const d of days) {
    const [y, m] = d.day.split('-')
    const key = `${y}-${m}`
    if (out.at(-1)?.key === key) out.at(-1).n++
    else out.push({ key, label: `${MON[m - 1]}${out.length === 0 || m === '01' ? ` ${y}` : ''}`, n: 1 })
  }
  return out
}

// firstDay is the day a strip opens on: the last one that went wrong, else none.
export const lastWrong = (days) => days.findLast((d) => d.state === 'failed' || d.state === 'missed')?.day || ''

export const RUN_FILTERS = [['all', 'All'], ['wrong', 'Failed or did not run'], ['failed', 'Failed'], ['missed', 'Did not run'], ['succeeded', 'Succeeded'], ['running', 'Not over yet'], ['unknown', 'Not known']]
export function pickRuns(runs, { state = 'all', schedule = '' } = {}) {
  return runs.filter((r) => (state === 'all' || r.state === state || (state === 'wrong' && (r.state === 'failed' || r.state === 'missed')))
    && (!schedule || (schedule === '-' ? !r.schedule : r.schedule === schedule)))
}

export const runAt = (r) => r.start || r.due || 0

// lasted is how long a run took: "2 min 5 s".
export function lasted(r) {
  if (!r.start || !r.end || r.end < r.start) return ''
  const s = Math.round((r.end - r.start) / 1000)
  if (s < 60) return `${s} s`
  const m = Math.floor(s / 60)
  return m < 60 ? `${m} min${s % 60 ? ` ${s % 60} s` : ''}` : `${Math.floor(m / 60)} h${m % 60 ? ` ${m % 60} min` : ''}`
}

export const SECRETS = { present: ['good', 'exists'], absent: ['bad', 'does not exist'], unknown: ['none', 'not known to exist'] }
export const sizeText = (s) => (/^\d+$/.test(s || '') ? (+s >= 1e9 ? `${(+s / 1e9).toFixed(1)} GB` : +s >= 1e6 ? `${(+s / 1e6).toFixed(1)} MB` : `${Math.round(+s / 1e3)} kB`) : s || '')
