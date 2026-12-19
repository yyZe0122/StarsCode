import assert from "node:assert/strict";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { build } from "vite";

// Exercise the same entry points as the desktop UI without writing a bundle.
async function source(name) {
  const entry = fileURLToPath(new URL(`../src/${name}.ts`, import.meta.url));
  const bundle = await build({ root: fileURLToPath(new URL("..", import.meta.url)),
    configFile: false, envDir: false, publicDir: false, logLevel: "silent",
    build: { write: false, minify: false, lib: { entry, formats: ["es"] } } });
  const chunk = [bundle].flat()[0].output.find(item => item.type === "chunk" && item.isEntry);
  return import("data:text/javascript;base64," + Buffer.from(chunk.code).toString("base64"));
}

const { connectTaskSummary, hasTaskSummary } = await source("workflow-summary");
const { connectionTarget, commitConnection } = await source("workflow-connect");
const { checkEdge, uniqueNodes } = await source("workflow-edges");
const { allows } = (await source("session")).ThreadSession.prototype;
const port = (port_id = "task_summary", type_id = "task_summary", modality = "text") => ({ port_id, type_id, modality });
const revision = "a".repeat(64);
function graph(...planets) {
  const nodes = ["主 / 🪐", ...planets].map((node_id, i) => ({
    node_id, kind: i ? "planet" : "star", profile_ref: { scope: "global", profile_id: node_id, revision },
  }));
  return { schema_version: 1, workflow_id: "workflow", display_name: "Workflow", state: "active",
    nodes, edges: [], terminal_ids: [...planets],
    limits: { default_node_retries: 0, max_reworks_per_edge: 2, max_total_attempts: 64 } };
}

function edge(kind, from, to, edge_id = kind) {
  return { kind, from: from.node_id, to: to.node_id, edge_id };
}
function summary(from, to) {
  return { ...edge("artifact", from, to, "task_summary"), output_port: "task_summary", input_port: "task_summary" };
}

test("only missing rows are added, with the same exact ports and edges on repeat", () => {
  for (let present = 0; present < 16; present++) {
    const g = graph("__proto__");
    const [star, planet] = g.nodes;
    if (present & 1) star.outputs = [port()];
    if (present & 2) planet.inputs = [port()];
    if (present & 4) g.edges.push(edge("delegate", star, planet));
    if (present & 8) g.edges.push(summary(star, planet));
    const original = structuredClone(g);
    const existing = [...g.edges, ...star.outputs ?? [], ...planet.inputs ?? []];
    assert.equal(hasTaskSummary(g, star, planet), present === 15);
    const target = connectionTarget(g, star, planet);
    assert.deepEqual(g, original);
    if (present === 15) assert.equal(target.choices.length, 0);
    else {
      const undo = commitConnection(g, target.choices[0].delta);
      assert.ok(hasTaskSummary(g, star, planet));
      assert.ok(undo());
      assert.deepEqual(g, original);
    }
    connectTaskSummary(g, star, planet);
    connectTaskSummary(g, star, planet);
    assert.deepEqual(star.outputs, [port()]);
    assert.deepEqual(planet.inputs, [port()]);
    assert.equal(g.edges.length, 2);
    assert.deepEqual(g.edges.find(e => e.kind === "delegate"), edge("delegate", star, planet));
    assert.deepEqual(g.edges.find(e => e.kind === "artifact"), summary(star, planet));
    for (const item of existing) assert.ok([...g.edges, ...star.outputs, ...planet.inputs].includes(item));
  }
});

