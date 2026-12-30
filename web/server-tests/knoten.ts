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

/**
 * Starts `knoten serve` on a new database in a temporary folder. Nothing outside of it is read or written. `publicUrl` is the address
 * that the server takes for its own: the tests still reach it where it listens.
 */
export async function startKnoten({
  isEncrypted,
  publicUrl,
}: {
  isEncrypted: boolean;
  publicUrl?: string;
}): Promise<RunningKnoten> {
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
    const address = publicUrl === undefined ? [] : ["--public-url", publicUrl];
    server = spawn(program, ["serve", "--listen", "127.0.0.1:0", "--json", ...address], {
      env,
      stdio: ["ignore", "pipe", "ignore"],
    });
    const { listen, login_link } = await firstDocument(server);
    return { url: `http://${listen}`, loginLink: login_link, run, stop };
  } catch (error) {
    await stop();
    throw error;
  }
}

const send = globalThis.fetch; // A test can put its own in the place of `fetch` later.
const secretLength = 64;

/** Does what a device does with a pairing code: it sends the secret at its start with a name, and gets its token. */
export async function pairDevice(url: string, code: string, name: string): Promise<{ id: string; token: string }> {
  const response = await send(`${url}/api/v1/pair`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ secret: code.slice(0, secretLength), name }),
  });
  if (!response.ok) throw new Error(`the server has answered the pairing with ${response.status}`);
  return response.json();
}

/** The status that a device with this token gets when it asks to sync. */
export const statusOfDevice = async (url: string, token: string): Promise<number> =>
  (await send(`${url}/api/v1/sync`, { headers: { Authorization: `Bearer ${token}` } })).status;

/** Reads what the server prints as soon as it listens. */
function firstDocument(server: ChildProcess): Promise<{ listen: string; login_link: string }> {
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
