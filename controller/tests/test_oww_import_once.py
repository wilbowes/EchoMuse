"""Two Echoes building their first wake model at once import openwakeword once.

A second thread arriving part-way was handed Model before the package around
it had loaded, and its wake listener crashed building one (UAT 2026-12-24).
"""
import builtins
import threading
import time
import types

import em_oww_models


def test_two_threads_never_import_openwakeword_together(monkeypatch):
    real, inside, most, got = builtins.__import__, [0], [0], []
    gate = threading.Lock()

    def slow(name, *a, **kw):
        if name != "openwakeword.model":
            return real(name, *a, **kw)
        with gate:
            inside[0] += 1
            most[0] = max(most[0], inside[0])
        time.sleep(0.05)
        with gate:
            inside[0] -= 1
        return types.SimpleNamespace(Model="Model")

    monkeypatch.setattr(builtins, "__import__", slow)
    threads = [threading.Thread(target=lambda: got.append(em_oww_models.model_class()))
               for _ in range(4)]
    for t in threads:
        t.start()
    for t in threads:
        t.join()
    monkeypatch.undo()
    assert got == ["Model"] * 4
    assert most[0] == 1
