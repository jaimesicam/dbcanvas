// Data Generator API wrapper. Same conventions as lib/stackApi.js: same-origin JSON,
// cookies ride along, throws Error with .status on non-2xx.

async function request(method, path, body) {
  const opts = {
    method,
    headers: { 'Content-Type': 'application/json' },
    credentials: 'same-origin',
  }
  if (body !== undefined) opts.body = JSON.stringify(body)
  const res = await fetch(path, opts)
  let data = null
  const text = await res.text()
  if (text) {
    try {
      data = JSON.parse(text)
    } catch {
      // A 2xx that is not JSON means the request never reached the API — the SPA
      // fallback served index.html for a path that matched no route. Swallowing it
      // as null shows an empty picker and no error, which reads like an empty
      // database rather than like a bug.
      if (res.ok) throw new Error(`Unexpected non-JSON response from ${path}`)
      data = null
    }
  }
  if (!res.ok) {
    const msg = (data && data.error) || `Request failed (${res.status})`
    const err = new Error(msg)
    err.status = res.status
    throw err
  }
  return data
}

// A target id is not always a bare canvas token. A database an operator deployed in a
// Kubernetes frame is "k8s:<frame>/<service>" and an All-in-One instance is
// "<node>#<instance>" — a slash makes extra path segments and a '#' starts a fragment
// the server never sees, so an unencoded id silently requests something else. That
// request then matches no route, falls through to the SPA's index.html, and arrives
// back here as 200 with HTML in it.
const base = (sid, nid) =>
  `/api/datagen/stacks/${encodeURIComponent(sid)}/nodes/${encodeURIComponent(nid)}`

export const datagenApi = {
  connections: () => request('GET', '/api/datagen/connections'),
  databases: (sid, nid) => request('GET', `${base(sid, nid)}/databases`),
  tables: (sid, nid, db) => request('GET', `${base(sid, nid)}/tables?db=${encodeURIComponent(db)}`),
  columns: (sid, nid, db, schema, table) =>
    request('GET', `${base(sid, nid)}/columns?db=${encodeURIComponent(db)}&schema=${encodeURIComponent(schema)}&table=${encodeURIComponent(table)}`),
  // Creates dbcanvas_sample (customers, orders) on a node with nothing to fill; idempotent.
  sampleSchema: (sid, nid) => request('POST', `${base(sid, nid)}/sample-schema`),
  preview: (sid, nid, cfg, rows = 10) => request('POST', `${base(sid, nid)}/preview?rows=${rows}`, cfg),
  generate: (sid, nid, cfg) => request('POST', `${base(sid, nid)}/generate`, cfg),
  testInsert: (sid, nid, cfg) => request('POST', `${base(sid, nid)}/test-insert`, cfg),
  job: (jobId) => request('GET', `/api/datagen/jobs/${jobId}`),
  cancel: (jobId) => request('POST', `/api/datagen/jobs/${jobId}/cancel`),
  jobs: (stackId) => request('GET', `/api/datagen/jobs${stackId ? `?stackId=${encodeURIComponent(stackId)}` : ''}`),
  // Scenarios: related schemas created and filled in one job (app/datagen_scn*.go).
  scenarios: () => request('GET', '/api/datagen/scenarios'),
  scenario: (name, engine) => request('GET', `/api/datagen/scenarios/${encodeURIComponent(name)}?engine=${encodeURIComponent(engine || '')}`),
  scenarioPreview: (sid, nid, body) => request('POST', `${base(sid, nid)}/scenario/preview`, body),
  scenarioRun: (sid, nid, body) => request('POST', `${base(sid, nid)}/scenario`, body),
  // Valkey: keys rather than rows (app/datagen_valkey.go).
  valkeyPreview: (sid, nid, body) => request('POST', `${base(sid, nid)}/valkey/preview`, body),
  valkeyRun: (sid, nid, body) => request('POST', `${base(sid, nid)}/valkey`, body),
  datasets: (sid, nid) => request('GET', `${base(sid, nid)}/datasets`),
  // Several existing tables in one job, parents first (app/datagen_set.go).
  setPlan: (sid, nid, body) => request('POST', `${base(sid, nid)}/generate-set/plan`, body),
  setRun: (sid, nid, body) => request('POST', `${base(sid, nid)}/generate-set`, body),
  // Saved column templates (app/datagen_templates.go), matched to a table by its signature.
  templates: (engine, signature) => request('GET', `/api/datagen/templates?engine=${encodeURIComponent(engine || '')}&signature=${encodeURIComponent(signature || '')}`),
  saveTemplate: (body) => request('POST', '/api/datagen/templates', body),
  deleteTemplate: (id) => request('DELETE', `/api/datagen/templates/${encodeURIComponent(id)}`),
  importTemplate: async (text) => {
    const res = await fetch('/api/datagen/templates', { method: 'POST', headers: { 'Content-Type': 'application/yaml' }, credentials: 'same-origin', body: text })
    const data = await res.json().catch(() => null)
    if (!res.ok) throw new Error((data && data.error) || `Request failed (${res.status})`)
    return data
  },
  // A scenario defined in YAML alone, kept in ~/.dbcanvas/scenarios.
  importScenario: async (text, replace) => {
    const res = await fetch(`/api/datagen/scenarios${replace ? '?replace=1' : ''}`, { method: 'POST', headers: { 'Content-Type': 'application/yaml' }, credentials: 'same-origin', body: text })
    const data = await res.json().catch(() => null)
    if (!res.ok) throw new Error((data && data.error) || `Request failed (${res.status})`)
    return data
  },
  deleteScenario: (name) => request('DELETE', `/api/datagen/scenarios/${encodeURIComponent(name)}`),
  // Run a finished job again: the same settings, so the same seed.
  rerun: (job) => request('POST', jobEndpoint(job), job.config || {}),
  dropDataset: (sid, nid, db) => request('DELETE', `${base(sid, nid)}/datasets/${encodeURIComponent(db)}?confirm=${encodeURIComponent(db)}`),
}

