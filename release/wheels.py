"""Build the Go version of knoten for each platform, and pack each program as a wheel in dist-go/.

A wheel holds the program as a script, so that `uvx knoten` and `pip install knoten` need neither
Go nor a Python library. A small source package comes with them. It builds nothing, and only says on
which computers there is a wheel: without it, pip and uv install the old Python version on others.

Building needs Go, Git and the web pages. `make go-wheels` builds the pages first: this script takes
those that are there, also old ones. It uploads nothing.

    python3 release/wheels.py [--version VERSION] [PLATFORM ...]
"""

import argparse
import base64
import gzip
import hashlib
import io
import os
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import textwrap
import time
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
OUTPUT = ROOT / "dist-go"
PAGES = ROOT / "internal/web/dist"
NOTICES = ROOT / "internal/licenses/notices/licenses.txt"

# The programs for Linux use no C library, so they fit systems with glibc and with musl. Their tags
# are old ones that every installer knows. Go 1.26 needs macOS 12, and Go 1.27 will need macOS 13.
PLATFORMS = {
    "linux-x86_64": (
        "linux",
        "amd64",
        "manylinux2014_x86_64.manylinux_2_17_x86_64.musllinux_1_1_x86_64",
    ),
    "linux-aarch64": (
        "linux",
        "arm64",
        "manylinux2014_aarch64.manylinux_2_17_aarch64.musllinux_1_1_aarch64",
    ),
    "macos-x86_64": ("darwin", "amd64", "macosx_12_0_x86_64"),
    "macos-arm64": ("darwin", "arm64", "macosx_12_0_arm64"),
    "windows-x86_64": ("windows", "amd64", "win_amd64"),
    "windows-arm64": ("windows", "arm64", "win_arm64"),
}

METADATA = """\
Metadata-Version: 2.4
Name: knoten
Version: {version}
Summary: Linked notes in one encrypted database, with web pages and sync with your own server
Author: Alice Voland
License-Expression: {expression}
License-File: LICENSE
License-File: licenses.txt
Classifier: Development Status :: 4 - Beta
Classifier: Environment :: Console
Classifier: Environment :: Web Environment
Classifier: Intended Audience :: End Users/Desktop
Classifier: Programming Language :: Go
Classifier: Topic :: Office/Business
Classifier: Topic :: Text Processing :: Markup
Project-URL: Homepage, https://knoten.vcoeur.com/
Project-URL: Repository, https://github.com/vcoeur/knoten
Project-URL: Issues, https://github.com/vcoeur/knoten/issues
Description-Content-Type: text/markdown

{description}"""


# pip and uv import the module that this names, before they build anything.
SOURCE_PROJECT = """\
[build-system]
requires = []
build-backend = "no_wheel"
backend-path = ["."]
"""

# The last version written in Python is 0.10.0. Longer lines would be broken by uv.
SOURCE_BACKEND = '''\
raise SystemExit("""
knoten {version} cannot be installed here. There is no package for this
computer, or an option such as --no-binary refused it. This file has no
program in it, only this message.

There are packages for these systems, with macOS 12 or later:
{platforms}

For a new version, those for macOS can come later than the others. On a
Mac, try again in a few hours.

On other systems, build knoten from its source:
    https://github.com/vcoeur/knoten/blob/main/next/install.md#from-source

To stay with the older knoten, which is written in Python and is another
program with other files, ask for that one:
    pip install "knoten<=0.10.0"
""")
'''


def run(*command: str, **environment: str) -> str:
    """Run a command in the repo and return what it prints."""
    done = subprocess.run(
        command, cwd=ROOT, env=os.environ | environment, stdout=subprocess.PIPE, text=True
    )
    if done.returncode != 0:
        sys.exit(f"Error: `{' '.join(command)}` failed")
    return done.stdout.strip()


def version_from_git() -> str:
    """Return the version of the tag, or one for development like that of the Python version."""
    described = run("git", "describe", "--tags", "--long", "--dirty", "--match", "v[0-9]*")
    found = re.fullmatch(
        r"v(\d+)\.(\d+)\.(\d+)((?:a|b|rc)\d+)?-(\d+)-(g[0-9a-f]+)(-dirty)?", described
    )
    if not found:
        sys.exit(f"Error: {described} does not come from a tag such as v1.2.3 or v1.2.3rc1")
    major, minor, patch, stage, commits, commit, dirty = found.groups()
    if commits == "0" and not dirty:
        return f"{major}.{minor}.{patch}{stage or ''}"
    after = (
        f"{major}.{minor}.{patch}{stage}.post0" if stage else f"{major}.{minor}.{int(patch) + 1}"
    )
    return f"{after}.dev{commits}+{commit}{'.dirty' if dirty else ''}"


def check_pages() -> None:
    """Stop if the web pages are not built: the program would work, but without them."""
    needed = [PAGES / "index.html", PAGES / "static/frame.html", PAGES / "assets"]
    if missing := [str(path.relative_to(ROOT)) for path in needed if not path.exists()]:
        sys.exit(
            "Error: the web pages are not built. Run `make web` first. "
            f"There is no {', '.join(missing)}"
        )


