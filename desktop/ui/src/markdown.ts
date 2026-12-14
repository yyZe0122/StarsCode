import { t } from "./i18n";
import { element } from "./turn";

// This renderer never creates links, images or HTML from a message. Even a
// well-formed Markdown URL is only a piece of selectable, inert text.
const delimiters = /\\[\\*_~\x60[\]]|!?\[([^\]\n]{1,512})\]\(([^)\n]{1,2048})\)|\x60+|\*\*|__|~~|\*|_/g;

function inline(host: HTMLElement, text: string, depth = 0) {
  if (depth >= 4) return host.append(text);
  const scan = new RegExp(delimiters);
  let from = 0;
  for (let hit; (hit = scan.exec(text));) {
    const [token, label, address] = hit;
    if (token.startsWith("\\")) {
      host.append(text.slice(from, hit.index), token.slice(1));
    } else if (address) {
      host.append(text.slice(from, hit.index), element("bdi", label, "md-reference"));
      if (/^https?:\/\//i.test(address) && label !== address) host.append(" ", element("bdi", address, "md-address"));
    } else {
      const code = token[0] === "\x60";
      if (!code && (!text[scan.lastIndex]?.trim() || token[0] === "_" && /[a-z0-9]/i.test(text[hit.index - 1] ?? ""))) continue;
      const end = text.indexOf(token, scan.lastIndex);
      if (end <= scan.lastIndex || (!code && !text[end - 1].trim())) continue;
      const content = text.slice(scan.lastIndex, end);
      const node = element(code ? "code" : token === "~~" ? "s" : token.length === 2 ? "strong" : "em");
      if (code) node.textContent = content;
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

// Keep a stable source anchor per line. Only the unfinished line is reparsed
// as deltas arrive. A closing fence is meaningful only on a line of its own.
export class MarkdownReply {
  readonly body = element("div", "", "output-body");
  private pending = "";
  private line?: HTMLElement;
  private fence = "";
  private code?: HTMLElement;
  private sequence = "";
  private offset = 0;
  private blocks = 0;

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
        line.textContent = closing ? "" : value + (complete ? "\n" : "");
        if (closing && complete) delete this.code;
      } else if (marker && (marker[1][0] !== "\x60" || !marker[2].includes("\x60"))) {
        const pre = element("pre");
        pre.tabIndex = 0;
        pre.dataset.anchor = seq + "-code-" + this.blocks;
        const language = marker[2].trim().split(/\s/, 1)[0];
        if (/^[\w.+#-]{1,32}$/.test(language)) pre.setAttribute("aria-label", language + t(" 代码", " code"));
        const code = element("code");
        pre.append(code);
        line.replaceChildren(pre);
        if (complete) {
          this.blocks++;
          this.fence = marker[1];
          this.code = code;
        }
      } else if (value.trim()) {
        line.replaceChildren(block(value));
      } else line.replaceChildren();
      if (!complete) break;
      delete this.line;
      this.pending = "";
      pos = end + 1;
    }
    return first ?? this.line ?? this.body;
  }
}