// The API path a finished job's settings were sent to, for "Copy as API call".
export const jobEndpoint = (j) =>
  j.kind === 'scenario' ? `${base(j.stackId, j.nodeId)}/scenario`
    : j.kind === 'set' ? `${base(j.stackId, j.nodeId)}/generate-set`
    : j.kind === 'valkey' ? `${base(j.stackId, j.nodeId)}/valkey`
      : `${base(j.stackId, j.nodeId)}/generate`

// Human labels for the generator combobox options.
export const GENERATOR_LABELS = {
  mongo_ref: 'Reference (another collection)',
  auto: 'Auto-detect',
  skip: 'Skip column',
  default: 'Use database default',
  null: 'NULL',
  constant: 'Constant value',
  seqint: 'Sequential integer',
  randint: 'Random integer',
  randbigint: 'Random bigint',
  decimal: 'Random decimal',
  bool: 'Random boolean',
  uuid: 'UUID',
  firstname: 'First name',
  lastname: 'Last name',
  fullname: 'Full name',
  username: 'Username',
  email: 'Email address',
  phone: 'Phone number',
  address: 'Address',
  city: 'City',
  country: 'Country',
  company: 'Company',
  jobtitle: 'Job title',
  url: 'URL',
  ipaddr: 'IP address',
  macaddr: 'MAC address',
  date: 'Date',
  timestamp: 'Timestamp',
  ts_timestamp: 'Time-series timestamp',
  json_object: 'JSON object',
  text: 'Random text',
  lorem: 'Lorem ipsum',
  enum: 'Enum-like value',
  fk: 'Foreign key sampler',
  pgvector: 'pgvector embedding',
  ts_metric: 'TimescaleDB metric',
  ts_device: 'Device/sensor ID',
  // MongoDB / BSON generators
  objectid: 'ObjectId',
  int64: 'Int64 (long)',
  double: 'Double',
  decimal128: 'Decimal128',
  bson_date: 'Date',
  bson_ts: 'Timestamp (BSON)',
  binary: 'Binary',
  bson_uuid: 'UUID (binary)',
  regex: 'Regular expression',
  javascript: 'JavaScript',
  minkey: 'MinKey',
  maxkey: 'MaxKey',
  embedded: 'Embedded document',
  array: 'Array',
  // Types and realistic-data generators
  year: 'Year',
  timeofday: 'Time of day',
  interval: 'Interval',
  bytes: 'Random bytes',
  uuid_bin: 'UUID as bytes',
  bits: 'Bit string',
  set: 'Set members',
  geo_point: 'Geographic point',
  range: 'Range',
  array_of: 'Array of values',
  xml: 'XML fragment',
  ipv6: 'IPv6 address',
  street: 'Street address',
  region: 'State / region',
  postcode: 'Postal code',
  country_code: 'Country code (ISO)',
  lat: 'Latitude',
  lon: 'Longitude',
  gender: 'Gender',
  age: 'Age',
  dob: 'Date of birth',
  recent: 'Recent timestamp',
  after: 'After another column',
  price: 'Price',
  pct: 'Percentage',
  normal: 'Normal distribution',
  sentence: 'Sentence',
  paragraph: 'Paragraph',
  title: 'Title',
  pattern: 'Pattern',
  oneof: 'One of a list',
  weighted: 'Weighted list',
  sku: 'SKU',
  currency: 'Currency code',
  ean13: 'EAN-13 barcode',
  isbn: 'ISBN-13',
  token: 'Token',
  hexhash: 'Hex hash',
  pwhash: 'Password hash',
  hostname: 'Hostname',
  useragent: 'User agent',
  http_method: 'HTTP method',
  http_status: 'HTTP status',
  mime: 'MIME type',
  slug: 'Slug',
  color: 'Color',
  product: 'Product name',
  category: 'Category',
  ulid: 'ULID',
  uuid7: 'UUID v7 (time-ordered)',
  self_tree: 'Tree of this table',
  expr: 'Computed from other columns',
  copy: 'Copy of another column',
}

