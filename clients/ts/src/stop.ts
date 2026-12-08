import { spawn, type ChildProcess } from "node:child_process";
import { win32 } from "node:path";

interface Host {
  platform?: NodeJS.Platform;
  env?: NodeJS.ProcessEnv;
  spawn?: typeof spawn;
}

/**
 * Stops a verdict process and what it started. A signal lets verdict stop its
 * own children. Windows delivers no signal and ends only the process named, so
 * there the whole tree is ended, or the agent would go on spending.
 */
export function stopProcess(
  child: ChildProcess,
  signal: NodeJS.Signals,
  host: Host = {},
): void {
  if ((host.platform ?? process.platform) !== "win32") {
    child.kill(signal);
    return;
  }
  // An exited child's pid may already name an unrelated process.
  if (
    child.pid === undefined ||
    child.exitCode !== null ||
    child.signalCode !== null
  ) {
    return;
  }
  // Named in full: Windows searches the working directory, which may be the
  // checkout under review, before PATH.
  const taskkill = win32.join(
    (host.env ?? process.env)["SystemRoot"] ?? "C:\\Windows",
    "System32",
    "taskkill.exe",
  );
  // Detached, because Windows would otherwise end taskkill along with a host
  // that exits right after asking, as a closing editor window does.
  const killer = (host.spawn ?? spawn)(
    taskkill,
    ["/PID", String(child.pid), "/T", "/F"],
    { detached: true, stdio: "ignore", windowsHide: true },
  );
  const fallback = (): void => void child.kill();
  killer.once("error", fallback);
  killer.once("exit", (code) => {
    if (code !== 0) fallback();
  });
}
