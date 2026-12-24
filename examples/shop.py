"""A project with a web service and a Postgres. Safe to run again: it uses what's already there.

Run it with ALF_TOKEN set to a token that may deploy.
"""

from smartalfred_iac import Alf

with Alf() as alf:
    organization = alf.get_token()["organization"]
    assert organization, "This token has no organization"

    projects = alf.list_projects(organization["id"])["data"]
    project_id = next((p["id"] for p in projects if p["name"] == "shop"), None)
    if project_id is None:
        project_id = alf.create_project(organization["id"], name="shop")["id"]

    services = {s["name"]: s["id"] for s in alf.get_project(project_id)["services"]}
    if "web" not in services:
        web = alf.create_service(project_id, name="web", image="nginx:1.27", port=80, public=True)
        services["web"] = web["id"]
        if web["deployment"]:
            alf.wait_for_deployment(web["deployment"]["id"])
    if "postgres" not in services:
        db = alf.create_database(project_id, engine="postgres", name="postgres")
        alf.tools.connect_database(database_id=db["id"], service_id=services["web"])

    print(alf.get_service(services["web"])["url"])
