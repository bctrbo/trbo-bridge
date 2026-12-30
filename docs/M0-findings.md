# M0 findings

**Box:** an i5 ASL3 test box, Intel i5-8500T, 6 cores, 7.6 GiB RAM, amd64
**Date:** 2026-12-13
**Status:** partial. Done: steps 0–3, 5 (except server login lines), 6. Still open: step 4 against a real
HBP master, DMR→analog audio, and real audio levels through a URIx (§9).

---

## 0. System

| Item | Value |
|---|---|
| Debian | 13.8 Trixie |
| ASL3 | `asl3` 3.19.0-1.deb13, `asl3-asterisk` 22.10.1+asl3-3.10.9 |
| Web UIs | `asl-web-ui` 1.1 and allmon3 1.11 on Apache (80/443), installed with `apt install asl3 asl-web-ui`; Cockpit not installed. The web page decision is in SPEC §8 |
| Also installed | `asl-web-ui` 1.1 (Apache, `/asl-web-ui/`), `allmon3` 1.11, apache2 |
| Sound card | **none attached.** Only `HDA Intel PCH`. `simpleusb.conf [1999]` has empty `devstr` |
| Node | ASL default unconfigured node **1999** (SimpleUSB) is the only node |
| Dongle | none (`/dev/ttyUSB*` absent) |
| NTP | `systemd-timesyncd` was **not synced**: DHCP (dhcpcd) supplies UBC servers 137.82.1.1 and 142.103.1.1, which never answer. Fixed 2026-12-13 by hand, outside trbo-bridge: `/etc/systemd/timesyncd.conf.d/zz-public-ntp.conf` (`NTP=` then `0-3.ca.pool.ntp.org`) overrides the DHCP list; synced at stratum 2. TZ is America/Phoenix |
| Reachability | raw.githubusercontent.com OK, dvswitch.org OK |
| sudo | needs a password (granted for M0) |

Consequences:
- **Node 1999 is ASL's default, so 1999 must not be the bridge's private node** (spec §4 example said 1999).
  The bridge default is now **1998**, and `install` must refuse a private node that already exists in `rpt.conf`.
- With no URIx, SimpleUSB node 1999 reports `Signal on input: YES` permanently (see §7 below).

## 1. Analog_Bridge / MMDVM_Bridge binaries (amd64)

Hashes match the pins in SPEC §3.1 exactly.

| Binary | `-v` | ldd |
|---|---|---|
| Analog_Bridge.amd64 | `Analog_Bridge version 1.6.4` (built 2021-05-15) | all resolved |
| MMDVM_Bridge.amd64 | `MMDVM_Bridge version 20210520_V1.6.8 git #3cfcf23` | all resolved |
| RemoteCommand.amd64 | — | all resolved |

`libsndfile1` and `libasound2t64` were already installed on this Trixie box (pulled in by ASL3).

## 2. md380-emu package

DVSwitch's **trixie** dist is empty (0-byte `Packages`). Use the **bookworm** pool.

| Arch | Version | Pool path | sha256 (.deb) |
|---|---|---|---|
| amd64 | 20240812-20 | `pool/hamradio/m/md380-emu/md380-emu_20240812-20_amd64.deb` | `b46f3080799de924f6b5d3871fd917c425509e209e53a4098bc40c15d01f0259` |
| arm64 | 20240812-21 | `pool/hamradio/m/md380-emu/md380-emu_20240812-21_arm64.deb` | `3a3448cb5ce58e84c0388ca5a056beab91dd5a0d6d952746388e5eba163b064f` |
| armhf | 20201009-13 | `pool/hamradio/m/md380-emu/md380-emu_20201009-13_armhf.deb` | `606a8f9c3177d5df9e9a760b4f7daabcd19d3e9b1ffa60745dcffa5ff34912bd` |

Base URL: `http://dvswitch.org/DVSwitch_Repository/` (plain HTTP, so the sha256 pin is the only integrity check).

Contents of the amd64 deb:

