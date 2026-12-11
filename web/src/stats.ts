import { parseJSON, type Grade, type RunDetail, type RunResult, type RunSummary } from './api'

export type VStat = {
  name: string
  total: number
  done: number
  pass: number
  fail: number
  err: number
  running: number
  retries: number
  retry_cost: number
  ms: number
  cost: number
  pass_rate: number
  ms_rep: number
  cost_rep: number
  ci: [number, number]
}

export type Cell = { variant: string; key: string; total: number; done: number; pass: number; err: number; retries: number; running: number; ms: number; cost: number; reps: RunResult[] }

export type RunningRep = {
  arm: string
  test: string
  case_id: string
  rep: number
  since: number
  step: string
  limit?: number
  seq?: number
  place?: number
  state?: 'working' | 'grading' | 'waiting'
  model?: string
  tool?: string
  check?: string
  turn?: number
  maxTurns?: number
  queued?: number
}

export type LiveModel = { id: string; busy: number; limit: number; waiting?: number; idle?: number }

export type LiveInfo = {
  totals: Record<string, number>
  running: RunningRep[]
  waiting?: RunningRep[]
  waitingTotal?: number
  idle?: number
  cases?: string[]
  runners?: number
  models?: LiveModel[]
  redo?: string[]
  prev?: { id: number; ms: Record<string, number> }
}

export type RunView = {
  run: RunSummary
  live: boolean
  at: number
  started: number
  variants: VStat[]
  order: string[]
  cases: { key: string; test: string; id: string; description: string; difficulty?: string }[]
  cells: Map<string, Cell>
  reps: number
  total: number
  done: number
  pass: number
  fail: number
  err: number
  retries: number
  retryCost: number
  running: RunningRep[]
  waiting: RunningRep[]
  waitingTotal: number
  idle: number | null
  latest: RunResult[]
  cost: number
  eta: number | null
  etaFrom: number | null
  runners: number
  models: LiveModel[]
}

export const ckey = (r: { test: string; case_id: string }) => `${r.test}/${r.case_id}`
export const cellKey = (v: string, k: string) => `${v}\u0000${k}`

export function parseAt(s?: string) {
  if (!s) return NaN
  return Date.parse(s.includes('T') ? s : s.replace(' ', 'T') + 'Z')
}

export function grades(r: RunResult): Grade[] {
  return parseJSON<Grade[]>(r.grades, [])
}

export function isError(r: RunResult) {
  return !!r.error
}

export type Outcome = 'pass' | 'fail' | 'error'

export function outcome(r: RunResult): Outcome {
  return isError(r) ? 'error' : r.pass ? 'pass' : 'fail'
}

export const retriesOf = (r: RunResult) => r.retries ?? []

export const retryCost = (r: RunResult) => retriesOf(r).reduce((x, t) => x + t.cost_usd, 0)

export const graded = (c: { done: number; err: number }) => c.done - c.err

export function errNote(r: RunResult) {
  return r.status === 'refused' ? 'refused' : 'error'
}

export function wilson(k: number, n: number): [number, number] {
  if (!n) return [0, 1]
  const z = 1.96
  const p = k / n
  const d = 1 + (z * z) / n
  const c = p + (z * z) / (2 * n)
  const w = z * Math.sqrt((p * (1 - p)) / n + (z * z) / (4 * n * n))
  return [Math.max(0, (c - w) / d), Math.min(1, (c + w) / d)]
}

export function rank(vs: VStat[]) {
  return [...vs].sort((a, b) => b.pass_rate - a.pass_rate || a.ms_rep - b.ms_rep || a.cost_rep - b.cost_rep || a.name.localeCompare(b.name))
}

export const perRep = (x: number, n: number) => (n ? x / n : 0)

export const totalCost = (vs: { cost: number }[]) => vs.reduce((x, v) => x + v.cost, 0)

function vstat(name: string, total: number, t: Pick<VStat, 'done' | 'pass' | 'fail' | 'err' | 'running' | 'ms' | 'cost'> & Partial<Pick<VStat, 'retries' | 'retry_cost'>>): VStat {
  const n = t.done - t.err
  return { name, total, retries: 0, retry_cost: 0, ...t, pass_rate: perRep(t.pass, n), ms_rep: perRep(t.ms, t.done), cost_rep: perRep(t.cost, t.done), ci: wilson(t.pass, n) }
}

