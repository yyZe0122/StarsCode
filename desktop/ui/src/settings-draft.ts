import { openEdit, sensitiveText } from "./edit-queue";
export { sensitiveText } from "./edit-queue";
import { t } from "./i18n";
import type { ConfigView, Negotiated } from "./types";

export type RawFields = Record<string, string | boolean>;
type Field = HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement;
const controls = new WeakMap<Field, { key: string; private: boolean }>();
const suppliers = new WeakMap<HTMLElement, Field>();
const sections = new WeakMap<HTMLElement, { key: string; capture(): string; restore(data: string): void; private: boolean }>();
const originals = new WeakMap<HTMLElement, string>();

export function draftSection(root: HTMLElement, key: string, capture: () => string, restore: (data: string) => void, sensitive = true) {
  sections.set(root, { key, capture, restore, private: sensitive });
  root.classList.add("draft-section");
}

// Only fields explicitly registered by their editor can enter a local draft.
// Header names, references, environment values, URLs and arguments are volatile.
export function draftFields(fields: Record<string, Field>, privateFields: Record<string, Field> = {}) {
  for (const [key, field] of Object.entries(fields)) controls.set(field, { key, private: false });
  for (const [key, field] of Object.entries(privateFields)) controls.set(field, { key, private: true });
}

// A verified version picker supplies a path without registering its own
// installation ID as a second draft value.
export function suppliesField(control: HTMLElement, field: Field) {
  suppliers.set(control, field);
}

function each(root: HTMLElement, visit: (field: Field, key: string, sensitive: boolean) => void) {
  for (const tag of ["input", "textarea", "select"]) {
    root.querySelectorAll<Field>(tag).forEach(field => {
      const meta = controls.get(field);
      if (meta) visit(field, meta.key, meta.private || field.type === "password");
    });
  }
}

export function originalFields(root: HTMLElement) {
  each(root, (field, _key, sensitive) => { if (sensitive) originals.set(field, field.value); });
  root.querySelectorAll<HTMLElement>(".draft-section").forEach(section => {
    const part = sections.get(section)!;
    if (part.private) originals.set(section, part.capture());
  });
}

// A restored default or a different field's input must not silently fill
// an omitted destination, secret, command line or credential reference.
export function suppliedField(target: EventTarget | null, missing: Set<string>) {
  if (!(target instanceof HTMLElement) || !missing.size) return;
  const input = suppliers.get(target) ?? target as Field;
  const field = controls.get(input);
  if (field && input.value) missing.delete(field.key);
  const section = target.closest<HTMLElement>(".draft-section");
  if (section) {
    const part = sections.get(section)!;
    if (part.capture() && part.capture() !== originals.get(section)) missing.delete(part.key);
  }
}

export function captureFields(root: HTMLElement, extra: RawFields = {}, baseline?: RawFields) {
  const raw: RawFields = { ...extra };
  const safe: RawFields = {};
  const omitted: string[] = [];
  function add(key: string, value: string | boolean, sensitive: boolean) {
    if (baseline && value === baseline[key]) return;
    raw[key] = value;
    if (sensitive || typeof value === "string" && sensitiveText(value)) {
      omitted.push(key);
    } else safe[key] = value;
  }
  for (const [key, value] of Object.entries(extra)) add(key, value, false);
  each(root, (field, key, sensitive) => {
    if (!baseline && sensitive && field.value === originals.get(field)) {
      raw[key] = field.value;
      return;
    }
    add(key, field.type === "checkbox" ? (field as HTMLInputElement).checked : field.value, sensitive);
  });
  root.querySelectorAll<HTMLElement>(".draft-section").forEach(section => {
    const part = sections.get(section)!;
    const value = part.capture();
    if (!part.private || value !== originals.get(section) && !!value) add(part.key, value, part.private);
  });
  if (omitted.length) safe.omitted = JSON.stringify(omitted);
  return { raw, safe, missing: !!omitted.length };
}

export function hydrateFields(root: HTMLElement, raw: RawFields) {
  const omitted = new Set<string>(typeof raw.omitted === "string" ? JSON.parse(raw.omitted) : []);
  each(root, (field, key) => {
    if (!Object.hasOwn(raw, key) || omitted.has(key)) return;
    const value = raw[key];
    if (field.type === "checkbox" && typeof value === "boolean") (field as HTMLInputElement).checked = value;
    else if (typeof value === "string") {
      field.value = value;
      // Refresh the choice caption without bubbling an edit to the form.
      if (field.hidden) field.dispatchEvent(new Event("input"));
    }
  });
  root.querySelectorAll<HTMLElement>(".draft-section").forEach(section => {
    const part = sections.get(section)!;
    const value = raw[part.key];
    if (typeof value === "string" && !omitted.has(part.key)) part.restore(value);
  });
}

export function configEdit<T>(ack: Negotiated, workspace: string, view: Pick<ConfigView, "active_file" | "saved_revision">, kind: string, id: string) {
  return openEdit<T>({ workspace, scope: view.active_file ?? "config", kind, id,
    persistent: ack.mode === "persistent", resource: "config", location: [t("设置", "Settings"), workspace, kind, id].filter(Boolean).join(" · ") },
  view.saved_revision);
}
