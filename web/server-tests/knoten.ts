import { type ChildProcess, execFileSync, spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";

const program = resolve(import.meta.dirname, "../../bin/knoten");
export const password = "a long invented password";

export interface RunningKnoten {
  url: string;
  loginLink: string;
  run(args: string[], input?: string): string;
  stop(): Promise<void>;
}

/** Starts `knoten serve` on a new database in a temporary folder. Nothing outside of it is read or written. */
export async function startKnoten({ isEncrypted }: { isEncrypted: boolean }): Promise<RunningKnoten> {
  const folder = mkdtempSync(join(tmpdir(), "knoten-web-test-"));
  const env = {
    PATH: process.env.PATH,
    HOME: folder,
    KNOTEN_DATABASE: join(folder, "knoten.db"),
    KNOTEN_KEY_FILE: join(folder, "knoten.key"),
  };
  const run = (args: string[], input = "") => execFileSync(program, args, { env, input, encoding: "utf8" });
  let server: ChildProcess | null = null;
  const stop = async () => {
    if (server && server.exitCode === null) {
      const ended = new Promise((resolve) => server?.once("exit", resolve));
      server.kill("SIGINT");
      await ended;
    }
    rmSync(folder, { recursive: true });
  };
  try {
    run(isEncrypted ? ["init"] : ["init", "--plain"]);
    run(["password", "set"], password);
    server = spawn(program, ["serve", "--listen", "127.0.0.1:0", "--json"], {
      env,
      stdio: ["ignore", "pipe", "ignore"],
    });
    const { url, login_link } = await firstDocument(server);
    return { url, loginLink: login_link, run, stop };
  } catch (error) {
    await stop();
    throw error;
  }
}

/** Reads what the server prints as soon as it listens. */
function firstDocument(server: ChildProcess): Promise<{ url: string; login_link: string }> {
  return new Promise((resolve, reject) => {
    let output = "";
    server.once("exit", (code) => reject(new Error(`knoten serve has ended with ${code}: ${output}`)));
    server.stdout?.on("data", (part) => {
      output += part;
      try {
        resolve(JSON.parse(output));
      } catch {
        // The rest is still to come.
      }
    });
  });
}
