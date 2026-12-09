type Stop = [number, number, number, number]

const PASS: Stop[] = [
  [0, 0.73, 0.12, 27],
  [0.5, 0.965, 0.003, 27],
  [0.5001, 0.965, 0.003, 155],
  [1, 0.76, 0.11, 155],
]

function at(stops: Stop[], t: number) {
  const x = Math.min(1, Math.max(0, t))
  let i = 1
  while (i < stops.length - 1 && x > stops[i][0]) i++
  const [a, b] = [stops[i - 1], stops[i]]
  const f = (x - a[0]) / (b[0] - a[0] || 1)
  return [1, 2, 3].map((k) => a[k] + (b[k] - a[k]) * f)
}

const css = ([l, c, h]: number[]) => `oklch(${l.toFixed(3)} ${c.toFixed(3)} ${h.toFixed(1)})`

export function passHeat(pass: number, done: number) {
  if (!done) return null
  const r = pass / done
  return { background: css(at(PASS, r)), color: '#111214', fontWeight: 500 }
}

export function heatScale(xs: number[]) {
  const v = xs.filter((x) => Number.isFinite(x) && x > 0)
  if (!v.length) return null
  const lo = Math.min(...v)
  const hi = Math.max(...v)
  const t = (x: number) => (hi > lo ? (x - lo) / (hi - lo) : 0)
  return { lo, hi, t, style: (x: number) => ({ background: css(at(PASS, 1 - t(x))), color: '#111214', fontWeight: 500 }) }
}

export const heatRamp = `linear-gradient(in oklab 90deg, ${[...PASS].reverse().map((s) => `${css(s.slice(1))} ${+((1 - s[0]) * 100).toFixed(2)}%`).join(', ')})`

export const passRamp = `linear-gradient(in oklab 90deg, ${PASS.map((s) => `${css(s.slice(1))} ${+(s[0] * 100).toFixed(2)}%`).join(', ')})`
