#!/usr/bin/env node
// Fetches what the clients are generated from: the API's OpenAPI document (the part a token works
// on) and the MCP server's tool list. The tool list needs ALF_TOKEN, one that may deploy: a
// read-only token isn't shown the tools that change things. Then run scripts/generate.mjs.
import { writeFileSync } from "node:fs";

const base = (process.env.ALF_API_URL ?? "https://api.runalf.com").replace(/\/+$/, "");
const token = process.env.ALF_TOKEN;
if (!token) throw new Error("Set ALF_TOKEN to a token that may deploy");

const get = async (url, init) => {
  const res = await fetch(url, init);
  if (!res.ok) throw new Error(`${url}: ${res.status} ${await res.text()}`);
  return res.json();
};
const save = (name, value) => writeFileSync(new URL(`../spec/${name}`, import.meta.url), JSON.stringify(value, null, 1));

const rpc = await get(`${base}/mcp`, {
  method: "POST",
  headers: { authorization: `Bearer ${token}`, "content-type": "application/json", accept: "application/json, text/event-stream" },
  body: JSON.stringify({ jsonrpc: "2.0", id: 1, method: "tools/list" }),
});
if (rpc.error) throw new Error(rpc.error.message);
const { tools } = rpc.result;
if (!tools.some((t) => t.name === "create_service")) throw new Error("This token is read-only: use one that may deploy, or tools would go missing");
save("openapi.json", await get(`${base}/openapi-token.json`));
save("tools.json", tools);
console.log(`${tools.length} tools saved`);