test("mixed media and unrelated text keep their meaning, undo keeps a reused output", () => {
  const g = graph("é", "e\u0301");
  const [star, first, second] = g.nodes;
  const media = port("clip", "original", "video");
  const text = port("brief", "task_summary");
  star.outputs = [media, text];
  first.inputs = [structuredClone(media), structuredClone(text)];
  g.edges.push(edge("delegate", star, first), ...[media, text].map(({ port_id }, i) => ({
    ...edge("artifact", star, first, i ? "task_summary" : "clip"), input_port: port_id, output_port: port_id,
  })));
  const original = structuredClone(g);
  assert.equal(hasTaskSummary(g, star, first), false);
  const undo = commitConnection(g, connectionTarget(g, star, first).choices[0].delta);
  assert.equal(g.edges.at(-1).edge_id, "task_summary-2");
  const shared = star.outputs[2];
  connectTaskSummary(g, star, second);
  assert.ok(undo());
  assert.equal(star.outputs[2], shared);
  assert.deepEqual(first, original.nodes[1]);
  assert.deepEqual(g.edges.slice(0, 3), original.edges);
  assert.deepEqual(g.terminal_ids, original.terminal_ids);
  assert.ok(hasTaskSummary(g, star, second));
  assert.equal(hasTaskSummary(g, star, first), false);
});

test("ambiguous rows, occupied inputs, incompatible roles and limits reject the entire edit", () => {
  for (const damage of [
    (_, s) => s.outputs = [port("task_summary", "other")],
    (_, s, p) => p.inputs = [port("task_summary", "task_summary", "image")],
    (_, s, p) => p.inputs = [port(), port()],
    (g, s, p) => g.nodes.push({ ...p }),
    (g, s, p) => g.edges.push(edge("delegate", s, p), edge("delegate", s, p, "other")),
    (g, s, p) => g.edges.push({ ...summary(s, p), output_port: "brief" }),
    (g, s, p) => g.edges.push(summary(s, p), { ...summary(s, p), edge_id: "other" }),
    (g, s, p, q) => g.edges.push(summary(q, p)),
    (g, s, p, q) => g.edges.push(summary(s, q)),
    (g, s, p) => g.edges.push(edge("precedes", p, s)),
    (g, s, p) => { for (let i = 0; i < 255; i++) g.edges.push(edge("precedes", s, p, String(i))); },
    g => g.display_name = "<".repeat(22000),
  ]) {
    const g = graph("设计", "开发");
    damage(g, ...g.nodes);
    const before = structuredClone(g);
    const [s, p] = g.nodes;
    assert.equal(hasTaskSummary(g, s, p), false);
    assert.ok(connectionTarget(g, s, p).conflict);
    assert.throws(() => connectTaskSummary(g, s, p));
    assert.deepEqual(g, before);
  }
  const g = graph("review");
  const [s, p] = g.nodes;
  p.inputs = [port()];
  const target = connectionTarget(g, s, p, node => node.kind === "planet" ? "unsupported" : undefined);
  assert.equal(target.conflict?.field, "profile_ref");
  assert.equal(g.edges.length, 0);
  assert.equal(s.outputs, undefined);
});

test("quick choices and the form reject occupied inputs, cycles and outgoing terminal dependencies", () => {
  const g = graph("a", "b", "c");
  const [s, a, b, c] = g.nodes;
  g.terminal_ids = ["c"];
  s.outputs = [port("v", "手册/一")];
  a.outputs = [port("v", "手册/一"), port("w", "手册/二")];
  b.inputs = structuredClone(a.outputs);
  g.edges.push({ ...edge("artifact", s, b), input_port: "v", output_port: "v" });
  const options = connectionTarget(g, a, b).choices;
  assert.equal(options.length, 2);
  assert.equal(options[1].delta.edges[0].input_port, "w");
  const occupied = { ...options[1].delta.edges[0], input_port: "v", output_port: "v" };
  assert.equal(checkEdge(g, uniqueNodes(g), occupied).field, "input_port");
  const undo = commitConnection(g, options[1].delta);
  g.edges.push(edge("precedes", b, c));
  const backwards = edge("precedes", c, a, "cycle");
  assert.equal(checkEdge(g, uniqueNodes(g), backwards).field, "from");
  assert.deepEqual(connectionTarget(g, c, s).choices, []);
  assert.deepEqual(connectionTarget(g, c, a).choices.map(item => item.delta.edges[0].kind), ["rework"]);
  assert.deepEqual(g.terminal_ids, ["c"]);
  g.terminal_ids = [];
  assert.equal(checkEdge(g, uniqueNodes(g), backwards).field, "to");
  const reverse = connectionTarget(g, c, a).choices;
  assert.deepEqual(reverse.map(item => item.delta.edges[0].kind), ["rework"]);
  assert.equal(reverse[0].delta.edges[0].max_reworks, 2);
  g.limits.max_reworks_per_edge = 1;
  assert.equal(connectionTarget(g, c, a).choices[0].delta.edges[0].max_reworks, 1);
  g.limits.max_reworks_per_edge = 2;
  commitConnection(g, reverse[0].delta);
  assert.equal(undo(), false);
  assert.deepEqual(connectionTarget(g, c, a).choices, []);
});

