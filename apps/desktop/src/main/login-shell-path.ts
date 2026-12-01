import { execFileSync } from "child_process";
import { userInfo } from "os";
import { stripVTControlCharacters } from "util";

// Same command and env as the `shell-env` package (used by `fix-path`), with
// a time limit. Without the limit, a login shell that hangs while it loads
// ~/.zshrc blocks the main process before any window opens (KYRO-353).
const DELIMITER = "_SHELL_ENV_DELIMITER_";
const SHELL_ARGS = [
  "-ilc",
  `echo -n "${DELIMITER}"; command env; echo -n "${DELIMITER}"; exit`,
];
const SHELL_ENV = {
  DISABLE_AUTO_UPDATE: "true",
  ZSH_TMUX_AUTOSTARTED: "true",
  ZSH_TMUX_AUTOSTART: "false",
};
const FALLBACK_SHELLS = ["/bin/zsh", "/bin/bash"];

function defaultShell(): string {
  try {
    const { shell } = userInfo();
    if (shell) return shell;
  } catch {
    // Fall through to $SHELL.
  }
  return process.env.SHELL || "/bin/zsh";
}

function parsePath(stdout: string): string | undefined {
  const block = stdout.split(DELIMITER)[1] ?? "";
  for (const line of stripVTControlCharacters(block).split("\n")) {
    if (line.startsWith("PATH=")) return line.slice("PATH=".length) || undefined;
  }
  return undefined;
}

/**
 * Read PATH from the user's login shell. Returns undefined when no shell
 * answers within `timeoutMs` (one budget for all attempts) or none prints a
 * PATH; the caller then keeps its built-in fallback.
 */
export function readLoginShellPath(
  timeoutMs: number,
  shell = defaultShell(),
  warn: (message: string) => void = console.warn,
): string | undefined {
  const deadline = Date.now() + timeoutMs;
  const shells = [shell, ...FALLBACK_SHELLS.filter((s) => s !== shell)];
  for (const candidate of shells) {
    const remaining = deadline - Date.now();
    if (remaining <= 0) break;
    try {
      const stdout = execFileSync(candidate, SHELL_ARGS, {
        encoding: "utf8",
        env: { ...process.env, ...SHELL_ENV },
        stdio: ["ignore", "pipe", "ignore"],
        timeout: remaining,
        // An interactive zsh ignores SIGTERM, so a hung shell needs SIGKILL.
        killSignal: "SIGKILL",
      });
      const path = parsePath(stdout);
      if (path) return path;
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === "ETIMEDOUT") break;
      // Same as shell-env: a failing shell falls through to the next one.
    }
  }
  warn(
    `[startup] login shell gave no PATH within ${timeoutMs} ms; using the built-in PATH fallback`,
  );
  return undefined;
}
