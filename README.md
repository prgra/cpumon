# cpumon

A fast, flicker-free system monitor for the Linux and macOS terminal, written in pure Go. History is stored in SQLite via a pure-Go driver (`modernc.org/sqlite`) — no CGO needed.

![screenshot](docs/screenshot.png)

## Features

- **Framed charts** with box-drawing borders and titles embedded in the top border:
  - CPU load, GPU load, memory, VRAM
  - GPU and CPU temperatures (°C) at half height
  - Disk read/write per physical disk (model name and capacity in the title)
  - Network RX/TX per physical interface with a dual scale: MB/s on the left, Mbit/s on the right — loopback, tunnels, VPN, bridges and (on macOS) unplugged Thunderbolt/USB-C ports are never charted
- **Stacked breakdowns** with a colored legend (`●`) under the chart:
  - CPU — `user`, `sys`, `io`, `irq` (Linux; macOS reports only `user`/`sys`) — idle is the gap to 100%
  - GPU — `gfx`, `vid`, `mem` engines (AMD sysfs / DRM scheduler / NVIDIA `nvidia-smi`)
  - Memory — the top-10 processes by RSS plus `other`, rescanned once per second
- **Multi-vendor GPU**: AMD (amdgpu sysfs) → any DRM engine → NVIDIA (`nvidia-smi`, polled once per second and cached)
- **Fan speeds**: CPU and GPU fan RPM (or % on NVIDIA) on the bottom line of the frame, with sparklines of the last 60 samples
- **Heat colors**: each bar is shaded from dark green (idle) through olive to dark red (busy), truecolor ANSI
- **Partial-fill bars** (`▁▂▃▄▅▆▇█`) with 1.25% vertical resolution
- **Sparklines** for NVMe and system temperatures (replayed from history when browsing the past)
- **Sticky scales**: each chart pair (a disk's RD/WR, a NIC's RX/TX) keeps its own scale — it grows with traffic and resets to the minimum (1.25 MB/s, 10 Mbit/s) only after 10 idle frames, so a burst on one disk no longer flattens the others
- **Fixed label budget**: rate labels switch to G/Gb at 1000 MB/s and above, so the scale never pushes the bars sideways
- **Sampling decoupled from rendering**: a dedicated goroutine reads all sensors at 10 Hz (slow sensors at 2 Hz, per-process memory once per second), each frame shows the average over the interval — smooth curves even at a 5 s refresh
- **History in SQLite** (pure-Go driver, no CGO): every 500 ms bucket is persisted to `~/.cache/cpumon/history.db` (override with `-db`, disable with `-db ""`), kept for 1 hour, downsampled into 10 s rows (last 24 h) and 1-minute rows (last 30 days). Press `←` / `→` (or `h` / `l`) to page through the past, `z` / `x` to move exactly one point, and `1`–`9` to change the scale (5 = one point per column, 6–9 average several points per column, 1–4 fetch a shorter window and stretch it). The step follows the tier: 500 ms within the last hour, 10 s within the last day, 1 minute beyond. `Enter` or `0` (or `→` at the latest point) returns to live mode. CPU, GPU, memory, VRAM, temperatures and I/O are replayed from history; the per-process memory breakdown and fan speeds stay live
- **Adaptive layout**:
  - horizontal — dynamic resize on terminal width change (`SIGWINCH`)
  - vertical — charts shrink down to 3 rows when the terminal is short
  - unavailable sensors (GPU on macOS, temperatures without SMC access) hide their charts automatically; disk/network fall back to a single empty pair instead
- **Flicker-free rendering**: the whole frame is built in a buffer and emitted with a single write into the alternate screen buffer
- **Peak overlay**: the bottom data row of each chart shows `max <visible-window max> · 1h <hour max>` (GPU capped at 100%)
- Configurable refresh rate (100 ms … 5 s, default 500 ms)
- Exit with **Ctrl+C** (or SIGTERM)

## Requirements

- Go 1.26+ to build (no CGO)
- Linux or macOS (amd64 / arm64)
- A terminal with truecolor support (recommended)
- macOS uses `top`, `vm_stat`, `ps`, `netstat`, `networksetup` and `ifconfig`; on Linux, `lspci` (CPU model) and `nvidia-smi` (NVIDIA GPUs) are optional

## Build & run

```sh
go build -o cpumon .
./cpumon
```

Or install it straight from the repository — the binary lands in `$(go env GOPATH)/bin/cpumon`:

```sh
go install github.com/prgra/cpumon@latest
cpumon
```

Flags:

```sh
./cpumon                       # default history DB: ~/.cache/cpumon/history.db
./cpumon -db ""                # disable history storage
./cpumon -db /path/to.db       # custom history DB location
```

## Data sources

