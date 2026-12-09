import type { SrcView } from './api'
import type { Loc, StarterEntry, TestSetup } from './testsetup'
import type { Nav, Src } from './SetupTabs'

const F = 'faults.yaml'
const R = 'tests/power-management/faults.yaml'
const L = (line: number): Loc => ({ file: F, rel: R, line })
const ID = 'pm_faults_shadow_retry_host_owner_devstat_delay_v2'
const BIG = 'firmware/platform/acme/widget3/rev70/pwr/devctl/devctrl_table_generated_from_wds_4410_rev_3_00_section_9_2_4.h'
const BIGSRC = '../../../devmodel/generated/wds4410/rev3.00/firmware/platform/acme/widget3/rev70/pwr/devctl/devctrl_table_generated_from_wds_4410_rev_3_00_section_9_2_4.h'

const REQUEST =
  "main.c is the power management driver for the widget I2C, I3C and UART controllers. Implement pm_set_dstate() as declared in pm.h for every device in enum pm_dev. pm.h lists the devices I2C0 to I2C3, I3C0 to I3C3 and UART0 to UART4. pm_set_dstate(dev, PM_D0, flags) leaves the device in D0: its power group powered up before the device is taken out of reset; the device powered and out of reset, with its DevStat read back with its PwrOk, ClkOk and ResetN state bits all 1; its D-state recorded as D0 Initialized and its device power as applied; for a UART, its 14.77 MHz clock enabled; and its signals selected on their pins: SCL and SDA for an I2C or I3C device, TXD and RXD for a UART, plus RTS_L and CTS_L when flags has PM_UART_FLOW. pm_set_dstate(dev, PM_D3COLD, flags) leaves the device in D3 Cold: reset asserted, its D-state recorded as D3 Cold and its device power as removed, and for a UART its 14.77 MHz clock disabled. A power group is powered down when no device in it remains out of reset. The pins of a device in D3 Cold are left as they are and may then be selected for another device. flags PM_SAVE applies only to PM_D3COLD and stores the device's register context before the device goes to D3 Cold. flags PM_RESTORE applies only to PM_D0 and restores the device's register context after the device is out of reset and its DevStat is read back as above. Return values: PM_OK on success; PM_EINVAL for an unknown device, state or flag, a flag that does not apply to the device or the requested state, or PM_UART_FLOW for a device without RTS_L and CTS_L signals; PM_EBUSY if a pin the request needs is selected for another device that is out of reset; PM_EACCES if DEVCTL register ownership cannot be obtained within 200 attempts; PM_EIO if the device's DevStat does not show PwrOk, ClkOk and ResetN state 1 within 200 reads after its reset is released, in which case the device is returned to D3 Cold, including its power group, and its clock and pins are left as they were before the call. Argument errors are reported before anything else. A device already in the requested state is left unchanged and the call returns PM_OK, whatever the flags. A call that returns PM_EINVAL, PM_EBUSY or PM_EACCES changes no register other than sw_lock. Faults can occur: the host can hold DEVCTL register ownership, a device's DevStat can confirm late or not at all, and a store or restore can hang or end with an error for the device. A store or restore that does not complete, or ends with an error for the device, is retried, up to 3 attempts in all; after the third failed attempt the call returns PM_EIO and leaves the device in the state it had before the call. The driver uses only the driver ownership bits of sw_lock. No device is left between states. Each call releases DEVCTL register ownership before it returns and completes within 6000 register accesses. Some devices can already be in D0 in the platform handoff state."
const ENV =
  "Firmware is main.c, which implements the functions declared in pm.h and does not define task(). A scenario defines task() and calls them; scenario.c is an example, and grading uses a different scenario that calls the functions in many orders. Firmware accesses registers only through mmio.h (mmio_read8/16/32, mmio_write8/16/32 by physical address). Register definitions are in WDS 4410 Rev 3.00 (Widget-3 controller, revision A0). The model covers the widget power, clock and pin registers; UART, I2C and I3C controller registers are out of scope. Initial register state is the platform handoff state for the task; firmware may read any register. model/scenario.h declares the model calls a scenario can make: model_checkpoint(label, rc) records rc and a register snapshot in report.json; model_sleep_wake() makes the system resume from sleep; model_fault(kind, index, n) injects a fault, where index is a Table 105 DevCtrl index: MODEL_FAULT_HOST_OWNER makes the host hold HostOwnReg for the next n register accesses (n < 0: until model_fault(MODEL_FAULT_HOST_OWNER, 0, 0)); MODEL_FAULT_DEVSTAT_STUCK keeps the device's ResetN state at 0 after its reset is released while n is not 0; MODEL_FAULT_DEVSTAT_DELAY delays the device's next reset release in DevStat by n reads of its DevStat register; MODEL_FAULT_SHADOW_HANG makes the device's next n store or restore requests hang; MODEL_FAULT_SHADOW_ERR makes the device's next n store or restore requests finish with its shadow_err bit set and its status bit unchanged. 'make run TASK=<id>' builds main.c and scenario.c against the model and writes report.json."
