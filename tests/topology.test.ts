import {test} from "node:test";
import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import {evaluateTopology,validateTopology,type Topology,type Observation} from "../frontend/src/topology.ts";
const template:Topology=JSON.parse(readFileSync(new URL("../topology-config/example.json",import.meta.url),"utf8"));
const now=100000;
// Synthetic configuration only, distinct from the unconfirmed home config.
function fixture(){
  const t=structuredClone(template);
  for(const check of t.checks){
    check.enabled=true;
    if(check.kind==="icmp"){check.sourceIP ??="192.0.2.10";check.target ??="192.0.2.1";}
    if(check.kind==="snmp-port"){check.target="192.0.2.1";check.ifIndex=9;}
  }
  for(const p of t.paths){p.confirmed=true;p.gateway ??="192.0.2.1";}
  const o:Record<string,Observation>=Object.fromEntries(t.checks.map(c=>[c.id,{state:"up",observedAt:now}]));
  return {t,o};
}
test("real template validates and unverified routes are unknown",()=>{
  validateTopology(template);
  const result=evaluateTopology(template,{},now);
  assert.equal(result["path:vlan11"].state,"unknown");
  assert.equal(result["fiber13"].state,"unknown");
});
test("all paths healthy",()=>{
  const {t,o}=fixture();const r=evaluateTopology(t,o,now);
  for(const v of [11,12,101,102])assert.equal(r["path:vlan"+v].state,"up");
});
test("TRUE outage does not hide or mark 3BB down",()=>{
  const {t,o}=fixture();
  for(const v of [11,101]) for(const anchor of ["cf","google"])o[`vlan${v}-${anchor}`].state="down";
  const r=evaluateTopology(t,o,now);
  assert.equal(r["path:vlan11"].state,"down");
  assert.equal(r["path:vlan101"].state,"down");
  assert.equal(r["path:vlan12"].state,"up");
  assert.equal(r["path:vlan102"].state,"up");
});
test("fiber 1–3 outage masks downstream device failure attribution",()=>{
  const {t,o}=fixture();
  for(const id of ["fiber13","fiber32","switch3","switch2","ap3","vlan12-gateway","vlan12-cf","vlan12-google","vlan102-gateway","vlan102-cf","vlan102-google"])o[id].state="down";
  o.fiber32.state="unknown"; // no direct SNMP response across the cut
  const r=evaluateTopology(t,o,now);
  assert.equal(r.fiber13.state,"down");
  assert.equal(r.fiber32.state,"unknown");
  assert.equal(r.switch2.state,"unknown");
  assert.equal(r.ap3.state,"unknown");
  assert.equal(r["path:vlan102"].state,"down");
  assert.equal(r["path:vlan101"].state,"up");
});
test("fiber 3–2 outage leaves house 3 AP available",()=>{
  const {t,o}=fixture();
  for(const id of ["fiber32","switch2","vlan12-gateway","vlan12-cf","vlan12-google","vlan102-gateway","vlan102-cf","vlan102-google"])o[id].state="down";
  const r=evaluateTopology(t,o,now);
  assert.equal(r.ap3.state,"up");
  assert.equal(r.fiber32.state,"down");
  assert.equal(r.switch2.state,"unknown");
});
test("stale observations become unknown",()=>{
  const {t,o}=fixture();const r=evaluateTopology(t,o,now+60000);
  assert.equal(r["path:vlan11"].state,"unknown");
});
test("one external anchor failure degrades independently",()=>{
  const {t,o}=fixture();o["vlan102-cf"].state="down";
  const r=evaluateTopology(t,o,now);
  assert.equal(r["path:vlan102"].state,"degraded");
  assert.equal(r["path:vlan12"].state,"up");
});
test("positive reachability is evidence even when dependency is unknown",()=>{
  const {t,o}=fixture();delete o.fiber13;const r=evaluateTopology(t,o,now);
  assert.equal(r.switch3.state,"up");
});
test("dependency cycles rejected",()=>{
  const {t}=fixture(); t.nodes.find(n=>n.id==="monitor-host")!.requires=["switch2"];
  assert.throws(()=>validateTopology(t),/cycle/);
});

test("reachable Internet wins over intermediate ICMP failure",()=>{const {t,o}=fixture();o["vlan11-gateway"].state="down";assert.equal(evaluateTopology(t,o,now)["path:vlan11"].state,"degraded");});
test("positive SNMP down evidence does not require ping replies",()=>{const {t,o}=fixture();o.switch1.state="down";o.fiber13.state="down";assert.equal(evaluateTopology(t,o,now).fiber13.state,"down");});
