/**
 * Black-box tests for bin/dev-tunnel, using a fake `adb` on PATH.
 *
 * They lock in the one-shot mapping, device selection and watcher resilience.
 */
import assert from "node:assert/strict";
import { spawn } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { after, test } from "node:test";

import { TUNNEL, sleep, waitFor } from "./helpers.mjs";

const createdDirs = [];
after(() => {
  for (const dir of createdDirs) fs.rmSync(dir, { recursive: true, force: true });
});

const SHIM = `#!/usr/bin/env bash
set -u
state="\${FAKE_ADB_STATE:?}"
if [[ "\${1:-}" == "devices" ]]; then
  echo "List of devices attached"
  cat "$state/devices" 2>/dev/null || true
  exit 0
fi
if [[ "\${1:-}" == "-s" ]]; then
  serial="$2"
  shift 2
  if [[ "\${1:-}" == "reverse" ]]; then
    if [[ "\${2:-}" == "--list" ]]; then
      cat "$state/list-$serial" 2>/dev/null || true
    else
      port="\${2#tcp:}"
      echo "$serial tcp:\${port} tcp:\${port}" >> "$state/list-$serial"
    fi
    exit 0
  fi
fi
echo "fake adb: unsupported args: $*" >&2
exit 1
`;

function sandbox(devices = []) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "devhost-tunnel-"));
  createdDirs.push(dir);
  const binDir = path.join(dir, "bin");
  const stateDir = path.join(dir, "state");
  fs.mkdirSync(binDir);
  fs.mkdirSync(stateDir);

  fs.writeFileSync(path.join(binDir, "adb"), SHIM, { mode: 0o755 });

  const devicesFile = path.join(stateDir, "devices");
  const listPath = (serial) => path.join(stateDir, `list-${serial}`);
  const line = (entry) =>
    Array.isArray(entry) ? `${entry[0]}\t${entry[1]}` : `${entry}\tdevice`;

  const setDevices = (entries) => {
    const rows = entries.map(line);
    fs.writeFileSync(devicesFile, rows.length ? `${rows.join("\n")}\n` : "");
  };
  setDevices(devices);

  return {
    env: {
      ...process.env,
      PATH: `${binDir}:${process.env.PATH}`,
      FAKE_ADB_STATE: stateDir,
      DEV_PROXY_PORT: "7357",
    },
    setDevices,
    seed(serial, port = 7357) {
      fs.writeFileSync(listPath(serial), `${serial} tcp:${port} tcp:${port}\n`);
    },
    clear(serial) {
      fs.rmSync(listPath(serial), { force: true });
    },
    list(serial) {
      try {
        return fs.readFileSync(listPath(serial), "utf8");
      } catch {
        return "";
      }
    },
    mapped: (serial) => fs.existsSync(listPath(serial)),
  };
}

function which(command) {
  for (const dir of (process.env.PATH ?? "").split(path.delimiter)) {
    const candidate = path.join(dir, command);
    if (fs.existsSync(candidate)) return candidate;
  }
  throw new Error(`not found on PATH: ${command}`);
}

/** A PATH with core tools but deliberately without adb. */
function toolchain(commands) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "devhost-bin-"));
  createdDirs.push(dir);
  for (const command of commands) {
    fs.symlinkSync(which(command), path.join(dir, command));
  }
  return dir;
}

function tunnelCommand(args) {
  const binary = process.env.DEVHOST_TUNNEL_BIN;
  if (binary) return { command: binary, args: ["tunnel", ...args] };
  return { command: TUNNEL, args };
}

function run(env, args = []) {
  const { command, args: argv } = tunnelCommand(args);
  return new Promise((resolve) => {
    const child = spawn(command, argv, { env });
    let output = "";
    child.stdout.on("data", (data) => (output += data));
    child.stderr.on("data", (data) => (output += data));
    child.on("exit", (code) => resolve({ code, output }));
  });
}

function watch(env) {
  const { command, args } = tunnelCommand(["--watch"]);
  const child = spawn(command, args, { env });
  let output = "";
  child.stdout.on("data", (data) => (output += data));
  child.stderr.on("data", (data) => (output += data));
  return { child, output: () => output };
}

test("maps the proxy port for a single connected device", async () => {
  const box = sandbox(["SER123"]);

  const { code, output } = await run(box.env);

  assert.equal(code, 0, output);
  assert.match(output, /mapped tcp:7357/);
  assert.match(box.list("SER123"), /tcp:7357\s+tcp:7357/);
});

test("honours ANDROID_SERIAL when several devices are attached", async () => {
  const box = sandbox(["AAA", "BBB"]);

  const { code, output } = await run({ ...box.env, ANDROID_SERIAL: "BBB" });

  assert.equal(code, 0, output);
  assert.match(box.list("BBB"), /tcp:7357/);
  assert.equal(box.list("AAA"), "", "the unselected device must not be mapped");
});