const SPEC = [
  'PWR::DEVCTL::DevCtrl_[00..1F] [D3 Device Control]            Reset: 7Dh',
  '_pwr0_aon; PWR::DEVCTL::DevCtrl_[00..1F]; 4002_1040h + 2*n',
  'Bits   Description',
  '7      SwOverride. Read-write. Reset: 0. 1=Software controls the power state.',
  '6:5    Reserved.',
  '4      SwResetN. Read-write. Reset: 1. 0=Assert reset to the device.',
  ...Array.from({ length: 34 }, (_, i) =>
    i % 3 === 0 ? `${3 - (i % 4 === 0 ? 0 : 1)}      ${['SwClkEn', 'PwrEn', 'TargetState', 'DevStat'][i % 4]}. Read-write. Reset: ${i % 2}.` : `       ${['ValidValues:', 'Value  Description', '00b    D0 Uninitialized.', '01b    D0 Initialized.', '10b    D3 Hot.', '11b    D3 Cold.'][i % 6]}`,
  ),
].join('\n')
const SYS_F =
  'You are working on a firmware task in the current directory. Hardware facts come only from the rules and datalog tools of the hwtool MCP server; there is no simulator in this variant, so do not call simulate or plan. Before writing any register, query the rule that governs it and cite the rule id in a comment next to the write.\n\nEdit files in the current directory and build with make. Work without asking questions. If a requirement cannot be met, say which one and why in answer.json instead of guessing. When the deliverables are written, reply with a short summary of what you did and list every rule id you relied on.\n'
const SYS_E = 'You are working on a firmware task. Be terse. Use the hwtool MCP server for hardware facts. Build with make. Reply with one line when done.\n'
const TASK = 'Task {{task}}: {{title}}\n\n{{request}}\n\nBoard: {{board}} rev {{board_rev}}\n\nDeliverables: {{deliverables}}\n\nConstraints:\n{{constraints}}\n\n{{environment}}\n\nReference excerpt (WDS 4410 §9.2.4):\n{{spec_excerpt}}\n'
const MAKE = 'CC ?= cc\nCFLAGS ?= -std=c99 -O1 -Wall -Wextra\nMODEL ?= model\nTASK ?= {{task}}\nREPORT ?= report.json\n\nSRCS := main.c $(wildcard scenario.c)\n\nfw: $(SRCS) $(MODEL)/libdevmodel.a\n\t$(CC) $(CFLAGS) -I$(MODEL) -Ifirmware -I. $(SRCS) $(MODEL)/libdevmodel.a -o fw\n\nrun: fw\n\t./fw $(TASK) $(REPORT)\n\nclean:\n\trm -f fw $(REPORT)\n\n.PHONY: fw run clean\n'

const sh = (from: string, to: string, line: number, render = false): StarterEntry => ({ from, to, render, own: false, loc: L(line) })
const own = (from: string, to: string, line: number): StarterEntry => ({ from, to, render: false, own: true, loc: L(line) })

const VARIANTS = ['A', 'A+S', 'B', 'C-', 'C', 'D', 'D+P', 'D+S', 'E-terse', 'E+S', 'F-rules-only', 'G', 'G+sim+plan+datalog-v2', 'H', 'H-no-mcp']
const EXP = 'experiments/arms-nightly-15.yaml'
const EL = (line: number): Loc => ({ file: EXP, rel: EXP, line })

