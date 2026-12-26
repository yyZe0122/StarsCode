import { t } from "./i18n";
import { bindContextMenu, copyItem } from "./context-menu";
import { element } from "./turn";

// This renderer never creates links, images or HTML from a message. Even a
// well-formed Markdown URL is only a piece of selectable, inert text.
const delimiters = /\\[\\*_~\x60[\]]|!?\[([^\]\n]{1,512})\]\(([^)\n]{1,2048})\)|\x60+|\*\*|__|~~|\*|_/g;

function copyable(node: HTMLElement, label: string, value?: string) {
  node.tabIndex = 0;
  bindContextMenu(node, () => {
    const text = value ?? node.textContent;
    return { items: text ? [copyItem(label, text)] : [] };
  });
  return node;
}

const copyCode = t("复制代码", "Copy code");
const copyAddress = t("复制地址", "Copy address");

function inline(host: HTMLElement, text: string, depth = 0) {
  if (depth >= 4) return host.append(text);
  const scan = new RegExp(delimiters);
  let from = 0;
  for (let hit; (hit = scan.exec(text));) {
    const [token, label, address] = hit;
    if (token.startsWith("\\")) {
      host.append(text.slice(from, hit.index), token.slice(1));
    } else if (address) {
      const shown = /^https?:\/\//i.test(address) || label === address;
      host.append(text.slice(from, hit.index), copyable(element("bdi", label, "md-reference"),
        shown ? copyAddress : t("复制文字", "Copy text"), shown ? address : label));
      if (shown && label !== address) host.append(" ", copyable(element("bdi", address, "md-address"), copyAddress));
    } else {
      const code = token[0] === "\x60";
      if (!code && (!text[scan.lastIndex]?.trim() || token[0] === "_" && /[a-z0-9]/i.test(text[hit.index - 1] ?? ""))) continue;
      const end = text.indexOf(token, scan.lastIndex);
      if (end <= scan.lastIndex || (!code && !text[end - 1].trim())) continue;
      const content = text.slice(scan.lastIndex, end);
      const node = element(code ? "code" : token === "~~" ? "s" : token.length === 2 ? "strong" : "em");
      if (code) copyable(node, copyCode).textContent = content;
      else inline(node, content, depth + 1);
      host.append(text.slice(from, hit.index), node);
      scan.lastIndex = end + token.length;
    }
    from = scan.lastIndex;
  }
  if (from < text.length) host.append(text.slice(from));
}