test("maps a device that connects after the watcher starts", async (t) => {
  const box = sandbox([]);
  const watcher = watch(box.env);
  t.after(() => watcher.child.kill("SIGTERM"));

  await sleep(800);
  box.setDevices(["LATE"]);

  await waitFor(() => box.mapped("LATE"), {
    timeout: 8000,
    interval: 200,
    message: `device was never mapped\n${watcher.output()}`,
  });
  assert.equal(watcher.child.exitCode, null, `watcher exited\n${watcher.output()}`);
});

test("--watch stays up when several devices are attached", async (t) => {
  const box = sandbox(["AAA", "BBB"]);
  const watcher = watch(box.env);
  t.after(() => watcher.child.kill("SIGTERM"));

  await sleep(4500);

  assert.equal(
    watcher.child.exitCode,
    null,
    `dev-tunnel --watch exited when two devices were attached; it should keep ` +
      `watching and print the ANDROID_SERIAL hint instead.\n${watcher.output()}`,
  );
  const hints = watcher.output().match(/set ANDROID_SERIAL to choose one/g) ?? [];
  assert.equal(hints.length, 1, `the hint should be logged once, not every poll:\n${watcher.output()}`);
});

test("--watch stays up when ANDROID_SERIAL names a missing device", async (t) => {
  const box = sandbox(["AAA"]);
  const watcher = watch({ ...box.env, ANDROID_SERIAL: "GONE" });
  t.after(() => watcher.child.kill("SIGTERM"));

  await sleep(2500);

  assert.equal(
    watcher.child.exitCode,
    null,
    `dev-tunnel --watch exited because ANDROID_SERIAL=GONE was not connected; ` +
      `it should keep watching for it.\n${watcher.output()}`,
  );
  assert.match(watcher.output(), /GONE/);
});

test("waits for a device in one-shot mode", async () => {
  const box = sandbox([]);

  const pending = run(box.env);
  await sleep(600);
  box.setDevices(["ONESHOT"]);

  const { code, output } = await pending;

  assert.equal(code, 0, output);
  assert.match(box.list("ONESHOT"), /tcp:7357/);
});

test("does not re-map a port that is already mapped", async () => {
  const box = sandbox(["SER"]);
  box.seed("SER");

  const { code, output } = await run(box.env);

  assert.equal(code, 0, output);
  assert.equal(box.list("SER").trim().split("\n").length, 1);
  assert.doesNotMatch(output, /mapped tcp:/);
});

test("re-applies the mapping after it disappears", async (t) => {
  const box = sandbox(["A"]);
  const watcher = watch(box.env);
  t.after(() => watcher.child.kill("SIGTERM"));

  await waitFor(() => box.mapped("A"), {
    timeout: 8000,
    interval: 200,
    message: "initial mapping never happened",
  });

  box.clear("A");
  await waitFor(() => box.mapped("A"), {
    timeout: 8000,
    interval: 200,
    message: `mapping was not restored\n${watcher.output()}`,
  });
  assert.equal(watcher.child.exitCode, null);
});

test("honours DEV_PROXY_PORT", async () => {
  const box = sandbox(["PORT"]);

  const { code, output } = await run({ ...box.env, DEV_PROXY_PORT: "4321" });

  assert.equal(code, 0, output);
  assert.match(box.list("PORT"), /tcp:4321 tcp:4321/);
});

test("ignores devices that are not ready", async (t) => {
  const box = sandbox([
    ["A", "unauthorized"],
    ["B", "offline"],
  ]);
  const watcher = watch(box.env);
  t.after(() => watcher.child.kill("SIGTERM"));

  await sleep(2500);

  assert.equal(watcher.child.exitCode, null);
  assert.match(watcher.output(), /waiting for a device/);
  assert.equal(box.mapped("A"), false);
  assert.equal(box.mapped("B"), false);
});

test("--help prints usage and exits cleanly", async () => {
  const box = sandbox([]);

  const { code, output } = await run(box.env, ["--help"]);

  assert.equal(code, 0);
  assert.match(output, /Usage: dev-tunnel/);
});

test("rejects an unknown option", async () => {
  const box = sandbox([]);

  const { code, output } = await run(box.env, ["--bogus"]);

  assert.equal(code, 2);
  assert.match(output, /Unknown option/);
});

test("explains when adb is not installed", async () => {
  const pathWithoutAdb = toolchain(["bash", "awk", "grep", "wc", "tr", "sleep"]);

  const { code, output } = await run({
    ...process.env,
    PATH: pathWithoutAdb,
    DEV_PROXY_PORT: "7357",
  });

  assert.equal(code, 1);
  assert.match(output, /adb is not installed/);
});
