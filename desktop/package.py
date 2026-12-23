#!/usr/bin/env python3
"""Build and package Slate Desktop using the system WebView on each target."""

import argparse
import gzip
import os
from pathlib import Path
import plistlib
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time
import zipfile

ROOT = Path(__file__).resolve().parent.parent
ICON = ROOT / "desktop/icon.png"
TARGETS = {
    "windows_amd64": "zip",
    "darwin_amd64": "dmg",
    "darwin_arm64": "dmg",
    "linux_amd64": "tar.gz",
    "linux_arm64": "tar.gz",
}


def run(*args, **kwargs):
    subprocess.run(args, check=True, cwd=ROOT, **kwargs)


def git(*args):
    return subprocess.check_output(("git", *args), cwd=ROOT, text=True).strip()


def build(target, binary, version, host="wails"):
    goos, arch = target.split("_")
    env = os.environ | {"GOOS": goos, "GOARCH": arch, "CGO_ENABLED": "0"}
    ldflags = (
        f"-s -w -X main.buildVersion={version} -X main.gitBranch=desktop "
        f"-X main.gitHash={git('rev-parse', '--short=7', 'HEAD')} "
        f"-X main.buildTime={int(time.time())}"
    )
    if goos == "windows":
        ldflags += " -H windowsgui"
    tags = "slate_desktop,embed_web,nomsgpack,purego,production"
    if host == "mygo":
        tags += ",slate_mygo"
    run(
        "go", "build", "-tags", tags,
        "-trimpath", "-ldflags", ldflags, "-o", binary, "./cmd/desktop", env=env,
    )


def mac_signing(env=None, home=None):
    """Select explicit distribution signing or the owner's persistent local identity."""
    env = os.environ if env is None else env
    home = Path.home() if home is None else home
    identity = env.get("SLATE_DESKTOP_SIGN_IDENTITY", "").strip()
    mode = env.get("SLATE_DESKTOP_SIGN_MODE", "").strip()
    if not identity:
        local_file = home / ".slate-kanban/signing/identity.sha1"
        if local_file.exists():
            identity = local_file.read_text().strip()
            if not re.fullmatch(r"[0-9A-Fa-f]{40}", identity):
                raise ValueError("Invalid Slate local signing certificate fingerprint")
            mode = mode or "local"
        else:
            identity = "-"
    if identity == "-":
        if mode:
            raise ValueError("A signing mode requires a real signing identity")
        return identity, []
    if mode in ("", "developer-id"):
        return identity, ["--options", "runtime", "--timestamp"]
    if mode == "local":
        options = ["--timestamp=none"]
        signing_dir = home / ".slate-kanban/signing"
        dedicated = signing_dir / "dedicated-identity.sha1"
        if dedicated.exists() and dedicated.read_text().strip().lower() == identity.lower():
            keychain = signing_dir / "slate-local.keychain-db"
            if not keychain.is_file():
                raise ValueError("Slate dedicated signing keychain is missing")
            options += ["--keychain", str(keychain)]
        return identity, options
    raise ValueError("Unknown SLATE_DESKTOP_SIGN_MODE: " + mode)


def unlock_dedicated_signing_keychain(options):
    if "--keychain" not in options:
        return
    keychain = Path(options[options.index("--keychain") + 1])
    password = keychain.with_name("slate-local.keychain-pass")
    if password.is_symlink() or not password.is_file() or password.stat().st_mode & 0o077:
        raise ValueError("Slate dedicated keychain password file must be a private regular file")
    # Do not use the login keychain or pass a secret in subprocess argv/tracebacks.
    unlock_keychain(keychain, password.read_bytes().strip())


def unlock_keychain(keychain, password):
    import ctypes
    security = ctypes.CDLL("/System/Library/Frameworks/Security.framework/Security")
    foundation = ctypes.CDLL("/System/Library/Frameworks/CoreFoundation.framework/CoreFoundation")
    security.SecKeychainOpen.argtypes = [ctypes.c_char_p, ctypes.POINTER(ctypes.c_void_p)]
    security.SecKeychainOpen.restype = ctypes.c_int32
    security.SecKeychainUnlock.argtypes = [ctypes.c_void_p, ctypes.c_uint32, ctypes.c_void_p, ctypes.c_ubyte]
    security.SecKeychainUnlock.restype = ctypes.c_int32
    foundation.CFRelease.argtypes = [ctypes.c_void_p]
    foundation.CFRelease.restype = None
    ref = ctypes.c_void_p()
    status = security.SecKeychainOpen(os.fsencode(keychain), ctypes.byref(ref))
    if status:
        raise RuntimeError(f"Slate dedicated keychain could not be opened (OSStatus {status})")
    buf = ctypes.create_string_buffer(password)
    try:
        status = security.SecKeychainUnlock(ref, len(password), ctypes.cast(buf, ctypes.c_void_p), 1)
        if status:
            raise RuntimeError(f"Slate dedicated keychain unlock failed (OSStatus {status})")
    finally:
        ctypes.memset(ctypes.addressof(buf), 0, len(buf))
        foundation.CFRelease(ref)