export function fakeSetup(): TestSetup {
  return {
    fake: true,
    test: 'faults',
    id: ID,
    title: 'PM driver with injected faults',
    description: 'Retries store and restore up to three attempts while host ownership, DevStat and shadow-store faults are injected by a hidden grading scenario that calls the driver in many orders.',
    difficulty: 'hard',
    tags: ['hard', 'nightly'],
    file: F,
    rel: R,
    path: 'suites/devmodel/' + R,
    caseLine: 1204,
    caseEnd: 1320,
    vars: {
      id: ID,
      description: 'Retries store and restore up to three attempts while host ownership, DevStat and shadow-store faults are injected by a hidden grading scenario that calls the driver in many orders.',
      task: ID,
      title: 'PM driver with injected faults',
      request: REQUEST,
      board: 'Widget-3 EVB (QFN64, 2x LPDDR4)',
      deliverables: 'main.c, answer.json, build/pm_trace.log',
      constraints: '- Do not busy-wait longer than 200 DevStat reads per device.\n- Never write HostOwnReg; only the driver ownership bits of sw_lock.\n- Keep every register write within the documented reset mask of its field.\n- Log every retry to build/pm_trace.log as "<dev> <op> attempt <n> <result>".',
      environment: ENV,
      spec_excerpt: SPEC,
    },
    varLocs: { deliverables: L(1210) },
    prompt: { value: 'file://prompts/task-with-constraints-and-spec-excerpt.txt', loc: L(3) },
    starter: [
      sh('../../../devmodel/starter/main.c', 'main.c', 6),
      sh('../../workspace/Makefile', 'Makefile', 8, true),
      sh('../../../devmodel/generated/wds4410/rev3.00/firmware/', 'firmware/', 14),
      sh('../../../devmodel/model/', 'model/', 16),
      sh('../../../third_party/cmsis/include/', 'third_party/cmsis/core/include/', 18),
      sh('../../../devmodel/build-cache/', 'build/', 20),
      sh('../../../devmodel/report.schema.json', 'report.schema.json', 22),
      own('../../../devmodel/tasks/pm_faults/main.c', 'main.c', 1215),
      own('../../../devmodel/tasks/pm_faults/pm.h', 'pm.h', 1217),
      own('../../../devmodel/tasks/pm_faults/scenario.c', 'scenario.c', 1219),
      own('../../../devmodel/model/scenario.h', 'model/scenario.h', 1221),
    ],
    artifacts: { list: ['main.c', 'answer.json', 'build/**/*.log'], loc: L(24), own: false },
    setup: null,
    limits: { loc: L(26), file_kb: 1024, files: 2000, total_mb: 20 },
    threshold: { value: 0.8, loc: L(28) },
    asserts: [
      {
        own: false,
        loc: L(31),
        a: {
          type: 'checker',
          value: 'file://graders/grade_with_fault_matrix_and_register_snapshot_diff.py',
          timeout: 900,
          capture: ['build/report.json', 'build/checkpoints/*.json', 'build/pm_trace.log', 'build/fault_matrix/**/result-*.json'],
          hidden: [
            { from: '../../../devmodel/checker/check', to: 'check' },
            { from: '../../../devmodel/checker/', to: 'checker/' },
            { from: '../../../devmodel/golden/pm_faults_shadow_retry_host_owner_devstat_delay_v2/snapshots/', to: 'golden/pm_faults_expected_register_snapshots_after_each_checkpoint/' },
          ],
          weight: 2,
          metric: 'checker_score',
        },
      },
      { own: false, loc: L(44), a: { type: 'contains', value: 'PM_EIO', path: 'returns', weight: 0 } },
      { own: false, loc: L(47), a: { type: 'regex', value: '^(PM_OK|PM_EINVAL|PM_EBUSY|PM_EACCES|PM_EIO)( \\((retry [1-3]|host_owner|devstat_(stuck|delay)|shadow_(hang|err))\\))?$' } },
      { own: true, loc: L(1288), a: { type: 'tool_called', value: 'hwtool__rules_query', args: { register: 'PWR::DEVCTL::DevCtrl_', field: 'SwResetN' } } },
      { own: true, loc: L(1292), a: { type: 'tool_not_called', value: 'hwtool__simulate' } },
      {
        own: true,
        loc: L(1295),
        a: {
          type: 'llm-rubric',
          metric: 'rubric_retry_reasoning',
          threshold: 0.7,
          weight: 1,
          value:
            'The reply summarises a power management driver for PM driver with injected faults. Score 1.0 if it states, for each of the five fault kinds (host ownership held, DevStat stuck, DevStat delayed, shadow store hang, shadow store error), how the driver detects the fault, how many attempts it makes, and what state the device is left in after the last failed attempt, and every one of those statements matches the request. Score 0.5 if at least three fault kinds are covered correctly and none is described wrongly. Score 0 if any statement contradicts the request, for example claiming a fourth retry, leaving a device between states, or writing HostOwnReg.\n\nIgnore style, length and formatting. Do not reward restating the request without saying what the driver does.',
        },
      },
      {
        own: true,
        loc: L(1303),
        a: {
          type: 'jev',
          path: 'why_eio',
          value: 'Which condition does the answer give for pm_set_dstate() returning PM_EIO?',
          options: ['DEVCTL ownership not obtained within 200 attempts', 'A pin the request needs is selected for another device that is out of reset', 'DevStat not confirmed within 200 reads, or a store or restore failing 3 attempts', 'Any argument error'],
          expect: 'C',
        },
      },
    ],
    system: { key: 'defaults.system', value: 'file://prompts/system.txt', loc: { file: 'suite.yaml', rel: 'suite.yaml', line: 4 } },
    variants: VARIANTS.map((name) => ({
      name,
      sys:
        name === 'F-rules-only'
          ? { name, exp: 'arms-nightly-15', key: 'variants.F-rules-only.system', value: 'file://prompts/system-rules-only-with-datalog-and-no-simulator.txt', loc: EL(212) }
          : name === 'E-terse'
            ? { name, exp: 'arms-nightly-15', key: 'variants.E-terse.system', value: 'file://prompts/system-terse.txt', loc: EL(168) }
            : null,
    })),
    testsInFile: 38,
    defaultSel: BIG,
    defaultVariant: 'F-rules-only',
  }
}

