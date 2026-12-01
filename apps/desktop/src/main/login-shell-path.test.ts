// @vitest-environment node
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from "fs";
import { tmpdir } from "os";
import { join } from "path";
import { afterAll, describe, expect, it, vi } from "vitest";
import { readLoginShellPath } from "./login-shell-path";

const dir = mkdtempSync(join(tmpdir(), "login-shell-path-"));
afterAll(() => rmSync(dir, { recursive: true, force: true }));

function fakeShell(name: string, body: string): string {
  const path = join(dir, name);
  writeFileSync(path, `#!/bin/sh\n${body}\n`);
  chmodSync(path, 0o755);
  return path;
}

describe.skipIf(process.platform === "win32")("readLoginShellPath", () => {
  it("returns the PATH printed by a shell that answers in time", () => {
    const shell = fakeShell(
      "ok.sh",
      `printf '_SHELL_ENV_DELIMITER_HOME=/h\\nPATH=/opt/a:/opt/b\\n_SHELL_ENV_DELIMITER_'`,
    );
    const warn = vi.fn();
    expect(readLoginShellPath(5_000, shell, warn)).toBe("/opt/a:/opt/b");
    expect(warn).not.toHaveBeenCalled();
  });

  it("gives up on a shell that never exits and warns once", () => {
    // Ignores TERM/HUP like an interactive zsh, and a child keeps stdout open.
    const shell = fakeShell("hang.sh", "trap '' TERM HUP\nsleep 5 &\nsleep 5");
    const warn = vi.fn();
    const started = Date.now();
    expect(readLoginShellPath(500, shell, warn)).toBeUndefined();
    expect(Date.now() - started).toBeLessThan(3_000);
    expect(warn).toHaveBeenCalledOnce();
  });
});
