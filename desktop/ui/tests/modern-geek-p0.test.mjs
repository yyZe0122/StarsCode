import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { build } from "vite";

const entry = fileURLToPath(new URL("../src/provider-console.ts", import.meta.url));
const bundle = await build({ root: fileURLToPath(new URL("..", import.meta.url)),
  configFile: false, envDir: false, publicDir: false, logLevel: "silent",
  plugins: [{ name: "test-entry", transform(code, id) {
    if (id === entry.replaceAll("\\", "/")) return code + '\nexport { failureCapsule } from "./failure";'
      + '\nexport { versionResult } from "./inspection-updates";'
      + '\nexport { validProgram } from "./first-setup";';
  } }],
  build: { write: false, minify: false, lib: { entry, formats: ["es"] } } });
const chunk = [bundle].flat()[0].output.find(item => item.isEntry);
const source = "data:text/javascript;base64," + Buffer.from(chunk.code).toString("base64");

// Dispatch clicks even inside inert containers to exercise the handlers' own guards.
class Element {
  constructor(tag) { this.tag = tag; }
  children = []; attributes = new Map(); dataset = {}; className = ""; open = false;
  get firstChild() { return this.children[0]; }
  get isConnected() { return this.closest("body") === document.body; }
  get textContent() { return this.children.map(node => node.textContent ?? node).join(""); }
  set textContent(text) { this.replaceChildren(...(text ? [text] : [])); }
  append(...nodes) {
    for (const node of nodes) if (node instanceof Element) node.parentElement = this;
    this.children.push(...nodes);
  }
  replaceChildren(...nodes) { this.children = []; this.append(...nodes); }
  setAttribute(name, value) { this.attributes.set(name, value); }
  getAttribute(name) { return this.attributes.get(name); }
  hasAttribute(name) { return this.attributes.has(name); }
  removeAttribute(name) { this.attributes.delete(name); }
  matches(selector) {
    if (selector === "[inert]") return this.hasAttribute("inert");
    if (selector === ":disabled") return this.disabled;
    return selector.split(/,\s*/).some(key => key.startsWith(".") ? this.className.split(" ").includes(key.slice(1)) : this.tag === key);
  }
  closest(selector) { return this.matches(selector) ? this : this.parentElement?.closest(selector); }
  querySelector(selector) {
    for (const node of this.children) {
      if (!(node instanceof Element)) continue;
      const match = node.matches(selector) ? node : node.querySelector(selector);
      if (match) return match;
    }
    return null;
  }
  click() {
    if (!this.disabled) return this.onclick?.({ detail: 1, preventDefault: () => assert.fail("single click cancelled") });
  }
  showModal() { assert.fail("diagnostics must stay inline"); }
  focus() { document.activeElement = this; }
  scrollIntoView() {}
}

async function setup(ctx) {
  const body = new Element("body");
  const targets = { "settings-manage": new Element("button"), "settings-diagnostics": new Element("button") };
  body.append(...Object.values(targets));
  const globals = {
    document: { body, getElementById: id => targets[id], createElement(tag) {
      assert.notEqual(tag, "dialog");
      return new Element(tag);
    } },
    window: { __STARSCODE_SYSTEM_LANGUAGE__: "zh", setTimeout() {} },
    navigator: { clipboard: { writeText: ctx.mock.fn(async () => {}) } },
  };
  for (const [key, value] of Object.entries(globals)) {
    const prior = Object.getOwnPropertyDescriptor(globalThis, key);
    Object.defineProperty(globalThis, key, { configurable: true, value });
    ctx.after(() => {
      if (prior) Object.defineProperty(globalThis, key, prior);
      else delete globalThis[key];
    });
  }
  return import(source);
}

const unknown = { category: "unclassified", code: "http_unknown", source: "http", stage: "response",
  retryable: false, http_status: 429, retry_after_seconds: 12 };

test("official and HTTP failures expand inline and an unexplained 429 stays distinct from quota and rate limits", async ctx => {
  const { failureCapsule } = await setup(ctx);
  for (const [failure, message] of [
    [{ category: "executable", code: "executable_missing", source: "agentenv", stage: "launch", retryable: false }, /找不到本地程序/],
    [{ ...unknown, category: "rate_limit", code: "http_rate_limit", retryable: true }, /请求已被限流/],
    [unknown, /HTTP 429 · 服务未说明拒绝原因/],
  ]) {
    const block = failureCapsule(failure);
    document.body.append(block);
    assert.ok(block.matches(".sc-diag-block"));
    assert.match(block.querySelector(".failure-summary").textContent, message);
    if (failure === unknown) assert.doesNotMatch(block.textContent, /额度|限流/);
    const details = block.querySelector("details");
    assert.equal(details.open, false);
    assert.equal(details.firstChild.tag, "summary");
    details.firstChild.click();
    assert.ok(details.querySelector("dl").textContent.includes(failure.code));
  }
});