// Only the DOM pieces used by the editor. Keep event listeners (including
// their AbortSignals) real, but drive animation frames and geometry by hand.
class Element extends EventTarget {
  constructor(tag) { super(); this.tag = tag; }
  children = []; style = {}; dataset = {}; attrs = {}; className = ""; value = "";
  scrollTop = 0; scrollLeft = 0; selectedIndex = -1; hidden = false; disabled = false;
  get isConnected() { return this === document || !!this.parentElement?.isConnected; }
  get options() { return this.children; }
  get length() { return this.children.length; }
  set length(n) { this.children.length = n; }
  get textContent() { return this.text + this.children.map(n => n.textContent).join(""); }
  set textContent(value) { this.replaceChildren(); this.text = value; }
  text = "";
  classList = {
    contains: name => this.className.split(" ").includes(name),
    add: name => { if (!this.classList.contains(name)) this.className += " " + name; },
    remove: (...names) => { this.className = this.className.split(" ").filter(n => !names.includes(n)).join(" "); },
    toggle: (name, on) => on ? this.classList.add(name) : this.classList.remove(name),
  };
  setAttribute(key, value) { this.attrs[key] = value; if (key === "class") this.className = value; }
  removeAttribute(key) { delete this.attrs[key]; }
  setCustomValidity() {}
  show() { this.open = true; }
  close() { this.open = false; }
  focus() { document.activeElement = this; this.onfocus?.(); }
  click(detail = 0) { if (!this.disabled) this.onclick?.({ detail }); }
  matches(key) {
    if (key === ":disabled") return this.disabled;
    if (key === "[hidden]") return this.hidden;
    return key.startsWith(".") ? this.classList.contains(key.slice(1)) : this.tag === key;
  }
  contains(node) { return !!node && (node === this || this.contains(node.parentElement)); }
  closest(key) { return this.matches(key) ? this : this.parentElement?.closest(key); }
  querySelectorAll(key) {
    return this.children.flatMap(n => [...(n.matches(key) ? [n] : []), ...n.querySelectorAll(key)]);
  }
  querySelector(key) { return this.querySelectorAll(key)[0] ?? null; }
  remove() {
    if (this.parentElement) this.parentElement.children.splice(this.parentElement.children.indexOf(this), 1);
    this.parentElement = null;
  }
  add(node) { this.append(node); }
  append(...items) {
    for (const item of items) {
      const node = typeof item === "string" ? Object.assign(new Element("text"), { text: item }) : item;
      node.remove();
      node.parentElement = this;
      this.children.push(node);
    }
  }
  replaceChildren(...items) {
    for (const node of this.children) node.parentElement = null;
    this.children = [];
    this.text = "";
    this.append(...items);
  }
  scrollIntoView() {}
  getBoundingClientRect() { return this.rect; }
  setPointerCapture(id) { this.pointer = id; }
  hasPointerCapture(id) { return this.pointer === id; }
  releasePointerCapture() { this.pointer = undefined; }
}

