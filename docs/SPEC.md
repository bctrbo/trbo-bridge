# trbo-bridge — Analog-to-DMR bridge node

**Status:** spec for build, v1.1. Updated after M0 on the i5; see `docs/M0-findings.md`
**Date:** 2026-12-13
**Owner:** Geoff VE7KA
**Working name:** `trbo-bridge` (placeholder; rename before the first public release if it should be network-neutral)

---

## 1. What this is

A single Go binary, published on GitHub, that turns a **standard ASL3 install** into an
analog-to-DMR bridge node. It installs, configures, manages, and checks the bridge. A web page inside
ASL's own `asl-web-ui` gives trustees a UI over the same binary (§8).

First production use: WARA's 6 m FM repeater patched to one DMR talkgroup on BC-TRBO, on an
**Intel i5 Dell micro PC (amd64) running a vanilla ASL3 Debian install**. That box is the live test,
evaluation and build machine for M0 to M4. Raspberry Pi (arm64) validation comes later (M2b).

```
6m repeater ─ URIx/RIM ─ ASL3 (simpleusb radio node)
                              │ permanent link
                         ASL3 private node (USRP channel)
                              │ USRP, 127.0.0.1
                         Analog_Bridge ── md380-emu (UDP 127.0.0.1:2470, AMBE+2 vocoder)
                              │ TLV, 127.0.0.1
                         MMDVM_Bridge ──HBP──► MMDVM/HBP server (BC-TRBO: hblink3 MASTER, own port)
```

Everything except the HBP link to the server runs on loopback on one box.

### Out of scope for v1

- Installing ASL3 itself. The target is an existing ASL3 install.
- Hardware AMBE dongles as the main path. Detect one and offer it; do not develop against it.
- More than one talkgroup or Analog_Bridge instance per box. Leave room for it in the config schema.
- Any change to bctrbo-core or its md380emu. This project does not touch them.
- Trestle integration. The JSON CLI is the future agent surface; nothing else.

---

## 2. Platform

| | Supported |
|---|---|
| OS | ASL3 on **Debian 13 Trixie or newer**, with asl-web-ui (§8) |
| Arch | amd64 (first production target: i5 Dell micro PC), arm64 (Pi 4/5) |
| Refuse | armhf, i386, anything without ASL3 installed |

**Debian 13 or newer only (decided 2026-12-13).** ASL supports Bookworm and Trixie in parallel until
Debian 14 (expected Q3 2027). But asl-web-ui, which the web page needs, and the `asl3-appliance`
packages are only published for trixie. The ASL repo checked on 2026-12-13 has only `asl3` for
bookworm. Preflight refuses anything but `ID=debian` with `VERSION_ID` ≥ 13, and points bookworm
trustees to ASL's Debian upgrade guide. M2b must confirm that the Pi appliance image reports `ID=debian`.

---

## 3. Components and where they come from

**Rule: never redistribute third-party binaries.** Fetch them at install time from their publisher,
pinned and hash-checked. Our repo and releases hold only our own code and templates.

### 3.1 Analog_Bridge and MMDVM_Bridge — DVSwitch GitHub mirrors

DVSwitch publishes the contents of its `.deb` packages as plain GitHub repos, laid out in the paths
where the files land on disk (`/opt`, `/etc`, `/lib/systemd`). The binaries are named with an arch
suffix (`.amd64`, `.arm64`, `.armhf`; the `.i386` files are placeholders).

Pinned at the `bookworm` branch HEAD as of 2026-12-13:

| Repo | Commit |
|---|---|
| `DVSwitch/Analog_Bridge` | `dbc4c58f56a70b2da43861efd2393fa415e38c53` |
| `DVSwitch/MMDVM_Bridge` | `285e51e98dca637eab296a8fe00879e39381f678` |

| File | sha256 |
|---|---|
| `opt/Analog_Bridge/Analog_Bridge.arm64` | `6470bcd333f39017563ce17e64b1dc8174405d15f5300c7cff806ef908eadfae` |
| `opt/Analog_Bridge/Analog_Bridge.amd64` | `f632733ed688b43e5f5c14c4371af1fa622cde836960e431d76e9d872c576fc9` |
| `opt/MMDVM_Bridge/MMDVM_Bridge.arm64` | `b45741293a45880dccb7e960304b99a7ccbad176b30960c96be2c467a38ac9f3` |
| `opt/MMDVM_Bridge/MMDVM_Bridge.amd64` | `afc4c7f30ac3376afb195b71facfab102fcda5c7b3d0b5e03e42cfad69e7b380` |

