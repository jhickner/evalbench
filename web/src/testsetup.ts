import YAML, { isMap, isPair, isScalar, isSeq, LineCounter, type Node } from 'yaml'
import type { SrcView, SuiteYaml, YamlFile } from './api'
import { globRe } from './Files'
import { caseTitle, type CaseItem, type ExperimentModel } from './yamlx'

export type Loc = { file: string; rel: string; line: number }
export type StarterEntry = { from: string; to: string; render: boolean; own: boolean; loc: Loc }
export type AssertItem = { a: Record<string, unknown>; own: boolean; loc: Loc }
export type VariantSys = { name: string; exp: string; key: string; value: string; loc: Loc } | null
export type TestSetup = {
  test: string
  id: string
  title: string
  description: string
  difficulty: string
  tags: string[]
  file: string
  rel: string
  path: string
  caseLine: number
  caseEnd: number
  vars: Record<string, string>
  varLocs: Record<string, Loc>
  prompt: { value: unknown; loc: Loc } | null
  starter: StarterEntry[]
  artifacts: { list: string[]; loc: Loc; own: boolean } | null
  setup: { run: string; loc: Loc } | null
  limits: { loc: Loc; file_kb: number; files: number; total_mb: number } | null
  asserts: AssertItem[]
  threshold: { value: number; loc: Loc } | null
  system: { key: string; value: string; loc: Loc } | null
  variants: { name: string; sys: VariantSys }[]
  testsInFile: number
  defaultSel?: string
  defaultVariant?: string
  fake?: boolean
}

type Doc = { doc: YAML.Document.Parsed; lc: LineCounter; file: string; rel: string }

function parse(text: string, file: string, rel: string): Doc {
  const lc = new LineCounter()
  return { doc: YAML.parseDocument(text, { lineCounter: lc }), lc, file, rel }
}

function lineOf(d: Doc, path: (string | number)[]) {
  let n: unknown = d.doc.contents
  let off = -1
  for (const k of path) {
    if (typeof k === 'number' && isSeq(n)) {
      const it = n.items[k] as Node | undefined
      if (!it) return 0
      off = it.range?.[0] ?? off
      n = it
    } else if (isMap(n)) {
      const p = n.items.find((x) => isPair(x) && isScalar(x.key) && String(x.key.value) === String(k))
      if (!p) return 0
      off = (p.key as Node).range?.[0] ?? off
      n = p.value
    } else return 0
  }
  return off < 0 ? 0 : d.lc.linePos(off).line
}

function loc(d: Doc, path: (string | number)[]): Loc {
  return { file: d.file, rel: d.rel, line: lineOf(d, path) }
}

function str(v: unknown) {
  return typeof v === 'string' ? v : v == null ? '' : String(v)
}

function fileMaps(v: unknown): { from: string; to: string; render: boolean }[] {
  if (!Array.isArray(v)) return []
  return v.map((x) => (typeof x === 'string' ? { from: x, to: '', render: false } : { from: str(x?.from), to: str(x?.to), render: !!x?.render }))
}

export function render(s: string, vars: Record<string, string>) {
  return s.replace(/\{\{\s*([\w.-]+)\s*\}\}/g, (m, k) => (k in vars ? vars[k] : m))
}

function baseName(p: string) {
  return p.replace(/\/+$/, '').split('/').pop() ?? p
}

