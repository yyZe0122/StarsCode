// Paint ranges, never split the source into spans. A StaticRange stops at
// the old end even if the next frame appends to the very same Text node.
type Registry = Pick<Map<string, Highlight>, "set" | "delete">;
const highlights = typeof CSS !== "undefined" && CSS.highlights as HighlightRegistry & Registry;
const shades = ["reply-ink-1", "reply-ink-2", "reply-ink-3", "reply-ink-4", "reply-ink-5"];
const lifetime = 150;

export class ReplyFlow {
  private tail?: HTMLElement;
  private arrivals: { range: StaticRange; at: number }[] = [];
  private frame?: number;

  show(node: Text | undefined, added: string, at: number) {
    // Keep presentation classes off parsed inline spans, so equal spans
    // retain their identity when the line grows past a link or emphasis.
    const host = node?.parentElement?.closest<HTMLElement>("p, li, blockquote, h1, h2, h3, h4, h5, h6, td, th, .md-line");
    if (this.tail !== host) {
      this.tail?.classList.remove("stream-tail");
      delete this.tail;
      if (host) {
        host.classList.add("stream-tail");
        this.tail = host;
      }
    }
    // Markdown punctuation can reinterpret earlier characters. Only tint
    // literal new text with a proven match at the visible end of the reply.
    const now = performance.now();
    if (!highlights || !node || now - at >= lifetime || added.length > 48 || !added.trim() || !node.data.endsWith(added)
      || !matchMedia("(prefers-reduced-motion: no-preference)").matches) return;
    const range = new StaticRange({ startContainer: node, endContainer: node,
      startOffset: node.length - added.length, endOffset: node.length });
    this.arrivals.push({ range, at });
    this.draw(now);
  }

  private draw(now: number) {
    if (!highlights) return;
    const bands = shades.map(() => [] as StaticRange[]);
    this.arrivals = this.arrivals.filter(({ range, at }) => {
      if (now - at >= lifetime || !range.startContainer.isConnected || range.endOffset > (range.endContainer as Text).length) return false;
      bands[Math.floor(Math.max(0, now - at) * shades.length / lifetime)].push(range);
      return true;
    });
    bands.forEach((ranges, i) => {
      if (ranges.length) highlights.set(shades[i], new Highlight(...ranges));
      else highlights.delete(shades[i]);
    });
    if (this.frame !== undefined || !this.arrivals.length) return;
    const id = this.frame = requestAnimationFrame(() => {
      if (this.frame !== id) return;
      delete this.frame;
      this.draw(performance.now());
    });
  }

  clear() {
    this.tail?.classList.remove("stream-tail");
    delete this.tail;
    if (this.frame !== undefined) {
      cancelAnimationFrame(this.frame);
      delete this.frame;
      this.arrivals = [];
      if (highlights) for (const shade of shades) highlights.delete(shade);
    }
  }
}