`RemoteCommand` is not fetched (removed 2026-12-13). trbo-bridge talks to the bridges itself, and
upstream's `RemoteCommand.arm64` is a 32-bit armhf binary that cannot run on an arm64 system. An install
that already has it gives it back on its next run.

Fetch as `https://raw.githubusercontent.com/DVSwitch/<repo>/<commit>/<path>`. Install to
`/opt/Analog_Bridge/Analog_Bridge` and `/opt/MMDVM_Bridge/MMDVM_Bridge`, the paths their configs
already assume.

**Dependencies (checked with readelf):**
- Analog_Bridge: libc, libm, libstdc++, libgcc_s, pthread, `libsndfile.so.1`, `libasound.so.2`.
  Newest glibc symbol: 2.27 (arm64).
- MMDVM_Bridge: libc, libm, libstdc++, libgcc_s, pthread. Newest glibc symbol: 2.17.

Both should run unchanged on Trixie (glibc 2.41). Install the libraries by name: `libsndfile1` and
`libasound2t64`. Trixie renamed the ALSA package (it was `libasound2`); the soname is unchanged. That rename is probably why DVSwitch's Bookworm
`.deb` won't install on Trixie, and it's the reason we skip the `.deb` for these two.

Use the template INIs at the same pinned commits as the starting point for our templates:
`opt/Analog_Bridge/Analog_Bridge.ini`, `opt/Analog_Bridge/dvsm.macro`,
`opt/MMDVM_Bridge/MMDVM_Bridge.ini`, `opt/MMDVM_Bridge/DVSwitch.ini`.

### 3.2 md380-emu — DVSwitch apt pool

This is the software AMBE+2 vocoder Analog_Bridge already supports (`useEmulator = true`,
`emulatorAddress = 127.0.0.1:2470`). There is **no public GitHub mirror** of it. The source is
DVSwitch's apt repo (part of the `dvswitch` metapackage).

- Fetch the pinned `.deb` directly from the pool, check its sha256, unpack it with `dpkg-deb -x`. Do
  not install it through apt.
- **M0 result (amd64):** DVSwitch's trixie dist is empty, so fetch from the **bookworm** pool:
  `http://dvswitch.org/DVSwitch_Repository/pool/hamradio/m/md380-emu/md380-emu_20240812-20_amd64.deb`,
  sha256 `b46f3080799de924f6b5d3871fd917c425509e209e53a4098bc40c15d01f0259`. The deb holds a static
  ARM `md380-emu` **and its own static x86-64 `qemu-arm-static`**, so no system qemu, binfmt or multiarch is
  needed. The declared `Depends: qemu-user-static` is unused; we unpack, not install. Server mode:
  `/opt/md380-emu/qemu-arm-static /opt/md380-emu/md380-emu -S 2470`. CPU about 9 % of one i5 core while
  encoding. Proven in production elsewhere on BC-TRBO.
- arm64 deb (`md380-emu_20240812-21_arm64.deb`, sha256 `3a3448cb…b064f`), inspected 2026-12-13. It holds the same
  `md380-emu` as amd64 (32-bit ARM, static) and its own static aarch64 `qemu-arm-static` (`eee747f8…`), so the unit
  is the same. Running it on a Pi is still to verify (M2b).

### 3.3 AMBE dongle (optional)

Detect a ThumbDV/DV3000 (FTDI serial on `/dev/ttyUSB*`) during preflight. If one is found, offer it.
Default stays md380-emu. Config: `[DV3000] address = /dev/ttyUSB0`, `baud = 460800`, `serial = true`.

---

## 4. Configuration model

**One source of truth: `/etc/trbo-bridge/bridge.yaml`.** The installer, the CLI and the web
plugin all edit it. Rendered files are never edited by hand and never parsed back.

