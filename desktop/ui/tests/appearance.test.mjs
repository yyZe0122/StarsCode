import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { source, starsDOM, StarsElement } from "./test-bundle.mjs";

const key = "starscode.appearance";
const defaults = {
  theme: "obsidian", dark: "obsidian", light: "paper", accent: null,
  density: "comfortable", ui: "system", code: "system", size: 16, codeSize: 14, line: 1.7,
};
const custom = { theme: "system", dark: "midnight", light: "warm-light", accent: "#8D25ED",
  density: "compact", ui: "yahei", code: "consolas", size: 18, codeSize: 12, line: 2 };
const names = {
  obsidian: ["石墨紫", "Graphite Violet"], midnight: ["松烟青", "Pine Teal"], "warm-dark": ["暖炭", "Warm Charcoal"],
  paper: ["瓷白紫", "Porcelain Violet"], mist: ["雾青", "Mist Teal"], "warm-light": ["暖象牙", "Warm Ivory"],
};
const css = readFileSync(new URL("../src/tokens.css", import.meta.url), "utf8");
const colors = Object.fromEntries(Array.from(css.matchAll(/\[data-palette="([^"]+)"\]\s*\{([^}]+)/g),
  ([, id, body]) => [id, Object.fromEntries(Array.from(body.matchAll(/--([\w-]+):\s*([^;]+)/g), ([, k, v]) => [k, v]))]));

function change(input, value) {
  input.value = value;
  input.onchange();
}

async function setup(ctx, { stored, language = "en", temporary = false } = {}) {
  const { get } = starsDOM();
  const page = get("appearance-page"), trigger = get("command-trigger");
  document.body.append(page, trigger);
  const root = document.documentElement = new StarsElement("html");
  root.style.setProperty = (name, value) => { root.style[name] = value; };
  root.style.removeProperty = name => { delete root.style[name]; };
  const system = Object.assign(new EventTarget(), { matches: true });
  const writes = [], reports = [], clipboard = [];
  const data = new Map([["starscode.notifications", "private"], ["starscode.language", language]]);
  if (stored !== undefined) data.set(key, stored);
  const env = { temporary };
  const globals = {
    window: Object.assign(new EventTarget(), { setTimeout() {} }),
    navigator: { clipboard: { async writeText(text) {
      if (env.denied) throw Error("clipboard blocked");
      clipboard.push(text);
    } } },
    localStorage: {
      getItem(name) { return data.get(name) ?? null; },
      setItem(name, value) {
        writes.push(name);
        if (env.blocked) throw Error("storage blocked");
        if (!env.dropped) data.set(name, value);
      },
    },
    matchMedia(query) { assert.equal(query, "(prefers-color-scheme: dark)"); return system; },
    // The shared test DOM has no CSS engine. Resolve just the accent read by the color field.
    getComputedStyle(node) {
      assert.equal(node, root);
      return { getPropertyValue(name) {
        assert.equal(name, "--accent");
        return root.style["--custom-" + root.dataset.theme] ?? colors[root.dataset.palette].brand;
      } };
    },
  };
  for (const [name, value] of Object.entries(globals)) {
    const previous = Object.getOwnPropertyDescriptor(globalThis, name);
    Object.defineProperty(globalThis, name, { value, configurable: true });
    ctx.after(() => {
      if (previous) Object.defineProperty(globalThis, name, previous);
      else delete globalThis[name];
    });
  }
  const ui = await source("appearance", 'export { createCommandPalette } from "./command-palette";', {
    output: "export function loadedTurns() { return []; }",
  });
  const notifications = new StarsElement("fieldset");
  const appearance = ui.createAppearance(page, error => reports.push(error), notifications, () => env.temporary);
  ui.createCommandPalette({ connection: { status: "disconnected" } }, {}, { appearance, canNavigate: () => false }, {}, {}, {}, {});
  function command(query) {
    trigger.focus();
    window.dispatchEvent(Object.assign(new Event("keydown"), { key: "k", ctrlKey: true }));
    const overlay = get("command-palette");
    assert.ok(overlay.open);
    const search = overlay.querySelector("input");
    search.value = query;
    search.oninput(new Event("input"));
    const label = overlay.querySelector("li").firstElementChild.textContent;
    window.dispatchEvent(Object.assign(new Event("keydown"), { key: "Enter" }));
    assert.equal(overlay.open, false);
    assert.equal(document.activeElement, trigger);
    return label;
  }
  function dark(matches) { system.matches = matches; system.dispatchEvent(new Event("change")); }
  function button(text) { return page.querySelectorAll("button").find(node => node.textContent === text); }
  function exchange(text) {
    button(text).click();
    const dialog = page.querySelector(".appearance-json");
    return { dialog, field: dialog.querySelector("textarea"), action: dialog.querySelector(".primary") };
  }
  const radios = Object.fromEntries(page.querySelectorAll("input").filter(node => node.name === "theme").map(node => [node.value, node]));
  const [picker, hex] = page.querySelector(".appearance-accent").querySelectorAll("input");
  return { page, root, writes, reports, env, data, clipboard, command, dark, button, exchange, radios, picker, hex,
    stored: () => JSON.parse(data.get(key)), pair: page.querySelector(".system-palettes").querySelectorAll("select") };
}

