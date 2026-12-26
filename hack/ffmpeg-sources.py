#!/usr/bin/env python3
"""Collects the complete source code of the ffmpeg in the converter image.

    hack/ffmpeg-sources.py FOLDER

writes FOLDER/ffmpeg-VERSION-sources.tar.

The GPL wants the source to be available for as long as we distribute the program. The
image comes from mwader/static-ffmpeg. Its Dockerfile names most sources with a checksum;
the rest are Rust packages and libraries of Alpine Linux. Every download is checked, and
anything that this script does not know ends it with an error. Needs git and Docker.
"""

import bz2
import concurrent.futures
import hashlib
import http.client
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time
import tomllib
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parent.parent
# Named by the recipe, but only built with a switch that the public image does not use.
NOT_BUILT = {"FDK_AAC": "libfdk-aac", "LIBDVDCSS": "libdvdcss"}
# Names in versions.json that differ from the package of Alpine. freetype is left out: there it
# has the version of its interface, such as 26.6.20 for 2.14.3.
ALPINE_NAMES = {"libfribidi": "fribidi", "libsnappy": "snappy", "libsoxr": "soxr",
                "libvo_amrwbenc": "vo-amrwbenc"}

README = """Source code of ffmpeg and ffprobe in the converter image of ffkube
=================================================================

Both programs are copied unchanged from the image mwader/static-ffmpeg:{tag}
({digest}).

build/      the project that built them; its Dockerfile has all steps and changes
sources/    ffmpeg and the libraries, as named in that Dockerfile
crates/     Rust packages used by librsvg and rav1e
alpine/     libraries from packages of Alpine Linux {alpine}, with the recipes of the
            packages and their changes, at commit {aports} of its aports
SHA256SUMS  checksums of all files

Not included: compilers and their runtime libraries (GCC, Rust).
"""


def run(*args, **kw):
    return subprocess.run(args, check=True, stdout=subprocess.PIPE, text=True, **kw).stdout


def checksum(path, algorithm):
    with open(path, "rb") as f:
        return hashlib.file_digest(f, algorithm).hexdigest()


def bz2_inside(path):
    with open(path, "rb") as f:
        return f.read(3) == b"BZh"


def pack_as_gzip(path):
    """GitLab sometimes sends a bzip2 file under the name .tar.gz. The gzip program makes
    the same bytes from it as GitLab does; the module of Python would not."""
    new = path.with_name(path.name + ".new")
    with bz2.open(path) as tar, open(new, "wb") as out, subprocess.Popen(["gzip", "-nc"], stdin=subprocess.PIPE, stdout=out) as gzip:
        shutil.copyfileobj(tar, gzip.stdin)
    new.replace(path)


def download(url, path, algorithm=None, want=None):
    path.parent.mkdir(parents=True, exist_ok=True)
    for attempt in range(5):
        try:
            headers = {"User-Agent": "curl/8"}
            if url.startswith("https://api.github.com/") and (token := os.environ.get("GH_TOKEN")):
                headers["Authorization"] = f"Bearer {token}"  # CI machines share the limit for everyone else
            request = urllib.request.Request(url, headers=headers)
            with urllib.request.urlopen(request, timeout=60) as r, open(path, "wb") as f:
                shutil.copyfileobj(r, f)
                if r.length:  # Python ends without an error if the connection was cut
                    raise OSError(f"{r.length} bytes are missing")
            break
        except (OSError, http.client.HTTPException) as e:  # also answers such as 503
            if attempt == 4:
                sys.exit(f"{url}: {e}")
            time.sleep(3 * 2**attempt)
    if want:
        got = checksum(path, algorithm)
        if got != want and path.name.endswith(".tar.gz") and bz2_inside(path):
            pack_as_gzip(path)
            got = checksum(path, algorithm)
        if got != want:
            sys.exit(f"{url}: {algorithm} is {got}, expected {want}")


def variables(recipe):
    """Returns the ARG values that name sources. Bash fills in versions, as Docker would."""
    lines = re.findall(r"^ARG ([A-Z0-9_]+_(?:VERSION|URL|SHA256|COMMIT)=.*)$", recipe, re.M)
    for line in lines:  # nothing here may run a command
        if not re.fullmatch(r'\w+="?[\w:/.${}%*+-]*"?', line):
            sys.exit(f"unexpected line in the recipe: {line}")
    names = [line.split("=")[0] for line in lines]
    show = "\n".join(f'printf "%s\\n" "${n}"' for n in names)
    values = run("bash", "--norc", "-c", "\n".join(lines) + "\n" + show, env={}).splitlines()
    return dict(zip(names, values, strict=True))


