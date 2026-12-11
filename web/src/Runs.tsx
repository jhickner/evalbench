import { useEffect, useMemo, useState } from 'react'
import YAML from 'yaml'
import { api, type LiveRunner, type RunDetail, type RunResult, type RunSummary } from './api'
import Strip, { Legend } from './Strip'
import {
  axisMoney,
  axisTime,
  barParts,
  COST_STEPS,
  dur,
  money,
  niceMax,
  outcome,
  parseAt,
  passFloor,
  pct,
  rank,
  runtimeList,
  runView,
  summaryStats,
  TIME_STEPS,
  totalCost,
  when,
  type LiveInfo,
  type RunningRep,
  type RunView,
  type VStat,
} from './stats'
import { Header, link, Loading, useSuite } from './ui'
import { RuntimeTag } from './ArmMetrics'
import { caseTitle } from './yamlx'

export function stressDetail(d: RunDetail, spec: string): RunDetail {
  const [nv, nr] = spec.split('x').map(Number)
  const names = 'A B C D E F G H I J K L M N O P Q R S T'.split(' ').slice(0, nv || 15)
  const reps = nr || 10
  const byCase = new Map<string, RunResult[]>()
  for (const r of d.results) byCase.set(`${r.test}/${r.case_id}`, [...(byCase.get(`${r.test}/${r.case_id}`) ?? []), r])
  let seed = 7
  const rnd = () => ((seed = (seed * 16807) % 2147483647) / 2147483647)
  const t0 = parseAt(d.run.started)
  const span = parseAt(d.run.finished) - t0
  const results: RunResult[] = []
  for (const [, rs] of byCase)
    names.forEach((n, vi) => {
      for (let rep = 0; rep < reps; rep++) {
        const src = rs[Math.floor(rnd() * rs.length)]
        const end = t0 + span * ((vi * reps + rep + rnd()) / (names.length * reps))
        results.push({ ...src, arm: n, rep, variant_hash: `fake${vi}`, at: new Date(end).toISOString(), src: { run_id: src.run_id, variant_hash: src.variant_hash, case_hash: src.case_hash, rep: src.rep } })
      }
    })
  const arms = names.map((n) => {
    const rs = results.filter((r) => r.arm === n)
    const cost = rs.reduce((x, r) => x + r.cost_usd, 0)
    const ms = rs.reduce((x, r) => x + r.latency_ms, 0)
    return { name: n, label: '', model: '', hash: n, jobs: rs.length, cached: 0, pass: rs.filter((r) => outcome(r) === 'pass').length, errors: rs.filter((r) => outcome(r) === 'error').length, turns: 0, latency_ms: ms, latency_all: ms, p50_ms: 0, cost_usd: cost, cost_all: cost, priced: true, k: reps }
  })
  return { ...d, run: { ...d.run, id: 99, label: 'stress-layout', arms }, results }
}

const runs = new Map<string, RunDetail>()

function prevTimes(all: (RunSummary & { exp: string })[], exp: string, id: number) {
  const r = all.find((x) => x.exp === exp && x.id < id && x.status === 'done' && (x.arms?.length ?? 0) > 0)
  if (!r) return undefined
  return { id: r.id, ms: Object.fromEntries((r.arms ?? []).map((a) => [a.name, a.mean_ms ?? (a.jobs ? a.latency_ms / a.jobs : 0)])) }
}

function liveRep(r: LiveRunner): RunningRep {
  const t = (s?: string) => (s ? Date.parse(s) : NaN)
  return {
    arm: r.arm,
    test: r.test,
    case_id: r.case,
    rep: r.rep,
    since: t(r.slot_at ?? r.since ?? r.queued_at),
    step: r.step,
    limit: r.timeout ? r.timeout * 1000 : undefined,
    seq: r.seq,
    place: r.place,
    state: r.state,
    model: r.model,
    tool: r.tool,
    check: r.check,
    turn: r.turn,
    maxTurns: r.max_turns,
    queued: r.queued_at ? t(r.queued_at) : undefined,
  }
}

