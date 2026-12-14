import { element } from "./turn";
import "./appearance.css";

const key = "starscode.appearance";
const themes = { system: "跟随系统", light: "浅色", dark: "深色" };
const uiFonts = {
  system: "系统默认", segoe: "Segoe UI", yahei: "Microsoft YaHei UI", deng: "DengXian",
  noto: "Noto Sans SC", source: "Source Han Sans SC", inter: "Inter",
};
const codeFonts = {
  system: "系统默认", cascadia: "Cascadia Code", mono: "Cascadia Mono", consolas: "Consolas",
  jetbrains: "JetBrains Mono", fira: "Fira Code", courier: "Courier New",
};
const sizes = [14, 15, 16, 17, 18, 19, 20];
const spacing = [1.4, 1.5, 1.6, 1.7, 1.8, 1.9, 2];
const defaults = { theme: "system", ui: "system", code: "system", size: 16, line: 1.7 } as const;

function choice<T extends Record<string, string>>(options: T, value: unknown): keyof T & string {
  return typeof value === "string" && Object.hasOwn(options, value) ? value : "system";
}

function preferences(data: unknown) {
  const source = data && typeof data === "object" ? data as Record<string, unknown> : {};
  return {
    theme: choice(themes, source.theme),
    ui: choice(uiFonts, source.ui),
    code: choice(codeFonts, source.code),
    size: sizes.find(n => n === source.size) ?? defaults.size,
    line: spacing.find(n => n === source.line) ?? defaults.line,
  };
}

export function createAppearance(page: HTMLElement) {
  const root = document.documentElement;
  const system = matchMedia("(prefers-color-scheme: dark)");
  const status = element("p");
  status.setAttribute("role", "status");
  let value = preferences(defaults);
  try {
    value = preferences(JSON.parse(localStorage.getItem(key) ?? "null"));
  } catch {
    status.textContent = "无法读取本机偏好，已使用默认外观。";
  }

  function applyTheme() {
    root.dataset.theme = value.theme === "system" ? (system.matches ? "dark" : "light") : value.theme;
  }
  function apply() {
    applyTheme();
    root.style.fontSize = value.size + "px";
    root.style.setProperty("--leading", String(value.line));
    if (value.ui === "system") root.style.removeProperty("--ui");
    else root.style.setProperty("--ui", '"' + uiFonts[value.ui] + '", var(--ui-default)');
    if (value.code === "system") root.style.removeProperty("--mono");
    else root.style.setProperty("--mono", '"' + codeFonts[value.code] + '", var(--mono-default)');
  }
  apply();
  system.addEventListener("change", applyTheme);

  const group = element("fieldset");
  group.append(element("legend", "主题"));
  for (const [id, text] of Object.entries(themes)) {
    const label = element("label");
    const radio = element("input");
    radio.type = "radio";
    radio.name = "theme";
    radio.value = id;
    radio.checked = value.theme === id;
    const preview = element("span", "", "theme-preview");
    preview.dataset.theme = id;
    preview.append(element("i"), element("i"));
    label.append(radio, preview, text);
    group.append(label);
  }
  function select(label: string, entries: Record<string, string>, selected: string | number) {
    const field = element("label", label, "appearance-field");
    const menu = element("select");
    for (const [id, name] of Object.entries(entries)) menu.add(new Option(name, id));
    menu.value = String(selected);
    field.append(menu);
    fonts.append(field);
    return menu;
  }
  const fonts = element("div", "", "appearance-fonts");
  const ui = select("界面字体", uiFonts, value.ui);
  const code = select("代码字体", codeFonts, value.code);
  const size = select("基础字号", Object.fromEntries(sizes.map(n => [n, n + " px"])), value.size);
  const line = select("行距", Object.fromEntries(spacing.map(n => [n, n.toFixed(1) + " 倍"])), value.line);
  const sample = element("section", "", "appearance-sample");
  sample.append(element("strong", "StarsCode"), element("p", "在这里预览对话文字和代码。"),
    element("code", 'const project = "StarsCode"'));
  const reset = element("button", "恢复默认外观", "quiet");
  page.append(group, element("h3", "字体与排版"), fonts,
    element("p", "仅使用本机已安装的字体，缺少时使用系统默认字体。"), sample, reset, status);

  function save() {
    apply();
    try {
      localStorage.setItem(key, JSON.stringify(value));
      status.textContent = "外观已保存到本机。";
    } catch {
      status.textContent = "本机存储不可用，外观仅在本次打开时生效。";
    }
  }
  page.onchange = () => {
    const theme = group.querySelector<HTMLInputElement>("input:checked")!.value;
    value = preferences({ theme, ui: ui.value, code: code.value, size: Number(size.value), line: Number(line.value) });
    save();
  };
  reset.onclick = () => {
    value = preferences(defaults);
    group.querySelector<HTMLInputElement>('input[value="system"]')!.checked = true;
    ui.value = code.value = "system";
    size.value = String(value.size);
    line.value = String(value.line);
    save();
  };
}
