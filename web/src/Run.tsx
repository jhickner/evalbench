import { useEffect, useMemo, useRef, useState } from 'react'
import { api } from './api'
import { Bar, Metric, scalesFor, useRunView, type Scales } from './Runs'
import { Legend } from './Strip'
import CompareCard from './Compare'
import ArmMetricsCard, { RuntimeTag } from './ArmMetrics'
import RunnersWindow, { RunnersToggle } from './RunnersWindow'
import { heatRamp, heatScale, passHeat, passRamp } from './heat'
import { barParts, cellKey, checkTally, clock, dur, errNote, graded, money, outcome, parseAt, perRep, pct, totalCost, weighed, when, type Cell, type CheckRow, type LiveModel, type RunView } from './stats'
import { go, Header, Level, link, Loading, TestLink, useSuite } from './ui'
import YAML from 'yaml'

function expDefaults(text: string | undefined) {
  const js = (text ? YAML.parse(text) : {}) ?? {}
  return { concurrency: Number(js.concurrency ?? 0) || 8 }
}

function VariantsCard({ v, sc }: { v: RunView; sc: Scales }) {
  const vs = v.variants
  const rows = v.order.map((n) => vs.find((x) => x.name === n)!)
  const descs = Object.fromEntries((v.run.arms ?? []).map((a) => [a.name, a.description ?? '']))
  const rts = Object.fromEntries((v.run.arms ?? []).map((a) => [a.name, a.runtime ?? '']))
  return (
    <div className="card runs">
      <div className="card-h">
        <div className="card-t">
          <h2>Variants</h2>
        </div>
        <Legend band thisLabel="this variant" />
      </div>
      <div className="rtable">
        <div className="rrow rhead">
          <div className="r-n">#</div>
          <div className="r-name">{v.live ? 'Variant · reps done' : 'Variant'}</div>
          <MetricHeadDetail sc={sc} />
          <div className="r-lead">Passed</div>
          <div className="r-tot">{v.live ? 'So far' : 'Total'}</div>
        </div>
        {rows.map((x, i) => (
          <div key={x.name} className="rrow vrow">
            <div className="r-n">{i + 1}</div>
            <div className="r-name">
              <div className="r-t">
                {x.name}
                {rts[x.name] && rts[x.name].split(' + ').map((t) => <RuntimeTag key={t} rt={t} />)}
                {descs[x.name] && <span className="r-d" title={descs[x.name]}>{descs[x.name]}</span>}
              </div>
              {v.live && (
                <div className="r-s r-prog">
                  <Bar pass={x.pass} fail={x.fail} err={x.err} run={x.running} total={x.total} width={140} />
                  <span className="mono">
                    {x.done}/{x.total}
                  </span>
                </div>
              )}
            </div>
            <Metric vs={vs} hl={x.name} sc={sc} kind="pass" bands />
            <Metric vs={vs} hl={x.name} sc={sc} kind="ms" />
            <Metric vs={vs} hl={x.name} sc={sc} kind="cost" />
            <div className="r-lead">
              <div className="r-t mono">
                {x.pass}/{x.done - x.err}
              </div>
              {(x.err > 0 || x.retries > 0) && (
                <div className="r-s">
                  {[x.err > 0 ? `${x.err} errored` : '', x.retries > 0 ? `${x.retries} retr${x.retries === 1 ? 'y' : 'ies'}` : ''].filter(Boolean).join(' · ')}
                </div>
              )}
            </div>
            <div className="r-tot">
              <div className="r-t mono">{money(x.cost)}</div>
              <div className="r-s mono">{v.live ? (x.running ? `${x.running} running` : '') : x.pass ? `${money(perRep(x.cost, x.pass))} / pass` : ''}</div>
            </div>
          </div>
        ))}
      </div>
    </div>
  )
}

