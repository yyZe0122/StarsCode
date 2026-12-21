import assert from "node:assert/strict";
import { readFile, readdir } from "node:fs/promises";
import { test } from "node:test";

const src = new URL("../src/", import.meta.url);
const files = (await readdir(src)).filter(name => name.endsWith(".css"));
const sheets = await Promise.all(files.map(name => readFile(new URL(name, src), "utf8")));
const rules = sheets.flatMap(css => Array.from(css.replace(/\/\*[\s\S]*?\*\/|@import\s+[^;]+;/g, "").matchAll(/([^{}]+)\{([^{}]*)\}/g),
  ([, selectors, declarations]) => ({ selectors: selectors.trim(), declarations })));

function rule(selector) {
  const match = rules.find(r => r.selectors === selector);
  assert.ok(match, selector);
  return match.declarations;
}

test("the Full HD workbench shares a bounded reading width and leaves room for both sidebars", () => {
  const tokens = rules.find(r => r.selectors === ":root" && r.declarations.includes("--measure:")).declarations;
  function width(css, viewport = 1920) {
    const bounds = css.match(/clamp\(([\d.]+)rem,\s*([\d.]+)(?:vw|%),\s*([\d.]+)rem\)/);
    assert.ok(bounds, css);
    const [, low, percent, high] = bounds;
    return Math.max(low * 16, Math.min(percent * viewport / 100, high * 16));
  }
  const navigation = width(rule("#navigation"));
  const overview = width(tokens.match(/--task-width:([^;]+)/)[1]);
  const measure = tokens.match(/--measure:([^;]+)/)[1];
  assert.ok(navigation >= 300 && navigation <= 320);
  assert.ok(overview >= 368 && overview <= 400);
  assert.ok(width(measure) >= 860 && width(measure) <= 920);
  assert.ok(width(measure, 1280) < width(measure));
  const column = rule("#empty, #thread, .composer");
  assert.match(column, /width:\s*100%/);
  assert.match(column, /max-width:\s*var\(--measure\)/);
  assert.match(column, /margin-inline:\s*auto/);
  assert.match(rule("#drawer.docked"), /width:\s*var\(--task-width\)/);
  assert.ok(width(rule("#settings-panel[open]")) > 12 * 16);
  assert.ok(width(rule("#appearance-page, #preferences-page")) > 47 * 16);
});

