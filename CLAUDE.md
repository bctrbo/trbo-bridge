# trbo-bridge

A single Go binary that turns an existing ASL3 install into an analog-to-DMR bridge
(ASL3 → USRP → Analog_Bridge + md380-emu → MMDVM_Bridge → HBP server). Read `docs/SPEC.md` first,
then `docs/M0-findings.md`: the findings are the hardware truth and override any guess.

## Rules (from SPEC §11)

- Never bundle or commit DVSwitch or md380 binaries or firmware. Fetch them pinned and hash-checked
  (`manifest/pins.yaml`).
- Never rewrite ASL3-owned files. The node goes in `/etc/asterisk/custom/rpt/trbo-bridge.conf`; the
  one edit to an ASL file is the marked `chan_usrp` line in `modules.conf`, backed up and restored on
  uninstall.
- Never change the radio node's own settings (simpleusb.conf, its rpt.conf stanza).
- bridge.yaml is the only source of truth. Rendered files are output only.
- The server password never appears in bridge.yaml, logs, `--json` output or the UI. It is rendered
  only into `MMDVM_Bridge.ini` (mode 0600); `render --out` always redacts it.
- Every install step must be safe to rerun.
- Anything marked "from M0" is unknown until it has been checked on real hardware. Don't guess log
  formats, JSON schemas or command arguments. Use `docs/M0-findings.md`.
- Don't touch bctrbo-core or its md380emu.

## Code

- `go test ./...` must pass. After an intended template change: `go test ./internal/render -update`,
  then review the golden diff in `internal/render/testdata/*/golden/`.
- Every command takes `--json` and answers with the envelope in `internal/output`.
- Rendering is pure (`internal/render`). Everything that touches the machine goes through `internal/system`
  (root dir + command runner), so `internal/steps` is tested against a temp root and a fake runner.
- Every change trbo-bridge makes is recorded in `/etc/trbo-bridge/state.json`; uninstall reverses exactly that.
- Cross-build: `GOOS=linux GOARCH=amd64|arm64 go build ./cmd/trbo-bridge`.

## Test boxes

Details (addresses, user, SSH key) are in `CLAUDE.local.md`, which is not committed. An i5 ASL3 box (amd64)
and a Raspberry Pi 3B+ (ASL3 appliance, arm64), both trixie with ASL3 3.19. A DMK URIx on a real radio
(simplex, usually into a dummy load) is node 1999, on whichever box is in use: check it isn't keyed after any
Asterisk restart. The bridge is node 1998, TG 8772 TS2 on BC-TRBO ng1:56001. Only one box may run it at a time.
Deploy: cross-build, `scp` the binary over, `sudo ./trbo-bridge install`.
