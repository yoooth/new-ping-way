import { h, clear } from "./util";
import { evaluateTopology, type Observation, type Result, type State, type Topology } from "./topology";
import "./topology.css";

interface Statistics { count: number; unknown: number; lossPct?: number; avgRttMs?: number }
interface Snapshot {
  configured: boolean;
  config?: Topology;
  observations?: Record<string, Observation>;
  statistics?: Record<string, Statistics>;
  now?: number;
}
const labels: Record<State, string> = { up: "Up", down: "Down", degraded: "Degraded", unknown: "Unknown" };
function badge(state: State) {
  return h("span", {class: "topo-badge", "data-state":state}, h("span",{class:"topo-dot"}), labels[state]);
}
function displayNumber(value: number | undefined, suffix: string) {
  return value == null ? "—" : value.toFixed(1) + suffix;
}
export function mountTopology(root: HTMLElement): () => void {
  root.classList.add("topology");
  const status = h("span", {class:"topo-update", role:"status"}, "Loading…");
  const body = h("div", {class:"topo-body"});
  root.append(h("div",{class:"topo-title"},h("div",{},h("h1",{},"Network topology"), h("p",{},"Independent Internet paths and physical link health")),status),body);
  let stopped = false, inFlight = false;
  let abort: AbortController | undefined;
  function render(snap: Snapshot) {
    const t = snap.config;
    if (!snap.configured || !t) {
      clear(body).append(h("section",{class:"topo-panel"},h("h2",{},"Topology not configured"),h("p",{},"Set TOPOLOGY_FILE to your JSON configuration and restart Pingway. The original dashboard remains available.")));
      return;
    }
    const now = snap.now ?? Date.now();
    const obs = snap.observations ?? {};
    const results = evaluateTopology(t,obs,now);
    const nodes = new Map(t.nodes.map(n => [n.id,n]));
    const checks = new Map(t.checks.map(c => [c.id,c]));
    const state = (id: string): Result => results[id] ?? {state:"unknown",reason:"Missing evidence"};
    const title = (id: string) => nodes.get(id)?.label ?? id;
    const tile = (id: string, compact = false) => {
      const n = nodes.get(id);
      const r = state(id);
      const ch = n?.checks.map(cid => checks.get(cid)).find(c => c?.target);
      const isPort = n?.checks.some(cid => checks.get(cid)?.kind === "snmp-port");
      return h("div",{class:"topo-node"+(compact?" compact":""), "data-state":r.state, title:r.reason},
        h("div",{class:"topo-node-title"},title(id)),badge(r.state),
        h("small",{},isPort ? "SFP port · SNMP" : ch?.target ?? "Reachability"));
    };
    const physical = t.physical;
    const physicalPanel = h("section",{class:"topo-panel"},
      h("div",{class:"topo-section-head"}, h("h2",{},"Physical network"), h("span",{class:"topo-muted"},"Fiber state from SNMP; missing evidence is Unknown")));
    if (physical?.chain.length) {
      const chain = h("div",{class:"topo-chain"});
      for (const id of physical.chain) {
        const col = h("div",{class:"topo-chain-col"},tile(id));
        for (const b of physical.branches ?? []) if (b.from === id) col.append(h("div",{class:"topo-branch"},tile(b.to,true)));
        chain.append(col);
      }
      physicalPanel.append(chain);
    } else {
      physicalPanel.append(h("div",{class:"topo-node-grid"},...t.nodes.map(n=>tile(n.id))));
    }
    const pathPanel = h("section",{class:"topo-panel"},
      h("div",{class:"topo-section-head"},h("h2",{},"Internet paths"),h("span",{class:"topo-muted"},"Source-bound ICMP · 5 min statistics")));
    const groups = new Map<string, typeof t.paths>();
    for (const p of t.paths) {
      const name = p.group ?? "Paths";
      const group = groups.get(name) ?? [];
      group.push(p); groups.set(name,group);
    }
    const lanes = h("div",{class:"topo-lanes"});
    for (const [name,paths] of groups) {
      const lane = h("div",{class:"topo-lane"},h("h3",{},name));
      paths.sort((a,b)=>b.vlan-a.vlan);
      for (const p of paths) {
        const result = state("path:"+p.id);
        const card = h("article",{class:"topo-path", "data-state":result.state},
          h("div",{class:"topo-path-head"},h("div",{},h("strong",{},p.label), h("span",{class:"topo-source"}, "VLAN "+p.vlan+" · "+(p.subnet ? p.subnet+" · " : "")+"src "+p.sourceIP)),badge(result.state)),
          h("div",{class:"topo-via"},...(p.via ?? p.stages.map(title)).map((v,i)=>h("span",{},i>0?h("span",{class:"topo-arrow"},"→"):null,v))),
          h("div",{class:"topo-stages"},...p.stages.map(id=>{
            const n = nodes.get(id);
            const r = state(id);
            const summaries = (n?.checks ?? []).map(cid => {
              const c = checks.get(cid);
              const o = obs[cid];
              const stat = snap.statistics?.[cid];
              const observedState = c?.enabled && o && now - o.observedAt <= c.maxAgeMs && now >= o.observedAt ? o.state : "unknown";
              return h("div",{class:"topo-probe-mini"},
                h("span",{class:"topo-dot", "data-state":observedState}),
                h("span",{class:"topo-probe-target"},c?.target ?? c?.label ?? cid),
                h("span",{class:"topo-metric",title:"Latest RTT"},displayNumber(observedState==="unknown"?undefined:o?.rttMs," ms")),
                h("span",{class:"topo-metric",title:"5-minute packet loss"},displayNumber(stat?.lossPct,"%")));
            });
            return h("div",{class:"topo-stage"},h("div",{class:"topo-stage-title"},title(id),badge(r.state)),...summaries);
          })),
          h("footer",{class:"topo-path-foot"},h("span",{},"Next hop: "+(p.gateway || "Not configured")),h("span",{},result.reason)));
        lane.append(card);
      }
      lanes.append(lane);
    }
    pathPanel.append(lanes);
    const existingDetails = body.querySelector<HTMLDetailsElement>("details");
    const details = existingDetails ?? h("details",{class:"topo-panel"},h("summary",{},"Probe details"));
    const table = h("div",{class:"topo-table-wrap"},h("table",{class:"topo-table"},
        h("thead",{},h("tr",{},...["Check","Source","Target","Status","RTT","Loss (5 min)","Evidence"].map(s=>h("th",{},s)))),
        h("tbody",{},...t.checks.map(c=>{
          const o = obs[c.id];
          const st: State = c.enabled && o && now>=o.observedAt && now-o.observedAt<=c.maxAgeMs ? o.state : "unknown";
          const stats = snap.statistics?.[c.id];
          return h("tr",{},h("td",{},c.label),h("td",{class:"mono"},c.sourceIP ?? "—"),h("td",{class:"mono"},c.target ?? "—"),h("td",{},badge(st)),h("td",{},displayNumber(st==="unknown"?undefined:o?.rttMs," ms")),h("td",{},displayNumber(stats?.lossPct,"%")),h("td",{},!c.enabled?"Not configured":st==="unknown"&&o?.state!=="unknown"?"Waiting for a fresh sample":o?.evidence??"Waiting for measurement"));
        }))));
    const priorTable = details.querySelector(".topo-table-wrap");
    if (priorTable) priorTable.replaceWith(table); else details.append(table);
    if (existingDetails && body.children.length === 3) {
      body.children[0].replaceWith(physicalPanel);
      body.children[1].replaceWith(pathPanel);
    } else {
      clear(body).append(physicalPanel,pathPanel,details);
    }
  }
  async function refresh() {
    if (stopped || inFlight) return;
    inFlight = true;
    abort = new AbortController();
    const timeout = window.setTimeout(()=>abort?.abort(),8000);
    try {
      const response = await fetch("/api/topology",{cache:"no-store",signal:abort.signal});
      if (!response.ok) throw new Error("HTTP "+response.status);
      const snap = await response.json() as Snapshot;
      if (stopped) return;
      render(snap);
      status.textContent = snap.configured ? "Updated "+new Date(snap.now ?? Date.now()).toLocaleTimeString() : "Not configured";
      status.classList.remove("topo-error");
    } catch {
      if (stopped) return;
      // Remove stale green state rather than presenting an old snapshot as live.
      status.textContent = "Connection unavailable";
      status.classList.add("topo-error");
      clear(body).append(h("section",{class:"topo-panel"},h("h2",{},"Monitoring data unavailable"),h("p",{},"Retrying automatically. All current statuses are unknown.")));
    } finally {
      window.clearTimeout(timeout);
      inFlight=false;
    }
  }
  void refresh();
  const timer = window.setInterval(refresh,5000);
  return ()=>{stopped=true; window.clearInterval(timer); abort?.abort();};
}
