import { compareBusinessIds } from "./business-id";
import { bindContextMenu, closeContextMenu } from "./context-menu";
import { t } from "./i18n";
import { element } from "./turn";
import type { ProfileV1, WorkflowEdge, WorkflowLayout, WorkflowNode, WorkflowV1 } from "./types";
import type { WorkflowDraft } from "./workflow-draft";
import { edgeKinds, nodeKinds, uniqueNodes } from "./workflow-edges";
import { hasTaskSummary, summaryLabel } from "./workflow-summary";

const width = 136;
const height = 76;
const margin = 32;
const clamp = (value: number) => Math.max(-32768, Math.min(32767, Math.round(value)));

// Keep automatic slots entirely outside the declaration. A stored position
// always wins, even if the user has placed two nodes on top of one another.
function arrange(graph: WorkflowV1) {
  const positions = new Map<WorkflowNode, WorkflowLayout>();
  const nodes = graph.nodes.slice().sort((a, b) => Number(b.kind === "star") - Number(a.kind === "star"));
  for (const node of nodes) if (node.layout) positions.set(node, node.layout);
  const columns = Math.max(2, Math.ceil(Math.sqrt(nodes.length)));
  let slot = 0;
  for (const node of nodes) {
    if (node.layout) continue;
    for (;;) {
      const row = Math.floor(slot / columns);
      const column = slot++ % columns;
      const x = (row % 2 ? columns - 1 - column : column) * (width + 120);
      const y = row * (height + 88);
      if (Array.from(positions.values()).some(p => Math.abs(p.x - x) < width + 12 && Math.abs(p.y - y) < height + 12)) continue;
      positions.set(node, { x, y });
      break;
    }
  }
  return positions;
}

function svg<K extends keyof SVGElementTagNameMap>(name: K, attributes: Record<string, string | number> = {}) {
  const node = document.createElementNS("http://www.w3.org/2000/svg", name);
  for (const [key, value] of Object.entries(attributes)) node.setAttribute(key, String(value));
  return node;
}

// Clip the curve to each card and orient the arrow along its final tangent.
function connection(text: string) {
  const group = svg("g");
  const wire = svg("path", { class: "workflow-wire" });
  const hit = svg("path", { class: "workflow-wire-hit" });
  const arrow = svg("path", { d: "M0 0 L-10 -5 L-10 5 Z" });
  const label = svg("text");
  label.textContent = text;
  group.append(wire, hit, arrow, label);
  function place(a: WorkflowLayout, b: WorkflowLayout, bend: number) {
    const dx = b.x - a.x;
    const dy = b.y - a.y;
    const distance = Math.hypot(dx, dy);
    group.style.display = distance ? "" : "none";
    if (!distance) return;
    const cx = a.x + dx / 2 - bend * dy / distance;
    const cy = a.y + dy / 2 + bend * dx / distance;
    function border(point: WorkflowLayout) {
      const x = cx - point.x;
      const y = cy - point.y;
      const scale = Math.min((width / 2 + 3) / Math.abs(x), (height / 2 + 3) / Math.abs(y));
      return { x: point.x + x * scale, y: point.y + y * scale };
    }
    const start = border(a);
    const end = border(b);
    const angle = Math.atan2(end.y - cy, end.x - cx) * 180 / Math.PI;
    const d = "M " + start.x + " " + start.y + " Q " + cx + " " + cy + " " + end.x + " " + end.y;
    wire.setAttribute("d", d);
    hit.setAttribute("d", d);
    arrow.setAttribute("transform", "translate(" + end.x + " " + end.y + ") rotate(" + angle + ")");
    label.setAttribute("x", String((start.x + 2 * cx + end.x) / 4));
    label.setAttribute("y", String((start.y + 2 * cy + end.y) / 4));
  }
  return { group, place };
}

