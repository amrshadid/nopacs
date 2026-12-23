# SPDX-License-Identifier: Apache-2.0
"""Fetching a package against a small server of tars: recovery, resume, errors and refusals.

No archive server is needed: the tars are made here from synthetic bytes, so the
cases a real server never produces (a wrong range answer, a redirect, a hostile
member) are reached.
"""

import hashlib
import http.server
import io
import tarfile
import threading

import grpc
import pytest

import nopacs
from nopacs import package


def sha(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def make_tar(entries) -> bytes:
    """A tar of (name, data, type) entries; type is a tarfile type flag, data bytes for a file."""
    out = io.BytesIO()
    with tarfile.open(fileobj=out, mode="w", format=tarfile.USTAR_FORMAT) as tar:
        for name, data, kind in entries:
            info = tarfile.TarInfo(name)
            info.type = kind
            if kind == tarfile.REGTYPE:
                info.size = len(data)
                tar.addfile(info, io.BytesIO(data))
            else:
                if kind in (tarfile.SYMTYPE, tarfile.LNKTYPE):
                    info.linkname = "target"
                tar.addfile(info)
    return out.getvalue()


def good_package() -> bytes:
    files = {"a/one.dcm": b"first", "a/two.dcm": b"second"}
    manifest = "".join(f"{sha(d)}  {n}\n" for n, d in files.items()).encode()
    return make_tar(
        [("pkg/", b"", tarfile.DIRTYPE), ("pkg/a/", b"", tarfile.DIRTYPE)]
        + [(f"pkg/{n}", d, tarfile.REGTYPE) for n, d in files.items()]
        + [("pkg/manifest-sha256.txt", manifest, tarfile.REGTYPE)]
    )


class Tars:
    """A server of tars by path that answers HEAD and ranges, with a hook to misbehave per request."""

    def __init__(self, routes, hook=None):
        self.routes = routes
        self.hook = hook or (lambda handler: False)
        self.seen = []
        outer = self

        class Handler(http.server.BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def handle_any(self):
                outer.seen.append((self.command, self.path, self.headers.get("Range", "")))
                if outer.hook(self):
                    return
                body = outer.routes.get(self.path)
                if body is None:
                    data = b'{"code": "not_found", "message": "no such package"}'
                    self.send_response(404)
                    self.send_header("Content-Length", str(len(data)))
                    self.end_headers()
                    if self.command != "HEAD":
                        self.wfile.write(data)
                    return
                if self.command == "HEAD":
                    self.send_response(200)
                    self.send_header("Accept-Ranges", "bytes")
                    self.send_header("Content-Length", str(len(body)))
                    self.end_headers()
                    return
                first, last = self.headers["Range"].removeprefix("bytes=").split("-")
                first, last = int(first), int(last)
                self.send_response(206)
                self.send_header("Content-Range", f"bytes {first}-{last}/{len(body)}")
                self.send_header("Content-Length", str(last - first + 1))
                self.end_headers()
                self.wfile.write(body[first : last + 1])

            do_GET = do_HEAD = handle_any

        self.httpd = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        self.base = f"http://127.0.0.1:{self.httpd.server_address[1]}"
        threading.Thread(target=self.httpd.serve_forever, daemon=True).start()

    def gets(self):
        return [s for s in self.seen if s[0] == "GET"]

    def close(self):
        self.httpd.shutdown()
        self.httpd.server_close()


@pytest.fixture
def serve():
    made = []

    def start(routes, hook=None):
        t = Tars(routes, hook)
        made.append(t)
        return t

    yield start
    for t in made:
        t.close()


def reply(handler, status, headers=None, body=b""):
    handler.send_response(status)
    for k, v in (headers or {}).items():
        handler.send_header(k, v)
    handler.send_header("Content-Length", str(len(body)))
    handler.end_headers()
    if handler.command != "HEAD":
        handler.wfile.write(body)
    return True


def test_a_failed_check_deletes_the_archive_so_the_next_call_fetches_afresh(serve, tmp_path):
    """A whole archive that fails its check was kept and failed again at once: now it is fetched again."""
    bad = make_tar([("pkg/", b"", tarfile.DIRTYPE), ("pkg/f.dcm", b"x", tarfile.REGTYPE),
                    ("pkg/manifest-sha256.txt", f"{sha(b'y')}  f.dcm\n".encode(), tarfile.REGTYPE)])
    tars = serve({"/p": bad})
    with pytest.raises(nopacs.Error) as err:
        nopacs.fetch_package(tars.base + "/p", tmp_path)
    assert err.value.code == grpc.StatusCode.DATA_LOSS
    assert not (tmp_path / "package.tar").exists()
    tars.routes["/p"] = good_package()
    before = len(tars.gets())
    assert nopacs.fetch_package(tars.base + "/p", tmp_path) == 2
    assert len(tars.gets()) > before


def test_a_cut_run_of_one_package_is_not_joined_to_the_bytes_of_another(serve, tmp_path):
    """The partial archive is tied to its link; a different link starts from byte 0."""
    cutting = [True]

    def hook(h):
        if cutting[0] and h.path == "/a" and h.command == "GET" and not h.headers["Range"].startswith("bytes=0-"):
            return reply(h, 503)
        return False

    tars = serve({"/a": good_package(), "/b": good_package()}, hook)
    with pytest.raises(nopacs.Error) as err:
        nopacs.fetch_package(tars.base + "/a", tmp_path, piece=1024)
    assert err.value.code == grpc.StatusCode.UNAVAILABLE
    assert (tmp_path / "package.tar").stat().st_size == 1024
    cutting[0] = False
    tars.seen.clear()
    assert nopacs.fetch_package(tars.base + "/b", tmp_path, piece=1024) == 2
    assert tars.gets()[0][2] == "bytes=0-1023"


def test_a_cut_run_of_the_same_link_is_resumed_from_its_end(serve, tmp_path):
    cutting = [True]

    def hook(h):
        if cutting[0] and h.command == "GET" and not h.headers["Range"].startswith("bytes=0-"):
            return reply(h, 503)
        return False

    tars = serve({"/a": good_package()}, hook)
    with pytest.raises(nopacs.Error):
        nopacs.fetch_package(tars.base + "/a", tmp_path, piece=1024)
    cutting[0] = False
    tars.seen.clear()
    assert nopacs.fetch_package(tars.base + "/a", tmp_path, piece=1024) == 2
    assert tars.gets()[0][2] == "bytes=1024-2047"


def test_a_range_answer_that_is_not_the_range_asked_is_refused(serve, tmp_path):
    body = good_package()

    def hook(h):
        if h.command != "GET":
            return False
        return reply(h, 206, {"Content-Range": f"bytes 0-{len(body) - 1}/{len(body) + 1}"}, body)

    tars = serve({"/a": body}, hook)
    with pytest.raises(nopacs.Error) as err:
        nopacs.fetch_package(tars.base + "/a", tmp_path)
    assert err.value.code == grpc.StatusCode.DATA_LOSS


def test_an_archive_past_max_bytes_is_refused_before_a_byte_is_fetched(serve, tmp_path):
    tars = serve({"/a": good_package()})
    with pytest.raises(nopacs.Error) as err:
        nopacs.fetch_package(tars.base + "/a", tmp_path, max_bytes=1000)
    assert err.value.code == grpc.StatusCode.RESOURCE_EXHAUSTED
    assert tars.gets() == []


def test_no_redirect_is_followed(serve, tmp_path):
    """An https link must not be taken to another place, an http one least of all."""
    target = serve({"/a": good_package()})
    tars = serve({}, lambda h: reply(h, 302, {"Location": target.base + "/a"}))
    with pytest.raises(nopacs.Error):
        nopacs.fetch_package(tars.base + "/a", tmp_path)
    assert target.seen == []


def test_the_errors_are_the_clients_with_the_codes_typescript_raises(serve, tmp_path):
    """A broken connection is UNAVAILABLE, a refusal carries the server's code, a server without ranges is UNIMPLEMENTED."""
    down = serve({"/a": good_package()}, lambda h: reply(h, 503) if h.command == "GET" else False)
    with pytest.raises(nopacs.Error) as err:
        nopacs.fetch_package(down.base + "/a", tmp_path / "down")
    assert err.value.code == grpc.StatusCode.UNAVAILABLE

    gone = serve({"/a": good_package()},
                 lambda h: reply(h, 404, {}, b'{"code": "not_found", "message": "ended"}') if h.command == "GET" else False)
    with pytest.raises(nopacs.Error) as err:
        nopacs.fetch_package(gone.base + "/a", tmp_path / "gone")
    assert err.value.code == grpc.StatusCode.NOT_FOUND

    plain = serve({}, lambda h: reply(h, 200, {}, b"") if h.command == "HEAD" else False)
    with pytest.raises(nopacs.Error) as err:
        nopacs.fetch_package(plain.base + "/a", tmp_path / "plain")
    assert err.value.code == grpc.StatusCode.UNIMPLEMENTED

    notar = serve({"/a": b"this is not a tar" * 100})
    with pytest.raises(nopacs.Error) as err:
        nopacs.fetch_package(notar.base + "/a", tmp_path / "notar")
    assert err.value.code == grpc.StatusCode.DATA_LOSS


@pytest.mark.parametrize("name,entries", [
    ("leaves-the-folder", [("pkg/../../evil", b"x", tarfile.REGTYPE)]),
    ("absolute", [("/etc/evil", b"x", tarfile.REGTYPE)]),
    ("symlink", [("pkg/link", b"", tarfile.SYMTYPE)]),
    ("hardlink", [("pkg/link", b"", tarfile.LNKTYPE)]),
    ("two-folders", [("one/f", b"x", tarfile.REGTYPE), ("two/f", b"y", tarfile.REGTYPE)]),
])
def test_a_hostile_archive_is_refused_before_any_file_is_written(name, entries, tmp_path):
    """The refusal comes first, so a second top folder leaves nothing behind either."""
    archive = tmp_path / f"{name}.tar"
    archive.write_bytes(make_tar(entries))
    into = tmp_path / name / "files"
    with pytest.raises(ValueError):
        package.extract(archive, into)
    assert list(into.iterdir()) == []
    assert not (tmp_path / "evil").exists()
