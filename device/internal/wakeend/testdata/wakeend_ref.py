"""Reference for internal/wakeend: template files and the golden fixture the Go test holds to.

The algorithm (measured offline 2026-12-09/10, /root/EchoMuse-notes/plan-wake-end-2026-12-05.md):
features = openWakeWord's 32-bin melspectrogram, mean removed per bin over the clip, each frame scaled
to unit length; cost = 1 - cosine; subsequence DTW with steps (1,1), (1,2), (2,1) and a free start and
end in the query; each template's end maps to the query frame where its last row is cheapest; the
wake word's end is the median over templates. Frame i is taken to end at sample i*160 + 400.

  templates <out.wakeend> <wav>...   isolated wake-word clips (16 kHz mono s16), trimmed at -35 dB
  stamp <model.onnx> <templates.wakeend> <out.onnx>
                                     appends the templates as ONNX metadata_props (field 14),
                                     key echomuse.wakeend.v1, value base64; refuses a model
                                     that already carries the key
  fixture <wav>...                   rewrites fixture.wakeend (templates from the wavs) and fixture.json
                                     (the expected ends for every q_*.wav beside this script)

Templates travel inside the classifier: an appended ModelProto metadata_props entry (a protobuf
merge, so the model is otherwise byte-identical and every ONNX reader loads it unchanged).

File format (little-endian): "EMWE", u16 version=1, u16 bins=32, u16 count, then per template
u16 frames and frames*bins int8 (unit-length rows * 127).
"""
import json, os, struct, sys, wave
import numpy as np

HOP, OFF, BINS = 160, 400, 32
HERE = os.path.dirname(os.path.abspath(__file__))


def load(p):
    with wave.open(p) as f:
        assert f.getframerate() == 16000 and f.getnchannels() == 1 and f.getsampwidth() == 2, p
        return np.frombuffer(f.readframes(f.getnframes()), np.int16).astype(np.float64)


def mel(au):
    from openwakeword.utils import AudioFeatures
    if not hasattr(mel, "af"): mel.af = AudioFeatures(inference_framework="onnx")
    return mel.af._get_melspectrogram(np.clip(au, -32768, 32767).astype(np.int16))


def feats(m):
    z = m - m.mean(0)
    return z / (np.linalg.norm(z, axis=1, keepdims=True) + 1e-6)


def trim(x, db=35):
    n = len(x) // HOP; r = np.sqrt((x[:n * HOP].reshape(n, HOP) ** 2).mean(1)) + 1e-9
    on = np.where(20 * np.log10(r / r.max()) > -db)[0]
    return x[on[0] * HOP:(on[-1] + 1) * HOP]


def template(x, rng):
    """Mel features from 5 frames before the onset to the frame ending at the -35 dB end."""
    x = trim(x); pad = 8000
    au = np.concatenate([np.zeros(pad), x, np.zeros(pad)]) + rng.normal(0, 30, len(x) + 2 * pad)
    fr = lambda s: int(round((s - OFF) / HOP))
    return feats(mel(au))[max(fr(pad) - 5, 0):fr(pad + len(x)) + 1]


def quant(t):
    return np.clip(np.round(t * 127), -127, 127).astype(np.int8)


def write(path, ts):
    with open(path, "wb") as f:
        f.write(b"EMWE" + struct.pack("<HHH", 1, BINS, len(ts)))
        for t in ts:
            f.write(struct.pack("<H", len(t)) + quant(t).tobytes())


def read(path):
    b = open(path, "rb").read(); assert b[:4] == b"EMWE"
    _, bins, n = struct.unpack_from("<HHH", b, 4); o = 10; ts = []
    for _ in range(n):
        (fr,) = struct.unpack_from("<H", b, o); o += 2
        q = np.frombuffer(b, np.int8, fr * bins, o).reshape(fr, bins).astype(np.float64) / 127; o += fr * bins
        ts.append(q / (np.linalg.norm(q, axis=1, keepdims=True) + 1e-6))
    return ts