```yaml
schema: 1
identity:
  callsign: VE7XXX
  radio_id: 13027998         # the ID registered on radioid.net and with the server (Trestle "Radio ID"):
                             # MMDVM_Bridge [General] Id AND the source of analog calls (gatewayDmrId)
  # source_id: 3027000       # optional: only when radio_id is a 9-digit ID+SSID (source IDs are 24-bit)
                             # Analog_Bridge repeaterID is derived (radio_id+1): it never reaches the network
                             # (HBP carries MMDVM_Bridge's Id; Call Watch shows 13027998) but must differ
                             # from gatewayDmrId or Analog_Bridge exits 254
  location: "Mt Example, BC"
  description: "WARA 6m bridge"
server:                       # MMDVM_Bridge [DMR Network]
  address: core.bctrbo.net
  port: 55xxx
  password_file: /etc/trbo-bridge/server.secret   # mode 0600; never in the YAML, never displayed
  local_port: 62032
  jitter: 360
talkgroup:
  tg: 3027xxx                # Analog_Bridge txTg
  slot: 2                    # always 2 (2026-12-30): with Duplex=0 MMDVM_Bridge drops TS1; not asked, 1 is refused
  color_code: 1
  min_tx_ms: 2500            # Analog_Bridge minTxTimeMS (hang)
audio:
  to_dmr:  { mode: AUDIO_USE_GAIN, gain: 1.4 }       # tlvAudio / tlvGain. AUDIO_UNITY ignores gain
  to_analog: { mode: AUDIO_USE_GAIN, gain: 1.6, agc: [-20, 10, 100] }  # usrpAudio / usrpGain / usrpAGC
                             # defaults: to_dmr by ear in M0 (DVSwitch's UNITY was barely audible); to_analog
                             # measured for a radio node calibrated to ASL's 3 kHz test tone (M0 findings)
asl:
  radio_node: 6xxxxx
  private_node: 1998         # must not already exist in rpt.conf; 1999 is ASL's default node
vocoder:
  type: emulator             # emulator | dv3000
  dv3000: { device: /dev/ttyUSB0, baud: 460800 }
```

### Rendered files (installer owns them; each starts with a "managed by trbo-bridge" header)

| File | Notes |
|---|---|
| `/opt/Analog_Bridge/Analog_Bridge.ini` | from the pinned template |
| `/opt/MMDVM_Bridge/MMDVM_Bridge.ini` | `[DMR] Enable=1`, `[DMR Network] Enable=1`, every other mode off |
| `/opt/MMDVM_Bridge/DVSwitch.ini` | the TLV ports must match Analog_Bridge `[AMBE_AUDIO]` (31100/31103) |
| `/etc/asterisk/custom/rpt/trbo-bridge.conf` | `[nodes](+)` entry; own functions stanza (`811`/`813`, no prefix clashes); private node with `rxchannel = USRP/127.0.0.1:34001:32001` (Asterisk binds the **second** port); `startup_macro = *813<radio>`; telemetry, IDs and tails off. Working example in M0-findings §4 |
| systemd units | §6 |

### ASL3's own files

**Never rewrite them.** ASL3's `rpt.conf` already ends with `#tryinclude "custom/rpt/*.conf"`, so it
needs **no** edit: our node lives in `custom/rpt/trbo-bridge.conf`. The one edit is in **`modules.conf`**,
which has no custom include and ships `noload = chan_usrp.so`. Change that one line to a marked
`load = chan_usrp.so ; trbo-bridge …`, back up the original first, and restore only that line on
uninstall. After either change Asterisk needs a full restart; `module reload app_rpt.so` doesn't bring up
a new node.

Never touch the radio node's `simpleusb.conf` settings: they belong to the trustee and asl-menu.

### Identity: decided 2026-12-13

The bridge shows up on the network as itself: its radioid.net-registered ID is both the repeater and the
caller for analog traffic (there is no way to know who is talking on the analog side). BC-TRBO may label
these calls "analog bridge" in Call Watch for the new repeater type.

### Talkgroup: decided 2026-12-13

`talkgroup.tg`/`slot` is the **real network talkgroup**, with no local talkgroup and no rewrite on the
server. Each side has its own job:
- **Analog → DMR:** Analog_Bridge `txTg`/`txTs` set the destination of every call.
- **DMR → analog:** the server decides. On BC-TRBO the trustee (or admin) adds the bridge as a "repeater"
  in **Trestle**, restricted to the same talkgroup and slot, so hblink3 only accepts and sends that one.