function MetricHeadDetail({ sc }: { sc: Scales }) {
  const t = (ms: number) => (ms >= 60e3 ? `${Math.round(ms / 60e3)}m` : `${Math.round(ms / 1000)}s`)
  return (
    <>
      {(
        [
          ['Pass', pct(sc.pass), '100%'],
          ['Time / rep', t(sc.ms), '0'],
          ['Cost / rep', money(sc.cost), '$0'],
        ] as const
      ).map(([a, l, r]) => (
        <div key={a} className="m mh">
          <span className="mh-t">{a}</span>
          <span className="mh-a">
            <span>{l}</span>
            <span>{r}</span>
          </span>
        </div>
      ))}
    </>
  )
}

function LimitControl({ m, label, set }: { m: LiveModel; label: string; set: (n: number) => Promise<unknown> }) {
  const [want, setWant] = useState<{ n: number; at: number } | null>(null)
  const [text, setText] = useState<string | null>(null)
  const timer = useRef(0)
  useEffect(() => {
    if (want && m.limit === want.n) setWant(null)
  }, [m.limit, want])
  const cur = want && Date.now() - want.at < 10000 ? want.n : m.limit
  const send = (n: number) => {
    setWant({ n, at: Date.now() })
    clearTimeout(timer.current)
    timer.current = window.setTimeout(() => {
      set(n).catch((e) => {
        setWant(null)
        alert(e instanceof Error ? e.message : String(e))
      })
    }, 400)
  }
  const commit = () => {
    const n = parseInt(text ?? '', 10)
    setText(null)
    if (n >= 1 && n !== cur) send(n)
  }
  return (
    <span className="lim">
      <span className="lim-l">{label}</span>
      <span className="step">
        <button aria-label={`Fewer runners for ${m.id}`} disabled={cur <= 1} onClick={() => send(cur - 1)}>
          −
        </button>
        <input
          aria-label={`Runners for ${m.id}`}
          inputMode="numeric"
          value={text ?? String(cur)}
          onFocus={(e) => e.currentTarget.select()}
          onChange={(e) => setText(e.target.value.replace(/\D/g, ''))}
          onBlur={commit}
          onKeyDown={(e) => {
            if (e.key === 'Enter') e.currentTarget.blur()
            if (e.key === 'Escape') {
              setText(null)
              e.currentTarget.blur()
            }
          }}
        />
        <button aria-label={`More runners for ${m.id}`} onClick={() => send(cur + 1)}>
          +
        </button>
      </span>
    </span>
  )
}

function ProgressCard({ v, runners, desc, setLimit }: { v: RunView; runners: number; desc: (k: string) => string; setLimit?: (model: string, n: number) => Promise<unknown> }) {
  const [open, setOpen] = useState(() => localStorage.getItem('eb.runners') === '1')
  const toggle = () => {
    localStorage.setItem('eb.runners', open ? '0' : '1')
    setOpen(!open)
  }
  const t = v.total || 1
  const queued = Math.max(0, v.total - v.done - v.running.length)
  const nv = v.variants.length
  const nc = v.cases.length
  return (
    <div className="card runs progress">
      <div className="card-h">
        <div className="card-t">
          <h2>{v.live ? 'Progress' : 'Reps'}</h2>
          <span>
            {nv} variant{nv === 1 ? '' : 's'} × {nc} test{nc === 1 ? '' : 's'} × {v.reps} rep{v.reps === 1 ? '' : 's'} = {v.total} reps
          </span>
        </div>
        <div className="legend sq pl">
          {barParts({ pass: v.pass, fail: v.fail, err: v.err, run: v.running.length, total: v.total }).map(([c, n, l]) => (
            <span key={c}>
              <i className={c} />
              <b className="mono">{n}</b> {l}
            </span>
          ))}
        </div>
      </div>
      <Bar big pass={v.pass} fail={v.fail} err={v.err} run={v.running.length} total={v.total} />
      {v.live && <div className="stats">
        <div>
          <span className="st-l">Done</span>
          <span className="st-v">
            {v.done}/{v.total}
          </span>
          <span className="st-s">{pct(v.done / t)} of reps</span>
        </div>
        <div>
          <span className="st-l">Running</span>
          <span className="st-v">{v.running.length}</span>
          <RunnersToggle v={v} runners={runners} open={open} onToggle={toggle} />
          {setLimit && v.models.length > 0 && (
            <span className="lims">
              {v.models.map((m) => (
                <LimitControl key={m.id} m={m} label={v.models.length > 1 ? m.id : 'Limit'} set={(n) => setLimit(m.id, n)} />
              ))}
            </span>
          )}
        </div>
        <div>
          <span className="st-l">Queued</span>
          <span className="st-v">{queued}</span>
          {queued > 0 && (
            <span className="st-s">
              waiting for a <span className="rw-long">model </span>slot
            </span>
          )}
        </div>
        <div>
          <span className="st-l">Failed</span>
          <span className={'st-v' + (v.fail ? ' bad' : '')}>{v.fail}</span>
          <span className="st-s">
            {v.err} error{v.err === 1 ? '' : 's'}
          </span>
        </div>
        <div>
          <span className="st-l">Elapsed</span>
          <span className="st-v">{dur(v.at - v.started)}</span>
          <span className="st-s">since {clock(v.started)}</span>
        </div>
        <div>
          <span className="st-l">Est. left</span>
          <span className="st-v">{v.eta !== null ? `~${dur(v.eta).split(' ')[0]}` : '—'}</span>
        </div>
        <div>
          <span className="st-l">Cost so far</span>
          <span className="st-v">{money(v.cost)}</span>
        </div>
      </div>}
      {v.live && open && <RunnersWindow v={v} runners={runners} desc={desc} />}
    </div>
  )
}

