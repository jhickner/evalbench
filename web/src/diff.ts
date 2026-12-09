export type DiffItem = { key: string; desc: string; value: Record<string, unknown> }
export type Seg = { t: string; k: 'same' | 'add' | 'del' }
export type Shown =
  | { kind: 'segs'; segs: Seg[] }
  | { kind: 'chip'; text: string }
  | { kind: 'plain'; text: string }
  | { kind: 'removed'; text: string }
export type Entry = {
  path: string
  group: string
  label: string
  type: 'scalar' | 'flag' | 'member' | 'record' | 'missing'
  shown: Shown
  record?: [string, string][]
  locs: string[]
}
export type Group = { path: string; inline: boolean; set: boolean; entries: Entry[] }
export type Column = { path: string; values: string[]; common: string | null; locs: string[][] }
export type DiffResult = { columns: Column[]; rows: Group[][]; entries: Entry[][] }

const ABSENT = '\u0001'
const SELF = '\u0002self'
const DESC = '\u0002desc'
const EXCLUDE = new Set(['id', 'name', 'description', 'difficulty', 'label'])
const FLAG = /^-{1,2}[A-Za-z][\w-]*$/

type Scalar = { kind: 'scalar'; value: string; loc: string; flag?: string; list?: string }
type Member = { key: string; display: string; record?: [string, string][]; loc: string }
type SetE = { kind: 'set'; members: Member[] }
type Flat = Map<string, Scalar | SetE>

function text(v: unknown): string {
  if (v === null || v === undefined) return 'null'
  if (typeof v === 'string') return v
  if (typeof v === 'object') return JSON.stringify(v)
  return String(v)
}

function norm(v: string, it: DiffItem) {
  if (v === it.key && v !== '') return SELF
  if (v === it.desc && v !== '') return DESC
  return v
}

function denorm(v: string, it: DiffItem) {
  return v === SELF ? it.key : v === DESC ? it.desc : v
}

function flatten(it: DiffItem): Flat {
  const out: Flat = new Map()
  const addMember = (path: string, m: Member) => {
    const cur = out.get(path)
    if (cur && cur.kind === 'set') cur.members.push(m)
    else out.set(path, { kind: 'set', members: [m] })
  }
  const walk = (v: unknown, path: string, loc: string) => {
    if (Array.isArray(v)) {
      if (!v.length) {
        out.set(path, { kind: 'scalar', value: '[]', loc })
        return
      }
      const scalars = v.every((x) => x === null || typeof x !== 'object')
      if (scalars && v.some((x) => typeof x === 'string' && FLAG.test(x))) {
        for (let i = 0; i < v.length; i++) {
          const x = text(v[i])
          const next = i + 1 < v.length ? text(v[i + 1]) : null
          if (FLAG.test(x) && next !== null && !FLAG.test(next)) {
            out.set(`${path} ${x}`, { kind: 'scalar', value: norm(next, it), loc: `${loc} ${x}`, flag: x, list: path })
            i++
          } else addMember(path, { key: norm(x, it), display: x, loc: `${loc}[${i}]` })
        }
        return
      }
      v.forEach((x, i) => {
        if (x !== null && typeof x === 'object' && !Array.isArray(x)) {
          const rec = Object.entries(x as Record<string, unknown>).map(([k, y]) => [k, text(y)] as [string, string])
          addMember(path, { key: JSON.stringify(rec.map(([k, y]) => [k, norm(y, it)])), display: rec.map(([k, y]) => `${k}: ${y}`).join('  '), record: rec, loc: `${loc}[${i}]` })
        } else addMember(path, { key: norm(text(x), it), display: text(x), loc: `${loc}[${i}]` })
      })
      return
    }
    if (v !== null && typeof v === 'object') {
      const es = Object.entries(v as Record<string, unknown>)
      if (!es.length) out.set(path, { kind: 'scalar', value: '{}', loc })
      for (const [k, y] of es) {
        if (!path && EXCLUDE.has(k)) continue
        walk(y, path ? `${path}.${k}` : k, loc ? `${loc}.${k}` : k)
      }
      return
    }
    out.set(path, { kind: 'scalar', value: norm(text(v), it), loc })
  }
  walk(it.value, '', '')
  return out
}

