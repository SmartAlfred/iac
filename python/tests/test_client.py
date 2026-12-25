from __future__ import annotations

import json
import re
from pathlib import Path
from typing import Any

import httpx
import pytest

from alf_iac import Alf, AlfError, DeploymentFailedError

SPEC = Path(__file__).parents[2] / "spec"


def answer(value: Any, is_error: bool = False) -> httpx.Response:
    text = value if isinstance(value, str) else json.dumps(value, indent=2)
    return httpx.Response(200, json={"jsonrpc": "2.0", "id": 1, "result": {"content": [{"type": "text", "text": text}], "isError": is_error}})


def client(*answers: httpx.Response | Exception) -> tuple[Alf, list[httpx.Request]]:
    """A client whose requests are kept and answered with `answers`, in order."""
    sent: list[httpx.Request] = []
    left = list(answers)

    def handle(request: httpx.Request) -> httpx.Response:
        sent.append(request)
        following = left.pop(0)
        if isinstance(following, Exception):
            raise following
        return following

    return Alf("sat_test", base_url="https://api.test/", http_client=httpx.Client(transport=httpx.MockTransport(handle))), sent


def test_every_tool_and_endpoint_has_a_method() -> None:
    alf, _ = client()
    for tool in json.loads((SPEC / "tools.json").read_text("utf8")):
        assert callable(getattr(alf.tools, tool["name"]))
    for item in json.loads((SPEC / "openapi.json").read_text("utf8"))["paths"].values():
        for op in item.values():
            if "operationId" in op:
                assert callable(getattr(alf, re.sub("([a-z0-9])([A-Z])", r"\1_\2", op["operationId"]).lower()))


def test_endpoint() -> None:
    alf, sent = client(httpx.Response(201, json={"id": "svc_1"}), httpx.Response(200, json={"data": []}), httpx.Response(200, json={}))
    alf.create_service("prj/1", name="web", port=None)
    alf.search_service_logs("svc_1", from_="2026-01-01T00:00:00Z", errors=True)
    assert (sent[0].method, str(sent[0].url)) == ("POST", "https://api.test/api/v1/projects/prj%2F1/services")
    # None is sent as null; what isn't given isn't sent.
    assert json.loads(sent[0].content) == {"name": "web", "port": None}
    assert sent[0].headers["authorization"] == "Bearer sat_test"
    assert dict(sent[1].url.params) == {"from": "2026-01-01T00:00:00Z", "errors": "true"}


def test_a_copy_is_reached_by_its_service_and_key() -> None:
    alf, sent = client(*(httpx.Response(200, json={}) for _ in range(6)))
    alf.put_copy("svc_1", "anna")
    alf.list_copies("svc_1", prefix="team.", limit=2)
    alf.link_copy("svc_1", "anna", path="/", embed=True)
    at = "https://api.test/api/v1/services/svc_1/copies"
    assert [(r.method, str(r.url)) for r in sent] == [("PUT", f"{at}/anna"), ("GET", f"{at}?prefix=team.&limit=2"), ("POST", f"{at}/anna/link")]
    assert json.loads(sent[2].content) == {"path": "/", "embed": True}
    # Without a key it would be the whole list's address.
    for key in ("", ".."):
        with pytest.raises(AlfError):
            alf.delete_copy("svc_1", key)
    assert len(sent) == 3
    alf.add_copy_ip("svc_1", "anna")
    alf.open_copy_ip_port("svc_1", "anna", port=25, allow=["anywhere"])
    alf.update_service("svc_1", copies=None)
    assert [(r.method, str(r.url)) for r in sent[3:5]] == [("POST", f"{at}/anna/ip"), ("POST", f"{at}/anna/ip/ports")]
    assert [json.loads(r.content) for r in sent[4:]] == [{"port": 25, "allow": ["anywhere"]}, {"copies": None}]


@pytest.mark.parametrize("bad", ["", ".", "..", "echo hello", None])
def test_an_id_that_would_make_another_path_is_refused(bad: Any) -> None:
    alf, sent = client()
    with pytest.raises(AlfError):
        alf.delete_project(bad)
    assert not sent


def test_tool() -> None:
    alf, sent = client(answer({"id": "prj_1"}), answer('{"level":"info"}'))
    assert alf.tools.create_project(name="shop") == {"id": "prj_1"}
    assert str(sent[0].url) == "https://api.test/mcp"
    assert json.loads(sent[0].content)["params"] == {"name": "create_project", "arguments": {"name": "shop"}}
    assert alf.tools.get_logs(service_id="svc_1") == '{"level":"info"}'


def test_an_empty_log_is_text() -> None:
    alf, _ = client(httpx.Response(200, text=""))
    assert alf.get_logs("svc_1") == ""


def test_empty_and_text_answers() -> None:
    alf, _ = client(httpx.Response(204), httpx.Response(200, text="a = 1", headers={"content-type": "application/toml"}))
    assert alf.delete_service("svc_1") is None
    assert alf.get_project_file("prj_1") == "a = 1"


def test_errors() -> None:
    alf, _ = client(
        httpx.Response(422, json={"error": {"code": "validation_error", "message": "Wrong", "details": {"name": "Required"}}}),
        httpx.Response(500, text="<html>"),
        answer("Service not found", is_error=True),
    )
    with pytest.raises(AlfError, match="Wrong") as e:
        alf.get_project("p")
    assert (e.value.status, e.value.code, e.value.details) == (422, "validation_error", {"name": "Required"})
    with pytest.raises(AlfError) as e:
        alf.get_project("p")
    assert e.value.code == "http_500"
    with pytest.raises(AlfError, match="Service not found") as e:
        alf.tools.deploy(service_id="x")
    assert e.value.code == "tool_error"


def test_a_refused_field_is_named_in_the_message() -> None:
    details = {"formErrors": ["Say what to change"], "fieldErrors": {"image": ["Required"], "name": ["Too long", "No spaces"]}}
    alf, _ = client(httpx.Response(422, json={"error": {"code": "validation_error", "message": "Invalid request body", "details": details}}))
    with pytest.raises(AlfError) as e:
        alf.get_project("p")
    assert str(e.value) == "Invalid request body\n  Say what to change\n  image: Required\n  name: Too long; No spaces"
    assert f"{type(e.value).__module__}.{type(e.value).__name__}" == "alf_iac.AlfError"


def test_reads_are_tried_again_changes_only_when_turned_away() -> None:
    now = {"retry-after": "0"}
    alf, _ = client(httpx.Response(503, headers=now), httpx.Response(200, json={"id": "p"}))
    assert alf.get_project("p")["id"] == "p"
    alf, sent = client(httpx.Response(503, headers=now))
    with pytest.raises(AlfError):
        alf.deploy_service("s")
    assert len(sent) == 1
    alf, sent = client(httpx.Response(429, headers=now), httpx.Response(200, json={}))
    alf.deploy_service("s")
    assert len(sent) == 2
    alf, sent = client(httpx.ConnectError("down"))
    with pytest.raises(AlfError) as e:
        alf.tools.deploy(service_id="s")
    assert (e.value.code, len(sent)) == ("connection_error", 1)


def test_waiting() -> None:
    alf, sent = client(answer({"id": "dep_1", "status": "building", "done": False}), answer({"id": "dep_1", "status": "live", "done": True}))
    assert alf.wait_for_deployment("dep_1")["status"] == "live"
    assert len(sent) == 2
    alf, _ = client(answer({"id": "dep_1", "status": "failed", "done": True, "log_tail": "boom"}))
    with pytest.raises(DeploymentFailedError, match="boom"):
        alf.wait_for_deployment("dep_1")