interface CanvasOptions {
  current(): boolean;
  connecting(): boolean;
  select(node: WorkflowNode): void;
  connect(node: WorkflowNode, pointer?: MouseEvent): void;
  preview(node: WorkflowNode): void;
  edit(edge: WorkflowEdge, summary?: WorkflowEdge): void;
  editPart(edge: WorkflowEdge): void;
  clear(): void;
  zoom(percent: number): void;
  role(node: WorkflowNode): Pick<ProfileV1, "display_name" | "binding"> | undefined;
}

export function createWorkflowCanvas(draft: WorkflowDraft, options: CanvasOptions) {
  const { graph } = draft;
  const viewport = element("div", "", "workflow-canvas");
  viewport.tabIndex = 0;
  viewport.setAttribute("role", "region");
  viewport.setAttribute("aria-label", t("群星系统画布。右键或 Shift+F10 开始连线。拖动或按方向键移动，按住 Shift 微调。",
    "Workflow canvas. Right-click or press Shift+F10 to connect. Drag or use arrow keys to move. Hold Shift for smaller steps."));
  const stage = element("div", "", "workflow-stage");
  const board = element("div", "", "workflow-board");
  const lines = svg("svg");
  const empty = element("p", t("用「添加节点」放置恒星和行星，再连线指定委派与依赖。",
    "Use Add node to place a star and planets. Connect them to define delegation and dependencies."), "workflow-canvas-empty");
  const rubber = svg("path", { class: "workflow-wire-preview" });
  const overlay = svg("svg", { "aria-hidden": "true", class: "workflow-canvas-overlay" });
  overlay.append(rubber);
  board.append(lines, overlay);
  stage.append(board);
  viewport.append(empty, stage);
  viewport.onclick = event => {
    if (options.current() && [viewport, stage, board, empty, lines].some(item => item === event.target)) options.clear();
  };
  const cards = new Map<WorkflowNode, HTMLButtonElement>();
  let positions = arrange(graph);
  let selected: WorkflowNode | undefined;
  let highlighted: WorkflowEdge | undefined;
  let replacing: WorkflowEdge | undefined;
  let origin = { x: 0, y: 0 };
  let anchor = { x: 0, y: 0 };
  let cancelDrag: (() => void) | undefined;
  let scale = 1;
  let boardWidth = 0;
  let boardHeight = 0;

  // Stored coordinates can be far from (0, 0). Fit the real card bounds,
  // keeping the same anchor through edits and confirmed saves.
  function measure(reset = false) {
    const points = Array.from(positions.values());
    const xs = points.map(p => p.x);
    const ys = points.map(p => p.y);
    if (reset || !points.length) anchor = points.length ? { x: Math.min(...xs), y: Math.min(...ys) } : { x: 0, y: 0 };
    origin = { x: margin + width / 2 - Math.min(anchor.x, ...xs), y: margin + height / 2 - Math.min(anchor.y, ...ys) };
    boardWidth = origin.x + Math.max(anchor.x, ...xs) + width / 2 + margin;
    boardHeight = origin.y + Math.max(anchor.y, ...ys) + height / 2 + margin;
  }

  function size() {
    board.style.width = boardWidth + "px";
    board.style.height = boardHeight + "px";
    board.style.transform = "scale(" + scale + ")";
    stage.style.width = Math.ceil(boardWidth * scale) + "px";
    stage.style.height = Math.ceil(boardHeight * scale) + "px";
    options.zoom(Math.round(scale * 100));
  }

  function zoom(factor: number) {
    cancelDrag?.();
    const centerX = (viewport.scrollLeft + Math.min(viewport.clientWidth, stage.offsetWidth) / 2) / scale;
    const centerY = (viewport.scrollTop + Math.min(viewport.clientHeight, stage.offsetHeight) / 2) / scale;
    scale = Math.min(2, Math.max(.1, scale * factor));
    size();
    viewport.scrollLeft = centerX * scale - viewport.clientWidth / 2;
    viewport.scrollTop = centerY * scale - viewport.clientHeight / 2;
  }

  function fit() {
    if (!viewport.clientWidth || !viewport.clientHeight) return;
    cancelDrag?.();
    measure(true);
    scale = Math.min(1, viewport.clientWidth / boardWidth, viewport.clientHeight / boardHeight);
    size();
    for (const [node, card] of cards) place(node, card);
    draw();
    viewport.scrollTo(0, 0);
  }

  function position(node: WorkflowNode) {
    const { x, y } = positions.get(node)!;
    return { x: x + origin.x, y: y + origin.y };
  }

  const redraw = new Map<WorkflowNode, (() => void)[]>();

  function preview(source?: WorkflowNode, point?: WorkflowLayout) {
    if (!source || !point) {
      rubber.removeAttribute("d");
      return;
    }
    const a = position(source);
    const dx = point.x - a.x;
    const dy = point.y - a.y;
    const bend = Math.max(40, Math.abs(dx) / 2) * (dx < 0 ? -1 : 1);
    rubber.setAttribute("d", "M " + a.x + " " + a.y + " C " + (a.x + bend) + " " + a.y
      + " " + (point.x - bend) + " " + (a.y + dy) + " " + point.x + " " + point.y);
  }

  function draw() {
    const nodes = uniqueNodes(graph);
    const edges = graph.edges.filter(e => e !== replacing);
    if (highlighted && !edges.includes(highlighted)) edges.push(highlighted);
    const groups = new Map<string, WorkflowEdge[]>();
    for (const edge of edges) {
      const { from, to } = edge;
      if (from === to || !nodes.has(from) || !nodes.has(to)) continue;
      const key = JSON.stringify(compareBusinessIds(from, to) < 0 ? [from, to] : [to, from]);
      if (!groups.has(key)) groups.set(key, []);
      groups.get(key)!.push(edge);
    }
    lines.replaceChildren();
    redraw.clear();
    for (const node of nodes.values()) redraw.set(node, []);
    let active: SVGGElement | undefined;
    for (const group of groups.values()) {
      const delegate = group.find(e => e.kind === "delegate" && graph.edges.includes(e));
      const summary = delegate && group.find(e => e.kind === "artifact" && e.from === delegate.from && e.to === delegate.to
        && e.input_port === "task_summary" && graph.edges.includes(e));
      const merged = delegate && summary && hasTaskSummary(graph, nodes.get(delegate.from)!, nodes.get(delegate.to)!);
      const visible = merged ? group.filter(e => e !== summary) : group;
      visible.forEach((edge, i) => {
        const from = nodes.get(edge.from)!;
        const to = nodes.get(edge.to)!;
        const offset = (i - (visible.length - 1) / 2) * Math.min(44, 140 / visible.length);
        const bend = compareBusinessIds(edge.from, edge.to) < 0 ? offset : -offset;
        const pair = merged && edge === delegate;
        const index = graph.edges.indexOf(edge);
        const text = pair ? summaryLabel : edgeKinds[edge.kind] + (index < 0 ? "" : " " + (index + 1));
        const { group: path, place } = connection(text);
        const refresh = () => place(position(from), position(to), bend);
        refresh();
        redraw.get(from)!.push(refresh);
        redraw.get(to)!.push(refresh);
        path.dataset.kind = pair ? "summary" : edge.kind;
        if (!highlighted && (from === selected || to === selected)) path.classList.add("related");
        if (edge === highlighted || pair && summary === highlighted) {
          active = path;
          path.classList.add("selected");
        }
        if (index >= 0) {
          path.tabIndex = 0;
          path.setAttribute("role", "button");
          path.setAttribute("aria-label", edge.from + " → " + edge.to + " · " + text);
          const current = () => path.isConnected && graph.edges[index] === edge && options.current() && !options.connecting()
            && (!pair || graph.edges.includes(summary!));
          const inspect = () => { if (current()) options.edit(edge, pair ? summary : undefined); };
          path.onclick = inspect;
          path.onkeydown = event => {
            if (event.key !== "Enter" && event.key !== " ") return;
            event.preventDefault();
            if (!event.isComposing && event.keyCode !== 229 && !event.repeat) inspect();
          };
          bindContextMenu(path, () => {
            const version = draft.generation();
            const items = [{ label: t("查看连线属性", "View edge properties"), run: inspect }];
            if (pair && summary) items.push(
              { label: t("编辑委派", "Edit delegation"), run: () => options.editPart(edge) },
              { label: t("编辑任务摘要", "Edit task summary"), run: () => options.editPart(summary) });
            return { current: () => draft.current(version) && current(), items };
          });
        }
        lines.append(path);
      });
    }
    if (active) lines.append(active);
    for (const [node, card] of cards) {
      const source = !!highlighted && node === nodes.get(highlighted.from);
      const target = !!highlighted && node === nodes.get(highlighted.to);
      card.classList.toggle("link-source", source);
      card.classList.toggle("link-target", target);
      card.setAttribute("aria-pressed", String(!highlighted && node === selected));
    }
  }

  function place(node: WorkflowNode, card: HTMLButtonElement) {
    const { x, y } = position(node);
    card.style.left = x - width / 2 + "px";
    card.style.top = y - height / 2 + "px";
  }

  function reveal(node: WorkflowNode) {
    cards.get(node)?.scrollIntoView({ block: "nearest", inline: "nearest" });
  }

  function cardFor(node: WorkflowNode) {
    const card = element("button", "", "workflow-card");
    card.type = "button";
    card.style.width = width + "px";
    card.style.height = height + "px";
    let dragged = false;
    function moveTo(next: WorkflowLayout, keyboard = false) {
      node.layout = next;
      draft.changed(keyboard ? "text" : "edit");
      if (node !== selected) {
        options.select(node);
        card.focus({ preventScroll: true });
      }
      reveal(node);
    }
    card.setAttribute("aria-keyshortcuts", "Shift+F10");
    card.oncontextmenu = event => {
      event.preventDefault();
      closeContextMenu();
      if (!options.current() || cancelDrag) return;
      options.connect(node, event);
    };
    card.onfocus = () => options.preview(node);
    card.onclick = event => {
      if (event.detail <= 1 && options.current() && (!dragged || event.detail === 0)) options.select(node);
    };
    card.onkeydown = event => {
      if (!event.isComposing && event.keyCode !== 229 && !event.ctrlKey && !event.altKey && !event.metaKey
          && (event.key === "ContextMenu" || event.shiftKey && event.key === "F10")) {
        event.preventDefault();
        closeContextMenu();
        if (!event.repeat && options.current() && !cancelDrag) options.connect(node);
        return;
      }
      if (event.key === "Escape" && cancelDrag) {
        event.preventDefault();
        cancelDrag();
        return;
      }
      if (event.isComposing || event.ctrlKey || event.altKey || event.metaKey || cancelDrag || !options.current() || options.connecting()) return;
      const step = event.shiftKey ? 1 : 8;
      const dx = event.key === "ArrowLeft" ? -step : event.key === "ArrowRight" ? step : 0;
      const dy = event.key === "ArrowUp" ? -step : event.key === "ArrowDown" ? step : 0;
      if (!dx && !dy) return;
      event.preventDefault();
      const { x, y } = positions.get(node)!;
      const next = { x: clamp(x + dx), y: clamp(y + dy) };
      if (next.x === x && next.y === y) return;
      moveTo(next, true);
    };
    card.onpointerdown = event => {
      dragged = false;
      if (event.button !== 0 || !event.isPrimary || cancelDrag || !options.current() || options.connecting()) return;
      const start = positions.get(node)!;
      const { pointerId, clientX, clientY } = event;
      const { scrollLeft, scrollTop } = viewport;
      const generation = draft.generation();
      const current = () => draft.current(generation) && options.current() && !options.connecting();
      let frame = 0;
      card.setPointerCapture(pointerId);
      function paint() {
        place(node, card);
        redraw.get(node)?.forEach(refresh => refresh());
      }
      function moveToPointer(move: PointerEvent) {
        const dx = move.clientX - clientX + viewport.scrollLeft - scrollLeft;
        const dy = move.clientY - clientY + viewport.scrollTop - scrollTop;
        if (!dragged && Math.hypot(dx, dy) < 4) return;
        dragged = true;
        positions.set(node, { x: clamp(start.x + dx / scale), y: clamp(start.y + dy / scale) });
      }
      card.onpointermove = move => {
        if (move.pointerId !== pointerId) return;
        if (!current()) return finish(false);
        moveToPointer(move);
        if (!dragged || frame) return;
        frame = requestAnimationFrame(() => {
          frame = 0;
          if (current()) paint();
          else finish(false);
        });
      };
      function finish(commit: boolean) {
        if (frame) cancelAnimationFrame(frame);
        cancelDrag = undefined;
        card.onpointermove = card.onpointerup = card.onpointercancel = card.onlostpointercapture = null;
        if (card.hasPointerCapture(pointerId)) card.releasePointerCapture(pointerId);
        const next = positions.get(node)!;
        if (commit && dragged && current() && (next.x !== start.x || next.y !== start.y)) {
          moveTo(next);
        } else if (dragged) {
          positions.set(node, start);
          paint();
        }
      }
      cancelDrag = () => finish(false);
      card.onpointerup = up => {
        if (up.pointerId !== pointerId) return;
        moveToPointer(up);
        finish(true);
      };
      card.onpointercancel = card.onlostpointercapture = () => finish(false);
    };
    return card;
  }

  function update(current: WorkflowNode | undefined) {
    cancelDrag?.();
    selected = current;
    highlighted = replacing = undefined;
    positions = arrange(graph);
    measure();
    size();
    empty.hidden = !!graph.nodes.length;
    stage.hidden = !empty.hidden;
    for (const [node, card] of cards) {
      if (positions.has(node)) continue;
      card.remove();
      cards.delete(node);
    }
    const nodes = uniqueNodes(graph);
    graph.nodes.forEach((node, index) => {
      let card = cards.get(node);
      if (!card) {
        card = cardFor(node);
        cards.set(node, card);
        board.append(card);
      }
      describe(node, index, card, nodes.has(node.node_id));
      place(node, card);
    });
    draw();
  }

  function describe(node: WorkflowNode, index: number, card: HTMLButtonElement, valid: boolean) {
    const { x, y } = positions.get(node)!;
    card.dataset.kind = node.kind;
    const terminal = valid && graph.terminal_ids.includes(node.node_id);
    const title = "#" + (index + 1) + " " + nodeKinds[node.kind] + (terminal ? t(" · 终点", " · Terminal") : "");
    const role = options.role(node);
    const name = role?.display_name || node.profile_ref?.profile_id || node.node_id || t("未命名", "Untitled");
    const binding = role?.binding;
    const short = (model: string) => model.split("/").at(-1) || model;
    const hint = !valid ? t("请核对节点 ID", "Check node ID") : node.kind === "human_gate" ? t("人工审阅", "Human review")
      : node.model ? short(node.model) : !node.profile_ref ? t("未绑定", "Unbound")
      : !binding ? t("角色待核对", "Check role") : binding.slot === "default" ? t("自动", "Automatic")
      : t("锁定 · ", "Locked · ") + short(binding.model);
    card.title = [title, node.node_id, name, node.model || binding?.model || hint,
      (node.layout ? t("位置", "Position") : t("自动", "Automatic")) + " (" + x + ", " + y + ")"].join(" · ");
    card.replaceChildren(element("span", title), element("strong", name), element("span", hint));
  }

  function refreshRoles() {
    const nodes = uniqueNodes(graph);
    graph.nodes.forEach((node, i) => describe(node, i, cards.get(node)!, nodes.has(node.node_id)));
  }

  function highlight(edge?: WorkflowEdge, original?: WorkflowEdge) {
    highlighted = edge;
    replacing = original;
    draw();
  }

  function focus(node: WorkflowNode) {
    cards.get(node)!.focus();
    reveal(node);
  }

  return { viewport, board, cards, position, preview, update, reveal, focus, highlight, fit, zoom, refreshRoles,
    get scale() { return scale; }, cancelDrag: () => cancelDrag?.() };
}
