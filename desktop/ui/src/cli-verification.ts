import { t } from "./i18n";
import type { LocalCLI, OfficialCLICheckReport } from "./types";

export const reselectProgram = t("请在程序路径处重选已校验的原生 CLI。", "Choose a verified native CLI in the program path field.");
export const programCheckScope = t("此检查不验证登录、账号或模型权限。", "This check does not verify sign-in, account access or model access.");

export function programVerification(local: LocalCLI, product: OfficialCLICheckReport["product"]) {
  if (local.verification === "known_sha256") return t("原生程序校验通过，文件与已知 SHA-256 摘要一致。",
    "Native executable verified against a known SHA-256 digest.");
  if (local.verification === "windows_signature") return t("原生程序校验通过，已核实 Windows 发布者签名、CLI 身份和版本。",
    "Native executable verified by Windows publisher signature, CLI identity and version.");
  if (local.verification === "read_failed") return t("无法读取程序文件，请检查访问权限。", "Couldn’t read the executable. Check file permissions.");
  switch (local.state) {
    case "detected": return t("仅取得安装包声明的版本，未核实原生程序。", "Only the package version is available. The native executable is unverified.");
    case "missing":
      if (product === "codex") return t("未找到 Codex CLI。使用 npm 安装时，请指定原生 codex.exe，不能选 .cmd 或 .ps1 启动脚本。",
        "Codex CLI not found. For npm installs, select the native codex.exe. The .cmd and .ps1 launchers are unsupported.");
      if (product === "antigravity") return t("未找到 agy。仅安装桌面应用无法启动 CLI 对话。", "Couldn’t find agy. The desktop app alone can’t start CLI conversations.");
      return t("未找到所选 CLI，请核对安装和路径。", "Selected CLI not found. Check the installation and path.");
    case "unsafe": return t("程序路径或文件未通过安全检查，请核对位置、文件格式和执行权限。",
      "The path or file failed a safety check. Check the location, file format and execute permissions.");
    case "unsupported": return local.sha256 === "unsupported_platform"
      ? t("当前系统或架构不支持校验此程序。", "Verification is unavailable on this OS or architecture.")
      : t("此连接不支持程序校验。", "Program verification is unavailable for this connection.");
    case "unknown":
      if (local.sha256 === "mismatch") return product === "kimi-code"
        ? t("文件与 Kimi Code 的已知 SHA-256 摘要不符。", "The file does not match a known Kimi Code SHA-256 digest.")
        : t("未能核实文件来源或 CLI 身份。", "Couldn’t verify the file’s origin or CLI identity.");
      return t("未能核实程序或读取版本信息，请检查路径和访问权限。",
        "Couldn’t verify the program or read its version. Check the path and access permissions.");
  }
}
