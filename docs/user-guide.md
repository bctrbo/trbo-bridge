# trbo-bridge user guide

trbo-bridge links an AllStarLink 3 node to **one DMR talkgroup**. People on your analog repeater or simplex node talk
to the talkgroup, and the talkgroup's traffic comes out on your radio.

```
your radio ⇄ ASL3 node ⇄ trbo-bridge (Analog_Bridge, md380-emu, MMDVM_Bridge) ⇄ DMR server (HBP)
```

It runs on the same computer as your ASL3 node. You manage it from a page inside asl-web-ui, or from the command line.

- [What you need](#what-you-need)
- [Register the bridge with your DMR network](#register-the-bridge-with-your-dmr-network)
- [Install](#install)
- [The web page](#the-web-page)
- [The command line](#the-command-line)
- [Troubleshooting](#troubleshooting)
- [What trbo-bridge changes on your node](#what-trbo-bridge-changes-on-your-node)
- [Uninstall](#uninstall)

## What you need

- **An ASL3 node on Debian 13 (trixie) or newer**, with **asl-web-ui**. The standard ASL3 install
  (`sudo apt install asl3 asl-web-ui`) and the ASL3 appliance images include it. If yours lacks it:
  `sudo apt install asl-web-ui`. Debian 12 (bookworm) is not supported, because asl-web-ui is only published for
  Debian 13. ASL documents how to upgrade a node.
- **A working radio node.** Your repeater or simplex node must already work on its own. trbo-bridge links to it
  and **never changes its settings**.
- **Calibrated audio levels on that node.** Set its transmit and receive levels, and the settings that go with
  them, in `simpleusb.conf` or `usbradio.conf` before you install. Those settings include pre- and de-emphasis,
  CTCSS and carrier detection, which have to match the radio's audio connection. ASL's tune menus
  (`simpleusb-tune-menu`, `radio-tune-menu`) do this. The bridge's audio defaults assume a calibrated node. On an
  uncalibrated node, adjusting the bridge only covers up the problem.
- **A 64-bit system:** a PC (amd64) or a Raspberry Pi 3B+ or newer on 64-bit Raspberry Pi OS (arm64), such as the
  ASL3 Pi appliance. Give a Pi a proper power supply: an under-powered Pi slows down or resets.
- **Internet access during install.** trbo-bridge downloads the DVSwitch programs and the md380-emu vocoder, pinned to
  exact versions and checked against known hashes.
- **The bridge's registration** with your DMR network (next section).

## Register the bridge with your DMR network

The bridge connects to the DMR server like a hotspot or repeater. Register it first. You will need:

| Detail | Example | Notes |
|---|---|---|
| Radio ID | 13027998 | Your bridge's ID, as on radioid.net. Analog calls show it as their source. |
| Server address | ng1.bctrbo.net | The HBP/MMDVM master. |
| Server UDP port | 56001 | |
| Password | (from the network) | Entered once, hidden, during install. |
| Talkgroup | 8772 | The one talkgroup the bridge carries. Register the bridge on **TS2**: it always uses TS2, and nothing passes on TS1. |
| Colour code | 1 | |

> **Lock the bridge to its talkgroup on the server.** The bridge passes on everything the server sends it on its
> slot. If the server sends other talkgroups, your radio will transmit them. Ask your network to restrict the bridge
> to its one talkgroup and slot. On BC-TRBO, adding it in Trestle as an analog bridge does this.

## Install

1. In a terminal on the node (SSH is fine), download the program for your node's architecture from the
   [latest release](https://github.com/bctrbo/trbo-bridge/releases/latest) and check it:

   ```
   arch=$(dpkg --print-architecture)   # amd64 or arm64
   base=https://github.com/bctrbo/trbo-bridge/releases/latest/download
   curl -fsSLO $base/trbo-bridge-linux-$arch -O $base/SHA256SUMS
   sha256sum --ignore-missing -c SHA256SUMS
   chmod +x trbo-bridge-linux-$arch
   ```

   `sha256sum` must say `OK`. A 32-bit (armhf) system is not supported.

2. Run the installer:

   ```
   sudo ./trbo-bridge-linux-$arch install
   ```

   It installs itself as `/usr/local/sbin/trbo-bridge`, so from then on the command is `sudo trbo-bridge`, and you
   can delete the downloaded file.

   The first time, it asks for the settings one at a time, checking each answer as you go. Press Enter to accept a
   value in [brackets].
   - **Callsign**, **Radio ID**, **Location** and **Description**.
   - **Source ID for analog calls**: asked only if your radio ID is longer than a DMR ID (a 9-digit ID with SSID).
   - **DMR server address** and **UDP port**.
   - **Talkgroup**, **Colour code**, and **Hang time on the DMR side** (default 2500 ms).
   - **Your ASL radio node**: the node of your repeater or simplex radio. It must exist on this server.
   - **Private node number for the bridge**: a free node number, suggested for you (1998 by default).
   - **Server password**: typed twice, never shown.

   It shows a summary and asks before saving.

3. The installer then does the rest:
   - It checks the system.
   - It downloads and checks the DVSwitch programs.
   - It writes the bridge's configuration.
   - It adds the bridge node to Asterisk and **restarts Asterisk once**: your node is off the air for a few seconds.
   - It starts the bridge and checks that it logged in to the server and linked to your node.

   A normal run ends with a box that gives the web page's address on your network, and what to do next:

   ```
     verify         checked  md380-emu listening; logged in to ng1.bctrbo.net; node 1998 linked to 1999

   ╭──────────────────────────────────────────────────────────────────────────╮
   │  ✔ trbo-bridge is installed and running                                  │
   │    Bridge node 1998 ⇄ radio node 1999                                    │
   │    TG 8772, slot 2 on ng1.bctrbo.net                                     │
   │                                                                          │
   │  Web page                                                                │
   │    https://192.168.0.105/asl-web-ui/trbo-bridge/                         │
   │    https://mynode.local/asl-web-ui/trbo-bridge/                          │
   │    Log in to asl-web-ui first, with your asl-web-ui account.             │
   │  …                                                                       │
   ╰──────────────────────────────────────────────────────────────────────────╯
   ```

   If the box says to check the warnings, the warnings above it say what is wrong; `sudo trbo-bridge doctor`
   checks everything again.

Running `sudo trbo-bridge install` again is safe: it only redoes what is missing or changed. Your settings are kept
in `/etc/trbo-bridge/bridge.yaml`.

**After an install, key up and listen.** The installer warns you if your radio node shows a signal on its input
right now. If the radio node's COS is stuck or floating (radio off, COR not wired), the bridge sends that to the
talkgroup.

## The web page

Open **`https://<your node>/asl-web-ui/trbo-bridge/`**. The page uses **asl-web-ui's login**: log in to asl-web-ui
first, with an account in the `asl-web-ui` group, then open the page. If you aren't logged in, or log out, the page
hides everything and asks you to log in:

![Signed out](images/signed-out.png)

The page stops refreshing after 10 minutes without mouse or keyboard activity, so an open tab doesn't keep your
asl-web-ui login alive. Click **Resume** to carry on.

### Status

![Status tab](images/status.png)

- **DMR server**: whether the bridge is logged in to the server, and since when.
- **AllStarLink**: whether the bridge node is linked to your radio node, and whether the radio is receiving right
  now.
- **Running**: the talkgroup, slot and audio levels the bridge is using right now. If you changed audio live and
  haven't saved, it lists the differences with a **Keep these (save)** button.
- **Last calls**: the last transmission each way, with time, source ID, talkgroup, length and packet loss.
- **Services**: the five parts of the bridge, each with a green dot when running.
- **Patch**:
  - **Mute** the bridge in one direction or both. Mute is temporary: a restart clears it.
  - **Disconnect** or **Connect** the link to your radio node.

### Talkgroup & audio

![Talkgroup and audio tab](images/audio.png)

Changes here take effect **immediately**, without a restart, so you can adjust while someone is talking.
- **Talkgroup**:
  - **Send now**: switch the talkgroup until the next restart.
  - **Send and save**: keep it.
- **Analog → DMR**: level of your users' audio as heard on DMR.
- **DMR → analog**: level of DMR audio on your radio.
- The defaults are 1.40 to DMR (set by ear on BC-TRBO) and 1.60 to analog. 1.60 was measured on a calibrated node:
  it brings DMR speech peaks to about 3 kHz deviation without driving the radio's limiter. Different DMR radios
  arrive several dB apart, so a quiet talker usually needs their own radio's mic gain raised, not this one.
- **Save audio** keeps the current levels; **Back to saved** returns to the saved ones. Unsaved changes are lost when
  the bridge restarts.

### Settings

![Settings tab](images/settings.png)

Identity, DMR server, password, colour code and timing, and AllStarLink nodes. **Save and apply** restarts the parts of the
bridge that the change affects, which drops any call in progress. Changing a node number also restarts Asterisk. The
server password is never shown: enter a new one twice to replace it.

### Logs & checks

![Logs and checks tab](images/logs.png)

- **Checks**:
  - Runs every health check: configuration, password file, programs, services, firewall, vocoder, server login, ASL
    link, the web page, and the clock.
  - Anything wrong shows a suggested fix.
  - It also warns if the server sent a talkgroup or slot other than the bridge's.
- **Download bridge.yaml**: a backup of your settings. It does not contain the password.
- **Logs**: recent lines from MMDVM_Bridge (the server link), Analog_Bridge, the md380-emu vocoder, and Asterisk's
  lines about the two nodes. The password is removed from anything shown.

## The command line

Run these on the node. Most need `sudo`.

| Command | Does |
|---|---|
| `trbo-bridge status` | The same picture as the Status tab. |
| `sudo trbo-bridge doctor` | Every check, with suggested fixes. Exits 2 if anything failed. |
| `sudo trbo-bridge logs [mmdvm\|analog\|emulator\|asterisk] -n 50` | Recent log lines. |
| `sudo trbo-bridge configure` | Asks the install questions again, with your current values as defaults, and applies the changes. |
| `trbo-bridge get talkgroup.tg` | Read one setting (no key: all of them). |
| `sudo trbo-bridge set audio.to_analog.gain=2.5 --live` | Change audio or talkgroup on the running bridge, not saved. |
| `sudo trbo-bridge set audio.to_analog.gain=2.5 --live --save` | The same, and saved, without a restart. |
| `sudo trbo-bridge set talkgroup.tg=8772` then `sudo trbo-bridge apply` | Change any setting, then apply it, restarting what is affected. |
| `trbo-bridge mute off\|usrp\|tlv\|both` | Mute live: `usrp` mutes DMR → analog, `tlv` mutes analog → DMR. |
| `sudo trbo-bridge uninstall` | Remove the bridge (see below). |

Every command takes `--json` for scripts.

## Troubleshooting

Start with **Logs & checks → Run checks** (or `sudo trbo-bridge doctor`). Common problems:

| You see | What it means | What to do |
|---|---|---|
| Server: **Rejected** | The server refused the login. | Check the radio ID and password registered with the network. Replace the password under Settings. |
| Server: **No reply** | Nothing came back from the server for about 2 minutes. | Check the server address and port, and that outgoing UDP is not blocked. |
| Server: **No reply yet** | The bridge just restarted. | Wait 30 seconds. |
| AllStarLink: **Not linked** | The bridge node isn't linked to the radio node. | **Connect** on the Status tab. |
| Radio **receiving** while nobody talks | COS is stuck or floating on the radio node. | Fix it in that node's own settings (`simpleusb.conf`); trbo-bridge never changes them. |
| Logged in and linked, but no audio either way | The network has the bridge on TS1. | Set it to TS2 on the server. Radios can still use the talkgroup on TS1 where the server moves calls between slots, as BC-TRBO does. |
| Check: **config**: `talkgroup.slot must be 2` | An older version allowed TS1, which never worked. | `sudo trbo-bridge set talkgroup.slot=2`, `sudo trbo-bridge apply`, and TS2 on the server. |
| Check: **talkgroup lock** warning | The server sent a talkgroup or slot other than the bridge's, and your radio transmitted it. | Ask your network to lock the bridge to its talkgroup. |
| Page: **Log in to asl-web-ui first** | You aren't logged in to asl-web-ui, or your account isn't in the `asl-web-ui` group. | Log in to asl-web-ui, then reload. |
| Page: **Cannot check your asl-web-ui login** | asl-web-ui isn't answering, or an upgrade changed it. The page refuses everyone until this is fixed. | `systemctl status asl-web-ui`; then check for a trbo-bridge update. |
| Check: **clock not NTP-synchronised** | The node's clock isn't synchronised. | Point `systemd-timesyncd` at a working server (for example `pool.ntp.org`). |

## What trbo-bridge changes on your node

Everything is recorded in `/etc/trbo-bridge/state.json`, and uninstall reverses exactly that.

- **Its own files**:
  - `/opt/Analog_Bridge`, `/opt/MMDVM_Bridge` and `/opt/md380-emu`: programs and configuration.
  - `/usr/local/sbin/trbo-bridge`: this program.
  - Five `trbo-*` systemd services.
  - An nftables table, `inet trbo_bridge`, that keeps the bridge's internal ports off the network.
- **ASL**:
  - The bridge node goes in `/etc/asterisk/custom/rpt/trbo-bridge.conf`.
  - The only edit to an ASL file is one marked line in `/etc/asterisk/modules.conf` that loads `chan_usrp`. The
    original is backed up and restored on uninstall.
  - Your radio node's settings are never touched.
- **Apache**: one file of its own, `/etc/apache2/conf-available/trbo-bridge.conf`, enabled with `a2enconf`.
  asl-web-ui's files are not changed.
- **Settings**: `/etc/trbo-bridge/bridge.yaml`. The **server password** is kept only in
  `/etc/trbo-bridge/server.secret` and the MMDVM_Bridge configuration, both readable by root only. It never appears
  in `bridge.yaml`, logs, the web page or `--json` output.

## Uninstall

```
sudo trbo-bridge uninstall
```

This stops and removes the bridge, restores `modules.conf` exactly, removes the web page from Apache, and restarts
Asterisk without the bridge node. It keeps `bridge.yaml`, the password file and backups in `/etc/trbo-bridge`, so a
later `install` needs no questions. To remove those as well: `sudo trbo-bridge uninstall --purge`.