for (const [index, language] of ["zh", "en"].entries()) {
  test("all six preview and Ctrl+K choices use the same palette keys and translated labels in " + language, async ctx => {
    const { page, root, writes, radios, command, stored } = await setup(ctx, { language });
    assert.equal(root.dataset.palette, "obsidian");
    assert.equal(root.style.fontSize, "16px");
    assert.equal(root.style["--text-code"], "14px");
    assert.deepEqual(writes, []);
    assert.deepEqual(page.querySelectorAll(".theme-preview").map(node => node.dataset.palette), Object.keys(names));
    for (const [id, labels] of Object.entries(names)) {
      const label = radios[id].parentElement;
      assert.equal(label.textContent, labels[index]);
      assert.equal(label.querySelector(".theme-preview").dataset.palette, id);
      assert.equal(command(labels[1 - index]), labels[index], "the alternate language is searchable");
      assert.equal(root.dataset.palette, id);
      assert.equal(root.dataset.theme, label.querySelector(".theme-preview").dataset.theme);
      assert.equal(stored().theme, id);
      assert.equal(radios[id].checked, true);
    }
    assert.deepEqual(writes, Object.keys(names).map(() => key));
  });
}

test("system pairs survive manual selection, OS changes, and command palette density toggles", async ctx => {
  const { pair: [night, day], dark, radios, root, page, writes, stored, command } = await setup(ctx);
  assert.ok(night.disabled && day.disabled);
  command("Follow system");
  assert.ok(!night.disabled && !day.disabled && radios.system.checked);
  assert.deepEqual(night.options.map(option => option.value), ["obsidian", "midnight", "warm-dark"]);
  assert.deepEqual(day.options.map(option => option.value), ["paper", "mist", "warm-light"]);
  change(night, "midnight");
  change(day, "mist");
  assert.equal(root.dataset.palette, "midnight");
  dark(false);
  assert.equal(root.dataset.palette, "mist");
  assert.equal(writes.length, 3, "an OS change must not persist the resolved palette");
  radios["warm-dark"].onchange();
  dark(true);
  assert.equal(root.dataset.palette, "warm-dark");
  command("Toggle compact density");
  assert.equal(page.querySelector("#interface-density").value, "compact");
  command("Follow system");
  assert.equal(root.dataset.palette, "midnight");
  assert.deepEqual(stored(), { ...defaults, theme: "system", dark: "midnight", light: "mist", density: "compact" });
  dark(false);
  assert.equal(root.dataset.palette, "mist");
});

test("appearance-only import, copy, manual fallback and reset preserve other local settings", async ctx => {
  const { root, page, data, stored, exchange, clipboard, env, writes, button } = await setup(ctx);
  const input = exchange("Import JSON");
  input.field.value = JSON.stringify(custom);
  await input.action.onclick();
  assert.equal(input.dialog.open, false);
  assert.deepEqual(stored(), custom);
  assert.equal(root.dataset.palette, "midnight");
  assert.equal(root.style.fontSize, "18px");
  assert.equal(root.style["--text-code"], "12px");
  assert.equal(root.style["--leading"], "2");
  assert.match(root.style["--ui"], /Microsoft YaHei UI/);
  assert.match(root.style["--mono"], /Consolas/);
  const fields = page.querySelector(".appearance-fonts").querySelectorAll("select");
  assert.deepEqual(fields.map(field => field.value), ["yahei", "18", "consolas", "12", "compact", "2"]);
  const output = exchange("Export JSON");
  assert.ok(output.field.readOnly);
  await output.action.onclick();
  assert.deepEqual(JSON.parse(clipboard[0]), custom);
  env.denied = true;
  const select = ctx.mock.method(output.field, "select");
  await output.action.onclick();
  assert.equal(select.mock.callCount(), 1);
  assert.match(output.dialog.textContent, /Ctrl\+C/);
  output.dialog.close();
  change(fields[3], "20");
  assert.equal(root.style.fontSize, "18px");
  assert.equal(root.style["--text-code"], "20px");
  button("Reset appearance").click();
  assert.deepEqual(stored(), defaults);
  assert.equal(root.dataset.palette, "obsidian");
  assert.equal(root.style["--custom-dark"], undefined);
  assert.equal(root.style["--custom-light"], undefined);
  assert.equal(root.style["--ui"], undefined);
  assert.equal(root.style["--mono"], undefined);
  assert.equal(data.get("starscode.language"), "en");
  assert.equal(data.get("starscode.notifications"), "private");
  assert.deepEqual(writes, [key, key, key]);
});

