import assert from "node:assert/strict";
import { test } from "node:test";
import { source, starsDOM, StarsElement } from "./test-bundle.mjs";

const extras = [
  'export { iconButton, iconReason, installIconHints } from "./star-icons";',
  'export { MarkdownReply } from "./markdown";',
  'export { ToolActivity } from "./tool-activity";',
  'export { MediaViewer } from "./media-view";',
  'export { createMediaPicker } from "./media-input";',
  'export { createWorkspaceDiff, previewContent } from "./workspace-diff";',
  'export { failureCapsule } from "./failure";',
  'export { catalogRow } from "./official-list";',
].join("\n");

function event(target, key, options = {}) {
  return { target, key, detail: 0, preventDefault() { this.defaultPrevented = true; },
    stopPropagation() { this.stopped = true; }, ...options };
}

async function setup(ctx) {
  starsDOM();
  const writes = [];
  const clipboard = Object.getOwnPropertyDescriptor(navigator, "clipboard");
  Object.defineProperty(navigator, "clipboard", { configurable: true, value: { async writeText(text) { writes.push(text); } } });
  ctx.after(() => {
    if (clipboard) Object.defineProperty(navigator, "clipboard", clipboard);
    else delete navigator.clipboard;
  });
  globalThis.Node = StarsElement;
  globalThis.Text = class {};
  globalThis.MouseEvent = class extends Event {
    constructor(x = 10, y = 20) { super("contextmenu", { cancelable: true }); this.button = 2; this.clientX = x; this.clientY = y; }
  };
  globalThis.window = Object.assign(new EventTarget(), {
    __STARSCODE_SYSTEM_LANGUAGE__: "en", getSelection() {}, setTimeout() {},
  });
  const ui = await source("context-menu", extras);
  const menu = () => document.body.querySelector(".context-menu");
  function open(row, x, y) {
    const press = new MouseEvent(x, y);
    row.dispatchEvent(press);
    assert.ok(press.defaultPrevented && menu().open);
    return menu().querySelectorAll("button");
  }
  return { ...ui, open, menu, writes };
}

test("icon menus keep readable names and reject disabled, repeated and detached actions", async ctx => {
  const ui = await setup(ctx);
  const row = new StarsElement("div");
  const refresh = ui.iconButton(new StarsElement("button"), "refresh", "Refresh");
  row.append(refresh);
  document.body.append(row);
  let calls = 0;
  refresh.onclick = () => ++calls;
  ui.bindContextMenu(row, () => ({ items: [ui.controlItem(refresh)] }));
  refresh.ariaDisabled = "true";
  ui.iconReason(refresh, "Reading…");
  const [disabled] = ui.open(row);
  assert.equal(refresh.textContent, "");
  assert.equal(refresh.title, "Refresh · Reading…");
  assert.equal(disabled.textContent, "Refresh");
  assert.ok(disabled.disabled);
  assert.equal(disabled.getAttribute("aria-description"), "Reading…");
  ui.closeContextMenu();
  refresh.ariaDisabled = "false";
  ui.iconReason(refresh, "");
  assert.equal(refresh.title, "Refresh");
  assert.ok(!refresh.hasAttribute("aria-description"));
  const badge = new StarsElement("span");
  badge.textContent = "2";
  refresh.append(badge);
  const [enabled] = ui.open(row);
  assert.equal(enabled.textContent, "Refresh");
  enabled.onclick(event(enabled, "", { detail: 2 }));
  assert.equal(calls, 0);
  enabled.click();
  enabled.click();
  assert.equal(calls, 1);
  const [busy] = ui.open(row);
  refresh.ariaDisabled = "true";
  busy.click();
  refresh.ariaDisabled = "false";
  const [stale] = ui.open(row);
  refresh.remove();
  stale.click();
  assert.equal(calls, 1);
});

