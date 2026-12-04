import { spawn } from "node:child_process";
import fs from "node:fs";
import http from "node:http";
import net from "node:net";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const HERE = path.dirname(fileURLToPath(import.meta.url));
export const ROOT = path.dirname(HERE);
export const PROXY = path.join(ROOT, "proxy.mjs");
export const TUNNEL = path.join(ROOT, "bin", "dev-tunnel");
export const INSTALL = path.join(ROOT, "install.sh");

/**
 * Which proxy implementation to exercise. By default the Node one, but
 * `DEVHOST_PROXY_BIN=/path/to/devhost` runs the Go build's `proxy` subcommand
 * against exactly the same tests.
 */
function proxyCommand() {
  const binary = process.env.DEVHOST_PROXY_BIN;
  if (binary) return { command: binary, args: ["proxy"] };
  return { command: process.execPath, args: [PROXY] };
}

export const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

export async function waitFor(
  check,
  { timeout = 5000, interval = 100, message = "condition not met" } = {},
) {
  const deadline = Date.now() + timeout;
  for (;;) {
    if (await check()) return;
    if (Date.now() > deadline) throw new Error(message);
    await sleep(interval);
  }
}

/** Resolve once `pattern` appears in the proxy log after `from`. */
export function waitForLog(
  handle,
  pattern,
  { timeout = 6000, from = 0 } = {},
) {
  return waitFor(() => pattern.test(handle.log().slice(from)), {
    timeout,
    message: `log never matched ${pattern}\n${handle.log().slice(from)}`,
  });
}

export function freePort() {
  return new Promise((resolve, reject) => {
    const server = net.createServer();
    server.once("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const { port } = server.address();
      server.close(() => resolve(port));
    });
  });
}

export function canConnect(port) {
  return new Promise((resolve) => {
    const socket = net.connect({ host: "127.0.0.1", port });
    const done = (value) => {
      socket.destroy();
      resolve(value);
    };
    socket.setTimeout(500, () => done(false));
    socket.once("connect", () => done(true));
    socket.once("error", () => done(false));
  });
}

export function writeConfig(configPath, config) {
  fs.writeFileSync(configPath, `${JSON.stringify(config, null, 2)}\n`);
}

/** Write a config into a fresh temp directory and return its path. */
export function tempConfigFile(config) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "devhost-run-"));
  const configPath = path.join(dir, "proxy.json");
  writeConfig(configPath, config);
  return configPath;
}

/**
 * Start proxy.mjs against a throwaway config whose port is free.
 * Retries on the small race between probing a free port and binding it.
 */
export async function startProxy(initial = {}) {
  let lastError;

  for (let attempt = 0; attempt < 5; attempt++) {
    const port = await freePort();
    const dir = fs.mkdtempSync(path.join(os.tmpdir(), "devhost-proxy-"));
    const configPath = path.join(dir, "proxy.json");
    writeConfig(configPath, { port, ...initial });

    const { command, args } = proxyCommand();
    const child = spawn(command, args, {
      env: { ...process.env, DEV_PROXY_CONFIG: configPath },
      stdio: ["ignore", "pipe", "pipe"],
    });

    let log = "";
    let exited = null;
    child.stdout.setEncoding("utf8");
    child.stderr.setEncoding("utf8");
    child.stdout.on("data", (data) => (log += data));
    child.stderr.on("data", (data) => (log += data));
    child.on("exit", (code, signal) => (exited = { code, signal }));

    try {
      await waitFor(
        () => log.includes(`http://127.0.0.1:${port}`) || exited !== null,
        { timeout: 5000, message: `proxy did not start\n${log}` },
      );
    } catch (error) {
      lastError = error;
      child.kill("SIGKILL");
      fs.rmSync(dir, { recursive: true, force: true });
      continue;
    }

    if (exited) {
      lastError = new Error(`proxy exited (${JSON.stringify(exited)})\n${log}`);
      fs.rmSync(dir, { recursive: true, force: true });
      continue;
    }

    return {
      port,
      configPath,
      child,
      log: () => log,
      write(config) {
        writeConfig(configPath, { port, ...config });
      },
      async stop() {
        if (!exited) {
          const done = new Promise((resolve) => child.once("exit", resolve));
          child.kill("SIGTERM");
          await Promise.race([done, sleep(1000)]);
          if (!exited) child.kill("SIGKILL");
        }
        fs.rmSync(dir, { recursive: true, force: true });
      },
    };
  }

  throw lastError ?? new Error("could not start the proxy");
}

/** Run the proxy once and resolve when it exits (used for startup failures). */
export function runProxyProcess(configPath) {
  return new Promise((resolve) => {
    const { command, args } = proxyCommand();
    const child = spawn(command, args, {
      env: { ...process.env, DEV_PROXY_CONFIG: configPath },
      stdio: ["ignore", "pipe", "pipe"],
    });
    let output = "";
    child.stdout.setEncoding("utf8");
    child.stderr.setEncoding("utf8");
    child.stdout.on("data", (data) => (output += data));
    child.stderr.on("data", (data) => (output += data));
    child.on("exit", (code, signal) => resolve({ code, signal, output }));
  });
}

