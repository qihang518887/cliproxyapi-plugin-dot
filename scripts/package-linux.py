#!/usr/bin/env python3
"""Package Linux release archives and store registry for codex-aeon.

Usage: package-linux.py OWNER/REPO INPUT_DIR OUTPUT_DIR
INPUT_DIR must contain amd64/codex-aeon.so and arm64/codex-aeon.so.
"""

import argparse
import hashlib
import json
from pathlib import Path
import re
import stat
import sys
import zipfile

PLUGIN_ROOT = Path(__file__).resolve().parent.parent
ARCHES = ("amd64", "arm64")
ID_PATTERN = re.compile(r"^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$")
VERSION_PATTERN = re.compile(r"^[0-9][0-9A-Za-z.+-]*$")


def read_main_metadata(main_go: Path) -> tuple[str, str]:
    text = main_go.read_text(encoding="utf-8")
    provider_match = re.search(r'\bconst\s+provider\s*=\s*"([^"]+)"', text)
    version_match = re.search(r'\bVersion:\s*"([^"]+)"', text)
    if not provider_match or not version_match:
        raise ValueError(f"cannot find provider or Version in {main_go}")
    plugin_id = provider_match.group(1)
    version = re.sub(r"^[vV]", "", version_match.group(1).strip())
    if not ID_PATTERN.fullmatch(plugin_id):
        raise ValueError(f"invalid plugin id: {plugin_id!r}")
    if not VERSION_PATTERN.fullmatch(version):
        raise ValueError(f"invalid plugin version for store: {version!r}")
    return plugin_id, version


def build_zip(zip_path: Path, so_bytes: bytes, lib_name: str, license_bytes: bytes) -> None:
    with zipfile.ZipFile(zip_path, "w", compression=zipfile.ZIP_DEFLATED) as zf:
        for name, data, mode in (
            (lib_name, so_bytes, 0o100755),
            ("LICENSE", license_bytes, 0o100644),
        ):
            info = zipfile.ZipInfo(name, date_time=(1980, 1, 1, 0, 0, 0))
            info.create_system = 3  # Unix, so external_attr carries POSIX mode
            info.compress_type = zipfile.ZIP_DEFLATED
            info.external_attr = (mode & 0xFFFF) << 16
            zf.writestr(info, data)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Build Linux plugin store release assets.")
    parser.add_argument("owner_repo", metavar="OWNER/REPO", help="GitHub repository, e.g. octocat/codex-aeon")
    parser.add_argument("input_dir", type=Path, help="directory with amd64/<id>.so and arm64/<id>.so")
    parser.add_argument("output_dir", type=Path, help="output directory for ZIPs, checksums.txt, registry.json")
    args = parser.parse_args(argv)

    repo_value = args.owner_repo.strip()
    owner, sep, repo = repo_value.partition("/")
    if not sep or not owner or not repo or "/" in repo or owner in (".", "..") or repo in (".", ".."):
        parser.error("OWNER/REPO must be in the form owner/repo")
    repository_url = f"https://github.com/{owner}/{repo}"

    main_go = PLUGIN_ROOT / "main.go"
    license_file = PLUGIN_ROOT / "LICENSE"
    plugin_id, version = read_main_metadata(main_go)
    license_bytes = license_file.read_bytes()

    input_dir: Path = args.input_dir
    output_dir: Path = args.output_dir
    sources: dict[str, Path] = {}
    for arch in ARCHES:
        so_path = input_dir / arch / f"{plugin_id}.so"
        if not so_path.is_file() or so_path.stat().st_size == 0:
            raise FileNotFoundError(f"missing or empty input library: {so_path}")
        sources[arch] = so_path

    output_dir.mkdir(parents=True, exist_ok=True)
    archive_names: list[str] = []
    checksum_lines: list[str] = []
    for arch in ARCHES:
        archive_name = f"{plugin_id}_{version}_linux_{arch}.zip"
        archive_path = output_dir / archive_name
        build_zip(archive_path, sources[arch].read_bytes(), f"{plugin_id}.so", license_bytes)
        digest = hashlib.sha256(archive_path.read_bytes()).hexdigest()
        archive_names.append(archive_name)
        checksum_lines.append(f"{digest}  {archive_name}")

    (output_dir / "checksums.txt").write_text("\n".join(checksum_lines) + "\n", encoding="utf-8")

    registry = {
        "schema_version": 1,
        "plugins": [
            {
                "id": plugin_id,
                "name": plugin_id,
                "description": "Codex Dot model extension plugin for CLIProxyAPI",
                "author": owner,
                "version": version,
                "repository": repository_url,
                "homepage": repository_url,
                "license": "MIT",
                "install": {"type": "github-release"},
            }
        ],
    }
    (output_dir / "registry.json").write_text(
        json.dumps(registry, ensure_ascii=False, indent=2) + "\n", encoding="utf-8"
    )

    for name in archive_names:
        print(output_dir / name)
    print(output_dir / "checksums.txt")
    print(output_dir / "registry.json")
    return 0


if __name__ == "__main__":
    sys.exit(main())