test("keyboard icon hints stay within the active layer at 800 × 560 and never take focus", async ctx => {
  const ui = await setup(ctx);
  globalThis.innerWidth = 800;
  globalThis.innerHeight = 560;
  const dialog = new StarsElement("dialog"), panel = new StarsElement("section");
  const close = ui.iconButton(new StarsElement("button"), "close", "关闭");
  panel.append(close);
  dialog.append(panel);
  document.body.append(dialog);
  dialog.showModal();
  panel.popover = "auto";
  panel.showPopover();
  const listeners = {};
  document.addEventListener = (key, fn) => { listeners[key] = fn; };
  let keyboard = false;
  close.matches = key => key.includes(":focus-visible") ? keyboard : StarsElement.prototype.matches.call(close, key);
  close.getBoundingClientRect = () => ({ left: 761, top: 526, right: 793, bottom: 558, width: 32, height: 32 });
  ui.installIconHints();
  close.focus();
  listeners.focusin(event(close));
  assert.ok(!document.body.querySelector(".icon-hint"));
  keyboard = true;
  listeners.focusin(event(close));
  const hint = panel.querySelector(".icon-hint");
  assert.equal(hint.textContent, "关闭");
  assert.equal(hint.getAttribute("aria-hidden"), "true");
  assert.equal(hint.style.left, "692px");
  assert.equal(hint.style.top, "480px");
  assert.ok(document.activeElement === close);
  ui.iconReason(close, "正在处理");
  window.dispatchEvent(new Event("resize"));
  assert.equal(hint.textContent, "关闭 · 正在处理");
  const esc = event(close, "Escape");
  listeners.keydown(esc);
  assert.ok(!esc.defaultPrevented && !hint.isConnected && panel.open);
  listeners.focusin(event(close));
  listeners.pointerdown(event(close));
  assert.ok(!hint.isConnected && document.activeElement === close);
});

test("marked buttons and summaries mirror changing native titles without duplicating a pointer hint or consuming a click", async ctx => {
  const ui = await setup(ctx);
  const listeners = {};
  document.addEventListener = (key, fn) => { listeners[key] = fn; };
  let changed;
  const original = globalThis.MutationObserver;
  globalThis.MutationObserver = class {
    constructor(callback) { this.callback = callback; }
    observe(target, options) {
      assert.ok(options.attributeFilter.includes("title"));
      changed = this.callback;
    }
    disconnect() { changed = undefined; }
  };
  ctx.after(() => { globalThis.MutationObserver = original; });
  ui.installIconHints();
  const hint = () => document.body.querySelector(".icon-hint");
  for (const tag of ["button", "summary"]) {
    const control = new StarsElement(tag);
    control.matches = key => key === ":focus-visible" || key === "[title]" && !!control.title
      || StarsElement.prototype.matches.call(control, key);
    control.title = "Details";
    document.body.append(control);
    control.focus();
    listeners.focusin(event(control));
    assert.ok(!hint());
    control.dataset.visualHint = "";
    control.title = "";
    control.setAttribute("aria-description", "Exact");
    listeners.focusin(event(control));
    assert.ok(!hint());
    control.title = "Remaining 74%\n<updated>";
    changed();
    assert.equal(hint().textContent, control.title);
    assert.equal(hint().getAttribute("aria-hidden"), "true");
    assert.ok(!control.hasAttribute("aria-describedby"));
    assert.equal(control.getAttribute("aria-description"), "Exact");
    control.title = "";
    changed();
    assert.ok(!hint());
    control.title = "Remaining 0%";
    changed();
    assert.equal(hint().textContent, control.title);
    const move = event(control);
    listeners.pointermove(move);
    assert.ok(!hint() && !move.defaultPrevented && !move.stopped);
    assert.equal(control.title, "Remaining 0%");
    let clicks = 0;
    control.onclick = () => ++clicks;
    listeners.pointerdown(event(control));
    control.click();
    assert.equal(clicks, 1);
    listeners.focusin(event(control));
    assert.ok(hint());
    const open = event(control, tag === "summary" ? " " : "Enter");
    listeners.keydown(open);
    assert.ok(!hint() && !open.defaultPrevented && !open.stopped);
    listeners.focusin(event(control));
    listeners.focusout(event(control));
    assert.ok(!hint() && !changed);
  }
});

