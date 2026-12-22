import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { build } from "vite";

const root = fileURLToPath(new URL("..", import.meta.url));
const defaults = { root, configFile: false, envDir: false, publicDir: false, logLevel: "silent" };
const bundles = new Map();
let instance = 0;

async function compile(entry, extraExports, stubs) {
  const result = await build({ ...defaults,
    plugins: [{ name: "test-entry",
      load(id) { return stubs[id.match(/\/([^/]+)\.ts$/)?.[1]]; },
      transform(code, id) {
        if (extraExports && id === entry.replaceAll("\\", "/")) return code + "\n" + extraExports;
      },
    }],
    build: { write: false, minify: false, lib: { entry, formats: ["es"] },
      rolldownOptions: { output: { codeSplitting: false } } },
  });
  const chunk = [result].flat()[0].output.find(item => item.type === "chunk" && item.isEntry);
  return "data:text/javascript;base64," + Buffer.from(chunk.code).toString("base64");
}

// Cache the compilation promise per worker, never the evaluated module or its DOM references.
export async function source(name, extraExports = "", stubs = {}) {
  const entry = fileURLToPath(new URL("../src/" + name + ".ts", import.meta.url));
  const key = JSON.stringify([entry, extraExports, stubs]);
  if (!bundles.has(key)) bundles.set(key, compile(entry, extraExports, stubs));
  return import(await bundles.get(key) + "#" + ++instance);
}

// Inspect the actual HTML entry and its assets without library mode, test exports or stubs.
export async function productionOutput() {
  const result = await build({ ...defaults, base: "./", build: { write: false } });
  return [result].flat()[0].output;
}

// Read only opening tags with IDs. Attribute order and line breaks are immaterial.
const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
export const markup = new Map();
for (const match of html.matchAll(/<([\w-]+)\b([^>]*)>/g)) {
  const attrs = Object.fromEntries(Array.from(match[2].matchAll(/([\w-]+)(?:="([^"]*)")?/g),
    ([, name, value]) => [name, value ?? ""]));
  if (attrs.id) markup.set(attrs.id, { tag: match[1], attrs, index: match.index });
}