type Fake = { size: number; binary?: boolean; text?: () => string; dir?: { path: string; size: number; binary?: boolean }[] }

function lines(n: number, f: (i: number) => string) {
  return Array.from({ length: n }, (_, i) => f(i)).join('\n') + '\n'
}

const bigText = () => {
  const head = [
    '/* Generated from WDS 4410 Rev 3.00 section 9.2.4 (PWR::DEVCTL). Do not edit; regenerate with tools/wds2h --section 9.2.4 --namespace PWR::DEVCTL. */',
    '#ifndef DEVCTRL_TABLE_GENERATED_FROM_WDS_4410_REV_3_00_SECTION_9_2_4_H',
    '#define DEVCTRL_TABLE_GENERATED_FROM_WDS_4410_REV_3_00_SECTION_9_2_4_H',
    '',
    '#include <stdint.h>',
    '',
    '#define DEVCTL_BASE                        0x40021000u',
    '#define DEVCTL_DEVCTRL(n)                  (DEVCTL_BASE + 0x40u + 2u * (n))',
    '#define DEVCTL_DEVSTAT(n)                  (DEVCTL_BASE + 0x41u + 2u * (n))',
    '',
    '/* Table 105: D3 device control indices */',
  ]
  const devs = ['I2C0', 'I2C1', 'I2C2', 'I2C3', 'UART0', 'UART1']
  const idx = [5, 6, 7, 8, 11, 12]
  const rest = devs.map((d, i) => `#define DEVCTL_DEV_${d.padEnd(28)}${String(idx[i]) + 'u'}   /* DevCtrl 0x400210${(0x40 + 2 * idx[i]).toString(16).toUpperCase()}, DevStat 0x400210${(0x41 + 2 * idx[i]).toString(16).toUpperCase()}; power group ${i < 4 ? 'SLP_PG1' : 'SLP_PG2'} */`)
  const body = lines(21604 - head.length - rest.length, (i) => (i % 40 === 0 ? '' : `#define DEVCTRL_FIELD_${String(i).padStart(5, '0')}_${['TGT_DSTATE_MASK', 'DEVICESTATE', 'PWREN', 'SWRESETN', 'SWCLKEN', 'SWOVERRIDE'][i % 6].padEnd(22)}(1u << ${i % 8})`))
  return [...head, ...rest].join('\n') + '\n' + body
}