test("blank space, editors, selection hits and application shortcuts have distinct routes", async ctx => {
  const ui = await setup(ctx);
  const listeners = {};
  const listen = (type, callback, capture) => { listeners[type + (capture ? "Capture" : "")] = callback; };
  window.addEventListener = document.addEventListener = listen;
  ui.installDesktopMenus();
  const input = new StarsElement("input"), blank = new StarsElement("div");
  input.type = "password";
  const route = target => {
    const press = event(target);
    listeners.contextmenuCapture(press);
    if (!press.stopped) listeners.contextmenu(press);
    return press;
  };
  assert.ok(route(blank).defaultPrevented);
  for (const target of [input, new StarsElement("textarea")]) {
    assert.ok(route(target).stopped);
    assert.ok(!route(target).defaultPrevented);
  }
  const hit = new StarsElement("code");
  window.getSelection = () => ({ rangeCount: 1, getRangeAt: () => ({
    intersectsNode: node => node === hit, toString: () => "text\ncode",
    getClientRects: () => [{ left: 0, right: 20, top: 16, bottom: 24 }],
  }) });
  ui.bindContextMenu(hit, () => ({ items: [{ label: "copy", run: assert.fail }] }));
  document.body.append(hit);
  assert.ok(hit.dispatchEvent(new MouseEvent(10, 18)));
  assert.ok(!hit.dispatchEvent(new MouseEvent(40, 18)));
  const other = new StarsElement("button");
  document.body.append(other);
  ui.bindContextMenu(other, () => ({ items: [ui.copyItem("Other", "B")] }));
  ui.open(other, 10, 18)[0].click();
  assert.deepEqual(ui.writes, ["B"]);
  assert.ok(route(blank).defaultPrevented);
  function key(target, key, options = {}) {
    const press = event(target, key, options);
    listeners.keydownCapture(press);
    listeners.keydown?.(press);
    return !!press.defaultPrevented;
  }
  for (const target of [blank, input]) {
    for (const keyName of ["F5", "F12", "BrowserBack"]) assert.ok(key(target, keyName));
    for (const keyName of ["p", "o", "s", "r"]) assert.ok(key(target, keyName, { ctrlKey: true }));
    for (const keyName of ["R", "I", "J", "C"]) assert.ok(key(target, keyName, { ctrlKey: true, shiftKey: true }));
    for (const keyName of ["ArrowLeft", "ArrowRight"]) assert.ok(key(target, keyName, { altKey: true }));
    for (const keyName of ["a", "c", "x", "v", "y", "z", "k", "f", "+", "-", "0"]) assert.ok(!key(target, keyName, { ctrlKey: true }));
    assert.ok(!key(target, "F4", { altKey: true }));
    assert.ok(!key(target, "s", { ctrlKey: true, isComposing: true }));
    assert.ok(!key(target, "s", { ctrlKey: true, keyCode: 229 }));
    assert.ok(key(target, "s", { ctrlKey: true, repeat: true }));
  }
});

test("a nested menu stays with its owner, clamps, restores focus and rejects stale actions", async ctx => {
  const ui = await setup(ctx);
  const dialog = new StarsElement("dialog"), panel = new StarsElement("section"), row = new StarsElement("button");
  document.body.append(dialog);
  dialog.append(panel);
  panel.append(row);
  dialog.showModal();
  panel.popover = "auto";
  panel.showPopover();
  globalThis.innerWidth = 800;
  globalThis.innerHeight = 560;
  let version = 1, calls = 0;
  ui.bindContextMenu(row, () => {
    const original = version;
    return { current: () => original === version, items: [
      { label: "First", run: assert.fail }, { label: "Disabled", disabled: "wait", run: assert.fail },
      { label: "Last", run: () => calls++ },
    ] };
  });
  const [first, , last] = ui.open(row, 799, 559);
  assert.equal(ui.menu().parentElement, panel);
  assert.ok(ui.contextMenuInside(dialog));
  assert.equal(ui.menu().style.left, "692px");
  assert.equal(ui.menu().style.top, "512px");
  const key = (name, options) => ui.menu().onkeydown(event(document.activeElement, name, options));
  key("ArrowUp");
  assert.equal(document.activeElement, last);
  key("Home");
  assert.equal(document.activeElement, first);
  key("End");
  key("Enter", { isComposing: true });
  key(" ", { keyCode: 229 });
  key("Enter", { repeat: true });
  assert.equal(calls, 0);
  key("Escape");
  assert.ok(panel.open && dialog.open && !ui.menu().open);
  assert.equal(document.activeElement, row);
  row.dispatchEvent(Object.assign(new Event("keydown", { cancelable: true }), { key: "ContextMenu" }));
  key("ArrowDown");
  key(" ");
  assert.equal(calls, 1);
  row.dispatchEvent(Object.assign(new Event("keydown", { cancelable: true }), { key: "F10", shiftKey: true }));
  version++;
  key("End");
  key("Enter");
  assert.equal(calls, 1);
  assert.ok(!ui.menu().open);
  ui.open(row);
  document.dispatchEvent(Object.defineProperty(new Event("scroll"), "target", { value: dialog }));
  assert.ok(!ui.menu().open);
  const [old] = ui.open(row);
  const removed = ui.menu();
  dialog.remove();
  removed.open = false;
  ui.closeContextMenu();
  assert.ok(!ui.contextMenuInside(panel));
  assert.equal(removed.childElementCount, 0);
  old.click();
  assert.equal(calls, 1);
});

