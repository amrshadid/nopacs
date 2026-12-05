# SPDX-License-Identifier: Apache-2.0
"""make_links without a server: how links are joined to an address, and every page asked for."""

from nopacs.export import HttpTarget
from nopacs.links import make_links
from nopacs.v1 import data_pb2


class _Data:
    """A DataService stub that answers MakeLinks two pages of one link each."""

    def __init__(self):
        self.tokens = []

    def MakeLinks(self, request):
        self.tokens.append(request.page_token)
        res = data_pb2.MakeLinksResponse()
        n = 1 if request.page_token == "" else 2
        res.links.add(instance_id=f"1.2.{n}", url=f"/tenants/t/instances/s/e/c/1.2.{n}?link=T{n}", length=n, sha256="ab" * 32)
        res.expire_time.FromSeconds(1_800_000_000 + n)
        if n == 1:
            res.next_page_token = "p2"
        return res


class _Client:
    def __init__(self):
        self.data = _Data()


def test_links_keep_a_base_urls_path_and_follow_every_page():
    """A base URL's path prefix stays before the link's path; without one the client's scheme, host and port."""
    target = HttpTarget.of("127.0.0.1:8443", "k", True, None, 5.0)
    client = _Client()
    links = make_links(client, target, "t", "s", "e", "c", base="https://proxy.example.org/nopacs/")
    assert [link.url for link in links] == [
        "https://proxy.example.org/nopacs/tenants/t/instances/s/e/c/1.2.1?link=T1",
        "https://proxy.example.org/nopacs/tenants/t/instances/s/e/c/1.2.2?link=T2",
    ]
    assert client.data.tokens == ["", "p2"]
    plain = make_links(_Client(), target, "t", "s", "e", "c")
    assert plain[0].url == "https://127.0.0.1:8443/tenants/t/instances/s/e/c/1.2.1?link=T1"
