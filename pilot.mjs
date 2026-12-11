import { spawn, execFile } from "node:child_process";
import { mkdtempSync, mkdirSync, writeFileSync, appendFileSync, readFileSync, rmSync, readdirSync, existsSync, cpSync, symlinkSync } from "node:fs";
import { tmpdir, homedir } from "node:os";
import { join, dirname } from "node:path";
import { fileURLToPath } from "node:url";
import { createServer } from "node:net";
import { promisify } from "node:util";

const arg = (k, d) => { const i = process.argv.indexOf("--" + k); return i > 0 ? process.argv[i + 1] : d; };
let BASE = arg("base", "http://127.0.0.1:7750");
const ROOT = dirname(fileURLToPath(import.meta.url));
const WIN = process.platform === "win32";
const EB = join(ROOT, WIN ? "evalbench.exe" : "evalbench");
const execP = promisify(execFile);
const OUT = arg("out", join(tmpdir(), "evalbench-pilot"));
const ONLY = (arg("only", "") || "").split(",").filter(Boolean);
const OPT = ["shots"];
const BUDGET = Number(arg("budget", ONLY.includes("shots") ? "150" : "60"));
const P = arg("project", "demo"), S = arg("suite", "bugfix");
const t0 = Date.now();
const sleep = ms => new Promise(r => setTimeout(r, ms));
const results = [];
mkdirSync(OUT, { recursive: true });

function findChrome() {
  const c = arg("chrome");
  if (c) return c;
  const root = process.env.PLAYWRIGHT_BROWSERS_PATH || (WIN ? join(process.env.LOCALAPPDATA || homedir(), "ms-playwright")
    : process.platform === "darwin" ? join(homedir(), "Library/Caches/ms-playwright") : join(homedir(), ".cache/ms-playwright"));
  const exe = "chrome-headless-shell" + (WIN ? ".exe" : "");
  for (const d of existsSync(root) ? readdirSync(root).sort().reverse() : []) {
    if (!d.startsWith("chromium_headless_shell")) continue;
    for (const sub of ["chrome-headless-shell-mac-arm64", "chrome-headless-shell-mac-x64", "chrome-headless-shell-linux64", "chrome-headless-shell-win64", ""]) {
      const p = join(root, d, sub, exe);
      if (existsSync(p)) return p;
    }
  }
  throw new Error("no headless chrome; pass --chrome");
}

const prof = mkdtempSync(join(tmpdir(), "eb-pilot-chrome-"));
const ch = spawn(findChrome(), ["--headless=new", "--remote-debugging-port=0", "--user-data-dir=" + prof, "--no-first-run", "--no-default-browser-check", "--hide-scrollbars", "--disable-gpu", "about:blank"], { stdio: ["ignore", "ignore", "pipe"] });
const wsUrl = await new Promise((res, rej) => { let b = ""; ch.stderr.on("data", d => { b += d; const m = b.match(/ws:\/\/[^\s]+/); if (m) res(m[0]); }); setTimeout(() => rej(new Error("chrome did not start")), 15000); });
const port = new URL(wsUrl).port;

async function tab() {
  const t = await (await fetch(`http://127.0.0.1:${port}/json/new?about:blank`, { method: "PUT" })).json();
  const ws = new WebSocket(t.webSocketDebuggerUrl);
  await new Promise(r => ws.addEventListener("open", r));
  let seq = 0;
  const pend = new Map();
  const errors = [];
  ws.addEventListener("message", e => {
    const m = JSON.parse(e.data);
    if (m.id && pend.has(m.id)) { const p = pend.get(m.id); pend.delete(m.id); m.error ? p.rej(new Error(m.error.message)) : p.res(m.result); }
    if (m.method === "Runtime.exceptionThrown") errors.push(m.params.exceptionDetails.exception?.description || m.params.exceptionDetails.text);
    if (m.method === "Runtime.consoleAPICalled" && m.params.type === "error") errors.push(m.params.args.map(a => a.value || a.description).join(" "));
  });
  const send = (method, params = {}) => new Promise((res, rej) => { const id = ++seq; pend.set(id, { res, rej }); ws.send(JSON.stringify({ id, method, params })); });
  await send("Page.enable"); await send("Runtime.enable");
  const ev = async expr => {
    const r = await send("Runtime.evaluate", { expression: expr, returnByValue: true, awaitPromise: true });
    if (r.exceptionDetails) throw new Error(r.exceptionDetails.exception?.description || r.exceptionDetails.text);
    return r.result.value;
  };
  let size = "";
  return {
    errors, ev, send,
    get size() { return size; },
    async viewport(w, h, scale = 1) { size = `${w}x${h}`; await send("Emulation.setDeviceMetricsOverride", { width: w, height: h, deviceScaleFactor: scale, mobile: w < 600 }); },
    async goto(hash, ready) {
      await send("Page.navigate", { url: BASE + "/#" + hash });
      await this.waitFor(ready);
    },
    async hash(hash, ready) { await ev(`location.hash = ${JSON.stringify(hash)}`); await this.waitFor(ready); },
    async waitFor(expr, ms = 8000) {
      const end = Date.now() + ms;
      let wait = 20;
      while (Date.now() < end) {
        try { if (await ev(expr)) return; } catch {}
        await sleep(wait); wait = Math.min(wait * 2, 200);
      }
      throw new Error(`${size}: timed out waiting for ${expr}`);
    },
    async shot(name) {
      const r = await send("Page.captureScreenshot", { format: "png", captureBeyondViewport: false });
      const f = join(OUT, `${name}-${size}.png`);
      writeFileSync(f, Buffer.from(r.data, "base64"));
      return f;
    },
    async shotTo(file) {
      const r = await send("Page.captureScreenshot", file.endsWith(".jpg") ? { format: "jpeg", quality: 82 } : { format: "png" });
      writeFileSync(file, Buffer.from(r.data, "base64"));
      return file;
    },
    close() { ws.close(); },
  };
}

function check(group, name, ok, detail = "") {
  results.push({ group, name, ok, detail });
}

async function expectedCases() {
  const y = await (await fetch(`${BASE}/api/p/${P}/suites/${S}/yaml`)).json();
  const out = [];
  for (const f of y.tests) {
    let cur = null, pad = "";
    for (const line of f.text.split("\n")) {
      let m = line.match(/^( *)- id: (\S+)/);
      if (m) { cur = { test: f.slug, id: m[2], tags: [], summary: "" }; pad = m[1] + "  "; out.push(cur); continue; }
      if (!cur || !line.startsWith(pad) || line[pad.length] === " ") continue;
      const l = line.slice(pad.length);
      m = l.match(/^tags: \[(.*)\]\s*$/);
      if (m) cur.tags = m[1].split(",").map(x => x.trim().replace(/^"(.*)"$/, "$1")).filter(Boolean);
      m = l.match(/^summary: (.*?)\s*$/);
      if (m) cur.summary = m[1].startsWith('"') ? JSON.parse(m[1]) : m[1];
    }
  }
  return out;
}

async function ownServer(ws) {
  let port = 0;
  while (!port) {
    const p = await new Promise(r => { const s = createServer(); s.listen(0, "127.0.0.1", () => { const q = s.address().port; s.close(() => r(q)); }); });
    if (WIN || await execP("lsof", ["-nP", `-iTCP:${p}`, "-sTCP:LISTEN"]).then(() => false, () => true)) port = p;
  }
  const proc = spawn(EB, ["serve", "-addr", `127.0.0.1:${port}`, ws], { stdio: "ignore" });
  const base = `http://127.0.0.1:${port}`;
  const end = Date.now() + 15000;
  let wait = 20;
  while (!(await fetch(base + "/api/projects").then(r => r.ok, () => false))) {
    if (Date.now() > end) { proc.kill(); throw new Error("evalbench serve did not start"); }
    await sleep(wait); wait = Math.min(wait * 2, 200);
  }
  return { base, kill: () => proc.kill() };
}

const hlLines = `[...document.querySelectorAll('.cm-line.cm-hl')].map(l => l.textContent)`;
const hlVisible = `(() => { const l = document.querySelector('.cm-line.cm-hl'); const sc = document.querySelector('.cm-scroller'); if (!l || !sc) return false; const a = l.getBoundingClientRect(), b = sc.getBoundingClientRect(); return a.top >= b.top - 1 && a.bottom <= b.bottom + 1 && a.top >= 0 && a.bottom <= innerHeight; })()`;

async function yamlLinks(G, t, base) {
  const rows = await t.ev(`[...document.querySelectorAll('.lrow.fy-row')].map(r => ({ id: r.querySelector('.id')?.textContent, href: r.getAttribute('href') }))`);
  const pick = rows[Math.floor(rows.length / 2)];
  await t.ev(`document.querySelector(${JSON.stringify(`.lrow.fy-row[href="${pick.href}"] .desc, .lrow.fy-row[href="${pick.href}"] .id`)}).click()`);
  await t.waitFor(`location.hash === ${JSON.stringify(pick.href)} && document.querySelectorAll('.ts-yaml .cm-line').length > 0`);
  const first = await t.ev(`document.querySelector('.ts-yaml .cm-line').textContent`);
  check(G, `${t.size} test row opens its yaml editor`, first.trim() === `id: ${pick.id}` && await t.ev(`document.querySelector('.ts-yaml .cm-content')?.contentEditable === 'true'`), first);
  await t.shot("test-yaml");
  await t.hash(base, `document.querySelectorAll('.lrow.fy-row').length > 0`);
  check(G, `${t.size} suite defaults row clickable`, await t.ev(`getComputedStyle(document.querySelector('.fy-defaults')).cursor === 'pointer'`));
  await t.ev(`document.querySelector('.fy-defaults .fy-dname').click()`);
  await t.waitFor(`location.hash.includes('/file/') && document.querySelectorAll('.cm-line.cm-hl').length > 0`);
  await t.waitFor(hlVisible, 2000).catch(() => {});
  const keys = await t.ev(hlLines);
  const lines = (await (await fetch(BASE + "/api/p/" + P + "/suites/" + S + "/yaml")).json()).tests[0].text.split("\n");
  const fk = lines.findIndex(l => /^[A-Za-z_]+:/.test(l) && !/^(name|description|cases):/.test(l));
  check(G, `${t.size} defaults row lands on first default`, keys[0] === lines[fk] && await t.ev(hlVisible), `${keys[0]} · ${keys.length} lines`);
  const save = await t.ev(`(() => { const b = [...document.querySelectorAll('.actions .btn')].find(b => b.textContent === 'Save'); const r = b?.getBoundingClientRect(); return !!r && r.bottom > 0 && r.top < innerHeight; })()`);
  check(G, `${t.size} file view editable with Save in view`, save && await t.ev(`document.querySelector('.cm-content')?.contentEditable === 'true'`));
  const over = await t.ev(`document.scrollingElement.scrollWidth - innerWidth`);
  check(G, `${t.size} file view no horizontal overflow`, over <= 0, `overflow ${over}px`);
  await t.shot("file-defaults");
  await t.hash(base, `document.querySelectorAll('.lrow.fy-row').length > 0`);
  const wd = await t.ev(`!!document.querySelector('.fy-defaults .fy-wdbtn')`);
  if (wd) {
    await t.ev(`document.querySelector('.fy-defaults .fy-wdbtn').click()`);
    await t.waitFor(`location.hash.includes('wd=') && !!document.querySelector('.fy-wd')`);
    check(G, `${t.size} workdir button stays on tests page`, !(await t.ev(`location.hash.includes('/file/')`)));
  }
}

