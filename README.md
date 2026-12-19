# cpumonitor

A fast, flicker-free system monitor for the Linux and macOS terminal, written in pure Go (no dependencies).

![screenshot](docs/screenshot.png)

## Features

- **Framed charts** with box-drawing borders and titles embedded in the top border:
  - CPU load, GPU load, memory, VRAM
  - GPU and CPU temperatures (°C) at half height
  - Disk read/write per physical disk (model name and capacity in the title)
  - Network RX/TX per physical interface with a dual scale: MB/s on the left, Mbit/s on the right — loopback, tunnels, VPN, bridges and (on macOS) unplugged Thunderbolt/USB-C ports are never charted
- **Stacked breakdowns** with a colored legend (`●`) under the chart:
  - CPU — `user`, `sys`, `io`, `irq` (the busy share; idle is the gap to 100%)
  - GPU — `gfx`, `vid`, `mem` engines (AMD/Intel via DRM scheduler, NVIDIA via `nvidia-smi`)
  - Memory — the top-10 processes by Pss plus `other`
- **Multi-vendor GPU**: AMD (amdgpu sysfs) → Intel/any DRM engine → NVIDIA (`nvidia-smi`, cached)
- **Fan speeds**: CPU and GPU fan RPM (or % on NVIDIA) on the bottom line of the frame
- **Heat colors**: each bar is shaded from dark green (idle) through olive to dark red (busy), truecolor ANSI
- **Partial-fill bars** (`▁▂▃▄▅▆▇█`) with 1.25% vertical resolution
- **Sparklines** for extra sensors (NVMe, system temperature)
- **Sticky scales**: each chart pair (a disk's RD/WR, a NIC's RX/TX) keeps its own scale — it grows with traffic and only shrinks after that graph scrolls empty, so a burst on one disk no longer flattens the others
- **Fixed label budget**: rate labels switch to G/Gb above 999 MB/s, so the scale never pushes the bars sideways
- **Sampling decoupled from rendering**: a dedicated goroutine reads all sensors at 10 Hz, each frame shows the average over the interval — smooth curves even at a 5 s refresh
- **History in SQLite** (pure-Go driver, no CGO): every 500 ms bucket is persisted to `~/.cache/cpumon/history.db` (override with `-db`, disable with `-db ""`), downsampled into 10 s rows (last day) and 1-minute rows (last month). Press `←` / `→` (or `h` / `l`) to page through the past, `z` / `x` to move exactly one point, and `1`–`9` to change the scale (5 = one point per column). The step follows the tier: 500 ms within the last hour, 10 s within the last day, 1 minute beyond. `Enter` or `0` (or `→` at the latest point) returns to live mode
- **Adaptive layout**:
  - horizontal — dynamic resize on terminal width change (`SIGWINCH`)
  - vertical — charts shrink down to 3 rows when the terminal is short
  - unavailable sensors (GPU on macOS, temperatures without SMC access) hide their charts automatically
- **Flicker-free rendering**: the whole frame is built in a buffer and emitted with a single write into the alternate screen buffer
- Configurable refresh rate (100 ms … 5 s, default 500 ms)
- Exit with **Ctrl+C**

## Requirements

- Go 1.26+ to build
- Linux or macOS (amd64 / arm64)
- A terminal with truecolor support (recommended)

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

## Data sources

| Metric | Linux | macOS |
|---|---|---|
| CPU load | `/proc/stat` (per-state: user, sys, io, irq) | `top` stream (1 s aggregate samples) |
| Memory | `/proc/meminfo` | `hw.memsize` + `vm_stat` |
| Per-process memory | `/proc/*/smaps_rollup` (Pss, fallback `statm`) | — |
| GPU load / VRAM | amdgpu sysfs, DRM engines, `nvidia-smi` | — (hidden) |
| Temperatures | `/sys/class/hwmon/…` | — (hidden, needs SMC) |
| Disk I/O | `/proc/diskstats` (whole disks only) | `iostat` |
| Network | `/sys/class/net/*/statistics` (physical NICs only) | `netstat -ib` + `networksetup -listallhardwareports` + `ifconfig` (only hardware ports that are up and own an IPv4 address) |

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

## Layout

```
                              = 500ms -
┌─ CPU 12% ──────────────────┐┌─ GPU 4% ───────────────────┐
│100%                        ││100%                        │
│ 90%           ▁▂▃▅▇█▇▅▃▂   ││ 90%        ▁▁▂▃▂▁▁▁▁▁▁▁▁▁  │
│ …                          ││ …                          │
└─ ● user ● sys ● io ● irq ──┘└─ ● gfx ● vid ● mem ────────┘
┌─ Memory 43% ───────────────┐┌─ GPU Memory 61% ───────────┐
│ …                          ││ …                          │
└─ ● firefox ● chrome ● other┘└────────────────────────────┘
┌─ CPU Temp 59°C ────────────┐┌─ GPU Temp 52°C ────────────┐
│ … (half height)            ││ …                          │
└────────────────────────────┘└────────────────────────────┘
┌─ Samsung SSD 970 · 1 TB RD 12.3M ┐┌─ … WR 0.4M ──────────┐
│ 10.0M                        80Mb││ …                     │
└───────────────────────────────────┘└──────────────────────┘
┌─ enp5s0 RX 2.4M ───────────┐┌─ enp5s0 TX 0.3M ───────────┐
│ 10.0M                    80Mb││ 10.0M                 80Mb│
│ …                          ││ …                          │
└────────────────────────────┘└────────────────────────────┘
NVMe        41°C    ▃▃▃▂▂▁▁System      35°C    ▁▁▁▁▁▂▃▃
```

## Project layout

```
main.go            main loop, layout, buffered rendering, history browsing
collector.go       10 Hz sensor sampling goroutine, per-frame averaging, 500 ms history buckets
history/           SQLite history store: 500 ms / 10 s / 1 min tiers, retention pruning
input_linux.go     raw terminal mode (Linux termios ioctls)
input_darwin.go    raw terminal mode (macOS TIOCGETA/TIOCSETA)
cpu/               CPU load readers (per-OS) + state breakdown
mem/               memory readers, top-10 processes (per-OS)
gpu/               GPU load / VRAM: AMD, DRM engines, NVIDIA
temp/              hwmon temperature sensors (Linux)
disk/              disk I/O readers (per-OS)
net/               network rate readers (per-OS)
render/            charts, frames, legends, colors, sparklines
tools/shot.py      pty screenshot generator for docs
```

## Credits

This project was created with the help of Qwen4.

## License

MIT