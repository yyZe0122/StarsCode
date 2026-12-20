import assert from "node:assert/strict";
import { readFile, readdir } from "node:fs/promises";
import { test } from "node:test";

const src = new URL("../src/", import.meta.url);
const files = (await readdir(src)).filter(name => name.endsWith(".css"));
const sheets = await Promise.all(files.map(name => readFile(new URL(name, src), "utf8")));
const rules = sheets.flatMap(css => Array.from(css.replace(/\/\*[\s\S]*?\*\//g, "").matchAll(/([^{}]+)\{([^{}]*)\}/g),
  ([, selectors, declarations]) => ({ selectors: selectors.trim(), declarations })));

function rule(selector) {
  const match = rules.find(r => r.selectors === selector);
  assert.ok(match, selector);
  return match.declarations;
}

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
  assert.match(rule(".task-snippet"), /flex:\s*1\s+1\s+0/);
  assert.match(rule(".task-activity > strong, .task-child > strong, .task-snippet"), /text-overflow:\s*ellipsis/);
  assert.match(rule(".task-activity time, .task-child time, .task-activity .state"), /flex:\s*none/);
  assert.match(rule(':root[data-density="compact"] #output-scroll .task-activity'), /min-height:/);
  assert.match(rule("#transcript .turn-process > summary"), /flex-wrap:\s*wrap/);
  assert.match(rule(".process-title, .tool-action"), /text-overflow:\s*ellipsis/);
  assert.match(rule(".icon-hint"), /position:\s*fixed/);
  assert.match(rule(".icon-hint"), /pointer-events:\s*none/);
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
