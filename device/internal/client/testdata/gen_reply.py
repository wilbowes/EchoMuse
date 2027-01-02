"""Writes reply.pk: the frames the controller sends for a reply of 1.01 s
(48,480 samples): silence, then 1 kHz for the last 10 ms. Each is a u16 BE
length and the frame. Run from controller/: python ../device/internal/client/testdata/gen_reply.py"""
import os
import struct
import sys

import numpy as np

sys.path.insert(0, os.getcwd())
import em_opus_reply  # noqa: E402

N, TAIL = 48480, 480
pcm = np.zeros(N)
pcm[-TAIL:] = 8000 * np.sin(2 * np.pi * 1000 * np.arange(TAIL) / 48000)
pcm = pcm.astype("<i2").tobytes()
fr = em_opus_reply.framer(True)
assert fr.codec == "opus"
whole = len(pcm) - len(pcm) % fr.unit
units = [pcm[i:i + fr.unit] for i in range(0, whole, fr.unit)]
units += em_opus_reply.last_units(pcm[whole:], fr)
with open(os.path.join(os.path.dirname(__file__), "reply.pk"), "wb") as f:
    for u in units:
        frame = fr.frame(u)
        f.write(struct.pack(">H", len(frame)) + frame)
print(len(units), "frames")