test("a menu description stays outside the action order and retires when only the row title changes", async ctx => {
  const ui = await setup(ctx);
  const row = new StarsElement("button"), more = ui.menuButton("More");
  document.body.append(row, more);
  row.title = "Review\nalpha/model";
  let changed;
  const original = globalThis.MutationObserver;
  globalThis.MutationObserver = class {
    constructor(callback) { this.callback = callback; }
    observe(target, options) {
      if (target === row && options.attributeFilter.includes("title")) changed = this.callback;
    }
    disconnect() {}
  };
  ctx.after(() => { globalThis.MutationObserver = original; });
  const run = ctx.mock.fn();
  ui.bindContextMenu(row, () => ({ titleFrom: row, items: [{ label: "Open", run }] }), more);
  more.click();
  const menu = ui.menu();
  assert.equal(menu.getAttribute("aria-describedby"), menu.querySelector(".context-description").id);
  const stale = document.activeElement;
  row.title = "Review\nbeta/model";
  changed();
  assert.ok(!menu.open && !menu.textContent && !menu.hasAttribute("aria-describedby"));
  stale.click();
  assert.equal(run.mock.callCount(), 0);
  more.click();
  assert.equal(menu.querySelector(".context-description").textContent, row.title);
  menu.onkeydown(event(document.activeElement, "Enter"));
  assert.equal(run.mock.callCount(), 1);
  assert.equal(document.activeElement, more);
});

test("diff actions stay with the repository, staging group and opaque entry", async ctx => {
  const ui = await setup(ctx);
  const get = document.getElementById;
  const view = get("diff-view"), list = get("diff-list");
  view.hidden = false;
  document.body.append(view);
  view.append(new StarsElement("p"), list, get("diff-refresh"), get("diff-status"), get("chat-diff-selection"));
  document.createDocumentFragment = () => new StarsElement("fragment");
  const matches = StarsElement.prototype.matches;
  ctx.mock.method(StarsElement.prototype, "matches", function(key) {
    return key === "button[data-entry]" ? this.tag === "button" && !!this.dataset.entry : matches.call(this, key);
  });
  document.createElement = tag => {
    const node = new StarsElement(tag);
    node.style.setProperty = () => {};
    return node;
  };
  const path = "src/main.ts", patch = "@@ -1 +1 @@\n-old\n+new\n";
  const staged = "a".repeat(64), unstaged = "b".repeat(64);
  const requests = [];
  window.__TAURI_INTERNALS__ = { async invoke(method, args) {
    const params = JSON.parse(args.__TAURI_TO_IPC_KEY__().params);
    requests.push([method, params.workspace, params.entry_id]);
    return { staged: [{ path, status: "M", entry_id: staged }], unstaged: [{ path, status: "M", entry_id: unstaged }],
      untracked: ["extra"], preview: params.entry_id && { kind: "text", entry_id: params.entry_id, text: patch } };
  } };
  const negotiated = { major: 2, minor: 0, mode: "persistent", instance_id: "1".repeat(32), capabilities: ["core", "inspection"] };
  const diff = ui.createWorkspaceDiff({ connection: { status: "connected", negotiated }, workspace: "root", allows: () => true });
  const tick = () => new Promise(resolve => setImmediate(resolve));
  diff.open("root");
  await tick();
  const [stale] = ui.open(list.querySelector("button").parentElement);
  diff.open("child");
  await tick();
  stale.click();
  const statusOnly = ui.open(list.querySelectorAll("li").at(-1));
  assert.deepEqual(statusOnly.map(b => b.textContent), ["Copy path"]);
  statusOnly[0].click();
  ui.open(list.querySelectorAll("button")[1].parentElement)[0].click();
  await tick();
  assert.deepEqual(requests, [["workspace_diff", "root", undefined], ["workspace_diff", "child", undefined],
    ["workspace_diff", "child", unstaged]]);
  ui.open(view.querySelector("pre"))[0].click();
  assert.deepEqual(ui.writes, ["extra", patch]);
  const unavailable = ui.previewContent({ kind: "binary" }, new StarsElement("div"), path, () => true);
  view.append(unavailable);
  assert.deepEqual(ui.open(unavailable).map(b => b.textContent), ["Copy path"]);
});

