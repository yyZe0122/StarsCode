import { t } from "./i18n";
import type { OfficialDriver, PresetId, ProviderView } from "./types";

// Keep these exact strings in step with Core's ModelListPreset. A custom
// endpoint must never be promoted to a preset by URL normalization.
export const presets = {
  "openai-responses": { name: "OpenAI · Responses", protocol: "openai-responses", baseURL: "https://api.openai.com" },
  "openai-chat": { name: "OpenAI · Chat Completions", protocol: "openai-chat", baseURL: "https://api.openai.com" },
  anthropic: { name: "Anthropic · Messages", protocol: "anthropic-messages", baseURL: "https://api.anthropic.com" },
  gemini: { name: "Google Gemini API", protocol: "gemini-generate-content", baseURL: "https://generativelanguage.googleapis.com" },
  deepseek: { name: "DeepSeek", protocol: "openai-chat", baseURL: "https://api.deepseek.com/v1" },
} as const;

export function presetFor(provider: ProviderView): PresetId | undefined {
  const opts = provider.options;
  if (!opts || opts.url_redacted || provider.type || opts.completionPath || opts.anthropicVersion || opts.responseFormat
    || Object.keys(opts.headers ?? {}).length) return;
  return (Object.keys(presets) as PresetId[]).find(id =>
    provider.protocol === presets[id].protocol && opts.baseURL === presets[id].baseURL);
}

// Match Core's normalizeProtocol for model capabilities. Account discovery
// still requires the exact preset checked above.
export function httpProtocol(provider: ProviderView) {
  const raw = (provider.protocol?.trim() || provider.type?.trim() || "openai-chat").toLowerCase();
  if (["openai-responses", "openai", "responses"].includes(raw)) return "openai-responses";
  if (["openai-chat", "openai-chat-completions", "chat-completions", "openai-compatible", "openai-compat",
    "ollama", "lmstudio", "llamacpp", "vllm", "litellm"].includes(raw)) return "openai-chat";
  if (["anthropic", "anthropic-compatible", "claude"].includes(raw)) return "anthropic-messages";
  if (["gemini", "google", "google-generative-ai"].includes(raw)) return "gemini-generate-content";
  return raw;
}

export const officialPrograms: Record<OfficialDriver, string> = {
  codex: "codex", claude: "claude", acp: "", antigravity: "agy",
};

export const acpProducts = {
  "kimi-code": "Kimi Code",
} as const;

export const officialProducts = {
  codex: "Codex",
  claude: "Claude Code",
  antigravity: "Antigravity CLI · Gemini",
  ...acpProducts,
  "local-command": t("其他 ACP 程序", "Other ACP program"),
} as const;

export type OfficialProduct = keyof typeof officialProducts;

export function productFor(provider: ProviderView) {
  return provider.driver === "acp" ? provider.acp_profile : provider.driver;
}

// HTTP examples are a small selection from internal/modelcatalog/data/models.json.
// CLI names are product-specific, including the whole Kimi managed alias.
const suggestions: Record<PresetId | OfficialProduct, readonly string[]> = {
  "openai-responses": ["gpt-5.5", "gpt-5.4", "gpt-5.4-mini"],
  "openai-chat": ["gpt-5.4", "gpt-5.4-mini", "gpt-4.1"],
  anthropic: ["claude-sonnet-5", "claude-opus-5", "claude-haiku-4-5"],
  gemini: ["gemini-3.5-flash", "gemini-3.5-flash-lite", "gemini-3.1-pro-preview"],
  deepseek: ["deepseek-v4-flash", "deepseek-v4-pro"],
  codex: ["gpt-6.2-sol", "gpt-6-luna"],
  claude: ["sonnet", "opus", "haiku"],
  "kimi-code": ["kimi-code/kimi-for-coding"],
  "local-command": ["@default"],
  // https://antigravity.google/docs/cli/headless/#select-a-model-effort-or-agent
  antigravity: ["gemini-4-neon-medium", "gemini-4-neon-high", "gemini-4-neon-xhigh", "gemini-4-carbon-medium"],
};

export function localModels(id: PresetId | OfficialProduct): readonly string[] {
  return suggestions[id];
}
