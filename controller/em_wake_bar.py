"""
The wake bar an Echo is sent: which threshold applies to its wake model.

Models score on different scales (#112): the forge head fires well at 0.5,
livekit's conv-attention head wants ~0.70. A model may carry its trainer's
`recommended_threshold` (em_oww_metadata), and that becomes its default.

Precedence, highest first (Wil 2026-12-16):
  1. owwThreshold as someone set it — per Echo, or fleet-wide, by the usual
     section scoping, which has already been resolved into `config`;
  2. the model's recommended_threshold;
  3. owwThreshold as seeded (0.5).

"As someone set it" is read as "not the seed value". The seed writes every
default into the database, so a stored 0.5 cannot be told apart from one never
touched; a deliberate 0.5 on a model recommending otherwise yields to the
model. Everything else (41C8's 0.3, say) keeps winning over the model.

The second wake word (#112) resolves the same way from owwThreshold2 and
owwModel2.

Resolved controller-side, once, into the config the Echo is sent, so firmware
of any age applies the right bar with no new key or capability.
"""

from __future__ import annotations

import em_db
import em_oww_metadata

SEED = em_db.DEFAULT_DEVICE_CONFIG["owwThreshold"]

SET, MODEL, DEFAULT = "set", "model", "default"


# (threshold key, model key) per wake word.
WORDS = (("owwThreshold", "owwModel"), ("owwThreshold2", "owwModel2"))


def effective(config: dict, word: int = 0) -> tuple[float, str]:
    """(bar, source) for wake word `word` (0 or 1) of this effective config;
    source is SET, MODEL or DEFAULT."""
    t_key, m_key = WORDS[word]
    try:
        stored = float(config.get(t_key, SEED))
    except (TypeError, ValueError):
        stored = SEED
    if stored != SEED:
        return stored, SET
    model = config.get(m_key)
    rec = em_oww_metadata.resolve(model).recommended_threshold if isinstance(model, str) and model else None
    if rec is not None:
        return min(rec, em_db.OWW_THRESHOLD_MAX), MODEL
    return stored, DEFAULT


def apply(config: dict) -> dict:
    """The config with each word's threshold replaced by the bar that applies."""
    out = config
    for word, (t_key, m_key) in enumerate(WORDS):
        if m_key in config or t_key in config:
            out = {**out, t_key: effective(config, word)[0]}
    return out

