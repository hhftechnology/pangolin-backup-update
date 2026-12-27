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
            self.assertNotIn("Upgrade notes", history)

    def test_upgrade_notes_only_in_the_release_that_changed_them(self):
        with tempfile.TemporaryDirectory() as tmp, chdir(tmp):
            git("init", "-q")
            git("config", "user.email", "test@example.org")
            git("config", "user.name", "Test")
            git("commit", "--allow-empty", "-m", "first")
            git("tag", "v1.0.0")
            notes = Path(tmp) / ".github" / "release-notes" / "upgrade.md"
            notes.parent.mkdir(parents=True)
            notes.write_text("- Reinstall pabu-host on each VPS.\n")
            git("add", ".")
            git("commit", "-q", "-m", "add upgrade note")
            git("tag", "v1.0.1")
            git("commit", "--allow-empty", "-m", "later fix")
            out = Path(tmp) / "out"
            out.mkdir()
            self.assertEqual(generate("main", git("rev-parse", "HEAD"), [], out), "v1.0.2")
            # The note belongs to v1.0.1, which changed it, and is not repeated.
            self.assertNotIn("Reinstall", (out / "notes.md").read_text())
            v101 = (out / "CHANGELOG.md").read_text().split("## v1.0.1")[1]
            self.assertIn("### Upgrade notes\n\n- Reinstall pabu-host on each VPS.\n\n### Commits", v101)
            git("checkout", "-q", "v1.0.1")
            git("tag", "-d", "v1.0.1")
            self.assertEqual(generate("main", git("rev-parse", "HEAD"), [], out), "v1.0.1")
            self.assertIn("Reinstall pabu-host", (out / "notes.md").read_text())
            # An emptied note adds no section.
            notes.write_text("")
            git("commit", "-q", "-am", "clear upgrade note")
            self.assertEqual(generate("main", git("rev-parse", "HEAD"), [], out), "v1.0.1")
            self.assertNotIn("Upgrade notes", (out / "notes.md").read_text())
