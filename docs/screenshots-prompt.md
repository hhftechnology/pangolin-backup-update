# Screenshots for the README

Use this file as a prompt for a person or an agent capturing the README screenshots. Each entry says which screen to open, what it should show and where to save the file. The README references each file. Replace current screenshots only after verifying them.

## How to capture

- Render the exact current build against an isolated controller and disposable test data. For real VPS checks use an authorized disposable VPS. Never capture a production server or claim success from an untested fixture.
- Use a desktop browser window 1440 pixels wide, light theme, browser zoom 100%. Crop to page content (no personal browser bars, bookmarks or other tabs). Screenshot 01 may be cropped to the sign-in card; the exact browser URL must remain in the README.
- Save as PNG under `docs/screenshots/readme/`, with the exact file names below. Keep each file under 400 KB (for example with `pngquant` or `oxipng`).
- Before saving, hide or replace anything private: use illustration-only documentation IPs or synthetic enrolled private addresses, reserved example domains, and blur or exclude any real fingerprint, recipient key, token, password or webhook address. Do not send requests to illustrative addresses.

## After capturing

Check that every referenced file exists, the page is fully loaded, and no secrets appear. Keep captions accurate about which workflows actually completed. Do not add screenshot capture to CI.

## The screenshots

| # | File | Screen | What it should show |
| --- | --- | --- | --- |
| 01 | `01-sign-in.png` | Browser at `http://127.0.0.1:8088` on first visit | The dashboard's own sign-in page, with the **Operator password** field masked and the **Sign in** button. Crop to the sign-in card for readability; show the exact URL in the README. |
| 02 | `02-overview-first-run.png` | **Overview** on a brand new install | The setup checklist with nothing done yet: no VPS saved, backups not set up. Show the whole first screen, including the navigation on the left. |
| 03 | `03-add-vps.png` | **Hosts & DNS → Add VPS** | The form filled in as in the README: **Where does Pangolin run?** set to **A remote VPS**, label `Pangolin`, role **Source**, IP `203.0.113.10`, port `22`, user `pabu`, a fingerprint starting `SHA256:` (blurred or fake), **Pangolin folder** left empty. The **Review details** button visible. |
| 04 | `04-prerequisites.png` | **Hosts & DNS**, after **Check prerequisites** on the saved VPS | Show a real prerequisite report when available; otherwise show the untouched prerequisite form before running a check and describe that state in the caption. Never invent a report. |
| 05 | `05-backup-settings.png` | **Settings → Backups & schedule** | Source VPS chosen, SSH key selected, recovery key downloaded and confirmed, **I have the matching private recovery key stored safely** ticked, **Schedule daily backups** ticked with a time such as 02:15, and the **Review backup settings** button. Use only a disposable public recipient; never show the private identity. |
| 06 | `06-first-backup.png` | **Backups** | Backup history with one sealed stack backup from today and its **Download encrypted copy** button. |
| 07 | `07-update.png` | **Updates → Update a VPS** | Source VPS chosen and illustrative current and target versions filled in, before typing confirmation. Do not claim release availability unless verified. |
| 08 | `08-migration.png` | **VPS migration** | The page header and the five steps (Set up hosts, Map domains, Plan move, Verify recovery, Review & move), with synthetic source and destination selected; do not claim DNS mapping or readiness unless tested. |

## Existing screenshots

The README's top image uses `docs/screenshots/light/overview.webp` and `docs/screenshots/dark/overview.webp`. Recapture both at the same size, one in each theme, showing **Overview** with a recent actual sealed example backup. Refresh all seven light and dark views (Overview, Activity, Backups, Guide, Hosts, Migration, Settings) and five mobile views (Overview, Backups, backup review, menu, Migration) from the same build.
