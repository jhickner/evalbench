import YAML, { isMap, isPair, isScalar, isSeq, type Document, type Node, type Pair } from 'yaml'
import type { SuiteYaml, YamlFile } from './api'

export type Block = { lines: [number, number]; col: number; prefix: string; text: string }

export type CaseItem = { file: YamlFile; test: string; id: string; description: string; summary: string; tags: string[]; difficulty: string; value: Record<string, unknown>; block: Block }
export type VariantItem = { name: string; description: string; value: Record<string, unknown>; block: Block | null }
export type ExperimentModel = { file: YamlFile; slug: string; baseline: Record<string, unknown>; variants: VariantItem[]; keyCol: number; variantsLine: number }

function lineStarts(text: string) {
  const out = [0]
  for (let i = 0; i < text.length; i++) if (text[i] === '\n') out.push(i + 1)
  return out
}

function lineOf(starts: number[], off: number) {
  let lo = 0
  let hi = starts.length - 1
  while (lo < hi) {
    const mid = (lo + hi + 1) >> 1
    if (starts[mid] <= off) lo = mid
    else hi = mid - 1
  }
  return lo
}

function blockFor(text: string, starts: number[], from: number, to: number, dedentFirst: boolean): Block {
  const l0 = lineOf(starts, from)
  let l1 = lineOf(starts, Math.max(from, to - 1))
  const lines = text.split('\n')
  while (l1 > l0 && lines[l1].trim() === '') l1--
  const col = from - starts[l0]
  const prefix = lines[l0].slice(0, col)
  const cut = Math.max(0, Math.min(lines[l1].length, to - starts[l1]))
  const body = lines.slice(l0, l1 + 1).map((l, i) => {
    if (l0 + i === l1 && cut > (i === 0 ? col : 0) && lines[l1].slice(cut).trim() !== '') l = l.slice(0, cut)
    return i === 0 && dedentFirst ? l.slice(col) : l.slice(Math.min(col, l.length - l.trimStart().length))
  })
  return { lines: [l0, l1], col, prefix, text: body.join('\n') }
}

export function splice(text: string, block: Block, replacement: string) {
  const lines = text.split('\n')
  const pad = ' '.repeat(block.col)
  const repl = replacement.replace(/\s+$/, '').split('\n').map((l, i) => (i === 0 ? block.prefix + l : l.trim() === '' ? '' : pad + l))
  lines.splice(block.lines[0], block.lines[1] - block.lines[0] + 1, ...repl)
  return lines.join('\n')
}

function str(v: unknown) {
  return typeof v === 'string' ? v : v == null ? '' : String(v)
}

export function caseTitle(c: { id: string; description: string; value: Record<string, unknown> }) {
  return str(((c.value.vars ?? {}) as Record<string, unknown>).title) || c.description || c.id
}

export function parseCases(f: YamlFile): CaseItem[] {
  const doc = YAML.parseDocument(f.text)
  const starts = lineStarts(f.text)
  const cases = doc.get('cases', true)
  if (!isSeq(cases)) return []
  const out: CaseItem[] = []
  for (const it of cases.items) {
    if (!isMap(it) || !it.range) continue
    const value = (it as Node).toJSON() as Record<string, unknown>
    out.push({ file: f, test: f.slug, id: str(value.id), description: str(value.description), summary: str(value.summary), tags: Array.isArray(value.tags) ? value.tags.map(str) : [], difficulty: str(value.difficulty), value, block: blockFor(f.text, starts, it.range[0], it.range[1], true) })
  }
  return out
}

export function defaultLines(f: YamlFile): [number, number] | null {
  const doc = YAML.parseDocument(f.text)
  const top = doc.contents
  if (!isMap(top)) return null
  const starts = lineStarts(f.text)
  let r: [number, number] | null = null
  for (const p of top.items as Pair<Node, Node>[]) {
    if (!isScalar(p.key) || ['name', 'description', 'cases'].includes(str(p.key.value)) || !p.key.range) continue
    const b = blockFor(f.text, starts, p.key.range[0], (p.value as Node | null)?.range?.[1] ?? p.key.range[1], false)
    r = r ? [Math.min(r[0], b.lines[0]), Math.max(r[1], b.lines[1])] : b.lines
  }
  return r
}