export function summaryStats(run: RunSummary): VStat[] {
  return (run.arms ?? []).map((a) => {
    const fin = a.jobs
    return vstat(a.name, fin, { done: fin, pass: a.pass, fail: fin - a.pass - a.errors, err: a.errors, running: 0, ms: a.latency_all, cost: a.cost_all })
  })
}

export function runView(d: RunDetail, live?: LiveInfo): RunView {
  const run = d.run
  const started = parseAt(run.started)
  const redo = new Set(live?.redo ?? [])
  const all = redo.size ? d.results.filter((r) => !redo.has(`${r.arm}/${r.test}/${r.case_id}/${r.rep}`)) : d.results
  const ends = new Map<RunResult, number>()
  for (const r of all) ends.set(r, parseAt(r.at))
  const running: RunningRep[] = (live?.running ?? []).filter((r) => !all.some((x) => x.arm === r.arm && x.rep === r.rep && x.test === r.test && x.case_id === r.case_id))
  const caseMap = new Map<string, { key: string; test: string; id: string; description: string; difficulty?: string }>()
  for (const r of all) {
    const k = ckey(r)
    if (!caseMap.has(k)) caseMap.set(k, { key: k, test: r.test, id: r.case_id, description: d.descriptions?.[k] ?? '' })
  }
  for (const k of live?.cases ?? []) {
    const i = k.indexOf('/')
    if (!caseMap.has(k)) caseMap.set(k, { key: k, test: k.slice(0, i), id: k.slice(i + 1), description: d.descriptions?.[k] ?? '' })
  }
  const vnames = (run.arms ?? []).map((a) => a.name)
  for (const r of all) if (!vnames.includes(r.arm)) vnames.push(r.arm)
  const seen = Math.max(1, ...all.map((r) => r.rep + 1))
  const planned = live && caseMap.size ? Math.ceil(Math.max(0, ...Object.values(live.totals)) / caseMap.size) : 0
  const going = run.status === 'running' || !!live
  const reps = going ? Math.max(seen, planned || Math.max(0, ...(run.arms ?? []).map((a) => a.k ?? 0))) : seen
  const totalsFor = (v: string) => live?.totals[v] ?? (run.arms ?? []).find((a) => a.name === v)?.jobs ?? caseMap.size * reps
  const cells = new Map<string, Cell>()
  for (const v of vnames)
    for (const c of caseMap.values()) {
      const tot = going ? reps : all.filter((r) => r.arm === v && ckey(r) === c.key).length || reps
      cells.set(cellKey(v, c.key), { variant: v, key: c.key, total: tot, done: 0, pass: 0, err: 0, retries: 0, running: 0, ms: 0, cost: 0, reps: [] })
    }
  const acc = vnames.map((v) => ({ name: v, total: totalsFor(v), done: 0, pass: 0, fail: 0, err: 0, running: 0, retries: 0, retry_cost: 0, ms: 0, cost: 0 }))
  const vs = new Map(acc.map((v) => [v.name, v]))
  for (const r of all) {
    const v = vs.get(r.arm)!
    const c = cells.get(cellKey(r.arm, ckey(r)))
    const o = outcome(r)
    v.done++
    v[o === 'error' ? 'err' : o]++
    v.ms += r.latency_ms
    v.cost += r.cost_usd
    v.retries += retriesOf(r).length
    v.retry_cost += retryCost(r)
    if (c) {
      c.done++
      if (o === 'pass') c.pass++
      if (o === 'error') c.err++
      c.retries += retriesOf(r).length
      c.ms += r.latency_ms
      c.cost += r.cost_usd
      c.reps.push(r)
    }
  }
  for (const r of running) {
    const v = vs.get(r.arm)
    if (v) v.running++
    const c = cells.get(cellKey(r.arm, ckey(r)))
    if (c) c.running++
  }
  const variants = acc.map(({ name, total, ...t }) => vstat(name, Math.max(total, t.done + t.running), t))
  const ranked = rank(variants.filter((v) => v.done > 0)).reverse().concat(variants.filter((v) => !v.done))
  const total = variants.reduce((x, v) => x + v.total, 0)
  const done = all.length
  const isLive = !!live
  const now = Date.now()
  const elapsed = now - started
  const runners = live?.runners || running.length
  const prev = live?.prev && variants.every((v) => live.prev!.ms[v.name] > 0) ? live.prev : null
  let eta = isLive && done ? (elapsed / done) * (total - done) : null
  if (isLive && prev) {
    let work = 0
    for (const v of variants) work += Math.max(0, v.total - v.done - v.running) * prev.ms[v.name]
    for (const r of running) work += Math.max(0, (prev.ms[r.arm] ?? 0) - (now - r.since))
    eta = work / Math.max(1, runners)
  }
  const latest = [...all].sort((a, b) => (ends.get(b) ?? 0) - (ends.get(a) ?? 0)).slice(0, 14)
  return {
    run,
    live: isLive,
    at: now,
    started,
    variants,
    order: ranked.map((v) => v.name),
    cases: [...caseMap.values()],
    cells,
    reps,
    total,
    done,
    pass: all.filter((r) => outcome(r) === 'pass').length,
    fail: all.filter((r) => outcome(r) === 'fail').length,
    err: all.filter((r) => outcome(r) === 'error').length,
    retries: variants.reduce((x, v) => x + v.retries, 0),
    retryCost: variants.reduce((x, v) => x + v.retry_cost, 0),
    running: [...running].sort((a, b) => a.since - b.since || (a.seq ?? 0) - (b.seq ?? 0)),
    waiting: live?.waiting ?? [],
    waitingTotal: live?.waitingTotal ?? 0,
    idle: live?.idle ?? null,
    latest,
    cost: totalCost(variants),
    eta,
    etaFrom: prev ? prev.id : null,
    runners,
    models: live?.models ?? [],
  }
}

