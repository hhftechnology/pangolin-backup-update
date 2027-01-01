<div align="center">
  <img src="ui/public/logo.svg" alt="HHF Technology" width="180">
  <h1>Pangolin Backup &amp; Move</h1>
  <p><strong>Back up, update and move your self-hosted Pangolin server from one simple dashboard.</strong></p>
  <p><a href="#install-in-5-minutes">Install</a> · <a href="#first-time-setup">First-time setup</a> · <a href="#restore-a-backup">Restore</a> · <a href="#troubleshooting">Troubleshooting</a> · <a href="https://github.com/hhftechnology/pangolin-backup-update/releases">Releases</a> · <a href="https://forum.hhf.technology/">Community</a></p>
</div>

**Watch: install, configure backups and update Pangolin on the same VPS**

https://github.com/user-attachments/assets/57695420-2f18-406a-911a-5fc825c24c33

*Live Ubuntu lab recording (17:10). The released v1.1.0 installer reached readiness in 87 seconds with the checksum-verified script already downloaded and the controller image cached. The dashboard captures a sealed encrypted backup and updates the running Pangolin stack from 1.28.2 to 1.29.1. The first attempt safely refuses a stale Compose override in the copied lab fixture; after correcting it and creating a fresh backup, the retry succeeds. The final running container, SQLite integrity and existing user/domain counts, and HTTPS response were independently verified. Private credential-handling steps are omitted. This is not a migration or restore demonstration.*

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/screenshots/dark/overview.webp">
  <img src="docs/screenshots/light/overview.webp" alt="The Pangolin Backup & Move dashboard">
</picture>

*Screenshots show the current dashboard running against a disposable example controller with synthetic host profiles and an actual sealed example archive. They do not attest to live VPS prerequisites, update or migration success.*

## What it does

Pangolin Backup &amp; Move is one small container with a web dashboard. You point it at the VPS that runs Pangolin, and it:

- **Backs up** your Pangolin database on a schedule, encrypted with a key only you hold.
- **Checks your servers** for everything it needs (Docker, Python and so on) and shows the exact command to install anything that is missing.
- **Updates Pangolin** to the latest stable release, taking a backup first.
- **Moves Pangolin** to a new VPS and switches your Cloudflare DNS records, when you are ready.
- **Alerts you** when a backup fails or a new Pangolin release is out.

You never copy scripts to your servers. The dashboard connects over SSH and does the work for you.

## What you need

