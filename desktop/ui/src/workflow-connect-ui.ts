import { t } from "./i18n";
import { element } from "./turn";
import type { WorkflowDiagnosticField, WorkflowLayout, WorkflowNode } from "./types";
import type { createWorkflowCanvas } from "./workflow-canvas";
import { commitConnection, connectionTarget, type ConnectionChoice, type ConnectionTarget } from "./workflow-connect";
import type { WorkflowDraft } from "./workflow-draft";
import { hasTaskSummary } from "./workflow-summary";

type Canvas = ReturnType<typeof createWorkflowCanvas>;
interface Options {
  current(): boolean;
  controls(): void;
  inspect(node: WorkflowNode, field: WorkflowDiagnosticField): void;
  check(node: WorkflowNode): string | undefined;
}

function button(text: string, click: () => void) {
  const control = element("button", text);
  control.type = "button";
  control.onclick = event => { if (event.detail <= 1) click(); };
  return control;
}

export function createQuickConnect(draft: WorkflowDraft, canvas: Canvas, hint: HTMLElement, options: Options) {
  const { graph } = draft;
  const { cards, viewport, board } = canvas;
  const menu = element("div", "", "workflow-connect-menu");
  menu.setAttribute("role", "group");
  menu.setAttribute("aria-label", t("选择关系或端口", "Choose a relationship or port"));
  menu.hidden = true;
  const undo = button(t("撤销连线", "Undo connection"), revert);
  const repair = element("button");
  repair.type = "button";
  repair.className = "workflow-summary-repair";
  const stop = button(t("取消连线", "Cancel connection"), () => cancel(true));
  const instructions = t("点选高亮目标，连线只改草稿。Esc 取消。", "Choose a highlighted target to update the draft. Esc cancels.");
  let revertLast: (() => boolean) | undefined;
  let active: ReturnType<typeof begin> | undefined;

  function controls(editing: boolean, selected?: WorkflowNode) {
    stop.hidden = !active;
    undo.hidden = !revertLast;
    undo.disabled = repair.disabled = editing || !!active;
    const star = graph.nodes.find(n => n.kind === "star");
    const missing = star && graph.nodes.filter(n => n.kind === "planet"
      && graph.edges.some(e => e.kind === "delegate" && e.from === star.node_id && e.to === n.node_id)
      && !hasTaskSummary(graph, star, n));
    const target = missing?.find(n => n === selected) ?? missing?.[0];
    repair.hidden = !target;
    if (!target || !star) return;
    const caption = t("补任务摘要 · 行星 #", "Add task summary · Planet #") + (graph.nodes.indexOf(target) + 1);
    repair.textContent = caption;
    repair.title = caption + " · " + target.node_id + t("。仅补草稿，不授予权限。", ". Draft only. Permissions stay unchanged.");
    repair.onclick = event => {
      if (event.detail <= 1 && !active && options.current()) fill(star, target);
    };
  }

  function fill(star: WorkflowNode, target: WorkflowNode) {
    start(star);
    pick(target);
  }

  function revert() {
    if (!options.current() || active || !revertLast) return;
    const changed = revertLast();
    revertLast = undefined;
    if (changed) draft.changed();
    else options.controls();
    hint.textContent = changed ? t("已撤销上次快捷连线，保留已修改或共用的内容。", "Undid the last connection. Edited or shared items were kept.")
      : t("内容已修改、移除或被其他关系使用，已保留当前草稿。", "The items were edited, removed or reused. The draft was kept.");
    viewport.focus({ preventScroll: true });
  }

  function cancel(refocus = false) {
    if (!active) return;
    const { source, close } = active;
    active = undefined;
    close();
    menu.hidden = true;
    menu.replaceChildren();
    canvas.preview();
    for (const card of cards.values()) {
      card.classList.remove("link-source", "link-target", "link-hover");
      card.removeAttribute("aria-description");
    }
    viewport.classList.remove("connecting");
    options.controls();
    if (refocus && options.current()) canvas.focus(source);
  }

  function start(source: WorkflowNode, pointer?: MouseEvent) {
    if (!options.current()) return;
    cancel();
    canvas.highlight();
    active = begin(source);
    options.controls();
    cards.get(source)!.focus({ preventScroll: true });
    active.follow(pointer);
  }

  function begin(source: WorkflowNode) {
    const version = draft.generation();
    const events = new AbortController();
    const { signal } = events;
    let frame = 0;
    let pointer: WorkflowLayout | undefined;
    let focused: WorkflowNode = source;
    let choosing: WorkflowNode | undefined;
    const targets = new Map<WorkflowNode, ConnectionTarget>();
    viewport.classList.add("connecting");
    for (const [node, card] of cards) {
      if (node === source) {
        card.classList.add("link-source");
        continue;
      }
      const target = connectionTarget(graph, source, node, options.check);
      targets.set(node, target);
      card.classList.toggle("link-target", !!target.choices.length);
      card.setAttribute("aria-description", target.message);
    }
    const current = () => !signal.aborted && draft.current(version) && options.current();

    function preview() {
      frame = 0;
      if (signal.aborted) return;
      if (!current()) return cancel();
      let node: WorkflowNode | undefined = choosing ?? focused;
      let point = canvas.position(node);
      if (pointer && !choosing) {
        const rect = board.getBoundingClientRect();
        point = { x: pointer.x - rect.left, y: pointer.y - rect.top };
        const hovered = document.elementFromPoint(pointer.x, pointer.y)?.closest(".workflow-card");
        node = Array.from(cards).find(([, card]) => card === hovered)?.[0];
      }
      if (node === source) {
        const start = canvas.position(source);
        point = { x: start.x + 104, y: start.y + 18 };
      }
      canvas.preview(source, point);
      for (const [item, card] of cards) card.classList.toggle("link-hover", item === node && item !== source);
      const target = node && targets.get(node);
      const message = target ? target.message : instructions;
      if (hint.textContent !== message) hint.textContent = message;
      if (choosing) {
        const anchor = cards.get(choosing)!.getBoundingClientRect();
        const box = menu.parentElement!.getBoundingClientRect();
        const left = Math.min(anchor.left - box.left, box.width - menu.offsetWidth - 4);
        const below = anchor.bottom - box.top + 4;
        const top = below + menu.offsetHeight < box.height ? below : anchor.top - box.top - menu.offsetHeight - 4;
        menu.style.left = Math.max(4, left) + "px";
        menu.style.top = Math.max(4, Math.min(top, box.height - menu.offsetHeight - 4)) + "px";
      }
    }
    function schedule() {
      if (!frame) frame = requestAnimationFrame(preview);
    }
    function follow(event?: MouseEvent, node = source) {
      if (choosing) return;
      pointer = event && { x: event.clientX, y: event.clientY };
      focused = node;
      schedule();
    }
    function select(target: WorkflowNode, choices: ConnectionChoice[]) {
      if (!current()) return cancel();
      choosing = target;
      if (choices.length === 1) {
        const choice = choices[0];
        if ("more" in choice) return select(target, choice.more());
        cancel();
        try {
          revertLast = commitConnection(graph, choice.delta);
        } catch (error) {
          hint.textContent = (error as Error).message;
          canvas.focus(target);
          return;
        }
        draft.changed();
        hint.textContent = choice.label + t(" · 已加入草稿，保存后生效。", " · Added to the draft. Save to apply.");
        canvas.focus(target);
        return;
      }
      menu.replaceChildren();
      for (const choice of choices) {
        const option = button(choice.label, () => {
          if (current() && menu.contains(option)) select(target, [choice]);
        });
        menu.append(option);
      }
      const stop = button(t("取消", "Cancel"), () => { if (current()) cancel(true); });
      stop.classList.add("quiet");
      menu.append(stop);
      menu.hidden = false;
      menu.scrollTop = 0;
      schedule();
      menu.querySelector("button")!.focus({ preventScroll: true });
    }
    function choose(node: WorkflowNode) {
      if (!current() || node === source) return cancel(true);
      const target = targets.get(node)!;
      if (target.choices.length) return select(node, target.choices);
      cancel();
      if (target.conflict) options.inspect(target.conflict.node, target.conflict.field);
      else canvas.focus(node);
      hint.textContent = target.message;
    }

    viewport.addEventListener("pointermove", event => follow(event), { signal });
    viewport.addEventListener("click", event => {
      if (!(event.target as Element).closest(".workflow-card")) cancel(true);
    }, { signal });
    window.addEventListener("scroll", schedule, { signal, capture: true });
    window.addEventListener("resize", schedule, { signal });
    window.addEventListener("blur", () => cancel(), { signal });
    function outside(event: Event) {
      const target = event.target as Node;
      if (target !== stop && !menu.contains(target) && !viewport.contains(target)) cancel();
    }
    document.addEventListener("pointerdown", outside, { signal, capture: true });
    document.addEventListener("focusin", outside, { signal });
    return { source, follow, choose, close() {
      events.abort();
      if (frame) cancelAnimationFrame(frame);
    } };
  }

  function pick(node: WorkflowNode) {
    active?.choose(node);
  }

  return {
    menu, repair, undo, stop, controls, start, cancel, pick, preview: (node: WorkflowNode) => active?.follow(undefined, node),
    get active() { return !!active; },
  };
}
