# cpumonitor

A fast, flicker-free system monitor for the Linux and macOS terminal, written in pure Go (no dependencies).

![screenshot](docs/screenshot.png)

## Features

- **Framed charts** with box-drawing borders and titles embedded in the top border:
  - CPU load, GPU load (AMD), memory, VRAM
  - GPU and CPU temperatures (°C)
  - Network RX/TX with a dual scale: MB/s on the left, Mbit/s on the right
- **Heat colors**: each bar is shaded from dark green (idle) through olive to dark red (busy), truecolor ANSI
- **Partial-fill bars** (`▁▂▃▄▅▆▇█`) with 1.25% vertical resolution
- **Sparklines** for extra sensors (NVMe, system temperature)
- **Sticky scales**: the network scale grows with traffic and only shrinks after the graph scrolls empty — no jittery rescaling
- **Adaptive layout**:
  - horizontal — dynamic resize on terminal width change (`SIGWINCH`)
  - vertical — charts shrink down to 3 rows when the terminal is short
  - unavailable sensors (GPU on macOS, temperatures without SMC access) hide their charts automatically
- **Flicker-free rendering**: the whole frame is built in a buffer and emitted with a single write into the alternate screen buffer
- Configurable refresh rate: `+` / `-` (100 ms … 5 s, default 500 ms)
- Exit with **Ctrl+C**

## Requirements

- Go 1.26+ to build
- Linux or macOS (amd64 / arm64)
- A terminal with truecolor support (recommended)

## Build & run

```sh
go build -o cpumonitor .
./cpumonitor
```

## Data sources

| Metric | Linux | macOS |
|---|---|---|
| CPU load | `/proc/stat` | `sysctl kern.cp_times` |
| Memory | `/proc/meminfo` | `hw.memsize` + `vm_stat` |
| GPU load / VRAM | `/sys/class/drm/card*/…` (AMD) | — (hidden) |
| Temperatures | `/sys/class/hwmon/…` | — (hidden, needs SMC) |
| Network | `/sys/class/net/*/statistics` (physical NICs only) | `netstat -ib` |

## Controls

| Key | Action |
|---|---|
| `+` / `-` | increase / decrease refresh interval |
| `Ctrl+C` | quit |

## Layout

```
                                            - 500ms +
┌─ CPU 12% ────────────────┐┌─ GPU 4% ──────────────────┐
│100%                      ││100%                       │
│ 90%           ▁▂▃▅▇█▇▅▃▂ ││ 90%        ▁▁▂▃▂▁▁▁▁▁▁▁▁▁ │
│ …                        ││ …                         │
└──────────────────────────┘└───────────────────────────┘
┌─ GPU Temp 52°C ──────────┐┌─ CPU Temp 59°C ───────────┐
│100°                      ││100°                       │
│ …                        ││ …                         │
└──────────────────────────┘└───────────────────────────┘
┌─ Memory 43% ─────────────┐┌─ GPU Memory 61% ──────────┐
│100%           ▁▂▃▄▅▆▇██▆ ││100%        █▇▆▅▄▃▂▁▁▁▁▁▁▁ │
└──────────────────────────┘└───────────────────────────┘
┌─ Net RX 2.4M ────────────┐┌─ Net TX 0.3M ─────────────┐
│ 10.0M                80Mb││ 10.0M                80Mb │
│ …                        ││ …                         │
└──────────────────────────┘└───────────────────────────┘
NVMe        41°C    ▃▃▃▂▂▁▁System      35°C    ▁▁▁▁▁▂▃▃
```

## Project layout

```
main.go            main loop, layout, buffered rendering
input_linux.go     raw terminal mode (Linux termios ioctls)
input_darwin.go    raw terminal mode (macOS TIOCGETA/TIOCSETA)
cpu/               CPU load readers (per-OS)
mem/               memory readers (per-OS)
gpu/               AMD GPU load / VRAM (Linux sysfs)
temp/              hwmon temperature sensors (Linux)
net/               network rate readers (per-OS)
render/            charts, frames, colors, sparklines
```

## License

MIT