test("narrow session rows keep the center clear of Archive even with all actions expanded", () => {
  assert.match(rule(".session-rows"), /container-type:\s*inline-size/);
  assert.match(rule("#browser .session-quick button.icon"), /width:\s*var\(--quick-size,/);
  const [, cap, fraction] = rule(".session-rows li").match(/--quick-size:\s*min\(([\d.]+)rem,\s*([\d.]+)cqi\)/);
  const overlay = rules.find(r => r.selectors === ".session-rows .session-quick" && r.declarations.includes("position: absolute"));
  const [, inset] = overlay.declarations.match(/right:\s*([\d.]+)rem/);
  for (const width of [145, 155, 156, 192]) {
    const button = Math.min(cap * 16, width * fraction / 100);
    assert.ok(width - inset * 16 - 3 * button > width / 2, `row width ${width}`);
  }
});

test("turn actions wrap as whole buttons and square dimensions only target icons in the transcript", () => {
  const row = rule("#output-scroll .output-end");
  assert.match(row, /display:\s*flex/);
  assert.match(row, /flex-wrap:\s*wrap/);
  assert.match(row, /align-items:\s*center/);
  assert.match(rule("#output-scroll .output-end > button:not(.icon)"), /white-space:\s*nowrap/);
  const icon = rules.find(r => r.selectors.includes(".output-end > button.icon"));
  const width = icon.declarations.match(/(?:^|;)\s*width:\s*([^;]+)/)?.[1];
  assert.ok(width);
  assert.equal(icon.declarations.match(/(?:^|;)\s*height:\s*([^;]+)/)?.[1], width);
  for (const { selectors, declarations } of rules) {
    for (const selector of selectors.split(",")) {
      if (!/\.(output-end|message-actions)\b/.test(selector) || /\bsvg\s*$/.test(selector)) continue;
      if (/(?:^|;)\s*(?:width|height|inline-size|block-size):\s*[\d.]+(?:px|rem|em)\b/.test(declarations)) {
        assert.match(selector, /button\.icon\b/, selectors);
      }
      assert.doesNotMatch(declarations, /position:\s*(absolute|fixed)/, selectors);
    }
  }
});

test("narrow and compact transcript rows yield snippet width before status or failure controls", () => {
  const tasks = rules.find(r => r.selectors.startsWith("#output-scroll .task-activity,"));
  assert.match(tasks.declarations, /display:\s*flex/);
  assert.match(tasks.declarations, /white-space:\s*nowrap/);
  assert.match(tasks.declarations, /width:\s*100%/);
  assert.match(rule(".task-snippet"), /flex:\s*1\s+1\s+0/);
  assert.match(rule(".task-snippet"), /max-width:\s*max-content/);
  assert.match(rule(".task-snippet:empty"), /display:\s*none/);
  assert.match(rule(".task-activity > strong, .task-child > strong, .task-snippet"), /text-overflow:\s*ellipsis/);
  assert.match(rule(".task-activity time, .task-child time, .task-activity .state"), /flex:\s*none/);
  assert.match(rule(':root[data-density="compact"] #output-scroll .task-activity'), /min-height:/);
  assert.match(rule("#transcript .turn-process > summary"), /flex-wrap:\s*wrap/);
  assert.match(rule(".process-title, .tool-action"), /text-overflow:\s*ellipsis/);
  assert.match(rule(".icon-hint"), /position:\s*fixed/);
  assert.match(rule(".icon-hint"), /pointer-events:\s*none/);
  assert.match(rule(".icon-hint"), /white-space:\s*pre-line/);
  assert.match(rule(".visual-label"), /clip-path:\s*inset\(50%\)/);
  assert.match(rule(".visual-label"), /inset:\s*0 auto auto 0/);
  assert.match(rule("#tasks .task > details[open] + .state .visual-label"), /clip-path:\s*none/);
  assert.match(rule(".editor .model-trigger > .turn-recipient"), /white-space:\s*normal/);
  assert.match(rule(".turn-recipient"), /overflow-wrap:\s*anywhere/);
  assert.doesNotMatch(sheets.join("\n"), /^\s*#task-count\s*\{[^}]*display:\s*none/m);
  assert.match(rule("#tasks .task > details:first-of-type > summary"), /flex-wrap:\s*wrap/);
  assert.match(rule(".task-activity > strong, .task-child > strong"), /overflow-wrap:\s*anywhere/);
  assert.ok(sheets.some(css => /@media \(hover: hover\) and \(pointer: fine\)\s*\{\s*\.turn-process:not\(\[open\]\) > summary \.process-kind/.test(css)));
  const palettes = rules.filter(row => row.selectors.includes("[data-palette=") && row.declarations.includes("--surface:"));
  assert.equal(palettes.length, 6);
  for (const palette of palettes) {
    for (const color of ["ink", "muted", "ok", "warn", "error", "edge", "popover", "brand", "tint"]) assert.ok(palette.declarations.includes("--" + color + ":"));
  }
});

test("the update modal bounds long text and keeps the restart and cancel controls accessible on small windows", () => {
  assert.match(rule("#desktop-update"), /width:\s*min\(32rem, 100vw - 2rem\)/);
  assert.match(rule("#desktop-update"), /max-height:\s*calc\(100vh - 2rem\)/);
  assert.match(rule(".update-details, #update-status"), /overflow:\s*auto/);
  assert.match(rule("#desktop-update footer"), /flex-wrap:\s*wrap/);
  assert.match(rule("#update-summary, #update-status, #update-problem"), /white-space:\s*pre-wrap/);
  assert.match(rule("#update-reminder"), /width:\s*min\(28rem, 100vw - 1\.5rem\)/);
  assert.match(rule("#update-reminder"), /flex-wrap:\s*wrap/);
  assert.match(rule("#about-updates label, #about-updates .line"), /flex-wrap:\s*wrap/);
  assert.match(rule("#about-updates select"), /max-width:\s*100%/);
  assert.match(rule("#update-status"), /max-height:\s*32vh/);
  assert.match(rule(".update-blocker button"), /white-space:\s*normal/);
});

test("narrow toolbars keep their SVGs and touch session actions do not require a hover", () => {
  assert.match(rule(".toolbar > button.icon"), /flex:\s*none/);
  assert.match(rule("button.icon > svg"), /pointer-events:\s*none/);
  for (const { selectors, declarations } of rules) {
    if (/(?:\.toolbar|#(?:activity|command)-trigger).*\bsvg\b/.test(selectors)) assert.doesNotMatch(declarations, /display:\s*none/);
  }
  assert.match(rule(".nav-tools"), /display:\s*flex/);
  assert.match(rule("#open-settings"), /margin-left:\s*auto/);
  for (const selector of [".session-rows .session-quick", ".run-quick"]) {
    assert.match(rule(selector), /display:\s*flex/);
    const css = sheets.find(sheet => sheet.includes(selector));
    assert.match(css, /@media \(hover: hover\) and \(pointer: fine\)/);
    assert.match(css, /@media \(hover: none\), \(pointer: coarse\)/);
  }
  const quick = rule('.workflow-session:not(:hover, :focus-within, :has([aria-expanded="true"])) .run-quick');
  assert.doesNotMatch(quick, /display:\s*none|visibility:\s*hidden/);
  assert.match(quick, /pointer-events:\s*none/);
  assert.match(rule(".context-menu .context-description"), /overflow-wrap:\s*anywhere/);
});

test("approval controls can wrap without squeezing the heading or clipping the action bar", () => {
  assert.match(rule("#pending-view > header.line"), /flex-wrap:\s*wrap/);
  assert.match(rule("#pending-summary"), /flex:\s*1\s+1\b/);
  assert.match(rule("#items .interaction-actions"), /flex-wrap:\s*wrap/);
});

test("the transcript, pending card and tools occupy separate tracks in a height-aware thread", () => {
  const thread = rule("#thread");
  assert.match(thread, /display:\s*grid/);
  assert.match(thread, /container-type:\s*size/);
  assert.match(thread, /grid-template(?:-rows)?:\s*minmax\(\s*0,\s*1fr\s*\)\s+auto\s+auto\s*[/;]/);
  const pending = rule("#pending-view");
  assert.match(pending, /grid-row:\s*2\b/);
  assert.match(pending, /max-height:[^;]*cqh/);
  assert.match(pending, /overflow(?:-y)?:\s*auto/);
  for (const row of rules.filter(r => r.selectors === "#pending-view")) {
    assert.doesNotMatch(row.declarations, /position:\s*(absolute|fixed)/);
  }
  const compact = sheets.find(sheet => sheet.includes(".editor.idle-guidance"))
    .match(/([^\n{]+\.editor\.idle-guidance)\s*\{((?:[^{}]|\{[^{}]*\})*)\}/);
  assert.equal(compact[1], "#thread:not([hidden]):has(> #pending-view:not([hidden]) .question:not([hidden]) > .interaction-actions:not([hidden])) + #compose-stage:not([inert]) .editor.idle-guidance");
  assert.match(compact[2], /flex-direction:\s*row/);
  assert.match(compact[2], /#draft\s*\{[^}]*min-height:\s*0/);
  assert.doesNotMatch(compact[2], /display:\s*none|visibility:\s*hidden/);
});

test("the overview remains reachable and only a completed summary yields space to a loaded attachment question", () => {
  assert.match(rule("body:has(#drawer.docked:not([hidden])) #workspace-status"), /display:\s*none/);
  assert.match(rule(".drawer-resize"), /touch-action:\s*none/);
  const css = sheets.find(sheet => sheet.includes(".drawer-resize"));
  const compact = css.match(/@media \(width < 68rem\) and \(max-height: 38rem\)\s*\{([\s\S]*?)\n\}/)[1];
  assert.match(compact, /#compose-stage:not\(\[inert\]\) \.editor \.image-file/);
  assert.ok(compact.includes("#pending-view:not([hidden]) .question:not([hidden]) > .interaction-actions:not([hidden])"));
  assert.ok(compact.includes("#turn-tools:not(:focus-within):not(:has(> :not([hidden], #subtask-summary.all-completed)))"));
  assert.match(compact, /#subtask-summary\.all-completed:not\(:focus\)\s*\{\s*display:\s*none/);
  assert.doesNotMatch(compact, /\.stop\b|\.image-strip|\.has-failures|\.tool-failures|#draft\b/);
});

test("project actions have their own column, independent of hover and long paths", () => {
  assert.match(rule(".project-line"), /grid-template-columns:\s*minmax\(\s*0,\s*1fr\s*\)\s+auto/);
  assert.match(rule(".project-actions"), /display:\s*(flex|grid)/);
  for (const { selectors, declarations } of rules) {
    if (/#(?:new-thread|create-worktree)\b/.test(selectors)) {
      assert.doesNotMatch(declarations, /display:\s*none|visibility:\s*hidden|opacity:\s*0(?:\.0+)?(?=\s*(?:;|$))/);
    }
  }
});

test("settings reserve a navigation column and the graph inspector overlays narrow canvases", () => {
  assert.match(rule("#settings-panel[open]"), /grid-template:[^/]*\/\s*\S[^;]*\s+minmax\(\s*0,\s*1fr\s*\)/);
  assert.match(rule(".workflow-graph-content.collapsed"), /grid-template-columns:\s*minmax\(\s*0,\s*1fr\s*\)\s*;/);
  const narrow = sheets.flatMap(css => Array.from(
    css.matchAll(/@container\s+graph\s*\(\s*max-width:[^)]+\)\s*\{((?:[^{}]|\{[^{}]*\})*)\}/g), match => match[1]));
  assert.ok(narrow.some(block => {
    return /\.workflow-graph-content\s*\{[^}]*grid-template-columns:\s*minmax\(\s*0,\s*1fr\s*\)\s*;/.test(block)
      && /\.workflow-inspector\s*\{[^}]*position:\s*absolute/.test(block);
  }));
});
