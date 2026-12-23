"""Reads api/current.yaml and holds each answer of a running server to it."""

import http.client
import json
import re
from html.parser import HTMLParser
from functools import cache
from typing import NamedTuple
from urllib.parse import urlencode

import yaml
from jsonschema import Draft202012Validator

from tests.contract.world import REPO, TOKEN, World

COOKIE = {"Cookie": f"rc_token={TOKEN}"}
METHODS = ("get", "head", "put", "delete", "post", "patch", "options")


@cache
def document(name: str = "current") -> dict:
    return yaml.safe_load((REPO / "api" / f"{name}.yaml").read_text())


def resolve(node: dict) -> dict:
    """node, or what its $ref points at."""
    while ref := node.get("$ref"):
        node = document()
        for key in ref.removeprefix("#/").split("/"):
            node = node[key]
    return node


def documented() -> set[tuple[str, str, int]]:
    """Every (method, path, status) in the document."""
    return {
        (method.upper(), path, int(status))
        for path, item in document()["paths"].items()
        for method in METHODS
        if method in item
        for status in item[method]["responses"]
    }


class _Links(HTMLParser):
    def __init__(self) -> None:
        super().__init__()
        self.found: list[str] = []

    def handle_starttag(self, tag: str, attrs: list[tuple[str, str | None]]) -> None:
        href = dict(attrs).get("href")
        if tag == "a" and href and href.startswith("/files/"):
            self.found.append(href)


def links(page: bytes) -> list[str]:
    """The /files/ links of a folder page, as written."""
    parser = _Links()
    parser.feed(page.decode())
    return parser.found


def cookie_parts(header: str) -> set[str]:
    """A Set-Cookie value as a set, so the order of its attributes does not matter."""
    return {part.strip().lower() for part in header.split(";")}


def template(path: str) -> str:
    """The document's name for a request path."""
    return (
        "/files" if path == "/files/" else re.sub("^/files/.+", "/files/{path}", path)
    )


class Reply(NamedTuple):
    status: int
    headers: http.client.HTTPMessage
    body: bytes

    @property
    def json(self) -> dict:
        return json.loads(self.body)


class Client:
    """Requests to one world, each answer checked against the document."""

    seen: set[tuple[str, str, int]] = set()

    def __init__(self, world: World) -> None:
        self.world = world

    def raw(
        self, method: str, target: str, body: bytes | None = None, headers=COOKIE
    ) -> Reply:
        """One request, unchecked, for what the document does not describe."""
        conn = self.world.connect()
        try:
            conn.request(method, target, body, headers)
            r = conn.getresponse()
            return Reply(r.status, r.headers, r.read())
        finally:
            conn.close()

    def call(
        self,
        method: str,
        path: str,
        /,
        body: bytes | None = None,
        headers: dict[str, str] = COOKIE,
        **query: str,
    ) -> Reply:
        target = f"{path}?{urlencode(query)}" if query else path
        reply = self.raw(method, target, body, headers)
        self.check(method, path, reply)
        return reply

    def get(self, path: str, /, **query: str) -> Reply:
        return self.call("GET", path, **query)

    def check(self, method: str, path: str, reply: Reply) -> None:
        """Raises unless the document allows this answer."""
        name = template(path)
        where = f"{method} {path} -> {reply.status} {reply.body[:200]!r}"
        answers = document()["paths"][name][method.lower()]["responses"]
        assert str(reply.status) in answers, f"undocumented status: {where}"
        self.seen.add((method, name, reply.status))
        answer = resolve(answers[str(reply.status)])
        for header, spec in answer.get("headers", {}).items():
            value = reply.headers.get(header)
            assert value or not spec.get("required"), f"no {header}: {where}"
            allowed = spec["schema"].get("enum")
            assert not (value and allowed) or value in allowed, f"{header}: {where}"
        assert reply.headers["Content-Length"] is not None, f"no length: {where}"
        assert reply.headers["Cache-Control"] == "no-store", f"cacheable: {where}"
        if method == "HEAD":
            assert reply.body == b"", f"HEAD with a body: {where}"
            return
        content = answer["content"]
        kind = reply.headers.get_content_type()
        media = content.get(kind, content.get("*/*"))
        assert media is not None, f"undocumented type {kind}: {where}"
        if schema := media.get("schema"):
            whole = {"components": document()["components"], **schema}
            errors = list(Draft202012Validator(whole).iter_errors(reply.json))
            assert not errors, f"{where}\n{errors[0].message}"
