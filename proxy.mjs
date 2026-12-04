#!/usr/bin/env node
/**
 * Host-routing proxy for local development.
 *
 * One port, one address per app:
 *
 *   http://unrom.localhost:7357      -> 127.0.0.1:5200
 *   http://hardvoxel.localhost:7357  -> 127.0.0.1:5173
 *
 * The mappings live in proxy.json next to this file and are re-read when it
 * changes, so adding an app does not need a restart. Requests keep their
 * original Host header, which is what lets the upstream server tell apps apart
 * by name (Vite already allows *.localhost hosts). WebSocket upgrades are
 * tunnelled as-is, so HMR works through the proxy.
 *
 * The phone reaches the same URLs because it only needs one `adb reverse` for
 * this port; see dev-tunnel.
 */
import fs from "node:fs";
import http from "node:http";
import net from "node:net";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

const HERE = dirname(fileURLToPath(import.meta.url));
const CONFIG_PATH = process.env.DEV_PROXY_CONFIG ?? join(HERE, "proxy.json");

function validPort(value, label) {
  const port = Number(value);
  if (!Number.isInteger(port) || port < 1 || port > 65535) {
    throw new Error(`${label} is not a valid port: ${JSON.stringify(value)}`);
  }
  return port;
}

function load() {
  const config = JSON.parse(fs.readFileSync(CONFIG_PATH, "utf8"));
  const port = validPort(config.port ?? 7357, '"port"');
  const apps = new Map();
  for (const [host, upstream] of Object.entries(config.apps ?? {})) {
    apps.set(
      host.toLowerCase(),
      validPort(upstream, `apps[${JSON.stringify(host)}]`),
    );
  }
  const phone =
    config.phone === undefined ? undefined : validPort(config.phone, '"phone"');
  return { port, apps, phone };
}

let config = load();
let listeningPort = config.port;

const LOOPBACK = new Set(["127.0.0.1", "localhost", "::1", "0.0.0.0"]);

function hostOnly(hostHeader) {
  const raw = String(hostHeader ?? "").trim().toLowerCase();
  if (raw.startsWith("[")) {
    const end = raw.indexOf("]");
    if (end !== -1) return raw.slice(1, end);
  }
  const colon = raw.indexOf(":");
  return colon === -1 ? raw : raw.slice(0, colon);
}

function upstreamFor(hostHeader) {
  const host = hostOnly(hostHeader);
  const mapped = config.apps.get(host);
  if (mapped !== undefined) return mapped;
  // Mobile tooling that can only address an IP (Tauri's `--host`) reaches the
  // proxy as 127.0.0.1 over the tunnel, so it cannot carry a hostname. Route
  // that to whatever project is currently being tested on the phone.
  if (config.phone !== undefined && LOOPBACK.has(host)) return config.phone;
  return undefined;
}

function describe() {
  const apps = [...config.apps]
    .map(([host, port]) => `  http://${host}:${listeningPort}  ->  127.0.0.1:${port}`)
    .join("\n");
  const phone =
    config.phone === undefined
      ? ""
      : `\n  http://127.0.0.1:${listeningPort} (phone)  ->  127.0.0.1:${config.phone}`;
  return apps + phone;
}

const HOP_BY_HOP = new Set([
  "connection",
  "proxy-connection",
  "keep-alive",
  "te",
  "trailer",
  "transfer-encoding",
  "upgrade",
  "proxy-authenticate",
  "proxy-authorization",
]);

/** Drop headers that only apply to a single hop, plus anything named in Connection. */
function stripHopByHop(headers) {
  const drop = new Set(HOP_BY_HOP);
  for (const token of String(headers.connection ?? "").split(",")) {
    const name = token.trim().toLowerCase();
    if (name) drop.add(name);
  }
  const kept = {};
  for (const [name, value] of Object.entries(headers)) {
    if (!drop.has(name.toLowerCase())) kept[name] = value;
  }
  return kept;
}

const server = http.createServer((req, res) => {
  const upstream = upstreamFor(req.headers.host);
  if (upstream === undefined) {
    res.writeHead(404, { "content-type": "text/plain; charset=utf-8" });
    res.end(`No app for ${req.headers.host}\n\nKnown hosts:\n${describe()}\n`);
    return;
  }

  const proxied = http.request(
    {
      host: "127.0.0.1",
      port: upstream,
      method: req.method,
      path: req.url,
      headers: stripHopByHop(req.headers),
    },
    (response) => {
      res.writeHead(
        response.statusCode ?? 502,
        stripHopByHop(response.headers),
      );

      // If the upstream aborts mid-body, `pipe` does not close the client on
      // its own; without this the request hangs until the client gives up.
      const drop = () => {
        if (!res.writableEnded) res.destroy();
        proxied.destroy();
      };
      response.on("error", drop);
      response.on("aborted", drop);

      response.pipe(res);
    },
  );

  res.on("close", () => {
    if (!proxied.destroyed) proxied.destroy();
  });

  proxied.on("error", (error) => {
    if (res.headersSent) {
      res.destroy();
      return;
    }
    res.writeHead(502, { "content-type": "text/plain; charset=utf-8" });
    res.end(
      `Upstream 127.0.0.1:${upstream} failed: ${error.message}\n` +
        `Is the dev server running, bound to 127.0.0.1 (not just ::1)?\n`,
    );
  });

  req.pipe(proxied);
});

server.on("upgrade", (req, socket, head) => {
  const upstream = upstreamFor(req.headers.host);
  if (upstream === undefined) {
    socket.destroy();
    return;
  }

  const target = net.connect(upstream, "127.0.0.1", () => {
    const lines = [`${req.method} ${req.url} HTTP/1.1`];
    for (let i = 0; i < req.rawHeaders.length; i += 2) {
      lines.push(`${req.rawHeaders[i]}: ${req.rawHeaders[i + 1]}`);
    }
    target.write(`${lines.join("\r\n")}\r\n\r\n`);
    if (head?.length) target.write(head);
    target.pipe(socket);
    socket.pipe(target);
  });

  target.on("error", () => socket.destroy());
  socket.on("error", () => target.destroy());
  socket.on("close", () => target.destroy());
});

process.on("SIGINT", () => process.exit(130));
process.on("SIGTERM", () => process.exit(143));

fs.watchFile(CONFIG_PATH, { interval: 1000 }, () => {
  let next;
  try {
    next = load();
  } catch (error) {
    console.error(`[dev-proxy] config not reloaded: ${error.message}`);
    return;
  }

  if (next.port !== listeningPort) {
    console.warn(
      `[dev-proxy] "port" is ${next.port}, but the proxy is listening on ` +
        `${listeningPort}; restart dev-proxy to change it`,
    );
  }

  config = next;
  console.log(`[dev-proxy] reloaded\n${describe()}`);
});

server.listen(listeningPort, "127.0.0.1", () => {
  console.log(`[dev-proxy] http://127.0.0.1:${listeningPort}\n${describe()}`);
});
