import { useMemo, useState } from 'react'
import YAML from 'yaml'
import { api } from './api'
import { diffItems, groupEntries, parentOf, type DiffItem, type DiffResult, type Entry } from './diff'
import Editor, { yamlError, type Marks } from './Editor'
import { suiteRel } from './Tests'
import { DiffTree, go, Header, link, useSuite } from './ui'
import { isObj, mergeVariant, pathLocs, replaceVariant, unmergeVariant, variantText, type ExperimentModel } from './yamlx'

function items(exp: ExperimentModel): DiffItem[] {
  return exp.variants.map((v) => {
    const m = mergeVariant(exp.baseline, v.value)
    delete m.description
    return { key: v.name, desc: v.description, value: m }
  })
}

const colWidth = (path: string, values: string[]) => Math.min(48, Math.max(path.length * 0.92, ...values.map((v) => v.length))) + 3

function VariantTable({ exp, diff }: { exp: ExperimentModel; diff: DiffResult }) {
  const { p, s } = useSuite()
  const nameW = Math.max(6, ...exp.variants.map((v) => v.name.length)) + 3
  return (
    <div className="card list">
      <div className="lrow lhead">
        <div className="c-col" style={{ width: nameW * 7.8 }}>
          <span className="sans">Variant</span>
        </div>
        {diff.columns.map((c) => (
          <div key={c.path} className="c-col" style={{ width: colWidth(c.path, c.values) * 7.8 }}>
            {c.path}
          </div>
        ))}
        <div className="c-diff">Differs from most variants</div>
      </div>
      {exp.variants.map((v, i) => (
        <a key={v.name} className="lrow" href={link('p', p, 's', s, 'variants', exp.slug, v.name)}>
          <div className="c-col vname" style={{ width: nameW * 7.8 }}>
            <div className="id">{v.name}</div>
            {v.description && <div className="desc">{v.description}</div>}
          </div>
          {diff.columns.map((c) => (
            <div key={c.path} className={'c-col' + (c.common !== null && c.values[i] === c.common ? ' common' : '')} style={{ width: colWidth(c.path, c.values) * 7.8 }}>
              <span className="lbl">{c.path}</span>
              {c.values[i]}
            </div>
          ))}
          <div className="c-diff">
            <DiffTree groups={diff.rows[i]} />
          </div>
        </a>
      ))}
    </div>
  )
}

export function VariantList() {
  const { p, s, yaml, model } = useSuite()
  const exps = model.experiments
  const diffs = useMemo(() => exps.map((e) => diffItems(items(e), { columns: true })), [exps])
  const first = exps[0]
  return (
    <div className="page">
      <Header
        title="Variants"
        sub={exps.length === 1 ? `${first.file.path} · ${first.variants.length} variants` : exps.map((e) => e.file.path).join(' · ')}
        actions={
          first && (
            <>
              <a className="btn" href={link('p', p, 's', s, 'file', suiteRel(yaml.suite.path, first.file.path))}>
                Open yaml
              </a>
              <a className="btn primary" href={link('p', p, 's', s, 'variants', first.slug, '+new')}>
                New variant
              </a>
            </>
          )
        }
      />
      {exps.map((e, i) => (
        <section key={e.slug} className="sect">
          {exps.length > 1 && <h2 className="sect-h">{e.file.path}</h2>}
          <VariantTable exp={e} diff={diffs[i]} />
        </section>
      ))}
      {!exps.length && <div className="card empty">No experiment files in this suite.</div>}
    </div>
  )
}

function marksFor(text: string, diff: DiffResult, idx: number): Marks {
  const locs = pathLocs(text)
  const keys = [...diff.entries[idx].flatMap((e) => e.locs), ...diff.columns.filter((c) => c.common === null || c.values[idx] !== c.common).flatMap((c) => c.locs[idx])]
  const starts = [0]
  for (let i = 0; i < text.length; i++) if (text[i] === '\n') starts.push(i + 1)
  const lineAt = (off: number) => {
    let n = 0
    while (n + 1 < starts.length && starts[n + 1] <= off) n++
    return n + 1
  }
  const m: Marks = { lines: [], ranges: [] }
  for (const k of keys) {
    const l = locs.get(k)
    if (!l) continue
    m.ranges.push(l)
    for (let n = lineAt(l.from); n <= lineAt(Math.max(l.from, l.to - 1)); n++) m.lines.push(n)
  }
  return m
}