| File | Type | sha256 |
|---|---|---|
| `/opt/md380-emu/md380-emu` | ELF 32-bit ARM EABI5, **statically linked** | `d29dd0cdb88f4023bc56f71ab5f3a7e709cfbc323d5022d19888a70df8183dc3` |
| `/opt/md380-emu/qemu-arm-static` | ELF 64-bit x86-64, **statically linked** | `909501aef3a3a61b9ad403dd9062e0aebf8f23e763191f814e1d1c73a1c64b44` |
| `/lib/systemd/system/md380-emu.service` | unit | — |

- The deb **bundles its own static qemu**. No `qemu-user-static` package, no binfmt, no multiarch needed.
  The control file declares `Depends: qemu-user-static` but nothing uses it. That's another reason to unpack
  with `dpkg-deb -x` and not apt-install.
- Server-mode command (from the package unit): `/opt/md380-emu/qemu-arm-static /opt/md380-emu/md380-emu -S 2470`,
  `WorkingDirectory=/opt/md380-emu`.
- postinst only does `systemctl enable md380-emu.service`. We skip it and use our own unit.
- The arm64 deb: not yet inspected. Do it in the Pi round, along with the shape of its qemu bundle.

## 3. md380-emu runs

Runs as an unprivileged user on the i5. Listens on **UDP 0.0.0.0:2470**.

## 4. End to end (partial)

Run in user space (no units), then with Asterisk:

- **Analog → DMR through the full chain works.** A 60 s synthetic 1 kHz USRP keyup into Analog_Bridge was
  encoded by md380-emu and emitted by MMDVM_Bridge: `DMR, TX state = OFF, DMR frame count was 1002 frames`.
- **ASL → Analog_Bridge works.** `rpt localplay 1998 rpt/connected` → Analog_Bridge `PTT on` →
  MMDVM_Bridge `Begin TX: src=… rpt=… dst=9 slot=2 cc=1`.
- **Not yet tested:** login to a real HBP master; DMR → analog; audio quality and levels. Needs a test
  master on the dev core and a URIx. MMDVM_Bridge was pointed at a dead local port (127.0.0.1:62099)
  during all tests, so nothing left the box.

### ASL side: confirmed working configuration

1. **`chan_usrp.so` is `noload` in ASL3's `modules.conf`, and `modules.conf` has no custom include.**
   `module load` at runtime does not survive an Asterisk restart. The one marked edit to an ASL-owned file
   is therefore in **`modules.conf`**, not `rpt.conf`:
   ```
   load = chan_usrp.so ; trbo-bridge (was: noload). Restore with: trbo-bridge uninstall
   ```
   (Original line: `noload  = chan_usrp.so                   ; USRP Channel Module`.)
2. **`rpt.conf` needs no edit.** ASL3 already ends with `#tryinclude "custom/rpt/*.conf"`. Our file is
   `/etc/asterisk/custom/rpt/trbo-bridge.conf` (owner `asterisk:asterisk`).
3. **`[nodes](+)` appends to the main `[nodes]` stanza** from the include file. That worked.
4. **Port order:** `rxchannel = USRP/127.0.0.1:A:B`: Asterisk **binds B** and sends to A.
   Analog_Bridge `[USRP] txPort = B`, `rxPort = A`. Used: A = 34001, B = 32001 (DVSwitch convention).
5. **`module reload app_rpt.so` does not bring up a new node** (the node thread shows as "hung").
   A full `systemctl restart asterisk` is needed after adding the include or loading `chan_usrp`.
6. **Startup link:** our include defines its own functions stanza. Function codes must not be
   prefixes of each other: `1 = ilink,1` swallowed `*131999` as "disconnect". Working:
   ```
   [trbo-bridge-functions]
   811 = ilink,11
   813 = ilink,13
   ...
   startup_macro = *8131999
   ```
   After restart, node 1998 shows `T1999` (transceive, permanent) within about 8 s.

Working include, as tested:
```
; managed by trbo-bridge — M0 hand-written test. Do not edit.
[nodes](+)
1998 = radio@127.0.0.1/1998,NONE

[trbo-bridge-functions]
811 = ilink,11
813 = ilink,13

[1998](node-main)
rxchannel = USRP/127.0.0.1:34001:32001
duplex = 0
functions = trbo-bridge-functions
startup_macro = *8131999
idrecording =
idtalkover =
idtime = 0
politeid = 0
hangtime = 0
althangtime = 0
holdofftelem = 1
telemdefault = 0
linktolink = yes
nounkeyct = 1
totime = 600000
```
Whether these telemetry, ID and courtesy-tone settings fully silence the bridge on the DMR side must be
confirmed by ear with a real radio node (step 4).

