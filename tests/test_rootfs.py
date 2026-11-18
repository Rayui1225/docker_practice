import json
import os
from pathlib import Path
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "scripts"))
import rootfs
import setup


class RootfsTests(unittest.TestCase):
    def test_download_checksum_failure_does_not_publish_cache(self):
        with tempfile.TemporaryDirectory() as work:
            base = Path(work)
            source = base / "download"
            source.write_bytes(b"damaged download")
            item = {"url": source.as_uri(), "sha256": "0" * 64}
            with patch.object(setup, "ROOT", base):
                with self.assertRaisesRegex(RuntimeError, "SHA-256 mismatch"):
                    setup.fetch(item)
            self.assertEqual(list((base / ".cache").iterdir()), [])

    def test_checksum_failure_preserves_existing_rootfs(self):
        with tempfile.TemporaryDirectory() as work:
            base = Path(work)
            binary = base / "wrong-busybox"
            binary.write_bytes(b"wrong checksum")
            destination = base / "rootfs"
            destination.mkdir()
            marker = destination / "preserved"
            marker.write_text("keep")
            with self.assertRaisesRegex(RuntimeError, "SHA-256 mismatch"):
                rootfs.build(binary, destination, {"sha256": "0" * 64})
            self.assertEqual(marker.read_text(), "keep")
            self.assertEqual(list(destination.iterdir()), [marker])

    def test_symlink_escape_rejected(self):
        with tempfile.TemporaryDirectory() as work:
            base = Path(work)
            (base / "escape").symlink_to("/etc/passwd")
            with self.assertRaisesRegex(RuntimeError, "unexpected symlink"):
                rootfs.manifest(base)

    def test_non_elf_rejected_even_with_matching_digest(self):
        with tempfile.TemporaryDirectory() as work:
            binary = Path(work) / "not-elf"
            binary.write_bytes(b"not ELF")
            with self.assertRaisesRegex(RuntimeError, "ELF64"):
                rootfs.validate_binary(binary, rootfs.digest(binary))

    def test_rebuild_is_deterministic(self):
        lock = json.loads((rootfs.ROOT / "toolchain.lock.json").read_text())["busybox"]
        binary = rootfs.ROOT / ".cache" / lock["sha256"]
        # check is deliberately offline; setup must precede all checks.
        self.assertTrue(binary.is_file(), "run make setup first")
        with tempfile.TemporaryDirectory() as work:
            destination = Path(work) / "rootfs"
            rootfs.build(binary, destination, lock)
            first = (destination / "manifest.json").read_bytes()
            old_mask = os.umask(0o077)
            try:
                rootfs.build(binary, destination, lock)
            finally:
                os.umask(old_mask)
            self.assertEqual(first, (destination / "manifest.json").read_bytes())
            (destination / "bin/extra").write_text("unexpected")
            with self.assertRaises(RuntimeError):
                rootfs.verify(destination, lock)


if __name__ == "__main__":
    unittest.main()
