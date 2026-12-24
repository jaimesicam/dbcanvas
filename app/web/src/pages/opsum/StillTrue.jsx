import { useId, useState } from 'react'
import { Button, inputCls } from '../../components/ui.jsx'
import useTab from './useTab.js'
import { At, Cmd, Failed, Fold, Panel, Pick, Row, Tone, linkCls } from './bits.jsx'

// StillTrue { ctx, problem }: the capture's problems asked again, on a running cluster DBCanvas reaches or by
// a script whose output is pasted here. With a problem, only that one is shown.

export const ANSWER = { still: ['bad', 'Still true'], changed: ['warn', 'Changed'], fixed: ['good', 'Fixed'], unknown: ['none', 'Cannot tell'] }

// stillCount says the answers in one line: "1 still true · 2 fixed".
export const stillCount = (rows = []) => Object.entries(ANSWER).map(([k, [, word]]) => [rows.filter((r) => r.answer === k).length, word.toLowerCase()]).filter(([n]) => n).map(([n, w]) => `${n} ${w}`).join(' · ')

export function StillRows({ ctx, report, problem }) {
  const rows = (report?.rows || []).filter((r) => !problem || r.problem === problem.id)
  if (!rows.length) return report ? <Row><span className="text-xs text-muted">This problem was not asked the last time. Check again to ask it.</span></Row> : null
  return rows.map((r) => {
    const [tone, word] = ANSWER[r.answer] || ANSWER.unknown
    return (
      <Row key={r.problem}>
        <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5">
          {problem ? <span className="font-semibold">{r.say}</span> : <button type="button" className={`${linkCls} min-w-0 flex-1 font-semibold`} onClick={() => ctx.openProblem(r.problem)}>{ctx.fmt.inZone(r.title)}</button>}
          <Tone tone={tone} className="shrink-0 text-xs font-semibold">{word}</Tone>
        </div>
        {!problem && <p className="text-xs text-muted">{r.say}</p>}
        {(r.then || r.now) && (
          <dl className="mt-1 grid grid-cols-[auto_minmax(0,1fr)] gap-x-2 text-xs" title={r.looks || undefined}>
            <dt className="text-muted">In the capture</dt><dd className="[overflow-wrap:anywhere]">{r.then}</dd>
            <dt className="text-muted">Now</dt><dd className="[overflow-wrap:anywhere]">{r.now}</dd>
          </dl>
        )}
        {problem && r.looks && <p className="mt-1 text-xs text-muted">What was looked at: {r.looks.charAt(0).toLowerCase() + r.looks.slice(1)}</p>}
      </Row>
    )
  })
}

function Checked({ ctx, report }) {
  if (!report) return null
  return (
    <Row className="bg-surface2/40">
      <p className="text-xs">
        <span className="font-semibold">{stillCount(report.rows)}</span>
        <span className="text-muted">. {report.how === 'paste' ? 'The script ran ' : `Asked on ${report.label} `}<At ctx={ctx} ms={report.checkedAt} />{', '}{ctx.fmt.ago(report.checkedAt)}. Ages below are counted to then.</span>
      </p>
      {[report.note, ...(report.notes || [])].filter(Boolean).map((n) => <p key={n} className="mt-1 text-xs"><Tone tone="warn">Take note</Tone> {n}</p>)}
    </Row>
  )
}

// ByScript is for a cluster DBCanvas cannot reach: the script to run there, and a box for what it prints.
export function ByScript({ ctx, script, error, onOpen, onRead, busy }) {
  const [text, setText] = useState('')
  const id = useId()
  const read = async () => { if (await onRead(text)) setText('') }
  return (
    <div className="space-y-3 text-xs">
      <div>
        <p><b className="font-semibold">1. Run this script where kubectl reaches the cluster.</b> <span className="text-muted">It only reads: names, states, counts and dates. It never prints what a Secret holds.</span></p>
        {error && <div className="mt-1.5"><Failed error={error} onAgain={onOpen} /></div>}
        {!script && !error && <div className="mt-1.5"><Button size="sm" variant="outline" onClick={onOpen}>Write the script</Button></div>}
        {script && (
          <>
            <div className="mt-1.5 flex flex-wrap items-center gap-2">
              <Button size="sm" onClick={() => ctx.copy(script.script, 'The script is copied.')}>Copy the script</Button>
              <a className={linkCls} href={ctx.api.url('still/script', { format: 'sh' })} download={script.name}>Download {script.name}</a>
            </div>
            <Cmd ctx={ctx} text={`bash ${script.name}`} label="how to run it" />
            {script.asksDatabases && <p className="mt-1 text-muted">Some questions only a database can answer. With <code className="font-mono text-[11px]">--ask-databases</code> the script also runs one SELECT or SHOW in each database container.</p>}
            {script.left?.length > 0 && <p className="mt-1 text-muted">Not in the script, because no single look at the cluster answers it: {script.left.join('; ')}.</p>}
            <Fold className="mt-2" title="Read the script"><pre tabIndex={0} className="max-h-80 overflow-auto rounded-lg bg-surface2/60 p-2 font-mono text-[11px] leading-[17px]">{script.script}</pre></Fold>
          </>
        )}
      </div>
      <div>
        <label htmlFor={id} className="font-semibold">2. Paste all of its output here.</label>
        <textarea id={id} rows={4} value={text} onChange={(e) => setText(e.target.value)} spellCheck={false} placeholder="@@ 0 capture …" className={`${inputCls} mt-1.5 w-full font-mono text-[11px]`} />
        <Button size="sm" variant="outline" disabled={!text.trim() || busy} why={busy ? 'It is being read' : 'Paste the output first'} onClick={read}>Read the answers</Button>
      </div>
    </div>
  )
}