def git_source(name, url, commit, into):
    if not re.fullmatch(r"[0-9a-f]{40}", commit):
        sys.exit(f"{name}: {commit} is not a commit")
    with tempfile.TemporaryDirectory() as tmp:
        tree = pathlib.Path(tmp) / f"{name.lower()}-{commit}"
        run("git", "clone", "--quiet", url, str(tree))
        run("git", "-C", str(tree), "-c", "advice.detachedHead=false", "checkout", "--quiet", commit)
        run("git", "-C", str(tree), "submodule", "--quiet", "update", "--init", "--recursive")
        with tarfile.open(into / f"{tree.name}.tar.xz", "w:xz") as tar:
            tar.add(tree, tree.name, filter=lambda f: None if pathlib.Path(f.name).name == ".git" else f)


def named_sources(recipe, args, versions, into, pool):
    urls = {k.removesuffix("_URL"): v for k, v in args.items() if k.endswith("_URL")}
    fetched = set(re.findall(r'(?:curl \$CURL_OPTS -o \S+|git clone) "\$(\w+)_URL"', recipe))
    downloads = len(re.findall(r"^[^#\n]*\b(?:curl \$CURL_OPTS|git clone|wget) ", recipe, re.M))
    if fetched != set(urls) or downloads != len(urls):
        sys.exit(f"the recipe downloads in a way this script does not know: {fetched ^ set(urls)}, {downloads} downloads")
    # versions.json comes from the image itself. The recipe is found by its tag, which
    # could have been moved to another version since.
    def short(name):
        return re.sub(r"^lib|[-_]", "", name.lower())
    built = {short(k): v for k, v in versions.items()}
    for name in urls:
        wanted, used = args.get(name + "_VERSION") or args[name + "_COMMIT"], built.get(short(name))
        if used and used.strip("v") != wanted.strip("v"):
            sys.exit(f"{name} is {used} in the image, but {wanted} in the recipe")
    jobs = []
    for name, url in urls.items():
        if name in NOT_BUILT:
            if NOT_BUILT[name] in versions:
                sys.exit(f"{name} is in this build after all")
        elif url.endswith(".git"):
            commit = args.get(name + "_COMMIT") or args[name + "_VERSION"]
            jobs.append(pool.submit(git_source, name, url, commit, into))
        else:
            file = into / f"{name.lower()}--{url.rsplit('/', 1)[1]}"
            jobs.append(pool.submit(download, url, file, "sha256", args[name + "_SHA256"]))
    return jobs


def crates(archives, into, pool):
    wanted = {}
    for archive in archives:
        with tarfile.open(archive) as tar:
            lock = min((n for n in tar.getnames() if n.endswith("/Cargo.lock")), key=len)
            for p in tomllib.loads(tar.extractfile(lock).read().decode())["package"]:
                if "source" not in p:
                    continue  # part of the archive itself
                if p["source"] != "registry+https://github.com/rust-lang/crates.io-index":
                    sys.exit(f"{lock}: {p['name']} comes from {p['source']}")
                wanted[f"{p['name']}-{p['version']}.crate"] = p
    return [pool.submit(download, f"https://static.crates.io/crates/{p['name']}/{file}", into / file, "sha256", p["checksum"])
            for file, p in wanted.items()]