def build(system: str, processor: str, version: str, folder: Path) -> bytes:
    """Compile the program. The same source and the same Go give the same bytes in any folder."""
    program = folder / f"knoten-{system}-{processor}"
    flags = f"-s -w -X github.com/vcoeur/knoten/internal/cli.builtVersion={version}"
    command = [
        "go",
        "build",
        "-trimpath",
        "-buildvcs=false",
        "-ldflags",
        flags,
        "-o",
        str(program),
        "./cmd/knoten",
    ]
    run(*command, GOOS=system, GOARCH=processor, CGO_ENABLED="0", GOAMD64="v1", GOARM64="v8.0")
    return program.read_bytes()


def write_wheel(
    path: Path, files: list[tuple[str, bytes, int]], record: str, moment: tuple
) -> None:
    """Write the files and the list of their hashes. Nothing in it depends on this computer."""
    lines = []
    for name, content, _ in files:
        digest = base64.urlsafe_b64encode(hashlib.sha256(content).digest()).rstrip(b"=").decode()
        lines.append(f"{name},sha256={digest},{len(content)}\n")
    listed = "".join(lines) + f"{record},,\n"
    with zipfile.ZipFile(path, "w") as archive:
        for name, content, mode in [*files, (record, listed.encode(), 0o644)]:
            entry = zipfile.ZipInfo(name, moment)
            entry.create_system = 3  # Unix, also on other systems, because it has the file modes.
            entry.external_attr = (0o100000 | mode) << 16
            entry.compress_type = zipfile.ZIP_DEFLATED
            archive.writestr(entry, content, compresslevel=9)


def write_source_package(path: Path, files: list[tuple[str, bytes]], seconds: int) -> None:
    """Write the files into one folder with the name of the package."""
    folder = path.name.removesuffix(".tar.gz")
    with (
        path.open("wb") as output,
        gzip.GzipFile(filename="", fileobj=output, mode="wb", mtime=seconds) as compressed,
        tarfile.open(fileobj=compressed, mode="w") as archive,
    ):
        for name, content in files:
            entry = tarfile.TarInfo(f"{folder}/{name}")
            entry.size, entry.mtime = len(content), seconds
            archive.addfile(entry, io.BytesIO(content))


def main() -> None:
    parser = argparse.ArgumentParser(
        description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter
    )
    parser.add_argument(
        "platforms",
        metavar="PLATFORM",
        nargs="*",
        help=f"some of {', '.join(PLATFORMS)}. All, if none is given",
    )
    parser.add_argument("--version", help="the version, instead of the one from the Git tag")
    options = parser.parse_args()
    if unknown := set(options.platforms) - set(PLATFORMS):
        parser.error(f"there is no platform {', '.join(sorted(unknown))}")

    check_pages()
    print(run("go", "run", "./release/notices"))
    version = options.version or version_from_git()
    notices = NOTICES.read_text(encoding="utf-8")
    expression = re.search(r"^License expression: (.+)$", notices, re.MULTILINE)[1]
    description = (ROOT / "release/pypi.md").read_text(encoding="utf-8")
    metadata = METADATA.format(version=version, expression=expression, description=description)
    seconds = int(os.environ.get("SOURCE_DATE_EPOCH") or run("git", "log", "-1", "--format=%ct"))
    moment = time.gmtime(seconds)[:6]

    shutil.rmtree(
        OUTPUT, ignore_errors=True
    )  # A wheel of another version must not be uploaded by accident.
    OUTPUT.mkdir()
    info = f"knoten-{version}.dist-info"
    with tempfile.TemporaryDirectory() as folder:
        for platform in options.platforms or PLATFORMS:
            system, processor, tags = PLATFORMS[platform]
            program = build(system, processor, version, Path(folder))
            suffix = ".exe" if system == "windows" else ""
            wheel = (
                "Wheel-Version: 1.0\nGenerator: knoten release/wheels.py\nRoot-Is-Purelib: false\n"
            )
            wheel += "".join(f"Tag: py3-none-{tag}\n" for tag in tags.split("."))
            files = [
                (f"knoten-{version}.data/scripts/knoten{suffix}", program, 0o755),
                (f"{info}/METADATA", metadata.encode(), 0o644),
                (f"{info}/WHEEL", wheel.encode(), 0o644),
                (f"{info}/licenses/LICENSE", (ROOT / "LICENSE").read_bytes(), 0o644),
                (f"{info}/licenses/licenses.txt", notices.encode(), 0o644),
            ]
            path = OUTPUT / f"knoten-{version}-py3-none-{tags}.whl"
            write_wheel(path, files, f"{info}/RECORD", moment)
            size = path.stat().st_size / 1e6
            print(
                f"{path.relative_to(ROOT)}: {size:.1f} MB, the program {len(program) / 1e6:.1f} MB"
            )

    platforms = textwrap.fill(
        ", ".join(PLATFORMS), 72, initial_indent="    ", subsequent_indent="    "
    )
    backend = SOURCE_BACKEND.format(version=version, platforms=platforms)
    source = OUTPUT / f"knoten-{version}.tar.gz"
    files = [
        ("PKG-INFO", metadata.encode()),
        ("pyproject.toml", SOURCE_PROJECT.encode()),
        ("no_wheel.py", backend.encode()),
        ("LICENSE", (ROOT / "LICENSE").read_bytes()),
        ("licenses.txt", notices.encode()),  # The metadata, the same as in the wheels, names it.
    ]
    write_source_package(source, files, seconds)
    print(f"{source.relative_to(ROOT)}: {source.stat().st_size / 1e3:.0f} kB, only a message")


if __name__ == "__main__":
    main()