def mac_app(binary, stage, version):
    volume = stage / "volume"
    app = volume / "Slate.app"
    contents = app / "Contents"
    executable = contents / "MacOS" / binary.name
    executable.parent.mkdir(parents=True)
    shutil.move(binary, executable)
    resources = contents / "Resources"
    resources.mkdir()
    shutil.copyfile(ROOT / "LICENSE", resources / "LICENSE")
    version_number = re.match(r"v([0-9]+\.[0-9]+\.[0-9]+)", version)[1]
    with (contents / "Info.plist").open("wb") as plist:
        plistlib.dump({
            "CFBundleDisplayName": "Slate",
            "CFBundleExecutable": binary.name,
            "CFBundleIconFile": "Slate.icns",
            "CFBundleIdentifier": "com.ixugo.slate.desktop",
            "CFBundleName": "Slate",
            "CFBundlePackageType": "APPL",
            "CFBundleShortVersionString": version_number,
            "CFBundleVersion": version_number,
            "NSHighResolutionCapable": True,
        }, plist)

    iconset = stage / "Slate.iconset"
    iconset.mkdir()
    for size in (16, 32, 128, 256, 512):
        for scale, suffix in ((1, ""), (2, "@2x")):
            pixels = size * scale
            run("sips", "-z", str(pixels), str(pixels), ICON, "--out",
                iconset / f"icon_{size}x{size}{suffix}.png", stdout=subprocess.DEVNULL)
    run("iconutil", "--convert", "icns", "--output", resources / "Slate.icns", iconset)
    identity, sign_options = mac_signing()
    unlock_dedicated_signing_keychain(sign_options)
    run("codesign", "--force", "--sign", identity, *sign_options, app)
    run("codesign", "--verify", "--strict", app)
    (volume / "Applications").symlink_to("/Applications")
    return volume


def pack(binary, stage, output, target, version, upx):
    extension = TARGETS[target]
    if extension == "dmg":
        volume = mac_app(binary, stage, version)
        run("hdiutil", "create", "-quiet", "-fs", "HFS+", "-volname", "Slate",
            "-format", "UDZO", "-imagekey", "zlib-level=9", "-srcfolder", volume, output)
        return

    if upx and (compressor := shutil.which(upx)):
        env = {k: v for k, v in os.environ.items() if k != "UPX"}
        run(compressor, "--best", "--lzma", "-q", binary, env=env)
        run(compressor, "-t", "-q", binary, env=env)
    if extension == "zip":
        with zipfile.ZipFile(output, "w", zipfile.ZIP_DEFLATED, compresslevel=9) as archive:
            archive.write(binary, binary.name)
            archive.write(ROOT / "LICENSE", "LICENSE")
    else:
        with gzip.open(output, "wb", compresslevel=9) as compressed:
            with tarfile.open(fileobj=compressed, mode="w") as archive:
                archive.add(binary, binary.name)
                archive.add(ROOT / "LICENSE", "LICENSE")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--target", required=True, choices=TARGETS)
    parser.add_argument("--version", required=True)
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--upx", default="upx")
    parser.add_argument("--build-only", action="store_true")
    parser.add_argument("--host", choices=("mygo", "wails"), default=os.environ.get("SLATE_DESKTOP_HOST", "wails"))
    args = parser.parse_args()
    if not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+(?:[-+.][0-9A-Za-z.-]+)?", args.version):
        parser.error("version must look like v1.2.3 or v1.2.3-rc.1")
    extension = TARGETS[args.target]
    if extension == "dmg" and not args.build_only and sys.platform != "darwin":
        parser.error("DMG packaging requires macOS")
    output_dir = args.output.resolve()
    output_dir.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix=".slate-desktop-", dir=output_dir) as tmp:
        stage = Path(tmp)
        binary_name = "slate_desktop.exe" if extension == "zip" else "slate_desktop"
        binary = stage / binary_name
        build(args.target, binary, args.version, args.host)
        artifact = binary
        if not args.build_only:
            artifact = stage / f"slate_desktop_{args.version}_{args.target}.{extension}"
            pack(binary, stage, artifact, args.target, args.version, args.upx)
        final = output_dir / artifact.name
        artifact.replace(final)
        print(f"{final}: {final.stat().st_size:,} bytes")


if __name__ == "__main__":
    main()