def alpine(recipe, versions, built, into, pool):
    release = re.search(r"^ARG ALPINE_VERSION=alpine:(\d+\.\d+)\.\d+$", recipe, re.M).group(1)
    install = re.search(r"^FROM \$ALPINE_VERSION AS builder$.*?^RUN apk add (.*?)\n\n", recipe, re.M | re.S).group(1)
    words = " ".join(line for line in install.replace("\\\n", "\n").splitlines() if not line.strip().startswith("#")).split()
    packages = {w for w in words if w.endswith(("-static", "-dev")) or w == "musl-libintl"} | {"musl"}

    origin, repo = {}, {}
    for r in ("main", "community"):
        index = into.parent / f"index-{r}.tar.gz"
        download(f"https://dl-cdn.alpinelinux.org/alpine/v{release}/{r}/x86_64/APKINDEX.tar.gz", index)
        with tarfile.open(index) as tar:
            for entry in tar.extractfile("APKINDEX").read().decode().split("\n\n"):
                field = dict(line.split(":", 1) for line in entry.splitlines() if ":" in line)
                if field.get("P") in packages:
                    origin[field["P"]] = field["o"]
                    repo[field["o"]] = r
        index.unlink()
    if missing := packages - set(origin):
        sys.exit(f"not in Alpine {release}: {missing}")

    # The recipes as they were when the image was built.
    aports = into / "aports"
    url = f"https://api.github.com/repos/alpinelinux/aports/commits?sha={release}-stable&until={built}&per_page=1"
    commits = into.parent / "commits.json"
    download(url, commits)
    commit = json.loads(commits.read_text())[0]["sha"]
    commits.unlink()
    whole = into.parent / "aports.tar.gz"
    download(f"https://codeload.github.com/alpinelinux/aports/tar.gz/{commit}", whole)
    keep = tuple(f"{r}/{o}/" for o, r in repo.items())
    with tarfile.open(whole) as tar:
        for member in tar:
            member.name = member.name.partition("/")[2]
            if member.name.startswith(keep):
                tar.extract(member, aports, filter="data")
    whole.unlink()

    # A recipe is a shell script, so it only runs in a container without a network.
    script = 'cd /aports; for f in */*/APKBUILD; do (cd "${f%/*}"; startdir=$PWD srcdir=/tmp CARCH=x86_64; . ./APKBUILD; ' \
             'echo "@ ${f%/*} $pkgver"; for s in $source; do echo "S $s"; done; echo "$sha512sums" | sed "/./s/^/H /"); done'
    text = run("docker", "run", "--rm", "--network=none", "--read-only", "-v", f"{aports}:/aports:ro", f"alpine:{release}", "sh", "-ec", script)
    jobs, found = [], {}
    for part in text.split("@ ")[1:]:
        head, *lines = part.splitlines()
        folder, version = head.split()
        found[folder.split("/")[1]] = version
        sums = {l.split()[2]: l.split()[1] for l in lines if l.startswith("H ") and len(l.split()) == 3}
        for source in (l[2:] for l in lines if l.startswith("S ")):
            file = source.split("::")[0].rsplit("/", 1)[-1]
            if "://" in source:
                jobs.append(pool.submit(download, f"https://distfiles.alpinelinux.org/distfiles/v{release}/{file}",
                                        into / "sources" / file, "sha512", sums[file]))
            elif not (aports / folder / file).exists():
                sys.exit(f"{folder}: {file} is missing")
    if set(found) != set(repo):
        sys.exit(f"recipes without an answer: {set(repo) - set(found)}")
    # versions.json says what was really used.
    for name, version in versions.items():
        package = ALPINE_NAMES.get(name, name)
        if package in found and version.split("-r")[0] != found[package]:
            sys.exit(f"{name} is {version} in the image, but {found[package]} in the recipes")
    return release, commit, jobs


def main():
    if len(sys.argv) != 2:
        sys.exit(__doc__)
    folder = pathlib.Path(sys.argv[1]).resolve()
    folder.mkdir(parents=True, exist_ok=True)
    dockerfile = (ROOT / "Dockerfile").read_text()
    image, tag, digest = re.search(r"^FROM (mwader/static-ffmpeg:(\S+)@(sha256:\w+)) AS ffmpeg$", dockerfile, re.M).groups()

    output = folder / f"ffmpeg-{tag}-sources.tar"

    with tempfile.TemporaryDirectory(dir=folder) as tmp, concurrent.futures.ThreadPoolExecutor(8) as pool:
        top = pathlib.Path(tmp) / f"ffmpeg-{tag}-sources"
        project = top / "build" / f"static-ffmpeg-{tag}.tar.gz"
        download(f"https://github.com/wader/static-ffmpeg/archive/refs/tags/{tag}.tar.gz", project)
        with tarfile.open(project) as tar:
            recipe = tar.extractfile(f"static-ffmpeg-{tag}/Dockerfile").read().decode()
        info = json.loads(run("docker", "buildx", "imagetools", "inspect", image, "--format", "{{json .Image}}"))
        built = info["linux/amd64"]["created"][:19] + "Z"
        run("docker", "pull", "--quiet", "--platform", "linux/amd64", image)
        box = run("docker", "create", "--platform", "linux/amd64", image).strip()
        try:
            run("docker", "cp", f"{box}:/versions.json", str(top / "versions.json"))
        finally:
            run("docker", "rm", box)
        versions = json.loads((top / "versions.json").read_text())

        args = variables(recipe)
        (top / "sources").mkdir()
        jobs = named_sources(recipe, args, versions, top / "sources", pool)
        release, aports, more = alpine(recipe, versions, built, top / "alpine", pool)
        for job in jobs + more:
            job.result()
        rust = [f for n in ("librsvg", "rav1e") for f in (top / "sources").glob(f"{n}--*")]
        for job in crates(rust, top / "crates", pool):
            job.result()

        (top / "README").write_text(README.format(tag=tag, digest=digest, alpine=release, aports=aports))
        files = sorted(f for f in top.rglob("*") if f.is_file())
        with open(top / "SHA256SUMS", "w") as sums:
            for f in files:
                sums.write(f"{checksum(f, 'sha256')}  {f.relative_to(top)}\n")
        with tarfile.open(output, "w") as tar:
            tar.add(top, top.name)
    print(f"{output.name}: {len(files)} files, {output.stat().st_size / 2**20:.0f} MiB")


if __name__ == "__main__":
    main()