function LatestCard({ v, desc }: { v: RunView; desc: (k: string) => string }) {
  return (
    <div className="card runs">
      <div className="card-t">
        <h2>Latest results</h2>
        <span>newest first</span>
      </div>
      <div className="tbl lt">
        <div className="tr th">
          <span className="w-at">At</span>
          <span className="w-res">Result</span>
          <span className="w-v">Variant</span>
          <span className="w-t">Test</span>
          <span className="w-r w-rr right">Rep</span>
        </div>
        {v.latest.map((r, i) => (
          <div key={i} className="tr">
            <span className="w-at mono">{clock(parseAt(r.at))}</span>
            <span className={'w-res' + (outcome(r) === 'pass' ? '' : ' bad')}>{outcome(r) === 'error' ? errNote(r) : outcome(r)}</span>
            <span className="w-v b">{r.arm}</span>
            <TestLink k={`${r.test}/${r.case_id}`} className="w-t">{desc(`${r.test}/${r.case_id}`) || r.case_id}</TestLink>
            <span className="w-r w-rr mono right">
              {r.rep + 1}/{v.reps}
            </span>
          </div>
        ))}
      </div>
    </div>
  )
}

type Mode = 'pass' | 'checks' | 'time' | 'cost'

const MODES: [Mode, string][] = [
  ['pass', 'Pass'],
  ['checks', 'Checks'],
  ['time', 'Mean time'],
  ['cost', 'Mean cost'],
]

function cellText(c: Cell, mode: Mode, reps = 0) {
  if (mode === 'time') return c.done ? dur(c.ms / c.done) : '–'
  if (mode === 'cost') return c.done ? money(perRep(c.cost, c.done)) : '–'
  if (!c.done) return '–'
  if (!graded(c)) return c.err === 1 ? 'error' : `${c.err} errors`
  const err = c.err ? ` +${c.err}e` : ''
  if (mode === 'checks') {
    const t = checkTally(c, reps)
    return `${weighed(t.pass, t.whole)}/${weighed(t.total, t.whole)}` + err
  }
  return `${c.pass}/${graded(c)}` + err
}

const PAGE = 200

