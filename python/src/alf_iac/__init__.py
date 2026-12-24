"""Alf from code: https://github.com/SmartAlfred/iac"""

from __future__ import annotations

import math
import time
from typing import Any

import httpx

from . import types
from ._api import Api
from ._tools import Tools
from ._transport import UNSET, AlfError, Transport, Unset

__all__ = ["UNSET", "Alf", "AlfError", "DeploymentFailedError", "Unset", "types"]


class DeploymentFailedError(AlfError):
    """A deployment that failed: ``deployment["log_tail"]`` has the end of its log."""

    def __init__(self, deployment: dict[str, Any]) -> None:
        super().__init__(f"Deployment {deployment['id']} failed\n{deployment.get('log_tail', '')}", code="deployment_failed", details=deployment)
        self.deployment = deployment


class Alf(Api):
    """Alf from code.

    Each endpoint of the REST API is a method (``alf.create_service(…)``), with types; each tool
    of the MCP server is one of ``alf.tools`` (``alf.tools.create_service(…)``).

    token: a token (``sat_…``) from Settings → Tokens. Default: the ALF_TOKEN environment variable.
    base_url: default: the ALF_API_URL environment variable, or https://api.runalf.com.
    timeout: how long one request may take, in seconds.
    max_retries: how often a request that is safe to send again is tried again.
    http_client: an httpx.Client of your own, for a proxy or for tests. Closing it stays with you.
    """

    tools: Tools

    def __init__(
        self,
        token: str | None = None,
        *,
        base_url: str | None = None,
        timeout: float = 120,
        max_retries: int = 2,
        http_client: httpx.Client | None = None,
    ) -> None:
        self._transport = Transport(token, base_url, timeout, max_retries, http_client)
        self.tools = Tools(self._transport)

    def __enter__(self) -> Alf:
        return self

    def __exit__(self, *_: object) -> None:
        self.close()

    def close(self) -> None:
        self._transport.close()

    def wait_for_deployment(self, deployment_id: str, *, timeout: float = 900) -> dict[str, Any]:
        """Waits until a deployment is live (or, for a candidate, ready to promote; or replaced by
        a newer one: see ``status``). Raises DeploymentFailedError when it fails, and an AlfError
        with code ``timeout`` when it isn't done in time."""
        end = time.monotonic() + timeout
        while (left := math.ceil(end - time.monotonic())) > 0:
            d: dict[str, Any] = self.tools.wait_for_deployment(deployment_id=deployment_id, timeout_s=min(left, 50))
            if d["status"] == "failed":
                raise DeploymentFailedError(d)
            if d["done"]:
                return d
        raise AlfError(f"Deployment {deployment_id} isn't done after {timeout:g} s", code="timeout")
