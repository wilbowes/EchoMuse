# Move from Docker to the app

This guide moves your EchoMuse controller, the program that manages your Echoes,
from a Docker container into the EchoMuse app in Home Assistant. You keep your
Echoes, your settings and your Home Assistant automations, and Home Assistant
sees the same devices as before.

The guide is for the person who looks after the controller. You need to be happy
using a command line, and Home Assistant OS has to run on a 64-bit machine.

> [!CAUTION]
> **Copy the whole `data` folder, including `tls`. If the `tls` folder is
> missing, none of your paired Echoes can connect, and you have to pair every
> one again by hand.** Nothing in the dashboard, the EchoMuse web page, tells
> you why, because the Echoes never get far enough to appear there. Turning off
> **Require encrypted device connections** doesn't get round it.
>
> **Read the whole page before you start,** and don't delete the original folder
> until every Echo has worked for a few days. It's your way back.

Home Assistant used to call its apps add-ons, and some versions still do.
They're the same thing.

## Before you start

1. **Check the version.** It's next to the EchoMuse name in the dashboard. The
   app has to be the same version or newer, because a controller refuses to
   start with a database from a newer version. You'll see the app's version on
   its page in step 2, before you install it. If the app is older, start your
   old controller again and wait for the app to catch up. Going up several
   versions at once is fine.
2. **Look for a controller address.** In the dashboard, go to **Settings →
   Config → 05 Advanced** and find **Controller address**.

   - If it says "none — mDNS only", there's nothing to do. Your Echoes find the
     controller by themselves.
   - If there's an address in the list, select **Add address**. The new entry
     starts with the old controller's address, so change that to your Home
     Assistant machine's address and leave the first entry alone. Then select
     **Save & push to fleet**.

   **Do this while your Echoes are still connected.** An Echo on a separate
   network may only know the old address, and once the old controller has gone,
   you can't send it the new one. Your firewall also has to let that network
   reach the Home Assistant machine on TCP ports 8767 and 8770.

