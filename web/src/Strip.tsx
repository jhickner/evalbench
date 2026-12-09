export type Dot = { v: number; hl?: boolean }

export default function Strip({ dots, left, right, band }: { dots: Dot[]; left: number; right: number; band?: [number, number] | null }) {
  const span = right - left || 1
  const f = (v: number) => Math.max(0, Math.min(1, (v - left) / span))
  const x = (v: number) => `calc(6px + (100% - 12px) * ${f(v).toFixed(4)})`
  const sorted = [...dots].sort((a, b) => Number(!!a.hl) - Number(!!b.hl))
  return (
    <div className="strip">
      <div className="strip-t" />
      {band && <div className="strip-b" style={{ left: x(Math.min(f(band[0]), f(band[1])) * span + left), width: `calc((100% - 12px) * ${Math.abs(f(band[1]) - f(band[0])).toFixed(4)})` }} />}
      {sorted.map((d, i) => (
        <div key={i} className={'strip-d' + (d.hl ? ' hl' : '')} style={{ left: x(d.v) }} />
      ))}
    </div>
  )
}

export function Legend({ band, thisLabel = 'leading variant' }: { band?: boolean; thisLabel?: string }) {
  return (
    <div className="legend">
      <span>
        <i className="lg-hl" />
        {thisLabel}
      </span>
      <span>
        <i className="lg-o" />
        other variants
      </span>
      {band && (
        <span>
          <i className="lg-band" />
          95% interval
        </span>
      )}
    </div>
  )
}