- Both must match. trbo-bridge can't read the server side; `doctor` checks the inbound talkgroup and slot
  after a test call.
- MMDVM_Bridge enables only TS2 (`Slot1=0`, `Slot2=1`); `DVSwitch.ini` keeps `exportTG = 0`.
- First test: **TG 8772, TS 2**.
- **M0 result:** BC-TRBO's current "MMDVM" repeater type does **not** restrict what the master sends:
  TG 103027 TS2 reached the radio. The DVSwitch binaries can't lock it either: `DVSwitch.ini exportTG`
  **rewrites** every inbound call to that talkgroup (which hides the leak), and MMDVM_Bridge
  `Slot2TGWhiteList` doesn't filter network traffic. Keep `exportTG = 0`.
- **Decision (2026-12-13): the lock is server-side only.** trbo-bridge does not filter talkgroups. On
  BC-TRBO a new Trestle repeater type, "MMDVM-analog-bridge" (alongside IPSC and MMDVM), will limit the peer
  to one TG and slot; that's BC-TRBO work outside this project. The README must tell trustees on other
  networks that the bridge relays every talkgroup the server sends on its slot.

### Fixed, not user-editable

All loopback ports between ASL, Analog_Bridge, MMDVM_Bridge and md380-emu; `ambeMode = DMR`;
`exportMetadata`. The installer sets them; exposing them only creates ways to break the bridge.

### Also to handle

`Include = dvsm.macro` in Analog_Bridge.ini (ship the file or drop the include); `subscriberFile`
(`/var/lib/dvswitch/subscriber_ids.csv`); `[DMR Id Lookup] File` (`/var/lib/mmdvm/DMRIds.dat`);
log paths (`/var/log/dvswitch`, `/var/log/mmdvm`). Create the directories, and decide in M0 whether
empty lookup files are enough.

---

## 5. CLI

One binary: installer, CLI, and back end for the web page. Every command takes `--json` for
machine-readable output, which the web page uses.

| Command | Does |
|---|---|
| `install [--config bridge.yaml]` | the whole install, interactively or from a config file. Resumable and safe to rerun |
| `configure` | change settings interactively, then render and apply |
| `get <key>` / `set <key>=<value> [--live] [--save]` | read or change one setting. `--live` sends it to the running Analog_Bridge |
| `apply` | render from bridge.yaml, then restart only the services whose rendered files changed |
| `status` | health of services, server login state, last calls each way, vocoder |
| `doctor` | preflight and verify checks, with suggested fixes |
| `logs [service]` | recent lines from each service |
| `uninstall` | restore backups, remove our units, files and include lines |
| `version` | our version, plus the pinned DVSwitch commits and md380-emu version |

### Install steps

Each step is a `Check()` / `Apply()` pair, so a half-finished install resumes cleanly.