- **A computer to run the dashboard.** Any Linux machine, Mac or Windows PC with [Docker](https://docs.docker.com/get-docker/) installed. A small separate server or a home machine is best, so the dashboard keeps working even when your Pangolin VPS is down.
- **Your Pangolin server.** Usually a VPS, but it can also be the same machine that runs the dashboard. Pangolin must use its built-in SQLite database. The standard folder is `/opt/pangolin`, and you can choose another one when you add the server.
- **SSH access to that server.** You will create a dedicated login for the dashboard during setup. The dashboard signs in over SSH even when Pangolin runs on the same machine.

## Install in 5 minutes

### Guided Linux quickstart

For a fresh Debian or Ubuntu controller installation, the guided installer takes care of the restricted SSH account, the release-matched helper, the controller key, the host fingerprint, and the initial prerequisite check. It does not replace the existing Pangolin installation or enable updates, migration, or scheduled backups.

Use the guided install on a fresh controller. These commands use released **v1.1.0**. For another version, replace the release tag in both download URLs and the installer command with the same exact tag from [Releases](https://github.com/hhftechnology/pangolin-backup-update/releases).

**Same machine (existing Pangolin VPS):** First check that your Pangolin services are running:

```sh
sudo docker compose -f /opt/pangolin/docker-compose.yml ps
```

Download the installer and checksum file:

```sh
mkdir -p ~/pabu-install
cd ~/pabu-install
curl -fL -O https://github.com/hhftechnology/pangolin-backup-update/releases/download/v1.1.0/setup_backup_update_manager.sh
curl -fL -O https://github.com/hhftechnology/pangolin-backup-update/releases/download/v1.1.0/SHA256SUMS.txt
grep '  ./setup_backup_update_manager.sh$' SHA256SUMS.txt | sha256sum -c -
```

Continue only if the checksum prints exactly `./setup_backup_update_manager.sh: OK`. Review the installer, then run:

```sh
sudo bash setup_backup_update_manager.sh --version v1.1.0
```

Review the setup summary and type `yes` when prompted. The installer starts the controller and reports whether the SSH and backup prerequisite checks passed.

If your Pangolin folder or SSH port is different, add --stack /srv/pangolin or --ssh-port 2222. The Pangolin folder must hold docker-compose.yml, config/config.yml and config/db/db.sqlite as real files, because backups copy them; the installer names any that is missing before it installs anything. Docker with Compose v2, curl, OpenSSL, an existing SSH server, Python 3 with SQLite, sudo, OpenSSH tools and standard Debian/Ubuntu utilities must already be installed. To check your options without changing anything, add --check-options; it needs no sudo. The guided path is for a fresh controller; it refuses to overwrite an existing pabu identity or helper. To upgrade a guided install, see **Upgrade a guided install** below. For installations made another way, use the manual setup below.

**Separate controller (recommended for surviving loss of the Pangolin VPS):**

```sh
sudo bash setup_backup_update_manager.sh --controller --version vX.Y.Z --source-ip YOUR_VPS_IP
```

The controller generates a dedicated public key and shows the source enrollment command to run on the Pangolin VPS with the same reviewed release script. Paste the independently obtained fingerprint from that VPS back into the waiting controller terminal. Before it saves the host, the installer signs in from the controller's Docker network with that fingerprint and checks that pabu-host there is from the same release. If the fingerprint was wrong, it stops and nothing is recorded as verified; run the same command again and it asks for the fingerprint again. The private key never leaves the controller. A private IP is supported when it is reachable from the controller; the exact endpoint is enrolled. For an existing public service address separate from SSH, configure the service IP according to the host setup guide before any migration.

The installer keeps the controller bound to http://127.0.0.1:8088 (or the port you choose). Use an SSH tunnel from another computer. If a host firewall or SSH listen address stops the installer's SSH check, it says so. With --same-host, it names the controller's Docker network subnet: allow only that subnet on the SSH port, or run again with --source-ip set to an address of the VPS the network can reach, or use a separate controller. With a separate controller, SSH reaches the VPS from the controller machine's own address, not its Docker subnet, so allow that address on the SSH port. Do not disable the firewall or widen the SSH allowlist indiscriminately. It prints the local command to retrieve the operator password, not the password itself. You can configure private HTTPS separately using the instructions below; do not expose the plain HTTP port or trust arbitrary proxies.

**Finish in the dashboard (guided install):**

1. On the controller, retrieve the operator password in a private terminal. Never post or record it:

   ```sh
   sudo cat /opt/pangolin-backup-quickstart/operator_token
   ```

2. If your browser runs on another computer, open a terminal **on that computer** and leave this SSH tunnel running. Replace `YOUR_USER` and `YOUR_VPS` with your normal SSH login and controller address:

   ```sh
   ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:8088:127.0.0.1:8088 YOUR_USER@YOUR_VPS
   ```

   Open [http://127.0.0.1:8088](http://127.0.0.1:8088) and sign in with the operator password. Keep the dashboard loopback-only; you do not need to expose port 8088 publicly.
3. Open **Settings → Backups & schedule**. The enrolled host and mounted SSH key are ready for selection; no upload is needed for this check. Choose the host and confirm its prerequisite check passes.
4. Download the new private recovery key, save it offline in a safe place, and select the downloaded file to verify it. Confirm you stored the key safely. Choose a daily schedule and timezone, then review the settings and choose **Verify and activate**.
5. Open **Backups → Review stack backup → Capture and encrypt stack**. Wait for a sealed archive and use **Download encrypted copy** to keep an off-host copy. Keep the recovery key separately; a sealed archive alone is not a tested restore.

**Update Pangolin on the same VPS (v1.1.0):**

1. Keep a verified recovery point and an off-host encrypted archive. Plan downtime and read the official release notes. In **Updates**, enter the version actually running (verify it from the host’s Compose status, not just a previously entered value) and choose **Check for update**.
2. Choose **Update a VPS**, select your enrolled host and make sure the Pangolin update prerequisite check says ready. Enter the current and latest stable target versions.
3. Select a one-time, unencrypted SSH private key authorized for that host. In v1.1.0 this update form requires the upload even when the guided key is mounted for prerequisite checks. Use your own authorized key, or make an owner-only temporary copy of the guided key **on the controller**, from your normal SSH account:

   ```sh
   test ! -e "$HOME/.pabu-upgrade-key" &&
   sudo install -m 0600 -o "$(id -u)" -g "$(id -g)" /opt/pangolin-backup-quickstart/ssh-key "$HOME/.pabu-upgrade-key"
   ```

   If your browser runs on a different Linux or macOS computer, transfer the copy over your existing authenticated SSH connection into a private local folder. On a later update this reuses the folder, but only if it is a real directory you own, and sets it back to owner-only first:

   ```sh
   private_dir="$HOME/pabu-upgrade-private"
   if [ -e "$private_dir" ] || [ -L "$private_dir" ]; then
     [ -d "$private_dir" ] && [ ! -L "$private_dir" ] && [ -O "$private_dir" ] && chmod 700 "$private_dir"
   else
     mkdir -m 700 "$private_dir"
   fi &&
   test ! -e "$private_dir/.pabu-upgrade-key" &&
   scp YOUR_USER@YOUR_VPS:~/.pabu-upgrade-key "$private_dir/"
   ```

   If it stops without copying, `~/pabu-upgrade-private` is not a folder you own, or a key from an earlier update is still in it: remove that key, or move the path aside, and run it again.

   Choose the temporary key file in the update form. The controller uses it in memory for this operation. Remove the temporary copy from both computers after submission: `rm -f "$HOME/.pabu-upgrade-key"` on the controller, and `rm -f "$HOME/pabu-upgrade-private/.pabu-upgrade-key" && rmdir "$HOME/pabu-upgrade-private"` on the browser computer. Windows users can use their trusted SSH/SFTP client and an owner-only local folder instead. Never display or share the key, or loosen the original guided key's permissions.
4. Type the exact confirmation shown by the form and choose **Back up and update Pangolin**. Wait for the result. It takes a verified private on-host snapshot before replacing the Pangolin container, but the off-host encrypted archive is still essential.
5. Verify the new running image and health using the Pangolin stack’s normal Compose files (for example `sudo docker compose --project-directory /opt/pangolin ps`, which reads the normal Compose file and override), and check your actual routes, sign-in and important data. A failed preflight means nothing was shut down; fix the reported cause rather than bypassing it. Recheck the installed release in the dashboard. Gerbil, Traefik and CrowdSec are not updated by this action.

The installer preserves its exact setup on a rerun, refuses changed enrollment or existing files, and never rotates private credentials or deletes archives. Until its pinned SSH check has passed once, a rerun may correct the fingerprint, --source-ip or --ssh-port; after that, those are refused too. If interrupted or prerequisites fail, fix the reported problem and run the same command again; do not delete the controller volume or existing keys. For a different source or access scheme, use the manual configuration instructions rather than rerunning with different flags.

**Upgrade a guided install:** download and verify the newer release's **setup_backup_update_manager.sh** as above, then run it with --upgrade and the new version. Add --install-dir if you chose a different folder; every other setting is read from the saved installation, and options that would change it are refused.

```sh
sudo bash setup_backup_update_manager.sh --upgrade --version vX.Y.Z
```

On the same machine this replaces pabu-host with the new release's checksum-verified helper and then the controller image, in that order. With a separate controller, it prints the command to run on the Pangolin VPS first (the same script with --enroll --upgrade --version vX.Y.Z) and waits for you to press Enter. It then signs in to the VPS with the pinned fingerprint and switches the controller only if pabu-host there reports the new release; otherwise it stops with nothing on the controller changed. Both checks from the install run again: the sudo policy and database read on the VPS, and the controller's version and backup prerequisites. Keys, the operator password, the pinned fingerprint, the sudo rule, the schedule and archives are kept. Everything the upgrade keeps is checked before pabu-host is replaced, and a new helper that fails its checks is swapped back for the earlier one. A hand-edited compose.yml, a missing operator password, an extra sudo grant, a pabu home or .ssh folder that is no longer mode 0755, an older version, or a release on one side and a dev build on the other is refused before anything changes. A check that fails later, after pabu-host or the controller image was switched, does not roll them back. If an upgrade stops partway, fix the reported problem and run the same command again to finish it. If it stopped after compose.yml or the VPS's pabu-host record had already moved to its release, the installer refuses a later release and names the one to finish first. If it stopped before either moved, a later release can be installed directly. A newer controller may update its database, so going back to the earlier release is not supported.

### Manual installation

**1. Make a folder and download the Compose file.**

```sh
mkdir pangolin-backup && cd pangolin-backup
curl -fsSL -o compose.yml https://raw.githubusercontent.com/hhftechnology/pangolin-backup-update/main/compose.yml
```

**2. Start the container.**

```sh
docker compose up -d
```

**3. Get your password.** The standard Compose installation generates one on first startup. Run this in a private interactive terminal in the Compose directory (do not use `-T`, pipes or output redirection). If you configured your own operator secret instead, use that credential.

```sh
docker compose exec controller /pangolin-backup operator-token
```

**4. Open the dashboard.** Go to **http://127.0.0.1:8088** in your browser. Enter the password from step 3 on the sign-in page and choose **Sign in**.

<img src="docs/screenshots/readme/01-sign-in.png" alt="The dashboard sign-in card with a masked example operator password" width="600">

That's it. Keep the password somewhere safe, such as a password manager. A sign-in lasts until you choose **Sign out**, close every dashboard tab for 4 hours, change the password, or 24 hours pass. An open dashboard tab keeps checking for updates, so it keeps the sign-in alive until the 24 hours are up. Scripts can still call the API with HTTP Basic (`curl -u operator`, which prompts for the password). For writes, send the exact configured `Origin` header; see [Advanced configuration](docs/configuration.md).

> **Running the dashboard on another computer?** See [Open the dashboard from another computer](#open-the-dashboard-from-another-computer). For phone access, see [Reach the dashboard from your phone](docs/phone-recovery.md).

### Open the dashboard from another computer

The dashboard only accepts sign-in, and every change, at the exact address in `PABU_PUBLIC_ORIGIN`. That address can be plain HTTP only on a loopback address (for example `http://127.0.0.1:…`, `http://localhost:…` or `http://[::1]:…`). Any other address must be HTTPS, because over plain HTTP the password and session cookie would cross your network unencrypted. So `http://192.168.1.10:8088` is refused, and the controller won't start with it.

Keep the `ports` line on `127.0.0.1` and pick one of these:

1. **SSH tunnel.** Nothing to change on the server. On your browser computer run `ssh -N -o ExitOnForwardFailure=yes -L 127.0.0.1:8088:127.0.0.1:8088 you@your-dashboard-server`, leave it running and open http://127.0.0.1:8088. For a custom loopback port, change the mapping and configured origin accordingly.
2. **HTTPS in front.** Run a TLS proxy on the dashboard machine that forwards to `127.0.0.1:8088`, and set `PABU_PUBLIC_ORIGIN` to the exact HTTPS origin you open, including a non-default port if used. With [Caddy](https://caddyserver.com/docs/caddyfile) on a LAN address, for example:

   ```caddyfile
   https://192.168.1.10:8443 {
       tls internal
       reverse_proxy 127.0.0.1:8088
   }
   ```

   The controller also has to trust the proxy, or sign-in works but host checks, notification setup and managed updates are refused, and every browser shares one sign-in limit. Behind the proxy, the controller sees requests coming from its Docker network's gateway. Find that address in the Compose directory:

   ```sh
   docker inspect --format '{{range .NetworkSettings.Networks}}{{.Gateway}}{{end}}' "$(docker compose ps -q controller)"
   ```

   Then put both settings in `.env`, using the gateway address it printed. If your `compose.yml` sets `PABU_PUBLIC_ORIGIN` to a fixed address instead of `"${PABU_PUBLIC_ORIGIN:-…}"`, that address wins over `.env`, so change it there or point it back at `.env`:

   ```sh
   PABU_PUBLIC_ORIGIN=https://192.168.1.10:8443
   PABU_TRUSTED_PROXIES=172.18.0.1
   ```

   On an installation from before v1.0.5, your `compose.yml` doesn't pass `PABU_TRUSTED_PROXIES` to the controller yet. Don't download the file again, because that would replace any settings or mounts you added to it, such as `PABU_READ_ONLY`. Keep a copy, then add this one line under `environment:`, next to `PABU_PUBLIC_ORIGIN`:

   ```yaml
         PABU_TRUSTED_PROXIES: "${PABU_TRUSTED_PROXIES:-}"
   ```

   Run `docker compose up -d` to apply both.

   On a guided install, the settings are in the generated `compose.yml` in its install folder, `/opt/pangolin-backup-quickstart` unless you chose another, and that file is JSON. Print the gateway with `sudo docker inspect --format '{{range .NetworkSettings.Networks}}{{.Gateway}}{{end}}' "$(sudo docker compose -f /opt/pangolin-backup-quickstart/compose.yml ps -q controller)"`. Then, in the file's `environment` object, change `"PABU_PUBLIC_ORIGIN"` to your HTTPS origin and add `"PABU_TRUSTED_PROXIES": "172.18.0.1"` with the gateway it printed, keeping the commas JSON needs, and apply it with `sudo docker compose -f /opt/pangolin-backup-quickstart/compose.yml up -d`. The installer can only check its own loopback setup, so `--upgrade` then refuses the edited file: upgrade that install by changing the `image` tag in the same file to the new release and reinstalling pabu-host as in the manual setup.

   Only list the gateway: the controller then reads the browser's address and `https` from the headers Caddy adds, and Caddy replaces any such headers a browser sends. Install and trust Caddy's local certificate authority on the browser device before signing in. Do not bypass certificate warnings. A hostname with a real certificate, or [Tailscale Serve](docs/phone-recovery.md), avoids the warning. To check it, open **Notifications** from a computer on your private network. If it says "Receiver review is not enabled on this controller", a missing or wrong `PABU_TRUSTED_PROXIES` is one possible cause. The same message also appears when the controller runs read-only (`PABU_READ_ONLY=1`) or when the request comes from a public address. If notifications are set in `.env`, the page shows "Locked by deployment configuration" instead, so it can't confirm the proxy setup.

Don't change the `ports` line to listen on every address (for example `8088:8080`): that puts the plain-HTTP port on your whole network, and sign-in from it is refused anyway.

## First-time setup

Follow these steps once. **Overview** always shows what is left to do.

<img src="docs/screenshots/readme/02-overview-first-run.png" alt="Overview on a new install, showing the setup steps" width="800">

Used the guided installer? The restricted login, helper, key and host enrollment are already configured. Skip the manual enrollment steps below and use **Finish in the dashboard** above. For manual same-machine enrollment, run any server commands on that machine and choose **This machine** in the dashboard; use the address it fills in, not `localhost`.

### Step 1: Create a login for the dashboard on your VPS

Run this **on your Pangolin VPS**. It creates a user called `pabu` for the dashboard to sign in as. The user has no password, so only the dashboard's key can sign in.

```sh
sudo adduser --disabled-password --gecos "" pabu
```

The dashboard needs root to read the Pangolin database, update Pangolin and move it. Instead of giving `pabu` full `sudo`, install the small `pabu-host` helper. It is the only program `pabu` may run as root, it runs only this dashboard's own backup, update and move steps by name, and only on the Pangolin folder you list. It never runs a command sent over SSH.

The easiest way is to finish step 3, then choose **Check prerequisites** on the VPS. The dashboard shows the exact command for your release and CPU, ready to copy. To do it by hand, replace `VERSION` with the dashboard version shown on **Overview** (for example `1.1.0`) and `ARCH` with `amd64` or `arm64` (`uname -m` shows `x86_64` or `aarch64`):

```sh
cd "$(mktemp -d)" &&
curl -fsSLO https://github.com/hhftechnology/pangolin-backup-update/releases/download/vVERSION/pabu-host-linux-ARCH &&
curl -fsSLO https://github.com/hhftechnology/pangolin-backup-update/releases/download/vVERSION/SHA256SUMS.txt &&
grep ' ./pabu-host-linux-ARCH$' SHA256SUMS.txt | sha256sum -c - &&
sudo install -D -o root -g root -m 0755 pabu-host-linux-ARCH /usr/local/libexec/pabu-host &&
sudo install -d -o root -g root -m 0755 /etc/pabu-host &&
echo '{"stacks":["/opt/pangolin"]}' | sudo tee /etc/pabu-host/root.json >/dev/null &&
echo 'pabu ALL=(root) NOPASSWD: /usr/local/libexec/pabu-host root *' | sudo EDITOR='tee' visudo -f /etc/sudoers.d/pangolin-backup
```

The commands are joined with `&&`, so nothing is installed if the download or the checksum check fails. If Pangolin lives somewhere else, put that folder in `root.json` instead of `/opt/pangolin`. The helper only works on a folder that root owns and only root can change, and the same goes for every folder above it, so a folder in a user's home directory is refused. The last command saves the sudo rule through `visudo`, which checks it before saving so a typo can't lock you out of `sudo`. It also replaces an older `NOPASSWD:ALL` rule in the same file. Install the helper again whenever you update the dashboard; **Check prerequisites** tells you when the one on the VPS comes from another release.

> **What the helper does and doesn't protect.** If someone steals the dashboard's SSH key, they can no longer run any command as root, read other files, or touch folders outside the one you listed. They can still run the dashboard's own steps on that folder: stop and start Pangolin, read its database and settings files, update it to an official Pangolin release, and, during a move, unpack a stack copy into that folder and start it with Docker Compose. Starting a Compose stack can run containers with root-level access to the VPS, so treat the dashboard key as a powerful credential: keep it only on the controller, and limit where it can be used from (see the tip in step 2). Full `NOPASSWD:ALL` sudo still works, but it gives that key every root command.

### Step 2: Make an SSH key for the dashboard

Run these commands **on your own computer**. The first makes a new key just for the dashboard. The second lets that key sign in as `pabu`. Replace `YOUR_VPS_IP` with your server's address.

```sh
ssh-keygen -t ed25519 -N "" -C pangolin-backup -f ~/.ssh/pangolin-backup
ssh-copy-id -i ~/.ssh/pangolin-backup.pub pabu@YOUR_VPS_IP
```

If `ssh-copy-id` asks for a password, add the key on the VPS by hand instead. Run this **on the VPS**, pasting the contents of `~/.ssh/pangolin-backup.pub`:

```sh
sudo mkdir -p /home/pabu/.ssh
echo "PASTE THE CONTENTS OF pangolin-backup.pub HERE" | sudo tee /home/pabu/.ssh/authorized_keys
sudo chown -R pabu:pabu /home/pabu/.ssh
sudo chmod 700 /home/pabu/.ssh && sudo chmod 600 /home/pabu/.ssh/authorized_keys
```

Whenever the dashboard asks for an SSH key, choose the private key file `~/.ssh/pangolin-backup` (not the `.pub` file).

> **Tip:** limit the key to the controller's address. On the VPS, put `from="CONTROLLER_IP",no-port-forwarding,no-agent-forwarding,no-X11-forwarding ` (with the trailing space) at the start of the key's line in `/home/pabu/.ssh/authorized_keys`, using the address the controller connects from.

### Step 3: Add your VPS

First, get your VPS's fingerprint. It lets the dashboard confirm it is talking to the right server. Run this **on the VPS**:

```sh
ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub
```

Copy the part that starts with `SHA256:`. The dashboard asks the VPS for its Ed25519 key first, so this pin works on a normal server that also has ECDSA and RSA keys. An ECDSA or RSA fingerprint works too, if that is the one you have verified.

Then, in the dashboard, open **Hosts & DNS** and choose **Add VPS**. Under **Where does Pangolin run?**, choose **A remote VPS**, or **This machine** if Pangolin runs on the same computer as the dashboard. Then fill in:

| Field | What to enter |
| --- | --- |
| Host label | Any name, such as `Pangolin` |
| IP address | Your VPS's public IP or an exact enrolled private/VPC/tailnet SSH IP, without a port. Private addresses need a matching [SSH enrollment](docs/host-and-domain-setup.md#configure-mounted-references). With **This machine**, the address is filled in for you. Don't use `localhost`. |
| SSH port | `22`, unless you changed it |
| SSH username | `pabu` |
| Verified SHA256 host fingerprint | The `SHA256:...` value you just copied |
| Host role | **Source** for the VPS that runs Pangolin today. Not asked for **This machine**. |
| Pangolin folder | Leave it empty if Pangolin's `docker-compose.yml` is in `/opt/pangolin`. Otherwise enter its folder, such as `/srv/pangolin`. |

Choose **Review details**, then **Save host**. Use the actual authorized VPS address and fingerprint; the example IP and fingerprint shown below are placeholders, not valid enrollment details.

<img src="docs/screenshots/readme/03-add-vps.png" alt="The Add VPS form filled with illustrative documentation values" width="800">

### Step 4: Check prerequisites

On the VPS you just saved, choose **Check prerequisites** and select your SSH private key. The dashboard signs in, looks at what is installed and lists anything missing, with the install command for your Linux distribution (Debian, Ubuntu, Fedora, RHEL, Rocky, Alma, Alpine, Arch or openSUSE).

If Pangolin is running from a different folder than the one you saved, the check says so. Choose **Use this folder** to save the right one.

Run the commands it shows on the VPS, then choose **Check again** until everything you need is ready. The dashboard never installs packages itself, so nothing changes on your server without you. The image below shows the controls before the first check; a real check reports findings for your VPS.

<img src="docs/screenshots/readme/04-prerequisites.png" alt="Saved example VPS profiles and prerequisite check controls before running checks" width="800">

### Step 5: Turn on backups

Open **Settings → Backups & schedule**.

1. Choose your VPS as the **Backup source** and select your SSH private key.
2. Choose **Download new recovery key**. **This key is the only way to open your backups.** Save it away from both servers, such as in a password manager or on a USB stick. When asked, select the downloaded file again so the dashboard can confirm you have it.
3. Tick **I have the matching private recovery key stored safely**.
4. Tick **Schedule daily backups** and pick a time. Your browser's time zone is used unless you change it.
5. Choose **Review backup settings**, then **Verify and activate**.

<img src="docs/screenshots/readme/05-backup-settings.png" alt="Backups and schedule draft, example recovery key verified before activation" width="800">

### Step 6: Take your first backup

Open **Backups**. Choose **Review stack backup**, then **Capture and encrypt stack**. When the backup shows as sealed, choose **Download encrypted copy** and keep the file somewhere safe, away from the VPS. Sealing does not prove that a backup can be restored; verify and rehearse recovery separately. The example below was created from an isolated local SQLite recovery bundle.

<img src="docs/screenshots/readme/06-first-backup.png" alt="Backups page with one sealed backup and the download button" width="800">

From now on, backups run by themselves every day. **Overview** warns you if one is missed or fails.

## Optional extras

### Get alerts

Open **Notifications** to send alerts to an HTTPS webhook. Pick the format first: Slack, Discord, ntfy, Healthchecks or a standard webhook. The form then shows an example address and where to find yours. For the public IP, it shows the command to look it up, such as `nslookup discord.com`. Choose **Generate** for the signing key, save and activate the receiver, then send a test.

### Update Pangolin

Open **Updates** and turn on release checks to see when a new Pangolin version is out. To install it, choose **Update a VPS**, enter the current and new versions, select your SSH key and confirm. The dashboard checks the server and pulls the target image before stopping Pangolin, then verifies a private on-host safety snapshot before replacing the container. Keep an off-host encrypted backup. Expect a few minutes of downtime.

<img src="docs/screenshots/readme/07-update.png" alt="Update a VPS form with example current and target versions before confirmation" width="800">

### Move Pangolin to a new VPS

Open **VPS migration** and follow the five steps on screen. First pick how the move runs. **Automatic** copies your stack to the new server, checks that it works and then switches your Cloudflare DNS records. **Assisted** does the same up to a working new server, then shows you the records to change at any DNS provider and waits until public DNS shows the new address. **Manual** runs nothing and lists the steps to do it yourself with your backups. Servers you reach over a private network or Tailscale can move too, once their SSH enrollment names their public IPv4. Read the [migration guide](docs/managed-operations.md#live-migration) first. Native automatic and assisted moves are development features until the full two-VPS public-cutover and rollback acceptance tests pass. Do not use native moves on production before that validation; rehearse on spare servers first.

<img src="docs/screenshots/readme/08-migration.png" alt="VPS migration planning page with two example hosts selected and no DNS mappings" width="800">

## Restore a backup

You need two files: a backup you downloaded (it ends in `.age`) and your recovery key. On any Linux machine with Docker:

```sh
mkdir -m 700 restore && cd restore
# Copy your backup here as backup.age and your recovery key as recovery-key.txt
chmod 600 recovery-key.txt
docker run --rm --user "$(id -u):$(id -g)" -v "$PWD":/work -w /work \
  hhftechnology/pangolin-backup-update:latest \
  archive restore --archive backup.age --identity-file recovery-key.txt --destination restored
```

The database is now at `restored/config/db/db.sqlite`. Copy it to your VPS with the account you normally sign in to it with, the one that can use `sudo`, not `pabu`. `pabu` may run only pabu-host as root, and on a guided install it can’t write to its own home folder:

```sh
scp restored/config/db/db.sqlite YOUR_ADMIN_USER@YOUR_VPS_IP:~/db.sqlite
```

Then, **on the VPS** and signed in as that same account, stop Pangolin, keep a copy of the current database, put the restored one in place, start Pangolin again and remove the uploaded copy. If your Pangolin folder isn't `/opt/pangolin`, use yours in the first line:

```sh
cd /opt/pangolin
sudo docker compose down
sudo cp config/db/db.sqlite config/db/db.sqlite.before-restore
sudo cp ~/db.sqlite config/db/db.sqlite
sudo docker compose up -d
rm ~/db.sqlite
```

Backups taken from your VPS also hold the rest of your Pangolin folder: `docker-compose.yml`, `.env` if you have one, and the `config` folder. So if you ever rebuild the server, `restored` has everything to put back. It includes your secrets, so keep it private and delete it when you're done. Archives containing supported CrowdSec links use manifest v2; older controllers and CLI versions that do not support v2 refuse them. Restore using the matching or a newer compatible release and retain a known-compatible backup before downgrading. Link-free archives retain the v1 format.

### Rebuild the whole stack from a backup

To run `restored` as your Pangolin folder on a rebuilt server, do the restore on that server and make root its owner first. Pangolin's containers run as root, and Gerbil drops the rights that let root read files other users own, so with files owned by your user it keeps restarting with `permission denied` even while the other services look healthy. Don't loosen the file modes or give Gerbil extra capabilities instead.

```sh
sudo chown -R 0:0 restored
sudo docker run --rm --user 0:0 -v "$PWD":/work -w /work \
  hhftechnology/pangolin-backup-update:latest archive check-stack --stack restored
```

`check-stack` changes nothing. It reports ownership and permission problems and unsupported links, with actionable diagnostics. Supported stock CrowdSec links are accepted only when they satisfy the validated archive/link policy; other links are refused. See [secure transfer](docs/secure-transfer.md). When it says **Ready**, move the folder into place (it must not exist yet), start it, and check Gerbil itself, not only Docker's health column:

Only root can open the folder now, so run these steps in a root shell started from the same folder:

```sh
sudo -s
mv restored /opt/pangolin
cd /opt/pangolin
docker compose up -d
docker compose ps                                          # gerbil must say running, not restarting
docker compose logs gerbil | grep -i "permission denied"   # must print nothing
docker compose exec gerbil wg show wg0 public-key          # must match the old server
exit
```

## Keep the dashboard up to date

When a new release is out, **Overview** shows **Update available** on the **Controller version** card. The dashboard checks GitHub for new releases every few hours.

Save a copy of the dashboard's data first. The volume name starts with your folder name, so it is `pangolin-backup_controller_state` if you followed the install steps.

```sh
docker compose stop
docker run --rm -v pangolin-backup_controller_state:/data -v "$PWD":/backup alpine \
  tar czf /backup/dashboard-data-$(date +%F).tar.gz -C /data .
docker compose pull
docker compose up -d
```

Keep that `.tar.gz` file private, because it holds your saved SSH key and settings. Reinstall the helper matching the new dashboard release on each managed VPS, recheck prerequisites and verify a new backup before relying on managed operations.

To stay on one version instead of `latest`, create a file named `.env` next to `compose.yml` with a version from [Releases](https://github.com/hhftechnology/pangolin-backup-update/releases):

```sh
PABU_IMAGE=hhftechnology/pangolin-backup-update:1.0.0
```

## Settings you can change

Put these in a `.env` file next to `compose.yml`, then run `docker compose up -d` again. Most people never need them.

| Setting | Default | What it does |
| --- | --- | --- |
| `PABU_IMAGE` | `hhftechnology/pangolin-backup-update:latest` | Which version of the dashboard runs |
| `PABU_PUBLIC_ORIGIN` | `http://127.0.0.1:8088` | The exact address you type in your browser. Change it if you use another port or a private HTTPS address. Plain HTTP works only on loopback addresses; see [Open the dashboard from another computer](#open-the-dashboard-from-another-computer). An IPv6 address may be written in any case or length, such as `http://[::1]:8088` or `http://[0:0:0:0:0:0:0:1]:8088`. The standard `compose.yml` publishes the port on `127.0.0.1` only, so for an IPv6 loopback address also add `"[::1]:8088:8080"` under `ports:` |
| `PABU_TRUSTED_PROXIES` | empty | The Docker network gateway, when an HTTPS proxy on this machine forwards to the dashboard. See [Open the dashboard from another computer](#open-the-dashboard-from-another-computer) |
| `PABU_SSH_ENROLLMENTS` | empty | Exact SSH endpoint, user and pinned fingerprint enrollments for private/VPC/tailnet addresses; see [host setup](docs/host-and-domain-setup.md#configure-mounted-references) |
| `PABU_MOVE_CHECKS` | empty | Route checks for VPS migration. See the [migration guide](docs/managed-operations.md#live-migration) |
| `PABU_MOVE_MODES` | empty (all) | Which move modes the dashboard offers: `automatic`, `assisted`, `manual`, comma-separated. `manual` alone keeps native moves off. See the [migration guide](docs/managed-operations.md#move-modes) |

Every other setting, including backup schedules set from the environment, is listed in [Advanced configuration](docs/configuration.md).

To use another port, change both the `ports` line in `compose.yml` (for example `127.0.0.1:9090:8080`) and `PABU_PUBLIC_ORIGIN` (for example `http://127.0.0.1:9090`).

## Troubleshooting

| Problem | What to do |
| --- | --- |
| I lost the dashboard password | For the generated-token Compose installation, run `docker compose exec controller /pangolin-backup operator-token` again in a private interactive terminal, without `-T` or redirection. A manually configured operator secret uses its configured credential. |
| Port 8088 is already in use | Pick another port, as shown in [Settings you can change](#settings-you-can-change). |
| "Could not sign in" when checking a VPS | Check the IP, SSH port and username `pabu`, and that you chose the private key file, not the `.pub` one. Test it with `ssh -i ~/.ssh/pangolin-backup pabu@YOUR_VPS_IP`. |
| The IP address is rejected | Enter the IP address, not a name or `localhost`. If Pangolin runs on the dashboard's machine, choose **This machine** when you add it. |
| The fingerprint doesn't match | Get it again on the VPS with `ssh-keygen -lf /etc/ssh/ssh_host_ed25519_key.pub`. If it changed and you didn't rebuild the server, stop and find out why before you continue. If you rotate the VPS's host keys and the VPS has a `PABU_SSH_ENROLLMENTS` entry, update that entry and recreate the dashboard first, because the dashboard refuses a fingerprint that doesn't match it. Then save the new fingerprint in **Hosts & DNS** and turn backups on again in **Settings**. |
| The check says `docker-compose.yml` was not found | Pangolin isn't in the folder saved for that VPS. Choose **Use this folder** if the check found it, or set **Pangolin folder** on **Hosts & DNS** yourself. |
| The check says the folder uses `compose.yaml` | The dashboard manages the layout Pangolin's installer writes: `docker-compose.yml`, `config/` and an SQLite database in the same folder. It hasn't changed anything. Leave a stack in another layout as it is rather than renaming files under it. |
| The check says the stack uses named volumes or mounts outside the folder | Backups hold `docker-compose.yml`, its override, `.env` and `config/`, so back up any other data separately, including data mounted from elsewhere inside the Pangolin folder. Moves are refused until named volumes and outside mounts are gone. |
| The check says Docker Compose "can't wait for services itself" | Nothing to fix. Compose versions without `start --wait-timeout`, such as Ubuntu and Debian's own `docker-compose-v2` 2.40, are supported. The destination's copy has no containers yet, so a move creates them there with `docker compose up -d` and then checks, for up to 3 minutes, that every service is running and healthy where it has a health check. A rollback on the source starts the source's existing containers with plain `docker compose start` (never `up`, which could recreate them) and then checks, for up to 3 minutes, that the container IDs captured immediately before restarting are running and healthy. This is not yet a guarantee that the pre-stop IDs were preserved across downtime; native migration release validation remains outstanding. Docker's own plugin from [Docker's apt repository](https://docs.docker.com/engine/install/ubuntu/) (`sudo apt-get install docker-compose-plugin`) also works and uses Compose's own wait. |
| Something is missing on the VPS | Run the commands shown on **Overview** or **Hosts & DNS** on that VPS, then choose **Check again**. |
| Settings won't save | Open the dashboard at exactly the address in `PABU_PUBLIC_ORIGIN`, including the port. |
| Sign-in says the controller only accepts sign-in at `http://127.0.0.1:…` | You opened the dashboard at another address, such as the server's LAN IP. Use an SSH tunnel or HTTPS in front, as in [Open the dashboard from another computer](#open-the-dashboard-from-another-computer). |
| The controller won't start: `PABU_PUBLIC_ORIGIN must be the exact address…` | Plain HTTP is accepted only on loopback addresses. Use an `https://` address behind a TLS proxy, or keep the loopback address and use an SSH tunnel. |
| A backup failed | **Backups** and **Activity** say why (for example the VPS's host key changed, the database snapshot failed, or the Pangolin folder files could not be copied) and what to do next. Alerts for a failed backup carry the same reason code. Fix that, then prepare another manual backup from **Backups**. |

Still stuck? Ask in the [HHF community forum](https://forum.hhf.technology/) or [open an issue](https://github.com/hhftechnology/pangolin-backup-update/issues).

## Good habits

- Keep your recovery key away from both the VPS and the dashboard machine. Without it, nobody can open your backups, including you.
- Restore a backup on a spare machine now and then, so you know it works.
- Move to a new VPS on the same Pangolin version, then update separately.
- Never let two servers run the same Pangolin at the same time.
- Never open the dashboard port to the Internet. Use an SSH tunnel or a private network.

## Coming from the old backup script

This dashboard replaces the old shell script. Keep your existing schedule running until you have downloaded and restored your first dashboard backup, then remove the old one.

## Learn more

- [Managed operations](docs/managed-operations.md): backups, updates and migration in detail
- [Advanced configuration](docs/configuration.md)
- [Hosts & DNS setup](docs/host-and-domain-setup.md)
- [Reach the dashboard from your phone](docs/phone-recovery.md)
- [Architecture](docs/architecture.md) and [security policy](SECURITY.md)
- [Contributing](CONTRIBUTING.md)

## License

See [LICENSE](LICENSE).