function CheckPanel({ v, cellId, onClose, onOpen }: { v: RunView; cellId: string; onClose: () => void; onOpen: () => void }) {
  const cell = v.cells.get(cellId)!
  const cs = v.cases.find((c) => c.key === cell.key)
  const t = checkTally(cell, v.reps)
  const [q, setQ] = useState('')
  const [shown, setShown] = useState(PAGE)
  const listRef = useRef<HTMLDivElement>(null)
  useEffect(() => {
    setQ('')
    setShown(PAGE)
    listRef.current?.scrollTo(0, 0)
  }, [cellId])
  useEffect(() => {
    const k = (e: KeyboardEvent) => e.key === 'Escape' && onClose()
    addEventListener('keydown', k)
    return () => removeEventListener('keydown', k)
  }, [onClose])
  const rate = (r: CheckRow) => (r.ran ? r.pass / r.ran : 1)
  const rows = useMemo(() => [...t.rows].sort((a, b) => rate(a) - rate(b) || a.name.localeCompare(b.name)), [t])
  const needle = q.trim().toLowerCase()
  const hits = needle ? rows.filter((r) => r.name.toLowerCase().includes(needle) || (t.grades > 1 && r.grade.toLowerCase().includes(needle))) : rows
  const failing = rows.filter((r) => r.pass < r.ran).length
  return (
    <aside className="ckpanel card" role="dialog" aria-label="Checks" data-cell={`${cell.variant}|${cell.key}`}>
      <div className="ckp-h">
        <div className="ckp-t">
          <h2 title={cs?.description || cell.key}>{cs?.description || cs?.id || cell.key}</h2>
          <span className="mono muted">{cs?.description ? `${cs.id} × ${cell.variant}` : `× ${cell.variant}`}</span>
        </div>
        <button className="ckp-x" aria-label="Close" onClick={onClose}>
          <svg width="14" height="14" viewBox="0 0 14 14">
            <path d="M3 3L11 11M11 3L3 11" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
          </svg>
        </button>
      </div>
      <div className="ckp-sum">
        <span className="ckp ckp-all" style={passHeat(t.pass, t.total) ?? undefined}>
          {weighed(t.pass, t.whole)}/{weighed(t.total, t.whole)}
        </span>
        <span className="ckp-n">
          {t.total ? pct(t.pass / t.total) : '–'} · {rows.length} check{rows.length === 1 ? '' : 's'} · {failing} failing · {graded(cell)}/{v.reps} rep{v.reps === 1 ? '' : 's'} graded{cell.err ? ` · ${cell.err} errored` : ''}
        </span>
      </div>
      {rows.length > 8 && (
        <label className="tsearch ckp-q">
          <svg width="12" height="12" viewBox="0 0 12 12">
            <circle cx="5" cy="5" r="3.5" fill="none" stroke="#5E6269" strokeWidth="1.3" />
            <path d="M7.7 7.7L10.5 10.5" stroke="#5E6269" strokeWidth="1.3" strokeLinecap="round" />
          </svg>
          <input type="search" aria-label="Filter checks" placeholder="Filter checks" value={q} onChange={(e) => (setQ(e.target.value), setShown(PAGE))} />
          {needle && <span className="tagf-n">{hits.length} of {rows.length}</span>}
        </label>
      )}
      <div className="ckp-list" ref={listRef}>
        {hits.slice(0, shown).map((r) => (
          <div key={r.id} className="ckp-r" data-check={r.name}>
            <span className="ckp-name">
              <span className="mono" title={r.name}>{r.name}</span>
              {(t.grades > 1 || r.weight !== 1) && (
                <span className="muted">
                  {[t.grades > 1 && r.grade !== r.name ? r.grade : '', r.weight !== 1 ? `weight ${weighed(r.weight, Number.isInteger(r.weight))}` : ''].filter(Boolean).join(' · ')}
                </span>
              )}
            </span>
            <span className="ckp ckp-rate" style={passHeat(r.pass, r.ran) ?? undefined} title={r.ran ? pct(r.pass / r.ran) : undefined}>
              {r.pass}/{r.ran}
            </span>
            <span className="ckp-by">
              {r.marks.map((m, i) => (
                <i key={i} className={'bym ' + m} title={`rep ${i + 1}: ${m === 'p' ? 'pass' : m === 'f' ? 'fail' : m === 'e' ? 'error' : m === 'n' ? 'not run' : 'pending'}`} />
              ))}
            </span>
          </div>
        ))}
        {!hits.length && <div className="empty">{rows.length ? 'No matching checks' : 'No graded reps'}</div>}
        {hits.length > shown && (
          <button className="btn sm ckp-more" onClick={() => setShown(shown + PAGE)}>
            Show {Math.min(PAGE, hits.length - shown)} more of {hits.length - shown}
          </button>
        )}
      </div>
      <div className="ckp-f">
        <button className="btn" onClick={onOpen}>
          Open cell
        </button>
      </div>
    </aside>
  )
}

