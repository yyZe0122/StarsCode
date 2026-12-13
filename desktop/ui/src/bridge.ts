import { invoke, type Channel } from "@tauri-apps/api/core";
import type * as Wire from "./types";

type Params<T> = { params: T };

export function connection_state({
  connection_changed,
}: { connection_changed?: Channel<Wire.ConnectionState> } = {}) {
  return invoke<Wire.ConnectionState>("connection_state", { connection_changed });
}

export function list_roots({ params }: Params<Wire.ListRootsParams>) {
  return invoke<Wire.ListRootsResult>("list_roots", { params });
}

export function root_view({ params }: Params<Wire.RootViewParams>) {
  return invoke<Wire.RootView>("root_view", { params });
}

export function root_history({ params }: Params<Wire.RootHistoryParams>) {
  return invoke<Wire.RootHistoryPage>("root_history", { params });
}

// Install the handler on a fresh channel before opening. Keep the returned ID
// for unsubscribe even if a reconnect changes the ID carried by later frames.
export function subscribe_open({
  params,
  subscription_frame,
}: Params<Wire.SubscribeParams> & { subscription_frame: Channel<Wire.SubscriptionFrame> }) {
  return invoke<Wire.RequestId>("subscribe_open", { params, subscription_frame });
}

// Only after applying an event or snapshot, use that frame's ID and sequence.
export function subscribe_applied({
  subscription_id,
  seq,
}: { subscription_id: Wire.RequestId; seq: Wire.Sequence }) {
  return invoke<void>("subscribe_applied", { subscription_id, seq });
}

export function unsubscribe({ subscription_id }: { subscription_id: Wire.RequestId }) {
  return invoke<void>("unsubscribe", { subscription_id });
}

export function start_turn({ params }: Params<Wire.StartTurnParams>) {
  return invoke<Wire.StartTurnResult>("start_turn", { params });
}

export function cancel_run({ params }: Params<Wire.RunParams>) {
  return invoke<void>("cancel_run", { params });
}

export function get_interaction({ params }: Params<Wire.InteractionParams>) {
  return invoke<Wire.InteractionDetail>("get_interaction", { params });
}

export function answer_approval({ params }: Params<Wire.ApprovalParams>) {
  return invoke<void>("answer_approval", { params });
}

export function answer_question({ params }: Params<Wire.QuestionParams>) {
  return invoke<void>("answer_question", { params });
}

export function prepare_handoff({ params }: Params<Wire.PrepareHandoffParams>) {
  return invoke<Wire.PreparedHandoff>("prepare_handoff", { params });
}

export function get_turn_handoff({ params }: Params<Wire.RunParams>) {
  return invoke<Wire.TurnHandoff | null>("get_turn_handoff", { params });
}
