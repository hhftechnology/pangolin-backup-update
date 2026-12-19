from contextlib import chdir
import tempfile
import unittest
from pathlib import Path

from version import git, generate, next_version


class ReleaseTest(unittest.TestCase):
    def test_labels(self):
        self.assertEqual(next_version(None, []), "v1.0.0")
        self.assertEqual(next_version("v1.2.9", []), "v1.2.10")
        self.assertEqual(next_version("v1.2.9", ["release:minor"]), "v1.3.0")
        self.assertEqual(next_version("v1.2.9", ["release:minor", "release:major"]), "v2.0.0")

    def test_channels_and_repeated_run(self):
        with tempfile.TemporaryDirectory() as tmp, chdir(tmp):
            git("init", "-q")
            git("config", "user.email", "test@example.org")
            git("config", "user.name", "Test")
            git("commit", "--allow-empty", "-m", "original")
            git("tag", "v1.2.9")
            git("tag", "v1.2.10-rc1")
            git("commit", "--allow-empty", "-m", "new @user")
            sha = git("rev-parse", "HEAD")
            out = Path(tmp)
            for channel in ("dev", "ci"):
                self.assertEqual(generate(channel, sha, [], out), channel + "-" + sha[:12])
                self.assertFalse((out / "notes.md").exists())
            self.assertEqual(generate("main", sha, [], out), "v1.2.10")
            git("tag", "v1.2.10")
            self.assertEqual(generate("main", sha, ["release:major"], out), "v1.2.10")
            self.assertNotIn("original", (out / "notes.md").read_text())
            history = (out / "CHANGELOG.md").read_text()
            self.assertIn("original", history)
            self.assertNotIn("@user", history)
            self.assertEqual(history.count("new"), 1)
