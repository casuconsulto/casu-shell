// casu-shell js extension host (bun, json-lines protocol).
// extension modules in this dir export { enrichers: {cmd: fn({args,text})},
// builtins: {name: fn({args,input})} }; host.js itself excluded.
import { readdirSync } from "node:fs";
import { join } from "node:path";
const dir = process.argv[2] || import.meta.dirname;
const enrichers = {}, builtins = {};
for (const f of readdirSync(dir)) {
  if (!f.endsWith(".js") || f === "host.js") continue;
  const m = await import(join(dir, f));
  Object.assign(enrichers, m.enrichers || {});
  Object.assign(builtins, m.builtins || {});
}
const rl = (await import("node:readline")).createInterface({ input: process.stdin });
for await (const line of rl) {
  let resp;
  try {
    const req = JSON.parse(line);
    if (req.op === "list") resp = { enrichers: Object.keys(enrichers), builtins: Object.keys(builtins) };
    else if (req.op === "enrich") resp = await enrichers[req.command](req);
    else if (req.op === "builtin") resp = await builtins[req.name](req);
    else resp = { error: `unknown op ${req.op}` };
  } catch (e) { resp = { error: String(e && e.message || e) }; }
  process.stdout.write(JSON.stringify(resp) + "\n");
}