## 5. Captured for the code

### MMDVM_Bridge log lines (`/var/log/mmdvm/MMDVM_Bridge-YYYY-MM-DD.log`, UTC timestamps)

| Event | Line |
|---|---|
| network opened | `M: … DMR, Opening DMR Network` |
| TLV link ready | `M: … DMR, Transmitting on 127.0.0.1:31100, and listening on port 31103.  Result = 1` |
| running | `M: … MMDVM_Bridge-20210520_V1.6.8 is running` |
| **no reply from master** | `E: … DMR, Connection to the master has timed out, retrying connection`, followed by `Closing DMR Network` / `Opening DMR Network`. First seen **about 2 min after start**. At FileLevel 2 nothing is logged before that |
| TX start | `M: … DMR, TX state = ON` / `I: … DMR, Begin TX: src=3027999 rpt=302799901 dst=9 slot=2 cc=1 metadata=3027999` |
| TX end | `M: … DMR, TX state = OFF, DMR frame count was 1002 frames` |
| auth sent (debug) | `D: … DMR, Sending authorisation` / `D: … DMR, Sending configuration`. First attempt **10 s after start** |
| **login OK** | `M: … DMR, Logged into the master successfully: ng1.bctrbo.net:56001` (about 10 s after start) |
| **bad password** | `E: … DMR, Login to the master has failed, retrying network ...`, then `Closing`/`Opening DMR Network`; repeats every 10 s, with the reply within 5 ms |

