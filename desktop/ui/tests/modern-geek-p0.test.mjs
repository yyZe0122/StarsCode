import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { test } from "node:test";
import { source } from "./test-bundle.mjs";

// Dispatch clicks even inside inert containers to exercise the handlers' own guards.
class Element extends EventTarget {
  constructor(tag) { super(); this.tag = tag; }
  children = []; attributes = new Map(); dataset = {}; className = ""; open = false;
  classList = {
    add: key => { if (!this.matches("." + key)) this.className += " " + key; },
    toggle: (key, on) => {
      if (on) this.classList.add(key);
      else this.className = this.className.split(" ").filter(item => item !== key).join(" ");
    },
  };
  get firstChild() { return this.children[0]; }
  get isConnected() { return this.closest("body") === document.body; }
  get textContent() { return this.children.map(node => node.textContent ?? node).join(""); }
  set textContent(text) { this.replaceChildren(...(text ? [text] : [])); }
  append(...nodes) {
    for (const node of nodes) if (node instanceof Element) node.parentElement = this;
    this.children.push(...nodes);
  }
  prepend(...nodes) { this.replaceChildren(...nodes, ...this.children); }
  after(node) {
    node.parentElement = this.parentElement;
    const siblings = this.parentElement.children;
    siblings.splice(siblings.indexOf(this) + 1, 0, node);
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
    document: { body, getElementById: id => targets[id], createElementNS: (_, tag) => new Element(tag), createElement(tag) {
      assert.notEqual(tag, "dialog");
      return new Element(tag);
    } },
    window: Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: "zh", setTimeout() {} }),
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
  return source("provider-console", [
    'export { failureCapsule } from "./failure";',
    'export { versionResult } from "./inspection-updates";',
    'export { validProgram } from "./first-setup";',
  ].join("\n"));
}

const unknown = { category: "unclassified", code: "http_unknown", source: "http", stage: "response",
  retryable: false, http_status: 429, retry_after_seconds: 12 };
const controls = { title: "Test", toggle: assert.fail, setMain: assert.fail };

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
  assert.equal(copy.getAttribute("aria-label"), "复制摘要");
  assert.equal(copy.title, "复制摘要");
  assert.equal(copy.querySelector("svg").getAttribute("aria-hidden"), "true");
  await copy.click();
  assert.equal(copy.getAttribute("aria-label"), "已复制");
  assert.equal(copy.title, "已复制");
  const expected = ["来源 = 云端与协议", "类别 = unclassified", "细码 = http_unknown", "阶段 = response",
    "来源组件 = http", "可重试 = 否", "HTTP 状态 = 429", "建议等待（秒） = 12"].join("\n");
  assert.deepEqual(write.calls.map(call => call.arguments), [[expected], [expected]]);
});