export function VariantDetail({ exp: slug, name }: { exp: string; name: string }) {
  const { p, s, yaml, model, reload } = useSuite()
  const exp = model.experiments.find((e) => e.slug === slug)
  const q = new URLSearchParams(location.hash.split('?')[1] ?? '')
  const isNew = name === '+new'
  const fromName = q.get('from')
  const src = exp?.variants.find((v) => v.name === (isNew ? fromName : name))
  const origText = exp ? variantText(exp, src ?? { name: '\u0000', description: '', value: {}, block: null }) : ''
  const origName = isNew ? (fromName ? `${fromName}-copy` : '') : name
  const origDesc = src?.description ?? ''
  const [text, setText] = useState(origText)
  const [vname, setVname] = useState(origName)
  const [desc, setDesc] = useState(origDesc)
  const [err, setErr] = useState('')
  const [saving, setSaving] = useState(false)
  const yerr = yamlError(text)
  const dirty = text !== origText || vname !== origName || desc !== origDesc
  const live = useMemo(() => {
    if (!exp) return null
    const its = items(exp)
    let idx = its.findIndex((x) => x.key === name)
    let cur: Record<string, unknown> | null = null
    try {
      const v = YAML.parse(text)
      if (isObj(v)) cur = v
    } catch {
      cur = null
    }
    if (cur) {
      delete cur.description
      if (idx < 0) {
        its.push({ key: vname || '(new)', desc, value: cur })
        idx = its.length - 1
      } else its[idx] = { ...its[idx], value: cur }
    }
    if (idx < 0) return null
    const d = diffItems(its, { columns: true })
    return { d, idx, marks: cur ? marksFor(text, d, idx) : undefined }
  }, [exp, name, text, vname, desc])
  if (!exp || (!src && !isNew)) return <div className="page"><div className="error">Variant {name} not found.</div></div>
  const save = async () => {
    setSaving(true)
    setErr('')
    try {
      const nm = vname.trim()
      if (!nm) throw new Error('name is required')
      if (nm !== (isNew ? null : name) && exp.variants.some((v) => v.name === nm)) throw new Error(`variant ${nm} already exists`)
      const body = unmergeVariant(exp.baseline, text, desc)
      const next = replaceVariant(exp, isNew ? null : name, nm, body)
      await api.saveSuiteYaml(p, s, suiteRel(yaml.suite.path, exp.file.path), next)
      await reload()
      if (nm !== name) go(link('p', p, 's', s, 'variants', slug, nm))
    } catch (e) {
      setErr(e instanceof Error ? e.message : String(e))
    }
    setSaving(false)
  }
  const cols = live ? live.d.columns.filter((c) => c.common === null || c.values[live.idx] !== c.common) : []
  const colEntries: Entry[] = cols.map((c) => {
    const sp = c.path.lastIndexOf(' ')
    const flag = sp > 0 && c.path[sp + 1] === '-'
    const group = flag ? c.path.slice(0, sp) : parentOf(c.path)
    const label = flag ? c.path.slice(sp + 1) : c.path.slice(group ? group.length + 1 : 0)
    return { path: c.path, group, label, type: 'scalar', shown: { kind: 'chip', text: c.values[live!.idx] }, locs: [] }
  })
  const shown = live ? groupEntries([...colEntries, ...live.d.entries[live.idx]]) : []
  const fileName = exp.file.path.split('/').pop()
  return (
    <div className="page">
      <Header
        title={isNew ? 'New variant' : `Variant ${name}`}
        sub={exp.file.path}
        actions={
          <>
            {!isNew && (
              <a className="btn" href={link('p', p, 's', s, 'variants', slug, '+new') + '?from=' + encodeURIComponent(name)}>
                Duplicate
              </a>
            )}
            <button
              className="btn"
              disabled={!dirty}
              onClick={() => {
                setText(origText)
                setVname(origName)
                setDesc(origDesc)
              }}
            >
              Discard
            </button>
            <button className="btn primary" disabled={!dirty || !!yerr || saving} onClick={save}>
              {saving ? 'Saving…' : 'Save'}
            </button>
          </>
        }
      />
      <div className="vd">
        <div className="card vd-main">
          <label className="fld">
            <span>Name</span>
            <input value={vname} onChange={(e) => setVname(e.target.value)} spellCheck={false} />
          </label>
          <label className="fld">
            <span>Description</span>
            <input value={desc} onChange={(e) => setDesc(e.target.value)} placeholder="What this variant changes" />
          </label>
          <div className="fld">
            <div className="fld-h">
              <span>Config</span>
              <span className="mono muted">
                {fileName} · variants.{vname || '…'} · baseline merged in
              </span>
            </div>
            <div className="edwrap">
              <Editor value={text} onChange={setText} marks={live?.marks} />
              <div className="edfoot">
                <span className={yerr || err ? 'bad' : 'ok'}>
                  <i className="dot" />
                  {err || yerr || 'Valid YAML'}
                </span>
                <span>{dirty ? 'modified' : 'unchanged'}</span>
              </div>
            </div>
          </div>
        </div>
        <div className="card vd-side">
          <h3>Differs from most variants</h3>
          <DiffTree groups={shown} empty={<span className="faint">—</span>} />
        </div>
      </div>
    </div>
  )
}