function block(text: string) {
  const heading = /^ {0,3}(#{1,6})[ \t]+(.+)$/.exec(text);
  if (heading) {
    const title = document.createElement("h" + heading[1].length);
    inline(title, heading[2].trimEnd().replace(/[ \t]#+$/, "").trimEnd());
    return title;
  }
  if (/^ {0,3}(?:-{3,}|\*{3,}|_{3,})\s*$/.test(text)) return element("hr");
  const item = /^([ \t]*)(?:[-*+]|(\d{1,9})[.)])[ \t]+(.*)$/.exec(text);
  if (item) {
    const list = item[2] ? element("ol") : element("ul");
    if (list instanceof HTMLOListElement) list.start = Number(item[2]);
    if (item[1]) list.className = "nested";
    const row = element("li");
    inline(row, item[3].replace(/^\[([ xX])\]\s+/, (_, mark) => mark === " " ? "☐ " : "☑ "));
    list.append(row);
    return list;
  }
  const quote = /^ {0,3}> ?/.exec(text);
  const line = element(quote ? "blockquote" : "p");
  inline(line, quote ? text.slice(quote[0].length) : text);
  return line;
}

// Scan the same code spans as inline(). Escaped pipes are cell content,
// including inside code. Skip optional outer pipes, but keep empty cells.
function pipeCells(value: string) {
  if (!value.includes("|")) return;
  const text = value.trim();
  const cells: string[] = [];
  const scan = /\\.|\x60+|\|/g;
  let start = text.startsWith("|") ? 1 : 0;
  scan.lastIndex = start;
  for (let hit; (hit = scan.exec(text));) {
    const token = hit[0];
    if (token[0] === "\x60") {
      const end = text.indexOf(token, scan.lastIndex);
      if (end > scan.lastIndex) scan.lastIndex = end + token.length;
    } else if (token === "|") {
      cells.push(text.slice(start, hit.index).trim());
      start = scan.lastIndex;
    }
  }
  if (!start) return;
  if (start < text.length) cells.push(text.slice(start).trim());
  return cells;
}

function tableRow(cells: string[], align: string[], source?: HTMLElement) {
  const row = element("tr");
  cells.forEach((text, index) => {
    const cell = element(source ? "td" : "th");
    if (!source) cell.scope = "col";
    cell.style.textAlign = align[index];
    // The first cell retains the existing source node for scroll anchors.
    const content = !index && source ? source : cell;
    if (content === source) cell.append(content);
    inline(content, text.replace(/\\\|/g, "|"));
    row.append(cell);
  });
  return row;
}

// Preserve selection in a growing plain line or code span. A delimiter can
// change the meaning of earlier characters and still goes through the parser.
function extendText(host: Element, text: string) {
  const node = host.firstChild;
  if (!(node instanceof Text) || node.nextSibling || !text.startsWith(node.data)) return false;
  if (node.length < text.length) node.appendData(text.slice(node.length));
  return true;
}

// Parsing may close a span, but the already parsed prefix of a mixed line
// still owns its selection, focus and context menu. Replace only the suffix.
function updateInline(host: Element, parsed: Element) {
  let old = host.firstChild;
  let next = parsed.firstChild;
  while (old && next) {
    if (old instanceof Text && next instanceof Text) {
      if (next.data.startsWith(old.data)) {
        if (next.length > old.length) old.appendData(next.data.slice(old.length));
      } else if (old.data.startsWith(next.data)) old.deleteData(next.length, old.length - next.length);
      else break;
    } else if (!old.isEqualNode(next)) break;
    old = old.nextSibling;
    next = next.nextSibling;
  }
  while (old) {
    const node = old;
    old = old.nextSibling;
    node.remove();
  }
  while (next) {
    const node = next;
    next = next.nextSibling;
    host.append(node);
  }
}

// Keep a stable source anchor per line. Only the unfinished line is reparsed
// as deltas arrive. A closing fence is meaningful only on a line of its own.
export class MarkdownReply {
  readonly body = element("div", "", "output-body");
  private pending = "";
  private line?: HTMLElement;
  private fence = "";
  private code?: HTMLElement;
  private header?: { line: HTMLElement; value: string; cells: string[]; key: string };
  private table?: { rows: HTMLTableSectionElement; align: string[] };
  private sequence = "";
  private offset = 0;
  private blocks = 0;

  get tail() {
    let end = this.body.lastChild;
    while (end?.lastChild) end = end.lastChild;
    return end instanceof Text && end.length ? end : undefined;
  }

  private prose(line: HTMLElement, value: string, complete: boolean, seq: string) {
    const paragraph = line.firstElementChild;
    if (!this.header && !this.table && paragraph?.tagName === "P"
        && !/[|\\*_`~\[]/.test(value) && !/^\s*(?:[#>+-]|\d{1,9}[.)])/.test(value)
        && extendText(paragraph, value)) return;
    const cells = pipeCells(value);
    const header = this.header;
    if (this.table && cells && cells.length === this.table.align.length) {
      const row = line.closest("tr");
      if (row) {
        cells.forEach((text, index) => {
          const parsed = element("span");
          inline(parsed, text.replace(/\\\|/g, "|"));
          updateInline(index ? row.cells[index] : line, parsed);
        });
        return;
      }
      line.replaceChildren();
      this.table.rows.append(tableRow(cells, this.table.align, line));
      return;
    }
    if (header && cells && cells.length === header.cells.length && cells.every(cell => /^:?-+:?$/.test(cell))) {
      const align = cells.map(cell => cell.endsWith(":") ? cell.startsWith(":") ? "center" : "right" : "left");
      // The separator and its newline can arrive separately. Keep the
      // provisional header, including its horizontal scroll and selection.
      let table = header.line.querySelector("table");
      if (table) {
        const row = table.tHead!.rows[0];
        align.forEach((value, index) => { row.cells[index].style.textAlign = value; });
      } else {
        const view = element("div", "", "md-table");
        view.tabIndex = 0;
        view.dataset.anchor = header.key;
        view.setAttribute("role", "region");
        view.setAttribute("aria-label", t("表格，可横向滚动", "Table, horizontally scrollable"));
        table = element("table");
        table.createTHead().append(tableRow(header.cells, align));
        line.replaceChildren();
        view.append(line, table);
        header.line.replaceChildren(view);
      }
      if (complete) {
        delete this.header;
        this.table = { rows: table.createTBody(), align };
      }
      return;
    }
    this.detachRow(line);
    if (complete) {
      delete this.header;
      delete this.table;
    }
    if (!value.trim()) return line.replaceChildren();
    const content = block(value);
    if (paragraph?.tagName === content.tagName) {
      if (content.tagName === "OL" || content.tagName === "UL") {
        updateInline(paragraph.firstElementChild!, content.firstElementChild!);
      } else updateInline(paragraph, content);
    } else line.replaceChildren(content);
    if (complete && cells?.length && content.tagName === "P") {
      this.header = { line, value, cells, key: seq + "-table-" + this.blocks++ };
    }
  }

  private detachRow(line: HTMLElement) {
    if (line.parentElement === this.body) return;
    const row = line.closest("tr");
    this.body.append(line);
    if (row) row.remove();
    else this.header!.line.replaceChildren(block(this.header!.value));
  }

  append(seq: string, text: string) {
    const start = this.sequence === seq ? this.offset : 0;
    if (this.sequence !== seq) this.blocks = 0;
    this.sequence = seq;
    this.offset = text.length;
    let first: HTMLElement | undefined;
    let pos = start;
    while (pos < text.length) {
      const end = text.indexOf("\n", pos);
      const complete = end !== -1;
      this.pending += text.slice(pos, complete ? end : text.length);
      const value = this.pending.replace(/\r$/, "");
      if (!this.line) {
        this.line = element(this.code ? "span" : "div", "", "md-line");
        (this.code ?? this.body).append(this.line);
      }
      const line = this.line;
      first ??= line;
      const marker = /^ {0,3}(\x60{3,}|~{3,})(.*)$/.exec(value);
      if (this.code) {
        const closing = marker && marker[1].startsWith(this.fence) && !marker[2].trim();
        const source = closing ? "" : value + (complete ? "\n" : "");
        if (!extendText(line, source)) line.textContent = source;
        if (closing && complete) delete this.code;
      } else if (marker && (marker[1][0] !== "\x60" || !marker[2].includes("\x60"))) {
        this.detachRow(line);
        const pre = element("pre");
        copyable(pre, copyCode);
        pre.dataset.anchor = seq + "-code-" + this.blocks;
        const language = marker[2].trim().split(/\s/, 1)[0];
        if (/^[\w.+#-]{1,32}$/.test(language)) pre.setAttribute("aria-label", language + t(" 代码", " code"));
        const code = element("code");
        pre.append(code);
        line.replaceChildren(pre);
        if (complete) {
          delete this.table;
          delete this.header;
          this.blocks++;
          this.fence = marker[1];
          this.code = code;
        }
      } else this.prose(line, value, complete, seq);
      if (!complete) break;
      delete this.line;
      this.pending = "";
      pos = end + 1;
    }
    return first ?? this.line ?? this.body;
  }
}
