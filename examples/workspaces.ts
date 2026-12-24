// A container of its own for each user: one service, and a copy of it per user id. Safe to run again.
// Run it with ALF_TOKEN set to a token that may deploy: ALF_USER is the user it opens a copy for.
import { Alf } from "alf_iac";

const user = process.env.ALF_USER ?? "anna";
const alf = new Alf();
const { organization } = await alf.getToken();
if (!organization) throw new Error("This token has no organization");

const projects = (await alf.listProjects(organization.id)).data;
const project = projects.find((p) => p.name === "workspaces") ?? (await alf.createProject(organization.id, { name: "workspaces" }));

let workspace = (await alf.getProject(project.id)).services.find((s) => s.name === "workspace");
if (!workspace) {
  const made = await alf.createService(project.id, {
    name: "workspace",
    image: "nginx:1.27",
    port: 80,
    size: "xs",
    public: true, // each copy gets an address, which opens with a link
    copies: "by_key",
    max_copies: 10,
    max_awake: 5,
    volumes: [{ name: "home", mount_path: "/home/app" }],
  });
  if (made.deployment) await alf.waitForDeployment(made.deployment.id);
  workspace = made;
}

await alf.putCopy(workspace.id, user);
await alf.startCopy(workspace.id, user);
// Only once you know who's asking: whoever has the link gets in.
console.log((await alf.linkCopy(workspace.id, user, { path: "/" })).url);
