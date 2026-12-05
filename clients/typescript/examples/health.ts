/**
 * Say whether a server is up, before anything that needs a key.
 *
 * Asks the server's health service, which needs no key and is sent none, and
 * prints "serving" or "not serving". Exit status 0 when it serves, 1 when it
 * does not, 2 when it could not be reached.
 *
 *     NOPACS_URL=https://nopacs.example.org:8443 node health.js
 *
 * No key is given: a client made without one can ask the health service and
 * nothing else. In your own project import the client from "nopacs/node".
 */
import { NopacsError, createNopacsClient } from "../src/node.js";

const baseUrl = process.env.NOPACS_URL ?? "http://127.0.0.1:8443";
const nopacs = createNopacsClient({ baseUrl, timeoutMs: 5000 });

try {
  const serving = await nopacs.health();
  console.log(serving ? "serving" : "not serving");
  process.exitCode = serving ? 0 : 1;
} catch (err) {
  if (!(err instanceof NopacsError)) throw err;
  console.error(`no answer from ${baseUrl}: ${err.rawMessage}`);
  process.exitCode = 2;
}