Verified against BC-TRBO `ng1.bctrbo.net:56001` (hblink3 MASTER), 2026-12-13. `install` verify: watch the
log for up to 30 s. "Logged into the master successfully" means OK, "Login to the master has failed" means
wrong password or ID (it can't tell which). Neither means "no reply yet", and the timeout line only comes after
about 2 min, so `status` keeps watching.

### Analog_Bridge

- Log: `$AnalogBridgeLogDir/Analog_Bridge.<exe-name>.log`. The file name comes from the executable name,
  so we install the binary as `Analog_Bridge` to get `Analog_Bridge.log`.
- PTT lines: `M: … PTT on`, `M: … PTT off (keyed for 60001 ms)`,
  `W: … PTT timeout, no audio frames while ptt asserted.`
- Warning with an empty subscriber file (non-fatal):
  `W: … Your gatewayDmrId 3027999 is NOT in the subscriber file.  Please correct this.`
  Empty `subscriber_ids.csv` and empty `DMRIds.dat` are enough to run.
- With no DV3000: `W: DV3000 not found at 127.0.0.1:2460 (Reset failed)` is logged and is harmless
  (it falls back to the emulator). The templates keep the tested `[DV3000] 127.0.0.1:2460` stanza in
  emulator mode, not an untested empty one.

### Exit codes (Analog_Bridge)

| Code | Meaning | How seen |
|---|---|---|
| 254 | `repeaterID` equals `gatewayDmrId` | `F: Repeater ID (3027999) can not be the same as subscriber ID (3027999). Fatal error exiting` |
| 253 | INI parse error | reproduced with a malformed INI; **nothing useful is logged**, so `doctor` must explain it |
| 252 | DV3000 not found and `decoderFallBack = false` | from DVSwitch's unit comment; not reproduced |

Validation in `bridge.yaml` should catch 254 before render: `repeater_id` must be 9 digits and must not
equal `dmr_id`. The usual mistake is typing the 7-digit ID into both fields.

### `ABInfo` file

Path: **`/tmp/ABInfo_<USRP rxPort>.json`**. The port is the USRP rx port (34001 here), not the TLV port.
Rewritten on every change. Sample (after remote commands below):

```json
{"ab":{"version":"1.6.4","date":"Sat May 15 08:48:27 EDT 2021"},
 "dv3000":{"ip":"127.0.0.1","port":"2460","use_serial":"false"},
 "use_fallback":"true","use_emulator":"true","mute":"OFF",
 "usrp":{"ip":"127.0.0.1","rx_port":"34001","tx_port":"32001","ping":"10",
         "to_pcm":{"shape":"AUDIO_UNITY","gain":"1.20"},
         "to_ambe":{"shape":"AUDIO_USE_GAIN","gain":"0.50"}},
 "tlv":{"ip":"127.0.0.1","tx_port":"31103","rx_port":"31100","ambe_size":"72","ambe_mode":"DMR"},
 "digital":{"gw":"3027999","rpt":"302799901","tg":"3027001","ts":"1","cc":"1","call":"3027999"},
 "last_tune":"3027001"}
```
All values are strings. AGC values are **not** reported.

### Remote control (UDP to the TLV `rx_port`, 127.0.0.1:31100; payload `0x05, len, ascii`)

| Command | Result | ABInfo field |
|---|---|---|
| `tlvGain=0.50` | applied | `usrp.to_ambe.gain` |
| `usrpGain=1.20` | applied | `usrp.to_pcm.gain` |
| `tlvAudio=AUDIO_USE_GAIN` | applied | `usrp.to_ambe.shape` |
| `usrpAudio=…` | (same mechanism, per dvswitch.sh) | `usrp.to_pcm.shape` |
| `agcUSRP=-15,8,200` | applied (`Set AGC params: Threshold=-15, Slope=8, Decay=200`) | not reported |
| `agcTLV=t,s,d` | per dvswitch.sh | not reported |
| `txTg=3027001` | applied | `digital.tg`, `last_tune` |
| `txTs=1` | applied | `digital.ts` |
| `mute=OFF\|USRP\|TLV\|BOTH` | `ON` is **rejected**: `Invalid MUTE mode: ON (OFF\|USRP\|TLV\|BOTH)` | `mute` |
| `minTxTimeMS=3000` | **not a command**: logged as `REMOTE: <minTxTimeMS=3000>`, ignored | — |
| `info` | makes AB send an INFO packet to its USRP client | — |

Live changes are lost on restart: txTg reverted to the INI value.
**Hang time (`minTxTimeMS`) is restart-only.** The spec's §7 table is corrected to match.

### simpleusb levels via CLI

Not done: no URIx attached. Postponed with the URIx test.

## 6. CPU (i5-8500T, 60 s continuous keyup, analog → DMR)

| Process | CPU (one core) |
|---|---|
| md380-emu (qemu-arm-static) | ~9 % |
| MMDVM_Bridge | ~1.5 % |
| Analog_Bridge | ~1 % |

No concern on the i5. Re-measure on the Pi.

## 7. Other findings

- **Everything listens on 0.0.0.0**, not loopback: md380-emu 2470, Analog_Bridge 34001 and 31100,
  MMDVM_Bridge 31103 and 62032. The binaries offer no bind address. Anyone on the LAN could send
  remote-control commands to 31100 or feed audio into the vocoder. `install` should add nftables rules
  dropping non-loopback traffic to 2470, 31100, 31103, 32001 and 34001 (62032 must stay open for HBP
  replies), and `doctor` should check for them.
- **A stuck COS on the radio node keys the DMR side indefinitely.** With no sound card, SimpleUSB 1999
  reports `Signal on input: YES` continuously. Once linked, 1998 stays keyed, and Analog_Bridge holds PTT
  until its own timeout (`PTT timeout, no audio frames…` after about 70 s), then keys again. On a real
  repeater, a stuck squelch does the same to the talkgroup. `doctor`/`status`: warn when
  `rpt stats <radio>` shows `Signal on input: YES` for longer than the bridge `totime`. Consider a short
  `totime` on the bridge node.
- `asl-web-ui` (ASL's own web UI) is installed and Cockpit is not. Decided: the web page lives inside
  asl-web-ui, and asl-web-ui is a prerequisite (SPEC §8).

### URIx plugged in (during M0)

A DMK URIx (`0d8c:0013` C-Media, ALSA card 1) was attached mid-session. ASL auto-assigned it to node 1999
(`Automatically assigned USB device 1-8:1.0`). Then:

- With the radio off and nothing driving COR, `carrierfrom = usbinvert` (ASL template default) read **COS
  active**. The node "heard" a carrier, repeated it (duplex 2), and **held the URIx PTT on**: one keyup with
  TX time equal to uptime.
- This looked like inverted PTT, but it wasn't. After setting `carrierfrom = no` and `ctcssfrom = no` on
  `[1999]` and restarting Asterisk, the node went idle and the PTT light went **off**. `invertptt = no` is
  correct for this URIx.
- **Still to do:** with the radio connected, find the real COR polarity (`usb` or `usbinvert`) and
  CTCSS wiring, and restore detection. Until then node 1999 can transmit but not hear the radio.

This is the same failure as the stuck-COS note above, now on real hardware. `doctor` should flag
"radio node keyed for longer than N s with no linked traffic". `install` should warn that an unwired COR
pin with `usbinvert` keys the transmitter.

### Radio on (dummy load): COS polarity and the RF path

The node is a **simplex** test node. Done:
- `rpt.conf [1999]`: added `duplex = 1` (marked). ASL's template default `duplex = 2` is repeater mode and
  retransmits whatever COS lets in, which is why a phantom COS keyed the radio.
- COS polarity, radio powered, idle: `carrierfrom = usbinvert` reads **Clear** (correct);
  `usb` reads Keyed. `usbinvert` is set. `ctcssfrom = no` (the radio decodes T123.0 itself).
  The earlier "both read active" result was sampling 2 s after an Asterisk restart: wait 10 s or more.
- With the radio **off**, the URIx COR input floats and reads **active** under `usbinvert`. Repeat that on
  any box: a powered-down or unplugged radio looks like a permanent carrier.
- Live status without side effects: `asterisk -rx "susb tune menu-support v"` prints
  `COS in | CTCSS in | COS out | PTT out` (it streams; wrap it in `timeout`).
- **RF → DMR works:** test-radio keyup → 1999 COS → link → 1998 → Analog_Bridge `PTT on` → MMDVM_Bridge
  `Begin TX … 44 frames`.
- Duplex 1 transmitted a courtesy tail of about 4 s after each RX and announced at link-up. **Wrong for this
  node.** Node 1999 now copies the owner's working simplex node 508662: `rpt.conf` `duplex = 0`,
  `hangtime = 100`, `telemdefault = 0`; `simpleusb.conf` `rxboost = yes`, `plfilter = no`,
  `txmixa = voice`, `txmixb = no`. Levels were not copied (radio-specific). After that change an Asterisk
  restart with the 1998 link coming up puts **0 s** on air.
- Lesson for `doctor`: report the radio node's duplex, telemdefault and hangtime, and warn on duplex 2
  when the trustee says the node is simplex. Never change them.

### Talkgroup for the server test

The test bridge on the box is set to **TG 8772 TS2** (`~/m0/ab-test.ini` and live: ABInfo `digital.tg = 8772`,
`ts = 2`). MMDVM_Bridge `Slot1=0 Slot2=1`. The server side will be restricted to 8772 TS2 in Trestle.
Still to verify against the master: whether a second talkgroup on TS2 sent by the server would get through to
the radio (`exportTG = 0` passes everything, so the server's restriction is what protects the node).

### BC-TRBO registration (Trestle) and IDs

Trestle registered the test bridge as repeater `VE7CNC1-13027998 (MMDVM)`: master `ng1.bctrbo.net`, UDP
56001, **Radio ID 13027998 (8 digits)**, CC 1. The password is stored only on the box (`~/m0/server.secret`,
0600) and is not recorded here.

- MMDVM_Bridge `[General] Id = 13027998` logs in. hblink3 identifies the peer by this ID, so it must be
  the ID Trestle registered, **whatever its length**. The schema's "7-digit dmr_id here" was wrong.
- Analog_Bridge accepts `repeaterID = 13027998` (8 digits) and reports it in ABInfo `digital.rpt`.
- `gatewayDmrId` is the **source ID of analog-originated calls** and is still a placeholder (3027999). It must
  be a real 7-digit ID before any RF→DMR traffic. Until then the 1998↔1999 link is **down**.

### Audio both ways, and the talkgroup lock (2026-12-13)

- RF → TG 8772: works. Heard on DMR as source 13027998. A little light at `tlvAudio = AUDIO_UNITY`; **good at
  `AUDIO_USE_GAIN`, `tlvGain = 1.4`**.
- TG 8772 → RF: works. **Barely intelligible at `usrpAudio = AUDIO_UNITY`** (gain ignored); **good at
  `AUDIO_USE_GAIN`, `usrpGain = 3.0`**. These are the new schema defaults. Node 1999 `txmixaset` stayed at 500.
- Inbound log lines: `M: … DMR Slot 2, received network voice header from 3027005 to TG 8772`,
  `M: … DMR Slot 2, received network end of voice transmission, 10.6 seconds, 1% packet loss, BER: 0.0%`,
  `D: … DMR Slot 2, lost audio for 363ms filling in`. Analog_Bridge: `I: … Begin TX: src=3027005 rpt=13027999
  dst=8772 slot=2 cc=0 call=3027005`.
- **Talkgroup leak:** TG 103027 TS2 (including a real user, 3020127) reached the radio. The BC-TRBO "MMDVM"
  repeater type doesn't restrict the peer.
  - `DVSwitch.ini exportTG = 8772` → the 103027 call was relabelled `dst=8772` and still played. It's a
    rewrite, not a filter. Reverted to 0.
  - MMDVM_Bridge `[DMR] Slot2TGWhiteList=8772` loads (`Slot 2 TG White List: 1`) but doesn't filter network
    traffic. Removed.
  - Decision: lock on the server side (new Trestle type). trbo-bridge won't filter.

## Template choices M0 did not directly test (check in M2)

- `DVSwitch.ini` is rendered with the `[DMR]` section only (M0 ran with the full DVSwitch file).
- `MMDVM_Bridge.ini [Info]`: frequencies, latitude and longitude set to 0, `URL` empty (M0 used the
  DVSwitch placeholders). `[Log] DisplayLevel=0` (M0: 1); stdout goes to null anyway.
- `Include = dvsm.macro` is dropped (M0 ran with it commented out, so this one *is* tested).

## State of the box (after M2, 2026-12-13)

M0's hand-made changes were undone before M2: test processes stopped, original `modules.conf`
restored, test include moved to `~/m0/trbo-bridge.conf.m0-test`. The bridge is now installed by
`trbo-bridge install` (systemd units, `/etc/trbo-bridge/bridge.yaml`, TG 8772 TS2, logged in to
ng1.bctrbo.net:56001 as 13027998). An install → rerun (all done) → uninstall (modules.conf byte-identical,
/opt empty, no units, firewall table gone) → reinstall cycle passed on the box.

Radio node 1999 (owner's configuration, not trbo-bridge's): `rpt.conf` `duplex = 0`, `hangtime = 100`,
`telemdefault = 0`; `simpleusb.conf` `carrierfrom = usbinvert`, `ctcssfrom = no`, `rxboost = yes`,
`plfilter = no`, `txmixa = voice`, `txmixb = no`. Backups of the originals are in `~/m0`. A full backup of
`/etc/asterisk` from before M0 is at `~/m0/etc-asterisk-backup-20261213-144232.tgz`.

The server password is in `/etc/trbo-bridge/server.secret` (0600) and `~/m0/server.secret` (0600).

### Radio node 1999 audio calibration (Airspy, 2026-12-13)

Measured with an Airspy R2 on the Mac, FM-demodulated in software. Deviation is read in Hz, so it needs no
level calibration. Checked first against FM broadcast: the 19 kHz pilots read 6.24 and 6.55 kHz, carriers
within 1 ppm.

- **Test tone:** `asterisk -rx "susb tune menu-support fK<level>"` sets Tx A and keys a 1004 Hz tone for 5 s
  (tonepair amplitude 7200, about −13 dBFS). `susb tune txa <n>` only sets the level and never keys.
- **Radio:** 146.415 MHz simplex, T123.0. Carrier +0.4 ppm. CTCSS 0.64 kHz deviation (generated by the radio).
- **Tx A against 1004 Hz deviation:** 500 → 1.54, 600 → 2.47, 625 → 2.75, 650 → 2.91, 700 → 3.03 kHz.
  - Above about 650 the radio's limiter compresses: +0.4 dB for a step that should give +1.4 dB, and
    ±100 Hz sidebands go from −64 to −30 dB.
  - Harmonics stay at −52 dB or lower, and total peaks stay under 5 kHz.
- **Set:** `txmixaset=650` (2.91 kHz, the knee). Only that line changed in `[1999]`.
  - Backup: `/etc/asterisk/simpleusb.conf.pre-cal-20261213`.
  - `susb tune save` was not used: it rewrites every tuning field in the section.
- **Receive (rxmixerset):** calibrated to **365**.
  - Reference: the DM-32UV (RadioFoundry, keyed over its debug link with a RAM-only transmit limit to 146.415).
    It sent its 1750 Hz burst while the Airspy measured the deviation and `susb tune menu-support Y` read the
    URIx's raw capture peak at the same time.
  - Target: ASL's 3 kHz mark, a peak of 7200 (−13.2 dBFS), the same scale as the transmit test tone. 365 gives
    −13.6 dBFS for 3 kHz. The hardware steps are about 1 dB apart, and the next step (375) reads −12.7.
  - Going from 500 to 320 moved the level 5.6 dB.
  - The HR_C7000 drops CTCSS while it sends a tone (the burst or DTMF). Node 1999's radio was set to carrier
    squelch for the test; with tone squelch it opens COS but mutes the audio.
- **Node 1999's radio gives flat receive audio, not de-emphasized.** Two received spectra (1750 Hz alone;
  DTMF 770 + 1336 Hz) fit a flat response within 0.3 dB and miss a 6 dB/octave de-emphasis by 4 dB.
  `simpleusb.conf` has `deemphasis = no` (copied from 508662), so audio from this radio reaches ASL without
  de-emphasis. That is the trustee's call, not trbo-bridge's.
- **Radio reprogrammed (XPR4550 VHF, CPS), 2026-12-13**, and both directions measured again:
  - Rx Audio Type: Flat Squelch → **Filtered Squelch**. DTMF against 1750 Hz now fits 6 dB/octave
    de-emphasis within 0.2 dB, and flat misses by 4 dB. At Rx 365, 3 kHz at 1 kHz reads −13.3 dBFS:
    **365 stays.** ASL's `deemphasis = no` is now correct.
  - Analog Mic AGC **off**. Front mic gain −6 dB (default). Rear accessory gain −6 → **0 dB**.
  - At rear −6 dB the response was linear but 3 kHz needed Tx A ≈ 820.
  - At rear 0 dB: 500 → 1.49, 600 → 2.45, 650 → 2.91, 700 → 3.01, 800–999 → 3.0–3.2 kHz. The ceiling
    near 3.0–3.2 kHz for a 1 kHz tone is the radio's deviation limiter, not the AGC: it is there with the AGC
    off too. **Tx A 650 stays** (2.91 kHz, the start of limiting).
  - The signal at the Airspy was about 15 dB weaker after the reprogramming (−25 to −32 dBFS), so readings
    above 700 are noisy.
- Changed lines in `[1999]`: `rxmixerset=365`, `txmixaset=650`. Backup: `/etc/asterisk/simpleusb.conf.pre-cal-20261213`.

### DMR → analog level (usrpAudio / usrpGain), 2026-12-13

Measured on real TG 8772 calls in two ways:
- **At the URIx:** `susb tune menu-support Z`, the transmit peak and clip count. −13.2 dBFS = 3 kHz.
- **On air:** the Airspy's voice band (300–3000 Hz) deviation. Measure only that band: the noise above 3 kHz sets
  any wider "peak". The noise check is the 4–7.5 kHz rms, 0.35 kHz on these captures.

Two of the owner's radios differ by **6–7 dB** at the same gain. 3027004, an XPR7550E, is the quiet one; BC-TRBO's
call watch also shows it at −35 to −37 LUFS.

- **×3.0 (the M0 default):** 3027083 URIx peaks −8.6 to −12 dBFS, one at −2.2. It drives the radio's limiter
  on nearly every syllable.
- **`AUDIO_USE_AGC`:** pins URIx peaks near −5 dBFS whatever the threshold (−20 or −30) or the gain (3.0 or 1.0).
  On air 3.8 / 3.55 / 3.38 kHz (99.9 / 99.5 / 99 %), so the radio's limiter clamps continuously and it sounds
  "blown out". It does even out the two radios, but at a level about 8 dB too hot. **Not usable with a
  calibrated Tx A.**
- **×1.6, fixed gain (saved):**
  - 3027083: on air 3.08 / 2.37 / 2.05 kHz, URIx median −11.7 dBFS. Clean.
  - 3027004: 1.50 / 1.12 / 0.95 kHz, URIx −19.3 dBFS. Quiet at its source: fix its mic gain, not the bridge.
- The page's audio tab showed values from when it was opened. "Save audio" then wrote a stale gain (3) over a
  live 2.0 set from the CLI. The page needs to follow the running values.

## M2b: Raspberry Pi 3B+ (arm64), 2026-12-13

ASL3 Pi appliance image, Debian 13 trixie, arm64, ASL3 3.19, `apt dist-upgrade`d (kernel 6.18.65+rpt-rpi-v8).
The same URIx and radio were moved over from the i5. Node 1999 was set to match the i5 (duplex 0, carrierfrom
usbinvert, Rx 365, Tx A 650).

- **Binaries.** All pinned hashes match. Analog_Bridge.arm64 and MMDVM_Bridge.arm64 are aarch64 PIE, and `ldd`
  resolves everything. **`RemoteCommand.arm64` is a 32-bit armhf binary** (`/lib/ld-linux-armhf.so.3`) and fails
  with "required file not found" on a pure arm64 system. trbo-bridge never ran it, so it is no longer fetched,
  and installs that have it give it back.
- **md380-emu.** The arm64 deb holds the same `md380-emu` as amd64 (32-bit ARM, static) plus its own static
  aarch64 `qemu-arm-static`. Started the same way, it listens on UDP 2470. CPU: about 3 s total over 9½ minutes
  that included about 23 s of calls, so at most about 13 % of one A53 core during a call. Asterisk alone uses
  about 14 % of a core all the time. During calls the system stayed 59–91 % idle.
- **Calls.** DMR→analog: 5 calls with 0 % loss (5 % at the start of the first). Analog→DMR: 6.6 s, 111 frames.
  The test tone at Tx A 650 measured 3.02 kHz on the Airspy (2.91 on the i5). The user reports the audio fine
  both ways.
- **Install, rerun, uninstall, reinstall.** All clean. Uninstall removed 19 files, restored `modules.conf`
  byte-identical, and kept `/etc/trbo-bridge`. The reinstall needed no questions. Doctor reported 16 checks ok.
- **Found on the Pi and fixed:**
  - An Apache upgraded by apt but not restarted exits on a graceful reload. Install now restarts it once.
  - asl-web-ui is socket-activated, and its first answer took about 8 s. The timeouts went from 3 s to 15 s.
- **Harmless, not trbo-bridge:**
  - The Pi has no RTC, so the clock jumps when NTP syncs at boot. MMDVM_Bridge then logs one "Connection to the
    master has timed out" and logs in again within 10 s.
  - On a weak USB supply the Pi browned out (`vcgencmd get_throttled` 0x50005) and once reset. It was fixed with
    a proper supply and cable.
  - At full load a bare 3B+ reaches its 60 °C soft limit and slows to 1.2 GHz. A call is nowhere near full
    load.

## TS1 does not work (2026-12-30)

VE7NWR-VHF was installed on TG 3183 **TS1**. Login, link and every `doctor` check were fine, but no audio passed
either way. MMDVM_Bridge logged `Begin TX … slot=1` and sent nothing to the server, and never logged the calls the
server sent. Reproduced with the pinned amd64 binary against a stand-in HBP server:

| Slot | `Duplex` | `Slot1`/`Slot2` | server → analog | analog → server |
|---|---|---|---|---|
| TS1 | 0 | 1/0 | dropped | dropped |
| TS1 | 1 | 1/0 | passes | dropped |
| TS1 | 1 | 1/1 | not measured | passes |
| TS2 | 0 | 0/1 | passes | passes |

MMDVMHost's `DMRNetwork.cpp` has the receive half ("DMO mode slot disabling": TS1 is refused unless duplex). So
trbo-bridge uses **TS2 only**. hblink3 moves a call between slots per system, so radios on BC-TRBO can still use
the talkgroup on TS1.
