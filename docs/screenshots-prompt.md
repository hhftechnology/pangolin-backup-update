# Screenshots for the README

Use this file as a prompt for a person or an agent capturing the README screenshots. Each entry says which screen to open, what it should show and where to save the file. The README already has a hidden placeholder for each one.

## How to capture

- Run the latest image with the README's install steps on a test machine, connected to a disposable test VPS. Never capture a real server.
- Use a desktop browser window 1440 pixels wide, light theme, browser zoom 100%. Crop to the page content (no browser bars, bookmarks or other tabs), except for screenshot 01.
- Save as PNG under `docs/screenshots/readme/`, with the exact file names below. Keep each file under 400 KB (for example with `pngquant` or `oxipng`).
- Before saving, hide or replace anything private: use the documentation IP `203.0.113.10` for the VPS, `example.org` domains, and blur any real fingerprint, recipient key, token, password or webhook address.

## After capturing

For each file you add, open `README.md`, find the comment that starts with `<!-- SCREENSHOT: docs/screenshots/readme/<file name>`, and remove the comment lines around the `<img>` tag so it shows. Delete the first line of the comment (`<!-- SCREENSHOT: ...`) and the closing `-->`, and keep the `<img ...>` line. Leave the placeholder hidden for any screenshot you haven't captured yet, so the README never shows a broken image.

## The screenshots

| # | File | Screen | What it should show |
| --- | --- | --- | --- |
| 01 | `01-sign-in.png` | Browser at `http://127.0.0.1:8088` on first visit | The dashboard's own sign-in page, with the **Operator password** field masked and the **Sign in** button. Include the address bar so readers can see the address. |
| 02 | `02-overview-first-run.png` | **Overview** on a brand new install | The setup checklist with nothing done yet: no VPS saved, backups not set up. Show the whole first screen, including the navigation on the left. |
| 03 | `03-add-vps.png` | **Hosts & DNS → Add VPS** | The form filled in as in the README: **Where does Pangolin run?** set to **A remote VPS**, label `Pangolin`, role **Source**, IP `203.0.113.10`, port `22`, user `pabu`, a fingerprint starting `SHA256:` (blurred or fake), **Pangolin folder** left empty. The **Review details** button visible. |
| 04 | `04-prerequisites.png` | **Hosts & DNS**, after **Check prerequisites** on the saved VPS | A report with most items ready and one item missing (for example Python, or `sqlite3` support), showing the install command for Debian or Ubuntu and the **Check again** button. |
| 05 | `05-backup-settings.png` | **Settings → Backups & schedule** | Source VPS chosen, SSH key selected, recovery key downloaded and confirmed, **I have the matching private recovery key stored safely** ticked, **Schedule daily backups** ticked with a time such as 02:15, and the **Review backup settings** button. Blur the public recipient. |
| 06 | `06-first-backup.png` | **Backups** | Backup history with one sealed stack backup from today and its **Download encrypted copy** button. |
| 07 | `07-update.png` | **Updates → Update a VPS** | A newer stable Pangolin release available, the source VPS chosen, current and target versions filled in, before typing the confirmation. |
| 08 | `08-migration.png` | **VPS migration** | The page header and the five steps (Set up hosts, Map domains, Plan move, Verify recovery, Review & move), with the first two done. |

## Existing screenshots

The README's top image uses `docs/screenshots/light/overview.webp` and `docs/screenshots/dark/overview.webp`. If the dashboard has changed, recapture both at the same size, one in each theme, showing **Overview** on a set-up install with a recent sealed backup.
