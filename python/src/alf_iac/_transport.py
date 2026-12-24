from __future__ import annotations

import enum
import json
import os
import time
from typing import Any
from urllib.parse import quote

import httpx


class Unset(enum.Enum):
    """The default of an argument that isn't sent. (None is sent, as null: it clears a setting.)"""

    UNSET = "UNSET"

    def __repr__(self) -> str:
        return "UNSET"

    def __bool__(self) -> bool:
        return False


UNSET = Unset.UNSET


class AlfError(Exception):
    """Anything the API or a tool refused, with the API's own words.

    status: the HTTP status, or None when a tool refused (tools say why in words only).
    code: what went wrong, for a program: ``not_found``, ``validation_error``, ``tool_error``, …
    details: more about it, where there is more: for a 422, each field and what's wrong with it.
    """

    # How a traceback names it: as it's imported.
    __module__ = "alf_iac"

    def __init__(self, message: str, *, code: str, status: int | None = None, details: Any = None) -> None:
        super().__init__(message)
        self.message = message
        self.code = code
        self.status = status
        self.details = details


def _seg(value: str, name: str) -> str:
    """An id as part of a path. An empty one, or "..", would make it another endpoint's path; one
    with a space in it is some other argument in the wrong place."""
    if not isinstance(value, str) or value in ("", ".", "..") or any(c.isspace() for c in value):
        raise AlfError(f"{name} isn't an id: {value!r}", code="invalid_argument")
    return quote(value, safe="")


def _given(values: dict[str, Any]) -> dict[str, Any]:
    return {k: v for k, v in values.items() if v is not UNSET}


def _query(value: Any) -> str:
    return ("true" if value else "false") if isinstance(value, bool) else str(value)


class Transport:
    def __init__(self, token: str | None, base_url: str | None, timeout: float, max_retries: int, http_client: httpx.Client | None) -> None:
        token = token or os.environ.get("ALF_TOKEN")
        if not token:
            raise AlfError("No token: pass token= or set ALF_TOKEN", code="no_token")
        self._headers = {"authorization": f"Bearer {token}", "accept": "application/json, text/event-stream;q=0.9, */*;q=0.8"}
        self._base = (base_url or os.environ.get("ALF_API_URL") or "https://api.runalf.com").rstrip("/")
        self._timeout = timeout
        self._max_retries = max_retries
        self._own_client = http_client is None
        self._http = http_client or httpx.Client()
        self._rpc_id = 0

    def close(self) -> None:
        if self._own_client:
            self._http.close()

    def request(self, method: str, path: str, *, query: dict[str, Any] | None = None, body: dict[str, Any] | None = None) -> Any:
        params = {k: _query(v) for k, v in _given(query or {}).items() if v is not None}
        res = self._send(method, path, params, None if body is None else _given(body), safe=method == "GET")
        if res.status_code == 204:
            return None
        if "json" not in res.headers.get("content-type", ""):
            return res.text  # Also when it's empty: a log with nothing in it yet.
        return res.json() if res.content else None

    def tool(self, name: str, args: dict[str, Any], *, read_only: bool = False, text: bool = False) -> Any:
        self._rpc_id += 1
        rpc = {"jsonrpc": "2.0", "id": self._rpc_id, "method": "tools/call", "params": {"name": name, "arguments": _given(args)}}
        answer = self._send("POST", "/mcp", {}, rpc, safe=read_only).json()
        if answer.get("error"):
            raise AlfError(answer["error"]["message"], code="mcp_error", details=answer["error"])
        result = answer["result"]
        said = "".join(c.get("text", "") for c in result["content"])
        if result.get("isError"):
            raise AlfError(said, code="tool_error")
        if text:
            return said
        try:
            return json.loads(said)
        except ValueError:
            return said

    def _send(self, method: str, path: str, params: dict[str, str], body: dict[str, Any] | None, *, safe: bool) -> httpx.Response:
        """Sends a request, again where that can't do a thing twice: after a 429 (it was turned
        away), and for reads also after a lost connection or a gateway error."""
        attempt = 0
        while True:
            try:
                res = self._http.request(method, self._base + path, params=params, json=body, headers=self._headers, timeout=self._timeout)
            except httpx.TransportError as err:
                if safe and attempt < self._max_retries:
                    _pause(attempt, None)
                    attempt += 1
                    continue
                if isinstance(err, httpx.TimeoutException):
                    raise AlfError(f"{method} {path} took too long (over {self._timeout:g} s)", code="timeout", details=err) from None
                raise AlfError(f"Couldn't reach {self._base}: {err}", code="connection_error", details=err) from None
            if res.is_success:
                return res
            again = res.status_code == 429 or (safe and res.status_code in (502, 503, 504))
            if again and attempt < self._max_retries:
                _pause(attempt, res.headers.get("retry-after"))
                attempt += 1
                continue
            raise _refused(res)


def _wrong_fields(details: Any) -> str:
    """What's wrong with which field, a line each: a 422's details as formErrors and fieldErrors."""
    if not isinstance(details, dict):
        return ""
    form, fields = details.get("formErrors"), details.get("fieldErrors")
    lines = [str(x) for x in form] if isinstance(form, list) else []
    if isinstance(fields, dict):
        lines += [f"{k}: {'; '.join(map(str, v)) if isinstance(v, list) else v}" for k, v in fields.items()]
    return "".join(f"\n  {line}" for line in lines)


def _refused(res: httpx.Response) -> AlfError:
    status = res.status_code
    try:
        error = res.json()["error"]
        code = error.get("code")
        return AlfError(error["message"] + _wrong_fields(error.get("details")), status=status, code=code if isinstance(code, str) else f"http_{status}", details=error.get("details"))
    except (ValueError, KeyError, TypeError, AttributeError):
        # Not the API's own answer: a gateway's page, say.
        return AlfError(f"The API answered {status} {res.reason_phrase}, without saying why", status=status, code=f"http_{status}", details=res.text)


def _pause(attempt: int, retry_after: str | None) -> None:
    try:
        seconds = min(max(float(retry_after or ""), 0), 60)
    except ValueError:
        seconds = 0.5 * 2**attempt
    time.sleep(seconds)
