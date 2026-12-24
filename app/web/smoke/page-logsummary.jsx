// Log Summary: the times in the server's sentences are in the zone the page shows.
import { renderToString } from 'react-dom/server'
import { inZone, setTimeZoneMode, timeZoneMode, zoneWord } from '../src/lib/time.js'
import { logSay, logStamp } from '../src/lib/logApi.js'
import { IncidentPanel, Story } from '../src/pages/LogSummaryReading.jsx'
import { Verdict } from '../src/pages/LogSummary.jsx'

const need = (ok, what) => { if (!ok) throw new Error(what) }
const same = (got, want) => need(got === want, `${got}, not ${want}`)
const text = (el) => renderToString(el).replaceAll('<!-- -->', '')
const none = () => {}

export const checks = [
  ['Log Summary: a sentence and the time beside it are on one clock, which is named', () => {
    const zone = timeZoneMode()
    const at = Date.UTC(2025, 11, 24, 9, 35, 3) / 1000
    const says = 'InnoDB ended the server itself at 24 Dec 09:35:03 UTC'
    const inc = { id: 'inc-1', sev: 'bad', title: 'ps-01 ended', summary: says, kind: 'recorded', from: at, to: at, sources: [0], findings: ['crash'], steps: [{ ev: 1, src: 0, ts: at, line: 1, kind: 'recorded', sev: 'bad', label: 'End', text: says }] }
    const sources = [{ idx: 0, node: 'ps-01', firstTs: at }]
    const f = { id: 'crash', sev: 'bad', title: 'End', detail: says, advice: says, at, events: [] }
    try {
      for (const mode of ['local', 'utc']) {
        setTimeZoneMode(mode)
        const want = `InnoDB ended the server itself at ${logStamp(at, 0)}${mode === 'utc' ? ' UTC' : ''}`
        same(logSay(says, at), want)
        const story = text(<Story incidents={[inc]} sources={sources} onOpen={none} />)
        const verdict = text(<Verdict findings={[f]} sources={sources} onGo={none} />)
        const panel = text(<IncidentPanel inc={inc} sources={sources} onOpenLine={none} onClose={none} />)
        need(story.includes(`${want}<`) && story.includes(`Times: ${zoneWord(at * 1000)}.`), `What happened, ${mode}`)
        need(verdict.split(`${want}<`).length === 3 && verdict.includes(`Times: ${zoneWord(at * 1000)}.`), `Verdict, ${mode}`)
        need(panel.includes(`${want}<`), `the steps, ${mode}`)
      }
      // A day without a year is the one nearest the log, across a new year too.
      setTimeZoneMode('local')
      const jan = Date.UTC(2026, 0, 2, 12, 0, 0)
      same(inZone('at 02 Jan 12:00:00 UTC', at * 1000), `at ${logStamp(jan / 1000, 0)}`)
      same(inZone('at 2026-01-02 12:00 UTC'), `at ${logStamp(jan / 1000, 0).replace(/^(\d\d) Jan/, '2026-01-$1').slice(0, 16)}`)
    } finally { setTimeZoneMode(zone) }
  }],
]
