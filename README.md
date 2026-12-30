# trbo-bridge

Link an **AllStarLink 3** node to **one DMR talkgroup**. A single program installs and manages an analog-to-DMR
bridge on an existing ASL3 node:

```
your radio ⇄ ASL3 node ⇄ USRP ⇄ Analog_Bridge + md380-emu ⇄ MMDVM_Bridge ⇄ DMR server (HBP)
```

Built for BC-TRBO, and usable with any HBP/MMDVM server.

![Status page](docs/images/status.png)

## Features

- **Guided install.** It asks for your settings, downloads the pinned and hash-checked DVSwitch programs and the
  md380-emu vocoder, adds the bridge node to ASL, and checks that it logged in and linked. Safe to rerun.
- **A web page inside asl-web-ui.** It uses asl-web-ui's login and HTTPS, with no new port and no second password.
  It shows status and last calls, adjusts audio and talkgroup live, holds the settings, runs the health checks and
  shows the logs.
- **Commands**: `status`, `doctor`, `logs`, `set --live`, `mute`, `configure`, all with `--json`.
- **Uninstall** restores everything it changed. It never edits your radio node's settings, and its only edit to an
  ASL file is one marked line in `modules.conf`.

## Requirements

- Debian 13 (trixie) or newer, ASL3, and asl-web-ui (part of the standard `apt install asl3 asl-web-ui`).
- amd64 or arm64 (64-bit Raspberry Pi OS; tested on a Pi 3B+ with the ASL3 appliance image). Use a proper
  Pi power supply.
- A working radio node with calibrated audio levels (`simpleusb.conf` or `usbradio.conf`), and the bridge's
  registration with your DMR network: radio ID, server, port, password and talkgroup.
  The bridge must be registered on **TS2**: MMDVM_Bridge drops everything on TS1.

## Quick start

On the node, download the program from the [latest release](https://github.com/bctrbo/trbo-bridge/releases/latest),
check it and run the installer:

```
arch=$(dpkg --print-architecture)   # amd64 or arm64
base=https://github.com/bctrbo/trbo-bridge/releases/latest/download
curl -fsSLO $base/trbo-bridge-linux-$arch -O $base/SHA256SUMS
sha256sum --ignore-missing -c SHA256SUMS
chmod +x trbo-bridge-linux-$arch
sudo ./trbo-bridge-linux-$arch install
```

Answer the questions, then open `https://<your node>/asl-web-ui/trbo-bridge/` after logging in to asl-web-ui.

**Read the [user guide](docs/user-guide.md)** for registration, the web page, commands, troubleshooting and uninstall.

> The bridge passes on everything the server sends on TS2. Ask your network to lock it to its one talkgroup.

## Building

```
go test ./...
GOOS=linux GOARCH=amd64 go build ./cmd/trbo-bridge   # or GOARCH=arm64 for a Raspberry Pi
```


## Credits

trbo-bridge downloads, but does not include, the DVSwitch `Analog_Bridge` and `MMDVM_Bridge` programs and the
md380-emu vocoder. Design notes: [docs/SPEC.md](docs/SPEC.md). Hardware findings: [docs/M0-findings.md](docs/M0-findings.md).

## License

MIT, see [LICENSE](LICENSE). The DVSwitch programs and md380-emu that trbo-bridge downloads keep their own terms.