export async function startUpstream(name) {
  const requests = [];
  const sockets = new Set();
  const big = Buffer.alloc(1024 * 1024, 0x61);

  const server = http.createServer((req, res) => {
    res.on("error", () => {});
    let body = "";
    req.setEncoding("utf8");
    req.on("data", (chunk) => (body += chunk));
    req.on("end", () => {
      requests.push({
        method: req.method,
        url: req.url,
        headers: req.headers,
        body,
      });

      const status = /^\/status\/(\d{3})$/.exec(req.url ?? "");
      if (status) {
        res.writeHead(Number(status[1]));
        res.end();
        return;
      }

      if (req.url === "/stream") {
        res.writeHead(200, { "content-type": "text/event-stream" });
        res.write("one:");
        setTimeout(() => {
          if (res.destroyed) return;
          res.write("two:");
          setTimeout(() => {
            if (!res.destroyed) res.end("three");
          }, 50);
        }, 50);
        return;
      }

      if (req.url === "/slow") {
        res.writeHead(200, { "content-type": "text/plain" });
        res.write("first:");
        setTimeout(() => {
          if (!res.destroyed) res.end("last");
        }, 600);
        return;
      }

      if (req.url === "/drop") {
        res.writeHead(200, {
          "content-type": "text/plain",
          "content-length": "1000",
        });
        // Send the headers and a partial body, then reset the connection.
        res.write("partial", () => res.socket?.destroy());
        return;
      }

      if (req.url === "/big") {
        res.writeHead(200, { "content-type": "application/octet-stream" });
        res.end(big);
        return;
      }

      const hopByHop =
        name === "hop" ? { connection: "X-Up-Hop", "x-up-hop": "1" } : {};
      res.writeHead(200, {
        "content-type": "text/plain; charset=utf-8",
        "x-upstream": name,
        ...hopByHop,
      });
      res.end(`upstream ${name} host=${req.headers.host}`);
    });
  });

  server.on("upgrade", (req, socket) => {
    if (req.url === "/refuse") {
      socket.end("HTTP/1.1 400 Bad Request\r\nContent-Length: 0\r\n\r\n");
      return;
    }
    socket.write(
      "HTTP/1.1 101 Switching Protocols\r\n" +
        "Upgrade: websocket\r\n" +
        "Connection: Upgrade\r\n\r\n",
    );
    socket.on("data", (chunk) => socket.write(chunk));
    socket.on("error", () => {});
  });

  // Upgraded sockets are detached from the HTTP server, so `close()` alone
  // would wait forever. Track every socket and destroy them explicitly.
  server.on("connection", (socket) => {
    sockets.add(socket);
    socket.on("close", () => sockets.delete(socket));
  });

  await new Promise((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", resolve);
  });

  return {
    port: server.address().port,
    requests,
    async close() {
      for (const socket of sockets) socket.destroy();
      await new Promise((resolve) => server.close(resolve));
    },
  };
}

export function request(
  port,
  host,
  { path: requestPath = "/", method = "GET", headers = {}, body } = {},
) {
  return new Promise((resolve, reject) => {
    const req = http.request(
      {
        host: "127.0.0.1",
        port,
        path: requestPath,
        method,
        agent: false,
        headers: { host, ...headers },
      },
      (res) => {
        let text = "";
        res.setEncoding("utf8");
        res.on("data", (chunk) => (text += chunk));
        res.on("end", () =>
          resolve({ status: res.statusCode, headers: res.headers, body: text }),
        );
      },
    );
    req.on("error", reject);
    if (body !== undefined) req.write(body);
    req.end();
  });
}

/** Open an HTTP/1.1 Upgrade through the proxy and return the raw socket. */
export function upgrade(port, host, requestPath = "/") {
  return new Promise((resolve, reject) => {
    const socket = net.connect({ host: "127.0.0.1", port });
    let buffer = "";
    const onData = (chunk) => {
      buffer += chunk.toString("latin1");
      const end = buffer.indexOf("\r\n\r\n");
      if (end === -1) return;
      socket.off("data", onData);
      const head = buffer.slice(0, end).split("\r\n");
      resolve({
        socket,
        status: Number(head[0].split(" ")[1]),
        rest: buffer.slice(end + 4),
      });
    };
    socket.on("data", onData);
    socket.on("error", reject);
    socket.once("connect", () => {
      socket.write(
        `GET ${requestPath} HTTP/1.1\r\n` +
          `Host: ${host}\r\n` +
          "Connection: Upgrade\r\n" +
          "Upgrade: websocket\r\n" +
          "Sec-WebSocket-Version: 13\r\n" +
          "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n",
      );
    });
  });
}

export function upgradeRequest(host, requestPath = "/") {
  return (
    `GET ${requestPath} HTTP/1.1\r\n` +
    `Host: ${host}\r\n` +
    "Connection: Upgrade\r\n" +
    "Upgrade: websocket\r\n" +
    "Sec-WebSocket-Version: 13\r\n" +
    "Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n"
  );
}

/** Write raw bytes and resolve when the peer closes (or the timeout fires). */
export function rawRequest(port, payload, { timeout = 2000 } = {}) {
  return new Promise((resolve) => {
    const socket = net.connect({ host: "127.0.0.1", port });
    let data = "";
    let settled = false;
    const finish = (result) => {
      if (settled) return;
      settled = true;
      socket.destroy();
      resolve(result);
    };
    socket.setTimeout(timeout, () => finish({ data, closed: false, timedOut: true }));
    socket.on("data", (chunk) => (data += chunk.toString("latin1")));
    socket.once("close", () => finish({ data, closed: true, timedOut: false }));
    socket.once("error", () => finish({ data, closed: true, timedOut: false }));
    socket.once("connect", () => socket.write(payload));
  });
}