async function testTabs(G, t, base) {
  const href = await t.ev(`document.querySelector('.lrow.fy-row').getAttribute('href')`);
  await t.hash(href.slice(1), `document.querySelectorAll('.tabs a').length >= 3`);
  const tabs = await t.ev(`[...document.querySelectorAll('.tabs a')].map(a => ({ t: a.querySelector('span').textContent, n: a.querySelector('.n')?.textContent ?? null, href: a.getAttribute('href') }))`);
  const wd = tabs.find(x => x.t === "Workdir");
  if (wd) {
    await t.hash(wd.href.slice(1), `!!document.querySelector('.ts-file .fc-h, .ts-script .ts-sh')`);
    check(G, `${t.size} workdir tab shows a file or setup script`, wd.n === null || Number(wd.n) > 0, JSON.stringify(wd));
    await t.shot("test-workdir");
  }
  const pr = tabs.find(x => x.t === "Prompt");
  await t.hash(pr.href.slice(1), `!!document.querySelector('.ts-pc')`);
  await t.waitFor(`!document.querySelector('.ts-pc .ts-sys')?.textContent.startsWith('Loading') && !!document.querySelector('.ts-pbody, .ts-pc .fnote')`);
  const blocks = await t.ev(`[...document.querySelectorAll('.ts-blk')].map(b => { const sm = b.parentElement.querySelector('.ts-pg small')?.textContent || ''; const m = sm.match(/^(\\d+) lines$/); return { want: m ? Number(m[1]) : null, got: b.querySelector('.ts-bt').textContent.split('\\n').length }; })`);
  check(G, `${t.size} prompt blocks render every line`, blocks.every(b => b.want === null || b.want === b.got), JSON.stringify(blocks.filter(b => b.want)));
  await t.shot("test-prompt");
  await t.hash(base, `document.querySelectorAll('.lrow.fy-row').length > 0`);
}

