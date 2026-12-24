// FileTools — the MySQL tools a node can have installed: the offline file readers innodump,
// binlogsum and gcache-inspector, and mydumper; and the Valkey one, reval-summary. The Linux
// Client offers them (app/linuxclient_files.go), and so does every MySQL-family and Valkey server
// (app/dbfiletools.go); this is the one block of checkboxes they draw.

const mono = (s) => <span className="font-mono">{s}</span>

export const FILE_TOOLS = {
  innodump: {
    label: 'Install innodump',
    note: <>Writes a table's definition and rows out of its {mono('.ibd')}, {mono('.MYD')} or MyRocks files, or a whole datadir, with no server running.</>,
  },
  binlogsum: {
    label: 'Install binlogsum',
    note: <>Summarizes a binary log from {mono('mysqlbinlog')}'s output: event counts, GTID ranges, the busiest tables and writes over time.</>,
  },
  gcache: {
    label: 'Install gcache-inspector',
    note: <>Summarizes a Galera node's {mono('galera.cache')} and decodes its write-sets into rows.</>,
  },
  mydumper: {
    label: 'Install mydumper',
    note: <>Parallel logical backup and restore: {mono('mydumper')} and {mono('myloader')}, from the package built for the node's OS release. Ubuntu 22.04 has no arm64 build.</>,
  },
  reval: {
    label: 'Install reval-summary',
    note: <>A summary and health check for Valkey and Redis OSS: a text report on the terminal and an HTML report with findings and recommendations.</>,
  },
}

// FileToolChecks draws one checkbox per entry of fields ([{ key, tool }], tool a FILE_TOOLS id)
// against obj, and calls onPatch with the change. footer is the line shown once any is ticked.
// A deployed node does not show it: the tools are chosen at design time.
export function FileToolChecks({ obj, fields, onPatch, deployed, footer, title = 'MySQL tools' }) {
  if (deployed) return null
  const any = fields.some((f) => obj[f.key])
  return (
    <div className="space-y-2 rounded-lg bg-surface2 p-2">
      <span className="text-xs font-medium text-muted">{title}</span>
      {fields.map(({ key, tool }) => (
        <label key={key} className="flex items-start gap-2 text-sm">
          <input type="checkbox" className="mt-1" checked={!!obj[key]}
            onChange={(e) => onPatch({ [key]: e.target.checked })} />
          <span className="min-w-0 flex-1">
            {FILE_TOOLS[tool].label}
            <span className="block text-xs text-muted">{FILE_TOOLS[tool].note}</span>
          </span>
        </label>
      ))}
      {any && <p className="text-[11px] text-muted">{footer}</p>}
    </div>
  )
}

// DBFileToolChecks is the block on a MySQL-family server or cluster: innodump, binlogsum and
// mydumper on all of them, gcache-inspector on the Galera kinds. The choice belongs to the design: once the node
// is deployed the block is not shown, rather than offering a change that only a redeploy applies.
export function DBFileToolChecks({ obj, onPatch, galera, cluster, deployed }) {
  if (deployed) return null
  const fields = [{ key: 'installInnodump', tool: 'innodump' }, { key: 'installBinlogsum', tool: 'binlogsum' }]
  if (galera) fields.push({ key: 'installGcacheInspector', tool: 'gcache' })
  fields.push({ key: 'installMydumper', tool: 'mydumper' })
  return (
    <FileToolChecks obj={obj} fields={fields} onPatch={onPatch}
      footer={<>The latest GitHub release, checksum-verified, on {cluster ? 'every data member' : 'the server'} once it is running: the file readers in {mono('/usr/local/bin')}, mydumper in {mono('/usr/bin')}.</>} />
  )
}

// REVAL_SOURCE says where reval-summary comes from: its releases carry no checksum to verify.
const REVAL_SOURCE = <>The script as it is at the latest GitHub release's tag, in {mono('/usr/local/bin')}.</>

// The script writes its report with umask 077 on purpose: it shows the server's configuration.
const REVAL_REPORT = <>Only the account that ran it can read the HTML report: run {mono('chmod 644')} on a copy another account opens, such as the desktop's.</>

// ValkeyToolChecks is the block on a Valkey server or cluster: reval-summary, which reads the
// running server through the valkey-cli already on the node.
export function ValkeyToolChecks({ obj, onPatch, cluster, deployed }) {
  return (
    <FileToolChecks obj={obj} title="Valkey tools" deployed={deployed} onPatch={onPatch}
      fields={[{ key: 'installRevalSummary', tool: 'reval' }]}
      footer={<>{REVAL_SOURCE} Installed on {cluster ? 'every member' : 'the server'} once it is running. {REVAL_REPORT}</>} />
  )
}

// LCValkeyToolChecks is the same tool on a Linux Client, which has no valkey-cli of its own: there
// it builds the reports from a directory collected elsewhere.
export function LCValkeyToolChecks({ obj, onPatch, deployed }) {
  return (
    <FileToolChecks obj={obj} title="Valkey tools" deployed={deployed} onPatch={onPatch}
      fields={[{ key: 'lcRevalSummary', tool: 'reval' }]}
      footer={<>{REVAL_SOURCE} This node has no {mono('valkey-cli')} unless you install one: build the reports from a collected directory with {mono('reval-summary --from-dir DIR')}. {REVAL_REPORT}</>} />
  )
}