function tokens(s: string) {
  return s.split(/(\s+|[,.;:()[\]{}'"`=/])/).filter((t) => t !== '')
}

function words(s: string) {
  return new Set(s.toLowerCase().split(/\W+/).filter(Boolean))
}

function jaccard(a: string, b: string) {
  const A = words(a)
  const B = words(b)
  if (!A.size || !B.size) return 0
  let n = 0
  for (const w of A) if (B.has(w)) n++
  return n / (A.size + B.size - n)
}

function wordDiff(ref: string, v: string, min: number): Seg[] | null {
  const a = tokens(ref)
  const b = tokens(v)
  if (a.length * b.length > 4e6) return null
  const m = a.length
  const n = b.length
  const dp = Array.from({ length: m + 1 }, () => new Uint16Array(n + 1))
  for (let i = m - 1; i >= 0; i--) for (let j = n - 1; j >= 0; j--) dp[i][j] = a[i] === b[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1])
  const segs: Seg[] = []
  const push = (t: string, k: Seg['k']) => {
    const last = segs[segs.length - 1]
    if (last && last.k === k) last.t += t
    else segs.push({ t, k })
  }
  let i = 0
  let j = 0
  while (i < m || j < n) {
    if (i < m && j < n && a[i] === b[j]) {
      push(a[i], 'same')
      i++
      j++
    } else if (j < n && (i >= m || dp[i][j + 1] >= dp[i + 1][j])) push(b[j++], 'add')
    else push(a[i++], 'del')
  }
  const same = segs.filter((s) => s.k === 'same').reduce((x, s) => x + s.t.replace(/\s/g, '').length, 0)
  const la = ref.replace(/\s/g, '').length
  const lb = v.replace(/\s/g, '').length
  const total = min < 0.5 ? Math.min(la, lb) : Math.max(la, lb)
  const changed = segs.filter((s) => s.k !== 'same').length
  const ratio = total ? same / total : 0
  return ratio >= min && (changed <= 8 || ratio >= 0.75) ? segs : null
}

function collapse(segs: Seg[]): Seg[] {
  const out: Seg[] = []
  segs.forEach((s, i) => {
    if (s.k === 'same') {
      const tk = tokens(s.t)
      const first = i === 0
      const last = i === segs.length - 1
      if (tk.length <= 8) out.push(s)
      else if (first) out.push({ t: '… ' + tk.slice(-4).join('').trimStart(), k: 'same' })
      else if (last) out.push({ t: tk.slice(0, 4).join('') + '…', k: 'same' })
      else out.push({ t: tk.slice(0, 3).join('') + ' … ' + tk.slice(-3).join('').trimStart(), k: 'same' })
    } else if (s.k === 'del') {
      const tk = tokens(s.t)
      out.push(tk.length > 8 ? { t: tk.slice(0, 7).join('') + ' …', k: 'del' } : s)
    } else out.push(s)
  })
  return out
}

function show(v: string, ref: string | null, min: number): Shown {
  if (ref !== null && ref !== '' && v !== '') {
    const segs = wordDiff(ref, v, min)
    if (segs && segs.some((s) => s.k !== 'same')) return { kind: 'segs', segs: collapse(segs) }
  }
  return v.length <= 48 ? { kind: 'chip', text: v } : { kind: 'plain', text: v }
}

function mode(vals: string[]) {
  const counts = new Map<string, number>()
  for (const v of vals) counts.set(v, (counts.get(v) ?? 0) + 1)
  let best = vals[0]
  let bc = 0
  for (const [v, c] of counts) if (c > bc || (c === bc && v === ABSENT)) [best, bc] = [v, c]
  if (bc < 2 && vals.length > 1) best = '\u0003none'
  return { value: best, count: bc, counts }
}

export function parentOf(path: string) {
  const i = path.lastIndexOf('.')
  return i < 0 ? '' : path.slice(0, i)
}

export function diffItems(items: DiffItem[], opts: { columns?: boolean } = {}): DiffResult {
  const flats = items.map(flatten)
  const order: string[] = []
  const seen = new Set<string>()
  for (const f of flats) for (const k of f.keys()) if (!seen.has(k)) seen.add(k), order.push(k)
  const n = items.length
  const entries: Entry[][] = items.map(() => [])
  const columns: Column[] = []
  for (const path of order) {
    const kinds = flats.map((f) => f.get(path)?.kind)
    if (kinds.includes('set')) {
      const sets = flats.map((f) => {
        const e = f.get(path)
        return e && e.kind === 'set' ? e.members : []
      })
      const counts = new Map<string, { c: number; display: string; record?: [string, string][] }>()
      sets.forEach((ms) => {
        for (const k of new Set(ms.map((m) => m.key))) {
          const m = ms.find((x) => x.key === k)!
          const cur = counts.get(k)
          counts.set(k, { c: (cur?.c ?? 0) + 1, display: cur?.display ?? m.display, record: cur?.record ?? m.record })
        }
      })
      sets.forEach((ms, i) => {
        const have = new Set(ms.map((m) => m.key))
        for (const m of ms) {
          if (counts.get(m.key)!.c * 2 > n || n < 2) continue
          entries[i].push({ path, group: path, label: '', type: m.record ? 'record' : 'member', shown: { kind: 'chip', text: m.display }, record: m.record, locs: [m.loc] })
        }
        for (const [k, c] of counts) {
          if (c.c * 2 <= n || have.has(k) || n < 2) continue
          entries[i].push({ path, group: path, label: '', type: 'missing', shown: { kind: 'removed', text: c.display }, record: c.record, locs: [] })
        }
      })
      continue
    }
    const vals = flats.map((f) => {
      const e = f.get(path)
      return e && e.kind === 'scalar' ? e.value : ABSENT
    })
    const any = flats.map((f) => f.get(path)).find((e) => e && e.kind === 'scalar') as Scalar | undefined
    const md = mode(vals)
    if (md.counts.size < 2) continue
    if (opts.columns && !vals.includes(ABSENT) && vals.every((v) => v.length <= 48) && !vals.some((v) => v === SELF || v === DESC)) {
      columns.push({
        path,
        values: vals.map((v, i) => denorm(v, items[i])),
        common: md.count >= 2 ? md.value : null,
        locs: flats.map((f) => [(f.get(path) as Scalar).loc]),
      })
      continue
    }
    vals.forEach((v, i) => {
      if (v === md.value) return
      const sc = flats[i].get(path) as Scalar | undefined
      const flag = sc?.flag ?? any?.flag
      const group = flag ? (sc?.list ?? any!.list!) : parentOf(path)
      const label = flag ?? path.slice(group ? group.length + 1 : 0)
      if (v === ABSENT) {
        const mv = denorm(md.value, items[i])
        entries[i].push({ path, group, label, type: flag ? 'flag' : 'missing', shown: { kind: 'removed', text: mv }, locs: [] })
        return
      }
      const real = denorm(v, items[i])
      let ref: string | null = null
      let min = 0.5
      if (md.value !== ABSENT && md.count >= 2) (ref = denorm(md.value, items[i])), (min = 0.3)
      else {
        let best = 0.6
        vals.forEach((o, j) => {
          if (j === i || o === ABSENT) return
          const s = jaccard(real, denorm(o, items[j]))
          if (s > best) (best = s), (ref = denorm(o, items[j]))
        })
      }
      const shown = flag && real.length <= 48 ? ({ kind: 'chip', text: real } as Shown) : show(real, ref, min)
      entries[i].push({ path, group, label, type: flag ? 'flag' : 'scalar', shown, locs: [sc!.loc] })
    })
  }
  const rows = entries.map(groupEntries)
  return { columns, rows, entries }
}

export function groupEntries(es: Entry[]): Group[] {
  const groups: Group[] = []
  const by = new Map<string, Group>()
  for (const e of es) {
    let g = by.get(e.group)
    if (!g) {
      g = { path: e.group, inline: false, set: e.type === 'member' || e.type === 'record' || (e.type === 'missing' && e.label === ''), entries: [] }
      by.set(e.group, g)
      groups.push(g)
    }
    g.entries.push(e)
  }
  const out: Group[] = []
  for (const g of groups) {
    const flags = g.entries.some((e) => e.type === 'flag')
    if (g.path === '' && !g.set) {
      for (const e of g.entries) out.push({ path: '', inline: true, set: false, entries: [e] })
      continue
    }
    g.inline = g.set ? g.entries.every((e) => e.type !== 'record') || g.entries.length === 1 : !flags && g.entries.length === 1
    out.push(g)
  }
  return out
}
