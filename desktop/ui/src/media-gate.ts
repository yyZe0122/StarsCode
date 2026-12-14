import { supportsVideoInput, videoMime, type InteractionDetail, type MediaRef, type Negotiated } from "./types";
import type { WorkflowSnapshot } from "./workflow-stream";

type Approval = Extract<InteractionDetail, { kind: "approval" }>;
interface Item { ref: MediaRef; label: string; generated: boolean }

// B4 establishes provenance, never a media ID. The caller has already
// checked the current pending item and its entire admission lineage.
export function gateMedia(detail: Approval, workspace: string, ack: Negotiated, view?: WorkflowSnapshot): Item[] | undefined {
  const { tree_id, task_id, run_id, id, lineage, media = [] } = detail;
  const canVideo = supportsVideoInput(ack);
  const current = view && view.instance_id === ack.instance_id && view.workspace === workspace && view.tree_id === tree_id
    && BigInt(view.state_seq) >= BigInt(id) ? view : undefined;
  const gate = current?.state.in_flight && current.nodes.get(current.state.in_flight);
  if (!media.length && (!gate || gate.interaction_id !== id || !ack.capabilities.includes("media_read"))) return [];
  if (task_id !== tree_id || lineage.length !== 1 || !ack.capabilities.includes("media_read")
    || media.some(ref => ref.tree_id !== tree_id || ref.workspace_key !== media[0].workspace_key
      || videoMime(ref.mime) && !canVideo)) return;
  if (!current) {
    return media.map((ref, i) => ({ ref, generated: false, label: (videoMime(ref.mime) ? "待审视频 " : "待审图片 ") + (i + 1) }));
  }
  const { state, nodes, graph } = current;
  if (!gate || current.pending || state.run_id !== run_id || gate.status !== "waiting" || gate.interaction_id !== id
    || gate.run_id !== run_id || gate.task_id !== task_id || gate.admission_seq !== lineage[0].admission_seq) return;
  const target = graph.nodes.find(n => n.node_id === gate.node_id);
  if (target?.kind !== "human_gate") return;

  // Core sorts by input port before filtering video for this connection.
  // Equal digests and fan-out are legal. Never join by digest alone.
  const inputs = (gate.inputs ?? []).filter(i => i.modality === "image" || i.modality === "video" && canVideo)
    .sort((a, b) => a.input_port < b.input_port ? -1 : a.input_port > b.input_port ? 1 : 0);
  if (inputs.length !== media.length) return;
  const items: Item[] = [];
  let videoSeed: MediaRef | undefined;
  for (const [index, input] of inputs.entries()) {
    const ref = media[index];
    const video = videoMime(ref.mime);
    if (video !== (input.modality === "video")) return;
    // A planet forwards the original video, even when multiple producers
    // reach the gate. Each generated image has its own publication ID.
    if (video) {
      videoSeed ??= ref;
      if (ref.media_id !== videoSeed.media_id || ref.mime !== videoSeed.mime || ref.duration_ms !== videoSeed.duration_ms
        || ref.bytes !== videoSeed.bytes || ref.sha256 !== videoSeed.sha256) return;
    }
    if (inputs.slice(0, index).some((prior, i) =>
      ((video && prior.modality === "video") || (prior.node_id === input.node_id && prior.attempt_no === input.attempt_no))
        !== (ref.media_id === media[i].media_id))) return;
    const source = nodes.get(input.node_id);
    const producer = graph.nodes.find(n => n.node_id === input.node_id);
    const output = source?.outputs?.find(o => o.port_id === input.output_port);
    if (!producer || producer.kind === "human_gate" || !source?.valid || source.output_attempt_no !== input.attempt_no
      || !output || output.modality !== input.modality || output.type_id !== input.type_id
      || output.bytes !== input.bytes || output.sha256 !== input.sha256
      || ref.bytes !== input.bytes || ref.sha256 !== input.sha256
      || !target.inputs?.some(p => p.port_id === input.input_port && p.type_id === input.type_id && p.modality === input.modality)
      || !producer.outputs?.some(p => p.port_id === input.output_port && p.type_id === input.type_id && p.modality === input.modality)
      || !graph.edges.some(e => e.kind === "artifact" && e.from === input.node_id && e.to === gate.node_id
        && e.input_port === input.input_port && e.output_port === input.output_port)) return;
    const generated = producer.kind === "planet" && !video;
    if (producer.kind === "planet" && source.attempt_no !== input.attempt_no || generated && ref.mime !== "image/webp") return;
    const label = (generated ? "行星生成图" : producer.kind === "planet" ? "行星转交视频" : "恒星种子") + " · " + input.node_id + "." + input.output_port
      + " 第 " + input.attempt_no + " 次 → " + gate.node_id + "." + input.input_port;
    items.push({ ref, label, generated });
  }
  return items;
}
