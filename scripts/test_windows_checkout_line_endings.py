import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]


class WindowsCheckoutLineEndingTests(unittest.TestCase):
    def test_autocrlf_checkout_preserves_sources_and_vendor_bytes(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            def git(*args):
                return subprocess.run(
                    ["git", "-c", "core.autocrlf=true", "-c", "core.safecrlf=false", *args],
                    cwd=root, check=True, capture_output=True,
                ).stdout

            git("init", "-q")
            (root / ".gitattributes").write_bytes((ROOT / ".gitattributes").read_bytes())
            first_party = [
                "internal/server/web/app.ts",
                "internal/server/web/app.js",
                "internal/server/web/starmap/starmap-assist.ts",
                "internal/server/web/locales/en.js",
                "scripts/tts-setup",
                "scripts/git-hooks/prepare-commit-msg",
            ]
            vendor = "internal/server/web/vendor/example/source.js"
            lf = b"first line\nsecond line\n"
            pinned = b"upstream line\r\nsecond line\n"
            for name in [*first_party, vendor]:
                target = root / name
                target.parent.mkdir(parents=True, exist_ok=True)
                target.write_bytes(pinned if name == vendor else lf)
            git("add", ".gitattributes", *first_party, vendor)
            for name in [*first_party, vendor]:
                (root / name).unlink()
            git("checkout-index", "--all")
            for name in first_party:
                self.assertEqual((root / name).read_bytes(), lf, name)
            self.assertEqual((root / vendor).read_bytes(), pinned, vendor)


if __name__ == "__main__":
    unittest.main()