function RepDots({ c, reps }: { c: Cell; reps: number }) {
  const out = []
  const doneReps = new Map(c.reps.map((r) => [r.rep, r]))
  let run = c.running
  for (let i = 0; i < reps; i++) {
    const r = doneReps.get(i)
    if (r) out.push(<i key={i} className={outcome(r) === 'pass' ? 'rd-p' : outcome(r) === 'error' ? 'rd-e' : 'rd-f'} />)
    else if (run > 0) {
      run--
      out.push(<i key={i} className="rd-r" />)
    } else out.push(<i key={i} className="rd-q" />)
  }
  return <span className="repdots">{out}</span>
}

function Matrix({ v, onCell }: { v: RunView; onCell: (variant: string, key: string) => void }) {
  const [mode, setMode] = useState<Mode>('pass')
  const [pick, setPick] = useState('')
  const panel = !v.live && mode === 'checks' && v.cells.has(pick) ? pick : ''
  const order = v.order
  const failedReps = (k: string) => order.reduce((n, vn) => n + ((c) => (c ? c.done - c.pass - c.err : 0))(v.cells.get(cellKey(vn, k))), 0)
  const status = (k: string) => {
    const cs = order.map((vn) => v.cells.get(cellKey(vn, k))!)
    if (cs.some((c) => c.running)) return 'running'
    if (cs.every((c) => c.done >= c.total)) return 'done'
    if (cs.every((c) => !c.done)) return 'queued'
    return 'partial'
  }
  const rows = v.live ? v.cases : [...v.cases].sort((a, b) => failedReps(b.key) - failedReps(a.key))
  const cols = order.length
  const modes: Mode[] = v.live ? ['pass'] : MODES.map((m) => m[0])
  const textW = Math.max(0, ...v.cases.flatMap((c) => order.map((vn) => ((cell) => (!cell.done && !cell.running ? 44 : Math.max(...modes.map((m) => cellText(cell, m, v.reps).length)) * 8.4))(v.cells.get(cellKey(vn, c.key))!))))
  const minW = Math.ceil(Math.max(46, 9 + Math.max(...order.map((n) => n.length)) * 8, 10 + textW))
  const all = v.cases.flatMap((c) => order.map((vn) => v.cells.get(cellKey(vn, c.key))!)).filter((c) => c.done)
  const heat = mode === 'time' ? heatScale(all.map((c) => c.ms / c.done)) : mode === 'cost' ? heatScale(all.map((c) => perRep(c.cost, c.done))) : null
  return (
    <div className="card runs">
      <div className="card-h">
        <div className="card-t">
          <h2>Tests × variants</h2>
          <span>{mode === 'time' && !v.live ? 'mean time per rep' : mode === 'cost' && !v.live ? 'mean cost per rep' : mode === 'checks' && !v.live ? 'checks passed / checks run' : 'passed / graded'}</span>
        </div>
        {v.live ? (
          <div className="legend dots">
            <span>
              <i className="rd-p" />
              passed
            </span>
            <span>
              <i className="rd-f" />
              failed
            </span>
            <span>
              <i className="rd-e" />
              errored
            </span>
            <span>
              <i className="rd-r" />
              running
            </span>
            <span>
              <i className="rd-q" />
              queued
            </span>
          </div>
        ) : (
          <div className="mx-tools">
            {heat ? (
              <span className="hkey mono">
                {mode === 'time' ? dur(heat.lo) : money(heat.lo)}
                <i style={{ background: heatRamp }} />
                {mode === 'time' ? dur(heat.hi) : money(heat.hi)}
              </span>
            ) : (mode === 'pass' || mode === 'checks') && all.length > 0 && (
              <span className="hkey mono">
                0%
                <i style={{ background: passRamp }} />
                100%
              </span>
            )}
            <div className="seg">
              {MODES.map(([m, label]) => (
                <button key={m} className={m === mode ? 'on' : ''} onClick={() => setMode(m)}>
                  {label}
                </button>
              ))}
            </div>
          </div>
        )}
      </div>
      <div className="mx-scroll">
        <div className="mx" style={{ gridTemplateColumns: `minmax(${innerWidth < 600 ? 120 : 150}px, 280px) minmax(0, 1fr) repeat(${cols}, minmax(${minW}px, ${Math.max(minW, 112)}px))` }}>
          <div className="mx-h mx-l">Test</div>
          {order.map((n) => (
            <div key={n} className="mx-h" title={v.run.arms?.find((a) => a.name === n)?.description || undefined}>
              {n}
            </div>
          ))}
          {rows.map((c) => {
            const st = v.live ? status(c.key) : 'done'
            return (
              <div key={c.key} className="mx-r">
                <div className="mx-l mx-name">
                  <span className="mx-t">
                    <TestLink k={c.key}>{c.description || c.id}</TestLink>
                    <Level value={c.difficulty} />
                    {v.live && st !== 'done' && st !== 'partial' && <em className={st}> {st}</em>}
                  </span>
                  <TestLink k={c.key} className="mono muted">{c.id}</TestLink>
                </div>
                {order.map((vn) => {
                  const cell = v.cells.get(cellKey(vn, c.key))!
                  const queued = !cell.done && !cell.running
                  const active = cell.running > 0
                  const id = cellKey(vn, c.key)
                  const tint = active || !cell.done ? null : mode === 'pass' ? passHeat(cell.pass, graded(cell)) : mode === 'checks' ? ((t) => passHeat(t.pass, t.total))(checkTally(cell, v.reps)) : heat?.style(mode === 'time' ? cell.ms / cell.done : perRep(cell.cost, cell.done)) ?? null
                  return (
                    <button
                      key={vn}
                      data-cell={`${vn}|${c.key}`}
                      className={'mx-c' + (queued ? ' q' : '') + (active ? ' act' : '') + (tint ? ' f' : '') + (cell.done && !graded(cell) && (mode === 'pass' || mode === 'checks') ? ' e' : '') + (panel === id ? ' sel' : '')}
                      style={tint ?? undefined}
                      onClick={() => !queued && (!v.live && mode === 'checks' ? setPick(panel === id ? '' : id) : onCell(vn, c.key))}
                      disabled={queued}
                      title={`${c.id} × ${vn}` + (cell.err ? ` · ${cell.err} errored` : '') + (cell.retries ? ` · ${cell.retries} retr${cell.retries === 1 ? 'y' : 'ies'}` : '')}
                    >
                      {queued ? 'queued' : active ? <><span>{graded(cell) ? `${cell.pass}/${graded(cell)}` : '–'}</span><RepDots c={cell} reps={v.reps} /></> : cellText(cell, mode, v.reps)}
                    </button>
                  )
                })}
              </div>
            )
          })}
        </div>
      </div>
      {panel && <CheckPanel v={v} cellId={panel} onClose={() => setPick('')} onOpen={() => ((c) => onCell(c.variant, c.key))(v.cells.get(panel)!)} />}
    </div>
  )
}