export function parseExperiment(f: YamlFile): ExperimentModel {
  const doc = YAML.parseDocument(f.text)
  const starts = lineStarts(f.text)
  const js = (doc.toJSON() ?? {}) as Record<string, unknown>
  const baseline = (js.baseline ?? {}) as Record<string, unknown>
  const vs = doc.get('variants', true)
  const variants: VariantItem[] = []
  let keyCol = 2
  let variantsLine = -1
  const top = doc.contents
  if (isMap(top)) {
    const p = top.items.find((p) => isScalar(p.key) && p.key.value === 'variants')
    if (p && isScalar(p.key) && p.key.range) variantsLine = lineOf(starts, p.key.range[0])
  }
  if (isMap(vs)) {
    for (const p of vs.items as Pair<Node, Node>[]) {
      if (!isPair(p) || !isScalar(p.key)) continue
      const name = str(p.key.value)
      const value = ((p.value as Node | null)?.toJSON?.() ?? {}) as Record<string, unknown>
      const k = p.key.range!
      const end = (p.value as Node | null)?.range?.[1] ?? k[1]
      keyCol = k[0] - starts[lineOf(starts, k[0])]
      variants.push({ name, description: str(value.description), value, block: blockFor(f.text, starts, k[0], end, true) })
    }
  }
  return { file: f, slug: f.slug, baseline, variants, keyCol, variantsLine }
}

export function suiteModel(y: SuiteYaml) {
  return { cases: y.tests.flatMap(parseCases), experiments: y.experiments.map(parseExperiment) }
}

export function mergeVariant(base: Record<string, unknown>, v: Record<string, unknown>) {
  const out: Record<string, unknown> = {}
  for (const [k, val] of Object.entries(base)) out[k] = val
  for (const [k, val] of Object.entries(v)) {
    if (k === 'env' && isObj(val) && isObj(base.env)) {
      const env: Record<string, unknown> = {}
      for (const [ek, ev] of Object.entries(val)) if (!(ek in base.env)) env[ek] = ev
      for (const [ek, ev] of Object.entries(base.env)) env[ek] = ek in val ? val[ek] : ev
      out.env = env
    } else out[k] = val
  }
  return out
}

export function isObj(v: unknown): v is Record<string, unknown> {
  return typeof v === 'object' && v !== null && !Array.isArray(v)
}

function same(a: unknown, b: unknown) {
  return JSON.stringify(a) === JSON.stringify(b)
}

function topPairs(doc: Document) {
  return isMap(doc.contents) ? (doc.contents.items as Pair<Node, Node>[]) : []
}

export function variantText(exp: ExperimentModel, v: VariantItem) {
  const src = exp.file.text
  const doc = YAML.parseDocument(src)
  const starts = lineStarts(src)
  const pairsOf = (n: unknown) => (isMap(n) ? (n.items as Pair<Node, Node>[]) : [])
  const keyOf = (p: Pair<Node, Node>) => str((p.key as Node & { value: unknown })?.value)
  const slice = (p: Pair<Node, Node>) => blockFor(src, starts, p.key.range![0], p.value?.range?.[1] ?? p.key.range![1], true).text
  const find = (ps: Pair<Node, Node>[], k: string) => ps.find((p) => keyOf(p) === k)
  const bpairs = pairsOf(find(pairsOf(doc.contents), 'baseline')?.value)
  const vpairs = pairsOf(find(pairsOf(doc.get('variants', true)), v.name)?.value)
  const out: string[] = []
  for (const p of bpairs) {
    const k = keyOf(p)
    const over = find(vpairs, k)
    if (k === 'env' && over && isMap(p.value) && isMap(over.value)) {
      const be = pairsOf(p.value)
      const ve = pairsOf(over.value)
      const lines = [...ve.filter((q) => !find(be, keyOf(q))), ...be.map((q) => find(ve, keyOf(q)) ?? q)].map((q) => '  ' + slice(q).split('\n').join('\n  '))
      out.push('env:\n' + lines.join('\n'))
    } else out.push(slice(over ?? p))
  }
  for (const p of vpairs) {
    const k = keyOf(p)
    if (k === 'description' || find(bpairs, k)) continue
    out.push(slice(p))
  }
  return out.join('\n')
}

