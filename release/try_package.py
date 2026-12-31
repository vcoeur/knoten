"""Install a package from `make go-wheels` as a new user would, and use the program in it.

It needs only Python, runs on every system that has a package, and stops at the first thing that is
wrong. Everything is in a temporary folder, so it never finds the notes of the user.

    python3 release/try_package.py TAG [FOLDER]

TAG is the platform that the package must be made for, such as win_arm64: a computer can also run
programs for another processor, and would then try the wrong package without a word.
"""

import json
import os
import signal
import subprocess
import sys
import tempfile
import urllib.request
import venv
from pathlib import Path

IS_WINDOWS = os.name == "nt"
NO_SERVER = 2  # The exit code of `status --server` if none answers.


def install(packages: Path, tag: str, folder: Path) -> tuple[Path, str]:
    """Install the package into an empty environment, and return its program and its version."""
    [source_package] = packages.glob("knoten-*.tar.gz")
    version = source_package.name.removeprefix("knoten-").removesuffix(".tar.gz")
    environment = folder / "environment"
    venv.create(environment, with_pip=True)
    scripts = environment / ("Scripts" if IS_WINDOWS else "bin")
    python = scripts / ("python.exe" if IS_WINDOWS else "python")
    pip = [python, "-m", "pip", "--disable-pip-version-check", "install", "--no-index"]
    subprocess.run([*pip, "--find-links", packages, f"knoten=={version}"], check=True)
    [description] = environment.glob("**/knoten-*.dist-info/WHEEL")
    if f"Tag: py3-none-{tag}\n" not in description.read_text(encoding="utf-8"):
        sys.exit(f"Error: the installed package is not for {tag}:\n{description.read_text()}")
    return scripts / ("knoten.exe" if IS_WINDOWS else "knoten"), version


class Knoten:
    """The installed program, with every place that it uses inside one folder."""

    def __init__(self, program: Path, folder: Path) -> None:
        self.program = program
        places = ["HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA"]
        places += ["XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME"]
        self.environment = {
            name: value for name, value in os.environ.items() if not name.startswith("KNOTEN_")
        }
        self.environment |= dict.fromkeys(places, str(folder))
        self.environment["KNOTEN_DATABASE"] = str(folder / "notes.db")
        self.environment["KNOTEN_KEY_FILE"] = str(folder / "notes.key")

    def run(self, *arguments: str, exit_code: int = 0) -> str:
        """Run a command, and return what it prints."""
        print("knoten", *arguments, flush=True)
        done = subprocess.run(
            [self.program, *arguments],
            env=self.environment,
            stdin=subprocess.DEVNULL,
            capture_output=True,
            encoding="utf-8",
        )
        if done.returncode != exit_code:
            sys.exit(f"Error: exit code {done.returncode}\n{done.stdout}{done.stderr}")
        return done.stdout

    def read(self, *arguments: str) -> dict:
        """Run a command, and return its JSON document."""
        return json.loads(self.run(*arguments, "--json"))

    def serve(self) -> None:
        """Start the server, ask it for its page and its state, and end it with Ctrl+C."""
        print("knoten serve", flush=True)
        # Windows can send Ctrl+Break to one group of processes, but not Ctrl+C.
        group = subprocess.CREATE_NEW_PROCESS_GROUP if IS_WINDOWS else 0
        server = subprocess.Popen(
            [self.program, "serve", "--listen", "127.0.0.1:0", "--json"],
            env=self.environment,
            stdin=subprocess.DEVNULL,
            stdout=subprocess.PIPE,
            encoding="utf-8",
            creationflags=group,
        )
        try:
            url = f"http://{json.loads(server.stdout.readline())['listen']}/"
            direct = urllib.request.build_opener(urllib.request.ProxyHandler({}))
            page = direct.open(url, timeout=10).read().decode()
            require("<script" in page, "the server has no web pages")
            self.run("status", "--server")
            server.send_signal(signal.CTRL_BREAK_EVENT if IS_WINDOWS else signal.SIGINT)
            require(server.wait(timeout=30) == 0, f"the server ended with {server.returncode}")
        finally:
            server.kill()
        self.run("status", "--server", exit_code=NO_SERVER)


def require(is_right: bool, problem: str) -> None:
    if not is_right:
        sys.exit(f"Error: {problem}")


def main() -> None:
    if len(sys.argv) not in (2, 3):
        sys.exit(__doc__)
    tag = sys.argv[1]
    packages = Path(sys.argv[2] if len(sys.argv) == 3 else "dist-go").resolve()
    # Windows can keep a program that has just ended for a moment, and then it cannot be deleted.
    with tempfile.TemporaryDirectory(ignore_cleanup_errors=True) as name:
        folder = Path(name)
        program, version = install(packages, tag, folder)
        knoten = Knoten(program, folder)
        built = knoten.read("version")["version"]
        require(built == version, f"the program says that it is {built}, not {version}")
        require("License expression: " in knoten.run("licenses"), "the licenses are missing")
        knoten.run("init")
        knoten.run("create", "Tree", "--body", "It needs [[Water]]. #garden")
        found = knoten.run("search", "gard", "--json")
        require('"Tree"' in found, f"the search does not find the note:\n{found}")
        knoten.run("check")
        copy = str(folder / "copy.db")
        knoten.run("backup", copy)
        knoten.run("check", "--database", copy)
        knoten.serve()
    print(f"OK: knoten {version} for {tag} works")


if __name__ == "__main__":
    main()
