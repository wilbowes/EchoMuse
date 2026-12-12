"""CI gate set for internal/wakeend (plan step 5): Kokoro clips (Apache-2.0; a different engine from
the Piper templates), each reduced to what the Echo would hold at the crossing, with Whisper's
clean-start window.

  run-on : obts_<cmd>__<voice>__<speed> ("Hey Jarvis <command>" in one breath), truth = Kokoro's
           end of "Jarvis"
  paused : hj__<voice>__<speed> + 300 ms + <cmd>__<voice>__<speed>, truth = hj's -35 dB end
Crossing = first 80 ms chunk scoring >= 0.5 with hey_jarvis_v0.1 (openWakeWord, as the Echo).
Ring = the 2 s up to the end of the crossing chunk. Window = sw.py's sweep on the whole clip.
KOKORO_CLIPS = a directory of 16 kHz mono wavs from Kokoro-FastAPI (16 voices below x speeds 1.0/1.2):
hj__<voice>__<speed> "Hey Jarvis.", <cmd>__<voice>__<speed> the command alone, obts_<cmd>__<voice>__<speed>
"Hey Jarvis <command>" in one breath plus .json word timings. Needs openwakeword and faster-whisper.
Stored: per clip int8 mel (per-clip affine; both CMN and unit rows remove it), truth and window
relative to the ring, as device/internal/wakeend/testdata/gate.bin + gate.json.
"""
import glob, json, os, re, struct, sys, wave
import numpy as np
from multiprocessing import Pool

K = os.environ.get("KOKORO_CLIPS", "clips/kokoro")  # gen_clips.py kokoro output (Kokoro-FastAPI)
OUT = os.path.dirname(os.path.abspath(__file__))
FIRST = {"wtw": "whats the", "door": "is the", "ac": "whats the", "sec": "security status"}
PAD = 32000
_w = _m = None


def load(p):
    with wave.open(p) as f: return np.frombuffer(f.readframes(f.getnframes()), np.int16).astype(np.float64)


def trim35(x):
    n = len(x) // 160; r = np.sqrt((x[:n * 160].reshape(n, 160) ** 2).mean(1)) + 1e-9
    on = np.where(20 * np.log10(r / r.max()) > -35)[0]
    return x[on[0] * 160:(on[-1] + 1) * 160]


def stt(x):
    global _w
    if _w is None:
        from faster_whisper import WhisperModel
        _w = WhisperModel("small.en", device="cpu", compute_type="int8", cpu_threads=3)
    segs, _ = _w.transcribe(np.clip(x / 32768, -1, 1).astype(np.float32), language="en", beam_size=1, vad_filter=False)
    return re.sub(r"\s+", " ", re.sub(r"[^a-z ]", "", " ".join(s.text for s in segs).lower().replace("what's", "whats"))).strip()


def crossing(au):
    global _m
    if _m is None:
        from openwakeword.model import Model
        _m = Model(wakeword_models=["hey_jarvis_v0.1"], inference_framework="onnx")
    _m.reset()
    for k in range(len(au) // 1280):
        s = list(_m.predict(np.clip(au[k * 1280:(k + 1) * 1280], -32768, 32767).astype(np.int16)).values())[0]
        if s >= 0.5: return (k + 1) * 1280
    return None


def window(au, truth, cmd):
    memo = {}
    def ok(ms):
        if ms not in memo: memo[ms] = stt(au[max(0, truth + ms * 16):]).startswith(FIRST[cmd])
        return memo[ms]
    grid = list(range(-400, 401, 40)); v = [ok(g) for g in grid]
    runs, i = [], 0
    while i < len(grid):
        if v[i]:
            j = i
            while j + 1 < len(grid) and v[j + 1]: j += 1
            runs.append((grid[i], grid[j])); i = j + 1
        else: i += 1
    if not runs: return None, None
    a, b = min(runs, key=lambda r: 0 if r[0] <= 0 <= r[1] else min(abs(r[0]), abs(r[1])))
    lo, hi = a, b
    if a > -400:
        f, s = a - 40, a
        while s - f > 10:
            m = (f + s) // 2 // 10 * 10
            if m in (f, s): break
            if ok(m): s = m
            else: f = m
        lo = s
    if b < 400:
        s, f = b, b + 40
        while f - s > 10:
            m = (s + f) // 2 // 10 * 10
            if m in (s, f): break
            if ok(m): s = m
            else: f = m
        hi = s
    return lo, hi


def job(spec):
    kind, cmd, voice, sp, seed = spec
    rng = np.random.default_rng(seed)
    if kind == "runon":
        x = load(f"{K}/obts_{cmd}__{voice}__{sp}.wav")
        w = json.load(open(f"{K}/obts_{cmd}__{voice}__{sp}.json"))
        end = int(round(next(t["end_time"] for t in w if t["word"].lower().startswith("jarvis")) * 16000))
    else:
        hj = trim35(load(f"{K}/hj__{voice}__{sp}.wav")); c = trim35(load(f"{K}/{cmd}__{voice}__{sp}.wav"))
        x = np.concatenate([hj, np.zeros(4800), c]); end = len(hj)
    au = np.concatenate([np.zeros(PAD), x, np.zeros(8000)]) + rng.normal(0, 30, len(x) + PAD + 8000)
    truth = PAD + end
    cross = crossing(au)
    if cross is None or cross - 32000 < 0: return None
    lo, hi = window(au, truth, cmd)
    ring = au[cross - 32000:cross]
    from openwakeword.utils import AudioFeatures
    mel = AudioFeatures(inference_framework="onnx")._get_melspectrogram(np.clip(ring, -32768, 32767).astype(np.int16))
    return dict(name=f"{kind}__{cmd}__{voice}__{sp}", kind=kind, truth=int(truth - (cross - 32000)),
                lo=lo, hi=hi, mel=mel.astype(np.float32))


def main():
    voices = "af_heart af_bella af_nicole af_sarah af_sky af_kore bf_emma bf_isabella am_adam am_michael am_eric am_liam am_onyx am_puck bm_george bm_lewis".split()
    cmds = list(FIRST)
    specs = []
    for i, v in enumerate(voices):
        for kind in ("runon", "paused"):
            for k in range(2):
                specs.append((kind, cmds[(i + k * 2 + (kind == "paused")) % 4], v, ("1.0", "1.2")[k], len(specs)))
    with Pool(3) as p:
        rows = [r for r in p.imap(job, specs) if r is not None]
        for r in rows: print(r["name"], r["truth"], r["lo"], r["hi"], flush=True)
    # gate.bin: "EMWG", u16 count, then per clip u16 frames, f32 lo_scale, f32 offset, frames*32 int8
    b = b"EMWG" + struct.pack("<H", len(rows)); meta = []
    for r in rows:
        m = r["mel"]; lo_, hi_ = float(m.min()), float(m.max()); sc = (hi_ - lo_) / 254 or 1.0
        q = np.clip(np.round((m - lo_) / sc - 127), -127, 127).astype(np.int8)
        b += struct.pack("<Hff", len(m), sc, lo_ + 127 * sc) + q.tobytes()
        meta.append({k: r[k] for k in ("name", "kind", "truth", "lo", "hi")})
    open(f"{OUT}/gate.bin", "wb").write(b)
    json.dump(meta, open(f"{OUT}/gate.json", "w"), indent=0)
    print("clips", len(rows), "bytes", len(b))


if __name__ == "__main__":
    main()