3. **Find your settings.** They're in a file named `.env`, beside your compose
   file. This file doesn't move across. You'll type anything you changed into
   the app in [step 5](#5-enter-your-settings-and-start-the-app).
4. **Find your data.** It's the folder named in your compose file on the line
   that ends with `:/app/data`. With the published `docker-compose.deploy.yml`,
   that's `data`, beside the compose file. If that line doesn't give a folder's
   path, [ask for help](#if-you-get-stuck). Don't copy anything yet, because the
   controller is still using it.

The `data` folder holds these:

| Part | What it is |
|---|---|
| `echomuse.db` | Your Echoes, settings, users and history |
| `tls/` | The certificate your Echoes trust |
| `oww_models/` | Wake words you added, if any |
| `recordings/` | Saved recordings, if you turned them on |

## Move the controller

### 1. Stop the old controller

In the folder that holds your compose file, run:

```bash
docker compose -f docker-compose.deploy.yml down
```

If your compose file has another name, use that name. This removes the container
and leaves your `data` folder alone. To check that it has stopped, open the old
dashboard's address: it shouldn't load.

> [!WARNING]
> **Don't skip this, and make sure it stays stopped.** With two controllers on
> one network, your Echoes connect to whichever answers first, and the move
> looks as if it half worked. Home Assistant also won't follow an Echo to the
> new controller while the old one still answers. If something on that computer
> updates or restarts containers by itself, turn that off for EchoMuse, or the
> old controller can come back weeks later.

Your Echoes pulse slowly in orange from now until the end of step 5. That's
normal.

### 2. Install the app, start it once and stop it

1. In Home Assistant, go to **Settings → Apps → Install app**. Open the **⋮**
   menu, select **Repositories**, paste `https://github.com/wilbowes/EchoMuse`
   and select **Add**.
2. Select the app named **EchoMuse**. Check that its version is the same as your
   old controller's or newer, then install it. **EchoMuse (Early Access)** is a
   separate app with separate storage, so don't use that one.
3. Select **Start**, wait until the **Log** tab shows `Database ready`, then
   select **Stop**. This first start makes the folder that your data goes into.

Don't set any options yet, and don't open the dashboard.

### 3. Put your data on the Home Assistant machine

Copy your `data` folder into Home Assistant's `share` folder, and name the copy
`echomuse-data`. The Samba app is the easiest way, because it shows `share` as a
network folder.

**You should see** `echomuse.db` and `tls` directly inside `echomuse-data`, with
no other folder in between. Open `tls` and check that it holds `ca.key`,
`ca.pem`, `server.key` and `server.pem`. If one is missing, your account on the
old computer may not be allowed to read it, so copy the folder again as an
administrator. Copy everything else in `data` too.

> [!WARNING]
> This folder holds the keys to your Echoes, and perhaps recordings of people in
> your home. Other apps can read `share`, so you'll delete the copy at the end.

### 4. Copy your data into the app

The app's own storage isn't visible from Samba or a file editor, so this step
uses a command line on the Home Assistant machine.

1. Install the **Advanced SSH & Web Terminal** app, turn **Protection mode** off
   on its page in Home Assistant, and start it. With **Protection mode** off,
   the terminal has full control of the machine, so type only the commands
   below.
2. Open its terminal and find the EchoMuse app's folder:

   ```bash
   sudo docker run --rm -v /mnt/data/supervisor:/ha alpine sh -c 'ls -d /ha/*/data/*_controller'
   ```

   **You should see** one line, such as `/ha/apps/data/1a2b3c4d_controller`. The
   letters and numbers differ between homes, and the middle part may say
   `addons`. The first time, that line comes after a few others about
   downloading `alpine`, a tiny system that runs the command. Those lines are
   normal, even the one that says `Unable to find image`. If the line you need
   isn't there, or there's more than one, stop and [ask for
   help](#if-you-get-stuck).

3. Check that the EchoMuse app is stopped.

   **The next command replaces the app's data.** If you've already set up Echoes
   in the app itself, stop here and ask for help, because they'd be lost.

4. Copy your data. Put the line you just saw in place of
   `/ha/apps/data/1a2b3c4d_controller`:

   ```bash
   sudo docker run --rm -v /mnt/data/supervisor:/ha -e TO=/ha/apps/data/1a2b3c4d_controller alpine sh -c '
     cd "${TO:?}" && test -f /ha/share/echomuse-data/echomuse.db &&
     rm -f echomuse.db-wal echomuse.db-shm &&
     cp -a /ha/share/echomuse-data/. . && ls -l echomuse.db tls'
   ```

   **You should see** `echomuse.db`, and these **four** files under `tls`:
   `ca.key`, `ca.pem`, `server.key` and `server.pem`. If it prints nothing or an
   error, the copy didn't finish. Check the two folder names and run it again,
   which is safe, or ask for help.

> [!CAUTION]
> **If any of the four is missing, don't start the app.** The files have to
> match each other. Go back to your original `data` folder and copy it again.

### 5. Enter your settings and start the app

1. Open the app's **Configuration** tab. If you never changed anything in `.env`
   except `SERVER_IP`, leave every option as it is. Otherwise, copy across what
   you changed:

   | In `.env` | In the app |
   |---|---|
   | `SERVER_PORT` | **Device port** |
   | `SERVER_TLS_PORT` | **Encrypted device port** |
   | `MDNS_NAME` | **mDNS service name** |
   | `REQUIRE_DEVICE_TLS` | **Require encrypted device connections** |
   | `ESPHOME_PROJECT_VERSION` | **ESPHome project version** |
   | `EM_ESPHOME_PORT_BASE` | **ESPHome satellite base port** |
   | `DEBUG` | **Debug logging** |
   | `LOG_LEVELS` | **Per-area log levels** |
   | `EM_EXTRA_CA_CERT` | **Private CA certificate** |
   | `EM_TTS_WAIT_TIMEOUT` | **Reply wait (seconds)** |

   - **Controller LAN IP address and Bind address:** don't copy `SERVER_IP` or
     `SERVER_HOST`, because they belong to the old computer. Leave both options
     as they are, and the app finds its own address. Set **Controller LAN IP
     address** only if the Home Assistant machine has more than one network
     connection.
   - **The two device ports:** if you changed them, use the same numbers here.
   - **Private CA certificate:** the file goes in Home Assistant's `ssl` folder.
     [Home Assistant behind a private certificate
     authority](configuration.md#home-assistant-behind-a-private-certificate-authority)
     has the steps.
   - `DB_PATH` and `API_PORT` are fixed in the app, and the `OIDC_` lines aren't
     needed, because Home Assistant signs you in.

2. On the **Info** tab, turn on **Start on boot** and **Show in sidebar**, then
   select **Start**.
3. Open the **Log** tab.

   **You should see** `Opening database: /data/echomuse.db`, then your Echoes
   connecting. If the app is newer than your container was, you also see
   `Running … migration(s)`. That's a normal upgrade, and the controller makes a
   backup of the database first.

### 6. Open the dashboard yourself, first

**The first person to open EchoMuse from Home Assistant becomes its admin,** and
everyone after that can look but not change anything. Your old EchoMuse account
doesn't count, because Home Assistant signs you in now. So open the dashboard
before you tell anyone that it's there.

If someone else got there first, ask them to make you an admin under **Settings
→ Users**.

### 7. Check your Echoes

You don't need to touch the Echoes. They find the controller by themselves
within a few minutes.

1. In the dashboard, open each Echo's card and look at its **Status** tab.

   **You should see** these three rows:

   - **Status** is **Online**.
   - **Link** is **wss (TLS)**.
   - **Voice assistant** is **HA connected**.

   Your devices and automations in Home Assistant are the same ones as before.

2. Ask each Echo something.
3. When they all work, turn **Protection mode** back on, and delete
   `echomuse-data` from the `share` folder.

**If an Echo waits under Pending Approval,** don't approve it. The app doesn't
have your database, and approving the Echo would set it up from scratch. Stop
the app and do step 4 again.

**If no Echo appears, or one shows orange lights taking turns,** the `tls`
folder probably didn't come across. Stop the app, check for the four files and
do step 4 again. If you've lost the original `tls` folder, each Echo needs
[pairing again](device-card.md#pairing).

**If an Echo is online but says Waiting for HA,** check that the old controller
is stopped, then restart Home Assistant. Don't delete the Echo's entry in Home
Assistant, because your automations use it. If it still waits after a few
minutes, [ask for help](#if-you-get-stuck).

## Go back to Docker

Your original `data` folder hasn't changed, so you can go back to it. You can do
this at any point, including if you get stuck halfway.

1. Stop the app, and turn off **Start on boot**.
2. In the folder with your compose file, run
   `docker compose -f docker-compose.deploy.yml up -d`.
3. Turn **Protection mode** back on for the terminal app, and delete
   `echomuse-data` from the `share` folder.

Anything that changed in the app is lost, including new Echoes, settings and
history. An Echo that you paired since the move needs pairing again. So if
you're going to go back, do it within a day or so.

## If you get stuck

Ask on our [Discord](https://discord.gg/Bb5GfuV7Sa) or open a [GitHub
issue](https://github.com/wilbowes/EchoMuse/issues), and say which step you're
on. If the dashboard opens, attach a [support bundle](support-bundle.md). Never
post anything from the `data` folder, because it holds the keys to your Echoes.

## Where next

- [Every setting](configuration.md): what each option and setting does.
- [Fixing common problems](fixing-problems.md): if an Echo doesn't behave after
  the move.
