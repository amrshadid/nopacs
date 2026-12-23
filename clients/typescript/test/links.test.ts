// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from "vitest";

import { inspect } from "node:util";

import { makeLinks } from "../src/browser.js";
import type { NopacsClients } from "../src/core.js";

/** A client whose DataService answers MakeLinks two pages of one link each. */
function stub(tokens: string[]): NopacsClients {
  const makeLinksStub = async (req: { pageToken: string }) => {
    tokens.push(req.pageToken);
    const n = req.pageToken === "" ? 1 : 2;
    return {
      links: [{ instanceId: `1.2.${n}`, url: `/tenants/t/instances/s/e/c/1.2.${n}?link=T${n}`, length: BigInt(n), sha256: "ab".repeat(32), direct: false }],
      expireTime: { seconds: BigInt(1_800_000_000 + n), nanos: 0 },
      nextPageToken: n === 1 ? "p2" : "",
    };
  };
  return { data: { makeLinks: makeLinksStub } } as unknown as NopacsClients;
}

describe("makeLinks", () => {
  it("keeps a base URL's path before each link's path and asks for every page", async () => {
    const tokens: string[] = [];
    const links = await makeLinks(stub(tokens), {
      baseUrl: "https://proxy.example.org/nopacs/", tenant: "t", patientLabel: "s", studyLabel: "e", seriesLabel: "c",
    });
    expect(links.map((l) => l.url)).toEqual([
      "https://proxy.example.org/nopacs/tenants/t/instances/s/e/c/1.2.1?link=T1",
      "https://proxy.example.org/nopacs/tenants/t/instances/s/e/c/1.2.2?link=T2",
    ]);
    expect(tokens).toEqual(["", "p2"]);
    const plain = await makeLinks(stub([]), { baseUrl: "https://h:8443", tenant: "t", patientLabel: "s", studyLabel: "e", seriesLabel: "c" });
    expect(plain[0]!.url).toBe("https://h:8443/tenants/t/instances/s/e/c/1.2.1?link=T1");
  });

  it("keeps the credential URL out of what is printed or serialized, and in `.url`", async () => {
    const [link] = await makeLinks(stub([]), { baseUrl: "https://h:8443", tenant: "t", patientLabel: "s", studyLabel: "e", seriesLabel: "c" });
    expect(link!.url).toContain("link=T1");
    expect(inspect(link)).not.toContain("link=T1");
    expect(inspect(link)).toContain("<redacted>");
    expect(JSON.stringify(link)).not.toContain("link=T1");
    expect(`${JSON.stringify([link])}`).toContain("<redacted>");
  });
});