test("invalid JSON or unexpected fields leave the current appearance and local storage untouched", async ctx => {
  const raw = JSON.stringify(custom);
  const { exchange, root, writes, reports, data } = await setup(ctx, { stored: raw });
  const { dialog, field, action } = exchange("Import JSON");
  const invalid = [
    "not JSON", "null", "[]", "{}", raw + " ".repeat(4096), raw.replace("{", '{"theme":"paper",'),
    raw.replace("{", '{"__proto__":{},'),
    ...[{ language: "zh" }, { notifications: true }, { api_key: "secret" }, { prompt: "private" },
      { workspace: "private" }, { model: "private" }, { theme: "light" }, { dark: "paper" }, { light: "obsidian" },
      { ui: "url(https://example.invalid)" }, { code: "constructor" }, { accent: "<script>" }, { accent: "#fff; color: red" },
      { accent: "#12345678" }, { accent: false }, { size: "16" }, { size: 21 }, { line: 0 }, { codeSize: 11 },
      { density: "narrow" }, { dark: undefined }].map(fields => JSON.stringify({ ...defaults, ...fields })),
  ];
  for (const text of invalid) {
    field.value = text;
    await action.onclick();
    assert.equal(field.getAttribute("aria-invalid"), "true");
    assert.ok(dialog.open);
    assert.equal(root.dataset.palette, "midnight");
    assert.equal(root.style.fontSize, "18px");
    assert.equal(data.get(key), raw);
  }
  assert.deepEqual(writes, []);
  assert.deepEqual(reports, []);
  field.value = JSON.stringify(defaults);
  field.oninput();
  await action.onclick();
  assert.equal(root.dataset.palette, "obsidian");
  assert.deepEqual(writes, [key]);
});