test("copy only uses rendered code, inert addresses, visible results and receipt fields", async ctx => {
  const ui = await setup(ctx);
  const reply = new ui.MarkdownReply();
  document.body.append(reply.body);
  reply.append("1", "[label](https://example.test/) [safe](hidden:secret)\n~~~ts\nlet x = 1;\n");
  ui.open(reply.body.querySelector(".md-address"))[0].click();
  ui.open(reply.body.querySelectorAll(".md-reference")[1])[0].click();
  const [copy] = ui.open(reply.body.querySelector("pre"));
  reply.append("2", "let y = 2;\n~~~\n");
  assert.ok(ui.contextMenuInside(reply.body));
  copy.click();
  const tools = new ui.ToolActivity();
  tools.fold.open = true;
  document.body.append(tools.fold);
  const call = tools.append({ seq: "1", type: "tool_start", tool: "run", text: "hidden command" });
  const result = tools.append({ seq: "2", type: "tool_end", tool: "run", text: "visible output" });
  ui.open(result)[0].click();
  assert.ok(!call.querySelector("pre"));
  const question = new ui.ToolActivity().append({ seq: "3", type: "tool_end", tool: "ask_user", text: "private answer" });
  assert.ok(!question.querySelector("pre"));
  const block = ui.failureCapsule({ category: "unclassified", code: "http_unknown", source: "http", stage: "response",
    retryable: false, http_status: 429, detail: "raw exception", token: "hidden credential" });
  document.body.append(block);
  ui.open(block).find(item => item.textContent === "Copy summary").click();
  assert.deepEqual(ui.writes.slice(0, 4), ["https://example.test/", "safe", "let x = 1;\n", "visible output"]);
  assert.match(ui.writes[4], /429/);
  assert.doesNotMatch(ui.writes.join("\n"), /hidden|private|raw exception/);
});

test("tool menus locate warnings and retire a result copy when its parent collapses", async ctx => {
  const ui = await setup(ctx);
  globalThis.innerWidth = 800;
  globalThis.innerHeight = 560;
  const parent = new StarsElement("details");
  parent.open = true;
  document.body.append(parent);
  for (const [text, label, action] of [
    ["failed", "Go to the first failed tool result", ".tool-failures"],
    ["outcome_unknown", "Locate record · Result unknown", ".tool-issue"],
  ]) {
    const group = new ui.ToolActivity();
    parent.append(group.fold);
    const result = group.append({ seq: "2", run_id: "turn", type: "tool_end", tool: "shell", text });
    const locate = group.fold.querySelector(action);
    locate.click = () => locate.onclick(event(locate));
    const menu = ui.open(group.fold, 799, 559);
    assert.deepEqual(menu.map(button => button.textContent), ["Expand details", label]);
    assert.equal(ui.menu().style.left, "692px");
    assert.equal(ui.menu().style.top, "512px");
    ui.menu().onkeydown(event(menu[0], "ArrowDown"));
    assert.equal(document.activeElement, menu[1]);
    ui.menu().onkeydown(event(menu[1], "Enter"));
    assert.ok(group.fold.open);
    assert.equal(document.activeElement, result);
    const [copy] = ui.open(result);
    parent.open = false;
    copy.click();
    assert.deepEqual(ui.writes, []);
    parent.open = true;
  }
});

