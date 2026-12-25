import json
import os
import pathlib
import plistlib
import re
import subprocess
import sys
import tempfile
import time

app_path = pathlib.Path(sys.argv[1]).resolve()
version, floor = sys.argv[2:4]
home = pathlib.Path(sys.argv[4]).resolve()
expected_arch = {"amd64": "x86_64", "arm64": "arm64"}[sys.argv[5]]
contents = app_path / "Contents"
mac = contents / "MacOS"
libs = contents / "Frameworks"
resources = contents / "Resources"
assert {p.name for p in mac.iterdir()} == {"voxkite", "voxkite-worker", "VoxkiteDesktop"}
assert {p.name for p in libs.iterdir()} == {"libonnxruntime.dylib", "libsherpa-onnx-c-api.dylib", "libsherpa-onnx-cxx-api.dylib"}
assert (resources / "licenses" / "MANIFEST.txt").is_file()
assert (resources / "licenses" / "native").is_dir()
info = plistlib.loads((contents / "Info.plist").read_bytes())
assert info["CFBundleShortVersionString"] == version and info["LSMinimumSystemVersion"] == floor
subprocess.run(["codesign", "--verify", "--deep", "--strict", app_path], check=True)

def version_tuple(text):
    n = [int(piece) for piece in text.split(".")]
    return tuple((n+[0, 0])[:3])

for path in [*mac.iterdir(), *libs.iterdir()]:
    assert subprocess.check_output(["lipo", "-archs", path], text=True).strip() == expected_arch
    loads = subprocess.check_output(["otool", "-l", path], text=True)
    minimums = [v for v in re.findall(r"(?m)^\s*minos\s+(\d+(?:\.\d+)+)", loads)]
    minimums += re.findall(r"LC_VERSION_MIN_MACOSX\s+cmdsize\s+\d+\s+version\s+(\d+(?:\.\d+)+)", loads)
    assert minimums and all(version_tuple(v) <= version_tuple(floor) for v in minimums), (path.name, minimums, floor)
    for dependency in subprocess.check_output(["otool", "-L", path], text=True).splitlines()[1:]:
        dep = dependency.strip().split(" (", 1)[0]
        assert dep.startswith(("/usr/lib/", "/System/Library/", "@rpath/", "@loader_path/", "@executable_path/")), (path.name, dep)

env = {**os.environ, "HOME": str(home)}
assert subprocess.check_output([mac / "voxkite", "version"], env=env, text=True, timeout=15).strip() == "voxkite " + version
worker = subprocess.run([mac / "voxkite-worker", "--version"], env=env, check=True, capture_output=True, text=True, timeout=15)
assert ("voxkite-worker " + version) in worker.stderr
doctor = subprocess.run([mac / "voxkite", "doctor", "--format", "json",
                         "--catalog", resources / "catalog.json",
                         "--model-cache", home / "models"], env=env, capture_output=True, text=True, timeout=20)
report = json.loads(doctor.stdout)
assert report["version"] == version
assert doctor.returncode == 1 and len(report["models"]) >= 2, doctor.stdout + doctor.stderr
assert not any(m.get("code") == "UNSUPPORTED" for m in report["models"]), report
assert not any(f.suffix.lower() in {".onnx", ".gguf", ".mlmodelc", ".wav", ".sqlite", ".db"} for f in app_path.rglob("*"))
with tempfile.TemporaryFile() as log:
    desktop = subprocess.Popen([mac / "VoxkiteDesktop"], cwd=home, env=env, stdout=log, stderr=log)
    try:
        time.sleep(5)
        if desktop.poll() is not None:
            log.seek(0)
            raise RuntimeError("Desktop exited during startup: " + log.read().decode(errors="replace")[-12000:])
    finally:
        if desktop.poll() is None:
            desktop.terminate()
            try:
                desktop.wait(timeout=8)
            except subprocess.TimeoutExpired:
                desktop.kill()
                desktop.wait(timeout=5)
print("Verified archive integrity, native Mach-O minimum OS, signing, native CLI/worker and desktop startup.")