function setup(ctx) {
  const frames = new Map(), calls = [];
  let next = 0;
  const globals = {
    window: Object.assign(new EventTarget(), { __STARSCODE_SYSTEM_LANGUAGE__: "en",
      __TAURI_INTERNALS__: { invoke(method) { calls.push(method); throw Error("Unexpected IPC"); } } }),
    document: Object.assign(new Element("document"), { createElement: tag => new Element(tag),
      createElementNS: (_, tag) => new Element(tag), elementFromPoint: () => document.hover }),
    Option: class extends Element { constructor(text, value) { super("option"); this.text = text; this.value = value; } },
    MutationObserver: class {
      constructor(callback) { this.callback = callback; }
      observe(node) { node.notify = this.callback; }
      disconnect() {}
    },
    requestAnimationFrame(fn) { frames.set(++next, fn); return next; },
    cancelAnimationFrame(id) { frames.delete(id); },
  };
  Object.assign(globalThis, globals);
  ctx.after(() => {
    for (const key of Object.keys(globals)) delete globalThis[key];
    assert.deepEqual(calls, []);
  });
  const ack = { major: 2, minor: 0, mode: "persistent", instance_id: "1".repeat(32), capabilities: ["core", "workflows"] };
  const session = { allows, workspace: "project", connection: { status: "connected", negotiated: ack } };
  return { session, ack, frames, paint() { for (const [id, fn] of frames) { frames.delete(id); fn(); } } };
}

const button = (root, label) => root.querySelectorAll("button").find(b => b.textContent === label);
function rightClick(card) {
  const event = new Event("contextmenu", { cancelable: true });
  card.oncontextmenu(Object.assign(event, { clientX: 100, clientY: 60 }));
  assert.ok(event.defaultPrevented);
}

async function editor(ctx, initial) {
  const env = setup(ctx);
  const { createWorkflowDraft } = await source("workflow-draft");
  const { createWorkflowGraphEditor } = await source("workflow-graph-editor");
  const draft = createWorkflowDraft("global", initial);
  const ui = createWorkflowGraphEditor(draft, env.session, () => true);
  const dialog = new Element("dialog");
  document.append(dialog);
  dialog.append(ui.fields);
  const viewport = ui.fields.querySelector(".workflow-canvas");
  const board = viewport.querySelector(".workflow-board");
  board.rect = { left: 20, top: 30 };
  return { ...env, ui, draft, dialog, viewport, board, cards: board.querySelectorAll(".workflow-card"),
    menu: ui.fields.querySelector(".workflow-connect-menu"), rubber: board.querySelector(".workflow-wire-preview") };
}

test("management mounts quick connect, merges only on the canvas and invalidates a late preflight", async ctx => {
  const { session, ack } = setup(ctx);
  const { openWorkflowManagement } = await source("workflow-management");
  const workflow = graph("one", "two");
  const [star, a, b] = workflow.nodes;
  workflow.edges.push(edge("delegate", star, a), edge("delegate", star, b, "second"));
  const before = structuredClone(workflow);
  const pending = Promise.withResolvers();
  let valid;
  openWorkflowManagement({ panel: document, workspace: session.workspace, scope: "global", session,
    action: "save", saved: { scope: "global", revision, workflow }, authorize: () => ({ ack, current: () => true }),
    async check(current) { valid = current; await pending.promise; },
  });
  const dialog = document.querySelector(".workflow-management");
  const [sourceCard, , second] = dialog.querySelectorAll(".workflow-card");
  const repair = dialog.querySelector(".workflow-summary-repair");
  const preflight = button(dialog, "Preflight");
  preflight.click();
  assert.ok(valid());
  second.click();
  assert.equal(repair.textContent, "Add task summary · Planet #3");
  repair.click();
  assert.equal(valid(), false);
  pending.resolve();
  await Promise.resolve();
  assert.equal(preflight.disabled, true);
  assert.equal(dialog.querySelector(".workflow-board").querySelectorAll("g").length, 2);
  const links = dialog.querySelector(".workflow-links");
  assert.match(links.textContent, /two\.task_summary/);
  assert.doesNotMatch(links.textContent, /one\.task_summary/);
  assert.equal(links.querySelectorAll("li").length, 3);
  assert.equal(dialog.querySelector(".workflow-port-groups").querySelector("input").value, "task_summary");
  button(dialog, "Undo connection").click();
  assert.equal(preflight.disabled, false);
  assert.equal(dialog.querySelector(".workflow-port-groups").querySelector("input"), null);
  rightClick(sourceCard);
  second.click(1);
  second.click(2);
  const pair = dialog.querySelectorAll("g").find(path => path.dataset.kind === "summary");
  assert.equal(pair.textContent, "Delegate · Task summary");
  button(dialog, "Save").click();
  assert.match(dialog.textContent, /Graph structure, human gates, limits, role assignments or models changed/);
  assert.equal(dialog.querySelectorAll(".workflow-edge").length, 3);
  assert.ok(button(dialog, "Confirm · Save"));
  assert.deepEqual(workflow, before);
});