const groups = {
  async titles() {
    const G = "titles";
    const ws = mkdtempSync(join(tmpdir(), "eb-titles-"));
    const proj = join(ws, "demo");
    cpSync(join(ROOT, "examples/demo"), proj, { recursive: true });
    let srv;
    try {
      await execP(EB, ["run", "-n", "1", "-v", "base", "-repeats", "1", "suites/bugfix/experiments/agents.yaml"], { cwd: proj, maxBuffer: 1 << 24 });
      srv = await ownServer(ws);
      const html = await (await fetch(srv.base + "/")).text();
      const icons = [...html.matchAll(/<link rel="(?:icon|apple-touch-icon)" href="([^"]+)"/g)].map(m => m[1]);
      for (const href of [...icons, "/favicon.ico"]) {
        const r = await fetch(srv.base + href);
        const len = (await r.arrayBuffer()).byteLength;
        check(G, `${href} serves`, r.status === 200 && len > 0, `${r.status} ${r.headers.get("content-type")} ${len}B`);
      }
      check(G, "index links svg favicon", icons.includes("/favicon.svg"), icons.join(" "));
      const y = await (await fetch(`${srv.base}/api/p/demo/suites/bugfix/yaml`)).json();
      const suite = y.name || "bugfix";
      const run = (await (await fetch(`${srv.base}/api/p/demo/suites/bugfix/experiments/agents/runs`)).json())[0];
      const rd = await (await fetch(`${srv.base}/api/p/demo/suites/bugfix/experiments/agents/runs/${run.id}`)).json();
      const res = rd.results[0];
      const t = await tab();
      await t.viewport(1440, 900, 1);
      await t.send("Page.navigate", { url: srv.base + "/#/p/demo/s/bugfix/tests" });
      await t.waitFor(`document.querySelectorAll('.lrow.fy-row').length > 0`);
      const tests = await t.ev(`document.querySelector('.head h1').textContent`);
      const testHref = await t.ev(`document.querySelector('.lrow.fy-row').getAttribute('href')`);
      const pages = [
        ["tests", "/p/demo/s/bugfix/tests", `document.querySelectorAll('.lrow.fy-row').length > 0`, `${tests} · ${suite} · evalbench`],
        ["test detail", testHref.slice(1), `document.querySelectorAll('.tabs a').length >= 3`, null],
        ["variants", "/p/demo/s/bugfix/variants", `document.querySelector('.head h1')?.textContent === 'Variants'`, `Variants · ${suite} · evalbench`],
        ["variant detail", "/p/demo/s/bugfix/variants/agents/base", `document.querySelector('.head h1')?.textContent === 'Variant base'`, `Variant base · ${suite} · evalbench`],
        ["runs", "/p/demo/s/bugfix/runs", `document.querySelector('.head h1')?.textContent === 'Runs'`, `Runs · ${suite} · evalbench`],
        ["run", `/p/demo/s/bugfix/runs/agents/${run.id}`, `document.querySelector('.head h1')?.textContent.startsWith('Run #')`, `Run #${run.id}${run.label ? ` · ${run.label}` : ""} · ${suite} · evalbench`],
        ["cell", `/p/demo/s/bugfix/runs/agents/${run.id}/${res.arm}/${res.test}/${res.case_id}`, `!!document.querySelector('.head h1 .tlink')`, null],
        ["file", "/p/demo/s/bugfix/file/suite.yaml", `document.querySelector('.head h1')?.textContent === 'suite.yaml'`, `suite.yaml · ${suite} · evalbench`],
        ["settings", "/p/demo/settings", `document.querySelector('.head h1')?.textContent === 'Settings'`, "Settings · evalbench"],
      ];
      const seen = new Set();
      for (const [name, hash, ready, want] of pages) {
        await t.hash(hash, ready);
        let exp = want;
        if (name === "test detail") exp = `${await t.ev(`document.querySelector('.head h1').textContent`)} · ${suite} · evalbench`;
        if (name === "cell") exp = `${await t.ev(`document.querySelector('.head h1').textContent`)} · Run #${run.id} · ${suite} · evalbench`;
        await t.waitFor(`document.title === ${JSON.stringify(exp)}`, 2000).catch(() => {});
        const got = await t.ev(`document.title`);
        seen.add(got);
        check(G, `${name} title`, got === exp, got);
      }
      check(G, "titles differ per page", seen.size === pages.length, `${seen.size}/${pages.length}`);
      check(G, "no console errors", t.errors.length === 0, t.errors.slice(0, 2).join(" | "));
      t.close();
    } finally {
      srv?.kill();
      rmSync(ws, { recursive: true, force: true });
    }
  },
  async tags() {
    const G = "tags";
    const exp = await expectedCases();
    const tagged = exp.filter(c => c.tags.length);
    const counts = new Map();
    for (const c of exp) for (const t of c.tags) counts.set(t, (counts.get(t) || 0) + 1);
    const pick = [...counts].sort((a, b) => a[1] - b[1])[0];
    check(G, "suite has tagged questions", tagged.length > 0, `${tagged.length}/${exp.length}`);
    const sizes = [[1440, 900], [768, 1024], [390, 844]];
    await Promise.all(sizes.map(async ([w, h]) => {
      const t = await tab();
      await t.viewport(w, h);
      await t.goto(`/p/${P}/s/${S}`, `document.querySelectorAll('.lrow.fy-row').length > 0`);
      const rows = await t.ev(`[...document.querySelectorAll('.lrow.fy-row')].map(r => ({ id: r.querySelector('.id')?.textContent, chips: [...r.querySelectorAll('.id-l .tchip')].map(c => c.textContent), sum: r.querySelector('.desc.sum')?.textContent || '', chipOver: [...r.querySelectorAll('.tchip')].some(c => c.getBoundingClientRect().right > innerWidth + 0.5) }))`);
      check(G, `${t.size} row count`, rows.length === exp.length, `${rows.length} rows, ${exp.length} in yaml`);
      const byId = new Map(exp.map(c => [c.id, c]));
      const bad = rows.filter(r => JSON.stringify(r.chips) !== JSON.stringify((byId.get(r.id)?.tags ?? []).filter(x => x !== r.id)));
      check(G, `${t.size} chips match yaml tags`, bad.length === 0, bad.slice(0, 3).map(r => r.id).join(","));
      const withSum = exp.filter(c => c.summary);
      const sumBad = rows.filter(r => (byId.get(r.id)?.summary ?? "") !== r.sum);
      check(G, `${t.size} summaries shown`, sumBad.length === 0, `${withSum.length} summaries in yaml; mismatched ${sumBad.slice(0, 3).map(r => r.id).join(",")}`);
      const over = await t.ev(`document.scrollingElement.scrollWidth - innerWidth`);
      check(G, `${t.size} no horizontal overflow`, over <= 0 && !rows.some(r => r.chipOver), `overflow ${over}px`);
      await t.ev(`document.querySelector('.lrow.fy-row').scrollIntoView({ block: 'start' })`);
      await t.shot("tests");
      if (pick) {
        await t.hash(`/p/${P}/s/${S}/tests?tag=${encodeURIComponent(pick[0])}`, `document.querySelectorAll('.lrow.fy-row').length === ${pick[1]}`);
        const sel = await t.ev(`document.querySelector('.tagf select')?.value`);
        const vis = await t.ev(`(() => { const r = document.querySelector('.tagf select')?.getBoundingClientRect(); return !!r && r.width > 0 && r.right <= innerWidth + 0.5; })()`);
        check(G, `${t.size} tag filter ${pick[0]}`, sel === pick[0] && vis, `select=${sel} visible=${vis}`);
        await t.ev(`document.querySelector('.lrow.fy-row').scrollIntoView({ block: 'start' })`);
        await t.shot("tests-filtered");
        await t.hash(`/p/${P}/s/${S}/tests?view=diff&tag=${encodeURIComponent(pick[0])}`, `document.querySelectorAll('.lrow:not(.lhead)').length === ${pick[1]}`);
        check(G, `${t.size} tag filter in differences view`, true);
      }
      const one = withSum[0] || tagged[0];
      if (one) {
        await t.hash(`/p/${P}/s/${S}/tests/${one.test}/${one.id}`, `!!document.querySelector('.ts-tag')`);
        const d = await t.ev(`({ h: document.querySelector('.hdesc')?.textContent || '', tags: [...document.querySelectorAll('.ts-tag')].map(x => x.textContent) })`);
        check(G, `${t.size} question page summary and tags`, (!one.summary || d.h === one.summary) && one.tags.every(x => d.tags.includes(x)), d.h.slice(0, 60));
        const o2 = await t.ev(`document.scrollingElement.scrollWidth - innerWidth`);
        check(G, `${t.size} question page no horizontal overflow`, o2 <= 0, `overflow ${o2}px`);
        await t.shot("question");
      }
      check(G, `${t.size} no console errors`, t.errors.length === 0, t.errors.slice(0, 2).join(" | "));
      t.close();
    }));
  },
  async stress() {
    const G = "stress";
    const one = (await expectedCases())[0];
    check(G, "suite has a question", !!one);
    if (!one) return;
    const sizes = [[1440, 900], [768, 1024], [390, 844]];
    await Promise.all(sizes.map(async ([w, h]) => {
      const t = await tab();
      await t.viewport(w, h);
      const base = `/p/${P}/s/${S}/tests/${one.test}/${one.id}?stress=1`;
      await t.goto(base, `!!document.querySelector('.fake-tag')`);
      for (const [tb, want] of [["workdir", "devctrl_table_generated_from_wds_4410"], ["prompt", "WDS 4410"], ["vars", "Widget-3 EVB"], ["grader", "PWR::DEVCTL::DevCtrl_"]]) {
        await t.hash(`${base}&tab=${tb}`, `document.body.innerText.includes(${JSON.stringify(want)})`);
        const over = await t.ev(`document.scrollingElement.scrollWidth - innerWidth`);
        check(G, `${t.size} ${tb} shows fake setup`, over <= 0, `overflow ${over}px`);
        if (tb === "prompt") {
          const blocks = await t.ev(`[...document.querySelectorAll('.ts-blk')].map(b => { const m = (b.parentElement.querySelector('.ts-pg small')?.textContent || '').match(/^(\\d+) lines$/); return { want: m ? Number(m[1]) : null, got: b.querySelector('.ts-bt').textContent.split('\\n').length }; })`);
          check(G, `${t.size} long prompt blocks render every line`, blocks.some(b => b.want) && blocks.every(b => b.want === null || b.want === b.got), JSON.stringify(blocks.filter(b => b.want)));
        }
        await t.shot(`stress-${tb}`);
      }
      check(G, `${t.size} no console errors`, t.errors.length === 0, t.errors.slice(0, 2).join(" | "));
      t.close();
    }));
  },
  async suite() {
    const G = "suite";
    const sizes = [[1440, 900], [768, 1024], [390, 844]];
    await Promise.all(sizes.map(async ([w, h]) => {
      const t = await tab();
      await t.viewport(w, h);
      const base = `/p/${P}/s/${S}/tests`;
      await t.goto(base, `document.querySelectorAll('.lrow.fy-row').length > 0`);
      await t.ev(`document.fonts.ready.then(() => true)`);
      const tabs = await t.ev(`[...document.querySelectorAll('.stabs a')].map(a => ({ t: a.querySelector('span').textContent, fs: parseFloat(getComputedStyle(a).fontSize), on: a.classList.contains('on'), bw: parseFloat(getComputedStyle(a).borderBottomWidth) }))`);
      check(G, `${t.size} suite tabs`, tabs.map(x => x.t).join() === "Tests,Variants,Runs" && tabs.every(x => x.fs >= 16) && tabs[0].on && tabs[0].bw >= 3, JSON.stringify(tabs.map(x => x.fs)));
      const ty = await t.ev(`(() => { const r = document.querySelector('.lrow.fy-row'); const f = r.querySelector('.ttl') || r.querySelector('.id'); const d = r.querySelector('.desc'); return { t: parseFloat(getComputedStyle(f).fontSize), d: d ? parseFloat(getComputedStyle(d).fontSize) : 14 }; })()`);
      check(G, `${t.size} test title and description sizes`, ty.t >= 16 && ty.d >= 14, JSON.stringify(ty));
      const over = await t.ev(`document.scrollingElement.scrollWidth - innerWidth`);
      check(G, `${t.size} tests no horizontal overflow`, over <= 0, `overflow ${over}px`);
      await t.waitFor(`!!document.querySelector('.fy-defaults .refsum') || !document.querySelector('.fy-defaults')`, 3000).catch(() => {});
      if (w > 860 && await t.ev(`!!document.querySelector('.fy-defaults .refsum')`)) {
        const edge = await t.ev(`(() => { const a = document.querySelector('.fy-defaults .refsum .btn').getBoundingClientRect(), c = document.querySelector('.fy-defaults').getBoundingClientRect(), l = document.querySelector('.tlist').getBoundingClientRect(), n = document.querySelector('.fy-defaults .fy-dname').getBoundingClientRect(), i = document.querySelector('.lrow.fy-row .id').getBoundingClientRect(); const pr = parseFloat(getComputedStyle(document.querySelector('.fy-defaults')).paddingRight) + 1; return { right: Math.round(c.right - pr - a.right), lright: Math.round(c.right - l.right), left: Math.round(n.left - i.left) }; })()`);
        check(G, `${t.size} defaults card edges line up with the table`, edge.right === 0 && edge.lright === 0 && edge.left === 0, JSON.stringify(edge));
      }
      const tagsInline = await t.ev(`[...document.querySelectorAll('.lrow.fy-row')].every(r => [...r.querySelectorAll('.id-l > *')].every(x => Math.abs((x.getBoundingClientRect().top + x.getBoundingClientRect().bottom) / 2 - (r.querySelector('.id').getBoundingClientRect().top + r.querySelector('.id').getBoundingClientRect().bottom) / 2) < 2 || x.getBoundingClientRect().top > r.querySelector('.id').getBoundingClientRect().bottom - 1))`);
      check(G, `${t.size} tags inline with id and difficulty`, tagsInline);
      const side = await t.ev(`(async () => { const n = (await (await fetch('/api/p/${P}')).json()).suites.length; const el = document.querySelector('.suites'); return { n, kids: el.children.length, items: el.querySelectorAll('a.side-i').length }; })()`);
      check(G, `${t.size} sidebar lists exactly the suites`, side.kids === side.n + 1 && side.items === side.n, JSON.stringify(side));
      await t.shot("suite-top");
      await t.ev(`document.querySelector('.lrow.fy-row').scrollIntoView({ block: 'start' })`);
      await t.shot("suite-rows");
      await yamlLinks(G, t, base);
      await testTabs(G, t, base);
      check(G, `${t.size} no console errors`, t.errors.length === 0, t.errors.slice(0, 2).join(" | "));
      t.close();
    }));
    const ws = mkdtempSync(join(tmpdir(), "eb-edit-"));
    cpSync(join(ROOT, "examples/demo"), join(ws, "demo"), { recursive: true });
    const srv = await ownServer(ws);
    const file = join(ws, "demo/suites/bugfix/fixes.yaml");
    const orig = readFileSync(file, "utf8");
    const t = await tab();
    const keep = BASE;
    try {
      BASE = srv.base;
      await t.viewport(1440, 900);
      await t.goto(`/p/demo/s/bugfix/file/fixes.yaml?line=3&to=3`, `document.querySelectorAll('.cm-line.cm-hl').length === 1`);
      const typeAtEnd = async text => {
        await t.ev(`document.querySelector('.cm-content').focus()`);
        for (const type of ["rawKeyDown", "keyUp"]) await t.send("Input.dispatchKeyEvent", { type, key: "End", code: "End", windowsVirtualKeyCode: 35, modifiers: 4 });
        await t.send("Input.insertText", { text });
      };
      const saveBtn = `[...document.querySelectorAll('.actions .btn')].find(b => b.textContent === 'Save')`;
      await typeAtEnd("\nbogus_key: 1");
      await t.waitFor(`!${saveBtn}.disabled`);
      await t.ev(`${saveBtn}.click()`);
      await t.waitFor(`document.querySelector('.edfoot .bad')?.textContent.includes('bogus_key')`);
      check(G, "invalid test file rejected with error, file kept", readFileSync(file, "utf8") === orig, await t.ev(`document.querySelector('.edfoot .bad').textContent`));
      await t.ev(`[...document.querySelectorAll('.actions .btn')].find(b => b.textContent === 'Discard').click()`);
      await t.waitFor(`${saveBtn}.disabled`);
      await typeAtEnd("\n");
      await t.waitFor(`!${saveBtn}.disabled`);
      await t.ev(`${saveBtn}.click()`);
      await t.waitFor(`${saveBtn}.disabled && document.querySelector('.edfoot').textContent.includes('unchanged')`);
      const now = readFileSync(file, "utf8");
      check(G, "valid edit saved to disk", now !== orig && now.replace(/\s+$/, "") === orig.replace(/\s+$/, ""), `${orig.length} -> ${now.length} bytes`);
      const r = await fetch(`${srv.base}/api/p/demo/suites/bugfix/yaml/fixes.yaml`, { method: "PUT", body: JSON.stringify({ text: now.replace("file://prompts/task.txt", "file://prompts/missing.txt") }) });
      const j = await r.json().catch(() => ({}));
      check(G, "edit that breaks an experiment rejected, file kept", !r.ok && /experiments\/agents\.yaml/.test(j.error ?? "") && readFileSync(file, "utf8") === now, j.error);
      const r2 = await fetch(`${srv.base}/api/p/demo/suites/bugfix/yaml/..%2F..%2Fevalbench.yaml`, { method: "PUT", body: JSON.stringify({ text: "x: 1\n" }) });
      check(G, "write outside suite rejected", !r2.ok, String(r2.status));
      check(G, "edit no console errors", t.errors.length === 0, t.errors.slice(0, 2).join(" | "));
    } finally {
      BASE = keep;
      t.close();
      srv.kill();
      rmSync(ws, { recursive: true, force: true });
    }
  },
  async exec() {
    const G = "exec";
    const ws = mkdtempSync(join(tmpdir(), "eb-exec-"));
    const proj = join(ws, "demo"), sd = join(proj, "suites/bugfix");
    cpSync(join(ROOT, "examples/demo"), proj, { recursive: true });
    const eb = (args, env) => execP(EB, args, { cwd: proj, maxBuffer: 1 << 24, env: env ? { ...process.env, ...env } : process.env })
      .then(r => ({ code: 0, out: r.stdout + r.stderr }), e => ({ code: e.code, out: (e.stdout || "") + (e.stderr || "") }));
    const X = "suites/bugfix/experiments/agents.yaml";
    const tests = join(sd, "fixes.yaml"), orig = readFileSync(tests, "utf8");
    let srv;
    const graders = extra => writeFileSync(tests, orig.replace("    capture: [report.txt]\n", "    capture: [report.txt]\n" + extra.map(g => `  - {type: script, value: file://checkers/${g}}\n`).join("")));
    try {
      writeFileSync(join(sd, "checkers/okpy"), `#!/usr/bin/env python3\nimport json, sys\nsys.stdin.read()\nprint(json.dumps({"pass": True}))\n`);
      writeFileSync(join(sd, "checkers/nopy"), `#!/usr/bin/env python3\nimport json, sys\nsys.stdin.read()\nprint(json.dumps({"pass": False}))\n`);
      writeFileSync(join(sd, "checkers/ok.sh"), `cat >/dev/null\necho '{"pass": true}'\n`);
      writeFileSync(join(sd, "checkers/hang.py"), `import os, subprocess, sys, time\np = subprocess.Popen([sys.executable, "-c", "import time; time.sleep(60)"])\nopen(os.path.join(os.environ["EVALBENCH_SUITE_DIR"], "hang.pid"), "w").write(str(p.pid))\ntime.sleep(60)\n`);
      graders(["okpy", "ok.sh"]);
      let r = await eb(["refcheck", "-cases", "paginate", "suites/bugfix"]);
      check(G, "shebang script and .sh graders pass", r.code === 0 && /PASS\s+fixes\/paginate/.test(r.out), r.out.trim());
      graders(["nopy"]);
      r = await eb(["refcheck", "-cases", "paginate", "suites/bugfix"]);
      check(G, "failing shebang grader fails the case", r.code !== 0 && /FAIL\s+fixes\/paginate/.test(r.out), r.out.trim());
      graders(["hang.py, timeout: 1"]);
      r = await eb(["refcheck", "-cases", "paginate", "suites/bugfix"]);
      const pid = Number(readFileSync(join(sd, "hang.pid"), "utf8"));
      const alive = (() => { try { process.kill(pid, 0); return true; } catch { return false; } })();
      check(G, "grader timeout kills the grader's child processes", /timed out after 1s/.test(r.out) && pid > 0 && !alive, `pid ${pid} alive=${alive}; ${r.out.trim()}`);
      writeFileSync(tests, orig);
      srv = await ownServer(ws);
      const api = `${srv.base}/api/p/demo/suites/bugfix/experiments/agents`;
      const start = await (await fetch(`${api}/run`, { method: "POST", body: JSON.stringify({ variants: ["base"], cases: ["fixes/paginate"] }) })).json();
      let run, wait = 20;
      const end = Date.now() + 30000;
      while (!(run = (await (await fetch(`${api}/runs`)).json()).find(x => x.id === start.run_id && x.status !== "running")) && Date.now() < end) { await sleep(wait); wait = Math.min(wait * 2, 250); }
      const show = await eb(["show", X, "base", "paginate"]);
      check(G, "server-launched run with stub agent and checker grader completes", run?.status === "done" && /pass=true/.test(show.out), `${JSON.stringify(start)} ${run?.status} | ${show.out.split("\n")[0]}`);
      const d = await eb(["files", "-diff", X, "base", "paginate", "paginate.py"]);
      check(G, "files -diff prints a unified diff", d.code === 0 && d.out.startsWith("--- starter/paginate.py\n+++ work/paginate.py\n@@ "), d.out.split("\n").slice(0, 3).join(" | "));
      if (!WIN) {
        const bin = join(ws, "bin");
        mkdirSync(bin);
        const { stdout: git } = await execP("sh", ["-c", "command -v git"]);
        symlinkSync(git.trim(), join(bin, "git"));
        const g = await eb(["files", "-diff", X, "base", "paginate", "paginate.py"], { PATH: bin });
        check(G, "files -diff with only git on PATH matches diff", g.code === 0 && g.out === d.out, g.out.split("\n").slice(0, 3).join(" | "));
      }
    } finally {
      srv?.kill();
      rmSync(ws, { recursive: true, force: true });
    }
  },
  async expected() {
    const G = "expected";
    const ws = mkdtempSync(join(tmpdir(), "eb-expected-"));
    const proj = join(ws, "demo"), sd = join(proj, "suites/qa");
    cpSync(join(ROOT, "examples/demo"), proj, { recursive: true });
    const N = 250;
    writeFileSync(join(sd, "bulk.yaml"), `name: Bulk\nprompt: "{{question}}"\nassert:\n  - {type: script, value: file://graders/grade.py}\ncases:\n` +
      Array.from({ length: N }, (_, i) => `  - id: bulk-${i + 1}\n    vars: {question: "What is ${i} plus one?", expected: "answer-${i + 1}"}\n`).join(""));
    const longLines = Array.from({ length: 48 }, (_, i) => i % 7 === 3 ? `    indented step ${i + 1}: keep the leading spaces` : `step ${i + 1}: ${"check the reading against the limit and record the value ".repeat(1 + i % 3).trim()}`);
    longLines.push("sha256:" + "0123456789abcdef".repeat(24));
    appendFileSync(join(sd, "answers.yaml"), `  - id: long-answer\n    vars:\n      question: List every step of the procedure.\n      expected: |-\n${longLines.map(l => "        " + l).join("\n")}\n`);
    let srv;
    const keep = BASE;
    try {
      await execP(EB, ["run", "suites/qa/experiments/qa.yaml"], { cwd: proj, maxBuffer: 1 << 24 });
      const rc = await execP(EB, ["refcheck", "suites/bugfix"], { cwd: proj, maxBuffer: 1 << 24 }).then(r => r.stdout, e => e.stdout + e.stderr);
      srv = await ownServer(ws);
      BASE = srv.base;
      const bapi = `${BASE}/api/p/demo/suites/bugfix`;
      const bcases = (await (await fetch(`${bapi}/tests/fixes`)).json()).cases.map(c => c.case);
      const bwant = Object.fromEntries(bcases.map(c => [c.id, c.vars?.expected]));
      check(G, "every demo bugfix test has vars.expected", bcases.length === 12 && bcases.every(c => typeof c.vars?.expected === "string" && c.vars.expected.length > 0), bcases.filter(c => !c.vars?.expected).map(c => c.id).join(","));
      const refs = await (await fetch(`${bapi}/references`)).json();
      const probe = refs.map(r => ({ id: r.case_id, pass: r.check?.pass, eo: r.check?.grades.flatMap(g => g.checks ?? []).find(c => c.name === "expected_output") }));
      check(G, "demo references pass the grader, expected_output check included", (rc.match(/^PASS\s/gm) || []).length === 12 && probe.length === 12 && probe.every(x => x.pass && x.eo?.pass), probe.filter(x => !x.pass || !x.eo?.pass).map(x => x.id).join(",") || rc.trim().split("\n").slice(-2).join(" | "));
      const qcases = (await (await fetch(`${BASE}/api/p/demo/suites/qa/tests/answers`)).json()).cases.map(c => c.case);
      check(G, "every demo qa test has vars.expected", qcases.every(c => c.vars?.expected), qcases.filter(c => !c.vars?.expected).map(c => c.id).join(","));
      const api = `${BASE}/api/p/demo/suites/qa`;
      const cases = (await (await fetch(`${api}/tests/answers`)).json()).cases.map(c => c.case);
      const want = Object.fromEntries(cases.map(c => [c.id, c.vars.expected]));
      const runs = await (await fetch(`${api}/experiments/qa/runs`)).json();
      const run = runs.find(r => r.status === "done");
      check(G, "qa run done", !!run, JSON.stringify(runs.map(r => r.status)));
      const sizes = [[1440, 900], [1024, 768], [768, 1024], [390, 844]];
      await Promise.all(sizes.map(async ([w, h]) => {
        const t = await tab();
        await t.viewport(w, h);
        await t.goto(`/p/demo/s/bugfix/tests`, `document.querySelectorAll('.lrow.fy-row').length === 12`);
        const brows = await t.ev(`[...document.querySelectorAll('.lrow.fy-row')].map(r => ({ id: r.querySelector('.id').textContent, exp: r.querySelector('.c-exp-v')?.textContent ?? null }))`);
        const bbad = brows.filter(r => r.exp !== bwant[r.id]);
        check(G, `${t.size} bugfix test rows show expected`, !bbad.length, bbad.map(r => `${r.id}=${r.exp}`).join(","));
        await t.hash(`/p/demo/s/bugfix/tests/fixes/roman?tab=vars`, `!!document.querySelector('.vr')`);
        const bv = await t.ev(`({ first: document.querySelector('.vr')?.dataset.var, val: document.querySelector('.vr[data-var=expected] pre')?.textContent })`);
        check(G, `${t.size} bugfix vars tab lists expected first`, bv.first === "expected" && bv.val === bwant.roman, JSON.stringify(bv));
        const list = `/p/demo/s/qa/tests`;
        await t.hash(list, `document.querySelectorAll('.lrow.fy-row').length > 0 && !location.hash.includes('bugfix')`);
        const rows = await t.ev(`[...document.querySelectorAll('.lrow.fy-row')].filter(r => r.getAttribute('href').includes('/answers/')).map(r => ({ id: r.querySelector('.id').textContent, exp: r.querySelector('.c-exp-v')?.textContent ?? null }))`);
        const badRows = rows.filter(r => r.exp !== want[r.id]);
        check(G, `${t.size} test rows show expected`, rows.length === cases.length && !badRows.length, `${rows.length} rows; bad ${badRows.map(r => r.id).join(",")}`);
        const pg = await t.ev(`(() => { const s = [...document.querySelectorAll('.tlist')].find(l => l.querySelector('a[href*="/bulk/"]')); return { rows: s.querySelectorAll('.lrow.fy-row').length, n: s.querySelector('.pager-n')?.textContent }; })()`);
        check(G, `${t.size} ${N} tests paged`, pg.rows === 100 && pg.n === `1–100 of ${N}`, JSON.stringify(pg));
        await t.ev(`[...[...document.querySelectorAll('.tlist')].find(l => l.querySelector('a[href*="/bulk/"]')).querySelectorAll('.pager .btn')].find(b => b.textContent === 'Next').click()`);
        await t.waitFor(`[...document.querySelectorAll('.pager-n')].some(x => x.textContent === '101–200 of ${N}')`);
        const first = await t.ev(`[...document.querySelectorAll('.lrow.fy-row .id')].map(x => x.textContent).find(x => x.startsWith('bulk-'))`);
        check(G, `${t.size} next page`, first === "bulk-101", first);
        let over = await t.ev(`document.scrollingElement.scrollWidth - innerWidth`);
        check(G, `${t.size} test list no horizontal overflow`, over <= 0, `overflow ${over}px`);
        await t.shot("expected-list");
        await t.ev(`document.querySelector('.tsearch input').focus()`);
        await t.send("Input.insertText", { text: "canberra" });
        await t.waitFor(`document.querySelectorAll('.lrow.fy-row').length === 1`);
        check(G, `${t.size} search by expected`, await t.ev(`document.querySelector('.lrow.fy-row .id').textContent === 'capital' && location.hash.includes('q=canberra') && document.querySelector('.tsearch .tagf-n')?.textContent === '1 of ${N + cases.length}'`));
        await t.hash(`${list}?q=answer-237`, `document.querySelectorAll('.lrow.fy-row').length === 1`);
        check(G, `${t.size} search finds a case past the first page`, await t.ev(`document.querySelector('.lrow.fy-row .id').textContent === 'bulk-237'`));
        const long = "long-answer";
        check(G, "long expected has indented lines and an unbroken 391-char line", want[long] === longLines.join("\n"), `${want[long]?.length} chars`);
        const fully = sel => `(() => { const e = document.querySelector(${JSON.stringify(sel)}); if (!e) return null; const r = e.getBoundingClientRect(), cs = getComputedStyle(e); let clip = e.scrollHeight > e.clientHeight + 1 || e.scrollWidth > e.clientWidth + 1 || (cs.maskImage || 'none') !== 'none' || cs.webkitLineClamp !== 'none' && cs.webkitLineClamp !== ''; for (let a = e.parentElement; a && a !== document.body; a = a.parentElement) { const s = getComputedStyle(a); if ((s.maskImage || 'none') !== 'none') clip = true; if (s.overflowX !== 'visible' || s.overflowY !== 'visible') { const b = a.getBoundingClientRect(); if (r.top < b.top - 1 || r.bottom > b.bottom + 1 || r.left < b.left - 1 || r.right > b.right + 1) clip = true; } } return { text: e.textContent, clip, ws: cs.whiteSpace, right: Math.round(r.right), vw: innerWidth }; })()`;
        const shown = (x, v) => !!x && x.text === v && !x.clip && x.ws === "pre-wrap" && x.right <= x.vw;
        const row = `.lrow.fy-row[href$="/answers/${long}"]`;
        await t.hash(list, `!!document.querySelector('${row} .c-exp-more')`);
        const nl = want[long].split("\n").length;
        const col = await t.ev(`({ btn: document.querySelector('${row} .c-exp-more').textContent, short: document.querySelector('${row} .c-exp-v').getBoundingClientRect().height })`);
        check(G, `${t.size} long expected in list offers the full value`, col.btn === `Show all ${nl} lines` && col.short <= 64, JSON.stringify(col));
        await t.ev(`document.querySelector('${row} .c-exp-more').click()`);
        await t.waitFor(`!!document.querySelector('${row} .c-exp.open')`);
        const lrow = await t.ev(fully(`${row} .c-exp-v`));
        check(G, `${t.size} list row expands to the full expected in place`, shown(lrow, want[long]) && await t.ev(`location.hash === '#${list}'`), JSON.stringify({ ...lrow, text: lrow?.text.length }));
        await t.ev(`document.querySelector('${row}').scrollIntoView({ block: 'start' })`);
        await t.shot("expected-list-open");
        await t.ev(`document.querySelector('${row} .c-exp-more').click()`);
        await t.waitFor(`!document.querySelector('${row} .c-exp.open') && document.querySelector('${row} .c-exp-more')?.textContent === 'Show all ${nl} lines'`);
        check(G, `${t.size} list row collapses again`, true);
        const shortRow = await t.ev(`!!document.querySelector('.lrow.fy-row[href$="/answers/capital"] .c-exp-more')`);
        check(G, `${t.size} short expected has no toggle`, !shortRow);
        await t.hash(`/p/demo/s/qa/tests/answers/${long}`, `document.querySelectorAll('.tabs a').length >= 3`);
        const tabs = await t.ev(`[...document.querySelectorAll('.tabs a')].map(a => ({ t: a.querySelector('span').textContent, n: a.querySelector('.n')?.textContent ?? null, href: a.getAttribute('href') }))`);
        const vt = tabs.find(x => x.t === "Vars");
        check(G, `${t.size} vars tab with count`, !!vt && vt.n === "2" && !tabs.some(x => x.t === "Reference"), JSON.stringify(tabs.map(x => x.t + ":" + x.n)));
        await t.hash(vt.href.slice(1), `!!document.querySelector('.vr')`);
        const vars = await t.ev(`[...document.querySelectorAll('.vr')].map(r => r.dataset.var)`);
        check(G, `${t.size} expected listed first, other vars shown`, vars.join() === "expected,question", vars.join());
        const vx = await t.ev(fully(`.vr[data-var=expected] pre`));
        const vmeta = await t.ev(`({ more: !!document.querySelector('.vr[data-var=expected] .tf-more'), lines: document.querySelector('.vr[data-var=expected] .ts-pg small')?.textContent })`);
        check(G, `${t.size} vars tab shows the full expected`, shown(vx, want[long]) && !vmeta.more && vmeta.lines === `${nl} lines`, JSON.stringify({ ...vx, text: vx?.text.length, ...vmeta }));
        over = await t.ev(`document.scrollingElement.scrollWidth - innerWidth`);
        check(G, `${t.size} vars tab no horizontal overflow`, over <= 0, `overflow ${over}px`);
        await t.shot("expected-vars");
        await t.hash(`/p/demo/s/qa/tests/answers/${long}?tab=grader`, `!!document.querySelector('.exp-card pre') && !!document.querySelector('.ts-acard, .ts-script, .card:not(.exp-card)')`);
        const gx = await t.ev(fully(`.exp-card pre`));
        check(G, `${t.size} grader tab shows the full expected`, shown(gx, want[long]) && !(await t.ev(`!!document.querySelector('.exp-card .tf-more')`)), JSON.stringify({ ...gx, text: gx?.text.length }));
        over = await t.ev(`document.scrollingElement.scrollWidth - innerWidth`);
        check(G, `${t.size} grader tab no horizontal overflow`, over <= 0, `overflow ${over}px`);
        await t.shot("expected-grader");
        if (run) {
          await t.hash(`/p/demo/s/qa/runs/qa/${run.id}/small/answers/${long}?tab=output`, `!!document.querySelector('.cmp [data-col=output] pre')`);
          const cmp = await t.ev(`(() => { const e = document.querySelector('.cmp [data-col=expected]'), o = document.querySelector('.cmp [data-col=output]'); return { exp: e.querySelector('pre').textContent, out: o.querySelector('pre').textContent, side: Math.abs(e.getBoundingClientRect().top - o.getBoundingClientRect().top) < 1, hd: [...document.querySelectorAll('.cmp-h')].map(x => x.textContent).join() }; })()`);
          check(G, `${t.size} run output shown next to expected`, cmp.exp === want[long] && cmp.out.startsWith("Answer:") && cmp.hd === "Expected,Output" && cmp.side === (w > 860), JSON.stringify({ ...cmp, exp: cmp.exp.length, out: cmp.out.length }));
          const rx = await t.ev(fully(`.cmp [data-col=expected] pre`));
          check(G, `${t.size} run output shows the full expected`, shown(rx, want[long]) && !(await t.ev(`!!document.querySelector('.cmp [data-col=expected] .tf-more')`)), JSON.stringify({ ...rx, text: rx?.text.length }));
          over = await t.ev(`document.scrollingElement.scrollWidth - innerWidth`);
          check(G, `${t.size} run output no horizontal overflow`, over <= 0, `overflow ${over}px`);
          await t.shot("expected-output");
        }
        check(G, `${t.size} no console errors`, t.errors.length === 0, t.errors.slice(0, 2).join(" | "));
        t.close();
      }));
    } finally {
      BASE = keep;
      srv?.kill();
      rmSync(ws, { recursive: true, force: true });
    }
  },
  async checks() {
    const G = "checks";
    const ws = mkdtempSync(join(tmpdir(), "eb-checks-"));
    const proj = join(ws, "demo"), sd = join(proj, "suites/qa");
    cpSync(join(ROOT, "examples/demo"), proj, { recursive: true });
    const N = 100;
    writeFileSync(join(sd, "graders/many.py"), `import json, random, sys
inp = json.loads(sys.stdin.read())
i = int(inp["case_id"].split("-")[1])
k = 60 if i == 1 else 1 if i % 10 == 3 else 2 + i % 6
checks = []
for j in range(k):
    c = {"name": f"check_{j:02d}", "pass": random.random() < (0.97 if j % 3 else 0.6)}
    if j == 0 and k > 1: c["weight"] = 2
    if j == 1 and i % 4 == 0: c["weight"] = 0.25
    checks.append(c)
print(json.dumps({"pass": all(c["pass"] for c in checks), "checks": checks}))
`);
    writeFileSync(join(sd, "bulk.yaml"), `name: Bulk\nprompt: "{{question}}"\nassert:\n  - {type: script, value: file://graders/many.py}\ncases:\n` +
      Array.from({ length: N }, (_, i) => `  - id: bulk-${i + 1}\n    vars: {question: "What is ${i} plus one?", expected: "answer-${i + 1}"}\n`).join(""));
    writeFileSync(join(sd, "experiments/checks.yaml"), `name: checks\ntests: [answers, bulk]\nrepeats: 2\nconcurrency: 32\nvariants:\n  base: {model: demo-large}\n  small: {model: demo-small}\n`);
    let srv;
    const keep = BASE;
    try {
      await execP(EB, ["run", "suites/qa/experiments/checks.yaml"], { cwd: proj, maxBuffer: 1 << 26 });
      srv = await ownServer(ws);
      BASE = srv.base;
      const api = `${BASE}/api/p/demo/suites/qa/experiments/checks`;
      const run = (await (await fetch(`${api}/runs`)).json()).find(r => r.status === "done");
      check(G, "checks run done", !!run);
      const detail = await (await fetch(`${api}/runs/${run.id}?lite=1`)).json();
      const cells = new Map();
      for (const r of detail.results) {
        const k = `${r.arm}|${r.test}/${r.case_id}`;
        if (!cells.has(k)) cells.set(k, []);
        cells.get(k).push(r);
      }
      const fmt = (x, whole) => whole ? String(Math.round(x)) : String(+x.toFixed(2));
      const want = new Map();
      for (const [k, rs] of cells) {
        const err = rs.filter(r => r.error).length, ok = rs.length - err;
        let p = 0, tot = 0;
        const rows = new Map();
        for (const r of rs.filter(r => !r.error)) for (const g of JSON.parse(r.grades || "[]")) {
          const units = g.checks?.length ? g.checks.map(c => ({ name: c.name, w: (g.weight ?? 1) * (c.weight ?? 1), pass: c.pass })) : [{ name: g.type, w: g.weight ?? 1, pass: g.pass }];
          for (const u of units) {
            tot += u.w; if (u.pass) p += u.w;
            const row = rows.get(u.name) ?? { w: u.w, pass: 0, ran: 0 };
            row.ran++; if (u.pass) row.pass++;
            rows.set(u.name, row);
          }
        }
        const wset = new Set([...rows.values()].map(r => r.w));
        const unit = wset.size === 1 ? [...wset][0] : 1;
        if (unit > 0) { p /= unit; tot /= unit; }
        const whole = [p, tot].every(x => Math.abs(x - Math.round(x)) < 1e-6);
        const e = err ? ` +${err}e` : "";
        const passes = rs.filter(r => !r.error && r.pass).length;
        want.set(k, { checks: ok ? `${fmt(p, whole)}/${fmt(tot, whole)}${e}` : err === 1 ? "error" : `${err} errors`, pass: ok ? `${passes}/${ok}${e}` : err === 1 ? "error" : `${err} errors`, rc: tot ? p / tot : null, rp: ok ? passes / ok : null, rows });
      }
      check(G, `${cells.size} cells across ${N + 10} tests`, cells.size >= 2 * N);
      check(G, "weighted labels with decimals present", [...want.values()].some(w => w.checks.includes(".")));
      const runHash = `/p/demo/s/qa/runs/checks/${run.id}`;
      const grid = `[...document.querySelectorAll('.mx-c[data-cell]')].map(b => [b.dataset.cell, b.textContent, getComputedStyle(b).backgroundColor])`;
      const seg = name => `[...document.querySelectorAll('.mx-tools .seg button')].find(b => b.textContent === ${JSON.stringify(name)})`;
      const sizes = [[1440, 900], [768, 1024], [390, 844]];
      await Promise.all(sizes.map(async ([w, h]) => {
        const t = await tab();
        await t.viewport(w, h);
        await t.goto(runHash, `document.querySelectorAll('.mx-c[data-cell]').length === ${cells.size}`);
        const segs = await t.ev(`[...document.querySelectorAll('.mx-tools .seg button')].map(b => b.textContent + (b.classList.contains('on') ? '*' : ''))`);
        check(G, `${t.size} modes with Pass default`, segs.join() === "Pass*,Checks,Mean time,Mean cost", segs.join());
        const pg = await t.ev(grid);
        const badPass = pg.filter(([k, txt]) => want.get(k)?.pass !== txt);
        check(G, `${t.size} pass labels unchanged`, !badPass.length, badPass.slice(0, 3).map(x => x.join(" ")).join(" | "));
        await t.ev(`${seg("Checks")}.click()`);
        await t.waitFor(`${seg("Checks")}.classList.contains('on')`);
        const cg = await t.ev(grid);
        const badC = cg.filter(([k, txt]) => want.get(k)?.checks !== txt);
        check(G, `${t.size} checks labels weighted`, !badC.length, badC.slice(0, 3).map(x => `${x[0]} ${x[1]} want ${want.get(x[0])?.checks}`).join(" | "));
        const pbg = new Map(pg.map(([k, , bg]) => [k, bg]));
        const sameBad = cg.filter(([k, , bg]) => { const x = want.get(k); return x.rc !== null && x.rp !== null && Math.abs(x.rc - x.rp) < 1e-9 && bg !== pbg.get(k); });
        const diffBad = cg.filter(([k, , bg]) => { const x = want.get(k); return x.rc !== null && x.rp !== null && Math.abs(x.rc - x.rp) > 0.02 && bg === pbg.get(k); });
        check(G, `${t.size} checks colors on pass ramp`, !sameBad.length && !diffBad.length, `same-ratio mismatch ${sameBad.length}, diff-ratio equal ${diffBad.length}`);
        const single = cg.filter(([k]) => want.get(k).rows.size === 1);
        const singleBad = single.filter(([k, txt, bg]) => txt !== want.get(k).pass || bg !== pbg.get(k));
        check(G, `${t.size} single-check tests same in both modes`, single.length > 10 && !singleBad.length, `${single.length} single; bad ${singleBad.slice(0, 3).map(x => x[0]).join(",")}`);
        const big = "base|bulk/bulk-1";
        await t.ev(`document.querySelector('.mx-c[data-cell="${big}"]').click()`);
        await t.waitFor(`!!document.querySelector('.ckpanel .ckp-r')`);
        const rows = [...want.get(big).rows];
        const pv = await t.ev(`(() => { const p = document.querySelector('.ckpanel'), l = p.querySelector('.ckp-list'), r = p.getBoundingClientRect(); return { rows: [...l.querySelectorAll('.ckp-r')].map(x => [x.dataset.check, x.querySelector('.ckp-rate').textContent]), sum: p.querySelector('.ckp-all').textContent, scroll: l.scrollHeight > l.clientHeight + 10, inView: r.top >= 0 && r.left >= 0 && r.bottom <= innerHeight + 0.5 && r.right <= innerWidth + 0.5, sel: !!document.querySelector('.mx-c.sel[data-cell="${big}"]') }; })()`);
        const rowBad = pv.rows.filter(([n, rt]) => { const x = want.get(big).rows.get(n); return !x || `${x.pass}/${x.ran}` !== rt; });
        const rates = pv.rows.map(([, rt]) => { const [a, b] = rt.split("/").map(Number); return a / b; });
        check(G, `${t.size} panel lists every check with rep pass rate`, pv.rows.length === rows.length && !rowBad.length && rates.every((x, i) => !i || x >= rates[i - 1] - 1e-9), `${pv.rows.length}/${rows.length} rows; bad ${rowBad.slice(0, 2).join(" ")}`);
        check(G, `${t.size} panel total matches cell`, pv.sum === want.get(big).checks.replace(/ \+\d+e$/, "") && pv.sel, pv.sum);
        check(G, `${t.size} panel list scrolls inside viewport`, pv.scroll && pv.inView, JSON.stringify({ scroll: pv.scroll, inView: pv.inView }));
        const qh = await t.ev(`document.querySelector('.ckp-q').getBoundingClientRect().height`);
        check(G, `${t.size} filter box keeps its height`, qh <= 40, `${qh}px`);
        await t.ev(`(() => { const l = document.querySelector('.ckp-list'); l.scrollTop = l.scrollHeight; })()`);
        const lastVis = await t.ev(`(() => { const l = document.querySelector('.ckp-list'), x = [...l.querySelectorAll('.ckp-r')].pop(); const a = x.getBoundingClientRect(), b = l.getBoundingClientRect(); return a.bottom <= b.bottom + 1 && a.top >= b.top - 1; })()`);
        check(G, `${t.size} last check reachable by scrolling`, lastVis);
        await t.shot("checks-panel");
        await t.ev(`document.querySelector('.ckp-q input').focus()`);
        await t.send("Input.insertText", { text: "check_0" });
        await t.waitFor(`document.querySelectorAll('.ckp-r').length === 10`);
        check(G, `${t.size} check filter`, await t.ev(`[...document.querySelectorAll('.ckp-r')].every(r => r.dataset.check.startsWith('check_0'))`));
        const wk = [...want.keys()].find(k => k.startsWith("small|bulk/") && [...want.get(k).rows.values()].some(r => r.w === 0.25));
        await t.ev(`document.querySelector('.mx-c[data-cell="${wk}"]').click()`);
        await t.waitFor(`document.querySelector('.ckpanel')?.dataset.cell === ${JSON.stringify(wk)}`);
        const wv = await t.ev(`({ n: document.querySelectorAll('.ckp-r').length, q: document.querySelector('.ckp-q input')?.value ?? '', w: [...document.querySelectorAll('.ckp-r .ckp-name .muted')].map(x => x.textContent) })`);
        check(G, `${t.size} clicking another cell switches the panel`, wv.n === want.get(wk).rows.size && wv.q === "" && wv.w.includes("weight 0.25") && wv.w.includes("weight 2"), JSON.stringify(wv));
        await t.send("Input.dispatchKeyEvent", { type: "keyDown", key: "Escape", code: "Escape", windowsVirtualKeyCode: 27 });
        await t.waitFor(`!document.querySelector('.ckpanel')`);
        check(G, `${t.size} escape closes the panel`, true);
        const over = await t.ev(`document.scrollingElement.scrollWidth - innerWidth`);
        check(G, `${t.size} run page no horizontal overflow`, over <= 0, `overflow ${over}px`);
        await t.shot("checks-grid");
        await t.ev(`${seg("Pass")}.click()`);
        await t.ev(`document.querySelector('.mx-c[data-cell="${big}"]').click()`);
        await t.waitFor(`location.hash.includes('/base/bulk/bulk-1')`);
        check(G, `${t.size} pass mode cell click opens the cell page`, true);
        if (w === 1440) {
          await t.hash(runHash, `document.querySelectorAll('.mx-c[data-cell]').length === ${cells.size}`);
          await t.ev(`${seg("Checks")}.click()`);
          await t.ev(`document.querySelector('.mx-c[data-cell="${big}"]').click()`);
          await t.waitFor(`!!document.querySelector('.ckp-f .btn')`);
          await t.ev(`document.querySelector('.ckp-f .btn').click()`);
          await t.waitFor(`location.hash.includes('/base/bulk/bulk-1')`);
          check(G, `${t.size} open cell from panel`, true);
        }
        check(G, `${t.size} no console errors`, t.errors.length === 0, t.errors.slice(0, 2).join(" | "));
        t.close();
      }));
    } finally {
      BASE = keep;
      srv?.kill();
      rmSync(ws, { recursive: true, force: true });
    }
  },
  async nav() {
    const G = "nav";
    const ws = mkdtempSync(join(tmpdir(), "eb-nav-"));
    const proj = join(ws, "demo"), sd = join(proj, "suites/qa");
    cpSync(join(ROOT, "examples/demo"), proj, { recursive: true });
    const N = 60;
    writeFileSync(join(sd, "bulk.yaml"), `name: Bulk\nprompt: "{{question}}"\nassert:\n  - {type: script, value: file://graders/grade.py}\ncases:\n` +
      Array.from({ length: N }, (_, i) => `  - id: bulk-${i + 1}\n    vars: {question: "What is ${i} plus one?", expected: "answer-${i + 1}"}\n`).join(""));
    writeFileSync(join(sd, "experiments/qa.yaml"), `name: qa\ntests: [answers, bulk]\nrepeats: 1\nvariants:\n  base: {description: Large model, model: demo-large}\n  small: {description: Small model, model: demo-small}\n`);
    let srv;
    const keep = BASE;
    try {
      await execP(EB, ["run", "-label", "nav", "suites/qa/experiments/qa.yaml"], { cwd: proj, maxBuffer: 1 << 24 });
      srv = await ownServer(ws);
      BASE = srv.base;
      const run = (await (await fetch(`${BASE}/api/p/demo/suites/qa/experiments/qa/runs`)).json()).find(r => r.status === "done");
      check(G, "run done", !!run);
      const S0 = `/p/demo/s/qa`;
      const views = [
        ["tests", `${S0}/tests`, `document.querySelectorAll('.lrow.fy-row').length > 50`, "tests"],
        ["test", `${S0}/tests/answers/http-codes?tab=vars`, `!!document.querySelector('.vr')`, "tests"],
        ["variants", `${S0}/variants`, `document.querySelectorAll('.lrow').length >= 2`, "variants"],
        ["variant", `${S0}/variants/qa/base`, `!!document.querySelector('h1')?.textContent.includes('base')`, "variants"],
        ["runs", `${S0}/runs`, `document.querySelectorAll('.r-name').length >= 1`, "runs"],
        ["run", `${S0}/runs/qa/${run.id}`, `document.querySelectorAll('.mx-c[data-cell]').length === ${2 * (N + 5)}`, "runs"],
        ["cell", `${S0}/runs/qa/${run.id}/small/answers/http-codes?tab=output`, `!!document.querySelector('.cmp [data-col=output] pre')`, "runs"],
        ["file", `${S0}/file/experiments/qa.yaml`, `document.querySelectorAll('.cm-line').length > 3`, "variants"],
        ["settings", `/p/demo/settings`, `document.querySelectorAll('.cm-line').length > 0`, null],
      ];
      const navState = `(() => { const n = document.querySelector('.topnav'); if (!n) return null; const r = n.getBoundingClientRect(), sb = document.querySelector('.side').getBoundingClientRect(); const mid = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2); const links = [...n.querySelectorAll('a')]; return { top: r.top, bottom: r.bottom, h: r.height, side: getComputedStyle(document.querySelector('.side')).position === 'sticky' ? sb.bottom : 0, hit: n.contains(mid), links: links.map(a => a.textContent.replace(/\\d+$/, '') + '=' + a.getAttribute('href')), on: links.filter(a => a.classList.contains('on')).map(a => a.textContent.replace(/\\d+$/, '')), allIn: links.every(a => { const b = a.getBoundingClientRect(); return b.right <= innerWidth + 0.5 && b.left >= 0; }), scrolled: scrollY, room: document.scrollingElement.scrollHeight - innerHeight }; })()`;
      const sizes = [[1440, 900], [768, 1024], [390, 844]];
      await Promise.all(sizes.map(async ([w, h]) => {
        const t = await tab();
        await t.viewport(w, h);
        for (const [name, hash, ready, on] of views) {
          await t.goto(hash, ready);
          await t.waitFor(`!!document.querySelector('.topnav a')`);
          if (name === "run" || name === "runs") await t.shot(name);
          await t.ev(`(() => { scrollTo(0, document.scrollingElement.scrollHeight); return true; })()`);
          await t.ev(`new Promise(r => requestAnimationFrame(() => r(true)))`);
          const n = await t.ev(navState);
          const linksOk = n.links.join() === `Tests=#${S0}/tests,Variants=#${S0}/variants,Runs=#${S0}/runs`;
          check(G, `${t.size} ${name} nav visible after scroll`, Math.abs(n.top - n.side) < 1 && n.bottom <= h && n.hit && n.allIn && (n.room < 40 || n.scrolled > 0), JSON.stringify({ top: n.top, side: n.side, hit: n.hit, scrolled: n.scrolled, room: n.room }));
          check(G, `${t.size} ${name} nav links and active tab`, linksOk && n.on.join().toLowerCase() === (on ?? ""), `${n.links.join(" ")} on=${n.on.join()}`);
          const over = await t.ev(`document.scrollingElement.scrollWidth - innerWidth`);
          check(G, `${t.size} ${name} no horizontal overflow`, over <= 0, `overflow ${over}px`);
          if (name === "run" || name === "cell") await t.shot(`nav-${name}`);
        }
        await t.goto(`${S0}/runs/qa/${run.id}/small/answers/http-codes`, `!!document.querySelector('.runlink')`);
        const rl = await t.ev(`document.querySelector('.runlink').textContent`);
        await t.ev(`document.querySelector('.runlink').click()`);
        await t.waitFor(`location.hash === '#${S0}/runs/qa/${run.id}' && document.querySelectorAll('.mx-c[data-cell]').length > 0`);
        check(G, `${t.size} cell page links back to its run`, rl === `Run #${run.id} · nav`, rl);
        await t.ev(`(() => { scrollTo(0, document.scrollingElement.scrollHeight); return true; })()`);
        for (const [label, dest, ready] of [["Runs", `${S0}/runs`, `document.querySelectorAll('.r-name').length >= 1`], ["Variants", `${S0}/variants`, `document.querySelectorAll('.lrow').length >= 2`], ["Tests", `${S0}/tests`, `document.querySelectorAll('.lrow.fy-row').length > 0`]]) {
          await t.ev(`[...document.querySelectorAll('.topnav a')].find(a => a.textContent.startsWith(${JSON.stringify(label)})).click()`);
          await t.waitFor(`location.hash === '#${dest}' && (${ready})`);
          check(G, `${t.size} nav ${label} reachable from a scrolled page`, true);
        }
        const side = await t.ev(`({ proj: !!document.querySelector('.side a.wordmark[href="#/p/demo"]'), suite: !!document.querySelector('.suites a.side-i.on[href="#${S0}/tests"]'), cur: getComputedStyle(document.querySelector('.side-cur')).display !== 'none' ? document.querySelector('.side-cur').textContent : '' })`);
        check(G, `${t.size} project and suite links in sidebar`, side.proj && side.suite && (w > 860 ? side.cur === "" : side.cur === "Questions"), JSON.stringify(side));
        check(G, `${t.size} no console errors`, t.errors.length === 0, t.errors.slice(0, 2).join(" | "));
        t.close();
      }));
    } finally {
      BASE = keep;
      srv?.kill();
      rmSync(ws, { recursive: true, force: true });
    }
  },
  async compare() {
    const G = "compare";
    const ws = mkdtempSync(join(tmpdir(), "eb-compare-"));
    const proj = join(ws, "demo");
    cpSync(join(ROOT, "examples/demo"), proj, { recursive: true });
    let srv;
    const keep = BASE;
    try {
      await execP(EB, ["run", "-repeats", "1", "-label", "compare", "suites/bugfix/experiments/agents.yaml"], { cwd: proj, maxBuffer: 1 << 24 });
      srv = await ownServer(ws);
      BASE = srv.base;
      const run = (await (await fetch(`${BASE}/api/p/demo/suites/bugfix/experiments/agents/runs`)).json())[0];
      const st = run.arms.map(a => ({ name: a.name, pass: a.pass / Math.max(1, a.jobs - a.errors), ms: a.latency_all / Math.max(1, a.jobs), cost: a.cost_all / Math.max(1, a.jobs) }));
      const want = [...st].sort((a, b) => a.pass - b.pass || b.ms - a.ms || b.cost - a.cost || b.name.localeCompare(a.name));
      check(G, "seeded run has distinct pass rates", new Set(st.map(x => x.pass)).size >= 3, want.map(x => `${x.name}=${x.pass.toFixed(2)}`).join(" "));
      const best = want[want.length - 1];
      const hash = `/p/demo/s/bugfix/runs/agents/${run.id}`;
      const ready = `document.querySelectorAll('.vrow').length === ${want.length} && !!document.querySelector('.vcmp')`;
      const state = `(() => { const c = document.querySelector('.vcmp'), cr = c.getBoundingClientRect(); const inside = el => { const r = el.getBoundingClientRect(); return r.left >= cr.left - 0.5 && r.right <= cr.right + 0.5; }; return {
        vrows: [...document.querySelectorAll('.vrow .r-name .r-t')].map(e => e.firstChild.textContent),
        rates: [...document.querySelectorAll('.vrow .r-lead .r-t')].map(e => { const [p, g] = e.textContent.split('/').map(Number); return g ? p / g : 0; }),
        prev: c.previousElementSibling?.querySelector('h2')?.textContent,
        best: c.querySelector('.vcmp-best')?.textContent,
        rows: [...c.querySelectorAll('.vcmp-r[data-v]')].map(r => r.dataset.v),
        cells: [...c.querySelectorAll('.vcmp-r[data-v]')].map(r => Object.fromEntries([...r.querySelectorAll('.vcmp-c')].map(x => [x.dataset.k, [x.querySelector('.vcmp-d').textContent, x.querySelector('.vcmp-d').className.split(' ')[1]]]))),
        charts: [...c.querySelectorAll('.vcmp-chart')].map(ch => ({ k: ch.dataset.k, cols: [...ch.querySelectorAll('.vcmp-col')].map(x => x.dataset.v), best: ch.querySelector('.vcmp-col:last-child')?.classList.contains('best'), fit: inside(ch), allIn: inside(ch.querySelector('.vcmp-col:last-child')) })),
        tblFit: inside(c.querySelector('.vcmp-tbl')), tblScroll: c.querySelector('.vcmp-tbl').scrollHeight > c.querySelector('.vcmp-tbl').clientHeight + 1,
        overflow: document.scrollingElement.scrollWidth - innerWidth,
        clipped: [...c.querySelectorAll('.vcmp-d')].filter(d => d.scrollWidth > d.clientWidth + 1).length,
        stacked: new Set([...c.querySelectorAll('.vcmp-chart')].map(ch => Math.round(ch.getBoundingClientRect().top))).size > 1,
        align: [...c.querySelectorAll('.vcmp-chart')].map(ch => { const k = ch.dataset.k, r = ch.getBoundingClientRect(), cells = [...c.querySelectorAll('.vcmp-r[data-v] .vcmp-c[data-k="' + k + '"]')].map(x => x.getBoundingClientRect()); const i = ['pass', 'ms', 'cost'].indexOf(k) + 2; const h = c.querySelector('.vcmp-th > :nth-child(' + i + ')').getBoundingClientRect(); return Math.max(Math.abs(h.left - r.left), Math.abs(h.right - r.right), ...cells.map(x => Math.max(Math.abs(x.left - r.left), Math.abs(x.right - r.right)))); }),
        edge: (() => { const p = parseFloat(getComputedStyle(c).paddingRight), lim = cr.right - p + 0.5; return Math.max(...[...c.querySelectorAll('.vcmp-bv, .vcmp-chart .vcmp-col:last-child .vcmp-track')].map(e => e.getBoundingClientRect().right - lim), c.querySelector('.vcmp-x').getBoundingClientRect().right - (cr.right - 8)); })(),
      }; })()`;
      const shotCard = async (t, name) => {
        const b = await t.ev(`(() => { const r = document.querySelector('.vcmp').getBoundingClientRect(); return { x: r.left + scrollX, y: r.top + scrollY, w: r.width, h: r.height }; })()`);
        const prevB = await t.ev(`(() => { const r = document.querySelector('.vcmp').previousElementSibling.getBoundingClientRect(); return r.top + scrollY; })()`);
        const r = await t.send("Page.captureScreenshot", { format: "png", captureBeyondViewport: true, clip: { x: 0, y: Math.max(0, prevB - 16), width: await t.ev("innerWidth"), height: b.y + b.h + 16 - Math.max(0, prevB - 16), scale: 1 } });
        const f = join(OUT, `${name}-${t.size}.png`);
        writeFileSync(f, Buffer.from(r.data, "base64"));
        check(G, `${t.size} ${name} screenshot`, true, f);
      };
      await Promise.all([[1440, 900], [768, 1024], [390, 844]].map(async ([w, h]) => {
        const t = await tab();
        await t.viewport(w, h);
        await t.goto(hash, ready);
        const s = await t.ev(state);
        check(G, `${t.size} variants ordered worst to best`, s.vrows.join() === want.map(x => x.name).join(), s.vrows.join());
        check(G, `${t.size} pass rates non-decreasing`, s.rates.every((r, i) => !i || r >= s.rates[i - 1] - 1e-9), s.rates.map(r => r.toFixed(2)).join(" "));
        check(G, `${t.size} compare box under variants`, s.prev === "Variants", s.prev);
        check(G, `${t.size} best variant named`, s.best === best.name, s.best);
        check(G, `${t.size} one row per other variant`, s.rows.join() === want.slice(0, -1).map(x => x.name).join(), s.rows.join());
        const exp = want.slice(0, -1).map(o => { const d = Math.round((best.pass - o.pass) * 100); return d ? `+${d} pts` : "same"; });
        check(G, `${t.size} pass deltas`, s.cells.every((c, i) => c.pass[0] === exp[i] && c.pass[1] === (exp[i] === "same" ? "n" : "g")), s.cells.map(c => c.pass[0]).join(" | "));
        const tone = (x, y) => Math.abs((x - y) / y) < 0.005 ? "n" : x > y ? "r" : "g";
        check(G, `${t.size} time and cost tones`, s.cells.every((c, i) => c.ms[1] === tone(best.ms, want[i].ms) && c.cost[1] === tone(best.cost, want[i].cost)), s.cells.map(c => `${c.ms[0]}/${c.cost[0]}`).join(" | "));
        check(G, `${t.size} three step charts in variant order`, s.charts.length === 3 && s.charts.every(ch => ch.cols.join() === s.vrows.join() && ch.best), JSON.stringify(s.charts.map(c => c.k + ":" + c.cols.length)));
        check(G, `${t.size} charts and table inside card`, s.charts.every(ch => ch.fit) && s.tblFit && s.clipped === 0, `clipped ${s.clipped}`);
        check(G, `${t.size} no horizontal overflow`, s.overflow <= 0, `overflow ${s.overflow}px`);
        check(G, `${t.size} table columns under charts`, s.stacked ? w <= 600 : s.align.every(d => d <= 1), JSON.stringify({ stacked: s.stacked, align: s.align }));
        check(G, `${t.size} chart totals and toggle clear card edge`, s.edge <= 0, `edge ${s.edge.toFixed(1)}px`);
        await shotCard(t, "compare");
        await t.goto(`/p/demo/s/bugfix/runs`, `document.querySelectorAll('.r-name').length >= 1`);
        await t.goto(hash + "?stress=18x3", `document.querySelectorAll('.vrow').length === 18 && !!document.querySelector('.vcmp')`);
        const z = await t.ev(state);
        check(G, `${t.size} 18 variants ordered by pass`, z.rates.every((r, i) => !i || r >= z.rates[i - 1] - 1e-9), z.rates.map(r => r.toFixed(2)).join(" "));
        check(G, `${t.size} 18 variants table rows and charts`, z.rows.length === 17 && z.charts.every(ch => ch.cols.length === 18), `${z.rows.length} rows`);
        check(G, `${t.size} 18 variants table scrolls inside card`, z.tblScroll && z.tblFit, JSON.stringify({ scroll: z.tblScroll, fit: z.tblFit }));
        check(G, `${t.size} 18 variants charts fit`, z.charts.every(ch => ch.fit && ch.allIn) && z.overflow <= 0, `overflow ${z.overflow}px`);
        check(G, `${t.size} 18 variants table columns under charts`, z.stacked ? w <= 600 : z.align.every(d => d <= 1), JSON.stringify({ stacked: z.stacked, align: z.align }));
        check(G, `${t.size} 18 variants chart edge`, z.edge <= 0, `edge ${z.edge.toFixed(1)}px`);
        await shotCard(t, "compare-many");
        check(G, `${t.size} no console errors`, t.errors.length === 0, t.errors.slice(0, 2).join(" | "));
        t.close();
      }));
      const t = await tab();
      await t.viewport(1440, 900);
      await t.goto(hash, ready);
      await t.ev(`document.querySelector('.vcmp-x').click()`);
      await t.waitFor(`!!document.querySelector('.vcmp.shut')`);
      const shut = await t.ev(`({ h: document.querySelector('.vcmp').getBoundingClientRect().height, body: !!document.querySelector('.vcmp .vcmp-tbl, .vcmp .vcmp-charts'), ls: localStorage.getItem('eb.compare'), label: document.querySelector('.vcmp-x').getAttribute('aria-label') })`);
      check(G, "hide collapses to header", !shut.body && shut.h < 72 && shut.ls === "0" && shut.label === "Show comparison", JSON.stringify(shut));
      await shotCard(t, "compare-hidden");
      await t.goto(`/p/demo/s/bugfix/runs`, `document.querySelectorAll('.r-name').length >= 1`);
      await t.goto(hash, `document.querySelectorAll('.vrow').length === ${want.length} && !!document.querySelector('.vcmp')`);
      check(G, "hidden state persists across reload", await t.ev(`!!document.querySelector('.vcmp.shut') && !document.querySelector('.vcmp-tbl')`));
      await t.ev(`document.querySelector('.vcmp-x').click()`);
      await t.waitFor(`!!document.querySelector('.vcmp-tbl')`);
      check(G, "show restores box", await t.ev(`localStorage.getItem('eb.compare') === '1' && document.querySelectorAll('.vcmp-r[data-v]').length === ${want.length - 1}`));
      check(G, "no console errors after toggle", t.errors.length === 0, t.errors.slice(0, 2).join(" | "));
      t.close();
    } finally {
      BASE = keep;
      srv?.kill();
      rmSync(ws, { recursive: true, force: true });
    }
  },
  async runtime() {
    const G = "runtime";
    const ws = mkdtempSync(join(tmpdir(), "eb-runtime-"));
    const proj = join(ws, "rp");
    cpSync(join(ROOT, "examples/runtime-parity"), proj, { recursive: true });
    const xp = "suites/triage/experiments/parity.yaml";
    let srv;
    const keep = BASE;
    try {
      await execP(EB, ["run", xp], { cwd: proj, maxBuffer: 1 << 24 });
      const [rep, runRep, js] = await Promise.all([
        execP(EB, ["report", xp], { cwd: proj }).then(r => r.stdout),
        execP(EB, ["report", "-run", "1", xp], { cwd: proj }).then(r => r.stdout),
        execP(EB, ["report", "-json", xp], { cwd: proj }).then(r => JSON.parse(r.stdout)),
      ]);
      for (const [name, out] of [["report", rep], ["report -run", runRep]]) {
        const lines = out.split("\n");
        const agent = a => lines.find(l => l.startsWith(a.padEnd(10) + " runtime "));
        check(G, `${name} prints runtime, calls, turns, memory, concurrency per arm`, [["kb", "cli"], ["kb-api", "api"]].every(([a, rt]) => /^\S+\s+runtime (\S+) · tool calls [\d.]+\/rep · turns [\d.]+\/rep · peak memory \d+ MB\/rep \(max \d+ MB\) · concurrency \d+$/.test(agent(a) ?? "") && agent(a).includes(`runtime ${rt} `)), [agent("kb"), agent("kb-api")].join(" | "));
        check(G, `${name} prints the four metrics with counts`, ["cause_type", "cause_type_top3", "specific_cause", "team"].every(m => new RegExp(`${m} [\\d.]+ \\(\\d+/${m.startsWith("cause_type") ? 12 : 18}\\)`).test(out)), lines.filter(l => l.includes("cause_type")).join(" | "));
      }
      const jv = Object.fromEntries(js.variants.map(v => [v.name, v]));
      check(G, "report -json carries runtime, memory, concurrency, tool calls, metric counts", jv.kb?.runtime === "cli" && jv["kb-api"]?.runtime === "api" && js.variants.every(v => v.peak_rss_mb > 0 && v.peak_rss_max_mb >= v.peak_rss_mb && v.concurrency > 1 && v.tool_calls === 6 && v.metric_n.cause_type === 12 && v.metric_n.team === 18), JSON.stringify(js.variants.map(v => [v.name, v.runtime, v.peak_rss_mb?.toFixed(0), v.concurrency, v.tool_calls, v.metric_n])));
      srv = await ownServer(ws);
      BASE = srv.base;
      const E = `${BASE}/api/p/rp/suites/triage/experiments/parity`;
      const run = (await (await fetch(`${E}/runs`)).json())[0];
      const arms = Object.fromEntries(run.arms.map(a => [a.name, a]));
      check(G, "run summary arms carry runtime and agent stats", arms.kb?.runtime === "cli" && arms["kb-api"]?.runtime === "api" && run.arms.every(a => a.tool_calls === 6 * (a.jobs - a.errors) && a.peak_rss_mb > 0 && a.concurrency > 1), JSON.stringify(run.arms.map(a => [a.name, a.runtime, a.tool_calls, a.peak_rss_mb?.toFixed(0), a.concurrency])));
      check(G, "api arm uses less memory per run", arms["kb-api"].peak_rss_max_mb < arms.kb.peak_rss_mb, `${arms["kb-api"].peak_rss_max_mb} < ${arms.kb.peak_rss_mb}`);
      const rd = await (await fetch(`${E}/runs/${run.id}`)).json();
      check(G, "run detail arms carry metric means and counts", rd.run.arms.every(a => a.metric_n?.cause_type === 12 && a.metric_n?.specific_cause === 18 && a.metrics.team >= 0 && a.metrics.team <= 1), JSON.stringify(rd.run.arms.map(a => a.metric_n)));
      check(G, "every result records runtime, memory and concurrency", rd.results.every(r => r.runtime === (r.arm === "kb-api" ? "api" : "cli") && r.peak_rss_mb > 0 && r.concurrency > 1), `${rd.results.length} results`);
      for (const rt of ["cli", "api"]) {
        const r = rd.results.find(x => x.runtime === rt && !x.error);
        const tr = await (await fetch(`${E}/runs/${run.id}/results/${r.variant_hash}/${r.case_hash}/${r.rep}/transcript`)).json();
        const tools = (tr.events ?? []).filter(e => e.tool);
        check(G, `${rt} stream-json trace parses: turns, calls, results, cost over both agents`, tr.source === "trace" && tr.turns === r.turns && tools.length === 6 && tools.every(e => e.tool.done && e.tool.result) && tools.filter(e => e.tool.name.startsWith("mcp__gateway__")).length === 4 && Math.abs(tr.cost_usd - r.cost_usd) < 1e-4 && tr.in_tok > 0, JSON.stringify({ src: tr.source, turns: tr.turns, want: r.turns, tools: tools.length, cost: tr.cost_usd, rc: r.cost_usd, in: tr.in_tok }));
      }
      const hash = `/p/rp/s/triage/runs/parity/${run.id}`;
      const apiRes = rd.results.find(x => x.runtime === "api" && !x.error);
      const cell = `${hash}/kb-api/${apiRes.test}/${apiRes.case_id}`;
      const ready = `document.querySelectorAll('.vrow').length === 2 && document.querySelectorAll('.am-r[data-v]').length === 2`;
      const state = `(() => { const c = document.querySelector('.am'), sc = c.querySelector('.am-scroll'), cr = c.getBoundingClientRect(); return {
        vtags: [...document.querySelectorAll('.vrow')].map(r => [r.querySelector('.r-t').firstChild.textContent, [...r.querySelectorAll('.rt-tag')].map(t => t.textContent).join()]),
        heads: [...c.querySelectorAll('.am-th [role=columnheader]')].map(h => h.textContent),
        rows: [...c.querySelectorAll('.am-r[data-v]')].map(r => ({ v: r.dataset.v, cells: Object.fromEntries([...r.querySelectorAll('.am-c')].map(x => [x.dataset.k, x.textContent])) })),
        order: [...c.querySelectorAll('.am-r[data-v]')].map(r => r.dataset.v).join() === [...document.querySelectorAll('.vrow')].map(r => r.querySelector('.r-t').firstChild.textContent).join(),
        prev: c.previousElementSibling?.querySelector('h2')?.textContent,
        fit: sc.getBoundingClientRect().right <= cr.right + 0.5,
        scrolls: sc.scrollWidth > sc.clientWidth + 1,
        sticky: getComputedStyle(c.querySelector('.am-r[data-v] .am-n')).position === 'sticky',
        overflow: document.scrollingElement.scrollWidth - innerWidth,
        clipped: [...c.querySelectorAll('.am-c b')].filter(b => b.scrollWidth > b.clientWidth + 1).length,
      }; })()`;
      const want = Object.fromEntries(rd.run.arms.map(a => [a.name, a]));
      await Promise.all([[1440, 900], [768, 1024], [390, 844]].map(async ([w, h]) => {
        const t = await tab();
        await t.viewport(w, h);
        await t.goto(`/p/rp/s/triage/runs`, `document.querySelectorAll('.rrow:not(.rhead)').length === 1`);
        const rtags = await t.ev(`[...document.querySelectorAll('.rrow:not(.rhead) .rt-tag')].map(x => x.textContent).join()`);
        check(G, `${t.size} runs list shows both runtimes`, rtags === "api,cli", rtags);
        const o1 = await t.ev(`document.scrollingElement.scrollWidth - innerWidth`);
        check(G, `${t.size} runs list no horizontal overflow`, o1 <= 0, `overflow ${o1}px`);
        await t.goto(hash, ready);
        const s = await t.ev(state);
        check(G, `${t.size} variant rows tagged with runtime`, s.vtags.every(([n, rt]) => rt === (n === "kb-api" ? "api" : "cli")), JSON.stringify(s.vtags));
        check(G, `${t.size} arm metrics columns`, s.heads.join() === "Variant,Runtime,Tool calls / rep,Turns / rep,Peak memory / rep,Max memory,Concurrency,cause_type,cause_type_top3,specific_cause,team", s.heads.join());
        check(G, `${t.size} arm metrics rows follow variant order, below compare`, s.order && s.prev === "Best vs others", s.prev);
        const bad = s.rows.filter(r => { const a = want[r.v]; const ok = r.cells.runtime === a.runtime && r.cells.calls === (a.tool_calls / (a.jobs - a.errors)).toFixed(1) && r.cells.turns === (a.turns / (a.jobs - a.errors)).toFixed(1) && r.cells.rss === `${Math.round(a.peak_rss_mb)} MB` && r.cells.rssmax === `${Math.round(a.peak_rss_max_mb)} MB` && r.cells.conc === String(a.concurrency); return !ok || ["cause_type", "cause_type_top3", "specific_cause", "team"].some(m => r.cells["m:" + m] !== `${Math.round(a.metrics[m] * 100)}%${Math.round(a.metrics[m] * a.metric_n[m])}/${a.metric_n[m]}`); });
        check(G, `${t.size} arm metrics values match the run`, s.rows.length === 2 && bad.length === 0, JSON.stringify(bad.length ? bad[0] : s.rows[0]?.cells));
        check(G, `${t.size} arm metrics fit card, no page overflow`, s.fit && s.overflow <= 0 && s.clipped === 0 && s.sticky && (w > 1200 ? !s.scrolls : w > 600 || s.scrolls), JSON.stringify({ fit: s.fit, overflow: s.overflow, clipped: s.clipped, scrolls: s.scrolls }));
        await t.ev(`document.querySelector('.am').scrollIntoView()`);
        await t.shot("arm-metrics");
        await t.goto(`/p/rp/s/triage/runs`, `document.querySelectorAll('.rrow:not(.rhead)').length === 1`);
        await t.goto(hash + "?stress=18x3", `document.querySelectorAll('.am-r[data-v]').length === 18`);
        const z = await t.ev(state);
        const sc = await t.ev(`(() => { const s = document.querySelector('.am-scroll'); return { v: s.scrollHeight > s.clientHeight + 1, head: getComputedStyle(document.querySelector('.am-th')).position } })()`);
        check(G, `${t.size} 18 variants: rows scroll inside the card under a sticky header`, z.rows.length === 18 && sc.v && sc.head === "sticky" && z.overflow <= 0, JSON.stringify({ ...sc, overflow: z.overflow }));
        await t.goto(cell, `!!document.querySelector('.rep-h')`);
        await t.waitFor(`!!document.querySelector('.rep-ht .rt-tag')`);
        const rh = await t.ev(`({ tag: document.querySelector('.rep-ht .rt-tag').textContent, line: document.querySelector('.rep-h > .mono').textContent })`);
        check(G, `${t.size} rep header shows runtime, peak memory, concurrency`, rh.tag === "api" && /\d+ MB peak/.test(rh.line) && /concurrency \d+/.test(rh.line), JSON.stringify(rh));
        await t.goto(`${cell}?tab=trace`, `document.querySelectorAll('.trc-turn').length >= 6`);
        const ts = await t.ev(`document.querySelector('.trc-sum').textContent`);
        check(G, `${t.size} api trace renders turns and tool calls`, /^6 turns · 6 tool calls/.test(ts), ts);
        const o2 = await t.ev(`document.scrollingElement.scrollWidth - innerWidth`);
        check(G, `${t.size} cell page no horizontal overflow`, o2 <= 0, `overflow ${o2}px`);
        await t.shot("runtime-trace");
        check(G, `${t.size} no console errors`, t.errors.length === 0, t.errors.slice(0, 2).join(" | "));
        t.close();
      }));
    } finally {
      BASE = keep;
      srv?.kill();
      rmSync(ws, { recursive: true, force: true });
    }
  },
  async shots() {
    const G = "shots";
    const dest = arg("shots-out", join(ROOT, "docs/screenshots"));
    mkdirSync(dest, { recursive: true });
    const ws = mkdtempSync(join(tmpdir(), "eb-shots-"));
    const proj = join(ws, "demo");
    cpSync(join(ROOT, "examples/demo"), proj, { recursive: true });
    const eb = EB;
    const X = "suites/bugfix/experiments/agents.yaml";
    let srv;
    try {
      for (const a of [["-label", "large vs small", "-v", "base,small"], ["-fresh", "-label", "prompt variants"], ["-fresh", "-label", "nightly"]])
        await execP(eb, ["run", ...a, X], { cwd: proj, maxBuffer: 1 << 24 });
      await execP(eb, ["refcheck", "suites/bugfix"], { cwd: proj, maxBuffer: 1 << 24 });
      await execP("sqlite3", [join(proj, "evalbench.db"), `update run_results set latency_ms = latency_ms * 24, subject_ms = subject_ms * 24;
        update runs set started = strftime('%Y-%m-%dT%H:%M:%SZ', julianday(started) - (3 - id) * 1.1 - 0.2), finished = strftime('%Y-%m-%dT%H:%M:%SZ', julianday(started) + (julianday(finished) - julianday(started)) * 24 - (3 - id) * 1.1 - 0.2);`]);
      srv = await ownServer(ws);
      BASE = srv.base;
      const runs = await (await fetch(`${BASE}/api/p/demo/suites/bugfix/experiments/agents/runs`)).json();
      check(G, "three seeded runs", runs.length === 3 && runs.every(r => r.status === "done"), runs.map(r => r.label).join(", "));
      const last = Math.max(...runs.map(r => r.id));
      const cell = `/p/demo/s/bugfix/runs/agents/${last}/tdd/fixes/lru`;
      const views = [
        ["run", `/p/demo/s/bugfix/runs/agents/${last}`, `document.querySelectorAll('.r-name').length >= 5 && document.querySelectorAll('.mx-h').length > 0`, "page"],
        ["runs", `/p/demo/s/bugfix/runs`, `document.querySelectorAll('.r-name').length === 4`, ".card"],
        ["diff", `${cell}?tab=files`, `[...document.querySelectorAll('.ft-n')].length > 0 && document.querySelectorAll('.dlines .dl').length > 5`, "page"],
        ["trace", `${cell}?tab=trace`, `document.querySelectorAll('.trc-turn').length >= 5`, 1200],
        ["tests", `/p/demo/s/bugfix/tests`, `document.querySelectorAll('.lrow.fy-row').length === 12`, `Math.ceil(document.querySelectorAll('.lrow.fy-row')[1].getBoundingClientRect().bottom + 1)`],
      ];
      await Promise.all(views.map(async ([name, hash, ready, fit]) => {
        const t = await tab();
        await t.viewport(1440, 900, 1);
        await t.goto(hash, ready);
        await t.ev(`document.fonts.ready.then(() => true)`);
        const fitH = typeof fit === "number" ? fit : await t.ev(fit === "page" ? `document.scrollingElement.scrollHeight` : fit.startsWith(".") ? `Math.ceil(document.querySelector(${JSON.stringify(fit)}).getBoundingClientRect().bottom + 48)` : fit);
        const h = Math.min(fitH, 2000);
        await t.viewport(1440, h, 1);
        const over = await t.ev(`document.scrollingElement.scrollWidth - innerWidth`);
        check(G, `${name} no horizontal overflow`, over <= 0, `overflow ${over}px`);
        const f = await t.shotTo(join(dest, `${name}.jpg`));
        check(G, `${name} shot`, true, `${f} 1440x${h}`);
        check(G, `${name} no console errors`, t.errors.length === 0, t.errors.slice(0, 2).join(" | "));
        t.close();
      }));
    } finally {
      srv?.kill();
      rmSync(ws, { recursive: true, force: true });
    }
  },
};

let failed = false;
try {
  for (const [name, fn] of Object.entries(groups)) {
    if (ONLY.length ? !ONLY.includes(name) : OPT.includes(name)) continue;
    try { await fn(); } catch (e) { check(name, "group error", false, e.message); }
  }
} finally {
  if (ch.exitCode === null) { const gone = new Promise(r => ch.once("exit", r)); ch.kill(); await gone; }
  rmSync(prof, { recursive: true, force: true });
}
for (const r of results) {
  if (!r.ok) failed = true;
  console.log(`${r.ok ? "ok  " : "FAIL"} ${r.group}: ${r.name}${r.detail ? " (" + r.detail + ")" : ""}`);
}
const secs = (Date.now() - t0) / 1000;
console.log(`screenshots: ${OUT}`);
console.log(`${results.filter(r => r.ok).length}/${results.length} passed in ${secs.toFixed(1)}s (budget ${BUDGET}s)`);
if (secs > BUDGET) { console.log("FAIL over budget"); failed = true; }
process.exit(failed ? 1 : 0);
