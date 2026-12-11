import { Fragment, useMemo } from 'react'
import { armRows, pct, weighed, type ArmRow, type RunView } from './stats'

type Col = { k: string; label: string; cell: (r: ArmRow) => { v: string; s?: string } }

const per = (x: number, n: number) => (n ? (x / n).toFixed(1) : '–')
const mb = (x: number) => (x >= 1024 ? `${(x / 1024).toFixed(2)} GB` : `${Math.round(x)} MB`)

export function RuntimeTag({ rt }: { rt?: string }) {
  return rt ? (
    <span className="rt-tag mono" data-rt={rt}>
      {rt}
    </span>
  ) : null
}

export default function ArmMetricsCard({ v }: { v: RunView }) {
  const rows = useMemo(() => armRows(v), [v])
  const shown = rows.filter((r) => r.graded || r.rssN || r.conc)
  if (!shown.length) return null
  const names = [...new Set(shown.flatMap((r) => Object.keys(r.metrics)))].sort()
  const cols: Col[] = []
  if (shown.some((r) => r.runtime)) cols.push({ k: 'runtime', label: 'Runtime', cell: (r) => ({ v: r.runtime || '–' }) })
  cols.push({ k: 'calls', label: 'Tool calls / rep', cell: (r) => ({ v: per(r.calls, r.graded) }) })
  cols.push({ k: 'turns', label: 'Turns / rep', cell: (r) => ({ v: per(r.turns, r.graded) }) })
  if (shown.some((r) => r.rssN)) {
    cols.push({ k: 'rss', label: 'Peak memory / rep', cell: (r) => ({ v: r.rssN ? mb(r.rss / r.rssN) : '–' }) })
    cols.push({ k: 'rssmax', label: 'Max memory', cell: (r) => ({ v: r.rssN ? mb(r.rssMax) : '–' }) })
  }
  if (shown.some((r) => r.conc)) cols.push({ k: 'conc', label: 'Concurrency', cell: (r) => ({ v: r.conc ? String(r.conc) : '–' }) })
  for (const n of names)
    cols.push({
      k: 'm:' + n,
      label: n,
      cell: (r) => {
        const m = r.metrics[n]
        if (!m?.n) return { v: '–' }
        const whole = Math.abs(m.sum - Math.round(m.sum)) < 1e-6
        return { v: pct(m.sum / m.n), s: `${weighed(m.sum, whole)}/${m.n}` }
      },
    })
  const grid = { gridTemplateColumns: `minmax(96px, 200px) repeat(${cols.length}, minmax(80px, 1fr))` }
  return (
    <div className="card runs am">
      <div className="card-t">
        <h2>Arm metrics</h2>
      </div>
      <div className="am-scroll">
        <div className="am-tbl" role="table" style={{ minWidth: 96 + cols.length * (80 + 12) }}>
          <div className="am-r am-th" role="row" style={grid}>
            <span role="columnheader">Variant</span>
            {cols.map((c) => (
              <span key={c.k} role="columnheader" title={c.label}>
                {c.label.split('_').map((w, i) => (
                  <Fragment key={i}>
                    {i > 0 && (
                      <>
                        _<wbr />
                      </>
                    )}
                    {w}
                  </Fragment>
                ))}
              </span>
            ))}
          </div>
          {shown.map((r) => (
            <div key={r.name} className="am-r" role="row" style={grid} data-v={r.name}>
              <span className="am-n" role="cell" title={r.name}>
                {r.name}
              </span>
              {cols.map((c) => {
                const x = c.cell(r)
                return (
                  <span key={c.k} className="am-c" role="cell" data-k={c.k}>
                    {c.k === 'runtime' && x.v !== '–' ? (
                      x.v.split(' + ').map((t) => <RuntimeTag key={t} rt={t} />)
                    ) : (
                      <>
                        <b className="mono">{x.v}</b>
                        {x.s && <span className="am-s mono">{x.s}</span>}
                      </>
                    )}
                  </span>
                )
              })}
            </div>
          ))}
        </div>
      </div>
    </div>
  )
}