test("duplicate inspection receipts keep focus, separate tickets stay distinct and unknown fields never reach copy", async ctx => {
  const { createProviderConsole } = await setup(ctx);
  const ui = createProviderConsole({ id: "work", driver: "codex" }, controls);
  document.body.append(ui.root);
  const error = { code: "deadline_exceeded", failure: unknown, request_id: "first", correlation_id: "a".repeat(32) };
  ui.inspection("discovery", error, "ignored");
  const group = ui.root.querySelector(".provider-errors");
  const first = group.firstChild;
  const copy = first.querySelector(".sc-diag-copy");
  copy.focus();
  ui.inspection("discovery", { ...error }, "ignored");
  ui.inspection("probe", error, "ignored");
  ui.inspection("cli", { ...error, request_id: "second" }, "ignored");
  assert.equal(document.activeElement, copy);
  assert.equal(first, group.firstChild);
  assert.deepEqual(group.children.map(node => node.hidden), [false, true, false]);
  ui.inspection("acp", { code: "PRIVATE_CODE", request_id: "private\nvalue", correlation_id: "a".repeat(32),
    detail: "PRIVATE_DETAIL", token: "PRIVATE_TOKEN" }, "Check failed");
  const last = group.children.at(-1);
  assert.doesNotMatch(last.textContent, /private|诊断关联号|请求 ID|检查错误码/i);
  await last.querySelector(".sc-diag-copy").click();
  assert.deepEqual(navigator.clipboard.writeText.mock.calls[0].arguments, ["检查项 = ACP 程序\n状态 = 检查失败"]);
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
    const ui = createProviderConsole({ id: "test", driver, executable: driver }, controls);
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

test("the CLI details name the actual evidence and never treat the baseline or package as a verified image", async ctx => {
  const { versionResult } = await setup(ctx);
  const version = "0.171.0";
  const show = (local, product = "codex") => versionResult({ provider_id: "test", saved_revision: "a".repeat(64),
    checked_at: "2026-01-01T00:00:00Z", product, local, verified_version: version,
    compatibility: local.sha256 === "match" ? "verified" : "unknown",
    upstream: { state: "not_checked", checked_at: null }, update_available: null }).textContent;
  const verified = { state: "detected", version, sha256: "match" };
  const signed = show({ ...verified, verification: "windows_signature" });
  assert.match(signed, /原生程序校验通过.*Windows 发布者签名.*不验证登录、账号或模型权限/);
  assert.doesNotMatch(signed, /SHA-256|版本基准|重新选择/);
  const digest = show({ ...verified, verification: "known_sha256" });
  assert.match(digest, /原生程序校验通过.*已知 SHA-256/);
  assert.doesNotMatch(digest, /发布者签名/);
  for (const [local, message] of [
    [{ state: "detected", version, sha256: "not_applicable" }, /包声明版本（仅供参考）.*未核实原生程序/],
    [{ state: "unknown", sha256: "mismatch" }, /未能核实文件来源或 CLI 身份/],
    [{ state: "unknown", sha256: "unknown", verification: "read_failed" }, /无法读取程序文件/],
    [{ state: "unknown", sha256: "unknown" }, /未能核实程序或读取版本信息/],
    [{ state: "missing", sha256: "unknown" }, /未找到 Codex CLI/],
    [{ state: "unsafe", sha256: "unknown" }, /路径或文件未通过安全检查/],
  ]) {
    const result = show(local);
    assert.match(result, message);
    assert.match(result, /版本基准（仅供参考）0\.171\.0.*重选已校验的原生 CLI/);
    assert.doesNotMatch(result, /已验证|程序校验通过|本机版本|篡改|通过版本检查/);
  }
  assert.match(show({ state: "unsupported", sha256: "unsupported_platform" }), /系统或架构不支持/);
  assert.match(show({ state: "unknown", sha256: "mismatch" }, "kimi-code"), /Kimi Code 的已知 SHA-256/);
});

test("Windows official programs accept native executables and driver names but reject wrappers and unsafe paths", async ctx => {
  const { validProgram } = await setup(ctx);
  for (const path of ["C:\\tools\\codex.cmd", "C:\\tools\\codex.bat", "C:\\tools\\codex.ps1",
    "C:\\tools\\..\\codex.exe", "C:\\tools\\{file:codex}.exe"]) {
    assert.equal(validProgram("codex", path), false, path);
  }
  assert.ok(validProgram("antigravity", "C:\\Users\\ExampleUser\\AppData\\Local\\agy\\bin\\agy.exe"));
  for (const [driver, name] of [["antigravity", "agy"], ["codex", "codex"], ["claude", "claude"]]) {
    assert.ok(validProgram(driver, name), driver);
  }
});

test("six palettes define surfaces and panel and page changes have no slide delay", async () => {
  const tokens = await readFile(new URL("../src/tokens.css", import.meta.url), "utf8");
  const palettes = [...tokens.matchAll(/\[data-palette="([^"]+)"\]\s*\{([^}]*)\}/g)];
  assert.equal(new Set(palettes.map(([, name]) => name)).size, 6);
  for (const [, name, declarations] of palettes) assert.match(declarations, /--surface:\s*[^;]+/, name);
  const motion = await readFile(new URL("../src/motion.css", import.meta.url), "utf8");
  for (const [, properties] of motion.matchAll(/transition:\s*([^;]+)/g)) {
    assert.doesNotMatch(properties, /\b(?:all|transform|translate|left|right|inset)\b/);
  }
  assert.doesNotMatch(motion, /translate[XY]?\(/i);
});