test("model actions use the visible catalog entry and recheck a disabled or replaced control", async ctx => {
  const ui = await setup(ctx);
  const toggle = new StarsElement("input");
  toggle.type = "checkbox";
  let chosen = 0, shown = 0;
  const main = ui.iconButton(new StarsElement("button"), "star", "Set as default main model · provider/model");
  main.onclick = () => chosen++;
  main.matches = key => key === "button:not([hidden])" ? !main.hidden : StarsElement.prototype.matches.call(main, key);
  const row = ui.catalogRow({ id: "model" }, toggle, "local", "", "saved", "provider/model", [main]);
  const effort = new StarsElement("select");
  effort.showPicker = () => shown++;
  row.querySelector(".catalog-effort").replaceWith(effort);
  document.body.append(row);
  ui.open(row)[0].click();
  assert.deepEqual(ui.writes, ["provider/model"]);
  main.hidden = true;
  assert.deepEqual(ui.open(row).map(item => item.textContent), ["Copy model reference", "Choose reasoning effort"]);
  main.hidden = false;
  const [, choose] = ui.open(row);
  assert.equal(choose.textContent, main.getAttribute("aria-label"));
  main.disabled = true;
  choose.click();
  assert.equal(chosen, 0);
  main.disabled = false;
  ui.open(row)[1].click();
  assert.equal(chosen, 1);
  ui.open(row)[2].onclick({ detail: 1, isTrusted: true });
  assert.equal(shown, 1);
  const stale = ui.open(row)[2];
  effort.replaceWith(new StarsElement("select"));
  stale.onclick({ detail: 1, isTrusted: true });
  assert.equal(shown, 1);
});

test("reordering retires draft operations and generated WebP export requires a trusted action and confirmation", async ctx => {
  const ui = await setup(ctx);
  const ack = { major: 2, minor: 0, mode: "persistent", instance_id: "instance", capabilities: ["core", "media"] };
  const changes = [];
  const picker = ui.createMediaPicker(() => ({ ack, current: () => true, unchanged: () => true }),
    items => changes.push(items), new StarsElement("div"), () => {});
  const [a, b] = ["a", "b"].map(name => ({ file: { name, size: 1, type: "image/png" }, instance: ack.instance_id }));
  document.body.append(picker.row);
  picker.render([a, b], ack, false, "image");
  const row = picker.row.querySelector(".image-file");
  const remove = ui.open(row).find(button => button.textContent === "Remove attachment");
  picker.render([b, a], ack, false, "image");
  remove.click();
  assert.deepEqual(changes, []);
  ui.open(row).find(button => button.textContent === "Move left").click();
  assert.deepEqual(changes, [[a, b]]);
  const session = { workspace: "project", connection: { status: "connected", negotiated: ack },
    generation: 1, selectedTree: "tree", isRemoved: () => false, subscribed: true };
  const viewer = new ui.MediaViewer(session);
  function media(mime, generated) {
    const row = viewer.row({ mime, tree_id: "tree", bytes: 1, sha256: "hash" }, "example", generated, ack);
    document.body.append(row);
    return ui.open(row);
  }
  assert.equal(media("image/webp", false).length, 1);
  assert.equal(media("image/png", true).length, 1);
  ack.mode = "ephemeral";
  assert.equal(media("image/webp", true).length, 1);
  ack.mode = "persistent";
  media("image/webp", true)[1].click();
  assert.equal(document.body.querySelector("dialog"), undefined);
  const stale = media("image/webp", true)[1];
  session.generation++;
  stale.onclick({ detail: 1, isTrusted: true });
  assert.equal(document.body.querySelector("dialog"), undefined);
  media("image/webp", true);
  ui.menu().onkeydown(event(document.activeElement, "End"));
  ui.menu().onkeydown(event(document.activeElement, "Enter", { isTrusted: true }));
  const dialog = document.body.querySelector("dialog");
  assert.ok(dialog.open);
  const confirm = dialog.querySelector(".primary");
  await confirm.onclick({ detail: 1, isTrusted: false });
  assert.ok(dialog.open && viewer.records.hidden);
});
