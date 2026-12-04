/**
 * Black-box tests for the Go proxy, driven through its config file and socket.
 *
 * Each test locks in a contract the proxy is expected to keep: routing, failure
 * reporting, WebSocket tunneling, reload behaviour and header hygiene.
 */
import assert from "node:assert/strict";
import fs from "node:fs";
import http from "node:http";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import { test } from "node:test";

import {
  canConnect,
  freePort,
  rawRequest,
  request,
  runProxyProcess,
  sleep,
  startProxy,
  startUpstream,
  tempConfigFile,
  upgrade,
  upgradeRequest,
  waitForLog,
} from "./helpers.mjs";

test("routes by host and preserves the original Host header", async (t) => {
  const upstream = await startUpstream("a");
  const proxy = await startProxy({ apps: { "a.localhost": upstream.port } });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  const res = await request(proxy.port, `a.localhost:${proxy.port}`);

  assert.equal(res.status, 200);
  assert.match(res.body, /upstream a/);
  assert.equal(upstream.requests[0].headers.host, `a.localhost:${proxy.port}`);
});

test("answers 404 listing known hosts for an unknown host", async (t) => {
  const upstream = await startUpstream("a");
  const proxy = await startProxy({ apps: { "a.localhost": upstream.port } });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  const res = await request(proxy.port, "nope.localhost");

  assert.equal(res.status, 404);
  assert.match(res.body, /No app for nope\.localhost/);
  assert.match(res.body, /a\.localhost/);
});

test("answers 502 with a binding hint when the upstream is down", async (t) => {
  const deadPort = await freePort();
  const proxy = await startProxy({ apps: { "dead.localhost": deadPort } });
  t.after(() => proxy.stop());

  const res = await request(proxy.port, "dead.localhost");

  assert.equal(res.status, 502);
  assert.match(res.body, /Upstream 127\.0\.0\.1:\d+ failed/);
  assert.match(res.body, /127\.0\.0\.1 \(not just ::1\)/);
});

test("tunnels WebSocket upgrade bytes end to end", async (t) => {
  const upstream = await startUpstream("ws");
  const proxy = await startProxy({ apps: { "ws.localhost": upstream.port } });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  const { socket, status } = await upgrade(proxy.port, "ws.localhost");
  t.after(() => socket.destroy());

  assert.equal(status, 101);
  socket.write("ping through the tunnel");
  const echoed = await new Promise((resolve) =>
    socket.once("data", (data) => resolve(data.toString())),
  );

  assert.equal(echoed, "ping through the tunnel");
});

test("reloads proxy.json and routes newly added apps", async (t) => {
  const upstream = await startUpstream("late");
  const proxy = await startProxy({ apps: {} });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  assert.equal((await request(proxy.port, "late.localhost")).status, 404);

  const from = proxy.log().length;
  proxy.write({ apps: { "late.localhost": upstream.port } });
  await waitForLog(proxy, /late\.localhost/, { from });

  assert.equal((await request(proxy.port, "late.localhost")).status, 200);
});

test("keeps the previous config when proxy.json is not valid JSON", async (t) => {
  const upstream = await startUpstream("stable");
  const proxy = await startProxy({ apps: { "stable.localhost": upstream.port } });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  const from = proxy.log().length;
  fs.writeFileSync(proxy.configPath, "{ this is not json");
  await waitForLog(proxy, /config not reloaded/, { from });

  assert.equal((await request(proxy.port, "stable.localhost")).status, 200);
});

test("handles a reloaded port change without advertising a dead address", async (t) => {
  const upstream = await startUpstream("a");
  const proxy = await startProxy({ apps: { "a.localhost": upstream.port } });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  const newPort = await freePort();
  const from = proxy.log().length;
  proxy.write({ port: newPort, apps: { "a.localhost": upstream.port } });
  await waitForLog(proxy, /restart/i, { from });

  // Either fix is acceptable: move the listener, or say a restart is needed.
  const listeningOnNewPort = await canConnect(newPort);
  const saysRestart = /restart/i.test(proxy.log().slice(from));

  assert.ok(
    listeningOnNewPort || saysRestart,
    `After a port change the proxy advertises :${newPort} but keeps ` +
      `listening on ${proxy.port}.\n${proxy.log().slice(from)}`,
  );
});

test("routes bracketed IPv6 host headers like other loopback hosts", async (t) => {
  const upstream = await startUpstream("phone");
  const proxy = await startProxy({ phone: upstream.port, apps: {} });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  const res = await request(proxy.port, `[::1]:${proxy.port}`);

  assert.equal(
    res.status,
    200,
    `Host "[::1]:${proxy.port}" should route to the phone upstream like any ` +
      `other loopback address, but got ${res.status}.\n${res.body}`,
  );
});