function luminance(color) {
  const [r, g, b] = color.match(/[\da-f]{2}/gi).map(pair => parseInt(pair, 16) / 255)
    .map(n => n <= 0.04045 ? n / 12.92 : ((n + 0.055) / 1.055) ** 2.4);
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

function contrast(foreground, background) {
  const a = luminance(foreground), b = luminance(background);
  return (Math.max(a, b) + 0.05) / (Math.min(a, b) + 0.05);
}

test("the two default palettes keep their specified surfaces and all six separate reading and selection layers", () => {
  const swatches = palette => ["surface", "side", "editor", "ink", "brand"].map(name => palette[name]);
  assert.deepEqual(swatches(colors.obsidian), ["#19191C", "#141416", "#222226", "#EDEDF0", "#BCA8FF"]);
  assert.deepEqual(swatches(colors.paper), ["#FEFEFD", "#F4F4F3", "#FFFFFF", "#242328", "#6745BF"]);
  assert.deepEqual([colors.midnight.surface, colors.midnight.brand], ["#14201F", "#85DBCA"]);
  assert.deepEqual(Object.keys(colors).sort(), Object.keys(names).sort());
  for (const [id, palette] of Object.entries(colors)) {
    assert.notEqual(palette.hover, palette.selected);
    assert.equal(new Set([palette.ok, palette.error, palette.warn, palette.running, palette.stopped]).size, 5);
    for (const surface of ["surface", "side", "raised", "editor", "popover", "hover", "selected"]) {
      for (const text of ["ink", "ink-secondary", "muted"]) {
        assert.ok(contrast(palette[text], palette[surface]) >= 4.5, id + " " + text + " on " + surface);
      }
    }
  }
});

test("custom accent retains its input and stays legible on all six palettes and primary buttons", async ctx => {
  const { picker, hex, stored, writes, root, page, button } = await setup(ctx);
  const foreground = Object.fromEntries(Array.from(css.matchAll(/\[data-theme="(\w+)"\]\s*\{[^}]*--on-accent:\s*(#[\da-f]{6})/gi),
    ([, mode, color]) => [mode, color]));
  for (const color of ["#000000", "#FFFFFF", "#FF0000", "#888888", "#0055FF"]) {
    change(picker, color.toLowerCase());
    assert.equal(stored().accent, color);
    assert.equal(hex.value, color);
    if (color === "#000000") assert.ok(page.querySelector("#accent-hint").textContent.includes(root.style["--custom-dark"]));
    for (const preview of page.querySelectorAll(".theme-preview")) {
      const { palette, theme } = preview.dataset;
      const paletteColors = colors[palette];
      assert.match(paletteColors.tint, /var\(--accent\)/);
      for (const accent of [paletteColors.brand, root.style["--custom-" + theme]]) {
        assert.match(accent, /^#[\da-f]{6}$/i);
        assert.ok(contrast(accent, foreground[theme]) >= 4.5, palette + " button");
        for (const surface of ["surface", "side", "raised", "editor", "popover", "hover", "selected"]) {
          assert.ok(contrast(accent, paletteColors[surface]) >= 4.5, palette + " " + surface + " " + accent);
        }
      }
    }
  }
  change(hex, "#bca8ff");
  assert.equal(root.style["--custom-dark"], "#BCA8FF");
  const count = writes.length;
  for (const invalid of ["#123", "123456", "#12345678", "#abcdef;", "var(--brand)", ""]) {
    change(hex, invalid);
    assert.equal(hex.getAttribute("aria-invalid"), "true");
    assert.equal(writes.length, count);
    assert.equal(stored().accent, "#BCA8FF");
  }
  button("Use theme color").click();
  assert.equal(stored().accent, null);
  assert.equal(root.style["--custom-dark"], undefined);
  assert.equal(hex.value, colors.obsidian.brand);
});

test("damaged local preferences are projected before use or export and cannot spread into another setting", async ctx => {
  const { root, exchange, writes } = await setup(ctx, { stored: JSON.stringify({
    ...custom, dark: "paper", light: 42, code: "url(file)", size: -1, accent: "red", private: "unused", project: "unsaved",
  }) });
  const { field } = exchange("Export JSON");
  assert.equal(root.dataset.palette, "obsidian");
  assert.equal(root.style["--mono"], undefined);
  assert.deepEqual(JSON.parse(field.value), { ...custom, dark: "obsidian", light: "paper", code: "system", size: 16, accent: null });
  assert.deepEqual(writes, []);
});

test("temporary changes and imports affect only this window, including commands while Settings is closed", async ctx => {
  const { page, root, writes, exchange, command, data } = await setup(ctx, { temporary: true });
  const { field, action } = exchange("Import JSON");
  field.value = JSON.stringify(custom);
  await action.onclick();
  assert.match(page.querySelector(".appearance-status").textContent, /temporary mode/);
  page.hidden = true;
  command("Warm Ivory");
  assert.equal(root.dataset.palette, "warm-light");
  assert.match(document.body.querySelector(".appearance-flash").textContent, /temporary mode/);
  assert.deepEqual(writes, []);
  assert.equal(data.has(key), false);
});

test("parse errors, rejected writes and lost writes give feedback without undoing a window selection", async ctx => {
  const { page, root, env, command, data, reports } = await setup(ctx, { stored: "{", language: "zh" });
  assert.equal(root.dataset.palette, "obsidian");
  assert.match(page.querySelector(".appearance-status").textContent, /无法读取/);
  page.hidden = true;
  env.blocked = true;
  command("雾青");
  assert.match(document.body.querySelector(".appearance-flash").textContent, /本机存储不可用/);
  assert.equal(root.dataset.palette, "mist");
  env.blocked = false;
  env.dropped = true;
  command("暖炭");
  assert.equal(root.dataset.palette, "warm-dark");
  assert.equal(reports.length, 2);
  for (const report of reports) assert.match(report, /仅在本次打开时生效/);
  assert.equal(data.get(key), "{");
  page.hidden = false;
  env.dropped = false;
  command("瓷白紫");
  assert.equal(page.querySelector(".appearance-status").textContent, "");
  assert.equal(reports.at(-1), undefined);
});