def last_row(T, Q):
    C = 1 - T @ Q.T; N, M = C.shape; D = np.full((N, M), np.inf); D[0] = C[0]
    for i in range(1, N):
        for j in range(1, M):
            b = D[i - 1, j - 1]
            if j >= 2: b = min(b, D[i - 1, j - 2] + C[i, j - 1])
            if i >= 2: b = min(b, D[i - 2, j - 1] + C[i - 1, j])
            D[i, j] = b + C[i, j]
    return D[N - 1]


def end_sample(ts, m):
    Q = feats(m)
    e = sorted(int(np.argmin(last_row(t, Q))) * HOP + OFF for t in ts)
    k = len(e) // 2
    return e[k] if len(e) % 2 else (e[k - 1] + e[k]) // 2


def match_cost(ts, m):
    """How well the audio matches the word: per template, the cheapest last-row
    cost over its frame count; the median over templates (numpy's, so an even
    count averages the middle two). Logged on the Echo for the wake verifier."""
    Q = feats(m)
    return float(np.median([last_row(t, Q).min() / len(t) for t in ts]))


KEY = b"echomuse.wakeend.v1"


def varint(n):
    out = b""
    while True:
        b, n = n & 0x7F, n >> 7
        if not n: return out + bytes([b])
        out += bytes([b | 0x80])


def ld(field, payload):
    return varint(field << 3 | 2) + varint(len(payload)) + payload


def stamp(model, templates):
    import base64
    if KEY in model: raise SystemExit("model already carries wake-end templates")
    return model + ld(14, ld(1, KEY) + ld(2, base64.b64encode(templates)))


def main():
    if sys.argv[1] == "templates":
        rng = np.random.default_rng(7)
        write(sys.argv[2], [template(load(p), rng) for p in sys.argv[3:]])
    elif sys.argv[1] == "stamp":
        out = stamp(open(sys.argv[2], "rb").read(), open(sys.argv[3], "rb").read())
        open(sys.argv[4], "wb").write(out)
    elif sys.argv[1] == "fixture":
        rng = np.random.default_rng(7)
        write(os.path.join(HERE, "fixture.wakeend"), [template(load(p), rng) for p in sys.argv[2:]])
        ts = read(os.path.join(HERE, "fixture.wakeend"))
        out = []
        for q in sorted(p for p in os.listdir(HERE) if p.startswith("q_") and p.endswith(".wav")):
            au = load(os.path.join(HERE, q))
            out.append(dict(query=q, end=end_sample(ts, mel(au)), cost=round(match_cost(ts, mel(au)), 5),
                            per_template=[int(np.argmin(last_row(t, feats(mel(au))))) * HOP + OFF for t in ts]))
        json.dump(out, open(os.path.join(HERE, "fixture.json"), "w"), indent=1)
        # A tiny real classifier-shaped model ([1,16,96] -> [1,1]) carrying the templates, checked
        # loadable by ONNX Runtime with the key visible, for the Go metadata reader's test.
        import onnx, onnxruntime
        from onnx import helper, TensorProto
        g = helper.make_graph([helper.make_node("ReduceMean", ["x"], ["y"], axes=[1, 2], keepdims=0)], "t",
                              [helper.make_tensor_value_info("x", TensorProto.FLOAT, [1, 16, 96])],
                              [helper.make_tensor_value_info("y", TensorProto.FLOAT, [1])])
        m = helper.make_model(g, opset_imports=[helper.make_opsetid("", 13)]); m.ir_version = 8
        b = stamp(m.SerializeToString(), open(os.path.join(HERE, "fixture.wakeend"), "rb").read())
        open(os.path.join(HERE, "fixture.onnx"), "wb").write(b)
        s = onnxruntime.InferenceSession(os.path.join(HERE, "fixture.onnx"))
        assert KEY.decode() in s.get_modelmeta().custom_metadata_map
        print(json.dumps(out))


if __name__ == "__main__":
    main()