// Shared DOM surface for the Stars directory, editor, launch form and action menus.
export class StarsElement extends EventTarget {
  constructor(tag) { super(); this.tag = tag; }
  children = []; className = ""; dataset = {}; style = {}; attrs = {}; text = "";
  get value() { return this.currentValue ?? ""; }
  set value(value) {
    value = String(value);
    this.currentValue = this.tag === "select" && this.querySelector("optgroup")
      && !this.querySelectorAll("option").some(option => option.value === value) ? "" : value;
  }
  get valueAsNumber() { return this.value === "" ? NaN : Number(this.value); }
  get tagName() { return this.tag.toUpperCase(); }
  get selectedIndex() { return this.children.findIndex(option => option.value === this.value); }
  set selectedIndex(i) { this.value = this.children[i]?.value ?? ""; }
  get isConnected() { return this === document.body || !!this.parentElement?.isConnected; }
  get childElementCount() { return this.children.length; }
  get firstElementChild() { return this.children[0]; }
  scrollTop = 0; scrollLeft = 0; hidden = false; disabled = false;
  get options() { return this.children; }
  get length() { return this.children.length; }
  set length(n) { this.children.length = n; }
  get textContent() { return this.text + this.children.map(n => n.textContent).join(""); }
  set textContent(text) { this.replaceChildren(); this.text = text; }
  classList = {
    contains: key => this.className.split(" ").includes(key),
    add: (...keys) => { this.className = [...new Set([...this.className.split(" "), ...keys])].filter(Boolean).join(" "); },
    remove: (...keys) => { this.className = this.className.split(" ").filter(item => !keys.includes(item)).join(" "); },
    toggle: (key, on = !this.classList.contains(key)) => {
      if (on) this.classList.add(key);
      else this.classList.remove(key);
      return on;
    },
  };
  setAttribute(key, value) { this.attrs[key] = value; if (key === "class") this.className = value; }
  hasAttribute(key) { return key in this.attrs; }
  getClientRects() { return this.closest("[hidden]") ? [] : [this.getBoundingClientRect()]; }
  getBoundingClientRect() { return { left: 0, right: 100, top: 0, bottom: 40, width: 100, height: 40 }; }
  select() {}
  showPopover() { this.open = true; this.onbeforetoggle?.({ newState: "open" }); }
  hidePopover() { this.open = false; this.onbeforetoggle?.({ newState: "closed" }); }
  getAttribute(key) { return this.attrs[key]; }
  removeAttribute(key) { delete this.attrs[key]; }
  setCustomValidity() {}
  focus() { document.activeElement = this; }
  scrollIntoView() {}
  show() { this.open = true; }
  showModal() { this.show(); this.modal = true; }
  close(value = "") {
    this.returnValue = value;
    if (!this.open) return;
    this.open = false;
    this.dispatchEvent(new Event("close"));
    this.onclose?.();
  }
  click() { if (!this.disabled) this.onclick?.({ detail: 1, target: this, currentTarget: this, preventDefault() {} }); }
  matches(key) {
    if (key.includes(", ")) return key.split(", ").some(part => this.matches(part));
    if (key === "dialog:modal") return this.tag === "dialog" && this.open && this.modal;
    if (key === ":popover-open") return this.popover && this.open;
    if (key === "[aria-current]") return this.hasAttribute("aria-current");
    if (key === "[inert]") return this.inert;
    if (key === "details:not([open])") return this.tag === "details" && !this.open;
    if (key === "button:enabled:not([hidden])") return this.tag === "button" && !this.disabled && !this.hidden;
    if (key === 'button[data-state="allowed"]') return this.tag === "button" && this.dataset.state === "allowed";
    if (key === ".workflow-link-form:not([hidden])") return this.classList.contains("workflow-link-form") && !this.hidden;
    if (key === '[role="tab"]') return this.attrs.role === "tab";
    if (key === "[hidden]") return this.hidden;
    if (key === ":disabled") return this.disabled;
    if (key === '#catalog[data-view="chains"]') return this.id === "catalog" && this.dataset.view === "chains";
    return key === this.tag || key === "#" + this.id || key.startsWith(".") && this.classList.contains(key.slice(1));
  }
  closest(key) { return this.matches(key) ? this : this.parentElement?.closest(key); }
  contains(node) { return node === this || !!node?.parentElement && this.contains(node.parentElement); }
  querySelectorAll(key) { return this.children.flatMap(n => [...(n.matches(key) ? [n] : []), ...n.querySelectorAll(key)]); }
  querySelector(key) { return this.querySelectorAll(key)[0]; }
  before(...items) {
    const parent = this.parentElement;
    for (const item of items) {
      item.remove();
      parent.children.splice(parent.children.indexOf(this), 0, item);
      item.parentElement = parent;
    }
  }
  after(...items) { this.parentElement.append(...items); }
  replaceWith(...items) { this.before(...items); this.remove(); }
  remove() {
    if (this.parentElement) this.parentElement.children = this.parentElement.children.filter(item => item !== this);
    this.parentElement = undefined;
  }
  add(item) { this.append(item); }
  prepend(...items) { this.replaceChildren(...items, ...this.children); }
  append(...items) {
    for (const item of items) {
      const node = typeof item === "string" ? Object.assign(new StarsElement("text"), { text: item }) : item;
      node.remove();
      if (this.tag === "select" && !this.children.length && node.tag === "option") this.value = node.value;
      node.parentElement = this;
      this.children.push(node);
    }
  }
  replaceChildren(...items) {
    for (const node of this.children) node.parentElement = undefined;
    this.children = [];
    this.text = "";
    this.append(...items);
  }
}

export function starsDOM() {
  const ids = new Map();
  const body = new StarsElement("body");
  function get(id) {
    const dynamic = body.querySelector("#" + id);
    if (dynamic) return dynamic;
    if (!ids.has(id)) {
      const { tag, attrs } = markup.get(id);
      const node = Object.assign(new StarsElement(tag), { id });
      for (const [key, value] of Object.entries(attrs)) node.setAttribute(key, value);
      ids.set(id, node);
    }
    return ids.get(id);
  }
  globalThis.HTMLElement = globalThis.HTMLButtonElement = globalThis.HTMLDetailsElement = StarsElement;
  globalThis.Option = class extends StarsElement {
    constructor(text, value) { super("option"); this.text = text; this.value = value; }
  };
  globalThis.innerWidth = 1280;
  globalThis.innerHeight = 720;
  globalThis.MutationObserver = globalThis.ResizeObserver = class { observe() {} disconnect() {} };
  globalThis.document = Object.assign(new EventTarget(), { body, getElementById: get,
    querySelector: key => body.querySelector(key), createElement: tag => new StarsElement(tag),
    createElementNS: (_, tag) => new StarsElement(tag) });
  const panel = get("workflows-panel"), directory = get("workflows-directory");
  panel.hidden = true;
  panel.append(get("workflow-presets-host"), get("workflow-detail"));
  const catalog = get("catalog");
  catalog.dataset.view = "chains";
  catalog.append(panel);
  body.append(get("runs-search"), get("stars-archive"), get("new-workflow"), directory, catalog, get("workflow-launch"));
  return { get, panel, catalog, directory, host: get("workflow-presets-host") };
}

export function menuItems(trigger) {
  trigger.click();
  return document.body.querySelectorAll(".context-menu").find(node => node.open).querySelectorAll("button");
}

export function enterKey(input, options = {}) {
  const event = Object.assign(new Event("keydown", { cancelable: true }), { key: "Enter", ...options });
  input.dispatchEvent(event);
  return event.defaultPrevented;
}
