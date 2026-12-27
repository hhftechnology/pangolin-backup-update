"""Compute a release from reachable stable tags and the merged PR's labels."""
import os
import re
import subprocess
from pathlib import Path


def git(*args):
    return subprocess.check_output(["git", *args], text=True, errors="replace").strip()


def number(tag):
    return tuple(map(int, tag[1:].split(".")))


def next_version(previous, labels):
    if not previous:
        return "v1.0.0"
    major, minor, patch = number(previous)
    if "release:major" in labels:
        return f"v{major+1}.0.0"
    if "release:minor" in labels:
        return f"v{major}.{minor+1}.0"
    return f"v{major}.{minor}.{patch+1}"


# Hand-written upgrade steps for a release, such as reinstalling pabu-host.
UPGRADE_NOTES = ".github/release-notes/upgrade.md"


def upgrade_notes(ref, previous):
    """The upgrade notes file at ref, when this release changed it."""
    if not git("ls-tree", "--name-only", ref, "--", UPGRADE_NOTES):
        return ""
    # A note written for an earlier release is not repeated in later ones.
    if previous and not git("diff", "--name-only", previous, ref, "--", UPGRADE_NOTES):
        return ""
    return git("show", f"{ref}:{UPGRADE_NOTES}")


def section(version, ref, previous):
    span = f"{previous}..{ref}" if previous else ref
    lines = [f"## {version} ({git('log', '-1', '--format=%cs', ref)})", ""]
    notes = upgrade_notes(ref, previous)
    if notes:
        lines += ["### Upgrade notes", "", notes, "", "### Commits", ""]
    commits = git("log", "--no-merges", "--format=%h %s", span)
    for line in (commits or git("log", "-1", "--format=%h %s", ref)).splitlines():
        sha, _, title = line.partition(" ")
        # Keep commit messages inert in GitHub Markdown.
        title = title.replace("@", "＠").replace("\x60", "ʼ")
        lines.append(f"- \x60{sha} {title}\x60")
    return "\n".join(lines) + "\n"


def generate(branch, sha, labels, out):
    if branch != "main":
        return ("dev-" if branch == "dev" else "ci-") + sha[:12]
    tags = sorted((tag for tag in git("tag", "--merged", sha).splitlines()
                   if re.fullmatch(r"v(?:0|[1-9]\d*)(?:\.(?:0|[1-9]\d*)){2}", tag)),
                  key=number, reverse=True)
    if tags and git("rev-list", "-1", tags[0]) == sha:
        version = tags.pop(0)
    else:
        version = next_version(tags[0] if tags else None, labels)
        if git("tag", "--list", version):
            raise ValueError("Version already exists outside this history")
    notes = section(version, sha, tags[0] if tags else None)
    (out / "notes.md").write_text(notes)
    history = [section(tag, tag, prev) for tag, prev in zip(tags, tags[1:] + [None])]
    (out / "CHANGELOG.md").write_text("# Changelog\n\n" + "\n".join([notes, *history]))
    return version


if __name__ == "__main__":
    print(generate(os.environ["CHANNEL"], os.environ["GITHUB_SHA"],
                   os.getenv("LABELS", "").splitlines(), Path(os.environ["RUNNER_TEMP"])))
