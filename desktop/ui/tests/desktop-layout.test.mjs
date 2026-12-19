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
  assert.match(icon.declarations, /\bwidth:\s*1\.5rem/);
  assert.match(icon.declarations, /\bheight:\s*1\.5rem/);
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

test("approval controls can wrap without squeezing the heading or clipping the action bar", () => {
  assert.match(rule("#pending-view > header.line"), /flex-wrap:\s*wrap/);
  assert.match(rule("#pending-summary"), /flex:\s*1\s+1\s+[\d.]+rem/);
  assert.match(rule("#items .interaction-actions"), /flex-wrap:\s*wrap/);
});

test("the two-column settings layout reserves room for English category names at larger font sizes", () => {
  const layouts = rules.filter(r => r.selectors === "#settings-panel[open]" && r.declarations.includes("clamp("));
  assert.ok(layouts.length);
  for (const { declarations } of layouts) {
    const [, minimum] = declarations.match(/clamp\(([\d.]+)rem/);
    assert.ok(Number(minimum) >= 9, declarations);
  }
});