test("never falls back to port 80 for invalid config values", async (t) => {
  const upstream = await startUpstream("good");
  const proxy = await startProxy({ apps: { "good.localhost": upstream.port } });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  const from = proxy.log().length;
  proxy.write({
    apps: { "good.localhost": upstream.port, "bad.localhost": "nope" },
  });
  await waitForLog(proxy, /config not reloaded/, { from });

  assert.match(proxy.log().slice(from), /bad\.localhost.*not a valid port/);
  assert.equal(
    (await request(proxy.port, "bad.localhost")).status,
    404,
    'A non-numeric upstream must not be routed (Number("nope") is NaN, which Node treats as :80).',
  );
  assert.equal(
    (await request(proxy.port, "good.localhost")).status,
    200,
    "A rejected config must not take down the rest of the proxy.",
  );

  for (const [label, patch, expected] of [
    ["phone", { phone: "nope", apps: { "good.localhost": upstream.port } }, /"phone".*not a valid port/],
    ["port", { port: 0, apps: { "good.localhost": upstream.port } }, /"port".*not a valid port/],
  ]) {
    const start = proxy.log().length;
    proxy.write(patch);
    await waitForLog(proxy, /config not reloaded/, { from: start });
    assert.match(
      proxy.log().slice(start),
      expected,
      `an invalid ${label} should be named in the error`,
    );
  }
});

test("strips hop-by-hop headers in both directions", async (t) => {
  const upstream = await startUpstream("hop");
  const proxy = await startProxy({ apps: { "hop.localhost": upstream.port } });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  const res = await request(proxy.port, "hop.localhost", {
    headers: {
      connection: "X-Hop, keep-alive",
      "x-hop": "secret",
      te: "trailers",
      "proxy-authorization": "Basic czNjcjN0",
    },
  });

  const seen = upstream.requests[0].headers;
  assert.equal(seen["x-hop"], undefined, "X-Hop was named in Connection and must not reach the upstream");
  assert.ok(
    seen.te === undefined || seen.te === "trailers",
    "TE is hop-by-hop; only the RFC-permitted TE: trailers may be forwarded",
  );
  assert.equal(seen["proxy-authorization"], undefined, "Proxy-Authorization is hop-by-hop");
  assert.equal(
    res.headers["x-up-hop"],
    undefined,
    "A response header named in the upstream's Connection header leaked to the client",
  );
});

test("forwards the method, path, query string and body", async (t) => {
  const upstream = await startUpstream("echo");
  const proxy = await startProxy({ apps: { "echo.localhost": upstream.port } });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  const res = await request(proxy.port, "echo.localhost", {
    method: "POST",
    path: "/echo/one?x=1&y=two",
    body: "hello=world",
    headers: { "content-type": "application/x-www-form-urlencoded" },
  });

  assert.equal(res.status, 200);
  const seen = upstream.requests.at(-1);
  assert.equal(seen.method, "POST");
  assert.equal(seen.url, "/echo/one?x=1&y=two");
  assert.equal(seen.body, "hello=world");
  assert.equal(seen.headers["content-type"], "application/x-www-form-urlencoded");
});

test("forwards HEAD requests without a response body", async (t) => {
  const upstream = await startUpstream("head");
  const proxy = await startProxy({ apps: { "head.localhost": upstream.port } });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  const res = await request(proxy.port, "head.localhost", { method: "HEAD" });

  assert.equal(res.status, 200);
  assert.equal(res.body, "");
  assert.equal(upstream.requests.at(-1).method, "HEAD");
});

test("passes 204 and 304 responses through without a body", async (t) => {
  const upstream = await startUpstream("status");
  const proxy = await startProxy({ apps: { "status.localhost": upstream.port } });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  for (const status of [204, 304]) {
    const res = await request(proxy.port, "status.localhost", {
      path: `/status/${status}`,
    });
    assert.equal(res.status, status);
    assert.equal(res.body, "");
  }
});

test("streams a chunked response as it arrives", async (t) => {
  const upstream = await startUpstream("stream");
  const proxy = await startProxy({ apps: { "s.localhost": upstream.port } });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  const res = await request(proxy.port, "s.localhost", { path: "/stream" });

  assert.equal(res.status, 200);
  assert.equal(res.body, "one:two:three");
  assert.match(res.headers["content-type"], /text\/event-stream/);
});

test("forwards a 1 MiB body intact", async (t) => {
  const upstream = await startUpstream("big");
  const proxy = await startProxy({ apps: { "big.localhost": upstream.port } });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  const res = await request(proxy.port, "big.localhost", { path: "/big" });

  assert.equal(res.status, 200);
  assert.equal(Buffer.byteLength(res.body), 1024 * 1024);
  assert.match(res.body, /^a+$/);
});

