import importlib.util
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("slate_package", Path(__file__).with_name("package.py"))
package = importlib.util.module_from_spec(spec)
spec.loader.exec_module(package)


class PackageSigning(unittest.TestCase):
    def test_defaults_and_precedence(self):
        with tempfile.TemporaryDirectory() as d:
            home = Path(d)
            self.assertEqual(package.mac_signing({}, home), ("-", []))
            local = home / ".slate-kanban/signing/identity.sha1"
            local.parent.mkdir(parents=True)
            identity = "ABCDEF1234" * 4
            local.write_text(identity + "\n")
            self.assertEqual(package.mac_signing({}, home), (identity, ["--timestamp=none"]))
            self.assertEqual(package.mac_signing({"SLATE_DESKTOP_SIGN_IDENTITY": "Developer ID Application: Test"}, home),
                             ("Developer ID Application: Test", ["--options", "runtime", "--timestamp"]))
            self.assertEqual(package.mac_signing({"SLATE_DESKTOP_SIGN_IDENTITY": "Local", "SLATE_DESKTOP_SIGN_MODE": "local"}, home),
                             ("Local", ["--timestamp=none"]))
            self.assertEqual(package.mac_signing({"SLATE_DESKTOP_SIGN_IDENTITY": "-"}, home), ("-", []))
            dedicated = local.with_name("dedicated-identity.sha1")
            dedicated.write_text(identity)
            keychain = local.with_name("slate-local.keychain-db")
            with self.assertRaises(ValueError):
                package.mac_signing({}, home)
            keychain.touch()
            self.assertEqual(package.mac_signing({}, home), (identity, ["--timestamp=none", "--keychain", str(keychain)]))
            local.write_text("invalid")
            with self.assertRaises(ValueError):
                package.mac_signing({}, home)

    def test_dedicated_password_not_subprocess_argument(self):
        with tempfile.TemporaryDirectory() as d:
            keychain = Path(d) / "slate-local.keychain-db"
            password = keychain.with_name("slate-local.keychain-pass")
            password.write_bytes(b"synthetic-test-only\n")
            password.chmod(0o600)
            with patch.object(package, "unlock_keychain", side_effect=RuntimeError("OSStatus -1")) as unlock:
                with patch.object(package, "run") as run:
                    with self.assertRaisesRegex(RuntimeError, "OSStatus -1") as error:
                        package.unlock_dedicated_signing_keychain(["--keychain", str(keychain)])
                    self.assertNotIn("synthetic-test-only", str(error.exception))
                    run.assert_not_called()
                unlock.assert_called_once_with(keychain, b"synthetic-test-only")
            password.chmod(0o644)
            with patch.object(package, "unlock_keychain") as unlock:
                with self.assertRaises(ValueError):
                    package.unlock_dedicated_signing_keychain(["--keychain", str(keychain)])
                unlock.assert_not_called()

    def test_unknown_mode_fails(self):
        with tempfile.TemporaryDirectory() as d:
            with self.assertRaises(ValueError):
                package.mac_signing({"SLATE_DESKTOP_SIGN_IDENTITY": "Local", "SLATE_DESKTOP_SIGN_MODE": "wrong"}, Path(d))


if __name__ == "__main__":
    unittest.main()
