/**
 * Tests for install.sh: it builds the binary and creates symlinks, so a
 * throwaway HOME is enough to exercise every branch without touching the real
 * machine.
 */
import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { test } from "node:test";

import { BIN, INSTALL, ROOT } from "./helpers.mjs";

const tempDir = (prefix) => fs.mkdtempSync(path.join(os.tmpdir(), prefix));
const GOCACHE = process.env.GOCACHE ?? path.join(os.tmpdir(), "devhost-go-cache");

function runInstall(home, { enable = false, extraPath, env = {} } = {}) {
  const args = [INSTALL];
  if (enable) args.push("--enable");
  return new Promise((resolve) => {
    const child = spawn("bash", args, {
      env: {
        ...process.env,
        HOME: home,
        PATH: extraPath ? `${extraPath}:${process.env.PATH}` : process.env.PATH,
        GOCACHE,
        ...env,
      },
    });
    let output = "";
    child.stdout.on("data", (data) => (output += data));
    child.stderr.on("data", (data) => (output += data));
    child.on("exit", (code) => resolve({ code, output }));
  });
}

function linkTarget(link) {
  return fs.realpathSync(link);
}

test("installs symlinks idempotently", async (t) => {
  const home = tempDir("devhost-home-");
  t.after(() => fs.rmSync(home, { recursive: true, force: true }));

  const first = await runInstall(home);
  assert.equal(first.code, 0, first.output);

  const binary = path.join(home, ".local/bin/devhost");
  assert.ok(fs.existsSync(binary), "install.sh did not build the binary");
  assert.ok(fs.statSync(binary).mode & 0o111, "the binary is not executable");

  assert.equal(linkTarget(path.join(home, ".config/dev")), ROOT);
  assert.equal(linkTarget(path.join(home, ".local/bin/dev-proxy")), binary);
  assert.equal(linkTarget(path.join(home, ".local/bin/dev-tunnel")), binary);
  assert.equal(
    linkTarget(path.join(home, ".config/systemd/user/dev-proxy.service")),
    path.join(ROOT, "systemd/dev-proxy.service"),
  );

  const second = await runInstall(home);
  assert.equal(second.code, 0, second.output);
  assert.equal(linkTarget(path.join(home, ".config/dev")), ROOT);
});

test("refuses to replace an existing non-symlink config directory", async (t) => {
  const home = tempDir("devhost-home-");
  t.after(() => fs.rmSync(home, { recursive: true, force: true }));

  const configDir = path.join(home, ".config/dev");
  fs.mkdirSync(configDir, { recursive: true });
  const keep = path.join(configDir, "keep.txt");
  fs.writeFileSync(keep, "do not touch");

  const { code, output } = await runInstall(home);

  assert.equal(code, 1);
  assert.match(output, /Refusing to replace/);
  assert.equal(fs.readFileSync(keep, "utf8"), "do not touch");
  assert.equal(fs.lstatSync(configDir).isDirectory(), true);
});

test("--enable reloads and enables both user services", async (t) => {
  const home = tempDir("devhost-home-");
  const bin = tempDir("devhost-bin-");
  const log = path.join(home, "systemctl.log");
  t.after(() => {
    fs.rmSync(home, { recursive: true, force: true });
    fs.rmSync(bin, { recursive: true, force: true });
  });

  const systemctl = path.join(bin, "systemctl");
  fs.writeFileSync(
    systemctl,
    '#!/usr/bin/env bash\nprintf "%s\\n" "$*" >> "$FAKE_SYSTEMCTL_LOG"\nexit 0\n',
    { mode: 0o755 },
  );

  const { code, output } = await runInstall(home, {
    enable: true,
    extraPath: bin,
    env: { FAKE_SYSTEMCTL_LOG: log },
  });

  assert.equal(code, 0, output);
  const calls = fs.readFileSync(log, "utf8");
  assert.match(calls, /--user daemon-reload/);
  assert.match(
    calls,
    /--user enable --now dev-proxy\.service dev-tunnel\.service/,
  );
  assert.equal(
    linkTarget(path.join(home, ".config/systemd/user/dev-proxy.service")),
    path.join(ROOT, "systemd/dev-proxy.service"),
  );
});

test("systemd units pass systemd-analyze verify", (t) => {
  const probe = spawnSync("systemd-analyze", ["--version"], { stdio: "ignore" });
  if (probe.error) {
    t.skip("systemd-analyze is not installed");
    return;
  }

  const dir = tempDir("devhost-units-");
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));

  // %h expands to the real home, which may not have the binary yet; point the
  // copies at the build under test so verify checks the actual directives.
  const units = ["dev-proxy.service", "dev-tunnel.service"].map((name) => {
    const source = path.join(ROOT, "systemd", name);
    const text = fs
      .readFileSync(source, "utf8")
      .replaceAll("%h/.local/bin/devhost", BIN);
    const copy = path.join(dir, name);
    fs.writeFileSync(copy, text);
    return copy;
  });

  const result = spawnSync("systemd-analyze", ["verify", ...units], {
    encoding: "utf8",
  });

  assert.equal(result.status, 0, result.stderr || result.stdout);
});
