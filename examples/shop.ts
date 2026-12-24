// A project with a web service and a Postgres. Safe to run again: it uses what's already there.
// Run it with ALF_TOKEN set to a token that may deploy.
import { Alf } from "@smartalfred/iac";

const alf = new Alf();
const { organization } = await alf.getToken();
if (!organization) throw new Error("This token has no organization");

const projects = (await alf.listProjects(organization.id)).data;
const project = projects.find((p) => p.name === "shop") ?? (await alf.createProject(organization.id, { name: "shop" }));

const { services } = await alf.getProject(project.id);
let web = services.find((s) => s.name === "web");
if (!web) {
  const made = await alf.createService(project.id, { name: "web", image: "nginx:1.27", port: 80, public: true });
  if (made.deployment) await alf.waitForDeployment(made.deployment.id);
  web = made;
}
if (!services.some((s) => s.name === "postgres")) {
  const db = await alf.createDatabase(project.id, { engine: "postgres", name: "postgres" });
  await alf.tools.connectDatabase({ database_id: db.id, service_id: web.id });
}
console.log((await alf.getService(web.id)).url);
