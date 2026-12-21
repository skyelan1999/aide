"""Exercise launcher activation with real Windows file-sharing locks."""

import ctypes
from ctypes import wintypes
from pathlib import Path
import os
import queue
import subprocess
import tempfile
import threading
import unittest


ROOT = Path(__file__).resolve().parents[1]
HELPER = ROOT / "scripts/windows-activate-bootstrap.ps1"


@unittest.skipUnless(os.name == "nt", "Windows file-sharing semantics required")
class BootstrapActivationTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(prefix="aide bootstrap 中文 ")
        self.addCleanup(self.temp.cleanup)
        self.folder = Path(self.temp.name)
        self.source = self.folder / "new.exe"
        self.destination = self.folder / "launcher.exe"
        self.source.write_bytes(b"new launcher")
        self.destination.write_bytes(b"previous launcher")
        self.shell = Path(os.environ["SystemRoot"]) / "System32/WindowsPowerShell/v1.0/powershell.exe"
        self.kernel = ctypes.WinDLL("kernel32", use_last_error=True)
        self.kernel.CreateFileW.argtypes = [
            wintypes.LPCWSTR, wintypes.DWORD, wintypes.DWORD, wintypes.LPVOID,
            wintypes.DWORD, wintypes.DWORD, wintypes.HANDLE,
        ]
        self.kernel.CreateFileW.restype = wintypes.HANDLE
        self.kernel.CloseHandle.argtypes = [wintypes.HANDLE]
        self.kernel.CloseHandle.restype = wintypes.BOOL

    def lock(self, path):
        # Permit reads and writes, while withholding FILE_SHARE_DELETE.
        handle = self.kernel.CreateFileW(str(path), 0x80000000, 0x3, None, 3, 0x80, None)
        self.assertNotEqual(handle, wintypes.HANDLE(-1).value, ctypes.get_last_error())
        return handle

    def command(self, attempts=12):
        return [
            str(self.shell), "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", str(HELPER),
            "-Source", str(self.source), "-Destination", str(self.destination),
            "-Attempts", str(attempts), "-DelayMilliseconds", "100",
        ]

    def run_helper(self, attempts=12):
        return subprocess.run(
            self.command(attempts), capture_output=True, text=True, timeout=20,
            creationflags=subprocess.CREATE_NO_WINDOW,
        )

    def test_new_and_replace(self):
        self.destination.unlink()
        self.assertEqual(self.run_helper().returncode, 0)
        self.assertEqual(self.destination.read_bytes(), b"new launcher")
        self.source.write_bytes(b"updated launcher")
        self.assertEqual(self.run_helper().returncode, 0)
        self.assertEqual(self.destination.read_bytes(), b"updated launcher")
        self.assertFalse(self.source.exists())

    def test_transient_source_and_destination_locks(self):
        for target in (self.source, self.destination):
            with self.subTest(target=target.name):
                handle = self.lock(target)
                child = None
                try:
                    child = subprocess.Popen(
                        self.command(), stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True,
                        creationflags=subprocess.CREATE_NO_WINDOW,
                    )
                    lines = queue.Queue()
                    reader = threading.Thread(target=lambda: lines.put(child.stdout.readline()), daemon=True)
                    reader.start()
                    self.assertIn("Waiting for Windows", lines.get(timeout=20))
                    reader.join(timeout=2)
                finally:
                    self.kernel.CloseHandle(handle)
                    if child is not None:
                        try:
                            _, error = child.communicate(timeout=20)
                        except subprocess.TimeoutExpired:
                            child.kill()
                            child.communicate()
                            raise
                self.assertEqual(child.returncode, 0, error)
                self.assertEqual(self.destination.read_bytes(), b"new launcher")
                self.assertFalse(self.source.exists())
                self.source.write_bytes(b"new launcher")
                self.destination.write_bytes(b"previous launcher")

    def test_persistent_lock_preserves_both_files(self):
        handle = self.lock(self.destination)
        try:
            result = self.run_helper(attempts=4)
        finally:
            self.kernel.CloseHandle(handle)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn("Windows error", result.stderr)
        self.assertEqual(self.source.read_bytes(), b"new launcher")
        self.assertEqual(self.destination.read_bytes(), b"previous launcher")


if __name__ == "__main__":
    unittest.main()
