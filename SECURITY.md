# Execution boundaries

Native `agent` mode executes tools directly with the current OS account's filesystem, process and network access. `read`, `write` and `edit` can use absolute paths outside the session workspace. Shell commands and MCP servers run with that access. Use an externally managed account or sandbox when OS isolation is required.

Native `plan` blocks file writes, shell and MCP in both the tool list and the execution entry point. Descendants inherit these restrictions, and explore tasks always use plan. Plan can contact providers and enabled web services. Persistent plan sessions save conversations and summaries locally. See [tool registry](internal/tools/registry.go).

For a [Stars workflow](docs/wiki/configuration.md#星链启动权限), **Strict read-only** requires enforcement. **Prefer read-only** uses Native plan mode when available. With Codex or Claude Code, read-only instructions still leave the model able to write files, use the shell and call MCP tools. This also applies to an exploration step run with an authorized execution profile. Check the warning for each model and the permissions of the supervisor as well as its workers.

Additional permissions require confirmation. The desktop can remember consent locally for the same project, workflow revisions, model connections and permission plan. It also remembers the last project you selected, including its path. Ephemeral mode keeps these choices in memory only. Remembered consent leaves tool approvals and human checkpoints in force. A template, its preset label or its prompt cannot grant access.

In both modes, `glob` and `grep` default to the session workspace and accept explicit absolute paths in non-isolated workspaces, following safe directory links and Windows junctions while detecting cycles and skipping special files. By default they prune `.git`, `.cache` and `node_modules`; explicit paths or `respect_gitignore: false` can inspect dependency or cache directories while `.git/objects` remains protected. Isolated worktrees stay strictly within the worktree root. See [workspace search](docs/wiki/tools.md#工作区搜索).

Disabled capabilities are omitted from the tool registry. The web switch governs built-in web tools and web child tasks. Shell and MCP networking follows OS permissions. See [configuration switches](docs/wiki/configuration.md).

Each tool call receives cancellation and a deadline. Shell and active MCP stdio teardown attempt to terminate and reap the managed process tree and report incomplete cleanup. A shell timeout applies to that call. Turn cancellation, active-time budget expiry or Engine shutdown stops new dispatch and starts one shared three-second grace period for process cleanup, partial output and tool-result saves, and lease release across the parent and all children. [Tool reference](docs/wiki/tools.md)

Session file I/O lock waits observe cancellation and deadlines. Appends recheck the context, lease and Store state after acquiring the lock. Each canceled operation still releases its turn lock. Recovery marks missing tail results as `outcome_unknown` and never replays the corresponding operations.

Healthy MCP connections are cached per session and server, including across child task continuation. Engine shutdown seals that cache and closes the connections concurrently. It closes the Store after all active writers have exited within the grace period and reports a teardown timeout if a writer remains. [Engine lifecycle](docs/wiki/architecture.md#错误与取消)

`read` accepts regular files. Both full scans within 8 MiB and paginated reads (including oversized files) compute and record a full-file SHA-256 write proof while verifying file metadata consistency. Each page fits the registry limit and a 32 KiB cap on serialized JSON.

The built-in `write` and `edit` tools recheck the raw bytes of existing files against a current-session proof or an explicit `expected_sha256`. When both are present, both must match. Proofs are kept in memory by the current Engine. A missing target with a proof causes a deletion conflict. A new `write` publishes exclusively, preserving a directory entry created first by a competing process. External editors and shell commands can still change existing files between the check and replacement.

Rules and skills are instruction text. Injection scanning and linked-file containment apply at their respective loading paths. Tool permissions are checked separately. Skill discovery bounds frontmatter reads to 1 MiB and scans the ID, name and description. Skill bodies and linked files also have a 1 MiB read limit. Suspicious phrases produce diagnostics, while invalid encoding and hidden control characters fail validation. Phrase scanning is not a security boundary. Remote pages and MCP responses are external task data.

Persistent Core commits task-tree events to the SQLite database at `<config>/platform/v2/core.db` using WAL. Separate private objects remain under `trees/`, including the input archives in `trees/<tree_id>/inputs/`. Native conversation messages and summaries are stored in plaintext under `<config>/platform/v2/native-sessions/`. The desktop can also keep unsent plain-text drafts in WebView storage across restarts in persistent mode. Ephemeral sessions never read or write that draft store. Provider requests include the context assembled by the engine. Persistent TUI diagnostics are appended to `<config>/starscode.log`. Treat the configuration directory and diagnostic output as private, including any historical `<config>/sessions/` or `<config>/core.db` data.

[Task notebooks](docs/wiki/database.md#任务记录与可见范围) are private to a conversation. Authorized models can receive excerpts or request pages. A handoff sends only the confirmed material. The new recipient cannot recover the original text from permission to receive a summary. Treat plans, notes and reports as model output. They cannot authorize actions or certify completion.

Before launching a workflow, check the [report recipient and text outputs](docs/wiki/installation.md#行星简报和文本产物). Sharing is selected by default when creating and running a new preset and is off by default for existing workflows. When enabled, the supervisor can receive short reports and read current, authorized inline text outputs by exact version. This does not grant file access or include path-based outputs, media or older attempts. Requirements you add go to the supervisor. Private records are omitted from general event streams and tool previews, but models may quote them in visible replies.

[Model prompts](docs/wiki/skills.md#模型提示词) can be sent to the model when they take effect. Preview is local. [Turn details](docs/wiki/installation.md#核对本轮模型与规则) show rule sources and delivery records. These records cannot establish whether a model followed the instructions. Project rules can also be shared through version control. Keep secrets out of prompts and drafts.

Quoting a Git diff line copies the visible text and its location into a chat draft, which can persist locally. Review it before sending. [Saved presets](docs/wiki/configuration.md#常用组合) can include model and role references, project identifiers and directory paths. Keep secrets out of preset names.

When [drawing](docs/wiki/installation.md#绘图预览与另存) is enabled, the chat model may call a separate service without a per-message switch. The drawing model receives the generated prompt, which can contain details from the conversation, and optionally the current image if selected by the tool. Check the dedicated model and its endpoint before starting a conversation. A drawing request may incur a separate charge.

Keep keys in environment variables, the configuration directory's `env`, or referenced files. Do not commit secrets or runtime data. Active turns use their existing snapshot. A later turn can pick up rotated credentials. Process environment variables take precedence over the local `env` file. Changing a bound connection’s address, actual model or authentication scope can prevent continuation. See [session bindings](docs/wiki/database.md#轮次绑定与规则记录). `starscode config validate` checks the main model and enabled-feature dependencies, reports other unavailable models without printing resolved credentials, and does not validate remote authentication. Review tool errors and logs before sharing them because external services can include their own diagnostic text.

## Windows desktop updates

[In-app updates](docs/wiki/installation.md#桌面应用内更新) require a stable Windows x64 release with an embedded update key, a verified per-user installation and its paired persistent Core. The app must run without elevation. It checks the configuration directory, WebView2 data directory and working directory so an update can reopen the same environment. A partial or unverifiable override disables updates.

By default, the app checks this repository’s GitHub Releases on the first eligible connection and hourly thereafter. It requests release metadata and the detached signature for a newer version, then downloads the checksums and installer in the background. **Check only** keeps the schedule and leaves downloading to you. **Manual** also disables automatic checks. These requests use no model credentials or conversation data. Attachment redirects are restricted to GitHub’s release asset host. Release notes appear as plain text.

The updater keeps settings and one verified installer per local profile. **Install and restart** requires your explicit confirmation for the verified version. The app checks for unfinished work, revalidates the release online and verifies a fresh copy before starting the installer. It checks again for work and unsaved changes before disconnecting. Only an idle, verified Core losing its last connection can skip the usual 60-second wait. The updater waits up to 90 seconds for Core to exit and never forces it to stop. See [recovery instructions](docs/wiki/faq.md#桌面更新暂停或失败) if replacement or restart fails.

The installed desktop app uses an embedded public key to verify the release version, notes and installer digest. The [independent release signature](docs/release.md#desktop-signing-setup) does not provide Windows Authenticode signing. Obtain the first installation from a trusted source. A compromised signing key or build system can undermine this protection.

## Reporting a vulnerability

Use GitHub's private vulnerability reporting for this repository when available. Include the affected version, OS, reproduction steps and expected boundary, with credentials and private conversation data removed.