1. **Preflight.** Checks:
   - ASL3 installed; Debian release
   - arch (refuse anything that isn't arm64 or amd64)
   - NTP synced
   - a CM1xx/URIx sound card (`asl-find-sound`)
   - any dongle
   - ability to reach GitHub and the DVSwitch pool
   - chosen private node number not already defined
   - **radio node, read-only.** Each trustee sets up their own analog node (repeater or simplex, COS and
     CTCSS wiring, levels) with asl-menu. The installer never changes it; it only checks and warns:
     the node exists and has a sound card assigned; COS is idle (`rpt stats` "Signal on input: NO"), because a
     stuck or floating COS keys the DMR side, and on duplex 2 the transmitter too; report its `duplex`
     and `carrierfrom`/`ctcssfrom` so `doctor` can show them
2. **Collect settings.** Prompt, or read `--config`. For the server:
   - address: check that it resolves
   - port
   - password: hidden input, written to `server.secret` with mode 0600
   - local port and jitter, with defaults
3. **Libraries.** `apt install` by name: `libsndfile1`, `libasound2t64`. md380-emu
   needs nothing (it bundles a static qemu).
4. **Fetch.** DVSwitch binaries and the md380-emu `.deb`, each checked against the pinned manifest.
5. **Render** all files from §4, backing up anything that already exists. Make the `modules.conf` edit.
5a. **Firewall.** Every DVSwitch process and md380-emu binds 0.0.0.0 and has no bind option. Add an
   nftables table (`inet trbo_bridge`) that drops non-loopback UDP to 2470, 31100, 31103, 32001 and 34001.
   Leave 62032 open; it carries the HBP replies.
6. **Units.** Install, enable, start (§6).
7. **Verify.**
   - md380-emu is listening on UDP 2470
   - MMDVM_Bridge logged in to the server: watch its log for up to 30 s for the login-OK or rejected
     lines (still to capture against a real master). The "no reply" line
     (`DMR, Connection to the master has timed out`) only appears after about 2 min, so on a timeout
     report "no reply yet" and leave the rest to `status`.
   - `asterisk -rx "rpt nodes <radio>"` shows the private node linked
8. **Summary.** What was installed, and the web page address (`https://<host>/asl-web-ui/trbo-bridge/`).

State goes in `/etc/trbo-bridge/`: bridge.yaml, server.secret, `state.json` (installed versions and
rendered-file hashes), and `backup/`.

---

## 6. systemd units

Write our own. Don't copy DVSwitch's:
- Theirs depend on `netcheck.service` from `dvswitch_base` (plus its cron jobs and startup
  scripts). We don't want that package.
- `mmdvm_bridge.service` sets `Restart=always` and then `Restart=on-abort`. The second setting wins,
  so it doesn't restart after a normal crash or failed exit.

| Unit | Key points |
|---|---|
| `trbo-md380emu.service` | `ExecStart=/opt/md380-emu/qemu-arm-static /opt/md380-emu/md380-emu -S 2470`, `WorkingDirectory=/opt/md380-emu`, `Restart=always`, `RestartSec=3` |
| `trbo-mmdvm-bridge.service` | `After=network-online.target`, `Wants=network-online.target`, `WorkingDirectory=/opt/MMDVM_Bridge`, `Restart=always`, `RestartSec=3` |
| `trbo-analog-bridge.service` | `After=` and `Requires=` the two above. `Environment=AnalogBridgeLogDir=/var/log/dvswitch`. `Restart=on-failure`. `RestartPreventExitStatus=252 253 254` |

Analog_Bridge exit codes (from DVSwitch's unit), for `doctor`:
- **254:** `repeaterID` equals `gatewayDmrId` (`Repeater ID (X) can not be the same as subscriber ID
  (X)`). Usually the 7-digit ID typed into both fields. Validation must catch it before render.
- **253:** INI parse error. Nothing useful is logged, so `doctor` explains it
- **252:** DV3000 not found, no fallback

Asterisk needs no new unit. The include brings in the private node.

---

## 7. Changing settings on a running bridge

**Analog_Bridge remote control** (the method `dvswitch.sh` uses):
- Send a UDP datagram to Analog_Bridge's TLV `rxPort` (31100) on 127.0.0.1 containing
  `0x05`, `len(cmd)`, `cmd`, where `cmd` is ASCII such as `usrpGain=1.2`.
- Verified in M0: `tlvAudio=`, `tlvGain=`, `usrpAudio=`, `usrpGain=`, `agcUSRP=t,s,d`, `agcTLV=t,s,d`,
  `txTg=`, `txTs=`, `mute=OFF|USRP|TLV|BOTH` (`ON` is rejected). `minTxTimeMS` is **not** a command.
- Current values are in `/tmp/ABInfo_<USRP rxPort>.json` (all strings; AGC not reported). Schema in
  M0-findings §5. Live changes are lost when Analog_Bridge restarts.

**`set --live`** sends the change to the running process only. `--save` also writes it to
bridge.yaml and the rendered INI. The plugin shows "unsaved changes" whenever the two differ.

| Setting | How it's applied |
|---|---|
| audio modes, gains, AGC; talkgroup; slot; mute | live, then saved |
| hang time (`minTxTimeMS`) | render, then restart Analog_Bridge (no live command) |
| server, identity, vocoder | render, then restart the affected services |
| ASL sound-card levels (`simpleusb.conf`) | v1: point to `simpleusb-tune-menu`. Later: live, once M0 finds the CLI commands |

---

## 8. Web UI: a page inside asl-web-ui

**Decided 2026-12-13.** Cockpit is dropped. The standard ASL3 Debian install is
`apt install asl3 asl-web-ui`. asl-web-ui is ASL's web UI: Apache, HTTPS, and Linux-account login for
members of the `asl-web-ui` group. The bridge's page sits inside it, so trustees get no new package, no new
port and no second login.

**Prerequisite.** asl-web-ui installed and apache2 running. Preflight refuses without them and says how to
add them (`sudo apt install asl-web-ui`). The appliance package `asl3-appliance` (3.0.3) also depends on
asl-web-ui, so appliance boxes qualify. It exists for trixie only, hence Debian 13 or newer (§2).

**How asl-web-ui works (read from the installed 1.1):**
- Apache serves the static files under `Alias /asl-web-ui`. `ProxyPass /asl-web-ui/api/` goes to its aiohttp
  server on `unix:/run/asl-web-ui/web.sock` (`asterisk:www-data` 0660).
- It sends security headers (CSP `default-src 'self'; script-src 'self'`, X-Frame-Options DENY) for
  `<Location /asl-web-ui/>`. Our page inherits them and must keep to them: no inline scripts, no CDNs.
- The login cookie is `asl_web_ui_session`, with **path `/asl-web-ui/`**, Secure, HttpOnly,
  SameSite=Strict. Sessions are server-side and in memory, so they end on logout, on expiry or when the
  service restarts. The browser only sends the cookie under `/asl-web-ui/`, which is why our page lives
  there.
- `GET /api/v1/auth/session` returns `{"user": "<name>"|null, …}` for the cookie it is given. This is
  asl-web-ui's own internal endpoint, not a published API. We accept that it may change.
- The navigation menu is fixed in its code (`modules/__init__.py`), so the page has no menu entry. Trustees
  reach it by link or bookmark. We can ask ASL for an extension hook later.

**Shape:**
- `/etc/apache2/conf-available/trbo-bridge.conf` is our own file, enabled with `a2enconf` and recorded in
  state.json. `uninstall` disables and removes it. No asl-web-ui or Apache file is edited. It holds:
  `ProxyPass /asl-web-ui/trbo-bridge/ "unix:/run/trbo-bridge/web.sock|http://trbo-bridge/"` and
  `RequestHeader set X-Forwarded-Proto expr=%{REQUEST_SCHEME}`.
- `trbo-bridge serve` is a systemd unit plus socket (the socket is `root:www-data` 0660). It serves the
  page's HTML, JS and CSS from the binary, and a JSON API that runs the same code as the CLI commands.
- **Auth, on every request.** Forward the browser's cookie to asl-web-ui's `/api/v1/auth/session` over
  its unix socket. Serve only if `user` is set. Anything else (null, error, timeout, unexpected JSON) gets
  a 401 and a link to `/asl-web-ui/`. **Fail closed.**
- **HTTPS only.** If X-Forwarded-Proto is not `https`, answer with a redirect and nothing else.
  asl-web-ui refuses plain HTTP itself (`allow_insecure_http = no`), and the Secure cookie never travels
  over HTTP anyway.
- Changes (POST) need a same-origin `Origin` header, as well as the session.
- No live push. Status refreshes every 2 s.
- `doctor` checks: the conf is enabled, the socket answers, and the session endpoint answers with the
  expected shape. That shape check catches a future asl-web-ui change.

**Pages:**
- **Status:** services, server login, last calls each way, vocoder, ASL link, radio COS.
- **Server:** address, port, password (replace only, never shown), local port, jitter.
- **Talkgroup:** TG, colour code, hang time.
- **Audio:** analog to DMR (mode, gain) and DMR to analog (mode, gain, AGC). Sliders take effect
  live, with a Save button.
- **Identity:** callsign, radio ID, source ID, location, description.
- **Patch:** mute and unmute; disconnect and reconnect the ASL link.
- **Logs and diagnostics:** recent log lines, `doctor`, download the config as a backup (no password).

**Tested on the i5 (2026-12-13)** with a throwaway server and Apache conf, since removed:
- `ProxyPass /asl-web-ui/trbo-bridge/` takes precedence over asl-web-ui's `Alias /asl-web-ui`.
- asl-web-ui and allmon3 kept working.
- Our server could ask the session endpoint over `/run/asl-web-ui/web.sock` with the browser's cookie.
  With no cookie, and with a bogus one, it answered `{"user": null}`.
- Plain HTTP reached the server too (200), so the HTTPS check above is needed.
- **Not yet tested:** a real logged-in browser session getting `user` back. This is the first check in M4.
- **Found when M4 was installed:** the backend URL must not be `http://localhost/`. Apache chooses a proxy
  worker by the longest URL prefix, and asl-web-ui's backend is `http://localhost/api/`. With `localhost`,
  every `/asl-web-ui/trbo-bridge/api/…` request reached asl-web-ui's socket instead of ours. Ours is now
  `http://trbo-bridge/`.
---

## 9. Milestones

### M0 — Verify on real hardware (before writing install code)

Primary: the i5 Dell micro PC with vanilla ASL3, reached over SSH by Claude Code (sudo user, not
root; snapshot or image it before M2). Secondary, later: the ASL3 Pi appliance image. Gather:

0. Record: Debian release, ASL3 version, whether asl-web-ui is installed, URIx card name from
   `asl-find-sound`.
1. Confirm the amd64 (and later arm64) Analog_Bridge and MMDVM_Bridge binaries run (`ldd`, `--help` or a test start).
2. md380-emu from the DVSwitch repo:
   - `apt download md380-emu`
   - `dpkg -I`, `dpkg -c`, `file`
   - record its pool URL and sha256, its arch, its dependencies, and its server-mode arguments
     (from the package's own unit or script)
3. Confirm md380-emu runs: on amd64 via qemu-user-static/binfmt if it is armhf; on the Pi via armhf
   multiarch.
4. Hand-write the INIs and the rpt.conf include. Run end to end against a test `MASTER` on the dev
   core, on a test talkgroup. Check audio in both directions.
5. Capture for the code:
   - MMDVM_Bridge log lines for login OK, bad password, and no reply
   - an `ABInfo_*.json` sample
   - a remote-control command working live
   - the Asterisk CLI commands for simpleusb levels, if there are any
6. Measure md380-emu CPU during a long keyup (i5 now, Pi later).

Record the results in `docs/M0-findings.md`. Several sections of this spec depend on them.

### M1 — Skeleton, no hardware needed

- Go module, CLI framework, the `bridge.yaml` schema and validation.
- Renderers with golden-file tests for every rendered file.
- `--json` output everywhere.

### M2 — Install and uninstall on the i5

**Status (2026-12-13):** `install`, `apply` and `uninstall` built and tested, both against a fake root (`go test ./internal/steps`)
and on the i5: install, idempotent rerun, uninstall back to the original state, reinstall. Interactive settings
(`internal/wizard`) done 2026-12-13:
- A first `sudo trbo-bridge install` in a terminal with no bridge.yaml asks for the settings and checks
  each answer: validation, the node exists on this server, the private node is free, the server resolves.
  It then fills in the commented example, so the saved bridge.yaml keeps its explanations, and asks for
  the password twice, hidden.
- `sudo trbo-bridge configure` asks again with the current values as defaults, writes only the changed
  keys (backing up bridge.yaml), and applies.
- Audio levels are not asked; `set --live` tunes them.
Still to do: the README.

The steps from §5, idempotent and resumable, with backups and `state.json`. Uninstall must leave the
system as the backups say it was.

### M2b — Validate on a Raspberry Pi (later)

Run M0 steps 1–3 and 6 on the ASL3 Pi appliance (arm64): the arm64 binaries, the arm64 md380-emu deb,
CPU. Then the M2 install and uninstall.

### M3 — Operate

`status`, `doctor`, `logs`, `get`/`set` with `--live` over the UDP remote-control channel.

**Status (2026-12-13):** done and tested on the i5.
- `status`: units, server login since MMDVM_Bridge started, last call each way, vocoder, ASL link and radio COS
  (root), running settings and unsaved live changes.
- `doctor`: about 16 checks with fixes, exit 2 on any FAIL. It explains Analog_Bridge exits 252–254, warns when
  the server sends a talkgroup or slot other than the configured one, and flags a stale ABInfo file.
- `logs [analog|mmdvm|emulator|asterisk] -n N`: the password is redacted.
- `set k=v --live [--save]`: live keys are talkgroup.tg and audio.*. talkgroup.slot is refused live, because
  MMDVM_Bridge passes only the configured slot. `--save` writes bridge.yaml and the INI without a restart.
- `mute off|usrp|tlv|both`: live only.
- The installer removes an ABInfo file left in /tmp by another user. Root can't overwrite it (sticky /tmp), so
  status would read stale values. Found on the box.

### M4 — Web page inside asl-web-ui

The pages from §8, on top of M3's JSON. Start by checking that a real asl-web-ui login is accepted, and
that a logout ends access.

**Status (2026-12-14):** built and installed on the i5.
- `install` copies the binary to `/usr/local/sbin/trbo-bridge`, adds `trbo-bridge-web.service`, renders
  and enables `/etc/apache2/conf-available/trbo-bridge.conf`, runs `apache2ctl configtest`, and does a
  graceful reload. `uninstall` reverses all of it.
- The auth checks are unit-tested against a fake asl-web-ui on a unix socket.
- On the box: refusals for no login, a forged cookie, a cross-site POST and plain HTTP; a redirect from
  HTTP to HTTPS; asl-web-ui's security headers on our page; asl-web-ui and allmon3 unaffected; `doctor`
  checks the page and asl-web-ui's session endpoint.
- **Fixed on the box:** MMDVM_Bridge writes one log file per UTC day, so after midnight UTC the login
  line was in yesterday's file and status said "no reply yet". The log is now read back to the last
  "is starting".
- **Confirmed by Geoff in a browser (2026-12-14):** a real asl-web-ui login works, the pages work, live audio
  works, and logout ends access. After logout the page used to keep showing empty controls; it now hides
  everything except the login prompt.
- Uninstall and reinstall on the box with the web page in place: uninstall removed the Apache conf, the
  unit, the socket and `/usr/local/sbin/trbo-bridge`; asl-web-ui kept working; `modules.conf` was
  byte-identical to the original backup. The reinstall came up clean and the radio stayed idle.

### M5 — Release

- GoReleaser: linux/arm64 and linux/amd64, checksums, signing.
- README with the one-line install.
- `examples/bridge.yaml`.
- Licence for our own code.
- Tell N4IRS/DVSwitch about the installer as a courtesy.

---

## 10. Repo layout

```
trbo-bridge/
  cmd/trbo-bridge/          main, CLI commands
  internal/config/          bridge.yaml schema, validation, secret handling
  internal/render/          templates (embed.FS) → files; golden tests
  internal/steps/           install steps: Check()/Apply()
  internal/detect/          OS, arch, ASL3, sound card, dongle
  internal/fetch/           pinned manifest, download, sha256
  internal/abctl/           Analog_Bridge UDP remote control + ABInfo reader
  internal/svc/             systemd, asterisk -rx helpers
  templates/                Analog_Bridge.ini, MMDVM_Bridge.ini, DVSwitch.ini, rpt include, units
  webui/                    index.html, app.js, style.css (embedded); served by `trbo-bridge serve`
  internal/web/             the page's HTTP server: asl-web-ui session check, JSON API
  manifest/pins.yaml        DVSwitch commits, file paths, sha256s; md380-emu deb
  examples/bridge.yaml
  docs/SPEC.md              this file
  docs/M0-findings.md
  .goreleaser.yaml
  CLAUDE.md
```

## 11. Rules for whoever builds this (copy into CLAUDE.md)

- Never bundle or commit DVSwitch or md380 binaries or firmware. Fetch them pinned and hash-checked.
- Never rewrite ASL3-owned files. One marked include line, backed up, removed on uninstall.
- bridge.yaml is the only source of truth. Rendered files are output only.
- The server password never appears in bridge.yaml, logs, `--json` output or the UI.
- Every install step must be safe to rerun.
- Anything marked "from M0" is unknown until it has been checked on real hardware. Don't guess log
  formats, JSON schemas or command arguments. Use `docs/M0-findings.md`.
- Don't touch bctrbo-core or its md380emu.
- Never change the radio node's own settings (simpleusb.conf, its rpt.conf stanza).