test("copy uses only receipt fields and remains usable after clipboard denial", async ctx => {
  const { failureCapsule } = await setup(ctx);
  const block = failureCapsule({ ...unknown, detail: "raw error", stderr: "sensitive stderr", token: "secret" });
  assert.doesNotMatch(block.textContent, /raw error|sensitive stderr|secret/);
  document.body.append("surrounding credential", block);
  block.querySelector("dl").append("unrelated DOM text");
  const copy = block.querySelector(".sc-diag-copy");
  const write = navigator.clipboard.writeText.mock;
  write.mockImplementationOnce(async () => { throw new Error("denied"); });
  const pending = copy.click();
  assert.equal(copy.getAttribute("aria-disabled"), "true");
  await assert.doesNotReject(pending);
  assert.equal(copy.hasAttribute("aria-disabled"), false);
  assert.equal(copy.textContent, "复制摘要");
  await copy.click();
  assert.equal(copy.textContent, "已复制");
  const expected = ["来源 = 云端与协议", "类别 = unclassified", "细码 = http_unknown", "阶段 = response",
    "来源组件 = http", "可重试 = 否", "HTTP 状态 = 429", "建议等待（秒） = 12"].join("\n");
  assert.deepEqual(write.calls.map(call => call.arguments), [[expected], [expected]]);
});

test("adding a model blocks both navigation and copying inside the inert settings pane", async ctx => {
  const { failureCapsule } = await setup(ctx);
  const pane = new Element("section");
  document.body.append(pane);
  const block = failureCapsule(unknown);
  pane.append(block);
  const navigate = ctx.mock.fn();
  document.getElementById("settings-diagnostics").onclick = navigate;
  const action = block.querySelector(".failure-action");
  const copy = block.querySelector(".sc-diag-copy");
  pane.setAttribute("inert", "");
  action.click();
  await copy.click();
  assert.equal(navigate.mock.callCount(), 0);
  assert.equal(navigator.clipboard.writeText.mock.callCount(), 0);
  pane.removeAttribute("inert");
  action.click();
  await copy.click();
  assert.equal(navigate.mock.callCount(), 1);
  assert.equal(navigator.clipboard.writeText.mock.callCount(), 1);
});

for (const [origin, code, message] of [
  ["agentenv", "digest_mismatch", /本地程序未通过校验，本次未启动 CLI/],
  ["agentenv", "installation_changed", /本地程序未通过校验，本次未启动 CLI/],
  ["agentenv", "version_mismatch", /本地程序版本不符合兼容要求/],
  ["claude", "version_mismatch", /^本地程序版本不兼容$/],
  ["codex", "version_mismatch", /^本地程序版本不兼容$/],
]) {
  test(origin + "/" + code + " reports the correct cause and locates the executable", async ctx => {
    const { createProviderConsole, verificationFailure } = await setup(ctx);
    const driver = origin === "claude" ? "claude" : "codex";
    const ui = createProviderConsole({ id: "test", driver, executable: driver }, assert.fail);
    const field = new Element("input");
    field.className = "provider-executable";
    ui.connection.append(new Element("input"), field);
    document.body.append(ui.root, ui.catalog, ui.connection, ui.advanced);
    const failure = { category: "version", code, source: origin, retryable: false,
      stage: code === "installation_changed" ? "admission" : "initialize" };
    ui.issue("discovery", failure, verificationFailure(failure));
    const block = ui.root.querySelector(".sc-diag-block");
    assert.match(block.querySelector(".failure-summary").textContent, message);
    if (code === "version_mismatch") assert.doesNotMatch(block.textContent, /本次未启动 CLI/);
    assert.equal(ui.active(), "catalog");
    assert.ok(ui.connection.hidden);
    const repair = block.querySelector(".failure-repair");
    assert.equal(repair.textContent, "定位程序路径");
    repair.click();
    assert.equal(ui.active(), "connection");
    assert.ok(ui.catalog.hidden && !ui.connection.hidden);
    assert.equal(document.activeElement, field);
  });
}

test("a verified native executable does not imply a particular verification method", async ctx => {
  const { versionResult } = await setup(ctx);
  const result = versionResult({ provider_id: "test", saved_revision: "a".repeat(64), checked_at: "2026-01-01T00:00:00Z",
    product: "codex", local: { state: "detected", version: "0.171.0", sha256: "match" },
    verified_version: "0.171.0", compatibility: "verified", upstream: { state: "not_checked", checked_at: null }, update_available: null });
  assert.match(result.textContent, /原生程序校验通过/);
  assert.doesNotMatch(result.textContent, /SHA-256 匹配/);
});

test("Windows official programs accept native executables and driver names but reject wrappers and unsafe paths", async ctx => {
  const { validProgram } = await setup(ctx);
  for (const path of ["C:\\tools\\codex.cmd", "C:\\tools\\codex.bat", "C:\\tools\\codex.ps1",
    "C:\\tools\\..\\codex.exe", "C:\\tools\\{file:codex}.exe"]) {
    assert.equal(validProgram("codex", path), false, path);
  }
  assert.ok(validProgram("antigravity", "C:\\Users\\Ze\\AppData\\Local\\agy\\bin\\agy.exe"));
  for (const [driver, name] of [["antigravity", "agy"], ["codex", "codex"], ["claude", "claude"]]) {
    assert.ok(validProgram(driver, name), driver);
  }
});

test("six palettes define surfaces and panel and page changes have no slide delay", async () => {
  const tokens = await readFile(new URL("../src/tokens.css", import.meta.url), "utf8");
  for (const name of ["obsidian", "midnight", "warm-dark", "paper", "warm-light", "mist"]) {
    assert.match(tokens, new RegExp('\\[data-palette="' + name + '"\\]\\s*\\{[^}]*--surface:'));
  }
  const motion = await readFile(new URL("../src/motion.css", import.meta.url), "utf8");
  assert.match(motion, /--motion-panel:\s*0ms;/);
  assert.match(motion, /--motion-page:\s*0ms;/);
  assert.doesNotMatch(motion, /\b(?:200|240)ms\b|translate[XY]?\(/i);
});
