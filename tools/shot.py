#!/usr/bin/env python3
"""Capture one cpumonitor frame in a pty and render it as PNG."""
import os, pty, fcntl, termios, struct, select, time, signal, re, sys
from PIL import Image, ImageDraw, ImageFont

# terminal size in cells, overridable: python3 tools/shot.py [cols] [rows]
W = int(sys.argv[1]) if len(sys.argv) > 1 else 80
H = int(sys.argv[2]) if len(sys.argv) > 2 else 46
pid, fd = pty.fork()
if pid == 0:
    os.execv('./cpumonitor', ['./cpumonitor'])
fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack('HHHH', H, W, 0, 0))
time.sleep(2.5)  # let the graphs fill with some history
out = b''
while True:
    r, _, _ = select.select([fd], [], [], 0.5)
    if not r:
        break
    try:
        out += os.read(fd, 65536)
    except OSError:
        break
os.kill(pid, signal.SIGKILL)
os.waitpid(pid, 0)

# keep the last frame: from the last "\x1b[H" to the next "\x1b[J"
i = out.rfind(b'\x1b[H')
frame = out[i:].split(b'\x1b[J', 1)[0]

# parse into grid of (char, fg) cells
grid = []
row = []
fg = (0, 200, 0)
cur_fg = fg
text = frame.decode('utf-8', 'replace')
pos = 0
i = 0
while i < len(text):
    if text[i] == '\x1b':
        m = re.match(r'\x1b\[([0-9;]*)[A-Za-z]', text[i:])
        if m:
            params = m.group(1)
            if params.startswith('38;2'):
                parts = params.split(';')
                cur_fg = (int(parts[2]), int(parts[3]), int(parts[4]))
            elif params == '32':
                cur_fg = (0, 175, 0)
            elif params == '36':
                cur_fg = (0, 175, 175)
            elif params in ('', '0'):
                cur_fg = fg
            i += m.end()
            continue
        i += 1
        continue
    ch = text[i]
    if ch == '\n':
        grid.append(row)
        row = []
        cur_fg = fg
    elif ch != '\r':
        row.append((ch, cur_fg))
    i += 1
if row:
    grid.append(row)

# render
FONT = '/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf'
SIZE = 17
font = ImageFont.truetype(FONT, SIZE)
tmp = Image.new('RGB', (10, 10))
d0 = ImageDraw.Draw(tmp)
cw = int(d0.textlength('M', font=font)) + 1
ch_h = int(SIZE * 1.45)
PAD = 14
BAR = 34  # title bar height
img = Image.new('RGB', (PAD*2 + cw*W, BAR + PAD*2 + ch_h*len(grid)), (24, 24, 28))
d = ImageDraw.Draw(img)
# window chrome
d.rounded_rectangle([0, 0, img.width-1, img.height-1], radius=10, fill=(30, 30, 36))
for k, color in enumerate([(255, 95, 86), (255, 189, 46), (39, 201, 63)]):
    d.ellipse([14 + k*24, 12, 30 + k*24, 28], fill=color)
d.text((img.width//2, 20), 'cpumonitor — ghostty', font=ImageFont.truetype(FONT, 13),
       fill=(160, 160, 170), anchor='ma')
y = BAR + PAD
for row in grid:
    x = PAD
    for ch, color in row:
        d.text((x, y), ch, font=font, fill=color)
        x += cw
    y += ch_h
img.save('docs/screenshot.png')
print('saved docs/screenshot.png', img.size, 'rows:', len(grid))