for (const edit of ["human gate requirement", "explicit model"]) test(edit + " changes require confirmation before any IPC", async ctx => {
  const { session, ack } = setup(ctx);
  const { openWorkflowManagement } = await source("workflow-management");
  const workflow = graph("one");
  const [star, planet] = workflow.nodes;
  const gate = { node_id: "approval", kind: "human_gate", required: true };
  workflow.nodes.push(gate);
  workflow.edges.push(edge("delegate", star, planet), edge("precedes", planet, gate));
  workflow.terminal_ids = [gate.node_id];
  star.model = "provider/model";
  const before = structuredClone(workflow);
  openWorkflowManagement({ panel: document, workspace: session.workspace, scope: "global", session,
    action: "save", saved: { scope: "global", revision, workflow }, authorize: () => ({ ack, current: () => true }) });
  const dialog = document.querySelector(".workflow-management");
  await Promise.resolve();
  if (edit === "human gate requirement") {
    dialog.querySelectorAll(".workflow-card").at(-1).click();
    const field = dialog.querySelectorAll("label").find(label => label.textContent.startsWith("Stage requirement")).querySelector("select");
    field.value = "false";
    field.oninput();
  } else {
    button(dialog.querySelector(".workflow-model"), "Automatic").click();
  }
  button(dialog, "Save").click();
  assert.ok(button(dialog, "Confirm · Save"));
  assert.match(dialog.textContent, /Graph structure, human gates, limits, role assignments or models changed/);
  assert.deepEqual(workflow, before);
});

test("scroll, cancellation, keyboard selection and stale frames do not move or misconnect cards", async ctx => {
  const { ui, draft, dialog, cards: [star, planet], paint, frames, viewport, board, rubber } = await editor(ctx, graph("行星"));
  rightClick(star);
  assert.ok(planet.classList.contains("link-target"));
  viewport.dispatchEvent(Object.assign(new Event("pointermove"), { clientX: 200, clientY: 160 }));
  paint();
  assert.match(rubber.attrs.d, / C .* 180 130$/);
  board.rect = { left: -50, top: -60 };
  document.hover = planet.children[0];
  window.dispatchEvent(new Event("scroll"));
  paint();
  assert.match(rubber.attrs.d, / C .* 250 220$/);
  assert.ok(planet.classList.contains("link-hover"));
  ui.fields.onkeydown({ key: "Escape", target: star, preventDefault() {}, stopPropagation() {} });
  assert.equal(rubber.attrs.d, undefined);
  assert.equal(document.activeElement, star);
  rightClick(star);
  const stale = frames.values().next().value;
  const cancel = new Event("cancel", { cancelable: true });
  dialog.dispatchEvent(cancel);
  assert.ok(cancel.defaultPrevented);
  assert.equal(draft.generation(), 0);
  star.onkeydown({ key: "F10", shiftKey: true, preventDefault() {} });
  stale();
  planet.focus();
  planet.onkeydown({ key: "ArrowRight", preventDefault() {} });
  paint();
  assert.ok(planet.classList.contains("link-hover"));
  planet.click();
  assert.equal(draft.generation(), 1);
  const saved = ui.read();
  assert.ok(hasTaskSummary(saved, ...saved.nodes));
  assert.deepEqual(saved.terminal_ids, ["行星"]);
  assert.equal(saved.nodes[1].layout, undefined);
  assert.equal(rubber.attrs.d, undefined);
  rightClick(star);
  assert.equal(planet.classList.contains("link-target"), false);
  planet.click();
  assert.equal(draft.generation(), 1);
  button(ui.fields, "Undo connection").click();
  assert.equal(draft.dirty(), false);
});