function scalarText(v: unknown) {
  return YAML.stringify(v).trimEnd()
}

export function unmergeVariant(base: Record<string, unknown>, editedText: string, description: string) {
  const doc = YAML.parseDocument(editedText)
  if (doc.errors.length) throw new Error(doc.errors[0].message)
  const edited = (doc.toJSON() ?? {}) as Record<string, unknown>
  if (!isObj(edited)) throw new Error('config must be a mapping')
  const starts = lineStarts(editedText)
  const parts: string[] = []
  if (description.trim()) parts.push(`description: ${scalarText(description.trim())}`)
  for (const p of topPairs(doc)) {
    const k = str((p.key as Node & { value: unknown }).value)
    const val = edited[k]
    if (k === 'description') continue
    if (k === 'env' && isObj(val) && isObj(base.env)) {
      const diff = Object.entries(val).filter(([ek, ev]) => !same(base.env && (base.env as Record<string, unknown>)[ek], ev))
      if (!diff.length) continue
      const flow = `env: {${diff.map(([ek, ev]) => `${ek}: ${scalarText(ev)}`).join(', ')}}`
      parts.push(flow.length <= 72 ? flow : 'env:\n' + diff.map(([ek, ev]) => `  ${ek}: ${scalarText(ev)}`).join('\n'))
      continue
    }
    if (same(base[k], val)) continue
    parts.push(blockFor(editedText, starts, p.key.range![0], p.value?.range?.[1] ?? p.key.range![1], true).text)
  }
  return parts.join('\n')
}

export function replaceVariant(exp: ExperimentModel, oldName: string | null, name: string, body: string) {
  const pad = ' '.repeat(exp.keyCol)
  const key = /^[\w.+-]+$/.test(name) && !/^[-?:,[\]{}#&*!|>'"%@`]/.test(name) ? name : JSON.stringify(name)
  const head = body.trim() ? `${key}:\n` + body.split('\n').map((l) => (l.trim() ? '  ' + l : '')).join('\n') : `${key}: {}`
  const v = oldName == null ? null : exp.variants.find((x) => x.name === oldName)
  if (v?.block) return splice(exp.file.text, { ...v.block, prefix: pad, col: exp.keyCol }, head)
  const lines = exp.file.text.replace(/\s+$/, '').split('\n')
  const ins = head.split('\n').map((l) => (l ? pad + l : l))
  if (exp.variantsLine < 0) return lines.concat(['variants:', ...ins]).join('\n') + '\n'
  const last = exp.variants.length ? exp.variants[exp.variants.length - 1].block!.lines[1] : exp.variantsLine
  lines.splice(last + 1, 0, ...ins)
  return lines.join('\n') + '\n'
}

export type Loc = { from: number; to: number }

export function pathLocs(text: string): Map<string, Loc> {
  const doc = YAML.parseDocument(text)
  const out = new Map<string, Loc>()
  const walk = (n: unknown, path: string) => {
    if (isMap(n)) {
      for (const p of n.items as Pair<Node, Node>[]) {
        const k = str((p.key as Node & { value: unknown })?.value)
        const sub = path ? `${path}.${k}` : k
        if (p.value?.range) out.set(sub, { from: (p.key as Node).range![0], to: p.value.range[1] })
        walk(p.value, sub)
      }
    } else if (isSeq(n)) {
      const items = n.items as Node[]
      items.forEach((it, i) => {
        if (it?.range) out.set(`${path}[${i}]`, { from: it.range[0], to: it.range[1] })
        walk(it, `${path}[${i}]`)
      })
      const vals = items.map((it) => (isScalar(it) ? str(it.value) : ''))
      vals.forEach((v, i) => {
        if (/^-[A-Za-z]/.test(v) && i + 1 < items.length && items[i + 1]?.range) {
          out.set(`${path} ${v}`, { from: items[i + 1].range![0], to: items[i + 1].range![1] })
          out.set(`${path} ${v}#flag`, { from: items[i].range![0], to: items[i + 1].range![1] })
        }
      })
    }
  }
  walk(doc.contents, '')
  return out
}