export const genLabel = (id) => GENERATOR_LABELS[id] || id

// BSON types offered when adding/retyping a MongoDB field, with a friendly label and the default
// generator each maps to (mirrors mongoInferGenerator on the server).
export const BSON_TYPES = [
  { udt: 'objectId', label: 'ObjectId', gen: 'objectid' },
  { udt: 'string', label: 'String', gen: 'text' },
  { udt: 'int', label: 'Int32', gen: 'randint' },
  { udt: 'long', label: 'Int64', gen: 'int64' },
  { udt: 'double', label: 'Double', gen: 'double' },
  { udt: 'decimal', label: 'Decimal128', gen: 'decimal128' },
  { udt: 'bool', label: 'Boolean', gen: 'bool' },
  { udt: 'date', label: 'Date', gen: 'bson_date' },
  { udt: 'timestamp', label: 'Timestamp', gen: 'bson_ts' },
  { udt: 'binData', label: 'Binary', gen: 'binary' },
  { udt: 'regex', label: 'Regex', gen: 'regex' },
  { udt: 'javascript', label: 'JavaScript', gen: 'javascript' },
  { udt: 'object', label: 'Embedded document', gen: 'embedded' },
  { udt: 'array', label: 'Array', gen: 'array' },
  { udt: 'minKey', label: 'MinKey', gen: 'minkey' },
  { udt: 'maxKey', label: 'MaxKey', gen: 'maxkey' },
]

// The string generators a String field offers (mirrors mongoStringGens on the server).
const MONGO_STRING_GENS = ['firstname', 'lastname', 'fullname', 'username', 'email', 'phone', 'street', 'address', 'city', 'region',
  'postcode', 'country', 'country_code', 'company', 'jobtitle', 'url', 'hostname', 'ipaddr', 'ipv6', 'macaddr', 'uuid', 'ulid', 'sku',
  'ean13', 'isbn', 'currency', 'gender', 'color', 'product', 'category', 'slug', 'token', 'hexhash', 'pwhash', 'useragent',
  'http_method', 'http_status', 'mime', 'title', 'sentence', 'paragraph', 'pattern', 'oneof', 'weighted', 'enum', 'ts_device']

// The combobox choices per BSON type (mirrors mongoGeneratorChoices on the server).
const MONGO_BASE = ['auto', 'skip', 'constant', 'null']
export const mongoChoices = (udt) => {
  const head = (...opts) => [...opts, ...MONGO_BASE]
  switch (udt) {
    case 'objectId': return head('objectid', 'mongo_ref')
    case 'string': return [...head('text', 'lorem', 'mongo_ref'), ...MONGO_STRING_GENS]
    case 'double': return head('double', 'decimal128', 'randint')
    case 'int': return head('randint', 'seqint', 'int64', 'mongo_ref')
    case 'long': return head('int64', 'randint', 'seqint', 'mongo_ref')
    case 'decimal': return head('decimal128', 'double')
    case 'bool': return head('bool')
    case 'date': return head('bson_date')
    case 'timestamp': return head('bson_ts', 'bson_date')
    case 'binData': return head('binary', 'bson_uuid')
    case 'regex': return head('regex')
    case 'javascript': return head('javascript', 'text')
    case 'object': return head('embedded')
    case 'array': return head('array')
    case 'minKey': return head('minkey')
    case 'maxKey': return head('maxkey')
    default: return head('text')
  }
}

export const defaultGenFor = (udt) => (BSON_TYPES.find((t) => t.udt === udt) || {}).gen || 'text'