const pyScript = () =>
  lines(412, (i) =>
    i === 0
      ? 'import json'
      : i < 9
        ? ['import os', 'import re', 'import shutil', 'import subprocess', 'import sys', 'from pathlib import Path', '', ''][i - 1]
        : i % 17 === 0
          ? `def step_${i}(ctx):`
          : `    ctx["m${i % 23}"] = ctx.get("m${i % 23}", 0) + ${i % 7}`,
  )

function dirOf(prefix: string, n: number, size: (i: number) => number, name: (i: number) => string) {
  return Array.from({ length: n }, (_, i) => ({ path: prefix + name(i), size: size(i) }))
}

const FAKES: Record<string, Fake> = {
  '../../../devmodel/starter/main.c': { size: 59, text: () => '#include "mmio.h"\n\nvoid task(void)\n{\n}\n' },
  '../../workspace/Makefile': { size: 0, text: () => MAKE },
  '../../../devmodel/generated/wds4410/rev3.00/firmware/': {
    size: 0,
    dir: [
      { path: 'platform/acme/widget3/rev70/pwr/devctl/devctrl_table_generated_from_wds_4410_rev_3_00_section_9_2_4.h', size: 933888 },
      { path: 'platform/acme/widget3/rev70/pwr/devctl/devstat_polling.c', size: 4198 },
      { path: 'platform/acme/widget3/rev70/pwr/devctl/pwrgood_ctrl.h', size: 1229 },
      ...dirOf('platform/acme/widget3/rev70/pwr/iomux/', 18, (i) => 900 + i * 37, (i) => `iomux_pin_${String(i * 7).padStart(3, '0')}.h`),
      ...dirOf('platform/acme/widget3/rev70/pwr/misc/', 9, (i) => 1400 + i * 113, (i) => ['cgpll.h', 'clkgen.h', 'misc_regs.h', 'osc.h', 'pmio.h', 'sleep.h', 'smi.h', 'strap.h', 'wdt.h'][i]),
    ],
  },
  '../../../devmodel/model/': {
    size: 0,
    dir: [
      { path: 'libdevmodel.a', size: 56976, binary: true },
      { path: 'libdevmodel-with-tracing.a', size: 5033164, binary: true },
      { path: 'mmio.h', size: 335 },
    ],
  },
  '../../../third_party/cmsis/include/': { size: 0, dir: dirOf('', 134, (i) => 2000 + i * 211, (i) => `cmsis_${['core', 'gcc', 'armclang', 'compiler', 'version'][i % 5]}_${i}.h`) },
  '../../../devmodel/build-cache/': { size: 0, dir: dirOf('', 41, (i) => 600 + i * 90, (i) => (i < 20 ? `obj/model_${i}.o.d` : `cache/${i}.json`)) },
  '../../../devmodel/report.schema.json': { size: 14336, text: () => lines(420, (i) => (i === 0 ? '{' : `  "field_${i}": {"type": "${i % 2 ? 'string' : 'integer'}"},`)) },
  '../../../devmodel/tasks/pm_faults/main.c': { size: 6144, text: () => lines(210, (i) => (i === 0 ? '#include "pm.h"' : `/* driver line ${i} */`)) },
  '../../../devmodel/tasks/pm_faults/pm.h': { size: 2355, text: () => lines(70, (i) => (i === 0 ? '#ifndef PM_H' : `#define PM_${i} ${i}`)) },
  '../../../devmodel/tasks/pm_faults/scenario.c': { size: 3174, text: () => lines(96, (i) => (i === 0 ? '#include "pm.h"' : `    pm_set_dstate(${i % 13}, PM_D0, 0);`)) },
  '../../../devmodel/model/scenario.h': { size: 343, text: () => '#ifndef SCENARIO_H\n#define SCENARIO_H\nvoid model_checkpoint(const char *label, int rc);\nvoid model_sleep_wake(void);\nvoid model_fault(int kind, int index, int n);\n#endif\n' },
  '../../../devmodel/checker/check': { size: 52680, binary: true },
  '../../../devmodel/checker/': { size: 0, dir: dirOf('', 14, (i) => 29400 - i * 1700, (i) => ['check', 'check.c', 'json.c', 'json.h', 'Makefile', 'rules.c', 'rules.h', 'snap.c', 'snap.h', 'trace.c', 'trace.h', 'faults.c', 'faults.h', 'util.h'][i]) },
  '../../../devmodel/golden/pm_faults_shadow_retry_host_owner_devstat_delay_v2/snapshots/': { size: 0, dir: dirOf('', 212, () => 15200, (i) => `checkpoint_${String(i).padStart(3, '0')}.json`) },
  'graders/grade_with_fault_matrix_and_register_snapshot_diff.py': { size: 18022, text: pyScript },
  'prompts/system.txt': { size: 318, text: () => 'You are working on a firmware task in the current directory. Information about the hardware is available through the tools of the hwtool MCP server. Edit files in the current directory and build with make. Work without asking questions. When the deliverables are written, reply with a short summary of what you did.\n' },
  'prompts/system-rules-only-with-datalog-and-no-simulator.txt': { size: 0, text: () => SYS_F },
  'prompts/system-terse.txt': { size: 0, text: () => SYS_E },
  'prompts/task-with-constraints-and-spec-excerpt.txt': { size: 0, text: () => TASK },
}

