"""Same-headset sync check: how far apart do a sound and the movement that made it land in the logs?

    python av_sync.py <session> [--clickhouse http://127.0.0.1:8123] [--user logging] [--password logging]
    python av_sync.py --selftest

Record one session on one headset (both parts optional, in any order):
  claps   hand tracking on (controllers down), about 10 claps, a second or more apart.
          Clap onset in audio.mic vs the moment the palms are closest (meta.hand palm joints).
  speech  Quest Pro with face tracking: say "ba ... ba ... ba" or read aloud for ~30 s.
          Loudness envelope of audio.mic vs Jaw_Drop (meta.face), cross-correlated over +-500 ms
          (the lag scan of faces-dataset-pre-study/rebuttal/probe_short_responses.py).
Positive lag = the movement is logged later than the sound. Everything is on the device's mono clock:
audio from firstSampleMono + index / rate, meta.* from their native sampleTime via clock.ovr. The
server's clock fit is not involved (one device); across devices it adds about +-1-2 ms.
"""
import argparse
import base64
import json
import sys
import urllib.parse
import urllib.request

import numpy as np

QUIET_US, SEARCH_US, MAX_LAG_US, GRID_US, EXCLUDE_US = 300_000, 300_000, 500_000, 10_000, 1_000_000
MIN_CLOSING = 1.0   # m/s: palms closing slower than this didn't clap


def clap_onsets(t_us, x, frame=32):
    """Audio onset times of loud transients at least QUIET_US apart."""
    n = len(x) // frame
    rms = np.sqrt((x[:n * frame].reshape(n, frame) ** 2).mean(1))
    tf = t_us[:n * frame:frame]
    thr = max(10 * np.median(rms), 0.3 * rms.max())
    onsets, last = [], -np.inf
    for i in np.flatnonzero(rms > thr):
        if tf[i] - last > QUIET_US:
            onsets.append(tf[i])
        last = tf[i]
    return np.array(onsets)


def clap_lags(onsets, t_us, dist):
    """Per real clap: when the palms close fastest within +-SEARCH_US, minus the onset.

    Not the closest point: tracking breaks up while the hands touch, so the minimum wanders. The fastest closing
    step is the last good one before contact; carried on in a straight line to the window's smallest distance, it
    gives the contact. Sounds made with the hands (nearly) still are skipped."""
    lags = []
    for o in onsets:
        m = np.abs(t_us - o) <= SEARCH_US
        if m.sum() < 3:
            continue
        t, d = t_us[m], dist[m]
        v = np.diff(d) / np.diff(t) * 1e6
        k = np.argmin(v)
        if v[k] < -MIN_CLOSING:
            contact = t[k + 1] + (d[k + 1] - d.min()) / -v[k] * 1e6    # that step carried on down to the floor
            lags.append((o, contact - o))
    return np.array(lags).reshape(-1, 2)   # rows of (onset, lag)


def envelope_lag(t_audio, x, t_move, y, exclude=()):
    """(lag_us, r): the shift of y that best matches the audio loudness envelope, leaving out
    EXCLUDE_US around each time in exclude (claps: loud with the jaw still)."""
    grid = np.arange(max(t_audio[0], t_move[0]) + MAX_LAG_US, min(t_audio[-1], t_move[-1]) - MAX_LAG_US, GRID_US)
    idx = np.searchsorted(t_audio, grid)
    env = np.sqrt(np.add.reduceat(x ** 2, idx)[:-1] / np.maximum(np.diff(idx), 1))
    g = grid[:-1]
    keep = np.all(np.abs(g[:, None] - np.asarray(exclude, float)[None, :]) > EXCLUDE_US, 1)
    env, g = env[keep], g[keep]
    env = (env - env.mean()) / (env.std() + 1e-12)
    best = (0, -2.0)
    for lag in range(-MAX_LAG_US, MAX_LAG_US + 1, GRID_US):
        yi = np.interp(g + lag, t_move, y)
        r = np.corrcoef(env, yi)[0, 1] if yi.std() > 0 else -2.0
        if r > best[1]:
            best = (lag, r)
    return best


