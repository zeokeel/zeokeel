// 真实 Edge 睡眠标签页验证（ADR-515，手动运行，不进 CI）：后台标签页睡眠后，按插件 wakeTab 的同一顺序
// （附加调试器 → 隔离环境探测 → Page.setWebLifecycleState active → 再探测）唤醒，并检查员工填写的内容与前台标签页不受影响。
// 前提：已装 Microsoft Edge，策略目录（Linux：/etc/opt/edge/policies/managed/）里放
//   {"SleepingTabsEnabled": true, "SleepingTabsTimeout": 30}
// 运行：xvfb-run -a node browser-extension/scripts/edge-sleep-check.mjs browser-extension [/usr/bin/microsoft-edge]
import http from "node:http";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { spawn } from "node:child_process";

const EXT = path.resolve(process.argv[2] || "browser-extension");
const EDGE = process.argv[3] || "/usr/bin/microsoft-edge";
const log = (...a) => console.log(new Date().toISOString().slice(11, 19), ...a);
let lastPing = 0, pings = 0;
const server = http.createServer((req, res) => {
  if (req.url.startsWith("/ping")) { lastPing = Date.now(); pings++; res.end("ok"); return; }
  res.writeHead(200, { "content-type": "text/html; charset=utf-8" });
  res.end(`<!doctype html><title>睡眠测试</title><input id=n value="员工填写的内容"><script>
    window.__ev=[];document.addEventListener("freeze",()=>__ev.push("freeze"));document.addEventListener("resume",()=>__ev.push("resume"));
    setInterval(()=>fetch("/ping").catch(()=>{}),1000);</script>`);
});
await new Promise((r) => server.listen(0, "127.0.0.1", r));
const origin = "http://127.0.0.1:" + server.address().port;

const udd = fs.mkdtempSync(path.join(os.tmpdir(), "zk-edge-"));
const edge = spawn(EDGE, ["--user-data-dir=" + udd, "--remote-debugging-port=0", "--no-first-run", "--no-default-browser-check", ...(process.getuid && process.getuid() === 0 ? ["--no-sandbox"] : []),
  "--disable-features=DisableLoadExtensionCommandLineSwitch", "--load-extension=" + EXT, "--disable-extensions-except=" + EXT, "about:blank"], { stdio: "ignore" });
