// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from "node:fs";
import { join } from "node:path";
import { describe, expect, inject, it } from "vitest";

import { Reason } from "../src/browser.js";

/** The reasons internal/fault/reason.go names, read from its constants. */
function serverReasons(repo: string): string[] {
  const text = readFileSync(join(repo, "internal", "fault", "reason.go"), "utf8");
  return [...text.matchAll(/^\s*Reason\w+\s*=\s*"([A-Z_]+)"/gm)].map((m) => m[1]!);
}

describe("Reason", () => {
  it("names every reason the server has, and no other", () => {
    const server = serverReasons(inject("repo"));
    expect(server.length, "no reason found in internal/fault/reason.go: the pattern or the path is wrong").toBeGreaterThan(0);
    expect(Object.values(Reason).sort()).toEqual([...server].sort());
    for (const [name, value] of Object.entries(Reason)) expect(value).toBe(name);
  });

  it("is what the generated reference documents", () => {
    const text = readFileSync(join(inject("repo"), "docs", "reference", "errors.md"), "utf8");
    const documented = [...text.matchAll(/^\| `([A-Z_]+)` \| (?:precondition|not found|unavailable|out of range|aborted) \|/gm)].map((m) => m[1]!);
    expect(documented.sort()).toEqual(serverReasons(inject("repo")).sort());
  });
});