export default function RunPage({ exp, id, query }: { exp: string; id: number; query: URLSearchParams }) {
  const { p, s, runs, model, reload } = useSuite()
  const summary = runs.find((r) => r.exp === exp && r.id === id)
  const { view, err } = useRunView(exp, id, summary?.status)
  const ex = model.experiments.find((e) => e.slug === exp)
  const def = useMemo(() => expDefaults(ex?.file.text), [ex])
  const sc = useMemo(() => (view ? scalesFor([view.variants], true) : null), [view])
  const [stopping, setStopping] = useState(false)
  const [retrying, setRetrying] = useState(false)
  if (err) return <div className="page"><div className="error">{err}</div></div>
  if (!view || !sc) return <Loading />
  const v = view
  const desc = (k: string) => v.cases.find((c) => c.key === k)?.description ?? ''
  const nv = v.variants.length
  const models = [...new Set((v.run.arms ?? []).map((a) => a.model).filter(Boolean))]
  const total = totalCost(v.variants)
  return (
    <div className="page">
      <Header
        title={`Run #${v.run.id}${v.run.label ? ` · ${v.run.label}` : ''}`}
        badge={
          <>
            {v.live && (
              <span className="badge run">
                <i />
                running
              </span>
            )}
            {!v.live && v.run.status === 'stopped' && <span className="badge stop">stopped</span>}
            {query.get('stress') && <span className="fake-tag">Fake data · layout test</span>}
          </>
        }
        sub={
          <span className="sans">
            {[when(v.started), ...(models.length === 1 ? models : models.length ? [`${models.length} models`] : []), `${nv} variant${nv === 1 ? '' : 's'}`, `${v.cases.length} test${v.cases.length === 1 ? '' : 's'}`, `${v.reps} rep${v.reps === 1 ? '' : 's'} each`, ...(v.live ? [] : [money(total + v.retryCost)]), ...(v.retries ? [`${v.retries} retr${v.retries === 1 ? 'y' : 'ies'} (${money(v.retryCost)})`] : []), ...(v.run.ref ? [`${v.run.ref}${v.run.commit ? ' ' + v.run.commit.slice(0, 7) : ''}`] : [])].join(' · ')}
          </span>
        }
        actions={
          <>
            {!v.live && v.run.status !== 'running' && v.err > 0 && !query.get('stress') && (
              <button
                className="btn"
                disabled={retrying}
                onClick={async () => {
                  if (!confirm(`Rerun the ${v.err} errored rep${v.err === 1 ? '' : 's'} of run #${v.run.id}? Their new results replace the errors in this run.`)) return
                  setRetrying(true)
                  try {
                    await api.retry(p, s, exp, v.run.id)
                    await new Promise((r) => setTimeout(r, 800))
                    await reload()
                  } catch (e) {
                    alert(e instanceof Error ? e.message : String(e))
                  }
                  setRetrying(false)
                }}
              >
                {retrying ? 'Starting…' : `Retry ${v.err} errored`}
              </button>
            )}
            {v.live && (
              <button
                className="btn danger"
                disabled={stopping}
                onClick={async () => {
                  setStopping(true)
                  try {
                    await api.stop(p, s, exp)
                    await new Promise((r) => setTimeout(r, 1500))
                    await reload()
                  } catch (e) {
                    alert(e instanceof Error ? e.message : String(e))
                    setStopping(false)
                  }
                }}
              >
                {stopping ? 'Stopping…' : 'Stop run'}
              </button>
            )}
          </>
        }
      />
      <ProgressCard v={v} runners={v.runners || def.concurrency * nv} desc={desc} setLimit={v.live && !query.get('stress') ? (m, n) => api.concurrency(p, s, exp, m, n) : undefined} />
      <VariantsCard v={v} sc={sc} />
      <CompareCard v={v} />
      <ArmMetricsCard v={v} />
      {v.live && <LatestCard v={v} desc={desc} />}
      <Matrix v={v} onCell={(vn, key) => go(link('p', p, 's', s, 'runs', exp, id, vn, ...key.split('/')) + (query.get('stress') ? `?stress=${query.get('stress')}` : ''))} />
    </div>
  )
}