export function barParts({ pass, fail, err, run, total }: { pass: number; fail: number; err: number; run: number; total: number }) {
  return [
    ['p-pass', pass, 'passed'],
    ['p-fail', fail, 'failed'],
    ['p-err', err, 'errored'],
    ['p-run', run, 'running'],
    ['p-left', Math.max(0, total - pass - fail - err - run), 'left'],
  ] as const
}

export function dur(ms: number) {
  if (!isFinite(ms) || ms < 0) return '—'
  const s = Math.round(ms / 1000)
  if (s < 60) return `${s}s`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m}m ${String(s % 60).padStart(2, '0')}s`
  const h = Math.floor(m / 60)
  return `${h}h ${String(m % 60).padStart(2, '0')}m`
}

export function money(x: number) {
  return '$' + x.toLocaleString('en-US', { minimumFractionDigits: 2, maximumFractionDigits: 2 })
}

export function pct(x: number) {
  return `${Math.round(x * 100)}%`
}

const MON = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']
export function when(t: number) {
  const d = new Date(t)
  return `${MON[d.getUTCMonth()]} ${d.getUTCDate()} · ${clock(t, false)}`
}

export function clock(t: number, secs = true) {
  const d = new Date(t)
  const p = (n: number) => String(n).padStart(2, '0')
  return `${p(d.getUTCHours())}:${p(d.getUTCMinutes())}` + (secs ? `:${p(d.getUTCSeconds())}` : '')
}

export function niceMax(x: number, steps: number[]) {
  for (const s of steps) if (x <= s) return s
  return steps[steps.length - 1]
}

export const TIME_STEPS = [10e3, 20e3, 30e3, 60e3, 120e3, 180e3, 240e3, 300e3, 360e3, 480e3, 600e3, 900e3, 1200e3, 1800e3, 3600e3]
export const COST_STEPS = [0.01, 0.02, 0.05, 0.1, 0.2, 0.25, 0.5, 0.75, 1, 1.5, 2, 3, 5, 10, 20, 50, 100]
export function passFloor(xs: number[]) {
  return Math.max(0, Math.min(0.9, Math.floor(Math.min(1, ...xs) * 10 + 1e-9) / 10))
}

export function axisTime(ms: number) {
  return ms >= 60e3 ? `${Math.round(ms / 60e3)}m` : `${Math.round(ms / 1000)}s`
}

export function axisMoney(x: number) {
  return x >= 1 ? `$${x.toFixed(2)}` : `$${x.toFixed(2)}`
}

export type CheckUnit = { name: string; grade: string; weight: number; pass: boolean }
export type CheckRow = { id: string; name: string; grade: string; weight: number; pass: number; ran: number; marks: ('p' | 'f' | 'e' | 'n' | 'q')[] }
export type CheckTally = { pass: number; total: number; whole: boolean; grades: number; rows: CheckRow[] }

const unitMemo = new WeakMap<RunResult, CheckUnit[]>()

export function checkUnits(r: RunResult): CheckUnit[] {
  const hit = unitMemo.get(r)
  if (hit) return hit
  const gs = grades(r)
  const out: CheckUnit[] = []
  gs.forEach((g, i) => {
    const gw = g.weight ?? 1
    const gname = [g.type, g.metric || g.path].filter(Boolean).join(' ') || `grade ${i + 1}`
    if (g.checks?.length) for (const c of g.checks) out.push({ name: c.name, grade: gname, weight: gw * (c.weight ?? 1), pass: c.pass })
    else out.push({ name: gname, grade: gname, weight: gw, pass: g.pass })
  })
  if (!out.length) out.push({ name: 'grader', grade: 'grader', weight: 1, pass: r.pass })
  unitMemo.set(r, out)
  return out
}

const tallyMemo = new WeakMap<Cell, { n: number; t: CheckTally }>()

export function checkTally(c: Cell, reps = 0): CheckTally {
  const n = Math.max(reps, ...c.reps.map((x) => x.rep + 1))
  const hit = tallyMemo.get(c)
  if (hit && hit.n === n) return hit.t
  const rows = new Map<string, CheckRow>()
  const gnames = new Set<string>()
  let pass = 0
  let total = 0
  const sorted = [...c.reps].sort((a, b) => a.rep - b.rep)
  for (const r of sorted) {
    if (outcome(r) === 'error') continue
    for (const u of checkUnits(r)) {
      gnames.add(u.grade)
      const id = `${u.grade}\u0000${u.name}`
      let row = rows.get(id)
      if (!row) rows.set(id, (row = { id, name: u.name, grade: u.grade, weight: u.weight, pass: 0, ran: 0, marks: Array.from({ length: n }, () => 'q' as const) }))
      row.ran++
      if (u.pass) row.pass++
      row.marks[r.rep] = u.pass ? 'p' : 'f'
      total += u.weight
      if (u.pass) pass += u.weight
    }
  }
  const done = new Map(c.reps.map((r) => [r.rep, r]))
  for (const row of rows.values())
    for (let i = 0; i < n; i++) if (row.marks[i] === 'q' && done.has(i)) row.marks[i] = outcome(done.get(i)!) === 'error' ? 'e' : 'n'
  const ws = new Set([...rows.values()].map((r) => r.weight))
  const unit = ws.size === 1 ? [...ws][0] : 1
  if (unit > 0 && unit !== 1) {
    pass /= unit
    total /= unit
  }
  const whole = [pass, total].every((x) => Math.abs(x - Math.round(x)) < 1e-6)
  const t = { pass, total, whole, grades: gnames.size, rows: [...rows.values()] }
  tallyMemo.set(c, { n, t })
  return t
}

export function weighed(x: number, whole: boolean) {
  return whole ? String(Math.round(x)) : String(+x.toFixed(2))
}

export type ArmMetric = { sum: number; n: number }
export type ArmRow = { name: string; runtime: string; graded: number; calls: number; turns: number; rss: number; rssN: number; rssMax: number; conc: number; metrics: Record<string, ArmMetric> }

export function runtimeList(xs: (string | undefined)[]) {
  return [...new Set(xs.flatMap((x) => (x ?? '').split('+').map((y) => y.trim())).filter(Boolean))].sort()
}

export function armRows(v: RunView): ArmRow[] {
  return v.order.map((name) => {
    const row: ArmRow = { name, runtime: '', graded: 0, calls: 0, turns: 0, rss: 0, rssN: 0, rssMax: 0, conc: 0, metrics: {} }
    const rts: string[] = []
    const add = (k: string, x: number) => {
      const m = (row.metrics[k] ??= { sum: 0, n: 0 })
      m.sum += x
      m.n++
    }
    for (const c of v.cases) {
      for (const r of v.cells.get(cellKey(name, c.key))?.reps ?? []) {
        if (r.runtime) rts.push(r.runtime)
        if (r.peak_rss_mb) {
          row.rss += r.peak_rss_mb
          row.rssN++
          row.rssMax = Math.max(row.rssMax, r.peak_rss_mb)
        }
        row.conc = Math.max(row.conc, r.concurrency ?? 0)
        if (isError(r)) continue
        row.graded++
        row.calls += r.tool_call_count ?? 0
        row.turns += r.turns
        const named: Record<string, number> = { ...(r.metrics ?? {}) }
        for (const g of grades(r)) {
          if (g.metric) add(g.metric, g.score)
          Object.assign(named, g.metrics ?? {})
        }
        for (const [k, x] of Object.entries(named)) add(k, x)
      }
    }
    row.runtime = runtimeList(rts).join(' + ')
    return row
  })
}
