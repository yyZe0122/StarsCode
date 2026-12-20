// Keep the address separate from the localized description. Receipt rows
// belong to their original controllers, including after a project change.
export type UpdateTarget =
  | { kind: "conversation" | "progress"; workspace: string; tree: string; mode?: "disconnected" | "ephemeral" }
  | { kind: "drafts"; key?: string }
  | { kind: "archive"; workspace?: string; row?: () => HTMLElement }
  | { kind: "providers"; row: () => HTMLElement }
  | { kind: "receipts"; workspace?: string; tree?: string; row?: () => HTMLElement | undefined };

export interface UpdateBlocker {
  location: string;
  reason: string;
  target?: UpdateTarget;
}