let port;
for (let i = 0; i < 100 && !port; i++) { await new Promise((r) => setTimeout(r, 200)); try { port = fs.readFileSync(path.join(udd, "DevToolsActivePort"), "utf8").split("\n")[0]; } catch {} }
const ver = await (await fetch(`http://127.0.0.1:${port}/json/version`)).json();
log("浏览器", ver.Browser);
const ws = new WebSocket(ver.webSocketDebuggerUrl);
await new Promise((r) => ws.addEventListener("open", r));
let seq = 0; const waiters = new Map(); const targets = new Map();
ws.addEventListener("message", (m) => { const d = JSON.parse(m.data); if (d.id && waiters.has(d.id)) { waiters.get(d.id)(d); waiters.delete(d.id); } if (d.method === "Target.targetCreated" || d.method === "Target.targetInfoChanged") targets.set(d.params.targetInfo.targetId, d.params.targetInfo); });
const send = (method, params = {}, sessionId) => new Promise((r) => { const id = ++seq; waiters.set(id, r); ws.send(JSON.stringify({ id, method, params, sessionId })); });
await send("Target.setDiscoverTargets", { discover: true });
let sw;
for (let i = 0; i < 50 && !sw; i++) { await new Promise((r) => setTimeout(r, 200)); sw = [...targets.values()].find((t) => t.type === "service_worker" && t.url.includes("service-worker.js")); }
if (!sw) { log("没有找到插件 Service Worker（--load-extension 可能被禁用）", [...targets.values()].map((t) => t.type + " " + t.url)); process.exit(2); }
const { result: { sessionId } } = await send("Target.attachToTarget", { targetId: sw.targetId, flatten: true });
// 工具函数装进 Service Worker 全局（与插件同一 realm、同一 chrome.debugger）。
const setup = `(async()=>{
  self.P=(f)=>new Promise((res,rej)=>f((v)=>chrome.runtime.lastError?rej(new Error(chrome.runtime.lastError.message)):res(v)));
  self.T=(p,ms)=>Promise.race([p,new Promise((_,rej)=>setTimeout(()=>rej(new Error("超时")),ms))]);
  self.cmd=(id,m,p)=>P((d)=>chrome.debugger.sendCommand({tabId:id},m,p||{},d));
  self.probe=async(id)=>{const t0=Date.now();try{await T((async()=>{const tr=await cmd(id,"Page.getFrameTree");const w=await cmd(id,"Page.createIsolatedWorld",{frameId:tr.frameTree.frame.id,worldName:"zk-agent"});await cmd(id,"Runtime.evaluate",{expression:"1",contextId:w.executionContextId,returnByValue:true});})(),3000);return {ok:true,ms:Date.now()-t0}}catch(e){return {ok:false,ms:Date.now()-t0,err:e.message}}};
  self.__zkEdge={
    async open(url){const t=await P((d)=>chrome.tabs.create({url,active:true},d));return t.id},
    async openBlank(){await P((d)=>chrome.tabs.create({url:"about:blank",active:true},d));return 1},
    async state(tabId){const t=await P((d)=>chrome.tabs.get(tabId,d));return {discarded:t.discarded,frozen:t.frozen,status:t.status,active:t.active}},
    async stateShort(tabId){const t=await P((d)=>chrome.tabs.get(tabId,d));return {discarded:t.discarded,frozen:t.frozen}},
    async attach(tabId){const t0=Date.now();try{await T(P((d)=>chrome.debugger.attach({tabId},"1.3",d)),5000);return {ok:true,ms:Date.now()-t0}}catch(e){return {ok:false,err:e.message}}},
    async probe(tabId){return await self.probe(tabId)},
    async setActive(tabId){const t0=Date.now();try{await T(cmd(tabId,"Page.setWebLifecycleState",{state:"active"}),3000);return {ok:true,ms:Date.now()-t0}}catch(e){return {ok:false,err:e.message}}},
    async pageState(tabId){const r=await cmd(tabId,"Runtime.evaluate",{expression:"JSON.stringify({ev:__ev,v:document.getElementById('n').value,vis:document.visibilityState})",returnByValue:true});return r.result.value},
    async pageValue(tabId){const r=await cmd(tabId,"Runtime.evaluate",{expression:"JSON.stringify({v:document.getElementById('n').value})",returnByValue:true});return r.result.value},
    async active(tabId){const t=await P((d)=>chrome.tabs.get(tabId,d));return t.active},
  };
  return true;
})()`;
const setupRes = await send("Runtime.evaluate", { expression: setup, awaitPromise: true, returnByValue: true }, sessionId);
if (setupRes.result.exceptionDetails) throw new Error(JSON.stringify(setupRes.result.exceptionDetails));
const g = await send("Runtime.evaluate", { expression: "self", returnByValue: false }, sessionId);
const swGlobal = g.result.result.objectId;
const ev = async (name, ...args) => {
  const r = await send("Runtime.callFunctionOn", {
    objectId: swGlobal,
    functionDeclaration: "async function(name, args) { return await self.__zkEdge[name](...args) }",
    arguments: [{ value: name }, { value: args }],
    awaitPromise: true,
    returnByValue: true,
  }, sessionId);
  if (r.result.exceptionDetails) throw new Error(JSON.stringify(r.result.exceptionDetails));
  return r.result.result.value;
};
const tabId = await ev("open", origin + "/");
await new Promise((r) => setTimeout(r, 3000));
await ev("openBlank");
log("测试页 tab", tabId, "已切到后台；等待睡眠（策略 30 秒）");
const t0 = Date.now(); let slept = false;
while (Date.now() - t0 < 240000) {
  await new Promise((r) => setTimeout(r, 5000));
  const st = await ev("state", tabId);
  const gap = Date.now() - lastPing;
  log("状态", JSON.stringify(st), "距上次 ping", gap, "ms");
  if (gap > 10000) { slept = true; break; }
}
if (!slept) { log("结果：240 秒内标签页没有进入睡眠"); cleanup(3); await new Promise(() => {}); }
const st = await ev("stateShort", tabId);
log("睡眠后 chrome.tabs 报告", JSON.stringify(st));
log("附加调试器", JSON.stringify(await ev("attach", tabId)));
log("第一次探测", JSON.stringify(await ev("probe", tabId)));
log("setWebLifecycleState active", JSON.stringify(await ev("setActive", tabId)));
const second = await ev("probe", tabId);
log("第二次探测", JSON.stringify(second));
const p0 = pings; await new Promise((r) => setTimeout(r, 3000));
log("唤醒后 3 秒内 ping 次数", pings - p0);
log("页面状态", JSON.stringify(await ev("pageState", tabId)));
const page = JSON.parse(await ev("pageValue", tabId));
const fg = await ev("active", tabId);
log("测试页是否被切到前台", fg);
const pass = second.ok && pings > p0 && page.v === "员工填写的内容" && fg === false;
log(pass ? "结果：通过" : "结果：失败");
cleanup(pass ? 0 : 1);
function cleanup(code) { try { edge.kill(); } catch {} server.close(); setTimeout(() => { fs.rmSync(udd, { recursive: true, force: true }); process.exit(code); }, 1000); }
