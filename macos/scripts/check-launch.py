"""Exercise the actual app from a DMG, outside SwiftPM's build directory."""
from pathlib import Path
import subprocess
import sys
import tempfile

with tempfile.TemporaryDirectory(prefix="nodus-launch-") as work:
    app = Path(work) / "Nodus.app"
    subprocess.run(["ditto", sys.argv[1], app], check=True)
    subprocess.run(["codesign", "--verify", "--deep", "--strict", app], check=True)
    for language in ("en", "ru"):
        result = subprocess.run(
            [app / "Contents/MacOS/Nodus", "--check-launch",
             "-AppleLanguages", f"({language})", "-ApplePersistenceIgnoreState", "YES",
             "-SUEnableAutomaticChecks", "NO"],
            cwd=work, timeout=20, stdout=subprocess.PIPE, text=True, check=True,
        )
        if f"Nodus launch OK {language}" not in result.stdout.splitlines():
            sys.exit(f"Nodus failed the {language} launch check")
        print(f"Packaged Nodus launched in {language}")