test("survives a client aborting mid-stream", async (t) => {
  const upstream = await startUpstream("slow");
  const proxy = await startProxy({ apps: { "slow.localhost": upstream.port } });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  await new Promise((resolve) => {
    const req = http.request(
      {
        host: "127.0.0.1",
        port: proxy.port,
        path: "/slow",
        agent: false,
        headers: { host: "slow.localhost" },
      },
      (res) => {
        res.once("data", () => {
          res.destroy();
          resolve();
        });
      },
    );
    req.on("error", resolve);
    req.end();
  });

  await sleep(200);
  const after = await request(proxy.port, "slow.localhost", { path: "/status/204" });

  assert.equal(after.status, 204);
  assert.equal(proxy.child.exitCode, null, "the proxy died after a client abort");
});

test("survives an upstream dropping the connection after headers", async (t) => {
  const upstream = await startUpstream("drop");
  const proxy = await startProxy({ apps: { "drop.localhost": upstream.port } });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  const outcome = await new Promise((resolve) => {
    const req = http.request(
      {
        host: "127.0.0.1",
        port: proxy.port,
        path: "/drop",
        agent: false,
        headers: { host: "drop.localhost" },
      },
      (res) => {
        res.on("data", () => {});
        res.once("error", (error) => resolve({ error }));
        res.once("aborted", () => resolve({ aborted: true }));
        res.once("end", () => resolve({ ended: true }));
      },
    );
    req.once("error", (error) => resolve({ error }));
    req.end();
  });

  assert.ok(
    outcome.error || outcome.aborted,
    `expected the broken response to surface, got ${JSON.stringify(outcome)}`,
  );
  assert.equal(proxy.child.exitCode, null, "the proxy died when the upstream dropped");

  const after = await request(proxy.port, "drop.localhost", { path: "/status/204" });
  assert.equal(after.status, 204);
});

test("destroys an upgrade request for an unknown host", async (t) => {
  const upstream = await startUpstream("ws");
  const proxy = await startProxy({ apps: { "ws.localhost": upstream.port } });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  const result = await rawRequest(proxy.port, upgradeRequest("nope.localhost"));

  assert.ok(result.closed, "the upgrade socket should be closed, not left hanging");
  assert.doesNotMatch(result.data, /101 Switching Protocols/);
  assert.equal(proxy.child.exitCode, null);
});

test("reloads when proxy.json is replaced by an atomic rename", async (t) => {
  const upstream = await startUpstream("renamed");
  const proxy = await startProxy({ apps: {} });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  const from = proxy.log().length;
  const temporary = `${proxy.configPath}.tmp`;
  fs.writeFileSync(
    temporary,
    `${JSON.stringify({ port: proxy.port, apps: { "renamed.localhost": upstream.port } })}\n`,
  );
  fs.renameSync(temporary, proxy.configPath);
  await waitForLog(proxy, /renamed\.localhost/, { from });

  assert.equal((await request(proxy.port, "renamed.localhost")).status, 200);
});

test("keeps serving when proxy.json is deleted", async (t) => {
  const upstream = await startUpstream("kept");
  const proxy = await startProxy({ apps: { "kept.localhost": upstream.port } });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  const from = proxy.log().length;
  fs.unlinkSync(proxy.configPath);
  await waitForLog(proxy, /config not reloaded/, { from, timeout: 8000 });

  assert.equal((await request(proxy.port, "kept.localhost")).status, 200);
});

test("applies the last of two rapid config edits", async (t) => {
  const upstream = await startUpstream("rapid");
  const proxy = await startProxy({ apps: {} });
  t.after(async () => {
    await proxy.stop();
    await upstream.close();
  });

  proxy.write({ apps: { "first.localhost": upstream.port } });
  proxy.write({ apps: { "second.localhost": upstream.port } });
  await waitForLog(proxy, /second\.localhost/, { timeout: 8000 });

  assert.equal((await request(proxy.port, "second.localhost")).status, 200);
  assert.equal((await request(proxy.port, "first.localhost")).status, 404);
});

test("exits with an error when the listen port is taken", async (t) => {
  const blocker = net.createServer();
  await new Promise((resolve) => blocker.listen(0, "127.0.0.1", resolve));
  const port = blocker.address().port;
  t.after(() => blocker.close());

  const configPath = tempConfigFile({ port, apps: {} });
  t.after(() => fs.rmSync(path.dirname(configPath), { recursive: true, force: true }));
  const { code, output } = await runProxyProcess(configPath);

  assert.notEqual(code, 0);
  assert.match(output, /EADDRINUSE|address already in use/i);
});

test("exits with an error when the config file is missing", async (t) => {
  const configPath = path.join(
    fs.mkdtempSync(path.join(os.tmpdir(), "devhost-missing-")),
    "proxy.json",
  );
  t.after(() => fs.rmSync(path.dirname(configPath), { recursive: true, force: true }));
  const { code, output } = await runProxyProcess(configPath);

  assert.notEqual(code, 0);
  assert.match(output, /ENOENT|no such file/i);
});