export function StillView({ ctx, problem, data, report, live, setLive, busy, error, onCheck, script, scriptError, onScript, onRead }) {
  const clusters = data.clusters || []
  const picked = clusters.find((c) => c.src === live)
  const own = clusters.find((c) => c.src === data.best)
  const sub = own?.same === 'same'
    ? 'This cluster is running in DBCanvas, so it can be asked again without a new capture.'
    : own ? own.say
      : clusters.length ? 'None of the clusters DBCanvas runs is the one in this capture. Ask by a script, or pick a cluster to ask all the same.'
        : 'DBCanvas does not run this cluster. The same questions can be asked by a script.'
  return (
    <Panel title="Is it still true?" sub={sub} pad={false}>
      <div aria-live="polite" aria-busy={busy}>
        {error && <Row><Failed error={error} onAgain={picked ? onCheck : undefined} /></Row>}
        <Checked ctx={ctx} report={report} />
        <StillRows ctx={ctx} report={report} problem={problem} />
      </div>
      {clusters.length > 0 && (
        <Row>
          <div className="flex flex-wrap items-center gap-2">
            <Pick label="Ask" value={live} onChange={setLive} options={[...(live ? [] : [['', 'Pick a cluster']]), ...clusters.map((c) => [c.src, c.label])]} />
            <Button size="sm" variant="outline" disabled={!picked || busy} why={busy ? 'The cluster is being asked' : 'Pick a cluster first'} onClick={onCheck}>{busy ? 'Asking…' : report ? 'Check again' : 'Check now'}</Button>
            {own && <button type="button" className={`${linkCls} text-xs`} onClick={ctx.openCaptures}>Take a new capture</button>}
          </div>
          {picked && picked.src !== data.best && <p className="mt-1 text-xs text-muted">{picked.say}</p>}
        </Row>
      )}
      <Row><Fold open={!clusters.length || !own} title="By a script" note="for a cluster DBCanvas cannot reach"><ByScript ctx={ctx} script={script} error={scriptError} onOpen={onScript} onRead={onRead} busy={busy} /></Fold></Row>
    </Panel>
  )
}

export default function StillTrue({ ctx, problem }) {
  const tab = useTab(ctx, 'still')
  const [report, setReport] = useState(null)
  const [live, setLive] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [script, setScript] = useState(null)
  const [scriptError, setScriptError] = useState('')
  const where = `${ctx.src} ${ctx.cluster}`
  const [of, setOf] = useState(where)
  if (of !== where) { // another capture or cluster: nothing said about the last one stays
    setOf(where); setReport(null); setLive(''); setError(''); setScript(null); setScriptError('')
  }
  const { data } = tab
  if (problem?.aside) return null
  if (!data) return tab.error ? <Panel title="Is it still true?"><Failed error={tab.error} onAgain={tab.again} /></Panel> : null
  if (!data.problems) return null
  const shown = report || data.last || null
  const at = live || data.best || ''

  const ask = async (call) => {
    setBusy(true); setError('')
    try { setReport(await call()); tab.again(); return true } catch (e) { setError(e.message); return false } finally { setBusy(false) }
  }
  const write = async () => {
    setScriptError('')
    try { setScript(await ctx.api.stillScript()) } catch (e) { setScriptError(e.message) }
  }
  return (
    <StillView ctx={ctx} problem={problem} data={data} report={shown} live={at} setLive={setLive} busy={busy} error={error}
      onCheck={() => ask(() => ctx.api.still(at))} onRead={(text) => ask(() => ctx.api.stillPaste(text))}
      script={script} scriptError={scriptError} onScript={write} />
  )
}
