/** Original topology module prepared for integration with Pingway's frontend/API.
 * The supplied samples must come from path-aware probes, never global tier status.
 */
export type State = "up" | "degraded" | "down" | "unknown";
export interface Observation {
  state: State;
  observedAt: number; // Unix ms, completion time
  evidence?: string;
  rttMs?: number;
}
export interface Check {
  id: string;
  label: string;
  kind: "icmp" | "snmp-port" | "local";
  sourceIP?: string;
  target?: string | null;
  expectedGateway?: string | null;
  switchId?: string;
  ifIndex?: number | null;
  // A probe is only valid once all connection settings have been confirmed.
  enabled: boolean;
  maxAgeMs: number;
}
export interface Node {
  id: string;
  label: string;
  checks: string[];
  requires?: string[];
  rule?: "all" | "any";
}
export interface Topology {
  checks: Check[];
  nodes: Node[];
  paths: {id: string; label: string; vlan: number; sourceIP: string; subnet?: string; gateway: string | null; confirmed: boolean; stages: string[]; via?: string[]; group?: string}[];
  physical?: {chain: string[]; branches?: {from: string; to: string}[]};
  intervalMs?: number;
}
export interface Result {
  state: State;
  reason: string;
}
export function validateTopology(topology: Topology): void {
  const checkIDs = new Set<string>();
  for (const check of topology.checks) {
    if (!check.id || checkIDs.has(check.id) || !Number.isFinite(check.maxAgeMs) || check.maxAgeMs <= 0)
      throw new Error(`Invalid check: ${check.id}`);
    if (check.enabled && check.kind === "icmp" && (!check.target || !check.sourceIP))
      throw new Error(`Enabled ICMP check requires a source and target: ${check.id}`);
    if (check.enabled && check.kind === "snmp-port" && (!check.target || !check.switchId || !Number.isInteger(check.ifIndex) || (check.ifIndex ?? 0) <= 0))
      throw new Error(`Enabled SNMP check requires management IP and ifIndex: ${check.id}`);
    checkIDs.add(check.id);
  }
  const nodes = new Map(topology.nodes.map(n => [n.id, n]));
  if (nodes.size !== topology.nodes.length) throw new Error("Duplicate node ID");
  const seen = new Set<string>(); const visiting = new Set<string>();
  function visit(id: string) {
    if (visiting.has(id)) throw new Error(`Topology dependency cycle: ${id}`);
    if (seen.has(id)) return;
    const node = nodes.get(id);
    if (!node) throw new Error(`Unknown dependency: ${id}`);
    visiting.add(id);
    if (!node.checks.length) throw new Error(`Node requires evidence: ${id}`);
    for (const check of node.checks) if (!checkIDs.has(check)) throw new Error(`Unknown check: ${check}`);
    for (const dep of node.requires ?? []) visit(dep);
    visiting.delete(id); seen.add(id);
  }
  for (const id of nodes.keys()) visit(id);
  const paths = new Set<string>();
  for (const path of topology.paths) {
    if (paths.has(path.id) || !path.stages.length) throw new Error(`Invalid path: ${path.id}`);
    for (const stage of path.stages) if (!nodes.has(stage)) throw new Error(`Unknown stage: ${stage}`);
    paths.add(path.id);
  }
}
export function evaluateTopology(topology: Topology, observations: Readonly<Record<string, Observation>>, now=Date.now()): Record<string, Result> {
  validateTopology(topology);
  const checks = new Map(topology.checks.map(c => [c.id,c]));
  const nodes = new Map(topology.nodes.map(n => [n.id,n]));
  const resolved: Record<string, Result> = Object.create(null);
  function stateOf(id: string): State {
    const c = checks.get(id)!;
    const o = observations[id];
    if (!c.enabled || !o || !Number.isFinite(o.observedAt) || o.observedAt > now || now-o.observedAt > c.maxAgeMs) return "unknown";
    return o.state;
  }
  function compute(id: string): Result {
    if (resolved[id]) return resolved[id];
    const n = nodes.get(id)!;
    const states = n.checks.map(stateOf);
    const success = states.some(s => s === "up" || s === "degraded");
    const blockers = (n.requires ?? []).filter(dep => ["down","unknown"].includes(compute(dep).state));
    // Positive direct evidence wins even if a presumed prerequisite is unknown.
    // Failed dependency must never falsely diagnose equipment beyond it.
    const directPortDown = n.checks.some((cid,i) => checks.get(cid)?.kind === "snmp-port" && states[i] === "down");
    if (!success && !directPortDown && blockers.length)
      return resolved[id] = {state:"unknown",reason:`Upstream unavailable: ${blockers.join(", ")}`};
    if (n.rule === "any") {
      if (states.every(s => s === "down")) return resolved[id] = {state:"down",reason:"All probes failed"};
      if (states.every(s => s === "up")) return resolved[id] = {state:"up",reason:"All probes reachable"};
      if (success) return resolved[id] = {state:"degraded",reason:"At least one probe reachable"};
      return resolved[id] = {state:"unknown",reason:"Insufficient current measurements"};
    }
    if (states.includes("down")) return resolved[id] = {state:"down", reason:"Required probe failed"};
    if (states.includes("unknown")) return resolved[id] = {state:"unknown",reason:"Missing, disabled or stale measurement"};
    if (states.includes("degraded")) return resolved[id] = {state:"degraded",reason:"Probe degraded"};
    return resolved[id] = {state:"up",reason:"Required probes reachable"};
  }
  for (const node of topology.nodes) compute(node.id);
  for (const path of topology.paths) {
    const stages = path.stages.map(id => resolved[id]);
    // Report a confirmed upstream interruption as a path outage without
    // claiming that unreachable downstream devices have failed.
    function knownBlockedBy(id: string): string | undefined {
      if (resolved[id].state === "down") return id;
      if (resolved[id].state !== "unknown") return undefined;
      for (const dep of nodes.get(id)!.requires ?? []) {
        const failed = knownBlockedBy(dep);
        if (failed) return failed;
      }
    }
    const failed = path.stages.map(knownBlockedBy).find(Boolean);
    const endpoint = stages[stages.length - 1];
    const endpointReachable = endpoint.state === "up" || endpoint.state === "degraded";
    const intermediateIssue = stages.slice(0, -1).some(s => s.state !== "up");
    const state = !path.confirmed ? "unknown" : endpointReachable && intermediateIssue ? "degraded" : failed ? "down" : stages.some(s=>s.state==="unknown") ? "unknown" : stages.some(s=>s.state==="degraded") ? "degraded" : "up";
    resolved[`path:${path.id}`] = {state, reason: !path.confirmed ? "Gateway and route pending verification" : endpointReachable && intermediateIssue ? "Endpoint reachable; intermediate probe unavailable" : failed ? `Path unavailable at ${failed}` : state === "unknown" ? "Awaiting route-verified measurements" : "Aggregated path stages"};
  }
  return resolved;
}