export function useRunView(exp: string, id: number, status?: string) {
  const { p, s, model, runs: all } = useSuite()
  const ck = `${p}/${s}/${exp}/${id}`
  const [detail, setDetail] = useState<RunDetail | null>(() => (status !== 'running' ? (runs.get(ck) ?? null) : null))
  const [live, setLive] = useState<LiveInfo | undefined>(undefined)
  const prev = useMemo(() => prevTimes(all, exp, id), [all, exp, id])
  const [err, setErr] = useState('')
  useEffect(() => {
    let stop = false
    let t = 0
    let loaded = false
    const hit = runs.get(ck)
    if (hit && status !== 'running') {
      setDetail(hit)
      setLive(undefined)
      return
    }
    const load = async () => {
      try {
        const [d, st] = await Promise.all([api.run(p, s, exp, id), api.live(p, s, exp)])
        if (stop) return
        loaded = true
        const running = d.run.status === 'running'
        if (!running) {
          runs.delete(ck)
          runs.set(ck, d)
          if (runs.size > 6) runs.delete(runs.keys().next().value!)
        }
        const l = st.live
        if (!running) setLive(undefined)
        else if (l && l.run_id === id)
          setLive({
            totals: Object.fromEntries((l.arms ?? []).map((a) => [a.name, a.total])),
            running: Object.values(l.runners ?? {}).map(liveRep),
            waiting: (l.waiting ?? []).map(liveRep),
            waitingTotal: l.waiting_total ?? 0,
            idle: l.idle,
            cases: l.cases ?? [],
            runners: l.runner_limit,
            models: l.models ?? [],
            redo: (l.redo ?? []).map((x) => `${x.arm}/${x.test}/${x.case}/${x.rep}`),
          })
        setDetail(d)
        if (running) t = window.setTimeout(load, 3000)
      } catch (e) {
        if (stop) return
        if (!loaded) setErr(String(e))
        else t = window.setTimeout(load, 3000)
      }
    }
    load()
    return () => {
      stop = true
      clearTimeout(t)
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [p, s, exp, id, status])
  const view = useMemo(() => {
    if (!detail) return null
    const stress = new URLSearchParams(location.hash.split('?')[1] ?? '').get('stress')
    const v = runView(stress ? stressDetail(detail, stress) : detail, live && { ...live, prev })
    const idx = new Map(model.cases.map((c, i) => [`${c.test}/${c.id}`, i]))
    v.cases.sort((a, b) => (idx.get(a.key) ?? 1e9) - (idx.get(b.key) ?? 1e9) || a.key.localeCompare(b.key))
    for (const c of v.cases) {
      const m = model.cases.find((x) => `${x.test}/${x.id}` === c.key)
      if (m) {
        c.description = caseTitle(m)
        c.difficulty = m.difficulty || undefined
      }
    }
    return v
  }, [detail, live, model, prev])
  return { view, detail, err }
}

export type Scales = { pass: number; ms: number; cost: number }

export function scalesFor(vs: VStat[][], bands?: boolean) {
  const flat = vs.flat().filter((v) => v.done)
  return {
    pass: passFloor(flat.flatMap((v) => (bands ? [v.pass_rate, v.ci[0]] : [v.pass_rate]))),
    ms: niceMax(Math.max(1, ...flat.map((v) => v.ms_rep)), TIME_STEPS),
    cost: niceMax(Math.max(0.01, ...flat.map((v) => v.cost_rep)), COST_STEPS),
  }
}

export function Metric({ vs, hl, sc, kind, bands }: { vs: VStat[]; hl: string; sc: Scales; kind: 'pass' | 'ms' | 'cost'; bands?: boolean }) {
  const done = vs.filter((v) => v.done)
  const val = (v: VStat) => (kind === 'pass' ? v.pass_rate : kind === 'ms' ? v.ms_rep : v.cost_rep)
  const left = kind === 'pass' ? sc.pass : kind === 'ms' ? sc.ms : sc.cost
  const me = done.find((v) => v.name === hl)
  const text = !me ? '—' : kind === 'pass' ? pct(me.pass_rate) : kind === 'ms' ? dur(me.ms_rep) : money(me.cost_rep)
  return (
    <div className={'m m-' + kind} data-l={kind === 'pass' ? 'pass' : kind === 'ms' ? 'time' : 'cost'}>
      <Strip
        dots={done.map((v) => ({ v: val(v), hl: v.name === hl }))}
        left={left}
        right={kind === 'pass' ? 1 : 0}
        band={bands && kind === 'pass' && me ? me.ci : null}
      />
      <span className="m-v">{text}</span>
    </div>
  )
}

export function MetricHead({ sc }: { sc: Scales }) {
  return (
    <>
      <div className="m mh">
        <span className="mh-t">Pass</span>
        <span className="mh-a">
          <span>{pct(sc.pass)}</span>
          <span>100%</span>
        </span>
      </div>
      <div className="m mh">
        <span className="mh-t">Time / rep</span>
        <span className="mh-a">
          <span>{axisTime(sc.ms)}</span>
          <span>0</span>
        </span>
      </div>
      <div className="m mh">
        <span className="mh-t">Cost / rep</span>
        <span className="mh-a">
          <span>{axisMoney(sc.cost)}</span>
          <span>$0</span>
        </span>
      </div>
    </>
  )
}

export function Bar({ pass, fail, err, run, total, width, big }: { pass: number; fail: number; err: number; run: number; total: number; width?: number; big?: boolean }) {
  const parts = barParts({ pass, fail, err, run, total })
  const t = Math.max(1, total, pass + fail + err + run)
  return (
    <div className={big ? 'bigprog' : 'prog'} style={width ? { width } : undefined} role="img" aria-label={parts.map(([, n, l]) => `${n} ${l}`).join(', ')}>
      {parts.slice(0, 4).map(([c, n]) => (n > 0 ? <i key={c} className={c} style={{ width: `${(n / t) * 100}%` }} /> : null))}
    </div>
  )
}

function runMeta(r: RunSummary, vs: VStat[]) {
  const reps = Math.max(1, ...(r.arms ?? []).map((a) => a.k ?? 1))
  const jobs = Math.max(0, ...(r.arms ?? []).map((a) => a.jobs))
  const cases = Math.round(jobs / reps)
  if (r.cases?.length) return [when(parseAt(r.started)), `re-run of ${r.cases.map((c) => c.slice(c.indexOf('/') + 1)).join(', ')} × ${vs.map((v) => v.name).join(', ')}`].join(' · ')
  const parts = [when(parseAt(r.started)), `${cases} × ${reps}`, `${vs.length} variant${vs.length === 1 ? '' : 's'}`]
  if (r.tags?.length) parts.push(`tags: ${r.tags.join(', ')}`)
  return parts.join(' · ')
}

function RunRow({ r, sc, view, href }: { r: RunSummary & { exp: string }; sc: Scales; view: RunView | null; href: string }) {
  const live = !!view?.live
  const vs = live ? view!.variants : summaryStats(r)
  const ranked = rank(vs.filter((v) => v.done))
  const lead = ranked[0]
  const total = totalCost(vs)
  const elapsed = (r.finished ? parseAt(r.finished) : Date.now()) - parseAt(r.started)
  return (
    <a className={'rrow' + (live ? ' live' : '')} href={href}>
      <div className="r-n">#{r.id}</div>
      <div className="r-name">
        <div className="r-t">
          <span className="r-l">{r.label || r.exp}</span>
          {runtimeList((r.arms ?? []).map((a) => a.runtime)).map((t) => (
            <RuntimeTag key={t} rt={t} />
          ))}
          {live && (
            <span className="badge run">
              <i />
              running
            </span>
          )}
          {!live && r.status === 'stopped' && <span className="badge stop">stopped</span>}
        </div>
        {live ? (
          <div className="r-s r-prog">
            <Bar pass={view!.pass} fail={view!.fail} err={view!.err} run={view!.running.length} total={view!.total} width={120} />
            <span>
              {view!.done}/{view!.total} reps · {[view!.fail ? `${view!.fail} failed` : '', view!.err ? `${view!.err} errored` : '', !view!.fail && !view!.err ? `${view!.running.length} running` : ''].filter(Boolean).join(' · ')}
            </span>
          </div>
        ) : (
          <div className="r-s" title={runMeta(r, vs)}>{runMeta(r, vs)}</div>
        )}
      </div>
      <Metric vs={vs} hl={lead?.name ?? ''} sc={sc} kind="pass" />
      <Metric vs={vs} hl={lead?.name ?? ''} sc={sc} kind="ms" />
      <Metric vs={vs} hl={lead?.name ?? ''} sc={sc} kind="cost" />
      <div className="r-lead">
        <div className="r-t">{lead?.name ?? '—'}</div>
        <div className="r-s mono">{lead ? `${lead.pass}/${lead.done}${live ? ' so far' : ''}` : ''}</div>
      </div>
      <div className="r-tot">
        <div className="r-t mono">{money(total)}</div>
        <div className="r-s mono">{live ? (view!.eta !== null ? `~${dur(view!.eta).split(' ')[0]} left` : '') : dur(elapsed)}</div>
      </div>
    </a>
  )
}

function LiveRow({ r, sc, href }: { r: RunSummary & { exp: string }; sc: Scales; href: string }) {
  const { view } = useRunView(r.exp, r.id, r.status)
  return <RunRow r={r} sc={sc} view={view} href={href} />
}

function NewRun() {
  const { p, s, model, reload } = useSuite()
  const [busy, setBusy] = useState(false)
  const ex = model.experiments[0]
  if (!ex) return null
  const js = YAML.parse(ex.file.text) ?? {}
  const reps = Number(js.repeats ?? 1) || 1
  const tests: string[] | null = Array.isArray(js.tests) ? js.tests : null
  const nc = model.cases.filter((c) => !tests || tests.includes(c.test)).length
  const n = ex.variants.length * nc * reps
  return (
    <button
      className="btn primary"
      disabled={busy}
      onClick={async () => {
        if (!confirm(`Start a run of ${ex.slug}: ${ex.variants.length} variants × ${nc} tests × ${reps} reps = ${n} reps?`)) return
        setBusy(true)
        try {
          await api.start(p, s, ex.slug)
          await new Promise((r) => setTimeout(r, 800))
          await reload()
        } catch (e) {
          alert(e instanceof Error ? e.message : String(e))
        }
        setBusy(false)
      }}
    >
      {busy ? 'Starting…' : 'New run'}
    </button>
  )
}

export function RunList() {
  const { p, s, runs } = useSuite()
  const sc = useMemo(() => scalesFor(runs.map(summaryStats)), [runs])
  return (
    <div className="page">
      <Header title="Runs" actions={<NewRun />} />
      <div className="card runs">
        <div className="card-h">
          <div className="card-t">
            <h2>Runs</h2>
          </div>
          <Legend />
        </div>
        <div className="rtable">
          <div className="rrow rhead">
            <div className="r-n">#</div>
            <div className="r-name">Run</div>
            <MetricHead sc={sc} />
            <div className="r-lead">Leader</div>
            <div className="r-tot">Total</div>
          </div>
          {runs.map((r) => {
            const href = link('p', p, 's', s, 'runs', r.exp, r.id)
            return r.status === 'running' ? (
              <LiveRow key={r.exp + r.id} r={r} sc={sc} href={href} />
            ) : (
              <RunRow key={r.exp + r.id} r={r} sc={sc} view={null} href={href} />
            )
          })}
          {!runs.length && <div className="empty">No runs yet.</div>}
        </div>
      </div>
    </div>
  )
}

export { Loading }