test("a conflicting source stays unchanged and is located even when another node is selected", async ctx => {
  const g = graph("target");
  g.nodes[0].node_id = "";
  const { ui, draft, cards: [star, planet] } = await editor(ctx, g);
  planet.click();
  rightClick(star);
  assert.equal(planet.classList.contains("link-target"), false);
  planet.click();
  assert.equal(document.activeElement.value, "");
  assert.equal(document.activeElement, ui.fields.querySelector(".workflow-edit-properties").querySelector("input"));
  assert.deepEqual(draft.graph, g);
  assert.equal(draft.generation(), 0);
});

test("drag uses the scroll delta, Esc cancels a drag, and the edge form keeps its own selection", async ctx => {
  const { ui, draft, cards: [star, planet], viewport, paint } = await editor(ctx, graph("one"));
  const down = { button: 0, isPrimary: true, pointerId: 2, clientX: 10, clientY: 10 };
  const move = { ...down, clientX: 20, clientY: 30 };
  star.onpointerdown(down);
  star.onpointermove(move);
  paint();
  rightClick(star);
  assert.equal(viewport.classList.contains("connecting"), false);
  star.onkeydown({ key: "Escape", preventDefault() {} });
  assert.equal(draft.generation(), 0);
  star.onpointerdown(down);
  viewport.scrollLeft = 30;
  star.onpointerup(move);
  star.click(1);
  assert.deepEqual(draft.graph.nodes[0].layout, { x: 40, y: 20 });
  star.onkeydown({ key: "ArrowUp", shiftKey: true, preventDefault() {} });
  assert.deepEqual(draft.graph.nodes[0].layout, { x: 40, y: 19 });
  button(ui.fields, "Add edge").click();
  rightClick(star);
  assert.equal(viewport.classList.contains("connecting"), false);
  star.click();
  planet.click();
  assert.equal(draft.graph.edges.length, 0);
  button(ui.fields, "Confirm addition").click();
  assert.deepEqual(draft.graph.edges.map(e => e.kind), ["delegate"]);
});

test("narrow relationship menu requires a concrete port and drops stale choices after edits or a grant change", async ctx => {
  const g = graph("a", "b");
  g.terminal_ids = ["b"];
  g.nodes[1].outputs = [port("out", "note")];
  g.nodes[2].inputs = [port("<b>", "note"), port("日/🪐", "note")];
  const { ui, draft, cards: [, a, b], menu, paint } = await editor(ctx, g);
  menu.parentElement.rect = { left: 0, top: 0, width: 220, height: 160 };
  b.rect = { left: 190, top: 100, bottom: 150 };
  menu.offsetWidth = 212;
  menu.offsetHeight = 140;
  function choose() {
    rightClick(a);
    b.click(1);
    paint();
    assert.equal(menu.style.left, "4px");
    assert.equal(menu.style.top, "4px");
    assert.equal(document.activeElement, button(menu, "Prerequisite"));
    button(menu, "Artifact · Choose ports…").click();
    assert.equal(draft.graph.edges.length, 0);
    return menu.querySelectorAll("button")[1];
  }
  const expired = choose();
  draft.changed();
  assert.equal(menu.hidden, true);
  const revoked = choose();
  ui.fields.notify([{ oldValue: null }, { oldValue: "" }]);
  assert.equal(menu.hidden, true);
  const live = choose();
  expired.click();
  revoked.click();
  assert.equal(draft.graph.edges.length, 0);
  live.click();
  assert.deepEqual(draft.graph.edges, [{ kind: "artifact", from: "a", to: "b", edge_id: "edge",
    input_port: "日/🪐", output_port: "out" }]);
  assert.deepEqual(draft.graph.terminal_ids, ["b"]);
});
