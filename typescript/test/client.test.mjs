import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { Alf, AlfError, DeploymentFailedError } from "../dist/index.js";

const read = (p) => JSON.parse(readFileSync(new URL(`../../spec/${p}`, import.meta.url), "utf8"));
const json = (body, status = 200, headers = {}) => new Response(JSON.stringify(body), { status, headers: { "content-type": "application/json", ...headers } });
const answer = (value, isError = false) => json({ jsonrpc: "2.0", id: 1, result: { content: [{ type: "text", text: typeof value === "string" ? value : JSON.stringify(value, null, 2) }], isError } });

/** A client whose requests are kept and answered with `answers`, in order (the last one again and again). */
function client(...answers) {
  const sent = [];
  const alf = new Alf({
    token: "sat_test",
    baseUrl: "https://api.test/",
    fetch: async (url, init) => {
      sent.push({ url: String(url), method: init.method, headers: init.headers, body: init.body && JSON.parse(init.body) });
      const next = answers.length > 1 ? answers.shift() : answers[0];
      if (next instanceof Error) throw next;
      return next.clone();
    },
  });
  return { alf, sent };
}
const now = { "retry-after": "0" };

test("every tool and every endpoint has a method", () => {
  const { alf } = client(json({}));
  for (const { name } of read("tools.json")) assert.equal(typeof alf.tools[name.replace(/_([a-z])/g, (_, c) => c.toUpperCase())], "function", name);
  for (const item of Object.values(read("openapi.json").paths)) for (const op of Object.values(item)) if (op.operationId) assert.equal(typeof alf[op.operationId], "function", op.operationId);
});

test("an endpoint gets its path, query, body and token", async () => {
  const { alf, sent } = client(json({ id: "svc_1" }));
  await alf.createService("prj/1", { name: "web", image: "nginx" });
  await alf.listDeployments("svc_1", { limit: 5, cursor: undefined });
  assert.deepEqual([sent[0].method, sent[0].url, sent[0].body], ["POST", "https://api.test/api/v1/projects/prj%2F1/services", { name: "web", image: "nginx" }]);
  assert.equal(sent[0].headers.authorization, "Bearer sat_test");
  assert.deepEqual([sent[1].method, sent[1].url, sent[1].body], ["GET", "https://api.test/api/v1/services/svc_1/deployments?limit=5", undefined]);
});

test("a copy is reached by its service and key", async () => {
  const { alf, sent } = client(json({ key: "anna" }));
  await alf.putCopy("svc_1", "anna");
  await alf.listCopies("svc_1", { prefix: "team.", limit: 2 });
  await alf.linkCopy("svc_1", "anna", { path: "/", embed: true });
  await alf.putCopy("svc_1", "anna", { always_on: true });
  await alf.addCopyIp("svc_1", "anna");
  await alf.openCopyIpPort("svc_1", "anna", { port: 25, allow: ["anywhere"] });
  assert.deepEqual(sent.map((r) => [r.method, r.url.replace("https://api.test/api/v1/services/svc_1/copies", ""), r.body]), [
    ["PUT", "/anna", {}],
    ["GET", "?prefix=team.&limit=2", undefined],
    ["POST", "/anna/link", { path: "/", embed: true }],
    ["PUT", "/anna", { always_on: true }],
    ["POST", "/anna/ip", undefined],
    ["POST", "/anna/ip/ports", { port: 25, allow: ["anywhere"] }],
  ]);
  // Without a key it would be the whole list's address.
  for (const key of ["", "..", undefined]) assert.throws(() => alf.deleteCopy("svc_1", key), AlfError);
  assert.equal(sent.length, 6);
});

test("an id that would make another path is refused", () => {
  const { alf, sent } = client(json({}));
  for (const id of ["", ".", "..", "echo hello", undefined]) assert.throws(() => alf.deleteProject(id), AlfError);
  assert.equal(sent.length, 0);
});

test("a tool is called over MCP and its answer parsed", async () => {
  const { alf, sent } = client(answer({ id: "prj_1" }));
  assert.deepEqual(await alf.tools.createProject({ name: "shop" }), { id: "prj_1" });
  assert.equal(sent[0].url, "https://api.test/mcp");
  assert.equal(sent[0].body.method, "tools/call");
  assert.deepEqual(sent[0].body.params, { name: "create_project", arguments: { name: "shop" } });
});

test("logs stay text, also when a line is JSON", async () => {
  assert.equal(await client(answer('{"level":"info"}')).alf.tools.getLogs({ service_id: "svc_1" }), '{"level":"info"}');
});

test("204 is undefined and alf.toml is text", async () => {
  assert.equal(await client(new Response(null, { status: 204 })).alf.deleteService("svc_1"), undefined);
  assert.equal(await client(new Response("", { headers: { "content-type": "text/plain" } })).alf.getLogs("svc_1"), "");
  assert.equal(await client(new Response("a = 1", { headers: { "content-type": "application/toml" } })).alf.getProjectFile("prj_1"), "a = 1");
});

test("errors say what the API said", async () => {
  const refused = json({ error: { code: "validation_error", message: "Wrong", details: { name: "Required" } } }, 422);
  await assert.rejects(client(refused).alf.getProject("p"), (e) => e instanceof AlfError && e.status === 422 && e.code === "validation_error" && e.details.name === "Required");
  await assert.rejects(client(new Response("<html>", { status: 500 })).alf.getProject("p"), { code: "http_500", status: 500 });
  await assert.rejects(client(answer("Service not found", true)).alf.tools.deploy({ service_id: "x" }), { code: "tool_error", message: "Service not found" });
});

test("a refused field is named in the message", async () => {
  const refused = json({ error: { code: "validation_error", message: "Invalid request body", details: { formErrors: ["Say what to change"], fieldErrors: { image: ["Required"], name: ["Too long", "No spaces"] } } } }, 422);
  await assert.rejects(client(refused).alf.getProject("p"), { message: "Invalid request body\n  Say what to change\n  image: Required\n  name: Too long; No spaces" });
});

test("reads are tried again; changes only when they were turned away", async () => {
  const down = json({}, 503, now);
  const a = client(down, json({ id: "p" }));
  assert.equal((await a.alf.getProject("p")).id, "p");
  const b = client(down, json({}));
  await assert.rejects(b.alf.deployService("s", {}), { status: 503 });
  assert.equal(b.sent.length, 1);
  const c = client(json({}, 429, now), json({ id: "d" }));
  await c.alf.deployService("s", {});
  assert.equal(c.sent.length, 2);
  const d = client(new TypeError("fetch failed"), answer({}));
  await assert.rejects(d.alf.tools.deploy({ service_id: "s" }), { code: "connection_error" });
  assert.equal(d.sent.length, 1);
});

test("waiting goes on until it's done, and a failure throws", async () => {
  const w = client(answer({ id: "dep_1", status: "building", done: false, log_tail: "" }), answer({ id: "dep_1", status: "live", done: true, log_tail: "" }));
  assert.equal((await w.alf.waitForDeployment("dep_1")).status, "live");
  assert.equal(w.sent.length, 2);
  await assert.rejects(client(answer({ id: "dep_1", status: "failed", done: true, log_tail: "boom" })).alf.waitForDeployment("dep_1"), (e) => e instanceof DeploymentFailedError && /boom/.test(e.message));
});