export function buildSetup(y: SuiteYaml, c: CaseItem, exps: ExperimentModel[], suiteRel: (p: string) => string): TestSetup {
  const f: YamlFile = c.file
  const rel = suiteRel(f.path)
  const file = rel.split('/').pop()!
  const d = parse(f.text, file, rel)
  const top = (d.doc.toJSON() ?? {}) as Record<string, unknown>
  const cases = (top.cases ?? []) as Record<string, unknown>[]
  const ci = cases.findIndex((x) => str(x?.id) === c.id)
  const cv = c.value
  const vars: Record<string, string> = { id: c.id, description: c.description }
  const varLocs: Record<string, Loc> = {}
  for (const [k, v] of Object.entries((cv.vars ?? {}) as Record<string, unknown>)) {
    vars[k] = str(v)
    varLocs[k] = loc(d, ['cases', ci, 'vars', k])
  }
  const tw = (top.workdir ?? {}) as Record<string, unknown>
  const cw = (cv.workdir ?? {}) as Record<string, unknown>
  const starter: StarterEntry[] = []
  fileMaps(tw.starter).forEach((m, i) => starter.push({ from: render(m.from, vars), to: render(m.to || baseName(m.from), vars), render: m.render, own: false, loc: loc(d, ['workdir', 'starter', i]) }))
  fileMaps(cw.starter).forEach((m, i) => starter.push({ from: render(m.from, vars), to: render(m.to || baseName(m.from), vars), render: m.render, own: true, loc: loc(d, ['cases', ci, 'workdir', 'starter', i]) }))
  let artifacts: TestSetup['artifacts'] = null
  if (Array.isArray(cw.artifacts)) artifacts = { list: cw.artifacts.map((a) => render(str(a), vars)), loc: loc(d, ['cases', ci, 'workdir', 'artifacts']), own: true }
  else if (Array.isArray(tw.artifacts)) artifacts = { list: tw.artifacts.map((a) => render(str(a), vars)), loc: loc(d, ['workdir', 'artifacts']), own: false }
  const sw = (cw.setup ?? tw.setup) as Record<string, unknown> | undefined
  const setup = sw ? { run: render(str(sw.run), vars), loc: cw.setup ? loc(d, ['cases', ci, 'workdir', 'setup']) : loc(d, ['workdir', 'setup']) } : null
  const lim = (cw.limits ?? tw.limits) as Record<string, number> | undefined
  const limits = lim ? { loc: cw.limits ? loc(d, ['cases', ci, 'workdir', 'limits']) : loc(d, ['workdir', 'limits']), file_kb: lim.file_kb || 1024, files: lim.files || 2000, total_mb: lim.total_mb || 20 } : null
  const asserts: AssertItem[] = []
  ;((top.assert ?? []) as Record<string, unknown>[]).forEach((a, i) => asserts.push({ a, own: false, loc: loc(d, ['assert', i]) }))
  ;((cv.assert ?? []) as Record<string, unknown>[]).forEach((a, i) => asserts.push({ a, own: true, loc: loc(d, ['cases', ci, 'assert', i]) }))
  const sd = parse(y.suite.text, 'suite.yaml', 'suite.yaml')
  const sdef = ((sd.doc.toJSON() ?? {}) as Record<string, unknown>).defaults as Record<string, unknown> | undefined
  const system = sdef?.system != null ? { key: 'defaults.system', value: str(sdef.system), loc: loc(sd, ['defaults', 'system']) } : null
  const variants: TestSetup['variants'] = []
  for (const e of exps) {
    const er = suiteRel(e.file.path)
    const ed = parse(e.file.text, er, er)
    for (const v of e.variants) {
      let sys: VariantSys = null
      if (v.value.system != null) sys = { name: v.name, exp: e.slug, key: `variants.${v.name}.system`, value: str(v.value.system), loc: loc(ed, ['variants', v.name, 'system']) }
      else if (e.baseline.system != null) sys = { name: v.name, exp: e.slug, key: 'baseline.system', value: str(e.baseline.system), loc: loc(ed, ['baseline', 'system']) }
      variants.push({ name: v.name, sys })
    }
  }
  const th = top.threshold
  return {
    test: c.test,
    id: c.id,
    title: caseTitle(c),
    description: c.description,
    difficulty: c.difficulty,
    tags: ((cv.tags ?? []) as unknown[]).map(str),
    file,
    rel,
    path: f.path,
    caseLine: c.block.lines[0] + 1,
    caseEnd: c.block.lines[1] + 1,
    vars,
    varLocs,
    prompt: top.prompt != null ? { value: top.prompt, loc: loc(d, ['prompt']) } : null,
    starter,
    artifacts,
    setup,
    limits,
    asserts,
    threshold: typeof th === 'number' ? { value: th, loc: loc(d, ['threshold']) } : null,
    system,
    variants,
    testsInFile: cases.length,
  }
}

export type WFile = { path: string; size: number; binary: boolean; entry: StarterEntry; src: string; override: boolean; dirEntry: boolean }

export function mergeStarter(starter: StarterEntry[], stats: Map<string, SrcView>, sizeOf: (e: StarterEntry, src: string, size: number) => number) {
  const out = new Map<string, WFile>()
  for (const e of starter) {
    const st = stats.get(e.from)
    if (!st || st.missing) continue
    const put = (path: string, src: string, size: number, binary: boolean, dirEntry: boolean) => {
      const prev = out.get(path)
      out.set(path, { path, size: sizeOf(e, src, size), binary, entry: e, src, override: !!prev && !prev.entry.own && e.own, dirEntry })
    }
    if (st.dir) for (const x of st.files ?? []) put(e.to.replace(/\/+$/, '') + '/' + x.path, e.from.replace(/\/+$/, '') + '/' + x.path, x.size, !!x.binary, true)
    else put(e.to, e.from, st.size, !!st.binary, false)
  }
  return out
}

export function isArtifact(arts: string[], path: string) {
  return arts.some((a) => globRe(a).test(path))
}

export function isGlob(a: string) {
  return /[*?[]/.test(a)
}

export function promptRefs(t: TestSetup) {
  const out: string[] = []
  const ref = (v: unknown) => {
    const s = str(v)
    if (s.startsWith('file://')) out.push(s.slice(7))
  }
  if (t.prompt) ref(t.prompt.value)
  if (t.system) ref(t.system.value)
  for (const v of t.variants) if (v.sys) ref(v.sys.value)
  for (const v of Object.values(t.vars)) ref(v)
  for (const a of t.asserts) ref(String(a.a.value ?? '').split(/\s+/)[0])
  return [...new Set(out)]
}

export function placeholders(tmpl: string) {
  const out: string[] = []
  for (const m of tmpl.matchAll(/\{\{\s*([\w.-]+)\s*\}\}/g)) if (!out.includes(m[1])) out.push(m[1])
  return out
}

export function varEnv(k: string) {
  return "EVALBENCH_VAR_" + k.toUpperCase().replace(/[^A-Z0-9_]+/g, "_")
}