| Metric | Linux | macOS |
|---|---|---|
| CPU load | `/proc/stat` aggregate `cpu` line (per-state: user, sys, io, irq) | `top -l 0 -s 1` stream (1 s aggregate samples) |
| Memory | `/proc/meminfo` | `hw.memsize` + `vm_stat` |
| Per-process memory | `/proc/<pid>/statm` RSS (top 10 by RSS, rescanned 1/s) | `ps -axo rss=,comm=` (top 10 by RSS) |
| GPU load / VRAM | amdgpu sysfs, DRM scheduler `busy_percent`, `nvidia-smi` | — (hidden) |
| Temperatures | `/sys/class/hwmon/…` (k10temp `Tctl`, amdgpu junction, NVMe `Composite`, `acpitz`) | — (hidden) |
| Fan speeds | `/sys/class/hwmon/…/fan*_input` (first non-GPU chip = CPU, card hwmon = GPU) | — (hidden) |
| Disk I/O | `/proc/diskstats` (whole disks only: `sd*`, `nvme*n*`, `mmcblk*`, …) | — (stub; one empty placeholder pair) |
| Network | `/sys/class/net/*/statistics`, only interfaces with a backing `device`, excluding `lo`, `veth`, `virbr`, `br-*`, `docker`, `tun`, `tap`, `wg` | `netstat -ib` + `networksetup -listallhardwareports` + `ifconfig` (hardware ports with IPv4 and MTU > 0) |

## Controls

| Key | Action |
|---|---|
| `+` / `=` | increase refresh interval (slower) |
| `-` | decrease refresh interval (faster) |
| `←` / `h` | history: one page (visible window) back; enters history mode |
| `→` / `l` | history: one page forward; at the latest point, return to live |
| `z` / `x` | history: exactly one point back / forward |
| `1`–`9` | history: scale (zoom) — 5 is one point per column, 6–9 average more points per column, 1–4 show a shorter window |
| `Enter` / `0` | history: return to realtime |
| `↑` / `k` | scroll frame up (short terminals) |
| `↓` / `j` | scroll frame down (short terminals) |
| `Ctrl+C` | quit |

Digits `1`–`9` only work in history mode. When the frame is taller than the terminal, scrolling shows a `pos/total` indicator and the header and bottom line stay pinned.

## Layout

```
                              = 500ms -
┌─ CPU 12% ──────────────────┐┌─ GPU 4% ───────────────────┐
│100%                        ││100%                        │
│ 90%           ▁▂▃▅▇█▇▅▃▂   ││ 90%        ▁▁▂▃▂▁▁▁▁▁▁▁▁▁  │
│ …                          ││ …                          │
└─ ● user ● sys ● io ● irq ──┘└─ ● gfx ● vid ● mem ────────┘
┌─ CPU Temp 59°C ────────────┐┌─ GPU Temp 52°C ────────────┐
│ … (half height)            ││ …                          │
└────────────────────────────┘└────────────────────────────┘
┌─ Memory 43% · 32 GiB ──────┐┌─ GPU Memory 61% · 16 GB ──┐
│ …                          ││ …                          │
└─ ● firefox ● chrome ● other┘└────────────────────────────┘
┌─ Samsung SSD 970 · 1 TB RD 12.3M ┐┌─ … WR 0.4M ──────────┐
│ 10.0M                        80Mb││ …                     │
└───────────────────────────────────┘└──────────────────────┘
┌─ enp5s0 RX 2.4M ───────────┐┌─ enp5s0 TX 0.3M ───────────┐
│ 10.0M                    80Mb││ 10.0M                 80Mb│
│ …                          ││ …                          │
└────────────────────────────┘└────────────────────────────┘
NVMe        41°C    ▃▃▃▂▂▁▁System      35°C    ▁▁▁▁▁▂▃▃
CPU fan  1200 RPM ▃▃▃▂▂▁▁ GPU fan  1500 RPM ▃▃▃▂▂▁▁
```

The bottom data row of each chart overlays `max … · 1h …`; in history mode the header shows `HIST <time> · <step> · zoom <n> · <span>` instead of the refresh interval. Titles also carry the CPU model, GPU name, RAM size, VRAM size and disk model/capacity when known.

## Project layout

```
main.go            main loop, layout, buffered rendering, history browsing, peak overlay
collector.go       10 Hz sensor sampling goroutine (slow sensors 2 Hz, procs 1 Hz), per-frame averaging, 500 ms history buckets
history/           SQLite history store: 500 ms / 10 s / 1 min tiers, retention pruning, hour-max queries
input_linux.go     raw terminal mode (Linux termios ioctls)
input_darwin.go    raw terminal mode (macOS TIOCGETA/TIOCSETA)
cpu/               CPU load readers (per-OS) + state breakdown
mem/               memory readers, top-10 processes by RSS (per-OS)
gpu/               GPU load / VRAM: AMD, DRM engines, NVIDIA
temp/              hwmon temperature sensors (Linux)
fan/               fan speeds: hwmon RPM / NVIDIA %
disk/              disk I/O readers (per-OS)
net/               network rate readers (per-OS)
render/            charts, frames, legends, colors, sparklines, peak overlay
tools/shot.py      pty screenshot generator for docs/screenshot.png
```

## Credits

This project was created with the help of Qwen4.

## License

MIT