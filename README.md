# Alf: infrastructure as code

Run your [Alf](https://runalf.com) projects from code: services, databases, buckets, domains, computers, environments and deployments. A client for TypeScript and one for Python, each able to do everything Alf's [MCP server](https://runalf.com/docs/agent-tools) can.

## Install

**TypeScript** (Node 20.3 or newer)

```bash
npm install https://github.com/SmartAlfred/iac/releases/download/v0.3.0/alf_iac-0.3.0.tgz
```

**Python** (3.10 or newer)

```bash
pip install https://github.com/SmartAlfred/iac/releases/download/v0.3.0/alf_iac-0.3.0-py3-none-any.whl
```

With uv: `uv add` and the same address.

Then make a token in the dashboard under [Settings → Tokens](https://runalf.com/app/settings#tokens), and set it:

```bash
export ALF_TOKEN=sat_…
```

A token reads, or reads and deploys. Running commands and deleting are each allowed separately, and it can be kept to one project.

## Use

```ts
import { Alf } from "alf_iac";

const alf = new Alf();
const { organization } = await alf.getToken();

const project = await alf.createProject(organization!.id, { name: "shop" });
const web = await alf.createService(project.id, { name: "web", image: "nginx:1.27", port: 80, public: true });
const live = await alf.waitForDeployment(web.deployment!.id);
console.log(live.url);
```

```python
from alf_iac import Alf

alf = Alf()
organization = alf.get_token()["organization"]

project = alf.create_project(organization["id"], name="shop")
web = alf.create_service(project["id"], name="web", image="nginx:1.27", port=80, public=True)
live = alf.wait_for_deployment(web["deployment"]["id"])
print(live["url"])
```

These are API calls, not a plan: running the above twice asks for two projects. [`examples/`](examples) has a version for each language that looks for what's already there first, so it can run again.

## Two ways to call

| | What it is | Answers |
| --- | --- | --- |
| `alf.createService(…)`<br>`alf.create_service(…)` | The [REST API](https://api.runalf.com/docs): a method for each of the 137 endpoints a token works on | Typed |
| `alf.tools.createService(…)`<br>`alf.tools.create_service(…)` | The [MCP server's tools](https://runalf.com/docs/agent-tools): all 108, with the same names and arguments | Arguments are typed, answers aren't |

Both use the same token. Prefer the REST methods for their types. Use `tools` for what only it has (sessions, notification channels, the error page, billing, putting back a deleted volume, …), and where its way is handier:

- **Variables.** `tools.set_variables` adds, changes and removes the ones you name, and deploys. The REST `setVariables` replaces the whole set and leaves it staged: a variable you leave out is removed.
- **Your code.** `tools.push_code` answers with a `command` that deploys the directory you run it in.
- **Connecting a database.** `tools.connect_database` takes `database_id` and `service_id`; the REST one has the database in its path, and calls both `service_id`.

In TypeScript, tools are in camelCase (`push_code` is `alf.tools.pushCode`) and their fields stay as they are (`project_id`). In Python, a name that's a keyword gets an underscore (`from_`); `None` is sent as null, which clears a setting, and what you leave out isn't sent.

## Who can connect to what

Everything in a project can connect to everything else in it. `private_access` closes off a service, a database or a computer, when you make it or later:

```ts
await alf.createDatabase(project.id, { engine: "postgres", private_access: ["api", "group:workers"] });
await alf.updateService(worker.id, { private_access: "none" });
```

```python
alf.create_database(project["id"], engine="postgres", private_access=["api", "group:workers"])
alf.update_service(worker["id"], private_access="none")
```

- `"project"` is everything in the project (the default), `"none"` is nothing, and a list names services (by the name others reach them by) and groups (`group:` and the group's name). They have to be there already: make the services you name first.
- It's about connecting *to* it: a worker set to `"none"` still reaches your database. Its public address and open ports work as before.
- Changing it restarts nothing. For a database or a computer, `updateService` / `update_service` takes its id too.

[More about networking](https://runalf.com/docs/networking#who-can-connect-to-what)

## Errors

Everything refused is an `AlfError`, with a message that says what went wrong (and, for a refused request, with which field), a `code`, the HTTP `status` (none for a tool) and `details`. `waitForDeployment` / `wait_for_deployment` raises a `DeploymentFailedError` with the end of the log.

Reads are tried again after a lost connection or a gateway error. A change is only sent again after a 429, when it wasn't carried out, so nothing is made twice.

## Development

Methods and types are generated from [`spec/`](spec): the API's [OpenAPI document](https://api.runalf.com/openapi-token.json) and the MCP server's tool list. When Alf has something new:

```bash
ALF_TOKEN=sat_… node scripts/update-spec.mjs   # a token that may deploy: a read-only one isn't shown every tool
node scripts/generate.mjs
```

```bash
cd typescript && npm ci && npm test
cd python && uv run pytest && uv run pyright
```

To release, set the version in `typescript/package.json`, `python/pyproject.toml` and the install commands above, and push a tag `v<version>`.

MIT licensed.