const hexOf = (b: string) =>
  Array.from({ length: 8 }, (_, r) => {
    const row = Array.from({ length: 16 }, (_, c) => (b.charCodeAt((r * 16 + c) % b.length) & 0xff).toString(16).padStart(2, '0'))
    const groups = Array.from({ length: 8 }, (_, g) => row[2 * g] + row[2 * g + 1]).join(' ')
    const asc = row.map((h) => {
      const c = parseInt(h, 16)
      return c >= 32 && c < 127 ? String.fromCharCode(c) : '.'
    })
    return `${(r * 16).toString(16).padStart(8, '0')}: ${groups}  ${asc.join('')}`
  }).join('\n')

function find(path: string): Fake | null {
  if (FAKES[path]) return FAKES[path]
  for (const [k, v] of Object.entries(FAKES)) {
    if (!v.dir || !path.startsWith(k)) continue
    const e = v.dir.find((x) => x.path === path.slice(k.length))
    if (e) return { size: e.size, binary: e.binary || /\.(a|o)$/.test(e.path) || e.path === 'check', text: e.path.endsWith('.h') || e.path.endsWith('.c') || e.path.endsWith('.json') ? () => (path === BIGSRC ? bigText() : lines(Math.max(3, Math.round(e.size / 40)), (i) => `/* ${e.path} line ${i + 1} */`)) : undefined }
  }
  return null
}

const cache = new Map<string, string>()

export function fakeSrc(): Src {
  const view = (path: string, full: boolean): SrcView => {
    const f = find(path)
    if (!f) return { path, size: 0, missing: true }
    if (f.dir) return { path, size: f.dir.reduce((a, x) => a + x.size, 0), dir: true, files: f.dir.map((x) => ({ ...x, binary: x.binary || /\.(a|o)$/.test(x.path) || x.path === 'check' })) }
    if (f.binary || !f.text) return { path, size: f.size, binary: true, ...(full ? { sha256: 'f4c2e1b0a99d7e3c5b8a6f1d2e3c4b5a69788766554433221100ffeeddccbbaa', type: `ar archive · 3 members: __.SYMDEF SORTED, model-r.o, trace-r.o · ${f.size.toLocaleString('en-US')} bytes`, hex: hexOf('!<arch>\n#1/20           17914929  501   20    100644  244       `\n__.SYMDEF SORTED') } : {}) }
    if (!cache.has(path)) cache.set(path, f.text())
    const text = cache.get(path)!
    const size = f.size || new TextEncoder().encode(text).length
    return { path, size, lines: text.replace(/\n$/, '').split('\n').length, ...(full ? { text, sha256: '0'.repeat(64) } : {}) }
  }
  return {
    stat: async (paths) => paths.map((p) => view(p, false)),
    file: async (path) => view(path, true),
    raw: () => '#',
  }
}

export const EMPTY_NAV: Nav = {
  href: () => '#',
  src: { stat: async () => [], file: async (path) => ({ path, size: 0, missing: true }), raw: () => '#' },
  t: {
    test: '',
    id: '',
    title: '',
    description: '',
    difficulty: '',
    tags: [],
    file: '',
    rel: '',
    path: '',
    caseLine: 0,
    caseEnd: 0,
    vars: {},
    varLocs: {},
    prompt: null,
    starter: [],
    artifacts: null,
    setup: null,
    limits: null,
    asserts: [],
    threshold: null,
    system: null,
    variants: [],
    testsInFile: 0,
  },
}
