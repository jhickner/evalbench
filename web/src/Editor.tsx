import { defaultKeymap, history, historyKeymap } from '@codemirror/commands'
import { yaml } from '@codemirror/lang-yaml'
import { HighlightStyle, syntaxHighlighting } from '@codemirror/language'
import { EditorState, RangeSetBuilder, StateEffect, StateField } from '@codemirror/state'
import { Decoration, EditorView, keymap, lineNumbers, ViewPlugin, type DecorationSet, type ViewUpdate } from '@codemirror/view'
import { tags as t } from '@lezer/highlight'
import { useEffect, useRef } from 'react'
import YAML from 'yaml'

export type Marks = { lines: number[]; ranges: { from: number; to: number }[]; notes?: Record<number, string> }

const style = HighlightStyle.define([
  { tag: [t.propertyName, t.definition(t.propertyName)], color: 'var(--color-ink)' },
  { tag: [t.string, t.number, t.bool, t.null, t.content, t.attributeValue], color: 'var(--color-muted)' },
  { tag: [t.punctuation, t.separator, t.squareBracket, t.brace], color: 'var(--color-ink)' },
  { tag: t.comment, color: '#A8ACB2', fontStyle: 'italic' },
])

const hang = ViewPlugin.fromClass(
  class {
    decorations: DecorationSet
    constructor(v: EditorView) {
      this.decorations = this.build(v)
    }
    update(u: ViewUpdate) {
      if (u.docChanged || u.viewportChanged) this.decorations = this.build(u.view)
    }
    build(v: EditorView) {
      const b = new RangeSetBuilder<Decoration>()
      for (const { from, to } of v.visibleRanges) {
        for (let pos = from; pos <= to; ) {
          const line = v.state.doc.lineAt(pos)
          const lead = line.text.length - line.text.trimStart().length
          const ind = lead + (line.text.trimStart().startsWith('- ') ? 2 : 0) + 4
          b.add(line.from, line.from, Decoration.line({ attributes: { style: `padding-left: calc(${ind}ch + 14px); text-indent: -${ind}ch` } }))
          pos = line.to + 1
        }
      }
      return b.finish()
    }
  },
  { decorations: (p) => p.decorations },
)

const setMarks = StateEffect.define<Marks>()
const marksField = StateField.define<DecorationSet>({
  create: () => Decoration.none,
  update(deco, tr) {
    deco = deco.map(tr.changes)
    for (const e of tr.effects) {
      if (!e.is(setMarks)) continue
      const doc = tr.state.doc
      const ds: { from: number; to: number; d: Decoration }[] = []
      for (const n of new Set(e.value.lines)) {
        if (n < 1 || n > doc.lines) continue
        const l = doc.line(n)
        ds.push({ from: l.from, to: l.from, d: Decoration.line({ class: 'cm-hl', attributes: e.value.notes?.[n] ? { 'data-note': e.value.notes[n] } : {} }) })
      }
      for (const r of e.value.ranges) if (r.to > r.from && r.to <= doc.length) ds.push({ from: r.from, to: r.to, d: Decoration.mark({ class: 'cm-hlv' }) })
      ds.sort((a, b) => a.from - b.from || (a.to === a.from ? -1 : 1))
      deco = Decoration.set(ds.map((x) => x.d.range(x.from, x.to)), true)
    }
    return deco
  },
  provide: (f) => EditorView.decorations.from(f),
})

export function yamlError(text: string) {
  const d = YAML.parseDocument(text)
  return d.errors.length ? d.errors[0].message.split('\n')[0] : ''
}

export default function Editor({ value, onChange, marks, readOnly, scrollLine, fill }: { value: string; onChange?: (v: string) => void; marks?: Marks; readOnly?: boolean; scrollLine?: number; fill?: boolean }) {
  const host = useRef<HTMLDivElement>(null)
  const view = useRef<EditorView | null>(null)
  const cb = useRef(onChange)
  cb.current = onChange
  useEffect(() => {
    const v = new EditorView({
      parent: host.current!,
      state: EditorState.create({
        doc: value,
        extensions: [
          lineNumbers(),
          history(),
          keymap.of([...defaultKeymap, ...historyKeymap]),
          yaml(),
          syntaxHighlighting(style),
          EditorView.lineWrapping,
          hang,
          marksField,
          EditorState.readOnly.of(!!readOnly),
          EditorView.updateListener.of((u) => {
            if (u.docChanged) cb.current?.(u.state.doc.toString())
          }),
        ],
      }),
    })
    view.current = v
    return () => v.destroy()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  useEffect(() => {
    const v = view.current
    if (v && v.state.doc.toString() !== value) v.dispatch({ changes: { from: 0, to: v.state.doc.length, insert: value } })
  }, [value])
  useEffect(() => {
    view.current?.dispatch({ effects: setMarks.of(marks ?? { lines: [], ranges: [] }) })
  }, [marks])
  useEffect(() => {
    const v = view.current
    if (!v || !scrollLine || scrollLine > v.state.doc.lines) return
    const l = v.state.doc.line(scrollLine)
    if (fill) {
      v.dispatch({ effects: EditorView.scrollIntoView(l.from, { y: 'start', yMargin: 40 }), selection: { anchor: l.from } })
      return
    }
    v.dispatch({ effects: EditorView.scrollIntoView(l.from, { y: 'center' }) })
    requestAnimationFrame(() => host.current?.querySelector('.cm-hl')?.scrollIntoView({ block: 'center' }))
  }, [scrollLine, fill])
  return <div className={'editor' + (fill ? ' fill' : '')} ref={host} />
}