def selftest():
    rng = np.random.default_rng(1)
    rate, lag = 16000, 40_000
    t = np.arange(0, 20 * rate) * 1e6 / rate
    x = rng.normal(0, 0.002, len(t))
    claps = np.arange(1, 19, 1.7) * 1e6
    for c in claps:
        i = int(c * rate / 1e6)
        x[i:i + 400] += rng.normal(0, 0.5, 400) * np.exp(-np.arange(400) / 80)
    noise = 19.5e6                                                  # a loud sound with the hands still
    i = int(noise * rate / 1e6)
    x[i:i + 400] += rng.normal(0, 0.5, 400) * np.exp(-np.arange(400) / 80)
    th = np.sort(rng.uniform(0, 20e6, 600))                        # hand tracking, ~30 Hz, jittered
    # Palms speed up until they meet (sqrt profile, 0.3 m in 0.1 s like the real claps); contact = sound + lag
    gap = np.min(np.abs(th[:, None] - claps[None, :] - lag), 1) / 100_000
    dist = 0.03 + 0.3 * np.sqrt(np.clip(gap, 0, 1))
    dist[th > 19.2e6] = 0.03
    on = clap_onsets(t, x)
    assert len(on) == len(claps) + 1 and np.all(np.abs(on[:-1] - claps) < 3000), on
    lags = clap_lags(on, th, dist)
    # The still-hands sound is dropped; so may be a clap whose tracking samples straddle the contact
    assert noise not in lags[:, 0] and len(lags) >= len(claps) - 2, lags
    assert abs(np.median(lags[:, 1]) - lag) < 15_000, lags

    speech = np.repeat(rng.random(200) > 0.6, rate // 10).astype(float)   # 100 ms syllables on/off
    xs = rng.normal(0, 1, len(speech)) * (0.01 + speech)
    ts = np.arange(len(speech)) * 1e6 / rate
    tj = np.arange(0, ts[-1], 1e6 / 30)
    jaw = np.interp(tj - 70_000, ts, np.convolve(speech, np.ones(800) / 800, "same"))
    best, r = envelope_lag(ts, xs, tj, jaw)
    assert abs(best - 70_000) <= 20_000 and r > 0.5, (best, r)
    bang = np.arange(5, 15, 0.5) * 1e6                              # claps while the jaw is still: left out
    for c in bang:
        i = int(c * rate / 1e6)
        xs[i:i + 1600] += 3.0
    assert abs(envelope_lag(ts, xs, tj, jaw, exclude=bang)[0] - 70_000) <= 20_000
    print("selftest ok")


class ClickHouse:
    def __init__(self, url, user, password):
        self.url = url.rstrip("/") + "/?" + urllib.parse.urlencode({"database": "vasili_logging"})
        self.auth = "Basic " + base64.b64encode(f"{user}:{password}".encode()).decode()

    def rows(self, sql):
        req = urllib.request.Request(self.url, data=(sql + " FORMAT JSONEachRow").encode(),
                                     headers={"Authorization": self.auth})
        with urllib.request.urlopen(req) as res:
            return [json.loads(line) for line in res.read().decode().splitlines() if line]


def load(ch, session):
    s = f"session_id = '{session}'"
    chunks = ch.rows(f"SELECT data, hex(body) AS body FROM blob_record WHERE {s} AND channel = 'audio.mic' ORDER BY seq")
    ts, xs = [], []
    for c in chunks:
        m = json.loads(c["data"])
        pcm = np.frombuffer(bytes.fromhex(c["body"]), "<i2").astype(np.float64) / 32767
        ts.append(m["firstSampleMono"] + np.arange(len(pcm)) * 1e6 / m["sampleRate"])
        xs.append(pcm)
    if not ts:
        sys.exit("no audio.mic in this session")
    audio = np.concatenate(ts), np.concatenate(xs)

    off = ch.rows(f"SELECT median(mono_us - JSONExtractFloat(data, 'ovrSeconds') * 1e6) AS o "
                  f"FROM raw_record WHERE {s} AND channel = 'clock.ovr'")[0]["o"]
    hands = {}
    for r in ch.rows(f"SELECT JSONExtractString(data, 'side') AS side, JSONExtractFloat(data, 'sampleTime') AS st, "
                     f"arraySlice(JSONExtract(data, 'positions', 'Array(Float64)'), 1, 3) AS palm "
                     f"FROM raw_record WHERE {s} AND channel = 'meta.hand' AND JSONExtractBool(data, 'tracked') ORDER BY st"):
        hands.setdefault(r["side"], []).append((r["st"] * 1e6 + off, r["palm"]))

    # The last status can be from shutdown, with face tracking already off
    status = ch.rows(f"SELECT data FROM raw_record WHERE {s} AND channel = 'meta.status' "
                     f"AND JSONExtractString(data, 'faceExpressionSet') != 'none' ORDER BY seq DESC LIMIT 1")
    names = json.loads(status[0]["data"])["faceExpressions"] if status else []
    jaw = None
    if "Jaw_Drop" in names:
        face = ch.rows(f"SELECT JSONExtractFloat(data, 'sampleTime') AS st, "
                       f"JSONExtract(data, 'weights', 'Array(Float64)')[{names.index('Jaw_Drop') + 1}] AS w "
                       f"FROM raw_record WHERE {s} AND channel = 'meta.face' AND JSONExtractBool(data, 'valid') ORDER BY st")
        if face:
            jaw = np.array([f["st"] * 1e6 + off for f in face]), np.array([f["w"] for f in face])
    return audio, hands, jaw


def main():
    p = argparse.ArgumentParser()
    p.add_argument("session", nargs="?")
    p.add_argument("--clickhouse", default="http://127.0.0.1:8123")
    p.add_argument("--user", default="logging")
    p.add_argument("--password", default="logging")
    p.add_argument("--selftest", action="store_true")
    a = p.parse_args()
    if a.selftest or not a.session:
        return selftest()
    (ta, xa), hands, jaw = load(ClickHouse(a.clickhouse, a.user, a.password), a.session)
    print(f"audio {len(xa) / 16000:.1f} s, peak {np.abs(xa).max():.3f}")
    if not np.abs(xa).max():
        sys.exit("audio.mic is silent: nothing to align")

    claps = np.empty((0, 2))
    if "left" in hands and "right" in hands:
        tl, pl = map(np.array, zip(*hands["left"]))
        tr, pr = map(np.array, zip(*hands["right"]))
        dist = np.linalg.norm(pl - np.array([np.interp(tl, tr, pr[:, k]) for k in range(3)]).T, axis=1)
        on = clap_onsets(ta, xa)
        claps = clap_lags(on, tl, dist)
        lags = claps[:, 1] / 1000
        if len(lags):
            q1, q2, q3 = np.percentile(lags, [25, 50, 75])
            print(f"claps: {len(on)} loud onsets, {len(lags)} claps; palms meet {q2:+.0f} ms after the sound "
                  f"(IQR {q1:+.0f} .. {q3:+.0f}), per clap: {np.round(lags).astype(int).tolist()}")
        else:
            print(f"claps: {len(on)} loud onsets, none with the hands tracked and closing fast")
    else:
        print("claps: no two-hand tracking in this session")

    if jaw is not None:
        lag, r = envelope_lag(ta, xa, *jaw, exclude=claps[:, 0])
        print(f"speech: Jaw_Drop follows the loudness best at {lag / 1000:+.0f} ms (r = {r:.2f}; "
              f"r < 0.3 means there was too little speech or the face tracking didn't follow)")
    else:
        print("speech: no face tracking in this session")


if __name__ == "__main__":
    main()
